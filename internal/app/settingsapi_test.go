package app

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
	authv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	kfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
)

// fakeSup is the supervisor: it records restart requests and keeps the real
// settings store on disk.
type fakeSup struct {
	args  []string
	st    *settings.Store
	mu    sync.Mutex
	calls []string
}

func (f *fakeSup) Restart(reason string) {
	f.mu.Lock()
	f.calls = append(f.calls, reason)
	f.mu.Unlock()
}
func (f *fakeSup) Confirm() error { _, err := f.st.Confirm(time.Now()); return err }
func (f *fakeSup) Pending() *settings.Pending {
	file, _ := f.st.Load()
	return file.Pending
}
func (f *fakeSup) RestartedAt() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
func (f *fakeSup) Args() []string         { return f.args }

// dropArgs removes the flags names from the arguments k9w starts with, so that
// the console may set them (a flag-set value is refused: errDeploymentSet).
func (f *fakeSup) dropArgs(names ...string) {
	var out []string
	for i := 0; i < len(f.args); i++ {
		a := f.args[i]
		drop := false
		for _, n := range names {
			if a == "--"+n {
				drop = true
				i++ // its value
			} else if strings.HasPrefix(a, "--"+n+"=") {
				drop = true
			}
		}
		if !drop {
			out = append(out, a)
		}
	}
	f.args = out
}
func (f *fakeSup) Getenv(string) string   { return "" }
func (f *fakeSup) Store() *settings.Store { return f.st }
func (f *fakeSup) restarts() int          { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

// newSettingsEnv is newEnv with a supervisor (nil for none) and a cluster check.
func newSettingsEnv(t *testing.T, withSup bool, check func(context.Context, *config.Config) error) (*env, *fakeSup) {
	return newSettingsEnvRBAC(t, withSup, check, nil)
}

// newSettingsEnvRBAC also gives the groups API a (fake) Kubernetes client with
// k9w's own identity.
func newSettingsEnvRBAC(t *testing.T, withSup bool, check func(context.Context, *config.Config) error, rbac kubernetes.Interface) (*env, *fakeSup) {
	t.Helper()
	return newSettingsEnvDeps(t, withSup, check, rbac, nil)
}

// allowAllReviews is the client of an admin whose Kubernetes RBAC allows every
// SelfSubjectAccessReview (a cluster-admin).
func allowAllReviews() kubernetes.Interface {
	return reviewClient(func(*authv1.ResourceAttributes) bool { return true })
}

// reviewClient answers SelfSubjectAccessReviews with allow(attributes) and
// records nothing else.
func reviewClient(allow func(*authv1.ResourceAttributes) bool) *kfake.Clientset {
	cs := kfake.NewSimpleClientset()
	cs.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		rv := a.(k8stesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview).DeepCopy()
		rv.Status.Allowed = allow(rv.Spec.ResourceAttributes)
		return true, rv, nil
	})
	return cs
}

// newSettingsEnvDeps is newSettingsEnvRBAC with a hook on the Deps. By default
// the admin may bind every role and kubeconfig contexts are not inspected.
func newSettingsEnvDeps(t *testing.T, withSup bool, check func(context.Context, *config.Config) error, rbac kubernetes.Interface, mod func(*Deps)) (*env, *fakeSup) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	args := []string{"--kubeconfig=/unused", "--users-file=" + filepath.Join(t.TempDir(), "users.json"), "--external-url", origin, "--listen", addr}
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	fk := newFakeKube(t)
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	ub := store.NewMemoryBackend()
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	ab := &syncBuffer{}
	d := Deps{
		Factory: f, UsersBackend: ub, KeysBackend: store.NewMemoryBackend(), Audit: ab, Now: clk.Now,
		PasswordParams: cheap, RecheckInterval: 20 * time.Millisecond, Version: "v0.0.0-test", ClusterCheck: check, RBAC: rbac,
		AdminRBAC:        func(kube.Identity) (kubernetes.Interface, error) { return allowAllReviews(), nil },
		KubeconfigPolicy: func(string, string) error { return nil },
	}
	if mod != nil {
		mod(&d)
	}
	var sup *fakeSup
	if withSup {
		sup = &fakeSup{args: args, st: settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))}
		d.Supervisor = sup
	}
	a, err := New(context.Background(), cfg, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	openPrimary(t, a, cfg.Groups)
	srv.Config.Handler = a.Server.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, origin: origin, app: a, clock: clk, audit: ab, users: signedUsers(t, a, ub), kube: fk}, sup
}

func adminClient(t *testing.T, e *env) *client {
	t.Helper()
	e.addUser("root", "k9w:super-admin")
	c := e.client()
	c.enroll("root")
	return c
}

func put(c *client, body string) resp { return c.do(http.MethodPut, "/api/admin/settings", body) }

func TestSettingsUnavailableWithoutSupervisor(t *testing.T) {
	e, _ := newSettingsEnv(t, false, nil)
	c := adminClient(t, e)
	expect(t, c.do(http.MethodGet, "/api/admin/settings", ""), 501, "settings_unavailable")
	expect(t, put(c, `{"values":{"read-only":"false"}}`), 501, "settings_unavailable")
	expect(t, c.post("/api/admin/settings/confirm", ""), 501, "settings_unavailable")
}

func TestSettingsNeedAdminAndStepUp(t *testing.T) {
	e, sup := newSettingsEnv(t, true, nil)
	e.addUser("eve", "k9w:editor")
	c := e.client()
	c.enroll("eve")
	expect(t, c.do(http.MethodGet, "/api/admin/settings", ""), 403, "admin_required")
	expect(t, put(c, `{"values":{"read-only":"false"}}`), 403, "admin_required")

	a := adminClient(t, e)
	e.clock.Advance(6 * time.Minute) // past the 5 minute admin step-up window
	a.me()
	expect(t, put(a, `{"values":{"read-only":"false"}}`), 401, "stepup_required")
	expect(t, a.post("/api/admin/settings/confirm", ""), 401, "stepup_required")
	if sup.restarts() != 0 {
		t.Fatal("restart without step-up")
	}
	if r := a.do(http.MethodGet, "/api/admin/settings", ""); r.status != 200 {
		t.Fatalf("GET needs no step-up: %d", r.status)
	}
}

func TestSettingsGet(t *testing.T) {
	e, sup := newSettingsEnv(t, true, nil)
	c := adminClient(t, e)
	if _, err := sup.st.Update(func(f *settings.File) error { f.Values["session-idle-timeout"] = "45m"; return nil }); err != nil {
		t.Fatal(err)
	}
	r := c.do(http.MethodGet, "/api/admin/settings", "")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	m := r.json()
	rows, _ := m["settings"].([]any)
	// The backup keys are in Admin > Backup (backupSettingsAPI).
	if want := len(settings.Keys) - len(settings.InGroup(settings.GroupBackup)) - len(settings.InGroup(settings.GroupSecurity)); len(rows) != want {
		t.Fatalf("%d rows, want %d", len(rows), want)
	}
	byKey := map[string]map[string]any{}
	for _, x := range rows {
		row := x.(map[string]any)
		byKey[row["key"].(string)] = row
	}
	ro := byKey["read-only"]
	if ro["value"] != "true" || ro["default"] != "true" || ro["source"] != "default" || ro["kind"] != "bool" || ro["group"] != "features" || ro["confirm"] != false || ro["help"] == "" {
		t.Fatalf("read-only row %v", ro)
	}
	// A setting with a fixed set of values lists them; the others have no options.
	if ll, _ := byKey["log-level"]["options"].([]any); len(ll) != 4 || ll[0] != "debug" || ll[3] != "error" {
		t.Fatalf("log-level options %v", byKey["log-level"]["options"])
	}
	for k, row := range byKey {
		if _, has := row["options"]; has != (k == "log-level" || k == "debug-node-role") {
			t.Fatalf("%s: options %v", k, row["options"])
		}
	}
	if li := byKey["listen"]; li["source"] != "flag" || li["confirm"] != true || li["default"] != config.DefaultListen {
		t.Fatalf("listen row %v", li)
	}
	// The file says web, though the running app was not restarted with it.
	if id := byKey["session-idle-timeout"]; id["source"] != "web" {
		t.Fatalf("idle row %v", id)
	}
	if m["pending"] != nil || m["restartedAt"] != "2026-01-02T03:04:05Z" || !strings.HasSuffix(m["file"].(string), "settings.json") {
		t.Fatalf("%v", m)
	}
}

func TestSettingsPutErrors(t *testing.T) {
	check := func(context.Context, *config.Config) error { return errors.New("no route to host") }
	e, sup := newSettingsEnv(t, true, check)
	sup.dropArgs("listen")
	e.addUser("alice", "k9w:viewer", "k9w:editor")
	e.addUser("carol", "k9w:editor")
	c := adminClient(t, e)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()

	tests := []struct {
		name, body string
		status     int
		code       string
		msg        string
	}{
		{"malformed", `{"values":`, 400, "bad_request", ""},
		{"wrong shape", `{"values":{"read-only":false}}`, 400, "bad_request", ""},
		{"empty", `{"values":{}}`, 400, "nothing_to_change", ""},
		{"unknown key", `{"values":{"users-file":"/x"}}`, 400, "unknown_setting", "users-file"},
		{"unknown flag-like", `{"values":{"dev-kubeconfig":"true"}}`, 400, "unknown_setting", ""},
		{"bad bool", `{"values":{"read-only":"perhaps"}}`, 400, "invalid_setting", "read-only"},
		{"too short idle", `{"values":{"session-idle-timeout":"5s"}}`, 400, "invalid_setting", "timeouts"},
		{"bad duration", `{"values":{"session-idle-timeout":"banana"}}`, 400, "invalid_setting", "session-idle-timeout"},
		{"bad log level", `{"values":{"log-level":"loud"}}`, 400, "invalid_setting", "log-level"},
		{"bad timezone", `{"values":{"timezone":"Mars/Olympus"}}`, 400, "invalid_setting", "timezone"},
		{"local timezone", `{"values":{"timezone":"Local"}}`, 400, "invalid_setting", "timezone"},
		{"control chars", `{"values":{"context":"a\nb"}}`, 400, "invalid_setting", "context"},
		{"bad url", `{"values":{"external-url":"ftp://x"}}`, 400, "invalid_setting", "external-url"},
		{"no change", `{"values":{"read-only":"true"}}`, 400, "nothing_to_change", ""},
		{"null of nothing", `{"values":{"read-only":null}}`, 400, "nothing_to_change", ""},
		{"groups without admin", `{"values":{"groups":"k9w:viewer,k9w:editor"}}`, 409, "groups_admin", ""},
		{"groups in use", `{"values":{"groups":"k9w:super-admin,k9w:viewer"}}`, 409, "groups_in_use", "group k9w:editor is still used by: alice, carol"},
		{"empty groups", `{"values":{"groups":""}}`, 400, "invalid_setting", "groups"},
		{"listen taken", `{"values":{"listen":"` + busy.Addr().String() + `"}}`, 400, "listen_unavailable", ""},
		{"cluster down", `{"values":{"context":"other"}}`, 400, "cluster_unreachable", "the cluster is not reachable"},
		{"set by a flag", `{"values":{"external-url":"http://127.0.0.1:1/x"}}`, 409, "helm_managed", "--external-url is set by the deployment"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := put(c, tt.body)
			expect(t, r, tt.status, tt.code)
			if !strings.Contains(string(r.body), tt.msg) {
				t.Fatalf("message lacks %q: %s", tt.msg, r.body)
			}
		})
	}
	if sup.restarts() != 0 {
		t.Fatal("a refused change restarted the server")
	}
	if f, _ := sup.st.Load(); len(f.Values) != 0 || f.Pending != nil {
		t.Fatalf("a refused change was saved: %+v", f)
	}
}

func TestLocalSettingsFencedBeforeNextRestorePoll(t *testing.T) {
	keys := &flaky{MemoryBackend: store.NewMemoryBackend()}
	e, sup := newSettingsEnvDeps(t, true, nil, nil, func(d *Deps) {
		d.KeysBackend = keys
		d.RestorePoll = time.Hour
	})
	c := adminClient(t, e)
	keys.fail.Store(true)
	expect(t, put(c, `{"values":{"session-idle-timeout":"45m"}}`), 503, "settings_unwritable")
	keys.fail.Store(false)
	setKeys(t, keys, func(data map[string][]byte) {
		data[store.KeyRestoreLock] = lockJSON(t, "restore", e.clock.Now())
	})
	expect(t, put(c, `{"values":{"session-idle-timeout":"45m"}}`), 503, "settings_unwritable")
	if f, err := sup.st.Load(); err != nil || len(f.Values) != 0 || sup.restarts() != 0 {
		t.Fatalf("settings changed during restore: %+v, err %v, restarts %d", f, err, sup.restarts())
	}
}

func TestSettingsPutAndConfirm(t *testing.T) {
	e, sup := newSettingsEnv(t, true, nil)
	// The address is a web value here, not a flag: the console may change it.
	sup.dropArgs("external-url")
	if _, err := sup.st.Update(func(f *settings.File) error { f.Values["external-url"] = e.origin; return nil }); err != nil {
		t.Fatal(err)
	}
	c := adminClient(t, e)

	// A plain change: saved, restart, nothing to confirm.
	r := put(c, `{"values":{"read-only":"false","session-idle-timeout":" 45m "}}`)
	if r.status != 202 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if m := r.json(); m["restarting"] != true || m["confirmBy"] != nil || m["url"] != e.origin+"/" {
		t.Fatalf("%v", m)
	}
	f, _ := sup.st.Load()
	if f.Values["read-only"] != "false" || f.Values["session-idle-timeout"] != "45m" || f.Pending != nil || sup.restarts() != 1 {
		t.Fatalf("%+v restarts %d", f, sup.restarts())
	}
	expect(t, c.post("/api/admin/settings/confirm", ""), 409, "nothing_pending")

	// Removing an override that does nothing is no change.
	expect(t, put(c, `{"values":{"feature-exec":null}}`), 400, "nothing_to_change")

	// A network key waits for a confirmation, with the previous values kept.
	r = put(c, `{"values":{"external-url":"http://127.0.0.1:1/k9w","log-level":"debug"}}`)
	if r.status != 202 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	m := r.json()
	by, err := time.Parse(time.RFC3339, m["confirmBy"].(string))
	if err != nil || !by.After(e.clock.Now().Add(55*time.Second)) || m["url"] != "http://127.0.0.1:1/k9w/" {
		t.Fatalf("%v %v", m, err)
	}
	f, _ = sup.st.Load()
	if p := f.Pending; p == nil || len(p.Keys) != 1 || p.Keys[0] != "external-url" || p.Previous["read-only"] != "false" || p.Previous["external-url"] != e.origin {
		t.Fatalf("pending %+v", f.Pending)
	}
	if f.Values["external-url"] != "http://127.0.0.1:1/k9w" || f.Values["log-level"] != "debug" {
		t.Fatalf("values %+v", f.Values)
	}
	// While one is pending, another is refused: it would overwrite the way back.
	expect(t, put(c, `{"values":{"read-only":"true"}}`), 409, "change_pending")

	g := c.do(http.MethodGet, "/api/admin/settings", "")
	if p, _ := g.json()["pending"].(map[string]any); p == nil || p["secondsLeft"].(float64) < 55 || p["keys"].([]any)[0] != "external-url" {
		t.Fatalf("GET pending: %s", g.body)
	}

	if r := c.post("/api/admin/settings/confirm", ""); r.status != 200 || strings.TrimSpace(string(r.body)) != "{}" {
		t.Fatalf("confirm: %d %s", r.status, r.body)
	}
	if f, _ = sup.st.Load(); f.Pending != nil || f.Values["external-url"] == "" {
		t.Fatalf("after confirm %+v", f)
	}
	expect(t, c.post("/api/admin/settings/confirm", ""), 409, "nothing_pending")

	// null removes the web value; the flag value applies again.
	if r := put(c, `{"values":{"read-only":null}}`); r.status != 202 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if f, _ = sup.st.Load(); f.Values["read-only"] != "" || len(f.Values) != 3 {
		t.Fatalf("after null %+v", f.Values)
	}

	lines := e.audit.String()
	for _, want := range []string{
		`"user":"root","sourceIP":"127.0.0.1","action":"settings_change","resource":"settings","namespace":"","name":"read-only,session-idle-timeout","outcome":"success"`,
		`"action":"settings_change","resource":"settings","namespace":"","name":"external-url,log-level","outcome":"success"`,
		`"action":"settings_confirm","resource":"settings","namespace":"","name":"external-url","outcome":"success"`,
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("audit lacks %s\n%s", want, lines)
		}
	}
}

// A confirmation after the deadline is refused: the change is rolled back by the
// supervisor, which may still be busy with another restart when it arrives.
func TestSettingsConfirmAfterTheDeadlineIsRefused(t *testing.T) {
	e, sup := newSettingsEnv(t, true, nil)
	// The address is a web value here, not a flag: the console may change it.
	sup.dropArgs("external-url")
	if _, err := sup.st.Update(func(f *settings.File) error { f.Values["external-url"] = e.origin; return nil }); err != nil {
		t.Fatal(err)
	}
	c := adminClient(t, e)
	if r := c.do(http.MethodPut, "/api/admin/settings", `{"values":{"external-url":"http://127.0.0.1:1/k9w"}}`); r.status != 202 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	e.clock.Advance(settings.ConfirmWindow + time.Second)
	expect(t, c.post("/api/admin/settings/confirm", ""), 409, "confirm_expired")
	if f, _ := sup.st.Load(); f.Pending == nil {
		t.Fatal("the late confirm cleared the pending change")
	}
}
