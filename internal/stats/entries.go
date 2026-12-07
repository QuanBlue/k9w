package stats

import (
	"context"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// KindAudit says that a Result was counted from audit events (FromEntries).
const KindAudit = "audit"

// FromEntries counts audit entries (newest first, as audit.Read answers them)
// as the collector would have counted the events, for the range rng ending at
// now. It is the statistics of a k9w cluster admin: the events of its clusters
// only, read back from the audit log, so the assistant's usage (its turns name
// no cluster) and the session peaks are not in it.
func FromEntries(entries []audit.Entry, rng string, now time.Time) (Result, error) {
	cur := now
	c := open(store.NewMemoryBackend(), KindAudit, 0, func() time.Time { return cur }, nil)
	for _, e := range slices.Backward(entries) {
		t, err := time.Parse(time.RFC3339Nano, e.Time)
		if err != nil || t.After(now) {
			continue
		}
		cur = t
		c.Record(audit.Event{Time: t, User: e.User, Action: audit.ActionOf(e.Action), Outcome: audit.OutcomeOf(e.Outcome)})
	}
	cur = now
	res, err := c.Snapshot(context.Background(), rng, nil, 0)
	if err == nil {
		// Security events are of the whole installation, and many have no audit
		// line: counted from the log of some clusters they would mislead.
		res.Security = emptySecurity()
	}
	return res, err
}

// RangeStart is when the range rng ending at now starts (the zero time for an
// unknown range).
func RangeStart(rng string, now time.Time) time.Time {
	spec, ok := ranges[rng]
	if !ok {
		return time.Time{}
	}
	return now.UTC().Truncate(spec.step).Add(-time.Duration(spec.n-1) * spec.step)
}
