package secscan

import (
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
)

func TestSpringRoutes(t *testing.T) {
	tests := []struct {
		name, configKey, data string
		env                   []envVar
		inside, outside       string
		uncertain             bool
	}{
		{name: "profile YAML", configKey: "application.yml", data: `spring:
  cloud:
    gateway:
      routes:
      - uri: lb://shop
        predicates: [Path=/inactive/**]
---
spring:
  config:
    activate:
      on-profile: shop
  cloud:
    gateway:
      server:
        webflux:
          routes:
          - uri: http://${AUTH_HOST:auth}:8080
            predicates:
            - name: Path
              args:
                patterns: [/other/**, /uaa/**]
            filters:
            - name: StripPrefix
              args:
                parts: 1
`, env: []envVar{{Name: "SPRING_PROFILES_ACTIVE", Value: "shop"}, {Name: "AUTH_HOST", Value: "auth.shop.svc.cluster.local"}}, inside: "/actuator/env", outside: "/other/actuator/env"},
		{name: "properties", configKey: "application.properties", data: `spring.cloud.gateway.routes[0].uri: http://auth:8080
spring.cloud.gateway.routes[0].predicates[0] = Path=/uaa/**
spring.cloud.gateway.routes[0].filters[0] = PrefixPath=/internal
`, inside: "/internal/uaa/actuator/env", outside: "/uaa/actuator/env"},
		{name: "environment", env: []envVar{
			{Name: "SPRING_CLOUD_GATEWAY_SERVER_WEBFLUX_ROUTES_0_URI", Value: "http://auth:8080"},
			{Name: "SPRING_CLOUD_GATEWAY_SERVER_WEBFLUX_ROUTES_0_PREDICATES_0", Value: "Path=/uaa/**, /other/**"},
			{Name: "SPRING_CLOUD_GATEWAY_SERVER_WEBFLUX_ROUTES_0_FILTERS_0", Value: "RewritePath=/uaa/(?<tail>.*), /$\\{tail}"},
		}, inside: "/actuator/env", outside: "/uaa/actuator/env"},
		{name: "JSON", env: []envVar{{Name: "SPRING_APPLICATION_JSON", Value: `{"spring":{"cloud":{"gateway":{"routes":[{"uri":"http://auth:8080","predicates":["Path=/status"],"filters":["SetPath=/actuator/env"]}]}}}}`}}, inside: "/actuator/env", outside: "/status"},
		{name: "templates", configKey: "application.properties", data: `spring.cloud.gateway.routes[0].uri=lb://auth
spring.cloud.gateway.routes[0].predicates[0]=Path=/manage/{id}
spring.cloud.gateway.routes[0].filters[0]=SetPath=/actuator/{id}
`, inside: "/actuator/env", outside: "/manage/env"},
		{name: "unknown filter", configKey: "application.properties", data: `spring.cloud.gateway.routes[0].uri=http://auth:8080
spring.cloud.gateway.routes[0].predicates[0]=Path=/uaa/**
spring.cloud.gateway.routes[0].filters[0]=CustomFilter=active
`, inside: "/actuator/env", uncertain: true},
		{name: "unsupported source", configKey: "application.properties", data: `spring.cloud.gateway.routes[0].uri=http://${MISSING}
spring.cloud.gateway.routes[0].predicates[0]=Path=/uaa/**
`, uncertain: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cm := &configMap{Data: map[string]string{tc.configKey: tc.data}}
			cfg := parseSpring(container{Env: tc.env}, map[string]*configMap{"app": cm}, map[string]bool{"app": true}, "shop")
			if cfg.unknown != tc.uncertain || !cfg.gateway {
				t.Fatalf("configuration: %+v", cfg)
			}
			if tc.inside == "" {
				return
			}
			var found bool
			for _, r := range cfg.routes {
				if r.to.name != "auth" || r.to.ns != "shop" {
					continue
				}
				for _, m := range r.paths {
					e := edge{match: m, changes: r.filters}
					if outside, ok := e.publicPath(tc.inside); ok && outside == tc.outside {
						found = true
					}
				}
			}
			if (tc.outside != "") != found {
				t.Fatalf("route not mapped: %+v", cfg.routes)
			}
		})
	}
}

func serviceFixture(name, kind string, port int) service {
	var s service
	s.Metadata.Name, s.Metadata.Namespace = name, "shop"
	s.Spec.Type = kind
	s.Spec.Ports = []servicePort{{Name: "http", Port: port}}
	return s
}

func TestIngressExposure(t *testing.T) {
	for _, tc := range []struct {
		name, annotation, paths, in, out string
		exposed                          Exposure
	}{
		{"prefix", "", `{"path":"/uaa","pathType":"Prefix","backend":{"service":{"name":"auth","port":{"number":8080}}}}`, "/uaa/actuator/env", "/uaa/actuator/env", ExposurePublic},
		{"segment match", "", `{"path":"/uaa","pathType":"Prefix","backend":{"service":{"name":"auth","port":{"number":8080}}}}`, "/uaaa/actuator/env", "", ExposureCluster},
		{"exact", "", `{"path":"/uaa","pathType":"Exact","backend":{"service":{"name":"auth","port":{"number":8080}}}}`, "/uaa/actuator/env", "", ExposureCluster},
		{"regex rewrite", `"nginx.ingress.kubernetes.io/rewrite-target":"/$2","nginx.ingress.kubernetes.io/use-regex":"true"`, `{"path":"/uaa(/|$)(.*)","pathType":"ImplementationSpecific","backend":{"service":{"name":"auth","port":{"name":"http"}}}}`, "/actuator/env", "/uaa/actuator/env", ExposurePublic},
		{"snippet", `"nginx.ingress.kubernetes.io/server-snippet":"location ^~ /uaa/actuator/ { return 404; }"`, `{"path":"/uaa","pathType":"Prefix","backend":{"service":{"name":"auth","port":{"number":8080}}}}`, "/uaa/actuator/env", "/uaa/actuator/env", ExposurePossible},
		{"default backend", "", "", "/.git/HEAD", "/.git/HEAD", ExposurePublic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ing ingress
			input := `{"metadata":{"name":"edge","namespace":"shop","annotations":{` + tc.annotation + `}},"spec":{"rules":[{"host":"shop.invalid","http":{"paths":[` + tc.paths + `]}}]}}`
			if tc.paths == "" {
				input = `{"metadata":{"name":"edge","namespace":"shop"},"spec":{"defaultBackend":{"service":{"name":"auth","port":{"name":"http"}}}}}`
			}
			if err := json.Unmarshal([]byte(input), &ing); err != nil {
				t.Fatal(err)
			}
			inv := inventory{services: map[namespaced]service{{"shop", "auth"}: serviceFixture("auth", "ClusterIP", 8080)}, ingresses: []ingress{ing}}
			got := buildExposure(&inv, nil).exposure(numberedService{namespaced{"shop", "auth"}, 8080}, tc.in)
			if got.exposure != tc.exposed || got.path != tc.out {
				t.Fatalf("exposure = %+v, gaps = %+v", got, inv.gaps)
			}
			if tc.name == "snippet" && !strings.Contains(strings.Join(got.evidence, " "), "may block") {
				t.Fatal("missing snippet evidence")
			}
		})
	}
}

func TestHTTPRouteExposure(t *testing.T) {
	const route = `{"metadata":{"name":"public","namespace":"shop"},
"spec":{"parentRefs":[{"name":"edge"}],"rules":[{"matches":[{"path":{"type":"PathPrefix","value":"/public"}}],
"filters":[{"type":"URLRewrite","urlRewrite":{"path":{"type":"ReplacePrefixMatch","replacePrefixMatch":"/internal"}}}],
"backendRefs":[{"name":"auth","port":8080}]}]},
"status":{"parents":[{"parentRef":{"name":"edge"},"conditions":[{"type":"Accepted","status":"True"},{"type":"ResolvedRefs","status":"True"}]}]}}`
	for _, accepted := range []bool{true, false} {
		var r httpRoute
		v := route
		if !accepted {
			v = strings.Replace(route, `"status":"True"`, `"status":"False"`, 1)
		}
		if err := json.Unmarshal([]byte(v), &r); err != nil {
			t.Fatal(err)
		}
		inv := inventory{services: map[namespaced]service{{"shop", "auth"}: serviceFixture("auth", "ClusterIP", 8080)}, httpRoutes: []httpRoute{r}}
		got := buildExposure(&inv, nil).exposure(numberedService{namespaced{"shop", "auth"}, 8080}, "/internal/actuator/env")
		want := ExposurePossible
		if accepted {
			want = ExposurePublic
		}
		if got.exposure != want || got.path != "/public/actuator/env" || got.via[0].Kind != "HTTPRoute" {
			t.Fatalf("%+v", got)
		}
		if !accepted && len(inv.gaps) != 1 {
			t.Fatal("unaccepted route should leave a gap")
		}
	}
}

func TestConfigAccessAndAdvice(t *testing.T) {
	var w controller
	if err := json.Unmarshal([]byte(`{"metadata":{"name":"auth","namespace":"shop"},"spec":{"template":{"spec":{
"hostPID":true,"hostIPC":true,"hostNetwork":true,"automountServiceAccountToken":false,"serviceAccountName":"app",
"containers":[{"name":"auth","securityContext":{"privileged":true,"capabilities":{"add":["SYS_ADMIN"]}},"env":[
{"name":"DB_PASSWORD","value":"sensitive-fixture"},{"name":"DB_PASSWORD_FILE","value":"/tmp/password"},
{"name":"ANOTHER_PASSWORD","value":"${DB_PASSWORD}"},{"name":"USE_API_TOKEN","value":"true"},
{"name":"EMPTY_TOKEN","value":""},{"name":"SECRET_REF","valueFrom":{"secretKeyRef":{"name":"auth","key":"token"}}}
]}],
"volumes":[{"hostPath":{}},{"projected":{"sources":[{"serviceAccountToken":{}},{"secret":{"name":"service"}},{"configMap":{"name":"app"}}]}}],
"imagePullSecrets":[{"name":"registry"}]
}}}}`), &w); err != nil {
		t.Fatal(err)
	}
	var cluster binding
	if err := json.Unmarshal([]byte(`{"metadata":{"name":"grant"},"roleRef":{"kind":"ClusterRole","name":"cluster-admin"},"subjects":[
{"kind":"Group","name":"system:authenticated"},{"kind":"User","name":"system:anonymous"},{"kind":"ServiceAccount","name":"app","namespace":"shop"}
]}`), &cluster); err != nil {
		t.Fatal(err)
	}
	ref := object("apps", "Deployment", w.Metadata)
	i := inventory{bindings: []binding{cluster}, networkPoliciesRead: true}
	r := checkRunner{now: time.Now(), inv: &i}
	r.access()
	r.workload(workload{ref, &w.Spec.Template.Spec}, ExposurePublic)
	r.configMap(ObjectRef{Kind: "ConfigMap", Namespace: "shop", Name: "app"}, &configMap{Data: map[string]string{
		"application.yml": "spring:\n  datasource:\n    password: raw-fixture\n", "TOKEN": "abc-token",
	}}, ExposurePublic)
	got := make(map[string]int)
	for _, finding := range r.findings {
		got[finding.Rule]++
		advice, ok := AdviceFor(finding.Rule)
		if !ok || advice.Rule != finding.Rule || advice.Risk == "" || advice.Fix == "" || advice.Sample == "" || advice.Verify == "" {
			t.Errorf("incomplete advice: %+v", advice)
		}
		if finding.Severity == Critical {
			t.Error("configuration became critical")
		}
	}
	for _, rule := range []string{"host-network", "host-pid", "host-ipc", "host-path", "privileged", "dangerous-capability", "run-as-root", "privilege-escalation", "no-network-policy", "strong-account-token"} {
		if got[rule] != 1 {
			t.Errorf("%s: %d", rule, got[rule])
		}
	}
	if got["hardcoded-credential"] != 3 || got["cluster-admin-binding"] != 3 || got["broad-subject-binding"] != 2 {
		t.Fatalf("wrong checks: %v", got)
	}
	creds := configRefs(&w.Spec.Template.Spec, "shop")
	if len(creds) != 3 || slices.ContainsFunc(creds, func(ref ObjectRef) bool { return ref.Name == "registry" }) {
		t.Fatalf("rotate: %v", creds)
	}
	data, _ := json.Marshal(r.findings)
	for _, value := range []string{"sensitive-fixture", "raw-fixture", "abc-token", "/tmp/password"} {
		if strings.Contains(string(data), value) {
			t.Fatalf("stored value %s", value)
		}
	}
	for _, rule := range []string{"image-vulnerabilities", "image-unpinned", "image-mutable-tag", "image-age", "wildcard-binding"} {
		if _, ok := AdviceFor(rule); !ok {
			t.Errorf("missing advice for %s", rule)
		}
	}
	for _, spec := range probeSpecs {
		if _, ok := AdviceFor(spec.rule); !ok {
			t.Errorf("missing advice for %s", spec.rule)
		}
	}
	for _, link := range indexOnly {
		if _, ok := AdviceFor(link.rule); !ok {
			t.Errorf("missing advice for %s", link.rule)
		}
	}
	if _, ok := AdviceFor("unrecognised"); ok {
		t.Error("unexpected advice")
	}
}

func TestImageFindings(t *testing.T) {
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	public := ObjectRef{Kind: "Deployment", Namespace: "shop", Name: "shop"}
	private := ObjectRef{Kind: "Deployment", Namespace: "shop", Name: "worker"}
	refs := map[string][]ObjectRef{"shop:v2": {public, private, public}, "worker:latest": {private}, "database:v1": {private},
		"shop@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {public}}
	highEPSS, lowEPSS := .5, .1
	report := ImageReport{Source: "scanner", Scanned: now, CVEs: []CVE{
		{ID: "CVE-1", Severity: Critical, EPSS: &lowEPSS, Fixed: "v3"},
		{ID: "CVE-2", Severity: Low, EPSS: &highEPSS},
		{ID: "CVE-3", Severity: Medium, KEV: true},
	}}
	images := ImageFindings(refs, map[string]ImageReport{"shop:v2": report, "database:v1": report}, map[ObjectRef]Exposure{public: ExposurePublic}, now)
	if len(images) != 3 {
		t.Fatalf("images: %+v", images)
	}
	for _, f := range images {
		switch f.Image.Ref {
		case "shop:v2":
			if f.Severity != Critical || !f.Confirmed || !maps.Equal(f.Image.Counts, map[string]int{"critical": 1, "low": 1, "medium": 1}) ||
				f.Image.Fixable != 1 || len(f.Image.UsedBy) != 2 {
				t.Fatalf("public image: %+v, %+v", f, f.Image)
			}
			for n, id := range []string{"CVE-3", "CVE-2", "CVE-1"} {
				if f.Image.CVEs[n].ID != id {
					t.Fatalf("sort: %+v", f.Image.CVEs)
				}
			}
		case "database:v1":
			if f.Severity != High || !f.Confirmed {
				t.Fatalf("cluster image: %+v", f)
			}
		case "worker:latest":
			if f.Confirmed || f.Rule != "image-mutable-tag" {
				t.Fatalf("mutable image: %+v", f)
			}
		}
	}
	if imageSeverity(CVE{Severity: High}, ExposurePossible) != Medium || endpointSeverity("actuator-env", ExposureCluster, true) != High ||
		endpointSeverity("actuator-configprops", ExposurePossible, true) != Medium {
		t.Fatal("priority table")
	}
}

func TestFingerprints(t *testing.T) {
	for _, tc := range []struct{ name, match, miss string }{
		{"actuator-property-sources", `{"propertySources":[{"name":"system"}]}`, `{"propertySources":false}`},
		{"actuator-contexts", `{"contexts":{"auth":{"mappings":{}}}}`, `{"contexts":[{"auth":{"mappings":{}}}]}`},
		{"actuator-route-list", `[{"route_id":"auth","predicate":"Path","uri":"lb://auth"}]`, `[{"uri":"lb://auth"}]`},
		{"actuator-links", `{"_links":{"self":{"href":"/actuator"}}}`, `{"_links":{"env":{"href":"/actuator/env"}}}`},
		{"openapi", `{"openapi":"3.1.0","info":{},"paths":{}}`, `{"openapi":"3.1.0","info":{},"paths":[]}`},
		{"jolokia", `{"value":{"agent":"2.0","protocol":"7.2"}}`, `{"value":{"protocol":"7.2"}}`},
		{"git-head", "ref: refs/heads/main\n", "<!doctype html>"},
		{"dotenv", "APP_NAME=shop\nDEMO_TOKEN=test\n", "NAME=shop\n<html>"},
		{"prometheus", "# TYPE example gauge\nexample 1", "example 1"},
		{"swagger-ui", "<link href=swagger-ui.css><script>SwaggerUIBundle({})</script>", "<span>Swagger UI</span>"},
		{"go-pprof-index", "Types of profiles available <a href='/debug/pprof/'>", "/debug/pprof/"},
		{"h2-console", "<title>H2 Console</title><form action='login.do'>", "H2 Console"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ok, _ := fingerprint(tc.name, []byte(tc.match)); !ok {
				t.Error("positive fingerprint missed")
			}
			if ok, _ := fingerprint(tc.name, []byte(tc.miss)); ok {
				t.Error("invalid fingerprint matched")
			}
		})
	}
}

func TestDirectPolicyOverrides(t *testing.T) {
	p := NewDirectProber(netguard.Policy{AllowLoopback: true, Allow: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}, Own: []netip.Addr{netip.MustParseAddr("10.1.1.1")}}).(*guardedProber)
	for _, ip := range []string{"127.0.0.1", "10.1.1.1"} {
		if _, ok := p.allowedAddress([]string{ip}, nil); ok {
			t.Errorf("allowed %s", ip)
		}
	}
	cancel := t.Context()
	key := ObjectRef{Kind: "Deployment", Name: "auth"}
	if err := p.wait(cancel, key); err != nil {
		t.Fatal(err)
	}
	if p.next[key].IsZero() || time.Until(p.next[key]) <= 0 {
		t.Fatal("rate limit was not updated")
	}
	target := Target{Path: "/actuator", Namespace: "shop", Service: "auth", Port: 80, Addrs: []string{"10.1.1.1"}}
	if _, err := p.Probe(t.Context(), target); !errors.Is(err, errUnsafeTarget) {
		t.Fatal(err)
	}
}

func TestDefaultBindings(t *testing.T) {
	bind := func(kind, ns, name string) ObjectRef { return ObjectRef{Kind: kind, Namespace: ns, Name: name} }
	admin := ObjectRef{Kind: "ClusterRole", Name: "cluster-admin"}
	info := "kubeadm:bootstrap-signer-clusterinfo"
	for _, tc := range []struct {
		name      string
		ref, role ObjectRef
		subject   subject
		want      bool
	}{
		{"masters", bind("ClusterRoleBinding", "", "cluster-admin"), admin, subject{Kind: "Group", Name: "system:masters"}, true},
		{"added subject", bind("ClusterRoleBinding", "", "cluster-admin"), admin, subject{Kind: "User", Name: "eve"}, false},
		{"other name", bind("ClusterRoleBinding", "", "ops"), admin, subject{Kind: "Group", Name: "system:masters"}, false},
		{"kubeadm", bind("ClusterRoleBinding", "", "kubeadm:cluster-admins"), admin, subject{Kind: "Group", Name: "kubeadm:cluster-admins"}, true},
		{"cluster-info", bind("RoleBinding", "kube-public", info), ObjectRef{Kind: "Role", Name: info}, subject{Kind: "User", Name: "system:anonymous"}, true},
		{"cluster-info with another role", bind("RoleBinding", "kube-public", info), admin, subject{Kind: "User", Name: "system:anonymous"}, false},
		{"scheduler", bind("ClusterRoleBinding", "", "system:kube-scheduler"), ObjectRef{Kind: "ClusterRole", Name: "system:kube-scheduler"}, subject{Kind: "User", Name: "system:kube-scheduler"}, true},
		{"controller", bind("ClusterRoleBinding", "", "system:controller:job-controller"), ObjectRef{Kind: "ClusterRole", Name: "system:controller:job-controller"}, subject{Kind: "ServiceAccount", Namespace: "kube-system", Name: "job-controller"}, true},
		{"account of an application", bind("ClusterRoleBinding", "", "system:controller:job-controller"), ObjectRef{Kind: "ClusterRole", Name: "system:controller:job-controller"}, subject{Kind: "ServiceAccount", Namespace: "shop", Name: "job-controller"}, false},
		{"default name, admin role", bind("ClusterRoleBinding", "", "system:kube-scheduler"), admin, subject{Kind: "User", Name: "system:kube-scheduler"}, false},
		{"everyone", bind("ClusterRoleBinding", "", "system:discovery"), ObjectRef{Kind: "ClusterRole", Name: "system:discovery"}, subject{Kind: "Group", Name: "system:authenticated"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := defaultBinding(tc.ref, tc.role, tc.subject); got != tc.want {
				t.Fatalf("defaultBinding = %v", got)
			}
		})
	}
	var b binding
	if err := json.Unmarshal([]byte(`{"metadata":{"name":"cluster-admin"},"roleRef":{"kind":"ClusterRole","name":"cluster-admin"},"subjects":[{"kind":"Group","name":"system:masters"},{"kind":"User","name":"eve"}]}`), &b); err != nil {
		t.Fatal(err)
	}
	r := checkRunner{now: time.Now(), inv: &inventory{bindings: []binding{b}}}
	r.access()
	if len(r.findings) != 1 || !strings.Contains(r.findings[0].Evidence[0], "eve") {
		t.Fatalf("findings: %+v", r.findings)
	}
}
