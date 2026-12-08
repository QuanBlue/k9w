package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/objbackup"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
	"golang.org/x/term"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const backupUsage = `Usage:
  k9w backup  [--out FILE|-] [--passphrase-file FILE|-] [--include-conversations] [where]
  k9w restore --in FILE|- [--passphrase-file FILE|-] [--dry-run] [--yes-i-typed WORD]
              [--safety-out FILE|-] [--no-cluster-check] [--force] [where]
  k9w restore --unlock [where]

A backup holds every key, account, cluster credential, assistant setting and
API key, the statistics and the assistant's usage counts, encrypted with a
passphrase of at least 16 characters (argon2id, XChaCha20-Poly1305). Keep the
passphrase apart from the file: there is no other way to open it. The stored
AI conversations are left out unless --include-conversations: with them, the
file and its passphrase give every user's conversations.

A restore REPLACES EVERYTHING with the backup, after checking it (format,
integrity, k9w version) and showing what changes. Everyone is signed out.
Before it writes, it saves the current state as a safety backup with the same
passphrase. --dry-run checks and shows, and writes nothing. The confirmation
is the namespace in a cluster, "restore" in local mode (--yes-i-typed for
scripts). --unlock removes the lock a restore that died left behind.
--force restores a safety backup whose content fails the checks (it holds a
damaged state as it was); user records that do not verify stay refused.

A restore trusts the file completely: it installs the backup's keys and
cluster credentials. Restore only files you made or trust; the preview says
whether the file comes from this installation.

Where (one of):
  --users-file FILE         local mode: the data directory of FILE (env K9W_USERS_FILE)
  (in a k9w pod)            the pod's namespace, with its ServiceAccount
  --namespace NS [--kubeconfig FILE] [--context NAME]
                            a cluster from outside, with your kubeconfig
                            (needs get and update on the k9w-* Secrets)

The passphrase is asked twice on a terminal (once for a restore), or read from
--passphrase-file (its first line). "--passphrase-file -" reads the first line
of standard input; with "--in -" the backup follows it on standard input:

  (cat pass.txt; cat k9w-backup.k9wb) | kubectl exec -i deploy/k9w -- \
      k9w restore --in - --passphrase-file - --yes-i-typed k9w --safety-out - > safety.k9wb
  kubectl exec -i deploy/k9w -- k9w backup --out - --passphrase-file - < pass.txt > k9w-backup.k9wb
`

// whereFlags are the flags that pick the installation.
type whereFlags struct {
	usersFile, namespace, kubeconfig, context string
}

func (w *whereFlags) add(fs *flag.FlagSet, getenv func(string) string) {
	fs.StringVar(&w.usersFile, "users-file", getenv("K9W_USERS_FILE"), "local mode: the users file (env K9W_USERS_FILE)")
	fs.StringVar(&w.namespace, "namespace", "", "a cluster: the namespace of k9w")
	fs.StringVar(&w.kubeconfig, "kubeconfig", "", "a cluster from outside: the kubeconfig (default: the usual rules)")
	fs.StringVar(&w.context, "context", "", "a cluster from outside: the kubeconfig context")
}

// where is the resolved installation.
type where struct {
	env *backup.Env
	// inPod: the pod's own ServiceAccount; outside: an operator's kubeconfig.
	inPod bool
	np    *clusters.NetPolicy
}

// inClusterConfig and inClusterNamespace read the pod's ServiceAccount; vars
// so that a test can stand in for a pod.
var (
	inClusterConfig    = rest.InClusterConfig
	inClusterNamespace = store.InClusterNamespace
)

func resolveWhere(w whereFlags, getenv func(string) string, stderr io.Writer) (*where, error) {
	allow, err := config.ParseCIDRs(getenv("K9W_CLUSTER_ALLOW_CIDRS"))
	if err != nil {
		return nil, fmt.Errorf("K9W_CLUSTER_ALLOW_CIDRS: %w", err)
	}
	deny, err := config.ParseCIDRs(getenv("K9W_CLUSTER_DENY_CIDRS"))
	if err != nil {
		return nil, fmt.Errorf("K9W_CLUSTER_DENY_CIDRS: %w", err)
	}
	np := &clusters.NetPolicy{Allow: allow, Deny: deny}
	switch {
	case w.usersFile != "":
		uf := config.ExpandHome(w.usersFile, getenv)
		env, err := backup.LocalEnv(uf)
		if err != nil {
			return nil, err
		}
		np.AllowLoopback = true
		// The configuration a server would start with here: the environment
		// and the settings saved in the admin console (not its flags).
		args := []string{"--users-file", uf}
		if f, err := settings.Load(settings.Path(uf)); err == nil {
			args = append(args, f.Overlay()...)
		}
		if cfg, err := config.Load(args, getenv, io.Discard); err == nil {
			env.ExternalURL = cfg.AppURL()
			env.Values, _ = backup.ReferenceValues(cfg)
		}
		return &where{env: env, np: np}, nil
	case w.kubeconfig == "" && w.context == "" && getenv("KUBERNETES_SERVICE_HOST") != "":
		cfg, err := inClusterConfig()
		if err != nil {
			return nil, err
		}
		ns := w.namespace
		if ns == "" {
			if ns, err = inClusterNamespace(); err != nil {
				return nil, err
			}
		}
		env, err := backup.ClusterEnv(cfg, ns)
		if err != nil {
			return nil, err
		}
		if ip, err := netip.ParseAddr(getenv("KUBERNETES_SERVICE_HOST")); err == nil {
			np.Own = append(np.Own, ip)
		}
		// The pod's environment is what the server was started with.
		if c, err := config.Load(nil, getenv, io.Discard); err == nil {
			env.ExternalURL = c.AppURL()
			env.Values, _ = backup.ReferenceValues(c)
		}
		return &where{env: env, inPod: true, np: np}, nil
	case w.namespace != "":
		rules := clientcmd.NewDefaultClientConfigLoadingRules()
		if w.kubeconfig != "" {
			rules.ExplicitPath = w.kubeconfig
		}
		cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: w.context})
		cfg, err := cc.ClientConfig()
		if err != nil {
			return nil, fmt.Errorf("kubeconfig: %w", err)
		}
		env, err := backup.ClusterEnv(cfg, w.namespace)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(stderr, "k9w: namespace %s through the kubeconfig (server %s)\n", w.namespace, cfg.Host)
		return &where{env: env, np: np}, nil
	}
	return nil, errors.New("say where: --users-file FILE (local mode), --namespace NS (a cluster, with your kubeconfig), or run it in the k9w pod")
}

// cliAuditor writes audit lines to stderr and, in a k9w pod, to the container
// log, like 'k9w user'.
func cliAuditor(w *where, stderr io.Writer, containerLog containerLogFunc) (audit.Auditor, func()) {
	out := stderr
	done := func() {}
	if w.inPod {
		if cl, err := containerLog(); err == nil {
			done = func() { _ = cl.Close() }
			out = io.MultiWriter(stderr, cl)
		}
	}
	return audit.New(out), done
}

// readPassphrase reads the passphrase: from file (its first line; "-" is the
// first line of in), else from the terminal (twice when twice is set).
func readPassphrase(file string, in *bufio.Reader, stdin io.Reader, stderr io.Writer, twice bool) (*backup.Passphrase, error) {
	var p string
	switch {
	case file == "-":
		line, err := in.ReadString('\n')
		if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
			return nil, errors.New("cannot read the passphrase from standard input")
		}
		p = strings.TrimRight(line, "\r\n")
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		if st, err := os.Stat(file); err == nil && runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
			fmt.Fprintf(stderr, "k9w: warning: %s can be read by other users (mode %04o); keep a passphrase file at 0600\n", termSafe(file), st.Mode().Perm())
		}
		line, _, _ := strings.Cut(string(b), "\n")
		p = strings.TrimRight(line, "\r")
	default:
		f, ok := stdin.(*os.File)
		if !ok || !term.IsTerminal(int(f.Fd())) {
			return nil, errors.New("no terminal to ask the passphrase on: use --passphrase-file")
		}
		fmt.Fprint(stderr, "Passphrase: ")
		a, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return nil, err
		}
		if twice {
			fmt.Fprint(stderr, "Repeat passphrase: ")
			b, err := term.ReadPassword(int(f.Fd()))
			fmt.Fprintln(stderr)
			if err != nil {
				return nil, err
			}
			if string(a) != string(b) {
				return nil, errors.New("the passphrases do not match")
			}
		}
		p = string(a)
	}
	// twice: a file is being made (backup), not opened.
	if twice {
		return backup.NewExportPassphrase(p)
	}
	return backup.NewPassphrase(p)
}

func isTerminal(f any) bool {
	o, ok := f.(*os.File)
	return ok && term.IsTerminal(int(o.Fd()))
}

// createFile makes a new file with mode 0600; it never replaces one. A var so
// that a test can make the writes to it fail.
var createFile = func(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func parseFlags(fs *flag.FlagSet, args []string) (int, bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, false
		}
		return 2, false
	}
	return 0, true
}

// backupCommand runs `k9w backup`.
func backupCommand(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, containerLog containerLogFunc) int {
	if len(args) > 0 {
		switch args[0] {
		case "keygen":
			return keygenCommand(args[1:], stdout, stderr)
		case "list":
			return listCommand(args[1:], stdout, stderr, getenv)
		}
	}
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, backupUsage+s3Usage) }
	var wf whereFlags
	wf.add(fs, getenv)
	var sf s3Flags
	sf.add(fs, getenv)
	out := fs.String("out", "", "the file to write (default k9w-backup-<UTC time>.k9wb here; - for standard output)")
	to := fs.String("to", "", "upload to object storage instead: s3://BUCKET/KEY, or s3://BUCKET/PREFIX/ for PREFIX/k9w-backup-<UTC time>.k9wb")
	var rflag recipientFlag
	fs.Var(&rflag, "recipient", "encrypt to this age public key (age1...) instead of a passphrase; repeatable")
	passFile := fs.String("passphrase-file", "", "read the passphrase from the first line of this file (- for standard input)")
	withConv := fs.Bool("include-conversations", false, "include the stored AI conversations: whoever holds the file and its passphrase reads every user's conversations")
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "k9w backup: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *to != "" && *out != "" {
		fmt.Fprintln(stderr, "k9w backup: --to and --out exclude each other")
		return 2
	}
	// Recipients: --recipient, or with --to the server's K9W_BACKUP_RECIPIENTS
	// unless a passphrase is asked for.
	rl := []string(rflag)
	if len(rl) == 0 && *to != "" && *passFile == "" {
		if v := strings.TrimSpace(getenv("K9W_BACKUP_RECIPIENTS")); v != "" {
			rl = []string{v}
		}
	}
	if len(rl) > 0 && *passFile != "" {
		fmt.Fprintln(stderr, "k9w backup: --recipient and --passphrase-file exclude each other")
		return 2
	}
	var target *s3Target
	if *to != "" {
		t, err := openS3(*to, &sf, getenv)
		if err != nil {
			fmt.Fprintf(stderr, "k9w backup: %s\n", errText(err))
			return 2
		}
		if t.key == "" || strings.HasSuffix(t.key, "/") {
			t.key += backup.FileName(time.Now())
		}
		target = t
	}
	w, err := resolveWhere(wf, getenv, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "k9w backup: %v\n", err)
		return 2
	}
	if *out == "-" && isTerminal(stdout) {
		fmt.Fprintln(stderr, "k9w backup: standard output is a terminal; redirect it to a file")
		return 2
	}
	var recips []backup.Recipient
	if len(rl) > 0 {
		if recips, err = parseRecipients(rl); err != nil {
			fmt.Fprintf(stderr, "k9w backup: %s\n", errText(err))
			return 2
		}
	} else {
		in := bufio.NewReader(stdin)
		pass, err := readPassphrase(*passFile, in, stdin, stderr, true)
		if err != nil {
			fmt.Fprintf(stderr, "k9w backup: %v\n", err)
			return 2
		}
		recips = []backup.Recipient{pass}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	al, done := cliAuditor(w, stderr, containerLog)
	defer done()

	if target != nil {
		var buf bytes.Buffer
		res, err := backup.Export(ctx, w.env, &buf, backup.ExportOptions{Conversations: *withConv, Version: version, Audit: al, RefuseLocked: true}, recips...)
		if err == nil {
			err = uploadBackup(ctx, target, res, buf.Bytes(), al)
		}
		if err != nil {
			fmt.Fprintf(stderr, "k9w backup: %s\n", errText(err))
			return 1
		}
		c := res.Manifest.Counts
		fmt.Fprintf(stderr, "k9w backup: uploaded %s (%d bytes, sha256 %s)\n  %d users (%d admins), %d clusters, %s, %d API keys; from %s\n",
			target.url(), res.Bytes, res.SHA256, c.Users, c.Admins, c.Clusters, convText(res.Manifest), c.AIKeys, w.env.Label())
		return 0
	}

	name := *out
	var dst io.Writer = stdout
	var f *os.File
	if name != "-" {
		if name == "" {
			name = backup.FileName(time.Now())
		}
		if f, err = createFile(name); err != nil {
			fmt.Fprintf(stderr, "k9w backup: %v\n", err)
			return 1
		}
		dst = f
	}
	res, err := backup.Export(ctx, w.env, dst, backup.ExportOptions{Conversations: *withConv, Version: version, Audit: al, RefuseLocked: true}, recips...)
	if f != nil {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(name)
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "k9w backup: %v\n", err)
		return 1
	}
	c := res.Manifest.Counts
	where := name
	if name == "-" {
		where = "standard output"
	}
	fmt.Fprintf(stderr, "k9w backup: wrote %s (%d bytes, sha256 %s)\n  %d users (%d admins), %d clusters, %s, %d API keys; from %s\n",
		where, res.Bytes, res.SHA256, c.Users, c.Admins, c.Clusters, convText(res.Manifest), c.AIKeys, w.env.Label())
	if res.Manifest.Conversations {
		fmt.Fprintln(stderr, "  The file holds every key of the installation and every user's AI conversations: keep it and the passphrase apart.")
	} else {
		fmt.Fprintln(stderr, "  The file holds every key of the installation: keep it and the passphrase apart.")
	}
	return 0
}

// convText is the conversations of a new backup for the summary line.
func convText(m backup.Manifest) string {
	if !m.Conversations {
		return "no conversations (not included)"
	}
	return fmt.Sprintf("%d conversations", m.Counts.Conversations)
}

// restoreCommand runs `k9w restore`.
func restoreCommand(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, containerLog containerLogFunc) int {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, backupUsage+s3Usage) }
	var wf whereFlags
	wf.add(fs, getenv)
	var sf s3Flags
	sf.add(fs, getenv)
	inPath := fs.String("in", "", "the backup to restore (- for standard input)")
	from := fs.String("from", "", "the backup to restore from object storage: s3://BUCKET/KEY")
	idFile := fs.String("identity", "", "an age identity file (AGE-SECRET-KEY-1...) that opens a backup encrypted to its public key, instead of a passphrase")
	passFile := fs.String("passphrase-file", "", "read the passphrase from the first line of this file (- for standard input)")
	dry := fs.Bool("dry-run", false, "check and show what would change; write nothing")
	typed := fs.String("yes-i-typed", "", "the confirmation: the namespace, or \"restore\" in local mode")
	safetyOut := fs.String("safety-out", "", "where the safety backup of the current state goes (- for standard output)")
	noCheck := fs.Bool("no-cluster-check", false, "do not test the connection to the remote clusters of the backup")
	unlock := fs.Bool("unlock", false, "remove the lock of a restore that died, and nothing else")
	force := fs.Bool("force", false, "restore a safety backup even if its content fails the checks (it holds a damaged state as it was); the file is still authenticated")
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "k9w restore: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	w, err := resolveWhere(wf, getenv, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "k9w restore: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *unlock {
		had, err := backup.Unlock(ctx, w.env)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "k9w restore: %v\n", err)
			return 1
		case had:
			fmt.Fprintln(stderr, "k9w restore: the restore lock was removed; the servers serve again within a few seconds")
		default:
			fmt.Fprintln(stderr, "k9w restore: there was no restore lock")
		}
		return 0
	}
	if (*inPath == "") == (*from == "") {
		fmt.Fprint(stderr, "k9w restore: need --in FILE or --from s3://BUCKET/KEY\n\n"+backupUsage+s3Usage)
		return 2
	}
	if *idFile != "" && *passFile != "" {
		fmt.Fprintln(stderr, "k9w restore: --identity and --passphrase-file exclude each other")
		return 2
	}
	if *safetyOut == "-" && !*dry && isTerminal(stdout) {
		fmt.Fprintln(stderr, "k9w restore: standard output is a terminal; redirect it to a file for the safety backup")
		return 2
	}
	var target *s3Target
	if *from != "" {
		if target, err = openS3(*from, &sf, getenv); err != nil {
			fmt.Fprintf(stderr, "k9w restore: %s\n", errText(err))
			return 2
		}
		if target.key == "" || strings.HasSuffix(target.key, "/") {
			fmt.Fprintln(stderr, "k9w restore: --from needs the key of a backup ('k9w backup list' shows them)")
			return 2
		}
	}
	in := bufio.NewReader(stdin)
	// The identity opens the backup, and the safety backup is encrypted to
	// the key of it that opened it; else the passphrase does both.
	var id backup.Identity
	var recipient backup.Recipient
	var tracked *backup.Tracked
	if *idFile != "" {
		ids, err := readIdentities(*idFile, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "k9w restore: %s\n", errText(err))
			return 2
		}
		tracked = backup.Track(ids)
		id = tracked
	} else {
		pass, err := readPassphrase(*passFile, in, stdin, stderr, false)
		if err != nil {
			fmt.Fprintf(stderr, "k9w restore: %v\n", err)
			return 2
		}
		id, recipient = pass, pass
	}

	// Step 1: decrypt and check; nothing is written.
	var src io.Reader = in
	label := "standard input"
	if target != nil {
		label = target.url()
	} else if *inPath != "-" {
		f, err := os.Open(*inPath)
		if err != nil {
			fmt.Fprintf(stderr, "k9w restore: %v\n", err)
			return 1
		}
		defer f.Close()
		src, label = f, *inPath
	}
	open := backup.Open
	if *force {
		open = backup.OpenSafety
	}
	var b *backup.Bundle
	if target != nil {
		// Streamed from the bucket into the decryption: the ciphertext is
		// never held whole.
		b, err = objbackup.OpenObject(ctx, target.client, target.key, objbackup.MaxFetch, func(r io.Reader) (*backup.Bundle, error) { return open(r, id) })
	} else {
		b, err = open(src, id)
	}
	if err == nil && tracked != nil {
		if tracked.Used() == nil {
			err = backup.ErrNoMatch
		} else {
			recipient = tracked.Used().Recipient()
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "k9w restore: %s: %s\nNothing was written.\n", termSafe(label), errText(err))
		if !*force && contentError(err) {
			fmt.Fprintln(stderr, "A safety backup (written by an earlier restore) of a damaged state can be restored as it was with --force.")
		}
		return 1
	}

	// Step 2: preview.
	pv, err := backup.MakePreview(ctx, b, w.env, backup.PreviewOptions{CheckClusters: !*noCheck, UserAgent: "k9w/" + version, NetPolicy: w.np, Version: version})
	if err != nil {
		fmt.Fprintf(stderr, "k9w restore: %s\nNothing was written.\n", errText(err))
		return 1
	}
	printPreview(stderr, label, b, pv, w.env)
	if *dry {
		fmt.Fprintln(stderr, "\nDry run: nothing was written.")
		return 0
	}

	// Step 3: confirm.
	word := w.env.ConfirmWord()
	if *typed == "" {
		if *inPath == "-" || *passFile == "-" || !isTerminal(stdin) {
			fmt.Fprintf(stderr, "\nk9w restore: confirm with --yes-i-typed %s (no terminal to ask on). Nothing was written.\n", word)
			return 2
		}
		fmt.Fprintf(stderr, "\nThis REPLACES EVERYTHING in %s and signs everyone out.\nType %q to go ahead: ", w.env.Label(), word)
		line, _ := in.ReadString('\n')
		*typed = strings.TrimSpace(line)
	}
	if *typed != word {
		fmt.Fprintf(stderr, "k9w restore: the confirmation is %q, not %q. Nothing was written.\n", word, *typed)
		return 2
	}

	// Steps 4 to 6.
	var safety func() (io.WriteCloser, string, error)
	source := ""
	if target != nil {
		source = "s3"
	}
	if target != nil && *safetyOut == "" {
		// Next to the backup, in PREFIX/safety/.
		safety = objbackup.SafetyWriter(ctx, target.client, target.bucket, bucketPrefix(target.key), time.Now)
	} else if safety, err = safetyOpener(*safetyOut, w, stdout); err != nil {
		fmt.Fprintf(stderr, "k9w restore: %v\nNothing was written.\n", err)
		return 2
	}
	al, done := cliAuditor(w, stderr, containerLog)
	defer done()
	fmt.Fprintln(stderr, "Restoring: lock, safety backup, then every part (about 15 seconds)...")
	res, err := backup.Restore(ctx, b, w.env, backup.RestoreOptions{Recipient: recipient, Safety: safety, Version: version, Audit: al, Source: source})
	if res != nil && res.Safety != "" {
		same := "same passphrase"
		if *idFile != "" {
			same = "encrypted to the identity's public key"
		}
		fmt.Fprintf(stderr, "Safety backup of the state before the restore: %s (sha256 %s, %s)\n", termSafe(res.Safety), res.SafetySHA256, same)
	}
	if err != nil {
		fmt.Fprintf(stderr, "k9w restore: %s\n", errText(err))
		return 1
	}
	fmt.Fprintf(stderr, "Written: %s.\n", strings.Join(res.Written, ", "))
	for _, s := range res.Skipped {
		fmt.Fprintf(stderr, "  not restored: %s\n", termSafe(s))
	}
	if !res.LockReleased {
		fmt.Fprintln(stderr, "  The lock could not be removed; the servers drop it 10 minutes after they saw it ('k9w restore --unlock' removes it now).")
	}
	fmt.Fprintln(stderr, "Running servers reload within a few seconds (they log \"restore: the state was restored; reloading\");")
	fmt.Fprintln(stderr, "one that cannot start with the restored state exits, to be started again by Kubernetes or its service")
	fmt.Fprintln(stderr, "manager. Until then its writes are refused. Everyone signs in again.")
	if w.env.Mode == backup.ModeLocal {
		fmt.Fprintln(stderr, "A local server that is not running uses the restored state when it starts.")
	}
	return 0
}

// safetyOpener says where the safety backup goes: the file given, standard
// output, or by default the data directory (local mode) or the current
// directory (a cluster through a kubeconfig). A pod has no place that
// survives, so there it must be given.
func safetyOpener(out string, w *where, stdout io.Writer) (func() (io.WriteCloser, string, error), error) {
	name := "k9w-safety-" + time.Now().UTC().Format("20060102-150405") + ".k9wb"
	switch {
	case out == "-":
		return func() (io.WriteCloser, string, error) { return writeNopCloser{stdout}, "standard output", nil }, nil
	case out != "":
		name = out
	case w.inPod:
		return nil, errors.New("in a pod the safety backup needs --safety-out - (and standard output redirected to a file): the pod's file system does not survive")
	case w.env.Mode == backup.ModeLocal:
		name = filepath.Join(w.env.Dir, name)
	}
	return func() (io.WriteCloser, string, error) {
		f, err := createFile(name)
		return f, name, err
	}, nil
}

type writeNopCloser struct{ io.Writer }

func (writeNopCloser) Close() error { return nil }

// termSafe escapes the control characters of s but newlines and tabs, and
// the Unicode controls that reorder text: what a backup names (URL,
// namespace, cluster names, errors) cannot drive the terminal.
func termSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == utf8.RuneError:
			fmt.Fprintf(&b, "\\u%04x", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// contentError: the file opened but its content failed a check (not a wrong
// passphrase, a damaged file or a newer format).
func contentError(err error) bool {
	for _, e := range []error{backup.ErrNotBackup, backup.ErrNewFormat, backup.ErrPassphrase, backup.ErrNoMatch, backup.ErrTampered, backup.ErrTruncated, backup.ErrNewer} {
		if errors.Is(err, e) {
			return false
		}
	}
	return true
}

// errText is an error message fit for the terminal.
func errText(err error) string { return termSafe(err.Error()) }

func printPreview(out io.Writer, label string, b *backup.Bundle, pv *backup.Preview, env *backup.Env) {
	var buf bytes.Buffer
	writePreview(&buf, label, b, pv, env)
	_, _ = io.WriteString(out, termSafe(buf.String()))
}

func writePreview(out io.Writer, label string, b *backup.Bundle, pv *backup.Preview, env *backup.Env) {
	checked := "format, every part, integrity with its own keys"
	if pv.Safety && len(pv.Problems) > 0 {
		checked = "format and every part; NOT the content (a safety backup restored with --force)"
	}
	fmt.Fprintf(out, "Backup %s\n  sha256 %s; checked: %s.\n", label, b.FileSHA256, checked)
	switch {
	case pv.SameInstallation:
		fmt.Fprintln(out, "  Made by this installation.")
	case pv.OriginUnproven:
		fmt.Fprintln(out, "  Names this installation, but does NOT prove it was made here (an older k9w did not sign its backups; the ID is public).")
	case pv.Backup.Installation != "":
		fmt.Fprintf(out, "  Made by ANOTHER installation (%s; this one is %s).\n", pv.Backup.Installation, dash(pv.Current.Installation))
	}
	if pv.Safety {
		fmt.Fprintln(out, "  A safety backup (the state an earlier restore replaced).")
	}
	fmt.Fprintln(out)
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	bk, cu := pv.Backup, pv.Current
	where := func(s backup.Summary) string {
		switch {
		case s.Mode == backup.ModeCluster && s.Namespace != "":
			return s.Mode + " (namespace " + s.Namespace + ")"
		case s.Dir != "":
			return s.Mode + " (" + s.Dir + ")"
		}
		return s.Mode
	}
	list := func(s []string) string {
		if len(s) == 0 {
			return "-"
		}
		return strings.Join(s, ", ")
	}
	yes := func(v bool) string {
		if v {
			return "yes"
		}
		return "-"
	}
	fmt.Fprintln(tw, "\tBACKUP\tHERE NOW")
	fmt.Fprintf(tw, "made by\tk9w %s, %s\tk9w %s\n", dash(bk.Version), bk.Created.UTC().Format(time.RFC3339), dash(cu.Version))
	fmt.Fprintf(tw, "mode\t%s\t%s\n", where(bk), where(cu))
	// The CLI sees the environment and settings.json, not the flags a server
	// was started with: say so rather than show "-" as if none were set.
	here := cu.ExternalURL
	if here == "" {
		here = "not known"
	}
	fmt.Fprintf(tw, "external URL\t%s\t%s\n", dash(bk.ExternalURL), here)
	fmt.Fprintf(tw, "users (admins)\t%d (%d)\t%d (%d)\n", bk.Users, bk.Admins, cu.Users, cu.Admins)
	fmt.Fprintf(tw, "remote clusters\t%d\t%d\n", bk.Clusters, cu.Clusters)
	if pv.NoConversations {
		fmt.Fprintf(tw, "AI conversations\tnot in this backup\t%d (deleted)\n", cu.Conversations)
	} else {
		fmt.Fprintf(tw, "AI conversations\t%d\t%d\n", bk.Conversations, cu.Conversations)
	}
	fmt.Fprintf(tw, "AI providers\t%s\t%s\n", list(bk.AIProviders), list(cu.AIProviders))
	fmt.Fprintf(tw, "AI API keys\t%d\t%d\n", bk.AIKeys, cu.AIKeys)
	fmt.Fprintf(tw, "settings.json\t%s\t%s\n", yes(bk.Settings), yes(cu.Settings))
	_ = tw.Flush()
	if bk.ExternalURL != "" && cu.ExternalURL == "" {
		fmt.Fprintln(out, "\nThe address of this installation is not known here (set K9W_EXTERNAL_URL to compare). Passkeys work only at the address they were registered on.")
	}
	var acts []string
	for _, p := range pv.Parts {
		if p.Action != "replace" {
			acts = append(acts, p.Name+" "+p.Action)
		}
	}
	fmt.Fprintf(out, "\nEvery part is replaced")
	if len(acts) > 0 {
		fmt.Fprintf(out, "; besides: %s", strings.Join(acts, ", "))
	}
	fmt.Fprintln(out, ".")
	if len(pv.Reach) > 0 {
		fmt.Fprintln(out, "\nRemote clusters of the backup, tested from here:")
		for _, r := range pv.Reach {
			st := "answers"
			if !r.OK {
				st = "does not answer: " + r.Error
			}
			fmt.Fprintf(out, "  %s (%s): %s\n", r.ID, r.Name, st)
		}
		if pv.ReachNotChecked > 0 {
			fmt.Fprintf(out, "  %d more not tested (a check tests at most %d, within %d s)\n", pv.ReachNotChecked, backup.MaxReachChecks, int(backup.ReachDeadline/time.Second))
		}
	}
	if b.Values != nil {
		if env.Values == nil {
			fmt.Fprintln(out, "\nReference values: in the backup, but this installation's are unknown from here (not applied anyway).")
		} else if len(pv.ValuesDiff) == 0 {
			fmt.Fprintln(out, "\nReference values: the same as here.")
		} else {
			fmt.Fprintln(out, "\nReference values that differ (current -> backup; a restore never applies them):")
			for _, d := range pv.ValuesDiff {
				fmt.Fprintf(out, "  %s\n", d)
			}
		}
	}
	if len(pv.Warnings) > 0 {
		fmt.Fprintln(out, "\nWarnings:")
		for _, w := range pv.Warnings {
			fmt.Fprintf(out, "  - %s\n", w)
		}
	}
}
