package alerts

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestShadowedAlertFieldsExposedAndClearable(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "alerts.json")
	tgTokDir := filepath.Join(dir, "tg-tokens")
	if err := os.MkdirAll(tgTokDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. Start with console-configured Telegram channel (token + chatId).
	writeAlertsConfigFile(t, cfgPath, map[string]any{})
	e := newEnv(t, func(o *Options) {
		o.TokenFile = ""
		o.TokenKey = mmTestKey()
		o.ConfigFile = cfgPath
		o.TokensDir = tgTokDir
	})
	chatID := "-100111222333"
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{{
			ID:      ChannelTelegram,
			Type:    ChannelTelegram,
			Enabled: true,
			Token:   testToken,
			ChatID:  &chatID,
		}},
	}, "admin"); err != nil {
		t.Fatalf("SetChannels console: %v", err)
	}

	// 2. Helm locks token and chatId. Console values must NOT be auto-deleted; instead flagged in ShadowedFields.
	if err := os.WriteFile(filepath.Join(tgTokDir, primaryID), []byte(testToken2), 0o600); err != nil {
		t.Fatal(err)
	}
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"chatId": int64(-100999888777)},
			},
		},
	})
	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Channels) != 1 {
		t.Fatalf("expected 1 channel, got %+v", v.Channels)
	}
	if !slices.Contains(v.Channels[0].ShadowedFields, "token") || !slices.Contains(v.Channels[0].ShadowedFields, "chatId") {
		t.Fatalf("expected shadowedFields to contain token and chatId, got %v", v.Channels[0].ShadowedFields)
	}

	// 3. Clearing shadowed fields wipes the stale console token & chatId while keeping Helm values active.
	if err := e.s.ClearShadowedChannelFields(ctx, primaryID, ChannelTelegram); err != nil {
		t.Fatalf("ClearShadowedChannelFields: %v", err)
	}
	v2, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(v2.Channels) != 1 || len(v2.Channels[0].ShadowedFields) != 0 {
		t.Fatalf("expected no shadowedFields after clear, got %+v", v2.Channels)
	}

	// 4. Removing Helm token and chatId does NOT resurrect old console values or leave a ghost stub.
	_ = os.Remove(filepath.Join(tgTokDir, primaryID))
	writeAlertsConfigFile(t, cfgPath, map[string]any{})
	v3, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(v3.Channels) != 0 {
		t.Fatalf("expected ghost stub pruned and no resurrected channel, got %+v", v3.Channels)
	}
}

func TestGhostStubRemovedAfterHelmChannelRemoved(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "alerts.json")
	tgTokDir := filepath.Join(dir, "tg-tokens")
	if err := os.MkdirAll(tgTokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tgTokDir, primaryID), []byte(testToken), 0o600); err != nil {
		t.Fatal(err)
	}
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"chatId": int64(-100555666777)},
			},
		},
	})
	e := newEnv(t, func(o *Options) {
		o.TokenFile = ""
		o.TokenKey = mmTestKey()
		o.ConfigFile = cfgPath
		o.TokensDir = tgTokDir
	})
	// Admin saves channels (adding an extra channel alongside Helm-only primary).
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true},
			{ID: "extra", Name: "Extra", Type: ChannelTelegram, Enabled: true, Token: testToken2},
		},
	}, "admin"); err != nil {
		t.Fatalf("SetChannels: %v", err)
	}
	// Operator removes Helm primary channel.
	_ = os.Remove(filepath.Join(tgTokDir, primaryID))
	writeAlertsConfigFile(t, cfgPath, map[string]any{})
	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Channels) != 1 || v.Channels[0].ID != "extra" {
		t.Fatalf("expected ghost primary stub pruned leaving only extra, got %+v", v.Channels)
	}
}

func TestMattermostSplitSourceNoCrossWiring(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "alerts.json")
	mmTokDir := filepath.Join(dir, "mm-tokens")
	if err := os.MkdirAll(mmTokDir, 0o700); err != nil {
		t.Fatal(err)
	}

	writeAlertsConfigFile(t, cfgPath, map[string]any{})
	e := newEnv(t, func(o *Options) {
		o.TokenFile = ""
		o.TokenKey = mmTestKey()
		o.ConfigFile = cfgPath
		o.MMTokensDir = mmTokDir
	})
	// 1. Console configures Mattermost with server A and channel C1.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{{
			ID:        ChannelMattermost,
			Type:      ChannelMattermost,
			Enabled:   true,
			Token:     testMMToken,
			APIURL:    "https://chat-a.example.com",
			ChannelID: testMMChanID,
		}},
	}, "admin"); err != nil {
		t.Fatalf("SetChannels console MM: %v", err)
	}

	// 2. Helm sets apiUrl = server B WITHOUT channelId: must NOT pair server B with stale C1!
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"apiUrl": "https://chat-b.example.com"},
			},
		},
	})
	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Channels) != 1 {
		t.Fatalf("expected 1 channel, got %+v", v.Channels)
	}
	if v.Channels[0].APIURL != "https://chat-b.example.com" {
		t.Fatalf("expected Helm apiUrl, got %q", v.Channels[0].APIURL)
	}
	if v.Channels[0].ChannelID != "" {
		t.Fatalf("stale channelId cross-wired to new Helm apiUrl: %q", v.Channels[0].ChannelID)
	}
	if !slices.Contains(v.Channels[0].ShadowedFields, "apiUrl") || !slices.Contains(v.Channels[0].ShadowedFields, "channelId") {
		t.Fatalf("expected shadowedFields [apiUrl, channelId], got %v", v.Channels[0].ShadowedFields)
	}

	// 3. Admin links channel C2 against Helm server B.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{{
			ID:        ChannelMattermost,
			Type:      ChannelMattermost,
			Enabled:   true,
			ChannelID: testMMChanID2,
		}},
	}, "admin"); err != nil {
		t.Fatalf("SetChannels link C2 to B: %v", err)
	}
	v2, _ := e.s.View(ctx, primaryID)
	if v2.Channels[0].ChannelID != testMMChanID2 {
		t.Fatalf("expected C2 active on server B, got %q", v2.Channels[0].ChannelID)
	}

	// 4. Helm removes apiUrl B: old console server A resurfaces, so C2 (bound to B) must NOT pair with A!
	writeAlertsConfigFile(t, cfgPath, map[string]any{})
	v3, _ := e.s.View(ctx, primaryID)
	if len(v3.Channels) != 1 || v3.Channels[0].APIURL != "https://chat-a.example.com" {
		t.Fatalf("expected console server A, got %+v", v3.Channels)
	}
	if v3.Channels[0].ChannelID != "" {
		t.Fatalf("C2 bound to removed Helm server B cross-wired to console server A: %q", v3.Channels[0].ChannelID)
	}
}
