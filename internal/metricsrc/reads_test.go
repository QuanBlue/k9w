package metricsrc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

// stuck is a store whose reads do not return until it is released.
type stuck struct {
	store.Backend
	release chan struct{}
}

func (b stuck) Load(ctx context.Context) (store.Snapshot, error) {
	<-b.release
	return b.Backend.Load(ctx)
}

func TestSwitchesDefaultWithoutAStore(t *testing.T) {
	ctx := context.Background()
	s := New(Options{})
	if on, err := s.AlertsPullWithError(ctx, "a"); on || err != nil || s.AlertsPull("a") {
		t.Errorf("alerts pull: %v %v", on, err)
	}
	if p, err := s.ClusterAIWithError(ctx, "a"); err != nil || p.Mode != AIModeAll {
		t.Errorf("ai: %+v %v", p, err)
	}
	if on, set, err := s.ClusterRightSizingWithError(ctx, "a"); on || set || err != nil {
		t.Errorf("right-sizing: %v %v %v", on, set, err)
	}
	if c, err := s.ClusterTrafficMapWithError(ctx, "a"); err != nil || c != (ClusterTrafficMapConfig{}) {
		t.Errorf("traffic map: %+v %v", c, err)
	}
}

// An empty cluster name is the primary cluster.
func TestEmptyClusterIsThePrimaryOne(t *testing.T) {
	ctx := context.Background()
	s, _ := newSources(t)
	enabled, source := true, TrafficSourceAuto
	if err := s.SetAlertsPull(ctx, clusters.DefaultID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutClusterAI(ctx, clusters.DefaultID, ClusterAIPolicy{Mode: AIModeOff}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClusterRightSizing(ctx, clusters.DefaultID, true, false); err != nil {
		t.Fatal(err)
	}
	// An unset deployment source means auto.
	if err := s.SetClusterTrafficMap(ctx, clusters.DefaultID, &enabled, &source, false, "  "); err != nil {
		t.Fatal(err)
	}
	if on, err := s.AlertsPullWithError(ctx, ""); !on || err != nil || !s.AlertsPull("") {
		t.Errorf("alerts pull: %v %v", on, err)
	}
	if p, err := s.ClusterAIWithError(ctx, ""); err != nil || p.Mode != AIModeOff {
		t.Errorf("ai: %+v %v", p, err)
	}
	if on, set, err := s.ClusterRightSizingWithError(ctx, ""); !on || !set || err != nil {
		t.Errorf("right-sizing: %v %v %v", on, set, err)
	}
	if on, set := s.ClusterRightSizing(""); !on || !set {
		t.Errorf("right-sizing, hot: %v %v", on, set)
	}
	c, err := s.ClusterTrafficMapWithError(ctx, "")
	if err != nil || c.Enabled == nil || !*c.Enabled || c.Source != "" {
		t.Errorf("traffic map: %+v %v", c, err)
	}
	if hot := s.ClusterTrafficMap(""); hot.Enabled == nil || !*hot.Enabled {
		t.Errorf("traffic map, hot: %+v", hot)
	}
}

// Going back to the deployment's value also clears the switch that older
// releases kept for the primary cluster.
func TestRightSizingBackToDeploymentDropsTheOldSwitch(t *testing.T) {
	ctx := context.Background()
	s, b := newSources(t)
	cov6RawPut(t, b, entrySettings, []byte(`{"enabled":true}`))
	if on, set, _ := s.ClusterRightSizingWithError(ctx, ""); !on || !set {
		t.Fatalf("old switch not read: %v %v", on, set)
	}
	if err := s.SetClusterRightSizing(ctx, clusters.DefaultID, false, false); err != nil {
		t.Fatal(err)
	}
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := mustSettings(t, snap.Data[entrySettings])
	if !ok || st.Enabled != nil {
		t.Fatalf("%s", snap.Data[entrySettings])
	}
}

func mustSettings(t *testing.T, raw []byte) (st rightsizing.Settings, ok bool) {
	t.Helper()
	if len(raw) == 0 {
		return st, false
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	return st, true
}

func TestReadsOfASlowStoreAreBounded(t *testing.T) {
	release := make(chan struct{})
	s := New(Options{Backend: stuck{store.NewMemoryBackend(), release}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.entries(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled reader: %v", err)
	}
	// Both wait on the one load that is under way; the second one comes after
	// the time a hot path gives it, and does not wait.
	if _, err := s.entriesHot(); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("first: %v", err)
	}
	if _, err := s.entriesHot(); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("second: %v", err)
	}
	close(release)
	if _, err := s.entries(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestStaleSnapshotServesAtOnceAndRefreshes(t *testing.T) {
	now := time.Unix(1000, 0)
	s, b := newSources(t, func(o *Options) { o.Now = func() time.Time { return now } })
	if s.AlertsPull("") {
		t.Fatal("on before it was set")
	}
	cov6RawPut(t, b, entryAlertsPullPrefix+clusters.DefaultID, []byte(`{"alertsPull":true}`))
	now = now.Add(snapshotTTL)
	release := make(chan struct{})
	s.o.Backend = stuck{b, release}
	for range 2 {
		if s.AlertsPull("") {
			t.Fatal("the old value was not served")
		}
	}
	s.mu.Lock()
	call := s.loadCall
	s.mu.Unlock()
	close(release)
	<-call.done
	if !s.AlertsPull("") {
		t.Fatal("not refreshed")
	}
}

func TestHotReadsWithoutAStore(t *testing.T) {
	if m, err := New(Options{}).entriesHot(); m != nil || err != nil {
		t.Fatal(m, err)
	}
}

func TestDeploymentSecretFilesThatCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	caPath := writeTestCertPEM(t, dir)
	secret := filepath.Join(dir, "secret")
	// The files are there when the configuration is read, and gone later.
	for name, c := range map[string]struct{ file, content, yaml string }{
		"secret": {secret, "token", "    auth:\n      type: bearer\n      secretFile: " + secret + "\n"},
		"ca":     {caPath, "", "    caFile: " + caPath + "\n"},
	} {
		if c.content != "" {
			if err := os.WriteFile(c.file, []byte(c.content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		dep, err := ParseDeployment([]byte("clusters:\n  prod:\n    url: https://metrics.example.com\n" + c.yaml))
		if err != nil {
			t.Fatal(name, err)
		}
		if err := os.Rename(c.file, c.file+".gone"); err != nil {
			t.Fatal(err)
		}
		s, _ := newSources(t, func(o *Options) { o.Deployment = dep })
		if ep, reason := s.AssistantEndpointStatus("prod"); ep != nil || reason == "" {
			t.Errorf("%s: %v %q", name, ep, reason)
		}
		if err := os.Rename(c.file+".gone", c.file); err != nil {
			t.Fatal(err)
		}
	}

	// A client that can no longer be built keeps the one that worked.
	if err := os.WriteFile(secret, []byte("token-one"), 0o600); err != nil {
		t.Fatal(err)
	}
	dep, err := ParseDeployment([]byte("clusters:\n  prod:\n    url: https://metrics.example.com\n    caFile: " + caPath +
		"\n    auth:\n      type: bearer\n      secretFile: " + secret + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	dep.setRuntime(nil, func() time.Time { return now })
	first, reason := dep.endpointStatus("prod", nil, nil, nil)
	if first == nil {
		t.Fatal(reason)
	}
	dep.entries["prod"].cfg.Filter = "{"
	if err := os.WriteFile(secret, []byte("token-two"), 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(snapshotTTL)
	if ep, reason := dep.endpointStatus("prod", nil, nil, nil); ep != first || reason != "" {
		t.Fatalf("%v %q", ep, reason)
	}
}

func TestAlertsPullStoreErrorIsNotOff(t *testing.T) {
	s := New(Options{Backend: &errBackend{Backend: store.NewMemoryBackend(), loadErr: errors.New("down")}})
	if on, err := s.AlertsPullWithError(context.Background(), "a"); on || err == nil {
		t.Fatal(on, err)
	}
}
