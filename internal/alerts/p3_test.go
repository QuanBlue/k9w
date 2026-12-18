package alerts

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/api/v2/models"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestMoveAMStateToTheReceiverStore(t *testing.T) {
	ctx := t.Context()
	alertsB, amB := store.NewMemoryBackend(), store.NewMemoryBackend()
	seed := map[string][]byte{
		clusterKey(primaryID, keySilences): []byte("old-silences"),
		clusterKey(primaryID, keyNflog):    []byte("old-nflog"),
		clusterKey("prod", keySilences):    []byte("prod-silences"),
		clusterKey(primaryID, keySettings): []byte(`{}`),
	}
	save := func(b store.Backend, data map[string][]byte) error {
		snap, err := b.Load(ctx)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return b.Save(ctx, snap, data)
	}
	if err := save(alertsB, seed); err != nil {
		t.Fatal(err)
	}
	// The receiver's store already has prod's silences: they are kept.
	if err := save(amB, map[string][]byte{clusterKey("prod", keySilences): []byte("new-prod")}); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(o *Options) { o.Backend = alertsB; o.AMBackend = amB })
	if err := e.s.moveAMState(ctx); err != nil {
		t.Fatal(err)
	}
	am, _ := amB.Load(ctx)
	al, _ := alertsB.Load(ctx)
	if string(am.Data[clusterKey(primaryID, keySilences)]) != "old-silences" || string(am.Data[clusterKey(primaryID, keyNflog)]) != "old-nflog" || string(am.Data[clusterKey("prod", keySilences)]) != "new-prod" {
		t.Fatalf("receiver store: %q", am.Data)
	}
	for _, k := range []string{clusterKey(primaryID, keySilences), clusterKey(primaryID, keyNflog), clusterKey("prod", keySilences)} {
		if _, ok := al.Data[k]; ok {
			t.Fatalf("%s left in the alerts store", k)
		}
	}
	if _, ok := al.Data[clusterKey(primaryID, keySettings)]; !ok {
		t.Fatal("settings moved")
	}
	// Run again: nothing to do.
	if err := e.s.moveAMState(ctx); err != nil {
		t.Fatal(err)
	}
	// Without a receiver store, nothing moves.
	other := newEnv(t, func(o *Options) { o.Backend = store.NewMemoryBackend() })
	if err := other.s.moveAMState(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestAMBackupKeepsOnlyConfigAndSilences(t *testing.T) {
	stored, _ := json.Marshal(am.Stored{YAML: "route: {receiver: r}\nreceivers: [{name: r}]\n"})
	sil, _ := am.LoadSilences(nil)
	silRaw, _ := sil.Snapshot()
	data := map[string][]byte{
		clusterKey(primaryID, keyAMConfig):  stored,
		clusterKey(primaryID, keySilences):  silRaw,
		clusterKey(primaryID, keyNflog):     []byte("log"),
		clusterKey(primaryID, keyAMHistory): []byte("hist"),
		clusterKey(primaryID, "extalerts"):  []byte("ext"),
		clusterKey(primaryID, "amtokens"):   []byte("tokens"),
	}
	b := AMBackup(data)
	_, hasCfg := b[clusterKey(primaryID, keyAMConfig)]
	_, hasSil := b[clusterKey(primaryID, keySilences)]
	if len(b) != 2 || !hasCfg || !hasSil {
		t.Fatalf("backup keys: %v", keysOf(b))
	}
	if err := CheckAM(b); err != nil {
		t.Fatal(err)
	}
	if err := CheckAM(map[string][]byte{clusterKey(primaryID, keyAMConfig): []byte("{")}); err == nil {
		t.Fatal("a broken configuration passes")
	}
	// A restore replaces the configurations and silences and keeps the rest;
	// a cluster the backup has no configuration for loses its own.
	cur := map[string][]byte{
		clusterKey("prod", keyAMConfig):    []byte("prod-config"),
		clusterKey(primaryID, "amtokens"):  []byte("current-tokens"),
		clusterKey(primaryID, "extalerts"): []byte("current-ext"),
	}
	got := AMRestore(data, cur)
	if string(got[clusterKey(primaryID, "amtokens")]) != "current-tokens" || string(got[clusterKey(primaryID, "extalerts")]) != "current-ext" ||
		got[clusterKey("prod", keyAMConfig)] != nil || string(got[clusterKey(primaryID, keyAMConfig)]) != string(stored) || got[clusterKey(primaryID, keyNflog)] != nil {
		t.Fatalf("restored: %v", keysOf(got))
	}
}

func keysOf(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func extAlert(name string, labels model.LabelSet, now time.Time, desc string) *alert.Alert {
	ls := model.LabelSet{"alertname": model.LabelValue(name), "severity": "warning"}
	for k, v := range labels {
		ls[k] = v
	}
	return alert.New(model.Alert{
		Labels: ls, Annotations: model.LabelSet{"description": model.LabelValue(desc)},
		StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
	}, now, false)
}

func TestQuerierAlertsGroupsAndSilences(t *testing.T) {
	src := &fakeSource{}
	e := newEnv(t, func(o *Options) { o.External = src })
	ctx := t.Context()
	now := e.clock.now()
	src.alerts = map[string][]*alert.Alert{primaryID: {
		extAlert("HighLatency", model.LabelSet{"pod": "a"}, now, ""),
		extAlert("HighLatency", model.LabelSet{"pod": "b"}, now, ""),
	}}
	var q am.Querier = e.s
	all := am.AlertFilter{Active: true, Silenced: true, Inhibited: true, Unprocessed: true}
	alerts, err := q.Alerts(ctx, primaryID, all)
	if err != nil || len(alerts) != 2 || *alerts[0].Status.State != "active" || len(alerts[0].Receivers) != 1 || *alerts[0].Receivers[0].Name != am.DefaultReceiver {
		t.Fatalf("alerts: %+v, %v", alerts, err)
	}
	groups, err := q.Groups(ctx, primaryID, all)
	if err != nil || len(groups) != 1 || len(groups[0].Alerts) != 2 || *groups[0].Receiver.Name != am.DefaultReceiver {
		t.Fatalf("groups: %+v, %v", groups, err)
	}
	st, err := q.Status(ctx, primaryID)
	if err != nil || !strings.Contains(*st.Config.Original, "group_by") {
		t.Fatalf("status: %+v, %v", st, err)
	}
	if rs, err := q.Receivers(ctx, primaryID); err != nil || len(rs) != 1 {
		t.Fatalf("receivers: %+v, %v", rs, err)
	}

	str := func(s string) *string { return &s }
	yes, no := true, false
	start, end := strfmt.DateTime(now), strfmt.DateTime(now.Add(time.Hour))
	ps := &models.PostableSilence{Silence: models.Silence{
		Matchers: models.Matchers{{Name: str("pod"), Value: str("a"), IsEqual: &yes, IsRegex: &no}},
		StartsAt: &start, EndsAt: &end, CreatedBy: str("someone else"), Comment: str("maintenance"),
	}}
	id, err := q.PutSilence(ctx, primaryID, ps, "alice")
	if err != nil || id == "" {
		t.Fatalf("put silence: %q, %v", id, err)
	}
	got, err := q.Silence(ctx, primaryID, id)
	if err != nil || *got.CreatedBy != "alice" || *got.Status.State != "active" {
		t.Fatalf("silence: %+v, %v", got, err)
	}
	alerts, _ = q.Alerts(ctx, primaryID, all)
	silenced := 0
	for _, a := range alerts {
		if *a.Status.State == "suppressed" && len(a.Status.SilencedBy) == 1 && a.Status.SilencedBy[0] == id {
			silenced++
		}
	}
	if silenced != 1 {
		t.Fatalf("silenced alerts: %d", silenced)
	}
	if active, _ := q.Alerts(ctx, primaryID, am.AlertFilter{Active: true}); len(active) != 1 {
		t.Fatalf("active only: %d", len(active))
	}
	// Update in place: same ID, new comment.
	ps.ID = id
	ps.Comment = str("longer maintenance")
	if id2, err := q.PutSilence(ctx, primaryID, ps, "alice"); err != nil || id2 != id {
		t.Fatalf("update: %q, %v", id2, err)
	}
	if err := q.ExpireSilence(ctx, primaryID, id); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.Silence(ctx, primaryID, id); *got.Status.State != "expired" {
		t.Fatalf("expired: %s", *got.Status.State)
	}
	if list, err := q.Silences(ctx, primaryID); err != nil || len(list) != 1 {
		t.Fatalf("silences: %d, %v", len(list), err)
	}
	// Errors.
	if _, err := q.Silence(ctx, primaryID, "nope"); !errors.Is(err, am.ErrNotFound) {
		t.Fatalf("unknown silence: %v", err)
	}
	if err := q.ExpireSilence(ctx, primaryID, "nope"); !errors.Is(err, am.ErrNotFound) {
		t.Fatalf("expire unknown: %v", err)
	}
	bad := &models.PostableSilence{Silence: models.Silence{Matchers: models.Matchers{}, StartsAt: &start, EndsAt: &end, CreatedBy: str("x"), Comment: str("x")}}
	if _, err := q.PutSilence(ctx, primaryID, bad, "alice"); !errors.Is(err, am.ErrInvalid) {
		t.Fatalf("invalid silence: %v", err)
	}
	if _, err := q.Alerts(ctx, "no-such-cluster", all); !errors.Is(err, am.ErrNotFound) {
		t.Fatalf("unknown cluster: %v", err)
	}
	// Another replica (another Service on the same stores) sees the silence.
	other := newEnv(t, func(o *Options) { o.Backend = e.s.o.Backend; o.External = src })
	if list, err := other.s.Silences(ctx, primaryID); err != nil || len(list) != 1 {
		t.Fatalf("other replica: %d, %v", len(list), err)
	}
}

func TestSourceSilentRule(t *testing.T) {
	src := &fakeSource{}
	e := newEnv(t, func(o *Options) { o.External = src })
	ctx := t.Context()
	st := DefaultSettings()
	r := st.Rules[KindAlertSourceSilent]
	if r.Enabled || r.Threshold != 15 {
		t.Fatalf("default rule: %+v", r)
	}
	r.Enabled = true
	st.Rules[KindAlertSourceSilent] = r
	// Never received anything: nothing to say.
	if f, err := e.s.sourceSilent(ctx, primaryID, r, e.clock.now()); err != nil || f != nil {
		t.Fatalf("never received: %+v, %v", f, err)
	}
	src.alerts = map[string][]*alert.Alert{primaryID: {extAlert("Watchdog", nil, e.clock.now(), "")}}
	e.s.flush(ctx, primaryID, st, groupID)
	e.clock.add(14 * time.Minute)
	if f, _ := e.s.sourceSilent(ctx, primaryID, r, e.clock.now()); f != nil {
		t.Fatalf("silent before the threshold: %+v", f)
	}
	e.clock.add(2 * time.Minute)
	f, err := e.s.sourceSilent(ctx, primaryID, r, e.clock.now())
	if err != nil || f == nil || f.Kind != KindAlertSourceSilent || !strings.Contains(f.Detail, "16 minutes") {
		t.Fatalf("silent: %+v, %v", f, err)
	}
	// check() opens it.
	e.s.check(ctx, primaryID, st)
	rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	found := false
	for _, o := range rt.Open {
		found = found || o.Kind == KindAlertSourceSilent
	}
	if !found {
		t.Fatalf("not opened: %+v", rt.Open)
	}
	// A day later, the source is taken as gone for good.
	e.clock.add(24 * time.Hour)
	if f, _ := e.s.sourceSilent(ctx, primaryID, r, e.clock.now()); f != nil {
		t.Fatalf("still silent after a day: %+v", f)
	}
}

func TestPerGroupRepeat(t *testing.T) {
	src := &fakeSource{}
	e := newEnv(t, func(o *Options) { o.External = src })
	e.linkGroup(t)
	ctx, st := t.Context(), DefaultSettings()
	// The source sends its firing alerts again and again.
	resend := func(pods ...string) {
		src.alerts = map[string][]*alert.Alert{}
		for _, p := range pods {
			src.alerts[primaryID] = append(src.alerts[primaryID], extAlert("HighLatency", model.LabelSet{"pod": model.LabelValue(p)}, e.clock.now(), ""))
		}
	}
	resend("a")
	e.s.flush(ctx, primaryID, st, groupID)
	// A second alert joins the group later; it goes out with the next flush.
	e.clock.add(2 * time.Hour)
	resend("a", "b")
	e.s.flush(ctx, primaryID, st, groupID)
	if n := len(e.tg.messages()); n != 2 {
		t.Fatalf("after the second alert: %d messages", n)
	}
	// As upstream, repeat_interval counts from the group's last notification
	// (the one about b), not from each alert's: a, first told 4h ago, does
	// not repeat on its own.
	e.clock.add(2*time.Hour + time.Minute)
	resend("a", "b")
	e.s.flush(ctx, primaryID, st, groupID)
	if n := len(e.tg.messages()); n != 2 {
		t.Fatalf("repeated per alert: %d messages", n)
	}
	// 4h after the group's last notification, the group repeats with both.
	e.clock.add(2 * time.Hour)
	resend("a", "b")
	e.s.flush(ctx, primaryID, st, groupID)
	m := e.tg.messages()
	if len(m) != 3 || !strings.Contains(m[2].Text, "Still open") || !strings.Contains(m[2].Text, "pod=a") || !strings.Contains(m[2].Text, "pod=b") {
		t.Fatalf("group repeat: %+v", m)
	}
}

// group_wait and group_interval as Alertmanager's dispatcher uses them: a new
// group waits group_wait, an alert that joins a group already told waits for
// the group's next flush, group_interval after the last one.
func TestGroupWaitAndInterval(t *testing.T) {
	src := &fakeSource{}
	e := newEnv(t, func(o *Options) { o.External = src })
	e.linkGroup(t)
	ctx, st := t.Context(), DefaultSettings()
	started := map[string]time.Time{}
	send := func(pods ...string) int {
		src.alerts = map[string][]*alert.Alert{}
		now := e.clock.now()
		for _, p := range pods {
			if started[p].IsZero() {
				started[p] = now // a fresh alert: the group waits for more
			}
			a := extAlert("HighLatency", model.LabelSet{"pod": model.LabelValue(p)}, now, "")
			a.StartsAt = started[p]
			src.alerts[primaryID] = append(src.alerts[primaryID], a)
		}
		e.s.flush(ctx, primaryID, st, groupID)
		return len(e.tg.messages())
	}
	if n := send("a"); n != 0 {
		t.Fatalf("before group_wait: %d messages", n)
	}
	e.clock.add(31 * time.Second)
	if n := send("a"); n != 1 {
		t.Fatalf("after group_wait: %d messages", n)
	}
	e.clock.add(time.Minute)
	if n := send("a", "b"); n != 1 {
		t.Fatalf("b joined within group_interval: %d messages", n)
	}
	e.clock.add(4*time.Minute + 30*time.Second)
	if n := send("a", "b"); n != 2 || !strings.Contains(e.tg.messages()[1].Text, "pod=b") {
		t.Fatalf("after group_interval: %+v", e.tg.messages())
	}
}

func TestStoredConfigRoutesToWebhookAndTemplate(t *testing.T) {
	var mu sync.Mutex
	var hooks []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var p map[string]any
		_ = json.Unmarshal(b, &p)
		mu.Lock()
		hooks = append(hooks, p)
		mu.Unlock()
	}))
	defer srv.Close()
	src := &fakeSource{}
	e := newEnv(t, func(o *Options) { o.External = src })
	e.linkGroup(t)
	ctx, st := t.Context(), DefaultSettings()
	yaml := `route:
  receiver: ops
  group_by: [alertname]
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 4h
  routes:
  - matchers: [team="db"]
    receiver: db
receivers:
- name: ops
  webhook_configs:
  - url: ` + srv.URL + `/hook
    send_resolved: true
- name: db
`
	b := am.Bindings{
		"ops": {Channels: []string{ChannelTelegram}, Template: &am.TemplateOverride{Title: "{{ .GroupLabels.alertname }} on {{ len .Alerts.Firing }} pods", Text: "{{ range .Alerts }}{{ .Annotations.description }}{{ end }}"}},
	}
	ch, err := e.s.PutAMConfig(ctx, primaryID, yaml, b, "alice", nil)
	if err != nil {
		t.Fatal(err)
	}
	if s := ch.Summary(); !strings.Contains(s, "receiver=ops webhooks=127.0.0.1") || !strings.Contains(s, "channels="+ChannelTelegram) {
		t.Fatalf("audit summary: %s", s)
	}
	v, err := e.s.AMConfig(ctx, primaryID)
	if err != nil || v.Source != ConfigStored || len(v.Locked) != 0 || v.UpdatedBy != "alice" {
		t.Fatalf("view: %+v, %v", v, err)
	}
	rt, err := e.s.TestRoute(ctx, primaryID, map[string]string{"alertname": "X", "team": "db"})
	if err != nil || len(rt.Routes) != 1 || rt.Routes[0].Receiver != "db" || rt.Routes[0].GroupWait != "30s" {
		t.Fatalf("route test: %+v, %v", rt, err)
	}

	now := e.clock.now()
	src.alerts = map[string][]*alert.Alert{primaryID: {extAlert("HighLatency", model.LabelSet{"pod": "a"}, now, "p99 is 2s")}}
	e.s.flush(ctx, primaryID, st, groupID)
	m := e.tg.messages()
	if len(m) != 1 || !strings.HasPrefix(m[0].Text, "<b>HighLatency on 1 pods</b>") || !strings.Contains(m[0].Text, "p99 is 2s") {
		t.Fatalf("custom message: %+v", m)
	}
	mu.Lock()
	// (Upstream's payload takes the status from the wall clock, far after
	// the test clock: it is not checked here.)
	if len(hooks) != 1 || hooks[0]["receiver"] != "ops" || len(hooks[0]["alerts"].([]any)) != 1 {
		t.Fatalf("webhook: %+v", hooks)
	}
	mu.Unlock()
	view, _ := e.s.View(ctx, primaryID)
	types := map[string]bool{}
	for _, d := range view.Deliveries {
		types[d.ChannelType] = true
	}
	if !types["webhook"] || !types["telegram"] {
		t.Fatalf("delivery log: %+v", view.Deliveries)
	}
	hist, _, err := e.s.History(ctx, primaryID, HistoryQuery{Limit: 50})
	if err != nil || len(hist) < 2 || hist[0].At.Before(hist[len(hist)-1].At) {
		t.Fatalf("history: %+v, %v", hist, err)
	}
	// Pages: the first record alone, then the ones before it.
	first, more, err := e.s.History(ctx, primaryID, HistoryQuery{Limit: 1})
	if err != nil || len(first) != 1 || !more {
		t.Fatalf("history page: %+v %v %v", first, more, err)
	}
	rest, _, _ := e.s.History(ctx, primaryID, HistoryQuery{Limit: 50, Before: first[0].At})
	for _, r := range rest {
		if !r.At.Before(first[0].At) {
			t.Fatalf("history before %s: %+v", first[0].At, r)
		}
	}
	events := map[string]bool{}
	for _, r := range hist {
		events[r.Event] = true
	}
	if !events[am.EventFired] || !events[am.EventSent] {
		t.Fatalf("history events: %v", events)
	}

	// A message the template makes too long for Telegram falls back to the
	// default message and records why.
	e.clock.add(5 * time.Minute)
	src.alerts[primaryID] = append(src.alerts[primaryID], extAlert("HighLatency", model.LabelSet{"pod": "b"}, e.clock.now(), strings.Repeat("slow ", 1000)))
	e.s.flush(ctx, primaryID, st, groupID)
	m = e.tg.messages()
	if len(m) != 2 || strings.HasPrefix(m[1].Text, "<b>HighLatency on") {
		t.Fatalf("fallback message: %+v", m)
	}
	rtm, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if !strings.Contains(rtm.Status.TemplateErrors["ops"], "longer than the channel allows") {
		t.Fatalf("template error: %+v", rtm.Status.TemplateErrors)
	}

	// Reset: the generated configuration applies again.
	if err := e.s.DeleteAMConfig(ctx, primaryID); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.s.AMConfig(ctx, primaryID); v.Source != ConfigDefault {
		t.Fatalf("after reset: %s", v.Source)
	}
}

func TestConfigRefusesBlockedWebhookAndUnknownChannel(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Net = &netguard.Policy{AllowFlag: netguard.NoOption} })
	ctx := t.Context()
	yaml := "route: {receiver: ops}\nreceivers:\n- name: ops\n  webhook_configs:\n  - url: http://127.0.0.1:9/hook\n"
	if _, err := e.s.PutAMConfig(ctx, primaryID, yaml, nil, "alice", nil); !errors.Is(err, am.ErrInvalid) || !strings.Contains(err.Error(), "webhook 1") {
		t.Fatalf("blocked webhook: %v", err)
	}
	ok := "route: {receiver: ops}\nreceivers:\n- name: ops\n"
	if _, err := e.s.PutAMConfig(ctx, primaryID, ok, am.Bindings{"ops": {Channels: []string{"mm-nope"}}}, "alice", nil); !errors.Is(err, am.ErrInvalid) || !strings.Contains(err.Error(), "unknown channel") {
		t.Fatalf("unknown channel: %v", err)
	}
}

func TestHelmConfigLocksTheYAML(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "alerts.json")
	helmYAML := "route: {receiver: ops}\nreceivers:\n- name: ops\n"
	writeAlertsConfigFile(t, cfgPath, map[string]any{"alertmanager": map[string]any{"clusters": map[string]any{primaryID: map[string]any{"config": helmYAML}}}})
	e := newEnv(t, func(o *Options) { o.ConfigFile = cfgPath })
	ctx := t.Context()
	v, err := e.s.AMConfig(ctx, primaryID)
	if err != nil || v.Source != ConfigHelm || !slices.Equal(v.Locked, []string{"route", "receivers"}) || !strings.Contains(v.YAML, "receiver: ops") {
		t.Fatalf("helm view: %+v, %v", v, err)
	}
	// The sections Helm does not set come from the generated configuration.
	if !strings.Contains(v.YAML, "inhibit_rules:") || v.Error != "" {
		t.Fatalf("helm view keeps the other sections: %+v", v)
	}
	if _, err := e.s.PutAMConfig(ctx, primaryID, "route: {receiver: other}\nreceivers:\n- name: other\n", nil, "alice", nil); !errors.Is(err, ErrConfigLocked) {
		t.Fatalf("changed YAML: %v", err)
	}
	// The same sections (a comment does not count), the other sections and
	// the bindings stay editable.
	own := helmYAML + "# same\ninhibit_rules: []\n"
	if _, err := e.s.PutAMConfig(ctx, primaryID, own, am.Bindings{"ops": {Channels: []string{ChannelTelegram}}}, "alice", nil); err != nil {
		t.Fatal(err)
	}
	v, _ = e.s.AMConfig(ctx, primaryID)
	if v.Source != ConfigHelm || len(v.Bindings["ops"].Channels) != 1 || !strings.Contains(v.YAML, "inhibit_rules: []") {
		t.Fatalf("bindings under Helm: %+v", v)
	}
	st, _ := e.s.Settings(ctx, primaryID)
	if conf := e.s.amConfigFor(ctx, primaryID, st); conf.source != ConfigHelm || !conf.stored() || len(conf.cfg.InhibitRules) != 0 {
		t.Fatalf("in force under Helm: %+v", conf)
	}
}

func TestHelmLocksBindings(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "alerts.json")
	writeAlertsConfigFile(t, cfgPath, map[string]any{"alertmanager": map[string]any{"clusters": map[string]any{primaryID: map[string]any{
		"bindings": map[string]any{"default": map[string]any{"channels": []string{ChannelTelegram}}},
	}}}})
	e := newEnv(t, func(o *Options) { o.ConfigFile = cfgPath })
	ctx := t.Context()
	v, err := e.s.AMConfig(ctx, primaryID)
	if err != nil || v.Source != ConfigHelm || !slices.Equal(v.Locked, []string{"bindings"}) || len(v.Bindings["default"].Channels) != 1 {
		t.Fatalf("helm bindings view: %+v, %v", v, err)
	}
	yaml := "route: {receiver: default}\nreceivers:\n- name: default\n"
	if _, err := e.s.PutAMConfig(ctx, primaryID, yaml, am.Bindings{"default": {Channels: []string{ChannelTelegram}}}, "alice", nil); err != nil {
		t.Fatalf("Helm's own bindings sent back: %v", err)
	}
	if _, err := e.s.PutAMConfig(ctx, primaryID, yaml, nil, "alice", nil); err != nil {
		t.Fatalf("no bindings keep Helm's: %v", err)
	}
	if _, err := e.s.PutAMConfig(ctx, primaryID, yaml, am.Bindings{"default": {Channels: []string{"other"}}}, "alice", nil); !errors.Is(err, ErrConfigLocked) {
		t.Fatalf("other bindings: %v", err)
	}
}

func TestWebhookOnlySecurityEvent(t *testing.T) {
	received := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ GroupLabels map[string]string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		select {
		case received <- body.GroupLabels["alertname"]:
		default:
			t.Error("unexpected repeated webhook")
		}
	}))
	defer srv.Close()
	e := webEnv(t, nil)
	ctx := t.Context()
	yaml := "route: {receiver: ops, group_by: [alertname], group_wait: 0s}\nreceivers:\n- name: ops\n  webhook_configs:\n  - url: " + srv.URL + "\n"
	if _, err := e.s.PutAMConfig(ctx, primaryID, yaml, nil, "alice", nil); err != nil {
		t.Fatal(err)
	}
	e.s.Start()
	defer e.s.Close()
	e.s.Notify(primaryID, Event{Name: "test"})
	select {
	case name := <-received:
		if name != "K9wSecurity" {
			t.Fatalf("unexpected webhook for %q", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no security webhook", e.logs.String())
	}
	waitFor(t, "security event retired", func() bool {
		rt, err := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
		return err == nil && len(rt.Open) == 0 && len(rt.Deliveries) == 1
	})
}

func TestWebhookBuiltinResolution(t *testing.T) {
	for _, tc := range []struct {
		name, resolved string
		chatAndRetry   bool
	}{
		{"webhook only", "true", false},
		{"no resolution requested", "false", false},
		{"webhook retry after chat succeeds", "true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var states []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Status string }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				mu.Lock()
				states = append(states, body.Status)
				if tc.chatAndRetry && len(states) == 2 {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
				mu.Unlock()
			}))
			defer srv.Close()
			e := newEnv(t, func(o *Options) { o.CheckEvery = 5 * time.Minute })
			// The upstream webhook template uses wall time to render status.
			e.clock.add(time.Since(e.clock.now()) - 10*time.Minute)
			ctx, st := t.Context(), DefaultSettings()
			yaml := "route: {receiver: ops, group_wait: 0s, group_interval: 1s}\nreceivers:\n- name: ops\n  webhook_configs:\n  - url: " + srv.URL + "\n    send_resolved: " + tc.resolved + "\n"
			var bindings am.Bindings
			if tc.chatAndRetry {
				e.linkGroup(t)
				bindings = am.Bindings{"ops": {Channels: []string{ChannelTelegram}}}
			}
			if _, err := e.s.PutAMConfig(ctx, primaryID, yaml, bindings, "alice", nil); err != nil {
				t.Fatal(err)
			}
			check := func(found ...Finding) {
				t.Helper()
				if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
					e.s.reconcile(rt, st, found, nil, nil)
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				e.s.flush(ctx, primaryID, st, 0)
			}
			finding := Finding{Kind: KindCrashLoop, Namespace: "ns", Name: "pod"}
			check(finding)
			e.clock.add(4 * time.Minute)
			check()
			if tc.chatAndRetry {
				e.clock.add(time.Second)
				check()
				if got := len(e.tg.messages()); got != 2 {
					t.Fatalf("chat should get only firing and resolved, got %d messages", got)
				}
			}
			rt, err := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
			if err != nil || len(rt.Open) != 0 {
				t.Fatalf("resolved alert still open: %+v, %v", rt.Open, err)
			}
			want := []string{"firing"}
			if tc.resolved == "true" {
				want = append(want, "resolved")
			}
			if tc.chatAndRetry {
				want = append(want, "resolved")
			}
			// A new firing can arrive before the next idle flush.
			e.clock.add(2 * time.Second)
			check(finding)
			want = append(want, "firing")
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(states, want) {
				t.Fatalf("webhook states %v, want %v", states, want)
			}
		})
	}
}
