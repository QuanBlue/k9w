package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/store"
)

// amFlakyStore fails its reads or writes while told to.
type amFlakyStore struct {
	store.Backend
	loadDown, saveDown atomic.Bool
}

func newAMFlakyStore() *amFlakyStore { return &amFlakyStore{Backend: store.NewMemoryBackend()} }

func (b *amFlakyStore) Load(ctx context.Context) (store.Snapshot, error) {
	if b.loadDown.Load() {
		return store.Snapshot{}, errors.New("store down")
	}
	return b.Backend.Load(ctx)
}

func (b *amFlakyStore) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	if b.saveDown.Load() {
		return errors.New("store down")
	}
	return b.Backend.Save(ctx, base, data)
}

// alertRoutesClient serves the alert admin routes of api on their own server,
// signed in as c, so that a test chooses what stands behind them.
func alertRoutesClient(t *testing.T, c *client, api *alertsAPI) *client {
	t.Helper()
	e := c.e
	api.svc, api.reg = e.app.Auth, e.app.Clusters
	api.audit, api.now, api.log = e.app.Audit, e.clock.Now, e.app.logger()
	if api.limit == nil {
		api.limit = newNetLimiter(alertTestsPerMinute, time.Minute)
	}
	mux := http.NewServeMux()
	api.mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	shadow := *e
	shadow.srv, shadow.base = srv, ""
	out := *c
	out.e = &shadow
	return &out
}

const (
	dflt      = "/api/admin/clusters/default/alerts"
	noCluster = "/api/admin/clusters/nope/alerts"
)

func TestAlertRoutesWithoutAnAlertsService(t *testing.T) {
	e := newEnv(t)
	root := alertRoutesClient(t, adminClient(t, e), &alertsAPI{})

	for _, r := range [][3]string{
		{"GET", dflt + "/mutes", ""},
		{"POST", dflt + "/mutes", `{}`},
		{"DELETE", dflt + "/mutes", `{}`},
		{"GET", dflt + "/config", ""},
		{"PUT", dflt + "/config", `{}`},
		{"DELETE", dflt + "/config", ""},
		{"POST", dflt + "/config/test", `{}`},
		{"GET", dflt + "/history", ""},
		{"PUT", dflt + "/enabled", `{"enabled":true}`},
		{"PUT", dflt + "/channels", `{"channels":[]}`},
		{"DELETE", dflt + "/channels/telegram/shadowed", ""},
		{"GET", dflt + "/channels/telegram/telegram-chats", ""},
		{"POST", dflt + "/link-code", ""},
		{"DELETE", dflt + "/link", ""},
		{"POST", dflt + "/test", ""},
	} {
		if got := root.do(r[0], r[1], r[2]); got.status != 409 || got.code() != "alerts_disabled" {
			t.Errorf("%s %s: %d %s", r[0], r[1], got.status, got.body)
		}
	}
	if r := root.do("GET", dflt, ""); r.status != 200 || r.json()["enabled"] != false || r.json()["canManageBot"] != true {
		t.Errorf("view without alerts: %d %s", r.status, r.body)
	}
}

func TestAlertRoutesRefuseUnknownClustersAndOtherAdmins(t *testing.T) {
	e, root, pat := scopedEnvOf(t, newEnv(t, "--cluster-allow-cidrs=127.0.0.0/8"))
	routes := [][3]string{
		{"GET", "/mutes", ""},
		{"POST", "/mutes", `{}`},
		{"DELETE", "/mutes", `{}`},
		{"GET", "/config", ""},
		{"PUT", "/config", `{}`},
		{"DELETE", "/config", ""},
		{"POST", "/config/test", `{}`},
		{"GET", "/history", ""},
		{"PUT", "/channels", `{"channels":[]}`},
		{"DELETE", "/channels/telegram/shadowed", ""},
		{"GET", "/channels/telegram/telegram-chats", ""},
	}
	for _, r := range routes {
		if got := root.do(r[0], noCluster+r[1], r[2]); got.status != 404 || got.code() != "unknown_cluster" {
			t.Errorf("%s %s: %d %s", r[0], r[1], got.status, got.body)
		}
	}
	// pat administers prod only: a change of default is refused and audited.
	before := len(e.audit.String())
	expect(t, pat.do("PUT", dflt+"/config", `{"yaml":""}`), 403, "cluster_admin_required")
	expect(t, pat.do("DELETE", dflt+"/config", ""), 403, "cluster_admin_required")
	got := e.audit.String()[before:]
	if n := strings.Count(got, `"action":"alertmanager_config"`); n != 2 || !strings.Contains(got, `"outcome":"denied"`) {
		t.Fatalf("audit %s", got)
	}
}

func TestAlertRoutesWhenTheStoreFails(t *testing.T) {
	ab, am := newAMFlakyStore(), newAMFlakyStore()
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertsBackend, d.AlertmanagerBackend = ab, am }, "--alerts")
	root := adminClient(t, e)
	ab.loadDown.Store(true)
	am.loadDown.Store(true)

	for _, r := range [][3]string{
		{"GET", "/mutes", ""},
		{"POST", "/mutes", `{"kind":"crashloop","namespace":"a","name":"web","duration":"1h"}`},
		{"DELETE", "/mutes", `{"kind":"crashloop","namespace":"a","name":"web"}`},
		{"GET", "/config", ""},
		{"DELETE", "/config", ""},
		{"POST", "/config/test", `{"labels":{"alertname":"X"}}`},
		{"GET", "/history", ""},
		{"PUT", "/channels", `{"channels":[]}`},
		{"DELETE", "/channels/telegram/shadowed", ""},
		{"GET", "/channels/telegram/telegram-chats", ""},
		{"PUT", "/enabled", `{"enabled":false}`},
		{"DELETE", "/link?channelId=abc", ""},
	} {
		if got := root.do(r[0], dflt+r[1], r[2]); got.status != 503 || got.code() != "unavailable" {
			t.Errorf("%s %s: %d %s", r[0], r[1], got.status, got.body)
		}
	}
	for _, action := range []string{"alert_mute", "alert_unmute", "alert_switch", `"reset"`} {
		if strings.Contains(e.audit.String(), action) {
			t.Errorf("a failed change was audited as %s", action)
		}
	}
}

func TestAlertRoutesRefuseBadRequests(t *testing.T) {
	e := newEnv(t, "--alerts")
	root := adminClient(t, e)

	expect(t, root.do("POST", dflt+"/mutes", `{"kind":"nope","name":"web","duration":"1h"}`), 400, "invalid_alert")
	expect(t, root.do("DELETE", dflt+"/mutes", `{"kind":"crashloop"}`), 400, "invalid_alert")
	expect(t, root.do("POST", dflt+"/mutes", `{"kind":"crashloop","namespace":"a","name":"web","duration":"9y"}`), 400, "invalid_mute_duration")
	expect(t, root.do("POST", dflt+"/mutes", `{"kind":"crashloop","namespace":"a","name":"web","duration":"1h"}`), 409, "cannot_mute")
	expect(t, root.post(dflt+"/config/test", `{"other":1}`), 400, "invalid_body")
	expect(t, root.do("PUT", dflt+"/channels", `{}`), 400, "invalid_settings")
	expect(t, root.do("PUT", dflt+"/channels", `{"channels":[{"type":"pager"}]}`), 400, "invalid_settings")
	expect(t, root.do("DELETE", dflt+"/channels/c1/shadowed", ""), 400, "invalid_settings")
	expect(t, root.do("GET", dflt+"/channels/telegram/telegram-chats?chatId=5", ""), 400, "invalid")
	expect(t, root.do("DELETE", dflt+"/link?channelId=abc", ""), 400, "invalid_settings")
	expect(t, root.post(dflt+"/test", `{"channel":1}`), 400, "invalid_settings")

	before := len(e.audit.String())
	if r := root.do("DELETE", dflt+"/channels/telegram/shadowed", ""); r.status != 200 || r.json()["cluster"] != "default" {
		t.Fatalf("clear shadowed: %d %s", r.status, r.body)
	}
	if got := e.audit.String()[before:]; !strings.Contains(got, "cluster=default action=clear_shadowed_fields channel=telegram") {
		t.Fatalf("audit %s", got)
	}
}

func TestAlertPrivateSecretsInMattermostIsSavedAndAudited(t *testing.T) {
	e := newEnv(t, "--alerts")
	root := adminClient(t, e)
	cur := root.do("GET", dflt, "").json()["settings"].(map[string]any)
	cur["privateSecrets"], cur["mmSecretsInChat"] = true, true
	raw, err := json.Marshal(map[string]any{"rules": cur["rules"], "privateSecrets": true, "mmSecretsInChat": true})
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	r := root.do("PUT", dflt+"/settings", body)
	if r.status != 200 || r.json()["mmSecretsInChat"] != true {
		t.Fatalf("%d %s", r.status, r.body)
	}
	saved := alerts.Settings{PrivateSecrets: true, MMSecretsInChat: true}
	if got := alertSummary(saved); !strings.Contains(got, "privateSecrets=on+mmchat") {
		t.Fatalf("audit detail %q", got)
	}
}

func TestAlertChannelsFromTheDeploymentAndWithoutAKey(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(botToken), 0o600); err != nil {
		t.Fatal(err)
	}
	tg := newTGStub(t)
	e := newEnvDeps(t, "", func(d *Deps) { d.TelegramAPI = tg.srv.URL }, "--alerts-telegram-token-file="+token)
	root := adminClient(t, e)
	expect(t, root.do("PUT", dflt+"/channels", `{"channels":[{"id":"telegram","type":"telegram","token":"`+botToken2+`"}]}`), 409, "token_from_file")

	// An installation without a key cannot store a token.
	keyless, err := alerts.New(alerts.Options{Backend: store.NewMemoryBackend()})
	if err != nil {
		t.Fatal(err)
	}
	bare := alertRoutesClient(t, root, &alertsAPI{alerts: keyless})
	expect(t, bare.do("PUT", dflt+"/channels", `{"channels":[{"type":"telegram","token":"`+botToken2+`"}]}`), 501, "token_unavailable")

	// In a cluster, alerts switched on in the console only while Helm has them
	// off warn about the missing ClusterRole, unless Helm configures a channel.
	expect(t, root.do("PUT", dflt+"/enabled", `{"enabled":true}`), 200, "")
	inCluster := alertRoutesClient(t, root, &alertsAPI{alerts: e.app.alerts, inCluster: true})
	if r := inCluster.do("GET", dflt, ""); r.status != 200 || r.json()["helmWarning"] != nil {
		t.Fatalf("with a Helm token file: %d %s", r.status, r.body)
	}
}
