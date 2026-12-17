package clusters

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/store"
)

func boolPtr(b bool) *bool { return &b }

func TestClusterDebugStoreAndMigration(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	key := make([]byte, store.KeySize)
	st, err := NewStore(b, key, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Pre-populate one stored remote cluster "staging".
	if err := st.Create(ctx, Stored{
		ID: "staging", DisplayName: "Staging",
		Creds: Credentials{Server: "https://staging.example:6443", Token: "tok"},
	}); err != nil {
		t.Fatal(err)
	}

	reg := New(nil, st, Options{
		Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true} },
		ReadMode: func(context.Context, Credentials) (*sharedState, error) {
			return &sharedState{mode: ModeImpersonation}, nil
		},
	})
	reg.SetDebugDefaults(config.Debug{
		NodeEnabled:   false,
		NodeNamespace: config.DefaultDebugNodeNamespace,
		Clusters: map[string]config.ClusterDebugDefaults{
			"pinned": {Enabled: boolPtr(true), Node: &config.ClusterDebugNodeDefaults{Enabled: boolPtr(true), Namespace: "pinned-ns"}},
		},
	}, false)
	if err := reg.Load(ctx); err != nil {
		t.Fatal(err)
	}

	// Before migration: the primary cluster's pod debug follows the global
	// switch (on), staging (an added cluster) is off; node debug off, "default" ns.
	if d := reg.DebugOf(DefaultID); !d.Enabled || d.NodeEnabled || d.NodeNamespace != "default" {
		t.Fatalf("before migration primary = %+v", d)
	}
	if d := reg.DebugOf("staging"); d.Enabled || d.NodeEnabled || d.NodeNamespace != "default" {
		t.Fatalf("before migration staging = %+v", d)
	}

	// First-start migration seeds every existing cluster (default + staging) from legacy global values.
	n, err := reg.MigrateDebug(ctx, DebugSeed{
		HasLegacyKeys: true,
		FeatureDebug:  true,
		NodeEnabled:   true,
		NodeNamespace: "ops",
	})
	if err != nil || n != 2 {
		t.Fatalf("MigrateDebug = (%d, %v), want (2, nil)", n, err)
	}
	for _, id := range []string{DefaultID, "staging"} {
		ds, err := reg.DebugState(id)
		if err != nil {
			t.Fatalf("DebugState(%s): %v", id, err)
		}
		if !ds.Enabled || !ds.NodeEnabled || ds.NodeNamespace != "ops" || ds.Source != "web" {
			t.Fatalf("migrated %s = %+v", id, ds)
		}
	}

	// Admin changes staging; a second MigrateDebug must NOT overwrite it.
	var mu sync.Mutex
	var events []string
	reg.OnDebugChange(func(id string, old, now DebugConfig) {
		mu.Lock()
		events = append(events, id)
		mu.Unlock()
	})
	if _, err := reg.SetDebug(ctx, "staging", DebugConfig{Enabled: true, NodeEnabled: false, NodeNamespace: "dbg"}, "alice"); err != nil {
		t.Fatal(err)
	}
	n2, err := reg.MigrateDebug(ctx, DebugSeed{HasLegacyKeys: true, FeatureDebug: true, NodeEnabled: true, NodeNamespace: "ops"})
	if err != nil || n2 != 0 {
		t.Fatalf("second MigrateDebug = (%d, %v), want (0, nil)", n2, err)
	}
	if d := reg.DebugOf("staging"); !d.Enabled || d.NodeEnabled || d.NodeNamespace != "dbg" {
		t.Fatalf("second migration clobbered staging: %+v", d)
	}

	// Tampering / copying debug.default to debug.staging in the store fails AAD check and falls back to defaults.
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	snap.Data[debugPrefix+"staging"] = snap.Data[debugPrefix+DefaultID]
	if err := b.Save(ctx, snap, snap.Data); err != nil {
		t.Fatal(err)
	}
	if err := reg.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if d := reg.DebugOf("staging"); d.Enabled || d.NodeEnabled || d.NodeNamespace != "default" {
		t.Fatalf("tampered debug.staging should fail closed, got %+v", d)
	}

	// Deleting a cluster deletes its debug.<id> key so a new cluster added with that id starts at defaults.
	if _, err := reg.SetDebug(ctx, "staging", DebugConfig{Enabled: true, NodeEnabled: true, NodeNamespace: "ops"}, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, "staging"); err != nil {
		t.Fatal(err)
	}
	snap2, _ := b.Load(ctx)
	if _, ok := snap2.Data[debugPrefix+"staging"]; ok {
		t.Fatal("Delete did not clean up debug.staging")
	}

	// OnDebugChange fires asynchronously; verify our SetDebug triggered it.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := len(events)
		mu.Unlock()
		if got > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 {
		t.Fatal("OnDebugChange was not invoked")
	}
}

func TestClusterDebugTestChecks(t *testing.T) {
	ctx := context.Background()
	reg := New(nil, nil, Options{})
	pol := protect.New([]string{"k9w-system"})

	newEditorFake := func(allow bool) func(string) (kubernetes.Interface, error) {
		return func(string) (kubernetes.Interface, error) {
			cs := fake.NewClientset()
			cs.PrependReactor("create", "selfsubjectaccessreviews", func(action ktesting.Action) (bool, runtime.Object, error) {
				ca := action.(ktesting.CreateAction)
				sar := ca.GetObject().(*authv1.SelfSubjectAccessReview).DeepCopy()
				sar.Status.Allowed = allow
				return true, sar, nil
			})
			return cs, nil
		}
	}

	checkByID := func(res DebugTestResult, id string) DebugTestCheck {
		t.Helper()
		for _, c := range res.Checks {
			if c.ID == id {
				return c
			}
		}
		t.Fatalf("missing check %q in %+v", id, res.Checks)
		return DebugTestCheck{}
	}

	t.Run("all checks pass with privileged or unlabeled namespace and editor RBAC", func(t *testing.T) {
		cs := fake.NewClientset(
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ops", Labels: map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}}},
		)
		res, err := reg.TestDebug(ctx, DebugTestOptions{
			Cluster:         DefaultID,
			NodeNamespace:   "ops",
			Caller:          kube.Identity{Username: "admin", Groups: []string{"k9w:admin"}},
			SuperAdmin:      true,
			Protect:         pol,
			CallerClientset: cs,
			EditorClientset: newEditorFake(true),
		})
		if err != nil {
			t.Fatal(err)
		}
		if !res.OK || len(res.Checks) != 4 {
			t.Fatalf("res = %+v, want OK with 4 checks", res)
		}
		// Must be strictly read-only on namespaces (only GET).
		for _, a := range cs.Actions() {
			if a.GetVerb() != "get" {
				t.Fatalf("unexpected non-read action: %s %s", a.GetVerb(), a.GetResource().Resource)
			}
		}
	})

	t.Run("PSA baseline and restricted refuse with fix command", func(t *testing.T) {
		for _, level := range []string{"baseline", "restricted"} {
			cs := fake.NewClientset(
				&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "locked", Labels: map[string]string{"pod-security.kubernetes.io/enforce": level}}},
			)
			res, err := reg.TestDebug(ctx, DebugTestOptions{
				Cluster:         DefaultID,
				NodeNamespace:   "locked",
				Caller:          kube.Identity{Username: "admin", Groups: []string{"k9w:admin"}},
				SuperAdmin:      true,
				Protect:         pol,
				CallerClientset: cs,
				EditorClientset: newEditorFake(true),
			})
			if err != nil {
				t.Fatal(err)
			}
			if res.OK {
				t.Fatalf("level=%s: expected OK=false", level)
			}
			psa := checkByID(res, "pod_security")
			if psa.Status != "fail" || !strings.Contains(psa.Message, level) || !strings.Contains(psa.Snippet, "kubectl label namespace locked pod-security.kubernetes.io/enforce=privileged") {
				t.Fatalf("level=%s psa = %+v", level, psa)
			}
		}
	})

	t.Run("missing namespace and missing editor RBAC show fixes and snippet", func(t *testing.T) {
		cs := fake.NewClientset()
		res, err := reg.TestDebug(ctx, DebugTestOptions{
			Cluster:         DefaultID,
			NodeNamespace:   "missing-ns",
			Caller:          kube.Identity{Username: "admin", Groups: []string{"k9w:admin"}},
			SuperAdmin:      true,
			Protect:         pol,
			CallerClientset: cs,
			EditorClientset: newEditorFake(false),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.OK {
			t.Fatal("expected OK=false")
		}
		ex := checkByID(res, "namespace_exists")
		if ex.Status != "fail" || !strings.Contains(ex.Snippet, "kubectl create namespace missing-ns") {
			t.Fatalf("exists = %+v", ex)
		}
		rbac := checkByID(res, "editor_rbac")
		if rbac.Status != "fail" || !strings.Contains(rbac.Fix, "RBAC YAML") || !strings.Contains(rbac.Snippet, "pods/ephemeralcontainers") {
			t.Fatalf("rbac = %+v", rbac)
		}
	})

	t.Run("protected namespace fails and cluster-admin does not probe Kubernetes", func(t *testing.T) {
		cs := fake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "k9w-system"}})
		res, err := reg.TestDebug(ctx, DebugTestOptions{
			Cluster:         DefaultID,
			NodeNamespace:   "k9w-system",
			Caller:          kube.Identity{Username: "cadmin", Groups: []string{kube.ClusterAdminGroup}, Member: []string{}},
			SuperAdmin:      false,
			Protect:         pol,
			CallerClientset: cs,
			EditorClientset: newEditorFake(true),
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.OK {
			t.Fatal("expected OK=false")
		}
		prot := checkByID(res, "namespace_protected")
		if prot.Status != "fail" {
			t.Fatalf("protected = %+v", prot)
		}
		if len(cs.Actions()) != 0 {
			t.Fatalf("cluster-admin probed protected namespace in K8s: %v", cs.Actions())
		}
	})
}

func TestResetDebugAndMatchingDeploymentClearsOverride(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	reg, _ := newRegistry(t, b, Options{})
	reg.SetDebugDefaults(config.Debug{
		Clusters: map[string]config.ClusterDebugDefaults{
			DefaultID: {Enabled: boolPtr(true), Node: &config.ClusterDebugNodeDefaults{Enabled: boolPtr(false), Namespace: "ops-dbg"}},
		},
	}, false)
	if err := reg.Load(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. Saving a non-default value stores debug.default (source=web).
	st, err := reg.SetDebug(ctx, DefaultID, DebugConfig{Enabled: true, NodeEnabled: true, NodeNamespace: "custom-dbg"}, "admin")
	if err != nil || st.Source != "web" || !st.NodeEnabled || st.NodeNamespace != "custom-dbg" {
		t.Fatalf("SetDebug override = %+v err=%v", st, err)
	}

	// 2. Saving values matching the deployment default deletes debug.default (source=deployment).
	st2, err := reg.SetDebug(ctx, DefaultID, DebugConfig{Enabled: true, NodeEnabled: false, NodeNamespace: "ops-dbg"}, "admin")
	if err != nil || st2.Source != "deployment" {
		t.Fatalf("SetDebug matching deployment = %+v err=%v", st2, err)
	}
	snap, _ := b.Load(ctx)
	if _, exists := snap.Data[debugPrefix+DefaultID]; exists {
		t.Fatal("debug.default should have been deleted when matching deployment default")
	}

	// 3. Explicit ResetDebug deletes an active override and returns to deployment defaults.
	if _, err := reg.SetDebug(ctx, DefaultID, DebugConfig{Enabled: false, NodeEnabled: false, NodeNamespace: "default"}, "admin"); err != nil {
		t.Fatal(err)
	}
	st3, err := reg.ResetDebug(ctx, DefaultID)
	if err != nil || st3.Source != "deployment" || !st3.Enabled || st3.NodeNamespace != "ops-dbg" {
		t.Fatalf("ResetDebug = %+v err=%v", st3, err)
	}
}

// A console save stores only the fields that differ from the deployment: the
// fields the deployment sets keep following it after a helm upgrade.
func TestSetDebugStoresOnlyConsoleFields(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	reg, _ := newRegistry(t, b, Options{})
	reg.SetDebugDefaults(config.Debug{
		Clusters: map[string]config.ClusterDebugDefaults{DefaultID: {Enabled: boolPtr(true)}},
	}, false)
	if err := reg.Load(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := reg.DebugState(DefaultID)
	if err != nil || !slices.Equal(st.HelmFields, []string{config.DebugFieldEnabled}) {
		t.Fatalf("HelmFields = %v err=%v", st.HelmFields, err)
	}
	st, err = reg.SetDebug(ctx, DefaultID, DebugConfig{Enabled: true, NodeEnabled: true, NodeNamespace: "ops"}, "admin")
	if err != nil || st.Source != "web" || !slices.Equal(st.Fields, []string{config.DebugFieldNodeEnabled, config.DebugFieldNodeNamespace}) {
		t.Fatalf("SetDebug = %+v err=%v", st, err)
	}
	// helm upgrade --set debug.clusters.default.enabled=false: the console fields stay.
	reg.SetDebugDefaults(config.Debug{
		Clusters: map[string]config.ClusterDebugDefaults{DefaultID: {Enabled: boolPtr(false)}},
	}, false)
	st, _ = reg.DebugState(DefaultID)
	if st.Enabled || !st.NodeEnabled || st.NodeNamespace != "ops" {
		t.Fatalf("after the Helm change = %+v, want enabled from Helm and node fields from the console", st)
	}
}
