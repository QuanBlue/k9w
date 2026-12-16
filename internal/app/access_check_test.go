package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
)

func TestAccessCheckEndpointAuthzAndRemoteCluster(t *testing.T) {
	e := newEnv(t)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:viewer")

	root := e.client()
	root.enroll("root")
	bob := e.client()
	bob.enroll("bob")

	var ssarCalls atomic.Int32
	remoteAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"gitVersion":"v1.31.0"}`))
		case "/readyz":
			_, _ = w.Write([]byte(`ok`))
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			ssarCalls.Add(1)
			group := r.Header.Get("Impersonate-Group")
			if group == "k9w:ns:blocked:viewer" {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"kind": "Status", "status": "Failure", "reason": "Forbidden", "code": 403,
					"message": `groups "k9w:ns:blocked:viewer" is forbidden: User "system:serviceaccount:k9w:k9w" cannot impersonate resource "groups" in API group "" at the cluster scope`,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": map[string]any{"allowed": group == "k9w:ns:ready:viewer"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(remoteAPI.Close)

	// Add remote cluster with cluster-admin row for cadmin and namespace-scoped rows.
	body := addBody("prod", remoteAPI.URL, `,"force":true,"access":[
		{"subject":"user","name":"cadmin","role":"cluster-admin","namespaces":[]},
		{"subject":"user","name":"bob","role":"viewer","namespaces":["ready","nobind","blocked"]}
	]`)
	if r := root.post(clustersPath, body); r.status != http.StatusCreated {
		t.Fatalf("add prod: %d %s", r.status, r.body)
	}
	// Create and enroll cadmin after adding prod so its account starts ready.
	e.addUser("cadmin", "k9w:viewer")
	cadmin := e.client()
	cadmin.enroll("cadmin")

	// Non-admin user is refused.
	expect(t, bob.do(http.MethodGet, clustersPath+"/prod/access/check", ""), http.StatusForbidden, "admin_required")
	// Unauthenticated user is refused.
	anon := e.client()
	expect(t, anon.do(http.MethodGet, clustersPath+"/prod/access/check", ""), http.StatusUnauthorized, "unauthenticated")

	// Super-admin checks unknown cluster -> 404.
	expect(t, root.do(http.MethodGet, clustersPath+"/missing/access/check", ""), http.StatusNotFound, "unknown_cluster")

	// Cluster admin of prod can check prod, but NOT default.
	expect(t, cadmin.do(http.MethodGet, clustersPath+"/default/access/check", ""), http.StatusForbidden, "cluster_admin_required")

	r := cadmin.do(http.MethodGet, clustersPath+"/prod/access/check", "")
	if r.status != http.StatusOK {
		t.Fatalf("cadmin check prod: %d %s", r.status, r.body)
	}
	var got clusters.AccessCheckResult
	if err := json.Unmarshal(r.body, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Cluster != "prod" || got.Cached || len(got.Items) != 3 {
		t.Fatalf("unexpected response: %+v", got)
	}
	statuses := map[string]string{}
	for _, it := range got.Items {
		statuses[it.Namespace] = it.Status
	}
	if statuses["ready"] != clusters.AccessCheckOK ||
		statuses["nobind"] != clusters.AccessCheckNoBinding ||
		statuses["blocked"] != clusters.AccessCheckImpersonationNotAllowed {
		t.Fatalf("unexpected statuses: %+v", statuses)
	}
	callsAfterFirst := ssarCalls.Load()

	// Cached on second call by super-admin.
	r2 := root.do(http.MethodGet, clustersPath+"/prod/access/check", "")
	if r2.status != http.StatusOK {
		t.Fatalf("root check prod: %d %s", r2.status, r2.body)
	}
	var got2 clusters.AccessCheckResult
	_ = json.Unmarshal(r2.body, &got2)
	if !got2.Cached || ssarCalls.Load() != callsAfterFirst {
		t.Fatalf("expected cached response without new API calls: cached=%v calls=%d/%d", got2.Cached, ssarCalls.Load(), callsAfterFirst)
	}

	// ?refresh=1 bypasses cache.
	r3 := root.do(http.MethodGet, clustersPath+"/prod/access/check?refresh=1", "")
	if r3.status != http.StatusOK {
		t.Fatalf("root refresh check prod: %d %s", r3.status, r3.body)
	}
	var got3 clusters.AccessCheckResult
	_ = json.Unmarshal(r3.body, &got3)
	if got3.Cached || ssarCalls.Load() <= callsAfterFirst {
		t.Fatalf("expected refresh to bypass cache: cached=%v calls=%d/%d", got3.Cached, ssarCalls.Load(), callsAfterFirst)
	}
}
