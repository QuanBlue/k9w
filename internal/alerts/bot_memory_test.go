package alerts

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBotNameParsing(t *testing.T) {
	if isTGUsername("a-b") || !isTGUsername("A_1") {
		t.Error("usernames")
	}
	if got := appendUniqueFold([]string{"Bot"}, "bot"); len(got) != 1 {
		t.Error(got)
	}
	if pc := parseCommand("/ask@ hello", "me_bot"); pc.ok || pc.cmd != "" {
		t.Errorf("an empty target is not a command: %+v", pc)
	}
	for _, text := range []string{"", "  ", "/ask@ x", "/ask@no-name x", "hello @nobody"} {
		if got := firstNamedBot(text, "me_bot"); got != "" {
			t.Errorf("%q names %q", text, got)
		}
	}
	self := botSelf{id: 42, name: "me_bot"}
	if got := addressedBotInMessage(nil, self); got != "" {
		t.Error(got)
	}
	reply := func(from tgUser) *tgMessage {
		return &tgMessage{Text: "why?", ReplyTo: &tgMessage{From: &from, Text: "plain"}}
	}
	// A reply to this bot names it, by the message's username or by its own.
	for want, m := range map[string]*tgMessage{
		"Me_Bot": reply(tgUser{ID: 42, IsBot: true, Username: "Me_Bot"}),
		"me_bot": reply(tgUser{ID: 42, IsBot: true}),
	} {
		if got := addressedBotInMessage(m, self); got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
	if got := addressedBotInMessage(reply(tgUser{ID: 42}), botSelf{id: 42}); got != "" {
		t.Errorf("no usable name: %q", got)
	}
	if got := addressedBotInMessage(reply(tgUser{ID: 7, IsBot: true, Username: "other_bot"}), self); got != "" {
		t.Errorf("a reply to another program names no k9w: %q", got)
	}
}

func TestNonK9wBotList(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	list := []nonK9wBot{{ID: 1, Username: "a_bot", At: now}}
	// The same bot seen again keeps one row, with what is newly known.
	list = upsertNonK9wBot(list, 1, "b_bot", now.Add(time.Minute))
	list = upsertNonK9wBot(list, 0, "B_BOT", now)
	if len(list) != 1 || list[0].Username != "B_BOT" || !list[0].At.Equal(now.Add(time.Minute)) {
		t.Errorf("%+v", list)
	}
	full := []nonK9wBot{}
	for i := range maxNonK9wBotsPerChat {
		at := now.Add(time.Duration(i) * time.Second)
		if i == 3 {
			at = now.Add(-time.Hour)
		}
		full = append(full, nonK9wBot{ID: int64(i + 1), At: at})
	}
	full = upsertNonK9wBot(full, 999, "", now)
	if len(full) != maxNonK9wBotsPerChat || slices.ContainsFunc(full, func(b nonK9wBot) bool { return b.ID == 4 }) {
		t.Error("the oldest entry makes room")
	}
	if got, changed := removeNonK9wBot(nil, 1, ""); got != nil || changed {
		t.Error("empty list")
	}
	two := []nonK9wBot{{ID: 1}, {ID: 2}}
	if got, changed := removeNonK9wBot(two, 1, ""); !changed || len(got) != 1 || got[0].ID != 2 {
		t.Error(got, changed)
	}
	if got, changed := removeNonK9wBot([]nonK9wBot{{ID: 1}}, 1, ""); got != nil || !changed {
		t.Error(got, changed)
	}
	if isKnownNonK9wUsername("", two) || !isKnownNonK9wUsername("A_bot", []nonK9wBot{{Username: "a_BOT"}}) {
		t.Error("lookup by name")
	}
}

// What a bot remembers about a group is bounded, in memory and in the store:
// expired entries go first, then the oldest chat.
func TestBotChatMemoryIsBounded(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, nil)
	now := e.clock.now()
	old := now.Add(-2 * lastAddressedTTL)
	const tok = "hash"
	err := mutate(ctx, e.s.o.Backend, botKey(tok), func(bs *botState) error {
		bs.NonK9wBots, bs.LastAddressed = map[string][]nonK9wBot{}, map[string]lastAddressedBot{}
		for i := range maxLastAddressed {
			at := now.Add(-time.Duration(i) * time.Second)
			bs.NonK9wBots[strconv.Itoa(i+1)] = []nonK9wBot{{ID: 5, At: at}}
			bs.LastAddressed[strconv.Itoa(i+1)] = lastAddressedBot{Bot: "x_bot", At: at}
		}
		bs.NonK9wBots["expired"] = []nonK9wBot{{ID: 5, At: old}}
		bs.LastAddressed["expired"] = lastAddressedBot{Bot: "x_bot", At: old}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e.s.tgNonK9wBots, e.s.tgLastAddressed = map[tgAdminKey][]nonK9wBot{}, map[tgAdminKey]lastAddressedBot{}
	for i := range 300 {
		k := tgAdminKey{tokHash: tok, chatID: int64(i + 1000)}
		at := old
		if i%2 == 0 {
			at = now
		}
		e.s.tgNonK9wBots[k] = []nonK9wBot{{ID: 1, At: at}}
		e.s.tgLastAddressed[k] = lastAddressedBot{Bot: "x_bot", At: at}
	}
	e.s.recordNonK9wBot(ctx, tok, -1, tgUser{ID: 9, Username: "new_bot"})
	e.s.recordLastAddressed(ctx, tok, -1, "new_bot")
	if len(e.s.tgNonK9wBots) != 151 || len(e.s.tgLastAddressed) != 151 {
		t.Errorf("memory: %d %d", len(e.s.tgNonK9wBots), len(e.s.tgLastAddressed))
	}
	bs, err := read[botState](ctx, e.s.o.Backend, botKey(tok))
	if err != nil {
		t.Fatal(err)
	}
	oldest := strconv.Itoa(maxLastAddressed)
	for name, m := range map[string]bool{
		"nonK9w":        bs.NonK9wBots[oldest] == nil && bs.NonK9wBots["expired"] == nil && len(bs.NonK9wBots) == maxLastAddressed,
		"lastAddressed": bs.LastAddressed[oldest].Bot == "" && bs.LastAddressed["expired"].Bot == "" && len(bs.LastAddressed) == maxLastAddressed,
	} {
		if !m {
			t.Errorf("%s store not bounded", name)
		}
	}

	// Nothing is recorded without a bot, a chat or an identity.
	for _, u := range []tgUser{{}, {Username: "bad name"}, {ID: 1, Username: "GroupAnonymousBot"}} {
		e.s.recordNonK9wBot(ctx, tok, -2, u)
	}
	e.s.recordNonK9wBot(ctx, "", -2, tgUser{ID: 1})
	e.s.recordLastAddressed(ctx, tok, 0, "x_bot")
	if e.s.nonK9wBotsFor(tok, -2, nil) != nil || e.s.nonK9wBotsFor("", -2, nil) != nil || e.s.lastAddressedBotFor("", -2, nil) != "" {
		t.Error("recorded something for no one")
	}
	e.s.forgetNonK9wBot(ctx, "", -1, tgUser{ID: 9}, nil)
	e.s.forgetNonK9wBot(ctx, tok, -1, tgUser{ID: 12345}, nil)
	if len(e.s.nonK9wBotsFor(tok, -1, nil)) != 1 {
		t.Error("forgot the wrong bot")
	}

	// Forgetting: one of two stays, the last one removes the chat.
	e.s.recordNonK9wBot(ctx, tok, -1, tgUser{ID: 10})
	for _, id := range []int64{9, 10} {
		snap, err := e.s.loadSnap(ctx)
		if err != nil {
			t.Fatal(err)
		}
		e.s.forgetNonK9wBot(ctx, tok, -1, tgUser{ID: id}, snap.Data)
	}
	bs, _ = read[botState](ctx, e.s.o.Backend, botKey(tok))
	if _, ok := bs.NonK9wBots["-1"]; ok || len(e.s.nonK9wBotsFor(tok, -1, nil)) != 0 {
		t.Error("chat not forgotten")
	}

	// A bot known only in memory is dropped there; the store is unchanged.
	fs := &faultStore{}
	e.s.o.Backend = fs
	e.s.recordNonK9wBot(ctx, tok, -3, tgUser{ID: 11})
	e.s.recordNonK9wBot(ctx, tok, -3, tgUser{ID: 12})
	e.s.forgetNonK9wBot(ctx, tok, -3, tgUser{ID: 11}, nil)
	if got := e.s.nonK9wBotsFor(tok, -3, nil); len(got) != 1 {
		t.Error(got)
	}
}

func TestBotChatMemoryStoreFailureIsLogged(t *testing.T) {
	ctx := t.Context()
	fs := &scriptedStore{}
	e := newEnv(t, func(o *Options) { o.Backend = fs })
	e.s.recordNonK9wBot(ctx, "h", -1, tgUser{ID: 8})
	fs.set(func(s *scriptedStore) { s.saveErr = errors.New("save down") })
	e.s.recordNonK9wBot(ctx, "h", -1, tgUser{ID: 9})
	e.s.recordLastAddressed(ctx, "h", -1, "x_bot")
	// The memory of this replica still has both.
	if e.s.lastAddressedBotFor("h", -1, nil) != "x_bot" || len(e.s.nonK9wBotsFor("h", -1, nil)) != 2 {
		t.Error("lost from memory")
	}
	e.s.forgetNonK9wBot(ctx, "h", -1, tgUser{ID: 8}, nil)
	for _, want := range []string{"cannot persist non-k9w bot list", "cannot persist last-addressed bot", "cannot update non-k9w bot list"} {
		if !strings.Contains(e.logs.String(), want) {
			t.Errorf("not logged: %s", want)
		}
	}
}

func TestAdminBotElection(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, nil)
	c, err := newClient(e.tg.URL, testToken, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	self := botSelf{id: 42, name: "k9w_test_bot"}
	if !e.s.isLowestAdminBot(ctx, c, "h", botSelf{}, -1, nil) {
		t.Error("an unknown self answers")
	}
	e.tg.chatAdmins[-1] = []tgChatMember{{User: tgUser{ID: 0, IsBot: true}}, {User: tgUser{ID: 7, IsBot: true, Username: "other_bot"}}, {User: tgUser{ID: 42, IsBot: true}}, {User: tgUser{ID: 1}}}
	if e.s.isLowestAdminBot(ctx, c, "h", self, -1, nil) {
		t.Error("a bot with a lower ID wins")
	}
	// A cached entry with a zero ID is skipped, not elected.
	e.s.tgBotAdminsCache[tgAdminKey{"h", -9}] = tgBotAdminsEntry{bots: []tgBotAdmin{{}, {id: 42}}, at: e.clock.now()}
	if !e.s.isLowestAdminBot(ctx, c, "h", self, -9, nil) {
		t.Error("self is the only usable admin")
	}
	old := e.clock.now().Add(-2 * tgAdminCacheTTL)
	for i := range 300 {
		k := tgAdminKey{tokHash: "h", chatID: int64(i + 1000)}
		e.s.tgBotAdminsCache[k] = tgBotAdminsEntry{at: old}
	}
	if _, ok := e.s.chatBotAdmins(ctx, c, "h", -2); !ok || len(e.s.tgBotAdminsCache) > 4 {
		t.Errorf("expired admin lists are kept: %d", len(e.s.tgBotAdminsCache))
	}
	for _, id := range [][2]int64{{0, -1}, {42, 0}} {
		if _, ok := e.s.isGroupAdmin(ctx, c, "h", id[0], id[1]); ok {
			t.Error("looked up without ids")
		}
	}
	e.s.tgAdminCache = map[tgAdminKey]tgAdminEntry{}
	for i := range 300 {
		e.s.tgAdminCache[tgAdminKey{tokHash: "h", chatID: int64(i + 1000)}] = tgAdminEntry{at: old}
	}
	if _, ok := e.s.isGroupAdmin(ctx, c, "h", 42, -3); !ok || len(e.s.tgAdminCache) != 1 {
		t.Errorf("expired entries are kept: %d", len(e.s.tgAdminCache))
	}
	e.tg.mu.Lock()
	e.tg.fail["getChatMember"] = "no"
	e.tg.mu.Unlock()
	if _, ok := e.s.isGroupAdmin(ctx, c, "h", 42, -4); ok {
		t.Error("an error is not an answer")
	}

	// The privacy hint: only in groups, once per wait, not for admins.
	m := &tgMessage{MessageID: 1, Chat: tgChat{ID: -5, Type: "private"}}
	e.s.maybeHintPrivacy(ctx, c, "h", self, m, "other_bot", true)
	m.Chat.Type = "group"
	e.s.maybeHintPrivacy(ctx, c, "h", self, m, "other_bot", true) // admin lookup fails
	if len(e.tg.messages()) != 0 {
		t.Fatal("hinted", e.tg.messages())
	}
	e.tg.mu.Lock()
	delete(e.tg.fail, "getChatMember")
	e.tg.mu.Unlock()
	e.s.tgPrivacyHintAt = map[tgAdminKey]time.Time{}
	for i := range 300 {
		e.s.tgPrivacyHintAt[tgAdminKey{tokHash: "h", chatID: int64(i + 1000)}] = old.Add(-tgPrivacyHintWait)
	}
	e.s.maybeHintPrivacy(ctx, c, "h", self, m, "other_bot", true)
	e.s.maybeHintPrivacy(ctx, c, "h", self, m, "other_bot", true)
	if len(e.tg.messages()) != 1 || len(e.s.tgPrivacyHintAt) != 1 {
		t.Errorf("%d hints, %d remembered", len(e.tg.messages()), len(e.s.tgPrivacyHintAt))
	}
}

func TestReplyFailuresAreLogged(t *testing.T) {
	e := newEnv(t, nil)
	c, err := newClient(e.tg.URL, testToken, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	e.tg.mu.Lock()
	e.tg.fail["sendMessage"] = "Forbidden"
	e.tg.mu.Unlock()
	m := &tgMessenger{c: c}
	ctx := context.Background()
	e.s.replyMsg(ctx, m, "-1", "", "hi")
	e.s.replyWithLinkMsg(ctx, m, "-1", "", "hi", "/x", "open")
	if n := strings.Count(e.logs.String(), "cannot reply in chat"); n != 2 {
		t.Errorf("logged %d", n)
	}
}
