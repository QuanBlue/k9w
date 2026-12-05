package app

import (
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/objstore"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestBackupAPIHelpersAndEnv(t *testing.T) {
	// sizeText
	if got := sizeText(2 << 20); got != "2 MiB" {
		t.Fatalf("sizeText 2MiB = %q", got)
	}
	if got := sizeText(512); got != "1 KiB" {
		t.Fatalf("sizeText 512 = %q", got)
	}

	// fileLabel
	if got := fileLabel(""); got != "backup" {
		t.Fatalf("fileLabel empty = %q", got)
	}
	if got := fileLabel("a/b/my\x00file.k9wb"); strings.Contains(got, "\x00") || got == "" {
		t.Fatalf("fileLabel sanitized = %q", got)
	}
	longName := strings.Repeat("a", 200) + ".k9wb"
	if got := fileLabel(longName); len(got) > 130 {
		t.Fatalf("fileLabel long = len %d", len(got))
	}

	// openError
	if err := openError(backup.ErrNotBackup, 1024); err == nil {
		t.Fatal("expected openError for ErrNotBackup")
	}
	if err := openError(backup.ErrNewFormat, 1024); err == nil {
		t.Fatal("expected openError for ErrNewFormat")
	}
	if err := openError(&http.MaxBytesError{Limit: 1024}, 1024); err == nil {
		t.Fatal("expected openError for MaxBytesError")
	}
	if err := openError(errors.New("other"), 1024); err == nil {
		t.Fatal("expected openError for generic error")
	}

	// installationEnv and objInstallationEnv: UsersFile, ModeInCluster (fails outside cluster), default.
	dir := t.TempDir()
	uFile := filepath.Join(dir, "users.json")
	_ = os.WriteFile(uFile, []byte("{}"), 0o600)
	extURL, _ := url.Parse("https://k9w.example")
	localCfg := &config.Config{Mode: config.ModeLocal, UsersFile: uFile, ExternalURL: extURL}
	if env, err := installationEnv(localCfg); err != nil || env == nil || env.ExternalURL != "https://k9w.example" {
		t.Fatalf("installationEnv local = %v %v", env, err)
	}
	if env, err := objInstallationEnv(localCfg); err != nil || env == nil || env.ExternalURL != "https://k9w.example" {
		t.Fatalf("objInstallationEnv local = %v %v", env, err)
	}
	icCfg := &config.Config{Mode: config.ModeInCluster}
	if _, err := installationEnv(icCfg); err == nil {
		t.Fatal("expected installationEnv in-cluster error outside cluster")
	}
	if _, err := objInstallationEnv(icCfg); err == nil {
		t.Fatal("expected objInstallationEnv in-cluster error outside cluster")
	}
	devCfg := &config.Config{Mode: config.ModeDev}
	if _, err := installationEnv(devCfg); err == nil {
		t.Fatal("expected installationEnv dev error")
	}
	if _, err := objInstallationEnv(devCfg); err == nil {
		t.Fatal("expected objInstallationEnv dev error")
	}

	// backupAPI.envName when env fails vs succeeds.
	bAPI := &backupAPI{
		envFn: func() (*backup.Env, error) { return nil, errors.New("no env") },
		audit: audit.Nop{},
		log:   slog.New(slog.DiscardHandler),
		now:   time.Now,
	}
	if got := bAPI.envName(); got != "" {
		t.Fatalf("envName on err = %q", got)
	}

	// clusterAdmin denies non-super scope.
	req := httptest.NewRequest(http.MethodPost, "/api/admin/backup/export", nil)
	if err := bAPI.clusterAdmin(req, auth.Session{Username: "u"}, audit.BackupExport); err == nil {
		t.Fatal("expected clusterAdmin denial")
	}

	// safetySink.Write / Close error paths.
	f, err := os.CreateTemp(dir, "safety-*.k9wb")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close() // closed file causes Sync/Close error
	st := &restoreStream{w: httptest.NewRecorder(), rc: http.NewResponseController(httptest.NewRecorder())}
	sink := &safetySink{w: io.Discard, h: hashWriter{sum: sha256.New()}, f: f, s: st, name: "s.k9wb"}
	if err := sink.Close(); err == nil {
		t.Fatal("expected Close error on already-closed file")
	}
	errSink := &safetySink{w: errWriter{}, h: hashWriter{sum: sha256.New()}, s: st, name: "s.k9wb"}
	if _, err := errSink.Write([]byte("hi")); err == nil {
		t.Fatal("expected Write error")
	}
}

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestObjBackupSetupAndHelpers(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	id, err := backup.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	recip := id.Recipient().String()
	credDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(credDir, "access-key-id"), []byte("AKIA123456"), 0o600)
	_ = os.WriteFile(filepath.Join(credDir, "secret-access-key"), []byte("supersecretkey12345"), 0o600)

	// nil objBackup warnings/start/stop
	var nilOB *objBackup
	if got := nilOB.warnings(); got != nil {
		t.Fatalf("nil warnings = %v", got)
	}
	nilOB.start()
	nilOB.stop()

	// objProvider: WebIdentity
	p, err := objProvider(config.ObjectBackup{
		RoleARN:              "arn:aws:iam::123:role/k9w",
		WebIdentityTokenFile: "/var/run/token",
		Region:               "us-east-1",
	}, nil, log)
	if err != nil || p == nil {
		t.Fatalf("objProvider web identity = %v %v", p, err)
	}

	// newObjectClientWith: with & without netguard policy, and invalid CA error.
	oc := config.ObjectBackup{
		Endpoint:       "https://s3.example.com",
		Bucket:         "my-bucket",
		Region:         "us-east-1",
		CredentialsDir: credDir,
		Schedule:       "0 2 * * *",
		Recipients:     recip,
		Keep:           7,
	}
	if c, err := newObjectClientWith(oc, "k9w/test", objstore.Files{Dir: credDir}, &netguard.Policy{AllowLoopback: true}); err != nil || c == nil {
		t.Fatalf("newObjectClientWith ok = %v %v", c, err)
	}
	badOC := oc
	badOC.CAFile = filepath.Join(t.TempDir(), "missing-ca.crt")
	if _, err := newObjectClientWith(badOC, "k9w/test", objstore.Files{Dir: credDir}, nil); err == nil {
		t.Fatal("expected newObjectClientWith error for missing CA")
	}

	slot := make(chan struct{}, 1)
	// newObjBackup validation errors: no creds, bad cron, bad recipients, empty recipients, no state store.
	cfgNoCreds := &config.Config{ObjectBackup: config.ObjectBackup{Bucket: "b", Schedule: "0 2 * * *", Recipients: recip}}
	if _, err := newObjBackup(cfgNoCreds, Deps{}, nil, audit.Nop{}, nil, slot, log, time.Now, nil, nil); err == nil {
		t.Fatal("expected no creds error")
	}
	cfgBadCron := &config.Config{ObjectBackup: config.ObjectBackup{Bucket: "b", CredentialsDir: credDir, Schedule: "not-cron", Recipients: recip}}
	if _, err := newObjBackup(cfgBadCron, Deps{}, nil, audit.Nop{}, nil, slot, log, time.Now, nil, nil); err == nil {
		t.Fatal("expected bad cron error")
	}
	cfgBadRecip := &config.Config{ObjectBackup: config.ObjectBackup{Bucket: "b", CredentialsDir: credDir, Schedule: "0 2 * * *", Recipients: "not-age"}}
	if _, err := newObjBackup(cfgBadRecip, Deps{}, nil, audit.Nop{}, nil, slot, log, time.Now, nil, nil); err == nil {
		t.Fatal("expected bad recipients error")
	}
	cfgEmptyRecip := &config.Config{ObjectBackup: config.ObjectBackup{Bucket: "b", CredentialsDir: credDir, Schedule: "0 2 * * *", Recipients: "# comment only"}}
	if _, err := newObjBackup(cfgEmptyRecip, Deps{}, nil, audit.Nop{}, nil, slot, log, time.Now, nil, nil); err == nil {
		t.Fatal("expected empty recipients error")
	}
	cfgNoState := &config.Config{ObjectBackup: oc}
	if _, err := newObjBackup(cfgNoState, Deps{}, nil, audit.Nop{}, nil, slot, log, time.Now, nil, nil); err == nil {
		t.Fatal("expected no state store error")
	}

	// newObjBackup success with UsersFile state + IgnoredAWSRole + real client + default env func.
	uFile := filepath.Join(t.TempDir(), "users.json")
	_ = os.WriteFile(uFile, []byte("{}"), 0o600)
	ocWarn := oc
	ocWarn.IgnoredAWSRole = true
	cfgOK := &config.Config{Mode: config.ModeLocal, UsersFile: uFile, ObjectBackup: ocWarn}
	ob, err := newObjBackup(cfgOK, Deps{Version: "test"}, nil, audit.Nop{}, nil, slot, log, time.Now, nil, &netguard.Policy{AllowLoopback: true})
	if err != nil || ob == nil {
		t.Fatalf("newObjBackup ok = %v %v", ob, err)
	}
	// Call ob.env() to cover the once.Do wrapper.
	if env, err := ob.env(); err != nil || env == nil {
		t.Fatalf("ob.env() = %v %v", env, err)
	}
	// Activity state store branch.
	ob2, err := newObjBackup(&config.Config{ObjectBackup: oc}, Deps{Version: "test"}, store.NewMemoryBackend(), audit.Nop{}, nil, slot, log, time.Now, nil, nil)
	if err != nil || ob2 == nil {
		t.Fatalf("newObjBackup activity = %v %v", ob2, err)
	}

	// objbackupsettings helpers: plural, codeOf.
	if plural(1, "key", "keys") != "key" || plural(2, "key", "keys") != "keys" {
		t.Fatalf("plural mismatch")
	}
	if codeOf(errors.New("plain")) != "error" {
		t.Fatalf("codeOf plain = %q", codeOf(errors.New("plain")))
	}
	if got := storageErr(errors.New("storage down")); got == nil {
		t.Fatal("expected storageErr")
	}
}
