package stats

import (
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

// The statistics of a cluster admin are counted from audit entries, as the
// collector counts events; entries out of the range or not yet happened are
// left out.
func TestFromEntries(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 30, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339Nano) }
	// Newest first, as audit.Read answers.
	entries := []audit.Entry{
		{Time: now.Add(time.Hour).Format(time.RFC3339Nano), User: "ann", Action: "scale", Outcome: "success"},
		{Time: at(time.Minute), User: "ann", Action: "scale", Outcome: "success"},
		{Time: at(2 * time.Hour), User: "bob", Action: "delete", Outcome: "failure"},
		{Time: at(3 * time.Hour), User: "bob", Action: "protected_namespace_denied", Outcome: "denied"},
		{Time: at(48 * time.Hour), User: "ann", Action: "scale", Outcome: "success"},
		{Time: "not a time", User: "ann", Action: "scale", Outcome: "success"},
	}
	r, err := FromEntries(entries, "24h", now)
	if err != nil {
		t.Fatal(err)
	}
	acts := map[string]int{}
	for _, a := range r.Top.Actions {
		acts[a.Name] = a.Count
	}
	if acts["scale"] != 1 || acts["delete"] != 1 || len(acts) != 2 {
		t.Fatalf("actions %v", acts)
	}
	if len(r.Top.Refused) != 1 || r.Top.Refused[0].Name != "protected" {
		t.Fatalf("refused %v", r.Top.Refused)
	}
	if r.Now != now.Unix() {
		t.Fatalf("now %d", r.Now)
	}
	if r, _ := FromEntries(entries, "7d", now); len(r.Top.Actions) != 2 || r.Top.Actions[0].Count != 2 {
		t.Fatalf("7d %v", r.Top.Actions)
	}
	if !RangeStart("nope", now).IsZero() || !RangeStart("24h", now).Before(now.Add(-23*time.Hour)) {
		t.Fatal("RangeStart")
	}
}
