package kube

import (
	"errors"
	"net/http"
	"testing"

	"k8s.io/client-go/rest"
)

// assess-1 authz-1/platform-1: k9w impersonates one fixed user per install, so
// the credential can be limited to it with resourceNames, and the account goes
// in the k9w.io/user extra.
func TestFactoryImpersonatesTheInstallUser(t *testing.T) {
	f, err := NewImpersonatingFactory(&rest.Config{Host: "https://x"}, "t", DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	if f.ImpersonatedUser() != "k9w:install:local" {
		t.Fatalf("default user %q", f.ImpersonatedUser())
	}
	if err := f.SetInstall("team-a.k9w"); err != nil {
		t.Fatal(err)
	}
	user, groups, err := f.check(Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
	if err != nil || user != "k9w:install:team-a.k9w" || len(groups) != 1 {
		t.Fatalf("check: %q %v %v", user, groups, err)
	}
	for _, bad := range []string{"", "Team", "a_b", "-a", "a.", "a..b", string(make([]byte, 64))} {
		if err := f.SetInstall(bad); err == nil {
			t.Errorf("install name %q accepted", bad)
		}
	}
	// A factory never ends up impersonating a name made from the account.
	var g Factory
	g.allowed = map[string]bool{"k9w:viewer": true}
	if _, _, err := g.check(Identity{Username: "alice", Groups: []string{"k9w:viewer"}}); !errors.Is(err, ErrInvalidIdentity) {
		t.Fatalf("factory without an install user: %v", err)
	}
}

func TestGuardLetsTheExactHeadersThrough(t *testing.T) {
	through := false
	g := &impersonationGuard{next: roundTripFunc(func(*http.Request) (*http.Response, error) {
		through = true
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	}), user: "k9w:install:x", account: "alice", groups: []string{"k9w:viewer"}}
	req, _ := http.NewRequest("GET", "http://x/", nil)
	req.Header.Set("Impersonate-User", "k9w:install:x")
	req.Header.Add("Impersonate-Group", "k9w:viewer")
	req.Header.Set("Impersonate-Extra-k9w.io%2Fuser", "alice")
	if _, err := g.RoundTrip(req); err != nil || !through {
		t.Fatalf("err %v through %v", err, through)
	}
}

// assess-1 authz-10: kubeadm's groups (kubeadm:cluster-admins is cluster-admin)
// are reserved like system: ones.
func TestReservedGroups(t *testing.T) {
	for _, g := range []string{"system:masters", "SYSTEM:masters", "kubeadm:cluster-admins", "KubeAdm:x"} {
		if !ReservedGroup(g) || CheckGroupName(g) == nil {
			t.Errorf("%q not reserved", g)
		}
	}
	for _, g := range []string{"k9w:viewer", "team-a", "kubeadmx:y"} {
		if ReservedGroup(g) || CheckGroupName(g) != nil {
			t.Errorf("%q reserved", g)
		}
	}
	if _, err := NewImpersonatingFactory(&rest.Config{Host: "https://x"}, "t", []string{"k9w:viewer", "kubeadm:cluster-admins"}, 0); err == nil {
		t.Fatal("kubeadm:cluster-admins accepted in the allowlist")
	}
}

func TestIsSuperAdmin(t *testing.T) {
	if !IsSuperAdmin([]string{"k9w:super-admin"}) || IsSuperAdmin([]string{"k9w:admin"}) || IsSuperAdmin([]string{"x", "k9w:app-admin"}) || IsSuperAdmin([]string{"k9w:editor", ClusterAdminGroup}) || IsSuperAdmin(nil) {
		t.Fatal("IsSuperAdmin")
	}
}
