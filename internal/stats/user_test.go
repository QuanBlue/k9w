package stats

import (
	"reflect"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

func TestFromUserEntries(t *testing.T) {
	now := time.Date(2026, 6, 15, 14, 30, 0, 0, time.UTC)
	ts := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339Nano) }

	entries := []audit.Entry{
		// Alice's events inside 7d
		{Time: ts(-2 * time.Hour), User: "alice", Action: audit.Login.String(), Outcome: audit.Success.String()},
		{Time: ts(-2 * time.Hour), User: "alice", Action: audit.TOTPVerify.String(), Outcome: audit.Success.String()},
		{Time: ts(-90 * time.Minute), User: "alice", Action: audit.Login.String(), Outcome: audit.Failure.String()},
		{Time: ts(-80 * time.Minute), User: "alice", Action: audit.TOTPVerify.String(), Outcome: audit.Failure.String()},
		{Time: ts(-75 * time.Minute), User: "alice", Action: audit.WebAuthnLogin.String(), Outcome: audit.Denied.String()},
		{Time: ts(-70 * time.Minute), User: "alice", Action: audit.RecoveryCode.String(), Outcome: audit.Failure.String()},
		{Time: ts(-60 * time.Minute), User: "alice", Action: audit.ObjectApply.String(), Outcome: audit.Success.String()},
		{Time: ts(-55 * time.Minute), User: "alice", Action: audit.ObjectApply.String(), Outcome: audit.Success.String()},
		{Time: ts(-50 * time.Minute), User: "alice", Action: audit.ObjectDelete.String(), Outcome: audit.Success.String()},
		{Time: ts(-45 * time.Minute), User: "alice", Action: audit.ObjectScale.String(), Outcome: audit.Success.String()},
		{Time: ts(-44 * time.Minute), User: "alice", Action: audit.NodeDrain.String(), Outcome: audit.Unknown.String(), Detail: "start pods=2"},
		{Time: ts(-43 * time.Minute), User: "alice", Action: audit.NodeDrain.String(), Outcome: audit.Success.String(), Detail: "pods=2"},
		{Time: ts(-40 * time.Minute), User: "alice", Action: audit.SecretReveal.String(), Outcome: audit.Success.String()},
		{Time: ts(-35 * time.Minute), User: "alice", Action: audit.ExecStart.String(), Outcome: audit.Success.String()},
		{Time: ts(-34 * time.Minute), User: "alice", Action: audit.ExecEnd.String(), Outcome: audit.Success.String()},
		{Time: ts(-30 * time.Minute), User: "alice", Action: audit.PortForward.String(), Outcome: audit.Success.String(), Detail: "id=abc"},
		{Time: ts(-29 * time.Minute), User: "alice", Action: audit.PortForward.String(), Outcome: audit.Success.String(), Detail: "op=stop id=abc"},
		{Time: ts(-25 * time.Minute), User: "alice", Action: audit.AITurn.String(), Outcome: audit.Success.String()},
		{Time: ts(-20 * time.Minute), User: "alice", Action: audit.ObjectDelete.String(), Outcome: audit.Denied.String()},
		{Time: ts(-15 * time.Minute), User: "alice", Action: audit.ProtectedNamespaceDenied.String(), Outcome: audit.Denied.String()},
		// Earlier day inside 7d
		{Time: ts(-48 * time.Hour), User: "alice", Action: audit.ObjectRestart.String(), Outcome: audit.Success.String()},
		// Ignored: another user (must NEVER appear)
		{Time: ts(-10 * time.Minute), User: "bob", Action: audit.ObjectApply.String(), Outcome: audit.Success.String()},
		{Time: ts(-10 * time.Minute), User: "bob", Action: audit.Login.String(), Outcome: audit.Success.String()},
		{Time: ts(-10 * time.Minute), User: "bob", Action: audit.SecretReveal.String(), Outcome: audit.Success.String()},
		{Time: ts(-10 * time.Minute), User: "bob", Action: audit.AITurn.String(), Outcome: audit.Success.String()},
		// Ignored: admin acting on alice
		{Time: ts(-10 * time.Minute), User: "root", Action: audit.UserGroups.String(), Resource: "users", Name: "alice", Outcome: audit.Success.String()},
		// Ignored: bad timestamp, future timestamp, before range
		{Time: "not-a-time", User: "alice", Action: audit.ObjectApply.String(), Outcome: audit.Success.String()},
		{Time: ts(time.Minute), User: "alice", Action: audit.ObjectApply.String(), Outcome: audit.Success.String()},
		{Time: ts(-10 * 24 * time.Hour), User: "alice", Action: audit.ObjectApply.String(), Outcome: audit.Success.String()},
	}

	res, err := FromUserEntries(entries, "alice", "7d", now)
	if err != nil {
		t.Fatalf("FromUserEntries: %v", err)
	}
	if res.Range != "7d" || res.Step != "day" || len(res.Points) != 7 {
		t.Fatalf("shape: range=%s step=%s points=%d", res.Range, res.Step, len(res.Points))
	}
	wantTotals := UserTotals{
		LoginsOK:      1,
		LoginsFailed:  4,
		Writes:        6,
		SecretReveals: 1,
		Execs:         1,
		PortForwards:  1,
		AIQuestions:   1,
		Refused:       2,
	}
	if res.Totals != wantTotals {
		t.Fatalf("totals = %+v, want %+v", res.Totals, wantTotals)
	}
	wantWrites := []Count{
		{Name: "apply", Count: 2},
		{Name: "delete", Count: 1},
		{Name: "node_drain", Count: 1},
		{Name: "restart", Count: 1},
		{Name: "scale", Count: 1},
	}
	if !reflect.DeepEqual(res.Writes, wantWrites) {
		t.Fatalf("writes = %+v, want %+v", res.Writes, wantWrites)
	}
	// Check buckets: today is index 6, two days ago is index 4.
	if res.Points[6].Writes != 5 || res.Points[4].Writes != 1 {
		t.Fatalf("points writes: day-2=%d today=%d", res.Points[4].Writes, res.Points[6].Writes)
	}
	if res.Points[6].LoginsOK != 1 || res.Points[6].LoginsFailed != 4 || res.Points[6].SecretReveals != 1 ||
		res.Points[6].Execs != 1 || res.Points[6].PortForwards != 1 || res.Points[6].AIQuestions != 1 {
		t.Fatalf("today point = %+v", res.Points[6])
	}

	// 24h uses hourly buckets and excludes the 48h-old restart.
	res24, err := FromUserEntries(entries, "alice", "24h", now)
	if err != nil || res24.Step != "hour" || len(res24.Points) != 24 || res24.Totals.Writes != 5 {
		t.Fatalf("24h: err=%v step=%s pts=%d writes=%d", err, res24.Step, len(res24.Points), res24.Totals.Writes)
	}

	// Empty username returns empty result cleanly.
	empty, err := FromUserEntries(entries, "", "30d", now)
	if err != nil || empty.Step != "day" || len(empty.Points) != 30 || empty.Totals != (UserTotals{}) || len(empty.Writes) != 0 {
		t.Fatalf("empty user: err=%v res=%+v", err, empty)
	}

	// Bad range returns error.
	if _, err := FromUserEntries(entries, "alice", "1y", now); err == nil {
		t.Fatal("expected error for unknown range")
	}
}
