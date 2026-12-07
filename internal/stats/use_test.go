package stats

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// h0 is the start of an hour, so that offsets in seconds are easy to read.
var h0 = t0.Truncate(time.Hour).Unix()

func sp(from, to int64) span { return span{h0 + from, h0 + to} }

func TestActiveGapAndSessions(t *testing.T) {
	c, ck := newC(t, "", t0)
	c.Active("ann")
	ck.t = ck.t.Add(2 * time.Minute)
	c.Active("ann")
	ck.t = ck.t.Add(5 * time.Minute) // exactly UseGap: still one stretch
	c.Active("ann")
	if got := c.use["ann"]; len(got) != 1 || got[0][1]-got[0][0] != 420 {
		t.Fatalf("one stretch of 7 minutes expected: %v", got)
	}
	ck.t = ck.t.Add(5*time.Minute + time.Second) // just over: a new session
	c.Active("ann")
	if got := c.use["ann"]; len(got) != 2 || got[1][0] != got[1][1] {
		t.Fatalf("a second stretch expected: %v", got)
	}
	// A second tab of the same user, or an earlier clock reading, adds nothing.
	c.Active("ann")
	if len(c.use["ann"]) != 2 {
		t.Fatalf("%v", c.use["ann"])
	}
	var nilC *Collector
	nilC.Active("x")
}

func TestActiveCaps(t *testing.T) {
	c, ck := newC(t, "", t0)
	for i := range maxUseUsers + 5 {
		c.Active(fmt.Sprintf("u%d", i))
	}
	if len(c.use) != maxUseUsers {
		t.Fatalf("users held: %d", len(c.use))
	}
	c.Active("u0") // a known user still counts
	for range maxSpans + 10 {
		ck.t = ck.t.Add(time.Hour)
		c.Active("u1")
	}
	if n := len(c.use["u1"]); n != maxSpans {
		t.Fatalf("stretches of one user: %d", n)
	}
	c2, _ := newC(t, "", t0)
	c2.Active("a\x00b")
	if _, ok := c2.use["ab"]; !ok || len(c2.use) != 1 {
		t.Fatalf("name not cleaned: %v", c2.use)
	}
}

func TestUnion(t *testing.T) {
	a := []span{sp(0, 100), sp(1000, 1100)}
	b := []span{sp(50, 200), sp(500, 600), sp(1100, 1200)}
	got := union(a, b)
	want := []span{sp(0, 600), sp(1000, 1200)} // 200 to 500 is exactly UseGap
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	// 200 and 501 are further apart than the gap: they do not join.
	if got := union([]span{sp(0, 200)}, []span{sp(501, 600)}); len(got) != 2 {
		t.Fatalf("%v", got)
	}
	if a[0] != sp(0, 100) || len(a) != 2 {
		t.Fatal("union changed its input")
	}
}

// total adds up what account put into the hours.
func total(hours map[int64]*Bucket, name string) Use {
	var u Use
	for _, b := range hours {
		v := b.Use[name]
		u.S, u.N = u.S+v.S, u.N+v.N
	}
	return u
}

func ident(s string) string { return s }

func TestAccountNoDoubleCount(t *testing.T) {
	// Two replicas saw overlapping parts of the same use.
	a := map[string][]span{"ann": {sp(0, 600)}}
	b := map[string][]span{"ann": {sp(300, 900)}}
	for _, order := range [][]map[string][]span{{a, b}, {b, a}, {a, b, a, b}} {
		recent, hours := map[string][]span{}, map[int64]*Bucket{}
		for _, m := range order {
			account(recent, m, hours, ident)
		}
		if got := total(hours, "ann"); got != (Use{S: 900, N: 1}) {
			t.Fatalf("%v: %+v", order, got)
		}
	}
}

func TestAccountHourBoundary(t *testing.T) {
	recent, hours := map[string][]span{}, map[int64]*Bucket{}
	// 10:58 to 11:02 crosses the hour; the session starts in the first.
	account(recent, map[string][]span{"ann": {sp(58*60, 62*60)}}, hours, ident)
	if len(hours) != 2 {
		t.Fatalf("hours: %d", len(hours))
	}
	if u := hours[h0].Use["ann"]; u != (Use{S: 120, N: 1}) {
		t.Fatalf("first hour: %+v", u)
	}
	if u := hours[h0+3600].Use["ann"]; u != (Use{S: 120}) {
		t.Fatalf("second hour: %+v", u)
	}
}

func TestAccountSessionsMerge(t *testing.T) {
	recent, hours := map[string][]span{}, map[int64]*Bucket{}
	account(recent, map[string][]span{"ann": {sp(0, 60)}}, hours, ident)
	account(recent, map[string][]span{"ann": {sp(1000, 1060)}}, hours, ident)
	if got := total(hours, "ann"); got != (Use{S: 120, N: 2}) {
		t.Fatalf("two sessions: %+v", got)
	}
	// Activity in between joins them: 60..1000 is filled (gaps of 300 at most).
	account(recent, map[string][]span{"ann": {sp(300, 330), sp(600, 700)}}, hours, ident)
	if got := total(hours, "ann"); got != (Use{S: 1060, N: 1}) {
		t.Fatalf("one session: %+v", got)
	}
	if !slices.Equal(recent["ann"], []span{sp(0, 1060)}) {
		t.Fatalf("%v", recent["ann"])
	}
	// What is known again adds nothing.
	account(recent, map[string][]span{"ann": {sp(10, 50)}}, hours, ident)
	if got := total(hours, "ann"); got != (Use{S: 1060, N: 1}) {
		t.Fatalf("again: %+v", got)
	}
	// A stretch that starts earlier moves the session.
	account(recent, map[string][]span{"ann": {sp(-200, -100)}}, hours, ident)
	if got := total(hours, "ann"); got != (Use{S: 1260, N: 1}) {
		t.Fatalf("earlier: %+v", got)
	}
}

func TestAccountMapsNames(t *testing.T) {
	recent, hours := map[string][]span{}, map[int64]*Bucket{}
	add := map[string][]span{"ann": {sp(0, 60)}, "bob": {sp(0, 60)}}
	account(recent, add, hours, func(string) string { return Other })
	if got := total(hours, Other); got != (Use{S: 120, N: 2}) {
		t.Fatalf("%+v", got)
	}
	if len(recent) != 2 {
		t.Fatalf("recent keeps the real names: %v", recent)
	}
}

func TestPruneRecent(t *testing.T) {
	now := time.Unix(h0+10*3600, 0)
	recent := map[string][]span{
		"old": {sp(0, 100)},
		"new": {{now.Unix() - 600, now.Unix() - 300}},
		"mix": {sp(0, 100), {now.Unix() - 10, now.Unix()}},
	}
	pruneRecent(recent, now)
	if _, ok := recent["old"]; ok || len(recent["new"]) != 1 || len(recent["mix"]) != 1 {
		t.Fatalf("%v", recent)
	}
}

func bucketUse(t int64, m map[string]Use) *Bucket { return &Bucket{T: t, Use: m} }

func TestUseStats(t *testing.T) {
	day := dayOf(h0)
	pts := []*Bucket{
		bucketUse(day, map[string]Use{"ann": {S: 3600, N: 2}, "bob": {S: 600, N: 1}}),
		bucketUse(day+86400, map[string]Use{"ann": {S: 1800, N: 1}}),
		bucketUse(day+2*86400, map[string]Use{"bob": {S: 0, N: -1}, "cat": {S: 0, N: 1}}),
	}
	s := useStats(pts)
	if s.ActiveUsers != 2 || s.Seconds != 6000 || s.AvgPerUser != 3000 {
		t.Fatalf("%+v", s)
	}
	// ann 2 days + bob 1 day = 3 user-days for 6000 s.
	if s.AvgPerDay != 2000 {
		t.Fatalf("per day: %+v", s)
	}
	if len(s.Users) != 2 || s.Users[0].Name != "ann" {
		t.Fatalf("%+v", s.Users)
	}
	a, b := s.Users[0], s.Users[1]
	if a.Seconds != 5400 || a.Sessions != 3 || a.Days != 2 || a.PerSession != 1800 || a.PerDay != 2700 {
		t.Fatalf("ann: %+v", a)
	}
	// Bob's session count went to zero by a take-back: at least one remains.
	if b.Sessions != 1 || b.PerSession != 600 {
		t.Fatalf("bob: %+v", b)
	}
	if empty := useStats(nil); empty.AvgPerUser != 0 || empty.Users == nil || len(empty.Users) != 0 {
		t.Fatalf("%+v", empty)
	}
}

func TestUseStatsOtherAndTop(t *testing.T) {
	m := map[string]Use{Other: {S: 99999, N: 5}}
	for i := range 15 {
		m[fmt.Sprintf("u%02d", i)] = Use{S: int64(100 + i), N: 1}
	}
	s := useStats([]*Bucket{bucketUse(dayOf(h0), m)})
	if len(s.Users) != topUse {
		t.Fatalf("%d rows", len(s.Users))
	}
	if last := s.Users[len(s.Users)-1]; last.Name != Other {
		t.Fatalf("other is not last: %+v", s.Users)
	}
	if s.Users[0].Name != "u14" {
		t.Fatalf("not sorted by time: %+v", s.Users[0])
	}
	// "other" is not a user: it stays out of the averages.
	if s.ActiveUsers != 15 {
		t.Fatalf("%+v", s)
	}
}

func TestUseJSONCompatible(t *testing.T) {
	old := `{"version":1,"since":5,"hours":[{"t":3600,"s":2,"lok":1}],"days":[{"t":0,"p":[{"u":"ann","m":"p/m","q":1}]}]}`
	d, err := decode([]byte(old))
	if err != nil {
		t.Fatal(err)
	}
	if d.Hours[0].Use != nil || d.Recent != nil || d.Days[0].Pairs[0].U != "ann" {
		t.Fatalf("%+v", d)
	}
	raw, _ := json.Marshal(d)
	if got := string(raw); got != `{"version":1,"since":5,"hours":[{"t":3600,"lok":1,"s":2}],"days":[{"t":0,"p":[{"u":"ann","m":"p/m","q":1}]}]}` {
		t.Fatalf("an old document gained fields: %s", got)
	}
	d.Hours[0].Use = map[string]Use{"ann": {S: 60, N: 1}}
	d.Recent = map[string][]span{"ann": {{10, 70}}}
	raw, _ = json.Marshal(d)
	back, err := decode(raw)
	if err != nil || back.Hours[0].Use["ann"] != (Use{S: 60, N: 1}) || !slices.Equal(back.Recent["ann"], []span{{10, 70}}) {
		t.Fatalf("%v %+v", err, back)
	}
}

func useOf(t *testing.T, c *Collector, rng string) UseStats {
	t.Helper()
	r, err := c.Snapshot(t.Context(), rng, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r.Use
}

func TestUseTwoWritersAndQuery(t *testing.T) {
	b, ck := store.NewMemoryBackend(), &clock{t0}
	a, z := shared(b, ck), shared(b, ck)
	// Both replicas see the same user over the same ten minutes, from 10:30.
	for i := range 11 {
		a.Active("ann")
		if i%2 == 0 {
			z.Active("ann")
		}
		z.Active("bob")
		ck.t = ck.t.Add(time.Minute)
	}
	// Not written yet: each process shows its own view.
	if u := useOf(t, a, "24h"); u.Seconds != 600 || u.ActiveUsers != 1 {
		t.Fatalf("a before: %+v", u)
	}
	for range 2 {
		if err := a.Flush(); err != nil {
			t.Fatal(err)
		}
		if err := z.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	ck.t = ck.t.Add(readFresh)
	for _, c := range []*Collector{a, z, shared(b, ck)} {
		u := useOf(t, c, "24h")
		// ann 600 s once, bob 600 s; each one session.
		if u.ActiveUsers != 2 || u.Seconds != 1200 || u.AvgPerUser != 600 {
			t.Fatalf("%+v", u)
		}
		for _, r := range u.Users {
			if r.Sessions != 1 || r.Seconds != 600 {
				t.Fatalf("%+v", r)
			}
		}
	}
	d := stored(t, b)
	if len(d.Recent["ann"]) != 1 || len(d.Recent["bob"]) != 1 {
		t.Fatalf("%v", d.Recent)
	}
}

func TestUseContinuesAcrossFlushes(t *testing.T) {
	b, ck := store.NewMemoryBackend(), &clock{t0}
	a, z := shared(b, ck), shared(b, ck)
	a.Active("ann")
	ck.t = ck.t.Add(2 * time.Minute)
	a.Active("ann")
	if err := a.Flush(); err != nil {
		t.Fatal(err)
	}
	// The next request lands on the other replica, then on the first again.
	ck.t = ck.t.Add(2 * time.Minute)
	z.Active("ann")
	ck.t = ck.t.Add(time.Minute)
	a.Active("ann")
	// A query before the flushes sees one stretch of five minutes.
	// a knows the stretch it wrote and its own newer one.
	if u := useOf(t, a, "24h"); u.Seconds != 300 || u.Users[0].Sessions != 1 {
		t.Fatalf("%+v", u)
	}
	for range 2 {
		if err := errJoin(a.Flush(), z.Flush()); err != nil {
			t.Fatal(err)
		}
	}
	ck.t = ck.t.Add(readFresh)
	u := useOf(t, shared(b, ck), "24h")
	if u.Seconds != 300 || u.Users[0].Sessions != 1 {
		t.Fatalf("%+v", u)
	}
}

func errJoin(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func TestUseUserCap(t *testing.T) {
	b, ck := store.NewMemoryBackend(), &clock{t0}
	c := shared(b, ck)
	for i := range MaxUsers + 3 {
		c.Active(fmt.Sprintf("u%03d", i))
	}
	ck.t = ck.t.Add(time.Minute)
	for i := range MaxUsers + 3 {
		c.Active(fmt.Sprintf("u%03d", i))
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	ck.t = ck.t.Add(readFresh)
	u := useOf(t, c, "24h")
	if u.ActiveUsers != MaxUsers || len(u.Users) != topUse || u.Users[len(u.Users)-1].Name != Other {
		t.Fatalf("%d users, %d rows, last %+v", u.ActiveUsers, len(u.Users), u.Users[len(u.Users)-1])
	}
	if o := u.Users[len(u.Users)-1]; o.Seconds != 180 {
		t.Fatalf("other: %+v", o)
	}
}

func TestUseSurvivesRestartInFile(t *testing.T) {
	dir := t.TempDir()
	c, ck := newC(t, dir, t0)
	c.Active("ann")
	ck.t = ck.t.Add(3 * time.Minute)
	c.Active("ann")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c2, ck2 := newC(t, dir, ck.t.Add(time.Minute))
	ck2.t = ck.t.Add(time.Minute)
	c2.Active("ann")
	if err := c2.Close(); err != nil {
		t.Fatal(err)
	}
	c3, _ := newC(t, dir, ck2.t.Add(readFresh))
	if u := useOf(t, c3, "7d"); u.Seconds != 240 || u.Users[0].Sessions != 1 {
		t.Fatalf("%+v", u)
	}
}
