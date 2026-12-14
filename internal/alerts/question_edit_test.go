package alerts

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func telegramEdit(original tgUpdate, text string) tgUpdate {
	m := *original.Message
	m.Text = text
	return tgUpdate{UpdateID: nextUID(), EditedMessage: &m}
}

func echoQuestion(_ context.Context, q Question) Answer { return Answer{Text: q.Text} }

func TestTelegramReanswersEditedQuestion(t *testing.T) {
	for _, forceReply := range []bool{false, true} {
		name := "ask command"
		if forceReply {
			name = "reply to ask prompt"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, nil)
			e.linkGroup(t)
			e.ai.askFn = echoQuestion
			original := update(groupID, 7, "/ask why is api down?")
			original.Message.Date = e.clock.now().Unix()
			newText := "/ask why is worker down?"
			if forceReply {
				original.Message.Text = "why is api down?"
				original.Message.ReplyTo = &tgMessage{From: &tgUser{ID: 42, IsBot: true}, Text: "💬 Your question?"}
				newText = "why is worker down?"
			}
			e.deliver(t, original)
			oldAnswer := last(t, e)
			e.deliver(t, telegramEdit(original, newText))

			edits := e.tg.editedMessages()
			if len(edits) != 2 || edits[1].MessageID != oldAnswer.ID || !strings.HasPrefix(edits[1].Text, editedAnswerMarker) || aiQuestions(e.ai) != 2 {
				t.Fatalf("expected edited answer in place, got edits %+v and %d questions", edits, aiQuestions(e.ai))
			}
			if e.ai.questions[1].Text != "why is worker down?" || len(e.tg.messages()) != 1 {
				t.Fatalf("expected the edited question and a single reply, got %+v and %+v", e.ai.questions, e.tg.messages())
			}
		})
	}
}

func TestTelegramIgnoresIneligibleQuestionEdits(t *testing.T) {
	for _, tt := range []struct {
		name, original, edited string
		age                    time.Duration
		otherUser              bool
		bot                    bool
	}{
		{name: "command", original: "/help", edited: "/ask edited"},
		{name: "alert reply with a code", original: "123456", edited: "is api down?"},
		{name: "older than 15 minutes", original: "/ask original", edited: "/ask edited", age: 15*time.Minute + time.Second},
		{name: "unchanged text", original: "/ask original", edited: "/ask original"},
		{name: "different user", original: "/ask original", edited: "/ask edited", otherUser: true},
		{name: "another bot", original: "/ask original", edited: "/ask edited", bot: true},
		{name: "command for another bot", original: "/ask original", edited: "/ask@some_other_bot edited"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, nil)
			e.linkGroup(t)
			original := update(groupID, 7, tt.original)
			original.Message.Date = e.clock.now().Unix()
			if tt.name == "alert reply with a code" {
				original.Message.ReplyTo = &tgMessage{From: &tgUser{ID: 42, IsBot: true}, Text: "[default] CrashLoop"}
			}
			e.deliver(t, original)
			asks, edits, sends := aiQuestions(e.ai), len(e.tg.editedMessages()), len(e.tg.messages())
			e.clock.add(tt.age)
			edited := telegramEdit(original, tt.edited)
			from := *edited.EditedMessage.From
			if tt.otherUser {
				from.ID++
			}
			from.IsBot = tt.bot
			edited.EditedMessage.From = &from
			e.deliver(t, edited)
			if aiQuestions(e.ai) != asks || len(e.tg.editedMessages()) != edits || len(e.tg.messages()) != sends {
				t.Fatalf("ineligible edit produced an answer, got %+v", e.tg.messages())
			}
		})
	}
}

func TestTelegramEditedAnswerFallsBackToReply(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	e.ai.askFn = echoQuestion
	original := update(groupID, 7, "/ask original")
	e.deliver(t, original)
	old := last(t, e)
	e.tg.mu.Lock()
	e.tg.onCall = func(method, _, _ string, id int64, _ []button) (bool, int, string, int) {
		return method == "editMessageText" && id == old.ID, http.StatusBadRequest, "Bad Request: message to edit not found", 0
	}
	e.tg.mu.Unlock()
	e.deliver(t, telegramEdit(original, "/ask edited"))
	reply := last(t, e)
	if reply.ID == old.ID || reply.ReplyTo != original.Message.MessageID || !strings.HasPrefix(reply.Text, editedAnswerMarker+"edited") {
		t.Fatalf("expected fallback reply to the question, got %+v", reply)
	}
	e.deliver(t, telegramEdit(original, "/ask edited again"))
	if next := last(t, e); next.ID != reply.ID || !strings.HasPrefix(next.Text, editedAnswerMarker+"edited again") {
		t.Fatalf("expected fallback reply to be reused, got %+v", next)
	}
}

func TestTelegramQuestionEditsIgnoreSendOnlyChannel(t *testing.T) {
	e := sendOnlyEnv(t, nil)
	setReceive := func(receive bool) {
		t.Helper()
		if err := e.s.SetChannels(t.Context(), primaryID, ChannelsInput{Channels: []ChannelInput{
			{ID: "ops", Type: ChannelTelegram, Enabled: true, Token: testToken, Receive: &receive, ChatID: strPtr("-100555")},
		}}, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	setReceive(true)
	c, err := newClient(e.tg.URL, testToken, e.tg.Client())
	if err != nil {
		t.Fatal(err)
	}
	original := update(groupID, 7, "/ask original")
	self := botSelf{id: 42, name: "k9w_test_bot"}
	send := func(u tgUpdate) {
		t.Helper()
		e.tg.queue(u)
		if err := e.s.pollOnce(t.Context(), c, tokenHash(testToken), self, []string{primaryID}); err != nil {
			t.Fatal(err)
		}
		drainAsksInTest(t, e)
	}
	send(original)
	setReceive(false)
	send(telegramEdit(original, "/ask edited"))
	if aiQuestions(e.ai) != 1 || len(e.tg.editedMessages()) != 1 || len(e.tg.messages()) != 1 {
		t.Fatalf("expected only the original answer before the channel became send-only, got %+v", e.tg.messages())
	}
}

func TestTelegramEditedQuestionCancelsRunningAnswer(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	running := make(chan struct{})
	e.ai.askFn = func(ctx context.Context, q Question) Answer {
		if q.Text == "original" {
			close(running)
			<-ctx.Done()
		}
		return echoQuestion(ctx, q)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.s.answer(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	c, err := newClient(e.tg.URL, testToken, e.tg.Client())
	if err != nil {
		t.Fatal(err)
	}
	poll := func(u tgUpdate) {
		t.Helper()
		e.tg.queue(u)
		if err := e.s.pollOnce(ctx, c, tokenHash(testToken), botSelf{id: 42, name: "k9w_test_bot"}, []string{primaryID}); err != nil {
			t.Fatal(err)
		}
	}
	original := update(groupID, 7, "/ask original")
	poll(original)
	select {
	case <-running:
	case <-time.After(3 * time.Second):
		t.Fatal("original answer did not start")
	}
	poll(telegramEdit(original, "/ask edited"))
	waitFor(t, "edited answer", func() bool { return len(e.tg.editedMessages()) > 0 })
	edits := e.tg.editedMessages()
	if len(edits) != 1 || !strings.HasPrefix(edits[0].Text, editedAnswerMarker+"edited") || len(e.tg.messages()) != 1 || aiQuestions(e.ai) != 2 {
		t.Fatalf("expected only the edited answer in the original placeholder, got %+v", edits)
	}
}

func TestTelegramPrivateQuestionEditsUseRateLimitAndPermissions(t *testing.T) {
	e, _ := newBotPrivateEnv(t, func(o *Options) { o.QuestionsPerMinute = 2 })
	e.ai.askFn = echoQuestion
	pairAccount(t, e, "alice", "uid-alice", 501)
	e.deliver(t, privateUpdate(501, "123456"))
	original := privateUpdate(501, "original")
	e.deliver(t, original)
	answer := last(t, e)
	e.deliver(t, telegramEdit(original, "edited"))
	if reply := last(t, e); reply.ID != answer.ID || !strings.HasPrefix(reply.Text, editedAnswerMarker+"edited") {
		t.Fatalf("expected an in-place private answer, got %+v", reply)
	}
	e.deliver(t, telegramEdit(original, "rate limited"))
	if aiQuestions(e.ai) != 2 || !strings.Contains(last(t, e).Text, "Rate limit reached") {
		t.Fatal("the private edit did not use the question rate limit")
	}
	e.clock.add(time.Minute)
	e.deliver(t, privateUpdate(501, "/lock"))
	e.deliver(t, telegramEdit(original, "locked"))
	if aiQuestions(e.ai) != 2 || !strings.Contains(last(t, e).Text, "Private session locked") {
		t.Fatalf("the edit did not check the private session, got %+v", last(t, e))
	}
}

func TestMMPostEditedReanswersInThread(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, nil)
	e.ai.askFn = echoQuestion
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	e.s.Start()
	defer e.s.Close()
	waitFor(t, "Mattermost-compatible WebSocket connected", func() bool {
		v, err := e.s.View(ctx, primaryID)
		return err == nil && v.Mattermost.State == MMStateOK
	})
	post := mmPost{ID: "user-post", ChannelID: testMMChanID, UserID: testMMUserID, RootID: "root-post", Message: "@k9w_mm_bot original", CreateAt: e.clock.now().UnixMilli()}
	fm.pushPostedString("O", "alice_mm", post)
	waitFor(t, "original Mattermost-compatible answer", func() bool { return len(fm.allEdits()) == 1 })
	old := fm.allEdits()[0]

	post.Message = "@k9w_mm_bot edited"
	raw, err := json.Marshal(post)
	if err != nil {
		t.Fatal(err)
	}
	event, err := json.Marshal(map[string]any{
		"event": "post_edited",
		"data":  map[string]any{"post": string(raw)},
	})
	if err != nil {
		t.Fatal(err)
	}
	fm.wsQueue <- event
	waitFor(t, "edited Mattermost-compatible answer", func() bool { return len(fm.allEdits()) >= 2 })
	edited := fm.allEdits()[1]
	posts := fm.allPosts()
	if edited.PostID != old.PostID || !strings.HasPrefix(edited.Message, editedAnswerMarker+"edited") || len(posts) != 1 || posts[0].RootID != post.RootID || aiQuestions(e.ai) != 2 {
		t.Fatalf("expected in-place answer to the post edit, got edits %+v and posts %+v", fm.allEdits(), posts)
	}
}
