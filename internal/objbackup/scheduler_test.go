package objbackup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/objstore"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestCron(t *testing.T) {
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		spec, now, prev, next string
	}{
		{"0 2 * * *", "2026-12-02T05:00:00Z", "2026-12-02T02:00:00Z", "2026-12-03T02:00:00Z"},
		{"0 2 * * *", "2026-12-02T01:59:59Z", "2026-12-01T02:00:00Z", "2026-12-02T02:00:00Z"},
		{"0 2 * * *", "2026-12-02T02:00:30Z", "2026-12-02T02:00:00Z", "2026-12-03T02:00:00Z"},
		{"*/15 * * * *", "2026-12-02T10:44:00Z", "2026-12-02T10:30:00Z", "2026-12-02T10:45:00Z"},
		{"30 1-3/2 * * *", "2026-12-02T02:00:00Z", "2026-12-02T01:30:00Z", "2026-12-02T03:30:00Z"},
		// Day of month or day of week (Monday): 1 December 2026 is a Tuesday.
		{"0 0 1 * 1", "2026-12-02T00:00:00Z", "2026-12-01T00:00:00Z", "2026-12-07T00:00:00Z"},
		{"0 0 * * 7", "2026-12-02T00:00:00Z", "2026-11-29T00:00:00Z", "2026-12-06T00:00:00Z"},
		{"@daily", "2026-12-31T23:59:00Z", "2026-12-31T00:00:00Z", "2027-01-01T00:00:00Z"},
		{"0 12 29 2 *", "2027-03-01T00:00:00Z", "2024-02-29T12:00:00Z", "2028-02-29T12:00:00Z"},
	}
	for _, c := range cases {
		cr, err := ParseCron(c.spec)
		if err != nil {
			t.Fatalf("%s: %v", c.spec, err)
		}
		if got := cr.Prev(at(c.now)); !got.Equal(at(c.prev)) {
			t.Errorf("%s Prev(%s) = %s, want %s", c.spec, c.now, got, c.prev)
		}
		if got := cr.Next(at(c.now)); !got.Equal(at(c.next)) {
			t.Errorf("%s Next(%s) = %s, want %s", c.spec, c.now, got, c.next)
		}
	}
	for _, bad := range []string{"", "0 2 * *", "60 * * * *", "* 24 * * *", "0 0 0 * *", "0 0 * 13 *", "0 0 * * 8", "*/0 * * * *", "5-1 * * * *", "a * * * *", "0 0 31 2 *"} {
		if _, err := ParseCron(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// memBucket is a bucket in memory with failures on demand.
type memBucket struct {
	mu      sync.Mutex
	objects map[string][]byte
	times   map[string]time.Time
	meta    map[string]map[string]string
	putErr  error
	delErr  error
	// block, when set, holds Put until it is closed or the context ends.
	block   chan struct{}
	puts    atomic.Int32
	deletes []string
}

func newBucket() *memBucket {
	return &memBucket{objects: map[string][]byte{}, times: map[string]time.Time{}, meta: map[string]map[string]string{}}
}

func (m *memBucket) Bucket() string { return "bkt" }

func (m *memBucket) Put(ctx context.Context, key string, body []byte, o objstore.PutOptions) error {
	if m.block != nil {
		select {
		case <-m.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.putErr != nil {
		return m.putErr
	}
	if _, ok := m.objects[key]; ok && o.IfNoneMatch {
		return &objstore.Error{Op: "put", Key: key, Status: 412, Code: "PreconditionFailed"}
	}
	m.puts.Add(1)
	m.objects[key] = slices.Clone(body)
	m.times[key] = time.Now()
	m.meta[key] = maps.Clone(o.Meta)
	return nil
}

func (m *memBucket) Get(_ context.Context, key string) (io.ReadCloser, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objects[key]
	if !ok {
		return nil, 0, &objstore.Error{Op: "get", Key: key, Status: 404, Code: "NoSuchKey"}
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
}

func (m *memBucket) Head(_ context.Context, key string) (objstore.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objects[key]
	if !ok {
		return objstore.Object{}, &objstore.Error{Op: "head", Key: key, Status: 404}
	}
	meta := map[string]string{"k9w-version": "test"}
	maps.Copy(meta, m.meta[key])
	return objstore.Object{Key: key, Size: int64(len(b)), Meta: meta}, nil
}

func (m *memBucket) List(_ context.Context, prefix string) ([]objstore.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []objstore.Object
	for k, b := range m.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, objstore.Object{Key: k, Size: int64(len(b)), LastModified: m.times[k]})
		}
	}
	return out, nil
}

func (m *memBucket) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.delErr != nil {
		return m.delErr
	}
	delete(m.objects, key)
	m.deletes = append(m.deletes, key)
	return nil
}

func (m *memBucket) keys(prefix string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// installation is a minimal valid state: keys and one admin.
func installation(t *testing.T) *backup.Env {
	t.Helper()
	env := backup.MemoryEnv(backup.ModeCluster, "k9w")
	ctx := context.Background()
	kb := env.Backends[backup.PartKeys]
	keys, err := store.LoadOrCreateKeys(ctx, kb)
	if err != nil {
		t.Fatal(err)
	}
	us, err := store.NewUserStoreWithKeys(env.Backends[backup.PartUsers], keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := us.FinishIntegrityMigration(ctx, kb); err != nil {
		t.Fatal(err)
	}
	if err := us.Create(ctx, store.User{Username: "admin", PasswordHash: "hash", Groups: []string{"k9w:super-admin"}}); err != nil {
		t.Fatal(err)
	}
	return env
}

// clock is a fake time shared by the replicas of a test.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(s string) {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	c.mu.Lock()
	c.t = v
	c.mu.Unlock()
}
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type recAudit struct {
	mu sync.Mutex
	ev []audit.Event
}

func (r *recAudit) Record(e audit.Event) { r.mu.Lock(); r.ev = append(r.ev, e); r.mu.Unlock() }
func (r *recAudit) events() []audit.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ev)
}

type fixture struct {
	env    *backup.Env
	bucket *memBucket
	state  store.Backend
	clk    *clock
	audit  *recAudit
	id     *backup.X25519Identity
}

func newFixture(t *testing.T) *fixture {
	id, err := backup.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{env: installation(t), bucket: newBucket(), state: store.NewMemoryBackend(), clk: &clock{}, audit: &recAudit{}, id: id}
	f.clk.set("2026-12-02T02:00:20Z")
	return f
}

// inst is the installation ID of the fixture's state.
func (f *fixture) inst(t *testing.T) string {
	t.Helper()
	b, err := backup.Collect(context.Background(), f.env, backup.ExportOptions{})
	if err != nil || b.Manifest.Installation == "" {
		t.Fatalf("installation: %v", err)
	}
	return b.Manifest.Installation
}

// tag tags objects as the fixture's installation does (ExportResult.OriginTag).
func (f *fixture) tag(t *testing.T) func(key, sha string) string {
	t.Helper()
	res, err := backup.Export(context.Background(), f.env, io.Discard, backup.ExportOptions{}, f.id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	return res.OriginTag
}

func (f *fixture) scheduler(t *testing.T, replica string, mut func(*Options)) *Scheduler {
	t.Helper()
	cr, _ := ParseCron(DefaultSchedule)
	o := Options{
		Bucket: f.bucket, Prefix: DefaultPrefix, Cron: cr, Keep: DefaultKeep,
		Recipients: []backup.Recipient{f.id.Recipient()},
		Env:        func() (*backup.Env, error) { return f.env, nil },
		State:      f.state, Audit: f.audit, Now: f.clk.now, Version: "v-test", Replica: replica,
	}
	if mut != nil {
		mut(&o)
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOneReplicaRunsASlot(t *testing.T) {
	f := newFixture(t)
	a, b := f.scheduler(t, "pod-a", nil), f.scheduler(t, "pod-b", nil)
	ctx := context.Background()
	for range 5 {
		var wg sync.WaitGroup
		for _, s := range []*Scheduler{a, b, a, b} {
			wg.Add(1)
			go func() { defer wg.Done(); s.Tick(ctx) }()
		}
		wg.Wait()
	}
	if n := f.bucket.puts.Load(); n != 1 {
		t.Fatalf("%d uploads for one slot", n)
	}
	keys := f.bucket.keys(DefaultPrefix)
	if len(keys) != 1 || keys[0] != "k9w/k9w-backup-20261202-020020.k9wb" {
		t.Fatalf("%v", keys)
	}
	st, _ := Read(ctx, f.state)
	if st.Run != nil || !st.Done.Equal(time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)) || st.Last == nil || !st.Last.OK || st.LastOK == nil {
		t.Fatalf("%+v", st)
	}
	// The file opens with the private key only.
	bnd, err := OpenObject(ctx, f.bucket, keys[0], 0, func(r io.Reader) (*backup.Bundle, error) { return backup.Open(r, f.id) })
	if err != nil || bnd.Manifest.Counts.Users != 1 || bnd.FileSHA256 != st.Last.SHA256 {
		t.Fatalf("open: %v", err)
	}
	p, _ := backup.NewPassphrase("a passphrase of the right length")
	if _, err := OpenObject(ctx, f.bucket, keys[0], 0, func(r io.Reader) (*backup.Bundle, error) { return backup.Open(r, p) }); !errors.Is(err, backup.ErrNoMatch) {
		t.Fatalf("a passphrase opened it: %v", err)
	}
	// The next day: one more, by either replica.
	f.clk.add(24 * time.Hour)
	var wg sync.WaitGroup
	for _, s := range []*Scheduler{a, b, b, a} {
		wg.Add(1)
		go func() { defer wg.Done(); s.Tick(ctx) }()
	}
	wg.Wait()
	if n := f.bucket.puts.Load(); n != 2 {
		t.Fatalf("%d uploads after two slots", n)
	}
	ev := f.audit.events()
	if len(ev) != 2 || ev[0].Action != audit.BackupUpload || ev[0].Outcome != audit.Success || !strings.Contains(ev[0].Detail, "trigger=schedule") {
		t.Fatalf("%+v", ev)
	}
}

// Scheduled backups leave the stored conversations out unless the
// configuration includes them; the status and the manifest say which.
func TestScheduledConversationsChoice(t *testing.T) {
	ctx := context.Background()
	for _, include := range []bool{false, true} {
		f := newFixture(t)
		s := f.scheduler(t, "pod-a", func(o *Options) { o.Conversations = include })
		s.Tick(ctx)
		keys := f.bucket.keys(DefaultPrefix)
		if len(keys) != 1 {
			t.Fatalf("include %v: %v", include, keys)
		}
		bnd, err := OpenObject(ctx, f.bucket, keys[0], 0, func(r io.Reader) (*backup.Bundle, error) { return backup.Open(r, f.id) })
		if err != nil || bnd.Manifest.Conversations != include {
			t.Fatalf("include %v: manifest %+v, %v", include, bnd, err)
		}
		st, err := s.Status(ctx, "", "")
		if err != nil || st.Conversations != include {
			t.Fatalf("include %v: status %+v, %v", include, st, err)
		}
		ev := f.audit.events()
		if len(ev) != 1 || !strings.HasSuffix(ev[0].Detail, " conversations="+backup.ConversationsWord(include)) {
			t.Fatalf("include %v: audit %+v", include, ev)
		}
	}
}

// A replica that saw another's claim keeps off it for the claim's TTL, by its
// own clock, even when the claimer's clock is far off; after the TTL (the
// claimer died), it takes the slot over.
func TestAbandonedClaimIsTakenOver(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	slot := time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)
	_, err := update(ctx, f.state, func(st *State) error {
		st.Run = &Claim{ID: "dead", Slot: slot, Trigger: TriggerSchedule, By: "pod-gone", At: slot.Add(-48 * time.Hour), TTLSeconds: 600}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	b := f.scheduler(t, "pod-b", nil)
	b.Tick(ctx)
	if f.bucket.puts.Load() != 0 {
		t.Fatal("ran under another's claim")
	}
	f.clk.add(9 * time.Minute)
	b.Tick(ctx)
	if f.bucket.puts.Load() != 0 {
		t.Fatal("ran under another's claim before its TTL")
	}
	f.clk.add(2 * time.Minute)
	b.Tick(ctx)
	if f.bucket.puts.Load() != 1 {
		t.Fatal("the abandoned claim was not taken over")
	}
}

func TestMissedSlotCatchUp(t *testing.T) {
	ctx := context.Background()
	// 3 hours late (a restart at 05:00): runs once.
	f := newFixture(t)
	_, _ = update(ctx, f.state, func(st *State) error { st.Done = time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC); return nil })
	f.clk.set("2026-12-02T05:00:00Z")
	s := f.scheduler(t, "pod-a", nil)
	s.Tick(ctx)
	s.Tick(ctx)
	if n := f.bucket.puts.Load(); n != 1 {
		t.Fatalf("%d uploads 3 h late", n)
	}
	// 7 hours late: skipped, the next slot runs.
	f = newFixture(t)
	_, _ = update(ctx, f.state, func(st *State) error { st.Done = time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC); return nil })
	f.clk.set("2026-12-02T09:00:00Z")
	s = f.scheduler(t, "pod-a", nil)
	s.Tick(ctx)
	if n := f.bucket.puts.Load(); n != 0 {
		t.Fatalf("%d uploads 7 h late", n)
	}
	f.clk.set("2026-12-03T02:00:05Z")
	s.Tick(ctx)
	if n := f.bucket.puts.Load(); n != 1 {
		t.Fatalf("%d uploads at the next slot", n)
	}
	// A restart in the middle of nothing: no run before the slot.
	f = newFixture(t)
	f.clk.set("2026-12-02T01:59:00Z")
	_, _ = update(ctx, f.state, func(st *State) error { st.Done = time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC); return nil })
	f.scheduler(t, "pod-a", nil).Tick(ctx)
	if n := f.bucket.puts.Load(); n != 0 {
		t.Fatalf("%d uploads before the slot", n)
	}
}

// fill puts days of scheduled backups of inst, tagged by tag, in the bucket,
// and objects that are not scheduled backups.
func fill(b *memBucket, days int, inst string, tag func(key, sha string) string) {
	for i := range days {
		k := fmt.Sprintf("k9w/k9w-backup-202611%02d-020000.k9wb", i+1)
		sha := fmt.Sprintf("%064x", i)
		b.objects[k] = []byte("old")
		b.meta[k] = map[string]string{"k9w-installation": inst, "k9w-sha256": sha, "k9w-origin": tag(k, sha)}
	}
	b.objects["k9w/safety/k9w-safety-20261101-101010.k9wb"] = []byte("safety")
	b.objects["k9w/notes.txt"] = []byte("someone else's")
	b.objects["k9w/k9w-backup-20261101-020000.k9wb.bak"] = []byte("not ours")
	b.objects["other/k9w-backup-20261101-020000.k9wb"] = []byte("another prefix")
}

func TestDeleteOnlyAfterUploadSucceeded(t *testing.T) {
	f := newFixture(t)
	fill(f.bucket, 20, f.inst(t), f.tag(t))
	before := len(f.bucket.keys(""))
	f.bucket.putErr = &objstore.Error{Op: "put", Status: 404, Code: "NoSuchBucket", Message: "The specified bucket does not exist"}
	var logs bytes.Buffer
	s := f.scheduler(t, "pod-a", func(o *Options) { o.Log = slog.New(slog.NewTextHandler(&logs, nil)) })
	ctx := context.Background()
	s.Tick(ctx)
	if len(f.bucket.deletes) != 0 || len(f.bucket.keys("")) != before {
		t.Fatalf("deleted after a failed upload: %v", f.bucket.deletes)
	}
	st, _ := Read(ctx, f.state)
	if st.Last == nil || st.Last.OK || !strings.Contains(st.Last.Error, "NoSuchBucket") || st.LastOK != nil {
		t.Fatalf("%+v", st.Last)
	}
	if w := s.Warning(); !strings.Contains(w, "failed") || !strings.Contains(w, "NoSuchBucket") {
		t.Fatalf("warning %q", w)
	}
	ev := f.audit.events()
	if len(ev) != 1 || ev[0].Outcome != audit.Failure || ev[0].Detail != "trigger=schedule error=NoSuchBucket" {
		t.Fatalf("%+v", ev)
	}
	st2, _ := s.Status(ctx, "https://s3.example", "files")
	if st2.Warning == "" || st2.Last == nil || st2.Bucket != "bkt" || len(st2.Recipients) != 1 || !strings.HasPrefix(st2.Recipients[0], "age1") {
		t.Fatalf("%+v", st2)
	}

	// The retry, 15 minutes later, succeeds: 14 stay, the others go; the
	// safety backups and objects that are not k9w's stay.
	f.bucket.putErr = nil
	f.clk.add(5 * time.Minute)
	s.Tick(ctx)
	if f.bucket.puts.Load() != 0 {
		t.Fatal("retried before the delay")
	}
	f.clk.add(11 * time.Minute)
	s.Tick(ctx)
	if f.bucket.puts.Load() != 1 {
		t.Fatal("not retried")
	}
	var scheduled []string
	for _, k := range f.bucket.keys("k9w/k9w-backup-") {
		if backupName.MatchString(strings.TrimPrefix(k, "k9w/")) {
			scheduled = append(scheduled, k)
		}
	}
	if len(scheduled) != DefaultKeep || scheduled[len(scheduled)-1] != "k9w/k9w-backup-20261202-021620.k9wb" || scheduled[0] != "k9w/k9w-backup-20261108-020000.k9wb" {
		t.Fatalf("%d kept: %v", len(scheduled), scheduled)
	}
	for _, k := range []string{"k9w/safety/k9w-safety-20261101-101010.k9wb", "k9w/notes.txt", "k9w/k9w-backup-20261101-020000.k9wb.bak", "other/k9w-backup-20261101-020000.k9wb"} {
		if _, ok := f.bucket.objects[k]; !ok {
			t.Errorf("%s was removed", k)
		}
	}
	if s.Warning() != "" {
		t.Fatalf("warning after a success: %q", s.Warning())
	}
	ev = f.audit.events()
	if last := ev[len(ev)-1]; last.Outcome != audit.Success || !strings.Contains(last.Detail, "deleted=7") {
		t.Fatalf("%+v", last)
	}
}

func TestRetriesThenGivesUp(t *testing.T) {
	f := newFixture(t)
	f.bucket.putErr = errors.New("object storage: put: dial tcp: connection refused")
	s := f.scheduler(t, "pod-a", nil)
	ctx := context.Background()
	for range MaxAttempts {
		s.Tick(ctx)
		f.clk.add(RetryDelay + time.Second)
	}
	st, _ := Read(ctx, f.state)
	if !st.Done.Equal(time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)) || st.Attempts != 0 {
		t.Fatalf("%+v", st)
	}
	f.bucket.putErr = nil
	s.Tick(ctx)
	if f.bucket.puts.Load() != 0 {
		t.Fatal("ran a slot that was given up")
	}
	if len(f.audit.events()) != MaxAttempts {
		t.Fatalf("%d events", len(f.audit.events()))
	}
}

// The backup just uploaded is never the one retention removes, even when the
// replica's clock is behind and names it older than the others.
func TestRetentionKeepsTheNewUpload(t *testing.T) {
	f := newFixture(t)
	fill(f.bucket, 20, f.inst(t), f.tag(t))
	f.clk.set("2026-10-01T02:00:10Z")
	s := f.scheduler(t, "pod-slow", func(o *Options) { o.Keep = 3 })
	s.Tick(context.Background())
	keys := f.bucket.keys("k9w/k9w-backup-2026")
	if !slices.Contains(keys, "k9w/k9w-backup-20261001-020010.k9wb") {
		t.Fatalf("the new backup was removed: %v", keys)
	}
	if n := len(keys) - 1; n != 3 { // and the .bak, which is not ours
		t.Fatalf("%d kept: %v", n, keys)
	}
}

func TestRunNowAndPause(t *testing.T) {
	f := newFixture(t)
	f.clk.set("2026-12-02T12:00:00Z")
	paused := atomic.Bool{}
	s := f.scheduler(t, "pod-a", func(o *Options) { o.Paused = paused.Load })
	ctx := context.Background()
	// Nothing due at noon; a restore pauses the schedule.
	_, _ = update(ctx, f.state, func(st *State) error { st.Done = time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC); return nil })
	paused.Store(true)
	if _, err := s.RunNow(ctx, "alice"); !errors.Is(err, ErrBusy) {
		t.Fatalf("paused: %v", err)
	}
	paused.Store(false)
	other := f.scheduler(t, "pod-b", nil)
	_, _ = update(ctx, f.state, func(st *State) error {
		st.Run = &Claim{ID: "x", Trigger: TriggerManual, By: "pod-b", TTLSeconds: 600}
		return nil
	})
	if _, err := s.RunNow(ctx, "alice"); !errors.Is(err, ErrBusy) {
		t.Fatalf("busy: %v", err)
	}
	_, _ = update(ctx, f.state, func(st *State) error { st.Run = nil; return nil })
	c, err := s.RunNow(ctx, "alice")
	if err != nil || c.Trigger != TriggerManual {
		t.Fatal(err)
	}
	// Stop cancels a manual run too: wait for this one to end first.
	for i := 0; i < 500 && func() bool { st, _ := Read(ctx, f.state); return st.Last == nil }(); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	s.Stop()
	if f.bucket.puts.Load() != 1 {
		t.Fatal("no upload")
	}
	ev := f.audit.events()
	if len(ev) != 1 || ev[0].User != "alice" || !strings.Contains(ev[0].Detail, "trigger=manual") {
		t.Fatalf("%+v", ev)
	}
	// A manual run does not mark a slot done.
	st, _ := Read(ctx, f.state)
	if !st.Done.Equal(time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)) || st.LastOK == nil || st.LastOK.Trigger != TriggerManual {
		t.Fatalf("%+v", st)
	}
	_ = other
	entries, err := s.List(ctx)
	if err != nil || len(entries) != 1 || entries[0].Kind != "scheduled" || entries[0].Version != "v-test" {
		t.Fatalf("%v %+v", err, entries)
	}
}

func TestNewChecks(t *testing.T) {
	f := newFixture(t)
	cr, _ := ParseCron(DefaultSchedule)
	p, _ := backup.NewPassphrase("a passphrase of the right length")
	base := Options{Bucket: f.bucket, Cron: cr, Keep: 14, Env: func() (*backup.Env, error) { return f.env, nil }, State: f.state, Recipients: []backup.Recipient{f.id.Recipient()}}
	for name, mut := range map[string]func(*Options){
		"no recipient": func(o *Options) { o.Recipients = nil },
		"passphrase":   func(o *Options) { o.Recipients = []backup.Recipient{p} },
		"keep 0":       func(o *Options) { o.Keep = 0 },
		"prefix":       func(o *Options) { o.Prefix = "k9w" },
		"bad prefix":   func(o *Options) { o.Prefix = "../" },
	} {
		o := base
		mut(&o)
		if _, err := New(o); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// Credentials of the storage never reach the log, the audit log or the
// status, also when the storage refuses them.
func TestCredentialsNeverLogged(t *testing.T) {
	const secret = "wJalrXUtnFEMI-secret-never-logged"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		fmt.Fprint(w, `<Error><Code>SignatureDoesNotMatch</Code><Message>The request signature we calculated does not match the signature you provided. Check your key and signing method.</Message></Error>`)
	}))
	defer srv.Close()
	c, err := objstore.New(objstore.Config{Endpoint: srv.URL, Bucket: "bkt", PathStyle: true, AllowHTTP: true,
		Creds: credsFunc(func() objstore.Credentials {
			return objstore.Credentials{AccessKeyID: "AKIDNEVERLOGGED", SecretAccessKey: secret, SessionToken: "session-token-never-logged"}
		})})
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	var logs bytes.Buffer
	var auditOut bytes.Buffer
	al := audit.New(&auditOut)
	s := f.scheduler(t, "pod-a", func(o *Options) {
		o.Bucket = c
		o.Audit = al
		o.Log = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	s.Tick(context.Background())
	st, _ := s.Status(context.Background(), c.Endpoint(), c.CredentialsKind())
	all := logs.String() + auditOut.String() + fmt.Sprintf("%+v %+v", st, st.Last)
	if !strings.Contains(all, "SignatureDoesNotMatch") {
		t.Fatalf("the failure is not reported: %s", all)
	}
	for _, s := range []string{secret, "AKIDNEVERLOGGED", "session-token-never-logged"} {
		if strings.Contains(all, s) {
			t.Fatalf("%q was logged: %s", s, all)
		}
	}
}

type credsFunc func() objstore.Credentials

func (f credsFunc) Retrieve(context.Context) (objstore.Credentials, error) { return f(), nil }
func (credsFunc) Kind() string                                             { return "test" }

func TestSafetyWriter(t *testing.T) {
	b := newBucket()
	now := func() time.Time { return time.Date(2026, 12, 2, 10, 10, 10, 0, time.UTC) }
	open := SafetyWriter(context.Background(), b, "bkt", "k9w/", now)
	w, name, err := open()
	if err != nil || name != "s3://bkt/k9w/safety/k9w-safety-20261202-101010.k9wb" {
		t.Fatal(name, err)
	}
	_, _ = w.Write([]byte("safety"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if string(b.objects["k9w/safety/k9w-safety-20261202-101010.k9wb"]) != "safety" {
		t.Fatal("not uploaded")
	}
	// Never over an existing one.
	w, _, _ = open()
	if err := w.Close(); !objstore.IsExists(err) {
		t.Fatalf("%v", err)
	}
	readAll := func(r io.Reader) (*backup.Bundle, error) { _, err := io.ReadAll(r); return nil, err }
	if _, err := OpenObject(context.Background(), b, "k9w/safety/k9w-safety-20261202-101010.k9wb", 3, readAll); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the announced size: %v", err)
	}
	// A storage that does not announce the size: the reader stops at the bound.
	if _, err := OpenObject(context.Background(), unsized{b}, "k9w/safety/k9w-safety-20261202-101010.k9wb", 3, readAll); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the bound: %v", err)
	}
	if _, err := OpenObject(context.Background(), unsized{b}, "k9w/safety/k9w-safety-20261202-101010.k9wb", 6, readAll); err != nil {
		t.Fatalf("at the bound: %v", err)
	}
}

// Two installations sharing a bucket and prefix: each removes only its own
// old backups; objects without the installation metadata are never removed.
func TestPruneOnlyThisInstallation(t *testing.T) {
	f := newFixture(t)
	fill(f.bucket, 10, f.inst(t), f.tag(t))
	other := newFixture(t)
	for i := range 10 {
		k := fmt.Sprintf("k9w/k9w-backup-202610%02d-020000.k9wb", i+1)
		sha := fmt.Sprintf("%064x", i)
		f.bucket.objects[k] = []byte("theirs")
		f.bucket.meta[k] = map[string]string{"k9w-installation": "ANOTHERINSTALLATION", "k9w-sha256": sha, "k9w-origin": other.tag(t)(k, sha)}
	}
	f.bucket.objects["k9w/k9w-backup-20260901-020000.k9wb"] = []byte("no metadata")
	s := f.scheduler(t, "pod-a", func(o *Options) { o.Keep = 3 })
	s.Tick(context.Background())
	var ours, theirs int
	for _, k := range f.bucket.keys("k9w/k9w-backup-") {
		switch f.bucket.meta[k]["k9w-installation"] {
		case "ANOTHERINSTALLATION":
			theirs++
		case "":
			if k != "k9w/k9w-backup-20260901-020000.k9wb" && !strings.HasSuffix(k, ".bak") {
				t.Errorf("%s has no metadata", k)
			}
		default:
			ours++
		}
	}
	if ours != 3 || theirs != 10 {
		t.Fatalf("ours %d theirs %d: %v", ours, theirs, f.bucket.keys("k9w/"))
	}
	if _, ok := f.bucket.objects["k9w/k9w-backup-20260901-020000.k9wb"]; !ok {
		t.Fatal("an object without metadata was removed")
	}
}

// Objects planted under the prefix with this installation's metadata (its
// ID is public; a tag copied from a real backup is bound to that backup's key
// and hash) are neither counted nor removed: they cannot make k9w delete its
// own backups (run-3 hardening).
func TestPruneNeverTrustsPlantedMetadata(t *testing.T) {
	f := newFixture(t)
	inst := f.inst(t)
	fill(f.bucket, 10, inst, f.tag(t))
	real := f.bucket.meta["k9w/k9w-backup-20261110-020000.k9wb"]
	var planted []string
	for i := range 6 {
		k := fmt.Sprintf("k9w/k9w-backup-2027010%d-020000.k9wb", i+1)
		planted = append(planted, k)
		f.bucket.objects[k] = []byte("planted")
		switch i % 3 {
		case 0: // the ID only, as before the tag existed
			f.bucket.meta[k] = map[string]string{"k9w-installation": inst, "k9w-sha256": real["k9w-sha256"]}
		case 1: // the metadata of a real backup, copied whole
			f.bucket.meta[k] = maps.Clone(real)
		default: // a tag of its own making
			f.bucket.meta[k] = map[string]string{"k9w-installation": inst, "k9w-sha256": real["k9w-sha256"], "k9w-origin": strings.Repeat("ab", 32)}
		}
	}
	s := f.scheduler(t, "pod-a", func(o *Options) { o.Keep = 3 })
	s.Tick(context.Background())
	for _, k := range planted {
		if _, ok := f.bucket.objects[k]; !ok {
			t.Errorf("planted %s was removed", k)
		}
	}
	// The new backup and the two newest real ones stay: the planted ones,
	// named later, do not take their places.
	for _, k := range []string{"k9w/k9w-backup-20261202-020020.k9wb", "k9w/k9w-backup-20261110-020000.k9wb", "k9w/k9w-backup-20261109-020000.k9wb"} {
		if _, ok := f.bucket.objects[k]; !ok {
			t.Errorf("%s was removed: %v", k, f.bucket.keys("k9w/"))
		}
	}
	if len(f.bucket.deletes) != 8 {
		t.Fatalf("deleted %v", f.bucket.deletes)
	}
	// The new backup carries the tag of its own key and hash.
	m := f.bucket.meta["k9w/k9w-backup-20261202-020020.k9wb"]
	if m["k9w-origin"] == "" || m["k9w-origin"] != f.tag(t)("k9w/k9w-backup-20261202-020020.k9wb", m["k9w-sha256"]) {
		t.Fatalf("metadata %v", m)
	}
}

// Stop cancels a manual run whose upload hangs.
func TestStopCancelsAManualRun(t *testing.T) {
	f := newFixture(t)
	f.bucket.block = make(chan struct{})
	s := f.scheduler(t, "pod-a", nil)
	if _, err := s.RunNow(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { s.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop waits for a hanging manual run")
	}
	st, _ := Read(context.Background(), f.state)
	if st.Last == nil || st.Last.OK || st.Run != nil {
		t.Fatalf("%+v", st)
	}
	if _, err := s.RunNow(context.Background(), "alice"); !errors.Is(err, ErrBusy) {
		t.Fatalf("a run after Stop: %v", err)
	}
}

// The export refuses a state that holds a restore lock, and the shared slot
// is taken around the export and the upload.
func TestRestoreLockAndSlot(t *testing.T) {
	f := newFixture(t)
	kb := f.env.Backends[backup.PartKeys]
	snap, _ := kb.Load(context.Background())
	data := maps.Clone(snap.Data)
	data[store.KeyRestoreLock] = []byte(`{"id":"x"}`)
	if err := kb.Save(context.Background(), snap, data); err != nil {
		t.Fatal(err)
	}
	s := f.scheduler(t, "pod-a", nil)
	s.Tick(context.Background())
	st, _ := Read(context.Background(), f.state)
	if f.bucket.puts.Load() != 0 || st.Last == nil || !strings.Contains(st.Last.Error, "restore") {
		t.Fatalf("locked: %+v", st.Last)
	}
	snap, _ = kb.Load(context.Background())
	data = maps.Clone(snap.Data)
	delete(data, store.KeyRestoreLock)
	_ = kb.Save(context.Background(), snap, data)

	g := newFixture(t)
	var held atomic.Bool
	var inside atomic.Bool
	s = g.scheduler(t, "pod-a", func(o *Options) {
		o.Slot = func(ctx context.Context) (func(), error) {
			if !held.CompareAndSwap(false, true) {
				return nil, errors.New("taken")
			}
			inside.Store(true)
			return func() { held.Store(false) }, nil
		}
	})
	s.Tick(context.Background())
	if !inside.Load() || held.Load() || g.bucket.puts.Load() != 1 {
		t.Fatalf("slot: inside %v held %v puts %d", inside.Load(), held.Load(), g.bucket.puts.Load())
	}
	// Taken: the run fails clearly, nothing is uploaded.
	held.Store(true)
	if _, err := s.RunNow(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	s.Stop()
	st, _ = Read(context.Background(), g.state)
	if g.bucket.puts.Load() != 1 || st.Last.OK || !strings.Contains(st.Last.Error, "another backup or restore") {
		t.Fatalf("slot taken: %+v", st.Last)
	}
}

// A manual run in the same second as a scheduled one takes the next second.
func TestSameSecondName(t *testing.T) {
	f := newFixture(t)
	s := f.scheduler(t, "pod-a", nil)
	s.Tick(context.Background())
	if _, err := s.RunNow(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 500 && f.bucket.puts.Load() < 2; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	s.Stop()
	if keys := f.bucket.keys("k9w/k9w-backup-"); len(keys) != 2 || keys[0] != "k9w/k9w-backup-20261202-020020.k9wb" || keys[1] != "k9w/k9w-backup-20261202-020021.k9wb" {
		t.Fatalf("%v", keys)
	}
}

// unsized hides the object size, like a chunked response.
type unsized struct{ *memBucket }

func (u unsized) Get(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	rc, _, err := u.memBucket.Get(ctx, key)
	return rc, -1, err
}

// A claim of the shared entry holds off the other replicas for at most twice
// the claim time of this build, whatever TTL the entry says (whoever writes
// the Secret could make it years, or one that overflows a Duration).
func TestClaimTTLIsClamped(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)
	for _, ttl := range []int64{int64(ClaimTTL / time.Second), 10 * 365 * 24 * 3600, 1 << 60, 1<<63 - 1} {
		var c claimClock
		cl := &Claim{ID: "x", TTLSeconds: ttl}
		if !c.active(cl, t0) || !c.active(cl, t0.Add(ClaimTTL-time.Second)) {
			t.Errorf("ttl %d: not held within the claim time", ttl)
		}
		if ttl > int64(2*ClaimTTL/time.Second) && c.active(cl, t0.Add(2*ClaimTTL+time.Second)) {
			t.Errorf("ttl %d: still held after twice the claim time", ttl)
		}
	}
	// No TTL, or a negative one: no claim.
	var c claimClock
	for _, ttl := range []int64{0, -5} {
		if c.active(&Claim{ID: "y", TTLSeconds: ttl}, t0) {
			t.Errorf("ttl %d holds", ttl)
		}
	}
}

// A run that uploads but cannot remove the old backups is warned about too:
// retention would otherwise stop silently (r2incl-2).
func TestFailedPruneWarns(t *testing.T) {
	f := newFixture(t)
	fill(f.bucket, 20, f.inst(t), f.tag(t))
	f.bucket.delErr = &objstore.Error{Op: "delete", Status: 403, Code: "AccessDenied", Message: "denied"}
	s := f.scheduler(t, "pod-a", nil)
	s.Tick(context.Background())
	if w := s.Warning(); !strings.Contains(w, "could not be removed") || !strings.Contains(w, "AccessDenied") {
		t.Fatalf("warning %q", w)
	}
	st, _ := s.Status(context.Background(), "https://s3.example", "files")
	if st.Warning == "" || st.Last == nil || !st.Last.OK {
		t.Fatalf("%+v", st)
	}
}

type failingBackend struct {
	loadErr   error
	saveErr   error
	nilData   bool
	conflicts int
	loads     int
	saved     map[string][]byte
}

func (b *failingBackend) Load(context.Context) (store.Snapshot, error) {
	b.loads++
	if b.loadErr != nil {
		return store.Snapshot{}, b.loadErr
	}
	if b.nilData {
		return store.Snapshot{Data: nil}, nil
	}
	return store.Snapshot{Data: maps.Clone(b.saved)}, nil
}

func (b *failingBackend) Save(_ context.Context, _ store.Snapshot, data map[string][]byte) error {
	if b.conflicts > 0 {
		b.conflicts--
		return store.ErrConflict
	}
	if b.saveErr != nil {
		return b.saveErr
	}
	b.saved = maps.Clone(data)
	return nil
}

type errBucket struct {
	*memBucket
	listErr error
	headErr map[string]error
	getRC   io.ReadCloser
}

func (e *errBucket) List(ctx context.Context, prefix string) ([]objstore.Object, error) {
	if e.listErr != nil {
		return nil, e.listErr
	}
	return e.memBucket.List(ctx, prefix)
}

func (e *errBucket) Head(ctx context.Context, key string) (objstore.Object, error) {
	if err := e.headErr[key]; err != nil {
		return objstore.Object{}, err
	}
	return e.memBucket.Head(ctx, key)
}

func (e *errBucket) Get(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	if e.getRC != nil {
		return e.getRC, -1, nil
	}
	return e.memBucket.Get(ctx, key)
}

type namelessBucket struct{ Bucket }

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
func (e errReader) Close() error             { return nil }

func TestCronAndStateEdgeCases(t *testing.T) {
	for _, spec := range []string{"@hourly", "@weekly", "5/15 * * * *"} {
		cr, err := ParseCron(spec)
		if err != nil {
			t.Fatalf("ParseCron(%q): %v", spec, err)
		}
		if cr.String() != spec {
			t.Errorf("String = %q, want %q", cr.String(), spec)
		}
	}
	// A zero Cron never matches any day.
	if got := (&Cron{}).Next(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)); !got.IsZero() {
		t.Fatalf("zero Cron Next = %v", got)
	}

	// decodeState with corrupt JSON returns zero State.
	if st := decodeState(map[string][]byte{DataKey: []byte("{bad")}); st.Run != nil || st.Last != nil {
		t.Fatalf("corrupt state: %+v", st)
	}

	// Read and update error/conflict paths.
	fb := &failingBackend{loadErr: errors.New("load boom")}
	if _, err := Read(context.Background(), fb); err == nil {
		t.Fatal("expected Read error")
	}
	if _, err := update(context.Background(), fb, func(*State) error { return nil }); err == nil {
		t.Fatal("expected update load error")
	}

	// update with nil snap.Data and 1 conflict retry succeeds.
	fb2 := &failingBackend{nilData: true, conflicts: 1}
	if _, err := update(context.Background(), fb2, func(s *State) error { s.Attempts = 2; return nil }); err != nil {
		t.Fatalf("update retry: %v", err)
	}
	// update exhausting CASAttempts returns store.ErrConflict.
	fb3 := &failingBackend{conflicts: store.CASAttempts + 1}
	if _, err := update(context.Background(), fb3, func(*State) error { return nil }); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	// update with cancelled context on backoff returns ctx.Err().
	ctx, cancel := context.WithCancel(context.Background())
	fb4 := &failingBackend{conflicts: 1}
	cancel()
	if _, err := update(ctx, fb4, func(*State) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestSchedulerEdgeCases(t *testing.T) {
	f := newFixture(t)

	// New validation: missing required fields, and nil Audit/Now defaults.
	if _, err := New(Options{}); err == nil {
		t.Fatal("expected New error for missing fields")
	}
	cr, _ := ParseCron(DefaultSchedule)
	sDef, err := New(Options{
		Bucket:     f.bucket,
		Cron:       cr,
		Keep:       1,
		Recipients: []backup.Recipient{f.id.Recipient()},
		Env:        func() (*backup.Env, error) { return f.env, nil },
		State:      f.state,
	})
	if err != nil {
		t.Fatalf("New defaults: %v", err)
	}
	if sDef.Warning() != "" {
		t.Fatalf("uncached Warning = %q", sDef.Warning())
	}

	// Start/Stop loop exercises ticker and context cancellation.
	sLoop := f.scheduler(t, "pod-loop", func(o *Options) {
		o.Tick = 5 * time.Millisecond
		o.Paused = func() bool { return true }
	})
	sLoop.Start()
	time.Sleep(15 * time.Millisecond)
	sLoop.Stop()

	// Tick early exits: cancelled ctx, paused, zero Cron.Prev, failing state, already running.
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	sDef.Tick(cctx)

	sZero := f.scheduler(t, "pod-z", nil)
	sZero.o.Cron = &Cron{}
	sZero.Tick(context.Background())

	sFailState := f.scheduler(t, "pod-f", func(o *Options) {
		o.State = &failingBackend{loadErr: errors.New("state down")}
	})
	sFailState.Tick(context.Background())
	if _, err := sFailState.Status(context.Background(), "ep", "creds"); err == nil {
		t.Fatal("expected Status error")
	}
	sFailState.finish(context.Background(), &Claim{ID: "c1"}, Result{})

	// begin() returning false in Tick and RunNow.
	sBusy := f.scheduler(t, "pod-b", nil)
	sBusy.running = true
	sBusy.Tick(context.Background())
	if _, err := sBusy.RunNow(context.Background(), "alice"); !errors.Is(err, ErrBusy) {
		t.Fatalf("RunNow while running: %v", err)
	}
	sBusy.running = false

	now := f.clk.now()
	// upload: paused, Env error, and all nameTries existing.
	sUp := f.scheduler(t, "pod-u", func(o *Options) {
		o.Paused = func() bool { return true }
	})
	if _, err := sUp.upload(context.Background(), &Result{Started: now}); err == nil || !strings.Contains(err.Error(), "restore is in progress") {
		t.Fatalf("paused upload: %v", err)
	}
	sUp.o.Paused = func() bool { return false }
	sUp.o.Env = func() (*backup.Env, error) { return nil, errors.New("env boom") }
	if _, err := sUp.upload(context.Background(), &Result{Started: now}); err == nil || !strings.Contains(err.Error(), "opening the installation") {
		t.Fatalf("env err upload: %v", err)
	}
	sUp.o.Env = func() (*backup.Env, error) { return f.env, nil }
	for i := range nameTries {
		k := sUp.o.Prefix + backup.FileName(now.Add(time.Duration(i)*time.Second))
		f.bucket.objects[k] = []byte("taken")
	}
	if _, err := sUp.upload(context.Background(), &Result{Started: now}); !objstore.IsExists(err) {
		t.Fatalf("all nameTries taken: %v", err)
	}

	// prune: nil tag, List error, Head 404 (ignored) + Head 500 (reported).
	if n, err := sUp.prune(context.Background(), "k", nil); n != 0 || err != nil {
		t.Fatalf("nil tag prune: %d %v", n, err)
	}
	eb := &errBucket{memBucket: newBucket(), listErr: errors.New("list down"), headErr: map[string]error{}}
	sPrune := f.scheduler(t, "pod-p", func(o *Options) { o.Bucket = eb })
	if _, err := sPrune.prune(context.Background(), "k", func(k, s string) string { return "t" }); err == nil {
		t.Fatal("expected prune list error")
	}
	eb.listErr = nil
	k404 := sPrune.o.Prefix + "k9w-backup-20261201-010000.k9wb"
	k500 := sPrune.o.Prefix + "k9w-backup-20261201-020000.k9wb"
	eb.objects[k404] = []byte("x")
	eb.objects[k500] = []byte("x")
	eb.headErr[k404] = &objstore.Error{Op: "head", Status: 404, Code: "NoSuchKey"}
	eb.headErr[k500] = &objstore.Error{Op: "head", Status: 500}
	if _, err := sPrune.prune(context.Background(), "keep", func(k, s string) string { return "t" }); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("expected 500 head error, got %v", err)
	}

	// Status with active claim, nameless bucket, and overdue LastOK warning.
	sWarn := f.scheduler(t, "pod-w", func(o *Options) { o.Bucket = namelessBucket{f.bucket} })
	_, _ = update(context.Background(), f.state, func(st *State) error {
		st.Run = &Claim{ID: "active-1", Trigger: TriggerManual, At: now, TTLSeconds: 600}
		st.Last = &Result{OK: true, Finished: now.Add(-72 * time.Hour)}
		st.LastOK = &Result{OK: true, Finished: now.Add(-72 * time.Hour)}
		return nil
	})
	st, err := sWarn.Status(context.Background(), "ep", "creds")
	if err != nil || st.Bucket != "" || st.Running == nil || !strings.Contains(st.Warning, "no backup to object storage since") {
		t.Fatalf("Status overdue/active: %+v err=%v", st, err)
	}

	// ListBucket: List error, safety + scheduled + other kinds, sorting (LastModified + tie-break Key), and >maxHeads skip.
	eb2 := &errBucket{memBucket: newBucket(), listErr: errors.New("list fail")}
	if _, err := ListBucket(context.Background(), eb2, "k9w/"); err == nil {
		t.Fatal("expected ListBucket error")
	}
	eb2.listErr = nil
	t1 := now
	t2 := now.Add(-time.Hour)
	eb2.objects["k9w/safety/k9w-safety-20261202-010000.k9wb"] = []byte("s")
	eb2.times["k9w/safety/k9w-safety-20261202-010000.k9wb"] = t1
	eb2.objects["k9w/notes.txt"] = []byte("o")
	eb2.times["k9w/notes.txt"] = t2
	for i := 0; i < maxHeads+2; i++ {
		k := fmt.Sprintf("k9w/k9w-backup-20261201-%06d.k9wb", i)
		eb2.objects[k] = []byte("b")
		eb2.times[k] = t2 // same LastModified exercises key tie-breaker
	}
	entries, err := ListBucket(context.Background(), eb2, "k9w/")
	if err != nil || len(entries) != maxHeads+4 || entries[0].Kind != "safety" {
		t.Fatalf("ListBucket: err=%v len=%d first=%+v", err, len(entries), entries[0])
	}

	// OpenObject: Get error, and stream read error -> StorageError (.Error and .Unwrap).
	if _, err := OpenObject(context.Background(), eb2, "missing", 0, func(io.Reader) (*backup.Bundle, error) { return nil, nil }); err == nil {
		t.Fatal("expected Get error")
	}
	streamErr := errors.New("conn reset")
	eb2.getRC = errReader{err: streamErr}
	_, err = OpenObject(context.Background(), eb2, "k", 1024, func(r io.Reader) (*backup.Bundle, error) {
		_, rerr := io.ReadAll(r)
		return nil, rerr
	})
	var se *StorageError
	if !errors.As(err, &se) || se.Error() != "conn reset" || !errors.Is(se, streamErr) {
		t.Fatalf("expected StorageError wrapping streamErr, got %v", err)
	}

	// metaValue non-printable replacement and errorCode branches.
	if got := metaValue("a\nb\x7fc"); got != "a_b_c" {
		t.Fatalf("metaValue = %q", got)
	}
	if got := errorCode(&objstore.Error{Status: 503}); got != "http-503" {
		t.Fatalf("errorCode http-503 = %q", got)
	}
	if got := errorCode(backup.ErrBusy); got != "state-busy" {
		t.Fatalf("errorCode ErrBusy = %q", got)
	}
	if got := errorCode(errors.New("bad web identity token")); got != "credentials" {
		t.Fatalf("errorCode credentials = %q", got)
	}
}
