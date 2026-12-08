package kube

import (
	"context"
	"encoding/json"
	"fmt"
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

func TestXRayPodOwnerChainsNodeServicesAndContainers(t *testing.T) {
	var hits map[string]int
	resetHits := func() { hits = map[string]int{} }
	forbidNodes := false
	forbidRS := false
	forbidSvc := false

	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.Path]++
		switch r.URL.Path {
		case "/api/v1/namespaces/shop/pods/web-rs-a":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"web-rs-a","uid":"p1","labels":{"app":"web","tier":"fe"},"ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"web-rs","uid":"rs1","controller":true}]},"spec":{"nodeName":"node-1","serviceAccountName":"runner","containers":[{"name":"app","image":"nginx:1.27"}],"ephemeralContainers":[{"name":"dbg","image":"busybox:1.36","envFrom":[{"configMapRef":{"name":"dbg-cm"}}],"env":[{"name":"TOK","value":"secret-val"},{"name":"K","valueFrom":{"secretKeyRef":{"name":"dbg-sec","key":"k"}}}]}]},"status":{"phase":"Running","containerStatuses":[{"name":"app","ready":true,"restartCount":3,"state":{"running":{}}}],"ephemeralContainerStatuses":[{"name":"dbg","restartCount":0,"state":{"running":{}}}]}}`)
		case "/api/v1/namespaces/shop/pods/db-0":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"db-0","uid":"p-sts","ownerReferences":[{"apiVersion":"apps/v1","kind":"StatefulSet","name":"db","uid":"sts1","controller":true}]},"spec":{"nodeName":"node-2"},"status":{"phase":"Running"}}`)
		case "/api/v1/namespaces/shop/pods/agent-1":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"agent-1","uid":"p-ds","ownerReferences":[{"apiVersion":"apps/v1","kind":"DaemonSet","name":"agent","uid":"ds1","controller":true}]},"spec":{"nodeName":"node-3"},"status":{"phase":"Running"}}`)
		case "/api/v1/namespaces/shop/pods/cron-job-p":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"cron-job-p","uid":"p-cj","ownerReferences":[{"apiVersion":"batch/v1","kind":"Job","name":"nightly-1","uid":"j1","controller":true}]},"spec":{"nodeName":"node-1"},"status":{"phase":"Succeeded"}}`)
		case "/api/v1/namespaces/shop/pods/bare":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"bare","uid":"p-bare"},"spec":{"nodeName":"node-missing"},"status":{"phase":"Running"}}`)
		case "/api/v1/namespaces/shop/pods/static-p":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"static-p","uid":"p-st","ownerReferences":[{"apiVersion":"v1","kind":"Node","name":"node-1","controller":true}]},"spec":{"nodeName":"node-1"},"status":{"phase":"Running"}}`)
		case "/api/v1/namespaces/shop/pods/crd-p":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"crd-p","uid":"p-crd","ownerReferences":[{"apiVersion":"argoproj.io/v1alpha1","kind":"Rollout","name":"web-ro","uid":"ro1"}]},"spec":{},"status":{"phase":"Running"}}`)
		case "/api/v1/namespaces/shop/pods/orphan-p":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"orphan-p","uid":"p-orp","ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"gone-rs","uid":"gone","controller":true}]},"spec":{},"status":{"phase":"Running"}}`)
		case "/api/v1/namespaces/shop/pods/nouid-p":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"nouid-p","uid":"p-nu","ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"web-rs","controller":true}]},"spec":{},"status":{"phase":"Running"}}`)
		case "/api/v1/namespaces/shop/pods/cycle-p":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"cycle-p","uid":"p-cyc","ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"cyc-rs","uid":"cyc1","controller":true}]},"spec":{},"status":{"phase":"Running"}}`)
		case "/api/v1/namespaces/shop/pods":
			io.WriteString(w, `{"items":[
				{"metadata":{"namespace":"shop","name":"web-rs-a","uid":"p1","labels":{"app":"web"},"ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"web-rs","uid":"rs1","controller":true}]},"spec":{"nodeName":"node-1"},"status":{"phase":"Running"}},
				{"metadata":{"namespace":"shop","name":"web-rs-b","uid":"p2","labels":{"app":"web"},"ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"web-rs","uid":"rs1","controller":true}]},"spec":{"nodeName":"node-1"},"status":{"phase":"Running"}},
				{"metadata":{"namespace":"shop","name":"bare","uid":"p-bare"},"spec":{},"status":{"phase":"Running"}}
			]}`)
		case "/apis/apps/v1/namespaces/shop/replicasets":
			if forbidRS {
				w.WriteHeader(403)
				io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden"}`)
				return
			}
			io.WriteString(w, `{"items":[
				{"metadata":{"namespace":"shop","name":"web-rs","uid":"rs1","ownerReferences":[{"apiVersion":"apps/v1","kind":"Deployment","name":"web","uid":"d1","controller":true}]},"spec":{"replicas":2},"status":{"replicas":2,"readyReplicas":2}},
				{"metadata":{"namespace":"shop","name":"cyc-rs","uid":"cyc1","ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"cyc-rs","uid":"cyc1","controller":true}]},"spec":{"replicas":1},"status":{"replicas":1,"readyReplicas":1}}
			]}`)
		case "/apis/apps/v1/namespaces/shop/deployments":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"shop","name":"web","uid":"d1"},"spec":{"replicas":2},"status":{"readyReplicas":2}}]}`)
		case "/apis/apps/v1/namespaces/shop/statefulsets":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"shop","name":"db","uid":"sts1"},"spec":{"replicas":1},"status":{"readyReplicas":1}}]}`)
		case "/apis/apps/v1/namespaces/shop/daemonsets":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"shop","name":"agent","uid":"ds1"},"status":{"numberReady":1,"desiredNumberScheduled":1}}]}`)
		case "/apis/batch/v1/namespaces/shop/jobs":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"shop","name":"nightly-1","uid":"j1","ownerReferences":[{"apiVersion":"batch/v1","kind":"CronJob","name":"nightly","uid":"cj1","controller":true}]},"status":{"succeeded":1}}]}`)
		case "/apis/batch/v1/namespaces/shop/cronjobs":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"shop","name":"nightly","uid":"cj1"},"spec":{"schedule":"0 3 * * *"}}]}`)
		case "/api/v1/namespaces/shop/services":
			if forbidSvc {
				w.WriteHeader(403)
				io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden"}`)
				return
			}
			io.WriteString(w, `{"items":[
				{"metadata":{"namespace":"shop","name":"web-svc"},"spec":{"type":"ClusterIP","selector":{"app":"web"}}},
				{"metadata":{"namespace":"shop","name":"web-fe"},"spec":{"type":"NodePort","selector":{"app":"web","tier":"fe"}}},
				{"metadata":{"namespace":"shop","name":"other-svc"},"spec":{"type":"ClusterIP","selector":{"app":"other"}}},
				{"metadata":{"namespace":"shop","name":"nosel-svc"},"spec":{"type":"ClusterIP"}}
			]}`)
		case "/api/v1/namespaces/shop/services/web-svc":
			io.WriteString(w, `{"metadata":{"namespace":"shop","name":"web-svc"},"spec":{"type":"ClusterIP","selector":{"app":"web"}}}`)
		case "/api/v1/nodes":
			if forbidNodes {
				w.WriteHeader(403)
				io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden"}`)
				return
			}
			io.WriteString(w, `{"items":[
				{"metadata":{"name":"node-1"},"status":{"conditions":[{"type":"Ready","status":"True"}]}},
				{"metadata":{"name":"node-2"},"spec":{"unschedulable":true},"status":{"conditions":[{"type":"Ready","status":"False"}]}},
				{"metadata":{"name":"node-3"},"status":{"conditions":[]}}
			]}`)
		default:
			w.WriteHeader(500)
			io.WriteString(w, `{"kind":"Status","code":500,"message":"unexpected `+r.URL.Path+`"}`)
		}
	})

	c := testClient(t, srv)

	// 1. Pod <- ReplicaSet <- Deployment + Node + Services + EphemeralContainer + Refs
	resetHits()
	tree, err := c.XRay(context.Background(), podsGVR, "shop", "web-rs-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `Deployment web
 ReplicaSet web-rs
  Pod web-rs-a
   Container app
   EphemeralContainer dbg
   Node node-1
   Service web-fe
   Service web-svc
   ServiceAccount runner
   ConfigMap dbg-cm
   Secret dbg-sec`
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != want {
		t.Fatalf("pod rs->deploy:\n%s\nwant:\n%s", got, want)
	}
	b, _ := json.Marshal(tree)
	if strings.Contains(string(b), "secret-val") {
		t.Fatalf("ephemeral env value leaked: %s", b)
	}
	dep := tree.Nodes[0]
	rs := dep.Children[0]
	pod := rs.Children[0]
	if dep.Resource != "deployments" || rs.Resource != "replicasets" || !pod.Focus {
		t.Fatalf("owners/focus: %+v %+v %+v", dep, rs, pod)
	}
	if pod.Children[0].Image != "nginx:1.27" || pod.Children[0].Restarts == nil || *pod.Children[0].Restarts != 3 {
		t.Fatalf("container metadata: %+v", pod.Children[0])
	}
	if pod.Children[2].Kind != "Node" || pod.Children[2].Resource != "nodes" || pod.Children[2].Status != "Ready" {
		t.Fatalf("node child: %+v", pod.Children[2])
	}
	if pod.Children[3].Kind != "Service" || pod.Children[3].Resource != "services" || pod.Children[3].Status != "NodePort" {
		t.Fatalf("service child: %+v", pod.Children[3])
	}

	// 2. Pod <- StatefulSet (node NotReady,SchedulingDisabled)
	tree, err = c.XRay(context.Background(), podsGVR, "shop", "db-0", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != "StatefulSet db\n Pod db-0\n  Node node-2" {
		t.Fatalf("sts:\n%s", got)
	}
	if st := tree.Nodes[0].Children[0].Children[0].Status; st != "NotReady,SchedulingDisabled" {
		t.Fatalf("node-2 status = %q", st)
	}

	// 3. Pod <- DaemonSet (node Unknown)
	tree, err = c.XRay(context.Background(), podsGVR, "shop", "agent-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != "DaemonSet agent\n Pod agent-1\n  Node node-3" {
		t.Fatalf("ds:\n%s", got)
	}
	if st := tree.Nodes[0].Children[0].Children[0].Status; st != "Unknown" {
		t.Fatalf("node-3 status = %q", st)
	}

	// 4. Pod <- Job <- CronJob
	tree, err = c.XRay(context.Background(), podsGVR, "shop", "cron-job-p", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != "CronJob nightly\n Job nightly-1\n  Pod cron-job-p\n   Node node-1" {
		t.Fatalf("cj:\n%s", got)
	}

	// 5. Bare pod (node missing from list stays openable with empty status)
	tree, err = c.XRay(context.Background(), podsGVR, "shop", "bare", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != "Pod bare\n Node node-missing" {
		t.Fatalf("bare:\n%s", got)
	}
	if nd := tree.Nodes[0].Children[0]; nd.Resource != "nodes" || nd.Status != "" {
		t.Fatalf("missing node child: %+v", nd)
	}

	// 6. Static pod (v1 Node owner not duplicated above pod), CRD owner, deleted owner, no-uid owner, cycle
	for _, tc := range []struct {
		pod  string
		want string
	}{
		{"static-p", "Pod static-p\n Node node-1"},
		{"crd-p", "Rollout web-ro\n Pod crd-p"},
		{"orphan-p", "ReplicaSet gone-rs\n Pod orphan-p"},
		{"nouid-p", "Deployment web\n ReplicaSet web-rs\n  Pod nouid-p"},
		{"cycle-p", "ReplicaSet cyc-rs\n Pod cycle-p"},
	} {
		tree, err = c.XRay(context.Background(), podsGVR, "shop", tc.pod, nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.pod, err)
		}
		if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != tc.want {
			t.Fatalf("%s:\n%s\nwant:\n%s", tc.pod, got, tc.want)
		}
	}

	// 7. Forbidden Nodes, ReplicaSets, and Services: tree still succeeds, Node & RS are non-openable.
	forbidNodes, forbidRS, forbidSvc = true, true, true
	tree, err = c.XRay(context.Background(), podsGVR, "shop", "web-rs-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	rsNode := tree.Nodes[0]
	podNode := rsNode.Children[0]
	nodeChild := podNode.Children[2]
	if rsNode.Kind != "ReplicaSet" || rsNode.Resource != "" || nodeChild.Kind != "Node" || nodeChild.Name != "node-1" || nodeChild.Resource != "" || nodeChild.Status != "" {
		t.Fatalf("forbidden degradation: rs=%+v node=%+v", rsNode, nodeChild)
	}
	forbidNodes, forbidRS, forbidSvc = false, false, false

	// 8. All-pods xray merges shared owner ancestors and lists each kind at most once.
	resetHits()
	tree, err = c.XRay(context.Background(), podsGVR, "shop", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantAll := `Pod bare
Deployment web
 ReplicaSet web-rs
  Pod web-rs-a
   Node node-1
   Service web-svc
  Pod web-rs-b
   Node node-1
   Service web-svc`
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != wantAll {
		t.Fatalf("all pods:\n%s\nwant:\n%s", got, wantAll)
	}
	for p, n := range hits {
		if n != 1 {
			t.Fatalf("path %s listed %d times, want 1", p, n)
		}
	}

	// 9. Service root does not repeat itself under its selected pods.
	tree, err = c.XRay(context.Background(), servicesGVR, "shop", "web-svc", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); strings.Contains(got, "   Service web-svc") {
		t.Fatalf("parent service repeated:\n%s", got)
	}

	// 10. Hide filter hides root pod, hidden owner, and hidden node.
	tree, err = c.XRay(context.Background(), podsGVR, "shop", "web-rs-a", func(ns, name string) bool { return name == "web-rs-a" })
	if err != nil || len(tree.Nodes) != 0 {
		t.Fatalf("hidden pod leaked: %+v %v", tree, err)
	}
	tree, err = c.XRay(context.Background(), podsGVR, "shop", "web-rs-a", func(ns, name string) bool { return name == "web" || name == "node-1" })
	if err != nil {
		t.Fatal(err)
	}
	gotHidden := strings.Join(xrayLines(tree.Nodes, 0), "\n")
	if strings.Contains(gotHidden, "Deployment web") || strings.Contains(gotHidden, "Node node-1") || !strings.Contains(gotHidden, "ReplicaSet web-rs") {
		t.Fatalf("hidden owner/node:\n%s", gotHidden)
	}
}

func TestXRayContainerStatesAndLimits(t *testing.T) {
	// Container status variations, fallback image, init/regular/ephemeral, Failed pod OOMKilled.
	pod := Object{
		"spec": map[string]any{
			"initContainers": []any{
				map[string]any{"name": "init-run", "image": "busybox:1.36"},
				map[string]any{"name": "init-done", "image": "busybox:1.36"},
			},
			"containers": []any{
				map[string]any{"name": "ok", "image": "nginx:1.27"},
				map[string]any{"name": "notready", "image": "nginx:1.27"},
				map[string]any{"name": "crash-oom"},
				map[string]any{"name": "crash-reason", "image": "app:1"},
				map[string]any{"name": "crash-exit", "image": "app:1"},
				map[string]any{"name": "wait-bare", "image": "app:1"},
				map[string]any{"name": "term-oom", "image": "app:1"},
				map[string]any{"name": "term-exit", "image": "app:1"},
				map[string]any{"name": "term-bare", "image": "app:1"},
				map[string]any{"name": "empty-state", "image": "app:1"},
				map[string]any{"name": "no-status", "image": "app:1"},
			},
			"ephemeralContainers": []any{
				map[string]any{"name": "debug", "image": "alpine:3.20"},
			},
		},
		"status": map[string]any{
			"phase": "Failed",
			"initContainerStatuses": []any{
				map[string]any{"name": "init-run", "ready": false, "restartCount": 0, "state": map[string]any{"running": map[string]any{}}},
				map[string]any{"name": "init-done", "ready": false, "restartCount": 0, "state": map[string]any{"terminated": map[string]any{"reason": "Completed", "exitCode": 0}}},
			},
			"containerStatuses": []any{
				map[string]any{"name": "ok", "ready": true, "restartCount": 0, "state": map[string]any{"running": map[string]any{}}},
				map[string]any{"name": "notready", "ready": false, "restartCount": 1, "state": map[string]any{"running": map[string]any{}}},
				map[string]any{"name": "crash-oom", "image": "fallback:1", "restartCount": 12, "state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}, "lastState": map[string]any{"terminated": map[string]any{"reason": "OOMKilled", "exitCode": 137}}},
				map[string]any{"name": "crash-reason", "restartCount": 2, "state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}, "lastState": map[string]any{"terminated": map[string]any{"reason": "Error"}}},
				map[string]any{"name": "crash-exit", "restartCount": 4, "state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}, "lastState": map[string]any{"terminated": map[string]any{"exitCode": 2}}},
				map[string]any{"name": "wait-bare", "restartCount": 0, "state": map[string]any{"waiting": map[string]any{}}},
				map[string]any{"name": "term-oom", "restartCount": 5, "state": map[string]any{"terminated": map[string]any{"reason": "OOMKilled", "exitCode": 137}}},
				map[string]any{"name": "term-exit", "restartCount": 0, "state": map[string]any{"terminated": map[string]any{"exitCode": 1}}},
				map[string]any{"name": "term-bare", "restartCount": 0, "state": map[string]any{"terminated": map[string]any{}}},
				map[string]any{"name": "empty-state", "restartCount": 0, "state": map[string]any{}},
			},
			"ephemeralContainerStatuses": []any{
				map[string]any{"name": "debug", "restartCount": 0, "state": map[string]any{"running": map[string]any{}}},
			},
		},
	}
	if st := xrayPodStatus(pod); st != "CrashLoopBackOff" {
		t.Fatalf("waiting pod status = %q", st)
	}
	failedPod := Object{
		"status": map[string]any{
			"phase": "Failed",
			"containerStatuses": []any{
				map[string]any{"name": "a", "state": map[string]any{"terminated": map[string]any{"reason": "OOMKilled", "exitCode": 137}}},
			},
		},
	}
	if st := xrayPodStatus(failedPod); st != "OOMKilled" {
		t.Fatalf("failed pod status = %q", st)
	}

	cs := xrayContainers(pod)
	want := map[string]struct {
		kind, status, image string
		restarts            int64
	}{
		"init-run":     {"InitContainer", "running", "busybox:1.36", 0},
		"init-done":    {"InitContainer", "terminated: Completed", "busybox:1.36", 0},
		"ok":           {"Container", "running", "nginx:1.27", 0},
		"notready":     {"Container", "running, not ready", "nginx:1.27", 1},
		"crash-oom":    {"Container", "waiting: CrashLoopBackOff (last: OOMKilled, exit 137)", "fallback:1", 12},
		"crash-reason": {"Container", "waiting: CrashLoopBackOff (last: Error)", "app:1", 2},
		"crash-exit":   {"Container", "waiting: CrashLoopBackOff (last: exit 2)", "app:1", 4},
		"wait-bare":    {"Container", "waiting", "app:1", 0},
		"term-oom":     {"Container", "terminated: OOMKilled (exit 137)", "app:1", 5},
		"term-exit":    {"Container", "terminated: exit 1", "app:1", 0},
		"term-bare":    {"Container", "terminated", "app:1", 0},
		"empty-state":  {"Container", "", "app:1", 0},
		"no-status":    {"Container", "", "app:1", 0},
		"debug":        {"EphemeralContainer", "running", "alpine:3.20", 0},
	}
	if len(cs) != len(want) {
		t.Fatalf("len=%d want=%d", len(cs), len(want))
	}
	for _, c := range cs {
		w := want[c.Name]
		if c.Kind != w.kind || c.Status != w.status || c.Image != w.image || c.Restarts == nil || *c.Restarts != w.restarts {
			t.Errorf("%s: got %+v (restarts=%v) want %+v", c.Name, c, c.Restarts, w)
		}
	}

	// Budget exhaustion during attachPod (ancestor budget and podNode budget).
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis/apps/v1/namespaces/shop/replicasets":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"shop","name":"rs1","uid":"rs1","ownerReferences":[{"apiVersion":"apps/v1","kind":"Deployment","name":"d1","uid":"d1","controller":true}]}}]}`)
		case "/apis/apps/v1/namespaces/shop/deployments":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"shop","name":"d1","uid":"d1"}}]}`)
		case "/api/v1/nodes":
			var many strings.Builder
			many.WriteString(`{"items":[`)
			for i := range maxListItems {
				if i > 0 {
					many.WriteByte(',')
				}
				fmt.Fprintf(&many, `{"metadata":{"name":"n%d"}}`, i)
			}
			many.WriteString(`]}`)
			io.WriteString(w, many.String())
		default:
			io.WriteString(w, `{"items":[]}`)
		}
	}))
	podObj := &xrayObj{
		ns: "shop", name: "p1", uid: "p1",
		ownerRefs: []xrayOwnerRef{{apiVersion: "apps/v1", kind: "ReplicaSet", name: "rs1", uid: "rs1", controller: true}},
	}
	// Budget full before ancestor
	b1 := &xrayBuilder{ctx: context.Background(), c: c, ns: "shop", lists: map[GVR]*xrayList{}, nodes: maxXRayNodes}
	var r1 []*XRayNode
	b1.attachPod(&r1, map[string]*XRayNode{}, podObj, true)
	if !b1.cut || len(r1) != 0 {
		t.Fatalf("ancestor budget: cut=%v len=%d", b1.cut, len(r1))
	}
	// Budget allows ancestors (2) but not the pod itself
	b2 := &xrayBuilder{ctx: context.Background(), c: c, ns: "shop", lists: map[GVR]*xrayList{}, nodes: maxXRayNodes - 2}
	var r2 []*XRayNode
	b2.attachPod(&r2, map[string]*XRayNode{}, podObj, true)
	if !b2.cut || len(r2) != 1 || len(r2[0].Children[0].Children) != 0 {
		t.Fatalf("pod budget: cut=%v r2=%+v", b2.cut, r2)
	}
	// Node list hitting maxListItems marks truncated, and skips hidden nodes
	b3 := &xrayBuilder{ctx: context.Background(), c: c, ns: "shop", hide: func(_, name string) bool { return name == "n0" }, lists: map[GVR]*xrayList{}}
	l3 := b3.listNodes()
	if !b3.cut || l3.byName["n0"] != nil || l3.byName["n1"] == nil {
		t.Fatalf("listNodes cut=%v n0=%v n1=%v", b3.cut, l3.byName["n0"], l3.byName["n1"])
	}
}

func TestXRayInPodsFansOutPerNamespaceWithOwnersServicesAndForbiddenNodes(t *testing.T) {
	var paths []string
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/namespaces/team-a/pods":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"team-a","name":"web-rs-1","uid":"p1","labels":{"app":"web"},"ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"web-rs","uid":"rs1","controller":true}]},"spec":{"nodeName":"n1"},"status":{"phase":"Running"}}]}`)
		case "/api/v1/namespaces/team-b/pods":
			io.WriteString(w, `{"items":[]}`)
		case "/apis/apps/v1/namespaces/team-a/replicasets":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"team-a","name":"web-rs","uid":"rs1","ownerReferences":[{"apiVersion":"apps/v1","kind":"Deployment","name":"web","uid":"d1","controller":true}]},"spec":{"replicas":1},"status":{"replicas":1,"readyReplicas":1}}]}`)
		case "/apis/apps/v1/namespaces/team-b/replicasets":
			io.WriteString(w, `{"items":[]}`)
		case "/apis/apps/v1/namespaces/team-a/deployments":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"team-a","name":"web","uid":"d1"},"spec":{"replicas":1},"status":{"readyReplicas":1}}]}`)
		case "/apis/apps/v1/namespaces/team-b/deployments":
			io.WriteString(w, `{"items":[]}`)
		case "/api/v1/namespaces/team-a/services":
			io.WriteString(w, `{"items":[{"metadata":{"namespace":"team-a","name":"web-svc"},"spec":{"type":"ClusterIP","selector":{"app":"web"}}}]}`)
		case "/api/v1/namespaces/team-b/services":
			io.WriteString(w, `{"items":[]}`)
		case "/api/v1/nodes":
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden"}`)
		default:
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden"}`)
		}
	}))
	tree, err := c.XRayIn(context.Background(), podsGVR, []string{"team-a", "team-b"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "Deployment web\n ReplicaSet web-rs\n  Pod web-rs-1\n   Node n1\n   Service web-svc"
	if got := strings.Join(xrayLines(tree.Nodes, 0), "\n"); got != want {
		t.Fatalf("tree:\n%s\nwant:\n%s", got, want)
	}
	nodeLine := tree.Nodes[0].Children[0].Children[0].Children[0]
	if nodeLine.Kind != "Node" || nodeLine.Resource != "" {
		t.Fatalf("forbidden node in XRayIn should not be openable: %+v", nodeLine)
	}
	for _, p := range paths {
		if p != "/api/v1/nodes" && !strings.Contains(p, "/namespaces/team-") {
			t.Fatalf("unexpected cluster-wide namespaced list: %s", p)
		}
	}
}
