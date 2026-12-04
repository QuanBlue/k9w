package auth

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// loginState is what the limits per name, per (name, address) and per known
// device remember (ratelimit.go). It is the same in memory and in the store:
// the document of the logins backend (Secret k9w-logins, or logins.json next
// to the users file). Names, pairs and devices are stored under HMACs
// (guard.go): the document must not collect what people type into the
// username field, nor the addresses they come from.
//
// Every change is a function of the state and its own time, so that a batch
// of changes can be applied again to a newer copy after a write conflict.
type loginState struct {
	cfg     RateLimits
	names   map[string]*nameRec
	pairs   map[string]*waitRec
	devices map[string]*waitRec
}

// nameRec is one name, over every address and device.
type nameRec struct {
	// Level counts the failures from devices that are not known, leaking
	// NameCap per NameCapPer, as of LevelAt (Unix ms).
	Level   float64 `json:"l,omitempty"`
	LevelAt int64   `json:"la,omitempty"`
	// Since counts the failures since the last success, shown to the account
	// at its next sign-in; Last is the latest failure (Unix ms).
	Since int   `json:"s,omitempty"`
	Last  int64 `json:"lf,omitempty"`
	// Capped is when Level last reached the cap (Unix ms), for the warnings.
	Capped int64 `json:"c,omitempty"`
	// Acct: the name is an existing account. Such records are kept apart from
	// invented names, which can then neither evict nor crowd them out.
	Acct bool `json:"x,omitempty"`
}

// waitRec is one (name, address) pair or one known device: consecutive
// failures and the latest (Unix ms). Name is the key of its name, so that an
// unlock finds it.
type waitRec struct {
	Name string `json:"n"`
	F    int    `json:"f"`
	Last int64  `json:"lf"`
}

// The bounds of the document; together they keep it far below the 1 MiB of a
// Secret (about 80 bytes a record). Variables for the tests.
var (
	maxSharedNames    = 1000 // names that are not accounts
	maxSharedAccounts = 2000
	maxSharedPairs    = 2000
	maxSharedDevices  = 1000
)

func newLoginState(cfg RateLimits) *loginState {
	return &loginState{cfg: cfg, names: map[string]*nameRec{}, pairs: map[string]*waitRec{}, devices: map[string]*waitRec{}}
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// level is the name's failure level at now.
func (s *loginState) level(n *nameRec, now time.Time) float64 {
	if n == nil || n.Level <= 0 {
		return 0
	}
	el := now.Sub(fromMillis(n.LevelAt))
	if el <= 0 {
		return n.Level
	}
	return max(0, n.Level-float64(el)/float64(s.cfg.NameCapPer)*float64(s.cfg.NameCap))
}

// failures is the count of r that still counts at now.
func (s *loginState) failures(r *waitRec, now time.Time) int {
	if r == nil || now.Sub(fromMillis(r.Last)) > s.cfg.ForgetAfter {
		return 0
	}
	return r.F
}

// until is when the wait of r ends (zero when there is none).
func (s *loginState) until(r *waitRec, now time.Time) time.Time {
	f := s.failures(r, now)
	if w := s.cfg.waitAfter(f); w > 0 {
		return fromMillis(r.Last).Add(w)
	}
	return time.Time{}
}

// waitFor is how long an attempt on r must wait with inflight attempts of it
// still open: 0 when it may go ahead. While attempts are open the next one is
// admitted only if their failing would start no wait.
func (s *loginState) waitFor(r *waitRec, inflight int, now time.Time) time.Duration {
	if u := s.until(r, now); now.Before(u) {
		return u.Sub(now)
	}
	if inflight > 0 && s.cfg.waitAfter(s.failures(r, now)+inflight) > 0 {
		return time.Second
	}
	return 0
}

// capWait is how long an attempt from a device that is not known must wait
// for the name's level, with inflight such attempts open.
func (s *loginState) capWait(nk string, inflight int, now time.Time) time.Duration {
	over := s.level(s.names[nk], now) + float64(inflight) + 1 - float64(s.cfg.NameCap)
	if over <= 0 {
		return 0
	}
	return max(time.Second, time.Duration(over/float64(s.cfg.NameCap)*float64(s.cfg.NameCapPer)))
}

// overCap says whether a name at level stops devices that are not known: the
// next failure would pass the cap (capWait refuses that attempt). The level
// drains continuously, so "reached the cap" must use the same test.
func (s *loginState) overCap(level float64) bool {
	return level+1 > float64(s.cfg.NameCap)
}

func (s *loginState) name(nk string) *nameRec {
	n := s.names[nk]
	if n == nil {
		n = &nameRec{}
		s.names[nk] = n
	}
	return n
}

// failure is one failed attempt: the name, and either its pair (a device that
// is not known) or its device.
type failure struct {
	nk, pk, dk string
	exists     bool
	at         time.Time
}

// failResult is what a failure started.
type failResult struct {
	// wait is the wait the failure started for its pair or device.
	wait time.Duration
	// scope is "pair" or "device": what the wait applies to.
	scope string
	// capped: the name reached its cap with this failure.
	capped bool
	// ended: a session check failed too often and its session was ended.
	ended bool
}

func (s *loginState) fail(f failure) failResult {
	var out failResult
	n := s.name(f.nk)
	n.Acct = n.Acct || f.exists
	if f.at.Sub(fromMillis(n.Last)) > s.cfg.ForgetAfter {
		n.Since = 0
	}
	n.Since++
	n.Last = millis(f.at)
	m, k := s.pairs, f.pk
	out.scope = "pair"
	if f.dk != "" {
		m, k = s.devices, f.dk
		out.scope = "device"
	} else {
		before := s.level(n, f.at)
		n.Level, n.LevelAt = before+1, millis(f.at)
		if s.overCap(n.Level) && !s.overCap(before) {
			n.Capped = millis(f.at)
			out.capped = true
		}
	}
	r := m[k]
	if r == nil {
		r = &waitRec{Name: f.nk}
		m[k] = r
	}
	r.F = s.failures(r, f.at) + 1
	r.Last = millis(f.at)
	out.wait = s.cfg.waitAfter(r.F)
	return out
}

// recentFailures is what a successful sign-in shows: the failures on the name
// since the previous success.
type recentFailures struct {
	Count int
	Last  time.Time
}

// succeed ends the waits of the pair or device of a successful sign-in and
// returns the failures on the name since the previous one. The level of the
// name stays: a success does not mean that someone else stopped guessing.
func (s *loginState) succeed(nk, pk, dk string, at time.Time) recentFailures {
	delete(s.pairs, pk)
	delete(s.devices, dk)
	n := s.names[nk]
	if n == nil {
		return recentFailures{}
	}
	var out recentFailures
	if at.Sub(fromMillis(n.Last)) <= s.cfg.ForgetAfter {
		out = recentFailures{Count: n.Since, Last: fromMillis(n.Last)}
	}
	n.Since = 0
	if s.level(n, at) <= 0 {
		delete(s.names, nk)
	}
	return out
}

// unlock forgets everything about a name: its level, its pairs and its
// devices. It reports whether there was anything.
func (s *loginState) unlock(nk string) bool {
	_, found := s.names[nk]
	delete(s.names, nk)
	for _, m := range []map[string]*waitRec{s.pairs, s.devices} {
		for k, r := range m {
			if r.Name == nk {
				delete(m, k)
				found = true
			}
		}
	}
	return found
}

// prune drops what no longer matters at now and enforces the bounds.
func (s *loginState) prune(now time.Time) {
	for _, m := range []map[string]*waitRec{s.pairs, s.devices} {
		for k, r := range m {
			if s.failures(r, now) == 0 {
				delete(m, k)
			}
		}
	}
	for k, n := range s.names {
		if n.Capped != 0 && now.Sub(fromMillis(n.Capped)) > s.cfg.NameCapPer && !s.overCap(s.level(n, now)) {
			n.Capped = 0
		}
		if n.Since != 0 && now.Sub(fromMillis(n.Last)) > s.cfg.ForgetAfter {
			n.Since = 0
		}
		if s.level(n, now) < 1e-3 && n.Since == 0 && n.Capped == 0 {
			delete(s.names, k)
		}
	}
	s.bound(now)
}

// bound drops records beyond the bounds: invented names and their records
// first, then those that make nobody wait, then the fewest failures and the
// oldest.
func (s *loginState) bound(now time.Time) {
	acct := func(nk string) bool { n := s.names[nk]; return n != nil && n.Acct }
	var invented, accounts []string
	for k, n := range s.names {
		if n.Acct {
			accounts = append(accounts, k)
		} else {
			invented = append(invented, k)
		}
	}
	nameOrder := func(a, b string) int {
		x, y := s.names[a], s.names[b]
		return cmp.Or(cmp.Compare(s.level(x, now), s.level(y, now)), cmp.Compare(x.Last, y.Last), cmp.Compare(a, b))
	}
	for _, c := range []struct {
		keys []string
		max  int
	}{{invented, maxSharedNames}, {accounts, maxSharedAccounts}} {
		if over := len(c.keys) - c.max; over > 0 {
			slices.SortFunc(c.keys, nameOrder)
			for _, k := range c.keys[:over] {
				delete(s.names, k)
			}
		}
	}
	for _, c := range []struct {
		m   map[string]*waitRec
		max int
	}{{s.pairs, maxSharedPairs}, {s.devices, maxSharedDevices}} {
		over := len(c.m) - c.max
		if over <= 0 {
			continue
		}
		keys := slices.SortedFunc(maps.Keys(c.m), func(a, b string) int {
			x, y := c.m[a], c.m[b]
			bi := func(v bool) int {
				if v {
					return 1
				}
				return 0
			}
			return cmp.Or(
				cmp.Compare(bi(acct(x.Name)), bi(acct(y.Name))),
				cmp.Compare(bi(now.Before(s.until(x, now))), bi(now.Before(s.until(y, now)))),
				cmp.Compare(x.F, y.F), cmp.Compare(x.Last, y.Last), cmp.Compare(a, b))
		})
		for _, k := range keys[:over] {
			delete(c.m, k)
		}
	}
}

func (s *loginState) clone() *loginState {
	c := newLoginState(s.cfg)
	for k, n := range s.names {
		v := *n
		c.names[k] = &v
	}
	for k, r := range s.pairs {
		v := *r
		c.pairs[k] = &v
	}
	for k, r := range s.devices {
		v := *r
		c.devices[k] = &v
	}
	return c
}

// --- the document -----------------------------------------------------------

const (
	// loginsDataKey is the key of the document in the logins backend. The
	// format of earlier releases was under "logins"; it is removed on the
	// first write (its lockouts are forgotten, see CHANGELOG).
	loginsDataKey       = "logins2"
	legacyLoginsDataKey = "logins"
	loginsVersion       = 2
)

type loginDocument struct {
	V       int                 `json:"v"`
	Names   map[string]*nameRec `json:"n,omitempty"`
	Pairs   map[string]*waitRec `json:"p,omitempty"`
	Devices map[string]*waitRec `json:"d,omitempty"`
}

// decodeLogins reads the document. A damaged one yields an empty state and
// the error.
func decodeLogins(raw []byte, cfg RateLimits) (*loginState, error) {
	s := newLoginState(cfg)
	if len(raw) == 0 {
		return s, nil
	}
	var doc loginDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return s, fmt.Errorf("%w: %s: %v", store.ErrCorrupt, loginsDataKey, err)
	}
	if doc.V != loginsVersion {
		return s, fmt.Errorf("%w: %s: version %d", store.ErrCorrupt, loginsDataKey, doc.V)
	}
	for k, n := range doc.Names {
		if n != nil {
			s.names[k] = n
		}
	}
	for k, r := range doc.Pairs {
		if r != nil {
			s.pairs[k] = r
		}
	}
	for k, r := range doc.Devices {
		if r != nil {
			s.devices[k] = r
		}
	}
	return s, nil
}

func (s *loginState) encode() ([]byte, error) {
	return json.Marshal(loginDocument{V: loginsVersion, Names: s.names, Pairs: s.pairs, Devices: s.devices})
}
