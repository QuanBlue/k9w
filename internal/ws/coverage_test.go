package ws

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"k8s.io/client-go/rest"
)

type stubCodedErr struct {
	status int
	code   string
}

func (e stubCodedErr) Error() string     { return e.code }
func (e stubCodedErr) HTTPStatus() int   { return e.status }
func (e stubCodedErr) ErrorCode() string { return e.code }

func TestClientAndClusterSourceAdapters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "selfsubjectaccessreviews"):
			_, _ = io.WriteString(w, `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true}}`)
		case r.URL.Path == "/api/v1":
			_, _ = io.WriteString(w, `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"pods","namespaced":true,"kind":"Pod","verbs":["get","list","watch"]}]}`)
		case strings.HasSuffix(r.URL.Path, "/log"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "log-line\n")
		case strings.Contains(r.URL.Path, "metrics.k8s.io"):
			_, _ = io.WriteString(w, `{"items":[]}`)
		case r.URL.Query().Get("watch") == "true":
			w.WriteHeader(http.StatusOK)
		default:
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Table","metadata":{"resourceVersion":"1"},"columnDefinitions":[],"rows":[],"items":[]}`)
		}
	}))
	defer srv.Close()

	fac := kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	id := kube.DevIdentity()
	badID := kube.Identity{Username: "alice"}

	// ClientSource & ClientStreams (error and success)
	srcFn := ClientSource(fac)
	if _, err := srcFn(badID); err == nil {
		t.Fatal("expected ClientSource error for non-dev identity")
	}
	src, err := srcFn(id)
	if err != nil {
		t.Fatalf("ClientSource: %v", err)
	}
	if _, err := ClientStreams(fac)(badID); err == nil {
		t.Fatal("expected ClientStreams error for non-dev identity")
	}
	if _, err := ClientStreams(fac)(id); err != nil {
		t.Fatalf("ClientStreams: %v", err)
	}

	// ClusterSource & ClusterStreams (factory error, fac.For error, and success)
	boom := errors.New("no cluster")
	if _, err := ClusterSource(func(kube.Identity) (*kube.Factory, error) { return nil, boom })(id); !errors.Is(err, boom) {
		t.Fatalf("ClusterSource err = %v", err)
	}
	if _, err := ClusterSource(func(kube.Identity) (*kube.Factory, error) { return fac, nil })(badID); err == nil {
		t.Fatal("expected ClusterSource fac.For error")
	}
	if _, err := ClusterStreams(func(kube.Identity) (*kube.Factory, error) { return nil, boom })(id); !errors.Is(err, boom) {
		t.Fatalf("ClusterStreams err = %v", err)
	}
	if _, err := ClusterStreams(func(kube.Identity) (*kube.Factory, error) { return fac, nil })(badID); err == nil {
		t.Fatal("expected ClusterStreams fac.For error")
	}
	if _, err := ClusterSource(func(kube.Identity) (*kube.Factory, error) { return fac, nil })(id); err != nil {
		t.Fatalf("ClusterSource ok: %v", err)
	}
	if _, err := ClusterStreams(func(kube.Identity) (*kube.Factory, error) { return fac, nil })(id); err != nil {
		t.Fatalf("ClusterStreams ok: %v", err)
	}

	ctx := context.Background()
	cs := src.(clientSource)
	if ok, err := cs.Can(ctx, kube.Access{Resource: "pods", Verb: "list"}); err != nil || !ok {
		t.Fatalf("Can = %v %v", ok, err)
	}
	podsGVR := kube.GVR{Version: "v1", Resource: "pods"}
	if _, err := cs.ListTable(ctx, podsGVR, "default", kube.Selectors{}, ""); err != nil {
		t.Fatalf("ListTable pods: %v", err)
	}
	if _, err := cs.ListTable(ctx, kube.HelmGVR, "default", kube.Selectors{}, ""); err != nil {
		t.Fatalf("ListTable helm: %v", err)
	}
	if st, err := cs.WatchTable(ctx, podsGVR, "default", kube.Selectors{}, "1"); err != nil {
		t.Fatalf("WatchTable pods: %v", err)
	} else {
		_ = st.Close()
	}
	if st, err := cs.WatchTable(ctx, kube.HelmGVR, "default", kube.Selectors{}, "1"); err != nil {
		t.Fatalf("WatchTable helm: %v", err)
	} else {
		_ = st.Close()
	}
	if namespaced, found, err := cs.Scope(ctx, podsGVR); err != nil || !found || !namespaced {
		t.Fatalf("Scope = %v %v %v", namespaced, found, err)
	}
	if rc, err := cs.Logs(ctx, "default", "p1", kube.LogOptions{}); err != nil {
		t.Fatalf("Logs: %v", err)
	} else {
		_ = rc.Close()
	}
	// Exec returns an error against plain HTTP mock server, exercising the wrapper.
	_, _ = cs.Exec(ctx, "default", "p1", kube.ExecOptions{Command: []string{"sh"}})

	// MetricsSource & FilteredNodePods wrappers on clientSource.
	if _, err := cs.PodMetrics(ctx, "default", kube.Selectors{}); err != nil {
		t.Fatalf("PodMetrics: %v", err)
	}
	if _, err := cs.NodeMetrics(ctx, kube.Selectors{}); err != nil {
		t.Fatalf("NodeMetrics: %v", err)
	}
	if _, err := cs.NodeAllocatable(ctx); err != nil {
		t.Fatalf("NodeAllocatable: %v", err)
	}
	_, _ = cs.NodePods(ctx)
	_, _ = cs.NodePodsExcept(ctx, func(string, string) bool { return false })
}

func TestHandlerBucketCloseAllShutdownAndServeErrors(t *testing.T) {
	h := &Handler{Origin: "https://k9w.example"}
	now := time.Now()
	// Populate > 256 buckets so bucketFor prunes full buckets.
	for i := range 260 {
		b := h.bucketFor("u-"+strconv.Itoa(i), now)
		if !b.full(now) {
			t.Fatalf("fresh bucket %d not full", i)
		}
	}
	// Take a token from one bucket so it's not full, then trigger pruning.
	busy := h.bucketFor("busy", now)
	busy.allow(now)
	_ = h.bucketFor("trigger", now.Add(time.Hour))
	if !busy.full(now.Add(time.Hour)) {
		t.Fatal("expected busy bucket to be full after 1h")
	}

	// CloseAll cancels live connections without closing the handler.
	cancelled := false
	release, status := h.admit("alice", func() { cancelled = true })
	if status != 0 {
		t.Fatalf("admit status = %d", status)
	}
	h.CloseAll()
	if !cancelled {
		t.Fatal("CloseAll did not cancel live connection")
	}

	// Shutdown with expired context returns DeadlineExceeded while release is still held.
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if err := h.Shutdown(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Shutdown canceled = %v", err)
	}

	// ServeHTTP while closing returns 503 shutting_down.
	h.Identify = func(*http.Request) (kube.Identity, error) { return kube.Identity{Username: "alice"}, nil }
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Header.Set("Origin", "https://k9w.example")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("closing ServeHTTP = %d", rec.Code)
	}
	release()
	if err := h.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown after release = %v", err)
	}

	// ServeHTTP with codedError from Identify.
	h2 := &Handler{
		Origin: "https://k9w.example",
		Identify: func(*http.Request) (kube.Identity, error) {
			return kube.Identity{}, stubCodedErr{http.StatusLocked, "locked"}
		},
	}
	rec = httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != http.StatusLocked {
		t.Fatalf("codedError status = %d", rec.Code)
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != "locked" {
		t.Fatalf("codedError body = %s", rec.Body.String())
	}

	// escapePattern escapes glob metacharacters.
	if got := escapePattern("https://a*b?c[1]\\"); !strings.Contains(got, `\*`) || !strings.Contains(got, `\?`) {
		t.Fatalf("escapePattern = %q", got)
	}

	// RecheckAll on empty handler is safe.
	h2.RecheckAll()
}
