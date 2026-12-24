package alerts

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

// stubMessenger answers Send with what send returns.
type stubMessenger struct {
	messenger
	kind string
	send func() (string, error)
}

func (m stubMessenger) Kind() string             { return m.kind }
func (m stubMessenger) FromHTML(s string) string { return s }
func (m stubMessenger) Send(context.Context, string, string, string, []button) (string, error) {
	return m.send()
}

// amHook is a webhook receiver that answers 200, or 500 while down.
type amHook struct {
	url   string
	down  atomic.Bool
	calls atomic.Int32
}

func newAMHook(t *testing.T) *amHook {
	t.Helper()
	h := &amHook{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		h.calls.Add(1)
		if h.down.Load() {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	h.url = srv.URL
	return h
}

func amPut(t *testing.T, e *env, yaml string) {
	t.Helper()
	if _, err := e.s.PutAMConfig(t.Context(), primaryID, yaml, nil, "root", func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

// amBind saves yaml with receiver bound to the Telegram channel.
func amBind(t *testing.T, e *env, receiver, yaml string) {
	t.Helper()
	b := am.Bindings{receiver: {Channels: []string{ChannelTelegram}}}
	if _, err := e.s.PutAMConfig(t.Context(), primaryID, yaml, b, "root", func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func amRuntime(t *testing.T, e *env) runtime {
	t.Helper()
	rt, err := read[runtime](t.Context(), e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

func amOpenState(t *testing.T, e *env, targets []deliveryTarget) *flushState {
	t.Helper()
	snap, err := e.s.loadSnap(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fs, err := e.s.openState(t.Context(), primaryID, DefaultSettings(), snap.Data, targets)
	if err != nil {
		t.Fatal(err)
	}
	fs.alerts = map[string]planned{}
	return fs
}

func amHistory(t *testing.T, e *env) []HistoryEntry {
	t.Helper()
	got, _, err := e.s.History(t.Context(), primaryID, HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

type amFailingSource struct{ fakeSource }

func (*amFailingSource) Snapshot(context.Context, string) ([]*alert.Alert, error) {
	return nil, errors.New("source down")
}

func TestUnreadableExternalSourceLeavesOwnAlerts(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.External = &amFailingSource{} })
	setOpen(t, e, map[string]*Open{"a": crashOpen(e, "a")}, nil)
	e.s.flush(t.Context(), primaryID, DefaultSettings(), groupID)
	if len(e.tg.messages()) != 1 || !strings.Contains(e.logs.String(), "cannot read the external alerts") {
		t.Fatalf("messages %d, log %s", len(e.tg.messages()), e.logs.String())
	}
}

func TestExternalCopyOfABuiltinAlertIsToldOnce(t *testing.T) {
	src := &fakeSource{alerts: map[string][]*alert.Alert{}}
	e := newEnv(t, func(o *Options) { o.External = src })
	o := crashOpen(e, "a")
	now := e.clock.now()
	src.alerts[primaryID] = []*alert.Alert{alert.New(model.Alert{Labels: labelsOfOpen(o, DefaultSettings()), StartsAt: o.FirstSeen, EndsAt: now.Add(time.Hour)}, now, false)}
	setOpen(t, e, map[string]*Open{"a": o}, nil)
	e.s.flush(t.Context(), primaryID, DefaultSettings(), groupID)
	sent := e.tg.messages()
	if len(sent) != 1 || strings.Count(sent[0].Text, "web/a") != 1 {
		t.Fatalf("messages: %+v", sent)
	}
}

func TestDueIsEmptyWithoutAStore(t *testing.T) {
	fs := &faultStore{}
	e := newEnv(t, func(o *Options) { o.Backend = fs })
	rt := &runtime{Open: map[string]*Open{"a": crashOpen(e, "a")}}
	for n := 1; n <= 3; n++ {
		fs.reset(nil)
		fs.failLoad = n
		if got := e.s.due(primaryID, rt, DefaultSettings()); n != 2 && got != nil {
			t.Fatalf("due without a store: %v", got)
		}
	}
}

func TestMessagesAreOrderedByRuleThenGroup(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	amBind(t, e, "hook", "route: {receiver: hook}\nreceivers:\n- name: hook\n")
	st := DefaultSettings()
	now := e.clock.now()
	open := map[string]*Open{}
	// One group for everything: its place is that of its first rule in Kinds.
	for _, k := range []string{KindCrashLoop, KindOOM, KindPodFailed, KindImagePull, KindPodPending, KindNodeNotReady} {
		open[k] = &Open{Kind: k, Namespace: "web", Name: "x", FirstSeen: now.Add(-time.Hour), LastSeen: now}
	}
	rt := &runtime{Open: open}
	got := e.s.due(primaryID, rt, st)
	if len(got) != 1 || len(got[0].keys) != len(open) {
		t.Fatalf("due: %+v", got)
	}
	amBind(t, e, "hook", "route: {receiver: hook, group_by: ['...']}\nreceivers:\n- name: hook\n")
	got = e.s.due(primaryID, &runtime{Open: map[string]*Open{"a": crashOpen(e, "a"), "b": crashOpen(e, "b")}}, st)
	if len(got) != 2 || got[0].group >= got[1].group {
		t.Fatalf("two groups of one rule: %+v", got)
	}
}

func TestMuteTimeIntervalHoldsAGroup(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	amBind(t, e, "hook", `route:
  receiver: hook
  routes:
  - receiver: hook
    mute_time_intervals: [always]
receivers:
- name: hook
time_intervals:
- name: always
  time_intervals:
  - times: [{start_time: '00:00', end_time: '24:00'}]
`)
	if got := e.s.due(primaryID, &runtime{Open: map[string]*Open{"a": crashOpen(e, "a")}}, DefaultSettings()); len(got) != 0 {
		t.Fatalf("muted group is due: %+v", got)
	}
	amBind(t, e, "hook", "route: {receiver: hook}\nreceivers:\n- name: hook\n")
	if got := e.s.due(primaryID, &runtime{Open: map[string]*Open{"a": crashOpen(e, "a")}}, DefaultSettings()); len(got) != 1 {
		t.Fatalf("without the mute interval: %+v", got)
	}
}

func TestInhibitedAlertIsRecordedInTheHistory(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	mk := func(sev, name string) *alert.Alert {
		return amExternalAlert(now, now.Add(24*time.Hour), model.LabelSet{"alertname": model.LabelValue(name), "severity": model.LabelValue(sev), "namespace": "web"})
	}
	src := &fakeSource{alerts: map[string][]*alert.Alert{primaryID: {mk("critical", "high"), mk("warning", "low")}}}
	e := newEnv(t, func(o *Options) { o.External = src })
	amPut(t, e, amHookConfig)
	e.s.flush(t.Context(), primaryID, DefaultSettings(), groupID)
	for _, h := range amHistory(t, e) {
		if h.Alertname == "low" && h.Event == am.EventInhibited && strings.HasPrefix(h.Detail, "inhibited by ") {
			return
		}
	}
	t.Fatalf("history: %+v", amHistory(t, e))
}

func TestWebhookGivesUpRepeatsAndIsLoggedOnce(t *testing.T) {
	hook := newAMHook(t)
	e := newEnv(t, nil)
	ctx, st := t.Context(), DefaultSettings()
	amPut(t, e, "route: {receiver: hook, repeat_interval: 1h}\nreceivers:\n- name: hook\n  webhook_configs:\n  - url: "+hook.url+"\n")
	setOpen(t, e, map[string]*Open{"a": crashOpen(e, "a")}, nil)
	step := func() {
		e.s.flush(ctx, primaryID, st, 0)
		e.clock.add(5 * time.Minute)
	}
	// Delivered, then told again once the repeat interval has passed.
	for range 14 {
		step()
	}
	if n := hook.calls.Load(); n != 2 {
		t.Fatalf("calls with a working webhook: %d", n)
	}
	// A new alert while the webhook is down: retried, then given up.
	hook.down.Store(true)
	setOpen(t, e, map[string]*Open{"b": crashOpen(e, "b")}, func(rt *runtime) { rt.Deliveries = nil })
	before := hook.calls.Load()
	for range maxDeliveryRetries + 4 {
		step()
	}
	if n := hook.calls.Load() - before; n != maxDeliveryRetries {
		t.Fatalf("calls to a dead webhook: %d", n)
	}
	failed := 0
	for _, d := range amRuntime(t, e).Deliveries {
		if d.Result == "failed" {
			failed++
		}
	}
	if failed != 1 {
		t.Fatalf("the same failure was logged %d times", failed)
	}
}

func TestWebhookJobsThatNoLongerApply(t *testing.T) {
	hook := newAMHook(t)
	e := newEnv(t, nil)
	ctx := t.Context()
	amPut(t, e, "route: {receiver: hook}\nreceivers:\n- name: hook\n  webhook_configs:\n  - url: "+hook.url+"\n")
	setOpen(t, e, map[string]*Open{"gone": crashOpen(e, "gone"), "ext": crashOpen(e, "ext"), "untried": crashOpen(e, "untried")}, nil)
	fs := amOpenState(t, e, nil)
	// A group of a receiver that is not configured plans nothing.
	group := am.Group{Key: "k"}
	group.Opts.Receiver = "nobody"
	fs.planHooks(group, nil, nil, nil, e.clock.now())
	if len(fs.hooks) != 0 || receiverConfig(fs.conf.cfg, "nobody") != nil {
		t.Fatalf("jobs: %+v", fs.hooks)
	}
	a := alertOf(crashOpen(e, "told"), DefaultSettings(), e.clock.now(), time.Hour)
	fs.alerts["ext"] = planned{a: a}
	fs.alerts["untried"] = planned{o: crashOpen(e, "untried"), a: alertOf(crashOpen(e, "untried"), DefaultSettings(), e.clock.now(), time.Hour)}
	fs.hooks = []hookJob{
		{receiver: "nobody", id: "x"},
		{receiver: "hook", idx: 7, id: "y"},
		{receiver: "hook", idx: 0, id: webhookTargetID("hook", 0), group: "g", alerts: []*alert.Alert{a}},
	}
	e.s.sendHooks(ctx, primaryID, fs)
	rt := amRuntime(t, e)
	if hook.calls.Load() != 1 || len(rt.Open) != 3 || len(rt.Deliveries) != 1 || rt.Deliveries[0].Result != "sent" {
		t.Fatalf("calls %d, runtime %+v", hook.calls.Load(), rt)
	}
}

func TestDeliveryStateHelpers(t *testing.T) {
	hook := newAMHook(t)
	e := newEnv(t, nil)
	ctx, st := t.Context(), DefaultSettings()
	amPut(t, e, "route: {receiver: hook}\nreceivers:\n- name: hook\n  webhook_configs:\n  - url: "+hook.url+"\n")
	fs := amOpenState(t, e, []deliveryTarget{{id: "tg"}})
	fs.conf.bindings = am.Bindings{"hook": {Channels: []string{"tg"}}}
	o := crashOpen(e, "a")
	a := alertOf(o, st, e.clock.now(), time.Hour)
	p := planned{o: o, a: a}
	r := fs.eng.Routes(a.Labels)[0]
	now := e.clock.now()
	set := func(id string, told am.Told) {
		if err := fs.log.Set(r.GroupKey, am.Receiver("hook", id), a.Fingerprint(), told, now); err != nil {
			t.Fatal(err)
		}
	}
	hookID := webhookTargetID("hook", 0)
	// The channel has the resolution; the webhook failed too often to get it.
	set("tg", am.Told{Sent: now, Resolved: true})
	set(hookID, am.Told{Sent: now, Fails: maxDeliveryRetries})
	if !fs.doneEverywhere(p, true) {
		t.Fatal("a destination that gave up still counts")
	}
	set(hookID, am.Told{Sent: now})
	if fs.doneEverywhere(p, true) {
		t.Fatal("the webhook still waits for the resolution")
	}
	// Firing again: resolutions and failures are forgotten.
	set(hookID, am.Told{Sent: now, Resolved: true, Fails: 2})
	e.s.resetTold(fs, o, st, now)
	for _, id := range []string{"tg", hookID} {
		told, ok := fs.log.Get(r.GroupKey, am.Receiver("hook", id), a.Fingerprint())
		if !ok || told.Resolved || told.Fails != 0 || told.Sent.IsZero() {
			t.Fatalf("%s: %+v %v", id, told, ok)
		}
	}
	// The schema 3 state of a channel without a record is skipped.
	o.Channels = map[string]*openChannel{"old": nil}
	setOpen(t, e, map[string]*Open{"a": o}, nil)
	e.s.migrateDeliveryState(ctx, primaryID, st, fs)
	if rt := amRuntime(t, e); rt.AM != 1 || rt.Open["a"].Channels != nil {
		t.Fatalf("runtime %+v", rt)
	}
	if _, ok := fs.log.Get(r.GroupKey, am.Receiver("hook", "old"), a.Fingerprint()); ok {
		t.Fatal("an empty record was moved")
	}
}

func TestHistoryStateIsReadAgainAfterAFailure(t *testing.T) {
	fs := &faultStore{}
	e := newEnv(t, func(o *Options) { o.Backend = fs })
	c := e.s.amFor(primaryID)
	fs.failLoad = 1
	e.s.loadHistoryState(t.Context(), primaryID, c)
	if c.histLoaded {
		t.Fatal("a failed read counts as read")
	}
}

func TestEventsWithoutAnyTargetStayOpen(t *testing.T) {
	e := newEnv(t, nil)
	st := DefaultSettings()
	r := st.Rules[KindSecurity]
	r.Enabled = true
	st.Rules[KindSecurity] = r
	setOpen(t, e, nil, func(rt *runtime) { rt.Inbox = []Event{{Kind: KindSecurity, Name: "x", At: e.clock.now()}} })
	e.s.flush(t.Context(), primaryID, st, 0)
	if rt := amRuntime(t, e); len(rt.Open) != 1 || len(rt.Inbox) != 0 || len(e.tg.messages()) != 0 {
		t.Fatalf("runtime %+v", rt)
	}
}

// Whatever single read or write fails during a flush, the alert is delivered
// by that flush or by a later one.
func TestFlushSurvivesEveryStoreFailure(t *testing.T) {
	hook := newAMHook(t)
	fs := &faultStore{}
	e := newEnv(t, func(o *Options) { o.Backend = fs })
	ctx, st := t.Context(), DefaultSettings()
	e.linkGroup(t)
	amBind(t, e, "default", "route: {receiver: default}\nreceivers:\n- name: default\n  webhook_configs:\n  - url: "+hook.url+"\n")
	o := crashOpen(e, "a")
	o.Channels = map[string]*openChannel{}
	setOpen(t, e, map[string]*Open{"a": o}, nil)
	seed := fs.data
	start := e.clock.now()
	fs.reset(seed)
	e.s.flush(ctx, primaryID, st, groupID)
	loads, saves := fs.counts()
	run := func(what string, k int, arm func()) {
		fs.reset(seed)
		e.s.dropAM(primaryID)
		e.clock.t = start
		before := hook.calls.Load()
		arm()
		e.s.flush(ctx, primaryID, st, groupID)
		fs.mu.Lock()
		fs.failLoad, fs.failSave = 0, 0
		fs.mu.Unlock()
		for range 3 {
			e.clock.add(10 * time.Minute)
			e.s.flush(ctx, primaryID, st, groupID)
		}
		if hook.calls.Load() == before {
			t.Errorf("%s %d: the alert was never delivered", what, k)
		}
	}
	for k := 1; k <= loads; k++ {
		run("load", k, func() { fs.failLoad = k })
	}
	for k := 1; k <= saves; k++ {
		run("save", k, func() { fs.failSave = k })
	}
	for _, msg := range []string{"cannot recheck pending delivery", "cannot store the notification log", "cannot record a webhook delivery"} {
		if !strings.Contains(e.logs.String(), msg) {
			t.Errorf("no log line %q", msg)
		}
	}
}

func amDue(e *env, keys []string, byTarget map[string][]string) message {
	return message{id: "m1", cluster: primaryID, kind: KindCrashLoop, state: "firing", keys: keys, byTarget: byTarget, group: "g", receiver: "default"}
}

func TestDeliverSkipsDeadTargetsAndVanishedAlerts(t *testing.T) {
	e := newEnv(t, nil)
	ctx, st := t.Context(), DefaultSettings()
	open := map[string]*Open{"a": crashOpen(e, "a"), "b": crashOpen(e, "b")}
	setOpen(t, e, open, nil)
	var bad, good int
	targets := []deliveryTarget{
		{id: "bad", m: stubMessenger{kind: ChannelTelegram, send: func() (string, error) { bad++; return "", errors.New("down") }}},
		{id: "good", m: stubMessenger{kind: ChannelTelegram, send: func() (string, error) { good++; return "1", nil }}},
	}
	fs := amOpenState(t, e, targets)
	for k, o := range open {
		fs.alerts[k] = planned{o: o, a: alertOf(o, st, e.clock.now(), time.Hour)}
	}
	first := amDue(e, []string{"a", "gone"}, map[string][]string{"bad": {"a"}, "good": {"a", "gone"}})
	second := amDue(e, []string{"b"}, map[string][]string{"bad": {"b", "gone"}, "good": {"b"}})
	nothing := amDue(e, []string{"gone"}, map[string][]string{"bad": {"gone"}, "good": {"gone"}})
	e.s.deliver(ctx, primaryID, st, fs, []message{first, nothing, second})
	if bad != 1 || good != 2 {
		t.Fatalf("bad %d, good %d", bad, good)
	}
	// The skipped target has a record of its own: it is not taken to know b.
	told, ok := fs.log.Get("g", am.Receiver("default", "bad"), fs.alerts["b"].a.Fingerprint())
	if !ok || !told.Sent.IsZero() {
		t.Fatalf("record of the skipped target: %+v %v", told, ok)
	}

	// A failure that is already at the limit is not counted further.
	a := fs.alerts["a"].a
	r := am.Receiver("default", "bad")
	if err := fs.log.Set("g", r, a.Fingerprint(), am.Told{Fails: maxDeliveryRetries}, e.clock.now()); err != nil {
		t.Fatal(err)
	}
	e.s.deliver(ctx, primaryID, st, fs, []message{amDue(e, []string{"a"}, map[string][]string{"bad": {"a"}})})
	if told, _ := fs.log.Get("g", r, a.Fingerprint()); told.Fails != maxDeliveryRetries {
		t.Fatalf("fails: %d", told.Fails)
	}
}

func TestDeliverAfterTheAlertWasClosedDuringTheSend(t *testing.T) {
	e := newEnv(t, nil)
	ctx, st := t.Context(), DefaultSettings()
	o := crashOpen(e, "a")
	setOpen(t, e, map[string]*Open{"a": o}, nil)
	m := stubMessenger{kind: ChannelTelegram, send: func() (string, error) {
		setOpen(t, e, map[string]*Open{}, nil)
		return "1", nil
	}}
	fs := amOpenState(t, e, []deliveryTarget{{id: "tg", m: m}})
	fs.alerts["a"] = planned{o: o, a: alertOf(o, st, e.clock.now(), time.Hour)}
	e.s.deliver(ctx, primaryID, st, fs, []message{amDue(e, []string{"a"}, map[string][]string{"tg": {"a"}})})
	rt := amRuntime(t, e)
	if len(rt.Open) != 0 || len(rt.Deliveries) != 1 {
		t.Fatalf("runtime %+v", rt)
	}
}

func TestDeliverKeepsABoundedListOfMattermostPosts(t *testing.T) {
	e := newEnv(t, nil)
	ctx, st := t.Context(), DefaultSettings()
	o := crashOpen(e, "a")
	setOpen(t, e, map[string]*Open{"a": o}, func(rt *runtime) {
		for i := range maxDeliveries {
			rt.MMAlerts = append(rt.MMAlerts, mmAlertPost{PostID: "old" + strconv.Itoa(i)})
		}
	})
	m := stubMessenger{kind: ChannelMattermost, send: func() (string, error) { return "new", nil }}
	fs := amOpenState(t, e, []deliveryTarget{{id: "mm", m: m}})
	fs.alerts["a"] = planned{o: o, a: alertOf(o, st, e.clock.now(), time.Hour)}
	msg := amDue(e, []string{"a"}, map[string][]string{"mm": {"a"}})
	for i := range 12 {
		msg.lines = append(msg.lines, "line "+strconv.Itoa(i))
	}
	e.s.deliver(ctx, primaryID, st, fs, []message{msg})
	posts := amRuntime(t, e).MMAlerts
	if len(posts) != maxDeliveries || posts[0].PostID != "old1" {
		t.Fatalf("posts: %d, first %q", len(posts), posts[0].PostID)
	}
	if last := posts[len(posts)-1]; last.PostID != "new" || len(last.Items) != 10 {
		t.Fatalf("last post %+v", last)
	}
}

func TestSecondaryClusterDeliveriesAreLoggedOnceThere(t *testing.T) {
	e := newEnv(t, nil)
	ctx, st := t.Context(), DefaultSettings()
	o := &Open{Kind: KindClusterUnreachable, Name: "prod", FirstSeen: e.clock.now()}
	setOpen(t, e, map[string]*Open{"a": o}, nil)
	m := stubMessenger{kind: ChannelTelegram, send: func() (string, error) { return "", errors.New("down") }}
	fs := amOpenState(t, e, []deliveryTarget{{id: "cluster:prod:tg", origID: "tg", forCluster: "prod", m: m}})
	fs.alerts["a"] = planned{o: o, a: alertOf(o, st, e.clock.now(), time.Hour)}
	for range 2 {
		e.s.deliver(ctx, primaryID, st, fs, []message{amDue(e, []string{"a"}, map[string][]string{"cluster:prod:tg": {"a"}})})
	}
	rt, err := read[runtime](ctx, e.s.o.Backend, clusterKey("prod", keyRuntime))
	if err != nil || len(rt.Deliveries) != 1 || rt.Deliveries[0].Result != "failed" || rt.Deliveries[0].ChannelID != "tg" {
		t.Fatalf("secondary log %+v %v", rt.Deliveries, err)
	}
}

func TestTemplateErrorIsRecordedAndCleared(t *testing.T) {
	rt := &runtime{}
	if setTemplateError(rt, "r", nil) {
		t.Fatal("nothing to clear")
	}
	boom := errors.New("boom")
	if !setTemplateError(rt, "r", boom) || setTemplateError(rt, "r", boom) || rt.Status.TemplateErrors["r"] != "boom" {
		t.Fatalf("errors %v", rt.Status.TemplateErrors)
	}
	if !setTemplateError(rt, "r", nil) || len(rt.Status.TemplateErrors) != 0 {
		t.Fatalf("errors %v", rt.Status.TemplateErrors)
	}
}

func TestCustomTemplates(t *testing.T) {
	e := newEnv(t, nil)
	render := func(tmpl am.TemplateOverride, kind, channel string) (string, error) {
		return e.s.renderCustom(message{kind: kind, alertname: "HighLatency", tmpl: &tmpl}, channel)
	}
	for _, tc := range []struct {
		name, kind, want string
		tmpl             am.TemplateOverride
	}{
		{"rule title by default", KindCrashLoop, "<b>" + escape(kindTitles[KindCrashLoop]) + "</b>", am.TemplateOverride{}},
		{"alertname for external alerts", kindExternal, "<b>HighLatency</b>", am.TemplateOverride{}},
		{"own title and text", KindCrashLoop, "<b>T</b>\n\nbody &lt;x&gt;", am.TemplateOverride{Title: " T ", Text: "body <x>"}},
	} {
		if got, err := render(tc.tmpl, tc.kind, ChannelTelegram); err != nil || got != tc.want {
			t.Errorf("%s: %q %v", tc.name, got, err)
		}
	}
	for part, tmpl := range map[string]am.TemplateOverride{"title: ": {Title: "{{ .Nope"}, "text: ": {Text: "{{ .Nope"}} {
		if _, err := render(tmpl, KindCrashLoop, ChannelTelegram); err == nil || !strings.HasPrefix(err.Error(), part) {
			t.Errorf("%s%v", part, err)
		}
	}
	// Text that grows when escaped is cut to the channel's limit.
	long := am.TemplateOverride{Text: strings.Repeat("&", 3000)}
	tg, err := render(long, KindCrashLoop, ChannelTelegram)
	if err != nil || units(tg) > maxTemplateTelegram || !strings.HasSuffix(tg, "…") {
		t.Fatalf("telegram: %d units, %v", units(tg), err)
	}
	mm, err := render(long, KindCrashLoop, ChannelMattermost)
	if err != nil || units(mm) <= maxTemplateTelegram || units(mm) > maxTemplateMattermost {
		t.Fatalf("mattermost: %d units, %v", units(mm), err)
	}
}

func TestPartOfAMessageKeepsItsLines(t *testing.T) {
	m := message{id: "1", keys: []string{"a", "b"}, items: []alertItem{{name: "a"}, {name: "b"}}, lines: []string{"la", "lb"}, alerts: []*alert.Alert{{}, {}}}
	got := m.subset("2", []string{"b"})
	if got.id != "2" || len(got.items) != 1 || got.items[0].name != "b" || got.lines[0] != "lb" || got.alerts[0] != m.alerts[1] {
		t.Fatalf("subset %+v", got)
	}
}

func TestFailingToStoreTheMovedDeliveryStateKeepsIt(t *testing.T) {
	fs := &faultStore{}
	e := newEnv(t, func(o *Options) { o.Backend = fs })
	o := crashOpen(e, "a")
	o.Channels = map[string]*openChannel{"tg": {Sent: e.clock.now()}}
	setOpen(t, e, map[string]*Open{"a": o}, nil)
	flush := amOpenState(t, e, []deliveryTarget{{id: "tg"}})
	fs.mu.Lock()
	fs.failSave = fs.saves + 1
	fs.mu.Unlock()
	e.s.migrateDeliveryState(t.Context(), primaryID, DefaultSettings(), flush)
	if !strings.Contains(e.logs.String(), "cannot store the notification log") {
		t.Fatalf("log: %s", e.logs.String())
	}
	if rt := amRuntime(t, e); rt.AM != 0 || rt.Open["a"].Channels == nil {
		t.Fatalf("the old state was dropped: %+v", rt)
	}
}
