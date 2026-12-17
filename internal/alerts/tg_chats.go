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
)

// Telegram groups a bot sees, group migrations (a basic group that Telegram
// turns into a supergroup gets a new chat ID), and the admin view of both
// (TelegramChats), used by the Alerts tab to fill and check a channel's chat ID.

const (
	// maxSeenChats bounds the groups remembered per bot token (oldest dropped).
	maxSeenChats = 20
	// maxChatMigrations bounds the group migrations remembered per bot token.
	maxChatMigrations = 20
	// tgMemberCacheTTL is how long the admin view reuses getMe and
	// getChatMember answers: briefly, so a view refresh after promoting the
	// bot shows the new status soon.
	tgMemberCacheTTL = time.Minute
	// tgChatsLookupTimeout bounds the Telegram calls of one admin view.
	tgChatsLookupTimeout = 5 * time.Second
)

// seenChat is a group or supergroup a bot got an update from.
type seenChat struct {
	ID           int64     `json:"id"`
	Title        string    `json:"title,omitempty"`
	Type         string    `json:"type,omitempty"`
	LastSeen     time.Time `json:"lastSeen,omitzero"`
	MigratedTo   int64     `json:"migratedTo,omitempty"`
	MigratedFrom int64     `json:"migratedFrom,omitempty"`
}

// chatMigration records that Telegram moved group From to supergroup To.
type chatMigration struct {
	From int64     `json:"from"`
	To   int64     `json:"to"`
	At   time.Time `json:"at,omitzero"`
}

func isGroupChatType(t string) bool { return t == "group" || t == "supergroup" }

// migration returns the old and new chat IDs of a migration service message:
// migrate_to_chat_id arrives in the old group, migrate_from_chat_id in the new
// supergroup. Both are zero for any other message.
func (m *tgMessage) migration() (from, to int64) {
	switch {
	case m.MigrateToChatID != 0:
		return m.Chat.ID, m.MigrateToChatID
	case m.MigrateFromChatID != 0:
		return m.MigrateFromChatID, m.Chat.ID
	}
	return 0, 0
}

// updateMessage is the message of u that names a chat (nil: none).
func updateMessage(u tgUpdate) *tgMessage {
	switch {
	case u.Message != nil:
		return u.Message
	case u.EditedMessage != nil:
		return u.EditedMessage
	case u.Callback != nil:
		return u.Callback.Message
	}
	return nil
}

// noteSeenChats records in bs the groups of updates and the migrations they
// announce. It runs inside the write that stores the poll offset, so it costs
// no extra write.
func noteSeenChats(bs *botState, updates []tgUpdate, now time.Time) {
	for _, u := range updates {
		m := updateMessage(u)
		if m == nil || m.Chat.ID == 0 || !isGroupChatType(m.Chat.Type) {
			continue
		}
		title := clipRunes(strings.TrimSpace(m.Chat.Title), 128)
		bs.SeenChats = upsertSeenChat(bs.SeenChats, seenChat{ID: m.Chat.ID, Title: title, Type: m.Chat.Type, LastSeen: now})
		if from, to := m.migration(); from != 0 && to != 0 && from != to {
			bs.Migrations = addChatMigration(bs.Migrations, from, to, now)
			bs.SeenChats = upsertSeenChat(bs.SeenChats, seenChat{ID: from, MigratedTo: to})
			bs.SeenChats = upsertSeenChat(bs.SeenChats, seenChat{ID: to, Title: title, Type: "supergroup", LastSeen: now, MigratedFrom: from})
		}
	}
}

// upsertSeenChat merges c into list (non-empty fields win, LastSeen only
// moves forward) and drops the least recently seen chat beyond maxSeenChats.
func upsertSeenChat(list []seenChat, c seenChat) []seenChat {
	for i := range list {
		if list[i].ID != c.ID {
			continue
		}
		if c.Title != "" {
			list[i].Title = c.Title
		}
		if c.Type != "" {
			list[i].Type = c.Type
		}
		if c.LastSeen.After(list[i].LastSeen) {
			list[i].LastSeen = c.LastSeen
		}
		if c.MigratedTo != 0 {
			list[i].MigratedTo = c.MigratedTo
		}
		if c.MigratedFrom != 0 {
			list[i].MigratedFrom = c.MigratedFrom
		}
		return list
	}
	list = append(list, c)
	for len(list) > maxSeenChats {
		oldest := 0
		for i := 1; i < len(list); i++ {
			if list[i].LastSeen.Before(list[oldest].LastSeen) {
				oldest = i
			}
		}
		list = slices.Delete(list, oldest, oldest+1)
	}
	return list
}

func addChatMigration(list []chatMigration, from, to int64, at time.Time) []chatMigration {
	for i := range list {
		if list[i].From == from {
			list[i].To, list[i].At = to, at
			return list
		}
	}
	list = append(list, chatMigration{From: from, To: to, At: at})
	for len(list) > maxChatMigrations {
		oldest := 0
		for i := 1; i < len(list); i++ {
			if list[i].At.Before(list[oldest].At) {
				oldest = i
			}
		}
		list = slices.Delete(list, oldest, oldest+1)
	}
	return list
}

// chatMovedTo follows the recorded migrations of chat (a few hops at most)
// and returns the chat ID it lives under now; 0 when it never moved.
func chatMovedTo(list []chatMigration, chat int64) int64 {
	cur := int64(0)
	next := chat
	for range 4 {
		found := false
		for _, m := range list {
			if m.From == next && m.To != 0 && m.To != chat {
				cur, next, found = m.To, m.To, true
				break
			}
		}
		if !found {
			break
		}
	}
	return cur
}

// helmChatIDKey is the Helm value of a cluster's primary Telegram chat ID.
func helmChatIDKey(cluster string) string {
	return "alerts.telegram.clusters." + cluster + ".chatId"
}

// helmChatIDCommand is the helm upgrade line that sets a cluster's chat ID.
// The release, chart and namespace stay placeholders: k9w does not know them.
func helmChatIDCommand(cluster string, chatID int64) string {
	return "helm upgrade <release> <chart> -n <namespace> --reuse-values --set " + helmChatIDKey(cluster) + "=" + strconv.FormatInt(chatID, 10)
}

// warnFileChatMoved logs, once per process, that a group whose chat ID comes
// from Helm moved to a supergroup: k9w cannot change a Helm value.
func (s *Service) warnFileChatMoved(cluster string, from, to int64) {
	key := fmt.Sprintf("%s|%d|%d", cluster, from, to)
	s.tgHintMu.Lock()
	if s.tgMovedWarned == nil {
		s.tgMovedWarned = map[string]bool{}
	}
	already := s.tgMovedWarned[key]
	if !already && len(s.tgMovedWarned) < 256 {
		s.tgMovedWarned[key] = true
	}
	s.tgHintMu.Unlock()
	if already {
		return
	}
	s.log.Warn("alerts: the Telegram group moved to a supergroup, but its chat ID comes from Helm: update "+helmChatIDKey(cluster),
		"cluster", cluster, "oldChatId", from, "newChatId", to)
}

// onChatMigrated handles a migration service message: console-linked channels
// follow the group to its new chat ID; a chat ID from Helm cannot be changed
// here, so it is logged (the new ID is kept in the bot state for the Alerts tab
// and for the answer in the new group).
func (s *Service) onChatMigrated(ctx context.Context, tokHash string, m *tgMessage, clusterIDs []string, data map[string][]byte) {
	from, to := m.migration()
	if from == 0 || to == 0 {
		return
	}
	var targets []string
	for _, cid := range clusterIDs {
		st, _ := s.settingsFromData(data, cid)
		chs, err := s.channelsFromData(data, cid)
		if err != nil {
			s.log.Warn("alerts: cannot read the linked group", "cluster", cid, "err", err)
			continue
		}
		for _, ch := range chs {
			if !ch.receives() || !ch.isEnabledForDelivery(st) || ch.link.ChatID != from {
				continue
			}
			if ch.tokErr != nil || ch.tok == "" || tokenHash(ch.tok) != tokHash {
				continue
			}
			if ch.linkSrc == SourceFile {
				if m.Chat.ID == from && m.Chat.Title != "" {
					s.rememberTGChatTitle(from, m.Chat.Title)
				}
				s.warnFileChatMoved(cid, from, to)
				continue
			}
			if !slices.Contains(targets, cid) {
				targets = append(targets, cid)
			}
		}
	}
	// Update every enabled console-linked channel of this bot on those clusters.
	for _, cid := range targets {
		_ = s.mutateChannelsWithData(ctx, cid, func(data map[string][]byte, cur []ChannelRecord) ([]ChannelRecord, error) {
			st, _ := s.settingsFromData(data, cid)
			init := s.channelsInitialized(data, cid)
			changed := false
			for i := range cur {
				if cur[i].Type != ChannelTelegram || cur[i].Link == nil || cur[i].Link.ChatID != from {
					continue
				}
				if cur[i].ID == ChannelTelegram && s.tgLinkFromFile(cid) {
					continue
				}
				rc := s.resolveChannel(data, cid, cur[i])
				rc.initialized = init
				if !rc.isEnabledForDelivery(st) || rc.tokErr != nil || rc.tok == "" || tokenHash(rc.tok) != tokHash {
					continue
				}
				cur[i].Link.ChatID = to
				changed = true
			}
			if !changed {
				return nil, errKeep
			}
			return cur, nil
		})
	}
}

// fileChatMovedHere reports the clusters whose Helm chat ID names a group
// that moved to chat (and the old ID), for the answer in the new supergroup.
func (s *Service) fileChatMovedHere(data map[string][]byte, tokHash string, clusterIDs []string, chat int64) (from int64, cids []string) {
	bs, err := decode[botState](data, botKey(tokHash))
	if err != nil || len(bs.Migrations) == 0 {
		return 0, nil
	}
	for _, cid := range clusterIDs {
		st, _ := s.settingsFromData(data, cid)
		chs, cerr := s.channelsFromData(data, cid)
		if cerr != nil {
			continue
		}
		for _, ch := range chs {
			if ch.linkSrc != SourceFile || ch.link.ChatID == 0 || !ch.receives() || !ch.isEnabledForDelivery(st) {
				continue
			}
			if ch.tokErr != nil || ch.tok == "" || tokenHash(ch.tok) != tokHash {
				continue
			}
			if chatMovedTo(bs.Migrations, ch.link.ChatID) == chat {
				from = ch.link.ChatID
				if !slices.Contains(cids, cid) {
					cids = append(cids, cid)
				}
			}
		}
	}
	return from, cids
}

// formatNotLinked answers a chat that is not linked to any cluster on this bot.
func formatNotLinked(chat tgChat) string {
	id := "<code>" + strconv.FormatInt(chat.ID, 10) + "</code>"
	who := "(" + id + ")"
	if t := strings.Join(strings.Fields(chat.Title), " "); t != "" {
		who = "<b>" + escape(clipRunes(t, 64)) + "</b> (" + id + ")"
	}
	return "ℹ️ <b>Chat not linked</b>\nThis chat " + who + " is not linked to k9w.\n" +
		"Link it from k9w Admin with <code>/link &lt;code&gt;</code>, or paste this chat ID there."
}

// formatChatMoved answers the new supergroup of a group whose chat ID comes
// from Helm: k9w still sends to the old ID until Helm is updated.
func formatChatMoved(cids []string, from, to int64) string {
	var b strings.Builder
	b.WriteString("ℹ️ <b>Group moved to a supergroup</b>\n")
	b.WriteString("Telegram gave this group a new chat ID: <code>" + strconv.FormatInt(to, 10) + "</code> (was <code>" + strconv.FormatInt(from, 10) + "</code>). ")
	b.WriteString("The old ID comes from Helm, so k9w cannot follow it.\n")
	for _, cid := range cids {
		b.WriteString("Update Helm <code>" + escape(helmChatIDKey(cid)) + "</code>:\n")
		b.WriteString("<code>" + escape(helmChatIDCommand(cid, to)) + "</code>\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// TGChatView is one group a Telegram bot saw, for the admin console.
type TGChatView struct {
	ID           string `json:"id"`
	Title        string `json:"title,omitempty"`
	Type         string `json:"type,omitempty"`
	LastSeen     string `json:"lastSeen,omitempty"`
	MigratedTo   string `json:"migratedTo,omitempty"`
	MigratedFrom string `json:"migratedFrom,omitempty"`
	// Member is the bot's own status there from getChatMember: "creator",
	// "administrator", "member", "restricted", "left", "kicked" or
	// "not_found"; empty when unknown.
	Member string `json:"member,omitempty"`
}

// TGLinkedChatView is what the bot knows about a channel's chat ID.
type TGLinkedChatView struct {
	ChatID     string `json:"chatId"`
	Member     string `json:"member,omitempty"`
	Seen       bool   `json:"seen"`
	LastSeen   string `json:"lastSeen,omitempty"`
	MigratedTo string `json:"migratedTo,omitempty"`
}

// TGChatsView answers GET /api/admin/clusters/{id}/alerts/channels/{cid}/telegram-chats
// (super-admin only): the groups the channel's bot got updates from, and a
// status of the channel's own chat ID.
type TGChatsView struct {
	BotName string `json:"botName,omitempty"`
	// TokenOK is true when getMe answered, false when Telegram refused the
	// token, and absent when it is unknown (no token, or Telegram unreachable).
	TokenOK    *bool  `json:"tokenOk,omitempty"`
	TokenError string `json:"tokenError,omitempty"`
	// CanReadAllGroupMessages is getMe's privacy-mode flag (false: privacy mode on).
	CanReadAllGroupMessages *bool `json:"canReadAllGroupMessages,omitempty"`
	// Receive is false for a send-only channel: k9w never reads its bot, so
	// it sees no groups.
	Receive bool              `json:"receive"`
	Chats   []TGChatView      `json:"chats"`
	Linked  *TGLinkedChatView `json:"linked,omitempty"`
}

type tgMeEntry struct {
	me  tgUser
	err error
	at  time.Time
}

type tgMemberEntry struct {
	status string
	at     time.Time
}

// tgMe is getMe for the admin view, cached for tgMemberCacheTTL per token.
func (s *Service) tgMe(ctx context.Context, c *client, tokHash string) (tgUser, error) {
	now := s.now()
	s.tgHintMu.Lock()
	if e, ok := s.tgMeCache[tokHash]; ok && now.Sub(e.at) < tgMemberCacheTTL {
		s.tgHintMu.Unlock()
		return e.me, e.err
	}
	s.tgHintMu.Unlock()
	me, err := c.getMe(ctx)
	var ae *apiError
	if err != nil && !errors.As(err, &ae) {
		return me, err // network trouble: ask again next time
	}
	s.tgHintMu.Lock()
	if s.tgMeCache == nil || len(s.tgMeCache) >= 64 {
		s.tgMeCache = map[string]tgMeEntry{}
	}
	s.tgMeCache[tokHash] = tgMeEntry{me: me, err: err, at: now}
	s.tgHintMu.Unlock()
	return me, err
}

// memberStatus maps a getChatMember answer to TGChatView.Member.
func memberStatus(cm tgChatMember, err error) string {
	if err == nil {
		return cm.Status
	}
	var ae *apiError
	if !errors.As(err, &ae) {
		return ""
	}
	desc := strings.ToLower(ae.Desc)
	switch {
	case strings.Contains(desc, "kicked"):
		return "kicked"
	case ae.Code == http.StatusForbidden:
		return "left"
	case strings.Contains(desc, "chat not found"):
		return "not_found"
	}
	return ""
}

// tgMemberStatus is the bot's status in chat, cached for tgMemberCacheTTL.
func (s *Service) tgMemberStatus(ctx context.Context, c *client, tokHash string, botID, chat int64) string {
	now := s.now()
	key := tgAdminKey{tokHash: tokHash, chatID: chat}
	s.tgHintMu.Lock()
	if e, ok := s.tgMemberCache[key]; ok && now.Sub(e.at) < tgMemberCacheTTL {
		s.tgHintMu.Unlock()
		return e.status
	}
	s.tgHintMu.Unlock()
	status := memberStatus(c.getChatMember(ctx, chat, botID))
	if status == "" {
		return ""
	}
	s.tgHintMu.Lock()
	if s.tgMemberCache == nil {
		s.tgMemberCache = map[tgAdminKey]tgMemberEntry{}
	} else if len(s.tgMemberCache) >= 256 {
		for k, e := range s.tgMemberCache {
			if now.Sub(e.at) >= tgMemberCacheTTL {
				delete(s.tgMemberCache, k)
			}
		}
	}
	s.tgMemberCache[key] = tgMemberEntry{status: status, at: now}
	s.tgHintMu.Unlock()
	return status
}

// TelegramChats is the admin view of the groups the bot of a Telegram channel
// sees, with the bot's status in each (super-admin only: chat titles and IDs
// of every group the bot is in, including other clusters').
func (s *Service) TelegramChats(ctx context.Context, cluster, channelID string) (TGChatsView, error) {
	return s.TelegramChatsFor(ctx, cluster, channelID, 0)
}

// TelegramChatsFor is TelegramChats with Linked about chatID instead of the
// stored chat ID when chatID is not 0: the console tests a typed chat ID
// before it is saved, with a fresh getChatMember (no cache).
func (s *Service) TelegramChatsFor(ctx context.Context, cluster, channelID string, chatID int64) (TGChatsView, error) {
	out := TGChatsView{Chats: []TGChatView{}}
	cluster, err := normCluster(cluster)
	if err != nil {
		return out, err
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return out, err
	}
	chs, err := s.channelsFromData(snap.Data, cluster)
	if err != nil {
		return out, err
	}
	idx := slices.IndexFunc(chs, func(c resolvedChannel) bool { return c.rec.ID == channelID && c.rec.Type == ChannelTelegram })
	if idx < 0 {
		return out, invalidf("no Telegram channel %q on this cluster", channelID)
	}
	ch := chs[idx]
	out.Receive = !ch.sendOnly
	if ch.tokErr != nil || ch.tok == "" {
		if ch.tokErr != nil {
			out.TokenError = ch.tokErr.Error()
		}
		return out, nil
	}
	c, err := newClient(s.o.APIBase, ch.tok, s.o.HTTPClient)
	if err != nil {
		f := false
		out.TokenOK, out.TokenError = &f, err.Error()
		return out, nil
	}
	tokHash := tokenHash(ch.tok)
	bs, _ := decode[botState](snap.Data, botKey(tokHash))
	out.BotName = bs.BotName

	lctx, cancel := context.WithTimeout(ctx, tgChatsLookupTimeout)
	defer cancel()
	me, merr := s.tgMe(lctx, c, tokHash)
	var ae *apiError
	switch {
	case merr == nil:
		t := true
		out.TokenOK = &t
		if me.Username != "" {
			out.BotName = me.Username
		}
		v := me.CanReadAllGroupMessages
		out.CanReadAllGroupMessages = &v
	case errors.As(merr, &ae) && (ae.Code == http.StatusUnauthorized || ae.Code == http.StatusNotFound):
		f := false
		out.TokenOK, out.TokenError = &f, merr.Error()
	default:
		out.TokenError = merr.Error()
	}

	list := slices.Clone(bs.SeenChats)
	slices.SortStableFunc(list, func(a, b seenChat) int { return b.LastSeen.Compare(a.LastSeen) })
	for _, sc := range list {
		cv := TGChatView{ID: strconv.FormatInt(sc.ID, 10), Title: sc.Title, Type: sc.Type}
		if !sc.LastSeen.IsZero() {
			cv.LastSeen = sc.LastSeen.UTC().Format(time.RFC3339)
		}
		if sc.MigratedTo != 0 {
			cv.MigratedTo = strconv.FormatInt(sc.MigratedTo, 10)
		}
		if sc.MigratedFrom != 0 {
			cv.MigratedFrom = strconv.FormatInt(sc.MigratedFrom, 10)
		}
		out.Chats = append(out.Chats, cv)
	}
	linkChat := ch.link.ChatID
	if chatID != 0 {
		linkChat = chatID
	}
	if linkChat != 0 {
		lv := &TGLinkedChatView{ChatID: strconv.FormatInt(linkChat, 10)}
		for _, sc := range list {
			if sc.ID == linkChat {
				lv.Seen = !sc.LastSeen.IsZero()
				if lv.Seen {
					lv.LastSeen = sc.LastSeen.UTC().Format(time.RFC3339)
				}
			}
		}
		if to := chatMovedTo(bs.Migrations, linkChat); to != 0 {
			lv.MigratedTo = strconv.FormatInt(to, 10)
		}
		out.Linked = lv
	}

	// The bot's status per group, in parallel and only while getMe works (a
	// migrated basic group no longer exists, so it is not asked about).
	if merr == nil && me.ID != 0 {
		var wg sync.WaitGroup
		for i := range out.Chats {
			if out.Chats[i].MigratedTo != "" {
				continue
			}
			id, _ := strconv.ParseInt(out.Chats[i].ID, 10, 64)
			wg.Go(func() { out.Chats[i].Member = s.tgMemberStatus(lctx, c, tokHash, me.ID, id) })
		}
		if out.Linked != nil && out.Linked.MigratedTo == "" {
			if chatID != 0 {
				wg.Go(func() { out.Linked.Member = memberStatus(c.getChatMember(lctx, linkChat, me.ID)) })
			} else {
				wg.Go(func() { out.Linked.Member = s.tgMemberStatus(lctx, c, tokHash, me.ID, linkChat) })
			}
		}
		wg.Wait()
	}
	return out, nil
}

// checkTGChatJoined refuses a typed chat ID the bot is not in: a wrong or
// mistyped ID would be saved as linked and every alert to it would fail.
// An unchanged chat ID is not asked about again. tok is the token typed with
// it, else the channel's stored or Helm token.
func (s *Service) checkTGChatJoined(ctx context.Context, cluster, channelID, tok string, chatID int64) error {
	if tok == "" && channelID != "" {
		snap, err := s.loadSnap(ctx)
		if err != nil {
			return err
		}
		chs, err := s.channelsFromData(snap.Data, cluster)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(chs, func(c resolvedChannel) bool { return c.rec.ID == channelID }); i >= 0 {
			if chs[i].link.ChatID == chatID {
				return nil
			}
			tok = chs[i].tok
		}
	}
	if tok == "" {
		return invalidf("set the bot token first: k9w checks that the bot is in group %d before saving it", chatID)
	}
	c, err := newClient(s.o.APIBase, tok, s.o.HTTPClient)
	if err != nil {
		return invalidf("%s", err.Error())
	}
	lctx, cancel := context.WithTimeout(ctx, tgChatsLookupTimeout)
	defer cancel()
	me, err := s.tgMe(lctx, c, tokenHash(tok))
	if err != nil {
		return invalidf("cannot check chat %d: getMe failed (%v)", chatID, err)
	}
	switch st := memberStatus(c.getChatMember(lctx, chatID, me.ID)); st {
	case "creator", "administrator", "member", "restricted":
		return nil
	case "left", "kicked":
		return invalidf("@%s is not in chat %d (%s): add the bot to the group first, or use Link code", me.Username, chatID, st)
	case "not_found":
		return invalidf("chat %d not found for @%s: check the ID (a group ID starts with -100), or use Link code", chatID, me.Username)
	default:
		return invalidf("cannot check that @%s is in chat %d (Telegram did not answer): try again", me.Username, chatID)
	}
}
