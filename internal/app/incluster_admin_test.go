package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

// newClusterEnv is an app in in-cluster mode: no users file and no supervisor,
// accounts in an (in-memory) store, as in a pod.
func newClusterEnv(t *testing.T, extra ...string) *env { return newClusterEnvDir(t, "", extra...) }

// newClusterEnvDir is newClusterEnv with a data dir (--data-dir, a volume).
func newClusterEnvDir(t *testing.T, dataDir string, extra ...string) *env {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	args := append([]string{"--kubeconfig=/unused", "--users-file=" + filepath.Join(t.TempDir(), "users.json"), "--external-url", origin, "--listen", addr}, extra...)
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode, cfg.UsersFile, cfg.DataDir = config.ModeInCluster, "", dataDir
	fk := newFakeKube(t)
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	ub := store.NewMemoryBackend()
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	ab := &syncBuffer{}
	a, err := New(context.Background(), cfg, Deps{
		Factory: f, UsersBackend: ub, KeysBackend: store.NewMemoryBackend(), Audit: ab, Now: clk.Now,
		PasswordParams: cheap, RecheckInterval: 20 * time.Millisecond, Version: "v0.0.0-test",
		ClusterTest: fakeClusterTest, ClusterRateLimit: envClusterLimit,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	openPrimary(t, a, cfg.Groups)
	srv.Config.Handler = a.Server.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, origin: origin, app: a, clock: clk, audit: ab, users: signedUsers(t, a, ub), kube: fk}
}

func TestClusterAuditComesFromMemory(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e) // enrolling writes login and TOTP events
	r := c.do(http.MethodGet, "/api/admin/audit", "")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	m := r.json()
	if m["source"] != "memory" {
		t.Fatalf("source %v", m["source"])
	}
	if _, err := time.Parse(time.RFC3339, m["since"].(string)); err != nil {
		t.Fatalf("since %v: %v", m["since"], err)
	}
	events, _ := m["events"].([]any)
	if len(events) == 0 {
		t.Fatalf("no events: %s", r.body)
	}
	// What the memory holds is what stdout got, newest first. Only root's own
	// events are looked at: the checks of the clusters run in the background
	// and may record cluster_down (the fake API has no /readyz) at any time.
	mine, _ := c.do(http.MethodGet, "/api/admin/audit?user=root", "").json()["events"].([]any)
	if len(mine) == 0 {
		t.Fatalf("no events of root: %s", r.body)
	}
	first := mine[0].(map[string]any)
	if first["user"] != "root" || !strings.Contains(e.audit.String(), `"action":"`+first["action"].(string)+`"`) {
		t.Fatalf("first event %v", first)
	}

	// The same filters and paging as the file reader.
	r = c.do(http.MethodGet, "/api/admin/audit?user=root&limit=1", "")
	one := r.json()
	if got, _ := one["events"].([]any); len(got) != 1 || one["more"] != true {
		t.Fatalf("limit=1: %s", r.body)
	}
	r = c.do(http.MethodGet, "/api/admin/audit?user=nobody", "")
	if got, _ := r.json()["events"].([]any); len(got) != 0 {
		t.Fatalf("user=nobody: %s", r.body)
	}
	if !strings.Contains(string(r.body), `"events":[]`) {
		t.Fatalf("an empty page is [] not null: %s", r.body)
	}
	expect(t, c.do(http.MethodGet, "/api/admin/audit?limit=0", ""), 400, "bad_request")
	expect(t, c.do(http.MethodGet, "/api/admin/audit?before=yesterday", ""), 400, "bad_request")
	if r = c.do(http.MethodGet, "/api/admin/audit/actions", ""); r.status != 200 || !strings.Contains(string(r.body), "login") {
		t.Fatalf("actions: %d %s", r.status, r.body)
	}

	// Only admins read it.
	e.addUser("eve", "k9w:editor")
	ec := e.client()
	ec.enroll("eve")
	expect(t, ec.do(http.MethodGet, "/api/admin/audit", ""), 403, "admin_required")
}

func TestClusterAuditFollowsNewEvents(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	e.addUser("bob", "k9w:viewer")
	b := e.client()
	if r := b.login("bob", "wrong-password"); r.status == 200 {
		t.Fatalf("login with a wrong password: %d", r.status)
	}
	r := c.do(http.MethodGet, "/api/admin/audit?user=bob&outcome=failure", "")
	if got, _ := r.json()["events"].([]any); len(got) == 0 {
		t.Fatalf("the failed login is not in the memory log: %s", r.body)
	}
}

func TestClusterSettingsAreReadOnly(t *testing.T) {
	e := newClusterEnv(t, "--feature-exec", "--session-idle-timeout=45m")
	c := adminClient(t, e)
	r := c.do(http.MethodGet, "/api/admin/settings", "")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	m := r.json()
	if m["readOnly"] != true || !strings.Contains(m["hint"].(string), "Helm") || m["pending"] != nil {
		t.Fatalf("readOnly/hint/pending: %s", r.body)
	}
	rows, _ := m["settings"].([]any)
	// The backup keys are in Admin > Backup (backupSettingsAPI).
	if want := len(settings.Keys) - len(settings.InGroup(settings.GroupBackup)); len(rows) != want {
		t.Fatalf("%d rows, want %d", len(rows), want)
	}
	byKey := map[string]map[string]any{}
	for _, x := range rows {
		row := x.(map[string]any)
		byKey[row["key"].(string)] = row
	}
	if v := byKey["session-idle-timeout"]; v["value"] != "45m0s" || v["source"] != "flag" || v["help"] == "" {
		t.Fatalf("session-idle-timeout: %v", v)
	}
	if v := byKey["feature-exec"]; v["value"] != "true" || v["source"] != "flag" {
		t.Fatalf("feature-exec: %v", v)
	}
	if v := byKey["read-only"]; v["source"] != "default" {
		t.Fatalf("read-only: %v", v)
	}
	if strings.Contains(string(r.body), `"source":"web"`) {
		t.Fatalf("a cluster has no web values: %s", r.body)
	}

	expect(t, put(c, `{"values":{"read-only":"false"}}`), 409, "settings_managed")
	expect(t, c.post("/api/admin/settings/confirm", ""), 409, "settings_managed")
	// Nothing was written or restarted: the values are the same.
	if r2 := c.do(http.MethodGet, "/api/admin/settings", ""); string(r2.body) != string(r.body) {
		t.Fatalf("settings changed:\n%s\n%s", r.body, r2.body)
	}
}

// In a cluster the object storage settings of Admin > Backup are read-only:
// the chart's values with the source helm, never a secret, the values snippet;
// a save or a test is refused, and a cluster admin sees none of it.
func TestClusterBackupSettingsAreReadOnly(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	r := c.do(http.MethodGet, backupSettingsPath, "")
	expect(t, r, 200, "")
	m := r.json()
	if m["readOnly"] != true || !strings.Contains(m["hint"].(string), "Helm") || !strings.Contains(m["helm"].(string), "objectStorage:") {
		t.Fatalf("managed backup settings: %s", r.body)
	}
	if strings.Contains(string(r.body), `"source":"web"`) {
		t.Fatalf("a cluster has no web values: %s", r.body)
	}
	body := `{"values":{"backup-s3-bucket":"x","backup-s3-access-key-id":"AKIAX","backup-s3-secret-access-key":"` + testSecret + `"}}`
	expect(t, c.do(http.MethodPut, backupSettingsPath, body), 409, "settings_managed")
	expect(t, c.post(backupSettingsPath+"/test", body), 409, "settings_managed")
	if r2 := c.do(http.MethodGet, backupSettingsPath, ""); string(r2.body) != string(r.body) || strings.Contains(string(r2.body), testSecret) {
		t.Fatalf("backup settings changed: %s then %s", r.body, r2.body)
	}
	e.addUser("pat")
	pat := e.client()
	pat.enroll("pat")
	expect(t, pat.do(http.MethodGet, backupSettingsPath, ""), 403, "cluster_admin_required")
}

func TestClusterSettingsNeedAdmin(t *testing.T) {
	e := newClusterEnv(t)
	e.addUser("eve", "k9w:editor")
	c := e.client()
	c.enroll("eve")
	expect(t, c.do(http.MethodGet, "/api/admin/settings", ""), 403, "admin_required")
}

func TestClusterGroupsAreManaged(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	expect(t, c.post("/api/admin/groups", `{"name":"ops","role":"view"}`), 409, "groups_managed")
	expect(t, c.do(http.MethodDelete, "/api/admin/groups/ops", ""), 409, "groups_managed")
	expect(t, c.post("/api/admin/groups/ops/members", `{"add":["root"]}`), 409, "groups_managed")
}

// Local mode keeps reading the file.
func TestLocalAuditSourceIsFile(t *testing.T) {
	e, _ := newSettingsEnv(t, false, nil) // a users file in a temp dir: the audit file is next to it
	c := adminClient(t, e)
	m := c.do(http.MethodGet, "/api/admin/audit", "").json()
	if m["source"] != "file" || m["since"] != nil {
		t.Fatalf("%v", m)
	}
}

func TestMeSaysInCluster(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	if m := c.me().json(); m["inCluster"] != true {
		t.Fatalf("me: %v", m)
	}
	l, _ := newSettingsEnv(t, false, nil)
	lc := adminClient(t, l)
	if m := lc.me().json(); m["inCluster"] != nil {
		t.Fatalf("local me has inCluster: %v", m)
	}
}
