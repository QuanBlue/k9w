package clusters

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	ktesting "k8s.io/client-go/testing"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func debugRegistry(t *testing.T) (*Registry, *scriptBE) {
	t.Helper()
	be := &scriptBE{Backend: store.NewMemoryBackend()}
	// No health check in the background: the tests swap the factory it reads.
	r := storeRegistry(t, be, Options{NoBackgroundChecks: true})
	mustAdd(t, r, remoteSpec(t, "staging"))
	return r, be
}

func TestDebugSettingsRefusals(t *testing.T) {
	ctx := context.Background()
	noStore := New(nil, nil, Options{})
	noStore.setDebugs(store.Snapshot{}, true)
	if _, err := noStore.SetDebug(ctx, DefaultID, DebugConfig{}, "ann"); !errors.Is(err, ErrNoStore) {
		t.Errorf("set: %v", err)
	}
	if _, err := noStore.ResetDebug(ctx, DefaultID); !errors.Is(err, ErrNoStore) {
		t.Errorf("reset: %v", err)
	}
	if n, err := noStore.MigrateDebug(ctx, DebugSeed{HasLegacyKeys: true}); n != 0 || err != nil {
		t.Errorf("migrate: %d %v", n, err)
	}

	r, be := debugRegistry(t)
	if d := r.DebugOf("nope"); d.Enabled || d.NodeEnabled || d.NodeNamespace != config.DefaultDebugNodeNamespace {
		t.Errorf("unknown cluster: %+v", d)
	}
	if _, err := r.DebugState("nope"); !errors.Is(err, ErrUnknown) {
		t.Errorf("state: %v", err)
	}
	if _, err := r.SetDebug(ctx, DefaultID, DebugConfig{NodeNamespace: "Bad Name"}, "ann"); err == nil || !strings.Contains(err.Error(), "nodeNamespace") {
		t.Errorf("bad namespace: %v", err)
	}
	if _, err := r.SetDebug(ctx, "nope", DebugConfig{}, "ann"); !errors.Is(err, ErrUnknown) {
		t.Errorf("set unknown: %v", err)
	}
	if _, err := r.ResetDebug(ctx, "nope"); !errors.Is(err, ErrUnknown) {
		t.Errorf("reset unknown: %v", err)
	}
	if _, err := r.TestDebug(ctx, DebugTestOptions{Cluster: "nope"}); !errors.Is(err, ErrUnknown) {
		t.Errorf("test unknown: %v", err)
	}
	if _, err := r.TestDebug(ctx, DebugTestOptions{NodeNamespace: "Bad Name"}); err == nil || !strings.Contains(err.Error(), "nodeNamespace") {
		t.Errorf("test bad namespace: %v", err)
	}

	// An unreadable store changes nothing.
	be.set(func(b *scriptBE) { b.loadErr = failing(errTest) })
	if _, err := r.SetDebug(ctx, "staging", DebugConfig{Enabled: true}, "ann"); !errors.Is(err, errTest) {
		t.Errorf("set on a dead store: %v", err)
	}
	if _, err := r.ResetDebug(ctx, "staging"); !errors.Is(err, errTest) {
		t.Errorf("reset on a dead store: %v", err)
	}
	if _, err := r.MigrateDebug(ctx, DebugSeed{HasLegacyKeys: true}); !errors.Is(err, errTest) {
		t.Errorf("migrate on a dead store: %v", err)
	}
	be.set(func(b *scriptBE) { b.loadErr, b.saveErr = nil, failing(errTest) })
	// Saving an override and clearing one both report the failed write.
	if _, err := r.SetDebug(ctx, "staging", DebugConfig{Enabled: true}, "ann"); !errors.Is(err, errTest) {
		t.Errorf("save: %v", err)
	}
	if _, err := r.SetDebug(ctx, "staging", DebugConfig{}, "ann"); !errors.Is(err, errTest) {
		t.Errorf("clear: %v", err)
	}
	if _, err := r.ResetDebug(ctx, "staging"); !errors.Is(err, errTest) {
		t.Errorf("reset save: %v", err)
	}
	if d := r.DebugOf("staging"); d.Enabled {
		t.Errorf("a failed write took effect: %+v", d)
	}
}

func TestDebugRecordsThatCannotBeSealed(t *testing.T) {
	ctx := context.Background()
	r := storeRegistry(t, store.NewMemoryBackend(), Options{Now: func() time.Time { return year10000 }})
	if _, err := r.SetDebug(ctx, DefaultID, DebugConfig{NodeEnabled: true}, "ann"); err == nil {
		t.Error("saved a record with a time JSON cannot hold")
	}
	if n, err := r.MigrateDebug(ctx, DebugSeed{HasLegacyKeys: true, FeatureDebug: true}); err == nil || n != 0 {
		t.Errorf("migrate: %d %v", n, err)
	}
}

func TestDebugMigrationSkipsWhatIsSetAlready(t *testing.T) {
	ctx := context.Background()
	r, _ := debugRegistry(t)
	mustAdd(t, r, remoteSpec(t, "pinned"))
	on := true
	r.SetDebugDefaults(config.Debug{Clusters: map[string]config.ClusterDebugDefaults{"pinned": {Enabled: &on}}}, false)
	if _, err := r.SetDebug(ctx, "staging", DebugConfig{NodeEnabled: true, NodeNamespace: "mine"}, "ann"); err != nil {
		t.Fatal(err)
	}
	n, err := r.MigrateDebug(ctx, DebugSeed{HasLegacyKeys: true, FeatureDebug: true, NodeNamespace: "Bad Name"})
	if err != nil || n != 1 {
		t.Fatalf("seeded %d %v, want the primary only", n, err)
	}
	if d := r.DebugOf(DefaultID); !d.Enabled || d.NodeNamespace != config.DefaultDebugNodeNamespace {
		t.Errorf("primary %+v", d)
	}
	if d := r.DebugOf("staging"); !d.NodeEnabled || d.NodeNamespace != "mine" {
		t.Errorf("staging was overwritten: %+v", d)
	}
}

func TestDebugRecordWithoutANamespace(t *testing.T) {
	r, _ := debugRegistry(t)
	r.lookup("staging").debug.Store(&DebugConfig{Enabled: true})
	if d := r.DebugOf("staging"); !d.Enabled || d.NodeNamespace != config.DefaultDebugNodeNamespace {
		t.Fatalf("%+v", d)
	}
}

// reviewFake answers the access reviews of the debug test.
func reviewFake(allowed bool, fail error, objs ...runtime.Object) *fake.Clientset {
	cs := fake.NewClientset(objs...)
	cs.PrependReactor("create", "selfsubjectaccessreviews", func(a ktesting.Action) (bool, runtime.Object, error) {
		o := a.(ktesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview).DeepCopy()
		o.Status.Allowed = allowed
		return true, o, fail
	})
	cs.PrependReactor("create", "subjectaccessreviews", func(a ktesting.Action) (bool, runtime.Object, error) {
		o := a.(ktesting.CreateAction).GetObject().(*authv1.SubjectAccessReview).DeepCopy()
		o.Status.Allowed = allowed
		return true, o, fail
	})
	return cs
}

func checkOf(t *testing.T, res DebugTestResult, id string) DebugTestCheck {
	t.Helper()
	for _, c := range res.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %s in %+v", id, res.Checks)
	return DebugTestCheck{}
}

func TestDebugTestNamespaceReadFailures(t *testing.T) {
	r, _ := debugRegistry(t)
	gr := schema.GroupResource{Resource: "namespaces"}
	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"forbidden": {apierrors.NewForbidden(gr, "x", errors.New("no")), "forbidden by Kubernetes RBAC"},
		"other":     {errors.New("boom"), "Cannot read namespace: "},
	} {
		cs := fake.NewClientset()
		cs.PrependReactor("get", "namespaces", func(ktesting.Action) (bool, runtime.Object, error) { return true, nil, tt.err })
		res, err := r.TestDebug(context.Background(), DebugTestOptions{
			Caller: kube.Identity{Username: "ann"}, SuperAdmin: true, CallerClientset: cs,
			EditorClientset: func(string) (kubernetes.Interface, error) { return reviewFake(true, nil), nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		if c := checkOf(t, res, "namespace_exists"); res.OK || c.Status != "fail" || !strings.Contains(c.Message, tt.want) {
			t.Errorf("%s: %+v", name, c)
		}
	}
}

func TestDebugTestEditorReviewOutcomes(t *testing.T) {
	r, _ := debugRegistry(t)
	gr := schema.GroupResource{Resource: "groups"}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}}
	noGroup := errors.New("group not allowed")
	for name, tt := range map[string]struct {
		editor kubernetes.Interface
		edErr  error
		caller *fake.Clientset
		status string
		want   string
	}{
		"impersonation refused":     {editor: reviewFake(false, apierrors.NewForbidden(gr, "g", errors.New("no"))), caller: reviewFake(true, nil, ns), status: "fail", want: "Cannot impersonate editor group k9w:editor"},
		"review broken":             {editor: reviewFake(false, errors.New("boom")), caller: reviewFake(true, nil, ns), status: "fail", want: "Cannot check editor"},
		"asked as caller, allowed":  {edErr: noGroup, caller: reviewFake(true, nil, ns), status: "ok", want: "can update"},
		"asked as caller, refused":  {edErr: noGroup, caller: reviewFake(false, nil, ns), status: "fail", want: "cannot update"},
		"asked as caller, it fails": {edErr: noGroup, caller: reviewFake(false, errors.New("boom"), ns), status: "warn", want: "group not allowed"},
	} {
		res, err := r.TestDebug(context.Background(), DebugTestOptions{
			Cluster: "staging", Caller: kube.Identity{Username: "ann"}, SuperAdmin: true, CallerClientset: tt.caller,
			EditorClientset: func(string) (kubernetes.Interface, error) { return tt.editor, tt.edErr },
		})
		if err != nil {
			t.Fatal(err)
		}
		if c := checkOf(t, res, "editor_rbac"); c.Status != tt.status || !strings.Contains(c.Message, tt.want) {
			t.Errorf("%s: %+v", name, c)
		}
	}
}

// With no editor on every namespace, the check asks about a namespace an
// editor may use.
func TestDebugTestUsesAnEditorsNamespace(t *testing.T) {
	r, _ := debugRegistry(t)
	e := r.lookup("staging")
	row := func(ns ...string) {
		e.acc.Store(&accessState{entries: []AccessEntry{{Subject: "group", Name: "devs", Role: RoleEditor, Namespaces: ns}}, applied: AppliedBaseline})
	}
	row("team-a", "team-b")
	if g, ns := r.editorGroupForCheck(e, "team-b"); g != kube.NSGroup("team-b", RoleEditor) || ns != "team-b" {
		t.Errorf("requested namespace: %s %s", g, ns)
	}
	if g, ns := r.editorGroupForCheck(e, "other"); g != kube.NSGroup("team-a", RoleEditor) || ns != "team-a" {
		t.Errorf("first namespace: %s %s", g, ns)
	}
	e.acc.Store(&accessState{applied: AppliedBaseline})
	if g, ns := r.editorGroupForCheck(e, "other"); g != "k9w:editor" || ns != "other" {
		t.Errorf("no editor row: %s %s", g, ns)
	}
}

// Without a given client the test builds one from the cluster's factory, and
// says so when it cannot.
func TestDebugTestBuildsItsOwnClient(t *testing.T) {
	r, _ := debugRegistry(t)
	e := r.lookup("staging")
	ctx := context.Background()
	run := func(id kube.Identity) DebugTestResult {
		t.Helper()
		res, err := r.TestDebug(ctx, DebugTestOptions{Cluster: "staging", Caller: id, SuperAdmin: true})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	real := e.factory
	// A dev caller reads with the cluster's own credentials.
	if c := checkOf(t, run(kube.Identity{Username: "dev", Dev: true}), "editor_rbac"); c.Status == "" {
		t.Errorf("dev: %+v", c)
	}
	// A factory that does not impersonate falls back to its own identity.
	dev := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	e.factory = dev
	if c := checkOf(t, run(kube.Identity{Username: "ann", Groups: []string{"k9w:admin"}}), "namespace_exists"); strings.Contains(c.Message, "Cannot build") {
		t.Errorf("fallback: %+v", c)
	}
	// Credentials no client can be built from.
	bad, err := kube.NewImpersonatingFactory(&rest.Config{Host: "https://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("junk")}}, "x", kube.DefaultGroups, 0)
	if err != nil {
		t.Skipf("factory refuses the credentials itself: %v", err)
	}
	e.factory = bad
	res := run(kube.Identity{Username: "dev", Dev: true})
	for _, id := range []string{"namespace_exists", "editor_rbac"} {
		if c := checkOf(t, res, id); c.Status != "fail" || !strings.Contains(c.Message, "Cannot build cluster client") {
			t.Errorf("%s: %+v", id, c)
		}
	}
	e.factory = nil
	for _, id := range []kube.Identity{{Username: "dev", Dev: true}, {Username: "ann"}} {
		res = run(id)
		if c := checkOf(t, res, "namespace_exists"); c.Status != "fail" || !strings.Contains(c.Message, "cluster client unavailable") {
			t.Errorf("no factory: %+v", c)
		}
		if c := checkOf(t, res, "editor_rbac"); c.Status == "ok" {
			t.Errorf("no factory: %+v", c)
		}
	}
	e.factory = real
}

// In shared mode the kubeconfig's own identity is what a debug container is
// added with, so it is the one asked.
func TestDebugTestOfASharedIdentityCluster(t *testing.T) {
	r, _ := debugRegistry(t)
	r.lookup("staging").shared.Store(&sharedState{mode: ModeShared})
	for name, tt := range map[string]struct {
		cs     *fake.Clientset
		status string
		want   string
	}{
		"allowed": {reviewFake(true, nil), "ok", "can update"},
		"refused": {reviewFake(false, nil), "fail", "lacks pods/ephemeralcontainers"},
		"broken":  {reviewFake(false, errors.New("boom")), "fail", "Cannot check"},
	} {
		res, err := r.TestDebug(context.Background(), DebugTestOptions{Cluster: "staging", Caller: kube.Identity{Username: "ann"}, SuperAdmin: true, CallerClientset: tt.cs})
		if err != nil {
			t.Fatal(err)
		}
		if c := checkOf(t, res, "editor_rbac"); c.Status != tt.status || !strings.Contains(c.Message, tt.want) {
			t.Errorf("%s: %+v", name, c)
		}
	}
}
