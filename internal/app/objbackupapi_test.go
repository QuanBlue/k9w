package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/objstore"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

// bucketMem is a bucket in memory.
type bucketMem struct {
	mu      sync.Mutex
	objects map[string][]byte
	putErr  error
	// block, when set, holds Put until it is closed or the context ends.
	block chan struct{}
}

func (m *bucketMem) Bucket() string { return "bkt" }
func (m *bucketMem) Put(ctx context.Context, key string, body []byte, o objstore.PutOptions) error {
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
	m.objects[key] = slices.Clone(body)
	return nil
}
func (m *bucketMem) Get(_ context.Context, key string) (io.ReadCloser, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objects[key]
	if !ok {
		return nil, 0, &objstore.Error{Op: "get", Key: key, Status: 404, Code: "NoSuchKey", Message: "The specified key does not exist."}
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
}
func (m *bucketMem) Head(_ context.Context, key string) (objstore.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return objstore.Object{Key: key, Size: int64(len(m.objects[key])), Meta: map[string]string{"k9w-version": "v0.0.0-test"}}, nil
}
func (m *bucketMem) List(_ context.Context, prefix string) ([]objstore.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []objstore.Object
	for k, b := range m.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, objstore.Object{Key: k, Size: int64(len(b)), LastModified: time.Now()})
		}
	}
	return out, nil
}
func (m *bucketMem) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}
func (m *bucketMem) keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.objects {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// seededInstallation is a valid local installation in memory.
func seededInstallation(t *testing.T) *backup.Env {
	t.Helper()
	env := backup.MemoryEnv(backup.ModeLocal, "")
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
	if err := us.Create(ctx, store.User{Username: "someone", PasswordHash: "h", Groups: []string{"k9w:super-admin"}}); err != nil {
		t.Fatal(err)
	}
	return env
}

type bucketEnv struct {
	*env
	bucket *bucketMem
	inst   *backup.Env
	id     *backup.X25519Identity
}

// newBucketEnv is newEnv with scheduled backups to a bucket in memory. The
// schedule (1 January, 1 minute of catch-up) does not fire in a test.
func newBucketEnv(t *testing.T, enabled bool) *bucketEnv {
	t.Helper()
	return newBucketEnvWith(t, enabled, nil, 0)
}

// newBucketEnvWith adds recipients to the configured ones (after the
// environment's own key) and bounds the backups the server reads.
func newBucketEnvWith(t *testing.T, enabled bool, more []string, maxObject int64) *bucketEnv {
	t.Helper()
	id, err := backup.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	args := []string{"--session-idle-timeout=30m", "--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url", origin, "--listen", addr}
	if enabled {
		args = append(args, "--backup-s3-endpoint=https://s3.example", "--backup-s3-bucket=bkt", "--backup-s3-credentials-dir=/unused",
			"--backup-recipients="+strings.Join(append([]string{id.Recipient().String()}, more...), ","), "--backup-schedule=0 0 1 1 *", "--backup-catchup=1m")
	}
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	fk := newFakeKube(t)
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	ub := store.NewMemoryBackend()
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	ab := &syncBuffer{}
	bk := &bucketMem{objects: map[string][]byte{}}
	inst := seededInstallation(t)
	a, err := New(context.Background(), cfg, Deps{
		Factory: f, UsersBackend: ub, KeysBackend: store.NewMemoryBackend(), ClusterTest: fakeClusterTest,
		Audit: ab, Now: clk.Now, PasswordParams: cheap, RecheckInterval: 20 * time.Millisecond, Version: "v0.0.0-test",
		ClusterRateLimit:   envClusterLimit,
		ObjectBackupBucket: bk, ObjectBackupState: store.NewMemoryBackend(), ObjectBackupSettle: 10 * time.Millisecond,
		ObjectBackupEnv: func() (*backup.Env, error) { return inst, nil },
		BackupMaxUpload: maxObject,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	openPrimary(t, a, cfg.Groups)
	srv.Config.Handler = a.Server.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	e := &env{t: t, srv: srv, origin: origin, app: a, clock: clk, audit: ab, users: signedUsers(t, a, ub), kube: fk}
	return &bucketEnv{env: e, bucket: bk, inst: inst, id: id}
}

func TestBucketAPIOff(t *testing.T) {
	e := newBucketEnv(t, false)
	c := adminClient(t, e.env)
	r := c.do(http.MethodGet, "/api/admin/backup/bucket", "")
	if r.status != 200 || r.json()["enabled"] != false {
		t.Fatalf("%d %s", r.status, r.body)
	}
	expect(t, c.post("/api/admin/backup/bucket/run", ""), 409, "backup_bucket_off")
	expect(t, c.do(http.MethodGet, "/api/admin/backup/bucket/objects", ""), 409, "backup_bucket_off")
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for range 200 {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestBucketAPI(t *testing.T) {
	e := newBucketEnv(t, true)
	// Not an admin.
	e.addUser("eve", "k9w:editor")
	eve := e.client()
	eve.enroll("eve")
	expect(t, eve.do(http.MethodGet, "/api/admin/backup/bucket", ""), 403, "admin_required")
	expect(t, eve.post("/api/admin/backup/bucket/run", ""), 403, "admin_required")

	c := adminClient(t, e.env)
	r := c.do(http.MethodGet, "/api/admin/backup/bucket", "")
	st := r.json()
	if r.status != 200 || st["enabled"] != true || st["bucket"] != "bkt" || st["prefix"] != "k9w/" || st["schedule"] != "0 0 1 1 *" || st["keep"] != float64(14) {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if rs, _ := st["recipients"].([]any); len(rs) != 1 || rs[0] != e.id.Recipient().String() {
		t.Fatalf("recipients %v", st["recipients"])
	}

	// Run now: a write (Origin and CSRF), then in the background.
	expect(t, c.post("/api/admin/backup/bucket/run", "", "X-CSRF-Token", ""), 403, "csrf_failed")
	r = c.post("/api/admin/backup/bucket/run", "")
	if r.status != 202 || r.json()["trigger"] != "manual" {
		t.Fatalf("%d %s", r.status, r.body)
	}
	waitFor(t, "the upload", func() bool { return len(e.bucket.keys()) == 1 })
	key := e.bucket.keys()[0]
	waitFor(t, "the result", func() bool {
		last, _ := c.do(http.MethodGet, "/api/admin/backup/bucket", "").json()["last"].(map[string]any)
		return last != nil && last["ok"] == true
	})
	r = c.do(http.MethodGet, "/api/admin/backup/bucket/objects", "")
	var list struct {
		Objects []struct {
			Key, Kind, Version string
		}
	}
	if err := json.Unmarshal(r.body, &list); err != nil || len(list.Objects) != 1 || list.Objects[0].Key != key || list.Objects[0].Kind != "scheduled" || list.Objects[0].Version != "v0.0.0-test" {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if !strings.Contains(e.audit.String(), `"action":"backup_upload"`) || !strings.Contains(e.audit.String(), `"user":"root"`) ||
		!strings.Contains(e.audit.String(), `"name":"`+strings.TrimPrefix(key, "k9w/")+`"`) {
		t.Fatalf("audit %s", e.audit.String())
	}

	// Preview: the identity must open it.
	other, _ := backup.GenerateIdentity()
	body := func(k string, id *backup.X25519Identity, extra string) string {
		b, _ := json.Marshal(map[string]string{"key": k, "identity": "# a comment\n" + id.String() + "\n"})
		return strings.TrimSuffix(string(b), "}") + extra + "}"
	}
	expect(t, c.post("/api/admin/backup/bucket/preview", body(key, other, "")), 400, "wrong_identity")
	expect(t, c.post("/api/admin/backup/bucket/preview", body("elsewhere/x.k9wb", e.id, "")), 400, "bad_key")
	expect(t, c.post("/api/admin/backup/bucket/preview", body("k9w/none.k9wb", e.id, "")), 404, "not_found")
	expect(t, c.post("/api/admin/backup/bucket/preview", `{"key":"`+key+`","identity":"AGE-SECRET-KEY-1NOTAKEY"}`), 400, "bad_identity")
	r = c.post("/api/admin/backup/bucket/preview", body(key, e.id, ""))
	pv := r.json()
	sha, _ := pv["sha256"].(string)
	tok, _ := pv["token"].(string)
	if r.status != 200 || len(sha) != 64 || tok == "" || pv["preview"].(map[string]any)["confirm"] != "restore" {
		t.Fatalf("%d %s", r.status, r.body)
	}

	// Restore: its preview's token, the file the preview showed, the
	// confirmation word, a step-up made after the preview.
	withTok := func(id *backup.X25519Identity, extra string) string { return body(key, id, `,"token":"`+tok+`"`+extra) }
	expect(t, c.post("/api/admin/backup/bucket/restore", body(key, e.id, `,"sha256":"`+sha+`","confirm":"restore"`)), 404, "preview_gone")
	expect(t, c.post("/api/admin/backup/bucket/restore", withTok(e.id, `,"sha256":"`+strings.Repeat("0", 64)+`","confirm":"restore"`)), 409, "preview_mismatch")
	expect(t, c.post("/api/admin/backup/bucket/restore", withTok(e.id, `,"sha256":"`+sha+`","confirm":"yes"`)), 400, "confirm_mismatch")
	expect(t, c.post("/api/admin/backup/bucket/restore", withTok(e.id, `,"sha256":"`+sha+`","confirm":"restore"`)), 401, "stepup_required")
	// The checks above spent the minute's limit, which the restores share.
	e.clock.Advance(time.Minute)
	c.stepUp()
	expect(t, c.post("/api/admin/backup/bucket/restore", withTok(other, `,"sha256":"`+sha+`","confirm":"restore"`)), 400, "wrong_identity")
	r = c.post("/api/admin/backup/bucket/restore", withTok(e.id, `,"sha256":"`+sha+`","confirm":"restore"`))
	res := r.json()
	if r.status != 200 || !slices.Contains(toStrings(res["written"]), "keys") || res["lockReleased"] != true {
		t.Fatalf("%d %s", r.status, r.body)
	}
	safety, _ := res["safety"].(string)
	if !strings.HasPrefix(safety, "s3://bkt/k9w/safety/k9w-safety-") {
		t.Fatalf("safety %q", safety)
	}
	// The safety backup opens with the key that opened the backup.
	data, err := e.bucket.objects[strings.TrimPrefix(safety, "s3://bkt/")], error(nil)
	if _, err = backup.OpenSafety(bytes.NewReader(data), e.id); err != nil {
		t.Fatalf("safety: %v", err)
	}
	log := e.audit.String()
	for _, want := range []string{`"action":"backup_bucket_preview"`, `"action":"backup_restore"`, `source=s3`} {
		if !strings.Contains(log, want) {
			t.Errorf("audit lacks %s", want)
		}
	}
	if strings.Contains(log, "AGE-SECRET-KEY") || strings.Contains(log, strings.ToLower(e.id.String()[15:40])) {
		t.Fatal("the identity is in the audit log")
	}
	// Used once.
	expect(t, c.post("/api/admin/backup/bucket/restore", withTok(e.id, `,"sha256":"`+sha+`","confirm":"restore"`)), 404, "preview_gone")

	// The step-up lapses after 5 minutes.
	e.clock.Advance(3 * time.Minute)
	c.me()
	e.clock.Advance(3 * time.Minute)
	c.me()
	expect(t, c.post("/api/admin/backup/bucket/preview", body(key, e.id, "")), 401, "stepup_required")
	expect(t, c.post("/api/admin/backup/bucket/run", ""), 401, "stepup_required")
}

// Run now while a run goes on: the same "try again later" as the other backup
// routes, 429 with Retry-After (it was a 409).
func TestBucketRunWhileRunningIs429(t *testing.T) {
	e := newBucketEnv(t, true)
	e.bucket.block = make(chan struct{})
	c := adminClient(t, e.env)
	if r := c.post("/api/admin/backup/bucket/run", ""); r.status != 202 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	r := c.post("/api/admin/backup/bucket/run", "")
	expect(t, r, http.StatusTooManyRequests, "backup_running")
	if r.header.Get("Retry-After") == "" {
		t.Fatalf("no Retry-After: %v", r.header)
	}
	close(e.bucket.block)
	waitFor(t, "the upload", func() bool { return len(e.bucket.keys()) == 1 })
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, fmt.Sprint(x))
	}
	return out
}

// A failed upload is a warning of the header's diagnostic, for
// administrators only.
func TestBucketFailureInDiagnostic(t *testing.T) {
	e := newBucketEnv(t, true)
	e.bucket.putErr = &objstore.Error{Op: "put", Status: 404, Code: "NoSuchBucket", Message: "The specified bucket does not exist"}
	c := adminClient(t, e.env)
	if r := c.post("/api/admin/backup/bucket/run", ""); r.status != 202 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	waitFor(t, "the failure", func() bool {
		last, _ := c.do(http.MethodGet, "/api/admin/backup/bucket", "").json()["last"].(map[string]any)
		return last != nil && last["ok"] == false
	})
	st := c.do(http.MethodGet, "/api/admin/backup/bucket", "").json()
	if w, _ := st["warning"].(string); !strings.Contains(w, "NoSuchBucket") {
		t.Fatalf("status %v", st)
	}
	// The run records its result before its audit line.
	waitFor(t, "the audit line", func() bool {
		return strings.Contains(e.audit.String(), `"detail":"trigger=manual error=NoSuchBucket"`)
	})
	if !strings.Contains(e.audit.String(), `"name":"k9w-backup-`) {
		t.Fatalf("audit %s", e.audit.String())
	}
	r := c.do(http.MethodGet, "/api/diag", "")
	var rep struct {
		Severity string `json:"severity"`
		K9W      *struct {
			Severity string `json:"severity"`
			Findings []struct{ Kind, Message string }
		} `json:"k9w"`
	}
	if err := json.Unmarshal(r.body, &rep); err != nil || r.status != 200 || rep.K9W == nil || rep.K9W.Severity != "warn" || rep.K9W.Findings[0].Kind != "BackupFailed" || rep.Severity == "ok" {
		t.Fatalf("%d %s", r.status, r.body)
	}
	e.addUser("eve", "k9w:editor")
	eve := e.client()
	eve.enroll("eve")
	r = eve.do(http.MethodGet, "/api/diag", "")
	if r.status != 200 || strings.Contains(string(r.body), "BackupFailed") || strings.Contains(string(r.body), `"k9w"`) {
		t.Fatalf("a viewer sees it: %d %s", r.status, r.body)
	}
}

// putBackup writes a backup of the installation, encrypted to to, into the
// bucket (as the CLI does with another key).
func putBackup(t *testing.T, e *bucketEnv, key string, to ...backup.Recipient) {
	t.Helper()
	var buf bytes.Buffer
	if _, err := backup.Export(context.Background(), e.inst, &buf, backup.ExportOptions{Version: "v0.0.0-test"}, to...); err != nil {
		t.Fatal(err)
	}
	e.bucket.mu.Lock()
	e.bucket.objects[key] = buf.Bytes()
	e.bucket.mu.Unlock()
}

func identityBody(key string, id *backup.X25519Identity, extra string) string {
	b, _ := json.Marshal(map[string]string{"key": key, "identity": id.String() + "\n"})
	return strings.TrimSuffix(string(b), "}") + extra + "}"
}

// The safety backup of a restore from the bucket: the key that opened the
// backup and the configured recipients, at most 16 in all.
func TestBucketRestoreSafetyRecipients(t *testing.T) {
	var more []*backup.X25519Identity
	var keys []string
	for range 15 {
		id, _ := backup.GenerateIdentity()
		more = append(more, id)
		keys = append(keys, id.Recipient().String())
	}
	e := newBucketEnvWith(t, true, keys, 0) // 16 configured
	opener, _ := backup.GenerateIdentity()
	const key = "k9w/k9w-backup-20261201-000000.k9wb"
	putBackup(t, e, key, opener.Recipient())
	c := adminClient(t, e.env)
	r := c.post("/api/admin/backup/bucket/preview", identityBody(key, opener, ""))
	sha, _ := r.json()["sha256"].(string)
	tok, _ := r.json()["token"].(string)
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	c.stepUp()
	r = c.post("/api/admin/backup/bucket/restore", identityBody(key, opener, `,"token":"`+tok+`","sha256":"`+sha+`","confirm":"restore"`))
	res := r.json()
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if n, _ := res["safetyNote"].(string); !strings.Contains(n, "first 15 of the 16 configured") {
		t.Fatalf("note %q", n)
	}
	safety, _ := res["safety"].(string)
	data := e.bucket.objects[strings.TrimPrefix(safety, "s3://bkt/")]
	for _, id := range []*backup.X25519Identity{opener, e.id, more[13]} {
		if _, err := backup.OpenSafety(bytes.NewReader(data), id); err != nil {
			t.Fatalf("the safety backup does not open with %s: %v", id.Recipient(), err)
		}
	}
	if _, err := backup.OpenSafety(bytes.NewReader(data), more[14]); err == nil {
		t.Fatal("the 17th key opens the safety backup")
	}

	// With the opener among the configured keys: no duplicate, no note.
	putBackup(t, e, "k9w/k9w-backup-20261201-010000.k9wb", e.id.Recipient())
	e.clock.Advance(time.Minute)
	c.stepUp()
	r = c.post("/api/admin/backup/bucket/preview", identityBody("k9w/k9w-backup-20261201-010000.k9wb", e.id, ""))
	sha, _ = r.json()["sha256"].(string)
	tok, _ = r.json()["token"].(string)
	c.stepUp()
	r = c.post("/api/admin/backup/bucket/restore", identityBody("k9w/k9w-backup-20261201-010000.k9wb", e.id, `,"token":"`+tok+`","sha256":"`+sha+`","confirm":"restore"`))
	if res := r.json(); r.status != 200 || res["safetyNote"] != nil {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

// The restore from the bucket is bound to its preview, as the restore of an
// upload: a token of this login, for this object and file, used once, gone
// after 10 minutes; a step-up made after the preview; the rate limit of the
// checks.
func TestBucketRestoreNeedsItsPreview(t *testing.T) {
	e := newBucketEnv(t, true)
	const key = "k9w/k9w-backup-20261201-000000.k9wb"
	const key2 = "k9w/k9w-backup-20261201-010000.k9wb"
	putBackup(t, e, key, e.id.Recipient())
	putBackup(t, e, key2, e.id.Recipient())
	c := adminClient(t, e.env)
	preview := func(c *client, k string) (tok, sha string) {
		t.Helper()
		r := c.post("/api/admin/backup/bucket/preview", identityBody(k, e.id, ""))
		if r.status != 200 {
			t.Fatalf("preview: %d %s", r.status, r.body)
		}
		return r.json()["token"].(string), r.json()["sha256"].(string)
	}
	restore := func(c *client, k, tok, sha string) resp {
		return c.post("/api/admin/backup/bucket/restore", identityBody(k, e.id, `,"token":"`+tok+`","sha256":"`+sha+`","confirm":"restore"`))
	}
	tok, sha := preview(c, key)
	// Another login of the same administrator: not its preview.
	other := e.client()
	if r := other.login("root", testPassword); r.json()["next"] != "totp" {
		t.Fatalf("login: %d %s", r.status, r.body)
	}
	e.clock.Advance(31 * time.Second)
	if r := other.post("/api/auth/totp", `{"code":"`+e.code(c.totp)+`"}`); r.status != 200 {
		t.Fatalf("totp: %d %s", r.status, r.body)
	}
	other.totp = c.totp
	other.me()
	other.stepUp()
	expect(t, restore(other, key, tok, sha), 404, "preview_gone")
	// A new preview of the login replaces its previous one.
	c.stepUp()
	_, sha2 := preview(c, key2)
	expect(t, restore(c, key, tok, sha), 404, "preview_gone")
	// Another object or file with this token: refused.
	tok, sha = preview(c, key)
	c.stepUp()
	expect(t, restore(c, key2, tok, sha2), 409, "preview_mismatch")
	// The object changed in the bucket since the preview.
	putBackup(t, e, key, e.id.Recipient())
	expect(t, restore(c, key, tok, sha), 409, "backup_changed")
	// Gone after 10 minutes.
	tok, sha = preview(c, key)
	e.clock.Advance(backupPreviewTTL)
	c.stepUp()
	expect(t, restore(c, key, tok, sha), 404, "preview_gone")
	// The restores spend the rate limit of the checks.
	e.clock.Advance(time.Minute)
	tok, sha = preview(c, key)
	c.stepUp()
	for range bucketPreviewsPerMinute - 1 {
		expect(t, c.post("/api/admin/backup/bucket/restore", `{"key":"`+key+`","identity":"x","token":"`+tok+`","sha256":"`+sha+`","confirm":"restore"}`), 400, "bad_identity")
	}
	expect(t, restore(c, key, tok, sha), 429, "rate_limited")
	for _, l := range strings.Split(e.audit.String(), "\n") {
		if strings.Contains(l, `"action":"backup_restore"`) && strings.Contains(l, `"outcome":"success"`) {
			t.Fatalf("a restore ran: %s", l)
		}
	}
}

// A backup larger than the server's bound: 413, restore it with the CLI.
func TestBucketBackupTooLarge(t *testing.T) {
	e := newBucketEnvWith(t, true, nil, 256)
	const key = "k9w/k9w-backup-20261201-000000.k9wb"
	putBackup(t, e, key, e.id.Recipient())
	c := adminClient(t, e.env)
	r := c.post("/api/admin/backup/bucket/preview", identityBody(key, e.id, ""))
	expect(t, r, 413, "backup_too_large")
	if !strings.Contains(string(r.body), "k9w restore --from s3://bkt/"+key) {
		t.Fatalf("%s", r.body)
	}
}

// The bucket's checks and restores take the process's one backup slot and
// make room next to the Backup section's checked uploads.
func TestBucketEnterSharesTheSlot(t *testing.T) {
	busy := make(chan struct{}, 1)
	var reserveErr error
	b := &objBackupAPI{busy: busy, reserve: func(auth.Session) error { return reserveErr }}
	sess := auth.Session{Username: "root"}
	release, err := b.enter(sess)
	if err != nil {
		t.Fatal(err)
	}
	// Taken: by this request, the Backup section or a scheduled upload.
	var ae *auth.Error
	if _, err := b.enter(sess); !errors.As(err, &ae) || ae.Status != 429 || ae.Code != "backup_busy" || ae.RetryAfter == 0 {
		t.Fatalf("%v", err)
	}
	release()
	// Another administrator's checked upload waits: refused, slot freed.
	reserveErr = &auth.Error{Status: 429, Code: "backup_busy"}
	if _, err := b.enter(sess); !errors.Is(err, reserveErr) {
		t.Fatalf("%v", err)
	}
	select {
	case busy <- struct{}{}:
	default:
		t.Fatal("the slot is still taken")
	}
}
