package alerts

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

// Telegram's rule for a deep-link start payload (?startgroup=<payload>).
var startPayloadRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func TestStartPayloadLinksLikeLinkCommand(t *testing.T) {
	e := newEnv(t, nil)
	code, _, err := e.s.LinkCode(t.Context(), primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if !startPayloadRE.MatchString(code) {
		t.Fatalf("link code %q is not a valid Telegram start payload", code)
	}
	// A wrong payload in an unlinked group is a wrong try and gets the not-linked answer.
	wrong := update(groupID, 7, "/start@k9w_test_bot WRONGCODE")
	e.deliver(t, wrong)
	if v, _ := e.s.View(t.Context(), primaryID); v.Linked {
		t.Fatal("a wrong start payload linked the group")
	}
	if m := last(t, e); m.Chat != groupID || !strings.Contains(m.Text, "Chat not linked") {
		t.Fatalf("wrong payload answer: %+v", m)
	}
	recs, _, _ := e.s.loadChannelRecords(mustSnap(t, e).Data, primaryID)
	if len(recs) == 0 || recs[0].Link == nil || recs[0].Link.Tries != 1 {
		t.Fatalf("wrong payload not counted as a try: %+v", recs)
	}

	// What Telegram sends after "Add to group" with ?startgroup=<code>.
	e.deliver(t, update(groupID, 7, "/start@k9w_test_bot "+code))
	v, _ := e.s.View(t.Context(), primaryID)
	if !v.Linked || v.ChatID != "-100555" {
		t.Fatalf("start payload did not link: %+v", v)
	}
	if m := last(t, e); !strings.Contains(m.Text, "Group linked to k9w") {
		t.Fatalf("link reply: %+v", m)
	}
	ev := e.audit.events[len(e.audit.events)-1]
	if ev.Action != audit.TelegramLink || !strings.Contains(ev.Detail, "cluster=default") || !strings.Contains(ev.Detail, "via=startgroup") {
		t.Fatalf("audit: %+v", ev)
	}
	// The code is spent: a second start in another group does not link it.
	e.deliver(t, update(groupID2, 7, "/start@k9w_test_bot "+code))
	if v, _ := e.s.View(t.Context(), primaryID); v.ChatID != "-100555" {
		t.Fatalf("reused start payload moved the link: %+v", v)
	}
	// A bare /start in the linked group still answers with the help text.
	e.deliver(t, update(groupID, 7, "/start"))
	if m := last(t, e); !strings.Contains(m.Text, "k9w bot") {
		t.Fatalf("bare /start: %+v", m)
	}
	// The plain /link path keeps its audit detail.
	code2, _, _ := e.s.LinkCode(t.Context(), primaryID)
	e.deliver(t, update(groupID2, 8, "/link "+code2))
	ev = e.audit.events[len(e.audit.events)-1]
	if ev.Action != audit.TelegramLink || strings.Contains(ev.Detail, "via=") {
		t.Fatalf("/link audit: %+v", ev)
	}
}

func mustSnap(t *testing.T, e *env) struct{ Data map[string][]byte } {
	t.Helper()
	snap, err := e.s.loadSnap(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return struct{ Data map[string][]byte }{snap.Data}
}

func botStateOf(t *testing.T, e *env, tok string) botState {
	t.Helper()
	bs, err := decode[botState](mustSnap(t, e).Data, botKey(tokenHash(tok)))
	if err != nil {
		t.Fatal(err)
	}
	return bs
}

func TestSeenChatsCapAndMerge(t *testing.T) {
	var bs botState
	base := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	for i := range maxSeenChats + 5 {
		u := update(-1000-int64(i), 1, "hi")
		u.Message.Chat.Title = "G" + string(rune('A'+i))
		noteSeenChats(&bs, []tgUpdate{u}, base.Add(time.Duration(i)*time.Minute))
	}
	// A private chat and an update without a message are not groups.
	noteSeenChats(&bs, []tgUpdate{update(555, 555, "hi"), {UpdateID: 1}}, base.Add(time.Hour))
	if len(bs.SeenChats) != maxSeenChats {
		t.Fatalf("seen chats = %d, want %d", len(bs.SeenChats), maxSeenChats)
	}
	for _, c := range bs.SeenChats {
		if c.ID > -1005 {
			t.Fatalf("an oldest chat was kept: %+v", c)
		}
		if c.ID == 555 {
			t.Fatal("a private chat was recorded")
		}
	}
	// Seeing a kept chat again moves its time forward and takes the new title.
	u := update(-1010, 1, "again")
	u.Message.Chat.Title = "Renamed"
	noteSeenChats(&bs, []tgUpdate{u}, base.Add(2*time.Hour))
	for _, c := range bs.SeenChats {
		if c.ID == -1010 && (c.Title != "Renamed" || !c.LastSeen.Equal(base.Add(2*time.Hour))) {
			t.Fatalf("merge: %+v", c)
		}
	}
	if len(bs.SeenChats) != maxSeenChats {
		t.Fatalf("merge grew the list: %d", len(bs.SeenChats))
	}

	// The poll itself records the groups of its updates in the bot state.
	e := newEnv(t, nil)
	cb := tgUpdate{UpdateID: nextUID(), Callback: &tgCallback{ID: "cb", Data: "new:default", Message: &tgMessage{MessageID: 5, Chat: tgChat{ID: groupID2, Type: "supergroup", Title: "Second"}}}}
	e.deliver(t, update(groupID, 7, "hello"), cb)
	got := botStateOf(t, e, testToken).SeenChats
	if len(got) != 2 || got[0].ID != groupID || got[0].Title != "Ops team" || got[1].ID != groupID2 || got[0].LastSeen.IsZero() {
		t.Fatalf("polled seen chats: %+v", got)
	}
}

func TestChatMovedTo(t *testing.T) {
	list := addChatMigration(nil, -1, -2, time.Unix(1, 0))
	list = addChatMigration(list, -2, -3, time.Unix(2, 0))
	if got := chatMovedTo(list, -1); got != -3 {
		t.Fatalf("chain: %d", got)
	}
	if got := chatMovedTo(list, -9); got != 0 {
		t.Fatalf("unknown chat moved to %d", got)
	}
	for i := range maxChatMigrations + 3 {
		list = addChatMigration(list, int64(-100-i), int64(-200-i), time.Unix(int64(10+i), 0))
	}
	if len(list) != maxChatMigrations || chatMovedTo(list, -1) != 0 {
		t.Fatalf("migrations not capped oldest first: %d", len(list))
	}
}

func helmChatIDEnv(t *testing.T, chatID int64) *env {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "alerts-config.json")
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{"clusters": map[string]any{primaryID: map[string]any{"chatId": chatID}}},
	})
	return newEnv(t, func(o *Options) { o.ConfigFile = cfgPath })
}

func TestMigrationWithHelmChatID(t *testing.T) {
	const oldID, newID = int64(-5533424406), int64(-1005533424406)
	e := helmChatIDEnv(t, oldID)
	if v, _ := e.s.View(t.Context(), primaryID); v.Channels[0].LinkSource != SourceFile || v.Channels[0].MigratedTo != "" {
		t.Fatalf("before: %+v", v.Channels)
	}
	// Telegram's service message in the old basic group.
	mig := update(oldID, 7, "")
	mig.Message.Chat.Type = "group"
	mig.Message.MigrateToChatID = newID
	e.deliver(t, mig)

	v, _ := e.s.View(t.Context(), primaryID)
	ch := v.Channels[0]
	if ch.ChatID != "-5533424406" || ch.LinkSource != SourceFile || ch.MigratedTo != "-1005533424406" {
		t.Fatalf("after migration: %+v", ch)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "moved to a supergroup") ||
		!strings.Contains(logs, "oldChatId=-5533424406") || !strings.Contains(logs, "newChatId=-1005533424406") ||
		!strings.Contains(logs, "alerts.telegram.clusters.default.chatId") {
		t.Fatalf("migration log: %s", logs)
	}
	bs := botStateOf(t, e, testToken)
	if len(bs.Migrations) != 1 || bs.Migrations[0].From != oldID || bs.Migrations[0].To != newID {
		t.Fatalf("migrations: %+v", bs.Migrations)
	}
	// Both chats are listed, the new one as the supergroup it became.
	var sawOld, sawNew bool
	for _, c := range bs.SeenChats {
		sawOld = sawOld || (c.ID == oldID && c.MigratedTo == newID)
		sawNew = sawNew || (c.ID == newID && c.MigratedFrom == oldID && c.Type == "supergroup")
	}
	if !sawOld || !sawNew {
		t.Fatalf("seen chats: %+v", bs.SeenChats)
	}
	// The second service message (in the new supergroup) logs nothing new.
	from := update(newID, 7, "")
	from.Message.MigrateFromChatID = oldID
	e.deliver(t, from)
	if n := strings.Count(e.logs.String(), "moved to a supergroup"); n != 1 {
		t.Fatalf("migration warned %d times", n)
	}
	if len(e.tg.messages()) != 0 {
		t.Fatalf("a service message was answered: %+v", e.tg.messages())
	}

	// A question in the new supergroup gets the Helm explanation, not "Chat not linked", once a day.
	e.deliver(t, update(newID, 7, "/ask are we fine?"), update(newID, 7, "/ask still?"))
	msgs := e.tg.messages()
	if len(msgs) != 1 {
		t.Fatalf("answers in the new group: %+v", msgs)
	}
	m := msgs[0]
	if m.Chat != newID || !strings.Contains(m.Text, "Group moved to a supergroup") || strings.Contains(m.Text, "Chat not linked") ||
		!strings.Contains(m.Text, "<code>-1005533424406</code>") || !strings.Contains(m.Text, "<code>-5533424406</code>") ||
		!strings.Contains(m.Text, "helm upgrade &lt;release&gt; &lt;chart&gt; -n &lt;namespace&gt; --reuse-values --set alerts.telegram.clusters.default.chatId=-1005533424406") {
		t.Fatalf("moved answer: %+v", m)
	}
	if len(m.Buttons) != 1 || m.Buttons[0].Text != "Open k9w Admin" || !strings.Contains(m.Buttons[0].URL, "admin/clusters") {
		t.Fatalf("moved answer button: %+v", m.Buttons)
	}
	if len(e.ai.questions) != 0 {
		t.Fatalf("the moved group reached the assistant: %+v", e.ai.questions)
	}
}

func TestMigrationFromMessageAndConsoleLink(t *testing.T) {
	// migrate_from_chat_id alone (the message in the new supergroup) is enough for a Helm chat ID.
	const oldID, newID = int64(-4001), int64(-1004001)
	e := helmChatIDEnv(t, oldID)
	from := update(newID, 7, "")
	from.Message.MigrateFromChatID = oldID
	e.deliver(t, from)
	if v, _ := e.s.View(t.Context(), primaryID); v.Channels[0].MigratedTo != "-1004001" || v.Channels[0].ChatID != "-4001" {
		t.Fatalf("migrate_from on a Helm chat ID: %+v", v.Channels[0])
	}

	// A console-linked channel follows either service message, and never shows a warning.
	e2 := newEnv(t, nil)
	e2.linkGroup(t)
	from2 := update(-100999, 7, "")
	from2.Message.MigrateFromChatID = groupID
	e2.deliver(t, from2)
	v, _ := e2.s.View(t.Context(), primaryID)
	if v.ChatID != "-100999" || v.Channels[0].MigratedTo != "" {
		t.Fatalf("console link after migrate_from: chat=%s %+v", v.ChatID, v.Channels[0])
	}
	if strings.Contains(e2.logs.String(), "moved to a supergroup") {
		t.Fatalf("console link logged a Helm warning: %s", e2.logs.String())
	}
}

func TestNotLinkedText(t *testing.T) {
	got := formatNotLinked(tgChat{ID: -1001234567890, Title: "Ops <team>"})
	want := "ℹ️ <b>Chat not linked</b>\nThis chat <b>Ops &lt;team&gt;</b> (<code>-1001234567890</code>) is not linked to k9w.\n" +
		"Link it from k9w Admin with <code>/link &lt;code&gt;</code>, or paste this chat ID there."
	if got != want {
		t.Fatalf("not linked:\n%s\nwant\n%s", got, want)
	}
	if got := formatNotLinked(tgChat{ID: -42}); !strings.Contains(got, "This chat (<code>-42</code>) is not linked to k9w.") {
		t.Fatalf("not linked without a title: %s", got)
	}

	e := newEnv(t, nil)
	e.deliver(t, update(groupID, 7, "/ask hello"))
	m := last(t, e)
	if m.Chat != groupID || m.Text != formatNotLinked(tgChat{ID: groupID, Title: "Ops team"}) {
		t.Fatalf("not linked answer: %+v", m)
	}
	if len(m.Buttons) != 1 || m.Buttons[0].Text != "Open k9w Admin" || !strings.HasPrefix(m.Buttons[0].URL, "https://k9w.example.com/") {
		t.Fatalf("not linked button: %+v", m.Buttons)
	}
}

func TestTelegramChatsView(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	e.tg.mu.Lock()
	e.tg.memberStatus[groupID] = "administrator"
	e.tg.canReadAll[testToken] = false
	e.tg.mu.Unlock()
	u2 := update(groupID2, 7, "lunch?")
	u2.Message.Chat.Title = "Other team"
	e.deliver(t, u2)
	e.clock.add(time.Minute)
	e.deliver(t, update(groupID, 7, "hello"))

	v, err := e.s.TelegramChats(t.Context(), primaryID, ChannelTelegram)
	if err != nil {
		t.Fatal(err)
	}
	if v.TokenOK == nil || !*v.TokenOK || v.BotName != "k9w_test_bot" || v.CanReadAllGroupMessages == nil || *v.CanReadAllGroupMessages || !v.Receive {
		t.Fatalf("bot status: %+v", v)
	}
	if len(v.Chats) != 2 || v.Chats[0].ID != "-100555" || v.Chats[0].Member != "administrator" || v.Chats[1].ID != "-100666" ||
		v.Chats[1].Title != "Other team" || v.Chats[1].Member != "member" || v.Chats[0].LastSeen == "" {
		t.Fatalf("chats (newest first): %+v", v.Chats)
	}
	if v.Linked == nil || v.Linked.ChatID != "-100555" || !v.Linked.Seen || v.Linked.Member != "administrator" || v.Linked.LastSeen != v.Chats[0].LastSeen {
		t.Fatalf("linked: %+v", v.Linked)
	}
	// getChatMember answers are cached briefly.
	e.tg.mu.Lock()
	calls := e.tg.getChatMemberCalls
	e.tg.mu.Unlock()
	if _, err := e.s.TelegramChats(t.Context(), primaryID, ChannelTelegram); err != nil {
		t.Fatal(err)
	}
	e.tg.mu.Lock()
	again := e.tg.getChatMemberCalls
	e.tg.mu.Unlock()
	if again != calls {
		t.Fatalf("getChatMember not cached: %d -> %d", calls, again)
	}

	if _, err := e.s.TelegramChats(t.Context(), primaryID, "nope"); err == nil {
		t.Fatal("unknown channel accepted")
	}
	// A bot that left a group shows as such.
	if got := memberStatus(tgChatMember{}, &apiError{Code: 403, Desc: "Forbidden: bot was kicked from the supergroup chat"}); got != "kicked" {
		t.Fatalf("kicked: %q", got)
	}
	if got := memberStatus(tgChatMember{}, &apiError{Code: 400, Desc: "Bad Request: chat not found"}); got != "not_found" {
		t.Fatalf("not found: %q", got)
	}
	if got := memberStatus(tgChatMember{}, &apiError{Code: 403, Desc: "Forbidden: bot is not a member of the supergroup chat"}); got != "left" {
		t.Fatalf("left: %q", got)
	}
}
