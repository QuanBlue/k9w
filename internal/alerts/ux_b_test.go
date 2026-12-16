package alerts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestUXAuditBChatOffAndMattermostCopy(t *testing.T) {
	// B-4: privateUnavailableHTML does not hardcode "Telegram".
	if strings.Contains(privateUnavailableHTML, "Telegram") {
		t.Fatalf("privateUnavailableHTML must be provider-neutral: %q", privateUnavailableHTML)
	}

	// B-4: formatMMPairSteps cites :chat instead of :telegram.
	steps := formatMMPairSteps("https://k9w.example.com/ns/_/k9w-profile/telegram")
	if strings.Contains(steps, ":telegram") || !strings.Contains(steps, ":chat") {
		t.Fatalf("formatMMPairSteps = %q, want :chat without :telegram", steps)
	}

	// B-24: mmNoTOTPText explains passkeys cannot be used in chat.
	if !strings.Contains(strings.ToLower(mmNoTOTPText), "passkeys") {
		t.Fatalf("mmNoTOTPText missing passkey note: %q", mmNoTOTPText)
	}

	// B-24: formatMMChannelHelp lists mute command.
	help := formatMMChannelHelp("k9wbot", []string{"default"})
	if !strings.Contains(help, "mute") {
		t.Fatalf("formatMMChannelHelp missing mute: %q", help)
	}

	// B-4: chatOffMessage distinguishes global AI off, cluster AI off, Mattermost channel off, and Telegram group off.
	var aiOn atomic.Bool
	aiOn.Store(false)
	e := newEnv(t, func(o *Options) { o.AIOn = aiOn.Load })
	st := DefaultSettings()

	if got := e.s.chatOffMessage(ask{cluster: primaryID}, st); got != globalAIOffHTML {
		t.Fatalf("global AI off = %q, want %q", got, globalAIOffHTML)
	}
	aiOn.Store(true)
	st.Chat = false
	if got := e.s.chatOffMessage(ask{cluster: primaryID, channel: ChannelMattermost}, st); got != mmChatOffHTML || strings.Contains(got, "group.") {
		t.Fatalf("MM channel off = %q, want %q", got, mmChatOffHTML)
	}
	if got := e.s.chatOffMessage(ask{cluster: primaryID, channel: ChannelTelegram}, st); got != chatOffHTML {
		t.Fatalf("TG group off = %q, want %q", got, chatOffHTML)
	}
}

func TestUXAuditBTelegramCommandScopes(t *testing.T) {
	var mu sync.Mutex
	type callRec struct {
		Scope    map[string]string `json:"scope"`
		Commands []tgCommand       `json:"commands"`
	}
	var calls []callRec
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rec callRec
		if err := json.NewDecoder(r.Body).Decode(&rec); err != nil {
			t.Errorf("decode setMyCommands: %v", err)
		}
		mu.Lock()
		calls = append(calls, rec)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer srv.Close()

	c := &client{hc: srv.Client(), base: srv.URL, token: "tok"}
	if err := c.setMyCommands(context.Background()); err != nil {
		t.Fatalf("setMyCommands: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("setMyCommands calls = %d, want 2", len(calls))
	}
	if calls[0].Scope["type"] != "all_group_chats" {
		t.Fatalf("first scope = %v, want all_group_chats", calls[0].Scope)
	}
	for _, cmd := range calls[0].Commands {
		if cmd.Command == "pair" || cmd.Command == "lock" || cmd.Command == "unpair" || cmd.Command == "secret" {
			t.Fatalf("group scope leaked private command %q", cmd.Command)
		}
	}
	if calls[1].Scope["type"] != "all_private_chats" {
		t.Fatalf("second scope = %v, want all_private_chats", calls[1].Scope)
	}
	for _, cmd := range calls[1].Commands {
		if cmd.Command == "link" {
			t.Fatalf("private scope leaked group command %q", cmd.Command)
		}
	}
}

func TestUXAuditBMattermostFailedDeleteWarnsUser(t *testing.T) {
	var mu sync.Mutex
	var replies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v4/posts/"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"permission denied"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
			var body struct {
				Message string `json:"message"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			replies = append(replies, body.Message)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"reply-1"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	e := newEnv(t, func(o *Options) { o.TokenFile = ""; o.TokenKey = key32() })
	ctx := t.Context()
	// Save an active Mattermost channel for primaryID.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{{
		ID:        ChannelMattermost,
		Type:      ChannelMattermost,
		Enabled:   true,
		APIURL:    srv.URL,
		ChannelID: testMMChanID,
		Token:     "mm-bot-token",
	}}}, "root"); err != nil {
		t.Fatalf("SetChannels: %v", err)
	}

	snap, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatalf("loadSnap: %v", err)
	}
	c, _, hash, _, err := e.s.mmClientFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatalf("mmClientFromData: %v", err)
	}
	m := &mmMessenger{c: c, botUserID: "bot-id"}
	self := mmBotSelf{id: "bot-id", name: "k9wbot"}

	// Leaked pair command in channel when deletePost returns 403 -> warns user to delete & regenerate.
	pairPost := mmPost{
		ID:        "post-pair",
		ChannelID: testMMChanID,
		UserID:    "user-1",
		Message:   "@k9wbot pair ABCDEF1234",
	}
	e.s.onMMChannelMessage(ctx, c, m, hash, self, pairPost, func() string { return "user1" }, pairPost.Message, []string{primaryID})

	// Leaked 6-digit OTP in channel when deletePost returns 403 -> warns user to delete manually.
	otpPost := mmPost{
		ID:        "post-otp",
		ChannelID: testMMChanID,
		UserID:    "user-1",
		Message:   "@k9wbot 123456",
	}
	e.s.onMMChannelMessage(ctx, c, m, hash, self, otpPost, func() string { return "user1" }, otpPost.Message, []string{primaryID})

	mu.Lock()
	defer mu.Unlock()
	if len(replies) < 2 {
		t.Fatalf("expected 2 warning replies, got %d: %v", len(replies), replies)
	}
	if !strings.Contains(replies[0], "Could not delete your message automatically") || !strings.Contains(replies[0], "regenerate the code") {
		t.Fatalf("pair failed-delete reply = %q", replies[0])
	}
	if !strings.Contains(replies[1], "Could not delete your message automatically") {
		t.Fatalf("otp failed-delete reply = %q", replies[1])
	}
}
