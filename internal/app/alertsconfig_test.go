package app

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts/am"

	"github.com/QuanBlue/k9w/internal/store"
)

const amConfigPath = "/api/admin/clusters/default/alerts/config"

func TestAlertsConfigAPI(t *testing.T) {
	backend := store.NewMemoryBackend()
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertmanagerBackend = backend }, "--alerts")
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root := e.client()
	root.enroll("root")
	bob := e.client()
	bob.enroll("bob")

	for _, r := range []resp{
		bob.do("GET", amConfigPath, ""),
		bob.do("PUT", amConfigPath, `{"yaml":"x"}`),
		bob.do("DELETE", amConfigPath, ""),
		bob.post(amConfigPath+"/test", `{"labels":{"alertname":"X"}}`),
		bob.do("GET", "/api/admin/clusters/default/alerts/history", ""),
	} {
		expect(t, r, 403, "admin_required")
	}

	v := root.do("GET", amConfigPath, "").json()
	if v["source"] != "default" || len(v["locked"].([]any)) != 0 || !strings.Contains(v["yaml"].(string), "group_wait: 30s") || v["hasInhibitRules"] != true {
		t.Fatalf("default view: %v", v)
	}

	// A YAML error says where.
	bad := root.do("PUT", amConfigPath, `{"yaml":"route:\n  receiver: ops\nreceivers:\n- name: ops\n  email_configs: []\n"}`)
	var be struct {
		Error struct {
			Code, Message string
			Line          int
		}
	}
	if err := json.Unmarshal(bad.body, &be); err != nil || bad.status != 400 || be.Error.Code != "invalid_config" || be.Error.Line != 5 {
		t.Fatalf("invalid config: %d %s", bad.status, bad.body)
	}
	expect(t, root.do("PUT", amConfigPath, `{"yaml":"route: {receiver: ops}\nreceivers: [{name: ops}]\n","bindings":{"ops":{"channels":["nope"]}}}`), 400, "invalid_config")
	expect(t, root.do("PUT", amConfigPath, `{"yaml":"x","extra":1}`), 400, "invalid_body")

	good := `{"yaml":"route:\n  receiver: ops\n  group_by: [alertname]\nreceivers:\n- name: ops\n  webhook_configs:\n  - url: https://hooks.example.com/k9w\n"}`
	r := root.do("PUT", amConfigPath, good)
	if v := r.json(); r.status != 200 || v["source"] != "stored" || v["updatedBy"] != "root" {
		t.Fatalf("saved: %d %s", r.status, r.body)
	}
	// The configuration is kept in the alerts receiver's store.
	snap, err := backend.Load(t.Context())
	if err != nil || snap.Data["cluster.default.amconfig"] == nil {
		t.Fatalf("receiver store: %v %v", keysOfSnap(snap), err)
	}

	rt := root.post(amConfigPath+"/test", `{"labels":{"alertname":"HighLatency"}}`).json()
	routes, _ := rt["routes"].([]any)
	if len(routes) != 1 {
		t.Fatalf("route test: %v", rt)
	}
	// The fields the console reads (web/src/views/alerts/amApi.ts TestRoute).
	r0 := routes[0].(map[string]any)
	for _, k := range []string{"receiver", "groupBy", "groupWait", "groupInterval", "repeatInterval", "continue"} {
		if _, ok := r0[k]; !ok {
			t.Errorf("route test lacks %q: %v", k, r0)
		}
	}
	if r0["receiver"] != "ops" || r0["webhooks"] != float64(1) || r0["continue"] != false {
		t.Fatalf("route test: %v", rt)
	}
	if _, ok := rt["silencedBy"].([]any); !ok {
		t.Fatalf("route test silencedBy: %v", rt)
	}
	expect(t, root.post(amConfigPath+"/test", `{"labels":{}}`), 400, "invalid_config")

	h := root.do("GET", "/api/admin/clusters/default/alerts/history?limit=10", "").json()
	if _, ok := h["records"].([]any); !ok || h["more"] != false {
		t.Fatalf("history: %v", h)
	}
	if h := root.do("GET", "/api/admin/clusters/default/alerts/history?limit=10&before=2026-12-01T00:00:00Z", "").json(); h["more"] != false {
		t.Fatalf("history before: %v", h)
	}
	expect(t, root.do("GET", "/api/admin/clusters/default/alerts/history?limit=0", ""), 400, "invalid_limit")
	expect(t, root.do("GET", "/api/admin/clusters/default/alerts/history?before=yesterday", ""), 400, "invalid_before")

	if v := root.do("DELETE", amConfigPath, "").json(); v["source"] != "default" {
		t.Fatalf("reset: %v", v)
	}
	logged := e.audit.String()
	for _, want := range []string{"alertmanager_config", "receiver=ops webhooks=hooks.example.com", "reset"} {
		if !strings.Contains(logged, want) {
			t.Errorf("audit lacks %q", want)
		}
	}
	if strings.Contains(logged, "/k9w") {
		t.Error("the audit log has a whole webhook URL")
	}
}

func keysOfSnap(s store.Snapshot) []string {
	var out []string
	for k := range s.Data {
		out = append(out, k)
	}
	return out
}

func TestAlertHistoryCursorKeepsTies(t *testing.T) {
	backend := store.NewMemoryBackend()
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertmanagerBackend = backend }, "--alerts")
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")

	ctx := t.Context()
	stamp := time.Date(2026, 12, 18, 9, 0, 0, 123, time.UTC)
	const key = "cluster.default.amhistory"
	appendRecords := func(add []am.Record) {
		t.Helper()
		snap, err := backend.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := am.AppendHistory(snap.Data[key], add, stamp)
		if err != nil {
			t.Fatal(err)
		}
		snap.Data[key] = raw
		if err := backend.Save(ctx, snap, snap.Data); err != nil {
			t.Fatal(err)
		}
	}
	appendRecords([]am.Record{
		{At: stamp.Add(-time.Second), Fingerprint: "fp", Event: am.EventFired},
		{At: stamp, Fingerprint: "fp", Event: am.EventSilenced},
		{At: stamp, Fingerprint: "other", Event: am.EventSent},
		{At: stamp, Fingerprint: "fp", Event: am.EventFailed},
		{At: stamp, Fingerprint: "fp", Event: am.EventResolved},
	})
	const path = "/api/admin/clusters/default/alerts/history?limit=1&fingerprint=fp"
	get := func(before string) map[string]any {
		t.Helper()
		r := root.do("GET", path+"&before="+url.QueryEscape(before), "")
		if r.status != 200 {
			t.Fatalf("before %q: %d %s", before, r.status, r.body)
		}
		return r.json()
	}
	check := func(page map[string]any, event string, more bool) string {
		t.Helper()
		records := page["records"].([]any)
		cursor, _ := page["nextBefore"].(string)
		if len(records) != 1 || records[0].(map[string]any)["event"] != event || page["more"] != more || (cursor != "") != more {
			t.Fatalf("want %s, more=%v: %v", event, more, page)
		}
		return cursor
	}

	cursor := check(get(""), am.EventResolved, true)
	// Records added at the same time after page one stay ahead of its cursor.
	appendRecords([]am.Record{{At: stamp, Fingerprint: "fp", Event: am.EventSent}})
	cursor = check(get(cursor), am.EventFailed, true)
	cursor = check(get(cursor), am.EventSilenced, true)
	check(get(cursor), am.EventFired, false)
	check(get(stamp.Format(time.RFC3339Nano)), am.EventFired, false)
	expect(t, root.do("GET", path+"&before="+url.QueryEscape(stamp.Format(time.RFC3339Nano)+"/0"), ""), 400, "invalid_before")
}
