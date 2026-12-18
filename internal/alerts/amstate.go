package alerts

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/alertmanager/alert"
	nflogpb "github.com/prometheus/alertmanager/nflog/nflogpb"
	"github.com/prometheus/alertmanager/silence/silencepb"
	"github.com/prometheus/common/model"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/store"
)

// The engine state of a cluster lives next to its runtime in the alerts
// store: the silences and the notification log, in upstream's snapshot
// format. Silences are written by any replica (the mute buttons, the web);
// the notification log only by the leader. Both are read again when the
// stored bytes change, so the next leader starts from them.

// Annotations of the silences k9w makes for a mute.
const (
	// silenceKeyAnno is the alert key (kind|namespace|name[|resource]) a mute is for.
	silenceKeyAnno = "k9w.io/mute-key"
	// silenceUntilAnno is "resolved" for a mute that ends with its alert.
	silenceUntilAnno = "k9w.io/mute-until"
	// untilResolvedFor is how long a mute until resolved lasts at most.
	untilResolvedFor = 10 * 365 * 24 * time.Hour
)

// mutateRaw changes one key of the store holding raw bytes with a
// compare-and-swap. fn returns errKeep to write nothing, nil bytes to delete.
func mutateRaw(ctx context.Context, b store.Backend, key string, fn func(old []byte) ([]byte, error)) error {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := b.Load(ctx)
		if err != nil {
			return err
		}
		next, err := fn(snap.Data[key])
		if err != nil {
			if errors.Is(err, errKeep) {
				return nil
			}
			return err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		if next == nil {
			if _, ok := data[key]; !ok {
				return nil
			}
			delete(data, key)
		} else {
			data[key] = next
		}
		data[keySchema] = []byte(strconv.Itoa(Schema))
		err = b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

func readRaw(ctx context.Context, b store.Backend, key string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	snap, err := b.Load(ctx)
	if err != nil {
		return nil, err
	}
	return snap.Data[key], nil
}

// amCluster is the engine state of one cluster on this replica.
type amCluster struct {
	mu     sync.Mutex
	eng    *am.Engine
	logRaw []byte
	log    *am.Log
}

func (s *Service) amFor(cluster string) *amCluster {
	s.amMu.Lock()
	defer s.amMu.Unlock()
	if s.amc == nil {
		s.amc = map[string]*amCluster{}
	}
	c := s.amc[cluster]
	if c == nil {
		c = &amCluster{}
		s.amc[cluster] = c
	}
	return c
}

// dropAM stops cluster's engine on this replica, when it stops leading it.
func (s *Service) dropAM(cluster string) {
	s.amMu.Lock()
	c := s.amc[cluster]
	delete(s.amc, cluster)
	s.amMu.Unlock()
	if c != nil {
		c.mu.Lock()
		if c.eng != nil {
			c.eng.Close()
			c.eng = nil
		}
		c.mu.Unlock()
	}
}

func (s *Service) dropAllAM() {
	s.amMu.Lock()
	ids := make([]string, 0, len(s.amc))
	for id := range s.amc {
		ids = append(ids, id)
	}
	s.amMu.Unlock()
	for _, id := range ids {
		s.dropAM(id)
	}
}

// amTiming is the generated route's timing. The first message of a group
// waits Window, as before the engine.
func (s *Service) amTiming(st Settings) am.Timing {
	return am.Timing{GroupWait: s.o.Window, GroupInterval: 5 * time.Minute, RepeatInterval: time.Duration(st.RepeatHours) * time.Hour}
}

// logRetention keeps an entry of the notification log one repeat interval
// and an hour after its last change: an alert still open is sent again
// within that time, which renews it.
func logRetention(st Settings) time.Duration {
	return time.Duration(st.RepeatHours)*time.Hour + time.Hour
}

// engine returns c's engine, started with the configuration of st.
func (c *amCluster) engine(s *Service, st Settings) (*am.Engine, error) {
	cfg := am.DefaultConfig(s.amTiming(st))
	if c.eng == nil {
		e, err := am.NewEngine(cfg, s.log)
		if err != nil {
			return nil, err
		}
		c.eng = e
	} else {
		c.eng.SetConfig(cfg)
	}
	return c.eng, nil
}

// loadLog returns the stored notification log of cluster.
func (c *amCluster) loadLog(ctx context.Context, s *Service, cluster string, st Settings) (*am.Log, error) {
	raw, err := readRaw(ctx, s.o.Backend, clusterKey(cluster, keyNflog))
	if err != nil {
		return nil, err
	}
	if c.log != nil && !c.log.Dirty() && bytes.Equal(raw, c.logRaw) {
		return c.log, nil
	}
	l, err := am.LoadLog(raw, logRetention(st))
	if err != nil {
		s.log.Warn("alerts: the notification log cannot be read; it starts empty", "cluster", cluster, "err", err)
		l, _ = am.LoadLog(nil, logRetention(st))
	}
	c.log, c.logRaw = l, raw
	return l, nil
}

// saveLog writes the notification log if it changed.
func (c *amCluster) saveLog(ctx context.Context, s *Service, cluster string) error {
	if c.log == nil || !c.log.Dirty() {
		return nil
	}
	raw, err := c.log.Snapshot()
	if err != nil {
		return err
	}
	if err := mutateRaw(ctx, s.o.Backend, clusterKey(cluster, keyNflog), func([]byte) ([]byte, error) {
		if len(raw) == 0 {
			return nil, nil
		}
		return raw, nil
	}); err != nil {
		return err
	}
	// Read it back as stored next time.
	c.log = nil
	return nil
}

// loadSilences reads the silences of cluster.
func (s *Service) loadSilences(ctx context.Context, cluster string) (*am.Silences, error) {
	raw, err := readRaw(ctx, s.o.Backend, clusterKey(cluster, keySilences))
	if err != nil {
		return nil, err
	}
	return am.LoadSilences(raw)
}

// changeSilences applies fn to the stored silences of cluster.
func (s *Service) changeSilences(ctx context.Context, cluster string, fn func(x *am.Silences) error) error {
	return mutateRaw(ctx, s.o.Backend, clusterKey(cluster, keySilences), func(old []byte) ([]byte, error) {
		x, err := am.LoadSilences(old)
		if err != nil {
			return nil, err
		}
		if err := fn(x); err != nil {
			return nil, err
		}
		raw, err := x.Snapshot()
		if err != nil {
			return nil, err
		}
		if len(raw) == 0 {
			return nil, nil
		}
		return raw, nil
	})
}

// muteSet answers which open conditions are muted at now.
type muteSet struct {
	sil *am.Silences
	now time.Time
	st  Settings
}

func (s *Service) mutesAt(ctx context.Context, cluster string, st Settings) *muteSet {
	x, err := s.loadSilences(ctx, cluster)
	if err != nil {
		s.log.Warn("alerts: cannot read the silences", "cluster", cluster, "err", err)
		return nil
	}
	return &muteSet{sil: x, now: s.now(), st: st}
}

func (m *muteSet) matching(ls model.LabelSet) []*silencepb.Silence {
	if m == nil {
		return nil
	}
	out, err := m.sil.Matching(ls, m.now)
	if err != nil {
		return nil
	}
	return out
}

// of says whether o is muted, and whether only until it is resolved.
func (m *muteSet) of(o *Open) (muted, untilResolved bool) {
	if m == nil {
		return false, false
	}
	for _, sil := range m.matching(labelsOf(o.Kind, o.Namespace, o.Name, o.Resource, m.st)) {
		muted = true
		if sil.Annotations[silenceUntilAnno] == "resolved" {
			untilResolved = true
		}
	}
	return muted, untilResolved
}

func (m *muteSet) alert(a *alert.Alert) bool { return len(m.matching(a.Labels)) > 0 }

// muteSilence is the silence of a mute of the object of key.
func muteSilence(key, by string, start, end time.Time, untilResolved bool) *silencepb.Silence {
	obj := objectFromKey(key)
	name, resource, _ := strings.Cut(obj.Name, "|")
	ms := []*silencepb.Matcher{
		am.Equal(am.LabelKind, obj.Kind),
		am.Equal(am.LabelName, name),
		am.Equal(am.LabelNamespace, obj.Namespace),
	}
	if resource != "" {
		if l := objectLabel(obj.Kind, obj.Namespace, resource); l != "" {
			ms = append(ms, am.Equal(l, name))
		}
	}
	sil := &silencepb.Silence{
		MatcherSets: []*silencepb.MatcherSet{{Matchers: ms}},
		StartsAt:    timestamppb.New(start),
		EndsAt:      timestamppb.New(end),
		CreatedBy:   by,
		Comment:     "Muted in k9w",
		Annotations: map[string]string{silenceKeyAnno: key},
	}
	if untilResolved {
		sil.Annotations[silenceUntilAnno] = "resolved"
	}
	return sil
}

// muteOfSilence is the mute a k9w silence stands for; ok is false for other silences.
func muteOfSilence(sil *silencepb.Silence) (key string, m Mute, ok bool) {
	key = sil.Annotations[silenceKeyAnno]
	if key == "" {
		return "", Mute{}, false
	}
	m = Mute{AlertObject: objectFromKey(key), By: sil.CreatedBy, At: sil.StartsAt.AsTime().UTC()}
	if sil.Annotations[silenceUntilAnno] != "resolved" {
		m.Until = sil.EndsAt.AsTime().UTC()
	}
	return key, m, true
}

// migrateMutes moves the mutes of schema 3 into silences, once: a mute
// already moved (same key, author and time) is not added again.
func (s *Service) migrateMutes(ctx context.Context, cluster string) error {
	rk := clusterKey(cluster, keyRuntime)
	rt, err := read[runtime](ctx, s.o.Backend, rk)
	if err != nil || len(rt.Mutes) == 0 {
		return err
	}
	now := s.now().UTC()
	if err := s.changeSilences(ctx, cluster, func(x *am.Silences) error {
		active, err := x.Active(now)
		if err != nil {
			return err
		}
		have := map[string]bool{}
		for _, sil := range active {
			if k, m, ok := muteOfSilence(sil); ok {
				have[k+"\x00"+m.By+"\x00"+m.At.String()] = true
			}
		}
		changed := false
		for k, m := range rt.Mutes {
			if !m.active(now) || have[k+"\x00"+m.By+"\x00"+m.At.UTC().String()] {
				continue
			}
			start := m.At
			if start.IsZero() || start.After(now) {
				start = now
			}
			end := m.Until
			if end.IsZero() {
				end = now.Add(untilResolvedFor)
			}
			if _, err := x.Add(muteSilence(k, m.By, start, end, m.Until.IsZero()), now); err != nil {
				return err
			}
			changed = true
		}
		if !changed {
			return errKeep
		}
		return nil
	}); err != nil {
		return err
	}
	return mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
		if len(rt.Mutes) == 0 {
			return errKeep
		}
		rt.Mutes = nil
		return nil
	})
}

// endResolvedMutes expires the mutes until resolved whose condition is no
// longer open.
func (s *Service) endResolvedMutes(ctx context.Context, cluster string, rt runtime) {
	err := s.changeSilences(ctx, cluster, func(x *am.Silences) error {
		now := s.now()
		active, err := x.Active(now)
		if err != nil {
			return err
		}
		changed := false
		for _, sil := range active {
			k, m, ok := muteOfSilence(sil)
			if !ok || !m.Until.IsZero() {
				continue
			}
			if o := rt.Open[k]; o != nil && !o.Resolved {
				continue
			}
			if err := x.Expire(sil.Id, now); err != nil {
				return err
			}
			changed = true
		}
		if !changed {
			return errKeep
		}
		return nil
	})
	if err != nil {
		s.log.Warn("alerts: cannot end the mutes of resolved alerts", "cluster", cluster, "err", err)
	}
}

// dropChannelLog forgets what the channels drop accepts (nil: every channel)
// were told about the alerts of cluster.
func (s *Service) dropChannelLog(ctx context.Context, cluster string, drop func(channelID string) bool) {
	c := s.amFor(cluster)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.log = nil
	err := mutateRaw(ctx, s.o.Backend, clusterKey(cluster, keyNflog), func(old []byte) ([]byte, error) {
		if len(old) == 0 {
			return nil, errKeep
		}
		if drop == nil {
			return nil, nil
		}
		l, err := am.LoadLog(old, time.Hour)
		if err != nil {
			return nil, nil
		}
		if err := l.Rewrite(func(e *nflogpb.Entry) bool { return !drop(e.Receiver.GetIntegration()) }); err != nil {
			return nil, err
		}
		if !l.Dirty() {
			return nil, errKeep
		}
		raw, err := l.Snapshot()
		if err != nil || len(raw) == 0 {
			return nil, err
		}
		return raw, nil
	})
	if err != nil {
		s.log.Warn("alerts: cannot clear the notification log", "cluster", cluster, "err", err)
	}
}
