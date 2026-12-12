package alerts

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

type perClusterFakeAI struct {
	mu      sync.Mutex
	enabled map[string]bool
	models  map[string][]string
	asked   []Question
}

func (a *perClusterFakeAI) Ask(_ context.Context, q Question) Answer {
	a.mu.Lock()
	a.asked = append(a.asked, q)
	a.mu.Unlock()
	return Answer{Conv: "c1", Text: "answer for " + q.Cluster}
}

func (a *perClusterFakeAI) Models() []string { return []string{"p/m1", "p/m2"} }

func (a *perClusterFakeAI) ModelsFor(cluster string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.models[cluster])
}

func (a *perClusterFakeAI) EnabledFor(cluster string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.enabled[cluster]
}

func (a *perClusterFakeAI) Forget(context.Context, string) error { return nil }

func TestTelegramHonoursPerClusterAIPolicy(t *testing.T) {
	ctx := context.Background()
	tg := newFakeTelegram(t)
	mem := store.NewMemoryBackend()
	rec := &auditRecorder{}
	ai := &perClusterFakeAI{
		enabled: map[string]bool{"default": true, "prod": false},
		models:  map[string][]string{"default": {"p/m1"}, "prod": {}},
	}
	svc, err := New(Options{
		Backend:    mem,
		TokenKey:   make([]byte, store.KeySize),
		APIBase:    tg.URL,
		HTTPClient: tg.Client(),
		AI:         ai,
		Audit:      rec,
		Clusters: func() []ClusterInfo {
			return []ClusterInfo{
				{ID: "default", DisplayName: "Primary", Primary: true},
				{ID: "prod", DisplayName: "Prod"},
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Enable chat on both clusters.
	for _, cl := range []string{"default", "prod"} {
		if _, err := svc.PutSettings(ctx, cl, Settings{Chat: true, Identity: GroupIdentity{Role: "viewer"}}); err != nil {
			t.Fatal(err)
		}
	}
	// View reflects per-cluster AI policy and model allowlist.
	vDef, err := svc.View(ctx, "default")
	if err != nil || !vDef.AI || !slices.Equal(vDef.Models, []string{"p/m1"}) {
		t.Fatalf("default View = (%+v, %v)", vDef, err)
	}
	vProd, err := svc.View(ctx, "prod")
	if err != nil || vProd.AI || len(vProd.Models) != 0 {
		t.Fatalf("prod View = (%+v, %v), want AI=false Models=[]", vProd, err)
	}

	// Enqueue on prod (AI off for cluster) is denied immediately and audited as Denied.
	c, err := newClient(tg.URL, testToken, tg.Client())
	if err != nil {
		t.Fatal(err)
	}
	svc.enqueue(ctx, svc.tgMessenger(c), ask{cluster: "prod", chat: "-1001", replyTo: "7", user: tgUser{ID: 99, Username: "bob"}, text: "status?"})
	if len(svc.asks) != 0 {
		t.Fatalf("off cluster question was enqueued")
	}
	rec.mu.Lock()
	evs := slices.Clone(rec.events)
	rec.mu.Unlock()
	if len(evs) != 1 || evs[0].Outcome != audit.Denied || evs[0].Action != audit.TelegramQuestion {
		t.Fatalf("audit events = %+v, want 1 Denied TelegramQuestion", evs)
	}

	// answerOne also re-checks cluster AI policy if turned off while queued.
	if err := mutate(ctx, mem, clusterKey("prod", keyLink), func(l *Link) error {
		l.ChatID = -1001
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	svc.answerOne(ctx, ask{cluster: "prod", chat: "-1001", user: tgUser{ID: 99}, text: "queued?"})
	ai.mu.Lock()
	asked := len(ai.asked)
	ai.mu.Unlock()
	if asked != 0 {
		t.Fatalf("answerOne called AI on off cluster: %d calls", asked)
	}

	// A paired person in private chat is held to the same policy.
	private := ask{cluster: "prod", chat: "99", user: tgUser{ID: 99}, text: "status?", private: true, username: "bob"}
	svc.enqueue(ctx, svc.tgMessenger(c), private)
	if len(svc.asks) != 0 {
		t.Fatal("a private question of an off cluster was enqueued")
	}
	if svc.aiOnFor("prod") || !svc.aiOnFor("default") {
		t.Fatal("aiOnFor does not follow the cluster")
	}
}
