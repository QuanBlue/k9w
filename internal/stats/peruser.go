package stats

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// The counters per user (docs/plans/user-statistics.md).
//
// They are in a document of their own, Secret k9w-user-stats or the file
// user-stats.json, so that detail per user never costs the totals their
// history. It is written like the totals (central.go): a batch per process,
// compare-and-swap, and the last batch of each process noted, so that a write
// that failed in an unclear way is not added twice. Every count of the totals
// that has a user is counted here at the same place, so the users add up to the
// totals. Tokens, models and time of use are in the totals by user already and
// are joined when read (userquery.go).

const (
	// UserFileName is the file in the data dir.
	UserFileName = "user-stats.json"
	// UserSchema is the format of the stored counters, as a backup's manifest
	// names it.
	UserSchema = 1
	// Unknown is the user of what has none: a sign-in with a wrong name, a
	// forged cookie.
	Unknown = "unknown"
	// seenEvery is how far a user's last activity moves before that alone is
	// worth a write.
	seenEvery = 10 * time.Minute
)

// UserCounts are the counts of one user in one bucket.
type UserCounts struct {
	Outcomes  map[string]int `json:"o,omitempty"`
	Dur       []int          `json:"d,omitempty"`
	Tools     map[string]int `json:"t,omitempty"`
	Proposals map[string]int `json:"p,omitempty"`
	Actions   map[string]int `json:"a,omitempty"`
	Refused   map[string]int `json:"r,omitempty"`
	Sec       map[string]int `json:"s,omitempty"`
	// Flags are the thresholds the user crossed, by signal.
	Flags     map[string]int `json:"f,omitempty"`
	LoginOK   int            `json:"lo,omitempty"`
	LoginFail int            `json:"lf,omitempty"`
}

// userBucket is one hour or one day.
type userBucket struct {
	T     int64                  `json:"t"`
	Users map[string]*UserCounts `json:"u"`
}

type userDocument struct {
	Version int                `json:"version"`
	Since   int64              `json:"since,omitempty"`
	Hours   []*userBucket      `json:"hours,omitempty"`
	Days    []*userBucket      `json:"days,omitempty"`
	Seen    map[string]int64   `json:"seen,omitempty"` // last activity, unix seconds
	IPs     map[string]string  `json:"ips,omitempty"`  // address of the last success
	Applied map[string]applied `json:"applied,omitempty"`
}

type userBatch struct {
	seq         uint64
	hours, days map[int64]*userBucket
	seen        map[string]int64
	ips         map[string]string
}

// perUser holds the counts of this process; the collector's mu guards it, but
// for b, which the collector's writing guards.
type perUser struct {
	b     store.Backend
	kind  string
	limit int

	hours, days map[int64]*userBucket
	names       map[string]struct{}
	seen        map[string]int64
	ips         map[string]string

	pending *userBatch
	seq     uint64
	base    *userDocument
	baseAt  time.Time
	gen     uint64
	// reading lets one query read the store at a time; the others reuse what
	// it read.
	reading chan struct{}
}

func (p *perUser) reset() {
	p.hours, p.days = map[int64]*userBucket{}, map[int64]*userBucket{}
	p.names, p.seen, p.ips = map[string]struct{}{}, map[string]int64{}, map[string]string{}
}

// UserFile is the store of the counters per user in local mode.
func UserFile(dir string) store.Backend { return &fileBackend{filepath.Join(dir, UserFileName)} }

// TrackUsers counts by user as well, into b; without it only the totals are
// kept. kind says what b is. Call it before Start.
func (c *Collector) TrackUsers(b store.Backend, kind string) {
	if c == nil || b == nil {
		return
	}
	p := &perUser{b: b, kind: kind, reading: make(chan struct{}, 1)}
	if kind == KindSecret {
		p.limit = MaxStored
	}
	p.reset()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.per = p
}

// userLocked are the counts of user in this hour, to add to; what is added is
// lost when users are not tracked.
func (c *Collector) userLocked(user string) *UserCounts {
	p := c.per
	if p == nil {
		return &UserCounts{}
	}
	return userBucketOf(p.hours, hourOf(c.now())).of(p.name(user))
}

// name is the name user is counted under.
func (p *perUser) name(user string) string {
	if user == "" {
		user = Unknown
	}
	return fold(p.names, MaxUsers, user)
}

// saw notes that user was active at t.
func (p *perUser) saw(user string, t int64) {
	if p == nil || user == "" {
		return
	}
	if _, ok := p.seen[user]; ok || len(p.seen) < maxUseUsers {
		p.seen[user] = max(p.seen[user], t)
	}
}

// from notes the address user did something from.
func (p *perUser) from(user, ip string) {
	if p == nil || user == "" {
		return
	}
	if _, ok := p.ips[user]; ok || len(p.ips) < maxUseUsers {
		p.ips[user] = ip
	}
}

func (b *userBucket) of(user string) *UserCounts {
	u := b.Users[user]
	if u == nil {
		if b.Users == nil {
			b.Users = map[string]*UserCounts{}
		}
		u = &UserCounts{}
		b.Users[user] = u
	}
	return u
}

func userBucketOf(m map[int64]*userBucket, t int64) *userBucket {
	b := m[t]
	if b == nil {
		b = &userBucket{T: t}
		m[t] = b
	}
	return b
}

// add adds o to u; they share nothing afterwards.
func (u *UserCounts) add(o *UserCounts) {
	if o == nil {
		return
	}
	mergeMap(&u.Outcomes, o.Outcomes)
	mergeMap(&u.Tools, o.Tools)
	mergeMap(&u.Proposals, o.Proposals)
	mergeMap(&u.Actions, o.Actions)
	mergeMap(&u.Refused, o.Refused)
	mergeMap(&u.Sec, o.Sec)
	mergeMap(&u.Flags, o.Flags)
	u.LoginOK += o.LoginOK
	u.LoginFail += o.LoginFail
	if len(o.Dur) > 0 && u.Dur == nil {
		u.Dur = make([]int, nDur)
	}
	for i := 0; i < len(o.Dur) && i < nDur && i < len(u.Dur); i++ {
		u.Dur[i] += o.Dur[i]
	}
}

func mergeUsers(dst, src *userBucket, name func(string) string) {
	for _, k := range slices.Sorted(maps.Keys(src.Users)) {
		dst.of(name(k)).add(src.Users[k])
	}
}

func sameName(s string) string { return s }

// rollupUsers is rollup for the buckets of the users.
func rollupUsers(hours, days map[int64]*userBucket, now time.Time) {
	cut := hourOf(now.Add(-HourlyKeep))
	for _, t := range slices.Sorted(maps.Keys(hours)) {
		if t >= cut {
			break
		}
		mergeUsers(userBucketOf(days, dayOf(t)), hours[t], sameName)
		delete(hours, t)
	}
	old := now.Add(-Retention).Unix()
	maps.DeleteFunc(days, func(t int64, _ *userBucket) bool { return t+86400 <= old })
}

// ---- writing ----

// flushUsers adds what was counted by user to its document; the caller holds
// c.writing.
func (c *Collector) flushUsers(ctx context.Context) error {
	c.mu.Lock()
	p := c.per
	c.mu.Unlock()
	if p == nil {
		return nil
	}
	for range 2 {
		b := c.takeUsers()
		if b == nil {
			return nil
		}
		d, err := c.commitUsers(ctx, p, b)
		if err != nil {
			return fmt.Errorf("statistics per user: %w", err)
		}
		c.mu.Lock()
		p.pending = nil
		p.base, p.baseAt = d, c.now()
		p.gen++
		c.mu.Unlock()
	}
	return nil
}

func (c *Collector) takeUsers() *userBatch {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.per
	if p.pending != nil {
		return p.pending
	}
	rollupUsers(p.hours, p.days, c.now())
	if len(p.hours) == 0 && len(p.days) == 0 && !p.seenMoved() {
		return nil
	}
	p.seq++
	p.pending = &userBatch{seq: p.seq, hours: p.hours, days: p.days, seen: p.seen, ips: p.ips}
	p.reset()
	return p.pending
}

func (p *perUser) seenMoved() bool {
	for u, t := range p.seen {
		if p.base == nil || t-p.base.Seen[u] >= int64(seenEvery/time.Second) {
			return true
		}
	}
	return false
}

func (c *Collector) commitUsers(ctx context.Context, p *perUser, b *userBatch) (*userDocument, error) {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return nil, err
		}
		snap, err := p.b.Load(ctx)
		if err != nil {
			return nil, err
		}
		d, err := decodeUsers(snap.Data[dataKey])
		if errors.Is(err, errNewer) {
			return nil, err
		}
		if err != nil {
			c.log.Error("stats: the stored statistics per user are unreadable and are replaced", "store", p.kind, "err", err)
			d = &userDocument{Version: UserSchema}
		}
		if d.Applied[c.writer].Seq >= b.seq {
			return d, nil
		}
		now := c.now()
		d.add(b, now)
		if d.Since == 0 {
			d.Since = c.started.Unix()
		}
		if d.Applied == nil {
			d.Applied = map[string]applied{}
		}
		d.Applied[c.writer] = applied{Seq: b.seq, At: now.Unix()}
		pruneApplied(d.Applied, now)
		raw, err := encodeUsers(d, p.limit)
		if err != nil {
			return nil, err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[dataKey] = raw
		err = p.b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return d, nil
	}
	return nil, store.ErrConflict
}

func (d *userDocument) maps() (hours, days map[int64]*userBucket) {
	hours, days = map[int64]*userBucket{}, map[int64]*userBucket{}
	for _, b := range d.Hours {
		mergeUsers(userBucketOf(hours, b.T), b, sameName)
	}
	for _, b := range d.Days {
		mergeUsers(userBucketOf(days, b.T), b, sameName)
	}
	return hours, days
}

// add merges a batch. The bounds on names hold for the whole document.
func (d *userDocument) add(b *userBatch, now time.Time) {
	hours, days := d.maps()
	users, tools := map[string]struct{}{}, map[string]struct{}{}
	for _, m := range []map[int64]*userBucket{hours, days} {
		for _, x := range m {
			for u, n := range x.Users {
				users[u] = struct{}{}
				for t := range n.Tools {
					tools[t] = struct{}{}
				}
			}
		}
	}
	delete(users, Other)
	delete(tools, Other)
	name := func(u string) string { return fold(users, MaxUsers, u) }
	into := func(dst, src map[int64]*userBucket) {
		for _, t := range slices.Sorted(maps.Keys(src)) {
			for _, u := range slices.Sorted(maps.Keys(src[t].Users)) {
				n := *src[t].Users[u]
				n.Tools = nil
				for _, k := range slices.Sorted(maps.Keys(src[t].Users[u].Tools)) {
					inc(&n.Tools, fold(tools, MaxTools, k), src[t].Users[u].Tools[k])
				}
				userBucketOf(dst, t).of(name(u)).add(&n)
			}
		}
	}
	into(hours, b.hours)
	into(days, b.days)
	rollupUsers(hours, days, now)
	d.Version = UserSchema
	d.Hours, d.Days = sortedUserBuckets(hours), sortedUserBuckets(days)

	if d.Seen == nil {
		d.Seen = map[string]int64{}
	}
	for u, t := range b.seen {
		d.Seen[u] = max(d.Seen[u], t)
	}
	old := now.Add(-Retention).Unix()
	maps.DeleteFunc(d.Seen, func(_ string, t int64) bool { return t < old })
	keepNewest(d.Seen, maxUseUsers)
	if d.IPs == nil {
		d.IPs = map[string]string{}
	}
	maps.Copy(d.IPs, b.ips)
	maps.DeleteFunc(d.IPs, func(u string, _ string) bool { return d.Seen[u] == 0 })
}

// keepNewest drops the entries of m with the smallest values beyond n.
func keepNewest(m map[string]int64, n int) {
	if len(m) <= n {
		return
	}
	keys := slices.SortedFunc(maps.Keys(m), func(a, b string) int { return cmp.Or(cmp.Compare(m[a], m[b]), cmp.Compare(a, b)) })
	for _, k := range keys[:len(m)-n] {
		delete(m, k)
	}
}

func sortedUserBuckets(m map[int64]*userBucket) []*userBucket {
	return slices.SortedFunc(maps.Values(m), func(a, b *userBucket) int { return cmp.Compare(a.T, b.T) })
}

// ---- encoding ----

func encodeUsers(d *userDocument, limit int) ([]byte, error) {
	for {
		raw, err := json.Marshal(d)
		if err != nil || limit <= 0 {
			return raw, err
		}
		if out := deflate(raw); len(out) <= limit {
			return out, nil
		}
		if !d.shrink() {
			return nil, errors.New("stats: the statistics per user do not fit in their store")
		}
	}
}

// shrink drops detail, the oldest first: days are merged into later days, then
// hours into days, then the quieter users of the last day into "other". It
// reports whether there was anything left to drop.
func (d *userDocument) shrink() bool {
	switch {
	case len(d.Days) > 1:
		n := max(1, len(d.Days)/8)
		for _, b := range d.Days[:n] {
			mergeUsers(d.Days[n], b, sameName)
		}
		d.Days = d.Days[n:]
	case len(d.Hours) > 0:
		n := max(1, len(d.Hours)/2)
		_, days := (&userDocument{Days: d.Days}).maps()
		for _, h := range d.Hours[:n] {
			mergeUsers(userBucketOf(days, dayOf(h.T)), h, sameName)
		}
		d.Hours, d.Days = d.Hours[n:], sortedUserBuckets(days)
	case len(d.Days) == 1 && len(d.Days[0].Users) > 2:
		d.Days[0].foldUsers(len(d.Days[0].Users) / 2)
	case len(d.Days) == 1:
		d.Days = nil
	case len(d.Seen) > 0 || len(d.IPs) > 0:
		d.Seen, d.IPs = nil, nil
	default:
		return false
	}
	return true
}

// foldUsers keeps the keep busiest users and counts the others as "other".
func (b *userBucket) foldUsers(keep int) {
	busy := map[string]int64{}
	for u, n := range b.Users {
		if u != Other {
			busy[u] = n.total()
		}
	}
	keepNewest(busy, keep)
	out := &userBucket{T: b.T}
	mergeUsers(out, b, func(u string) string {
		if _, ok := busy[u]; ok {
			return u
		}
		return Other
	})
	b.Users = out.Users
}

func (u *UserCounts) total() int64 {
	n := u.LoginOK + u.LoginFail
	for _, m := range []map[string]int{u.Outcomes, u.Tools, u.Proposals, u.Actions, u.Refused, u.Sec} {
		n += sum(m)
	}
	return int64(n)
}

func sum(m map[string]int) (n int) {
	for _, v := range m {
		n += v
	}
	return n
}

func decodeUsers(raw []byte) (*userDocument, error) {
	if len(raw) == 0 {
		return &userDocument{Version: UserSchema}, nil
	}
	raw, err := inflate(raw, UserSchema)
	if err != nil {
		return nil, err
	}
	d := &userDocument{}
	if err := json.Unmarshal(raw, d); err != nil {
		return nil, err
	}
	d.Hours = slices.DeleteFunc(d.Hours, func(b *userBucket) bool { return b == nil })
	d.Days = slices.DeleteFunc(d.Days, func(b *userBucket) bool { return b == nil })
	return d, nil
}

// UsersForSecret is ForSecret for the counters per user (a Secret's value or a
// user-stats.json).
func UsersForSecret(raw []byte) ([]byte, error) {
	d, err := decodeUsers(raw)
	if errors.Is(err, errNewer) {
		return nil, fmt.Errorf("%w: the statistics per user", store.ErrNewerSchema)
	}
	if err != nil {
		return nil, err
	}
	return encodeUsers(d, MaxStored)
}

// ---- reading ----

// refreshUsers reads the document unless that was done a moment ago, and
// reports whether what is known may be out of date.
func (c *Collector) refreshUsers(ctx context.Context) (stale bool) {
	c.mu.Lock()
	p := c.per
	c.mu.Unlock()
	fresh := func() (bool, uint64) {
		c.mu.Lock()
		defer c.mu.Unlock()
		return p.base != nil && c.now().Sub(p.baseAt) < readFresh, p.gen
	}
	if ok, _ := fresh(); ok {
		return false
	}
	select {
	case p.reading <- struct{}{}:
		defer func() { <-p.reading }()
	case <-ctx.Done():
		return true
	}
	ok, gen := fresh()
	if ok {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	snap, err := p.b.Load(ctx)
	var d *userDocument
	if err == nil {
		d, err = decodeUsers(snap.Data[dataKey])
	}
	if err != nil {
		if ctx.Err() == nil {
			c.log.Warn("stats: cannot read the statistics per user; what is shown may be out of date", "store", p.kind, "err", err)
		}
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// A flush in the meantime has seen something newer.
	if p.gen == gen {
		p.base, p.baseAt = d, c.now()
		p.gen++
	}
	return false
}
