package clusters

import (
	"context"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

// r2ops-8: an administrator gives a cluster a label and a colour; they are checked, kept
// across a restart (the primary cluster too), bound to the id and removed with the cluster.
func TestClusterLook(t *testing.T) {
	ctx := context.Background()
	remote := newFakeAPI(t, true)
	b := store.NewMemoryBackend()
	opts := Options{Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true} }}
	r, _ := newRegistry(t, b, opts)
	str := func(s string) *string { return &s }

	a, err := r.Add(ctx, Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "t", Label: str(" PROD "), Color: str("red")}, false)
	if err != nil || a.Label != "PROD" || a.Color != "red" {
		t.Fatalf("add: %+v, %v", a.Info, err)
	}
	for _, bad := range []Spec{
		{Label: str("\u202eevil")},
		{Label: str("<b>x</b>")},
		{Label: str("seventeen chars!!")},
		{Color: str("#f00")},
		{Color: str("red;background:url(x)")},
	} {
		if _, err := r.SetLook(ctx, "prod", bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if a, err = r.SetLook(ctx, "prod", Spec{Color: str("yellow")}); err != nil || a.Label != "PROD" || a.Color != "yellow" {
		t.Fatalf("set colour: %+v, %v", a.Info, err)
	}
	if _, err := r.SetLook(ctx, DefaultID, Spec{Label: str("lab"), Color: str("green")}); err != nil {
		t.Fatal(err)
	}
	// An update of something else keeps the look.
	if a, err = r.Update(ctx, "prod", Spec{DisplayName: "Production"}, false); err != nil || a.Label != "PROD" || a.Color != "yellow" {
		t.Fatalf("update: %+v, %v", a.Info, err)
	}

	again, _ := newRegistry(t, b, opts)
	if err := again.Load(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]Look{"prod": {"PROD", "yellow"}, DefaultID: {"lab", "green"}} {
		got, err := again.AdminGet(id)
		if err != nil || (Look{got.Label, got.Color}) != want {
			t.Errorf("after a restart %s: %+v, %v", id, got.Info, err)
		}
	}

	// An entry moved to another id does not open.
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{}
	for k, v := range snap.Data {
		data[k] = v
	}
	data[lookPrefix+DefaultID] = data[lookPrefix+"prod"]
	if err := b.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	moved, _ := newRegistry(t, b, opts)
	if err := moved.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := moved.AdminGet(DefaultID); got.Label != "" || got.Color != "" {
		t.Errorf("a moved entry was read: %+v", got.Info)
	}

	if err := r.Remove(ctx, "prod"); err != nil {
		t.Fatal(err)
	}
	snap, _ = b.Load(ctx)
	if _, ok := snap.Data[lookPrefix+"prod"]; ok {
		t.Error("the look outlived its cluster")
	}
}
