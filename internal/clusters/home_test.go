package clusters

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// fakeIdentity is the TLS identity of the fake API servers (httptest serves
// one certificate for all of them): roots says "signed by the primary's CA",
// keys says "the primary presents this key".
func fakeIdentity(f *fakeAPI, roots, keys bool) func(context.Context) *HomeTLS {
	return func(context.Context) *HomeTLS {
		h := &HomeTLS{}
		if roots {
			h.Roots = x509.NewCertPool()
			h.Roots.AddCert(f.srv.Certificate())
		}
		if keys {
			h.Keys = [][32]byte{sha256.Sum256(f.srv.Certificate().RawSubjectPublicKeyInfo)}
		}
		return h
	}
}

// authz-2 of assessment 1: the credential the RBAC manifest makes cannot read
// kube-system, so the UID check never fired and the home cluster could be added
// under another id. The certificate tells it now.
func TestTheHomeClusterIsRefusedByItsCertificateWithoutKubeSystem(t *testing.T) {
	ctx := context.Background()
	for name, id := range map[string][2]bool{"signed by the primary's CA": {true, false}, "the primary's own key": {false, true}} {
		t.Run(name, func(t *testing.T) {
			home := newFakeAPI(t, true) // uid "": kube-system is forbidden
			r, _ := newRegistry(t, store.NewMemoryBackend(), Options{HomeTLS: fakeIdentity(home, id[0], id[1])})
			spec := Spec{ID: "same", Server: home.srv.URL, CAData: home.ca(), Token: "t"}
			for _, force := range []bool{false, true} {
				_, err := r.Add(ctx, spec, force)
				asInvalid(t, err, "server")
				if !strings.Contains(err.Error(), "already the primary cluster") {
					t.Fatalf("force=%v: %v", force, err)
				}
			}
			res, err := r.Test(ctx, "", spec)
			if err != nil || !strings.Contains(strings.Join(res.Warnings, " "), "already the primary cluster") {
				t.Fatalf("%+v %v", res, err)
			}
		})
	}
}

// Two clusters that share a CA are told apart by their kube-system UIDs when
// both can be read.
func TestReadableUIDsWinOverASharedCA(t *testing.T) {
	ctx := context.Background()
	remote := newFakeAPI(t, true)
	remote.uid = "remote-uid"
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{HomeTLS: fakeIdentity(remote, true, false), HomeUID: func(context.Context) string { return "home-uid" }})
	if _, err := r.Add(ctx, Spec{ID: "sibling", Server: remote.srv.URL, CAData: remote.ca(), Token: "t"}, false); err != nil {
		t.Fatalf("a cluster with another UID is refused: %v", err)
	}
}

// A cluster that answered but cannot be told apart is refused; one that is
// down may be saved with force and is treated as the home cluster for the
// protected namespaces until its check tells.
func TestUnknownHomeIsRefusedOrProtected(t *testing.T) {
	ctx := context.Background()
	remote := newFakeAPI(t, true)
	unknown := func(context.Context) *HomeTLS { return nil }
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{HomeTLS: unknown})
	_, err := r.Add(ctx, Spec{ID: "x", Server: remote.srv.URL, CAData: remote.ca(), Token: "t"}, false)
	asInvalid(t, err, "server")
	if !strings.Contains(err.Error(), "cannot tell whether this is the cluster it runs in") {
		t.Fatal(err)
	}
	res, _ := r.Test(ctx, "", Spec{Server: remote.srv.URL, CAData: remote.ca(), Token: "t"})
	if !strings.Contains(strings.Join(res.Warnings, " "), "cannot tell") {
		t.Fatalf("the test does not warn: %+v", res.Warnings)
	}

	// Down: saved with force, protected until checked.
	if _, err := r.Add(ctx, Spec{ID: "down", Server: "https://127.0.0.1:1", Token: "t"}, true); err != nil {
		t.Fatal(err)
	}
	if !r.MaybeHome("down") {
		t.Fatal("an unchecked cluster is not treated as maybe home")
	}
	if r.MaybeHome("") || r.MaybeHome(DefaultID) || r.MaybeHome("nope") {
		t.Fatal("the primary or an unknown id counts as maybe home")
	}
}

// The monitor checks a stored record by its certificate as well: a record from
// a backup that is the home cluster is refused once probed; another one is
// verified and no longer protected.
func TestTheMonitorTellsAStoredHomeClusterByItsCertificate(t *testing.T) {
	ctx := context.Background()
	home := newFakeAPI(t, true)
	b := store.NewMemoryBackend()
	before, _ := newRegistry(t, b, Options{}) // another installation's CA: not home there
	if _, err := before.Add(ctx, Spec{ID: "alias", Server: home.srv.URL, CAData: home.ca(), Token: "t"}, false); err != nil {
		t.Fatal(err)
	}
	r, _ := newRegistry(t, b, Options{HomeTLS: fakeIdentity(home, true, false)})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if !r.MaybeHome("alias") {
		t.Fatal("unchecked after load, it must be protected")
	}
	r.probe(ctx, r.lookup("alias"))
	admin := kube.Identity{Username: "root", Groups: []string{AdminGroup}, Cluster: "alias"}
	if _, err := r.Resolve(admin); !errors.Is(err, ErrUnknown) {
		t.Fatalf("the home cluster under an alias resolved: %v", err)
	}

	other, _ := newRegistry(t, b, Options{})
	if err := other.Load(ctx); err != nil {
		t.Fatal(err)
	}
	other.probe(ctx, other.lookup("alias"))
	if other.MaybeHome("alias") {
		t.Fatal("a cluster checked as another one is still protected")
	}
}

func TestHomeTLSMatchesIgnoresExpiry(t *testing.T) {
	f := newFakeAPI(t, true)
	h := fakeIdentity(f, true, false)(context.Background())
	if !h.matches([]*x509.Certificate{f.srv.Certificate()}) {
		t.Fatal("the CA's own certificate does not match")
	}
	if otherCA(t).matches([]*x509.Certificate{f.srv.Certificate()}) {
		t.Fatal("another CA matches")
	}
	if h.matches(nil) {
		t.Fatal("no chain matches")
	}
}
