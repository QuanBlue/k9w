package alerts

import (
	"context"
	"crypto/sha256"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func mmDirectClient(t *testing.T, e *env, fm *fakeMM, token string) (*mmClient, *mmMessenger) {
	t.Helper()
	hash := tokenHash(token)
	openMMGate(e.s.mmGateFor(hash))
	c, err := newMMClientWithPolicy(fm.URL, "", token, e.s.mmHTTP, e.s.mmWSHTTP, e.s.mmNetPolicy(), e.s.mmGateFor(hash))
	if err != nil {
		t.Fatal(err)
	}
	return c, &mmMessenger{c: c, botUserID: testMMBotID}
}

var mmTestSelf = mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}

func mmDeliver(e *env, c *mmClient, channelType, channel, text, root string, edited bool) {
	post := mmPost{ID: "post00000000000000000000aa", ChannelID: channel, UserID: testMMUserID, Message: text, RootID: root}
	e.s.onMMPosted(context.Background(), c, tokenHash(testMMToken), mmTestSelf, mmPostedEvent{ChannelType: channelType, SenderName: "alice_mm", Post: post, Edited: edited},
		func() []string { return []string{primaryID} }, func(string) []string { return []string{primaryID} }, &mmUserCache{})
}

// seedEdit remembers the post mmDeliver sends as a question already asked, so
// that an edit of it is taken.
func seedEdit(e *env, c *mmClient, channel string, private bool) {
	key := questionKey{channel: ChannelMattermost, server: c.apiURL, bot: tokenHash(testMMToken), chat: channel, message: "post00000000000000000000aa"}
	e.s.questions = map[questionKey]*questionState{key: {createdAt: e.clock.now(), private: private,
		latest: &questionSource{key: key, author: testMMUserID, textHash: sha256.Sum256([]byte("before"))}}}
}

func TestMMUserNameCacheIsBounded(t *testing.T) {
	e, fm, _ := newMMEnv(t, nil)
	c, _ := mmDirectClient(t, e, fm, testMMToken)
	uc := &mmUserCache{users: map[string]mmUser{}}
	for i := range maxMMUserCache {
		uc.users[strconv.Itoa(i)] = mmUser{}
	}
	if got := uc.resolveName(t.Context(), c, testMMUserID, ""); got != "alice_mm" || len(uc.users) != 1 {
		t.Fatalf("name %q, %d cached", got, len(uc.users))
	}
}

// The server's hello names no user: the bot asks who it is.
func TestMMBotIdentifiesItselfWhenHelloDoesNot(t *testing.T) {
	for name, fail := range map[string]bool{"known": false, "refused": true} {
		t.Run(name, func(t *testing.T) {
			e, fm, _ := newMMEnv(t, nil)
			hash := tokenHash(testMMToken)
			openMMGate(e.s.mmGateFor(hash))
			fm.mu.Lock()
			fm.wsHelloEmpty = true
			fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
				if fail && strings.HasSuffix(r.URL.Path, "/users/me") {
					w.WriteHeader(http.StatusInternalServerError)
					return true
				}
				return false
			}
			fm.mu.Unlock()
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				e.s.mmRunToken(ctx, testMMToken, hash, fm.URL, fm.wsURL(), func() []string { return nil }, func(string) []string { return nil })
			}()
			defer func() { cancel(); <-done }()
			eventually(t, "bot state", func() bool {
				bs, err := read[mmBotState](ctx, e.s.o.Backend, mmBotKey(hash))
				if err != nil {
					return false
				}
				if fail {
					return bs.LastError != "" && bs.BotID == ""
				}
				return bs.State == MMStateOK && bs.BotID == testMMBotID
			})
		})
	}
}

func TestMMUnlinkedReplyStopsWhenItsMemoryIsFull(t *testing.T) {
	e, fm, _ := newMMEnv(t, nil)
	_, m := mmDirectClient(t, e, fm, testMMToken)
	hash := tokenHash(testMMToken)
	if err := mutate(t.Context(), e.s.o.Backend, mmBotKey(hash), func(bs *mmBotState) error {
		bs.NotLinked = map[string]time.Time{}
		for i := range maxNotLinked {
			bs.NotLinked[strconv.Itoa(i)] = e.clock.now()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.s.mmNotLinked(t.Context(), hash, m, testMMChanID, "", "new-one", "hello")
	if got := mmPostTexts(fm); len(got) != 0 {
		t.Fatalf("posts: %q", got)
	}
}

// Edits that k9w must not act on: they stay silent and ask nothing.
func TestMMIgnoredEdits(t *testing.T) {
	for _, tc := range []struct {
		name, channelType, channel, text string
		private, known                   bool
	}{
		{"never asked", "O", testMMChanID, "@k9w_mm_bot how is web?", false, false},
		{"channel type changed", "D", testMMDMChan, "how is web?", false, true},
		{"into a link claim", "O", testMMChanID, "@k9w_mm_bot link ABCDE", false, true},
		{"into a command", "O", testMMChanID, "@k9w_mm_bot help", false, true},
		{"a code after new", "O", testMMChanID, "@k9w_mm_bot new 123456", false, true},
		{"private code", "D", testMMDMChan, "123456", true, true},
		{"private command", "D", testMMDMChan, "unpair", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, fm, fs, seed := faultFixture(t)
			fs.reset(seed)
			c, _ := mmDirectClient(t, e, fm, testMMToken)
			if tc.known {
				seedEdit(e, c, tc.channel, tc.private)
			}
			before := len(mmPostTexts(fm))
			mmDeliver(e, c, tc.channelType, tc.channel, tc.text, "", true)
			if got := mmPostTexts(fm)[before:]; len(got) != 0 || len(e.s.asks) != 0 {
				t.Fatalf("posts %q, %d queued", got, len(e.s.asks))
			}
			if _, found, err := e.s.PairingByMM(t.Context(), testMMUserID); err != nil || !found {
				t.Fatalf("pairing gone: %v %v", found, err)
			}
		})
	}
}

// A second channel record on the same chat channel, with another bot, is not
// this bot's: the message is answered once, for this bot's record.
func TestMMChannelRecordOfAnotherBotIsSkipped(t *testing.T) {
	e, fm, fs, seed := faultFixture(t)
	fs.reset(seed)
	if err := e.s.SetChannels(t.Context(), primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID},
		{ID: "other", Name: "Other", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken2},
	}}, "root"); err != nil {
		t.Fatal(err)
	}
	c, _ := mmDirectClient(t, e, fm, testMMToken)
	mmDeliver(e, c, "O", testMMChanID, "@k9w_mm_bot how is web?", "", false)
	if len(e.s.asks) != 1 {
		t.Fatalf("%d queued: %s", len(e.s.asks), e.logs.String())
	}
	if q := <-e.s.asks; q.channelID != ChannelMattermost {
		t.Fatalf("channel %q", q.channelID)
	}
}

func TestMMMuteNeedsAReplyToAnAlert(t *testing.T) {
	e, fm, fs, seed := faultFixture(t)
	fs.reset(seed)
	c, _ := mmDirectClient(t, e, fm, testMMToken)
	mmDeliver(e, c, "O", testMMChanID, "@k9w_mm_bot mute", "", false)
	got := mmPostTexts(fm)
	if len(got) == 0 || !strings.Contains(got[len(got)-1], "Reply to a recent firing or repeat alert") {
		t.Fatalf("posts: %q", got)
	}
}

func TestDeliveryLookupSkipsAnUnreadableCluster(t *testing.T) {
	e := newEnv(t, nil)
	data := map[string][]byte{clusterKey("a", keyRuntime): []byte("{"), clusterKey("b", keyRuntime): []byte(`{"deliveries":[{"id":"d1"}]}`)}
	if cid, _, ok := e.s.findDeliveryByID(data, []string{"a", "b"}, "d1"); !ok || cid != "b" {
		t.Fatalf("%q %v", cid, ok)
	}
}

func TestMMPairedAccountNeedsAccountsAndAMatchingWindow(t *testing.T) {
	e, _, fs, seed := faultFixture(t)
	fs.reset(seed)
	p, acct, state, err := e.s.checkPairedMMAccount(t.Context(), testMMUserID)
	if err != nil || state != pairOK {
		t.Fatal(state, err)
	}
	if _, err := e.s.OpenMMAuthWindow(t.Context(), AuthWindow{Username: "alice", UserID: acct.ID, MMUserID: testMMUserID, Epoch: acct.SessionEpoch, TOTPHash: acct.TOTPFingerprint}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := e.s.mmWindowValid(t.Context(), p, acct); !ok || err != nil {
		t.Fatal("window not valid", ok, err)
	}
	// Signing out everywhere closes it.
	later := acct
	later.SessionEpoch++
	if _, ok, err := e.s.mmWindowValid(t.Context(), p, later); ok || err != nil {
		t.Fatal("stale window accepted", ok, err)
	}
	e.s.o.Auth = nil
	if _, _, state, err := e.s.checkPairedMMAccount(t.Context(), testMMUserID); state != pairUnavailable || err != nil {
		t.Fatal(state, err)
	}
}

func TestMMSecretOfferAfterRefusalNeedsAValidObjectAndPairing(t *testing.T) {
	e, fm, _ := newMMEnv(t, nil)
	_, m := mmDirectClient(t, e, fm, testMMToken)
	q := ask{cluster: primaryID, chat: testMMDMChan, mmUserID: testMMUserID}
	e.s.offerMMSecretAfterRefusal(t.Context(), m, q, SecretRef{Namespace: "Not Valid", Name: "db"})
	e.s.offerMMSecretAfterRefusal(t.Context(), m, q, SecretRef{Namespace: "web", Name: "db"}) // not paired
	if got := mmPostTexts(fm); len(got) != 0 {
		t.Fatalf("posts: %q", got)
	}
}

// Whichever read or write fails while a Secret is requested, the person is told
// it is unavailable and gets no link.
func TestMMSecretRequestStoreFailures(t *testing.T) {
	for _, window := range []bool{false, true} {
		e, fm, fs, seed := faultFixture(t)
		fs.reset(seed)
		p, acct, state, err := e.s.checkPairedMMAccount(t.Context(), testMMUserID)
		if err != nil || state != pairOK {
			t.Fatal(state, err)
		}
		st, err := e.s.Settings(t.Context(), primaryID)
		if err != nil {
			t.Fatal(err)
		}
		st.PrivateSecrets = true
		if _, err := e.s.PutSettings(t.Context(), primaryID, st); err != nil {
			t.Fatal(err)
		}
		if window {
			if _, err := e.s.OpenMMAuthWindow(t.Context(), AuthWindow{Username: "alice", UserID: acct.ID, MMUserID: testMMUserID, Epoch: acct.SessionEpoch, TOTPHash: acct.TOTPFingerprint}); err != nil {
				t.Fatal(err)
			}
		}
		fs.mu.Lock()
		seed = fs.data
		fs.mu.Unlock()
		_, m := mmDirectClient(t, e, fm, testMMToken)
		run := func(load, save int) (string, int, int) {
			fs.reset(seed)
			fs.failLoad, fs.failSave = load, save
			before := len(mmPostTexts(fm))
			e.s.mmRequestSecret(t.Context(), m, tokenHash(testMMToken), testMMDMChan, testMMUserID, p, acct, primaryID, "web", "db", "")
			got := mmPostTexts(fm)[before:]
			loads, saves := fs.counts()
			return strings.Join(got, "\n"), loads, saves
		}
		_, loads, saves := run(0, 0)
		unavailable := 0
		for k := 1; k <= loads+saves; k++ {
			var reply string
			if k <= loads {
				reply, _, _ = run(k, 0)
			} else {
				reply, _, _ = run(0, k-loads)
			}
			if strings.Contains(reply, mmUnavailableText) {
				unavailable++
				if strings.Contains(reply, "Open Secret in k9w") {
					t.Errorf("window %v, fault %d: link and failure: %q", window, k, reply)
				}
			}
		}
		if unavailable < 3 {
			t.Errorf("window %v: %d of %d faults told the person", window, unavailable, loads+saves)
		}
	}
}

func TestMMSecretLinkNeedsReadableSettings(t *testing.T) {
	e, fm, fs, seed := faultFixture(t)
	fs.reset(seed)
	_, m := mmDirectClient(t, e, fm, testMMToken)
	fs.failLoad = 1
	e.s.sendMMSecretLink(t.Context(), m, testMMDMChan, Pairing{}, AccountInfo{}, SecretRequest{Cluster: primaryID}, "ok\n")
	if got := mmPostTexts(fm); !slices.Contains(got, "ok\n"+mmUnavailableText) {
		t.Fatalf("posts: %q", got)
	}
}

func TestMMDirectQuestionInAThreadIsAnsweredThere(t *testing.T) {
	e, fm, fs, seed := faultFixture(t)
	fs.reset(seed)
	if _, err := e.s.OpenMMAuthWindow(t.Context(), AuthWindow{Username: "alice", UserID: "uid-alice", MMUserID: testMMUserID, Epoch: 1, TOTPHash: "fp-alice"}); err != nil {
		t.Fatal(err)
	}
	c, _ := mmDirectClient(t, e, fm, testMMToken)
	mmDeliver(e, c, "D", testMMDMChan, "how is web?", "thread00000000000000000000", false)
	select {
	case q := <-e.s.asks:
		if q.replyTo != "thread00000000000000000000" {
			t.Fatalf("reply to %q", q.replyTo)
		}
	default:
		t.Fatalf("not queued: %q", mmPostTexts(fm))
	}
}

func TestMMLinkedMessageShowsTheClusterName(t *testing.T) {
	got := formatMMLinked("prod", "Production_EU", "bot")
	if !strings.Contains(got, `**Production\_EU** (`+"`prod`"+`)`) {
		t.Fatalf("got %q", got)
	}
}
