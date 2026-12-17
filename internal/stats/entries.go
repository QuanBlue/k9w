package stats

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the zones of ParseLocation on an image without them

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
	return FromEntriesIn(entries, rng, now, time.UTC)
}

// FromEntriesIn is FromEntries with the days cut at midnight in loc (nil: UTC).
func FromEntriesIn(entries []audit.Entry, rng string, now time.Time, loc *time.Location) (Result, error) {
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
	res, err := c.SnapshotIn(context.Background(), rng, loc, nil, 0)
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
	return RangeStartIn(rng, now, time.UTC)
}

// RangeStartIn is RangeStart with the days cut at midnight in loc (nil: UTC).
func RangeStartIn(rng string, now time.Time, loc *time.Location) time.Time {
	spec, ok := ranges[rng]
	if !ok {
		return time.Time{}
	}
	return time.Unix(pointStarts(spec.n, spec.step, now, loc)[0], 0).UTC()
}

// ParseLocation reads the timezone of a statistics request: "" is UTC, else an
// IANA name such as "Asia/Ho_Chi_Minh" ("Local", paths and long names are
// refused).
func ParseLocation(name string) (*time.Location, error) {
	if name == "" {
		return time.UTC, nil
	}
	if len(name) > 64 || strings.EqualFold(name, "local") || strings.TrimSpace(name) != name ||
		strings.HasPrefix(name, "/") || strings.Contains(name, "..") || strings.ContainsRune(name, '\\') {
		return nil, fmt.Errorf("tz must be an IANA timezone name such as Asia/Ho_Chi_Minh")
	}
	for _, r := range name {
		if r < ' ' || r == 0x7f {
			return nil, fmt.Errorf("tz must be an IANA timezone name such as Asia/Ho_Chi_Minh")
		}
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("tz must be an IANA timezone name such as Asia/Ho_Chi_Minh")
	}
	return loc, nil
}
