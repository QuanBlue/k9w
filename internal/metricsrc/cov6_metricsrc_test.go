package metricsrc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

// cov6Fault wraps a backend and fails it on demand.
type cov6Fault struct {
	store.Backend
	mu        sync.Mutex
	loadErr   error
	saveErr   error
	conflicts int // Save answers ErrConflict this many times (-1: always)
	onSave    func()
}

func (f *cov6Fault) Load(ctx context.Context) (store.Snapshot, error) {
	f.mu.Lock()
	err := f.loadErr
	f.mu.Unlock()
	if err != nil {
		return store.Snapshot{}, err
	}
	return f.Backend.Load(ctx)
}

func (f *cov6Fault) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	f.mu.Lock()
	if f.onSave != nil {
		f.onSave()
	}
	if f.saveErr != nil {
		err := f.saveErr
		f.mu.Unlock()
		return err
	}
	if f.conflicts != 0 {
		if f.conflicts > 0 {
			f.conflicts--
		}
		f.mu.Unlock()
		return store.ErrConflict
	}
	f.mu.Unlock()
	return f.Backend.Save(ctx, base, data)
}

func cov6RawPut(t *testing.T, b store.Backend, entry string, raw []byte) {
	t.Helper()
	ctx := context.Background()
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{}
	for k, v := range snap.Data {
		data[k] = v
	}
	data[entry] = raw
	if err := b.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
}

func cov6Record(t *testing.T, b store.Backend, entry string) record {
	t.Helper()
	snap, _ := b.Load(context.Background())
	var r record
	if err := json.Unmarshal(snap.Data[entry], &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCov6ConfigureAndHelpers(t *testing.T) {
	ctx := context.Background()
	s := New(Options{})
	if s.Writable() {
		t.Fatal("writable before Configure")
	}
	s.Configure(store.NewMemoryBackend(), testKey(t))
	if !s.Writable() {
		t.Fatal("not writable after Configure")
	}
	srv := newPromServer(t)
	if _, err := s.Put(ctx, "prod", PutInput{Config: Config{Kind: KindPrometheus, URL: srv.URL, AuthType: AuthBearer}, Secret: str(token)}, strings.Repeat("é", 100)); err != nil {
		t.Fatal(err)
	}
	v, _ := s.View(ctx, "prod")
	if n := len([]rune(v.Override.By)); n != 64 {
		t.Errorf("by is %d runes", n)
	}
	if clipRunes("abc", 5) != "abc" || clipRunes("abcdef", 2) != "ab" {
		t.Error("clipRunes")
	}
	// A long kind is cut in the message.
	_, err := Config{Kind: strings.Repeat("k", 100), URL: "http://h"}.normalize()
	if err == nil || strings.Contains(err.Error(), strings.Repeat("k", 41)) {
		t.Errorf("%v", err)
	}
	if clip("ab", 5) != "ab" {
		t.Error("clip")
	}
	// A VictoriaMetrics cluster without a tenant reads tenant 0.
	if got := (Config{Kind: KindVMCluster, URL: "http://vm:8481/"}).baseURL(); got != "http://vm:8481/select/0/prometheus" {
		t.Errorf("%s", got)
	}
	for c, want := range map[string]bool{"": true, "default": true, "prod": false} {
		if IsPrimary(c) != want {
			t.Errorf("IsPrimary(%q)", c)
		}
	}
}

func TestCov6BadRecords(t *testing.T) {
	ctx := context.Background()
	srv := newPromServer(t)
	newS := func(key []byte) (*Sources, *store.MemoryBackend) {
		b := store.NewMemoryBackend()
		return New(Options{Backend: b, Key: key}), b
	}
	key := testKey(t)
	var put func(entry string, raw []byte)
	problem := func(s *Sources, cluster string) string {
		v, err := s.View(ctx, cluster)
		if err != nil || v.Override == nil {
			t.Fatalf("%v %+v", err, v)
		}
		if s.Override(cluster) != nil {
			t.Errorf("%s: a record with a problem gives an endpoint", cluster)
		}
		return v.Override.Problem
	}

	s, b := newS(key)
	put = func(entry string, raw []byte) { cov6RawPut(t, b, entry, raw); s.forget() }
	put(entryOf("junk"), []byte("not json"))
	if p := problem(s, "junk"); !strings.Contains(p, "not a record") {
		t.Errorf("junk: %q", p)
	}
	if _, err := s.Test(ctx, "junk", TestInput{}); !errors.Is(err, ErrNoSource) {
		t.Errorf("%v", err)
	}
	// A record whose configuration is not valid any more.
	bad, _ := json.Marshal(record{V: recordVersion, Config: Config{Kind: "x", URL: "http://h"}})
	put(entryOf("badcfg"), bad)
	if p := problem(s, "badcfg"); !strings.Contains(p, "kind") {
		t.Errorf("badcfg: %q", p)
	}

	// Edited plaintext.
	cfg := Config{Kind: KindPrometheus, URL: srv.URL, AuthType: AuthBearer}
	if _, err := s.Put(ctx, "prod", PutInput{Config: cfg, Secret: str(token)}, "a"); err != nil {
		t.Fatal(err)
	}
	good := cov6Record(t, b, entryOf("prod"))
	edited := good
	edited.Config.URL = srv.URL + "/evil"
	raw, _ := json.Marshal(edited)
	put(entryOf("edited"), raw)
	if p := problem(s, "edited"); !strings.Contains(p, "edited") {
		t.Errorf("edited: %q", p)
	}

	// A sealed secret that does not open.
	tampered := good
	tampered.Sealed = append([]byte(nil), good.Sealed...)
	tampered.Sealed[len(tampered.Sealed)-1] ^= 1
	raw, _ = json.Marshal(tampered)
	put(entryOf("tampered"), raw)
	v, _ := s.View(ctx, "tampered")
	if v.Override.Problem == "" || v.Override.Secret != SecretNotSet {
		t.Errorf("tampered: %+v", v.Override)
	}
	if s.Override("tampered") != nil {
		t.Error("tampered gives an endpoint")
	}

	// The same record read by an installation without a key.
	keyless := New(Options{Backend: b})
	v, _ = keyless.View(ctx, "prod")
	if !strings.Contains(v.Override.Problem, "no key") || keyless.Override("prod") != nil {
		t.Errorf("keyless: %+v", v.Override)
	}

	// Authentication with no secret stored.
	nosec := good
	nosec.Sealed = nil
	raw, _ = json.Marshal(nosec)
	put(entryOf("nosec"), raw)
	v, _ = s.View(ctx, "nosec")
	if v.Override.Secret != SecretNotSet || s.Override("nosec") != nil {
		t.Errorf("nosec: %+v", v.Override)
	}
	// Its unsaved copy is tested with no secret: said so.
	res, err := s.Test(ctx, "nosec", TestInput{Config: &cfg})
	if err != nil || res.OK || !strings.Contains(res.Error, "no secret") {
		t.Errorf("%v %+v", err, res)
	}
	// The tampered one cannot give its secret either.
	res, err = s.Test(ctx, "tampered", TestInput{Config: &cfg})
	if err != nil || res.OK || !strings.Contains(res.Error, "no secret") {
		t.Errorf("%v %+v", err, res)
	}
	// A typed secret that is not valid.
	if _, err := s.Test(ctx, "prod", TestInput{Config: &cfg, Secret: "a\x01b"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("%v", err)
	}
	if _, err := s.Test(ctx, "Bad_ID", TestInput{Config: &cfg}); !errors.Is(err, ErrInvalid) {
		t.Errorf("%v", err)
	}
}

func TestCov6InvalidInputs(t *testing.T) {
	ctx := context.Background()
	s, _ := newSources(t)
	if _, err := s.View(ctx, "Bad_ID"); !errors.Is(err, ErrInvalid) {
		t.Errorf("View: %v", err)
	}
	if err := s.Clear(ctx, "Bad_ID"); !errors.Is(err, ErrInvalid) {
		t.Errorf("Clear: %v", err)
	}
	if _, err := s.Put(ctx, "prod", PutInput{Config: Config{Kind: "x"}}, "a"); !errors.Is(err, ErrInvalid) {
		t.Errorf("Put: %v", err)
	}
	// A store that has no data yet.
	f := &cov6Fault{Backend: cov6NilData{store.NewMemoryBackend()}}
	s = New(Options{Backend: f})
	if err := s.Clear(ctx, "prod"); err != nil {
		t.Errorf("nil data: %v", err)
	}
}

// cov6NilData answers a snapshot with no data map.
type cov6NilData struct{ store.Backend }

func (c cov6NilData) Load(ctx context.Context) (store.Snapshot, error) {
	snap, err := c.Backend.Load(ctx)
	snap.Data = nil
	return snap, err
}

func TestCov6StoreErrors(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("store down")
	srv := newPromServer(t)
	cfg := Config{Kind: KindPrometheus, URL: srv.URL}
	bearer := Config{Kind: KindPrometheus, URL: srv.URL, AuthType: AuthBearer}

	f := &cov6Fault{Backend: store.NewMemoryBackend(), loadErr: boom}
	s := New(Options{Backend: f, Key: testKey(t)})
	if _, err := s.View(ctx, "prod"); !errors.Is(err, boom) {
		t.Errorf("View: %v", err)
	}
	if s.Override("prod") != nil {
		t.Error("Override")
	}
	if _, _, ok := s.Effective(""); ok {
		t.Error("Effective")
	}
	if q, _ := s.Query("prod"); q != nil {
		t.Error("Query")
	}
	if _, err := s.Settings(ctx); !errors.Is(err, boom) {
		t.Errorf("Settings: %v", err)
	}
	if p, err := s.Params(ctx); !errors.Is(err, boom) || p != rightsizing.DefaultParams() {
		t.Errorf("Params: %v", err)
	}
	if _, err := s.Put(ctx, "prod", PutInput{Config: cfg}, "a"); !errors.Is(err, boom) {
		t.Errorf("Put: %v", err)
	}
	if err := s.Clear(ctx, "prod"); !errors.Is(err, boom) {
		t.Errorf("Clear: %v", err)
	}
	if err := s.SetEnabled(ctx, true); !errors.Is(err, boom) {
		t.Errorf("SetEnabled: %v", err)
	}
	if _, err := s.PutSettings(ctx, rightsizing.Settings{}); !errors.Is(err, boom) {
		t.Errorf("PutSettings: %v", err)
	}
	if _, err := s.Test(ctx, "prod", TestInput{Config: &bearer}); !errors.Is(err, boom) {
		t.Errorf("Test: %v", err)
	}

	// Saving fails for another reason.
	f = &cov6Fault{Backend: store.NewMemoryBackend(), saveErr: boom}
	s = New(Options{Backend: f, Key: testKey(t)})
	if err := s.Clear(ctx, "prod"); !errors.Is(err, boom) {
		t.Errorf("save: %v", err)
	}

	// Two conflicts, then it goes through.
	f = &cov6Fault{Backend: store.NewMemoryBackend(), conflicts: 2}
	s = New(Options{Backend: f, Key: testKey(t)})
	if _, err := s.Put(ctx, "prod", PutInput{Config: cfg}, "a"); err != nil {
		t.Errorf("retry: %v", err)
	}
	// Conflicts without end give up.
	f = &cov6Fault{Backend: store.NewMemoryBackend(), conflicts: -1}
	s = New(Options{Backend: f})
	if err := s.Clear(ctx, "prod"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("give up: %v", err)
	}
	// The caller gives up while waiting to retry.
	cctx, cancel := context.WithCancel(ctx)
	f = &cov6Fault{Backend: store.NewMemoryBackend(), conflicts: -1, onSave: cancel}
	s = New(Options{Backend: f})
	if err := s.Clear(cctx, "prod"); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

func TestCov6Settings(t *testing.T) {
	ctx := context.Background()
	s, b := newSources(t)
	if st, err := s.Settings(ctx); err != nil || st.Enabled != nil {
		t.Fatalf("%v %+v", err, st)
	}
	if p, err := s.Params(ctx); err != nil || p != rightsizing.DefaultParams() {
		t.Fatalf("%v %+v", err, p)
	}
	// Switch first, defaults after: each keeps the other.
	if err := s.SetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Settings(ctx); st.Enabled == nil || *st.Enabled {
		t.Fatalf("%+v", st)
	}
	in := rightsizing.Settings{HorizonDays: 7}
	if out, err := s.PutSettings(ctx, in); err != nil || out.Enabled == nil || *out.Enabled {
		t.Fatalf("%v %+v", err, out)
	}
	if err := s.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	st, _ := s.Settings(ctx)
	if st.Enabled == nil || !*st.Enabled || st.HorizonDays != 7 {
		t.Fatalf("%+v", st)
	}
	if p, err := s.Params(ctx); err != nil || p == rightsizing.DefaultParams() {
		t.Fatalf("settings ignored: %v %+v", err, p)
	}
	// Settings that are out of bounds are refused.
	if _, err := s.PutSettings(ctx, rightsizing.Settings{HorizonDays: 100000}); !errors.Is(err, ErrInvalid) {
		t.Errorf("%v", err)
	}
	// A stored record that is not valid is ignored.
	for name, raw := range map[string]string{"junk": "{", "range": `{"horizonDays":100000}`} {
		cov6RawPut(t, b, entrySettings, []byte(raw))
		s.forget()
		if st, err := s.Settings(ctx); err != nil || st != (rightsizing.Settings{}) {
			t.Errorf("%s: %v %+v", name, err, st)
		}
	}
	// Without a store there is nothing to switch.
	if err := New(Options{}).SetEnabled(ctx, true); !errors.Is(err, ErrNoStore) {
		t.Errorf("%v", err)
	}
	if st, err := New(Options{}).Settings(ctx); err != nil || st != (rightsizing.Settings{}) {
		t.Errorf("%v %+v", err, st)
	}
}

func TestCov6QueryAndEffective(t *testing.T) {
	ctx := context.Background()
	srv := newPromServer(t)
	s, _ := newSources(t)
	if _, err := s.Put(ctx, "default", PutInput{Config: Config{Kind: KindPrometheus, URL: srv.URL}}, "a"); err != nil {
		t.Fatal(err)
	}
	// An empty cluster is the primary one.
	ep, scope, ok := s.Effective("")
	if !ok || ep == nil || !strings.HasPrefix(scope, "default#o") {
		t.Fatalf("%q %v", scope, ok)
	}
	q, _ := s.Query("")
	if q == nil {
		t.Fatal("no query")
	}
	smp, err := q(ctx, "vector(1)")
	if err != nil || len(smp) != 1 || smp[0].Value != 1 {
		t.Fatalf("%v %+v", err, smp)
	}
	// The server goes away: the error comes back.
	srv.Close()
	if _, err := q(ctx, "vector(1)"); err == nil {
		t.Error("no error from a dead server")
	}
	// A cluster with no source has no query.
	if q, sc := s.Query("other"); q != nil || sc != "" {
		t.Error("query without a source")
	}
}
