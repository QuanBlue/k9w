package alerts

import (
	"slices"
	"strings"
	"testing"
	"time"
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
	if !strings.Contains(msgs[0].Text, "If @other_bot does not answer, Telegram did not pass the message to it: make @other_bot a group admin (no rights needed), or write <code>/ask@other_bot …</code>") {
		t.Fatalf("unexpected privacy hint HTML: %q", msgs[0].Text)
	}
	if msgs[0].Mode != "HTML" {
		t.Fatalf("privacy hint mode = %q, want HTML", msgs[0].Mode)
	}
	if e.tg.getChatMemberCalls != 1 {
		t.Fatalf("getChatMemberCalls = %d, want 1", e.tg.getChatMemberCalls)
	}

	// 2. Second message within 10 min in same chat -> rate-limited (silent, no extra getChatMember call).
	e.clock.add(5 * time.Minute)
	e.deliver(t, update(groupID, 7, "/ask pods status @other_bot"))
	if len(e.tg.messages()) != 1 || e.tg.getChatMemberCalls != 1 {
		t.Fatalf("expected rate-limited silence: msgs=%d calls=%d", len(e.tg.messages()), e.tg.getChatMemberCalls)
	}

	// 3. After 10 min -> hint fires again (and refreshes expired admin cache).
	e.clock.add(6 * time.Minute)
	e.deliver(t, update(groupID, 7, "/ask @other_bot again"))
	if len(e.tg.messages()) != 2 || e.tg.getChatMemberCalls != 2 {
		t.Fatalf("expected second hint after 10m: msgs=%d calls=%d", len(e.tg.messages()), e.tg.getChatMemberCalls)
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
	if !strings.Contains(msgs[0].Text, "/ask@k9w_test_bot ") || !strings.Contains(msgs[0].Text, "group admin") {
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
