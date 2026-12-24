package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/pulses"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/ws"
)

// stuckAPI creates debug pods that stay Pending, so a node debug session
// stays open until something ends it.
func stuckAPI(t *testing.T) string {
	t.Helper()
	done := make(chan struct{})
	pod := `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"d","namespace":"default","uid":"u1"},"status":{"phase":"Pending"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/pods") && r.URL.Query().Get("watch") == "":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
			}
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods") {
				_, _ = io.WriteString(w, `{"items":[]}`)
				return
			}
			_, _ = io.WriteString(w, pod)
		case r.URL.Query().Get("watch") != "":
			// The wait for the pod sees nothing happen.
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-done:
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(done) })
	return srv.URL
}

// A debug session ends, with why, when its switch is turned off.
func TestSwitchingDebugOffEndsOpenSessions(t *testing.T) {
	on := config.Features{Exec: true, Debug: true}
	off := config.Features{Exec: true}
	for name, tt := range map[string]struct {
		change func(s *Server)
		want   string
	}{
		"the debug feature":     {func(s *Server) { s.FeaturesChanged(on, off) }, "feature-debug is off"},
		"node debug everywhere": {func(s *Server) { s.DebugChanged(config.Debug{NodeEnabled: true}, config.Debug{}) }, "node debug was disabled on this server"},
		"the cluster's debug": {func(s *Server) {
			s.ClusterDebugChanged(clusters.DefaultID, clusters.DebugConfig{Enabled: true}, clusters.DebugConfig{})
		}, "disabled on this cluster"},
		"the cluster's node debug": {func(s *Server) {
			s.ClusterDebugChanged("", clusters.DebugConfig{Enabled: true, NodeEnabled: true}, clusters.DebugConfig{Enabled: true})
		}, "node debug was disabled on this cluster"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnvWith(t, stuckAPI(t), true, &writeAuth{}, func(o *Options) {
				o.Config.Features.Exec, o.Config.Features.Debug = true, true
				o.FeaturesFn = func() config.Features { return o.Config.Features }
				o.DebugFn = func() config.Debug { return config.Debug{Images: config.DefaultDebugImages} }
				o.ClusterDebugFn = func(string) ws.ClusterDebug { return ws.ClusterDebug{Enabled: true, NodeEnabled: true} }
			})
			t.Cleanup(e.s.Close)
			web := httptest.NewServer(e.s.Handler())
			t.Cleanup(web.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, web.URL+"/ws", &websocket.DialOptions{
				Host: "127.0.0.1:8080", HTTPHeader: http.Header{"Origin": {"http://127.0.0.1:8080"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			msg := `{"op":"debug","id":"n1","mode":"node","node":"worker-1","image":"busybox:1.36","profile":"general","cols":80,"rows":24}`
			if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
				t.Fatal(err)
			}
			read := func() (f struct {
				T, Reason, Message string
				Code               int
			}) {
				_, data, err := conn.Read(ctx)
				if err != nil {
					t.Fatalf("read: %v", err)
				}
				if err := json.Unmarshal(data, &f); err != nil {
					t.Fatalf("%s: %v", data, err)
				}
				return f
			}
			if f := read(); f.T != "debugStatus" {
				t.Fatalf("first frame: %+v", f)
			}
			tt.change(e.s)
			for {
				f := read()
				if f.T == "debugStatus" {
					continue
				}
				if f.Code != http.StatusForbidden || !strings.Contains(f.Message, tt.want) {
					t.Fatalf("frame %+v", f)
				}
				return
			}
		})
	}
}

func TestDebugDefaultsFillAnEmptyConfiguration(t *testing.T) {
	s := &Server{debugFn: func() config.Debug { return config.Debug{} }, clusterDebugFn: func(string) ws.ClusterDebug { return ws.ClusterDebug{} }}
	d := s.debugConfig()
	if len(d.Images) != len(config.DefaultDebugImages) || d.NodeNamespace != config.DefaultDebugNodeNamespace || d.PodTTL != config.DefaultDebugPodTTL {
		t.Fatalf("%+v", d)
	}
	if c := s.clusterDebugFor(""); c.NodeNamespace != config.DefaultDebugNodeNamespace {
		t.Fatalf("%+v", c)
	}
}

func TestReadinessAnswerIsReused(t *testing.T) {
	calls := 0
	s := newTestServer(t, nil, "http://127.0.0.1:1")
	s.readyTTL = time.Hour
	s.readyFunc = func(context.Context) error { calls++; return nil }
	for range 2 {
		if !s.ready(context.Background()) || calls != 1 {
			t.Fatalf("%d checks", calls)
		}
	}
}

func TestGatewayTimeoutOfTheAPIServer(t *testing.T) {
	s := newTestServer(t, nil, "http://127.0.0.1:1")
	w := httptest.NewRecorder()
	s.kubeError(w, httptest.NewRequest("GET", "/api/x", nil), &kube.StatusError{Code: 504, Message: "slow"})
	if w.Code != 504 || errorCode(t, w) != "apiserver_timeout" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestRequestVerbAndClusterName(t *testing.T) {
	if v := requestVerb(httptest.NewRequest("PATCH", "/api/object/x", nil)); v != "update" {
		t.Errorf("patch: %s", v)
	}
	if clusterOf(kube.Identity{}) != clusters.DefaultID || clusterOf(kube.Identity{Cluster: "prod"}) != "prod" {
		t.Error("cluster name")
	}
}

func TestPrimaryLabelWithoutClusters(t *testing.T) {
	if l := (&Server{}).primaryLabel(); l != "" {
		t.Errorf("%q", l)
	}
	s := newTestServer(t, nil, "http://127.0.0.1:1")
	s.clusters = clusters.New(nil, nil, clusters.Options{})
	if l := s.primaryLabel(); l != "" {
		t.Errorf("unknown primary: %q", l)
	}
}

func TestManifestUnavailable(t *testing.T) {
	for name, tt := range map[string]struct {
		files  fstest.MapFS
		path   string
		status int
		code   string
	}{
		"no web build":    {nil, "/api/manifest.webmanifest", 404, "not_found"},
		"no manifest":     {fstest.MapFS{"index.html": {Data: []byte("<html><head></head></html>")}}, "/api/manifest.webmanifest", 404, "not_found"},
		"unknown cluster": {fstest.MapFS{"index.html": {Data: []byte("<html><head></head></html>")}}, "/api/manifest.webmanifest?cluster=nope", 404, ""},
	} {
		s := newTestServer(t, tt.files, "http://127.0.0.1:1")
		w := do(s, "GET", tt.path, "127.0.0.1:8080")
		if w.Code != tt.status || (tt.code != "" && errorCode(t, w) != tt.code) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestManifestRenderingKeepsWhatItCannotRewrite(t *testing.T) {
	if manifestAppName("  ") != "k9w" || manifestAppName(" eu ") != "k9w - eu" {
		t.Error("app name")
	}
	if got := renderManifest([]byte("nope"), "", "x", true); string(got) != "nope" {
		t.Errorf("not JSON: %s", got)
	}
	got := renderManifest([]byte(`{"icons":[1,{"src":"./a.png"},{"src":"https://e/x.png"}]}`), "/k", "", true)
	if s := string(got); !strings.Contains(s, `"icons":[1,{"src":"/k/a.png"},{"src":"https://e/x.png"}]`) {
		t.Errorf("icons: %s", s)
	}
}

func TestAlertmanagerIsServedUncached(t *testing.T) {
	e := newEnvWith(t, "http://127.0.0.1:1", true, &writeAuth{}, func(o *Options) {
		o.Alertmanager = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "am") })
	})
	w := e.do("GET", "/alertmanager/api/v2/status", "", false)
	if w.Body.String() != "am" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %q %q", w.Code, w.Body, w.Header().Get("Cache-Control"))
	}
}

func TestTerminalFileRouteRefusals(t *testing.T) {
	auth := &writeAuth{}
	e := newEnvWith(t, "http://127.0.0.1:1", false, auth, nil)
	for _, tt := range []struct {
		method, path, allow string
		status              int
		code                string
	}{
		{"GET", "/api/terminal/s/upload", "POST", 405, "method_not_allowed"},
		{"POST", "/api/terminal/s/download", "GET", 405, "method_not_allowed"},
	} {
		w := e.do(tt.method, tt.path, "", true)
		if w.Code != tt.status || errorCode(t, w) != tt.code || w.Header().Get("Allow") != tt.allow {
			t.Errorf("%s %s: %d %s", tt.method, tt.path, w.Code, w.Body)
		}
	}
	auth.noID = true
	if w := e.do("GET", "/api/terminal/s/download?path=/a", "", true); w.Code != 401 || errorCode(t, w) != "unauthenticated" {
		t.Errorf("anonymous: %d %s", w.Code, w.Body)
	}
}

// A terminal session's identity is re-read from the clusters as they are now.
func TestTerminalSessionIdentityIsResolvedAgain(t *testing.T) {
	e := newEnvWith(t, "http://127.0.0.1:1", false, &writeAuth{}, nil)
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	got, err := e.s.termResolve(nil, id, clusters.DefaultID)
	if err != nil || got.Username != "alice" || got.Cluster != "" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := e.s.termResolve(nil, id, "gone"); err == nil {
		t.Fatal("a cluster that is gone resolves")
	}
}

func TestRefusalWithoutAUserIsRecordedAsUnknown(t *testing.T) {
	sink := &eventSink{}
	s := &Server{events: sink}
	s.noteSecurityTarget(httptest.NewRequest("GET", "/api/x", nil), stats.SecForbidden, "forbidden", "", "192.0.2.1", wanted{verb: "read", inCluster: true})
	if len(sink.evs) != 1 || sink.evs[0].User != events.UnknownUser || sink.evs[0].Cluster != clusters.DefaultID || sink.evs[0].Outcome != "denied" {
		t.Fatalf("%+v", sink.evs)
	}
}

// A request that ended while waiting for its access reviews grants nothing.
func TestPulsesAccessOfAnEndedRequest(t *testing.T) {
	e := newEnvWith(t, "http://127.0.0.1:1", false, &writeAuth{}, nil)
	c, err := e.s.kube.For(kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 20 {
		acc := checkPulsesAccess(ctx, c, "default", nil)
		if acc.usage || acc.kinds != [pulses.NumKinds]bool{} {
			t.Fatalf("%+v", acc)
		}
	}
}

// Without any usage sample the view says why.
func TestRightSizingSaysWhyThereIsNoUsage(t *testing.T) {
	_, url := newRSAPI(t)
	auth := &writeAuth{id: &kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}}
	engine := rightsizing.New(rightsizing.Options{Prometheus: func() rightsizing.Query {
		return func(context.Context, string) ([]rightsizing.Sample, error) { return nil, nil }
	}})
	e := newEnvWith(t, url, false, auth, func(o *Options) { o.RightSizing = engine }, "--rightsizing")
	w := e.do("GET", "/api/rightsizing", "", false)
	var out struct{ Errors []string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	usage, err := engine.Usage(context.Background(), rightsizing.DefaultPeriod)
	if err != nil || usage.Missing == "" || !slices.Contains(out.Errors, usage.Missing) {
		t.Fatalf("missing %q, errors %q", usage.Missing, out.Errors)
	}
}
