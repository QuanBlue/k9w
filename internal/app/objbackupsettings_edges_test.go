package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestBackupCredentialsGivenByFlags(t *testing.T) {
	base := []string{"--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url=https://k9w.example.com",
		"--backup-s3-bucket=b", "--backup-s3-endpoint=https://s3.example.com", "--backup-recipients=" + agePublic(t)}
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"role":      {append(base[:len(base):len(base)], "--backup-s3-role-arn=arn:aws:iam::1:role/r", "--backup-s3-web-identity-token-file=/unused/token"), "backup-s3-role-arn"},
		"directory": {append(base[:len(base):len(base)], "--backup-s3-credentials-dir=/unused"), "backup-s3-credentials-dir"},
		"neither":   {base, ""},
		"bad args":  {[]string{"--no-such-flag"}, ""},
	} {
		if _, err := config.Load(c.args, func(string) string { return "" }, io.Discard); name != "bad args" && err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		b := &backupSettingsAPI{sup: &stubSup{args: c.args}}
		if got := b.flagCredentials(); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// edgeLateRestore answers the keys as they are for the first ok reads, then as
// replaced by a restore.
type edgeLateRestore struct {
	store.Backend
	ok    int32
	reads atomic.Int32
}

func (b *edgeLateRestore) Load(ctx context.Context) (store.Snapshot, error) {
	snap, err := b.Backend.Load(ctx)
	if b.reads.Add(1) > b.ok {
		snap.Data = map[string][]byte{store.KeyRestoreID: []byte("restored")}
	}
	return snap, err
}

// A restore that starts while the change is checked stops it before anything,
// and one that starts while the key is stored stops the settings file.
func TestBackupSettingsAreNotWrittenOnceARestoreStarts(t *testing.T) {
	for _, allowed := range []int32{0, 1} {
		e, sup, _, url := newBackupSettingsEnv(t)
		cfg, err := config.Load(sup.args, func(string) string { return "" }, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		creds := credsOf(t, e, sup)
		b := &backupSettingsAPI{
			sup: sup, cfg: cfg, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: slogDiscard(),
			creds: creds, http: http.DefaultClient, limit: newNetLimiter(backupTestsPerMinute, time.Minute),
			restore: &restoreWatch{b: &edgeLateRestore{Backend: store.NewMemoryBackend(), ok: allowed}, now: time.Now},
		}
		r := httptest.NewRequest(http.MethodPut, "/x", strings.NewReader(backupBody(t, url, agePublic(t), nil)))
		err = b.put(httptest.NewRecorder(), r, auth.Session{Username: "root", Groups: []string{auth.AdminGroup}})
		if s, code := cov6Code(err); s != 503 || code != "settings_unwritable" {
			t.Fatalf("allowed=%d: %v", allowed, err)
		}
		f, err := sup.st.Load()
		if err != nil {
			t.Fatal(err)
		}
		if f.Values["backup-s3-bucket"] != "" || f.Pending != nil || sup.restarts() != 0 {
			t.Fatalf("allowed=%d: settings written: %+v", allowed, f)
		}
		// The key saved before the second check is taken back.
		if c, err := creds.load(); c != nil {
			t.Fatalf("allowed=%d: the access key stayed: %v", allowed, err)
		}
	}
}
