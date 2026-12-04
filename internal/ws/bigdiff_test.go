package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// allRows is the rows of bigRows(pages, n, ...) with new cells, as the rows of
// one event: a change of the whole table, like a metrics poll.
func allRows(total, cell int, fill string) []kube.Row {
	var out []kube.Row
	for k := range total {
		out = append(out, testRow(fmt.Sprintf("u%05d", k), fmt.Sprintf("n%05d", k), strings.Repeat(fill, cell)))
	}
	return out
}

func TestDiffBodies(t *testing.T) {
	entries := func(prefix string, n, cell int) []entry {
		var out []entry
		for i := range n {
			out = append(out, mustEntry(t, fmt.Sprint(prefix, i), fmt.Sprint(prefix, i), strings.Repeat("x", cell)))
		}
		return out
	}
	dels := func(n int) []string {
		var out []string
		for i := range n {
			out = append(out, fmt.Sprint("d", i))
		}
		return out
	}
	tests := []struct {
		name     string
		add, upd []entry
		del      []string
		frames   int
	}{
		{name: "empty"},
		{name: "ordinary", add: entries("a", 2, 10), upd: entries("u", 3, 10), del: dels(1), frames: 1},
		{name: "one page", upd: entries("u", kube.PageSize, 10), frames: 1},
		{name: "by rows", add: entries("a", 400, 10), upd: entries("u", 800, 10), del: dels(10), frames: 3},
		{name: "by bytes", upd: entries("u", 5, maxDiffBytes/3), frames: 3},
		{name: "deletes", del: dels(2*kube.PageSize + 1), frames: 3},
		{name: "one row above the byte limit", add: entries("a", 2, maxDiffBytes+1), frames: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bodies := diffBodies(tt.add, tt.upd, tt.del)
			if len(bodies) != tt.frames {
				t.Fatalf("%d frames, want %d", len(bodies), tt.frames)
			}
			seen := map[string]int{}
			var add, upd, del int
			for _, b := range bodies {
				var f frame
				if err := json.Unmarshal(b, &f); err != nil || f.T != "diff" {
					t.Fatalf("%v: %.80s", err, b)
				}
				n := len(f.Add) + len(f.Upd) + len(f.Del)
				if n == 0 || n > kube.PageSize {
					t.Errorf("frame of %d rows", n)
				}
				if n > 1 && len(b) > maxDiffBytes+1024 {
					t.Errorf("frame of %d bytes", len(b))
				}
				add, upd, del = add+len(f.Add), upd+len(f.Upd), del+len(f.Del)
				for _, r := range append(append([]wireRow{}, f.Add...), f.Upd...) {
					seen[r.UID]++
				}
				for _, uid := range f.Del {
					seen[uid]++
				}
			}
			if add != len(tt.add) || upd != len(tt.upd) || del != len(tt.del) || len(seen) != add+upd+del {
				t.Errorf("add %d upd %d del %d, %d distinct", add, upd, del, len(seen))
			}
		})
	}
}

// waitHeld waits until n frames are held back for s.
func waitHeld(t *testing.T, h *Hub, s *Sub, n int) {
	t.Helper()
	h.mu.Lock()
	w := s.w
	h.mu.Unlock()
	got := 0
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		w.mu.Lock()
		got = len(s.backlog)
		w.mu.Unlock()
		if got == n {
			return
		}
	}
	t.Fatalf("%d frames held back, want %d", got, n)
}

// A change of a whole big table is sent frame by frame as the subscriber has
// room, and later changes follow it.
func TestLargeDiffIsPaced(t *testing.T) {
	src := newFakeSource(bigRows(3, 500, 10)...) // 1500 rows
	src.hold = make(chan struct{})               // subscribe before the first page, or the list is one snapshot
	h := testHub(src)
	t.Cleanup(h.Close)
	s, r := newSub(t, "1")
	gate := make(chan bool)
	t.Cleanup(func() { close(gate) })
	s.Wait = func() bool { return <-gate }
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s); err != nil {
		t.Fatal(err)
	}
	close(src.hold)
	if f := r.next(t); f.T != "cols" {
		t.Fatalf("got %+v", f)
	}
	for range 3 {
		gate <- true // the pages of the list are paced as well
		if f := r.next(t); f.T != "rows" {
			t.Fatalf("got %+v", f)
		}
	}
	st := stream(t, src)

	st.ev <- kube.Event{Type: kube.Modified, Rows: allRows(1500, 10, "y")}
	r.none(t, 100*time.Millisecond) // no room yet
	gate <- true
	if f := r.next(t); f.T != "diff" || len(f.Upd) != 500 {
		t.Fatalf("got %s with %d", f.T, len(f.Upd))
	}
	st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("new", "zzz", "x")}}
	waitHeld(t, h, s, 3)            // two frames of the large change, then this one
	r.none(t, 100*time.Millisecond) // behind the rest of the large change
	seen := 500
	for range 2 {
		gate <- true
		f := r.next(t)
		seen += len(f.Upd)
	}
	if seen != 1500 {
		t.Fatalf("%d rows updated", seen)
	}
	gate <- true
	if f := r.next(t); f.T != "diff" || len(f.Add) != 1 {
		t.Fatalf("got %+v", f)
	}
	// Caught up: the next change is sent without waiting.
	st.ev <- kube.Event{Type: kube.Deleted, Rows: []kube.Row{testRow("new", "zzz", "x")}}
	if f := r.next(t); f.T != "diff" || len(f.Del) != 1 {
		t.Fatalf("got %+v", f)
	}
}

// The pages of a list that has several, the first list and a re-list, wait for
// room in the subscriber's queue like a snapshot does; a list of one page does not.
func TestListPagesArePaced(t *testing.T) {
	src := newFakeSource(bigRows(3, 500, 10)...)
	src.hold = make(chan struct{}) // subscribe before the first page, or the list is one snapshot
	h := testHub(src)
	t.Cleanup(h.Close)
	s, r := newSub(t, "1")
	gate := make(chan bool)
	t.Cleanup(func() { close(gate) })
	s.Wait = func() bool { return <-gate }
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s); err != nil {
		t.Fatal(err)
	}
	close(src.hold)
	if f := r.next(t); f.T != "cols" {
		t.Fatalf("got %+v", f)
	}
	r.none(t, 150*time.Millisecond) // no room: no page yet, however fast the server lists
	for i := range 3 {
		gate <- true
		if f := r.next(t); f.T != "rows" || len(f.Rows) != 500 || f.More != (i < 2) {
			t.Fatalf("page %d: %+v", i, f)
		}
	}
	// A re-list is paced too.
	st := stream(t, src)
	st.ev <- fmt.Errorf("watch broke")
	if f := r.next(t); f.T != "cols" {
		t.Fatalf("re-list: %+v", f)
	}
	r.none(t, 150*time.Millisecond)
	gate <- true
	if f := r.next(t); f.T != "rows" {
		t.Fatalf("re-list page: %+v", f)
	}

	// One page is sent at once.
	one := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h2 := testHub(one)
	t.Cleanup(h2.Close)
	s2, r2 := newSub(t, "2")
	s2.Wait = func() bool { t.Error("a one-page list waited for room"); return true }
	if err := h2.Subscribe(kube.DevIdentity(), pods, "default", s2); err != nil {
		t.Fatal(err)
	}
	r2.next(t)
	if f := r2.next(t); f.T != "rows" || f.More {
		t.Fatalf("one page: %+v", f)
	}
}

// A subscriber that does not take a large change while more keeps coming is
// ended; the change that started the pacing does not count, whatever its size.
func TestLargeDiffBacklogLimit(t *testing.T) {
	// body is a frame body of a little over n bytes.
	body := func(n int) []byte {
		return []byte(`{"t":"diff","pad":"` + strings.Repeat("x", n) + `"}`)
	}
	tests := []struct {
		name  string
		size  int // of each later frame
		takes int // how many of them are held before the subscriber is ended
	}{
		{name: "bytes", size: maxBacklogBytes / 2, takes: 2},
		{name: "frames", size: 1, takes: maxBacklogFrames + 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := testHub(newFakeSource())
			t.Cleanup(h.Close)
			s, r := newSub(t, "1")
			gate := make(chan bool)
			t.Cleanup(func() { close(gate) })
			s.Wait = func() bool { return <-gate } // never has room
			w := &watch{hub: h, subs: map[*Sub]struct{}{s: {}}}
			// broadcast reports whether s is still subscribed afterwards.
			broadcast := func(bodies ...[]byte) bool {
				w.mu.Lock()
				defer w.mu.Unlock()
				w.broadcast(bodies...)
				_, ok := w.subs[s]
				return ok
			}
			large := body(maxBacklogBytes)
			if !broadcast(large, large) {
				t.Fatal("ended by the change that started the pacing")
			}
			later := body(tt.size)
			for i := range tt.takes {
				if !broadcast(later) {
					t.Fatalf("ended after %d frames", i)
				}
			}
			if broadcast(later) {
				t.Fatal("not ended")
			}
			if f := r.next(t); f.T != "err" || f.Code != http.StatusServiceUnavailable || f.Reason != "client_too_slow" {
				t.Fatalf("got %+v", f)
			}
			select {
			case <-r.ended:
			case <-time.After(2 * time.Second):
				t.Fatal("not ended")
			}
		})
	}
}

// Every row of a table whose cells exceed the send queue (4 MiB) changes at
// once: the connection stays and receives all of it.
func TestLargeDiffKeepsConnection(t *testing.T) {
	src := newFakeSource(bigRows(4, 500, 2500)...) // 2000 rows, about 5 MiB
	hub := testHub(src)
	t.Cleanup(hub.Close)
	// A first viewer lists the table, so that the connection gets it paced.
	first, _ := newSub(t, "first")
	first.Send = func([]byte) {}
	if err := hub.Subscribe(kube.DevIdentity(), pods, "default", first); err != nil {
		t.Fatal(err)
	}
	st := stream(t, src) // the watch starts when the list is complete
	srv := httptest.NewServer(nil)
	t.Cleanup(srv.Close)
	srv.Config.Handler = &Handler{
		Hub: hub, Origin: srv.URL, MaxSubs: 8,
		Identify: func(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil },
	}
	c, _, err := dial(t, srv.URL, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	c.SetReadLimit(8 << 20)
	next := func() frame {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var f frame
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if f.T == "err" {
			t.Fatalf("%+v", f)
		}
		return f
	}
	write(t, c, `{"op":"sub","id":"p","gvr":"v1/pods","ns":"default"}`)
	for f := next(); f.T != "rows" || f.More; f = next() {
	}
	for _, fill := range []string{"y", "z"} {
		st.ev <- kube.Event{Type: kube.Modified, Rows: allRows(2000, 2500, fill)}
		for got := 0; got < 2000; {
			f := next()
			if f.T != "diff" {
				t.Fatalf("got %s", f.T)
			}
			got += len(f.Upd)
		}
	}
	st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("new", "zzz", "x")}}
	if f := next(); f.T != "diff" || len(f.Add) != 1 {
		t.Fatalf("got %+v", f)
	}
}
