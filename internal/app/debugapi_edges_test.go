package app

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

// edgeAdminCall runs an admin handler behind the real scope guard, with the
// session of c, so a hand-built API sees the caller's scope.
func edgeAdminCall(t *testing.T, e *env, c *client, h func(http.ResponseWriter, *http.Request, auth.Session) error, method, body, id string) resp {
	t.Helper()
	r := httptest.NewRequest(method, e.origin+"/x", strings.NewReader(body))
	r.AddCookie(&http.Cookie{Name: e.cookieName(), Value: c.cookie})
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	e.app.Auth.Scoped(false, h).ServeHTTP(w, r)
	return resp{w.Code, w.Body.Bytes(), w.Header()}
}

// edgeHomeRegistry is a registry whose stored cluster "alias" turns out to be
// the cluster k9w runs in: listed for the admin, unknown to everything else.
func edgeHomeRegistry(t *testing.T) *clusters.Registry {
	t.Helper()
	ctx := context.Background()
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":"home-uid"}}`)
	}))
	t.Cleanup(api.Close)
	primary, err := kube.NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "primary", kube.DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := store.NewMemoryBackend()
	open := func(o clusters.Options) *clusters.Registry {
		st, err := clusters.NewStore(b, make([]byte, 32), nil)
		if err != nil {
			t.Fatal(err)
		}
		o.Net = &clusters.NetPolicy{AllowLoopback: true}
		o.HomeTLS = func(context.Context) *clusters.HomeTLS { return nil }
		return clusters.New(primary, st, o)
	}
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw}))
	before := open(clusters.Options{Test: fakeClusterTest})
	if _, err := before.Add(ctx, clusters.Spec{ID: "alias", Server: api.URL, CAData: ca, Token: "t"}, false); err != nil {
		t.Fatal(err)
	}
	r := open(clusters.Options{HomeUID: func(context.Context) string { return "home-uid" }})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the home check", func() bool {
		if _, err := r.AdminGet("alias"); err != nil { // starts the check
			t.Fatal(err)
		}
		_, err := r.DebugState("alias")
		return errors.Is(err, clusters.ErrUnknown)
	})
	return r
}

func TestDebugSettingsErrorsAreTypedAnswers(t *testing.T) {
	var logged strings.Builder
	d := &debugAPI{log: slog.New(slog.NewTextHandler(&logged, nil))}
	for name, c := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"invalid":   {&clusters.InvalidError{Field: "nodeNamespace", Msg: "bad"}, 400, "invalid_debug_settings"},
		"unknown":   {clusters.ErrUnknown, 404, "unknown_cluster"},
		"no access": {clusters.ErrNoAccess, 403, "no_access"},
		"checking":  {clusters.ErrChecking, 503, "cluster_checking"},
		"no store":  {clusters.ErrNoStore, 501, "debug_unavailable"},
		"full":      {store.ErrFull, 507, "state_full"},
		"conflict":  {store.ErrConflict, 409, "store_conflict"},
		"other":     {errors.New("disk on fire"), 503, "unavailable"},
	} {
		if got := d.fail(c.err); got.Status != c.status || got.Code != c.code {
			t.Errorf("%s: %d %q", name, got.Status, got.Code)
		}
	}
	if !strings.Contains(logged.String(), "disk on fire") {
		t.Errorf("an unexpected error is not logged: %s", logged.String())
	}
}

func TestDebugTestIsRateLimitedAndRefundedWhenNothingWasReached(t *testing.T) {
	now := time.Unix(1000, 0)
	free := &debugAPI{}
	sess := auth.Session{Username: "root"}
	for range 2 * netLimitPerMinute {
		if err := free.throttle(sess); err != nil {
			t.Fatalf("without a limiter: %v", err)
		}
		free.refund(sess)
	}

	e := newClusterEnv(t)
	c := adminClient(t, e)
	d := &debugAPI{
		reg: e.app.Clusters, svc: e.app.Auth, audit: &audit.Recorder{},
		now: func() time.Time { return now }, limit: newNetLimiter(1, time.Minute),
	}
	stranger := func(w http.ResponseWriter, r *http.Request, s auth.Session) error {
		s.Username, s.Groups = "nobody", nil
		return d.test(w, r, s)
	}
	// Refused before the cluster is reached: the slot is given back.
	for range 2 {
		expect(t, edgeAdminCall(t, e, c, stranger, "POST", `{}`, "default"), 403, "no_access")
	}
	if r := edgeAdminCall(t, e, c, d.test, "POST", "", "default"); r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	r := edgeAdminCall(t, e, c, d.test, "POST", "", "default")
	expect(t, r, 429, "rate_limited")
	if r.header.Get("Retry-After") != "60" || !strings.Contains(string(r.body), "try again in 60 s") {
		t.Fatalf("%v %s", r.header, r.body)
	}
}

func TestDebugRoutesRefuseBadRequests(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	rec := &audit.Recorder{}
	d := &debugAPI{reg: e.app.Clusters, svc: e.app.Auth, audit: rec, now: time.Now}
	call := func(h func(http.ResponseWriter, *http.Request, auth.Session) error, body, id string) resp {
		return edgeAdminCall(t, e, c, h, "POST", body, id)
	}
	for _, h := range []func(http.ResponseWriter, *http.Request, auth.Session) error{d.get, d.test} {
		expect(t, call(h, `{}`, "nope"), 404, "unknown_cluster")
		// Without the caller's scope the cluster is not the caller's.
		r := httptest.NewRequest("GET", "/x", nil)
		r.SetPathValue("id", "default")
		if err := h(httptest.NewRecorder(), r, auth.Session{}); err != errNotYours {
			t.Errorf("no scope: %v", err)
		}
	}
	for _, h := range []func(http.ResponseWriter, *http.Request, auth.Session) error{d.put, d.reset} {
		expect(t, call(h, `{}`, "nope"), 404, "unknown_cluster")
	}
	for _, body := range []string{`{"enabled":"yes"}`, `{"other":1}`, `{} {}`} {
		expect(t, call(d.put, body, "default"), 400, "bad_request")
	}
	for _, body := range []string{`{"other":1}`, `{} {}`} {
		expect(t, call(d.test, body, "default"), 400, "bad_request")
	}
	expect(t, call(d.test, `{"nodeNamespace":"Bad_NS"}`, "default"), 400, "invalid_debug_settings")
	if got := rec.Events(); len(got) != 0 {
		t.Fatalf("refused requests changed or tested something: %+v", got)
	}
}

func TestDebugRoutesOfAClusterThatIsTheHomeCluster(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	rec := &audit.Recorder{}
	d := &debugAPI{reg: edgeHomeRegistry(t), svc: e.app.Auth, audit: rec, now: time.Now}
	for name, h := range map[string]func(http.ResponseWriter, *http.Request, auth.Session) error{"get": d.get, "put": d.put, "reset": d.reset, "test": d.test} {
		r := edgeAdminCall(t, e, c, h, "POST", `{}`, "alias")
		if r.status != 404 || r.code() != "unknown_cluster" {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	// The reset was tried and is recorded as a failure.
	got := rec.Events()
	if len(got) != 1 || got[0].Action != audit.ClusterDebugSettings || got[0].Outcome != audit.Failure || got[0].Detail != "" {
		t.Fatalf("%+v", got)
	}
}

func TestDebugFieldsSetByTheDeploymentCannotBeChanged(t *testing.T) {
	e := newClusterEnv(t, `--debug-clusters={"default":{"enabled":true,"node":{"enabled":false,"namespace":"ops"}}}`)
	adminClient(t, e)
	rec := &audit.Recorder{}
	d := &debugAPI{reg: e.app.Clusters, svc: e.app.Auth, audit: rec, now: time.Now, inCluster: true}
	put := func(id, body string) error {
		r := httptest.NewRequest("PUT", "/x", strings.NewReader(body))
		r.SetPathValue("id", id)
		return d.put(httptest.NewRecorder(), r, auth.Session{Username: "root"})
	}
	for field, c := range map[string]struct{ body, key string }{
		"enabled":       {`{"enabled":false,"nodeEnabled":false,"nodeNamespace":"ops"}`, "debug.clusters.default.enabled"},
		"nodeEnabled":   {`{"enabled":true,"nodeEnabled":true,"nodeNamespace":"ops"}`, "debug.clusters.default.node.enabled"},
		"nodeNamespace": {`{"enabled":true,"nodeEnabled":false,"nodeNamespace":" "}`, "debug.clusters.default.node.namespace"},
	} {
		// An empty id is the primary cluster.
		for _, id := range []string{"default", ""} {
			err := put(id, c.body)
			st, code := cov6Code(err)
			if st != 409 || code != "helm_managed" || !strings.Contains(err.Error(), c.key) {
				t.Errorf("%s as %q: %v", field, id, err)
			}
		}
	}
	for _, ev := range rec.Events() {
		if ev.Outcome != audit.Denied || !strings.HasPrefix(ev.Detail, "reason=helm_managed field=") {
			t.Errorf("%+v", ev)
		}
	}
	if len(rec.Events()) != 6 {
		t.Fatalf("%d audit lines", len(rec.Events()))
	}
}

func TestDebugResetGoesBackToTheDeploymentDefault(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	rec := &audit.Recorder{}
	d := &debugAPI{reg: e.app.Clusters, svc: e.app.Auth, audit: rec, now: time.Now}
	saved := edgeAdminCall(t, e, c, d.put, "PUT", `{"enabled":true,"nodeEnabled":false,"nodeNamespace":"dbg"}`, "default").json()
	if saved["source"] != "web" || saved["nodeNamespace"] != "dbg" {
		t.Fatalf("saved %v", saved)
	}
	got := edgeAdminCall(t, e, c, d.reset, "DELETE", "", "default").json()
	if got["source"] != "default" || got["enabled"] != true || got["nodeNamespace"] == "dbg" || got["consoleFields"] != nil {
		t.Fatalf("after the reset %v", got)
	}
	ev := rec.Events()
	if len(ev) != 2 || ev[1].Outcome != audit.Success || ev[1].Detail != "reset to deployment default" {
		t.Fatalf("%+v", ev)
	}
}
