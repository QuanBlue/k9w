package clusters

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func kubeconfigFile(t *testing.T, dir, server, ca, token string) string {
	t.Helper()
	cluster := "server: " + server
	if ca != "" {
		cluster += "\n    certificate-authority-data: " + base64.StdEncoding.EncodeToString([]byte(ca))
	}
	p := filepath.Join(dir, "kc-"+strings.NewReplacer("/", "_", ":", "_").Replace(server)+".yaml")
	kc := "apiVersion: v1\nkind: Config\ncurrent-context: c1\nclusters:\n- name: k\n  cluster:\n    " + cluster +
		"\nusers:\n- name: u\n  user:\n    token: " + token + "\ncontexts:\n- name: c1\n  context: {cluster: k, user: u}\n"
	if err := os.WriteFile(p, []byte(kc), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

type cliRun struct {
	code           int
	stdout, stderr string
}

func runCLI(t *testing.T, usersFile string, args ...string) cliRun {
	t.Helper()
	var out, errb bytes.Buffer
	args = append(args, "--users-file", usersFile)
	code := RunCommand(context.Background(), args, &out, &errb, CLIDeps{Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }})
	return cliRun{code, out.String(), errb.String()}
}

func TestCLIAddListTestDelete(t *testing.T) {
	remote := newFakeAPI(t, true)
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	kc := kubeconfigFile(t, dir, remote.srv.URL, remote.ca(), "cli-secret-token")

	r := runCLI(t, uf, "add", "--id", "prod", "--name", "Production", "--kubeconfig", kc, "--groups", "k9w:editor,k9w:super-admin")
	if r.code != 0 || !strings.Contains(r.stdout, "cluster prod added") {
		t.Fatalf("add: %+v", r)
	}
	// An audit line on stderr, the way `k9w user` writes them: the id, no credential, no URL.
	if !strings.Contains(r.stderr, `"action":"cluster_add"`) || !strings.Contains(r.stderr, `"name":"prod"`) || !strings.Contains(r.stderr, `"outcome":"success"`) ||
		strings.Contains(r.stderr, "cli-secret-token") || strings.Contains(r.stderr, remote.srv.URL) {
		t.Fatalf("audit: %s", r.stderr)
	}
	// The key is created next to the users file, and the credential is sealed in the clusters file.
	keys, _ := os.Stat(store.DefaultKeysFile(uf))
	cf := store.DefaultClustersFile(uf)
	raw, err := os.ReadFile(cf)
	if keys == nil || err != nil || strings.Contains(string(raw), "cli-secret-token") {
		t.Fatalf("keys %v, clusters file %v: %s", keys, err, raw)
	}
	if st, _ := os.Stat(cf); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}

	// Another process (a new run) sees it, and so does the server's registry.
	r = runCLI(t, uf, "list")
	if r.code != 0 || !strings.Contains(r.stdout, "prod") || !strings.Contains(r.stdout, "Production") || !strings.Contains(r.stdout, remote.srv.URL) ||
		!strings.Contains(r.stdout, "k9w:editor") || strings.Contains(r.stdout, "cli-secret-token") {
		t.Fatalf("list: %+v", r)
	}
	reg, err := openRegistry(context.Background(), uf, CLIDeps{})
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Stored(); len(got) != 1 || got[0].ID != "prod" || got[0].AuthKind != AuthToken || !got[0].FromKubeconfig {
		t.Fatalf("%+v", got)
	}

	r = runCLI(t, uf, "test", "prod")
	if r.code != 0 || !strings.Contains(r.stdout, "ok, version v1.33.2") || !strings.Contains(r.stdout, "can impersonate users and groups: yes") {
		t.Fatalf("test: %+v", r)
	}
	if r = runCLI(t, uf, "test", "--kubeconfig", kc); r.code != 0 || !strings.Contains(r.stdout, "ok, version") {
		t.Fatalf("test of a kubeconfig: %+v", r)
	}
	if r = runCLI(t, uf, "test", "nope"); r.code != 1 || !strings.Contains(r.stderr, `"nope" does not exist`) {
		t.Fatalf("%+v", r)
	}

	// The same id twice, and the failure is audited.
	r = runCLI(t, uf, "add", "--id", "prod", "--kubeconfig", kc)
	if r.code != 1 || !strings.Contains(r.stderr, "already exists") || !strings.Contains(r.stderr, `"outcome":"failure"`) {
		t.Fatalf("duplicate: %+v", r)
	}

	r = runCLI(t, uf, "delete", "prod")
	if r.code != 0 || !strings.Contains(r.stdout, "deleted") || !strings.Contains(r.stderr, `"action":"cluster_remove"`) {
		t.Fatalf("delete: %+v", r)
	}
	if r = runCLI(t, uf, "delete", "prod"); r.code != 1 || !strings.Contains(r.stderr, "does not exist") {
		t.Fatalf("delete again: %+v", r)
	}
	if r = runCLI(t, uf, "list"); r.code != 0 || strings.Contains(r.stdout, "prod") {
		t.Fatalf("%+v", r)
	}
}

// The CLI has no primary cluster. A readable kube-system UID used to panic in
// readPrimaryUID (nil factory); now the check is skipped, with a note.
func TestCLIWithReadableClusterUIDDoesNotPanic(t *testing.T) {
	remote := newFakeAPI(t, true)
	remote.uid = "some-uid"
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	kc := kubeconfigFile(t, dir, remote.srv.URL, remote.ca(), "tok")
	r := runCLI(t, uf, "test", "--kubeconfig", kc)
	if r.code != 0 || !strings.Contains(r.stdout, "cannot tell whether this is the cluster k9w runs in") {
		t.Fatalf("test: %+v", r)
	}
	r = runCLI(t, uf, "add", "--id", "prod", "--kubeconfig", kc)
	if r.code != 0 || !strings.Contains(r.stdout, "cluster prod added") || !strings.Contains(r.stdout, "cannot tell") {
		t.Fatalf("add: %+v", r)
	}
	r = runCLI(t, uf, "test", "prod")
	if r.code != 0 {
		t.Fatalf("test stored: %+v", r)
	}
}

func TestCLIRefusesWhatTheWebRefuses(t *testing.T) {
	remote := newFakeAPI(t, true)
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")

	// Unreachable: refused, unless forced.
	down := kubeconfigFile(t, dir, "https://127.0.0.1:1", "", "t")
	r := runCLI(t, uf, "add", "--id", "down", "--kubeconfig", down)
	if r.code != 1 || !strings.Contains(r.stderr, "--force") {
		t.Fatalf("%+v", r)
	}
	if r = runCLI(t, uf, "add", "--id", "down", "--kubeconfig", down, "--force"); r.code != 0 || !strings.Contains(r.stdout, "without a connection test") {
		t.Fatalf("%+v", r)
	}
	// SSRF: the metadata service, even forced.
	meta := kubeconfigFile(t, dir, "https://169.254.169.254", "", "t")
	if r = runCLI(t, uf, "add", "--id", "meta", "--kubeconfig", meta, "--force"); r.code != 1 || !strings.Contains(r.stderr, "SSRF") {
		t.Fatalf("%+v", r)
	}
	// An exec plugin, and a file reference.
	exec := filepath.Join(dir, "exec.yaml")
	os.WriteFile(exec, []byte("apiVersion: v1\nkind: Config\ncurrent-context: c\nclusters:\n- name: k\n  cluster: {server: \"https://x.example.com\"}\nusers:\n- name: u\n  user:\n    exec: {command: aws, apiVersion: client.authentication.k8s.io/v1}\ncontexts:\n- name: c\n  context: {cluster: k, user: u}\n"), 0o600)
	if r = runCLI(t, uf, "add", "--id", "ex", "--kubeconfig", exec, "--force"); r.code != 1 || !strings.Contains(r.stderr, "exec plugin") {
		t.Fatalf("%+v", r)
	}
	// Bad id, missing file, missing flags.
	good := kubeconfigFile(t, dir, remote.srv.URL, remote.ca(), "t")
	for _, args := range [][]string{
		{"add", "--id", "Bad_ID", "--kubeconfig", good},
		{"add", "--id", "default", "--kubeconfig", good},
		{"add", "--id", "x", "--kubeconfig", filepath.Join(dir, "missing.yaml")},
		{"add", "--kubeconfig", good},
		{"add", "--id", "x"},
	} {
		if r = runCLI(t, uf, args...); r.code != 1 {
			t.Errorf("%v: %+v", args, r)
		}
	}
	// --insecure and --groups are validated by the same code as the API.
	if r = runCLI(t, uf, "add", "--id", "g", "--kubeconfig", good, "--groups", "bad group"); r.code != 1 || !strings.Contains(r.stderr, "allowedGroups") {
		t.Fatalf("%+v", r)
	}
	// Only what was accepted was stored.
	if r = runCLI(t, uf, "list"); !strings.Contains(r.stdout, "down") || strings.Contains(r.stdout, "meta") || strings.Contains(r.stdout, " ex ") {
		t.Fatalf("%+v", r)
	}
}

func TestCLIUsage(t *testing.T) {
	uf := filepath.Join(t.TempDir(), "users.json")
	if r := runCLI(t, uf, "--help"); r.code != 0 || !strings.Contains(r.stdout, "k9w cluster") {
		t.Fatalf("%+v", r)
	}
	for _, args := range [][]string{
		{}, {"frobnicate"}, {"delete"}, {"delete", "a", "b"}, {"list", "extra"}, {"add", "--bogus"}, {"add", "--id"}, {"test"}, {"add", "--insecure=maybe"},
	} {
		if r := runCLI(t, uf, args...); r.code != 2 {
			t.Errorf("%v: %+v", args, r)
		}
	}
	// A users file called clusters.json would be overwritten by the clusters.
	if r := runCLI(t, filepath.Join(t.TempDir(), "clusters.json"), "list"); r.code != 1 || !strings.Contains(r.stderr, "clusters.json") {
		t.Fatalf("%+v", r)
	}
	// Not in a cluster and no users file.
	var out, errb bytes.Buffer
	if code := RunCommand(context.Background(), []string{"list"}, &out, &errb, CLIDeps{}); code != 1 || !strings.Contains(errb.String(), "--users-file") {
		t.Fatalf("%d %s", code, errb.String())
	}
}

// `k9w cluster access` shows and replaces a table, checked as on the web (assess-1 D3).
func TestCLIAccess(t *testing.T) {
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	// No table yet: the migration of the allowlist, viewers and editors without namespaces.
	r := runCLI(t, uf, "access", "default")
	if r.code != 0 || !strings.Contains(r.stdout, "k9w:super-admin") || !strings.Contains(r.stdout, "k9w:viewer       viewer  none") {
		t.Fatalf("show: %+v", r)
	}
	table := filepath.Join(dir, "access.json")
	if err := os.WriteFile(table, []byte(`[{"subject":"group","name":"k9w:viewer","role":"viewer","namespaces":[]},{"subject":"user","name":"bob","role":"editor","namespaces":["team-a"]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	r = runCLI(t, uf, "access", "default", "--set", table)
	if r.code != 0 || !strings.Contains(r.stdout, "k9w:viewer       viewer  all") || !strings.Contains(r.stdout, "bob              editor  team-a") ||
		!strings.Contains(r.stderr, `"action":"cluster_access_update"`) || !strings.Contains(r.stderr, `"outcome":"success"`) {
		t.Fatalf("set: %+v", r)
	}
	// Stored: a second run reads it back.
	if r = runCLI(t, uf, "access", "default"); !strings.Contains(r.stdout, "bob              editor  team-a") {
		t.Fatalf("read back: %+v", r)
	}
	for _, bad := range []string{`{}`, `[{"subject":"group","name":"system:masters","role":"viewer","namespaces":[]}]`, `[{"subject":"user","name":"bob","role":"viewer","namespaces":[],"x":1}]`} {
		if err := os.WriteFile(table, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if r = runCLI(t, uf, "access", "default", "--set", table); r.code != 1 || !strings.Contains(r.stderr, `"outcome":"failure"`) {
			t.Errorf("%s: %+v", bad, r)
		}
	}
	if r = runCLI(t, uf, "access", "nope"); r.code != 1 {
		t.Errorf("unknown cluster: %+v", r)
	}
	if r = runCLI(t, uf, "access"); r.code != 2 {
		t.Errorf("no id: %+v", r)
	}
}

// `k9w cluster rbac` prints the manifest of a table, with the install user of the
// server (CLIDeps.Install), not always the default one.
func TestCLIRBACManifest(t *testing.T) {
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	table := filepath.Join(dir, "access.json")
	if err := os.WriteFile(table, []byte(`[{"subject":"user","name":"bob","role":"editor","namespaces":["team-a"]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := runCLI(t, uf, "access", "default", "--set", table); r.code != 0 {
		t.Fatalf("set: %+v", r)
	}
	var out, errb bytes.Buffer
	code := RunCommand(context.Background(), []string{"rbac", "default", "--users-file", uf}, &out, &errb, CLIDeps{Install: "team-x"})
	if code != 0 {
		t.Fatalf("rbac: %d %s", code, errb.String())
	}
	y := out.String()
	for _, want := range []string{`"k9w:install:team-x"`, `"k9w:ns:team-a:editor"`, "kind: RoleBinding", "namespace: team-a"} {
		if !strings.Contains(y, want) {
			t.Errorf("manifest lacks %s:\n%s", want, y)
		}
	}
	if strings.Contains(y, "k9w:install:local") {
		t.Errorf("manifest names the default install user:\n%s", y)
	}
	if r := runCLI(t, uf, "rbac", "nope"); r.code != 1 {
		t.Errorf("unknown cluster: %+v", r)
	}
	if r := runCLI(t, uf, "rbac"); r.code != 2 {
		t.Errorf("no id: %+v", r)
	}
}

// `k9w cluster access --set` refuses a row above a shared-identity kubeconfig's
// ceiling, as the admin console does: the CLI's registry reads no mode by itself,
// so it used to store any row (each run opens a new registry).
func TestCLIAccessRefusesRowsAboveTheCeiling(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	kc := kubeconfigFile(t, dir, a.srv.URL, string(pemOf(a.srv)), "low-token")
	if r := runCLI(t, uf, "add", "--id", "low", "--kubeconfig", kc); r.code != 0 {
		t.Fatalf("add: %+v", r)
	}
	table := filepath.Join(dir, "access.json")
	for _, c := range []struct {
		row  string
		code int
	}{
		{`{"subject":"user","name":"bob","role":"editor","namespaces":["team-b"]}`, 1},
		{`{"subject":"user","name":"bob","role":"cluster-admin","namespaces":[]}`, 1},
		{`{"subject":"user","name":"bob","role":"editor","namespaces":["team-a"]}`, 0},
	} {
		if err := os.WriteFile(table, []byte("["+c.row+"]"), 0o600); err != nil {
			t.Fatal(err)
		}
		r := runCLI(t, uf, "access", "low", "--set", table)
		if r.code != c.code || c.code == 1 && !strings.Contains(r.stderr, "above what the kubeconfig can back") {
			t.Errorf("%s: %+v", c.row, r)
		}
	}
}
