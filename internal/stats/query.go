package stats

import (
	"context"
	"fmt"
	"iter"
	"maps"
	"slices"
	"sort"
	"time"
)

// Ranges of a query: the number of points and their step.
var ranges = map[string]struct {
	n    int
	step time.Duration
	name string
}{
	"24h": {24, time.Hour, "hour"},
	"7d":  {7, 24 * time.Hour, "day"},
	"30d": {30, 24 * time.Hour, "day"},
}

// PriceFunc returns the price in USD per million input and output tokens of a
// model ("provider/model"); ok is false when the admin entered none.
type PriceFunc func(model string) (in, out float64, ok bool)

// Point is one step of the series (or, as Totals, the whole range).
type Point struct {
	T            int64          `json:"t"`
	Questions    int64          `json:"questions"`
	Turns        int64          `json:"turns"`
	TokensIn     int64          `json:"tokensIn"`
	TokensOut    int64          `json:"tokensOut"`
	Cost         float64        `json:"cost"`
	P50          int64          `json:"p50"` // ms; 0 without turns
	P95          int64          `json:"p95"`
	Outcomes     map[string]int `json:"outcomes"`
	ToolCalls    int            `json:"toolCalls"`
	LoginsOK     int            `json:"loginsOk"`
	LoginsFailed int            `json:"loginsFailed"`
	Sessions     int            `json:"sessions"` // the most active sessions seen in the step
	Actions      int            `json:"actions"`
	Refused      int            `json:"refused"`
}

// Row is a line of a top list.
type Row struct {
	Name      string  `json:"name"`
	Questions int64   `json:"questions"`
	TokensIn  int64   `json:"tokensIn"`
	TokensOut int64   `json:"tokensOut"`
	Cost      float64 `json:"cost"`
}

// Count is a named count.
type Count struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Top holds the top-N lists of the range.
type Top struct {
	Users     []Row   `json:"users"`
	Models    []Row   `json:"models"`
	Tools     []Count `json:"tools"`
	Actions   []Count `json:"actions"`
	Refused   []Count `json:"refused"`
	Proposals []Count `json:"proposals"`
}

// Totals are the numbers of the whole range.
type Totals struct {
	Point
	ErrorRate      float64 `json:"errorRate"` // failed turns / turns
	ActiveSessions int     `json:"activeSessions"`
}

// Result is what the API returns.
type Result struct {
	Range string `json:"range"`
	Step  string `json:"step"` // "hour" or "day"
	From  int64  `json:"from"`
	To    int64  `json:"to"`
	// Now is the server time, unix seconds.
	Now    int64   `json:"now"`
	Points []Point `json:"points"`
	Totals Totals  `json:"totals"`
	Top    Top     `json:"top"`
	// Use is the time of use by user (use.go); empty for a cluster admin.
	Use UseStats `json:"use"`
	// Security are the security events (security.go); empty for a cluster admin.
	Security SecurityStats `json:"security"`
	// Persisted: the totals survive a restart. Store says where they are
	// ("secret", "file" or "memory"); Stale that they could not be read just now.
	Persisted bool   `json:"persisted"`
	Store     string `json:"store"`
	Stale     bool   `json:"stale,omitempty"`
	Since     int64  `json:"since"` // counting started (unix seconds)
	// Priced is true when at least one model with usage has a price; UnpricedTokens
	// are the tokens of models without one, which the cost leaves out.
	Priced         bool  `json:"priced"`
	UnpricedTokens int64 `json:"unpricedTokens"`
}

// ParseRange reports whether r is a range of Snapshot.
func ParseRange(r string) bool { _, ok := ranges[r]; return ok }

// Snapshot builds the result for range rng ("24h", "7d", "30d") in UTC days.
// prices may be nil; active is the number of sessions now. ctx bounds the read
// of the central totals.
func (c *Collector) Snapshot(ctx context.Context, rng string, prices PriceFunc, active int) (Result, error) {
	return c.SnapshotIn(ctx, rng, time.UTC, prices, active)
}

// SnapshotIn is Snapshot with the days of a "day" step cut at midnight in loc
// (nil: UTC), so that a day of the series is the reader's day. The hours of the
// last HourlyKeep are placed exactly; an older day is kept as a UTC day, which
// goes to the local day that holds its middle (UTC noon).
func (c *Collector) SnapshotIn(ctx context.Context, rng string, loc *time.Location, prices PriceFunc, active int) (Result, error) {
	res, acc, err := c.points(ctx, rng, loc)
	if err != nil {
		return Result{}, err
	}
	if prices == nil {
		prices = noPrices
	}
	total := &Bucket{}
	for i, b := range acc {
		merge(total, b)
		res.Points[i] = point(b, prices)
	}
	res.Totals = Totals{Point: point(total, prices), ActiveSessions: active}
	res.Totals.T = res.From
	if t := res.Totals.Turns; t > 0 {
		res.Totals.ErrorRate = float64(res.Totals.Outcomes[OutFailed]) / float64(t)
	}
	res.Top, res.Priced, res.UnpricedTokens = top(total, prices)
	res.Use = useStats(acc)
	res.Security = securityStats(acc, total)
	return res, nil
}

func noPrices(string) (float64, float64, bool) { return 0, 0, false }

// series are the points of a range: starts holds the start of each and the end
// of the last.
type series struct {
	starts []int64
	step   time.Duration
}

// at is the point of a bucket that starts at t, -1 outside the range; a day
// bucket counts at its middle when the step is a day.
func (s series) at(t int64, day bool) int {
	if day && s.step != time.Hour {
		t += 12 * 3600
	}
	n := len(s.starts) - 1
	if t < s.starts[0] || t >= s.starts[n] {
		return -1
	}
	return sort.Search(n, func(i int) bool { return s.starts[i+1] > t })
}

// points sums the buckets of the range into its points; the result has the
// range and the state of the store only.
func (c *Collector) points(ctx context.Context, rng string, loc *time.Location) (Result, []*Bucket, error) {
	spec, ok := ranges[rng]
	if !ok {
		return Result{}, nil, fmt.Errorf("range: want 24h, 7d or 30d")
	}
	now := time.Now()
	if c != nil {
		now = c.now()
	}
	sr := series{pointStarts(spec.n, spec.step, now, loc), spec.step}
	acc := make([]*Bucket, spec.n)
	for i := range acc {
		acc[i] = &Bucket{T: sr.starts[i]}
	}
	res := Result{Range: rng, Step: spec.name, From: sr.starts[0], To: sr.starts[spec.n], Now: now.Unix(), Points: make([]Point, spec.n)}
	add := func(into []*Bucket, buckets iter.Seq[*Bucket], day bool) {
		for b := range buckets {
			if i := sr.at(b.T, day); i >= 0 {
				merge(into[i], b)
			}
		}
	}
	if c != nil {
		// The central totals, plus what this process has not written yet.
		res.Stale = c.refresh(ctx)
		c.mu.Lock()
		res.Persisted, res.Store, res.Since = c.kind != KindMemory, c.kind, c.started.Unix()
		written := uint64(0)
		if d := c.base; d != nil {
			add(acc, slices.Values(d.Hours), false)
			add(acc, slices.Values(d.Days), true)
			if d.Since != 0 {
				res.Since = d.Since
			}
			written = d.Applied[c.writer].Seq
		}
		if b := c.pending; b != nil && b.seq > written {
			add(acc, maps.Values(b.hours), false)
			add(acc, maps.Values(b.days), true)
		}
		add(acc, maps.Values(c.hours), false)
		add(acc, maps.Values(c.days), true)
		// The stretches of use not written yet, counted against the recent ones
		// of the central document: what both hold is not counted twice.
		add(acc, slices.Values(c.unwrittenUse(written)), false)
		c.mu.Unlock()
	}
	return res, acc, nil
}

// pointStarts are the starts of the n points of a range ending with the one
// that holds now, and the end of the last: hours (UTC-aligned) or days that
// begin at midnight in loc (nil: UTC). A day of a time change is 23 or 25
// hours long.
func pointStarts(n int, step time.Duration, now time.Time, loc *time.Location) []int64 {
	out := make([]int64, n+1)
	if step == time.Hour {
		end := now.UTC().Truncate(time.Hour).Unix()
		for i := range out {
			out[i] = end + int64(i-n+1)*3600
		}
		return out
	}
	if loc == nil {
		loc = time.UTC
	}
	y, m, d := now.In(loc).Date()
	for i := range out {
		out[i] = time.Date(y, m, d+i-n+1, 0, 0, 0, 0, loc).Unix()
	}
	return out
}

func point(b *Bucket, prices PriceFunc) Point {
	p := Point{T: b.T, Outcomes: map[string]int{}}
	for _, q := range b.Pairs {
		p.Questions += q.Q
		p.Turns += q.T
		p.TokensIn += q.In
		p.TokensOut += q.Out
		if pi, po, ok := prices(q.M); ok {
			p.Cost += cost(q.In, q.Out, pi, po)
		}
	}
	for k, v := range b.Outcomes {
		p.Outcomes[k] = v
	}
	for _, v := range b.Tools {
		p.ToolCalls += v
	}
	for _, v := range b.Actions {
		p.Actions += v
	}
	for _, v := range b.Refused {
		p.Refused += v
	}
	p.LoginsOK, p.LoginsFailed, p.Sessions = b.LoginOK, b.LoginFail, b.SessMax
	p.P50, p.P95 = quantile(b.Dur, 0.5), quantile(b.Dur, 0.95)
	return p
}

func cost(in, out int64, pin, pout float64) float64 {
	return (float64(in)*pin + float64(out)*pout) / 1e6
}

// quantile estimates the q-th quantile (ms) from the histogram by linear
// interpolation inside the bucket; what is above the last bound counts as it.
func quantile(h []int, q float64) int64 {
	var n int
	for _, v := range h {
		n += v
	}
	if n == 0 {
		return 0
	}
	target := q * float64(n)
	var cum float64
	for i, v := range h {
		if v == 0 {
			continue
		}
		if cum+float64(v) >= target {
			if i >= len(durBounds) {
				return durBounds[len(durBounds)-1]
			}
			lo := int64(0)
			if i > 0 {
				lo = durBounds[i-1]
			}
			frac := (target - cum) / float64(v)
			return lo + int64(frac*float64(durBounds[i]-lo))
		}
		cum += float64(v)
	}
	return durBounds[len(durBounds)-1]
}

const (
	topUsers  = 10
	topModels = 10
	topCounts = 12
)

func top(b *Bucket, prices PriceFunc) (t Top, priced bool, unpriced int64) {
	users, models := map[string]*Row{}, map[string]*Row{}
	row := func(m map[string]*Row, k string) *Row {
		if m[k] == nil {
			m[k] = &Row{Name: k}
		}
		return m[k]
	}
	for _, p := range b.Pairs {
		c := 0.0
		if pi, po, ok := prices(p.M); ok {
			c = cost(p.In, p.Out, pi, po)
			priced = true
		} else {
			unpriced += p.In + p.Out
		}
		for _, r := range []*Row{row(users, p.U), row(models, p.M)} {
			r.Questions += p.Q
			r.TokensIn += p.In
			r.TokensOut += p.Out
			r.Cost += c
		}
	}
	t.Users, t.Models = rows(users, topUsers), rows(models, topModels)
	t.Tools, t.Actions = counts(b.Tools, topCounts), counts(b.Actions, topCounts)
	t.Refused, t.Proposals = counts(b.Refused, topCounts), counts(b.Proposals, topCounts)
	return t, priced, unpriced
}

// rows sorts by tokens, then questions, then name; "other" goes last.
func rows(m map[string]*Row, n int) []Row {
	out := make([]Row, 0, len(m))
	for _, r := range m {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Name == Other) != (b.Name == Other) {
			return b.Name == Other
		}
		if ta, tb := a.TokensIn+a.TokensOut, b.TokensIn+b.TokensOut; ta != tb {
			return ta > tb
		}
		if a.Questions != b.Questions {
			return a.Questions > b.Questions
		}
		return a.Name < b.Name
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func counts(m map[string]int, n int) []Count {
	out := make([]Count, 0, len(m))
	for k, v := range m {
		out = append(out, Count{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}
