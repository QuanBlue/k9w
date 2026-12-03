package clusters

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// authz-5 of assessment 1: with one server (no MaxStale), the CLI removed a
// deleted account's rows from the store, but the server kept them in memory and
// wrote them back with its next change of any table.
func TestOneServerFollowsTheCLI(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	remote := newFakeAPI(t, true)
	opts := Options{Groups: StaticGroups(allowlist), Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true} }}
	server, _ := newRegistry(t, b, opts)
	if err := server.Load(ctx); err != nil {
		t.Fatal(err)
	}
	table := []AccessEntry{ent(SubjectUser, "bob", RoleViewer), ent(SubjectUser, "carol", RoleViewer), ent(SubjectUser, "frank", RoleViewer)}
	if _, err := server.Add(ctx, Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "t", Access: &table}, false); err != nil {
		t.Fatal(err)
	}
	bob := kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}, Cluster: "prod"}
	if _, err := server.Resolve(bob); err != nil {
		t.Fatal(err)
	}

	// The CLI (another process) deletes bob.
	cli, _ := newRegistry(t, b, opts)
	if err := cli.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if err := cli.DropUser(ctx, "bob"); err != nil {
		t.Fatal(err)
	}

	// The periodic read applies it: a new "bob" gets nothing.
	if err := server.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := server.Resolve(bob); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("the deleted account's row still applies: %v", err)
	}

	// A change the server makes reads the store first when the CLI moved it: the
	// table it shows (and the admin console sends back) has no deleted row.
	cli2, _ := newRegistry(t, b, opts)
	if err := cli2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if err := cli2.DropUser(ctx, "carol"); err != nil {
		t.Fatal(err)
	}
	stage := []AccessEntry{ent(SubjectUser, "erin", RoleViewer)}
	if _, err := server.Add(ctx, Spec{ID: "stage", Server: remote.srv.URL, CAData: remote.ca(), Token: "t", Access: &stage}, false); err != nil {
		t.Fatal(err)
	}
	got, err := server.Access("prod")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || slices.ContainsFunc(got, func(e AccessEntry) bool { return e.Name == "bob" || e.Name == "carol" }) {
		t.Fatalf("a deleted row is still in the table: %+v", got)
	}
}
