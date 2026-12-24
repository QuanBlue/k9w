package alerts

import (
	"context"
	"maps"
	"slices"
	"testing"
)

// Every kind of chat message is handled with, in turn, each read and write of
// the store failing and each record unreadable: a failing store never makes
// k9w ask the assistant more often, and an unreadable record is not overwritten.
func TestChatMessagesUnderStoreFaults(t *testing.T) {
	e, fm, fs, _ := faultFixture(t)
	ctx := context.Background()
	window := AuthWindow{Username: "alice", UserID: "uid-alice", Epoch: 1, TOTPHash: "fp-alice"}
	tgW, mmW := window, window
	tgW.TGUserID, mmW.MMUserID = 700, testMMUserID
	if _, err := e.s.OpenAuthWindow(ctx, tgW); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.OpenMMAuthWindow(ctx, mmW); err != nil {
		t.Fatal(err)
	}
	tgCode, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelTelegram)
	if err != nil {
		t.Fatal(err)
	}
	mmCode, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelMattermost)
	if err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	seed := maps.Clone(fs.data)
	fs.mu.Unlock()

	opts := e.s.o
	tgHash, mmHash := tokenHash(testToken), tokenHash(testMMToken)
	self := botSelf{id: 42, name: "k9w_test_bot", canReadAllGroupMessages: true}
	mmSelf := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}

	group := func(text string, more ...func(*tgMessage)) func() {
		return func() {
			m := update(groupID, 7, text).Message
			for _, f := range more {
				f(m)
			}
			c, _ := newClient(e.tg.URL, testToken, opts.HTTPClient)
			e.s.onMessage(ctx, c, tgHash, self, m, []string{primaryID})
		}
	}
	private := func(text string) func() {
		return func() {
			c, _ := newClient(e.tg.URL, testToken, opts.HTTPClient)
			e.s.onMessage(ctx, c, tgHash, self, update(700, 700, text).Message, []string{primaryID})
		}
	}
	replyTo := func(from tgUser, text string) func(*tgMessage) {
		return func(m *tgMessage) { m.ReplyTo = &tgMessage{MessageID: 5, From: &from, Chat: m.Chat, Text: text} }
	}
	other := tgUser{ID: 99, IsBot: true, Username: "other_bot"}
	mmPost := func(channelType, channel, text, root string) func() {
		return func() {
			c, err := newMMClientWithPolicy(fm.URL, "", testMMToken, e.s.mmHTTP, e.s.mmWSHTTP, e.s.mmNetPolicy(), e.s.mmGateFor(mmHash))
			if err != nil {
				t.Fatal(err)
			}
			post := mmPost{ID: "post00000000000000000000aa", ChannelID: channel, UserID: testMMUserID, Message: text, RootID: root}
			e.s.onMMPosted(ctx, c, mmHash, mmSelf, mmPostedEvent{ChannelType: channelType, SenderName: "alice_mm", Post: post},
				func() []string { return []string{primaryID} }, func(string) []string { return []string{primaryID} }, &mmUserCache{})
		}
	}
	messages := map[string]func(){
		"ask":                group("/ask are the pods fine?"),
		"ask unnamed reply":  group("/ask why?", replyTo(other, "something")),
		"ask other bot":      group("/ask@k9w_test_bot why?", replyTo(other, "something")),
		"empty ask":          group("/ask"),
		"mention":            group("@k9w_test_bot status?"),
		"reply to the bot":   group("and now?", replyTo(tgUser{ID: 42, IsBot: true, Username: "k9w_test_bot"}, "[default] pods")),
		"new":                group("/new"),
		"new with question":  group("/new how are you?"),
		"help":               group("/help"),
		"pair in group":      group("/pair ABCDE"),
		"link":               group("/link " + tgCode),
		"wrong link":         group("/link WRONGONE"),
		"start":              group("/start"),
		"other chat":         group("/ask hi", func(m *tgMessage) { m.Chat.ID = -100999 }),
		"other chat link":    group("/link "+tgCode, func(m *tgMessage) { m.Chat.ID = -100999 }),
		"migrated":           group("", func(m *tgMessage) { m.MigrateToChatID = -100777 }),
		"private help":       private("/help"),
		"private start":      private("/start"),
		"private lock":       private("/lock"),
		"private unpair":     private("/unpair"),
		"private status":     private("/status"),
		"private new":        private("/new"),
		"private secret":     private("/secret web/db"),
		"private otp":        private("123456"),
		"private bad otp":    private("000000"),
		"private question":   private("how is web?"),
		"private pair":       private("/pair ABCDE"),
		"chat ask":           mmPost("O", testMMChanID, "@k9w_mm_bot how is web?", ""),
		"chat new":           mmPost("O", testMMChanID, "@k9w_mm_bot new", ""),
		"chat help":          mmPost("O", testMMChanID, "@k9w_mm_bot help", ""),
		"chat reply":         mmPost("O", testMMChanID, "and now?", "root0000000000000000000000"),
		"chat link":          mmPost("O", testMMChanID2, "@k9w_mm_bot link "+mmCode, ""),
		"chat wrong link":    mmPost("O", testMMChanID2, "@k9w_mm_bot link NOPE", ""),
		"chat other channel": mmPost("O", testMMChanID2, "@k9w_mm_bot hi", ""),
		"direct help":        mmPost("D", testMMDMChan, "help", ""),
		"direct lock":        mmPost("D", testMMDMChan, "lock", ""),
		"direct unpair":      mmPost("D", testMMDMChan, "unpair", ""),
		"direct status":      mmPost("D", testMMDMChan, "status", ""),
		"direct new":         mmPost("D", testMMDMChan, "new", ""),
		"direct secret":      mmPost("D", testMMDMChan, "secret web/db", ""),
		"direct otp":         mmPost("D", testMMDMChan, "123456", ""),
		"direct bad otp":     mmPost("D", testMMDMChan, "000000", ""),
		"direct question":    mmPost("D", testMMDMChan, "how is web?", ""),
		"direct pair":        mmPost("D", testMMDMChan, "pair ABCDE", ""),
	}
	records := []string{keyPrivate, clusterKey(primaryID, keyChannels), clusterKey(primaryID, keySettings),
		clusterKey(primaryID, keyRuntime), botKey(tgHash), mmBotKey(mmHash)}
	for _, name := range slices.Sorted(maps.Keys(messages)) {
		send := messages[name]
		run := func(prepare func()) (asked, loads, saves int) {
			fs.reset(seed)
			prepare()
			s, err := New(opts) // fresh rate limits and caches
			if err != nil {
				t.Fatal(err)
			}
			e.s = s
			before := aiQuestions(e.ai)
			send()
			for len(e.s.asks) > 0 {
				e.s.answerOne(ctx, <-e.s.asks)
			}
			loads, saves = fs.counts()
			return aiQuestions(e.ai) - before, loads, saves
		}
		clean, loads, saves := run(func() {})
		for k := 1; k <= loads; k++ {
			if asked, _, _ := run(func() { fs.failLoad = k }); asked > clean {
				t.Errorf("%s: load %d failing asked the assistant", name, k)
			}
			for _, rec := range records {
				if asked, _, _ := run(func() { fs.spoilFrom, fs.spoilKey = k, rec }); asked > clean {
					t.Errorf("%s: %s unreadable asked the assistant", name, rec)
				}
			}
		}
		for k := 1; k <= saves; k++ {
			if asked, _, _ := run(func() { fs.failSave = k }); asked > clean {
				t.Errorf("%s: save %d failing asked the assistant", name, k)
			}
		}
		// Counters and conversation memory start over; what people set up never does.
		for _, rec := range []string{keyPrivate, clusterKey(primaryID, keyChannels), clusterKey(primaryID, keySettings)} {
			bad := maps.Clone(seed)
			bad[rec] = []byte("{")
			run(func() { fs.reset(bad) })
			if got := string(fs.get(rec)); got != "{" {
				t.Errorf("%s: overwrote the unreadable %s with %q", name, rec, got)
			}
		}
	}
}
