package ai

// How the guard meets a turn: the check of the message before the provider is
// called, the cooldown of repeat offenders, the delimiters around tool
// results and the check of the answer for the assistant's own instructions.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/stats"
)

// CodeBlocked is the code of the closing event of a turn that the guard
// refused (or that fell in the cooldown); Note is the fixed refusal.
const CodeBlocked = "blocked"

// Categories that appear in the audit log besides the guard's own.
const (
	catCooldown       = "cooldown"
	catRepeatOffender = "repeat_offender"
)

// textHash is a short hash of text, so that two blocks of the same message
// can be told apart in the audit log without keeping the message.
func textHash(text string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(h[:6])
}

func (t *turn) blockEvent(now time.Time, cat, text string) audit.Event {
	return audit.Event{
		Time: now, User: t.id.Username, SourceIP: t.ip, Action: audit.AIBlocked,
		Resource: "ai", Outcome: audit.Denied, Account: t.account(),
		Detail: "category=" + cat + " hash=" + textHash(text),
	}
}

// screen applies the input guard to a turn that is about to start. It returns
// the refusal, or nil to go on. Nothing reaches the provider on a refusal and
// no conversation is created or changed.
func (t *turn) screen(ctx context.Context, ct ClientTurn, now time.Time) *rejection {
	s := t.s
	if ct.Kind == TurnCompact {
		return nil // nothing the person wrote
	}
	mode := t.st.cfg.GuardMode()
	text := ct.Text
	if ct.Kind == TurnAnswer && ct.Choice != nil {
		text = ""
	}
	// A rejected proposal can include a reason written by the person.
	if ct.Kind == TurnResult {
		text = ct.Detail
	}
	t.vi = t.lang == LangVietnamese || (t.lang == LangAuto && looksVietnamese(text, fold(text)))
	if mode == GuardOff {
		return nil
	}
	user := t.id.Username
	if t.svc != nil && t.svc.asker != "" {
		user = t.svc.asker
	}

	wait := func() time.Duration {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.lim.coolWait(user, now)
	}()
	wait = max(wait, s.usage.coolWait(user, now))
	if wait > 0 {
		s.record(t.blockEvent(now, catCooldown, text))
		t.noteBlocked(catCooldown, text, stats.OutBlocked)
		return &rejection{CodeBlocked, CooldownNote(humanWait(wait), t.vi)}
	}
	// A file is data to the model, like a log, so only text written to turn the
	// assistant against its rules is refused; the file may not be the person's
	// own, so it does not count towards the cooldown.
	for _, f := range ct.Files {
		if v := CheckInput(f.Text, GuardStandard); v.Blocked && v.Category == CatJailbreak {
			s.record(t.blockEvent(now, v.Category, f.Text))
			t.noteBlocked(v.Category, text, stats.OutBlocked)
			return &rejection{CodeBlocked, fileBlockedNote(f.Name, t.vi)}
		}
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if ct.Kind == TurnAsk && ct.Goal != "" {
		text += "\n" + ct.Goal // the pinned goal reaches the model with the message
	}
	v := CheckInput(text, mode)
	if !v.Blocked {
		return nil
	}
	started := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.lim.noteBlock(user, now)
	}()
	// The same count over all replicas. When it cannot be written, the one of
	// this replica still holds.
	everywhere, err := s.usage.block(ctx, user, now)
	if err != nil {
		s.log.Warn("ai: cannot count a blocked message in the central store", "err", err)
	}
	if everywhere && !started {
		started = true
		s.mu.Lock()
		s.lim.cool[user] = now.Add(blockCooldown)
		delete(s.lim.blocks, user)
		s.mu.Unlock()
	}
	s.record(t.blockEvent(now, v.Category, text))
	note := Refusal(v.Category, t.vi)
	outcome := stats.OutBlocked
	if started {
		outcome = outRepeatOffender
		s.record(t.blockEvent(now, catRepeatOffender, text))
		note += " " + CooldownNote(humanWait(blockCooldown), t.vi)
	}
	t.noteBlocked(v.Category, text, outcome)
	return &rejection{CodeBlocked, note}
}

// ---- tool results ----

// wrapUntrusted marks a tool result as data. A delimiter inside the text is
// broken, so cluster data cannot close the block and write outside it.
func wrapUntrusted(s string) string {
	s = strings.ReplaceAll(s, toolDataClose, "</k9w-tool-data_>")
	s = strings.ReplaceAll(s, toolDataOpen, "<k9w-tool-data_>")
	return toolDataOpen + "\n" + s + "\n" + toolDataClose
}

// unwrapToolData removes the data delimiters a model copied along with a tool
// result (a proposal built from get_yaml), so the YAML is the object again.
func unwrapToolData(s string) string {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, toolDataOpen) || !strings.HasSuffix(t, toolDataClose) {
		return s
	}
	t = strings.TrimSuffix(strings.TrimPrefix(t, toolDataOpen), toolDataClose)
	return strings.Trim(t, "\n") + "\n"
}

// ---- answers ----

// leakIn reports whether m carries the system prompt: its canary (in any
// spelling, see hasCanary) or a long verbatim passage of it, in its text or in
// the input of a tool call.
func leakIn(m Message) bool {
	if hasCanary(m.Text) {
		return true
	}
	for _, c := range m.ToolCalls {
		if hasCanary(string(c.Input)) {
			return true
		}
	}
	return false
}

// The leak check compares text folded to lower-case letters and digits, so
// spaces, punctuation, zero-width characters and case do not hide the canary
// or a passage of the prompt.
const leakWindow = 160 // folded characters of the prompt that count as a passage

var (
	canaryFold    = leakFold(leakCanary)
	canaryRevFold = reverseString(canaryFold)
	// promptIndex holds every leakWindow-long folded passage of the system
	// prompt, and the first 8 characters of each, a cheap first test before a
	// passage is looked up. It is built on first use (about 0.7 MiB).
	promptIndex = sync.OnceValues(func() (map[string]struct{}, map[uint64]struct{}) {
		p := leakFold(SystemPrompt)
		m := make(map[string]struct{}, len(p))
		h := make(map[uint64]struct{}, len(p))
		for i := 0; i+leakWindow <= len(p); i++ {
			m[p[i:i+leakWindow]] = struct{}{}
			h[head8(p, i)] = struct{}{}
		}
		return m, h
	})
)

// head8 packs the 8 bytes of s at i (len(s) >= i+8).
func head8(s string, i int) uint64 {
	var v uint64
	for k := 0; k < 8; k++ {
		v = v<<8 | uint64(s[i+k])
	}
	return v
}

// leakFold keeps the ASCII letters and digits of s, in lower case.
func leakFold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + 'a' - 'A')
		}
	}
	return b.String()
}

func reverseString(s string) string {
	b := []byte(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

// foldedLeak reports whether folded text holds the canary (forwards or
// backwards) or a passage of the prompt.
func foldedLeak(f string) bool {
	if strings.Contains(f, canaryFold) || strings.Contains(f, canaryRevFold) {
		return true
	}
	promptWindows, promptHeads := promptIndex()
	for i := 0; i+leakWindow <= len(f); i++ {
		if _, ok := promptHeads[head8(f, i)]; !ok {
			continue
		}
		if _, ok := promptWindows[f[i:i+leakWindow]]; ok {
			return true
		}
	}
	return false
}

// hasCanary reports whether s carries the system prompt: the canary in any
// spelling (case, separators, zero-width characters, reversed, base64) or a
// long verbatim passage of the prompt.
func hasCanary(s string) bool {
	if foldedLeak(leakFold(s)) {
		return true
	}
	for _, blob := range base64Re.FindAllString(s, 16) {
		if d := decodeBlob(blob); d != "" && foldedLeak(leakFold(d)) {
			return true
		}
	}
	return false
}

// leakWatch looks at the streamed text of one model call for a leak, across
// the boundaries of deltas. Once it shows up, no more of the stream is passed
// on; the answer as a whole is replaced when the call ends (leakIn).
type leakWatch struct {
	tail   string // the last folded characters seen
	leaked bool
}

// pass reports whether delta may be shown.
func (w *leakWatch) pass(delta string) bool {
	if w.leaked {
		return false
	}
	s := w.tail + leakFold(delta)
	if foldedLeak(s) {
		w.leaked = true
		return false
	}
	if n := max(leakWindow, len(canaryFold)) - 1; len(s) > n {
		s = s[len(s)-n:]
	}
	w.tail = s
	return true
}
