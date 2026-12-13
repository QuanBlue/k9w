package alerts

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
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
			if serr == nil && s.hasEnabledAlertTarget(snap.Data, cluster, st) {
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
	var found []Finding
	failed := map[string]string{}
	if s.o.Client != nil {
		cs, err := s.o.Client(cluster)
		if err != nil {
			for _, k := range Kinds {
				if k != KindSecurity && st.Rules[k].Enabled {
					failed[k] = "no Kubernetes client"
				}
			}
		} else {
			cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
			defer cancel()
			found, failed = checker{cluster: cluster, cs: cs, volumes: s.volumesFor(cluster), now: s.now()}.collect(cctx, st)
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
	if rt.Open == nil {
		rt.Open = map[string]*Open{}
	}
	rt.Status.RuleErrors = failed
	seen := map[string]bool{}
	for _, f := range found {
		k := f.key()
		seen[k] = true
		o := rt.Open[k]
		if o == nil {
			if len(rt.Open) >= maxOpen {
				continue
			}
			o = &Open{Kind: f.Kind, Namespace: f.Namespace, Name: f.Name, FirstSeen: now}
			rt.Open[k] = o
		}
		o.Detail, o.LastSeen, o.Resolved = f.Detail, now, false
	}
	for k, o := range rt.Open {
		if o.Kind == KindSecurity {
			continue
		}
		switch {
		case !st.Rules[o.Kind].Enabled || !st.Rules[o.Kind].matches(o.Namespace):
			delete(rt.Open, k) // the admin stopped asking: not a resolution
		case seen[k] || failed[o.Kind] != "":
		case now.Sub(o.LastSeen) < s.o.ResolveAfter:
			// A looping container is briefly well between two starts.
		case o.Sent.IsZero():
			delete(rt.Open, k) // gone before anyone was told
		default:
			o.Resolved = true
		}
	}
}

// alertItem is one resource line inside a grouped alert message.
type alertItem struct {
	target string
	detail string
	// ns and name are the object, for the links.
	ns, name string
}

// message is one grouped message about to be sent.
type message struct {
	id          string
	cluster     string
	displayName string
	kind        string
	state       string
	keys        []string
	items       []alertItem
	lines       []string
	// base is the address of the cluster in k9w; "" when there is none to link to.
	base string
}

const maxLines = 20

// due groups what must be told now for cluster: per kind, new alerts once the
// window of the first one has passed, reminders, and resolutions.
func (s *Service) due(cluster string, rt *runtime, st Settings) []message {
	now := s.now()
	info := s.clusterInfo(cluster)
	repeat := time.Duration(st.RepeatHours) * time.Hour
	type group struct {
		keys   []string
		oldest time.Time
	}
	groups := map[[2]string]*group{}
	add := func(kind, state, key string, since time.Time) {
		g := groups[[2]string{kind, state}]
		if g == nil {
			g = &group{oldest: since}
			groups[[2]string{kind, state}] = g
		}
		g.keys = append(g.keys, key)
		if since.Before(g.oldest) {
			g.oldest = since
		}
	}
	for k, o := range rt.Open {
		switch {
		case o.Resolved:
			add(o.Kind, "resolved", k, now)
		case o.Sent.IsZero():
			add(o.Kind, "firing", k, o.FirstSeen)
		case o.Kind != KindSecurity && now.Sub(o.Sent) >= repeat:
			add(o.Kind, "repeat", k, o.Sent)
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
			m := message{id: randomText(8), cluster: cluster, displayName: info.DisplayName, kind: kind, state: state, keys: g.keys, base: s.linkFor(cluster)}
			for _, k := range g.keys {
				o := rt.Open[k]
				target := o.Name
				if o.Namespace != "" {
					target = o.Namespace + "/" + o.Name
				}
				detail := ""
				line := target
				if o.Detail != "" && state != "resolved" {
					detail = o.Detail
					line += ": " + o.Detail
				}
				m.items = append(m.items, alertItem{target: target, detail: detail, ns: o.Namespace, name: o.Name})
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
	if m.base != "" && len(m.items) > 1 {
		if linked, n := m.render(true); n == shown {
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
	var tail string
	if footer := formatFooter("", m.cluster, m.displayName); footer != "" {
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
		if p := objectPath(m.kind, it.ns, it.name); links && p != "" {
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

// flush takes the events other replicas left for cluster, then sends what is
// due within cluster's hourly limit across every enabled alert channel.
// fallbackChat is used only by internal unit tests that invoke flush directly without linking.
func (s *Service) flush(ctx context.Context, cluster string, st Settings, fallbackChat int64) {
	var due []message
	rk := clusterKey(cluster, keyRuntime)
	err := mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
		due = nil
		changed := s.takeInbox(rt, st)
		now := s.now()
		rt.Sent = slices.DeleteFunc(rt.Sent, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
		all := s.due(cluster, rt, st)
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
	if len(due) == 0 {
		return
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		s.log.Warn("alerts: cannot read channels for delivery", "cluster", cluster, "err", err)
		return
	}
	chs, err := s.channelsFromData(snap.Data, cluster)
	if err != nil {
		s.log.Warn("alerts: cannot read channels for delivery", "cluster", cluster, "err", err)
		return
	}

	type deliveryTarget struct {
		id     string
		name   string
		m      messenger
		chatID string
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
					id:     ch.rec.ID,
					name:   ch.displayName(),
					m:      s.tgMessenger(c),
					chatID: formatTGID(ch.link.ChatID),
				})
			}
		case ChannelMattermost:
			if !ch.mmAlertReady() {
				continue
			}
			if mc, _, botID, merr := s.mmClientForChannel(snap.Data, ch); merr == nil {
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
	if len(targets) == 0 {
		return
	}
	for _, m := range due {
		var buttons []button
		if m.state != "resolved" && st.Chat && s.aiOnFor(cluster) {
			buttons = append(buttons, button{Text: "Ask AI", Data: "ask:" + m.id})
		}
		if u := s.pageFor(cluster, alertPath(m.kind, m.items)); u != "" {
			buttons = append(buttons, button{Text: "Open in k9w", URL: u})
		}
		type chAttempt struct {
			tgt deliveryTarget
			err error
		}
		var (
			anySent   bool
			attempts  []chAttempt
			mmPostIDs []string
		)
		htmlBody := m.html()
		for _, tgt := range targets {
			pid, sendErr := tgt.m.Send(ctx, tgt.chatID, tgt.m.FromHTML(htmlBody), "", buttons)
			if ctx.Err() != nil {
				return
			}
			attempts = append(attempts, chAttempt{tgt: tgt, err: sendErr})
			if sendErr != nil {
				if tgt.m.Kind() == ChannelTelegram {
					s.log.Warn("alerts: cannot send to Telegram", "cluster", cluster, "channelId", tgt.id, "channel", tgt.name, "err", sendErr)
				} else {
					s.log.Warn("alerts: cannot send to Mattermost", "cluster", cluster, "channelId", tgt.id, "channel", tgt.name, "err", sendErr)
				}
				continue
			}
			anySent = true
			if tgt.m.Kind() == ChannelMattermost && pid != "" {
				mmPostIDs = append(mmPostIDs, pid)
			}
		}
		serr := mutate(ctx, s.o.Backend, rk, func(rt *runtime) error {
			if !anySent {
				logged := false
				for _, att := range attempts {
					errMsg := att.err.Error()
					// The same failure on the same channel at every tick is one line of the log.
					dup := false
					for i := len(rt.Deliveries) - 1; i >= 0; i-- {
						prev := rt.Deliveries[i]
						if prev.ChannelID == att.tgt.id {
							dup = prev.Result == "failed" && prev.Error == errMsg
							break
						}
					}
					if !dup {
						s.logDelivery(rt, m.deliveryFor(att.tgt.id, att.tgt.name, att.tgt.m.Kind(), "failed", errMsg))
						logged = true
					}
				}
				if !logged {
					return errKeep
				}
				return nil
			}
			now := s.now()
			rt.Sent = append(rt.Sent, now)
			for _, att := range attempts {
				if att.err != nil {
					s.logDelivery(rt, m.deliveryFor(att.tgt.id, att.tgt.name, att.tgt.m.Kind(), "failed", att.err.Error()))
				} else {
					s.logDelivery(rt, m.deliveryFor(att.tgt.id, att.tgt.name, att.tgt.m.Kind(), "sent", ""))
				}
			}
			for _, pid := range mmPostIDs {
				items := m.lines
				if len(items) > 10 {
					items = items[:10]
				}
				rt.MMAlerts = append(rt.MMAlerts, mmAlertPost{
					PostID: pid, DeliveryID: m.id, Kind: m.kind, Items: slices.Clone(items), Path: alertPath(m.kind, m.items),
				})
				if n := len(rt.MMAlerts) - maxDeliveries; n > 0 {
					rt.MMAlerts = rt.MMAlerts[n:]
				}
			}
			for _, k := range m.keys {
				o := rt.Open[k]
				switch {
				case o == nil:
				case m.state == "resolved" && o.Resolved, o.Kind == KindSecurity:
					delete(rt.Open, k)
				default:
					o.Sent = now
				}
			}
			return nil
		})
		if serr != nil {
			s.log.Warn("alerts: cannot record a sent message", "cluster", cluster, "err", serr)
		}
		if !anySent {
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
