package server

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/stats"
)

// Every write leaves its write_start line before the API server is asked, so
// that a process that dies while it waits leaves that line; and both lines have
// the same op.
func TestWriteStart(t *testing.T) {
	for _, tt := range writeRequests {
		e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
		var during []audit.Event
		onWrite(e, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
			during = e.rec.Events()
			next.ServeHTTP(w, r)
		})
		e.request(context.Background(), tt.method, tt.target, tt.body)
		all := e.rec.Events()
		if len(during) != 1 || len(all) != 2 {
			t.Errorf("%s %s: during %+v, after %+v", tt.method, tt.target, during, all)
			continue
		}
		start, end := during[0], all[1]
		op, _, _ := strings.Cut(end.Detail, " ")
		if start.Action != audit.WriteStart || start.Outcome != audit.Started || start.User != "alice" ||
			start.Resource != end.Resource || start.Namespace != end.Namespace || start.Name != end.Name ||
			len(op) != 15 || start.Detail != op+" action="+end.Action.String()+" cluster=default" {
			t.Errorf("%s %s: %+v then %+v", tt.method, tt.target, start, end)
		}
	}
}

// What k9w refuses was never sent; what the cluster refuses was.
func TestWriteStartOfRefusedWrites(t *testing.T) {
	starts := func(e *writeEnv) (n int) {
		for _, ev := range e.rec.Events() {
			if ev.Action == audit.WriteStart {
				n++
			}
		}
		return n
	}
	for _, tt := range writeRequests {
		for name, e := range map[string]*writeEnv{
			"read-only":  newWriteEnv(t, false, &writeAuth{stepUp: true}),
			"no step-up": newWriteEnv(t, false, &writeAuth{}, "--read-only=false"),
		} {
			e.request(context.Background(), tt.method, tt.target, tt.body)
			if len(e.rec.Events()) != 1 || starts(e) != 0 {
				t.Errorf("%s: %s %s: %+v", name, tt.method, tt.target, e.rec.Events())
			}
		}
	}
	e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
	e.request(context.Background(), "DELETE", "/api/object/_/v1/pods/default/forbidden", "")
	if ev := e.rec.Events(); len(ev) != 2 || starts(e) != 1 || ev[1].Outcome != audit.Denied {
		t.Errorf("%+v", ev)
	}
}

func TestFitDetail(t *testing.T) {
	long := strings.Repeat("x", 70)
	got := fitDetail("op=0123456789ab job=" + long + " via=ai left=" + long + "y cluster=" + long)
	if len(got) > maxDetail || got != "op=0123456789ab via=ai cluster="+long && !strings.Contains(got, "op=0123456789ab") {
		t.Errorf("%d %s", len(got), got)
	}
	if !strings.HasPrefix(got, "op=") || !strings.HasSuffix(got, "cluster="+long) {
		t.Error(got)
	}
	if got := fitDetail("cluster=" + strings.Repeat(long, 3)); len(got) != 218 {
		t.Error("what places the line was dropped:", got)
	}
}

func readsEnv(t *testing.T, level audit.ReadLevel) (*writeEnv, *[]string) {
	t.Helper()
	seen := &[]string{}
	api := newWriteAPI(t)
	e := newEnvWith(t, api.srv.URL, false, &writeAuth{stepUp: true}, func(o *Options) {
		o.Reads = audit.NewReads(o.Audit, level, time.Now)
		o.SecurityAt = func(kind, user, _, cluster string, at stats.Target) {
			*seen = append(*seen, strings.TrimSpace(strings.Join([]string{kind, user, cluster, at.Resource, at.Namespace, at.Name}, " ")))
		}
	}, "--read-only=false", "--feature-secret-reveal")
	e.api = api
	return e, seen
}

func TestAuditOfReads(t *testing.T) {
	const cm = "/_/v1/configmaps/default/"
	for _, c := range []struct {
		level  audit.ReadLevel
		target string
		want   []string
	}{
		{audit.ReadsOff, "/api/object" + cm + "cm", nil},
		{audit.ReadsOff, "/api/object" + cm + "forbidden", []string{"object_read denied v1/configmaps default forbidden cluster=default view=yaml"}},
		{audit.ReadsOff, "/api/describe" + cm + "forbidden", []string{"object_read denied v1/configmaps default forbidden cluster=default view=describe"}},
		{audit.ReadsObjects, "/api/object" + cm + "cm", []string{"object_read success v1/configmaps default cm cluster=default view=yaml"}},
		{audit.ReadsObjects, "/api/object" + cm + "gone", nil},
		{audit.ReadsObjects, "/api/namespaces", nil},
		// A reveal has a line of its own, and only that one.
		{audit.ReadsAll, "/api/object/_/v1/secrets/default/db?reveal=true", []string{"secret_reveal success v1/secrets default db cluster=default"}},
	} {
		e, seen := readsEnv(t, c.level)
		w := e.request(context.Background(), "GET", c.target, "")
		if got := actionAudit(e); !slices.Equal(got, c.want) || len(*seen) != 0 {
			t.Errorf("%s %s: %d %q %v, want %q", c.level, c.target, w.Code, got, *seen, c.want)
		}
		if strings.Contains(strings.Join(actionAudit(e), ""), fakeSecretB64) {
			t.Error("a value in the log")
		}
	}
}

// A refusal that counts as a security event says what it was about.
func TestSecurityEventNamesTheObject(t *testing.T) {
	e, seen := readsEnv(t, audit.ReadsOff)
	e.request(context.Background(), "DELETE", "/api/object/_/v1/pods/default/forbidden", "")
	if !slices.Equal(*seen, []string{"forbidden alice  v1/pods default forbidden"}) {
		t.Errorf("%q", *seen)
	}
}

func TestReadViewsAndTargets(t *testing.T) {
	e, _ := readsEnv(t, audit.ReadsAll)
	for _, c := range []struct{ method, target, view, want string }{
		{"GET", "/api/xray/apps/v1/deployments/shop", "xray", "apps/v1/deployments shop "},
		{"GET", "/api/xray/apps/v1/deployments/shop/web", "xray", "apps/v1/deployments shop web"},
		{"GET", "/api/xray/!/v1/deployments/shop", "xray", "xray  "},
		{"GET", "/api/helm/shop/web/manifest", "helm_manifest", "helm.k9w.io/v1/helm shop web"},
		{"GET", "/api/helm/shop/web/values", "", ""},
		{"GET", "/api/traffic/edge?namespace=shop", "traffic", "traffic shop "},
		{"POST", "/api/rightsizing/projection", "rightsizing", "rightsizing  "},
		{"POST", "/api/scale/apps/v1/deployments/shop/web", "", ""},
		{"DELETE", "/api/object/_/v1/pods/shop/web", "", ""},
		{"GET", "/index.html", "", ""},
	} {
		r := httptest.NewRequest(c.method, c.target, nil)
		if v := readView(r); v != c.view {
			t.Errorf("%s %s: view %q, want %q", c.method, c.target, v, c.view)
		} else if v == "" {
			continue
		}
		if w := readTarget(r); w.resource+" "+w.ns+" "+w.name != c.want {
			t.Errorf("%s: %+v, want %q", c.target, w, c.want)
		}
	}
	// The page's own request is marked, and the cluster is named.
	r := httptest.NewRequest("GET", "/api/overview?cluster=prod", nil)
	r.Header.Set(auth.BackgroundHeader, "1")
	e.s.auditRead(r, 200, false)
	if got := actionAudit(e); !slices.Equal(got, []string{"object_read success overview   cluster=prod view=overview background=true"}) {
		t.Errorf("%q", got)
	}
}

// A new route is either a read that is recorded or one that is known not to be.
func TestEveryRouteIsClassified(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	route := regexp.MustCompile(`mux\.Handle(?:Func)?\("/api/([a-z.-]+)`)
	n := 0
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range route.FindAllStringSubmatch(string(b), -1) {
			n++
			if w := m[1]; readViews[w] == "" && !unreadRoutes[w] && w != "helm" {
				t.Errorf("%s: /api/%s is in neither readViews nor unreadRoutes (reads.go)", f.Name(), w)
			}
		}
	}
	if n < 20 {
		t.Fatalf("only %d routes found", n)
	}
}

func TestMeTellsThatReadsAreRecorded(t *testing.T) {
	for level, want := range map[audit.ReadLevel]bool{audit.ReadsOff: false, audit.ReadsObjects: true} {
		e, _ := readsEnv(t, level)
		w := e.request(context.Background(), "GET", "/api/me", "")
		if got := strings.Contains(w.Body.String(), `"auditReads":"objects"`); got != want || strings.Contains(w.Body.String(), "auditReads") != want {
			t.Errorf("%s: %s", level, w.Body)
		}
	}
}

// A server killed while the cluster has not answered leaves the write_start line
// on stdout, and nothing that says how the write ended.
func TestWriteStartSurvivesKill(t *testing.T) {
	if os.Getenv("K9W_TEST_KILL") == "1" {
		api := newWriteAPI(t)
		var log audit.Auditor = audit.New(os.Stdout)
		e := newEnvWith(t, api.srv.URL, false, &writeAuth{stepUp: true}, func(o *Options) { o.Audit = log }, "--read-only=false")
		e.api = api
		onWrite(e, func(http.ResponseWriter, *http.Request, http.Handler) { select {} })
		e.request(context.Background(), "DELETE", "/api/object/_/v1/pods/default/web-0", "")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWriteStartSurvivesKill$")
	cmd.Env = append(os.Environ(), "K9W_TEST_KILL=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	var lines []string
	for sc.Scan() {
		if !strings.HasPrefix(sc.Text(), "{") {
			continue
		}
		lines = append(lines, sc.Text())
		if strings.Contains(sc.Text(), `"action":"write_start"`) {
			_ = cmd.Process.Kill()
		}
	}
	if err := cmd.Wait(); err == nil {
		t.Error("the process was not killed")
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "action=delete") || !strings.Contains(lines[0], `"name":"web-0"`) {
		t.Errorf("%q", lines)
	}
}
