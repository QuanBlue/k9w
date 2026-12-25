package alerts

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Two chat servers hand out their own user IDs: what the second one says is
// from the ID that is paired through the first is not from that person.
func TestMMPairingBelongsToItsServer(t *testing.T) {
	ctx := t.Context()
	e, fm1, _ := newMMEnv(t, func(o *Options) {
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, Primary: true}, {ID: "prod"}}
		}
	})
	fm2 := newFakeMM(t)
	const tok1, tok2 = "mm-bot-token-one-1111", "mm-bot-token-two-2222"
	fm1.tokens[tok1] = mmUser{ID: testMMBotID, Username: "k9w_mm_1", IsBot: true}
	fm2.tokens[tok2] = mmUser{ID: testMMBotID, Username: "k9w_mm_2", IsBot: true}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm1.URL, ChannelID: testMMChanID, Token: tok1}, "root"); err != nil {
		t.Fatal(err)
	}
	client := func(cluster string) *mmClient {
		snap, err := e.s.loadSnap(ctx)
		if err != nil {
			t.Fatal(err)
		}
		c, _, _, _, err := e.s.mmClientFromData(snap.Data, cluster)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c1 := client(primaryID)
	pair := func(server string) {
		t.Helper()
		code, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.s.claimMMPairCode(ctx, code, testMMUserID, "alice_mm", tokenHash(tok1), server); err != nil {
			t.Fatal(err)
		}
		if _, err := e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", testMMUserID); err != nil {
			t.Fatal(err)
		}
	}
	pair(c1.apiURL)
	p, _, _ := e.s.PairingByMM(ctx, testMMUserID)
	if p.MMServer != c1.apiURL {
		t.Fatalf("pairing %+v", p)
	}
	if err := e.s.SetMattermost(ctx, "prod", MMConfigInput{APIURL: fm2.URL, ChannelID: testMMChanID, Token: tok2}, "root"); err != nil {
		t.Fatal(err)
	}
	c2 := client("prod")

	write := func(c *mmClient, tok, chType, text string) {
		e.s.onMMPosted(ctx, c, tokenHash(tok), mmBotSelf{id: testMMBotID, name: "bot"}, mmPostedEvent{
			ChannelType: chType, SenderName: "alice_mm",
			Post: mmPost{ID: "p-" + randomText(6), ChannelID: testMMChanID, UserID: testMMUserID, Message: text},
		}, func() []string { return []string{primaryID, "prod"} }, func(string) []string { return []string{"prod"} }, &mmUserCache{})
	}
	write(c2, tok2, "D", "unpair")
	if _, ok, _ := e.s.PairingByMM(ctx, testMMUserID); !ok {
		t.Fatal("the second server ended the pairing")
	}
	posts := fm2.allPosts()
	if len(posts) != 1 || !strings.Contains(posts[0].Message, "another chat server") {
		t.Fatalf("answer %+v", posts)
	}
	write(c2, tok2, "O", "@bot help")
	if n := len(fm2.allPosts()); n != 1 {
		t.Fatalf("%d answers in the channel", n-1)
	}

	// A pairing from before the server was stored: its bot says which it is.
	forget := func(bot string) {
		_ = e.s.mutatePrivate(context.Background(), func(st *privateState, _ time.Time) error {
			p := st.Pairings["alice"]
			p.MMServer, p.MMBot = "", bot
			st.Pairings["alice"] = p
			return nil
		})
	}
	forget(tokenHash(tok1))
	if e.s.mmImpostor(ctx, testMMUserID, c1.apiURL) || !e.s.mmImpostor(ctx, testMMUserID, c2.apiURL) {
		t.Fatal("the bot of the pairing does not say its server")
	}
	forget("gone") // two servers, and nothing says which
	if !e.s.mmImpostor(ctx, testMMUserID, c1.apiURL) || !e.s.mmImpostor(ctx, testMMUserID, c2.apiURL) {
		t.Fatal("a pairing of an unknown server was taken")
	}
	if e.s.mmImpostor(ctx, "somebody-else", c2.apiURL) {
		t.Fatal("a user without a pairing")
	}

	// From its own server the person is served.
	forget(tokenHash(tok1))
	write(c1, tok1, "D", "unpair")
	if _, ok, _ := e.s.PairingByMM(ctx, testMMUserID); ok {
		t.Fatal("the pairing was not ended by its owner")
	}
}
