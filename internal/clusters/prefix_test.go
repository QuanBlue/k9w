package clusters

import (
	"context"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// k9w sends one user per install on every cluster (the manifest limits the
// credential to it), with the account in the k9w.io/user extra; a name that
// does not fit is refused before a request (assess-1 authz-1).
func TestRemoteImpersonationAlwaysCarriesThePrefix(t *testing.T) {
	remote := newFakeAPI(t, true)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Groups: StaticGroups{"k9w:viewer"}})
	ctx := context.Background()
	if _, err := r.Add(ctx, Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "t", Access: &[]AccessEntry{{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}}}}, false); err != nil {
		t.Fatal(err)
	}
	f, err := r.FactoryFor(kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}, Cluster: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"k9w:alice", "system:admin", "", "alice\nbob", "K9W:alice"} {
		if _, err := f.For(kube.Identity{Username: name, Groups: []string{"k9w:viewer"}}); err == nil {
			t.Errorf("username %q was accepted", name)
		}
	}
	before := len(remote.requests())
	for _, name := range []string{"alice", "admin", "bob.smith-2"} {
		c, err := f.For(kube.Identity{Username: name, Groups: []string{"k9w:viewer"}})
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if _, err := c.Namespaces(ctx); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for _, q := range remote.requests()[before:] {
		if !strings.Contains(q, " as ") || strings.Contains(q, " as / ") {
			continue // a request without impersonation (the monitor) is not under test
		}
		n++
		if !strings.Contains(q, " as k9w:install:local/") {
			t.Errorf("a request left without the install user: %s", q)
		}
	}
	if n < 3 {
		t.Fatalf("only %d impersonated requests seen", n)
	}
}
