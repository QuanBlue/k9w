package alerts

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func boolPtr(b bool) *bool { return &b }

func sendOnlyEnv(t *testing.T, change func(*Options)) *env {
	t.Helper()
	return newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, DisplayName: "Primary", Primary: true}}
		}
		if change != nil {
			change(o)
		}
	})
}

func channelView(t *testing.T, e *env, id string) ChannelView {
	t.Helper()
	v, err := e.s.View(t.Context(), primaryID)
	if err != nil {
		t.Fatal(err)
	}
	for _, cv := range v.Channels {
		if cv.ID == id {
			return cv
		}
	}
	t.Fatalf("no channel %q in %+v", id, v.Channels)
	return ChannelView{}
}

func TestSendOnlyChannelRequiresChatID(t *testing.T) {
	ctx := t.Context()
	e := sendOnlyEnv(t, nil)

	// Refused without a Chat ID.
	err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Name: "Shared bot", Type: ChannelTelegram, Enabled: true, Token: testToken, Receive: boolPtr(false)},
	}}, "admin")
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "needs a Chat ID") {
		t.Fatalf("send-only without chat ID: err = %v", err)
	}

	// Accepted with one; the view says receive=false.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Name: "Shared bot", Type: ChannelTelegram, Enabled: true, Token: testToken, Receive: boolPtr(false), ChatID: strPtr("-1001234567890")},
	}}, "admin"); err != nil {
		t.Fatalf("send-only with chat ID: %v", err)
	}
	cv := channelView(t, e, "tg-1")
	if cv.Receive == nil || *cv.Receive || cv.ReceiveSource != "" || !cv.Linked {
		t.Fatalf("view = receive:%v src:%q linked:%v", cv.Receive, cv.ReceiveSource, cv.Linked)
	}

	// Omitted Receive keeps the stored value.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Name: "Shared bot renamed", Type: ChannelTelegram, Enabled: true},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	if cv := channelView(t, e, "tg-1"); cv.Receive == nil || *cv.Receive {
		t.Fatalf("omitted receive changed the switch: %v", cv.Receive)
	}

	// Clearing the Chat ID of a send-only channel is refused.
	err = e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Type: ChannelTelegram, Enabled: true, ChatID: strPtr("")},
	}}, "admin")
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("clearing chat ID of a send-only channel: err = %v", err)
	}

	// No link codes for a send-only channel.
	if _, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-1"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Receive messages") {
		t.Fatalf("link code on send-only channel: err = %v", err)
	}
	if _, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelTelegram); !errors.Is(err, ErrInvalid) {
		t.Fatalf("typed link code with only a send-only channel: err = %v", err)
	}

	// Turning receiving back on works and a code can be made again.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Type: ChannelTelegram, Enabled: true, Receive: boolPtr(true)},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	if cv := channelView(t, e, "tg-1"); cv.Receive == nil || !*cv.Receive {
		t.Fatalf("receive on: %v", cv.Receive)
	}
	if _, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-1"); err != nil {
		t.Fatalf("link code after receive on: %v", err)
	}

	// A new channel without Receive receives (default on).
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Type: ChannelTelegram, Enabled: true},
		{ID: "tg-2", Type: ChannelTelegram, Enabled: true, Token: testToken2},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	if cv := channelView(t, e, "tg-2"); cv.Receive == nil || !*cv.Receive {
		t.Fatalf("default receive: %v", cv.Receive)
	}
}

func TestSendOnlyChannelNeverPollsAndSharedTokenPollsOnce(t *testing.T) {
	ctx := t.Context()
	e := sendOnlyEnv(t, func(o *Options) {
		o.Now, o.PollTimeout, o.Tick = time.Now, time.Second, 20*time.Millisecond
	})
	// tg-1 (token A) is send-only; tg-2 (token B) receives.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Type: ChannelTelegram, Enabled: true, Token: testToken, Receive: boolPtr(false), ChatID: strPtr("-100555")},
		{ID: "tg-2", Type: ChannelTelegram, Enabled: true, Token: testToken2},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	e.s.Start()
	defer e.s.Close()
	waitFor(t, "receiving bot polls", func() bool { return e.tg.pollCountFor(testToken2) > 0 })
	time.Sleep(300 * time.Millisecond)
	if n := e.tg.pollCountFor(testToken); n != 0 {
		t.Fatalf("send-only bot polled %d times", n)
	}

	// Alerts still go to the send-only channel, without callback buttons.
	st, err := e.s.Settings(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := e.s.deliveryTargets(ctx, primaryID, st, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, tgt := range targets {
		if tgt.id == "tg-1" {
			found = true
			if !tgt.sendOnly || tgt.chatID != "-100555" {
				t.Fatalf("send-only target = %+v", tgt)
			}
		}
		if tgt.id == "tg-2" && tgt.sendOnly {
			t.Fatal("receiving channel marked send-only")
		}
	}
	if !found {
		t.Fatalf("send-only channel is not a delivery target: %+v", targets)
	}

	// The Test button (getMe) works on a send-only channel.
	if res, err := e.s.TestClusterChannelToken(ctx, primaryID, "tg-1"); err != nil || !res.OK {
		t.Fatalf("token test on send-only channel: %+v %v", res, err)
	}

	// A receiving channel with the same token makes k9w poll it (once per token).
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Type: ChannelTelegram, Enabled: true},
		{ID: "tg-2", Type: ChannelTelegram, Enabled: true},
		{ID: "tg-3", Type: ChannelTelegram, Enabled: true, Token: testToken},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	e.s.Kick()
	waitFor(t, "shared token polled by the receiving channel", func() bool { return e.tg.pollCountFor(testToken) > 0 })

	// Messages from the send-only channel's group are not served by k9w.
	snap, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chs, err := e.s.channelsFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range chs {
		if ch.rec.ID == "tg-1" && ch.receives() {
			t.Fatal("send-only channel reports receiving")
		}
		if ch.rec.ID == "tg-3" && !ch.receives() {
			t.Fatal("receiving channel reports send-only")
		}
	}
	if names := e.s.BotNames(ctx); len(names) == 0 {
		t.Fatal("bot of the receiving channels not offered for pairing")
	}
}

func TestSendOnlyGroupMessagesIgnored(t *testing.T) {
	ctx := t.Context()
	e := sendOnlyEnv(t, nil)
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Type: ChannelTelegram, Enabled: true, Token: testToken, Receive: boolPtr(false), ChatID: strPtr("-100555")},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	c, err := newClient(e.s.o.APIBase, testToken, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	// Even if updates reached k9w (e.g. a receiving channel of another cluster
	// polls the same bot), the send-only group is treated as not linked.
	e.s.onMessage(ctx, c, tokenHash(testToken), botSelf{id: 42, name: "k9w_test_bot"}, update(groupID, 7, "/ask are pods ok?").Message, []string{primaryID})
	if n := aiQuestions(e.ai); n != 0 {
		t.Fatalf("assistant asked %d times from a send-only group", n)
	}
	var notLinkedReply bool
	for _, m := range e.tg.messages() {
		if m.Chat == groupID && strings.Contains(m.Text, "not linked") {
			notLinkedReply = true
		}
	}
	if !notLinkedReply {
		t.Fatalf("send-only group was served as linked: %+v", e.tg.messages())
	}
	if len(e.s.BotNames(ctx)) != 0 {
		t.Fatalf("send-only bot offered for pairing: %v", e.s.BotNames(ctx))
	}
}

func TestPollConflictStatusText(t *testing.T) {
	conflict := &apiError{Code: http.StatusConflict, Desc: "Conflict: terminated by other getUpdates request; make sure that only one bot instance is running"}
	got := pollErrorText(conflict)
	for _, want := range []string{"Another program reads this bot's messages", `"Receive messages"`, "Chat ID", "its own bot", "409"} {
		if !strings.Contains(got, want) {
			t.Fatalf("409 text %q lacks %q", got, want)
		}
	}
	other := &apiError{Code: http.StatusUnauthorized, Desc: "Unauthorized"}
	if pollErrorText(other) != other.Error() {
		t.Fatalf("non-409 text changed: %q", pollErrorText(other))
	}

	// Through a real poll: the status of the receiving channel shows the text;
	// a send-only channel on the same bot does not show the poll error.
	ctx := t.Context()
	e := sendOnlyEnv(t, nil)
	e.tg.onCall = func(method, _, _ string, _ int64, _ []button) (bool, int, string, int) {
		if method == "getUpdates" {
			return true, http.StatusConflict, conflict.Desc, 0
		}
		return false, 0, "", 0
	}
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "tg-1", Type: ChannelTelegram, Enabled: true, Token: testToken},
		{ID: "tg-2", Type: ChannelTelegram, Enabled: true, Token: testToken, Receive: boolPtr(false), ChatID: strPtr("-100555")},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	c, err := newClient(e.s.o.APIBase, testToken, e.s.o.HTTPClient)
	if err != nil {
		t.Fatal(err)
	}
	perr := e.s.pollOnce(ctx, c, tokenHash(testToken), botSelf{id: 42, name: "k9w_test_bot"}, []string{primaryID})
	if perr == nil {
		t.Fatal("poll did not fail")
	}
	e.s.setBotStatus(ctx, tokenHash(testToken), "k9w_test_bot", perr)
	if cv := channelView(t, e, "tg-1"); cv.LastError != pollConflictText {
		t.Fatalf("receiving channel status = %q", cv.LastError)
	}
	if cv := channelView(t, e, "tg-2"); cv.LastError != "" || cv.LastPoll != "" {
		t.Fatalf("send-only channel shows poll status: %q %q", cv.LastError, cv.LastPoll)
	}
}

func TestSendOnlyFromDeploymentFile(t *testing.T) {
	ctx := t.Context()
	cfgPath := filepath.Join(t.TempDir(), "alerts-config.json")
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"chatId": int64(-100555), "receive": false},
			},
		},
	})
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.ConfigFile = cfgPath
	})
	cv := channelView(t, e, ChannelTelegram)
	if cv.Receive == nil || *cv.Receive || cv.ReceiveSource != SourceFile {
		t.Fatalf("file send-only view: receive=%v src=%q", cv.Receive, cv.ReceiveSource)
	}
	// The console cannot turn it back on, but may save the same value.
	err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true, Receive: boolPtr(true)},
	}}, "admin")
	if !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("console override of file receive: err = %v", err)
	}
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true, Receive: boolPtr(false)},
	}}, "admin"); err != nil {
		t.Fatalf("saving the file value: %v", err)
	}
	snap, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chs, err := e.s.channelsFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chs) == 0 || chs[0].receives() {
		t.Fatalf("file send-only channel receives: %+v", chs)
	}
}
