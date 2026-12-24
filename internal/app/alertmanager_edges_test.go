package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts/amingest"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestAlertsReceiverSecretInCluster(t *testing.T) {
	prev := inClusterSecretBackend
	t.Cleanup(func() { inClusterSecretBackend = prev })
	readable := store.NewMemoryBackend()
	for _, tc := range []struct {
		name     string
		open     func() (store.Backend, error)
		inMemory bool
	}{
		{"no in-cluster client", func() (store.Backend, error) { return nil, errors.New("no token") }, true},
		{"Secret cannot be read", func() (store.Backend, error) { return errBackend{}, nil }, true},
		{"Secret readable", func() (store.Backend, error) { return struct{ store.Backend }{readable}, nil }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inClusterSecretBackend = func(_, name string) (store.Backend, error) {
				if name != store.AlertmanagerSecretName {
					t.Errorf("opened %q", name)
				}
				return tc.open()
			}
			var log syncBuffer
			cfg := &config.Config{Mode: config.ModeInCluster}
			a := &App{ingest: newIngest(t.Context(), cfg, Deps{}, "", time.Now, slog.New(slog.NewTextHandler(&log, nil)))}
			// The receiver keeps tokens whichever store it got; only a readable
			// Secret also takes the alerts engine state.
			if _, _, err := a.ingest.CreateToken(t.Context(), "default", amingest.KindRead, "g", "root"); err != nil {
				t.Fatal(err)
			}
			if got := a.amStateBackend() == nil; got != tc.inMemory {
				t.Fatalf("state stays in the alerts store: %v, want %v", got, tc.inMemory)
			}
			if got := strings.Contains(log.String(), "kept in memory"); got != tc.inMemory {
				t.Fatalf("warned %v: %s", got, log.String())
			}
			snap, _ := readable.Load(t.Context())
			if !tc.inMemory && len(snap.Data) == 0 {
				t.Fatal("the token did not reach the Secret")
			}
		})
	}
}

func TestAlertsStateStaysWhenTheReceiverHasNoStore(t *testing.T) {
	if (&App{}).amStateBackend() != nil {
		t.Fatal("no receiver, but a state store")
	}
	// Without a data directory the receiver keeps everything in memory.
	a := &App{ingest: newIngest(t.Context(), &config.Config{Mode: config.ModeDev}, Deps{}, "", time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))}
	if a.amStateBackend() != nil {
		t.Fatal("an in-memory receiver took the alerts state")
	}
}

func TestAlertsReceiverAndPullStartOnce(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	e := newEnv(t)
	a := e.app
	a.ingestListen = addr
	a.startIngest(context.Background())
	a.startPull(context.Background())
	if a.stopIngest == nil || a.stopPull == nil {
		t.Fatal("not started")
	}
	// A second start keeps the first run: a second listener could not bind.
	a.startIngest(context.Background())
	a.startPull(context.Background())
	waitFor(t, "the receiver's listener", func() bool {
		res, err := http.Get("http://" + addr + "/alertmanager/default/api/v2/status")
		if err != nil {
			return false
		}
		res.Body.Close()
		return true
	})
	a.Close()
	if res, err := http.Get("http://" + addr + "/"); err == nil {
		res.Body.Close()
		t.Fatal("the listener outlived Close")
	}
}

func TestAlertsReceiverRoutesWhenTheStoreFails(t *testing.T) {
	am := newAMFlakyStore()
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertmanagerBackend = am })
	root := adminClient(t, e)
	const base = "/api/admin/clusters/default/alerts"
	const unknown = "/api/admin/clusters/nope/alerts"
	expect(t, root.do("GET", unknown+"/receiver", ""), 404, "unknown_cluster")
	expect(t, root.do("POST", unknown+"/tokens", `{}`), 404, "unknown_cluster")
	expect(t, root.do("DELETE", unknown+"/tokens/x", ""), 404, "unknown_cluster")
	made := root.do("POST", base+"/tokens", `{"kind":"read","name":"g"}`).json()
	id, _ := made["token"].(map[string]any)["id"].(string)

	am.saveDown.Store(true)
	expect(t, root.do("POST", base+"/tokens", `{"kind":"read","name":"h"}`), 503, "unavailable")
	if got := e.audit.String(); !strings.Contains(got, "create reason=unavailable") {
		t.Errorf("audit %s", got)
	}
	am.saveDown.Store(false)
	am.loadDown.Store(true)
	e.clock.Advance(time.Minute) // past what the receiver remembers
	expect(t, root.do("GET", base+"/receiver", ""), 503, "unavailable")
	expect(t, root.do("GET", base+"/tokens", ""), 503, "unavailable")
	expect(t, root.do("DELETE", base+"/tokens/"+id, ""), 503, "unavailable")
}

func TestAlertsTokenRevokeStandsWhenTheListCannotBeRead(t *testing.T) {
	am := newAMFlakyStore()
	var drop bool
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertmanagerBackend = amSwitchStore{am, &drop} })
	root := adminClient(t, e)
	const base = "/api/admin/clusters/default/alerts/tokens"
	made := root.do("POST", base, `{"kind":"read","name":"g"}`).json()
	id, _ := made["token"].(map[string]any)["id"].(string)
	drop = true
	r := root.do("DELETE", base+"/"+id, "")
	if list, ok := r.json()["tokens"].([]any); r.status != 200 || !ok || len(list) != 0 {
		t.Fatalf("revoke: %d %s", r.status, r.body)
	}
	if !strings.Contains(e.audit.String(), "revoke id="+id) {
		t.Fatalf("audit %s", e.audit.String())
	}
}

// amSwitchStore, once drop is set, fails every read after the next write.
type amSwitchStore struct {
	*amFlakyStore
	drop *bool
}

func (b amSwitchStore) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	err := b.amFlakyStore.Save(ctx, base, data)
	if *b.drop {
		b.loadDown.Store(true)
	}
	return err
}
