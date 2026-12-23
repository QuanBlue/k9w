package stats

import (
	"cmp"
	"context"
	"maps"
	"net/netip"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// The queries of the statistics per user: the counters of peruser.go joined
// with what the totals keep by user (tokens, models, time of use).

// Kinds of a UserRow.
const (
	KindAccount = "account"
	KindDeleted = "deleted"
	KindChat    = "chat"
	KindOther   = "other"
)

// UserRow is one user in the range.
type UserRow struct {
	Name string `json:"name"`
	// Kind is set by the caller, who knows the accounts.
	Kind         string   `json:"kind"`
	LastSeen     int64    `json:"lastSeen"`
	UseSeconds   int64    `json:"useSeconds"`
	Questions    int64    `json:"questions"`
	Turns        int64    `json:"turns"`
	TokensIn     int64    `json:"tokensIn"`
	TokensOut    int64    `json:"tokensOut"`
	Cost         float64  `json:"cost"`
	ErrorRate    float64  `json:"errorRate"`
	LoginsOK     int      `json:"loginsOk"`
	LoginsFailed int      `json:"loginsFailed"`
	Actions      int      `json:"actions"`
	Refused      int      `json:"refused"`
	Security     int      `json:"security"`
	Flags        []string `json:"flags"`
}

// UsersEnvelope is what both answers start with.
type UsersEnvelope struct {
	Range string `json:"range"`
	From  int64  `json:"from"`
	To    int64  `json:"to"`
	Now   int64  `json:"now"`
	// Since is when the counters per user started, 0 without them.
	Since int64 `json:"since"`
	Stale bool  `json:"stale"`
	// Available is false without a store of the counters per user: only what
	// the totals keep by user is there.
	Available bool `json:"available"`
	Scoped    bool `json:"scoped"`
}

// UsersResult lists the users of a range.
type UsersResult struct {
	UsersEnvelope
	Users []UserRow `json:"users"`
}

// UserInfo is the user of a UserDetail; the caller adds what the account says.
type UserInfo struct {
	UserRow
	Role     string   `json:"role"`
	Groups   []string `json:"groups"`
	Disabled bool     `json:"disabled"`
	LastIP   string   `json:"lastIp"`
}

// UserStep is one step of the series of a user.
type UserStep struct {
	T            int64          `json:"t"`
	Questions    int64          `json:"questions"`
	Turns        int64          `json:"turns"`
	TokensIn     int64          `json:"tokensIn"`
	TokensOut    int64          `json:"tokensOut"`
	UseSeconds   int64          `json:"useSeconds"`
	P95          int64          `json:"p95"`
	Outcomes     map[string]int `json:"outcomes"`
	LoginsOK     int            `json:"loginsOk"`
	LoginsFailed int            `json:"loginsFailed"`
	Actions      int            `json:"actions"`
	Refused      int            `json:"refused"`
}

// SignIns are the sign-ins of a user by how they ended.
type SignIns struct {
	OK        int `json:"ok"`
	Failed    int `json:"failed"`
	Failed2FA int `json:"failed_2fa"`
	Lockout   int `json:"lockout"`
}

// UserDetail is everything kept about one user in a range.
type UserDetail struct {
	UsersEnvelope
	Step      string         `json:"step"`
	User      UserInfo       `json:"user"`
	Points    []UserStep     `json:"points"`
	P50       int64          `json:"p50"`
	P95       int64          `json:"p95"`
	Outcomes  map[string]int `json:"outcomes"`
	Proposals map[string]int `json:"proposals"`
	SignIns   SignIns        `json:"signIns"`
	Models    []Row          `json:"models"`
	Tools     []Count        `json:"tools"`
	Actions   []Count        `json:"actions"`
	Refused   []Count        `json:"refused"`
	Security  []Count        `json:"security"`
}

// userView is what a query reads: the points of the totals and those of the
// counters per user.
type userView struct {
	env    UsersEnvelope
	step   string
	totals []*Bucket
	counts []*userBucket
	seen   map[string]int64
	ips    map[string]string
	names  map[string]struct{} // every name kept, also outside the range
}

func (c *Collector) userView(ctx context.Context, rng string, loc *time.Location) (*userView, error) {
	res, acc, err := c.points(ctx, rng, loc)
	if err != nil {
		return nil, err
	}
	v := &userView{
		env:  UsersEnvelope{Range: rng, From: res.From, To: res.To, Now: res.Now, Stale: res.Stale},
		step: res.Step, totals: acc, seen: map[string]int64{}, ips: map[string]string{}, names: map[string]struct{}{},
	}
	for _, b := range acc {
		v.counts = append(v.counts, &userBucket{T: b.T})
	}
	if c == nil {
		return v, nil
	}
	c.mu.Lock()
	tracked := c.per != nil
	c.mu.Unlock()
	if tracked && c.refreshUsers(ctx) {
		v.env.Stale = true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	saw := func(u string, t int64) {
		v.seen[u] = max(v.seen[u], t)
		v.names[u] = struct{}{}
	}
	stretches := func(m map[string][]span) {
		for u, s := range m {
			for _, x := range s {
				saw(u, x[1])
			}
		}
	}
	note := func(n names) {
		maps.Copy(v.names, n.users)
	}
	if c.base != nil {
		h, d := c.base.maps()
		note(namesOf(h, d))
		stretches(c.base.Recent)
	}
	if c.pending != nil {
		note(namesOf(c.pending.hours, c.pending.days))
		stretches(c.pending.use)
	}
	note(namesOf(c.hours, c.days))
	stretches(c.use)

	p := c.per
	if p == nil {
		return v, nil
	}
	v.env.Available = true
	v.env.Since = c.started.Unix()
	spec := ranges[rng]
	sr := series{pointStarts(spec.n, spec.step, time.Unix(res.Now, 0), loc), spec.step}
	add := func(m map[int64]*userBucket, day bool) {
		for _, b := range m {
			for u := range b.Users {
				v.names[u] = struct{}{}
			}
			if i := sr.at(b.T, day); i >= 0 {
				mergeUsers(v.counts[i], b, sameName)
			}
		}
	}
	extra := func(seen map[string]int64, ips map[string]string) {
		for u, t := range seen {
			saw(u, t)
		}
		maps.Copy(v.ips, ips)
	}
	written := uint64(0)
	if d := p.base; d != nil {
		h, days := d.maps()
		add(h, false)
		add(days, true)
		extra(d.Seen, d.IPs)
		if d.Since != 0 {
			v.env.Since = d.Since
		}
		written = d.Applied[c.writer].Seq
	}
	if b := p.pending; b != nil && b.seq > written {
		add(b.hours, false)
		add(b.days, true)
		extra(b.seen, b.ips)
	}
	add(p.hours, false)
	add(p.days, true)
	extra(p.seen, p.ips)
	return v, nil
}

// row sums one user over the range.
func (v *userView) row(name string, prices PriceFunc) (UserRow, *UserCounts) {
	r, n := UserRow{Name: name, Flags: []string{}, LastSeen: v.seen[name]}, &UserCounts{}
	marked := false
	for i, b := range v.totals {
		n.add(v.counts[i].Users[name])
		active := false
		for _, p := range b.Pairs {
			if p.U != name {
				continue
			}
			active = true
			r.Questions += p.Q
			r.Turns += p.T
			r.TokensIn += p.In
			r.TokensOut += p.Out
			if pi, po, ok := prices(p.M); ok {
				r.Cost += cost(p.In, p.Out, pi, po)
			}
		}
		if u, ok := b.Use[name]; ok {
			active = true
			r.UseSeconds += u.S
		}
		if active && v.seen[name] == 0 {
			// Before the counters: the step is all that is known.
			r.LastSeen = b.T
		}
		_, m := b.FlagUsers[name]
		marked = marked || m
	}
	r.UseSeconds = max(r.UseSeconds, 0)
	if t := n.Outcomes[OutDone] + n.Outcomes[OutStopped] + n.Outcomes[OutFailed] + n.Outcomes[OutLimit]; t > 0 {
		r.ErrorRate = float64(n.Outcomes[OutFailed]) / float64(t)
	}
	r.LoginsOK, r.LoginsFailed = n.LoginOK, n.LoginFail
	r.Actions, r.Refused, r.Security = sum(n.Actions), sum(refusals(n)), sum(n.Sec)
	if len(n.Flags) > 0 {
		r.Flags = slices.Sorted(maps.Keys(n.Flags))
	} else if marked {
		// Marked before the counters per user started: by what is not known.
		r.Flags = append(r.Flags, "flagged")
	}
	return r, n
}

// refusals is everything the user was refused, by kind: the requests, and what
// the assistant refused, which the counters keep as outcomes of turns.
func refusals(u *UserCounts) map[string]int {
	out := map[string]int{}
	mergeMap(&out, u.Refused)
	for o, kind := range map[string]string{OutBlocked: "ai_blocked", OutPolicy: "ai_policy"} {
		if n := u.Outcomes[o]; n > 0 {
			out[kind] = n
		}
	}
	return out
}

// Users lists the users with anything in the range, in the days of loc (nil:
// UTC), by tokens, then name; "other" last.
func (c *Collector) Users(ctx context.Context, rng string, loc *time.Location, prices PriceFunc) (UsersResult, error) {
	v, err := c.userView(ctx, rng, loc)
	if err != nil {
		return UsersResult{}, err
	}
	if prices == nil {
		prices = noPrices
	}
	in := map[string]struct{}{}
	for i, b := range v.totals {
		for _, p := range b.Pairs {
			in[p.U] = struct{}{}
		}
		for u, x := range b.Use {
			if x.S > 0 || x.N > 0 {
				in[u] = struct{}{}
			}
		}
		for u := range v.counts[i].Users {
			in[u] = struct{}{}
		}
	}
	out := UsersResult{UsersEnvelope: v.env, Users: []UserRow{}}
	for u := range in {
		r, _ := v.row(u, prices)
		out.Users = append(out.Users, r)
	}
	slices.SortFunc(out.Users, func(a, b UserRow) int {
		if (a.Name == Other) != (b.Name == Other) {
			if a.Name == Other {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(b.TokensIn+b.TokensOut, a.TokensIn+a.TokensOut), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

// User is the detail of one user; known is false when nothing at all is kept
// under that name, also outside the range.
func (c *Collector) User(ctx context.Context, name, rng string, loc *time.Location, prices PriceFunc) (_ UserDetail, known bool, _ error) {
	v, err := c.userView(ctx, rng, loc)
	if err != nil {
		return UserDetail{}, false, err
	}
	if prices == nil {
		prices = noPrices
	}
	_, known = v.names[name]
	row, n := v.row(name, prices)
	out := UserDetail{
		UsersEnvelope: v.env, Step: v.step, Points: make([]UserStep, len(v.totals)),
		User: UserInfo{UserRow: row, Groups: []string{}, LastIP: v.ips[name]},
		P50:  quantile(n.Dur, 0.5), P95: quantile(n.Dur, 0.95),
		Outcomes: filled(n.Outcomes), Proposals: filled(n.Proposals),
		SignIns: SignIns{OK: n.LoginOK, Failed: n.LoginFail, Failed2FA: n.Sec[SecFailed2FA], Lockout: n.Sec[SecLockout]},
		Tools:   counts(n.Tools, len(n.Tools)), Actions: counts(n.Actions, len(n.Actions)),
		Refused: counts(refusals(n), len(refusals(n))), Security: counts(n.Sec, len(n.Sec)),
	}
	models := map[string]*Row{}
	for i, b := range v.totals {
		u := v.counts[i].Users[name]
		if u == nil {
			u = &UserCounts{}
		}
		s := UserStep{
			T: b.T, UseSeconds: max(b.Use[name].S, 0), P95: quantile(u.Dur, 0.95), Outcomes: filled(u.Outcomes),
			LoginsOK: u.LoginOK, LoginsFailed: u.LoginFail, Actions: sum(u.Actions), Refused: sum(refusals(u)),
		}
		for _, p := range b.Pairs {
			if p.U != name {
				continue
			}
			s.Questions += p.Q
			s.Turns += p.T
			s.TokensIn += p.In
			s.TokensOut += p.Out
			m := models[p.M]
			if m == nil {
				m = &Row{Name: p.M}
				models[p.M] = m
			}
			m.Questions += p.Q
			m.TokensIn += p.In
			m.TokensOut += p.Out
			if pi, po, ok := prices(p.M); ok {
				m.Cost += cost(p.In, p.Out, pi, po)
			}
		}
		out.Points[i] = s
	}
	out.Models = rows(models, len(models))
	return out, known, nil
}

func filled(m map[string]int) map[string]int {
	if m == nil {
		return map[string]int{}
	}
	return m
}

// ByUserFromEntries counts audit entries (newest first) by user, for the
// statistics of a k9w cluster admin: ask the result for Users and User. There
// is no assistant usage and no time of use in it, as in FromEntries.
func ByUserFromEntries(entries []audit.Entry, now time.Time) *Collector {
	cur := now
	c := open(store.NewMemoryBackend(), KindAudit, 0, func() time.Time { return cur }, nil)
	c.TrackUsers(store.NewMemoryBackend(), KindAudit)
	for _, e := range slices.Backward(entries) {
		t, err := time.Parse(time.RFC3339Nano, e.Time)
		if err != nil || t.After(now) {
			continue
		}
		if t.Before(c.started) {
			c.started = t
		}
		cur = t
		c.per.saw(e.User, t.Unix())
		switch e.Action {
		case audit.SecurityEvent.String():
			// The line of an event that has no other: counted here, since Record
			// leaves it to who wrote it.
			if kind := detailValue(e.Detail, "kind"); overreach[kind] || abnormal[kind] {
				inc(&c.userLocked(e.User).Sec, kind, 1)
				c.refusedLocked(e.User, kind)
			}
		case audit.SuspectedAttack.String():
			if signal := detailValue(e.Detail, "signal"); e.User != "" && signal != "" {
				inc(&c.userLocked(e.User).Flags, signal, 1)
				if signal == SignalDestructive {
					inc(&c.userLocked(e.User).Sec, SecMassDestructive, 1)
				}
			}
		default:
			ev := audit.Event{Time: t, User: e.User, Action: audit.ActionOf(e.Action), Outcome: audit.OutcomeOf(e.Outcome), Resource: e.Resource, Name: e.Name, Detail: e.Detail}
			ev.SourceIP, _ = netip.ParseAddr(e.SourceIP)
			c.Record(ev)
		}
	}
	cur = now
	return c
}
