package clusters

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestDelegable(t *testing.T) {
	excluded := func(ns string) bool { return ns == "kube-system" || ns == "k9w" }
	none := ent(SubjectUser, "amy", RoleEditor)
	none.None = true
	for _, tt := range []struct {
		what string
		e    AccessEntry
		want bool
	}{
		{"viewer in a namespace", ent(SubjectUser, "amy", RoleViewer, "dev"), true},
		{"editor in namespaces", ent(SubjectUser, "amy", RoleEditor, "dev", "qa"), true},
		{"none yet", none, true},
		{"on all namespaces", ent(SubjectUser, "amy", RoleViewer), false},
		{"editor on all namespaces", ent(SubjectUser, "amy", RoleEditor), false},
		{"kube-system", ent(SubjectUser, "amy", RoleViewer, "dev", "kube-system"), false},
		{"protected", ent(SubjectUser, "amy", RoleEditor, "k9w"), false},
		{"admin in a namespace", ent(SubjectUser, "amy", RoleAdmin, "dev"), false},
		{"cluster-admin", ent(SubjectUser, "amy", RoleClusterAdmin), false},
		{"a group", ent(SubjectGroup, "team", RoleViewer, "dev"), false},
		{"custom", ent(SubjectGroup, "ops", RoleCustom), false},
	} {
		if got := Delegable(tt.e, excluded); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.what, got, tt.want)
		}
	}
}

func TestClusterAdminRow(t *testing.T) {
	allowed := []string{"k9w:viewer", "team"}
	for _, bad := range []AccessEntry{
		ent(SubjectUser, "amy", RoleClusterAdmin, "dev"),
		{Subject: SubjectUser, Name: "amy", Role: RoleClusterAdmin, Namespaces: []string{}, None: true},
		ent(SubjectGroup, kube.ClusterAdminGroup, RoleViewer),
		ent(SubjectGroup, "k9w:app-admin", RoleViewer),
		ent(SubjectGroup, "k9w:admin", RoleAdmin),
		ent(SubjectGroup, AdminGroup, RoleCustom),
	} {
		if _, err := CleanAccess([]AccessEntry{bad}, append(allowed, AdminGroup)); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	table := []AccessEntry{ent(SubjectUser, "amy", RoleClusterAdmin), ent(SubjectGroup, "team", RoleClusterAdmin), ent(SubjectUser, "bob", RoleViewer, "dev")}
	if _, err := CleanAccess(table, allowed); err != nil {
		t.Fatal(err)
	}
	g := Compute(table, "amy", nil, allowed)
	if !g.ClusterAdmin || !g.All || g.Role != RoleClusterAdmin || !slices.Equal(g.Groups, []string{kube.ClusterAdminGroup}) {
		t.Fatalf("%+v", g)
	}
	if g := Compute(table, "x", []string{"team"}, allowed); !g.ClusterAdmin {
		t.Fatalf("group row: %+v", g)
	}
	if g := Compute(table, "bob", nil, allowed); g.ClusterAdmin || g.Role != RoleViewer {
		t.Fatalf("%+v", g)
	}
	y := RBACManifest("k9w:install:x", nil, "lab", table)
	for _, want := range []string{"name: k9w-cluster-read", "name: k9w-cluster-admin\n", "  name: admin\n", `name: "k9w:cluster-admin"`, `      - "k9w:cluster-admin"`} {
		if !strings.Contains(y+RBACManifest("k9w:install:x", accessGroups(nil, table), "lab", table), want) {
			t.Errorf("manifest lacks %q", want)
		}
	}
	// A table without the role binds nothing of it: its manifest (and hash) is as before.
	if y := RBACManifest("k9w:install:x", nil, "lab", table[2:]); strings.Contains(y, "cluster-read") || strings.Contains(y, "k9w:cluster-admin") {
		t.Fatal("cluster admin bindings without the role")
	}
}

func TestMigrateTable(t *testing.T) {
	in := []AccessEntry{ent(SubjectGroup, "k9w:admin", RoleViewer), ent(SubjectGroup, "k9w:app-admin", RoleViewer), ent(SubjectUser, "amy", RoleEditor, "dev")}
	out, changed := MigrateTable(in)
	if !changed || len(out) != 2 || out[0].Name != AdminGroup || out[1].Name != "amy" {
		t.Fatalf("%+v", out)
	}
	if _, changed := MigrateTable(out); changed {
		t.Fatal("migrated twice")
	}
}

func TestRightsReadsEveryTable(t *testing.T) {
	ctx := context.Background()
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	r.SetProtected([]string{"k9w"})
	viewer := []string{"k9w:viewer"}
	rights := r.Rights(ctx)
	if got := rights("bob", viewer); len(got.Clusters) != 0 || got.Unknown {
		t.Fatalf("migrated table: %+v", got)
	}
	if got := rights("", []string{kube.AdminGroup}); !slices.Equal(got.Wide, []string{DefaultID}) {
		t.Fatalf("super-admin: %+v", got)
	}
	if _, err := r.SetAccess(ctx, DefaultID, []AccessEntry{
		ent(SubjectUser, "bob", RoleEditor, "dev"),
		ent(SubjectUser, "pat", RoleClusterAdmin),
		ent(SubjectUser, "sys", RoleViewer, "kube-system"),
		ent(SubjectUser, "own", RoleViewer, "k9w"),
		ent(SubjectGroup, "k9w:viewer", RoleViewer, "dev"),
	}); err != nil {
		t.Fatal(err)
	}
	rights = r.Rights(ctx)
	for _, tt := range []struct {
		name   string
		groups []string
		want   kube.Rights
	}{
		{"bob", nil, kube.Rights{Clusters: []string{DefaultID}}},
		{"pat", nil, kube.Rights{Clusters: []string{DefaultID}, Admin: []string{DefaultID}, Wide: []string{DefaultID}}},
		{"sys", nil, kube.Rights{Clusters: []string{DefaultID}, Wide: []string{DefaultID}}},
		{"own", nil, kube.Rights{Clusters: []string{DefaultID}, Wide: []string{DefaultID}}},
		{"amy", viewer, kube.Rights{Clusters: []string{DefaultID}, Wide: []string{DefaultID}}}, // a group row
		{"amy", nil, kube.Rights{}},
	} {
		got := rights(tt.name, tt.groups)
		if !slices.Equal(got.Clusters, tt.want.Clusters) || !slices.Equal(got.Admin, tt.want.Admin) || !slices.Equal(got.Wide, tt.want.Wide) {
			t.Errorf("%s %v: %+v, want %+v", tt.name, tt.groups, got, tt.want)
		}
	}
	if got := r.AdminOf("pat", nil); !slices.Equal(got, []string{DefaultID}) {
		t.Fatalf("AdminOf %v", got)
	}
	for _, tt := range []struct {
		name   string
		groups []string
		want   string
	}{
		{"bob", nil, RoleEditor},
		{"pat", nil, RoleClusterAdmin},
		{"sys", nil, RoleViewer},
		{"amy", viewer, RoleViewer},
		{"amy", nil, ""},
		{"", []string{kube.AdminGroup}, RoleAdmin}, // the implicit super-admin row
	} {
		if got := r.TopRole(tt.name, tt.groups); got != tt.want {
			t.Errorf("TopRole %s %v = %q, want %q", tt.name, tt.groups, got, tt.want)
		}
	}
}

// A store that cannot be read says nothing about who has rights: every answer
// is unknown, so only super-admins change accounts.
func TestRightsFailClosed(t *testing.T) {
	b := &failingLoad{Backend: store.NewMemoryBackend()}
	r, _ := newRegistry(t, b, Options{})
	if err := r.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.fail = true
	if got := r.Rights(context.Background())("bob", []string{"k9w:viewer"}); !got.Unknown {
		t.Fatalf("an unreadable store answered %+v", got)
	}
}

func TestSameKeptRows(t *testing.T) {
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	r.SetProtected([]string{"k9w"})
	view := ent(SubjectUser, "amy", RoleViewer, "dev")
	edit := ent(SubjectUser, "amy", RoleEditor, "dev", "qa")
	group := ent(SubjectGroup, "k9w:viewer", RoleViewer, "dev")
	wide := ent(SubjectUser, "amy", RoleViewer)
	system := ent(SubjectUser, "amy", RoleEditor, "kube-system")
	own := ent(SubjectUser, "amy", RoleViewer, "k9w")
	nsAdmin := ent(SubjectUser, "amy", RoleAdmin, "dev")
	cadmin := ent(SubjectUser, "pat", RoleClusterAdmin)
	lowered := ent(SubjectGroup, AdminGroup, RoleViewer)
	none := ent(SubjectUser, "amy", RoleEditor)
	none.None = true
	tb := func(e ...AccessEntry) []AccessEntry { return e }
	for _, tt := range []struct {
		name     string
		old, new []AccessEntry
		same     bool
	}{
		{"nothing", nil, tb(), true},
		{"add user rows in namespaces", nil, tb(view, edit, none), true},
		{"change and remove them", tb(view, edit), tb(ent(SubjectUser, "amy", RoleEditor, "dev")), true},
		{"keep the others", tb(cadmin, group), tb(cadmin, group, view), true},
		{"the implicit row written out", nil, tb(ent(SubjectGroup, AdminGroup, RoleAdmin)), true},
		{"add all namespaces", nil, tb(wide), false},
		{"add kube-system", nil, tb(system), false},
		{"add a protected namespace", nil, tb(own), false},
		{"add a namespace admin", nil, tb(nsAdmin), false},
		{"add a group row", nil, tb(group), false},
		{"remove a group row", tb(group), tb(), false},
		{"add a cluster admin", nil, tb(cadmin), false},
		{"remove the cluster admin", tb(cadmin), tb(), false},
		{"widen a row to all", tb(view), tb(wide), false},
		{"lower super-admin", nil, tb(lowered), false},
		{"restore super-admin", tb(lowered), tb(), false},
	} {
		if got := r.sameKeptRows(tt.old, tt.new); got != tt.same {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.same)
		}
	}
}

// A cluster admin's change of the table: Delegated refuses anything else.
func TestDelegatedChanges(t *testing.T) {
	ctx := context.Background()
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetAccess(ctx, DefaultID, []AccessEntry{ent(SubjectUser, "pat", RoleClusterAdmin)}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.AddRow(ctx, DefaultID, ent(SubjectUser, "bob", RoleEditor, "dev"), true); err != nil {
		t.Fatal(err)
	}
	for _, row := range []AccessEntry{
		ent(SubjectUser, "bob", RoleEditor),
		ent(SubjectUser, "bob", RoleViewer, "kube-system"),
		ent(SubjectUser, "bob", RoleAdmin, "dev"),
		ent(SubjectUser, "bob", RoleClusterAdmin),
		ent(SubjectGroup, "k9w:viewer", RoleViewer, "dev"),
	} {
		if _, err := r.AddRow(ctx, DefaultID, row, true); !errors.Is(err, ErrAdminRows) {
			t.Errorf("%+v: %v", row, err)
		}
	}
	tbl, _ := r.Access(DefaultID)
	drop := []AccessEntry{ent(SubjectUser, "bob", RoleViewer, "dev")}
	if _, err := r.Update(ctx, DefaultID, Spec{Access: &drop, Delegated: true}, false); !errors.Is(err, ErrAdminRows) {
		t.Fatalf("removing the cluster admin row: %v", err)
	}
	keep := append([]AccessEntry{}, tbl...)
	keep[0] = ent(SubjectUser, "bob", RoleViewer, "dev", "qa")
	slices.SortFunc(keep, func(a, b AccessEntry) int { return strings.Compare(a.Name, b.Name) })
	if _, err := r.Update(ctx, DefaultID, Spec{Access: &keep, Delegated: true}, false); err != nil {
		t.Fatalf("changing a user's row: %v", err)
	}
	if _, err := r.Add(ctx, Spec{ID: "x", Server: "https://1.2.3.4", Token: "t", Delegated: true}, true); !errors.Is(err, ErrAdminRows) {
		t.Fatalf("add: %v", err)
	}
}

type failingLoad struct {
	store.Backend
	fail bool
}

func (f *failingLoad) Load(ctx context.Context) (store.Snapshot, error) {
	if f.fail {
		return store.Snapshot{}, context.DeadlineExceeded
	}
	return f.Backend.Load(ctx)
}
