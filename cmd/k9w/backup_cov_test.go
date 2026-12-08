package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

// fakeSecrets is the Secrets API of a namespace, enough for store.SecretBackend:
// GET and PUT of /api/v1/namespaces/NS/secrets/NAME with resourceVersion checks.
type fakeSecrets struct {
	mu      sync.Mutex
	ns      string
	data    map[string]map[string][]byte
	rv      map[string]int
	missing map[string]bool // GET 404
	putGone map[string]bool // PUT 404 (the Secret went away)
	// failRelease answers 500 to the PUT that removes the restore lock.
	failRelease bool
	// failGets answers 500 to every GET.
	failGets bool
}

func newFakeSecrets(t *testing.T, ns string) (*fakeSecrets, *httptest.Server) {
	f := &fakeSecrets{ns: ns, data: map[string]map[string][]byte{}, rv: map[string]int{}, missing: map[string]bool{}, putGone: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeSecrets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	prefix := "/api/v1/namespaces/" + f.ns + "/secrets/"
	name, ok := strings.CutPrefix(r.URL.Path, prefix)
	if !ok {
		http.NotFound(w, r)
		return
	}
	status := func(code int) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, `{"kind":"Status","reason":"x","message":"fake"}`)
	}
	obj := func() {
		meta, _ := json.Marshal(map[string]string{"name": name, "namespace": f.ns, "resourceVersion": strconv.Itoa(f.rv[name] + 1)})
		_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": json.RawMessage(meta), "data": f.data[name]})
	}
	switch r.Method {
	case http.MethodGet:
		if f.failGets {
			status(http.StatusInternalServerError)
			return
		}
		if f.missing[name] {
			status(http.StatusNotFound)
			return
		}
		obj()
	case http.MethodPut:
		if f.putGone[name] {
			status(http.StatusNotFound)
			return
		}
		var body struct {
			Metadata struct {
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
			Data map[string][]byte `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			status(http.StatusBadRequest)
			return
		}
		if body.Metadata.ResourceVersion != strconv.Itoa(f.rv[name]+1) {
			status(http.StatusConflict)
			return
		}
		_, had := f.data[name][store.KeyRestoreLock]
		_, has := body.Data[store.KeyRestoreLock]
		if f.failRelease && name == store.KeysSecretName && had && !has {
			status(http.StatusInternalServerError)
			return
		}
		f.data[name] = body.Data
		f.rv[name]++
		obj()
	default:
		status(http.StatusMethodNotAllowed)
	}
}

// inPod makes resolveWhere see a pod of namespace ns whose API server is srv.
func inPod(t *testing.T, srv *httptest.Server, ns string) func(string) string {
	t.Helper()
	oc, on := inClusterConfig, inClusterNamespace
	inClusterConfig = func() (*rest.Config, error) { return &rest.Config{Host: srv.URL}, nil }
	inClusterNamespace = func() (string, error) { return ns, nil }
	t.Cleanup(func() { inClusterConfig, inClusterNamespace = oc, on })
	return func(k string) string {
		switch k {
		case "KUBERNETES_SERVICE_HOST":
			return "10.96.0.1"
		case "KUBERNETES_SERVICE_PORT":
			return "443"
		case "K9W_EXTERNAL_URL":
			return "https://k9w.example.com"
		}
		return ""
	}
}

func writePass(t *testing.T) string {
	t.Helper()
	pf := filepath.Join(t.TempDir(), "pass")
	if err := os.WriteFile(pf, []byte("a passphrase of some length\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return pf
}

// makeBackup writes a backup of a new local installation and returns its path.
func makeBackup(t *testing.T, pf string) string {
	t.Helper()
	src := localInstall(t, "alice")
	out := filepath.Join(t.TempDir(), "b.k9wb")
	var so, se bytes.Buffer
	if code := backupCommand([]string{"--users-file", src, "--out", out, "--passphrase-file", pf}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 0 {
		t.Fatalf("backup: %d %s", code, se.String())
	}
	return out
}

// lockKeys puts a restore lock in the keys of a local installation.
func lockKeys(t *testing.T, uf string) {
	t.Helper()
	ctx := context.Background()
	kb := store.NewFileBackend(store.DefaultKeysFile(uf))
	snap, err := kb.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lock, _ := json.Marshal(store.RestoreLock{ID: "other", TTLSeconds: 600, At: time.Now().UTC()})
	data := map[string][]byte{}
	for k, v := range snap.Data {
		data[k] = v
	}
	data[store.KeyRestoreLock] = lock
	if err := kb.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
}

func TestResolveWhereLocal(t *testing.T) {
	if _, err := resolveWhere(whereFlags{usersFile: filepath.Join(t.TempDir(), "none", "users.json")}, noEnv, io.Discard); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("missing dir: %v", err)
	}
	uf := localInstall(t, "alice")
	env := func(k string) string {
		switch k {
		case "K9W_KUBECONFIG":
			return "/kc"
		case "K9W_EXTERNAL_URL":
			return "http://127.0.0.1:8080"
		}
		return ""
	}
	w, err := resolveWhere(whereFlags{usersFile: uf}, env, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if w.inPod || !w.np.AllowLoopback || !strings.HasPrefix(w.env.ExternalURL, "http://127.0.0.1:8080") || w.env.Values == nil {
		t.Fatalf("where %+v env %+v", w, w.env)
	}
}

func TestResolveWhereInPod(t *testing.T) {
	_, srv := newFakeSecrets(t, "k9w")
	env := inPod(t, srv, "k9w")
	w, err := resolveWhere(whereFlags{}, env, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !w.inPod || w.env.Namespace != "k9w" || len(w.np.Own) != 1 || w.np.Own[0].String() != "10.96.0.1" ||
		!strings.HasPrefix(w.env.ExternalURL, "https://k9w.example.com") {
		t.Fatalf("where %+v env %+v", w, w.env)
	}
	// Without the server's configuration the address is not known; a
	// service host that is a name is not an address to refuse.
	w, err = resolveWhere(whereFlags{namespace: "other"}, func(k string) string {
		if k == "KUBERNETES_SERVICE_HOST" {
			return "kubernetes.default"
		}
		return ""
	}, io.Discard)
	if err != nil || w.env.Namespace != "other" || w.env.ExternalURL != "" || len(w.np.Own) != 0 {
		t.Fatalf("no config: %+v %v", w, err)
	}
	// A namespace that is not one.
	if _, err := resolveWhere(whereFlags{namespace: "Not_A_Namespace"}, env, io.Discard); err == nil || !strings.Contains(err.Error(), "invalid namespace") {
		t.Fatalf("bad namespace: %v", err)
	}
	inClusterNamespace = func() (string, error) { return "", errors.New("no namespace file") }
	if _, err := resolveWhere(whereFlags{}, env, io.Discard); err == nil || !strings.Contains(err.Error(), "no namespace file") {
		t.Fatalf("namespace error: %v", err)
	}
	inClusterConfig = func() (*rest.Config, error) { return nil, rest.ErrNotInCluster }
	if _, err := resolveWhere(whereFlags{}, env, io.Discard); !errors.Is(err, rest.ErrNotInCluster) {
		t.Fatalf("config error: %v", err)
	}
}

func TestResolveWhereKubeconfig(t *testing.T) {
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kc, []byte(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:6443"}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: x, context: {cluster: c, user: u, namespace: k9w}}]
current-context: x
`), 0o600); err != nil {
		t.Fatal(err)
	}
	var se bytes.Buffer
	w, err := resolveWhere(whereFlags{namespace: "k9w", kubeconfig: kc, context: "x"}, noEnv, &se)
	if err != nil || w.inPod || w.env.Namespace != "k9w" {
		t.Fatalf("%+v %v", w, err)
	}
	if !strings.Contains(se.String(), "namespace k9w through the kubeconfig (server https://127.0.0.1:6443)") {
		t.Fatalf("stderr %q", se.String())
	}
	if _, err := resolveWhere(whereFlags{namespace: "Bad_NS", kubeconfig: kc}, noEnv, io.Discard); err == nil || !strings.Contains(err.Error(), "invalid namespace") {
		t.Fatalf("bad namespace: %v", err)
	}
}

func TestReadPassphraseOnATerminal(t *testing.T) {
	const pass = "a passphrase of some length"
	for _, tt := range []struct {
		name      string
		typed     string
		twice     bool
		closeOn   string // close the PTY master when stderr receives this prompt
		wantError bool
		err       string
	}{
		{"once", pass + "\n", false, "", false, ""},
		{"twice", pass + "\n" + pass + "\n", true, "", false, ""},
		{"mismatch", pass + "\nanother passphrase here\n", true, "", true, "do not match"},
		{"no input", "", false, "Passphrase: ", true, ""},
		{"no repeat", pass + "\n", true, "Repeat passphrase: ", true, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			master, slave := openPTY(t)
			if tt.typed != "" {
				typeOn(t, master, tt.typed)
			}
			var se bytes.Buffer
			var stderr io.Writer = &se
			if tt.closeOn != "" {
				stderr = &onWrite{w: &se, match: tt.closeOn, fn: func() { _ = master.Close() }}
			}
			p, err := readPassphrase("", nil, slave, stderr, tt.twice)
			if tt.wantError {
				if err == nil || (tt.err != "" && !strings.Contains(err.Error(), tt.err)) {
					t.Fatalf("got %v", err)
				}
				return
			}
			if err != nil || p == nil {
				t.Fatalf("got %v", err)
			}
			want := "Passphrase: \n"
			if tt.twice {
				want += "Repeat passphrase: \n"
			}
			if se.String() != want {
				t.Fatalf("prompts %q", se.String())
			}
		})
	}
}

type onWrite struct {
	w     *bytes.Buffer
	match string
	fn    func()
	done  bool
}

func (o *onWrite) Write(p []byte) (int, error) {
	n, err := o.w.Write(p)
	if !o.done && strings.Contains(o.w.String(), o.match) {
		o.done = true
		o.fn()
	}
	return n, err
}

func TestBackupCommandRefusals(t *testing.T) {
	uf := localInstall(t, "alice")
	pf := writePass(t)
	_, slave := openPTY(t)
	for _, tt := range []struct {
		name   string
		args   []string
		stdout io.Writer
		want   string
	}{
		{"argument", []string{"--users-file", uf, "extra"}, nil, `unexpected argument "extra"`},
		{"recipient and passphrase", []string{"--users-file", uf, "--recipient", "age1x", "--passphrase-file", pf}, nil, "exclude each other"},
		{"no place", []string{"--passphrase-file", pf}, nil, "say where"},
		{"terminal", []string{"--users-file", uf, "--out", "-", "--passphrase-file", pf}, slave, "standard output is a terminal"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var se bytes.Buffer
			so := tt.stdout
			if so == nil {
				so = &bytes.Buffer{}
			}
			if code := backupCommand(tt.args, strings.NewReader(""), so, &se, noEnv, noContainerLog); code != 2 || !strings.Contains(se.String(), tt.want) {
				t.Fatalf("%d %s", code, se.String())
			}
		})
	}
}

// A backup refused (a restore holds the lock) leaves no partial file.
func TestBackupCommandExportFails(t *testing.T) {
	uf := localInstall(t, "alice")
	lockKeys(t, uf)
	pf := writePass(t)
	out := filepath.Join(t.TempDir(), "b.k9wb")
	var so, se bytes.Buffer
	if code := backupCommand([]string{"--users-file", uf, "--out", out, "--passphrase-file", pf}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 1 || !strings.Contains(se.String(), "restore --unlock") {
		t.Fatalf("%d %s", code, se.String())
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial file kept: %v", err)
	}
}

func TestBackupCommandDefaultNameAndStdout(t *testing.T) {
	uf := localInstall(t, "alice")
	pf := writePass(t)
	dir := t.TempDir()
	t.Chdir(dir)
	var so, se bytes.Buffer
	if code := backupCommand([]string{"--users-file", uf, "--passphrase-file", pf}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 0 {
		t.Fatalf("%d %s", code, se.String())
	}
	m, _ := filepath.Glob(filepath.Join(dir, "k9w-backup-*.k9wb"))
	if len(m) != 1 || !strings.Contains(se.String(), "wrote "+filepath.Base(m[0])) {
		t.Fatalf("files %v, %s", m, se.String())
	}
	se.Reset()
	if code := backupCommand([]string{"--users-file", uf, "--out", "-", "--passphrase-file", pf}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 0 {
		t.Fatalf("%d %s", code, se.String())
	}
	if !strings.Contains(se.String(), "wrote standard output") || so.Len() == 0 {
		t.Fatalf("stdout %d bytes, %s", so.Len(), se.String())
	}
}

func TestRestoreCommandRefusals(t *testing.T) {
	uf := localInstall(t, "alice")
	pf := writePass(t)
	bk := makeBackup(t, pf)
	_, slave := openPTY(t)
	dir := t.TempDir()
	for _, tt := range []struct {
		name   string
		args   []string
		stdout io.Writer
		code   int
		want   string
	}{
		{"argument", []string{"--users-file", uf, "extra"}, nil, 2, `unexpected argument "extra"`},
		{"no place", []string{"--in", bk}, nil, 2, "say where"},
		{"no source", []string{"--users-file", uf}, nil, 2, "need --in FILE or --from"},
		{"two sources", []string{"--users-file", uf, "--in", bk, "--from", "s3://b/k"}, nil, 2, "need --in FILE or --from"},
		{"identity and passphrase", []string{"--users-file", uf, "--in", bk, "--identity", "id", "--passphrase-file", pf}, nil, 2, "exclude each other"},
		{"terminal", []string{"--users-file", uf, "--in", bk, "--passphrase-file", pf, "--safety-out", "-"}, slave, 2, "standard output is a terminal"},
		{"bad url", []string{"--users-file", uf, "--from", "http://b/k"}, nil, 2, "k9w restore:"},
		{"no identity file", []string{"--users-file", uf, "--in", bk, "--identity", filepath.Join(dir, "none")}, nil, 2, "no such file"},
		{"no passphrase file", []string{"--users-file", uf, "--in", bk, "--passphrase-file", filepath.Join(dir, "none")}, nil, 2, "no such file"},
		{"no backup", []string{"--users-file", uf, "--in", filepath.Join(dir, "none"), "--passphrase-file", pf}, nil, 1, "no such file"},
		{"not a file", []string{"--users-file", uf, "--in", dir, "--passphrase-file", pf}, nil, 1, "not a k9w backup file"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var se bytes.Buffer
			so := tt.stdout
			if so == nil {
				so = &bytes.Buffer{}
			}
			if code := restoreCommand(tt.args, strings.NewReader(""), so, &se, noEnv, noContainerLog); code != tt.code || !strings.Contains(se.String(), tt.want) {
				t.Fatalf("%d %s", code, se.String())
			}
		})
	}
}

func TestRestoreCommandUnlock(t *testing.T) {
	uf := localInstall(t, "alice")
	lockKeys(t, uf)
	var so, se bytes.Buffer
	if code := restoreCommand([]string{"--users-file", uf, "--unlock"}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 0 || !strings.Contains(se.String(), "the restore lock was removed") {
		t.Fatalf("%d %s", code, se.String())
	}
	snap, _ := store.NewFileBackend(store.DefaultKeysFile(uf)).Load(context.Background())
	if _, ok := snap.Data[store.KeyRestoreLock]; ok {
		t.Fatal("the lock is still there")
	}
	// The keys cannot be read.
	broken := filepath.Join(t.TempDir(), "users.json")
	if err := os.Mkdir(store.DefaultKeysFile(broken), 0o700); err != nil {
		t.Fatal(err)
	}
	se.Reset()
	if code := restoreCommand([]string{"--users-file", broken, "--unlock"}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 1 || !strings.Contains(se.String(), "k9w restore:") {
		t.Fatalf("%d %s", code, se.String())
	}
}

func TestRestoreCommandForcePreviewErrorAndLocked(t *testing.T) {
	pf := writePass(t)
	bk := makeBackup(t, pf)
	uf := localInstall(t, "bob")
	// Build a safety backup whose users part is damaged: opening it without
	// --force fails a content check and prints the --force hint; opening it
	// with --force --dry-run succeeds.
	f, err := os.Open(bk)
	if err != nil {
		t.Fatal(err)
	}
	rawPass, err := os.ReadFile(pf)
	if err != nil {
		t.Fatal(err)
	}
	pass, err := backup.NewPassphrase(strings.TrimSpace(string(rawPass)))
	if err != nil {
		t.Fatal(err)
	}
	b, err := backup.Open(f, pass)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	b.Manifest.Safety = true
	b.Parts["users"] = map[string][]byte{"users.json": []byte("{corrupt")}
	safetyFile := filepath.Join(t.TempDir(), "safety.k9wb")
	sf, err := os.OpenFile(safetyFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.Write(sf, b, 0, pass); err != nil {
		_ = sf.Close()
		t.Fatal(err)
	}
	if err := sf.Close(); err != nil {
		t.Fatal(err)
	}
	var so, se bytes.Buffer
	if code := restoreCommand([]string{"--users-file", uf, "--in", safetyFile, "--passphrase-file", pf, "--dry-run"}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 1 || !strings.Contains(se.String(), "can be restored as it was with --force") {
		t.Fatalf("safety without force: %d %s", code, se.String())
	}
	se.Reset()
	// --force opens the safety backup despite damaged content.
	if code := restoreCommand([]string{"--users-file", uf, "--in", safetyFile, "--passphrase-file", pf, "--force", "--dry-run"}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 0 {
		t.Fatalf("force: %d %s", code, se.String())
	}
	// Non-terminal stdin without --yes-i-typed refuses before touching anything.
	se.Reset()
	if code := restoreCommand([]string{"--users-file", uf, "--in", bk, "--passphrase-file", pf}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 2 || !strings.Contains(se.String(), "confirm with --yes-i-typed restore") {
		t.Fatalf("no tty confirm: %d %s", code, se.String())
	}
	// Another restore holds the lock: nothing is written.
	lockKeys(t, uf)
	se.Reset()
	if code := restoreCommand([]string{"--users-file", uf, "--in", bk, "--passphrase-file", pf, "--yes-i-typed", "restore", "--safety-out", filepath.Join(t.TempDir(), "s.k9wb")}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 1 || !strings.Contains(se.String(), "k9w restore:") {
		t.Fatalf("locked: %d %s", code, se.String())
	}
	if l, _ := store.NewUserStore(store.NewFileBackend(uf)).List(context.Background()); len(l) != 1 || l[0].Username != "bob" {
		t.Fatalf("users %+v", l)
	}
	// The current state cannot be read for the preview.
	broken := filepath.Join(t.TempDir(), "users.json")
	if err := os.Mkdir(broken, 0o700); err != nil {
		t.Fatal(err)
	}
	se.Reset()
	if code := restoreCommand([]string{"--users-file", broken, "--in", bk, "--passphrase-file", pf, "--dry-run"}, strings.NewReader(""), &so, &se, noEnv, noContainerLog); code != 1 || !strings.Contains(se.String(), "Nothing was written") {
		t.Fatalf("preview: %d %s", code, se.String())
	}
}

// Without --yes-i-typed the word is asked on the terminal.
func TestRestoreCommandConfirmOnATerminal(t *testing.T) {
	pf := writePass(t)
	bk := makeBackup(t, pf)
	uf := localInstall(t, "bob")
	master, slave := openPTY(t)
	typeOn(t, master, "not the word\n")
	var so, se bytes.Buffer
	if code := restoreCommand([]string{"--users-file", uf, "--in", bk, "--passphrase-file", pf}, slave, &so, &se, noEnv, noContainerLog); code != 2 {
		t.Fatalf("%d %s", code, se.String())
	}
	if !strings.Contains(se.String(), `Type "restore" to go ahead: `) || !strings.Contains(se.String(), `the confirmation is "restore", not "not the word"`) {
		t.Fatalf("stderr %s", se.String())
	}
}

// In a pod: the safety backup must go to standard output; parts the chart
// lacks are skipped; a lock that cannot be removed is reported.
func TestRestoreCommandInPod(t *testing.T) {
	pf := writePass(t)
	bk := makeBackup(t, pf)
	fs, srv := newFakeSecrets(t, "k9w")
	env := inPod(t, srv, "k9w")
	var so, se bytes.Buffer
	if code := restoreCommand([]string{"--in", bk, "--passphrase-file", pf, "--yes-i-typed", "k9w", "--no-cluster-check"}, strings.NewReader(""), &so, &se, env, noContainerLog); code != 2 || !strings.Contains(se.String(), "in a pod the safety backup needs --safety-out -") {
		t.Fatalf("no safety: %d %s", code, se.String())
	}
	fs.mu.Lock()
	fs.putGone[store.PrefsSecretName] = true
	fs.failRelease = true
	fs.mu.Unlock()
	se.Reset()
	code := restoreCommand([]string{"--in", bk, "--passphrase-file", pf, "--yes-i-typed", "k9w", "--no-cluster-check", "--safety-out", "-"}, strings.NewReader(""), &so, &se, env, noContainerLog)
	if code != 0 {
		t.Fatalf("restore: %d %s", code, se.String())
	}
	for _, want := range []string{"not restored: prefs: the Secret does not exist here", "The lock could not be removed", "Safety backup of the state before the restore: standard output"} {
		if !strings.Contains(se.String(), want) {
			t.Fatalf("stderr lacks %q: %s", want, se.String())
		}
	}
	if strings.Contains(se.String(), "A local server that is not running") || so.Len() == 0 {
		t.Fatalf("stdout %d bytes, %s", so.Len(), se.String())
	}
	// Unlock against an API server that fails.
	fs.mu.Lock()
	fs.failGets = true
	fs.mu.Unlock()
	se.Reset()
	if code := restoreCommand([]string{"--unlock"}, strings.NewReader(""), &so, &se, env, noContainerLog); code != 1 || !strings.Contains(se.String(), "HTTP 500") {
		t.Fatalf("unlock: %d %s", code, se.String())
	}
}

func TestWritePreviewBranches(t *testing.T) {
	b := &backup.Bundle{FileSHA256: "abc", Values: []byte("x: 1\n")}
	pv := &backup.Preview{
		Safety: true, Problems: []string{"bad record"}, SameInstallation: true,
		Backup:  backup.Summary{Mode: backup.ModeCluster, Namespace: "k9w", ExternalURL: "https://k9w.example.com", AIProviders: []string{"claude", "local"}, Settings: true},
		Current: backup.Summary{Mode: backup.ModeLocal, Dir: "/data"},
		Parts:   []backup.PartPlan{{Name: "users", Action: "replace"}, {Name: "prefs", Action: "clear"}},
		Reach:   []backup.Reach{{ID: "c1", Name: "prod", OK: true}, {ID: "c2", Name: "dev", Error: "timeout"}}, ReachNotChecked: 3,
		Warnings: []string{"careful"},
	}
	var out bytes.Buffer
	writePreview(&out, "b.k9wb", b, pv, &backup.Env{})
	for _, want := range []string{
		"NOT the content (a safety backup restored with --force)",
		"Made by this installation.",
		"A safety backup (the state an earlier restore replaced).",
		"cluster (namespace k9w)", "local (/data)", "claude, local",
		"The address of this installation is not known here",
		"; besides: prefs clear.",
		"c1 (prod): answers", "c2 (dev): does not answer: timeout", "3 more not tested",
		"Reference values: in the backup, but this installation's are unknown",
		"Warnings:\n  - careful",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("preview lacks %q:\n%s", want, out.String())
		}
	}
	if !strings.Contains(out.String(), "settings.json") || !strings.Contains(out.String(), "yes") {
		t.Fatalf("settings row:\n%s", out.String())
	}
	// The same reference values; then ones that differ.
	out.Reset()
	pv = &backup.Preview{OriginUnproven: true}
	writePreview(&out, "b", b, pv, &backup.Env{Values: []byte("x: 1\n")})
	if !strings.Contains(out.String(), "does NOT prove it was made here") || !strings.Contains(out.String(), "Reference values: the same as here.") {
		t.Fatalf("preview:\n%s", out.String())
	}
	out.Reset()
	pv = &backup.Preview{ValuesDiff: []string{"x: 2 -> 1"}, Backup: backup.Summary{Installation: "other"}}
	writePreview(&out, "b", b, pv, &backup.Env{Values: []byte("x: 2\n")})
	if !strings.Contains(out.String(), "Made by ANOTHER installation (other; this one is -)") || !strings.Contains(out.String(), "differ (current -> backup") || !strings.Contains(out.String(), "  x: 2 -> 1\n") {
		t.Fatalf("preview:\n%s", out.String())
	}
}
