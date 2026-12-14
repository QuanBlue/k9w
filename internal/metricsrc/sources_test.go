package metricsrc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

const token = "tok-SECRET-123"

// promServer is a fake Prometheus (or VictoriaMetrics): it records the paths and
// the Authorization headers, answers vector(1) and counts by metric name.
type promServer struct {
	*httptest.Server
	mu      sync.Mutex
	paths   []string
	auths   []string
	metrics map[string]int // count(<metric>) answers
	// wantAuth, when set, makes any other Authorization a 401.
	wantAuth string
	// noBuildInfo makes the build-info endpoint a 404.
	noBuildInfo bool
}

func newPromServer(t *testing.T) *promServer {
	p := &promServer{metrics: map[string]int{"up": 7, "kubelet_volume_stats_used_bytes": 3, "node_uname_info": 0, "container_memory_working_set_bytes": 40, "kube_pod_container_status_restarts_total": 12}}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.paths = append(p.paths, r.URL.Path)
		p.auths = append(p.auths, r.Header.Get("Authorization"))
		want, noBuild := p.wantAuth, p.noBuildInfo
		p.mu.Unlock()
		if want != "" && r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/api/v1/status/buildinfo"):
			if noBuild {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"status":"success","data":{"version":"2.51.0"}}`))
		case strings.HasSuffix(r.URL.Path, "/api/v1/query"):
			q := r.URL.Query().Get("query")
			val := "1"
			if m, ok := strings.CutPrefix(q, "count("); ok {
				n := p.metrics[strings.TrimSuffix(m, ")")]
				if n == 0 {
					_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
					return
				}
				val = itoa(n)
			}
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"` + val + `"]}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func (p *promServer) set(f func(p *promServer)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

func (p *promServer) requests() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.paths)
}

func (p *promServer) lastPath() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.paths) == 0 {
		return ""
	}
	return p.paths[len(p.paths)-1]
}

func testKey(t *testing.T) []byte {
	k := make([]byte, store.KeySize)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func newSources(t *testing.T, mut ...func(*Options)) (*Sources, *store.MemoryBackend) {
	b := store.NewMemoryBackend()
	o := Options{Backend: b, Key: testKey(t)}
	for _, m := range mut {
		m(&o)
	}
	return New(o), b
}

func str(s string) *string { return &s }

func TestNormalize(t *testing.T) {
	for name, c := range map[string]struct {
		in   Config
		want string // "" valid, else a part of the error
	}{
		"prometheus":      {Config{Kind: KindPrometheus, URL: "http://prom:9090/"}, ""},
		"vm single":       {Config{Kind: KindVMSingle, URL: "http://vm:8428"}, ""},
		"vm cluster":      {Config{Kind: KindVMCluster, URL: "http://vmselect:8481", Tenant: "12:3"}, ""},
		"vm default":      {Config{Kind: KindVMCluster, URL: "http://vmselect:8481"}, ""},
		"no kind":         {Config{URL: "http://p"}, ""},
		"vm select url":   {Config{URL: "http://vmselect:8481/select/12/prometheus"}, ""},
		"bad kind":        {Config{Kind: "thanos", URL: "http://p"}, "kind"},
		"bad filter":      {Config{URL: "http://p", Filter: "cluster=prod"}, "filter"},
		"good filter":     {Config{URL: "http://p", Filter: `cluster="prod"`}, ""},
		"tenant on prom":  {Config{Kind: KindPrometheus, URL: "http://p", Tenant: "1"}, "tenant"},
		"bad tenant":      {Config{Kind: KindVMCluster, URL: "http://p", Tenant: "a/b"}, "tenant"},
		"select in url":   {Config{Kind: KindVMCluster, URL: "http://p/select/0/prometheus"}, "vmselect"},
		"no url":          {Config{Kind: KindPrometheus}, "url"},
		"ftp":             {Config{Kind: KindPrometheus, URL: "ftp://p"}, "scheme"},
		"credentials":     {Config{Kind: KindPrometheus, URL: "http://u:p@h"}, "credentials"},
		"query":           {Config{Kind: KindPrometheus, URL: "http://h?x=1"}, "query"},
		"bad auth":        {Config{Kind: KindPrometheus, URL: "http://h", AuthType: "digest"}, "auth"},
		"basic no user":   {Config{Kind: KindPrometheus, URL: "http://h", AuthType: AuthBasic}, "username"},
		"user without":    {Config{Kind: KindPrometheus, URL: "http://h", Username: "bob"}, "username"},
		"bad CA":          {Config{Kind: KindPrometheus, URL: "https://h", CAPEM: "nope"}, "caPEM"},
		"bad timeout":     {Config{Kind: KindPrometheus, URL: "http://h", Timeout: "5m"}, "timeout"},
		"basic with user": {Config{Kind: KindPrometheus, URL: "http://h", AuthType: AuthBasic, Username: "bob"}, ""},
	} {
		got, err := c.in.normalize()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", name, err, c.want)
		case err == nil && (got.AuthType == "" || got.Timeout == "" || strings.HasSuffix(got.URL, "/")):
			t.Errorf("%s: not normalised %+v", name, got)
		}
	}
	// The VictoriaMetrics cluster path.
	c, _ := Config{Kind: KindVMCluster, URL: "http://vmselect:8481/", Tenant: "12:3"}.normalize()
	if got := c.baseURL(); got != "http://vmselect:8481/select/12:3/prometheus" {
		t.Errorf("%s", got)
	}
	c, _ = Config{Kind: KindVMCluster, URL: "http://vmselect:8481"}.normalize()
	if got := c.baseURL(); got != "http://vmselect:8481/select/0/prometheus" {
		t.Errorf("%s", got)
	}
	c, _ = Config{Kind: KindVMSingle, URL: "http://vm:8428"}.normalize()
	if got := c.baseURL(); got != "http://vm:8428" {
		t.Errorf("%s", got)
	}
	// The certificate check is on unless the admin turns it off.
	if c.InsecureSkipTLSVerify {
		t.Error("insecureSkipTLSVerify defaults to true")
	}
}

func TestPutViewSealed(t *testing.T) {
	ctx := context.Background()
	srv := newPromServer(t)
	s, b := newSources(t)
	cfg := Config{Kind: KindPrometheus, URL: srv.URL, AuthType: AuthBearer}
	// A source with authentication needs its secret the first time.
	if _, err := s.Put(ctx, "prod", PutInput{Config: cfg}, "alice"); !errors.Is(err, ErrSecretRequired) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("%v", err)
	}
	v, err := s.Put(ctx, "prod", PutInput{Config: cfg, Secret: str(token)}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if v.Source != "override" || v.Override == nil || v.Override.Secret != SecretSet || v.Override.By != "alice" || !v.Writable {
		t.Fatalf("%+v", v)
	}
	// Nothing returned or stored in the clear carries the secret.
	out, _ := json.Marshal(v)
	snap, _ := b.Load(ctx)
	for name, blob := range map[string][]byte{"view": out, "store": bytes.Join(valuesOf(snap.Data), []byte("\n"))} {
		if bytes.Contains(blob, []byte(token)) || bytes.Contains(blob, []byte("SECRET")) {
			t.Errorf("the %s carries the secret: %s", name, blob)
		}
	}
	// Saved again without a secret for the same server: kept.
	cfg2 := cfg
	cfg2.Timeout = "20s"
	if v, err = s.Put(ctx, "prod", PutInput{Config: cfg2}, "bob"); err != nil || v.Override.Secret != SecretSet || v.Override.Timeout != "20s" || v.Override.By != "bob" {
		t.Fatalf("%v %+v", err, v)
	}
	// The server changes: the secret is not sent there; a new one is required.
	cfg3 := cfg
	cfg3.URL = srv.URL + "/other"
	if _, err := s.Put(ctx, "prod", PutInput{Config: cfg3}, "bob"); !errors.Is(err, ErrSecretRequired) {
		t.Fatalf("%v", err)
	}
	// So does the authentication type, the CA and the certificate check.
	for _, mut := range []func(*Config){
		func(c *Config) { c.AuthType, c.Username = AuthBasic, "u" },
		func(c *Config) { c.InsecureSkipTLSVerify = true },
	} {
		c := cfg
		mut(&c)
		if _, err := s.Put(ctx, "prod", PutInput{Config: c}, "bob"); !errors.Is(err, ErrSecretRequired) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	// No authentication: no secret, and one typed is refused.
	none := Config{Kind: KindPrometheus, URL: srv.URL}
	if v, err = s.Put(ctx, "prod", PutInput{Config: none}, "bob"); err != nil || v.Override.Secret != "" {
		t.Fatalf("%v %+v", err, v)
	}
	if _, err := s.Put(ctx, "prod", PutInput{Config: none, Secret: str("x")}, "bob"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("%v", err)
	}
	// Bad secrets and bad clusters.
	for _, sec := range []string{"a\x01b", strings.Repeat("x", 600), "caf\xc3\xa9"} {
		if _, err := s.Put(ctx, "prod", PutInput{Config: cfg, Secret: str(sec)}, "bob"); !errors.Is(err, ErrInvalid) {
			t.Errorf("secret %q: %v", sec, err)
		}
	}
	for _, id := range []string{"", "UP", "a/b", strings.Repeat("a", 41)} {
		if _, err := s.Put(ctx, id, PutInput{Config: none}, "bob"); !errors.Is(err, ErrInvalid) {
			t.Errorf("cluster %q: %v", id, err)
		}
	}
	// Clear.
	if err := s.Clear(ctx, "prod"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.View(ctx, "prod"); v.Override != nil || v.Source != "none" {
		t.Errorf("%+v", v)
	}
}

func valuesOf(m map[string][]byte) [][]byte {
	var out [][]byte
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func TestSecretBoundToClusterAndServer(t *testing.T) {
	ctx := context.Background()
	srv := newPromServer(t)
	srv.set(func(p *promServer) { p.wantAuth = "Bearer " + token })
	s, b := newSources(t)
	cfg := Config{Kind: KindPrometheus, URL: srv.URL, AuthType: AuthBearer}
	if _, err := s.Put(ctx, "prod", PutInput{Config: cfg, Secret: str(token)}, "a"); err != nil {
		t.Fatal(err)
	}
	ep := s.Override("prod")
	if ep == nil {
		t.Fatal("no endpoint")
	}
	if _, err := ep.Query(ctx, "vector(1)"); err != nil {
		t.Fatalf("the secret was not sent: %v", err)
	}
	// The record copied to another cluster id does not open there.
	snap, _ := b.Load(ctx)
	data := map[string][]byte{}
	for k, v := range snap.Data {
		data[k] = v
	}
	data[entryOf("staging")] = data[entryOf("prod")]
	if err := b.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	s.forget()
	if s.Override("staging") != nil {
		t.Error("a record copied to another cluster opens")
	}
	if v, _ := s.View(ctx, "staging"); v.Override == nil || v.Override.Problem == "" || v.Override.Secret != SecretNotSet {
		t.Errorf("%+v", v.Override)
	}
	// An edited URL (to collect the token elsewhere) is refused.
	var r record
	_ = json.Unmarshal(data[entryOf("prod")], &r)
	r.Config.URL = "http://attacker.example:9090"
	edited, _ := json.Marshal(r)
	snap, _ = b.Load(ctx)
	data = map[string][]byte{}
	for k, v := range snap.Data {
		data[k] = v
	}
	data[entryOf("prod")] = edited
	_ = b.Save(ctx, snap, data)
	s.forget()
	if s.Override("prod") != nil {
		t.Error("an edited record is used")
	}
	// Another key does not open it.
	s2 := New(Options{Backend: b, Key: testKey(t)})
	if s2.Override("staging") != nil {
		t.Error("opened with another key")
	}
}

func TestPrecedence(t *testing.T) {
	ctx := context.Background()
	def, over := newPromServer(t), newPromServer(t)
	defEP, err := ai.NewPromEndpoint(nil, ai.PromSpec{URL: def.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newSources(t, func(o *Options) {
		o.Default = func() *ai.PromEndpoint { return defEP }
		o.DefaultInfo = func() *DefaultInfo { return &DefaultInfo{URL: def.URL, AuthType: "none"} }
	})
	use := func(cluster string) (string, bool) {
		q, _ := s.Query(cluster)
		if q == nil {
			return "", false
		}
		if _, err := q(ctx, "vector(1)"); err != nil {
			t.Fatal(err)
		}
		return "", true
	}
	// The primary cluster has the deployment's Prometheus; a remote one has none.
	if v, _ := s.View(ctx, "default"); v.Source != "default" || v.Default == nil || v.Override != nil {
		t.Errorf("%+v", v)
	}
	if _, ok := use("default"); !ok || def.lastPath() != "/api/v1/query" {
		t.Errorf("default not used: %q", def.lastPath())
	}
	if _, ok := use("prod"); ok {
		t.Error("a remote cluster uses the default")
	}
	if v, _ := s.View(ctx, "prod"); v.Source != "none" || v.Default != nil {
		t.Errorf("%+v", v)
	}
	// An override on the primary cluster wins.
	if _, err := s.Put(ctx, "default", PutInput{Config: Config{Kind: KindVMCluster, URL: over.URL, Tenant: "5"}}, "a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := use("default"); !ok || over.lastPath() != "/select/5/prometheus/api/v1/query" {
		t.Errorf("override not used: %q", over.lastPath())
	}
	if v, _ := s.View(ctx, "default"); v.Source != "override" || v.Default == nil || v.Override == nil {
		t.Errorf("%+v", v)
	}
	// The scope of the cache changes with the source.
	_, sc1 := s.Query("default")
	_, _ = s.Put(ctx, "default", PutInput{Config: Config{Kind: KindVMSingle, URL: over.URL}}, "a")
	_, sc2 := s.Query("default")
	if sc1 == "" || sc1 == sc2 {
		t.Errorf("scopes %q %q", sc1, sc2)
	}
	// Cleared: the default applies again; a remote cluster's own source works.
	if err := s.Clear(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if _, ok := use("default"); !ok || def.lastPath() == "" {
		t.Error("the default does not apply again")
	}
	if _, err := s.Put(ctx, "prod", PutInput{Config: Config{Kind: KindPrometheus, URL: over.URL}}, "a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := use("prod"); !ok {
		t.Error("a remote cluster's source is not used")
	}
	// The assistant's hook sees overrides only.
	if s.Override("default") != nil || s.Override("prod") == nil {
		t.Error("Override")
	}
}

func TestNoStore(t *testing.T) {
	ctx := context.Background()
	s := New(Options{})
	if s.Writable() {
		t.Error("writable")
	}
	if _, err := s.Put(ctx, "prod", PutInput{Config: Config{Kind: KindPrometheus, URL: "http://h"}}, "a"); !errors.Is(err, ErrNoStore) {
		t.Errorf("%v", err)
	}
	if err := s.Clear(ctx, "prod"); !errors.Is(err, ErrNoStore) {
		t.Errorf("%v", err)
	}
	if _, err := s.PutSettings(ctx, rightsizing.Settings{}); !errors.Is(err, ErrNoStore) {
		t.Errorf("%v", err)
	}
	if v, err := s.View(ctx, "prod"); err != nil || v.Source != "none" || v.Writable {
		t.Errorf("%v %+v", err, v)
	}
	if _, _, ok := s.Effective("prod"); ok {
		t.Error("source from nowhere")
	}
	var nilSources *Sources
	if _, _, ok := nilSources.Effective("default"); ok || nilSources.Override("x") != nil || nilSources.Writable() {
		t.Error("nil sources")
	}
	// Without a key a secret cannot be saved.
	s = New(Options{Backend: store.NewMemoryBackend()})
	if _, err := s.Put(ctx, "prod", PutInput{Config: Config{Kind: KindPrometheus, URL: "http://h", AuthType: AuthBearer}, Secret: str("x")}, "a"); !errors.Is(err, ErrInvalid) {
		t.Errorf("%v", err)
	}
}

func TestTestAction(t *testing.T) {
	ctx := context.Background()
	srv := newPromServer(t)
	srv.set(func(p *promServer) { p.wantAuth = "Bearer " + token })
	s, _ := newSources(t)
	// Nothing configured.
	if _, err := s.Test(ctx, "prod", TestInput{}); !errors.Is(err, ErrNoSource) {
		t.Fatalf("%v", err)
	}
	cfg := Config{Kind: KindPrometheus, URL: srv.URL, AuthType: AuthBearer}
	// An unsaved configuration with a typed secret.
	res, err := s.Test(ctx, "prod", TestInput{Config: &cfg, Secret: token})
	if err != nil || !res.OK || res.Version != "2.51.0" || res.Targets != 7 || !res.Has.Volumes || res.Has.NodeExporter || !res.Has.Containers || !res.Has.KubeState {
		t.Fatalf("%v %+v", err, res)
	}
	// A wrong secret: the server refused it; the answer does not carry it or the URL.
	res, err = s.Test(ctx, "prod", TestInput{Config: &cfg, Secret: "wrong-secret"})
	if err != nil || res.OK || res.Error == "" || strings.Contains(res.Error, "wrong-secret") || strings.Contains(res.Error, srv.URL) {
		t.Fatalf("%v %+v", err, res)
	}
	// No secret typed and none stored: said so, and nothing is sent.
	n := srv.requests()
	res, _ = s.Test(ctx, "prod", TestInput{Config: &cfg})
	if res.OK || !strings.Contains(res.Error, "no secret") || srv.requests() != n {
		t.Fatalf("%+v", res)
	}
	// Saved: tested as stored, and the stored secret serves an unsaved copy of the
	// same server but not a different one.
	if _, err := s.Put(ctx, "prod", PutInput{Config: cfg, Secret: str(token)}, "a"); err != nil {
		t.Fatal(err)
	}
	if res, err = s.Test(ctx, "prod", TestInput{}); err != nil || !res.OK || res.Source != "override" {
		t.Fatalf("%v %+v", err, res)
	}
	if res, _ = s.Test(ctx, "prod", TestInput{Config: &cfg}); !res.OK {
		t.Fatalf("%+v", res)
	}
	n = srv.requests()
	other := cfg
	other.URL = srv.URL + "/elsewhere"
	if res, _ = s.Test(ctx, "prod", TestInput{Config: &other}); res.OK || srv.requests() != n {
		t.Fatalf("the stored secret went to another server: %+v", res)
	}
	// A server without the build-info endpoint falls back to vector(1).
	srv.set(func(p *promServer) { p.noBuildInfo = true })
	if res, _ = s.Test(ctx, "prod", TestInput{}); !res.OK || res.Version != "" {
		t.Fatalf("%+v", res)
	}
	// Invalid requests.
	bad := Config{Kind: "x", URL: "http://h"}
	if _, err := s.Test(ctx, "prod", TestInput{Config: &bad}); !errors.Is(err, ErrInvalid) {
		t.Errorf("%v", err)
	}
	if _, err := s.Test(ctx, "Bad_ID", TestInput{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("%v", err)
	}
	if _, err := s.Test(ctx, "prod", TestInput{Config: &Config{Kind: KindPrometheus, URL: "http://h"}, Secret: "x"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("%v", err)
	}
	// An unreachable server is a result, not an error, and not a long wait.
	dead := Config{Kind: KindPrometheus, URL: "http://127.0.0.1:1", Timeout: "1s"}
	start := time.Now()
	if res, err = s.Test(ctx, "prod", TestInput{Config: &dead}); err != nil || res.OK || res.Error == "" || time.Since(start) > 15*time.Second {
		t.Errorf("%v %+v", err, res)
	}
}

func TestSettings(t *testing.T) {
	ctx := context.Background()
	s, _ := newSources(t)
	if p, err := s.Params(ctx); err != nil || p != rightsizing.DefaultParams() {
		t.Fatalf("%v %+v", err, p)
	}
	h := 30
	if _, err := s.PutSettings(ctx, rightsizing.Settings{HeadroomPercent: &h, HorizonDays: 60}); err != nil {
		t.Fatal(err)
	}
	p, _ := s.Params(ctx)
	if p.Headroom != 0.3 || p.HorizonDays != 60 {
		t.Errorf("%+v", p)
	}
	bad := 500
	if _, err := s.PutSettings(ctx, rightsizing.Settings{HeadroomPercent: &bad}); !errors.Is(err, ErrInvalid) {
		t.Errorf("%v", err)
	}
	// The settings do not disturb the clusters' entries.
	if v, _ := s.View(ctx, "prod"); v.Source != "none" {
		t.Errorf("%+v", v)
	}
}

func TestConcurrentPuts(t *testing.T) {
	ctx := context.Background()
	s, _ := newSources(t)
	var wg sync.WaitGroup
	for i, id := range []string{"a", "b", "c", "d"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Put(ctx, id, PutInput{Config: Config{Kind: KindPrometheus, URL: "http://h" + itoa(i)}}, "x")
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for _, id := range []string{"a", "b", "c", "d"} {
		if v, _ := s.View(ctx, id); v.Override == nil {
			t.Errorf("%s lost", id)
		}
	}
}

func TestTestRejectsCorruptStoredSecret(t *testing.T) {
	ctx := context.Background()
	s, b := newSources(t)
	cfg := Config{Kind: KindPrometheus, URL: "http://prom:9090", AuthType: AuthBearer}
	norm, err := cfg.normalize()
	if err != nil {
		t.Fatal(err)
	}
	fp := norm.fingerprint()
	sealed, err := store.Seal(s.o.Key, aad("prod", fp), []byte("bad\nsecret"))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(record{V: recordVersion, Config: norm, FP: fp, Sealed: sealed})
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Save(ctx, snap, map[string][]byte{entryOf("prod"): raw}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Test(ctx, "prod", TestInput{Config: &cfg}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v, want ErrInvalid", err)
	}
}

func TestAssistantEndpointStatusReportsBrokenSource(t *testing.T) {
	ctx := context.Background()
	s, b := newSources(t)
	// Store a bearer-auth override with no secret: configured, but cannot build.
	cfg := Config{Kind: KindPrometheus, URL: "http://prom:9090", AuthType: AuthBearer}
	norm, err := cfg.normalize()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(record{V: recordVersion, Config: norm, FP: norm.fingerprint()})
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Save(ctx, snap, map[string][]byte{entryOf("prod"): raw}); err != nil {
		t.Fatal(err)
	}
	ep, reason := s.AssistantEndpointStatus("prod")
	if ep != nil || reason == "" {
		t.Fatalf("broken override: ep=%v reason=%q, want nil and non-empty reason", ep, reason)
	}
	// Cached hit returns the same reason.
	if ep2, reason2 := s.AssistantEndpointStatus("prod"); ep2 != nil || reason2 != reason {
		t.Fatalf("cached broken override: ep=%v reason=%q, want nil and %q", ep2, reason2, reason)
	}
	// Unconfigured cluster returns nil and empty reason.
	if ep, reason := s.AssistantEndpointStatus("none"); ep != nil || reason != "" {
		t.Fatalf("unconfigured cluster: ep=%v reason=%q, want nil and empty", ep, reason)
	}
}
