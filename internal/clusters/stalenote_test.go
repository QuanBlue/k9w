package clusters

import (
	"context"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

// D6 of the authorization test: a refusal of the API server says the RBAC
// manifest is out of date only while k9w knows it is: an impersonation
// cluster whose table changed since the manifest was applied. Never for a
// shared-identity cluster (no manifest to apply for the table).
func TestStaleManifestNote(t *testing.T) {
	ctx := context.Background()
	api := newFakeAPI(t, true)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Groups: StaticGroups(allowlist)})
	if _, err := r.Add(ctx, Spec{ID: "prod", Server: api.srv.URL, CAData: api.ca(), Token: "t"}, false); err != nil {
		t.Fatal(err)
	}
	if n := r.staleNote("prod"); n != "" {
		t.Fatalf("a new cluster: %q", n)
	}
	if _, err := r.SetAccess(ctx, "prod", []AccessEntry{ent(SubjectUser, "alice", RoleViewer, "team-a")}); err != nil {
		t.Fatal(err)
	}
	if n := r.staleNote("prod"); n != StaleManifestNote {
		t.Fatalf("after a change of the table: %q", n)
	}
	if _, err := r.MarkApplied(ctx, "prod"); err != nil {
		t.Fatal(err)
	}
	if n := r.staleNote("prod"); n != "" {
		t.Fatalf("after the manifest was applied: %q", n)
	}
	if n := r.staleNote("nope"); n != "" {
		t.Fatalf("an unknown cluster: %q", n)
	}

	// Shared identity: never.
	a := newLowPrivAPI(t)
	labRights(a)
	s := sharedRegistry(t, a)
	if _, err := s.SetAccess(ctx, "low", []AccessEntry{ent(SubjectUser, "alice", RoleViewer, "team-a")}); err != nil {
		t.Fatal(err)
	}
	if n := s.staleNote("low"); n != "" {
		t.Fatalf("a shared-identity cluster: %q", n)
	}
}
