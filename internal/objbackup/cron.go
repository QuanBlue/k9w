// Package objbackup runs the scheduled backups to object storage
// (docs/decisions/0017-object-storage-backups.md): a cron schedule in the
// process, one runner per slot among the replicas (an entry compare-and-swapped
// in the Secret k9w-activity), the backup encrypted to the X25519 recipients
// of the chart (internal/backup), uploaded with internal/objstore, then the
// old ones removed. It also fetches a backup from the bucket for a restore.
package objbackup

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron is a five-field schedule (minute hour day-of-month month day-of-week)
// in UTC: numbers, '*', lists (1,15), ranges (1-5) and steps (*/10, 0-30/5);
// or @hourly, @daily (@midnight), @weekly. Day of month and day of week
// combine as in cron: when both are restricted, either matches.
type Cron struct {
	min, hour, dom, month, dow uint64
	domStar, dowStar           bool
	spec                       string
}

// DefaultSchedule is daily at 02:00 UTC.
const DefaultSchedule = "0 2 * * *"

// ParseCron reads a schedule.
func ParseCron(spec string) (*Cron, error) {
	s := strings.TrimSpace(spec)
	switch s {
	case "@hourly":
		s = "0 * * * *"
	case "@daily", "@midnight":
		s = "0 0 * * *"
	case "@weekly":
		s = "0 0 * * 0"
	}
	f := strings.Fields(s)
	if len(f) != 5 {
		return nil, fmt.Errorf("schedule %q: need five fields (minute hour day-of-month month day-of-week) in UTC, or @hourly, @daily, @weekly", spec)
	}
	c := &Cron{spec: spec}
	var err error
	if c.min, err = field(f[0], 0, 59); err != nil {
		return nil, fmt.Errorf("schedule %q: minute: %w", spec, err)
	}
	if c.hour, err = field(f[1], 0, 23); err != nil {
		return nil, fmt.Errorf("schedule %q: hour: %w", spec, err)
	}
	if c.dom, err = field(f[2], 1, 31); err != nil {
		return nil, fmt.Errorf("schedule %q: day of month: %w", spec, err)
	}
	if c.month, err = field(f[3], 1, 12); err != nil {
		return nil, fmt.Errorf("schedule %q: month: %w", spec, err)
	}
	if c.dow, err = field(f[4], 0, 7); err != nil {
		return nil, fmt.Errorf("schedule %q: day of week: %w", spec, err)
	}
	if c.dow&(1<<7) != 0 { // 7 is Sunday too
		c.dow |= 1
	}
	c.domStar, c.dowStar = f[2] == "*" || strings.HasPrefix(f[2], "*/"), f[4] == "*" || strings.HasPrefix(f[4], "*/")
	// A schedule that never fires (31 February) is refused.
	if c.Prev(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)).IsZero() {
		return nil, fmt.Errorf("schedule %q never fires", spec)
	}
	return c, nil
}

// String is the schedule as given.
func (c *Cron) String() string { return c.spec }

func field(s string, lo, hi int) (uint64, error) {
	var bits uint64
	for _, part := range strings.Split(s, ",") {
		rng, step := part, 1
		if r, st, ok := strings.Cut(part, "/"); ok {
			n, err := strconv.Atoi(st)
			if err != nil || n < 1 || n > hi {
				return 0, fmt.Errorf("bad step %q", st)
			}
			rng, step = r, n
		}
		a, b := lo, hi
		switch {
		case rng == "*":
		case strings.Contains(rng, "-"):
			x, y, _ := strings.Cut(rng, "-")
			var e1, e2 error
			a, e1 = strconv.Atoi(x)
			b, e2 = strconv.Atoi(y)
			if e1 != nil || e2 != nil || a > b {
				return 0, fmt.Errorf("bad range %q", rng)
			}
		default:
			n, err := strconv.Atoi(rng)
			if err != nil {
				return 0, fmt.Errorf("bad value %q", rng)
			}
			a, b = n, n
			if step > 1 { // "5/15": from 5 to the end
				b = hi
			}
		}
		if a < lo || b > hi {
			return 0, fmt.Errorf("%q is outside %d-%d", rng, lo, hi)
		}
		for i := a; i <= b; i += step {
			bits |= 1 << uint(i)
		}
	}
	if bits == 0 {
		return 0, errors.New("empty")
	}
	return bits, nil
}

func (c *Cron) dayMatches(t time.Time) bool {
	if c.month&(1<<uint(t.Month())) == 0 {
		return false
	}
	d := c.dom&(1<<uint(t.Day())) != 0
	w := c.dow&(1<<uint(t.Weekday())) != 0
	switch {
	case c.domStar && c.dowStar:
		return true
	case c.domStar:
		return w
	case c.dowStar:
		return d
	}
	return d || w
}

// maxDays bounds the search of Prev and Next (29 February of a leap year,
// with a weekday, comes back within 28 years).
const maxDays = 366 * 29

// Prev returns the latest time the schedule fires at or before t (zero if
// none within the search bound).
func (c *Cron) Prev(t time.Time) time.Time {
	t = t.UTC().Truncate(time.Minute)
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	for i := 0; i < maxDays; i++ {
		if c.dayMatches(day) {
			hStart := 23
			if i == 0 {
				hStart = t.Hour()
			}
			for h := hStart; h >= 0; h-- {
				if c.hour&(1<<uint(h)) == 0 {
					continue
				}
				m0 := 59
				if i == 0 && h == t.Hour() {
					m0 = t.Minute()
				}
				for m := m0; m >= 0; m-- {
					if c.min&(1<<uint(m)) != 0 {
						return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
					}
				}
			}
		}
		day = day.AddDate(0, 0, -1)
	}
	return time.Time{}
}

// Next returns the first time the schedule fires strictly after t.
func (c *Cron) Next(t time.Time) time.Time {
	t = t.UTC().Truncate(time.Minute).Add(time.Minute)
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	for i := 0; i < maxDays; i++ {
		if c.dayMatches(day) {
			h0 := 0
			if i == 0 {
				h0 = t.Hour()
			}
			for h := h0; h < 24; h++ {
				if c.hour&(1<<uint(h)) == 0 {
					continue
				}
				m0 := 0
				if i == 0 && h == t.Hour() {
					m0 = t.Minute()
				}
				for m := m0; m < 60; m++ {
					if c.min&(1<<uint(m)) != 0 {
						return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
					}
				}
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	return time.Time{}
}
