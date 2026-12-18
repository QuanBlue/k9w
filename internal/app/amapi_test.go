package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/prometheus/alertmanager/api/v2/models"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/alerts/amingest"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
)

// fakeAM is an am.Querier with a few alerts and silences, that notes what it is asked.
type fakeAM struct {
	mu       sync.Mutex
	silences map[string]*models.GettableSilence
	lastF    am.AlertFilter
	puts     []putCall
	expired  []string
}

type putCall struct {
	cluster, by, id string
	silence         models.PostableSilence
}

const (
	silA   = "11111111-1111-4111-8111-111111111111" // namespace=team-a
	silB   = "22222222-2222-4222-8222-222222222222" // namespace=team-b
	silAll = "33333333-3333-4333-8333-333333333333" // no namespace
)

func strp(s string) *string { return &s }
func boolp(b bool) *bool    { return &b }

func amMatcher(name, op, value string) *models.Matcher {
	return &models.Matcher{Name: strp(name), Value: strp(value), IsRegex: boolp(op == "=~" || op == "!~"), IsEqual: boolp(op == "=" || op == "=~")}
}

func amSilence(id, state string, ms ...*models.Matcher) *models.GettableSilence {
	at := strfmt.DateTime(time.Now().Add(time.Hour))
	start := strfmt.DateTime(time.Now().Add(-time.Hour))
	return &models.GettableSilence{
		ID: &id, Status: &models.SilenceStatus{State: &state}, UpdatedAt: &start,
		Silence: models.Silence{Comment: strp("c"), CreatedBy: strp("someone"), StartsAt: &start, EndsAt: &at, Matchers: ms},
	}
}

func newFakeAM() *fakeAM {
	f := &fakeAM{silences: map[string]*models.GettableSilence{}}
	for _, s := range []*models.GettableSilence{
		amSilence(silA, "active", amMatcher("namespace", "=", "team-a"), amMatcher("alertname", "=", "KubePodCrashLooping")),
		amSilence(silB, "active", amMatcher("namespace", "=", "team-b")),
		amSilence(silAll, "pending", amMatcher("alertname", "=~", "Kube.*")),
	} {
		f.silences[*s.ID] = s
	}
	return f
}

func amAlert(fp, ns, name string) *models.GettableAlert {
	l := models.LabelSet{"alertname": name}
	if ns != "" {
		l["namespace"] = ns
	}
	t := strfmt.DateTime(time.Now())
	st := "active"
	return &models.GettableAlert{
		Alert: models.Alert{Labels: l}, Fingerprint: &fp, StartsAt: &t, EndsAt: &t, UpdatedAt: &t,
		Status:    &models.AlertStatus{State: &st, InhibitedBy: []string{}, SilencedBy: []string{}},
		Receivers: []*models.ReceiverReference{{Name: strp("default")}},
	}
}

func (f *fakeAM) alerts() models.GettableAlerts {
	return models.GettableAlerts{amAlert("a", "team-a", "PodA"), amAlert("b", "team-b", "PodB"), amAlert("c", "", "NodeDown"), amAlert("d", "kube-system", "SysDown")}
}

func (f *fakeAM) Status(context.Context, string) (*models.AlertmanagerStatus, error) {
	orig := "route: {}"
	return &models.AlertmanagerStatus{Config: &models.AlertmanagerConfig{Original: &orig}}, nil
}

func (f *fakeAM) Receivers(context.Context, string) ([]*models.Receiver, error) {
	return []*models.Receiver{{Name: strp("default")}}, nil
}

func (f *fakeAM) Alerts(_ context.Context, _ string, fl am.AlertFilter) (models.GettableAlerts, error) {
	f.mu.Lock()
	f.lastF = fl
	f.mu.Unlock()
	return f.alerts(), nil
}

func (f *fakeAM) Groups(_ context.Context, _ string, fl am.AlertFilter) (models.AlertGroups, error) {
	f.mu.Lock()
	f.lastF = fl
	f.mu.Unlock()
	d := "default"
	one := func(ns string, as ...*models.GettableAlert) *models.AlertGroup {
		return &models.AlertGroup{Alerts: as, Labels: models.LabelSet{"namespace": ns}, Receiver: &models.ReceiverReference{Name: &d}}
	}
	a := f.alerts()
	return models.AlertGroups{one("team-a", a[0]), one("team-b", a[1]), one("", a[2]), one("mixed", a[0], a[1])}, nil
}

func (f *fakeAM) Silences(context.Context, string) (models.GettableSilences, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out models.GettableSilences
	for _, id := range []string{silA, silB, silAll} {
		if s, ok := f.silences[id]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeAM) Silence(_ context.Context, _, id string) (*models.GettableSilence, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.silences[id]; ok {
		return s, nil
	}
	return nil, am.ErrNotFound
}

func (f *fakeAM) PutSilence(_ context.Context, cluster string, s *models.PostableSilence, by string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := s.ID
	if id != "" {
		if _, ok := f.silences[id]; !ok {
			return "", am.ErrNotFound
		}
	} else {
		id = fmt.Sprintf("aaaaaaaa-0000-4000-8000-%012d", len(f.puts)+1)
	}
	f.puts = append(f.puts, putCall{cluster: cluster, by: by, id: id, silence: *s})
	sil := amSilence(id, "active", s.Matchers...)
	f.silences[id] = sil
	return id, nil
}

func (f *fakeAM) ExpireSilence(_ context.Context, _, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.silences[id]; !ok {
		return am.ErrNotFound
	}
	f.expired = append(f.expired, id)
	return nil
}

func (f *fakeAM) putCalls() []putCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.puts)
}

func (f *fakeAM) expiredIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.expired)
}

func (f *fakeAM) filter() am.AlertFilter {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastF
}

// amEnv is an app with accounts of every kind and a token of each kind.
type amEnv struct {
	*env
	fake                           *fakeAM
	root, cad, ed, ed2, vee        *client
	ingestTok, readTok, silenceTok string
}

func newAMEnv(t *testing.T, base string, extra ...string) *amEnv {
	t.Helper()
	fake := newFakeAM()
	e := newEnvDeps(t, base, func(d *Deps) { d.AlertsQuerier = fake }, append([]string{"--alerts-listen=:19094"}, extra...)...)
	for _, u := range []string{"cad", "ed", "ed2", "vee"} {
		e.addUser(u)
	}
	e.addUser("root", "k9w:super-admin")
	table := []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "cad", Role: clusters.RoleClusterAdmin, Namespaces: []string{}},
		{Subject: clusters.SubjectUser, Name: "ed", Role: clusters.RoleEditor, Namespaces: []string{"team-a"}},
		{Subject: clusters.SubjectUser, Name: "ed2", Role: clusters.RoleEditor, Namespaces: []string{"team-b"}},
		{Subject: clusters.SubjectUser, Name: "vee", Role: clusters.RoleViewer, Namespaces: []string{"team-a"}},
	}
	if _, err := e.app.Clusters.SetAccess(context.Background(), clusters.DefaultID, table); err != nil {
		t.Fatal(err)
	}
	m := &amEnv{env: e, fake: fake}
	for name, c := range map[string]**client{"root": &m.root, "cad": &m.cad, "ed": &m.ed, "ed2": &m.ed2, "vee": &m.vee} {
		*c = e.client()
		(*c).enroll(name)
	}
	mk := func(kind, name string) string {
		_, secret, err := e.app.ingest.CreateToken(context.Background(), clusters.DefaultID, kind, name, "root")
		if err != nil {
			t.Fatal(err)
		}
		return secret
	}
	m.ingestTok, m.readTok, m.silenceTok = mk(amingest.KindIngest, "prom"), mk(amingest.KindRead, "grafana"), mk(amingest.KindSilence, "oncall")
	return m
}

const amBase = "/alertmanager/default/api/v2/"

func bearerHdr(secret string) []string { return []string{"Authorization", "Bearer " + secret} }

// anon is a client without a session, for token callers.
func (m *amEnv) anon() *client { return m.env.client() }

func silenceBody(id, createdBy string, ms ...string) string {
	return fmt.Sprintf(`{%s"matchers":[%s],"startsAt":%q,"endsAt":%q,"createdBy":%q,"comment":"maintenance"}`,
		func() string {
			if id == "" {
				return ""
			}
			return fmt.Sprintf(`"id":%q,`, id)
		}(), strings.Join(ms, ","),
		time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), time.Now().Add(time.Hour).UTC().Format(time.RFC3339), createdBy)
}

func mjson(name, value string, regex, equal bool) string {
	return fmt.Sprintf(`{"name":%q,"value":%q,"isRegex":%t,"isEqual":%t}`, name, value, regex, equal)
}

func (m *amEnv) names(r resp) []string {
	m.t.Helper()
	var as []struct {
		Labels map[string]string `json:"labels"`
	}
	if err := json.Unmarshal(r.body, &as); err != nil || r.status != 200 {
		m.t.Fatalf("alerts: %d %s", r.status, r.body)
	}
	out := []string{}
	for _, a := range as {
		out = append(out, a.Labels["alertname"])
	}
	return out
}

func (m *amEnv) ids(r resp) []string {
	m.t.Helper()
	var as []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(r.body, &as); err != nil || r.status != 200 {
		m.t.Fatalf("silences: %d %s", r.status, r.body)
	}
	out := []string{}
	for _, a := range as {
		out = append(out, a.ID)
	}
	return out
}

func TestAMAPIAlertsPerCaller(t *testing.T) {
	m := newAMEnv(t, "")
	for _, c := range []struct {
		who  string
		cl   *client
		hdr  []string
		want []string
	}{
		{"super-admin", m.root, nil, []string{"PodA", "PodB", "NodeDown", "SysDown"}},
		{"cluster admin", m.cad, nil, []string{"PodA", "PodB", "NodeDown"}}, // kube-system is out of reach of a k9w cluster admin
		{"editor in team-a", m.ed, nil, []string{"PodA"}},
		{"editor in team-b", m.ed2, nil, []string{"PodB"}},
		{"viewer in team-a", m.vee, nil, []string{"PodA"}},
		{"read token", m.anon(), bearerHdr(m.readTok), []string{"PodA", "PodB", "NodeDown", "SysDown"}},
		{"silence token", m.anon(), bearerHdr(m.silenceTok), []string{"PodA", "PodB", "NodeDown", "SysDown"}},
	} {
		if got := m.names(c.cl.do("GET", amBase+"alerts", "", c.hdr...)); !slices.Equal(got, c.want) {
			t.Errorf("%s: alerts %v, want %v", c.who, got, c.want)
		}
	}
	// Basic authentication carries a token too (any user name).
	r := m.anon().do("GET", amBase+"alerts", "", "Authorization", "Basic "+basic("any", m.readTok))
	if r.status != 200 {
		t.Errorf("basic auth: %d %s", r.status, r.body)
	}
	// Groups: the alerts of other namespaces and the groups left empty are gone.
	groups := func(c *client, hdr ...string) []string {
		var gs []struct {
			Labels map[string]string `json:"labels"`
			Alerts []struct {
				Labels map[string]string `json:"labels"`
			} `json:"alerts"`
		}
		r := c.do("GET", amBase+"alerts/groups", "", hdr...)
		if err := json.Unmarshal(r.body, &gs); err != nil || r.status != 200 {
			t.Fatalf("groups: %d %s", r.status, r.body)
		}
		out := []string{}
		for _, g := range gs {
			n := []string{}
			for _, a := range g.Alerts {
				n = append(n, a.Labels["alertname"])
			}
			out = append(out, g.Labels["namespace"]+":"+strings.Join(n, "+"))
		}
		return out
	}
	if got := groups(m.ed); !slices.Equal(got, []string{"team-a:PodA", "mixed:PodA"}) {
		t.Errorf("editor groups %v", got)
	}
	if got := groups(m.cad); !slices.Equal(got, []string{"team-a:PodA", "team-b:PodB", ":NodeDown", "mixed:PodA+PodB"}) {
		t.Errorf("cluster admin groups %v", got)
	}
	if got := groups(m.anon(), bearerHdr(m.readTok)...); len(got) != 4 {
		t.Errorf("token groups %v", got)
	}
}

func basic(user, pw string) string { return base64.StdEncoding.EncodeToString([]byte(user + ":" + pw)) }

func TestAMAPIQuery(t *testing.T) {
	m := newAMEnv(t, "")
	hdr := bearerHdr(m.readTok)
	a := m.anon()
	if r := a.do("GET", amBase+`alerts?filter=alertname%3D%22PodA%22&filter=namespace%3D~%22team.*%22&active=false&unprocessed=false&receiver=def.*`, "", hdr...); r.status != 200 {
		t.Fatalf("query: %d %s", r.status, r.body)
	}
	f := m.fake.filter()
	if f.Active || !f.Silenced || !f.Inhibited || f.Unprocessed || len(f.Matchers) != 2 || f.Receiver != "^(?:def.*)$" {
		t.Errorf("filter %+v", f)
	}
	if f.Matchers[0].String() != `alertname="PodA"` || f.Matchers[1].String() != `namespace=~"team.*"` {
		t.Errorf("matchers %v %v", f.Matchers[0], f.Matchers[1])
	}
	if r := a.do("GET", amBase+"alerts", "", hdr...); !(m.fake.filter().Active && m.fake.filter().Silenced && m.fake.filter().Inhibited && m.fake.filter().Unprocessed) || r.status != 200 {
		t.Errorf("defaults %+v", m.fake.filter())
	}
	// Errors are Alertmanager's: a JSON string with 400, validation 422.
	r := a.do("GET", amBase+"alerts?filter=%7Bbroken", "", hdr...)
	var msg string
	if r.status != 400 || json.Unmarshal(r.body, &msg) != nil || msg == "" {
		t.Errorf("bad filter: %d %s", r.status, r.body)
	}
	r = a.do("GET", amBase+"alerts?receiver=(", "", hdr...)
	if r.status != 400 || !strings.Contains(string(r.body), "failed to parse receiver param") {
		t.Errorf("bad receiver: %d %s", r.status, r.body)
	}
	if r := a.do("GET", amBase+"alerts?active=maybe", "", hdr...); r.status != 422 {
		t.Errorf("bad flag: %d %s", r.status, r.body)
	}
	if r := a.do("GET", amBase+"alerts/groups?filter=%7Bbroken", "", hdr...); r.status != 400 {
		t.Errorf("groups bad filter: %d", r.status)
	}
	// Silences: state flags, filter, order (active, then pending).
	if got := m.ids(a.do("GET", amBase+"silences", "", hdr...)); len(got) != 3 || got[2] != silAll {
		t.Errorf("silences %v", got)
	}
	if got := m.ids(a.do("GET", amBase+"silences?active=false", "", hdr...)); !slices.Equal(got, []string{silAll}) {
		t.Errorf("pending only %v", got)
	}
	if got := m.ids(a.do("GET", amBase+"silences?filter=namespace%3D%22team-b%22", "", hdr...)); !slices.Equal(got, []string{silB}) {
		t.Errorf("filtered %v", got)
	}
	if got := m.ids(a.do("GET", amBase+"silences?expired=false&pending=false&filter=alertname%3D~%22Kube.*%22", "", hdr...)); len(got) != 0 {
		t.Errorf("regex matcher is another matcher %v", got)
	}
	// Empty lists are [], not null.
	if r := a.do("GET", amBase+"silences?active=false&pending=false&expired=false", "", hdr...); strings.TrimSpace(string(r.body)) != "[]" {
		t.Errorf("empty: %s", r.body)
	}
}

func TestAMAPIStatusAndReceivers(t *testing.T) {
	m := newAMEnv(t, "")
	for _, p := range []string{"status", "receivers"} {
		for _, c := range []struct {
			who  string
			cl   *client
			hdr  []string
			want int
		}{
			{"super-admin", m.root, nil, 200}, {"cluster admin", m.cad, nil, 200},
			{"editor", m.ed, nil, 403}, {"viewer", m.vee, nil, 403},
			{"read token", m.anon(), bearerHdr(m.readTok), 200}, {"silence token", m.anon(), bearerHdr(m.silenceTok), 200},
			{"ingest token", m.anon(), bearerHdr(m.ingestTok), 403},
			{"no credentials", m.anon(), nil, 401},
			{"a bad token", m.anon(), bearerHdr("k9wa_nope"), 401},
		} {
			if r := c.cl.do("GET", amBase+p, "", c.hdr...); r.status != c.want {
				t.Errorf("%s as %s: %d %s, want %d", p, c.who, r.status, r.body, c.want)
			}
		}
	}
	if r := m.root.do("GET", amBase+"status", ""); !strings.Contains(string(r.body), "route: {}") {
		t.Errorf("status body %s", r.body)
	}
}

func TestAMAPISilenceReads(t *testing.T) {
	m := newAMEnv(t, "")
	if got := m.ids(m.root.do("GET", amBase+"silences", "")); len(got) != 3 {
		t.Errorf("super-admin %v", got)
	}
	if got := m.ids(m.ed.do("GET", amBase+"silences", "")); !slices.Equal(got, []string{silA}) {
		t.Errorf("editor sees only the silences of its namespaces: %v", got)
	}
	if got := m.ids(m.cad.do("GET", amBase+"silences", "")); len(got) != 3 {
		t.Errorf("cluster admin %v", got)
	}
	if r := m.ed.do("GET", amBase+"silence/"+silA, ""); r.status != 200 || !strings.Contains(string(r.body), silA) {
		t.Errorf("own: %d %s", r.status, r.body)
	}
	// What one may not read is as absent as what is not there: 404 without a body.
	for _, id := range []string{silB, silAll, "44444444-4444-4444-8444-444444444444"} {
		if r := m.ed.do("GET", amBase+"silence/"+id, ""); r.status != 404 || len(r.body) != 0 {
			t.Errorf("editor GET %s: %d %q", id, r.status, r.body)
		}
	}
	if r := m.root.do("GET", amBase+"silence/not-a-uuid", ""); r.status != 422 {
		t.Errorf("bad id: %d %s", r.status, r.body)
	}
	if r := m.anon().do("GET", amBase+"silence/"+silAll, "", bearerHdr(m.readTok)...); r.status != 200 {
		t.Errorf("token: %d", r.status)
	}
}

func TestAMAPISilenceWrites(t *testing.T) {
	m := newAMEnv(t, "")
	post := func(c *client, body string, hdr ...string) resp { return c.do("POST", amBase+"silences", body, hdr...) }
	eq := func(ns string) string { return mjson("namespace", ns, false, true) }

	// An editor: an equality on a namespace it may edit.
	r := post(m.ed, silenceBody("", "mallory", eq("team-a"), mjson("alertname", "PodA", false, true)))
	var ok struct {
		SilenceID string `json:"silenceID"`
	}
	if err := json.Unmarshal(r.body, &ok); err != nil || r.status != 200 || ok.SilenceID == "" {
		t.Fatalf("editor in its namespace: %d %s", r.status, r.body)
	}
	// createdBy is forced, in the call and in what the engine is given.
	puts := m.fake.putCalls()
	if len(puts) != 1 || puts[0].by != "ed" || *puts[0].silence.CreatedBy != "ed" || puts[0].cluster != "default" {
		t.Fatalf("put %+v", puts)
	}
	for _, c := range []struct {
		name string
		cl   *client
		ms   []string
		want int
	}{
		{"editor, other namespace", m.ed, []string{eq("team-b")}, 403},
		{"editor, no namespace", m.ed, []string{mjson("alertname", "X", false, true)}, 403},
		{"editor, regex namespace", m.ed, []string{mjson("namespace", "team-a", true, true)}, 403},
		{"editor, regex covering all", m.ed, []string{mjson("namespace", ".*", true, true)}, 403},
		{"editor, not-equal namespace", m.ed, []string{mjson("namespace", "team-a", false, false)}, 403},
		{"editor, two namespaces", m.ed, []string{eq("team-a"), eq("team-b")}, 403},
		{"editor, the same namespace twice", m.ed, []string{eq("team-a"), eq("team-a")}, 403},
		{"editor, empty namespace", m.ed, []string{eq("")}, 403},
		{"viewer, own namespace", m.vee, []string{eq("team-a")}, 403},
		{"editor of another namespace", m.ed2, []string{eq("team-a")}, 403},
		{"cluster admin, no namespace", m.cad, []string{mjson("alertname", "X", false, true)}, 200},
		{"cluster admin, regex namespace", m.cad, []string{mjson("namespace", "team-.*", true, true)}, 200},
		{"cluster admin, kube-system", m.cad, []string{eq("kube-system")}, 403},
		{"super-admin, regex namespace", m.root, []string{mjson("namespace", "team-.*", true, true)}, 200},
		{"super-admin, kube-system", m.root, []string{eq("kube-system")}, 200},
	} {
		if r := post(c.cl, silenceBody("", "x", c.ms...)); r.status != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, r.status, r.body, c.want)
		}
	}
	// A silence token acts as cluster admin and signs as itself.
	n := len(m.fake.putCalls())
	if r := post(m.anon(), silenceBody("", "mallory", mjson("alertname", "X", false, true)), bearerHdr(m.silenceTok)...); r.status != 200 {
		t.Fatalf("silence token: %d %s", r.status, r.body)
	}
	if p := m.fake.putCalls(); len(p) != n+1 || p[n].by != "token:oncall" || *p[n].silence.CreatedBy != "token:oncall" {
		t.Errorf("token put %+v", p)
	}
	// Read and ingest tokens cannot write; nor can anybody without credentials.
	for _, c := range []struct {
		name string
		hdr  []string
		want int
	}{{"read", bearerHdr(m.readTok), 403}, {"ingest", bearerHdr(m.ingestTok), 403}, {"none", nil, 401}, {"unknown", bearerHdr("k9wa_x"), 401}} {
		if r := post(m.anon(), silenceBody("", "x", eq("team-a")), c.hdr...); r.status != c.want {
			t.Errorf("%s token POST: %d, want %d", c.name, r.status, c.want)
		}
	}
	// Alertmanager's own checks.
	body := func(start, end time.Time) string {
		return fmt.Sprintf(`{"matchers":[%s],"startsAt":%q,"endsAt":%q,"createdBy":"x","comment":"c"}`, eq("team-a"), start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339))
	}
	now := time.Now()
	for name, b := range map[string]string{
		"end before start": body(now.Add(time.Hour), now.Add(time.Minute)),
		"end in the past":  body(now.Add(-2*time.Hour), now.Add(-time.Hour)),
	} {
		if r := post(m.ed, b); r.status != 400 || !strings.Contains(string(r.body), "Failed to create silence") {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	if r := post(m.ed, `{"matchers":[],"startsAt":"2030-01-01T00:00:00Z","endsAt":"2030-01-02T00:00:00Z","createdBy":"x","comment":"c"}`); r.status != 422 {
		t.Errorf("no matchers: %d %s", r.status, r.body)
	}
	if r := post(m.ed, `not json`); r.status != 400 {
		t.Errorf("bad JSON: %d", r.status)
	}
	if r := post(m.root, silenceBody("", "x", mjson("a", "(", true, true))); r.status != 400 {
		t.Errorf("bad regex: %d %s", r.status, r.body)
	}
	// Audit.
	a := m.audit.String()
	for _, want := range []string{`"action":"alert_silence"`, `"detail":"create id=` + ok.SilenceID + ` matchers=2 pinned=true"`, `"outcome":"denied"`, `"namespace":"team-a"`, `"user":"ed"`, ` token=` + m.tokenID("oncall") + ` matchers=1 pinned=false"`} {
		if !strings.Contains(a, want) {
			t.Errorf("audit lacks %q:\n%s", want, a)
		}
	}
}

func (m *amEnv) tokenID(name string) string {
	m.t.Helper()
	toks, err := m.app.ingest.Tokens(context.Background(), clusters.DefaultID)
	if err != nil {
		m.t.Fatal(err)
	}
	for _, tk := range toks {
		if tk.Name == name {
			return tk.ID
		}
	}
	m.t.Fatalf("no token %s", name)
	return ""
}

func TestAMAPISilenceUpdateAndExpire(t *testing.T) {
	m := newAMEnv(t, "")
	eq := func(ns string) string { return mjson("namespace", ns, false, true) }
	put := func(c *client, id string, ms ...string) resp {
		return c.do("POST", amBase+"silences", silenceBody(id, "x", ms...))
	}
	// Updating a silence of the editor's namespace works, and an update is not a new silence.
	if r := put(m.ed, silA, eq("team-a")); r.status != 200 || !strings.Contains(string(r.body), silA) {
		t.Fatalf("update own: %d %s", r.status, r.body)
	}
	if p := m.fake.putCalls(); len(p) != 1 || p[0].id != silA || p[0].by != "ed" {
		t.Errorf("update %+v", p)
	}
	// Another's silence cannot be taken over by rewriting its matchers.
	n := len(m.fake.putCalls())
	if r := put(m.ed, silB, eq("team-a")); r.status != 404 {
		t.Errorf("take over another namespace's silence: %d %s", r.status, r.body)
	}
	if r := put(m.ed, silAll, eq("team-a")); r.status != 404 {
		t.Errorf("take over a cluster-wide silence: %d %s", r.status, r.body)
	}
	// Nor can one's own be moved to a namespace one may not edit.
	if r := put(m.ed, silA, eq("team-b")); r.status != 403 {
		t.Errorf("move out: %d %s", r.status, r.body)
	}
	if r := put(m.ed, "55555555-5555-4555-8555-555555555555", eq("team-a")); r.status != 404 {
		t.Errorf("unknown id: %d %s", r.status, r.body)
	}
	if len(m.fake.putCalls()) != n {
		t.Errorf("a refused update reached the engine: %+v", m.fake.putCalls())
	}
	// A viewer reads its namespace's silence but may not expire it.
	del := func(c *client, id string, hdr ...string) resp {
		return c.do("DELETE", amBase+"silence/"+id, "", hdr...)
	}
	if r := del(m.vee, silA); r.status != 403 {
		t.Errorf("viewer expire: %d %s", r.status, r.body)
	}
	// An editor expires the silences of its namespaces only.
	for _, c := range []struct {
		name string
		cl   *client
		id   string
		want int
	}{
		{"editor, other namespace", m.ed, silB, 404}, {"editor, cluster-wide", m.ed, silAll, 404},
		{"editor, unknown", m.ed, "55555555-5555-4555-8555-555555555555", 404},
		{"editor, own", m.ed, silA, 200}, {"cluster admin", m.cad, silAll, 200}, {"super-admin", m.root, silB, 200},
	} {
		if r := del(c.cl, c.id); r.status != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, r.status, r.body, c.want)
		}
	}
	if got := m.fake.expiredIDs(); !slices.Equal(got, []string{silA, silAll, silB}) {
		t.Errorf("expired %v", got)
	}
	// Tokens: silence expires, read and ingest cannot; an unknown id is 404.
	if r := del(m.anon(), silA, bearerHdr(m.silenceTok)...); r.status != 200 {
		t.Errorf("silence token: %d", r.status)
	}
	if r := del(m.anon(), "55555555-5555-4555-8555-555555555555", bearerHdr(m.silenceTok)...); r.status != 404 {
		t.Errorf("silence token, unknown: %d", r.status)
	}
	for _, tok := range []string{m.readTok, m.ingestTok} {
		if r := del(m.anon(), silA, bearerHdr(tok)...); r.status != 403 {
			t.Errorf("token DELETE: %d", r.status)
		}
	}
	if r := del(m.root, "bad"); r.status != 422 {
		t.Errorf("bad id: %d", r.status)
	}
	if a := m.audit.String(); !strings.Contains(a, `"detail":"expire id=`+silA+`"`) || !strings.Contains(a, `"detail":"update id=`+silA+` matchers=1 pinned=true"`) {
		t.Errorf("audit:\n%s", a)
	}
}

func TestAMAPISessionWritesNeedCSRFAndOrigin(t *testing.T) {
	m := newAMEnv(t, "")
	body := silenceBody("", "x", mjson("namespace", "team-a", false, true))
	for name, hdr := range map[string][]string{
		"no CSRF token":      {auth.CSRFHeader, ""},
		"a wrong CSRF token": {auth.CSRFHeader, "nope"},
		"another origin":     {"Origin", "https://evil.example"},
		"a cross-site fetch": {"Sec-Fetch-Site", "cross-site"},
	} {
		if r := m.ed.do("POST", amBase+"silences", body, hdr...); r.status != 403 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
		if r := m.ed.do("DELETE", amBase+"silence/"+silA, "", hdr...); r.status != 403 {
			t.Errorf("DELETE with %s: %d %s", name, r.status, r.body)
		}
	}
	if n := len(m.fake.putCalls()) + len(m.fake.expiredIDs()); n != 0 {
		t.Errorf("%d refused writes reached the engine", n)
	}
	// A token needs neither.
	if r := m.anon().do("POST", amBase+"silences", body, append(bearerHdr(m.silenceTok), "Origin", "")...); r.status != 200 {
		t.Errorf("token without CSRF: %d %s", r.status, r.body)
	}
	// A session cookie is not enough when the cookie is for nobody.
	if r := m.anon().do("GET", amBase+"alerts", ""); r.status != 401 {
		t.Errorf("anonymous: %d", r.status)
	}
}

// A cluster that is not there, and one the caller may not see, answer alike; a
// token of one cluster is no use on another.
func TestAMAPIClusterNotFound(t *testing.T) {
	m := newAMEnv(t, "")
	if r := m.root.post(clustersPath, addBody("prod", "https://prod.example.com:6443", `,"force":true,"access":[{"subject":"user","name":"zed","role":"viewer","namespaces":[]}]`)); r.status != http.StatusCreated {
		t.Fatalf("add cluster: %d %s", r.status, r.body)
	}
	hidden := m.ed.do("GET", "/alertmanager/prod/api/v2/alerts", "")
	missing := m.ed.do("GET", "/alertmanager/nope/api/v2/alerts", "")
	if hidden.status != 404 || missing.status != 404 || string(hidden.body) != string(missing.body) {
		t.Errorf("hidden %d %q, missing %d %q", hidden.status, hidden.body, missing.status, missing.body)
	}
	for _, p := range []string{"status", "silences", "alerts/groups", "silence/" + silA} {
		if h, x := m.ed.do("GET", "/alertmanager/prod/api/v2/"+p, ""), m.ed.do("GET", "/alertmanager/nope/api/v2/"+p, ""); h.status != 404 || h.status != x.status || string(h.body) != string(x.body) {
			t.Errorf("%s: %d %q vs %d %q", p, h.status, h.body, x.status, x.body)
		}
	}
	if r := m.ed.do("POST", "/alertmanager/prod/api/v2/silences", silenceBody("", "x", mjson("namespace", "team-a", false, true))); r.status != 404 {
		t.Errorf("POST to a hidden cluster: %d", r.status)
	}
	// The default cluster is not special either.
	if r := m.anon().do("GET", "/alertmanager/default/api/v2/alerts", ""); r.status != 401 {
		t.Errorf("anonymous: %d", r.status)
	}
	// zed has a row on prod and sees it (the engine of the fake answers for any cluster).
	m.addUser("zed")
	zed := m.client()
	zed.enroll("zed")
	if r := zed.do("GET", "/alertmanager/prod/api/v2/alerts", ""); r.status != 200 {
		t.Errorf("a cluster the caller sees: %d %s", r.status, r.body)
	}
	// A token of default on prod or on a name that does not exist: 401 either way.
	for _, c := range []string{"prod", "nope", "Bad_Name"} {
		if r := m.anon().do("GET", "/alertmanager/"+c+"/api/v2/alerts", "", bearerHdr(m.readTok)...); r.status != 401 {
			t.Errorf("token of default on %s: %d", c, r.status)
		}
	}
}

func TestAMAPIRateLimit(t *testing.T) {
	m := newAMEnv(t, "")
	a := m.anon()
	last := 0
	for i := 0; i < amAPIPerMinute+5; i++ {
		last = a.do("GET", amBase+"receivers", "", bearerHdr(m.readTok)...).status
	}
	if last != 429 {
		t.Errorf("after %d requests: %d, want 429", amAPIPerMinute+5, last)
	}
	// Another caller has its own budget.
	if r := m.root.do("GET", amBase+"receivers", ""); r.status != 200 {
		t.Errorf("another caller: %d", r.status)
	}
}

// Without a fake, API v2 reads the alerts service itself.
func TestAMAPIRealEngine(t *testing.T) {
	e := newEnvDeps(t, "", nil, "--alerts-listen=:19094")
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	for _, p := range []string{"alerts", "alerts/groups", "silences", "receivers"} {
		r := root.do("GET", amBase+p, "")
		if r.status != 200 || !strings.HasPrefix(strings.TrimSpace(string(r.body)), "[") {
			t.Errorf("%s from the alerts service: %d %s", p, r.status, r.body)
		}
	}
	if r := root.do("GET", amBase+"status", ""); r.status != 200 || !strings.Contains(string(r.body), `"config"`) {
		t.Errorf("status from the alerts service: %d %s", r.status, r.body)
	}
}

// The two ingest routes are on the main port only when asked, with the same tokens.
func TestAMAPIIngestOnMain(t *testing.T) {
	post := func(m *amEnv, path, tok string) int {
		body := `[{"labels":{"alertname":"FromProm"},"startsAt":"` + time.Now().Add(-time.Minute).UTC().Format(time.RFC3339) + `"}]`
		if strings.HasSuffix(path, "/webhook") {
			body = `{"version":"4","status":"firing","alerts":[{"status":"firing","labels":{"alertname":"FromWebhook"},"startsAt":"` + time.Now().Add(-time.Minute).UTC().Format(time.RFC3339) + `"}]}`
		}
		return m.anon().do("POST", path, body, bearerHdr(tok)...).status
	}
	on := newAMEnv(t, "/a/k9w", "--alerts-ingest-on-main")
	for _, p := range []string{"/alertmanager/default/api/v2/alerts", "/alertmanager/default/webhook"} {
		if got := post(on, p, on.ingestTok); got != 200 {
			t.Errorf("on, ingest token, %s: %d", p, got)
		}
		for name, tok := range map[string]string{"read": on.readTok, "silence": on.silenceTok, "unknown": "k9wa_x"} {
			want := 403
			if name == "unknown" {
				want = 401
			}
			if got := post(on, p, tok); got != want {
				t.Errorf("on, %s token, %s: %d, want %d", name, p, got, want)
			}
		}
	}
	// The same server answers the API v2 under its base path.
	if r := on.anon().do("GET", amBase+"alerts", "", bearerHdr(on.readTok)...); r.status != 200 {
		t.Errorf("API v2 under the base path: %d %s", r.status, r.body)
	}
	st := on.root.do("GET", "/api/admin/clusters/default/alerts/receiver", "").json()
	if st["active"] != float64(2) {
		t.Errorf("the alerts reached the same store as the receiver's: %v", st)
	}
	off := newAMEnv(t, "")
	for _, p := range []string{"/alertmanager/default/api/v2/alerts", "/alertmanager/default/webhook"} {
		if got := post(off, p, off.ingestTok); got != 404 {
			t.Errorf("off, %s: %d, want 404", p, got)
		}
	}
	// Whatever the port, a session cannot send alerts.
	if r := on.root.do("POST", amBase+"alerts", `[]`); r.status != 401 {
		t.Errorf("session POST alerts: %d", r.status)
	}
}
