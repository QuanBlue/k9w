package alerts

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/clusters"
)

// Event is something that happened once and is told once.
type Event struct {
	// Kind is KindSecurity or KindSecurityFinding.
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	FindingID string `json:"findingId,omitempty"`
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
	if !oneTimeKind(e.Kind) || (e.Kind == KindSecurityFinding && !s.securityFindingsOn(cid)) || e.Namespace != "" && s.o.Hidden != nil && s.o.Hidden(cid, e.Namespace, e.Name) {
		return
	}
	nameLimit := 200
	if e.Kind == KindSecurityFinding {
		nameLimit = 253
	}
	e.Name, e.Detail = clipRunes(e.Name, nameLimit), clipRunes(e.Detail, 300)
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

// hasWebhookReceiver says whether the cluster's Alertmanager configuration has a webhook receiver: that is a
// place to send alerts to even when no chat channel is linked.
func (s *Service) hasWebhookReceiver(ctx context.Context, cluster string, st Settings) bool {
	c := s.amConfigFor(ctx, cluster, st)
	return c.cfg != nil && hasWebhooks(c.cfg)
}

func (s *Service) hasEngineAlertTarget(ctx context.Context, data map[string][]byte, cluster string, st Settings) bool {
	if s.hasEnabledAlertTarget(data, cluster, st) || s.hasWebhookReceiver(ctx, cluster, st) {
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
				st, err := s.settingsFromData(snap.Data, ce.cluster)
				if err == nil && !s.hasWebhookReceiver(ctx, ce.cluster, st) {
					continue // nobody to tell
				}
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
			if serr == nil && s.hasEngineAlertTarget(ctx, snap.Data, cluster, st) {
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
	if r := st.Rules[KindAlertSourceSilent]; r.Enabled {
		if f, err := s.sourceSilent(cctx, cluster, r, c.now); err != nil {
			failed[KindAlertSourceSilent] = readError(err)
		} else if f != nil {
			found = append(found, *f)
		}
	}
	if clientErr != nil {
		for _, k := range Kinds {
			if !oneTimeKind(k) && k != KindDiskFillForecast && k != KindAlertSourceSilent && !isPrimaryOnlyKind(k) && st.Rules[k].Enabled {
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
			o = &Open{Kind: f.Kind, Namespace: f.Namespace, Name: f.Name, Resource: f.Resource, Node: f.Node, FirstSeen: now}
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
		if oneTimeKind(o.Kind) {
			if o.Kind == KindSecurityFinding && (!st.Rules[o.Kind].Enabled || !st.Rules[o.Kind].matches(o.Namespace)) {
				delete(rt.Open, k)
			}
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
	// group and receiver are the aggregation group and its receiver;
	// groupLabels its labels, tmpl the receiver's own message.
	group, receiver string
	groupLabels     model.LabelSet
	tmpl            *am.TemplateOverride
	// alerts are the alerts of keys, in order.
	alerts []*alert.Alert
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
		group:       m.group,
		receiver:    m.receiver,
		groupLabels: m.groupLabels,
		tmpl:        m.tmpl,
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
		if i < len(m.alerts) {
			sub.alerts = append(sub.alerts, m.alerts[i])
		}
	}
	return sub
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
	// noResolved: the target gets no message when an alert resolves.
	noResolved bool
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
	// The deployment's choice for a channel wins over the cluster's switch.
	noResolved := func(channel *bool) bool {
		if channel != nil {
			return !*channel
		}
		return !st.SendResolved && !s.o.SendResolved
	}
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
					id:         ch.rec.ID,
					name:       ch.displayName(),
					m:          s.tgMessenger(c),
					chatID:     formatTGID(ch.link.ChatID),
					sendOnly:   !ch.receives(),
					noResolved: noResolved(ch.sendResolved),
				})
			}
		case ChannelMattermost:
			if !ch.mmAlertReady() {
				continue
			}
			if mc, _, botID, merr := s.mmClientForChannel(data, ch); merr == nil {
				targets = append(targets, deliveryTarget{
					id:         ch.rec.ID,
					name:       ch.displayName(),
					m:          &mmMessenger{c: mc, botUserID: botID, editInterval: s.mmEditInterval()},
					chatID:     ch.mmCfg.ChannelID,
					noResolved: noResolved(ch.sendResolved),
				})
			}
		}
	}
	if !hasTGTarget && fallbackChat != 0 && deliveryAllowsChannel(st.Delivery, ChannelTelegram) {
		if c, cerr := s.clientCtx(ctx, cluster); cerr == nil {
			targets = append(targets, deliveryTarget{
				id:         ChannelTelegram,
				name:       "Telegram",
				m:          s.tgMessenger(c),
				chatID:     formatTGID(fallbackChat),
				noResolved: noResolved(s.channelFileSendResolved(cluster, ChannelTelegram, ChannelTelegram)),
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

func isDupChannelFailure(rt *runtime, chID, kind, state, errMsg string) bool {
	for i := len(rt.Deliveries) - 1; i >= 0; i-- {
		prev := rt.Deliveries[i]
		if prev.ChannelID == chID {
			return prev.Result == "failed" && prev.Kind == kind && prev.State == state && prev.Error == errMsg
		}
	}
	return false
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
		rule := st.Rules[e.Kind]
		if !oneTimeKind(e.Kind) || !rule.Enabled || !rule.matches(e.Namespace) || len(rt.Open) >= maxOpen {
			continue
		}
		k := (Finding{Kind: e.Kind, Namespace: e.Namespace, Name: e.Name, Resource: e.FindingID}).key()
		o := rt.Open[k]
		if o == nil {
			o = &Open{Kind: e.Kind, Namespace: e.Namespace, Name: e.Name, FindingID: e.FindingID, FirstSeen: e.At}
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

func oneTimeKind(kind string) bool {
	return kind == KindSecurity || kind == KindSecurityFinding
}
