package stats

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// The days of a "day" step are the reader's: an event at 01:30 in Ho Chi Minh
// City (18:30 UTC the day before) counts on the local day.
func TestSnapshotInLocalDays(t *testing.T) {
	hcm := mustLoc(t, "Asia/Ho_Chi_Minh")
	ck := &clock{t: time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)} // 10:00 on the 17th there
	c := shared(store.NewMemoryBackend(), ck)
	at := func(ts time.Time, user string) {
		ck.t = ts
		c.Security(SecForbidden, user, badIP)
	}
	at(time.Date(2026, 12, 16, 16, 0, 0, 0, time.UTC), "ann")  // 23:00 on the 16th there
	at(time.Date(2026, 12, 16, 18, 30, 0, 0, time.UTC), "bob") // 01:30 on the 17th there
	ck.t = time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)

	for _, written := range []bool{false, true} {
		if written {
			flush(t, c)
		}
		utc, err := c.Snapshot(t.Context(), "7d", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := utc.Security.Points[5].Kinds[SecForbidden]; got != 2 {
			t.Fatalf("written=%v: UTC day of the 16th: %d, want 2", written, got)
		}
		loc, err := c.SnapshotIn(t.Context(), "7d", hcm, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		last, before := loc.Security.Points[6], loc.Security.Points[5]
		if last.Kinds[SecForbidden] != 1 || before.Kinds[SecForbidden] != 1 {
			t.Fatalf("written=%v: local days: %v %v", written, before, last)
		}
		wantFrom := time.Date(2026, 12, 11, 0, 0, 0, 0, hcm).Unix()
		wantTo := time.Date(2026, 12, 18, 0, 0, 0, 0, hcm).Unix()
		if loc.From != wantFrom || loc.To != wantTo || last.T != time.Date(2026, 12, 17, 0, 0, 0, 0, hcm).Unix() {
			t.Fatalf("window %d..%d (last %d), want %d..%d", loc.From, loc.To, last.T, wantFrom, wantTo)
		}
		if loc.Security.Total != 2 || len(loc.Security.Users) != 2 {
			t.Fatalf("totals: %+v", loc.Security)
		}
	}
	// The hours of 24h stay UTC hours.
	h, _ := c.SnapshotIn(t.Context(), "24h", hcm, nil, 0)
	if h.Step != "hour" || h.To != time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC).Unix() {
		t.Fatalf("24h: %s %d", h.Step, h.To)
	}
}

// An old day is held as a UTC day: it goes to the local day of its middle.
func TestSnapshotInOldUTCDay(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	ck := &clock{t: time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)}
	c := shared(store.NewMemoryBackend(), ck)
	day := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC).Unix()
	c.mu.Lock()
	b := bucketOf(c.days, day)
	inc(&b.Sec, SecCSRF, 3)
	c.mu.Unlock()
	r, err := c.SnapshotIn(t.Context(), "7d", ny, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range r.Security.Points {
		if p.Kinds[SecCSRF] == 0 {
			continue
		}
		if p.T != time.Date(2026, 12, 12, 0, 0, 0, 0, ny).Unix() {
			t.Fatalf("the UTC day of the 12th went to %s", time.Unix(p.T, 0).In(ny))
		}
		return
	}
	t.Fatalf("not counted: %+v", r.Security.Points)
}

// A day of a time change is 25 (or 23) hours long.
func TestPointStartsDST(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	got := pointStarts(3, 24*time.Hour, time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC), ny)
	want := []time.Time{
		time.Date(2026, 10, 31, 4, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 2, 5, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 3, 5, 0, 0, 0, time.UTC),
	}
	for i, w := range want {
		if got[i] != w.Unix() {
			t.Fatalf("%d: %s, want %s", i, time.Unix(got[i], 0).UTC(), w)
		}
	}
	// nil and UTC cut at UTC midnight, as Snapshot always did.
	now := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	if s := RangeStartIn("7d", now, nil); !s.Equal(time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)) || !s.Equal(RangeStart("7d", now)) {
		t.Fatalf("UTC start %s", s)
	}
	if s := RangeStartIn("7d", now, mustLoc(t, "Asia/Ho_Chi_Minh")); !s.Equal(time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)) {
		t.Fatalf("local start %s", s)
	}
}

func TestParseLocation(t *testing.T) {
	if l, err := ParseLocation(""); err != nil || l != time.UTC {
		t.Fatalf("empty: %v %v", l, err)
	}
	if l, err := ParseLocation("Asia/Ho_Chi_Minh"); err != nil || l.String() != "Asia/Ho_Chi_Minh" {
		t.Fatalf("hcm: %v %v", l, err)
	}
	for _, bad := range []string{"Local", "local", "/etc/localtime", "../../etc/passwd", "Asia/../UTC", `Asia\Tokyo`, " UTC", "Nowhere/Town", "UTC\n", strings.Repeat("A", 65)} {
		if _, err := ParseLocation(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

type lines struct {
	mu sync.Mutex
	ev []audit.Event
}

func (l *lines) Record(e audit.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ev = append(l.ev, e)
}

// A security event without an audit line of its own gets one, counted once,
// and a flood fills the log only so far.
// The object is only in the line, and neither the start of a write nor a read is
// counted, refused or not.
func TestSecurityLineNamesTheObject(t *testing.T) {
	c := shared(store.NewMemoryBackend(), testClock())
	log := &lines{}
	c.SetSecurityLog(log)
	c.SecurityAt(SecForbidden, "eve", badIP, "lab", Target{Resource: "v1/secrets", Namespace: "shop", Name: "db"})
	if len(log.ev) != 1 || log.ev[0].Resource != "v1/secrets" || log.ev[0].Namespace != "shop" || log.ev[0].Name != "db" {
		t.Fatalf("%+v", log.ev)
	}
	c.Record(audit.Event{User: "ann", Action: audit.WriteStart, Outcome: audit.Started})
	c.Record(audit.Event{User: "ann", Action: audit.ObjectRead, Outcome: audit.Denied})
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.hourLocked()
	if len(b.Actions) != 0 || b.Refused["forbidden"] != 0 {
		t.Fatalf("%+v %+v", b.Actions, b.Refused)
	}
}

func TestSecurityLog(t *testing.T) {
	ck := testClock()
	c := shared(store.NewMemoryBackend(), ck)
	log := &lines{}
	c.SetSecurityLog(log)
	c.SecurityIn(SecForbidden, "eve", badIP, "lab")
	c.Security(SecCSRF, "", badIP)
	c.Security("nonsense", "eve", badIP) // not a kind: neither counted nor written
	if len(log.ev) != 2 {
		t.Fatalf("lines: %+v", log.ev)
	}
	e := log.ev[0]
	if e.Action != audit.SecurityEvent || e.User != "eve" || e.SourceIP.String() != badIP || e.Detail != "kind=forbidden cluster=lab" || e.Outcome != audit.Denied || !e.Time.Equal(ck.t) {
		t.Fatalf("line: %+v", e)
	}
	if audit.EntryCluster(audit.Entry{Detail: e.Detail}) != "lab" {
		t.Fatal("a cluster admin would not see the line of its cluster")
	}
	if log.ev[1].Detail != "kind=csrf" || log.ev[1].User != "" {
		t.Fatalf("csrf line: %+v", log.ev[1])
	}
	// The line, should it come back through the collector, is not counted again.
	c.Record(e)
	if k := kinds(security(t, c, "24h")); k[SecForbidden] != 1 || k[SecCSRF] != 1 {
		t.Fatalf("kinds: %v", k)
	}

	log.ev = nil
	for range SecLinesPerMinute + 5 {
		c.Security(SecSession, "mal", badIP)
	}
	if len(log.ev) != SecLinesPerMinute {
		t.Fatalf("a flood wrote %d lines", len(log.ev))
	}
	if k := kinds(security(t, c, "24h")); k[SecSession] != SecLinesPerMinute+5 {
		t.Fatalf("a flood is counted in full: %v", k)
	}
	ck.t = ck.t.Add(time.Minute)
	c.Security(SecSession, "mal", badIP)
	if len(log.ev) != SecLinesPerMinute+1 {
		t.Fatal("the next minute writes again")
	}
}
