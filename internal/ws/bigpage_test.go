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

func TestRowsBodies(t *testing.T) {
	entries := func(n, cell int) []entry {
		var out []entry
		for i := range n {
			out = append(out, mustEntry(t, fmt.Sprint("u", i), fmt.Sprint("n", i), strings.Repeat("x", cell)))
		}
		return out
	}
	for _, tt := range []struct {
		name   string
		rows   []entry
		more   bool
		frames int
	}{
		{name: "empty", frames: 1},
		{name: "small", rows: entries(3, 10), frames: 1},
		{name: "by rows", rows: entries(kube.PageSize+1, 10), more: true, frames: 2},
		{name: "by bytes", rows: entries(5, maxDiffBytes/3), frames: 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bodies := rowsBodies(tt.rows, tt.more)
			if len(bodies) != tt.frames {
				t.Fatalf("%d frames, want %d", len(bodies), tt.frames)
			}
			got := 0
			for i, b := range bodies {
				var f frame
				if err := json.Unmarshal(b, &f); err != nil || f.T != "rows" {
					t.Fatalf("%v: %.80s", err, b)
				}
				last := i == len(bodies)-1
				if f.More != (!last || tt.more) {
					t.Errorf("frame %d: more %v", i, f.More)
				}
				if len(f.Rows) > 1 && len(b) > maxDiffBytes+1024 {
					t.Errorf("frame %d of %d bytes", i, len(b))
				}
				got += len(f.Rows)
			}
			if got != len(tt.rows) {
				t.Fatalf("%d rows, want %d", got, len(tt.rows))
			}
		})
	}
}

// One page of a list whose rows are larger in all than the send queue
// (4 MiB), for example a resource whose printer column shows a long field that
// someone else can write, neither ends the connection that lists it nor the one
// that is sent it later from the cache.
func TestPageLargerThanSendQueueKeepsConnection(t *testing.T) {
	src := newFakeSource(bigRows(1, kube.PageSize, 10<<10)...) // one page, about 5 MiB
	hub := testHub(src)
	t.Cleanup(hub.Close)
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
	rows := func(id string) {
		t.Helper()
		got := 0
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, b, err := c.Read(ctx)
			cancel()
			if err != nil {
				t.Fatalf("%s: after %d rows: %v", id, got, err)
			}
			var f frame
			if err := json.Unmarshal(b, &f); err != nil {
				t.Fatal(err)
			}
			if f.T == "err" {
				t.Fatalf("%s: %+v", id, f)
			}
			if f.T != "rows" || f.ID != id {
				continue
			}
			got += len(f.Rows)
			if !f.More {
				break
			}
		}
		if got != kube.PageSize {
			t.Fatalf("%s: %d rows", id, got)
		}
	}
	// The list itself.
	write(t, c, `{"op":"sub","id":"a","gvr":"v1/pods","ns":"default"}`)
	rows("a")
	// The same table again, from the watch's cache.
	write(t, c, `{"op":"sub","id":"b","gvr":"v1/pods","ns":"default"}`)
	rows("b")
}

// A snapshot encodes, frame by frame, what rowsBodies encodes at once, then
// its tail.
func TestSnapshotFramesMatchRowsBodies(t *testing.T) {
	entries := func(n, cell int) []entry {
		var out []entry
		for i := range n {
			out = append(out, mustEntry(t, fmt.Sprint("u", i), fmt.Sprint("n", i), strings.Repeat("x", cell)))
		}
		return out
	}
	stale := staleBody(http.StatusBadGateway, "down")
	for _, rows := range [][]entry{nil, entries(3, 10), entries(2*kube.PageSize+7, 10), entries(5, maxDiffBytes/3)} {
		for _, more := range []bool{false, true} {
			for _, tail := range [][]byte{nil, stale} {
				raw := make([]snapRow, len(rows))
				for i := range rows {
					raw[i] = snapRow{row: rows[i].row, at: rows[i].at}
				}
				sn := newSnapshot(raw, more, tail, nil)
				want := rowsBodies(rows, more)
				if tail != nil {
					want = append(want, tail)
				}
				if sn.frames() != len(want) {
					t.Fatalf("%d rows, more %v: %d frames, want %d", len(rows), more, sn.frames(), len(want))
				}
				for i := range want {
					if got := sn.frame(i); string(got) != string(want[i]) {
						t.Fatalf("%d rows, more %v: frame %d differs", len(rows), more, i)
					}
				}
			}
		}
	}
	// Aged rows match rowsBodiesAt identically too.
	aged := entries(3, 10)
	for i := range aged {
		aged[i].at = int64(10_000 + i*1000)
	}
	now := int64(800_000)
	raw := make([]snapRow, len(aged))
	for i := range aged {
		raw[i] = snapRow{row: aged[i].row, at: aged[i].at}
	}
	sn := newSnapshot(raw, false, nil, func() int64 { return now })
	want := rowsBodiesAt(aged, false, now)
	if sn.frames() != len(want) || string(sn.frame(0)) != string(want[0]) {
		t.Fatalf("aged snapshot differs from rowsBodiesAt")
	}
}

// A tick of many events (a metrics poll) does not leave a map of that size
// behind; a small one is cleared and reused.
func TestResetPending(t *testing.T) {
	w := &watch{pending: map[string]pend{}}
	for i := range pendingKeep + 1 {
		w.pending[fmt.Sprint(i)] = pend{}
	}
	big := w.pending
	w.resetPendingLocked()
	if len(w.pending) != 0 || len(big) != pendingKeep+1 {
		t.Fatalf("big tick: pending %d, old map %d", len(w.pending), len(big))
	}
	w.pending["a"] = pend{}
	small := w.pending
	w.resetPendingLocked()
	if len(w.pending) != 0 || len(small) != 0 {
		t.Fatalf("small tick: the map is not cleared in place")
	}
}
