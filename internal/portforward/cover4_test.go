package portforward

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/store"
)

// fastSweeper makes the shared sweeper tick, publish and sync every few ms.
func fastSweeper(t *testing.T) {
	t.Helper()
	se, pe := syncEvery, pushEvery
	syncEvery, pushEvery = 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { syncEvery, pushEvery = se, pe })
}

// The sweeper of a replica that holds forwards publishes their activity and,
// between sweeps, drops a forward whose record another replica removed.
func TestSharedSweeperPublishesAndSyncs(t *testing.T) {
	fastSweeper(t)
	fl := newFleet(t)
	a, front := fl.replica(Options{})
	_, token := create(t, a, fl.spec("alice", "web"))
	wantPage(t, front, token) // activity to publish
	key := tokenKey(a.all(func(*forward) bool { return true })[0].token)
	eventually(t, "the activity published", func() bool { r := fl.records()[key]; return r.BytesIn+r.BytesOut > 0 })
	// Another replica removes the record behind a's back.
	held := a.all(func(*forward) bool { return true })[0]
	if _, err := NewRecords(fl.b, nil).remove(context.Background(), func(Record) bool { return true }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-held.ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the forward whose record is gone is still held")
	}
	if n := len(a.all(func(*forward) bool { return true })); n != 0 {
		t.Fatalf("%d forwards held", n)
	}
}

// A shared forward that fails its check is ended where it was asked: its
// record goes and its end is reported once.
func TestSharedEndRemovesRecord(t *testing.T) {
	fl := newFleet(t)
	a, front := fl.replica(Options{})
	_, token := create(t, a, fl.spec("alice", "web"))
	fl.set(nil, &Ended{ReasonLogout})
	if status, _ := get(t, front, token); status != http.StatusNotFound {
		t.Fatalf("status %d", status)
	}
	if got := fl.stops.all(); !slices.Equal(got, []string{"alice web logout"}) {
		t.Fatalf("stops %v", got)
	}
	if len(fl.records()) != 0 {
		t.Fatal("the record stayed")
	}
}

// CutAll with shared records cuts what runs here and keeps the records.
func TestSharedCutAllKeepsRecords(t *testing.T) {
	fl := newFleet(t)
	a, _ := fl.replica(Options{})
	create(t, a, fl.spec("alice", "web"))
	held := a.all(func(*forward) bool { return true })[0]
	a.CutAll(ReasonStopped)
	if held.ctx.Err() == nil {
		t.Fatal("the forward runs on")
	}
	if n := len(a.all(func(*forward) bool { return true })); n != 0 {
		t.Fatalf("%d forwards held", n)
	}
	if len(fl.records()) != 1 {
		t.Fatal("the record is gone")
	}
	if len(fl.stops.all()) != 0 {
		t.Fatalf("reported %v", fl.stops.all())
	}
}

// tunnel opens a TCP tunnel of a fresh forward whose pod side is the returned
// conn.
func tunnel(t *testing.T) (*Manager, string, *websocket.Conn, <-chan net.Conn) {
	t.Helper()
	m := newTestManager(t, Options{})
	pods := make(chan net.Conn, 1)
	s := spec("alice", "db")
	s.Target.TCP = true
	s.Dial = func(context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		pods <- b
		return a, nil
	}
	info, token := create(t, m, s)
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	c, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+TunnelPath, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + token}},
		Subprotocols: []string{TunnelProtocol},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return m, info.ID, c, pods
}

func readClose(t *testing.T, c *websocket.Conn) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			return err
		}
	}
}

// The pod closing its side ends the tunnel with a normal close.
func TestTunnelPodCloses(t *testing.T) {
	_, _, c, pods := tunnel(t)
	(<-pods).Close()
	err := readClose(t, c)
	var ce websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != websocket.StatusNormalClosure || ce.Reason != "closed" {
		t.Fatalf("err = %v", err)
	}
}

// When the end of the forward closes the pod side before the AfterFunc runs,
// the client still learns why.
func TestTunnelEndBeforeAfterFunc(t *testing.T) {
	old := afterFunc
	afterFunc = func(context.Context, func()) func() bool { return func() bool { return true } }
	t.Cleanup(func() { afterFunc = old })
	m, id, c, pods := tunnel(t)
	defer (<-pods).Close()
	if _, err := m.Stop(context.Background(), "alice", id); err != nil {
		t.Fatal(err)
	}
	err := readClose(t, c)
	var ce websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != TunnelEnded || ce.Reason != "port forward ended: "+ReasonStopped {
		t.Fatalf("err = %v", err)
	}
}

// slowConflict is a store whose writes always conflict, after the caller's
// deadline.
type slowConflict struct{ *store.MemoryBackend }

func (b slowConflict) Save(ctx context.Context, _ store.Snapshot, _ map[string][]byte) error {
	<-ctx.Done()
	return store.ErrConflict
}

func TestRecordsUpdateErrors(t *testing.T) {
	old := recordsWriteTimeout
	recordsWriteTimeout = 20 * time.Millisecond
	t.Cleanup(func() { recordsWriteTimeout = old })
	edit := func(m map[string]Record) (bool, error) { m["k"] = Record{ID: "1"}; return true, nil }
	// The deadline passes in a write that conflicts: the retry's wait fails.
	err := NewRecords(slowConflict{store.NewMemoryBackend()}, nil).update(context.Background(), edit)
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	// Records that cannot be encoded are not written.
	b := store.NewMemoryBackend()
	err = NewRecords(b, nil).update(context.Background(), func(m map[string]Record) (bool, error) {
		m["k"] = Record{ID: "1", Expires: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}
		return true, nil
	})
	if err == nil || !strings.Contains(err.Error(), "year") {
		t.Fatalf("err = %v", err)
	}
	if snap, _ := b.Load(context.Background()); len(snap.Data[recordsKey]) != 0 {
		t.Fatal("written")
	}
}
