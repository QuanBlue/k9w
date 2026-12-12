package alerts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
)

const (
	thinkingHTML            = "⏳ <b>Thinking…</b>"
	defaultProgressInterval = 1500 * time.Millisecond
	maxProgressSteps        = 8
	finalSendTimeout        = 15 * time.Second
	drainTimeout            = 5 * time.Second
	deliveryFailedNote      = "Could not deliver the answer to Telegram. Check k9w logs or try again."
)

func (s *Service) askTimeout() time.Duration {
	if s.o.AskTimeout > 0 {
		return s.o.AskTimeout
	}
	return askTimeout
}

func (s *Service) progressInterval() time.Duration {
	if s.o.ProgressInterval > 0 {
		return s.o.ProgressInterval
	}
	return defaultProgressInterval
}

// formatToolStep renders one ai.ToolEvent using the same verbs and target
// labels as the web assistant (web/src/ai/Conversation.tsx).
func formatToolStep(t ai.ToolEvent) string {
	verb := ""
	if t.Name != ai.ToolAskUser && t.Name != ai.ToolProposeAction {
		switch t.State {
		case "start":
			verb = "reading "
		case "error":
			verb = "could not read "
		default:
			verb = "read "
		}
	}
	target := clipRunes(strings.TrimSpace(t.Target), 80)
	if target == "" {
		target = t.Name
	}
	prefix := "· "
	switch t.State {
	case "ok":
		prefix = "✓ "
	case "error":
		prefix = "✗ "
	}
	line := prefix + verb + escape(target)
	if t.State == "start" {
		line += "…"
	} else if note := clipRunes(strings.TrimSpace(t.Note), 40); note != "" {
		line += " <i>(" + escape(note) + ")</i>"
	}
	return line
}

// formatProgress renders the placeholder message shown while the assistant
// investigates. Earlier steps beyond maxProgressSteps are collapsed so the
// message stays compact and well below Telegram's limit.
func formatProgress(steps []ai.ToolEvent) string {
	if len(steps) == 0 {
		return thinkingHTML
	}
	var b strings.Builder
	b.WriteString(thinkingHTML)
	b.WriteString("\n\n")
	start := 0
	if len(steps) > maxProgressSteps {
		start = len(steps) - maxProgressSteps
		fmt.Fprintf(&b, "<i>… %d earlier steps</i>\n", start)
	}
	for i := start; i < len(steps); i++ {
		if i > start {
			b.WriteByte('\n')
		}
		b.WriteString(formatToolStep(steps[i]))
	}
	return clipUnits(b.String(), maxMessage)
}

// formatAskError builds a short, scannable error message for Telegram. Never
// includes secrets, stack traces, internal hostnames or keys.
func formatAskError(reason, footer string) string {
	msg := "⚠️ <b>Could not answer</b>\n\n" + escape(clipRunes(strings.TrimSpace(reason), 400))
	if footer != "" {
		msg += "\n\n" + footer
	}
	return msg
}

// formatDurationShort renders a timeout duration concisely ("2m", "90s", "50ms").
func formatDurationShort(d time.Duration) string {
	switch {
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d >= time.Second && d%time.Second == 0:
		return fmt.Sprintf("%ds", int(d/time.Second))
	default:
		return d.Round(time.Millisecond).String()
	}
}

// progressTracker edits one placeholder message in place as tool steps arrive,
// throttled to at most one edit per interval (and respecting Telegram 429
// retry_after). stop() waits for any in-flight edit to finish so no progress
// update can overwrite the final answer.
type progressTracker struct {
	ctx      context.Context
	c        *client
	chat     int64
	msgID    int64
	interval time.Duration
	now      func() time.Time
	log      *slog.Logger

	mu           sync.Mutex
	steps        []ai.ToolEvent
	dirty        bool
	stopped      bool
	lastRendered string
	nextAllowed  time.Time

	wake   chan struct{}
	stopCh chan struct{}
	done   chan struct{}
}

func newProgressTracker(ctx context.Context, c *client, chat, msgID int64, interval time.Duration, log *slog.Logger) *progressTracker {
	p := &progressTracker{
		ctx:          ctx,
		c:            c,
		chat:         chat,
		msgID:        msgID,
		interval:     interval,
		now:          time.Now,
		log:          log,
		lastRendered: thinkingHTML,
		wake:         make(chan struct{}, 1),
		stopCh:       make(chan struct{}),
		done:         make(chan struct{}),
	}
	go p.run()
	return p
}

func (p *progressTracker) onTool(ev ai.ToolEvent) {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	updated := false
	if ev.Call != "" {
		for i := range p.steps {
			if p.steps[i].Call == ev.Call {
				p.steps[i] = ev
				updated = true
				break
			}
		}
	}
	if !updated {
		p.steps = append(p.steps, ev)
	}
	p.dirty = true
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *progressTracker) stop() {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		<-p.done
		return
	}
	p.stopped = true
	close(p.stopCh)
	p.mu.Unlock()
	<-p.done
}

func (p *progressTracker) run() {
	defer close(p.done)
	var timer *time.Timer
	var timerC <-chan time.Time
	stopTimer := func() {
		if timer != nil {
			timer.Stop()
			timer = nil
			timerC = nil
		}
	}
	defer stopTimer()

	for {
		select {
		case <-p.stopCh:
			return
		case <-p.ctx.Done():
			return
		case <-p.wake:
		case <-timerC:
			timer = nil
			timerC = nil
		}
		wait, html, ok := p.takeDue()
		if wait > 0 {
			stopTimer()
			timer = time.NewTimer(wait)
			timerC = timer.C
			continue
		}
		if !ok {
			continue
		}
		err := p.c.editRaw(p.ctx, p.chat, p.msgID, html, true)
		now := p.now()
		p.mu.Lock()
		if err == nil {
			p.lastRendered = html
			p.nextAllowed = now.Add(p.interval)
			p.mu.Unlock()
			continue
		}
		var ae *apiError
		if errors.As(err, &ae) && ae.Code == http.StatusTooManyRequests {
			delay := max(ae.RetryAfter, p.interval)
			p.nextAllowed = now.Add(delay)
			p.dirty = true
			p.mu.Unlock()
			stopTimer()
			timer = time.NewTimer(delay)
			timerC = timer.C
			continue
		}
		p.nextAllowed = now.Add(p.interval)
		p.mu.Unlock()
		if p.ctx.Err() == nil {
			p.log.Warn("alerts: cannot update progress message", "err", err)
		}
	}
}

func (p *progressTracker) takeDue() (wait time.Duration, html string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped || !p.dirty {
		return 0, "", false
	}
	now := p.now()
	if now.Before(p.nextAllowed) {
		return p.nextAllowed.Sub(now), "", false
	}
	html = formatProgress(p.steps)
	p.dirty = false
	if html == p.lastRendered {
		return 0, "", false
	}
	return 0, html, true
}
