package clusters

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func ent(subject, name, role string, ns ...string) AccessEntry {
	if ns == nil {
		ns = []string{}
	}
	return AccessEntry{Subject: subject, Name: name, Role: role, Namespaces: ns}
}

var allowlist = []string{"k9w:viewer", "k9w:editor", "k9w:super-admin", "ops"}

// A row for a user replaces what its groups give; administering is not lost.
func TestUserRowWinsOverGroups(t *testing.T) {
	viewers := ent(SubjectGroup, "k9w:viewer", RoleViewer, "default", "dms4", "kafka")
	member := []string{"k9w:viewer"}
	groups := func(member []string, rows ...AccessEntry) []string {
		return Compute(append([]AccessEntry{viewers}, rows...), "ann", member, allowlist).Groups
	}
	if got := groups(member, ent(SubjectUser, "ann", RoleViewer, "help")); !slices.Equal(got, []string{"k9w:ns:help:viewer"}) {
		t.Errorf("user row: %v", got)
	}
	if got := groups(member, ent(SubjectUser, "ann", RoleViewer, "help"), ent(SubjectUser, "ann", RoleEditor, "dms4")); !slices.Equal(got, []string{"k9w:ns:dms4:editor", "k9w:ns:help:viewer"}) {
		t.Errorf("two user rows: %v", got)
	}
	if got := groups(member, ent(SubjectUser, "bob", RoleViewer, "help")); len(got) != 3 {
		t.Errorf("the row of somebody else: %v", got)
	}
	none := ent(SubjectUser, "ann", RoleViewer)
	none.None = true
	if got := groups(member, none); got != nil {
		t.Errorf("a none row: %v", got)
	}
	if got := groups(member, ent(SubjectUser, "ann", "root", "help")); got != nil {
		t.Errorf("an invalid row widened the grant: %v", got)
	}
	// A cluster admin through a group stays one.
	g := Compute([]AccessEntry{ent(SubjectGroup, "ops", RoleClusterAdmin), ent(SubjectUser, "ann", RoleViewer, "help")}, "ann", []string{"ops"}, allowlist)
	if !g.ClusterAdmin {
		t.Errorf("the cluster admin was lowered: %+v", g)
	}
}

// With a shared identity, a user's row above the ceiling must not bring the
// group's rights back.
func TestUserRowCappedAwayKeepsGroupsAside(t *testing.T) {
	table := []AccessEntry{ent(SubjectGroup, "k9w:viewer", RoleViewer, "a"), ent(SubjectUser, "ann", RoleViewer, "b")}
	c := &Ceiling{Known: true, ns: map[string]kube.Level{"a": kube.LevelViewer}, Namespaces: []NamespaceCeiling{{Name: "a"}}}
	capped := capTable(table, c, nil)
	if g := Compute(capped, "ann", []string{"k9w:viewer"}, allowlist); !g.None() {
		t.Errorf("ann got %+v", g)
	}
	if g := Compute(capped, "bob", []string{"k9w:viewer"}, allowlist); !slices.Equal(g.Namespaces, []string{"a"}) {
		t.Errorf("bob got %+v", g)
	}
}

func TestComputeGrants(t *testing.T) {
	table := []AccessEntry{
		ent(SubjectGroup, "k9w:viewer", RoleViewer),
		ent(SubjectGroup, "k9w:editor", RoleEditor),
		ent(SubjectUser, "bob", RoleEditor, "team-a", "team-b"),
		ent(SubjectGroup, "ops", RoleCustom),
		ent(SubjectGroup, "dev", RoleViewer, "team-a"),
	}
	for _, tt := range []struct {
		name   string
		user   string
		member []string
		want   []string
		all    bool
		role   string
	}{
		{"viewer group", "al", []string{"k9w:viewer"}, []string{"k9w:viewer"}, true, RoleViewer},
		{"editor group", "al", []string{"k9w:editor"}, []string{"k9w:editor"}, true, RoleEditor},
		{"the other groups of the account are not passed on", "al", []string{"k9w:viewer", "dev", "random"}, []string{"k9w:ns:team-a:viewer", "k9w:viewer"}, true, RoleViewer},
		{"user entry scoped to namespaces", "bob", nil, []string{"k9w:ns:team-a:editor", "k9w:ns:team-b:editor"}, false, RoleEditor},
		{"a user entry wins over a group entry", "bob", []string{"k9w:viewer"}, []string{"k9w:ns:team-a:editor", "k9w:ns:team-b:editor"}, false, RoleEditor},
		{"also over a higher one", "bob", []string{"k9w:editor", "ops"}, []string{"k9w:ns:team-a:editor", "k9w:ns:team-b:editor"}, false, RoleEditor},
		{"but not over k9w:super-admin", "bob", []string{"k9w:super-admin", "k9w:viewer"}, []string{"k9w:admin", "k9w:ns:team-a:editor", "k9w:ns:team-b:editor"}, true, RoleAdmin},
		{"custom group is impersonated as it is", "al", []string{"ops"}, []string{"ops"}, true, RoleCustom},
		{"no match: no access", "carol", []string{"nobody"}, nil, false, ""},
		{"a user entry does not match a group of that name", "dev", nil, nil, false, ""},
		{"k9w:super-admin without a row is admin on all namespaces, with the rest", "root", []string{"k9w:super-admin", "k9w:viewer"}, []string{"k9w:admin", "k9w:viewer"}, true, RoleAdmin},
		{"k9w:app-admin has no rights of its own", "pat", []string{"k9w:app-admin"}, nil, false, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := Compute(table, tt.user, tt.member, allowlist)
			if !slices.Equal(g.Groups, tt.want) || g.All != tt.all || g.Role != tt.role || g.None() != (tt.want == nil) {
				t.Fatalf("got %+v", g)
			}
		})
	}
	if g := Compute(nil, "root", []string{"k9w:super-admin"}, allowlist); !slices.Equal(g.Groups, []string{"k9w:admin"}) || !g.All {
		t.Fatalf("an admin with an empty table: %+v", g)
	}
	// assess-1 D4: the k9w:super-admin row can be lowered on one cluster.
	prod := []AccessEntry{ent(SubjectGroup, AdminGroup, RoleViewer)}
	if g := Compute(prod, "root", []string{"k9w:super-admin"}, allowlist); !slices.Equal(g.Groups, []string{"k9w:viewer"}) || g.Role != RoleViewer {
		t.Fatalf("k9w:super-admin lowered to viewer: %+v", g)
	}
	none := AccessEntry{Subject: SubjectGroup, Name: AdminGroup, Role: RoleAdmin, Namespaces: []string{}, None: true}
	if g := Compute([]AccessEntry{none}, "root", []string{"k9w:super-admin"}, allowlist); !g.None() {
		t.Fatalf("k9w:super-admin without namespaces: %+v", g)
	}
	// assess-1 D3: an entry without namespaces gives nothing.
	pending := AccessEntry{Subject: SubjectGroup, Name: "k9w:editor", Role: RoleEditor, Namespaces: []string{}, None: true}
	if g := Compute([]AccessEntry{pending}, "al", []string{"k9w:editor"}, allowlist); !g.None() {
		t.Fatalf("an entry without namespaces: %+v", g)
	}
	g := Compute(table, "bob", []string{"dev"}, allowlist)
	if !slices.Equal(g.Namespaces, []string{"team-a", "team-b"}) || g.NSRoles["team-a"] != RoleEditor || g.NSRoles["team-b"] != RoleEditor {
		t.Fatalf("namespaces %+v", g)
	}
}

// An entry that the checks refuse (a table somebody edited by hand) never widens a grant.
func TestComputeIgnoresBadEntries(t *testing.T) {
	bad := []AccessEntry{
		ent(SubjectUser, "bob", RoleEditor, "Not_A_Label"),
		ent(SubjectUser, "bob", RoleEditor, "a:b"),
		ent(SubjectUser, "bob", RoleEditor, ""),
		ent(SubjectUser, "bob", "superuser"),
		ent(SubjectGroup, "k9w:ns:x:admin", RoleViewer),
		ent(SubjectGroup, "system:masters", RoleViewer),
		ent(SubjectGroup, "ops2", RoleCustom), // not on the allowlist
		ent("team", "bob", RoleViewer),
	}
	if g := Compute(bad, "bob", []string{"system:masters", "ops2", "k9w:ns:x:admin"}, allowlist); !g.None() {
		t.Fatalf("%+v", g)
	}
}

func TestCleanAccess(t *testing.T) {
	good, err := CleanAccess([]AccessEntry{
		ent(SubjectUser, " bob ", RoleEditor, "b", "a", "a"),
		ent(SubjectGroup, "k9w:viewer", RoleViewer),
		ent(SubjectGroup, "k9w:viewer", RoleViewer),
	}, allowlist)
	if err != nil || len(good) != 2 || good[1].Name != "bob" || !slices.Equal(good[1].Namespaces, []string{"a", "b"}) {
		t.Fatalf("%+v %v", good, err)
	}
	// The k9w:super-admin row: admin on all namespaces is what no row means, so it is
	// not stored; any other row for it is.
	if got, err := CleanAccess([]AccessEntry{ent(SubjectGroup, AdminGroup, RoleAdmin)}, allowlist); err != nil || len(got) != 0 {
		t.Fatalf("implicit admin row: %+v %v", got, err)
	}
	if got, err := CleanAccess([]AccessEntry{ent(SubjectGroup, AdminGroup, RoleViewer)}, allowlist); err != nil || len(got) != 1 {
		t.Fatalf("lowered admin row: %+v %v", got, err)
	}
	if got, err := CleanAccess([]AccessEntry{{Subject: SubjectGroup, Name: "k9w:editor", Role: RoleEditor, Namespaces: []string{}, None: true}}, allowlist); err != nil || len(got) != 1 || !got[0].None {
		t.Fatalf("entry without namespaces: %+v %v", got, err)
	}
	long := strings.Repeat("a", 64)
	many := make([]AccessEntry, MaxAccessEntries+1)
	for i := range many {
		many[i] = ent(SubjectUser, "u"+strings.Repeat("x", i), RoleViewer)
	}
	manyNS := make([]string, MaxEntryNamespaces+1)
	for i := range manyNS {
		manyNS[i] = "n" + strings.Repeat("a", i)
	}
	for name, in := range map[string][]AccessEntry{
		"unknown subject":     {ent("team", "x", RoleViewer)},
		"unknown role":        {ent(SubjectUser, "x", "root")},
		"empty name":          {ent(SubjectUser, "", RoleViewer)},
		"user with a colon":   {ent(SubjectUser, "system:admin", RoleViewer)},
		"system group":        {ent(SubjectGroup, "system:masters", RoleViewer)},
		"reserved ns group":   {ent(SubjectGroup, "k9w:ns:a:admin", RoleViewer)},
		"none with ns":        {{Subject: SubjectUser, Name: "x", Role: RoleViewer, Namespaces: []string{"a"}, None: true}},
		"custom app-admin":    {ent(SubjectGroup, "k9w:app-admin", RoleCustom)},
		"kubeadm group":       {ent(SubjectGroup, "kubeadm:cluster-admins", RoleViewer)},
		"group with a space":  {ent(SubjectGroup, "a b", RoleViewer)},
		"upper case ns":       {ent(SubjectUser, "x", RoleViewer, "Prod")},
		"ns with a colon":     {ent(SubjectUser, "x", RoleViewer, "a:viewer")},
		"ns too long":         {ent(SubjectUser, "x", RoleViewer, long)},
		"empty ns":            {ent(SubjectUser, "x", RoleViewer, "")},
		"ns with a slash":     {ent(SubjectUser, "x", RoleViewer, "a/b")},
		"too many entries":    many,
		"too many namespaces": {ent(SubjectUser, "x", RoleViewer, manyNS...)},
		"custom for a user":   {ent(SubjectUser, "ops", RoleCustom)},
		"custom with ns":      {ent(SubjectGroup, "ops", RoleCustom, "a")},
		"custom outside list": {ent(SubjectGroup, "nope", RoleCustom)},
		"custom k9w role":     {ent(SubjectGroup, "k9w:viewer", RoleCustom)},
	} {
		if _, err := CleanAccess(in, allowlist); err == nil {
			t.Errorf("%s accepted", name)
		} else {
			var inv *InvalidError
			if !errors.As(err, &inv) || inv.Field != "access" {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
}

func TestMigrateAccess(t *testing.T) {
	got := MigrateAccess([]string{"k9w:super-admin", "k9w:app-admin", "k9w:editor", "ops", "k9w:viewer", "system:x", "k9w:ns:a:viewer"})
	// assess-1 D3: viewers and editors get no namespaces until an admin assigns them.
	want := []AccessEntry{
		{Subject: SubjectGroup, Name: "k9w:editor", Role: RoleEditor, Namespaces: []string{}, None: true},
		{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}, None: true},
		ent(SubjectGroup, "ops", RoleCustom),
	}
	if !sameAccess(got, want) {
		t.Fatalf("%+v", got)
	}
	g := Compute(got, "u", []string{"k9w:editor", "ops"}, allowlist)
	if !slices.Equal(g.Groups, []string{"ops"}) {
		t.Fatalf("%+v", g)
	}
	// assess-1 D4: k9w:super-admin keeps admin on all namespaces (the implicit row).
	if g := Compute(got, "root", []string{"k9w:super-admin"}, allowlist); !slices.Equal(g.Groups, []string{"k9w:admin"}) || !g.All || g.Role != RoleAdmin {
		t.Fatalf("admin after the migration: %+v", g)
	}
	// Without a store the allowlist keeps its roles on all namespaces.
	if g := Compute(allowlistAccess(allowlist), "u", []string{"k9w:editor"}, allowlist); !slices.Equal(g.Groups, []string{"k9w:editor"}) || !g.All {
		t.Fatalf("allowlist access: %+v", g)
	}
}

func TestRBACManifestBindings(t *testing.T) {
	table := []AccessEntry{
		ent(SubjectGroup, "k9w:viewer", RoleViewer),
		ent(SubjectUser, "bob", RoleViewer, "team-a"),
		ent(SubjectUser, "eve", RoleEditor, "team-a", "team-b"),
		ent(SubjectUser, "ann", RoleAdmin, "team-c"),
		ent(SubjectGroup, "ops", RoleCustom),
	}
	y := RBACManifest("k9w:install:t", accessGroups(allowlist, table), "default", table)
	docs := parse(t, y)
	binding := func(kind, name, ns string) doc {
		for _, d := range docs {
			m, _ := d["metadata"].(doc)
			if d["kind"] == kind && m["name"] == name && (ns == "" || m["namespace"] == ns) {
				return d
			}
		}
		return nil
	}
	check := func(kind, name, ns, role, group string) {
		t.Helper()
		d := binding(kind, name, ns)
		if d == nil {
			t.Fatalf("no %s %s in %q:\n%s", kind, name, ns, y)
		}
		sub := d["subjects"].([]any)[0].(doc)
		if d["roleRef"].(doc)["name"] != role || sub["name"] != group || sub["kind"] != "Group" {
			t.Errorf("%s %s: %v", kind, name, d)
		}
		if ns != "" && d["metadata"].(doc)["namespace"] != ns {
			t.Errorf("%s %s is not in %s", kind, name, ns)
		}
	}
	check("ClusterRoleBinding", "k9w-admin", "", "cluster-admin", "k9w:admin")
	check("ClusterRoleBinding", "k9w-viewer", "", "view", "k9w:viewer")
	check("RoleBinding", "k9w-ns-viewer", "team-a", "view", "k9w:ns:team-a:viewer")
	check("RoleBinding", "k9w-ns-editor-view", "team-a", "view", "k9w:ns:team-a:editor")
	check("RoleBinding", "k9w-ns-editor-edit", "team-a", "k9w-edit", "k9w:ns:team-a:editor")
	check("RoleBinding", "k9w-ns-editor-edit", "team-b", "k9w-edit", "k9w:ns:team-b:editor")
	check("RoleBinding", "k9w-ns-admin", "team-c", "admin", "k9w:ns:team-c:admin")
	if binding("ClusterRoleBinding", "k9w-editor-edit", "") != nil || binding("RoleBinding", "k9w-ns-editor-view", "team-c") != nil || binding("RoleBinding", "k9w-ns-viewer", "team-b") != nil {
		t.Errorf("a binding nobody needs:\n%s", y)
	}
	if binding("ClusterRole", "k9w-edit", "") == nil {
		t.Error("namespace editors need the ClusterRole k9w-edit")
	}
	// The credential of k9w may impersonate the namespace groups.
	role := find(docs, "ClusterRole", "k9w-impersonator")
	var names []string
	for _, r := range role["rules"].([]any) {
		if n, ok := r.(doc)["resourceNames"].([]any); ok {
			for _, x := range n {
				names = append(names, x.(string))
			}
		}
	}
	for _, g := range []string{"k9w:ns:team-a:viewer", "k9w:ns:team-a:editor", "k9w:ns:team-b:editor", "k9w:ns:team-c:admin", "ops", "k9w:super-admin"} {
		if !slices.Contains(names, g) {
			t.Errorf("%s cannot be impersonated: %v", g, names)
		}
	}
	// Bindings carry the label that finds them again.
	if !strings.Contains(y, "app.kubernetes.io/managed-by: k9w-access") {
		t.Error("no label")
	}
	// An empty table: administrators only.
	for _, d := range parse(t, RBACManifest("k9w:install:t", accessGroups(allowlist, nil), "x", nil)) {
		name, _ := d["metadata"].(doc)["name"].(string)
		if d["kind"] == "RoleBinding" || (d["kind"] == "ClusterRoleBinding" && name != "k9w-impersonator" && name != "k9w-admin") {
			t.Errorf("%v", d)
		}
	}
}

func accessRegistry(t *testing.T) (*Registry, *Store, *fakeAPI) {
	t.Helper()
	remote := newFakeAPI(t, true)
	r, st := newRegistry(t, store.NewMemoryBackend(), Options{Groups: StaticGroups(allowlist), Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true} }})
	if err := r.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r, st, remote
}

func TestResolveFromTheTableOnly(t *testing.T) {
	ctx := context.Background()
	r, _, remote := accessRegistry(t)
	table := []AccessEntry{ent(SubjectUser, "bob", RoleEditor, "team-a"), ent(SubjectGroup, "k9w:viewer", RoleViewer)}
	if _, err := r.Add(ctx, Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "t", Access: &table}, false); err != nil {
		t.Fatal(err)
	}
	id := kube.Identity{Username: "bob", Groups: []string{"k9w:viewer", "k9w:editor", "ops"}, Cluster: "prod"}
	res, err := r.Resolve(id)
	if err != nil {
		t.Fatal(err)
	}
	// Only what the table grants: bob's own row, which wins over the viewer row of a group; not k9w:editor, not ops.
	if want := []string{"k9w:ns:team-a:editor"}; !slices.Equal(res.Identity.Groups, want) {
		t.Fatalf("impersonated %v, want %v", res.Identity.Groups, want)
	}
	if !slices.Equal(res.Identity.Member, id.Groups) || res.Info.Role != RoleEditor || res.Info.All {
		t.Fatalf("%+v", res)
	}
	// Resolving a resolved identity gives the same.
	again, err := r.Resolve(res.Identity)
	if err != nil || !slices.Equal(again.Identity.Groups, res.Identity.Groups) {
		t.Fatalf("%+v %v", again, err)
	}
	// A client for it is made with exactly these groups.
	if _, err := res.Factory.For(res.Identity); err != nil {
		t.Fatalf("the factory refuses the resolved identity: %v", err)
	}
	// The groups of an account that look like a namespace role are not accepted as they are.
	raw := id
	raw.Member = nil
	raw.Groups = []string{"k9w:ns:team-a:admin"}
	if _, err := res.Factory.For(raw); err == nil {
		t.Fatal("an account group that looks like a namespace role was impersonated")
	}
	// The identity key follows the table.
	key := res.Identity.Key()
	more := append(slices.Clone(table), ent(SubjectUser, "bob", RoleViewer, "team-b"))
	if _, err := r.SetAccess(ctx, "prod", more); err != nil {
		t.Fatal(err)
	}
	res2, err := r.Resolve(id)
	if err != nil || res2.Identity.Key() == key {
		t.Fatalf("the key did not change: %v %v", res2.Identity.Groups, err)
	}
	// No match: refused, and hidden from the list.
	nobody := kube.Identity{Username: "carol", Groups: []string{"ops"}, Cluster: "prod"}
	if _, err := r.Resolve(nobody); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("%v", err)
	}
	if _, err := r.FactoryFor(nobody); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("%v", err)
	}
	nobody.Cluster = ""
	if got := r.Visible(nobody); len(got) != 1 || got[0].ID != DefaultID {
		// carol is in "ops": a custom entry of the migrated primary table.
		t.Fatalf("%+v", got)
	}
	stranger := kube.Identity{Username: "carol", Groups: []string{"zzz"}}
	if got := r.Visible(stranger); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	// k9w:super-admin reaches every cluster whose table has no k9w:super-admin row, as admin
	// on all namespaces (plus what its other groups get there).
	root := kube.Identity{Username: "root", Groups: []string{"k9w:super-admin", "k9w:viewer"}, Cluster: "prod"}
	if res, err := r.Resolve(root); err != nil || !slices.Contains(res.Identity.Groups, "k9w:admin") || res.Grant.Role != RoleAdmin {
		t.Fatalf("%+v %v", res.Identity, err)
	}
	// The dev identity has the primary cluster only.
	dev := kube.DevIdentity()
	dev.Cluster = "prod"
	if _, err := r.Resolve(dev); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
}

func TestPrimaryAccessMigrationAndPersistence(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	r, st := newRegistry(t, b, Options{Groups: StaticGroups(allowlist)})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	tab, _ := r.Access(DefaultID)
	want := MigrateAccess(allowlist)
	if !sameAccess(tab, want) {
		t.Fatalf("%+v", tab)
	}
	// It was saved, and nobody is told a manifest is out of date.
	got, applied, found, err := st.LoadPrimaryAccess(ctx)
	if err != nil || !found || !sameAccess(got, want) || applied != AppliedBaseline {
		t.Fatalf("%+v %q %v %v", got, applied, found, err)
	}
	info, _ := r.AdminGet(DefaultID)
	if info.RBACStale {
		t.Fatal("stale right after the migration")
	}
	// Administrators keep what they have; viewers wait for their namespaces.
	if g := Compute(tab, "root", []string{"k9w:super-admin"}, allowlist); !slices.Equal(g.Groups, []string{"k9w:admin"}) || !g.All {
		t.Fatalf("%+v", g)
	}
	if g := Compute(tab, "al", []string{"k9w:viewer"}, allowlist); !g.None() {
		t.Fatalf("%+v", g)
	}
	// A change makes the manifest out of date until the admin applies it.
	next := append(slices.Clone(tab), ent(SubjectUser, "bob", RoleEditor, "k9w-e2e"))
	info, err = r.SetAccess(ctx, DefaultID, next)
	if err != nil || !info.RBACStale || len(info.Access) != 5 {
		t.Fatalf("%+v %v", info, err)
	}
	hash := info.RBACHash
	if info, err = r.MarkApplied(ctx, DefaultID); err != nil || info.RBACStale || info.RBACHash != hash {
		t.Fatalf("%+v %v", info, err)
	}
	// A restart reads it back, applied marker included.
	r2, _ := newRegistry(t, b, Options{Groups: StaticGroups(allowlist)})
	if err := r2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if info, _ = r2.AdminGet(DefaultID); info.RBACStale || len(info.Access) != 5 {
		t.Fatalf("%+v", info)
	}
	// Removing the namespace entry is stale again.
	if info, err = r2.SetAccess(ctx, DefaultID, tab); err != nil || !info.RBACStale {
		t.Fatalf("%+v %v", info, err)
	}
	// A table edited in the store is refused: administrators only.
	snap, _ := b.Load(ctx)
	raw := strings.Replace(string(snap.Data[primaryAccessKey]), `"role":"viewer"`, `"role":"admin"`, 1)
	if raw == string(snap.Data[primaryAccessKey]) {
		t.Fatal("the edit did not apply")
	}
	if err := b.Save(ctx, snap, map[string][]byte{primaryAccessKey: []byte(raw)}); err != nil {
		t.Fatal(err)
	}
	r3, _ := newRegistry(t, b, Options{Groups: StaticGroups(allowlist)})
	if err := r3.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if tab3, _ := r3.Access(DefaultID); len(tab3) != 0 {
		t.Fatalf("a table that does not open was used: %+v", tab3)
	}
	if _, err := r3.Resolve(kube.Identity{Username: "al", Groups: []string{"k9w:viewer"}}); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("%v", err)
	}
	if _, err := r3.Resolve(kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}); err != nil {
		t.Fatal(err)
	}
}

// A record written before the access table gets the table that gives its allowed
// groups the role they had, without a manifest to apply.
func TestStoredClusterMigratesFromAllowedGroups(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	r, st := newRegistry(t, b, Options{Groups: StaticGroups(allowlist)})
	f := newFakeAPI(t, true)
	now := time.Now().UTC().Truncate(time.Second)
	c := Stored{ID: "prod", DisplayName: "Production", AllowedGroups: []string{"k9w:editor", "ops", "gone"}, CreatedAt: now, UpdatedAt: now,
		Creds: Credentials{Server: "https://prod.example.com:6443", Token: "t", CAData: f.ca()}}
	// A version 2 record, as the previous version wrote it.
	plain, _ := json.Marshal(c.Creds)
	rec := record{V: v2Version, ID: c.ID, DisplayName: c.DisplayName, Server: c.Creds.Server, AuthKind: c.Creds.AuthKind(), CAFingerprint: c.Creds.Fingerprint(),
		AllowedGroups: c.AllowedGroups, CreatedAt: now, UpdatedAt: now}
	var err error
	if rec.Sealed, err = store.Seal(st.key, aadV2(rec), plain); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rec)
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{"cluster.prod": raw, migratedKey: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if n, err := st.Migrate(ctx); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	info, err := r.AdminGet("prod")
	if err != nil || info.RBACStale {
		t.Fatalf("%+v %v", info, err)
	}
	// "gone" is not on the allowlist, so its migrated entry is kept (marked stale,
	// never stripped) and ignored by Compute; the editors wait for their namespaces
	// (assess-1 D3); the admin row shows.
	g := Compute(info.Access, "u", []string{"k9w:editor", "ops", "k9w:viewer", "gone"}, allowlist)
	if !slices.Equal(g.Groups, []string{"ops"}) || info.Access[0].Name != AdminGroup || info.Access[0].Role != RoleAdmin {
		t.Fatalf("%+v %+v", g, info.Access)
	}
	if !slices.Equal(info.AllowedGroups, []string{"gone", "k9w:editor", "ops"}) || !slices.Equal(info.StaleGroups, []string{"gone"}) {
		t.Fatalf("AllowedGroups=%v StaleGroups=%v", info.AllowedGroups, info.StaleGroups)
	}
	// Changing the table makes the manifest out of date (the baseline becomes a hash).
	info2, err := r.SetAccess(ctx, "prod", append(slices.Clone(info.Access), ent(SubjectUser, "bob", RoleViewer, "a")))
	if err != nil || !info2.RBACStale {
		t.Fatalf("%+v %v", info2, err)
	}
	// And it is stored in the new form.
	snap, _ = b.Load(ctx)
	if !strings.Contains(string(snap.Data["cluster.prod"]), `"v":3`) || !strings.Contains(string(snap.Data["cluster.prod"]), `"subject":"user"`) {
		t.Fatalf("%s", snap.Data["cluster.prod"])
	}
}

func TestAccessFromSpec(t *testing.T) {
	r, _, remote := accessRegistry(t)
	ctx := context.Background()
	groups := []string{"k9w:viewer"}
	table := []AccessEntry{ent(SubjectUser, "bob", RoleViewer)}
	if _, err := r.Add(ctx, Spec{ID: "a", Server: remote.srv.URL, CAData: remote.ca(), Token: "t", Access: &table, AllowedGroups: &groups}, false); err == nil {
		t.Fatal("both access and allowedGroups were accepted")
	}
	a, err := r.Add(ctx, Spec{ID: "a", Server: remote.srv.URL, CAData: remote.ca(), Token: "t", AllowedGroups: &groups}, false)
	if err != nil || len(a.Access) != 2 || a.Access[1].Role != RoleViewer || !a.Access[1].None || a.RBACStale {
		t.Fatalf("%+v %v", a, err)
	}
	// A new cluster without a table is for k9w:super-admin only (its implicit row).
	b, err := r.Add(ctx, Spec{ID: "b", Server: remote.srv.URL, CAData: remote.ca(), Token: "t"}, false)
	if err != nil || len(b.Access) != 1 || b.Access[0].Name != AdminGroup {
		t.Fatalf("%+v %v", b, err)
	}
	if _, err := r.Resolve(kube.Identity{Username: "u", Groups: []string{"k9w:viewer"}, Cluster: "b"}); !errors.Is(err, ErrNoAccess) {
		t.Fatal(err)
	}
	// A bad table changes nothing.
	bad := []AccessEntry{ent(SubjectUser, "bob", RoleViewer, "BAD")}
	if _, err := r.Update(ctx, "a", Spec{Access: &bad}, false); err == nil {
		t.Fatal("accepted")
	}
	if cur, _ := r.Access("a"); len(cur) != 1 {
		t.Fatalf("%+v", cur)
	}
	// The primary cluster takes a table and nothing else.
	if _, err := r.Update(ctx, DefaultID, Spec{Access: &table, Token: "x"}, false); err == nil {
		t.Fatal("the primary cluster took a token")
	}
	if _, err := r.Update(ctx, DefaultID, Spec{Access: &table}, false); err != nil {
		t.Fatal(err)
	}
}

func TestAccessChangeTellsTheServer(t *testing.T) {
	ctx := context.Background()
	r, _, remote := accessRegistry(t)
	told := make(chan string, 4)
	r.OnAccessChange(func(id string) { told <- id })
	if _, err := r.Add(ctx, Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "t"}, false); err != nil {
		t.Fatal(err)
	}
	tab := []AccessEntry{ent(SubjectUser, "bob", RoleViewer, "a")}
	if _, err := r.SetAccess(ctx, "prod", tab); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-told:
		if id != "prod" {
			t.Fatal(id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nobody was told")
	}
	if _, err := r.SetAccess(ctx, "prod", tab); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-told:
		t.Fatalf("told about the same table: %s", id)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestGrantAndForgetGroup(t *testing.T) {
	ctx := context.Background()
	r, _, _ := accessRegistry(t)
	// "ops" is on the allowlist and so has a custom entry from the migration.
	if err := r.GrantGroup(ctx, "ops"); err != nil {
		t.Fatal(err)
	}
	tab, _ := r.Access(DefaultID)
	if n := len(tab); n != 3 {
		t.Fatalf("a group that has an entry got another: %+v", tab)
	}
	if err := r.ForgetGroup(ctx, "ops"); err != nil {
		t.Fatal(err)
	}
	if tab, _ = r.Access(DefaultID); len(tab) != 2 {
		t.Fatalf("%+v", tab)
	}
}

// PrimaryGroups maps a group to what k9w impersonates for it on the primary
// cluster: the role groups of its rows, k9w:admin for k9w:super-admin without
// a row of its own, nothing for a group the table does not name.
func TestPrimaryGroups(t *testing.T) {
	ctx := context.Background()
	r, _, _ := accessRegistry(t)
	table := []AccessEntry{ent(SubjectGroup, "k9w:viewer", RoleViewer), ent(SubjectGroup, "k9w:editor", RoleEditor, "team-a")}
	if _, err := r.SetAccess(ctx, DefaultID, table); err != nil {
		t.Fatal(err)
	}
	for g, want := range map[string][]string{
		"k9w:super-admin": {"k9w:admin"},
		"k9w:viewer":      {"k9w:viewer"},
		"k9w:editor":      {"k9w:ns:team-a:editor"},
		"nobody":          nil,
	} {
		if got := r.PrimaryGroups(g); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", g, got, want)
		}
	}
}
