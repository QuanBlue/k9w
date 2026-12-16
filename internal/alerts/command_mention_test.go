package alerts

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestCommandBotNamedAllForms(t *testing.T) {
	cases := []struct {
		text, bot, cmd, rest string
		ok                   bool
		otherBots            []string
		unreached            string
	}{
		// Original & /ask@bot forms (with and without trailing punctuation).
		{"/ask@vts_dms_global_bot how many", "vts_dms_global_bot", "/ask", "how many", true, nil, ""},
		{"/ask@bot_abc q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask@bot_abc, q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask@bot_abc: q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask@bot_abc. q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask@bot_abc; q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask@bot_abc! q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask@bot_abc? q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask@BOT_ABC, q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask@bot_abc,q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask@vts_dms_vn_bot: how many", "vts_dms_vn_bot", "/ask", "how many", true, nil, ""},

		// Space between /ask and @bot, or @bot anywhere in text.
		{"/ask @bot_abc q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask @bot_abc, q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask @bot_abc: q", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask @vts_dms_global_bot how many", "vts_dms_global_bot", "/ask", "how many", true, nil, ""},
		{"/ask @VTS_DMS_GLOBAL_BOT, how many", "vts_dms_global_bot", "/ask", "how many", true, nil, ""},
		{"/ask q @bot_abc", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask q @BOT_ABC?", "bot_abc", "/ask", "q", true, nil, ""},
		{"/ask check @bot_abc, pods", "bot_abc", "/ask", "check pods", true, nil, ""},
		{"/ask @vts_dms_global_bot", "vts_dms_global_bot", "/ask", "", true, nil, ""},
		{"/ask@bot_abc,", "bot_abc", "/ask", "", true, nil, ""},

		// Other bot named -> ok=false.
		{"/ask @vts_dms_global_bot how many", "vts_dms_vn_bot", "", "", false, []string{"vts_dms_global_bot"}, "vts_dms_global_bot"},
		{"/ask@vts_dms_global_bot how many", "vts_dms_vn_bot", "", "", false, []string{"vts_dms_global_bot"}, ""},
		{"/ask@vts_dms_global_bot, how many", "vts_dms_vn_bot", "", "", false, []string{"vts_dms_global_bot"}, ""},
		{"/ask how many @vts_dms_global_bot?", "vts_dms_vn_bot", "", "", false, []string{"vts_dms_global_bot"}, "vts_dms_global_bot"},
		{"/ask @other_bot, how many", "k9w_test_bot", "", "", false, []string{"other_bot"}, "other_bot"},
		{"/new @other_bot", "k9w_test_bot", "", "", false, []string{"other_bot"}, "other_bot"},

		// Multiple bots named -> each named bot answers (stripping only itself), third stays quiet.
		{"/ask @a_bot @b_bot how many", "a_bot", "/ask", "@b_bot how many", true, []string{"b_bot"}, "b_bot"},
		{"/ask @a_bot @b_bot how many", "b_bot", "/ask", "@a_bot how many", true, []string{"a_bot"}, "a_bot"},
		{"/ask @a_bot @b_bot how many", "c_bot", "", "", false, []string{"a_bot", "b_bot"}, "a_bot"},
		{"/ask@a_bot @b_bot how many", "a_bot", "/ask", "@b_bot how many", true, []string{"b_bot"}, "b_bot"},
		{"/ask@a_bot @b_bot how many", "b_bot", "/ask", "how many", true, []string{"a_bot"}, ""},
		{"/ask@a_bot @b_bot how many", "c_bot", "", "", false, []string{"a_bot", "b_bot"}, "b_bot"},

		// Unnamed commands and human @mentions keep current behaviour.
		{"/ask how many", "vts_dms_vn_bot", "/ask", "how many", true, nil, ""},
		{"/ask @quannt39 what is wrong", "vts_dms_vn_bot", "/ask", "@quannt39 what is wrong", true, nil, ""},
		{"/ask: how many", "vts_dms_vn_bot", "/ask", "how many", true, nil, ""},
		{"/ask:how many", "vts_dms_vn_bot", "/ask", "how many", true, nil, ""},
		{"/ask:", "vts_dms_vn_bot", "/ask", "", true, nil, ""},
		{"/ask @a_bot\nline 1\nline 2", "a_bot", "/ask", "line 1\nline 2", true, nil, ""},
	}
	for _, c := range cases {
		cmd, rest, ok := command(c.text, c.bot)
		if cmd != c.cmd || rest != c.rest || ok != c.ok {
			t.Errorf("command(%q, %q) = %q, %q, %v; want %q, %q, %v", c.text, c.bot, cmd, rest, ok, c.cmd, c.rest, c.ok)
		}
		pc := parseCommand(c.text, c.bot)
		if !slices.Equal(pc.otherBots, c.otherBots) {
			t.Errorf("parseCommand(%q, %q).otherBots = %v; want %v", c.text, c.bot, pc.otherBots, c.otherBots)
		}
		if got := pc.unreachedOtherBot(); got != c.unreached {
			t.Errorf("parseCommand(%q, %q).unreachedOtherBot() = %q; want %q", c.text, c.bot, got, c.unreached)
		}
	}
}

func TestScanBotMentions(t *testing.T) {
	cases := []struct {
		text, bot string
		wantText  string
		namedSelf bool
		otherBots []string
	}{
		{"@bot_abc q", "bot_abc", "q", true, nil},
		{"@BOT_ABC, q", "bot_abc", "q", true, nil},
		{"@bot_abc: q", "bot_abc", "q", true, nil},
		{"q @bot_abc!", "bot_abc", "q", true, nil},
		{"@other_bot q", "k9w_test_bot", "@other_bot q", false, []string{"other_bot"}},
		{"q @other_bot?", "k9w_test_bot", "q @other_bot?", false, []string{"other_bot"}},
		{"@a_bot @b_bot q", "a_bot", "@b_bot q", true, []string{"b_bot"}},
		{"@a_bot @b_bot q", "b_bot", "@a_bot q", true, []string{"a_bot"}},
		{"@a_bot @b_bot q", "c_bot", "@a_bot @b_bot q", false, []string{"a_bot", "b_bot"}},
		{"@quannt39 check pods", "k9w_test_bot", "@quannt39 check pods", false, nil},
		{"@bot hi", "", "@bot hi", false, []string{"bot"}},
	}
	for _, c := range cases {
		got, self, others := scanBotMentions(c.text, c.bot)
		if got != c.wantText || self != c.namedSelf || !slices.Equal(others, c.otherBots) {
			t.Errorf("scanBotMentions(%q, %q) = (%q, %v, %v); want (%q, %v, %v)",
				c.text, c.bot, got, self, others, c.wantText, c.namedSelf, c.otherBots)
		}
	}
}

func TestPrivacyHintConditionsAndRateLimit(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)

	// 1. Privacy mode ON (default in fakeTelegram) + NOT group admin ("member") + /ask @other_bot q -> replies once with hint, no AI call.
	e.deliver(t, update(groupID, 7, "/ask @other_bot why is api down?"))
	if aiQuestions(e.ai) != 0 {
		t.Fatalf("other-bot question reached AI: %+v", e.ai.questions)
	}
	msgs := e.tg.messages()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 privacy hint message, got %d: %+v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0].Text, "Telegram sent this to me, not to @other_bot, because I was the last bot to speak here (with privacy mode on, a command without @bot right after it goes to that bot). Make every k9w bot a group admin (no rights needed) so <code>/ask @other_bot …</code> works, or write <code>/ask@other_bot …</code> with no space.") {
		t.Fatalf("unexpected privacy hint HTML: %q", msgs[0].Text)
	}
	if msgs[0].Mode != "HTML" {
		t.Fatalf("privacy hint mode = %q, want HTML", msgs[0].Mode)
	}
	if e.tg.getChatMemberCalls != 1 {
		t.Fatalf("getChatMemberCalls = %d, want 1", e.tg.getChatMemberCalls)
	}

	// 2. Second message within a minute in same chat -> rate-limited (silent, no extra getChatMember call).
	e.clock.add(30 * time.Second)
	e.deliver(t, update(groupID, 7, "/ask pods status @other_bot"))
	if len(e.tg.messages()) != 1 || e.tg.getChatMemberCalls != 1 {
		t.Fatalf("expected rate-limited silence: msgs=%d calls=%d", len(e.tg.messages()), e.tg.getChatMemberCalls)
	}

	// 3. After a minute -> hint fires again (admin status still cached).
	e.clock.add(31 * time.Second)
	e.deliver(t, update(groupID, 7, "/ask @other_bot again"))
	if len(e.tg.messages()) != 2 || e.tg.getChatMemberCalls != 1 {
		t.Fatalf("expected second hint after 1m: msgs=%d calls=%d", len(e.tg.messages()), e.tg.getChatMemberCalls)
	}

	// 4. Reply to self's message naming only another bot -> no AI, hints once rate limit expires.
	e.clock.add(11 * time.Minute)
	repOther := update(groupID, 7, "@other_bot check this")
	repOther.Message.ReplyTo = &tgMessage{MessageID: 999, From: &tgUser{ID: 42}, Text: "Alert from self"}
	e.deliver(t, repOther)
	if aiQuestions(e.ai) != 0 {
		t.Fatalf("reply naming only other bot reached AI: %+v", e.ai.questions)
	}
	if len(e.tg.messages()) != 3 {
		t.Fatalf("expected privacy hint on reply naming other bot, got %d msgs", len(e.tg.messages()))
	}
	if got := last(t, e).Text; !strings.Contains(got, "Telegram sent this to me, not to @other_bot, because it replies to my message") {
		t.Fatalf("reply privacy hint does not say why: %q", got)
	}

	// 5. /ask@other_bot (already explicitly addressed with @) -> stays silent even after cooldown.
	e.clock.add(11 * time.Minute)
	e.deliver(t, update(groupID, 7, "/ask@other_bot already addressed"))
	if len(e.tg.messages()) != 3 || aiQuestions(e.ai) != 0 {
		t.Fatalf("/ask@other_bot should stay silent: msgs=%d ai=%d", len(e.tg.messages()), aiQuestions(e.ai))
	}

	// 6. Bot IS a group admin -> stays silent, caches getChatMember for ~10 min.
	e.tg.mu.Lock()
	e.tg.memberStatus[groupID] = "administrator"
	callsBefore := e.tg.getChatMemberCalls
	e.tg.mu.Unlock()
	e.clock.add(11 * time.Minute)
	e.deliver(t, update(groupID, 7, "/ask @other_bot admin check 1"))
	e.clock.add(2 * time.Minute)
	e.deliver(t, update(groupID, 7, "/ask @other_bot admin check 2"))
	e.tg.mu.Lock()
	callsAfter := e.tg.getChatMemberCalls
	e.tg.mu.Unlock()
	if len(e.tg.messages()) != 3 {
		t.Fatalf("admin bot should stay silent, got %d msgs", len(e.tg.messages()))
	}
	if callsAfter-callsBefore != 1 {
		t.Fatalf("admin cache should reuse getChatMember within 10m: delta=%d, want 1", callsAfter-callsBefore)
	}

	// 7. Privacy mode OFF (canReadAllGroupMessages == true) -> stays silent without calling getChatMember.
	e.tg.mu.Lock()
	e.tg.canReadAll[testToken] = true
	e.tg.memberStatus[groupID] = "member"
	callsBefore = e.tg.getChatMemberCalls
	e.tg.mu.Unlock()
	e.clock.add(15 * time.Minute)
	e.deliver(t, update(groupID, 7, "/ask @other_bot privacy off"))
	e.tg.mu.Lock()
	callsAfter = e.tg.getChatMemberCalls
	e.tg.mu.Unlock()
	if len(e.tg.messages()) != 3 || callsAfter != callsBefore {
		t.Fatalf("privacy-off bot should stay silent without getChatMember: msgs=%d callsDelta=%d", len(e.tg.messages()), callsAfter-callsBefore)
	}

	// 8. Reply to self's message with no bot named still answers as today.
	repSelf := update(groupID, 7, "why is it failing?")
	repSelf.Message.ReplyTo = &tgMessage{MessageID: 999, From: &tgUser{ID: 42}, Text: "Alert from self"}
	e.deliver(t, repSelf)
	if aiQuestions(e.ai) != 1 || e.ai.questions[0].Text != "why is it failing?" {
		t.Fatalf("plain reply to self failed: %+v", e.ai.questions)
	}
}

func TestMultiBotRoutingAndAllMentionFormsInGroup(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)

	// Every form naming this bot (k9w_test_bot) answers with its own mention stripped.
	inputs := []string{
		"/ask @k9w_test_bot q1",
		"/ask@k9w_test_bot q2",
		"/ask@k9w_test_bot, q3",
		"/ask@k9w_test_bot: q4",
		"/ask @k9w_test_bot, q5",
		"/ask q6 @k9w_test_bot",
		"@k9w_test_bot q7",
	}
	for i, in := range inputs {
		e.deliver(t, update(groupID, int64(100+i), in))
	}
	if aiQuestions(e.ai) != len(inputs) {
		t.Fatalf("got %d AI questions, want %d: %+v", aiQuestions(e.ai), len(inputs), e.ai.questions)
	}
	for i, q := range e.ai.questions {
		want := "q" + string(rune('1'+i))
		if q.Text != want || q.Cluster != primaryID {
			t.Errorf("input %q -> cluster=%q text=%q; want cluster=%q text=%q", inputs[i], q.Cluster, q.Text, primaryID, want)
		}
	}
}

func TestGetMeDecodeAndChannelPrivacyStatus(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, func(o *Options) {
		o.TokenFile = ""
		o.TokenKey = make([]byte, 32)
	})
	// Add one receiving channel (testToken, privacy mode ON) and one send-only channel (testToken2, privacy mode OFF).
	e.tg.mu.Lock()
	e.tg.canReadAll[testToken] = false
	e.tg.canReadAll[testToken2] = true
	e.tg.mu.Unlock()

	c1, err := newClient(e.tg.URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	me1, err := c1.getMe(ctx)
	if err != nil || me1.Username != "k9w_test_bot" || me1.CanReadAllGroupMessages {
		t.Fatalf("getMe(privacy on) = %+v, %v", me1, err)
	}
	c2, err := newClient(e.tg.URL, testToken2, nil)
	if err != nil {
		t.Fatal(err)
	}
	me2, err := c2.getMe(ctx)
	if err != nil || me2.Username != "k9w_second_bot" || !me2.CanReadAllGroupMessages {
		t.Fatalf("getMe(privacy off) = %+v, %v", me2, err)
	}

	recvOff := false
	chatID := "-100555"
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-recv", Name: "Receiving", Type: ChannelTelegram, Enabled: true, Token: testToken, ChatID: &chatID},
		{ID: "tg-send", Name: "SendOnly", Type: ChannelTelegram, Enabled: true, Token: testToken2, ChatID: &chatID, Receive: &recvOff},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}

	// Before any getMe/poll, CanReadAllGroupMessages is nil (unknown).
	if cv := channelView(t, e, "tg-recv"); cv.CanReadAllGroupMessages != nil {
		t.Fatalf("before poll, CanReadAllGroupMessages = %v, want nil", *cv.CanReadAllGroupMessages)
	}

	// Record privacy mode via setBotStatusSelf (as pollOnce / pollToken do after getMe).
	e.s.setBotStatusSelf(ctx, tokenHash(testToken), botSelf{id: me1.ID, name: me1.Username, canReadAllGroupMessages: me1.CanReadAllGroupMessages}, nil)
	e.s.setBotStatusSelf(ctx, tokenHash(testToken2), botSelf{id: me2.ID, name: me2.Username, canReadAllGroupMessages: me2.CanReadAllGroupMessages}, nil)

	cvRecv := channelView(t, e, "tg-recv")
	if cvRecv.CanReadAllGroupMessages == nil || *cvRecv.CanReadAllGroupMessages {
		t.Fatalf("tg-recv CanReadAllGroupMessages = %v, want false", cvRecv.CanReadAllGroupMessages)
	}
	// Send-only channel omits poll/privacy status.
	cvSend := channelView(t, e, "tg-send")
	if cvSend.CanReadAllGroupMessages != nil {
		t.Fatalf("tg-send CanReadAllGroupMessages = %v, want nil", *cvSend.CanReadAllGroupMessages)
	}

	// Flip privacy mode OFF and re-record via pollOnce -> ChannelView updates to true.
	if err := e.s.pollOnce(ctx, c1, tokenHash(testToken), botSelf{id: me1.ID, name: me1.Username, canReadAllGroupMessages: true}, []string{primaryID}); err != nil {
		t.Fatal(err)
	}
	cvRecv = channelView(t, e, "tg-recv")
	if cvRecv.CanReadAllGroupMessages == nil || !*cvRecv.CanReadAllGroupMessages {
		t.Fatalf("tg-recv after privacy off CanReadAllGroupMessages = %v, want true", cvRecv.CanReadAllGroupMessages)
	}
}

func TestSendHelpIncludesBotNameAndPrivacyTip(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)

	// Privacy mode ON -> /ask@k9w_test_bot example + group admin tip line.
	e.deliver(t, update(groupID, 1, "/help"))
	msgs := e.tg.messages()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 help message, got %d", len(msgs))
	}
	if !strings.Contains(msgs[0].Text, "/ask@k9w_test_bot ") || !strings.Contains(msgs[0].Text, "group admin") || !strings.Contains(msgs[0].Text, "with no space") {
		t.Fatalf("help with privacy on: %q", msgs[0].Text)
	}

	// Privacy mode OFF -> /ask@k9w_test_bot example, NO group admin tip line.
	e.tg.mu.Lock()
	e.tg.canReadAll[testToken] = true
	e.tg.mu.Unlock()
	e.deliver(t, update(groupID, 1, "/help"))
	msgs = e.tg.messages()
	if len(msgs) != 2 {
		t.Fatalf("expected 2 help messages, got %d", len(msgs))
	}
	if !strings.Contains(msgs[1].Text, "/ask@k9w_test_bot ") || strings.Contains(msgs[1].Text, "group admin") {
		t.Fatalf("help with privacy off: %q", msgs[1].Text)
	}
}

func TestAddressedBotInMessage(t *testing.T) {
	selfA := botSelf{id: 42, name: "a_bot"}
	selfB := botSelf{id: 43, name: "b_bot"}
	selfC := botSelf{id: 44, name: "c_bot"}

	k9wAlertText := plain(message{
		cluster: "default", kind: KindCrashLoop, state: "firing",
		items: []alertItem{{target: "app/api-1", detail: "5 restarts"}},
	}.html())
	cases := []struct {
		name string
		msg  tgMessage
		self botSelf
		want string
	}{
		{"slash at", tgMessage{Text: "/ask@a_bot q"}, selfB, "a_bot"},
		{"slash at punct", tgMessage{Text: "/ask@a_bot, q"}, selfB, "a_bot"},
		{"slash space at", tgMessage{Text: "/ask @a_bot q"}, selfB, "a_bot"},
		{"slash multi-space at", tgMessage{Text: "/ask     @a_bot q"}, selfB, "a_bot"},
		{"slash trailing at", tgMessage{Text: "/ask why is it failing @a_bot?"}, selfB, "a_bot"},
		{"plain mention", tgMessage{Text: "@a_bot, check pods"}, selfB, "a_bot"},
		{"casual mention", tgMessage{Text: "thanks @b_bot!"}, selfA, "b_bot"},
		{"multi bots from A", tgMessage{Text: "/ask @a_bot @b_bot status"}, selfA, "a_bot"},
		{"multi bots from B", tgMessage{Text: "/ask @a_bot @b_bot status"}, selfB, "a_bot"},
		{"multi bots from C", tgMessage{Text: "/ask @a_bot @b_bot status"}, selfC, "a_bot"},
		{"slash-at + second bot from B", tgMessage{Text: "/ask@a_bot @b_bot status"}, selfB, "a_bot"},
		{"reply to k9w bot", tgMessage{
			Text:    "why did it restart?",
			ReplyTo: &tgMessage{From: &tgUser{ID: 43, IsBot: true, Username: "b_bot"}, Text: k9wAlertText},
		}, selfA, "b_bot"},
		{"reply to non-k9w bot ignored", tgMessage{
			Text:    "/ask why did it restart?",
			ReplyTo: &tgMessage{From: &tgUser{ID: 99, IsBot: true, Username: "alertmanager_bot"}, Text: "🚨 ALERT NOTIFICATION\nPod api is crashing"},
		}, selfA, ""},
		{"reply to bot overridden by named bot", tgMessage{
			Text:    "@a_bot look at this",
			ReplyTo: &tgMessage{From: &tgUser{ID: 43, IsBot: true, Username: "b_bot"}, Text: k9wAlertText},
		}, selfB, "a_bot"},
		{"reply to self without username", tgMessage{
			Text:    "more logs",
			ReplyTo: &tgMessage{From: &tgUser{ID: 42, IsBot: true}},
		}, selfA, "a_bot"},
		{"reply to GroupAnonymousBot ignored", tgMessage{
			Text:    "/ask why?",
			ReplyTo: &tgMessage{From: &tgUser{ID: 1087968824, IsBot: true, Username: "GroupAnonymousBot"}},
		}, selfA, ""},
		{"reply to human ignored", tgMessage{
			Text:    "/ask why?",
			ReplyTo: &tgMessage{From: &tgUser{ID: 7, IsBot: false, Username: "alice"}},
		}, selfA, ""},
		{"human mention ignored", tgMessage{Text: "/ask @alice what happened"}, selfA, ""},
		{"unnamed ask", tgMessage{Text: "/ask why is api down?"}, selfA, ""},
		{"bare ask", tgMessage{Text: "/ask"}, selfA, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := addressedBotInMessage(&tc.msg, tc.self); got != tc.want {
				t.Fatalf("addressedBotInMessage(%+v, %+v) = %q, want %q", tc.msg, tc.self, got, tc.want)
			}
		})
	}
}

func newBotInstall(t *testing.T, tg *fakeTelegram, clk *clock, backend store.Backend, tok string) *env {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(tok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ai := &fakeAI{answer: Answer{Conv: "conv-1", Text: "Answer.", Tools: []string{"list"}}}
	aud := &auditRecorder{}
	logs := &syncBuffer{}
	s, err := New(Options{
		Backend: backend, Enabled: true, TokenFile: p, APIBase: tg.URL,
		AI: ai, Audit: aud, Now: clk.now, Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &env{s: s, tg: tg, ai: ai, audit: aud, clock: clk, logs: logs}
}

func TestLastAddressedUnnamedAskRouting(t *testing.T) {
	tg := newFakeTelegram(t)
	clk := &clock{t: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)}
	// Both bots are group admins (privacy mode ON at BotFather, admin in group).
	// Include a human admin with a lower ID (id=1) to verify only is_bot users count.
	tg.mu.Lock()
	tg.memberStatus[groupID] = "administrator"
	tg.chatAdmins[groupID] = []tgChatMember{
		{Status: "creator", User: tgUser{ID: 1, IsBot: false, Username: "owner"}},
		{Status: "administrator", User: tgUser{ID: 43, IsBot: true, Username: "k9w_second_bot"}},
		{Status: "administrator", User: tgUser{ID: 42, IsBot: true, Username: "k9w_test_bot"}},
	}
	tg.mu.Unlock()

	botA := newBotInstall(t, tg, clk, store.NewMemoryBackend(), testToken)  // id=42, k9w_test_bot
	botB := newBotInstall(t, tg, clk, store.NewMemoryBackend(), testToken2) // id=43, k9w_second_bot
	botA.linkGroup(t)
	botB.linkGroup(t)

	broadcast := func(u tgUpdate) {
		// Copy update so both bots receive the exact same human message.
		uA, uB := u, u
		if u.Message != nil {
			mA, mB := *u.Message, *u.Message
			uA.Message, uB.Message = &mA, &mB
		}
		botA.deliver(t, uA)
		botB.deliver(t, uB)
	}

	// 1. Fresh start: unnamed /ask -> lowest bot admin ID (botA, 42) answers; botB (43) stays silent.
	broadcast(update(groupID, 7, "/ask fresh question 1"))
	if aiQuestions(botA.ai) != 1 || aiQuestions(botB.ai) != 0 {
		t.Fatalf("fresh unnamed /ask: A=%d B=%d, want A=1 B=0", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}
	tg.mu.Lock()
	adminCalls := tg.getChatAdminsCalls
	tg.mu.Unlock()
	if adminCalls != 2 {
		t.Fatalf("getChatAdminsCalls = %d, want 2 (1 per bot)", adminCalls)
	}

	// 2. Second unnamed /ask within 10m reuses cached getChatAdministrators.
	clk.add(2 * time.Minute)
	broadcast(update(groupID, 7, "/ask fresh question 2"))
	if aiQuestions(botA.ai) != 2 || aiQuestions(botB.ai) != 0 {
		t.Fatalf("second fresh unnamed /ask: A=%d B=%d, want A=2 B=0", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}
	tg.mu.Lock()
	if tg.getChatAdminsCalls != adminCalls {
		t.Fatalf("getChatAdministrators not cached: got %d calls, want %d", tg.getChatAdminsCalls, adminCalls)
	}
	tg.mu.Unlock()

	// 3. Fresh start bare /ask -> only botA sends "Your question?" prompt.
	msgsBefore := len(tg.messages())
	broadcast(update(groupID, 7, "/ask"))
	msgs := tg.messages()[msgsBefore:]
	if len(msgs) != 1 || msgs[0].Token != testToken || !strings.Contains(msgs[0].Text, "Your question?") {
		t.Fatalf("fresh bare /ask messages = %+v, want 1 prompt from botA", msgs)
	}

	// 4. User addresses botB with extra spaces: /ask     @k9w_second_bot q -> botB answers, both track botB.
	broadcast(update(groupID, 7, "/ask     @k9w_second_bot check db"))
	if aiQuestions(botA.ai) != 2 || aiQuestions(botB.ai) != 1 {
		t.Fatalf("named botB: A=%d B=%d, want A=2 B=1", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}

	// 5. Unnamed /ask -> now botB answers, botA stays silent.
	broadcast(update(groupID, 7, "/ask what about its pvc?"))
	if aiQuestions(botA.ai) != 2 || aiQuestions(botB.ai) != 2 {
		t.Fatalf("unnamed after botB: A=%d B=%d, want A=2 B=2", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}

	// 6. Bare unnamed /ask -> now only botB sends "Your question?" prompt.
	msgsBefore = len(tg.messages())
	broadcast(update(groupID, 7, "/ask"))
	msgs = tg.messages()[msgsBefore:]
	if len(msgs) != 1 || msgs[0].Token != testToken2 || !strings.Contains(msgs[0].Text, "Your question?") {
		t.Fatalf("bare /ask after botB messages = %+v, want 1 prompt from botB", msgs)
	}

	// 7. Case-insensitive address to botA -> botA answers, next unnamed goes to botA.
	broadcast(update(groupID, 7, "/ask @K9W_TEST_BOT check api"))
	if aiQuestions(botA.ai) != 3 || aiQuestions(botB.ai) != 2 {
		t.Fatalf("named botA uppercase: A=%d B=%d, want A=3 B=2", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}
	broadcast(update(groupID, 7, "/ask show logs"))
	if aiQuestions(botA.ai) != 4 || aiQuestions(botB.ai) != 2 {
		t.Fatalf("unnamed after botA: A=%d B=%d, want A=4 B=2", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}

	// 8. Human replies to botB's k9w message (plain text, no @mention) -> botB answers, both track botB.
	k9wAlert := plain(message{
		cluster: "default", kind: KindCrashLoop, state: "firing",
		items: []alertItem{{target: "app/api-1", detail: "5 restarts"}},
	}.html())
	repB := update(groupID, 7, "why did it crash?")
	repB.Message.ReplyTo = &tgMessage{MessageID: 800, From: &tgUser{ID: 43, IsBot: true, Username: "k9w_second_bot"}, Text: k9wAlert}
	broadcast(repB)
	if aiQuestions(botA.ai) != 4 || aiQuestions(botB.ai) != 3 {
		t.Fatalf("reply to botB: A=%d B=%d, want A=4 B=3", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}
	broadcast(update(groupID, 7, "/ask follow up"))
	if aiQuestions(botA.ai) != 4 || aiQuestions(botB.ai) != 4 {
		t.Fatalf("unnamed after reply to botB: A=%d B=%d, want A=4 B=4", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}

	// 9. Human replies to botA with /ask (no @mention) -> only botA answers, botB stays silent, both track botA.
	clk.add(2 * time.Minute)
	repAskA := update(groupID, 7, "/ask explain this alert")
	repAskA.Message.ReplyTo = &tgMessage{MessageID: 801, From: &tgUser{ID: 42, IsBot: true, Username: "k9w_test_bot"}, Text: k9wAlert}
	broadcast(repAskA)
	if aiQuestions(botA.ai) != 5 || aiQuestions(botB.ai) != 4 {
		t.Fatalf("/ask reply to botA: A=%d B=%d, want A=5 B=4", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}
	broadcast(update(groupID, 7, "/ask another follow up"))
	if aiQuestions(botA.ai) != 6 || aiQuestions(botB.ai) != 4 {
		t.Fatalf("unnamed after /ask reply to botA: A=%d B=%d, want A=6 B=4", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}

	// 10. Multiple bots named in one message: both answer it, both track the FIRST named bot (botB).
	broadcast(update(groupID, 7, "/ask @k9w_second_bot @k9w_test_bot status"))
	if aiQuestions(botA.ai) != 7 || aiQuestions(botB.ai) != 5 {
		t.Fatalf("multi-bot named: A=%d B=%d, want A=7 B=5", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}
	broadcast(update(groupID, 7, "/ask who is active"))
	if aiQuestions(botA.ai) != 7 || aiQuestions(botB.ai) != 6 {
		t.Fatalf("unnamed after multi-bot: A=%d B=%d, want A=7 B=6", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}
}

func TestLastAddressedPrivacyOffAndPrivacyOnModes(t *testing.T) {
	// 1. Privacy mode OFF (can_read_all_group_messages=true, NOT admin) still applies last-addressed routing.
	e := newEnv(t, nil)
	e.linkGroup(t)
	e.tg.mu.Lock()
	e.tg.canReadAll[testToken] = true
	e.tg.memberStatus[groupID] = "member"
	e.tg.mu.Unlock()

	e.deliver(t, update(groupID, 7, "/ask @other_bot check"))
	e.deliver(t, update(groupID, 7, "/ask follow up"))
	if aiQuestions(e.ai) != 0 {
		t.Fatalf("privacy-off bot should stay silent when other_bot was last addressed, got %d", aiQuestions(e.ai))
	}
	e.deliver(t, update(groupID, 7, "/ask @k9w_test_bot check"))
	e.deliver(t, update(groupID, 7, "/ask follow up 2"))
	if aiQuestions(e.ai) != 2 {
		t.Fatalf("privacy-off bot should answer when self was last addressed, got %d", aiQuestions(e.ai))
	}

	// 2. Privacy mode ON and NOT group admin keeps today's behaviour (answers unnamed /ask even if another bot was seen).
	ePriv := newEnv(t, nil)
	ePriv.linkGroup(t)
	ePriv.deliver(t, update(groupID, 7, "/ask @other_bot check"))
	ePriv.deliver(t, update(groupID, 7, "/ask unnamed in privacy mode"))
	if aiQuestions(ePriv.ai) != 1 || ePriv.ai.questions[0].Text != "unnamed in privacy mode" {
		t.Fatalf("privacy-mode non-admin should still answer unnamed /ask: %+v", ePriv.ai.questions)
	}
}

func TestLastAddressedGetChatAdministratorsFailureFailsOpen(t *testing.T) {
	tg := newFakeTelegram(t)
	clk := &clock{t: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)}
	tg.mu.Lock()
	tg.memberStatus[groupID] = "administrator"
	tg.fail["getChatAdministrators"] = "Bad Request: chat not found"
	tg.mu.Unlock()

	botB := newBotInstall(t, tg, clk, store.NewMemoryBackend(), testToken2) // id=43
	botB.linkGroup(t)

	botB.deliver(t, update(groupID, 7, "/ask fresh when api fails"))
	if aiQuestions(botB.ai) != 1 || botB.ai.questions[0].Text != "fresh when api fails" {
		t.Fatalf("getChatAdministrators failure should fail open and answer: %+v", botB.ai.questions)
	}
}

func TestLastAddressedPersistenceAndExpiry(t *testing.T) {
	ctx := t.Context()
	tg := newFakeTelegram(t)
	clk := &clock{t: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)}
	tg.mu.Lock()
	tg.memberStatus[groupID] = "administrator"
	tg.chatAdmins[groupID] = []tgChatMember{
		{Status: "administrator", User: tgUser{ID: 42, IsBot: true, Username: "k9w_test_bot"}},
		{Status: "administrator", User: tgUser{ID: 43, IsBot: true, Username: "k9w_second_bot"}},
	}
	tg.mu.Unlock()

	backendA := store.NewMemoryBackend()
	backendB := store.NewMemoryBackend()
	botA1 := newBotInstall(t, tg, clk, backendA, testToken)  // id=42
	botB1 := newBotInstall(t, tg, clk, backendB, testToken2) // id=43
	botA1.linkGroup(t)
	botB1.linkGroup(t)

	// Address botB (higher ID), persisting to both bots' stores.
	u := update(groupID, 7, "/ask @k9w_second_bot check db")
	uB := u
	mB := *u.Message
	uB.Message = &mB
	botA1.deliver(t, u)
	botB1.deliver(t, uB)
	if aiQuestions(botA1.ai) != 0 || aiQuestions(botB1.ai) != 1 {
		t.Fatalf("initial named botB: A=%d B=%d", aiQuestions(botA1.ai), aiQuestions(botB1.ai))
	}

	// Verify store Check passes with persisted LastAddressed.
	for name, b := range map[string]store.Backend{"A": backendA, "B": backendB} {
		snap, err := b.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := Check(snap.Data); err != nil {
			t.Fatalf("Check(%s) failed: %v", name, err)
		}
	}

	// Simulate restart / another replica with empty in-memory caches on the same stores.
	clk.add(23*time.Hour + 59*time.Minute)
	botA2 := newBotInstall(t, tg, clk, backendA, testToken)
	botB2 := newBotInstall(t, tg, clk, backendB, testToken2)

	uAfter := update(groupID, 7, "/ask after restart before 24h")
	uAfterB := uAfter
	mAfterB := *uAfter.Message
	uAfterB.Message = &mAfterB
	botA2.deliver(t, uAfter)
	botB2.deliver(t, uAfterB)
	if aiQuestions(botA2.ai) != 0 || aiQuestions(botB2.ai) != 1 {
		t.Fatalf("persisted before 24h: A=%d B=%d, want A=0 B=1", aiQuestions(botA2.ai), aiQuestions(botB2.ai))
	}

	// Cross 24h boundary -> entry expires -> falls back to lowest-ID bot admin (botA, id=42).
	clk.add(2 * time.Minute)
	uExp := update(groupID, 7, "/ask after 24h expiry")
	uExpB := uExp
	mExpB := *uExp.Message
	uExpB.Message = &mExpB
	botA2.deliver(t, uExp)
	botB2.deliver(t, uExpB)
	if aiQuestions(botA2.ai) != 1 || aiQuestions(botB2.ai) != 1 {
		t.Fatalf("after 24h expiry: A=%d B=%d, want A=1 B=1", aiQuestions(botA2.ai), aiQuestions(botB2.ai))
	}
}
