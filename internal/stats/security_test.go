package stats

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

const badIP = "203.0.113.9"

// alerts collects what a collector reports.
func alerts(c *Collector) *[]Alert {
	out := &[]Alert{}
	c.SetAlert(func(a Alert) { *out = append(*out, a) })
	return out
}

func ev(a audit.Action, o audit.Outcome, user, detail string) audit.Event {
	return audit.Event{User: user, SourceIP: netip.MustParseAddr(badIP), Action: a, Outcome: o, Detail: detail}
}

func security(t *testing.T, c *Collector, rng string) SecurityStats {
	t.Helper()
	r, err := c.Snapshot(t.Context(), rng, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r.Security
}

func kinds(s SecurityStats) map[string]int {
	m := map[string]int{}
	for _, k := range s.Kinds {
		m[k.Name] = k.Count
	}
	return m
}

func flush(t *testing.T, c *Collector) {
	t.Helper()
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
}

func testClock() *clock { return &clock{t: time.Date(2026, 12, 7, 10, 1, 0, 0, time.UTC)} }

func TestSecurityFromAuditEvents(t *testing.T) {
	ck := testClock()
	c := shared(store.NewMemoryBackend(), ck)
	for _, e := range []audit.Event{
		ev(audit.Login, audit.Failure, "ann", ""),
		ev(audit.Login, audit.Success, "ann", ""),
		ev(audit.Login, audit.Denied, "ann", ""), // a group not allowed is not guessing
		ev(audit.PasswordChange, audit.Failure, "ann", ""),
		ev(audit.TOTPVerify, audit.Failure, "ann", ""),
		ev(audit.RecoveryCode, audit.Failure, "ann", ""),
		ev(audit.StepUp, audit.Denied, "ann", "reason=too_many_failures"),
		ev(audit.WebAuthnLogin, audit.Failure, "ann", ""),
		ev(audit.Lockout, audit.Denied, "ann", "scope=pair wait=5s"),
		ev(audit.LoginRefused, audit.Denied, "", "action=login reason=locked scope=pair wait=5s"),
		ev(audit.LoginRefused, audit.Denied, "", "action=login reason=busy"),
		{Action: audit.LoginRefused, Outcome: audit.Denied, Detail: "suppressed=7"},
		ev(audit.ProtectedNamespaceDenied, audit.Denied, "ann", ""),
		ev(audit.FeatureDenied, audit.Denied, "ann", ""),
		ev(audit.AIBlocked, audit.Denied, "ann", "category=jailbreak"),
		ev(audit.AILeakBlocked, audit.Denied, "ann", ""),
		ev(audit.AIPolicyRefused, audit.Denied, "ann", ""),
		// A step-up asked for is not an attack.
		ev(audit.ObjectDelete, audit.Denied, "ann", ""),
	} {
		c.Record(e)
	}
	c.Security(SecCSRF, "", badIP)
	c.Security(SecForbidden, "ann", "")
	c.Security("made_up", "ann", badIP)
	c.Security(SecAIMisuse, "ann", badIP) // only from audit events
	s := security(t, c, "24h")
	want := map[string]int{
		SecFailedLogin: 2, SecFailed2FA: 3, SecLockout: 9, SecProtected: 1, SecFeature: 1,
		SecAIMisuse: 3, SecCSRF: 1, SecForbidden: 1,
	}
	if got := kinds(s); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("kinds %v, want %v", got, want)
	}
	if s.Total != 21 || s.Flagged || len(s.Points) != 24 {
		t.Fatalf("%+v", s)
	}
	if len(s.IPs) != 1 || s.IPs[0].Name != badIP || s.IPs[0].Flagged {
		t.Fatalf("ips %+v", s.IPs)
	}
	if len(s.Users) != 1 || s.Users[0].Name != "ann" {
		t.Fatalf("users %+v", s.Users)
	}
}

// A cluster admin's numbers come from the audit log and hold no security events.
func TestSecurityNotCountedFromEntries(t *testing.T) {
	now := testClock().now()
	r, err := FromEntries([]audit.Entry{{Time: now.Format(time.RFC3339Nano), User: "ann", Action: "protected_namespace_denied", Outcome: "denied"}}, "24h", now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Security.Total != 0 || r.Security.IPs == nil || r.Totals.Refused != 1 {
		t.Fatalf("%+v %d", r.Security, r.Totals.Refused)
	}
}

func TestSecurityJSONShape(t *testing.T) {
	c := shared(store.NewMemoryBackend(), testClock())
	empty, err := json.Marshal(security(t, c, "7d"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"total":0`, `"flagged":false`, `"kinds":[]`, `"ips":[]`, `"users":[]`, `"points":[{"t":`} {
		if !strings.Contains(string(empty), want) {
			t.Errorf("empty: %s lacks %s", empty, want)
		}
	}
	c.Security(SecOrigin, "ann", badIP)
	r, err := c.Snapshot(t.Context(), "24h", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"security":{"total":1,"flagged":false`, `"kinds":{"bad_origin":1}`, `"kinds":[{"name":"bad_origin","count":1}]`,
		`"ips":[{"name":"203.0.113.9","count":1,"flagged":false}]`, `"users":[{"name":"ann","count":1,"flagged":false}]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s lacks %s", b, want)
		}
	}
}

func TestSecurityThresholds(t *testing.T) {
	ck := testClock()
	c := shared(store.NewMemoryBackend(), ck)
	got := alerts(c)
	fail := func(n int) {
		for range n {
			c.Record(ev(audit.Login, audit.Failure, "", ""))
		}
	}
	fail(GuessThreshold - 1)
	flush(t, c)
	if len(*got) != 0 || security(t, c, "24h").Flagged {
		t.Fatalf("below the threshold: %+v", *got)
	}
	ck.t = ck.t.Add(9 * time.Minute)
	fail(1)
	flush(t, c)
	want := Alert{Signal: SignalGuessing, IP: badIP, Count: GuessThreshold, Window: SecWindow}
	if len(*got) != 1 || (*got)[0] != want {
		t.Fatalf("alerts %+v", *got)
	}
	// Once per window.
	fail(40)
	flush(t, c)
	if len(*got) != 1 {
		t.Fatalf("alerted again: %+v", *got)
	}
	s := security(t, c, "24h")
	if !s.Flagged || !s.IPs[0].Flagged {
		t.Fatalf("%+v", s)
	}
	ck.t = ck.t.Add(SecWindow)
	fail(GuessThreshold)
	flush(t, c)
	if len(*got) != 2 {
		t.Fatalf("a new window: %+v", *got)
	}
}

// Failures spread over more than the window cross nothing.
func TestSecurityWindowSlides(t *testing.T) {
	ck := testClock()
	c := shared(store.NewMemoryBackend(), ck)
	got := alerts(c)
	for range GuessThreshold * 2 {
		c.Record(ev(audit.Login, audit.Failure, "", ""))
		ck.t = ck.t.Add(time.Minute)
		flush(t, c)
	}
	if len(*got) != 0 {
		t.Fatalf("%+v", *got)
	}
}

func TestSecurityUserAndProbeThresholds(t *testing.T) {
	c := shared(store.NewMemoryBackend(), testClock())
	got := alerts(c)
	for range OverThreshold {
		c.Security(SecForbidden, "ann", "")
	}
	for range ProbeThreshold {
		c.Security(SecBadBody, "bob", badIP) // abnormal: the address only
	}
	flush(t, c)
	if len(*got) != 2 {
		t.Fatalf("%+v", *got)
	}
	by := map[string]Alert{}
	for _, a := range *got {
		by[a.Signal] = a
	}
	if by[SignalOverreach].User != "ann" || by[SignalProbing].IP != badIP {
		t.Fatalf("%+v", *got)
	}
	s := security(t, c, "24h")
	if s.Users[0] != (SecRow{Name: "ann", Count: OverThreshold, Flagged: true}) || s.Users[1].Flagged {
		t.Fatalf("flagged first: %+v", s.Users)
	}
}

func TestMassDestructiveBurst(t *testing.T) {
	ck := testClock()
	c := shared(store.NewMemoryBackend(), ck)
	got := alerts(c)
	del := func(n int) {
		for range n {
			c.Record(ev(audit.ObjectDelete, audit.Success, "ann", ""))
		}
	}
	del(DestructThreshold - 4)
	c.Record(ev(audit.HelmUninstall, audit.Success, "ann", ""))
	c.Record(ev(audit.ObjectScale, audit.Success, "ann", "replicas=0 kind=Deployment"))
	c.Record(ev(audit.ObjectScale, audit.Success, "ann", "kind=Deployment")) // not to zero
	c.Record(ev(audit.ObjectDelete, audit.Failure, "ann", ""))               // did nothing
	c.Record(ev(audit.ObjectDelete, audit.Denied, "ann", ""))
	flush(t, c)
	if len(*got) != 0 {
		t.Fatalf("nine: %+v", *got)
	}
	ck.t = ck.t.Add(4 * time.Minute)
	del(2)
	flush(t, c)
	if len(*got) != 1 || (*got)[0] != (Alert{Signal: SignalDestructive, User: "ann", IP: badIP, Count: 10, Window: DestructWindow}) {
		t.Fatalf("%+v", *got)
	}
	del(30) // the same burst
	flush(t, c)
	s := security(t, c, "24h")
	if len(*got) != 1 || kinds(s)[SecMassDestructive] != 1 || !s.Flagged || !s.Users[0].Flagged {
		t.Fatalf("one event per burst: %+v %+v", *got, s)
	}
	ck.t = ck.t.Add(DestructWindow + time.Minute)
	del(DestructThreshold)
	flush(t, c)
	if len(*got) != 2 || kinds(security(t, c, "24h"))[SecMassDestructive] != 2 {
		t.Fatalf("the next burst: %+v", *got)
	}
}

// Two replicas share one document: their counts add up, the threshold counts
// what both saw, and only one of them reports it.
func TestSecurityAcrossReplicas(t *testing.T) {
	ck := testClock()
	b := store.NewMemoryBackend()
	one, two := shared(b, ck), shared(b, ck)
	a1, a2 := alerts(one), alerts(two)
	for range GuessThreshold / 2 {
		one.Record(ev(audit.Login, audit.Failure, "ann", ""))
		two.Record(ev(audit.Login, audit.Failure, "ann", ""))
	}
	for range DestructThreshold / 2 {
		one.Record(ev(audit.ObjectDelete, audit.Success, "bob", ""))
		two.Record(ev(audit.ObjectDelete, audit.Success, "bob", ""))
	}
	flush(t, one)
	if len(*a1) != 0 {
		t.Fatalf("half: %+v", *a1)
	}
	flush(t, two)
	if len(*a2) != 2 {
		t.Fatalf("both halves: %+v", *a2)
	}
	one.Record(ev(audit.Login, audit.Failure, "ann", ""))
	flush(t, one)
	if len(*a1) != 0 {
		t.Fatalf("reported twice: %+v", *a1)
	}
	ck.t = ck.t.Add(readFresh)
	for _, c := range []*Collector{one, two} {
		s := security(t, c, "7d")
		if kinds(s)[SecFailedLogin] != GuessThreshold+1 || kinds(s)[SecMassDestructive] != 1 || !s.Flagged {
			t.Fatalf("%+v", s)
		}
	}
}

// A write that fails keeps the counts, and the alert comes with the one that works.
func TestSecurityAlertAfterTheStoreIsBack(t *testing.T) {
	ck := testClock()
	f := &flaky{Backend: store.NewMemoryBackend()}
	c := shared(f, ck)
	got := alerts(c)
	f.set(true, 0)
	for range GuessThreshold {
		c.Record(ev(audit.Login, audit.Failure, "", ""))
	}
	if err := c.Flush(); err == nil || len(*got) != 0 {
		t.Fatalf("%v %+v", err, *got)
	}
	ck.t = ck.t.Add(time.Hour)
	f.set(false, 0)
	flush(t, c)
	if len(*got) != 1 {
		t.Fatalf("%+v", *got)
	}
}

func TestSecurityBounds(t *testing.T) {
	ck := testClock()
	c := shared(store.NewMemoryBackend(), ck)
	for i := range maxSecSubjects + 100 {
		c.Security(SecOrigin, fmt.Sprintf("user%d", i), fmt.Sprintf("ip%d", i))
	}
	if len(c.sec) != maxSecSubjects {
		t.Fatalf("subjects %d", len(c.sec))
	}
	flush(t, c)
	d := stored(t, c.b)
	if len(d.SecRecent) > maxSecSubjects {
		t.Fatalf("recent %d", len(d.SecRecent))
	}
	h := d.Hours[0]
	if len(h.SecIPs) != MaxSecNames+1 || len(h.SecUsers) != MaxSecNames+1 || h.SecIPs[Other] != maxSecSubjects+100-MaxSecNames {
		t.Fatalf("%d %d %d", len(h.SecIPs), len(h.SecUsers), h.SecIPs[Other])
	}
	s := security(t, c, "24h")
	if len(s.IPs) != topSec || s.Total != maxSecSubjects+100 {
		t.Fatalf("%d %d", len(s.IPs), s.Total)
	}
	// The recent counts are dropped once no window holds them; the hours stay,
	// rolled up into days later, still bounded.
	ck.t = ck.t.Add(time.Hour)
	c.Security(SecOrigin, "late", "ip-late")
	flush(t, c)
	if d = stored(t, c.b); len(d.SecRecent) != 1 || d.SecMarked != nil {
		t.Fatalf("pruned: %d %v", len(d.SecRecent), d.SecMarked)
	}
	ck.t = ck.t.Add(HourlyKeep + 24*time.Hour)
	c.Security(SecOrigin, "later", "ip-later")
	flush(t, c)
	if d = stored(t, c.b); len(d.Days) != 1 || len(d.Days[0].SecIPs) > MaxSecNames+1 {
		t.Fatalf("days: %+v", d.Days)
	}
}

// A flagged name shows even when its count was folded into "other".
func TestSecurityFlaggedFoldedName(t *testing.T) {
	rows := secRows(map[string]int{Other: 40, "a": 100}, map[string]int{"folded": 25})
	if len(rows) != 3 || rows[0] != (SecRow{Name: "folded", Count: 25, Flagged: true}) || rows[2].Name != Other {
		t.Fatalf("%+v", rows)
	}
}

func TestSecurityPerCluster(t *testing.T) {
	ck := testClock()
	c := shared(store.NewMemoryBackend(), ck)
	got := alerts(c)
	// Below threshold on each cluster separately: should not combine across clusters.
	for range OverThreshold - 1 {
		c.SecurityIn(SecForbidden, "ann", "", "prod")
		c.SecurityIn(SecForbidden, "ann", "", "staging")
	}
	flush(t, c)
	if len(*got) != 0 {
		t.Fatalf("combined across clusters: %+v", *got)
	}
	// One more on prod crosses prod's threshold only.
	c.SecurityIn(SecForbidden, "ann", "", "prod")
	flush(t, c)
	if len(*got) != 1 || (*got)[0].Signal != SignalOverreach || (*got)[0].Cluster != "prod" || (*got)[0].User != "ann" {
		t.Fatalf("prod alert: %+v", *got)
	}
	// Audit events carrying cluster=<id> or Resource=="clusters" scope to that cluster.
	for range DestructThreshold {
		c.Record(ev(audit.ObjectDelete, audit.Success, "bob", "cluster=staging"))
	}
	for range OverThreshold {
		e := ev(audit.ProtectedNamespaceDenied, audit.Denied, "carol", "")
		e.Resource = "clusters"
		e.Name = "eu"
		c.Record(e)
	}
	flush(t, c)
	if len(*got) != 3 {
		t.Fatalf("got %d alerts: %+v", len(*got), *got)
	}
	bySig := map[string]Alert{}
	for _, a := range *got {
		bySig[a.Signal+":"+a.Cluster] = a
	}
	if bySig[SignalDestructive+":staging"].User != "bob" || bySig[SignalOverreach+":eu"].User != "carol" {
		t.Fatalf("unexpected cluster alerts: %+v", *got)
	}
}
