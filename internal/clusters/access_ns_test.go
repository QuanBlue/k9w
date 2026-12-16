package clusters

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

func TestAdminInfoAccessNamespaces(t *testing.T) {
	prim := kube.NewDevFactoryForConfig(&rest.Config{Host: "https://127.0.0.1:1"})
	reg := New(prim, nil, Options{NoBackgroundChecks: true})

	// Before SetAccessNamespaces (local/dev mode): omitted in JSON.
	raw, err := json.Marshal(reg.Admin()[0])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["accessNamespaces"]; ok {
		t.Fatalf("unset accessNamespaces should be omitted, got %s", raw)
	}

	// Known-empty in-cluster list serializes as [] (distinct from omitted).
	reg.SetAccessNamespaces(nil)
	got := reg.Admin()[0]
	if got.AccessNamespaces == nil || len(*got.AccessNamespaces) != 0 {
		t.Fatalf("known-empty AccessNamespaces = %v, want non-nil empty", got.AccessNamespaces)
	}
	raw, _ = json.Marshal(got)
	m = nil
	_ = json.Unmarshal(raw, &m)
	arr, ok := m["accessNamespaces"].([]any)
	if !ok || len(arr) != 0 {
		t.Fatalf("expected accessNamespaces: [] in JSON, got %s", raw)
	}

	// Populated list is cloned onto primary cluster only.
	reg.SetAccessNamespaces([]string{"default", "dms4"})
	got = reg.Admin()[0]
	if got.AccessNamespaces == nil || !slices.Equal(*got.AccessNamespaces, []string{"default", "dms4"}) {
		t.Fatalf("AccessNamespaces = %v, want [default dms4]", got.AccessNamespaces)
	}

	// Remote clusters never expose accessNamespaces.
	remoteInfo := reg.adminInfo(&entry{id: "prod", primary: false})
	if remoteInfo.AccessNamespaces != nil {
		t.Fatalf("remote cluster AccessNamespaces = %v, want nil", remoteInfo.AccessNamespaces)
	}
}

func TestSaveAccessNamespacesValidation(t *testing.T) {
	ctx := context.Background()
	newReg := func(t *testing.T) *Registry {
		t.Helper()
		prim := kube.NewDevFactoryForConfig(&rest.Config{Host: "https://127.0.0.1:1"})
		key := make([]byte, 32)
		st, err := NewStore(store.NewMemoryBackend(), key, nil)
		if err != nil {
			t.Fatal(err)
		}
		reg := New(prim, nil, Options{
			NoBackgroundChecks: true,
			Net:                &NetPolicy{AllowLoopback: true},
			Test:               func(context.Context, Credentials) TestResult { return TestResult{OK: true} },
			ReadMode: func(context.Context, Credentials) (*sharedState, error) {
				return &sharedState{mode: ModeImpersonation}, nil
			},
		})
		reg.Configure(st, nil)
		if err := reg.Load(ctx); err != nil {
			t.Fatal(err)
		}
		return reg
	}

	t.Run("unknown list is unrestricted", func(t *testing.T) {
		reg := newReg(t)
		_, err := reg.SetAccess(ctx, DefaultID, []AccessEntry{
			{Subject: SubjectUser, Name: "alice", Role: RoleViewer, Namespaces: []string{"any-ns"}},
		})
		if err != nil {
			t.Fatalf("expected unknown list to allow any namespace, got %v", err)
		}
	})

	t.Run("known list rejects new namespaces outside Helm and keeps existing stale rows", func(t *testing.T) {
		reg := newReg(t)
		// Seed an existing row with stale-ns before Helm shrank rbac.accessNamespaces.
		if _, err := reg.SetAccess(ctx, DefaultID, []AccessEntry{
			{Subject: SubjectUser, Name: "alice", Role: RoleViewer, Namespaces: []string{"stale-1", "stale-2"}},
		}); err != nil {
			t.Fatalf("seed stale row: %v", err)
		}

		// Helm now only allows team-a.
		reg.SetAccessNamespaces([]string{"team-a"})

		// Saving a NEW namespace-scoped row outside team-a is rejected.
		_, err := reg.SetAccess(ctx, DefaultID, []AccessEntry{
			{Subject: SubjectUser, Name: "alice", Role: RoleViewer, Namespaces: []string{"stale-1", "stale-2"}},
			{Subject: SubjectUser, Name: "bob", Role: RoleViewer, Namespaces: []string{"team-b"}},
		})
		if !errors.Is(err, ErrNamespaceNotInHelm) {
			t.Fatalf("expected ErrNamespaceNotInHelm, got %v", err)
		}
		var nse *AccessNamespaceError
		if !errors.As(err, &nse) || !strings.Contains(nse.Error(), "rbac.accessNamespaces") || !slices.Equal(nse.Namespaces, []string{"team-b"}) {
			t.Fatalf("unexpected AccessNamespaceError: %v", err)
		}

		// Copying a stale namespace to a different user is rejected.
		_, err = reg.SetAccess(ctx, DefaultID, []AccessEntry{
			{Subject: SubjectUser, Name: "alice", Role: RoleViewer, Namespaces: []string{"stale-1", "stale-2"}},
			{Subject: SubjectUser, Name: "bob", Role: RoleViewer, Namespaces: []string{"stale-1"}},
		})
		if !errors.Is(err, ErrNamespaceNotInHelm) {
			t.Fatalf("expected copying stale ns to another user to fail, got %v", err)
		}

		// Escalating role on a stale namespace for the same user is rejected.
		_, err = reg.SetAccess(ctx, DefaultID, []AccessEntry{
			{Subject: SubjectUser, Name: "alice", Role: RoleEditor, Namespaces: []string{"stale-1"}},
		})
		if !errors.Is(err, ErrNamespaceNotInHelm) {
			t.Fatalf("expected role escalation on stale ns to fail, got %v", err)
		}

		// Keeping unchanged stale row while adding an allowed row (and all-namespaces / none / cluster-admin rows) succeeds.
		info, err := reg.SetAccess(ctx, DefaultID, []AccessEntry{
			{Subject: SubjectUser, Name: "alice", Role: RoleViewer, Namespaces: []string{"stale-1", "stale-2"}},
			{Subject: SubjectUser, Name: "bob", Role: RoleViewer, Namespaces: []string{"team-a"}},
			{Subject: SubjectUser, Name: "carol", Role: RoleViewer, Namespaces: []string{}},
			{Subject: SubjectUser, Name: "dave", Role: RoleViewer, Namespaces: []string{}, None: true},
			{Subject: SubjectUser, Name: "erin", Role: RoleClusterAdmin, Namespaces: []string{}},
		})
		if err != nil {
			t.Fatalf("expected valid save keeping stale row to succeed, got %v", err)
		}
		// Verify stale row was NOT dropped.
		foundAlice := false
		for _, row := range info.Access {
			if row.Subject == SubjectUser && row.Name == "alice" && slices.Equal(row.Namespaces, []string{"stale-1", "stale-2"}) {
				foundAlice = true
			}
		}
		if !foundAlice {
			t.Fatalf("stale row for alice was dropped: %+v", info.Access)
		}

		// Shrinking a stale row (removing stale-2, adding allowed team-a) is also allowed.
		if _, err := reg.SetAccess(ctx, DefaultID, []AccessEntry{
			{Subject: SubjectUser, Name: "alice", Role: RoleViewer, Namespaces: []string{"stale-1", "team-a"}},
		}); err != nil {
			t.Fatalf("expected editing stale row to keep stale-1 and add team-a to succeed, got %v", err)
		}

		// AddRow with disallowed namespace is rejected.
		if _, err := reg.AddRow(ctx, DefaultID, AccessEntry{Subject: SubjectUser, Name: "frank", Role: RoleViewer, Namespaces: []string{"team-b"}}, false); !errors.Is(err, ErrNamespaceNotInHelm) {
			t.Fatalf("AddRow expected ErrNamespaceNotInHelm, got %v", err)
		}
	})

	t.Run("known empty list rejects all new namespace-scoped rows but allows all-namespaces and stale rows", func(t *testing.T) {
		reg := newReg(t)
		if _, err := reg.SetAccess(ctx, DefaultID, []AccessEntry{
			{Subject: SubjectUser, Name: "alice", Role: RoleViewer, Namespaces: []string{"legacy-ns"}},
		}); err != nil {
			t.Fatal(err)
		}
		reg.SetAccessNamespaces(nil) // known empty []

		// New namespace-scoped row rejected.
		_, err := reg.SetAccess(ctx, DefaultID, []AccessEntry{
			{Subject: SubjectUser, Name: "alice", Role: RoleViewer, Namespaces: []string{"legacy-ns"}},
			{Subject: SubjectUser, Name: "bob", Role: RoleViewer, Namespaces: []string{"default"}},
		})
		if !errors.Is(err, ErrNamespaceNotInHelm) {
			t.Fatalf("expected ErrNamespaceNotInHelm on empty list, got %v", err)
		}

		// Keeping stale row + adding all-namespaces row succeeds.
		info, err := reg.SetAccess(ctx, DefaultID, []AccessEntry{
			{Subject: SubjectUser, Name: "alice", Role: RoleViewer, Namespaces: []string{"legacy-ns"}},
			{Subject: SubjectUser, Name: "bob", Role: RoleViewer, Namespaces: []string{}},
		})
		if err != nil {
			t.Fatalf("expected keeping stale row + adding all-namespaces row to succeed, got %v", err)
		}
		if !slices.ContainsFunc(info.Access, func(a AccessEntry) bool {
			return a.Name == "alice" && slices.Equal(a.Namespaces, []string{"legacy-ns"})
		}) {
			t.Fatalf("stale row dropped on empty list save: %+v", info.Access)
		}
	})

	t.Run("remote cluster and shared-identity cluster are unrestricted", func(t *testing.T) {
		reg := newReg(t)
		reg.SetAccessNamespaces([]string{"team-a"})

		// Add remote cluster with namespace outside primary's rbac.accessNamespaces.
		remoteAccess := []AccessEntry{
			{Subject: SubjectUser, Name: "bob", Role: RoleViewer, Namespaces: []string{"remote-only-ns"}},
		}
		if _, err := reg.Add(ctx, Spec{
			ID: "prod", DisplayName: "Prod", Server: "https://127.0.0.1:6443", Token: "tok", Insecure: ptrBool(true),
			Access: &remoteAccess,
		}, true); err != nil {
			t.Fatalf("add remote cluster: %v", err)
		}
		if _, err := reg.SetAccess(ctx, "prod", []AccessEntry{
			{Subject: SubjectUser, Name: "bob", Role: RoleViewer, Namespaces: []string{"remote-only-ns", "another-ns"}},
		}); err != nil {
			t.Fatalf("remote cluster SetAccess should be unrestricted, got %v", err)
		}

		// Shared-identity cluster is unrestricted by checkAccessNamespaces.
		sharedEntry := &entry{id: DefaultID, primary: true}
		sharedEntry.shared.Store(&sharedState{mode: ModeShared, ceiling: &Ceiling{Known: true, Wide: RoleAdmin}})
		if err := reg.checkAccessNamespaces(sharedEntry, nil, []AccessEntry{
			{Subject: SubjectUser, Name: "bob", Role: RoleViewer, Namespaces: []string{"outside-ns"}},
		}); err != nil {
			t.Fatalf("shared-identity cluster should be unrestricted, got %v", err)
		}
	})
}

func ptrBool(v bool) *bool { return &v }
