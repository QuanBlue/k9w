package clusters

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// hookBackend can be made unreadable, or run a function before a given read.
type hookBackend struct {
	store.Backend
	mu     sync.Mutex
	down   bool
	before func()
	skip   int
}

func (h *hookBackend) Load(ctx context.Context) (store.Snapshot, error) {
	h.mu.Lock()
	if h.down {
		h.mu.Unlock()
		return store.Snapshot{}, errors.New("test: store down")
	}
	var run func()
	if h.before != nil {
		if h.skip == 0 {
			run, h.before = h.before, nil
		} else {
			h.skip--
		}
	}
	h.mu.Unlock()
	if run != nil {
		run()
	}
	return h.Backend.Load(ctx)
}

type callbacks struct {
	gone, access chan string
}

func expectCall(t *testing.T, c chan string, want string) {
	t.Helper()
	select {
	case got := <-c:
		if got != want {
			t.Fatalf("callback for %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no callback for %q", want)
	}
}

type replicaPair struct {
	a, b   *Registry
	bStore *hookBackend
	calls  callbacks // of b
	remote *fakeAPI
	mu     sync.Mutex
	now    time.Time
}

func (p *replicaPair) advance(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = p.now.Add(d)
}

func newReplicaPair(t *testing.T) *replicaPair {
	t.Helper()
	shared := store.NewMemoryBackend()
	p := &replicaPair{bStore: &hookBackend{Backend: shared}, remote: newFakeAPI(t, true), now: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
		calls: callbacks{gone: make(chan string, 16), access: make(chan string, 16)}}
	opts := Options{Groups: StaticGroups(allowlist), MaxStale: 15 * time.Second,
		Now: func() time.Time {
			p.mu.Lock()
			defer p.mu.Unlock()
			return p.now
		},
		Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true} }}
	p.a, _ = newRegistry(t, shared, opts)
	p.b, _ = newRegistry(t, p.bStore, opts)
	p.b.OnGone(func(id string) { p.calls.gone <- id })
	p.b.OnAccessChange(func(id string) { p.calls.access <- id })
	for _, r := range []*Registry{p.a, p.b} {
		if err := r.Load(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func (p *replicaPair) add(t *testing.T, table []AccessEntry) {
	t.Helper()
	if _, err := p.a.Add(context.Background(), Spec{ID: "prod", Server: p.remote.srv.URL, CAData: p.remote.ca(), Token: "t", Access: &table}, false); err != nil {
		t.Fatal(err)
	}
}

func (p *replicaPair) reload(t *testing.T) {
	t.Helper()
	if err := p.b.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A cluster the reload added is read as the monitor reads it at once.
	p.b.ReadModes(context.Background(), 0)
}

var bobOnProd = kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}, Cluster: "prod"}

func TestReloadFollowsAnotherReplica(t *testing.T) {
	ctx := context.Background()
	p := newReplicaPair(t)
	p.add(t, []AccessEntry{ent(SubjectUser, "bob", RoleViewer)})
	if _, err := p.b.Resolve(bobOnProd); !errors.Is(err, ErrUnknown) {
		t.Fatalf("before a reload: %v", err)
	}
	p.reload(t)
	first, err := p.b.Resolve(bobOnProd)
	if err != nil {
		t.Fatal(err)
	}
	// A reload without a change keeps everything as it is.
	p.reload(t)
	if again, _ := p.b.Resolve(bobOnProd); again.Factory != first.Factory {
		t.Fatal("the connection was rebuilt without a change")
	}

	// Access taken away.
	if _, err := p.a.SetAccess(ctx, "prod", []AccessEntry{ent(SubjectUser, "carol", RoleViewer)}); err != nil {
		t.Fatal(err)
	}
	p.reload(t)
	if _, err := p.b.Resolve(bobOnProd); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("removed access: %v", err)
	}
	expectCall(t, p.calls.access, "prod")

	// A new credential rebuilds the connection and ends what was open.
	if _, err := p.a.Update(ctx, "prod", Spec{Server: p.remote.srv.URL, CAData: p.remote.ca(), Token: "t2"}, false); err != nil {
		t.Fatal(err)
	}
	p.reload(t)
	expectCall(t, p.calls.gone, "prod")

	// The primary cluster's table.
	if _, err := p.a.SetAccess(ctx, DefaultID, []AccessEntry{ent(SubjectUser, "carol", RoleViewer)}); err != nil {
		t.Fatal(err)
	}
	p.reload(t)
	bob := kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}}
	if _, err := p.b.Resolve(bob); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("primary access removed: %v", err)
	}
	expectCall(t, p.calls.access, DefaultID)

	if err := p.a.Remove(ctx, "prod"); err != nil {
		t.Fatal(err)
	}
	p.reload(t)
	if _, err := p.b.Resolve(bobOnProd); !errors.Is(err, ErrUnknown) {
		t.Fatalf("removed cluster: %v", err)
	}
	expectCall(t, p.calls.gone, "prod")
}

func TestStaleRegistryServesAdminsOnly(t *testing.T) {
	p := newReplicaPair(t)
	p.add(t, []AccessEntry{ent(SubjectUser, "bob", RoleViewer)})
	p.reload(t)
	p.bStore.down = true
	admin := kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}
	p.advance(15 * time.Second)
	if _, err := p.b.Resolve(bobOnProd); err != nil {
		t.Fatalf("within the bound: %v", err)
	}
	p.advance(time.Second)
	if err := p.b.Reload(context.Background()); err == nil {
		t.Fatal("reload of an unreadable store succeeded")
	}
	if _, err := p.b.Resolve(bobOnProd); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("stale: %v", err)
	}
	if _, err := p.b.Resolve(admin); err != nil {
		t.Fatalf("an administrator: %v", err)
	}
	p.bStore.down = false
	p.reload(t)
	if _, err := p.b.Resolve(bobOnProd); err != nil {
		t.Fatalf("readable again: %v", err)
	}
}

// A replica that has not reloaded changes what is stored now, not what it saw.
func TestChangeOnAStaleReplicaKeepsOthers(t *testing.T) {
	ctx := context.Background()
	p := newReplicaPair(t)
	p.add(t, []AccessEntry{ent(SubjectUser, "bob", RoleViewer)})
	p.reload(t)
	only := []AccessEntry{ent(SubjectUser, "carol", RoleViewer)}
	if _, err := p.a.SetAccess(ctx, "prod", only); err != nil {
		t.Fatal(err)
	}
	// b renames the cluster without having seen that bob lost access.
	if _, err := p.b.Update(ctx, "prod", Spec{DisplayName: "Production"}, false); err != nil {
		t.Fatal(err)
	}
	if err := p.a.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*Registry{p.a, p.b} {
		got, err := r.Access("prod")
		if err != nil || len(got) != 1 || got[0].Name != "carol" {
			t.Fatalf("%+v %v", got, err)
		}
	}
	// MarkApplied and GrantGroup start from the stored table too.
	if _, err := p.a.SetAccess(ctx, DefaultID, only); err != nil {
		t.Fatal(err)
	}
	if _, err := p.b.MarkApplied(ctx, DefaultID); err != nil {
		t.Fatal(err)
	}
	if got, _ := p.b.Access(DefaultID); !sameAccess(got, only) {
		t.Fatalf("%+v", got)
	}
}

// A change that lands between the read and the write is not overwritten.
func TestConcurrentChangeConflicts(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(r *Registry) error{
		"cluster access": func(r *Registry) error {
			_, err := r.SetAccess(ctx, "prod", []AccessEntry{ent(SubjectUser, "dave", RoleAdmin)})
			return err
		},
		"cluster name": func(r *Registry) error {
			_, err := r.Update(ctx, "prod", Spec{DisplayName: "Mine"}, false)
			return err
		},
		"primary access": func(r *Registry) error {
			_, err := r.SetAccess(ctx, DefaultID, []AccessEntry{ent(SubjectUser, "dave", RoleAdmin)})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newReplicaPair(t)
			p.add(t, []AccessEntry{ent(SubjectUser, "bob", RoleViewer)})
			p.reload(t)
			winner := []AccessEntry{ent(SubjectUser, "carol", RoleViewer)}
			id := "prod"
			if name == "primary access" {
				id = DefaultID
			}
			// After b's read before the change (the first), a changes the table.
			p.bStore.skip = 1
			p.bStore.before = func() {
				if _, err := p.a.SetAccess(ctx, id, winner); err != nil {
					t.Error(err)
				}
			}
			if err := change(p.b); !errors.Is(err, store.ErrConflict) {
				t.Fatalf("%v", err)
			}
			p.reload(t)
			if got, _ := p.b.Access(id); !sameAccess(got, winner) {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestRemovedPrimaryTableServesAdminsOnly(t *testing.T) {
	ctx := context.Background()
	p := newReplicaPair(t)
	snap, err := p.bStore.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{}
	for k, v := range snap.Data {
		if k != primaryAccessKey {
			data[k] = v
		}
	}
	if err := p.bStore.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	p.reload(t)
	if got, _ := p.b.Access(DefaultID); len(got) != 0 {
		t.Fatalf("the default table is back: %+v", got)
	}
	expectCall(t, p.calls.access, DefaultID)
	// An administrator saves a new one.
	if _, err := p.b.SetAccess(ctx, DefaultID, []AccessEntry{ent(SubjectUser, "bob", RoleViewer)}); err != nil {
		t.Fatal(err)
	}
}

func TestSeedDoesNotOverwrite(t *testing.T) {
	ctx := context.Background()
	st, err := NewStore(store.NewMemoryBackend(), testKey(7), nil)
	if err != nil {
		t.Fatal(err)
	}
	mine := []AccessEntry{ent(SubjectUser, "bob", RoleViewer)}
	if err := st.SavePrimaryAccess(ctx, mine, "hash", time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	written, err := st.seedPrimaryAccess(ctx, MigrateAccess(allowlist), AppliedBaseline, time.Unix(2, 0))
	if err != nil || written {
		t.Fatal(written, err)
	}
	if got, _, _, _ := st.LoadPrimaryAccess(ctx); !slices.EqualFunc(got, mine, entryEqual) {
		t.Fatalf("%+v", got)
	}
}
