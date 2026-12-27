package app

import (
	"context"
	"io"
	"log/slog"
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
	return newClusterEnvWithDeps(t, dataDir, nil, extra...)
}

func newClusterEnvWithDeps(t *testing.T, dataDir string, mod func(*Deps), extra ...string) *env {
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
	deps := Deps{
		Factory: f, UsersBackend: ub, KeysBackend: store.NewMemoryBackend(), Audit: ab, Now: clk.Now,
		PasswordParams: cheap, RecheckInterval: 20 * time.Millisecond, Version: "v0.0.0-test",
		ClusterTest: fakeClusterTest, ClusterRateLimit: envClusterLimit,
	}
	if mod != nil {
		mod(&deps)
	}
	a, err := New(context.Background(), cfg, deps)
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

func TestClusterSettingsLiveAndManaged(t *testing.T) {
	e := newClusterEnv(t, "--feature-exec", "--session-idle-timeout=45m")
	c := adminClient(t, e)
	r := c.do(http.MethodGet, "/api/admin/settings", "")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	m := r.json()
	if m["readOnly"] != false || m["live"] != true || m["file"] != "Secret "+store.SettingsSecretName || !strings.Contains(m["hint"].(string), store.SettingsSecretName) || m["pending"] != nil {
		t.Fatalf("readOnly/live/file/hint/pending: %s", r.body)
	}
	rows, _ := m["settings"].([]any)
	// The backup keys are in Admin > Backup (backupSettingsAPI).
	if want := len(settings.Keys) - len(settings.InGroup(settings.GroupBackup)) - len(settings.InGroup(settings.GroupSecurity)); len(rows) != want {
		t.Fatalf("%d rows, want %d", len(rows), want)
	}
	indexByKey := func(list []any) map[string]map[string]any {
		out := make(map[string]map[string]any, len(list))
		for _, x := range list {
			row := x.(map[string]any)
			out[row["key"].(string)] = row
		}
		return out
	}
	byKey := indexByKey(rows)
	for _, k := range []string{"read-only", "feature-exec", "feature-secret-reveal", "session-idle-timeout", "session-absolute-timeout", "exec-idle-timeout", "state-read-timeout", "state-unreadable-after", "feature-port-forward", "timezone"} {
		row := byKey[k]
		if row == nil || row["readOnly"] == true || row["readOnlyReason"] != nil {
			t.Fatalf("%s should be live-editable: %v", k, row)
		}
	}
	for _, k := range []string{"listen", "external-url", "groups", "trusted-proxies", "kubeconfig", "context", "feature-ai", "log-level"} {
		row := byKey[k]
		if row == nil || row["readOnly"] != true || strings.TrimSpace(row["readOnlyReason"].(string)) == "" {
			t.Fatalf("%s should be read-only with reason: %v", k, row)
		}
	}
	if v := byKey["session-idle-timeout"]; v["value"] != "45m0s" || v["source"] != "helm" || v["help"] == "" {
		t.Fatalf("session-idle-timeout: %v", v)
	}
	if v := byKey["feature-exec"]; v["value"] != "true" || v["source"] != "helm" || v["deploymentSet"] != true {
		t.Fatalf("feature-exec: %v", v)
	}
	if v := byKey["read-only"]; v["source"] != "default" {
		t.Fatalf("read-only: %v", v)
	}

	// A value Helm sets is not changed in the console (no override step any more).
	expect(t, put(c, `{"values":{"feature-exec":"false"}}`), 409, "helm_managed")
	expect(t, put(c, `{"values":{"session-idle-timeout":"20m"}}`), 409, "helm_managed")

	// Super-admin saves live runtime edits without restarting pods.
	wr := put(c, `{"values":{"read-only":"false","timezone":"Asia/Ho_Chi_Minh"}}`)
	if wr.status != 200 {
		t.Fatalf("live PUT = %d %s", wr.status, wr.body)
	}
	wm := wr.json()
	if wm["restarting"] != false || wm["confirmBy"] != nil {
		t.Fatalf("live PUT response = %s", wr.body)
	}
	r2 := c.do(http.MethodGet, "/api/admin/settings", "")
	byKey2 := indexByKey(r2.json()["settings"].([]any))
	if byKey2["read-only"]["value"] != "false" || byKey2["read-only"]["source"] != "web" {
		t.Fatalf("read-only after save: %v", byKey2["read-only"])
	}
	if byKey2["feature-exec"]["value"] != "true" || byKey2["feature-exec"]["source"] != "helm" {
		t.Fatalf("feature-exec after save: %v", byKey2["feature-exec"])
	}
	me := c.do(http.MethodGet, "/api/me", "").json()
	feats := me["features"].(map[string]any)
	if feats["readOnly"] != false || feats["exec"] != true {
		t.Fatalf("/api/me features after live save = %v", feats)
	}
	if me["timezone"] != "Asia/Ho_Chi_Minh" {
		t.Fatalf("/api/me timezone after live save = %v", me["timezone"])
	}

	// Resetting a live key restores its deployment value and source.
	if rr := put(c, `{"values":{"read-only":null}}`); rr.status != 200 {
		t.Fatalf("reset PUT = %d %s", rr.status, rr.body)
	}
	r3 := c.do(http.MethodGet, "/api/admin/settings", "")
	byKey3 := indexByKey(r3.json()["settings"].([]any))
	if byKey3["read-only"]["value"] != "true" || byKey3["read-only"]["source"] != "default" {
		t.Fatalf("read-only after reset: %v", byKey3["read-only"])
	}

	// Helm-only keys stay read-only and refuse edits with 409 settings_managed.
	expect(t, put(c, `{"values":{"listen":"0.0.0.0:9090"}}`), 409, "settings_managed")
	expect(t, put(c, `{"values":{"groups":"k9w:super-admin"}}`), 409, "settings_managed")
	expect(t, put(c, `{"values":{"feature-ai":"true"}}`), 409, "settings_managed")
	expect(t, c.post("/api/admin/settings/confirm", ""), 409, "nothing_pending")

	// Non-super-admin cannot view or edit settings.
	e.addUser("eve", "k9w:editor")
	ec := e.client()
	ec.enroll("eve")
	expect(t, ec.do(http.MethodGet, "/api/admin/settings", ""), 403, "admin_required")
	expect(t, put(ec, `{"values":{"read-only":"false"}}`), 403, "admin_required")

	t.Run("replica sync and live log level", func(t *testing.T) {
		sharedSB := store.NewMemoryBackend()
		lv1, lv2 := new(slog.LevelVar), new(slog.LevelVar)
		e1 := newClusterEnvWithDeps(t, "", func(d *Deps) {
			d.SettingsBackend = sharedSB
			d.LogLevel = lv1
		})
		c1 := adminClient(t, e1)
		if resp := put(c1, `{"values":{"log-level":"debug","feature-exec":"true"}}`); resp.status != 200 {
			t.Fatalf("replica 1 live PUT = %d %s", resp.status, resp.body)
		}
		if lv1.Level() != slog.LevelDebug {
			t.Fatalf("replica 1 level = %v, want debug", lv1.Level())
		}

		e2 := newClusterEnvWithDeps(t, "", func(d *Deps) {
			d.SettingsBackend = sharedSB
			d.LogLevel = lv2
		})
		if err := e2.app.runtime.Reload(context.Background()); err != nil {
			t.Fatalf("replica 2 Reload: %v", err)
		}
		if lv2.Level() != slog.LevelDebug {
			t.Fatalf("replica 2 level = %v, want debug", lv2.Level())
		}
		if !e2.app.runtime.Features().Exec {
			t.Fatal("replica 2 Exec = false, want true")
		}
	})

	t.Run("fallback to managed read-only when SettingsBackend fails", func(t *testing.T) {
		eb := newClusterEnvWithDeps(t, "", func(d *Deps) {
			d.SettingsBackend = failingBackend{loadErr: store.ErrNotFound}
		}, "--feature-exec")
		cb := adminClient(t, eb)
		rb := cb.do(http.MethodGet, "/api/admin/settings", "")
		if rb.status != 200 {
			t.Fatalf("%d %s", rb.status, rb.body)
		}
		mb := rb.json()
		if mb["readOnly"] != true || mb["live"] != nil || !strings.Contains(mb["hint"].(string), "Helm") {
			t.Fatalf("fallback readOnly/live/hint = %s", rb.body)
		}
		expect(t, put(cb, `{"values":{"read-only":"false"}}`), 409, "settings_managed")
		expect(t, cb.post("/api/admin/settings/confirm", ""), 409, "settings_managed")
	})

	t.Run("assistant reads live ReadOnly from runtimeSettings", func(t *testing.T) {
		eAI := newClusterEnvWithDeps(t, "", func(d *Deps) {
			d.SettingsBackend = store.NewMemoryBackend()
		}, "--feature-ai")
		cAI := adminClient(t, eAI)
		rAI := cAI.do(http.MethodGet, "/api/ai/config", "")
		if rAI.status != 200 || rAI.json()["readOnly"] != true {
			t.Fatalf("initial /api/ai/config = %d %s", rAI.status, rAI.body)
		}
		expect(t, put(cAI, `{"values":{"read-only":"false"}}`), 200, "")
		rAI2 := cAI.do(http.MethodGet, "/api/ai/config", "")
		if rAI2.status != 200 || rAI2.json()["readOnly"] != false {
			t.Fatalf("updated /api/ai/config = %d %s", rAI2.status, rAI2.body)
		}
	})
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
	expect(t, pat.do(http.MethodGet, backupSettingsPath, ""), 403, "admin_required")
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

func TestClusterStateTimeoutsApplyLive(t *testing.T) {
	// A timeout Helm sets is not changed in the console.
	helm := newClusterEnv(t, "--state-read-timeout=25s")
	expect(t, put(adminClient(t, helm), `{"values":{"state-read-timeout":"1m"}}`), 409, "helm_managed")

	e := newClusterEnv(t)
	c := adminClient(t, e)
	for _, diff := range []string{
		`{"state-read-timeout":"bad"}`,
		`{"state-unreadable-after":"16m"}`,
		`{"state-read-timeout":"1m","state-unreadable-after":"30s"}`,
	} {
		expect(t, put(c, `{"values":`+diff+`}`), 400, "invalid_setting")
	}
	for _, tc := range []struct {
		diff        string
		read, after time.Duration
	}{
		{`{"state-read-timeout":"1m","state-unreadable-after":"1m"}`, time.Minute, time.Minute},
		{`{"state-read-timeout":null,"state-unreadable-after":null}`, 20 * time.Second, 2 * time.Minute},
	} {
		resp := put(c, `{"values":`+tc.diff+`}`)
		if resp.status != 200 || resp.json()["restarting"] != false {
			t.Fatalf("save: %d %s", resp.status, resp.body)
		}
		if read, after := e.app.restore.timeouts.current(); read != tc.read || after != tc.after {
			t.Fatalf("watcher has %s/%s, want %s/%s", read, after, tc.read, tc.after)
		}
	}
}
