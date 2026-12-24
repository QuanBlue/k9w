package app

import (
	"testing"

	"github.com/QuanBlue/k9w/internal/events"
)

func TestQuestionLogLevelFollowsTheAssistant(t *testing.T) {
	if got := (&App{}).questionLevel(); got != events.LevelRefused {
		t.Fatalf("without an assistant: %q", got)
	}
	e := newAIApp(t)
	if got := e.app.questionLevel(); e.app.ai == nil || got != e.app.ai.QuestionLogLevel() {
		t.Fatalf("with an assistant: %q", got)
	}
}
