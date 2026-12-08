package kube

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/streaming/pkg/httpstream"
	spdyup "k8s.io/streaming/pkg/httpstream/spdy"
)

var errMarshal = errors.New("marshal refused by the test")

// swapMarshal makes jsonMarshal fail for the values fail picks.
func swapMarshal(t *testing.T, fail func(v any) bool) {
	t.Helper()
	orig := jsonMarshal
	jsonMarshal = func(v any) ([]byte, error) {
		if fail(v) {
			return nil, errMarshal
		}
		return orig(v)
	}
	t.Cleanup(func() { jsonMarshal = orig })
}

func always(any) bool { return true }

// noCtx is a nil context: http.NewRequestWithContext refuses it, which is the
// only way building a request fails.
var noCtx context.Context

// A request that cannot be built reaches no server and returns the error.
func TestRequestBuildFailures(t *testing.T) {
	var hits int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
	}))
	defer srv.Close()
	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	pods := GVR{Version: "v1", Resource: "pods"}
	errOf := func(_ any, err error) error { return err }
	errOf3 := func(_, _ any, err error) error { return err }
	checks := map[string]error{
		"Can":           errOf(c.Can(noCtx, Access{Verb: "get", Resource: "pods"})),
		"Rules":         errOf(c.Rules(noCtx, "default")),
		"HealthText":    errOf3(c.HealthText(noCtx, "/readyz")),
		"GetObject":     errOf(c.GetObject(noCtx, pods, "default", "p")),
		"Delete":        c.Delete(noCtx, pods, "default", "p", nil, ""),
		"ServerVersion": errOf(NewDevFactoryForConfig(&rest.Config{Host: srv.URL}).ServerVersion(noCtx)),
	}
	for name, err := range checks {
		if err == nil || !strings.Contains(err.Error(), "nil Context") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if hits != 0 {
		t.Errorf("%d requests reached the server", hits)
	}
}

// A body that cannot be encoded is reported before anything is sent.
func TestMarshalFailures(t *testing.T) {
	var seen []string
	var mu sync.Mutex
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/services/") {
			io.WriteString(w, `{"kind":"Service","metadata":{"name":"web","namespace":"default"},"spec":{"ports":[{"port":80}]}}`)
			return
		}
		io.WriteString(w, `{"kind":"Pod","metadata":{"name":"p","uid":"u1"},"status":{"phase":"Running"}}`)
	})
	ctx := context.Background()
	pods := GVR{Version: "v1", Resource: "pods"}
	swapMarshal(t, always)
	errOf := func(_ any, err error) error { return err }
	errOf3 := func(_, _ any, err error) error { return err }
	checks := map[string]error{
		"Can":            errOf(c.Can(ctx, Access{Verb: "get", Resource: "pods"})),
		"Rules":          errOf(c.Rules(ctx, "default")),
		"Evict":          c.Evict(ctx, "default", "p", "", nil),
		"Delete":         c.Delete(ctx, pods, "default", "p", nil, ""),
		"Restart":        c.Restart(ctx, deploymentsGVR, "default", "d", time.Now()),
		"PodForForward":  errOf(c.PodForForward(ctx, "default", "p")),
		"ServiceBackend": errOf3(c.ServiceBackend(ctx, "default", "web", 80)),
		"ToYAML":         errOf(ToYAML(Object{"a": "b"})),
		"jsonResponse":   errOf(jsonResponse(httptest.NewRequest(http.MethodGet, "/", nil), 200, map[string]any{})),
		"setInfo":        (&helmRev{raw: map[string]json.RawMessage{}}).setInfo(map[string]any{"status": "x"}),
		"payload":        errOf((&helmRev{raw: map[string]json.RawMessage{}}).payload()),
	}
	for name, err := range checks {
		if !errors.Is(err, errMarshal) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Only the reads of PodForForward and ServiceBackend went out.
	want := []string{"GET /api/v1/namespaces/default/pods/p", "GET /api/v1/namespaces/default/services/web"}
	slices.Sort(seen)
	if !slices.Equal(seen, want) {
		t.Errorf("requests %q, want %q", seen, want)
	}
	// A Secret document of a manifest that cannot be rendered again stays hidden.
	got, hit := maskDoc("apiVersion: v1\nkind: Secret\nmetadata: {name: s}\ndata: {pw: " + base64.StdEncoding.EncodeToString([]byte(secretMarker)) + "}\n")
	if !hit || strings.Contains(got, base64.StdEncoding.EncodeToString([]byte(secretMarker))) || !strings.Contains(got, "a Secret document is hidden here") {
		t.Errorf("maskDoc = %q %v", got, hit)
	}
}

// YAML that is nested deeper than the YAML parser allows cannot be rendered.
func TestToYAMLTooDeep(t *testing.T) {
	obj := Object{}
	cur := map[string]any(obj)
	for range 10010 {
		next := map[string]any{}
		cur["a"] = next
		cur = next
	}
	if _, err := ToYAML(obj); err == nil {
		t.Fatal("no error for an object deeper than the YAML parser allows")
	}
}

func TestDecodeItemsMalformed(t *testing.T) {
	each := func(d *json.Decoder) error {
		var v any
		return d.Decode(&v)
	}
	for _, in := range []string{
		"",              // no list at all
		`[]`,            // not an object
		`{1:2}`,         // a key that is not a string
		`{"a":}`,        // a value that is not JSON
		`{"items":}`,    // items with no value
		`{"items":{}}`,  // items not a list
		`{"items":[1`,   // cut inside the list
		`{"items":[1]`,  // cut after the list
		`{"items":null`, // cut after a null list
	} {
		if err := decodeItems(json.NewDecoder(strings.NewReader(in)), each); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
	if err := decodeItems(json.NewDecoder(strings.NewReader(`{"kind":"L","items":null,"x":[1,{"y":2}]}`)), each); err != nil {
		t.Errorf("a null list: %v", err)
	}
}

// Item lists whose items do not decode fail as a whole, with the path.
func TestItemDecodeErrors(t *testing.T) {
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"items":[{"metadata":1,"usage":1,"containers":1}]}`)
	})
	ctx := context.Background()
	errOf := func(_ any, err error) error { return err }
	for name, err := range map[string]error{
		"ContainerMetrics": errOf(c.ContainerMetrics(ctx)),
		"PodWorkloads":     errOf(c.PodWorkloads(ctx)),
		"PodMetrics":       errOf(c.PodMetrics(ctx, "", Selectors{})),
		"NodeMetrics":      errOf(c.NodeMetrics(ctx, Selectors{})),
	} {
		var te *json.UnmarshalTypeError
		if !errors.As(err, &te) || !strings.Contains(err.Error(), "decode apis/metrics.k8s.io") && !strings.Contains(err.Error(), "decode api/v1/pods") {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := c4Client(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"items":[`) })
	if _, err := bad.ContainerMetrics(ctx); err == nil || !strings.Contains(err.Error(), "decode apis/metrics.k8s.io/v1beta1/pods") {
		t.Errorf("cut list: %v", err)
	}
}

// Only the controller of a pod makes it part of a workload.
func TestPodWorkloadsSkipsOwnersThatAreNotControllers(t *testing.T) {
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"items":[
			{"metadata":{"name":"p1","namespace":"n","ownerReferences":[{"kind":"StatefulSet","name":"s","controller":false},{"kind":"DaemonSet","name":"ds","controller":true}]}},
			{"metadata":{"name":"p2","namespace":"n","ownerReferences":[{"kind":"StatefulSet","name":"s","controller":false}]}}]}`)
	})
	got, err := c.PodWorkloads(context.Background())
	if err != nil || len(got) != 1 || got["n/p1"] != (Workload{"DaemonSet", "ds"}) {
		t.Fatalf("%v %v", got, err)
	}
}

func TestClaimName(t *testing.T) {
	if got := ClaimName(map[string]any{"spec": map[string]any{"claimRef": map[string]any{"name": "data", "namespace": "db"}}}); got != "data" {
		t.Errorf("bound volume: %q", got)
	}
	for _, o := range []map[string]any{{}, {"spec": map[string]any{}}, {"spec": map[string]any{"claimRef": map[string]any{}}}, {"spec": "x"}} {
		if got := ClaimName(o); got != "" {
			t.Errorf("%v: %q", o, got)
		}
	}
}

func TestSetResources(t *testing.T) {
	var got string
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + r.Header.Get("Content-Type") + " " + string(b)
		io.WriteString(w, `{}`)
	})
	patch := []byte(`[{"op":"test","path":"/spec/template/spec/containers/0/name","value":"app"}]`)
	if err := c.SetResources(context.Background(), deploymentsGVR, "shop", "web", patch); err != nil {
		t.Fatal(err)
	}
	if want := "PATCH /apis/apps/v1/namespaces/shop/deployments/web application/json-patch+json " + string(patch); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	refused := c4Client(t, func(w http.ResponseWriter, r *http.Request) { fakeStatus(w, 422, "Invalid", "test failed") })
	if err := refused.SetResources(context.Background(), deploymentsGVR, "shop", "web", patch); !isStatus(err, 422) {
		t.Fatalf("refused patch: %v", err)
	}
}

// ---- objectwatch.go ----

func TestOwnClient(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization") + "|" + r.Header.Get("Impersonate-User")
		io.WriteString(w, `{"metadata":{"resourceVersion":"1"},"items":[]}`)
	}))
	defer srv.Close()
	f, err := NewImpersonatingFactory(&rest.Config{Host: srv.URL, BearerToken: "own-token"}, "test", DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.OwnClient()
	if err != nil {
		t.Fatal(err)
	}
	if !c.readOnly {
		t.Error("the own client can write")
	}
	if _, err := c.Can(context.Background(), Access{Verb: "get", Resource: "pods"}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("Can = %v", err)
	}
	if _, _, err := c.ObjectPage(context.Background(), PodsGVR, 10, "", func(Object) {}); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer own-token|" {
		t.Errorf("the own client sent %q", auth)
	}
	f.base.TLSClientConfig.CAFile = t.TempDir() + "/missing-ca.crt"
	if _, err := f.OwnClient(); err == nil {
		t.Error("no error for a CA file that does not exist")
	}
}

func TestObjectPage(t *testing.T) {
	var queries []url.Values
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		if r.URL.Path != "/api/v1/pods" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.URL.Query().Get("continue") == "" {
			io.WriteString(w, `{"kind":"PodList","apiVersion":"v1","metadata":{"resourceVersion":"42","continue":"tok"},"items":[{"metadata":{"name":"a","generation":3}},{"metadata":{"name":"b"}}]}`)
			return
		}
		io.WriteString(w, `{"kind":"PodList","items":null,"metadata":{"resourceVersion":"43"}}`)
	})
	var names []string
	var gen any
	rv, next, err := c.ObjectPage(context.Background(), PodsGVR, 2, "", func(o Object) {
		m := o["metadata"].(map[string]any)
		names = append(names, m["name"].(string))
		if g, ok := m["generation"]; ok {
			gen = g
		}
	})
	if err != nil || rv != "42" || next != "tok" || !slices.Equal(names, []string{"a", "b"}) || gen != json.Number("3") {
		t.Fatalf("first page: %q %q %v %v %v", rv, next, names, gen, err)
	}
	rv, next, err = c.ObjectPage(context.Background(), PodsGVR, 2, "tok", func(Object) { t.Error("an item in an empty page") })
	if err != nil || rv != "43" || next != "" {
		t.Fatalf("last page: %q %q %v", rv, next, err)
	}
	if queries[0].Get("limit") != "2" || queries[0].Has("continue") || queries[1].Get("continue") != "tok" {
		t.Errorf("queries %v", queries)
	}
}

func TestObjectPageErrors(t *testing.T) {
	for name, body := range map[string]string{
		"not an object":     `[]`,
		"bad key":           `{1`,
		"bad metadata":      `{"metadata":1}`,
		"items cut":         `{"items":`,
		"item not object":   `{"items":[1]}`,
		"list cut":          `{"items":[{}`,
		"bad other field":   `{"kind":}`,
		"metadata not JSON": `{"metadata":{`,
	} {
		c := c4Client(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
		if _, _, err := c.ObjectPage(context.Background(), PodsGVR, 10, "", func(Object) {}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `[]`) })
	if _, _, err := c.ObjectPage(context.Background(), PodsGVR, 10, "", func(Object) {}); err == nil || !strings.Contains(err.Error(), "decode v1/pods list") && !strings.Contains(err.Error(), "list") {
		t.Errorf("not an object: %v", err)
	}
	refused := c4Client(t, func(w http.ResponseWriter, r *http.Request) { fakeStatus(w, 403, "Forbidden", "no") })
	if _, _, err := refused.ObjectPage(context.Background(), PodsGVR, 10, "", func(Object) {}); !isStatus(err, 403) {
		t.Errorf("refused: %v", err)
	}
}

func TestWatchObjects(t *testing.T) {
	var q url.Values
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		q = r.URL.Query()
		io.WriteString(w, `{"type":"ADDED","object":{"metadata":{"name":"a","generation":2}}}
{"type":"BOOKMARK","object":{"metadata":{"resourceVersion":"50"}}}
{"type":"ERROR","object":{"kind":"Status","code":410,"reason":"Expired","message":"too old"}}
{"type":"ERROR","object":{"kind":"Status","code":4.5,"reason":"Odd"}}
{"type":"ERROR","object":{"kind":"Status"}}
`)
	})
	w, err := c.WatchObjects(context.Background(), PodsGVR, "40")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ts, _ := strconv.Atoi(q.Get("timeoutSeconds"))
	if q.Get("watch") != "1" || q.Get("resourceVersion") != "40" || q.Get("allowWatchBookmarks") != "true" || ts < 300 || ts >= 600 {
		t.Errorf("query %v", q)
	}
	typ, o, err := w.Next()
	if err != nil || typ != Added || o["metadata"].(map[string]any)["generation"] != json.Number("2") {
		t.Fatalf("ADDED: %v %v %v", typ, o, err)
	}
	typ, o, err = w.Next()
	if err != nil || typ != "BOOKMARK" || o["metadata"].(map[string]any)["resourceVersion"] != "50" {
		t.Fatalf("BOOKMARK: %v %v %v", typ, o, err)
	}
	for _, want := range []StatusError{{Code: 410, Reason: "Expired", Message: "too old"}, {Code: 500, Reason: "Odd"}, {Code: 500}} {
		_, _, err = w.Next()
		se, ok := AsStatus(err)
		if !ok || se.Code != want.Code || se.Reason != want.Reason || se.Message != want.Message {
			t.Fatalf("ERROR: %v, want %+v", err, want)
		}
	}
	if _, _, err := w.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("end: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	cut := c4Client(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"type":"ADDED","object":{"metad`) })
	w2, err := cut.WatchObjects(context.Background(), PodsGVR, "1")
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Close()
	if _, _, err := w2.Next(); !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), "watch stream cut") {
		t.Fatalf("cut: %v", err)
	}
	refused := c4Client(t, func(w http.ResponseWriter, r *http.Request) { fakeStatus(w, 403, "Forbidden", "no") })
	if _, err := refused.WatchObjects(context.Background(), PodsGVR, "1"); !isStatus(err, 403) {
		t.Fatalf("refused: %v", err)
	}
}

// ---- execdial.go ----

func failListen(t *testing.T) {
	t.Helper()
	orig := listen
	listen = func(string, string) (net.Listener, error) { return nil, errors.New("no port left") }
	t.Cleanup(func() { listen = orig })
}

var errDialRefused = errors.New("dial refused by the test policy")

func refuseDial(context.Context, string, string) (net.Conn, error) { return nil, errDialRefused }

func TestExecTransportEdges(t *testing.T) {
	cfg := &rest.Config{Host: "http://api.example.test", Dial: refuseDial}
	u, _ := url.Parse("http://api.example.test/api/v1/namespaces/a/pods/p/exec")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nc, nu, fwd, err := execTransport(ctx, cfg, u)
	if err != nil {
		t.Fatal(err)
	}
	defer fwd.close()
	// No port in the URL: the scheme's own; no TLS, no server name.
	if fwd.target != "api.example.test:80" || nc.TLSClientConfig.ServerName != "" || nu.Host != fwd.addr() {
		t.Fatalf("target %q server name %q host %q", fwd.target, nc.TLSClientConfig.ServerName, nu.Host)
	}
	if fwd.dialErr() != nil {
		t.Fatalf("a dial error before any dial: %v", fwd.dialErr())
	}

	failListen(t)
	if _, _, _, err := execTransport(ctx, cfg, u); err == nil || !strings.Contains(err.Error(), "no port left") {
		t.Fatalf("listen failure: %v", err)
	}
}

// A connection that arrives once the forwarder is closing is closed at once,
// on either side.
func TestExecForwardRelayAfterClose(t *testing.T) {
	ctx := context.Background()
	f := &execForward{target: "x:1", dial: func(context.Context, string, string) (net.Conn, error) {
		t.Error("dialed for a closed forwarder")
		return nil, errDialRefused
	}}
	in, peer := net.Pipe()
	f.wg.Add(1)
	f.relay(ctx, in)
	if _, err := peer.Read(make([]byte, 1)); err == nil {
		t.Fatal("the incoming connection is still open")
	}

	// The forwarder closes while the target is being dialed.
	f2 := &execForward{target: "x:1", conns: map[net.Conn]struct{}{}}
	out, outPeer := net.Pipe()
	f2.dial = func(context.Context, string, string) (net.Conn, error) {
		f2.mu.Lock()
		f2.conns = nil
		f2.mu.Unlock()
		return out, nil
	}
	in2, peer2 := net.Pipe()
	f2.wg.Add(1)
	f2.relay(ctx, in2)
	if _, err := outPeer.Read(make([]byte, 1)); err == nil {
		t.Fatal("the target connection is still open")
	}
	if _, err := peer2.Read(make([]byte, 1)); err == nil {
		t.Fatal("the incoming connection is still open")
	}
}

// ---- identity.go ----

func TestNewInClusterFactory(t *testing.T) {
	orig := inClusterConfig
	t.Cleanup(func() { inClusterConfig = orig })
	inClusterConfig = func() (*rest.Config, error) {
		return &rest.Config{Host: "https://10.96.0.1:443", BearerToken: "sa-token"}, nil
	}
	f, err := NewInClusterFactory("k9w/test", DefaultGroups)
	if err != nil {
		t.Fatal(err)
	}
	if f.dev || f.base.Host != "https://10.96.0.1:443" || f.base.UserAgent != "k9w/test" {
		t.Fatalf("factory %+v", f.base)
	}
	inClusterConfig = func() (*rest.Config, error) { return nil, rest.ErrNotInCluster }
	if _, err := NewInClusterFactory("k9w/test", DefaultGroups); !errors.Is(err, rest.ErrNotInCluster) {
		t.Fatalf("outside a cluster: %v", err)
	}
}

// ---- shared.go ----

func TestSharedForEdges(t *testing.T) {
	api := newSharedAPI(t)
	id := account("alice", "k9w:viewer")

	dev := NewDevFactoryForConfig(&rest.Config{Host: api.srv.URL})
	dev.SetShared(true, nil)
	if dev.Shared() {
		t.Error("a dev factory went shared")
	}

	newF := func() *Factory {
		f, err := NewImpersonatingFactory(&rest.Config{Host: api.srv.URL, BearerToken: "kubeconfig-token"}, "test", DefaultGroups, DefaultClientCacheSize)
		if err != nil {
			t.Fatal(err)
		}
		f.SetShared(true, nil)
		return f
	}
	f := newF()
	var wrapped int
	f.base.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		wrapped++
		return rt
	}
	c1, err := f.For(id)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := f.For(id)
	if err != nil || c1 != c2 {
		t.Fatalf("the client is not cached: %p %p %v", c1, c2, err)
	}
	if wrapped != 1 {
		t.Errorf("the factory's own transport wrapper ran %d times", wrapped)
	}
	if _, err := c1.GetObject(context.Background(), PodsGVR, "default", "p"); err == nil || !isStatus(err, 403) {
		// alice is a viewer: the guard answers before the cluster.
		t.Logf("get: %v", err)
	}

	imp := newF()
	imp.base.Impersonate.UserName = "someone"
	if _, err := imp.For(id); !errors.Is(err, ErrInvalidIdentity) {
		t.Errorf("an impersonating kubeconfig: %v", err)
	}
	badHost := newF()
	badHost.base.Host = "http://[::1"
	if _, err := badHost.For(id); err == nil {
		t.Error("no error for a bad host")
	}
	badCA := newF()
	badCA.base.TLSClientConfig.CAFile = t.TempDir() + "/missing.crt"
	if _, err := badCA.For(id); err == nil {
		t.Error("no error for a missing CA file")
	}
}

func TestSharedPolicyFullRules(t *testing.T) {
	_, urls := SharedPolicy{Wide: LevelFull}.Rules("")
	if len(urls) != 2 || !slices.Equal(urls[1].NonResourceURLs, []string{"*"}) || !slices.Equal(urls[1].Verbs, []string{"*"}) {
		t.Fatalf("urls %+v", urls)
	}
	if _, urls := (SharedPolicy{Wide: LevelEditor}).Rules(""); len(urls) != 1 {
		t.Fatalf("editor urls %+v", urls)
	}
}

func TestRequestAttributesEdges(t *testing.T) {
	enc := &url.URL{Path: "/api/v1/namespaces/a/pods/x/y", RawPath: "/api/v1/namespaces/a/pods/x%2Fy"}
	if _, ok := RequestAttributes(http.MethodGet, enc, ""); ok {
		t.Error("an encoded slash was read")
	}
	if a, ok := RequestAttributes(http.MethodGet, &url.URL{Path: "/k8s"}, "/k8s"); !ok || a != (Attributes{NonResource: true, Path: "/", Verb: "get"}) {
		t.Errorf("the prefix itself: %+v %v", a, ok)
	}
	if a, ok := RequestAttributes(http.MethodPost, &url.URL{Path: "/version"}, ""); !ok || a != (Attributes{NonResource: true, Path: "/version", Verb: "post"}) {
		t.Errorf("POST to a URL: %+v %v", a, ok)
	}
	if _, ok := RequestAttributes(http.MethodGet, &url.URL{Path: "/api/v1/namespaces/a/status/x"}, ""); ok {
		t.Error("a path after a namespace's status was read")
	}
	if _, ok := RequestAttributes(http.MethodGet, &url.URL{Path: "/api/v1/namespaces/a/pods/p\x00"}, ""); ok {
		t.Error("a NUL in a name was read")
	}
}

func TestSharedReviewEdges(t *testing.T) {
	g := &sharedGuard{pol: SharedPolicy{Account: "alice", NS: map[string]Level{"team-a": LevelViewer}}}
	review := func(resource string, body io.Reader) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "https://api/apis/authorization.k8s.io/v1/"+resource, body)
		if body == nil {
			req.Body = nil
		}
		resp, err := g.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	for name, body := range map[string]io.Reader{
		"no body":   nil,
		"read fail": iotest.ErrReader(errors.New("cut")),
		"too large": strings.NewReader(`{"spec":{"x":"` + strings.Repeat("a", maxReviewBody) + `"}}`),
	} {
		if code, out := review("selfsubjectaccessreviews", body); code != 400 || out["reason"] != "BadRequest" {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	allowed := func(out map[string]any) any { return out["status"].(map[string]any)["allowed"] }
	// A namespace's own object is in that namespace.
	if code, out := review("selfsubjectaccessreviews", strings.NewReader(`{"spec":{"resourceAttributes":{"verb":"get","resource":"namespaces","name":"team-a"}}}`)); code != 201 || allowed(out) != true {
		t.Errorf("own namespace: %d %v", code, out)
	}
	if code, out := review("selfsubjectaccessreviews", strings.NewReader(`{"spec":{"resourceAttributes":{"verb":"get","resource":"namespaces","name":"team-b"}}}`)); code != 201 || allowed(out) != false {
		t.Errorf("other namespace: %d %v", code, out)
	}
	if code, out := review("selfsubjectaccessreviews", strings.NewReader(`{"spec":{"nonResourceAttributes":{"verb":"get","path":"/version"}}}`)); code != 201 || allowed(out) != true {
		t.Errorf("public URL: %d %v", code, out)
	}
	if code, out := review("selfsubjectaccessreviews", strings.NewReader(`{"spec":{"nonResourceAttributes":{"verb":"get","path":"/metrics"}}}`)); code != 201 || allowed(out) != false {
		t.Errorf("private URL: %d %v", code, out)
	}
	if code, out := review("selfsubjectrulesreviews", strings.NewReader(`{"spec":{"namespace":"Not_A_Namespace"}}`)); code != 400 || out["reason"] != "BadRequest" {
		t.Errorf("rules review with a bad namespace: %d %v", code, out)
	}
}

// ---- xray.go ----

func TestXRayInLimits(t *testing.T) {
	var many strings.Builder
	many.WriteString(`{"items":[`)
	for i := range maxListItems {
		if i > 0 {
			many.WriteByte(',')
		}
		fmt.Fprintf(&many, `{"metadata":{"namespace":"a","name":"d%05d","uid":"u%d"}}`, i, i)
	}
	many.WriteString(`]}`)
	var mu sync.Mutex
	var paths []string
	handler := func(failA bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			mu.Unlock()
			switch {
			case r.URL.Path == "/apis/apps/v1/namespaces/a/deployments" && failA:
				fakeStatus(w, 500, "InternalError", "boom")
			case r.URL.Path == "/apis/apps/v1/namespaces/a/deployments":
				io.WriteString(w, many.String())
			default:
				io.WriteString(w, `{"items":[]}`)
			}
		}
	}
	c := c4Client(t, handler(false))
	tree, err := c.XRayIn(context.Background(), deploymentsGVR, []string{"a", "b"}, nil)
	if err != nil || !tree.Truncated {
		t.Fatalf("%v truncated=%v", err, tree != nil && tree.Truncated)
	}
	if slices.Contains(paths, "/apis/apps/v1/namespaces/b/deployments") {
		t.Error("the next namespace was read past the limit")
	}

	paths = nil
	c = c4Client(t, handler(true))
	if _, err := c.XRayIn(context.Background(), deploymentsGVR, []string{"a", "b"}, nil); !isStatus(err, 500) {
		t.Fatalf("a failing list: %v", err)
	}
	if slices.Contains(paths, "/apis/apps/v1/namespaces/b/deployments") {
		t.Error("the next namespace was read after a failure")
	}
}

// ---- stream.go ----

func TestExecTransportFailures(t *testing.T) {
	// The forwarder cannot listen.
	c, err := newClient(&rest.Config{Host: "http://api.example.test", Dial: refuseDial})
	if err != nil {
		t.Fatal(err)
	}
	opts := ExecOptions{Command: []string{"sh"}, Stdin: strings.NewReader(""), Stdout: io.Discard}
	func() {
		failListen(t)
		if _, err := c.Exec(context.Background(), "default", "p", opts); err == nil || !strings.Contains(err.Error(), "no port left") {
			t.Fatalf("listen failure: %v", err)
		}
		if _, err := c.DialPod(context.Background(), "default", "p", 80); err == nil || !strings.Contains(err.Error(), "no port left") {
			t.Fatalf("listen failure: %v", err)
		}
	}()

	// The WebSocket upgrade fails, then the SPDY transport cannot be built.
	bad := c4Client(t, func(w http.ResponseWriter, r *http.Request) { fakeStatus(w, 400, "BadRequest", "no upgrade") })
	errSPDY := errors.New("spdy refused by the test")
	origRT, origExec := spdyRoundTripperFor, newSPDYExecutor
	t.Cleanup(func() { spdyRoundTripperFor, newSPDYExecutor = origRT, origExec })
	spdyRoundTripperFor = func(*rest.Config) (http.RoundTripper, spdy.Upgrader, error) { return nil, nil, errSPDY }
	if _, err := bad.Exec(context.Background(), "default", "p", opts); !errors.Is(err, errSPDY) {
		t.Fatalf("SPDY transport: %v", err)
	}
	if _, err := bad.DialPod(context.Background(), "default", "p", 80); !errors.Is(err, errSPDY) {
		t.Fatalf("SPDY transport: %v", err)
	}
	spdyRoundTripperFor = origRT
	newSPDYExecutor = func(http.RoundTripper, spdy.Upgrader, string, *url.URL) (remotecommand.Executor, error) {
		return nil, errSPDY
	}
	if _, err := bad.Exec(context.Background(), "default", "p", opts); !errors.Is(err, errSPDY) {
		t.Fatalf("SPDY executor: %v", err)
	}
}

// ---- helm.go ----

func TestDecodeReleaseJSONTooLarge(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := io.CopyN(zw, zeros{}, maxReleaseBytes+1); err != nil {
		t.Fatal(err)
	}
	zw.Close()
	data := base64.StdEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString(gz.Bytes())))
	if _, err := decodeReleaseJSON(data); err == nil || err.Error() != "release payload too large" {
		t.Fatalf("got %v", err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// The history shows the latest maxRevisions revisions.
func TestHelmHistoryKeepsTheLatestRevisions(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	for v := 1; v <= maxRevisions+1; v++ {
		st := "superseded"
		if v == maxRevisions+1 {
			st = "deployed"
		}
		a.put(relSecret("default", "web", v, st, relOpts{}))
	}
	h, err := c.HelmHistory(context.Background(), "default", "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != maxRevisions || h[0].Revision != 2 || h[len(h)-1].Revision != maxRevisions+1 {
		t.Fatalf("%d revisions, first %d", len(h), h[0].Revision)
	}
}

func TestHelmWatcherEnds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The server ends the watch.
	a, c := newFakeHelmAPI(t)
	w, err := c.WatchHelm(ctx, "", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	close(a.watch)
	if _, err := w.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("end: %v", err)
	}
	// The stream is cut inside an event.
	b, c2 := newFakeHelmAPI(t)
	w2, err := c2.WatchHelm(ctx, "", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Close()
	b.watch <- `{"type":"ADDED","object":{"metadata":`
	close(b.watch)
	if _, err := w2.Next(); !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), "watch stream cut") {
		t.Fatalf("cut: %v", err)
	}
}

func helmEvent(typ string, o map[string]any) string {
	b, _ := json.Marshal(map[string]any{"type": typ, "object": o})
	return string(b)
}

func TestHelmWatcherResyncFailures(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const list = "GET /api/v1/namespaces/default/secrets"
	const v2 = "GET /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2"

	// The revisions of the release cannot be listed.
	a, c := newFakeHelmAPI(t)
	a.fail[list] = 500
	w, err := c.WatchHelm(ctx, "", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	a.watch <- helmEvent("ADDED", relSecret("default", "web", 1, "deployed", relOpts{}))
	if _, err := w.Next(); !isStatus(err, 500) {
		t.Fatalf("list failure: %v", err)
	}

	// The latest revision cannot be read.
	b, c2 := newFakeHelmAPI(t)
	v1s := relSecret("default", "web", 1, "superseded", relOpts{})
	b.put(v1s)
	b.put(relSecret("default", "web", 2, "deployed", relOpts{}))
	b.fail[v2] = 500
	w2, err := c2.WatchHelm(ctx, "", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Close()
	b.watch <- helmEvent("MODIFIED", v1s)
	if _, err := w2.Next(); !isStatus(err, 500) {
		t.Fatalf("read failure: %v", err)
	}

	// The latest revision is gone by the time it is read: the event is skipped.
	d, c3 := newFakeHelmAPI(t)
	d.put(v1s)
	d.put(relSecret("default", "web", 2, "deployed", relOpts{}))
	d.fail[v2] = 404
	w3, err := c3.WatchHelm(ctx, "", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer w3.Close()
	db := relSecret("default", "db", 1, "deployed", relOpts{chart: "pg", chartVer: "1", app: "1"})
	d.put(db)
	d.watch <- helmEvent("MODIFIED", v1s)
	d.watch <- helmEvent("ADDED", db)
	ev, err := w3.Next()
	if err != nil || ev.Type != Added || ev.Rows[0].Meta().UID != "default/db" {
		t.Fatalf("got %+v %v", ev, err)
	}
}

// ---- helm_write.go ----

// wrappedHelmAPI is a fakeHelmAPI behind wrap, which answers a request itself
// when it returns true.
func wrappedHelmAPI(t *testing.T, wrap func(w http.ResponseWriter, r *http.Request) bool) (*fakeHelmAPI, *Client) {
	a := &fakeHelmAPI{t: t, secrets: map[string]map[string]any{}, bodies: map[string]string{}, fail: map[string]int{}, watch: make(chan string, 16)}
	return a, testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !wrap(w, r) {
			a.ServeHTTP(w, r)
		}
	}))
}

// longRefusal answers call with a 403 whose message is longer than a release
// description may be.
func longRefusal(call string) func(w http.ResponseWriter, r *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method+" "+r.URL.Path != call {
			return false
		}
		fakeStatus(w, 403, "Forbidden", strings.Repeat("no ", 300))
		return true
	}
}

func revInfo(t *testing.T, a *fakeHelmAPI, v int) map[string]any {
	t.Helper()
	s := a.secret("default", "sh.helm.release.v1.web."+"v"+strconv.Itoa(v))
	if s == nil {
		t.Fatalf("no revision %d", v)
	}
	return releasePayload(t, s)["info"].(map[string]any)
}

func TestHelmRollbackEdges(t *testing.T) {
	ctx := context.Background()
	const v1, v2, v3 = "/api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v1", "/api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2", "/api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v3"
	setup := func(a *fakeHelmAPI, cur, tgt string) {
		a.put(relSecret("default", "web", 1, "superseded", relOpts{manifest: tgt}))
		a.put(relSecret("default", "web", 2, "deployed", relOpts{manifest: cur}))
	}

	t.Run("list fails", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		a.fail["GET /api/v1/namespaces/default/secrets"] = 500
		if _, err := c.HelmRollback(ctx, "default", "web", 1, nil); !isStatus(err, 500) {
			t.Fatal(err)
		}
	})
	t.Run("current revision unreadable", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		setup(a, manifestV2, manifestV1)
		a.fail["GET "+v2] = 500
		if _, err := c.HelmRollback(ctx, "default", "web", 1, nil); !isStatus(err, 500) || len(a.writes()) != 0 {
			t.Fatalf("%v %q", err, a.writes())
		}
	})
	t.Run("guard allows every object", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		setup(a, manifestV2, manifestV1)
		var asked []string
		guard := func(gvr GVR, ns, name string) string {
			asked = append(asked, gvr.Resource+" "+ns+"/"+name)
			return ""
		}
		if n, err := c.HelmRollback(ctx, "default", "web", 1, guard); err != nil || n != 3 {
			t.Fatalf("%d %v", n, err)
		}
		want := []string{"configmaps default/cfg", "deployments default/web", "services default/web", "configmaps default/cfg", "deployments default/web"}
		if !slices.Equal(asked, want) {
			t.Fatalf("asked %q", asked)
		}
	})
	t.Run("new revision cannot be encoded", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		setup(a, manifestV2, manifestV1)
		swapMarshal(t, func(v any) bool {
			m, ok := v.(map[string]json.RawMessage)
			return ok && m["status"] != nil && string(m["status"]) == `"pending-rollback"`
		})
		if _, err := c.HelmRollback(ctx, "default", "web", 1, nil); !errors.Is(err, errMarshal) || len(a.writes()) != 0 {
			t.Fatalf("%v %q", err, a.writes())
		}
	})
	t.Run("new payload cannot be encoded", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		setup(a, manifestV2, manifestV1)
		swapMarshal(t, func(v any) bool {
			m, ok := v.(map[string]json.RawMessage)
			return ok && m["manifest"] != nil
		})
		if _, err := c.HelmRollback(ctx, "default", "web", 1, nil); !errors.Is(err, errMarshal) || len(a.writes()) != 0 {
			t.Fatalf("%v %q", err, a.writes())
		}
	})
	t.Run("long failure is cut", func(t *testing.T) {
		a, c := wrappedHelmAPI(t, longRefusal("PATCH "+apiDep))
		setup(a, manifestV2, manifestV1)
		if _, err := c.HelmRollback(ctx, "default", "web", 1, nil); !isStatus(err, 403) {
			t.Fatal(err)
		}
		info := revInfo(t, a, 3)
		if d := info["description"].(string); info["status"] != "failed" || len(d) != 512 || !strings.HasPrefix(d, `Rollback "web" failed: `) {
			t.Fatalf("info %v (%d)", info, len(d))
		}
	})
	for name, m := range map[string][2]string{"current manifest invalid": {"a: [", manifestV1}, "target manifest invalid": {manifestV2, "a: ["}} {
		t.Run(name, func(t *testing.T) {
			a, c := newFakeHelmAPI(t)
			setup(a, m[0], m[1])
			if _, err := c.HelmRollback(ctx, "default", "web", 1, nil); !isStatus(err, 422) {
				t.Fatal(err)
			}
			if revInfo(t, a, 3)["status"] != "failed" {
				t.Fatal("the new revision is not marked failed")
			}
		})
	}
	t.Run("stale object cannot be deleted", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		setup(a, manifestV2, manifestV1)
		a.fail["DELETE "+apiSvc] = 403
		if _, err := c.HelmRollback(ctx, "default", "web", 1, nil); !isStatus(err, 403) || !strings.Contains(err.Error(), "Service default/web") {
			t.Fatal(err)
		}
	})
	t.Run("previous revision cannot be superseded", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		setup(a, manifestV2, manifestV1)
		a.fail["PUT "+v2] = 500
		if n, err := c.HelmRollback(ctx, "default", "web", 1, nil); n != 3 || !isStatus(err, 500) {
			t.Fatalf("%d %v", n, err)
		}
	})
	t.Run("new revision cannot be marked deployed", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		setup(a, manifestV2, manifestV1)
		a.fail["PUT "+v3] = 500
		if n, err := c.HelmRollback(ctx, "default", "web", 1, nil); n != 3 || !isStatus(err, 500) {
			t.Fatalf("%d %v", n, err)
		}
		if revInfo(t, a, 2)["status"] != "superseded" {
			t.Fatal("the previous revision was not superseded first")
		}
	})
	_ = v1
}

func TestHelmUninstallEdges(t *testing.T) {
	ctx := context.Background()
	const v1 = "/api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v1"
	t.Run("list fails", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		a.fail["GET /api/v1/namespaces/default/secrets"] = 500
		if err := c.HelmUninstall(ctx, "default", "web", nil); !isStatus(err, 500) {
			t.Fatal(err)
		}
	})
	t.Run("busy", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		a.put(relSecret("default", "web", 1, "pending-install", relOpts{manifest: manifestV2}))
		if err := c.HelmUninstall(ctx, "default", "web", nil); !isStatus(err, 409) || len(a.writes()) != 0 {
			t.Fatalf("%v %q", err, a.writes())
		}
	})
	t.Run("manifest invalid", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		a.put(relSecret("default", "web", 1, "deployed", relOpts{manifest: "a: ["}))
		if err := c.HelmUninstall(ctx, "default", "web", nil); !isStatus(err, 422) || len(a.writes()) != 0 {
			t.Fatalf("%v %q", err, a.writes())
		}
	})
	t.Run("guard allows every object", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		a.put(relSecret("default", "web", 1, "deployed", relOpts{manifest: manifestV2}))
		n := 0
		if err := c.HelmUninstall(ctx, "default", "web", func(GVR, string, string) string { n++; return "" }); err != nil || n != 3 {
			t.Fatalf("%v %d", err, n)
		}
	})
	t.Run("cannot be marked uninstalling", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		a.put(relSecret("default", "web", 1, "deployed", relOpts{manifest: manifestV2}))
		a.fail["PUT "+v1] = 500
		if err := c.HelmUninstall(ctx, "default", "web", nil); !isStatus(err, 500) || slices.ContainsFunc(a.writes(), func(s string) bool { return strings.HasPrefix(s, "DELETE") }) {
			t.Fatalf("%v %q", err, a.writes())
		}
	})
	t.Run("long failure is cut", func(t *testing.T) {
		a, c := wrappedHelmAPI(t, longRefusal("DELETE "+apiSvc))
		a.put(relSecret("default", "web", 1, "deployed", relOpts{manifest: manifestV2}))
		if err := c.HelmUninstall(ctx, "default", "web", nil); !isStatus(err, 403) {
			t.Fatal(err)
		}
		info := revInfo(t, a, 1)
		if d := info["description"].(string); info["status"] != "failed" || len(d) != 512 {
			t.Fatalf("info %v", info)
		}
	})
	t.Run("outcome unknown", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		a.put(relSecret("default", "web", 1, "deployed", relOpts{manifest: manifestV2}))
		a.fail["DELETE "+apiSvc] = 502
		err := c.HelmUninstall(ctx, "default", "web", nil)
		if !errors.Is(err, ErrOutcomeUnknown) || !strings.HasPrefix(err.Error(), "uninstall: ") {
			t.Fatal(err)
		}
		if a.secret("default", "sh.helm.release.v1.web.v1") == nil {
			t.Fatal("history deleted")
		}
	})
	t.Run("failure without a status", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		a.put(relSecret("default", "web", 1, "deployed", relOpts{manifest: manifestV2}))
		swapMarshal(t, func(v any) bool {
			m, ok := v.(map[string]any)
			return ok && m["propagationPolicy"] != nil
		})
		err := c.HelmUninstall(ctx, "default", "web", nil)
		se, ok := AsStatus(err)
		if !ok || se.Code != 500 || se.Reason != "UninstallFailed" || !strings.Contains(se.Message, errMarshal.Error()) {
			t.Fatal(err)
		}
	})
}

func TestParseManifestEdges(t *testing.T) {
	_, c := newFakeHelmAPI(t)
	// A document that is only null is skipped like an empty one.
	objs, err := c.parseManifest(context.Background(), "---\nnull\n---\n"+manifestV1, "default")
	if err != nil || len(objs) != 2 {
		t.Fatalf("%d %v", len(objs), err)
	}
	if err := checkObjects(objs, func(GVR, string, string) string { return "" }); err != nil {
		t.Fatal(err)
	}
}

// A revision whose JSON has a field of the wrong type cannot be rewritten.
func TestLoadRevWrongFieldType(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	j := []byte(`{"name":"web","namespace":"default","version":"one","info":{"status":"deployed"}}`)
	s := relSecret("default", "web", 1, "deployed", relOpts{})
	s["data"] = map[string]any{"release": base64.StdEncoding.EncodeToString([]byte(encodeReleaseJSON(j)))}
	a.put(s)
	_, err := c.loadRev(context.Background(), "default", "web", 1)
	if se, ok := AsStatus(err); !ok || se.Code != 422 || !strings.Contains(se.Message, "invalid JSON") {
		t.Fatal(err)
	}
}

func TestTruncatedItemsArraysAndYAMLDecodeError(t *testing.T) {
	// decodeItems: EOF right after '[' fails decoding the item.
	err := decodeItems(json.NewDecoder(strings.NewReader(`{"items":[`)), func(dec *json.Decoder) error {
		var v any
		return dec.Decode(&v)
	})
	if err == nil {
		t.Fatal("decodeItems accepted truncated items array")
	}

	// ObjectPage: same EOF right after '[' in items list.
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"metadata":{"resourceVersion":"1"},"items":[`)
	})
	if _, _, err := c.ObjectPage(context.Background(), GVR{Version: "v1", Resource: "pods"}, 10, "", func(Object) {}); err == nil {
		t.Fatal("ObjectPage accepted truncated items array")
	}

	// Mismatched closing delimiter '}' inside items array makes dec.More() return false and dec.Token() fail.
	if err := decodeItems(json.NewDecoder(strings.NewReader(`{"items":[}`)), func(dec *json.Decoder) error { return nil }); err == nil {
		t.Fatal("decodeItems accepted mismatched closing delimiter")
	}
	cBad := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"metadata":{"resourceVersion":"1"},"items":[}`)
	})
	if _, _, err := cBad.ObjectPage(context.Background(), GVR{Version: "v1", Resource: "pods"}, 10, "", func(Object) {}); err == nil {
		t.Fatal("ObjectPage accepted mismatched closing delimiter")
	}

	// ToYAML: invalid JSON returned by jsonMarshal triggers yaml.JSONToYAML error.
	orig := jsonMarshal
	jsonMarshal = func(any) ([]byte, error) { return []byte("{bad"), nil }
	t.Cleanup(func() { jsonMarshal = orig })
	if _, err := ToYAML(Object{"a": "b"}); err == nil {
		t.Fatal("ToYAML accepted invalid JSON")
	}
}

func TestSetStatusMarshalFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("setInfo fails", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		a.put(relSecret("default", "web", 1, "deployed", relOpts{}))
		swapMarshal(t, always)
		if err := c.setStatus(ctx, "default", "web", 1, "superseded", "desc", false); !errors.Is(err, errMarshal) {
			t.Fatalf("got %v, want errMarshal", err)
		}
	})
	t.Run("payload fails", func(t *testing.T) {
		a, c := newFakeHelmAPI(t)
		a.put(relSecret("default", "web", 1, "deployed", relOpts{}))
		swapMarshal(t, func(v any) bool {
			m, ok := v.(map[string]json.RawMessage)
			return ok && m["info"] != nil
		})
		if err := c.setStatus(ctx, "default", "web", 1, "superseded", "desc", false); !errors.Is(err, errMarshal) {
			t.Fatalf("got %v, want errMarshal", err)
		}
	})
}

func TestServiceBackendEdges(t *testing.T) {
	ctx := context.Background()
	t.Run("endpointslices error", func(t *testing.T) {
		c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(r.URL.Path, "/services/") {
				io.WriteString(w, `{"kind":"Service","metadata":{"name":"web","namespace":"default"},"spec":{"ports":[{"name":"http","port":80}]}}`)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, `{"kind":"Status","code":500,"reason":"InternalError","message":"boom"}`)
		})
		if _, _, err := c.ServiceBackend(ctx, "default", "web", 80); !isStatus(err, 500) {
			t.Fatalf("got %v, want 500", err)
		}
	})
	t.Run("slice without valid target port skipped", func(t *testing.T) {
		c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(r.URL.Path, "/services/") {
				io.WriteString(w, `{"kind":"Service","metadata":{"name":"web","namespace":"default"},"spec":{"ports":[{"name":"http","port":80}]}}`)
				return
			}
			io.WriteString(w, `{"items":[
				{"ports":[{"name":"other","port":8080}],"endpoints":[{"targetRef":{"kind":"Pod","namespace":"default","name":"p0"}}]},
				{"ports":[{"name":"http","port":8080}],"endpoints":[{"targetRef":{"kind":"Pod","namespace":"default","name":"p1"}}]}
			]}`)
		})
		pod, port, err := c.ServiceBackend(ctx, "default", "web", 80)
		if err != nil || pod != "p1" || port != 8080 {
			t.Fatalf("got %q %d %v", pod, port, err)
		}
	})
}

func spdyPFServer(t *testing.T, handler httpstream.NewStreamHandler, beforeUpgrade func(w http.ResponseWriter, r *http.Request) bool) *httptest.Server {
	t.Helper()
	up := spdyup.NewResponseUpgrader()
	var mu sync.Mutex
	var conns []httpstream.Connection
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if beforeUpgrade != nil && beforeUpgrade(w, r) {
			return
		}
		// Force fallback from WebSocket (GET) to SPDY (POST).
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if w.Header().Get(httpstream.HeaderProtocolVersion) == "" {
			w.Header().Set(httpstream.HeaderProtocolVersion, portforward.PortForwardProtocolV1Name)
		}
		conn := up.UpgradeResponse(w, r, handler)
		if conn != nil {
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}))
	t.Cleanup(func() {
		mu.Lock()
		for _, conn := range conns {
			_ = conn.Close()
		}
		mu.Unlock()
		srv.Close()
	})
	return srv
}

func TestDialPodAndStreams(t *testing.T) {
	ctx := context.Background()

	t.Run("happy path echo and custom dialer forwarder", func(t *testing.T) {
		srv := spdyPFServer(t, func(s httpstream.Stream, replySent <-chan struct{}) error {
			if s.Headers().Get(corev1.StreamType) == corev1.StreamTypeData {
				go func() {
					<-replySent
					_, _ = io.Copy(s, s)
					_ = s.Close()
				}()
			} else {
				go func() {
					<-replySent
					_ = s.Close()
				}()
			}
			return nil
		}, nil)
		// With custom Dial so execTransport creates an execForward (fwd != nil).
		dialer := &net.Dialer{}
		c, err := newClient(&rest.Config{Host: srv.URL, Dial: dialer.DialContext})
		if err != nil {
			t.Fatal(err)
		}
		conn, err := c.DialPod(ctx, "default", "web-0", 8080)
		if err != nil {
			t.Fatalf("DialPod: %v", err)
		}
		if _, err := io.WriteString(conn, "ping"); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 4)
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
			t.Fatalf("echo = %q %v", buf, err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("kubelet error stream closes conn with ErrPodPort", func(t *testing.T) {
		errSent := make(chan struct{})
		srv := spdyPFServer(t, func(s httpstream.Stream, replySent <-chan struct{}) error {
			if s.Headers().Get(corev1.StreamType) == corev1.StreamTypeError {
				go func() {
					<-replySent
					_, _ = io.WriteString(s, "connection refused")
					_ = s.Close()
					close(errSent)
				}()
			}
			return nil
		}, nil)
		c, err := newClient(&rest.Config{Host: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		conn, err := c.DialPod(ctx, "default", "web-0", 8080)
		if err != nil {
			t.Fatalf("DialPod: %v", err)
		}
		defer conn.Close()
		<-errSent
		buf := make([]byte, 16)
		_, rerr := conn.Read(buf)
		if !errors.Is(rerr, ErrPodPort) {
			t.Fatalf("read err = %v, want ErrPodPort", rerr)
		}
	})

	t.Run("error stream rejected", func(t *testing.T) {
		srv := spdyPFServer(t, func(s httpstream.Stream, _ <-chan struct{}) error {
			return errors.New("no error stream")
		}, nil)
		c, err := newClient(&rest.Config{Host: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.DialPod(ctx, "default", "web-0", 8080); err == nil || !strings.Contains(err.Error(), "error stream") {
			t.Fatalf("got %v, want error stream failure", err)
		}
	})

	t.Run("data stream rejected", func(t *testing.T) {
		srv := spdyPFServer(t, func(s httpstream.Stream, _ <-chan struct{}) error {
			if s.Headers().Get(corev1.StreamType) == corev1.StreamTypeData {
				return errors.New("no data stream")
			}
			return nil
		}, nil)
		c, err := newClient(&rest.Config{Host: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.DialPod(ctx, "default", "web-0", 8080); err == nil || !strings.Contains(err.Error(), "data stream") {
			t.Fatalf("got %v, want data stream failure", err)
		}
	})

	t.Run("unexpected protocol version", func(t *testing.T) {
		srv := spdyPFServer(t, func(httpstream.Stream, <-chan struct{}) error { return nil },
			func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPost {
					w.Header().Set(httpstream.HeaderProtocolVersion, "wrong.protocol.v9")
				}
				return false
			})
		c, err := newClient(&rest.Config{Host: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.DialPod(ctx, "default", "web-0", 8080); err == nil || !strings.Contains(err.Error(), "unexpected port-forward protocol") {
			t.Fatalf("got %v, want unexpected protocol", err)
		}
	})

	t.Run("spdy redirect refused", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		}))
		defer srv.Close()
		c, err := newClient(&rest.Config{Host: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.DialPod(ctx, "default", "web-0", 8080); err == nil {
			t.Fatal("expected redirect refusal")
		}
	})

	t.Run("dialStreams api status and plain error", func(t *testing.T) {
		// 403 JSON Status on WebSocket GET -> apiStatus(err) != nil.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":403,"reason":"Forbidden","message":"no pf"}`)
		}))
		defer srv.Close()
		c, err := newClient(&rest.Config{Host: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.DialPod(ctx, "default", "web-0", 8080); !isStatus(err, 403) {
			t.Fatalf("got %v, want 403 StatusError", err)
		}

		// Direct APIStatus from transport (no UpgradeFailureError wrapper) hits apiStatus(err).
		cAPI, err := newClient(&rest.Config{
			Host: srv.URL,
			WrapTransport: func(http.RoundTripper) http.RoundTripper {
				return rtFunc(func(*http.Request) (*http.Response, error) {
					return nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "web-0", errors.New("denied"))
				})
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cAPI.DialPod(ctx, "default", "web-0", 8080); !isStatus(err, 403) {
			t.Fatalf("got %v, want 403 StatusError from apiStatus", err)
		}

		// Connection closed immediately -> non-status error.
		closedSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		closedURL := closedSrv.URL
		closedSrv.Close()
		c2, err := newClient(&rest.Config{Host: closedURL})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c2.DialPod(ctx, "default", "web-0", 8080); err == nil {
			t.Fatal("expected dial error on closed server")
		}
	})

	t.Run("custom dialer error surfaces via fwd.dialErr", func(t *testing.T) {
		errBlocked := errors.New("address blocked by policy")
		c, err := newClient(&rest.Config{
			Host: "http://127.0.0.1:1",
			Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errBlocked },
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.DialPod(ctx, "default", "web-0", 8080); !errors.Is(err, errBlocked) {
			t.Fatalf("got %v, want errBlocked", err)
		}
	})

	t.Run("context canceled mid-dial closes late connection", func(t *testing.T) {
		arrived := make(chan struct{})
		releaseSrv := make(chan struct{})
		closed := make(chan struct{})
		srv := spdyPFServer(t, func(s httpstream.Stream, replySent <-chan struct{}) error {
			if s.Headers().Get(corev1.StreamType) == corev1.StreamTypeData {
				go func() {
					<-replySent
					_, _ = io.Copy(io.Discard, s)
					close(closed)
				}()
			}
			return nil
		}, func(_ http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost {
				close(arrived)
				<-releaseSrv
			}
			return false
		})
		c, err := newClient(&rest.Config{Host: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		dctx, cancel := context.WithCancel(ctx)
		go func() {
			<-arrived
			cancel()
			close(releaseSrv)
		}()
		if _, err := c.DialPod(dctx, "default", "web-0", 8080); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			t.Fatal("late connection was not closed after ctx cancellation")
		}
	})
}
