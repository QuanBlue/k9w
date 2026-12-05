package ai

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestBackupCheckStoredConversationsUsageAndKeepUsedToday(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	wrongKey := make([]byte, 32)
	wrongKey[0] = 99

	// CheckStored: valid config + prom secret + shared key + user key + unknown entry.
	cfgRaw, err := json.Marshal(ConfigDoc{
		Providers: []ProviderDoc{{ID: "anth", Type: "anthropic", Models: []ModelConfig{{ID: "claude"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sealedProm, _ := store.Seal(key, promAAD(), []byte("prom-tok"))
	sealedShared, _ := store.Seal(key, sharedAAD("anth"), []byte("sk-shared"))
	sealedUser, _ := store.Seal(key, userAAD("alice", "anth"), []byte("sk-user"))

	data := map[string][]byte{
		entryConfig:                cfgRaw,
		entryPromSecret:            sealedProm,
		sharedEntry("anth"):        sealedShared,
		userEntry("alice", "anth"): sealedUser,
		"ignored-key":              []byte("x"),
	}
	sum, err := CheckStored(data, key)
	if err != nil || len(sum.Providers) != 1 || sum.Providers[0] != "anth (anthropic)" || sum.Keys != 2 {
		t.Fatalf("CheckStored valid = %+v %v", sum, err)
	}

	// CheckStored error cases: bad config, bad user entry name, missing key, wrong key.
	if _, err := CheckStored(map[string][]byte{entryConfig: []byte("{bad")}, key); err == nil {
		t.Fatal("expected bad config error")
	}
	if _, err := CheckStored(map[string][]byte{entryUserPfx + "badformat": []byte("x")}, key); err == nil {
		t.Fatal("expected unexpected user entry error")
	}
	if _, err := CheckStored(map[string][]byte{sharedEntry("anth"): sealedShared}, nil); err == nil {
		t.Fatal("expected missing ai-key error")
	}
	if _, err := CheckStored(map[string][]byte{sharedEntry("anth"): sealedShared}, wrongKey); err == nil {
		t.Fatal("expected wrong key error")
	}

	// CheckConversations & CountConversations.
	convID := "0123456789abcdef0123456789abcdef"
	sealedSum, _ := store.Seal(key, convAAD("summary", convID, "alice", "prod"), []byte(`{"title":"hi"}`))
	meta := convMeta{Owner: "alice", Cluster: "prod", Sum: sealedSum}
	metaRaw, _ := json.Marshal(meta)
	entryRaw := make([]byte, 4+len(metaRaw))
	binary.BigEndian.PutUint32(entryRaw[:4], uint32(len(metaRaw)))
	copy(entryRaw[4:], metaRaw)
	tombRaw, _ := json.Marshal(tombs{"old": 100})

	cData := map[string][]byte{
		tombKey: tombRaw,
		convID:  entryRaw,
	}
	if n, err := CheckConversations(cData, key); err != nil || n != 1 {
		t.Fatalf("CheckConversations valid = %d %v", n, err)
	}
	if got := CountConversations(cData); got != 1 {
		t.Fatalf("CountConversations = %d, want 1", got)
	}
	if _, err := CheckConversations(map[string][]byte{tombKey: []byte("{bad")}, key); err == nil {
		t.Fatal("expected bad tomb error")
	}
	negTomb, _ := json.Marshal(tombs{"old": -1})
	if _, err := CheckConversations(map[string][]byte{tombKey: negTomb}, key); err == nil {
		t.Fatal("expected negative tomb error")
	}
	if _, err := CheckConversations(map[string][]byte{"bad!id": entryRaw}, key); err == nil {
		t.Fatal("expected invalid conv id error")
	}
	if _, err := CheckConversations(map[string][]byte{convID: []byte("not-json")}, key); err == nil {
		t.Fatal("expected unreadable conv error")
	}
	if _, err := CheckConversations(map[string][]byte{convID: entryRaw}, nil); err == nil {
		t.Fatal("expected missing conv-key error")
	}
	if _, err := CheckConversations(map[string][]byte{convID: entryRaw}, wrongKey); err == nil {
		t.Fatal("expected wrong conv-key error")
	}

	// CheckUsage: empty, newer schema, corrupt.
	if err := CheckUsage(nil); err != nil {
		t.Fatalf("CheckUsage nil = %v", err)
	}
	newerRaw, _ := encodeUsage(&usageDoc{Version: 999})
	if err := CheckUsage(map[string][]byte{usageDataKey: newerRaw}); !errors.Is(err, store.ErrNewerSchema) {
		t.Fatalf("CheckUsage newer = %v", err)
	}
	if err := CheckUsage(map[string][]byte{usageDataKey: []byte(`{bad`)}); err == nil {
		t.Fatal("CheckUsage bad json expected error")
	}

	// KeepUsedToday: corrupt current returns restored; corrupt restored returns err; cooldown merge.
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	emptyUsageRaw, _ := encodeUsage(&usageDoc{Version: usageVersion})
	restored := map[string][]byte{usageDataKey: emptyUsageRaw}
	if out, err := KeepUsedToday(restored, map[string][]byte{usageDataKey: []byte("{bad")}, now); err != nil || len(out) != 1 {
		t.Fatalf("KeepUsedToday corrupt current = %v %v", out, err)
	}
	if _, err := KeepUsedToday(map[string][]byte{usageDataKey: []byte("{bad")}, nil, now); err == nil {
		t.Fatal("KeepUsedToday corrupt restored expected error")
	}
	curDoc := &usageDoc{
		Version: usageVersion,
		Days:    map[string]map[string]int64{dayKey(now): {"alice": 500}},
		Cool:    map[string]int64{"alice": now.Add(time.Minute).UnixMilli()},
	}
	curRaw, _ := encodeUsage(curDoc)
	out, err := KeepUsedToday(nil, map[string][]byte{usageDataKey: curRaw}, now)
	if err != nil || len(out[usageDataKey]) == 0 {
		t.Fatalf("KeepUsedToday merge = %v %v", out, err)
	}
}

func TestAdminHelpersAndTargets(t *testing.T) {
	// ConfigSummary: short and overflowing >160 chars.
	short := ConfigSummary(&Config{
		Providers:     []ProviderConfig{{ID: "p1", Models: []ModelConfig{{ID: "m1"}, {ID: "m2"}}}},
		AllowedGroups: []string{"k9w:super-admin"},
	})
	if !strings.Contains(short, "providers=1 models=2 groups=k9w:super-admin") {
		t.Fatalf("ConfigSummary short = %q", short)
	}
	long := ConfigSummary(&Config{
		AllowedGroups: []string{strings.Repeat("g", 170)},
	})
	if strings.Contains(long, "groups=") {
		t.Fatalf("ConfigSummary long should omit groups: %q", long)
	}

	// ProbeTarget: default bases, http, explicit port, invalid URL.
	if h, p := ProbeTarget("anthropic", ""); h != "api.anthropic.com" || p != "443" {
		t.Fatalf("ProbeTarget anthropic = %q %q", h, p)
	}
	if h, p := ProbeTarget("openai", ""); h != "api.openai.com" || p != "443" {
		t.Fatalf("ProbeTarget openai = %q %q", h, p)
	}
	if h, p := ProbeTarget("openai", "http://local.example/v1"); h != "local.example" || p != "80" {
		t.Fatalf("ProbeTarget http = %q %q", h, p)
	}
	if h, p := ProbeTarget("openai", "://bad"); h != "" || p != "" {
		t.Fatalf("ProbeTarget bad = %q %q", h, p)
	}

	// Admin: DeleteSharedKey, ProviderTarget, DeleteUser with nil store.
	key := make([]byte, 32)
	b := store.NewMemoryBackend()
	st, err := NewStore(b, key, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := &Config{
		Providers: []ProviderConfig{{
			ID:     "p1",
			Type:   "openai",
			Models: []ModelConfig{{ID: "m1"}},
		}},
	}
	adm := NewAdmin(context.Background(), AdminOptions{Service: &Service{}, File: cfg, Store: st})
	if h, p := adm.ProviderTarget("p1"); h != "api.openai.com" || p != "443" {
		t.Fatalf("ProviderTarget p1 = %q %q", h, p)
	}
	if h, p := adm.ProviderTarget("missing"); h != "" || p != "" {
		t.Fatalf("ProviderTarget missing = %q %q", h, p)
	}
	if err := adm.SetSharedKey(context.Background(), "p1", "sk-secret-key-12345"); err != nil {
		t.Fatalf("SetSharedKey: %v", err)
	}
	if err := adm.DeleteSharedKey(context.Background(), "p1"); err != nil {
		t.Fatalf("DeleteSharedKey: %v", err)
	}
	if err := adm.DeleteSharedKey(context.Background(), "missing"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("DeleteSharedKey missing = %v", err)
	}
	var nilStoreAdm Admin
	if err := nilStoreAdm.DeleteUser(context.Background(), "alice"); err != nil {
		t.Fatalf("DeleteUser nil store = %v", err)
	}
}
