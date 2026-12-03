package clusters

import (
	"context"
	"errors"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestDisplayNameRules(t *testing.T) {
	// U+202E, a zero-width space, a line separator: each makes a name read as another one.
	for _, bad := range []string{"prod" + string(rune(0x202E)) + "dorp", "pr" + string(rune(0x200B)) + "od", "a" + string(rune(0x2028)) + "b", "a\nb"} {
		if _, err := cleanDisplayName(bad, "x"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := cleanDisplayName("кластер 🚀 日本語", "x"); err != nil {
		t.Error(err)
	}
}

func TestDisplayNameTaken(t *testing.T) {
	ctx := context.Background()
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	add := func(id, name string) error {
		_, err := r.Add(ctx, Spec{ID: id, DisplayName: name, Server: "https://127.0.0.1:1", Token: "t"}, true)
		return err
	}
	if err := add("one", "Production"); err != nil {
		t.Fatal(err)
	}
	var inv *InvalidError
	if err := add("two", "production"); !errors.As(err, &inv) || inv.Field != "displayName" {
		t.Fatalf("duplicate name: %v", err)
	}
	if err := add("two", "Staging"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Update(ctx, "two", Spec{DisplayName: "Production"}, true); !errors.As(err, &inv) {
		t.Fatalf("rename onto a taken name: %v", err)
	}
	// The same name again is no change.
	if _, err := r.Update(ctx, "two", Spec{DisplayName: "Staging"}, true); err != nil {
		t.Fatal(err)
	}
}
