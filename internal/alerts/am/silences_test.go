package am

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/labelset"
	"github.com/prometheus/alertmanager/silence"
	pb "github.com/prometheus/alertmanager/silence/silencepb"
	"github.com/prometheus/common/model"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func newSilences(t *testing.T) *Silences {
	t.Helper()
	x, err := LoadSilences(nil)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// podSilence mutes pod=one from t0+start to t0+end.
func podSilence(start, end time.Duration) *pb.Silence {
	return &pb.Silence{
		MatcherSets: []*pb.MatcherSet{{Matchers: []*pb.Matcher{Equal("pod", "one")}}},
		CreatedBy:   "alice", StartsAt: timestamppb.New(t0.Add(start)), EndsAt: timestamppb.New(t0.Add(end)),
	}
}

func TestLoadSilencesRefusesGarbage(t *testing.T) {
	if _, err := LoadSilences([]byte{0xff, 0xff, 0xff}); err == nil {
		t.Fatal("garbage was read")
	}
}

func TestSilenceAddRefuses(t *testing.T) {
	x := newSilences(t)
	bad := podSilence(0, time.Hour)
	bad.MatcherSets[0].Matchers[0] = &pb.Matcher{Type: pb.Matcher_REGEXP, Name: "pod", Pattern: "["}
	notUTF8 := podSilence(0, time.Hour)
	notUTF8.Comment = "\xff"
	for name, s := range map[string]*pb.Silence{"bad regex": bad, "ends before it starts": podSilence(time.Hour, 0), "not UTF-8": notUTF8} {
		if id, err := x.Add(s, t0); err == nil || id != "" {
			t.Errorf("%s: %q %v", name, id, err)
		}
	}
	if all, err := x.All(); err != nil || len(all) != 0 {
		t.Fatalf("stored: %v %v", all, err)
	}
}

func TestSilenceExpirePendingAndUnknown(t *testing.T) {
	x := newSilences(t)
	if err := x.Expire("nope", t0); !errors.Is(err, silence.ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := x.Get("nope"); !errors.Is(err, silence.ErrNotFound) {
		t.Fatalf("get unknown: %v", err)
	}
	id, err := x.Add(podSilence(time.Hour, 2*time.Hour), t0)
	if err != nil {
		t.Fatal(err)
	}
	// Expired at the time it was written: the update still has to be newer.
	if err := x.Expire(id, t0); err != nil {
		t.Fatal(err)
	}
	got, err := x.Get(id)
	if err != nil || !got.StartsAt.AsTime().Equal(t0) || !got.EndsAt.AsTime().Equal(t0) || !got.UpdatedAt.AsTime().After(t0) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestSilenceMuter(t *testing.T) {
	x := newSilences(t)
	id, err := x.Add(podSilence(0, time.Hour), t0)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	one := labelset.LabelSet{LabelSet: model.LabelSet{"pod": "one"}}
	two := labelset.LabelSet{LabelSet: model.LabelSet{"pod": "two"}}
	m := x.Muter(t0.Add(time.Minute))
	if !m.Mutes(ctx, one) || m.Mutes(ctx, two) {
		t.Fatal("the muter does not follow the silence")
	}
	if a, err := x.Active(t0.Add(time.Minute)); err != nil || len(a) != 1 || a[0].Id != id {
		t.Fatalf("active: %v %v", a, err)
	}

	// A stored silence whose matcher does not compile mutes nothing.
	broken := podSilence(0, time.Hour)
	broken.Id, broken.UpdatedAt = "broken", timestamppb.New(t0)
	broken.MatcherSets[0].Matchers[0] = &pb.Matcher{Type: pb.Matcher_REGEXP, Name: "pod", Pattern: "["}
	if err := x.merge(broken); err != nil {
		t.Fatal(err)
	}
	if got := x.At(t0.Add(time.Minute)).SilencedBy(one.LabelSet); got != nil {
		t.Errorf("SilencedBy = %v", got)
	}
	if x.Muter(t0.Add(time.Minute)).Mutes(ctx, one) {
		t.Error("muted despite a query error")
	}
}

func TestSilencePut(t *testing.T) {
	now := t0.Add(10 * time.Minute)
	cases := []struct {
		name         string
		start, end   time.Duration
		change       func(*pb.Silence)
		now          time.Time
		sameID       bool
		oldIsExpired bool
	}{
		{"active: new end is in place", 0, time.Hour, func(s *pb.Silence) { s.EndsAt = timestamppb.New(t0.Add(2 * time.Hour)) }, now, true, false},
		{"active: new start replaces", 0, time.Hour, func(s *pb.Silence) { s.StartsAt = timestamppb.New(now) }, now, false, true},
		{"new matchers replace", 0, time.Hour, func(s *pb.Silence) { s.MatcherSets[0].Matchers[0].Pattern = "two" }, now, false, true},
		{"pending: later start is in place", time.Hour, 2 * time.Hour, func(s *pb.Silence) { s.StartsAt = timestamppb.New(t0.Add(90 * time.Minute)) }, now, true, false},
		{"pending: start in the past replaces", time.Hour, 2 * time.Hour, func(s *pb.Silence) { s.StartsAt = timestamppb.New(t0) }, now, false, true},
		{"expired: a new one", 0, time.Minute, func(s *pb.Silence) { s.EndsAt = timestamppb.New(t0.Add(time.Hour)) }, now, false, true},
		// Written at t0, changed at t0: the change still wins.
		{"same instant", 0, time.Hour, func(s *pb.Silence) { s.Comment = "again" }, t0, true, false},
	}
	for _, c := range cases {
		x := newSilences(t)
		id, err := x.Put(podSilence(c.start, c.end), t0)
		if err != nil {
			t.Fatal(c.name, err)
		}
		prev, err := x.Get(id)
		if err != nil {
			t.Fatal(c.name, err)
		}
		next := proto.Clone(prev).(*pb.Silence)
		c.change(next)
		want := proto.Clone(next).(*pb.Silence)
		got, err := x.Put(next, c.now)
		if err != nil {
			t.Fatal(c.name, err)
		}
		if (got == id) != c.sameID {
			t.Errorf("%s: id %s -> %s", c.name, id, got)
			continue
		}
		stored, _ := x.Get(got)
		if !stored.EndsAt.AsTime().Equal(want.EndsAt.AsTime()) || stored.Comment != want.Comment {
			t.Errorf("%s: stored %v", c.name, stored)
		}
		old, _ := x.Get(id)
		if c.oldIsExpired && silence.StateFromProtoAt(old, c.now) != silence.SilenceStateExpired {
			t.Errorf("%s: the old silence is %s", c.name, silence.StateFromProtoAt(old, c.now))
		}
	}
}

func TestSilencePutRefuses(t *testing.T) {
	x := newSilences(t)
	unknown := podSilence(0, time.Hour)
	unknown.Id = "nope"
	if _, err := x.Put(unknown, t0); !errors.Is(err, silence.ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
	id, err := x.Put(podSilence(0, time.Hour), t0)
	if err != nil {
		t.Fatal(err)
	}
	next, _ := x.Get(id)
	next.Comment = "\xff"
	if got, err := x.Put(next, t0.Add(time.Minute)); err == nil || got != "" {
		t.Fatalf("not UTF-8: %q %v", got, err)
	}
}
