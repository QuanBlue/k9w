package clusters

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// fakeAPI is a remote API server over TLS. It records the impersonation
// headers of every request.
type fakeAPI struct {
	srv *httptest.Server
	mu  sync.Mutex
	as  []string
	// canImpersonate answers the access reviews.
	canImpersonate bool
	// uid is the UID of the kube-system namespace ("" answers 403, as an
	// account that may not read namespaces does).
	uid string
}

func newFakeAPI(t *testing.T, canImpersonate bool) *fakeAPI {
	f := &fakeAPI{canImpersonate: canImpersonate}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.as = append(f.as, r.Method+" "+r.URL.Path+" as "+r.Header.Get("Impersonate-User")+"/"+r.Header.Get("Impersonate-Extra-K9w.io%2fuser")+" "+strings.Join(r.Header.Values("Impersonate-Group"), ",")+" auth="+r.Header.Get("Authorization"))
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/version":
			io.WriteString(w, `{"gitVersion":"v1.33.2"}`)
		case r.URL.Path == "/readyz":
			io.WriteString(w, "ok")
		case r.URL.Path == "/api/v1/namespaces/kube-system":
			if f.uid == "" {
				w.WriteHeader(http.StatusForbidden)
				io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,"message":"forbidden: SECRET-BODY-TEXT"}`)
				return
			}
			fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":%q}}`, f.uid)
		case r.URL.Path == "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews" && r.Method == http.MethodPost:
			fmt.Fprintf(w, `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":%v}}`, f.canImpersonate)
		default:
			io.WriteString(w, `{"metadata":{},"items":[{"metadata":{"name":"remote-ns"}}]}`)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) ca() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw}))
}

func (f *fakeAPI) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.as...)
}

func testKey(b byte) []byte { return bytes.Repeat([]byte{b}, store.KeySize) }

func newPrimary(t *testing.T) *kube.Factory {
	t.Helper()
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "primary-ctx", kube.DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func newRegistry(t *testing.T, b store.Backend, o Options) (*Registry, *Store) {
	t.Helper()
	st, err := NewStore(b, testKey(7), nil)
	if err != nil {
		t.Fatal(err)
	}
	if o.Net == nil {
		// The fake clusters of the tests listen on 127.0.0.1.
		o.Net = &NetPolicy{AllowLoopback: true}
	}
	if o.HomeTLS == nil {
		// The primary of the tests does not answer: it is a cluster with a CA of
		// its own, which no fake API server's certificate matches.
		o.HomeTLS = func(context.Context) *HomeTLS { return otherCA(t) }
	}
	r := New(newPrimary(t), st, o)
	return r, st
}

// otherCA is the TLS identity of a cluster no test server belongs to.
func otherCA(t *testing.T) *HomeTLS {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "other-ca"}, IsCA: true, BasicConstraintsValid: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(c)
	return &HomeTLS{Roots: pool}
}

func TestValidID(t *testing.T) {
	long := strings.Repeat("a", MaxIDLen)
	for id, ok := range map[string]bool{
		"prod": true, "eu-west-1": true, "a": true, "a1": true, long: true,
		"": false, "default": false, "Prod": false, "-a": false, "a-": false, "a_b": false, "a.b": false,
		long + "a": false, "a b": false, "../x": false,
	} {
		if got := ValidID(id) == nil; got != ok {
			t.Errorf("ValidID(%q) = %v, want %v", id, got, ok)
		}
	}
}

func kubeconfig(user string) string {
	return `apiVersion: v1
kind: Config
current-context: c1
clusters:
- name: k1
  cluster:
    server: https://k8s.example.com:6443
- name: k2
  cluster:
    server: https://other.example.com:6443
users:
- name: u1
` + user + `
contexts:
- name: c1
  context: {cluster: k1, user: u1}
- name: c2
  context: {cluster: k2, user: u1}
`
}

func TestResolveValidation(t *testing.T) {
	tr := true
	cert, key := selfSignedPair(t)
	for _, tt := range []struct {
		name string
		spec Spec
		want string // substring of the error; "" means accepted
	}{
		{"token", Spec{Server: "https://k8s.example.com", Token: "abc"}, ""},
		{"no server", Spec{Token: "abc"}, "server"},
		{"http refused", Spec{Server: "http://k8s.example.com", Token: "abc"}, "http is refused"},
		{"http allowed with insecure", Spec{Server: "http://k8s.example.com", Token: "abc", Insecure: &tr}, ""},
		{"ftp", Spec{Server: "ftp://k8s.example.com", Token: "abc"}, "https"},
		{"userinfo", Spec{Server: "https://u:p@k8s.example.com", Token: "abc"}, "URL"},
		{"no auth", Spec{Server: "https://k8s.example.com"}, "auth"},
		{"token with newline", Spec{Server: "https://k8s.example.com", Token: "a\nb"}, "token"},
		{"token and cert", Spec{Server: "https://k8s.example.com", Token: "abc", ClientCert: cert, ClientKey: key}, "not both"},
		{"cert without key", Spec{Server: "https://k8s.example.com", ClientCert: cert}, "both"},
		{"cert", Spec{Server: "https://k8s.example.com", ClientCert: cert, ClientKey: key}, ""},
		{"bad CA", Spec{Server: "https://k8s.example.com", Token: "abc", CAData: "nope"}, "caData"},
		{"kubeconfig token", Spec{Kubeconfig: kubeconfig("  user: {token: tkn}")}, ""},
		{"kubeconfig other context", Spec{Kubeconfig: kubeconfig("  user: {token: tkn}"), Context: "c2"}, ""},
		{"kubeconfig missing context", Spec{Kubeconfig: kubeconfig("  user: {token: tkn}"), Context: "zz"}, "no context"},
		{"kubeconfig and server", Spec{Kubeconfig: kubeconfig("  user: {token: tkn}"), Server: "https://x"}, "not both"},
		{"exec plugin", Spec{Kubeconfig: kubeconfig("  user:\n    exec: {apiVersion: client.authentication.k8s.io/v1, command: aws, args: [eks]}")}, "exec plugin"},
		{"auth provider", Spec{Kubeconfig: kubeconfig("  user:\n    auth-provider: {name: gcp}")}, "auth-provider"},
		{"token file", Spec{Kubeconfig: kubeconfig("  user: {tokenFile: /etc/passwd}")}, "files on the server"},
		{"cert file", Spec{Kubeconfig: kubeconfig("  user: {client-certificate: /x, client-key: /y}")}, "files on the server"},
		{"basic auth", Spec{Kubeconfig: kubeconfig("  user: {username: a, password: b}")}, "basic"},
		{"impersonating user", Spec{Kubeconfig: kubeconfig("  user: {token: t, as: root}")}, "impersonates"},
		{"garbage", Spec{Kubeconfig: "{{{"}, "kubeconfig"},
		{"kubeconfig without credentials", Spec{Kubeconfig: kubeconfig("  user: {}")}, "auth"},
		{"skip tls refused", Spec{Kubeconfig: strings.Replace(kubeconfig("  user: {token: t}"), "server: https://k8s.example.com:6443", "server: https://k8s.example.com:6443\n    insecure-skip-tls-verify: true", 1)}, "insecure-skip-tls-verify"},
		{"skip tls accepted with the flag", Spec{Insecure: &tr, Kubeconfig: strings.Replace(kubeconfig("  user: {token: t}"), "server: https://k8s.example.com:6443", "server: https://k8s.example.com:6443\n    insecure-skip-tls-verify: true", 1)}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := resolve(tt.spec, nil)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tt.want != "" && err == nil:
				t.Fatalf("accepted, want an error with %q", tt.want)
			case tt.want != "" && !strings.Contains(err.Error(), tt.want):
				t.Fatalf("error %q does not mention %q", err, tt.want)
			}
		})
	}
}

func TestKubeconfigContext(t *testing.T) {
	c, err := resolve(Spec{Kubeconfig: kubeconfig("  user: {token: tkn}"), Context: "c2"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Server != "https://other.example.com:6443" || c.Token != "tkn" || !c.FromKubeconfig || c.AuthKind() != AuthToken {
		t.Fatalf("%+v", c)
	}
	c, err = resolve(Spec{Kubeconfig: kubeconfig("  user: {token: tkn}")}, nil)
	if err != nil || c.Server != "https://k8s.example.com:6443" {
		t.Fatalf("current context: %+v %v", c, err)
	}
}

func selfSignedPair(t *testing.T) (certPEM, keyPEM string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "k9w-test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kd, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}))
}

func TestStoreRoundTripAndTampering(t *testing.T) {
	b := store.NewMemoryBackend()
	var logs bytes.Buffer
	st, err := NewStore(b, testKey(1), slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	secret := "super-secret-token-value"
	c := Stored{ID: "prod", DisplayName: "Production", Access: []AccessEntry{{Subject: SubjectGroup, Name: "k9w:ops", Role: RoleViewer, Namespaces: []string{}}}, CreatedAt: now, UpdatedAt: now,
		Creds: Credentials{Server: "https://prod.example.com:6443", Token: secret, CAData: "-----BEGIN CERTIFICATE-----\n"}}
	// An unparsable CA is refused when it is read back, so use a real one here.
	f := newFakeAPI(t, true)
	c.Creds.CAData = f.ca()
	if err := st.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := st.Create(ctx, c); !errors.Is(err, ErrExists) {
		t.Fatalf("second create: %v", err)
	}
	snap, _ := b.Load(ctx)
	raw := string(snap.Data["cluster.prod"])
	if strings.Contains(raw, secret) {
		t.Fatal("the token is stored in the clear")
	}
	if !strings.Contains(raw, "https://prod.example.com:6443") || !strings.Contains(raw, `"authKind":"token"`) {
		t.Fatalf("the non-secret fields should stay readable: %s", raw)
	}
	got, err := st.Load(ctx)
	if err != nil || len(got) != 1 || got[0].Creds.Token != secret || got[0].DisplayName != "Production" || got[0].Access[0].Name != "k9w:ops" {
		t.Fatalf("round trip: %+v %v", got, err)
	}

	// Another key: skipped with a warning, no crash, nothing leaked in the log.
	other, _ := NewStore(b, testKey(2), slog.New(slog.NewTextHandler(&logs, nil)))
	if got, err := other.Load(ctx); err != nil || len(got) != 0 {
		t.Fatalf("wrong key: %+v %v", got, err)
	}
	if !strings.Contains(logs.String(), "cluster.prod") || strings.Contains(logs.String(), secret) {
		t.Fatalf("log: %s", logs.String())
	}

	// A server swapped in the readable part does not decrypt: the token
	// cannot be redirected to another host.
	tampered := strings.Replace(raw, "prod.example.com", "evil.example.com", 1)
	// Copied under another id: does not open either.
	moved := strings.Replace(raw, `"id":"prod"`, `"id":"stage"`, 1)
	// Corrupt entries: skipped.
	snap, _ = b.Load(ctx)
	data := map[string][]byte{"cluster.prod": []byte(tampered), "cluster.stage": []byte(moved), "cluster.bad": []byte("{not json"), "cluster.x": []byte(`{"v":9}`), "unrelated": []byte("x")}
	if err := b.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Load(ctx); err != nil || len(got) != 0 {
		t.Fatalf("tampered: %+v %v", got, err)
	}
}

func TestRegistryAddUpdateRemove(t *testing.T) {
	remote := newFakeAPI(t, true)
	b := store.NewMemoryBackend()
	tick := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r, _ := newRegistry(t, b, Options{
		Groups: StaticGroups{"k9w:viewer", "k9w:ops", "k9w:super-admin"},
		Now:    func() time.Time { tick = tick.Add(time.Minute); return tick },
	})
	ctx := context.Background()
	groups := []string{"k9w:ops"}

	if _, err := r.Add(ctx, Spec{ID: "default", Server: remote.srv.URL, Token: "t"}, true); err == nil {
		t.Fatal("the id default was accepted")
	}
	a, err := r.Add(ctx, Spec{ID: "prod", DisplayName: "Production", Server: remote.srv.URL, CAData: remote.ca(), Token: "tkn-1", AllowedGroups: &groups}, false)
	if err != nil {
		t.Fatal(err)
	}
	if a.AuthKind != AuthToken || a.CAFingerprint == "" || !strings.HasPrefix(a.CAFingerprint, "sha256:") || a.ID != "prod" || a.CreatedAt.IsZero() {
		t.Fatalf("%+v", a)
	}
	if _, err := r.Add(ctx, Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "x"}, false); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate: %v", err)
	}
	// Not reachable: refused, unless forced.
	_, err = r.Add(ctx, Spec{ID: "down", Server: "https://127.0.0.1:1", Token: "t"}, false)
	var unr *UnreachableError
	if !errors.As(err, &unr) || !errors.Is(err, ErrUnreachable) || unr.Result.OK {
		t.Fatalf("unreachable cluster: %v", err)
	}
	if _, err := r.Add(ctx, Spec{ID: "down", Server: "https://127.0.0.1:1", Token: "t"}, true); err != nil {
		t.Fatalf("forced: %v", err)
	}

	// The credentials are used as the user: impersonation on the remote API.
	f, err := r.FactoryFor(kube.Identity{Username: "alice", Groups: []string{"k9w:ops"}, Cluster: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	cl, err := f.For(kube.Identity{Username: "alice", Groups: []string{"k9w:ops"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Namespaces(ctx); err != nil {
		t.Fatal(err)
	}
	// The last request for namespaces: the health check may be reading nodes meanwhile.
	last := ""
	for _, q := range remote.requests() {
		if strings.Contains(q, "/api/v1/namespaces") && !strings.Contains(q, "/api/v1/namespaces/") {
			last = q
		}
	}
	if !strings.Contains(last, "as k9w:install:local/alice k9w:ops") || !strings.Contains(last, "auth=Bearer tkn-1") {
		t.Fatalf("request on the remote: %s", last)
	}
	// A group outside the k9w allowlist is refused by the remote's factory too.
	if _, err := f.For(kube.Identity{Username: "alice", Groups: []string{"system:masters"}}); err == nil {
		t.Fatal("system:masters can be impersonated")
	}

	// Update: omitted credentials stay, the factory is rebuilt.
	before := a.UpdatedAt
	a, err = r.Update(ctx, "prod", Spec{DisplayName: "Prod EU"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if a.DisplayName != "Prod EU" || a.AuthKind != AuthToken || !a.UpdatedAt.After(before) || a.CreatedAt.IsZero() || len(a.AllowedGroups) != 1 {
		t.Fatalf("%+v", a)
	}
	f2, _ := r.FactoryFor(kube.Identity{Username: "alice", Groups: []string{"k9w:ops"}, Cluster: "prod"})
	if f2 == f || f2.Cluster() != "Prod EU" {
		t.Fatal("the factory was not rebuilt")
	}
	c2, _ := f2.For(kube.Identity{Username: "alice", Groups: []string{"k9w:ops"}})
	if _, err := c2.Namespaces(ctx); err != nil {
		t.Fatal(err)
	}
	last = remote.requests()[len(remote.requests())-1]
	if !strings.Contains(last, "auth=Bearer tkn-1") {
		t.Fatalf("the stored token was lost: %s", last)
	}
	// A new token replaces it; a new server must answer.
	if _, err := r.Update(ctx, "prod", Spec{Token: "tkn-2"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Update(ctx, "prod", Spec{Server: "https://127.0.0.1:1", Token: "tkn-3"}, false); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("update to an unreachable server: %v", err)
	}
	// A new server does not inherit the stored token: it has to be entered again.
	var inv *InvalidError
	if _, err := r.Update(ctx, "prod", Spec{Server: "https://127.0.0.1:1"}, false); !errors.As(err, &inv) || inv.Field != "server" {
		t.Fatalf("update to a new server without a credential: %v", err)
	}
	empty := []string{}
	if a, err = r.Update(ctx, "prod", Spec{AllowedGroups: &empty}, false); err != nil || len(a.AllowedGroups) != 0 {
		t.Fatalf("clearing allowedGroups: %+v %v", a, err)
	}
	if _, err := r.Update(ctx, "nope", Spec{DisplayName: "x"}, false); !errors.Is(err, ErrUnknown) {
		t.Fatalf("update of an unknown cluster: %v", err)
	}
	if _, err := r.Update(ctx, DefaultID, Spec{DisplayName: "x"}, false); !errors.As(err, &inv) {
		t.Fatalf("update of the primary cluster: %v", err)
	}

	// A restart reads them back (the stored token too).
	r2, _ := newRegistry(t, b, Options{})
	if err := r2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if len(r2.Admin()) != 3 {
		t.Fatalf("reloaded: %+v", r2.Admin())
	}

	// Remove: gone at once.
	if err := r.Remove(ctx, "prod"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.FactoryFor(kube.Identity{Username: "alice", Cluster: "prod"}); !errors.Is(err, ErrUnknown) {
		t.Fatalf("removed cluster: %v", err)
	}
	if err := r.Remove(ctx, "prod"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("second remove: %v", err)
	}
	if err := r.Remove(ctx, DefaultID); !errors.Is(err, ErrUnknown) {
		t.Fatalf("remove of the primary cluster: %v", err)
	}
}

func TestVisibility(t *testing.T) {
	remote := newFakeAPI(t, true)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Groups: StaticGroups{"k9w:viewer", "k9w:editor", "k9w:super-admin", "k9w:ops"}, Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true} }})
	ctx := context.Background()
	ops, none := []string{"k9w:ops"}, []string{}
	// An empty or missing allowedGroups is not "everyone": it is administrators only.
	for id, g := range map[string]*[]string{"ops-only": &ops, "empty": &none, "unset": nil} {
		if _, err := r.Add(ctx, Spec{ID: id, Server: remote.srv.URL, CAData: remote.ca(), Token: "t", AllowedGroups: g}, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Add(ctx, Spec{ID: "viewers", Server: remote.srv.URL, CAData: remote.ca(), Token: "t", Access: &[]AccessEntry{{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}}}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetAccess(ctx, DefaultID, []AccessEntry{{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}}, {Subject: SubjectGroup, Name: "k9w:ops", Role: RoleCustom, Namespaces: []string{}}}); err != nil {
		t.Fatal(err)
	}
	ids := func(groups []string) string {
		var s []string
		for _, i := range r.Visible(kube.Identity{Username: "u", Groups: groups}) {
			s = append(s, i.ID)
		}
		return strings.Join(s, ",")
	}
	if got := ids([]string{"k9w:viewer"}); got != "default,viewers" {
		t.Fatalf("viewer sees %s", got)
	}
	if got := ids([]string{"k9w:viewer", "k9w:ops"}); got != "default,ops-only,viewers" {
		t.Fatalf("ops sees %s", got)
	}
	if got := ids(nil); got != "" {
		t.Fatalf("a user without groups sees %s", got)
	}
	if got := ids([]string{"k9w:super-admin"}); got != "default,empty,ops-only,unset,viewers" {
		t.Fatalf("admin sees %s", got)
	}
	viewer := kube.Identity{Username: "v", Groups: []string{"k9w:viewer"}}
	for cluster, ok := range map[string]bool{"": true, "default": true, "viewers": true, "empty": false, "unset": false, "ops-only": false, "nope": false, "../etc": false} {
		id := viewer
		id.Cluster = cluster
		_, err := r.FactoryFor(id)
		if (err == nil) != ok {
			t.Errorf("viewer on %q: %v, want ok=%v", cluster, err, ok)
		}
		if err != nil && !errors.Is(err, ErrUnknown) && !errors.Is(err, ErrNoAccess) {
			t.Errorf("viewer on %q: %v is neither ErrUnknown nor ErrNoAccess", cluster, err)
		}
	}
	// The dev identity has the primary cluster only.
	dev := kube.DevIdentity()
	dev.Cluster = "viewers"
	if _, err := r.FactoryFor(dev); !errors.Is(err, ErrUnknown) {
		t.Fatalf("dev on a stored cluster: %v", err)
	}
}

func TestHealthIsCached(t *testing.T) {
	remote := newFakeAPI(t, true)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{HealthTTL: time.Hour})
	if _, err := r.Add(context.Background(), Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "t", Access: &[]AccessEntry{{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}}}}, false); err != nil {
		t.Fatal(err)
	}
	status := func() Info {
		for _, i := range r.Visible(kube.Identity{Username: "u", Groups: []string{"k9w:viewer"}}) {
			if i.ID == "prod" {
				return i
			}
		}
		t.Fatal("prod is not listed")
		return Info{}
	}
	if s := status(); s.Status != StatusUnknown {
		t.Fatalf("before the first check: %+v", s)
	}
	deadline := time.Now().Add(5 * time.Second)
	for status().Status == StatusUnknown && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s := status(); s.Status != StatusOK || s.Version != "v1.33.2" {
		t.Fatalf("after the check: %+v", s)
	}
	n := len(remote.requests())
	for range 20 {
		status()
	}
	time.Sleep(50 * time.Millisecond)
	if got := len(remote.requests()); got != n {
		t.Fatalf("listing clusters called the remote API %d times", got-n)
	}
}

func TestConnectionTest(t *testing.T) {
	ctx := context.Background()
	for _, can := range []bool{true, false} {
		remote := newFakeAPI(t, can)
		r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
		res, err := r.Test(ctx, "", Spec{Server: remote.srv.URL, CAData: remote.ca(), Token: "t"})
		if err != nil {
			t.Fatal(err)
		}
		if !res.OK || res.Version != "v1.33.2" || res.CanImpersonate != can || (!can && len(res.Warnings) == 0) {
			t.Fatalf("can=%v: %+v", can, res)
		}
	}
	// Wrong CA: not ok, an error without the token.
	remote := newFakeAPI(t, true)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	otherCA, _ := selfSignedPair(t)
	res, err := r.Test(ctx, "", Spec{Server: remote.srv.URL, CAData: otherCA, Token: "tkn-secret"})
	if err != nil || res.OK || res.Error == "" || strings.Contains(res.Error, "tkn-secret") {
		t.Fatalf("%+v %v", res, err)
	}
	// Testing a stored cluster fills in what the request leaves out.
	if _, err := r.Add(ctx, Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "tkn"}, false); err != nil {
		t.Fatal(err)
	}
	res, err = r.Test(ctx, "prod", Spec{})
	if err != nil || !res.OK {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := r.Test(ctx, "nope", Spec{}); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
}

func TestNoStore(t *testing.T) {
	r := New(newPrimary(t), nil, Options{})
	if r.Writable() {
		t.Fatal("writable without a store")
	}
	_, err := r.Add(context.Background(), Spec{ID: "a", Server: "https://x", Token: "t"}, true)
	if !errors.Is(err, ErrNoStore) {
		t.Fatal(err)
	}
	if err := r.Remove(context.Background(), "a"); !errors.Is(err, ErrNoStore) {
		t.Fatal(err)
	}
	if got := r.Visible(kube.Identity{Username: "u", Groups: []string{"k9w:viewer"}}); len(got) != 1 || !got[0].Primary || got[0].ID != DefaultID || got[0].DisplayName != "primary-ctx" {
		t.Fatalf("%+v", got)
	}
}

func TestConcurrentUse(t *testing.T) {
	remote := newFakeAPI(t, true)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true} }})
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := fmt.Sprintf("c%d", i)
			if _, err := r.Add(ctx, Spec{ID: id, Server: remote.srv.URL, CAData: remote.ca(), Token: "t"}, false); err != nil {
				t.Error(err)
				return
			}
			for range 20 {
				r.Visible(kube.Identity{Username: "u", Groups: []string{"k9w:viewer"}})
				_, _ = r.FactoryFor(kube.Identity{Username: "u", Cluster: id})
				r.Admin()
			}
			if _, err := r.Update(ctx, id, Spec{DisplayName: "x-" + id}, false); err != nil {
				t.Error(err)
			}
			if i%2 == 0 {
				if err := r.Remove(ctx, id); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	if got := len(r.Admin()); got != 5 {
		t.Fatalf("%d clusters left, want 4 and the primary one", got)
	}
}

func TestIdentityKeyIncludesCluster(t *testing.T) {
	a := kube.Identity{Username: "u", Groups: []string{"g"}}
	b := a
	b.Cluster = "prod"
	if a.Key() == b.Key() {
		t.Fatal("watches would be shared between clusters")
	}
	c := a
	c.Cluster = ""
	if a.Key() != c.Key() {
		t.Fatal("unstable key")
	}
}

// The primary cluster can be tested like the others (Admin > Clusters > test): with k9w's own
// credential, and without any spec. Here it points at a closed port.
func TestTestPrimary(t *testing.T) {
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	res, err := r.Test(context.Background(), DefaultID, Spec{})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || res.Error == "" || res.Warnings == nil {
		t.Fatalf("an unreachable primary must fail with an error: %+v", res)
	}
}

// One record cannot take the shared store: the big fields are capped (state-2).
func TestSpecSizeLimits(t *testing.T) {
	big := strings.Repeat("a", maxCADataBytes+1)
	_, err := resolve(Spec{Server: "https://h:6443", Token: "t", CAData: big}, nil)
	var inv *InvalidError
	if !errors.As(err, &inv) || inv.Field != "caData" {
		t.Fatalf("%v", err)
	}
}

func TestFactoryByID(t *testing.T) {
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	remote := newFakeAPI(t, true)
	ctx := context.Background()
	if _, err := r.Add(ctx, Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "t"}, false); err != nil {
		t.Fatal(err)
	}
	if f, err := r.FactoryByID(""); err != nil || f == nil {
		t.Fatalf("empty id: %v %v", f, err)
	}
	if f, err := r.FactoryByID(DefaultID); err != nil || f == nil {
		t.Fatalf("default id: %v %v", f, err)
	}
	if f, err := r.FactoryByID("prod"); err != nil || f == nil {
		t.Fatalf("prod id: %v %v", f, err)
	}
	if _, err := r.FactoryByID("missing"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("missing id: %v", err)
	}
	if known := r.Known(); len(known) != 2 || !known[0].Primary || known[1].ID != "prod" {
		t.Fatalf("Known: %+v", known)
	}
	// Primary factory absent returns ErrUnknown.
	rNoPrimary := New(nil, nil, Options{})
	if _, err := rNoPrimary.FactoryByID(DefaultID); !errors.Is(err, ErrUnknown) {
		t.Fatalf("nil primary: %v", err)
	}
}
