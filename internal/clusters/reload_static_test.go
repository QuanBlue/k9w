package clusters

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func staticCluster(id string, api *fakeAPI, token string) StaticCluster {
	return StaticCluster{
		Stored: Stored{
			ID:          id,
			DisplayName: "Static " + id,
			Creds: Credentials{
				Server: api.srv.URL,
				CAData: api.ca(),
				Token:  token,
			},
			Access: []AccessEntry{ent(SubjectUser, "bob", RoleViewer)},
		},
		Look: Look{Label: strings.ToUpper(id), Color: "blue"},
	}
}

func entryPtr(r *Registry, id string) *entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.entries[id]
}

func assertNoGone(t *testing.T, ch <-chan string, when string) {
	t.Helper()
	select {
	case id := <-ch:
		t.Fatalf("%s: unexpected OnGone(%q)", when, id)
	default:
	}
}

func assertServedToken(t *testing.T, r *Registry, api *fakeAPI, clusterID, wantToken string) {
	t.Helper()
	ctx := context.Background()
	id := kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}, Cluster: clusterID}
	res, err := r.Resolve(id)
	if err != nil {
		t.Fatalf("Resolve(%s): %v", clusterID, err)
	}
	cl, err := res.Factory.For(res.Identity)
	if err != nil {
		t.Fatalf("Factory.For(%s): %v", clusterID, err)
	}
	before := len(api.requests())
	if _, err := cl.Namespaces(ctx); err != nil {
		t.Fatalf("Namespaces(%s): %v", clusterID, err)
	}
	reqs := api.requests()[before:]
	want := "auth=Bearer " + wantToken
	found := false
	for _, req := range reqs {
		if strings.Contains(req, "/api/v1/namespaces") && strings.Contains(req, want) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("cluster %s requests %q, want %q", clusterID, reqs, want)
	}
}

func TestReloadStatic(t *testing.T) {
	for _, withStore := range []bool{false, true} {
		name := "without store"
		if withStore {
			name = "with store"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			prodAPI := newFakeAPI(t, true)
			stgAPI := newFakeAPI(t, true)

			var (
				r  *Registry
				hb *hookBackend
			)
			opts := Options{
				Groups:  StaticGroups(allowlist),
				Net:     &NetPolicy{AllowLoopback: true},
				HomeTLS: func(context.Context) *HomeTLS { return otherCA(t) },
				Test:    func(context.Context, Credentials) TestResult { return TestResult{OK: true} },
			}
			if withStore {
				hb = &hookBackend{Backend: store.NewMemoryBackend()}
				r, _ = newRegistry(t, hb, opts)
			} else {
				r = New(newPrimary(t), nil, opts)
			}

			gone := make(chan string, 16)
			r.OnGone(func(id string) { gone <- id })

			prod1 := staticCluster("prod", prodAPI, "tok-1")
			r.SetStatic([]StaticCluster{prod1})
			if err := r.Load(ctx); err != nil {
				t.Fatal(err)
			}
			r.ReadModes(ctx, 0)
			assertServedToken(t, r, prodAPI, "prod", "tok-1")
			firstPtr := entryPtr(r, "prod")
			if firstPtr == nil {
				t.Fatal("missing initial entry for prod")
			}

			// Unchanged list keeps the same entry pointer and does not call OnGone.
			if err := r.ReloadStatic(ctx, []StaticCluster{staticCluster("prod", prodAPI, "tok-1")}); err != nil {
				t.Fatalf("unchanged ReloadStatic: %v", err)
			}
			if got := entryPtr(r, "prod"); got != firstPtr {
				t.Fatalf("unchanged ReloadStatic replaced entry pointer %p -> %p", firstPtr, got)
			}
			assertNoGone(t, gone, "unchanged list")

			// New token replaces the entry, calls OnGone, and serves the new credentials.
			if err := r.ReloadStatic(ctx, []StaticCluster{staticCluster("prod", prodAPI, "tok-2")}); err != nil {
				t.Fatalf("rotated ReloadStatic: %v", err)
			}
			expectCall(t, gone, "prod")
			secondPtr := entryPtr(r, "prod")
			if secondPtr == nil || secondPtr == firstPtr {
				t.Fatalf("rotated ReloadStatic did not replace entry: %p", secondPtr)
			}
			r.ReadModes(ctx, 0)
			assertServedToken(t, r, prodAPI, "prod", "tok-2")

			// Adding a cluster serves the new one while keeping existing entries intact.
			if err := r.ReloadStatic(ctx, []StaticCluster{
				staticCluster("prod", prodAPI, "tok-2"),
				staticCluster("staging", stgAPI, "tok-stg"),
			}); err != nil {
				t.Fatalf("add ReloadStatic: %v", err)
			}
			assertNoGone(t, gone, "added cluster")
			if got := entryPtr(r, "prod"); got != secondPtr {
				t.Fatalf("adding staging replaced prod entry %p -> %p", secondPtr, got)
			}
			r.ReadModes(ctx, 0)
			assertServedToken(t, r, stgAPI, "staging", "tok-stg")

			// Removing a cluster calls OnGone and stops serving it.
			if err := r.ReloadStatic(ctx, []StaticCluster{staticCluster("prod", prodAPI, "tok-2")}); err != nil {
				t.Fatalf("remove ReloadStatic: %v", err)
			}
			expectCall(t, gone, "staging")
			stgID := kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}, Cluster: "staging"}
			if _, err := r.Resolve(stgID); !errors.Is(err, ErrUnknown) {
				t.Fatalf("Resolve removed cluster = %v, want ErrUnknown", err)
			}
			if got := entryPtr(r, "prod"); got != secondPtr {
				t.Fatalf("removing staging replaced prod entry %p -> %p", secondPtr, got)
			}

			if !withStore {
				return
			}

			// A store read error keeps the old static set, and the next call applies the change.
			hb.mu.Lock()
			hb.down = true
			hb.mu.Unlock()
			if err := r.ReloadStatic(ctx, []StaticCluster{staticCluster("prod", prodAPI, "tok-3")}); err == nil {
				t.Fatal("ReloadStatic with unreadable store succeeded")
			}
			assertNoGone(t, gone, "store read error")
			if got := entryPtr(r, "prod"); got != secondPtr {
				t.Fatalf("store error changed prod entry %p -> %p", secondPtr, got)
			}
			assertServedToken(t, r, prodAPI, "prod", "tok-2")

			hb.mu.Lock()
			hb.down = false
			hb.mu.Unlock()
			if err := r.ReloadStatic(ctx, []StaticCluster{staticCluster("prod", prodAPI, "tok-3")}); err != nil {
				t.Fatalf("retry ReloadStatic after store recovery: %v", err)
			}
			expectCall(t, gone, "prod")
			if got := entryPtr(r, "prod"); got == nil || got == secondPtr {
				t.Fatalf("retry ReloadStatic did not apply new credentials: %p", got)
			}
			r.ReadModes(ctx, 0)
			assertServedToken(t, r, prodAPI, "prod", "tok-3")
		})
	}
}
