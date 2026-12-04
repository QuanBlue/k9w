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
		{"x", []string{"k9w:editor"}, false},
		{"x", []string{"k9w:app-admin"}, false},
		{"nsadmin", nil, false},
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
