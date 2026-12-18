package am

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/alertmanager/labelset"
	"github.com/prometheus/alertmanager/silence"
	pb "github.com/prometheus/alertmanager/silence/silencepb"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"google.golang.org/protobuf/encoding/protodelim"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// MaxSilences bounds the silences of a cluster, expired ones included.
	MaxSilences = 1000
	// SilenceRetention keeps an expired silence this long (ADR 0029).
	SilenceRetention = 120 * time.Hour
)

// ErrSilenceLimit is returned when a cluster already has MaxSilences.
var ErrSilenceLimit = errors.New("am: too many silences")

// Silences are the silences of one cluster in upstream's silence store,
// written with timestamps of k9w's clock.
type Silences struct {
	s *silence.Silences
	n int
}

// LoadSilences reads a snapshot written by Snapshot (nil: none).
func LoadSilences(snapshot []byte) (*Silences, error) {
	o := silence.Options{Retention: SilenceRetention, Metrics: prometheus.NewRegistry()}
	if len(snapshot) > 0 {
		o.SnapshotReader = bytes.NewReader(snapshot)
	}
	s, err := silence.New(o)
	if err != nil {
		return nil, fmt.Errorf("am: the stored silences cannot be read: %w", err)
	}
	all, _, err := s.QueryAt(context.Background(), time.Time{})
	if err != nil {
		return nil, err
	}
	return &Silences{s: s, n: len(all)}, nil
}

// Snapshot writes the silences in upstream's snapshot format.
func (x *Silences) Snapshot() ([]byte, error) {
	var b bytes.Buffer
	if _, err := x.s.Snapshot(&b); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func (x *Silences) merge(sil *pb.Silence) error {
	// Upstream drops an entry whose expiry is behind the wall clock; k9w's
	// clock can be behind it in tests, so expiry counts from the later one.
	base := sil.EndsAt.AsTime()
	if wall := time.Now(); wall.After(base) {
		base = wall
	}
	var b bytes.Buffer
	if _, err := protodelim.MarshalTo(&b, &pb.MeshSilence{Silence: sil, ExpiresAt: timestamppb.New(base.Add(SilenceRetention))}); err != nil {
		return err
	}
	return x.s.Merge(b.Bytes())
}

// Add stores a new silence; one without a start starts at now. It returns
// the ID.
func (x *Silences) Add(sil *pb.Silence, now time.Time) (string, error) {
	if x.n >= MaxSilences {
		return "", ErrSilenceLimit
	}
	if len(sil.MatcherSets) == 0 || sil.EndsAt == nil {
		return "", errors.New("am: a silence needs matchers and an end")
	}
	for _, ms := range sil.MatcherSets {
		for _, m := range ms.Matchers {
			if err := silence.ValidateMatcher(m); err != nil {
				return "", err
			}
		}
	}
	sil.Id = uuid.NewString()
	if sil.StartsAt == nil || sil.StartsAt.AsTime().IsZero() {
		sil.StartsAt = timestamppb.New(now)
	}
	if sil.EndsAt.AsTime().Before(sil.StartsAt.AsTime()) {
		return "", errors.New("am: a silence must end after it starts")
	}
	sil.UpdatedAt = timestamppb.New(now)
	if err := x.merge(sil); err != nil {
		return "", err
	}
	x.n++
	return sil.Id, nil
}

// Expire ends the silence id at now. An expired one stays expired.
func (x *Silences) Expire(id string, now time.Time) error {
	all, _, err := x.s.QueryAt(context.Background(), now, silence.QIDs(id))
	if err != nil {
		return err
	}
	if len(all) == 0 {
		return silence.ErrNotFound
	}
	sil := proto.Clone(all[0]).(*pb.Silence)
	switch silence.StateFromProtoAt(sil, now) {
	case silence.SilenceStateExpired:
		return nil
	case silence.SilenceStatePending:
		sil.StartsAt = timestamppb.New(now)
	}
	sil.EndsAt = timestamppb.New(now)
	upd := now
	if prev := sil.UpdatedAt.AsTime(); !prev.Before(upd) {
		upd = prev.Add(time.Nanosecond)
	}
	sil.UpdatedAt = timestamppb.New(upd)
	return x.merge(sil)
}

// Active returns the silences active at now.
func (x *Silences) Active(now time.Time) ([]*pb.Silence, error) {
	out, _, err := x.s.QueryAt(context.Background(), now, silence.QState(silence.SilenceStateActive))
	return out, err
}

// Matching returns the silences active at now that mute ls.
func (x *Silences) Matching(ls model.LabelSet, now time.Time) ([]*pb.Silence, error) {
	out, _, err := x.s.QueryAt(context.Background(), now, silence.QState(silence.SilenceStateActive), silence.QMatches(ls))
	return out, err
}

// Muter mutes what an active silence at now matches, for the pipeline.
func (x *Silences) Muter(now time.Time) MuteFunc {
	return func(_ context.Context, ls labelset.LabelSet) bool {
		m, err := x.Matching(ls.LabelSet, now)
		return err == nil && len(m) > 0
	}
}

// MuteFunc implements notify.Muter.
type MuteFunc func(ctx context.Context, ls labelset.LabelSet) bool

// Mutes implements notify.Muter.
func (f MuteFunc) Mutes(ctx context.Context, ls labelset.LabelSet) bool { return f(ctx, ls) }

// Equal is a matcher on name equal to value.
func Equal(name, value string) *pb.Matcher {
	return &pb.Matcher{Type: pb.Matcher_EQUAL, Name: name, Pattern: value}
}
