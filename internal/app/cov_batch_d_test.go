package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/objbackup"
	"github.com/QuanBlue/k9w/internal/objstore"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
)

// failAfterNWriter fails Write after n successful calls.
type failAfterNWriter struct {
	httptest.ResponseRecorder
	left int
	err  error
}

func (w *failAfterNWriter) Write(p []byte) (int, error) {
	if w.left <= 0 {
		return 0, w.err
	}
	w.left--
	return w.ResponseRecorder.Write(p)
}

func makeTestBackupBytes(t *testing.T, env *backup.Env, pass string) ([]byte, *backup.Bundle, *backup.Passphrase) {
	t.Helper()
	p, err := backup.NewExportPassphrase(pass)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := backup.Export(context.Background(), env, &buf, backup.ExportOptions{Version: "test", Now: time.Now}, p); err != nil {
		t.Fatal(err)
	}
	b, err := backup.Open(bytes.NewReader(buf.Bytes()), p)
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), b, p
}

func makeTestBackupEnv(t *testing.T) *backup.Env {
	t.Helper()
	ctx := context.Background()
	ub, kb := store.NewMemoryBackend(), store.NewMemoryBackend()
	if _, err := store.LoadOrCreateKeys(ctx, kb); err != nil {
		t.Fatal(err)
	}
	us := store.NewUserStore(ub)
	if err := us.Create(ctx, store.User{Username: "alice", Groups: []string{auth.AdminGroup}}); err != nil {
		t.Fatal(err)
	}
	return &backup.Env{
		Mode: backup.ModeLocal, Dir: t.TempDir(), ExternalURL: "http://127.0.0.1:18080",
		Backends: map[string]store.Backend{
			backup.PartUsers:    ub,
			backup.PartKeys:     kb,
			backup.PartAI:       store.NewMemoryBackend(),
			backup.PartClusters: store.NewMemoryBackend(),
		},
	}
}

func multipartUpload(t *testing.T, fields [][3]string) (*http.Request, error) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range fields {
		var w io.Writer
		var err error
		if f[1] != "" {
			w, err = mw.CreateFormFile(f[0], f[1])
		} else {
			w, err = mw.CreateFormField(f[0])
		}
		if err != nil {
			return nil, err
		}
		_, _ = io.WriteString(w, f[2])
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/backup/preview", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req, nil
}

func TestBackupAPIRemainingBranches(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	e := newClusterEnv(t)
	superSess := auth.Session{Username: "root", Groups: []string{auth.AdminGroup}, StepUpValidUntil: time.Now().Add(time.Hour)}
	nonSuperSess := auth.Session{Username: "bob", Groups: []string{"k9w:editor"}}
	passStr := "correct-horse-battery-staple-1234"

	// fileLabel: control chars (360), >128 chars (363), "." / "" -> "backup" (370).
	if got := fileLabel("a\x01b.k9wb"); got != "ab.k9wb" {
		t.Fatalf("fileLabel ctrl = %q", got)
	}
	if got := fileLabel(strings.Repeat("x", 150)); len(got) != 128 {
		t.Fatalf("fileLabel len = %d", len(got))
	}
	if got := fileLabel(".\x00"); got != "backup" {
		t.Fatalf("fileLabel dot = %q", got)
	}

	// sizeText KiB branch (858).
	if got := sizeText(2048); got != "2 KiB" {
		t.Fatalf("sizeText(2048) = %q", got)
	}

	// openError: ErrNewFormat (384) and generic error (390).
	if ae := openError(backup.ErrNewFormat, 1<<20); ae.Code != "backup_newer" {
		t.Fatalf("openError ErrNewFormat = %+v", ae)
	}
	if ae := openError(errors.New("bad json"), 1<<20); ae.Code != "backup_invalid" {
		t.Fatalf("openError generic = %+v", ae)
	}

	// countReader: underlying reader returning *http.MaxBytesError sets over=true (504).
	cr := &countReader{r: errReader{&http.MaxBytesError{Limit: 10}}, max: 100}
	_, _ = cr.Read(make([]byte, 4))
	if !cr.over {
		t.Fatal("expected countReader.over=true on MaxBytesError")
	}

	// restoreStream.line when s.err != nil (616), safetyWriter.Write error (641),
	// safetySink.Close with valid file (677-678) and closed file Sync error (680-685).
	rsErr := &restoreStream{err: errors.New("broken stream")}
	if err := rsErr.line(map[string]string{"a": "b"}); err == nil {
		t.Fatal("expected restoreStream cached err")
	}
	if _, err := (safetyWriter{rsErr}).Write([]byte("hi")); err == nil {
		t.Fatal("expected safetyWriter error")
	}
	sf1, err := os.CreateTemp(t.TempDir(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	sinkOK := &safetySink{w: io.Discard, h: hashWriter{sum: sha256.New()}, f: sf1, s: &restoreStream{w: httptest.NewRecorder(), rc: http.NewResponseController(httptest.NewRecorder())}, name: "s1"}
	if err := sinkOK.Close(); err != nil {
		t.Fatalf("safetySink Close ok: %v", err)
	}
	sf2, err := os.CreateTemp(t.TempDir(), "s2")
	if err != nil {
		t.Fatal(err)
	}
	_ = sf2.Close() // closed so Sync fails
	sinkBad := &safetySink{w: io.Discard, h: hashWriter{sum: sha256.New()}, f: sf2, s: rsErr, name: "s2"}
	if err := sinkBad.Close(); err == nil {
		t.Fatal("expected safetySink Close Sync error")
	}

	// installation() error propagated via info (207), export (315), preview (415).
	bEnvErr := newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return nil, errors.New("env broken") },
	})
	if err := bEnvErr.info(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), superSess); err == nil {
		t.Fatal("expected info env error")
	}
	if err := bEnvErr.export(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"passphrase":"`+passStr+`"}`)), superSess); err == nil {
		t.Fatal("expected export env error")
	}
	if err := bEnvErr.preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), superSess); err == nil {
		t.Fatal("expected preview env error")
	}

	// clusterAdmin refusals (188-189, 303, 398, 694).
	env := makeTestBackupEnv(t)
	b := newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return env, nil },
		hold:  func() func() { return func() {} }, settle: time.Millisecond,
	})
	if err := b.export(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), nonSuperSess); err != errBackupClusterAdmin {
		t.Fatalf("export non-super = %v", err)
	}
	if err := b.preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), nonSuperSess); err != errBackupClusterAdmin {
		t.Fatalf("preview non-super = %v", err)
	}
	if err := b.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), nonSuperSess); err != errBackupClusterAdmin {
		t.Fatalf("restore non-super = %v", err)
	}

	// info() in ModeCluster with an active restoreLock (172, 215, 224).
	lockedEnv := makeTestBackupEnv(t)
	lockedEnv.Mode = backup.ModeCluster
	lockedEnv.Namespace = "k9w-ns"
	kSnap, _ := lockedEnv.Backends[backup.PartKeys].Load(ctx)
	kSnap.Data[store.KeyRestoreLock] = []byte(`{"id":"lock-1","at":"` + time.Now().UTC().Format(time.RFC3339) + `","by":"admin","ttlSeconds":600}`)
	_ = lockedEnv.Backends[backup.PartKeys].Save(ctx, kSnap, kSnap.Data)
	bCluster := newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return lockedEnv, nil },
	})
	recInfo := httptest.NewRecorder()
	if err := bCluster.info(recInfo, httptest.NewRequest(http.MethodGet, "/", nil), superSess); err != nil {
		t.Fatalf("cluster info: %v", err)
	}
	if !strings.Contains(recInfo.Body.String(), `"namespace":"k9w-ns"`) || !strings.Contains(recInfo.Body.String(), `"restoreLock"`) {
		t.Fatalf("cluster info body = %s", recInfo.Body.String())
	}
	if bCluster.envName() != "k9w-ns" {
		t.Fatalf("envName = %q", bCluster.envName())
	}

	// export(): busy (319), rate-limited (323), fail before started (349-350), fail after started (342-343).
	b.busy <- struct{}{}
	if err := b.export(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"passphrase":"`+passStr+`"}`)), superSess); err == nil {
		t.Fatal("expected export busy")
	}
	<-b.busy

	bRate := newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return env, nil },
	})
	for range backupPreviewsPerMinute {
		_, _ = bRate.limit.allow(superSess.Username, bRate.now())
	}
	if err := bRate.export(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"passphrase":"`+passStr+`"}`)), superSess); err == nil {
		t.Fatal("expected export rate limit")
	}

	badEnv := &backup.Env{Mode: backup.ModeLocal, Backends: map[string]store.Backend{backup.PartUsers: failingBackend{loadErr: errors.New("disk dead")}, backup.PartKeys: store.NewMemoryBackend()}}
	bFailExp := newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return badEnv, nil },
	})
	if err := bFailExp.export(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"passphrase":"`+passStr+`"}`)), superSess); err == nil {
		t.Fatal("expected export failure before started")
	}

	// export fails AFTER first write -> panic(http.ErrAbortHandler) (342-343).
	func() {
		defer func() {
			r := recover()
			if r != http.ErrAbortHandler {
				t.Fatalf("expected ErrAbortHandler panic, got %v", r)
			}
		}()
		fw := &failAfterNWriter{ResponseRecorder: *httptest.NewRecorder(), left: 1, err: errors.New("conn reset")}
		_ = b.export(fw, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"passphrase":"`+passStr+`"}`)), superSess)
	}()

	// preview(): busy (402), non-multipart (429), read error on pass (437), pass too long (440),
	// missing file part (449-453), MaxBytesError on NextPart (450-452), extra 3rd part (465), MakePreview failure (469-471).
	b.busy <- struct{}{}
	if err := b.preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), superSess); err == nil {
		t.Fatal("expected preview busy")
	}
	<-b.busy

	// Refresh rate limit with a fresh backupAPI for preview tests.
	newPrevAPI := func(eFn func() (*backup.Env, error)) *backupAPI {
		return newBackupAPI(&backupAPI{svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, envFn: eFn})
	}
	if err := newPrevAPI(func() (*backup.Env, error) { return env, nil }).preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("plain")), superSess); err == nil {
		t.Fatal("expected non-multipart error")
	}
	// Passphrase field too long (440).
	reqLongPass, _ := multipartUpload(t, [][3]string{{"passphrase", "", strings.Repeat("a", maxBackupPassField+5)}})
	if err := newPrevAPI(func() (*backup.Env, error) { return env, nil }).preview(httptest.NewRecorder(), reqLongPass, superSess); err == nil {
		t.Fatal("expected passphrase too long")
	}
	// Missing file part (449-453).
	reqNoFile, _ := multipartUpload(t, [][3]string{{"passphrase", "", passStr}})
	if err := newPrevAPI(func() (*backup.Env, error) { return env, nil }).preview(httptest.NewRecorder(), reqNoFile, superSess); err == nil {
		t.Fatal("expected missing file part")
	}
	// MaxBytesError while reading passphrase part (437).
	reqMBPass, _ := multipartUpload(t, [][3]string{{"passphrase", "", strings.Repeat("p", 200)}})
	recMB := httptest.NewRecorder()
	reqMBPass.Body = http.MaxBytesReader(recMB, reqMBPass.Body, 120)
	if err := newPrevAPI(func() (*backup.Env, error) { return env, nil }).preview(recMB, reqMBPass, superSess); err == nil {
		t.Fatal("expected MaxBytesError on passphrase read")
	}
	// MaxBytesError on second NextPart (450-452).
	reqMBNext, _ := multipartUpload(t, [][3]string{{"passphrase", "", passStr}, {"file", "b.k9wb", strings.Repeat("z", 500)}})
	recMB2 := httptest.NewRecorder()
	// Cut off right after passphrase part header/body so NextPart for file hits MaxBytesError.
	reqMBNext.Body = http.MaxBytesReader(recMB2, reqMBNext.Body, int64(len(passStr)+150))
	if err := newPrevAPI(func() (*backup.Env, error) { return env, nil }).preview(recMB2, reqMBNext, superSess); err == nil {
		t.Fatal("expected MaxBytesError on file NextPart")
	}

	bkBytes, bkBundle, bkPass := makeTestBackupBytes(t, env, passStr)
	// Extra 3rd part after valid backup file (465).
	reqExtra, _ := multipartUpload(t, [][3]string{{"passphrase", "", passStr}, {"file", "b.k9wb", string(bkBytes)}, {"extra", "", "x"}})
	if err := newPrevAPI(func() (*backup.Env, error) { return env, nil }).preview(httptest.NewRecorder(), reqExtra, superSess); err == nil {
		t.Fatal("expected extra part error")
	}
	// MakePreview fails (469-471).
	reqBadPrev, _ := multipartUpload(t, [][3]string{{"passphrase", "", passStr}, {"file", "b.k9wb", string(bkBytes)}})
	if err := newPrevAPI(func() (*backup.Env, error) { return badEnv, nil }).preview(httptest.NewRecorder(), reqBadPrev, superSess); err == nil {
		t.Fatal("expected MakePreview failure")
	}

	// keep(): error when maxBackupPreviews already occupied by another user (542),
	// AND timer cleanup drops expired preview (549-554).
	origTimer := backupPreviewTimer
	backupPreviewTimer = 5 * time.Millisecond
	t.Cleanup(func() { backupPreviewTimer = origTimer })
	bKeep := newPrevAPI(func() (*backup.Env, error) { return env, nil })
	tok1, _, err := bKeep.keep(auth.Session{Username: "other", Groups: []string{auth.AdminGroup}}, bkBundle, bkPass)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := bKeep.keep(superSess, bkBundle, bkPass); err == nil {
		t.Fatal("expected keep reserveLocked error")
	}
	// Wait for the 5ms timer to drop tok1.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bKeep.mu.Lock()
		_, still := bKeep.pending[tok1]
		bKeep.mu.Unlock()
		if !still {
			break
		}
		time.Sleep(time.Millisecond)
	}
	backupPreviewTimer = origTimer

	// restore() branches: bad JSON (698), installation() err (710), busy (717),
	// preview dropped before lock (723-725), safetyDir ok (741-764) & bad dir (744, 785-786),
	// st.line start error removing safety file (751-755), ErrLocked (782-784), PartialError after start (789-803).
	if err := b.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{bad`)), superSess); err == nil {
		t.Fatal("expected restore decode error")
	}
	cAdm := adminClient(t, e)
	authReq := httptest.NewRequest(http.MethodGet, e.origin+"/", nil)
	authReq.AddCookie(&http.Cookie{Name: e.cookieName(), Value: cAdm.cookie})
	stepSess, err := e.app.Auth.Authenticate(authReq)
	if err != nil {
		t.Fatal(err)
	}
	makePending := func(api *backupAPI) string {
		tok, _, err := api.keep(stepSess, bkBundle, bkPass)
		if err != nil {
			t.Fatal(err)
		}
		// Ensure StepUpAt() is strictly after p.created.
		api.mu.Lock()
		api.pending[tok].created = time.Now().Add(-time.Hour)
		api.mu.Unlock()
		return tok
	}
	// installation() error in restore (710).
	tokEnvErr := makePending(bEnvErr)
	if err := bEnvErr.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"token":"`+tokEnvErr+`","confirm":"restore"}`)), stepSess); err == nil {
		t.Fatal("expected restore installation error")
	}
	// busy in restore (717).
	tokBusy := makePending(b)
	b.busy <- struct{}{}
	if err := b.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"token":"`+tokBusy+`","confirm":"restore"}`)), stepSess); err == nil {
		t.Fatal("expected restore busy error")
	}
	<-b.busy
	// preview concurrently dropped during envFn -> hits line 723-725.
	var bRace *backupAPI
	var tokRace string
	bRace = newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) {
			bRace.mu.Lock()
			delete(bRace.pending, tokRace)
			bRace.mu.Unlock()
			return env, nil
		},
		hold: func() func() { return func() {} }, settle: time.Millisecond,
	})
	tokRace = makePending(bRace)
	if err := bRace.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"token":"`+tokRace+`","confirm":"restore"}`)), stepSess); err == nil {
		t.Fatal("expected restore preview_gone race")
	}
	// safetyDir valid -> writes safety file on disk and succeeds (741-764).
	bSafe := newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return makeTestBackupEnv(t), nil },
		hold:  func() func() { return func() {} }, settle: time.Millisecond,
		safetyDir: t.TempDir(),
	})
	tokSafe := makePending(bSafe)
	recSafe := httptest.NewRecorder()
	if err := bSafe.restore(recSafe, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"token":"`+tokSafe+`","confirm":"restore"}`)), stepSess); err != nil {
		t.Fatalf("restore with safetyDir: %v", err)
	}
	if !strings.Contains(recSafe.Body.String(), `"done"`) {
		t.Fatalf("restore safe body = %s", recSafe.Body.String())
	}
	// safetyDir missing -> OpenFile fails before stream starts (744, 785-786).
	bBadSafe := newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return makeTestBackupEnv(t), nil },
		hold:  func() func() { return func() {} }, settle: time.Millisecond,
		safetyDir: filepath.Join(t.TempDir(), "no-such-dir"),
	})
	tokBadSafe := makePending(bBadSafe)
	if err := bBadSafe.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"token":"`+tokBadSafe+`","confirm":"restore"}`)), stepSess); err == nil {
		t.Fatal("expected restore bad safetyDir error")
	}
	// st.line({"start":...}) fails when safetyDir created file -> removes safetyPath (751-755).
	bStartFailDir := t.TempDir()
	bStartFail := newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return makeTestBackupEnv(t), nil },
		hold:  func() func() { return func() {} }, settle: time.Millisecond,
		safetyDir: bStartFailDir,
	})
	tokSF := makePending(bStartFail)
	fw0 := &failAfterNWriter{ResponseRecorder: *httptest.NewRecorder(), left: 0, err: errors.New("write failed")}
	_ = bStartFail.restore(fw0, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"token":"`+tokSF+`","confirm":"restore"}`)), stepSess)
	// Locked env -> ErrLocked before stream starts (782-784).
	bLocked := newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return lockedEnv, nil },
		hold:  func() func() { return func() {} }, settle: time.Millisecond,
	})
	tokLock := makePending(bLocked)
	if err := bLocked.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"token":"`+tokLock+`","confirm":"k9w-ns"}`)), stepSess); err == nil {
		t.Fatal("expected restore ErrLocked")
	}
	// PartialError after safety backup started (776, 789-803): users backend fails Save during Restore.
	partEnv := makeTestBackupEnv(t)
	partEnv.Backends[backup.PartUsers] = &seqBackend{inner: partEnv.Backends[backup.PartUsers], failSave: func() error { return errors.New("users write failed") }}
	bPart := newBackupAPI(&backupAPI{
		svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return partEnv, nil },
		hold:  func() func() { return func() {} }, settle: time.Millisecond,
		safetyDir: t.TempDir(),
	})
	tokPart := makePending(bPart)
	recPart := httptest.NewRecorder()
	if err := bPart.restore(recPart, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"token":"`+tokPart+`","confirm":"restore"}`)), stepSess); err != nil {
		t.Fatalf("partial restore returned err instead of ndjson failed line: %v", err)
	}
	if !strings.Contains(recPart.Body.String(), `"failed"`) {
		t.Fatalf("partial restore body = %s", recPart.Body.String())
	}

	// installationEnv (826-851): local, ModeInCluster (config err, ns err, ClusterEnv err, ok), ModeDev.
	extURL, _ := url.Parse("http://127.0.0.1:18080")
	if ie, err := installationEnv(&config.Config{Mode: config.ModeLocal, UsersFile: filepath.Join(t.TempDir(), "users.json"), ExternalURL: extURL}); err != nil || ie == nil {
		t.Fatalf("installationEnv local: %v %v", ie, err)
	}
	if _, err := installationEnv(&config.Config{Mode: config.ModeDev}); err == nil {
		t.Fatal("expected installationEnv dev error")
	}
	origIC := inClusterConfig
	origNS := inClusterNamespace
	t.Cleanup(func() { inClusterConfig = origIC; inClusterNamespace = origNS })
	inClusterConfig = func() (*rest.Config, error) { return nil, errors.New("no pod") }
	if _, err := installationEnv(&config.Config{Mode: config.ModeInCluster}); err == nil {
		t.Fatal("expected installationEnv config err")
	}
	inClusterConfig = func() (*rest.Config, error) { return &rest.Config{Host: "http://127.0.0.1:1"}, nil }
	inClusterNamespace = func() (string, error) { return "", errors.New("no ns") }
	if _, err := installationEnv(&config.Config{Mode: config.ModeInCluster}); err == nil {
		t.Fatal("expected installationEnv ns err")
	}
	inClusterNamespace = func() (string, error) { return "k9w", nil }
	if ie, err := installationEnv(&config.Config{Mode: config.ModeInCluster, ExternalURL: extURL}); err != nil || ie == nil {
		t.Fatalf("installationEnv cluster ok: %v %v", ie, err)
	}
	inClusterConfig = func() (*rest.Config, error) {
		return &rest.Config{Host: "https://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("bad-pem")}}, nil
	}
	if _, err := installationEnv(&config.Config{Mode: config.ModeInCluster, ExternalURL: extURL}); err == nil {
		t.Fatal("expected installationEnv ClusterEnv err")
	}
	inClusterConfig, inClusterNamespace = origIC, origNS
}

func TestObjBackupAndSettingsRemainingBranches(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	e := newClusterEnv(t)
	superSess := auth.Session{Username: "root", Groups: []string{auth.AdminGroup}, StepUpValidUntil: time.Now().Add(time.Hour)}
	nonSuperSess := auth.Session{Username: "bob", Groups: []string{"k9w:editor"}}
	extURL, _ := url.Parse("http://127.0.0.1:18080")

	id1, err := backup.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	rec1 := id1.Recipient().String()

	// objProvider with WebIdentity (182).
	if p, err := objProvider(config.ObjectBackup{RoleARN: "arn:aws:iam::1:role/r", WebIdentityTokenFile: "/tok", Region: "us-east-1"}, nil, log); err != nil || p == nil {
		t.Fatalf("objProvider WebIdentity: %v %v", p, err)
	}

	// newObjBackup validation errors + real client creation + state store branches + Slot cancel + IgnoredAWSRole.
	baseOC := config.ObjectBackup{
		Bucket: "bkt", Endpoint: "http://127.0.0.1:1", AllowHTTP: true, PathStyle: true, Region: "us-east-1",
		Schedule: "0 2 * * *", Recipients: rec1, CredentialsDir: t.TempDir(), Keep: 3, Catchup: time.Hour,
	}
	// Missing creds (89).
	ocNoCreds := baseOC
	ocNoCreds.CredentialsDir = ""
	if _, err := newObjBackup(&config.Config{ObjectBackup: ocNoCreds}, Deps{}, nil, audit.New(io.Discard), nil, make(chan struct{}, 1), log, time.Now, nil, nil); err == nil {
		t.Fatal("expected missing creds err")
	}
	// Bad cron (93).
	ocBadCron := baseOC
	ocBadCron.Schedule = "not a cron"
	if _, err := newObjBackup(&config.Config{ObjectBackup: ocBadCron}, Deps{}, nil, audit.New(io.Discard), nil, make(chan struct{}, 1), log, time.Now, nil, nil); err == nil {
		t.Fatal("expected bad cron err")
	}
	// Bad recipients (97) and empty recipients (100).
	ocBadRec := baseOC
	ocBadRec.Recipients = "not-age"
	if _, err := newObjBackup(&config.Config{ObjectBackup: ocBadRec}, Deps{}, nil, audit.New(io.Discard), nil, make(chan struct{}, 1), log, time.Now, nil, nil); err == nil {
		t.Fatal("expected bad recipients err")
	}
	ocEmptyRec := baseOC
	ocEmptyRec.Recipients = ""
	if _, err := newObjBackup(&config.Config{ObjectBackup: ocEmptyRec}, Deps{}, nil, audit.New(io.Discard), nil, make(chan struct{}, 1), log, time.Now, nil, nil); err == nil {
		t.Fatal("expected empty recipients err")
	}
	// newObjectClientWith error (111, 201) — bad CAFile.
	ocBadCA := baseOC
	ocBadCA.CAFile = filepath.Join(t.TempDir(), "missing.pem")
	if _, err := newObjBackup(&config.Config{ObjectBackup: ocBadCA}, Deps{}, store.NewMemoryBackend(), audit.New(io.Discard), nil, make(chan struct{}, 1), log, time.Now, nil, nil); err == nil {
		t.Fatal("expected newObjectClientWith error")
	}
	// No store for schedule state (135).
	if _, err := newObjBackup(&config.Config{ObjectBackup: baseOC}, Deps{}, nil, audit.New(io.Discard), nil, make(chan struct{}, 1), log, time.Now, nil, &netguard.Policy{AllowLoopback: true}); err == nil {
		t.Fatal("expected no state store err")
	}
	// Success with real client + np + UsersFile state + IgnoredAWSRole + lazy ob.env() (113, 122-125, 133, 155, 191-203).
	ocIgn := baseOC
	ocIgn.IgnoredAWSRole = true
	obReal, err := newObjBackup(&config.Config{
		Mode: config.ModeLocal, UsersFile: filepath.Join(t.TempDir(), "users.json"), ExternalURL: extURL, ObjectBackup: ocIgn,
	}, Deps{}, nil, audit.New(io.Discard), nil, make(chan struct{}, 1), log, time.Now, nil, &netguard.Policy{AllowLoopback: true})
	if err != nil || obReal == nil {
		t.Fatalf("newObjBackup real: %v %v", obReal, err)
	}
	if envGot, err := obReal.env(); err != nil || envGot == nil {
		t.Fatalf("lazy ob.env(): %v %v", envGot, err)
	}
	if w := obReal.warnings(); w != nil {
		t.Fatalf("healthy warnings = %v, want nil", w)
	}

	// objInstallationEnv (210-235): ModeDev, ModeInCluster (config err, ns err, ClusterEnv err, ok).
	if _, err := objInstallationEnv(&config.Config{Mode: config.ModeDev}); err == nil {
		t.Fatal("expected objInstallationEnv dev error")
	}
	origIC, origNS := inClusterConfig, inClusterNamespace
	t.Cleanup(func() { inClusterConfig = origIC; inClusterNamespace = origNS })
	inClusterConfig = func() (*rest.Config, error) { return nil, errors.New("no pod") }
	if _, err := objInstallationEnv(&config.Config{Mode: config.ModeInCluster}); err == nil {
		t.Fatal("expected objInstallationEnv config err")
	}
	inClusterConfig = func() (*rest.Config, error) { return &rest.Config{Host: "http://127.0.0.1:1"}, nil }
	inClusterNamespace = func() (string, error) { return "", errors.New("no ns") }
	if _, err := objInstallationEnv(&config.Config{Mode: config.ModeInCluster}); err == nil {
		t.Fatal("expected objInstallationEnv ns err")
	}
	inClusterNamespace = func() (string, error) { return "k9w", nil }
	if envGot, err := objInstallationEnv(&config.Config{Mode: config.ModeInCluster, ExternalURL: extURL}); err != nil || envGot == nil {
		t.Fatalf("objInstallationEnv cluster ok: %v %v", envGot, err)
	}
	inClusterConfig = func() (*rest.Config, error) {
		return &rest.Config{Host: "https://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("bad-pem")}}, nil
	}
	if _, err := objInstallationEnv(&config.Config{Mode: config.ModeInCluster, ExternalURL: extURL}); err == nil {
		t.Fatal("expected objInstallationEnv ClusterEnv err")
	}
	inClusterConfig, inClusterNamespace = origIC, origNS

	// storageErr NotFound (384).
	if ae := storageErr(&objstore.Error{Status: 404, Code: "NoSuchKey"}); ae.Code != "not_found" {
		t.Fatalf("storageErr 404 = %+v", ae)
	}

	// objBackupAPI: mount with nil busy (299), status/objects/run/preview/restore errors!
	offObjAPI := &objBackupAPI{svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log}
	offObjAPI.mount(http.NewServeMux())
	if offObjAPI.usePreview("missing", &bucketPreview{}) {
		t.Fatal("usePreview missing should be false")
	}
	if err := offObjAPI.preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), nonSuperSess); err != errBackupClusterAdmin {
		t.Fatalf("preview non-super = %v", err)
	}
	if err := offObjAPI.preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), superSess); err != errBucketOff {
		t.Fatalf("preview off = %v", err)
	}
	if err := offObjAPI.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), nonSuperSess); err != errBackupClusterAdmin {
		t.Fatalf("restore non-super = %v", err)
	}
	if err := offObjAPI.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), superSess); err != errBucketOff {
		t.Fatalf("restore off = %v", err)
	}

	// Live objBackupAPI with failing state + failing bucket for status (328), objects (344), run (360).
	failStateSched, err := objbackup.New(objbackup.Options{
		Bucket: &failObjBucket{err: errors.New("s3 down")}, Prefix: "k9w/", Cron: mustCron(t, "0 2 * * *"), Keep: 2,
		Recipients: []backup.Recipient{id1.Recipient()}, Env: func() (*backup.Env, error) { return nil, errors.New("env down") },
		State: failingBackend{loadErr: errors.New("state down"), saveErr: errors.New("state down")},
		Audit: audit.New(io.Discard), Log: log, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	obFail := &objBackup{
		cfg: config.ObjectBackup{Bucket: "bkt", Prefix: "k9w/"}, bucket: &failObjBucket{err: errors.New("s3 down")},
		sched: failStateSched, env: func() (*backup.Env, error) { return nil, errors.New("env down") },
		recipients: []backup.Recipient{id1.Recipient()},
	}
	apiFail := &objBackupAPI{ob: obFail, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, hold: func() func() { return func() {} }}
	apiFail.mount(http.NewServeMux())
	if err := apiFail.status(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), superSess); err == nil {
		t.Fatal("expected status error")
	}
	if err := apiFail.objects(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), superSess); err == nil {
		t.Fatal("expected objects error")
	}
	if err := apiFail.run(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), superSess); err == nil {
		t.Fatal("expected run error")
	}
	// preview & restore bad JSON (550, 597), busy (554, 624), rate (558), env error (562-564, 601-603).
	if err := apiFail.preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{bad`)), superSess); err == nil {
		t.Fatal("expected preview decode err")
	}
	apiFail.busy <- struct{}{}
	if err := apiFail.preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/a.k9wb"}`)), superSess); err == nil {
		t.Fatal("expected preview busy err")
	}
	<-apiFail.busy
	if err := apiFail.preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/a.k9wb","identity":"x"}`)), superSess); err == nil {
		t.Fatal("expected preview env err")
	}
	if err := apiFail.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{bad`)), superSess); err == nil {
		t.Fatal("expected restore decode err")
	}
	if err := apiFail.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/a.k9wb"}`)), superSess); err == nil {
		t.Fatal("expected restore env err")
	}

	// preview rate limit (558).
	apiRate := &objBackupAPI{ob: obFail, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log}
	apiRate.mount(http.NewServeMux())
	for range bucketPreviewsPerMinute {
		_, _ = apiRate.limit.allow(superSess.Username, apiRate.now())
	}
	if err := apiRate.preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/a.k9wb"}`)), superSess); err == nil {
		t.Fatal("expected preview rate limit")
	}

	// Build an age-encrypted backup in a fake bucket for open bad_backup (502), MakePreview err (572-575),
	// restore bad sha (608), busy (624), usePreview false (647), ErrLocked (662-664), PartialError + safetyNote (665-682).
	envSrc := makeTestBackupEnv(t)
	var ageBuf bytes.Buffer
	if _, err := backup.Export(ctx, envSrc, &ageBuf, backup.ExportOptions{Version: "test", Now: time.Now}, id1.Recipient()); err != nil {
		t.Fatal(err)
	}
	ageBytes := ageBuf.Bytes()
	ageBundle, err := backup.Open(bytes.NewReader(ageBytes), id1)
	if err != nil {
		t.Fatal(err)
	}
	memBkt := &memObjBucket{objs: map[string][]byte{
		"k9w/good.k9wb":    ageBytes,
		"k9w/corrupt.k9wb": []byte("not-a-backup"),
	}}
	// Extra recipients (> backup.MaxRecipients) to trigger safetyNote in restore failure (678-680).
	extraRecs := make([]backup.Recipient, 0, backup.MaxRecipients+1)
	for range backup.MaxRecipients + 1 {
		idX, _ := backup.GenerateIdentity()
		extraRecs = append(extraRecs, idX.Recipient())
	}
	badPrevEnv := &backup.Env{Mode: backup.ModeLocal, Backends: map[string]store.Backend{backup.PartUsers: failingBackend{loadErr: errors.New("read failed")}, backup.PartKeys: store.NewMemoryBackend()}}
	obGood := &objBackup{
		cfg: config.ObjectBackup{Bucket: "bkt", Prefix: "k9w/"}, bucket: memBkt,
		env: func() (*backup.Env, error) { return badPrevEnv, nil }, recipients: extraRecs,
	}
	apiGood := &objBackupAPI{ob: obGood, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, hold: func() func() { return func() {} }}
	apiGood.mount(http.NewServeMux())
	// open bad_backup (502).
	if _, _, err := apiGood.open(httptest.NewRequest(http.MethodPost, "/", nil), superSess, &bucketRestoreBody{Key: "k9w/corrupt.k9wb", Identity: id1.String()}, audit.BackupBucketPreview); err == nil {
		t.Fatal("expected open bad_backup error")
	}
	// preview MakePreview error (572-575).
	if err := apiGood.preview(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/good.k9wb","identity":"`+id1.String()+`"}`)), superSess); err == nil {
		t.Fatal("expected preview MakePreview error")
	}
	// restore: bad sha length (608), busy (624), ErrLocked (662-664), PartialError + safetyNote (665-682), usePreview race (647).
	cAdm := adminClient(t, e)
	authReq := httptest.NewRequest(http.MethodGet, e.origin+"/", nil)
	authReq.AddCookie(&http.Cookie{Name: e.cookieName(), Value: cAdm.cookie})
	stepSess, err := e.app.Auth.Authenticate(authReq)
	if err != nil {
		t.Fatal(err)
	}
	lockedEnv := makeTestBackupEnv(t)
	kSnap, _ := lockedEnv.Backends[backup.PartKeys].Load(ctx)
	kSnap.Data[store.KeyRestoreLock] = []byte(`{"id":"lock-1","at":"` + time.Now().UTC().Format(time.RFC3339) + `","by":"admin","ttlSeconds":600}`)
	_ = lockedEnv.Backends[backup.PartKeys].Save(ctx, kSnap, kSnap.Data)
	obGood.env = func() (*backup.Env, error) { return lockedEnv, nil }
	if err := apiGood.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/good.k9wb","confirm":"restore","sha256":"short"}`)), stepSess); err == nil {
		t.Fatal("expected restore bad sha")
	}
	mkTok := func(api *objBackupAPI) string {
		tok, _ := api.keepPreview(stepSess, "k9w/good.k9wb", ageBundle.FileSHA256)
		api.mu.Lock()
		api.previews[tok].created = time.Now().Add(-time.Hour)
		api.mu.Unlock()
		return tok
	}
	tokB := mkTok(apiGood)
	apiGood.busy <- struct{}{}
	if err := apiGood.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/good.k9wb","confirm":"restore","sha256":"`+ageBundle.FileSHA256+`","token":"`+tokB+`","identity":"`+id1.String()+`"}`)), stepSess); err == nil {
		t.Fatal("expected restore busy")
	}
	<-apiGood.busy
	// ErrLocked with settle == 0 (covers 632 and 662-664).
	if err := apiGood.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/good.k9wb","confirm":"restore","sha256":"`+ageBundle.FileSHA256+`","token":"`+tokB+`","identity":"`+id1.String()+`"}`)), stepSess); err == nil {
		t.Fatal("expected restore ErrLocked")
	}
	// PartialError + safetyNote (665-682): users backend fails Save during Restore.
	partEnv := makeTestBackupEnv(t)
	partEnv.Backends[backup.PartUsers] = &seqBackend{inner: partEnv.Backends[backup.PartUsers], failSave: func() error { return errors.New("users write fail") }}
	obGood.env = func() (*backup.Env, error) { return partEnv, nil }
	apiPart := &objBackupAPI{ob: obGood, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, hold: func() func() { return func() {} }, settle: time.Millisecond}
	apiPart.mount(http.NewServeMux())
	tokP := mkTok(apiPart)
	recP := httptest.NewRecorder()
	if err := apiPart.restore(recP, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/good.k9wb","confirm":"restore","sha256":"`+ageBundle.FileSHA256+`","token":"`+tokP+`","identity":"`+id1.String()+`"}`)), stepSess); err != nil {
		t.Fatalf("partial bucket restore err = %v", err)
	}
	if recP.Code != http.StatusInternalServerError || !strings.Contains(recP.Body.String(), `"safetyNote"`) {
		t.Fatalf("partial bucket restore: %d %s", recP.Code, recP.Body.String())
	}
	// usePreview returns false (647): drop preview inside bucket Get!
	var apiRace *objBackupAPI
	var tokR string
	raceBkt := &memObjBucket{
		objs: map[string][]byte{"k9w/good.k9wb": ageBytes},
		onGet: func() {
			apiRace.mu.Lock()
			delete(apiRace.previews, tokR)
			apiRace.mu.Unlock()
		},
	}
	obRace := &objBackup{cfg: config.ObjectBackup{Bucket: "bkt", Prefix: "k9w/"}, bucket: raceBkt, env: func() (*backup.Env, error) { return makeTestBackupEnv(t), nil }}
	apiRace = &objBackupAPI{ob: obRace, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, hold: func() func() { return func() {} }, settle: time.Millisecond}
	apiRace.mount(http.NewServeMux())
	tokR = mkTok(apiRace)
	if err := apiRace.restore(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/good.k9wb","confirm":"restore","sha256":"`+ageBundle.FileSHA256+`","token":"`+tokR+`","identity":"`+id1.String()+`"}`)), stepSess); err != errBucketPreviewGone {
		t.Fatalf("usePreview race = %v, want errBucketPreviewGone", err)
	}

	// objbackupsettings.go remaining branches!
	dir := t.TempDir()
	stPath := filepath.Join(dir, "settings.json")
	st := settings.NewStore(stPath)
	ufPath := filepath.Join(dir, "users.json")
	_ = os.WriteFile(ufPath, []byte(`{"version":1,"data":{}}`), 0o600)
	kcPath := filepath.Join(dir, "kc.yaml")
	_ = os.WriteFile(kcPath, []byte("apiVersion: v1\nkind: Config\nclusters: [{name: c, cluster: {server: http://127.0.0.1:1}}]\nusers: [{name: u, user: {token: t}}]\ncontexts: [{name: x, context: {cluster: c, user: u}}]\ncurrent-context: x\n"), 0o600)
	baseArgs := []string{"--kubeconfig", kcPath, "--users-file", ufPath, "--external-url", "http://127.0.0.1:18080"}
	cfg, err := config.Load(baseArgs, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Sources["backup-s3-bucket"] = "flag"
	cfg.ObjectBackup.RoleARN = "arn:aws:iam::1:role/r"
	creds := newCredsStore(ufPath, make([]byte, 32))
	sup := &stubSup{st: st, args: baseArgs}
	bs := &backupSettingsAPI{
		sup: sup, cfg: cfg, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		creds: creds, np: &clusters.NetPolicy{AllowLoopback: true}, limit: newNetLimiter(backupTestsPerMinute, time.Minute),
	}

	// codeOf non-auth error (517), plural(2) (585), helmSnippet with RoleARN (657-659).
	if codeOf(errors.New("plain")) != "error" {
		t.Fatal("codeOf plain != error")
	}
	if plural(2, "key", "keys") != "keys" {
		t.Fatal("plural(2) != keys")
	}
	if !strings.Contains(helmSnippet(config.ObjectBackup{RoleARN: "arn:aws:iam::1:role/r"}), "roleArn") {
		t.Fatal("helmSnippet RoleARN missing")
	}

	// source returning "flag" (130), rows with stored=true (155-157) and RoleARN (159-163).
	if bs.source("backup-s3-bucket", nil) != "flag" {
		t.Fatal("source flag failed")
	}
	rStored := bs.rows(nil, nil, true)
	if len(rStored) == 0 {
		t.Fatal("empty rows")
	}
	rRole := bs.rows(nil, nil, false)
	if len(rRole) == 0 {
		t.Fatal("empty role rows")
	}

	// superAdmin refusals (112-115, 182, 425, 529).
	if err := bs.get(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), nonSuperSess); err != errBackupSettingsAdmin {
		t.Fatalf("get non-super = %v", err)
	}
	if err := bs.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/", nil), nonSuperSess); err != errBackupSettingsAdmin {
		t.Fatalf("put non-super = %v", err)
	}
	if err := bs.test(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), nonSuperSess); err != errBackupSettingsAdmin {
		t.Fatalf("test non-super = %v", err)
	}

	// get/ready when sup == nil (193, 418).
	bsNilSup := *bs
	bsNilSup.sup = nil
	if err := bsNilSup.get(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), superSess); err != errSettingsUnavailable {
		t.Fatalf("get nil sup = %v", err)
	}
	if err := bsNilSup.ready(); err != errSettingsUnavailable {
		t.Fatalf("ready nil sup = %v", err)
	}

	// get & candidate with corrupt settings.json (197, 236) and corrupt creds file (201, 292).
	_ = os.WriteFile(stPath, []byte("{corrupt"), 0o600)
	if err := bs.get(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), superSess); err == nil {
		t.Fatal("expected get corrupt settings err")
	}
	if _, err := bs.candidate(map[string]*string{}, superSess); err == nil {
		t.Fatal("expected candidate corrupt settings err")
	}
	_ = os.Remove(stPath)
	_ = os.WriteFile(creds.path, []byte("{corrupt"), 0o600)
	recCorruptCreds := httptest.NewRecorder()
	if err := bs.get(recCorruptCreds, httptest.NewRequest(http.MethodGet, "/", nil), superSess); err != nil {
		t.Fatalf("get corrupt creds: %v", err)
	}
	// credsCandidate with corrupt creds (292) and access key id without secret (324).
	idVal := "AKIAIOSFODNN7EXAMPLE"
	if err := bs.credsCandidate(&backupCandidate{}, map[string]*string{keyAccessKeyID: &idVal}, superSess); err == nil {
		t.Fatal("expected credsCandidate missing secret error")
	}
	_ = os.Remove(creds.path)

	// check: empty recipients (370) and np != nil && http == nil (382).
	candEmptyRec := &backupCandidate{
		ncfg:  &config.Config{ObjectBackup: config.ObjectBackup{Bucket: "bkt", Endpoint: "http://127.0.0.1:1", AllowHTTP: true, Region: "us-east-1", Schedule: "0 2 * * *", Recipients: ""}},
		creds: &webCreds{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", Secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"},
	}
	if _, err := bs.check(ctx, candEmptyRec, false); err == nil {
		t.Fatal("expected empty recipients error")
	}
	candValid := *candEmptyRec
	candValid.ncfg = &config.Config{ObjectBackup: config.ObjectBackup{Bucket: "bkt", Endpoint: "http://127.0.0.1:1", AllowHTTP: true, Region: "us-east-1", Schedule: "0 2 * * *", Recipients: rec1}}
	if cl, err := bs.check(ctx, &candValid, false); err != nil || cl == nil {
		t.Fatalf("check with np != nil: %v %v", cl, err)
	}

	// put: bad JSON (432, 407), empty values (435), pending change on disk (440),
	// creds.raw error (455), creds.save error (464-466), st.Update error + creds restore error (484-491).
	if err := bs.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{bad`)), superSess); err == nil {
		t.Fatal("expected put bad JSON")
	}
	if err := bs.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"values":{}}`)), superSess); err != errNothingToChange {
		t.Fatalf("put empty values = %v", err)
	}
	_, _ = st.Update(func(f *settings.File) error {
		f.Pending = &settings.Pending{Keys: []string{"listen"}, Deadline: time.Now().Add(time.Minute)}
		return nil
	})
	if err := bs.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"values":{"backup-s3-prefix":"p/"}}`)), superSess); err != errChangePending {
		t.Fatalf("put pending = %v", err)
	}
	_ = os.Remove(stPath)

	// creds.raw error: creds.path is a directory (455).
	_ = os.Mkdir(creds.path, 0o700)
	if err := bs.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"values":{"backup-s3-prefix":"p/"}}`)), superSess); err == nil {
		t.Fatal("expected put creds.raw error")
	}
	_ = os.Remove(creds.path)

	// creds.save error: creds dir read-only (464-466).
	roCredsDir := filepath.Join(t.TempDir(), "rocreds")
	_ = os.Mkdir(roCredsDir, 0o500)
	t.Cleanup(func() { _ = os.Chmod(roCredsDir, 0o700) })
	bsROCreds := *bs
	bsROCreds.creds = newCredsStore(filepath.Join(roCredsDir, "users.json"), make([]byte, 32))
	if err := bsROCreds.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"values":{"backup-s3-access-key-id":"AKIAIOSFODNN7EXAMPLE","backup-s3-secret-access-key":"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}}`)), superSess); err == nil {
		t.Fatal("expected put creds.save error")
	}

	// st.Update fails (settings dir read-only) -> restores prev creds; make creds dir unwritable too? Better: test st.Update error with a read-only settings dir (484, 487-491).
	roStDir := filepath.Join(t.TempDir(), "rost")
	_ = os.Mkdir(roStDir, 0o500)
	t.Cleanup(func() { _ = os.Chmod(roStDir, 0o700) })
	bsROSt := *bs
	bsROSt.sup = &stubSup{st: settings.NewStore(filepath.Join(roStDir, "settings.json")), args: baseArgs}
	if err := bsROSt.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"values":{"backup-s3-prefix":"p/"}}`)), superSess); err == nil {
		t.Fatal("expected put st.Update error")
	}

	// test: bad JSON (540) and candidate error (544).
	if err := bs.test(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{bad`)), superSess); err == nil {
		t.Fatal("expected test bad JSON")
	}
	if err := bs.test(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"values":{"not-a-key":"x"}}`)), superSess); err == nil {
		t.Fatal("expected test candidate error")
	}

	// probeBucket: List misses written object (610) AND Delete fails (615).
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			_, _ = io.WriteString(w, `<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>no delete</Message></Error>`)
		}
	}))
	defer probeSrv.Close()
	probeClient, err := objstore.New(objstore.Config{
		Endpoint: probeSrv.URL, Bucket: "bkt", Region: "us-east-1", PathStyle: true, AllowHTTP: true,
		Creds: objstore.Static{Creds: objstore.Credentials{AccessKeyID: "AKID", SecretAccessKey: "SECRET123"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	steps := probeBucket(ctx, probeClient, "p/")
	if len(steps) != 3 || steps[1].OK || steps[2].OK {
		t.Fatalf("probeBucket steps = %+v", steps)
	}
}

func mustCron(t *testing.T, s string) *objbackup.Cron {
	t.Helper()
	c, err := objbackup.ParseCron(s)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type failObjBucket struct{ err error }

func (f *failObjBucket) Put(context.Context, string, []byte, objstore.PutOptions) error { return f.err }
func (f *failObjBucket) Get(context.Context, string) (io.ReadCloser, int64, error) {
	return nil, 0, f.err
}
func (f *failObjBucket) Head(context.Context, string) (objstore.Object, error) {
	return objstore.Object{}, f.err
}
func (f *failObjBucket) List(context.Context, string) ([]objstore.Object, error) { return nil, f.err }
func (f *failObjBucket) Delete(context.Context, string) error                    { return f.err }

type memObjBucket struct {
	objs  map[string][]byte
	onGet func()
}

func (m *memObjBucket) Put(_ context.Context, k string, b []byte, _ objstore.PutOptions) error {
	m.objs[k] = append([]byte(nil), b...)
	return nil
}
func (m *memObjBucket) Get(_ context.Context, k string) (io.ReadCloser, int64, error) {
	if m.onGet != nil {
		m.onGet()
	}
	b, ok := m.objs[k]
	if !ok {
		return nil, 0, &objstore.Error{Status: 404, Code: "NoSuchKey"}
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
}
func (m *memObjBucket) Head(_ context.Context, k string) (objstore.Object, error) {
	b, ok := m.objs[k]
	if !ok {
		return objstore.Object{}, &objstore.Error{Status: 404, Code: "NoSuchKey"}
	}
	return objstore.Object{Key: k, Size: int64(len(b))}, nil
}
func (m *memObjBucket) List(_ context.Context, _ string) ([]objstore.Object, error) { return nil, nil }
func (m *memObjBucket) Delete(_ context.Context, k string) error                    { delete(m.objs, k); return nil }
