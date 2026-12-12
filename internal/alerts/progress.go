package alerts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
)

const (
	thinkingHTML            = "⏳ <b>Thinking…</b>"
	defaultProgressInterval = 1500 * time.Millisecond
	maxProgressSteps        = 8
	maxProgressTargetRunes  = 34
	maxProgressNoteRunes    = 32
	finalSendTimeout        = 15 * time.Second
	drainTimeout            = 5 * time.Second
	deliveryFailedNote      = "Could not deliver the answer to Telegram. Check k9w logs or try again."
)

// podHashRE strips a Deployment ReplicaSet hash + 5-char pod suffix
// (e.g. "integration-service-55bbdcf854-l68gh" -> "integration-service").
var podHashRE = regexp.MustCompile(`^(.+)-([a-z0-9]{8,10})-([a-z0-9]{5})$`)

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

func hasASCII(s string, lo, hi byte) bool {
	for i := range len(s) {
		if s[i] >= lo && s[i] <= hi {
			return true
		}
	}
	return false
}

// stripPodHash removes the ReplicaSet/pod random suffix from a Kubernetes pod
// name when the middle segment looks like a hash (contains at least one digit).
func stripPodHash(seg string) string {
	m := podHashRE.FindStringSubmatch(seg)
	if len(m) == 4 && hasASCII(m[2], '0', '9') {
		return m[1]
	}
	return seg
}

// shortenObject strips long pod hashes from slash-separated Kubernetes object
// paths and caps length with an ellipsis so progress lines fit on mobile screens.
func shortenObject(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	parts := strings.Split(s, "/")
	for i, p := range parts {
		parts[i] = stripPodHash(p)
	}
	return clipRunes(strings.Join(parts, "/"), maxProgressTargetRunes)
}

func shortenListTarget(s string) string {
	s = strings.TrimSpace(s)
	if before, ok := strings.CutSuffix(s, " in all namespaces"); ok {
		s = before + " (all ns)"
	} else if before, ok := strings.CutSuffix(s, " in cluster"); ok {
		s = before
	}
	return clipRunes(s, maxProgressTargetRunes)
}

// parseToolStep splits an ai.ToolEvent into a short verb label and a shortened
// object identifier suitable for compact mobile rendering.
func parseToolStep(t ai.ToolEvent) (verb, obj string) {
	target := strings.TrimSpace(t.Target)
	switch t.Name {
	case ai.ToolLogs:
		rest := strings.TrimPrefix(target, "logs ")
		return "logs", shortenObject(rest)
	case ai.ToolGetYAML:
		rest := strings.TrimPrefix(target, "yaml ")
		if _, ref, ok := strings.Cut(rest, " "); ok && ref != "" {
			rest = ref
		}
		return "yaml", shortenObject(rest)
	case ai.ToolDescribe:
		rest := strings.TrimPrefix(target, "describe ")
		if _, ref, ok := strings.Cut(rest, " "); ok && ref != "" {
			rest = ref
		}
		return "describe", shortenObject(rest)
	case ai.ToolList:
		return "list", shortenListTarget(target)
	case ai.ToolListKinds:
		return "list", "resource kinds"
	case ai.ToolEvents:
		rest := strings.TrimPrefix(target, "events in ")
		rest = strings.TrimPrefix(rest, "events ")
		if ns, inv, ok := strings.Cut(rest, " for "); ok {
			inv = stripPodHash(inv)
			if ns == "all namespaces" || ns == "" {
				return "events", shortenObject(inv)
			}
			return "events", shortenObject(ns + "/" + inv)
		}
		if rest == "all namespaces" {
			return "events", "all ns"
		}
		return "events", shortenObject(rest)
	case ai.ToolUsage:
		if target == "node usage" {
			return "usage", "nodes"
		}
		rest := strings.TrimPrefix(target, "pod usage in ")
		if rest == "all namespaces" {
			return "usage", "pods (all ns)"
		}
		return "usage", shortenObject(rest)
	case ai.ToolHelmList:
		rest := strings.TrimPrefix(target, "helm releases in ")
		return "helm", shortenListTarget("releases in " + rest)
	case ai.ToolHelmHistory, ai.ToolHelmValues, ai.ToolHelmManifest:
		rest := strings.TrimPrefix(target, "helm ")
		if sub, ref, ok := strings.Cut(rest, " "); ok && ref != "" {
			return "helm " + sub, shortenObject(ref)
		}
		return "helm", shortenObject(rest)
	case ai.ToolQueryMetrics:
		return "metrics", clipRunes(target, maxProgressTargetRunes)
	case ai.ToolRightSizing:
		rest := strings.TrimPrefix(target, "right-sizing ")
		return "sizing", shortenObject(rest)
	case ai.ToolAskUser:
		return "ask", clipRunes(target, maxProgressTargetRunes)
	case ai.ToolProposeAction:
		return "propose", clipRunes(target, maxProgressTargetRunes)
	default:
		v := t.Name
		if v == "" {
			v = "read"
		}
		return v, shortenObject(target)
	}
}

type progressRow struct {
	state string // "start", "ok", "error"
	verb  string
	objs  []string
	notes []string
	count int
}

// groupProgressSteps collapses consecutive completed steps with the same verb
// (e.g. multiple "logs" reads in a row) while keeping running and failed steps
// distinct.
func groupProgressSteps(steps []ai.ToolEvent) []progressRow {
	rows := make([]progressRow, 0, len(steps))
	for _, t := range steps {
		verb, obj := parseToolStep(t)
		state := t.State
		if state != "ok" && state != "error" {
			state = "start"
		}
		note := strings.TrimSpace(t.Note)
		if state == "ok" && len(rows) > 0 {
			last := &rows[len(rows)-1]
			if last.state == "ok" && last.verb == verb {
				last.count++
				if obj != "" && !slices.Contains(last.objs, obj) {
					last.objs = append(last.objs, obj)
				}
				if note != "" {
					last.notes = append(last.notes, note)
				}
				continue
			}
		}
		r := progressRow{state: state, verb: verb, count: 1}
		if obj != "" {
			r.objs = []string{obj}
		}
		if note != "" {
			r.notes = []string{note}
		}
		rows = append(rows, r)
	}
	return rows
}

func summarizeNotes(notes []string, count int) string {
	if len(notes) == 0 {
		return ""
	}
	if count <= 1 {
		return clipRunes(notes[0], maxProgressNoteRunes)
	}
	total := 0
	baseUnit := ""
	for _, n := range notes {
		numStr, unit, ok := strings.Cut(n, " ")
		if !ok {
			return ""
		}
		v, err := strconv.Atoi(numStr)
		if err != nil {
			return ""
		}
		u := strings.TrimSuffix(strings.TrimSpace(unit), "s")
		if u == "" {
			return ""
		}
		if baseUnit == "" {
			baseUnit = u
		} else if baseUnit != u {
			return ""
		}
		total += v
	}
	if baseUnit == "" {
		return ""
	}
	if total == 1 {
		return fmt.Sprintf("1 %s", baseUnit)
	}
	return fmt.Sprintf("%d %ss", total, baseUnit)
}

func renderProgressRow(r progressRow) string {
	var b strings.Builder
	switch r.state {
	case "ok":
		b.WriteString("✓ ")
		b.WriteString(escape(r.verb))
	case "error":
		b.WriteString("✗ ")
		b.WriteString(escape(r.verb))
	default:
		b.WriteString("▸ <b>")
		b.WriteString(escape(r.verb))
		b.WriteString("</b>")
	}
	if r.count > 1 {
		fmt.Fprintf(&b, " ×%d", r.count)
	}
	if len(r.objs) == 1 {
		b.WriteString(" <code>")
		b.WriteString(escape(r.objs[0]))
		b.WriteString("</code>")
	} else if len(r.objs) > 1 {
		b.WriteString(" <code>")
		b.WriteString(escape(clipRunes(strings.Join(r.objs, ", "), maxProgressTargetRunes)))
		b.WriteString("</code>")
	}
	if r.state != "ok" && r.state != "error" {
		b.WriteString("…")
	} else if note := summarizeNotes(r.notes, r.count); note != "" {
		b.WriteString(" <i>(")
		b.WriteString(escape(note))
		b.WriteString(")</i>")
	}
	return b.String()
}

func formatElapsed(d time.Duration) string {
	sec := int(d / time.Second)
	if sec <= 0 {
		return ""
	}
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	mins, rem := sec/60, sec%60
	if rem == 0 {
		return fmt.Sprintf("%dm", mins)
	}
	return fmt.Sprintf("%dm %ds", mins, rem)
}

// formatProgress renders the placeholder message shown while the assistant
// investigates. Consecutive completed steps of the same kind are grouped, and
// earlier rows beyond maxProgressSteps are collapsed so the message stays
// scannable on phones and well below Telegram's limit.
func formatProgress(steps []ai.ToolEvent, elapsed time.Duration) string {
	if len(steps) == 0 {
		return thinkingHTML
	}
	var b strings.Builder
	stepLabel := fmt.Sprintf("%d steps", len(steps))
	if len(steps) == 1 {
		stepLabel = "1 step"
	}
	b.WriteString("⏳ <b>Investigating…</b> · ")
	b.WriteString(stepLabel)
	if el := formatElapsed(elapsed); el != "" {
		b.WriteString(" · ")
		b.WriteString(el)
	}
	b.WriteString("\n\n")

	rows := groupProgressSteps(steps)
	start := 0
	earlier := 0
	if len(rows) > maxProgressSteps {
		start = len(rows) - maxProgressSteps
		for i := range start {
			earlier += rows[i].count
		}
		fmt.Fprintf(&b, "<i>… %d earlier</i>\n", earlier)
	}
	for i := start; i < len(rows); i++ {
		if i > start {
			b.WriteByte('\n')
		}
		b.WriteString(renderProgressRow(rows[i]))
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
	started  time.Time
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
		started:      time.Now(),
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
	html = formatProgress(p.steps, now.Sub(p.started))
	p.dirty = false
	if html == p.lastRendered {
		return 0, "", false
	}
	return 0, html, true
}
