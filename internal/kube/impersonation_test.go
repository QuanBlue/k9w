package kube

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/rest"
)

func impFactory(t *testing.T, host string) *Factory {
	t.Helper()
	f, err := NewImpersonatingFactory(&rest.Config{Host: host, BearerToken: "server-token"}, "test", DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestImpersonationRejects(t *testing.T) {
	f := impFactory(t, "http://127.0.0.1:1")
	tests := []struct {
		name string
		id   Identity
	}{
		{"empty username", Identity{Username: "", Groups: []string{"k9w:viewer"}}},
		{"username with colon", Identity{Username: "a:b"}},
		{"system user", Identity{Username: "system:admin"}},
		{"kube-admin style", Identity{Username: "system:kube-controller-manager"}},
		{"serviceaccount user", Identity{Username: "system:serviceaccount:kube-system:default"}},
		{"prefixed already", Identity{Username: "k9w:alice"}},
		{"username with space", Identity{Username: "al ice"}},
		{"username with newline", Identity{Username: "alice\n"}},
		{"username with NUL", Identity{Username: "alice\x00"}},
		{"username too long", Identity{Username: strings.Repeat("a", 129)}},
		{"invalid utf8", Identity{Username: "\xff"}},
		{"system:masters", Identity{Username: "alice", Groups: []string{"system:masters"}}},
		{"system:authenticated", Identity{Username: "alice", Groups: []string{"system:authenticated"}}},
		{"any system group", Identity{Username: "alice", Groups: []string{"system:nodes"}}},
		{"system group mixed case", Identity{Username: "alice", Groups: []string{"System:Masters"}}},
		{"serviceaccounts group", Identity{Username: "alice", Groups: []string{"system:serviceaccounts"}}},
		{"serviceaccount as group", Identity{Username: "alice", Groups: []string{"system:serviceaccount:kube-system:default"}}},
		{"group not in allowlist", Identity{Username: "alice", Groups: []string{"k9w:root"}}},
		{"allowed plus forbidden", Identity{Username: "alice", Groups: []string{"k9w:viewer", "system:masters"}}},
		{"empty group", Identity{Username: "alice", Groups: []string{""}}},
		{"group with space", Identity{Username: "alice", Groups: []string{" k9w:viewer"}}},
		{"dev identity", DevIdentity()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := f.For(tt.id)
			if err == nil || c != nil {
				t.Fatalf("For(%+v) accepted", tt.id)
			}
			if !IsIdentityError(err) {
				t.Fatalf("err %v is not an identity error", err)
			}
			if err := f.CheckIdentity(tt.id); err == nil {
				t.Fatal("CheckIdentity accepted")
			}
		})
	}
	for _, id := range []Identity{{Username: "alice"}, {Username: "bob.smith-2", Groups: []string{"k9w:super-admin", "k9w:viewer"}}} {
		if _, err := f.For(id); err != nil {
			t.Errorf("For(%+v): %v", id, err)
		}
	}
}

func TestImpersonatingFactoryConstruction(t *testing.T) {
	for _, groups := range [][]string{nil, {"system:masters"}, {"k9w:viewer", "system:authenticated"}, {""}, {"SYSTEM:x"}} {
		if _, err := NewImpersonatingFactory(&rest.Config{Host: "http://x"}, "", groups, 0); err == nil {
			t.Errorf("allowlist %q accepted", groups)
		}
	}
	cfg := &rest.Config{Host: "http://x", Impersonate: rest.ImpersonationConfig{UserName: "someone"}}
	if _, err := NewImpersonatingFactory(cfg, "", DefaultGroups, 0); err == nil {
		t.Error("base config that already impersonates accepted")
	}
}

func TestAllowlistCheckedOnEveryCall(t *testing.T) {
	f := impFactory(t, "http://127.0.0.1:1")
	ok := Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	c1, err := f.For(ok)
	if err != nil {
		t.Fatal(err)
	}
	if c2, _ := f.For(ok); c2 != c1 {
		t.Fatal("client not cached")
	}
	// Same user, now asking for more: refused even though a client is cached.
	if _, err := f.For(Identity{Username: "alice", Groups: []string{"k9w:viewer", "system:masters"}}); err == nil {
		t.Fatal("cached identity bypassed the group check")
	}
}

func TestClientCacheBounded(t *testing.T) {
	f, err := NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "", DefaultGroups, 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"a", "b", "c", "d", "e", "a"} {
		if _, err := f.For(Identity{Username: u}); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.cache.len(); n != 3 {
		t.Fatalf("cache holds %d clients, want 3", n)
	}
}

// TestGuardFailsClosed builds a client whose transport has the guard but no
// impersonation config, as a bug would. No request may reach the server.
func TestGuardFailsClosed(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	f := impFactory(t, srv.URL)
	c, err := f.For(Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
	if err != nil {
		t.Fatal(err)
	}
	broken := rest.CopyConfig(c.cfg)
	broken.Impersonate = rest.ImpersonationConfig{}
	bc, err := newClient(broken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bc.Namespaces(context.Background()); !errors.Is(err, ErrImpersonationHeaders) {
		t.Fatalf("err = %v, want ErrImpersonationHeaders", err)
	}
	// Different groups than the guard expects are refused as well.
	broken.Impersonate = rest.ImpersonationConfig{UserName: "k9w:alice", Groups: []string{"k9w:admin"}}
	bc, _ = newClient(broken)
	if err := bc.Ready(context.Background()); !errors.Is(err, ErrImpersonationHeaders) {
		t.Fatalf("err = %v", err)
	}
	if hits != 0 {
		t.Fatalf("%d requests reached the server", hits)
	}

	g := &impersonationGuard{next: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("guard let the request through")
		return nil, nil
	}), user: "k9w:install:x", account: "alice"}
	extra := "Impersonate-Extra-K9w.io%2fuser"
	for _, h := range []http.Header{
		{},
		{"Impersonate-User": {"k9w:install:y"}, extra: {"alice"}},
		{"Impersonate-User": {"k9w:alice"}, extra: {"alice"}},
		{"Impersonate-User": {"k9w:install:x", "k9w:install:x"}, extra: {"alice"}},
		{"Impersonate-User": {"k9w:install:x"}, "Impersonate-Group": {"system:masters"}, extra: {"alice"}},
		{"Impersonate-User": {"k9w:install:x"}, "Impersonate-Uid": {"1"}, extra: {"alice"}},
		// The extra is required, once, with the account's name.
		{"Impersonate-User": {"k9w:install:x"}},
		{"Impersonate-User": {"k9w:install:x"}, extra: {"bob"}},
		{"Impersonate-User": {"k9w:install:x"}, extra: {"alice", "bob"}},
		{"Impersonate-User": {"k9w:install:x"}, extra: {"alice"}, "Impersonate-Extra-Scopes": {"x"}},
		{"Impersonate-User": {"k9w:install:x"}, "Impersonate-Extra-Scopes": {"alice"}},
	} {
		req, _ := http.NewRequest("GET", "http://x/", nil)
		req.Header = h
		if _, err := g.RoundTrip(req); !errors.Is(err, ErrImpersonationHeaders) {
			t.Errorf("headers %v: err %v", h, err)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type seenReq struct {
	method, path string
	header       http.Header
}

// TestImpersonationHeadersOnTheWire checks the exact headers for every kind
// of request a user client makes.
func TestImpersonationHeadersOnTheWire(t *testing.T) {
	var mu sync.Mutex
	var seen []seenReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, seenReq{r.Method, r.URL.Path, r.Header.Clone()})
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/exec") && r.Method == "GET":
			// Not a Status: the client falls back to SPDY.
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, "no websockets here")
		case strings.HasSuffix(r.URL.Path, "/exec"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":403,"reason":"Forbidden","message":"pods \"p\" is forbidden: cannot create pods/exec"}`)
		case strings.HasSuffix(r.URL.Path, "/log"):
			io.WriteString(w, "line 1\n")
		case r.URL.Query().Get("watch") == "1":
			w.Header().Set("Content-Type", tableCT)
		case strings.HasSuffix(r.URL.Path, "/pods"):
			w.Header().Set("Content-Type", tableCT)
			io.WriteString(w, tablePage("1", ""))
		default:
			io.WriteString(w, `{"kind":"Pod","apiVersion":"v1","metadata":{"name":"p"}}`)
		}
	}))
	defer srv.Close()
	f := impFactory(t, srv.URL)
	c, err := f.For(Identity{Username: "alice", Groups: []string{"k9w:viewer", "k9w:editor"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pods := GVR{Version: "v1", Resource: "pods"}
	if _, err := c.ListTable(ctx, pods, "default", Selectors{}, ""); err != nil {
		t.Fatal("list:", err)
	}
	wt, err := c.WatchTable(ctx, pods, "default", Selectors{}, "1")
	if err != nil {
		t.Fatal("watch:", err)
	}
	wt.Close()
	if _, err := c.GetObject(ctx, pods, "default", "p"); err != nil {
		t.Fatal("get:", err)
	}
	rc, err := c.Logs(ctx, "default", "p", LogOptions{})
	if err != nil {
		t.Fatal("logs:", err)
	}
	rc.Close()
	var out bytes.Buffer
	_, err = c.Exec(ctx, "default", "p", ExecOptions{Command: []string{"sh"}, Stdin: strings.NewReader(""), Stdout: &out})
	if err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("exec err = %v, want the SPDY refusal", err)
	}

	mu.Lock()
	defer mu.Unlock()
	kinds := map[string]bool{}
	for _, s := range seen {
		h := s.header
		if got := h.Values("Impersonate-User"); !slices.Equal(got, []string{"k9w:install:local"}) {
			t.Errorf("%s %s: Impersonate-User %q", s.method, s.path, got)
		}
		if got := h.Values("Impersonate-Extra-K9w.io%2fuser"); !slices.Equal(got, []string{"alice"}) {
			t.Errorf("%s %s: Impersonate-Extra k9w.io/user %q", s.method, s.path, got)
		}
		if got := h.Values("Impersonate-Group"); !slices.Equal(got, []string{"k9w:editor", "k9w:viewer"}) {
			t.Errorf("%s %s: Impersonate-Group %q", s.method, s.path, got)
		}
		if h.Get("Authorization") != "Bearer server-token" {
			t.Errorf("%s %s: Authorization %q", s.method, s.path, h.Get("Authorization"))
		}
		switch {
		case strings.HasSuffix(s.path, "/exec") && s.method == "GET":
			kinds["exec-websocket"] = true
		case strings.HasSuffix(s.path, "/exec") && s.method == "POST":
			kinds["exec-spdy"] = true
		case strings.HasSuffix(s.path, "/log"):
			kinds["logs"] = true
		case strings.HasSuffix(s.path, "/pods/p"):
			kinds["get"] = true
		case strings.HasSuffix(s.path, "/pods"):
			kinds["list/watch"] = true
		}
	}
	for _, k := range []string{"exec-websocket", "exec-spdy", "logs", "get", "list/watch"} {
		if !kinds[k] {
			t.Errorf("no %s request seen (saw %d requests)", k, len(seen))
		}
	}
}

func TestExecRefusalKeepsStatus(t *testing.T) {
	var posts int
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts++
		}
		q := r.URL.Query()
		if q["command"][0] != "sh" || q["command"][1] != "-c" || q.Get("tty") != "true" || q.Get("stdin") != "true" || q.Get("container") != "app" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":403,"reason":"Forbidden","message":"nope"}`)
	}))
	_, err := c.Exec(context.Background(), "default", "p", ExecOptions{Container: "app", Command: []string{"sh", "-c"}, Stdin: strings.NewReader(""), Stdout: io.Discard})
	if se, ok := AsStatus(err); !ok || se.Code != 403 || se.Message != "nope" {
		t.Fatalf("err = %v", err)
	}
	if posts != 0 {
		t.Fatal("fell back to SPDY after an API refusal")
	}
}

func TestDevClientNotImpersonated(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k := range r.Header {
			if strings.HasPrefix(k, "Impersonate-") {
				t.Errorf("dev request carries %s", k)
			}
		}
		io.WriteString(w, "ok")
	}))
	if err := c.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSelectorsPassedThrough(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("labelSelector") != "app in (web,api),tier!=db" || q.Get("fieldSelector") != "spec.nodeName=n1" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", tableCT)
		io.WriteString(w, tablePage("1", ""))
	}))
	sel := Selectors{Label: "app in (web,api),tier!=db", Field: "spec.nodeName=n1"}
	if _, err := c.ListTable(context.Background(), GVR{Version: "v1", Resource: "pods"}, "", sel, ""); err != nil {
		t.Fatal(err)
	}
	wt, err := c.WatchTable(context.Background(), GVR{Version: "v1", Resource: "pods"}, "", sel, "1")
	if err != nil {
		t.Fatal(err)
	}
	wt.Close()
}
