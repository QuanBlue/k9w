package store

import (
	"context"
	"slices"
	"testing"
)

// The group names of older releases: read as the new ones, and stored so
// once MigrateGroupNames runs; a second run writes nothing.
func TestMigrateGroupNames(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	s := NewUserStore(b)
	for name, groups := range map[string][]string{
		"old":  {"k9w:admin", "k9w:viewer"},
		"app":  {"k9w:app-admin"},
		"both": {"k9w:admin", "k9w:app-admin", "k9w:super-admin"},
		"new":  {"k9w:editor"},
	} {
		u := newUser(name)
		u.Groups = groups
		if err := s.Create(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string][]string{"old": {"k9w:super-admin", "k9w:viewer"}, "app": {}, "both": {"k9w:super-admin"}, "new": {"k9w:editor"}}
	check := func() {
		t.Helper()
		for name, groups := range want {
			u, err := s.Get(ctx, name)
			if err != nil || !slices.Equal(u.Groups, groups) && !(len(groups) == 0 && len(u.Groups) == 0) {
				t.Fatalf("%s: %v %v", name, u.Groups, err)
			}
		}
	}
	check() // on read
	m, err := s.MigrateGroupNames(ctx)
	if err != nil || !slices.Equal(m.SuperAdmins, []string{"both", "old"}) || !slices.Equal(m.AppAdmins, []string{"app", "both"}) {
		t.Fatalf("%+v %v", m, err)
	}
	check()
	snap, _ := b.Load(ctx)
	for name, raw := range snap.Data {
		u, _, err := s.decodeRaw(name, raw)
		if err != nil || slices.ContainsFunc(u.Groups, func(g string) bool { return g == "k9w:admin" || g == "k9w:app-admin" }) {
			t.Fatalf("%s stored %v %v", name, u.Groups, err)
		}
	}
	if m, err := s.MigrateGroupNames(ctx); err != nil || len(m.SuperAdmins)+len(m.AppAdmins) != 0 {
		t.Fatalf("second run %+v %v", m, err)
	}
}
