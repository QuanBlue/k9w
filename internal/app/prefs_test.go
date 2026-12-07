package app

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/store"
)

// Deleting an account deletes its preferences, and a new account of the same
// name starts without the old ones; other accounts keep theirs.
func TestAccountChangesDropPrefs(t *testing.T) {
	ctx := context.Background()
	p := prefs.New(store.NewMemoryBackend(), nil)
	users := store.NewUserStore(store.NewMemoryBackend())
	u := aiUsers{Users: users, admin: func() *ai.Admin { return nil }, prefs: p, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, n := range []string{"victim", "keeper"} {
		if err := u.Create(ctx, store.User{Username: n, PasswordHash: "x", Groups: []string{"k9w:viewer"}}); err != nil {
			t.Fatal(err)
		}
		if err := p.Put(ctx, n, prefs.Prefs{"k9w.theme": "nord"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := u.Delete(ctx, "victim"); err != nil {
		t.Fatal(err)
	}
	if _, saved, _ := p.Get(ctx, "victim"); saved {
		t.Fatal("the deleted account kept its preferences")
	}
	if _, saved, _ := p.Get(ctx, "keeper"); !saved {
		t.Fatal("another account lost its preferences")
	}
	// Left behind (an account deleted while the store was unreachable): a
	// new account of that name does not get them.
	if err := p.Put(ctx, "victim", prefs.Prefs{"k9w.theme": "nord"}); err != nil {
		t.Fatal(err)
	}
	if err := u.Create(ctx, store.User{Username: "victim", PasswordHash: "x", Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatal(err)
	}
	if _, saved, _ := p.Get(ctx, "victim"); saved {
		t.Fatal("a new account inherited the preferences of the old one")
	}
}
