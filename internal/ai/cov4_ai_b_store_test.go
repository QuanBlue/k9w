package ai

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

// c4aibBackend is a backend that fails or misbehaves on demand.
type c4aibBackend struct {
	store.Backend
	loadErr, saveErr error
	// nilData answers every read with an empty snapshot that has no map, and
	// accepts every write.
	nilData bool
	saves   int
}

func (b *c4aibBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.loadErr != nil {
		return store.Snapshot{}, b.loadErr
	}
	if b.nilData {
		return store.Snapshot{Version: "v1"}, nil
	}
	return b.Backend.Load(ctx)
}

func (b *c4aibBackend) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	b.saves++
	if b.saveErr != nil {
		return b.saveErr
	}
	if b.nilData {
		return nil
	}
	return b.Backend.Save(ctx, base, data)
}

func c4aibStore(t *testing.T, b store.Backend) (*Store, *c4aibLog) {
	t.Helper()
	lg := &c4aibLog{}
	s, err := NewStore(b, newKey(t), c4aibLogger(lg))
	if err != nil {
		t.Fatal(err)
	}
	return s, lg
}

// c4aibPutRaw writes raw entries next to what the backend holds.
func c4aibPutRaw(t *testing.T, b store.Backend, entries map[string]string) {
	t.Helper()
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{}
	for k, v := range snap.Data {
		data[k] = v
	}
	for k, v := range entries {
		data[k] = []byte(v)
	}
	if err := b.Save(context.Background(), snap, data); err != nil {
		t.Fatal(err)
	}
}

func TestC4AIB_NewStoreChecksItsArguments(t *testing.T) {
	if _, err := NewStore(nil, newKey(t), nil); err == nil {
		t.Error("no backend")
	}
	if _, err := NewStore(store.NewMemoryBackend(), []byte("short"), nil); err == nil {
		t.Error("a short key")
	}
	if s, err := NewStore(store.NewMemoryBackend(), newKey(t), nil); err != nil || s.log == nil {
		t.Errorf("a store gets a logger: %v", err)
	}
}

func TestC4AIB_StoreLoadSkipsEntriesThatDoNotOpen(t *testing.T) {
	mem := store.NewMemoryBackend()
	s, lg := c4aibStore(t, mem)
	ctx := context.Background()
	c4aibPutRaw(t, mem, map[string]string{entryPromSecret: "junk", "key.p": "junk", "ukey.alice.p": "junk", entryConfig: "{not json", "ukey.nodot": "junk"})
	got, err := s.load(ctx)
	if err != nil || got.promSecret != "" || got.doc != nil || len(got.shared) != 0 || len(got.user) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, want := range []string{"Prometheus secret does not decrypt", "a stored API key does not decrypt", "configuration is unreadable", "unexpected entry"} {
		if !strings.Contains(lg.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, lg.String())
		}
	}
	if strings.Contains(lg.String(), "junk") {
		t.Error("the log holds entry content")
	}
	// A read that fails is the caller's problem.
	boom := errors.New("backend down")
	if _, err := (&Store{b: &c4aibBackend{loadErr: boom}, key: newKey(t), log: c4aibLogger(lg)}).load(ctx); !errors.Is(err, boom) {
		t.Errorf("load error: %v", err)
	}
}

func TestC4AIB_StoreMutate(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("backend down")
	// A read that fails.
	s, _ := c4aibStore(t, &c4aibBackend{loadErr: boom})
	if err := s.mutate(ctx, func(map[string][]byte) error { return nil }); !errors.Is(err, boom) {
		t.Errorf("load: %v", err)
	}
	// A change that is refused is not written.
	be := &c4aibBackend{Backend: store.NewMemoryBackend()}
	s, _ = c4aibStore(t, be)
	if err := s.mutate(ctx, func(map[string][]byte) error { return boom }); !errors.Is(err, boom) || be.saves != 0 {
		t.Errorf("fn: %v (%d saves)", err, be.saves)
	}
	// Another writer always wins: the loop gives up.
	be = &c4aibBackend{Backend: store.NewMemoryBackend(), saveErr: store.ErrConflict}
	s, _ = c4aibStore(t, be)
	if err := s.mutate(ctx, func(map[string][]byte) error { return nil }); !errors.Is(err, ErrStoreConflict) || be.saves != maxStoreRetries {
		t.Errorf("conflicts: %v (%d saves)", err, be.saves)
	}
	// A backend with nothing stored gives the change a map to write to.
	be = &c4aibBackend{nilData: true}
	s, _ = c4aibStore(t, be)
	if err := s.mutate(ctx, func(d map[string][]byte) error { d["x"] = []byte("1"); return nil }); err != nil || be.saves != 1 {
		t.Errorf("empty snapshot: %v", err)
	}
}

func TestC4AIB_StoredDocumentHelpersWithoutADocument(t *testing.T) {
	if ps, known := storedProviders(map[string][]byte{}); ps != nil || known {
		t.Errorf("%v %v", ps, known)
	}
	if storedPromFP(map[string][]byte{}) != "" {
		t.Error("no document, no fingerprint")
	}
}

func TestC4AIB_SealingFailsWithAnUnusableKey(t *testing.T) {
	s := &Store{b: store.NewMemoryBackend(), key: []byte("short"), log: c4aibLogger(&c4aibLog{})}
	ctx := context.Background()
	for name, err := range map[string]error{
		"prometheus": s.setPromSecret(ctx, "secret-value", "fp"),
		"shared":     s.setShared(ctx, "p", "key-value", "fp"),
		"user":       s.setUser(ctx, "alice", "p", "key-value", "fp"),
	} {
		if err == nil || !strings.Contains(err.Error(), "sealing") || strings.Contains(err.Error(), "value") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestC4AIB_PutAndDeleteDocEdgeCases(t *testing.T) {
	ctx := context.Background()
	// A document that cannot be encoded is not stored.
	s, _ := c4aibStore(t, store.NewMemoryBackend())
	bad := ConfigDoc{Providers: []ProviderDoc{{ID: "p", Type: "openai", Models: []ModelConfig{{ID: "m", PriceIn: math.NaN()}}}}}
	if _, err := s.putDoc(ctx, bad, nil, nil); err == nil {
		t.Error("a document with NaN was stored")
	}

	// A stored document that does not parse says nothing about what the keys were entered for.
	mem := store.NewMemoryBackend()
	s, _ = c4aibStore(t, mem)
	if err := s.setShared(ctx, "p", "key-12345", "fp"); err != nil {
		t.Fatal(err)
	}
	c4aibPutRaw(t, mem, map[string]string{entryConfig: "{not json"})
	ok := ConfigDoc{Providers: []ProviderDoc{{ID: "p", Type: "openai"}}}
	clears, err := s.putDoc(ctx, ok, nil, nil)
	if err != nil || len(clears) != 1 || !clears[0].Shared {
		t.Errorf("put over garbage: %+v %v", clears, err)
	}

	// Deleting the web configuration when none is stored falls back to the file's providers.
	mem = store.NewMemoryBackend()
	s, _ = c4aibStore(t, mem)
	if err := s.setShared(ctx, "p", "key-12345", "fp"); err != nil {
		t.Fatal(err)
	}
	clears, err = s.deleteDoc(ctx, []ProviderDoc{{ID: "p", Type: "openai"}}, nil)
	if err != nil || len(clears) != 0 {
		t.Errorf("delete without a document keeps the key of a file provider: %+v %v", clears, err)
	}
	// And over a document that does not parse, nothing is known: the key goes.
	c4aibPutRaw(t, mem, map[string]string{entryConfig: "{not json"})
	clears, err = s.deleteDoc(ctx, []ProviderDoc{{ID: "p", Type: "openai"}}, nil)
	if err != nil || len(clears) != 1 {
		t.Errorf("delete over garbage: %+v %v", clears, err)
	}
}

func TestC4AIB_DeleteUser(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("backend down")
	s, _ := c4aibStore(t, &c4aibBackend{loadErr: boom})
	if err := s.deleteUser(ctx, "alice"); !errors.Is(err, boom) {
		t.Errorf("load: %v", err)
	}
	// Nobody else's keys, nothing written.
	be := &c4aibBackend{Backend: store.NewMemoryBackend()}
	s, _ = c4aibStore(t, be)
	if err := s.setUser(ctx, "bob", "p", "key-12345", "fp"); err != nil {
		t.Fatal(err)
	}
	saves := be.saves
	if err := s.deleteUser(ctx, "alice"); err != nil || be.saves != saves {
		t.Errorf("a user without keys: %v (%d writes)", err, be.saves-saves)
	}
	if err := s.deleteUser(ctx, "bob"); err != nil || be.saves != saves+1 {
		t.Errorf("a user with keys: %v", err)
	}
}

func TestC4AIB_AdoptBindings(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	s, _ := c4aibStore(t, mem)
	if err := s.setUser(ctx, "alice", "p", "key-12345", "old"); err != nil {
		t.Fatal(err)
	}
	// Keys stored before bindings existed have no binding entry.
	snap, _ := mem.Load(ctx)
	data := map[string][]byte{}
	for k, v := range snap.Data {
		if !strings.HasPrefix(k, entryBindPfx) {
			data[k] = v
		}
	}
	if err := mem.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	// "q" has no key at all: it is left alone.
	err := s.adoptBindings(ctx, map[string]string{"gone": "fp0"}, map[string]map[string]string{"alice": {"p": "fp1", "q": "fp2"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.load(ctx)
	if err != nil || got.userBind["alice"]["p"] != "fp1" || got.userBind["alice"]["q"] != "" || len(got.sharedBind) != 0 {
		t.Errorf("%+v %v", got, err)
	}
}

// ---- state.go ----

func TestC4AIB_StateKeepsTheFilesPrometheusSecret(t *testing.T) {
	pc := testPromConfig("http://prom:9090")
	pc.Auth.Type = PromAuthBearer
	pc.secret = "file-token-1234"
	file := &Config{Metrics: MetricsConfig{Prometheus: pc}}
	if st := fileState(file); st.promSecret != (keyRef{"file-token-1234", SourceFile}) {
		t.Errorf("fileState: %+v", st.promSecret)
	}
	// With nothing stored on the web, the file's secret serves the same server.
	if st := buildState(file, stored{}, nil, false); st.promSecret != (keyRef{"file-token-1234", SourceFile}) || st.stalePromSecret {
		t.Errorf("buildState: %+v", st.promSecret)
	}
}

func TestC4AIB_UnboundKeysOfUsers(t *testing.T) {
	cfg := &Config{Providers: []ProviderConfig{{ID: "p", Type: "openai"}, {ID: "q", Type: "openai"}}}
	web := stored{
		shared:   map[string]string{"p": "k1"},
		user:     map[string]map[string]string{"alice": {"p": "k2", "q": "k3"}, "bob": {"p": "k4"}},
		userBind: map[string]map[string]string{"bob": {"p": "fp"}},
	}
	shared, user := unbound(web, cfg)
	if shared["p"] != providerFP(&cfg.Providers[0]) || len(shared) != 1 {
		t.Errorf("shared: %v", shared)
	}
	if len(user) != 1 || user["alice"]["p"] != providerFP(&cfg.Providers[0]) || user["alice"]["q"] != providerFP(&cfg.Providers[1]) {
		t.Errorf("user: %v", user)
	}
}
