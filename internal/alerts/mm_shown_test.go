package alerts

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMMSecretsInChatShowsValuesAndDeletesThem(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, func(o *Options) { o.ShownFor = 50 * time.Millisecond })
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelMattermost
	st.PrivateSecrets = true
	st.SecretsInChat = true // Telegram's switch alone must not show values here.
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}
	e.s.SetReveal(func(_ context.Context, tk SecretTicket) (map[string][]byte, error) {
		if tk.MMUserID != testMMUserID {
			t.Errorf("reveal ticket not bound to the chat user: %+v", tk)
		}
		return map[string][]byte{"password": []byte("VALUE-IN-DM-42")}, nil
	})
	c, _, th, _, err := e.s.mmClientFromData(func() map[string][]byte { s, _ := e.s.o.Backend.Load(ctx); return s.Data }(), primaryID)
	if err != nil {
		t.Fatal(err)
	}
	self := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}
	cache := &mmUserCache{}
	sendDM := func(msg string) {
		e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
			ChannelType: "D", SenderName: "alice_mm",
			Post: mmPost{ID: "dm-" + randomText(4), ChannelID: testMMDMChan, UserID: testMMUserID, Message: msg},
		}, func() []string { return []string{primaryID} }, nil, cache)
		drainAsksInTest(t, e)
	}
	code, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}
	sendDM("pair " + code)
	if _, err := e.s.ConfirmPairing(ctx, "alice", "uid-alice", 0); err != nil {
		t.Fatal(err)
	}
	sendDM("123456")
	hasValue := func() bool {
		for _, p := range fm.allPosts() {
			if strings.Contains(p.Message, "VALUE-IN-DM-42") {
				return true
			}
		}
		return false
	}

	// Telegram's secretsInChat only: still a one-time link.
	sendDM("secret web/db-creds")
	if hasValue() {
		t.Fatal("values posted with only Telegram's secretsInChat on")
	}

	// The Mattermost switch on: the values, then the post is deleted.
	st.MMSecretsInChat = true
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}
	sendDM("secret web/db-creds")
	var shownID string
	for _, p := range fm.allPosts() {
		if strings.Contains(p.Message, "VALUE-IN-DM-42") {
			shownID = p.ID
			if !strings.Contains(p.Message, "deleted in") || !strings.Contains(p.Message, "```") {
				t.Fatalf("unexpected values post: %q", p.Message)
			}
		}
	}
	if shownID == "" {
		t.Fatalf("expected the values in the direct message: %+v", fm.allPosts())
	}
	waitFor(t, "values post deleted and forgotten", func() bool {
		ps, err := e.s.readPrivate(ctx)
		if err != nil || len(ps.Shown) != 0 {
			return false
		}
		return slices.Contains(fm.allDeleted(), shownID)
	})
}

func TestFormatMMSecretFallsBackToLink(t *testing.T) {
	tk := SecretTicket{Cluster: "c", Namespace: "ns", Name: "s"}
	if _, ok := formatMMSecret(tk, map[string][]byte{"k": []byte("a```b")}, time.Minute); ok {
		t.Fatal("a value with a code fence must fall back to a link")
	}
	if _, ok := formatMMSecret(tk, map[string][]byte{"k": []byte(strings.Repeat("x", 4000))}, time.Minute); ok {
		t.Fatal("a value too long for a post must fall back to a link")
	}
	md, ok := formatMMSecret(tk, map[string][]byte{"bin": {0, 1, 2}, "empty": nil}, time.Minute)
	if !ok || !strings.Contains(md, "binary, 3 bytes") || !strings.Contains(md, "(empty)") {
		t.Fatalf("format: %v %q", ok, md)
	}
}
