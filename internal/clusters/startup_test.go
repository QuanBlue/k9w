package clusters

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// D1 of the authorization test: after a restart the mode of a stored cluster is
// read before anything is served; until it is, a granted account gets
// ErrChecking (never an impersonating request the credential may not make),
// and an account without a row still gets ErrNoAccess.
func TestModeIsReadBeforeServing(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	ctx := context.Background()
	b := store.NewMemoryBackend()
	before, _ := newRegistry(t, b, Options{Groups: StaticGroups(allowlist)})
	if _, err := before.Add(ctx, a.spec("low"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := before.SetAccess(ctx, "low", []AccessEntry{ent(SubjectUser, "alice", RoleViewer, "team-a")}); err != nil {
		t.Fatal(err)
	}

	// The restart: nothing about the mode is kept.
	r, _ := newRegistry(t, b, Options{Groups: StaticGroups(allowlist)})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	alice := kube.Identity{Username: "alice", Groups: []string{}, Cluster: "low"}
	bob := kube.Identity{Username: "bob", Groups: []string{}, Cluster: "low"}
	if _, err := r.Resolve(alice); !errors.Is(err, ErrChecking) {
		t.Fatalf("before the reading: %v, want ErrChecking", err)
	}
	if _, err := r.Resolve(bob); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("an account without a row learns the cluster is checked: %v", err)
	}
	if mode, _ := r.Mode("low"); mode != "" {
		t.Fatalf("mode %q before the reading: it is not kept", mode)
	}
	// The picker still lists it for alice (only requests to it wait), not for bob.
	listed := func(id kube.Identity) bool {
		for _, i := range r.Visible(id) {
			if i.ID == "low" {
				return true
			}
		}
		return false
	}
	if !listed(alice) || listed(bob) {
		t.Fatalf("listed for alice %v, bob %v", listed(alice), listed(bob))
	}

	r.ReadModes(ctx, 0)
	res, err := r.Resolve(alice)
	if err != nil || !res.Factory.Shared() || !res.Info.SharedIdentity {
		t.Fatalf("after the reading: %v shared %v", err, err == nil && res.Factory.Shared())
	}
	if mode, c := r.Mode("low"); mode != ModeShared || c == nil || !c.Known {
		t.Fatalf("mode %q ceiling %+v", mode, c)
	}
}

// An unreachable cluster holds up the start by the timeout at most, the
// clusters are read in parallel, and the one not read answers ErrChecking.
func TestReadModesIsBounded(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	hang := func(ctx context.Context, _ Credentials) (*sharedState, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	before, _ := newRegistry(t, b, Options{ReadMode: func(context.Context, Credentials) (*sharedState, error) {
		return &sharedState{mode: ModeImpersonation}, nil
	}})
	api := newFakeAPI(t, true)
	for _, id := range []string{"one", "two", "three"} {
		if _, err := before.Add(ctx, Spec{ID: id, Server: api.srv.URL, CAData: api.ca(), Token: "t"}, false); err != nil {
			t.Fatal(err)
		}
	}
	r, _ := newRegistry(t, b, Options{ReadMode: hang})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	r.ReadModes(ctx, 200*time.Millisecond)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("ReadModes took %v: not bounded, or not in parallel", d)
	}
	admin := kube.Identity{Username: "root", Groups: []string{AdminGroup}, Cluster: "two"}
	if _, err := r.Resolve(admin); !errors.Is(err, ErrChecking) {
		t.Fatalf("a cluster not read: %v, want ErrChecking", err)
	}
	if e := r.lookup("two"); !r.ceilingDue(e) {
		t.Fatal("the monitor would not read the cluster again at its next round")
	}
	info, _ := r.AdminGet("two")
	if info.Mode != "" || info.Ceiling == nil || info.Ceiling.Error == "" {
		t.Fatalf("the admin view does not say why: %q %+v", info.Mode, info.Ceiling)
	}
	// The primary cluster is never held back.
	if _, err := r.Resolve(kube.Identity{Username: "root", Groups: []string{AdminGroup}}); err != nil {
		t.Fatalf("primary: %v", err)
	}
}

// D2 of the authorization test: a test of the stored credential that the API
// server refuses (401) drops the known ceiling, and the admin view says the
// credential was refused; a working credential brings it back.
func TestRefusedTestDropsTheCeiling(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	r := sharedRegistry(t, a)
	ctx := context.Background()
	if _, err := r.SetAccess(ctx, "low", []AccessEntry{ent(SubjectUser, "alice", RoleViewer, "team-a")}); err != nil {
		t.Fatal(err)
	}
	alice := kube.Identity{Username: "alice", Groups: []string{}, Cluster: "low"}
	if _, err := r.Resolve(alice); err != nil {
		t.Fatal(err)
	}
	a.set(func(a *lowPrivAPI) { a.revoked = true })
	res, err := r.Test(ctx, "low", Spec{})
	if err != nil || res.OK {
		t.Fatalf("test: %+v %v", res, err)
	}
	info, _ := r.AdminGet("low")
	if info.Mode != ModeShared || info.Ceiling == nil || info.Ceiling.Known || !strings.Contains(info.Ceiling.Error, "refused the kubeconfig's credential (HTTP 401)") {
		t.Fatalf("after a refused test: %q %+v", info.Mode, info.Ceiling)
	}
	if len(info.Ceiling.Namespaces) != 0 {
		t.Fatalf("the old ceiling is still shown: %+v", info.Ceiling.Namespaces)
	}
	if res.Ceiling == nil || res.Ceiling.Known {
		t.Fatalf("the test result shows the old ceiling: %+v", res.Ceiling)
	}
	if _, err := r.Resolve(alice); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("access with a refused credential: %v", err)
	}
	if !r.ceilingDue(r.lookup("low")) {
		t.Fatal("an unknown ceiling waits for the 5-minute reading")
	}
	a.set(func(a *lowPrivAPI) { a.revoked = false })
	_ = r.Recheck(ctx, "low")
	if _, err := r.Resolve(alice); err != nil {
		t.Fatalf("the credential works again: %v", err)
	}
}

// The monitor's check does the same when /readyz is refused.
func TestRefusedProbeDropsTheCeiling(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	r := sharedRegistry(t, a)
	a.set(func(a *lowPrivAPI) { a.revoked = true })
	r.probe(context.Background(), r.lookup("low"))
	info, _ := r.AdminGet("low")
	if info.Ceiling == nil || info.Ceiling.Known || !strings.Contains(info.Ceiling.Error, "refused the kubeconfig's credential") {
		t.Fatalf("after a refused check: %+v", info.Ceiling)
	}
}

// An impersonation cluster keeps its mode when its credential is refused: the
// cluster refuses what it sends anyway.
func TestRefusedImpersonationClusterKeepsItsMode(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	a.impersonate = true
	r := sharedRegistry(t, a)
	a.set(func(a *lowPrivAPI) { a.revoked = true })
	_, _ = r.Test(context.Background(), "low", Spec{})
	if mode, c := r.Mode("low"); mode != ModeImpersonation || c != nil {
		t.Fatalf("mode %q ceiling %+v", mode, c)
	}
}
