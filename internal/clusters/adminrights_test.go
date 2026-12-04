package clusters

import (
	"context"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestAdminGrant(t *testing.T) {
	allowed := []string{"k9w:viewer", "k9w:editor", "k9w:admin", "ops"}
	table := []AccessEntry{
		ent(SubjectGroup, "k9w:viewer", RoleViewer),
		ent(SubjectGroup, "k9w:editor", RoleEditor, "dev"),
		ent(SubjectGroup, "ops", RoleCustom),
		ent(SubjectUser, "boss", RoleAdmin),
		ent(SubjectUser, "sys", RoleEditor, "kube-system"),
		ent(SubjectUser, "look", RoleViewer, "kube-system"),
		ent(SubjectUser, "nsadmin", RoleAdmin, "dev"),
		ent(SubjectUser, "wide", RoleEditor),
	}
	for _, tt := range []struct {
		name   string
		groups []string
		want   bool
	}{
		{"x", []string{"k9w:viewer"}, false},
		{"x", []string{"k9w:editor"}, true},
		{"x", []string{"k9w:app-admin"}, false},
		{"nsadmin", nil, true},
		{"look", nil, false},
		{"x", []string{"ops"}, true},
		{"x", []string{"k9w:admin"}, true},
		{"boss", nil, true},
		{"sys", nil, true},
		{"wide", nil, true},
	} {
		if got := adminGrant(Compute(table, tt.name, tt.groups, allowed)); got != tt.want {
			t.Errorf("%s %v = %v, want %v", tt.name, tt.groups, got, tt.want)
		}
	}
}

func TestAdminRightsReadsEveryTable(t *testing.T) {
	ctx := context.Background()
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	viewer := []string{"k9w:viewer"}
	holds := r.AdminRights(ctx)
	if holds("bob", viewer) || !holds("", []string{kube.AdminGroup}) {
		t.Fatal("migrated table")
	}
	if _, err := r.SetAccess(ctx, DefaultID, []AccessEntry{ent(SubjectUser, "bob", RoleAdmin)}); err != nil {
		t.Fatal(err)
	}
	if holds = r.AdminRights(ctx); !holds("bob", viewer) || holds("amy", viewer) {
		t.Fatal("a user row of the primary cluster")
	}
}

// A store that cannot be read says nothing about who is an administrator:
// every account counts as one.
func TestAdminRightsFailsClosed(t *testing.T) {
	b := &failingLoad{Backend: store.NewMemoryBackend()}
	r, _ := newRegistry(t, b, Options{})
	if err := r.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.fail = true
	if !r.AdminRights(context.Background())("bob", []string{"k9w:viewer"}) {
		t.Fatal("an unreadable store let an account through")
	}
}

func TestSameAdminRows(t *testing.T) {
	viewer := ent(SubjectGroup, "k9w:viewer", RoleViewer)
	dev := ent(SubjectUser, "amy", RoleAdmin, "dev")
	devEdit := ent(SubjectUser, "amy", RoleEditor, "dev")
	look := ent(SubjectUser, "amy", RoleViewer, "kube-system")
	wide := ent(SubjectUser, "amy", RoleEditor)
	system := ent(SubjectUser, "amy", RoleEditor, "kube-system")
	custom := ent(SubjectGroup, "ops", RoleCustom)
	lowered := ent(SubjectGroup, AdminGroup, RoleViewer)
	none := ent(SubjectUser, "amy", RoleAdmin)
	none.None = true
	tb := func(e ...AccessEntry) []AccessEntry { return e }
	for _, tt := range []struct {
		name     string
		old, new []AccessEntry
		same     bool
	}{
		{"nothing", nil, tb(), true},
		{"viewer and none rows", nil, tb(viewer, look, none), true},
		{"change and remove viewer rows", tb(viewer, look), tb(), true},
		{"add a namespace admin", nil, tb(dev), false},
		{"add a namespace editor", tb(viewer), tb(viewer, devEdit), false},
		{"widen the namespaces of a row", tb(devEdit), tb(ent(SubjectUser, "amy", RoleEditor, "dev", "qa")), false},
		{"remove a namespace editor", tb(devEdit), tb(), false},
		{"turn a namespace row to none", tb(dev), tb(none), false},
		{"keep a namespace row", tb(devEdit), tb(devEdit, viewer), true},
		{"the implicit row written out", nil, tb(ent(SubjectGroup, AdminGroup, RoleAdmin)), true},
		{"order", tb(wide, custom), tb(custom, viewer, wide), true},
		{"add all namespaces", nil, tb(wide), false},
		{"add kube-system", tb(dev), tb(dev, system), false},
		{"add custom", nil, tb(custom), false},
		{"remove one", tb(wide), tb(), false},
		{"change one", tb(system), tb(ent(SubjectUser, "amy", RoleAdmin, "kube-system")), false},
		{"another subject", tb(wide), tb(ent(SubjectUser, "bob", RoleEditor)), false},
		{"lower k9w:admin", nil, tb(lowered), false},
		{"restore k9w:admin", tb(lowered), tb(), false},
		{"keep k9w:admin lowered", tb(lowered), tb(lowered, viewer), true},
	} {
		if got := sameAdminRows(tt.old, tt.new); got != tt.same {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.same)
		}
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
