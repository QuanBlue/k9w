package app

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
)

func TestClusterAccessNamespaceValidationAPI(t *testing.T) {
	// 1. In-cluster primary with known rbac.accessNamespaces = ["team-a"].
	e := newClusterEnv(t, "--access-namespaces=team-a")
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")

	// Pre-seed a stale row in the primary table (simulating Helm shrinking rbac.accessNamespaces).
	e.app.Clusters.SetAccessNamespaces([]string{"team-a", "stale-ns"})
	if _, err := e.app.Clusters.SetAccess(context.Background(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleViewer, Namespaces: []string{"stale-ns"}},
	}); err != nil {
		t.Fatalf("seed stale row: %v", err)
	}
	e.app.Clusters.SetAccessNamespaces([]string{"team-a"})

	// Reject NEW namespace-scoped row outside rbac.accessNamespaces with 400 namespace_not_in_helm.
	bad := root.do(http.MethodPut, clustersPath+"/default", `{"access":[
		{"subject":"user","name":"alice","role":"viewer","namespaces":["stale-ns"]},
		{"subject":"user","name":"bob","role":"viewer","namespaces":["team-b"]}
	]}`)
	expect(t, bad, http.StatusBadRequest, "namespace_not_in_helm")
	if !strings.Contains(string(bad.body), "rbac.accessNamespaces") {
		t.Fatalf("expected message naming rbac.accessNamespaces, got %s", bad.body)
	}

	// Allow saving unchanged existing stale row alongside a new row in team-a and an all-namespaces row.
	good := root.do(http.MethodPut, clustersPath+"/default", `{"access":[
		{"subject":"user","name":"alice","role":"viewer","namespaces":["stale-ns"]},
		{"subject":"user","name":"bob","role":"viewer","namespaces":["team-a"]},
		{"subject":"user","name":"carol","role":"viewer","namespaces":[]}
	]}`)
	if good.status != http.StatusOK {
		t.Fatalf("expected 200 keeping stale row + adding allowed row, got %d %s", good.status, good.body)
	}
	var resp struct {
		Cluster clusters.AdminInfo `json:"cluster"`
	}
	if err := json.Unmarshal(good.body, &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !slices.ContainsFunc(resp.Cluster.Access, func(a clusters.AccessEntry) bool {
		return a.Name == "alice" && slices.Equal(a.Namespaces, []string{"stale-ns"})
	}) {
		t.Fatalf("stale row for alice was not preserved: %+v", resp.Cluster.Access)
	}

	// Remote cluster on the same in-cluster server is unrestricted.
	rAdd := root.post(clustersPath, addBody("prod", "https://prod.example.com:6443", `,"force":true,"access":[
		{"subject":"user","name":"bob","role":"viewer","namespaces":["remote-only"]}
	]`))
	if rAdd.status != http.StatusCreated {
		t.Fatalf("add remote cluster: %d %s", rAdd.status, rAdd.body)
	}
	rUpd := root.do(http.MethodPut, clustersPath+"/prod", `{"access":[
		{"subject":"user","name":"bob","role":"viewer","namespaces":["remote-only","another-ns"]}
	]}`)
	if rUpd.status != http.StatusOK {
		t.Fatalf("expected remote cluster update to be unrestricted, got %d %s", rUpd.status, rUpd.body)
	}

	// 2. Local mode (unknown accessNamespaces): unrestricted on primary cluster.
	local := newEnv(t)
	local.addUser("root", "k9w:super-admin")
	lroot := local.client()
	lroot.enroll("root")
	lUpd := lroot.do(http.MethodPut, clustersPath+"/default", `{"access":[
		{"subject":"user","name":"bob","role":"viewer","namespaces":["anything"]}
	]}`)
	if lUpd.status != http.StatusOK {
		t.Fatalf("expected local mode (unknown list) to be unrestricted, got %d %s", lUpd.status, lUpd.body)
	}
}
