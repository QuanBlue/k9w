package audit

import (
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestActionsIncludesRecoveryCodesRenew(t *testing.T) {
	all := Actions()
	for _, want := range []Action{RecoveryCodesRenew, TelegramNotices, TelegramNoticeTest} {
		if !slices.Contains(all, want.String()) {
			t.Fatalf("Actions() missing %q", want.String())
		}
	}
}

func TestNotBeforeHidesWhatIsOlderInFileAndRing(t *testing.T) {
	born := time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	f, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ring := NewRing(50, born)
	l := New(io.MultiWriter(f, ring))
	rec := func(at time.Time, name string) {
		l.Record(Event{Time: at, User: "alice", Action: SecretReveal, Resource: "v1/secrets", Name: name, Outcome: Success})
	}
	rec(born.Add(-time.Hour), "old")
	// A line written a little late must not end the reading.
	rec(born.Add(time.Second), "new-1")
	rec(born.Add(-time.Second), "late")
	rec(born.Add(2*time.Second), "new-2")
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	names := func(es []Entry) (out []string) {
		for _, e := range es {
			out = append(out, e.Name)
		}
		return out
	}
	q := Query{Account: "alice", NotBefore: born}
	es, more, err := Read(path, q)
	if err != nil || more || !slices.Equal(names(es), []string{"new-2", "new-1"}) {
		t.Fatalf("file: %v %v %v", names(es), more, err)
	}
	es, more = ring.Query(q)
	if more || !slices.Equal(names(es), []string{"new-2", "new-1"}) {
		t.Fatalf("ring: %v %v", names(es), more)
	}
}

func TestLoggerDoesNotWriteAgent(t *testing.T) {
	var b strings.Builder
	l := New(&b)
	l.Record(Event{User: "alice", Action: TOTPVerify, Outcome: Success, Detail: "device=new", Agent: "Chrome on Linux"})
	if strings.Contains(b.String(), "Chrome") || strings.Contains(b.String(), "agent") {
		t.Fatalf("audit line leaked Agent: %s", b.String())
	}
}

func TestQueryAccountAndRecreatedBoundary(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audit.jsonl")
	f, err := OpenFile(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := NewRing(100, ringT0)
	l := &Logger{w: Fanout(nil, f, r), now: time.Now}

	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	at := func(min int) time.Time { return base.Add(time.Duration(min) * time.Minute) }
	ip := netip.MustParseAddr("192.0.2.5")

	// First lifecycle of "alice" (must all be hidden after recreation).
	l.Record(Event{Time: at(1), User: "admin", SourceIP: ip, Action: UserAdd, Resource: "users", Name: "alice", Outcome: Success, Detail: "cluster=prod"})
	l.Record(Event{Time: at(2), User: "alice", SourceIP: ip, Action: Login, Outcome: Success})
	l.Record(Event{Time: at(3), User: "alice", SourceIP: ip, Action: SecretReveal, Resource: "v1/secrets", Namespace: "prod", Name: "db", Outcome: Success})
	l.Record(Event{Time: at(4), User: "admin", SourceIP: ip, Action: UserDelete, Resource: "users", Name: "alice", Outcome: Success})

	// Second lifecycle of "alice".
	l.Record(Event{Time: at(5), User: "admin", SourceIP: ip, Action: UserAdd, Resource: "users", Name: "alice", Outcome: Success, Detail: "cluster=dev"})
	// Unrelated events: another user, and a pod named "alice" (not Resource "users").
	l.Record(Event{Time: at(6), User: "bob", SourceIP: ip, Action: Login, Outcome: Success})
	l.Record(Event{Time: at(7), User: "bob", SourceIP: ip, Action: ObjectDelete, Resource: "v1/pods", Namespace: "default", Name: "alice", Outcome: Success})
	// Events belonging to the second "alice": own actions, admin actions on her,
	// a failed duplicate user_add (must NOT cut off earlier events of lifecycle 2),
	// and alice herself adding another user (must NOT cut off her own history).
	l.Record(Event{Time: at(8), User: "alice", SourceIP: ip, Action: Login, Outcome: Success})
	l.Record(Event{Time: at(9), User: "admin", SourceIP: ip, Action: UserAdd, Resource: "users", Name: "alice", Outcome: Failure})
	l.Record(Event{Time: at(10), User: "admin", SourceIP: ip, Action: UserGroups, Resource: "users", Name: "alice", Outcome: Success, Detail: "groups=k9w:editor"})
	l.Record(Event{Time: at(11), User: "alice", SourceIP: ip, Action: UserAdd, Resource: "users", Name: "charlie", Outcome: Success})
	l.Record(Event{Time: at(12), User: "alice", SourceIP: ip, Action: ObjectApply, Resource: "v1/configmaps", Namespace: "dev", Name: "cfg", Outcome: Success})

	// Helper verifying file Read and Ring.Query agree identically.
	both := func(q Query) ([]Entry, bool) {
		t.Helper()
		fGot, fMore, err := Read(p, q)
		if err != nil {
			t.Fatal(err)
		}
		rGot, rMore := r.Query(q)
		if fMore != rMore || fmt.Sprint(fGot) != fmt.Sprint(rGot) {
			t.Fatalf("mismatch for %+v:\n file: %v more=%v\n ring: %v more=%v", q, fGot, fMore, rGot, rMore)
		}
		return fGot, fMore
	}

	// Full query returns only lifecycle 2 events (at 12, 11, 10, 9, 8, 5), newest first.
	all, more := both(Query{Account: "alice"})
	if more {
		t.Fatal("expected more=false for full lifecycle 2")
	}
	wantTimes := []string{
		at(12).Format(time.RFC3339Nano),
		at(11).Format(time.RFC3339Nano),
		at(10).Format(time.RFC3339Nano),
		at(9).Format(time.RFC3339Nano),
		at(8).Format(time.RFC3339Nano),
		at(5).Format(time.RFC3339Nano),
	}
	if len(all) != len(wantTimes) {
		t.Fatalf("got %d events (%v), want %d", len(all), all, len(wantTimes))
	}
	for i, w := range wantTimes {
		if all[i].Time != w {
			t.Fatalf("event %d time=%s want %s", i, all[i].Time, w)
		}
	}

	// Paging across every page size (1, 2, 3, 6): must collect exact lifecycle 2
	// events, report more=false at the user_add boundary (even when page fills
	// limit exactly!), and NEVER leak lifecycle 1 events on a subsequent page.
	for _, pageSize := range []int{1, 2, 3, 6} {
		var collected []string
		var before time.Time
		for {
			page, m := both(Query{Account: "alice", Limit: pageSize, Before: before})
			for _, e := range page {
				collected = append(collected, e.Time)
			}
			if !m {
				break
			}
			bt, err := time.Parse(time.RFC3339Nano, page[len(page)-1].Time)
			if err != nil {
				t.Fatal(err)
			}
			before = bt
		}
		if !slices.Equal(collected, wantTimes) {
			t.Fatalf("limit=%d collected %v, want %v", pageSize, collected, wantTimes)
		}
	}

	// Crafted before at or older than the latest user_add must return nothing
	// and never peek into lifecycle 1.
	for _, b := range []time.Time{at(5), at(4), at(3)} {
		got, m := both(Query{Account: "alice", Limit: 10, Before: b})
		if len(got) != 0 || m {
			t.Fatalf("before=%v leaked old lifecycle events: %v more=%v", b, got, m)
		}
	}

	// Admin query without Account (User: "alice") is unaffected and still sees all of alice's actions.
	adminView, _ := both(Query{User: "alice"})
	if len(adminView) != 5 { // at 12, 11, 8, 3, 2
		t.Fatalf("admin query got %d events, want 5", len(adminView))
	}
}

func TestQueryAccountAcrossRotatedFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "audit.jsonl")
	base := time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC)
	at := func(m int) string { return base.Add(time.Duration(m) * time.Minute).Format(time.RFC3339Nano) }

	// Case 1: latest user_add is in current file; old lifecycle is in rotated .1 file.
	oldLines := []string{
		fmt.Sprintf(`{"time":%q,"user":"alice","action":"login","outcome":"success"}`, at(1)),
		fmt.Sprintf(`{"time":%q,"user":"admin","action":"user_delete","resource":"users","name":"alice","outcome":"success"}`, at(2)),
	}
	curLines := []string{
		fmt.Sprintf(`{"time":%q,"user":"admin","action":"user_add","resource":"users","name":"alice","outcome":"success"}`, at(3)),
		fmt.Sprintf(`{"time":%q,"user":"alice","action":"login","outcome":"success"}`, at(4)),
	}
	if err := os.WriteFile(p+".1", []byte(strings.Join(oldLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Join(curLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, more, err := Read(p, Query{Account: "alice", Limit: 10})
	if err != nil || more || len(got) != 2 || got[0].Time != at(4) || got[1].Time != at(3) {
		t.Fatalf("case 1: got=%v more=%v err=%v", got, more, err)
	}
	// Crafted before pointing into .1 must still stop at user_add in current file.
	got, more, err = Read(p, Query{Account: "alice", Limit: 10, Before: base.Add(3 * time.Minute)})
	if err != nil || more || len(got) != 0 {
		t.Fatalf("case 1 crafted before: got=%v more=%v err=%v", got, more, err)
	}

	// Case 2: user_add is in .1, newer events in both .1 and current, old lifecycle earlier in .1.
	oldLines2 := []string{
		fmt.Sprintf(`{"time":%q,"user":"alice","action":"secret_reveal","outcome":"success"}`, at(1)),
		fmt.Sprintf(`{"time":%q,"user":"admin","action":"user_add","resource":"users","name":"alice","outcome":"success"}`, at(2)),
		fmt.Sprintf(`{"time":%q,"user":"alice","action":"login","outcome":"success"}`, at(3)),
	}
	curLines2 := []string{
		fmt.Sprintf(`{"time":%q,"user":"alice","action":"apply","outcome":"success"}`, at(4)),
	}
	if err := os.WriteFile(p+".1", []byte(strings.Join(oldLines2, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Join(curLines2, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, more, err = Read(p, Query{Account: "alice", Limit: 10})
	if err != nil || more || len(got) != 3 || got[0].Time != at(4) || got[1].Time != at(3) || got[2].Time != at(2) {
		t.Fatalf("case 2: got=%v more=%v err=%v", got, more, err)
	}

	// Case 3: user_add rotated away completely -> remaining events belong to current account.
	if err := os.Remove(p + ".1"); err != nil {
		t.Fatal(err)
	}
	got, more, err = Read(p, Query{Account: "alice", Limit: 10})
	if err != nil || more || len(got) != 1 || got[0].Time != at(4) {
		t.Fatalf("case 3: got=%v more=%v err=%v", got, more, err)
	}
}
