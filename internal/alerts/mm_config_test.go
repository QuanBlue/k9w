package alerts

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

const testMMChanID3 = "chan000000000000000alerts3"

func writeMMFile(t *testing.T, path string, content any) {
	t.Helper()
	var raw []byte
	switch v := content.(type) {
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		var err error
		raw, err = json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMMConfigFilePrecedenceAndReload(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "mm-config.json")
	mmTokDir := filepath.Join(tmp, "mm-tokens")
	if err := os.MkdirAll(mmTokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mmTokDir, "prod"), []byte(testMMToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fm := newFakeMM(t)
	writeMMFile(t, cfgPath, map[string]any{
		"apiUrl": "https://bot-gateway.example.com",
		"wsUrl":  "wss://chat.example.com/api/v4/websocket",
		"clusters": map[string]any{
			"default": map[string]any{
				"channelId": testMMChanID,
			},
			"prod": map[string]any{
				"apiUrl":    fm.URL,
				"wsUrl":     fm.wsURL(),
				"channelId": testMMChanID2,
			},
		},
	})

	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.MMConfigFile = cfgPath
		o.MMTokensDir = mmTokDir
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: clusters.DefaultID, DisplayName: "Primary", Primary: true},
				{ID: "prod", DisplayName: "Prod"},
				{ID: "dev", DisplayName: "Dev"},
			}
		}
	})

	// Seed a console mmConfig + console token on "default" to prove file config wins over console config
	// while still using the stored console token when MMTokensDir has no token for "default".
	sealed, err := store.Seal(mmTestKey(), mmTokenAAD(clusters.DefaultID), []byte(testMMToken2))
	if err != nil {
		t.Fatal(err)
	}
	if err := mutate(ctx, e.s.o.Backend, clusterKey(clusters.DefaultID, keyMMToken), func(r *tokenRecord) error {
		*r = tokenRecord{V: mmTokenVersion, Sealed: sealed}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mutate(ctx, e.s.o.Backend, clusterKey(clusters.DefaultID, keyMM), func(cfg *mmConfig) error {
		*cfg = mmConfig{APIURL: "https://old-console.example.com", ChannelID: testMMChanID3}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// "default" inherits top-level defaults, wins over console config, uses console token.
	vDef, err := e.s.View(ctx, clusters.DefaultID)
	if err != nil {
		t.Fatal(err)
	}
	if !vDef.Mattermost.Configured || vDef.Mattermost.ConfigSource != SourceFile || vDef.Mattermost.Source != SourceWeb || vDef.Mattermost.Storable {
		t.Fatalf("default view: %+v", vDef.Mattermost)
	}
	if vDef.Mattermost.APIURL != "https://bot-gateway.example.com" || vDef.Mattermost.WSURL != "wss://chat.example.com/api/v4/websocket" || vDef.Mattermost.ChannelID != testMMChanID {
		t.Fatalf("default URLs/channel: %+v", vDef.Mattermost)
	}

	// "prod" overrides per-cluster URLs and uses MMTokensDir token.
	vProd, err := e.s.View(ctx, "prod")
	if err != nil {
		t.Fatal(err)
	}
	if !vProd.Mattermost.Configured || vProd.Mattermost.ConfigSource != SourceFile || vProd.Mattermost.Source != SourceFile || vProd.Mattermost.Storable {
		t.Fatalf("prod view: %+v", vProd.Mattermost)
	}
	if vProd.Mattermost.APIURL != fm.URL || vProd.Mattermost.WSURL != fm.wsURL() || vProd.Mattermost.ChannelID != testMMChanID2 {
		t.Fatalf("prod URLs/channel: %+v", vProd.Mattermost)
	}

	// PUT and DELETE return ErrConfigFromFile for clusters present in the file.
	if err := e.s.SetMattermost(ctx, clusters.DefaultID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("SetMattermost default: got %v, want ErrConfigFromFile", err)
	}
	if err := e.s.ClearMattermost(ctx, "prod"); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("ClearMattermost prod: got %v, want ErrConfigFromFile", err)
	}

	// TestMattermost still works using file values + resolved file token (even with empty or spoofed body).
	res, err := e.s.TestMattermost(ctx, "prod", MMConfigInput{APIURL: "https://ignored.example.com", ChannelID: testMMChanID3, Token: "ignored"})
	if err != nil || !res.OK || res.BotName != "k9w_mm_bot" {
		t.Fatalf("TestMattermost prod: %+v err=%v", res, err)
	}

	// "dev" is NOT in the file -> keeps normal console behaviour.
	vDev, err := e.s.View(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if vDev.Mattermost.Configured || vDev.Mattermost.ConfigSource != "" || !vDev.Mattermost.Storable {
		t.Fatalf("dev initial view: %+v", vDev.Mattermost)
	}
	if err := e.s.SetMattermost(ctx, "dev", MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID3, Token: testMMToken}, "root"); err != nil {
		t.Fatalf("dev console SetMattermost: %v", err)
	}
	vDev2, _ := e.s.View(ctx, "dev")
	if !vDev2.Mattermost.Configured || vDev2.Mattermost.ConfigSource != SourceWeb || vDev2.Mattermost.Source != SourceWeb || !vDev2.Mattermost.Storable {
		t.Fatalf("dev console view: %+v", vDev2.Mattermost)
	}
	if err := e.s.ClearMattermost(ctx, "dev"); err != nil {
		t.Fatalf("dev ClearMattermost: %v", err)
	}

	// Live reload: modify file on disk (change channelId for prod and drop default).
	writeMMFile(t, cfgPath, map[string]any{
		"apiUrl": "https://chat.example.com",
		"clusters": map[string]any{
			"prod": map[string]any{
				"channelId": testMMChanID3,
			},
		},
	})
	vProdReload, _ := e.s.View(ctx, "prod")
	if vProdReload.Mattermost.APIURL != "https://chat.example.com" || vProdReload.Mattermost.WSURL != "" || vProdReload.Mattermost.ChannelID != testMMChanID3 {
		t.Fatalf("prod reloaded view: %+v", vProdReload.Mattermost)
	}
	// Removed cluster "default" reverts to console behaviour.
	vDefReload, _ := e.s.View(ctx, clusters.DefaultID)
	if vDefReload.Mattermost.ConfigSource != SourceWeb || vDefReload.Mattermost.APIURL != "https://old-console.example.com" {
		t.Fatalf("default reverted view: %+v", vDefReload.Mattermost)
	}

	// Logs never contain bot tokens.
	if strings.Contains(e.logs.String(), testMMToken) || strings.Contains(e.logs.String(), testMMToken2) {
		t.Fatalf("bot token leaked in logs: %s", e.logs.String())
	}
}

func TestMMConfigFileDeliveryDefaults(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "mm-config.json")
	tgTokDir := filepath.Join(tmp, "tg-tokens")
	if err := os.MkdirAll(tgTokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tgTokDir, "with-tg"), []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	writeMMFile(t, cfgPath, map[string]any{
		"apiUrl": "https://chat.example.com",
		"clusters": map[string]any{
			"mm-only":  map[string]any{"channelId": testMMChanID},
			"with-tg":  map[string]any{"channelId": testMMChanID2},
			"explicit": map[string]any{"channelId": testMMChanID3, "delivery": "both"},
			"exp-tg":   map[string]any{"channelId": testMMChanID, "delivery": "telegram"},
		},
	})

	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.MMConfigFile = cfgPath
		o.TokensDir = tgTokDir
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: clusters.DefaultID, Primary: true},
				{ID: "mm-only"},
				{ID: "with-tg"},
				{ID: "explicit"},
				{ID: "exp-tg"},
			}
		}
	})

	checkDelivery := func(cluster, want string) {
		t.Helper()
		st, err := e.s.Settings(ctx, cluster)
		if err != nil {
			t.Fatalf("%s Settings: %v", cluster, err)
		}
		if st.Delivery != want {
			t.Fatalf("%s delivery = %q, want %q", cluster, st.Delivery, want)
		}
	}

	// Not in file -> telegram.
	checkDelivery(clusters.DefaultID, ChannelTelegram)
	// In file, no file delivery, no TG token -> mattermost.
	checkDelivery("mm-only", ChannelMattermost)
	// In file, no file delivery, TG token present -> both.
	checkDelivery("with-tg", ChannelBoth)
	// In file, explicit file delivery -> file delivery wins (even without TG token).
	checkDelivery("explicit", ChannelBoth)
	checkDelivery("exp-tg", ChannelTelegram)

	// Legacy saved settings (rules saved without delivery field) still use the file default.
	if err := mutate(ctx, e.s.o.Backend, clusterKey("mm-only", keySettings), func(st *Settings) error {
		*st = Settings{Rules: DefaultSettings().Rules, RepeatHours: 6, MaxPerHour: 15, Delivery: ""}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	checkDelivery("mm-only", ChannelMattermost)

	// Rule-only update via PutSettings with empty Delivery preserves unset delivery so file default stays live.
	stUnset := DefaultSettings()
	stUnset.RepeatHours = 8
	stUnset.Delivery = ""
	got, err := e.s.PutSettings(ctx, "mm-only", stUnset)
	if err != nil || got.Delivery != ChannelMattermost || got.RepeatHours != 8 {
		t.Fatalf("PutSettings unset delivery: %+v err=%v", got, err)
	}
	// Adding a TG token for mm-only flips its auto-default to "both" because delivery was never frozen.
	if err := os.WriteFile(filepath.Join(tgTokDir, "mm-only"), []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	checkDelivery("mm-only", ChannelBoth)

	// Super-admin explicitly sets delivery in console -> saved value wins over file default!
	stSaved := DefaultSettings()
	stSaved.Delivery = ChannelTelegram
	if _, err := e.s.PutSettings(ctx, "mm-only", stSaved); err != nil {
		t.Fatal(err)
	}
	checkDelivery("mm-only", ChannelTelegram)

	// Subsequent rule-only update (empty Delivery) keeps the saved explicit choice!
	stRuleOnly := DefaultSettings()
	stRuleOnly.MaxPerHour = 30
	stRuleOnly.Delivery = ""
	got2, err := e.s.PutSettings(ctx, "mm-only", stRuleOnly)
	if err != nil || got2.Delivery != ChannelTelegram || got2.MaxPerHour != 30 {
		t.Fatalf("PutSettings preserve saved delivery: %+v err=%v", got2, err)
	}
	checkDelivery("mm-only", ChannelTelegram)
}

func TestMMConfigFileInvalidEntriesAndErrors(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "mm-config.json")

	// 1) Missing file at startup: logs once, k9w starts, cluster stays unconfigured.
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.MMConfigFile = cfgPath
	})
	if !strings.Contains(e.logs.String(), "cannot read Mattermost-compatible config file") {
		t.Fatalf("expected missing-file warning, logs=%q", e.logs.String())
	}
	logCount1 := strings.Count(e.logs.String(), "cannot read Mattermost-compatible config file")
	if _, err := e.s.View(ctx, clusters.DefaultID); err != nil {
		t.Fatal(err)
	}
	if strings.Count(e.logs.String(), "cannot read Mattermost-compatible config file") != logCount1 {
		t.Fatal("missing-file warning spammed on repeated View")
	}

	// 2) Oversized file (>256 KiB): refused cleanly, k9w keeps running.
	writeMMFile(t, cfgPath, bytes.Repeat([]byte(" "), maxMMConfigFileBytes+10))
	if v, err := e.s.View(ctx, clusters.DefaultID); err != nil || v.Mattermost.Configured {
		t.Fatalf("oversized file view: %+v err=%v", v.Mattermost, err)
	}

	// 3) Invalid JSON: logs parse error without quoting body (so stray secrets never leak).
	const secretProbe = "mm-never-log-this-secret-token-value"
	writeMMFile(t, cfgPath, `{"apiUrl": "`+secretProbe+`", bad json`)
	if v, err := e.s.View(ctx, clusters.DefaultID); err != nil || v.Mattermost.Configured {
		t.Fatalf("malformed json view: %+v err=%v", v.Mattermost, err)
	}
	if strings.Contains(e.logs.String(), secretProbe) {
		t.Fatalf("secret leaked in malformed JSON log: %s", e.logs.String())
	}

	// 4) Mix of valid cluster, invalid top-level URLs, invalid cluster ID, and invalid per-cluster entries.
	// Seed a stale console config on "bad-chan" to verify an invalid file entry does NOT fall back to console!
	if err := mutate(ctx, e.s.o.Backend, clusterKey("bad-chan", keyMM), func(cfg *mmConfig) error {
		*cfg = mmConfig{APIURL: "https://chat.example.com", ChannelID: testMMChanID}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	writeMMFile(t, cfgPath, map[string]any{
		"apiUrl": "http://insecure.example.com",
		"wsUrl":  "ws://insecure.example.com/api/v4/websocket",
		"clusters": map[string]any{
			"../escape": map[string]any{"apiUrl": "https://chat.example.com", "channelId": testMMChanID},
			"good":      map[string]any{"apiUrl": "https://chat.example.com", "wsUrl": "wss://chat.example.com/api/v4/websocket", "channelId": testMMChanID},
			"bad-api":   map[string]any{"apiUrl": "http://" + secretProbe + "@chat.example.com", "channelId": testMMChanID},
			"bad-ws":    map[string]any{"apiUrl": "https://chat.example.com", "wsUrl": "ws://chat.example.com/api/v4/websocket", "channelId": testMMChanID},
			"bad-chan":  map[string]any{"apiUrl": "https://chat.example.com", "wsUrl": "wss://chat.example.com/api/v4/websocket", "channelId": secretProbe},
			"bad-del":   map[string]any{"apiUrl": "https://chat.example.com", "wsUrl": "wss://chat.example.com/api/v4/websocket", "channelId": testMMChanID, "delivery": "carrier-pigeon"},
		},
	})

	// Valid entry works despite other invalid entries in the same file.
	vGood, err := e.s.View(ctx, "good")
	if err != nil || vGood.Mattermost.APIURL != "https://chat.example.com" || vGood.Mattermost.ConfigSource != SourceFile {
		t.Fatalf("good view: %+v err=%v", vGood.Mattermost, err)
	}
	// Each invalid entry is treated as not configured (even when console config existed).
	for _, cid := range []string{"bad-api", "bad-ws", "bad-chan", "bad-del"} {
		vBad, err := e.s.View(ctx, cid)
		if err != nil {
			t.Fatalf("%s view err: %v", cid, err)
		}
		if vBad.Mattermost.Configured || vBad.Mattermost.APIURL != "" || vBad.Mattermost.ChannelID != "" {
			t.Fatalf("%s must be treated as not configured: %+v", cid, vBad.Mattermost)
		}
		if vBad.Mattermost.State != MMStateError || vBad.Mattermost.LastError == "" || vBad.Mattermost.ConfigSource != SourceFile {
			t.Fatalf("%s expected error state & configSource=file: %+v", cid, vBad.Mattermost)
		}
		if _, err := e.s.TestMattermost(ctx, cid, MMConfigInput{}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s TestMattermost: got %v, want ErrInvalid", cid, err)
		}
		if st, err := e.s.Settings(ctx, cid); err != nil || st.Delivery != ChannelTelegram {
			t.Fatalf("%s invalid file entry should keep default delivery telegram: %+v err=%v", cid, st, err)
		}
	}
	if strings.Contains(e.logs.String(), secretProbe) {
		t.Fatalf("secret leaked in validation warning logs: %s", e.logs.String())
	}

	// Deleting the file after valid entries clears mmFileData cleanly.
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	vAfterRm, _ := e.s.View(ctx, "good")
	if vAfterRm.Mattermost.ConfigSource != "" || vAfterRm.Mattermost.APIURL != "" {
		t.Fatalf("after file removal: %+v", vAfterRm.Mattermost)
	}

	// Re-write valid then corrupt JSON to hit the clear-on-parse-error branch.
	writeMMFile(t, cfgPath, map[string]any{
		"apiUrl":   "https://chat.example.com",
		"clusters": map[string]any{"good": map[string]any{"channelId": testMMChanID}},
	})
	if v, _ := e.s.View(ctx, "good"); v.Mattermost.ConfigSource != SourceFile {
		t.Fatalf("recreated file not loaded: %+v", v.Mattermost)
	}
	writeMMFile(t, cfgPath, "{bad")
	if v, _ := e.s.View(ctx, "good"); v.Mattermost.ConfigSource != "" {
		t.Fatalf("corrupted file did not clear cached entries: %+v", v.Mattermost)
	}
}

func TestMMConfigFileEndToEndChannelAndSendTest(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "mm-config.json")
	mmTokDir := filepath.Join(tmp, "mm-tokens")
	if err := os.MkdirAll(mmTokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mmTokDir, primaryID), []byte(testMMToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.MMConfigFile = cfgPath
		o.MMTokensDir = mmTokDir
		o.Enabled = true
	})
	writeMMFile(t, cfgPath, map[string]any{
		"apiUrl": fm.URL,
		"wsUrl":  fm.wsURL(),
		"clusters": map[string]any{
			primaryID: map[string]any{
				"channelId": testMMChanID,
			},
		},
	})

	// SendTest works with zero console config (delivery auto-defaults to "mattermost").
	if err := e.s.SendTest(ctx, primaryID); err != nil {
		t.Fatalf("SendTest via file config: %v", err)
	}
	posts := fm.allPosts()
	if len(posts) == 0 || posts[0].ChannelID != testMMChanID || !strings.Contains(posts[0].Message, "k9w test message") {
		t.Fatalf("SendTest posts: %+v", posts)
	}

	// Incoming @mention in the file-configured channel reaches onMMChannelMessage and answerOne!
	snap, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, _, th, _, err := e.s.mmClientFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatalf("mmClientFromData: %v", err)
	}
	m := &mmMessenger{c: c, botUserID: "bot-uid-1", editInterval: e.s.mmEditInterval()}
	e.s.onMMChannelMessage(ctx, c, m, th, mmBotSelf{id: "bot-uid-1", name: "k9w_mm_bot"}, mmPost{
		ID: "post-file-1", ChannelID: testMMChanID, UserID: "user-1", Message: "@k9w_mm_bot pods?",
	}, func() string { return "alice" }, "@k9w_mm_bot pods?", []string{primaryID})
	drainAsksInTest(t, e)
	foundAnswer := false
	for _, p := range fm.allPosts() {
		if p.ChannelID == testMMChanID && p.RootID == "post-file-1" && strings.Contains(p.Message, "All pods are fine.") {
			foundAnswer = true
		}
	}
	if !foundAnswer {
		t.Fatalf("expected assistant answer in file-configured channel, posts=%+v", fm.allPosts())
	}
}
