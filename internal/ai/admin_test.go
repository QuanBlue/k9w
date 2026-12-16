package ai

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// ---- harness ----

// modelCall is one model call as the fake provider saw it.
type modelCall struct{ provider, model, key string }

// keyedProvs is a NewProvider factory whose providers answer "ok" and record
// the key they were built with. A gate, when set, holds every call until it
// is closed; entered gets one value per call that reached the gate.
type keyedProvs struct {
	mu      sync.Mutex
	calls   []modelCall
	builds  []modelCall
	gate    chan struct{}
	entered chan struct{}
}

type keyedProv struct {
	f   *keyedProvs
	pc  ProviderConfig
	key string
}

func (f *keyedProvs) New(pc *ProviderConfig) (Provider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.builds = append(f.builds, modelCall{pc.ID, "", pc.key})
	return &keyedProv{f: f, pc: *pc, key: pc.key}, nil
}

func (p *keyedProv) Complete(ctx context.Context, req Request, on func(string)) (*Response, error) {
	p.f.mu.Lock()
	p.f.calls = append(p.f.calls, modelCall{p.pc.ID, req.Model, p.key})
	gate, entered := p.f.gate, p.f.entered
	p.f.mu.Unlock()
	if gate != nil {
		entered <- struct{}{}
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if on != nil {
		on("ok")
	}
	return &Response{Message: Message{Role: RoleAssistant, Text: "ok"}, Stop: StopEnd, Usage: Usage{InputTokens: 10, OutputTokens: 5}}, nil
}

func (f *keyedProvs) lastCall(t *testing.T) modelCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("no model call")
	}
	return f.calls[len(f.calls)-1]
}

type adminEnv struct {
	t *testing.T
	// allow is the live group allowlist the Admin reads; a test changes it
	// like the groups API does.
	allow []string
	svc   *Service
	adm   *Admin
	b     *store.MemoryBackend
	provs *keyedProvs
	logs  *bytes.Buffer
	logMu *sync.Mutex
	key   []byte
}

type lockedWriter struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func newKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, store.KeySize)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

// newAdminEnv builds a Service and its Admin over an in-memory store. file
// is the --ai-config configuration (nil: none).
func newAdminEnv(t *testing.T, file *Config) *adminEnv {
	t.Helper()
	e := &adminEnv{t: t, allow: slices.Clone(testAllowlist), b: store.NewMemoryBackend(), provs: &keyedProvs{}, logs: &bytes.Buffer{}, logMu: &sync.Mutex{}, key: newKey(t)}
	log := slog.New(slog.NewTextHandler(lockedWriter{e.logMu, e.logs}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	start := file
	if start == nil {
		start = EmptyConfig()
	}
	svc, err := NewService(Options{
		Config:      start,
		Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
		Logger:      log,
		NewProvider: e.provs.New,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	st, err := NewStore(e.b, e.key, log)
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	e.adm = NewAdmin(context.Background(), AdminOptions{Service: svc, File: file, FilePath: "/etc/k9w/ai.yaml", Store: st, Groups: func() []string { return e.allow }, Logger: log})
	return e
}

func (e *adminEnv) log() string {
	e.logMu.Lock()
	defer e.logMu.Unlock()
	return e.logs.String()
}

func (e *adminEnv) put(doc string) {
	e.t.Helper()
	d, err := DecodeDoc([]byte(doc))
	if err != nil {
		e.t.Fatal(err)
	}
	if _, _, err := e.adm.PutConfig(context.Background(), d); err != nil {
		e.t.Fatal(err)
	}
}

func (e *adminEnv) entries() []string {
	e.t.Helper()
	var out []string
	for _, n := range e.allEntries() {
		if !strings.HasPrefix(n, entryBindPfx) {
			out = append(out, n)
		}
	}
	return out
}

// allEntries is entries with the endpoint records of the keys.
func (e *adminEnv) allEntries() []string {
	e.t.Helper()
	snap, err := e.b.Load(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return sortedNames(snap.Data)
}

// turn runs one turn and returns its closing event.
func (e *adminEnv) turn(id kube.Identity, model string) Event {
	e.t.Helper()
	b, _ := json.Marshal(ClientTurn{Model: model, Kind: TurnAsk, Text: "why"})
	var done Event
	e.svc.Turn(context.Background(), id, testIP, b, func(ev Event) bool {
		if ev.Ev == EvDone {
			done = ev
		}
		return true
	})
	return done
}

const twoProviders = `{"providers":[
	{"id":"claude","type":"anthropic","allowUserKeys":true,"models":[{"id":"opus"}]},
	{"id":"local","type":"openai","baseURL":"http://ollama:11434/v1","allowInsecure":true,"models":[{"id":"qwen"}]}
]}`

// ---- crypto ----

func TestStoreKeysAreBoundToTheirEntry(t *testing.T) {
	const secret = "sk-ant-api03-alice-own-key-0123456789"
	e := newAdminEnv(t, nil)
	e.put(twoProviders)
	ctx := context.Background()
	if err := e.adm.SetUserKey(ctx, "alice", "claude", secret); err != nil {
		t.Fatal(err)
	}
	snap, _ := e.b.Load(ctx)
	sealed := snap.Data[userEntry("alice", "claude")]
	if len(sealed) == 0 || bytes.Contains(sealed, []byte(secret)) {
		t.Fatal("the key is not stored sealed")
	}
	st, _ := NewStore(e.b, e.key, nil)
	got, err := st.load(ctx)
	if err != nil || got.user["alice"]["claude"] != secret {
		t.Fatalf("round trip: %v %v", got.user, err)
	}

	// The same bytes under another user's entry, as a shared key, or for
	// another provider do not open; each counts as no key, with a warning
	// naming the entry and never the content.
	for _, moved := range []string{userEntry("bob", "claude"), sharedEntry("claude"), userEntry("alice", "local")} {
		t.Run(moved, func(t *testing.T) {
			data := map[string][]byte{}
			for k, v := range snap.Data {
				data[k] = v
			}
			data[moved] = sealed
			mb := store.NewMemoryBackend()
			if err := mb.Save(ctx, store.Snapshot{Version: "0"}, data); err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			s2, _ := NewStore(mb, e.key, slog.New(slog.NewTextHandler(&logs, nil)))
			got, err := s2.load(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got.user["alice"]["claude"] != secret {
				t.Fatal("the original entry no longer opens")
			}
			u, p, ok := parseUserEntry(moved)
			if (ok && got.user[u][p] != "") || (!ok && got.shared["claude"] != "") {
				t.Fatal("a moved key opened")
			}
			if !strings.Contains(logs.String(), moved) || strings.Contains(logs.String(), secret) {
				t.Fatalf("log %q", logs.String())
			}
		})
	}

	// Another encryption key: everything counts as unset, the start goes on.
	s3, _ := NewStore(e.b, newKey(t), nil)
	adm := NewAdmin(ctx, AdminOptions{Store: s3, Groups: func() []string { return testAllowlist }})
	if v := adm.View(ctx); v.Source != SourceWeb || len(v.UserKeys) != 0 {
		t.Fatalf("view %+v", v)
	}
}

func TestParseUserEntry(t *testing.T) {
	for _, tt := range []struct {
		in, user, provider string
		ok                 bool
	}{
		{"ukey.alice.claude", "alice", "claude", true},
		{"ukey.a.b.c.claude", "a.b.c", "claude", true},
		{"ukey.alice.", "", "", false},
		{"ukey..claude", "", "", false},
		{"ukey.alice", "", "", false},
		{"key.claude", "", "", false},
	} {
		u, p, ok := parseUserEntry(tt.in)
		if u != tt.user || p != tt.provider || ok != tt.ok {
			t.Errorf("%q: %q %q %v", tt.in, u, p, ok)
		}
	}
}

func TestCleanKey(t *testing.T) {
	for _, tt := range []struct {
		in string
		ok bool
	}{
		{"  sk-abc \n", true}, {"", false}, {"   ", false}, {strings.Repeat("a", 512), true},
		{strings.Repeat("a", 513), false}, {"sk\x00x", false}, {"ключ", false},
	} {
		k, err := CleanKey(tt.in)
		if (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrInvalidKey)) {
			t.Errorf("%q: %v", tt.in, err)
		}
		if err == nil && k != strings.TrimSpace(tt.in) {
			t.Errorf("%q: not trimmed", tt.in)
		}
		if err != nil && err.Error() != ErrInvalidKey.Error() {
			t.Errorf("%q: the error says more than the fixed message: %v", tt.in, err)
		}
	}
}

// ---- resolution ----

func TestKeyResolutionOrder(t *testing.T) {
	file := &Config{Providers: []ProviderConfig{
		{ID: "a", Type: "anthropic", AllowUserKeys: true, key: "file-a", Models: []ModelConfig{{ID: "m"}}},
		{ID: "b", Type: "anthropic", key: "file-b", Models: []ModelConfig{{ID: "m"}}},
	}}
	web := &Config{Providers: []ProviderConfig{
		{ID: "a", Type: "anthropic", AllowUserKeys: true, Models: []ModelConfig{{ID: "m"}}},
		{ID: "b", Type: "anthropic", Models: []ModelConfig{{ID: "m"}}},
		{ID: "c", Type: "anthropic", AllowUserKeys: true, Models: []ModelConfig{{ID: "m"}}},
		{ID: "d", Type: "openai", Models: []ModelConfig{{ID: "m"}}},
	}}
	stored := stored{
		shared: map[string]string{"b": "web-b", "c": "web-c"},
		user:   map[string]map[string]string{"alice": {"a": "alice-a", "b": "alice-b", "c": "alice-c"}},
	}
	tests := []struct {
		name, provider, user string
		cfg                  *Config
		userKeys             bool
		key, kind            string
		usable               bool
	}{
		{"own key first", "a", "alice", web, true, "alice-a", KeyOwn, true},
		{"file key for the same id", "a", "bob", web, true, "file-a", KeyShared, true},
		{"own key ignored without allowUserKeys", "b", "alice", web, true, "web-b", KeyShared, true},
		{"web key before file key", "b", "bob", web, true, "web-b", KeyShared, true},
		{"own key before web key", "c", "alice", web, true, "alice-c", KeyOwn, true},
		{"no personal keys without a store", "c", "alice", web, false, "web-c", KeyShared, true},
		{"openai without a key", "d", "alice", web, true, "", KeyNone, true},
		{"file source", "a", "bob", file, true, "file-a", KeyShared, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var st *state
			if tt.cfg == file {
				st = buildState(file, stored, nil, tt.userKeys)
			} else {
				st = buildState(file, stored, web, tt.userKeys)
			}
			pc := providerOf(st, tt.provider)
			key, kind := st.keyFor(pc, tt.user)
			if key != tt.key || kind != tt.kind || usable(pc, kind) != tt.usable {
				t.Fatalf("got %q %q %v", key, kind, usable(pc, kind))
			}
		})
	}
	// An anthropic provider without any key is listed but not usable.
	st := buildState(nil, stored, &Config{Providers: []ProviderConfig{{ID: "z", Type: "anthropic", Models: []ModelConfig{{ID: "m"}}}}}, true)
	pc := providerOf(st, "z")
	if _, kind := st.keyFor(pc, "alice"); kind != KeyNone || usable(pc, kind) {
		t.Fatal("anthropic without a key is usable")
	}
}

func TestLimitsResolution(t *testing.T) {
	c := &Config{
		Limits:       Limits{RequestsPerMinute: 10, TokensPerDay: 1000, ToolCallsPerTurn: 25},
		OwnKeyLimits: RateLimits{RequestsPerMinute: 2, TokensPerDay: 0},
		GroupLimits: map[string]RateLimits{
			"k9w:viewer": {RequestsPerMinute: 5, TokensPerDay: 200},
			"k9w:editor": {RequestsPerMinute: 20, TokensPerDay: 0},
			"k9w:ops":    {RequestsPerMinute: 0, TokensPerDay: 100},
		},
		UserLimits: map[string]RateLimits{"alice": {RequestsPerMinute: 1, TokensPerDay: 1}},
	}
	tests := []struct {
		name   string
		user   string
		groups []string
		own    bool
		want   RateLimits
	}{
		{"user limits win", "alice", []string{"k9w:editor"}, false, RateLimits{1, 1}},
		{"own key has its own", "alice", []string{"k9w:editor"}, true, RateLimits{2, 0}},
		{"one group", "bob", []string{"k9w:viewer"}, false, RateLimits{5, 200}},
		{"most permissive per field", "bob", []string{"k9w:viewer", "k9w:editor"}, false, RateLimits{20, 0}},
		{"zero beats a number", "bob", []string{"k9w:viewer", "k9w:ops"}, false, RateLimits{0, 200}},
		{"no group limits: global", "bob", []string{"k9w:super-admin"}, false, RateLimits{10, 1000}},
		{"no groups: global", "bob", nil, false, RateLimits{10, 1000}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := c.limitsFor(tt.user, tt.groups, tt.own); got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// ---- the service with web configuration and keys ----

var (
	idAliceE = kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	idBobE   = kube.Identity{Username: "bob", Groups: []string{"k9w:editor"}}
)

func TestTurnsUseTheResolvedKey(t *testing.T) {
	e := newAdminEnv(t, nil)
	e.put(twoProviders)
	ctx := context.Background()

	// No key for claude: listed, unavailable, refused with a clear note.
	info, err := e.svc.Info(idAliceE)
	if err != nil {
		t.Fatal(err)
	}
	if !info.UserKeys || len(info.Models) != 2 || info.Models[0].Key != KeyNone || !info.Models[0].Unavailable ||
		info.Models[1].Key != KeyNone || info.Models[1].Unavailable {
		t.Fatalf("info %+v", info)
	}
	if d := e.turn(idAliceE, "claude/opus"); d.Code != "no_key" || !strings.Contains(d.Note, ":aikeys") {
		t.Fatalf("done %+v", d)
	}

	if err := e.adm.SetSharedKey(ctx, "claude", "shared-claude-key"); err != nil {
		t.Fatal(err)
	}
	if err := e.adm.SetUserKey(ctx, "alice", "claude", "alice-claude-key"); err != nil {
		t.Fatal(err)
	}
	if err := e.adm.SetUserKey(ctx, "alice", "local", "x"); !errors.Is(err, ErrUserKeysDisabled) {
		t.Fatalf("user key for a provider without allowUserKeys: %v", err)
	}
	if err := e.adm.SetUserKey(ctx, "alice", "nope", "x"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("unknown provider: %v", err)
	}

	info, _ = e.svc.Info(idAliceE)
	if info.Models[0].Key != KeyOwn || info.Models[0].Unavailable {
		t.Fatalf("alice %+v", info.Models[0])
	}
	info, _ = e.svc.Info(idBobE)
	if info.Models[0].Key != KeyShared {
		t.Fatalf("bob %+v", info.Models[0])
	}

	// Alice's turn uses her key, Bob's the shared one: an adapter built with
	// one person's key is never used for another.
	if d := e.turn(idAliceE, "claude/opus"); d.End != EndAnswer {
		t.Fatalf("alice %+v", d)
	}
	if c := e.provs.lastCall(t); c.key != "alice-claude-key" {
		t.Fatalf("alice used %+v", c)
	}
	if d := e.turn(idBobE, "claude/opus"); d.End != EndAnswer {
		t.Fatalf("bob %+v", d)
	}
	if c := e.provs.lastCall(t); c.key != "shared-claude-key" {
		t.Fatalf("bob used %+v", c)
	}
	e.turn(idAliceE, "claude/opus")
	if c := e.provs.lastCall(t); c.key != "alice-claude-key" {
		t.Fatalf("alice second turn used %+v", c)
	}

	// Alice deletes her key: the shared key applies at once.
	if err := e.adm.DeleteUserKey(ctx, "alice", "claude"); err != nil {
		t.Fatal(err)
	}
	e.turn(idAliceE, "claude/opus")
	if c := e.provs.lastCall(t); c.key != "shared-claude-key" {
		t.Fatalf("after delete alice used %+v", c)
	}

	// Usage on an own key is counted apart.
	if err := e.adm.SetUserKey(ctx, "alice", "claude", "alice-claude-key"); err != nil {
		t.Fatal(err)
	}
	e.turn(idAliceE, "claude/opus")
	rows := e.svc.Usage()
	var alice UsageRow
	for _, r := range rows {
		if r.User == "alice" {
			alice = r
		}
	}
	// Alice ran three turns on her key and one on the shared key.
	if alice.TokensToday != 15 || alice.OwnKeyTokensToday != 3*15 || alice.RequestsLastMinute != 4 {
		t.Fatalf("usage %+v", rows)
	}
	if strings.Contains(e.log(), "alice-claude-key") || strings.Contains(e.log(), "shared-claude-key") {
		t.Fatal("a key reached the log")
	}
}

func TestOwnKeyLimitsAreSeparate(t *testing.T) {
	e := newAdminEnv(t, nil)
	e.put(`{"providers":[{"id":"claude","type":"anthropic","allowUserKeys":true,"models":[{"id":"opus"}]}],
		"limits":{"tokensPerDay":20},"ownKeyLimits":{"requestsPerMinute":1}}`)
	ctx := context.Background()
	_ = e.adm.SetSharedKey(ctx, "claude", "shared")
	if d := e.turn(idBobE, "claude/opus"); d.End != EndAnswer {
		t.Fatalf("%+v", d)
	}
	if d := e.turn(idBobE, "claude/opus"); d.End != EndAnswer {
		t.Fatalf("%+v", d)
	}
	if d := e.turn(idBobE, "claude/opus"); d.Code != "rate_limited" {
		t.Fatalf("shared daily limit not applied: %+v", d)
	}
	// Bob's own key: the daily limit of the shared keys does not apply, the
	// own-key request limit does.
	_ = e.adm.SetUserKey(ctx, "bob", "claude", "bob-key")
	if d := e.turn(idBobE, "claude/opus"); d.End != EndAnswer {
		t.Fatalf("own key turn: %+v", d)
	}
	if d := e.turn(idBobE, "claude/opus"); d.Code != "rate_limited" || !strings.Contains(d.Note, "1 requests per minute") {
		t.Fatalf("own key limit: %+v", d)
	}
}

func TestLiveSwapWhileATurnRuns(t *testing.T) {
	e := newAdminEnv(t, nil)
	e.put(`{"providers":[{"id":"one","type":"openai","models":[{"id":"m1"}]}]}`)
	e.provs.mu.Lock()
	e.provs.gate, e.provs.entered = make(chan struct{}), make(chan struct{}, 4)
	e.provs.mu.Unlock()

	done := make(chan Event, 1)
	go func() { done <- e.turn(idAliceE, "one/m1") }()
	<-e.provs.entered

	// While the turn waits for its model: a new configuration, a key, and
	// readers of the state.
	e.put(`{"providers":[{"id":"two","type":"anthropic","models":[{"id":"m2"}]}],"limits":{"toolCallsPerTurn":3}}`)
	if err := e.adm.SetSharedKey(context.Background(), "two", "key-two"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = e.svc.Info(idBobE)
			_ = e.adm.View(context.Background())
		}()
	}
	wg.Wait()
	e.provs.mu.Lock()
	gate := e.provs.gate
	e.provs.gate = nil
	e.provs.mu.Unlock()
	close(gate)

	if d := <-done; d.End != EndAnswer {
		t.Fatalf("the running turn did not finish with its configuration: %+v", d)
	}
	e.provs.mu.Lock()
	first := e.provs.calls[0]
	e.provs.mu.Unlock()
	if c := first; c.provider != "one" || c.model != "m1" {
		t.Fatalf("first call %+v", c)
	}
	// New turns see the new configuration only.
	if d := e.turn(idAliceE, "one/m1"); d.Code != "bad_request" {
		t.Fatalf("old model still offered: %+v", d)
	}
	if d := e.turn(idAliceE, "two/m2"); d.End != EndAnswer {
		t.Fatalf("new model: %+v", d)
	}
	if c := e.provs.lastCall(t); c.provider != "two" || c.key != "key-two" {
		t.Fatalf("new call %+v", c)
	}
	info, _ := e.svc.Info(idAliceE)
	if len(info.Models) != 1 || info.Models[0].Ref != "two/m2" || info.ToolCallsPerTurn != 3 {
		t.Fatalf("info %+v", info)
	}
}

func TestProviderCacheEndsWithTheState(t *testing.T) {
	e := newAdminEnv(t, nil)
	e.put(`{"providers":[{"id":"p","type":"anthropic","models":[{"id":"m"}]}]}`)
	ctx := context.Background()
	_ = e.adm.SetSharedKey(ctx, "p", "first")
	e.turn(idAliceE, "p/m")
	e.turn(idAliceE, "p/m")
	_ = e.adm.SetSharedKey(ctx, "p", "second")
	e.turn(idAliceE, "p/m")
	if c := e.provs.lastCall(t); c.key != "second" {
		t.Fatalf("an adapter outlived a key change: %+v", c)
	}
	e.provs.mu.Lock()
	n := len(e.provs.builds)
	e.provs.mu.Unlock()
	if n != 2 {
		t.Fatalf("%d adapters built, want 2 (one per key)", n)
	}
}

func TestDeletingAProviderDeletesItsKeys(t *testing.T) {
	e := newAdminEnv(t, nil)
	e.put(twoProviders)
	ctx := context.Background()
	_ = e.adm.SetSharedKey(ctx, "claude", "s1")
	_ = e.adm.SetSharedKey(ctx, "local", "s2")
	_ = e.adm.SetUserKey(ctx, "alice", "claude", "u1")
	_ = e.adm.SetUserKey(ctx, "bob.smith", "claude", "u2")
	if got := strings.Join(e.entries(), " "); got != "config key.claude key.local ukey.alice.claude ukey.bob.smith.claude" {
		t.Fatalf("entries %s", got)
	}
	if v := e.adm.View(ctx); v.UserKeys["claude"] != 2 || v.Keys["claude"] != SourceWeb {
		t.Fatalf("view %+v", v)
	}
	e.put(`{"providers":[{"id":"local","type":"openai","baseURL":"http://ollama:11434/v1","allowInsecure":true,"models":[{"id":"qwen"}]}]}`)
	if got := strings.Join(e.entries(), " "); got != "config key.local" {
		t.Fatalf("entries after removing claude: %s", got)
	}
	if err := e.adm.SetSharedKey(ctx, "claude", "x"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("key for a removed provider: %v", err)
	}
}

func TestResetKeepsKeysOfFileProviders(t *testing.T) {
	file := &Config{Providers: []ProviderConfig{{ID: "corp", Type: "anthropic", AllowUserKeys: true, key: "from-file", Models: []ModelConfig{{ID: "m"}}}}}
	e := newAdminEnv(t, file)
	ctx := context.Background()
	if v := e.adm.View(ctx); v.Source != SourceFile || v.Keys["corp"] != SourceFile || v.File != "/etc/k9w/ai.yaml" {
		t.Fatalf("view %+v", v)
	}
	e.put(`{"providers":[{"id":"corp","type":"anthropic","allowUserKeys":true,"models":[{"id":"m"}]},{"id":"web","type":"openai","models":[{"id":"x"}]}]}`)
	_ = e.adm.SetSharedKey(ctx, "web", "w")
	_ = e.adm.SetUserKey(ctx, "alice", "corp", "a")
	// The web configuration still uses the file's key for the same id.
	if v := e.adm.View(ctx); v.Source != SourceWeb || v.Keys["corp"] != SourceFile || v.Keys["web"] != SourceWeb {
		t.Fatalf("view %+v", v)
	}
	if _, err := e.adm.ResetConfig(ctx); err != nil {
		t.Fatal(err)
	}
	// Default Reset keeps console API keys; only config override is deleted.
	if got := strings.Join(e.entries(), " "); got != "key.web ukey.alice.corp" {
		t.Fatalf("entries after reset: %s", got)
	}
	if v := e.adm.View(ctx); v.Source != SourceFile || len(v.Config.Providers) != 1 {
		t.Fatalf("view %+v", v)
	}
	// Explicit ResetConfigWithKeys(ctx, true) deletes console API keys.
	clears, err := e.adm.ResetConfigWithKeys(ctx, true)
	if err != nil || len(clears) != 2 {
		t.Fatalf("reset with keys: clears=%+v err=%v", clears, err)
	}
	if got := strings.Join(e.entries(), " "); got != "" {
		t.Fatalf("entries after reset with keys: %s", got)
	}
}

func TestDeleteUserDeletesTheirKeys(t *testing.T) {
	e := newAdminEnv(t, nil)
	e.put(twoProviders)
	ctx := context.Background()
	_ = e.adm.SetUserKey(ctx, "alice", "claude", "a")
	_ = e.adm.SetUserKey(ctx, "alice.b", "claude", "b")
	if got := strings.Join(e.adm.KeyOwners(), ","); got != "alice,alice.b" {
		t.Fatalf("owners %s", got)
	}
	if err := e.adm.DeleteUser(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.entries(), " "); got != "config ukey.alice.b.claude" {
		t.Fatalf("entries %s", got)
	}
}

func TestAdminWithoutServiceOrStore(t *testing.T) {
	ctx := context.Background()
	off := NewAdmin(ctx, AdminOptions{Groups: func() []string { return testAllowlist }, StoreProblem: "Secret k9w-ai does not exist"})
	v := off.View(ctx)
	if v.Enabled || v.Source != SourceNone || v.Writable || v.StoreProblem == "" || v.Usage == nil || v.UsageSince == "" {
		t.Fatalf("view %+v", v)
	}
	if _, _, err := off.PutConfig(ctx, ConfigDoc{}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("put with the feature off: %v", err)
	}
	if _, err := off.Check(ctx, "p", "m"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("check with the feature off: %v", err)
	}
	svc, err := NewService(Options{Config: EmptyConfig(), Reader: func(kube.Identity) (Reader, error) { return &fakeReader{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	noStore := NewAdmin(ctx, AdminOptions{Service: svc, Groups: func() []string { return testAllowlist }, StoreProblem: "Secret k9w-ai does not exist"})
	for name, err := range map[string]error{
		"put":   func() error { _, _, err := noStore.PutConfig(ctx, ConfigDoc{}); return err }(),
		"key":   noStore.SetSharedKey(ctx, "p", "k"),
		"user":  noStore.SetUserKey(ctx, "alice", "p", "k"),
		"reset": func() error { _, err := noStore.ResetConfig(ctx); return err }(),
	} {
		if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "k9w-ai") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if info, _ := svc.Info(idAliceE); info.UserKeys {
		t.Fatal("personal keys offered without a store")
	}
}

func TestCheck(t *testing.T) {
	e := newAdminEnv(t, nil)
	e.put(twoProviders)
	ctx := context.Background()
	if r, err := e.adm.Check(ctx, "claude", "opus"); err != nil || r.OK || !strings.Contains(r.Error, "no shared key") {
		t.Fatalf("no key: %+v %v", r, err)
	}
	_ = e.adm.SetSharedKey(ctx, "claude", "sk-check-key")
	r, err := e.adm.Check(ctx, "claude", "opus")
	if err != nil || !r.OK {
		t.Fatalf("check %+v %v", r, err)
	}
	if c := e.provs.lastCall(t); c.key != "sk-check-key" || c.model != "opus" {
		t.Fatalf("call %+v", c)
	}
	if _, err := e.adm.Check(ctx, "claude", "nope"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("unknown model: %v", err)
	}
	if _, err := e.adm.Check(ctx, "nope", "opus"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("unknown provider: %v", err)
	}
}

func TestProbeErrorNeverQuotesTheProvider(t *testing.T) {
	const key = "sk-proj-SECRET123"
	tests := []struct {
		err  error
		want string
	}{
		{&ProviderError{Status: 401, Code: "auth", Message: "Incorrect API key provided: " + key}, "auth (HTTP 401 Unauthorized)"},
		{&ProviderError{Status: 404, Code: "not_found", Message: "model " + key}, "not_found"},
		{&ProviderError{Status: 429, Code: "rate_limited", Message: key}, "rate_limited"},
		{&ProviderError{Status: 500, Code: "overloaded", Message: key}, "overloaded"},
		{&ProviderError{Status: 400, Code: "bad_request", Message: key}, "bad_request"},
		{&ProviderError{Code: "network", Message: "dial tcp: lookup api.example.test: no such host " + key}, "cannot reach the provider"},
		{&ProviderError{Code: "network", Message: "dial tcp 10.0.0.1:443: connect: connection refused " + key}, "cannot reach the provider"},
		{&ProviderError{Code: "network", Message: "tls: first record does not look like a TLS handshake " + key}, "cannot reach the provider"},
		{&ProviderError{Code: "network", Message: "tls: failed to verify certificate: x509 " + key}, "tls"},
		{&ProviderError{Code: "timeout", Message: key}, "timeout"},
		{context.DeadlineExceeded, "no answer within 20s"},
		{errors.New(key), "unexpected answer"},
	}
	for _, tt := range tests {
		got := ProbeError(tt.err, 20*time.Second)
		if !strings.Contains(got, tt.want) || strings.Contains(got, key) {
			t.Errorf("%v: %q", tt.err, got)
		}
	}
}

// ---- the group allowlist is live ----

func TestDeletedGroupStopsMatchingWithoutBreakingTheAdmin(t *testing.T) {
	ctx := context.Background()
	e := newAdminEnv(t, nil)
	e.allow = append(e.allow, "team-a:dev")
	// A custom group, without the k9w: prefix, is valid while it is in the allowlist.
	e.put(`{"providers":[{"id":"claude","type":"anthropic","models":[{"id":"opus"}]}],
		"allowedGroups":["k9w:super-admin","team-a:dev"],"groupLimits":{"team-a:dev":{"requestsPerMinute":3,"tokensPerDay":0}}}`)
	dev := kube.Identity{Username: "dora", Groups: []string{"team-a:dev"}}
	if !e.svc.Allowed(dev) {
		t.Fatal("a member of an allowed custom group is refused")
	}
	if v := e.adm.View(ctx); !slices.Contains(v.Groups, "team-a:dev") || !slices.Contains(v.Config.AllowedGroups, "team-a:dev") {
		t.Fatalf("the group is missing from the view: %v %v", v.Groups, v.Config.AllowedGroups)
	}

	// The group is deleted in Admin > Users while the stored configuration still names it.
	e.allow = slices.DeleteFunc(slices.Clone(e.allow), func(g string) bool { return g == "team-a:dev" })
	v := e.adm.View(ctx)
	if slices.Contains(v.Groups, "team-a:dev") || slices.Contains(v.Config.AllowedGroups, "team-a:dev") {
		t.Fatalf("the deleted group is still offered or allowed: %v %v", v.Groups, v.Config.AllowedGroups)
	}
	if _, ok := v.Config.GroupLimits["team-a:dev"]; ok {
		t.Fatal("the limit row of the deleted group is still shown")
	}
	if e.svc.Allowed(dev) {
		t.Fatal("the deleted group still matches")
	}
	if !e.svc.Allowed(kube.Identity{Username: "ada", Groups: []string{"k9w:super-admin"}}) {
		t.Fatal("the other groups stopped matching")
	}
	if n := strings.Count(e.log(), "no longer allowed"); n != 1 {
		t.Fatalf("the dropped group was logged %d times, want once: %s", n, e.log())
	}
	e.adm.View(ctx)
	if n := strings.Count(e.log(), "no longer allowed"); n != 1 {
		t.Fatalf("a second read logged again (%d)", n)
	}

	// Saving the group again is now refused, naming the field; the rest still saves.
	d, err := DecodeDoc([]byte(`{"providers":[{"id":"claude","type":"anthropic","models":[{"id":"opus"}]}],"allowedGroups":["team-a:dev"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.adm.PutConfig(ctx, d); !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), "allowedGroups") {
		t.Fatalf("a deleted group was accepted on save: %v", err)
	}
	e.put(`{"providers":[{"id":"claude","type":"anthropic","models":[{"id":"opus"}]}],"allowedGroups":["k9w:super-admin"]}`)
}
