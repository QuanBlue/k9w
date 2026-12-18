package app

// API v2 of Alertmanager on the main server (docs/decisions/0029-alertmanager.md,
// item 6): amtool, Grafana's Alertmanager data source and Karma read and silence
// through it.
//
//	GET    /alertmanager/{cluster}/api/v2/status
//	GET    /alertmanager/{cluster}/api/v2/receivers
//	GET    /alertmanager/{cluster}/api/v2/alerts            ?active&silenced&inhibited&unprocessed&filter&receiver
//	GET    /alertmanager/{cluster}/api/v2/alerts/groups     the same query
//	GET    /alertmanager/{cluster}/api/v2/silences          ?filter&active&pending&expired
//	GET    /alertmanager/{cluster}/api/v2/silence/{id}
//	POST   /alertmanager/{cluster}/api/v2/silences          models.PostableSilence -> {"silenceID"}
//	DELETE /alertmanager/{cluster}/api/v2/silence/{id}
//
// plus, with --alerts-ingest-on-main, the two ingest routes of the receiver
// (POST .../api/v2/alerts and .../webhook).
//
// The callers are a signed-in user (the cookie; a write needs the CSRF token and
// the same origin) or a token of the cluster, sent as a bearer header or the
// password of basic authentication: kind read (GET), silence (GET and the
// silence writes) or ingest (refused here). Whatever the caller, the engine is
// reached through am.Querier.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/prometheus/alertmanager/api/v2/models"
	"github.com/prometheus/alertmanager/matcher/compat"
	"github.com/prometheus/alertmanager/pkg/labels"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/alerts/amingest"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/server"
)

// amAPIPerMinute is how many requests one token or user may make a minute.
const amAPIPerMinute = 300

type amAPI struct {
	svc      *amingest.Service
	reg      *clusters.Registry
	prot     *protect.Policy
	identify func(*http.Request) (kube.Identity, error)
	csrf     func(*http.Request) bool
	querier  func() am.Querier
	audit    audit.Auditor
	ip       func(*http.Request) netip.Addr
	now      func() time.Time
	log      *slog.Logger
	origin   string
	// ingest says that the two routes of the receiver are served here too.
	ingest bool
	limit  *netLimiter
}

// caller is who sends a request, once checked.
type caller struct {
	// name is the account, or "token:<name>".
	name string
	// token is the kind of the token ("" for a session), tokenID its ID.
	token, tokenID string
	res            clusters.Resolved
	// admin: cluster admin or up (a silence token counts as one).
	admin bool
}

func (c caller) session() bool { return c.token == "" }

func (c caller) limitKey() string {
	if c.session() {
		return "u:" + c.name
	}
	return "t:" + c.tokenID
}

// Handler serves everything below /alertmanager/.
func (a *amAPI) Handler() http.Handler {
	mux := http.NewServeMux()
	const p = "/alertmanager/{cluster}/api/v2/"
	mux.HandleFunc("GET "+p+"status", a.guard(false, a.status))
	mux.HandleFunc("GET "+p+"receivers", a.guard(false, a.receivers))
	mux.HandleFunc("GET "+p+"alerts", a.guard(false, a.alerts))
	mux.HandleFunc("GET "+p+"alerts/groups", a.guard(false, a.groups))
	mux.HandleFunc("GET "+p+"silences", a.guard(false, a.silences))
	mux.HandleFunc("GET "+p+"silence/{id}", a.guard(false, a.silence))
	mux.HandleFunc("POST "+p+"silences", a.guard(true, a.putSilence))
	mux.HandleFunc("DELETE "+p+"silence/{id}", a.guard(true, a.expireSilence))
	if a.ingest {
		mux.HandleFunc("POST "+p+"alerts", a.svc.ReceiveV2())
		mux.HandleFunc("POST /alertmanager/{cluster}/webhook", a.svc.ReceiveWebhook())
	} else {
		mux.HandleFunc("POST "+p+"alerts", func(w http.ResponseWriter, _ *http.Request) {
			amText(w, http.StatusNotFound, "alerts are not received on this port")
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { amText(w, http.StatusNotFound, "not found") })
	return mux
}

// amText answers like Alertmanager: a JSON string.
func amText(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(msg)
}

// amEmpty answers with a status and no body (a silence that is not there).
func amEmpty(w http.ResponseWriter, code int) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
}

// amCoded answers like the request validation of go-swagger: {"code","message"}.
func amCoded(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": msg})
}

func amJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

// guard authenticates the request, limits it and hands it on with the caller.
func (a *amAPI) guard(write bool, h func(http.ResponseWriter, *http.Request, string, caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster := r.PathValue("cluster")
		c, status, msg := a.authenticate(r, cluster, write)
		if status != 0 {
			if status == http.StatusUnauthorized {
				w.Header().Set("WWW-Authenticate", `Bearer realm="k9w alertmanager"`)
			}
			amText(w, status, msg)
			return
		}
		if wait, ok := a.limit.allow(c.limitKey(), a.now()); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			amText(w, http.StatusTooManyRequests, "too many requests")
			return
		}
		if a.querier() == nil {
			amText(w, http.StatusServiceUnavailable, "alerts are not available on this server")
			return
		}
		h(w, r, cluster, c)
	}
}

// authenticate returns the caller, or the status and message to answer. A
// cluster that does not exist and one the caller may not see answer alike.
func (a *amAPI) authenticate(r *http.Request, cluster string, write bool) (caller, int, string) {
	notFound := func() (caller, int, string) { return caller{}, http.StatusNotFound, "not found" }
	if len(r.Header.Values("Authorization")) > 0 {
		secret := amingest.Bearer(r)
		tok, ok := amingest.Token{}, false
		if secret != "" && amingest.ValidCluster(cluster) {
			tok, ok = a.svc.Authenticate(r.Context(), cluster, secret)
		}
		if !ok {
			return caller{}, http.StatusUnauthorized, "a valid token for this cluster is required"
		}
		if _, err := a.reg.FactoryByID(cluster); err != nil {
			return notFound()
		}
		// A write through guard is a silence write; the ingest routes check their own token.
		if !(tok.Kind == amingest.KindSilence || (tok.Kind == amingest.KindRead && !write)) {
			return caller{}, http.StatusForbidden, "this token cannot do this"
		}
		return caller{name: "token:" + tok.Name, token: tok.Kind, tokenID: tok.ID, admin: true}, 0, ""
	}
	id, err := a.identify(r)
	if err != nil {
		var ae *server.AuthError
		if errors.As(err, &ae) && ae.Status >= 400 {
			return caller{}, ae.Status, ae.Message
		}
		return caller{}, http.StatusUnauthorized, "authentication required"
	}
	if write {
		if !a.sameOrigin(r) || !a.csrf(r) {
			return caller{}, http.StatusForbidden, "missing or invalid CSRF token"
		}
	}
	if !amingest.ValidCluster(cluster) {
		return notFound()
	}
	if cluster == clusters.DefaultID {
		id.Cluster = ""
	} else {
		id.Cluster = cluster
	}
	res, err := a.reg.Resolve(id)
	switch {
	case errors.Is(err, clusters.ErrChecking):
		return caller{}, http.StatusServiceUnavailable, "checking this cluster's credentials, try again in a moment"
	case err != nil:
		return notFound()
	}
	return caller{name: id.Username, res: res, admin: clusterAdmin(res)}, 0, ""
}

// sameOrigin refuses a write that a browser marks as from another origin.
func (a *amAPI) sameOrigin(r *http.Request) bool {
	foreign := func(h string, allowed ...string) bool {
		return slices.ContainsFunc(r.Header.Values(h), func(v string) bool { return !slices.Contains(allowed, v) })
	}
	return !foreign("Origin", a.origin) && !foreign("Sec-Fetch-Site", "same-origin", "none")
}

// clusterAdmin: the account administers the cluster (a k9w cluster admin of its
// table, the admin role everywhere, a super-admin).
func clusterAdmin(res clusters.Resolved) bool {
	id := res.Identity
	return protect.IsAdmin(id) || slices.Contains(id.Groups, "k9w:admin") || slices.Contains(id.Groups, kube.ClusterAdminGroup)
}

// readNS: the caller may read the namespace ns of its cluster.
func (a *amAPI) readNS(c caller, ns string) bool {
	if ns == "" {
		return false
	}
	if !(c.res.Grant.All || slices.Contains(c.res.Grant.Namespaces, ns)) {
		return false
	}
	_, denied := a.prot.Denied(c.res.Identity, ns)
	return !denied
}

// visibleAlert is what a session caller may see of an alert: those of the
// namespaces it reads; the ones without a namespace label only for a cluster admin.
func (a *amAPI) visibleAlert(c caller, l models.LabelSet) bool {
	if !c.session() {
		return true
	}
	if ns := l["namespace"]; ns != "" {
		return a.readNS(c, ns)
	}
	return c.admin
}

func (a *amAPI) status(w http.ResponseWriter, r *http.Request, cluster string, c caller) {
	if !c.admin {
		amText(w, http.StatusForbidden, "the status shows the configuration: cluster admin only")
		return
	}
	st, err := a.querier().Status(r.Context(), cluster)
	if err != nil {
		a.fail(w, err)
		return
	}
	amJSON(w, st)
}

func (a *amAPI) receivers(w http.ResponseWriter, r *http.Request, cluster string, c caller) {
	if !c.admin {
		amText(w, http.StatusForbidden, "the receivers show the configuration: cluster admin only")
		return
	}
	rs, err := a.querier().Receivers(r.Context(), cluster)
	if err != nil {
		a.fail(w, err)
		return
	}
	if rs == nil {
		rs = []*models.Receiver{}
	}
	amJSON(w, rs)
}

// fail answers an error of the engine.
func (a *amAPI) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, am.ErrNotFound):
		amText(w, http.StatusNotFound, "not found")
	case errors.Is(err, am.ErrInvalid):
		amText(w, http.StatusBadRequest, err.Error())
	default:
		a.log.Error("alertmanager api", "err", err)
		amText(w, http.StatusInternalServerError, "internal error")
	}
}

// boolParam reads a query flag that is true unless the caller turns it off.
func boolParam(r *http.Request, name string) (bool, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return true, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s in query must be of type boolean: %q", name, v)
	}
	return b, nil
}

func parseMatchers(filter []string) ([]*labels.Matcher, error) {
	out := make([]*labels.Matcher, 0, len(filter))
	for _, f := range filter {
		m, err := compat.Matcher(f, "api")
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// alertQuery reads the query of the two alert routes; it answers an error itself.
func (a *amAPI) alertQuery(w http.ResponseWriter, r *http.Request) (am.AlertFilter, bool) {
	var f am.AlertFilter
	for _, p := range []struct {
		name string
		to   *bool
	}{{"active", &f.Active}, {"silenced", &f.Silenced}, {"inhibited", &f.Inhibited}, {"unprocessed", &f.Unprocessed}} {
		b, err := boolParam(r, p.name)
		if err != nil {
			amCoded(w, http.StatusUnprocessableEntity, err.Error())
			return f, false
		}
		*p.to = b
	}
	ms, err := parseMatchers(r.URL.Query()["filter"])
	if err != nil {
		amText(w, http.StatusBadRequest, err.Error())
		return f, false
	}
	f.Matchers = ms
	if r.URL.Query().Has("receiver") {
		f.Receiver = "^(?:" + r.URL.Query().Get("receiver") + ")$"
		if _, err := regexp.Compile(f.Receiver); err != nil {
			amText(w, http.StatusBadRequest, "failed to parse receiver param: "+err.Error())
			return f, false
		}
	}
	return f, true
}

func (a *amAPI) alerts(w http.ResponseWriter, r *http.Request, cluster string, c caller) {
	f, ok := a.alertQuery(w, r)
	if !ok {
		return
	}
	all, err := a.querier().Alerts(r.Context(), cluster, f)
	if err != nil {
		a.fail(w, err)
		return
	}
	out := models.GettableAlerts{}
	for _, al := range all {
		if al != nil && a.visibleAlert(c, al.Labels) {
			out = append(out, al)
		}
	}
	amJSON(w, out)
}

func (a *amAPI) groups(w http.ResponseWriter, r *http.Request, cluster string, c caller) {
	f, ok := a.alertQuery(w, r)
	if !ok {
		return
	}
	all, err := a.querier().Groups(r.Context(), cluster, f)
	if err != nil {
		a.fail(w, err)
		return
	}
	out := models.AlertGroups{}
	for _, g := range all {
		if g == nil {
			continue
		}
		if !c.session() {
			out = append(out, g)
			continue
		}
		kept := *g
		kept.Alerts = nil
		for _, al := range g.Alerts {
			if al != nil && a.visibleAlert(c, al.Labels) {
				kept.Alerts = append(kept.Alerts, al)
			}
		}
		if len(kept.Alerts) > 0 {
			out = append(out, &kept)
		}
	}
	amJSON(w, out)
}

// pinnedNamespace is the namespace a silence is bound to: exactly one matcher
// on "namespace", an equality (not a regular expression, not a negation), with a
// value.
func pinnedNamespace(ms models.Matchers) (string, bool) {
	ns, n := "", 0
	for _, m := range ms {
		if m == nil || m.Name == nil || m.Value == nil {
			return "", false
		}
		if *m.Name != "namespace" {
			continue
		}
		n++
		if n > 1 || (m.IsRegex != nil && *m.IsRegex) || (m.IsEqual != nil && !*m.IsEqual) || *m.Value == "" {
			return "", false
		}
		ns = *m.Value
	}
	return ns, n == 1
}

// mayReadSilence: a cluster admin reads every silence outside namespaces hidden
// by protection; others those that are bound to a namespace they read.
func (a *amAPI) mayReadSilence(c caller, s *models.GettableSilence) bool {
	if c.admin {
		if c.session() {
			if ns, ok := pinnedNamespace(s.Matchers); ok {
				_, denied := a.prot.Denied(c.res.Identity, ns)
				return !denied
			}
		}
		return true
	}
	ns, ok := pinnedNamespace(s.Matchers)
	return ok && a.readNS(c, ns)
}

// mayWriteSilence: ADR 0029, item 7. A cluster admin (and a silence token) may
// silence anything, but a k9w cluster admin not in a namespace it is refused. An
// editor needs the namespace pinned and the right to edit in it.
func (a *amAPI) mayWriteSilence(c caller, ms models.Matchers) bool {
	ns, pinned := pinnedNamespace(ms)
	if c.admin {
		if c.session() && pinned {
			_, denied := a.prot.DeniedWrite(c.res.Identity, ns)
			return !denied
		}
		return true
	}
	return pinned && canMuteAlert(a.prot, c.res, ns)
}

func silenceState(s *models.GettableSilence) string {
	if s.Status != nil && s.Status.State != nil {
		return *s.Status.State
	}
	return ""
}

func matcherType(m *models.Matcher) labels.MatchType {
	isRegex := m.IsRegex != nil && *m.IsRegex
	isEqual := m.IsEqual == nil || *m.IsEqual
	switch {
	case isRegex && isEqual:
		return labels.MatchRegexp
	case isRegex:
		return labels.MatchNotRegexp
	case isEqual:
		return labels.MatchEqual
	}
	return labels.MatchNotEqual
}

// hasMatchers: the silence has every matcher asked for, same name, type and value.
func hasMatchers(s *models.GettableSilence, want []*labels.Matcher) bool {
	for _, w := range want {
		if !slices.ContainsFunc(s.Matchers, func(m *models.Matcher) bool {
			return m != nil && m.Name != nil && m.Value != nil && *m.Name == w.Name && *m.Value == w.Value && matcherType(m) == w.Type
		}) {
			return false
		}
	}
	return true
}

func (a *amAPI) silences(w http.ResponseWriter, r *http.Request, cluster string, c caller) {
	want := map[string]bool{}
	for _, name := range []string{"active", "pending", "expired"} {
		b, err := boolParam(r, name)
		if err != nil {
			amCoded(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		want[name] = b
	}
	ms, err := parseMatchers(r.URL.Query()["filter"])
	if err != nil {
		amText(w, http.StatusBadRequest, err.Error())
		return
	}
	all, err := a.querier().Silences(r.Context(), cluster)
	if err != nil {
		a.fail(w, err)
		return
	}
	out := models.GettableSilences{}
	for _, s := range all {
		if s == nil || !want[silenceState(s)] || !hasMatchers(s, ms) || !a.mayReadSilence(c, s) {
			continue
		}
		out = append(out, s)
	}
	sortSilences(out)
	amJSON(w, out)
}

var silenceOrder = map[string]int{"active": 1, "pending": 2, "expired": 3}

// sortSilences orders like Alertmanager: active (next to end first), pending
// (next to start first), expired (latest end first).
func sortSilences(s models.GettableSilences) {
	t := func(d *strfmt.DateTime) time.Time {
		if d == nil {
			return time.Time{}
		}
		return time.Time(*d)
	}
	slices.SortStableFunc(s, func(x, y *models.GettableSilence) int {
		sx, sy := silenceState(x), silenceState(y)
		if sx != sy {
			return silenceOrder[sx] - silenceOrder[sy]
		}
		switch sx {
		case "pending":
			return t(x.StartsAt).Compare(t(y.StartsAt))
		case "expired":
			return t(y.EndsAt).Compare(t(x.EndsAt))
		}
		return t(x.EndsAt).Compare(t(y.EndsAt))
	})
}

// silenceID checks the path value; it answers 422 like go-swagger for a bad one.
func silenceID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !strfmt.IsUUID(id) {
		amCoded(w, http.StatusUnprocessableEntity, "silenceID in path must be of type uuid: "+strconv.Quote(id))
		return "", false
	}
	return id, true
}

func (a *amAPI) silence(w http.ResponseWriter, r *http.Request, cluster string, c caller) {
	id, ok := silenceID(w, r)
	if !ok {
		return
	}
	s, err := a.querier().Silence(r.Context(), cluster, id)
	switch {
	case errors.Is(err, am.ErrNotFound):
		amEmpty(w, http.StatusNotFound)
		return
	case err != nil:
		a.fail(w, err)
		return
	case s == nil || !a.mayReadSilence(c, s):
		amEmpty(w, http.StatusNotFound)
		return
	}
	amJSON(w, s)
}

// record audits a silence change. The audit log takes only plain notes: the
// account (empty for a token, which is named by its ID in the detail), the
// namespace the silence is pinned to, and the number of matchers.
func (a *amAPI) record(r *http.Request, c caller, cluster string, outcome audit.Outcome, op, id string, ms models.Matchers) {
	ev := audit.Event{
		Time: a.now(), SourceIP: a.ip(r), Action: audit.AlertSilence,
		Resource: "alerts", Name: auditName(cluster), Outcome: outcome,
	}
	detail := op
	if id != "" {
		detail += " id=" + id
	}
	if c.session() {
		ev.User = c.name
	} else {
		detail += " token=" + c.tokenID
	}
	if ms != nil {
		ns, pinned := pinnedNamespace(ms)
		if pinned {
			ev.Namespace = ns
		}
		detail += " matchers=" + strconv.Itoa(len(ms)) + " pinned=" + strconv.FormatBool(pinned)
	}
	ev.Detail = detail
	a.audit.Record(ev)
}

func (a *amAPI) putSilence(w http.ResponseWriter, r *http.Request, cluster string, c caller) {
	var ps models.PostableSilence
	if err := json.NewDecoder(r.Body).Decode(&ps); err != nil {
		amCoded(w, http.StatusBadRequest, "cannot read the silence: "+err.Error())
		return
	}
	// The creator is who sent the request, whatever the body says.
	by := c.name
	ps.CreatedBy = &by
	if err := ps.Validate(strfmt.Default); err != nil {
		amCoded(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	for _, m := range ps.Matchers {
		if _, err := labels.NewMatcher(matcherType(m), *m.Name, *m.Value); err != nil {
			amText(w, http.StatusBadRequest, "failed to convert API silence to internal silence: "+err.Error())
			return
		}
	}
	start, end := time.Time(*ps.StartsAt), time.Time(*ps.EndsAt)
	if !start.Before(end) {
		amText(w, http.StatusBadRequest, "Failed to create silence: start time must be before end time")
		return
	}
	if end.Before(a.now()) {
		amText(w, http.StatusBadRequest, "Failed to create silence: end time can't be in the past")
		return
	}
	q := a.querier()
	op := "create"
	if ps.ID != "" {
		op = "update"
		if !strfmt.IsUUID(ps.ID) {
			amText(w, http.StatusBadRequest, "failed to convert API silence to internal silence: invalid silence ID")
			return
		}
		// Changing a silence needs the right on what it matches now, too.
		cur, err := q.Silence(r.Context(), cluster, ps.ID)
		switch {
		case errors.Is(err, am.ErrNotFound):
			amEmpty(w, http.StatusNotFound)
			return
		case err != nil:
			a.fail(w, err)
			return
		case cur == nil || !a.mayReadSilence(c, cur):
			amEmpty(w, http.StatusNotFound)
			return
		case !a.mayWriteSilence(c, cur.Matchers):
			a.deny(w, r, c, cluster, op, ps.ID, cur.Matchers)
			return
		}
	}
	if !a.mayWriteSilence(c, ps.Matchers) {
		a.deny(w, r, c, cluster, op, ps.ID, ps.Matchers)
		return
	}
	id, err := q.PutSilence(r.Context(), cluster, &ps, by)
	if err != nil {
		a.record(r, c, cluster, audit.Failure, op, ps.ID, ps.Matchers)
		if errors.Is(err, am.ErrNotFound) {
			amText(w, http.StatusNotFound, err.Error())
			return
		}
		a.fail(w, err)
		return
	}
	a.record(r, c, cluster, audit.Success, op, id, ps.Matchers)
	amJSON(w, map[string]string{"silenceID": id})
}

// deny answers a write the caller has no right to, and audits it.
func (a *amAPI) deny(w http.ResponseWriter, r *http.Request, c caller, cluster, op, id string, ms models.Matchers) {
	a.record(r, c, cluster, audit.Denied, op, id, ms)
	amText(w, http.StatusForbidden, "silences need a namespace=\"<name>\" matcher (an equality) in a namespace you may edit; others need a cluster admin")
}

func (a *amAPI) expireSilence(w http.ResponseWriter, r *http.Request, cluster string, c caller) {
	id, ok := silenceID(w, r)
	if !ok {
		return
	}
	q := a.querier()
	if !c.admin || c.session() {
		cur, err := q.Silence(r.Context(), cluster, id)
		switch {
		case errors.Is(err, am.ErrNotFound), err == nil && (cur == nil || !a.mayReadSilence(c, cur)):
			amEmpty(w, http.StatusNotFound)
			return
		case err != nil:
			a.fail(w, err)
			return
		case !a.mayWriteSilence(c, cur.Matchers):
			a.deny(w, r, c, cluster, "expire", id, cur.Matchers)
			return
		}
	}
	err := q.ExpireSilence(r.Context(), cluster, id)
	switch {
	case errors.Is(err, am.ErrNotFound):
		amEmpty(w, http.StatusNotFound)
		return
	case err != nil:
		a.record(r, c, cluster, audit.Failure, "expire", id, nil)
		a.fail(w, err)
		return
	}
	a.record(r, c, cluster, audit.Success, "expire", id, nil)
	amEmpty(w, http.StatusOK)
}
