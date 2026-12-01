package portforward

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// flaky is a backend that can be switched off.
type flaky struct {
	*store.MemoryBackend
	down atomic.Bool
}

var errDown = errors.New("the store is down")

func (f *flaky) Load(ctx context.Context) (store.Snapshot, error) {
	if f.down.Load() {
		return store.Snapshot{}, errDown
	}
	return f.MemoryBackend.Load(ctx)
}

func (f *flaky) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	if f.down.Load() {
		return errDown
	}
	return f.MemoryBackend.Save(ctx, base, data)
}

// fleet is several Managers over one store, the pod they forward to and what
// their sessions say.
type fleet struct {
	t     *testing.T
	b     *flaky
	pod   *httptest.Server
	stops *stops

	mu     sync.Mutex
	resume error // what Resume answers instead of a Spec
	check  error // what Spec.Check answers
}

func newFleet(t *testing.T) *fleet {
	fl := &fleet{t: t, b: &flaky{MemoryBackend: store.NewMemoryBackend()}, stops: &stops{}}
	fl.pod = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "pod says "+r.URL.Path)
	}))
	t.Cleanup(fl.pod.Close)
	return fl
}

func (fl *fleet) set(resume, check error) {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	fl.resume, fl.check = resume, check
}

func (fl *fleet) spec(user, pod string) Spec {
	s := spec(user, pod)
	s.Session = "session-of-" + user
	s.Expires = time.Now().Add(time.Hour)
	s.Dial = func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", fl.pod.Listener.Addr().String())
	}
	s.Check = func(context.Context) error {
		fl.mu.Lock()
		defer fl.mu.Unlock()
		return fl.check
	}
	// The real seal encrypts; what matters here is what comes back.
	s.Seal = func(r Record) ([]byte, error) { return json.Marshal(r) }
	return s
}

// replica starts a Manager of the fleet with its front server.
func (fl *fleet) replica(o Options) (*Manager, *httptest.Server) {
	o.Shared = NewRecords(fl.b, nil)
	o.OnStop = fl.stops.add
	if o.Sweep == 0 {
		o.Sweep = time.Hour
	}
	o.Resume = func(_ context.Context, r Record) (Spec, error) {
		fl.mu.Lock()
		err := fl.resume
		fl.mu.Unlock()
		if err != nil {
			return Spec{}, err
		}
		var sealed Record
		if err := json.Unmarshal(r.Sealed, &sealed); err != nil {
			return Spec{}, &Ended{ReasonSession}
		}
		s := fl.spec(sealed.User, sealed.Target.Pod)
		s.Session, s.Target, s.Expires = sealed.Session, sealed.Target, sealed.Expires
		return s, nil
	}
	m := New(o)
	front := httptest.NewServer(m)
	fl.t.Cleanup(front.Close)
	fl.t.Cleanup(m.Close)
	return m, front
}

func (fl *fleet) records() map[string]Record {
	fl.t.Helper()
	snap, err := fl.b.MemoryBackend.Load(context.Background())
	if err != nil {
		fl.t.Fatal(err)
	}
	return NewRecords(fl.b, nil).decode(snap.Data[recordsKey])
}

func get(t *testing.T, front *httptest.Server, token string) (int, string) {
	t.Helper()
	res, body := do(t, "GET", front.URL+Prefix+token+"/page", nil)
	return res.StatusCode, body
}

func wantPage(t *testing.T, front *httptest.Server, token string) {
	t.Helper()
	if status, body := get(t, front, token); status != 200 || body != "pod says /page" {
		t.Fatalf("status %d, body %q", status, body)
	}
}

// wantStatus waits for the front to answer with status: what another replica
// did is seen within recordsFresh.
func wantStatus(t *testing.T, front *httptest.Server, token string, status int) {
	t.Helper()
	deadline := time.Now().Add(recordsFresh + 3*time.Second)
	for {
		got, body := get(t, front, token)
		if got == status {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("status %d (%q), want %d", got, body, status)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// forget makes the next read of the records of m go to the store.
func forget(m *Manager) {
	m.o.Shared.mu.Lock()
	defer m.o.Shared.mu.Unlock()
	m.o.Shared.at = time.Time{}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("never: " + what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSharedForwardServedEverywhere(t *testing.T) {
	fl := newFleet(t)
	a, frontA := fl.replica(Options{})
	b, frontB := fl.replica(Options{})
	info, token := create(t, a, fl.spec("alice", "web"))

	// The record holds the hash of the token, never the token.
	snap, _ := fl.b.MemoryBackend.Load(context.Background())
	if raw := string(snap.Data[recordsKey]); strings.Contains(raw, token) {
		t.Fatalf("the token is stored: %s", raw)
	}
	recs := fl.records()
	if len(recs) != 1 {
		t.Fatalf("%d records", len(recs))
	}
	for key, r := range recs {
		if key != r.Token || len(key) != 64 || r.ID != info.ID || r.User != "alice" || r.Session != "session-of-alice" || len(r.Sealed) == 0 {
			t.Fatalf("record %q %+v", key, r)
		}
	}

	// Either replica serves it, in any order.
	for range 2 {
		wantPage(t, frontB, token)
		wantPage(t, frontA, token)
	}
	if status, _ := get(t, frontB, strings.Repeat("a", tokenLen)); status != 404 {
		t.Fatalf("a token nobody made: %d", status)
	}
	// Both list it, with the bytes of both.
	a.publish(context.Background())
	b.publish(context.Background())
	for _, m := range []*Manager{a, b} {
		forget(m) // read again
		l, err := m.List(context.Background(), "alice")
		if err != nil || len(l) != 1 || l[0].ID != info.ID || l[0].BytesIn == 0 || l[0].BytesOut == 0 {
			t.Fatalf("list %+v, %v", l, err)
		}
	}
	var sum Record
	for _, r := range fl.records() {
		sum = r
	}
	l, _ := a.List(context.Background(), "alice")
	if l[0].BytesIn != sum.BytesIn || l[0].BytesOut != sum.BytesOut {
		t.Fatalf("listed %d/%d, stored %d/%d", l[0].BytesIn, l[0].BytesOut, sum.BytesIn, sum.BytesOut)
	}
	if len(fl.stops.all()) != 0 {
		t.Fatalf("stops %v", fl.stops.all())
	}
}

func TestSharedStopEndsEverywhereOnce(t *testing.T) {
	fl := newFleet(t)
	a, frontA := fl.replica(Options{})
	b, frontB := fl.replica(Options{})
	info, token := create(t, a, fl.spec("alice", "web"))
	wantPage(t, frontA, token)
	wantPage(t, frontB, token)

	ctx := context.Background()
	if ok, err := b.Stop(ctx, "bob", info.ID); ok || err != nil {
		t.Fatalf("another user's forward: %v %v", ok, err)
	}
	if ok, err := b.Stop(ctx, "alice", info.ID); !ok || err != nil {
		t.Fatalf("stop: %v %v", ok, err)
	}
	if ok, err := a.Stop(ctx, "alice", info.ID); ok || err != nil {
		t.Fatalf("stopped twice: %v %v", ok, err)
	}
	wantStatus(t, frontB, token, 404)
	wantStatus(t, frontA, token, 404)
	a.Sweep(ctx)
	b.Sweep(ctx)
	if got := fl.stops.all(); !slices.Equal(got, []string{"alice web stopped"}) {
		t.Fatalf("stops %v", got)
	}
}

// A stream on one replica ends when the forward is stopped on another, without
// any request.
func TestSharedStopCutsStreamsElsewhere(t *testing.T) {
	fl := newFleet(t)
	a, _ := fl.replica(Options{})
	b, _ := fl.replica(Options{Sweep: 200 * time.Millisecond})
	_, token := create(t, a, fl.spec("alice", "web"))
	f, err := b.lookup(context.Background(), token)
	if err != nil || f == nil {
		t.Fatalf("not adopted: %v", err)
	}
	a.StopSession("session-of-alice", ReasonLogout)
	select {
	case <-f.ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the forward still runs on the other replica")
	}
	eventually(t, "one report", func() bool { return slices.Equal(fl.stops.all(), []string{"alice web logout"}) })
	if len(fl.records()) != 0 {
		t.Fatal("the record stayed")
	}
}

func TestSharedLimitsCountAcrossReplicas(t *testing.T) {
	fl := newFleet(t)
	a, _ := fl.replica(Options{MaxPerUser: 3, MaxTotal: 4})
	b, _ := fl.replica(Options{MaxPerUser: 3, MaxTotal: 4})
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m := []*Manager{a, b}[i%2]
			_, _, err := m.Create(context.Background(), fl.spec("alice", "web"))
			switch {
			case err == nil:
				ok.Add(1)
			case !errors.Is(err, ErrUserLimit):
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 3 || len(fl.records()) != 3 {
		t.Fatalf("%d accepted, %d records", ok.Load(), len(fl.records()))
	}
	create(t, b, fl.spec("bob", "web"))
	if _, _, err := a.Create(context.Background(), fl.spec("carol", "web")); !errors.Is(err, ErrServerLimit) {
		t.Fatalf("over the total: %v", err)
	}
	forget(a)
	if err := a.Room(context.Background(), "carol"); !errors.Is(err, ErrServerLimit) {
		t.Fatalf("room: %v", err)
	}
}

// A forward outlives the process that made it, and the one that serves it now.
func TestSharedForwardSurvivesClose(t *testing.T) {
	fl := newFleet(t)
	a, frontA := fl.replica(Options{})
	_, token := create(t, a, fl.spec("alice", "web"))
	wantPage(t, frontA, token)
	f, _ := a.lookup(context.Background(), token)
	a.Close()
	if context.Cause(f.ctx) == nil {
		t.Fatal("the stream of the closed replica goes on")
	}
	var stored Record
	for _, r := range fl.records() {
		stored = r
	}
	if stored.BytesOut == 0 || stored.BytesIn == 0 {
		t.Fatalf("its counts were not published: %+v", stored)
	}
	_, frontC := fl.replica(Options{})
	wantPage(t, frontC, token)
	if len(fl.stops.all()) != 0 {
		t.Fatalf("stops %v", fl.stops.all())
	}
}

func TestSharedResume(t *testing.T) {
	fl := newFleet(t)
	a, _ := fl.replica(Options{})
	_, frontB := fl.replica(Options{})
	_, token := create(t, a, fl.spec("alice", "web"))

	// A passing failure refuses the request and keeps the forward.
	fl.set(errors.New("cannot ask right now"), nil)
	if status, _ := get(t, frontB, token); status != 503 {
		t.Fatalf("status %d", status)
	}
	if len(fl.records()) != 1 {
		t.Fatal("the record is gone")
	}
	fl.set(nil, nil)
	wantPage(t, frontB, token)

	// A final one ends it, reported once.
	_, other := create(t, a, fl.spec("alice", "api"))
	fl.set(&Ended{ReasonSession}, nil)
	if status, _ := get(t, frontB, other); status != 404 {
		t.Fatalf("status %d", status)
	}
	if got := fl.stops.all(); !slices.Equal(got, []string{"alice api session-ended"}) {
		t.Fatalf("stops %v", got)
	}
}

// A record that does not say what was sealed ends the forward.
func TestSharedAlteredRecord(t *testing.T) {
	fl := newFleet(t)
	a, _ := fl.replica(Options{})
	_, frontB := fl.replica(Options{})
	_, token := create(t, a, fl.spec("alice", "web"))
	if err := a.o.Shared.update(context.Background(), func(recs map[string]Record) (bool, error) {
		for k, r := range recs {
			r.Target.Pod = "database"
			recs[k] = r
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if status, _ := get(t, frontB, token); status != 404 || len(fl.records()) != 0 {
		t.Fatalf("status %d, %d records", status, len(fl.records()))
	}
}

// A replica that never served a forward ends it when it may not go on.
func TestSharedSweepWithoutHolder(t *testing.T) {
	fl := newFleet(t)
	a, _ := fl.replica(Options{})
	create(t, a, fl.spec("alice", "web"))
	a.Close() // its replica is gone
	b, _ := fl.replica(Options{})
	b.Sweep(context.Background())
	if len(fl.records()) != 1 {
		t.Fatal("a good forward ended")
	}
	fl.set(nil, &Ended{ReasonAccess})
	b.Sweep(context.Background())
	b.Sweep(context.Background())
	if got := fl.stops.all(); len(fl.records()) != 0 || !slices.Equal(got, []string{"alice web access-revoked"}) {
		t.Fatalf("records %d, stops %v", len(fl.records()), got)
	}
}

func TestSharedExpiryAndIdle(t *testing.T) {
	fl := newFleet(t)
	ck := newClock()
	o := Options{Now: ck.Now, Idle: 10 * time.Minute}
	a, _ := fl.replica(o)
	b, frontB := fl.replica(o)
	short := fl.spec("alice", "short")
	short.Expires = ck.Now().Add(time.Minute)
	create(t, a, short)
	idle := fl.spec("alice", "idle")
	idle.Expires = ck.Now().Add(time.Hour)
	_, token := create(t, a, idle)
	ck.advance(2 * time.Minute)
	b.Sweep(context.Background())
	if got := fl.stops.all(); !slices.Equal(got, []string{"alice short expired"}) {
		t.Fatalf("stops %v", got)
	}
	ck.advance(10 * time.Minute)
	if status, _ := get(t, frontB, token); status != 404 {
		t.Fatalf("an idle forward answers %d", status)
	}
	a.Sweep(context.Background())
	if got := fl.stops.all(); !slices.Equal(got, []string{"alice idle idle", "alice short expired"}) {
		t.Fatalf("stops %v", got)
	}
}

func TestSharedStoreDown(t *testing.T) {
	fl := newFleet(t)
	a, frontA := fl.replica(Options{})
	_, frontB := fl.replica(Options{})
	info, token := create(t, a, fl.spec("alice", "web"))
	wantPage(t, frontA, token)
	fl.b.down.Store(true)
	// What cannot be looked up is refused, not "gone".
	if status, _ := get(t, frontB, token); status != 503 {
		t.Fatalf("status %d", status)
	}
	// Whoever holds it goes on for a short while on what it last read.
	wantPage(t, frontA, token)
	if _, _, err := a.Create(context.Background(), fl.spec("alice", "api")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("create: %v", err)
	}
	if ok, err := a.Stop(context.Background(), "alice", info.ID); ok || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("stop: %v %v", ok, err)
	}
	// And is refused once that is too old.
	r := a.o.Shared
	r.mu.Lock()
	r.at = time.Now().Add(-recordsGrace - time.Second)
	r.mu.Unlock()
	if status, _ := get(t, frontA, token); status != 503 {
		t.Fatalf("status %d on an old copy", status)
	}
	// A logout still cuts what runs here.
	f := a.all(func(*forward) bool { return true })
	a.StopUser("alice", ReasonLogout)
	if len(f) != 1 || context.Cause(f[0].ctx) == nil {
		t.Fatalf("%d held, still running", len(f))
	}
	fl.b.down.Store(false)
	wantPage(t, frontB, token) // this fake session was not revoked
}
