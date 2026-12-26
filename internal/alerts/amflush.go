package alerts

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/config"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

// A flush of the leader, per cluster and tick: the alerts go into the
// engine, the routing tree puts them into aggregation groups, and each group
// flushes as Alertmanager's dispatcher does it: group_wait after the group
// is made, then every group_interval. At a flush, inhibition, silences and
// the route's time intervals mute alerts; each channel of the group's
// receiver is told the alerts it has not been told (firing), those resolved
// since (resolved) and, once repeat_interval passed since it was last told
// about the group, the ones still firing (repeat). k9w's limit of messages
// per hour holds back what does not fit; a held or failed message makes its
// group flush again at the next tick. Webhooks of the receiver get the
// group as Alertmanager sends it.

// planned is one alert in a flush: an open condition of k9w or an external alert.
type planned struct {
	o *Open // nil: external
	a *alert.Alert
}

// webhookTargetID names the i-th webhook of a receiver in the notification log.
func webhookTargetID(receiver string, i int) string {
	return "webhook:" + receiver + ":" + strconv.Itoa(i)
}

// hookJob is one webhook notification of a group.
type hookJob struct {
	id, receiver, group string
	idx                 int
	labels              model.LabelSet
	alerts              []*alert.Alert
}

// flushState is the engine state of one flush.
type flushState struct {
	c       *amCluster
	eng     *am.Engine
	log     *am.Log
	mutes   *muteSet
	conf    amConf
	targets []deliveryTarget
	sources []*alert.Alert
	// alerts by key, of the last plan.
	alerts map[string]planned
	// next holds the groups' next flush after this one.
	next    map[string]time.Time
	flushed map[string]bool
	hooks   []hookJob
	hist    []am.Record
	// quiet: a resolution was recorded for a target that gets no message of it.
	quiet bool
}

// targetsFor are the chat targets of receiver: every target with the
// generated configuration, else the channels bound to it. Targets on behalf
// of another cluster (cluster unreachable) go with every receiver.
func (fs *flushState) targetsFor(receiver string) []deliveryTarget {
	if !fs.conf.stored() {
		return fs.targets
	}
	ids := fs.conf.bindings[receiver].Channels
	var out []deliveryTarget
	for _, t := range fs.targets {
		if t.forCluster != "" || slices.Contains(ids, t.id) {
			out = append(out, t)
		}
	}
	return out
}

// toldOf is what target was told about p in a group. With the generated
// configuration, a target with no record of an alert that was sent
// elsewhere joined later: it counts as told, so it gets the next reminder
// but not a resolution of what it never saw.
func (fs *flushState) toldOf(groupKey, receiver string, p planned, tid string) am.Told {
	if t, ok := fs.log.Get(groupKey, am.Receiver(receiver, tid), p.a.Fingerprint()); ok {
		return t
	}
	if !fs.conf.stored() && p.o != nil && !p.o.Sent.IsZero() {
		return am.Told{Sent: p.o.Sent, Resolved: p.o.Resolved}
	}
	return am.Told{}
}

func targetApplies(tgt deliveryTarget, p planned) bool {
	if tgt.forCluster == "" {
		return true
	}
	return p.o != nil && p.o.Kind == KindClusterUnreachable && p.o.Name == tgt.forCluster
}

// openState prepares the engine of cluster for a flush. The caller holds c.mu.
func (s *Service) openState(ctx context.Context, cluster string, st Settings, data map[string][]byte, targets []deliveryTarget) (*flushState, error) {
	c := s.amFor(cluster)
	conf := s.amConfigFor(ctx, cluster, st)
	eng := c.engine(conf)
	log, err := c.loadLog(ctx, s, cluster, conf)
	if err != nil {
		return nil, err
	}
	return &flushState{
		c: c, eng: eng, log: log, mutes: s.mutesAt(ctx, cluster, st), conf: conf, targets: targets,
		sources: s.inhibitSources(data, cluster), next: map[string]time.Time{}, flushed: map[string]bool{},
	}, nil
}

// external returns the alerts of the external source for cluster.
func (s *Service) external(ctx context.Context, cluster string) []*alert.Alert {
	if s.o.External == nil {
		return nil
	}
	out, err := s.o.External.Snapshot(ctx, cluster)
	if err != nil {
		s.log.Warn("alerts: cannot read the external alerts", "cluster", cluster, "err", err)
		return nil
	}
	return out
}

func (s *Service) due(cluster string, rt *runtime, st Settings) []message {
	return s.dueForTargets(cluster, rt, st, []string{ChannelTelegram})
}

// dueForTargets is plan for targets known by ID only, with the stored state.
// It does not move the groups' timers.
func (s *Service) dueForTargets(cluster string, rt *runtime, st Settings, targetIDs []string) []message {
	targets := make([]deliveryTarget, len(targetIDs))
	for i, id := range targetIDs {
		targets[i] = deliveryTarget{id: id}
	}
	ctx := context.Background()
	c := s.amFor(cluster)
	c.mu.Lock()
	defer c.mu.Unlock()
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return nil
	}
	fs, err := s.openState(ctx, cluster, st, snap.Data, targets)
	if err != nil {
		return nil
	}
	return s.plan(ctx, cluster, rt, st, fs, nil)
}

// alertKind is the k9w rule of a planned alert, or kindExternal.
func (p planned) kind() string {
	if p.o == nil {
		return kindExternal
	}
	return p.o.Kind
}

// plan puts the alerts of cluster into its engine, routes them and groups
// what must be told now, per aggregation group that flushes now and target
// of its receiver.
func (s *Service) plan(ctx context.Context, cluster string, rt *runtime, st Settings, fs *flushState, ext []*alert.Alert) []message {
	now := s.now()
	endsIn := 3 * s.o.CheckEvery
	byFP := map[model.Fingerprint]string{}
	keyed := map[string]planned{}
	var all []*alert.Alert
	for k, o := range rt.Open {
		// A rule switched off says nothing more, not even before the next check
		// removes its open alerts.
		if o.Kind != KindSecurity && (!st.Rules[o.Kind].Enabled || !st.Rules[o.Kind].matches(o.Namespace)) {
			continue
		}
		a := alertOf(o, st, now, endsIn)
		if o.Kind == KindSecurityFinding {
			a.GeneratorURL = s.pageFor(cluster, pathSecurityCheck)
		}
		byFP[a.Fingerprint()] = k
		keyed[k] = planned{o: o, a: a}
		all = append(all, a)
	}
	for _, a := range ext {
		if _, dup := byFP[a.Fingerprint()]; dup {
			continue
		}
		k := externalKey(a.Fingerprint())
		byFP[a.Fingerprint()] = k
		keyed[k] = planned{a: a}
		all = append(all, a)
	}
	fs.eng.Sync(all, fs.sources)
	fs.alerts = keyed
	in := fs.eng.Inhibition(now)
	sil := fs.mutes.silencer()
	cfg := fs.conf.cfg

	type group struct {
		order    int
		name     string
		gk, rcv  string
		labels   model.LabelSet
		seenKeys map[string]bool
		keys     []string
		byTarget map[string][]string
		tmpl     *am.TemplateOverride
	}
	groups := map[[2]string]*group{}
	add := func(g am.Group, order int, name, state, key, targetID string) {
		gr := groups[[2]string{g.Key, state}]
		if gr == nil {
			gr = &group{order: order, name: name, gk: g.Key, rcv: g.Opts.Receiver, labels: g.Labels, seenKeys: map[string]bool{}, byTarget: map[string][]string{}}
			if b, ok := fs.conf.bindings[g.Opts.Receiver]; ok && fs.conf.stored() {
				gr.tmpl = b.Template
			}
			groups[[2]string{g.Key, state}] = gr
		}
		if order < gr.order {
			gr.order = order
		}
		if !gr.seenKeys[key] {
			gr.seenKeys[key] = true
			gr.keys = append(gr.keys, key)
		}
		gr.byTarget[targetID] = append(gr.byTarget[targetID], key)
	}
	seenFP := map[model.Fingerprint]bool{}
	for _, g := range fs.eng.Groups() {
		left, muted := fs.eng.Filter(g, in, sil)
		for _, a := range g.Alerts {
			if fp := a.Fingerprint(); !seenFP[fp] {
				seenFP[fp] = true
				fs.observe(a, muted[fp], now)
			}
		}
		// Until a group first flushes, an alert that started more than
		// group_wait ago flushes it at once, as upstream's dispatcher does.
		// k9w's own alerts start when a check first saw them.
		next, known := fs.c.next[g.Key]
		if !fs.c.flushed[g.Key] {
			start := now
			for _, a := range g.Alerts {
				t := a.StartsAt
				if p := keyed[byFP[a.Fingerprint()]]; p.o != nil {
					t = p.o.FirstSeen
				}
				if !t.IsZero() && t.Before(start) {
					start = t
				}
			}
			if w := start.Add(g.Opts.GroupWait); !known || w.Before(next) {
				next = w
			}
		}
		fs.next[g.Key] = next
		if now.Before(next) {
			continue
		}
		fs.next[g.Key] = now.Add(g.Opts.GroupInterval)
		fs.flushed[g.Key] = true
		if am.TimeMuted(cfg, g.Opts, now) {
			continue
		}
		rcv := g.Opts.Receiver
		name := string(g.Labels[am.LabelAlertname])
		for _, tgt := range fs.targetsFor(rcv) {
			// The group repeats once repeat_interval passed since the target
			// was last told about it.
			var last time.Time
			for _, a := range left {
				if t := fs.toldOf(g.Key, rcv, keyed[byFP[a.Fingerprint()]], tgt.id); t.Sent.After(last) {
					last = t.Sent
				}
			}
			repeat := !last.IsZero() && now.Sub(last) >= g.Opts.RepeatInterval
			for _, a := range left {
				k := byFP[a.Fingerprint()]
				p := keyed[k]
				if !targetApplies(tgt, p) {
					continue
				}
				kind := p.kind()
				order := len(Kinds)
				if i := slices.Index(Kinds, kind); i >= 0 {
					order = i
				}
				t := fs.toldOf(g.Key, rcv, p, tgt.id)
				if t.Fails >= maxDeliveryRetries {
					continue
				}
				switch {
				case a.ResolvedAt(now):
					// A resolution goes only to who got the alert.
					switch {
					case t.Resolved || t.Sent.IsZero():
					case tgt.noResolved:
						// Recorded as told without a message, so the alert ends
						// here as it does for a target that was told.
						t.Resolved = true
						if err := fs.log.Set(g.Key, am.Receiver(rcv, tgt.id), a.Fingerprint(), t, now); err != nil {
							s.log.Warn("alerts: cannot record a resolution", "cluster", cluster, "err", err)
						}
						fs.quiet = true
					default:
						add(g, order, name, "resolved", k, tgt.id)
					}
				case t.Sent.IsZero():
					add(g, order, name, "firing", k, tgt.id)
				case !oneTimeKind(kind) && repeat:
					add(g, order, name, "repeat", k, tgt.id)
				}
			}
		}
		fs.planHooks(g, left, keyed, byFP, now)
	}
	// Forget the history state of alerts that are gone.
	for fp := range fs.c.last {
		if !seenFP[fp] {
			delete(fs.c.last, fp)
		}
	}
	type groupKey struct {
		key   [2]string
		group *group
	}
	var ordered []groupKey
	for key, g := range groups {
		ordered = append(ordered, groupKey{key, g})
	}
	stateOrder := map[string]int{"firing": 0, "repeat": 1, "resolved": 2}
	slices.SortFunc(ordered, func(a, b groupKey) int {
		if a.group.order != b.group.order {
			return a.group.order - b.group.order
		}
		if c := strings.Compare(a.key[0], b.key[0]); c != 0 {
			return c
		}
		return stateOrder[a.key[1]] - stateOrder[b.key[1]]
	})
	info := s.clusterInfo(cluster)
	var out []message
	for _, og := range ordered {
		g, state := og.group, og.key[1]
		slices.Sort(g.keys)
		for tid := range g.byTarget {
			slices.Sort(g.byTarget[tid])
		}
		m := message{
			id: randomText(8), cluster: cluster, displayName: info.DisplayName, state: state, keys: g.keys, byTarget: g.byTarget,
			base: s.linkFor(cluster), publicURL: s.o.PublicURL, group: g.gk, receiver: g.rcv, groupLabels: g.labels, tmpl: g.tmpl,
		}
		for _, k := range g.keys {
			p := keyed[k]
			m.alerts = append(m.alerts, p.a)
			if p.o == nil {
				m.kind, m.alertname = kindExternal, g.name
				it := alertItem{ext: p.a, target: externalTarget(p.a)}
				line := it.target
				if d := string(p.a.Annotations[am.AnnotationDescription]); d != "" && state != "resolved" {
					it.detail = d
					line += ": " + d
				}
				m.items = append(m.items, it)
				m.lines = append(m.lines, clipRunes(line, 300))
				continue
			}
			o := p.o
			m.kind = o.Kind
			target := o.Name
			if o.Namespace != "" {
				target = o.Namespace + "/" + o.Name
			}
			if o.Resource != "" {
				target += " (" + strings.TrimSuffix(o.Resource, "s") + ")"
			}
			detail := ""
			line := target
			if o.Detail != "" && state != "resolved" {
				detail = o.Detail
				line += ": " + o.Detail
			}
			m.items = append(m.items, alertItem{target: target, detail: detail, ns: o.Namespace, name: o.Name, resource: o.Resource})
			m.lines = append(m.lines, line)
		}
		out = append(out, m)
	}
	return out
}

// planHooks plans the webhook notifications of a flushing group: the whole
// group, when a webhook has not been told an alert, a resolution (with
// send_resolved), or its repeat_interval has passed.
func (fs *flushState) planHooks(g am.Group, left []*alert.Alert, keyed map[string]planned, byFP map[model.Fingerprint]string, now time.Time) {
	rc := receiverConfig(fs.conf.cfg, g.Opts.Receiver)
	if rc == nil {
		return
	}
	for i, wc := range rc.WebhookConfigs {
		tid := webhookTargetID(rc.Name, i)
		need := false
		var last time.Time
		var send []*alert.Alert
		for _, a := range left {
			p := keyed[byFP[a.Fingerprint()]]
			t := fs.toldOf(g.Key, rc.Name, p, tid)
			if t.Sent.After(last) {
				last = t.Sent
			}
			if t.Fails >= maxDeliveryRetries {
				continue
			}
			if a.ResolvedAt(now) {
				if t.Sent.IsZero() || t.Resolved || !wc.SendResolved() {
					continue
				}
				need = true
			} else if t.Sent.IsZero() {
				need = true
			}
			send = append(send, a)
		}
		if !last.IsZero() && now.Sub(last) >= g.Opts.RepeatInterval {
			need = need || slices.ContainsFunc(send, func(a *alert.Alert) bool {
				return !oneTimeKind(keyed[byFP[a.Fingerprint()]].kind()) && !a.ResolvedAt(now)
			})
		}
		if need && len(send) > 0 {
			fs.hooks = append(fs.hooks, hookJob{id: tid, receiver: rc.Name, group: g.Key, idx: i, labels: g.Labels, alerts: send})
		}
	}
}

func receiverConfig(cfg *config.Config, name string) *config.Receiver {
	for i := range cfg.Receivers {
		if cfg.Receivers[i].Name == name {
			return &cfg.Receivers[i]
		}
	}
	return nil
}

// observe records a change of an alert's state in the history.
func (fs *flushState) observe(a *alert.Alert, m am.Muted, now time.Time) {
	state := am.EventFired
	switch {
	case a.ResolvedAt(now):
		state = am.EventResolved
	case len(m.InhibitedBy) > 0:
		state = am.EventInhibited
	case len(m.SilencedBy) > 0:
		state = am.EventSilenced
	}
	fp := a.Fingerprint()
	if fs.c.last[fp] == state {
		return
	}
	fs.c.last[fp] = state
	fs.hist = append(fs.hist, am.Record{
		At: now, Fingerprint: fp.String(), Alertname: string(a.Labels[am.LabelAlertname]), Labels: historyLabels(a.Labels),
		Event: state, SilencedBy: m.SilencedBy, InhibitedBy: m.InhibitedBy,
	})
}

func historyLabels(ls model.LabelSet) map[string]string {
	out := make(map[string]string, len(ls))
	for k, v := range ls {
		out[string(k)] = clipRunes(string(v), 200)
	}
	return out
}

// sent records a notification of alerts to a channel in the history.
func (fs *flushState) sent(alerts []*alert.Alert, receiver, channel string, err error, now time.Time) {
	for _, a := range alerts {
		r := am.Record{At: now, Fingerprint: a.Fingerprint().String(), Alertname: string(a.Labels[am.LabelAlertname]), Event: am.EventSent, Receiver: receiver, Channel: channel}
		if err != nil {
			r.Event, r.Error = am.EventFailed, clipRunes(err.Error(), 200)
		}
		fs.hist = append(fs.hist, r)
	}
}

// loadHistoryState reads the last state of each alert from the stored
// history once, so a new leader does not record the same state again.
func (s *Service) loadHistoryState(ctx context.Context, cluster string, c *amCluster) {
	if c.histLoaded {
		return
	}
	raw, err := s.readAM(ctx, clusterKey(cluster, keyAMHistory))
	if err != nil {
		return
	}
	c.histLoaded = true
	rs, _ := am.DecodeHistory(raw)
	for _, r := range rs {
		switch r.Event {
		case am.EventFired, am.EventResolved, am.EventSilenced, am.EventInhibited:
			if fp, err := model.ParseFingerprint(r.Fingerprint); err == nil {
				c.last[fp] = r.Event
			}
		}
	}
}

// saveHistory appends the records of a flush.
func (s *Service) saveHistory(ctx context.Context, cluster string, add []am.Record) {
	if len(add) == 0 {
		return
	}
	err := s.mutateAM(ctx, clusterKey(cluster, keyAMHistory), func(old []byte) ([]byte, error) {
		return am.AppendHistory(old, add, s.now())
	})
	if err != nil {
		s.log.Warn("alerts: cannot store the alert history", "cluster", cluster, "err", err)
	}
}

// doneEverywhere says whether every target of every group of p has been
// told (the resolution, when resolvedPhase) or has given up.
func (fs *flushState) doneEverywhere(p planned, resolvedPhase bool) bool {
	for _, r := range fs.eng.Routes(p.a.Labels) {
		pending := func(id string) bool {
			t := fs.toldOf(r.GroupKey, r.Opts.Receiver, p, id)
			if t.Fails >= maxDeliveryRetries {
				return false
			}
			if resolvedPhase {
				return !t.Sent.IsZero() && !t.Resolved
			}
			return t.Sent.IsZero()
		}
		for _, tgt := range fs.targetsFor(r.Opts.Receiver) {
			if targetApplies(tgt, p) && pending(tgt.id) {
				return false
			}
		}
		if rc := receiverConfig(fs.conf.cfg, r.Opts.Receiver); rc != nil {
			for i, wc := range rc.WebhookConfigs {
				if (!resolvedPhase || wc.SendResolved()) && pending(webhookTargetID(rc.Name, i)) {
					return false
				}
			}
		}
	}
	return true
}

// migrateDeliveryState moves the per-channel state of schema 3 (Open.Channels,
// and Open.Sent of alerts from before per-channel state) into the
// notification log, so that nothing already told is told again.
func (s *Service) migrateDeliveryState(ctx context.Context, cluster string, st Settings, fs *flushState) {
	rk := clusterKey(cluster, keyRuntime)
	rt, err := read[runtime](ctx, s.o.Backend, rk)
	if err != nil {
		return
	}
	need := rt.AM == 0
	for _, o := range rt.Open {
		if o.Channels != nil {
			need = true
		}
	}
	if !need {
		return
	}
	now := s.now()
	var seeds []am.SeedEntry
	for _, o := range rt.Open {
		fp := builtinFP(o, st)
		p := planned{o: o}
		for _, r := range fs.eng.Routes(labelsOfOpen(o, st)) {
			switch {
			case o.Channels != nil:
				for id, oc := range o.Channels {
					if oc == nil {
						continue
					}
					seeds = append(seeds, am.SeedEntry{GroupKey: r.GroupKey, Receiver: am.Receiver(r.Opts.Receiver, id), FP: fp, Told: am.Told{Sent: oc.Sent, Resolved: oc.Resolved, Fails: oc.Fails}})
				}
			case !o.Sent.IsZero() && rt.AM == 0:
				// Before per-channel state, Sent meant every channel had it and
				// none had the resolution yet.
				for _, tgt := range fs.targetsFor(r.Opts.Receiver) {
					if targetApplies(tgt, p) {
						seeds = append(seeds, am.SeedEntry{GroupKey: r.GroupKey, Receiver: am.Receiver(r.Opts.Receiver, tgt.id), FP: fp, Told: am.Told{Sent: o.Sent}})
					}
				}
			}
		}
	}
	if err := fs.log.Seed(seeds, now); err != nil {
		s.log.Warn("alerts: cannot move the delivery state", "cluster", cluster, "err", err)
		return
	}
	if err := fs.c.saveLog(ctx, s, cluster); err != nil {
		s.log.Warn("alerts: cannot store the notification log", "cluster", cluster, "err", err)
		return
	}
	if l, err := fs.c.loadLog(ctx, s, cluster, fs.conf); err == nil {
		fs.log = l
	}
	_ = mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
		for _, o := range rt.Open {
			o.Channels = nil
		}
		rt.AM = 1
		return nil
	})
}

// resetTold forgets what each channel was told of the resolution and of
// failures of o, when it fires again or is resolved.
func (s *Service) resetTold(fs *flushState, o *Open, st Settings, now time.Time) {
	ls := labelsOfOpen(o, st)
	fp := ls.Fingerprint()
	for _, r := range fs.eng.Routes(ls) {
		ids := []string{}
		for _, t := range fs.targetsFor(r.Opts.Receiver) {
			ids = append(ids, t.id)
		}
		if rc := receiverConfig(fs.conf.cfg, r.Opts.Receiver); rc != nil {
			for i := range rc.WebhookConfigs {
				ids = append(ids, webhookTargetID(rc.Name, i))
			}
		}
		for _, id := range ids {
			rv := am.Receiver(r.Opts.Receiver, id)
			if t, ok := fs.log.Get(r.GroupKey, rv, fp); ok && (t.Resolved || t.Fails > 0) {
				t.Resolved, t.Fails = false, 0
				if err := fs.log.Set(r.GroupKey, rv, fp, t, now); err != nil {
					s.log.Warn("alerts: cannot record a delivery", "err", err)
				}
			}
		}
	}
}

// flush takes the events other replicas left for cluster, then sends what is
// due within cluster's hourly limit across every enabled alert channel.
// fallbackChat is used only by internal unit tests that invoke flush directly without linking.
func (s *Service) flush(ctx context.Context, cluster string, st Settings, fallbackChat int64) {
	snap, err := s.loadSnap(ctx)
	if err != nil {
		s.log.Warn("alerts: cannot read channels for delivery", "cluster", cluster, "err", err)
		return
	}
	targets, err := s.deliveryTargetsFromData(ctx, snap.Data, cluster, st, fallbackChat)
	if err != nil {
		s.log.Warn("alerts: cannot read channels for delivery", "cluster", cluster, "err", err)
		return
	}
	if isPrimaryCluster(cluster) && st.Rules[KindClusterUnreachable].Enabled {
		targets = append(targets, s.secondaryUnreachableTargets(ctx, snap.Data, targets)...)
	}
	if err := s.migrateMutes(ctx, cluster); err != nil {
		s.log.Warn("alerts: cannot move the mutes into silences", "cluster", cluster, "err", err)
	}

	c := s.amFor(cluster)
	c.mu.Lock()
	defer c.mu.Unlock()
	fs, err := s.openState(ctx, cluster, st, snap.Data, targets)
	if err != nil {
		s.log.Warn("alerts: cannot start the alert engine", "cluster", cluster, "err", err)
		return
	}
	s.loadHistoryState(ctx, cluster, c)
	defer func() { s.saveHistory(context.WithoutCancel(ctx), cluster, fs.hist) }()
	s.migrateDeliveryState(ctx, cluster, st, fs)
	ext := s.external(ctx, cluster)
	s.trackSource(ctx, cluster, ext)
	hooks := hasWebhooks(fs.conf.cfg)
	hasTargets := len(targets) > 0 || hooks

	var due []message
	rk := clusterKey(cluster, keyRuntime)
	err = mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
		due, fs.hooks, fs.hist, fs.quiet = nil, nil, nil, false
		changed := s.takeInbox(rt, st, fs.mutes)
		if !hasTargets {
			if !changed {
				return errKeep
			}
			return nil
		}
		now := s.now()
		rt.Sent = slices.DeleteFunc(rt.Sent, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
		for _, o := range rt.Open {
			if o.Reset {
				s.resetTold(fs, o, st, now)
				o.Reset, changed = false, true
			}
		}
		all := s.plan(ctx, cluster, rt, st, fs, ext)
		// A webhook with send_resolved off, or a chat target that gets no
		// resolved messages, has no job to retire its alert. Drop it once no
		// other destination needs a resolution.
		if hooks || fs.quiet {
			for k, p := range fs.alerts {
				if p.o != nil && p.o.Resolved && fs.doneEverywhere(p, true) {
					delete(rt.Open, k)
					changed = true
				}
			}
		}
		// What the channels were told lived inside an open alert before the
		// engine: a condition removed without a resolution (muted, gone
		// before anyone was told, its rule switched off) starts afresh.
		live := map[model.Fingerprint]bool{}
		for _, o := range rt.Open {
			live[builtinFP(o, st)] = true
		}
		for _, a := range ext {
			live[a.Fingerprint()] = true
		}
		if err := fs.log.Prune(func(fp model.Fingerprint) bool { return live[fp] }, now); err != nil {
			s.log.Warn("alerts: cannot prune the notification log", "cluster", cluster, "err", err)
		}
		room := max(st.MaxPerHour-len(rt.Sent), 0)
		if len(all) > room {
			// Said once, not at every tick: until something is sent again.
			if n := len(rt.Deliveries); n == 0 || rt.Deliveries[n-1].Result != "held" {
				s.logDelivery(rt, all[room].delivery("held", "the group's limit of messages per hour is reached"))
				changed = true
			}
			// A held group flushes again at the next tick.
			for _, m := range all[room:] {
				fs.next[m.group] = now
			}
			all = all[:room]
		}
		due = all
		if !changed {
			return errKeep
		}
		return nil
	})
	if err != nil {
		s.log.Warn("alerts: cannot read what is due", "cluster", cluster, "err", err)
		return
	}
	// The groups' timers move only once the plan is kept.
	for k := range c.next {
		if _, ok := fs.next[k]; !ok {
			delete(c.next, k)
		}
	}
	for k, t := range fs.next {
		c.next[k] = t
	}
	for k := range c.flushed {
		if _, ok := fs.next[k]; !ok {
			delete(c.flushed, k)
		}
	}
	for k := range fs.flushed {
		c.flushed[k] = true
	}
	defer func() {
		if err := fs.c.saveLog(context.WithoutCancel(ctx), s, cluster); err != nil {
			s.log.Warn("alerts: cannot store the notification log", "cluster", cluster, "err", err)
		}
	}()
	s.sendHooks(ctx, cluster, fs)
	if len(due) == 0 || len(targets) == 0 {
		return
	}
	s.deliver(ctx, cluster, st, fs, due)
}

func hasWebhooks(cfg *config.Config) bool {
	for _, r := range cfg.Receivers {
		if len(r.WebhookConfigs) > 0 {
			return true
		}
	}
	return false
}

// chatAttempt is one message to one chat target.
type chatAttempt struct {
	tgt      deliveryTarget
	tKeys    []string
	msg      message
	postID   string
	muteKeys []string
	err      error
	tmplErr  error
}

// deliver sends the chat messages that are due.
func (s *Service) deliver(ctx context.Context, cluster string, st Settings, fs *flushState, due []message) {
	rk := clusterKey(cluster, keyRuntime)
	timeout := s.sendTimeout()
	targets := fs.targets
	deadTargets := map[string]bool{}
	for _, m := range due {
		// A chat or web action may have muted an object since this batch was planned.
		current, err := read[runtime](ctx, s.o.Backend, rk)
		if err != nil {
			s.log.Warn("alerts: cannot recheck pending delivery", "cluster", cluster, "err", err)
			return
		}
		mutes := s.mutesAt(ctx, cluster, st)
		var active []chatAttempt
		var skipped []deliveryTarget
		for _, tgt := range targets {
			tKeys := slices.DeleteFunc(slices.Clone(m.byTarget[tgt.id]), func(key string) bool {
				p := fs.alerts[key]
				return p.a == nil || (p.o != nil && current.Open[key] == nil) || mutes.alert(p.a)
			})
			if len(tKeys) == 0 {
				continue
			}
			if deadTargets[tgt.id] {
				skipped = append(skipped, tgt)
				continue
			}
			did := m.id
			if len(active) > 0 {
				did = randomText(8)
			}
			msg := m.subset(did, tKeys)
			if tgt.forCluster != "" {
				cinfo := s.clusterInfo(tgt.forCluster)
				msg.cluster = tgt.forCluster
				msg.displayName = cinfo.DisplayName
				msg.base = s.linkFor(tgt.forCluster)
			}
			active = append(active, chatAttempt{tgt: tgt, tKeys: tKeys, msg: msg})
		}
		// A target skipped after a failure gets a record of its own, so a
		// success elsewhere does not count for it.
		markSkipped := func() {
			for _, tgt := range skipped {
				for _, k := range m.byTarget[tgt.id] {
					p := fs.alerts[k]
					if p.a == nil {
						continue
					}
					r := am.Receiver(m.receiver, tgt.id)
					if _, ok := fs.log.Get(m.group, r, p.a.Fingerprint()); !ok {
						_ = fs.log.Set(m.group, r, p.a.Fingerprint(), am.Told{}, s.now())
					}
				}
			}
		}
		if len(active) == 0 {
			markSkipped()
			if len(deadTargets) == len(targets) {
				return
			}
			continue
		}

		var wg sync.WaitGroup
		for i := range active {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				att := &active[idx]
				var buttons []button
				if att.tgt.forCluster == "" && !att.tgt.sendOnly && att.msg.kind != KindSecurityFinding && att.msg.state != "resolved" && st.Chat && s.aiOnFor(cluster) {
					buttons = append(buttons, button{Text: "Ask AI", Data: "ask:" + att.msg.id})
				}
				if u := s.pageFor(cluster, att.msg.path()); u != "" && att.msg.kind != kindExternal {
					buttons = append(buttons, button{Text: "Open in k9w", URL: u})
				}
				if att.tgt.forCluster == "" && !att.tgt.sendOnly && att.msg.state != "resolved" && att.msg.kind != kindExternal {
					att.muteKeys = att.msg.keys
					buttons = append(buttons, muteButtons(att.msg.id, att.msg.kind)...)
				}
				text := att.msg.html()
				if att.msg.tmpl != nil {
					custom, terr := s.renderCustom(att.msg, att.tgt.m.Kind())
					if terr == nil {
						text = custom
					}
					att.tmplErr = terr
				}
				sctx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				pid, sendErr := att.tgt.m.Send(sctx, att.tgt.chatID, att.tgt.m.FromHTML(text), "", buttons)
				att.postID = pid
				att.err = sendErr
			}(i)
		}
		wg.Wait()
		if ctx.Err() != nil {
			return
		}

		anySent := false
		for _, att := range active {
			if att.err != nil {
				deadTargets[att.tgt.id] = true
				// The group flushes again at the next tick.
				fs.c.next[m.group] = s.now()
				if att.tgt.m.Kind() == ChannelTelegram {
					s.log.Warn("alerts: cannot send to Telegram", "cluster", cluster, "channelId", att.tgt.id, "channel", att.tgt.name, "err", att.err)
				} else {
					s.log.Warn("alerts: cannot send to Mattermost", "cluster", cluster, "channelId", att.tgt.id, "channel", att.tgt.name, "err", att.err)
				}
				continue
			}
			anySent = true
		}

		// What each target was told, in the notification log.
		now := s.now()
		markSkipped()
		for _, att := range active {
			r := am.Receiver(m.receiver, att.tgt.id)
			var told []*alert.Alert
			for _, k := range att.tKeys {
				p := fs.alerts[k]
				if p.a == nil {
					continue
				}
				told = append(told, p.a)
				t := fs.toldOf(m.group, m.receiver, p, att.tgt.id)
				switch {
				case att.err != nil:
					if t.Fails >= maxDeliveryRetries {
						continue
					}
					t.Fails++
				case m.state == "resolved":
					t.Fails, t.Resolved = 0, true
				default:
					t.Fails, t.Sent, t.Resolved = 0, now, false
				}
				if err := fs.log.Set(m.group, r, p.a.Fingerprint(), t, now); err != nil {
					s.log.Warn("alerts: cannot record a delivery", "cluster", cluster, "err", err)
				}
			}
			fs.sent(told, m.receiver, att.tgt.name, att.err, now)
		}

		var gone []planned
		serr := mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
			gone = nil
			now := s.now()
			mutated := false
			if anySent {
				rt.Sent = append(rt.Sent, now)
				mutated = true
			}
			for _, att := range active {
				if att.msg.tmpl != nil {
					if setTemplateError(rt, m.receiver, att.tmplErr) {
						mutated = true
					}
				}
				if att.err != nil {
					errMsg := att.err.Error()
					// The same failure on the same channel/alert at every tick is one line of the log.
					if att.tgt.forCluster == "" && !isDupChannelFailure(rt, att.tgt.id, att.msg.kind, att.msg.state, errMsg) {
						s.logDelivery(rt, att.msg.deliveryFor(att.tgt.id, att.tgt.name, att.tgt.m.Kind(), "failed", errMsg))
						mutated = true
					}
					continue
				}
				if att.tgt.forCluster == "" {
					d := att.msg.deliveryFor(att.tgt.id, att.tgt.name, att.tgt.m.Kind(), "sent", "")
					d.MuteKeys = att.muteKeys
					if len(d.MuteKeys) > 0 && att.tgt.m.Kind() == ChannelTelegram {
						d.TelegramChat, d.TelegramMessage = att.tgt.chatID, att.postID
					}
					s.logDelivery(rt, d)
					mutated = true
					if att.tgt.m.Kind() == ChannelMattermost && att.postID != "" {
						items := att.msg.lines
						if len(items) > 10 {
							items = items[:10]
						}
						rt.MMAlerts = append(rt.MMAlerts, mmAlertPost{
							PostID: att.postID, ChannelID: att.tgt.id, DeliveryID: att.msg.id, Kind: att.msg.kind, Items: slices.Clone(items), Path: att.msg.path(),
						})
						if n := len(rt.MMAlerts) - maxDeliveries; n > 0 {
							rt.MMAlerts = rt.MMAlerts[n:]
						}
					}
				}
				if m.state == "resolved" {
					continue
				}
				for _, k := range att.tKeys {
					if o := rt.Open[k]; o != nil {
						o.Sent = now
						mutated = true
					}
				}
			}
			for _, k := range m.keys {
				p := fs.alerts[k]
				if p.a == nil {
					continue
				}
				o := rt.Open[k]
				if p.o != nil && o == nil {
					continue
				}
				if o != nil {
					p.o = o
				}
				switch {
				case m.state == "resolved" && (o == nil || o.Resolved):
					if fs.doneEverywhere(p, true) {
						if o != nil {
							delete(rt.Open, k)
							mutated = true
						}
						gone = append(gone, p)
					}
				case o != nil && oneTimeKind(o.Kind):
					if fs.doneEverywhere(p, false) {
						delete(rt.Open, k)
						mutated = true
						gone = append(gone, p)
					}
				}
			}
			if !mutated {
				return errKeep
			}
			return nil
		})
		if serr != nil {
			s.log.Warn("alerts: cannot record a sent message", "cluster", cluster, "err", serr)
		}
		// An alert that ended for every target leaves the notification log,
		// unless it is external and its source still sends it.
		for _, p := range gone {
			if p.o == nil {
				continue
			}
			fp := p.a.Fingerprint()
			if err := fs.log.Prune(func(x model.Fingerprint) bool { return x != fp }, now); err != nil {
				s.log.Warn("alerts: cannot record a delivery", "cluster", cluster, "err", err)
			}
		}
		// Record deliveries sent through a secondary cluster's own channels in
		// that cluster's delivery log.
		for _, att := range active {
			if att.tgt.forCluster == "" {
				continue
			}
			secKey := clusterKey(att.tgt.forCluster, keyRuntime)
			_ = mutate(ctx, s.o.Backend, secKey, func(rt *runtime) error {
				if att.err != nil {
					errMsg := att.err.Error()
					if isDupChannelFailure(rt, att.tgt.origID, att.msg.kind, att.msg.state, errMsg) {
						return errKeep
					}
					s.logDelivery(rt, att.msg.deliveryFor(att.tgt.origID, att.tgt.name, att.tgt.m.Kind(), "failed", errMsg))
					return nil
				}
				s.logDelivery(rt, att.msg.deliveryFor(att.tgt.origID, att.tgt.name, att.tgt.m.Kind(), "sent", ""))
				return nil
			})
		}
		if len(deadTargets) == len(targets) {
			return
		}
	}
}

// setTemplateError records the last template failure of receiver (nil
// clears it) and says whether it changed.
func setTemplateError(rt *runtime, receiver string, err error) bool {
	prev, had := rt.Status.TemplateErrors[receiver]
	if err == nil {
		if !had {
			return false
		}
		delete(rt.Status.TemplateErrors, receiver)
		return true
	}
	msg := clipRunes(err.Error(), 300)
	if had && prev == msg {
		return false
	}
	if rt.Status.TemplateErrors == nil {
		rt.Status.TemplateErrors = map[string]string{}
	}
	rt.Status.TemplateErrors[receiver] = msg
	return true
}

// Output caps of a receiver's own message, per channel type.
const (
	maxTemplateTelegram   = 4096
	maxTemplateMattermost = 16000
)

// renderCustom renders m with its receiver's own template, as escaped text
// under a bold title.
func (s *Service) renderCustom(m message, channelType string) (string, error) {
	limit := maxTemplateTelegram
	if channelType == ChannelMattermost {
		limit = maxTemplateMattermost
	}
	data := am.Data(m.receiver, m.groupLabels, m.alerts, s.now(), s.o.PublicURL)
	title, text := "", ""
	var err error
	if m.tmpl.Title != "" {
		if title, err = am.Execute(m.tmpl.Title, data, limit, am.TemplateTimeout); err != nil {
			return "", fmt.Errorf("title: %w", err)
		}
	}
	if m.tmpl.Text != "" {
		if text, err = am.Execute(m.tmpl.Text, data, limit, am.TemplateTimeout); err != nil {
			return "", fmt.Errorf("text: %w", err)
		}
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = kindTitles[m.kind]
		if m.kind == kindExternal {
			title = m.alertname
		}
	}
	out := "<b>" + escape(clipRunes(title, 300)) + "</b>"
	if t := strings.TrimSpace(text); t != "" {
		room := limit - units(out) - 2
		body := escape(t)
		for units(body) > room && len(t) > 0 {
			t = clipRunes(t, max(len([]rune(t))*9/10, 1)-1)
			body = escape(t) + "…"
		}
		out += "\n\n" + body
	}
	return out, nil
}

// sendHooks sends the planned webhook notifications.
func (s *Service) sendHooks(ctx context.Context, cluster string, fs *flushState) {
	if len(fs.hooks) == 0 {
		return
	}
	pol := s.mmNetPolicy()
	var lines []Delivery
	// The zero time means attempted, but no successful firing delivery.
	attempted := make(map[model.Fingerprint]time.Time)
	for _, j := range fs.hooks {
		rc := receiverConfig(fs.conf.cfg, j.receiver)
		if rc == nil || j.idx >= len(rc.WebhookConfigs) {
			continue
		}
		now := s.now()
		w, err := am.NewWebhook(rc.WebhookConfigs[j.idx], pol.DialContext, s.o.PublicURL, s.log)
		if err == nil {
			err = w.Send(ctx, j.receiver, j.group, j.labels, j.alerts, now, s.sendTimeout())
		}
		name := fmt.Sprintf("%s webhook %d", j.receiver, j.idx+1)
		fs.sent(j.alerts, j.receiver, name, err, now)
		var items []string
		kind := kindExternal
		state := "resolved"
		r := am.Receiver(j.receiver, j.id)
		for _, a := range j.alerts {
			if len(items) < 10 {
				items = append(items, clipRunes(string(a.Labels[am.LabelAlertname])+" "+externalTarget(a), 300))
			}
			if k := string(a.Labels[am.LabelKind]); k != "" {
				kind = k
			}
			if !a.ResolvedAt(now) {
				state = "firing"
			}
			fp := a.Fingerprint()
			if _, ok := attempted[fp]; !ok {
				attempted[fp] = time.Time{}
			}
			t, _ := fs.log.Get(j.group, r, fp)
			switch {
			case err != nil:
				if t.Fails < maxDeliveryRetries {
					t.Fails++
				}
			case a.ResolvedAt(now):
				t.Fails, t.Resolved = 0, true
			default:
				t.Fails, t.Sent, t.Resolved = 0, now, false
				attempted[fp] = now
			}
			_ = fs.log.Set(j.group, r, fp, t, now)
		}
		d := Delivery{ID: randomText(8), Kind: kind, State: state, Count: len(j.alerts), Items: items, ChannelID: j.id, ChannelName: name, ChannelType: "webhook", Result: "sent"}
		if err != nil {
			d.Result, d.Error = "failed", clipRunes(err.Error(), 300)
			fs.c.next[j.group] = now
			s.log.Warn("alerts: cannot send to a webhook", "cluster", cluster, "receiver", j.receiver, "webhook", j.idx+1, "err", err)
		}
		lines = append(lines, d)
	}
	gone := make(map[model.Fingerprint]bool)
	if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyRuntime), func(rt *runtime) error {
		clear(gone)
		// reconcile keeps a disappearing condition for resolution only if a
		// destination received it. Webhooks can be the only destination.
		for k, o := range rt.Open {
			p, ok := fs.alerts[k]
			if !ok || p.o == nil {
				continue
			}
			fp := p.a.Fingerprint()
			at, ok := attempted[fp]
			if !ok {
				continue
			}
			if !at.IsZero() {
				o.Sent = at
			}
			if (o.Resolved || oneTimeKind(o.Kind)) && fs.doneEverywhere(p, o.Resolved) {
				gone[fp] = true
				delete(rt.Open, k)
			}
		}
		for _, d := range lines {
			if d.Result == "failed" && isDupChannelFailure(rt, d.ChannelID, d.Kind, d.State, d.Error) {
				continue
			}
			s.logDelivery(rt, d)
		}
		return nil
	}); err != nil {
		s.log.Warn("alerts: cannot record a webhook delivery", "cluster", cluster, "err", err)
		return
	}
	if len(gone) > 0 {
		if err := fs.log.Prune(func(fp model.Fingerprint) bool { return !gone[fp] }, s.now()); err != nil {
			s.log.Warn("alerts: cannot prune webhook deliveries", "cluster", cluster, "err", err)
		}
	}
}
