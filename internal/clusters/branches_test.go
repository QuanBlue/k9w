package clusters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

var errTest = errors.New("test: failed")

// scriptBE is a store whose reads and writes fail as a test says, by call
// number (1-based).
type scriptBE struct {
	store.Backend
	mu           sync.Mutex
	loads, saves int
	loadErr      func(n int) error
	saveErr      func(n int) error
	// empty answers every read with a snapshot without data, and takes every write.
	empty bool
	// view, when set, changes what a read returns.
	view func(store.Snapshot) store.Snapshot
}

func (b *scriptBE) Load(ctx context.Context) (store.Snapshot, error) {
	b.mu.Lock()
	b.loads++
	n, loadErr, view := b.loads, b.loadErr, b.view
	b.mu.Unlock()
	if loadErr != nil {
		if err := loadErr(n); err != nil {
			return store.Snapshot{}, err
		}
	}
	if b.empty {
		return store.Snapshot{}, nil
	}
	s, err := b.Backend.Load(ctx)
	if err == nil && view != nil {
		s = view(s)
	}
	return s, err
}

// set changes the behaviour under the lock (the monitor may be reading).
func (b *scriptBE) set(fn func(b *scriptBE)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fn(b)
}

// counts returns the reads and writes so far.
func (b *scriptBE) counts() (loads, saves int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.loads, b.saves
}

func (b *scriptBE) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	b.mu.Lock()
	b.saves++
	n, saveErr := b.saves, b.saveErr
	b.mu.Unlock()
	if saveErr != nil {
		if err := saveErr(n); err != nil {
			return err
		}
	}
	if b.empty {
		return nil
	}
	return b.Backend.Save(ctx, base, data)
}

func failing(err error) func(int) error { return func(int) error { return err } }

func failingOn(k int, err error) func(int) error {
	return func(n int) error {
		if n == k {
			return err
		}
		return nil
	}
}

// year10000 is a time JSON cannot encode.
var year10000 = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)

func TestNewStoreRefusals(t *testing.T) {
	if _, err := NewStore(nil, testKey(1), nil); err == nil || !strings.Contains(err.Error(), "no backend") {
		t.Fatalf("no backend: %v", err)
	}
	if _, err := NewStore(store.NewMemoryBackend(), []byte("short"), nil); err == nil || !strings.Contains(err.Error(), "32 bytes") {
		t.Fatalf("short key: %v", err)
	}
}

func TestAADTreatsNilGroupsAsEmpty(t *testing.T) {
	if !bytes.Equal(aad(record{ID: "a"}), aad(record{ID: "a", AllowedGroups: []string{}})) {
		t.Fatal("aad: nil groups differ from no groups")
	}
	if !bytes.Equal(aadV2(record{ID: "a"}), aadV2(record{ID: "a", AllowedGroups: []string{}})) {
		t.Fatal("aadV2: nil groups differ from no groups")
	}
}

// A record whose seal opens but whose credentials are wrong is refused.
func TestDecodeRefusesSealedButWrongCredentials(t *testing.T) {
	st, err := NewStore(store.NewMemoryBackend(), testKey(1), nil)
	if err != nil {
		t.Fatal(err)
	}
	sealed := func(r record, plain string) []byte {
		r.V, r.ID = recordVersion, "x"
		var err error
		if r.Sealed, err = store.Seal(st.key, aad(r), []byte(plain)); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(r)
		return raw
	}
	for _, c := range []struct {
		name  string
		r     record
		plain string
		want  string
	}{
		{"not JSON", record{Server: "https://a:1", AuthKind: AuthToken}, "nope", "credentials are unreadable"},
		{"another server", record{Server: "https://a:1", AuthKind: AuthToken}, `{"server":"https://b:1","token":"t"}`, "record and credentials disagree"},
		{"invalid", record{AuthKind: AuthToken}, `{"token":"t"}`, "server"},
	} {
		_, _, err := st.decode(entryPrefix+"x", sealed(c.r, c.plain))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestStoreWritesAndReadsFail(t *testing.T) {
	ctx := context.Background()
	down := &scriptBE{Backend: store.NewMemoryBackend(), loadErr: failing(errTest)}
	st, _ := NewStore(down, testKey(1), nil)
	if _, err := st.Load(ctx); !errors.Is(err, errTest) {
		t.Fatalf("Load: %v", err)
	}
	if err := st.Delete(ctx, "x"); !errors.Is(err, errTest) {
		t.Fatalf("Delete: %v", err)
	}

	// A store that holds nothing yet answers a nil map: a write starts one.
	empty := &scriptBE{Backend: store.NewMemoryBackend(), empty: true}
	st, _ = NewStore(empty, testKey(1), nil)
	if err := st.SavePrimaryAccess(ctx, nil, AppliedBaseline, time.Now()); err != nil {
		t.Fatalf("save on an empty store: %v", err)
	}

	// Conflicts are retried, then given up.
	once := &scriptBE{Backend: store.NewMemoryBackend(), saveErr: failingOn(1, store.ErrConflict)}
	st, _ = NewStore(once, testKey(1), nil)
	if err := st.SavePrimaryAccess(ctx, nil, AppliedBaseline, time.Now()); err != nil || once.saves != 2 {
		t.Fatalf("one conflict: %v after %d writes", err, once.saves)
	}
	always := &scriptBE{Backend: store.NewMemoryBackend(), saveErr: failing(store.ErrConflict)}
	st, _ = NewStore(always, testKey(1), nil)
	if err := st.SavePrimaryAccess(ctx, nil, AppliedBaseline, time.Now()); !errors.Is(err, store.ErrConflict) || always.saves != maxStoreRetries {
		t.Fatalf("always a conflict: %v after %d writes", err, always.saves)
	}
}

func TestStoreUnknownAndUnencodable(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	st, _ := NewStore(b, testKey(1), nil)
	c := Stored{ID: "x", DisplayName: "x", Creds: Credentials{Server: "https://a:1", Token: "t"}}
	if err := st.Replace(ctx, c); !errors.Is(err, ErrUnknown) {
		t.Fatalf("Replace: %v", err)
	}
	if err := st.replaceIf(ctx, c, func(Stored) bool { return true }); !errors.Is(err, ErrUnknown) {
		t.Fatalf("replaceIf: %v", err)
	}
	if err := st.Delete(ctx, "x"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("Delete: %v", err)
	}

	// A time JSON cannot hold: nothing is written.
	bad := c
	bad.CreatedAt = year10000
	for name, err := range map[string]error{
		"Create":              st.Create(ctx, bad),
		"Replace":             st.Replace(ctx, bad),
		"replaceIf":           st.replaceIf(ctx, bad, func(Stored) bool { return true }),
		"SavePrimaryAccess":   st.SavePrimaryAccess(ctx, nil, "", year10000),
		"savePrimaryAccessIf": st.savePrimaryAccessIf(ctx, nil, "", year10000, func([]AccessEntry, string) bool { return true }),
	} {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if written, err := st.seedPrimaryAccess(ctx, nil, "", year10000); err == nil || written {
		t.Errorf("seedPrimaryAccess: %v %v", written, err)
	}
	if snap, _ := b.Load(ctx); len(snap.Data) != 0 {
		t.Fatalf("written: %v", snap.Data)
	}

	// A primary table that is not JSON is refused as tampered.
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{primaryAccessKey: []byte("{")}); err != nil {
		t.Fatal(err)
	}
	if _, _, found, err := st.LoadPrimaryAccess(ctx); !found || !errors.Is(err, ErrAccessTampered) {
		t.Fatalf("LoadPrimaryAccess: %v %v", found, err)
	}
}

func kcWith(clusters, users, contexts, current string) string {
	return "apiVersion: v1\nkind: Config\ncurrent-context: " + current + "\nclusters:\n" + clusters + "users:\n" + users + "contexts:\n" + contexts
}

const (
	kcCluster = "- name: k1\n  cluster:\n    server: https://k8s.example.com:6443\n"
	kcUser    = "- name: u1\n  user:\n    token: abc\n"
)

func TestFromKubeconfigBranches(t *testing.T) {
	// One context and no current one: that context.
	c, err := fromKubeconfig(kcWith(kcCluster, kcUser, "- name: only\n  context: {cluster: k1, user: u1}\n", `""`), "", false)
	if err != nil || c.Server != "https://k8s.example.com:6443" || c.Token != "abc" {
		t.Fatalf("one context: %+v %v", c, err)
	}
	two := "- name: a\n  context: {cluster: k1, user: u1}\n- name: b\n  context: {cluster: k1, user: u1}\n"
	for _, tc := range []struct {
		name, kc, field, want string
	}{
		{"several contexts, none current", kcWith(kcCluster, kcUser, two, `""`), "context", "no current context"},
		{"no such cluster", kcWith(kcCluster, kcUser, "- name: a\n  context: {cluster: gone, user: u1}\n", "a"), "kubeconfig", "cluster the file does not define"},
		{"no such user", kcWith(kcCluster, kcUser, "- name: a\n  context: {cluster: k1, user: gone}\n", "a"), "kubeconfig", "user the file does not define"},
		{"proxy", kcWith("- name: k1\n  cluster:\n    server: https://k8s.example.com:6443\n    proxy-url: http://proxy:3128\n", kcUser, "- name: a\n  context: {cluster: k1, user: u1}\n", "a"), "kubeconfig", "proxy-url"},
		{"bad namespace", kcWith(kcCluster, kcUser, "- name: a\n  context: {cluster: k1, user: u1, namespace: Not_A_Namespace}\n", "a"), "kubeconfig", "invalid namespace"},
		{"too large", strings.Repeat("#", maxKubeconfigBytes+1), "kubeconfig", "larger than"},
	} {
		_, err := fromKubeconfig(tc.kc, "", false)
		asInvalid(t, err, tc.field)
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestSpecChecks(t *testing.T) {
	if (Credentials{ClientCert: "c", ClientKey: "k"}).AuthKind() != AuthClientCert {
		t.Fatal("AuthKind of a certificate")
	}
	big := func(n int) string { return strings.Repeat("a", n+1) }
	asInvalid(t, checkSizes(Spec{Token: big(maxTokenBytes)}, Credentials{}), "token")
	asInvalid(t, checkSizes(Spec{ClientCert: big(maxClientCertBytes)}, Credentials{}), "clientCert")
	asInvalid(t, checkSizes(Spec{ClientKey: big(maxClientKeyBytes)}, Credentials{}), "clientKey")

	_, err := resolve(Spec{Server: "https://a:1", Token: "t", Context: "c1"}, nil)
	asInvalid(t, err, "context")

	cert, key := selfSignedPair(t)
	asInvalid(t, Credentials{Server: "https://a:1", Token: "t", ClientCert: cert, ClientKey: key}.validate(), "token")
	_, otherKey := selfSignedPair(t)
	asInvalid(t, Credentials{Server: "https://a:1", ClientCert: cert, ClientKey: otherKey}.validate(), "clientCert")

	_, err = cleanDisplayName(big(maxDisplayName), "x")
	asInvalid(t, err, "displayName")
	_, err = cleanGroups([]string{"  "})
	asInvalid(t, err, "allowedGroups")
}

// ssar answers SelfSubjectAccessReviews with allow, or fails with err.
func ssar(cs *fake.Clientset, allow func(authv1.ResourceAttributes) (bool, error)) {
	cs.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		ra := a.(k8stesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview).Spec.ResourceAttributes
		ok, err := allow(*ra)
		if err != nil {
			return true, nil, err
		}
		return true, &authv1.SelfSubjectAccessReview{Status: authv1.SubjectAccessReviewStatus{Allowed: ok}}, nil
	})
}

var errServer = apierrors.NewInternalError(errors.New("boom"))

func TestCheckImpersonationBranches(t *testing.T) {
	ctx := context.Background()
	// The reviews fail: one warning per question, and no permission.
	cs := fake.NewSimpleClientset()
	ssar(cs, func(authv1.ResourceAttributes) (bool, error) { return false, errServer })
	can, wide, w := checkImpersonation(ctx, cs, "k9w", "these", nil)
	if can || wide || !strings.Contains(strings.Join(w, "\n"), "cannot check the permission to impersonate the user k9w: the server has a problem (HTTP 500)") {
		t.Fatalf("%v %v %q", can, wide, w)
	}
	// The user and the groups, not the extra.
	cs = fake.NewSimpleClientset()
	ssar(cs, func(a authv1.ResourceAttributes) (bool, error) { return a.Resource != "userextras", nil })
	can, wide, w = checkImpersonation(ctx, cs, "k9w", "these", nil)
	if can || !wide || !strings.Contains(strings.Join(w, "\n"), "these may not impersonate the extra "+kube.UserExtraKey) {
		t.Fatalf("%v %v %q", can, wide, w)
	}
}

func TestErrorClassStatuses(t *testing.T) {
	gr := schema.GroupResource{Resource: "x"}
	if got := errorClass(apierrors.NewNotFound(gr, "y")); !strings.Contains(got, "HTTP 404") {
		t.Errorf("404: %q", got)
	}
	if got := errorClass(apierrors.NewTooManyRequests("slow", 1)); !strings.Contains(got, "HTTP 429") {
		t.Errorf("429: %q", got)
	}
}

func TestTestCredentialsBranches(t *testing.T) {
	ctx := context.Background()
	np := &NetPolicy{AllowLoopback: true}
	res := testCredentials(ctx, Credentials{Server: "https://127.0.0.1:1", CAData: "not a certificate", Token: "t"}, "ua", np, "k9w")
	if res.OK || res.Error != "cannot build a client from these credentials" {
		t.Fatalf("bad CA: %+v", res)
	}
	f := newFakeAPI(t, true)
	res = testCredentials(ctx, Credentials{Server: f.srv.URL, CAData: f.ca(), Token: "t", Insecure: true}, "ua", np, "k9w")
	if !res.OK || !strings.Contains(strings.Join(res.Warnings, "\n"), "the connection is not verified") {
		t.Fatalf("insecure: %+v", res)
	}
	// HTTPS with no CAData and SkipTLS=false warns that system roots are used.
	origNew := newTestClientset
	newTestClientset = func(cfg *rest.Config) (*kubernetes.Clientset, error) {
		cfgCopy := *cfg
		cfgCopy.TLSClientConfig.CAData = []byte(f.ca())
		return kube.NewClientset(&cfgCopy)
	}
	t.Cleanup(func() { newTestClientset = origNew })
	res = testCredentials(ctx, Credentials{Server: f.srv.URL, Token: "t"}, "ua", np, "k9w")
	if !res.OK || !strings.Contains(strings.Join(res.Warnings, "\n"), "system roots") {
		t.Fatalf("no CA warning: %+v", res)
	}

	// DropUser skips an entry that disappeared (e.g. concurrent Reload) or is nil.
	rNoPrimary := New(nil, nil, Options{NoBackgroundChecks: true})
	rNoPrimary.entries["gone"] = nil
	if err := rNoPrimary.DropUser(ctx, "alice"); err != nil {
		t.Fatalf("DropUser with nil entry: %v", err)
	}
	var none TestResult
	none.withMode(nil)
	if none.Mode != "" || none.Ceiling != nil {
		t.Fatalf("withMode(nil): %+v", none)
	}
}

func TestCeilingHelpers(t *testing.T) {
	for l, want := range map[kube.Level]string{kube.LevelFull: RoleAdmin, kube.LevelClusterAdmin: RoleClusterAdmin, kube.LevelEditor: RoleEditor, kube.LevelViewer: RoleViewer, kube.LevelNone: "none"} {
		if got := wideLevelName(l); got != want {
			t.Errorf("wideLevelName(%v) = %q, want %q", l, got, want)
		}
	}
	var nilC *Ceiling
	if nilC.nsLevel("a") != kube.LevelNone {
		t.Error("nil ceiling")
	}
	c := &Ceiling{Known: true, wide: kube.LevelFull, ns: map[string]kube.Level{}}
	if c.nsLevel("made-since") != kube.LevelAdmin {
		t.Error("a namespace not read is capped at admin")
	}
	if roleLevel("unknown", true) != kube.LevelNone {
		t.Error("roleLevel of an unknown role")
	}
	if canOnly(kube.LevelAdmin) != "can administer namespaces, not everything" || canOnly(kube.LevelFull) != "can do everything" {
		t.Error("canOnly")
	}
	if rowExcess(AccessEntry{None: true}, nil) != "" {
		t.Error("a row that gives nothing never exceeds")
	}
	if rowExcess(ent(SubjectGroup, "g", RoleEditor), c) != "" {
		t.Error("a wide row within the ceiling")
	}
}

func TestCapTableBranches(t *testing.T) {
	c := &Ceiling{Known: true, wide: kube.LevelFull, ns: map[string]kube.Level{}}
	table := []AccessEntry{
		ent(SubjectGroup, "g", RoleEditor),
		{Subject: SubjectUser, Name: "nobody", Role: RoleViewer, Namespaces: []string{}, None: true},
		ent(SubjectGroup, AdminGroup, RoleViewer),
	}
	out := capTable(table, c, nil)
	// A user's row that gives nothing stays: it sets the rows of the user's groups aside.
	if len(out) != 3 || out[0].Name != "g" || out[0].Role != RoleEditor || out[1].Name != AdminGroup || out[1].None || out[2].Name != "nobody" || !out[2].None {
		t.Fatalf("%+v", out)
	}
	// The implicit admin row capped away to nothing: one that gives nothing stands in.
	out = capTable(table[:1], &Ceiling{Known: true, wide: kube.LevelNone, ns: map[string]kube.Level{}}, nil)
	if len(out) != 1 || !isAdminRow(out[0]) || !out[0].None {
		t.Fatalf("%+v", out)
	}
	// The implicit row sent as it is passes checkCeiling.
	st := &sharedState{mode: ModeShared, ceiling: &Ceiling{Known: true, wide: kube.LevelNone, ns: map[string]kube.Level{}}}
	if err := checkCeiling(st, nil, []AccessEntry{adminEntry()}); err != nil {
		t.Fatal(err)
	}
}

// rules answers SelfSubjectRulesReviews: per namespace, or err.
func rules(cs *fake.Clientset, fn func(ns string) ([]kube.ResourceRule, error)) {
	cs.PrependReactor("create", "selfsubjectrulesreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		ns := a.(k8stesting.CreateAction).GetObject().(*authv1.SelfSubjectRulesReview).Spec.Namespace
		rs, err := fn(ns)
		if err != nil {
			return true, nil, err
		}
		out := &authv1.SelfSubjectRulesReview{}
		for _, r := range rs {
			out.Status.ResourceRules = append(out.Status.ResourceRules, authv1.ResourceRule{Verbs: r.Verbs, APIGroups: r.APIGroups, Resources: r.Resources, ResourceNames: r.ResourceNames})
		}
		return true, out, nil
	})
}

func isProbe(ns string) bool { return strings.HasPrefix(ns, "k9w-ceiling-probe-") }

func TestReadCeilingFailures(t *testing.T) {
	ctx := context.Background()
	// The access review fails.
	cs := fake.NewSimpleClientset()
	ssar(cs, func(authv1.ResourceAttributes) (bool, error) { return false, errServer })
	if _, err := readCeiling(ctx, cs, "k9w", ""); err == nil {
		t.Fatal("readCeiling: no error")
	}
	// The user and the extra, then the question on groups fails.
	cs = fake.NewSimpleClientset()
	ssar(cs, func(a authv1.ResourceAttributes) (bool, error) {
		if a.Resource == "groups" {
			return false, errServer
		}
		return true, nil
	})
	if ok, err := mayImpersonate(ctx, cs, "k9w"); ok || err == nil {
		t.Fatalf("groups fail: %v %v", ok, err)
	}
	// No group: not allowed, no error.
	cs = fake.NewSimpleClientset()
	ssar(cs, func(a authv1.ResourceAttributes) (bool, error) { return a.Resource != "groups", nil })
	if ok, err := mayImpersonate(ctx, cs, "k9w"); ok || err != nil {
		t.Fatalf("no group: %v %v", ok, err)
	}

	noImp := func(list func(authv1.ResourceAttributes) (bool, error)) *fake.Clientset {
		cs := fake.NewSimpleClientset()
		ssar(cs, func(a authv1.ResourceAttributes) (bool, error) {
			if a.Verb == "list" {
				return list(a)
			}
			return false, nil
		})
		return cs
	}
	yes := func(authv1.ResourceAttributes) (bool, error) { return true, nil }
	for name, tc := range map[string]struct {
		cs   *fake.Clientset
		prep func(cs *fake.Clientset)
		want string
	}{
		"wide rules": {noImp(yes), func(cs *fake.Clientset) {
			rules(cs, func(string) ([]kube.ResourceRule, error) { return nil, errServer })
		}, "cannot read the kubeconfig's rights: the server has a problem"},
		"may list": {noImp(func(authv1.ResourceAttributes) (bool, error) { return false, errServer }), nil, "cannot read the kubeconfig's rights: the server has a problem"},
		"list": {noImp(yes), func(cs *fake.Clientset) {
			cs.PrependReactor("list", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, errServer })
		}, "cannot list the namespaces"},
		"a namespace": {noImp(yes), func(cs *fake.Clientset) {
			cs.PrependReactor("list", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, &corev1.NamespaceList{Items: []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}}}, nil
			})
			rules(cs, func(ns string) ([]kube.ResourceRule, error) {
				if isProbe(ns) {
					return nil, nil
				}
				return nil, errServer
			})
		}, "cannot read the kubeconfig's rights in team-a"},
	} {
		if tc.prep != nil {
			tc.prep(tc.cs)
		}
		if _, err := readCeiling(ctx, tc.cs, "k9w", ""); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestComputeCeilingPagesAndCaps(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewSimpleClientset()
	ssar(cs, func(authv1.ResourceAttributes) (bool, error) { return true, nil })
	cs.PrependReactor("create", "selfsubjectreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &authnv1.SelfSubjectReview{Status: authnv1.SelfSubjectReviewStatus{UserInfo: authnv1.UserInfo{Username: "root"}}}, nil
	})
	// Rules of a cluster admin on the whole cluster: every namespace is admin, none is reviewed.
	reviewed := 0
	var mu sync.Mutex
	rules(cs, func(ns string) ([]kube.ResourceRule, error) {
		if !isProbe(ns) {
			mu.Lock()
			reviewed++
			mu.Unlock()
		}
		return kube.RoleRules(kube.LevelFull), nil
	})
	// Two pages, more names than the cap.
	pages := 0
	cs.PrependReactor("list", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
		pages++
		l := &corev1.NamespaceList{}
		for i := range maxCeilingNamespaces/2 + 1 {
			l.Items = append(l.Items, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("ns-%d-%04d", pages, i)}})
		}
		if pages == 1 {
			l.Continue = "next"
		}
		return true, l, nil
	})
	c, err := computeCeiling(ctx, cs, "")
	if err != nil {
		t.Fatal(err)
	}
	if pages != 2 || len(c.Namespaces) != maxCeilingNamespaces || reviewed != 0 || !c.Listed || c.Identity != "root" || c.Wide != RoleAdmin {
		t.Fatalf("pages %d, %d namespaces, %d reviewed, %+v", pages, len(c.Namespaces), reviewed, c)
	}
	for _, n := range c.Namespaces[:3] {
		if n.Max != RoleAdmin {
			t.Fatalf("%+v", n)
		}
	}
}

func TestSharedManifestBranches(t *testing.T) {
	unknown := sharedManifest("x", &sharedState{mode: ModeShared, ceiling: &Ceiling{Error: "cannot\nread"}}, nil)
	if !strings.Contains(unknown, "could not be read: cannot read.\n# Until they are, nobody has access") {
		t.Fatalf("%s", unknown)
	}
	none := sharedManifest("x", &sharedState{mode: ModeShared}, nil)
	if !strings.Contains(none, "could not be read.\n") {
		t.Fatalf("%s", none)
	}
	c := &Ceiling{Known: true, Wide: RoleViewer, wide: kube.LevelViewer, Identity: "alice",
		ns:         map[string]kube.Level{"team-a": kube.LevelViewer, "team-b": kube.LevelEditor},
		Namespaces: []NamespaceCeiling{{Name: "team-a", Max: RoleViewer}, {Name: "team-b", Max: RoleEditor}}}
	full := &Ceiling{Known: true, Wide: RoleAdmin, wide: kube.LevelFull, ns: map[string]kube.Level{}}
	ok := sharedManifest("x", &sharedState{mode: ModeShared, ceiling: full}, []AccessEntry{ent(SubjectGroup, "g", RoleViewer)})
	if !strings.Contains(ok, "only its context's namespace is used") || !strings.Contains(ok, "No row needs more now.") || strings.Contains(ok, "kind: RoleBinding") {
		t.Fatalf("%s", ok)
	}
	table := []AccessEntry{
		ent(SubjectGroup, "g", RoleEditor),
		ent(SubjectUser, "u", RoleEditor),
		ent(SubjectUser, "boss", RoleClusterAdmin),
		ent(SubjectUser, "ed", RoleEditor, "team-a", "team-b"),
	}
	m := sharedManifest("x", &sharedState{mode: ModeShared, ceiling: c}, table)
	for _, want := range []string{
		"boss: k9w cluster admin:",
		"name: k9w-shared-admin\n",
		"name: k9w-shared-k9w-cluster-read\n",
		"name: " + EditRoleName + "\n",
		"kind: RoleBinding\nmetadata:\n  name: k9w-shared-view\n  namespace: team-a\n",
		"kind: User\n    name: \"alice\"\n",
	} {
		if !strings.Contains(m, want) {
			t.Errorf("missing %q in\n%s", want, m)
		}
	}
	// One binding per role and place, however many rows need it; none in team-b, where editor is backed.
	if n := strings.Count(m, "kind: ClusterRoleBinding\nmetadata:\n  name: k9w-shared-view\n"); n != 1 {
		t.Errorf("%d cluster bindings of view", n)
	}
	if strings.Contains(m, "namespace: team-b") {
		t.Errorf("a binding in team-b:\n%s", m)
	}
	// Without the kubeconfig's name: a placeholder.
	c.Identity = ""
	m = sharedManifest("x", &sharedState{mode: ModeShared, ceiling: c}, table)
	if !strings.Contains(m, "replace KUBECONFIG-USER below") || !strings.Contains(m, "name: KUBECONFIG-USER\n") {
		t.Fatalf("%s", m)
	}
}

func TestChangedRowsAndSorting(t *testing.T) {
	prev := []AccessEntry{ent(SubjectUser, "bob", RoleEditor, "b", "a")}
	next := []AccessEntry{
		{Subject: SubjectUser, Name: " bob ", Role: RoleEditor, Namespaces: []string{" a", "b", "a"}},
		ent(SubjectUser, "bob", RoleAdmin, "a"),
	}
	got := ChangedRows(prev, next)
	if len(got) != 1 || got[0].Role != RoleAdmin {
		t.Fatalf("%+v", got)
	}
	// Rows that differ only in None: the one that gives nothing first.
	t1 := []AccessEntry{{Subject: SubjectUser, Name: "a", Role: RoleViewer}, {Subject: SubjectUser, Name: "a", Role: RoleViewer, None: true}}
	sortAccess(t1)
	if !t1[0].None {
		t.Fatalf("%+v", t1)
	}
	if c := cloneAccess([]AccessEntry{{Name: "a"}}); c[0].Namespaces == nil {
		t.Fatal("cloneAccess left nil namespaces")
	}
}
