package ai

import (
	"context"
	"log/slog"
	"testing"
)

// Two replicas: what one saves the other applies when it reloads.
func TestAdminReload(t *testing.T) {
	ctx := context.Background()
	a := newAdminEnv(t, nil)
	// The second replica: its own service and admin over the same store.
	b := newAdminEnv(t, nil)
	st, err := NewStore(a.b, a.key, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	other := NewAdmin(ctx, AdminOptions{Service: b.svc, Store: st, Groups: func() []string { return testAllowlist }})
	id := idAliceE
	if done := b.turn(id, "claude/opus"); done.Code == "" {
		t.Fatalf("a model answered before one was configured: %+v", done)
	}

	a.put(twoProviders)
	if err := a.adm.SetUserKey(ctx, "alice", "claude", "sk-ant-api03-alice-own-key-0123456789"); err != nil {
		t.Fatal(err)
	}
	if err := other.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if done := b.turn(id, "claude/opus"); done.Code != "" {
		t.Fatalf("the saved configuration and key do not apply here: %+v", done)
	}
	if got := b.provs.lastCall(t); got.key != "sk-ant-api03-alice-own-key-0123456789" {
		t.Fatalf("called with another key")
	}
	// Nothing changed: the state stays the same one (providers are not rebuilt).
	before := other.st
	if err := other.Reload(ctx); err != nil || other.st != before {
		t.Fatalf("reloaded without a change: %v", err)
	}
	// A key deleted on one replica stops working on the other.
	if err := a.adm.DeleteUser(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := other.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if done := b.turn(id, "claude/opus"); done.Code == "" {
		t.Fatalf("a deleted key still works: %+v", done)
	}
}
