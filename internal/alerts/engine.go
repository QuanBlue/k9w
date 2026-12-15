package alerts

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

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
	}()
	var checked time.Time
	t := time.NewTicker(s.o.Tick)
	defer t.Stop()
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
	if err := mutate(ctx, s.o.Backend, clusterKey(cluster, keyRuntime), func(rt *runtime) error {
		s.reconcile(rt, st, found, failed)
		return nil
	}); err != nil {
		s.log.Warn("alerts: cannot store the open alerts", "cluster", cluster, "err", err)
	}
}

// reconcile applies one check to the open alerts.
func (s *Service) reconcile(rt *runtime, st Settings, found []Finding, failed map[string]string) {
	now := s.now()
	rt.pruneMutes(now)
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
			for _, oc := range o.Channels {
				if oc != nil {
					oc.Resolved = false
					oc.Fails = 0
				}
			}
		}
		o.Detail, o.LastSeen, o.Resolved = f.Detail, now, false
	}
	rt.Pending = pending
	for k, o := range rt.Open {
		if o.Kind == KindSecurity {
			continue
		}
		m, muted := rt.Mutes[k]
		switch {
		case !st.Rules[o.Kind].Enabled || !st.Rules[o.Kind].matches(o.Namespace):
			// Keep tracking a mute until the rule can confirm resolution.
			if !muted || !m.Until.IsZero() {
				delete(rt.Open, k)
			}
		case seen[k] || failed[o.Kind] != "":
		case now.Sub(o.LastSeen) < s.o.ResolveAfter:
			// A looping container is briefly well between two starts.
		case muted:
			delete(rt.Open, k)
			if m.Until.IsZero() {
				delete(rt.Mutes, k)
			}
		case o.Sent.IsZero():
			delete(rt.Open, k) // gone before anyone was told
		default:
			if !o.Resolved {
				o.Resolved = true
				for _, oc := range o.Channels {
					if oc == nil {
						continue
					}
					oc.Fails = 0
					if oc.Sent.IsZero() {
						oc.Resolved = true
					}
				}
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
}

// message is one grouped message about to be sent.
type message struct {
	id          string
	cluster     string
	displayName string
	kind        string
	state       string
	keys        []string
	byTarget    map[string][]string
	items       []alertItem
	lines       []string
	// base is the address of the cluster in k9w; "" when there is none to link to.
	base string
	// publicURL points to the installation, independent of the cluster route.
	publicURL string
}

const (
	maxLines           = 20
	maxDeliveryRetries = 5
)

func openChannelState(o *Open, chID string) (sent time.Time, resolved bool, fails int) {
	if o.Channels != nil {
		if oc := o.Channels[chID]; oc != nil {
			return oc.Sent, oc.Resolved, oc.Fails
		}
		// Channel was added or enabled after this alert already fired elsewhere.
		if !o.Sent.IsZero() {
			return o.Sent, o.Resolved, 0
		}
		return time.Time{}, false, 0
	}
	// Pre-upgrade Open alerts only tracked cluster-wide Sent; once o.Resolved is
	// set with o.Channels == nil, no channel has been told the resolution yet.
	if !o.Sent.IsZero() {
		return o.Sent, false, 0
	}
	return time.Time{}, false, 0
}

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

func (s *Service) due(cluster string, rt *runtime, st Settings) []message {
	return s.dueForTargets(cluster, rt, st, []string{ChannelTelegram})
}

// dueForTargets groups what must be told now for cluster across targetIDs:
// per kind, new alerts once the window of the first one has passed, reminders,
// and resolutions, while avoiding duplicates to channels that already succeeded.
func (s *Service) dueForTargets(cluster string, rt *runtime, st Settings, targetIDs []string) []message {
	targets := make([]deliveryTarget, len(targetIDs))
	for i, id := range targetIDs {
		targets[i] = deliveryTarget{id: id}
	}
	return s.dueForScopedTargets(cluster, rt, st, targets)
}

func (s *Service) dueForScopedTargets(cluster string, rt *runtime, st Settings, targets []deliveryTarget) []message {
	now := s.now()
	info := s.clusterInfo(cluster)
	repeat := time.Duration(st.RepeatHours) * time.Hour
	type group struct {
		seenKeys map[string]bool
		keys     []string
		byTarget map[string][]string
		oldest   time.Time
	}
	groups := map[[2]string]*group{}
	add := func(kind, state, key, targetID string, since time.Time) {
		g := groups[[2]string{kind, state}]
		if g == nil {
			g = &group{
				seenKeys: map[string]bool{},
				byTarget: map[string][]string{},
				oldest:   since,
			}
			groups[[2]string{kind, state}] = g
		}
		if !g.seenKeys[key] {
			g.seenKeys[key] = true
			g.keys = append(g.keys, key)
		}
		g.byTarget[targetID] = append(g.byTarget[targetID], key)
		if since.Before(g.oldest) {
			g.oldest = since
		}
	}
	for k, o := range rt.Open {
		if rt.Mutes[k].active(now) {
			continue
		}
		// A rule switched off says nothing more, not even before the next check
		// removes its open alerts.
		if o.Kind != KindSecurity && (!st.Rules[o.Kind].Enabled || !st.Rules[o.Kind].matches(o.Namespace)) {
			continue
		}
		for _, tgt := range targets {
			if !targetAppliesTo(tgt, o) {
				continue
			}
			sent, resolved, fails := openChannelState(o, tgt.id)
			if fails >= maxDeliveryRetries {
				continue
			}
			switch {
			case o.Resolved:
				if !resolved {
					add(o.Kind, "resolved", k, tgt.id, now)
				}
			case sent.IsZero():
				add(o.Kind, "firing", k, tgt.id, o.FirstSeen)
			case o.Kind != KindSecurity && now.Sub(sent) >= repeat:
				add(o.Kind, "repeat", k, tgt.id, sent)
			}
		}
	}
	var out []message
	for _, kind := range Kinds {
		for _, state := range []string{"firing", "repeat", "resolved"} {
			g := groups[[2]string{kind, state}]
			if g == nil || state == "firing" && now.Sub(g.oldest) < s.o.Window {
				continue
			}
			slices.Sort(g.keys)
			for tid := range g.byTarget {
				slices.Sort(g.byTarget[tid])
			}
			m := message{id: randomText(8), cluster: cluster, displayName: info.DisplayName, kind: kind, state: state, keys: g.keys, byTarget: g.byTarget, base: s.linkFor(cluster), publicURL: s.o.PublicURL}
			for _, k := range g.keys {
				o := rt.Open[k]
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
	}
	return out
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
	if m.base != "" && len(m.items) > 1 {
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
	switch m.state {
	case "repeat":
		title = "Still open: " + title
	case "resolved":
		title = "Resolved: " + title
	}
	head := severityEmoji(m.kind, m.state) + " <b>" + tag + title + "</b>"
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

func (m message) delivery(result, problem string) Delivery {
	items := m.lines
	if len(items) > 10 {
		items = items[:10]
	}
	return Delivery{ID: m.id, Kind: m.kind, State: m.state, Count: len(m.lines), Items: slices.Clone(items), Path: alertPath(m.kind, m.items), Result: result, Error: problem}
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

func targetAppliesTo(tgt deliveryTarget, o *Open) bool {
	if tgt.forCluster == "" {
		return true
	}
	return o.Kind == KindClusterUnreachable && o.Name == tgt.forCluster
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

func ensureOpenChannels(o *Open, targets []deliveryTarget) {
	if o.Channels != nil {
		return
	}
	o.Channels = map[string]*openChannel{}
	if !o.Sent.IsZero() {
		for _, tgt := range targets {
			if !targetAppliesTo(tgt, o) {
				continue
			}
			o.Channels[tgt.id] = &openChannel{Sent: o.Sent, Resolved: o.Resolved}
		}
	}
}

func ensureOpenChannelEntry(o *Open, tid string) *openChannel {
	if o.Channels == nil {
		o.Channels = map[string]*openChannel{}
	}
	oc := o.Channels[tid]
	if oc == nil {
		oc = &openChannel{}
		o.Channels[tid] = oc
	}
	return oc
}

func allTargetsDone(o *Open, targets []deliveryTarget, resolvedPhase bool) bool {
	for _, tgt := range targets {
		if !targetAppliesTo(tgt, o) {
			continue
		}
		sent, resolved, fails := openChannelState(o, tgt.id)
		if fails >= maxDeliveryRetries {
			continue
		}
		if resolvedPhase {
			if !sent.IsZero() && !resolved {
				return false
			}
		} else if sent.IsZero() {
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

	var due []message
	rk := clusterKey(cluster, keyRuntime)
	err = mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
		due = nil
		changed := s.takeInbox(rt, st)
		if rt.pruneMutes(s.now()) {
			changed = true
		}
		if len(targets) == 0 {
			if !changed {
				return errKeep
			}
			return nil
		}
		now := s.now()
		rt.Sent = slices.DeleteFunc(rt.Sent, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
		all := s.dueForScopedTargets(cluster, rt, st, targets)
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
		now := s.now()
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
				return current.Open[key] == nil || current.Mutes[key].active(now)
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
		if len(active) == 0 {
			if len(skipped) > 0 {
				_ = mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
					mutated := false
					for _, tgt := range skipped {
						for _, k := range m.byTarget[tgt.id] {
							if o := rt.Open[k]; o != nil {
								ensureOpenChannels(o, targets)
								if o.Channels[tgt.id] == nil {
									ensureOpenChannelEntry(o, tgt.id)
									mutated = true
								}
							}
						}
					}
					if !mutated {
						return errKeep
					}
					return nil
				})
			}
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
				if u := s.pageFor(cluster, alertPath(att.msg.kind, att.msg.items)); u != "" {
					buttons = append(buttons, button{Text: "Open in k9w", URL: u})
				}
				if att.tgt.forCluster == "" && !att.tgt.sendOnly && att.msg.state != "resolved" {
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

		serr := mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
			now := s.now()
			mutated := false
			if anySent {
				rt.Sent = append(rt.Sent, now)
				mutated = true
			}
			for _, tgt := range skipped {
				for _, k := range m.byTarget[tgt.id] {
					if o := rt.Open[k]; o != nil {
						ensureOpenChannels(o, targets)
						if o.Channels[tgt.id] == nil {
							ensureOpenChannelEntry(o, tgt.id)
							mutated = true
						}
					}
				}
			}
			for _, att := range active {
				if att.err != nil {
					errMsg := att.err.Error()
					// The same failure on the same channel/alert at every tick is one line of the log.
					if att.tgt.forCluster == "" && !isDupChannelFailure(rt, att.tgt.id, att.msg.kind, att.msg.state, errMsg) {
						s.logDelivery(rt, att.msg.deliveryFor(att.tgt.id, att.tgt.name, att.tgt.m.Kind(), "failed", errMsg))
						mutated = true
					}
					for _, k := range att.tKeys {
						o := rt.Open[k]
						if o == nil {
							continue
						}
						ensureOpenChannels(o, targets)
						oc := ensureOpenChannelEntry(o, att.tgt.id)
						if oc.Fails < maxDeliveryRetries {
							oc.Fails++
							mutated = true
						}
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
							PostID: att.postID, ChannelID: att.tgt.id, DeliveryID: att.msg.id, Kind: att.msg.kind, Items: slices.Clone(items), Path: alertPath(att.msg.kind, att.msg.items),
						})
						if n := len(rt.MMAlerts) - maxDeliveries; n > 0 {
							rt.MMAlerts = rt.MMAlerts[n:]
						}
					}
				}
				for _, k := range att.tKeys {
					o := rt.Open[k]
					if o == nil {
						continue
					}
					ensureOpenChannels(o, targets)
					oc := ensureOpenChannelEntry(o, att.tgt.id)
					oc.Fails = 0
					if m.state == "resolved" && o.Resolved {
						oc.Resolved = true
					} else {
						oc.Sent = now
						o.Sent = now
					}
					mutated = true
				}
			}
			for _, k := range m.keys {
				o := rt.Open[k]
				if o == nil {
					continue
				}
				if m.state == "resolved" && o.Resolved {
					if allTargetsDone(o, targets, true) {
						delete(rt.Open, k)
						mutated = true
					}
				} else if o.Kind == KindSecurity {
					if allTargetsDone(o, targets, false) {
						delete(rt.Open, k)
						mutated = true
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
func (s *Service) takeInbox(rt *runtime, st Settings) bool {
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
		if rt.Mutes[k].active(s.now()) {
			continue
		}
		o := rt.Open[k]
		if o == nil {
			o = &Open{Kind: e.Kind, Name: e.Name, FirstSeen: e.At}
			rt.Open[k] = o
		}
		o.Detail, o.LastSeen = e.Detail, e.At
	}
	rt.Inbox = nil
	return true
}
