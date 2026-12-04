package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

type cliRun struct {
	code           int
	stdout, stderr string
}

func runCLI(t *testing.T, deps CLIDeps, stdin string, args ...string) cliRun {
	t.Helper()
	var out, errb bytes.Buffer
	code := RunUserCommand(context.Background(), args, strings.NewReader(stdin), &out, &errb, deps)
	return cliRun{code, out.String(), errb.String()}
}

func TestCLILifecycleFileStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	var auditBuf bytes.Buffer
	deps := CLIDeps{Auditor: audit.New(&auditBuf), PasswordParams: testParams, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
	ff := "--users-file=" + path
	users := store.NewUserStore(store.NewFileBackend(path))
	ctx := context.Background()

	steps := []struct {
		stdin string
		args  []string
		code  int
		out   string
	}{
		{testPassword + "\n", []string{"add", "alice", "--password", "--group", "k9w:super-admin", ff}, 0, "user alice created"},
		{testPassword + "\r\n", []string{"add", "bob", "--password", "--group", "k9w:viewer", "--group=k9w:editor", "--users-file", path}, 0, "user bob created"},
		{testPassword + "\n", []string{"add", "alice", "--password", "--group", "k9w:super-admin", ff}, 1, ""},
		{"", []string{"list", ff}, 0, "alice"},
		{"another-fake-password\n", []string{"passwd", "alice", ff}, 0, "password changed"},
		{"", []string{"disable", "alice", ff}, 0, "disabled"},
		{"", []string{"enable", "alice", ff}, 0, "enabled"},
		{"", []string{"reset-2fa", "alice", ff}, 0, "TOTP, passkeys and recovery codes removed"},
		{"", []string{"delete", "bob", ff}, 0, "user bob deleted"},
		{"", []string{"delete", "bob", ff}, 1, ""},
		{"", []string{"disable", "nobody", ff}, 1, ""},
		// Scripts of older releases: the old group names are migrated with a note.
		{testPassword + "\n", []string{"add", "old", "--password", "--group", "k9w:admin", "--group", "k9w:app-admin", ff}, 0, "user old created with groups k9w:super-admin"},
		{testPassword + "\n", []string{"add", "old2", "--password", "--group", "k9w:app-admin", ff}, 1, ""},
	}
	for _, s := range steps {
		r := runCLI(t, deps, s.stdin, s.args...)
		if r.code != s.code || !strings.Contains(r.stdout, s.out) {
			t.Fatalf("%v: code %d out %q err %q", s.args, r.code, r.stdout, r.stderr)
		}
		for _, leak := range []string{testPassword, "another-fake-password", "$argon2id"} {
			if strings.Contains(r.stdout, leak) || strings.Contains(r.stderr, leak) {
				t.Fatalf("%v leaked %q", s.args, leak)
			}
		}
	}
	u, err := users.Get(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	// passwd, disable and reset-2fa each bumped the epoch.
	if u.SessionEpoch != 3 || u.Disabled || u.HasSecondFactor() {
		t.Fatalf("alice %+v", u)
	}
	if ok, _, _ := verifyPassword(u.PasswordHash, "another-fake-password"); !ok {
		t.Fatal("passwd did not change the hash")
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	lines := strings.Split(strings.TrimSpace(auditBuf.String()), "\n")
	if len(lines) != len(steps) {
		t.Fatalf("%d audit lines for %d commands", len(lines), len(steps))
	}
	for _, leak := range []string{testPassword, "another-fake-password", "argon2"} {
		if strings.Contains(auditBuf.String(), leak) {
			t.Fatalf("audit leaked %q", leak)
		}
	}
	if !strings.Contains(lines[0], `"action":"user_add"`) || !strings.Contains(lines[0], `"name":"alice"`) || !strings.Contains(lines[0], `"outcome":"success"`) {
		t.Fatalf("audit line %s", lines[0])
	}
	if !strings.Contains(lines[2], `"outcome":"failure"`) {
		t.Fatalf("duplicate add not a failure: %s", lines[2])
	}
}

func TestCLIListAndResetPasskeys(t *testing.T) {
	ctx := context.Background()
	users := store.NewUserStore(store.NewMemoryBackend())
	deps := CLIDeps{Users: users, Auditor: &audit.Recorder{}, PasswordParams: testParams}
	if err := users.Create(ctx, store.User{Username: "ann", Groups: []string{"k9w:viewer"}, RecoveryCodeHashes: []string{"a", "b"},
		Passkeys: []store.Passkey{{ID: "one", Data: "v1:c2VhbGVk"}, {ID: "two", Data: "v1:c2VhbGVk"}}}); err != nil {
		t.Fatal(err)
	}
	r := runCLI(t, deps, "", "list")
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if r.code != 0 || len(lines) != 2 {
		t.Fatalf("list: %d %q %q", r.code, r.stdout, r.stderr)
	}
	if got := strings.Join(strings.Fields(lines[0]), " "); got != "NAME GROUPS TOTP PASSKEYS RECOVERY CODES STATUS" {
		t.Fatalf("header %q", got)
	}
	if got := strings.Join(strings.Fields(lines[1]), " "); got != "ann k9w:viewer no 2 2 enabled" {
		t.Fatalf("row %q", got)
	}
	if strings.Contains(r.stdout, "c2VhbGVk") {
		t.Fatalf("list shows passkey data: %q", r.stdout)
	}
	if r := runCLI(t, deps, "", "reset-2fa", "ann"); r.code != 0 {
		t.Fatalf("reset-2fa: %d %q", r.code, r.stderr)
	}
	u, err := users.Get(ctx, "ann")
	if err != nil || u.HasSecondFactor() || len(u.RecoveryCodeHashes) != 0 || u.SessionEpoch != 1 {
		t.Fatalf("user %+v: %v", u, err)
	}
}

func TestCLIRejects(t *testing.T) {
	users := store.NewUserStore(store.NewMemoryBackend())
	rec := &audit.Recorder{}
	deps := CLIDeps{Users: users, Auditor: rec, PasswordParams: testParams}
	tests := []struct {
		name  string
		stdin string
		args  []string
		code  int
		err   string
	}{
		{"no command", "", nil, 2, "missing command"},
		{"unknown command", "", []string{"frob", "x"}, 2, "unknown command"},
		{"unknown flag", "", []string{"list", "--pw=x"}, 2, "unknown flag"},
		{"password flag", testPassword, []string{"add", "x", "--password", "--group", "k9w:viewer", "--pw", testPassword}, 2, "unknown flag"},
		{"flag without value", "", []string{"add", "x", "--password", "--group"}, 2, "needs a value"},
		{"missing name", "", []string{"passwd"}, 2, "wrong number"},
		{"extra args", "", []string{"list", "x"}, 2, "wrong number"},
		{"group on passwd", "", []string{"passwd", "x", "--group", "k9w:super-admin"}, 2, "only valid with add"},
		{"no group", testPassword, []string{"add", "carol"}, 1, "at least one --group"},
		{"system:masters", testPassword, []string{"add", "carol", "--password", "--group", "system:masters"}, 1, "system:"},
		{"system:authenticated", testPassword, []string{"add", "carol", "--password", "--group", "system:authenticated"}, 1, "system:"},
		{"system:serviceaccounts", testPassword, []string{"add", "carol", "--password", "--group", "system:serviceaccounts"}, 1, "system:"},
		{"serviceaccount", testPassword, []string{"add", "carol", "--password", "--group", "system:serviceaccount:ns:name"}, 1, "system:"},
		{"unlisted group", testPassword, []string{"add", "carol", "--password", "--group", "k9w:root"}, 1, "allowlist"},
		{"bad username", testPassword, []string{"add", "Carol", "--password", "--group", "k9w:viewer"}, 1, "invalid username"},
		{"short password", "short-fake\n", []string{"add", "carol", "--password", "--group", "k9w:viewer"}, 1, "at least 12"},
		{"long password", strings.Repeat("p", 400) + "\n", []string{"add", "carol", "--password", "--group", "k9w:viewer"}, 1, "at most"},
		{"empty stdin", "", []string{"add", "carol", "--password", "--group", "k9w:viewer"}, 1, "no password"},
		{"no newline needed", testPassword, []string{"add", "dave", "--password", "--group", "k9w:viewer"}, 0, ""},
		{"help", "", []string{"--help"}, 0, ""},
		{"positional after --", testPassword, []string{"add", "--password", "--group", "k9w:viewer", "--", "erin"}, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := runCLI(t, deps, tt.stdin, tt.args...)
			if r.code != tt.code || !strings.Contains(r.stderr, tt.err) {
				t.Fatalf("code %d stderr %q", r.code, r.stderr)
			}
			if strings.Contains(r.stderr, testPassword) || strings.Contains(r.stdout, testPassword) {
				t.Fatal("password printed")
			}
		})
	}
	if _, err := users.Get(context.Background(), "carol"); err == nil {
		t.Fatal("carol was created")
	}
	for _, e := range rec.Events() {
		if e.User != "" || e.Resource != "users" {
			t.Fatalf("event %+v", e)
		}
	}
	// Outside a cluster and without --users-file the CLI says so.
	r := runCLI(t, CLIDeps{Auditor: rec}, "", "list")
	if r.code != 1 || !strings.Contains(r.stderr, "--users-file") {
		t.Fatalf("in-cluster fallback: %d %q", r.code, r.stderr)
	}
}

// Users created by the CLI can log in through the service.
func TestCLIUserCanLogIn(t *testing.T) {
	h := newOptionalHarness(t, nil)
	r := runCLI(t, CLIDeps{Users: h.users, Auditor: audit.Nop{}, PasswordParams: testParams}, testPassword+"\n", "add", "frank", "--password", "--group", "k9w:viewer")
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	if rr := h.browser().login("frank", testPassword); rr.Code != 200 {
		t.Fatalf("login %d %s", rr.Code, rr.Body)
	}
}

// disable, reset-2fa and delete delete the account's stored conversations;
// the other commands, and a command that failed, do not.
func TestCLIAccountEndedHook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	var got []string
	deps := CLIDeps{PasswordParams: testParams, Auditor: audit.New(&bytes.Buffer{}),
		AccountEnded: func(_ context.Context, usersFile, name string) error {
			if usersFile != path {
				t.Errorf("users file %q", usersFile)
			}
			got = append(got, name)
			return nil
		}}
	ff := "--users-file=" + path
	for _, args := range [][]string{
		{"add", "alice", "--password", "--group", "k9w:super-admin", ff}, {"passwd", "alice", ff}, {"disable", "alice", ff},
		{"enable", "alice", ff}, {"reset-2fa", "alice", ff}, {"delete", "alice", ff}, {"disable", "nobody", ff},
	} {
		runCLI(t, deps, testPassword+"\n", args...)
	}
	if strings.Join(got, ",") != "alice,alice,alice" {
		t.Fatalf("hook ran for %v", got)
	}
}

// The access tables of the clusters are cleaned after a delete, and only then;
// when that fails the CLI says what is left and still deletes the account.
func TestCLIDeleteDropsAccessRows(t *testing.T) {
	ctx := context.Background()
	users := store.NewUserStore(store.NewMemoryBackend())
	for _, n := range []string{"ann", "ben"} {
		if err := users.Create(ctx, store.User{Username: n, Groups: []string{"k9w:viewer"}}); err != nil {
			t.Fatal(err)
		}
	}
	var dropped []string
	var failWith error
	deps := CLIDeps{Users: users, Auditor: &audit.Recorder{}, AccountDeleted: func(_ context.Context, _, name string) error {
		dropped = append(dropped, name)
		return failWith
	}}
	if r := runCLI(t, deps, "", "disable", "ann"); r.code != 0 || len(dropped) != 0 {
		t.Fatalf("disable: %d %q %v", r.code, r.stderr, dropped)
	}
	if r := runCLI(t, deps, "", "delete", "ann"); r.code != 0 || len(dropped) != 1 || dropped[0] != "ann" || strings.Contains(r.stderr, "access tables") {
		t.Fatalf("delete: %d %q %v", r.code, r.stderr, dropped)
	}
	// A name that does not exist changes nothing.
	if r := runCLI(t, deps, "", "delete", "ann"); r.code != 1 || len(dropped) != 1 {
		t.Fatalf("delete of a missing account: %d %q %v", r.code, r.stderr, dropped)
	}
	failWith = errors.New("the clusters store is read-only")
	r := runCLI(t, deps, "", "delete", "ben")
	if r.code != 0 || !strings.Contains(r.stdout, "user ben deleted") ||
		!strings.Contains(r.stderr, "not all removed") || !strings.Contains(r.stderr, "read-only") || !strings.Contains(r.stderr, "admin console") {
		t.Fatalf("delete with a failing clean-up: %d %q %q", r.code, r.stdout, r.stderr)
	}
	if _, err := users.Get(ctx, "ben"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the account was not deleted: %v", err)
	}
}

func TestCLIUnlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	ff := "--users-file=" + path
	deps := CLIDeps{Auditor: &audit.Recorder{}, PasswordParams: testParams}
	if r := runCLI(t, deps, testPassword+"\n", "add", "alice", "--password", "--group", "k9w:viewer", ff); r.code != 0 {
		t.Fatalf("add: %+v", r)
	}
	if r := runCLI(t, deps, "", "unlock", "alice", ff); r.code != 0 || !strings.Contains(r.stdout, "no sign-in waits") {
		t.Fatalf("unlock without waits: %+v", r)
	}
	// A server's failures, as it writes them next to the users file.
	ctx := context.Background()
	keys, err := store.LoadOrCreateKeys(ctx, store.NewFileBackend(store.DefaultKeysFile(path)))
	if err != nil {
		t.Fatal(err)
	}
	logins := store.NewFileBackend(store.DefaultLoginsFile(path))
	g := newLoginGuard(logins, RateLimits{}.withDefaults(), keys.CSRF, -1, time.Now, slog.New(slog.DiscardHandler))
	for range 3 {
		a, ref, err := g.admit("alice", netip.MustParsePrefix("192.0.2.1/32"), "", time.Now())
		if err != nil || ref != nil {
			t.Fatalf("%v %v", ref, err)
		}
		a.fail(true, time.Now())
		a.release()
	}
	if _, ref, _ := g.admit("alice", netip.MustParsePrefix("192.0.2.1/32"), "", time.Now()); ref == nil {
		t.Fatal("no wait after three failures")
	}
	if r := runCLI(t, deps, "", "unlock", "alice", ff); r.code != 0 || !strings.Contains(r.stdout, "sign-in waits cleared") {
		t.Fatalf("unlock: %+v", r)
	}
	// passwd clears them too.
	for range 3 {
		a, _, _ := g.admit("alice", netip.MustParsePrefix("192.0.2.2/32"), "", time.Now())
		a.fail(true, time.Now())
		a.release()
	}
	if r := runCLI(t, deps, "another-fake-password\n", "passwd", "alice", ff); r.code != 0 {
		t.Fatalf("passwd: %+v", r)
	}
	if r := runCLI(t, deps, "", "unlock", "alice", ff); !strings.Contains(r.stdout, "no sign-in waits") {
		t.Fatalf("passwd left waits: %+v", r)
	}
}
