package alerts

import (
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestIsK9wMessage(t *testing.T) {
	botAuthor := &tgUser{ID: 43, IsBot: true, Username: "other_k9w_bot"}
	humanAuthor := &tgUser{ID: 7, IsBot: false, Username: "alice"}
	anonAuthor := &tgUser{ID: 1087968824, IsBot: true, Username: "GroupAnonymousBot"}

	alertFiring := plain(message{
		cluster: "default", kind: KindCrashLoop, state: "firing",
		items: []alertItem{{target: "app/api-1", detail: "restarted 5 times"}},
	}.html())
	alertDisplayAndURL := plain(message{
		cluster: "prod", displayName: "Production", kind: KindOOM, state: "firing",
		base: "https://k9w.example.com/c/prod", publicURL: "https://k9w.example.com",
		items: []alertItem{
			{target: "app/api-1", detail: "OOMKilled", ns: "app", name: "api-1"},
			{target: "app/api-2", detail: "OOMKilled", ns: "app", name: "api-2"},
		},
	}.html())
	alertRepeat := plain(message{
		cluster: "staging", displayName: "Staging", kind: KindNodeNotReady, state: "repeat",
		items: []alertItem{{target: "node-1", detail: "NotReady"}},
	}.html())
	alertResolved := plain(message{
		cluster: "prod", kind: KindPVCUsage, state: "resolved",
		items: []alertItem{{target: "app/data-0"}},
	}.html())
	var manyItems []alertItem
	for range expandAlertItems + 2 {
		manyItems = append(manyItems, alertItem{target: "app/pod", detail: "Pending"})
	}
	alertExpanded := plain(message{
		cluster: "prod", kind: KindPodPending, state: "firing", items: manyItems,
	}.html())

	chunks := Render("Pod `api-1` is crashing due to OOM.")
	answerSimple := plain(appendTail(chunks[len(chunks)-1], "\n\n"+formatFooter("k9w AI", "prod", "")))
	answerDisplay := plain(appendTail(chunks[len(chunks)-1], "\n\n"+formatFooter("k9w AI", "default", "VN Prod")))
	answerEdited := plain(editedAnswerMarker + appendTail(chunks[len(chunks)-1], "\n\n"+formatFooter("k9w AI", "prod", "Production")))
	answerErr := plain(formatAskError("The assistant timed out after 6m.", formatFooter("k9w AI", "prod", "")))

	testMsgPlain := plain(formatTestMessage("default", "", ""))
	testMsgFull := plain(formatTestMessage("prod", "Production", "https://k9w.example.com/k9w"))
	linkedMsg := plain(formatLinked("prod", "Production", botSelf{id: 43, name: "other_k9w_bot"}))
	helpSingle := plain(formatHelp([]string{"prod"}, botSelf{id: 43, name: "other_k9w_bot"}))
	helpMulti := plain(formatHelp([]string{"default", "prod"}, botSelf{id: 43, name: "other_k9w_bot"}))
	askPrompt := plain(askPromptHTML)
	newConv := plain("🔄 <b>Started a new conversation</b>\nCluster: <code>prod</code>\nYour next question starts fresh.")

	// Every alert kind produced by k9w's formatter must be recognised.
	for _, kind := range Kinds {
		rendered := plain(message{
			cluster: "prod", displayName: "Prod", kind: kind, state: "firing",
			items: []alertItem{{target: "ns/obj", detail: "detail"}},
		}.html())
		m := &tgMessage{From: botAuthor, Text: rendered}
		if !isK9wMessage(m) {
			t.Errorf("isK9wMessage returned false for real alert kind %q:\n%s", kind, rendered)
		}
	}

	cases := []struct {
		name        string
		msg         *tgMessage
		wantOK      bool
		wantCluster string
	}{
		{"alert firing default", &tgMessage{From: botAuthor, Text: alertFiring}, true, "default"},
		{"alert firing displayName and URL", &tgMessage{From: botAuthor, Text: alertDisplayAndURL}, true, "Production (prod)"},
		{"alert repeat Still open", &tgMessage{From: botAuthor, Text: alertRepeat}, true, "Staging (staging)"},
		{"alert resolved", &tgMessage{From: botAuthor, Text: alertResolved}, true, "prod"},
		{"alert expanded blockquote", &tgMessage{From: botAuthor, Text: alertExpanded}, true, "prod"},
		{"alert future rule with text_link footer", &tgMessage{
			From: botAuthor,
			Text: "🔴 [prod] Future k9w rule\n\n• app/api-1\n\nProduction (prod) · k9w.example.com/k9w",
			Entities: []tgEntity{
				{Type: "text_link", URL: "https://k9w.example.com/k9w/"},
			},
		}, true, "Production (prod)"},
		{"AI answer simple", &tgMessage{From: botAuthor, Text: answerSimple}, true, "prod"},
		{"AI answer with display name", &tgMessage{From: botAuthor, Text: answerDisplay}, true, "VN Prod (default)"},
		{"AI answer edited", &tgMessage{From: botAuthor, Text: answerEdited}, true, "Production (prod)"},
		{"AI error with footer", &tgMessage{From: botAuthor, Text: answerErr}, true, "prod"},
		{"test message simple", &tgMessage{From: botAuthor, Text: testMsgPlain}, true, "default"},
		{"test message display and URL", &tgMessage{From: botAuthor, Text: testMsgFull}, true, "Production (prod)"},
		{"group linked confirmation", &tgMessage{From: botAuthor, Text: linkedMsg}, true, "Production (prod)"},
		{"help single cluster", &tgMessage{From: botAuthor, Text: helpSingle}, true, "prod"},
		{"help multi cluster", &tgMessage{From: botAuthor, Text: helpMulti}, true, ""},
		{"ask prompt", &tgMessage{From: botAuthor, Text: askPrompt}, true, ""},
		{"new conversation notice", &tgMessage{From: botAuthor, Text: newConv}, true, "prod"},
		{"nil From still inspects text", &tgMessage{Text: answerSimple}, true, "prod"},

		// Negative examples.
		{"nil message", nil, false, ""},
		{"empty bot message", &tgMessage{From: botAuthor, Text: ""}, false, ""},
		{"alertmanager style notification", &tgMessage{
			From: &tgUser{ID: 10, IsBot: true, Username: "alertmanager_bot"},
			Text: "🚨 ALERT NOTIFICATION\n\nAlert: KubePodCrashLooping\nSeverity: critical\nCluster: prod\nNamespace: default\nPod: api-7d9f8c-abc12\nSummary: Pod has restarted 5 times in 10m.",
		}, false, ""},
		{"grafana bot with text_link", &tgMessage{
			From:     &tgUser{ID: 11, IsBot: true, Username: "grafana_bot"},
			Text:     "Grafana: Click Here\nHigh CPU on prod",
			Entities: []tgEntity{{Type: "text_link", URL: "https://grafana.example.com/d/abc"}},
		}, false, ""},
		{"bracket cluster prefix alone is not enough", &tgMessage{
			From: &tgUser{ID: 12, IsBot: true, Username: "other_bot"},
			Text: "[prod] Pod api-1 restarted\nCheck logs",
		}, false, ""},
		{"alert header without k9w footer rejected", &tgMessage{
			From: &tgUser{ID: 12, IsBot: true, Username: "other_bot"},
			Text: "🔴 [prod] Crash loop\n• app/api-1",
		}, false, ""},
		{"unknown title without text_link or state prefix rejected", &tgMessage{
			From: &tgUser{ID: 12, IsBot: true, Username: "other_bot"},
			Text: "🔴 [prod] Custom monitor rule\n\n• app/api-1\n\nprod",
		}, false, ""},
		{"plain non-k9w bot text", &tgMessage{
			From: &tgUser{ID: 12, IsBot: true, Username: "deploy_bot"},
			Text: "Deployment v1.2.3 succeeded.",
		}, false, ""},
		{"human message", &tgMessage{
			From: humanAuthor,
			Text: "Can someone check pod api-1?",
		}, false, ""},
		{"human pasting k9w alert is not k9w bot message", &tgMessage{
			From: humanAuthor,
			Text: alertFiring,
		}, false, ""},
		{"GroupAnonymousBot is not k9w bot message", &tgMessage{
			From: anonAuthor,
			Text: alertFiring,
		}, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotOK, gotCluster := parseK9wMessage(tc.msg)
			if gotOK != tc.wantOK || gotCluster != tc.wantCluster {
				t.Fatalf("parseK9wMessage() = (%v, %q), want (%v, %q)", gotOK, gotCluster, tc.wantOK, tc.wantCluster)
			}
			if isK9wMessage(tc.msg) != tc.wantOK {
				t.Fatalf("isK9wMessage() = %v, want %v", isK9wMessage(tc.msg), tc.wantOK)
			}
		})
	}
}

func TestK9wRedirect(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	e.tg.mu.Lock()
	e.tg.memberStatus[groupID] = "administrator"
	e.tg.mu.Unlock()

	otherBot := &tgUser{ID: 43, IsBot: true, Username: "k9w_second_bot"}
	otherAlert := plain(message{
		cluster: "prod", displayName: "Production", kind: KindCrashLoop, state: "firing",
		publicURL: "https://k9w-prod.example.com",
		items:     []alertItem{{target: "app/api-1", detail: "restarted 5 times"}},
	}.html())
	otherAnswer := plain(appendTail(Render("Pod `api-1` is OOMKilled.")[0], "\n\n"+formatFooter("k9w AI", "staging", "")))
	otherTestMsg := plain(formatTestMessage("eu-west", "", "https://k9w-eu.example.com"))

	// 1. All question forms naming this bot while replying to another k9w bot's alert redirect without calling AI.
	forms := []struct {
		name        string
		text        string
		replyText   string
		wantCluster string
	}{
		{"/ask@self", "/ask@k9w_test_bot why is it crashing?", otherAlert, "Production (prod)"},
		{"/ask @self", "/ask @k9w_test_bot why is it crashing?", otherAlert, "Production (prod)"},
		{"/ask trailing @self", "/ask why is it crashing? @k9w_test_bot", otherAlert, "Production (prod)"},
		{"/ask@self bare", "/ask@k9w_test_bot", otherAlert, "Production (prod)"},
		{"/new@self with question", "/new@k9w_test_bot why is it crashing?", otherAlert, "Production (prod)"},
		{"/new @self with question", "/new @k9w_test_bot why is it crashing?", otherAlert, "Production (prod)"},
		{"/reset@self with question", "/reset@k9w_test_bot why is it crashing?", otherAlert, "Production (prod)"},
		{"plain @self mention", "@k9w_test_bot why is it crashing?", otherAlert, "Production (prod)"},
		{"plain trailing @self mention", "why is it crashing? @k9w_test_bot", otherAlert, "Production (prod)"},
		{"reply to other k9w AI answer", "/ask@k9w_test_bot tell me more", otherAnswer, "staging"},
		{"reply to other k9w test message", "@k9w_test_bot status?", otherTestMsg, "eu-west"},
		{"reply to other k9w ask prompt without cluster", "/ask@k9w_test_bot why?", plain(askPromptHTML), ""},
	}
	for _, tc := range forms {
		t.Run(tc.name, func(t *testing.T) {
			beforeMsgs := len(e.tg.messages())
			beforeAI := aiQuestions(e.ai)
			u := update(groupID, 7, tc.text)
			u.Message.ReplyTo = &tgMessage{MessageID: 500, From: otherBot, Text: tc.replyText}
			e.deliver(t, u)

			if aiQuestions(e.ai) != beforeAI {
				t.Fatalf("redirect should not call AI; questions grew from %d to %d", beforeAI, aiQuestions(e.ai))
			}
			got := e.tg.messages()[beforeMsgs:]
			if len(got) != 1 {
				t.Fatalf("expected 1 redirect reply, got %d: %+v", len(got), got)
			}
			if got[0].Mode != "HTML" || got[0].ReplyTo != u.Message.MessageID {
				t.Fatalf("unexpected redirect meta: %+v", got[0])
			}
			wantSub := "This message is from @k9w_second_bot."
			if tc.wantCluster != "" {
				wantSub = "This message is from @k9w_second_bot (cluster " + tc.wantCluster + ")."
			}
			wantAsk := "<code>/ask@k9w_second_bot …</code>"
			if !strings.Contains(got[0].Text, wantSub) || !strings.Contains(got[0].Text, wantAsk) {
				t.Fatalf("redirect HTML = %q, want %q and %q", got[0].Text, wantSub, wantAsk)
			}
		})
	}

	// 2. /new@self WITHOUT a question replying to another k9w bot still resets conversation (no redirect).
	t.Run("/new@self without question resets normally", func(t *testing.T) {
		beforeMsgs := len(e.tg.messages())
		u := update(groupID, 7, "/new@k9w_test_bot")
		u.Message.ReplyTo = &tgMessage{MessageID: 501, From: otherBot, Text: otherAlert}
		e.deliver(t, u)
		got := e.tg.messages()[beforeMsgs:]
		if len(got) != 1 || !strings.Contains(got[0].Text, "Started a new conversation") {
			t.Fatalf("expected conversation reset, got %+v", got)
		}
	})

	// 3. Reply to a NON-k9w bot's message naming this bot keeps answering with replied text as context.
	alertmanagerText := "🚨 ALERT NOTIFICATION\nAlert: KubePodCrashLooping\nPod: api-1"
	nonK9wBot := &tgUser{ID: 10, IsBot: true, Username: "alertmanager_bot"}
	for _, cmdText := range []string{"/ask@k9w_test_bot why?", "/ask @k9w_test_bot why?", "@k9w_test_bot why?"} {
		t.Run("non-k9w bot "+cmdText, func(t *testing.T) {
			beforeAI := aiQuestions(e.ai)
			u := update(groupID, 7, cmdText)
			u.Message.ReplyTo = &tgMessage{MessageID: 502, From: nonK9wBot, Text: alertmanagerText}
			e.deliver(t, u)
			if aiQuestions(e.ai) != beforeAI+1 {
				t.Fatalf("expected AI call for non-k9w bot reply, got %d questions", aiQuestions(e.ai)-beforeAI)
			}
			q := e.ai.questions[len(e.ai.questions)-1]
			if q.Text != "why?" || !strings.Contains(q.Data, alertmanagerText) {
				t.Fatalf("unexpected AI question for non-k9w bot reply: %+v", q)
			}
		})
	}

	// 4. Reply to a human message naming this bot keeps answering with replied text as context.
	t.Run("human reply keeps answering", func(t *testing.T) {
		beforeAI := aiQuestions(e.ai)
		u := update(groupID, 7, "@k9w_test_bot explain this")
		u.Message.ReplyTo = &tgMessage{MessageID: 503, From: &tgUser{ID: 8, FirstName: "Bob"}, Text: "api-1 is returning 502"}
		e.deliver(t, u)
		if aiQuestions(e.ai) != beforeAI+1 {
			t.Fatalf("expected AI call for human reply")
		}
		q := e.ai.questions[len(e.ai.questions)-1]
		if q.Text != "explain this" || !strings.Contains(q.Data, "api-1 is returning 502") {
			t.Fatalf("unexpected AI question for human reply: %+v", q)
		}
	})

	// 5. Reply to THIS bot's own k9w message naming this bot still answers normally (no redirect).
	t.Run("own k9w message keeps answering", func(t *testing.T) {
		beforeAI := aiQuestions(e.ai)
		u := update(groupID, 7, "/ask@k9w_test_bot why?")
		u.Message.ReplyTo = &tgMessage{MessageID: 504, From: &tgUser{ID: 42, IsBot: true, Username: "k9w_test_bot"}, Text: otherAlert}
		e.deliver(t, u)
		if aiQuestions(e.ai) != beforeAI+1 {
			t.Fatalf("expected AI call for own k9w message")
		}
	})

	// 6. Unnamed /ask replying to another k9w bot's message stays silent (no redirect, no AI).
	t.Run("unnamed /ask reply to other k9w bot stays silent", func(t *testing.T) {
		beforeMsgs := len(e.tg.messages())
		beforeAI := aiQuestions(e.ai)
		u := update(groupID, 7, "/ask why?")
		u.Message.ReplyTo = &tgMessage{MessageID: 505, From: otherBot, Text: otherAlert}
		e.deliver(t, u)
		if aiQuestions(e.ai) != beforeAI || len(e.tg.messages()) != beforeMsgs {
			t.Fatalf("unnamed /ask to other k9w bot should stay silent: aiDelta=%d msgDelta=%d",
				aiQuestions(e.ai)-beforeAI, len(e.tg.messages())-beforeMsgs)
		}
	})
}

func TestSaferLastAddressedReplyToNonK9wBot(t *testing.T) {
	tg := newFakeTelegram(t)
	clk := &clock{t: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)}
	tg.mu.Lock()
	tg.memberStatus[groupID] = "administrator"
	tg.chatAdmins[groupID] = []tgChatMember{
		{Status: "administrator", User: tgUser{ID: 42, IsBot: true, Username: "k9w_test_bot"}},
		{Status: "administrator", User: tgUser{ID: 43, IsBot: true, Username: "k9w_second_bot"}},
	}
	tg.mu.Unlock()

	botA := newBotInstall(t, tg, clk, store.NewMemoryBackend(), testToken)  // id=42, k9w_test_bot
	botB := newBotInstall(t, tg, clk, store.NewMemoryBackend(), testToken2) // id=43, k9w_second_bot
	botA.linkGroup(t)
	botB.linkGroup(t)

	broadcast := func(u tgUpdate) {
		uA, uB := u, u
		if u.Message != nil {
			mA, mB := *u.Message, *u.Message
			uA.Message, uB.Message = &mA, &mB
		}
		botA.deliver(t, uA)
		botB.deliver(t, uB)
	}

	// Establish botB as the last-addressed k9w bot.
	broadcast(update(groupID, 7, "/ask @k9w_second_bot check pods"))
	if aiQuestions(botA.ai) != 0 || aiQuestions(botB.ai) != 1 {
		t.Fatalf("named botB: A=%d B=%d, want A=0 B=1", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}

	// Human replies to a NON-k9w bot's message with an unnamed /ask ->
	// must NOT make every k9w bot silent; botB (last-addressed) answers using the replied message as context.
	amText := "🚨 ALERT NOTIFICATION\nAlert: HighMemory\nPod: worker-0"
	repNonK9w := update(groupID, 7, "/ask why is memory high?")
	repNonK9w.Message.ReplyTo = &tgMessage{
		MessageID: 700,
		From:      &tgUser{ID: 10, IsBot: true, Username: "alertmanager_bot"},
		Text:      amText,
	}
	broadcast(repNonK9w)
	if aiQuestions(botA.ai) != 0 || aiQuestions(botB.ai) != 2 {
		t.Fatalf("unnamed /ask reply to non-k9w bot: A=%d B=%d, want A=0 B=2", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}
	q := botB.ai.questions[1]
	if q.Text != "why is memory high?" || !strings.Contains(q.Data, amText) {
		t.Fatalf("botB question missing reply context: %+v", q)
	}

	// Next unnamed /ask still routes to botB (the non-k9w bot did not overwrite last-addressed).
	broadcast(update(groupID, 7, "/ask show its logs"))
	if aiQuestions(botA.ai) != 0 || aiQuestions(botB.ai) != 3 {
		t.Fatalf("follow-up unnamed /ask: A=%d B=%d, want A=0 B=3", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}
}

func TestNonK9wLowestAdminBotExcludedAndPersistedWithTTL(t *testing.T) {
	ctx := t.Context()
	tg := newFakeTelegram(t)
	clk := &clock{t: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)}
	// alertmanager_bot (id=10) is a group admin with a LOWER ID than both k9w bots (42, 43).
	tg.mu.Lock()
	tg.memberStatus[groupID] = "administrator"
	tg.chatAdmins[groupID] = []tgChatMember{
		{Status: "administrator", User: tgUser{ID: 10, IsBot: true, Username: "alertmanager_bot"}},
		{Status: "administrator", User: tgUser{ID: 42, IsBot: true, Username: "k9w_test_bot"}},
		{Status: "administrator", User: tgUser{ID: 43, IsBot: true, Username: "k9w_second_bot"}},
	}
	tg.mu.Unlock()

	backendA := store.NewMemoryBackend()
	backendB := store.NewMemoryBackend()
	botA := newBotInstall(t, tg, clk, backendA, testToken)  // id=42
	botB := newBotInstall(t, tg, clk, backendB, testToken2) // id=43
	botA.linkGroup(t)
	botB.linkGroup(t)

	broadcastTo := func(a, b *env, u tgUpdate) {
		uA, uB := u, u
		if u.Message != nil {
			mA, mB := *u.Message, *u.Message
			uA.Message, uB.Message = &mA, &mB
		}
		a.deliver(t, uA)
		b.deliver(t, uB)
	}

	// Warm the getChatAdministrators cache first to prove exclusion applies immediately
	// without waiting for tgAdminCacheTTL to expire.
	broadcastTo(botA, botB, update(groupID, 7, "/ask before seeing alertmanager"))
	if aiQuestions(botA.ai) != 0 || aiQuestions(botB.ai) != 0 {
		t.Fatalf("before learning non-k9w bot, lowest admin id is 10: A=%d B=%d", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}

	// Human replies to alertmanager_bot's non-k9w alert with an unnamed /ask.
	// Both k9w bots record alertmanager_bot (id=10) as non-k9w and exclude it from the fallback,
	// so botA (id=42, lowest remaining admin bot) answers immediately!
	clk.add(time.Minute)
	amAlert := "🚨 ALERT NOTIFICATION\nPod web-0 crash looping"
	repAM := update(groupID, 7, "/ask what happened?")
	repAM.Message.ReplyTo = &tgMessage{
		MessageID: 810,
		From:      &tgUser{ID: 10, IsBot: true, Username: "alertmanager_bot"},
		Text:      amAlert,
	}
	broadcastTo(botA, botB, repAM)
	if aiQuestions(botA.ai) != 1 || aiQuestions(botB.ai) != 0 {
		t.Fatalf("unnamed /ask reply to lowest-id non-k9w admin bot: A=%d B=%d, want A=1 B=0", aiQuestions(botA.ai), aiQuestions(botB.ai))
	}
	if !strings.Contains(botA.ai.questions[0].Data, amAlert) {
		t.Fatalf("botA should receive alertmanager message as context: %+v", botA.ai.questions[0])
	}

	// Store Check must pass with persisted NonK9wBots.
	for name, b := range map[string]store.Backend{"A": backendA, "B": backendB} {
		snap, err := b.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := Check(snap.Data); err != nil {
			t.Fatalf("Check(%s) failed: %v", name, err)
		}
	}

	// Simulate restart with fresh in-memory caches at 23h59m: alertmanager_bot is still excluded.
	clk.add(23*time.Hour + 59*time.Minute)
	botA2 := newBotInstall(t, tg, clk, backendA, testToken)
	botB2 := newBotInstall(t, tg, clk, backendB, testToken2)
	broadcastTo(botA2, botB2, update(groupID, 7, "/ask after restart before 24h"))
	if aiQuestions(botA2.ai) != 1 || aiQuestions(botB2.ai) != 0 {
		t.Fatalf("persisted exclusion before 24h: A=%d B=%d, want A=1 B=0", aiQuestions(botA2.ai), aiQuestions(botB2.ai))
	}

	// Advance past 24h TTL: exclusion expires (and cache is still valid, demonstrating live TTL check).
	clk.add(2 * time.Minute)
	broadcastTo(botA2, botB2, update(groupID, 7, "/ask after 24h expiry"))
	if aiQuestions(botA2.ai) != 1 || aiQuestions(botB2.ai) != 0 {
		t.Fatalf("after 24h TTL expiry, alertmanager_bot (id=10) is no longer excluded: A=%d B=%d, want A=1 B=0",
			aiQuestions(botA2.ai), aiQuestions(botB2.ai))
	}
}

func TestNonK9wExclusionFailsOpenWhenNoCandidateRemains(t *testing.T) {
	tg := newFakeTelegram(t)
	clk := &clock{t: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)}
	// k9w_test_bot has privacy mode OFF (not a group admin); the ONLY bot admin in the group is alertmanager_bot.
	tg.mu.Lock()
	tg.canReadAll[testToken] = true
	tg.memberStatus[groupID] = "member"
	tg.chatAdmins[groupID] = []tgChatMember{
		{Status: "administrator", User: tgUser{ID: 10, IsBot: true, Username: "alertmanager_bot"}},
	}
	tg.mu.Unlock()

	botA := newBotInstall(t, tg, clk, store.NewMemoryBackend(), testToken) // id=42
	botA.linkGroup(t)

	// Reply to alertmanager_bot's non-k9w message with unnamed /ask.
	// alertmanager_bot is recorded as non-k9w and excluded -> 0 candidates remain -> fails open and answers!
	u := update(groupID, 7, "/ask why did this fire?")
	u.Message.ReplyTo = &tgMessage{
		MessageID: 900,
		From:      &tgUser{ID: 10, IsBot: true, Username: "alertmanager_bot"},
		Text:      "🚨 ALERT NOTIFICATION\nDisk full",
	}
	botA.deliver(t, u)
	if aiQuestions(botA.ai) != 1 || botA.ai.questions[0].Text != "why did this fire?" {
		t.Fatalf("expected fail-open answer when all admin bots excluded: %+v", botA.ai.questions)
	}
}
