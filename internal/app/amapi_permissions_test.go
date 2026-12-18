package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/api/v2/models"
	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/alerts/amingest"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	silSys    = "66666666-6666-4666-8666-666666666666" // namespace=kube-system
	silProt   = "77777777-7777-4777-8777-777777777777" // namespace=k9w-sec (protected)
	silShared = "88888888-8888-4888-8888-888888888888" // namespace=shared-ns (objects mode)
	silRegex  = "99999999-9999-4999-8999-999999999999" // namespace=~"team-.*"
)

// defensiveAM extends fakeAM with protected/system/shared alerts and silences,
// plus optional fault injection on Silence reads to test fail-closed paths.
type defensiveAM struct {
	*fakeAM
	extraAlerts []*models.GettableAlert
	extraIDs    []string
	silenceErr  error
}

func newDefensiveAM() *defensiveAM {
	f := newFakeAM()
	d := &defensiveAM{fakeAM: f}
	for _, s := range []*models.GettableSilence{
		amSilence(silSys, "active", amMatcher("namespace", "=", "kube-system")),
		amSilence(silProt, "active", amMatcher("namespace", "=", "k9w-sec")),
		amSilence(silShared, "active", amMatcher("namespace", "=", "shared-ns")),
		amSilence(silRegex, "active", amMatcher("namespace", "=~", "team-.*")),
	} {
		f.silences[*s.ID] = s
		d.extraIDs = append(d.extraIDs, *s.ID)
	}
	d.extraAlerts = []*models.GettableAlert{
		amAlert("e", "k9w-sec", "ProtDown"),
		amAlert("f", "shared-ns", "SharedDown"),
		amAlert("g", "kube-public", "PubDown"),
	}
	return d
}

func (d *defensiveAM) allAlerts() models.GettableAlerts {
	return append(d.fakeAM.alerts(), d.extraAlerts...)
}

func (d *defensiveAM) Alerts(ctx context.Context, cluster string, fl am.AlertFilter) (models.GettableAlerts, error) {
	_, _ = d.fakeAM.Alerts(ctx, cluster, fl)
	return d.allAlerts(), nil
}

func (d *defensiveAM) Groups(ctx context.Context, cluster string, fl am.AlertFilter) (models.AlertGroups, error) {
	gs, err := d.fakeAM.Groups(ctx, cluster, fl)
	if err != nil {
		return nil, err
	}
	rec := "default"
	for _, a := range d.extraAlerts {
		ns := a.Labels["namespace"]
		gs = append(gs, &models.AlertGroup{
			Alerts:   []*models.GettableAlert{a},
			Labels:   models.LabelSet{"namespace": ns},
			Receiver: &models.ReceiverReference{Name: &rec},
		})
	}
	return gs, nil
}

func (d *defensiveAM) Silences(ctx context.Context, cluster string) (models.GettableSilences, error) {
	out, err := d.fakeAM.Silences(ctx, cluster)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, id := range d.extraIDs {
		if s, ok := d.silences[id]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

func (d *defensiveAM) Silence(ctx context.Context, cluster, id string) (*models.GettableSilence, error) {
	d.mu.Lock()
	err := d.silenceErr
	d.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return d.fakeAM.Silence(ctx, cluster, id)
}

func alertNamesOf(t *testing.T, r resp) []string {
	t.Helper()
	var as []struct {
		Labels map[string]string `json:"labels"`
	}
	if err := json.Unmarshal(r.body, &as); err != nil || r.status != http.StatusOK {
		t.Fatalf("alerts: %d %s", r.status, r.body)
	}
	out := make([]string, 0, len(as))
	for _, a := range as {
		out = append(out, a.Labels["alertname"])
	}
	return out
}

func silenceIDsOf(t *testing.T, r resp) []string {
	t.Helper()
	var ss []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(r.body, &ss); err != nil || r.status != http.StatusOK {
		t.Fatalf("silences: %d %s", r.status, r.body)
	}
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		out = append(out, s.ID)
	}
	return out
}

// TestAMAPITokenScopeMatrix verifies every documented token scope (ingest, read,
// silence), auth header shape, revocation/rotation, no session fallback when an
// Authorization header is present, and per-token rate-limit isolation.
func TestAMAPITokenScopeMatrix(t *testing.T) {
	m := newAMEnv(t, "")
	eqA := mjson("namespace", "team-a", false, true)
	createBody := silenceBody("", "forged-author", eqA)
	updateBody := silenceBody(silA, "forged-author", eqA)

	routes := []struct {
		name, method, path, body string
		readOK, silenceOK        bool
	}{
		{"status", "GET", amBase + "status", "", true, true},
		{"receivers", "GET", amBase + "receivers", "", true, true},
		{"alerts", "GET", amBase + "alerts", "", true, true},
		{"groups", "GET", amBase + "alerts/groups", "", true, true},
		{"silences", "GET", amBase + "silences", "", true, true},
		{"silence", "GET", amBase + "silence/" + silA, "", true, true},
		{"create silence", "POST", amBase + "silences", createBody, false, true},
		{"update silence", "POST", amBase + "silences", updateBody, false, true},
		{"expire silence", "DELETE", amBase + "silence/" + silB, "", false, true},
	}

	authHeaders := func(tok string) map[string][]string {
		return map[string][]string{
			"bearer":           bearerHdr(tok),
			"basic-user":       {"Authorization", "Basic " + basic("prom", tok)},
			"basic-empty-user": {"Authorization", "Basic " + basic("", tok)},
		}
	}

	for _, rt := range routes {
		for authName, hdr := range authHeaders(m.ingestTok) {
			r := m.anon().do(rt.method, rt.path, rt.body, hdr...)
			if r.status != http.StatusForbidden {
				t.Errorf("ingest token (%s) %s: %d %s, want 403", authName, rt.name, r.status, r.body)
			}
		}
		for authName, hdr := range authHeaders(m.readTok) {
			want := http.StatusForbidden
			if rt.readOK {
				want = http.StatusOK
			}
			r := m.anon().do(rt.method, rt.path, rt.body, hdr...)
			if r.status != want {
				t.Errorf("read token (%s) %s: %d %s, want %d", authName, rt.name, r.status, r.body, want)
			}
		}
		for authName, hdr := range authHeaders(m.silenceTok) {
			want := http.StatusOK
			if !rt.silenceOK {
				want = http.StatusForbidden
			}
			// No CSRF or Origin required for tokens.
			r := m.anon().do(rt.method, rt.path, rt.body, append(hdr, "Origin", "")...)
			if r.status != want {
				t.Errorf("silence token (%s) %s: %d %s, want %d", authName, rt.name, r.status, r.body, want)
			}
		}
		// Basic auth with token as username and empty password must fail with 401.
		r := m.anon().do(rt.method, rt.path, rt.body, "Authorization", "Basic "+basic(m.silenceTok, ""))
		if r.status != http.StatusUnauthorized || r.header.Get("WWW-Authenticate") == "" {
			t.Errorf("basic token-as-user %s: %d, want 401 with WWW-Authenticate", rt.name, r.status)
		}
	}

	// Session cookie MUST NOT be used as fallback when an Authorization header is sent.
	for name, hdr := range map[string][]string{
		"read token on POST silences":      bearerHdr(m.readTok),
		"ingest token on GET alerts":       bearerHdr(m.ingestTok),
		"empty header with root cookie":    {"Authorization", " "}, // HTTP trims whitespace, while do deletes "".
		"empty bearer with root cookie":    {"Authorization", "Bearer "},
		"empty basic pw with root cookie":  {"Authorization", "Basic " + basic("user", "")},
		"unknown scheme with root cookie":  {"Authorization", "Token " + m.silenceTok},
		"wrong bearer with root cookie":    bearerHdr("k9wa_wrong"),
		"other cluster token with root ck": bearerHdr("k9wa_other"),
	} {
		method, path, body, want := "GET", amBase+"alerts", "", http.StatusUnauthorized
		switch name {
		case "read token on POST silences":
			method, path, body, want = "POST", amBase+"silences", createBody, http.StatusForbidden
		case "ingest token on GET alerts":
			want = http.StatusForbidden
		}
		r := m.root.do(method, path, body, hdr...)
		if r.status != want {
			t.Errorf("%s: %d %s, want %d (must not fall back to session)", name, r.status, r.body, want)
		}
	}

	// Revoked and rotated tokens must stop working with 401 + WWW-Authenticate.
	tv, tempSecret, err := m.app.ingest.CreateToken(t.Context(), clusters.DefaultID, amingest.KindRead, "temp", "root")
	if err != nil {
		t.Fatal(err)
	}
	if r := m.anon().do("GET", amBase+"alerts", "", bearerHdr(tempSecret)...); r.status != http.StatusOK {
		t.Fatalf("new temp read token: %d", r.status)
	}
	rv, rotSecret, err := m.app.ingest.RotateToken(t.Context(), clusters.DefaultID, tv.ID, "root")
	if err != nil {
		t.Fatal(err)
	}
	if r := m.anon().do("GET", amBase+"alerts", "", bearerHdr(tempSecret)...); r.status != http.StatusUnauthorized || r.header.Get("WWW-Authenticate") == "" {
		t.Errorf("old rotated token: %d, want 401", r.status)
	}
	if r := m.anon().do("GET", amBase+"alerts", "", bearerHdr(rotSecret)...); r.status != http.StatusOK {
		t.Errorf("new rotated token: %d", r.status)
	}
	if err := m.app.ingest.RevokeToken(t.Context(), clusters.DefaultID, rv.ID); err != nil {
		t.Fatal(err)
	}
	if r := m.anon().do("GET", amBase+"alerts", "", bearerHdr(rotSecret)...); r.status != http.StatusUnauthorized || r.header.Get("WWW-Authenticate") == "" {
		t.Errorf("revoked token: %d, want 401", r.status)
	}

	// Two distinct tokens with the same name must have independent rate-limit budgets.
	_, same1, err := m.app.ingest.CreateToken(t.Context(), clusters.DefaultID, amingest.KindRead, "shared-name", "root")
	if err != nil {
		t.Fatal(err)
	}
	_, same2, err := m.app.ingest.CreateToken(t.Context(), clusters.DefaultID, amingest.KindRead, "shared-name", "root")
	if err != nil {
		t.Fatal(err)
	}
	last := 0
	for range amAPIPerMinute + 2 {
		last = m.anon().do("GET", amBase+"receivers", "", bearerHdr(same1)...).status
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("token 1 after limit: %d, want 429", last)
	}
	if r := m.anon().do("GET", amBase+"receivers", "", bearerHdr(same2)...); r.status != http.StatusOK {
		t.Errorf("same-named token 2 was rate-limited by token 1: %d %s", r.status, r.body)
	}
}

// TestAMAPIRoleAndNamespacePermissions verifies documented namespace access and
// silence permissions across all access-table roles, including protected and
// system namespaces.
func TestAMAPIRoleAndNamespacePermissions(t *testing.T) {
	fake := newDefensiveAM()
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertsQuerier = fake }, "--alerts-listen=:19094", "--protected-namespaces=k9w-sec")
	e.addUser("root", "k9w:super-admin")
	for _, u := range []string{"cad", "alladm", "nsadm", "alled", "allvee", "mixed", "noneu"} {
		e.addUser(u)
	}
	e.addUser("customu", "team-ops")

	// Allow custom group team-ops in the group policy.
	if err := e.app.Auth.GroupPolicy().Set(append(e.app.Auth.GroupPolicy().Allowed(), "team-ops")); err != nil {
		t.Fatal(err)
	}

	table := []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "cad", Role: clusters.RoleClusterAdmin},
		{Subject: clusters.SubjectUser, Name: "alladm", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "nsadm", Role: clusters.RoleAdmin, Namespaces: []string{"team-a"}},
		{Subject: clusters.SubjectUser, Name: "alled", Role: clusters.RoleEditor},
		{Subject: clusters.SubjectUser, Name: "allvee", Role: clusters.RoleViewer},
		{Subject: clusters.SubjectUser, Name: "mixed", Role: clusters.RoleViewer},
		{Subject: clusters.SubjectUser, Name: "mixed", Role: clusters.RoleEditor, Namespaces: []string{"team-a"}},
		{Subject: clusters.SubjectGroup, Name: "team-ops", Role: clusters.RoleCustom},
		{Subject: clusters.SubjectUser, Name: "noneu", Role: clusters.RoleEditor, None: true},
	}
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, table); err != nil {
		t.Fatal(err)
	}

	clients := map[string]*client{}
	for i, u := range []string{"root", "cad", "alladm", "nsadm", "alled", "allvee", "mixed", "customu", "noneu"} {
		if i > 0 && i%4 == 0 {
			// Stay below the per-IP auth rate limit on the frozen test clock.
			e.clock.Advance(2 * time.Minute)
		}
		c := e.client()
		c.enroll(u)
		clients[u] = c
	}

	// 1. User with None: true row sees 404 identical to missing cluster on all routes.
	for _, p := range []string{"status", "receivers", "alerts", "alerts/groups", "silences", "silence/" + silA} {
		r := clients["noneu"].do("GET", amBase+p, "")
		miss := clients["noneu"].do("GET", "/alertmanager/nope/api/v2/"+p, "")
		if r.status != http.StatusNotFound || string(r.body) != string(miss.body) {
			t.Errorf("noneu %s: %d %q vs missing %d %q", p, r.status, r.body, miss.status, miss.body)
		}
	}

	// 2. status & receivers: super-admin, cluster-admin, and all-ns admin ONLY.
	for _, tc := range []struct {
		user string
		want int
	}{
		{"root", 200}, {"cad", 200}, {"alladm", 200},
		{"nsadm", 403}, {"alled", 403}, {"allvee", 403}, {"mixed", 403}, {"customu", 403},
	} {
		for _, ep := range []string{"status", "receivers"} {
			if r := clients[tc.user].do("GET", amBase+ep, ""); r.status != tc.want {
				t.Errorf("%s GET %s: %d %s, want %d", tc.user, ep, r.status, r.body, tc.want)
			}
		}
	}

	// 3. Alerts visibility per role (protected k9w-sec and system kube-system/kube-public hidden from non-super-admins).
	for _, tc := range []struct {
		user string
		want []string
	}{
		{"root", []string{"PodA", "PodB", "NodeDown", "SysDown", "ProtDown", "SharedDown", "PubDown"}},
		{"cad", []string{"PodA", "PodB", "NodeDown", "SharedDown"}},
		{"alladm", []string{"PodA", "PodB", "NodeDown", "SharedDown"}},
		{"nsadm", []string{"PodA"}},
		{"alled", []string{"PodA", "PodB", "SharedDown"}},
		{"allvee", []string{"PodA", "PodB", "SharedDown"}},
		{"mixed", []string{"PodA", "PodB", "SharedDown"}},
		{"customu", []string{"PodA", "PodB", "SharedDown"}},
	} {
		got := alertNamesOf(t, clients[tc.user].do("GET", amBase+"alerts", ""))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s alerts = %v, want %v", tc.user, got, tc.want)
		}
	}

	// 4. Silence reads per role: protected/system silences hidden from cluster-admin and all-ns admin too.
	for _, tc := range []struct {
		user string
		want []string
	}{
		{"root", []string{silA, silB, silSys, silProt, silShared, silRegex, silAll}},
		{"cad", []string{silA, silB, silShared, silRegex, silAll}},
		{"alladm", []string{silA, silB, silShared, silRegex, silAll}},
		{"nsadm", []string{silA}},
		{"alled", []string{silA, silB, silShared}},
		{"allvee", []string{silA, silB, silShared}},
		{"mixed", []string{silA, silB, silShared}},
		{"customu", []string{silA, silB, silShared}},
	} {
		got := silenceIDsOf(t, clients[tc.user].do("GET", amBase+"silences", ""))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s silences = %v, want %v", tc.user, got, tc.want)
		}
	}

	// Protected/system silences return 404 without body on direct GET for cad and alladm.
	for _, u := range []string{"cad", "alladm", "alled"} {
		for _, id := range []string{silSys, silProt} {
			r := clients[u].do("GET", amBase+"silence/"+id, "")
			if r.status != http.StatusNotFound || len(r.body) != 0 {
				t.Errorf("%s GET silence/%s: %d %q, want 404 empty", u, id, r.status, r.body)
			}
		}
	}

	// 5. Silence create rights per role.
	eq := func(ns string) string { return mjson("namespace", ns, false, true) }
	post := func(u string, ms ...string) resp {
		return clients[u].do("POST", amBase+"silences", silenceBody("", "x", ms...))
	}
	for _, tc := range []struct {
		name, user string
		ms         []string
		want       int
	}{
		// all-ns admin behaves as cluster admin, still blocked on kube-system and protected ns.
		{"alladm unpinned", "alladm", []string{mjson("alertname", "X", false, true)}, 200},
		{"alladm regex", "alladm", []string{mjson("namespace", "team-.*", true, true)}, 200},
		{"alladm kube-system", "alladm", []string{eq("kube-system")}, 403},
		{"alladm protected", "alladm", []string{eq("k9w-sec")}, 403},
		// cad blocked on kube-system, kube-public, and protected ns.
		{"cad protected", "cad", []string{eq("k9w-sec")}, 403},
		{"cad kube-public", "cad", []string{eq("kube-public")}, 403},
		// ns-scoped admin: only pinned team-a.
		{"nsadm team-a", "nsadm", []string{eq("team-a")}, 200},
		{"nsadm team-b", "nsadm", []string{eq("team-b")}, 403},
		{"nsadm unpinned", "nsadm", []string{mjson("alertname", "X", false, true)}, 403},
		{"nsadm regex", "nsadm", []string{mjson("namespace", "team-a", true, true)}, 403},
		// all-ns editor: pinned non-protected ns only; never unpinned/regex/protected/system.
		{"alled team-b", "alled", []string{eq("team-b")}, 200},
		{"alled unpinned", "alled", []string{mjson("alertname", "X", false, true)}, 403},
		{"alled regex", "alled", []string{mjson("namespace", "team-.*", true, true)}, 403},
		{"alled kube-system", "alled", []string{eq("kube-system")}, 403},
		{"alled protected", "alled", []string{eq("k9w-sec")}, 403},
		// all-ns viewer: never writes.
		{"allvee team-a", "allvee", []string{eq("team-a")}, 403},
		// mixed (all-ns viewer + team-a editor): only team-a.
		{"mixed team-a", "mixed", []string{eq("team-a")}, 200},
		{"mixed team-b", "mixed", []string{eq("team-b")}, 403},
		{"mixed unpinned", "mixed", []string{mjson("alertname", "X", false, true)}, 403},
		// custom group: never writes silences.
		{"customu team-a", "customu", []string{eq("team-a")}, 403},
		// super-admin: allowed on protected and system namespaces.
		{"root protected", "root", []string{eq("k9w-sec")}, 200},
	} {
		if r := post(tc.user, tc.ms...); r.status != tc.want {
			t.Errorf("%s: %d %s, want %d", tc.name, r.status, r.body, tc.want)
		}
	}

	// 6. Silence update & expire: cad and alladm MUST NOT update or expire protected/system silences.
	for _, u := range []string{"cad", "alladm"} {
		for _, id := range []string{silSys, silProt} {
			if r := clients[u].do("POST", amBase+"silences", silenceBody(id, "x", eq("team-a"))); r.status != http.StatusNotFound || len(r.body) != 0 {
				t.Errorf("%s update protected %s: %d %q, want 404 empty", u, id, r.status, r.body)
			}
			if r := clients[u].do("DELETE", amBase+"silence/"+id, ""); r.status != http.StatusNotFound || len(r.body) != 0 {
				t.Errorf("%s expire protected %s: %d %q, want 404 empty", u, id, r.status, r.body)
			}
		}
	}
	// Mixed user can read silB (team-b) as viewer, so update/expire on silB must be 403 (not 200),
	// and cannot move silA (team-a) into team-b (403).
	if r := clients["mixed"].do("POST", amBase+"silences", silenceBody(silB, "x", eq("team-a"))); r.status != http.StatusForbidden {
		t.Errorf("mixed update silB->team-a: %d %s, want 403", r.status, r.body)
	}
	if r := clients["mixed"].do("POST", amBase+"silences", silenceBody(silA, "x", eq("team-b"))); r.status != http.StatusForbidden {
		t.Errorf("mixed update silA->team-b: %d %s, want 403", r.status, r.body)
	}
	if r := clients["mixed"].do("DELETE", amBase+"silence/"+silB, ""); r.status != http.StatusForbidden {
		t.Errorf("mixed expire silB: %d %s, want 403", r.status, r.body)
	}
	if r := clients["mixed"].do("DELETE", amBase+"silence/"+silA, ""); r.status != http.StatusOK {
		t.Errorf("mixed expire silA: %d %s, want 200", r.status, r.body)
	}
	// Verify protected/system silences were NEVER expired.
	for _, exp := range fake.expiredIDs() {
		if exp == silSys || exp == silProt || exp == silB {
			t.Errorf("refused silence %s reached ExpireSilence", exp)
		}
	}
	// Super-admin CAN expire protected and system silences.
	for _, id := range []string{silSys, silProt} {
		if r := clients["root"].do("DELETE", amBase+"silence/"+id, ""); r.status != http.StatusOK {
			t.Errorf("root expire %s: %d %s, want 200", id, r.status, r.body)
		}
	}
}

// TestAMAPISharedReleaseNamespaceReadOnly verifies that in --protect-release-namespace=objects
// mode, non-super-admins (including k9w:cluster-admin and all-ns k9w:admin) can read alerts
// and silences in the shared release namespace, but are refused 403 on create, update, and
// expire of silences pinned to that namespace.
func TestAMAPISharedReleaseNamespaceReadOnly(t *testing.T) {
	fake := newDefensiveAM()
	primaryKube := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(primaryKube.Close)

	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	cfg, err := config.Load([]string{
		"--kubeconfig=/unused", "--users-file=/unused/users.json",
		"--external-url", origin, "--listen", addr, "--alerts-listen=:19094",
	}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode, cfg.UsersFile = config.ModeInCluster, ""
	cfg.ReleaseObjects, cfg.ReleaseNamespace, cfg.ReleaseName, cfg.ReleaseFullname = true, "shared-ns", "k9w", "k9w"

	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: primaryKube.URL}, "primary", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	ub := store.NewMemoryBackend()
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	ab := &syncBuffer{}
	a, err := New(t.Context(), cfg, Deps{
		Factory: f, UsersBackend: ub, KeysBackend: store.NewMemoryBackend(),
		ClusterTest: fakeClusterTest, Audit: ab, Now: clk.Now,
		PasswordParams: cheap, Version: "v0.0.0-test", AlertsQuerier: fake,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	openPrimary(t, a, cfg.Groups)
	srv.Config.Handler = a.Server.Handler()
	srv.Start()
	t.Cleanup(srv.Close)

	e := &env{t: t, srv: srv, origin: origin, app: a, clock: clk, audit: ab, users: signedUsers(t, a, ub)}
	e.addUser("root", "k9w:super-admin")
	for _, u := range []string{"cad", "alladm", "alled"} {
		e.addUser(u)
	}
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "cad", Role: clusters.RoleClusterAdmin},
		{Subject: clusters.SubjectUser, Name: "alladm", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "alled", Role: clusters.RoleEditor},
	}); err != nil {
		t.Fatal(err)
	}
	clients := map[string]*client{}
	for _, u := range []string{"root", "cad", "alladm", "alled"} {
		c := e.client()
		c.enroll(u)
		clients[u] = c
	}
	_, silTok, err := e.app.ingest.CreateToken(t.Context(), clusters.DefaultID, amingest.KindSilence, "oncall", "root")
	if err != nil {
		t.Fatal(err)
	}

	eqShared := mjson("namespace", "shared-ns", false, true)
	eqTeamA := mjson("namespace", "team-a", false, true)
	for _, u := range []string{"cad", "alladm", "alled"} {
		// Read is allowed in shared objects-mode namespace.
		if !slices.Contains(alertNamesOf(t, clients[u].do("GET", amBase+"alerts", "")), "SharedDown") {
			t.Errorf("%s should read SharedDown alert in objects-mode namespace", u)
		}
		if r := clients[u].do("GET", amBase+"silence/"+silShared, ""); r.status != http.StatusOK {
			t.Errorf("%s GET silence/%s: %d %s, want 200", u, silShared, r.status, r.body)
		}
		// Create, update (from or to shared-ns), and expire MUST be refused with 403.
		if r := clients[u].do("POST", amBase+"silences", silenceBody("", "x", eqShared)); r.status != http.StatusForbidden {
			t.Errorf("%s create in shared-ns: %d %s, want 403", u, r.status, r.body)
		}
		if r := clients[u].do("POST", amBase+"silences", silenceBody(silShared, "x", eqTeamA)); r.status != http.StatusForbidden {
			t.Errorf("%s update silShared->team-a: %d %s, want 403", u, r.status, r.body)
		}
		if r := clients[u].do("POST", amBase+"silences", silenceBody(silA, "x", eqShared)); r.status != http.StatusForbidden {
			t.Errorf("%s update silA->shared-ns: %d %s, want 403", u, r.status, r.body)
		}
		if r := clients[u].do("DELETE", amBase+"silence/"+silShared, ""); r.status != http.StatusForbidden {
			t.Errorf("%s expire silShared: %d %s, want 403", u, r.status, r.body)
		}
	}
	if len(fake.putCalls()) != 0 || len(fake.expiredIDs()) != 0 {
		t.Fatalf("refused shared-ns writes reached engine: puts=%d expired=%d", len(fake.putCalls()), len(fake.expiredIDs()))
	}

	// Super-admin and silence token CAN write/expire in shared-ns.
	if r := clients["root"].do("POST", amBase+"silences", silenceBody("", "x", eqShared)); r.status != http.StatusOK {
		t.Errorf("root create in shared-ns: %d %s", r.status, r.body)
	}
	if r := clients["root"].do("DELETE", amBase+"silence/"+silShared, ""); r.status != http.StatusOK {
		t.Errorf("root expire silShared: %d %s", r.status, r.body)
	}
	if r := e.client().do("POST", amBase+"silences", silenceBody("", "x", eqShared), bearerHdr(silTok)...); r.status != http.StatusOK {
		t.Errorf("silence token create in shared-ns: %d %s", r.status, r.body)
	}
}

// TestAMAPISilenceUpdateNoOracleAndFailClosed verifies:
//  1. Updating an unknown silence UUID returns the exact same empty 404 as updating
//     an unreadable silence UUID (even when the new matchers are forbidden), so an
//     editor cannot probe for silence existence in other namespaces.
//  2. Backend errors from Querier.Silence fail closed (500) on both update and expire
//     and never invoke PutSilence or ExpireSilence.
func TestAMAPISilenceUpdateNoOracleAndFailClosed(t *testing.T) {
	fake := newDefensiveAM()
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertsQuerier = fake }, "--alerts-listen=:19094")
	e.addUser("ed")
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "ed", Role: clusters.RoleEditor, Namespaces: []string{"team-a"}},
	}); err != nil {
		t.Fatal(err)
	}
	ed := e.client()
	ed.enroll("ed")

	eqA := mjson("namespace", "team-a", false, true)
	eqB := mjson("namespace", "team-b", false, true)
	missingID := "55555555-5555-4555-8555-555555555555"

	// No oracle between unreadable existing silence (silB, silAll) and missing UUID,
	// regardless of whether the requested new matchers are allowed or forbidden.
	for _, ms := range []string{eqA, eqB} {
		rMissing := ed.do("POST", amBase+"silences", silenceBody(missingID, "x", ms))
		rOther := ed.do("POST", amBase+"silences", silenceBody(silB, "x", ms))
		rAll := ed.do("POST", amBase+"silences", silenceBody(silAll, "x", ms))
		for label, r := range map[string]resp{"missing": rMissing, "other": rOther, "all": rAll} {
			if r.status != http.StatusNotFound || len(r.body) != 0 {
				t.Errorf("%s (%s): %d %q, want 404 empty", label, ms, r.status, r.body)
			}
		}
		if string(rMissing.body) != string(rOther.body) || string(rMissing.body) != string(rAll.body) {
			t.Errorf("oracle mismatch: missing=%q other=%q all=%q", rMissing.body, rOther.body, rAll.body)
		}
	}

	// Fail closed when Querier.Silence returns a backend error.
	fake.mu.Lock()
	fake.silenceErr = errors.New("backend unavailable")
	fake.mu.Unlock()
	if r := ed.do("POST", amBase+"silences", silenceBody(silB, "x", eqA)); r.status != http.StatusInternalServerError {
		t.Errorf("update with Silence error: %d %s, want 500", r.status, r.body)
	}
	if r := ed.do("DELETE", amBase+"silence/"+silB, ""); r.status != http.StatusInternalServerError {
		t.Errorf("expire with Silence error: %d %s, want 500", r.status, r.body)
	}
	if len(fake.putCalls()) != 0 || len(fake.expiredIDs()) != 0 {
		t.Fatalf("fail-open write reached engine: puts=%d expired=%d", len(fake.putCalls()), len(fake.expiredIDs()))
	}
}

// TestAMAPITokenAdminPermissions verifies that k9w:cluster-admin cannot manage
// receiver/API v2 tokens (super-admin only) and that rotating a token cannot
// escalate its kind.
func TestAMAPITokenAdminPermissions(t *testing.T) {
	m := newAMEnv(t, "")
	m.addUser("root2", "k9w:super-admin")
	root2 := m.client()
	root2.enroll("root2")

	// Cluster admin of default gets 403 on all token & receiver admin routes.
	for _, r := range []resp{
		m.cad.do("GET", amReceiverPath, ""),
		m.cad.do("GET", amTokensPath, ""),
		m.cad.do("POST", amTokensPath, `{"kind":"read","name":"x"}`),
		m.cad.do("DELETE", amTokensPath+"/"+m.tokenID("prom"), ""),
	} {
		expect(t, r, http.StatusForbidden, "admin_required")
	}

	// Rotating a read token with {"rotate": id, "kind": "silence"} MUST keep kind=read.
	// enroll already leaves a fresh step-up on root2.
	readID := m.tokenID("grafana")
	rot := root2.do("POST", amTokensPath, `{"rotate":"`+readID+`","kind":"silence","name":"escalated"}`)
	if rot.status != http.StatusOK {
		t.Fatalf("rotate: %d %s", rot.status, rot.body)
	}
	v := rot.json()
	tok := v["token"].(map[string]any)
	if tok["kind"] != amingest.KindRead || tok["name"] != "grafana" {
		t.Fatalf("rotate changed kind/name: %v", tok)
	}
	newSecret := v["secret"].(string)
	if r := m.anon().do("POST", amBase+"silences", silenceBody("", "x", mjson("namespace", "team-a", false, true)), bearerHdr(newSecret)...); r.status != http.StatusForbidden {
		t.Errorf("rotated read token silenced: %d %s, want 403", r.status, r.body)
	}
}

// TestAMAPIRemoteClusterProtectedAndIsolation verifies that on a remote cluster,
// a k9w cluster admin is still refused kube-system and protected namespaces on
// reads, creates, updates, and expires, and tokens/sessions stay isolated per cluster.
func TestAMAPIRemoteClusterProtectedAndIsolation(t *testing.T) {
	fake := newDefensiveAM()
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertsQuerier = fake }, "--alerts-listen=:19094", "--protected-namespaces=k9w-sec")
	e.addUser("root", "k9w:super-admin")
	e.addUser("defed")

	root := e.client()
	root.enroll("root")
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "defed", Role: clusters.RoleEditor, Namespaces: []string{"team-a"}},
	}); err != nil {
		t.Fatal(err)
	}
	if r := root.post(clustersPath, addBody("prod", "https://prod.example.com:6443", `,"force":true,"access":[{"subject":"user","name":"prodcad","role":"cluster-admin","namespaces":[]}]`)); r.status != http.StatusCreated {
		t.Fatalf("add prod: %d %s", r.status, r.body)
	}
	e.addUser("prodcad")
	prodcad := e.client()
	prodcad.enroll("prodcad")
	defed := e.client()
	defed.enroll("defed")

	const prodBase = "/alertmanager/prod/api/v2/"
	// prodcad on remote cluster prod: kube-system and protected k9w-sec remain hidden and unwriteable.
	got := alertNamesOf(t, prodcad.do("GET", prodBase+"alerts", ""))
	if slices.Contains(got, "SysDown") || slices.Contains(got, "ProtDown") {
		t.Errorf("prodcad saw protected/system alerts on prod: %v", got)
	}
	if !slices.Contains(got, "PodA") || !slices.Contains(got, "NodeDown") {
		t.Errorf("prodcad missed tenant/cluster alerts on prod: %v", got)
	}
	for _, id := range []string{silSys, silProt} {
		if r := prodcad.do("GET", prodBase+"silence/"+id, ""); r.status != http.StatusNotFound || len(r.body) != 0 {
			t.Errorf("prodcad GET %s on prod: %d %q, want 404 empty", id, r.status, r.body)
		}
		if r := prodcad.do("DELETE", prodBase+"silence/"+id, ""); r.status != http.StatusNotFound || len(r.body) != 0 {
			t.Errorf("prodcad DELETE %s on prod: %d %q, want 404 empty", id, r.status, r.body)
		}
	}
	for _, ns := range []string{"kube-system", "k9w-sec"} {
		if r := prodcad.do("POST", prodBase+"silences", silenceBody("", "x", mjson("namespace", ns, false, true))); r.status != http.StatusForbidden {
			t.Errorf("prodcad create %s on prod: %d %s, want 403", ns, r.status, r.body)
		}
	}

	// Cross-cluster isolation: defed cannot see prod (404 identical to missing);
	// prod tokens cannot access default (401); default tokens cannot access prod (401).
	if h, miss := defed.do("GET", prodBase+"alerts", ""), defed.do("GET", "/alertmanager/nope/api/v2/alerts", ""); h.status != http.StatusNotFound || string(h.body) != string(miss.body) {
		t.Errorf("defed prod vs nope: %d %q vs %d %q", h.status, h.body, miss.status, miss.body)
	}
	_, prodRead, err := e.app.ingest.CreateToken(t.Context(), "prod", amingest.KindRead, "g-prod", "root")
	if err != nil {
		t.Fatal(err)
	}
	_, defRead, err := e.app.ingest.CreateToken(t.Context(), clusters.DefaultID, amingest.KindRead, "g-def", "root")
	if err != nil {
		t.Fatal(err)
	}
	if r := e.client().do("GET", amBase+"alerts", "", bearerHdr(prodRead)...); r.status != http.StatusUnauthorized {
		t.Errorf("prod token on default: %d, want 401", r.status)
	}
	if r := e.client().do("GET", prodBase+"alerts", "", bearerHdr(defRead)...); r.status != http.StatusUnauthorized {
		t.Errorf("default token on prod: %d, want 401", r.status)
	}
	if r := e.client().do("GET", prodBase+"alerts", "", bearerHdr(prodRead)...); r.status != http.StatusOK {
		t.Errorf("prod token on prod: %d %s, want 200", r.status, r.body)
	}
}
