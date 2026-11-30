package clusters

import (
	"context"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// A change of allowedGroups tells OnAccessChange at once (so that users that
// lost access lose what they have open); other updates do not.
func TestOnAccessChangeOnGroupChange(t *testing.T) {
	api := newMonitorAPI(t)
	changed := make(chan string, 8)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true} }})
	r.OnAccessChange(func(id string) { changed <- id })
	ctx := context.Background()
	groups := []string{"k9w:viewer", "k9w:editor"}
	spec := api.spec("prod")
	spec.AllowedGroups = &groups
	if _, err := r.Add(ctx, spec, false); err != nil {
		t.Fatal(err)
	}
	none := func(why string) {
		t.Helper()
		select {
		case id := <-changed:
			t.Fatalf("%s: told about %s", why, id)
		case <-time.After(50 * time.Millisecond):
		}
	}
	none("an add")
	if _, err := r.Update(ctx, "prod", Spec{DisplayName: "Prod"}, false); err != nil {
		t.Fatal(err)
	}
	none("a rename")
	same := []string{"k9w:editor", "k9w:viewer"}
	if _, err := r.Update(ctx, "prod", Spec{AllowedGroups: &same}, false); err != nil {
		t.Fatal(err)
	}
	none("the same groups in another order")
	fewer := []string{"k9w:editor"}
	if _, err := r.Update(ctx, "prod", Spec{AllowedGroups: &fewer}, false); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-changed:
		if id != "prod" {
			t.Fatal(id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nobody was told that a group was removed")
	}
}
