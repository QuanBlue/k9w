package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/server"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/volstats"
	"github.com/QuanBlue/k9w/internal/ws"
	"k8s.io/client-go/rest"
)

type stubVolStats struct{}

func (stubVolStats) Acquire() func()                                        { return func() {} }
func (stubVolStats) Snapshot() (map[string]volstats.Usage, <-chan struct{}) { return nil, nil }

type recAuditor struct {
	events []audit.Event
}

func (r *recAuditor) Record(e audit.Event) { r.events = append(r.events, e) }

func TestVolumeStatsSetup(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	cfg := &config.Config{Mode: config.ModeDev}
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: "https://127.0.0.1:6443"})

	// Custom dep overrides config.
	stub := stubVolStats{}
	got, err := newVolumeStats(cfg, Deps{VolumeStats: stub}, f, log)
	if err != nil || got == nil {
		t.Fatalf("custom dep = %v %v", got, err)
	}

	// Disabled returns nil.
	cfg.VolumeStats.Enabled = false
	if got, err := newVolumeStats(cfg, Deps{}, f, log); err != nil || got != nil {
		t.Fatalf("disabled = %v %v", got, err)
	}

	// Enabled with kubeconfig creds and verified TLS.
	cfg.VolumeStats.Enabled = true
	cfg.VolumeStats.Port = 10250
	cfg.VolumeStats.Interval = time.Second
	if got, err := newVolumeStats(cfg, Deps{}, f, log); err != nil || got == nil {
		t.Fatalf("enabled default = %v %v", got, err)
	}

	// Enabled with TokenFile and InsecureSkipTLSVerify.
	tokFile := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(tokFile, []byte("tok"), 0o600)
	cfg.VolumeStats.TokenFile = tokFile
	cfg.VolumeStats.InsecureSkipTLSVerify = true
	if got, err := newVolumeStats(cfg, Deps{}, f, log); err != nil || got == nil {
		t.Fatalf("enabled token+insecure = %v %v", got, err)
	}

	// Enabled with ServiceAccount.
	t.Setenv("POD_NAMESPACE", "k9w")
	cfg.VolumeStats.TokenFile = ""
	cfg.VolumeStats.ServiceAccount = "k9w-volstats"
	if got, err := newVolumeStats(cfg, Deps{}, f, log); err != nil || got == nil {
		t.Fatalf("enabled sa = %v %v", got, err)
	}

	// Invalid CAFile -> volstats.New error.
	cfg.VolumeStats.ServiceAccount = ""
	cfg.VolumeStats.InsecureSkipTLSVerify = false
	cfg.VolumeStats.CAFile = filepath.Join(t.TempDir(), "missing-ca.crt")
	if _, err := newVolumeStats(cfg, Deps{}, f, log); err == nil {
		t.Fatal("expected error for missing CAFile")
	}

	// OwnClientset error with invalid CA in Factory RESTConfig.
	badF := kube.NewDevFactoryForConfig(&rest.Config{
		Host:            "https://127.0.0.1:6443",
		TLSClientConfig: rest.TLSClientConfig{CAData: []byte("not-a-cert")},
	})
	cfg.VolumeStats.CAFile = ""
	cfg.VolumeStats.ServiceAccount = "k9w-volstats"
	if _, err := newVolumeStats(cfg, Deps{}, badF, log); err == nil {
		t.Fatal("expected OwnClientset error")
	}
}

func TestObjBackupCredsCoverage(t *testing.T) {
	if validSecretKey("short") {
		t.Fatal("short secret should be invalid")
	}
	if validSecretKey("has space in secret") {
		t.Fatal("space in secret should be invalid")
	}
	c := webCreds{AccessKeyID: "AKIA12345", Secret: "supersecretvalue"}
	if c.String() != "webCreds{redacted}" || c.GoString() != "webCreds{redacted}" {
		t.Fatalf("redaction = %q / %q", c.String(), c.GoString())
	}
	if newCredsStore("", make([]byte, store.KeySize)) != nil {
		t.Fatal("expected nil for empty usersFile")
	}
	if newCredsStore("/tmp/u.json", []byte("short")) != nil {
		t.Fatal("expected nil for short key")
	}

	dir := t.TempDir()
	key := make([]byte, store.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	cs := newCredsStore(filepath.Join(dir, "users.json"), key)

	// Missing file -> nil, nil
	if got, err := cs.load(); err != nil || got != nil {
		t.Fatalf("missing load = %v %v", got, err)
	}
	// Restore nil removes file cleanly.
	if err := cs.restore(nil); err != nil {
		t.Fatalf("restore nil: %v", err)
	}

	// Save, raw, remove, restore bytes, load.
	if err := cs.save(webCreds{AccessKeyID: "AKIA12345", Secret: "supersecret123", Updated: time.Now(), By: "admin"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := cs.raw()
	if err != nil || len(raw) == 0 {
		t.Fatalf("raw = %d %v", len(raw), err)
	}
	if err := cs.remove(); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := cs.restore(raw); err != nil {
		t.Fatalf("restore raw: %v", err)
	}
	loaded, err := cs.load()
	if err != nil || loaded == nil || loaded.Secret != "supersecret123" {
		t.Fatalf("loaded = %+v %v", loaded, err)
	}

	// Corrupt JSON, bad base64, wrong key -> errCredsUnreadable.
	_ = os.WriteFile(cs.path, []byte("not-json"), 0o600)
	if _, err := cs.load(); !errors.Is(err, errCredsUnreadable) {
		t.Fatalf("bad json err = %v", err)
	}
	_ = os.WriteFile(cs.path, []byte(`{"version":1,"accessKeyId":"AKIA12345","secretAccessKey":"!!!not-b64!!!"}`), 0o600)
	if _, err := cs.load(); !errors.Is(err, errCredsUnreadable) {
		t.Fatalf("bad b64 err = %v", err)
	}
	_ = os.WriteFile(cs.path, []byte(`{"version":1,"accessKeyId":"AKIA12345","secretAccessKey":"AAAA"}`), 0o600)
	if _, err := cs.load(); !errors.Is(err, errCredsUnreadable) {
		t.Fatalf("bad seal err = %v", err)
	}

	// Path is a non-empty directory -> load, remove, writeFileAtomic rename errors.
	_ = os.Remove(cs.path)
	_ = os.MkdirAll(filepath.Join(cs.path, "child"), 0o700)
	if _, err := cs.load(); err == nil {
		t.Fatal("expected read error on directory")
	}
	if err := cs.remove(); err == nil {
		t.Fatal("expected remove error on non-empty directory")
	}
	if err := writeFileAtomic(cs.path, []byte("x")); err == nil {
		t.Fatal("expected rename error onto directory")
	}
	if err := writeFileAtomic(filepath.Join(dir, "no-such-dir", "f.json"), []byte("x")); err == nil {
		t.Fatal("expected CreateTemp error in missing dir")
	}

	// Seal error with wrong key size.
	badCS := &credsStore{path: filepath.Join(dir, "x.json"), key: []byte("bad")}
	if err := badCS.save(c); err == nil {
		t.Fatal("expected seal error")
	}
}

func TestConvRetryAllBranches(t *testing.T) {
	origBase, origMax, origFor, origTry := convRetryBase, convRetryMax, convRetryFor, convRetryTry
	convRetryBase = 5 * time.Millisecond
	convRetryMax = 10 * time.Millisecond
	convRetryFor = 30 * time.Millisecond
	convRetryTry = time.Second
	defer func() {
		convRetryBase, convRetryMax, convRetryFor, convRetryTry = origBase, origMax, origFor, origTry
	}()

	log := slog.New(slog.DiscardHandler)

	// Case 1: newer deletion arrives while first try is running -> retries again and finishes.
	var r convRetry
	var calls atomic.Int32
	t1 := time.Now()
	t2 := t1.Add(time.Second)
	doneCh := make(chan struct{})
	r.start("alice", t1, log, func(ctx context.Context, at time.Time) error {
		n := calls.Add(1)
		if n == 1 {
			r.start("alice", t1.Add(-time.Second), log, nil)
			r.start("alice", t2, log, nil)
			return nil
		}
		close(doneCh)
		return nil
	})
	select {
	case <-doneCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for second convRetry pass")
	}
	r.stop()
	// Calling start after stop is a no-op.
	r.start("bob", t1, log, func(context.Context, time.Time) error { return nil })

	// Case 2: gives up after convRetryFor.
	var r2 convRetry
	var failCalls atomic.Int32
	r2.start("carol", t1, log, func(context.Context, time.Time) error {
		failCalls.Add(1)
		return errors.New("still down")
	})
	time.Sleep(80 * time.Millisecond)
	r2.stop()
	if failCalls.Load() == 0 {
		t.Fatal("expected retry attempts before giving up")
	}

	// Case 3: ctx canceled during try.
	var r3 convRetry
	inTry := make(chan struct{})
	r3.start("dave", t1, log, func(ctx context.Context, _ time.Time) error {
		close(inTry)
		<-ctx.Done()
		return ctx.Err()
	})
	<-inTry
	r3.stop()
}

func TestAuditSinksAndAuditAPIAndStatsAPI(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	var buf bytes.Buffer
	now := func() time.Time { return time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC) }

	// nil close is safe.
	var nilSinks *auditSinks
	nilSinks.close()

	// Shared mode with dataDir warns and skips file.
	cfg := &config.Config{Mode: config.ModeInCluster, Replicas: 2}
	s, err := newAuditSinks(cfg, &buf, t.TempDir(), nil, log, now)
	if err != nil {
		t.Fatalf("shared sinks: %v", err)
	}
	s.close()

	// AuditFile in missing directory fails.
	cfg2 := &config.Config{AuditFile: filepath.Join(t.TempDir(), "missing", "audit.jsonl")}
	if _, err := newAuditSinks(cfg2, &buf, "", nil, log, now); err == nil {
		t.Fatal("expected missing dir error")
	}

	// AuditFile pointing to a directory fails OpenFile.
	cfg3 := &config.Config{AuditFile: t.TempDir()}
	if _, err := newAuditSinks(cfg3, &buf, "", nil, log, now); err == nil {
		t.Fatal("expected OpenFile error on directory")
	}

	// Invalid AuditWebhook closes already-opened audit file and returns error.
	cfg4 := &config.Config{
		AuditFile: filepath.Join(t.TempDir(), "audit.jsonl"),
		AuditWebhook: config.AuditWebhook{
			URL:    "http://127.0.0.1:1/hook",
			CAFile: filepath.Join(t.TempDir(), "missing-ca.crt"),
		},
	}
	if _, err := newAuditSinks(cfg4, &buf, "", nil, log, now); err == nil {
		t.Fatal("expected webhook error")
	}

	// auditReader with empty path and nil ring returns nil, nil.
	if rd, meta := auditReader(&config.Config{}, &auditSinks{}); rd != nil || meta != nil {
		t.Fatalf("expected nil reader, got %v %v", rd, meta)
	}

	// auditHandler error from read returns 500.
	h := auditHandler(func(audit.Query) ([]audit.Entry, bool, error) {
		return nil, false, errors.New("disk failed")
	}, map[string]any{"source": "file"})
	req := httptest.NewRequest(http.MethodGet, "/api/admin/audit", nil)
	if err := h(httptest.NewRecorder(), req, auth.Session{}); err == nil {
		t.Fatal("expected audit_unavailable error")
	}

	// scopedEntries: error, bad timestamp skipped, pagination, stop before start.
	if _, err := scopedEntries(func(audit.Query) ([]audit.Entry, bool, error) {
		return nil, false, errors.New("boom")
	}, []string{"c1"}, now().Add(-time.Hour)); err == nil {
		t.Fatal("expected scopedEntries error")
	}
	pageCalls := 0
	entries, err := scopedEntries(func(q audit.Query) ([]audit.Entry, bool, error) {
		pageCalls++
		if pageCalls == 1 {
			return []audit.Entry{
				{Time: "not-a-time"},
				{Time: now().Add(-10 * time.Minute).Format(time.RFC3339Nano)},
			}, true, nil
		}
		return []audit.Entry{
			{Time: now().Add(-2 * time.Hour).Format(time.RFC3339Nano)},
		}, false, nil
	}, []string{"c1"}, now().Add(-time.Hour))
	if err != nil || len(entries) != 1 {
		t.Fatalf("scopedEntries = %d %v", len(entries), err)
	}

	// statsAPI.scoped with read error.
	sa := &statsAPI{
		read: func(audit.Query) ([]audit.Entry, bool, error) { return nil, false, errors.New("read err") },
		now:  now,
	}
	if err := sa.scoped(httptest.NewRecorder(), "7d", time.UTC, []string{"c1"}); err == nil {
		t.Fatal("expected scoped stats error")
	}
	// statsAPI.scoped with invalid range -> stats.FromEntries error.
	sa2 := &statsAPI{now: now}
	if err := sa2.scoped(httptest.NewRecorder(), "bogus", time.UTC, []string{"c1"}); err == nil {
		t.Fatal("expected invalid range error")
	}
}

type errBackend struct{}

func (errBackend) Load(context.Context) (store.Snapshot, error) {
	return store.Snapshot{}, errors.New("backend down")
}
func (errBackend) Save(context.Context, store.Snapshot, map[string][]byte) error {
	return errors.New("backend down")
}
func (errBackend) Watch(context.Context) (<-chan struct{}, error) {
	return nil, errors.New("backend down")
}

func TestWSAuditorAndRestoreWatchAndReplicasAndAuthEdgeCases(t *testing.T) {
	// WSAuditor: nil Auditor, Outcome="error", unknown outcome, Follow=true.
	WSAuditor{}.Audit(context.Background(), ws.AuditEvent{Action: "logs", Outcome: "started"})
	rec := &recAuditor{}
	wa := WSAuditor{Auditor: rec}
	wa.Audit(context.Background(), ws.AuditEvent{Action: "logs", Outcome: "error", Follow: true})
	wa.Audit(context.Background(), ws.AuditEvent{Action: "exec.start", Outcome: "something_else"})
	if len(rec.events) != 2 || rec.events[0].Outcome != audit.Failure || !strings.Contains(rec.events[0].Detail, "follow=true") || rec.events[1].Outcome != audit.Failure {
		t.Fatalf("recorded = %+v", rec.events)
	}

	// restoreWatch: nil start, nil hold, check with reload == nil.
	var nilRW *restoreWatch
	nilRW.start(time.Second)
	nilRW.hold()()
	mb := store.NewMemoryBackend()
	_ = mb.Save(context.Background(), store.Snapshot{}, map[string][]byte{store.KeyRestoreID: []byte("new-id")})
	rw := newRestoreWatch(context.Background(), mb, "old-id", nil, nil, slog.New(slog.DiscardHandler), time.Now, stateTimeouts{})
	rw.check(context.Background())

	// replicas: centralState without UsersBackend in non-cluster env fails InClusterSecretBackend.
	cfgIC := &config.Config{Mode: config.ModeInCluster}
	if _, err := centralState(context.Background(), cfgIC, Deps{}); err == nil {
		t.Fatal("expected centralState error outside cluster")
	}
	// centralConv: failing shard backend, and default outside cluster.
	if _, err := centralConv(context.Background(), Deps{ConvBackends: []store.Backend{errBackend{}}}); err == nil {
		t.Fatal("expected centralConv shard load error")
	}
	if _, err := centralConv(context.Background(), Deps{}); err == nil {
		t.Fatal("expected centralConv InClusterConvBackends error outside cluster")
	}
	// newStats: Import error when stats.json is a directory.
	badStatsDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(badStatsDir, stats.FileName), 0o700)
	if _, err := newStats(context.Background(), store.NewMemoryBackend(), badStatsDir, time.Now, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("expected newStats import error")
	}
	// syncReplica: reload error warning path.
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	cs, err := clusters.NewStore(errBackend{}, bytes.Repeat([]byte{2}, 32), slog.New(slog.DiscardHandler))
	if err == nil {
		reg := clusters.New(f, cs, clusters.Options{Logger: slog.New(slog.DiscardHandler)})
		stop := syncReplica(5*time.Millisecond, slog.New(slog.DiscardHandler), reg, nil, nil, nil)
		time.Sleep(25 * time.Millisecond)
		stop()
	}

	// auth.go: coded with *server.AuthError, unauthenticated StepUp/SessionTimes/ShareSession/ResumeSession/RecheckOpen/recheck.
	se := &server.AuthError{Status: http.StatusForbidden, Code: "x", Message: "m"}
	if got := coded(se); got != se {
		t.Fatalf("coded(AuthError) = %v", got)
	}
	keys, err := store.LoadOrCreateKeys(context.Background(), store.NewMemoryBackend())
	if err != nil {
		t.Fatal(err)
	}
	users, err := store.NewUserStoreWithKeys(store.NewMemoryBackend(), keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := auth.New(auth.Options{
		Users:          users,
		Keys:           keys,
		ExternalOrigin: "https://k9w.example",
		AllowedGroups:  []string{"k9w:viewer"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := NewAuth(svc, f, nil)
	bareReq := httptest.NewRequest(http.MethodGet, "/", nil)
	if _, ok := a.StepUp(bareReq); ok {
		t.Fatal("expected StepUp false without session")
	}
	if _, _, ok := a.SessionTimes(bareReq); ok {
		t.Fatal("expected SessionTimes false without session")
	}
	if _, err := a.ShareSession(bareReq); err == nil {
		t.Fatal("expected ShareSession error without session")
	}
	if _, _, err := a.ResumeSession([]byte("bad")); err == nil {
		t.Fatal("expected ResumeSession error on bad data")
	}
	if err := a.RecheckOpen(bareReq); err == nil {
		t.Fatal("expected RecheckOpen error without session")
	}
	if err := a.recheck(context.Background(), auth.Session{Username: "nobody"}); err == nil {
		t.Fatal("expected recheck error for unknown session")
	}
}
