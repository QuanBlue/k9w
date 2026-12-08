package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

type panicProvider struct{}

func (panicProvider) Complete(context.Context, Request, func(string)) (*Response, error) {
	panic("boom in provider")
}

type simpleProvider struct{ text string }

func (p simpleProvider) Complete(_ context.Context, _ Request, onText func(string)) (*Response, error) {
	if onText != nil {
		onText(p.text)
	}
	return &Response{Message: Message{Role: RoleAssistant, Text: p.text}, Stop: StopEnd}, nil
}

type conflictOnSaveBackend struct {
	inner store.Backend
	bump  atomic.Bool
}

func (b *conflictOnSaveBackend) Load(ctx context.Context) (store.Snapshot, error) {
	return b.inner.Load(ctx)
}

func (b *conflictOnSaveBackend) Save(ctx context.Context, snap store.Snapshot, data map[string][]byte) error {
	if b.bump.Load() {
		// Simulate another replica bumping every conversation's Seq in the shard
		// before our Save lands, then return store.ErrConflict so change retries
		// and sees cur.meta.Seq != base -> errConvConflict.
		cur, err := b.inner.Load(ctx)
		if err == nil {
			m := readShard(cur)
			next := make(map[string][]byte, len(cur.Data))
			for k, v := range cur.Data {
				next[k] = v
			}
			for id, e := range m {
				e.meta.Seq++
				if raw, err := e.encode(); err == nil {
					next[id] = raw
				}
			}
			_ = b.inner.Save(ctx, cur, next)
		}
		return store.ErrConflict
	}
	return b.inner.Save(ctx, snap, data)
}

type errOnLoadBackend struct {
	inner store.Backend
	fail  atomic.Bool
}

func (b *errOnLoadBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.fail.Load() {
		return store.Snapshot{}, errors.New("load failed")
	}
	return b.inner.Load(ctx)
}

func (b *errOnLoadBackend) Save(ctx context.Context, snap store.Snapshot, data map[string][]byte) error {
	return b.inner.Save(ctx, snap, data)
}

func TestAICover5(t *testing.T) {
	t.Run("URL query and fragment rejected", func(t *testing.T) {
		if err := checkBaseURL("https://api.example.com/v1?x=1", false); err == nil || !strings.Contains(err.Error(), "query") {
			t.Fatalf("checkBaseURL = %v", err)
		}
		if err := checkPromURL("https://prom.example.com?x=1"); err == nil || !strings.Contains(err.Error(), "query") {
			t.Fatalf("checkPromURL = %v", err)
		}
	})

	t.Run("agent enables right-sizing on home cluster", func(t *testing.T) {
		cfg, err := ParseConfig([]byte("providers:\n  - id: p\n    type: openai\n    apiKeyEnv: K\n    models:\n      - {id: m}\n"),
			func(string) string { return "key" }, func(string) ([]byte, error) { return nil, errors.New("no") })
		if err != nil {
			t.Fatal(err)
		}
		svc, err := NewService(Options{
			Config:      cfg,
			Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
			NewProvider: func(*ProviderConfig) (Provider, error) { return simpleProvider{text: "ok"}, nil },
			RightSizing: func(context.Context, kube.GVR, kube.Object) (string, error) { return "none", nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()
		var gotDone bool
		svc.Turn(context.Background(), kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}, netip.Addr{},
			json.RawMessage(`{"kind":"ask","model":"p/m","text":"check"}`), func(ev Event) bool {
				if ev.Ev == EvDone {
					gotDone = true
				}
				return true
			})
		if !gotDone {
			t.Fatal("turn did not finish")
		}
	})

	t.Run("PromQuery nil, no-secret, ok, http error and decode error", func(t *testing.T) {
		// No prometheus configured -> nil.
		cfgNone, err := ParseConfig([]byte("providers:\n  - id: p\n    type: openai\n    apiKeyEnv: K\n    models:\n      - {id: m}\n"),
			func(string) string { return "key" }, func(string) ([]byte, error) { return nil, errors.New("no") })
		if err != nil {
			t.Fatal(err)
		}
		svcNone, err := NewService(Options{
			Config:      cfgNone,
			Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
			NewProvider: func(*ProviderConfig) (Provider, error) { return simpleProvider{text: "ok"}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svcNone.Close()
		if q := svcNone.PromQuery(); q != nil {
			t.Fatal("expected nil PromQuery when unconfigured")
		}

		// Prometheus configured with bearer auth but missing secret -> promClient nil -> PromQuery nil.
		var mode atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch mode.Load() {
			case 0:
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"pod":"a"},"value":[1,"1.5"]}]}}`)
			case 1:
				w.WriteHeader(http.StatusInternalServerError)
				io.WriteString(w, `boom`)
			case 2:
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"status":"error","errorType":"bad_data","error":"bad expr"}`)
			}
		}))
		t.Cleanup(srv.Close)

		cfgBadCA := &Config{
			Providers: cfgNone.Providers,
			Metrics: MetricsConfig{Prometheus: &PrometheusConfig{
				URL:   srv.URL,
				Auth:  PrometheusAuth{Type: PromAuthNone},
				CAPEM: "not-a-pem",
			}},
		}
		svcBadCA, err := NewService(Options{
			Config:      cfgBadCA,
			Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
			NewProvider: func(*ProviderConfig) (Provider, error) { return simpleProvider{text: "ok"}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svcBadCA.Close()
		if q := svcBadCA.PromQuery(); q != nil {
			t.Fatal("expected nil PromQuery when promClient fails to build")
		}

		// Working Prometheus -> success, HTTP error, decode error.
		cfgOK := &Config{
			Providers: cfgNone.Providers,
			Metrics: MetricsConfig{Prometheus: &PrometheusConfig{
				URL:  srv.URL,
				Auth: PrometheusAuth{Type: PromAuthNone},
			}},
		}
		svcOK, err := NewService(Options{
			Config:         cfgOK,
			Reader:         func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
			NewProvider:    func(*ProviderConfig) (Provider, error) { return simpleProvider{text: "ok"}, nil },
			PromHTTPClient: srv.Client(),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svcOK.Close()
		q := svcOK.PromQuery()
		if q == nil {
			t.Fatal("expected non-nil PromQuery")
		}
		vals, err := q(context.Background(), "up")
		if err != nil || len(vals) != 1 || vals[0].Value != 1.5 {
			t.Fatalf("vals=%v err=%v", vals, err)
		}
		mode.Store(1)
		if _, err := q(context.Background(), "up"); err == nil {
			t.Fatal("expected HTTP error")
		}
		mode.Store(2)
		if _, err := q(context.Background(), "up"); err == nil {
			t.Fatal("expected decode error")
		}
	})

	t.Run("Rename refresh error and repeated conflict", func(t *testing.T) {
		cfg, err := ParseConfig([]byte("providers:\n  - id: p\n    type: openai\n    apiKeyEnv: K\n    models:\n      - {id: m}\n"),
			func(string) string { return "key" }, func(string) ([]byte, error) { return nil, errors.New("no") })
		if err != nil {
			t.Fatal(err)
		}
		id := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}

		// Refresh error.
		shardsErr := make([]store.Backend, store.ConvShards)
		errBacks := make([]*errOnLoadBackend, store.ConvShards)
		for i := range shardsErr {
			eb := &errOnLoadBackend{inner: store.NewMemoryBackend()}
			shardsErr[i], errBacks[i] = eb, eb
		}
		csErr, err := NewConvStore(shardsErr, bytes.Repeat([]byte{1}, store.KeySize), ConvFile, slog.New(slog.DiscardHandler), time.Now)
		if err != nil {
			t.Fatal(err)
		}
		svc1, err := NewService(Options{
			Config:      cfg,
			Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
			NewProvider: func(*ProviderConfig) (Provider, error) { return simpleProvider{text: "hi"}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc1.Close()
		svc1.SetConversations(csErr)
		for _, eb := range errBacks {
			eb.fail.Store(true)
		}
		if _, ok, err := svc1.Rename(id, "0123456789abcdef0123456789abcdef", "new"); !ok || err == nil {
			t.Fatalf("refresh err: ok=%v err=%v", ok, err)
		}

		// 3x conflict -> errConvConflict.
		shardsC := make([]store.Backend, store.ConvShards)
		cBacks := make([]*conflictOnSaveBackend, store.ConvShards)
		for i := range shardsC {
			cb := &conflictOnSaveBackend{inner: store.NewMemoryBackend()}
			shardsC[i], cBacks[i] = cb, cb
		}
		csC, err := NewConvStore(shardsC, bytes.Repeat([]byte{2}, store.KeySize), ConvFile, slog.New(slog.DiscardHandler), time.Now)
		if err != nil {
			t.Fatal(err)
		}
		svc2, err := NewService(Options{
			Config:      cfg,
			Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
			NewProvider: func(*ProviderConfig) (Provider, error) { return simpleProvider{text: "hi"}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc2.Close()
		svc2.SetConversations(csC)
		var convID2 string
		svc2.Turn(context.Background(), id, netip.Addr{}, json.RawMessage(`{"kind":"ask","model":"p/m","text":"hi"}`), func(ev Event) bool {
			if ev.Ev == EvConv {
				convID2 = ev.Conv
			}
			return true
		})
		if convID2 == "" {
			t.Fatal("Turn did not emit EvConv")
		}
		// Ensure the conversation is saved first so its seq is 1 in the shard.
		if _, ok, err := svc2.Rename(id, convID2, "saved"); !ok || err != nil {
			t.Fatalf("initial rename: ok=%v err=%v", ok, err)
		}
		for _, cb := range cBacks {
			cb.bump.Store(true)
		}
		if _, ok, err := svc2.Rename(id, convID2, "conflict"); !ok || !errors.Is(err, errConvConflict) {
			t.Fatalf("3x conflict: ok=%v err=%v", ok, err)
		}
	})

	t.Run("UsableModels, AskService fallback, truncation and panic recovery", func(t *testing.T) {
		id := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}

		// Anthropic without key -> UsableModels skips it, AskService says no model ready.
		cfgNoKey := &Config{
			Providers: []ProviderConfig{{ID: "a", Type: "anthropic", Models: []ModelConfig{{ID: "claude"}}}},
		}
		svcNoKey, err := NewService(Options{
			Config:      cfgNoKey,
			Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
			NewProvider: func(*ProviderConfig) (Provider, error) { return simpleProvider{text: "ok"}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svcNoKey.Close()
		if ms := svcNoKey.UsableModels("alice"); len(ms) != 0 {
			t.Fatalf("UsableModels = %v", ms)
		}
		ans := svcNoKey.AskService(context.Background(), ServiceQuestion{Identity: id, Reader: &fakeReader{}, Text: "hi"})
		if !strings.Contains(ans.Text, "No model") {
			t.Fatalf("ans = %+v", ans)
		}

		// Usable model: fallback when requested model unknown + text > MaxTextRunes truncated.
		cfgOne, err := ParseConfig([]byte("providers:\n  - id: p\n    type: openai\n    apiKeyEnv: K\n    models:\n      - {id: m}\n"),
			func(string) string { return "key" }, func(string) ([]byte, error) { return nil, errors.New("no") })
		if err != nil {
			t.Fatal(err)
		}
		svcOne, err := NewService(Options{
			Config:      cfgOne,
			Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
			NewProvider: func(*ProviderConfig) (Provider, error) { return simpleProvider{text: "done"}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svcOne.Close()
		longText := strings.Repeat("a", MaxTextRunes+10)
		ans2 := svcOne.AskService(context.Background(), ServiceQuestion{
			Identity: id, Reader: &fakeReader{}, Model: "nonexistent/model", Text: longText,
		})
		if ans2.Text != "done" {
			t.Fatalf("ans2 = %+v", ans2)
		}

		// Panic inside provider is recovered by serviceTurnOnce.
		svcPanic, err := NewService(Options{
			Config:      cfgOne,
			Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
			NewProvider: func(*ProviderConfig) (Provider, error) { return panicProvider{}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svcPanic.Close()
		ans3 := svcPanic.AskService(context.Background(), ServiceQuestion{
			Identity: id, Reader: &fakeReader{}, Model: "p/m", Text: "boom",
		})
		if !strings.Contains(ans3.Text, noteInternal) {
			t.Fatalf("panic ans = %+v", ans3)
		}
	})
}
