package clusters

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// flakyBackend fails the reads whose number (from 1) is in fail, and every read
// while down.
type flakyBackend struct {
	store.Backend
	mu   sync.Mutex
	n    int
	fail map[int]bool
	down bool
}

func (f *flakyBackend) Load(ctx context.Context) (store.Snapshot, error) {
	f.mu.Lock()
	f.n++
	bad := f.down || f.fail[f.n]
	f.mu.Unlock()
	if bad {
		return store.Snapshot{}, errors.New("test: store down")
	}
	return f.Backend.Load(ctx)
}

func (f *flakyBackend) heal() {
	f.mu.Lock()
	f.down, f.fail = false, nil
	f.mu.Unlock()
}

var (
	unreadViewer = kube.Identity{Username: "al", Groups: []string{"k9w:viewer"}}
	unreadEditor = kube.Identity{Username: "ed", Groups: []string{"k9w:editor"}}
	unreadAdmin  = kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}
)

// restrictedBackend is a store whose primary table an administrator narrowed to
// the editors: the viewers of the allowlist were removed.
func restrictedBackend(t *testing.T) store.Backend {
	t.Helper()
	b := store.NewMemoryBackend()
	r, _ := newRegistry(t, b, Options{Groups: StaticGroups(allowlist)})
	if err := r.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	table := []AccessEntry{{Subject: "group", Name: "k9w:editor", Role: "editor", Namespaces: []string{}}}
	if _, err := r.SetAccess(context.Background(), DefaultID, table); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve(unreadViewer); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("the baseline: %v", err)
	}
	return b
}

func waitRead(t *testing.T, r *Registry) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for r.Unread() {
		if time.Now().After(deadline) {
			t.Fatal("the store was never read again")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A store that cannot be read at the start does not give the removed viewer the
// allowlist back: only administrators have access until a read succeeds, and
// the store is read again without a restart.
func TestPrimaryTableUnreadFailsClosed(t *testing.T) {
	for name, tc := range map[string]struct {
		fail map[int]bool
		down bool
	}{
		// The read of the stored clusters passes, the one of the table fails.
		"table read fails": {fail: map[int]bool{2: true}},
		// Nothing can be read.
		"store down": {down: true},
	} {
		t.Run(name, func(t *testing.T) {
			fb := &flakyBackend{Backend: restrictedBackend(t), fail: tc.fail, down: tc.down}
			r, _ := newRegistry(t, fb, Options{Groups: StaticGroups(allowlist), MonitorInterval: 5 * time.Millisecond})
			_ = r.Load(context.Background())
			if !r.Unread() {
				t.Fatal("an unread store is not reported")
			}
			if _, err := r.Resolve(unreadViewer); !errors.Is(err, ErrNoAccess) {
				t.Fatalf("the removed viewer got the allowlist back: %v", err)
			}
			if _, err := r.Resolve(unreadEditor); !errors.Is(err, ErrNoAccess) {
				t.Fatalf("an editor has access to a table nobody read: %v", err)
			}
			if _, err := r.Resolve(unreadAdmin); err != nil {
				t.Fatalf("an administrator is locked out: %v", err)
			}
			// The store comes back and is read again in the background.
			fb.heal()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r.StartMonitor(ctx)
			waitRead(t, r)
			if _, err := r.Resolve(unreadViewer); !errors.Is(err, ErrNoAccess) {
				t.Fatalf("the saved table does not apply after the retry: %v", err)
			}
			if _, err := r.Resolve(unreadEditor); err != nil {
				t.Fatalf("the saved table does not apply after the retry: %v", err)
			}
		})
	}
}

// The retry also works when the monitor was started before the failure.
func TestPrimaryTableRetryAfterStart(t *testing.T) {
	fb := &flakyBackend{Backend: restrictedBackend(t), down: true}
	r, _ := newRegistry(t, fb, Options{Groups: StaticGroups(allowlist), MonitorInterval: 5 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.StartMonitor(ctx)
	_ = r.Load(ctx)
	fb.heal()
	waitRead(t, r)
	if _, err := r.Resolve(unreadViewer); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("%v", err)
	}
}

// A table that was read stays when a later read fails: the failure does not
// widen it to the allowlist.
func TestPrimaryTableKeptWhenARereadFails(t *testing.T) {
	fb := &flakyBackend{Backend: restrictedBackend(t)}
	r, _ := newRegistry(t, fb, Options{Groups: StaticGroups(allowlist)})
	if err := r.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	fb.mu.Lock()
	fb.down = true
	fb.mu.Unlock()
	r.wmu.Lock()
	err := r.loadPrimaryAccess(context.Background())
	r.wmu.Unlock()
	if err == nil || !r.Unread() {
		t.Fatalf("%v, unread %v", err, r.Unread())
	}
	if _, err := r.Resolve(unreadViewer); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("the removed viewer got the allowlist back: %v", err)
	}
	if _, err := r.Resolve(unreadEditor); err != nil {
		t.Fatalf("the table that was read was dropped: %v", err)
	}
}

// With no saved table and a read that worked, the table of the migration is
// saved: viewers and editors wait for their namespaces (assess-1 D3), k9w:super-admin
// keeps admin on all namespaces (D4).
func TestPrimaryTableAbsentUsesTheMigration(t *testing.T) {
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Groups: StaticGroups(allowlist)})
	if err := r.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.Unread() {
		t.Fatal("a store that was read is unread")
	}
	if _, err := r.Resolve(unreadViewer); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("a viewer got namespaces nobody assigned: %v", err)
	}
	if res, err := r.Resolve(kube.Identity{Username: "root", Groups: []string{AdminGroup}}); err != nil || res.Grant.Role != RoleAdmin || !res.Grant.All {
		t.Fatalf("k9w:super-admin lost its access: %+v %v", res.Grant, err)
	}
}
