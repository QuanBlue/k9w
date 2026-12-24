package clusters

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestAccessCheckSkipsRowsWithoutAUsableNamespaceRole(t *testing.T) {
	var none *entry
	none.invalidateAccessCheck() // a cluster that is gone has nothing to forget
	row := func(role string, ns ...string) AccessEntry {
		return AccessEntry{Subject: SubjectUser, Name: "u" + role, Role: role, Namespaces: ns}
	}
	pairs, key := nsRolePairs([]AccessEntry{
		row(RoleViewer, "b", "Bad Name", "a"),
		row(RoleEditor, "a"),
		row(kube.ClusterAdminGroup, "a"),
	})
	if key != "a:editor,a:viewer,b:viewer" || len(pairs) != 3 {
		t.Fatalf("%q %v", key, pairs)
	}
}

func TestAccessCheckErrorMessages(t *testing.T) {
	status := func(code int) error { return &kube.StatusError{Code: code} }
	for _, tt := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{context.DeadlineExceeded, "API server timed out"},
		{context.Canceled, "request cancelled"},
		{status(http.StatusForbidden), "API server refused the check (HTTP 403)"},
		{status(http.StatusTooManyRequests), "API server asked to slow down (HTTP 429)"},
		{status(http.StatusInternalServerError), "API server error (HTTP 500)"},
		{status(http.StatusConflict), "API server error (HTTP 409)"},
		{errors.New("dial"), "API server unreachable"},
	} {
		if got := accessCheckErrorMessage(tt.err); got != tt.want {
			t.Errorf("%v: %q, want %q", tt.err, got, tt.want)
		}
	}
}

// withPairs gives the primary cluster of a test registry n namespace viewers.
func withPairs(t *testing.T, r *Registry, n int) {
	t.Helper()
	var table []AccessEntry
	for i := range n {
		table = append(table, AccessEntry{Subject: SubjectUser, Name: "u", Role: RoleViewer, Namespaces: []string{"team-" + string(rune('a'+i%26)) + string(rune('a'+i/26))}})
		table[i].Name = table[i].Namespaces[0]
	}
	r.primary.acc.Store(&accessState{entries: table, applied: AppliedBaseline})
}

func TestAccessCheckWithoutAnythingToAsk(t *testing.T) {
	r := newCheckTestRegistry(t, func(w http.ResponseWriter, _ *http.Request) { t.Error("asked the API server") }, nil)
	res, err := r.CheckAccess(context.Background(), DefaultID, "ann", false)
	if err != nil || res.Mode != ModeImpersonation || res.Items == nil || len(res.Items) != 0 {
		t.Fatalf("no namespace rows: %+v %v", res, err)
	}
	f := r.primary.factory
	r.primary.factory = nil
	if res, err := r.CheckAccess(context.Background(), DefaultID, "ann", false); err != nil || res.Mode != "" || len(res.Items) != 0 {
		t.Fatalf("no factory: %+v %v", res, err)
	}
	r.primary.factory = f
}

// A check that runs out of time or is abandoned answers unknown for every
// pair, within the defaults when the limits are unset, and is not cached once
// the caller has left.
func TestAccessCheckAbandonedAndUnsetLimits(t *testing.T) {
	origItem, origTotal, origConc := AccessCheckItemTimeout, AccessCheckTotalTimeout, AccessCheckConcurrency
	t.Cleanup(func() {
		AccessCheckItemTimeout, AccessCheckTotalTimeout, AccessCheckConcurrency = origItem, origTotal, origConc
	})
	AccessCheckItemTimeout, AccessCheckTotalTimeout, AccessCheckConcurrency = 0, 0, 0

	ctx, cancel := context.WithCancel(context.Background())
	var asked atomic.Int32
	r := newCheckTestRegistry(t, func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		cancel() // the caller leaves while the first pair is being checked
		w.WriteHeader(http.StatusInternalServerError)
	}, nil)
	withPairs(t, r, 40)
	res, err := r.CheckAccess(ctx, DefaultID, "bad\nname", true)
	if err != nil || len(res.Items) != 40 {
		t.Fatalf("%+v %v", res, err)
	}
	cancelled := 0
	for _, it := range res.Items {
		if it.Message == "request cancelled" {
			cancelled++
		}
		if it.Status != AccessCheckUnknown || it.Group != kube.NSGroup(it.Namespace, it.Role) {
			t.Fatalf("item %+v", it)
		}
	}
	// Only the pairs already on the wire may have got an answer.
	if cancelled < 39 {
		t.Fatalf("%d of 40 cancelled", cancelled)
	}
	if r.primary.acCheck != nil {
		t.Error("an abandoned check was cached")
	}
	// Abandoned before it starts: nothing is asked.
	n := asked.Load()
	res, err = r.CheckAccess(ctx, DefaultID, "ann", true)
	if err != nil || len(res.Items) != 40 || asked.Load() != n || res.Items[39].Message != "request cancelled" {
		t.Fatalf("%+v %v", res.Items[0], err)
	}
}

func TestAccessPairOfAnIdentityThatCannotBeImpersonated(t *testing.T) {
	r := newCheckTestRegistry(t, func(http.ResponseWriter, *http.Request) { t.Error("asked the API server") }, nil)
	item := checkOneAccessPair(context.Background(), r.primary.factory, "", "team-a", RoleViewer)
	if item.Status != AccessCheckUnknown || item.Message == "" {
		t.Fatalf("%+v", item)
	}
}

func TestRecheckSharesOneReading(t *testing.T) {
	var block atomic.Bool
	release := make(chan struct{})
	var reads atomic.Int32
	r := storeRegistry(t, store.NewMemoryBackend(), Options{ReadMode: func(context.Context, Credentials) (*sharedState, error) {
		reads.Add(1)
		if block.Load() {
			<-release
		}
		return &sharedState{mode: ModeImpersonation}, nil
	}, NoBackgroundChecks: true})
	mustAdd(t, r, remoteSpec(t, "staging"))
	e := r.lookup("staging")
	if r.recheck(context.Background(), r.primary) != nil {
		t.Error("the primary cluster has no kubeconfig to read")
	}
	before := reads.Load()
	block.Store(true)
	e.life = nil // an entry that was never started
	got := make(chan *sharedState, 2)
	for range 2 {
		go func() { got <- r.recheck(context.Background(), e) }()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.ceilMu.Lock()
		waiting := e.ceilCall != nil && e.ceilCall.waiters == 2
		e.ceilMu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second caller did not join")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	a, b := <-got, <-got
	if a == nil || a != b || reads.Load() != before+1 {
		t.Fatalf("%p %p, %d reads", a, b, reads.Load()-before)
	}
}

func TestProbeReportsUsage(t *testing.T) {
	api := newMonitorAPI(t)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{NoBackgroundChecks: true})
	var id atomic.Value
	var cpu, mem atomic.Int32
	r.OnUsageRead(func(i string, c, m int) { id.Store(i); cpu.Store(int32(c)); mem.Store(int32(m)) })
	if _, err := r.Add(context.Background(), api.spec("prod"), false); err != nil {
		t.Fatal(err)
	}
	r.probe(context.Background(), r.lookup("prod"))
	if id.Load() != "prod" || cpu.Load() != 25 || mem.Load() != 25 {
		t.Fatalf("usage %v %d %d", id.Load(), cpu.Load(), mem.Load())
	}
}

func TestHealthSnapshotUsesTheConsoleLabel(t *testing.T) {
	r := storeRegistry(t, store.NewMemoryBackend(), Options{NoBackgroundChecks: true})
	spec := remoteSpec(t, "staging")
	label := "Staging EU"
	spec.Label = &label
	mustAdd(t, r, spec)
	found := false
	for _, s := range r.HealthSnapshots() {
		if s.ID == "staging" {
			found = s.DisplayName == label
		}
	}
	if !found {
		t.Fatalf("%+v", r.HealthSnapshots())
	}

	// A change of the cluster keeps its debug settings.
	if _, err := r.SetDebug(context.Background(), "staging", DebugConfig{Enabled: true, NodeEnabled: true}, "ann"); err != nil {
		t.Fatal(err)
	}
	spec.DisplayName = "renamed"
	if _, err := r.Update(context.Background(), "staging", spec, false); err != nil {
		t.Fatal(err)
	}
	if d := r.DebugOf("staging"); !d.Enabled || !d.NodeEnabled {
		t.Fatalf("debug settings lost: %+v", d)
	}
}

func TestClearShadowedRefusals(t *testing.T) {
	ctx := context.Background()
	if err := New(nil, nil, Options{}).ClearShadowed(ctx, "x"); !errors.Is(err, ErrNoStore) {
		t.Errorf("no store: %v", err)
	}
	be := &scriptBE{Backend: store.NewMemoryBackend()}
	r := storeRegistry(t, be, Options{NoBackgroundChecks: true})
	mustAdd(t, r, remoteSpec(t, "staging"))
	if err := r.ClearShadowed(ctx, "staging"); !errors.Is(err, ErrUnknown) {
		t.Errorf("a console cluster: %v", err)
	}
	r.lookup("staging").managed = true
	be.set(func(b *scriptBE) { b.saveErr = failing(errTest) })
	if err := r.ClearShadowed(ctx, "staging"); !errors.Is(err, errTest) {
		t.Errorf("failed delete: %v", err)
	}
	be.set(func(b *scriptBE) { b.loadErr = failing(errTest) })
	if err := r.ClearShadowed(ctx, "staging"); !errors.Is(err, errTest) {
		t.Errorf("dead store: %v", err)
	}
}
