package alerts

import (
	"context"
	"maps"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
)

// A queued question is answered only after the link, the account and the
// private window were read again: whichever read fails or whichever record is
// unreadable, the assistant is either asked with everything checked or not at
// all, and a refusal is never audited as a success.
func TestQueuedQuestionsFailClosed(t *testing.T) {
	e, fm, fs, seed := faultFixture(t)
	ctx := t.Context()
	window := AuthWindow{Username: "alice", UserID: "uid-alice", Epoch: 1, TOTPHash: "fp-alice"}
	tgW, mmW := window, window
	tgW.TGUserID, mmW.MMUserID = 700, testMMUserID
	if _, err := e.s.OpenAuthWindow(ctx, tgW); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.OpenMMAuthWindow(ctx, mmW); err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	seed = maps.Clone(fs.data)
	fs.mu.Unlock()

	tgHash, mmHash := tokenHash(testToken), tokenHash(testMMToken)
	openMMGate(e.s.mmGateFor(mmHash))
	mmc, err := newMMClientWithPolicy(fm.URL, "", testMMToken, e.s.mmHTTP, e.s.mmWSHTTP, e.s.mmNetPolicy(), e.s.mmGateFor(mmHash))
	if err != nil {
		t.Fatal(err)
	}
	mmMsg := &mmMessenger{c: mmc, botUserID: testMMBotID}
	tgc, err := newClient(e.tg.URL, testToken, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	tgMsg := e.s.tgMessenger(tgc)
	asks := map[string]ask{
		"telegram group":      {cluster: primaryID, chat: formatTGID(groupID), user: tgUser{ID: 7}},
		"telegram group, bot": {cluster: primaryID, chat: formatTGID(groupID), user: tgUser{ID: 7}, botHash: tgHash, msg: tgMsg},
		"telegram private":    {cluster: primaryID, chat: "700", user: tgUser{ID: 700}, private: true, username: "alice", botHash: tgHash, msg: tgMsg},
		"chat channel":        {cluster: primaryID, channel: ChannelMattermost, chat: testMMChanID, mmUserID: testMMUserID, msg: mmMsg},
		"chat channel, bot":   {cluster: primaryID, channel: ChannelMattermost, chat: testMMChanID, mmUserID: testMMUserID, botHash: mmHash, msg: mmMsg},
		"chat direct":         {cluster: primaryID, channel: ChannelMattermost, chat: testMMDMChan, private: true, username: "alice", mmUserID: testMMUserID, botHash: mmHash, msg: mmMsg},
	}
	records := []string{keyPrivate, clusterKey(primaryID, keyChannels), clusterKey(primaryID, keySettings), botKey(tgHash), mmBotKey(mmHash)}
	lastOutcome := func() audit.Outcome {
		e.audit.mu.Lock()
		defer e.audit.mu.Unlock()
		if len(e.audit.events) == 0 {
			return audit.Success
		}
		return e.audit.events[len(e.audit.events)-1].Outcome
	}
	for name, q := range asks {
		q.text = "are the pods fine?"
		run := func(prepare func()) (asked, loads int) {
			fs.reset(seed)
			prepare()
			before := aiQuestions(e.ai)
			e.audit.mu.Lock()
			e.audit.events = nil
			e.audit.mu.Unlock()
			e.s.answerOne(context.Background(), q)
			n, _ := fs.counts()
			return aiQuestions(e.ai) - before, n
		}
		asked, loads := run(func() {})
		if asked != 1 {
			t.Fatalf("%s: asked %d times with a working store (%s)", name, asked, e.logs.String())
		}
		for k := 1; k <= loads; k++ {
			if asked, _ := run(func() { fs.failLoad = k }); asked == 0 && lastOutcome() == audit.Success {
				t.Errorf("%s: load %d failed, refused without a failure record", name, k)
			}
			for _, rec := range records {
				if asked, _ := run(func() { fs.spoilFrom, fs.spoilKey = k, rec }); asked == 0 && lastOutcome() == audit.Success {
					t.Errorf("%s: %s unreadable from load %d, refused without a record", name, rec, k)
				}
			}
		}
	}
}

// openMMGate lifts the send limits of a bot token: the fault tests send far
// more messages than a minute allows, and would only wait.
func openMMGate(g *mmTokenGate) {
	const many = 1 << 30
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reqsPerMin, g.postsPerMin, g.burst, g.tokens = many, many, many, many
}
