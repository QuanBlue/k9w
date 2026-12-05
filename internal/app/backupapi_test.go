package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	backupPass   = "correct horse battery staple"
	backupPath   = "/api/admin/backup"
	exportPath   = backupPath + "/export"
	previewPath  = backupPath + "/preview"
	restorePath  = backupPath + "/restore"
	wrongBackupP = "not the passphrase at all!"
)

// newBackupEnv is a test app whose Backup section works on its own user and
// key stores (local mode) and waits for no replica.
func newBackupEnv(t *testing.T, maxUpload int64) (*env, *backup.Env) {
	t.Helper()
	var benv *backup.Env
	e := newEnvDeps(t, "", func(d *Deps) {
		benv = &backup.Env{Mode: backup.ModeLocal, Dir: t.TempDir(), Backends: map[string]store.Backend{
			backup.PartUsers: d.UsersBackend, backup.PartKeys: d.KeysBackend,
			backup.PartAI: store.NewMemoryBackend(), backup.PartClusters: store.NewMemoryBackend(),
		}}
		d.BackupEnv = func() (*backup.Env, error) { return benv, nil }
		d.BackupSettle = time.Millisecond
		d.BackupMaxUpload = maxUpload
		// The server would pause (503) once it saw the restore: these tests
		// look at the answers after it; the pause has its own tests.
		d.RestorePoll = time.Hour
	})
	return e, benv
}

// stepUp makes a new two-factor verification (in a new 30 s window, since a
// code is used once).
func (c *client) stepUp() {
	c.e.t.Helper()
	c.e.clock.Advance(31 * time.Second)
	if r := c.post("/api/auth/stepup", `{"code":"`+c.e.code(c.totp)+`"}`); r.status != 200 {
		c.e.t.Fatalf("stepup: %d %s", r.status, r.body)
	}
	if r := c.me(); r.status != 200 {
		c.e.t.Fatalf("me: %d %s", r.status, r.body)
	}
}

// upload posts a multipart body with the given fields, in order.
func (c *client) upload(path string, fields ...[2]string) resp {
	c.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range fields {
		var w io.Writer
		var err error
		if f[0] == "file" {
			w, err = mw.CreateFormFile("file", "k9w-backup.k9wb")
		} else {
			w, err = mw.CreateFormField(f[0])
		}
		if err != nil {
			c.e.t.Fatal(err)
		}
		_, _ = io.WriteString(w, f[1])
	}
	_ = mw.Close()
	return c.do(http.MethodPost, path, buf.String(), "Content-Type", mw.FormDataContentType())
}

func (c *client) exportBackup(conv bool) resp {
	b, _ := json.Marshal(map[string]any{"passphrase": backupPass, "conversations": conv})
	return c.post(exportPath, string(b))
}

// The admin chooses whether the stored conversations go into an export: left
// out unless asked for, enforced by the server, recorded in the manifest and
// in the audit line; the preview of a backup without them says the current
// ones are deleted.
func TestBackupExportConversationsChoice(t *testing.T) {
	e, _ := newBackupEnv(t, 0)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()

	manifest := func(r resp) backup.Manifest {
		t.Helper()
		if r.status != 200 {
			t.Fatalf("export %d %.200s", r.status, r.body)
		}
		b, err := backup.Open(bytes.NewReader(r.body), mustPass(t, backupPass))
		if err != nil {
			t.Fatal(err)
		}
		return b.Manifest
	}
	lastExport := func() string {
		t.Helper()
		var last string
		for _, l := range strings.Split(e.audit.String(), "\n") {
			if strings.Contains(l, `"action":"backup_export"`) {
				last = l
			}
		}
		return last
	}

	// No choice in the request: left out.
	file := root.post(exportPath, `{"passphrase":"`+backupPass+`"}`)
	if manifest(file).Conversations {
		t.Fatal("conversations included without being asked for")
	}
	if l := lastExport(); !strings.Contains(l, "conversations=excluded") {
		t.Fatalf("audit %s", l)
	}
	if manifest(root.exportBackup(false)).Conversations || !strings.Contains(lastExport(), "conversations=excluded") {
		t.Fatalf("false: %s", lastExport())
	}
	if !manifest(root.exportBackup(true)).Conversations || !strings.Contains(lastExport(), "conversations=included") {
		t.Fatalf("true: %s", lastExport())
	}

	r := root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file.body)})
	var pv struct {
		Preview struct {
			NoConversations bool     `json:"noConversations"`
			Warnings        []string `json:"warnings"`
		}
	}
	if err := json.Unmarshal(r.body, &pv); err != nil || r.status != 200 {
		t.Fatalf("preview %d %s", r.status, r.body)
	}
	if !pv.Preview.NoConversations || !slices.Contains(pv.Preview.Warnings, "Stored AI conversations: not in this backup; the current ones will be deleted.") {
		t.Fatalf("preview %s", r.body)
	}
}

func countUsers(t *testing.T, b store.Backend) []string {
	t.Helper()
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, raw := range snap.Data {
		var u struct {
			Username string `json:"username"`
		}
		if json.Unmarshal(raw, &u) == nil && u.Username != "" {
			names = append(names, u.Username)
		}
	}
	return names
}

func TestBackupAPIAccess(t *testing.T) {
	e, _ := newBackupEnv(t, 0)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root := e.client()
	root.enroll("root")
	bob := e.client()
	bob.enroll("bob")

	// Only admins.
	expect(t, bob.do("GET", backupPath, ""), 403, "admin_required")
	expect(t, bob.exportBackup(true), 403, "admin_required")
	expect(t, bob.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", "x"}), 403, "admin_required")
	expect(t, bob.post(restorePath, `{"token":"x","confirm":"restore"}`), 403, "admin_required")
	expect(t, e.client().do("GET", backupPath, ""), 401, "unauthenticated")

	r := root.do("GET", backupPath, "")
	v := r.json()
	if r.status != 200 || v["mode"] != "local" || v["confirm"] != "restore" || v["maxUpload"] != float64(maxBackupUpload) {
		t.Fatalf("info %d %s", r.status, r.body)
	}

	// CSRF and Origin.
	expect(t, root.post(exportPath, `{"passphrase":"`+backupPass+`"}`, auth.CSRFHeader, ""), 403, "csrf_failed")
	expect(t, root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", "x"}), 400, "not_a_backup")
	expect(t, root.do("POST", previewPath, "{}"), 415, "unsupported_media_type")

	// A step-up older than 5 minutes is refused, for every write.
	e.clock.Advance(6 * time.Minute)
	root.me()
	expect(t, root.exportBackup(true), 401, "stepup_required")
	expect(t, root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", "x"}), 401, "stepup_required")
	expect(t, root.post(restorePath, `{"token":"x","confirm":"restore"}`), 401, "stepup_required")
	root.stepUp()

	// The passphrase rules.
	expect(t, root.post(exportPath, `{"passphrase":"short"}`), 400, "weak_passphrase")
	expect(t, root.post(exportPath, `{"passphrase":"`+backupPass+`","surprise":1}`), 400, "bad_request")
	if strings.Contains(e.audit.String(), "short") {
		t.Fatal("a passphrase in the audit log")
	}
}

func TestBackupExportImportRestore(t *testing.T) {
	e, benv := newBackupEnv(t, 0)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()

	// Export: a download named k9w-backup-<time>.k9wb, audited with its hash.
	r := root.exportBackup(true)
	if r.status != 200 || r.header.Get("Content-Type") != "application/octet-stream" || !strings.Contains(r.header.Get("Content-Disposition"), `filename="k9w-backup-`) || !strings.HasSuffix(r.header.Get("Content-Disposition"), `.k9wb"`) {
		t.Fatalf("export %d %v %.200s", r.status, r.header, r.body)
	}
	file := r.body
	sum := sha256.Sum256(file)
	if !strings.Contains(e.audit.String(), `"action":"backup_export"`) || !strings.Contains(e.audit.String(), "sha256="+hex.EncodeToString(sum[:])) {
		t.Fatalf("no backup_export with the file's hash in:\n%s", e.audit.String())
	}
	if _, err := backup.Open(bytes.NewReader(file), mustPass(t, backupPass)); err != nil {
		t.Fatalf("the export does not open: %v", err)
	}

	// A change after the export: a new account.
	e.addUser("carol", "k9w:viewer")

	// Wrong passphrase, field order, garbage: refused and audited, nothing kept.
	expect(t, root.upload(previewPath, [2]string{"passphrase", wrongBackupP}, [2]string{"file", string(file)}), 400, "wrong_passphrase")
	expect(t, root.upload(previewPath, [2]string{"file", string(file)}, [2]string{"passphrase", backupPass}), 400, "bad_request")
	expect(t, root.upload(previewPath, [2]string{"passphrase", "short"}, [2]string{"file", string(file)}), 400, "weak_passphrase")
	expect(t, root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file[:len(file)-20])}), 400, "backup_damaged")
	if !strings.Contains(e.audit.String(), `"action":"backup_preview"`) || !strings.Contains(e.audit.String(), "reason=wrong_passphrase") {
		t.Fatalf("no refused backup_preview in:\n%s", e.audit.String())
	}

	// Five backup operations this minute (the export and four uploads, the
	// refused ones too): the next one waits.
	expect(t, root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file)}), 429, "rate_limited")
	e.clock.Advance(61 * time.Second)
	root.stepUp()

	// The preview: the backup has root, the installation root and carol.
	r = root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file)})
	var pv struct {
		Token   string `json:"token"`
		File    struct{ SHA256 string }
		Preview struct {
			Backup, Current struct{ Users, Admins int }
			Confirm         string
			Warnings        []string
		}
	}
	if err := json.Unmarshal(r.body, &pv); err != nil || r.status != 200 || pv.Token == "" {
		t.Fatalf("preview %d %s", r.status, r.body)
	}
	if pv.Preview.Backup.Users != 1 || pv.Preview.Current.Users != 2 || pv.Preview.Confirm != "restore" || pv.File.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("preview %s", r.body)
	}
	if got := countUsers(t, benv.Backends[backup.PartUsers]); len(got) != 2 {
		t.Fatalf("the preview wrote: %v", got)
	}
	if v := root.do("GET", backupPath, "").json(); v["pending"] == nil {
		t.Fatal("info does not show the pending restore")
	}

	// Bound to this login: another login of the same admin cannot use it.
	other := e.client()
	if r := other.login("root", testPassword); r.status != 200 {
		t.Fatalf("login %d %s", r.status, r.body)
	}
	e.clock.Advance(31 * time.Second)
	other.post("/api/auth/totp", `{"code":"`+e.code(root.totp)+`"}`)
	other.me()
	other.totp = root.totp
	other.stepUp()
	expect(t, other.post(restorePath, `{"token":"`+pv.Token+`","confirm":"restore"}`), 404, "preview_gone")

	// The confirmation needs a step-up made after the preview, and the word.
	expect(t, root.post(restorePath, `{"token":"`+pv.Token+`","confirm":"restore"}`), 401, "stepup_required")
	root.stepUp()
	expect(t, root.post(restorePath, `{"token":"`+pv.Token+`","confirm":"nope"}`), 400, "confirm_mismatch")

	r = root.post(restorePath, `{"token":"`+pv.Token+`","confirm":"restore"}`)
	if r.status != 200 || r.header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("restore %d %s", r.status, r.body)
	}
	// No proxy may hold the safety backup back, nor keep a copy.
	if r.header.Get("X-Accel-Buffering") != "no" || r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("restore headers %v", r.header)
	}
	safety, done := readRestoreStream(t, r.body)
	if done["done"] == nil {
		t.Fatalf("restore did not finish: %v", done)
	}
	// The safety backup holds the state before the restore: two accounts.
	sb, err := backup.Open(bytes.NewReader(safety), mustPass(t, backupPass))
	if err != nil {
		t.Fatalf("the safety backup does not open: %v", err)
	}
	if sb.Manifest.Counts.Users != 2 {
		t.Fatalf("safety backup holds %d users", sb.Manifest.Counts.Users)
	}
	if got := countUsers(t, benv.Backends[backup.PartUsers]); len(got) != 1 || got[0] != "root" {
		t.Fatalf("after the restore: %v", got)
	}
	al := e.audit.String()
	if !strings.Contains(al, `"action":"backup_restore"`) || !strings.Contains(al, `"outcome":"success"`) {
		t.Fatalf("no backup_restore in:\n%s", al)
	}
	if strings.Contains(al, backupPass) || strings.Contains(al, wrongBackupP) {
		t.Fatal("a passphrase in the audit log")
	}

	// Single use.
	expect(t, root.post(restorePath, `{"token":"`+pv.Token+`","confirm":"restore"}`), 404, "preview_gone")

	// Everyone is signed out (the epoch went up).
	e.expire()
	if r := root.me(); r.status != 401 {
		t.Fatalf("the session survived the restore: %d %s", r.status, r.body)
	}
}

func TestBackupPreviewExpiresAndIsCancelled(t *testing.T) {
	e, _ := newBackupEnv(t, 0)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()
	file := root.exportBackup(false).body
	tok := func() string {
		r := root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file)})
		if r.status != 200 {
			t.Fatalf("preview %d %s", r.status, r.body)
		}
		return r.json()["token"].(string)
	}
	t1 := tok()
	// A new upload replaces the login's previous one.
	t2 := tok()
	expect(t, root.do("DELETE", previewPath+"/"+t1, ""), 404, "preview_gone")
	expect(t, root.do("DELETE", previewPath+"/"+t2, ""), 204, "")
	expect(t, root.do("DELETE", previewPath+"/"+t2, ""), 404, "preview_gone")

	// Expired after 10 minutes.
	t3 := tok()
	e.clock.Advance(backupPreviewTTL + time.Second)
	root.stepUp()
	expect(t, root.post(restorePath, `{"token":"`+t3+`","confirm":"restore"}`), 404, "preview_gone")
}

// churning changes its data on every load, like replicas that keep writing.
type churning struct {
	*store.MemoryBackend
	n atomic.Int64
}

func (c *churning) Load(ctx context.Context) (store.Snapshot, error) {
	s, _ := c.MemoryBackend.Load(ctx)
	d := maps.Clone(s.Data)
	if d == nil {
		d = map[string][]byte{}
	}
	d["tick"] = []byte(strconv.FormatInt(c.n.Add(1), 10))
	_ = c.MemoryBackend.Save(ctx, s, d)
	return c.MemoryBackend.Load(ctx)
}

// "Try again later" is one status for the backup routes: an export that finds
// the state changing says 429 backup_busy with Retry-After, like the refusal
// of a busy process (it was a 409).
func TestBackupExportStateChangingIs429(t *testing.T) {
	e, benv := newBackupEnv(t, 0)
	benv.Backends[backup.PartAI] = &churning{MemoryBackend: store.NewMemoryBackend()}
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()
	r := root.exportBackup(false)
	expect(t, r, http.StatusTooManyRequests, "backup_busy")
	if r.header.Get("Retry-After") == "" {
		t.Fatalf("no Retry-After: %v", r.header)
	}
}

// One checked backup per process, reserved before the upload is read: a
// second administrator is refused without a decryption, and the refusals do
// not spend their uploads of the minute.
func TestBackupOnePreviewPerProcess(t *testing.T) {
	e, _ := newBackupEnv(t, 0)
	e.addUser("root", "k9w:super-admin")
	e.addUser("ann", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()
	ann := e.client()
	ann.enroll("ann")
	ann.stepUp()
	file := root.exportBackup(false).body
	r := root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file)})
	if r.status != 200 {
		t.Fatalf("preview %d %s", r.status, r.body)
	}
	tok := r.json()["token"].(string)
	before := strings.Count(e.audit.String(), `"action":"backup_preview"`)
	for range backupPreviewsPerMinute + 1 {
		expect(t, ann.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file)}), 429, "backup_busy")
	}
	if n := strings.Count(e.audit.String(), `"action":"backup_preview"`); n != before {
		t.Fatalf("a refused upload was decrypted: %d backup_preview lines, want %d", n, before)
	}
	expect(t, root.do("DELETE", previewPath+"/"+tok, ""), 204, "")
	// The refusals spent nothing: ann still has every upload of the minute.
	for range backupPreviewsPerMinute {
		if r := ann.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file)}); r.status != 200 {
			t.Fatalf("ann's preview %d %s", r.status, r.body)
		}
	}
}

func TestBackupUploadLimit(t *testing.T) {
	e, _ := newBackupEnv(t, 2048)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()
	file := root.exportBackup(true).body
	if len(file) <= 2048 {
		t.Fatalf("the test needs a backup above the limit, got %d bytes", len(file))
	}
	expect(t, root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file)}), 413, "backup_too_large")
	// Far above it: the body limit itself.
	big := strings.Repeat("x", 200<<10)
	expect(t, root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", big}), 413, "backup_too_large")
	if !strings.Contains(e.audit.String(), "reason=backup_too_large") {
		t.Fatalf("no refusal in the audit log:\n%s", e.audit.String())
	}
}

// A backup above the server's generic 1 MiB body limit, with the upload
// limit at its default (64 MiB), goes through the whole server: the upload
// route bounds its body itself (run-3 hardening: it answered 413
// body_too_large). A fresh state, as in the e2e suite, exports a few KiB.
func TestBackupUploadAboveOneMiB(t *testing.T) {
	e, benv := newBackupEnv(t, 0)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()
	if small := root.exportBackup(true).body; len(small) > 64<<10 {
		t.Fatalf("a fresh state exports %d bytes", len(small))
	}
	// Reference values of 1.5 MiB (a comment): kept as they are in the file.
	pad := make([]byte, 768<<10)
	_, _ = rand.Read(pad)
	benv.Values = []byte("# " + hex.EncodeToString(pad) + "\n")
	file := root.exportBackup(true).body
	if len(file) <= 1<<20 {
		t.Fatalf("the test needs a backup above 1 MiB, got %d bytes", len(file))
	}
	r := root.upload(previewPath, [2]string{"passphrase", backupPass}, [2]string{"file", string(file)})
	if r.status != 200 || r.json()["token"] == nil {
		t.Fatalf("preview of %d bytes: %d %.300s", len(file), r.status, r.body)
	}
	// Its own limit still applies: TestBackupUploadLimit.
}

func TestBackupRestoreHoldsTheReload(t *testing.T) {
	kb := store.NewMemoryBackend()
	ctx := context.Background()
	snap, _ := kb.Load(ctx)
	if err := kb.Save(ctx, snap, map[string][]byte{store.KeyRestoreID: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	reloads := make(chan string, 4)
	w := &restoreWatch{b: kb, id: "old", reload: func(r string) { reloads <- r }, log: slog.New(slog.DiscardHandler), now: time.Now}
	release := w.hold()
	w.check(ctx)
	if len(reloads) != 0 {
		t.Fatal("reloaded while a restore of this server answers")
	}
	// Meanwhile this generation has the replaced keys: it answers 503.
	if !w.Paused() {
		t.Fatal("serving with the replaced state while the reload waits")
	}
	release()
	release()
	if len(reloads) != 1 {
		t.Fatalf("%d reloads after the release", len(reloads))
	}
	// Not held: at once.
	w2 := &restoreWatch{b: kb, id: "old", reload: func(r string) { reloads <- r }, log: slog.New(slog.DiscardHandler), now: time.Now}
	w2.check(ctx)
	if len(reloads) != 2 {
		t.Fatal("no reload")
	}
}

func mustPass(t *testing.T, p string) *backup.Passphrase {
	t.Helper()
	pp, err := backup.NewPassphrase(p)
	if err != nil {
		t.Fatal(err)
	}
	return pp
}

// readRestoreStream reads the JSON lines of a restore: the safety backup and
// the last line.
func readRestoreStream(t *testing.T, body []byte) ([]byte, map[string]any) {
	t.Helper()
	var safety []byte
	var last map[string]any
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
	started, safetyDone := false, false
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		switch {
		case m["start"] != nil:
			started = true
		case m["safety"] != nil:
			if safetyDone {
				t.Fatal("safety bytes after safetyDone")
			}
			b, err := base64.StdEncoding.DecodeString(m["safety"].(string))
			if err != nil {
				t.Fatal(err)
			}
			safety = append(safety, b...)
		case m["safetyDone"] != nil:
			// The browser saves the file here, before anything is written.
			d := m["safetyDone"].(map[string]any)
			sum := sha256.Sum256(safety)
			if d["sha256"] != hex.EncodeToString(sum[:]) || int(d["size"].(float64)) != len(safety) {
				t.Fatalf("safetyDone %v does not match the %d bytes sent", d, len(safety))
			}
			safetyDone = true
		default:
			last = m
		}
	}
	if !started {
		t.Fatal("no start line")
	}
	if len(safety) > 0 && !safetyDone {
		t.Fatal("no safetyDone line after the safety backup")
	}
	return safety, last
}

// One import step at a time in a process: a restore and a decryption take the
// same slot, and neither waits for it.
func TestBackupOneImportAtATime(t *testing.T) {
	b := &backupAPI{busy: make(chan struct{}, 1)}
	release, err := b.enter()
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.enter()
	var ae *auth.Error
	if !errors.As(err, &ae) || ae.Status != http.StatusTooManyRequests || ae.Code != "backup_busy" {
		t.Fatalf("second enter: %v", err)
	}
	release()
	release2, err := b.enter()
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	release2()
}

// The slot is the account's, not the login's: a person who signed in again
// replaces their own pending preview; another account is still refused
// (state-5).
func TestPreviewSlotBelongsToTheAccount(t *testing.T) {
	b := newBackupAPI(&backupAPI{now: time.Now})
	b.pending["old"] = &pendingRestore{user: "root", login: "gone", expires: time.Now().Add(time.Minute)}
	var ae *auth.Error
	if err := b.reserveLocked("ann"); !errors.As(err, &ae) || ae.Code != "backup_busy" {
		t.Fatalf("another account: %v", err)
	}
	if err := b.reserveLocked("root"); err != nil || len(b.pending) != 0 {
		t.Fatalf("own preview: %v, %d pending", err, len(b.pending))
	}
}
