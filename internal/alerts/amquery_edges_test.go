package alerts

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/pkg/labels"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

func amExternalAlert(now, end time.Time, ls model.LabelSet) *alert.Alert {
	return alert.New(model.Alert{Labels: ls, StartsAt: now.Add(-time.Hour), EndsAt: end}, now, false)
}

func TestQueriedAlertsAreFiltered(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	src := &fakeSource{alerts: map[string][]*alert.Alert{primaryID: {
		amExternalAlert(now, now.Add(time.Hour), model.LabelSet{"alertname": "src", "severity": "critical", "namespace": "web"}),
		amExternalAlert(now, now.Add(time.Hour), model.LabelSet{"alertname": "low", "severity": "warning", "namespace": "web"}),
		amExternalAlert(now, now.Add(time.Hour), model.LabelSet{"alertname": "quiet", "severity": "info"}),
		amExternalAlert(now, now.Add(time.Hour), model.LabelSet{"alertname": "free", "severity": "info"}),
		amExternalAlert(now, now.Add(-time.Minute), model.LabelSet{"alertname": "over"}),
	}}}
	e := newEnv(t, func(o *Options) { o.External = src })
	ctx := t.Context()
	if _, err := e.s.PutAMConfig(ctx, primaryID, amHookConfig, nil, "root", func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	sil := newSilence(e.clock.now())
	v := "quiet"
	sil.Matchers[0].Value = &v
	if _, err := e.s.PutSilence(ctx, primaryID, sil, ""); err != nil {
		t.Fatal(err)
	}
	// A rule that is switched off keeps its open alerts out of the answers.
	st := DefaultSettings()
	r := st.Rules[KindCrashLoop]
	r.Enabled = false
	st.Rules[KindCrashLoop] = r
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}
	setOpen(t, e, map[string]*Open{"a": crashOpen(e, "a")}, nil)

	names := func(f am.AlertFilter) []string {
		t.Helper()
		got, err := e.s.Alerts(ctx, primaryID, f)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, a := range got {
			out = append(out, a.Labels["alertname"])
		}
		slices.Sort(out)
		return out
	}
	m, err := labels.NewMatcher(labels.MatchEqual, "severity", "info")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		f    am.AlertFilter
		want []string
	}{
		"everything":      {am.AlertFilter{Active: true, Silenced: true, Inhibited: true}, []string{"free", "low", "quiet", "src"}},
		"not silenced":    {am.AlertFilter{Active: true, Inhibited: true}, []string{"free", "low", "src"}},
		"not inhibited":   {am.AlertFilter{Active: true, Silenced: true}, []string{"free", "quiet", "src"}},
		"only muted ones": {am.AlertFilter{Silenced: true, Inhibited: true}, []string{"low", "quiet"}},
		"matcher":         {am.AlertFilter{Active: true, Silenced: true, Matchers: []*labels.Matcher{m}}, []string{"free", "quiet"}},
		"other receiver":  {am.AlertFilter{Active: true, Silenced: true, Inhibited: true, Receiver: "^(?:nobody)$"}, []string{}},
	} {
		if got := names(tc.f); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	if _, err := e.s.Alerts(ctx, primaryID, am.AlertFilter{Receiver: "("}); !errors.Is(err, am.ErrInvalid) {
		t.Errorf("bad receiver: %v", err)
	}
	all := am.AlertFilter{Active: true, Silenced: true, Inhibited: true}
	all.Receiver = "nobody"
	if g, err := e.s.Groups(ctx, primaryID, all); err != nil || len(g) != 0 {
		t.Errorf("groups of another receiver: %+v %v", g, err)
	}
	all.Receiver = "hook"
	if g, err := e.s.Groups(ctx, primaryID, all); err != nil || len(g) != 4 {
		t.Errorf("groups of the receiver: %d %v", len(g), err)
	}
}

func TestQueriesOfUnknownClustersAndBrokenStores(t *testing.T) {
	fs := &faultStore{}
	e := newEnv(t, func(o *Options) { o.Backend = fs })
	ctx := t.Context()
	f := am.AlertFilter{Active: true}
	ops := map[string]func(ctx context.Context, cluster string) error{
		"status":    func(ctx context.Context, c string) error { _, err := e.s.Status(ctx, c); return err },
		"receivers": func(ctx context.Context, c string) error { _, err := e.s.Receivers(ctx, c); return err },
		"alerts":    func(ctx context.Context, c string) error { _, err := e.s.Alerts(ctx, c, f); return err },
		"groups":    func(ctx context.Context, c string) error { _, err := e.s.Groups(ctx, c, f); return err },
		"silences":  func(ctx context.Context, c string) error { _, err := e.s.Silences(ctx, c); return err },
		"silence":   func(ctx context.Context, c string) error { _, err := e.s.Silence(ctx, c, "x"); return err },
		"put": func(ctx context.Context, c string) error {
			_, err := e.s.PutSilence(ctx, c, newSilence(e.clock.now()), "")
			return err
		},
		"expire": func(ctx context.Context, c string) error { return e.s.ExpireSilence(ctx, c, "x") },
	}
	for name, op := range ops {
		for _, cluster := range []string{"Bad Cluster!", "nowhere"} {
			if err := op(ctx, cluster); !errors.Is(err, am.ErrNotFound) {
				t.Errorf("%s of %s: %v", name, cluster, err)
			}
		}
		fs.reset(nil)
		fs.failLoad = 1
		if err := op(ctx, primaryID); !errors.Is(err, errStoreDown) {
			t.Errorf("%s without store: %v", name, err)
		}
	}
	fs.reset(nil)
	bad := newSilence(e.clock.now())
	bad.Comment = nil
	if _, err := e.s.PutSilence(ctx, primaryID, bad, ""); err == nil {
		t.Error("a silence without a comment was taken")
	}
	// No room for one more.
	fs.reset(map[string][]byte{clusterKey(primaryID, keySilences): fullSilences(t, e.clock.now())})
	_, err := e.s.PutSilence(ctx, primaryID, newSilence(e.clock.now()), "")
	if !errors.Is(err, am.ErrInvalid) || !errors.Is(err, am.ErrSilenceLimit) {
		t.Errorf("full store: %v", err)
	}
}

func TestInhibitSourcesOfASecondaryCluster(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.Clusters = func() []ClusterInfo { return []ClusterInfo{{ID: "prod"}} }
	})
	now := e.clock.now()
	// No cluster says it is primary: "default" is.
	setOpen(t, e, map[string]*Open{
		"other":    {Kind: KindClusterUnreachable, Name: "stage", FirstSeen: now},
		"resolved": {Kind: KindClusterUnreachable, Name: "prod", Resolved: true, FirstSeen: now},
	}, nil)
	snap, err := e.s.loadSnap(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := e.s.inhibitSources(snap.Data, "prod"); len(got) != 0 {
		t.Fatalf("sources: %v", got)
	}
	setOpen(t, e, map[string]*Open{"down": {Kind: KindClusterUnreachable, Name: "prod", FirstSeen: now}}, nil)
	snap, _ = e.s.loadSnap(t.Context())
	got := e.s.inhibitSources(snap.Data, "prod")
	if len(got) != 1 || got[0].Labels["alertname"] != model.LabelValue(alertNames[KindClusterUnreachable]) {
		t.Fatalf("sources: %v", got)
	}
	snap.Data[clusterKey(primaryID, keyRuntime)] = []byte("{")
	if got := e.s.inhibitSources(snap.Data, "prod"); got != nil {
		t.Fatalf("sources of an unreadable runtime: %v", got)
	}
}

func TestExternalSourceTimesAreRecordedAndRead(t *testing.T) {
	fs := &faultStore{}
	e := newEnv(t, func(o *Options) { o.Backend = fs })
	ctx := t.Context()
	now := e.clock.now()
	a := amExternalAlert(now, now.Add(time.Hour), model.LabelSet{"alertname": "x"})
	fs.failSave = 1
	e.s.trackSource(ctx, primaryID, []*alert.Alert{a})
	if !strings.Contains(e.logs.String(), "cannot record when external alerts were received") {
		t.Fatalf("log: %s", e.logs.String())
	}
	r := Rule{Enabled: true, Threshold: 10}
	fs.reset(nil)
	fs.failLoad = 1
	if _, err := e.s.sourceSilent(ctx, primaryID, r, now); !errors.Is(err, errStoreDown) {
		t.Fatalf("read: %v", err)
	}
	fs.reset(map[string][]byte{clusterKey(primaryID, keyAMSource): []byte("{")})
	if _, err := e.s.sourceSilent(ctx, primaryID, r, now); err == nil {
		t.Fatal("unreadable record accepted")
	}
	// A check reports the rule as failed, not as resolved.
	st := DefaultSettings()
	st.Rules[KindAlertSourceSilent] = r
	e.s.check(ctx, primaryID, st)
	rt, err := read[runtime](ctx, fs, clusterKey(primaryID, keyRuntime))
	if err != nil || rt.Status.RuleErrors[KindAlertSourceSilent] == "" {
		t.Fatalf("rule errors %v, %v", rt.Status.RuleErrors, err)
	}
}

func TestAlertTimesAndNodeLabel(t *testing.T) {
	st := DefaultSettings()
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	// Resolved without a time, or in the future: it ended now.
	for _, at := range []time.Time{{}, now.Add(time.Hour)} {
		a := alertOf(&Open{Kind: KindCrashLoop, Name: "a", Resolved: true, ResolvedAt: at}, st, now, time.Minute)
		if !a.EndsAt.Equal(now) || !a.StartsAt.Equal(now) {
			t.Fatalf("resolved at %v: %v..%v", at, a.StartsAt, a.EndsAt)
		}
	}
	if ls := labelsOfOpen(&Open{Kind: KindCrashLoop, Namespace: "web", Name: "a", Node: "n1"}, st); ls["node"] != "n1" {
		t.Fatalf("labels: %v", ls)
	}
}

func TestSilencesAreListedByID(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	for range 3 {
		if _, err := e.s.PutSilence(ctx, primaryID, newSilence(e.clock.now()), ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.s.Silences(ctx, primaryID)
	if err != nil || len(got) != 3 || !slices.IsSorted([]string{*got[0].ID, *got[1].ID, *got[2].ID}) {
		t.Fatalf("silences %v %v", got, err)
	}
}
