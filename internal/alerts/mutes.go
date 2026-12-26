package alerts

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/audit"
)

const maxMutes = 200

var (
	ErrMuteDuration = errors.New("use 1h, 1d or until resolved")
	ErrMuteEvent    = errors.New("use 1h or 1d for one-time alerts")
	ErrMuteInactive = errors.New("this alert is no longer open")
	ErrMuteLimit    = errors.New("this cluster has reached its mute limit")
)

type AlertObject struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

func (obj AlertObject) key() string {
	return Finding{Kind: obj.Kind, Namespace: obj.Namespace, Name: obj.Name}.key()
}

func objectFromKey(key string) AlertObject {
	parts := strings.SplitN(key, "|", 3)
	if len(parts) != 3 {
		return AlertObject{}
	}
	return AlertObject{Kind: parts[0], Namespace: parts[1], Name: parts[2]}
}

func (obj AlertObject) Valid() bool {
	return obj.Name != "" && slices.Contains(Kinds, obj.Kind) && !strings.Contains(obj.Namespace, "|")
}

// Mute records who silenced an object. A zero Until lasts until resolution.
// Since schema 4 a mute is a silence of the cluster (matchers k9w_kind,
// k9w_name and namespace); Mute is how the API shows it.
type Mute struct {
	AlertObject
	Until time.Time `json:"until,omitzero"`
	By    string    `json:"by"`
	At    time.Time `json:"at"`
}

func (m Mute) active(now time.Time) bool {
	return m.By != "" && (m.Until.IsZero() || now.Before(m.Until))
}

// muteObjects applies a whole message at once. Callers must authorize every object first.
func (s *Service) muteObjects(ctx context.Context, cluster string, keys []string, duration, by string, openOnly bool) error {
	if len(keys) == 0 {
		return ErrMuteInactive
	}
	var forTime time.Duration
	switch duration {
	case "1h":
		forTime = time.Hour
	case "1d":
		forTime = 24 * time.Hour
	case "resolved":
		if oneTimeKind(objectFromKey(keys[0]).Kind) {
			return ErrMuteEvent
		}
	default:
		return ErrMuteDuration
	}
	if err := s.migrateMutes(ctx, cluster); err != nil {
		return err
	}
	rk := clusterKey(cluster, keyRuntime)
	rt, err := read[runtime](ctx, s.o.Backend, rk)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	var kept []string
	for _, k := range keys {
		o := rt.Open[k]
		if (openOnly || forTime == 0) && (o == nil || o.Resolved) {
			continue
		}
		kept = append(kept, k)
	}
	if len(kept) == 0 {
		return ErrMuteInactive
	}
	if err := s.changeSilences(ctx, cluster, func(x *am.Silences) error {
		active, err := x.Active(now)
		if err != nil {
			return err
		}
		have := map[string][]string{}
		for _, sil := range active {
			if k, _, ok := muteOfSilence(sil); ok {
				have[k] = append(have[k], sil.Id)
			}
		}
		n := len(have)
		for _, k := range kept {
			if len(have[k]) == 0 {
				n++
			}
		}
		if n > maxMutes {
			return ErrMuteLimit
		}
		end := now.Add(forTime)
		if forTime == 0 {
			end = now.Add(untilResolvedFor)
		}
		for _, k := range kept {
			// A new mute of an object replaces the one it had.
			for _, id := range have[k] {
				if err := x.Expire(id, now); err != nil {
					return err
				}
			}
			if _, err := x.Add(muteSilence(k, by, now, end, forTime == 0), now); err != nil {
				if errors.Is(err, am.ErrSilenceLimit) {
					return ErrMuteLimit
				}
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
		changed := false
		for _, k := range kept {
			if o := rt.Open[k]; o != nil && (o.Resolved || oneTimeKind(o.Kind)) {
				delete(rt.Open, k)
				changed = true
			}
		}
		if !changed {
			return errKeep
		}
		return nil
	})
}

func (s *Service) MuteOpen(ctx context.Context, cluster string, obj AlertObject, duration, by string) error {
	cid, err := normCluster(cluster)
	if err != nil {
		return err
	}
	return s.muteObjects(ctx, cid, []string{obj.key()}, duration, by, true)
}

func (s *Service) Unmute(ctx context.Context, cluster string, obj AlertObject) error {
	cid, err := normCluster(cluster)
	if err != nil {
		return err
	}
	if err := s.migrateMutes(ctx, cid); err != nil {
		return err
	}
	key := obj.key()
	return s.changeSilences(ctx, cid, func(x *am.Silences) error {
		now := s.now()
		active, err := x.Active(now)
		if err != nil {
			return err
		}
		changed := false
		for _, sil := range active {
			if k, _, ok := muteOfSilence(sil); ok && k == key {
				if err := x.Expire(sil.Id, now); err != nil {
					return err
				}
				changed = true
			}
		}
		if !changed {
			return errKeep
		}
		return nil
	})
}

// activeMutes lists the mutes active at now, by key, from the stored
// silences sil (upstream snapshot) and the mutes of schema 3 not moved yet.
func activeMutes(sil []byte, rt runtime, now time.Time) map[string]Mute {
	out := map[string]Mute{}
	for k, m := range rt.Mutes {
		if m.active(now) {
			out[k] = m
		}
	}
	x, err := am.LoadSilences(sil)
	if err != nil {
		return out
	}
	active, err := x.Active(now)
	if err != nil {
		return out
	}
	for _, s := range active {
		if k, m, ok := muteOfSilence(s); ok {
			out[k] = m
		}
	}
	return out
}

func sortedMutes(ms map[string]Mute) []Mute {
	out := make([]Mute, 0, len(ms))
	for _, key := range slices.Sorted(maps.Keys(ms)) {
		out = append(out, ms[key])
	}
	return out
}

func openMuteTargets(rt runtime, muted map[string]Mute) []AlertObject {
	out := make([]AlertObject, 0, len(rt.Open))
	for _, key := range slices.Sorted(maps.Keys(rt.Open)) {
		o := rt.Open[key]
		if _, m := muted[key]; !o.Resolved && !m {
			if o.Kind == KindSecurityFinding {
				out = append(out, objectFromKey(key))
			} else {
				out = append(out, AlertObject{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name})
			}
		}
	}
	return out
}

func (s *Service) Mutes(ctx context.Context, cluster string) ([]Mute, error) {
	cid, err := normCluster(cluster)
	if err != nil {
		return nil, err
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return nil, err
	}
	rt, err := decode[runtime](snap.Data, clusterKey(cid, keyRuntime))
	if err != nil {
		return nil, err
	}
	silRaw, err := s.readAM(ctx, clusterKey(cid, keySilences))
	if err != nil {
		return nil, err
	}
	return sortedMutes(activeMutes(silRaw, rt, s.now())), nil
}

func muteLabel(duration string) string {
	if duration == "resolved" {
		return "until resolved"
	}
	return duration
}

func (s *Service) chatMute(ctx context.Context, cluster string, d Delivery, duration string, acct AccountInfo, paired bool, channel string) (string, bool) {
	outcome, reason := audit.Denied, "unpaired"
	reply := "Pair your chat account in k9w Profile to mute alerts."
	switch {
	case !paired:
	case len(d.MuteKeys) == 0:
		reply, reason = "Reply to a recent firing or repeat alert to mute it.", "no_objects"
	case s.o.CanMute == nil || slices.ContainsFunc(d.MuteKeys, func(k string) bool {
		obj := objectFromKey(k)
		return !obj.Valid() || !s.o.CanMute(acct, cluster, obj.Namespace)
	}):
		reply, reason = "You do not have permission to mute these alerts.", "role"
	default:
		err := s.muteObjects(ctx, cluster, d.MuteKeys, duration, acct.Username, false)
		switch {
		case err == nil:
			outcome, reason = audit.Success, ""
			reply = "🔕 muted " + muteLabel(duration) + " by @" + acct.Username
		case errors.Is(err, ErrMuteInactive):
			reply, reason = err.Error(), "closed"
		case errors.Is(err, ErrMuteLimit):
			reply, reason = err.Error(), "limit"
		case errors.Is(err, ErrMuteDuration), errors.Is(err, ErrMuteEvent):
			reply, reason = err.Error(), "duration"
		default:
			outcome, reason = audit.Failure, "store"
			reply = "Could not save the mute. Try again."
			s.log.Warn("alerts: cannot mute", "cluster", cluster, "err", err)
		}
	}
	user := acct.Username
	if user == "" {
		user = channel
	}
	detail := fmt.Sprintf("cluster=%s channel=%s delivery=%s duration=%s objects=%d", cluster, channel, d.ID, auditName(duration), len(d.MuteKeys))
	if reason != "" {
		detail += " reason=" + reason
	}
	if len(d.MuteKeys) > 0 {
		obj := objectFromKey(d.MuteKeys[0])
		detail += " first=" + obj.Kind + "/" + auditName(obj.Namespace) + "/" + auditName(obj.Name)
	}
	s.o.Audit.Record(audit.Event{
		Time: s.now(), User: user, Action: audit.AlertMute, Resource: "alerts", Name: cluster, Outcome: outcome,
		Detail: clipRunes(detail, 160),
	})
	return reply, outcome == audit.Success
}
