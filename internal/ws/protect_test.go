package ws

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// A socket refuses subscriptions, logs and shells in a protected namespace
// before anything reaches the API server.
func TestProtectedNamespaceOps(t *testing.T) {
	fs := &fakeStreamer{}
	var asked []string
	c, _ := streamServer(t, fs, func(h *Handler) {
		h.ExecEnabled, h.Dev = true, true
		h.Protect = func(_ kube.Identity, _, op, ns, _ string) string {
			asked = append(asked, op+" "+ns)
			if ns == "k9w" {
				return "namespace k9w is protected: k9w:super-admin only"
			}
			return ""
		}
	})
	for _, msg := range []string{
		`{"op":"sub","id":"1","gvr":"v1/secrets","ns":"k9w"}`,
		`{"op":"logs","id":"2","ns":"k9w","pod":"p","container":"c"}`,
		`{"op":"exec","id":"3","ns":"k9w","pod":"p","container":"c","command":["sh"],"cols":80,"rows":24}`,
	} {
		write(t, c, msg)
		f := readFrame(t, c)
		if f.T != "err" || f.Code != http.StatusForbidden || f.Reason != "namespace_protected" {
			t.Fatalf("%s: got %+v", msg, f)
		}
	}
	if len(fs.execs()) != 0 {
		t.Fatal("exec reached the API")
	}
	if len(asked) != 3 {
		t.Fatalf("asked %v", asked)
	}
	// Another namespace goes on.
	write(t, c, `{"op":"exec","id":"4","ns":"default","pod":"p","container":"c","command":["sh"],"cols":80,"rows":24}`)
	stdinFrame(t, c, "4", "exit 0\n")
	if f := readFrame(t, c); f.T != "exit" {
		t.Fatalf("got %+v", f)
	}
}

// The hub drops rows of hidden namespaces from every table it serves.
func TestHubHidesRows(t *testing.T) {
	row := func(uid, ns string) kube.Row {
		r := testRow(uid, uid, "x")
		r.Object.Metadata.Namespace = ns
		return r
	}
	src := newFakeSource([]kube.Row{row("u-open", "default"), row("u-secret", "k9w")})
	h := testHub(src)
	t.Cleanup(h.Close)
	h.SetHidden(func(id kube.Identity, _ kube.GVR) func(ns, name string) bool {
		if id.Username != "eve" {
			return nil
		}
		return func(ns, _ string) bool { return ns == "k9w" }
	})
	seen := func(user string) string {
		var mu sync.Mutex
		var all strings.Builder
		done := make(chan struct{})
		var once sync.Once
		s := &Sub{ID: "s", Send: func(f []byte) {
			mu.Lock()
			all.Write(f)
			mu.Unlock()
			if strings.Contains(string(f), "u-open") {
				once.Do(func() { close(done) })
			}
		}}
		if err := h.Subscribe(kube.Identity{Username: user}, pods, "", s); err != nil {
			t.Fatal(err)
		}
		waitFor(t, done, "rows")
		h.Unsubscribe(s)
		mu.Lock()
		defer mu.Unlock()
		return all.String()
	}
	if got := seen("eve"); strings.Contains(got, "u-secret") {
		t.Fatalf("eve sees a hidden row: %s", got)
	}
	if got := seen("root"); !strings.Contains(got, "u-secret") {
		t.Fatalf("an unfiltered identity lost a row: %s", got)
	}
}

// Two identities with the same key (same impersonated groups) but another
// protect decision, because the account's own groups differ, never share a
// watch: the second one still gets the filter, whether the first watch is
// still subscribed or lingering.
func TestHubDoesNotShareAWatchAcrossProtectDecisions(t *testing.T) {
	row := func(uid, ns string) kube.Row {
		r := testRow(uid, uid, "x")
		r.Object.Metadata.Namespace = ns
		return r
	}
	src := newFakeSource([]kube.Row{row("u-open", "default"), row("u-secret", "k9w")})
	h := testHub(src)
	t.Cleanup(h.Close)
	h.SetHidden(func(id kube.Identity, _ kube.GVR) func(ns, name string) bool {
		if slices.Contains(id.Member, "k9w:super-admin") {
			return nil
		}
		return func(ns, _ string) bool { return ns == "k9w" }
	})
	groups := []string{"k9w:super-admin"} // impersonated by both
	admin := kube.Identity{Username: "u", Groups: groups, Member: []string{"k9w:super-admin"}}
	demoted := kube.Identity{Username: "u", Groups: groups, Member: []string{"team-a"}}
	if admin.Key() != demoted.Key() {
		t.Fatal("the test needs identities with the same key")
	}
	sub := func(id kube.Identity) (*Sub, func() string) {
		var mu sync.Mutex
		var all strings.Builder
		done := make(chan struct{})
		var once sync.Once
		s := &Sub{ID: "s", Send: func(f []byte) {
			mu.Lock()
			all.Write(f)
			mu.Unlock()
			if strings.Contains(string(f), "u-open") {
				once.Do(func() { close(done) })
			}
		}}
		if err := h.Subscribe(id, pods, "", s); err != nil {
			t.Fatal(err)
		}
		waitFor(t, done, "rows")
		return s, func() string {
			mu.Lock()
			defer mu.Unlock()
			return all.String()
		}
	}
	a, seenA := sub(admin)
	if !strings.Contains(seenA(), "u-secret") {
		t.Fatalf("the admin lost a row: %s", seenA())
	}
	// While the admin's watch is subscribed ...
	d, seenD := sub(demoted)
	if got := seenD(); strings.Contains(got, "u-secret") {
		t.Fatalf("a non-admin got a protected row from the admin's watch: %s", got)
	}
	h.Unsubscribe(d)
	// ... and while it lingers.
	h.Unsubscribe(a)
	d, seenD = sub(demoted)
	defer h.Unsubscribe(d)
	if got := seenD(); strings.Contains(got, "u-secret") {
		t.Fatalf("a non-admin got a protected row from a lingering watch: %s", got)
	}
}
