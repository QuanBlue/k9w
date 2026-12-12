package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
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

type captureSystemProvider struct {
	mu      sync.Mutex
	systems []string
}

func (p *captureSystemProvider) Complete(_ context.Context, req ai.Request, onText func(string)) (*ai.Response, error) {
	p.mu.Lock()
	p.systems = append(p.systems, req.System)
	p.mu.Unlock()
	if onText != nil {
		onText("ok")
	}
	return &ai.Response{Message: ai.Message{Role: ai.RoleAssistant, Text: "ok"}, Stop: ai.StopEnd}, nil
}

func (p *captureSystemProvider) lastSystem() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.systems) == 0 {
		return ""
	}
	return p.systems[len(p.systems)-1]
}

type toggleFailBackend struct {
	store.Backend
	mu  sync.Mutex
	err error
}

func (b *toggleFailBackend) Load(ctx context.Context) (store.Snapshot, error) {
	b.mu.Lock()
	err := b.err
	b.mu.Unlock()
	if err != nil {
		return store.Snapshot{}, err
	}
	return b.Backend.Load(ctx)
}

func TestAppWiresAILanguagePrefForPrivateAndGroupTelegram(t *testing.T) {
	ctx := t.Context()
	primaryKube, _, _ := secretKubeServer(t, "lang")
	prov := &captureSystemProvider{}
	pb := &toggleFailBackend{Backend: store.NewMemoryBackend()}

	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	cfg, err := config.Load([]string{
		"--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url", origin, "--listen", addr,
		"--feature-ai",
	}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: primaryKube.URL}, "primary", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(ctx, cfg, Deps{
		Factory: f, UsersBackend: store.NewMemoryBackend(), PrefsBackend: pb, KeysBackend: store.NewMemoryBackend(),
		ClusterTest: fakeClusterTest, Now: time.Now, PasswordParams: cheap, Version: "v0.0.0-test",
		AIConfig: testAIConfig(t), AIProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	openPrimary(t, a, cfg.Groups)

	ga := groupAssistant{cfg: cfg, reg: a.Clusters, ai: a.ai}
	alice := kube.Identity{Username: "alice", Groups: []string{"k9w:super-admin"}}

	// 1. Unset pref -> default English in private chat.
	ga.Ask(ctx, alerts.Question{Cluster: clusters.DefaultID, PrivateUser: &alice, Text: "status?"})
	if got := prov.lastSystem(); got != ai.SystemPrompt {
		t.Fatalf("unset private chat prompt = %q, want default English", got)
	}

	// 2. Synced pref "vi" -> Vietnamese instruction in private chat.
	if err := a.prefs.Put(ctx, "alice", prefs.Prefs{prefs.KeyAILanguage: ai.LangVietnamese}); err != nil {
		t.Fatal(err)
	}
	ga.Ask(ctx, alerts.Question{Cluster: clusters.DefaultID, PrivateUser: &alice, Text: "status?"})
	if got := prov.lastSystem(); got != ai.SystemPromptFor(ai.LangVietnamese) {
		t.Fatalf("vi private chat prompt = %q, want Vietnamese", got)
	}

	// 3. Group chat, asker not paired -> same-as-question (auto).
	ga.Ask(ctx, alerts.Question{Cluster: clusters.DefaultID, Identity: alerts.GroupIdentity{Role: alerts.RoleViewer}, Text: "status?"})
	if got := prov.lastSystem(); got != ai.SystemPromptFor(ai.LangAuto) {
		t.Fatalf("group chat prompt = %q, want auto", got)
	}
	// 3b. Group chat, asker paired with alice (pref vi) -> Vietnamese, e.g. for an "Ask AI" button.
	ga.Ask(ctx, alerts.Question{Cluster: clusters.DefaultID, Identity: alerts.GroupIdentity{Role: alerts.RoleViewer}, Text: "status?", LanguageUser: "alice"})
	if got := prov.lastSystem(); got != ai.SystemPromptFor(ai.LangVietnamese) {
		t.Fatalf("paired group asker prompt = %q, want Vietnamese", got)
	}
	// 3c. Paired asker without a pref -> still auto.
	ga.Ask(ctx, alerts.Question{Cluster: clusters.DefaultID, Identity: alerts.GroupIdentity{Role: alerts.RoleViewer}, Text: "status?", LanguageUser: "bob"})
	if got := prov.lastSystem(); got != ai.SystemPromptFor(ai.LangAuto) {
		t.Fatalf("paired group asker without pref prompt = %q, want auto", got)
	}
	// 3d. Mattermost-compatible channel and private DM follow the exact same language rules.
	ga.Ask(ctx, alerts.Question{Cluster: clusters.DefaultID, Channel: alerts.ChannelMattermost, PrivateUser: &alice, Text: "status?"})
	if got := prov.lastSystem(); got != ai.SystemPromptFor(ai.LangVietnamese) {
		t.Fatalf("MM private chat prompt = %q, want Vietnamese", got)
	}
	ga.Ask(ctx, alerts.Question{Cluster: clusters.DefaultID, Channel: alerts.ChannelMattermost, Identity: alerts.GroupIdentity{Role: alerts.RoleViewer}, Text: "status?", LanguageUser: "alice"})
	if got := prov.lastSystem(); got != ai.SystemPromptFor(ai.LangVietnamese) {
		t.Fatalf("MM paired channel asker prompt = %q, want Vietnamese", got)
	}
	ga.Ask(ctx, alerts.Question{Cluster: clusters.DefaultID, Channel: alerts.ChannelMattermost, Identity: alerts.GroupIdentity{Role: alerts.RoleViewer}, Text: "status?"})
	if got := prov.lastSystem(); got != ai.SystemPromptFor(ai.LangAuto) {
		t.Fatalf("MM unpaired channel asker prompt = %q, want auto", got)
	}

	// 4. Prefs store read error -> logs warning and falls back cleanly to default English.
	pb.mu.Lock()
	pb.err = errors.New("prefs store unavailable")
	pb.mu.Unlock()
	ga.Ask(ctx, alerts.Question{Cluster: clusters.DefaultID, PrivateUser: &alice, Text: "status?"})
	if got := prov.lastSystem(); got != ai.SystemPrompt {
		t.Fatalf("prefs error fallback prompt = %q, want default English", got)
	}
}
