package kube

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/streaming/pkg/httpstream"
)

func TestRightsAndNodeSummary(t *testing.T) {
	// Rights.Within
	if (Rights{Unknown: true, Clusters: []string{"a"}}).Within([]string{"a"}) {
		t.Fatal("unknown should not be within")
	}
	if (Rights{Clusters: []string{"a"}, Wide: []string{"a"}}).Within([]string{"a"}) {
		t.Fatal("wide should not be within")
	}
	if (Rights{Clusters: []string{"a"}, Admin: []string{"a"}}).Within([]string{"a"}) {
		t.Fatal("admin should not be within")
	}
	if (Rights{}).Within([]string{"a"}) {
		t.Fatal("empty should not be within")
	}
	if (Rights{Clusters: []string{"a", "b"}}).Within([]string{"a"}) {
		t.Fatal("out-of-scope should not be within")
	}
	if !(Rights{Clusters: []string{"a"}}).Within([]string{"a", "b"}) {
		t.Fatal("in-scope should be within")
	}
	// Rights.Touches
	if !(Rights{Clusters: []string{"a"}}).Touches([]string{"b", "a"}) || (Rights{Clusters: []string{"a"}}).Touches([]string{"b"}) {
		t.Fatal("Touches unexpected")
	}
	// Rights.Gained
	if !(Rights{Unknown: true}).Gained(Rights{}) {
		t.Fatal("unknown r should count as gained")
	}
	if !(Rights{Clusters: []string{"a"}}).Gained(Rights{Unknown: true}) {
		t.Fatal("non-empty over unknown before should count as gained")
	}
	if (Rights{}).Gained(Rights{Unknown: true}) {
		t.Fatal("empty over unknown before should not count as gained")
	}
	base := Rights{Clusters: []string{"a"}}
	if base.Gained(base) {
		t.Fatal("identical rights should not count as gained")
	}
	if !(Rights{Clusters: []string{"a"}, Writes: []string{"a"}}).Gained(base) {
		t.Fatal("added writes should count as gained")
	}

	// NodeSummary + Factory.Own
	var page atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if page.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"apiVersion":"meta.k8s.io/v1","kind":"Table","metadata":{"resourceVersion":"1","continue":"tok1"},"columnDefinitions":[{"name":"Name"},{"name":"Status"}],"rows":[{"cells":["n1","Ready"],"object":{"metadata":{"name":"n1"},"status":{"allocatable":{"cpu":"2","memory":"4Gi"}}}}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"apiVersion":"meta.k8s.io/v1","kind":"Table","metadata":{"resourceVersion":"2"},"columnDefinitions":[{"name":"Name"},{"name":"Status"}],"rows":[{"cells":["n2","NotReady"],"object":{"metadata":{"name":"n2"}}}]}`)
	}))
	defer srv.Close()

	fac := NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	own, err := fac.Own()
	if err != nil {
		t.Fatalf("Own: %v", err)
	}
	sum, err := own.NodeSummary(context.Background())
	if err != nil || sum.Total != 2 || sum.Ready != 1 || sum.Alloc["n1"].CPU != 2000 {
		t.Fatalf("NodeSummary = %+v %v", sum, err)
	}
}

func TestDrainPlanAndExecution(t *testing.T) {
	pods := []Object{
		{"metadata": map[string]any{"name": "mirror", "namespace": "kube-system", "annotations": map[string]any{mirrorAnnotation: "1"}}},
		{"metadata": map[string]any{"name": "done", "namespace": "default"}, "status": map[string]any{"phase": "Succeeded"}},
		{"metadata": map[string]any{"name": "ds", "namespace": "default", "ownerReferences": []any{map[string]any{"controller": true, "kind": "DaemonSet", "name": "agent"}}}},
		{"metadata": map[string]any{"name": "orphan", "namespace": "default"}, "spec": map[string]any{"volumes": []any{map[string]any{"name": "tmp", "emptyDir": map[string]any{}}}}},
		{"metadata": map[string]any{"name": "app", "namespace": "default", "uid": "u1", "ownerReferences": []any{map[string]any{"controller": true, "kind": "ReplicaSet", "name": "rs1"}}}},
	}
	plan1 := PlanDrain(pods, DrainOptions{})
	if len(plan1) != 5 {
		t.Fatalf("PlanDrain len = %d", len(plan1))
	}
	byName := map[string]PlanPod{}
	for _, p := range plan1 {
		byName[p.Name] = p
	}
	if byName["mirror"].Action != PlanSkip || byName["done"].Action != PlanEvict || byName["ds"].Action != PlanRefuse || byName["orphan"].Action != PlanRefuse || byName["app"].Action != PlanEvict {
		t.Fatalf("PlanDrain default = %+v", byName)
	}
	plan2 := PlanDrain(pods, DrainOptions{IgnoreDaemonSets: true, Force: true, DeleteEmptyDirData: true})
	for _, p := range plan2 {
		if p.Action == PlanRefuse {
			t.Fatalf("PlanDrain permissive still refused %+v", p)
		}
	}

	// Drain execution with 429 PDB retry -> 201 evicting -> pod disappears -> evicted, plus 404 and 403.
	var evictCalls atomic.Int32
	var listCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/app/eviction"):
			if evictCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"kind":"Status","code":429,"message":"pdb"}`)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/gone/eviction"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"not found"}`)
		case strings.HasSuffix(r.URL.Path, "/forbid/eviction"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"kind":"Status","code":403,"message":"denied"}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods"):
			if listCalls.Add(1) == 1 {
				_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"app","namespace":"default","uid":"u1"}}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[]}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()

	c, err := NewDevFactoryForConfig(&rest.Config{Host: srv.URL}).For(DevIdentity())
	if err != nil {
		t.Fatal(err)
	}
	grace := int64(0)
	var events []DrainResult
	res := c.Drain(context.Background(), "node-1", []PlanPod{
		{Namespace: "default", Name: "app", UID: "u1", Action: PlanEvict},
		{Namespace: "default", Name: "gone", UID: "u2", Action: PlanEvict},
		{Namespace: "default", Name: "forbid", UID: "u3", Action: PlanEvict},
		{Namespace: "default", Name: "skip", Action: PlanSkip},
	}, DrainOptions{GracePeriodSeconds: &grace, Poll: 5 * time.Millisecond, Retry: 5 * time.Millisecond}, func(r DrainResult) {
		events = append(events, r)
	}, func() error { return nil })

	if len(res) != 3 || res[0].Status != DrainEvicted || res[1].Status != DrainEvicted || res[2].Status != DrainFailed {
		t.Fatalf("Drain results = %+v", res)
	}
	if len(events) == 0 {
		t.Fatal("expected Drain report callbacks")
	}
}

func TestRolloutHistoryAndUndo(t *testing.T) {
	depGVR := GVR{Group: "apps", Version: "v1", Resource: "deployments"}
	stsGVR := GVR{Group: "apps", Version: "v1", Resource: "statefulsets"}
	if !Rollable(depGVR) || Rollable(PodsGVR) {
		t.Fatal("Rollable unexpected")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPatch:
			_, _ = io.WriteString(w, `{}`)
		case strings.Contains(r.URL.Path, "/deployments/web"):
			_, _ = io.WriteString(w, `{"metadata":{"name":"web","namespace":"default","uid":"dep-uid","annotations":{"deployment.kubernetes.io/revision":"2","deployment.kubernetes.io/desired-replicas":"2"}},"spec":{"selector":{"matchLabels":{"app":"web"}},"template":{"metadata":{"labels":{"app":"web"}},"spec":{"containers":[{"name":"app","image":"nginx:2"}]}}}}`)
		case strings.HasSuffix(r.URL.Path, "/replicasets"):
			_, _ = io.WriteString(w, `{"items":[
				{"metadata":{"name":"web-1","creationTimestamp":"2026-01-01T00:00:00Z","annotations":{"deployment.kubernetes.io/revision":"1","kubernetes.io/change-cause":"v1","custom":"keep"},"ownerReferences":[{"controller":true,"uid":"dep-uid"}]},"spec":{"template":{"metadata":{"labels":{"app":"web","pod-template-hash":"h1"},"creationTimestamp":null},"spec":{"initContainers":[{"name":"init","image":"busybox:1"}],"containers":[{"name":"app","image":"nginx:1"}]}}}},
				{"metadata":{"name":"web-2","creationTimestamp":"2026-01-02T00:00:00Z","annotations":{"deployment.kubernetes.io/revision":"2"},"ownerReferences":[{"controller":true,"uid":"dep-uid"}]},"spec":{"template":{"metadata":{"labels":{"app":"web","pod-template-hash":"h2"}},"spec":{"containers":[{"name":"app","image":"nginx:2"}]}}}}
			]}`)
		case strings.Contains(r.URL.Path, "/statefulsets/db"):
			_, _ = io.WriteString(w, `{"metadata":{"name":"db","namespace":"default","uid":"sts-uid"},"spec":{"selector":{"matchLabels":{"app":"db"}},"template":{"spec":{"containers":[{"name":"pg","image":"postgres:16"}]}}},"status":{"updateRevision":"db-2"}}`)
		case strings.HasSuffix(r.URL.Path, "/controllerrevisions"):
			_, _ = io.WriteString(w, `{"items":[
				{"metadata":{"name":"db-1","ownerReferences":[{"controller":true,"uid":"sts-uid"}]},"revision":1,"data":{"spec":{"template":{"spec":{"containers":[{"name":"pg","image":"postgres:15"}]}}}}},
				{"metadata":{"name":"db-2","ownerReferences":[{"controller":true,"uid":"sts-uid"}]},"revision":2,"data":{"spec":{"template":{"spec":{"containers":[{"name":"pg","image":"postgres:16"}]}}}}}
			]}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()

	c, err := NewDevFactoryForConfig(&rest.Config{Host: srv.URL}).For(DevIdentity())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Deployment history & undo.
	h, err := c.RolloutHistory(ctx, depGVR, "default", "web")
	if err != nil || len(h.Revisions) != 2 || !h.Revisions[0].Current || h.Revisions[0].Revision != 2 {
		t.Fatalf("Deployment RolloutHistory = %+v %v", h, err)
	}
	to, ct, patch, err := h.Undo(0)
	if err != nil || to != 1 || ct != jsonPatch || !strings.Contains(string(patch), "nginx:1") {
		t.Fatalf("Deployment Undo(0) = %d %q %s %v", to, ct, patch, err)
	}
	if err := c.PatchWorkload(ctx, depGVR, "default", "web", ct, patch); err != nil {
		t.Fatalf("PatchWorkload: %v", err)
	}
	if _, _, _, err := h.Undo(99); !errors.Is(err, ErrNoRevision) {
		t.Fatalf("Undo(99) = %v", err)
	}
	if _, _, _, err := h.Undo(2); !errors.Is(err, ErrSameTemplate) {
		t.Fatalf("Undo(2) = %v", err)
	}
	// Paused deployment.
	h.Workload["spec"].(map[string]any)["paused"] = true
	if _, _, _, err := h.Undo(0); !errors.Is(err, ErrPaused) {
		t.Fatalf("Undo paused = %v", err)
	}
	// No previous revision.
	single := &History{GVR: depGVR, Workload: Object{}, Revisions: []Revision{{Revision: 1, Current: true}}}
	if _, _, _, err := single.Undo(0); !errors.Is(err, ErrNoPrevious) {
		t.Fatalf("Undo single = %v", err)
	}

	// StatefulSet history & undo.
	hs, err := c.RolloutHistory(ctx, stsGVR, "default", "db")
	if err != nil || len(hs.Revisions) != 2 || !hs.Revisions[0].Current {
		t.Fatalf("StatefulSet RolloutHistory = %+v %v", hs, err)
	}
	to2, ct2, patch2, err := hs.Undo(0)
	if err != nil || to2 != 1 || ct2 != strategicPatch || !strings.Contains(string(patch2), "postgres:15") {
		t.Fatalf("StatefulSet Undo(0) = %d %q %s %v", to2, ct2, patch2, err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(patch2, &parsed); err != nil {
		t.Fatalf("patch2 json: %v", err)
	}
}

type fakeHTTPStream struct {
	readErr error
	buf     []byte
}

func (f *fakeHTTPStream) Read(p []byte) (int, error) {
	if f.readErr != nil {
		return 0, f.readErr
	}
	n := copy(p, f.buf)
	f.buf = f.buf[n:]
	return n, nil
}
func (f *fakeHTTPStream) Write(p []byte) (int, error) { f.buf = append(f.buf, p...); return len(p), nil }
func (f *fakeHTTPStream) Close() error                { return nil }
func (f *fakeHTTPStream) Reset() error                { return nil }
func (f *fakeHTTPStream) Headers() http.Header        { return nil }
func (f *fakeHTTPStream) Identifier() uint32          { return 1 }

type fakeHTTPConn struct{ closed chan struct{} }

func (f *fakeHTTPConn) CreateStream(http.Header) (httpstream.Stream, error) { return nil, nil }
func (f *fakeHTTPConn) Close() error {
	select {
	case <-f.closed:
	default:
		close(f.closed)
	}
	return nil
}
func (f *fakeHTTPConn) CloseChan() <-chan bool               { return nil }
func (f *fakeHTTPConn) SetIdleTimeout(time.Duration)         {}
func (f *fakeHTTPConn) RemoveStreams(...httpstream.Stream)   {}

func TestPortForwardHelpers(t *testing.T) {
	var allowPF atomic.Bool
	allowPF.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "selfsubjectaccessreviews"):
			if allowPF.Load() {
				_, _ = io.WriteString(w, `{"status":{"allowed":true}}`)
			} else {
				_, _ = io.WriteString(w, `{"status":{"allowed":false}}`)
			}
		case strings.HasSuffix(r.URL.Path, "/pods/p1"):
			_, _ = io.WriteString(w, `{"metadata":{"name":"p1","namespace":"default","uid":"u1","deletionTimestamp":"2026-01-01T00:00:00Z"},"status":{"phase":"Running","podIP":"10.0.0.2"}}`)
		case strings.HasSuffix(r.URL.Path, "/services/web"):
			_, _ = io.WriteString(w, `{"metadata":{"name":"web","namespace":"default"},"spec":{"type":"ClusterIP","ports":[{"name":"http","port":80,"protocol":"TCP"}]}}`)
		case strings.HasSuffix(r.URL.Path, "/services/ext"):
			_, _ = io.WriteString(w, `{"metadata":{"name":"ext","namespace":"default"},"spec":{"type":"ExternalName","ports":[{"name":"http","port":80,"protocol":"TCP"}]}}`)
		case strings.Contains(r.URL.Path, "endpointslices"):
			if strings.Contains(r.URL.RawQuery, "web") {
				_, _ = io.WriteString(w, `{"items":[{"ports":[{"name":"http","port":8080,"protocol":"TCP"}],"endpoints":[{"conditions":{"ready":true},"targetRef":{"kind":"Pod","namespace":"default","name":"web-1"}},{"conditions":{"ready":true},"targetRef":{"kind":"Pod","namespace":"default","name":"web-0"}}]}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[]}`)
		case strings.HasSuffix(r.URL.Path, "/portforward"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"kind":"Status","code":403,"message":"forbidden"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"not found"}`)
		}
	}))
	defer srv.Close()

	c, err := NewDevFactoryForConfig(&rest.Config{Host: srv.URL}).For(DevIdentity())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// CanPortForward allowed & forbidden.
	if err := c.CanPortForward(ctx, "default", "p1"); err != nil {
		t.Fatalf("CanPortForward allowed: %v", err)
	}
	allowPF.Store(false)
	if err := c.CanPortForward(ctx, "default", "p1"); err == nil {
		t.Fatal("expected CanPortForward 403")
	}

	// PodForForward.
	fp, err := c.PodForForward(ctx, "default", "p1")
	if err != nil || fp.UID != "u1" || fp.Phase != "Running" || fp.IP != "10.0.0.2" || !fp.Terminating {
		t.Fatalf("PodForForward = %+v %v", fp, err)
	}

	// ServiceBackend: happy path (picks lexicographically smallest ready pod), ExternalName, missing port.
	pod, port, err := c.ServiceBackend(ctx, "default", "web", 80)
	if err != nil || pod != "web-0" || port != 8080 {
		t.Fatalf("ServiceBackend = %q %d %v", pod, port, err)
	}
	if _, _, err := c.ServiceBackend(ctx, "default", "ext", 80); err == nil {
		t.Fatal("expected ExternalName refusal")
	}
	if _, _, err := c.ServiceBackend(ctx, "default", "web", 9999); err == nil {
		t.Fatal("expected missing port refusal")
	}

	// DialPod: readOnly, cancelled ctx, and 403 upgrade refusal.
	if _, err := c.ReadOnly().DialPod(ctx, "default", "p1", 8080); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("DialPod ReadOnly = %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.DialPod(cctx, "default", "p1", 8080); !errors.Is(err, context.Canceled) {
		t.Fatalf("DialPod canceled = %v", err)
	}
	if _, err := c.DialPod(ctx, "default", "p1", 8080); err == nil {
		t.Fatal("expected DialPod 403 error")
	}

	// podStream net.Conn methods + podAddr.
	released := make(chan struct{})
	fc := &fakeHTTPConn{closed: make(chan struct{})}
	fs := &fakeHTTPStream{}
	ps := &podStream{conn: fc, data: fs, port: 8080, release: func() { close(released) }}
	if _, err := ps.Write([]byte("hi")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	buf := make([]byte, 4)
	if n, err := ps.Read(buf); err != nil || string(buf[:n]) != "hi" {
		t.Fatalf("Read = %q %v", buf[:n], err)
	}
	fs.readErr = io.EOF
	ps.failed.Store(true)
	if _, err := ps.Read(buf); !errors.Is(err, ErrPodPort) {
		t.Fatalf("Read failed = %v", err)
	}
	if ps.LocalAddr().Network() != "portforward" || ps.LocalAddr().String() != "pod:0" || ps.RemoteAddr().String() != "pod:8080" {
		t.Fatalf("addrs = %v %v", ps.LocalAddr(), ps.RemoteAddr())
	}
	_ = ps.SetDeadline(time.Now())
	_ = ps.SetReadDeadline(time.Now())
	_ = ps.SetWriteDeadline(time.Now())
	_ = ps.Close()
	<-released
}
