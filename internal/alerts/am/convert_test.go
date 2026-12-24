package am

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/prometheus/alertmanager/api/v2/models"
	pb "github.com/prometheus/alertmanager/silence/silencepb"
	"github.com/prometheus/common/model"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestGettableSilenceMatchers(t *testing.T) {
	sil := func(sets ...*pb.MatcherSet) *pb.Silence {
		return &pb.Silence{Id: "s1", Comment: "why", CreatedBy: "alice", MatcherSets: sets,
			StartsAt: timestamppb.New(t0), EndsAt: timestamppb.New(t0.Add(time.Hour)), UpdatedAt: timestamppb.New(t0)}
	}
	got, err := GettableSilence(sil(&pb.MatcherSet{Matchers: []*pb.Matcher{
		{Type: pb.Matcher_EQUAL, Name: "a", Pattern: "1"},
		{Type: pb.Matcher_NOT_EQUAL, Name: "b", Pattern: "2"},
		{Type: pb.Matcher_REGEXP, Name: "c", Pattern: "3"},
		{Type: pb.Matcher_NOT_REGEXP, Name: "d", Pattern: "4"},
	}}), t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if *got.ID != "s1" || *got.Comment != "why" || *got.CreatedBy != "alice" || *got.Status.State != "active" || len(got.Matchers) != 4 {
		t.Fatalf("%+v", got)
	}
	want := [][2]bool{{true, false}, {false, false}, {true, true}, {false, true}} // equal, regex
	for i, m := range got.Matchers {
		if *m.IsEqual != want[i][0] || *m.IsRegex != want[i][1] {
			t.Errorf("matcher %s: equal %v regex %v", *m.Name, *m.IsEqual, *m.IsRegex)
		}
	}

	if got, err := GettableSilence(sil(), t0); err != nil || len(got.Matchers) != 0 {
		t.Errorf("no matcher sets: %v %v", got.Matchers, err)
	}
	if _, err := GettableSilence(sil(&pb.MatcherSet{}, &pb.MatcherSet{}), t0); err == nil || !strings.Contains(err.Error(), "several matcher sets") {
		t.Errorf("two sets: %v", err)
	}
	if _, err := GettableSilence(sil(&pb.MatcherSet{Matchers: []*pb.Matcher{{Type: 99, Name: "a"}}}), t0); err == nil || !strings.Contains(err.Error(), "unknown matcher type") {
		t.Errorf("unknown type: %v", err)
	}
}

func postable(ms ...*models.Matcher) *models.PostableSilence {
	start, end := strfmt.DateTime(t0), strfmt.DateTime(t0.Add(time.Hour))
	by, why := "alice", "maintenance"
	return &models.PostableSilence{ID: "old", Silence: models.Silence{
		StartsAt: &start, EndsAt: &end, CreatedBy: &by, Comment: &why, Matchers: ms,
		Annotations: map[string]string{"ticket": "7"},
	}}
}

func apiMatcher(name, value string, equal, regex *bool) *models.Matcher {
	return &models.Matcher{Name: &name, Value: &value, IsEqual: equal, IsRegex: regex}
}

func TestPostableSilenceConverts(t *testing.T) {
	yes, no := true, false
	got, err := PostableSilence(postable(
		apiMatcher("a", "1", nil, &no),
		apiMatcher("b", "2", &no, &no),
		apiMatcher("c", "3", &yes, &yes),
		apiMatcher("d", "4", &no, &yes),
	), t0)
	if err != nil {
		t.Fatal(err)
	}
	var types []pb.Matcher_Type
	for _, m := range got.MatcherSets[0].Matchers {
		types = append(types, m.Type)
	}
	want := []pb.Matcher_Type{pb.Matcher_EQUAL, pb.Matcher_NOT_EQUAL, pb.Matcher_REGEXP, pb.Matcher_NOT_REGEXP}
	for i := range want {
		if types[i] != want[i] {
			t.Fatalf("types %v", types)
		}
	}
	if got.Id != "old" || got.CreatedBy != "alice" || got.Comment != "maintenance" || got.Annotations["ticket"] != "7" || !got.EndsAt.AsTime().Equal(t0.Add(time.Hour)) {
		t.Fatalf("%+v", got)
	}
}

func TestPostableSilenceRefuses(t *testing.T) {
	yes := true
	noRe := false
	good := apiMatcher("a", "1", nil, &noRe)
	reversed := postable(good)
	s, e := *reversed.EndsAt, *reversed.StartsAt
	reversed.StartsAt, reversed.EndsAt = &s, &e
	cases := []struct {
		name, want string
		in         *models.PostableSilence
		now        time.Time
	}{
		{"none", "no silence", nil, t0},
		{"incomplete", "required", &models.PostableSilence{}, t0},
		{"reversed", "must not be after", reversed, t0},
		{"past", "in the past", postable(good), t0.Add(2 * time.Hour)},
		{"bad regex", "invalid regular expression", postable(apiMatcher("a", "[", &yes, &yes)), t0},
		{"no matchers", "at least 1", postable([]*models.Matcher{}...), t0},
	}
	for _, c := range cases {
		_, err := PostableSilence(c.in, c.now)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestGettableAlert(t *testing.T) {
	a := firing("A", "one", t0)
	a.Annotations = model.LabelSet{"summary": "s"}
	a.GeneratorURL = "http://prom.example/g"
	got := GettableAlert(a, AlertStatus{}, []string{"r1", "r2"})
	if *got.Status.State != "active" || got.Status.SilencedBy == nil || got.Status.InhibitedBy == nil || got.Status.MutedBy == nil {
		t.Fatalf("status: %+v", got.Status)
	}
	if got.Labels["pod"] != "one" || got.Annotations["summary"] != "s" || *got.Fingerprint != a.Fingerprint().String() || got.GeneratorURL.String() != a.GeneratorURL {
		t.Fatalf("%+v", got)
	}
	if len(got.Receivers) != 2 || *got.Receivers[0].Name != "r1" || *got.Receivers[1].Name != "r2" {
		t.Fatalf("receivers: %+v", got.Receivers)
	}
	got = GettableAlert(a, AlertStatus{InhibitedBy: []string{"x"}}, nil)
	if *got.Status.State != "suppressed" || got.Status.InhibitedBy[0] != "x" || got.Receivers == nil {
		t.Fatalf("suppressed: %+v", got.Status)
	}
}
