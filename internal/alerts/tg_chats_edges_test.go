package alerts

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestSeenChatsAndMigrationsDropTheOldest(t *testing.T) {
	at := func(n int) time.Time { return time.Date(2026, 1, 1, 0, n, 0, 0, time.UTC) }
	var chats []seenChat
	var moves []chatMigration
	for i := range maxSeenChats + 1 {
		n := i + 1
		if i == 5 {
			n = 0 // the oldest, neither first nor last
		}
		chats = upsertSeenChat(chats, seenChat{ID: int64(i), LastSeen: at(n)})
	}
	for i := range maxChatMigrations + 1 {
		n := i + 1
		if i == 5 {
			n = 0
		}
		moves = addChatMigration(moves, int64(i), int64(100+i), at(n))
	}
	if len(chats) != maxSeenChats || len(moves) != maxChatMigrations {
		t.Fatal(len(chats), len(moves))
	}
	for _, c := range chats {
		if c.ID == 5 {
			t.Error("the oldest group is kept")
		}
	}
	for _, m := range moves {
		if m.From == 5 {
			t.Error("the oldest migration is kept")
		}
	}
}

func migrated(from, to int64) *tgMessage {
	return &tgMessage{Chat: tgChat{ID: from, Type: "group", Title: "Ops"}, MigrateToChatID: to}
}

func TestGroupMigrationLeavesOtherChannelsAlone(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, func(o *Options) { o.TokenKey = mmTestKey() })
	e.linkGroup(t)
	th := tokenHash(testToken)
	link := func() int64 {
		l, _, err := e.s.tgEffectiveLink(storeData(t, e), primaryID)
		if err != nil {
			t.Fatal(err)
		}
		return l.ChatID
	}
	e.s.onChatMigrated(ctx, th, &tgMessage{Chat: tgChat{ID: groupID}}, []string{primaryID}, storeData(t, e))
	e.s.onChatMigrated(ctx, "another bot", migrated(groupID, -1009), []string{primaryID}, storeData(t, e))
	if link() != groupID {
		t.Fatal("moved for another bot: ", link())
	}

	// The link changed since the update was read: nothing is rewritten.
	stale := storeData(t, e)
	e.linkClusterGroup(t, primaryID, -555, "Else")
	before := string(storeData(t, e)[clusterKey(primaryID, keyChannels)]) + string(storeData(t, e)[clusterKey(primaryID, keyLink)])
	e.s.onChatMigrated(ctx, th, migrated(groupID, -1009), []string{primaryID}, stale)
	if got := string(storeData(t, e)[clusterKey(primaryID, keyChannels)]) + string(storeData(t, e)[clusterKey(primaryID, keyLink)]); got != before {
		t.Fatal("rewritten: ", got)
	}

	// An unreadable record is said, not guessed.
	bad := map[string][]byte{clusterKey(primaryID, keyLink): []byte("{")}
	e.s.onChatMigrated(ctx, th, migrated(groupID, -1009), []string{primaryID}, bad)
	if !strings.Contains(e.logs.String(), "cannot read the linked group") {
		t.Fatal(e.logs.String())
	}
}

// A second Telegram channel follows the group while the deployment's own keeps
// the Helm chat ID.
func TestGroupMigrationKeepsTheDeploymentChatID(t *testing.T) {
	ctx := t.Context()
	e, _ := fileEnv(t, map[string]any{"chatId": groupID}, nil, false, nil)
	th := tokenHash(testToken)
	storeChannels(t, e,
		ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Name: "T", Enabled: true, Link: &Link{ChatID: groupID}},
		ChannelRecord{ID: "second", Type: ChannelTelegram, Name: "S", Enabled: true, Link: &Link{ChatID: groupID}})
	// The second one uses the same bot.
	sealed, err := store.Seal(e.s.o.TokenKey, tokenAADForChannel(primaryID, "second"), []byte(testToken))
	if err != nil {
		t.Fatal(err)
	}
	cs := storedChannels(t, e)
	cs[1].Token = &tokenRecord{V: tokenVersion, Sealed: sealed}
	storeChannels(t, e, cs...)
	e.s.onChatMigrated(ctx, th, migrated(groupID, -1009), []string{primaryID}, storeData(t, e))
	got := storedChannels(t, e)
	if got[0].Link.ChatID != groupID || got[1].Link.ChatID != -1009 {
		t.Fatalf("%d %d", got[0].Link.ChatID, got[1].Link.ChatID)
	}
}

func TestDeploymentGroupThatMovedIsReportedOnlyForItsBot(t *testing.T) {
	e, _ := fileEnv(t, map[string]any{"chatId": groupID}, nil, false, nil)
	th := tokenHash(testToken)
	if err := mutate(t.Context(), e.s.o.Backend, botKey(th), func(bs *botState) error {
		bs.Migrations = []chatMigration{{From: groupID, To: -1009}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data := storeData(t, e)
	if from, cids := e.s.fileChatMovedHere(data, th, []string{primaryID}, -1009); from != groupID || len(cids) != 1 {
		t.Fatal(from, cids)
	}
	data[botKey("other")] = data[botKey(th)]
	if from, cids := e.s.fileChatMovedHere(data, "other", []string{primaryID}, -1009); from != 0 || cids != nil {
		t.Fatal("another bot: ", from, cids)
	}
	data[clusterKey(primaryID, keyLink)] = []byte("{")
	if from, _ := e.s.fileChatMovedHere(data, th, []string{primaryID}, -1009); from != 0 {
		t.Fatal("unreadable channels: ", from)
	}
	web := newEnv(t, func(o *Options) { o.TokenKey = mmTestKey() })
	web.linkGroup(t)
	d := storeData(t, web)
	d[botKey(th)] = storeData(t, e)[botKey(th)]
	if from, _ := web.s.fileChatMovedHere(d, th, []string{primaryID}, -1009); from != 0 {
		t.Fatal("a console link is followed, not reported: ", from)
	}
}

func TestBotIdentityAndMembershipLookups(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, nil)
	down, err := newClient("http://127.0.0.1:1", testToken, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.tgMe(ctx, down, "h"); err == nil {
		t.Fatal("no network, no error")
	}
	if len(e.s.tgMeCache) != 0 {
		t.Fatal("network trouble must be asked again")
	}
	for desc, want := range map[string]string{"Bad Request: user not found": "", "Forbidden: bot was kicked from the group": "kicked"} {
		if got := memberStatus(tgChatMember{}, &apiError{Code: 400, Desc: desc}); got != want {
			t.Errorf("%s: %q", desc, got)
		}
	}
	if got := memberStatus(tgChatMember{}, errors.New("timeout")); got != "" {
		t.Fatal(got)
	}
	if got := e.s.tgMemberStatus(ctx, down, "h", 1, 2); got != "" || len(e.s.tgMemberCache) != 0 {
		t.Fatal("an unknown status must not be cached: ", got)
	}
	c, err := newClient(e.tg.URL, testToken, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	e.s.tgHintMu.Lock()
	e.s.tgMemberCache = map[tgAdminKey]tgMemberEntry{}
	for i := range 256 {
		e.s.tgMemberCache[tgAdminKey{tokHash: "old", chatID: int64(i)}] = tgMemberEntry{status: "member", at: e.clock.now().Add(-time.Hour)}
	}
	e.s.tgHintMu.Unlock()
	if got := e.s.tgMemberStatus(ctx, c, "h", 1, 2); got != "member" || len(e.s.tgMemberCache) != 1 {
		t.Fatal("stale entries are dropped: ", got, len(e.s.tgMemberCache))
	}
}

// chatsEnv has one stored Telegram channel "c" with the given sealed token.
func chatsEnv(t *testing.T, token string) *env {
	t.Helper()
	e := newEnv(t, func(o *Options) { o.TokenKey, o.TokenFile = mmTestKey(), "" })
	rec := ChannelRecord{ID: "c", Type: ChannelTelegram, Name: "C", Enabled: true}
	if token != "" {
		sealed, err := store.Seal(e.s.o.TokenKey, tokenAADForChannel(primaryID, "c"), []byte(token))
		if err != nil {
			t.Fatal(err)
		}
		rec.Token = &tokenRecord{V: tokenVersion, Sealed: sealed}
	}
	storeChannels(t, e, rec)
	return e
}

func TestTelegramChatsViewProblems(t *testing.T) {
	ctx := t.Context()
	e := chatsEnv(t, "")
	v, err := e.s.TelegramChats(ctx, primaryID, "c")
	if err != nil || v.TokenOK != nil || !strings.Contains(v.TokenError, "no bot token") {
		t.Fatal(v, err)
	}
	if _, err := e.s.TelegramChats(ctx, primaryID, "none"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	cs := storedChannels(t, e)
	cs[0].Token = &tokenRecord{Sealed: []byte("garbage")}
	storeChannels(t, e, cs...)
	if v, _ := e.s.TelegramChats(ctx, primaryID, "c"); !strings.Contains(v.TokenError, "cannot be read") {
		t.Fatal(v.TokenError)
	}
	storeRaw(t, e, map[string]string{clusterKey(primaryID, keyChannels): "{"})
	if _, err := e.s.TelegramChats(ctx, primaryID, "c"); err == nil {
		t.Fatal("an unreadable list was read")
	}
	e.s.o.Backend = &faultStore{failLoad: 1}
	if _, err := e.s.TelegramChats(ctx, primaryID, "c"); !errors.Is(err, errStoreDown) {
		t.Fatal(err)
	}

	e = chatsEnv(t, "not-a-token")
	if v, _ := e.s.TelegramChats(ctx, primaryID, "c"); v.TokenOK == nil || *v.TokenOK || v.TokenError == "" {
		t.Fatal(v)
	}

	// A token Telegram rejects is wrong; another failure says nothing about it.
	e = chatsEnv(t, "999999:"+strings.Repeat("a", 35))
	if v, _ := e.s.TelegramChats(ctx, primaryID, "c"); v.TokenOK == nil || *v.TokenOK || !strings.Contains(v.TokenError, "401") {
		t.Fatal(v)
	}
	e = chatsEnv(t, testToken)
	e.tg.mu.Lock()
	e.tg.fail["getMe"] = "Internal Server Error"
	e.tg.mu.Unlock()
	if v, _ := e.s.TelegramChats(ctx, primaryID, "c"); v.TokenOK != nil || !strings.Contains(v.TokenError, "Internal Server Error") {
		t.Fatal(v)
	}
}

func TestTelegramChatsViewShowsMovedGroups(t *testing.T) {
	ctx := t.Context()
	e := chatsEnv(t, testToken)
	seen := e.clock.now()
	if err := mutate(ctx, e.s.o.Backend, botKey(tokenHash(testToken)), func(bs *botState) error {
		bs.SeenChats = []seenChat{
			{ID: -1, MigratedTo: -1001},
			{ID: -1001, Title: "Ops", LastSeen: seen, MigratedFrom: -1},
		}
		bs.Migrations = []chatMigration{{From: -1, To: -1001}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	v, err := e.s.TelegramChatsFor(ctx, primaryID, "c", -1)
	if err != nil || len(v.Chats) != 2 {
		t.Fatal(v, err)
	}
	now, old := v.Chats[0], v.Chats[1]
	if now.ID != "-1001" || now.MigratedFrom != "-1" || now.Member != "member" || old.MigratedTo != "-1001" || old.Member != "" {
		t.Fatalf("%+v %+v", now, old)
	}
	if v.Linked == nil || v.Linked.MigratedTo != "-1001" || v.Linked.Member != "" {
		t.Fatalf("%+v", v.Linked)
	}
}

func TestTypedChatIDIsCheckedWithTelegram(t *testing.T) {
	ctx := t.Context()
	e := chatsEnv(t, testToken)
	check := func(tok string) error { return e.s.checkTGChatJoined(ctx, primaryID, "c", tok, -100) }
	if err := check("not-a-token"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := check("999999:" + strings.Repeat("a", 35)); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "getMe failed") {
		t.Fatal(err)
	}
	e.tg.mu.Lock()
	e.tg.onCall = func(method, _, _ string, _ int64, _ []button) (bool, int, string, int) {
		if method == "getChatMember" {
			return true, http.StatusBadRequest, "Bad Request: chat not found", 0
		}
		return false, 0, "", 0
	}
	e.tg.mu.Unlock()
	if err := check(""); err == nil || !strings.Contains(err.Error(), "not found for @k9w_test_bot") {
		t.Fatal(err)
	}
	e.tg.mu.Lock()
	e.tg.onCall = func(method, _, _ string, _ int64, _ []button) (bool, int, string, int) {
		if method == "getChatMember" {
			return true, http.StatusInternalServerError, "Internal Server Error", 0
		}
		return false, 0, "", 0
	}
	e.tg.mu.Unlock()
	if err := check(""); err == nil || !strings.Contains(err.Error(), "try again") {
		t.Fatal(err)
	}
	e.s.o.Backend = &faultStore{failLoad: 1}
	if err := check(""); !errors.Is(err, errStoreDown) {
		t.Fatal(err)
	}
}

func TestTokenLookupAcrossListsAndDeployment(t *testing.T) {
	tg := ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram}
	list := func(recs ...ChannelRecord) map[string][]byte {
		d := map[string][]byte{}
		if err := setStoredJSON(d, clusterKey(primaryID, keyChannels), channelStore{Initialized: true, Channels: recs}); err != nil {
			t.Fatal(err)
		}
		return d
	}
	e := newEnv(t, nil) // the token comes from a file
	if tok, src, err := e.s.tokenFromData(list(ChannelRecord{ID: "m", Type: ChannelMattermost}, tg), primaryID); err != nil || src != SourceFile || tok != testToken {
		t.Fatal(src, err)
	}
	if _, _, err := e.s.tokenFromData(list(ChannelRecord{ID: "m", Type: ChannelMattermost}), primaryID); !errors.Is(err, errNoToken) {
		t.Fatal(err)
	}
	if _, src, err := e.s.tokenFromData(nil, primaryID); err != nil || src != SourceFile {
		t.Fatal(src, err)
	}
	none := newEnv(t, func(o *Options) { o.TokenFile = "" })
	if _, _, err := none.s.tokenFromData(nil, primaryID); !errors.Is(err, errNoToken) {
		t.Fatal(err)
	}
	if none.s.DeploymentSetsEnabled("Not A Cluster") || !none.s.DeploymentSetsEnabled(primaryID) || none.s.DeploymentSetsEnabled("other") {
		t.Fatal("only the primary cluster, when the deployment turns alerts on")
	}
}

func TestSetAndClearTokenOnListedChannels(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, func(o *Options) { o.TokenKey, o.TokenFile = mmTestKey(), "" })
	mm := ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost, Name: "M", Enabled: true, MM: &mmConfig{APIURL: "https://c.example.com"}}
	storeChannels(t, e, mm)
	raw := string(storeData(t, e)[clusterKey(primaryID, keyChannels)])
	if err := e.s.ClearToken(ctx, primaryID); err != nil || string(storeData(t, e)[clusterKey(primaryID, keyChannels)]) != raw {
		t.Fatal("nothing to clear: ", err)
	}
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if got := storedChannels(t, e); len(got) != 2 || got[0].ID != ChannelTelegram || got[0].Token == nil {
		t.Fatalf("added first: %+v", got)
	}
	// The only Telegram channel is changed, whatever its ID.
	storeChannels(t, e, mm, ChannelRecord{ID: "extra", Type: ChannelTelegram, Name: "E", Enabled: true})
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	got := storedChannels(t, e)
	if len(got) != 2 || got[1].ID != "extra" || got[1].Token == nil {
		t.Fatalf("%+v", got)
	}
	if tok, _, err := e.s.tokenFromData(storeData(t, e), primaryID); err != nil || tok != testToken {
		t.Fatal("the extra channel's token: ", err)
	}

	legacy := newEnv(t, func(o *Options) { o.TokenKey, o.TokenFile = mmTestKey(), "" })
	storeRaw(t, legacy, map[string]string{clusterKey(primaryID, keyToken): "{"})
	if err := legacy.s.ClearToken(ctx, primaryID); err == nil {
		t.Fatal("cleared a damaged record")
	}
}
