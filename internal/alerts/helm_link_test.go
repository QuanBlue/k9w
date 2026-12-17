package alerts

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A Telegram channel whose token comes only from Helm (no chatId) is not in the
// stored channel list once a console channel initialized it; asking a link code
// for it must still work (it used to fail with "unknown channel").
func TestLinkCodeForHelmOnlyChannelAfterStoreInit(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "alerts.json")
	tokDir := filepath.Join(dir, "tg-tokens")
	if err := os.MkdirAll(tokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeAlertsConfigFile(t, cfgPath, map[string]any{})
	e := newEnv(t, func(o *Options) {
		o.TokenFile = ""
		o.TokenKey = mmTestKey()
		o.ConfigFile = cfgPath
		o.TokensDir = tokDir
	})
	// A console channel initializes the store before Helm adds its token.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-vn", Name: "VN", Type: ChannelTelegram, Enabled: true, Token: testToken2},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tokDir, primaryID), []byte(testToken), 0o600); err != nil {
		t.Fatal(err)
	}
	writeAlertsConfigFile(t, cfgPath, map[string]any{"telegram": map[string]any{"clusters": map[string]any{
		primaryID: map[string]any{"name": "Telegram Alerts"},
	}}})

	code, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, ChannelTelegram)
	if err != nil {
		t.Fatalf("link code for the Helm channel: %v", err)
	}
	_, _, _, _, ok, err := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), code, tgChat{ID: groupID, Title: "G"}, "1", false)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Channels) != 2 {
		t.Fatalf("want 2 channels, got %+v", v.Channels)
	}

	// A code of the other bot (tg-vn) is live: pendingTGCodeElsewhere sees it,
	// so the Helm bot sharing the group stays silent instead of "Invalid link code".
	vnCode, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-vn")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !pendingTGCodeElsewhere(snap.Data, vnCode, e.s.now()) {
		t.Fatal("the other bot's live code was not found")
	}
	if pendingTGCodeElsewhere(snap.Data, "AAAAAAAA", e.s.now()) {
		t.Fatal("an unknown code matched")
	}
}

func TestEditedPrivateSecret(t *testing.T) {
	for _, c := range []struct {
		chat, text string
		edited     bool
		want       bool
	}{
		{"private", "/secret dms4/dms-service-abc", true, true},
		{"private", "/secret@k9w_test_bot web/db", true, true},
		{"private", "/secret", true, false},
		{"private", "/secret web/db", false, false},
		{"private", "/pair ABC", true, false},
		{"group", "/secret web/db", true, false},
	} {
		m := &tgMessage{Text: c.text, Chat: tgChat{Type: c.chat}, edited: c.edited}
		if got := editedPrivateSecret(m, "k9w_test_bot"); got != c.want {
			t.Errorf("%s %q edited=%v: got %v", c.chat, c.text, c.edited, got)
		}
	}
}

func TestSetChannelsRefusesChatTheBotIsNotIn(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, func(o *Options) { o.TokenKey = mmTestKey(); o.TokenFile = "" })
	bad := strconv.FormatInt(groupID2, 10)
	e.tg.mu.Lock()
	e.tg.memberStatus[groupID2] = "left"
	e.tg.mu.Unlock()
	err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Name: "T", Type: ChannelTelegram, Enabled: true, Token: testToken, ChatID: &bad},
	}}, "admin")
	if err == nil || !strings.Contains(err.Error(), "is not in chat") {
		t.Fatalf("want refusal, got %v", err)
	}
	good := strconv.FormatInt(groupID, 10)
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Name: "T", Type: ChannelTelegram, Enabled: true, Token: testToken, ChatID: &good},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	// The typed chat is tested before Save: Linked is about it, not the saved one.
	v, err := e.s.TelegramChatsFor(ctx, primaryID, "tg-1", groupID2)
	if err != nil || v.Linked == nil || v.Linked.ChatID != bad || v.Linked.Member != "left" {
		t.Fatalf("typed chat test: %+v %v", v.Linked, err)
	}
}
