package app

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
)

// fakeBucket is an S3-compatible storage with one bucket, path style: PUT,
// DELETE and ListObjectsV2. failPut/failList answer 403.
type fakeBucket struct {
	mu               sync.Mutex
	bucket           string
	objects          map[string][]byte
	deleted          []string
	failPut, failLst bool
	auths            []string
}

func newFakeBucket(t *testing.T, bucket string) (*fakeBucket, *httptest.Server) {
	f := &fakeBucket{bucket: bucket, objects: map[string][]byte{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeBucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	path := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, _ := strings.Cut(path, "/")
	if bucket != f.bucket {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchBucket</Code><Message>no such bucket</Message></Error>`)
		return
	}
	denied := func() {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
	}
	switch {
	case r.Method == http.MethodPut && key != "":
		if f.failPut {
			denied()
			return
		}
		b, _ := io.ReadAll(r.Body)
		f.objects[key] = b
	case r.Method == http.MethodDelete && key != "":
		delete(f.objects, key)
		f.deleted = append(f.deleted, key)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && key == "":
		if f.failLst {
			denied()
			return
		}
		type content struct {
			Key          string `xml:"Key"`
			LastModified string `xml:"LastModified"`
			Size         int64  `xml:"Size"`
		}
		var out struct {
			XMLName  xml.Name  `xml:"ListBucketResult"`
			Contents []content `xml:"Contents"`
		}
		var keys []string
		for k := range f.objects {
			if strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			out.Contents = append(out.Contents, content{Key: k, LastModified: time.Now().UTC().Format(time.RFC3339), Size: int64(len(f.objects[k]))})
		}
		_ = xml.NewEncoder(w).Encode(out)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeBucket) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.objects) }

func agePublic(t *testing.T) string {
	t.Helper()
	id, err := backup.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id.Recipient().String()
}

const testSecret = "s3cret-Access-Key-0123456789"

func newBackupSettingsEnv(t *testing.T) (*env, *fakeSup, *fakeBucket, string) {
	t.Helper()
	fb, srv := newFakeBucket(t, "k9w-test")
	e, sup := newSettingsEnvDeps(t, true, nil, nil, func(d *Deps) { d.ObjectBackupTestHTTP = srv.Client() })
	return e, sup, fb, srv.URL
}

// credsOf is the stored access key of the env's app.
func credsOf(t *testing.T, e *env, sup *fakeSup) *credsStore {
	t.Helper()
	for _, a := range sup.args {
		if f, ok := strings.CutPrefix(a, "--users-file="); ok {
			return newCredsStore(f, e.app.keys.AI)
		}
	}
	t.Fatal("no users file")
	return nil
}

func slogDiscard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func backupBody(t *testing.T, endpoint, recipient string, extra map[string]any) string {
	t.Helper()
	v := map[string]any{
		"backup-s3-endpoint": endpoint, "backup-s3-bucket": "k9w-test", "backup-s3-path-style": "true",
		"backup-s3-allow-http": "true", "backup-recipients": recipient,
		keyAccessKeyID: "AKIATEST0001", keySecretKey: testSecret,
	}
	for k, x := range extra {
		v[k] = x
	}
	b, _ := json.Marshal(map[string]any{"values": v})
	return string(b)
}

func rowOf(t *testing.T, r resp, key string) map[string]any {
	t.Helper()
	var out struct {
		Settings []map[string]any `json:"settings"`
	}
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatal(err)
	}
	for _, s := range out.Settings {
		if s["key"] == key {
			return s
		}
	}
	t.Fatalf("no row %s in %s", key, r.body)
	return nil
}

const backupSettingsPath = "/api/admin/backup/settings"

// Only k9w:super-admin sees, tests or changes the storage; a cluster admin is
// refused on every route, and the refused change is audited.
func TestBackupSettingsSuperAdminOnly(t *testing.T) {
	e, sup, fb, url := newBackupSettingsEnv(t)
	// A cluster admin is refused the same way (TestClusterAdminSections).
	e.addUser("pat")
	pat := e.client()
	pat.enroll("pat")
	body := backupBody(t, url, agePublic(t), nil)
	expect(t, pat.do(http.MethodGet, backupSettingsPath, ""), 403, "admin_required")
	expect(t, pat.do(http.MethodPut, backupSettingsPath, body), 403, "admin_required")
	expect(t, pat.post(backupSettingsPath+"/test", body), 403, "admin_required")
	if sup.restarts() != 0 || fb.count() != 0 || len(fb.auths) != 0 {
		t.Fatal("a non-admin reached the storage or the settings")
	}
	// The admin console's guard refuses it first (feature_denied), before the storage's own check.
	if !strings.Contains(e.audit.String(), `"user":"pat"`) || !strings.Contains(e.audit.String(), `"outcome":"denied"`) {
		t.Fatalf("refused change not audited: %s", e.audit.String())
	}
	e.addUser("eve", "k9w:editor")
	eve := e.client()
	eve.enroll("eve")
	expect(t, eve.do(http.MethodGet, backupSettingsPath, ""), 403, "admin_required")
	// The generic settings API neither lists nor takes them.
	root := adminClient(t, e)
	if strings.Contains(string(root.do(http.MethodGet, "/api/admin/settings", "").body), "backup-s3-bucket") {
		t.Fatal("the backup keys are listed with the other settings")
	}
	expect(t, put(root, `{"values":{"backup-s3-bucket":"x"}}`), 400, "unknown_setting")
}

// A super-admin sets the storage on the web: the values become web values
// (they override the flags), the secret is stored sealed and never sent back,
// the audit says what changed without the secret, and the app restarts.
func TestBackupSettingsPutAndGet(t *testing.T) {
	e, sup, _, url := newBackupSettingsEnv(t)
	root := adminClient(t, e)
	r := root.do(http.MethodGet, backupSettingsPath, "")
	expect(t, r, 200, "")
	if s := rowOf(t, r, keySecretKey); s["set"] != false || s["kind"] != "secret" || s["value"] != "" {
		t.Fatalf("secret row before: %v", s)
	}
	if s := rowOf(t, r, "backup-s3-bucket"); s["source"] != "default" {
		t.Fatalf("bucket row: %v", s)
	}
	pub := agePublic(t)
	expect(t, root.do(http.MethodPut, backupSettingsPath, backupBody(t, url, pub, nil)), 202, "")
	if sup.restarts() != 1 {
		t.Fatalf("restarts %d", sup.restarts())
	}
	f, err := sup.st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if f.Values["backup-s3-bucket"] != "k9w-test" || f.Values["backup-recipients"] != pub {
		t.Fatalf("settings file: %v", f.Values)
	}
	credsPath := credsOf(t, e, sup).path
	raw, err := os.ReadFile(credsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), testSecret) || !strings.Contains(string(raw), "AKIATEST0001") {
		t.Fatalf("credentials file holds the secret in clear: %s", raw)
	}
	if st, _ := os.Stat(credsPath); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	r = root.do(http.MethodGet, backupSettingsPath, "")
	if strings.Contains(string(r.body), testSecret) {
		t.Fatal("GET returns the secret")
	}
	if s := rowOf(t, r, keySecretKey); s["set"] != true || s["source"] != "web" || s["value"] != "" {
		t.Fatalf("secret row after: %v", s)
	}
	if s := rowOf(t, r, keyAccessKeyID); s["value"] != "AKIATEST0001" || s["source"] != "web" {
		t.Fatalf("key id row: %v", s)
	}
	if s := rowOf(t, r, "backup-s3-bucket"); s["source"] != "web" {
		t.Fatalf("bucket row: %v", s)
	}
	log := e.audit.String()
	if strings.Contains(log, testSecret) || !strings.Contains(log, "credentials=changed") || !strings.Contains(log, "backup-s3-bucket=k9w-test") {
		t.Fatalf("audit: %s", log)
	}

	// The same values again: nothing changes.
	expect(t, root.do(http.MethodPut, backupSettingsPath, backupBody(t, url, pub, nil)), 400, "nothing_to_change")
	// A new secret alone keeps the key id.
	expect(t, root.do(http.MethodPut, backupSettingsPath, `{"values":{"`+keySecretKey+`":"another-Secret-987654"}}`), 202, "")
	wc, err := credsOf(t, e, sup).load()
	if err != nil || wc.AccessKeyID != "AKIATEST0001" || wc.Secret != "another-Secret-987654" {
		t.Fatalf("stored %v %v", wc, err)
	}
	// One removed and the other set is refused; both removed drops the file.
	expect(t, root.do(http.MethodPut, backupSettingsPath, `{"values":{"`+keyAccessKeyID+`":null,"`+keySecretKey+`":"x-Secret-123456"}}`), 400, "invalid_setting")
	// Removing the web value of the bucket (r) turns the backups off here: the
	// flag sets none.
	expect(t, root.do(http.MethodPut, backupSettingsPath, `{"values":{"backup-s3-bucket":null,"`+keyAccessKeyID+`":null,"`+keySecretKey+`":null}}`), 202, "")
	if _, err := os.Stat(credsPath); !os.IsNotExist(err) {
		t.Fatalf("credentials file still there: %v", err)
	}
	if strings.Contains(e.audit.String(), "another-Secret") || !strings.Contains(e.audit.String(), "credentials=removed") {
		t.Fatal("audit of the removal")
	}
}

// What a save refuses before writing anything.
func TestBackupSettingsPutRefusals(t *testing.T) {
	e, sup, _, url := newBackupSettingsEnv(t)
	root := adminClient(t, e)
	pub := agePublic(t)
	for name, c := range map[string]struct {
		body, code string
	}{
		"bad schedule":     {backupBody(t, url, pub, map[string]any{"backup-schedule": "every day"}), "invalid_setting"},
		"bad recipient":    {backupBody(t, url, "age1nope", nil), "invalid_setting"},
		"http not allowed": {backupBody(t, url, pub, map[string]any{"backup-s3-allow-http": "false"}), "invalid_setting"},
		"bad bucket":       {backupBody(t, url, pub, map[string]any{"backup-s3-bucket": "No_Such"}), "invalid_setting"},
		"metadata address": {backupBody(t, "http://169.254.169.254", pub, nil), "endpoint_refused"},
		"short secret":     {backupBody(t, url, pub, map[string]any{keySecretKey: "short"}), "invalid_setting"},
		"bad key id":       {backupBody(t, url, pub, map[string]any{keyAccessKeyID: "a b"}), "invalid_setting"},
		"no credentials":   {backupBody(t, url, pub, map[string]any{keyAccessKeyID: nil, keySecretKey: nil}), "backup_credentials"},
		"unknown key":      {`{"values":{"read-only":"false"}}`, "unknown_setting"},
		"control char":     {`{"values":{"backup-s3-prefix":"a\u0001/"}}`, "invalid_setting"},
	} {
		r := root.do(http.MethodPut, backupSettingsPath, c.body)
		if r.status != 400 || r.code() != c.code {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
		if strings.Contains(string(r.body), testSecret) {
			t.Errorf("%s: the answer holds the secret", name)
		}
	}
	if sup.restarts() != 0 {
		t.Fatal("a refused save restarted")
	}
	if _, err := credsOf(t, e, sup).load(); err != nil {
		t.Fatal(err)
	}
	if credsOf(t, e, sup).exists() {
		t.Fatal("a refused save stored the access key")
	}
	// Step-up is needed for a save and a test.
	e.clock.Advance(6 * time.Minute)
	root.me()
	expect(t, root.do(http.MethodPut, backupSettingsPath, backupBody(t, url, pub, nil)), 401, "stepup_required")
	expect(t, root.post(backupSettingsPath+"/test", backupBody(t, url, pub, nil)), 401, "stepup_required")
}

// The test writes, lists and deletes a probe under the prefix with the
// candidate values (nothing saved), and cleans its probe when a step fails.
func TestBackupSettingsTest(t *testing.T) {
	e, sup, fb, url := newBackupSettingsEnv(t)
	root := adminClient(t, e)
	pub := agePublic(t)
	r := root.post(backupSettingsPath+"/test", backupBody(t, url, pub, nil))
	expect(t, r, 200, "")
	var out struct {
		OK    bool       `json:"ok"`
		Steps []testStep `json:"steps"`
	}
	if err := json.Unmarshal(r.body, &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || len(out.Steps) != 4 {
		t.Fatalf("test: %s", r.body)
	}
	if fb.count() != 0 || len(fb.deleted) != 1 || !strings.HasPrefix(fb.deleted[0], "k9w/.k9w-storage-test-") {
		t.Fatalf("probe left or misplaced: %v %v", fb.objects, fb.deleted)
	}
	for _, a := range fb.auths {
		if !strings.Contains(a, "Credential=AKIATEST0001/") || strings.Contains(a, testSecret) {
			t.Fatalf("request not signed with the candidate key: %q", a)
		}
	}
	if sup.restarts() != 0 || credsOf(t, e, sup).exists() {
		t.Fatal("a test saved something")
	}
	if strings.Contains(string(r.body), testSecret) || strings.Contains(e.audit.String(), testSecret) || !strings.Contains(e.audit.String(), `"action":"backup_storage_test"`) {
		t.Fatal("test answer or audit")
	}

	// The list is refused: the probe is deleted all the same.
	fb.mu.Lock()
	fb.failLst = true
	fb.mu.Unlock()
	r = root.post(backupSettingsPath+"/test", backupBody(t, url, pub, nil))
	expect(t, r, 200, "")
	_ = json.Unmarshal(r.body, &out)
	if out.OK || out.Steps[2].Step != "list" || out.Steps[2].OK || !strings.Contains(out.Steps[2].Message, "AccessDenied") || fb.count() != 0 {
		t.Fatalf("list failure: %s, %d objects", r.body, fb.count())
	}
	// The write is refused: nothing to clean.
	fb.mu.Lock()
	fb.failLst, fb.failPut = false, true
	fb.mu.Unlock()
	r = root.post(backupSettingsPath+"/test", backupBody(t, url, pub, nil))
	_ = json.Unmarshal(r.body, &out)
	if out.OK || len(out.Steps) != 2 || out.Steps[1].Step != "write" {
		t.Fatalf("write failure: %s", r.body)
	}
	// Off: nothing to test.
	expect(t, root.post(backupSettingsPath+"/test", backupBody(t, url, pub, map[string]any{"backup-enabled": "false"})), 400, "backup_off")
	// Five tests a minute per administrator.
	for range 5 {
		root.post(backupSettingsPath+"/test", backupBody(t, url, pub, nil))
	}
	expect(t, root.post(backupSettingsPath+"/test", backupBody(t, url, pub, nil)), 429, "rate_limited")
}

// A web value overrides the flag of the same name; removing it brings the
// flag back.
func TestBackupSettingsOverridePrecedence(t *testing.T) {
	dir := t.TempDir()
	users := filepath.Join(dir, "users.json")
	pub := agePublic(t)
	args := []string{"--kubeconfig=/unused", "--external-url=https://k9w.example.com", "--users-file=" + users, "--backup-s3-bucket=flag-bucket", "--backup-s3-endpoint=https://s3.example.com",
		"--backup-recipients=" + pub, "--backup-s3-credentials-dir=" + dir}
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	sup := &fakeSup{args: args, st: settings.NewStore(filepath.Join(dir, "settings.json"))}
	key := make([]byte, 32)
	b := &backupSettingsAPI{sup: sup, cfg: cfg, now: time.Now, creds: newCredsStore(users, key)}
	sess := auth.Session{Username: "root", Groups: []string{"k9w:super-admin"}}
	web := "web-bucket"
	// A value a flag sets is not changed in the console.
	if _, err := b.candidate(map[string]*string{"backup-s3-bucket": &web}, sess); err == nil || !strings.Contains(err.Error(), "helm_managed") {
		t.Fatalf("flag-set bucket changed: %v", err)
	}
	// Nor is an access key set over the credentials the flags give.
	id, sec := "AKIAWEB", testSecret
	if _, err := b.candidate(map[string]*string{keyAccessKeyID: &id, keySecretKey: &sec}, sess); err == nil || !strings.Contains(err.Error(), "backup-s3-credentials-dir") {
		t.Fatalf("access key over flag credentials: %v", err)
	}
	for _, r := range b.rows(nil, nil, false) {
		if (r.Key == "backup-s3-bucket" || r.Key == keyAccessKeyID) && !r.DeploymentSet {
			t.Fatalf("row %s not marked deploymentSet", r.Key)
		}
	}
	// A web value stored before that rule still wins, and can be removed.
	if _, err := sup.st.Update(func(f *settings.File) error { f.Values["backup-s3-bucket"] = web; return nil }); err != nil {
		t.Fatal(err)
	}
	c, err := b.candidate(map[string]*string{"backup-s3-bucket": nil}, sess)
	if err != nil {
		t.Fatal(err)
	}
	if c.ncfg.ObjectBackup.Bucket != "flag-bucket" {
		t.Fatalf("removed web value: %q", c.ncfg.ObjectBackup.Bucket)
	}
	// The flags' credentials are used until a key is stored, which then wins.
	p, err := objProvider(c.ncfg.ObjectBackup, b.creds, nil)
	if err != nil || p.Kind() != "files" {
		t.Fatalf("provider %v %v", p, err)
	}
	if err := b.creds.save(webCreds{AccessKeyID: "AKIAWEB", Secret: testSecret, Updated: time.Now()}); err != nil {
		t.Fatal(err)
	}
	p, _ = objProvider(c.ncfg.ObjectBackup, b.creds, nil)
	got, err := p.Retrieve(context.Background())
	if err != nil || got.AccessKeyID != "AKIAWEB" || got.SecretAccessKey != testSecret {
		t.Fatalf("stored key does not win: %v", err)
	}
	// Under another key the stored secret does not open: the runs fail with
	// the reason instead of the start.
	other := newCredsStore(users, append([]byte{1}, key[1:]...))
	p, err = objProvider(c.ncfg.ObjectBackup, other, slogDiscard())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Retrieve(context.Background()); err == nil || !strings.Contains(err.Error(), "Admin > Backup") {
		t.Fatalf("unreadable key: %v", err)
	}
}

// In a cluster the section is read-only: the values with source helm, no
// secret, a values snippet; a save or a test is refused.
func TestBackupSettingsManaged(t *testing.T) {
	dir := t.TempDir()
	pub := agePublic(t)
	args := []string{"--kubeconfig=/unused", "--external-url=https://k9w.example.com", "--users-file=" + filepath.Join(dir, "users.json"), "--backup-s3-bucket=helm-bucket", "--backup-s3-endpoint=https://s3.example.com",
		"--backup-recipients=" + pub, "--backup-s3-credentials-dir=" + dir}
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	b := &backupSettingsAPI{cfg: cfg, now: time.Now, managed: true, started: time.Now()}
	sess := auth.Session{Username: "root", Groups: []string{"k9w:super-admin"}}
	w := httptest.NewRecorder()
	if err := b.get(w, httptest.NewRequest(http.MethodGet, backupSettingsPath, nil), sess); err != nil {
		t.Fatal(err)
	}
	r := resp{status: w.Code, body: w.Body.Bytes()}
	m := r.json()
	if m["readOnly"] != true || !strings.Contains(m["helm"].(string), `bucket: "helm-bucket"`) || !strings.Contains(m["helm"].(string), "existingSecret") ||
		!strings.Contains(m["helm"].(string), "stsTo") || !strings.Contains(m["helm"].(string), pub) {
		t.Fatalf("managed GET: %s", r.body)
	}
	if s := rowOf(t, r, "backup-s3-bucket"); s["source"] != "helm" {
		t.Fatalf("bucket source: %v", s)
	}
	if s := rowOf(t, r, keySecretKey); s["set"] != true || s["value"] != "" || !strings.Contains(s["note"].(string), "existingSecret") {
		t.Fatalf("secret row: %v", s)
	}
	for _, h := range []func(http.ResponseWriter, *http.Request, auth.Session) error{b.put, b.test} {
		err := h(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, backupSettingsPath, strings.NewReader(`{"values":{"backup-s3-bucket":"x"}}`)), sess)
		if ae, ok := err.(*auth.Error); !ok || ae.Status != 409 || ae.Code != "settings_managed" {
			t.Fatalf("managed write: %v", err)
		}
	}
}
