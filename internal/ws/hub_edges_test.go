package ws

import (
	"context"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

type cachedScopeSource struct{ *fakeSource }

func (cachedScopeSource) ScopeCached(kube.GVR) (namespaced, found, cached bool) {
	return false, true, true
}

// A cluster-scoped resource asked for under a namespace shares the
// cluster-wide watch.
func TestCachedScopeSharesTheClusterWideWatch(t *testing.T) {
	src := cachedScopeSource{newFakeSource()}
	h := NewHub(func(kube.Identity) (Source, error) { return src, nil }, HubOptions{Linger: time.Second})
	t.Cleanup(h.Close)
	gvr := kube.GVR{Version: "v1", Resource: "nodes"}
	for _, ns := range []string{"team", ""} {
		if err := h.Subscribe(kube.DevIdentity(), gvr, ns, &Sub{ID: "n" + ns, Send: func([]byte) {}}); err != nil {
			t.Fatal(err)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.watches) != 1 {
		t.Fatalf("%d watches", len(h.watches))
	}
}

// Only rows carry the time they were read; other held frames are replayed as
// they are.
func TestHeldFramesThatAreNotRows(t *testing.T) {
	now := time.UnixMilli(5000)
	w := &watch{hub: &Hub{now: func() time.Time { return now }}, subs: map[*Sub]struct{}{}}
	s := &Sub{replaying: true}
	w.subs[s] = struct{}{}
	w.broadcastFrames(false, []byte(`{"t":"stale"}`), []byte(`{"t":"diff"}`))
	if len(s.backlog) != 2 || s.backlog[0].at != 0 || s.backlog[1].at != 5000 {
		t.Fatalf("%+v", s.backlog)
	}
	before := time.Now().UnixMilli()
	if got := (&watch{}).nowMilli(); got < before {
		t.Fatalf("clock %d", got)
	}
}

type droppingMetrics struct {
	MetricsSource
	drop func()
}

func (m droppingMetrics) NodeMetrics(context.Context, kube.Selectors) (map[string]kube.Usage, error) {
	m.drop()
	return nil, context.DeadlineExceeded
}

// Figures read for a cluster that was dropped meanwhile are thrown away.
func TestStatsOfADroppedClusterAreDiscarded(t *testing.T) {
	h := testHub(newFakeSource())
	t.Cleanup(h.Close)
	st := &statsPoll{subs: map[*Sub]struct{}{{ID: "s"}: {}}}
	st.ms = droppingMetrics{drop: func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		st.closed = true
	}}
	h.runStats(context.Background(), st)
	if st.last != nil {
		t.Fatalf("kept %+v", st.last)
	}
}

func TestClosingDebugSessionsLeavesShellsOpen(t *testing.T) {
	c := unitConn(context.Background())
	defer c.cancel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shell := &ioStream{id: "sh", exec: true, ctx: ctx, cancel: cancel}
	c.streams["sh"] = shell
	c.closeDebug(false, "off")
	if c.streams["sh"] != shell || ctx.Err() != nil || len(queued(t, c)) != 0 {
		t.Fatal("the shell was closed")
	}
}

func TestDebugImageIsCheckedEvenWhenNotNeeded(t *testing.T) {
	m := ClientMsg{ID: "d", Mode: string(kube.DebugModeCopy), NS: "a", Pod: "p", Image: "bad image", Profile: "general", Copy: &DebugCopyMsg{AttachTo: "app"}}
	if _, _, msg := validateDebugMsg(m, []string{"sh"}); msg != "invalid image reference" {
		t.Fatalf("%q", msg)
	}
}
