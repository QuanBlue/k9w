package alerts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
)

// The incoming side: long polling (one poller per unique bot token), the /link
// code (which routes to the cluster that issued it), and questions of each
// linked group. Every unlinked chat is ignored but for a "not linked" answer,
// at most once a day per bot.

const (
	askTimeout      = 6 * time.Minute // an answer investigates to the end, in one turn
	notLinkedText   = "This chat is not linked to k9w."
	notLinkedHTML   = "ℹ️ <b>Chat not linked</b>\nThis chat is not linked to k9w.\nLink it from k9w Admin with <code>/link &lt;code&gt;</code>."
	invalidCodeHTML = "⚠️ <b>Invalid link code</b>\nThat code is invalid or expired.\nGenerate a new one in k9w Admin."
	chatOffHTML     = "ℹ️ <b>Assistant disabled</b>\nQuestions are turned off for this group.\nEnable group chat in k9w Admin to ask here."
	busyHTML        = "⏳ <b>Assistant is busy</b>\nStill working on earlier questions.\nTry again in a moment."
)

// botSelf is the identity of one bot, from getMe.
type botSelf struct {
	id   int64
	name string
}

// ask is a question waiting for the assistant.
type ask struct {
	cluster       string
	chat, replyTo int64
	conv          string
	text, data    string
	// path is the page of the alert the question is about ("": the start page).
	path     string
	user     tgUser
	botName  string
	botHash  string
	private  bool
	username string
	client   *client
}

// pollToken reads updates for one bot token until ctx ends. A leader losing
// its claim, or every cluster dropping this token, cancels ctx.
func (s *Service) pollToken(ctx context.Context, tok, tokHash string, getClusters func() []string) {
	var self botSelf
	var c *client
	backoff := time.Second
	for ctx.Err() == nil {
		var err error
		if c == nil {
			if c, err = newClient(s.o.APIBase, tok, s.o.HTTPClient); err == nil {
				var me tgUser
				if me, err = c.getMe(ctx); err == nil {
					self = botSelf{id: me.ID, name: me.Username}
					if cerr := c.setMyCommands(ctx); cerr != nil && ctx.Err() == nil {
						s.log.Warn("alerts: cannot register bot commands", "err", cerr)
					}
					s.resumeShown(ctx, c, tokHash)
				} else {
					c = nil
				}
			}
		}
		if err == nil {
			err = s.pollOnce(ctx, c, tokHash, self, getClusters())
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			backoff = time.Second
			continue
		}
		s.log.Warn("alerts: polling Telegram failed", "err", err)
		s.setBotStatus(ctx, tokHash, self.name, err)
		var ae *apiError
		if !errors.As(err, &ae) || ae.Code == http.StatusUnauthorized || ae.Code == http.StatusNotFound {
			c = nil
		}
		wait := backoff
		if ae != nil && ae.RetryAfter > wait {
			wait = ae.RetryAfter
		}
		backoff = min(backoff*2, time.Minute)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (s *Service) setBotStatus(ctx context.Context, tokHash, botName string, perr error) {
	err := mutate(ctx, s.o.Backend, botKey(tokHash), func(bs *botState) error {
		now := s.now().UTC()
		bs.Replica = s.o.Replica
		if botName != "" {
			bs.BotName = botName
		}
		if perr != nil {
			bs.LastError, bs.LastErrAt = perr.Error(), now
		} else {
			bs.LastPoll, bs.LastError, bs.LastErrAt = now, "", time.Time{}
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot write the status", "err", err)
	}
}

// pollOnce is one getUpdates for one bot token and what it brought. The offset
// is stored before updates are handled: a message is answered at most once.
func (s *Service) pollOnce(ctx context.Context, c *client, tokHash string, self botSelf, clusterIDs []string) error {
	bk := botKey(tokHash)
	bs, err := read[botState](ctx, s.o.Backend, bk)
	if err != nil {
		return err
	}
	updates, err := c.getUpdates(ctx, bs.Offset, s.o.PollTimeout)
	if err != nil {
		return err
	}
	s.setBotStatus(ctx, tokHash, self.name, nil)
	if len(updates) == 0 {
		return nil
	}
	next := bs.Offset
	for _, u := range updates {
		next = max(next, u.UpdateID+1)
	}
	if err := mutate(ctx, s.o.Backend, bk, func(bs *botState) error { bs.Offset = next; return nil }); err != nil {
		return err
	}
	for _, u := range updates {
		switch {
		case u.Message != nil:
			s.onMessage(ctx, c, tokHash, self, u.Message, clusterIDs)
		case u.Callback != nil:
			s.onCallback(ctx, c, tokHash, self, u.Callback, clusterIDs)
		}
	}
	return nil
}

func (s *Service) reply(ctx context.Context, c *client, chat, replyTo int64, html string) {
	if _, err := c.send(ctx, chat, html, replyTo, nil); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot reply in Telegram", "err", err)
	}
}

// replyWithLink posts html with an inline keyboard URL button pointing to path
// in k9w when Telegram accepts the host, or appends a plain <a href> link when
// the button would be rejected (e.g. localhost or bare IP addresses).
func (s *Service) replyWithLink(ctx context.Context, c *client, chat, replyTo int64, html, path, label string) {
	href, buttonOK := s.appPageURL(path)
	var buttons []button
	if href != "" {
		if buttonOK {
			buttons = []button{{Text: label, URL: href}}
		} else {
			html += "\n<a href=\"" + escape(href) + "\">" + escape(label) + "</a>"
		}
	}
	if _, err := c.send(ctx, chat, html, replyTo, buttons); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot reply in Telegram", "err", err)
	}
}

// notLinked answers a chat that is not linked to any cluster on this bot, once a day.
func (s *Service) notLinked(ctx context.Context, tokHash string, c *client, chat int64) {
	send := false
	key := strconv.FormatInt(chat, 10)
	err := mutate(ctx, s.o.Backend, botKey(tokHash), func(bs *botState) error {
		now := s.now()
		send = false
		if at, ok := bs.NotLinked[key]; ok && now.Sub(at) < 24*time.Hour {
			return errKeep
		}
		if bs.NotLinked == nil {
			bs.NotLinked = map[string]time.Time{}
		}
		for k, at := range bs.NotLinked {
			if now.Sub(at) >= 24*time.Hour {
				delete(bs.NotLinked, k)
			}
		}
		// Full: say nothing rather than forget who was answered.
		if len(bs.NotLinked) >= maxNotLinked {
			return errKeep
		}
		bs.NotLinked[key] = now
		send = true
		return nil
	})
	if err == nil && send {
		s.reply(ctx, c, chat, 0, notLinkedHTML)
	}
}

// command splits "/cmd@bot rest". ok is false for a command of another bot.
func command(text, botName string) (cmd, rest string, ok bool) {
	if !strings.HasPrefix(text, "/") {
		return "", "", false
	}
	head, rest, _ := strings.Cut(text, " ")
	if i := strings.IndexByte(head, '\n'); i >= 0 {
		head, rest = head[:i], head[i+1:]+" "+rest
	}
	head, at, has := strings.Cut(head, "@")
	if has && !strings.EqualFold(at, botName) {
		return "", "", false
	}
	return strings.ToLower(head), strings.TrimSpace(rest), true
}

// mention removes "@bot" from text and reports whether it was there.
func mention(text, botName string) (string, bool) {
	if botName == "" {
		return text, false
	}
	want := "@" + strings.ToLower(botName)
	fields := strings.Fields(text)
	found := false
	kept := fields[:0]
	for _, f := range fields {
		low := strings.ToLower(f)
		if tail := strings.TrimPrefix(low, want); tail != low && strings.Trim(tail, ",.:;!?") == "" {
			found = true
			continue
		}
		kept = append(kept, f)
	}
	return strings.Join(kept, " "), found
}

// alertCluster parses "[<cluster>]" from an alert message's first line.
func alertCluster(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	i := strings.IndexByte(line, '[')
	j := strings.IndexByte(line, ']')
	if i >= 0 && j > i+1 {
		return line[i+1 : j]
	}
	return ""
}

func (s *Service) onMessage(ctx context.Context, c *client, tokHash string, self botSelf, m *tgMessage, clusterIDs []string) {
	snap, err := s.loadSnap(ctx)
	if err != nil {
		s.log.Warn("alerts: cannot read the linked groups", "err", err)
		return
	}
	links := map[string]Link{}
	var linkedClusters []string
	for _, cid := range clusterIDs {
		l, lerr := decode[Link](snap.Data, clusterKey(cid, keyLink))
		if lerr != nil {
			s.log.Warn("alerts: cannot read the linked group", "cluster", cid, "err", lerr)
			continue
		}
		links[cid] = l
		if l.ChatID != 0 && m.Chat.ID == l.ChatID {
			linkedClusters = append(linkedClusters, cid)
		}
	}
	if m.MigrateToChatID != 0 {
		// The group became a supergroup: update every cluster linked to it.
		for _, cid := range linkedClusters {
			_ = mutate(ctx, s.o.Backend, clusterKey(cid, keyLink), func(l *Link) error {
				l.ChatID = m.MigrateToChatID
				return nil
			})
		}
		return
	}
	if m.From == nil || strings.TrimSpace(m.Text) == "" {
		return
	}
	if m.Chat.Type == "private" {
		// Accept private messages only when chat.type is "private", chat.id
		// equals from.id, and the sender is a real person (never a bot or
		// GroupAnonymousBot).
		if m.From.IsBot || m.Chat.ID != m.From.ID {
			return
		}
		if ok, first := s.direct.allow(m.From.ID, s.now()); !ok {
			if first {
				s.reply(ctx, c, m.Chat.ID, m.MessageID, formatRateLimited(fmt.Sprintf("You may send %d messages a minute. Try again shortly.", directPerMinute)))
			}
			return
		}
		s.onPrivateMessage(ctx, c, tokHash, self, m, clusterIDs)
		return
	}
	if m.From.IsBot && m.From.Username != "GroupAnonymousBot" {
		return
	}
	cmd, rest, isCmd := command(strings.TrimSpace(m.Text), self.name)
	if isCmd && cmd == "/pair" {
		// Never accept /pair in a group: the code was shown to everyone there.
		s.onGroupPair(ctx, c, self, m, rest, len(linkedClusters) > 0)
		return
	}
	if isCmd && cmd == "/link" && (m.Chat.Type == "group" || m.Chat.Type == "supergroup") && rest != "" {
		// First check if the code matches any cluster sharing this bot token.
		for _, cid := range clusterIDs {
			l := links[cid]
			if l.CodeHash == "" || !s.now().Before(l.CodeExpires) {
				continue
			}
			ok, uerr := s.useCode(ctx, cid, rest, m.Chat, strconv.FormatInt(m.From.ID, 10), false)
			if uerr != nil {
				s.log.Warn("alerts: cannot link the group", "cluster", cid, "err", uerr)
				return
			}
			if ok {
				if l.ChatID != 0 && l.ChatID != m.Chat.ID {
					s.forget(ctx, cid)
				}
				s.o.Audit.Record(audit.Event{
					Time: s.now(), User: "telegram", Action: audit.TelegramLink, Resource: "alerts",
					Name: auditName(m.Chat.Title), Outcome: audit.Success,
					Detail: fmt.Sprintf("cluster=%s group=%d tg_user=%d", cid, m.Chat.ID, m.From.ID),
				})
				info := s.clusterInfo(cid)
				s.reply(ctx, c, m.Chat.ID, m.MessageID, formatLinked(cid, info.DisplayName))
				return
			}
		}
		// No cluster matched: count a wrong attempt against every active pending code.
		for _, cid := range clusterIDs {
			l := links[cid]
			if l.CodeHash != "" && s.now().Before(l.CodeExpires) {
				_, _ = s.useCode(ctx, cid, rest, m.Chat, strconv.FormatInt(m.From.ID, 10), true)
			}
		}
		if len(linkedClusters) > 0 {
			s.replyWithLink(ctx, c, m.Chat.ID, m.MessageID, invalidCodeHTML, pathAdminClusters, "Open k9w Admin")
			return
		}
	}
	if len(linkedClusters) == 0 {
		s.notLinked(ctx, tokHash, c, m.Chat.ID)
		return
	}

	toBot := m.ReplyTo != nil && m.ReplyTo.From != nil && m.ReplyTo.From.ID == self.id
	var text string
	switch {
	case isCmd && cmd == "/ask":
		text = rest
		if text == "" {
			s.sendHelp(ctx, c, self, m, linkedClusters)
			return
		}
	case isCmd && (cmd == "/new" || cmd == "/reset"):
		target := linkedClusters[0]
		question := strings.TrimSpace(rest)
		if len(linkedClusters) > 1 {
			if head, tail, ok := strings.Cut(question, " "); ok && slices.Contains(linkedClusters, head) {
				target, question = head, strings.TrimSpace(tail)
			} else if slices.Contains(linkedClusters, question) {
				target, question = question, ""
			}
		}
		if err := mutate(ctx, s.o.Backend, clusterKey(target, keyRuntime), func(rt *runtime) error {
			if rt.ActiveConv == "" && rt.ActiveAt.IsZero() {
				return errKeep
			}
			rt.ActiveConv = ""
			rt.ActiveAt = time.Time{}
			return nil
		}); err != nil {
			s.log.Warn("alerts: cannot reset the conversation", "cluster", target, "err", err)
		}
		if question == "" {
			s.reply(ctx, c, m.Chat.ID, m.MessageID, "🔄 <b>Started a new conversation</b>\nCluster: <code>"+escape(target)+"</code>\nYour next question starts fresh.")
			return
		}
		s.enqueue(ctx, c, ask{cluster: target, chat: m.Chat.ID, replyTo: m.MessageID, text: question, user: *m.From, botName: self.name, botHash: tokHash})
		return
	case isCmd && cmd == "/secret":
		if ok, first := s.direct.allow(m.From.ID, s.now()); !ok {
			if first {
				s.reply(ctx, c, m.Chat.ID, m.MessageID, formatRateLimited(fmt.Sprintf("You may send %d requests a minute. Try again shortly.", directPerMinute)))
			}
			return
		}
		s.onGroupSecret(ctx, c, tokHash, self, m, linkedClusters, rest)
		return
	case isCmd && (cmd == "/help" || cmd == "/start"):
		s.sendHelp(ctx, c, self, m, linkedClusters)
		return
	case isCmd || strings.HasPrefix(m.Text, "/"):
		return
	default:
		t, mentioned := mention(m.Text, self.name)
		if !mentioned && !toBot {
			return
		}
		text = t
		if strings.TrimSpace(text) == "" {
			s.sendHelp(ctx, c, self, m, linkedClusters)
			return
		}
	}
	if _, isOTP := otpOf(strings.TrimSpace(text)); isOTP {
		// A sign-in code meant for the private chat: it never reaches the assistant.
		s.onGroupCode(ctx, c, self, m)
		return
	}
	target := linkedClusters[0]
	var conv, data string
	if toBot {
		for _, cid := range linkedClusters {
			rt, rerr := decode[runtime](snap.Data, clusterKey(cid, keyRuntime))
			if rerr != nil {
				continue
			}
			for _, th := range rt.Threads {
				if th.Message == m.ReplyTo.MessageID {
					target, conv = cid, th.Conv
				}
			}
		}
		if conv == "" {
			if tagged := alertCluster(m.ReplyTo.Text); tagged != "" && slices.Contains(linkedClusters, tagged) {
				target = tagged
			}
			data = clipRunes(m.ReplyTo.Text, 3000)
		}
	} else {
		if len(linkedClusters) > 1 {
			if head, tail, ok := strings.Cut(strings.TrimSpace(text), " "); ok && strings.TrimSpace(tail) != "" && slices.Contains(linkedClusters, head) {
				target, text = head, strings.TrimSpace(tail)
			}
		}
		if rt, rerr := decode[runtime](snap.Data, clusterKey(target, keyRuntime)); rerr == nil {
			if rt.ActiveConv != "" && !rt.ActiveAt.IsZero() && s.now().Sub(rt.ActiveAt) < activeConvTTL {
				conv = rt.ActiveConv
			}
		}
	}
	s.enqueue(ctx, c, ask{cluster: target, chat: m.Chat.ID, replyTo: m.MessageID, conv: conv, text: text, data: data, user: *m.From, botName: self.name, botHash: tokHash})
}

func (s *Service) onCallback(ctx context.Context, c *client, tokHash string, self botSelf, cb *tgCallback, clusterIDs []string) {
	answer := func(text string) {
		if err := c.answerCallback(ctx, cb.ID, text); err != nil && ctx.Err() == nil {
			s.log.Warn("alerts: cannot answer a button", "err", err)
		}
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		s.log.Warn("alerts: cannot read store for callback", "err", err)
		answer("Temporary error reading k9w state. Try again.")
		return
	}
	if cb.Message == nil {
		answer(notLinkedText)
		return
	}
	isPrivate := cb.Message.Chat.Type == "private"
	if isPrivate {
		if cb.From.IsBot || cb.Message.Chat.ID != cb.From.ID {
			answer("")
			return
		}
		if strings.HasPrefix(cb.Data, "secpick:") {
			s.onSecretPickCallback(ctx, c, tokHash, self, cb, clusterIDs, true, answer)
			return
		}
		if strings.HasPrefix(cb.Data, "pnew:") {
			_ = s.ClearPrivateConv(ctx, cb.From.ID, tokHash)
			answer("Started a new private conversation")
			return
		}
		answer("")
		return
	}
	var linkedClusters []string
	for _, cid := range clusterIDs {
		if l, lerr := decode[Link](snap.Data, clusterKey(cid, keyLink)); lerr == nil && l.ChatID != 0 && cb.Message.Chat.ID == l.ChatID {
			linkedClusters = append(linkedClusters, cid)
		}
	}
	if len(linkedClusters) == 0 {
		answer(notLinkedText)
		return
	}
	if strings.HasPrefix(cb.Data, "secpick:") {
		s.onSecretPickCallback(ctx, c, tokHash, self, cb, linkedClusters, false, answer)
		return
	}
	if clusterID, ok := strings.CutPrefix(cb.Data, "new:"); ok {
		if !slices.Contains(linkedClusters, clusterID) {
			answer(notLinkedText)
			return
		}
		if err := mutate(ctx, s.o.Backend, clusterKey(clusterID, keyRuntime), func(rt *runtime) error {
			if rt.ActiveConv == "" && rt.ActiveAt.IsZero() {
				return errKeep
			}
			rt.ActiveConv = ""
			rt.ActiveAt = time.Time{}
			return nil
		}); err != nil {
			s.log.Warn("alerts: cannot reset the conversation", "cluster", clusterID, "err", err)
		}
		answer("Started a new conversation")
		return
	}
	id, ok := strings.CutPrefix(cb.Data, "ask:")
	if !ok {
		answer("")
		return
	}
	for _, cid := range linkedClusters {
		rt, rerr := decode[runtime](snap.Data, clusterKey(cid, keyRuntime))
		if rerr != nil {
			continue
		}
		if i := slices.IndexFunc(rt.Deliveries, func(d Delivery) bool { return d.ID == id }); i >= 0 {
			d := rt.Deliveries[i]
			answer("Looking into it…")
			s.enqueue(ctx, c, ask{
				cluster: cid, chat: cb.Message.Chat.ID, replyTo: cb.Message.MessageID, user: cb.From,
				text: "Analyse this alert: what is wrong, the likely cause, and what to do about it.",
				data: kindTitles[d.Kind] + " alert:\n" + strings.Join(d.Items, "\n"),
				path: d.Path, botName: self.name, botHash: tokHash,
			})
			return
		}
	}
	answer("This alert is too old to analyse. Ask with /ask.")
}

// auditName makes a display name or a chat title fit an audit line.
func auditName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r <= ' ' || r == 0x7f || r == '/' || r == '%' || r == '\\' {
			return '_'
		}
		return r
	}, clipRunes(s, 60))
	if s == "." || s == ".." {
		return "_"
	}
	return s
}

// record audits one question: who asked, from which chat, how long it was and
// which tools ran. Neither the question nor the answer is logged.
func (s *Service) record(q ask, outcome audit.Outcome, tools []string, reason string) {
	user := "telegram"
	var detail string
	if q.private {
		user = q.username
		detail = fmt.Sprintf("cluster=%s tg_user=%d private=true len=%d", q.cluster, q.user.ID, len([]rune(q.text)))
	} else {
		detail = fmt.Sprintf("cluster=%s tg_user=%d group=%d len=%d", q.cluster, q.user.ID, q.chat, len([]rune(q.text)))
	}
	if reason != "" {
		detail += " reason=" + reason
	}
	if len(tools) > 0 {
		detail += " tools="
		for i, t := range tools {
			if len(detail)+len(t) > 150 {
				detail += ",more"
				break
			}
			if i > 0 {
				detail += ","
			}
			detail += t
		}
	}
	s.o.Audit.Record(audit.Event{
		Time: s.now(), User: user, Action: audit.TelegramQuestion, Resource: "alerts",
		Name: auditName(q.user.display()), Outcome: outcome, Detail: detail,
	})
}

// clusterAssistant is optionally implemented by Assistant when AI availability
// and models vary per cluster.
type clusterAssistant interface {
	ModelsFor(cluster string) []string
	EnabledFor(cluster string) bool
}

// aiOn reports whether a group's questions can be answered globally now.
func (s *Service) aiOn() bool { return s.o.AI != nil && (s.o.AIOn == nil || s.o.AIOn()) }

// aiOnFor reports whether questions can be answered on cluster now.
func (s *Service) aiOnFor(cluster string) bool {
	if !s.aiOn() {
		return false
	}
	if ca, ok := s.o.AI.(clusterAssistant); ok {
		return ca.EnabledFor(cluster)
	}
	return true
}

func (s *Service) modelsFor(cluster string) []string {
	if ca, ok := s.o.AI.(clusterAssistant); ok {
		return ca.ModelsFor(cluster)
	}
	return s.o.AI.Models()
}

func (s *Service) enqueue(ctx context.Context, c *client, q ask) {
	q.client = c
	st, err := s.Settings(ctx, q.cluster)
	if err != nil {
		s.log.Warn("alerts: cannot read the settings", "cluster", q.cluster, "err", err)
		s.record(q, audit.Failure, nil, "settings_error")
		s.reply(ctx, c, q.chat, q.replyTo, formatAskError("Could not read settings for this cluster. Try again in a moment.", ""))
		return
	}
	// The chat switch of the cluster also covers private questions: they send the
	// same cluster data through Telegram.
	if !s.aiOnFor(q.cluster) || !st.Chat {
		s.record(q, audit.Denied, nil, "chat_off")
		if q.private {
			s.reply(ctx, c, q.chat, q.replyTo, privateChatOffHTML)
		} else {
			s.replyWithLink(ctx, c, q.chat, q.replyTo, chatOffHTML, pathAdminClusters, "Open k9w Admin")
		}
		return
	}
	if ok, first, why := s.limiterFor(q.cluster).allow(q.user.ID, s.now()); !ok {
		s.record(q, audit.Denied, nil, "rate_limited")
		if first {
			s.reply(ctx, c, q.chat, q.replyTo, formatRateLimited(why))
		}
		return
	}
	select {
	case s.asks <- q:
	default:
		s.record(q, audit.Denied, nil, "busy")
		s.reply(ctx, c, q.chat, q.replyTo, busyHTML)
	}
}

// answer takes the questions one at a time. When ctx ends (leader handoff or
// shutdown), any questions still waiting in the queue receive an error note so
// they never vanish silently.
func (s *Service) answer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			s.drainAsks()
			return
		case q := <-s.asks:
			s.answerOne(ctx, q)
		}
	}
}

func (s *Service) drainAsks() {
	dctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	for {
		select {
		case q := <-s.asks:
			s.log.Warn("alerts: queued question interrupted by shutdown or leader handoff", "cluster", q.cluster)
			s.record(q, audit.Failure, nil, "interrupted")
			c := q.client
			if c == nil {
				c, _ = s.clientCtx(dctx, q.cluster)
			}
			if c != nil {
				info := s.clusterInfo(q.cluster)
				footer := formatFooter("k9w AI", q.cluster, info.DisplayName)
				s.deliverError(dctx, c, q, 0, formatAskError("This k9w replica restarted or handed over before your question started. Try again.", footer))
			}
		default:
			return
		}
	}
}

// sendChunkWithFallback sends one formatted HTML chunk and, if Telegram still
// refuses it after sendAs's built-in retries, falls back to plain text.
func (s *Service) sendChunkWithFallback(ctx context.Context, c *client, chat int64, html string, replyTo int64, buttons []button) (int64, error) {
	id, err := c.send(ctx, chat, html, replyTo, buttons)
	if err == nil {
		return id, nil
	}
	s.log.Warn("alerts: formatted Telegram send failed; trying plain text", "err", err)
	return c.sendPlain(ctx, chat, plain(html), replyTo, nonURLButtons(buttons))
}

// deliverError replaces placeholderID (if any) or sends a new message with
// html; if that fails, it falls back to plain text, then to a minimal error note.
func (s *Service) deliverError(ctx context.Context, c *client, q ask, placeholderID int64, html string) bool {
	if placeholderID != 0 {
		if err := c.edit(ctx, q.chat, placeholderID, html, nil); err == nil {
			return true
		}
		if err := c.editRaw(ctx, q.chat, placeholderID, clipUnits(plain(html), maxMessage), false); err == nil {
			return true
		}
		c.deleteMessage(ctx, q.chat, placeholderID)
	}
	if _, err := s.sendChunkWithFallback(ctx, c, q.chat, html, q.replyTo, nil); err == nil {
		return true
	}
	if _, err := c.sendPlain(ctx, q.chat, deliveryFailedNote, 0, nil); err != nil {
		s.log.Warn("alerts: cannot send an answer", "cluster", q.cluster, "err", err)
		return false
	}
	return true
}

// deliverChunks delivers the final formatted answer: replacing placeholderID in
// place when it fits in one message, or sending all chunks and deleting the
// placeholder when multiple messages are needed. On send failure it falls back
// to plain text, then to a minimal error note so the chat is never left silent.
func (s *Service) deliverChunks(ctx context.Context, c *client, q ask, placeholderID int64, chunks []string, buttons []button) (sent []int64, delivered bool) {
	if len(chunks) == 1 && placeholderID != 0 {
		if err := c.edit(ctx, q.chat, placeholderID, chunks[0], buttons); err == nil {
			return []int64{placeholderID}, true
		} else {
			s.log.Warn("alerts: cannot edit placeholder with answer; sending new message", "cluster", q.cluster, "err", err)
		}
		id, err := s.sendChunkWithFallback(ctx, c, q.chat, chunks[0], q.replyTo, buttons)
		if err == nil {
			c.deleteMessage(ctx, q.chat, placeholderID)
			return []int64{id}, true
		}
		s.log.Warn("alerts: cannot send an answer", "cluster", q.cluster, "err", err)
		if err := c.editRaw(ctx, q.chat, placeholderID, deliveryFailedNote, false); err != nil {
			_, _ = c.sendPlain(ctx, q.chat, deliveryFailedNote, 0, nil)
		}
		return nil, false
	}

	replyTo := q.replyTo
	for i, chunk := range chunks {
		var btns []button
		if i == len(chunks)-1 {
			btns = buttons
		}
		id, err := s.sendChunkWithFallback(ctx, c, q.chat, chunk, replyTo, btns)
		if err != nil {
			s.log.Warn("alerts: cannot send an answer", "cluster", q.cluster, "err", err)
			break
		}
		sent = append(sent, id)
		replyTo = 0
	}
	if len(sent) > 0 {
		if placeholderID != 0 {
			c.deleteMessage(ctx, q.chat, placeholderID)
		}
		return sent, true
	}
	if placeholderID != 0 {
		if err := c.editRaw(ctx, q.chat, placeholderID, deliveryFailedNote, false); err == nil {
			return nil, false
		}
	}
	_, _ = c.sendPlain(ctx, q.chat, deliveryFailedNote, 0, nil)
	return nil, false
}

func (s *Service) resolveAskClient(ctx context.Context, q ask) (*client, error) {
	c, err := s.clientCtx(ctx, q.cluster)
	if err == nil {
		return c, nil
	}
	return q.client, err
}

func (s *Service) answerOne(ctx context.Context, q ask) {
	var (
		c             *client
		placeholderID int64
		prog          *progressTracker
		typing        sync.WaitGroup
		stopTyping    context.CancelFunc
	)
	info := s.clusterInfo(q.cluster)
	footer := formatFooter("k9w AI", q.cluster, info.DisplayName)

	defer func() {
		if r := recover(); r != nil {
			s.log.Error("alerts: panic while answering question", "cluster", q.cluster, "panic", fmt.Sprint(r))
			if prog != nil {
				prog.stop()
			}
			if stopTyping != nil {
				stopTyping()
				typing.Wait()
			}
			s.record(q, audit.Failure, nil, "panic")
			if c != nil {
				sendCtx, sendCancel := context.WithTimeout(context.WithoutCancel(ctx), finalSendTimeout)
				defer sendCancel()
				s.deliverError(sendCtx, c, q, placeholderID, formatAskError("Something went wrong inside the assistant. Try again.", footer))
			}
		}
	}()

	var clientErr error
	c, clientErr = s.resolveAskClient(ctx, q)
	if c == nil {
		s.log.Warn("alerts: cannot build Telegram client for answer", "cluster", q.cluster, "err", clientErr)
		s.record(q, audit.Failure, nil, "no_token")
		return
	}

	st, err := s.Settings(ctx, q.cluster)
	if err != nil {
		s.log.Warn("alerts: cannot read the settings", "cluster", q.cluster, "err", err)
		s.record(q, audit.Failure, nil, "settings_error")
		s.deliverError(ctx, c, q, 0, formatAskError("Could not read settings for this cluster. Try again in a moment.", footer))
		return
	}
	if !st.Chat || !s.aiOnFor(q.cluster) {
		s.record(q, audit.Denied, nil, "chat_off")
		off := chatOffHTML
		if q.private {
			off = privateChatOffHTML
		}
		s.deliverError(ctx, c, q, 0, off)
		return
	}
	var privAcct AccountInfo
	if q.private {
		tok, _, terr := s.token(ctx, q.cluster)
		if terr != nil || tokenHash(tok) != q.botHash {
			s.log.Warn("alerts: bot token changed while private question waited", "cluster", q.cluster, "err", terr)
			s.record(q, audit.Denied, nil, "bot_changed")
			s.deliverError(ctx, c, q, 0, formatAskError("This bot is no longer configured for cluster "+q.cluster+".", footer))
			return
		}
		p, acct, state, perr := s.checkPairedAccount(ctx, q.user.ID)
		if perr != nil || state != pairOK || p.Username != q.username {
			if perr != nil {
				s.log.Warn("alerts: cannot verify paired account for queued question", "cluster", q.cluster, "err", perr)
			}
			s.record(q, audit.Denied, nil, "account_unavailable")
			if state != pairOK {
				s.replyIfNotPaired(ctx, c, q.chat, q.replyTo, state)
			} else {
				s.deliverError(ctx, c, q, 0, accountInactiveHTML)
			}
			return
		}
		if _, ok, werr := s.windowValid(ctx, p, acct); werr != nil {
			s.log.Warn("alerts: cannot verify private window for queued question", "cluster", q.cluster, "err", werr)
			s.record(q, audit.Failure, nil, "store_error")
			s.deliverError(ctx, c, q, 0, privateUnavailableHTML)
			return
		} else if !ok {
			s.record(q, audit.Denied, nil, "session_locked")
			s.deliverError(ctx, c, q, 0, privateLockedHTML)
			return
		}
		privAcct = acct
	} else {
		link, lerr := read[Link](ctx, s.o.Backend, clusterKey(q.cluster, keyLink))
		if lerr != nil {
			s.log.Warn("alerts: cannot read linked group for queued question", "cluster", q.cluster, "err", lerr)
			s.record(q, audit.Failure, nil, "store_error")
			s.deliverError(ctx, c, q, 0, formatAskError("Could not read cluster link state. Try again in a moment.", footer))
			return
		}
		// The group may have been unlinked while the question waited.
		if link.ChatID != q.chat {
			s.record(q, audit.Denied, nil, "unlinked")
			s.deliverError(ctx, c, q, 0, notLinkedHTML)
			return
		}
	}
	if clientErr != nil {
		s.log.Warn("alerts: bot token unavailable for answer", "cluster", q.cluster, "err", clientErr)
		s.record(q, audit.Failure, nil, "no_token")
		s.deliverError(ctx, c, q, 0, formatAskError("The bot token for cluster "+q.cluster+" is not available.", footer))
		return
	}

	timeout := s.askTimeout()
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Send one placeholder right away and edit it in place as tool steps run.
	if pid, perr := c.send(actx, q.chat, thinkingHTML, q.replyTo, nil); perr == nil {
		placeholderID = pid
		prog = newProgressTracker(actx, c, q.chat, placeholderID, s.progressInterval(), s.log)
	} else if actx.Err() == nil {
		s.log.Warn("alerts: cannot send thinking placeholder", "cluster", q.cluster, "err", perr)
	}

	typing.Add(1)
	var tctx context.Context
	tctx, stopTyping = context.WithCancel(actx)
	go func() {
		defer typing.Done()
		for tctx.Err() == nil {
			c.typing(tctx, q.chat)
			select {
			case <-tctx.Done():
			case <-time.After(4 * time.Second):
			}
		}
	}()

	aiQ := Question{
		Cluster: q.cluster, Identity: st.Identity, PrivateSecrets: st.PrivateSecrets,
		Model: st.Model, Conv: q.conv, Text: q.text, Data: q.data,
		Asker: "telegram-" + strconv.FormatInt(q.user.ID, 10),
	}
	if prog != nil {
		aiQ.OnTool = prog.onTool
	}
	if !q.private {
		if p, ok, err := s.PairingByTG(actx, q.user.ID); err == nil && ok {
			aiQ.LanguageUser = p.Username
		}
	}
	if q.private {
		kid := privAcct.Identity()
		aiQ.PrivateUser = &kid
		aiQ.Asker = "telegram-user-" + privAcct.Username
	}

	a := s.o.AI.Ask(actx, aiQ)
	if prog != nil {
		prog.stop()
		prog = nil
	}
	stopTyping()
	typing.Wait()
	stopTyping = nil

	sendCtx, sendCancel := context.WithTimeout(context.WithoutCancel(ctx), finalSendTimeout)
	defer sendCancel()

	// 1. Leader handoff or replica shutdown cancelled the parent context.
	if ctx.Err() != nil {
		s.log.Warn("alerts: question interrupted by shutdown or leader handoff", "cluster", q.cluster, "err", ctx.Err())
		s.record(q, audit.Failure, a.Tools, "interrupted")
		s.deliverError(sendCtx, c, q, placeholderID, formatAskError("This k9w replica restarted or handed over while working on your question. Try again.", footer))
		return
	}

	// 2. Overall question timeout reached.
	if errors.Is(actx.Err(), context.DeadlineExceeded) || a.Code == "timeout" {
		s.log.Warn("alerts: question timed out", "cluster", q.cluster, "timeout", timeout, "tools", len(a.Tools))
		s.record(q, audit.Failure, a.Tools, "timeout")
		s.deliverError(sendCtx, c, q, placeholderID, formatAskError(fmt.Sprintf("The assistant timed out after %s. Try again or ask a narrower question.", formatDurationShort(timeout)), footer))
		return
	}

	// 3. Explicit assistant error or refusal.
	if a.End == ai.EndError || a.End == ai.EndRefusal {
		reason := strings.TrimSpace(a.Note)
		if reason == "" {
			reason = strings.TrimSpace(a.Text)
		}
		if reason == "" {
			reason = "The assistant could not complete this request. Try again."
		}
		code := a.Code
		if code == "" {
			code = a.End
		}
		outcome := audit.Failure
		switch code {
		case "forbidden", "blocked", "rate_limited":
			outcome = audit.Denied
		}
		s.log.Warn("alerts: assistant could not answer", "cluster", q.cluster, "code", code, "end", a.End)
		s.record(q, outcome, a.Tools, code)
		s.deliverError(sendCtx, c, q, placeholderID, formatAskError(ai.Redact(reason), footer))
		return
	}

	chunks := Render(a.Text)
	emptyErr := false
	if len(chunks) == 0 {
		if a.Proposal != nil {
			chunks = []string{"Here is the change you asked for."}
		} else {
			emptyErr = true
			chunks = []string{formatAskError("The assistant returned an empty response. Try again.", "")}
		}
	}
	chunks[len(chunks)-1] = appendTail(chunks[len(chunks)-1], "\n\n"+footer)

	var secretBtn *button
	if a.RefusedSecret != nil && st.PrivateSecrets && q.botName != "" && !q.user.IsBot {
		secretBtn = s.makeRefusalSecretButton(sendCtx, q, *a.RefusedSecret)
	}
	var buttons []button
	if secretBtn != nil {
		buttons = append(buttons, *secretBtn)
	}
	if u := s.pageFor(q.cluster, q.path); u != "" {
		buttons = append(buttons, button{Text: "Open in k9w", URL: u})
	}
	if q.private {
		buttons = append(buttons, button{Text: "New chat", Data: "pnew:" + q.cluster})
	} else {
		buttons = append(buttons, button{Text: "New chat", Data: "new:" + q.cluster})
	}

	sent, delivered := s.deliverChunks(sendCtx, c, q, placeholderID, chunks, buttons)
	if !delivered {
		s.record(q, audit.Failure, a.Tools, "send_failed")
		return
	}
	if emptyErr {
		s.record(q, audit.Failure, a.Tools, "empty_answer")
	} else {
		s.record(q, audit.Success, a.Tools, "")
	}

	if q.private && a.Proposal != nil && len(sent) > 0 {
		if _, err := s.sendProposal(sendCtx, c, q, a.Conv, a.Proposal); err != nil && sendCtx.Err() == nil {
			s.log.Warn("alerts: cannot send a proposal", "cluster", q.cluster, "err", err)
		}
	}
	if a.Conv == "" || len(sent) == 0 {
		return
	}
	if q.private {
		_ = s.SetPrivateConv(sendCtx, q.user.ID, q.botHash, q.cluster, a.Conv)
		return
	}
	if err := mutate(sendCtx, s.o.Backend, clusterKey(q.cluster, keyRuntime), func(rt *runtime) error {
		for _, id := range sent {
			rt.Threads = append(rt.Threads, thread{Message: id, Conv: a.Conv})
		}
		if n := len(rt.Threads) - maxThreads; n > 0 {
			rt.Threads = rt.Threads[n:]
		}
		rt.ActiveConv = a.Conv
		rt.ActiveAt = s.now()
		return nil
	}); err != nil {
		s.log.Warn("alerts: cannot remember the thread", "cluster", q.cluster, "err", err)
	}
}

// ---- rate limits ----

// directPerMinute bounds the private messages and /secret commands of one
// Telegram account. The first message past the limit receives one rate-limit
// notice per minute; further excess messages in the same minute are dropped.
const directPerMinute = 20

type directLimiter struct {
	mu    sync.Mutex
	start time.Time
	n     map[int64]int
}

func (l *directLimiter) allow(user int64, now time.Time) (ok, first bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n == nil || now.Sub(l.start) >= time.Minute {
		l.start, l.n = now, map[int64]int{}
	}
	l.n[user]++
	if l.n[user] <= directPerMinute {
		return true, false
	}
	return false, l.n[user] == directPerMinute+1
}

type limiter struct {
	mu               sync.Mutex
	perHour, perUser int
	group            []time.Time
	users            map[int64][]time.Time
	told             map[int64]time.Time
}

func newLimiter(perHour, perUser int) *limiter {
	return &limiter{perHour: perHour, perUser: perUser, users: map[int64][]time.Time{}, told: map[int64]time.Time{}}
}

// allow counts a question. When it refuses, first says whether the person has
// not been told in the last minute (a flood is not answered message by message).
func (l *limiter) allow(user int64, now time.Time) (ok, first bool, why string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	old := func(window time.Duration) func(time.Time) bool {
		return func(t time.Time) bool { return now.Sub(t) >= window }
	}
	l.group = slices.DeleteFunc(l.group, old(time.Hour))
	for u, ts := range l.users {
		if ts = slices.DeleteFunc(ts, old(time.Minute)); len(ts) == 0 {
			delete(l.users, u)
		} else {
			l.users[u] = ts
		}
	}
	switch {
	case len(l.users[user]) >= l.perUser:
		why = fmt.Sprintf("You may ask %d questions a minute. Try again shortly.", l.perUser)
	case len(l.group) >= l.perHour:
		why = fmt.Sprintf("This group may ask %d questions an hour. Try again later.", l.perHour)
	default:
		l.group = append(l.group, now)
		l.users[user] = append(l.users[user], now)
		return true, false, ""
	}
	first = now.Sub(l.told[user]) >= time.Minute
	if first {
		l.told[user] = now
	}
	return false, first, why
}
