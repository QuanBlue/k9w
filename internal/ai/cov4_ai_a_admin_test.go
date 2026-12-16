package ai

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

const c4AIAKey = "sk-abcdefghijklmnop"

type c4AIAAdminEnv struct {
	adm   *Admin
	svc   *Service
	st    *Store
	b     store.Backend
	key   []byte
	log   *c4AIALog
	provs *keyedProvs
}

// c4AIANewAdmin builds a Service and an Admin over b with file as the file
// configuration (nil: none).
func c4AIANewAdmin(t *testing.T, b store.Backend, file *Config, mod func(*Options)) *c4AIAAdminEnv {
	t.Helper()
	e := &c4AIAAdminEnv{b: b, key: newKey(t), log: &c4AIALog{}, provs: &keyedProvs{}}
	lg := slog.New(slog.NewTextHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	start := file
	if start == nil {
		start = EmptyConfig()
	}
	o := Options{
		Config:      start,
		Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
		Logger:      lg,
		NewProvider: e.provs.New,
	}
	if mod != nil {
		mod(&o)
	}
	svc, err := NewService(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	st, err := NewStore(b, e.key, lg)
	if err != nil {
		t.Fatal(err)
	}
	e.svc, e.st = svc, st
	e.adm = NewAdmin(context.Background(), AdminOptions{Service: svc, File: file, FilePath: "/etc/k9w/ai.yaml", Store: st,
		Groups: func() []string { return testAllowlist }, Logger: lg})
	return e
}

// c4AIAFlaky is a memory store that fails reads and writes on demand.
type c4AIAFlaky struct {
	*c4AIAHook
	loads     atomic.Int32
	failLoads atomic.Bool
	failFrom  atomic.Int32 // fail every Load from this count on (0: off)
	saveErr   atomic.Pointer[error]
}

func c4AIANewFlaky() *c4AIAFlaky {
	f := &c4AIAFlaky{c4AIAHook: &c4AIAHook{Backend: store.NewMemoryBackend()}}
	f.load = func(ctx context.Context) (store.Snapshot, error) {
		n := f.loads.Add(1)
		if f.failLoads.Load() || (f.failFrom.Load() > 0 && n >= f.failFrom.Load()) {
			return store.Snapshot{}, errStoreDown
		}
		return f.Backend.Load(ctx)
	}
	f.save = func(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
		if p := f.saveErr.Load(); p != nil {
			return *p
		}
		return f.Backend.Save(ctx, base, data)
	}
	return f
}

func TestC4AIA_AdminWithAServiceButNoStore(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(Options{Config: EmptyConfig(), Reader: func(kube.Identity) (Reader, error) { return &fakeReader{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	// No group source, no logger, no clock and no store: the defaults apply.
	a := NewAdmin(ctx, AdminOptions{Service: svc})
	v := a.View(ctx)
	if v.Groups == nil || len(v.Groups) != 0 || v.Writable || !strings.Contains(v.StoreProblem, "no store for the assistant settings") {
		t.Fatalf("view: %+v", v)
	}
	if err := a.Reload(ctx); err != nil {
		t.Fatalf("reload without a store: %v", err)
	}
	if _, err := a.UserKeys("alice"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("user keys: %v", err)
	}
	if err := a.DeleteUserKey(ctx, "alice", "p"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("delete user key: %v", err)
	}
	if err := a.DeleteUser(ctx, "alice"); err != nil {
		t.Errorf("delete user: %v", err)
	}
}

func TestC4AIA_AdminKeyInputIsChecked(t *testing.T) {
	ctx := context.Background()
	e := c4AIANewAdmin(t, store.NewMemoryBackend(), fileProv("http://llm.example/v1"), nil)
	if err := e.adm.SetSharedKey(ctx, "p", "bad\nkey"); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("a key with a line break: %v", err)
	}
	if err := e.adm.SetUserKey(ctx, "not a user!", "p", c4AIAKey); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("odd user name: %v", err)
	}
	if err := e.adm.SetUserKey(ctx, "alice", "p", ""); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("an empty personal key: %v", err)
	}
	if err := e.adm.DeleteUserKey(ctx, "alice", "nope"); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("unknown provider: %v", err)
	}
}

func TestC4AIA_AdminStoreFailures(t *testing.T) {
	ctx := context.Background()
	f := c4AIANewFlaky()
	f.failLoads.Store(true)
	// The start does not stop on a store that cannot be read.
	e := c4AIANewAdmin(t, f, fileProv("http://llm.example/v1"), nil)
	if !strings.Contains(e.log.String(), "cannot read the stored assistant settings; using the file configuration") {
		t.Errorf("log: %s", e.log.String())
	}
	if err := e.adm.Reload(ctx); !errors.Is(err, errStoreDown) {
		t.Errorf("reload: %v", err)
	}
	v := e.adm.View(ctx)
	if v.Source != SourceFile || len(v.Config.Providers) != 1 {
		t.Errorf("view while the store is down: %+v", v.Source)
	}
	for name, err := range map[string]error{
		"write":       e.adm.SetSharedKey(ctx, "p", c4AIAKey),
		"delete user": e.adm.DeleteUser(ctx, "alice"),
	} {
		if !errors.Is(err, errStoreDown) || !strings.HasPrefix(err.Error(), "ai store: ") {
			t.Errorf("%s: %v", name, err)
		}
	}

	// The store fails after the change is written: the caller hears of it.
	f.failLoads.Store(false)
	f.failFrom.Store(f.loads.Load() + 3) // reload, the write's own read, then the reload after it
	if err := e.adm.SetSharedKey(ctx, "p", c4AIAKey); !errors.Is(err, errStoreDown) {
		t.Errorf("reload after the write: %v", err)
	}
	f.failFrom.Store(0)

	// A store that always conflicts gives up with the package's own error.
	conflict := error(store.ErrConflict)
	f.saveErr.Store(&conflict)
	if err := e.adm.SetSharedKey(ctx, "p", c4AIAKey); !errors.Is(err, ErrStoreConflict) {
		t.Errorf("conflict: %v", err)
	}
	doc, err := DecodeDoc([]byte(provDoc("http://llm.example/v1", true, "openai")))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.adm.PutConfig(ctx, doc); !errors.Is(err, ErrStoreConflict) {
		t.Errorf("put: %v", err)
	}
	if got := storeErr(ErrStoreConflict); got != ErrStoreConflict {
		t.Errorf("storeErr: %v", got)
	}
}

func TestC4AIA_StoredConfigurationThatIsInvalidIsIgnored(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bad := `{"providers":[{"id":"BAD ID","type":"openai","baseURL":"http://x.example/v1","allowInsecure":true,"models":[{"id":"m"}]}]}`
	if err := b.Save(ctx, snap, map[string][]byte{entryConfig: []byte(bad)}); err != nil {
		t.Fatal(err)
	}
	e := c4AIANewAdmin(t, b, fileProv("http://llm.example/v1"), nil)
	if !strings.Contains(e.log.String(), "stored assistant configuration is invalid; disabling assistant access") {
		t.Errorf("log: %s", e.log.String())
	}
	// Fail closed: never silently fall back to the file configuration's providers.
	v := e.adm.View(ctx)
	if v.Source != SourceWeb || len(v.Config.Providers) != 0 || v.ConfigWarning == "" {
		t.Errorf("view should fail closed: source=%s providers=%+v warning=%q", v.Source, v.Config.Providers, v.ConfigWarning)
	}
}

// seedLegacyKeys stores a shared key and a personal key the way an older k9w
// did: with no record of the endpoint they were entered for.
func c4AIASeedLegacyKeys(t *testing.T, b store.Backend, key []byte) {
	t.Helper()
	ctx := context.Background()
	st, err := NewStore(b, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.setShared(ctx, "p", c4AIAKey, "x"); err != nil {
		t.Fatal(err)
	}
	if err := st.setUser(ctx, "alice", "p", c4AIAKey, "x"); err != nil {
		t.Fatal(err)
	}
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{}
	for k, v := range snap.Data {
		if !strings.HasPrefix(k, entryBindPfx) {
			data[k] = v
		}
	}
	if err := b.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
}

func c4AIAEntries(t *testing.T, b store.Backend) []string {
	t.Helper()
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return sortedNames(snap.Data)
}

// newAdmin on a store with keys that predate the endpoint record: the first
// start records it.
func TestC4AIA_AdminAdoptsTheEndpointOfLegacyKeys(t *testing.T) {
	ctx := context.Background()
	f := c4AIANewFlaky()
	e0 := c4AIANewAdmin(t, f, nil, nil) // only to get a key
	c4AIASeedLegacyKeys(t, f, e0.key)

	// A store that cannot be written: the keys stay unbound and the start goes on.
	failing := error(errStoreDown)
	f.saveErr.Store(&failing)
	_ = NewAdmin(ctx, AdminOptions{Service: e0.svc, File: fileProv("http://llm.example/v1"), Store: e0.st,
		Groups: func() []string { return testAllowlist }, Logger: slog.New(slog.NewTextHandler(e0.log, nil))})
	if !strings.Contains(e0.log.String(), "cannot record the endpoint of the stored API keys") {
		t.Errorf("log: %s", e0.log.String())
	}
	if slices.ContainsFunc(c4AIAEntries(t, f), func(n string) bool { return strings.HasPrefix(n, entryBindPfx) }) {
		t.Error("a binding was written by a failing store")
	}

	// A working store: both keys are bound to the endpoint they apply to.
	f.saveErr.Store(nil)
	file := fileProv("http://llm.example/v1")
	a := NewAdmin(ctx, AdminOptions{Service: e0.svc, File: file, Store: e0.st, Groups: func() []string { return testAllowlist }})
	want := providerFP(&file.Providers[0])
	if a.cur.sharedBind["p"] != want || a.cur.userBind["alice"]["p"] != want {
		t.Errorf("bindings in memory: %v %v", a.cur.sharedBind, a.cur.userBind)
	}
	names := c4AIAEntries(t, f)
	if !slices.Contains(names, bindEntry(sharedEntry("p"))) || !slices.Contains(names, bindEntry(userEntry("alice", "p"))) {
		t.Errorf("entries: %v", names)
	}
}

func TestC4AIA_ViewShowsAStalePrometheusSecret(t *testing.T) {
	ctx := context.Background()
	e := newAdminEnv(t, nil)
	e.put(`{"providers":[{"id":"p","type":"openai","baseURL":"http://llm:1/v1","allowInsecure":true,"models":[{"id":"m"}]}],
"metrics":{"prometheus":{"url":"https://prom:9090","authType":"basic","username":"ops","timeout":"10s"}}}`)
	if v := e.adm.View(ctx); v.MetricsSecret != SourceNone {
		t.Fatalf("before: %q", v.MetricsSecret)
	}
	// A secret entered for another server is kept but not used.
	if err := e.adm.store.setPromSecret(ctx, "pw-1234567890", "prometheus/other"); err != nil {
		t.Fatal(err)
	}
	if v := e.adm.View(ctx); v.MetricsSecret != SourceStale {
		t.Fatalf("after: %q", v.MetricsSecret)
	}
}

type c4AIAFailingProv struct{ err error }

func (p c4AIAFailingProv) Complete(context.Context, Request, func(string)) (*Response, error) {
	return nil, p.err
}

func TestC4AIA_CheckReportsAProviderThatFails(t *testing.T) {
	ctx := context.Background()
	t.Run("answers with an error", func(t *testing.T) {
		e := c4AIANewAdmin(t, store.NewMemoryBackend(), fileProv("http://llm.example/v1"), func(o *Options) {
			o.NewProvider = func(*ProviderConfig) (Provider, error) {
				return c4AIAFailingProv{&ProviderError{Code: "auth", Status: 401, Message: "bad key " + c4AIAKey}}, nil
			}
		})
		res, err := e.adm.Check(ctx, "p", "m")
		if err != nil || res.OK || res.Error != "auth (HTTP 401 Unauthorized): the provider refused the key" {
			t.Fatalf("%+v %v", res, err)
		}
		if strings.Contains(e.log.String(), c4AIAKey) {
			t.Error("the key is in the log")
		}
	})
	t.Run("cannot be built", func(t *testing.T) {
		e := c4AIANewAdmin(t, store.NewMemoryBackend(), fileProv("http://llm.example/v1"), nil)
		e.svc.opt.NewProvider = func(*ProviderConfig) (Provider, error) { return nil, errors.New("no adapter") }
		res, err := e.adm.Check(ctx, "p", "m")
		if err != nil || res.OK || res.Error != "the provider is not set up correctly" {
			t.Fatalf("%+v %v", res, err)
		}
	})
}

func TestC4AIA_ListModelsFailureIsLoggedWithoutDetail(t *testing.T) {
	e := c4AIANewAdmin(t, store.NewMemoryBackend(), nil, nil)
	_, err := e.adm.ListModels(context.Background(), ModelsQuery{Type: "bogus", ProviderID: "p"})
	var me *ModelsError
	if !errors.As(err, &me) || !me.Invalid {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(e.log.String(), "ai model list failed") {
		t.Errorf("log: %s", e.log.String())
	}
}
