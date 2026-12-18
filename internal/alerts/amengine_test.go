package alerts

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

func TestBuiltinAlertLabels(t *testing.T) {
	st := DefaultSettings()
	ls := labelsOf(KindCrashLoop, "web", "api-1", "", st)
	want := model.LabelSet{
		"alertname": "K9wCrashLoop", "k9w_kind": "crashloop", "k9w_source": "builtin", "severity": "warning",
		"namespace": "web", "pod": "api-1", "k9w_name": "api-1",
	}
	if !ls.Equal(want) {
		t.Fatalf("crash loop labels:\ngot  %v\nwant %v", ls, want)
	}
	if ls := labelsOf(KindNodeNotReady, "", "node-1", "", st); ls["severity"] != "critical" || ls["node"] != "node-1" || ls["namespace"] != "" {
		t.Fatalf("node labels: %v", ls)
	}
	if ls := labelsOf(KindClusterUnreachable, "", "prod", "", st); ls["k9w_cluster"] != "prod" {
		t.Fatalf("cluster labels: %v", ls)
	}
	for _, k := range Kinds {
		if n := alertNames[k]; !strings.HasPrefix(n, "K9w") || !model.LabelValue(n).IsValid() {
			t.Fatalf("alertname of %s: %q", k, n)
		}
	}

	r := st.Rules[KindCrashLoop]
	r.Severity = SeverityInfo
	st.Rules[KindCrashLoop] = r
	if ls := labelsOf(KindCrashLoop, "web", "api-1", "", st); ls["severity"] != "info" {
		t.Fatalf("severity of the rule: %v", ls)
	}
	if _, err := st.Validate(); err != nil {
		t.Fatalf("valid severity: %v", err)
	}
	r.Severity = "page"
	st.Rules[KindCrashLoop] = r
	if _, err := st.Validate(); err == nil {
		t.Fatal("unknown severity accepted")
	}
}

func TestAlertEndsAt(t *testing.T) {
	st := DefaultSettings()
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	o := &Open{Kind: KindCrashLoop, Namespace: "web", Name: "a", FirstSeen: now.Add(-time.Hour)}
	if a := alertOf(o, st, now, 3*time.Minute); !a.StartsAt.Equal(o.FirstSeen) || !a.EndsAt.Equal(now.Add(3*time.Minute)) || a.ResolvedAt(now) {
		t.Fatalf("firing: %v..%v", a.StartsAt, a.EndsAt)
	}
	o.Resolved, o.ResolvedAt = true, now.Add(-time.Minute)
	if a := alertOf(o, st, now, 3*time.Minute); !a.EndsAt.Equal(o.ResolvedAt) || !a.ResolvedAt(now) {
		t.Fatalf("resolved: %v", a.EndsAt)
	}
	sec := &Open{Kind: KindSecurity, Name: "x", FirstSeen: now}
	if a := alertOf(sec, st, now, 3*time.Minute); !a.EndsAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("security: %v", a.EndsAt)
	}
}

func TestLegacyMutesMoveToSilencesOnce(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	now := e.clock.now()
	one := AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "one"}
	two := AlertObject{Kind: KindNodeNotReady, Name: "node-1"}
	if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Mutes = map[string]Mute{
			one.key(): {AlertObject: one, By: "alice", At: now.Add(-time.Minute), Until: now.Add(time.Hour)},
			two.key(): {AlertObject: two, By: "bob", At: now.Add(-2 * time.Minute)},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, err := e.s.Mutes(ctx, primaryID)
	if err != nil || len(before) != 2 {
		t.Fatalf("legacy mutes before the move: %+v, %v", before, err)
	}
	for range 2 {
		if err := e.s.migrateMutes(ctx, primaryID); err != nil {
			t.Fatal(err)
		}
	}
	rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if len(rt.Mutes) != 0 {
		t.Fatalf("legacy mutes left: %+v", rt.Mutes)
	}
	raw, _ := readRaw(ctx, e.s.o.Backend, clusterKey(primaryID, keySilences))
	x, err := am.LoadSilences(raw)
	if err != nil {
		t.Fatal(err)
	}
	if all, _ := x.Active(now); len(all) != 2 {
		t.Fatalf("silences after moving twice: %d", len(all))
	}
	after, _ := e.s.Mutes(ctx, primaryID)
	if len(after) != 2 || after[0].By != before[0].By || !after[0].Until.Equal(before[0].Until) || !after[0].At.Equal(before[0].At) ||
		after[1].By != before[1].By || !after[1].Until.IsZero() {
		t.Fatalf("mutes changed by the move:\nbefore %+v\nafter  %+v", before, after)
	}
	// The silence mutes the alert of its object, and only that one.
	m := e.s.mutesAt(ctx, primaryID, DefaultSettings())
	if muted, _ := m.of(&Open{Kind: one.Kind, Namespace: one.Namespace, Name: one.Name}); !muted {
		t.Fatal("moved mute does not mute its object")
	}
	if muted, untilResolved := m.of(&Open{Kind: two.Kind, Name: two.Name}); !muted || !untilResolved {
		t.Fatal("moved mute until resolved lost its kind")
	}
	if muted, _ := m.of(&Open{Kind: one.Kind, Namespace: one.Namespace, Name: "other"}); muted {
		t.Fatal("moved mute covers another object")
	}
}

// crashOpen is an open crash loop told nothing yet, seen long enough to fire.
func crashOpen(e *env, name string) *Open {
	now := e.clock.now()
	return &Open{Kind: KindCrashLoop, Namespace: "web", Name: name, FirstSeen: now.Add(-time.Hour), LastSeen: now}
}

func setOpen(t *testing.T, e *env, open map[string]*Open, change func(rt *runtime)) {
	t.Helper()
	if err := mutate(t.Context(), e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Open = open
		if change != nil {
			change(rt)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeDoesNotResendWhatWasTold(t *testing.T) {
	for _, legacy := range []string{"sent", "channels"} {
		t.Run(legacy, func(t *testing.T) {
			e := newEnv(t, nil)
			ctx, st := t.Context(), DefaultSettings()
			now := e.clock.now()
			o := crashOpen(e, "api")
			told := now.Add(-30 * time.Minute)
			o.Sent = told
			if legacy == "channels" {
				// The schema-3 record of the fallback channel, as flush left it.
				o.Channels = map[string]*openChannel{ChannelTelegram: {Sent: told}}
			}
			setOpen(t, e, map[string]*Open{(Finding{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name}).key(): o}, nil)

			e.s.flush(ctx, primaryID, st, groupID)
			if n := len(e.tg.messages()); n != 0 {
				t.Fatalf("upgrade re-sent %d message(s)", n)
			}
			rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
			if rt.AM != 1 {
				t.Fatalf("upgrade not marked: %d", rt.AM)
			}
			// The reminder still comes when the repeat interval has passed.
			e.clock.add(time.Duration(st.RepeatHours) * time.Hour)
			e.s.flush(ctx, primaryID, st, groupID)
			if sent := e.tg.messages(); len(sent) != 1 || !strings.Contains(sent[0].Text, "Still open") {
				t.Fatalf("reminder after upgrade: %+v", sent)
			}
		})
	}
}

func TestHourlyLimitHoldsOnce(t *testing.T) {
	e := newEnv(t, nil)
	ctx, st := t.Context(), DefaultSettings()
	st.MaxPerHour = 1
	now := e.clock.now()
	oom := &Open{Kind: KindOOM, Namespace: "web", Name: "b", FirstSeen: now.Add(-time.Hour), LastSeen: now}
	setOpen(t, e, map[string]*Open{"a": crashOpen(e, "a"), "b": oom}, nil)
	held := func() int {
		rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
		n := 0
		for _, d := range rt.Deliveries {
			if d.Result == "held" {
				n++
			}
		}
		return n
	}
	for range 5 {
		e.s.flush(ctx, primaryID, st, groupID)
	}
	// Held is said once before the send and once after it, as before the engine.
	if n := len(e.tg.messages()); n != 1 || held() != 2 {
		t.Fatalf("over the limit: %d message(s), %d held entries", n, held())
	}
	e.clock.add(time.Hour)
	e.s.flush(ctx, primaryID, st, groupID)
	if n := len(e.tg.messages()); n != 2 {
		t.Fatalf("after an hour: %d message(s)", n)
	}
}

func TestHandOverDoesNotResend(t *testing.T) {
	e := newEnv(t, nil)
	ctx, st := t.Context(), DefaultSettings()
	a := crashOpen(e, "a")
	setOpen(t, e, map[string]*Open{(Finding{Kind: a.Kind, Namespace: a.Namespace, Name: a.Name}).key(): a}, nil)
	e.s.flush(ctx, primaryID, st, groupID)
	if n := len(e.tg.messages()); n != 1 {
		t.Fatalf("first leader: %d message(s)", n)
	}
	if err := e.s.MuteOpen(ctx, primaryID, AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "a"}, "1h", "alice"); err != nil {
		t.Fatal(err)
	}
	// The first leader stops; the next one starts from the stored state.
	e.s.Close()
	next, err := New(e.s.o)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	for range 2 {
		next.flush(ctx, primaryID, st, groupID)
		e.clock.add(time.Minute)
	}
	if n := len(e.tg.messages()); n != 1 {
		t.Fatalf("hand-over re-sent: %d message(s)", n)
	}
	if list, err := next.Mutes(ctx, primaryID); err != nil || len(list) != 1 || list[0].By != "alice" {
		t.Fatalf("mutes after hand-over: %+v, %v", list, err)
	}
	// Unmuted after the repeat interval, the next leader reminds once.
	if err := next.Unmute(ctx, primaryID, AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "a"}); err != nil {
		t.Fatal(err)
	}
	e.clock.add(time.Duration(st.RepeatHours) * time.Hour)
	next.flush(ctx, primaryID, st, groupID)
	next.flush(ctx, primaryID, st, groupID)
	if sent := e.tg.messages(); len(sent) != 2 || !strings.Contains(sent[1].Text, "Still open") {
		t.Fatalf("reminder after hand-over: %+v", sent)
	}
}

type fakeSource struct {
	alerts map[string][]*alert.Alert
}

func (f *fakeSource) Snapshot(_ context.Context, cluster string) ([]*alert.Alert, error) {
	return f.alerts[cluster], nil
}

func (f *fakeSource) Changed() <-chan string { return nil }

func TestExternalSourceAlertsAreDeliveredEscaped(t *testing.T) {
	src := &fakeSource{}
	e := newEnv(t, func(o *Options) { o.External = src })
	ctx, st := t.Context(), DefaultSettings()
	now := e.clock.now()
	src.alerts = map[string][]*alert.Alert{primaryID: {alert.New(model.Alert{
		Labels: model.LabelSet{"alertname": "HighLatency", "severity": "critical", "namespace": "<b>web</b>", "pod": "api-1"},
		Annotations: model.LabelSet{
			"summary":     "p99 <script>alert(1)</script>",
			"description": "Latency is high",
			"runbook_url": "javascript:alert(1)",
		},
		GeneratorURL: "https://prometheus.example.com/graph?g0.expr=up",
		StartsAt:     now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
	}, now, false)}}

	e.s.flush(ctx, primaryID, st, groupID)
	sent := e.tg.messages()
	if len(sent) != 1 {
		t.Fatalf("external alert: %d message(s)", len(sent))
	}
	m := sent[0]
	for _, want := range []string{"🔴", "p99 &lt;script&gt;alert(1)&lt;/script&gt;", "namespace=&lt;b&gt;web&lt;/b&gt; pod=api-1", `href="https://prometheus.example.com/graph?g0.expr=up"`, "Latency is high"} {
		if !strings.Contains(m.Text, want) {
			t.Fatalf("external message lacks %q:\n%s", want, m.Text)
		}
	}
	if strings.Contains(m.Text, "<script>") || strings.Contains(m.Text, "javascript:") || strings.Contains(m.Text, "runbook") {
		t.Fatalf("external message keeps unsafe text:\n%s", m.Text)
	}
	for _, b := range m.Buttons {
		if strings.HasPrefix(b.Data, "mute:") || b.URL != "" {
			t.Fatalf("external message has mute or k9w page buttons: %+v", m.Buttons)
		}
	}
	// Sent once, also when the source still sends it.
	e.clock.add(time.Minute)
	e.s.flush(ctx, primaryID, st, groupID)
	if n := len(e.tg.messages()); n != 1 {
		t.Fatalf("external alert re-sent: %d", n)
	}
	// The source resolves it: the channel that got it is told.
	a := *src.alerts[primaryID][0]
	a.EndsAt = e.clock.now()
	src.alerts[primaryID] = []*alert.Alert{alert.New(a.Alert, e.clock.now(), false)}
	// It goes out with the group's next flush, group_interval after the first.
	e.clock.add(groupInterval)
	e.s.flush(ctx, primaryID, st, groupID)
	if sent := e.tg.messages(); len(sent) != 2 || !strings.HasPrefix(sent[1].Text, "✅") {
		t.Fatalf("external resolution: %+v", sent)
	}
}
