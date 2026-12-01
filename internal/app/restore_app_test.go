package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/store"
)

func storedConversations(t *testing.T, shards []store.Backend) int {
	t.Helper()
	n := 0
	for _, b := range shards {
		s, err := b.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		n += ai.CountConversations(s.Data)
	}
	return n
}

// A restore takes the lock while a conversation has unsaved changes: the
// server drops it instead of saving it later with the keys being replaced, and
// every write of the old generation is refused, also after the lock is gone.
func TestRestoreDropsUnsavedConversationsAndFencesWrites(t *testing.T) {
	var keys store.Backend
	var shards []store.Backend
	r := newReplicaSet(t, replicaOptions{
		args: []string{"--feature-ai", "--ai-config=/unused/ai.yaml"},
		deps: func(d *Deps) {
			aiDeps(t, d)
			keys, shards = d.KeysBackend, d.ConvBackends
			d.RestorePoll = time.Hour // the test drives the checks
		},
	})
	c := adminClient(t, r.env)
	r.pick.Store(0)
	if _, _, end := askIn(t, c, "", "", "before the restore"); end != ai.EndAnswer {
		t.Fatalf("turn: %q", end)
	}
	if n := storedConversations(t, shards); n != 0 {
		t.Skipf("the conversation was saved at once (%d); nothing unsaved to drop", n)
	}
	a := r.apps[0]
	ctx := context.Background()

	// The restore takes the lock; the server sees it.
	setKeys(t, keys, func(d map[string][]byte) { d[store.KeyRestoreLock] = lockJSON(t, "r1", time.Now()) })
	a.restore.check(ctx)
	if !a.restore.Paused() {
		t.Fatal("not paused")
	}
	// It writes a state without conversations, a new restore ID, and lets go.
	for _, b := range shards {
		setKeys(t, b, func(d map[string][]byte) { clear(d) })
	}
	setKeys(t, keys, func(d map[string][]byte) {
		d[store.KeyRestoreID] = []byte("r1")
		delete(d, store.KeyRestoreLock)
	})

	// The old generation closes (the reload): it saves nothing.
	a.ai.Close()
	time.Sleep(50 * time.Millisecond)
	if n := storedConversations(t, shards); n != 0 {
		t.Fatalf("the old generation wrote %d conversation(s) into the restored state", n)
	}
	// Nor does any other store of it accept a write.
	err := a.users.Create(ctx, store.User{Username: "late", PasswordHash: "h", Groups: []string{"k9w:viewer"}})
	if !errors.Is(err, store.ErrRestoring) {
		t.Fatalf("a user write of the old generation: %v", err)
	}
}
