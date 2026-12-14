package alerts

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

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
type Mute struct {
	AlertObject
	Until time.Time `json:"until,omitzero"`
	By    string    `json:"by"`
	At    time.Time `json:"at"`
}

func (m Mute) active(now time.Time) bool {
	return m.By != "" && (m.Until.IsZero() || now.Before(m.Until))
}

func (rt *runtime) pruneMutes(now time.Time) bool {
	n := len(rt.Mutes)
	maps.DeleteFunc(rt.Mutes, func(_ string, m Mute) bool { return !m.active(now) })
	return n != len(rt.Mutes)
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
		if objectFromKey(keys[0]).Kind == KindSecurity {
			return ErrMuteEvent
		}
	default:
		return ErrMuteDuration
	}
	return mutate(ctx, s.o.Backend, clusterKey(cluster, keyRuntime), func(rt *runtime) error {
		now := s.now().UTC()
		rt.pruneMutes(now)
		if rt.Mutes == nil {
			rt.Mutes = make(map[string]Mute)
		}
		m := Mute{By: by, At: now}
		if forTime > 0 {
			m.Until = now.Add(forTime)
		}
		kept := false
		for _, k := range keys {
			o := rt.Open[k]
			if (openOnly || forTime == 0) && (o == nil || o.Resolved) {
				continue
			}
			if _, ok := rt.Mutes[k]; !ok && len(rt.Mutes) >= maxMutes {
				return ErrMuteLimit
			}
			m.AlertObject = objectFromKey(k)
			rt.Mutes[k] = m
			kept = true
			if o != nil && (o.Resolved || o.Kind == KindSecurity) {
				delete(rt.Open, k)
			}
		}
		if !kept {
			return ErrMuteInactive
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
	return mutate(ctx, s.o.Backend, clusterKey(cid, keyRuntime), func(rt *runtime) error {
		key := obj.key()
		_, found := rt.Mutes[key]
		if !rt.pruneMutes(s.now()) && !found {
			return errKeep
		}
		delete(rt.Mutes, key)
		return nil
	})
}

func activeMutes(rt runtime, now time.Time) []Mute {
	out := make([]Mute, 0, len(rt.Mutes))
	for _, key := range slices.Sorted(maps.Keys(rt.Mutes)) {
		if m := rt.Mutes[key]; m.active(now) {
			out = append(out, m)
		}
	}
	return out
}

func openMuteTargets(rt runtime, now time.Time) []AlertObject {
	out := make([]AlertObject, 0, len(rt.Open))
	for _, key := range slices.Sorted(maps.Keys(rt.Open)) {
		o := rt.Open[key]
		if !o.Resolved && !rt.Mutes[key].active(now) {
			out = append(out, AlertObject{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name})
		}
	}
	return out
}

func (s *Service) Mutes(ctx context.Context, cluster string) ([]Mute, error) {
	cid, err := normCluster(cluster)
	if err != nil {
		return nil, err
	}
	rt, err := read[runtime](ctx, s.o.Backend, clusterKey(cid, keyRuntime))
	if err != nil {
		return nil, err
	}
	return activeMutes(rt, s.now()), nil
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
