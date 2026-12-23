package stats

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

func tracked(b, users store.Backend, ck *clock) *Collector {
	c := NewShared(b, ck.now, nil)
	c.TrackUsers(users, KindSecret)
	return c
}

// anything records one random event of user.
func anything(r *rand.Rand, c *Collector, user string) {
	ip := netip.MustParseAddr("10.0.0.8")
	ev := func(a audit.Action, o audit.Outcome, detail string) {
		c.Record(audit.Event{User: user, Action: a, Outcome: o, SourceIP: ip, Detail: detail})
	}
	switch r.IntN(16) {
	case 0, 1:
		out := []string{OutDone, OutDone, OutStopped, OutFailed, OutLimit}[r.IntN(5)]
		c.Turn(TurnRec{User: user, Model: "p/m", Ask: true, In: 100, Out: 10, Dur: time.Duration(r.IntN(60000)) * time.Millisecond, Outcome: out})
	case 2:
		c.Tool(user, fmt.Sprintf("tool%d", r.IntN(12)))
	case 3:
		c.Proposal(user, "done")
	case 4:
		c.Refuse(user, "rate_limited")
	case 5:
		ev(audit.Login, audit.Success, "")
	case 6:
		ev(audit.Login, audit.Failure, "")
	case 7:
		ev(audit.TOTPVerify, audit.Failure, "")
	case 8:
		ev(audit.Lockout, audit.Denied, "scope=name wait=30s")
	case 9:
		ev(audit.ObjectDelete, audit.Success, "cluster=prod")
	case 10:
		ev(audit.ObjectApply, audit.Denied, "cluster=prod")
	case 11:
		ev(audit.ProtectedNamespaceDenied, audit.Denied, "cluster=prod")
	case 12:
		ev(audit.FeatureDenied, audit.Denied, "")
	case 13:
		ev(audit.AIBlocked, audit.Denied, "category=harmful")
	case 14:
		c.SecurityIn(SecForbidden, user, ip.String(), "prod")
	case 15:
		c.Active(user)
		ev(audit.LoginRefused, audit.Denied, "suppressed=3")
	}
}

// usersMatchTotals fails unless the users add up to the totals of the Overview.
func usersMatchTotals(t *testing.T, c *Collector) {
	t.Helper()
	all, err := c.Snapshot(t.Context(), "7d", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	list, err := c.Users(t.Context(), "7d", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got UserRow
	sums := map[string]map[string]int{"out": {}, "act": {}, "ref": {}, "sec": {}, "prop": {}, "tools": {}}
	addAll := func(m map[string]int, cs []Count) {
		for _, x := range cs {
			m[x.Name] += x.Count
		}
	}
	for _, u := range list.Users {
		got.Questions += u.Questions
		got.Turns += u.Turns
		got.TokensIn += u.TokensIn
		got.LoginsOK += u.LoginsOK
		got.LoginsFailed += u.LoginsFailed
		got.Actions += u.Actions
		got.Refused += u.Refused
		got.Security += u.Security
		d, known, err := c.User(t.Context(), u.Name, "7d", nil, nil)
		if err != nil || !known {
			t.Fatalf("%s: %v %v", u.Name, known, err)
		}
		for k, n := range d.Outcomes {
			sums["out"][k] += n
		}
		for k, n := range d.Proposals {
			sums["prop"][k] += n
		}
		addAll(sums["act"], d.Actions)
		addAll(sums["ref"], d.Refused)
		addAll(sums["sec"], d.Security)
		addAll(sums["tools"], d.Tools)
		var steps UserStep
		for _, p := range d.Points {
			steps.Turns += p.Turns
			steps.Actions += p.Actions
			steps.Refused += p.Refused
			steps.LoginsOK += p.LoginsOK
		}
		if steps.Turns != u.Turns || steps.Actions != u.Actions || steps.Refused != u.Refused || steps.LoginsOK != u.LoginsOK {
			t.Fatalf("%s: the steps do not add up: %+v %+v", u.Name, steps, u)
		}
	}
	w := all.Totals
	if got.Questions != w.Questions || got.Turns != w.Turns || got.TokensIn != w.TokensIn || got.LoginsOK != w.LoginsOK ||
		got.LoginsFailed != w.LoginsFailed || got.Actions != w.Actions || got.Security != all.Security.Total {
		t.Fatalf("the users do not add up to the totals:\n%+v\n%+v security %d", got, w, all.Security.Total)
	}
	want := map[string]map[string]int{"out": w.Outcomes, "act": {}, "ref": {}, "sec": {}, "prop": {}, "tools": {}}
	addAll(want["act"], all.Top.Actions)
	addAll(want["ref"], all.Top.Refused)
	addAll(want["sec"], all.Security.Kinds)
	addAll(want["prop"], all.Top.Proposals)
	addAll(want["tools"], all.Top.Tools)
	// The refusals of a user hold more than those of the Overview: what the
	// assistant refused, and the requests that are security events only.
	ref, tot := sums["ref"], want["ref"]
	if ref["ai_blocked"] != w.Outcomes[OutBlocked] || ref["ai_policy"] != w.Outcomes[OutPolicy] ||
		ref["forbidden"] < tot["forbidden"] || ref["forbidden"] > tot["forbidden"]+want["sec"][SecForbidden] || got.Refused != sum(ref) {
		t.Fatalf("refused: users %v, totals %v", ref, tot)
	}
	for _, k := range []string{"ai_blocked", "ai_policy", "forbidden"} {
		delete(ref, k)
		delete(tot, k)
	}
	for k := range want {
		if !maps.Equal(want[k], sums[k]) {
			t.Fatalf("%s: users %v, totals %v", k, sums[k], want[k])
		}
	}
}

func TestUsersAddUpToTheTotals(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	ck := &clock{t0}
	totals, users := &flaky{Backend: store.NewMemoryBackend()}, &flaky{Backend: store.NewMemoryBackend()}
	reps := []*Collector{tracked(totals, users, ck), tracked(totals, users, ck)}
	names := []string{"alice", "bob", "carol", "_telegram", ""}
	for i := range 4000 {
		anything(r, reps[i%2], names[r.IntN(len(names))])
		if i%100 == 99 {
			// Writes that fail before or after they were done.
			users.set(i%700 == 699, i/100%3)
			totals.set(false, i/100%2)
			_ = reps[i/100%2].Flush()
			ck.t = ck.t.Add(3 * time.Hour) // hours become days on the way
			if i%2000 == 1999 {
				users.set(false, 0)
				totals.set(false, 0)
				_ = reps[0].Flush()
				ck.t = ck.t.Add(readFresh)
			}
		}
	}
	users.set(false, 0)
	totals.set(false, 0)
	for range 3 {
		if err := errors.Join(reps[0].Flush(), reps[1].Flush()); err != nil {
			t.Fatal(err)
		}
	}
	ck.t = ck.t.Add(readFresh)
	usersMatchTotals(t, reps[0])
	usersMatchTotals(t, reps[1])
	// What is not written yet counts too, and a new process sees it all.
	anything(r, reps[0], "alice")
	usersMatchTotals(t, reps[0])
	_ = reps[0].Close()
	usersMatchTotals(t, tracked(totals, users, ck))
}

func userRow(t *testing.T, c *Collector, name string) UserRow {
	t.Helper()
	res, err := c.Users(t.Context(), "24h", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range res.Users {
		if u.Name == name {
			return u
		}
	}
	return UserRow{}
}

func TestUserCountsOfTwoReplicasAndUnclearWrites(t *testing.T) {
	ck := &clock{t0}
	totals, users := store.NewMemoryBackend(), &flaky{Backend: store.NewMemoryBackend()}
	a, b := tracked(totals, users, ck), tracked(totals, users, ck)
	del := audit.Event{User: "alice", Action: audit.ObjectDelete, Outcome: audit.Success}
	a.Record(del)
	b.Record(del)
	users.set(false, 1) // the write happens, its answer is lost
	if err := a.Flush(); err == nil {
		t.Fatal("the unclear write should be reported")
	}
	a.Record(del) // counted after the batch that is tried again
	if err := errors.Join(a.Flush(), b.Flush(), a.Flush(), b.Flush()); err != nil {
		t.Fatal(err)
	}
	ck.t = ck.t.Add(readFresh)
	for _, c := range []*Collector{a, b} {
		if n := userRow(t, c, "alice").Actions; n != 3 {
			t.Fatalf("%d actions, want 3", n)
		}
	}
	// A store that is away: the counts wait, and the answer says it may be old.
	users.set(true, 0)
	a.Record(del)
	if a.Flush() == nil {
		t.Fatal("no error")
	}
	ck.t = ck.t.Add(readFresh)
	res, err := a.Users(t.Context(), "24h", nil, nil)
	if err != nil || !res.Stale || !res.Available || res.Users[0].Actions != 4 {
		t.Fatalf("%+v %v", res, err)
	}
	users.set(false, 0)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if n := userRow(t, tracked(totals, users, ck), "alice").Actions; n != 4 {
		t.Fatalf("after a restart: %d", n)
	}
}

func TestUserDetail(t *testing.T) {
	ck := &clock{t0}
	c := tracked(store.NewMemoryBackend(), store.NewMemoryBackend(), ck)
	ip := netip.MustParseAddr("10.0.0.8")
	c.Turn(TurnRec{User: "alice", Model: "p/m", Ask: true, In: 1e6, Out: 0, Dur: 2 * time.Second, Outcome: OutDone})
	c.Turn(TurnRec{User: "alice", Model: "p/x", Dur: 2 * time.Second, Outcome: OutFailed})
	c.Turn(TurnRec{User: "bob", Model: "p/m", Outcome: OutDone})
	c.Record(audit.Event{User: "alice", Action: audit.Login, Outcome: audit.Success, SourceIP: ip})
	// Someone else trying alice's name is not where alice was.
	c.Record(audit.Event{User: "alice", Action: audit.Login, Outcome: audit.Failure, SourceIP: netip.MustParseAddr("203.0.113.1")})
	c.Record(audit.Event{User: "alice", Action: audit.TOTPVerify, Outcome: audit.Failure})
	c.Record(audit.Event{User: "alice", Action: audit.Lockout, Outcome: audit.Denied})
	// A chat identity counts for the account behind it when that is known.
	c.Record(audit.Event{User: "_telegram", Account: "alice", Action: audit.AIBlocked, Outcome: audit.Denied})
	c.Active("alice")
	ck.t = ck.t.Add(2 * time.Minute)
	c.Active("alice")
	d, known, err := c.User(t.Context(), "alice", "24h", nil, price)
	if err != nil || !known {
		t.Fatal(known, err)
	}
	u := d.User
	if u.Questions != 1 || u.Turns != 2 || u.TokensIn != 1e6 || u.Cost == 0 || u.ErrorRate != 0.5 || u.UseSeconds != 120 ||
		u.LastSeen != ck.t.Unix() || u.LastIP != "10.0.0.8" || u.Refused != 2 { // the lockout and the blocked question
		t.Fatalf("%+v", u)
	}
	if d.SignIns != (SignIns{OK: 1, Failed: 1, Failed2FA: 1, Lockout: 1}) || d.Outcomes[OutBlocked] != 1 || d.P95 < 1000 ||
		len(d.Models) != 2 || len(d.Points) != 24 || d.Step != "hour" || !d.Available || d.Since != t0.Unix() {
		t.Fatalf("%+v", d)
	}
	if _, known, _ := c.User(t.Context(), "nobody", "24h", nil, nil); known {
		t.Fatal("nobody is known")
	}
	if _, err := c.Users(t.Context(), "1y", nil, nil); err == nil {
		t.Fatal("range")
	}
	if _, _, err := c.User(t.Context(), "alice", "1y", nil, nil); err == nil {
		t.Fatal("range")
	}
	// Lists are never null.
	raw, _ := json.Marshal(d)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	for _, k := range []string{"points", "tools", "actions", "refused", "security", "models", "outcomes", "proposals"} {
		if m[k] == nil {
			t.Fatalf("%s is null", k)
		}
	}
}

func TestUsersWithoutAStore(t *testing.T) {
	ck := &clock{t0}
	c := shared(store.NewMemoryBackend(), ck)
	c.TrackUsers(nil, KindSecret)
	ask(c, "ann")
	c.Record(audit.Event{User: "ann", Action: audit.ObjectDelete, Outcome: audit.Success})
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	res, err := c.Users(t.Context(), "24h", nil, nil)
	if err != nil || res.Available || res.Since != 0 || len(res.Users) != 1 || res.Users[0].Questions != 1 || res.Users[0].Actions != 0 ||
		res.Users[0].LastSeen == 0 {
		t.Fatalf("%+v %v", res, err)
	}
	var none *Collector
	none.TrackUsers(store.NewMemoryBackend(), KindMemory)
	if res, err := none.Users(t.Context(), "24h", nil, nil); err != nil || res.Available || len(res.Users) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestUserFlags(t *testing.T) {
	ck := &clock{t0}
	c := tracked(store.NewMemoryBackend(), store.NewMemoryBackend(), ck)
	for range OverThreshold {
		c.Security(SecForbidden, "bob", "10.0.0.9")
	}
	for range DestructThreshold {
		c.Record(audit.Event{User: "eve", Action: audit.ObjectDelete, Outcome: audit.Success})
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	if f := userRow(t, c, "bob").Flags; len(f) != 1 || f[0] != SignalOverreach {
		t.Fatalf("bob: %v", f)
	}
	if n := userRow(t, c, "bob").Refused; n != OverThreshold {
		t.Fatalf("bob was refused %d times", n)
	}
	if u := userRow(t, c, "eve"); len(u.Flags) != 1 || u.Flags[0] != SignalDestructive || u.Security != 1 {
		t.Fatalf("eve: %+v", u)
	}
	usersMatchTotals(t, c)
}

func TestUserNamesAreBounded(t *testing.T) {
	ck := &clock{t0}
	c := tracked(store.NewMemoryBackend(), store.NewMemoryBackend(), ck)
	for round := range 2 {
		for i := range MaxUsers {
			c.Record(audit.Event{User: fmt.Sprintf("u%d-%d", round, i), Action: audit.ObjectDelete, Outcome: audit.Success})
		}
		if err := c.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	res, _ := c.Users(t.Context(), "24h", nil, nil)
	if n := len(res.Users); n != MaxUsers+1 || res.Users[n-1].Name != Other || res.Users[n-1].Actions != MaxUsers {
		t.Fatalf("%d users, last %+v", n, res.Users[n-1])
	}
}

func TestUserStoreNewerDamagedAndRetention(t *testing.T) {
	ck := &clock{t0}
	users := store.NewMemoryBackend()
	put := func(raw string) {
		snap, _ := users.Load(t.Context())
		if err := users.Save(t.Context(), snap, map[string][]byte{dataKey: []byte(raw)}); err != nil {
			t.Fatal(err)
		}
	}
	put(`{"version":99}`)
	c := tracked(store.NewMemoryBackend(), users, ck)
	c.Refuse("ann", "forbidden")
	if err := c.Flush(); !errors.Is(err, errNewer) {
		t.Fatal(err)
	}
	if snap, _ := users.Load(t.Context()); string(snap.Data[dataKey]) != `{"version":99}` {
		t.Fatal("a newer document was changed")
	}
	if _, err := UsersForSecret([]byte(`{"version":99}`)); !errors.Is(err, store.ErrNewerSchema) {
		t.Fatal(err)
	}
	put(`{"version":`)
	if _, err := UsersForSecret([]byte(`{"version":`)); err == nil {
		t.Fatal("damaged")
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	if n := userRow(t, c, "ann").Refused; n != 1 {
		t.Fatalf("%d refused", n)
	}
	snap, _ := users.Load(t.Context())
	if _, err := UsersForSecret(snap.Data[dataKey]); err != nil {
		t.Fatal(err)
	}
	ck.t = ck.t.Add(Retention + 48*time.Hour)
	c.Refuse("bob", "forbidden")
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, known, _ := c.User(t.Context(), "ann", "30d", nil, nil); known {
		t.Fatal("kept beyond the retention")
	}
}

func TestUserFileOfLocalMode(t *testing.T) {
	dir, ck := t.TempDir(), &clock{t0}
	open := func() *Collector {
		c, err := New(dir, ck.now, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.TrackUsers(UserFile(dir), KindFile)
		return c
	}
	c := open()
	c.Refuse("ann", "forbidden")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dir, UserFileName)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal(st, err)
	}
	if n := userRow(t, open(), "ann").Refused; n != 1 {
		t.Fatalf("after a restart: %d", n)
	}
}

func TestActivityAloneIsWrittenRarely(t *testing.T) {
	ck := &clock{t0}
	users := &flaky{Backend: store.NewMemoryBackend()}
	c := tracked(store.NewMemoryBackend(), users, ck)
	for range 60 { // half an hour of clicks
		c.Active("ann")
		if err := c.Flush(); err != nil {
			t.Fatal(err)
		}
		ck.t = ck.t.Add(FlushEvery)
	}
	if users.writes > 4 {
		t.Fatalf("%d writes", users.writes)
	}
	if u := userRow(t, c, "ann"); u.LastSeen != ck.t.Add(-FlushEvery).Unix() {
		t.Fatalf("last seen %d", u.LastSeen)
	}
}

func TestByUserFromEntries(t *testing.T) {
	entry := func(ago time.Duration, user, action, outcome, detail string) audit.Entry {
		return audit.Entry{Time: t0.Add(-ago).Format(time.RFC3339Nano), User: user, SourceIP: "10.0.0.8", Action: action, Outcome: outcome, Detail: detail}
	}
	c := ByUserFromEntries([]audit.Entry{
		{Time: "bad"},
		entry(-time.Hour, "bob", "delete", "success", ""), // in the future
		entry(time.Minute, "bob", "suspected_attack", "denied", "signal=user_overreach count=10 cluster=prod"),
		entry(2*time.Minute, "bob", "security_event", "denied", "kind=forbidden cluster=prod"),
		entry(3*time.Minute, "bob", "delete", "success", "cluster=prod"),
		entry(50*time.Hour, "ann", "protected_namespace_denied", "denied", "cluster=prod"),
	}, t0)
	res, err := c.Users(t.Context(), "7d", nil, nil)
	if err != nil || len(res.Users) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if b := res.Users[1]; b.Name != "bob" || b.Actions != 1 || b.Security != 1 || len(b.Flags) != 1 || b.LastSeen != t0.Add(-time.Minute).Unix() {
		t.Fatalf("%+v", b)
	}
	if a := res.Users[0]; a.Name != "ann" || a.Refused != 1 || a.Security != 1 {
		t.Fatalf("%+v", a)
	}
}

// WP0 of the plan: 200 users over the whole retention, each with a working
// day's mix of counts. The sizes and times are in section 3 of the plan.
func TestUserStatsMeasured(t *testing.T) {
	sizes := []int{50, MaxUsers}
	if raceEnabled {
		sizes = sizes[1:] // the size that must fit
	}
	for _, active := range sizes {
		r := rand.New(rand.NewPCG(7, 7))
		d := fullUsers(r, active)
		plain, _ := json.Marshal(d)
		start := time.Now()
		raw, err := encodeUsers(d, 1<<30)
		took := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		start = time.Now()
		fitted, err := encodeUsers(d, MaxStored)
		if err != nil || len(fitted) > MaxStored {
			t.Fatal(len(fitted), err)
		}
		t.Logf("%d users: JSON %d KiB, stored %d KiB in %v; within the limit %d KiB, %d days and %d hours kept, in %v",
			active, len(plain)>>10, len(raw)>>10, took.Round(time.Millisecond), len(fitted)>>10, len(d.Days), len(d.Hours), time.Since(start).Round(time.Millisecond))
		if len(d.Days) == 0 {
			t.Fatal("no day left")
		}
	}
	// What cannot be merged any more is folded, and in the end dropped.
	d := fullUsers(rand.New(rand.NewPCG(7, 7)), 50)
	if raw, err := encodeUsers(d, 4<<10); err != nil || len(raw) > 4<<10 {
		t.Fatal(len(raw), err)
	}
	if _, err := encodeUsers(d, 1); err == nil {
		t.Fatal("no error")
	}
}

// fullUsers is a document of active users over 48 hours and 90 days. A user
// works on five days a week and eight hours of a day.
func fullUsers(r *rand.Rand, active int) *userDocument {
	d := &userDocument{Version: UserSchema, Seen: map[string]int64{}, IPs: map[string]string{}}
	few := func(names []string, share float64, top int) map[string]int {
		m := map[string]int{}
		for _, n := range names {
			if r.Float64() < share {
				m[n] = 1 + r.IntN(top)
			}
		}
		return m
	}
	tools := []string{"list", "get_yaml", "describe", "events", "logs", "usage", "helm_list", "helm_history", "query_metrics", "list_kinds"}
	acts := []string{"apply", "delete", "scale", "restart", "exec_start", "secret_reveal", "port_forward", "logs", "helm_values", "set_image", "rollout_undo"}
	fill := func(t int64, share float64, top int) *userBucket {
		b := &userBucket{T: t}
		for i := range active {
			if r.Float64() > share {
				continue
			}
			u := b.of(fmt.Sprintf("firstname.lastname%03d", i))
			u.Outcomes = few([]string{OutDone, OutStopped, OutFailed, OutBlocked}, 0.5, top)
			u.Dur = make([]int, nDur)
			for range top {
				u.Dur[4+r.IntN(9)]++
			}
			u.Tools, u.Actions = few(tools, 0.5, top*2), few(acts, 0.4, top)
			u.Proposals, u.Refused = few([]string{"done", "rejected"}, 0.3, top), few([]string{"forbidden", "protected", "rate_limited"}, 0.3, top)
			u.Sec = few([]string{SecForbidden, SecFailedLogin, SecProtected}, 0.3, top)
			u.LoginOK = r.IntN(3)
			d.Seen[fmt.Sprintf("firstname.lastname%03d", i)], d.IPs[fmt.Sprintf("firstname.lastname%03d", i)] = t0.Unix(), "10.20.30.40"
		}
		return b
	}
	for i := range 90 {
		d.Days = append(d.Days, fill(dayOf(t0.Unix())-int64(92-i)*86400, 0.7, 8))
	}
	for i := range 48 {
		d.Hours = append(d.Hours, fill(hourOf(t0)-int64(47-i)*3600, 0.33, 2))
	}
	return d
}

func BenchmarkEncodeUsers(b *testing.B) {
	d := fullUsers(rand.New(rand.NewPCG(7, 7)), MaxUsers)
	for b.Loop() {
		if _, err := encodeUsers(d, 1<<30); err != nil {
			b.Fatal(err)
		}
	}
}
