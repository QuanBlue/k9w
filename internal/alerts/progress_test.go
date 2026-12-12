package alerts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestProgressEditsThrottledAndFinalReplace(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.ProgressInterval = 40 * time.Millisecond
	})
	e.linkGroup(t)

	e.ai.askFn = func(_ context.Context, q Question) Answer {
		if q.OnTool == nil {
			t.Error("expected OnTool callback")
			return Answer{Conv: "c1", Text: "ok"}
		}
		// Step 1 starts -> triggers immediate first edit.
		q.OnTool(ai.ToolEvent{Call: "c1", Name: ai.ToolList, Target: "pods in dms4", State: "start"})
		time.Sleep(15 * time.Millisecond)
		// Rapid burst within throttle window -> coalesced instead of editing per event.
		q.OnTool(ai.ToolEvent{Call: "c1", Name: ai.ToolList, Target: "pods in dms4", State: "ok", Note: "12 rows"})
		q.OnTool(ai.ToolEvent{Call: "c2", Name: ai.ToolDescribe, Target: "describe pod dms4/dms-service-1", State: "start"})
		q.OnTool(ai.ToolEvent{Call: "c2", Name: ai.ToolDescribe, Target: "describe pod dms4/dms-service-1", State: "ok"})
		q.OnTool(ai.ToolEvent{Call: "c3", Name: ai.ToolLogs, Target: "logs dms-service-1/app", State: "start"})
		// Wait past throttle window so coalesced progress edit flushes.
		time.Sleep(60 * time.Millisecond)
		q.OnTool(ai.ToolEvent{Call: "c3", Name: ai.ToolLogs, Target: "logs dms-service-1/app", State: "error", Note: "forbidden"})
		q.OnTool(ai.ToolEvent{Call: "", Name: ai.ToolProposeAction, Target: "", State: "ok"})
		time.Sleep(60 * time.Millisecond)
		return Answer{Conv: "conv-prog", Text: "**Root cause found.**\n\n- **Cause:** stale lock", Tools: []string{ai.ToolList, ai.ToolDescribe, ai.ToolLogs}}
	}

	u := update(groupID, 7, "/ask why is dms-service crashing?")
	e.deliver(t, u)

	msgs := e.tg.messages()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message (placeholder replaced in place), got %d: %+v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0].Text, "<b>Root cause found.</b>") || !strings.Contains(msgs[0].Text, "<i>k9w AI · default</i>") {
		t.Fatalf("final replaced text: %q", msgs[0].Text)
	}
	if len(msgs[0].Buttons) != 2 || msgs[0].Buttons[0].Text != "Open in k9w" || msgs[0].Buttons[1].Text != "New chat" {
		t.Fatalf("final buttons: %+v", msgs[0].Buttons)
	}

	edits := e.tg.editedMessages()
	if len(edits) < 2 {
		t.Fatalf("expected progress edit(s) plus final edit, got %d: %+v", len(edits), edits)
	}
	// Progress edits must be fewer than total raw tool events (7 events coalesced).
	if len(edits) >= 7 {
		t.Fatalf("expected throttled edits (<7), got %d", len(edits))
	}
	sawReading := false
	for _, ed := range edits[:len(edits)-1] {
		if strings.Contains(ed.Text, "Investigating…") && strings.Contains(ed.Text, "<code>pods in dms4</code>") {
			sawReading = true
		}
	}
	if !sawReading {
		t.Fatalf("progress edits missing compact step labels: %+v", edits)
	}
	if len(e.tg.deletedMessages()) != 0 {
		t.Fatalf("placeholder should be edited, not deleted, for 1-chunk answer: %+v", e.tg.deletedMessages())
	}
}

func TestProgressFormattingCollapseAnd429RetryAfter(t *testing.T) {
	// Collapse when more than maxProgressSteps distinct rows run (alternating verbs so each is its own row).
	var steps []ai.ToolEvent
	for i := range maxProgressSteps + 3 {
		name, target := ai.ToolList, fmt.Sprintf("pods in ns-%d", i)
		if i%2 == 1 {
			name, target = ai.ToolDescribe, fmt.Sprintf("describe pod ns-%d/api-%d", i, i)
		}
		steps = append(steps, ai.ToolEvent{Call: fmt.Sprintf("c%d", i), Name: name, Target: target, State: "ok"})
	}
	rendered := formatProgress(steps, 41*time.Second)
	if !strings.Contains(rendered, "⏳ <b>Investigating…</b> · 11 steps · 41s") ||
		!strings.Contains(rendered, "<i>… 3 earlier</i>") ||
		!strings.Contains(rendered, "✓ list <code>pods in ns-10</code>") {
		t.Fatalf("collapsed progress: %q", rendered)
	}
	if formatProgress(nil, 5*time.Second) != thinkingHTML {
		t.Fatalf("empty progress: %q", formatProgress(nil, 5*time.Second))
	}

	// Progress tracker handles 429 retry_after, "message is not modified", non-429 edit errors, and stop() idempotency.
	e := newEnv(t, func(o *Options) {
		o.ProgressInterval = 15 * time.Millisecond
	})
	e.linkGroup(t)
	var callN atomic.Int32
	e.tg.mu.Lock()
	e.tg.onCall = func(method, text, _ string, _ int64, _ []button) (bool, int, string, int) {
		if method != "editMessageText" || !strings.Contains(text, "Investigating…") {
			return false, 0, "", 0
		}
		switch callN.Add(1) {
		case 1:
			// 429 with retry_after=0 falls back to ProgressInterval, then retries.
			return true, http.StatusTooManyRequests, "Too Many Requests", 0
		case 2:
			return true, http.StatusBadRequest, "Bad Request: message is not modified", 0
		case 3:
			return true, http.StatusInternalServerError, "Internal Server Error", 0
		default:
			return false, 0, "", 0
		}
	}
	e.tg.mu.Unlock()

	e.ai.askFn = func(_ context.Context, q Question) Answer {
		q.OnTool(ai.ToolEvent{Call: "c1", Name: ai.ToolList, Target: "pods in a", State: "start"})
		time.Sleep(50 * time.Millisecond) // 429 -> retry -> not modified
		q.OnTool(ai.ToolEvent{Call: "c2", Name: ai.ToolList, Target: "pods in b", State: "start"})
		time.Sleep(50 * time.Millisecond) // 500 error logged
		q.OnTool(ai.ToolEvent{Call: "c3", Name: ai.ToolList, Target: "pods in c", State: "start"})
		time.Sleep(50 * time.Millisecond) // succeeds
		return Answer{Conv: "c1", Text: "Done."}
	}
	e.deliver(t, update(groupID, 7, "/ask check"))
	if m := last(t, e); !strings.Contains(m.Text, "Done.") {
		t.Fatalf("final answer after 429/errors: %+v", m)
	}
	if !strings.Contains(e.logs.String(), "cannot update progress message") {
		t.Fatalf("expected warning for non-429 progress edit error: %s", e.logs.String())
	}

	// Direct progressTracker coverage: stop() idempotency, onTool after stop, and duplicate render skipped.
	c, _ := e.s.clientCtx(t.Context(), primaryID)
	pt := newProgressTracker(t.Context(), e.s.tgMessenger(c), formatTGID(groupID), "999", 5*time.Millisecond, e.s.log)
	// Same rendered text as thinkingHTML -> takeDue skips no-op.
	pt.mu.Lock()
	pt.dirty = true
	pt.mu.Unlock()
	if wait, _, ok := pt.takeDue(); wait != 0 || ok {
		t.Fatalf("expected no-op takeDue, got wait=%v ok=%v", wait, ok)
	}
	pt.stop()
	pt.stop() // idempotent
	pt.onTool(ai.ToolEvent{Call: "after", Name: ai.ToolList, Target: "pods", State: "start"})
	if _, _, ok := pt.takeDue(); ok {
		t.Fatal("takeDue after stop should be false")
	}

	// Context cancellation exits progressTracker.run() cleanly.
	pctx, pcancel := context.WithCancel(t.Context())
	pt2 := newProgressTracker(pctx, e.s.tgMessenger(c), formatTGID(groupID), "999", 5*time.Millisecond, e.s.log)
	pcancel()
	<-pt2.done
}

func TestMultiChunkAnswerDeletesPlaceholder(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	longText := strings.Repeat("A very long diagnostic line about pod crash loops and database locks.\n", 120)
	e.ai.answer = Answer{Conv: "conv-long", Text: longText, Tools: []string{ai.ToolLogs}}

	e.deliver(t, update(groupID, 7, "/ask full report"))
	msgs := e.tg.messages()
	// 1 placeholder + >= 2 answer chunks.
	if len(msgs) < 3 {
		t.Fatalf("expected placeholder + >=2 chunks, got %d", len(msgs))
	}
	if msgs[0].Text != thinkingHTML {
		t.Fatalf("first message should be placeholder, got %q", msgs[0].Text)
	}
	del := e.tg.deletedMessages()
	if len(del) != 1 || del[0].MessageID != msgs[0].ID {
		t.Fatalf("expected placeholder %d deleted, got %+v", msgs[0].ID, del)
	}
	if len(msgs[len(msgs)-1].Buttons) == 0 {
		t.Fatalf("last chunk missing buttons: %+v", msgs[len(msgs)-1])
	}
}

func TestOverallQuestionTimeoutReportsError(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.AskTimeout = 60 * time.Millisecond
		o.ProgressInterval = 10 * time.Millisecond
	})
	e.linkGroup(t)
	e.ai.askFn = func(ctx context.Context, _ Question) Answer {
		<-ctx.Done()
		return Answer{End: ai.EndError, Code: "timeout", Tools: []string{ai.ToolLogs}}
	}

	e.deliver(t, update(groupID, 7, "/ask slow query"))
	m := last(t, e)
	if !strings.Contains(m.Text, "Could not answer") || !strings.Contains(m.Text, "timed out after 60ms") {
		t.Fatalf("expected timeout error message, got: %q", m.Text)
	}
	ev := e.audit.events[len(e.audit.events)-1]
	if ev.Action != audit.TelegramQuestion || ev.Outcome != audit.Failure || !strings.Contains(ev.Detail, "reason=timeout") {
		t.Fatalf("timeout audit: %+v", ev)
	}
	if formatDurationShort(2*time.Minute) != "2m" || formatDurationShort(90*time.Second) != "90s" || formatDurationShort(50*time.Millisecond) != "50ms" {
		t.Fatalf("formatDurationShort unexpected results")
	}
}

func TestNeverSilentOnErrorsPanicsHandoffAndDrain(t *testing.T) {
	ctx := t.Context()

	// 1. Panic inside AI.Ask is recovered, logged, audited, and reported in chat.
	t.Run("panic recovered", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		e.ai.askFn = func(context.Context, Question) Answer {
			panic("boom secret-internal-detail")
		}
		e.deliver(t, update(groupID, 7, "/ask trigger panic"))
		m := last(t, e)
		if !strings.Contains(m.Text, "Could not answer") || !strings.Contains(m.Text, "Something went wrong") {
			t.Fatalf("panic reply: %q", m.Text)
		}
		if strings.Contains(m.Text, "secret-internal-detail") {
			t.Fatalf("panic leaked internal text: %q", m.Text)
		}
		ev := e.audit.events[len(e.audit.events)-1]
		if ev.Outcome != audit.Failure || !strings.Contains(ev.Detail, "reason=panic") {
			t.Fatalf("panic audit: %+v", ev)
		}
		if !strings.Contains(e.logs.String(), "panic while answering question") {
			t.Fatalf("panic not logged: %s", e.logs.String())
		}
	})

	// 2. Provider error, rate limit, refusal, empty error note.
	t.Run("assistant errors and refusal", func(t *testing.T) {
		cases := []struct {
			name        string
			ans         Answer
			wantText    string
			wantOutcome audit.Outcome
			wantReason  string
		}{
			{"provider", Answer{End: ai.EndError, Code: "provider", Note: "The model provider reported a problem. auth (HTTP 401): refused key"}, "auth (HTTP 401)", audit.Failure, "reason=provider"},
			{"rate_limited", Answer{End: ai.EndError, Code: "rate_limited", Note: "The daily limit is used up."}, "daily limit", audit.Denied, "reason=rate_limited"},
			{"refusal", Answer{End: ai.EndRefusal, Text: "The model declined to answer this request."}, "declined", audit.Failure, "reason=refusal"},
			{"empty error", Answer{End: ai.EndError}, "could not complete", audit.Failure, "reason=error"},
		}
		for _, tc := range cases {
			e := newEnv(t, nil)
			e.linkGroup(t)
			e.ai.answer = tc.ans
			e.deliver(t, update(groupID, 7, "/ask "+tc.name))
			m := last(t, e)
			if !strings.Contains(m.Text, "Could not answer") || !strings.Contains(m.Text, tc.wantText) {
				t.Errorf("%s reply: %q", tc.name, m.Text)
			}
			ev := e.audit.events[len(e.audit.events)-1]
			if ev.Outcome != tc.wantOutcome || !strings.Contains(ev.Detail, tc.wantReason) {
				t.Errorf("%s audit: %+v", tc.name, ev)
			}
		}
	})

	// 3. Leader handoff / shutdown while Ask is running still delivers error via detached context.
	t.Run("leader handoff during ask", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		lctx, lcancel := context.WithCancel(ctx)
		e.ai.askFn = func(actx context.Context, _ Question) Answer {
			lcancel()
			<-actx.Done()
			return Answer{End: ai.EndStopped, Code: "cancelled"}
		}
		e.s.answerOne(lctx, ask{cluster: primaryID, chat: formatTGID(groupID), replyTo: "10", text: "hi", user: tgUser{ID: 7}})
		m := last(t, e)
		if !strings.Contains(m.Text, "Could not answer") || !strings.Contains(m.Text, "restarted or handed over") {
			t.Fatalf("handoff reply: %q", m.Text)
		}
		ev := e.audit.events[len(e.audit.events)-1]
		if ev.Outcome != audit.Failure || !strings.Contains(ev.Detail, "reason=interrupted") {
			t.Fatalf("handoff audit: %+v", ev)
		}
	})

	// 4. Queued questions in s.asks are drained with error notes when leader context cancels.
	t.Run("drain queued asks on shutdown", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		c, _ := e.s.clientCtx(ctx, primaryID)
		e.s.asks <- ask{cluster: primaryID, chat: formatTGID(groupID), replyTo: "21", text: "queued 1", user: tgUser{ID: 7}, msg: e.s.tgMessenger(c)}
		e.s.asks <- ask{cluster: primaryID, chat: formatTGID(groupID), replyTo: "22", text: "queued 2", user: tgUser{ID: 8}}
		lctx, lcancel := context.WithCancel(ctx)
		lcancel()
		e.s.answer(lctx)
		if len(e.tg.messages()) != 2 {
			t.Fatalf("expected 2 drained error notices, got %d", len(e.tg.messages()))
		}
		for _, m := range e.tg.messages() {
			if !strings.Contains(m.Text, "restarted or handed over") {
				t.Fatalf("unexpected drain msg: %q", m.Text)
			}
		}
	})

	// 5. Early error paths in enqueue, onCallback, and answerOne all reply & audit.
	t.Run("early error paths reply instead of silence", func(t *testing.T) {
		// enqueue Settings error
		ss := &scriptedStore{loadErr: errors.New("store down")}
		e1 := newEnv(t, func(o *Options) { o.Backend = ss })
		c1, _ := e1.s.clientCtx(ctx, primaryID)
		e1.s.enqueue(ctx, e1.s.tgMessenger(c1), ask{cluster: primaryID, chat: formatTGID(groupID), replyTo: "5", text: "hi", user: tgUser{ID: 7}})
		if !strings.Contains(last(t, e1).Text, "Could not read settings") {
			t.Fatalf("enqueue settings err reply: %q", last(t, e1).Text)
		}
		// onCallback store error answers temporary error toast
		e1.s.onCallback(ctx, c1, tokenHash(testToken), botSelf{id: 42, name: "b"}, &tgCallback{ID: "cb1", Message: &tgMessage{Chat: tgChat{ID: groupID}}}, []string{primaryID})
		e1.tg.mu.Lock()
		cbText := e1.tg.callbacks[len(e1.tg.callbacks)-1]
		e1.tg.mu.Unlock()
		if !strings.Contains(cbText, "Temporary error") {
			t.Fatalf("callback store err: %q", cbText)
		}

		// answerOne: Settings error with q.msg fallback
		e1.s.answerOne(ctx, ask{cluster: primaryID, chat: formatTGID(groupID), text: "hi", user: tgUser{ID: 7}, msg: e1.s.tgMessenger(c1)})
		if !strings.Contains(last(t, e1).Text, "Could not read settings") {
			t.Fatalf("answerOne settings err: %q", last(t, e1).Text)
		}

		// answerOne: read[Link] error (load #1 = Settings ok, load #2 = Link fails)
		fl := &nthLoadFailBackend{inner: store.NewMemoryBackend()}
		eLinkErr := newEnv(t, func(o *Options) { o.Backend = fl })
		cLink, _ := eLinkErr.s.clientCtx(ctx, primaryID)
		fl.failOn(2)
		eLinkErr.s.answerOne(ctx, ask{cluster: primaryID, chat: formatTGID(groupID), text: "hi", user: tgUser{ID: 7}, msg: eLinkErr.s.tgMessenger(cLink)})
		if !strings.Contains(last(t, eLinkErr).Text, "Could not read cluster link state") {
			t.Fatalf("answerOne link read err: %q", last(t, eLinkErr).Text)
		}

		// answerOne: clientCtx fails (token removed), but q.msg fallback delivers error
		eNoTok := newEnv(t, func(o *Options) { o.TokenFile = "" })
		eNoTok.linkGroup(t)
		eNoTok.s.answerOne(ctx, ask{cluster: primaryID, chat: formatTGID(groupID), text: "hi", user: tgUser{ID: 7}, msg: eLinkErr.s.tgMessenger(cLink)})
		if !strings.Contains(last(t, eLinkErr).Text, "bot token") {
			t.Fatalf("answerOne missing token with fallback client: %q", last(t, eLinkErr).Text)
		}

		// answerOne: private chat turned off while queued
		eOff := newEnv(t, nil)
		stOff := DefaultSettings()
		stOff.Chat = false
		_, _ = eOff.s.PutSettings(ctx, primaryID, stOff)
		eOff.s.answerOne(ctx, ask{cluster: primaryID, chat: "700", text: "hi", user: tgUser{ID: 700}, private: true, username: "alice"})
		if last(t, eOff).Text != privateChatOffHTML {
			t.Fatalf("private chat off reply: %q", last(t, eOff).Text)
		}

		// answerOne: private checkPairedAccount returns error, and windowValid returns error
		flPriv := &nthLoadFailBackend{inner: store.NewMemoryBackend()}
		ePriv, _ := newBotPrivateEnv(t, func(o *Options) { o.Backend = flPriv })
		pairAccount(t, ePriv, "alice", "uid-alice", 700)
		// checkPairedAccount load error (clientCtx->token=1? no, TokenFile doesn't load store; Settings=1, PairingByTG=2)
		flPriv.failOn(2)
		ePriv.s.answerOne(ctx, ask{cluster: primaryID, chat: "700", user: tgUser{ID: 700}, botHash: tokenHash(testToken), private: true, username: "alice", text: "q"})
		if last(t, ePriv).Text != privateUnavailableHTML {
			t.Fatalf("private pair err reply: %q", last(t, ePriv).Text)
		}
		// windowValid load error (Settings=1, PairingByTG=2, GetAuthWindow=3)
		flPriv.failOn(3)
		ePriv.s.answerOne(ctx, ask{cluster: primaryID, chat: "700", user: tgUser{ID: 700}, botHash: tokenHash(testToken), private: true, username: "alice", text: "q"})
		if last(t, ePriv).Text != privateUnavailableHTML {
			t.Fatalf("private window err reply: %q", last(t, ePriv).Text)
		}
	})
}

func TestPlainTextAndErrorNoteFallbacks(t *testing.T) {
	ctx := t.Context()

	// 1. editMessageText parse error -> falls back to plain text on edit.
	t.Run("edit parse fallback", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		e.tg.fail["editMessageText"] = "parse"
		e.ai.answer = Answer{Conv: "c1", Text: "**Bold** answer"}
		e.deliver(t, update(groupID, 7, "/ask test"))
		m := last(t, e)
		if m.Mode != "" || !strings.Contains(m.Text, "Bold answer") {
			t.Fatalf("expected plain edit fallback, got %+v", m)
		}
	})

	// 2. editMessageText too long & URL button error -> retries with plain/non-URL buttons.
	t.Run("edit too long and url button fallback", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		var n atomic.Int32
		e.tg.mu.Lock()
		e.tg.onCall = func(method, _ string, mode string, _ int64, buttons []button) (bool, int, string, int) {
			if method != "editMessageText" {
				return false, 0, "", 0
			}
			switch n.Add(1) {
			case 1:
				return true, http.StatusBadRequest, "Bad Request: BUTTON_URL_INVALID", 0
			case 2:
				return true, http.StatusBadRequest, "Bad Request: message is too long", 0
			case 3:
				return true, http.StatusTooManyRequests, "Too Many Requests", 0
			default:
				if mode != "" || len(buttons) != 1 || buttons[0].URL != "" {
					t.Errorf("expected plain mode and URL button stripped, mode=%q btns=%+v", mode, buttons)
				}
				return false, 0, "", 0
			}
		}
		e.tg.mu.Unlock()
		e.deliver(t, update(groupID, 7, "/ask test"))
		if !strings.Contains(last(t, e).Text, "All pods are fine.") {
			t.Fatalf("unexpected final text: %+v", last(t, e))
		}
	})

	// 3. editMessageText fails permanently -> falls back to sendMessage + deletes placeholder.
	t.Run("edit fails permanently falls back to send", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		e.tg.fail["editMessageText"] = "Bad Request: message to edit not found"
		e.deliver(t, update(groupID, 7, "/ask test"))
		msgs := e.tg.messages()
		if len(msgs) != 2 || !strings.Contains(msgs[1].Text, "All pods are fine.") {
			t.Fatalf("expected new message sent after edit failure: %+v", msgs)
		}
		if len(e.tg.deletedMessages()) != 1 {
			t.Fatalf("expected placeholder deleted: %+v", e.tg.deletedMessages())
		}
	})

	// 4. Formatted sendMessage fails with unknown 400 -> plain-text fallback succeeds.
	t.Run("formatted send fails plain text succeeds", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		e.tg.mu.Lock()
		e.tg.onCall = func(method, text, mode string, _ int64, _ []button) (bool, int, string, int) {
			if method == "editMessageText" {
				return true, http.StatusBadRequest, "Bad Request: message to edit not found", 0
			}
			if method == "sendMessage" && text != thinkingHTML && mode == "HTML" {
				return true, http.StatusBadRequest, "Bad Request: some unexpected HTML rejection", 0
			}
			return false, 0, "", 0
		}
		e.tg.mu.Unlock()
		e.deliver(t, update(groupID, 7, "/ask test"))
		m := last(t, e)
		if m.Mode != "" || !strings.Contains(m.Text, "All pods are fine.") {
			t.Fatalf("expected plain-text send fallback, got %+v", m)
		}
	})

	// 5. Both formatted and plain sendMessage fail -> minimal error note delivered and audited as Failure.
	t.Run("all answer sends fail delivers error note", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		e.tg.mu.Lock()
		e.tg.onCall = func(method, text, _ string, _ int64, _ []button) (bool, int, string, int) {
			if text == deliveryFailedNote {
				return false, 0, "", 0
			}
			if method == "sendMessage" && text == thinkingHTML {
				return false, 0, "", 0
			}
			if method == "editMessageText" || method == "sendMessage" {
				return true, http.StatusBadRequest, "Bad Request: rejected", 0
			}
			return false, 0, "", 0
		}
		e.tg.mu.Unlock()
		e.deliver(t, update(groupID, 7, "/ask test"))
		if last(t, e).Text != deliveryFailedNote {
			t.Fatalf("expected minimal error note, got %+v", last(t, e))
		}
		ev := e.audit.events[len(e.audit.events)-1]
		if ev.Outcome != audit.Failure || !strings.Contains(ev.Detail, "reason=send_failed") {
			t.Fatalf("expected send_failed audit, got %+v", ev)
		}
	})

	// 6. Multi-chunk: all sends fail -> edits placeholder to deliveryFailedNote, or falls back to sendPlain.
	t.Run("multi chunk send fails falls back to error note", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		e.ai.answer = Answer{Conv: "c", Text: strings.Repeat("line of diagnostic text for chunking\n", 200)}
		e.tg.mu.Lock()
		e.tg.onCall = func(method, text, _ string, _ int64, _ []button) (bool, int, string, int) {
			if text == thinkingHTML || text == deliveryFailedNote {
				return false, 0, "", 0
			}
			if method == "sendMessage" {
				return true, http.StatusBadRequest, "Bad Request: rejected", 0
			}
			return false, 0, "", 0
		}
		e.tg.mu.Unlock()
		e.deliver(t, update(groupID, 7, "/ask long"))
		if last(t, e).Text != deliveryFailedNote {
			t.Fatalf("expected error note on placeholder, got %+v", last(t, e))
		}
	})

	// 7. sendMessage handles too-long and reply-not-found, and deliverError plain-edit & sendPlain fallbacks.
	t.Run("send too long, reply error, and deliverError fallbacks", func(t *testing.T) {
		e := newEnv(t, nil)
		c, _ := e.s.clientCtx(ctx, primaryID)
		var step atomic.Int32
		e.tg.mu.Lock()
		e.tg.onCall = func(method, _ string, _ string, _ int64, _ []button) (bool, int, string, int) {
			if method != "sendMessage" {
				return false, 0, "", 0
			}
			switch step.Add(1) {
			case 1:
				return true, http.StatusBadRequest, "Bad Request: message to be replied not found", 0
			case 2:
				return true, http.StatusBadRequest, "Bad Request: message is too long", 0
			case 3:
				return true, http.StatusBadRequest, "Bad Request: message is too long", 0
			default:
				return false, 0, "", 0
			}
		}
		e.tg.mu.Unlock()
		if _, err := c.send(ctx, groupID, "<b>hello</b>", 123, nil); err != nil {
			t.Fatalf("send fallback failed: %v", err)
		}

		// deliverError: HTML edit fails, plain editRaw succeeds.
		e.tg.mu.Lock()
		e.tg.onCall = func(method, _, mode string, _ int64, _ []button) (bool, int, string, int) {
			if method == "editMessageText" && mode == "HTML" {
				return true, http.StatusBadRequest, "Bad Request: rejected html", 0
			}
			return false, 0, "", 0
		}
		e.tg.mu.Unlock()
		if !e.s.deliverError(ctx, e.s.tgMessenger(c), ask{cluster: primaryID, chat: formatTGID(groupID)}, "1001", "<b>err</b>") {
			t.Fatal("deliverError plain edit fallback should succeed")
		}

		// deliverError: all edits fail, formatted+plain fail, deliveryFailedNote succeeds.
		e.tg.mu.Lock()
		e.tg.onCall = func(method, text, _ string, _ int64, _ []button) (bool, int, string, int) {
			if text == deliveryFailedNote {
				return false, 0, "", 0
			}
			if method == "editMessageText" || method == "sendMessage" {
				return true, http.StatusBadRequest, "Bad Request: rejected", 0
			}
			return false, 0, "", 0
		}
		e.tg.mu.Unlock()
		if !e.s.deliverError(ctx, e.s.tgMessenger(c), ask{cluster: primaryID, chat: formatTGID(groupID)}, "1001", "<b>err</b>") {
			t.Fatal("deliverError minimal note fallback should succeed")
		}

		// deliverError: everything fails -> returns false and logs warning.
		e.tg.mu.Lock()
		e.tg.onCall = func(method, _, _ string, _ int64, _ []button) (bool, int, string, int) {
			if method == "editMessageText" || method == "sendMessage" {
				return true, http.StatusBadRequest, "Bad Request: rejected", 0
			}
			return false, 0, "", 0
		}
		e.tg.mu.Unlock()
		if e.s.deliverError(ctx, e.s.tgMessenger(c), ask{cluster: primaryID, chat: formatTGID(groupID)}, "", "<b>err</b>") {
			t.Fatal("deliverError should return false when Telegram refuses all sends")
		}

		// Context cancel during 429 retry in edit().
		e.tg.mu.Lock()
		e.tg.onCall = func(method, _, _ string, _ int64, _ []button) (bool, int, string, int) {
			if method == "editMessageText" {
				return true, http.StatusTooManyRequests, "Too Many Requests", 5
			}
			return false, 0, "", 0
		}
		e.tg.mu.Unlock()
		cctx, ccancel := context.WithTimeout(ctx, 30*time.Millisecond)
		defer ccancel()
		if err := c.edit(cctx, groupID, 1001, "hi", nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline exceeded on edit 429 wait, got %v", err)
		}

		// edit() treats "message is not modified" as success.
		e.tg.mu.Lock()
		e.tg.onCall = func(method, _, _ string, _ int64, _ []button) (bool, int, string, int) {
			if method == "editMessageText" {
				return true, http.StatusBadRequest, "Bad Request: message is not modified", 0
			}
			return false, 0, "", 0
		}
		e.tg.mu.Unlock()
		if err := c.edit(ctx, groupID, 1001, "hi", nil); err != nil {
			t.Fatalf("edit not modified should return nil, got %v", err)
		}

		// Private proposal send failure logs a warning without losing the answer.
		eProp, _ := newBotPrivateEnv(t, nil)
		pairAccount(t, eProp, "alice", "uid-alice", 700)
		eProp.deliver(t, privateUpdate(700, "123456"))
		eProp.ai.answer = Answer{Conv: "c-prop", Text: "Ready.", Proposal: &ai.Card{Kind: ai.ActionRestart, GVR: "apps/v1/deployments", Namespace: "web", Name: "api"}}
		eProp.tg.mu.Lock()
		eProp.tg.onCall = func(method, text, _ string, _ int64, _ []button) (bool, int, string, int) {
			if method == "sendMessage" && strings.Contains(text, "Proposed change") {
				return true, http.StatusBadRequest, "Bad Request: proposal rejected", 0
			}
			return false, 0, "", 0
		}
		eProp.tg.mu.Unlock()
		eProp.deliver(t, privateUpdate(700, "restart web/api"))
		if !strings.Contains(eProp.logs.String(), "cannot send a proposal") {
			t.Fatalf("expected proposal failure warning: %s", eProp.logs.String())
		}

		// 1-chunk placeholder edit fails AND send fails AND editRaw fails -> sends deliveryFailedNote via sendPlain.
		e.tg.mu.Lock()
		e.tg.onCall = func(method, text, _ string, _ int64, _ []button) (bool, int, string, int) {
			if method == "sendMessage" && text == deliveryFailedNote {
				return false, 0, "", 0
			}
			if method == "editMessageText" || method == "sendMessage" {
				return true, http.StatusBadRequest, "Bad Request: rejected", 0
			}
			return false, 0, "", 0
		}
		e.tg.mu.Unlock()
		if _, ok := e.s.deliverChunks(ctx, e.s.tgMessenger(c), ask{cluster: primaryID, chat: formatTGID(groupID)}, "1001", []string{"<b>x</b>"}, nil); ok {
			t.Fatal("expected delivered=false when only error note succeeds")
		}
	})

	// Ensure concurrent OnTool calls are race-free under -race.
	t.Run("concurrent tool callbacks race-free", func(t *testing.T) {
		e := newEnv(t, func(o *Options) { o.ProgressInterval = 5 * time.Millisecond })
		e.linkGroup(t)
		e.ai.askFn = func(_ context.Context, q Question) Answer {
			var wg sync.WaitGroup
			for i := range 6 {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					q.OnTool(ai.ToolEvent{Call: fmt.Sprintf("c%d", i), Name: ai.ToolList, Target: fmt.Sprintf("pods in ns%d", i), State: "start"})
					q.OnTool(ai.ToolEvent{Call: fmt.Sprintf("c%d", i), Name: ai.ToolList, Target: fmt.Sprintf("pods in ns%d", i), State: "ok"})
				}(i)
			}
			wg.Wait()
			return Answer{Conv: "c-conc", Text: "ok"}
		}
		e.deliver(t, update(groupID, 7, "/ask concurrent"))
		if !strings.Contains(last(t, e).Text, "ok") {
			t.Fatalf("concurrent reply: %+v", last(t, e))
		}
	})
}

func TestProgressFormattingCompactGroupingAndShortening(t *testing.T) {
	// Single running step with <1s elapsed omits elapsed and uses singular "1 step".
	one := formatProgress([]ai.ToolEvent{
		{Call: "c1", Name: ai.ToolLogs, Target: "logs integration-service-55bbdcf854-l68gh/integration-backend", State: "start"},
	}, 200*time.Millisecond)
	wantOne := "⏳ <b>Investigating…</b> · 1 step\n\n▸ <b>logs</b> <code>integration-service/integration-ba…</code>…"
	if one != wantOne {
		t.Fatalf("single running step:\ngot:  %q\nwant: %q", one, wantOne)
	}

	// Grouping consecutive completed steps of the same kind + summing notes + distinct running/error rows + elapsed minutes.
	steps := []ai.ToolEvent{
		{Call: "1", Name: ai.ToolLogs, Target: "logs integration-service-55bbdcf854-l68gh/app", State: "ok", Note: "25 lines"},
		{Call: "2", Name: ai.ToolLogs, Target: "logs integration-service-55bbdcf854-k9m2p/app", State: "ok", Note: "30 lines"},
		{Call: "3", Name: ai.ToolLogs, Target: "logs api-service-7dfdd54b98-m8vhf/web", State: "ok", Note: "10 lines"},
		{Call: "4", Name: ai.ToolGetYAML, Target: "yaml configmap dms4/dms-configmap", State: "ok", Note: "60 lines"},
		{Call: "5", Name: ai.ToolList, Target: "services in dms4", State: "ok", Note: "22 rows"},
		{Call: "6", Name: ai.ToolDescribe, Target: "describe pod dms4/dms-service-7dfdd54b98-m8vhf", State: "ok"},
		{Call: "7", Name: ai.ToolLogs, Target: "logs worker-6a8f9b1c2d-x9y2z/main", State: "error", Note: "forbidden"},
		{Call: "8", Name: ai.ToolEvents, Target: "events in dms4 for dms-service-7dfdd54b98-m8vhf", State: "start"},
	}
	got := formatProgress(steps, 72*time.Second)
	want := strings.Join([]string{
		"⏳ <b>Investigating…</b> · 8 steps · 1m 12s",
		"",
		"✓ logs ×3 <code>integration-service/app, api-servi…</code> <i>(65 lines)</i>",
		"✓ yaml <code>dms4/dms-configmap</code> <i>(60 lines)</i>",
		"✓ list <code>services in dms4</code> <i>(22 rows)</i>",
		"✓ describe <code>dms4/dms-service</code>",
		"✗ logs <code>worker/main</code> <i>(forbidden)</i>",
		"▸ <b>events</b> <code>dms4/dms-service</code>…",
	}, "\n")
	if got != want {
		t.Fatalf("compact progress mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}

	// Exact minutes format and all remaining tool kinds + edge cases.
	if el := formatElapsed(2 * time.Minute); el != "2m" {
		t.Fatalf("formatElapsed(2m) = %q", el)
	}
	if el := formatElapsed(0); el != "" {
		t.Fatalf("formatElapsed(0) = %q", el)
	}
	// Normal hyphenated name without digits in the middle segment is NOT stripped.
	if s := stripPodHash("my-service-longmiddle-alpha"); s != "my-service-longmiddle-alpha" {
		t.Fatalf("stripPodHash wrongly stripped non-hash: %q", s)
	}
	if shortenObject("") != "" {
		t.Fatalf("shortenObject empty should be empty")
	}

	// Cover every tool verb/target parser branch.
	toolCases := []struct {
		ev       ai.ToolEvent
		wantVerb string
		wantObj  string
	}{
		{ai.ToolEvent{Name: ai.ToolListKinds, Target: "resource kinds"}, "list", "resource kinds"},
		{ai.ToolEvent{Name: ai.ToolList, Target: "pods in all namespaces"}, "list", "pods (all ns)"},
		{ai.ToolEvent{Name: ai.ToolList, Target: "nodes in cluster"}, "list", "nodes"},
		{ai.ToolEvent{Name: ai.ToolEvents, Target: "events in all namespaces"}, "events", "all ns"},
		{ai.ToolEvent{Name: ai.ToolEvents, Target: "events in all namespaces for api-55bbdcf854-l68gh"}, "events", "api"},
		{ai.ToolEvent{Name: ai.ToolEvents, Target: "events in prod"}, "events", "prod"},
		{ai.ToolEvent{Name: ai.ToolUsage, Target: "node usage"}, "usage", "nodes"},
		{ai.ToolEvent{Name: ai.ToolUsage, Target: "pod usage in all namespaces"}, "usage", "pods (all ns)"},
		{ai.ToolEvent{Name: ai.ToolUsage, Target: "pod usage in prod"}, "usage", "prod"},
		{ai.ToolEvent{Name: ai.ToolHelmList, Target: "helm releases in prod"}, "helm", "releases in prod"},
		{ai.ToolEvent{Name: ai.ToolHelmValues, Target: "helm values prod/app"}, "helm values", "prod/app"},
		{ai.ToolEvent{Name: ai.ToolHelmHistory, Target: "helm history"}, "helm", "history"},
		{ai.ToolEvent{Name: ai.ToolQueryMetrics, Target: "node CPU/mem"}, "metrics", "node CPU/mem"},
		{ai.ToolEvent{Name: ai.ToolRightSizing, Target: "right-sizing prod/web"}, "sizing", "prod/web"},
		{ai.ToolEvent{Name: ai.ToolAskUser, Target: "which namespace?"}, "ask", "which namespace?"},
		{ai.ToolEvent{Name: ai.ToolProposeAction, Target: "scale deployments prod/web"}, "propose", "scale deployments prod/web"},
		{ai.ToolEvent{Name: "custom", Target: "a/b"}, "custom", "a/b"},
		{ai.ToolEvent{Name: "", Target: "a/b"}, "read", "a/b"},
	}
	for _, tc := range toolCases {
		v, o := parseToolStep(tc.ev)
		if v != tc.wantVerb || o != tc.wantObj {
			t.Errorf("parseToolStep(%+v) = (%q, %q), want (%q, %q)", tc.ev, v, o, tc.wantVerb, tc.wantObj)
		}
	}

	// Note summarization edge cases: singular total, non-numeric, mismatched units, empty unit.
	if s := summarizeNotes([]string{"1 row", "0 rows"}, 2); s != "1 row" {
		t.Fatalf("summarizeNotes singular = %q", s)
	}
	for _, notes := range [][]string{
		{"bad", "10 rows"},
		{"x rows", "10 rows"},
		{"10 ", "5 "},
		{"10 rows", "5 lines"},
	} {
		if s := summarizeNotes(notes, len(notes)); s != "" {
			t.Errorf("summarizeNotes(%v) = %q, want empty", notes, s)
		}
	}
}
