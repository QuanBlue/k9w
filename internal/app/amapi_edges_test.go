package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/prometheus/alertmanager/api/v2/models"
	"github.com/prometheus/alertmanager/pkg/labels"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/alerts/amingest"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/protect"
)

// amEdgeQuerier answers with what a test gives it.
type amEdgeQuerier struct {
	err, writeErr error
	receivers     []*models.Receiver
	groups        models.AlertGroups
	silence       *models.GettableSilence
}

func (q amEdgeQuerier) Status(context.Context, string) (*models.AlertmanagerStatus, error) {
	return &models.AlertmanagerStatus{}, q.err
}
func (q amEdgeQuerier) Receivers(context.Context, string) ([]*models.Receiver, error) {
	return q.receivers, q.err
}
func (q amEdgeQuerier) Alerts(context.Context, string, am.AlertFilter) (models.GettableAlerts, error) {
	return nil, q.err
}
func (q amEdgeQuerier) Groups(context.Context, string, am.AlertFilter) (models.AlertGroups, error) {
	return q.groups, q.err
}
func (q amEdgeQuerier) Silences(context.Context, string) (models.GettableSilences, error) {
	return nil, q.err
}
func (q amEdgeQuerier) Silence(context.Context, string, string) (*models.GettableSilence, error) {
	return q.silence, q.err
}
func (q amEdgeQuerier) PutSilence(context.Context, string, *models.PostableSilence, string) (string, error) {
	return "", q.writeErr
}
func (q amEdgeQuerier) ExpireSilence(context.Context, string, string) error { return q.writeErr }

func amEdgeAPI(q am.Querier, rec *recAuditor) *amAPI {
	return &amAPI{
		prot: protect.New(nil), querier: func() am.Querier { return q }, audit: rec,
		now: time.Now, log: slog.New(slog.DiscardHandler),
		ip: func(*http.Request) netip.Addr { return netip.Addr{} }, limit: newNetLimiter(100, time.Minute),
	}
}

func TestAMAPIEngineErrorsAreAnswered(t *testing.T) {
	admin := caller{name: "token:t", token: amingest.KindSilence, tokenID: "tid", admin: true}
	broken := errors.New("engine broke")
	for _, tc := range []struct {
		name   string
		err    error
		call   func(a *amAPI, w http.ResponseWriter, r *http.Request)
		target string
		status int
		body   string
	}{
		{"status", broken, func(a *amAPI, w http.ResponseWriter, r *http.Request) { a.status(w, r, "default", admin) }, "/", 500, "internal error"},
		{"receivers", am.ErrNotFound, func(a *amAPI, w http.ResponseWriter, r *http.Request) { a.receivers(w, r, "default", admin) }, "/", 404, "not found"},
		{"alerts", am.ErrInvalid, func(a *amAPI, w http.ResponseWriter, r *http.Request) { a.alerts(w, r, "default", admin) }, "/", 400, "am: invalid"},
		{"groups", broken, func(a *amAPI, w http.ResponseWriter, r *http.Request) { a.groups(w, r, "default", admin) }, "/", 500, "internal error"},
		{"silences", broken, func(a *amAPI, w http.ResponseWriter, r *http.Request) { a.silences(w, r, "default", admin) }, "/", 500, "internal error"},
		{"silences bad flag", nil, func(a *amAPI, w http.ResponseWriter, r *http.Request) { a.silences(w, r, "default", admin) }, "/?expired=maybe", 422, "expired in query must be of type boolean"},
		{"silences bad filter", nil, func(a *amAPI, w http.ResponseWriter, r *http.Request) { a.silences(w, r, "default", admin) }, "/?filter=%7B%7B", 400, ""},
		{"silence", broken, func(a *amAPI, w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("id", silA)
			a.silence(w, r, "default", admin)
		}, "/", 500, "internal error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := amEdgeAPI(amEdgeQuerier{err: tc.err}, &recAuditor{})
			w := httptest.NewRecorder()
			tc.call(a, w, httptest.NewRequest(http.MethodGet, tc.target, nil))
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) {
				t.Fatalf("got %d %s, want %d %q", w.Code, w.Body, tc.status, tc.body)
			}
		})
	}
}

func TestAMAPINoReceiversIsAnEmptyListAndNilGroupsAreSkipped(t *testing.T) {
	admin := caller{name: "root", admin: true}
	a := amEdgeAPI(amEdgeQuerier{groups: models.AlertGroups{nil}}, &recAuditor{})
	for name, h := range map[string]func(http.ResponseWriter, *http.Request, string, caller){"receivers": a.receivers, "groups": a.groups} {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodGet, "/", nil), "default", admin)
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Errorf("%s: %d %q, want an empty array", name, w.Code, w.Body)
		}
	}
}

func TestAMAPISilenceWriteFailuresAreAudited(t *testing.T) {
	admin := caller{name: "token:t", token: amingest.KindSilence, tokenID: "tid", admin: true}
	cur := amSilence(silA, "active", amMatcher("namespace", "=", "team-a"))
	put := func(id string) string {
		return silenceBody(id, "x", mjson("namespace", "team-a", false, true))
	}
	do := func(q amEdgeQuerier, method, body, id string) (*httptest.ResponseRecorder, *recAuditor) {
		rec := &recAuditor{}
		a := amEdgeAPI(q, rec)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/", strings.NewReader(body))
		if method == http.MethodDelete {
			r.SetPathValue("id", id)
			a.expireSilence(w, r, "default", admin)
		} else {
			a.putSilence(w, r, "default", admin)
		}
		return w, rec
	}

	w, rec := do(amEdgeQuerier{}, http.MethodPost, put("not-a-uuid"), "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid silence ID") || len(rec.events) != 0 {
		t.Fatalf("bad id: %d %s %+v", w.Code, w.Body, rec.events)
	}
	for _, tc := range []struct {
		err    error
		status int
	}{{am.ErrNotFound, 404}, {errors.New("disk"), 500}} {
		w, rec = do(amEdgeQuerier{writeErr: tc.err}, http.MethodPost, put(""), "")
		if w.Code != tc.status || len(rec.events) != 1 || rec.events[0].Outcome != audit.Failure || rec.events[0].Namespace != "team-a" {
			t.Fatalf("put with %v: %d %s %+v", tc.err, w.Code, w.Body, rec.events)
		}
	}
	w, rec = do(amEdgeQuerier{silence: cur, writeErr: errors.New("disk")}, http.MethodDelete, "", silA)
	if w.Code != 500 || len(rec.events) != 1 || rec.events[0].Outcome != audit.Failure || !strings.Contains(rec.events[0].Detail, "expire id="+silA) {
		t.Fatalf("expire: %d %s %+v", w.Code, w.Body, rec.events)
	}
}

func TestAMAPIMatcherAndOrderEdges(t *testing.T) {
	if got := matcherType(amMatcher("a", "!~", "b")); got != labels.MatchNotRegexp {
		t.Errorf("!~ = %v", got)
	}
	// A matcher without a name or value pins no namespace, so no namespaced
	// right applies to it.
	for _, ms := range []models.Matchers{{nil}, {{Value: strp("x")}}, {{Name: strp("namespace")}}} {
		if ns, ok := pinnedNamespace(ms); ok || ns != "" {
			t.Errorf("pinned %v: %q %v", ms, ns, ok)
		}
	}
	if s := silenceState(&models.GettableSilence{}); s != "" {
		t.Errorf("state without a status = %q", s)
	}
	at := func(id, state string, end int) *models.GettableSilence {
		s := amSilence(id, state)
		e := strfmt.DateTime(time.Unix(int64(end), 0))
		s.EndsAt = &e
		return s
	}
	undated := amSilence("undated", "expired")
	undated.EndsAt = nil
	got := models.GettableSilences{undated, at("old", "expired", 10), at("new", "expired", 20), at("on", "active", 5)}
	sortSilences(got)
	var ids []string
	for _, s := range got {
		ids = append(ids, *s.ID)
	}
	if strings.Join(ids, ",") != "on,new,old,undated" {
		t.Fatalf("order %v", ids)
	}
}

func TestAMAPIUnknownClusterAndBadCallers(t *testing.T) {
	e := newEnv(t, "--alerts-listen=:19094", "--cluster-allow-cidrs=127.0.0.0/8")
	root := adminClient(t, e)

	// A token of a cluster that is not registered answers like a hidden one.
	_, ghost, err := e.app.ingest.CreateToken(context.Background(), "ghost", amingest.KindRead, "g", "root")
	if err != nil {
		t.Fatal(err)
	}
	if r := e.client().do("GET", "/alertmanager/ghost/api/v2/status", "", bearerHdr(ghost)...); r.status != 404 {
		t.Fatalf("ghost token: %d %s", r.status, r.body)
	}
	if r := root.do("GET", "/alertmanager/Bad_Name/api/v2/status", ""); r.status != 404 {
		t.Fatalf("invalid cluster name: %d %s", r.status, r.body)
	}
	// A cluster whose credentials were never read yet is "try again", not "not found".
	expect(t, root.post(clustersPath, addBody("late", "http://unreachable.localhost:1", `,"force":true`)), 201, "")
	if r := root.do("GET", "/alertmanager/late/api/v2/status", ""); r.status != 503 || !strings.Contains(string(r.body), "checking this cluster") {
		t.Fatalf("unread cluster: %d %s", r.status, r.body)
	}
	// With the alerts service gone, API v2 says it is unavailable.
	svc := e.app.alerts
	e.app.alerts = nil
	defer func() { e.app.alerts = svc }()
	if r := root.do("GET", "/alertmanager/default/api/v2/status", ""); r.status != 503 || !strings.Contains(string(r.body), "not available") {
		t.Fatalf("no alerts service: %d %s", r.status, r.body)
	}

	// An identity error that is not an AuthError is a plain 401.
	a := amEdgeAPI(amEdgeQuerier{}, &recAuditor{})
	a.identify = func(*http.Request) (kube.Identity, error) { return kube.Identity{}, errors.New("store down") }
	_, status, msg := a.authenticate(httptest.NewRequest("GET", "/", nil), clusters.DefaultID, false)
	if status != 401 || msg != "authentication required" {
		t.Fatalf("%d %q", status, msg)
	}
}
