package clusters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func asInvalid(t *testing.T, err error, field string) {
	t.Helper()
	var inv *InvalidError
	if !errors.As(err, &inv) || inv.Field != field {
		t.Fatalf("want an invalid_cluster error on %q, got %v", field, err)
	}
}

// ---- 1. the stored credential does not follow a changed destination ----

func TestResolveRequiresTheCredentialAgainWhenTheDestinationChanges(t *testing.T) {
	base := &Credentials{Server: "https://prod.example.com:6443", Token: "stored-token", CAData: selfCA(t)}
	yes, no := true, false
	for _, tt := range []struct {
		name  string
		spec  Spec
		field string // "" means accepted
	}{
		{"nothing changes", Spec{DisplayName: "x"}, ""},
		{"the same server", Spec{Server: base.Server}, ""},
		{"insecure kept as it is", Spec{Insecure: &no}, ""},
		{"another server", Spec{Server: "https://attacker.example.com"}, "server"},
		{"another port", Spec{Server: "https://prod.example.com:7443"}, "server"},
		{"insecure switched on", Spec{Insecure: &yes}, "insecure"},
		{"another server over http, insecure", Spec{Server: "http://attacker.example.com", Insecure: &yes}, "server"},
		{"another CA", Spec{CAData: selfCA(t)}, "caData"},
		{"another server with a token", Spec{Server: "https://other.example.com", Token: "new-token"}, ""},
		{"insecure with a token", Spec{Insecure: &yes, Token: "new-token"}, ""},
		{"a certificate without its key is no credential", Spec{Server: "https://other.example.com", ClientCert: "x"}, "server"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, err := resolve(tt.spec, base)
			if tt.field == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				if tt.spec.Token == "" && c.Token != "stored-token" {
					t.Fatalf("the stored token was lost: %+v", c)
				}
				return
			}
			asInvalid(t, err, tt.field)
		})
	}
	// An add has no stored credential to protect.
	if _, err := resolve(Spec{Server: "https://x.example.com", Token: "t"}, nil); err != nil {
		t.Fatal(err)
	}
}

// The connection test of a stored cluster, with the body of the attack: the
// attacker's server and "insecure", no credential. The attacker's server must
// not get a single request, and the stored token must not reach it.
func TestTestOfAStoredClusterCannotSendTheStoredTokenElsewhere(t *testing.T) {
	ctx := context.Background()
	prod := newFakeAPI(t, true)
	attacker := newFakeAPI(t, true)
	yes := true
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	if _, err := r.Add(ctx, Spec{ID: "prod", Server: prod.srv.URL, CAData: prod.ca(), Token: "stored-secret-token"}, false); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []Spec{
		{Server: attacker.srv.URL, Insecure: &yes},
		{Server: attacker.srv.URL},
		{Server: attacker.srv.URL, CAData: attacker.ca()},
		{Insecure: &yes},
		{CAData: selfCA(t)},
	} {
		if _, err := r.Test(ctx, "prod", spec); err == nil {
			t.Fatalf("%+v was tested", spec)
		} else {
			var inv *InvalidError
			if !errors.As(err, &inv) {
				t.Fatalf("%+v: %v", spec, err)
			}
		}
	}
	// Nor can the update do it, and nothing changed.
	if _, err := r.Update(ctx, "prod", Spec{Server: attacker.srv.URL, Insecure: &yes}, true); err == nil {
		t.Fatal("update accepted a new server without a credential")
	}
	if reqs := attacker.requests(); len(reqs) != 0 {
		t.Fatalf("the attacker's server was contacted: %v", reqs)
	}
	if a, _ := r.AdminGet("prod"); a.Server != prod.srv.URL {
		t.Fatalf("the cluster was changed: %+v", a)
	}
	// With a credential of its own the test goes to the new server, and what it
	// sends is that credential, never the stored one.
	if res, err := r.Test(ctx, "prod", Spec{Server: attacker.srv.URL, CAData: attacker.ca(), Token: "typed-token"}); err != nil || !res.OK {
		t.Fatalf("%+v %v", res, err)
	}
	for _, q := range attacker.requests() {
		if strings.Contains(q, "stored-secret-token") || !strings.Contains(q, "Bearer typed-token") {
			t.Fatalf("the attacker saw: %s", q)
		}
	}
	// The unchanged destination still tests with the stored credential.
	if res, err := r.Test(ctx, "prod", Spec{}); err != nil || !res.OK {
		t.Fatalf("%+v %v", res, err)
	}
}

// ---- 2. errors do not carry what the server sent ----

func TestErrorClassesDoNotQuoteTheServer(t *testing.T) {
	ctx := context.Background()
	// A server that answers every request with a 500 whose body has a secret.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal error: password=hunter2 " + strings.Repeat("x", 400)))
	}))
	defer srv.Close()
	f := &fakeAPI{srv: srv}
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	res, err := r.Test(ctx, "", Spec{Server: srv.URL, CAData: f.ca(), Token: "t"})
	if err != nil || res.OK {
		t.Fatalf("%+v %v", res, err)
	}
	if strings.Contains(res.Error, "hunter2") || strings.Contains(res.Error, "xxxx") || len(res.Error) > 100 {
		t.Fatalf("the error quotes the response: %q", res.Error)
	}
	if !strings.Contains(res.Error, "HTTP 500") {
		t.Fatalf("the class is lost: %q", res.Error)
	}
}

// ---- 4. the cluster k9w runs in cannot be added again ----

func TestTheHomeClusterIsRefusedUnderAnAlias(t *testing.T) {
	ctx := context.Background()
	remote := newFakeAPI(t, true)
	remote.uid = "uid-of-the-home-cluster"
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{HomeUID: func(context.Context) string { return "uid-of-the-home-cluster" }})
	spec := Spec{ID: "alias", Server: remote.srv.URL, CAData: remote.ca(), Token: "t"}
	for _, force := range []bool{false, true} {
		_, err := r.Add(ctx, spec, force)
		asInvalid(t, err, "server")
		if !strings.Contains(err.Error(), "this is the cluster k9w runs in; it is already the primary cluster") {
			t.Fatalf("force=%v: %v", force, err)
		}
	}
	if len(r.Stored()) != 0 {
		t.Fatal("the alias was stored")
	}
	// The test says so as a warning.
	res, err := r.Test(ctx, "", spec)
	if err != nil || !res.OK || !strings.Contains(strings.Join(res.Warnings, " "), "already the primary cluster") {
		t.Fatalf("%+v %v", res, err)
	}

	// A different cluster is fine, and so is one whose UID cannot be read.
	other := newFakeAPI(t, true)
	other.uid = "another-uid"
	if _, err := r.Add(ctx, Spec{ID: "other", Server: other.srv.URL, CAData: other.ca(), Token: "t"}, false); err != nil {
		t.Fatal(err)
	}
	noperm := newFakeAPI(t, true)
	if _, err := r.Add(ctx, Spec{ID: "noperm", Server: noperm.srv.URL, CAData: noperm.ca(), Token: "t"}, false); err != nil {
		t.Fatal(err)
	}
	// Update to the home cluster's address is refused as well.
	if _, err := r.Update(ctx, "other", Spec{Server: remote.srv.URL, CAData: remote.ca(), Token: "t"}, true); err == nil || !strings.Contains(err.Error(), "primary cluster") {
		t.Fatalf("update to the home cluster: %v", err)
	}
	if a, _ := r.AdminGet("other"); a.Server != other.srv.URL {
		t.Fatalf("%+v", a)
	}
}

// A record that never went through Add (a restored backup) is caught by the
// monitor: the home cluster under another id is refused once checked.
func TestAStoredHomeClusterIsRefusedAfterItsCheck(t *testing.T) {
	ctx := context.Background()
	home := newFakeAPI(t, true)
	home.uid = "uid-of-the-home-cluster"
	other := newFakeAPI(t, true)
	other.uid = "another-uid"
	b := store.NewMemoryBackend()
	// Stored by an installation that could not tell (as a restored backup is).
	before, _ := newRegistry(t, b, Options{})
	for id, api := range map[string]*fakeAPI{"alias": home, "other": other} {
		if _, err := before.Add(ctx, Spec{ID: id, Server: api.srv.URL, CAData: api.ca(), Token: "t"}, false); err != nil {
			t.Fatal(err)
		}
	}
	r, _ := newRegistry(t, b, Options{HomeUID: func(context.Context) string { return "uid-of-the-home-cluster" }})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	r.ReadModes(ctx, 0)
	admin := kube.Identity{Username: "root", Groups: []string{AdminGroup}}
	for _, id := range []string{"alias", "other"} {
		r.probe(ctx, r.lookup(id))
	}
	admin.Cluster = "alias"
	if _, err := r.Resolve(admin); !errors.Is(err, ErrUnknown) {
		t.Fatalf("the home cluster under an alias resolved: %v", err)
	}
	if a, _ := r.AdminGet("alias"); !strings.Contains(a.LastError, "the cluster k9w runs in") {
		t.Fatalf("the admin is not told: %+v", a.Health)
	}
	admin.Cluster = "other"
	if _, err := r.Resolve(admin); err != nil {
		t.Fatalf("another cluster is refused: %v", err)
	}
	for _, i := range r.Visible(kube.Identity{Username: "root", Groups: []string{AdminGroup}}) {
		if i.ID == "alias" {
			t.Fatal("the alias is listed")
		}
	}
}

func TestPrimaryUIDIsReadAsTheAdminThenWithOwnCredentials(t *testing.T) {
	var as string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		as = req.Header.Get("Impersonate-User") + "/" + req.Header.Get("Impersonate-Extra-K9w.io%2fuser")
		if req.URL.Path != "/api/v1/namespaces/kube-system" {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":"home-uid"}}`))
	}))
	defer srv.Close()
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: srv.URL}, "home", kube.DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := New(f, nil, Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ctx = WithActor(ctx, kube.Identity{Username: "root", Groups: []string{AdminGroup}})
	if got := r.primaryUID(ctx); got != "home-uid" {
		t.Fatalf("uid %q", got)
	}
	if as != "k9w:install:local/root" {
		t.Fatalf("read as %q", as)
	}
	// Once read it is kept.
	srv.Close()
	if got := r.primaryUID(context.Background()); got != "home-uid" {
		t.Fatalf("uid after the server went away: %q", got)
	}
}

// ---- 6. the whole record is bound ----

func TestStoreBindsThePlaintextFields(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	var logs strings.Builder
	st, _ := NewStore(b, testKey(1), slogTo(&logs))
	f := newFakeAPI(t, true)
	now := time.Now().UTC().Truncate(time.Second)
	c := Stored{ID: "prod", DisplayName: "Production", Access: []AccessEntry{{Subject: SubjectGroup, Name: "k9w:ops", Role: RoleViewer, Namespaces: []string{"a"}}}, CreatedAt: now, UpdatedAt: now,
		Creds: Credentials{Server: "https://prod.example.com:6443", Token: "t", CAData: f.ca()}}
	if err := st.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	snap, _ := b.Load(ctx)
	raw := string(snap.Data["cluster.prod"])
	for name, tampered := range map[string]string{
		"allowedGroups widened": strings.Replace(raw, `"allowedGroups":["k9w:ops"]`, `"allowedGroups":["k9w:viewer"]`, 1),
		"allowedGroups emptied": strings.Replace(raw, `"allowedGroups":["k9w:ops"]`, `"allowedGroups":[]`, 1),
		"role widened":          strings.Replace(raw, `"role":"viewer"`, `"role":"admin"`, 1),
		"namespaces widened":    strings.Replace(raw, `"namespaces":["a"]`, `"namespaces":[]`, 1),
		"subject changed":       strings.Replace(raw, `"subject":"group"`, `"subject":"user"`, 1),
		"manifest marker":       strings.Replace(raw, `"createdAt"`, `"rbacApplied":"x","createdAt"`, 1),
		"display name":          strings.Replace(raw, "Production", "Staging", 1),
		"created":               strings.Replace(raw, now.Format(time.RFC3339), now.Add(-time.Hour).Format(time.RFC3339), 1),
		"insecure":              strings.Replace(raw, `"authKind":"token"`, `"insecure":true,"authKind":"token"`, 1),
		"auth kind":             strings.Replace(raw, `"authKind":"token"`, `"authKind":"clientCert"`, 1),
	} {
		if tampered == raw {
			t.Fatalf("%s: the edit did not apply to %s", name, raw)
		}
		snap, _ = b.Load(ctx)
		if err := b.Save(ctx, snap, map[string][]byte{"cluster.prod": []byte(tampered)}); err != nil {
			t.Fatal(err)
		}
		if got, err := st.Load(ctx); err != nil || len(got) != 0 {
			t.Errorf("%s: the edited record loaded: %+v %v", name, got, err)
		}
	}
	// Untouched, it loads.
	snap, _ = b.Load(ctx)
	_ = b.Save(ctx, snap, map[string][]byte{"cluster.prod": []byte(raw)})
	if got, err := st.Load(ctx); err != nil || len(got) != 1 || got[0].AllowedGroups[0] != "k9w:ops" {
		t.Fatalf("%+v %v", got, err)
	}
	// An update re-binds the new values.
	c.Access = []AccessEntry{{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}}}
	c.UpdatedAt = now.Add(time.Minute)
	if err := st.Replace(ctx, c); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Load(ctx); len(got) != 1 || got[0].AllowedGroups[0] != "k9w:viewer" {
		t.Fatalf("%+v", got)
	}
}

// A version 1 record (its groups and name not bound to the credentials) is
// never read: not in a fresh store without the marker, not by Migrate, not in
// a backup's clusters part. Before, a store with no marker and no version 3
// record accepted one, so whoever removed both while k9w was stopped could
// replay an old record with edited groups.
func TestVersion1RecordsAreNeverRead(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	st, _ := NewStore(b, testKey(1), nil)
	f := newFakeAPI(t, true)
	now := time.Now().UTC().Truncate(time.Second)
	c := Stored{ID: "prod", DisplayName: "Production", AllowedGroups: []string{"k9w:ops"}, CreatedAt: now, UpdatedAt: now,
		Creds: Credentials{Server: "https://prod.example.com:6443", Token: "t", CAData: f.ca()}}
	v1 := legacyRecord(t, st, c)
	// The worst case: no marker and no version 3 record.
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{"cluster.prod": v1}); err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	st, _ = NewStore(b, testKey(1), slogTo(&logs))
	if got, err := st.Load(ctx); err != nil || len(got) != 0 {
		t.Fatalf("a version 1 record was read: %+v %v", got, err)
	}
	if !strings.Contains(logs.String(), "add the cluster again") {
		t.Fatalf("no warning names the cause: %s", logs.String())
	}
	if n, err := st.Migrate(ctx); err != nil || n != 0 {
		t.Fatalf("Migrate rewrote a version 1 record: %d %v", n, err)
	}
	snap, _ = b.Load(ctx)
	if string(snap.Data["cluster.prod"]) != string(v1) {
		t.Fatal("Migrate changed the version 1 record")
	}
	if got, _ := st.Load(ctx); len(got) != 0 {
		t.Fatalf("read after Migrate: %+v", got)
	}
	if _, err := CheckStored(map[string][]byte{"cluster.prod": v1}, testKey(1)); err == nil {
		t.Fatal("CheckStored accepted a version 1 record")
	}
}

// A version 2 record (bound, but before the access table) is still read and
// rewritten as version 3 once.
func TestStoreMigratesVersion2RecordsOnce(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	st, _ := NewStore(b, testKey(1), nil)
	f := newFakeAPI(t, true)
	now := time.Now().UTC().Truncate(time.Second)
	c := Stored{ID: "prod", DisplayName: "Production", AllowedGroups: []string{"k9w:ops"}, CreatedAt: now, UpdatedAt: now,
		Creds: Credentials{Server: "https://prod.example.com:6443", Token: "t", CAData: f.ca()}}
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{"cluster.prod": v2Record(t, st, c)}); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Load(ctx); err != nil || len(got) != 1 || got[0].DisplayName != "Production" {
		t.Fatalf("version 2 record: %+v %v", got, err)
	}
	n, err := st.Migrate(ctx)
	if err != nil || n != 1 {
		t.Fatalf("migrated %d: %v", n, err)
	}
	snap, _ = b.Load(ctx)
	if !strings.Contains(string(snap.Data["cluster.prod"]), `"v":3`) || len(snap.Data[migratedKey]) == 0 {
		t.Fatalf("not migrated: %s", snap.Data["cluster.prod"])
	}
	if got, err := st.Load(ctx); err != nil || len(got) != 1 || got[0].AllowedGroups[0] != "k9w:ops" {
		t.Fatalf("after the migration: %+v %v", got, err)
	}
	if n, err := st.Migrate(ctx); err != nil || n != 0 {
		t.Fatalf("second migration: %d %v", n, err)
	}
}

// ---- 8. visibility ----

func TestEmptyAllowedGroupsMeansAdministratorsOnly(t *testing.T) {
	ctx := context.Background()
	remote := newFakeAPI(t, true)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true} }})
	if _, err := r.Add(ctx, Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "t"}, false); err != nil {
		t.Fatal(err)
	}
	groups := []string{"k9w:viewer", "k9w:editor", "k9w:ops"}
	if _, err := r.FactoryFor(kube.Identity{Username: "u", Groups: groups, Cluster: "prod"}); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("a cluster without allowedGroups is open: %v", err)
	}
	if _, err := r.FactoryFor(kube.Identity{Username: "root", Groups: []string{AdminGroup}, Cluster: "prod"}); err != nil {
		t.Fatalf("an administrator: %v", err)
	}
	// The primary cluster's migrated table gives viewers and editors no
	// namespaces until an administrator assigns them (assess-1 D3).
	if _, err := r.FactoryFor(kube.Identity{Username: "u", Groups: groups}); !errors.Is(err, ErrNoAccess) {
		t.Fatal(err)
	}
	if got := r.Visible(kube.Identity{Username: "u", Groups: groups}); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestServerURLsAreHiddenFromUsers(t *testing.T) {
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	if _, err := r.SetAccess(context.Background(), DefaultID, []AccessEntry{{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}}}); err != nil {
		t.Fatal(err)
	}
	if got := r.Visible(kube.Identity{Username: "u", Groups: []string{kube.ClusterAdminGroup, "k9w:viewer"}}); got[0].Server != "" {
		t.Fatalf("a cluster admin sees the primary server: %+v", got[0])
	}
	if got := r.Visible(kube.Identity{Username: "u", Groups: []string{"k9w:viewer"}}); got[0].Server != "" {
		t.Fatalf("the primary server is shown to a viewer: %+v", got[0])
	}
	if got := r.Visible(kube.Identity{Username: "u", Groups: []string{AdminGroup}}); got[0].Server == "" {
		t.Fatalf("an admin does not see the primary server: %+v", got[0])
	}
	if res, err := r.Resolve(kube.Identity{Username: "v", Groups: []string{"k9w:viewer"}}); err != nil || res.Info.Server != "" {
		t.Fatalf("%+v %v", res.Info, err)
	}
}

// ---- helpers ----

func selfCA(t *testing.T) string {
	t.Helper()
	ca, _ := selfSignedPair(t)
	return ca
}

func slogTo(w io.Writer) *slog.Logger { return slog.New(slog.NewTextHandler(w, nil)) }

// aadLegacy is the additional data of version 1 records.
func aadLegacy(id, server string, insecure bool) []byte {
	return []byte("k9w/cluster/v1\x00" + id + "\x00" + server + "\x00" + fmt.Sprint(insecure))
}

// v2Record is a version 2 record: the whole record bound, no access table.
func v2Record(t *testing.T, s *Store, c Stored) []byte {
	t.Helper()
	plain, err := json.Marshal(c.Creds)
	if err != nil {
		t.Fatal(err)
	}
	r := record{
		V: v2Version, ID: c.ID, DisplayName: c.DisplayName, Server: c.Creds.Server, Insecure: c.Creds.Insecure,
		AuthKind: c.Creds.AuthKind(), CAFingerprint: c.Creds.Fingerprint(), AllowedGroups: c.AllowedGroups,
		CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC(),
	}
	if r.Sealed, err = store.Seal(s.key, aadV2(r), plain); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// legacyRecord is what the store wrote before the whole record was bound:
// version 1, the credentials sealed with the id, server and insecure flag only.
func legacyRecord(t *testing.T, s *Store, c Stored) []byte {
	t.Helper()
	plain, err := json.Marshal(c.Creds)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := store.Seal(s.key, aadLegacy(c.ID, c.Creds.Server, c.Creds.Insecure), plain)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(record{
		V: legacyVersion, ID: c.ID, DisplayName: c.DisplayName, Server: c.Creds.Server, Insecure: c.Creds.Insecure,
		AuthKind: c.Creds.AuthKind(), CAFingerprint: c.Creds.Fingerprint(), AllowedGroups: c.AllowedGroups,
		CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC(), Sealed: sealed,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
