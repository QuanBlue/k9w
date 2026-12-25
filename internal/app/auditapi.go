package app

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/stats"
)

func badAuditParam(msg string) *auth.Error {
	return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: msg}
}

func writeAuditJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// auditRead answers a query.
type auditRead func(q audit.Query) (events []audit.Entry, more bool, err error)

// auditRoute serves GET /api/admin/audit from what the sinks keep; nil: there
// is nothing to read. "source" says what is read: "file" or "memory". In a
// cluster the answer says so ("cluster"), and names the host the log is also
// posted to ("webhook"). With several replicas it names the one that gave it
// ("replica") and their number ("replicas").
func auditRoute(cfg *config.Config, s *auditSinks) func(http.ResponseWriter, *http.Request, auth.Session) error {
	read, meta := auditReader(cfg, s)
	if read == nil {
		return nil
	}
	return auditHandler(read, meta)
}

// auditReader is what auditRoute reads and the notes of its answer; nil read:
// there is nothing to read.
func auditReader(cfg *config.Config, s *auditSinks) (auditRead, map[string]any) {
	meta := map[string]any{}
	if cfg.Mode == config.ModeInCluster {
		meta["cluster"] = true
		// The host only: a path may hold a token.
		if u, err := cfg.AuditWebhook.ParseURL(); err == nil {
			meta["webhook"] = u.Host
		}
	}
	if cfg.Shared() {
		meta["replica"], meta["replicas"] = cfg.ReplicaName, cfg.Replicas
	}
	switch {
	case s == nil:
		return nil, nil
	case s.ring != nil:
		// A cluster without an audit file: the events this pod kept in memory,
		// "since" it started collecting.
		meta["source"], meta["since"] = "memory", s.ring.Since().UTC().Format(time.RFC3339)
		return func(q audit.Query) ([]audit.Entry, bool, error) {
			events, more := s.ring.Query(q)
			return events, more, nil
		}, meta
	case s.path == "":
		return nil, nil
	}
	meta["source"] = "file"
	return func(q audit.Query) ([]audit.Entry, bool, error) {
		return audit.Read(s.path, q)
	}, meta
}

func auditHandler(read auditRead, meta map[string]any) func(http.ResponseWriter, *http.Request, auth.Session) error {
	return func(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
		v := r.URL.Query()
		q := audit.Query{User: v.Get("user"), Action: v.Get("action"), Outcome: v.Get("outcome"), IP: v.Get("ip"), Q: v.Get("q")}
		if sc := auth.ScopeOf(r); !sc.Super {
			// A cluster admin reads the events of its clusters only.
			q.Clusters = append([]string{}, sc.Clusters...)
		}
		if s := v.Get("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 {
				return badAuditParam("limit must be a positive number")
			}
			q.Limit = min(n, 1000)
		}
		if s := v.Get("before"); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return badAuditParam("before must be an RFC 3339 time")
			}
			q.Before = t
		}
		// after: only events at or after it (the start of a range of the
		// statistics that opened the log).
		if s := v.Get("after"); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return badAuditParam("after must be an RFC 3339 time")
			}
			q.NotBefore = t
		}
		events, more, err := read(q)
		if err != nil {
			return &auth.Error{Status: http.StatusInternalServerError, Code: "audit_unavailable", Message: "cannot read the audit log"}
		}
		if events == nil {
			events = []audit.Entry{}
		}
		out := map[string]any{"events": events, "more": more}
		maps.Copy(out, meta)
		writeAuditJSON(w, out)
		return nil
	}
}

// auditActions serves GET /api/admin/audit/actions.
func auditActions(w http.ResponseWriter, _ *http.Request, _ auth.Session) error {
	writeAuditJSON(w, map[string]any{
		"actions":  audit.Actions(),
		"outcomes": []string{audit.Success.String(), audit.Failure.String(), audit.Denied.String(), audit.Unknown.String(), audit.Started.String()},
	})
	return nil
}

const maxActivityLimit = 200

// Reading the activity may go through the whole audit log (about 20 MiB), and
// every account may ask: so many requests a minute each, and so many reads at
// once for all.
const (
	activityPerMinute = 30
	activityReads     = 2
)

// maxUserStatsEvents bounds the events read back for a single account's
// personal statistics (/api/auth/stats).
const maxUserStatsEvents = 5000

// mountActivityAuth wraps the /api/auth/ handler with GET /api/auth/activity
// and GET /api/auth/stats, sharing the per-account rate limit and read bound.
func mountActivityAuth(base http.Handler, svc *auth.Service, cfg *config.Config, sinks *auditSinks, now func() time.Time) http.Handler {
	read, meta := auditReader(cfg, sinks)
	deps := &activityDeps{
		svc:   svc,
		read:  read,
		meta:  meta,
		now:   now,
		limit: newNetLimiter(activityPerMinute, time.Minute),
		reads: make(chan struct{}, activityReads),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/activity", deps.activity)
	mux.HandleFunc("/api/auth/stats", deps.userStats)
	mux.Handle("/api/auth/", base)
	return mux
}

type activityDeps struct {
	svc   *auth.Service
	read  auditRead
	meta  map[string]any
	now   func() time.Time
	limit *netLimiter
	reads chan struct{}
}

func (d *activityDeps) prepare(w http.ResponseWriter, r *http.Request, unavailableMsg string) (auth.Session, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		auth.WriteError(w, &auth.Error{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "method not allowed"})
		return auth.Session{}, false
	}
	sess, err := d.svc.Authenticate(r)
	if err != nil {
		auth.WriteError(w, err)
		return auth.Session{}, false
	}
	if d.read == nil {
		auth.WriteError(w, &auth.Error{Status: http.StatusNotImplemented, Code: "audit_unavailable", Message: unavailableMsg})
		return auth.Session{}, false
	}
	return sess, true
}

func (d *activityDeps) acquire(w http.ResponseWriter, r *http.Request, username string, nowTime time.Time) (created time.Time, release func(), ok bool) {
	if wait, allowed := d.limit.allow(username, nowTime); !allowed {
		w.Header().Set("Retry-After", strconv.FormatInt(max(int64((wait+time.Second-1)/time.Second), 1), 10))
		auth.WriteError(w, &auth.Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "too many requests; wait a moment"})
		return time.Time{}, nil, false
	}
	// The log goes by name: what an earlier account of this name did is not
	// this one's to see.
	created, err := d.svc.AccountCreated(r.Context(), username)
	if err != nil {
		auth.WriteError(w, err)
		return time.Time{}, nil, false
	}
	select {
	case d.reads <- struct{}{}:
		return created, func() { <-d.reads }, true
	case <-r.Context().Done():
		return time.Time{}, nil, false
	}
}

// activity serves GET /api/auth/activity?before=&limit= for the signed-in
// account only. Events by another actor have sourceIP and detail removed while
// keeping the actor's name. Unknown query parameters are refused with 400.
func (d *activityDeps) activity(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.prepare(w, r, "activity log is not kept on this server")
	if !ok {
		return
	}
	v, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		auth.WriteError(w, badAuditParam("invalid query parameters"))
		return
	}
	for k, vals := range v {
		if k != "before" && k != "limit" {
			auth.WriteError(w, badAuditParam("only before and limit parameters are accepted"))
			return
		}
		if len(vals) > 1 {
			auth.WriteError(w, badAuditParam(k+" may only be given once"))
			return
		}
	}
	q := audit.Query{Account: sess.Username, Limit: maxActivityLimit}
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			auth.WriteError(w, badAuditParam("limit must be a positive number"))
			return
		}
		q.Limit = min(n, maxActivityLimit)
	}
	if s := v.Get("before"); s != "" {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			auth.WriteError(w, badAuditParam("before must be an RFC 3339 time"))
			return
		}
		q.Before = t
	}
	created, release, ok := d.acquire(w, r, sess.Username, d.now())
	if !ok {
		return
	}
	q.NotBefore = created
	events, more, err := d.read(q)
	release()
	if err != nil {
		auth.WriteError(w, &auth.Error{Status: http.StatusInternalServerError, Code: "audit_unavailable", Message: "cannot read the audit log"})
		return
	}
	if events == nil {
		events = []audit.Entry{}
	}
	for i := range events {
		if events[i].User != sess.Username {
			events[i].SourceIP = ""
			events[i].Detail = ""
		}
	}
	out := map[string]any{
		"events": events,
		"more":   more,
		"source": d.meta["source"],
	}
	if since, ok := d.meta["since"]; ok {
		out["since"] = since
	}
	writeAuditJSON(w, out)
}

// userStats serves GET /api/auth/stats?range=24h|7d|30d for the signed-in
// account only. Unknown query parameters (including any username parameter)
// are refused with 400.
func (d *activityDeps) userStats(w http.ResponseWriter, r *http.Request) {
	sess, ok := d.prepare(w, r, "activity statistics are not kept on this server")
	if !ok {
		return
	}
	v, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		auth.WriteError(w, badAuditParam("invalid query parameters"))
		return
	}
	for k, vals := range v {
		if k != "range" {
			auth.WriteError(w, badAuditParam("only range parameter is accepted"))
			return
		}
		if len(vals) > 1 {
			auth.WriteError(w, badAuditParam("range may only be given once"))
			return
		}
	}
	rng := v.Get("range")
	if rng == "" {
		rng = "7d"
	}
	if !stats.ParseRange(rng) {
		auth.WriteError(w, badAuditParam("range must be 24h, 7d or 30d"))
		return
	}
	nowTime := d.now()
	created, release, ok := d.acquire(w, r, sess.Username, nowTime)
	if !ok {
		return
	}
	notBefore := stats.RangeStart(rng, nowTime)
	if created.After(notBefore) {
		notBefore = created
	}
	entries, truncated, err := userEntries(d.read, sess.Username, notBefore, maxUserStatsEvents)
	release()
	if err != nil {
		auth.WriteError(w, &auth.Error{Status: http.StatusInternalServerError, Code: "audit_unavailable", Message: "cannot read the audit log"})
		return
	}
	res, _ := stats.FromUserEntries(entries, sess.Username, rng, nowTime)
	if src, ok := d.meta["source"].(string); ok {
		res.Source = src
	}
	if since, ok := d.meta["since"].(string); ok {
		res.Since = since
	}
	res.Truncated = truncated
	writeAuditJSON(w, res)
}

// userEntries reads events performed by user since notBefore, newest first,
// stopping at limit or the latest successful user_add for user.
func userEntries(read auditRead, user string, notBefore time.Time, limit int) ([]audit.Entry, bool, error) {
	var out []audit.Entry
	q := audit.Query{Limit: min(1000, limit), Account: user, User: user, NotBefore: notBefore}
	for len(out) < limit {
		page, more, err := read(q)
		if err != nil {
			return nil, false, err
		}
		for i, e := range page {
			t, err := time.Parse(time.RFC3339Nano, e.Time)
			if err != nil {
				continue
			}
			out = append(out, e)
			q.Before = t
			if len(out) == limit {
				return out, more || i+1 < len(page), nil
			}
		}
		if !more || len(page) == 0 {
			break
		}
	}
	return out, false, nil
}

// maxScopedStatsEvents bounds the events read back for the statistics of a
// cluster admin.
const maxScopedStatsEvents = 50000

// scopedEntries reads the events of clusters since start, newest first, at
// most maxScopedStatsEvents.
func scopedEntries(read auditRead, clusters []string, start time.Time) ([]audit.Entry, error) {
	return scopedEntriesBefore(read, clusters, start, time.Time{})
}

// scopedEntriesBefore is scopedEntries for the events strictly older than
// before (the zero time: no bound).
func scopedEntriesBefore(read auditRead, clusters []string, start, before time.Time) ([]audit.Entry, error) {
	var out []audit.Entry
	q := audit.Query{Limit: 1000, Before: before, Clusters: append([]string{}, clusters...)}
	for len(out) < maxScopedStatsEvents {
		page, more, err := read(q)
		if err != nil {
			return nil, err
		}
		for _, e := range page {
			t, err := time.Parse(time.RFC3339Nano, e.Time)
			if err != nil {
				continue
			}
			if t.Before(start) {
				return out, nil
			}
			out = append(out, e)
			q.Before = t
		}
		if !more || len(page) == 0 {
			break
		}
	}
	return out, nil
}
