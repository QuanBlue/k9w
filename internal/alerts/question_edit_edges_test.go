package alerts

import (
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestQueueAskKeepsOneQuestionPerPost(t *testing.T) {
	e := newEnv(t, nil)
	src := func(msg string, edited bool) *questionSource {
		return &questionSource{key: questionKey{message: msg}, author: "u", createdAt: e.clock.now(), edited: edited}
	}
	if !e.s.queueAsk(ask{source: src("1", false)}) || len(e.s.asks) != 1 {
		t.Fatal("first post not queued")
	}
	// The same post replayed after a reconnect.
	if !e.s.queueAsk(ask{source: src("1", false)}) || len(e.s.asks) != 1 {
		t.Fatalf("replay queued: %d", len(e.s.asks))
	}
	// An edit that would move a public question to a private one.
	edit := src("1", true)
	edit.textHash[0] = 1
	if !e.s.queueAsk(ask{source: edit, private: true}) || len(e.s.asks) != 1 {
		t.Fatalf("private edit queued: %d", len(e.s.asks))
	}
	// An edit of a post k9w never saw.
	if !e.s.queueAsk(ask{source: src("2", true)}) || len(e.s.asks) != 1 {
		t.Fatalf("unknown edit queued: %d", len(e.s.asks))
	}
}

func TestRememberedQuestionsAreBounded(t *testing.T) {
	e := newEnv(t, nil)
	now := e.clock.now()
	e.s.questions = map[questionKey]*questionState{}
	for i := range maxRecentQuestions {
		e.s.questions[questionKey{message: strconv.Itoa(i)}] = &questionState{createdAt: now.Add(-time.Minute + time.Duration(i)*time.Millisecond)}
	}
	e.s.queueAsk(ask{source: &questionSource{key: questionKey{message: "new"}, createdAt: now}})
	if len(e.s.questions) != maxRecentQuestions || e.s.questions[questionKey{message: "0"}] != nil || e.s.questions[questionKey{message: "new"}] == nil {
		t.Fatalf("%d remembered", len(e.s.questions))
	}
}

func TestShorterNewAnswerDeletesTheLeftOverPosts(t *testing.T) {
	e := newEnv(t, nil)
	m := e.s.tgMessenger(tgClientFor(t, e, testToken))
	state := &questionState{answers: []string{"1", "2", "3"}}
	q := ask{chat: formatTGID(groupID), source: &questionSource{state: state}}
	q.rememberAnswer(t.Context(), m, []string{"1", "3"})
	e.tg.mu.Lock()
	defer e.tg.mu.Unlock()
	if len(e.tg.deleted) != 1 || e.tg.deleted[0].MessageID != 2 || !slices.Equal(state.answers, []string{"1", "3"}) {
		t.Fatalf("deleted %+v, answers %v", e.tg.deleted, state.answers)
	}
}
