package clusters

import (
	"context"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestAddedUsersCeilingAndFixedCeiling(t *testing.T) {
	prev := []AccessEntry{{Subject: SubjectUser, Name: "alice", Role: RoleViewer}}
	next := []AccessEntry{
		{Subject: SubjectUser, Name: "alice", Role: RoleEditor},
		{Subject: SubjectUser, Name: "bob", Role: RoleViewer},
		{Subject: SubjectUser, Name: "bob", Role: RoleEditor},
		{Subject: SubjectGroup, Name: "devs", Role: RoleViewer},
	}
	added := AddedUsers(prev, next)
	if len(added) != 1 || added[0] != "bob" {
		t.Fatalf("AddedUsers = %v", added)
	}

	ce1 := &CeilingError{Row: 1, Entry: AccessEntry{Subject: SubjectUser, Name: "bob", Role: RoleAdmin}, Reason: "too high"}
	if s := ce1.Error(); !strings.Contains(s, "all namespaces") || !strings.Contains(s, "too high") {
		t.Fatalf("CeilingError 1 = %q", s)
	}
	ce2 := &CeilingError{Row: 2, Entry: AccessEntry{Subject: SubjectUser, Name: "bob", Role: RoleEditor, Namespaces: []string{"ns1", "ns2"}}, Reason: "no"}
	if s := ce2.Error(); !strings.Contains(s, "ns1, ns2") {
		t.Fatalf("CeilingError 2 = %q", s)
	}

	// FixedCeiling + Ceiling.Visible
	fn := FixedCeiling(kube.LevelViewer, map[string]kube.Level{
		"hidden": kube.LevelNone,
		"app":    kube.LevelEditor,
	})
	st, err := fn(context.Background(), Credentials{})
	if err != nil || st.mode != ModeShared || st.ceiling.Hidden != 1 || len(st.ceiling.Namespaces) != 1 {
		t.Fatalf("FixedCeiling = %+v %v", st, err)
	}
	if !st.ceiling.Visible("app") || st.ceiling.Visible("hidden") {
		t.Fatalf("Visible unexpected: app=%v hidden=%v", st.ceiling.Visible("app"), st.ceiling.Visible("hidden"))
	}
}
