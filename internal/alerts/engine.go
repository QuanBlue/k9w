package alerts

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/alertmanager/alert"
	nflogpb "github.com/prometheus/alertmanager/nflog/nflogpb"
	"github.com/prometheus/alertmanager/notify"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/clusters"
)

// Event is something that happened once and is told once: a suspected attack.
type Event struct {
	// Kind is KindSecurity today.
	Kind string `json:"kind"`
	// Name tells events of one kind apart ("credential_guessing alice").
	Name   string    `json:"name"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

type clusterEvent struct {
	cluster string
	event   Event
}

// Notify takes a security event for cluster, from any replica. It never blocks:
// it is called from the audit log.
func (s *Service) Notify(cluster string, e Event) {
	if s == nil {
		return
	}
	cid, err := normCluster(cluster)
	if err != nil || !s.isOn(cid) {
		return
	}
	if e.At.IsZero() {
		e.At = s.now()
	}
	if e.Kind == "" {
		e.Kind = KindSecurity
	}
	e.Name, e.Detail = clipRunes(e.Name, 200), clipRunes(e.Detail, 300)
	select {
	case s.events <- clusterEvent{cluster: cid, event: e}:
	default:
		s.log.Warn("alerts: too many events at once; one was dropped", "cluster", cid, "kind", e.Kind)
	}
}

func (s *Service) hasAnyAlertTarget(data map[string][]byte, cluster string) bool {
	chs, err := s.channelsFromData(data, cluster)
	if err != nil {
		return false
	}
	for _, ch := range chs {
		switch ch.rec.Type {
		case ChannelTelegram:
			if ch.link.ChatID != 0 {
				return true
			}
		case ChannelMattermost:
			if ch.mmAlertReady() {
				return true
			}
		}
	}
	return false
}

func (s *Service) hasEnabledAlertTarget(data map[string][]byte, cluster string, st Settings) bool {
	chs, err := s.channelsFromData(data, cluster)
	if err != nil {
		return false
	}
	for _, ch := range chs {
		if !ch.isEnabledForDelivery(st) {
			continue
		}
		switch ch.rec.Type {
		case ChannelTelegram:
			if ch.link.ChatID != 0 {
				return true
			}
		case ChannelMattermost:
			if ch.mmAlertReady() {
				return true
			}
		}
	}
	return false
}

func (s *Service) hasEngineAlertTarget(data map[string][]byte, cluster string, st Settings) bool {
	if s.hasEnabledAlertTarget(data, cluster, st) {
		return true
	}
	if !isPrimaryCluster(cluster) || !st.Rules[KindClusterUnreachable].Enabled {
		return false
	}
	for _, c := range s.clusters() {
		if c.Primary || c.ID == clusters.DefaultID {
			continue
		}
		on, _, err := s.enabledFromData(data, c.ID)
		if err != nil || !on {
			continue
		}
		cst, err := s.settingsFromData(data, c.ID)
		if err == nil && s.hasEnabledAlertTarget(data, c.ID, cst) {
			return true
		}
	}
	return false
}

// collectEvents writes what Notify took into each cluster's runtime inbox,
// where the leader replica reads and sends it.
func (s *Service) collectEvents(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ce := <-s.events:
			snap, err := s.loadSnap(ctx)
			if err == nil && !s.hasAnyAlertTarget(snap.Data, ce.cluster) {
				continue // nobody to tell
			}
			err = mutate(ctx, s.o.Backend, clusterKey(ce.cluster, keyRuntime), func(rt *runtime) error {
				rt.Inbox = append(rt.Inbox, ce.event)
				if n := len(rt.Inbox) - maxInbox; n > 0 {
					rt.Inbox = rt.Inbox[n:]
				}
				return nil
			})
			if err != nil {
				s.log.Warn("alerts: cannot keep an event", "cluster", ce.cluster, "kind", ce.event.Kind, "err", err)
			}
		}
	}
}

// clusterEngine checks one enabled cluster and sends what is due, on the
// leader replica. Nothing runs for clusters whose alerts are off.
func (s *Service) clusterEngine(ctx context.Context, cluster string) {
	var release func()
	defer func() {
		if release != nil {
			release()
		}
		// The next leader starts from the stored silences and notification log.
		s.dropAM(cluster)
	}()
	var checked time.Time
	t := time.NewTicker(s.o.Tick)
	defer t.Stop()
	kick := s.extKick(cluster)
	for {
		snap, err := s.loadSnap(ctx)
		if err != nil {
			s.log.Warn("alerts: cannot read the settings", "cluster", cluster, "err", err)
		} else {
			st, serr := s.settingsFromData(snap.Data, cluster)
			if serr == nil && s.hasEngineAlertTarget(snap.Data, cluster, st) {
				vols := s.volumesFor(cluster)
				// The kubelets are polled only while the volume rule needs it.
				want := st.Rules[KindPVCUsage].Enabled && vols != nil
				switch {
				case want && release == nil:
					release = vols.Acquire()
				case !want && release != nil:
					release()
					release = nil
				}
				if now := s.now(); checked.IsZero() || now.Sub(checked) >= s.o.CheckEvery {
					checked = now
					s.check(ctx, cluster, st)
				}
				s.flush(ctx, cluster, st, 0)
			} else if serr != nil {
				s.log.Warn("alerts: cannot read the settings", "cluster", cluster, "err", serr)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-kick:
		}
	}
}

// check reads cluster and brings its open alerts up to date.
func (s *Service) check(ctx context.Context, cluster string, st Settings) {
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	c := checker{
		cluster:       cluster,
		volumes:       s.volumesFor(cluster),
		clusterHealth: s.o.ClusterHealth,
		backupStatus:  s.o.BackupStatus,
		now:           s.now(),
	}
	if st.Rules[KindDiskFillForecast].Enabled {
		c.metrics, c.metricsErr = s.forecastMetrics(cluster)
	}
	var clientErr error
	if s.o.Client != nil {
		c.cs, clientErr = s.o.Client(cluster)
		if clientErr != nil {
			c.cs = nil
		}
	}
	found, failed := c.collect(cctx, st)
	if clientErr != nil {
		for _, k := range Kinds {
			if k != KindSecurity && k != KindDiskFillForecast && !isPrimaryOnlyKind(k) && st.Rules[k].Enabled {
				failed[k] = "no Kubernetes client"
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	if s.o.Hidden != nil {
		found = slices.DeleteFunc(found, func(f Finding) bool { return f.Namespace != "" && s.o.Hidden(cluster, f.Namespace, f.Name) })
	}
	if err := s.migrateMutes(ctx, cluster); err != nil {
		s.log.Warn("alerts: cannot move the mutes into silences", "cluster", cluster, "err", err)
	}
	mutes := s.mutesAt(ctx, cluster, st)
	var after runtime
	if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyRuntime), func(rt *runtime) error {
		s.reconcile(rt, st, found, failed, mutes)
		after = *rt
		return nil
	}); err != nil {
		s.log.Warn("alerts: cannot store the open alerts", "cluster", cluster, "err", err)
		return
	}
	s.endResolvedMutes(ctx, cluster, after)
}

// reconcile applies one check to the open alerts. mutes says which are
// muted (nil: none).
func (s *Service) reconcile(rt *runtime, st Settings, found []Finding, failed map[string]string, mutes *muteSet) {
	now := s.now()
	if rt.Open == nil {
		rt.Open = map[string]*Open{}
	}
	rt.Status.RuleErrors = failed
	pending := make(map[string]time.Time)
	for key, first := range rt.Pending {
		kind, _, _ := strings.Cut(key, "|")
		if failed[kind] != "" {
			pending[key] = first
		}
	}
	seen := map[string]bool{}
	for _, f := range found {
		k := f.key()
		if f.Wait > 0 {
			key := k + "|" + f.Instance
			first := rt.Pending[key]
			if first.IsZero() {
				first = now
			}
			if len(pending) < maxOpen {
				pending[key] = first
			}
			if now.Sub(first) < f.Wait {
				continue
			}
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		o := rt.Open[k]
		if o == nil {
			if len(rt.Open) >= maxOpen {
				continue
			}
			o = &Open{Kind: f.Kind, Namespace: f.Namespace, Name: f.Name, Resource: f.Resource, FirstSeen: now}
			rt.Open[k] = o
		}
		if o.Resolved {
			// It fires again: what each channel was told of the
			// resolution is reset with the alert (resolvedAgain).
			o.ResolvedAt = time.Time{}
			o.Reset = true
		}
		o.Detail, o.LastSeen, o.Resolved = f.Detail, now, false
	}
	rt.Pending = pending
	for k, o := range rt.Open {
		if o.Kind == KindSecurity {
			continue
		}
		muted, untilResolved := mutes.of(o)
		switch {
		case !st.Rules[o.Kind].Enabled || !st.Rules[o.Kind].matches(o.Namespace):
			// Keep tracking a mute until the rule can confirm resolution.
			if !muted || !untilResolved {
				delete(rt.Open, k)
			}
		case seen[k] || failed[o.Kind] != "":
		case now.Sub(o.LastSeen) < s.o.ResolveAfter:
			// A looping container is briefly well between two starts.
		case muted:
			// Its mute until resolved ends with it (endResolvedMutes).
			delete(rt.Open, k)
		case o.Sent.IsZero():
			delete(rt.Open, k) // gone before anyone was told
		default:
			if !o.Resolved {
				o.Resolved, o.ResolvedAt, o.Reset = true, now, true
			}
		}
	}
}

// alertItem is one resource line inside a grouped alert message.
type alertItem struct {
	target string
	detail string
	// ns and name are the object, for the links.
	ns, name string
	resource string
	// ext is the alert when it came from outside k9w.
	ext *alert.Alert
}

// message is one grouped message about to be sent.
type message struct {
	id          string
	cluster     string
	displayName string
	// kind is the k9w rule, or kindExternal.
	kind     string
	state    string
	keys     []string
	byTarget map[string][]string
	items    []alertItem
	lines    []string
	// base is the address of the cluster in k9w; "" when there is none to link to.
	base string
	// publicURL points to the installation, independent of the cluster route.
	publicURL string
	// alertname is the group's alertname for external alerts.
	alertname string
}

// kindExternal is the kind of messages about alerts from outside k9w.
const kindExternal = "external"

const (
	maxLines           = 20
	maxDeliveryRetries = 5
)

func (m message) subset(id string, tKeys []string) message {
	if len(tKeys) == len(m.keys) {
		cp := m
		cp.id = id
		cp.keys = tKeys
		return cp
	}
	want := make(map[string]bool, len(tKeys))
	for _, k := range tKeys {
		want[k] = true
	}
	sub := message{
		id:          id,
		cluster:     m.cluster,
		displayName: m.displayName,
		kind:        m.kind,
		state:       m.state,
		keys:        tKeys,
		base:        m.base,
		publicURL:   m.publicURL,
		alertname:   m.alertname,
	}
	for i, k := range m.keys {
		if !want[k] {
			continue
		}
		if i < len(m.items) {
			sub.items = append(sub.items, m.items[i])
		}
		if i < len(m.lines) {
			sub.lines = append(sub.lines, m.lines[i])
		}
	}
	return sub
}

// planned is one alert in a flush: an open condition of k9w or an external alert.
type planned struct {
	o     *Open // nil: external
	a     *alert.Alert
	group string
}

// receivers are the notification log receivers of targets.
func receivers(targets []deliveryTarget) []*nflogpb.Receiver {
	out := make([]*nflogpb.Receiver, len(targets))
	for i, t := range targets {
		out[i] = am.Receiver(am.DefaultReceiver, t.id)
	}
	return out
}

// toldOf is what target was told about p. A target with no record of an
// alert that was sent elsewhere joined later: it counts as told, so it gets
// the next reminder but not a resolution of what it never saw.
func toldOf(log *am.Log, p planned, tid string) am.Told {
	if t, ok := log.Get(p.group, am.Receiver(am.DefaultReceiver, tid), p.a.Fingerprint()); ok {
		return t
	}
	if p.o != nil && !p.o.Sent.IsZero() {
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

// flushState is the engine state of one flush.
type flushState struct {
	c     *amCluster
	eng   *am.Engine
	log   *am.Log
	mutes *muteSet
	// alerts by key, of the last plan.
	alerts map[string]planned
}

// openState prepares the engine of cluster for a flush. The caller holds c.mu.
func (s *Service) openState(ctx context.Context, cluster string, st Settings) (*flushState, error) {
	c := s.amFor(cluster)
	eng, err := c.engine(s, st)
	if err != nil {
		return nil, err
	}
	log, err := c.loadLog(ctx, s, cluster, st)
	if err != nil {
		return nil, err
	}
	return &flushState{c: c, eng: eng, log: log, mutes: s.mutesAt(ctx, cluster, st)}, nil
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
func (s *Service) dueForTargets(cluster string, rt *runtime, st Settings, targetIDs []string) []message {
	targets := make([]deliveryTarget, len(targetIDs))
	for i, id := range targetIDs {
		targets[i] = deliveryTarget{id: id}
	}
	ctx := context.Background()
	c := s.amFor(cluster)
	c.mu.Lock()
	defer c.mu.Unlock()
	fs, err := s.openState(ctx, cluster, st)
	if err != nil {
		return nil
	}
	return s.plan(ctx, cluster, rt, st, targets, fs, nil)
}

// plan puts the alerts of cluster into its engine, routes them and groups
// what must be told now across targets: per group, new alerts once the
// group's wait has passed since the first of them, reminders, and
// resolutions, without telling a target again what it already has.
func (s *Service) plan(ctx context.Context, cluster string, rt *runtime, st Settings, targets []deliveryTarget, fs *flushState, ext []*alert.Alert) []message {
	now := s.now()
	repeat := time.Duration(st.RepeatHours) * time.Hour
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
	if err := fs.eng.Sync(ctx, all, now); err != nil {
		s.log.Warn("alerts: cannot store the alerts in the engine", "cluster", cluster, "err", err)
	}
	type group struct {
		order    int
		name     string
		seenKeys map[string]bool
		keys     []string
		byTarget map[string][]string
		oldest   time.Time
	}
	groups := map[[2]string]*group{}
	add := func(g am.Group, order int, name, state, key, targetID string, since time.Time) {
		gr := groups[[2]string{g.Key, state}]
		if gr == nil {
			gr = &group{order: order, name: name, seenKeys: map[string]bool{}, byTarget: map[string][]string{}, oldest: since}
			groups[[2]string{g.Key, state}] = gr
		}
		if !gr.seenKeys[key] {
			gr.seenKeys[key] = true
			gr.keys = append(gr.keys, key)
		}
		gr.byTarget[targetID] = append(gr.byTarget[targetID], key)
		if since.Before(gr.oldest) {
			gr.oldest = since
		}
	}
	waits := map[string]time.Duration{}
	for _, g := range fs.eng.Groups() {
		waits[g.Key] = g.Opts.GroupWait
		left, err := fs.eng.Filter(ctx, g, now, fs.mutes.muter())
		if err != nil {
			s.log.Warn("alerts: the notification pipeline failed", "cluster", cluster, "group", g.Key, "err", err)
			continue
		}
		name := string(g.Labels[am.LabelAlertname])
		order := len(Kinds)
		for _, a := range left {
			k := byFP[a.Fingerprint()]
			p := keyed[k]
			p.group = g.Key
			keyed[k] = p
			kind := kindExternal
			if p.o != nil {
				kind = p.o.Kind
				if i := slices.Index(Kinds, kind); i >= 0 {
					order = i
				}
			}
			for _, tgt := range targets {
				if !targetApplies(tgt, p) {
					continue
				}
				t := toldOf(fs.log, p, tgt.id)
				if t.Fails >= maxDeliveryRetries {
					continue
				}
				switch {
				case a.ResolvedAt(now):
					// A resolution goes only to who got the alert.
					if !t.Resolved && !t.Sent.IsZero() {
						add(g, order, name, "resolved", k, tgt.id, now)
					}
				case t.Sent.IsZero():
					// The wait counts from when the condition was first seen, as
					// before the engine, also when that is unknown.
					since := a.StartsAt
					if p.o != nil {
						since = p.o.FirstSeen
					}
					add(g, order, name, "firing", k, tgt.id, since)
				case kind != KindSecurity && now.Sub(t.Sent) >= repeat:
					add(g, order, name, "repeat", k, tgt.id, t.Sent)
				}
			}
		}
	}
	fs.alerts = keyed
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
		if state == "firing" && now.Sub(g.oldest) < waits[og.key[0]] {
			continue
		}
		slices.Sort(g.keys)
		for tid := range g.byTarget {
			slices.Sort(g.byTarget[tid])
		}
		m := message{id: randomText(8), cluster: cluster, displayName: info.DisplayName, state: state, keys: g.keys, byTarget: g.byTarget, base: s.linkFor(cluster), publicURL: s.o.PublicURL}
		for _, k := range g.keys {
			p := keyed[k]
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

// muter is the silences stage's view of m.
func (m *muteSet) muter() notify.Muter {
	if m == nil {
		return nil
	}
	return m.sil.Muter(m.now)
}

// html renders the message. With several objects each name links to its page
// (the button can open only one), unless the links would push objects out.
func (m message) html() string {
	out, shown := m.render(false)
	// render always keeps the first item. If an oversized URL crowds it
	// out, keep the alert and cluster label without a broken, clipped link.
	if units(out) > maxMessage {
		m.publicURL, m.base = "", ""
		out, _ = m.render(false)
		return out
	}
	if m.kind != kindExternal && m.base != "" && len(m.items) > 1 {
		if linked, n := m.render(true); n == shown && units(linked) <= maxMessage {
			return linked
		}
	}
	return out
}

// render also returns how many of the items fitted.
func (m message) render(links bool) (text string, shown int) {
	tag := ""
	if m.cluster != "" {
		tag = "[" + escape(m.cluster) + "] "
	}
	title := kindTitles[m.kind]
	emoji := severityEmoji(m.kind, m.state)
	if m.kind == kindExternal {
		title = escape(clipRunes(m.alertname, 120))
		emoji = externalEmoji(m.items, m.state)
	}
	switch m.state {
	case "repeat":
		title = "Still open: " + title
	case "resolved":
		title = "Resolved: " + title
	}
	head := emoji + " <b>" + tag + title + "</b>"
	if len(m.items) > 1 {
		head += fmt.Sprintf(" · <code>%d</code>", len(m.items))
	}
	publicURL := m.publicURL
	if publicURL == "" && m.cluster != "" && m.base != "" {
		publicURL = strings.TrimRight(m.base, "/")
		if m.cluster != clusters.DefaultID {
			publicURL = strings.TrimSuffix(publicURL, "/c/"+url.PathEscape(m.cluster))
		}
	}
	var tail string
	if footer := formatFooter("", m.cluster, m.displayName, publicURL); footer != "" {
		tail = "\n\n" + footer
	}
	expand := len(m.items) > expandAlertItems
	// Reserve room for the footer, optional expandable wrapper, and overflow note.
	reserve := units(tail) + 48
	if expand {
		reserve += len(expandQuoteOpen) + len(quoteClose)
	}
	var body strings.Builder
	headUnits := units(head) + 2 // "\n\n" before body
	for i, it := range m.items {
		var item strings.Builder
		if i > 0 {
			item.WriteByte('\n')
		}
		if it.ext != nil {
			item.WriteString(externalItem(it, m.state))
		} else {
			name := "<b>" + escape(clipRunes(strings.Join(strings.Fields(it.target), " "), 150)) + "</b>"
			if p := it.objectPath(m.kind); links && p != "" {
				name = `<a href="` + escape(strings.TrimRight(m.base, "/")+"/"+p) + `">` + name + "</a>"
			}
			item.WriteString("• ")
			item.WriteString(name)
			if d := formatAlertDetail(it.detail); d != "" {
				item.WriteString("\n  ")
				item.WriteString(d)
			}
		}
		next := item.String()
		if i > 0 && (i >= maxLines || headUnits+units(body.String())+units(next)+reserve > maxMessage) {
			fmt.Fprintf(&body, "\n<i>… and %d more</i>", len(m.items)-i)
			break
		}
		shown++
		body.WriteString(next)
	}
	var out strings.Builder
	out.WriteString(head)
	if body.Len() > 0 {
		out.WriteString("\n\n")
		if expand {
			out.WriteString(expandQuoteOpen)
			out.WriteString(body.String())
			out.WriteString(quoteClose)
		} else {
			out.WriteString(body.String())
		}
	}
	out.WriteString(tail)
	return out.String(), shown
}

func (m message) path() string {
	if m.kind == kindExternal {
		return ""
	}
	return alertPath(m.kind, m.items)
}

func (m message) delivery(result, problem string) Delivery {
	items := m.lines
	if len(items) > 10 {
		items = items[:10]
	}
	return Delivery{ID: m.id, Kind: m.kind, State: m.state, Count: len(m.lines), Items: slices.Clone(items), Path: m.path(), Result: result, Error: problem}
}

func (m message) deliveryFor(chID, chName, chType, result, problem string) Delivery {
	d := m.delivery(result, problem)
	d.ChannelID = chID
	d.ChannelName = chName
	d.ChannelType = chType
	return d
}

type deliveryTarget struct {
	id     string
	name   string
	m      messenger
	chatID string
	// sendOnly: k9w reads no messages for this channel, so no callback
	// buttons (another program would get the presses).
	sendOnly bool
	// forCluster, when non-empty, scopes this target to KindClusterUnreachable
	// alerts for that secondary cluster; origID is its channel ID on that cluster.
	forCluster string
	origID     string
}

func (s *Service) deliveryTargets(ctx context.Context, cluster string, st Settings, fallbackChat int64) ([]deliveryTarget, error) {
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return nil, err
	}
	return s.deliveryTargetsFromData(ctx, snap.Data, cluster, st, fallbackChat)
}

func (s *Service) deliveryTargetsFromData(ctx context.Context, data map[string][]byte, cluster string, st Settings, fallbackChat int64) ([]deliveryTarget, error) {
	chs, err := s.channelsFromData(data, cluster)
	if err != nil {
		return nil, err
	}
	var targets []deliveryTarget
	hasTGTarget := false
	for _, ch := range chs {
		if !ch.isEnabledForDelivery(st) {
			continue
		}
		switch ch.rec.Type {
		case ChannelTelegram:
			if ch.link.ChatID == 0 || ch.tokErr != nil {
				continue
			}
			if c, cerr := newClient(s.o.APIBase, ch.tok, s.o.HTTPClient); cerr == nil {
				hasTGTarget = true
				targets = append(targets, deliveryTarget{
					id:       ch.rec.ID,
					name:     ch.displayName(),
					m:        s.tgMessenger(c),
					chatID:   formatTGID(ch.link.ChatID),
					sendOnly: !ch.receives(),
				})
			}
		case ChannelMattermost:
			if !ch.mmAlertReady() {
				continue
			}
			if mc, _, botID, merr := s.mmClientForChannel(data, ch); merr == nil {
				targets = append(targets, deliveryTarget{
					id:     ch.rec.ID,
					name:   ch.displayName(),
					m:      &mmMessenger{c: mc, botUserID: botID, editInterval: s.mmEditInterval()},
					chatID: ch.mmCfg.ChannelID,
				})
			}
		}
	}
	if !hasTGTarget && fallbackChat != 0 && deliveryAllowsChannel(st.Delivery, ChannelTelegram) {
		if c, cerr := s.clientCtx(ctx, cluster); cerr == nil {
			targets = append(targets, deliveryTarget{
				id:     ChannelTelegram,
				name:   "Telegram",
				m:      s.tgMessenger(c),
				chatID: formatTGID(fallbackChat),
			})
		}
	}
	return targets, nil
}

func (s *Service) secondaryUnreachableTargets(ctx context.Context, data map[string][]byte, primary []deliveryTarget) []deliveryTarget {
	seenDest := make(map[[2]string]bool, len(primary))
	for _, tgt := range primary {
		if tgt.m != nil && tgt.chatID != "" {
			seenDest[[2]string{tgt.m.Kind(), tgt.chatID}] = true
		}
	}
	var extra []deliveryTarget
	for _, c := range s.clusters() {
		if c.Primary || c.ID == clusters.DefaultID {
			continue
		}
		on, _, err := s.enabledFromData(data, c.ID)
		if err != nil || !on {
			continue
		}
		cst, err := s.settingsFromData(data, c.ID)
		if err != nil {
			continue
		}
		ctargets, err := s.deliveryTargetsFromData(ctx, data, c.ID, cst, 0)
		if err != nil {
			continue
		}
		for _, ct := range ctargets {
			if ct.m != nil && ct.chatID != "" && seenDest[[2]string{ct.m.Kind(), ct.chatID}] {
				continue
			}
			ct.origID = ct.id
			ct.id = "cluster:" + c.ID + ":" + ct.id
			ct.forCluster = c.ID
			extra = append(extra, ct)
		}
	}
	return extra
}

// allTargetsDone says whether every target that p applies to has been told
// (the resolution, when resolvedPhase) or has given up.
func allTargetsDone(log *am.Log, p planned, targets []deliveryTarget, resolvedPhase bool) bool {
	for _, tgt := range targets {
		if !targetApplies(tgt, p) {
			continue
		}
		t := toldOf(log, p, tgt.id)
		if t.Fails >= maxDeliveryRetries {
			continue
		}
		if resolvedPhase {
			if !t.Sent.IsZero() && !t.Resolved {
				return false
			}
		} else if t.Sent.IsZero() {
			return false
		}
	}
	return true
}

func isDupChannelFailure(rt *runtime, chID, kind, state, errMsg string) bool {
	for i := len(rt.Deliveries) - 1; i >= 0; i-- {
		prev := rt.Deliveries[i]
		if prev.ChannelID == chID {
			return prev.Result == "failed" && prev.Kind == kind && prev.State == state && prev.Error == errMsg
		}
	}
	return false
}

// migrateDeliveryState moves the per-channel state of schema 3 (Open.Channels,
// and Open.Sent of alerts from before per-channel state) into the
// notification log, so that nothing already told is told again.
func (s *Service) migrateDeliveryState(ctx context.Context, cluster string, st Settings, targets []deliveryTarget, fs *flushState) {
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
		for _, gk := range fs.eng.GroupKeys(labelsOf(o.Kind, o.Namespace, o.Name, o.Resource, st)) {
			switch {
			case o.Channels != nil:
				for id, oc := range o.Channels {
					if oc == nil {
						continue
					}
					seeds = append(seeds, am.SeedEntry{GroupKey: gk, Receiver: am.Receiver(am.DefaultReceiver, id), FP: fp, Told: am.Told{Sent: oc.Sent, Resolved: oc.Resolved, Fails: oc.Fails}})
				}
			case !o.Sent.IsZero() && rt.AM == 0:
				// Before per-channel state, Sent meant every channel had it and
				// none had the resolution yet.
				for _, tgt := range targets {
					if targetApplies(tgt, p) {
						seeds = append(seeds, am.SeedEntry{GroupKey: gk, Receiver: am.Receiver(am.DefaultReceiver, tgt.id), FP: fp, Told: am.Told{Sent: o.Sent}})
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
	if l, err := fs.c.loadLog(ctx, s, cluster, st); err == nil {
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
	fs, err := s.openState(ctx, cluster, st)
	if err != nil {
		s.log.Warn("alerts: cannot start the alert engine", "cluster", cluster, "err", err)
		return
	}
	s.migrateDeliveryState(ctx, cluster, st, targets, fs)
	ext := s.external(ctx, cluster)
	rcvs := receivers(targets)

	var due []message
	rk := clusterKey(cluster, keyRuntime)
	err = mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
		due = nil
		changed := s.takeInbox(rt, st, fs.mutes)
		if len(targets) == 0 {
			if !changed {
				return errKeep
			}
			return nil
		}
		now := s.now()
		rt.Sent = slices.DeleteFunc(rt.Sent, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
		for _, o := range rt.Open {
			if o.Reset {
				s.resetTold(fs, o, st, rcvs, now)
				o.Reset, changed = false, true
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
		all := s.plan(ctx, cluster, rt, st, targets, fs, ext)
		room := max(st.MaxPerHour-len(rt.Sent), 0)
		if len(all) > room {
			// Said once, not at every tick: until something is sent again.
			if n := len(rt.Deliveries); n == 0 || rt.Deliveries[n-1].Result != "held" {
				s.logDelivery(rt, all[room].delivery("held", "the group's limit of messages per hour is reached"))
				changed = true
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
	defer func() {
		if err := fs.c.saveLog(context.WithoutCancel(ctx), s, cluster); err != nil {
			s.log.Warn("alerts: cannot store the notification log", "cluster", cluster, "err", err)
		}
	}()
	if len(due) == 0 || len(targets) == 0 {
		return
	}

	timeout := s.sendTimeout()
	deadTargets := map[string]bool{}
	for _, m := range due {
		// A chat or web action may have muted an object since this batch was planned.
		current, err := read[runtime](ctx, s.o.Backend, rk)
		if err != nil {
			s.log.Warn("alerts: cannot recheck pending delivery", "cluster", cluster, "err", err)
			return
		}
		mutes := s.mutesAt(ctx, cluster, st)
		type chAttempt struct {
			tgt      deliveryTarget
			tKeys    []string
			msg      message
			postID   string
			muteKeys []string
			err      error
		}
		var active []chAttempt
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
			active = append(active, chAttempt{
				tgt:   tgt,
				tKeys: tKeys,
				msg:   msg,
			})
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
					r := am.Receiver(am.DefaultReceiver, tgt.id)
					if _, ok := fs.log.Get(p.group, r, p.a.Fingerprint()); !ok {
						_ = fs.log.Set(p.group, r, p.a.Fingerprint(), am.Told{}, s.now())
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
				if att.tgt.forCluster == "" && !att.tgt.sendOnly && att.msg.state != "resolved" && st.Chat && s.aiOnFor(cluster) {
					buttons = append(buttons, button{Text: "Ask AI", Data: "ask:" + att.msg.id})
				}
				if u := s.pageFor(cluster, att.msg.path()); u != "" && att.msg.kind != kindExternal {
					buttons = append(buttons, button{Text: "Open in k9w", URL: u})
				}
				if att.tgt.forCluster == "" && !att.tgt.sendOnly && att.msg.state != "resolved" && att.msg.kind != kindExternal {
					att.muteKeys = att.msg.keys
					buttons = append(buttons, muteButtons(att.msg.id, att.msg.kind)...)
				}
				sctx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				pid, sendErr := att.tgt.m.Send(sctx, att.tgt.chatID, att.tgt.m.FromHTML(att.msg.html()), "", buttons)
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
			r := am.Receiver(am.DefaultReceiver, att.tgt.id)
			for _, k := range att.tKeys {
				p := fs.alerts[k]
				if p.a == nil {
					continue
				}
				t := toldOf(fs.log, p, att.tgt.id)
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
				if err := fs.log.Set(p.group, r, p.a.Fingerprint(), t, now); err != nil {
					s.log.Warn("alerts: cannot record a delivery", "cluster", cluster, "err", err)
				}
			}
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
					if allTargetsDone(fs.log, p, targets, true) {
						if o != nil {
							delete(rt.Open, k)
							mutated = true
						}
						gone = append(gone, p)
					}
				case o != nil && o.Kind == KindSecurity:
					if allTargetsDone(fs.log, p, targets, false) {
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
			if err := fs.log.Forget(p.group, rcvs, p.a.Fingerprint(), now); err != nil {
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

// takeInbox turns the events into open alerts that are told once.
func (s *Service) takeInbox(rt *runtime, st Settings, mutes *muteSet) bool {
	if len(rt.Inbox) == 0 {
		return false
	}
	if rt.Open == nil {
		rt.Open = map[string]*Open{}
	}
	for _, e := range rt.Inbox {
		if !st.Rules[KindSecurity].Enabled || e.Kind != KindSecurity || len(rt.Open) >= maxOpen {
			continue
		}
		k := e.Kind + "||" + e.Name
		o := rt.Open[k]
		if o == nil {
			o = &Open{Kind: e.Kind, Name: e.Name, FirstSeen: e.At}
		}
		if muted, _ := mutes.of(o); muted {
			continue
		}
		rt.Open[k] = o
		o.Detail, o.LastSeen = e.Detail, e.At
	}
	rt.Inbox = nil
	return true
}

// resetTold forgets what each channel was told of the resolution and of
// failures of o, when it fires again or is resolved.
func (s *Service) resetTold(fs *flushState, o *Open, st Settings, rcvs []*nflogpb.Receiver, now time.Time) {
	ls := labelsOf(o.Kind, o.Namespace, o.Name, o.Resource, st)
	fp := ls.Fingerprint()
	for _, gk := range fs.eng.GroupKeys(ls) {
		for _, r := range rcvs {
			if t, ok := fs.log.Get(gk, r, fp); ok && (t.Resolved || t.Fails > 0) {
				t.Resolved, t.Fails = false, 0
				if err := fs.log.Set(gk, r, fp, t, now); err != nil {
					s.log.Warn("alerts: cannot record a delivery", "err", err)
				}
			}
		}
	}
}
