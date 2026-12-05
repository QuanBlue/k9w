package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/roles"
	"github.com/QuanBlue/k9w/internal/store"
)

// CLIDeps are the dependencies of RunUserCommand. All fields are optional.
type CLIDeps struct {
	// Users, when set, is used as is (tests, or a caller that already
	// built the store). Otherwise --users-file selects a file store, and
	// without it the in-cluster Secret k9w-users is used.
	Users store.Users
	// Auditor receives one event per command. Default: JSON lines on
	// stderr. In a pod, pass a writer to the container log (for example
	// /proc/1/fd/1), because the stdout of `kubectl exec` is not logged.
	Auditor audit.Auditor
	// AllowedGroups is the allowlist, the same as the server's; nil means
	// DefaultGroups.
	AllowedGroups []string
	// PasswordParams for new hashes; zero means DefaultPasswordParams.
	PasswordParams PasswordParams
	// Now is the clock for audit events.
	Now func() time.Time
	// AccountEnded, when set, runs after disable, reset-2fa and delete with
	// the --users-file in effect ("" in a cluster): it deletes the account's
	// stored assistant conversations. Its error is reported, not fatal.
	AccountEnded func(ctx context.Context, usersFile, username string) error
	// AccountDeleted, when set, runs after delete, like AccountEnded: it removes
	// the account's rows from the access tables of the clusters, so that an
	// account created later under the same name does not inherit them. Its
	// error is reported with what is left, not fatal.
	AccountDeleted func(ctx context.Context, usersFile, username string) error
	// Logins and LoginsKey, when Users is given, are the store of the sign-in
	// limits and the CSRF key it is keyed with, for unlock, passwd and
	// reset-2fa. Without Users they come from --users-file (logins.json next
	// to it) or the Secret k9w-logins; with Users and no Logins those commands
	// leave the waits alone.
	Logins    store.Backend
	LoginsKey []byte
	// ExternalURL is where the server is reached (K9W_EXTERNAL_URL), for the
	// enrollment links of add and link; --url overrides it, and without either
	// it is http://localhost:8080.
	ExternalURL string
}

// defaultLinkBase is where a local k9w listens when nothing says otherwise.
const defaultLinkBase = "http://localhost:8080"

const userUsage = `usage: k9w user <command> [--users-file PATH] ...

commands:
  add <name> --group GROUP [--group GROUP ...] [--url URL]     create a user; prints a one-time enrollment link
  add <name> --group GROUP --password [--temporary]            create a user; password from stdin instead
  link <name> [--url URL]                      replace the password with a new one-time link; ends sessions
  list                                         list users
  passwd <name> [--temporary]                  set a new password; password from stdin
  disable <name>                               block login and end sessions
  enable <name>                                allow login again
  reset-2fa <name>                             remove TOTP, passkeys and recovery codes; end sessions
  unlock <name>                                clear the sign-in waits of the name
  delete <name>                                delete the user

An enrollment link lets its owner choose a password and set up a second factor.
It works once, for 72 hours. --url (default $K9W_EXTERNAL_URL, else
http://localhost:8080) is the address of this k9w.

link, passwd and reset-2fa also clear the sign-in waits of the name.
With --temporary the user must choose a new password at the first login.
The password is read from stdin: asked twice without echo on a terminal,
read as one line otherwise. It is never accepted as a flag or variable.
Without --users-file the Secret k9w-users in the pod's namespace is used.
`

type cliArgs struct {
	cmd       string
	name      string
	groups    []string
	usersFile string
	// temporary: the user must change the password at the next login.
	temporary bool
	// password: add takes a password from stdin instead of making a link.
	password bool
	// url is the address the enrollment link points to.
	url string
}

func parseUserArgs(args []string) (cliArgs, error) {
	var a cliArgs
	var pos []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			pos = append(pos, arg)
			continue
		}
		key, val, hasVal := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if key == "temporary" || key == "password" {
			on := false
			switch {
			case !hasVal, val == "true":
				on = true
			case val == "false":
			default:
				return a, fmt.Errorf("flag --%s: invalid value %q", key, val)
			}
			if key == "temporary" {
				a.temporary = on
			} else {
				a.password = on
			}
			continue
		}
		switch key {
		case "h", "help":
			return a, errHelp
		case "group", "users-file", "url":
		default:
			return a, fmt.Errorf("unknown flag %s", arg)
		}
		if !hasVal {
			if i+1 >= len(args) {
				return a, fmt.Errorf("flag --%s needs a value", key)
			}
			i++
			val = args[i]
		}
		switch key {
		case "group":
			a.groups = append(a.groups, val)
		case "url":
			if !strings.HasPrefix(val, "https://") && !strings.HasPrefix(val, "http://") {
				return a, errors.New("flag --url needs an http:// or https:// address")
			}
			a.url = val
		default:
			if val == "" {
				// An empty path would select the in-cluster Secret although the
				// flag asks for a file.
				return a, errors.New("flag --users-file needs a non-empty path")
			}
			a.usersFile = val
		}
	}
	if len(pos) == 0 {
		return a, errors.New("missing command")
	}
	a.cmd = pos[0]
	want := 1
	if a.cmd == "list" {
		want = 0
	}
	if len(pos)-1 != want {
		return a, fmt.Errorf("%s: wrong number of arguments", a.cmd)
	}
	if want == 1 {
		a.name = pos[1]
	}
	if len(a.groups) > 0 && a.cmd != "add" {
		return a, errors.New("--group is only valid with add")
	}
	if a.temporary && a.cmd != "add" && a.cmd != "passwd" {
		return a, errors.New("--temporary is only valid with add and passwd")
	}
	if a.password && a.cmd != "add" {
		return a, errors.New("--password is only valid with add")
	}
	if a.url != "" && (a.cmd != "add" && a.cmd != "link" || a.password || a.temporary) {
		return a, errors.New("--url is only valid with link, and with add when it makes a link")
	}
	return a, nil
}

var errHelp = errors.New("help")

// RunUserCommand implements `k9w user ...` (spec 8.6). args are the
// arguments after "user". It returns the process exit code: 0 success,
// 1 failure, 2 usage error. Passwords and hashes are never printed.
func RunUserCommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, deps CLIDeps) int {
	a, err := parseUserArgs(args)
	if errors.Is(err, errHelp) {
		fmt.Fprint(stdout, userUsage)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "k9w user: %v\n\n%s", err, userUsage)
		return 2
	}
	switch a.cmd {
	case "add", "link", "list", "passwd", "disable", "enable", "reset-2fa", "unlock", "delete":
	default:
		fmt.Fprintf(stderr, "k9w user: unknown command %q\n\n%s", a.cmd, userUsage)
		return 2
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Auditor == nil {
		deps.Auditor = audit.New(stderr)
	}
	users := deps.Users
	if users == nil {
		var o opened
		if o, err = openUsers(a.usersFile); err != nil {
			fmt.Fprintf(stderr, "k9w user: %v\n", err)
			return 1
		}
		users, deps.Logins, deps.LoginsKey = o.users, o.logins, o.csrf
		// A restore replaces the accounts and the keys: a change made now
		// would be overwritten, or signed with a key about to go.
		if l := o.lock; a.cmd != "list" && l != nil && !l.Stale(deps.Now()) {
			fmt.Fprintf(stderr, "k9w user %s: a restore is replacing the state (the keys hold its lock); try again when it ends, or remove a lock left behind with 'k9w restore --unlock'\n", a.cmd)
			return 1
		}
	}
	c := &cli{ctx: ctx, args: a, users: users, deps: deps, stdin: stdin, stdout: stdout, stderr: stderr}
	if err := c.run(a); err != nil {
		fmt.Fprintf(stderr, "k9w user %s: %v\n", a.cmd, err)
		return 1
	}
	return 0
}

// opened is what openUsers found: the users, and the sign-in limits with the
// key they are kept under.
type opened struct {
	users  store.Users
	logins store.Backend
	csrf   []byte
	// lock is the restore lock the keys held when they were read, or nil.
	lock *store.RestoreLock
}

// The Secret backends of the pod, as variables for the tests.
var (
	inClusterBackends      = store.InClusterBackends
	inClusterSecretBackend = store.InClusterSecretBackend
	// newCLIUserStore makes the signed store of the accounts.
	newCLIUserStore = store.NewUserStoreWithKeys
)

// cliBackends opens the backends of the users, the keys and the sign-in
// limits: files next to usersFile, or the Secrets of the pod's namespace. A
// variable for the tests.
var cliBackends = func(usersFile string) (ub, kb, lb store.Backend, err error) {
	if usersFile != "" {
		return store.NewFileBackend(usersFile), store.NewFileBackend(store.DefaultKeysFile(usersFile)),
			store.NewFileBackend(store.DefaultLoginsFile(usersFile)), nil
	}
	uc, kc, err := inClusterBackends("")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("not in a cluster (use --users-file for local use): %w", err)
	}
	lc, err := inClusterSecretBackend("", store.LoginsSecretName)
	if err != nil {
		return nil, nil, nil, err
	}
	return uc, kc, lc, nil
}

func openUsers(usersFile string) (opened, error) {
	ub, kb, lb, err := cliBackends(usersFile)
	if err != nil {
		return opened{}, err
	}
	// The records are signed with the integrity key, so the CLI needs the keys
	// too; a record it wrote without a MAC would be refused by the server.
	keys, err := store.LoadOrCreateKeys(context.Background(), kb)
	if err != nil {
		return opened{}, fmt.Errorf("reading the keys: %w", err)
	}
	users, err := newCLIUserStore(ub, keys, func(name string) {
		fmt.Fprintf(os.Stderr, "k9w user: the record of %q fails its integrity check (changed outside k9w)\n", name)
	})
	if err != nil {
		return opened{}, err
	}
	o := opened{users: users, logins: lb, csrf: keys.CSRF}
	snap, err := kb.Load(context.Background())
	if err != nil {
		return opened{}, fmt.Errorf("reading the keys: %w", err)
	}
	if l, ok := store.ReadRestoreLock(snap.Data); ok {
		o.lock = &l
	}
	return o, nil
}

type cli struct {
	ctx    context.Context
	args   cliArgs
	users  store.Users
	deps   CLIDeps
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

var cliActions = map[string]audit.Action{
	"add": audit.UserAdd, "link": audit.UserLink, "list": audit.UserList, "passwd": audit.UserPasswd,
	"disable": audit.UserDisable, "enable": audit.UserEnable,
	"reset-2fa": audit.UserReset2FA, "delete": audit.UserDelete, "unlock": audit.UserUnlock,
}

func (c *cli) run(a cliArgs) error {
	err := c.dispatch(a)
	outcome := audit.Success
	if err != nil {
		outcome = audit.Failure
	}
	name := a.name
	if store.ValidateUsername(name) != nil {
		name = ""
	}
	// User is empty: the actor is whoever ran the command, which the
	// Kubernetes audit log records for the exec.
	c.deps.Auditor.Record(audit.Event{Time: c.deps.Now(), Action: cliActions[a.cmd], Resource: "users", Name: name, Outcome: outcome})
	return err
}

func notFound(err error, name string) error {
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("user %q does not exist", name)
	}
	return err
}

func (c *cli) dispatch(a cliArgs) error {
	if a.cmd != "list" {
		if err := store.ValidateUsername(a.name); err != nil {
			return err
		}
	}
	switch a.cmd {
	case "add":
		return c.add(a)
	case "list":
		return c.list()
	case "link":
		return c.link(a)
	case "passwd":
		pw, err := readNewPassword(c.stdin, c.stderr, a.name)
		if err != nil {
			return err
		}
		h, err := hashPasswordFn(pw, c.deps.PasswordParams)
		if err != nil {
			return err
		}
		return c.unlocked(c.update(a.name, "password changed; existing sessions ended", func(u *store.User) {
			u.PasswordHash = h
			u.Enroll = nil
			u.MustChangePassword = a.temporary
			u.SessionEpoch++
		}))
	case "disable":
		return c.ended(c.update(a.name, "disabled; existing sessions ended", func(u *store.User) {
			u.Disabled = true
			u.SessionEpoch++
		}))
	case "enable":
		return c.update(a.name, "enabled", func(u *store.User) { u.Disabled = false })
	case "reset-2fa":
		return c.unlocked(c.ended(c.update(a.name, "TOTP, passkeys and recovery codes removed; existing sessions ended", func(u *store.User) {
			removeSecondFactors(u)
			u.SessionEpoch++
		})))
	case "unlock":
		if c.deps.Logins == nil {
			return errors.New("no store of the sign-in limits here")
		}
		found, err := ClearSignInDelays(c.ctx, c.deps.Logins, c.deps.LoginsKey, a.name)
		if err != nil {
			return fmt.Errorf("clearing the sign-in waits: %w", err)
		}
		if found {
			fmt.Fprintf(c.stdout, "user %s: sign-in waits cleared; a running server applies it within a few seconds\n", a.name)
		} else {
			fmt.Fprintf(c.stdout, "user %s: no sign-in waits\n", a.name)
		}
		return nil
	case "delete":
		if err := c.users.Delete(c.ctx, a.name); err != nil {
			return notFound(err, a.name)
		}
		fmt.Fprintf(c.stdout, "user %s deleted\n", a.name)
		c.droppedFromClusters()
		return c.ended(nil)
	}
	return fmt.Errorf("unknown command %q", a.cmd)
}

func (c *cli) add(a cliArgs) error {
	if len(a.groups) == 0 {
		return errors.New("at least one --group is required")
	}
	// Scripts of older releases: k9w:admin is k9w:super-admin, k9w:app-admin is gone.
	if groups, changed := roles.MigrateGroups(a.groups); changed {
		fmt.Fprintf(c.stderr, "k9w user add: note: k9w:admin is now %s and k9w:app-admin is gone (give a cluster-admin row in a cluster's access table instead): groups %s\n", roles.SuperAdmin, strings.Join(groups, ","))
		if len(groups) == 0 {
			return errors.New("k9w:app-admin was the only group: give another --group")
		}
		a.groups = groups
	}
	gp, err := NewGroupPolicy(c.deps.AllowedGroups)
	if err != nil {
		return err
	}
	if err := gp.Validate(a.groups); err != nil {
		return err
	}
	_, err = c.users.Get(c.ctx, a.name)
	if err == nil {
		return fmt.Errorf("user %q already exists", a.name)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	// --temporary is about a password the operator chose, so it implies one.
	u := store.User{Username: a.name, Groups: a.groups}
	var token string
	if a.password || a.temporary {
		pw, err := readNewPassword(c.stdin, c.stderr, a.name)
		if err != nil {
			return err
		}
		if u.PasswordHash, err = hashPasswordFn(pw, c.deps.PasswordParams); err != nil {
			return err
		}
		u.MustChangePassword = a.temporary
	} else {
		if err := noPasswordOnStdin(c.stdin); err != nil {
			return err
		}
		if token, u.Enroll, err = NewEnrollLink(a.name, c.deps.Now()); err != nil {
			return err
		}
	}
	err = c.users.Create(c.ctx, u)
	if errors.Is(err, store.ErrExists) {
		return fmt.Errorf("user %q already exists", a.name)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.stdout, "user %s created with groups %s\n", a.name, strings.Join(a.groups, ","))
	if token != "" {
		c.printLink(a, token, u.Enroll)
	}
	return nil
}

// link gives an existing account a new enrollment link in place of its
// password. The second factor, if any, stays.
func (c *cli) link(a cliArgs) error {
	token, link, err := NewEnrollLink(a.name, c.deps.Now())
	if err != nil {
		return err
	}
	if err := c.unlocked(c.update(a.name, "password replaced by an enrollment link; existing sessions ended", func(u *store.User) {
		setEnrollLink(u, link)
	})); err != nil {
		return err
	}
	c.printLink(a, token, link)
	return nil
}

// printLink writes the only copy of a link to stdout.
func (c *cli) printLink(a cliArgs, token string, link *store.EnrollLink) {
	base, note := a.url, ""
	if base == "" {
		base = c.deps.ExternalURL
	}
	if base == "" {
		base, note = defaultLinkBase, " If k9w is reached at another address, replace "+defaultLinkBase+" with it."
	}
	fmt.Fprintf(c.stdout, "Enrollment link for %s (works once, until %s). Give it to them over a safe channel; it is not shown again.%s\n\n  %s\n\n",
		a.name, link.Expires.Format(time.RFC3339), note, EnrollURL(base, token))
}

// stdinPeek is how long noPasswordOnStdin waits for data on a pipe.
const stdinPeek = 200 * time.Millisecond

// noPasswordOnStdin refuses a password piped to a command that makes a link:
// a script written for older releases must not be silently ignored. It never
// blocks on an open stdin that nobody writes to (an ssh session, a CI step, a
// supervisor): a regular file is read, a pipe or socket only when it has data
// (or its end) within stdinPeek, and a terminal or a character device such as
// /dev/null is not checked at all (D3 of the authorization test).
func noPasswordOnStdin(stdin io.Reader) error {
	if stdin == nil {
		return nil
	}
	ready := func() bool { return true }
	if f, ok := stdin.(*os.File); ok {
		st, err := f.Stat()
		switch {
		case err != nil, term.IsTerminal(int(f.Fd())):
			return nil
		case st.Mode().IsRegular():
		case st.Mode()&(os.ModeNamedPipe|os.ModeSocket) != 0:
			ready = func() bool { return readyWithin(f, stdinPeek) }
		default:
			return nil // a character device (/dev/null), a directory: nothing piped
		}
	}
	b := make([]byte, 1)
	for {
		if !ready() {
			return nil
		}
		n, err := stdin.Read(b)
		if n > 0 && b[0] != '\n' && b[0] != '\r' {
			return errors.New("there is input on stdin, but add now prints a one-time enrollment link and reads no password: pass --password to set the password from stdin")
		}
		if err != nil {
			return nil
		}
		if n == 0 {
			return nil
		}
	}
}

func (c *cli) update(name, msg string, fn func(*store.User)) error {
	_, err := c.users.Update(c.ctx, name, func(u *store.User) error {
		fn(u)
		return nil
	})
	if err != nil {
		return notFound(err, name)
	}
	fmt.Fprintf(c.stdout, "user %s: %s\n", name, msg)
	return nil
}

func (c *cli) list() error {
	us, err := c.users.List(c.ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tGROUPS\tTOTP\tPASSKEYS\tRECOVERY CODES\tSTATUS")
	for _, u := range us {
		totp, status := "no", "enabled"
		if u.TOTP.Enabled {
			totp = "yes"
		}
		if u.Enroll != nil {
			status = "link pending"
			if !c.deps.Now().Before(u.Enroll.Expires) {
				status = "link expired"
			}
		}
		if u.Disabled {
			status = "disabled"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%s\n", u.Username, strings.Join(u.Groups, ","), totp, len(u.Passkeys), len(u.RecoveryCodeHashes), status)
	}
	return tw.Flush()
}

// readNewPassword reads a password from stdin: twice without echo when stdin
// is a terminal, otherwise one line.
func readNewPassword(stdin io.Reader, stderr io.Writer, username string) (string, error) {
	var pw string
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fd := int(f.Fd())
		fmt.Fprint(stderr, "Password: ")
		a, err := term.ReadPassword(fd)
		fmt.Fprintln(stderr)
		if err != nil {
			return "", err
		}
		fmt.Fprint(stderr, "Repeat password: ")
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(stderr)
		if err != nil {
			return "", err
		}
		if string(a) != string(b) {
			return "", errors.New("passwords do not match")
		}
		pw = string(a)
	} else {
		var err error
		if pw, err = readLine(stdin); err != nil {
			return "", err
		}
	}
	if err := CheckPasswordPolicy(username, pw); err != nil {
		return "", err
	}
	return pw, nil
}

// readLine reads up to the first newline, byte by byte so nothing past it is
// consumed, and refuses lines longer than the password limit.
func readLine(r io.Reader) (string, error) {
	var buf []byte
	b := make([]byte, 1)
	for {
		n, err := r.Read(b)
		if n == 1 {
			if b[0] == '\n' {
				break
			}
			buf = append(buf, b[0])
			if len(buf) > MaxPasswordLen+1 {
				return "", errPasswordLong
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	s := strings.TrimSuffix(string(buf), "\r")
	if s == "" {
		return "", errors.New("no password on stdin")
	}
	return s, nil
}

// ended deletes the stored conversations of the account after a change that
// succeeded (err nil) and returns err.
// droppedFromClusters removes the deleted account's rows from the access tables
// of the clusters. When that cannot be done it says what is left: an account
// created later under the same name would get those rows.
func (c *cli) droppedFromClusters() {
	if c.deps.AccountDeleted == nil {
		return
	}
	if e := c.deps.AccountDeleted(c.ctx, c.args.usersFile, c.args.name); e != nil {
		fmt.Fprintf(c.stderr, "k9w user: the rows of %s in the access tables of the clusters were not all removed: %v\n"+
			"  An account created later under this name would inherit them. Remove them in the admin console (Clusters, Access), or delete the account there.\n", c.args.name, e)
	}
}

// unlocked clears the sign-in waits of the account after a change that
// succeeded (err nil) and returns err. A failure to clear them is reported,
// not fatal: they end by themselves.
func (c *cli) unlocked(err error) error {
	if err != nil || c.deps.Logins == nil {
		return err
	}
	if _, e := ClearSignInDelays(c.ctx, c.deps.Logins, c.deps.LoginsKey, c.args.name); e != nil {
		fmt.Fprintf(c.stderr, "k9w user: the sign-in waits of %s could not be cleared: %v (they end by themselves, or run `k9w user unlock %s`)\n", c.args.name, e, c.args.name)
	}
	return nil
}

func (c *cli) ended(err error) error {
	if err != nil || c.deps.AccountEnded == nil {
		return err
	}
	if e := c.deps.AccountEnded(c.ctx, c.args.usersFile, c.args.name); e != nil {
		fmt.Fprintf(c.stderr, "k9w user: the stored assistant conversations of %s could not be deleted: %v\n", c.args.name, e)
	}
	return nil
}
