package auth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// c4ACLIUsers is a CLI whose accounts can be made to fail.
func c4ACLIUsers(t *testing.T) (*c4AUsers, *store.UserStore, CLIDeps) {
	t.Helper()
	base := store.NewUserStore(store.NewMemoryBackend())
	w := &c4AUsers{Users: base}
	return w, base, CLIDeps{Users: w, Auditor: &audit.Recorder{}, PasswordParams: testParams, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
}

func c4ACLIAddUser(t *testing.T, base *store.UserStore, u store.User) {
	t.Helper()
	if err := base.Create(context.Background(), u); err != nil {
		t.Fatal(err)
	}
}

func TestC4ACLIRefusesBadFlags(t *testing.T) {
	_, _, deps := c4ACLIUsers(t)
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"add", "bob", "--temporary=maybe"}, `flag --temporary: invalid value "maybe"`},
		{[]string{"add", "bob", "--password=sometimes"}, `flag --password: invalid value "sometimes"`},
		{[]string{"add", "bob", "--group", "k9w:viewer", "--url", "ftp://k9w.example"}, "flag --url needs an http:// or https:// address"},
		{[]string{"passwd", "bob", "--password"}, "--password is only valid with add"},
	} {
		r := runCLI(t, deps, "", tt.args...)
		if r.code != 2 || !strings.Contains(r.stderr, tt.want) {
			t.Errorf("%v: code %d stderr %q", tt.args, r.code, r.stderr)
		}
	}
}

func TestC4ACLIDispatchRefusesAnUnknownCommand(t *testing.T) {
	_, _, deps := c4ACLIUsers(t)
	c := &cli{ctx: context.Background(), users: deps.Users, deps: deps, stdout: io.Discard, stderr: io.Discard}
	if err := c.dispatch(cliArgs{cmd: "bogus", name: "bob"}); err == nil || !strings.Contains(err.Error(), `unknown command "bogus"`) {
		t.Fatalf("got %v", err)
	}
}

func TestC4ACLIReportsAStoreThatFails(t *testing.T) {
	users, base, deps := c4ACLIUsers(t)
	c4ACLIAddUser(t, base, store.User{Username: "bob", Groups: []string{"k9w:viewer"}})
	users.failUpdate = errors.New("test: disk gone")
	r := runCLI(t, deps, "", "disable", "bob")
	if r.code != 1 || !strings.Contains(r.stderr, "disk gone") {
		t.Fatalf("disable: %d %q", r.code, r.stderr)
	}
	users.failUpdate = nil
	users.failList = errors.New("test: list gone")
	if r := runCLI(t, deps, "", "list"); r.code != 1 || !strings.Contains(r.stderr, "list gone") {
		t.Fatalf("list: %d %q", r.code, r.stderr)
	}
}

func TestC4ACLIPasswdNeedsAPasswordOnStdin(t *testing.T) {
	_, base, deps := c4ACLIUsers(t)
	c4ACLIAddUser(t, base, store.User{Username: "bob", Groups: []string{"k9w:viewer"}})
	if r := runCLI(t, deps, "", "passwd", "bob"); r.code != 1 || !strings.Contains(r.stderr, "no password on stdin") {
		t.Fatalf("%d %q", r.code, r.stderr)
	}
}

func TestC4ACLIUnlockNeedsTheStoreOfTheLimits(t *testing.T) {
	_, _, deps := c4ACLIUsers(t)
	if r := runCLI(t, deps, "", "unlock", "bob"); r.code != 1 || !strings.Contains(r.stderr, "no store of the sign-in limits here") {
		t.Fatalf("without a store: %d %q", r.code, r.stderr)
	}
	logins := newFlaky()
	logins.down = true
	deps.Logins, deps.LoginsKey = logins, []byte("k9w-test-csrf-key")
	if r := runCLI(t, deps, "", "unlock", "bob"); r.code != 1 || !strings.Contains(r.stderr, "clearing the sign-in waits") {
		t.Fatalf("with a store that is down: %d %q", r.code, r.stderr)
	}
}

func TestC4ACLIAddRefusesWhatCannotBeCreated(t *testing.T) {
	users, base, deps := c4ACLIUsers(t)
	c4ACLIAddUser(t, base, store.User{Username: "taken", Groups: []string{"k9w:viewer"}})

	bad := deps
	bad.AllowedGroups = []string{"system:masters"}
	if r := runCLI(t, bad, "", "add", "bob", "--group", "k9w:viewer"); r.code != 1 || !strings.Contains(r.stderr, "allowlist") {
		t.Fatalf("a bad allowlist: %d %q", r.code, r.stderr)
	}

	users.failGet = errors.New("test: store down")
	if r := runCLI(t, deps, "", "add", "bob", "--group", "k9w:viewer"); r.code != 1 || !strings.Contains(r.stderr, "store down") {
		t.Fatalf("a store that is down: %d %q", r.code, r.stderr)
	}
	users.failGet = nil

	if r := runCLI(t, deps, "", "add", "bob", "--group", "k9w:viewer", "--password"); r.code != 1 || !strings.Contains(r.stderr, "no password on stdin") {
		t.Fatalf("no password: %d %q", r.code, r.stderr)
	}

	// Another process made the account between the check and the write.
	users.failCreate = store.ErrExists
	if r := runCLI(t, deps, "", "add", "bob", "--group", "k9w:viewer"); r.code != 1 || !strings.Contains(r.stderr, `user "bob" already exists`) {
		t.Fatalf("a race: %d %q", r.code, r.stderr)
	}
	users.failCreate = errors.New("test: write failed")
	if r := runCLI(t, deps, "", "add", "bob", "--group", "k9w:viewer"); r.code != 1 || !strings.Contains(r.stderr, "write failed") {
		t.Fatalf("a failed write: %d %q", r.code, r.stderr)
	}
	users.failCreate = nil

	c4ANoEntropy(t)
	if r := runCLI(t, deps, "", "add", "bob", "--group", "k9w:viewer"); r.code != 1 || !strings.Contains(r.stderr, errC4ANoEntropy.Error()) {
		t.Fatalf("no entropy: %d %q", r.code, r.stderr)
	}
}

func TestC4ACLIAddLinkPointsToLocalhostWithANoteWhenNothingSaysOtherwise(t *testing.T) {
	_, _, deps := c4ACLIUsers(t)
	r := runCLI(t, deps, "", "add", "bob", "--group", "k9w:viewer")
	if r.code != 0 || !strings.Contains(r.stdout, "  "+defaultLinkBase+"/#enroll=bob.") || !strings.Contains(r.stdout, "replace "+defaultLinkBase+" with it") {
		t.Fatalf("%d %q %q", r.code, r.stdout, r.stderr)
	}
	deps.ExternalURL = "https://k9w.example.test"
	r = runCLI(t, deps, "", "link", "bob")
	if r.code != 0 || !strings.Contains(r.stdout, "  https://k9w.example.test/#enroll=bob.") || strings.Contains(r.stdout, "replace "+defaultLinkBase) {
		t.Fatalf("%d %q %q", r.code, r.stdout, r.stderr)
	}
}

func TestC4ACLILinkRefusesWhatItCannotDo(t *testing.T) {
	_, _, deps := c4ACLIUsers(t)
	if r := runCLI(t, deps, "", "link", "ghost"); r.code != 1 || !strings.Contains(r.stderr, `user "ghost" does not exist`) {
		t.Fatalf("an unknown account: %d %q", r.code, r.stderr)
	}
	c4ANoEntropy(t)
	if r := runCLI(t, deps, "", "link", "ghost"); r.code != 1 || !strings.Contains(r.stderr, errC4ANoEntropy.Error()) {
		t.Fatalf("no entropy: %d %q", r.code, r.stderr)
	}
}

func TestC4ACLIListShowsSecondFactorsAndDisabledAccounts(t *testing.T) {
	_, base, deps := c4ACLIUsers(t)
	c4ACLIAddUser(t, base, store.User{Username: "ann", Groups: []string{"k9w:viewer"}, TOTP: store.TOTP{Enabled: true}})
	c4ACLIAddUser(t, base, store.User{Username: "bob", Groups: []string{"k9w:viewer"}, Disabled: true})
	r := runCLI(t, deps, "", "list")
	rows := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(r.stdout), "\n")[1:] {
		f := strings.Fields(line)
		rows[f[0]] = strings.Join(f[1:], " ")
	}
	if rows["ann"] != "k9w:viewer yes 0 0 enabled" || rows["bob"] != "k9w:viewer no 0 0 disabled" {
		t.Fatalf("rows: %v", rows)
	}
}

func TestC4ACLIReportsWhatItCouldNotCleanUp(t *testing.T) {
	_, base, deps := c4ACLIUsers(t)
	c4ACLIAddUser(t, base, store.User{Username: "bob", Groups: []string{"k9w:viewer"}})
	logins := newFlaky()
	logins.down = true
	deps.Logins, deps.LoginsKey = logins, []byte("k9w-test-csrf-key")
	deps.AccountEnded = func(context.Context, string, string) error { return errors.New("test: assistant store down") }

	r := runCLI(t, deps, "", "reset-2fa", "bob")
	if r.code != 0 {
		t.Fatalf("a clean-up that fails is not fatal: %d %q", r.code, r.stderr)
	}
	for _, want := range []string{"the sign-in waits of bob could not be cleared", "the stored assistant conversations of bob could not be deleted: test: assistant store down"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr lacks %q: %q", want, r.stderr)
		}
	}
}

// --- stdin ------------------------------------------------------------------

type c4AEmptyReader struct{ calls int }

func (r *c4AEmptyReader) Read([]byte) (int, error) { r.calls++; return 0, nil }

func TestC4ANoPasswordOnStdinStopsAtAReaderWithNothingToGive(t *testing.T) {
	if err := noPasswordOnStdin(nil); err != nil {
		t.Fatalf("nil: %v", err)
	}
	r := &c4AEmptyReader{}
	if err := noPasswordOnStdin(r); err != nil || r.calls != 1 {
		t.Fatalf("empty reader: %v after %d reads", err, r.calls)
	}
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := noPasswordOnStdin(f); err != nil {
		t.Fatalf("a closed file: %v", err)
	}
}

func TestC4AReadLineReportsAReadError(t *testing.T) {
	boom := errors.New("test: read failed")
	if _, err := readLine(io.MultiReader(strings.NewReader("abc"), iotest.ErrReader(boom))); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}

// --- opening the stores -------------------------------------------------------

// c4ACLIBackends makes the CLI open the given backends instead of files or Secrets.
func c4ACLIBackends(t *testing.T, ub, kb, lb store.Backend, err error) {
	t.Helper()
	prev := cliBackends
	cliBackends = func(string) (store.Backend, store.Backend, store.Backend, error) { return ub, kb, lb, err }
	t.Cleanup(func() { cliBackends = prev })
}

func TestC4AOpenUsersReportsWhatCannotBeOpened(t *testing.T) {
	ctx := context.Background()
	var out, errb bytes.Buffer
	run := func() int {
		out.Reset()
		errb.Reset()
		return RunUserCommand(ctx, []string{"list"}, strings.NewReader(""), &out, &errb, CLIDeps{Auditor: &audit.Recorder{}})
	}

	c4ACLIBackends(t, nil, nil, nil, errors.New("test: no backend"))
	if code := run(); code != 1 || !strings.Contains(errb.String(), "no backend") {
		t.Fatalf("no backend: %d %q", code, errb.String())
	}

	down := newFlaky()
	down.down = true
	c4ACLIBackends(t, store.NewMemoryBackend(), down, store.NewMemoryBackend(), nil)
	if code := run(); code != 1 || !strings.Contains(errb.String(), "reading the keys") {
		t.Fatalf("keys down: %d %q", code, errb.String())
	}

	// The keys can be read to make the stores, then not again for the lock.
	keys := newFlaky()
	keys.set(func(f *flaky) { f.Backend = &c4AFailAfterSave{Backend: f.Backend} })
	c4ACLIBackends(t, store.NewMemoryBackend(), keys, store.NewMemoryBackend(), nil)
	if code := run(); code != 1 || !strings.Contains(errb.String(), "reading the keys") || !keys.Backend.(*c4AFailAfterSave).saved {
		t.Fatalf("keys down for the lock: %d %q", code, errb.String())
	}
}

// c4AFailAfterSave answers every read after the first write with an error.
type c4AFailAfterSave struct {
	store.Backend
	saved bool
}

func (b *c4AFailAfterSave) Load(ctx context.Context) (store.Snapshot, error) {
	if b.saved {
		return store.Snapshot{}, errBackendDown
	}
	return b.Backend.Load(ctx)
}

func (b *c4AFailAfterSave) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	b.saved = true
	return b.Backend.Save(ctx, base, data)
}

func TestC4ACLISaysWhichRecordFailsItsIntegrityCheck(t *testing.T) {
	file := filepath.Join(t.TempDir(), "users.json")
	deps := CLIDeps{PasswordParams: testParams}
	if r := runCLI(t, deps, "", "add", "bob", "--group", "k9w:viewer", "--users-file", file); r.code != 0 {
		t.Fatalf("add: %d %s", r.code, r.stderr)
	}
	// Someone edits the file behind k9w's back.
	b := store.NewFileBackend(file)
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{}
	for k, v := range snap.Data {
		data[k] = bytes.ReplaceAll(v, []byte("k9w:viewer"), []byte("k9w:editor"))
	}
	if err := b.Save(context.Background(), snap, data); err != nil {
		t.Fatal(err)
	}

	// The notice goes to the process's stderr.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	prev := os.Stderr
	os.Stderr = pw
	r := runCLI(t, deps, "", "list", "--users-file", file)
	os.Stderr = prev
	pw.Close()
	notice, _ := io.ReadAll(pr)
	pr.Close()
	if r.code != 0 || !strings.Contains(string(notice), `the record of "bob" fails its integrity check`) {
		t.Fatalf("code %d notice %q", r.code, notice)
	}
	if !strings.Contains(r.stdout, "disabled") {
		t.Fatalf("an account that fails its check is shown disabled: %q", r.stdout)
	}
}
