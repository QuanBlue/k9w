package clusters

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func okTest(context.Context, Credentials) TestResult { return TestResult{OK: true} }

// storeRegistry is a loaded registry over b whose connection tests pass.
func storeRegistry(t *testing.T, b store.Backend, o Options) *Registry {
	t.Helper()
	if o.Test == nil {
		o.Test = okTest
	}
	if o.Groups == nil {
		o.Groups = StaticGroups(allowlist)
	}
	r, _ := newRegistry(t, b, o)
	if err := r.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

func remoteSpec(t *testing.T, id string) Spec {
	f := newFakeAPI(t, true)
	return Spec{ID: id, Server: f.srv.URL, CAData: f.ca(), Token: "t"}
}

func mustAdd(t *testing.T, r *Registry, spec Spec) {
	t.Helper()
	if _, err := r.Add(context.Background(), spec, false); err != nil {
		t.Fatal(err)
	}
}

// syncBuf is a log that goroutines may write while the test reads it.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// until waits for cond, failing the test after a while.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestRegistryChangesFailWhenTheStoreCannotBeRead(t *testing.T) {
	ctx := context.Background()
	b := &scriptBE{Backend: store.NewMemoryBackend()}
	r := storeRegistry(t, b, Options{})
	mustAdd(t, r, remoteSpec(t, "prod"))
	next := remoteSpec(t, "next")
	b.set(func(b *scriptBE) { b.loadErr = failing(errTest) })

	errs := map[string]error{}
	errs["DropUser"] = r.DropUser(ctx, "bob")
	_, errs["SetAccess"] = r.SetAccess(ctx, "prod", nil)
	errs["StoreAccess"] = r.StoreAccess(ctx, "prod", nil)
	_, errs["MarkApplied"] = r.MarkApplied(ctx, "prod")
	_, errs["Update of the primary"] = r.Update(ctx, DefaultID, Spec{Access: &[]AccessEntry{}}, false)
	errs["GrantGroup"] = r.GrantGroup(ctx, "team-x")
	errs["ForgetGroup"] = r.ForgetGroup(ctx, "ops")
	_, errs["AddRow"] = r.AddRow(ctx, "prod", ent(SubjectUser, "bob", RoleViewer), false)
	_, errs["Add"] = r.Add(ctx, next, false)
	_, errs["Update"] = r.Update(ctx, "prod", Spec{}, false)
	errs["Remove"] = r.Remove(ctx, "prod")
	_, errs["SetLook"] = r.SetLook(ctx, "prod", Spec{})
	for name, err := range errs {
		if !errors.Is(err, errTest) {
			t.Errorf("%s: %v, want the read error", name, err)
		}
	}
	if _, err := r.AdminGet("prod"); err != nil {
		t.Fatalf("the cluster is gone after failed changes: %v", err)
	}
}

func TestRegistryWritesThatFail(t *testing.T) {
	ctx := context.Background()
	b := &scriptBE{Backend: store.NewMemoryBackend()}
	logs := &syncBuf{}
	r := storeRegistry(t, b, Options{Logger: slogTo(logs)})
	mustAdd(t, r, remoteSpec(t, "prod"))
	mustAdd(t, r, remoteSpec(t, "dev"))
	if _, err := r.SetAccess(ctx, "prod", []AccessEntry{ent(SubjectUser, "bob", RoleViewer, "team-a"), ent(SubjectGroup, "k9w:viewer", RoleViewer)}); err != nil {
		t.Fatal(err)
	}
	newSpec := remoteSpec(t, "new")
	b.set(func(b *scriptBE) { b.saveErr = failing(errTest) })
	if err := r.DropUser(ctx, "bob"); !errors.Is(err, errTest) {
		t.Errorf("DropUser: %v", err)
	}
	if _, err := r.MarkApplied(ctx, "prod"); !errors.Is(err, errTest) {
		t.Errorf("MarkApplied: %v", err)
	}
	// dev has no row of the group: skipped; the primary and prod fail.
	if err := r.ForgetGroup(ctx, "k9w:viewer"); !errors.Is(err, errTest) {
		t.Errorf("ForgetGroup: %v", err)
	}
	if _, err := r.Add(ctx, newSpec, false); !errors.Is(err, errTest) {
		t.Errorf("Add: %v", err)
	}
	if err := r.Remove(ctx, "dev"); !errors.Is(err, errTest) {
		t.Errorf("Remove: %v", err)
	}
	if _, err := r.SetLook(ctx, "dev", Spec{}); !errors.Is(err, errTest) {
		t.Errorf("SetLook: %v", err)
	}
	if table, _ := r.Access("prod"); len(table) != 2 {
		t.Fatalf("a failed write changed the table in memory: %+v", table)
	}

	// Only the write of the look fails: the cluster is added all the same.
	third := remoteSpec(t, "third")
	_, saves := b.counts()
	b.set(func(b *scriptBE) { b.saveErr = failingOn(saves+2, errTest) })
	if _, err := r.Add(ctx, third, false); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !strings.Contains(logs.String(), "cannot save the label and colour") {
		t.Fatalf("no warning: %s", logs)
	}
	// An edit whose look cannot be written fails.
	_, saves = b.counts()
	b.set(func(b *scriptBE) { b.saveErr = failingOn(saves+2, errTest) })
	label := "L1"
	if _, err := r.Update(ctx, "prod", Spec{Label: &label}, false); !errors.Is(err, errTest) {
		t.Fatalf("Update: %v", err)
	}
}

func TestSeedingThePrimaryTable(t *testing.T) {
	ctx := context.Background()
	// The first table cannot be written: the allowlist applies, and the store counts as read.
	b := &scriptBE{Backend: store.NewMemoryBackend(), saveErr: failing(errTest)}
	logs := &syncBuf{}
	r, _ := newRegistry(t, b, Options{Groups: StaticGroups(allowlist), Logger: slogTo(logs)})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if r.Unread() || !strings.Contains(logs.String(), "cannot save the access table of the primary cluster") {
		t.Fatalf("unread %v: %s", r.Unread(), logs)
	}
	// The table the migration makes from the allowlist: the custom group ops has access.
	if _, err := r.Resolve(kube.Identity{Username: "u", Groups: []string{"ops"}}); err != nil {
		t.Fatalf("the allowlist does not apply: %v", err)
	}

	// Another process saved a table meanwhile, which is gone at the next read.
	b = &scriptBE{Backend: store.NewMemoryBackend()}
	r, _ = newRegistry(t, b, Options{Groups: StaticGroups(allowlist)})
	n := 0
	b.set(func(b *scriptBE) {
		b.view = func(s store.Snapshot) store.Snapshot {
			n++
			if n == 2 {
				d := maps.Clone(s.Data)
				if d == nil {
					d = map[string][]byte{}
				}
				d[primaryAccessKey] = []byte("{}")
				s.Data = d
			}
			return s
		}
	})
	r.wmu.Lock()
	err := r.loadPrimaryAccess(ctx)
	r.wmu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "disappeared") || !r.Unread() {
		t.Fatalf("%v, unread %v", err, r.Unread())
	}
}

func TestRegistryWithoutAStore(t *testing.T) {
	ctx := context.Background()
	// Set up as the app does: callbacks and store before Load and before serving.
	r := New(newPrimary(t), nil, Options{HomeTLS: func(context.Context) *HomeTLS { return otherCA(t) }})
	r.OnStateChange(func(string, bool) {})
	r.Configure(nil, StaticGroups(allowlist))
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if r.Primary() == nil || r.Writable() {
		t.Fatal("Primary or Writable")
	}
	// The primary table is kept in memory only.
	if _, err := r.SetAccess(ctx, DefaultID, []AccessEntry{ent(SubjectUser, "bob", RoleViewer, "team-a")}); err != nil {
		t.Fatal(err)
	}
	if err := r.DropUser(ctx, "bob"); err != nil {
		t.Fatalf("DropUser: %v", err)
	}
	if table, _ := r.Access(DefaultID); slices.ContainsFunc(table, func(e AccessEntry) bool { return e.Name == "bob" }) {
		t.Fatalf("bob kept on the primary: %+v", table)
	}
	_, err1 := r.SetAccess(ctx, "prod", nil)
	err2 := r.StoreAccess(ctx, "prod", nil)
	_, err3 := r.AddRow(ctx, "prod", ent(SubjectUser, "al", RoleViewer), false)
	_, err4 := r.Update(ctx, "prod", Spec{}, false)
	_, err5 := r.SetLook(ctx, "prod", Spec{})
	for i, err := range []error{err1, err2, err3, err4, err5} {
		if !errors.Is(err, ErrNoStore) {
			t.Errorf("%d: %v", i+1, err)
		}
	}
	if err := r.Reload(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRegistryRefusals(t *testing.T) {
	ctx := context.Background()
	r := storeRegistry(t, store.NewMemoryBackend(), Options{})
	mustAdd(t, r, remoteSpec(t, "prod"))
	unknown := map[string]error{}
	_, unknown["AdminGet"] = r.AdminGet("nope")
	_, unknown["SetAccess"] = r.SetAccess(ctx, "nope", nil)
	_, unknown["MarkApplied"] = r.MarkApplied(ctx, "nope")
	_, unknown["AddRow"] = r.AddRow(ctx, "nope", ent(SubjectUser, "bob", RoleViewer), false)
	for name, err := range unknown {
		if !errors.Is(err, ErrUnknown) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := r.SetAccess(ctx, "prod", []AccessEntry{{Subject: SubjectUser, Name: "bob", Role: "bogus"}}); err == nil {
		t.Error("SetAccess took a bogus role")
	}
	if _, err := r.AddRow(ctx, "prod", AccessEntry{Subject: SubjectUser, Name: "bob", Role: "bogus"}, false); err == nil {
		t.Error("AddRow took a bogus role")
	}
	_, err := r.Update(ctx, DefaultID, Spec{Access: &[]AccessEntry{}, AllowedGroups: &[]string{}}, false)
	asInvalid(t, err, "access")
	if a, err := r.Update(ctx, DefaultID, Spec{}, false); err != nil || a.ID != DefaultID {
		t.Fatalf("an update of nothing: %+v %v", a, err)
	}
	if err := r.GrantGroup(ctx, "bad group"); err == nil {
		t.Error("GrantGroup took an invalid name")
	}
	if err := r.GrantGroup(ctx, "team-x"); err != nil {
		t.Fatal(err)
	}
	if table, _ := r.Access(DefaultID); !slices.ContainsFunc(table, func(e AccessEntry) bool {
		return e.Subject == SubjectGroup && e.Name == "team-x" && e.Role == RoleCustom
	}) {
		t.Fatalf("team-x not granted: %+v", table)
	}

	long := strings.Repeat("n", maxDisplayName+1)
	bad := "!!"
	spec := remoteSpec(t, "x")
	spec.DisplayName = long
	_, err = r.Add(ctx, spec, false)
	asInvalid(t, err, "displayName")
	spec.DisplayName, spec.Label = "", &bad
	_, err = r.Add(ctx, spec, false)
	asInvalid(t, err, "label")
	spec.Label, spec.DisplayName = nil, "PRIMARY-CTX"
	_, err = r.Add(ctx, spec, false)
	asInvalid(t, err, "displayName")

	_, err = r.Update(ctx, "prod", Spec{Color: &bad}, false)
	asInvalid(t, err, "color")
	_, err = r.Update(ctx, "prod", Spec{DisplayName: long}, false)
	asInvalid(t, err, "displayName")
	if _, err := r.Update(ctx, "prod", Spec{Access: &[]AccessEntry{ent(SubjectGroup, "k9w:editor", RoleAdmin)}, Delegated: true}, false); !errors.Is(err, ErrAdminRows) {
		t.Errorf("a delegated change of an admin row: %v", err)
	}
	f := newFakeAPI(t, true)
	_, err = r.Update(ctx, "prod", Spec{Server: "https://169.254.169.254:6443", CAData: f.ca(), Token: "t2"}, false)
	asInvalid(t, err, "server")
	if !strings.Contains(err.Error(), "SSRF protection") {
		t.Errorf("a server the policy refuses: %v", err)
	}
	_, err = r.SetLook(ctx, "prod", Spec{Label: &bad})
	asInvalid(t, err, "label")

	// A cluster that does not answer keeps the mode read last.
	e := r.lookup("prod")
	e.mu.Lock()
	e.status = StatusUnreachable
	e.mu.Unlock()
	before, _ := r.Mode("prod")
	if a, err := r.Update(ctx, "prod", Spec{DisplayName: "Renamed"}, false); err != nil || a.DisplayName != "Renamed" {
		t.Fatalf("%+v %v", a, err)
	}
	if after, _ := r.Mode("prod"); after != before || before == "" {
		t.Fatalf("mode %q, then %q", before, after)
	}

	if r.CredentialsID(DefaultID) != "" || r.CredentialsID("nope") != "" || len(r.CredentialsID("prod")) != 64 {
		t.Fatal("CredentialsID")
	}
	res, err := r.Resolve(kube.Identity{Dev: true})
	if err != nil || !res.Grant.All || res.Grant.Role != RoleAdmin {
		t.Fatalf("dev: %+v %v", res, err)
	}
	if _, err := r.SetAccess(ctx, DefaultID, []AccessEntry{ent(SubjectUser, "bob", RoleViewer)}); err != nil {
		t.Fatal(err)
	}
	res, err = r.Resolve(kube.Identity{Username: "bob"})
	if err != nil || res.Identity.Member == nil || len(res.Identity.Member) != 0 {
		t.Fatalf("no groups: %+v %v", res.Identity, err)
	}
}

func TestRowsAboveTheCeilingAreRefused(t *testing.T) {
	ctx := context.Background()
	r := storeRegistry(t, store.NewMemoryBackend(), Options{ReadMode: FixedCeiling(kube.LevelViewer, map[string]kube.Level{"team-a": kube.LevelViewer})})
	editors := []AccessEntry{ent(SubjectGroup, "k9w:editor", RoleEditor)}
	spec := remoteSpec(t, "low")
	spec.Access = &editors
	if _, err := r.Add(ctx, spec, false); !errors.Is(err, ErrCeiling) {
		t.Fatalf("Add: %v", err)
	}
	spec.Access = nil
	mustAdd(t, r, spec)
	if _, err := r.Update(ctx, "low", Spec{Access: &editors}, false); !errors.Is(err, ErrCeiling) {
		t.Fatalf("Update: %v", err)
	}
}

// liveGroups is a group allowlist that changes.
type liveGroups struct {
	mu sync.Mutex
	g  []string
}

func (l *liveGroups) Allowed() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.g)
}

func TestClustersThatCannotBeBuilt(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	writer := storeRegistry(t, mem, Options{})
	mustAdd(t, writer, remoteSpec(t, "prod"))

	// An install name the factory refuses: stored clusters are skipped, new ones refused.
	logs := &syncBuf{}
	bad := storeRegistry(t, mem, Options{Install: "Not Valid", Logger: slogTo(logs)})
	if _, err := bad.AdminGet("prod"); !errors.Is(err, ErrUnknown) || !strings.Contains(logs.String(), "skipping a stored cluster that cannot be used") {
		t.Fatalf("%v: %s", err, logs)
	}
	_, err := bad.Add(ctx, remoteSpec(t, "x"), false)
	asInvalid(t, err, "server")
	logs = &syncBuf{}
	stale := storeRegistry(t, mem, Options{Install: "Not Valid", MaxStale: time.Hour, Logger: slogTo(logs)})
	if _, err := stale.AdminGet("prod"); !errors.Is(err, ErrUnknown) || !strings.Contains(logs.String(), "skipping a stored cluster that cannot be used") {
		t.Fatalf("%v: %s", err, logs)
	}

	// A group name the factory refuses, after the cluster was added.
	groups := &liveGroups{g: slices.Clone(allowlist)}
	r := storeRegistry(t, store.NewMemoryBackend(), Options{Groups: groups})
	mustAdd(t, r, remoteSpec(t, "prod"))
	groups.mu.Lock()
	groups.g = append(groups.g, "bad group")
	groups.mu.Unlock()
	_, err = r.Update(ctx, "prod", Spec{DisplayName: "Other"}, false)
	asInvalid(t, err, "server")
}

func TestConnectionTestBranches(t *testing.T) {
	ctx := context.Background()
	// The mode cannot be read: a warning, the test still passes.
	a := newLowPrivAPI(t)
	a.set(func(a *lowPrivAPI) { a.fail = true })
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Groups: StaticGroups(allowlist)})
	res, err := r.Test(ctx, "", a.spec("x"))
	if err != nil || !res.OK || !strings.Contains(strings.Join(res.Warnings, "\n"), "cannot tell whether the cluster would be served") {
		t.Fatalf("%+v %v", res, err)
	}

	// A registry without a primary cluster (the command line) cannot test it.
	st, _ := NewStore(store.NewMemoryBackend(), testKey(7), nil)
	if _, err := New(nil, st, Options{}).Test(ctx, DefaultID, Spec{}); !errors.Is(err, ErrUnknown) {
		t.Fatalf("no primary: %v", err)
	}

	// The primary answers: its own credential is checked.
	f := newFakeAPI(t, true)
	pf, err := kube.NewImpersonatingFactory(&rest.Config{Host: f.srv.URL, TLSClientConfig: rest.TLSClientConfig{CAData: []byte(f.ca())}}, "home", kube.DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	res, err = New(pf, st, Options{}).Test(ctx, DefaultID, Spec{})
	if err != nil || !res.OK || res.Version != "v1.33.2" || !res.CanImpersonate {
		t.Fatalf("primary: %+v %v", res, err)
	}

	// Its TLS identity is read from its CA file and the key its server presents.
	ca := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(ca, []byte(f.ca()), 0o600); err != nil {
		t.Fatal(err)
	}
	pf2, err := kube.NewImpersonatingFactory(&rest.Config{Host: f.srv.URL, TLSClientConfig: rest.TLSClientConfig{CAFile: ca}}, "home", kube.DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	h := New(pf2, st, Options{}).primaryTLS(ctx)
	if h == nil || h.Roots == nil || len(h.Keys) != 1 || h.Keys[0] != sha256.Sum256(f.srv.Certificate().RawSubjectPublicKeyInfo) {
		t.Fatalf("%+v", h)
	}
	if !h.matches([]*x509.Certificate{f.srv.Certificate()}) {
		t.Fatal("the primary's own certificate does not match")
	}
}

func TestPrimaryUIDAsAnActorThatCannotBeImpersonated(t *testing.T) {
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Groups: StaticGroups(allowlist), HomeTLS: func(context.Context) *HomeTLS { return nil },
		Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true, ClusterUID: "uid-x"} }})
	res, err := r.Test(WithActor(context.Background(), kube.Identity{}), "", remoteSpec(t, "x"))
	if err != nil || !slices.Contains(res.Warnings, ErrHomeUnknown.Error()) {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestCeilingRegistryBranches(t *testing.T) {
	ctx := context.Background()
	if refusedCode(nil) != 0 {
		t.Error("refusedCode(nil)")
	}
	if !strings.Contains(credentialRefused(403), "may no longer read its own rights") {
		t.Error("credentialRefused(403)")
	}
	if got := ceilingErrorText(apierrors.NewUnauthorized("x")); got != credentialRefused(401) {
		t.Errorf("ceilingErrorText(401) = %q", got)
	}
	// A kubeconfig with both a CA and insecure-skip-tls-verify (taken with
	// insecure): client-go builds no client from it.
	f := newFakeAPI(t, true)
	plain, _ := newRegistry(t, store.NewMemoryBackend(), Options{Groups: StaticGroups(allowlist)})
	if _, err := plain.readMode(ctx, Credentials{Server: f.srv.URL, CAData: f.ca(), SkipTLS: true, Insecure: true, Token: "t"}); err == nil {
		t.Error("readMode built a client from a CA and skipped verification")
	}

	r := storeRegistry(t, store.NewMemoryBackend(), Options{})
	mustAdd(t, r, remoteSpec(t, "prod"))
	e := r.lookup("prod")
	// Not read yet: the reason is kept for the admin view.
	e.shared.Store(nil)
	r.markRefused(e, 401)
	if why := e.modeErr.Load(); why == nil || !strings.Contains(*why, "HTTP 401") || e.shared.Load() != nil {
		t.Fatalf("not read: %v", why)
	}
	// Impersonation stays.
	imp := &sharedState{mode: ModeImpersonation}
	e.shared.Store(imp)
	r.markRefused(e, 403)
	if e.shared.Load() != imp {
		t.Fatal("impersonation changed")
	}
	// The same refusal again changes nothing.
	same := unknownCeiling(credentialRefused(401))
	e.shared.Store(same)
	r.markRefused(e, 401)
	if e.shared.Load() != same {
		t.Fatal("the same refusal installed a new state")
	}

	if !sameMode(nil, nil) || sameMode(&sharedState{mode: ModeShared}, &sharedState{mode: ModeShared, ceiling: &Ceiling{}}) {
		t.Error("sameMode")
	}
	if r.recheck(ctx, nil) != nil || r.recheck(ctx, r.primary) != nil {
		t.Error("recheck of nothing")
	}
	r.applyMode(nil, imp, true)
	r.applyMode(r.primary, &sharedState{mode: ModeShared}, true)
	if m, _ := r.Mode(DefaultID); m != ModeImpersonation {
		t.Error("the primary changed mode")
	}
	if exceeds(nil, []AccessEntry{ent(SubjectUser, "a", RoleAdmin)}) != nil {
		t.Error("exceeds outside shared mode")
	}
	if m, c := r.Mode("nope"); m != "" || c != nil {
		t.Error("Mode of an unknown cluster")
	}
	if m, c := r.Mode(DefaultID); m != ModeImpersonation || c != nil {
		t.Error("Mode of the primary")
	}
	if cloneCeiling(nil) != nil {
		t.Error("cloneCeiling(nil)")
	}
	if st, err := FailedReading(errTest)(ctx, Credentials{}); st != nil || !errors.Is(err, errTest) {
		t.Error("FailedReading")
	}
	// Nothing to read again: unknown, primary, or no background checks.
	r.CeilingRefused("nope")
	r.CeilingRefused(DefaultID)
	quiet := storeRegistry(t, store.NewMemoryBackend(), Options{NoBackgroundChecks: true})
	mustAdd(t, quiet, remoteSpec(t, "prod"))
	quiet.CeilingRefused("prod")
	if quiet.lookup("prod").refusedAt.Load() != 0 {
		t.Fatal("a check was started")
	}
}

// A write the cluster refuses in shared-identity mode reads the ceiling again.
func TestARefusedSharedWriteRereadsTheCeiling(t *testing.T) {
	ctx := context.Background()
	a := newLowPrivAPI(t)
	labRights(a)
	r := sharedRegistry(t, a)
	if _, err := r.SetAccess(ctx, "low", []AccessEntry{ent(SubjectUser, "ed", RoleEditor, "team-a")}); err != nil {
		t.Fatal(err)
	}
	res, err := r.Resolve(kube.Identity{Username: "ed", Groups: []string{}, Cluster: "low"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := res.Factory.For(res.Identity)
	if err != nil {
		t.Fatal(err)
	}
	reviews := func() int {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.reviews
	}
	before := reviews()
	if err := c.Delete(ctx, kube.GVR{Version: "v1", Resource: "configmaps"}, "team-a", "x", nil, ""); err == nil {
		t.Fatal("the cluster did not refuse")
	}
	until(t, "the ceiling to be read again", func() bool { return reviews() > before })
}

func TestStaleNoteOnARefusal(t *testing.T) {
	ctx := context.Background()
	f := newFakeAPI(t, true) // kube-system answers 403
	r := storeRegistry(t, store.NewMemoryBackend(), Options{})
	mustAdd(t, r, Spec{ID: "prod", Server: f.srv.URL, CAData: f.ca(), Token: "t"})
	if _, err := r.SetAccess(ctx, "prod", []AccessEntry{ent(SubjectUser, "al", RoleViewer)}); err != nil {
		t.Fatal(err)
	}
	res, err := r.Resolve(kube.Identity{Username: "al", Groups: []string{}, Cluster: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := res.Factory.For(res.Identity)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.GetObject(ctx, kubeSystem, "", "kube-system")
	if err == nil || !strings.Contains(err.Error(), StaleManifestNote) {
		t.Fatalf("%v", err)
	}
}

func TestReloadBranches(t *testing.T) {
	ctx := context.Background()
	down := &scriptBE{Backend: store.NewMemoryBackend(), loadErr: failing(errTest)}
	r, _ := newRegistry(t, down, Options{Groups: StaticGroups(allowlist), MaxStale: time.Hour})
	if err := r.Load(ctx); !errors.Is(err, errTest) {
		t.Fatalf("Load: %v", err)
	}
	ro := &scriptBE{Backend: store.NewMemoryBackend(), saveErr: failing(errTest)}
	r, _ = newRegistry(t, ro, Options{Groups: StaticGroups(allowlist), MaxStale: time.Hour})
	if err := r.Load(ctx); !errors.Is(err, errTest) {
		t.Fatalf("Load with no table and none can be written: %v", err)
	}

	mem := store.NewMemoryBackend()
	logs := &syncBuf{}
	replica := storeRegistry(t, mem, Options{MaxStale: time.Hour, Logger: slogTo(logs)})
	writer := storeRegistry(t, mem, Options{})
	mustAdd(t, writer, remoteSpec(t, "prod"))
	if err := replica.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	changed := make(chan string, 4)
	replica.OnAccessChange(func(id string) { changed <- id })
	// Another name and another table: the entry is rebuilt and its users are told.
	if _, err := writer.Update(ctx, "prod", Spec{DisplayName: "Prod 2", Access: &[]AccessEntry{ent(SubjectUser, "bob", RoleViewer, "team-a")}}, false); err != nil {
		t.Fatal(err)
	}
	if err := replica.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-changed:
		if id != "prod" {
			t.Fatalf("changed %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no access change")
	}
	// A primary table edited by hand is refused at the next read.
	snap, _ := mem.Load(ctx)
	data := maps.Clone(snap.Data)
	data[primaryAccessKey] = []byte(`{"v":1,"access":[],"sealed":"AAAA"}`)
	if err := mem.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	if err := replica.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if table, _ := replica.Access(DefaultID); len(table) != 0 || !strings.Contains(logs.String(), "the access table of the primary cluster is refused") {
		t.Fatalf("%+v: %s", table, logs)
	}
}

func TestRetryReadEndsWithTheMonitor(t *testing.T) {
	b := &scriptBE{Backend: store.NewMemoryBackend(), loadErr: failing(errTest)}
	r, _ := newRegistry(t, b, Options{Groups: StaticGroups(allowlist), MonitorInterval: time.Millisecond, MonitorMaxBackoff: 2 * time.Millisecond, NoBackgroundChecks: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.StartMonitor(ctx)
	_ = r.Load(ctx)
	until(t, "several reads", func() bool { n, _ := b.counts(); return n >= 5 })
	cancel()
	until(t, "the retry to end", func() bool {
		r.wmu.Lock()
		defer r.wmu.Unlock()
		return !r.retrying
	})
	if !r.Unread() {
		t.Fatal("read")
	}
}

func TestRightsWhileUnreadAndCustomRows(t *testing.T) {
	ctx := context.Background()
	fb := &flakyBackend{Backend: store.NewMemoryBackend(), down: true}
	r, _ := newRegistry(t, fb, Options{Groups: StaticGroups(allowlist)})
	_ = r.Load(ctx)
	if r.AdminOf("root", []string{AdminGroup}) != nil || r.TopRole("root", []string{AdminGroup}) != "" {
		t.Fatal("rights while unread")
	}
	r2 := storeRegistry(t, store.NewMemoryBackend(), Options{})
	if _, err := r2.SetAccess(ctx, DefaultID, []AccessEntry{{Subject: SubjectGroup, Name: "ops", Role: RoleCustom, Namespaces: []string{}}}); err != nil {
		t.Fatal(err)
	}
	if got := r2.TopRole("u", []string{"ops"}); got != RoleEditor {
		t.Fatalf("custom: %q", got)
	}
}

func TestCheckStoredAndReachable(t *testing.T) {
	ctx := context.Background()
	f := newFakeAPI(t, true)
	mem := store.NewMemoryBackend()
	r := storeRegistry(t, mem, Options{})
	mustAdd(t, r, Spec{ID: "prod", DisplayName: "Prod", Server: f.srv.URL, CAData: f.ca(), Token: "t"})
	snap, _ := mem.Load(ctx)
	ids, err := CheckStored(snap.Data, testKey(7))
	if err != nil || !slices.Equal(ids, []string{"prod"}) {
		t.Fatalf("%v %v", ids, err)
	}
	if _, err := CheckStored(snap.Data, nil); err == nil || !strings.Contains(err.Error(), "no totp-key") {
		t.Fatalf("no key: %v", err)
	}
	newer := maps.Clone(snap.Data)
	newer[entryPrefix+"z"] = []byte(`{"v":99}`)
	if _, err := CheckStored(newer, testKey(7)); !errors.Is(err, store.ErrNewerSchema) {
		t.Fatalf("newer: %v", err)
	}
	reach := CheckReachable(ctx, snap.Data, testKey(7), "ua", &NetPolicy{AllowLoopback: true})
	if len(reach) != 1 || reach[0] != (Reach{ID: "prod", Name: "Prod", OK: true}) {
		t.Fatalf("%+v", reach)
	}
}

// nodesAPI has one node and metrics of two: the second is not a node it lists.
func nodesAPI(t *testing.T) *httptest.Server {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nodes":
			io.WriteString(w, `{"kind":"Table","apiVersion":"meta.k8s.io/v1","metadata":{},"columnDefinitions":[{"name":"Name","type":"string"},{"name":"Status","type":"string"}],"rows":[
{"cells":["n1","Ready"],"object":{"metadata":{"name":"n1","uid":"u1"},"status":{"allocatable":{"cpu":"4","memory":"8Gi"}}}}]}`)
		case "/apis/metrics.k8s.io/v1beta1/nodes":
			io.WriteString(w, `{"items":[{"metadata":{"name":"n1"},"usage":{"cpu":"1","memory":"2Gi"}},{"metadata":{"name":"n9"},"usage":{"cpu":"3","memory":"6Gi"}}]}`)
		default:
			io.WriteString(w, `{"metadata":{},"items":[]}`)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func TestMonitorBranches(t *testing.T) {
	ctx := context.Background()
	if pct(1, 0) != nil {
		t.Error("pct over 0")
	}
	stopEntry(nil)

	s := nodesAPI(t)
	r := storeRegistry(t, store.NewMemoryBackend(), Options{})
	mustAdd(t, r, Spec{ID: "m", Server: s.URL, CAData: string(pemOf(s)), Token: "t"})
	r.Suspect("nope")
	var h Health
	r.readNodes(ctx, r.lookup("m"), &h)
	if h.NodesTotal == nil || *h.NodesTotal != 1 || h.CPUPct == nil || *h.CPUPct != 25 || h.MemPct == nil || *h.MemPct != 25 {
		t.Fatalf("%+v", h)
	}

	// The monitor reads a mode that is not known.
	var reads atomic.Int32
	mr := storeRegistry(t, store.NewMemoryBackend(), Options{MonitorInterval: time.Hour, ReadMode: func(context.Context, Credentials) (*sharedState, error) {
		reads.Add(1)
		return &sharedState{mode: ModeImpersonation}, nil
	}})
	mustAdd(t, mr, remoteSpec(t, "prod"))
	mr.lookup("prod").shared.Store(nil)
	n := reads.Load()
	mctx, cancel := context.WithCancel(ctx)
	defer cancel()
	mr.StartMonitor(mctx)
	until(t, "the mode to be read", func() bool { return reads.Load() > n })
}

func TestHomeTLSBranches(t *testing.T) {
	ctx := context.Background()
	f := newFakeAPI(t, true)
	chain := []*x509.Certificate{f.srv.Certificate()}
	if (&HomeTLS{Keys: [][32]byte{{1}}}).matches(chain) {
		t.Error("another key matched")
	}
	roots := x509.NewCertPool()
	roots.AddCert(f.srv.Certificate())
	if !(&HomeTLS{Roots: roots}).matches(append(chain, f.srv.Certificate())) {
		t.Error("a chain with an intermediate did not match")
	}
	if serverChain(ctx, "://bad", "", nil) != nil {
		t.Error("a bad URL")
	}
	var dialed string
	dial := func(_ context.Context, _, addr string) (net.Conn, error) { dialed = addr; return nil, errTest }
	if serverChain(ctx, "https://k8s.example.com", "", dial) != nil || dialed != "k8s.example.com:443" {
		t.Errorf("dialed %q", dialed)
	}
}

func TestParseArgsBranches(t *testing.T) {
	a, err := parseArgs([]string{"test", "--insecure=true", "--force=false", "--context", "c2", "--kubeconfig", "k", "--"})
	if err != nil || !a.insecure || a.force || a.context != "c2" || a.cmd != "test" {
		t.Fatalf("%+v %v", a, err)
	}
	a, err = parseArgs([]string{"delete", "--", "--id"})
	if err != nil || a.id != "--id" {
		t.Fatalf("after --: %+v %v", a, err)
	}
	for _, args := range [][]string{{"list", "--id"}, {"access", "x", "--set="}, {"list", "--users-file="}} {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("%q: no error", args)
		}
	}
}

func TestDropUserFromStoresAndOpenErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	if err := DropUserFromStores(ctx, uf, "bob", CLIDeps{}); err != nil {
		t.Fatal(err)
	}
	if err := DropUserFromStores(ctx, filepath.Join(dir, "clusters.json"), "bob", CLIDeps{}); err == nil {
		t.Fatal("a users file named clusters.json")
	}
	bad := filepath.Join(t.TempDir(), "users.json")
	if err := os.WriteFile(store.DefaultKeysFile(bad), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := DropUserFromStores(ctx, bad, "bob", CLIDeps{}); err == nil || !strings.Contains(err.Error(), "reading the keys") {
		t.Fatalf("keys: %v", err)
	}
	unreadable := filepath.Join(t.TempDir(), "users.json")
	if err := os.Mkdir(store.DefaultClustersFile(unreadable), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := DropUserFromStores(ctx, unreadable, "bob", CLIDeps{}); err == nil || !strings.Contains(err.Error(), "reading the clusters") {
		t.Fatalf("clusters: %v", err)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errTest }

func TestCLISharedClusterAndFileErrors(t *testing.T) {
	a := newLowPrivAPI(t)
	labRights(a)
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	kc := kubeconfigFile(t, dir, a.srv.URL, string(pemOf(a.srv)), "low-token")
	if r := runCLI(t, uf, "add", "--id", "low", "--kubeconfig", kc); r.code != 0 {
		t.Fatalf("add: %+v", r)
	}
	if r := runCLI(t, uf, "list"); r.code != 0 || !strings.Contains(r.stdout, "warning: "+SharedAuditNote) {
		t.Fatalf("list: %+v", r)
	}
	var errb bytes.Buffer
	if code := RunCommand(context.Background(), []string{"list", "--users-file", uf}, failWriter{}, &errb, CLIDeps{}); code != 1 || !strings.Contains(errb.String(), "test: failed") {
		t.Fatalf("list to a failing writer: %d %s", code, errb.String())
	}
	r := runCLI(t, uf, "test", "low")
	for _, want := range []string{"can impersonate users and groups: NO", "kubeconfig identity: system:serviceaccount:team-a:k9w-low", "  team-a: up to editor", "  team-b: up to viewer", "  2 namespace(s) the kubeconfig cannot read are hidden"} {
		if r.code != 0 || !strings.Contains(r.stdout, want) {
			t.Errorf("test: missing %q in %+v", want, r)
		}
	}

	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, bytes.Repeat([]byte(" "), maxAccessBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	bigKC := filepath.Join(dir, "big.yaml")
	if err := os.WriteFile(bigKC, bytes.Repeat([]byte("#"), maxKubeconfigBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	null := filepath.Join(dir, "null.json")
	if err := os.WriteFile(null, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused := kubeconfigFile(t, dir, "https://127.0.0.1:1", "", "t")
	blocked := kubeconfigFile(t, dir, "https://169.254.169.254:6443", "", "t")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"access", "low", "--set", filepath.Join(dir, "missing")}, "no such file"},
		{[]string{"access", "low", "--set", dir}, "is a directory"},
		{[]string{"access", "low", "--set", big}, "larger than"},
		{[]string{"access", "low", "--set", null}, "not a JSON array"},
		{[]string{"look", "low", "--label", "!!"}, "at most 16 of the characters"},
		{[]string{"add", "--id", "x", "--kubeconfig", filepath.Join(dir, "missing")}, "no such file"},
		{[]string{"add", "--id", "x", "--kubeconfig", dir}, "is a directory"},
		{[]string{"add", "--id", "x", "--kubeconfig", bigKC}, "larger than"},
		{[]string{"test", "--kubeconfig", filepath.Join(dir, "missing")}, "no such file"},
		{[]string{"test", "--kubeconfig", refused}, "the cluster did not answer"},
		{[]string{"test", "--kubeconfig", blocked}, "k9w cluster test"},
	} {
		r := runCLI(t, uf, c.args...)
		if r.code != 1 || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%q: %+v, want %q", c.args, r, c.want)
		}
	}
	// --insecure goes into the spec: an http server is taken.
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"gitVersion":"v1.33.2","status":{"allowed":true}}`)
	}))
	t.Cleanup(hs.Close)
	plain := kubeconfigFile(t, dir, hs.URL, "", "t")
	if r := runCLI(t, uf, "test", "--kubeconfig", plain, "--insecure"); r.code != 0 || !strings.Contains(r.stdout, "the connection is not verified") {
		t.Fatalf("insecure: %+v", r)
	}
}

func TestCLIDeleteThatCannotBeWritten(t *testing.T) {
	b := &scriptBE{Backend: store.NewMemoryBackend()}
	r := storeRegistry(t, b, Options{})
	mustAdd(t, r, remoteSpec(t, "prod"))
	b.set(func(b *scriptBE) { b.saveErr = failing(errTest) })
	var out, errb bytes.Buffer
	code := RunCommand(context.Background(), []string{"delete", "prod"}, &out, &errb, CLIDeps{Registry: r})
	if code != 1 || !strings.Contains(errb.String(), "test: failed") {
		t.Fatalf("%d %s", code, errb.String())
	}
}
