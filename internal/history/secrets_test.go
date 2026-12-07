package history

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// secretAPI serves empty lists and watches, counts those of the Secrets, and
// can refuse them.
type secretAPI struct {
	lists, watching atomic.Int32
	forbidden       atomic.Bool
}

func (a *secretAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	secret := r.URL.Path == "/api/v1/secrets"
	if secret && a.forbidden.Load() {
		w.WriteHeader(403)
		io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden"}`)
		return
	}
	if r.URL.Query().Get("watch") == "" {
		if secret {
			a.lists.Add(1)
		}
		io.WriteString(w, `{"metadata":{"resourceVersion":"1"},"items":[]}`)
		return
	}
	w.(http.Flusher).Flush()
	if secret {
		a.watching.Add(1)
		defer a.watching.Add(-1)
	}
	<-r.Context().Done()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out: " + what)
		}
	}
}

func secretEnv(t *testing.T) (*secretAPI, func() *Recorder) {
	t.Helper()
	api := &secretAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	shards, key := []store.Backend{store.NewMemoryBackend()}, make([]byte, 32)
	return api, func() *Recorder {
		r := New(Options{Shards: shards, Key: key, Client: f.OwnClient, Poll: 20 * time.Millisecond})
		t.Cleanup(r.Close) // before srv.Close
		r.Start(context.Background())
		eventually(t, "the watches", func() bool { return r.Status(cms.GVR) == WatchOK })
		return r
	}
}

func secretObject(t *testing.T, rv, v string) kube.Object {
	return object(t, fmt.Sprintf(`{"type":"Opaque","metadata":{"name":"db","namespace":"default","uid":"s","resourceVersion":%q},"data":{"pw":%q}}`, rv, v))
}

func TestSecretsAreOffByDefault(t *testing.T) {
	api, newRec := secretEnv(t)
	r := newRec()
	time.Sleep(100 * time.Millisecond) // several reads of the switch
	if api.lists.Load() != 0 || api.watching.Load() != 0 {
		t.Fatal("Secrets are listed or watched without anyone turning it on")
	}
	if st, err := r.Secrets(context.Background()); err != nil || st.Secrets || st.Status != WatchOff {
		t.Fatalf("%+v %v", st, err)
	}
	r.Observe(secrets, secretObject(t, "1", "a"))
	r.Observe(secrets, secretObject(t, "2", "b"))
	r.Written(secrets, secretObject(t, "3", "c"), "alice", "apply")
	if vs := versions(t, r, secrets, "db"); len(vs) != 0 {
		t.Fatalf("recorded while off: %d", len(vs))
	}
}

func TestSecretsSwitchAtRuntime(t *testing.T) {
	api, newRec := secretEnv(t)
	r, other := newRec(), newRec()
	ctx := context.Background()
	if err := r.SetSecrets(ctx, true, "root"); err != nil {
		t.Fatal(err)
	}
	// This replica watches, and the other one follows the stored switch.
	eventually(t, "both watch", func() bool {
		return api.watching.Load() == 2 && r.SecretsStatus() == WatchOK && other.SecretsStatus() == WatchOK
	})
	if st, err := other.Secrets(ctx); err != nil || !st.Secrets || st.By != "root" {
		t.Fatalf("%+v %v", st, err)
	}
	r.Written(secrets, secretObject(t, "2", "a"), "alice", "apply")
	if vs := versions(t, r, secrets, "db"); len(vs) != 1 || vs[0].User != "alice" {
		t.Fatalf("%+v", vs)
	}

	if err := r.SetSecrets(ctx, false, "root"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the watches stop", func() bool { return api.watching.Load() == 0 && !other.RecordsSecrets() })
	r.Written(secrets, secretObject(t, "3", "b"), "alice", "apply")
	r.Observe(secrets, secretObject(t, "4", "c"))
	// What was recorded before stays.
	if vs := versions(t, r, secrets, "db"); len(vs) != 1 {
		t.Fatalf("%d versions", len(vs))
	}
	r.mu.Lock()
	cached := len(r.cache)
	r.mu.Unlock()
	if cached != 0 {
		t.Fatalf("%d objects kept in memory", cached)
	}

	// On again, and a restart keeps it.
	if err := r.SetSecrets(ctx, true, "root"); err != nil {
		t.Fatal(err)
	}
	r.Close()
	other.Close()
	eventually(t, "closed", func() bool { return api.watching.Load() == 0 })
	again := newRec()
	eventually(t, "watching after a restart", func() bool { return api.watching.Load() == 1 && again.SecretsStatus() == WatchOK })
}

func TestSecretsWithoutPermission(t *testing.T) {
	api, newRec := secretEnv(t)
	api.forbidden.Store(true)
	r := newRec()
	if err := r.SetSecrets(context.Background(), true, "root"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "forbidden", func() bool { return r.SecretsStatus() == WatchForbidden })
	// Not even what an account writes through k9w.
	r.Written(secrets, secretObject(t, "2", "a"), "alice", "apply")
	if vs := versions(t, r, secrets, "db"); len(vs) != 0 {
		t.Fatalf("recorded without the right to watch: %d", len(vs))
	}
}

// The stored switch is sealed: keys replaced by a restore turn it off.
func TestSecretsSettingNeedsItsKey(t *testing.T) {
	shards := []store.Backend{store.NewMemoryBackend()}
	r, _ := newRecorder(t, Options{Shards: shards, Key: []byte("one")})
	if err := r.SetSecrets(context.Background(), true, "root"); err != nil {
		t.Fatal(err)
	}
	other, _ := newRecorder(t, Options{Shards: shards, Key: []byte("two")})
	if st, err := other.Secrets(context.Background()); err != nil || st.Secrets {
		t.Fatalf("%+v %v", st, err)
	}
}
