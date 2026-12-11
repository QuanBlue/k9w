package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/rightsizing"
)

const rsDeploy = `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"NS"},
 "spec":{"replicas":2,"template":{"spec":{"containers":[{"name":"app","image":"x","resources":{"requests":{"cpu":"1","memory":"1Gi"}}}]}}}}`

type rsAPI struct {
	mu      sync.Mutex
	patches []string
	asked   []string
}

// newRSAPI is an API server with deployments in default and k9w; a patch of
// the namespace "locked" is refused, as RBAC refuses a viewer.
func newRSAPI(t *testing.T) (*rsAPI, string) {
	a := &rsAPI{}
	write := newWriteAPI(t) // for discovery
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api" || r.URL.Path == "/apis" {
			resp, err := http.Get(write.srv.URL + r.URL.Path)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			_, _ = io.Copy(w, resp.Body)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.asked = append(a.asked, r.Method+" "+r.URL.Path)
		obj := func(ns string) string { return strings.Replace(rsDeploy, "NS", ns, 1) }
		switch {
		case r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/locked/"):
			w.WriteHeader(403)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"deployments.apps \"web\" is forbidden: User cannot patch resource"}`)
		case r.Method == http.MethodPatch:
			b, _ := io.ReadAll(r.Body)
			a.patches = append(a.patches, r.Header.Get("Content-Type")+" "+string(b))
			io.WriteString(w, `{"kind":"Deployment"}`)
		case r.URL.Path == "/apis/apps/v1/deployments":
			io.WriteString(w, `{"items":[`+obj("default")+`,`+obj("k9w")+`]}`)
		case strings.HasSuffix(r.URL.Path, "/statefulsets"):
			w.WriteHeader(403)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"statefulsets is forbidden"}`)
		case strings.HasSuffix(r.URL.Path, "/daemonsets"):
			io.WriteString(w, `{"items":[]}`)
		case strings.HasSuffix(r.URL.Path, "/deployments/web"):
			io.WriteString(w, obj(strings.Split(r.URL.Path, "/")[5]))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return a, srv.URL
}

func rsEngine() *rightsizing.Engine {
	return rightsizing.New(rightsizing.Options{Prometheus: func() rightsizing.Query {
		return func(_ context.Context, expr string) ([]rightsizing.Sample, error) {
			v := 100.0 * (1 << 20)
			switch {
			case strings.HasPrefix(expr, "count_over_time"):
				v = 12 * 48
			case strings.Contains(expr, "cpu_usage"):
				v = 0.1
			}
			var out []rightsizing.Sample
			for _, ns := range []string{"default", "k9w"} {
				out = append(out, rightsizing.Sample{Labels: map[string]string{"namespace": ns, "workload": "web", "container": "app"}, Value: v})
			}
			return out, nil
		}
	}})
}

func rsEnv(t *testing.T, groups []string, flags ...string) (*writeEnv, *rsAPI) {
	api, url := newRSAPI(t)
	auth := &writeAuth{stepUp: true, id: &kube.Identity{Username: "alice", Groups: groups}}
	e := newEnvWith(t, url, false, auth, func(o *Options) { o.RightSizing = rsEngine() },
		append([]string{"--rightsizing", "--protected-namespaces=k9w"}, flags...)...)
	return e, api
}

const rsBody = `{"containers":[{"name":"app","requests":{"cpu":"115m","memory":"120Mi"}}]}`

func TestRightSizingReport(t *testing.T) {
	e, _ := rsEnv(t, []string{"k9w:viewer"})
	w := e.do("GET", "/api/rightsizing", "", false)
	var rep rightSizingReport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rep) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// The protected namespace is not listed; a kind that may not be listed is named.
	if len(rep.Rows) != 1 || rep.Rows[0].Namespace != "default" || rep.Source != "prometheus" || !rep.Supported {
		t.Fatalf("%s", w.Body)
	}
	if r := rep.Rows[0]; r.Status != "over" || r.Suggested.CPUReq != 120 || r.CPUSave != 880 {
		t.Fatalf("%+v", r)
	}
	if len(rep.Errors) != 1 || !strings.HasPrefix(rep.Errors[0], "statefulsets: ") {
		t.Fatalf("errors %q", rep.Errors)
	}
	if w := e.do("GET", "/api/rightsizing?namespace=k9w", "", false); w.Code != 403 || errorCode(t, w) != "namespace_protected" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/api/rightsizing?namespace=No_t", "", false); w.Code != 400 {
		t.Fatalf("%d", w.Code)
	}
	off, _ := rsEnv(t, []string{"k9w:viewer"}, "--rightsizing=false")
	if w := off.do("GET", "/api/rightsizing", "", false); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestRightSizeApply(t *testing.T) {
	e, api := rsEnv(t, []string{"k9w:editor"}, "--read-only=false")
	w := e.do("POST", "/api/rightsize/apps/v1/deployments/default/web", rsBody, true)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	want := `application/json-patch+json [{"op":"test","path":"/spec/template/spec/containers/0/name","value":"app"},{"op":"add","path":"/spec/template/spec/containers/0/resources","value":{"requests":{"cpu":"115m","memory":"120Mi"}}}]`
	if len(api.patches) != 1 || api.patches[0] != want {
		t.Fatalf("patches %q", api.patches)
	}
	if got := actionAudit(e); len(got) != 1 || !strings.HasPrefix(got[0], "set_resources success apps/v1/deployments default web resources=app,requests.cpu=115m,requests.memory=120Mi") {
		t.Fatalf("audit %q", got)
	}
	for name, c := range map[string]struct {
		path, body, code string
		status           int
	}{
		"viewer (RBAC refuses the patch)": {"apps/v1/deployments/locked/web", rsBody, "forbidden", 403},
		"protected namespace":             {"apps/v1/deployments/k9w/web", rsBody, "namespace_protected", 403},
		"not a workload":                  {"_/v1/configmaps/default/cm", rsBody, "not_supported", 400},
		"unknown container":               {"apps/v1/deployments/default/web", `{"containers":[{"name":"x","requests":{"cpu":"1"}}]}`, "unknown_container", 400},
		"bad quantity":                    {"apps/v1/deployments/default/web", `{"containers":[{"name":"app","requests":{"cpu":"-1"}}]}`, "bad_request", 400},
		"other resource":                  {"apps/v1/deployments/default/web", `{"containers":[{"name":"app","limits":{"nvidia.com/gpu":"1"}}]}`, "bad_request", 400},
		"nothing":                         {"apps/v1/deployments/default/web", `{"containers":[{"name":"app"}]}`, "bad_request", 400},
	} {
		w := e.do("POST", "/api/rightsize/"+c.path, c.body, true)
		if w.Code != c.status || errorCode(t, w) != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if len(api.patches) != 1 {
		t.Fatalf("a refused apply wrote: %q", api.patches)
	}
	for _, call := range api.asked {
		if strings.Contains(call, "/namespaces/k9w/") {
			t.Errorf("the protected namespace was asked: %s", call)
		}
	}
	// The feature off refuses the apply too.
	off, offAPI := rsEnv(t, []string{"k9w:editor"}, "--read-only=false", "--rightsizing=false")
	if w := off.do("POST", "/api/rightsize/apps/v1/deployments/default/web", rsBody, true); w.Code != 403 || errorCode(t, w) != "feature_disabled" || len(offAPI.patches) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestRightSizingPeriod(t *testing.T) {
	e, _ := rsEnv(t, []string{"k9w:viewer"})
	get := func(q string) rightSizingReport {
		t.Helper()
		w := e.do("GET", "/api/rightsizing"+q, "", false)
		var rep rightSizingReport
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rep) != nil {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body)
		}
		return rep
	}
	// 7d by default; a Prometheus offers every period.
	if rep := get(""); rep.Period != "7d" || len(rep.Periods) != 5 || rep.CoveredHours != 48 {
		t.Fatalf("%+v", rep)
	}
	if rep := get("?period=180d"); rep.Period != "180d" || len(rep.Rows) != 1 {
		t.Fatalf("%+v", rep)
	}
	for _, bad := range []string{"?period=2d", "?period=7", "?period=7d%3B", "?period=1D"} {
		if w := e.do("GET", "/api/rightsizing"+bad, "", false); w.Code != 400 || errorCode(t, w) != "bad_request" {
			t.Fatalf("%s: %d %s", bad, w.Code, w.Body)
		}
	}

	// Without a Prometheus the long periods are refused.
	auth := &writeAuth{stepUp: true, id: &kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}}
	_, url := newRSAPI(t)
	oe := newEnvWith(t, url, false, auth, func(o *Options) { o.RightSizing = rightsizing.New(rightsizing.Options{}) }, "--rightsizing")
	for _, p := range []string{"90d", "180d"} {
		if w := oe.do("GET", "/api/rightsizing?period="+p, "", false); w.Code != 400 || !strings.Contains(w.Body.String(), "Prometheus") {
			t.Fatalf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	w := oe.do("GET", "/api/rightsizing?period=30d", "", false)
	var rep rightSizingReport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rep) != nil || rep.Period != "30d" || len(rep.Periods) != 3 || rep.Source != "metrics-server" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The admin console's switch decides over the deployment's default, at runtime:
// off, the routes, the apply and the feature flag of /api/me all say so.
func TestRightSizingSwitch(t *testing.T) {
	var on atomic.Bool
	on.Store(true)
	api, url := newRSAPI(t)
	_ = api
	auth := &writeAuth{stepUp: true, id: &kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}}
	e := newEnvWith(t, url, false, auth, func(o *Options) { o.RightSizing, o.RightSizingOn = rsEngine(), on.Load }, "--read-only=false", "--rightsizing=false", "--protected-namespaces=k9w")
	me := func() string { return e.do("GET", "/api/me", "", false).Body.String() }
	if w := e.do("GET", "/api/rightsizing", "", false); w.Code != 200 || !strings.Contains(me(), `"rightsizing":true`) {
		t.Fatalf("on: %d %s", w.Code, me())
	}
	on.Store(false)
	for _, p := range []string{"/api/rightsizing", "/api/rightsizing/report"} {
		if w := e.do("GET", p, "", false); w.Code != 403 || errorCode(t, w) != "feature_disabled" || !strings.Contains(w.Body.String(), "right-sizing is off") {
			t.Errorf("%s off: %d %s", p, w.Code, w.Body)
		}
	}
	if w := e.do("POST", "/api/rightsizing/projection", `{}`, true); w.Code != 403 {
		t.Errorf("projection off: %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/api/rightsize/apps/v1/deployments/default/web", rsBody, true); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
		t.Errorf("apply off: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(me(), `"rightsizing":false`) {
		t.Errorf("me: %s", me())
	}
	on.Store(true)
	if w := e.do("GET", "/api/rightsizing", "", false); w.Code != 200 {
		t.Errorf("on again: %d %s", w.Code, w.Body)
	}
}

func TestRightSizingClusterSwitchAndFeaturesChanged(t *testing.T) {
	_, url := newRSAPI(t)
	auth := &writeAuth{stepUp: true, id: &kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}}
	var feat config.Features
	feat.AI = true
	feat.Exec = true
	e := newEnvWith(t, url, false, auth, func(o *Options) {
		o.RightSizing = rsEngine()
		o.RightSizingClusterOn = func(c string) bool { return c == "default" }
		o.FeaturesFn = func() config.Features { return feat }
	}, "--read-only=false", "--rightsizing=false", "--protected-namespaces=k9w")
	if !e.s.sizingOnFor("") || !e.s.sizingOnFor("default") || e.s.sizingOnFor("prod") {
		t.Fatalf("sizingOnFor mismatch: empty=%v default=%v prod=%v", e.s.sizingOnFor(""), e.s.sizingOnFor("default"), e.s.sizingOnFor("prod"))
	}
	if !e.s.ws.AIEnabledFn() {
		t.Fatal("AIEnabledFn expected true")
	}
	e.s.FeaturesChanged(config.Features{Exec: true}, config.Features{Exec: false})
}
