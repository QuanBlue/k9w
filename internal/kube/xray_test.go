package kube

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const xrayPodSpec = `{"serviceAccountName":"runner",
 "imagePullSecrets":[{"name":"regcred"}],
 "volumes":[{"configMap":{"name":"conf"}},{"secret":{"secretName":"tls"}},{"persistentVolumeClaim":{"claimName":"data"}},
   {"projected":{"sources":[{"secret":{"name":"proj"}}]}}],
 "initContainers":[{"name":"setup"}],
 "containers":[{"name":"app","envFrom":[{"secretRef":{"name":"envs"}}],
   "env":[{"name":"PW","value":"literal-env-value"},{"name":"X","valueFrom":{"configMapKeyRef":{"name":"conf","key":"k"}}}]}]}`

func xrayAPI(forbidPods bool) http.Handler {
	lists := map[string]string{
		"/apis/apps/v1/namespaces/shop/replicasets": `{"items":[
			{"metadata":{"namespace":"shop","name":"web-new","uid":"rs1","ownerReferences":[{"uid":"d1","controller":true}]},"spec":{"replicas":1},"status":{"replicas":1,"readyReplicas":1}},
			{"metadata":{"namespace":"shop","name":"web-old","uid":"rs0","ownerReferences":[{"uid":"d1","controller":true}]},"spec":{"replicas":0},"status":{}},
			{"metadata":{"namespace":"shop","name":"other","uid":"rs9","ownerReferences":[{"uid":"d9","controller":true}]},"spec":{"replicas":1}}]}`,
		"/api/v1/namespaces/shop/pods": `{"items":[
			{"metadata":{"namespace":"shop","name":"web-new-a","uid":"p1","ownerReferences":[{"uid":"rs1","controller":true}]},"spec":` + xrayPodSpec + `,
			 "status":{"phase":"Running","containerStatuses":[{"name":"app","ready":true,"state":{"running":{}}}],
			 "initContainerStatuses":[{"name":"setup","state":{"terminated":{"reason":"Completed"}}}]}}]}`,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/apis/apps/v1/namespaces/shop/deployments/web":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"web","uid":"d1"},"spec":{"replicas":1,"template":{"spec":`+xrayPodSpec+`}},"status":{"readyReplicas":1}}`)
		case forbidPods && strings.HasSuffix(r.URL.Path, "/pods"):
			w.WriteHeader(403)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"pods is forbidden"}`)
		case lists[r.URL.Path] != "":
			io.WriteString(w, lists[r.URL.Path])
		default:
			// A referenced object (ConfigMap, Secret, claim, account) is never read.
			w.WriteHeader(500)
			io.WriteString(w, `{"kind":"Status","code":500,"reason":"InternalError","message":"unexpected `+r.URL.Path+`"}`)
		}
	})
}

func xrayLines(nodes []*XRayNode, depth int) []string {
	var out []string
	for _, n := range nodes {
		out = append(out, strings.Repeat(" ", depth)+n.Kind+" "+n.Name)
		out = append(out, xrayLines(n.Children, depth+1)...)
	}
	return out
}

func TestXRayDeployment(t *testing.T) {
	c := testClient(t, xrayAPI(false))
	tree, err := c.XRay(context.Background(), deploymentsGVR, "shop", "web", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(xrayLines(tree.Nodes, 0), "\n")
	want := `Deployment web
 ReplicaSet web-new
  Pod web-new-a
   InitContainer setup
   Container app
   ServiceAccount runner
   ConfigMap conf
   Secret envs
   Secret proj
   Secret regcred
   Secret tls
   PersistentVolumeClaim data
 Note 1 earlier ReplicaSet(s) without pods`
	if got != want {
		t.Fatalf("tree:\n%s", got)
	}
	b, _ := json.Marshal(tree)
	if strings.Contains(string(b), "literal-env-value") {
		t.Fatalf("an environment value is in the tree: %s", b)
	}
	pod := tree.Nodes[0].Children[0].Children[0]
	if pod.Status != "Running" || pod.Children[1].Status != "running" || pod.Children[0].Status != "terminated: Completed" {
		t.Fatalf("states: %q %q %q", pod.Status, pod.Children[0].Status, pod.Children[1].Status)
	}
}

func TestXRayScaledToZeroShowsWhatTheTemplateUses(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis/apps/v1/namespaces/shop/deployments/idle":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"idle","uid":"d1"},"spec":{"replicas":0,"template":{"spec":{"volumes":[{"persistentVolumeClaim":{"claimName":"data"}}]}}}}`)
		case "/apis/apps/v1/namespaces/shop/replicasets":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"shop","name":"idle-1","uid":"rs1","ownerReferences":[{"uid":"d1"}]},"spec":{"replicas":0}}]}`)
		case "/api/v1/namespaces/shop/pods":
			io.WriteString(w, `{"items":[]}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	tree, err := c.XRay(context.Background(), deploymentsGVR, "shop", "idle", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "Deployment idle\n Note 1 earlier ReplicaSet(s) without pods\n PersistentVolumeClaim data"
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != want {
		t.Fatalf("tree:\n%s", got)
	}
}

func TestXRaySaysWhatItMayNotList(t *testing.T) {
	c := testClient(t, xrayAPI(true))
	tree, err := c.XRay(context.Background(), deploymentsGVR, "shop", "web", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(xrayLines(tree.Nodes, 0), "\n")
	if !strings.Contains(got, "Note no access to pods") || strings.Contains(got, "web-new-a") {
		t.Fatalf("tree:\n%s", got)
	}
}

func TestXRayLeavesOutHiddenNamespaces(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/services":
			io.WriteString(w, `{"items":[
				{"metadata":{"namespace":"shop","name":"web"},"spec":{"selector":{"app":"web"}}},
				{"metadata":{"namespace":"k9w","name":"k9w"},"spec":{"selector":{"app":"web"}}}]}`)
		case "/api/v1/pods":
			io.WriteString(w, `{"items":[
				{"metadata":{"namespace":"shop","name":"a","labels":{"app":"web"}},"spec":{}},
				{"metadata":{"namespace":"k9w","name":"hidden-pod","labels":{"app":"web"}},"spec":{"volumes":[{"secret":{"secretName":"hidden-secret"}}]}}]}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	tree, err := c.XRay(context.Background(), servicesGVR, "", "", func(ns, _ string) bool { return ns == "k9w" })
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(tree)
	if strings.Contains(string(b), "k9w") || strings.Contains(string(b), "hidden") {
		t.Fatalf("a protected namespace is in the tree: %s", b)
	}
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != "Service web\n Pod a" {
		t.Fatalf("tree:\n%s", got)
	}
}

func TestXRayRefusesOtherResources(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { t.Errorf("unexpected %s", r.URL.Path) }))
	_, err := c.XRay(context.Background(), GVR{Version: "v1", Resource: "secrets"}, "shop", "db", nil)
	if se, ok := AsStatus(err); !ok || se.Code != 400 {
		t.Fatalf("%v", err)
	}
}

func TestJobRowsCarryTheirController(t *testing.T) {
	table, err := decodeTable(json.NewDecoder(strings.NewReader(`{"kind":"Table","columnDefinitions":[{"name":"Name"}],"rows":[
		{"cells":["a"],"object":{"metadata":{"uid":"j1","name":"a","ownerReferences":[{"uid":"other"},{"uid":"cj","controller":true}]}}},
		{"cells":["b"],"object":{"metadata":{"uid":"j2","name":"b"}}}]}`)), jobsGVR)
	if err != nil {
		t.Fatal(err)
	}
	if table.Rows[0].Controller != "cj" || table.Rows[1].Controller != "" || table.Rows[0].Meta().UID != "j1" {
		t.Fatalf("%+v", table.Rows)
	}
}

// D5 of the authorization test: an all-namespace tree for an account limited to
// namespaces reads each of them (never a cluster-wide list) and shows nothing
// of another namespace.
func TestXRayInReadsEachNamespace(t *testing.T) {
	var paths []string
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/namespaces/team-a/services":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"team-a","name":"web"},"spec":{"selector":{"app":"web"}}}]}`)
		case "/api/v1/namespaces/team-b/services":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"team-b","name":"api"},"spec":{"selector":{"app":"api"}}}]}`)
		case "/api/v1/namespaces/team-a/pods":
			// An object of another namespace in the answer is never shown.
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"team-a","name":"a","labels":{"app":"web"}},"spec":{}},
				{"metadata":{"namespace":"other","name":"stray","labels":{"app":"web"}},"spec":{}}]}`)
		case "/api/v1/namespaces/team-b/pods":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"team-b","name":"b","labels":{"app":"api"}},"spec":{}}]}`)
		default:
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden"}`)
		}
	}))
	tree, err := c.XRayIn(context.Background(), servicesGVR, []string{"team-a", "team-b"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != "Service web\n Pod a\nService api\n Pod b" {
		t.Fatalf("tree:\n%s", got)
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, "/api/v1/namespaces/team-") {
			t.Fatalf("a list outside the namespaces: %s", p)
		}
	}
	// No namespace: an empty tree, nothing asked.
	paths = nil
	if tree, err := c.XRayIn(context.Background(), servicesGVR, nil, nil); err != nil || len(tree.Nodes) != 0 || len(paths) != 0 {
		t.Fatalf("%+v %v %v", tree, err, paths)
	}
}
