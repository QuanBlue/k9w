package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

type mapDescribeSource struct {
	gets  map[string]Object
	lists map[string][]Object
	errs  map[string]error
}

func (m *mapDescribeSource) get(gvr GVR, ns, name string) (Object, error) {
	k := gvr.Resource + "/" + ns + "/" + name
	if err, ok := m.errs[k]; ok {
		return nil, err
	}
	if obj, ok := m.gets[k]; ok {
		return obj, nil
	}
	return nil, errNoSource
}

func (m *mapDescribeSource) list(gvr GVR, ns string, _ Selectors, fn func(Object)) error {
	k := gvr.Resource + "/" + ns
	if err, ok := m.errs[k]; ok {
		return err
	}
	if items, ok := m.lists[k]; ok {
		for _, it := range items {
			fn(it)
		}
		return nil
	}
	return errNoSource
}

func TestDescribeHelpersAndClientFlow(t *testing.T) {
	// num: json.Number float fallback, float64, int64, int
	if got := num(map[string]any{"n": json.Number("3.5")}, "n"); got != 3 {
		t.Fatalf("num float json.Number = %d, want 3", got)
	}
	if got := num(map[string]any{"n": float64(7)}, "n"); got != 7 {
		t.Fatalf("num float64 = %d, want 7", got)
	}
	if got := num(map[string]any{"n": int64(9)}, "n"); got != 9 {
		t.Fatalf("num int64 = %d, want 9", got)
	}
	if got := num(map[string]any{"n": int(11)}, "n"); got != 11 {
		t.Fatalf("num int = %d, want 11", got)
	}

	// scalar: nil, []any, map[string]any
	if got := scalar(nil); got != "<nil>" {
		t.Fatalf("scalar(nil) = %q", got)
	}
	if got := scalar([]any{"a", 1}); got != "[a 1]" {
		t.Fatalf("scalar(slice) = %q", got)
	}
	if got := scalar(map[string]any{"b": 2, "a": 1}); got != "map[a:1 b:2]" {
		t.Fatalf("scalar(map) = %q", got)
	}

	// boolPtr unset
	if got := boolPtr(map[string]any{}, "missing"); got != "<unset>" {
		t.Fatalf("boolPtr missing = %q", got)
	}

	// shorten
	if got := shorten("hello", 10); got != "hello" {
		t.Fatalf("shorten short = %q", got)
	}
	if got := shorten("hello world", 5); got != "hello..." {
		t.Fatalf("shorten long = %q", got)
	}

	// secretSizes invalid base64
	sizes := secretSizes(Object{"data": map[string]any{"bad": "!!!not-b64!!!"}})
	if sizes["bad"] != -1 {
		t.Fatalf("secretSizes invalid = %d, want -1", sizes["bad"])
	}

	// base64Len padding
	if base64Len("YQ==") != 1 || base64Len("YWI=") != 2 || base64Len("YWJj") != 3 {
		t.Fatalf("base64Len unexpected: %d %d %d", base64Len("YQ=="), base64Len("YWI="), base64Len("YWJj"))
	}

	// smartLabelFor / titleWord / camelSplit edge cases
	if got := smartLabelFor("CIDRs"); got != "CIDRs" {
		t.Fatalf("smartLabelFor(CIDRs) = %q", got)
	}
	if got := titleWord(""); got != "" {
		t.Fatalf("titleWord empty = %q", got)
	}
	if got := camelSplit("\xff"); len(got) != 1 || got[0] != "\xff" {
		t.Fatalf("camelSplit invalid utf8 = %v", got)
	}
	if got := camelSplit("v1Beta"); len(got) != 3 || got[1] != "1" {
		t.Fatalf("camelSplit digits = %v", got)
	}

	// controllerUID missing
	if controllerUID(Object{"metadata": map[string]any{}}) != "" {
		t.Fatal("controllerUID should be empty")
	}

	// statusMessage non-StatusError
	if got := statusMessage(errors.New("boom")); got != "boom" {
		t.Fatalf("statusMessage = %q", got)
	}

	// qtyString invalid & labelSelector/selectorString errors
	if got := qtyString("not-a-qty"); got != "not-a-qty" {
		t.Fatalf("qtyString invalid = %q", got)
	}
	if got := formatLabelSelector(func() {}); got != "<error>" {
		t.Fatalf("formatLabelSelector bad marshal = %q", got)
	}
	if got := formatLabelSelector("not-an-object"); got != "<error>" {
		t.Fatalf("formatLabelSelector bad unmarshal = %q", got)
	}
	if _, err := selectorString("bad"); err == nil {
		t.Fatal("expected selectorString unmarshal error")
	}
	if _, err := selectorString(map[string]any{"matchExpressions": []any{map[string]any{"key": "a", "operator": "Bogus"}}}); err == nil {
		t.Fatal("expected selectorString invalid operator error")
	}

	// noSource.get
	if _, err := (noSource{}).get(gvrPods, "default", "x"); err != errNoSource {
		t.Fatalf("noSource.get err = %v", err)
	}

	// renderDescribe nil loc, events with StatusError, >maxEvents, Series, FieldPath, multiline annotations, multiple labels
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-5 * time.Minute).Format(time.RFC3339)
	evs := make([]ObjectEvent, maxEvents+2)
	for i := range evs {
		evs[i] = ObjectEvent{
			Type:           "Normal",
			Reason:         fmt.Sprintf("R%d", i),
			Message:        "hello",
			FirstTimestamp: ts,
			LastTimestamp:  now.Add(time.Duration(i-maxEvents-5) * time.Second).Format(time.RFC3339),
		}
	}
	evs[len(evs)-1].Series = &struct {
		Count            int64  `json:"count"`
		LastObservedTime string `json:"lastObservedTime"`
	}{Count: 4, LastObservedTime: ts}
	evs[len(evs)-1].InvolvedObject.FieldPath = "spec.containers{app}"

	longAnn := strings.Repeat("x", maxAnnotationLen+10)
	obj := Object{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name":      "cm",
			"namespace": "default",
			"labels":    map[string]any{"a": "1", "b": "2"},
			"annotations": map[string]any{
				"short": "val",
				"long":  longAnn + "\nline2",
			},
		},
	}
	out := renderDescribe(obj, describeOptions{now: now, events: evs, withEvents: true})
	for _, want := range []string{"a=1", "b=2", "long:", "...", "line2", "(x4 over", "spec.containers{app}: hello"} {
		if !strings.Contains(out, want) {
			t.Errorf("renderDescribe missing %q in:\n%s", want, out)
		}
	}
	outErr := renderDescribe(obj, describeOptions{
		now:        now,
		eventsErr:  &StatusError{Code: 403, Reason: "Forbidden", Message: "denied"},
		withEvents: true,
	})
	if !strings.Contains(outErr, "cannot list events: denied") {
		t.Fatalf("eventsErr output = %s", outErr)
	}

	// Client.DescribeHiding: HPA v1->v2 upgrade, error path, mirror pod + node events, clientSource.get/list
	var gotEvents int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/apis/autoscaling/v2/namespaces/default/horizontalpodautoscalers/web":
			_, _ = io.WriteString(w, `{"apiVersion":"autoscaling/v2","kind":"HorizontalPodAutoscaler","metadata":{"name":"web","namespace":"default"},"spec":{"scaleTargetRef":{"kind":"Deployment","name":"web"},"maxReplicas":5}}`)
		case r.URL.Path == "/api/v1/namespaces/default/pods/missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"not found"}`)
		case r.URL.Path == "/api/v1/namespaces/default/pods/mirror":
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"mirror","namespace":"default","uid":"u1","annotations":{"kubernetes.io/config.mirror":"m-uid"}}}`)
		case r.URL.Path == "/api/v1/nodes/n1":
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1","uid":"n-uid"}}`)
		case r.URL.Path == "/apis/coordination.k8s.io/v1/namespaces/kube-node-lease/leases/n1":
			_, _ = io.WriteString(w, `{"apiVersion":"coordination.k8s.io/v1","kind":"Lease","metadata":{"name":"n1","namespace":"kube-node-lease"},"spec":{"holderIdentity":"n1"}}`)
		case r.URL.Path == "/api/v1/namespaces/default/events":
			gotEvents++
			_, _ = io.WriteString(w, `{"items":[{"type":"Normal","reason":"Started","message":"ok"}]}`)
		case r.URL.Path == "/api/v1/events":
			if strings.Contains(r.URL.RawQuery, "fail") {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","code":500,"message":"err"}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[{"type":"Normal","reason":"NodeReady","message":"ready"}]}`)
		case r.URL.Path == "/api/v1/pods":
			_, _ = io.WriteString(w, `{"items":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"nope"}`)
		}
	}))
	defer srv.Close()

	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	hpaOut, err := c.DescribeHiding(context.Background(), GVR{"autoscaling", "v1", "horizontalpodautoscalers"}, "default", "web", nil)
	if err != nil || !strings.Contains(hpaOut, "Reference:") {
		t.Fatalf("HPA DescribeHiding = %q err=%v", hpaOut, err)
	}
	if _, err := c.DescribeHiding(context.Background(), gvrPods, "default", "missing", nil); err == nil {
		t.Fatal("expected error for missing pod")
	}
	podOut, err := c.DescribeHiding(context.Background(), gvrPods, "default", "mirror", nil)
	if err != nil || !strings.Contains(podOut, "Started") || gotEvents == 0 {
		t.Fatalf("mirror pod Describe = %q err=%v", podOut, err)
	}
	nodeOut, err := c.DescribeHiding(context.Background(), GVR{Version: "v1", Resource: "nodes"}, "", "n1", nil)
	if err != nil || !strings.Contains(nodeOut, "HolderIdentity:") || !strings.Contains(nodeOut, "NodeReady") {
		t.Fatalf("node Describe = %q err=%v", nodeOut, err)
	}
	if _, err := c.relatedEvents(context.Background(), Object{"kind": "Node", "metadata": map[string]any{"name": "fail"}}); err == nil {
		t.Fatal("expected relatedEvents error")
	}
}

func TestDescribeCoreResourcesCoverage(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-10 * time.Minute).Format(time.RFC3339)

	// formatEndpointSlices: empty, no ports (>3 + not ready + empty addr), with ports (>3 + mismatched port + not ready)
	if got := formatEndpointSlices(nil, "http", false); got != "<none>" {
		t.Fatalf("formatEndpointSlices nil = %q", got)
	}
	noPortSlice := Object{
		"endpoints": []any{
			map[string]any{"addresses": []any{"10.0.0.1"}},
			map[string]any{"addresses": []any{"10.0.0.2"}, "conditions": map[string]any{"ready": false}},
			map[string]any{"addresses": []any{"10.0.0.3"}},
			map[string]any{"addresses": []any{}},
			map[string]any{"addresses": []any{"10.0.0.5"}},
		},
	}
	if got := formatEndpointSlices([]Object{noPortSlice}, "", false); !strings.Contains(got, "+ 1 more...") {
		t.Fatalf("formatEndpointSlices no ports = %q", got)
	}
	withPortSlice := Object{
		"ports": []any{
			map[string]any{"name": "other", "port": 9090},
			map[string]any{"name": "http", "port": 8080},
		},
		"endpoints": []any{
			map[string]any{"addresses": []any{"10.0.0.1"}},
			map[string]any{"addresses": []any{"10.0.0.2"}, "conditions": map[string]any{"ready": false}},
			map[string]any{"addresses": []any{"10.0.0.3"}},
			map[string]any{"addresses": []any{"10.0.0.4"}},
			map[string]any{"addresses": []any{"10.0.0.5"}},
		},
	}
	if got := formatEndpointSlices([]Object{withPortSlice}, "http", false); !strings.Contains(got, "10.0.0.1:8080") || !strings.Contains(got, "+ 1 more...") {
		t.Fatalf("formatEndpointSlices with ports = %q", got)
	}

	// Service with all optional fields + EndpointSlices
	src := &mapDescribeSource{
		lists: map[string][]Object{
			"endpointslices/default": {withPortSlice},
		},
		gets: map[string]Object{
			"services/default/web": {
				"spec": map[string]any{
					"ports": []any{
						map[string]any{"name": "http", "port": 80},
						map[string]any{"name": "alt", "port": 81},
					},
				},
			},
		},
	}
	svc := Object{
		"apiVersion": "v1",
		"kind":       "Service",
		"metadata":   map[string]any{"name": "web", "namespace": "default"},
		"spec": map[string]any{
			"type":                     "LoadBalancer",
			"ipFamilyPolicy":           "SingleStack",
			"clusterIP":                "10.96.0.1",
			"loadBalancerIP":           "1.2.3.4",
			"externalName":             "example.com",
			"internalTrafficPolicy":    "Cluster",
			"healthCheckNodePort":      31000,
			"loadBalancerSourceRanges": []any{"10.0.0.0/8"},
			"trafficDistribution":      "PreferClose",
			"ports": []any{
				map[string]any{"name": "http", "port": 80, "targetPort": 8080, "protocol": "TCP", "appProtocol": "http"},
			},
		},
		"status": map[string]any{
			"loadBalancer": map[string]any{
				"ingress": []any{
					map[string]any{"ip": "1.2.3.4", "ipMode": "VIP"},
					map[string]any{"hostname": "lb.example.com"},
				},
			},
		},
	}
	out := renderDescribe(svc, describeOptions{now: now, loc: time.UTC, src: src})
	for _, want := range []string{"IP Family Policy:", "Desired LoadBalancer IP:", "External Name:", "1.2.3.4 (VIP), lb.example.com", "AppProtocol:", "Endpoints:", "Internal Traffic Policy:", "HealthCheck NodePort:", "LoadBalancer Source Ranges:", "Traffic Distribution:"} {
		if !strings.Contains(out, want) {
			t.Errorf("Service missing %q in:\n%s", want, out)
		}
	}

	// EndpointSlice empty ports/endpoints and with targetRef
	esEmpty := Object{"apiVersion": "discovery.k8s.io/v1", "kind": "EndpointSlice", "metadata": map[string]any{"name": "e1", "namespace": "default"}, "addressType": "IPv4"}
	if got := renderDescribe(esEmpty, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "Ports: <unset>") || !strings.Contains(got, "Endpoints: <none>") {
		t.Fatalf("empty EndpointSlice = %s", got)
	}
	esRef := Object{
		"apiVersion": "discovery.k8s.io/v1", "kind": "EndpointSlice",
		"metadata":  map[string]any{"name": "e2", "namespace": "default"},
		"endpoints": []any{map[string]any{"addresses": []any{"10.0.0.1"}, "targetRef": map[string]any{"kind": "Pod", "name": "p1"}}},
	}
	if got := renderDescribe(esRef, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "TargetRef:") || !strings.Contains(got, "Pod/p1") {
		t.Fatalf("EndpointSlice targetRef = %s", got)
	}

	// Ingress: service port by number, service port by name, resource backend, empty backend, service get error, SNI TLS, no-http rule, empty rules
	ing := Object{
		"apiVersion": "networking.k8s.io/v1", "kind": "Ingress",
		"metadata": map[string]any{"name": "ing", "namespace": "default"},
		"status": map[string]any{
			"loadBalancer": map[string]any{
				"ingress": []any{
					map[string]any{"ip": "5.6.7.8"},
					map[string]any{"hostname": "ing.example.com"},
				},
			},
		},
		"spec": map[string]any{
			"defaultBackend": map[string]any{"resource": map[string]any{"apiGroup": "k8s.example.com", "kind": "Bucket", "name": "static"}},
			"tls":            []any{map[string]any{"hosts": []any{"a.example.com"}}},
			"rules": []any{
				map[string]any{"host": "nohttp.example.com"},
				map[string]any{"host": "a.example.com", "http": map[string]any{"paths": []any{
					map[string]any{"path": "/num", "backend": map[string]any{"service": map[string]any{"name": "web", "port": map[string]any{"number": 80}}}},
					map[string]any{"path": "/name", "backend": map[string]any{"service": map[string]any{"name": "web", "port": map[string]any{"name": "http"}}}},
					map[string]any{"path": "/err", "backend": map[string]any{"service": map[string]any{"name": "missing", "port": map[string]any{"number": 80}}}},
					map[string]any{"path": "/empty", "backend": map[string]any{}},
				}}},
			},
		},
	}
	src.lists["endpointslices/default"] = []Object{withPortSlice}
	out = renderDescribe(ing, describeOptions{now: now, loc: time.UTC, src: src})
	for _, want := range []string{"5.6.7.8,ing.example.com", "APIGroup: k8s.example.com, Kind: Bucket, Name: static", "SNI routes a.example.com", "web:80 (10.0.0.1:8080", "web:http (10.0.0.1:8080", "missing:80 (<error:"} {
		if !strings.Contains(out, want) {
			t.Errorf("Ingress missing %q in:\n%s", want, out)
		}
	}
	ingNoRules := Object{"apiVersion": "networking.k8s.io/v1", "kind": "Ingress", "metadata": map[string]any{"name": "ing2", "namespace": "default"}, "spec": map[string]any{}}
	if got := renderDescribe(ingNoRules, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "<default>") {
		t.Fatalf("Ingress no rules = %s", got)
	}

	// IngressClass with parameters
	ic := Object{
		"apiVersion": "networking.k8s.io/v1", "kind": "IngressClass",
		"metadata": map[string]any{"name": "nginx"},
		"spec": map[string]any{
			"controller": "k8s.io/ingress-nginx",
			"parameters": map[string]any{"apiGroup": "k8s.example.com", "kind": "IngressParams", "name": "p1"},
		},
	}
	if got := renderDescribe(ic, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "Parameters:") || !strings.Contains(got, "IngressParams") {
		t.Fatalf("IngressClass = %s", got)
	}

	// ServiceAccount without imagePullSecrets
	sa := Object{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": map[string]any{"name": "sa", "namespace": "default"}}
	if got := renderDescribe(sa, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "<none>") {
		t.Fatalf("ServiceAccount = %s", got)
	}

	// Role with resourceNames, group + subresource
	role := Object{
		"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
		"metadata": map[string]any{"name": "r1"},
		"rules": []any{
			map[string]any{"apiGroups": []any{"apps"}, "resources": []any{"deployments/scale"}, "resourceNames": []any{"web"}, "verbs": []any{"get", "update"}},
		},
	}
	if got := renderDescribe(role, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "deployments.apps/scale") || !strings.Contains(got, "[web]") {
		t.Fatalf("Role = %s", got)
	}

	// Node with roles, taints, lease (present + error), conditions, capacity, allocatable (hugepages + ext), resourceSlices (>10 pools), podCIDR/s, providerID, pods with initContainers/sidecars/podLevel/overhead
	rsList := make([]Object, 12)
	for i := range rsList {
		rsList[i] = Object{
			"spec": map[string]any{
				"driver":  "gpu.example.com",
				"pool":    map[string]any{"name": fmt.Sprintf("pool-%02d", i)},
				"devices": []any{map[string]any{"name": "d0"}},
			},
		}
	}
	nodePod := Object{
		"metadata": map[string]any{"name": "p1", "namespace": "default", "creationTimestamp": ts},
		"spec": map[string]any{
			"resources": map[string]any{
				"requests": map[string]any{"cpu": "250m", "memory": "128Mi"},
				"limits":   map[string]any{"cpu": "500m", "memory": "256Mi"},
			},
			"overhead": map[string]any{"cpu": "50m", "memory": "32Mi"},
			"initContainers": []any{
				map[string]any{"name": "sidecar", "restartPolicy": "Always", "resources": map[string]any{"requests": map[string]any{"cpu": "100m"}, "limits": map[string]any{"cpu": "200m"}}},
				map[string]any{"name": "init1", "resources": map[string]any{"requests": map[string]any{"cpu": "300m"}, "limits": map[string]any{"cpu": "400m"}}},
			},
			"containers": []any{
				map[string]any{"name": "app", "resources": map[string]any{"requests": map[string]any{"cpu": "100m", "nvidia.com/gpu": "1"}, "limits": map[string]any{"cpu": "200m", "nvidia.com/gpu": "1"}}},
			},
		},
	}
	nodeSrc := &mapDescribeSource{
		gets: map[string]Object{
			"leases/kube-node-lease/n1": {
				"spec": map[string]any{"holderIdentity": "n1", "acquireTime": ts, "renewTime": ts},
			},
		},
		lists: map[string][]Object{
			"pods/":           {nodePod},
			"resourceslices/": rsList,
		},
	}
	nodeObj := Object{
		"apiVersion": "v1", "kind": "Node",
		"metadata": map[string]any{
			"name":   "n1",
			"labels": map[string]any{"node-role.kubernetes.io/control-plane": "", "kubernetes.io/role": "worker"},
		},
		"spec": map[string]any{
			"podCIDR":    "10.244.0.0/24",
			"podCIDRs":   []any{"10.244.0.0/24"},
			"providerID": "aws:///us-east-1a/i-123",
			"taints": []any{
				map[string]any{"key": "k2", "value": "v2", "effect": "NoSchedule"},
				map[string]any{"key": "k1", "effect": "NoExecute"},
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{"type": "Ready", "status": "True", "lastHeartbeatTime": ts, "lastTransitionTime": ts, "reason": "KubeletReady", "message": "ok"},
			},
			"capacity": map[string]any{"cpu": "4", "memory": "8Gi"},
			"allocatable": map[string]any{
				"cpu": "4", "memory": "8Gi", "hugepages-2Mi": "1Gi", "nvidia.com/gpu": "2",
			},
		},
	}
	out = renderDescribe(nodeObj, describeOptions{now: now, loc: time.UTC, src: nodeSrc})
	for _, want := range []string{"Roles:", "control-plane,worker", "k1:NoExecute", "k2=v2:NoSchedule", "HolderIdentity:", "Conditions:", "Capacity:", "Allocatable:", "Node-Local ResourceSlices:", "...and 2 more pools", "PodCIDR:", "PodCIDRs:", "ProviderID:", "hugepages-2Mi", "nvidia.com/gpu"} {
		if !strings.Contains(out, want) {
			t.Errorf("Node missing %q in:\n%s", want, out)
		}
	}
	// Node with lease StatusError and pods error
	nodeErrSrc := &mapDescribeSource{
		errs: map[string]error{
			"leases/kube-node-lease/n1": &StatusError{Code: 404, Reason: "NotFound", Message: "no lease"},
			"pods/":                     &StatusError{Code: 403, Reason: "Forbidden", Message: "denied"},
		},
	}
	out = renderDescribe(nodeObj, describeOptions{now: now, loc: time.UTC, src: nodeErrSrc})
	if !strings.Contains(out, "Failed to get lease: no lease") || !strings.Contains(out, "not authorized") {
		t.Fatalf("Node error case = %s", out)
	}

	// Namespace with conditions, quotas, limitRanges (and empty quotas/limits)
	nsSrc := &mapDescribeSource{
		lists: map[string][]Object{
			"resourcequotas/dev": {
				{"metadata": map[string]any{"name": "q2"}, "spec": map[string]any{"scopes": []any{"Terminating"}}, "status": map[string]any{"hard": map[string]any{"pods": "10"}, "used": map[string]any{"pods": "2"}}},
				{"metadata": map[string]any{"name": "q1"}, "status": map[string]any{"hard": map[string]any{"cpu": "2"}, "used": map[string]any{"cpu": "500m"}}},
			},
			"limitranges/dev": {
				{"spec": map[string]any{"limits": []any{map[string]any{"type": "Container", "max": map[string]any{"cpu": "1"}}}}},
			},
		},
	}
	nsObj := Object{
		"apiVersion": "v1", "kind": "Namespace",
		"metadata": map[string]any{"name": "dev"},
		"status": map[string]any{
			"phase":      "Active",
			"conditions": []any{map[string]any{"type": "NamespaceDeletionDiscoveryFailure", "status": "False", "lastTransitionTime": ts, "reason": "ok", "message": "fine"}},
		},
	}
	out = renderDescribe(nsObj, describeOptions{now: now, loc: time.UTC, src: nsSrc})
	for _, want := range []string{"Conditions:", "Resource Quotas", "Scopes:", "active deadline", "Resource Limits"} {
		if !strings.Contains(out, want) {
			t.Errorf("Namespace missing %q in:\n%s", want, out)
		}
	}
	nsEmptySrc := &mapDescribeSource{
		lists: map[string][]Object{"resourcequotas/dev": nil, "limitranges/dev": nil},
	}
	out = renderDescribe(nsObj, describeOptions{now: now, loc: time.UTC, src: nsEmptySrc})
	if !strings.Contains(out, "No resource quota.") || !strings.Contains(out, "No LimitRange resource.") {
		t.Fatalf("Namespace empty = %s", out)
	}

	// ResourceQuota format mismatch (DecimalSI vs BinarySI)
	rq := Object{
		"apiVersion": "v1", "kind": "ResourceQuota",
		"metadata": map[string]any{"name": "rq", "namespace": "dev"},
		"status":   map[string]any{"hard": map[string]any{"memory": "1Gi"}, "used": map[string]any{"memory": "0"}},
	}
	if got := renderDescribe(rq, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "1Gi") {
		t.Fatalf("ResourceQuota = %s", got)
	}

	// PersistentVolume: beta storageClass annotation, deletionTimestamp, nil claimRef, volumeMode, nodeAffinity (empty terms + terms with/without matchExpressions)
	pvObj := Object{
		"apiVersion": "v1", "kind": "PersistentVolume",
		"metadata": map[string]any{
			"name":              "pv1",
			"deletionTimestamp": ts,
			"annotations":       map[string]any{betaStorageClass: "fast"},
		},
		"spec": map[string]any{
			"volumeMode": "Filesystem",
			"nodeAffinity": map[string]any{
				"required": map[string]any{
					"nodeSelectorTerms": []any{
						map[string]any{},
						map[string]any{"matchExpressions": []any{
							map[string]any{"key": "zone", "operator": "In", "values": []any{"us-east-1a"}},
							map[string]any{"key": "disk", "operator": "Exists"},
						}},
					},
				},
			},
		},
	}
	out = renderDescribe(pvObj, describeOptions{now: now, loc: time.UTC})
	for _, want := range []string{"StorageClass:", "fast", "Terminating (lasts", "VolumeMode:", "Required Terms:", "Term 0:", "Term 1:", "zone in [us-east-1a]", "disk exists"} {
		if !strings.Contains(out, want) {
			t.Errorf("PV missing %q in:\n%s", want, out)
		}
	}
	pvEmptyTerms := Object{
		"apiVersion": "v1", "kind": "PersistentVolume",
		"metadata": map[string]any{"name": "pv2"},
		"spec":     map[string]any{"nodeAffinity": map[string]any{"required": map[string]any{"nodeSelectorTerms": []any{}}}},
	}
	if got := renderDescribe(pvEmptyTerms, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "Required Terms:\t<none>") && !strings.Contains(got, "Required Terms:") {
		t.Fatalf("PV empty terms = %s", got)
	}

	// PersistentVolumeClaim: beta annotation, deletionTimestamp, volumeMode, dataSource, Used By (mounted + ownerRef + empty), conditions
	pvcSrc := &mapDescribeSource{
		lists: map[string][]Object{
			"pods/default": {
				{"metadata": map[string]any{"name": "p-mount", "uid": "u1"}, "spec": map[string]any{"volumes": []any{map[string]any{"name": "v", "persistentVolumeClaim": map[string]any{"claimName": "data"}}}}},
				{"metadata": map[string]any{"name": "p-owner", "uid": "u2"}},
			},
		},
	}
	pvcObj := Object{
		"apiVersion": "v1", "kind": "PersistentVolumeClaim",
		"metadata": map[string]any{
			"name":              "data",
			"namespace":         "default",
			"deletionTimestamp": ts,
			"annotations":       map[string]any{betaStorageClass: "beta-sc"},
			"ownerReferences":   []any{map[string]any{"kind": "Pod", "uid": "u2"}},
		},
		"spec": map[string]any{
			"volumeMode": "Block",
			"dataSource": map[string]any{"apiGroup": "snapshot.storage.k8s.io", "kind": "VolumeSnapshot", "name": "snap1"},
		},
		"status": map[string]any{
			"conditions": []any{map[string]any{"type": "Resizing", "status": "True", "lastProbeTime": ts, "lastTransitionTime": ts, "reason": "Resize", "message": "growing"}},
		},
	}
	out = renderDescribe(pvcObj, describeOptions{now: now, loc: time.UTC, src: pvcSrc})
	for _, want := range []string{"beta-sc", "Terminating (lasts", "VolumeMode:", "DataSource:", "VolumeSnapshot", "Used By:", "p-mount", "p-owner", "Conditions:", "Resizing"} {
		if !strings.Contains(out, want) {
			t.Errorf("PVC missing %q in:\n%s", want, out)
		}
	}
	pvcUnusedSrc := &mapDescribeSource{lists: map[string][]Object{"pods/default": nil}}
	if got := renderDescribe(pvcObj, describeOptions{now: now, loc: time.UTC, src: pvcUnusedSrc}); !strings.Contains(got, "Used By:") || !strings.Contains(got, "<none>") {
		t.Fatalf("PVC unused = %s", got)
	}

	// StorageClass: default class, mountOptions, allowedTopologies (empty + terms with/without matchLabelExpressions)
	sc := Object{
		"apiVersion": "storage.k8s.io/v1", "kind": "StorageClass",
		"metadata":          map[string]any{"name": "gp3", "annotations": map[string]any{"storageclass.kubernetes.io/is-default-class": "true"}},
		"provisioner":       "ebs.csi.aws.com",
		"mountOptions":      []any{"debug", "nouid32"},
		"allowedTopologies": []any{map[string]any{}, map[string]any{"matchLabelExpressions": []any{map[string]any{"key": "zone", "values": []any{"us-east-1a"}}, map[string]any{"key": "rack", "values": []any{"r1"}}}}},
	}
	out = renderDescribe(sc, describeOptions{now: now, loc: time.UTC})
	for _, want := range []string{"IsDefaultClass:", "Yes", "MountOptions:", "debug", "AllowedTopologies:", "Term 0:", "Term 1:", "zone in [us-east-1a]", "rack in [r1]"} {
		if !strings.Contains(out, want) {
			t.Errorf("StorageClass missing %q in:\n%s", want, out)
		}
	}
	scEmptyTopo := Object{"apiVersion": "storage.k8s.io/v1", "kind": "StorageClass", "metadata": map[string]any{"name": "gp2"}, "allowedTopologies": []any{}}
	if got := renderDescribe(scEmptyTopo, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "AllowedTopologies:") {
		t.Fatalf("StorageClass empty topo = %s", got)
	}
}

func TestDescribePodAndVolumesCoverage(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-5 * time.Minute).Format(time.RFC3339)

	// Pod with priority, runtimeClass, no node, terminating, reason, message, seccomp Localhost, no podIPs, nominatedNodeName,
	// pod-level resources, initContainers, ephemeralContainers, readinessGates, tolerations (all variants), topologySpread,
	// schedulingGroup, multiple ports/hostPorts, container seccomp Localhost, terminated with message & signal, default state,
	// all probes (exec, httpGet with/without port, tcpSocket, grpc, unknown), envFrom (configMap/secret with/without prefix),
	// env (multiline, fieldRef name/ns/other, resourceFieldRef cpu/memory/zero-limit/bad, configMapKeyRef),
	// mounts (subPath, volumeDevices), and all volumeSource types!
	longCSIVal := strings.Repeat("v", maxAnnotationLen+5)
	allVols := []any{
		map[string]any{"name": "v-hp", "hostPath": map[string]any{"path": "/tmp", "type": "Directory"}},
		map[string]any{"name": "v-ed", "emptyDir": map[string]any{"medium": "Memory", "sizeLimit": "1Gi"}},
		map[string]any{"name": "v-gce", "gcePersistentDisk": map[string]any{"pdName": "pd1", "fsType": "ext4", "partition": 1, "readOnly": true}},
		map[string]any{"name": "v-aws", "awsElasticBlockStore": map[string]any{"volumeID": "vol-1", "fsType": "ext4", "partition": 0, "readOnly": false}},
		map[string]any{"name": "v-git", "gitRepo": map[string]any{"repository": "https://example.com/repo.git", "revision": "main"}},
		map[string]any{"name": "v-sec", "secret": map[string]any{"secretName": "s1", "optional": true}},
		map[string]any{"name": "v-cm", "configMap": map[string]any{"name": "cm1", "optional": false}},
		map[string]any{"name": "v-nfs", "nfs": map[string]any{"server": "10.0.0.1", "path": "/export", "readOnly": true}},
		map[string]any{"name": "v-gl", "glusterfs": map[string]any{"endpoints": "gl-ep", "path": "vol", "readOnly": false}},
		map[string]any{"name": "v-eph", "ephemeral": map[string]any{"volumeClaimTemplate": map[string]any{"spec": map[string]any{"storageClassName": "fast"}}}},
		map[string]any{"name": "v-quo", "quobyte": map[string]any{"registry": "r:7861", "volume": "v1", "readOnly": true}},
		map[string]any{"name": "v-dapi", "downwardAPI": map[string]any{"items": []any{
			map[string]any{"path": "labels", "fieldRef": map[string]any{"fieldPath": "metadata.labels"}},
			map[string]any{"path": "cpu", "resourceFieldRef": map[string]any{"resource": "limits.cpu"}},
		}}},
		map[string]any{"name": "v-vs", "vsphereVolume": map[string]any{"volumePath": "[ds] v.vmdk", "fsType": "ext4", "storagePolicyName": "gold"}},
		map[string]any{"name": "v-ph", "photonPersistentDisk": map[string]any{"pdID": "id1", "fsType": "ext4"}},
		map[string]any{"name": "v-px", "portworxVolume": map[string]any{"volumeID": "px1"}},
		map[string]any{"name": "v-loc", "local": map[string]any{"path": "/mnt/disk"}},
		map[string]any{"name": "v-fc", "fc": map[string]any{"targetWWNs": []any{"wwn1"}, "lun": 2, "fsType": "ext4", "readOnly": true}},
		map[string]any{"name": "v-az", "azureFile": map[string]any{"secretName": "az", "shareName": "sh", "readOnly": true}},
		map[string]any{"name": "v-fl", "flocker": map[string]any{"datasetName": "ds1", "datasetUUID": "uuid1"}},
		map[string]any{"name": "v-proj", "projected": map[string]any{"sources": []any{
			map[string]any{"secret": map[string]any{"name": "s1", "optional": true}},
			map[string]any{"downwardAPI": map[string]any{}},
			map[string]any{"configMap": map[string]any{"name": "cm1", "optional": false}},
			map[string]any{"serviceAccountToken": map[string]any{"expirationSeconds": 3600}},
		}}},
		map[string]any{"name": "v-csi", "csi": map[string]any{"driver": "csi.example.com", "fsType": "ext4", "readOnly": false, "volumeAttributes": map[string]any{"k1": "v1", "k2": longCSIVal}}},
		map[string]any{"name": "v-csi-empty", "csi": map[string]any{"driver": "csi.example.com"}},
		map[string]any{"name": "v-img", "image": map[string]any{"reference": "oci://example.com/a:1", "pullPolicy": "Always"}},
	}

	pod := Object{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{
			"name":                       "rich-pod",
			"namespace":                  "default",
			"deletionTimestamp":          ts,
			"deletionGracePeriodSeconds": 30,
		},
		"spec": map[string]any{
			"priority":          100,
			"priorityClassName": "high",
			"runtimeClassName":  "gvisor",
			"securityContext":   map[string]any{"seccompProfile": map[string]any{"type": "Localhost", "localhostProfile": "profiles/audit.json"}},
			"resources":         map[string]any{"requests": map[string]any{"cpu": "100m"}, "limits": map[string]any{"cpu": "200m"}},
			"initContainers": []any{
				map[string]any{"name": "init", "image": "busybox"},
			},
			"containers": []any{
				map[string]any{
					"name":  "app",
					"image": "nginx",
					"ports": []any{
						map[string]any{"containerPort": 80, "hostPort": 8080, "name": "http"},
						map[string]any{"containerPort": 443, "hostPort": 8443, "name": "https"},
					},
					"securityContext": map[string]any{"seccompProfile": map[string]any{"type": "Localhost", "localhostProfile": "c.json"}},
					"resources":       map[string]any{"requests": map[string]any{"cpu": "100m", "memory": "64Mi"}},
					"livenessProbe":   map[string]any{"exec": map[string]any{"command": []any{"cat", "/ok"}}},
					"readinessProbe":  map[string]any{"httpGet": map[string]any{"scheme": "HTTP", "host": "127.0.0.1", "port": "80", "path": "/healthz"}},
					"startupProbe":    map[string]any{"tcpSocket": map[string]any{"host": "127.0.0.1", "port": "80"}},
					"envFrom": []any{
						map[string]any{"configMapRef": map[string]any{"name": "cm1", "optional": true}},
						map[string]any{"secretRef": map[string]any{"name": "s1", "optional": false}, "prefix": "SEC_"},
					},
					"env": []any{
						map[string]any{"name": "MULTI", "value": "line1\nline2"},
						map[string]any{"name": "POD_NAME", "valueFrom": map[string]any{"fieldRef": map[string]any{"apiVersion": "v1", "fieldPath": "metadata.name"}}},
						map[string]any{"name": "POD_NS", "valueFrom": map[string]any{"fieldRef": map[string]any{"apiVersion": "v1", "fieldPath": "metadata.namespace"}}},
						map[string]any{"name": "POD_IP", "valueFrom": map[string]any{"fieldRef": map[string]any{"apiVersion": "v1", "fieldPath": "status.podIP"}}},
						map[string]any{"name": "CPU_REQ", "valueFrom": map[string]any{"resourceFieldRef": map[string]any{"resource": "requests.cpu", "divisor": "1m"}}},
						map[string]any{"name": "MEM_REQ", "valueFrom": map[string]any{"resourceFieldRef": map[string]any{"resource": "requests.memory"}}},
						map[string]any{"name": "CPU_LIM", "valueFrom": map[string]any{"resourceFieldRef": map[string]any{"resource": "limits.cpu"}}},
						map[string]any{"name": "BAD_REF", "valueFrom": map[string]any{"resourceFieldRef": map[string]any{"resource": "bad"}}},
						map[string]any{"name": "UNK_RES", "valueFrom": map[string]any{"resourceFieldRef": map[string]any{"resource": "requests.gpu"}}},
						map[string]any{"name": "CM_KEY", "valueFrom": map[string]any{"configMapKeyRef": map[string]any{"name": "cm1", "key": "k", "optional": true}}},
					},
					"volumeMounts": []any{
						map[string]any{"name": "v-hp", "mountPath": "/b", "subPath": "sub"},
						map[string]any{"name": "v-ed", "mountPath": "/a"},
					},
					"volumeDevices": []any{
						map[string]any{"name": "v-loc", "devicePath": "/dev/xvdb"},
						map[string]any{"name": "v-fc", "devicePath": "/dev/xvda"},
					},
				},
			},
			"ephemeralContainers": []any{
				map[string]any{"name": "dbg", "image": "alpine"},
			},
			"readinessGates": []any{
				map[string]any{"conditionType": "custom.io/ready"},
				map[string]any{"conditionType": "missing.io/ready"},
			},
			"tolerations": []any{
				map[string]any{"key": "b", "value": "v", "effect": "NoSchedule"},
				map[string]any{"operator": "Exists"},
				map[string]any{"key": "a", "operator": "Exists", "effect": "NoExecute", "tolerationSeconds": 60},
			},
			"topologySpreadConstraints": []any{
				map[string]any{"topologyKey": "zone", "whenUnsatisfiable": "DoNotSchedule", "maxSkew": 1, "labelSelector": map[string]any{"matchLabels": map[string]any{"app": "web"}}},
				map[string]any{"topologyKey": "host", "whenUnsatisfiable": "ScheduleAnyway", "maxSkew": 2},
			},
			"schedulingGroup": map[string]any{"podGroupName": "pg1"},
			"volumes":         allVols,
		},
		"status": map[string]any{
			"phase":             "Running",
			"reason":            "Evicted",
			"message":           "disk pressure",
			"nominatedNodeName": "node-2",
			"conditions":        []any{map[string]any{"type": "custom.io/ready", "status": "True"}},
			"initContainerStatuses": []any{
				map[string]any{"name": "init", "state": map[string]any{}},
			},
			"containerStatuses": []any{
				map[string]any{
					"name": "app",
					"state": map[string]any{
						"terminated": map[string]any{"reason": "OOMKilled", "message": "oom", "exitCode": 137, "signal": 9, "startedAt": ts, "finishedAt": ts},
					},
				},
			},
		},
	}
	out := renderDescribe(pod, describeOptions{now: now, loc: time.UTC})
	for _, want := range []string{
		"Priority:", "Priority Class Name:", "Runtime Class Name:", "Node:", "<none>",
		"Terminating (lasts", "Reason:", "Message:", "LocalhostProfile:", "IPs:",
		"NominatedNodeName:", "Init Containers:", "Ephemeral Containers:", "Readiness Gates:",
		"SchedulingGroup:", "Ports:", "Host Ports:", "Signal:", "Liveness:", "Readiness:", "Startup:",
		"Environment Variables from:", "with prefix 'SEC_'", "node allocatable", "Devices:",
		"EmptyDir", "GCEPersistentDisk", "AWSElasticBlockStore", "GitRepo", "Secret", "ConfigMap",
		"NFS", "Glusterfs", "EphemeralVolume", "Quobyte", "DownwardAPI", "vSphereVolume",
		"PhotonPersistentDisk", "PortworxVolume", "LocalVolume", "FC", "AzureFile", "Flocker",
		"Projected", "CSI", "Image (a container image",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Pod missing %q", want)
		}
	}

	// describeProbe: httpGet without port, grpc, unknown
	if got := describeProbe(map[string]any{"httpGet": map[string]any{"scheme": "HTTPS", "host": "h", "path": "/"}}); !strings.Contains(got, "https://h/") {
		t.Fatalf("httpGet no port = %q", got)
	}
	if got := describeProbe(map[string]any{"grpc": map[string]any{"port": 50051, "service": "svc"}}); !strings.Contains(got, "grpc <pod>:50051 svc") {
		t.Fatalf("grpc probe = %q", got)
	}
	if got := describeProbe(map[string]any{}); !strings.HasPrefix(got, "unknown ") {
		t.Fatalf("unknown probe = %q", got)
	}

	// PV-mode volumeSource for glusterfs, azureFile, csi
	for _, srcSpec := range []map[string]any{
		{"glusterfs": map[string]any{"endpoints": "ep", "path": "p"}},
		{"azureFile": map[string]any{"secretName": "s", "secretNamespace": "ns", "shareName": "sh"}},
		{"csi": map[string]any{"driver": "d", "volumeHandle": "vh"}},
	} {
		pvOut := renderDescribe(Object{"apiVersion": "v1", "kind": "PersistentVolume", "metadata": map[string]any{"name": "pv"}, "spec": srcSpec}, describeOptions{now: now, loc: time.UTC})
		if !strings.Contains(pvOut, "Source:") {
			t.Fatalf("PV source missing for %v", srcSpec)
		}
	}

	// podQOS: pod-level, BestEffort, Guaranteed, Burstable (mixed containers + mixed cpu/mem)
	if got := podQOS(Object{"spec": map[string]any{"resources": map[string]any{"requests": map[string]any{"cpu": "1"}, "limits": map[string]any{"cpu": "1"}}}}); got != "Burstable" {
		t.Fatalf("podQOS pod-level cpu-only = %q", got)
	}
	if got := podQOS(Object{"spec": map[string]any{"containers": []any{map[string]any{"name": "a"}}}}); got != "BestEffort" {
		t.Fatalf("podQOS BestEffort = %q", got)
	}
	if got := podQOS(Object{"spec": map[string]any{"containers": []any{
		map[string]any{"name": "a", "resources": map[string]any{"requests": map[string]any{"cpu": "1", "memory": "1Gi"}, "limits": map[string]any{"cpu": "1", "memory": "1Gi"}}},
	}}}); got != "Guaranteed" {
		t.Fatalf("podQOS Guaranteed = %q", got)
	}
	if got := podQOS(Object{"spec": map[string]any{"containers": []any{
		map[string]any{"name": "a", "resources": map[string]any{"requests": map[string]any{"cpu": "1", "memory": "1Gi"}, "limits": map[string]any{"cpu": "1", "memory": "1Gi"}}},
		map[string]any{"name": "b"},
	}}}); got != "Burstable" {
		t.Fatalf("podQOS mixed containers = %q", got)
	}
	if got := podQOS(Object{"spec": map[string]any{"containers": []any{
		map[string]any{"name": "a", "resources": map[string]any{"requests": map[string]any{"cpu": "100m"}, "limits": map[string]any{"cpu": "200m"}}},
	}}}); got != "Burstable" {
		t.Fatalf("podQOS Burstable = %q", got)
	}
}

func TestDescribeWorkloadsCoverage(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-10 * time.Minute).Format(time.RFC3339)

	badSel := map[string]any{"matchExpressions": []any{map[string]any{"key": "a", "operator": "Bad"}}}

	// Deployment with bad selector -> fallback to generic
	badDep := Object{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{"name": "d"}, "spec": map[string]any{"selector": badSel}}
	if got := renderDescribe(badDep, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "Spec:") {
		t.Fatalf("bad Deployment fallback = %s", got)
	}

	// Deployment with old + new ReplicaSets and rich podTemplate (annotations, SA, initContainers, priorityClass, schedulingGroup, volumes, empty containers)
	depSrc := &mapDescribeSource{
		lists: map[string][]Object{
			"replicasets/default": {
				{
					"metadata": map[string]any{"name": "web-old2", "uid": "rs-old2", "creationTimestamp": ts, "ownerReferences": []any{map[string]any{"controller": true, "uid": "dep-1"}}},
					"spec":     map[string]any{"replicas": 1, "template": map[string]any{"metadata": map[string]any{"labels": map[string]any{"pod-template-hash": "old"}}, "spec": map[string]any{"containers": []any{map[string]any{"image": "v1"}}}}},
					"status":   map[string]any{"replicas": 1},
				},
				{
					"metadata": map[string]any{"name": "web-old1", "uid": "rs-old1", "creationTimestamp": ts, "ownerReferences": []any{map[string]any{"controller": true, "uid": "dep-1"}}},
					"spec":     map[string]any{"replicas": 0, "template": map[string]any{"metadata": map[string]any{"labels": map[string]any{"pod-template-hash": "zero"}}}},
				},
				{
					"metadata": map[string]any{"name": "web-new", "uid": "rs-new", "creationTimestamp": now.Format(time.RFC3339), "ownerReferences": []any{map[string]any{"controller": true, "uid": "dep-1"}}},
					"spec": map[string]any{
						"replicas": 2,
						"template": map[string]any{
							"metadata": map[string]any{"labels": map[string]any{"app": "web", "pod-template-hash": "new"}, "annotations": map[string]any{"a": "b"}},
							"spec": map[string]any{
								"serviceAccountName": "sa1",
								"priorityClassName":  "high",
								"schedulingGroup":    map[string]any{"podGroupName": "pg"},
								"initContainers":     []any{map[string]any{"name": "i", "image": "busybox"}},
								"volumes":            []any{map[string]any{"name": "v", "emptyDir": map[string]any{}}},
							},
						},
					},
					"status": map[string]any{"replicas": 2},
				},
			},
		},
	}
	dep := Object{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "web", "namespace": "default", "uid": "dep-1"},
		"spec": map[string]any{
			"selector": map[string]any{"matchLabels": map[string]any{"app": "web"}},
			"template": map[string]any{
				"metadata": map[string]any{"labels": map[string]any{"app": "web"}, "annotations": map[string]any{"a": "b"}},
				"spec": map[string]any{
					"serviceAccountName": "sa1",
					"priorityClassName":  "high",
					"schedulingGroup":    map[string]any{"podGroupName": "pg"},
					"initContainers":     []any{map[string]any{"name": "i", "image": "busybox"}},
					"volumes":            []any{map[string]any{"name": "v", "emptyDir": map[string]any{}}},
				},
			},
		},
	}
	out := renderDescribe(dep, describeOptions{now: now, loc: time.UTC, src: depSrc})
	for _, want := range []string{"OldReplicaSets:", "web-old2", "NewReplicaSet:", "web-new", "Service Account:", "Priority Class Name:", "SchedulingGroup:", "Containers: <none>"} {
		if !strings.Contains(out, want) {
			t.Errorf("Deployment missing %q in:\n%s", want, out)
		}
	}

	// ReplicaSet with controller + pods in all 4 phases + unrelated pod + nil template
	podSrc := &mapDescribeSource{
		lists: map[string][]Object{
			"pods/default": {
				{"metadata": map[string]any{"ownerReferences": []any{map[string]any{"controller": true, "uid": "other"}}}, "status": map[string]any{"phase": "Running"}},
				{"metadata": map[string]any{"ownerReferences": []any{map[string]any{"controller": true, "uid": "rs-1"}}}, "status": map[string]any{"phase": "Running"}},
				{"metadata": map[string]any{"ownerReferences": []any{map[string]any{"controller": true, "uid": "rs-1"}}}, "status": map[string]any{"phase": "Pending"}},
				{"metadata": map[string]any{"ownerReferences": []any{map[string]any{"controller": true, "uid": "rs-1"}}}, "status": map[string]any{"phase": "Succeeded"}},
				{"metadata": map[string]any{"ownerReferences": []any{map[string]any{"controller": true, "uid": "rs-1"}}}, "status": map[string]any{"phase": "Failed"}},
			},
		},
	}
	rs := Object{
		"apiVersion": "apps/v1", "kind": "ReplicaSet",
		"metadata": map[string]any{"name": "rs1", "namespace": "default", "uid": "rs-1", "ownerReferences": []any{map[string]any{"controller": true, "kind": "Deployment", "name": "web"}}},
		"spec":     map[string]any{"selector": map[string]any{"matchLabels": map[string]any{"app": "web"}}},
	}
	out = renderDescribe(rs, describeOptions{now: now, loc: time.UTC, src: podSrc})
	if !strings.Contains(out, "Controlled By:") || !strings.Contains(out, "1 Running / 1 Waiting / 1 Succeeded / 1 Failed") || !strings.Contains(out, "<unset>") {
		t.Fatalf("ReplicaSet = %s", out)
	}
	// ReplicaSet with bad selector hits podStatusCounts selector error
	rsBad := Object{"apiVersion": "apps/v1", "kind": "ReplicaSet", "metadata": map[string]any{"name": "rs2", "namespace": "default"}, "spec": map[string]any{"selector": badSel}}
	if got := renderDescribe(rsBad, describeOptions{now: now, loc: time.UTC, src: podSrc}); !strings.Contains(got, "error in fetching pods:") {
		t.Fatalf("ReplicaSet bad sel = %s", got)
	}

	// ReplicationController with nil selector
	rc := Object{"apiVersion": "v1", "kind": "ReplicationController", "metadata": map[string]any{"name": "rc1", "namespace": "default", "uid": "rs-1"}, "spec": map[string]any{}}
	if got := renderDescribe(rc, describeOptions{now: now, loc: time.UTC, src: podSrc}); !strings.Contains(got, "Pods Status:") {
		t.Fatalf("ReplicationController = %s", got)
	}

	// StatefulSet: bad selector + full options (podManagementPolicy, partition, maxUnavailable, pvcRetentionPolicy, volumeClaimTemplates with and without storage)
	if got := renderDescribe(Object{"apiVersion": "apps/v1", "kind": "StatefulSet", "metadata": map[string]any{"name": "s"}, "spec": map[string]any{"selector": badSel}}, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "Spec:") {
		t.Fatalf("bad StatefulSet = %s", got)
	}
	sts := Object{
		"apiVersion": "apps/v1", "kind": "StatefulSet",
		"metadata": map[string]any{"name": "db", "namespace": "default"},
		"spec": map[string]any{
			"selector":                             map[string]any{"matchLabels": map[string]any{"app": "db"}},
			"podManagementPolicy":                  "Parallel",
			"updateStrategy":                       map[string]any{"type": "RollingUpdate", "rollingUpdate": map[string]any{"partition": 1, "maxUnavailable": "1"}},
			"persistentVolumeClaimRetentionPolicy": map[string]any{"whenDeleted": "Delete", "whenScaled": "Retain"},
			"volumeClaimTemplates": []any{
				map[string]any{"metadata": map[string]any{"name": "data"}, "spec": map[string]any{"storageClassName": "fast", "resources": map[string]any{"requests": map[string]any{"storage": "10Gi"}}, "accessModes": []any{"ReadWriteOnce"}}},
				map[string]any{"metadata": map[string]any{"name": "logs"}, "spec": map[string]any{}},
			},
		},
	}
	out = renderDescribe(sts, describeOptions{now: now, loc: time.UTC})
	for _, want := range []string{"Pod Management Policy:", "Partition:", "MaxUnavailable:", "WhenDeleted:", "Volume Claims:", "10Gi", "<default>"} {
		if !strings.Contains(out, want) {
			t.Errorf("StatefulSet missing %q in:\n%s", want, out)
		}
	}

	// DaemonSet bad selector
	if got := renderDescribe(Object{"apiVersion": "apps/v1", "kind": "DaemonSet", "metadata": map[string]any{"name": "ds"}, "spec": map[string]any{"selector": badSel}}, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "Spec:") {
		t.Fatalf("bad DaemonSet = %s", got)
	}

	// Job: bad selector, controller, unset completions, completionMode Indexed, suspend, backoffLimit, ttl, activeDeadlineSeconds, status.ready, capIndexes (empty, short, long)
	job := Object{
		"apiVersion": "batch/v1", "kind": "Job",
		"metadata": map[string]any{"name": "j1", "namespace": "default", "ownerReferences": []any{map[string]any{"controller": true, "kind": "CronJob", "name": "cj"}}},
		"spec": map[string]any{
			"selector":                badSel,
			"completionMode":          "Indexed",
			"suspend":                 true,
			"backoffLimit":            3,
			"ttlSecondsAfterFinished": 60,
			"activeDeadlineSeconds":   120,
		},
		"status": map[string]any{
			"active":           1,
			"ready":            1,
			"completedIndexes": "0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25",
		},
	}
	out = renderDescribe(job, describeOptions{now: now, loc: time.UTC})
	for _, want := range []string{"Failed to get selector:", "Controlled By:", "Completions:", "<unset>", "Completion Mode:", "Suspend:", "Backoff Limit:", "TTL Seconds After Finished:", "Active Deadline Seconds:", "1 Active (1 Ready)", "Completed Indexes:", "..."} {
		if !strings.Contains(out, want) {
			t.Errorf("Job missing %q in:\n%s", want, out)
		}
	}
	if capIndexes("", 50) != "<none>" || capIndexes("0-5", 50) != "0-5" {
		t.Fatal("capIndexes unexpected")
	}

	// CronJob: timeZone, optional limits, selector (ok + bad), parallelism/completions/activeDeadline, lastScheduleTime, active jobs
	cj := Object{
		"apiVersion": "batch/v1", "kind": "CronJob",
		"metadata": map[string]any{"name": "cj", "namespace": "default"},
		"spec": map[string]any{
			"schedule":                   "*/5 * * * *",
			"timeZone":                   "UTC",
			"successfulJobsHistoryLimit": 3,
			"jobTemplate": map[string]any{
				"spec": map[string]any{
					"selector":              map[string]any{"matchLabels": map[string]any{"a": "b"}},
					"parallelism":           2,
					"completions":           2,
					"activeDeadlineSeconds": 30,
				},
			},
		},
		"status": map[string]any{
			"lastScheduleTime": ts,
			"active":           []any{map[string]any{"name": "j1"}, map[string]any{"name": "j2"}},
		},
	}
	out = renderDescribe(cj, describeOptions{now: now, loc: time.UTC})
	for _, want := range []string{"Time Zone:", "UTC", "Selector:", "a=b", "Parallelism:", "Active Deadline Seconds:", "Last Schedule Time:", "j1, j2"} {
		if !strings.Contains(out, want) {
			t.Errorf("CronJob missing %q in:\n%s", want, out)
		}
	}
	cjBad := Object{
		"apiVersion": "batch/v1", "kind": "CronJob",
		"metadata": map[string]any{"name": "cj2"},
		"spec":     map[string]any{"jobTemplate": map[string]any{"spec": map[string]any{"selector": badSel}}},
	}
	if got := renderDescribe(cjBad, describeOptions{now: now, loc: time.UTC}); !strings.Contains(got, "Failed to get selector:") {
		t.Fatalf("CronJob bad sel = %s", got)
	}

	// HPA v2: all metric types (External averageValue + value, Pods, Object AverageValue + Value, Resource averageValue + averageUtilization, ContainerResource, unknown), behavior (scaleUp + nil scaleDown), conditions
	hpaV2 := Object{
		"apiVersion": "autoscaling/v2", "kind": "HorizontalPodAutoscaler",
		"metadata": map[string]any{"name": "hpa", "namespace": "default"},
		"spec": map[string]any{
			"scaleTargetRef": map[string]any{"kind": "Deployment", "name": "web"},
			"minReplicas":    2,
			"maxReplicas":    10,
			"behavior": map[string]any{
				"scaleUp": map[string]any{
					"stabilizationWindowSeconds": 60,
					"policies":                   []any{map[string]any{"type": "Pods", "value": 4, "periodSeconds": 15}},
				},
			},
			"metrics": []any{
				map[string]any{"type": "External", "external": map[string]any{"metric": map[string]any{"name": "q_avg"}, "target": map[string]any{"averageValue": "30"}}},
				map[string]any{"type": "External", "external": map[string]any{"metric": map[string]any{"name": "q_val"}, "target": map[string]any{"value": "100"}}},
				map[string]any{"type": "Pods", "pods": map[string]any{"metric": map[string]any{"name": "rps"}, "target": map[string]any{"averageValue": "1k"}}},
				map[string]any{"type": "Object", "object": map[string]any{"metric": map[string]any{"name": "reqs"}, "describedObject": map[string]any{"kind": "Ingress", "name": "i1"}, "target": map[string]any{"type": "AverageValue", "averageValue": "50"}}},
				map[string]any{"type": "Object", "object": map[string]any{"metric": map[string]any{"name": "reqs2"}, "describedObject": map[string]any{"kind": "Ingress", "name": "i1"}, "target": map[string]any{"type": "Value", "value": "500"}}},
				map[string]any{"type": "Resource", "resource": map[string]any{"name": "cpu", "target": map[string]any{"averageValue": "500m"}}},
				map[string]any{"type": "Resource", "resource": map[string]any{"name": "memory", "target": map[string]any{"averageUtilization": 80}}},
				map[string]any{"type": "ContainerResource", "containerResource": map[string]any{"name": "cpu", "container": "app", "target": map[string]any{"averageUtilization": 70}}},
				map[string]any{"type": "Bogus"},
			},
		},
		"status": map[string]any{
			"currentMetrics": []any{
				map[string]any{"external": map[string]any{"current": map[string]any{"averageValue": "10"}}},
				map[string]any{"external": map[string]any{"current": map[string]any{"value": "50"}}},
				map[string]any{"pods": map[string]any{"current": map[string]any{"averageValue": "500"}}},
				map[string]any{"object": map[string]any{"current": map[string]any{"averageValue": "25"}}},
				map[string]any{"object": map[string]any{"current": map[string]any{"value": "250"}}},
				map[string]any{"resource": map[string]any{"current": map[string]any{"averageValue": "250m"}}},
				map[string]any{"resource": map[string]any{"current": map[string]any{"averageUtilization": 40, "averageValue": "200Mi"}}},
				map[string]any{"containerResource": map[string]any{"current": map[string]any{}}},
			},
			"conditions": []any{map[string]any{"type": "AbleToScale", "status": "True", "reason": "Ready", "message": "ok"}},
		},
	}
	out = renderDescribe(hpaV2, describeOptions{now: now, loc: time.UTC})
	for _, want := range []string{"q_avg", "q_val", "rps", "reqs", "reqs2", "container \"app\"", "<unknown metric type \"Bogus\">", "Behavior:", "Stabilization Window: 60 seconds", "Conditions:", "AbleToScale"} {
		if !strings.Contains(out, want) {
			t.Errorf("HPA v2 missing %q in:\n%s", want, out)
		}
	}

	// HPA v1
	hpaV1 := Object{
		"apiVersion": "autoscaling/v1", "kind": "HorizontalPodAutoscaler",
		"metadata": map[string]any{"name": "hpa1", "namespace": "default"},
		"spec":     map[string]any{"scaleTargetRef": map[string]any{"kind": "Deployment", "name": "web"}, "targetCPUUtilizationPercentage": 80, "minReplicas": 1, "maxReplicas": 5},
		"status":   map[string]any{"currentCPUUtilizationPercentage": 45, "currentReplicas": 2, "desiredReplicas": 2},
	}
	out = renderDescribe(hpaV1, describeOptions{now: now, loc: time.UTC})
	if !strings.Contains(out, "Target CPU utilization:") || !strings.Contains(out, "45%") {
		t.Fatalf("HPA v1 = %s", out)
	}

	// PodDisruptionBudget with maxUnavailable and no selector
	pdb := Object{
		"apiVersion": "policy/v1", "kind": "PodDisruptionBudget",
		"metadata": map[string]any{"name": "pdb1", "namespace": "default"},
		"spec":     map[string]any{"maxUnavailable": "1"},
	}
	out = renderDescribe(pdb, describeOptions{now: now, loc: time.UTC})
	if !strings.Contains(out, "Max unavailable:") || !strings.Contains(out, "Selector:") || !strings.Contains(out, "<unset>") {
		t.Fatalf("PDB = %s", out)
	}
}
