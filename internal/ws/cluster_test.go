package ws

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/kube"
)

// clusterServer serves sockets whose identity names the cluster in the query
// (?cluster=), over one hub and one fake streamer.
func clusterServer(t *testing.T, src *fakeSource, fs *fakeStreamer) (*httptest.Server, *Handler, *Hub) {
	t.Helper()
	h := testHub(src)
	t.Cleanup(h.Close)
	srv := httptest.NewServer(nil)
	hd := &Handler{
		Hub: h, Origin: srv.URL, MaxSubs: 8, ExecEnabled: true, Dev: true,
		Identify: func(r *http.Request) (kube.Identity, error) {
			return kube.Identity{Username: "u", Groups: []string{"k9w:super-admin"}, Cluster: r.URL.Query().Get("cluster")}, nil
		},
		Streams: func(kube.Identity) (Streamer, error) { return fs, nil },
	}
	srv.Config.Handler = hd
	t.Cleanup(srv.Close)
	return srv, hd, h
}

func dialCluster(t *testing.T, srv *httptest.Server, cluster string) *websocket.Conn {
	t.Helper()
	c, _, err := dial(t, srv.URL+"/?cluster="+cluster, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

// waitFrame reads frames until one matches, for at most 3 s.
func waitFrame(t *testing.T, c *websocket.Conn, match func(frame) bool) frame {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		f, _, ok := readAny(t, c, time.Until(deadline))
		if !ok {
			break
		}
		if match(f) {
			return f
		}
	}
	t.Fatal("the frame did not come")
	return frame{}
}

// TestCloseClusterEndsWatchesLogsAndShells: when a cluster is removed (or its
// credentials change), its watches, log streams and shells end at once, each
// with an unknown_cluster err frame; another cluster's sockets are not touched.
func TestCloseClusterEndsWatchesLogsAndShells(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	logCtx := make(chan context.Context, 2)
	fs := &fakeStreamer{logs: func(ctx context.Context, _, _ string, _ kube.LogOptions) (io.ReadCloser, error) {
		logCtx <- ctx
		pr, pw := io.Pipe()
		go func() { <-ctx.Done(); pw.Close() }()
		return pr, nil
	}}
	srv, hd, hub := clusterServer(t, src, fs)

	prod, other := dialCluster(t, srv, "prod"), dialCluster(t, srv, "other")
	write(t, prod, `{"op":"sub","id":"w","gvr":"_/v1/pods","ns":"default"}`)
	write(t, prod, `{"op":"logs","id":"l","ns":"default","pod":"p","container":"app","follow":true}`)
	write(t, prod, `{"op":"exec","id":"x","ns":"default","pod":"p","container":"app","command":["sh"]}`)
	write(t, other, `{"op":"sub","id":"w","gvr":"_/v1/pods","ns":"default"}`)
	waitFrame(t, prod, func(f frame) bool { return f.ID == "w" && f.T == "rows" })
	waitFrame(t, other, func(f frame) bool { return f.ID == "w" && f.T == "rows" })
	var lctx context.Context
	select {
	case lctx = <-logCtx:
	case <-time.After(3 * time.Second):
		t.Fatal("the log stream did not start")
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(fs.execs()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(fs.execs()) == 0 {
		t.Fatal("the shell did not start")
	}
	if got := hub.Watches(); got != 2 {
		t.Fatalf("%d watches before, want 2", got)
	}

	hd.CloseCluster("prod")

	got := map[string]frame{}
	for len(got) < 3 {
		f := waitFrame(t, prod, func(f frame) bool { return f.T == "err" })
		got[f.ID] = f
	}
	for _, id := range []string{"w", "l", "x"} {
		f, ok := got[id]
		if !ok || f.Code != 404 || f.Reason != "unknown_cluster" || f.Message == "" {
			t.Errorf("stream %s: %+v", id, f)
		}
	}
	select {
	case <-lctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the log stream was not cancelled")
	}
	select {
	case <-fs.execs()[0].Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the shell was not cancelled")
	}
	if got := hub.Watches(); got != 1 {
		t.Fatalf("%d watches left, want the other cluster's one", got)
	}
	// The other cluster's socket heard nothing and still works: a new
	// subscription answers, and no err frame came before it.
	write(t, other, `{"op":"sub","id":"w2","gvr":"_/v1/pods","ns":"kube-system"}`)
	waitFrame(t, other, func(f frame) bool {
		if f.T == "err" {
			t.Fatalf("another cluster got %+v", f)
		}
		return f.ID == "w2" && f.T == "rows"
	})
}

// A watch that no one listens to any more, only kept for a while, is dropped too.
func TestCloseClusterDropsLingeringWatchesAndStats(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	srv, hd, hub := clusterServer(t, src, &fakeStreamer{})
	c := dialCluster(t, srv, "prod")
	write(t, c, `{"op":"sub","id":"w","gvr":"_/v1/pods","ns":"default"}`)
	write(t, c, `{"op":"stats","id":"s"}`)
	seen := map[string]bool{}
	waitFrame(t, c, func(f frame) bool {
		if (f.ID == "w" && f.T == "rows") || (f.ID == "s" && f.T == "stats") {
			seen[f.ID] = true
		}
		return seen["w"] && seen["s"]
	})
	write(t, c, `{"op":"unsub","id":"w"}`)
	write(t, c, `{"op":"unsub","id":"s"}`)
	deadline := time.Now().Add(2 * time.Second)
	for hub.Watches() != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if hub.Watches() != 1 || hub.StatsPolls() != 1 {
		t.Fatalf("watches %d, polls %d: they should be lingering", hub.Watches(), hub.StatsPolls())
	}
	hd.CloseCluster("prod")
	if hub.Watches() != 0 || hub.StatsPolls() != 0 {
		t.Fatalf("watches %d, polls %d after the cluster went", hub.Watches(), hub.StatsPolls())
	}
}

// The primary cluster is "" in an identity; CloseCluster("") ends its streams
// and leaves the stored clusters alone.
func TestCloseClusterPrimary(t *testing.T) {
	srv, hd, hub := clusterServer(t, newFakeSource([]kube.Row{testRow("u1", "a", "x")}), &fakeStreamer{})
	prim, prod := dialCluster(t, srv, ""), dialCluster(t, srv, "prod")
	write(t, prim, `{"op":"sub","id":"w","gvr":"_/v1/pods","ns":"default"}`)
	write(t, prod, `{"op":"sub","id":"w","gvr":"_/v1/pods","ns":"default"}`)
	waitFrame(t, prim, func(f frame) bool { return f.T == "rows" })
	waitFrame(t, prod, func(f frame) bool { return f.T == "rows" })
	hd.CloseCluster("")
	f := waitFrame(t, prim, func(f frame) bool { return f.T == "err" })
	if f.Reason != "unknown_cluster" {
		t.Fatalf("%+v", f)
	}
	if hub.Watches() != 1 {
		t.Fatalf("%d watches", hub.Watches())
	}
}
