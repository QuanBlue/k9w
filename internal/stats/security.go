package stats

import (
	"cmp"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

// Security events: likely attacks or deliberate sabotage.
//
// Each event is counted in the hourly bucket under its kind, and under the user
// name (if known) and the client address (if known). Nothing else of the request
// is kept: no password, token, header or body.
//
// Some of it is marked as suspicious, when one address or one user does enough
// within a short window. The replicas of a cluster each see a part, so a process
// counts per minute and the central document keeps the recent minutes: the
// write that adds them up and finds a threshold crossed marks the name and
// reports one Alert, which the app writes to the audit log. A mark is therefore
// at most FlushEvery late, and it is made once per window for all replicas.

// Kinds of security events.
const (
	// Credential guessing.
	SecFailedLogin = "failed_login"
	SecFailed2FA   = "failed_2fa"
	SecLockout     = "lockout" // a lockout, a login cap, or an attempt refused by a limit
	// Privilege overreach.
	SecProtected = "protected"      // protected namespaces and k9w's own objects
	SecForbidden = "forbidden"      // refused by k9w's roles or by the cluster (403)
	SecFeature   = "feature_denied" // a feature that is switched off (shell, port forward, writes)
	// Abnormal requests.
	SecCSRF      = "csrf"
	SecOrigin    = "bad_origin"
	SecSession   = "bad_session" // a forged cookie, or an ended or expired session used again
	SecWebSocket = "ws_refused"
	SecBadBody   = "bad_body" // a body that is not JSON
	// Sabotage and the assistant.
	SecMassDestructive = "mass_destructive"
	SecAIMisuse        = "ai_misuse"
)

// Signals of an Alert.
const (
	SignalGuessing    = "credential_guessing" // an address
	SignalProbing     = "ip_probing"          // an address
	SignalOverreach   = "user_overreach"      // a user
	SignalDestructive = "mass_destructive"    // a user
)

// Thresholds. A name is marked when it reaches the count within the window.
const (
	GuessThreshold    = 20 // failed or refused logins and 2FA of an address
	ProbeThreshold    = 30 // overreach and abnormal events of an address
	OverThreshold     = 10 // overreach events of a user
	DestructThreshold = 10 // deletes, uninstalls and scales to zero of a user
	SecWindow         = 10 * time.Minute
	DestructWindow    = 5 * time.Minute

	// MaxSecNames bounds the addresses, and the users, of one bucket.
	MaxSecNames = 50
	// maxSecSubjects bounds the names whose recent minutes are held.
	maxSecSubjects = 1000
	// secKeepMin is how long, in minutes, recent counts are kept.
	secKeepMin = 15
	topSec     = 10
	// maxSuppressed bounds what one "suppressed=N" audit line adds.
	maxSuppressed = 1_000_000
)

// The classes of the recent counts; a key is "<class> <name>".
const (
	classGuess    = "g"
	classProbe    = "p"
	classOver     = "o"
	classDestruct = "d"
)

type secRule struct {
	signal    string
	threshold int
	window    int64 // minutes
	ip        bool  // the name is an address, else a user
}

var secRules = map[string]secRule{
	classGuess:    {SignalGuessing, GuessThreshold, int64(SecWindow / time.Minute), true},
	classProbe:    {SignalProbing, ProbeThreshold, int64(SecWindow / time.Minute), true},
	classOver:     {SignalOverreach, OverThreshold, int64(SecWindow / time.Minute), false},
	classDestruct: {SignalDestructive, DestructThreshold, int64(DestructWindow / time.Minute), false},
}

var overreach = map[string]bool{SecProtected: true, SecForbidden: true, SecFeature: true}

var abnormal = map[string]bool{SecCSRF: true, SecOrigin: true, SecSession: true, SecWebSocket: true, SecBadBody: true}

// Alert says that a threshold was crossed. IP or User is empty when the mark is
// of the other; a destructive burst names both when the address is known.
// Cluster names the cluster when the events belonged to one, or "" for
// installation-wide events (sign-in guessing, global routes).
type Alert struct {
	Signal   string
	IP, User string
	Cluster  string
	Count    int
	Window   time.Duration
}

// SetAlert sets who is told of a crossed threshold. Call it before Start.
func (c *Collector) SetAlert(f func(Alert)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.alert = f
}

// Security records a security event that has no audit line of its own: user and
// ip are empty when unknown. It only counts in memory.
func (c *Collector) Security(kind, user, ip string) {
	c.SecurityIn(kind, user, ip, "")
}

// SecurityIn is Security for an event tied to a cluster ("" when global).
func (c *Collector) SecurityIn(kind, user, ip, cluster string) {
	c.SecurityAt(kind, user, ip, cluster, Target{})
}

// Target is the object of the cluster a refused request was about; the zero one
// is not known, or not an object. Only the audit line gets it.
type Target struct{ Resource, Namespace, Name string }

// SecurityAt is SecurityIn for an event about an object.
func (c *Collector) SecurityAt(kind, user, ip, cluster string, t Target) {
	if c == nil || !overreach[kind] && !abnormal[kind] {
		return
	}
	c.mu.Lock()
	c.securityLocked(c.hourLocked(), kind, user, user, ip, cluster)
	c.refusedLocked(user, kind)
	line := c.secLog != nil && c.secLineLocked(kind, user, ip)
	log, now := c.secLog, c.now()
	c.mu.Unlock()
	if line {
		log.Record(securityLine(now, kind, user, ip, cluster, t))
	}
}

// refusedLocked counts a security event without an audit line of its own as a
// refusal of the user, if it is one: Record counts those with a line.
func (c *Collector) refusedLocked(user, kind string) {
	switch kind {
	case SecForbidden, SecProtected:
		inc(&c.userLocked(user).Refused, kind, 1)
	case SecFeature:
		inc(&c.userLocked(user).Refused, "feature_disabled", 1)
	}
}

// SecLinesPerMinute bounds the audit lines of security events of one kind,
// user and address in a minute: a flood is counted in full, but only so much
// of it fills the audit log.
const SecLinesPerMinute = 60

// SetSecurityLog sets where a security event that has no audit line of its own
// is written, as one audit.SecurityEvent line, so that the audit log holds the
// events Statistics > Top suspicious IPs and users count. log must not count
// through this collector (the event is counted already); Record ignores such
// lines anyway. Call it before Start.
func (c *Collector) SetSecurityLog(log audit.Auditor) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.secLog = log
}

// secLineLocked reports whether one more line of this kind, user and address
// fits in the current minute.
func (c *Collector) secLineLocked(kind, user, ip string) bool {
	if m := c.now().Unix() / 60; m != c.secMinute || c.secLines == nil {
		c.secMinute, c.secLines = m, map[string]int{}
	}
	key := kind + "\x00" + user + "\x00" + ip
	n, ok := c.secLines[key]
	if !ok && len(c.secLines) >= maxSecSubjects {
		return false
	}
	if n >= SecLinesPerMinute {
		return false
	}
	c.secLines[key] = n + 1
	return true
}

// securityLine is the audit line of a security event.
func securityLine(now time.Time, kind, user, ip, cluster string, t Target) audit.Event {
	detail := "kind=" + kind
	if cluster != "" {
		detail += " cluster=" + clean(cluster)
	}
	e := audit.Event{Time: now, User: user, Action: audit.SecurityEvent, Resource: "security", Outcome: audit.Denied, Detail: detail}
	if t.Resource != "" {
		e.Resource, e.Namespace, e.Name = t.Resource, t.Namespace, t.Name
	}
	if a, err := netip.ParseAddr(ip); err == nil {
		e.SourceIP = a
	}
	return e
}

func trackKey(class, cluster, name string) string {
	if cluster != "" {
		return class + "@" + clean(cluster) + " " + clean(name)
	}
	return class + " " + clean(name)
}

// securityLocked counts one event and what the thresholds need of it. who is
// the account it counts for in the statistics per user.
func (c *Collector) securityLocked(b *Bucket, kind, user, who, ip, cluster string) {
	inc(&b.Sec, kind, 1)
	inc(&c.userLocked(who).Sec, kind, 1)
	addName(&b.SecUsers, user, 1)
	addName(&b.SecIPs, ip, 1)
	if overreach[kind] || abnormal[kind] {
		c.trackLocked(classProbe, cluster, ip)
	}
	if overreach[kind] {
		c.trackLocked(classOver, cluster, user)
	}
}

// trackLocked counts one more of class for name (in cluster, if any) in this minute.
func (c *Collector) trackLocked(class, cluster, name string) {
	if name == "" {
		return
	}
	key := trackKey(class, cluster, name)
	m := c.sec[key]
	if m == nil {
		if len(c.sec) >= maxSecSubjects {
			return
		}
		m = map[int64]int{}
		c.sec[key] = m
	}
	now := c.now().Unix() / 60
	m[now]++
	if len(m) > secKeepMin {
		maps.DeleteFunc(m, func(t int64, _ int) bool { return t <= now-secKeepMin })
	}
}

// auditSecurityLocked counts what an audit event says about security.
func (c *Collector) auditSecurityLocked(b *Bucket, e audit.Event) {
	ip := ""
	if e.SourceIP.IsValid() {
		ip = e.SourceIP.String()
	}
	cluster := detailValue(e.Detail, "cluster")
	if cluster == "" && e.Resource == "clusters" {
		cluster = e.Name
	}
	who := cmp.Or(e.Account, e.User)
	event := func(kind string) { c.securityLocked(b, kind, e.User, who, ip, cluster) }
	guess := func(kind string) {
		c.securityLocked(b, kind, e.User, who, ip, "")
		c.trackLocked(classGuess, "", ip)
	}
	destructive := func() {
		if e.User == "" || e.Outcome != audit.Success && e.Outcome != audit.Unknown {
			return
		}
		c.trackLocked(classDestruct, cluster, e.User)
		if ip != "" {
			c.secIP[trackKey(classDestruct, cluster, e.User)] = ip
		}
	}
	switch e.Action {
	case audit.Login, audit.PasswordChange:
		if e.Outcome == audit.Failure {
			guess(SecFailedLogin)
		}
	case audit.TOTPVerify, audit.RecoveryCode, audit.StepUp, audit.TOTPEnroll, audit.WebAuthnLogin:
		if e.Outcome == audit.Failure {
			guess(SecFailed2FA)
		}
	case audit.Lockout, audit.LoginCap:
		// Marks of an attempt that is counted already.
		event(SecLockout)
	case audit.LoginRefused:
		if s := detailValue(e.Detail, "suppressed"); s != "" {
			// Refusals not written one by one: no name and no address.
			if n, err := strconv.Atoi(s); err == nil && n > 0 {
				inc(&b.Sec, SecLockout, min(n, maxSuppressed))
				inc(&c.userLocked("").Sec, SecLockout, min(n, maxSuppressed))
			}
		} else if detailValue(e.Detail, "reason") != "busy" {
			guess(SecLockout)
		}
	case audit.ProtectedNamespaceDenied:
		event(SecProtected)
	case audit.FeatureDenied:
		event(SecFeature)
	case audit.AIBlocked, audit.AILeakBlocked, audit.AIPolicyRefused:
		event(SecAIMisuse)
	case audit.ObjectDelete, audit.HelmUninstall:
		destructive()
	case audit.ObjectScale:
		if detailValue(e.Detail, "replicas") == "0" {
			destructive()
		}
	}
}

// detailValue is the value of "key=" in an audit detail.
func detailValue(detail, key string) string {
	for _, f := range strings.Fields(detail) {
		if v, ok := strings.CutPrefix(f, key+"="); ok {
			return v
		}
	}
	return ""
}

// ---- names of a bucket ----

// nameFor is name, or Other when m is full and does not have it.
func nameFor(m map[string]int, name string) string {
	name = clean(name)
	if _, ok := m[name]; ok || name == Other {
		return name
	}
	n := len(m)
	if _, ok := m[Other]; ok {
		n--
	}
	if n >= MaxSecNames {
		return Other
	}
	return name
}

func addName(m *map[string]int, name string, n int) {
	if name == "" {
		return
	}
	inc(m, nameFor(*m, name), n)
}

// flagName marks name, with the largest count that did.
func flagName(m *map[string]int, name string, count int) {
	if name == "" {
		return
	}
	if *m == nil {
		*m = map[string]int{}
	}
	k := nameFor(*m, name)
	(*m)[k] = max((*m)[k], count)
}

// byCount are the keys of m, the largest first, so that a full destination
// keeps the busiest names.
func byCount(m map[string]int) []string {
	return slices.SortedFunc(maps.Keys(m), func(a, b string) int { return cmp.Or(cmp.Compare(m[b], m[a]), cmp.Compare(a, b)) })
}

func mergeSecurity(dst, src *Bucket) {
	mergeMap(&dst.Sec, src.Sec)
	for _, k := range byCount(src.SecIPs) {
		addName(&dst.SecIPs, k, src.SecIPs[k])
	}
	for _, k := range byCount(src.SecUsers) {
		addName(&dst.SecUsers, k, src.SecUsers[k])
	}
	for _, k := range byCount(src.FlagIPs) {
		flagName(&dst.FlagIPs, k, src.FlagIPs[k])
	}
	for _, k := range byCount(src.FlagUsers) {
		flagName(&dst.FlagUsers, k, src.FlagUsers[k])
	}
}

// ---- thresholds, in the central document ----

// accountSecurity adds the recent counts of a batch to the document, marks in
// hours the names that crossed a threshold with them, and returns what to
// report.
func (d *document) accountSecurity(b *batch, hours map[int64]*Bucket, now time.Time) []Alert {
	var alerts []Alert
	for _, key := range slices.Sorted(maps.Keys(b.sec)) {
		head, name, _ := strings.Cut(key, " ")
		class, cluster, _ := strings.Cut(head, "@")
		rule, ok := secRules[class]
		add := b.sec[key]
		if !ok || len(add) == 0 {
			continue
		}
		have := d.SecRecent[key]
		if have == nil {
			// Names that no window holds any more make room first.
			if len(d.SecRecent) >= maxSecSubjects {
				d.pruneSecurity(now)
			}
			if len(d.SecRecent) >= maxSecSubjects {
				continue
			}
			have = map[int64]int{}
			if d.SecRecent == nil {
				d.SecRecent = map[string]map[int64]int{}
			}
			d.SecRecent[key] = have
		}
		for t, n := range add {
			have[t] += n
		}
		added := slices.Sorted(maps.Keys(add))
		first, last := added[0], added[len(added)-1]
		// Every window that holds a minute of this batch.
		for _, end := range slices.Sorted(maps.Keys(have)) {
			if end < first || end >= last+rule.window {
				continue
			}
			sum := 0
			for t, n := range have {
				if t > end-rule.window && t <= end {
					sum += n
				}
			}
			if sum < rule.threshold {
				continue
			}
			if at, ok := d.SecMarked[key]; ok && end-at < rule.window {
				continue
			}
			if d.SecMarked == nil {
				d.SecMarked = map[string]int64{}
			}
			d.SecMarked[key] = end
			a := Alert{Signal: rule.signal, Cluster: cluster, Count: sum, Window: time.Duration(rule.window) * time.Minute}
			bk := bucketOf(hours, hourStart(end*60))
			if rule.ip {
				a.IP = name
				flagName(&bk.FlagIPs, name, sum)
			} else {
				a.User = name
				flagName(&bk.FlagUsers, name, sum)
			}
			if class == classDestruct {
				// The burst is itself an event.
				a.IP = b.secIP[key]
				inc(&bk.Sec, SecMassDestructive, 1)
				addName(&bk.SecUsers, name, 1)
				addName(&bk.SecIPs, a.IP, 1)
			}
			alerts = append(alerts, a)
		}
	}
	d.pruneSecurity(now)
	return alerts
}

func (d *document) pruneSecurity(now time.Time) {
	old := now.Unix()/60 - secKeepMin
	for key, m := range d.SecRecent {
		maps.DeleteFunc(m, func(t int64, _ int) bool { return t <= old })
		if len(m) == 0 {
			delete(d.SecRecent, key)
		}
	}
	maps.DeleteFunc(d.SecMarked, func(_ string, at int64) bool { return at <= old })
	if len(d.SecRecent) == 0 {
		d.SecRecent = nil
	}
	if len(d.SecMarked) == 0 {
		d.SecMarked = nil
	}
}

// ---- query ----

// SecPoint is the events of one step by kind.
type SecPoint struct {
	T     int64          `json:"t"`
	Kinds map[string]int `json:"kinds"`
}

// SecRow is an address or a user of the range.
type SecRow struct {
	Name    string `json:"name"`
	Count   int    `json:"count"`
	Flagged bool   `json:"flagged"`
}

// SecurityStats are the security events of the range.
type SecurityStats struct {
	Total int `json:"total"`
	// Flagged: an address or a user crossed a threshold in the range.
	Flagged bool       `json:"flagged"`
	Points  []SecPoint `json:"points"`
	Kinds   []Count    `json:"kinds"`
	// IPs and Users are top lists: the flagged first, then by count; "other" last.
	IPs   []SecRow `json:"ips"`
	Users []SecRow `json:"users"`
}

func emptySecurity() SecurityStats {
	return SecurityStats{Points: []SecPoint{}, Kinds: []Count{}, IPs: []SecRow{}, Users: []SecRow{}}
}

// securityStats sums the points of a range; total is their merge.
func securityStats(points []*Bucket, total *Bucket) SecurityStats {
	out := emptySecurity()
	for _, b := range points {
		p := SecPoint{T: b.T, Kinds: map[string]int{}}
		maps.Copy(p.Kinds, b.Sec)
		out.Points = append(out.Points, p)
	}
	for _, n := range total.Sec {
		out.Total += n
	}
	out.Kinds = counts(total.Sec, len(total.Sec))
	out.IPs = secRows(total.SecIPs, total.FlagIPs)
	out.Users = secRows(total.SecUsers, total.FlagUsers)
	out.Flagged = len(total.FlagIPs) > 0 || len(total.FlagUsers) > 0
	return out
}

func secRows(count, flagged map[string]int) []SecRow {
	rows := map[string]SecRow{}
	for k, n := range count {
		rows[k] = SecRow{Name: k, Count: n}
	}
	// A name whose events were folded into "other" still shows when flagged,
	// with the count that flagged it.
	for k, n := range flagged {
		rows[k] = SecRow{Name: k, Count: max(rows[k].Count, n), Flagged: true}
	}
	rank := func(r SecRow) int {
		switch {
		case r.Name == Other:
			return 2
		case r.Flagged:
			return 0
		}
		return 1
	}
	out := slices.SortedFunc(maps.Values(rows), func(a, b SecRow) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name))
	})
	if len(out) > topSec {
		out = out[:topSec]
	}
	if out == nil {
		out = []SecRow{}
	}
	return out
}
