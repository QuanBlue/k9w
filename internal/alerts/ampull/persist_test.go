package ampull

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/store"
)

var errDown = errors.New("store down")

// hookBackend is a store that fails or conflicts on demand.
type hookBackend struct {
	store.Backend
	loads, saves int
	// load runs before a read; an error from it fails the read.
	load func(n int) error
	// save runs before a write; an error from it fails the write.
	save func(n int) error
}

func newHook() *hookBackend { return &hookBackend{Backend: store.NewMemoryBackend()} }

func (b *hookBackend) Load(ctx context.Context) (store.Snapshot, error) {
	b.loads++
	if b.load != nil {
		if err := b.load(b.loads); err != nil {
			return store.Snapshot{}, err
		}
	}
	return b.Backend.Load(ctx)
}

func (b *hookBackend) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	b.saves++
	if b.save != nil {
		if err := b.save(b.saves); err != nil {
			return err
		}
	}
	return b.Backend.Save(ctx, base, data)
}

func (b *hookBackend) put(t *testing.T, key string, val []byte) {
	t.Helper()
	snap, err := b.Backend.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	snap.Data[key] = val
	if err := b.Backend.Save(context.Background(), snap, snap.Data); err != nil {
		t.Fatal(err)
	}
}

func (b *hookBackend) get(t *testing.T, key string) []byte {
	t.Helper()
	snap, err := b.Backend.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return snap.Data[key]
}

// warnings collects the messages logged.
type warnings struct {
	slog.Handler
	mu  sync.Mutex
	got []string
}

func (w *warnings) Enabled(context.Context, slog.Level) bool { return true }

func (w *warnings) Handle(_ context.Context, r slog.Record) error {
	w.mu.Lock()
	w.got = append(w.got, r.Message)
	w.mu.Unlock()
	return nil
}

func (w *warnings) has(part string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Contains(strings.Join(w.got, "\n"), part)
}

// storedRig is a puller of the default cluster with a shared store.
func storedRig(t *testing.T, b store.Backend) (*rig, *fakeProm, *warnings) {
	t.Helper()
	f := newFakeProm(t)
	f.set(firing("PodDown", "p1"))
	log := &warnings{Handler: slog.DiscardHandler}
	r := newRig(t, endpoints{"default": f.endpoint(t, "")}, func(o *Options) { o.Backend, o.Logger = b, slog.New(log) })
	return r, f, log
}

func TestDefaultsAndRepeatedStart(t *testing.T) {
	p := New(Options{})
	if p.Interval() != DefaultInterval || time.Since(p.now()) > time.Minute {
		t.Fatal(p.Interval())
	}
	p.Start(context.Background())
	done := p.done
	p.Start(context.Background()) // already running
	if p.done != done {
		t.Fatal("a second loop was started")
	}
	p.Close()
}

func TestRunReadsAtEveryTick(t *testing.T) {
	polls := make(chan struct{}, 8)
	p := New(Options{Interval: time.Millisecond, Clusters: func() []string {
		select {
		case polls <- struct{}{}:
		default:
		}
		return nil
	}})
	p.Start(context.Background())
	defer p.Close()
	for range 3 {
		select {
		case <-polls:
		case <-time.After(5 * time.Second):
			t.Fatal("no next read")
		}
	}
}

func TestNotifyNeverBlocks(t *testing.T) {
	p := New(Options{})
	for range cap(p.changed) + 5 {
		p.notify("c")
	}
	if len(p.changed) != cap(p.changed) {
		t.Fatal(len(p.changed))
	}
}

func TestReadingWithoutEndpoints(t *testing.T) {
	p := New(Options{Clusters: func() []string { return []string{"default"} }, Enabled: func(string) bool { return true }})
	p.Poll(context.Background())
	st, err := p.Status(context.Background(), "", true)
	if err != nil || st.LastError != errNoSource.Error() || st.Errors != 1 {
		t.Fatalf("%+v %v", st, err)
	}
	if as, err := p.Snapshot(context.Background(), ""); err != nil || len(as) != 0 {
		t.Fatal(as, err)
	}
}

func TestSwitchedOffWhileReadingKeepsNothing(t *testing.T) {
	f := newFakeProm(t)
	f.set(firing("PodDown", "p1"))
	asked := 0
	p := New(Options{
		Endpoints: endpoints{"default": f.endpoint(t, "")},
		Clusters:  func() []string { return []string{"default"} },
		// On when the reads are planned, off once the answer is in.
		Enabled: func(string) bool { asked++; return asked == 1 },
	})
	p.Poll(context.Background())
	if len(p.clusters) != 0 {
		t.Fatal("state kept")
	}
}

func TestAlertsThatEndedAreForgotten(t *testing.T) {
	b := newHook()
	r, f, _ := storedRig(t, b)
	r.p.Poll(context.Background())
	f.set()
	r.p.Poll(context.Background())
	r.p.Poll(context.Background()) // the second miss resolves it
	// The source then fails for longer than an ended alert is kept.
	f.setStatus(500)
	r.advance(ResolvedKeep + time.Minute)
	st := status(t, r.p, "default")
	if st.Alerts != 0 || st.Resolved != 0 {
		t.Fatalf("an old alert is counted: %+v", st)
	}
	r.p.Poll(context.Background())
	if len(r.p.clusters["default"].Items) != 0 {
		t.Fatal("kept")
	}
	// Likewise on a successful read.
	it := &item{EndsAt: r.p.now().Add(-ResolvedKeep - time.Second), Resolved: true}
	s := &state{Items: map[model.Fingerprint]*item{1: it}}
	r.p.apply(s, nil, r.p.now())
	if len(s.Items) != 0 {
		t.Fatal("apply kept an old alert")
	}
}

func TestStartTimeIsNeverInTheFuture(t *testing.T) {
	r := newRig(t, nil, nil)
	s := &state{Items: map[model.Fingerprint]*item{}}
	alerts := []ai.PromAlert{
		{Labels: map[string]string{"alertname": "A"}, ActiveAt: t0.Add(time.Hour)},
		{Labels: map[string]string{"alertname": "B"}},
		{Labels: map[string]string{"alertname": "B"}}, // the same alert twice is one
		{},
		{Labels: map[string]string{"alertname": "C", "bad name": "x"}},
		{Labels: map[string]string{"alertname": "D"}, Annotations: map[string]string{"bad name": "x"}},
	}
	r.p.apply(s, alerts, t0)
	if len(s.Items) != 2 || s.Status.Dropped != 3 {
		t.Fatalf("%d items, %d dropped", len(s.Items), s.Status.Dropped)
	}
	for _, it := range s.Items {
		if !it.StartsAt.Equal(t0) {
			t.Errorf("start %v", it.StartsAt)
		}
	}
}

func TestStoreReadFailures(t *testing.T) {
	ctx := context.Background()
	b := newHook()
	r, _, log := storedRig(t, b)
	b.load = func(int) error { return errDown }
	r.p.Poll(ctx)
	if !log.has("cannot read the shared store") || b.saves != 0 {
		t.Fatal("wrote over a store it could not read")
	}
	// A replica that does not lead answers from the store, so it reports the failure.
	r.p.SetLeader(func(string) bool { return false })
	if _, err := r.p.Snapshot(ctx, "default"); !errors.Is(err, errDown) {
		t.Fatal(err)
	}
	if _, err := r.p.Status(ctx, "default", true); !errors.Is(err, errDown) {
		t.Fatal(err)
	}
}

func TestUnreadableSnapshotIsReplaced(t *testing.T) {
	b := newHook()
	r, _, log := storedRig(t, b)
	b.put(t, pullKey("default"), []byte("not gzip"))
	r.p.Poll(context.Background())
	if !log.has("unreadable snapshot") {
		t.Fatal("not reported")
	}
	if st, err := decodeState(b.get(t, pullKey("default"))); err != nil || len(st.Items) != 1 {
		t.Fatal(st, err)
	}
}

func TestANewLeaderTakesTheLastAttemptFromTheStore(t *testing.T) {
	ctx := context.Background()
	b := newHook()
	r, f, _ := storedRig(t, b)
	r.p.Poll(ctx)
	r.advance(time.Second)
	f.setStatus(500)
	r.p.Poll(ctx)
	saves := b.saves
	next := newRig(t, endpoints{"default": f.endpoint(t, "")}, func(o *Options) { o.Backend = b })
	next.advance(2 * time.Second)
	next.p.Poll(ctx)
	// The same error just after the stored attempt is not written again.
	if b.saves != saves {
		t.Fatalf("%d writes", b.saves-saves)
	}
}

func gz(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestDecodeStateRefuses(t *testing.T) {
	ok := gz(t, `{}`)
	many := make([]string, MaxAlerts+1)
	for i := range many {
		many[i] = fmt.Sprintf(`"%016x":{}`, i+1)
	}
	for name, raw := range map[string][]byte{
		"not gzip":  []byte("plain"),
		"truncated": ok[:len(ok)-4],
		"not json":  gz(t, "nope"),
		"too large": gz(t, strings.Repeat(" ", maxSnapshotJSON+1)),
		"no alerts": gz(t, `{"alerts":null}`),
		"too many":  gz(t, `{"alerts":{`+strings.Join(many, ",")+`}}`),
		"null item": gz(t, `{"alerts":{"0000000000000001":null}}`),
	} {
		if st, err := decodeState(raw); err == nil || st != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if st, err := decodeState(nil); st != nil || err != nil {
		t.Errorf("empty: %v %v", st, err)
	}
}

func TestEncodeStateRefuses(t *testing.T) {
	one := func(it *item) *state { return &state{Items: map[model.Fingerprint]*item{1: it}} }
	noise := make([]byte, maxSnapshotBytes*2)
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		st   *state
		want string
	}{
		"time":       {one(&item{EndsAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}), "year"},
		"json":       {one(&item{Labels: model.LabelSet{"a": model.LabelValue(strings.Repeat("x", maxSnapshotJSON))}}), "too large"},
		"compressed": {one(&item{Labels: model.LabelSet{"a": model.LabelValue(base64.StdEncoding.EncodeToString(noise))}}), "compressed bytes"},
	} {
		if _, err := encodeState(c.st); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestASnapshotThatCannotBeEncodedIsReported(t *testing.T) {
	b := newHook()
	r, _, log := storedRig(t, b)
	r.now = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	r.p.Poll(context.Background())
	if !log.has("cannot encode") || b.saves != 0 {
		t.Fatal(log.got)
	}
}

func TestPersistConflictsAndErrors(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, b *hookBackend, cancel context.CancelFunc)
		log   string
		saves int
		saved bool
	}{
		{"one conflict is retried", func(_ *testing.T, b *hookBackend, _ context.CancelFunc) {
			b.save = func(n int) error {
				if n == 1 {
					return store.ErrConflict
				}
				return nil
			}
		}, "", 2, true},
		{"save fails", func(_ *testing.T, b *hookBackend, _ context.CancelFunc) {
			b.save = func(int) error { return errDown }
		}, "cannot save", 1, false},
		{"always conflicting", func(_ *testing.T, b *hookBackend, _ context.CancelFunc) {
			b.save = func(int) error { return store.ErrConflict }
		}, "cannot save", store.CASAttempts, false},
		{"reload fails", func(_ *testing.T, b *hookBackend, _ context.CancelFunc) {
			b.save = func(int) error { return store.ErrConflict }
			b.load = func(n int) error {
				if n > 1 {
					return errDown
				}
				return nil
			}
		}, "cannot reload", 1, false},
		{"stopped while retrying", func(_ *testing.T, b *hookBackend, cancel context.CancelFunc) {
			b.save = func(int) error { cancel(); return store.ErrConflict }
		}, "", 1, false},
		{"another replica wrote the cluster", func(t *testing.T, b *hookBackend, _ context.CancelFunc) {
			b.save = func(int) error {
				b.put(t, pullKey("default"), gz(t, `{}`))
				return store.ErrConflict
			}
		}, "", 1, false},
	}
	for _, c := range cases {
		b := newHook()
		r, _, log := storedRig(t, b)
		ctx, cancel := context.WithCancel(context.Background())
		c.setup(t, b, cancel)
		r.p.Poll(ctx)
		cancel()
		b.load = nil
		st, err := decodeState(b.get(t, pullKey("default")))
		if err != nil {
			t.Fatal(c.name, err)
		}
		if saved := st != nil && len(st.Items) == 1; saved != c.saved || b.saves != c.saves {
			t.Errorf("%s: saved %v after %d writes", c.name, saved, b.saves)
		}
		if c.log != "" && !log.has(c.log) {
			t.Errorf("%s: logged %v", c.name, log.got)
		}
	}
}

// nilData answers a store that has no values yet with a nil map.
type nilData struct{ *hookBackend }

func (b nilData) Load(ctx context.Context) (store.Snapshot, error) {
	s, err := b.hookBackend.Load(ctx)
	if len(s.Data) == 0 {
		s.Data = nil
	}
	return s, err
}

func TestPersistIntoAnEmptyStore(t *testing.T) {
	b := newHook()
	r, _, _ := storedRig(t, nilData{b})
	r.p.Poll(context.Background())
	if len(b.get(t, pullKey("default"))) == 0 {
		t.Fatal("not written")
	}
}

func TestPersistSkipsWhatIsAlreadyStored(t *testing.T) {
	ctx := context.Background()
	b := newHook()
	r, _, _ := storedRig(t, b)
	r.p.Poll(ctx)
	saves := b.saves
	// Marked as changed, but it encodes to the stored bytes.
	base, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := r.p.clusters["default"]
	raw, err := encodeState(st)
	if err != nil {
		t.Fatal(err)
	}
	base.Data[pullKey("default")] = raw
	st.dirty = true
	r.p.persist(ctx, base, []string{"default"}, []string{"default"})
	if b.saves != saves {
		t.Fatal("wrote the same bytes")
	}
}
