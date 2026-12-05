package portforward

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/store"
)

type pfErrBackend struct {
	mu        sync.Mutex
	loadErr   error
	saveErr   error
	nilData   bool
	conflicts int
	data      map[string][]byte
}

func (b *pfErrBackend) Load(context.Context) (store.Snapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.loadErr != nil {
		return store.Snapshot{}, b.loadErr
	}
	if b.nilData {
		return store.Snapshot{Data: nil}, nil
	}
	return store.Snapshot{Data: maps.Clone(b.data)}, nil
}

func (b *pfErrBackend) Save(_ context.Context, _ store.Snapshot, data map[string][]byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conflicts > 0 {
		b.conflicts--
		return store.ErrConflict
	}
	if b.saveErr != nil {
		return b.saveErr
	}
	b.data = maps.Clone(data)
	return nil
}

func (b *pfErrBackend) setErrs(loadErr, saveErr error, conflicts int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadErr = loadErr
	b.saveErr = saveErr
	b.conflicts = conflicts
}

type fakeHijacker struct {
	http.ResponseWriter
	conn net.Conn
	err  error
}

func (f *fakeHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if f.err != nil {
		return nil, nil, f.err
	}
	return f.conn, bufio.NewReadWriter(bufio.NewReader(f.conn), bufio.NewWriter(f.conn)), nil
}

func TestHeadersAndProxyCoverage(t *testing.T) {
	if got := withoutDotSegments("/a/b/../."); got != "/a/" {
		t.Fatalf("withoutDotSegments = %q, want /a/", got)
	}
	if got := clip("hello world", 5); got != "hello…" {
		t.Fatalf("clip = %q", got)
	}

	// responseWriter.Hijack error and closed-before-hijack branches.
	rwErr := &responseWriter{ResponseWriter: &fakeHijacker{ResponseWriter: httptest.NewRecorder(), err: errors.New("no hijack")}, header: http.Header{}}
	if _, _, err := rwErr.Hijack(); err == nil {
		t.Fatal("expected Hijack error")
	}
	c1, c2 := net.Pipe()
	defer c2.Close()
	rwClosed := &responseWriter{ResponseWriter: &fakeHijacker{ResponseWriter: httptest.NewRecorder(), conn: c1}, header: http.Header{}, closed: true}
	conn, _, err := rwClosed.Hijack()
	if err != nil {
		t.Fatalf("Hijack closed: %v", err)
	}
	if _, werr := conn.Write([]byte("x")); werr == nil {
		t.Fatal("expected hijacked conn to be closed immediately")
	}

	// Proxy ServeHTTP edge cases: TCP forward on HTTP path, invalid escaped path, slot wait ctx cancel and timeout.
	origWait := slotWait
	slotWait = 20 * time.Millisecond
	t.Cleanup(func() { slotWait = origWait })

	m := New(Options{MaxRequests: 1, Sweep: time.Hour})
	defer m.Close()

	_, tcpTok, err := m.Create(context.Background(), Spec{
		User:   "alice",
		Target: Target{Namespace: "default", Pod: "db", Port: 5432, TCP: true},
		Dial:   func(context.Context) (net.Conn, error) { c, _ := net.Pipe(); return c, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Prefix+tcpTok+"/", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("TCP on HTTP path: %d", rec.Code)
	}

	_, httpTok, err := m.Create(context.Background(), Spec{
		User:   "alice",
		Target: Target{Namespace: "default", Pod: "web", Port: 80},
		Dial:   func(context.Context) (net.Conn, error) { c, _ := net.Pipe(); return c, nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	// Fill the single slot, then test both ctx cancellation and slotWait timeout.
	f := m.byToken[sha256.Sum256([]byte(httpTok))]
	f.slots <- struct{}{}

	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Prefix+httpTok+"/", nil).WithContext(cctx))

	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Prefix+httpTok+"/", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "5" {
		t.Fatalf("slot timeout: %d %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	<-f.slots
}

func TestTunnelCoverage(t *testing.T) {
	origPing := tunnelPing
	tunnelPing = 15 * time.Millisecond
	t.Cleanup(func() { tunnelPing = origPing })

	m := New(Options{MaxConns: 1, Sweep: time.Hour})
	defer m.Close()

	var dialFn func(context.Context) (net.Conn, error)
	info, tcpTok, err := m.Create(context.Background(), Spec{
		User:   "alice",
		Target: Target{Namespace: "default", Pod: "db", Port: 5432, TCP: true},
		Dial:   func(ctx context.Context) (net.Conn, error) { return dialFn(ctx) },
	})
	if err != nil {
		t.Fatal(err)
	}
	_, httpTok, err := m.Create(context.Background(), Spec{
		User:   "alice",
		Target: Target{Namespace: "default", Pod: "web", Port: 80},
		Dial:   func(context.Context) (net.Conn, error) { return nil, errors.New("unused") },
	})
	if err != nil {
		t.Fatal(err)
	}

	// HTTP-level tunnel checks via ServeHTTP -> serveTunnel.
	req := httptest.NewRequest(http.MethodPost, TunnelPath, nil)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST tunnel: %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, TunnelPath, nil)
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Origin tunnel: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, TunnelPath, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing Bearer: %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, TunnelPath, nil)
	req.Header.Set("Authorization", "Bearer unknown")
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown token: %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, TunnelPath, nil)
	req.Header.Set("Authorization", "Bearer "+httpTok)
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("HTTP forward on tunnel: %d", rec.Code)
	}

	// Probe without WebSocket upgrade -> 204.
	req = httptest.NewRequest(http.MethodGet, TunnelPath, nil)
	req.Header.Set("Authorization", "Bearer "+tcpTok)
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("tunnel probe: %d", rec.Code)
	}

	// Slot full -> 503.
	f := m.byID[info.ID]
	f.slots <- struct{}{}
	req = httptest.NewRequest(http.MethodGet, TunnelPath, nil)
	req.Header.Set("Authorization", "Bearer "+tcpTok)
	req.Header.Set("Upgrade", "websocket")
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("slot full: %d", rec.Code)
	}
	<-f.slots

	// Dial generic error -> 502.
	dialFn = func(context.Context) (net.Conn, error) { return nil, errors.New("refused") }
	req = httptest.NewRequest(http.MethodGet, TunnelPath, nil)
	req.Header.Set("Authorization", "Bearer "+tcpTok)
	req.Header.Set("Upgrade", "websocket")
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("dial error: %d", rec.Code)
	}

	// websocket.Accept failure (ResponseRecorder does not support Hijack).
	dialFn = func(context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		_ = b.Close()
		return a, nil
	}
	req = httptest.NewRequest(http.MethodGet, TunnelPath, nil)
	req.Header.Set("Authorization", "Bearer "+tcpTok)
	req.Header.Set("Upgrade", "websocket")
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)

	// Real httptest server for WebSocket upgrade: wrong subprotocol, echo + ping + normal close, and forward end cutting active tunnel.
	var handlerWG sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerWG.Add(1)
		defer handlerWG.Done()
		m.ServeHTTP(w, r)
	}))
	defer func() {
		srv.Close()
		m.Close()
		handlerWG.Wait()
	}()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + TunnelPath

	// Wrong subprotocol -> closed with StatusProtocolError.
	dialFn = func(context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		go func() { defer b.Close(); _, _ = io.Copy(b, b) }()
		return a, nil
	}
	cBad, _, err := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + tcpTok}},
		Subprotocols: []string{"wrong.proto"},
	})
	if err == nil {
		_, _, _ = cBad.Read(context.Background())
		_ = cBad.CloseNow()
	}
	// Wait for the single MaxConns slot to be released by the server handler.
	for deadline := time.Now().Add(2 * time.Second); len(f.slots) > 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}

	// Good subprotocol: echo bytes, let at least one ping fire, then close pod side so pipeTunnel closes normally.
	podDone := make(chan struct{})
	dialFn = func(context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			buf := make([]byte, 16)
			n, _ := b.Read(buf)
			_, _ = b.Write(buf[:n])
			<-podDone
		}()
		return a, nil
	}
	cGood, _, err := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + tcpTok}},
		Subprotocols: []string{TunnelProtocol},
	})
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	if err := cGood.Write(context.Background(), websocket.MessageBinary, []byte("ping-me")); err != nil {
		t.Fatal(err)
	}
	_, got, err := cGood.Read(context.Background())
	if err != nil || string(got) != "ping-me" {
		t.Fatalf("echo: %q %v", got, err)
	}
	time.Sleep(35 * time.Millisecond) // let tunnelPing fire and succeed
	close(podDone)
	_, _, _ = cGood.Read(context.Background())
	_ = cGood.CloseNow()
	for deadline := time.Now().Add(2 * time.Second); len(f.slots) > 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}

	// Forward ended while tunnel is open -> context.AfterFunc closes with TunnelEnded.
	dialFn = func(context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, b); _ = b.Close() }()
		return a, nil
	}
	cEnd, _, err := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + tcpTok}},
		Subprotocols: []string{TunnelProtocol},
	})
	if err != nil {
		t.Fatalf("ws dial 2: %v", err)
	}
	// Cancel f.ctx directly before closing pod conns so pipeTunnel's AfterFunc
	// deterministically sends the TunnelEnded close frame (without racing f.closeConns).
	if f, _ := m.lookup(context.Background(), tcpTok); f != nil {
		f.cancel(&Ended{ReasonStopped})
	}
	_, _, err = cEnd.Read(context.Background())
	if websocket.CloseStatus(err) != TunnelEnded {
		t.Fatalf("expected TunnelEnded close, got %v", err)
	}
	_ = cEnd.CloseNow()
	_, _ = m.Stop(context.Background(), "alice", info.ID)

	// Dial returning *Ended ends the forward and returns 404.
	_, tokEnd, _ := m.Create(context.Background(), Spec{
		User:   "alice",
		Target: Target{Namespace: "default", Pod: "db", Port: 5432, TCP: true},
		Dial:   func(context.Context) (net.Conn, error) { return nil, &Ended{ReasonStopped} },
	})
	req = httptest.NewRequest(http.MethodGet, TunnelPath, nil)
	req.Header.Set("Authorization", "Bearer "+tokEnd)
	req.Header.Set("Upgrade", "websocket")
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("dial *Ended: %d", rec.Code)
	}

	// Dial failing while f.ctx is cancelled -> 404.
	var tokCan string
	_, tokCan, _ = m.Create(context.Background(), Spec{
		User:   "alice",
		Target: Target{Namespace: "default", Pod: "db", Port: 5432, TCP: true},
		Dial: func(context.Context) (net.Conn, error) {
			m.byToken[sha256.Sum256([]byte(tokCan))].cancel(errors.New("gone"))
			return nil, errors.New("canceled")
		},
	})
	req = httptest.NewRequest(http.MethodGet, TunnelPath, nil)
	req.Header.Set("Authorization", "Bearer "+tokCan)
	req.Header.Set("Upgrade", "websocket")
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("dial f.ctx canceled: %d", rec.Code)
	}

	// pipeTunnel ping failure (client stops reading/responding to pings).
	infoP, tokP, _ := m.Create(context.Background(), Spec{
		User:   "alice",
		Target: Target{Namespace: "default", Pod: "db", Port: 5432, TCP: true},
		Dial: func(context.Context) (net.Conn, error) {
			a, b := net.Pipe()
			t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
			return a, nil
		},
	})
	_ = infoP
	cNoRead, _, err := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + tokP}},
		Subprotocols: []string{TunnelProtocol},
	})
	if err != nil {
		t.Fatalf("ws dial 3: %v", err)
	}
	// Do not call cNoRead.Read -> pings won't be answered -> server's c.Ping times out in ~15ms.
	time.Sleep(50 * time.Millisecond)
	_ = cNoRead.CloseNow()
}

func TestRecordsAndSharedCoverage(t *testing.T) {
	// Records: decode corrupt, update nilData + conflict retry + exhaustion + saveErr + since cancel + recent grace.
	eb := &pfErrBackend{nilData: true, conflicts: 1}
	recs := NewRecords(eb, nil)
	if m := recs.decode([]byte("{bad")); len(m) != 0 {
		t.Fatalf("corrupt decode: %+v", m)
	}
	if err := recs.update(context.Background(), func(m map[string]Record) (bool, error) {
		m["k"] = Record{ID: "1"}
		return true, nil
	}); err != nil {
		t.Fatalf("update retry: %v", err)
	}
	eb.nilData = false
	// Cache is now populated; make Load fail and verify recent() uses grace fallback.
	eb.loadErr = errors.New("store down")
	recs.mu.Lock()
	recs.at = time.Now().Add(-recordsFresh - time.Second) // stale but within recordsGrace
	recs.mu.Unlock()
	if m, _, err := recs.recent(context.Background()); err != nil || len(m) != 1 {
		t.Fatalf("recent grace fallback: %v %+v", err, m)
	}
	// since with cancelled ctx while waiting on a read returns ErrUnavailable.
	recs.mu.Lock()
	recs.started = time.Now() // forces wait > 0 in read goroutine
	recs.at = time.Time{}
	recs.mu.Unlock()
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if _, _, err := recs.since(cctx, time.Now()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("since cancelled: %v", err)
	}

	// update save error and CAS conflict exhaustion.
	eb.setErrs(nil, errors.New("disk full"), 0)
	if err := recs.update(context.Background(), func(m map[string]Record) (bool, error) {
		m["k2"] = Record{ID: "2"}
		return true, nil
	}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("saveErr: %v", err)
	}
	eb.setErrs(nil, nil, store.CASAttempts+1)
	if err := recs.update(context.Background(), func(m map[string]Record) (bool, error) {
		m["k3"] = Record{ID: "3"}
		return true, nil
	}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("CAS exhaustion: %v", err)
	}

	// Manager with Shared != nil and Resume == nil -> default Resume returns error.
	sb := &pfErrBackend{}
	sRecs := NewRecords(sb, nil)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	mNoRes := New(Options{Shared: sRecs, Sweep: time.Hour, Now: func() time.Time { return now }})
	if _, err := mNoRes.o.Resume(context.Background(), Record{}); err == nil {
		t.Fatal("expected default Resume error")
	}
	// Room, List, record, StopUser, StopCluster, RecheckCluster, CutAll, publish, sweepShared, adopt, checkRecord.
	if _, _, err := mNoRes.Create(context.Background(), Spec{
		User:   "alice",
		Target: Target{Pod: "p", Port: 80},
		Dial:   func(context.Context) (net.Conn, error) { return nil, nil },
	}); err == nil {
		t.Fatal("expected error for nil Seal")
	}
	if _, _, err := mNoRes.Create(context.Background(), Spec{
		User:   "alice",
		Target: Target{Pod: "p", Port: 80},
		Dial:   func(context.Context) (net.Conn, error) { return nil, nil },
		Seal:   func(Record) ([]byte, error) { return nil, errors.New("seal fail") },
	}); err == nil {
		t.Fatal("expected error for failing Seal")
	}

	// Create two forwards with identical Created timestamp for List tie-breaker & another user for skip.
	seal := func(Record) ([]byte, error) { return []byte("sealed"), nil }
	dial := func(context.Context) (net.Conn, error) { c, _ := net.Pipe(); return c, nil }
	i1, t1, err := mNoRes.Create(context.Background(), Spec{User: "alice", Target: Target{Cluster: "c1", Pod: "p1", Port: 80}, Dial: dial, Seal: seal})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = mNoRes.Create(context.Background(), Spec{User: "alice", Target: Target{Cluster: "c2", Pod: "p2", Port: 80}, Dial: dial, Seal: seal})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = mNoRes.Create(context.Background(), Spec{User: "bob", Target: Target{Cluster: "c1", Pod: "p3", Port: 80}, Dial: dial, Seal: seal})
	if err != nil {
		t.Fatal(err)
	}
	list, err := mNoRes.List(context.Background(), "alice")
	if err != nil || len(list) != 2 {
		t.Fatalf("List alice: %v %+v", err, list)
	}

	// Publish with 1 changed forward and 2 unchanged (covers publish skip + save error).
	f1 := mNoRes.byID[i1.ID]
	f1.in.Add(10)
	sb.saveErr = errors.New("write err")
	mNoRes.publish(context.Background())
	sb.saveErr = nil
	mNoRes.publish(context.Background())

	// StopCluster + RecheckCluster + StopUser on shared manager.
	mNoRes.StopCluster("c1", ReasonStopped)
	mNoRes.StopUser("bob", ReasonStopped)

	// checkRecord on idle record, adopt on expired record & duplicate token.
	mNoRes.checkRecord(context.Background(), Record{ID: "idle-1", Expires: now.Add(time.Hour), LastActive: now.Add(-2 * DefaultIdle)})
	if f, err := mNoRes.adopt(context.Background(), sha256.Sum256([]byte("exp")), Record{ID: "exp-1", Expires: now.Add(-time.Minute)}); f != nil || err != nil {
		t.Fatalf("adopt expired: %v %v", f, err)
	}
	// Duplicate adopt: Resume succeeds while byToken already has the hash.
	mNoRes.o.Resume = func(context.Context, Record) (Spec, error) {
		return Spec{User: "alice", Target: Target{Cluster: "c1", Pod: "p1", Port: 80}, Expires: f1.spec.Expires, Dial: dial}, nil
	}
	if got, err := mNoRes.adopt(context.Background(), sha256.Sum256([]byte(t1)), Record{ID: i1.ID, User: "alice", Target: Target{Cluster: "c1", Pod: "p1", Port: 80}, Expires: f1.spec.Expires, LastActive: now}); err != nil || got != f1 {
		t.Fatalf("duplicate adopt: %v %v", got, err)
	}

	// resolve second since() lookup when local is not in stale cache (first found, then error).
	sRecs.mu.Lock()
	sRecs.m = map[string]Record{} // stale cache missing f1
	sRecs.at = time.Now()
	sRecs.mu.Unlock()
	f1.registered = time.Now().Add(time.Millisecond)
	if got, err := mNoRes.resolve(context.Background(), f1.token, f1); err != nil || got != f1 {
		t.Fatalf("resolve second since: %v %v", got, err)
	}
	sRecs.mu.Lock()
	sRecs.m = map[string]Record{}
	sRecs.at = time.Now()
	sRecs.mu.Unlock()
	sb.loadErr = errors.New("store down")
	f1.registered = time.Now().Add(time.Millisecond)
	if _, err := mNoRes.resolve(context.Background(), f1.token, f1); err == nil {
		t.Fatal("expected resolve second since error")
	}

	// sweepShared fallback when recent() fails, and cancelled ctx.
	sRecs.mu.Lock()
	sRecs.at = time.Time{}
	sRecs.mu.Unlock()
	mNoRes.sweepShared(context.Background(), func(Record) bool { return true })

	// Room / List error when store fails.
	if err := mNoRes.Room(context.Background(), "alice"); err == nil {
		t.Fatal("expected Room error")
	}
	if _, err := mNoRes.List(context.Background(), "alice"); err == nil {
		t.Fatal("expected List error")
	}
	// end() when shared remove fails, and second end() returns false (already unlinked).
	if !mNoRes.end(f1, ReasonStopped) {
		t.Fatal("expected first end true")
	}
	if mNoRes.end(f1, ReasonStopped) {
		t.Fatal("expected second end false")
	}
	// check() on already-cancelled forward returns cause.
	if err := mNoRes.check(context.Background(), f1); err == nil {
		t.Fatal("expected check error on cancelled forward")
	}

	// roomShared skips expired/idle records.
	if err := mNoRes.roomShared(map[string]Record{
		"a": {User: "alice", Expires: now.Add(-time.Second), LastActive: now},
	}, "alice"); err != nil {
		t.Fatalf("roomShared expired: %v", err)
	}

	// sweepShared with cancelled ctx exits early.
	sb.loadErr = nil
	sRecs.mu.Lock()
	sRecs.m = map[string]Record{"x": {ID: "x"}}
	sRecs.at = time.Now()
	sRecs.mu.Unlock()
	mNoRes.sweepShared(cctx, func(Record) bool { return true })

	// CutAll on shared manager, and closed manager paths (Room, record, adopt, removeWhere).
	mNoRes.CutAll(ReasonStopped)
	mNoRes.Close()
	if err := mNoRes.Room(context.Background(), "alice"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Room closed: %v", err)
	}
	if err := mNoRes.record(context.Background(), f1); !errors.Is(err, ErrClosed) {
		t.Fatalf("record closed: %v", err)
	}
	if _, err := mNoRes.adopt(context.Background(), sha256.Sum256([]byte("closed")), Record{ID: "c", User: "alice", Target: Target{Cluster: "c1", Pod: "p1", Port: 80}, Expires: f1.spec.Expires, LastActive: now}); !errors.Is(err, ErrClosed) {
		t.Fatalf("adopt closed: %v", err)
	}
	if _, err := mNoRes.removeWhere(context.Background(), ReasonStopped, func(Record) bool { return true }); !errors.Is(err, ErrClosed) {
		t.Fatalf("removeWhere closed: %v", err)
	}

	// Local manager: CutAll and Sweep with cancelled ctx, plus shared sweeper tick.
	mLocal := New(Options{Sweep: time.Hour})
	_, _, _ = mLocal.Create(context.Background(), Spec{User: "alice", Target: Target{Pod: "p", Port: 80}, Dial: dial})
	mLocal.Sweep(cctx)
	mLocal.CutAll(ReasonStopped)
	mLocal.Close()

	// Shared sweeper running publish + syncHeld branches.
	sb2 := &pfErrBackend{}
	mSw := New(Options{
		Shared: NewRecords(sb2, nil),
		Idle:   40 * time.Millisecond,
		Sweep:  500 * time.Millisecond,
	})
	_, _, _ = mSw.Create(context.Background(), Spec{User: "alice", Target: Target{Pod: "p", Port: 80}, Dial: dial, Seal: seal})
	// Briefly let sweeper tick once if syncEvery is small, or close cleanly.
	mSw.Close()
}
