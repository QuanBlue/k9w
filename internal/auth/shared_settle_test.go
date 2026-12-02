package auth

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// lossy is a Backend whose writes can be lost, or can go through and still
// report an error, as when the connection drops before the answer arrives.
type lossy struct {
	store.Backend
	mu    sync.Mutex
	saves int
	// mode decides what the n-th Save (from 1) does.
	mode func(n int) saveMode
}

type saveMode int

const (
	saveOK      saveMode = iota
	saveLost             // not written, error
	saveUnknown          // written, error
)

func (l *lossy) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	l.mu.Lock()
	l.saves++
	m := saveOK
	if l.mode != nil {
		m = l.mode(l.saves)
	}
	l.mu.Unlock()
	if m == saveLost {
		return errBackendDown
	}
	if err := l.Backend.Save(ctx, base, data); err != nil {
		return err
	}
	if m == saveUnknown {
		return errBackendDown
	}
	return nil
}

type settleHarness struct {
	g     *sharedGate
	b     *lossy
	clock atomic.Int64
}

// newSettleHarness returns a gate that locks a name out at its first failure,
// so that any failure it records shows.
func newSettleHarness(t *testing.T, mode func(n int) saveMode) *settleHarness {
	t.Helper()
	h := &settleHarness{b: &lossy{Backend: store.NewMemoryBackend(), mode: mode}}
	h.clock.Store(time.Unix(1_800_000_000, 0).UnixNano())
	cfg := RateLimits{LockoutAfter: 1}.withDefaults()
	h.g = newSharedGate(h.b, cfg, []byte("0123456789abcdef0123456789abcdef"), -1, h.now, slog.New(slog.DiscardHandler))
	h.g.retryGap = time.Millisecond
	return h
}

func (h *settleHarness) now() time.Time { return time.Unix(0, h.clock.Load()) }

func (h *settleHarness) advance(d time.Duration) { h.clock.Add(int64(d)) }

// open returns how many attempts of name are open in the stored document.
func (h *settleHarness) open(t *testing.T, name string) int {
	t.Helper()
	snap, err := h.b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s, _ := decodeLogins(snap.Data[loginsDataKey], h.g.cfg)
	return len(s.reserved[h.g.nameKey(name)])
}

func (h *settleHarness) waitSettled(t *testing.T, name string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.open(t, name) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the attempt was never settled")
		}
		time.Sleep(time.Millisecond)
	}
}

// wantAdmitted checks that the name is not locked out.
func (h *settleHarness) wantAdmitted(t *testing.T, name string) loginTry {
	t.Helper()
	try, err := h.g.admit(name, h.now())
	if err != nil {
		t.Fatalf("a failed login that never happened was counted: %v", err)
	}
	return try
}

// A login that succeeded but whose outcome could not be written is not a failed
// login: the write is tried again, so the open attempt does not turn into a
// failure when its reservation expires.
func TestSharedSuccessThatCannotBeWrittenIsNotAFailure(t *testing.T) {
	// Write 1 is the reservation, 2 the outcome; the outcome is lost once.
	h := newSettleHarness(t, func(n int) saveMode {
		if n == 2 {
			return saveLost
		}
		return saveOK
	})
	try := h.wantAdmitted(t, "alice")
	try.succeed()
	h.waitSettled(t, "alice")
	h.advance(loginReservation + 30*time.Second)
	h.wantAdmitted(t, "alice").release(true)
}

// The write of an outcome that went through but reported an error is not
// repeated at the cost of anyone else: the failures of later attempts stay.
func TestSharedSuccessWrittenDespiteErrorKeepsLaterFailures(t *testing.T) {
	cfg := RateLimits{LockoutAfter: 5}.withDefaults()
	h := newSettleHarness(t, func(n int) saveMode {
		if n == 2 {
			return saveUnknown
		}
		return saveOK
	})
	h.g.cfg = cfg
	first := h.wantAdmitted(t, "alice")
	first.succeed() // written, reported as an error: tried again, which finds nothing to do
	h.waitSettled(t, "alice")
	second := h.wantAdmitted(t, "alice")
	second.fail(true, h.now())
	// A late repeat of the first outcome must not forget the second's failure.
	h.g.settleLater(func(s *loginState) bool { return s.succeed(first.(*sharedTry).key, first.(*sharedTry).id) })
	snap, _ := h.b.Load(context.Background())
	s, _ := decodeLogins(snap.Data[loginsDataKey], cfg)
	if e := s.l.known[h.g.nameKey("alice")]; e == nil || e.failures != 1 {
		t.Fatalf("the failure of the later attempt was forgotten: %+v", e)
	}
}

// An attempt that was refused because its reservation could not be written is
// never checked, so it must not count as a failure if the write went through.
func TestSharedRefusedAttemptIsNotAFailure(t *testing.T) {
	h := newSettleHarness(t, func(n int) saveMode {
		if n == 1 {
			return saveUnknown
		}
		return saveOK
	})
	if _, err := h.g.admit("alice", h.now()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("admit: %v", err)
	}
	h.waitSettled(t, "alice")
	h.advance(loginReservation + 30*time.Second)
	h.wantAdmitted(t, "alice").release(true)
}

// A failure whose reservation expired already is not counted again when its
// outcome arrives late.
func TestSharedLateFailureIsCountedOnce(t *testing.T) {
	cfg := RateLimits{LockoutAfter: 5}.withDefaults()
	h := newSettleHarness(t, nil)
	h.g.cfg = cfg
	try := h.wantAdmitted(t, "alice")
	h.advance(loginReservation + time.Second)
	// Another attempt's write expires the first one as a failure.
	h.wantAdmitted(t, "alice").release(true)
	try.fail(true, h.now())
	snap, _ := h.b.Load(context.Background())
	s, _ := decodeLogins(snap.Data[loginsDataKey], cfg)
	if e := s.l.known[h.g.nameKey("alice")]; e == nil || e.failures != 1 {
		t.Fatalf("the attempt counted twice: %+v", e)
	}
}
