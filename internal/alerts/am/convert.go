package am

import (
	"fmt"
	"strings"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/api/v2/models"
	"github.com/prometheus/alertmanager/silence"
	pb "github.com/prometheus/alertmanager/silence/silencepb"
	"github.com/prometheus/common/model"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Conversions between upstream's internal types and API v2 models, as
// upstream's api/v2 compat.go (Apache-2.0, Prometheus Authors) does them,
// with the state taken at k9w's time. The api/v2 package itself is not
// imported: it pulls in the whole OpenAPI server.

// GettableSilence is sil as API v2 shows it at now.
func GettableSilence(sil *pb.Silence, now time.Time) (*models.GettableSilence, error) {
	start, end, upd := strfmt.DateTime(sil.StartsAt.AsTime()), strfmt.DateTime(sil.EndsAt.AsTime()), strfmt.DateTime(sil.UpdatedAt.AsTime())
	state := string(silence.StateFromProtoAt(sil, now))
	id, comment, by := sil.Id, sil.Comment, sil.CreatedBy
	out := &models.GettableSilence{
		ID: &id, UpdatedAt: &upd, Status: &models.SilenceStatus{State: &state},
		Silence: models.Silence{StartsAt: &start, EndsAt: &end, Comment: &comment, CreatedBy: &by, Matchers: models.Matchers{}, Annotations: sil.Annotations},
	}
	if len(sil.MatcherSets) > 1 {
		return out, fmt.Errorf("silence %s has several matcher sets", sil.Id)
	}
	if len(sil.MatcherSets) == 0 {
		return out, nil
	}
	for _, m := range sil.MatcherSets[0].Matchers {
		name, value := m.Name, m.Pattern
		eq, re := true, false
		switch m.Type {
		case pb.Matcher_EQUAL:
		case pb.Matcher_NOT_EQUAL:
			eq = false
		case pb.Matcher_REGEXP:
			re = true
		case pb.Matcher_NOT_REGEXP:
			eq, re = false, true
		default:
			return out, fmt.Errorf("silence %s has an unknown matcher type", sil.Id)
		}
		out.Matchers = append(out.Matchers, &models.Matcher{Name: &name, Value: &value, IsEqual: &eq, IsRegex: &re})
	}
	return out, nil
}

// All clusters keep their silences in one Secret of 1 MiB, so what one silence
// may hold is bounded.
const (
	maxSilenceMatchers    = 32
	maxSilenceComment     = 1024
	maxSilenceText        = 1024 // a matcher's name or value, an annotation
	maxSilenceAnnotations = 16
	maxSilenceBytes       = 8 << 10
	reservedAnnotation    = "k9w.io/"
)

func checkSilenceSize(s *models.PostableSilence) error {
	tooLong := func(what string, limit int) error {
		return fmt.Errorf("%w: %s is longer than %d bytes", ErrInvalid, what, limit)
	}
	if len(s.Matchers) > maxSilenceMatchers {
		return fmt.Errorf("%w: a silence has at most %d matchers", ErrInvalid, maxSilenceMatchers)
	}
	if len(s.Annotations) > maxSilenceAnnotations {
		return fmt.Errorf("%w: a silence has at most %d annotations", ErrInvalid, maxSilenceAnnotations)
	}
	n := len(*s.Comment)
	if n > maxSilenceComment {
		return tooLong("the comment", maxSilenceComment)
	}
	for _, m := range s.Matchers {
		if len(*m.Name) > maxSilenceText || len(*m.Value) > maxSilenceText {
			return tooLong("a matcher", maxSilenceText)
		}
		n += len(*m.Name) + len(*m.Value)
	}
	for k, v := range s.Annotations {
		if len(k) > maxSilenceText || len(v) > maxSilenceText {
			return tooLong("an annotation", maxSilenceText)
		}
		n += len(k) + len(v)
	}
	if n > maxSilenceBytes {
		return tooLong("the silence", maxSilenceBytes)
	}
	return nil
}

// PostableSilence checks a silence of API v2 as upstream's API does and
// converts it. The error wraps ErrInvalid.
func PostableSilence(s *models.PostableSilence, now time.Time) (*pb.Silence, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: no silence", ErrInvalid)
	}
	if err := s.Validate(strfmt.Default); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := checkSilenceSize(s); err != nil {
		return nil, err
	}
	start, end := time.Time(*s.StartsAt), time.Time(*s.EndsAt)
	if start.After(end) {
		return nil, fmt.Errorf("%w: the start time must not be after the end time", ErrInvalid)
	}
	if end.Before(now) {
		return nil, fmt.Errorf("%w: the end time cannot be in the past", ErrInvalid)
	}
	sil := &pb.Silence{
		Id: s.ID, StartsAt: timestamppb.New(start), EndsAt: timestamppb.New(end),
		Comment: *s.Comment, CreatedBy: *s.CreatedBy, Annotations: map[string]string{},
	}
	set := &pb.MatcherSet{}
	for _, m := range s.Matchers {
		pm := &pb.Matcher{Name: *m.Name, Pattern: *m.Value}
		eq := m.IsEqual == nil || *m.IsEqual
		re := m.IsRegex != nil && *m.IsRegex
		switch {
		case eq && !re:
			pm.Type = pb.Matcher_EQUAL
		case !eq && !re:
			pm.Type = pb.Matcher_NOT_EQUAL
		case eq && re:
			pm.Type = pb.Matcher_REGEXP
		default:
			pm.Type = pb.Matcher_NOT_REGEXP
		}
		if err := silence.ValidateMatcher(pm); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		set.Matchers = append(set.Matchers, pm)
	}
	if len(set.Matchers) == 0 {
		return nil, fmt.Errorf("%w: a silence needs matchers", ErrInvalid)
	}
	sil.MatcherSets = []*pb.MatcherSet{set}
	for k, v := range s.Annotations {
		// Only k9w says which object a mute is about.
		if !strings.HasPrefix(k, reservedAnnotation) {
			sil.Annotations[k] = v
		}
	}
	return sil, nil
}

// AlertStatus is the API v2 status of an alert.
type AlertStatus struct {
	SilencedBy, InhibitedBy []string
}

// GettableAlert is a as API v2 shows it.
func GettableAlert(a *alert.Alert, st AlertStatus, receivers []string) *models.GettableAlert {
	start, end, upd := strfmt.DateTime(a.StartsAt), strfmt.DateTime(a.EndsAt), strfmt.DateTime(a.UpdatedAt)
	fp := a.Fingerprint().String()
	state := string(alert.AlertStateActive)
	if len(st.SilencedBy) > 0 || len(st.InhibitedBy) > 0 {
		state = string(alert.AlertStateSuppressed)
	}
	out := &models.GettableAlert{
		Annotations: LabelSetToAPI(a.Annotations), StartsAt: &start, EndsAt: &end, UpdatedAt: &upd, Fingerprint: &fp,
		Receivers: []*models.ReceiverReference{},
		Status: &models.AlertStatus{
			State: &state, SilencedBy: nonNil(st.SilencedBy), InhibitedBy: nonNil(st.InhibitedBy), MutedBy: []string{},
		},
		Alert: models.Alert{GeneratorURL: strfmt.URI(a.GeneratorURL), Labels: LabelSetToAPI(a.Labels)},
	}
	for _, r := range receivers {
		n := r
		out.Receivers = append(out.Receivers, &models.ReceiverReference{Name: &n})
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// LabelSetToAPI converts a label set.
func LabelSetToAPI(ls model.LabelSet) models.LabelSet {
	out := make(models.LabelSet, len(ls))
	for k, v := range ls {
		out[string(k)] = string(v)
	}
	return out
}
