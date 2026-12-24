package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/store"
)

type eventList struct {
	mu  sync.Mutex
	got []events.Event
}

func (l *eventList) Add(e events.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, e)
}

func tgClientFor(t *testing.T, e *env, token string) *client {
	t.Helper()
	c, err := newClient(e.tg.URL, token, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func failTG(e *env, method string) {
	e.tg.mu.Lock()
	defer e.tg.mu.Unlock()
	if e.tg.fail == nil {
		e.tg.fail = map[string]string{}
	}
	e.tg.fail[method] = "nope"
}

func TestForgettingABotKnownOnlyInMemoryWritesNothing(t *testing.T) {
	fs := &faultStore{}
	e := newEnv(t, func(o *Options) { o.Backend = fs })
	key := tgAdminKey{tokHash: "h", chatID: groupID}
	e.s.tgNonK9wBots = map[tgAdminKey][]nonK9wBot{key: {{ID: 9, Username: "other_bot", At: e.clock.now()}}}
	e.s.forgetNonK9wBot(t.Context(), "h", groupID, tgUser{ID: 9, Username: "other_bot"}, nil)
	if _, ok := e.s.tgNonK9wBots[key]; ok {
		t.Fatalf("still remembered: %v", e.s.tgNonK9wBots)
	}
	if _, saves := fs.counts(); saves != 0 {
		t.Fatalf("%d writes", saves)
	}
}

// Another update of the same chat hints while this one asks for the bot's
// status: the group is hinted once, not twice.
func TestPrivacyHintIsNotRepeatedByAConcurrentUpdate(t *testing.T) {
	e := newEnv(t, nil)
	key := tgAdminKey{tokHash: "h", chatID: groupID}
	e.tg.mu.Lock()
	e.tg.onCall = func(method, _, _ string, _ int64, _ []button) (bool, int, string, int) {
		if method == "getChatMember" {
			e.s.tgHintMu.Lock()
			e.s.tgPrivacyHintAt = map[tgAdminKey]time.Time{key: e.clock.now()}
			e.s.tgHintMu.Unlock()
		}
		return false, 0, "", 0
	}
	e.tg.mu.Unlock()
	m := update(groupID, 7, "/ask@other_bot hi").Message
	e.s.maybeHintPrivacy(t.Context(), tgClientFor(t, e, testToken), "h", botSelf{id: 42, name: "k9w_test_bot"}, m, "other_bot", true)
	if got := e.tg.messages(); len(got) != 0 {
		t.Fatalf("hinted again: %+v", got)
	}
}

func TestGroupLinkedByTheDeploymentFileKeepsItsTitle(t *testing.T) {
	e, _ := fileEnv(t, map[string]any{"chatId": groupID}, nil, false, nil)
	e.s.onMessage(t.Context(), tgClientFor(t, e, testToken), tokenHash(testToken), botSelf{id: 42, name: "k9w_test_bot"},
		update(groupID, 7, "hello").Message, []string{primaryID})
	if title, _ := e.s.cachedTGChatTitle(groupID); title != "Ops team" {
		t.Fatalf("title %q", title)
	}
}

// A code of another bot of this k9w sharing the group is that bot's to claim:
// this one says nothing and counts no wrong try.
func TestLinkCodeOfAnotherBotIsLeftToIt(t *testing.T) {
	e := newEnv(t, nil)
	storeChannels(t, e,
		ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true},
		ChannelRecord{ID: "second", Name: "Second", Type: ChannelTelegram, Enabled: true,
			Link: &Link{CodeHash: hashCode("ABCDE"), CodeExpires: e.clock.now().Add(time.Minute)}})
	e.deliver(t, update(groupID, 7, "/link ABCDE"))
	if got := e.tg.messages(); len(got) != 0 {
		t.Fatalf("answered: %+v", got)
	}
	if recs := storedChannels(t, e); recs[1].Link.Tries != 0 {
		t.Fatalf("tries %d", recs[1].Link.Tries)
	}
}

func TestLinkCodeScanSkipsAnUnreadableCluster(t *testing.T) {
	now := time.Now()
	good, err := json.Marshal(channelStore{Channels: []ChannelRecord{{Type: ChannelTelegram, Link: &Link{CodeHash: hashCode("ABCDE"), CodeExpires: now.Add(time.Minute)}}}})
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{clusterKey("broken", keyChannels): []byte("{"), clusterKey(primaryID, keyChannels): good}
	for range 8 { // map order
		if !pendingTGCodeElsewhere(data, "abcde", now) {
			t.Fatal("pending code not found")
		}
	}
}

func TestEmptyAskWhosePromptFailsIsLogged(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	failTG(e, "sendMessage")
	e.deliver(t, update(groupID, 7, "/ask"))
	if !strings.Contains(e.logs.String(), "cannot ask for the question") || aiQuestions(e.ai) != 0 {
		t.Fatalf("log: %s", e.logs.String())
	}
}

// A one-time code typed into an edit of /new must not reach the assistant.
func TestCodeEditedIntoNewIsNotAsked(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	u := update(groupID, 7, "/new how are the pods?")
	e.deliver(t, u, telegramEdit(u, "/new 123456"))
	e.ai.mu.Lock()
	defer e.ai.mu.Unlock()
	if len(e.ai.questions) != 1 || e.ai.questions[0].Text != "how are the pods?" {
		t.Fatalf("questions: %+v", e.ai.questions)
	}
}

func TestLimitedChatUserIsRecordedOnItsChannel(t *testing.T) {
	sink := &eventList{}
	e := newEnv(t, func(o *Options) { o.Events = sink })
	e.s.noteLimited(t.Context(), ask{cluster: primaryID, channel: ChannelMattermost, mmUserID: testMMUserID}, DefaultSettings().Identity)
	if len(sink.got) != 1 || sink.got[0].Channel != events.ChannelMattermost || sink.got[0].Sender != testMMUserID {
		t.Fatalf("events: %+v", sink.got)
	}
}

// The assistant was switched back on between the check and the message: the
// reply still says the chat is off.
func TestChatOffMessageWithChatOn(t *testing.T) {
	e := newEnv(t, nil)
	st := DefaultSettings()
	st.Chat = true
	if got := e.s.chatOffMessage(ask{cluster: primaryID}, st); got != chatOffHTML {
		t.Fatalf("got %q", got)
	}
}

func TestDrainTellsOnlyWaitingCurrentQuestions(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	chat := formatTGID(groupID)
	old := &questionSource{state: &questionState{latest: &questionSource{}}}
	e.s.asks <- ask{cluster: primaryID, chat: chat, user: tgUser{ID: 1}, text: "replaced", source: old}
	// No messenger kept with the question: one is found again for the cluster.
	e.s.asks <- ask{cluster: primaryID, chat: chat, user: tgUser{ID: 2}, text: "waiting"}
	e.s.drainAsks()
	got := e.tg.messages()
	if len(got) != 1 || !strings.Contains(got[0].Text, "restarted or handed over") {
		t.Fatalf("messages: %+v", got)
	}
}

func TestFailedChatChannelSendIsNotRetriedAsPlainText(t *testing.T) {
	e := newEnv(t, nil)
	boom := errors.New("down")
	m := stubMessenger{kind: ChannelMattermost, send: func() (string, error) { return "", boom }}
	// stubMessenger has no SendPlain: a plain retry would panic.
	if _, err := e.s.sendChunkWithFallback(t.Context(), m, "c", "body", "", nil); !errors.Is(err, boom) {
		t.Fatalf("err %v", err)
	}
}

func TestErrorThatCannotReplaceTheProgressPostIsSentAnew(t *testing.T) {
	e := newEnv(t, nil)
	failTG(e, "editMessageText")
	src := &questionSource{edited: true, answering: true, state: &questionState{}}
	m := e.s.tgMessenger(tgClientFor(t, e, testToken))
	if !e.s.deliverError(t.Context(), m, ask{cluster: primaryID, chat: formatTGID(groupID), source: src}, "77", "oops") {
		t.Fatal("not delivered")
	}
	sent := e.tg.messages()
	if len(sent) != 1 || !strings.HasSuffix(sent[0].Text, "oops") || sent[0].Text == "oops" {
		t.Fatalf("sent: %+v", sent)
	}
	e.tg.mu.Lock()
	deleted := slices.Clone(e.tg.deleted)
	e.tg.mu.Unlock()
	if len(deleted) != 1 || deleted[0].MessageID != 77 {
		t.Fatalf("deleted: %+v", deleted)
	}
	if !slices.Equal(src.state.answers, []string{strconv.FormatInt(sent[0].ID, 10)}) {
		t.Fatalf("answers %v, sent %d", src.state.answers, sent[0].ID)
	}
}

// An edited question whose answer grew: the first part replaces the old post,
// the rest follows it, unthreaded in Telegram.
func TestLongAnswerToAnEditedQuestionReusesTheOldPost(t *testing.T) {
	e := newEnv(t, nil)
	m := e.s.tgMessenger(tgClientFor(t, e, testToken))
	q := ask{cluster: primaryID, chat: formatTGID(groupID), replyTo: "5", source: &questionSource{edited: true}}
	sent, ok := e.s.deliverChunks(t.Context(), m, q, "77", []string{"one", "two"}, nil)
	msgs := e.tg.messages()
	e.tg.mu.Lock()
	edits := slices.Clone(e.tg.edits)
	e.tg.mu.Unlock()
	if !ok || len(sent) != 2 || sent[0] != "77" || len(edits) != 1 || edits[0].Text != "one" {
		t.Fatalf("sent %v %v, edits %+v", sent, ok, edits)
	}
	if len(msgs) != 1 || msgs[0].Text != "two" || msgs[0].ReplyTo != 0 {
		t.Fatalf("messages: %+v", msgs)
	}
}

func TestActiveConversationOfAnotherChannelIsNotShared(t *testing.T) {
	now := time.Now()
	rt := runtime{ActiveChannels: map[string]activeConv{"a": {Conv: "c-a", At: now}}}
	if got := activeConvFor(rt, "b", "legacy", now, now); got != "" {
		t.Fatalf("channel b got %q", got)
	}
	if got := activeConvFor(rt, "a", "legacy", now, now); got != "c-a" {
		t.Fatalf("channel a got %q", got)
	}
}

func TestQueuedQuestionPicksItsOwnTelegramBot(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	chat := "-100666"
	storeChannels(t, e, ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true})
	snap := snapData(t, e)
	for _, q := range []ask{
		{cluster: primaryID, chat: chat, channelID: "missing", botHash: tokenHash(testToken)},
		{cluster: primaryID, chat: chat, botHash: tokenHash(testToken2)},
	} {
		if m, err := e.s.resolveAskMessengerFromData(snap, q); !errors.Is(err, errNoToken) || m != nil {
			t.Fatalf("%+v: %v %v", q, m, err)
		}
	}
	if m, err := e.s.resolveAskMessengerFromData(snap, ask{cluster: primaryID, botHash: tokenHash(testToken)}); err != nil || m == nil {
		t.Fatalf("own bot: %v %v", m, err)
	}
}

func TestQueuedChatQuestionWithoutAUsableChannel(t *testing.T) {
	e, _, fs, seed := faultFixture(t)
	fs.reset(seed)
	q := ask{cluster: primaryID, channel: ChannelMattermost, chat: testMMChanID, botHash: tokenHash(testMMToken)}
	if m, err := e.s.resolveAskMessengerFromData(maps.Clone(seed), q); err != nil || m == nil {
		t.Fatalf("usable: %v %v", m, err)
	}
	other := q
	other.channelID = "missing"
	if _, err := e.s.resolveAskMessengerFromData(maps.Clone(seed), other); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("other channel: %v", err)
	}
	// The stored server address is one k9w refuses to talk to.
	recs := storedChannels(t, e)
	for i := range recs {
		if recs[i].Type == ChannelMattermost {
			recs[i].MM.APIURL, recs[i].MM.WSURL = "http://remote.example.com", ""
		}
	}
	storeChannels(t, e, recs...)
	if _, err := e.s.resolveAskMessengerFromData(snapData(t, e), q); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("bad address: %v", err)
	}
}

func TestReplacedQuestionIsNotAnswered(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	src := &questionSource{state: &questionState{latest: &questionSource{}}}
	e.s.answerOne(t.Context(), ask{cluster: primaryID, chat: formatTGID(groupID), text: "q", source: src})
	if aiQuestions(e.ai) != 0 || len(e.tg.messages()) != 0 {
		t.Fatal("answered a replaced question")
	}
}

func TestPrivateQuestionWithoutItsBotIsRefused(t *testing.T) {
	e, _, fs, seed := faultFixture(t)
	fs.reset(seed)
	tgm := e.s.tgMessenger(tgClientFor(t, e, testToken))
	for _, q := range []ask{
		{cluster: primaryID, chat: "700", user: tgUser{ID: 700}, private: true, username: "alice", text: "q"},
		{cluster: primaryID, channel: ChannelMattermost, chat: testMMDMChan, private: true, username: "alice", mmUserID: testMMUserID, text: "q"},
	} {
		q.msg = tgm
		e.s.answerOne(t.Context(), q)
	}
	if aiQuestions(e.ai) != 0 {
		t.Fatal("asked without knowing the bot")
	}
}

// The linked group has two bots; the question came through the second one.
func TestGroupQuestionIsCheckedAgainstItsOwnBot(t *testing.T) {
	e, _, fs, seed := faultFixture(t)
	fs.reset(seed)
	recs := storedChannels(t, e)
	for i := range recs {
		if recs[i].Type == ChannelTelegram {
			recs[i].Link = &Link{ChatID: groupID2}
		}
	}
	storeChannels(t, e, recs...)
	e.s.answerOne(t.Context(), ask{cluster: primaryID, chat: formatTGID(groupID2), user: tgUser{ID: 7}, botHash: tokenHash(testToken2), text: "q"})
	if aiQuestions(e.ai) != 1 {
		t.Fatalf("asked %d: %s", aiQuestions(e.ai), e.logs.String())
	}
}

func TestEditedQuestionWithoutAnAnswerYetShowsTheEditMarker(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	src := &questionSource{edited: true, state: &questionState{}}
	src.state.latest = src
	var first []string
	e.tg.mu.Lock()
	e.tg.onCall = func(method, text, _ string, _ int64, _ []button) (bool, int, string, int) {
		if method == "sendMessage" {
			first = append(first, text)
		}
		return false, 0, "", 0
	}
	e.tg.mu.Unlock()
	e.s.answerOne(t.Context(), ask{cluster: primaryID, chat: formatTGID(groupID), user: tgUser{ID: 7}, text: "q", source: src})
	e.tg.mu.Lock()
	defer e.tg.mu.Unlock()
	if len(first) != 1 || first[0] != editedAnswerMarker+thinkingHTML {
		t.Fatalf("placeholder: %q", first)
	}
}

func TestQuestionReplacedWhileItsProgressPostIsSent(t *testing.T) {
	e := newEnv(t, nil)
	e.linkGroup(t)
	src := &questionSource{state: &questionState{}}
	src.state.latest = src
	e.tg.mu.Lock()
	e.tg.onCall = func(method, _, _ string, _ int64, _ []button) (bool, int, string, int) {
		if method == "sendMessage" {
			e.s.questionMu.Lock()
			src.state.latest = &questionSource{}
			e.s.questionMu.Unlock()
		}
		return false, 0, "", 0
	}
	e.tg.mu.Unlock()
	e.s.answerOne(context.Background(), ask{cluster: primaryID, chat: formatTGID(groupID), user: tgUser{ID: 7}, text: "q", source: src})
	if aiQuestions(e.ai) != 0 {
		t.Fatal("asked the replaced question")
	}
}

func TestChatThreadMemoryIsBounded(t *testing.T) {
	e, fm, fs, seed := faultFixture(t)
	fs.reset(seed)
	if err := mutate(t.Context(), fs, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		for i := range maxThreads {
			rt.MMThreads = append(rt.MMThreads, mmThread{Message: "old" + strconv.Itoa(i)})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	hash := tokenHash(testMMToken)
	openMMGate(e.s.mmGateFor(hash))
	c, err := newMMClientWithPolicy(fm.URL, "", testMMToken, e.s.mmHTTP, e.s.mmWSHTTP, e.s.mmNetPolicy(), e.s.mmGateFor(hash))
	if err != nil {
		t.Fatal(err)
	}
	e.s.answerOne(t.Context(), ask{cluster: primaryID, channel: ChannelMattermost, chat: testMMChanID, mmUserID: testMMUserID,
		botHash: hash, msg: &mmMessenger{c: c, botUserID: testMMBotID}, replyTo: "root", text: "q"})
	rt, err := read[runtime](t.Context(), fs, clusterKey(primaryID, keyRuntime))
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.MMThreads) != maxThreads || rt.MMThreads[0].Message == "old0" || rt.MMThreads[maxThreads-1].Message == "old"+strconv.Itoa(maxThreads-1) {
		t.Fatalf("%d threads, first %q", len(rt.MMThreads), rt.MMThreads[0].Message)
	}
}

func TestHelpAndPrivateChatPointersThatCannotBeSentAreLogged(t *testing.T) {
	e := newPrivateEnv(t, nil)
	failTG(e, "sendMessage")
	c, self := tgClientFor(t, e, testToken), botSelf{id: 42, name: "k9w_test_bot"}
	m := update(groupID, 7, "/help").Message
	for name, send := range map[string]func(){
		"help":    func() { e.s.sendHelp(t.Context(), c, self, m, []string{primaryID}) },
		"private": func() { e.s.sendToPrivate(t.Context(), c, self, groupID, "x", false) },
		"pairing": func() { e.s.replyPairStepsMsg(t.Context(), e.s.tgMessenger(c), "700", "") },
	} {
		before := strings.Count(e.logs.String(), "cannot reply")
		send()
		if strings.Count(e.logs.String(), "cannot reply") != before+1 {
			t.Errorf("%s: not logged: %s", name, e.logs.String())
		}
	}
}

func TestSecretClusterChoiceNeedsPrivateChats(t *testing.T) {
	e := newEnv(t, nil)
	e.s.sendClusterPick(t.Context(), tgClientFor(t, e, testToken), "h", groupID, 0, 7, "web", "db", []string{primaryID, "prod"})
	if got := e.tg.messages(); len(got) != 1 || !strings.Contains(got[0].Text, "unavailable") {
		t.Fatalf("messages: %+v", got)
	}
}

// A stored token that is not a bot token at all: no client is made from it.
func TestQueuedQuestionWithAMalformedStoredToken(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.TokenKey, o.TokenFile = mmTestKey(), "" })
	sealed, err := store.Seal(e.s.o.TokenKey, tokenAADForChannel(primaryID, ChannelTelegram), []byte("garbage"))
	if err != nil {
		t.Fatal(err)
	}
	storeChannels(t, e, ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true, Token: &tokenRecord{V: tokenVersion, Sealed: sealed}})
	snap := snapData(t, e)
	chs, err := e.s.channelsFromData(snap, primaryID)
	if err != nil || len(chs) != 1 || chs[0].tok != "garbage" {
		t.Fatalf("setup: %v %+v", err, chs)
	}
	m, err := e.s.resolveAskMessengerFromData(snap, ask{cluster: primaryID, botHash: tokenHash("garbage")})
	if m != nil || !errors.Is(err, errNoToken) {
		t.Fatalf("%v %v", m, err)
	}
}
