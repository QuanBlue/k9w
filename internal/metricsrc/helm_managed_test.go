package metricsrc

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

// A source the deployment sets is shown with its fields and not changed in the
// console; a cluster the deployment leaves alone is the console's to set.
func TestPutRefusesDeploymentSource(t *testing.T) {
	ctx := context.Background()
	dep, err := ParseDeployment([]byte("clusters:\n  prod:\n    url: http://prom.example:9090\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := New(Options{Deployment: dep})
	s.Configure(store.NewMemoryBackend(), testKey(t))

	v, err := s.View(ctx, "prod")
	if err != nil || !slices.Equal(v.HelmFields, ConnFields) {
		t.Fatalf("View(prod).HelmFields = %v, err=%v", v.HelmFields, err)
	}
	if _, err := s.Put(ctx, "prod", PutInput{Config: Config{URL: "http://other.example:9090"}}, "root"); !errors.Is(err, ErrDeploymentManaged) {
		t.Fatalf("Put over the deployment source: err=%v, want ErrDeploymentManaged", err)
	}

	// An older console override stays readable, may be saved unchanged, not changed.
	if _, err := s.put(ctx, "prod", PutInput{Config: Config{URL: "http://legacy.example:9090"}}, "root", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(ctx, "prod", PutInput{Config: Config{URL: "http://legacy.example:9090"}}, "root"); err != nil {
		t.Fatalf("saving the older override unchanged: %v", err)
	}
	if _, err := s.Put(ctx, "prod", PutInput{Config: Config{URL: "http://legacy.example:9090", Timeout: "20s"}}, "root"); !errors.Is(err, ErrDeploymentManaged) {
		t.Fatalf("changing the older override: err=%v, want ErrDeploymentManaged", err)
	}
	if err := s.Clear(ctx, "prod"); err != nil {
		t.Fatalf("Reset to Helm: %v", err)
	}

	// Not set by the deployment: editable, no Helm fields.
	v, err = s.View(ctx, "lab")
	if err != nil || len(v.HelmFields) != 0 {
		t.Fatalf("View(lab).HelmFields = %v, err=%v", v.HelmFields, err)
	}
	if _, err := s.Put(ctx, "lab", PutInput{Config: Config{URL: "http://prom.example:9090"}}, "root"); err != nil {
		t.Fatalf("Put on a cluster the deployment leaves alone: %v", err)
	}
}
