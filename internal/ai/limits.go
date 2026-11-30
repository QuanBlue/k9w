package ai

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Limits of the in-memory conversation store (docs/plans/ai-assistant.md 2.6).
const (
	// maxConvsPerIdentity is how many conversations one identity keeps; a new
	// one past that drops the identity's least recently used idle one.
	maxConvsPerIdentity = 10
	// maxConvsTotal bounds the whole process.
	maxConvsTotal = 100
	// maxConvBytes bounds one conversation: the bytes of all message text, tool
	// inputs, tool results and Raw, plus the cards shown and the summary. The
	// history of a long conversation is compacted before it gets here (at 75%
	// of this size, or of the model's context window, whichever is first), and
	// compaction gives the room of the summarised messages back. The cap is
	// 1 MiB: at most 100 conversations are kept (100 MiB in the worst case,
	// where the process limit is 192Mi, and in practice nowhere near it).
	maxConvBytes = 1 << 20
	// convIdleExpiry drops a conversation nobody touched for this long.
	convIdleExpiry = 30 * time.Minute
	// proposalTTL is how long a proposal waits for a decision.
	proposalTTL = 10 * time.Minute
	// maxParallelReads is how many read tools of one step run at the same time.
	maxParallelReads = 4
	// rateWindow is the sliding window of Limits.RequestsPerMinute.
	rateWindow = time.Minute
	// blockLimit blocked messages within blockWindow put a person in the
	// cooldown: every request is then refused for blockCooldown.
	blockLimit    = 5
	blockWindow   = 10 * time.Minute
	blockCooldown = 15 * time.Minute
)

// retryDelays are the waits before the retries of a retryable provider error.
var retryDelays = []time.Duration{1 * time.Second, 3 * time.Second}

// tokenDay is the tokens one identity used since 00:00 UTC of day.
type tokenDay struct {
	day    time.Time
	tokens int64
}

// limiter keeps the per-identity usage counters. It is not safe for concurrent
// use: the Service guards it with its own mutex.
type limiter struct {
	reqs   map[string][]time.Time
	tokens map[string]*tokenDay
	// blocks are the times of the messages the input guard refused, per user;
	// cool is the end of the cooldown of a user.
	blocks map[string][]time.Time
	cool   map[string]time.Time
}

func newLimiter() *limiter {
	return &limiter{
		reqs: map[string][]time.Time{}, tokens: map[string]*tokenDay{},
		blocks: map[string][]time.Time{}, cool: map[string]time.Time{},
	}
}

// coolWait reports how long user stays in the cooldown; 0 means not at all.
func (l *limiter) coolWait(user string, now time.Time) time.Duration {
	end, ok := l.cool[user]
	if !ok {
		return 0
	}
	if !end.After(now) {
		delete(l.cool, user)
		return 0
	}
	return end.Sub(now)
}

// noteBlock counts one refused message of user and reports whether it was
// the one that starts the cooldown.
func (l *limiter) noteBlock(user string, now time.Time) (cooldown bool) {
	w := l.blocks[user]
	i := 0
	for i < len(w) && !w[i].After(now.Add(-blockWindow)) {
		i++
	}
	w = append(w[i:], now)
	if len(w) >= blockLimit {
		delete(l.blocks, user)
		l.cool[user] = now.Add(blockCooldown)
		return true
	}
	l.blocks[user] = w
	return false
}

func utcDay(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// requestWait reports how long key must wait before another request fits in
// max requests per minute; 0 means it fits now.
func (l *limiter) requestWait(key string, now time.Time, max int) time.Duration {
	w := l.prune(key, now)
	if len(w) < max {
		return 0
	}
	return w[len(w)-max].Add(rateWindow).Sub(now)
}

// prune drops the requests of key that left the window and returns the rest.
func (l *limiter) prune(key string, now time.Time) []time.Time {
	w := l.reqs[key]
	i := 0
	for i < len(w) && !w[i].After(now.Add(-rateWindow)) {
		i++
	}
	w = w[i:]
	if len(w) == 0 {
		delete(l.reqs, key)
		return nil
	}
	l.reqs[key] = w
	return w
}

// noteRequest counts one accepted request of key.
func (l *limiter) noteRequest(key string, now time.Time) {
	l.reqs[key] = append(l.prune(key, now), now)
}

// tokensToday is what key used since 00:00 UTC.
func (l *limiter) tokensToday(key string, now time.Time) int64 {
	d := l.tokens[key]
	if d == nil || !d.day.Equal(utcDay(now)) {
		return 0
	}
	return d.tokens
}

// addTokens counts the tokens of one model call.
func (l *limiter) addTokens(key string, now time.Time, n int64) {
	if n <= 0 {
		return
	}
	day := utcDay(now)
	d := l.tokens[key]
	if d == nil || !d.day.Equal(day) {
		d = &tokenDay{day: day}
		l.tokens[key] = d
	}
	d.tokens += n
}

// sweep forgets what can no longer matter.
func (l *limiter) sweep(now time.Time) {
	for k := range l.reqs {
		l.prune(k, now)
	}
	for k, w := range l.blocks {
		if len(w) == 0 || !w[len(w)-1].After(now.Add(-blockWindow)) {
			delete(l.blocks, k)
		}
	}
	for k := range l.cool {
		l.coolWait(k, now)
	}
	day := utcDay(now)
	for k, d := range l.tokens {
		if !d.day.Equal(day) {
			delete(l.tokens, k)
		}
	}
}

// UsageRow is one person's usage as the admin console shows it.
type UsageRow struct {
	User string `json:"user"`
	// RequestsLastMinute counts turns on shared and own keys.
	RequestsLastMinute int   `json:"requestsLastMinute"`
	TokensToday        int64 `json:"tokensToday"`
	OwnKeyTokensToday  int64 `json:"ownKeyTokensToday"`
}

// maxUsageRows bounds Service.Usage.
const maxUsageRows = 200

// rows sums the counters by user (see usageKey), most tokens first.
func (l *limiter) rows(now time.Time) []UsageRow {
	l.sweep(now)
	by := map[string]*UsageRow{}
	row := func(key string) *UsageRow {
		user := key[2:]
		r := by[user]
		if r == nil {
			r = &UsageRow{User: user}
			by[user] = r
		}
		return r
	}
	for k, w := range l.reqs {
		row(k).RequestsLastMinute += len(w)
	}
	for k := range l.tokens {
		n := l.tokensToday(k, now)
		if k[0] == 'o' {
			row(k).OwnKeyTokensToday += n
		} else {
			row(k).TokensToday += n
		}
	}
	out := make([]UsageRow, 0, len(by))
	for _, r := range by {
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b UsageRow) int {
		if c := cmp.Compare(b.TokensToday, a.TokensToday); c != 0 {
			return c
		}
		if c := cmp.Compare(b.OwnKeyTokensToday, a.OwnKeyTokensToday); c != 0 {
			return c
		}
		return strings.Compare(a.User, b.User)
	})
	if len(out) > maxUsageRows {
		out = out[:maxUsageRows]
	}
	return out
}

// untilMidnight is the time from now to the next 00:00 UTC.
func untilMidnight(now time.Time) time.Duration {
	return utcDay(now).Add(24 * time.Hour).Sub(now)
}

// humanWait phrases a wait for a person: "42 seconds", "3 minutes", "2 hours".
func humanWait(d time.Duration) string {
	if d < time.Second {
		d = time.Second
	}
	switch {
	case d < 90*time.Second:
		return plural(int((d+time.Second-1)/time.Second), "second")
	case d < 90*time.Minute:
		return plural(int((d+time.Minute-1)/time.Minute), "minute")
	}
	return plural(int((d+time.Hour-1)/time.Hour), "hour")
}

func plural(n int, unit string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
