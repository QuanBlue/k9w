package am

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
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

const (
	// maxSilenceStore bounds the silences of a cluster in bytes, and
	// maxCreatorStore those of one creator: every cluster shares one Secret.
	maxSilenceStore = 256 << 10
	maxCreatorStore = 64 << 10
)

// ErrSilenceSpace is returned when the silences of a cluster, or those of
// their creator, hold too much.
var ErrSilenceSpace = errors.New("am: the silences hold too much: an expired one is kept for 5 days")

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

// room says whether there is room for sil, which replaces the one of its ID.
func (x *Silences) room(sil *pb.Silence) error {
	all, err := x.All()
	if err != nil {
		return err
	}
	size := proto.Size(sil)
	total, own := size, size
	for _, s := range all {
		if s.Id == sil.Id {
			continue
		}
		n := proto.Size(s)
		total += n
		if s.CreatedBy == sil.CreatedBy {
			own += n
		}
	}
	if total > maxSilenceStore || own > maxCreatorStore {
		return ErrSilenceSpace
	}
	return nil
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

// At is the silences at now, for Engine.Filter.
func (x *Silences) At(now time.Time) Silencer { return silencesAt{x, now} }

type silencesAt struct {
	x   *Silences
	now time.Time
}

func (s silencesAt) SilencedBy(ls model.LabelSet) []string {
	m, err := s.x.Matching(ls, s.now)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(m))
	for _, sil := range m {
		out = append(out, sil.Id)
	}
	slices.Sort(out)
	return out
}

// Get returns the silence id; silence.ErrNotFound when there is none.
func (x *Silences) Get(id string) (*pb.Silence, error) {
	all, _, err := x.s.QueryAt(context.Background(), time.Time{}, silence.QIDs(id))
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, silence.ErrNotFound
	}
	return all[0], nil
}

// All returns every silence, expired ones included.
func (x *Silences) All() ([]*pb.Silence, error) {
	out, _, err := x.s.QueryAt(context.Background(), time.Time{})
	return out, err
}

// Put creates sil, or with sil.Id set changes that silence as upstream's
// Silences.Set does: in place when only its end, comment or (while pending)
// start change, else the old one expires and a new one is made. It returns
// the ID of the silence in force.
func (x *Silences) Put(sil *pb.Silence, now time.Time) (string, error) {
	if err := x.room(sil); err != nil {
		return "", err
	}
	if sil.Id == "" {
		return x.Add(sil, now)
	}
	prev, err := x.Get(sil.Id)
	if err != nil {
		return "", err
	}
	state := silence.StateFromProtoAt(prev, now)
	if canUpdate(prev, sil, state, now) {
		upd := now
		if p := prev.UpdatedAt.AsTime(); !p.Before(upd) {
			upd = p.Add(time.Nanosecond)
		}
		sil.UpdatedAt = timestamppb.New(upd)
		if err := x.merge(sil); err != nil {
			return "", err
		}
		return sil.Id, nil
	}
	if state != silence.SilenceStateExpired {
		if err := x.Expire(sil.Id, now); err != nil {
			return "", err
		}
	}
	sil.Id = ""
	return x.Add(sil, now)
}

func canUpdate(prev, next *pb.Silence, state silence.SilenceState, now time.Time) bool {
	if !proto.Equal(&pb.Silence{MatcherSets: prev.MatcherSets}, &pb.Silence{MatcherSets: next.MatcherSets}) {
		return false
	}
	switch state {
	case silence.SilenceStatePending:
		return !next.StartsAt.AsTime().Before(now) || next.StartsAt.AsTime().Equal(prev.StartsAt.AsTime())
	case silence.SilenceStateActive:
		return next.StartsAt.AsTime().Equal(prev.StartsAt.AsTime()) && !next.EndsAt.AsTime().Before(now)
	}
	return false
}
