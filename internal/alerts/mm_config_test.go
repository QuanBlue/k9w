package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

const testMMChanID3 = "chan000000000000000alerts3"

func writeAlertsConfigFile(t *testing.T, path string, content any) {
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

func TestAlertsConfigFilePrecedenceAndReload(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	mmTokDir := filepath.Join(tmp, "mm-tokens")
	if err := os.MkdirAll(mmTokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mmTokDir, "prod"), []byte(testMMToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fm := newFakeMM(t)
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"mattermost": map[string]any{
			"clusters": map[string]any{
				"default": map[string]any{
					"apiUrl":    "https://bot-gateway.example.com",
					"wsUrl":     "wss://chat.example.com/api/v4/websocket",
					"channelId": testMMChanID,
				},
				"prod": map[string]any{
					"apiUrl":    fm.URL,
					"wsUrl":     fm.wsURL(),
					"channelId": testMMChanID2,
				},
			},
		},
	})

	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.ConfigFile = cfgPath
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

	// "default" comes from file, wins over console config, uses console token.
	vDef, err := e.s.View(ctx, clusters.DefaultID)
	if err != nil {
		t.Fatal(err)
	}
	if !vDef.Mattermost.Configured || vDef.Mattermost.ConfigSource != SourceFile || vDef.Mattermost.ChannelSource != SourceFile || vDef.Mattermost.Source != SourceWeb || vDef.Mattermost.Storable {
		t.Fatalf("default view: %+v", vDef.Mattermost)
	}
	if vDef.Mattermost.APIURL != "https://bot-gateway.example.com" || vDef.Mattermost.WSURL != "wss://chat.example.com/api/v4/websocket" || vDef.Mattermost.ChannelID != testMMChanID {
		t.Fatalf("default URLs/channel: %+v", vDef.Mattermost)
	}

	// "prod" uses per-cluster URLs and MMTokensDir token.
	vProd, err := e.s.View(ctx, "prod")
	if err != nil {
		t.Fatal(err)
	}
	if !vProd.Mattermost.Configured || vProd.Mattermost.ConfigSource != SourceFile || vProd.Mattermost.ChannelSource != SourceFile || vProd.Mattermost.Source != SourceFile || vProd.Mattermost.Storable {
		t.Fatalf("prod view: %+v", vProd.Mattermost)
	}
	if vProd.Mattermost.APIURL != fm.URL || vProd.Mattermost.WSURL != fm.wsURL() || vProd.Mattermost.ChannelID != testMMChanID2 {
		t.Fatalf("prod URLs/channel: %+v", vProd.Mattermost)
	}

	// PUT, DELETE and UnlinkMattermost return ErrConfigFromFile for clusters with file channelId.
	if err := e.s.SetMattermost(ctx, clusters.DefaultID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("SetMattermost default: got %v, want ErrConfigFromFile", err)
	}
	if err := e.s.ClearMattermost(ctx, "prod"); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("ClearMattermost prod: got %v, want ErrConfigFromFile", err)
	}
	if err := e.s.UnlinkMattermost(ctx, "prod"); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("UnlinkMattermost prod: got %v, want ErrConfigFromFile", err)
	}
	if _, _, err := e.s.LinkCodeFor(ctx, "prod", ChannelMattermost); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("LinkCodeFor prod mattermost: got %v, want ErrConfigFromFile", err)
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
	if !vDev2.Mattermost.Configured || vDev2.Mattermost.ConfigSource != SourceWeb || vDev2.Mattermost.ChannelSource != SourceWeb || vDev2.Mattermost.Source != SourceWeb || !vDev2.Mattermost.Storable {
		t.Fatalf("dev console view: %+v", vDev2.Mattermost)
	}
	if err := e.s.ClearMattermost(ctx, "dev"); err != nil {
		t.Fatalf("dev ClearMattermost: %v", err)
	}

	// Live reload: modify file on disk (change prod URL/channel and drop default).
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"mattermost": map[string]any{
			"clusters": map[string]any{
				"prod": map[string]any{
					"apiUrl":    "https://chat.example.com",
					"channelId": testMMChanID3,
				},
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

func TestAlertsConfigFileDeliveryAutoAndOverrides(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	mmTokDir := filepath.Join(tmp, "mm-tokens")
	if err := os.MkdirAll(mmTokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"mm-only", "both-auto", "dm-only-with-tg", "explicit-tg"} {
		if err := os.WriteFile(filepath.Join(mmTokDir, id), []byte(testMMToken+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	fm := newFakeMM(t)
	tgChatID := int64(-100777888999)
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				"both-auto":       map[string]any{"chatId": tgChatID},
				"dm-only-with-tg": map[string]any{"chatId": tgChatID},
				"explicit-tg":     map[string]any{"chatId": tgChatID},
			},
		},
		"mattermost": map[string]any{
			"clusters": map[string]any{
				"mm-only":         map[string]any{"apiUrl": fm.URL, "channelId": testMMChanID},
				"both-auto":       map[string]any{"apiUrl": fm.URL, "channelId": testMMChanID2},
				"dm-only-with-tg": map[string]any{"apiUrl": fm.URL},
				"explicit-tg":     map[string]any{"apiUrl": fm.URL, "channelId": testMMChanID, "delivery": "telegram"},
				"explicit-both":   map[string]any{"apiUrl": fm.URL, "channelId": testMMChanID, "delivery": "both"},
			},
		},
	})

	tgTokDir := filepath.Join(tmp, "tg-tokens")
	if err := os.MkdirAll(tgTokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"both-auto", "dm-only-with-tg", "explicit-tg"} {
		if err := os.WriteFile(filepath.Join(tgTokDir, id), []byte(testToken+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.ConfigFile = cfgPath
		o.TokensDir = tgTokDir
		o.MMTokensDir = mmTokDir
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: clusters.DefaultID, Primary: true},
				{ID: "mm-only"},
				{ID: "both-auto"},
				{ID: "dm-only-with-tg"},
				{ID: "explicit-tg"},
				{ID: "explicit-both"},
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

	// Default delivery is "" (auto: every configured channel); explicit file delivery applies when console unset.
	checkDelivery(clusters.DefaultID, "")
	checkDelivery("mm-only", "")
	checkDelivery("both-auto", "")
	checkDelivery("dm-only-with-tg", "")
	checkDelivery("explicit-tg", ChannelTelegram)
	checkDelivery("explicit-both", ChannelBoth)

	// SendTest with delivery="" sends to MM only on mm-only.
	if err := e.s.SendTest(ctx, "mm-only"); err != nil {
		t.Fatalf("SendTest mm-only: %v", err)
	}
	if len(fm.allPosts()) != 1 || fm.allPosts()[0].ChannelID != testMMChanID || len(e.tg.messages()) != 0 {
		t.Fatalf("mm-only SendTest mismatch: mm=%d tg=%d", len(fm.allPosts()), len(e.tg.messages()))
	}

	// SendTest with delivery="" sends to BOTH Telegram and Mattermost on both-auto.
	if err := e.s.SendTest(ctx, "both-auto"); err != nil {
		t.Fatalf("SendTest both-auto: %v", err)
	}
	if len(fm.allPosts()) != 2 || len(e.tg.messages()) != 1 {
		t.Fatalf("both-auto SendTest mismatch: mm=%d tg=%d", len(fm.allPosts()), len(e.tg.messages()))
	}

	// SendTest with delivery="" on dm-only-with-tg sends to Telegram only (MM has no channelId).
	if err := e.s.SendTest(ctx, "dm-only-with-tg"); err != nil {
		t.Fatalf("SendTest dm-only-with-tg: %v", err)
	}
	if len(fm.allPosts()) != 2 || len(e.tg.messages()) != 2 {
		t.Fatalf("dm-only-with-tg SendTest mismatch: mm=%d tg=%d", len(fm.allPosts()), len(e.tg.messages()))
	}

	// SendTest with explicit delivery="telegram" sends to Telegram only even though MM channelId is set.
	if err := e.s.SendTest(ctx, "explicit-tg"); err != nil {
		t.Fatalf("SendTest explicit-tg: %v", err)
	}
	if len(fm.allPosts()) != 2 || len(e.tg.messages()) != 3 {
		t.Fatalf("explicit-tg SendTest mismatch: mm=%d tg=%d", len(fm.allPosts()), len(e.tg.messages()))
	}

	// PutSettingsKeepDelivery preserves unset delivery so file delivery changes stay live.
	stRule := DefaultSettings()
	stRule.RepeatHours = 8
	got, err := e.s.PutSettingsKeepDelivery(ctx, "explicit-tg", stRule)
	if err != nil || got.Delivery != ChannelTelegram || got.RepeatHours != 8 {
		t.Fatalf("PutSettingsKeepDelivery: %+v err=%v", got, err)
	}

	// Super-admin explicitly sets delivery in console -> saved value wins over file default!
	stSaved := DefaultSettings()
	stSaved.Delivery = ChannelMattermost
	if _, err := e.s.PutSettings(ctx, "explicit-tg", stSaved); err != nil {
		t.Fatal(err)
	}
	checkDelivery("explicit-tg", ChannelMattermost)

	// Subsequent rule-only update via PutSettingsKeepDelivery keeps the saved explicit choice!
	stRule2 := DefaultSettings()
	stRule2.MaxPerHour = 30
	got2, err := e.s.PutSettingsKeepDelivery(ctx, "explicit-tg", stRule2)
	if err != nil || got2.Delivery != ChannelMattermost || got2.MaxPerHour != 30 {
		t.Fatalf("PutSettingsKeepDelivery preserve saved: %+v err=%v", got2, err)
	}
	// PutSettings with empty Delivery resets back to deployment default.
	stReset := DefaultSettings()
	stReset.Delivery = ""
	got3, err := e.s.PutSettings(ctx, "explicit-tg", stReset)
	if err != nil || got3.Delivery != ChannelTelegram {
		t.Fatalf("PutSettings reset delivery: %+v err=%v", got3, err)
	}
}

func TestMMDirectMessageOnlyMode(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.Enabled = true
	})

	// Save Mattermost config WITHOUT channelId -> DM-only mode!
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{
		APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: "", Token: testMMToken,
	}, "root"); err != nil {
		t.Fatalf("SetMattermost DM-only: %v", err)
	}
	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Mattermost.Configured || v.Mattermost.ChannelID != "" || v.Mattermost.ChannelSource != "" || v.Mattermost.ConfigSource != SourceWeb {
		t.Fatalf("DM-only view: %+v", v.Mattermost)
	}

	// TestMattermost in DM-only mode checks users/me only (no /channels/ call).
	fm.mu.Lock()
	fm.reqs = nil
	fm.mu.Unlock()
	res, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{})
	if err != nil || !res.OK || res.BotName != "k9w_mm_bot" || res.ChannelName != "" {
		t.Fatalf("DM-only TestMattermost: %+v err=%v", res, err)
	}
	fm.mu.Lock()
	reqs := append([]string(nil), fm.reqs...)
	fm.mu.Unlock()
	for _, r := range reqs {
		if strings.Contains(r, "/channels/") {
			t.Fatalf("DM-only TestMattermost unexpectedly called channel API: %v", reqs)
		}
	}

	// SendTest with no alert channel returns ErrNotLinked.
	if err := e.s.SendTest(ctx, primaryID); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("DM-only SendTest: got %v, want ErrNotLinked", err)
	}

	// Start service: WS connects in DM-only mode, handles DMs (including `link` refusal), ignores channel chatter.
	e.s.Start()
	defer e.s.Close()
	waitFor(t, "mm ws connected", func() bool {
		v, _ := e.s.View(ctx, primaryID)
		return v.Mattermost.BotName == "k9w_mm_bot"
	})

	// Unconfigured channel chatter (even @mentioning the bot) stays completely silent.
	fm.pushPostedString("O", "alice_mm", mmPost{ID: "p-ch-1", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot hello"})
	time.Sleep(80 * time.Millisecond)
	if len(fm.allPosts()) != 0 {
		t.Fatalf("DM-only bot should stay silent in unconfigured channel, got posts=%+v", fm.allPosts())
	}

	// DM `link` gets refused with explanation that it must be sent in a channel.
	fm.pushPostedString("D", "alice_mm", mmPost{ID: "p-dm-link", ChannelID: testMMDMChan, UserID: testMMUserID, Message: "link ABCD-1234"})
	waitFor(t, "dm link refusal", func() bool { return len(fm.allPosts()) >= 1 })
	if !strings.Contains(fm.allPosts()[0].Message, "Send `@k9w_mm_bot link") || !strings.Contains(fm.allPosts()[0].Message, "not in a direct message") {
		t.Fatalf("DM link refusal text unexpected: %+v", fm.allPosts()[0])
	}
}

func TestMMChannelLinkByCodeAndUnlink(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.Enabled = true
	})

	// Configure DM-only Mattermost bot + console-linked Telegram group (verify MM link never touches Telegram Link!).
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{
		APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken,
	}, "root"); err != nil {
		t.Fatal(err)
	}
	tgCode, _, err := e.s.LinkCode(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := e.s.useCode(ctx, primaryID, tgCode, tgChat{ID: -100555, Title: "Existing TG Group"}, "1", false); err != nil || !ok {
		t.Fatalf("seed TG link: ok=%v err=%v", ok, err)
	}

	e.s.Start()
	defer e.s.Close()
	waitFor(t, "mm ws connected", func() bool {
		v, _ := e.s.View(ctx, primaryID)
		return v.Mattermost.BotName == "k9w_mm_bot"
	})

	// 1. Expired link code: completely silent in unconfigured channel.
	expCode, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelMattermost)
	if err != nil {
		t.Fatal(err)
	}
	e.clock.add(codeTTL + time.Minute)
	fm.pushPostedString("O", "alice_mm", mmPost{ID: "p-exp", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot link " + expCode})
	time.Sleep(80 * time.Millisecond)
	if len(fm.allPosts()) != 0 {
		t.Fatalf("expired code in unconfigured channel must stay silent, got %+v", fm.allPosts())
	}

	// 2. Wrong code in unconfigured channel: silent AND counts tries until lockout.
	code, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelMattermost)
	if err != nil {
		t.Fatal(err)
	}
	wrong := 0
	pushWrong := func() {
		fm.pushPostedString("O", "alice_mm", mmPost{
			ID: fmt.Sprintf("p-wrong-%d", wrong), ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot link BAD-CODE",
		})
		wrong++
	}
	for range maxCodeTries {
		pushWrong()
	}
	// Under a loaded -race run a post can land while the worker refreshes its
	// cluster list and is not counted; send another wrong code now and then
	// until the lockout shows, never more than twice the limit.
	lastPush := time.Now()
	waitFor(t, "code locked out", func() bool {
		cs, _ := read[channelStore](ctx, e.s.o.Backend, clusterKey(primaryID, keyChannels))
		locked := cs.Initialized
		for _, ch := range cs.Channels {
			if ch.Type == ChannelMattermost && ch.CodeHash != "" {
				locked = false
			}
		}
		if !locked && wrong < 2*maxCodeTries && time.Since(lastPush) > time.Second {
			pushWrong()
			lastPush = time.Now()
		}
		return locked
	})
	if len(fm.allPosts()) != 0 {
		t.Fatalf("wrong codes in unconfigured channel must stay silent, got %+v", fm.allPosts())
	}
	// Real code is now locked out -> still silent.
	fm.pushPostedString("O", "alice_mm", mmPost{ID: "p-after-lock", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot link " + code})
	time.Sleep(80 * time.Millisecond)
	if len(fm.allPosts()) != 0 {
		t.Fatalf("locked-out code must stay silent, got %+v", fm.allPosts())
	}

	// 3. Valid hyphenated code in unconfigured channel -> links channel, fetches display name, preserves TG link, replies once!
	code2, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelMattermost)
	if err != nil {
		t.Fatal(err)
	}
	hyphenated := code2[:4] + "-" + code2[4:]
	fm.pushPostedString("O", "alice_mm", mmPost{ID: "p-link-ok", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot link " + strings.ToLower(hyphenated)})
	waitFor(t, "channel linked", func() bool {
		v, _ := e.s.View(ctx, primaryID)
		return v.Mattermost.ChannelID == testMMChanID
	})
	v, _ := e.s.View(ctx, primaryID)
	if v.Mattermost.ChannelName != "Ops Alerts" || v.Mattermost.ChannelSource != SourceWeb || v.Mattermost.LinkedAt == "" {
		t.Fatalf("after MM link view: %+v", v.Mattermost)
	}
	if !v.Linked || v.ChatTitle != "Existing TG Group" || v.CodeExpires != "" {
		t.Fatalf("MM link must preserve TG link and void code: linked=%v title=%q codeExp=%q", v.Linked, v.ChatTitle, v.CodeExpires)
	}
	waitFor(t, "linked reply posted", func() bool { return len(fm.allPosts()) >= 1 })
	if !strings.Contains(fm.allPosts()[0].Message, "Channel linked to k9w") {
		t.Fatalf("expected Channel linked reply, got %+v", fm.allPosts()[0])
	}

	// 4. Reusing the already-claimed code in the now-configured channel replies invalid-code!
	fm.pushPostedString("O", "alice_mm", mmPost{ID: "p-reuse", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot link " + code2})
	waitFor(t, "invalid code reply", func() bool { return len(fm.allPosts()) >= 2 })
	if !strings.Contains(fm.allPosts()[1].Message, "Invalid link code") {
		t.Fatalf("expected invalid-code reply in already-configured channel, got %+v", fm.allPosts()[1])
	}

	// 5. Already linked to channel 1 -> re-link to channel 2 replaces channel and forgets old MM threads!
	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.MMThreads = []mmThread{{Message: "old-post", Conv: "old-conv"}}
		rt.MMActiveConv = "old-conv"
		return nil
	})
	code3, _, err := e.s.LinkCode(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	fm.pushPostedString("P", "alice_mm", mmPost{ID: "p-relink", ChannelID: testMMChanID2, UserID: testMMUserID, Message: "@k9w_mm_bot link " + code3})
	waitFor(t, "channel relinked", func() bool {
		v, _ := e.s.View(ctx, primaryID)
		return v.Mattermost.ChannelID == testMMChanID2
	})
	// The old threads are forgotten right after the link is stored.
	waitFor(t, "old MM threads forgotten", func() bool {
		rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
		return len(rt.MMThreads) == 0 && rt.MMActiveConv == ""
	})
	v2, _ := e.s.View(ctx, primaryID)
	if v2.Mattermost.ChannelName != "Prod Alerts" {
		t.Fatalf("relink channelName = %q, want Prod Alerts", v2.Mattermost.ChannelName)
	}
	rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if len(rt.MMThreads) != 0 || rt.MMActiveConv != "" {
		t.Fatalf("relink did not forget old MM threads: %+v", rt)
	}

	// 6. UnlinkMattermost clears channel & returns to DM-only mode while keeping URL + token + TG link!
	if err := e.s.UnlinkMattermost(ctx, primaryID); err != nil {
		t.Fatalf("UnlinkMattermost: %v", err)
	}
	v3, _ := e.s.View(ctx, primaryID)
	if !v3.Mattermost.Configured || v3.Mattermost.ChannelID != "" || v3.Mattermost.ChannelName != "" || v3.Mattermost.ChannelSource != "" || v3.Mattermost.APIURL != fm.URL {
		t.Fatalf("after UnlinkMattermost: %+v", v3.Mattermost)
	}
	if !v3.Linked || v3.ChatTitle != "Existing TG Group" {
		t.Fatalf("UnlinkMattermost touched Telegram link: %+v", v3)
	}
	// Idempotent second UnlinkMattermost.
	if err := e.s.UnlinkMattermost(ctx, primaryID); err != nil {
		t.Fatalf("second UnlinkMattermost: %v", err)
	}
	// Invalid channel name to LinkCodeFor -> ErrInvalid.
	if _, _, err := e.s.LinkCodeFor(ctx, primaryID, "carrier-pigeon"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("LinkCodeFor bad channel: got %v, want ErrInvalid", err)
	}
}

func TestMMFileConfigDMOnlyAllowsLinkCodeAndUnlink(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	mmTokDir := filepath.Join(tmp, "mm-tokens")
	if err := os.MkdirAll(mmTokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mmTokDir, primaryID), []byte(testMMToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.ConfigFile = cfgPath
		o.MMTokensDir = mmTokDir
		o.Enabled = true
	})
	// Helm sets apiUrl only (no channelId) -> URLs are file-locked, channel can still be linked via code!
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"apiUrl": fm.URL, "wsUrl": fm.wsURL()},
			},
		},
	})
	e.s.Start()
	defer e.s.Close()
	waitFor(t, "mm ws connected", func() bool {
		v, _ := e.s.View(ctx, primaryID)
		return v.Mattermost.BotName == "k9w_mm_bot"
	})

	code, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelMattermost)
	if err != nil {
		t.Fatalf("LinkCodeFor file-URL without channelId: %v", err)
	}
	fm.pushPostedString("O", "alice_mm", mmPost{ID: "p-file-link", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot link " + code})
	waitFor(t, "channel linked with file url", func() bool {
		v, _ := e.s.View(ctx, primaryID)
		return v.Mattermost.ChannelID == testMMChanID
	})
	v, _ := e.s.View(ctx, primaryID)
	if v.Mattermost.ConfigSource != SourceFile || v.Mattermost.ChannelSource != SourceWeb || v.Mattermost.ChannelName != "Ops Alerts" {
		t.Fatalf("view after code link with file URL: %+v", v.Mattermost)
	}
	// Unlink works because channel came from link-code, not file.
	if err := e.s.UnlinkMattermost(ctx, primaryID); err != nil {
		t.Fatalf("UnlinkMattermost: %v", err)
	}
	v2, _ := e.s.View(ctx, primaryID)
	if v2.Mattermost.ChannelID != "" || v2.Mattermost.ConfigSource != SourceFile {
		t.Fatalf("view after unlink: %+v", v2.Mattermost)
	}
}

func TestTelegramConfigFileChatIDPrecedenceAndLazyTitle(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	const fileChatID int64 = -1001234567890

	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"chatId": fileChatID},
				"bad-tg":  map[string]any{"chatId": 12345},
			},
		},
	})

	e := newEnv(t, func(o *Options) {
		o.ConfigFile = cfgPath
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: primaryID, DisplayName: "Primary", Primary: true},
				{ID: "bad-tg", DisplayName: "BadTG"},
			}
		}
	})
	e.tg.mu.Lock()
	e.tg.chats[fileChatID] = tgChat{ID: fileChatID, Type: "supergroup", Title: "Helm Prod Group"}
	e.tg.mu.Unlock()

	// Seed a console Link on primaryID to prove file chatId wins over console link!
	if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyLink), func(l *Link) error {
		*l = Link{ChatID: -100999, Title: "Old Console Group"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// View lazily fetches getChat title and caches it.
	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Linked || v.LinkSource != SourceFile || v.ChatTitle != "Helm Prod Group" {
		t.Fatalf("file TG view: linked=%v src=%q title=%q", v.Linked, v.LinkSource, v.ChatTitle)
	}
	// List also returns the cached title without extra getChat calls.
	rows, err := e.s.List(ctx, nil)
	if err != nil || len(rows) == 0 || rows[0].ChatTitle != "Helm Prod Group" {
		t.Fatalf("List with file TG chatId: %+v err=%v", rows, err)
	}
	e.tg.mu.Lock()
	calls := e.tg.getChatCalls
	e.tg.mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected exactly 1 cached getChat call, got %d", calls)
	}

	// Unlink and LinkCodeFor(telegram) return ErrConfigFromFile.
	if err := e.s.Unlink(ctx, primaryID); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("Unlink file TG: got %v, want ErrConfigFromFile", err)
	}
	if _, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelTelegram); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("LinkCodeFor file TG: got %v, want ErrConfigFromFile", err)
	}
	if _, _, err := e.s.LinkCode(ctx, primaryID); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("LinkCode default with file TG and no MM: got %v, want ErrConfigFromFile", err)
	}

	// SendTest delivers to the file chatId, NOT the stale console chatId.
	if err := e.s.SendTest(ctx, primaryID); err != nil {
		t.Fatalf("SendTest file TG: %v", err)
	}
	msgs := e.tg.messages()
	if len(msgs) != 1 || msgs[0].Chat != fileChatID {
		t.Fatalf("SendTest sent to wrong chat: %+v", msgs)
	}

	// Invalid positive chatId is treated as not linked (with LinkSource="file").
	vBad, err := e.s.View(ctx, "bad-tg")
	if err != nil || vBad.Linked || vBad.LinkSource != SourceFile {
		t.Fatalf("bad-tg view: linked=%v src=%q err=%v", vBad.Linked, vBad.LinkSource, err)
	}

	// Fallback to numeric chat ID when getChat fails, cached for tgTitleRetryInterval, and rememberTGChatTitle updates it!
	const chat2 int64 = -100555666777
	e.tg.mu.Lock()
	e.tg.fail["getChat"] = "chat not found"
	e.tg.mu.Unlock()
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"chatId": chat2},
			},
		},
	})
	vFail, _ := e.s.View(ctx, primaryID)
	if vFail.ChatTitle != "-100555666777" {
		t.Fatalf("getChat failure fallback title = %q, want -100555666777", vFail.ChatTitle)
	}
	// Second View within retry interval does not call getChat again.
	_, _ = e.s.View(ctx, primaryID)
	e.tg.mu.Lock()
	callsAfterFail := e.tg.getChatCalls
	e.tg.mu.Unlock()
	if callsAfterFail != 1 {
		t.Fatalf("getChat failure was not cached, getChatCalls=%d", callsAfterFail)
	}
	// Incoming message in that group caches its live title immediately.
	e.s.rememberTGChatTitle(chat2, "Live Group Name")
	vLive, _ := e.s.View(ctx, primaryID)
	if vLive.ChatTitle != "Live Group Name" {
		t.Fatalf("rememberTGChatTitle did not update title: %q", vLive.ChatTitle)
	}

	// Removing chatId from file restores normal console Telegram link behaviour (regression check).
	writeAlertsConfigFile(t, cfgPath, map[string]any{})
	vRestored, _ := e.s.View(ctx, primaryID)
	if !vRestored.Linked || vRestored.LinkSource != SourceWeb || vRestored.ChatTitle != "Old Console Group" {
		t.Fatalf("after removing file chatId, console TG link should work: linked=%v src=%q title=%q", vRestored.Linked, vRestored.LinkSource, vRestored.ChatTitle)
	}

	// Edge cases: empty/zero rememberTGChatTitle, file-linked TG ignores /link & MigrateToChatID, and incoming message caches title.
	e.s.rememberTGChatTitle(0, "ignored")
	e.s.rememberTGChatTitle(chat2, "")
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"chatId": fileChatID},
			},
		},
	})
	e.s.onMessage(ctx, nil, tokenHash(testToken), botSelf{id: 42, name: "k9w_test_bot"}, &tgMessage{
		MessageID: 10, Chat: tgChat{ID: fileChatID, Type: "supergroup", Title: "Observed Title"},
		MigrateToChatID: -100999999,
	}, []string{primaryID})
	if title, ok := e.s.cachedTGChatTitle(fileChatID); !ok || title != "Observed Title" {
		t.Fatalf("incoming file-linked TG message should cache title: %q ok=%v", title, ok)
	}
	// Resolve title without a TG token falls back to numeric ID.
	eNoTok := newEnv(t, func(o *Options) { o.TokenFile = ""; o.TokensDir = "" })
	if got := eNoTok.s.resolveTGChatTitle(ctx, primaryID, -10042); got != "-10042" {
		t.Fatalf("resolveTGChatTitle without token = %q, want -10042", got)
	}
}

func TestMMChannelLinkAndConfigEdgeBranches(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	e, fm, _ := newMMEnv(t, func(o *Options) { o.ConfigFile = cfgPath })

	// Invalid cluster ID guards.
	if _, err := e.s.PutSettingsKeepDelivery(ctx, "../bad", DefaultSettings()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("PutSettingsKeepDelivery bad cluster: %v", err)
	}
	badSet := DefaultSettings()
	badSet.Delivery = "bogus"
	if _, err := e.s.PutSettingsKeepDelivery(ctx, primaryID, badSet); !errors.Is(err, ErrInvalid) {
		t.Fatalf("PutSettingsKeepDelivery bad settings: %v", err)
	}
	if err := e.s.UnlinkMattermost(ctx, "../bad"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UnlinkMattermost bad cluster: %v", err)
	}
	if _, _, _, _, _, err := e.s.claimMMLinkCode(ctx, "../bad", tokenHash(testMMToken), "CODE", testMMChanID, "chan", "alice", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("claimMMLinkCode bad cluster: %v", err)
	}
	if _, _, err := e.s.LinkCodeFor(ctx, "../bad", ChannelMattermost); !errors.Is(err, ErrInvalid) {
		t.Fatalf("LinkCodeFor bad cluster: %v", err)
	}

	// Both TG and MM locked by file -> LinkCode(ctx, primaryID) returns ErrConfigFromFile.
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{primaryID: map[string]any{"chatId": int64(-100123)}},
		},
		"mattermost": map[string]any{
			"clusters": map[string]any{primaryID: map[string]any{"apiUrl": fm.URL, "channelId": testMMChanID}},
		},
	})
	if _, _, err := e.s.LinkCode(ctx, primaryID); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("LinkCode when both TG & MM from file: got %v, want ErrConfigFromFile", err)
	}

	// onMMChannelLink edge cases: empty clusterIDs, file-locked MM channel skipped, reply in thread (RootID != ""), empty sender fallback, and store failure.
	c, _ := newMMClient(fm.URL, "", testMMToken, fm.Client(), e.s.mmGateFor(tokenHash(testMMToken)))
	m := &mmMessenger{c: c, botUserID: testMMBotID, editInterval: e.s.mmEditInterval()}
	e.s.onMMChannelLink(ctx, c, m, tokenHash(testMMToken), mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}, mmPost{ID: "p1", ChannelID: testMMChanID, UserID: testMMUserID}, func() string { return "" }, "CODE", nil, false)
	// File-locked MM channel is skipped even when a code is sent in a thread (RootID != "").
	e.s.onMMChannelLink(ctx, c, m, tokenHash(testMMToken), mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}, mmPost{ID: "p2", RootID: "root-1", ChannelID: testMMChanID, UserID: testMMUserID}, func() string { return "" }, "CODE", []string{primaryID}, true)
	// Link inside a thread with empty resolveSender falls back to post.UserID and replies under RootID.
	writeAlertsConfigFile(t, cfgPath, map[string]any{})
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	code, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelMattermost)
	if err != nil {
		t.Fatal(err)
	}
	e.s.onMMChannelLink(ctx, c, m, tokenHash(testMMToken), mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}, mmPost{ID: "p3", RootID: "root-thread", ChannelID: testMMChanID, UserID: testMMUserID}, func() string { return "" }, code, []string{primaryID}, false)
	posts := fm.allPosts()
	if len(posts) == 0 || posts[len(posts)-1].RootID != "root-thread" {
		t.Fatalf("expected thread reply under root-thread, posts=%+v", posts)
	}
	// Store failure in onMMChannelLink logs warning and returns cleanly.
	failSvc, _ := New(Options{Backend: &hookBackend{
		load: func(context.Context) (store.Snapshot, error) { return store.Snapshot{}, errors.New("boom") },
		save: func(context.Context, store.Snapshot, map[string][]byte) error { return errors.New("boom") },
	}, TokenKey: mmTestKey()})
	failSvc.onMMChannelLink(ctx, c, m, tokenHash(testMMToken), mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}, mmPost{ID: "p4", ChannelID: testMMChanID, UserID: testMMUserID}, func() string { return "alice" }, "CODE", []string{primaryID}, false)
	if _, err := failSvc.PutSettingsKeepDelivery(ctx, primaryID, DefaultSettings()); err == nil {
		t.Fatal("expected store error from PutSettingsKeepDelivery")
	}
	if err := failSvc.UnlinkMattermost(ctx, primaryID); err == nil {
		t.Fatal("expected store error from UnlinkMattermost")
	}
}

func TestAlertsConfigFileInvalidEntriesAndErrors(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")

	// 1) Missing file at startup: logs once, k9w starts, cluster stays unconfigured.
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.ConfigFile = cfgPath
	})
	if !strings.Contains(e.logs.String(), "cannot read alerts config file") {
		t.Fatalf("expected missing-file warning, logs=%q", e.logs.String())
	}
	logCount1 := strings.Count(e.logs.String(), "cannot read alerts config file")
	if _, err := e.s.View(ctx, clusters.DefaultID); err != nil {
		t.Fatal(err)
	}
	if strings.Count(e.logs.String(), "cannot read alerts config file") != logCount1 {
		t.Fatal("missing-file warning spammed on repeated View")
	}

	// 2) Oversized file (>256 KiB): refused cleanly, k9w keeps running.
	writeAlertsConfigFile(t, cfgPath, bytes.Repeat([]byte(" "), maxAlertsConfigFileBytes+10))
	if v, err := e.s.View(ctx, clusters.DefaultID); err != nil || v.Mattermost.Configured {
		t.Fatalf("oversized file view: %+v err=%v", v.Mattermost, err)
	}

	// 3) Invalid JSON: logs parse error without quoting body (so stray secrets never leak).
	const secretProbe = "mm-never-log-this-secret-token-value"
	writeAlertsConfigFile(t, cfgPath, `{"mattermost": "`+secretProbe+`", bad json`)
	if v, err := e.s.View(ctx, clusters.DefaultID); err != nil || v.Mattermost.Configured {
		t.Fatalf("malformed json view: %+v err=%v", v.Mattermost, err)
	}
	if strings.Contains(e.logs.String(), secretProbe) {
		t.Fatalf("secret leaked in malformed JSON log: %s", e.logs.String())
	}

	// 4) Mix of valid cluster, invalid cluster ID, and invalid per-cluster entries.
	// Seed a stale console config on "bad-chan" to verify an invalid file entry does NOT fall back to console!
	if err := mutate(ctx, e.s.o.Backend, clusterKey("bad-chan", keyMM), func(cfg *mmConfig) error {
		*cfg = mmConfig{APIURL: "https://chat.example.com", ChannelID: testMMChanID}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				"../escape": map[string]any{"chatId": -1001},
				"nil-chat":  map[string]any{},
			},
		},
		"mattermost": map[string]any{
			"clusters": map[string]any{
				"../escape": map[string]any{"apiUrl": "https://chat.example.com", "channelId": testMMChanID},
				"good":      map[string]any{"apiUrl": "https://chat.example.com", "wsUrl": "wss://chat.example.com/api/v4/websocket", "channelId": testMMChanID},
				"bad-api":   map[string]any{"apiUrl": "http://" + secretProbe + "@chat.example.com", "channelId": testMMChanID},
				"bad-ws":    map[string]any{"apiUrl": "https://chat.example.com", "wsUrl": "ws://chat.example.com/api/v4/websocket", "channelId": testMMChanID},
				"bad-chan":  map[string]any{"apiUrl": "https://chat.example.com", "wsUrl": "wss://chat.example.com/api/v4/websocket", "channelId": secretProbe},
				"bad-del":   map[string]any{"apiUrl": "https://chat.example.com", "wsUrl": "wss://chat.example.com/api/v4/websocket", "channelId": testMMChanID, "delivery": "carrier-pigeon"},
			},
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
		if st, err := e.s.Settings(ctx, cid); err != nil || st.Delivery != "" {
			t.Fatalf("%s invalid file entry should keep default delivery empty: %+v err=%v", cid, st, err)
		}
	}
	if strings.Contains(e.logs.String(), secretProbe) {
		t.Fatalf("secret leaked in validation warning logs: %s", e.logs.String())
	}

	// Deleting the file after valid entries clears cached entries cleanly.
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	vAfterRm, _ := e.s.View(ctx, "good")
	if vAfterRm.Mattermost.ConfigSource != "" || vAfterRm.Mattermost.APIURL != "" {
		t.Fatalf("after file removal: %+v", vAfterRm.Mattermost)
	}

	// Re-write valid then corrupt JSON to hit the clear-on-parse-error branch.
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"mattermost": map[string]any{
			"clusters": map[string]any{"good": map[string]any{"apiUrl": "https://chat.example.com", "channelId": testMMChanID}},
		},
	})
	if v, _ := e.s.View(ctx, "good"); v.Mattermost.ConfigSource != SourceFile {
		t.Fatalf("recreated file not loaded: %+v", v.Mattermost)
	}
	writeAlertsConfigFile(t, cfgPath, "{bad")
	if v, _ := e.s.View(ctx, "good"); v.Mattermost.ConfigSource != "" {
		t.Fatalf("corrupted file did not clear cached entries: %+v", v.Mattermost)
	}
}

func TestAlertsConfigFileEndToEndChannelAndSendTest(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	mmTokDir := filepath.Join(tmp, "mm-tokens")
	if err := os.MkdirAll(mmTokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mmTokDir, primaryID), []byte(testMMToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.ConfigFile = cfgPath
		o.MMTokensDir = mmTokDir
		o.Enabled = true
	})
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{
					"apiUrl":    fm.URL,
					"wsUrl":     fm.wsURL(),
					"channelId": testMMChanID,
				},
			},
		},
	})

	// SendTest works with zero console config (auto delivery sends to configured MM channel).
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
