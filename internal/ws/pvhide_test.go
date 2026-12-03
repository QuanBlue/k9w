package ws

import (
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// authz-7 of assessment 1: a PersistentVolume bound to a claim in a protected
// namespace named it in the CLAIM column; the row is hidden with the claim's
// namespace now.
func TestHubHidesVolumesOfHiddenClaims(t *testing.T) {
	pv := func(uid, claimNS string) kube.Row {
		r := testRow(uid, uid, "x")
		r.Object.Metadata.Namespace = "" // cluster-scoped
		r.ClaimNamespace = claimNS
		return r
	}
	src := newFakeSource([]kube.Row{pv("u-open", "default"), pv("u-secret", "k9w"), pv("u-free", "")})
	h := testHub(src)
	t.Cleanup(h.Close)
	h.SetHidden(func(kube.Identity, kube.GVR) func(ns, name string) bool {
		return func(ns, _ string) bool { return ns == "k9w" }
	})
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
	if err := h.Subscribe(kube.Identity{Username: "eve"}, kube.PVsGVR, "", s); err != nil {
		t.Fatal(err)
	}
	waitFor(t, done, "rows")
	h.Unsubscribe(s)
	mu.Lock()
	got := all.String()
	mu.Unlock()
	if strings.Contains(got, "u-secret") || !strings.Contains(got, "u-free") {
		t.Fatalf("rows: %s", got)
	}
}

// A row that becomes hidden by an update (a volume gets bound) leaves the
// table as a delete.
func TestUpdateThatHidesARowDeletesIt(t *testing.T) {
	w := &watch{
		hide:    func(ns, _ string) bool { return ns == "k9w" },
		pending: map[string]pend{},
		table:   map[string]entry{"u1": {uid: "u1", name: "pv1"}},
	}
	w.apply(msg{event: kube.Modified, rows: []entry{{uid: "u1", name: "pv1", claimNS: "k9w"}}})
	if p, ok := w.pending["u1"]; !ok || !p.deleted {
		t.Fatalf("pending %+v", w.pending)
	}
	w.apply(msg{event: kube.Modified, rows: []entry{{uid: "u2", name: "pv2", claimNS: "default"}}})
	if p := w.pending["u2"]; p.deleted {
		t.Fatal("a visible update counts as a delete")
	}
}
