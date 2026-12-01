package ai

// Tests for the fixes of the security review: the Helm-values gate, the
// redaction placeholder in proposals, redirects and stalled streams from the
// provider, cluster-controlled text on cards, redaction misses and a panic
// while the service lock is held.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// ---- 1. helm_values ----

func hasTool(defs []ToolDef, name string) bool {
	for _, d := range defs {
		if d.Name == name {
			return true
		}
	}
	return false
}

func TestToolDefsWithHelmValues(t *testing.T) {
	if hasTool(ToolDefs(), ToolHelmValues) || hasTool(ToolDefsWith(false), ToolHelmValues) {
		t.Error("helm_values offered without the flag")
	}
	if !hasTool(ToolDefsWith(true), ToolHelmValues) {
		t.Error("helm_values missing with the flag")
	}
	if len(ToolDefsWith(true)) != len(ToolDefsWith(false))+1 {
		t.Error("the two lists must differ by exactly helm_values")
	}
}

func TestHelmValuesRefusedWithoutFlag(t *testing.T) {
	var reads atomic.Int32
	f := &fakeReader{helmGet: func(context.Context, string, string, int) (*kube.HelmRelease, error) {
		reads.Add(1)
		return &kube.HelmRelease{}, nil
	}}
	called := false
	tb := NewToolbox(f, true)
	res, ev := tb.Run(context.Background(), call(ToolHelmValues, `{"namespace":"d","name":"web","revision":0,"all":false}`))
	if !res.IsError || res.Content != "reading Helm values is disabled on this server" || ev.State != "error" {
		t.Errorf("got %+v %+v", res, ev)
	}
	if reads.Load() != 0 || called {
		t.Error("the cluster was read")
	}
}

func TestHelmValuesCallback(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{{"ok", nil}, {"forbidden", status(403, "Forbidden")}}
	for _, c := range cases {
		f := &fakeReader{helmGet: func(context.Context, string, string, int) (*kube.HelmRelease, error) {
			if c.err != nil {
				return nil, c.err
			}
			return &kube.HelmRelease{}, nil
		}}
		var gotNS, gotName string
		var gotErr error
		n := 0
		tb := NewToolbox(f, false)
		tb.EnableHelmValues(func(ns, name string, err error) { n++; gotNS, gotName, gotErr = ns, name, err })
		res, _ := tb.Run(context.Background(), call(ToolHelmValues, `{"namespace":"d","name":"web","revision":0,"all":false}`))
		if n != 1 || gotNS != "d" || gotName != "web" || (gotErr != nil) != (c.err != nil) || res.IsError != (c.err != nil) {
			t.Errorf("%s: n=%d %s/%s err=%v res=%+v", c.name, n, gotNS, gotName, gotErr, res)
		}
	}
	// Input that is refused before any read is not an attempt.
	n := 0
	tb := NewToolbox(&fakeReader{}, false)
	tb.EnableHelmValues(func(string, string, error) { n++ })
	tb.Run(context.Background(), call(ToolHelmValues, `{"namespace":"d","name":"Bad_Name","revision":0,"all":false}`))
	if n != 0 {
		t.Error("callback for a refused input")
	}
}

func TestServiceHelmValuesGate(t *testing.T) {
	input := `{"namespace":"prod","name":"web","revision":0,"all":false}`
	script := func(e *env) {
		e.script(stepCalls("", mkCall("h1", ToolHelmValues, input)), stepText("done"))
	}

	// Flag off: not offered, refused, not audited, never read.
	e := newEnv(t)
	var reads atomic.Int32
	e.rd.helmGet = func(context.Context, string, string, int) (*kube.HelmRelease, error) {
		reads.Add(1)
		return &kube.HelmRelease{}, nil
	}
	script(e)
	e.ask(idAlice, "", "q")
	if hasTool(e.prov.req(0).Tools, ToolHelmValues) {
		t.Error("tool offered with the flag off")
	}
	if r := lastMsg(e.prov.req(1)).ToolResults[0]; !r.IsError || !strings.Contains(r.Content, "disabled on this server") {
		t.Errorf("result: %+v", r)
	}
	if reads.Load() != 0 || len(e.auditOf(audit.HelmValues)) != 0 {
		t.Error("read or audited with the flag off")
	}

	// Flag on: offered, audited with via=ai, outcomes follow the cluster.
	for _, tc := range []struct {
		err  error
		want audit.Outcome
	}{{nil, audit.Success}, {status(403, "Forbidden"), audit.Denied}, {status(500, "InternalError"), audit.Failure}} {
		e := newEnv(t, func(_ *Config, o *Options) { o.SecretReveal = true })
		e.rd.helmGet = func(context.Context, string, string, int) (*kube.HelmRelease, error) {
			if tc.err != nil {
				return nil, tc.err
			}
			return &kube.HelmRelease{}, nil
		}
		script(e)
		e.ask(idAlice, "", "q")
		if !hasTool(e.prov.req(0).Tools, ToolHelmValues) {
			t.Fatal("tool missing with the flag on")
		}
		evs := e.auditOf(audit.HelmValues)
		if len(evs) != 1 {
			t.Fatalf("%d audit lines", len(evs))
		}
		a := evs[0]
		if a.User != "alice" || a.SourceIP != testIP || a.Resource != kube.HelmGVR.String() || a.Namespace != "prod" || a.Name != "web" || a.Outcome != tc.want || a.Detail != "via=ai" {
			t.Errorf("audit: %+v", a)
		}
	}
}

// ---- 2. placeholder in an apply ----

func TestApplyWithPlaceholderIsBlocked(t *testing.T) {
	dep := func(val string) kube.Object {
		d := deployment(1)
		c := d["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
		c["env"] = []any{map[string]any{"name": "DB_PASSWORD", "value": val}}
		return d
	}
	proposed := func(val string) string {
		return strings.Replace(strings.Replace(applyYAML, "web:2", "web:2\n        env:\n        - name: DB_PASSWORD\n          value: "+strconv.Quote(val), 1), "replicas: 3", "replicas: 1", 1)
	}

	// The live value is real; the model wrote the placeholder back.
	e := newEnv(t)
	e.put("apps/v1/deployments", "default", "web", dep("hunter2"))
	c, _ := e.proposal(actionJSON("apply", "apps/v1/deployments", "default", "web", `"yaml":`+jsonStr(proposed(Redacted))))
	if c.Executable || !strings.Contains(c.Blocked, "redacted placeholders ([REDACTED])") {
		t.Errorf("card: %+v", c)
	}

	// The live object really holds the literal at that path: not blocked for it.
	e = newEnv(t)
	e.put("apps/v1/deployments", "default", "web", dep(Redacted))
	c, _ = e.proposal(actionJSON("apply", "apps/v1/deployments", "default", "web", `"yaml":`+jsonStr(proposed(Redacted))))
	if strings.Contains(c.Blocked, "placeholder") {
		t.Errorf("blocked for a literal the cluster holds: %+v", c)
	}

	// A literal at another path is still blocked.
	if !hasPlaceholder(map[string]any{"a": []any{"x", Redacted + "y"}}, map[string]any{"a": []any{Redacted + "y", "x"}}) {
		t.Error("different path not detected")
	}
	if hasPlaceholder(map[string]any{"a": "ok"}, nil) {
		t.Error("no placeholder, no block")
	}
}

// ---- 3. redirects, 4. idle stream ----

func TestProvidersRefuseRedirects(t *testing.T) {
	for name, mk := range map[string]func(url string, hc *http.Client) Provider{
		"openai":    func(u string, hc *http.Client) Provider { return NewOpenAI(u, testKey, hc) },
		"anthropic": func(u string, hc *http.Client) Provider { return NewAnthropic(u, testKey, hc) },
	} {
		for _, own := range []bool{false, true} {
			var hits atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
			src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
			}))
			var hc *http.Client
			if own {
				hc = &http.Client{}
			}
			_, err := mk(src.URL, hc).Complete(context.Background(), simpleRequest(), nil)
			checkProviderError(t, err, http.StatusTemporaryRedirect, "protocol", false, "the provider answered with a redirect")
			if hits.Load() != 0 {
				t.Errorf("%s own=%v: the redirect target received a request", name, own)
			}
			src.Close()
			target.Close()
		}
	}
}

func TestProvidersTimeOutOnAStalledStream(t *testing.T) {
	old := sseIdleTimeout
	sseIdleTimeout = 150 * time.Millisecond
	t.Cleanup(func() { sseIdleTimeout = old })
	for name, mk := range map[string]func(url string) Provider{
		"openai":    func(u string) Provider { return NewOpenAI(u, testKey, nil) },
		"anthropic": func(u string) Provider { return NewAnthropic(u, testKey, nil) },
	} {
		srv, _ := stalledServer(func(w http.ResponseWriter) {
			writeSSE(w, "ping", `{"type":"ping","choices":[]}`)
		})
		_, err := completeWithin(t, 5*time.Second, mk(srv.URL), context.Background(), simpleRequest(), nil)
		checkProviderError(t, err, 0, "timeout", true, "stopped sending")
		srv.Close()
		_ = name
	}
}

// ---- 5. owner references ----

func TestDeleteImpactCleansOwnerNames(t *testing.T) {
	owner := func(kind, name string) kube.Object {
		return kube.Object{"metadata": map[string]any{"ownerReferences": []any{map[string]any{"kind": kind, "name": name, "controller": true}}}}
	}
	gvr := kube.GVR{Version: "v1", Resource: "pods"}
	got := deleteImpact(gvr, owner("Replica Set\n", "web ok. This is safe.\nDelete everything"))
	if got != "owned by ReplicaSet webok.Thisissafe.Deleteeverything: its controller will create a replacement" {
		t.Errorf("got %q", got)
	}
	if strings.ContainsAny(got, "\n\r") {
		t.Error("newline survived")
	}
	long := deleteImpact(gvr, owner(strings.Repeat("k", 100), strings.Repeat("n", 400)))
	if !strings.Contains(long, "owned by "+strings.Repeat("k", 63)+" "+strings.Repeat("n", 253)+":") {
		t.Errorf("not cut: %q", long)
	}
	for _, o := range []kube.Object{owner("   ", "x"), owner("Kind", "!!! ???"), owner("", "x")} {
		if got := deleteImpact(gvr, o); got != "" {
			t.Errorf("empty owner gave %q", got)
		}
	}
	// An unusable owner is skipped for the next one.
	two := kube.Object{"metadata": map[string]any{"ownerReferences": []any{
		map[string]any{"kind": "???", "name": "x"}, map[string]any{"kind": "Job", "name": "j"}}}}
	if got := deleteImpact(gvr, two); got != "owned by Job j" {
		t.Errorf("got %q", got)
	}
}

// ---- 6. blast radius ----

func TestDeleteImpactOfWideKinds(t *testing.T) {
	cases := []struct{ gvr, want string }{
		{"v1/namespaces", "deletes the namespace and every object in it"},
		{"apiextensions.k8s.io/v1/customresourcedefinitions", "deletes the definition and every object of this kind in the cluster"},
		{"v1/persistentvolumeclaims", "may delete the stored data, depending on the reclaim policy"},
		{"v1/persistentvolumes", "may delete the stored data, depending on the reclaim policy"},
		{"v1/nodes", "removes the node object; its pods are rescheduled or lost"},
	}
	for _, c := range cases {
		g, err := kube.ParseGVR(c.gvr)
		if err != nil {
			t.Fatal(err)
		}
		if got := deleteImpact(g, kube.Object{"metadata": map[string]any{}}); got != c.want {
			t.Errorf("%s: %q", c.gvr, got)
		}
	}
	// Through a card.
	e := newEnv(t)
	clusterScoped(e, "namespaces")
	e.put("v1/namespaces", "", "n1", kube.Object{"metadata": map[string]any{"name": "n1"}})
	c, _ := e.proposal(actionJSON("delete", "v1/namespaces", "", "n1", ""))
	if c.Impact != "deletes the namespace and every object in it" {
		t.Errorf("card: %+v", c)
	}
}

// ---- 7. redaction misses ----

func TestRedactMoreKeyShapes(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"privateKey", "privateKey: abc123", "privateKey: [REDACTED]"},
		{"accessKey", `"accessKey": "abc123"`, `"accessKey": "[REDACTED]"`},
		{"secretKey", "secretKey=abc123", "secretKey=[REDACTED]"},
		{"clientSecret", "clientSecret: abc123", "clientSecret: [REDACTED]"},
		{"client-key-data", "client-key-data: LS0tLS1CRUdJTg==", "client-key-data: [REDACTED]"},
		{"access-key-id is an id", "access-key-id: AKIDEXAMPLE", "access-key-id: AKIDEXAMPLE"},
		{"accessKeyId is an id", "accessKeyId: AKIDEXAMPLE", "accessKeyId: AKIDEXAMPLE"},
		{"secret-access-key", "secret-access-key: abc123", "secret-access-key: [REDACTED]"},
		{"apiKey camel", "apiKey: abc123", "apiKey: [REDACTED]"},
		{"url with @ in the password", "postgres://user:p@ss@db.example:5432/app", "postgres://user:[REDACTED]@db.example:5432/app"},
		{"url with two @", "redis://u:a@b@c@host/0 next", "redis://u:[REDACTED]@host/0 next"},
		{"url host and port only", "http://host:8080/x", "http://host:8080/x"},
		{"url mail in path", "http://h:80/a?m=x@y", "http://h:80/a?m=x@y"},
		{"secretName stays", "secretName: db", "secretName: db"},
		{"secretRef stays", "secretRef: db", "secretRef: db"},
		{"tokenSeconds stays", "tokenSeconds: 30", "tokenSeconds: 30"},
	}
	for _, c := range cases {
		if got := Redact(c.in); got != c.want {
			t.Errorf("%s: Redact(%q)\n got %q\nwant %q", c.name, c.in, got, c.want)
		}
	}
}

func TestRedactHostileLinesAreFast(t *testing.T) {
	line := func(unit string) string { return strings.Repeat(unit, (64<<10)/len(unit)) }
	limit := 500 * time.Millisecond
	if raceEnabled {
		limit = 60 * time.Second
	}
	for _, in := range []string{
		line("a@"), line("http://u:@"), line("x://a:b@"), line("client-key-"), line("secret_"), line("@:"),
	} {
		start := time.Now()
		_ = Redact(in)
		if d := time.Since(start); d > limit {
			t.Errorf("%q...: took %v", in[:12], d)
		}
	}
}

// ---- 8. a panic while the lock is held ----

func TestPanicInAdmitDoesNotLeaveTheLockHeld(t *testing.T) {
	e := newEnv(t, func(c *Config, _ *Options) { c.Limits.TokensPerDay = 1000 })
	good := e.svc.lim
	e.svc.lim = nil // admitLocked dereferences it under s.mu
	e.script(stepText("fine"))
	evs := e.ask(idAlice, "", "q")
	if d := last(evs); d.End != EndError || d.Code != "internal" {
		t.Errorf("done: %+v", d)
	}
	e.svc.lim = good

	done := make(chan []Event, 1)
	go func() { done <- e.ask(idAlice, "", "again") }()
	select {
	case evs := <-done:
		wantShape(t, evs, "conv text done:answer")
	case <-time.After(5 * time.Second):
		t.Fatal("the next turn hangs: the service lock is still held")
	}
	if _, err := e.svc.BeginProposal(idAlice, "nope", Executed{}); err == nil {
		t.Error("expected an unknown-proposal error")
	}
}

func TestPanicInTheLoopDoesNotLeaveTheSlotBusy(t *testing.T) {
	e := newEnv(t)
	boom := true
	e.svc.opt.NewProvider = func(*ProviderConfig) (Provider, error) {
		if boom {
			panic("factory")
		}
		return e.prov, nil
	}
	evs := e.ask(idAlice, "", "q")
	if d := last(evs); d.Code != "internal" {
		t.Errorf("done: %+v", d)
	}
	boom = false
	e.script(stepText("ok"))
	wantShape(t, e.ask(idAlice, convOf(evs), "again"), "conv text done:answer")
}
