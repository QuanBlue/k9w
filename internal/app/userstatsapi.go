package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

// The statistics per user and the event log (docs/plans/user-statistics.md,
// section 10). A super-admin reads the stores. A k9w cluster admin gets what the
// audit events of its clusters say, which hold no question.

const (
	// eventSearches is how many searches run at a time: one without a user
	// opens every shard.
	eventSearches = 2
	// readAuditEvery is how often the same administrator reading the questions
	// of the same account is audited.
	readAuditEvery = 10 * time.Minute
)

func (a *statsAPI) mountUsers(mux *http.ServeMux, svc *auth.Service) {
	a.searches, a.scopedSearches = make(chan struct{}, eventSearches), make(chan struct{}, eventSearches)
	mux.Handle("GET /api/admin/stats/users", svc.Scoped(false, a.users))
	mux.Handle("GET /api/admin/stats/users/{user}", svc.Scoped(false, a.user))
	mux.Handle("GET /api/admin/stats/events", svc.Scoped(false, a.listEvents))
	mux.Handle("DELETE /api/admin/stats/events/{user}", svc.AdminOnly(true, a.deleteEvents))
}

var (
	errAuditRead   = &auth.Error{Status: http.StatusInternalServerError, Code: "audit_unavailable", Message: "cannot read the audit log"}
	errEventStore  = &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "the event log cannot be read or written right now"}
	errSearchBusy  = &auth.Error{Status: http.StatusTooManyRequests, Code: "busy", Message: "two searches are already running; try again in a moment"}
	errNoStatsUser = &auth.Error{Status: http.StatusNotFound, Code: "not_found", Message: "no such user"}
)

func (a *statsAPI) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// byName are the accounts by their name.
func (a *statsAPI) byName(ctx context.Context) (map[string]store.User, error) {
	list, err := a.accounts(ctx)
	if err != nil {
		a.log.Warn("stats: cannot read the accounts", "err", err)
		return nil, &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "the accounts cannot be read right now"}
	}
	out := make(map[string]store.User, len(list))
	for _, u := range list {
		out[u.Username] = u
	}
	return out, nil
}

func userKind(name string, accounts map[string]store.User) string {
	_, ok := accounts[name]
	switch {
	case name == stats.Other:
		return stats.KindOther
	case ok:
		return stats.KindAccount
	case strings.HasPrefix(name, "_"):
		return stats.KindChat // no account name starts with it
	case name == stats.Unknown:
		return stats.KindOther
	}
	return stats.KindDeleted
}

// scopedCounts are the counters of the events of clusters since the start of
// rng.
func (a *statsAPI) scopedCounts(rng string, loc *time.Location, clusters []string) (*stats.Collector, error) {
	now := a.clock()
	var entries []audit.Entry
	if a.read != nil {
		var err error
		if entries, err = scopedEntries(a.read, clusters, stats.RangeStartIn(rng, now, loc)); err != nil {
			return nil, errAuditRead
		}
	}
	return stats.ByUserFromEntries(entries, now), nil
}

func (a *statsAPI) users(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	rng, loc, err := statsRange(r)
	if err != nil {
		return err
	}
	accounts, err := a.byName(r.Context())
	if err != nil {
		return err
	}
	c, prices, sc := a.c, a.prices, auth.ScopeOf(r)
	if !sc.Super {
		prices = nil
		if c, err = a.scopedCounts(rng, loc, sc.Clusters); err != nil {
			return err
		}
	}
	res, err := c.Users(r.Context(), rng, loc, prices)
	if err != nil {
		return badAuditParam(err.Error())
	}
	res.Scoped = !sc.Super
	for i := range res.Users {
		res.Users[i].Kind = userKind(res.Users[i].Name, accounts)
	}
	writeAuditJSON(w, res)
	return nil
}

func (a *statsAPI) user(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	name := r.PathValue("user")
	rng, loc, err := statsRange(r)
	if err != nil {
		return err
	}
	accounts, err := a.byName(r.Context())
	if err != nil {
		return err
	}
	c, prices, sc := a.c, a.prices, auth.ScopeOf(r)
	if !sc.Super {
		prices = nil
		if c, err = a.scopedCounts(rng, loc, sc.Clusters); err != nil {
			return err
		}
	}
	res, known, err := c.User(r.Context(), name, rng, loc, prices)
	if err != nil {
		return badAuditParam(err.Error())
	}
	acct, exists := accounts[name]
	if !sc.Super {
		// Whether an account exists that did nothing on its clusters is not a
		// cluster admin's to learn; one that did, but before the range, is known.
		if !known && rng != "30d" {
			long, err := a.scopedCounts("30d", loc, sc.Clusters)
			if err != nil {
				return err
			}
			if _, known, err = long.User(r.Context(), name, "30d", loc, nil); err != nil {
				return badAuditParam(err.Error())
			}
		}
		exists = false
	}
	if !known && !exists {
		return errNoStatsUser
	}
	res.Scoped = !sc.Super
	res.User.Kind = userKind(name, accounts)
	if exists {
		res.User.Role, res.User.Disabled = a.role(acct), acct.Disabled
		res.User.Groups = append(res.User.Groups, acct.Groups...)
	}
	writeAuditJSON(w, res)
	return nil
}

// ---- events ----

type eventView struct {
	ID             string `json:"id"`
	T              int64  `json:"t"`
	User           string `json:"user"`
	IP             string `json:"ip"`
	Channel        string `json:"channel"`
	Sender         string `json:"sender"`
	Type           string `json:"type"`
	Reason         string `json:"reason"`
	Cluster        string `json:"cluster"`
	Namespace      string `json:"namespace"`
	Resource       string `json:"resource"`
	Name           string `json:"name"`
	Verb           string `json:"verb"`
	Question       string `json:"question"`
	QuestionHidden bool   `json:"questionHidden"`
	Hash           string `json:"hash"`
	Model          string `json:"model"`
	TokensIn       int64  `json:"tokensIn"`
	TokensOut      int64  `json:"tokensOut"`
	MS             int64  `json:"ms"`
	Outcome        string `json:"outcome"`
	Count          int    `json:"count"`
	Earlier        bool   `json:"earlier"`
}

type eventsView struct {
	Available     bool        `json:"available"`
	QuestionLog   string      `json:"questionLog"`
	RetentionDays int         `json:"retentionDays"`
	More          bool        `json:"more"`
	Stale         bool        `json:"stale,omitempty"` // some records could not be written yet
	Events        []eventView `json:"events"`
}

func eventQuery(r *http.Request) (events.Query, error) {
	v := r.URL.Query()
	q := events.Query{User: v.Get("user"), Type: v.Get("type"), Cluster: v.Get("cluster"), Channel: v.Get("channel"), Q: v.Get("q")}
	for _, s := range []string{q.User, q.Type, q.Cluster, q.Channel, q.Q} {
		if len(s) > 256 {
			return q, badAuditParam("a filter may have 256 bytes at most")
		}
	}
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return q, badAuditParam("limit must be a positive number")
		}
		q.Limit = min(n, events.MaxPage)
	}
	for name, to := range map[string]*int64{"after": &q.After, "before": &q.Before} {
		if s := v.Get(name); s != "" {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil || n < 1 {
				return q, badAuditParam(name + " must be a time in unix milliseconds")
			}
			*to = n
		}
	}
	return q, nil
}

func (a *statsAPI) listEvents(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	q, err := eventQuery(r)
	if err != nil {
		return err
	}
	sc := auth.ScopeOf(r)
	places := a.searches
	if !sc.Super {
		places = a.scopedSearches // cluster admins do not keep a super-admin waiting
	}
	select {
	case places <- struct{}{}:
		defer func() { <-places }()
	default:
		return errSearchBusy
	}
	out := eventsView{QuestionLog: a.level(), RetentionDays: int(events.Retention / (24 * time.Hour)), Events: []eventView{}}
	var list []events.Event
	if sc.Super {
		if !a.events.Available() {
			writeAuditJSON(w, out)
			return nil
		}
		if list, out.More, err = a.events.Search(r.Context(), q); err != nil {
			a.log.Warn("events: cannot search the event log", "err", err)
			return errEventStore
		}
		out.Stale = a.events.Behind()
	} else if list, out.More, err = a.scopedEvents(q, sc.Clusters); err != nil {
		return err
	}
	accounts, err := a.byName(r.Context())
	if err != nil {
		return err
	}
	out.Available = true
	questions := false
	for i := range list {
		e := &list[i]
		v := eventView{
			ID: e.ID, T: e.Time.UnixMilli(), User: e.User, IP: e.IP, Channel: e.Channel, Sender: e.Sender, Type: e.Type, Reason: e.Reason,
			Cluster: e.Cluster, Namespace: e.Namespace, Resource: e.Resource, Name: e.Name, Verb: e.Verb, Question: e.Question,
			Hash: e.Hash, Model: e.Model, TokensIn: e.TokensIn, TokensOut: e.TokensOut, MS: e.Duration.Milliseconds(), Outcome: e.Outcome, Count: e.Count,
		}
		if !sc.Super {
			// The hash in the audit line says that there was one.
			v.Question, v.QuestionHidden = "", e.Hash != ""
		}
		if u, ok := accounts[e.User]; ok {
			born := u.CreatedAbout()
			v.Earlier = !born.IsZero() && v.T < born.UnixMilli()
		}
		questions = questions || v.Question != ""
		out.Events = append(out.Events, v)
	}
	if questions {
		target := cmp.Or(q.User, "*")
		if now := a.clock(); a.reads.first(sess.Username, target, now) {
			a.audit.Record(audit.Event{
				Time: now, User: sess.Username, SourceIP: a.svc.ClientIP(r), Action: audit.AIQuestionsRead,
				Resource: "ai/questions", Name: target, Outcome: audit.Success,
			})
		}
	}
	writeAuditJSON(w, out)
	return nil
}

func (a *statsAPI) deleteEvents(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	name := r.PathValue("user")
	if len(name) > 256 {
		return badAuditParam("not a user name")
	}
	ev := audit.Event{
		Time: a.clock(), User: sess.Username, SourceIP: a.svc.ClientIP(r), Action: audit.AIQuestionsDelete,
		Resource: "ai/questions", Name: name, Outcome: audit.Success,
	}
	if err := a.events.DeleteUser(r.Context(), name); err != nil {
		a.log.Warn("events: cannot delete the records of an account", "err", err)
		ev.Outcome = audit.Failure
		a.audit.Record(ev)
		return errEventStore
	}
	a.audit.Record(ev)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// readAudits remembers which reads were audited lately.
type readAudits struct {
	mu sync.Mutex
	at map[[2]string]time.Time
}

// first reports whether admin reading the questions of target is to be audited:
// not when it was within readAuditEvery.
func (l *readAudits) first(admin, target string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, t := range l.at {
		if now.Sub(t) >= readAuditEvery {
			delete(l.at, k)
		}
	}
	k := [2]string{admin, target}
	if _, ok := l.at[k]; ok {
		return false
	}
	if l.at == nil {
		l.at = map[[2]string]time.Time{}
	}
	l.at[k] = now
	return true
}

// ---- a cluster admin's events ----

// scopedEvents are the refusals in the audit log of clusters.
func (a *statsAPI) scopedEvents(q events.Query, clusters []string) ([]events.Event, bool, error) {
	if a.read == nil {
		return nil, false, nil
	}
	start := a.clock().Add(-events.Retention)
	if t := time.UnixMilli(q.After); t.After(start) {
		start = t
	}
	var before time.Time
	if q.Before != 0 {
		before = time.UnixMilli(q.Before)
	}
	entries, err := scopedEntriesBefore(a.read, clusters, start, before)
	if err != nil {
		return nil, false, errAuditRead
	}
	var out []events.Event
	for _, e := range entries {
		if ev, ok := refusalOf(e); ok && q.Match(&ev) {
			out = append(out, ev)
		}
	}
	page, more := q.Page(out)
	return page, more, nil
}

// refusalOf is the record of an audit line that says something was refused.
func refusalOf(e audit.Entry) (events.Event, bool) {
	t, err := time.Parse(time.RFC3339Nano, e.Time)
	if err != nil {
		return events.Event{}, false
	}
	detail := map[string]string{}
	for _, f := range strings.Fields(e.Detail) {
		if k, v, ok := strings.Cut(f, "="); ok && detail[k] == "" {
			detail[k] = v
		}
	}
	id := sha256.Sum256([]byte(strings.Join([]string{e.Time, e.User, e.Action, e.Resource, e.Namespace, e.Name, e.Detail}, "\x00")))
	out := events.Event{
		ID: hex.EncodeToString(id[:8]), Time: t, User: cmp.Or(e.User, events.UnknownUser), IP: e.SourceIP, Channel: events.ChannelWeb,
		Reason: detail["reason"], Cluster: audit.EntryCluster(e), Namespace: e.Namespace, Resource: e.Resource, Name: e.Name,
		Verb: detail["action"], Outcome: e.Outcome, Count: 1,
	}
	if strings.HasPrefix(e.User, "_") {
		out.Channel = "" // a chat; the line does not say which
	}
	switch e.Action {
	case audit.AIBlocked.String():
		out.Type, out.Reason, out.Hash = events.TypeAIBlocked, detail["category"], detail["hash"]
	case audit.AIPolicyRefused.String():
		out.Type = events.TypeAIPolicy
	case audit.AILeakBlocked.String():
		out.Type = events.TypeAILeak
	case audit.ProtectedNamespaceDenied.String():
		out.Type = events.TypeProtected
	case audit.FeatureDenied.String():
		out.Type = events.TypeFeatureDenied
	case audit.SuspectedAttack.String():
		if detail["signal"] != stats.SignalDestructive {
			return out, false
		}
		out.Type, out.Resource = events.TypeMassDestructive, ""
		out.Count, _ = strconv.Atoi(detail["count"])
		out.Count = max(out.Count, 1)
	case audit.SecurityEvent.String():
		out.Type, out.Reason, out.Resource = events.TypeAbnormal, detail["kind"], ""
		switch detail["kind"] {
		case stats.SecForbidden:
			out.Type, out.Reason = events.TypeForbidden, ""
		case stats.SecProtected:
			out.Type, out.Reason = events.TypeProtected, ""
		case stats.SecFeature:
			out.Type, out.Reason = events.TypeFeatureDenied, ""
		}
	case audit.AIProposal.String(), audit.AIMetricsRaw.String():
		// A person rejecting a card, and a query the statistics do not count.
		return out, false
	default:
		if e.Outcome != audit.Denied.String() {
			return out, false
		}
		out.Type, out.Verb = events.TypeForbidden, cmp.Or(out.Verb, e.Action)
	}
	return out, true
}
