package clusters

import (
	"context"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

type mutableGroups struct {
	list []string
}

func (m *mutableGroups) Allowed() []string { return m.list }

func TestShrinkingAuthGroupsPreservesStaleAccessRows(t *testing.T) {
	ctx := context.Background()
	api := newFakeAPI(t, true)
	b := store.NewMemoryBackend()
	gs := &mutableGroups{list: []string{AdminGroup, "k9w:editor", "k9w:viewer", "team-ops"}}

	r, _ := newRegistry(t, b, Options{Groups: gs})
	if _, err := r.Add(ctx, Spec{
		ID:          "prod",
		DisplayName: "Prod",
		Server:      api.srv.URL,
		CAData:      api.ca(),
		Token:       "tok",
		Access: &[]AccessEntry{
			{Subject: SubjectGroup, Name: AdminGroup, Role: RoleAdmin},
			{Subject: SubjectGroup, Name: "team-ops", Role: RoleCustom},
		},
	}, false); err != nil {
		t.Fatalf("Add: %v", err)
	}

	// Shrink auth.groups by removing team-ops and reload into a new Registry.
	gs.list = []string{AdminGroup, "k9w:editor", "k9w:viewer"}
	r2, _ := newRegistry(t, b, Options{Groups: gs})
	if err := r2.Load(ctx); err != nil {
		t.Fatal(err)
	}

	// Stale row must be kept in AdminInfo.Access and flagged in StaleGroups.
	info, err := r2.AdminGet("prod")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(info.StaleGroups, "team-ops") {
		t.Fatalf("expected team-ops in StaleGroups, got %v", info.StaleGroups)
	}
	hasOps := slices.ContainsFunc(info.Access, func(e AccessEntry) bool {
		return e.Subject == SubjectGroup && e.Name == "team-ops" && e.Role == RoleCustom
	})
	if !hasOps {
		t.Fatalf("stale row was stripped on load: %+v", info.Access)
	}

	// Authorization (Compute) must grant nothing to team-ops.
	if g := Compute(info.Access, "bob", []string{"team-ops"}, gs.Allowed()); g.Role != "" || len(g.Groups) != 0 {
		t.Fatalf("stale group still granted access: %+v", g)
	}

	// An unrelated save (updating DisplayName) MUST preserve the stale row.
	info2, err := r2.Update(ctx, "prod", Spec{DisplayName: "Prod Renamed"}, false)
	if err != nil {
		t.Fatalf("unrelated Update failed: %v", err)
	}
	if !slices.ContainsFunc(info2.Access, func(e AccessEntry) bool { return e.Name == "team-ops" && e.Role == RoleCustom }) {
		t.Fatalf("unrelated Update stripped stale row: %+v", info2.Access)
	}

	// Saving the access table with another row added MUST also preserve the stale row.
	nextTable := append(cloneAccess(info2.Access), AccessEntry{Subject: SubjectUser, Name: "alice", Role: RoleViewer, Namespaces: []string{"app"}})
	info3, err := r2.SetAccess(ctx, "prod", nextTable)
	if err != nil {
		t.Fatalf("SetAccess preserving stale row failed: %v", err)
	}
	if !slices.ContainsFunc(info3.Access, func(e AccessEntry) bool { return e.Name == "team-ops" && e.Role == RoleCustom }) {
		t.Fatalf("SetAccess stripped stale row: %+v", info3.Access)
	}

	// Adding a brand-new custom row for a group NOT in auth.groups must still be rejected.
	badTable := append(cloneAccess(info3.Access), AccessEntry{Subject: SubjectGroup, Name: "brand-new-bad", Role: RoleCustom})
	if _, err := r2.SetAccess(ctx, "prod", badTable); err == nil {
		t.Fatal("new custom row outside auth.groups was accepted")
	}

	// Explicitly deleting the stale row succeeds and clears StaleGroups.
	cleaned := slices.DeleteFunc(cloneAccess(info3.Access), func(e AccessEntry) bool { return e.Name == "team-ops" })
	info4, err := r2.SetAccess(ctx, "prod", cleaned)
	if err != nil {
		t.Fatalf("removing stale row failed: %v", err)
	}
	if len(info4.StaleGroups) != 0 {
		t.Fatalf("expected empty StaleGroups after removal, got %v", info4.StaleGroups)
	}
}
