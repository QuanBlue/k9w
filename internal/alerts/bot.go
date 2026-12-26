package alerts

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/store"
)

// The incoming side: long polling (one poller per unique bot token), the /link
// code (which routes to the cluster that issued it), and questions of each
// linked group. Every unlinked chat is ignored but for a "not linked" answer,
// at most once a day per bot.

const (
	askTimeout       = 6 * time.Minute // an answer investigates to the end, in one turn
	notLinkedText    = "This chat is not linked to k9w."
	notLinkedHTML    = "ℹ️ <b>Chat not linked</b>\nThis chat is not linked to k9w.\nLink it from k9w Admin with <code>/link &lt;code&gt;</code>."
	invalidCodeHTML  = "⚠️ <b>Invalid link code</b>\nThat code is invalid or expired.\nGenerate a new one in k9w Admin."
	chatOffHTML      = "ℹ️ <b>Assistant disabled</b>\nQuestions are turned off for this group.\nEnable group questions in k9w Admin &gt; Clusters &gt; Edit &gt; Alerts to ask here."
	mmChatOffHTML    = "ℹ️ <b>Assistant disabled</b>\nQuestions are turned off for this channel.\nEnable group questions in k9w Admin &gt; Clusters &gt; Edit &gt; Alerts to ask here."
	globalAIOffHTML  = "ℹ️ <b>Assistant disabled</b>\nThe AI assistant is turned off globally.\nEnable <code>feature-ai</code> in k9w Admin &gt; Server to ask here."
	clusterAIOffHTML = "ℹ️ <b>Assistant disabled</b>\nThe AI assistant is disabled for this cluster.\nEnable it in k9w Admin &gt; Clusters &gt; Edit &gt; General to ask here."
	busyHTML         = "⏳ <b>Assistant is busy</b>\nStill working on earlier questions.\nTry again in a moment."
)

// botSelf is the identity of one bot, from getMe.
type botSelf struct {
	id                      int64
	name                    string
	canReadAllGroupMessages bool
}

// ask is a question waiting for the assistant.
type ask struct {
	cluster      string
	channel      string // "" or ChannelTelegram; ChannelMattermost
	channelID    string // alert channel ID that received the question
	chat         string
	replyTo      string
	conv         string
	text, data   string
	missingQuote bool // Telegram sent an external reply without its text.
	// path is the page of the alert the question is about ("": the start page).
	path       string
	user       tgUser
	mmUserID   string
	mmUsername string
	botName    string
	botHash    string
	private    bool
	username   string
	msg        messenger
	source     *questionSource
}

func (q ask) isMM() bool { return q.channel == ChannelMattermost }

func (q ask) privateChatOffHTML() string {
	if q.isMM() {
		return mmPrivateChatOffHTML
	}
	return privateChatOffHTML
}

func (q ask) limiterUser() string {
	if q.isMM() {
		return "mm:" + q.mmUserID
	}
	return strconv.FormatInt(q.user.ID, 10)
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
					self = botSelf{
						id:                      me.ID,
						name:                    me.Username,
						canReadAllGroupMessages: me.CanReadAllGroupMessages,
					}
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
		s.setBotStatusSelf(ctx, tokHash, self, err)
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
	s.setBotStatusSelf(ctx, tokHash, botSelf{name: botName}, perr)
}

func (s *Service) setBotStatusSelf(ctx context.Context, tokHash string, self botSelf, perr error) {
	err := mutate(ctx, s.o.Backend, botKey(tokHash), func(bs *botState) error {
		now := s.now().UTC()
		bs.Replica = s.o.Replica
		if self.name != "" {
			bs.BotName = self.name
		}
		if self.id != 0 {
			v := self.canReadAllGroupMessages
			bs.CanReadAllGroupMessages = &v
		}
		if perr != nil {
			bs.LastError, bs.LastErrAt = pollErrorText(perr), now
		} else {
			bs.LastPoll, bs.LastError, bs.LastErrAt = now, "", time.Time{}
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot write the status", "err", err)
	}
}

// pollConflictText explains Telegram's 409 Conflict on getUpdates: only one
// program may read a bot's updates.
const pollConflictText = `Another program reads this bot's messages (Telegram allows only one). ` +
	`Turn off "Receive messages" on this channel to only send alerts to its Chat ID, or give each k9w its own bot. (telegram: 409 Conflict)`

// pollErrorText is the status text of a failed poll, in plain English for a
// 409 Conflict (another getUpdates reader of the same bot).
func pollErrorText(err error) string {
	var ae *apiError
	if errors.As(err, &ae) && ae.Code == http.StatusConflict {
		return pollConflictText
	}
	return err.Error()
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
	s.setBotStatusSelf(ctx, tokHash, self, nil)
	if len(updates) == 0 {
		return nil
	}
	next := bs.Offset
	for _, u := range updates {
		next = max(next, u.UpdateID+1)
	}
	now := s.now().UTC()
	if err := mutate(ctx, s.o.Backend, bk, func(bs *botState) error {
		bs.Offset = next
		noteSeenChats(bs, updates, now)
		return nil
	}); err != nil {
		return err
	}
	for _, u := range updates {
		switch {
		case u.Message != nil:
			s.onMessage(ctx, c, tokHash, self, u.Message, clusterIDs)
		case u.EditedMessage != nil:
			m := *u.EditedMessage
			m.edited = true
			s.onMessage(ctx, c, tokHash, self, &m, clusterIDs)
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

func (s *Service) replyMsg(ctx context.Context, m messenger, chat, replyTo, html string) {
	if _, err := m.Send(ctx, chat, m.FromHTML(html), replyTo, nil); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot reply in chat", "channel", m.Kind(), "err", err)
	}
}

// replyWithLink posts html with an inline keyboard URL button pointing to path
// in k9w when Telegram accepts the host, or appends a plain <a href> link when
// the button would be rejected (e.g. localhost or bare IP addresses).
func (s *Service) replyWithLink(ctx context.Context, c *client, chat, replyTo int64, html, path, label string) {
	s.replyWithLinkMsg(ctx, s.tgMessenger(c), formatTGID(chat), formatTGID(replyTo), html, path, label)
}

// replyWithLinkMsg posts html with a link to path in k9w via m. On Telegram it
// uses an inline keyboard URL button when Telegram accepts the host and falls
// back to a plain <a href> link otherwise; on Mattermost-compatible channels it
// renders a Markdown link via FromHTML for any valid http(s) PublicURL.
func (s *Service) replyWithLinkMsg(ctx context.Context, m messenger, chat, replyTo, html, path, label string) {
	href, buttonOK := s.appPageURL(path)
	var buttons []button
	if href != "" {
		if m.Kind() != ChannelMattermost && buttonOK {
			buttons = []button{{Text: label, URL: href}}
		} else {
			html += "\n<a href=\"" + escape(href) + "\">" + escape(label) + "</a>"
		}
	}
	if _, err := m.Send(ctx, chat, m.FromHTML(html), replyTo, buttons); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot reply in chat", "channel", m.Kind(), "err", err)
	}
}

// notLinked answers a chat that is not linked to any cluster on this bot, once
// a day: with its title and ID and a link to k9w Admin, or, when the chat is
// the new supergroup of a group whose chat ID comes from Helm, with the Helm
// value to update.
func (s *Service) notLinked(ctx context.Context, tokHash string, c *client, chat tgChat, clusterIDs []string, data map[string][]byte) {
	send := false
	key := strconv.FormatInt(chat.ID, 10)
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
	if err != nil || !send {
		return
	}
	html := formatNotLinked(chat)
	if from, cids := s.fileChatMovedHere(data, tokHash, clusterIDs, chat.ID); len(cids) > 0 {
		html = formatChatMoved(cids, from, chat.ID)
	}
	s.replyWithLink(ctx, c, chat.ID, 0, html, pathAdminClusters, "Open k9w Admin")
}

// askPromptHTML answers a bare "/ask"; a reply to it is the question.
const (
	askPromptHTML        = "💬 <b>Your question?</b>\nReply to this message with it."
	askPromptPlaceholder = "Ask about the cluster"
	missingQuoteHTML     = "I can’t read the original message from another chat. Select the text and use <b>Reply in another chat</b> to quote it, or forward the message here."
)

// isAskPrompt reports whether text (a message's plain text) is askPromptHTML.
func isAskPrompt(text string) bool { return strings.HasPrefix(text, "💬 Your question?") }

const (
	botMentionPunct   = ",.:;!?"
	tgAdminCacheTTL   = 10 * time.Minute
	tgPrivacyHintWait = time.Minute
)

type tgAdminKey struct {
	tokHash string
	chatID  int64
}

type tgAdminEntry struct {
	admin bool
	at    time.Time
}

type tgBotAdmin struct {
	id       int64
	username string
}

type tgBotAdminsEntry struct {
	bots []tgBotAdmin
	at   time.Time
}

func isTGUsername(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func isBotUsername(s string) bool {
	return isTGUsername(s) && strings.HasSuffix(strings.ToLower(s), "bot")
}

func appendUniqueFold(dst []string, name string) []string {
	for _, existing := range dst {
		if strings.EqualFold(existing, name) {
			return dst
		}
	}
	return append(dst, name)
}

// scanBotMentions finds bot mentions anywhere in text (tokens "@name" with
// trailing punctuation ",.:;!?" stripped). A token matching botName
// (case-insensitive) sets namedSelf and is removed from stripped; any other
// token ending in "bot" is recorded in otherBots and kept in stripped.
func scanBotMentions(text, botName string) (stripped string, namedSelf bool, otherBots []string) {
	lines := strings.Split(text, "\n")
	changedAny := false
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		lineChanged := false
		kept := make([]string, 0, len(fields))
		for _, f := range fields {
			if raw, ok := strings.CutPrefix(f, "@"); ok {
				name := strings.TrimRight(raw, botMentionPunct)
				switch {
				case botName != "" && strings.EqualFold(name, botName):
					namedSelf = true
					lineChanged = true
					changedAny = true
					continue
				case isBotUsername(name):
					otherBots = appendUniqueFold(otherBots, name)
				}
			}
			kept = append(kept, f)
		}
		if lineChanged {
			lines[i] = strings.Join(kept, " ")
		}
	}
	if !changedAny {
		return text, false, otherBots
	}
	return strings.TrimSpace(strings.Join(lines, "\n")), namedSelf, otherBots
}

type parsedCommand struct {
	cmd       string
	rest      string
	ok        bool
	cmdTarget string
	namedSelf bool
	otherBots []string
}

// unreachedOtherBot returns the first other bot named in pc that was not
// already explicitly targeted via /cmd@bot (which Telegram delivers even in
// privacy mode).
func (pc parsedCommand) unreachedOtherBot() string {
	for _, b := range pc.otherBots {
		if pc.cmdTarget != "" && strings.EqualFold(b, pc.cmdTarget) {
			continue
		}
		return b
	}
	return ""
}

// parseCommand splits "/cmd@bot rest" and scans rest for bot mentions anywhere
// in the text. ok is false when one or more bots are named and botName is not
// among them.
func parseCommand(text, botName string) parsedCommand {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return parsedCommand{}
	}
	head, rest := text, ""
	if i := strings.IndexAny(text, " \t\n\r"); i >= 0 {
		head, rest = text[:i], text[i:]
	}
	// "/ask: question", "/ask:question", and "/ask@bot: question": a colon
	// after the command or bot name is punctuation, not part of the name.
	if i := strings.IndexByte(head, ':'); i > 0 {
		head, rest = head[:i], head[i+1:]+rest
	}
	cmdPart, at, hasAt := strings.Cut(head, "@")
	var pc parsedCommand
	pc.cmd = strings.ToLower(cmdPart)
	if hasAt {
		if i := strings.IndexAny(at, botMentionPunct); i >= 0 {
			tail := strings.TrimLeft(at[i:], botMentionPunct)
			at = at[:i]
			if tail != "" {
				rest = tail + rest
			}
		}
		if at == "" {
			return parsedCommand{}
		}
		pc.cmdTarget = at
		if botName != "" && strings.EqualFold(at, botName) {
			pc.namedSelf = true
		} else {
			pc.otherBots = appendUniqueFold(pc.otherBots, at)
		}
	}
	rest = strings.TrimSpace(rest)
	stripped, restSelf, restOthers := scanBotMentions(rest, botName)
	pc.rest = stripped
	if restSelf {
		pc.namedSelf = true
	}
	for _, b := range restOthers {
		pc.otherBots = appendUniqueFold(pc.otherBots, b)
	}
	pc.ok = pc.namedSelf || len(pc.otherBots) == 0
	return pc
}

// command splits "/cmd@bot rest". ok is false when the message names only other bots.
func command(text, botName string) (cmd, rest string, ok bool) {
	pc := parseCommand(text, botName)
	if !pc.ok {
		return "", "", false
	}
	return pc.cmd, pc.rest, true
}

// mention removes "@bot" from text and reports whether it was there.
func mention(text, botName string) (string, bool) {
	if botName == "" {
		return text, false
	}
	stripped, namedSelf, _ := scanBotMentions(text, botName)
	return stripped, namedSelf
}

// firstNamedBot returns the username of the first bot explicitly named in text
// (via /cmd@bot or any @bot token with trailing punctuation stripped).
// Every bot in a group computes the same result for real Telegram bot usernames
// (which end in "bot").
func firstNamedBot(text, selfName string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	rest := trimmed
	if strings.HasPrefix(trimmed, "/") {
		head := trimmed
		rest = ""
		if i := strings.IndexAny(trimmed, " \t\n\r"); i >= 0 {
			head, rest = trimmed[:i], trimmed[i:]
		}
		if i := strings.IndexByte(head, ':'); i > 0 {
			head, rest = head[:i], head[i+1:]+rest
		}
		if _, at, hasAt := strings.Cut(head, "@"); hasAt {
			if i := strings.IndexAny(at, botMentionPunct); i >= 0 {
				at = at[:i]
			}
			if at != "" && isTGUsername(at) {
				return at
			}
			return ""
		}
	}
	for _, f := range strings.Fields(rest) {
		raw, ok := strings.CutPrefix(f, "@")
		if !ok {
			continue
		}
		name := strings.TrimRight(raw, botMentionPunct)
		if isBotUsername(name) || (selfName != "" && isTGUsername(name) && strings.EqualFold(name, selfName)) {
			return name
		}
	}
	return ""
}

// addressedBotInMessage returns the username of the bot a human user addressed
// in m: the first bot named in the text (any accepted form), or the bot author
// of reply_to_message when no bot is named in the text and the replied message
// is either from self or recognised as a k9w message.
func addressedBotInMessage(m *tgMessage, self botSelf) string {
	if m == nil {
		return ""
	}
	if name := firstNamedBot(m.Text, self.name); name != "" {
		return name
	}
	if m.ReplyTo != nil && m.ReplyTo.From != nil {
		from := m.ReplyTo.From
		if self.id != 0 && from.ID == self.id {
			if isTGUsername(from.Username) {
				return from.Username
			}
			if isTGUsername(self.name) {
				return self.name
			}
			return ""
		}
		if from.IsBot && !strings.EqualFold(from.Username, "GroupAnonymousBot") && isK9wMessage(m.ReplyTo) {
			if isTGUsername(from.Username) {
				return from.Username
			}
		}
	}
	return ""
}

func matchesNonK9wBot(nb nonK9wBot, id int64, username string) bool {
	if nb.ID > 0 && id > 0 && nb.ID == id {
		return true
	}
	if nb.Username != "" && username != "" && strings.EqualFold(nb.Username, username) {
		return true
	}
	return false
}

func pruneNonK9wBots(list []nonK9wBot, now time.Time) []nonK9wBot {
	if len(list) == 0 {
		return nil
	}
	out := make([]nonK9wBot, 0, len(list))
	for _, nb := range list {
		if nb.At.IsZero() || now.Sub(nb.At) >= lastAddressedTTL || (nb.ID <= 0 && nb.Username == "") {
			continue
		}
		out = append(out, nb)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func upsertNonK9wBot(list []nonK9wBot, id int64, username string, at time.Time) []nonK9wBot {
	for i := range list {
		if matchesNonK9wBot(list[i], id, username) {
			if id > 0 {
				list[i].ID = id
			}
			if username != "" {
				list[i].Username = username
			}
			if at.After(list[i].At) {
				list[i].At = at
			}
			return list
		}
	}
	if len(list) >= maxNonK9wBotsPerChat {
		oldest := 0
		for i := 1; i < len(list); i++ {
			if list[i].At.Before(list[oldest].At) {
				oldest = i
			}
		}
		list = slices.Delete(list, oldest, oldest+1)
	}
	return append(list, nonK9wBot{ID: id, Username: username, At: at})
}

func removeNonK9wBot(list []nonK9wBot, id int64, username string) ([]nonK9wBot, bool) {
	if len(list) == 0 {
		return nil, false
	}
	changed := false
	out := make([]nonK9wBot, 0, len(list))
	for _, nb := range list {
		if matchesNonK9wBot(nb, id, username) {
			changed = true
			continue
		}
		out = append(out, nb)
	}
	if len(out) == 0 {
		return nil, changed
	}
	return out, changed
}

func isKnownNonK9wUsername(username string, excluded []nonK9wBot) bool {
	if username == "" {
		return false
	}
	for _, nb := range excluded {
		if nb.Username != "" && strings.EqualFold(nb.Username, username) {
			return true
		}
	}
	return false
}

func isNonK9wAdmin(b tgBotAdmin, excluded []nonK9wBot) bool {
	for _, nb := range excluded {
		if matchesNonK9wBot(nb, b.id, b.username) {
			return true
		}
	}
	return false
}

func (s *Service) recordNonK9wBot(ctx context.Context, tokHash string, chatID int64, user tgUser) {
	if tokHash == "" || chatID == 0 || strings.EqualFold(user.Username, "GroupAnonymousBot") {
		return
	}
	username := ""
	if isTGUsername(user.Username) {
		username = user.Username
	}
	if user.ID <= 0 && username == "" {
		return
	}
	now := s.now().UTC()
	key := tgAdminKey{tokHash: tokHash, chatID: chatID}
	s.tgHintMu.Lock()
	if s.tgNonK9wBots == nil {
		s.tgNonK9wBots = map[tgAdminKey][]nonK9wBot{}
	} else if len(s.tgNonK9wBots) >= 256 {
		for k, list := range s.tgNonK9wBots {
			if kept := pruneNonK9wBots(list, now); len(kept) == 0 {
				delete(s.tgNonK9wBots, k)
			} else {
				s.tgNonK9wBots[k] = kept
			}
		}
	}
	cur := pruneNonK9wBots(s.tgNonK9wBots[key], now)
	s.tgNonK9wBots[key] = upsertNonK9wBot(cur, user.ID, username, now)
	s.tgHintMu.Unlock()

	chatKey := strconv.FormatInt(chatID, 10)
	err := mutate(ctx, s.o.Backend, botKey(tokHash), func(bs *botState) error {
		if bs.NonK9wBots == nil {
			bs.NonK9wBots = map[string][]nonK9wBot{}
		}
		for k, list := range bs.NonK9wBots {
			if kept := pruneNonK9wBots(list, now); len(kept) == 0 {
				delete(bs.NonK9wBots, k)
			} else {
				bs.NonK9wBots[k] = kept
			}
		}
		if _, exists := bs.NonK9wBots[chatKey]; !exists && len(bs.NonK9wBots) >= maxLastAddressed {
			var oldestKey string
			var oldestAt time.Time
			for k, list := range bs.NonK9wBots {
				var latest time.Time
				for _, e := range list {
					if e.At.After(latest) {
						latest = e.At
					}
				}
				if oldestKey == "" || latest.Before(oldestAt) {
					oldestKey, oldestAt = k, latest
				}
			}
			if oldestKey != "" {
				delete(bs.NonK9wBots, oldestKey)
			}
		}
		bs.NonK9wBots[chatKey] = upsertNonK9wBot(bs.NonK9wBots[chatKey], user.ID, username, now)
		return nil
	})
	if err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot persist non-k9w bot list", "err", err)
	}
}

func (s *Service) forgetNonK9wBot(ctx context.Context, tokHash string, chatID int64, user tgUser, snapData map[string][]byte) {
	if tokHash == "" || chatID == 0 || (user.ID <= 0 && user.Username == "") {
		return
	}
	existing := s.nonK9wBotsFor(tokHash, chatID, snapData)
	matched := false
	for _, nb := range existing {
		if matchesNonK9wBot(nb, user.ID, user.Username) {
			matched = true
			break
		}
	}
	if !matched {
		return
	}
	key := tgAdminKey{tokHash: tokHash, chatID: chatID}
	s.tgHintMu.Lock()
	if kept, changed := removeNonK9wBot(s.tgNonK9wBots[key], user.ID, user.Username); changed {
		if len(kept) == 0 {
			delete(s.tgNonK9wBots, key)
		} else {
			s.tgNonK9wBots[key] = kept
		}
	}
	s.tgHintMu.Unlock()

	chatKey := strconv.FormatInt(chatID, 10)
	err := mutate(ctx, s.o.Backend, botKey(tokHash), func(bs *botState) error {
		kept, changed := removeNonK9wBot(bs.NonK9wBots[chatKey], user.ID, user.Username)
		if !changed {
			return errKeep
		}
		if len(kept) == 0 {
			delete(bs.NonK9wBots, chatKey)
		} else {
			bs.NonK9wBots[chatKey] = kept
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot update non-k9w bot list", "err", err)
	}
}

func (s *Service) nonK9wBotsFor(tokHash string, chatID int64, snapData map[string][]byte) []nonK9wBot {
	if tokHash == "" || chatID == 0 {
		return nil
	}
	now := s.now().UTC()
	key := tgAdminKey{tokHash: tokHash, chatID: chatID}
	s.tgHintMu.Lock()
	merged := pruneNonK9wBots(slices.Clone(s.tgNonK9wBots[key]), now)
	s.tgHintMu.Unlock()

	fromStore := false
	if bs, err := decode[botState](snapData, botKey(tokHash)); err == nil {
		for _, nb := range pruneNonK9wBots(bs.NonK9wBots[strconv.FormatInt(chatID, 10)], now) {
			merged = upsertNonK9wBot(merged, nb.ID, nb.Username, nb.At)
			fromStore = true
		}
	}
	if fromStore && len(merged) > 0 {
		s.tgHintMu.Lock()
		if s.tgNonK9wBots == nil {
			s.tgNonK9wBots = map[tgAdminKey][]nonK9wBot{}
		}
		cur := pruneNonK9wBots(s.tgNonK9wBots[key], now)
		for _, nb := range merged {
			cur = upsertNonK9wBot(cur, nb.ID, nb.Username, nb.At)
		}
		s.tgNonK9wBots[key] = cur
		s.tgHintMu.Unlock()
	}
	return merged
}

func (s *Service) recordLastAddressed(ctx context.Context, tokHash string, chatID int64, botName string) {
	if tokHash == "" || chatID == 0 || botName == "" {
		return
	}
	now := s.now().UTC()
	key := tgAdminKey{tokHash: tokHash, chatID: chatID}
	s.tgHintMu.Lock()
	if s.tgLastAddressed == nil {
		s.tgLastAddressed = map[tgAdminKey]lastAddressedBot{}
	} else if len(s.tgLastAddressed) >= 256 {
		for k, e := range s.tgLastAddressed {
			if now.Sub(e.At) >= lastAddressedTTL {
				delete(s.tgLastAddressed, k)
			}
		}
	}
	s.tgLastAddressed[key] = lastAddressedBot{Bot: botName, At: now}
	s.tgHintMu.Unlock()

	chatKey := strconv.FormatInt(chatID, 10)
	err := mutate(ctx, s.o.Backend, botKey(tokHash), func(bs *botState) error {
		if bs.LastAddressed == nil {
			bs.LastAddressed = map[string]lastAddressedBot{}
		}
		for k, e := range bs.LastAddressed {
			if e.Bot == "" || e.At.IsZero() || now.Sub(e.At) >= lastAddressedTTL {
				delete(bs.LastAddressed, k)
			}
		}
		if _, exists := bs.LastAddressed[chatKey]; !exists && len(bs.LastAddressed) >= maxLastAddressed {
			var oldestKey string
			var oldestAt time.Time
			for k, e := range bs.LastAddressed {
				if oldestKey == "" || e.At.Before(oldestAt) {
					oldestKey, oldestAt = k, e.At
				}
			}
			if oldestKey != "" {
				delete(bs.LastAddressed, oldestKey)
			}
		}
		bs.LastAddressed[chatKey] = lastAddressedBot{Bot: botName, At: now}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot persist last-addressed bot", "err", err)
	}
}

func (s *Service) lastAddressedBotFor(tokHash string, chatID int64, snapData map[string][]byte) string {
	if tokHash == "" || chatID == 0 {
		return ""
	}
	now := s.now().UTC()
	key := tgAdminKey{tokHash: tokHash, chatID: chatID}
	s.tgHintMu.Lock()
	best := s.tgLastAddressed[key]
	s.tgHintMu.Unlock()

	fromStore := false
	if bs, err := decode[botState](snapData, botKey(tokHash)); err == nil {
		if stored, ok := bs.LastAddressed[strconv.FormatInt(chatID, 10)]; ok && stored.Bot != "" && !stored.At.IsZero() {
			if best.Bot == "" || best.At.IsZero() || stored.At.After(best.At) {
				best = stored
				fromStore = true
			}
		}
	}
	if best.Bot == "" || best.At.IsZero() || now.Sub(best.At) >= lastAddressedTTL {
		return ""
	}
	if fromStore {
		s.tgHintMu.Lock()
		if s.tgLastAddressed == nil {
			s.tgLastAddressed = map[tgAdminKey]lastAddressedBot{}
		}
		if cur := s.tgLastAddressed[key]; cur.Bot == "" || cur.At.IsZero() || best.At.After(cur.At) {
			s.tgLastAddressed[key] = best
		}
		s.tgHintMu.Unlock()
	}
	return best.Bot
}

func (s *Service) readsAllGroupMessages(ctx context.Context, c *client, tokHash string, self botSelf, chatID int64) bool {
	if self.canReadAllGroupMessages {
		return true
	}
	admin, ok := s.isGroupAdmin(ctx, c, tokHash, self.id, chatID)
	return ok && admin
}

func (s *Service) chatBotAdmins(ctx context.Context, c *client, tokHash string, chatID int64) ([]tgBotAdmin, bool) {
	now := s.now()
	key := tgAdminKey{tokHash: tokHash, chatID: chatID}
	s.tgHintMu.Lock()
	if entry, found := s.tgBotAdminsCache[key]; found && now.Sub(entry.at) < tgAdminCacheTTL {
		bots := slices.Clone(entry.bots)
		s.tgHintMu.Unlock()
		return bots, true
	}
	s.tgHintMu.Unlock()

	admins, err := c.getChatAdministrators(ctx, chatID)
	if err != nil {
		return nil, false
	}
	var bots []tgBotAdmin
	for _, cm := range admins {
		if cm.User.IsBot && cm.User.ID > 0 {
			bots = append(bots, tgBotAdmin{id: cm.User.ID, username: cm.User.Username})
		}
	}
	s.tgHintMu.Lock()
	if s.tgBotAdminsCache == nil {
		s.tgBotAdminsCache = map[tgAdminKey]tgBotAdminsEntry{}
	} else if len(s.tgBotAdminsCache) >= 256 {
		for k, e := range s.tgBotAdminsCache {
			if now.Sub(e.at) >= tgAdminCacheTTL {
				delete(s.tgBotAdminsCache, k)
			}
		}
	}
	s.tgBotAdminsCache[key] = tgBotAdminsEntry{bots: bots, at: now}
	s.tgHintMu.Unlock()
	return bots, true
}

// isLowestAdminBot reports whether self has the lowest Telegram user ID among
// bot administrators of chatID (cached for tgAdminCacheTTL), excluding bots
// previously seen authoring non-k9w replied messages. On API error or when no
// candidate remains after exclusion, it fails open (returns true).
func (s *Service) isLowestAdminBot(ctx context.Context, c *client, tokHash string, self botSelf, chatID int64, snapData map[string][]byte) bool {
	if self.id == 0 || chatID == 0 {
		return true
	}
	bots, ok := s.chatBotAdmins(ctx, c, tokHash, chatID)
	if !ok {
		return true
	}
	excluded := s.nonK9wBotsFor(tokHash, chatID, snapData)
	var lowest int64
	for _, b := range bots {
		if b.id <= 0 {
			continue
		}
		if b.id != self.id && isNonK9wAdmin(b, excluded) {
			continue
		}
		if lowest == 0 || b.id < lowest {
			lowest = b.id
		}
	}
	return lowest == 0 || self.id == lowest
}

func (s *Service) shouldAnswerUnnamedAsk(ctx context.Context, c *client, tokHash string, self botSelf, chatID int64, snapData map[string][]byte) bool {
	if last := s.lastAddressedBotFor(tokHash, chatID, snapData); last != "" {
		if (self.name != "" && strings.EqualFold(last, self.name)) ||
			!isKnownNonK9wUsername(last, s.nonK9wBotsFor(tokHash, chatID, snapData)) {
			return self.name != "" && strings.EqualFold(last, self.name)
		}
	}
	return s.isLowestAdminBot(ctx, c, tokHash, self, chatID, snapData)
}

func (s *Service) isGroupAdmin(ctx context.Context, c *client, tokHash string, selfID, chatID int64) (admin, ok bool) {
	if selfID == 0 || chatID == 0 {
		return false, false
	}
	now := s.now()
	key := tgAdminKey{tokHash: tokHash, chatID: chatID}
	s.tgHintMu.Lock()
	if entry, found := s.tgAdminCache[key]; found && now.Sub(entry.at) < tgAdminCacheTTL {
		s.tgHintMu.Unlock()
		return entry.admin, true
	}
	s.tgHintMu.Unlock()

	cm, err := c.getChatMember(ctx, chatID, selfID)
	if err != nil {
		return false, false
	}
	isAdmin := cm.Status == "administrator" || cm.Status == "creator"
	s.tgHintMu.Lock()
	if s.tgAdminCache == nil {
		s.tgAdminCache = map[tgAdminKey]tgAdminEntry{}
	} else if len(s.tgAdminCache) >= 256 {
		for k, e := range s.tgAdminCache {
			if now.Sub(e.at) >= tgAdminCacheTTL {
				delete(s.tgAdminCache, k)
			}
		}
	}
	s.tgAdminCache[key] = tgAdminEntry{admin: isAdmin, at: now}
	s.tgHintMu.Unlock()
	return isAdmin, true
}

// maybeHintPrivacy replies at most once per chat per tgPrivacyHintWait when
// this bot is in privacy mode and not a group admin, and received a message
// naming only another bot.
func (s *Service) maybeHintPrivacy(ctx context.Context, c *client, tokHash string, self botSelf, m *tgMessage, otherBot string, command bool) {
	if otherBot == "" || m.edited || self.canReadAllGroupMessages || self.id == 0 {
		return
	}
	if m.Chat.Type != "group" && m.Chat.Type != "supergroup" {
		return
	}
	now := s.now()
	key := tgAdminKey{tokHash: tokHash, chatID: m.Chat.ID}
	s.tgHintMu.Lock()
	if last, ok := s.tgPrivacyHintAt[key]; ok && now.Sub(last) < tgPrivacyHintWait {
		s.tgHintMu.Unlock()
		return
	}
	s.tgHintMu.Unlock()

	admin, ok := s.isGroupAdmin(ctx, c, tokHash, self.id, m.Chat.ID)
	if !ok || admin {
		return
	}

	s.tgHintMu.Lock()
	if last, exists := s.tgPrivacyHintAt[key]; exists && now.Sub(last) < tgPrivacyHintWait {
		s.tgHintMu.Unlock()
		return
	}
	if s.tgPrivacyHintAt == nil {
		s.tgPrivacyHintAt = map[tgAdminKey]time.Time{}
	} else if len(s.tgPrivacyHintAt) >= 256 {
		for k, at := range s.tgPrivacyHintAt {
			if now.Sub(at) >= tgPrivacyHintWait {
				delete(s.tgPrivacyHintAt, k)
			}
		}
	}
	s.tgPrivacyHintAt[key] = now
	s.tgHintMu.Unlock()

	s.reply(ctx, c, m.Chat.ID, m.MessageID, formatPrivacyHint(otherBot, command))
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

// replyData bounds the whole excerpt, including its header and the ellipsis.
func replyData(text string) string {
	const limit = 3000
	if utf8.RuneCountInString(text) > limit {
		return clipRunes(text, limit-1)
	}
	return text
}

// Telegram embeds same-chat originals but only supplies the selected text for
// external replies. Only the first line of the chosen excerpt can supply a tag.
func telegramReplyContext(m *tgMessage) (tag, data string) {
	var text, sender, chat string
	var entities []tgEntity
	var date int64
	var b strings.Builder
	b.WriteString("Replied message")
	if m.hasQuote() {
		b.WriteString(" (quoted part)")
		text, entities = m.Quote.Text, m.Quote.Entities
		if ext := m.ExternalReply; ext != nil {
			sender, chat = ext.Origin.sender(), ext.Chat.Title
		} else {
			chat = m.Chat.Title
			if m.ReplyTo != nil && m.ReplyTo.From != nil {
				sender = m.ReplyTo.From.display()
			}
		}
	} else if original := m.ReplyTo; original != nil {
		text, entities = original.Text, original.Entities
		if strings.TrimSpace(text) == "" {
			text, entities = original.Caption, original.CaptionEntities
		}
		if original.From != nil {
			sender = original.From.display()
		}
		date = original.Date
	}
	if strings.TrimSpace(text) == "" {
		return "", ""
	}
	if sender != "" {
		b.WriteString(" from " + clipRunes(strings.Join(strings.Fields(sender), " "), 128))
	}
	if chat != "" && chat != sender {
		b.WriteString(" in " + clipRunes(strings.Join(strings.Fields(chat), " "), 128))
	}
	if date > 0 {
		b.WriteString(" at " + time.Unix(date, 0).UTC().Format(time.RFC3339))
	}
	b.WriteString(":\n")
	b.WriteString(text)
	for _, e := range entities {
		if e.Type == "text_link" && e.URL != "" {
			b.WriteString("\n" + e.URL)
		}
	}
	return alertCluster(text), replyData(b.String())
}

func (s *Service) onMessage(ctx context.Context, c *client, tokHash string, self botSelf, m *tgMessage, clusterIDs []string) {
	if m.edited && !editedPrivateSecret(m, self.name) {
		private, ok := s.editedQuestion(m.questionSource(tokHash))
		if from, _ := m.migration(); !ok || private != (m.Chat.Type == "private") || from != 0 {
			return
		}
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		s.log.Warn("alerts: cannot read the linked groups", "err", err)
		return
	}
	if from, _ := m.migration(); from != 0 {
		// The group became a supergroup (a new chat ID).
		s.onChatMigrated(ctx, tokHash, m, clusterIDs, snap.Data)
		return
	}
	var linkedClusters []string
	matchedChannelIDs := map[string]string{}
	for _, cid := range clusterIDs {
		st, _ := s.settingsFromData(snap.Data, cid)
		chs, lerr := s.channelsFromData(snap.Data, cid)
		if lerr != nil {
			s.log.Warn("alerts: cannot read the linked group", "cluster", cid, "err", lerr)
			continue
		}
		for _, ch := range chs {
			if !ch.receives() || !ch.isEnabledForDelivery(st) {
				continue
			}
			if ch.tokErr != nil || ch.tok == "" || tokenHash(ch.tok) != tokHash {
				continue
			}
			if ch.link.ChatID != 0 && m.Chat.ID == ch.link.ChatID {
				if ch.linkSrc == SourceFile && m.Chat.Title != "" {
					s.rememberTGChatTitle(m.Chat.ID, m.Chat.Title)
				}
				if _, seen := matchedChannelIDs[cid]; !seen {
					matchedChannelIDs[cid] = ch.rec.ID
				}
				if !slices.Contains(linkedClusters, cid) {
					linkedClusters = append(linkedClusters, cid)
				}
			}
		}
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
		s.onPrivateMessage(ctx, c, tokHash, self, m, clusterIDs)
		return
	}
	if m.From.IsBot && m.From.Username != "GroupAnonymousBot" {
		return
	}
	trimmed := strings.TrimSpace(m.Text)
	pc := parseCommand(trimmed, self.name)
	cmd, rest, isCmd := pc.cmd, pc.rest, pc.ok
	if m.edited && strings.HasPrefix(trimmed, "/") &&
		(!isCmd || rest == "" || (cmd != "/ask" && cmd != "/new" && cmd != "/reset")) {
		return
	}
	if isCmd && cmd == "/pair" {
		// Never accept /pair in a group: the code was shown to everyone there.
		s.onGroupPair(ctx, c, self, m, rest, len(linkedClusters) > 0)
		return
	}
	// "/start@bot CODE" is what Telegram sends to a group the bot was added to
	// through the console's "Add to Telegram group" link
	// (https://t.me/<bot>?startgroup=CODE&admin=delete_messages): the same
	// one-time code as "/link CODE" (8 characters of A-Z2-7, a valid start
	// payload), claimed the same way. The link asks for one admin right: any
	// right makes the bot a group admin, so Telegram sends it every group
	// message and privacy mode no longer hides "/ask @bot …"; delete_messages
	// is the one k9w uses (onGroupCode removes a sign-in code posted in the
	// group), so it is the smallest set that covers what k9w does there
	// (manage_chat alone would make it an admin but break that clean-up). The
	// console builds the link (TELEGRAM_ADMIN_RIGHTS in web/src/views/alerts/telegram.ts).
	viaStart := isCmd && cmd == "/start"
	if isCmd && (cmd == "/link" || viaStart) && (m.Chat.Type == "group" || m.Chat.Type == "supergroup") && rest != "" {
		// First check if the code matches any cluster channel sharing this bot token.
		for _, cid := range clusterIDs {
			matchedChID, prevChatID, otherSame, otherAny, ok, uerr := s.claimTGLinkCode(ctx, cid, tokHash, rest, m.Chat, strconv.FormatInt(m.From.ID, 10), false)
			if uerr != nil {
				s.log.Warn("alerts: cannot link the group", "cluster", cid, "err", uerr)
				return
			}
			if ok {
				if prevChatID != 0 && prevChatID != m.Chat.ID {
					s.forgetChannel(ctx, cid, ChannelTelegram, matchedChID, otherSame, otherAny)
				}
				s.o.Audit.Record(audit.Event{
					Time: s.now(), User: "telegram", Action: audit.TelegramLink, Resource: "alerts",
					Name: auditName(m.Chat.Title), Outcome: audit.Success,
					Detail: linkAuditDetail(cid, matchedChID, m.Chat.ID, m.From.ID, viaStart),
				})
				info := s.clusterInfo(cid)
				s.reply(ctx, c, m.Chat.ID, m.MessageID, formatLinked(cid, info.DisplayName, self))
				return
			}
		}
		// A live code of another bot of this k9w: that bot claims it (or is
		// not in the group yet). Stay silent and count no wrong try, so a
		// bot sharing the group does not answer "Invalid link code" to it.
		if pendingTGCodeElsewhere(snap.Data, rest, s.now()) {
			return
		}
		// No cluster matched: count a wrong attempt against active pending codes of this bot.
		for _, cid := range clusterIDs {
			_, _, _, _, _, _ = s.claimTGLinkCode(ctx, cid, tokHash, rest, m.Chat, strconv.FormatInt(m.From.ID, 10), true)
		}
		if len(linkedClusters) > 0 {
			s.replyWithLink(ctx, c, m.Chat.ID, m.MessageID, invalidCodeHTML, pathAdminClusters, "Open k9w Admin")
			return
		}
	}
	if len(linkedClusters) == 0 {
		if !m.edited && !(!isCmd && len(pc.otherBots) > 0) {
			s.notLinked(ctx, tokHash, c, m.Chat, clusterIDs, snap.Data)
		}
		return
	}

	isGroupChat := m.Chat.Type == "group" || m.Chat.Type == "supergroup"
	toBot := m.ReplyTo != nil && m.ReplyTo.From != nil && m.ReplyTo.From.ID == self.id
	// A reply to "Your question?" is a plain question: no thread, and the prompt is no context.
	toPrompt := toBot && isAskPrompt(m.ReplyTo.Text)
	if toPrompt {
		toBot = false
	}
	replyToOtherBot := m.ReplyTo != nil && m.ReplyTo.From != nil &&
		m.ReplyTo.From.IsBot && m.ReplyTo.From.ID != self.id &&
		!strings.EqualFold(m.ReplyTo.From.Username, "GroupAnonymousBot")
	replyIsK9w, replyCluster := false, ""
	if replyToOtherBot {
		replyIsK9w, replyCluster = parseK9wMessage(m.ReplyTo)
	}
	replyToOtherK9w := replyToOtherBot && replyIsK9w

	if !m.edited && isGroupChat {
		if replyToOtherBot {
			if !replyIsK9w {
				s.recordNonK9wBot(ctx, tokHash, m.Chat.ID, *m.ReplyTo.From)
			} else {
				s.forgetNonK9wBot(ctx, tokHash, m.Chat.ID, *m.ReplyTo.From, snap.Data)
			}
		}
		if addressed := addressedBotInMessage(m, self); addressed != "" {
			if (self.name != "" && strings.EqualFold(addressed, self.name)) ||
				!isKnownNonK9wUsername(addressed, s.nonK9wBotsFor(tokHash, m.Chat.ID, snap.Data)) {
				s.recordLastAddressed(ctx, tokHash, m.Chat.ID, addressed)
			}
		}
	}

	quoted := m.hasQuote()
	missingQuote := m.ExternalReply != nil && !quoted
	var text string
	switch {
	case isCmd && cmd == "/ask":
		if isGroupChat && pc.namedSelf && replyToOtherK9w {
			if !m.edited {
				s.reply(ctx, c, m.Chat.ID, m.MessageID, formatK9wRedirect(m.ReplyTo.From.Username, replyCluster))
			}
			return
		}
		if !m.edited && isGroupChat && !pc.namedSelf && !toBot && !toPrompt {
			if replyToOtherK9w {
				return
			}
			if s.readsAllGroupMessages(ctx, c, tokHash, self, m.Chat.ID) && !s.shouldAnswerUnnamedAsk(ctx, c, tokHash, self, m.Chat.ID, snap.Data) {
				return
			}
		}
		text = rest
		if text == "" {
			if missingQuote {
				s.reply(ctx, c, m.Chat.ID, m.MessageID, missingQuoteHTML)
				return
			}
			// "/ask" picked from Telegram's command list is sent at once, before any question:
			// ask for it, with the reply field open for this user.
			if _, err := c.sendForceReply(ctx, m.Chat.ID, askPromptHTML, m.MessageID, askPromptPlaceholder); err != nil && ctx.Err() == nil {
				s.log.Warn("alerts: cannot ask for the question", "err", err)
			}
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
		if question != "" && isGroupChat && pc.namedSelf && replyToOtherK9w {
			if !m.edited {
				s.reply(ctx, c, m.Chat.ID, m.MessageID, formatK9wRedirect(m.ReplyTo.From.Username, replyCluster))
			}
			return
		}
		chID := matchedChannelIDs[target]
		if !m.edited {
			if err := mutate(ctx, s.o.Backend, clusterKey(target, keyRuntime), func(rt *runtime) error {
				return s.clearChannelActiveConv(rt, ChannelTelegram, chID)
			}); err != nil {
				s.log.Warn("alerts: cannot reset the conversation", "cluster", target, "err", err)
			}
		}
		if question == "" {
			if !m.edited {
				s.reply(ctx, c, m.Chat.ID, m.MessageID, "🔄 <b>Started a new conversation</b>\nCluster: <code>"+escape(target)+"</code>\nYour next question starts fresh.")
			}
			return
		}
		if _, isOTP := otpOf(question); m.edited && isOTP {
			return
		}
		s.enqueue(ctx, s.tgMessenger(c), ask{cluster: target, channelID: chID, chat: formatTGID(m.Chat.ID), replyTo: formatTGID(m.MessageID), text: question, user: *m.From, botName: self.name, botHash: tokHash, source: m.questionSource(tokHash)})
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
	case isCmd || strings.HasPrefix(trimmed, "/"):
		if !isCmd {
			s.maybeHintPrivacy(ctx, c, tokHash, self, m, pc.unreachedOtherBot(), true)
		}
		return
	default:
		t, mentioned, otherBots := scanBotMentions(m.Text, self.name)
		if !mentioned && len(otherBots) > 0 {
			s.maybeHintPrivacy(ctx, c, tokHash, self, m, otherBots[0], false)
			return
		}
		if !mentioned && !toBot && !toPrompt && !m.edited {
			return
		}
		text = t
		if strings.TrimSpace(text) == "" {
			if !m.edited {
				s.sendHelp(ctx, c, self, m, linkedClusters)
			}
			return
		}
		if isGroupChat && mentioned && replyToOtherK9w {
			if !m.edited {
				s.reply(ctx, c, m.Chat.ID, m.MessageID, formatK9wRedirect(m.ReplyTo.From.Username, replyCluster))
			}
			return
		}
	}
	if _, isOTP := otpOf(strings.TrimSpace(text)); isOTP {
		// A sign-in code meant for the private chat: it never reaches the assistant.
		if !m.edited {
			s.onGroupCode(ctx, c, self, m)
		}
		return
	}
	target := linkedClusters[0]
	var conv, tagged, data string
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
	}
	switch {
	case toPrompt:
		// The question prompt is never context.
	case quoted || (!toBot && m.ReplyTo != nil):
		tagged, data = telegramReplyContext(m)
	case toBot && conv == "":
		tagged, data = alertCluster(m.ReplyTo.Text), clipRunes(m.ReplyTo.Text, 3000)
	}
	// A known bot thread takes precedence over a tag in the selected text.
	if conv == "" && tagged != "" && slices.Contains(linkedClusters, tagged) {
		target = tagged
	} else if !toBot && len(linkedClusters) > 1 {
		if head, tail, ok := strings.Cut(strings.TrimSpace(text), " "); ok && strings.TrimSpace(tail) != "" && slices.Contains(linkedClusters, head) {
			target, text = head, strings.TrimSpace(tail)
		}
	}
	if !toBot {
		if rt, rerr := decode[runtime](snap.Data, clusterKey(target, keyRuntime)); rerr == nil {
			conv = activeConvFor(rt, matchedChannelIDs[target], rt.ActiveConv, rt.ActiveAt, s.now())
		}
	}
	s.enqueue(ctx, s.tgMessenger(c), ask{
		cluster: target, channelID: matchedChannelIDs[target], chat: formatTGID(m.Chat.ID), replyTo: formatTGID(m.MessageID),
		conv: conv, text: text, data: data, missingQuote: missingQuote,
		user: *m.From, botName: self.name, botHash: tokHash, source: m.questionSource(tokHash),
	})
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
	matchedChannelIDs := map[string]string{}
	muteChannels := map[string][]string{}
	for _, cid := range clusterIDs {
		st, _ := s.settingsFromData(snap.Data, cid)
		if chs, lerr := s.channelsFromData(snap.Data, cid); lerr == nil {
			for _, ch := range chs {
				if !ch.receives() || !ch.isEnabledForDelivery(st) {
					continue
				}
				if ch.tokErr != nil || ch.tok == "" || tokenHash(ch.tok) != tokHash {
					continue
				}
				if ch.link.ChatID != 0 && cb.Message.Chat.ID == ch.link.ChatID {
					muteChannels[cid] = append(muteChannels[cid], ch.rec.ID)
					if _, seen := matchedChannelIDs[cid]; !seen {
						matchedChannelIDs[cid] = ch.rec.ID
					}
					if !slices.Contains(linkedClusters, cid) {
						linkedClusters = append(linkedClusters, cid)
					}
				}
			}
		}
	}
	if len(linkedClusters) == 0 {
		answer(notLinkedText)
		return
	}
	if args, ok := strings.CutPrefix(cb.Data, "mute:"); ok {
		s.onMuteCallback(ctx, c, cb, snap.Data, linkedClusters, muteChannels, args, answer)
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
			return s.clearChannelActiveConv(rt, ChannelTelegram, matchedChannelIDs[clusterID])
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
			if d.Kind == KindSecurityFinding {
				answer("Open the security check in k9w to explain the finding.")
				return
			}
			answer("Looking into it…")
			text, data := alertAnalysisPrompt(d.Kind, d.Items)
			s.enqueue(ctx, s.tgMessenger(c), ask{
				cluster: cid, channelID: matchedChannelIDs[cid], chat: formatTGID(cb.Message.Chat.ID), replyTo: formatTGID(cb.Message.MessageID), user: cb.From,
				text: text,
				data: data,
				path: d.Path, botName: self.name, botHash: tokHash,
			})
			return
		}
	}
	answer("This alert is too old to analyse. Ask with /ask.")
}

// linkAuditDetail is the detail of a TelegramLink audit event; viaStart marks
// a code that came from the "Add to Telegram group" link.
func linkAuditDetail(cluster, channelID string, group, user int64, viaStart bool) string {
	d := fmt.Sprintf("cluster=%s channelId=%s group=%d tg_user=%d", cluster, channelID, group, user)
	if viaStart {
		d += " via=startgroup"
	}
	return d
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
	name := auditName(q.user.display())
	var detail string
	if q.isMM() {
		user = "mattermost"
		dn := q.mmUsername
		if dn == "" {
			dn = q.mmUserID
		}
		name = auditName(dn)
		if q.private {
			user = q.username
			detail = fmt.Sprintf("channel=mattermost cluster=%s mm_user=%s private=true len=%d", q.cluster, q.mmUserID, len([]rune(q.text)))
		} else {
			detail = fmt.Sprintf("channel=mattermost cluster=%s mm_user=%s group=%s len=%d", q.cluster, q.mmUserID, q.chat, len([]rune(q.text)))
		}
	} else if q.private {
		user = q.username
		detail = fmt.Sprintf("cluster=%s tg_user=%d private=true len=%d", q.cluster, q.user.ID, len([]rune(q.text)))
	} else {
		detail = fmt.Sprintf("cluster=%s tg_user=%d group=%s len=%d", q.cluster, q.user.ID, q.chat, len([]rune(q.text)))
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
		Name: name, Outcome: outcome, Detail: detail,
	})
}

// senderID is the chat user's ID.
func (q ask) senderID() string {
	if q.isMM() {
		return q.mmUserID
	}
	return strconv.FormatInt(q.user.ID, 10)
}

// pairedWith is the k9w account the writer of q is paired with, "" for none;
// verified is the same name when that account still is the one that was paired
// (it was not deleted and made again, and is active).
func (s *Service) pairedWith(ctx context.Context, q ask) (name, verified string) {
	var p Pairing
	var ok bool
	var err error
	if q.isMM() {
		p, ok, err = s.PairingByMM(ctx, q.mmUserID)
	} else {
		p, ok, err = s.PairingByTG(ctx, q.user.ID)
	}
	if err != nil || !ok {
		return "", ""
	}
	if s.o.Auth != nil {
		if acct, err := s.o.Auth.Account(ctx, p.Username); err == nil && matchesUserID(p.UserID, acct.ID) {
			verified = p.Username
		}
	}
	return p.Username, verified
}

// noteLimited records for the event log that q was over a limit of the bot.
func (s *Service) noteLimited(ctx context.Context, q ask, group GroupIdentity) {
	if s.o.Events == nil {
		return
	}
	ev := events.Event{
		Time: s.now(), User: group.KubeFor(q.cluster).Username, Channel: events.ChannelTelegram, Sender: q.senderID(),
		Type: events.TypeRateLimited, Reason: "chat", Cluster: q.cluster, Outcome: audit.Denied.String(),
	}
	if q.isMM() {
		ev.Channel = events.ChannelMattermost
	}
	if _, name := s.pairedWith(ctx, q); name != "" {
		ev.User = name
	}
	s.o.Events.Add(ev)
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

func (s *Service) chatOffMessage(q ask, st Settings) string {
	if !s.aiOn() {
		return globalAIOffHTML
	}
	if !s.aiOnFor(q.cluster) {
		return clusterAIOffHTML
	}
	if !st.Chat {
		if q.private {
			return q.privateChatOffHTML()
		}
		if q.isMM() {
			return mmChatOffHTML
		}
		return chatOffHTML
	}
	return chatOffHTML
}

func (s *Service) enqueue(ctx context.Context, m messenger, q ask) {
	q.msg = m
	st, err := s.Settings(ctx, q.cluster)
	if err != nil {
		s.log.Warn("alerts: cannot read the settings", "cluster", q.cluster, "err", err)
		s.record(q, audit.Failure, nil, "settings_error")
		s.replyMsg(ctx, m, q.chat, q.replyTo, formatAskError("Could not read settings for this cluster. Try again in a moment.", ""))
		return
	}
	// The chat switch of the cluster also covers private questions: they send the
	// same cluster data through the chat channel.
	if !s.aiOnFor(q.cluster) || !st.Chat {
		s.record(q, audit.Denied, nil, "chat_off")
		off := s.chatOffMessage(q, st)
		if q.private {
			s.replyMsg(ctx, m, q.chat, q.replyTo, off)
		} else {
			s.replyWithLinkMsg(ctx, m, q.chat, q.replyTo, off, pathAdminClusters, "Open k9w Admin")
		}
		return
	}
	if ok, first, why := s.limiterFor(q.cluster).allow(q.limiterUser(), s.now()); !ok {
		s.record(q, audit.Denied, nil, "rate_limited")
		if first {
			s.noteLimited(ctx, q, st.Identity)
			s.replyMsg(ctx, m, q.chat, q.replyTo, formatRateLimited(why))
		}
		return
	}
	if !s.queueAsk(q) {
		s.record(q, audit.Denied, nil, "busy")
		s.replyMsg(ctx, m, q.chat, q.replyTo, busyHTML)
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
			if !s.currentQuestion(q.source) {
				continue
			}
			s.finishQuestion(q.source)
			s.log.Warn("alerts: queued question interrupted by shutdown or leader handoff", "cluster", q.cluster)
			s.record(q, audit.Failure, nil, "interrupted")
			m := q.msg
			if m == nil {
				m, _ = s.resolveAskMessenger(dctx, q)
			}
			if m != nil {
				info := s.clusterInfo(q.cluster)
				footer := formatFooter("k9w AI", q.cluster, info.DisplayName)
				s.deliverError(dctx, m, q, "", formatAskError("This k9w replica restarted or handed over before your question started. Try again.", footer))
			}
		default:
			return
		}
	}
}

// sendChunkWithFallback sends one formatted chunk and, for Telegram if it still
// refuses after built-in retries, falls back to plain text.
func (s *Service) sendChunkWithFallback(ctx context.Context, m messenger, chat, body, replyTo string, buttons []button) (string, error) {
	id, err := m.Send(ctx, chat, body, replyTo, buttons)
	if err == nil {
		return id, nil
	}
	if m.Kind() == ChannelMattermost {
		return "", err
	}
	s.log.Warn("alerts: formatted Telegram send failed; trying plain text", "err", err)
	return m.SendPlain(ctx, chat, plain(body), replyTo, nonURLButtons(buttons))
}

// deliverError replaces placeholderID (if any) or sends a new message with
// html; if that fails, it falls back to plain text, then to a minimal error note.
func (s *Service) deliverError(ctx context.Context, m messenger, q ask, placeholderID, html string) bool {
	if q.source.isEdit() {
		html = editedAnswerMarker + html
	}
	body := m.FromHTML(html)
	if placeholderID != "" {
		if err := m.Edit(ctx, q.chat, placeholderID, body, nil); err == nil {
			q.rememberAnswer(ctx, m, []string{placeholderID})
			return true
		}
		if m.Kind() != ChannelMattermost {
			if err := m.EditRaw(ctx, q.chat, placeholderID, clipUnits(plain(html), maxMessage), false); err == nil {
				q.rememberAnswer(ctx, m, []string{placeholderID})
				return true
			}
		}
	}
	if id, err := s.sendChunkWithFallback(ctx, m, q.chat, body, q.replyTo, nil); err == nil {
		if placeholderID != "" {
			m.Delete(ctx, q.chat, placeholderID)
		}
		if q.source != nil && q.source.answering {
			q.rememberAnswer(ctx, m, []string{id})
		}
		return true
	}
	if m.Kind() != ChannelMattermost {
		if _, err := m.SendPlain(ctx, q.chat, deliveryFailedNoteFor(m), "", nil); err == nil {
			return true
		}
	}
	s.log.Warn("alerts: cannot send an answer", "cluster", q.cluster, "channel", m.Kind())
	return false
}

// deliverChunks delivers the final formatted answer: replacing placeholderID in
// place when it fits in one message, or sending all chunks and deleting the
// placeholder when multiple messages are needed. On send failure it falls back
// to plain text, then to a minimal error note so the chat is never left silent.
func (s *Service) deliverChunks(ctx context.Context, m messenger, q ask, placeholderID string, chunks []string, buttons []button) (sent []string, delivered bool) {
	failNote := deliveryFailedNoteFor(m)
	if len(chunks) == 1 && placeholderID != "" {
		if err := m.Edit(ctx, q.chat, placeholderID, chunks[0], buttons); err == nil {
			return []string{placeholderID}, true
		} else {
			s.log.Warn("alerts: cannot edit placeholder with answer; sending new message", "cluster", q.cluster, "err", err)
		}
		id, err := s.sendChunkWithFallback(ctx, m, q.chat, chunks[0], q.replyTo, buttons)
		if err == nil {
			m.Delete(ctx, q.chat, placeholderID)
			return []string{id}, true
		}
		s.log.Warn("alerts: cannot send an answer", "cluster", q.cluster, "err", err)
		failNote = deliveryFailedNoteForErr(m, err)
		if err := m.EditRaw(ctx, q.chat, placeholderID, failNote, false); err != nil {
			_, _ = m.SendPlain(ctx, q.chat, failNote, "", nil)
		}
		return nil, false
	}

	replyTo, start := q.replyTo, 0
	if q.source.isEdit() && placeholderID != "" && len(chunks) > 1 {
		if err := m.Edit(ctx, q.chat, placeholderID, chunks[0], nil); err == nil {
			sent, start = append(sent, placeholderID), 1
			if m.Kind() != ChannelMattermost {
				replyTo = ""
			}
		}
	}
	for i := start; i < len(chunks); i++ {
		chunk := chunks[i]
		var btns []button
		if i == len(chunks)-1 {
			btns = buttons
		}
		id, err := s.sendChunkWithFallback(ctx, m, q.chat, chunk, replyTo, btns)
		if err != nil {
			s.log.Warn("alerts: cannot send an answer", "cluster", q.cluster, "err", err)
			failNote = deliveryFailedNoteForErr(m, err)
			break
		}
		sent = append(sent, id)
		if m.Kind() != ChannelMattermost {
			replyTo = ""
		}
	}
	if len(sent) > 0 {
		if placeholderID != "" && placeholderID != sent[0] {
			m.Delete(ctx, q.chat, placeholderID)
		}
		return sent, true
	}
	if placeholderID != "" {
		if err := m.EditRaw(ctx, q.chat, placeholderID, failNote, false); err == nil {
			return nil, false
		}
	}
	_, _ = m.SendPlain(ctx, q.chat, failNote, "", nil)
	return nil, false
}

func activeConvFor(rt runtime, chID, legacyConv string, legacyAt time.Time, now time.Time) string {
	if chID != "" {
		if ac, ok := rt.ActiveChannels[chID]; ok {
			if ac.Conv != "" && !ac.At.IsZero() && now.Sub(ac.At) < activeConvTTL {
				return ac.Conv
			}
			return ""
		}
		if len(rt.ActiveChannels) > 0 {
			return ""
		}
	}
	if legacyConv != "" && !legacyAt.IsZero() && now.Sub(legacyAt) < activeConvTTL {
		return legacyConv
	}
	return ""
}

func (s *Service) clearChannelActiveConv(rt *runtime, chType, chID string) error {
	changed := false
	if chID != "" {
		if _, ok := rt.ActiveChannels[chID]; ok {
			delete(rt.ActiveChannels, chID)
			changed = true
		}
	}
	if len(rt.ActiveChannels) == 0 {
		switch chType {
		case ChannelTelegram:
			if rt.ActiveConv != "" || !rt.ActiveAt.IsZero() {
				rt.ActiveConv = ""
				rt.ActiveAt = time.Time{}
				changed = true
			}
		case ChannelMattermost:
			if rt.MMActiveConv != "" || !rt.MMActiveAt.IsZero() {
				rt.MMActiveConv = ""
				rt.MMActiveAt = time.Time{}
				changed = true
			}
		}
	}
	if !changed {
		return errKeep
	}
	return nil
}

func (s *Service) resolveAskMessengerFromData(data map[string][]byte, q ask) (messenger, error) {
	st, _ := s.settingsFromData(data, q.cluster)
	chs, err := s.channelsFromData(data, q.cluster)
	if err != nil {
		return q.msg, err
	}
	if q.isMM() {
		for _, ch := range chs {
			if ch.rec.Type != ChannelMattermost || !ch.isEnabledForDelivery(st) || !ch.mmBotReady() {
				continue
			}
			if q.channelID != "" && ch.rec.ID != q.channelID {
				continue
			}
			mc, th, botID, merr := s.mmClientForChannel(data, ch)
			if merr != nil {
				continue
			}
			if q.botHash == "" || th == q.botHash {
				return &mmMessenger{c: mc, botUserID: botID, editInterval: s.mmEditInterval()}, nil
			}
		}
		return nil, ErrNotLinked
	}
	for _, ch := range chs {
		if !ch.receives() || !ch.isEnabledForDelivery(st) || ch.tokErr != nil || ch.tok == "" {
			continue
		}
		if q.channelID != "" && ch.rec.ID != q.channelID {
			continue
		}
		if q.botHash != "" && tokenHash(ch.tok) != q.botHash {
			continue
		}
		c, cerr := newClient(s.o.APIBase, ch.tok, s.o.HTTPClient)
		if cerr != nil {
			continue
		}
		return s.tgMessenger(c), nil
	}
	return nil, errNoToken
}

func (s *Service) resolveAskMessenger(ctx context.Context, q ask) (messenger, error) {
	if !q.isMM() && q.botHash == "" {
		c, err := s.clientCtx(ctx, q.cluster)
		if err == nil {
			return s.tgMessenger(c), nil
		}
		return q.msg, err
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return q.msg, err
	}
	return s.resolveAskMessengerFromData(snap.Data, q)
}

func (s *Service) answerOne(ctx context.Context, q ask) {
	if !s.currentQuestion(q.source) {
		return
	}
	defer s.finishQuestion(q.source)
	var (
		m             messenger
		placeholderID string
		prog          *progressTracker
		typing        sync.WaitGroup
		stopTyping    context.CancelFunc
	)
	info := s.clusterInfo(q.cluster)
	footer := formatFooter("k9w AI", q.cluster, info.DisplayName)
	if q.missingQuote {
		footer = missingQuoteHTML + "\n\n" + footer
	}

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
			if m != nil && s.currentQuestion(q.source) {
				sendCtx, sendCancel := context.WithTimeout(context.WithoutCancel(ctx), finalSendTimeout)
				defer sendCancel()
				s.deliverError(sendCtx, m, q, placeholderID, formatAskError("Something went wrong inside the assistant. Try again.", footer))
			}
		}
	}()

	var (
		clientErr error
		snap      store.Snapshot
		haveSnap  bool
		st        Settings
		err       error
	)
	if q.botHash != "" {
		var serr error
		snap, serr = s.loadSnap(ctx)
		if serr != nil {
			s.log.Warn("alerts: cannot read store for queued question", "cluster", q.cluster, "err", serr)
			s.record(q, audit.Failure, nil, "store_error")
			if q.msg != nil {
				s.deliverError(ctx, q.msg, q, "", formatAskError("Could not read settings for this cluster. Try again in a moment.", footer))
			}
			return
		}
		haveSnap = true
		m, clientErr = s.resolveAskMessengerFromData(snap.Data, q)
		if m == nil {
			s.log.Warn("alerts: dropping queued question; bot no longer active", "cluster", q.cluster, "err", clientErr)
			s.record(q, audit.Failure, nil, "no_token")
			return
		}
		st, err = s.settingsFromData(snap.Data, q.cluster)
	} else {
		m, clientErr = s.resolveAskMessenger(ctx, q)
		if m == nil {
			s.log.Warn("alerts: dropping queued question; bot no longer active", "cluster", q.cluster, "err", clientErr)
			s.record(q, audit.Failure, nil, "no_token")
			return
		}
		st, err = s.Settings(ctx, q.cluster)
	}
	if err != nil {
		s.log.Warn("alerts: cannot read the settings", "cluster", q.cluster, "err", err)
		s.record(q, audit.Failure, nil, "settings_error")
		s.deliverError(ctx, m, q, "", formatAskError("Could not read settings for this cluster. Try again in a moment.", footer))
		return
	}
	if !st.Chat || !s.aiOnFor(q.cluster) {
		s.record(q, audit.Denied, nil, "chat_off")
		s.deliverError(ctx, m, q, "", s.chatOffMessage(q, st))
		return
	}
	var privAcct AccountInfo
	if q.isMM() {
		if q.private {
			botMatched := false
			var serr error
			if !haveSnap {
				snap, serr = s.loadSnap(ctx)
			}
			if serr == nil {
				if chs, cerr := s.channelsFromData(snap.Data, q.cluster); cerr == nil {
					for _, ch := range chs {
						if ch.rec.Type == ChannelMattermost && ch.isEnabledForDelivery(st) && ch.mmBotReady() && tokenHash(ch.tok) == q.botHash {
							botMatched = true
							break
						}
					}
				} else {
					serr = cerr
				}
			}
			if serr != nil || !botMatched {
				s.log.Warn("alerts: Mattermost-compatible bot token changed while private question waited", "cluster", q.cluster, "err", serr)
				s.record(q, audit.Denied, nil, "bot_changed")
				s.deliverError(ctx, m, q, "", formatAskError("This bot is no longer configured for cluster "+q.cluster+".", footer))
				return
			}
			p, acct, state, perr := s.checkPairedMMAccount(ctx, q.mmUserID)
			if perr != nil || state != pairOK || p.Username != q.username {
				if perr != nil {
					s.log.Warn("alerts: cannot verify paired Mattermost-compatible account for queued question", "cluster", q.cluster, "err", perr)
				}
				s.record(q, audit.Denied, nil, "account_unavailable")
				if state != pairOK {
					s.replyIfMMNotPaired(ctx, q.botHash, m, q.chat, q.mmUserID, state, false)
				} else {
					s.deliverError(ctx, m, q, "", accountInactiveHTML)
				}
				return
			}
			if _, ok, werr := s.mmWindowValid(ctx, p, acct); werr != nil {
				s.log.Warn("alerts: cannot verify Mattermost-compatible private window for queued question", "cluster", q.cluster, "err", werr)
				s.record(q, audit.Failure, nil, "store_error")
				s.deliverError(ctx, m, q, "", privateUnavailableHTML)
				return
			} else if !ok {
				s.record(q, audit.Denied, nil, "session_locked")
				s.deliverError(ctx, m, q, "", privateLockedHTML)
				return
			}
			privAcct = acct
		} else {
			var cerr error
			if !haveSnap {
				snap, cerr = s.loadSnap(ctx)
			}
			matched := false
			if cerr == nil {
				if chs, lerr := s.channelsFromData(snap.Data, q.cluster); lerr == nil {
					for _, ch := range chs {
						if ch.rec.Type != ChannelMattermost || !ch.isEnabledForDelivery(st) || !ch.mmBotReady() {
							continue
						}
						if ch.mmCfg.ChannelID != "" && ch.mmCfg.ChannelID == q.chat && (q.botHash == "" || tokenHash(ch.tok) == q.botHash) {
							matched = true
							break
						}
					}
				} else {
					cerr = lerr
				}
			}
			if cerr != nil {
				s.log.Warn("alerts: cannot read Mattermost-compatible channel config for queued question", "cluster", q.cluster, "err", cerr)
				s.record(q, audit.Failure, nil, "store_error")
				s.deliverError(ctx, m, q, "", formatAskError("Could not read cluster channel configuration. Try again in a moment.", footer))
				return
			}
			if !matched {
				s.record(q, audit.Denied, nil, "unlinked")
				s.deliverError(ctx, m, q, "", "ℹ️ <b>Channel not linked</b>\n"+mmNotLinkedText)
				return
			}
		}
	} else if q.private {
		botMatched := false
		var terr error
		if !haveSnap {
			snap, terr = s.loadSnap(ctx)
		}
		if terr == nil {
			if chs, cerr := s.channelsFromData(snap.Data, q.cluster); cerr == nil {
				for _, ch := range chs {
					if ch.receives() && ch.isEnabledForDelivery(st) && ch.tokErr == nil && ch.tok != "" && tokenHash(ch.tok) == q.botHash {
						botMatched = true
						break
					}
				}
			} else {
				terr = cerr
			}
		}
		if terr != nil || !botMatched {
			s.log.Warn("alerts: bot token changed while private question waited", "cluster", q.cluster, "err", terr)
			s.record(q, audit.Denied, nil, "bot_changed")
			s.deliverError(ctx, m, q, "", formatAskError("This bot is no longer configured for cluster "+q.cluster+".", footer))
			return
		}
		p, acct, state, perr := s.checkPairedAccount(ctx, q.user.ID)
		if perr != nil || state != pairOK || p.Username != q.username {
			if perr != nil {
				s.log.Warn("alerts: cannot verify paired account for queued question", "cluster", q.cluster, "err", perr)
			}
			s.record(q, audit.Denied, nil, "account_unavailable")
			if state != pairOK {
				s.replyIfNotPairedMsg(ctx, m, q.chat, q.replyTo, state)
			} else {
				s.deliverError(ctx, m, q, "", accountInactiveHTML)
			}
			return
		}
		if _, ok, werr := s.windowValid(ctx, p, acct); werr != nil {
			s.log.Warn("alerts: cannot verify private window for queued question", "cluster", q.cluster, "err", werr)
			s.record(q, audit.Failure, nil, "store_error")
			s.deliverError(ctx, m, q, "", privateUnavailableHTML)
			return
		} else if !ok {
			s.record(q, audit.Denied, nil, "session_locked")
			s.deliverError(ctx, m, q, "", privateLockedHTML)
			return
		}
		privAcct = acct
	} else {
		lSnap, lerr := s.loadSnap(ctx)
		if haveSnap {
			lSnap, lerr = snap, nil
		}
		matched := false
		if lerr == nil {
			if chs, cerr := s.channelsFromData(lSnap.Data, q.cluster); cerr == nil {
				for _, ch := range chs {
					if !ch.receives() || !ch.isEnabledForDelivery(st) {
						continue
					}
					if ch.link.ChatID == 0 || formatTGID(ch.link.ChatID) != q.chat {
						continue
					}
					if q.botHash != "" && (ch.tokErr != nil || ch.tok == "" || tokenHash(ch.tok) != q.botHash) {
						continue
					}
					matched = true
					break
				}
			} else {
				lerr = cerr
			}
		}
		if lerr != nil {
			s.log.Warn("alerts: cannot read linked group for queued question", "cluster", q.cluster, "err", lerr)
			s.record(q, audit.Failure, nil, "store_error")
			s.deliverError(ctx, m, q, "", formatAskError("Could not read cluster link state. Try again in a moment.", footer))
			return
		}
		// The group may have been unlinked while the question waited.
		if !matched {
			s.record(q, audit.Denied, nil, "unlinked")
			s.deliverError(ctx, m, q, "", notLinkedHTML)
			return
		}
	}
	if clientErr != nil {
		s.log.Warn("alerts: bot token unavailable for answer", "cluster", q.cluster, "err", clientErr)
		s.record(q, audit.Failure, nil, "no_token")
		s.deliverError(ctx, m, q, "", formatAskError("The bot token for cluster "+q.cluster+" is not available.", footer))
		return
	}

	timeout := s.askTimeout()
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Keep a previous answer visible while its replacement is being prepared.
	// A new question shows progress in its placeholder as tool steps run.
	placeholderID = q.previousAnswer()
	if placeholderID == "" {
		body := thinkingHTML
		if q.source.isEdit() {
			body = editedAnswerMarker + body
		}
		if pid, perr := m.Send(actx, q.chat, m.FromHTML(body), q.replyTo, nil); perr == nil {
			placeholderID = pid
			q.rememberAnswer(actx, m, []string{pid})
			if !q.source.isEdit() {
				prog = newProgressTracker(actx, m, q.chat, placeholderID, m.EditInterval(), s.log)
			}
		} else if actx.Err() == nil {
			s.log.Warn("alerts: cannot send thinking placeholder", "cluster", q.cluster, "err", perr)
		}
	}
	if !s.startQuestion(q.source, cancel) {
		if prog != nil {
			prog.stop()
		}
		return
	}

	typing.Add(1)
	var tctx context.Context
	tctx, stopTyping = context.WithCancel(actx)
	go func() {
		defer typing.Done()
		interval := m.TypingInterval()
		for tctx.Err() == nil {
			m.Typing(tctx, q.chat, q.replyTo)
			select {
			case <-tctx.Done():
			case <-time.After(interval):
			}
		}
	}()

	aiQ := Question{
		Cluster: q.cluster, Identity: st.Identity, PrivateSecrets: st.PrivateSecrets,
		Model: st.Model, Conv: q.conv, Text: q.text, Data: q.data,
		Asker: "telegram-" + strconv.FormatInt(q.user.ID, 10), Channel: q.channel,
	}
	if q.isMM() {
		aiQ.Asker = "mattermost-" + q.mmUserID
	}
	if prog != nil {
		aiQ.OnTool = prog.onTool
	}
	aiQ.Sender = q.senderID()
	if !q.private {
		aiQ.LanguageUser, aiQ.Account = s.pairedWith(actx, q)
	}
	if q.private {
		kid := privAcct.Identity()
		aiQ.Account = privAcct.Username
		aiQ.PrivateUser = &kid
		if q.isMM() {
			aiQ.Asker = "mattermost-user-" + privAcct.Username
		} else {
			aiQ.Asker = "telegram-user-" + privAcct.Username
		}
	}

	a := s.o.AI.Ask(actx, aiQ)
	if prog != nil {
		prog.stop()
		prog = nil
	}
	stopTyping()
	typing.Wait()
	stopTyping = nil
	if !s.currentQuestion(q.source) {
		return
	}

	sendCtx, sendCancel := context.WithTimeout(context.WithoutCancel(ctx), finalSendTimeout)
	defer sendCancel()

	// 1. Leader handoff or replica shutdown cancelled the parent context.
	if ctx.Err() != nil {
		s.log.Warn("alerts: question interrupted by shutdown or leader handoff", "cluster", q.cluster, "err", ctx.Err())
		s.record(q, audit.Failure, a.Tools, "interrupted")
		s.deliverError(sendCtx, m, q, placeholderID, formatAskError("This k9w replica restarted or handed over while working on your question. Try again.", footer))
		return
	}

	// 2. Overall question timeout reached.
	if errors.Is(actx.Err(), context.DeadlineExceeded) || a.Code == "timeout" {
		s.log.Warn("alerts: question timed out", "cluster", q.cluster, "timeout", timeout, "tools", len(a.Tools))
		s.record(q, audit.Failure, a.Tools, "timeout")
		s.deliverError(sendCtx, m, q, placeholderID, formatAskError(fmt.Sprintf("The assistant timed out after %s. Try again or ask a narrower question.", formatDurationShort(timeout)), footer))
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
		s.deliverError(sendCtx, m, q, placeholderID, formatAskError(ai.Redact(reason), footer))
		return
	}

	chunks := m.RenderAnswer(a.Text)
	emptyErr := false
	if len(chunks) == 0 {
		if a.Proposal != nil {
			chunks = []string{"Here is the change you asked for."}
		} else {
			emptyErr = true
			chunks = []string{m.FromHTML(formatAskError("The assistant returned an empty response. Try again.", ""))}
		}
	}
	if q.source.isEdit() {
		chunks[0] = editedAnswerMarker + chunks[0]
	}
	chunks[len(chunks)-1] = m.AppendTail(chunks[len(chunks)-1], "\n\n"+footer)

	var secretBtn *button
	mmOfferSecret := false
	if a.RefusedSecret != nil && st.PrivateSecrets {
		if q.isMM() && q.private {
			mmOfferSecret = true
		} else if q.isMM() {
			hint := "\n\n🔐 To view `" + a.RefusedSecret.Namespace + "/" + a.RefusedSecret.Name + "` privately via a one-time k9w link, send `secret " + q.cluster + " " + a.RefusedSecret.Namespace + "/" + a.RefusedSecret.Name + "` in a direct message to this bot."
			chunks[len(chunks)-1] = appendMMTail(chunks[len(chunks)-1], hint)
		} else if q.botName != "" && !q.user.IsBot {
			secretBtn = s.makeRefusalSecretButton(sendCtx, q, *a.RefusedSecret)
		}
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

	sent, delivered := s.deliverChunks(sendCtx, m, q, placeholderID, chunks, buttons)
	if mmOfferSecret {
		// Also when the answer itself was refused (a proxy blocking Secret-like
		// text): the short link message still gets the person to the Secret.
		s.offerMMSecretAfterRefusal(sendCtx, m, q, *a.RefusedSecret)
	}
	if !delivered {
		s.record(q, audit.Failure, a.Tools, "send_failed")
		return
	}
	q.rememberAnswer(sendCtx, m, sent)
	if emptyErr {
		s.record(q, audit.Failure, a.Tools, "empty_answer")
	} else {
		s.record(q, audit.Success, a.Tools, "")
	}

	if q.private && a.Proposal != nil && len(sent) > 0 {
		if _, err := s.sendProposal(sendCtx, m, q, a.Conv, a.Proposal); err != nil && sendCtx.Err() == nil {
			s.log.Warn("alerts: cannot send a proposal", "cluster", q.cluster, "err", err)
		}
	}
	if a.Conv == "" || len(sent) == 0 {
		return
	}
	if q.isMM() {
		if q.private {
			_ = s.SetMMPrivateConv(sendCtx, q.mmUserID, q.botHash, q.cluster, a.Conv)
			return
		}
		if err := mutate(sendCtx, s.o.Backend, clusterKey(q.cluster, keyRuntime), func(rt *runtime) error {
			now := s.now()
			if q.replyTo != "" {
				rt.MMThreads = append(rt.MMThreads, mmThread{Message: q.replyTo, ChannelID: q.channelID, Conv: a.Conv})
			}
			for _, id := range sent {
				rt.MMThreads = append(rt.MMThreads, mmThread{Message: id, ChannelID: q.channelID, Conv: a.Conv})
			}
			if n := len(rt.MMThreads) - maxThreads; n > 0 {
				rt.MMThreads = rt.MMThreads[n:]
			}
			if q.channelID != "" {
				if rt.ActiveChannels == nil {
					rt.ActiveChannels = map[string]activeConv{}
				}
				rt.ActiveChannels[q.channelID] = activeConv{Conv: a.Conv, At: now}
			}
			rt.MMActiveConv = a.Conv
			rt.MMActiveAt = now
			return nil
		}); err != nil {
			s.log.Warn("alerts: cannot remember the Mattermost-compatible thread", "cluster", q.cluster, "err", err)
		}
		return
	}
	if q.private {
		_ = s.SetPrivateConv(sendCtx, q.user.ID, q.botHash, q.cluster, a.Conv)
		return
	}
	if err := mutate(sendCtx, s.o.Backend, clusterKey(q.cluster, keyRuntime), func(rt *runtime) error {
		now := s.now()
		for _, id := range sent {
			rt.Threads = append(rt.Threads, thread{Message: parseTGID(id), ChannelID: q.channelID, Conv: a.Conv})
		}
		if n := len(rt.Threads) - maxThreads; n > 0 {
			rt.Threads = rt.Threads[n:]
		}
		if q.channelID != "" {
			if rt.ActiveChannels == nil {
				rt.ActiveChannels = map[string]activeConv{}
			}
			rt.ActiveChannels[q.channelID] = activeConv{Conv: a.Conv, At: now}
		}
		rt.ActiveConv = a.Conv
		rt.ActiveAt = now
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
	users            map[string][]time.Time
	told             map[string]time.Time
}

func newLimiter(perHour, perUser int) *limiter {
	return &limiter{perHour: perHour, perUser: perUser, users: map[string][]time.Time{}, told: map[string]time.Time{}}
}

// allow counts a question. When it refuses, first says whether the person has
// not been told in the last minute (a flood is not answered message by message).
func (l *limiter) allow(user string, now time.Time) (ok, first bool, why string) {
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

// pendingTGCodeElsewhere reports whether code is a live link code of any stored
// Telegram channel. Called after this bot's own channels did not claim it, so a
// match means the code belongs to another bot of this k9w.
func pendingTGCodeElsewhere(data map[string][]byte, code string, now time.Time) bool {
	h := hashCode(code)
	for k, raw := range data {
		if !strings.HasPrefix(k, clusterPrefix) || !strings.HasSuffix(k, "."+keyChannels) {
			continue
		}
		var cs channelStore
		if json.Unmarshal(raw, &cs) != nil {
			continue
		}
		for _, ch := range cs.Channels {
			if ch.Type != ChannelTelegram || ch.Link == nil || ch.Link.CodeHash == "" || !now.Before(ch.Link.CodeExpires) {
				continue
			}
			if subtle.ConstantTimeCompare([]byte(h), []byte(ch.Link.CodeHash)) == 1 {
				return true
			}
		}
	}
	return false
}

// editedPrivateSecret: a /secret command edited in the private chat (a typo in
// the namespace or name fixed) runs again, with the same checks as a new one.
func editedPrivateSecret(m *tgMessage, botName string) bool {
	if !m.edited || m.Chat.Type != "private" {
		return false
	}
	cmd, rest, ok := command(strings.TrimSpace(m.Text), botName)
	return ok && cmd == "/secret" && rest != ""
}
