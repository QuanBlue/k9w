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

	"github.com/QuanBlue/k9w/internal/audit"
)

// The incoming side: long polling, the /link code, and questions of the linked
// group. Every other chat is ignored but for a "not linked" answer, at most
// once a day.

const (
	askTimeout    = 3 * time.Minute
	notLinkedText = "This chat is not linked to k9w."
	helpText      = "I send the alerts of k9w here. Ask me with <code>/ask your question</code>, or reply to one of my messages. I can read the cluster, not change it."
)

// bot is the identity of this bot, from getMe.
type botSelf struct {
	id   int64
	name string
}

// ask is a question waiting for the assistant.
type ask struct {
	chat, replyTo int64
	conv          string
	text, data    string
	user          tgUser
}

// poll reads the updates until ctx ends. A replica that lost the claim is
// cancelled, which ends the request in flight.
func (s *Service) poll(ctx context.Context) {
	var self botSelf
	var c *client
	var cur, lastTokenErr string // the token c was built from, the last token problem told
	backoff := time.Second
	for ctx.Err() == nil {
		var err error
		// The token is read each round: a rotated file or a token set in the
		// admin console replaces the client without a restart.
		tok, _, terr := s.token(ctx)
		if terr != nil {
			c = nil
			if terr.Error() != lastTokenErr {
				lastTokenErr = terr.Error()
				s.setStatus(ctx, self.name, terr)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(s.o.Tick):
			}
			continue
		}
		lastTokenErr = ""
		if c != nil && tok != cur {
			c = nil
		}
		if c == nil {
			if c, err = newClient(s.o.APIBase, tok, s.o.HTTPClient); err == nil {
				var me tgUser
				if me, err = c.getMe(ctx); err == nil {
					self, cur = botSelf{id: me.ID, name: me.Username}, tok
				} else {
					c = nil
				}
			}
		}
		if err == nil {
			err = s.pollOnce(ctx, c, self)
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			backoff = time.Second
			continue
		}
		s.log.Warn("alerts: polling Telegram failed", "err", err)
		s.setStatus(ctx, self.name, err)
		var ae *apiError
		if !errors.As(err, &ae) || ae.Code == http.StatusUnauthorized || ae.Code == http.StatusNotFound {
			c = nil // read the token again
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

func (s *Service) setStatus(ctx context.Context, botName string, perr error) {
	err := mutate(ctx, s.o.Backend, keyRuntime, func(rt *runtime) error {
		now := s.now().UTC()
		rt.Status.Replica = s.o.Replica
		if botName != "" {
			rt.Status.BotName = botName
		}
		if perr != nil {
			rt.Status.LastError, rt.Status.LastErrAt = perr.Error(), now
		} else {
			rt.Status.LastPoll, rt.Status.LastError, rt.Status.LastErrAt = now, "", time.Time{}
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot write the status", "err", err)
	}
}

// pollOnce is one getUpdates and what it brought. The offset is stored before
// the updates are handled: a message is answered at most once.
func (s *Service) pollOnce(ctx context.Context, c *client, self botSelf) error {
	rt, err := read[runtime](ctx, s.o.Backend, keyRuntime)
	if err != nil {
		return err
	}
	updates, err := c.getUpdates(ctx, rt.Offset, s.o.PollTimeout)
	if err != nil {
		return err
	}
	s.setStatus(ctx, self.name, nil)
	if len(updates) == 0 {
		return nil
	}
	next := rt.Offset
	for _, u := range updates {
		next = max(next, u.UpdateID+1)
	}
	if err := mutate(ctx, s.o.Backend, keyRuntime, func(rt *runtime) error { rt.Offset = next; return nil }); err != nil {
		return err
	}
	for _, u := range updates {
		switch {
		case u.Message != nil:
			s.onMessage(ctx, c, self, u.Message)
		case u.Callback != nil:
			s.onCallback(ctx, c, u.Callback)
		}
	}
	return nil
}

func (s *Service) reply(ctx context.Context, c *client, chat, replyTo int64, html string) {
	if _, err := c.send(ctx, chat, html, replyTo, nil); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot reply in Telegram", "err", err)
	}
}

// notLinked answers a chat that is not the linked one, once a day.
func (s *Service) notLinked(ctx context.Context, c *client, chat int64) {
	send := false
	key := strconv.FormatInt(chat, 10)
	err := mutate(ctx, s.o.Backend, keyRuntime, func(rt *runtime) error {
		now := s.now()
		send = false
		if at, ok := rt.NotLinked[key]; ok && now.Sub(at) < 24*time.Hour {
			return errKeep
		}
		if rt.NotLinked == nil {
			rt.NotLinked = map[string]time.Time{}
		}
		for k, at := range rt.NotLinked {
			if now.Sub(at) >= 24*time.Hour {
				delete(rt.NotLinked, k)
			}
		}
		// Full: say nothing rather than forget who was answered.
		if len(rt.NotLinked) >= maxNotLinked {
			return errKeep
		}
		rt.NotLinked[key] = now
		send = true
		return nil
	})
	if err == nil && send {
		s.reply(ctx, c, chat, 0, notLinkedText)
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

func (s *Service) onMessage(ctx context.Context, c *client, self botSelf, m *tgMessage) {
	link, err := read[Link](ctx, s.o.Backend, keyLink)
	if err != nil {
		s.log.Warn("alerts: cannot read the linked group", "err", err)
		return
	}
	linked := link.ChatID != 0 && m.Chat.ID == link.ChatID
	if m.MigrateToChatID != 0 {
		// The group became a supergroup: it has a new id.
		if linked {
			_ = mutate(ctx, s.o.Backend, keyLink, func(l *Link) error { l.ChatID = m.MigrateToChatID; return nil })
		}
		return
	}
	if m.From == nil || m.From.IsBot && m.From.Username != "GroupAnonymousBot" || strings.TrimSpace(m.Text) == "" {
		return
	}
	cmd, rest, isCmd := command(strings.TrimSpace(m.Text), self.name)
	if isCmd && cmd == "/link" && (m.Chat.Type == "group" || m.Chat.Type == "supergroup") && rest != "" {
		ok, err := s.useCode(ctx, rest, m.Chat, strconv.FormatInt(m.From.ID, 10))
		switch {
		case err != nil:
			s.log.Warn("alerts: cannot link the group", "err", err)
		case ok:
			if link.ChatID != 0 && link.ChatID != m.Chat.ID {
				s.forget(ctx)
			}
			s.o.Audit.Record(audit.Event{Time: s.now(), User: "telegram", Action: audit.TelegramLink, Resource: "alerts",
				Name: auditName(m.Chat.Title), Outcome: audit.Success, Detail: fmt.Sprintf("group=%d tg_user=%d", m.Chat.ID, m.From.ID)})
			s.reply(ctx, c, m.Chat.ID, m.MessageID, "This group is now linked to k9w. "+helpText)
			return
		case linked:
			s.reply(ctx, c, m.Chat.ID, m.MessageID, "That code is not valid.")
			return
		}
	}
	if !linked {
		s.notLinked(ctx, c, m.Chat.ID)
		return
	}

	toBot := m.ReplyTo != nil && m.ReplyTo.From != nil && m.ReplyTo.From.ID == self.id
	var text string
	switch {
	case isCmd && cmd == "/ask":
		text = rest
		if text == "" {
			s.reply(ctx, c, m.Chat.ID, m.MessageID, helpText)
			return
		}
	case isCmd && (cmd == "/help" || cmd == "/start"):
		s.reply(ctx, c, m.Chat.ID, m.MessageID, helpText)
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
			s.reply(ctx, c, m.Chat.ID, m.MessageID, helpText)
			return
		}
	}
	q := ask{chat: m.Chat.ID, replyTo: m.MessageID, text: text, user: *m.From}
	if toBot {
		rt, err := read[runtime](ctx, s.o.Backend, keyRuntime)
		if err == nil {
			for _, th := range rt.Threads {
				if th.Message == m.ReplyTo.MessageID {
					q.conv = th.Conv
				}
			}
		}
		// A reply to an alert or another message that is no answer of the
		// assistant: its text is what the question is about.
		if q.conv == "" {
			q.data = clipRunes(m.ReplyTo.Text, 3000)
		}
	}
	s.enqueue(ctx, c, q)
}

func (s *Service) onCallback(ctx context.Context, c *client, cb *tgCallback) {
	answer := func(text string) {
		if err := c.answerCallback(ctx, cb.ID, text); err != nil && ctx.Err() == nil {
			s.log.Warn("alerts: cannot answer a button", "err", err)
		}
	}
	link, err := read[Link](ctx, s.o.Backend, keyLink)
	if err != nil || cb.Message == nil || link.ChatID == 0 || cb.Message.Chat.ID != link.ChatID {
		answer(notLinkedText)
		return
	}
	id, ok := strings.CutPrefix(cb.Data, "ask:")
	if !ok {
		answer("")
		return
	}
	rt, err := read[runtime](ctx, s.o.Backend, keyRuntime)
	i := slices.IndexFunc(rt.Deliveries, func(d Delivery) bool { return d.ID == id })
	if err != nil || i < 0 {
		answer("This alert is too old to analyse. Ask with /ask.")
		return
	}
	d := rt.Deliveries[i]
	answer("Looking into it…")
	s.enqueue(ctx, c, ask{
		chat: cb.Message.Chat.ID, replyTo: cb.Message.MessageID, user: cb.From,
		text: "Analyse this alert: what is wrong, the likely cause, and what to do about it.",
		data: kindTitles[d.Kind] + " alert:\n" + strings.Join(d.Items, "\n"),
	})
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

// record audits one question: who asked, from which group, how long it was and
// which tools ran. Neither the question nor the answer is logged.
func (s *Service) record(q ask, outcome audit.Outcome, tools []string, reason string) {
	detail := fmt.Sprintf("tg_user=%d group=%d len=%d", q.user.ID, q.chat, len([]rune(q.text)))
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
		Time: s.now(), User: "telegram", Action: audit.TelegramQuestion, Resource: "alerts",
		Name: auditName(q.user.display()), Outcome: outcome, Detail: detail,
	})
}

func (s *Service) enqueue(ctx context.Context, c *client, q ask) {
	st, err := s.settings(ctx)
	if err != nil {
		s.log.Warn("alerts: cannot read the settings", "err", err)
		return
	}
	if s.o.AI == nil || !st.Chat {
		s.record(q, audit.Denied, nil, "chat_off")
		s.reply(ctx, c, q.chat, q.replyTo, "Questions are turned off for this group.")
		return
	}
	if ok, first, why := s.lim.allow(q.user.ID, s.now()); !ok {
		s.record(q, audit.Denied, nil, "rate_limited")
		if first {
			s.reply(ctx, c, q.chat, q.replyTo, escape(why))
		}
		return
	}
	select {
	case s.asks <- q:
	default:
		s.record(q, audit.Denied, nil, "busy")
		s.reply(ctx, c, q.chat, q.replyTo, "I am still working on earlier questions. Try again in a moment.")
	}
}

// answer takes the questions one at a time: the group is one identity, which
// has one running turn.
func (s *Service) answer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case q := <-s.asks:
			s.answerOne(ctx, q)
		}
	}
}

func (s *Service) answerOne(ctx context.Context, q ask) {
	st, err := s.settings(ctx)
	link, lerr := read[Link](ctx, s.o.Backend, keyLink)
	// The group may have been unlinked while the question waited.
	if err != nil || lerr != nil || link.ChatID != q.chat || !st.Chat || s.o.AI == nil {
		return
	}
	c, err := s.clientCtx(ctx)
	if err != nil {
		return
	}
	actx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	var typing sync.WaitGroup
	typing.Add(1)
	tctx, stop := context.WithCancel(actx)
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
	a := s.o.AI.Ask(actx, Question{
		Identity: st.Identity, Model: st.Model, Conv: q.conv, Text: q.text, Data: q.data,
		Asker: "telegram-" + strconv.FormatInt(q.user.ID, 10),
	})
	stop()
	typing.Wait()
	s.record(q, audit.Success, a.Tools, "")
	chunks := Render(a.Text)
	if len(chunks) == 0 {
		chunks = []string{"I have no answer to that."}
	}
	var sent []int64
	replyTo := q.replyTo
	for i, chunk := range chunks {
		var buttons []button
		if u := s.link(); u != "" && i == len(chunks)-1 {
			buttons = []button{{Text: "Open in k9w", URL: u}}
		}
		id, err := c.send(ctx, q.chat, chunk, replyTo, buttons)
		if err != nil {
			s.log.Warn("alerts: cannot send an answer", "err", err)
			break
		}
		sent = append(sent, id)
		replyTo = 0
	}
	if a.Conv == "" || len(sent) == 0 {
		return
	}
	if err := mutate(ctx, s.o.Backend, keyRuntime, func(rt *runtime) error {
		for _, id := range sent {
			rt.Threads = append(rt.Threads, thread{Message: id, Conv: a.Conv})
		}
		if n := len(rt.Threads) - maxThreads; n > 0 {
			rt.Threads = rt.Threads[n:]
		}
		return nil
	}); err != nil {
		s.log.Warn("alerts: cannot remember the thread", "err", err)
	}
}

// ---- rate limits ----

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
