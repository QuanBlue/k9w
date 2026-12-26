package secscan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type fixtureReader func(context.Context, string, url.Values) ([]byte, error)

func (f fixtureReader) Get(ctx context.Context, p string, q url.Values) ([]byte, error) {
	return f(ctx, p, q)
}

func page(items ...string) []byte { return []byte(`{"items":[` + strings.Join(items, ",") + `]}`) }

func fixture(t *testing.T, addr string, port int, strip, protectedPort, infer bool) fixtureReader {
	t.Helper()
	gw := `spring:
  cloud:
    gateway:
      routes:
      - id: auth
        uri: http://auth:8080
        predicates:
        - Path=/uaa/**
`
	if strip {
		gw += "        filters:\n        - StripPrefix=1\n"
	}
	authEnv := ""
	if !strip && !infer {
		authEnv += `,{"name":"SERVER_SERVLET_CONTEXT_PATH","value":"/uaa"}`
	}
	if protectedPort {
		authEnv += `,{"name":"MANAGEMENT_SERVER_PORT","value":"9091"}`
	}
	cm, err := json.Marshal(map[string]any{"data": map[string]string{"application.yml": gw}})
	if err != nil {
		t.Fatal(err)
	}
	return func(_ context.Context, path string, q url.Values) ([]byte, error) {
		if strings.Contains(path, "/secrets") {
			t.Error("scan read Secrets")
		}
		switch path {
		case appsAPI + "deployments":
			return page(
				`{"metadata":{"namespace":"shop","name":"auth"},"spec":{"template":{"spec":{"containers":[{"name":"auth","image":"auth:v1","env":[{"name":"DB_PASSWORD","valueFrom":{"secretKeyRef":{"name":"auth-password","key":"password"}}}`+authEnv+`]}],"imagePullSecrets":[{"name":"pull-only"}]}}}}`,
				`{"metadata":{"namespace":"shop","name":"gateway"},"spec":{"template":{"spec":{"containers":[{"name":"gateway"}],"volumes":[{"configMap":{"name":"gateway-config"}}]}}}}`,
			), nil
		case appsAPI + "replicasets":
			return page(`{"metadata":{"name":"auth-rs","namespace":"shop","ownerReferences":[{"kind":"Deployment","name":"auth","controller":true}]}}`), nil
		case coreAPI + "pods":
			if q.Get("limit") == "" {
				t.Error("pod list was not paged")
			}
			if q.Get("continue") == "" {
				return []byte(fmt.Sprintf(`{"metadata":{"continue":"next"},"items":[{"metadata":{"name":"auth-1","namespace":"shop","ownerReferences":[{"kind":"ReplicaSet","name":"auth-rs","controller":true}]},"status":{"podIP":%q}}]}`, addr)), nil
			}
			if q.Get("continue") != "next" {
				t.Errorf("unexpected continue %q", q.Get("continue"))
			}
			return page(`{"metadata":{"name":"gateway-1","namespace":"shop","ownerReferences":[{"kind":"Deployment","name":"gateway","controller":true}]},"status":{"podIP":"10.2.3.4"}}`), nil
		case coreAPI + "services":
			return page(`{"metadata":{"name":"auth","namespace":"shop"},"spec":{"ports":[{"port":8080,"name":"http"}]}}`,
				`{"metadata":{"name":"gateway","namespace":"shop"},"spec":{"type":"NodePort","ports":[{"port":8080,"name":"http","nodePort":32080}]}}`), nil
		case "/apis/discovery.k8s.io/v1/endpointslices":
			return page(fmt.Sprintf(`{"metadata":{"name":"auth","namespace":"shop","labels":{"kubernetes.io/service-name":"auth"}},"addressType":"IPv4","ports":[{"name":"http","port":%d}],"endpoints":[{"addresses":[%q],"conditions":{"ready":true},"targetRef":{"kind":"Pod","name":"auth-1","namespace":"shop"}}]}`, port, addr),
				`{"metadata":{"name":"gateway","namespace":"shop","labels":{"kubernetes.io/service-name":"gateway"}},"addressType":"IPv4","ports":[{"name":"http","port":8080}],"endpoints":[{"addresses":["10.2.3.4"],"targetRef":{"kind":"Pod","name":"gateway-1"}}]}`), nil
		case coreAPI + "namespaces/shop/configmaps/gateway-config":
			return cm, nil
		case coreAPI + "namespaces/shop/endpoints/auth":
			return []byte(fmt.Sprintf(`{"subsets":[{"addresses":[{"ip":%q,"targetRef":{"kind":"Pod","name":"auth-1","namespace":"shop"}}],"ports":[{"name":"http","port":%d}]}]}`, addr, port)), nil
		case "/apis/gateway.networking.k8s.io/v1/httproutes", "/apis/gateway.networking.k8s.io/v1beta1/httproutes":
			return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "httproutes"}, "")
		case rbacAPI + "clusterroles":
			return nil, apierrors.NewForbidden(schema.GroupResource{Resource: "clusterroles"}, "", errors.New("denied"))
		default:
			if strings.Contains(path, "/configmaps") {
				t.Errorf("unexpected ConfigMap GET %q", path)
			}
			return page(), nil
		}
	}
}

func podServer(t *testing.T, handler http.Handler, tls bool) (string, int) {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var ip netip.Addr
	for _, item := range addrs {
		prefix, err := netip.ParsePrefix(item.String())
		if err == nil && prefix.Addr().Is4() && prefix.Addr().IsGlobalUnicast() && !prefix.Addr().IsLoopback() {
			ip = prefix.Addr()
			break
		}
	}
	if !ip.IsValid() {
		t.Skip("no non-loopback interface for direct prober test")
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(handler)
	s.Listener.Close()
	s.Listener = listener
	if tls {
		s.StartTLS()
	} else {
		s.Start()
	}
	t.Cleanup(s.Close)
	return ip.String(), listener.Addr().(*net.TCPAddr).Port
}

func TestScanGateway(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		strip, protected, spa, management, infer bool
	}{
		{name: "context"},
		{name: "StripPrefix", strip: true},
		{name: "protected", protected: true},
		{name: "SPA", spa: true},
		{name: "management port outside a Service", management: true},
		{name: "route infers context", infer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var paths []string
			backend := "/uaa/actuator"
			if tc.strip {
				backend = "/actuator"
			}
			addr, port := podServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.ContentLength != 0 || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Errorf("unexpected probe method, body or credentials")
				}
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				for _, banned := range indexOnly {
					if strings.Contains(strings.ToLower(r.URL.Path), banned.name) {
						t.Errorf("requested %q", r.URL.Path)
					}
				}
				if tc.protected {
					w.WriteHeader(401)
					return
				}
				if tc.spa {
					io.WriteString(w, "<!doctype html><html><main>Shop</main></html>")
					return
				}
				switch r.URL.Path {
				case backend:
					io.WriteString(w, `{"_links":{"self":{"href":"/index"},"env":{"href":"/env"},"heapdump":{"href":"/never"},"some-other-link":{"href":"/not-kept"}}}`)
				case backend + "/env":
					io.WriteString(w, `{"activeProfiles":[],"propertySources":[{"name":"systemEnvironment","properties":{"DB_PASSWORD":{"value":"fixture-only-value"}}}]}`)
				default:
					http.NotFound(w, r)
				}
			}), false)
			now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
			result, err := Scan(t.Context(), Input{Reader: fixture(t, addr, port, tc.strip, tc.management, tc.infer), Prober: NewDirectProber(netguard.Policy{}), Now: now})
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(paths) == 0 || !controlPattern.MatchString(paths[0]) {
				t.Fatalf("missing first control request: %v", paths)
			}
			var critical, index []Finding
			for _, f := range result.Findings {
				if f.Category == CategoryEndpoint && f.Severity == Critical {
					critical = append(critical, f)
				}
				if f.Rule == "actuator-heapdump" {
					index = append(index, f)
				}
				if _, ok := AdviceFor(f.Rule); !ok {
					t.Errorf("missing advice for %s", f.Rule)
				}
			}
			if tc.protected || tc.spa || tc.management {
				if len(critical)+len(index) != 0 {
					t.Fatalf("unexpected findings: %+v", result.Findings)
				}
				if tc.management && (!hasGap(result, "management_port_not_served") || slices.Contains(paths, backend+"/env")) {
					t.Fatalf("management port had no coverage gap or was probed: %+v, %v", result.Gaps, paths)
				}
				return
			}
			if len(critical) != 1 || len(index) != 1 {
				t.Fatalf("unexpected findings: %+v", result.Findings)
			}
			if critical[0].Rule != "actuator-env" || critical[0].Object.Kind != "Deployment" || critical[0].Object.Name != "auth" ||
				critical[0].Endpoint.Path != backend+"/env" || critical[0].Endpoint.PublicPath != "/uaa/actuator/env" ||
				!slices.Equal(critical[0].Rotate, []ObjectRef{{Kind: "Secret", Namespace: "shop", Name: "auth-password"}}) ||
				!slices.Equal(critical[0].Endpoint.Via, []ObjectRef{{Kind: "Service", Namespace: "shop", Name: "gateway"}, {Kind: "Service", Namespace: "shop", Name: "auth"}}) {
				t.Fatalf("unexpected finding: %+v (%+v)", critical[0], critical[0].Endpoint)
			}
			if index[0].Confirmed || index[0].Severity != High || !slices.Contains(index[0].Evidence, "listed in the index, not requested") {
				t.Fatalf("bad index-only finding: %+v", index[0])
			}
			data, _ := json.Marshal(result)
			for _, forbidden := range []string{"fixture-only-value", "some-other-link", "not-kept", "pull-only"} {
				if strings.Contains(string(data), forbidden) {
					t.Fatalf("retained %q", forbidden)
				}
			}
			for _, code := range []string{"read_forbidden", "not_served", "gateway_forwarding_port", "images_not_scanned"} {
				if !hasGap(result, code) {
					t.Errorf("missing gap %q", code)
				}
			}
		})
	}
}

func hasGap(result Result, code string) bool {
	return slices.ContainsFunc(result.Gaps, func(g Gap) bool { return g.Code == code })
}

type proxyFixture func(context.Context, string, int) (int, []byte, error)

func (f proxyFixture) Get(ctx context.Context, p string, n int) (int, []byte, error) {
	return f(ctx, p, n)
}

func TestProxyProbe(t *testing.T) {
	for _, tc := range []string{"ok", "forbidden", "unverified", "loopback", "login", "spoofed-control"} {
		t.Run(tc, func(t *testing.T) {
			calls := 0
			prober := NewProxyProber(proxyFixture(func(ctx context.Context, path string, maxBytes int) (int, []byte, error) {
				calls++
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 3*time.Second || maxBytes != 8192 ||
					!strings.HasPrefix(path, "/api/v1/namespaces/shop/services/http:auth:8080/proxy/") {
					t.Errorf("wrong request: %s, %d", path, maxBytes)
				}
				switch tc {
				case "forbidden":
					return 403, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "services/proxy"}, "auth", errors.New("denied"))
				case "login":
					return 302, nil, nil
				case "spoofed-control":
					return 200, []byte(`{"propertySources":[{"name":"test"}]}`), nil
				}
				switch {
				case strings.HasSuffix(path, "/uaa/actuator/env"):
					return 200, []byte(`{"propertySources":[{"name":"test"}]}`), nil
				default:
					return 404, nil, nil
				}
			}))
			addr := "10.2.3.4"
			if tc == "loopback" {
				addr = "127.0.0.1"
			}
			reader := fixture(t, addr, 8080, false, false, false)
			wrapped := fixtureReader(func(ctx context.Context, path string, query url.Values) ([]byte, error) {
				if tc == "unverified" && strings.Contains(path, "/endpoints/auth") {
					return []byte(`{"subsets":[]}`), nil
				}
				return reader(ctx, path, query)
			})
			result, err := Scan(t.Context(), Input{Reader: wrapped, Prober: prober})
			if err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "ok":
				if !slices.ContainsFunc(result.Findings, func(f Finding) bool { return f.Rule == "actuator-env" && f.Confirmed }) {
					t.Fatal("missing proxy evidence")
				}
			case "forbidden", "unverified":
				if !hasGap(result, "not_probed") {
					t.Fatalf("missing coverage gap: %+v", result.Gaps)
				}
				if tc == "unverified" && calls != 0 {
					t.Fatal("unverified proxy destination was requested")
				}
			case "loopback":
				if calls != 0 || !hasGap(result, "probe_target_refused") {
					t.Fatal("loopback target was checked")
				}
			case "login", "spoofed-control":
				if slices.ContainsFunc(result.Findings, func(f Finding) bool { return f.Category == CategoryEndpoint }) {
					t.Fatal("a control response was treated as a fingerprint")
				}
				if tc == "login" && calls != 1 {
					t.Fatalf("requests after redirect: %d", calls)
				}
			}
		})
	}
}

func TestStrictProbePathAndAddress(t *testing.T) {
	var calls int
	prober := NewProxyProber(proxyFixture(func(context.Context, string, int) (int, []byte, error) {
		calls++
		return 404, nil, nil
	}))
	plan := &probePlan{
		target: Target{Namespace: "shop", Service: "auth", Port: 8080, Addrs: []string{"10.3.2.1"}},
		base:   "/uaa", actuatorBase: "/uaa/actuator", control: "/k9w-control-0123456789abcdef0123456789abcdef",
		proxySafe: true, readEndpoints: func(context.Context) bool { return true },
		apiAddrs: map[netip.Addr]bool{netip.MustParseAddr("10.1.2.3"): true},
	}
	ctx := context.WithValue(t.Context(), probeScopeKey{}, plan)
	for _, path := range []string{
		"/uaa/actuator/heapdump", "/uaa/actuator/HeapDump", "/uaa/actuator/threaddump", "/uaa/actuator/logfile",
		"/uaa/actuator/shutdown", "/uaa/actuator/restart", "/uaa/actuator/refresh",
		"/uaa/actuator/foo/../env", "/uaa/%2e%2e/actuator/env", "/uaa/actuator/%68eapdump",
		"/uaa/actuator/env;heapdump", "/uaa/actuator/env?x=y", "/uaa//actuator/env",
		"/k9w-control-0123456789abcdef0123456789abcdee", "/uaa/actuator/env",
	} {
		target := plan.target
		target.Path = path
		if _, err := prober.Probe(ctx, target); !errors.Is(err, errUnsafeTarget) {
			t.Errorf("%q: %v", path, err)
		}
	}
	for _, prefix := range []string{"/heapDump", "/TH readdump", "/logfile/aaa", "/aa/restart", "/refresh", "/shutdown", "/actuator%2fheapdump", "/..", "/heapdump;abc", "/heapdump.", "//", "/http://shop"} {
		plan.actuatorBase = prefix
		target := plan.target
		target.Path = plan.control
		if _, err := prober.Probe(ctx, target); !errors.Is(err, errUnsafeTarget) {
			t.Errorf("prefix %q: %v", prefix, err)
		}
	}
	plan.actuatorBase = "/uaa/actuator"
	for _, host := range []string{"shop.default.svc", "127.0.0.1", "2130706433", "::ffff:127.0.0.1", "::1", "fe80::1", "169.254.169.254", "fd00:ec2::254", "10.1.2.3", "64:ff9b::a01:203", "0.0.0.0", "224.0.0.2"} {
		plan.target.Addrs = []string{"10.3.2.1", host}
		target := plan.target
		target.Path = plan.control
		if _, err := prober.Probe(ctx, target); !errors.Is(err, errUnsafeTarget) {
			t.Errorf("address %q: %v", host, err)
		}
	}
	target := plan.target
	target.Path = "/uaa/actuator"
	if _, err := prober.Probe(t.Context(), target); !errors.Is(err, errUnsafeTarget) {
		t.Errorf("unscoped request: %v", err)
	}
	if calls != 0 {
		t.Fatal("refused path reached the getter")
	}
}

func TestDirectTLSLimitAndRedirect(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	addr, port := podServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/actuator/env":
			io.WriteString(w, strings.Repeat(" ", maxProbeBytes)+`{"propertySources":[]}`)
		case "/actuator/mappings":
			http.Redirect(w, r, "/actuator/heapdump", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}), true)
	plan := &probePlan{target: Target{Namespace: "shop", Service: "auth", Port: 443, TLS: true, Addrs: []string{addr}},
		backendPort: port, actuatorBase: "/actuator", control: "/k9w-control-0123456789abcdef0123456789abcdef"}
	ctx := context.WithValue(t.Context(), probeScopeKey{}, plan)
	prober := NewDirectProber(netguard.Policy{AllowLoopback: true, Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}})
	for _, tc := range []struct {
		path   string
		status int
	}{{plan.control, 404}, {"/actuator/env", 200}, {"/actuator/mappings", 302}} {
		target := plan.target
		target.Path = tc.path
		o, err := prober.Probe(ctx, target)
		if err != nil || o.Status != tc.status || o.Fingerprint != "" {
			t.Fatalf("status/read cap: %+v, %v", o, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(seen, []string{plan.control, "/actuator/env", "/actuator/mappings"}) {
		t.Fatalf("unexpected requests: %v", seen)
	}
}

func TestScanMissingInventory(t *testing.T) {
	if _, err := Scan(t.Context(), Input{}); !errors.Is(err, errInventory) {
		t.Fatal(err)
	}
	denied := fixtureReader(func(context.Context, string, url.Values) ([]byte, error) { return nil, errors.New("unavailable") })
	if _, err := Scan(t.Context(), Input{Reader: denied}); !errors.Is(err, errInventory) {
		t.Fatal(err)
	}
	pages := fixtureReader(func(_ context.Context, p string, q url.Values) ([]byte, error) {
		if p == coreAPI+"services" {
			return []byte(`{"metadata":{"continue":"same"},"items":[]}`), nil
		}
		if p == coreAPI+"pods" {
			return []byte("invalid"), nil
		}
		return page(), nil
	})
	got, err := Scan(t.Context(), Input{Reader: pages})
	if err != nil || !hasGap(got, "incomplete_inventory") || !hasGap(got, "invalid_inventory") || !hasGap(got, "not_probed") {
		t.Fatalf("partial inventory: %+v, %v", got, err)
	}
}

func TestLegacyEndpointsAndHostNetwork(t *testing.T) {
	reader := fixtureReader(func(_ context.Context, _ string, _ url.Values) ([]byte, error) {
		return []byte(`{"subsets":[{"addresses":[{"ip":"10.1.2.3","targetRef":{"kind":"Pod","name":"auth"}}],"ports":[{"name":"web","port":8080}]}]}`), nil
	})
	newPod := func(host bool) *pod {
		var p pod
		json.Unmarshal([]byte(`{"metadata":{"name":"auth","namespace":"shop"},"status":{"podIP":"10.1.2.3"},"spec":{"hostNetwork":`+strconv.FormatBool(host)+`}}`), &p)
		return &p
	}
	inv := inventory{reader: reader, pods: map[namespaced]*pod{{"shop", "auth"}: newPod(true)}}
	plan := &probePlan{target: Target{Namespace: "shop", Service: "auth", Addrs: []string{"10.1.2.3"}}, backendPort: 8080,
		portName: "web", workload: ObjectRef{Kind: "Pod", Namespace: "shop", Name: "auth"}}
	if inv.verifyLegacyEndpoints(t.Context(), plan) {
		t.Fatal("hostNetwork accepted")
	}
	inv.pods[namespaced{"shop", "auth"}] = newPod(false)
	if !inv.verifyLegacyEndpoints(t.Context(), plan) {
		t.Fatal("verified pod rejected")
	}
	for _, tc := range []struct {
		ip   string
		port int
	}{{"10.1.2.4", 8080}, {"10.1.2.3", 8081}} {
		plan.target.Addrs = []string{tc.ip}
		plan.backendPort = tc.port
		if inv.verifyLegacyEndpoints(t.Context(), plan) {
			t.Fatal("unlisted socket accepted")
		}
	}
}

type observeFixture func(context.Context, Target) (Observation, error)

func (p observeFixture) Probe(ctx context.Context, t Target) (Observation, error) { return p(ctx, t) }

func TestStableWorkloadIDAndSkip(t *testing.T) {
	base := fixture(t, "10.5.5.5", 8080, false, false, false)
	prober := observeFixture(func(_ context.Context, t Target) (Observation, error) {
		if t.Path == "/uaa/actuator/env" {
			return Observation{Status: 200, Fingerprint: "actuator-property-sources"}, nil
		}
		return Observation{Status: 404}, nil
	})
	getID := func(reader Reader) string {
		result, err := Scan(t.Context(), Input{Reader: reader, Prober: prober})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range result.Findings {
			if f.Rule == "actuator-env" {
				return f.ID
			}
		}
		t.Fatal("missing endpoint finding")
		return ""
	}
	before := getID(base)
	after := getID(fixtureReader(func(ctx context.Context, p string, q url.Values) ([]byte, error) {
		b, err := base(ctx, p, q)
		return []byte(strings.ReplaceAll(string(b), "auth-1", "auth-2")), err
	}))
	if before != after {
		t.Fatal("endpoint ID changed when its Pod was replaced")
	}
	result, err := Scan(t.Context(), Input{Reader: base, Prober: prober, SkipNamespaces: []string{"shop"}})
	if err != nil || result.Checked["probes"] != 0 {
		t.Fatalf("skipped namespace was probed: %v, %v", result.Checked, err)
	}
}

func TestProberConcurrencyAndRate(t *testing.T) {
	started := make(chan time.Time, 8)
	release := make(chan struct{})
	prober := NewProxyProber(proxyFixture(func(ctx context.Context, _ string, _ int) (int, []byte, error) {
		started <- time.Now()
		select {
		case <-release:
			return 404, nil, nil
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		}
	}))
	scope := func(n int) *probePlan {
		control := "/k9w-control-0123456789abcdef0123456789abcdef"
		return &probePlan{target: Target{Path: control, Namespace: "shop", Service: "auth", Port: 80, Addrs: []string{"10.2.3.4"}},
			workload: ObjectRef{Kind: "Deployment", Name: "auth-" + strconv.Itoa(n)}, control: control, proxySafe: true,
			readEndpoints: func(context.Context) bool { return true }}
	}
	var workers sync.WaitGroup
	for n := range 8 {
		workers.Go(func() {
			plan := scope(n)
			ctx := context.WithValue(t.Context(), probeScopeKey{}, plan)
			if _, err := prober.Probe(ctx, plan.target); err != nil {
				t.Error(err)
			}
		})
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for range 4 {
		select {
		case <-started:
		case <-timer.C:
			close(release)
			workers.Wait()
			t.Fatal("requests never reached the concurrency limit")
		}
	}
	select {
	case <-started:
		t.Error("more than four concurrent probe requests")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	workers.Wait()
	for len(started) > 0 {
		<-started
	}
	start := time.Now()
	for range 6 {
		plan := scope(20)
		ctx := context.WithValue(t.Context(), probeScopeKey{}, plan)
		if _, err := prober.Probe(ctx, plan.target); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(start) < time.Second {
		t.Fatal("a workload received more than five requests in one second")
	}
}
