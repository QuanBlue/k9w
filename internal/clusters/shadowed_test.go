package clusters

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestShadowedConsoleClusterFlaggedAndClearable(t *testing.T) {
	ctx := context.Background()
	apiStatic := newFakeAPI(t, true)
	apiWeb := newFakeAPI(t, true)
	b := store.NewMemoryBackend()

	// 1. Add a console-managed cluster "prod" into k9w-clusters.
	r1, _ := newRegistry(t, b, Options{})
	if _, err := r1.Add(ctx, Spec{
		ID: "prod", DisplayName: "Old Console Prod", Server: apiWeb.srv.URL, CAData: apiWeb.ca(), Token: "tok-old",
	}, false); err != nil {
		t.Fatalf("Add: %v", err)
	}

	// 2. Operator migrates "prod" to Helm clusters.remote[] (static).
	scYAML := `clusters:
  - id: prod
    displayName: Helm Prod
    server: ` + apiStatic.srv.URL + `
    token: tok-helm
    caData: |
      ` + strings.ReplaceAll(strings.TrimSpace(apiStatic.ca()), "\n", "\n      ") + `
`
	staticList, err := ParseConfig([]byte(scYAML), kube.DefaultGroups, time.Unix(1700000000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	r2, _ := newRegistry(t, b, Options{MaxStale: time.Minute})
	r2.SetStatic(staticList)
	if err := r2.Load(ctx); err != nil {
		t.Fatal(err)
	}

	info, err := r2.AdminGet("prod")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Managed || !info.ShadowedConsoleState {
		t.Fatalf("expected Managed=true ShadowedConsoleState=true, got %+v", info)
	}

	// 3. Clearing shadowed state deletes the stale console record without touching the Helm cluster.
	if err := r2.ClearShadowed(ctx, "prod"); err != nil {
		t.Fatalf("ClearShadowed: %v", err)
	}
	info2, err := r2.AdminGet("prod")
	if err != nil {
		t.Fatal(err)
	}
	if !info2.Managed || info2.ShadowedConsoleState || info2.DisplayName != "Helm Prod" {
		t.Fatalf("after ClearShadowed: got %+v", info2)
	}

	// 4. Removing "prod" from Helm now does NOT resurrect the old console cluster.
	r3, _ := newRegistry(t, b, Options{MaxStale: time.Minute})
	if err := r3.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r3.AdminGet("prod"); err == nil {
		t.Fatal("cleared cluster resurrected after removal from Helm")
	}
}
