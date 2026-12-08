package clusters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// CLIDeps are the dependencies of RunCommand. All fields are optional.
type CLIDeps struct {
	// Registry, when set, is used as is (tests). Otherwise --users-file selects
	// the file store (clusters.json next to the users file, sealed with the key
	// in users.keys.json), and without it the in-cluster Secrets are used.
	Registry *Registry
	// Auditor receives one event per change. Default: JSON lines on stderr.
	Auditor audit.Auditor
	// Groups is the impersonation allowlist (K9W_GROUPS, as for the server);
	// nil is the default groups.
	Groups []string
	// Install is the install name of the server (K9W_INSTALL_NAME; in a pod its
	// namespace): the user k9w:install:<name> the connection test asks about and
	// the RBAC manifest names. "" is the default name, "local".
	Install string
	// Allow and Deny are the --cluster-allow-cidrs and --cluster-deny-cidrs of
	// the server; Own is k9w's own cluster address when it runs in a cluster.
	Allow, Deny []netip.Prefix
	Own         []netip.Addr
	// Now is the clock for audit events.
	Now func() time.Time
}

const clusterUsage = `usage: k9w cluster <command> [--users-file PATH] ...

commands:
  list                                       list the clusters added on the web or here
  add --id ID --kubeconfig FILE [--context C] [--name NAME] [--groups a,b]
      [--label L] [--color C]
      [--insecure] [--force]                 add a cluster; it is tested first (--force skips the test)
  delete <id>                                delete a cluster
  test <id>                                  test the connection of a stored cluster
  test --kubeconfig FILE [--context C] [--insecure]
                                             test a kubeconfig without saving it
  access <id> [--set FILE]                   show the access table of a cluster ("default" is
                                             k9w's own); --set replaces it with the JSON array
                                             in FILE ("-": standard input), as the admin console does
  look <id> [--label L] [--color C]          show the label and colour of a cluster ("default" is
                                             k9w's own), or set them ("" removes one)
  rbac <id>                                  print the RBAC manifest of a cluster's access table, as
                                             Admin > Clusters > y does (impersonation mode)

The kubeconfig is checked as on the web: no exec plugin, no file reference, no
proxy. Its credentials are sealed with the key in the keys file next to the
users file. --groups limits the cluster to those k9w groups (default: all);
--insecure accepts an http server or insecure-skip-tls-verify.
A label (at most 16 of A-Z, a-z, 0-9, space, '.', '_' and '-') and a colour (red, orange,
yellow, green, blue or magenta) tell a cluster apart in the header and in ":ctx".
An access entry is {"subject":"user"|"group","name":N,"role":"viewer"|"editor"|"admin"|"custom"|"cluster-admin",
"namespaces":[...]} (empty: all namespaces) or with "none":true (no namespace yet).
Without --users-file the Secrets of the pod's namespace (k9w-clusters, k9w-keys) are used.
A running k9w reads the clusters when it starts: restart it to pick up a change made here.
`

type cliArgs struct {
	cmd, id, name, kubeconfig, context, usersFile, set string
	groups                                             *[]string
	label, color                                       *string
	insecure, force                                    bool
}

func parseArgs(args []string) (cliArgs, error) {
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
		switch key {
		case "h", "help":
			return a, errHelp
		case "insecure", "force":
			if hasVal {
				b, err := strconv.ParseBool(val)
				if err != nil {
					return a, fmt.Errorf("flag --%s: %q is not true or false", key, val)
				}
				if key == "insecure" {
					a.insecure = b
				} else {
					a.force = b
				}
			} else if key == "insecure" {
				a.insecure = true
			} else {
				a.force = true
			}
			continue
		case "id", "name", "kubeconfig", "context", "groups", "users-file", "set", "label", "color":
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
		case "label":
			v := val
			a.label = &v
		case "color":
			v := val
			a.color = &v
		case "id":
			a.id = val
		case "name":
			a.name = val
		case "kubeconfig":
			a.kubeconfig = val
		case "set":
			if val == "" {
				return a, errors.New("flag --set needs a file, or - for standard input")
			}
			a.set = val
		case "context":
			a.context = val
		case "users-file":
			if val == "" {
				return a, errors.New("flag --users-file needs a non-empty path")
			}
			a.usersFile = val
		case "groups":
			gs := []string{}
			for _, g := range strings.Split(val, ",") {
				if g = strings.TrimSpace(g); g != "" {
					gs = append(gs, g)
				}
			}
			a.groups = &gs
		}
	}
	if len(pos) == 0 {
		return a, errors.New("missing command")
	}
	a.cmd = pos[0]
	want := 0
	if a.cmd == "delete" || a.cmd == "access" || a.cmd == "look" || a.cmd == "rbac" {
		want = 1
	}
	if a.cmd == "test" && a.kubeconfig == "" {
		want = 1
	}
	if len(pos)-1 != want {
		return a, fmt.Errorf("%s: wrong number of arguments", a.cmd)
	}
	if want == 1 {
		a.id = pos[1]
	}
	return a, nil
}

var errHelp = errors.New("help")

// RunCommand implements `k9w cluster ...`. args are the arguments after
// "cluster". It returns the process exit code: 0 success, 1 failure, 2 usage
// error. Credentials are never printed.
func RunCommand(ctx context.Context, args []string, stdout, stderr io.Writer, deps CLIDeps) int {
	a, err := parseArgs(args)
	if errors.Is(err, errHelp) {
		fmt.Fprint(stdout, clusterUsage)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "k9w cluster: %v\n\n%s", err, clusterUsage)
		return 2
	}
	switch a.cmd {
	case "list", "add", "delete", "test", "access", "look", "rbac":
	default:
		fmt.Fprintf(stderr, "k9w cluster: unknown command %q\n\n%s", a.cmd, clusterUsage)
		return 2
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Auditor == nil {
		deps.Auditor = audit.New(stderr)
	}
	c := &cli{ctx: ctx, deps: deps, stdout: stdout, stderr: stderr}
	if c.reg = deps.Registry; c.reg == nil {
		if c.reg, err = openRegistry(ctx, a.usersFile, deps); err != nil {
			fmt.Fprintf(stderr, "k9w cluster: %v\n", err)
			return 1
		}
	}
	if err := c.run(a); err != nil {
		fmt.Fprintf(stderr, "k9w cluster %s: %v\n", a.cmd, err)
		return 1
	}
	return 0
}

// DropUserFromStores removes the rows that name the account username from the
// access table of every cluster in the stores of the mode: the files next to
// usersFile, or the Secrets of the pod's namespace when usersFile is "". It is
// what the admin console does when it deletes an account (Registry.DropUser), for
// `k9w user delete`.
func DropUserFromStores(ctx context.Context, usersFile, username string, deps CLIDeps) error {
	r := deps.Registry
	if r == nil {
		var err error
		if r, err = openRegistry(ctx, usersFile, deps); err != nil {
			return err
		}
	}
	return r.DropUser(ctx, username)
}

// inClusterBackends and inClusterClustersBackend open Kubernetes Secret
// backends; tests replace them since unit tests do not run in a pod.
var (
	inClusterBackends = func(ns string) (store.Backend, store.Backend, error) {
		return store.InClusterBackends(ns)
	}
	inClusterClustersBackend = func(ns string) (store.Backend, error) {
		return store.InClusterClustersBackend(ns)
	}
)

// openRegistry opens the stores of the mode and loads the clusters in them.
func openRegistry(ctx context.Context, usersFile string, deps CLIDeps) (*Registry, error) {
	var cb, kb store.Backend
	local := usersFile != ""
	if local {
		cb = store.NewFileBackend(store.DefaultClustersFile(usersFile))
		kb = store.NewFileBackend(store.DefaultKeysFile(usersFile))
		if store.DefaultClustersFile(usersFile) == usersFile {
			return nil, errors.New("the users file is named clusters.json; rename it to keep the clusters apart")
		}
	} else {
		_, k, err := inClusterBackends("")
		if err != nil {
			return nil, fmt.Errorf("not in a cluster (use --users-file for local use): %w", err)
		}
		c, err := inClusterClustersBackend("")
		if err != nil {
			return nil, err
		}
		cb, kb = c, k
	}
	// The same key as the server seals the credentials with.
	keys, err := store.LoadOrCreateKeys(ctx, kb)
	if err != nil {
		return nil, fmt.Errorf("reading the keys: %w", err)
	}
	st, err := NewStore(cb, keys.TOTP, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return nil, err
	}
	groups := deps.Groups
	if len(groups) == 0 {
		groups = kube.DefaultGroups
	}
	// Local: a kind cluster listens on 127.0.0.1. In a cluster: no loopback.
	policy := &NetPolicy{Allow: deps.Allow, Deny: deps.Deny, AllowLoopback: local, Own: deps.Own}
	r := New(nil, st, Options{Groups: StaticGroups(groups), Net: policy, NoBackgroundChecks: true, UserAgent: "k9w-cli", Install: deps.Install})
	if err := r.Load(ctx); err != nil {
		return nil, fmt.Errorf("reading the clusters: %w", err)
	}
	return r, nil
}

type cli struct {
	ctx            context.Context
	reg            *Registry
	deps           CLIDeps
	stdout, stderr io.Writer
}

func (c *cli) run(a cliArgs) error {
	switch a.cmd {
	case "list":
		return c.list()
	case "add":
		return c.record(audit.ClusterAdd, a.id, c.add(a))
	case "delete":
		return c.record(audit.ClusterRemove, a.id, c.delete(a))
	case "access":
		if a.set == "" {
			return c.showAccess(a.id)
		}
		return c.record(audit.ClusterAccessUpdate, a.id, c.setAccess(a))
	case "rbac":
		return c.rbac(a.id)
	case "look":
		if a.label == nil && a.color == nil {
			return c.showLook(a.id)
		}
		return c.record(audit.ClusterUpdate, a.id, c.setLook(a))
	}
	return c.test(a)
}

// record audits a change, like `k9w user`: no user (whoever ran the command is
// in the Kubernetes audit log of the exec), the id, no credential.
func (c *cli) record(act audit.Action, id string, err error) error {
	o := audit.Success
	if err != nil {
		o = audit.Failure
	}
	if ValidID(id) != nil {
		id = ""
	}
	c.deps.Auditor.Record(audit.Event{Time: c.deps.Now(), Action: act, Resource: "clusters", Name: id, Outcome: o})
	return err
}

// list prints the stored clusters. MODE is read from each cluster now (as
// the server does on its start): "impersonation", "shared identity" (the
// kubeconfig may not impersonate: every user is sent as the kubeconfig's own
// identity, see ceiling.go), or "unknown" when the cluster did not answer.
func (c *cli) list() error {
	stored := c.reg.Stored()
	modes := make([]string, len(stored))
	var wg sync.WaitGroup
	for i, a := range stored {
		wg.Add(1)
		go func() {
			defer wg.Done()
			modes[i] = "unknown"
			e := c.reg.lookup(a.ID)
			if e == nil {
				return
			}
			ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
			defer cancel()
			if st, err := c.reg.readMode(ctx, e.stored.Creds); err == nil {
				modes[i] = modeName(st.mode)
			}
		}()
	}
	wg.Wait()
	w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tSERVER\tAUTH\tMODE\tGROUPS\tUPDATED")
	shared := false
	for i, a := range stored {
		groups := "all"
		if len(a.AllowedGroups) > 0 {
			groups = strings.Join(a.AllowedGroups, ",")
		}
		shared = shared || modes[i] == modeName(ModeShared)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", a.ID, a.DisplayName, a.Server, a.AuthKind, modes[i], groups, a.UpdatedAt.Format(time.RFC3339))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if shared {
		fmt.Fprintf(c.stdout, "warning: %s\n", SharedAuditNote)
	}
	return nil
}

// modeName is how the CLI names a mode.
func modeName(m string) string {
	if m == ModeShared {
		return "shared identity"
	}
	return m
}

// showAccess prints the table k9w applies to a cluster: the stored one, with
// the implicit k9w:super-admin row.
func (c *cli) showAccess(id string) error {
	table, err := c.reg.Access(id)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SUBJECT\tNAME\tROLE\tNAMESPACES")
	for _, e := range Effective(table) {
		ns := "all"
		if e.None {
			ns = "none"
		} else if len(e.Namespaces) > 0 {
			ns = strings.Join(e.Namespaces, ",")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Subject, e.Name, e.Role, ns)
	}
	return w.Flush()
}

// rbac prints the manifest of the cluster's access table (GET
// /api/admin/clusters/{id}/rbac.yaml). The CLI does not read a cluster's mode, so
// it is the impersonation manifest; a shared-identity cluster needs none.
func (c *cli) rbac(id string) error {
	y, err := c.reg.RBACManifest(id)
	if err != nil {
		return err
	}
	_, err = io.WriteString(c.stdout, y)
	return err
}

// setAccess replaces the table of a cluster with the JSON array in a.set, checked
// as in the admin console (CleanAccess), and shows the result. A running k9w
// reads it when it starts.
func (c *cli) setAccess(a cliArgs) error {
	var r io.Reader = os.Stdin
	if a.set != "-" {
		f, err := os.Open(a.set)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	b, err := io.ReadAll(io.LimitReader(r, maxAccessBytes+1))
	if err != nil {
		return err
	}
	if len(b) > maxAccessBytes {
		return fmt.Errorf("the table is larger than %d bytes", maxAccessBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var table []AccessEntry
	if err := dec.Decode(&table); err != nil {
		return fmt.Errorf("reading the table: %w", err)
	}
	if table == nil {
		return errors.New("the table is not a JSON array")
	}
	// The CLI's registry reads no mode by itself (no background checks): read the
	// mode and ceiling of a remote cluster now, so that a row above what a
	// shared-identity kubeconfig can back is refused here as on the web. A cluster
	// that does not answer keeps an unread mode (the server caps such rows).
	_ = c.reg.Recheck(c.ctx, a.id)
	if err := c.reg.StoreAccess(c.ctx, a.id, table); err != nil {
		return err
	}
	return c.showAccess(a.id)
}

// showLook prints the label and colour of a cluster.
func (c *cli) showLook(id string) error {
	l, err := c.reg.LookOf(id)
	if errors.Is(err, ErrUnknown) {
		return fmt.Errorf("cluster %q does not exist", id)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.stdout, "cluster %s: label %q, color %q\n", id, l.Label, l.Color)
	return nil
}

// setLook changes what the flags name and keeps the rest, as the admin console does.
func (c *cli) setLook(a cliArgs) error {
	l, err := c.reg.StoreLook(c.ctx, a.id, Spec{Label: a.label, Color: a.color})
	if errors.Is(err, ErrUnknown) {
		return fmt.Errorf("cluster %q does not exist", a.id)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.stdout, "cluster %s: label %q, color %q\n", a.id, l.Label, l.Color)
	c.warnRestart()
	return nil
}

// maxAccessBytes bounds the JSON of a table given to `k9w cluster access --set`.
const maxAccessBytes = 1 << 20

func readKubeconfig(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxKubeconfigBytes+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxKubeconfigBytes {
		return "", fmt.Errorf("%s is larger than %d bytes", path, maxKubeconfigBytes)
	}
	return string(b), nil
}

func (a cliArgs) spec() (Spec, error) {
	kc, err := readKubeconfig(a.kubeconfig)
	if err != nil {
		return Spec{}, err
	}
	s := Spec{ID: a.id, DisplayName: a.name, Kubeconfig: kc, Context: a.context, AllowedGroups: a.groups, Label: a.label, Color: a.color}
	if a.insecure {
		t := true
		s.Insecure = &t
	}
	return s, nil
}

func (c *cli) add(a cliArgs) error {
	if a.id == "" {
		return errors.New("--id is required")
	}
	if a.kubeconfig == "" {
		return errors.New("--kubeconfig is required")
	}
	spec, err := a.spec()
	if err != nil {
		return err
	}
	info, err := c.reg.Add(c.ctx, spec, a.force)
	var unr *UnreachableError
	if errors.As(err, &unr) {
		return fmt.Errorf("%v; fix the credentials, or use --force to save the cluster anyway", unr)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.stdout, "cluster %s added (%s, %s)\n", info.ID, info.Server, info.AuthKind)
	if a.force {
		fmt.Fprintln(c.stdout, "saved without a connection test (--force)")
	}
	c.noteHome()
	c.warnRestart()
	return nil
}

// noteHome says what the CLI cannot check: it has no connection to the cluster
// k9w runs in, so it cannot refuse that cluster as the web does.
func (c *cli) noteHome() {
	fmt.Fprintln(c.stdout, "note: the CLI cannot tell whether this is the cluster k9w runs in (the web refuses that one); do not add it")
}

func (c *cli) warnRestart() {
	fmt.Fprintln(c.stdout, "a running k9w reads the clusters at its start: restart it to use the change")
}

func (c *cli) delete(a cliArgs) error {
	if err := c.reg.Remove(c.ctx, a.id); err != nil {
		if errors.Is(err, ErrUnknown) {
			return fmt.Errorf("cluster %q does not exist", a.id)
		}
		return err
	}
	fmt.Fprintf(c.stdout, "cluster %s deleted\n", a.id)
	c.warnRestart()
	return nil
}

func (c *cli) test(a cliArgs) error {
	var spec Spec
	id := a.id
	if a.kubeconfig != "" {
		s, err := a.spec()
		if err != nil {
			return err
		}
		spec, id = s, ""
	}
	res, err := c.reg.Test(c.ctx, id, spec)
	if errors.Is(err, ErrUnknown) {
		return fmt.Errorf("cluster %q does not exist", a.id)
	}
	if err != nil {
		return err
	}
	if !res.OK {
		return fmt.Errorf("the cluster did not answer: %s", res.Error)
	}
	imp := "yes"
	if !res.CanImpersonate {
		imp = "NO"
	}
	fmt.Fprintf(c.stdout, "ok, version %s, can impersonate users and groups: %s\n", res.Version, imp)
	if res.Mode != "" {
		fmt.Fprintf(c.stdout, "mode: %s\n", modeName(res.Mode))
	}
	if cl := res.Ceiling; cl != nil && cl.Known {
		if cl.Identity != "" {
			fmt.Fprintf(c.stdout, "kubeconfig identity: %s\n", cl.Identity)
		}
		fmt.Fprintf(c.stdout, "highest role k9w can give on all namespaces: %s\n", cl.Wide)
		for _, n := range cl.Namespaces {
			fmt.Fprintf(c.stdout, "  %s: up to %s\n", n.Name, n.Max)
		}
		if cl.Hidden > 0 {
			fmt.Fprintf(c.stdout, "  %d namespace(s) the kubeconfig cannot read are hidden\n", cl.Hidden)
		}
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(c.stdout, "warning: %s\n", w)
	}
	c.noteHome()
	return nil
}
