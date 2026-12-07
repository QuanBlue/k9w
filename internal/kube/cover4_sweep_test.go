package kube

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/client-go/rest"
)

// c4Client is a client of an API server served by h.
func c4Client(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// deadClient is a client of an API server that is gone: every request fails
// in transport.
func deadClient(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
	return c
}

// Every read and write reports a transport failure instead of an answer.
func TestTransportFailures(t *testing.T) {
	c := deadClient(t)
	ctx := context.Background()
	pods := GVR{Version: "v1", Resource: "pods"}
	deploy := GVR{Group: "apps", Version: "v1", Resource: "deployments"}
	errOf := func(_ any, err error) error { return err }
	checks := map[string]error{
		"Can":              errOf(c.Can(ctx, Access{Verb: "get", Resource: "pods"})),
		"Rules":            errOf(c.Rules(ctx, "default")),
		"CanList":          c.CanList(ctx, pods, "default"),
		"GetObject":        errOf(c.GetObject(ctx, pods, "default", "p")),
		"NodeSummary":      errOf(c.NodeSummary(ctx)),
		"NodeAllocatable":  errOf(c.NodeAllocatable(ctx)),
		"NodePods":         errOf(c.NodePods(ctx)),
		"PodMetrics":       errOf(c.PodMetrics(ctx, "", Selectors{})),
		"WatchTable":       errOf(c.WatchTable(ctx, pods, "", Selectors{}, "1")),
		"RolloutHistory":   errOf(c.RolloutHistory(ctx, deploy, "default", "d")),
		"CreateJob":        c.CreateJob(ctx, "default", Object{"kind": "Job"}),
		"SetUnschedulable": c.SetUnschedulable(ctx, "n1", true),
	}
	_, _, err := c.Lookup(ctx, pods)
	checks["Lookup"] = err
	_, _, err = c.Scope(ctx, pods)
	checks["Scope"] = err
	_, _, err = c.HealthText(ctx, "readyz")
	checks["HealthText"] = err
	for name, err := range checks {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
		if _, ok := AsStatus(err); ok {
			t.Errorf("%s: %v is an API status", name, err)
		}
	}
}

// The probe client of an impersonating factory that cannot be built fails
// the version query.
func TestServerVersionWithoutClient(t *testing.T) {
	f, err := NewImpersonatingFactory(&rest.Config{Host: "https://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("not a cert")}}, "c", []string{"g"}, 4)
	if err != nil {
		t.Skipf("the factory itself refuses the config: %v", err)
	}
	if _, err := f.ServerVersion(context.Background()); err == nil {
		t.Fatal("no error")
	}
}

// A 2xx answer that is not what was asked for is an error, never a value.
func TestGarbageAnswers(t *testing.T) {
	body := "{not json"
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})
	ctx := context.Background()
	pods := GVR{Version: "v1", Resource: "pods"}
	if _, err := c.ListPage(ctx, pods, "", Selectors{}, 10, ""); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("ListPage: %v", err)
	}
	if _, err := c.ListTable(ctx, pods, "", Selectors{}, ""); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("ListTable: %v", err)
	}
	if err := c.EachObject(ctx, pods, "", Selectors{}, 10, func(Object) {}); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("EachObject: %v", err)
	}
	// A write that the server took but whose answer cannot be read: the outcome is unknown.
	if _, err := c.Apply(ctx, pods, "default", "p", []byte(`{}`), true); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Apply: %v", err)
	}
	body = "null"
	if _, err := c.GetObject(ctx, pods, "default", "p"); err == nil || !strings.Contains(err.Error(), "not a JSON object") {
		t.Fatalf("GetObject null: %v", err)
	}
	// A pod table without a Node column is not one that can be counted.
	body = `{"kind":"Table","columnDefinitions":[{"name":"Name"}],"rows":[]}`
	if _, err := c.NodePods(ctx); !errors.Is(err, errNoTable) {
		t.Fatalf("NodePods: %v", err)
	}
}

// Lists follow continue tokens and stop at the limit; options reach the query.
func TestPagingAndOptions(t *testing.T) {
	var queries []string
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.Method+" "+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete:
			b, _ := io.ReadAll(r.Body)
			queries = append(queries, string(b))
			_, _ = io.WriteString(w, `{}`)
		case r.Method == http.MethodPatch:
			_, _ = io.WriteString(w, `{"metadata":{"name":"p"}}`)
		case strings.Contains(r.URL.RawQuery, "continue=c2"):
			_, _ = io.WriteString(w, `{"metadata":{},"items":[{"a":3},{"a":4}]}`)
		default:
			_, _ = io.WriteString(w, `{"metadata":{"continue":"c2"},"items":[{"a":1},{"a":2}]}`)
		}
	})
	ctx := context.Background()
	pods := GVR{Version: "v1", Resource: "pods"}
	n := 0
	if err := c.EachObject(ctx, pods, "", Selectors{}, 3, func(Object) { n++ }); err != nil || n != 3 {
		t.Fatalf("EachObject: %d %v", n, err)
	}
	if l, err := c.ListPage(ctx, pods, "", Selectors{}, 2, "c2"); err != nil || len(l.Items) != 2 || l.Continue != "" {
		t.Fatalf("ListPage: %+v %v", l, err)
	}
	if _, err := c.Apply(ctx, pods, "default", "p", []byte(`{}`), true); err != nil {
		t.Fatal(err)
	}
	grace := int64(7)
	if err := c.Delete(ctx, pods, "default", "p", &grace, ""); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(queries, "\n")
	for _, want := range []string{"continue=c2", "force=true", `"gracePeriodSeconds":7`, `"propagationPolicy":"Background"`} {
		if !strings.Contains(all, want) {
			t.Errorf("no %s in\n%s", want, all)
		}
	}
}

// A gateway error and a connection cut after the request was sent both leave
// the outcome of a write unknown.
func TestWriteOutcomeUnknown(t *testing.T) {
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		// Read the request, then drop the connection without an answer.
		_, _ = io.Copy(io.Discard, r.Body)
		hj, _ := w.(http.Hijacker)
		conn, _, err := hj.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	})
	ctx := context.Background()
	if err := c.SetSuspend(ctx, GVR{Group: "batch", Version: "v1", Resource: "cronjobs"}, "default", "cj", true); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("502: %v", err)
	}
	if err := c.CreateJob(ctx, "default", Object{"kind": "Job"}); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("cut: %v", err)
	}
}

// What cannot be encoded is refused before anything is sent.
func TestUnencodableObjects(t *testing.T) {
	c := deadClient(t)
	bad := Object{"spec": func() {}}
	if err := c.CreateJob(context.Background(), "default", bad); err == nil || strings.Contains(err.Error(), "connect") {
		t.Fatalf("CreateJob: %v", err)
	}
	if _, err := ToYAML(bad); err == nil {
		t.Fatal("ToYAML: no error")
	}
}

func TestKeepLastAppliedWithoutOne(t *testing.T) {
	obj := Object{"metadata": map[string]any{}}
	KeepLastApplied(obj, Object{"metadata": map[string]any{}})
	if _, ok := obj["metadata"].(map[string]any)["annotations"]; ok {
		t.Fatalf("annotations added: %v", obj)
	}
}

// Lookup finds a resource of discovery by group and resource, any version.
func TestLookup(t *testing.T) {
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			_, _ = io.WriteString(w, `{"kind":"APIVersions"}`)
		case "/apis":
			_, _ = io.WriteString(w, `{"groups":[{"name":"broken","versions":[{"version":"v1"}],"preferredVersion":{"version":"v1"}}]}`)
		case "/api/v1":
			_, _ = io.WriteString(w, `{"resources":[{"name":"pods","namespaced":true,"kind":"Pod","verbs":["list","watch"]},{"name":"pods/status","verbs":["get"]}]}`)
		default:
			_, _ = io.WriteString(w, `{"resources":[{"name":"x","verbs":["list"]}]}`)
		}
	})
	ctx := context.Background()
	r, ok, err := c.Lookup(ctx, GVR{Version: "v2", Resource: "pods"})
	if err != nil || !ok || r.Kind != "Pod" {
		t.Fatalf("Lookup pods: %+v %v %v", r, ok, err)
	}
	if _, ok, err := c.Lookup(ctx, GVR{Resource: "nothing"}); err != nil || ok {
		t.Fatalf("Lookup nothing: %v %v", ok, err)
	}
}

// Legacy discovery that cannot read a group's resources (not an API status)
// fails as a whole.
func TestLegacyDiscoveryBrokenGroup(t *testing.T) {
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			_, _ = io.WriteString(w, `{"kind":"APIVersions"}`)
		case "/apis":
			_, _ = io.WriteString(w, `{"groups":[]}`)
		default:
			_, _ = io.WriteString(w, `{broken`)
		}
	})
	if _, err := c.Resources(context.Background()); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("Resources: %v", err)
	}
}

// Rollout history: the revisions are those the workload controls, refused
// selectors and lists are errors.
func TestRolloutHistoryEdges(t *testing.T) {
	deploy := GVR{Group: "apps", Version: "v1", Resource: "deployments"}
	var workload, list string
	listCode := http.StatusOK
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/deployments/d") {
			_, _ = io.WriteString(w, workload)
			return
		}
		w.WriteHeader(listCode)
		_, _ = io.WriteString(w, list)
	})
	ctx := context.Background()
	workload = `{"metadata":{"name":"d","namespace":"default","uid":"u"},"spec":{"selector":{"matchExpressions":[{"key":"a","operator":"Bogus"}]}}}`
	if _, err := c.RolloutHistory(ctx, deploy, "default", "d"); err == nil || !strings.Contains(err.Error(), "selector") {
		t.Fatalf("bad selector: %v", err)
	}
	workload = `{"metadata":{"name":"d","namespace":"default","uid":"u"}}`
	listCode, list = http.StatusForbidden, `{"kind":"Status","code":403}`
	if _, err := c.RolloutHistory(ctx, deploy, "default", "d"); err == nil {
		t.Fatal("refused list: no error")
	}
	listCode = http.StatusOK
	list = `{"metadata":{},"items":[{"metadata":{"name":"other","ownerReferences":[{"controller":true,"uid":"x"}],"annotations":{"deployment.kubernetes.io/revision":"1"}},"spec":{"template":{}}}]}`
	h, err := c.RolloutHistory(ctx, deploy, "default", "d")
	if err != nil || len(h.Revisions) != 0 {
		t.Fatalf("another owner's: %+v %v", h, err)
	}
}

func TestRevisionOfRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		o          string
		deployment bool
	}{
		"bad revision annotation": {`{"metadata":{"annotations":{"deployment.kubernetes.io/revision":"x"}}}`, true},
		"no revision":             {`{"metadata":{}}`, false},
		"fractional revision":     {`{"metadata":{},"revision":1.5}`, false},
		"no template":             {`{"metadata":{},"revision":2,"data":{}}`, false},
	} {
		dec := json.NewDecoder(strings.NewReader(tc.o))
		dec.UseNumber()
		var o Object
		if err := dec.Decode(&o); err != nil {
			t.Fatal(err)
		}
		if _, ok := revisionOf(o, tc.deployment); ok {
			t.Errorf("%s: accepted", name)
		}
	}
	h := &History{}
	h.markCurrent(true) // nothing to mark
	if len(h.Revisions) != 0 {
		t.Fatal("revisions appeared")
	}
}
