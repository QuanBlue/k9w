package am

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/config"
	pb "github.com/prometheus/alertmanager/silence/silencepb"
	"github.com/prometheus/common/model"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The fake clock of the tests is far behind the wall clock on purpose:
// k9w drives the upstream packages with its own clock.
var t0 = time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)

var timing = Timing{GroupWait: 2 * time.Minute, GroupInterval: 5 * time.Minute, RepeatInterval: 4 * time.Hour}

func TestDefaultConfigIsValidUpstream(t *testing.T) {
	cfg, err := config.Load(DefaultConfig(timing).String())
	if err != nil {
		t.Fatal(err)
	}
	r := cfg.Route
	if r.Receiver != DefaultReceiver || len(r.GroupBy) != 1 || r.GroupBy[0] != model.AlertNameLabel ||
		time.Duration(*r.GroupWait) != timing.GroupWait || time.Duration(*r.RepeatInterval) != timing.RepeatInterval {
		t.Fatalf("route: %+v", r)
	}
}

func firing(name, pod string, now time.Time) *alert.Alert {
	return alert.New(model.Alert{
		Labels:   model.LabelSet{LabelAlertname: model.LabelValue(name), "pod": model.LabelValue(pod)},
		StartsAt: now, EndsAt: now.Add(time.Hour),
	}, now, false)
}

func TestEngineGroupsByAlertnameAndFiltersSilences(t *testing.T) {
	e, err := NewEngine(DefaultConfig(timing), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := context.Background()
	a, b, c := firing("A", "one", t0), firing("A", "two", t0), firing("B", "one", t0)
	if err := e.Sync(ctx, []*alert.Alert{a, b, c}, t0); err != nil {
		t.Fatal(err)
	}
	gs := e.Groups()
	if len(gs) != 2 || len(gs[0].Alerts) != 2 || gs[0].Labels[LabelAlertname] != "A" || gs[0].Opts.GroupWait != timing.GroupWait {
		t.Fatalf("groups: %+v", gs)
	}
	if keys := e.GroupKeys(a.Labels); len(keys) != 1 || keys[0] != gs[0].Key {
		t.Fatalf("group keys of a: %v, want %q", keys, gs[0].Key)
	}
	sil, _ := LoadSilences(nil)
	if _, err := sil.Add(&pb.Silence{MatcherSets: []*pb.MatcherSet{{Matchers: []*pb.Matcher{Equal("pod", "one")}}}, EndsAt: timestamppb.New(t0.Add(time.Hour)), CreatedBy: "alice"}, t0); err != nil {
		t.Fatal(err)
	}
	left, err := e.Filter(ctx, gs[0], t0, sil.Muter(t0))
	if err != nil || len(left) != 1 || left[0].Labels["pod"] != "two" {
		t.Fatalf("filter: %+v, %v", left, err)
	}
	// After the silence ends, nothing is filtered.
	if left, _ := e.Filter(ctx, gs[0], t0.Add(2*time.Hour), sil.Muter(t0.Add(2*time.Hour))); len(left) != 2 {
		t.Fatalf("filter after the silence: %+v", left)
	}
	// An alert no longer given is gone from the groups.
	if err := e.Sync(ctx, []*alert.Alert{c}, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if gs := e.Groups(); len(gs) != 1 || gs[0].Labels[LabelAlertname] != "B" {
		t.Fatalf("groups after sync: %+v", gs)
	}
}

func TestSilencesAddExpireAndSnapshot(t *testing.T) {
	x, err := LoadSilences(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.Add(&pb.Silence{CreatedBy: "alice", EndsAt: timestamppb.New(t0.Add(time.Hour))}, t0); err == nil {
		t.Fatal("a silence without matchers was accepted")
	}
	id, err := x.Add(&pb.Silence{MatcherSets: []*pb.MatcherSet{{Matchers: []*pb.Matcher{Equal("pod", "one")}}}, CreatedBy: "alice", EndsAt: timestamppb.New(t0.Add(time.Hour))}, t0)
	if err != nil {
		t.Fatal(err)
	}
	ls := model.LabelSet{"pod": "one"}
	if m, _ := x.Matching(ls, t0.Add(time.Minute)); len(m) != 1 || m[0].Id != id {
		t.Fatalf("matching: %+v", m)
	}
	raw, err := x.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	y, err := LoadSilences(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := y.Expire(id, t0.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if m, _ := y.Matching(ls, t0.Add(11*time.Minute)); len(m) != 0 {
		t.Fatalf("expired silence still matches: %+v", m)
	}
	// The loaded copy did not change the first one.
	if m, _ := x.Matching(ls, t0.Add(11*time.Minute)); len(m) != 1 {
		t.Fatalf("expire changed another copy: %+v", m)
	}
	if err := y.Expire(id, t0.Add(20*time.Minute)); err != nil {
		t.Fatalf("expire twice: %v", err)
	}
}

func TestSilencesLimitCountsEveryStoredSilence(t *testing.T) {
	x, _ := LoadSilences(nil)
	for i := range MaxSilences {
		if _, err := x.Add(&pb.Silence{MatcherSets: []*pb.MatcherSet{{Matchers: []*pb.Matcher{Equal("pod", fmt.Sprint(i))}}}, CreatedBy: "a", EndsAt: timestamppb.New(t0.Add(time.Minute))}, t0); err != nil {
			t.Fatal(i, err)
		}
	}
	raw, _ := x.Snapshot()
	y, _ := LoadSilences(raw)
	if _, err := y.Add(&pb.Silence{MatcherSets: []*pb.MatcherSet{{Matchers: []*pb.Matcher{Equal("pod", "x")}}}, CreatedBy: "a", EndsAt: timestamppb.New(t0.Add(time.Hour))}, t0); !errors.Is(err, ErrSilenceLimit) {
		t.Fatalf("silence over the limit: %v", err)
	}
}

func TestLogSetGetPruneAndReload(t *testing.T) {
	l, err := LoadLog(nil, 5*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	r := Receiver(DefaultReceiver, "tg")
	if _, ok := l.Get("g", r, 1); ok {
		t.Fatal("empty log has a record")
	}
	if err := l.Set("g", r, 1, Told{Sent: t0}, t0); err != nil {
		t.Fatal(err)
	}
	if err := l.Set("g", r, 2, Told{Fails: 3}, t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	// A record with nothing told yet still counts as known.
	if got, ok := l.Get("g", r, 2); !ok || !got.Sent.IsZero() || got.Fails != 3 {
		t.Fatalf("fp 2: %+v %v", got, ok)
	}
	raw, err := l.Snapshot()
	if err != nil || !l.Dirty() {
		t.Fatal(err, l.Dirty())
	}
	m, err := LoadLog(raw, 5*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m.Get("g", r, 1); !ok || !got.Sent.Equal(t0) || got.Resolved {
		t.Fatalf("reloaded fp 1: %+v %v", got, ok)
	}
	if err := m.Prune(func(fp model.Fingerprint) bool { return fp == 2 }, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Get("g", r, 1); ok {
		t.Fatal("pruned record is still there")
	}
	if _, ok := m.Get("g", r, 2); !ok {
		t.Fatal("kept record was pruned")
	}
	// Another channel's record of the same group is its own.
	if _, ok := m.Get("g", Receiver(DefaultReceiver, "mm"), 2); ok {
		t.Fatal("record leaked to another channel")
	}
}

func TestLogSnapshotIsCappedKeepingTheNewest(t *testing.T) {
	l, _ := LoadLog(nil, 5*time.Hour)
	r := Receiver(DefaultReceiver, "tg")
	pad := strings.Repeat("x", 1000)
	n := MaxLogBytes/1000 + 50
	for i := range n {
		if err := l.Set(fmt.Sprintf("%s-%04d", pad, i), r, 1, Told{Sent: t0}, t0.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := l.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > MaxLogBytes {
		t.Fatalf("snapshot of %d bytes is over the cap", len(raw))
	}
	m, err := LoadLog(raw, 5*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Get(fmt.Sprintf("%s-%04d", pad, n-1), r, 1); !ok {
		t.Fatal("newest entry was dropped")
	}
	if _, ok := m.Get(fmt.Sprintf("%s-%04d", pad, 0), r, 1); ok {
		t.Fatal("oldest entry was kept over the cap")
	}
}
