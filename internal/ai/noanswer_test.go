package ai

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

// A turn closed after waiting with nothing from the model is not audited as a
// success (state-14).
func TestStoppedWithoutAnAnswerIsAFailure(t *testing.T) {
	old := noAnswerAfter
	noAnswerAfter = 0
	defer func() { noAnswerAfter = old }()
	for _, spoke := range []bool{false, true} {
		e := newEnv(t)
		ctx, cancel := context.WithCancel(context.Background())
		e.script(func(c context.Context, _ Request, on func(string)) (*Response, error) {
			if spoke {
				on("a")
			}
			cancel()
			<-c.Done()
			return nil, c.Err()
		})
		e.rawCtx(ctx, idAlice, []byte(`{"model":"fake/m1","kind":"ask","text":"q"}`))
		var got *audit.Event
		deadline := time.Now().Add(time.Second)
		for got == nil && time.Now().Before(deadline) {
			for _, ev := range e.aud.Events() {
				if ev.Action == audit.AITurn {
					got = &ev
				}
			}
		}
		want, reason := audit.Failure, true
		if spoke {
			want, reason = audit.Success, false
		}
		if got == nil || got.Outcome != want || strings.Contains(got.Detail, "reason=no_answer") != reason {
			t.Fatalf("spoke=%v: %+v", spoke, got)
		}
	}
}
