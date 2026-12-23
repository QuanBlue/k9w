package stats

import (
	"cmp"
	"maps"
	"slices"
	"sort"
	"time"
)

// Time of use.
//
// A user is active when a request of theirs counts as user activity: the signal
// that slides the idle timeout (internal/auth: an accepted request without
// X-K9w-Background that is not the WebSocket upgrade; while the user types or
// clicks the page sends one at least every minute). Two such moments at most
// UseGap apart are one stretch of use, and the time between them counts; a
// longer silence counts nothing and the next activity starts a new stretch,
// here called a session. It is per user, not per sign-in: two tabs or two
// browsers used at once count once.
//
// The replicas of a cluster each see a part of a user's requests, so adding up
// what each of them measures would count the same minutes twice. A process
// therefore keeps the stretches themselves until they are written, and the
// central document keeps the recent ones: writing takes the union and adds only
// the time and the sessions that it did not have yet.

const (
	// UseGap is the longest silence that still counts as use.
	UseGap = 5 * time.Minute
	// useRecentKeep is how long the central document keeps a stretch after it
	// ended, so that another process's view of it, written late, adds nothing
	// twice.
	useRecentKeep = time.Hour
	// maxUseUsers bounds the users whose stretches are held at one time, and
	// maxSpans the stretches of each.
	maxUseUsers = 1000
	maxSpans    = 64
	topUse      = 10
)

const gapSec = int64(UseGap / time.Second)

// span is a stretch of use: its first and last activity, unix seconds.
type span [2]int64

// Use is the time of use of one user in a bucket. N may be below zero in a
// bucket of a process: two stretches that turn out to be one take back a session.
type Use struct {
	S int64 `json:"s,omitempty"` // seconds
	N int   `json:"n,omitempty"` // sessions that started
}

// Active records that user is using k9w now.
func (c *Collector) Active(user string) {
	if c == nil {
		return
	}
	user = clean(user)
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.now().Unix()
	c.per.saw(user, t)
	s := c.use[user]
	if n := len(s); n > 0 && t >= s[n-1][0] && t-s[n-1][1] <= gapSec {
		s[n-1][1] = max(s[n-1][1], t)
		return
	}
	if s == nil && len(c.use) >= maxUseUsers {
		return
	}
	if len(s) >= maxSpans {
		s = s[1:]
	}
	c.use[user] = append(s, span{t, t})
}

// union joins the stretches of a and b that overlap or are at most UseGap
// apart. It changes neither.
func union(a, b []span) []span {
	all := slices.Concat(a, b)
	slices.SortFunc(all, func(x, y span) int { return cmp.Or(cmp.Compare(x[0], y[0]), cmp.Compare(x[1], y[1])) })
	out := all[:0]
	for _, s := range all {
		if n := len(out); n > 0 && s[0]-out[n-1][1] <= gapSec {
			out[n-1][1] = max(out[n-1][1], s[1])
			continue
		}
		out = append(out, s)
	}
	return out
}

// account adds the stretches of add to recent (which it changes) and puts what
// is new in them, the seconds and the sessions, into the hourly buckets of
// hours, under the name that name returns for a user.
func account(recent, add map[string][]span, hours map[int64]*Bucket, name func(string) string) {
	for _, user := range slices.Sorted(maps.Keys(add)) {
		// recent is always normalised; a document edited by hand may not be.
		old := union(recent[user], nil)
		all := union(old, add[user])
		key := name(user)
		put := func(at int64, s int64, n int) {
			bucketOf(hours, hourStart(at)).addUse(key, Use{S: s, N: n})
		}
		// seconds puts [from, to) into the hours it lies in.
		seconds := func(from, to int64) {
			for from < to {
				end := min(to, hourStart(from)+3600)
				put(from, end-from, 0)
				from = end
			}
		}
		i := 0
		for _, u := range all {
			at, known := u[0], false
			for ; i < len(old) && old[i][0] <= u[1]; i++ {
				seconds(at, old[i][0])
				at = max(at, old[i][1])
				// A stretch that already starts here is counted already.
				if old[i][0] == u[0] && !known {
					known = true
				} else {
					put(old[i][0], 0, -1)
				}
			}
			seconds(at, u[1])
			if !known {
				put(u[0], 0, 1)
			}
		}
		// Beyond maxUseUsers a new user is counted but not remembered.
		if _, ok := recent[user]; ok || len(recent) < maxUseUsers {
			recent[user] = all
		}
	}
}

// hourStart is the start of the hour of a unix time.
func hourStart(at int64) int64 { return at - ((at%3600)+3600)%3600 }

func (b *Bucket) addUse(name string, u Use) {
	if u == (Use{}) {
		return
	}
	if b.Use == nil {
		b.Use = map[string]Use{}
	}
	v := b.Use[name]
	v.S, v.N = v.S+u.S, v.N+u.N
	b.Use[name] = v
}

// unwrittenUse returns the buckets for the stretches this process holds that
// the central document does not have yet, counted against the recent ones of
// the last document seen, for a query. written is the last batch of this
// process in that document. The caller holds c.mu.
func (c *Collector) unwrittenUse(written uint64) []*Bucket {
	add := map[string][]span{}
	if b := c.pending; b != nil && b.seq > written {
		for u, s := range b.use {
			add[u] = slices.Clone(s)
		}
	}
	for u, s := range c.use {
		add[u] = append(add[u], s...)
	}
	if len(add) == 0 {
		return nil
	}
	recent := map[string][]span{}
	hours, days := map[int64]*Bucket{}, map[int64]*Bucket{}
	if d := c.base; d != nil {
		for u, s := range d.Recent {
			recent[u] = slices.Clone(s)
		}
		hours, days = d.maps()
	}
	known := namesOf(hours, days)
	scratch := map[int64]*Bucket{}
	account(recent, add, scratch, func(u string) string { return fold(known.users, MaxUsers, u) })
	return slices.Collect(maps.Values(scratch))
}

// pruneRecent drops the stretches that ended too long ago to be written again.
func pruneRecent(recent map[string][]span, now time.Time) {
	old := now.Add(-useRecentKeep).Unix()
	for user, s := range recent {
		s = slices.DeleteFunc(s, func(x span) bool { return x[1] < old })
		if len(s) > maxSpans {
			s = s[len(s)-maxSpans:]
		}
		if len(s) == 0 {
			delete(recent, user)
		} else {
			recent[user] = s
		}
	}
}

// UseRow is the time of use of one user in the range. Durations are seconds.
type UseRow struct {
	Name    string `json:"name"`
	Seconds int64  `json:"seconds"`
	// Sessions are the stretches of use, Days the UTC days with any use.
	Sessions   int   `json:"sessions"`
	Days       int   `json:"days"`
	PerSession int64 `json:"perSession"`
	PerDay     int64 `json:"perDay"`
}

// UseStats is the time of use of the range.
type UseStats struct {
	// Users is the top list, by time; "other" last.
	Users []UseRow `json:"users"`
	// ActiveUsers, Seconds and the averages are of every named user, not only
	// the listed ones; "other" (beyond MaxUsers) is left out.
	ActiveUsers int   `json:"activeUsers"`
	Seconds     int64 `json:"seconds"`
	AvgPerUser  int64 `json:"avgPerUser"`
	// AvgPerDay is the average time of one user on a day they used k9w.
	AvgPerDay int64 `json:"avgPerDay"`
}

// useStats sums the buckets of the points of a range.
func useStats(points []*Bucket) UseStats {
	rows := map[string]*UseRow{}
	days := map[string]map[int64]struct{}{}
	for _, b := range points {
		for name, u := range b.Use {
			r := rows[name]
			if r == nil {
				r = &UseRow{Name: name}
				rows[name], days[name] = r, map[int64]struct{}{}
			}
			r.Seconds += u.S
			r.Sessions += u.N
			if u.S > 0 {
				days[name][dayOf(b.T)] = struct{}{}
			}
		}
	}
	out := UseStats{Users: []UseRow{}}
	var userDays int64
	for name, r := range rows {
		if r.Seconds <= 0 {
			continue
		}
		// A session that began before the range still is one.
		r.Sessions, r.Days = max(r.Sessions, 1), len(days[name])
		r.PerSession, r.PerDay = r.Seconds/int64(r.Sessions), r.Seconds/int64(r.Days)
		out.Users = append(out.Users, *r)
		if name != Other {
			out.ActiveUsers++
			out.Seconds += r.Seconds
			userDays += int64(r.Days)
		}
	}
	if out.ActiveUsers > 0 {
		out.AvgPerUser, out.AvgPerDay = out.Seconds/int64(out.ActiveUsers), out.Seconds/userDays
	}
	sort.Slice(out.Users, func(i, j int) bool {
		a, b := out.Users[i], out.Users[j]
		if (a.Name == Other) != (b.Name == Other) {
			return b.Name == Other
		}
		if a.Seconds != b.Seconds {
			return a.Seconds > b.Seconds
		}
		return a.Name < b.Name
	})
	if n := len(out.Users); n > topUse {
		// "other" stays the last line.
		last := out.Users[n-1]
		out.Users = out.Users[:topUse]
		if last.Name == Other {
			out.Users[topUse-1] = last
		}
	}
	return out
}
