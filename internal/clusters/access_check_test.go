package clusters

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"k8s.io/client-go/rest"
)

type ssarPayload struct {
	Spec struct {
		ResourceAttributes struct {
			Verb      string `json:"verb"`
			Group     string `json:"group"`
			Resource  string `json:"resource"`
			Namespace string `json:"namespace"`
		} `json:"resourceAttributes"`
	} `json:"spec"`
}

func newCheckTestRegistry(t *testing.T, handler http.HandlerFunc, nowFn func() time.Time) *Registry {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	cfg := &rest.Config{
		Host:            srv.URL,
		TLSClientConfig: rest.TLSClientConfig{Insecure: true},
	}
	f, err := kube.NewImpersonatingFactory(cfg, "in-cluster", kube.DefaultGroups, 16)
	if err != nil {
		t.Fatalf("NewImpersonatingFactory: %v", err)
	}
	if err := f.SetInstall("k9w"); err != nil {
		t.Fatalf("SetInstall: %v", err)
	}
	return New(f, nil, Options{
		NoBackgroundChecks: true,
		Now:                nowFn,
		Install:            "k9w",
	})
}

func TestCheckAccessStatusMappingAndHeaders(t *testing.T) {
	origItem := AccessCheckItemTimeout
	origTotal := AccessCheckTotalTimeout
	t.Cleanup(func() {
		AccessCheckItemTimeout = origItem
		AccessCheckTotalTimeout = origTotal
	})
	AccessCheckItemTimeout = 400 * time.Millisecond
	AccessCheckTotalTimeout = 3 * time.Second

	var headerErr atomic.Value
	reg := newCheckTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Impersonate-User"); got != "k9w:install:k9w" {
			headerErr.Store(fmt.Sprintf("Impersonate-User = %q, want k9w:install:k9w", got))
		}
		if got := r.Header.Get("Impersonate-Extra-K9w.io%2Fuser"); got != "alice" {
			headerErr.Store(fmt.Sprintf("Impersonate-Extra-K9w.io%%2Fuser = %q, want alice", got))
		}
		group := r.Header.Get("Impersonate-Group")
		var body ssarPayload
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ra := body.Spec.ResourceAttributes
		w.Header().Set("Content-Type", "application/json")

		switch group {
		case "k9w:ns:ok-view:viewer":
			allowed := ra.Verb == "list" && ra.Group == "" && ra.Resource == "pods" && ra.Namespace == "ok-view"
			_ = json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"allowed": allowed}})
		case "k9w:ns:ok-edit:editor":
			allowed := (ra.Verb == "list" && ra.Group == "" && ra.Resource == "pods" && ra.Namespace == "ok-edit") ||
				(ra.Verb == "patch" && ra.Group == "apps" && ra.Resource == "deployments" && ra.Namespace == "ok-edit")
			_ = json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"allowed": allowed}})
		case "k9w:ns:half-edit:editor":
			// list pods allowed, but patch deployments denied -> no_binding
			allowed := ra.Verb == "list" && ra.Resource == "pods"
			_ = json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"allowed": allowed}})
		case "k9w:ns:ok-admin:admin":
			allowed := (ra.Verb == "list" && ra.Resource == "pods") ||
				(ra.Verb == "patch" && ra.Group == "apps" && ra.Resource == "deployments") ||
				(ra.Verb == "create" && ra.Group == "rbac.authorization.k8s.io" && ra.Resource == "rolebindings")
			_ = json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"allowed": allowed}})
		case "k9w:ns:no-rbac-admin:admin":
			// Missing create rolebindings -> no_binding
			allowed := ra.Resource != "rolebindings"
			_ = json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"allowed": allowed}})
		case "k9w:ns:forbid-ns:viewer":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"kind":    "Status",
				"status":  "Failure",
				"reason":  "Forbidden",
				"code":    403,
				"message": `groups "k9w:ns:forbid-ns:viewer" is forbidden: User "system:serviceaccount:k9w:k9w" cannot impersonate resource "groups" in API group "" at the cluster scope`,
			})
		case "k9w:ns:nobind-ns:viewer":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"allowed": false}})
		case "k9w:ns:slow-ns:viewer":
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return
		case "k9w:ns:err-ns:viewer":
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"kind":    "Status",
				"status":  "Failure",
				"reason":  "InternalError",
				"code":    500,
				"message": "apiserver boom",
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}, nil)

	_, err := reg.SetAccess(context.Background(), DefaultID, []AccessEntry{
		{Subject: SubjectUser, Name: "u1", Role: RoleViewer, Namespaces: []string{"ok-view", "forbid-ns", "nobind-ns", "slow-ns", "err-ns"}},
		// Duplicate (ok-view, viewer) on another row must deduplicate.
		{Subject: SubjectUser, Name: "u2", Role: RoleViewer, Namespaces: []string{"ok-view"}},
		{Subject: SubjectUser, Name: "u3", Role: RoleEditor, Namespaces: []string{"ok-edit", "half-edit"}},
		{Subject: SubjectUser, Name: "u4", Role: RoleAdmin, Namespaces: []string{"ok-admin", "no-rbac-admin"}},
		// Non-namespace-scoped rows must be skipped.
		{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}},
		{Subject: SubjectUser, Name: "u5", Role: RoleViewer, Namespaces: []string{}, None: true},
		{Subject: SubjectUser, Name: "ca", Role: RoleClusterAdmin, Namespaces: []string{}},
	})
	if err != nil {
		t.Fatalf("SetAccess: %v", err)
	}

	res, err := reg.CheckAccess(context.Background(), DefaultID, "alice", false)
	if err != nil {
		t.Fatalf("CheckAccess: %v", err)
	}
	if v := headerErr.Load(); v != nil {
		t.Fatalf("impersonation header check failed: %v", v)
	}
	if res.Cluster != DefaultID || res.Mode != ModeImpersonation || res.Cached {
		t.Fatalf("unexpected result header: %+v", res)
	}
	if len(res.Items) != 9 {
		t.Fatalf("got %d items, want 9: %+v", len(res.Items), res.Items)
	}

	byKey := map[string]AccessCheckItem{}
	for _, it := range res.Items {
		byKey[it.Namespace+":"+it.Role] = it
	}
	want := map[string]string{
		"ok-view:viewer":      AccessCheckOK,
		"ok-edit:editor":      AccessCheckOK,
		"half-edit:editor":    AccessCheckNoBinding,
		"ok-admin:admin":      AccessCheckOK,
		"no-rbac-admin:admin": AccessCheckNoBinding,
		"forbid-ns:viewer":    AccessCheckImpersonationNotAllowed,
		"nobind-ns:viewer":    AccessCheckNoBinding,
		"slow-ns:viewer":      AccessCheckUnknown,
		"err-ns:viewer":       AccessCheckUnknown,
	}
	for k, wantStatus := range want {
		got, ok := byKey[k]
		if !ok {
			t.Fatalf("missing item %q", k)
		}
		if got.Status != wantStatus {
			t.Fatalf("item %s: status = %q (msg=%q), want %q", k, got.Status, got.Message, wantStatus)
		}
	}
	if !strings.Contains(byKey["slow-ns:viewer"].Message, "timed out") {
		t.Fatalf("slow-ns message = %q, want timeout message", byKey["slow-ns:viewer"].Message)
	}
	if !strings.Contains(byKey["err-ns:viewer"].Message, "500") {
		t.Fatalf("err-ns message = %q, want HTTP 500 message", byKey["err-ns:viewer"].Message)
	}
	if !strings.Contains(byKey["half-edit:editor"].Message, "patch deployments") {
		t.Fatalf("half-edit message = %q, want patch deployments detail", byKey["half-edit:editor"].Message)
	}
	if !strings.Contains(byKey["no-rbac-admin:admin"].Message, "create rolebindings") {
		t.Fatalf("no-rbac-admin message = %q, want create rolebindings detail", byKey["no-rbac-admin:admin"].Message)
	}
}

func TestCheckAccessCachingRefreshAndInvalidation(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	var calls atomic.Int32
	var allow atomic.Bool
	allow.Store(false)

	reg := newCheckTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"allowed": allow.Load()}})
	}, getNow)

	if _, err := reg.SetAccess(context.Background(), DefaultID, []AccessEntry{
		{Subject: SubjectUser, Name: "u1", Role: RoleViewer, Namespaces: []string{"team-a"}},
	}); err != nil {
		t.Fatal(err)
	}

	// First call: live, no_binding.
	res, err := reg.CheckAccess(context.Background(), DefaultID, "admin", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Cached || len(res.Items) != 1 || res.Items[0].Status != AccessCheckNoBinding || calls.Load() != 1 {
		t.Fatalf("first call unexpected: res=%+v calls=%d", res, calls.Load())
	}

	// Flip API server to allow; cached call within TTL must return cached result without hitting API server.
	allow.Store(true)
	advance(1 * time.Minute)
	res, err = reg.CheckAccess(context.Background(), DefaultID, "admin", false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Cached || res.Items[0].Status != AccessCheckNoBinding || calls.Load() != 1 {
		t.Fatalf("cached call unexpected: res=%+v calls=%d", res, calls.Load())
	}

	// refresh=true bypasses cache and sees new status.
	res, err = reg.CheckAccess(context.Background(), DefaultID, "admin", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Cached || res.Items[0].Status != AccessCheckOK || calls.Load() != 2 {
		t.Fatalf("refresh call unexpected: res=%+v calls=%d", res, calls.Load())
	}

	// Advance past 2 min TTL -> cache expires.
	advance(AccessCheckCacheTTL + time.Second)
	res, err = reg.CheckAccess(context.Background(), DefaultID, "admin", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Cached || calls.Load() != 3 {
		t.Fatalf("expired cache call unexpected: res=%+v calls=%d", res, calls.Load())
	}

	// MarkApplied invalidates cache immediately.
	if _, err := reg.MarkApplied(context.Background(), DefaultID); err != nil {
		t.Fatal(err)
	}
	res, err = reg.CheckAccess(context.Background(), DefaultID, "admin", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Cached || calls.Load() != 4 {
		t.Fatalf("post-MarkApplied call unexpected: res=%+v calls=%d", res, calls.Load())
	}
}

func TestCheckAccessConcurrencyBound(t *testing.T) {
	origConc := AccessCheckConcurrency
	t.Cleanup(func() { AccessCheckConcurrency = origConc })
	AccessCheckConcurrency = 3

	var inFlight, maxInFlight atomic.Int32
	reg := newCheckTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
		inFlight.Add(-1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": map[string]any{"allowed": true}})
	}, nil)

	var nss []string
	for i := range 12 {
		nss = append(nss, fmt.Sprintf("ns-%02d", i))
	}
	if _, err := reg.SetAccess(context.Background(), DefaultID, []AccessEntry{
		{Subject: SubjectUser, Name: "u1", Role: RoleViewer, Namespaces: nss},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := reg.CheckAccess(context.Background(), DefaultID, "admin", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 12 {
		t.Fatalf("got %d items, want 12", len(res.Items))
	}
	if peak := maxInFlight.Load(); peak > 3 || peak < 2 {
		t.Fatalf("max in-flight requests = %d, want between 2 and 3", peak)
	}
}

func TestCheckAccessSharedIdentityAndUnknownCluster(t *testing.T) {
	var calls atomic.Int32
	reg := newCheckTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}, nil)

	// Unknown cluster -> ErrUnknown.
	if _, err := reg.CheckAccess(context.Background(), "no-such", "admin", false); err != ErrUnknown {
		t.Fatalf("unknown cluster err = %v, want ErrUnknown", err)
	}

	// Shared-identity factory returns mode=shared, empty items, no API calls.
	reg.primary.factory.SetShared(true, nil)
	if _, err := reg.SetAccess(context.Background(), DefaultID, []AccessEntry{
		{Subject: SubjectUser, Name: "u1", Role: RoleViewer, Namespaces: []string{"team-a"}},
	}); err != nil {
		t.Fatal(err)
	}
	res, err := reg.CheckAccess(context.Background(), DefaultID, "admin", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != ModeShared || len(res.Items) != 0 || calls.Load() != 0 {
		t.Fatalf("shared cluster unexpected: res=%+v calls=%d", res, calls.Load())
	}
}

// lateCtx is a context whose deadline has passed while the request still gets an answer: what the
// connection reports then need not be a timeout.
type lateCtx struct{ context.Context }

func (lateCtx) Err() error { return context.DeadlineExceeded }

func TestCheckAccessSaysTimedOutWhateverTheConnectionReports(t *testing.T) {
	reg := newCheckTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK) // no body: not a timeout by itself
	}, nil)
	e := reg.lookup(DefaultID)
	if got := checkOneAccessPair(context.Background(), e.factory, "alice", "team", RoleViewer).Message; got != "API server unreachable" {
		t.Fatalf("message in time = %q", got)
	}
	if got := checkOneAccessPair(lateCtx{context.Background()}, e.factory, "alice", "team", RoleViewer).Message; got != "API server timed out" {
		t.Fatalf("message after the deadline = %q", got)
	}
}
