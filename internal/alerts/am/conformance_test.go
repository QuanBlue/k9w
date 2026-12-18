package am

// Conformance tests ported from Prometheus Alertmanager v0.35.1
// (dispatch/route_test.go TestRouteMatch, inhibit/inhibit_test.go
// TestInhibitRuleMatches and TestInhibitRuleTwoSidedDoesNotShadow,
// timeinterval/timeinterval_test.go), Copyright The Prometheus Authors,
// licensed under the Apache License, Version 2.0
// (http://www.apache.org/licenses/LICENSE-2.0). They are adapted to run
// through k9w's configuration checks, routing helpers and inhibition
// evaluator instead of upstream's Dispatcher and Inhibitor.

import (
	"slices"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	amcommoncfg "github.com/prometheus/alertmanager/config/common"
	"github.com/prometheus/alertmanager/dispatch"
	"github.com/prometheus/alertmanager/pkg/labels"
	"github.com/prometheus/common/model"
)

const conformanceRoutes = `
route:
  receiver: 'notify-def'
  routes:
  - match:
      owner: 'team-A'
    receiver: 'notify-A'
    routes:
    - match:
        env: 'testing'
      receiver: 'notify-testing'
      group_by: [...]
    - match:
        env: "production"
      receiver: 'notify-productionA'
      group_wait: 1m
      continue: true
    - match_re:
        env: "produ.*"
        job: ".*"
      receiver: 'notify-productionB'
      group_wait: 30s
      group_interval: 5m
      repeat_interval: 1h
      group_by: ['job']
  - match_re:
      owner: 'team-(B|C)'
    group_by: ['foo', 'bar']
    group_wait: 2m
    receiver: 'notify-BC'
  - match:
      group_by: 'role'
    group_by: ['role']
    routes:
    - match:
        env: 'testing'
      receiver: 'notify-testing'
      routes:
      - match:
          wait: 'long'
        group_wait: 2m
receivers:
- name: notify-def
- name: notify-A
- name: notify-testing
- name: notify-productionA
- name: notify-productionB
- name: notify-BC
`

func TestConformanceRouteMatch(t *testing.T) {
	cfg, err := ParseConfig(conformanceRoutes, nil, Checks{})
	if err != nil {
		t.Fatal(err)
	}
	tree := dispatch.NewRoute(cfg.Route, nil)
	def := dispatch.DefaultRouteOpts
	type want struct {
		receiver   string
		groupBy    []string
		groupByAll bool
		wait       time.Duration
		interval   time.Duration
		repeat     time.Duration
		routeKey   string
	}
	cases := []struct {
		in   model.LabelSet
		want []want
	}{
		{model.LabelSet{"owner": "team-A"}, []want{{"notify-A", nil, false, def.GroupWait, def.GroupInterval, def.RepeatInterval, `{}/{owner="team-A"}`}}},
		{model.LabelSet{"owner": "team-A", "env": "unset"}, []want{{"notify-A", nil, false, def.GroupWait, def.GroupInterval, def.RepeatInterval, `{}/{owner="team-A"}`}}},
		{model.LabelSet{"owner": "team-C"}, []want{{"notify-BC", []string{"bar", "foo"}, false, 2 * time.Minute, def.GroupInterval, def.RepeatInterval, `{}/{owner=~"^(?:team-(B|C))$"}`}}},
		{model.LabelSet{"owner": "team-A", "env": "testing"}, []want{{"notify-testing", nil, true, def.GroupWait, def.GroupInterval, def.RepeatInterval, `{}/{owner="team-A"}/{env="testing"}`}}},
		{model.LabelSet{"owner": "team-A", "env": "production"}, []want{
			{"notify-productionA", nil, false, time.Minute, def.GroupInterval, def.RepeatInterval, `{}/{owner="team-A"}/{env="production"}`},
			{"notify-productionB", []string{"job"}, false, 30 * time.Second, 5 * time.Minute, time.Hour, `{}/{owner="team-A"}/{env=~"^(?:produ.*)$",job=~"^(?:.*)$"}`},
		}},
		{model.LabelSet{"group_by": "role"}, []want{{"notify-def", []string{"role"}, false, def.GroupWait, def.GroupInterval, def.RepeatInterval, `{}/{group_by="role"}`}}},
		{model.LabelSet{"env": "testing", "group_by": "role"}, []want{{"notify-testing", []string{"role"}, false, def.GroupWait, def.GroupInterval, def.RepeatInterval, `{}/{group_by="role"}/{env="testing"}`}}},
		{model.LabelSet{"env": "testing", "group_by": "role", "wait": "long"}, []want{{"notify-testing", []string{"role"}, false, 2 * time.Minute, def.GroupInterval, def.RepeatInterval, `{}/{group_by="role"}/{env="testing"}/{wait="long"}`}}},
	}
	for _, c := range cases {
		got := Routes(tree, c.in)
		if len(got) != len(c.want) {
			t.Fatalf("%v: %d routes, want %d", c.in, len(got), len(c.want))
		}
		for i, w := range c.want {
			g := got[i]
			var by []string
			for ln := range g.Opts.GroupBy {
				by = append(by, string(ln))
			}
			slices.Sort(by)
			if g.Opts.Receiver != w.receiver || !slices.Equal(by, w.groupBy) || g.Opts.GroupByAll != w.groupByAll ||
				g.Opts.GroupWait != w.wait || g.Opts.GroupInterval != w.interval || g.Opts.RepeatInterval != w.repeat {
				t.Errorf("%v route %d: %+v", c.in, i, g.Opts)
			}
			// The group key is the route's key and the group labels, as
			// upstream's aggregation groups.
			if want := w.routeKey + ":" + g.Labels.String(); g.GroupKey != want {
				t.Errorf("%v route %d: group key %q, want %q", c.in, i, g.GroupKey, want)
			}
		}
	}
}

func TestConformanceInhibitRuleMatches(t *testing.T) {
	now := t0
	rules := []amcommoncfg.InhibitRule{
		{SourceMatch: map[string]string{"s1": "1"}, TargetMatch: map[string]string{"t1": "1"}, Equal: []string{"e"}},
		{SourceMatch: map[string]string{"s2": "1"}, TargetMatch: map[string]string{"t2": "1"}, Equal: []string{"e"}},
	}
	// The upstream test fills the rules' caches; the evaluator takes the
	// alerts and finds the sources itself.
	src1 := alert.New(model.Alert{Labels: model.LabelSet{"s1": "1", "t1": "2", "e": "1"}, StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour)}, now, false)
	src2 := alert.New(model.Alert{Labels: model.LabelSet{"s2": "1", "t2": "1", "e": "1"}, StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour)}, now, false)
	in := NewInhibition(rules, []*alert.Alert{src1, src2}, now)
	cases := []struct {
		target model.LabelSet
		muted  bool
	}{
		{model.LabelSet{"t1": "1", "e": "1"}, true},
		{model.LabelSet{"t2": "1", "e": "1"}, true},
		{model.LabelSet{"t1": "1", "t3": "1", "e": "1"}, true},
		{model.LabelSet{"t1": "1", "t2": "1", "e": "1"}, true},
		{model.LabelSet{"t1": "0", "e": "1"}, false},
		{model.LabelSet{"s1": "1", "t1": "1", "e": "1"}, true},
		{model.LabelSet{"s2": "1", "t2": "1", "e": "1"}, false},
		{model.LabelSet{"t1": "1", "e": "0"}, false},
	}
	for _, c := range cases {
		if got := in.Mutes(c.target); got != c.muted {
			t.Errorf("target %v: muted %v, want %v", c.target, got, c.muted)
		}
	}
	// A resolved source inhibits nothing.
	if NewInhibition(rules, []*alert.Alert{src1}, now.Add(2*time.Hour)).Mutes(model.LabelSet{"t1": "1", "e": "1"}) {
		t.Error("a resolved source still inhibits")
	}
}

func TestConformanceInhibitTwoSidedDoesNotShadow(t *testing.T) {
	now := t0
	rule := amcommoncfg.InhibitRule{
		TargetMatchers: amcommoncfg.Matchers{&labels.Matcher{Type: labels.MatchEqual, Name: "severity", Value: "warning"}},
		Equal:          []string{"cluster"},
	}
	sourceOnly := alert.New(model.Alert{Labels: model.LabelSet{"alertname": "S1", "cluster": "c1", "severity": "critical"}, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)}, now, false)
	twoSided := alert.New(model.Alert{Labels: model.LabelSet{"alertname": "S2", "cluster": "c1", "severity": "warning"}, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(2 * time.Hour)}, now, false)
	in := NewInhibition([]amcommoncfg.InhibitRule{rule}, []*alert.Alert{sourceOnly, twoSided}, now)
	by := in.By(model.LabelSet{"alertname": "T", "cluster": "c1", "severity": "warning"})
	if len(by) != 1 || by[0] != sourceOnly.Fingerprint().String() {
		t.Fatalf("inhibited by %v, want only %s", by, sourceOnly.Fingerprint())
	}
}

func TestConformanceTimeIntervals(t *testing.T) {
	// 9am to 5pm, Monday to Friday; and Easter 2020 (upstream's cases).
	cfg, err := ParseConfig(`
route:
  receiver: r
  routes:
  - receiver: r
    matchers: [team="office"]
    active_time_intervals: [office]
  - receiver: r
    matchers: [team="holiday"]
    mute_time_intervals: [easter]
receivers:
- name: r
time_intervals:
- name: office
  time_intervals:
  - times: [{start_time: "09:00", end_time: "17:00"}]
    weekdays: ["monday:friday"]
- name: easter
  time_intervals:
  - days_of_month: ["4:6"]
    months: ["april"]
    years: ["2020"]
`, nil, Checks{})
	if err != nil {
		t.Fatal(err)
	}
	tree := dispatch.NewRoute(cfg.Route, nil)
	at := func(s string) time.Time {
		tm, err := time.Parse(time.RFC822Z, s)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	opts := func(team string) dispatch.RouteOpts {
		return Routes(tree, model.LabelSet{"team": model.LabelValue(team)})[0].Opts
	}
	// active_time_intervals: muted outside the interval.
	for _, s := range []string{"04 May 20 15:04 +0000", "05 May 20 10:04 +0000", "09 Jun 20 09:04 +0000"} {
		if TimeMuted(cfg, opts("office"), at(s)) {
			t.Errorf("office muted at %s", s)
		}
	}
	for _, s := range []string{"03 May 20 15:04 +0000", "04 May 20 08:59 +0000", "05 May 20 05:00 +0000"} {
		if !TimeMuted(cfg, opts("office"), at(s)) {
			t.Errorf("office not muted at %s", s)
		}
	}
	// mute_time_intervals: muted inside the interval.
	for _, s := range []string{"04 Apr 20 15:04 +0000", "05 Apr 20 00:00 +0000", "06 Apr 20 23:05 +0000"} {
		if !TimeMuted(cfg, opts("holiday"), at(s)) {
			t.Errorf("holiday not muted at %s", s)
		}
	}
	for _, s := range []string{"03 May 18 15:04 +0000", "03 Apr 20 23:59 +0000", "04 Jun 20 23:59 +0000", "06 Apr 19 23:59 +0000", "07 Apr 20 00:00 +0000"} {
		if TimeMuted(cfg, opts("holiday"), at(s)) {
			t.Errorf("holiday muted at %s", s)
		}
	}
}
