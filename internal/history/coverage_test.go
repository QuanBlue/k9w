package history

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// setWait shortens one of the waits for a test. Call it before the recorder
// is made, so that the old value comes back after the recorder is closed.
func setWait(t *testing.T, v *time.Duration, d time.Duration) {
	t.Helper()
	old := *v
	*v = d
	t.Cleanup(func() { *v = old })
}

// logBuffer is a logger output shared by the recorder's goroutines and the test.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *logBuffer) logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// scripted is a store whose answers the test sets.
type scripted struct {
	mu       sync.Mutex
	data     map[string][]byte // nil: snapshots carry no data
	loadErr  error
	saveErr  error
	saveErrs int // fail this many Saves with saveErr, then succeed; 0: always
	loads    int
	saves    int
	onSave   func()
}

func (s *scripted) Load(context.Context) (store.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loads++
	if s.loadErr != nil {
		return store.Snapshot{}, s.loadErr
	}
	var d map[string][]byte
	if s.data != nil {
		d = map[string][]byte{}
		for k, v := range s.data {
			d[k] = v
		}
	}
	return store.Snapshot{Data: d}, nil
}

func (s *scripted) Save(_ context.Context, _ store.Snapshot, data map[string][]byte) error {
	s.mu.Lock()
	s.saves++
	f := s.onSave
	fail := s.saveErr != nil && (s.saveErrs == 0 || s.saves <= s.saveErrs)
	err := s.saveErr
	s.mu.Unlock()
	if f != nil {
		f()
	}
	if fail {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data = data
	return nil
}

func (s *scripted) set(f func(*scripted)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

func gzipped(t *testing.T, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestTrackedAndBookkeeping(t *testing.T) {
	if _, ok := Tracked(kube.GVR{Version: "v1", Resource: "pods"}); ok {
		t.Error("pods are recorded")
	}
	if k, ok := Tracked(kube.GVR{Group: "apps", Version: "v1beta2", Resource: "deployments"}); !ok || k.GVR.Version != "v1" || k.Name != "Deployment" {
		t.Errorf("another version: %+v %v", k, ok)
	}
	if !Bookkeeping("deployment.kubernetes.io/revision") || Bookkeeping("team") {
		t.Error("bookkeeping annotations")
	}
	r, _ := newRecorder(t, Options{})
	if s := r.Status(kube.GVR{Version: "v1", Resource: "pods"}); s != "" {
		t.Errorf("status of a kind that is not recorded: %q", s)
	}
}

func TestNormalizeEdges(t *testing.T) {
	// Without metadata: an empty one, and the kind from the Kind.
	n := Normalize(cms, kube.Object{"data": map[string]any{"a": "b"}}, nil)
	body, _, err := Canonical(n)
	if err != nil || body != `{"apiVersion":"v1","data":{"a":"b"},"kind":"ConfigMap","metadata":{}}` {
		t.Fatalf("%s %v", body, err)
	}
	// A Secret value that is not a string is hashed from its JSON.
	key := []byte("k")
	s := Normalize(secrets, kube.Object{"metadata": map[string]any{"name": "s"}, "data": map[string]any{"flag": true, "text": "true"}}, key)
	data := s["data"].(map[string]any)
	if data["flag"] != hashValue(key, "true") || !strings.HasPrefix(data["flag"].(string), "hmac:") {
		t.Fatalf("%v", data)
	}
	if _, _, err := Canonical(kube.Object{"x": math.NaN()}); err == nil {
		t.Fatal("NaN encoded")
	}
	// A manager name is cut to 64 bytes without splitting a rune.
	long := strings.Repeat("a", 63) + "é" + "tail"
	obj := kube.Object{"metadata": map[string]any{"managedFields": []any{map[string]any{"manager": long, "time": "2026-01-01T00:00:00Z"}}}}
	if got := Manager(obj); got != strings.Repeat("a", 63) {
		t.Fatalf("manager %q", got)
	}
}

func TestChangesEdges(t *testing.T) {
	a := object(t, `{"metadata":{"labels":{"app.kubernetes.io/name":"x"}},"spec":{"containers":[{"name":"a"},{"name":"b"}],"args":["a","b"],"v":null,"w":""}}`)
	b := object(t, `{"metadata":{"labels":{"app.kubernetes.io/name":"y"}},"spec":{"containers":[{"name":"b"},{"name":"a"}],"args":["a","c"],"v":"x","w":"z"}}`)
	got := Changes(a, b, false)
	want := []string{
		"metadata.labels[app.kubernetes.io/name] x→y",
		"spec.args[1] b→c",
		"spec.containers reordered",
		"spec.v null→x",
		`spec.w ""→z`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestRecorderSkipsWhatCannotBeStored(t *testing.T) {
	r, c := newRecorder(t, Options{})
	// An object JSON cannot write is not recorded.
	r.Observe(cms, kube.Object{"metadata": map[string]any{"name": "nan", "namespace": "default"}, "data": map[string]any{"x": math.NaN()}})
	// Written without an account names nobody: nothing to record.
	r.Written(cms, object(t, `{"metadata":{"name":"anon","namespace":"default"},"data":{"a":"1"}}`), "", "apply")
	r.mu.Lock()
	cached, queued := len(r.cache), len(r.queue)
	r.mu.Unlock()
	if cached != 0 || queued != 0 {
		t.Fatalf("cached %d, queued %d", cached, queued)
	}

	// Too large a body: the version keeps its hash, not its content, and
	// there is no state before it to show.
	big := func(rv, fill string) kube.Object {
		return object(t, fmt.Sprintf(`{"metadata":{"name":"big","namespace":"default","uid":"u","resourceVersion":%q},"data":{"x":%q}}`, rv, strings.Repeat(fill, MaxBody)))
	}
	r.Observe(cms, big("1", "a"))
	c.add(time.Second)
	r.Observe(cms, big("2", "b"))
	vs := versions(t, r, cms, "big")
	if len(vs) != 1 || vs[0].Body != "" || vs[0].Hash == "" || vs[0].Baseline {
		t.Fatalf("%+v", vs)
	}
	if unpack(cached0(r, cms.key("default", "big"))) != nil {
		t.Fatal("a body over MaxBody is cached")
	}
}

func cached0(r *Recorder, key string) cached {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cache[key]
}

func TestForgetAndTheCacheBounds(t *testing.T) {
	r, _ := newRecorder(t, Options{})
	cm := object(t, `{"metadata":{"name":"c","namespace":"default"},"data":{"a":"1"}}`)
	r.Observe(cms, cm)
	r.mu.Lock()
	n, size := len(r.cache), r.cacheBytes
	r.mu.Unlock()
	if n != 1 || size == 0 {
		t.Fatalf("cached %d, %d bytes", n, size)
	}
	r.Forget(cms, cm)
	r.mu.Lock()
	n, size = len(r.cache), r.cacheBytes
	// Full: a new object is not kept in memory.
	for i := range maxCacheObjects {
		r.cache[fmt.Sprint("x/", i)] = cached{}
	}
	r.mu.Unlock()
	if n != 0 || size != 0 {
		t.Fatalf("after Forget: %d, %d bytes", n, size)
	}
	r.Observe(cms, cm)
	r.mu.Lock()
	_, kept := r.cache[cms.key("default", "c")]
	r.mu.Unlock()
	if kept {
		t.Fatal("cached past maxCacheObjects")
	}
	if unpack(cached{packed: []byte{0xff, 0xff, 0xff}}) != nil {
		t.Fatal("a damaged packed body was read")
	}
}

func TestEnqueueDropsWhenTheQueueIsFull(t *testing.T) {
	logs := &logBuffer{}
	r := &Recorder{queue: make(chan entry), log: logs.logger()} // nobody reads
	for range 100 {
		r.enqueue(entry{key: "k"})
	}
	out := logs.String()
	if r.dropped != 100 || strings.Count(out, "some are not recorded") != 2 || !strings.Contains(out, "dropped=1\n") || !strings.Contains(out, "dropped=100\n") {
		t.Fatalf("dropped %d, logs %s", r.dropped, out)
	}
}

func TestBatchBounds(t *testing.T) {
	var b batch
	for i := range maxPending + 1 {
		b.add(entry{key: fmt.Sprint(i)})
	}
	if len(b.entries) != maxPending || b.entries[0].key != "1" {
		t.Fatalf("%d entries, first %q", len(b.entries), b.entries[0].key)
	}
	b = batch{}
	half := strings.Repeat("x", maxPendingBytes/2+1)
	b.add(entry{key: "a", v: Version{Body: half}})
	b.add(entry{key: "b", v: Version{Body: half}, prev: &Version{Body: "y"}})
	if len(b.entries) != 1 || b.entries[0].key != "b" || b.bytes != len(half)+1 {
		t.Fatalf("%d entries, %d bytes", len(b.entries), b.bytes)
	}
	// One entry alone stays, however large.
	b = batch{}
	b.add(entry{key: "huge", v: Version{Body: strings.Repeat("x", maxPendingBytes+1)}})
	if len(b.entries) != 1 {
		t.Fatal("a lone large entry was dropped")
	}
}

func TestVersionsOfOwnObjectsAndState(t *testing.T) {
	r, _ := newRecorder(t, Options{Own: func(_ kube.GVR, ns, _ string) bool { return ns == "k9w" }})
	if vs, err := r.Versions(t.Context(), cms, "k9w", "anything"); vs != nil || err != nil {
		t.Fatalf("%v %v", vs, err)
	}
	obj := deploy(t, "5", 3)
	o, hash, err := r.State(deploys, obj)
	if err != nil {
		t.Fatal(err)
	}
	body, want, _ := Canonical(Normalize(deploys, obj, r.hashKey))
	if hash != want || !strings.Contains(body, `"replicas":3`) || o["status"] != nil {
		t.Fatalf("%v %s", o, hash)
	}
	var nilRec *Recorder
	nilRec.Flush(t.Context())
	nilRec.Close()
	nilRec.Start(t.Context())
}

// gated is a store whose Loads wait until the test opens the gate.
type gated struct {
	store.Backend
	entered chan struct{}
	gate    chan struct{}
	once    sync.Once
}

func newGated() *gated {
	return &gated{Backend: store.NewMemoryBackend(), entered: make(chan struct{}, 1), gate: make(chan struct{})}
}

func (g *gated) Load(ctx context.Context) (store.Snapshot, error) {
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-g.gate
	return g.Backend.Load(ctx)
}

func (g *gated) open() { g.once.Do(func() { close(g.gate) }) }

func TestFlushGivesUpWithItsContext(t *testing.T) {
	setWait(t, &writeDelay, time.Hour) // only Flush makes the writer store
	g := newGated()
	r, _ := newRecorder(t, Options{Shards: []store.Backend{g}})
	defer g.open()
	cm := object(t, `{"metadata":{"name":"c","namespace":"default"},"data":{"a":"1"}}`)
	r.Written(cms, cm, "alice", "apply")

	// The writer takes the request, then waits for the store.
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	r.Flush(ctx)
	if ctx.Err() == nil {
		t.Fatal("Flush returned before its context ended")
	}
	<-g.entered
	// The writer is busy: a Flush whose context has ended does not wait.
	gone, stop := context.WithCancel(t.Context())
	stop()
	r.Flush(gone)

	g.open()
	r.Close()
	// After Close, Flush returns at once.
	r.Flush(t.Context())
	vs, err := r.Versions(t.Context(), cms, "default", "c")
	if err != nil || len(vs) != 1 || vs[0].User != "alice" {
		t.Fatalf("%+v %v", vs, err)
	}
}

func TestCloseStoresWhatIsQueued(t *testing.T) {
	setWait(t, &writeDelay, time.Hour)
	g := newGated()
	r, _ := newRecorder(t, Options{Shards: []store.Backend{g}})
	defer g.open()
	write := func(i int) {
		r.Written(cms, object(t, fmt.Sprintf(`{"metadata":{"name":"c%d","namespace":"default"},"data":{"a":"1"}}`, i)), "alice", "apply")
	}
	write(0)
	go r.Flush(context.Background())
	<-g.entered // the writer waits for the store, with c0
	for i := 1; i <= 64; i++ {
		write(i)
	}
	closed := make(chan struct{})
	go func() { r.Close(); close(closed) }()
	eventually(t, "Close stops the writer", func() bool {
		select {
		case <-r.stop:
			return true
		default:
			return false
		}
	})
	g.open()
	<-closed
	for i := 0; i <= 64; i++ {
		if vs, err := r.Versions(t.Context(), cms, "default", fmt.Sprintf("c%d", i)); err != nil || len(vs) != 1 {
			t.Fatalf("c%d: %+v %v", i, vs, err)
		}
	}
}

func TestWriterRetriesAfterAFailure(t *testing.T) {
	setWait(t, &writeDelay, 5*time.Millisecond)
	logs := &logBuffer{}
	b := &scripted{data: map[string][]byte{}, saveErr: errors.New("etcd is slow"), saveErrs: 1}
	r, _ := newRecorder(t, Options{Shards: []store.Backend{b}, Logger: logs.logger()})
	r.Written(cms, object(t, `{"metadata":{"name":"c","namespace":"default"},"data":{"a":"1"}}`), "alice", "apply")
	// No Flush: the writer's own timer stores it, and tries again.
	eventually(t, "stored after a retry", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.saves >= 2 && b.data[dataKey] != nil
	})
	if !strings.Contains(logs.String(), "cannot store changes") || !strings.Contains(logs.String(), "etcd is slow") {
		t.Fatalf("logs: %s", logs.String())
	}
	if vs, err := r.Versions(t.Context(), cms, "default", "c"); err != nil || len(vs) != 1 {
		t.Fatalf("%+v %v", vs, err)
	}
}

func TestSecretsSettingStoreErrors(t *testing.T) {
	ctx := t.Context()
	logs := &logBuffer{}
	// The store stops answering after the switch was stored.
	flaky := &scripted{data: map[string][]byte{}}
	r, _ := newRecorder(t, Options{Shards: []store.Backend{flaky}, Logger: logs.logger()})
	if err := r.SetSecrets(ctx, true, "root"); err != nil {
		t.Fatal(err)
	}
	flaky.set(func(s *scripted) { s.loadErr = errors.New("down") })
	if err := r.SetSecrets(ctx, false, "root"); err == nil || !r.RecordsSecrets() {
		t.Fatalf("SetSecrets: %v, on %v", err, r.RecordsSecrets())
	}
	// What is known stays.
	if st, err := r.Secrets(ctx); err == nil || !st.Secrets {
		t.Fatalf("%+v %v", st, err)
	}

	// Unsealed (no key) and damaged: off, with a warning.
	damaged := &scripted{data: map[string][]byte{settingsKey: []byte("{")}}
	r, _ = newRecorder(t, Options{Shards: []store.Backend{damaged}, Logger: logs.logger()})
	if st, err := r.Secrets(ctx); err != nil || st.Secrets {
		t.Fatalf("%+v %v", st, err)
	}
	if !strings.Contains(logs.String(), "the stored setting cannot be read") {
		t.Fatalf("logs: %s", logs.String())
	}

	// A store without data yet.
	empty := &scripted{}
	r, _ = newRecorder(t, Options{Shards: []store.Backend{empty}})
	if err := r.SetSecrets(ctx, true, "root"); err != nil || empty.data[settingsKey] == nil {
		t.Fatalf("%v %v", err, empty.data)
	}
	var stored SecretsSetting
	if err := json.Unmarshal(empty.data[settingsKey], &stored); err != nil || !stored.Secrets || stored.By != "root" {
		t.Fatalf("%+v %v", stored, err)
	}

	busy := &scripted{data: map[string][]byte{}, saveErr: store.ErrConflict}
	r, _ = newRecorder(t, Options{Shards: []store.Backend{busy}})
	if err := r.SetSecrets(ctx, true, "root"); !errors.Is(err, store.ErrConflict) || busy.saves != store.CASAttempts {
		t.Fatalf("%v after %d saves", err, busy.saves)
	}
	cctx, cancel := context.WithCancel(ctx)
	gone := &scripted{data: map[string][]byte{}, saveErr: store.ErrConflict, onSave: cancel}
	r, _ = newRecorder(t, Options{Shards: []store.Backend{gone}})
	if err := r.SetSecrets(cctx, true, "root"); !errors.Is(err, context.Canceled) || gone.saves != 1 {
		t.Fatalf("%v after %d saves", err, gone.saves)
	}
}

func TestTurningSecretsOffForgetsThem(t *testing.T) {
	r, _ := newRecorder(t, Options{})
	ctx := t.Context()
	if err := r.SetSecrets(ctx, true, "root"); err != nil {
		t.Fatal(err)
	}
	r.Observe(secrets, secretObject(t, "1", "a"))
	r.Observe(cms, object(t, `{"metadata":{"name":"c","namespace":"default"},"data":{"a":"1"}}`))
	if err := r.SetSecrets(ctx, false, "root"); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.cache[secrets.key("default", "db")]; ok || len(r.cache) != 1 {
		t.Fatalf("cache: %v", r.cache)
	}
}

func TestDecodeRefusesDamagedDocuments(t *testing.T) {
	s := &docStore{}
	sealed := &docStore{key: make([]byte, 32)}
	good := gzipped(t, []byte(`{"version":1,"objects":{"k":[{"id":"a","t":1,"h":"x"}]}}`))
	if d, err := s.decode(0, good); err != nil || len(d.Objects["k"]) != 1 {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err := s.decode(0, gzipped(t, []byte(`{"version":1,"objects":null}`))); err != nil || d.Objects == nil {
		t.Fatalf("null objects: %+v %v", d, err)
	}
	for name, tc := range map[string]struct {
		s   *docStore
		raw []byte
	}{
		"sealed with another key": {sealed, good},
		"not gzip":                {s, []byte("plain text")},
		"gzip body broken":        {s, append(append([]byte{}, good[:12]...), bytes.Repeat([]byte{0xff}, 20)...)},
		"expands too far":         {s, gzipped(t, make([]byte, maxDecoded+1))},
		"not JSON":                {s, gzipped(t, []byte("{"))},
		"newer":                   {s, gzipped(t, []byte(`{"version":2}`))},
	} {
		if _, err := tc.s.decode(0, tc.raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := sealed.decode(0, good); !errors.Is(err, store.ErrDecrypt) {
		t.Errorf("sealed: %v", err)
	}
	if _, err := s.decode(0, gzipped(t, []byte(`{"version":2}`))); !errors.Is(err, errNewer) {
		t.Errorf("newer: %v", err)
	}
}

func TestEncodeWhenNothingFits(t *testing.T) {
	// Only names, no versions: nothing can be dropped to make room.
	d := emptyDocument()
	for range 60_000 {
		d.Objects[newID()+newID()] = []*Version{}
	}
	if _, err := (&docStore{}).encode(0, d); err == nil || !strings.Contains(err.Error(), "does not fit") {
		t.Fatalf("%v", err)
	}
	if emptyDocument().dropOldest() {
		t.Fatal("dropped from an empty document")
	}
	// The oldest eighth goes, and an object left without versions with it.
	d = emptyDocument()
	d.Objects["old"] = []*Version{{T: 1}}
	for i := range 8 {
		d.Objects["new"] = append(d.Objects["new"], &Version{T: int64(10 + i)})
	}
	if !d.dropOldest() || d.Objects["old"] != nil || len(d.Objects["new"]) != 8 {
		t.Fatalf("%+v", d.Objects)
	}
}

func TestReadingTheStoreFails(t *testing.T) {
	ctx := t.Context()
	logs := &logBuffer{}
	s := &docStore{shards: []store.Backend{&scripted{loadErr: errors.New("down")}}, now: time.Now, keep: time.Hour, max: 5, log: logs.logger()}
	if _, err := s.versions(ctx, "k"); err == nil {
		t.Error("versions: no error")
	}
	if _, err := s.latest(ctx); err == nil {
		t.Error("latest: no error")
	}
	// A document sealed with keys a restore replaced is gone, not an error.
	b := store.NewMemoryBackend()
	a, _ := newRecorder(t, Options{Shards: []store.Backend{b}, Key: []byte("one")})
	a.Written(cms, object(t, `{"metadata":{"name":"c","namespace":"default"},"data":{"a":"1"}}`), "alice", "apply")
	a.Flush(ctx)
	other, _ := newRecorder(t, Options{Shards: []store.Backend{b}, Key: []byte("two")})
	if vs, err := other.Versions(ctx, cms, "default", "c"); vs != nil || err != nil {
		t.Errorf("replaced keys: %v %v", vs, err)
	}
	// Another damage is an error for versions, and a skipped shard for latest.
	broken := &scripted{data: map[string][]byte{dataKey: []byte("not gzip")}}
	good := store.NewMemoryBackend()
	s = &docStore{shards: []store.Backend{broken, good}, now: time.Now, keep: time.Hour, max: 5, log: logs.logger()}
	if err := s.add(ctx, 1, []entry{{key: "on-good", v: Version{T: time.Now().UnixMilli(), Hash: "h"}}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.latest(ctx); err != nil || got["on-good"] != "h" || !strings.Contains(logs.String(), "a stored document cannot be read") {
		t.Fatalf("latest: %v %v %s", got, err, logs.String())
	}
	keyOnBroken := ""
	for i := 0; keyOnBroken == ""; i++ {
		if k := fmt.Sprint("k", i); s.shard(k) == 0 {
			keyOnBroken = k
		}
	}
	if _, err := s.versions(ctx, keyOnBroken); err == nil {
		t.Error("versions of a damaged shard: no error")
	}
}

func TestAddErrors(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	logs := &logBuffer{}
	ds := func(b store.Backend) *docStore {
		return &docStore{shards: []store.Backend{b}, now: func() time.Time { return now }, keep: time.Hour, max: 5, log: logs.logger()}
	}
	e := []entry{{key: "k", v: Version{T: now.UnixMilli(), Hash: "h"}}}

	if err := ds(&scripted{loadErr: errors.New("down")}).add(ctx, 0, e); err == nil {
		t.Error("load error lost")
	}
	newer := &scripted{data: map[string][]byte{dataKey: gzipped(t, []byte(`{"version":2}`))}}
	if err := ds(newer).add(ctx, 0, e); !errors.Is(err, errNewer) || newer.saves != 0 {
		t.Errorf("newer: %v, %d saves", err, newer.saves)
	}
	// Damaged: replaced, with an error in the log.
	broken := &scripted{data: map[string][]byte{dataKey: []byte("x"), "other": []byte("kept")}}
	if err := ds(broken).add(ctx, 0, e); err != nil || string(broken.data["other"]) != "kept" || !strings.Contains(logs.String(), "unreadable and is replaced") {
		t.Errorf("broken: %v %s", err, logs.String())
	}
	// An object whose versions are all past the retention leaves the document.
	old := emptyDocument()
	old.Objects["expired"] = []*Version{{ID: "a", T: now.Add(-2 * time.Hour).UnixMilli(), Hash: "o"}}
	raw, err := ds(nil).encode(0, old)
	if err != nil {
		t.Fatal(err)
	}
	withOld := &scripted{data: map[string][]byte{dataKey: raw}}
	if err := ds(withOld).add(ctx, 0, e); err != nil {
		t.Fatal(err)
	}
	if d, err := ds(nil).decode(0, withOld.data[dataKey]); err != nil || d.Objects["expired"] != nil || len(d.Objects["k"]) != 1 {
		t.Errorf("pruned: %+v %v", d, err)
	}
	empty := &scripted{}
	if err := ds(empty).add(ctx, 0, e); err != nil || empty.data[dataKey] == nil {
		t.Errorf("nil data: %v", err)
	}
	busy := &scripted{data: map[string][]byte{}, saveErr: store.ErrConflict}
	if err := ds(busy).add(ctx, 0, e); !errors.Is(err, store.ErrConflict) || busy.saves != store.CASAttempts {
		t.Errorf("conflicts: %v after %d", err, busy.saves)
	}
	cctx, cancel := context.WithCancel(ctx)
	gone := &scripted{data: map[string][]byte{}, saveErr: store.ErrConflict, onSave: cancel}
	if err := ds(gone).add(cctx, 0, e); !errors.Is(err, context.Canceled) || gone.saves != 1 {
		t.Errorf("cancelled: %v after %d", err, gone.saves)
	}
}

func TestMergeClaimsTheNextVersion(t *testing.T) {
	// A late report of an older resourceVersion with the content of the next
	// stored version: that version gets the account.
	vs := []*Version{{ID: "x", UID: "u", RV: "10", Hash: "b"}}
	got, changed := merge(vs, entry{v: Version{UID: "u", RV: "9", Hash: "b", User: "alice", Via: "apply"}})
	if !changed || len(got) != 1 || got[0].User != "alice" || got[0].Via != "apply" {
		t.Fatalf("%+v %v", got[0], changed)
	}
	// A write that only names its author adds nothing it cannot claim.
	got, changed = merge(vs, entry{noop: true, v: Version{UID: "u", RV: "11", Hash: "c", User: "bob"}})
	if changed || len(got) != 1 {
		t.Fatalf("noop: %+v %v", got, changed)
	}
}

func TestSealErrorsWithInvalidKeyLength(t *testing.T) {
	ctx := t.Context()
	ds := &docStore{
		shards: []store.Backend{store.NewMemoryBackend()},
		key:    []byte("short"),
		now:    time.Now,
		keep:   time.Hour,
		max:    5,
		log:    slog.New(slog.DiscardHandler),
	}
	if err := ds.saveSettings(ctx, SecretsSetting{Secrets: true}); err == nil {
		t.Error("saveSettings accepted invalid key length")
	}
	e := []entry{{key: "k", v: Version{T: time.Now().UnixMilli(), Hash: "h"}}}
	if err := ds.add(ctx, 0, e); err == nil {
		t.Error("add accepted invalid key length")
	}
}

func TestStartClientAndLatestErrors(t *testing.T) {
	// Client factory error: logs a warning and does not start watches.
	logs := &logBuffer{}
	r, _ := newRecorder(t, Options{
		Client: func() (*kube.Client, error) { return nil, errors.New("no kubeconfig") },
		Logger: logs.logger(),
	})
	r.Start(t.Context())
	if !strings.Contains(logs.String(), "no client to watch with") {
		t.Fatalf("expected client error log, got: %s", logs.String())
	}

	// Store load error on Start: logs warnings for latest() and followSetting(),
	// and still starts the watches.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Query().Get("watch") == "" {
			_, _ = io.WriteString(w, `{"metadata":{"resourceVersion":"1"},"items":[]}`)
			return
		}
		w.(http.Flusher).Flush()
		<-req.Context().Done()
	}))
	t.Cleanup(srv.Close)
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	logs2 := &logBuffer{}
	failingStore := &scripted{loadErr: errors.New("store down")}
	r2 := New(Options{
		Shards: []store.Backend{failingStore},
		Client: f.OwnClient,
		Logger: logs2.logger(),
		Poll:   20 * time.Millisecond,
	})
	t.Cleanup(r2.Close)
	r2.Start(t.Context())
	eventually(t, "watches start despite store error", func() bool {
		return r2.Status(cms.GVR) == WatchOK &&
			strings.Contains(logs2.String(), "cannot read the stored history") &&
			strings.Contains(logs2.String(), "cannot read the stored setting")
	})
}

func TestWatchRetriesErrorsAndEvents(t *testing.T) {
	setWait(t, &retryFirst, 2*time.Millisecond)
	setWait(t, &retryMax, 10*time.Millisecond)
	setWait(t, &retryRefused, 5*time.Millisecond)
	setWait(t, &minWatch, 5*time.Millisecond)

	// Scripted API for ConfigMaps:
	// list 1: returns 500 (default -> WatchUnavailable, retries after wait)
	// list 2: returns 410 Gone (retries without setting WatchUnavailable)
	// list 3: returns cm "stale" (which will be forgotten on relist) + cm "live"
	// watch 1: sends DELETED for "live", then ends cleanly with EOF right away
	//          (triggers minWatch pause and watch loop retry)
	// watch 2: sleeps > retryMax (15ms), then returns 500 to reset delay = retryFirst
	// list 4: returns empty items (forgets "stale" from cache!)
	// watch 3: holds open until ctx canceled, then returns EOF cleanly
	var listCount, watchCount atomic.Int32
	watch3Ready := make(chan struct{})
	watch3Release := make(chan struct{})
	var watch3Once sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path != "/api/v1/configmaps" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","code":404,"reason":"NotFound"}`)
			return
		}
		if req.URL.Query().Get("watch") == "" {
			switch listCount.Add(1) {
			case 1:
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","code":500,"reason":"InternalError"}`)
			case 2:
				w.WriteHeader(http.StatusGone)
				_, _ = io.WriteString(w, `{"kind":"Status","code":410,"reason":"Expired"}`)
			case 3:
				_, _ = io.WriteString(w, `{"metadata":{"resourceVersion":"10"},"items":[`+
					`{"metadata":{"name":"stale","namespace":"default","uid":"u1","resourceVersion":"9"},"data":{"a":"1"}},`+
					`{"metadata":{"name":"live","namespace":"default","uid":"u2","resourceVersion":"10"},"data":{"a":"1"}}`+
					`]}`)
			default:
				_, _ = io.WriteString(w, `{"metadata":{"resourceVersion":"20"},"items":[]}`)
			}
			return
		}
		switch watchCount.Add(1) {
		case 1:
			// Deliver a DELETED event and close immediately (io.EOF < minWatch).
			_, _ = io.WriteString(w, `{"type":"DELETED","object":{"metadata":{"name":"live","namespace":"default","uid":"u2","resourceVersion":"11"}}}`+"\n")
			w.(http.Flusher).Flush()
		case 2:
			// Stay open longer than retryMax, then error with 410 Gone so watch()
			// resets delay = retryFirst and triggers list 4.
			w.(http.Flusher).Flush()
			time.Sleep(15 * time.Millisecond)
			_, _ = io.WriteString(w, `{"type":"ERROR","object":{"kind":"Status","code":410,"reason":"Expired"}}`+"\n")
			w.(http.Flusher).Flush()
		default:
			w.(http.Flusher).Flush()
			watch3Once.Do(func() { close(watch3Ready) })
			select {
			case <-watch3Release:
			case <-req.Context().Done():
			}
		}
	}))
	t.Cleanup(srv.Close)

	f := kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	c, err := f.OwnClient()
	if err != nil {
		t.Fatal(err)
	}
	logs := &logBuffer{}
	r, _ := newRecorder(t, Options{Logger: logs.logger()})

	ctx, cancel := context.WithCancel(t.Context())
	lists := make(chan struct{}, 2)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.watch(ctx, c, cms, lists)
	}()

	<-watch3Ready
	// After list 4 returned empty items, both "live" (deleted in watch 1) and
	// "stale" (omitted in list 4) must be gone from cache.
	r.mu.Lock()
	_, hasStale := r.cache[cms.key("default", "stale")]
	_, hasLive := r.cache[cms.key("default", "live")]
	r.mu.Unlock()
	if hasStale || hasLive {
		t.Fatalf("expected stale and live forgotten from cache; stale=%v live=%v", hasStale, hasLive)
	}
	if !strings.Contains(logs.String(), "watch failed") {
		t.Fatalf("expected debug log for 500 failure, got: %s", logs.String())
	}

	cancel()
	close(watch3Release)
	<-done
}

func TestListAndWatchCtxDoneOnFastEOFAndFullSemaphore(t *testing.T) {
	setWait(t, &minWatch, time.Hour) // ensure minWatch pause hits <-ctx.Done()

	// Test list() returning ctx.Err() when lists semaphore is full.
	r, _ := newRecorder(t, Options{})
	full := make(chan struct{}, 1)
	full <- struct{}{}
	canceledCtx, cancelNow := context.WithCancel(t.Context())
	cancelNow()
	if _, err := r.list(canceledCtx, nil, cms, full); !errors.Is(err, context.Canceled) {
		t.Fatalf("list with full semaphore: got %v, want context.Canceled", err)
	}

	// Test listAndWatch returning ctx.Err() when watch ends with EOF and ctx is
	// canceled while waiting in the minWatch select.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Query().Get("watch") == "" {
			_, _ = io.WriteString(w, `{"metadata":{"resourceVersion":"1"},"items":[]}`)
			return
		}
		// Return immediately -> EOF right away -> enters minWatch select.
	}))
	t.Cleanup(srv.Close)
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	c, err := f.OwnClient()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	oldAfter := watchAfter
	watchAfter = func(d time.Duration) <-chan time.Time {
		if d == minWatch {
			cancel()
			return make(chan time.Time)
		}
		return oldAfter(d)
	}
	t.Cleanup(func() { watchAfter = oldAfter })

	if err := r.listAndWatch(ctx, c, cms, make(chan struct{}, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("listAndWatch after EOF + cancel: got %v, want context.Canceled", err)
	}
}

func TestListAndWatchReturnsWatchOpenError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Query().Get("watch") == "" {
			_, _ = io.WriteString(w, `{"metadata":{"resourceVersion":"1"},"items":[]}`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"kind":"Status","code":500,"reason":"InternalError"}`)
	}))
	t.Cleanup(srv.Close)

	f := kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	c, err := f.OwnClient()
	if err != nil {
		t.Fatal(err)
	}
	r, _ := newRecorder(t, Options{})
	err = r.listAndWatch(t.Context(), c, cms, make(chan struct{}, 1))
	se, ok := kube.AsStatus(err)
	if !ok || se.Code != http.StatusInternalServerError {
		t.Fatalf("watch open error: got %v, want HTTP 500 status error", err)
	}
}
