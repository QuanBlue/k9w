package stats

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newC(t *testing.T, dir string, at time.Time) (*Collector, *clock) {
	t.Helper()
	ck := &clock{at}
	c, err := New(dir, ck.now, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, ck
}

var t0 = time.Date(2026, 11, 30, 10, 30, 0, 0, time.UTC)

func price(m string) (float64, float64, bool) {
	if m == "p/m" {
		return 3, 15, true
	}
	return 0, 0, false
}

func TestAggregation(t *testing.T) {
	c, _ := newC(t, "", t0)
	c.Turn(TurnRec{User: "ann", Model: "p/m", Ask: true, In: 1000, Out: 500, Dur: 2 * time.Second, Outcome: OutDone})
	c.Turn(TurnRec{User: "ann", Model: "p/m", In: 2000, Out: 100, Dur: 4 * time.Second, Outcome: OutFailed})
	c.Turn(TurnRec{User: "bob", Model: "p/x", Ask: true, In: 10, Out: 10, Dur: time.Second, Outcome: OutLimit})
	c.Tool("ann", "get_resource")
	c.Tool("ann", "get_resource")
	c.Proposal("ann", "done")
	c.Proposal("ann", "weird")
	c.Sample(3)
	c.Sample(2)
	r, err := c.Snapshot(t.Context(), "24h", price, 4)
	if err != nil {
		t.Fatal(err)
	}
	tt := r.Totals
	if tt.Questions != 2 || tt.Turns != 3 || tt.TokensIn != 3010 || tt.TokensOut != 610 {
		t.Fatalf("totals: %+v", tt)
	}
	// 3000*3/1e6 + 600*15/1e6
	if want := 0.018; tt.Cost < want-1e-9 || tt.Cost > want+1e-9 {
		t.Fatalf("cost %v", tt.Cost)
	}
	if !r.Priced || r.UnpricedTokens != 20 {
		t.Fatalf("priced %v unpriced %d", r.Priced, r.UnpricedTokens)
	}
	if tt.ErrorRate < 0.33 || tt.ErrorRate > 0.34 || tt.ActiveSessions != 4 || tt.Sessions != 3 || tt.ToolCalls != 2 {
		t.Fatalf("totals: %+v", tt)
	}
	if tt.P50 <= 0 || tt.P95 < tt.P50 || tt.P95 > 5000 {
		t.Fatalf("p50 %d p95 %d", tt.P50, tt.P95)
	}
	if len(r.Top.Users) != 2 || r.Top.Users[0].Name != "ann" || r.Top.Models[0].Name != "p/m" || r.Top.Tools[0].Count != 2 {
		t.Fatalf("top: %+v", r.Top)
	}
	if len(r.Top.Proposals) != 2 {
		t.Fatalf("proposals %v", r.Top.Proposals)
	}
	if len(r.Points) != 24 || r.Step != "hour" || r.Points[23].Turns != 3 || r.Points[22].Turns != 0 {
		t.Fatalf("points: %d %s %+v", len(r.Points), r.Step, r.Points[23])
	}
	if _, err := c.Snapshot(t.Context(), "1y", nil, 0); err == nil {
		t.Fatal("bad range accepted")
	}
}

func TestAuditEvents(t *testing.T) {
	c, _ := newC(t, "", t0)
	ev := func(a audit.Action, o audit.Outcome) { c.Record(audit.Event{Action: a, Outcome: o, User: "ann"}) }
	ev(audit.Login, audit.Success)
	ev(audit.Login, audit.Failure)
	ev(audit.Login, audit.Denied)
	ev(audit.ObjectScale, audit.Success)
	ev(audit.ObjectScale, audit.Success)
	ev(audit.ObjectDelete, audit.Failure)
	ev(audit.SecretReveal, audit.Success)
	ev(audit.ObjectApply, audit.Denied)
	ev(audit.ProtectedNamespaceDenied, audit.Denied)
	ev(audit.FeatureDenied, audit.Denied)
	ev(audit.Lockout, audit.Denied)
	ev(audit.AIBlocked, audit.Denied)
	ev(audit.AIPolicyRefused, audit.Denied)
	ev(audit.AITurn, audit.Success)
	ev(audit.Logout, audit.Success)
	r, _ := c.Snapshot(t.Context(), "24h", nil, 0)
	tt := r.Totals
	if tt.LoginsOK != 1 || tt.LoginsFailed != 2 {
		t.Fatalf("logins %+v", tt)
	}
	acts := map[string]int{}
	for _, a := range r.Top.Actions {
		acts[a.Name] = a.Count
	}
	if len(acts) != 3 || acts["scale"] != 2 || acts["delete"] != 1 || acts["secret_reveal"] != 1 {
		t.Fatalf("actions %v", acts)
	}
	ref := map[string]int{}
	for _, a := range r.Top.Refused {
		ref[a.Name] = a.Count
	}
	if ref["forbidden"] != 1 || ref["protected"] != 1 || ref["feature_disabled"] != 1 || ref["rate_limited"] != 1 || len(ref) != 4 {
		t.Fatalf("refused %v", ref)
	}
	if tt.Outcomes[OutBlocked] != 1 || tt.Outcomes[OutPolicy] != 1 {
		t.Fatalf("outcomes %v", tt.Outcomes)
	}
}

func TestTeeAndNil(t *testing.T) {
	var rec audit.Recorder
	c, _ := newC(t, "", t0)
	c.Tee(&rec).Record(audit.Event{Action: audit.ObjectRestart, Outcome: audit.Success})
	if len(rec.Events()) != 1 {
		t.Fatal("not forwarded")
	}
	if r, _ := c.Snapshot(t.Context(), "24h", nil, 0); r.Totals.Actions != 1 {
		t.Fatalf("%+v", r.Totals)
	}
	var n *Collector
	n.Turn(TurnRec{})
	n.Tool("ann", "x")
	n.Proposal("ann", "done")
	n.Refuse("ann", "x")
	n.Sample(1)
	n.Record(audit.Event{})
	if n.Flush() != nil || n.Close() != nil || n.Persisted() {
		t.Fatal("nil collector")
	}
	r, err := n.Snapshot(t.Context(), "7d", nil, 2)
	if err != nil || len(r.Points) != 7 || r.Totals.ActiveSessions != 2 {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestBucketsAndRollup(t *testing.T) {
	c, ck := newC(t, "", t0)
	// one turn every 6 hours for 5 days back in time
	for h := 5 * 24; h >= 0; h -= 6 {
		ck.t = t0.Add(-time.Duration(h) * time.Hour)
		c.Turn(TurnRec{User: "ann", Model: "p/m", Ask: true, In: 100, Out: 10, Dur: time.Second, Outcome: OutDone})
	}
	ck.t = t0
	c.mu.Lock()
	rollup(c.hours, c.days, ck.t)
	nh, nd := len(c.hours), len(c.days)
	c.mu.Unlock()
	if nh > 9 || nh < 8 || nd < 3 {
		t.Fatalf("hours %d days %d", nh, nd)
	}
	r, _ := c.Snapshot(t.Context(), "7d", nil, 0)
	if r.Totals.Questions != 21 || r.Totals.TokensIn != 2100 {
		t.Fatalf("rollup lost data: %+v", r.Totals)
	}
	var sum int64
	for _, p := range r.Points {
		sum += p.Questions
	}
	if sum != 21 || len(r.Points) != 7 || r.Step != "day" {
		t.Fatalf("sum %d", sum)
	}
	// the last 24 h: hourly points, only the turns of that day
	r, _ = c.Snapshot(t.Context(), "24h", nil, 0)
	if r.Totals.Questions != 4 {
		t.Fatalf("24h: %d", r.Totals.Questions)
	}
	// 30d holds all of it too
	if r, _ = c.Snapshot(t.Context(), "30d", nil, 0); r.Totals.Questions != 21 || len(r.Points) != 30 {
		t.Fatalf("30d: %+v", r.Totals)
	}
}

func TestRetention(t *testing.T) {
	c, ck := newC(t, "", t0)
	ck.t = t0.Add(-100 * 24 * time.Hour)
	c.Turn(TurnRec{User: "old", Model: "p/m", Ask: true, Outcome: OutDone})
	ck.t = t0.Add(-60 * 24 * time.Hour)
	c.Turn(TurnRec{User: "mid", Model: "p/m", Ask: true, Outcome: OutDone})
	ck.t = t0
	c.Tool("ann", "x") // creates the current bucket and rolls up
	c.mu.Lock()
	defer c.mu.Unlock()
	var users []string
	for _, b := range c.days {
		for _, p := range b.Pairs {
			users = append(users, p.U)
		}
	}
	if len(users) != 1 || users[0] != "mid" {
		t.Fatalf("days hold %v", users)
	}
}

func TestPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c, ck := newC(t, dir, t0)
	if !c.Persisted() {
		t.Fatal("not persisted")
	}
	c.Turn(TurnRec{User: "ann", Model: "p/m", Ask: true, In: 5, Out: 6, Dur: time.Second, Outcome: OutDone})
	c.Tool("ann", "get_resource")
	c.Record(audit.Event{Action: audit.Login, Outcome: audit.Success})
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", err, st)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, ".stats-*")); len(m) != 0 {
		t.Fatalf("temp files left: %v", m)
	}
	ck.t = t0.Add(10 * time.Minute)
	c2, err := New(dir, ck.now, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := c2.Snapshot(t.Context(), "24h", nil, 0)
	if r.Totals.Questions != 1 || r.Totals.TokensOut != 6 || r.Totals.LoginsOK != 1 || r.Top.Tools[0].Name != "get_resource" || !r.Persisted {
		t.Fatalf("%+v", r.Totals)
	}
	// nothing changed: no rewrite
	before, _ := os.Stat(filepath.Join(dir, FileName))
	if err := c2.Flush(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(filepath.Join(dir, FileName))
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("rewritten without a change")
	}
}

func TestDamagedFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(dir, nil, nil)
	if err == nil || c == nil {
		t.Fatalf("want an error and a usable collector: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(dir, FileName+".bad")); serr != nil {
		t.Fatal("not moved aside")
	}
	c.Tool("ann", "x")
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
}

func TestStartLoop(t *testing.T) {
	dir := t.TempDir()
	c, _ := newC(t, dir, time.Now())
	c.Tool("ann", "x")
	c.Start(func() int { return 7 })
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil || !strings.Contains(string(b), `"s":7`) {
		t.Fatalf("%v %s", err, b)
	}
}

func TestCardinalityCaps(t *testing.T) {
	c, _ := newC(t, "", t0)
	for i := 0; i < MaxUsers+50; i++ {
		c.Turn(TurnRec{User: fmt.Sprintf("u%03d", i), Model: "p/m", Ask: true, In: 1, Outcome: OutDone})
	}
	for i := 0; i < MaxModels+10; i++ {
		c.Turn(TurnRec{User: "ann", Model: fmt.Sprintf("p/m%02d", i), Ask: true, In: 1, Outcome: OutDone})
	}
	for i := 0; i < MaxTools+10; i++ {
		c.Tool("ann", fmt.Sprintf("tool%02d", i))
	}
	c.mu.Lock()
	b := c.hours[hourOf(t0)]
	users, models, tools := map[string]bool{}, map[string]bool{}, len(b.Tools)
	for _, p := range b.Pairs {
		users[p.U], models[p.M] = true, true
	}
	n := len(b.Pairs)
	c.mu.Unlock()
	if !users[Other] || len(users) > MaxUsers+1 || len(models) > MaxModels+1 || tools > MaxTools+1 || n > MaxPairs+2 {
		t.Fatalf("users %d models %d tools %d pairs %d", len(users), len(models), tools, n)
	}
	r, _ := c.Snapshot(t.Context(), "24h", nil, 0)
	if r.Totals.Questions != int64(MaxUsers+50+MaxModels+10) {
		t.Fatalf("lost questions: %d", r.Totals.Questions)
	}
}

func TestPairCap(t *testing.T) {
	var b Bucket
	for i := 0; i < MaxPairs*3; i++ {
		p := b.pair(fmt.Sprintf("u%d", i), fmt.Sprintf("m%d", i))
		p.Q++
	}
	if len(b.Pairs) > MaxPairs+2 {
		t.Fatalf("pairs %d", len(b.Pairs))
	}
	var q int64
	for _, p := range b.Pairs {
		q += p.Q
	}
	if q != int64(MaxPairs*3) {
		t.Fatalf("lost %d", q)
	}
}

func TestNamesAreBounded(t *testing.T) {
	c, _ := newC(t, "", t0)
	c.Tool("ann", strings.Repeat("x", 500)+"\x00\n")
	c.Turn(TurnRec{User: "a\nb", Model: "\xff", Outcome: OutDone})
	raw, _ := json.Marshal(c.hours)
	if strings.ContainsAny(string(raw), "\n\x00") || len(raw) > 2000 {
		t.Fatalf("%s", raw)
	}
}

func TestQuantile(t *testing.T) {
	h := make([]int, nDur)
	if quantile(h, .5) != 0 {
		t.Fatal("empty")
	}
	h[durIndex(900)] = 10 // 500..1000
	if p := quantile(h, .5); p <= 500 || p > 1000 {
		t.Fatalf("p50 %d", p)
	}
	h[nDur-1] = 100
	if p := quantile(h, .95); p != durBounds[len(durBounds)-1] {
		t.Fatalf("overflow %d", p)
	}
}
