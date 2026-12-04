package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

func testClient(t *testing.T, h http.Handler) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewDevFactoryForConfig(&rest.Config{Host: srv.URL}).For(DevIdentity())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const tableCT = "application/json;as=Table;v=v1;g=meta.k8s.io"

func tablePage(rv, cont string, names ...string) string {
	rows := ""
	for i, n := range names {
		if i > 0 {
			rows += ","
		}
		rows += fmt.Sprintf(`{"cells":[%q,"1/1",3],"object":{"kind":"PartialObjectMetadata","metadata":{"name":%q,"namespace":"default","uid":"uid-%s","resourceVersion":"5","managedFields":[{"manager":"x"}]}}}`, n, n, n)
	}
	return fmt.Sprintf(`{"kind":"Table","apiVersion":"meta.k8s.io/v1","metadata":{"resourceVersion":%q,"continue":%q},"columnDefinitions":[{"name":"Name","type":"string","format":"name","priority":0},{"name":"Ready","type":"string","priority":0},{"name":"Restarts","type":"integer","priority":1}],"rows":[%s]}`, rv, cont, rows)
}

func TestParseGVR(t *testing.T) {
	tests := []struct {
		in   string
		want GVR
		err  bool
	}{
		{"v1/pods", GVR{"", "v1", "pods"}, false},
		{"_/v1/pods", GVR{"", "v1", "pods"}, false},
		{"apps/v1/deployments", GVR{"apps", "v1", "deployments"}, false},
		{"cert-manager.io/v1/certificates", GVR{"cert-manager.io", "v1", "certificates"}, false},
		{"pods", GVR{}, true},
		{"", GVR{}, true},
		{"a/b/c/d", GVR{}, true},
		{"/v1/pods", GVR{}, true},
		{"v1/", GVR{}, true},
		{"apps/v1/../secrets", GVR{}, true},
		{"apps/v1/Pods", GVR{}, true},
		{"apps/v1/pods?x=1", GVR{}, true},
		{"apps/v1/pods%2f", GVR{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseGVR(tt.in)
			if (err != nil) != tt.err {
				t.Fatalf("err = %v, want err=%v", err, tt.err)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestValidNamespace(t *testing.T) {
	for ns, ok := range map[string]bool{"": true, "default": true, "kube-system": true, "a": true,
		"Default": false, "../x": false, "a/b": false, "-a": false, "a.b": false} {
		if ValidNamespace(ns) != ok {
			t.Errorf("ValidNamespace(%q) = %v", ns, !ok)
		}
	}
}

func TestIdentityKey(t *testing.T) {
	a := Identity{Username: "alice", Groups: []string{"k9w:viewer", "k9w:editor"}}
	b := Identity{Username: "alice", Groups: []string{"k9w:editor", "k9w:viewer"}}
	if a.Key() != b.Key() {
		t.Fatal("group order must not change the key")
	}
	distinct := []Identity{
		a,
		{Username: "alice"},
		{Username: "alice", Groups: []string{"k9w:viewer"}},
		{Username: "bob", Groups: []string{"k9w:viewer", "k9w:editor"}},
		{Username: "alice\x00k9w:viewer"},
		DevIdentity(),
		{Username: "dev"},
	}
	seen := map[string]int{}
	for i, id := range distinct {
		if j, ok := seen[id.Key()]; ok {
			t.Fatalf("identities %d and %d share key %q", i, j, id.Key())
		}
		seen[id.Key()] = i
	}
}

func TestFactoryFailsClosedForUsers(t *testing.T) {
	f := NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	for _, id := range []Identity{{Username: "alice", Groups: []string{"k9w:admin"}}, {Username: "dev"}} {
		if _, err := f.For(id); !errors.Is(err, ErrNoImpersonation) {
			t.Fatalf("For(%+v) err = %v, want ErrNoImpersonation", id, err)
		}
	}
	nonDev := &Factory{base: &rest.Config{Host: "http://127.0.0.1:1"}}
	if _, err := nonDev.For(DevIdentity()); !errors.Is(err, ErrNoImpersonation) {
		t.Fatalf("non-dev factory err = %v", err)
	}
}

func TestListTable(t *testing.T) {
	var calls int
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/v1/namespaces/kube-system/configmaps" {
			t.Errorf("path %q", r.URL.Path)
		}
		if got := r.Header.Get("Accept"); got != "application/json;as=Table;v=v1;g=meta.k8s.io,application/json" {
			t.Errorf("accept %q", got)
		}
		q := r.URL.Query()
		if q.Get("includeObject") != "Metadata" || q.Get("limit") != "500" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", tableCT)
		if q.Get("continue") == "" {
			io.WriteString(w, tablePage("10", "tok", "a", "b"))
		} else {
			if q.Get("continue") != "tok" {
				t.Errorf("continue %q", q.Get("continue"))
			}
			io.WriteString(w, tablePage("10", "", "c"))
		}
	}))
	gvr := GVR{Version: "v1", Resource: "configmaps"}
	p1, err := c.ListTable(context.Background(), gvr, "kube-system", Selectors{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(p1.Rows) != 2 || p1.Metadata.Continue != "tok" || len(p1.Columns) != 3 {
		t.Fatalf("page 1: %+v", p1)
	}
	if m := p1.Rows[0].Meta(); m.UID != "uid-a" || m.Name != "a" || m.Namespace != "default" {
		t.Fatalf("meta %+v", m)
	}
	if string(p1.Rows[0].Cells[2]) != "3" || string(p1.Rows[0].Cells[0]) != `"a"` {
		t.Fatalf("cells %s", p1.Rows[0].Cells)
	}
	p2, err := c.ListTable(context.Background(), gvr, "kube-system", Selectors{}, p1.Metadata.Continue)
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Rows) != 1 || p2.Metadata.Continue != "" || calls != 2 {
		t.Fatalf("page 2: %+v calls=%d", p2, calls)
	}
}

func TestListTableRejectsFullObjects(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"kind":"PodList","items":[{"metadata":{"name":"x"}}]}`)
	}))
	_, err := c.ListTable(context.Background(), GVR{Version: "v1", Resource: "pods"}, "", Selectors{}, "")
	se, ok := AsStatus(err)
	if !ok || se.Code != http.StatusNotAcceptable {
		t.Fatalf("err = %v", err)
	}
}

func TestStatusPassThrough(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"kind":"Status","status":"Failure","message":"pods is forbidden: User \"x\" cannot list","reason":"Forbidden","code":403}`)
	}))
	_, err := c.ListTable(context.Background(), GVR{Group: "apps", Version: "v1", Resource: "deployments"}, "default", Selectors{}, "")
	se, ok := AsStatus(err)
	if !ok || se.Code != 403 || se.Reason != "Forbidden" || se.Message == "" {
		t.Fatalf("err = %#v", err)
	}
}

func TestWatchTable(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/apis/apps/v1/deployments" || q.Get("watch") != "1" || q.Get("resourceVersion") != "42" || q.Get("includeObject") != "Metadata" {
			t.Errorf("request %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		if q.Get("timeoutSeconds") == "" {
			t.Error("missing timeoutSeconds")
		}
		w.Header().Set("Content-Type", tableCT)
		row := func(n string) string {
			return fmt.Sprintf(`{"kind":"Table","rows":[{"cells":[%q],"object":{"metadata":{"name":%q,"uid":"u-%s","resourceVersion":"43"}}}]}`, n, n, n)
		}
		fmt.Fprintf(w, `{"type":"ADDED","object":%s}`+"\n", row("a"))
		fmt.Fprintf(w, `{"type":"BOOKMARK","object":{"kind":"Table","metadata":{"resourceVersion":"44"}}}`+"\n")
		fmt.Fprintf(w, `{"type":"MODIFIED","object":%s}`+"\n", row("a"))
		fmt.Fprintf(w, `{"type":"DELETED","object":%s}`+"\n", row("a"))
		fmt.Fprintf(w, `{"type":"ERROR","object":{"kind":"Status","code":410,"reason":"Expired","message":"too old resource version"}}`+"\n")
	}))
	wt, err := c.WatchTable(context.Background(), GVR{Group: "apps", Version: "v1", Resource: "deployments"}, "", Selectors{}, "42")
	if err != nil {
		t.Fatal(err)
	}
	defer wt.Close()
	for _, want := range []EventType{Added, Modified, Deleted} {
		ev, err := wt.Next()
		if err != nil {
			t.Fatal(err)
		}
		if ev.Type != want || len(ev.Rows) != 1 || ev.Rows[0].Meta().UID != "u-a" {
			t.Fatalf("event %+v, want %s", ev, want)
		}
	}
	_, err = wt.Next()
	if se, ok := AsStatus(err); !ok || se.Code != 410 {
		t.Fatalf("err = %v, want 410", err)
	}
}

func TestWatchCleanEOF(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", tableCT)
	}))
	wt, err := c.WatchTable(context.Background(), GVR{Version: "v1", Resource: "pods"}, "default", Selectors{}, "1")
	if err != nil {
		t.Fatal(err)
	}
	defer wt.Close()
	if _, err := wt.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want EOF", err)
	}
}

func TestNamespacesPaginates(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("continue") == "" {
			io.WriteString(w, `{"metadata":{"continue":"n"},"items":[{"metadata":{"name":"default"}}]}`)
			return
		}
		io.WriteString(w, `{"metadata":{},"items":[{"metadata":{"name":"kube-system"}}]}`)
	}))
	ns, err := c.Namespaces(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ns) != "[default kube-system]" {
		t.Fatalf("got %v", ns)
	}
}

func TestResourcesAggregated(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json;g=apidiscovery.k8s.io;v=v2;as=APIGroupDiscoveryList")
		switch r.URL.Path {
		case "/api":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[
				{"resource":"pods","responseKind":{"kind":"Pod"},"scope":"Namespaced","shortNames":["po"],"verbs":["get","list","watch"],"categories":["all"],"subresources":[{"subresource":"log"}]},
				{"resource":"bindings","responseKind":{"kind":"Binding"},"scope":"Namespaced","verbs":["create"]},
				{"resource":"nodes","responseKind":{"kind":"Node"},"scope":"Cluster","shortNames":["no"],"verbs":["list"]}]}]}]}`)
		case "/apis":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{"name":"apps"},"versions":[
				{"version":"v1","resources":[{"resource":"deployments","responseKind":{"kind":"Deployment"},"scope":"Namespaced","shortNames":["deploy"],"verbs":["get","list"],"subresources":[{"subresource":"status"},{"subresource":"scale"}]}]},
				{"version":"v1beta1","resources":[
					{"resource":"deployments","responseKind":{"kind":"Deployment"},"scope":"Namespaced","verbs":["list"]},
					{"resource":"olds","responseKind":{"kind":"Old"},"scope":"Namespaced","verbs":["list"]}]}]},
				{"metadata":{"name":"stable.example.com"},"versions":[{"version":"v1","resources":[
					{"resource":"crontabs","responseKind":{"kind":"CronTab"},"scope":"Namespaced","shortNames":["ct"],"verbs":["list","watch"]}]}]}]}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	rs, err := c.Resources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(rs)
	// Not listable (bindings) is left out; deployments appear once, in the
	// preferred version; a resource only in an older version is kept.
	// Only deployments declare a scale subresource.
	want := "[{ v1 nodes Node [no] false [list] [] false false} { v1 pods Pod [po] true [get list watch] [all] false false} " +
		"{apps v1 deployments Deployment [deploy] true [get list] [] true true} {apps v1beta1 olds Old [] true [list] [] false false} " +
		"{helm.k9w.io v1 helm Helm [chart charts] true [get list watch delete] [] false false} {stable.example.com v1 crontabs CronTab [ct] true [list watch] [] false false}]"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}

	// Cached: no new requests.
	n := calls.Load()
	if _, err := c.Resources(context.Background()); err != nil || calls.Load() != n {
		t.Fatalf("discovery not cached: %v calls %d -> %d", err, n, calls.Load())
	}
	for _, tt := range []struct {
		gvr               GVR
		namespaced, found bool
	}{
		{GVR{"", "v1", "nodes"}, false, true},
		{GVR{"", "v1", "pods"}, true, true},
		{GVR{"apps", "v1beta1", "deployments"}, true, true},
		{GVR{"", "v1", "nope"}, false, false},
	} {
		ns, found, err := c.Scope(context.Background(), tt.gvr)
		if err != nil || ns != tt.namespaced || found != tt.found {
			t.Errorf("Scope(%v) = %v %v %v", tt.gvr, ns, found, err)
		}
	}
	c.discMu.Lock()
	c.discAt = time.Now().Add(-2 * DiscoveryTTL)
	c.discMu.Unlock()
	if _, err := c.Resources(context.Background()); err != nil || calls.Load() == n {
		t.Fatal("expired discovery not refreshed")
	}
}

func TestDiscoveryCachePerIdentity(t *testing.T) {
	var users []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		users = append(users, r.Header.Get("Impersonate-User")+"/"+r.Header.Get("Impersonate-Extra-K9w.io%2fuser"))
		mu.Unlock()
		io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[]}`)
	}))
	defer srv.Close()
	f, err := NewImpersonatingFactory(&rest.Config{Host: srv.URL}, "test", DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"alice", "bob", "alice"} {
		c, err := f.For(Identity{Username: u, Groups: []string{"k9w:viewer"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Resources(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	// Two requests (/api, /apis) per identity; the second alice call is cached.
	if fmt.Sprint(users) != "[k9w:install:local/alice k9w:install:local/alice k9w:install:local/bob k9w:install:local/bob]" {
		t.Fatalf("requests by %v", users)
	}
}

func TestResourcesLegacyFallback(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			io.WriteString(w, `{"kind":"APIVersions","versions":["v1"]}`)
		case "/apis":
			io.WriteString(w, `{"kind":"APIGroupList","groups":[{"name":"apps","versions":[{"version":"v1"},{"version":"v1beta1"}],"preferredVersion":{"groupVersion":"apps/v1","version":"v1"}},{"name":"broken.io","preferredVersion":{"version":"v1"}}]}`)
		case "/api/v1":
			io.WriteString(w, `{"resources":[{"name":"pods","kind":"Pod","namespaced":true,"shortNames":["po"],"verbs":["list"],"categories":["all"]},{"name":"pods/log","kind":"Pod","namespaced":true},{"name":"bindings","kind":"Binding","namespaced":true,"verbs":["create"]}]}`)
		case "/apis/apps/v1":
			io.WriteString(w, `{"resources":[{"name":"deployments","kind":"Deployment","namespaced":true,"verbs":["list"]},{"name":"deployments/scale","kind":"Scale","namespaced":true,"verbs":["get","patch"]}]}`)
		case "/apis/apps/v1beta1":
			io.WriteString(w, `{"resources":[{"name":"deployments","kind":"Deployment","namespaced":true,"verbs":["list"]},{"name":"olds","kind":"Old","namespaced":true,"verbs":["list"]}]}`)
		case "/apis/broken.io/v1":
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	rs, err := c.Resources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(rs)
	want := "[{ v1 pods Pod [po] true [list] [all] false false} {apps v1 deployments Deployment [] true [list] [] true false} {apps v1beta1 olds Old [] true [list] [] false false} {helm.k9w.io v1 helm Helm [chart charts] true [get list watch delete] [] false false}]"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestKeepLastApplied(t *testing.T) {
	const key = "kubectl.kubernetes.io/last-applied-configuration"
	live := Object{"metadata": map[string]any{"annotations": map[string]any{key: "L"}}}
	for _, tt := range []struct {
		name      string
		obj, want string
	}{
		{"no annotations", `{"metadata":{}}`, `{"metadata":{"annotations":{"` + key + `":"L"}}}`},
		{"others kept", `{"metadata":{"annotations":{"a":"b"}}}`, `{"metadata":{"annotations":{"a":"b","` + key + `":"L"}}}`},
		{"own value wins", `{"metadata":{"annotations":{"` + key + `":"M"}}}`, `{"metadata":{"annotations":{"` + key + `":"M"}}}`},
		{"not a mapping", `{"metadata":{"annotations":"x"}}`, `{"metadata":{"annotations":"x"}}`},
	} {
		var obj Object
		if err := json.Unmarshal([]byte(tt.obj), &obj); err != nil {
			t.Fatal(err)
		}
		KeepLastApplied(obj, live)
		if got, _ := json.Marshal(obj); string(got) != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}
