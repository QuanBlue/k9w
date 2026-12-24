package alerts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// fileEnv is a cluster whose primary channels come from the deployment: the
// Telegram token and MM token from files, the rest from the config file.
func fileEnv(t *testing.T, tg, mm map[string]any, mmToken bool, change func(*Options)) (*env, *fakeMM) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "alerts-config.json")
	tokDir := filepath.Join(dir, "mm-tokens")
	if err := os.MkdirAll(tokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if mmToken {
		if err := os.WriteFile(filepath.Join(tokDir, primaryID), []byte(testMMToken+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.ConfigFile, o.MMTokensDir = cfg, tokDir
		if change != nil {
			change(o)
		}
	})
	doc := map[string]any{}
	if tg != nil {
		doc["telegram"] = map[string]any{"clusters": map[string]any{primaryID: tg}}
	}
	if mm != nil {
		if mm["apiUrl"] == "fake" {
			mm["apiUrl"], mm["wsUrl"] = fm.URL, fm.wsURL()
		}
		doc["mattermost"] = map[string]any{"clusters": map[string]any{primaryID: mm}}
	}
	writeAlertsConfigFile(t, cfg, doc)
	return e, fm
}

func storeChannels(t *testing.T, e *env, recs ...ChannelRecord) {
	t.Helper()
	err := mutate(t.Context(), e.s.o.Backend, clusterKey(primaryID, keyChannels), func(cs *channelStore) error {
		cs.Initialized, cs.Channels = true, recs
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func storedChannels(t *testing.T, e *env) []ChannelRecord {
	t.Helper()
	cs, err := read[channelStore](t.Context(), e.s.o.Backend, clusterKey(primaryID, keyChannels))
	if err != nil {
		t.Fatal(err)
	}
	return cs.Channels
}

// mmWeb is newMMEnv with no deployment token file.
func mmWeb(t *testing.T) (*env, *fakeMM) {
	t.Helper()
	e, fm, _ := newMMEnv(t, func(o *Options) { o.TokenFile = "" })
	return e, fm
}

func TestSetChannelsRejectsBadInput(t *testing.T) {
	ctx := t.Context()
	e, fm := mmWeb(t)
	tg := ChannelInput{Type: ChannelTelegram, Token: testToken}
	mm := ChannelInput{Type: ChannelMattermost, APIURL: fm.URL, Token: testMMToken}
	with := func(c ChannelInput, f func(*ChannelInput)) []ChannelInput { f(&c); return []ChannelInput{c} }
	for name, tc := range map[string]struct {
		in   []ChannelInput
		want string
	}{
		"too many":     {slices.Repeat([]ChannelInput{tg}, maxChannelsPerCluster+1), "at most"},
		"bad id":       {with(tg, func(c *ChannelInput) { c.ID = "a b" }), "invalid channel id"},
		"duplicate id": {[]ChannelInput{{ID: "x", Type: ChannelTelegram}, {ID: "x", Type: ChannelTelegram}}, "duplicate channel id"},
		"bad token":    {with(tg, func(c *ChannelInput) { c.Token = "nope" }), "does not look like"},
		"bad chat id":  {with(tg, func(c *ChannelInput) { c.ChatID = ptr("abc") }), "chat ID"},
		"bad api url":  {with(mm, func(c *ChannelInput) { c.APIURL = "" }), "API URL is required"},
		"bad ws url":   {with(mm, func(c *ChannelInput) { c.WSURL = "ftp://x" }), "WebSocket"},
		"metadata api": {with(mm, func(c *ChannelInput) { c.APIURL = "https://169.254.169.254" }), "invalid"},
		"metadata ws":  {with(mm, func(c *ChannelInput) { c.WSURL = "wss://169.254.169.254" }), "invalid"},
		"bad channel":  {with(mm, func(c *ChannelInput) { c.ChannelID = "short" }), "26"},
		"bad mm token": {with(mm, func(c *ChannelInput) { c.Token = "a b" }), "invalid characters"},
		"no mm token":  {with(mm, func(c *ChannelInput) { c.Token = "" }), "bot token is required"},
		"cleared mm":   {with(mm, func(c *ChannelInput) { c.ClearToken = true }), "bot token is required"},
		"bad type":     {with(tg, func(c *ChannelInput) { c.Type = "sms" }), "telegram or mattermost"},
	} {
		err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: tc.in}, "root")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	if err := e.s.SetChannels(ctx, "no such cluster", ChannelsInput{}, "root"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad cluster: %v", err)
	}
	if got := storedChannels(t, e); len(got) != 0 {
		t.Errorf("a refused save stored %+v", got)
	}
}

func TestChannelTypeChangeAndMissingKey(t *testing.T) {
	ctx := t.Context()
	e, fm := mmWeb(t)
	set := func(c ...ChannelInput) error {
		return e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: c}, "root")
	}
	if err := set(ChannelInput{ID: "x", Type: ChannelTelegram, Token: testToken}); err != nil {
		t.Fatal(err)
	}
	if err := set(ChannelInput{ID: "x", Type: ChannelMattermost, APIURL: fm.URL, Token: testMMToken}); err != nil {
		t.Fatal(err)
	}
	if got := storedChannels(t, e); got[0].Token != nil || got[0].MM.ChannelBoundURL != "" {
		t.Errorf("a changed type keeps the old data: %+v", got[0])
	}
	noKey := newEnv(t, func(o *Options) { o.TokenKey, o.TokenFile = nil, "" })
	for _, c := range []ChannelInput{
		{ID: "x", Type: ChannelTelegram, Token: testToken},
		{ID: "y", Type: ChannelMattermost, APIURL: fm.URL, Token: testMMToken},
	} {
		if err := noKey.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{c}}, "root"); !errors.Is(err, ErrNoTokenKey) {
			t.Errorf("%s without a key: %v", c.Type, err)
		}
	}
	// A key of the wrong size cannot seal.
	badKey, _ := mmWeb(t)
	badKey.s.o.TokenKey = []byte("short")
	for _, c := range []ChannelInput{
		{ID: "x", Type: ChannelTelegram, Token: testToken},
		{ID: "y", Type: ChannelMattermost, APIURL: fm.URL, Token: testMMToken},
	} {
		err := badKey.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{c}}, "root")
		if err == nil || !strings.Contains(err.Error(), "cannot seal") {
			t.Errorf("%s with a bad key: %v", c.Type, err)
		}
	}
	if err := badKey.s.SetToken(ctx, primaryID, testToken, "root"); err == nil {
		t.Error("SetToken stored a token it could not seal")
	}
	if err := badKey.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, Token: testMMToken}, "root"); err == nil {
		t.Error("SetMattermost stored a token it could not seal")
	}
}

func TestDeploymentChannelsCannotBeChangedFromTheConsole(t *testing.T) {
	ctx := t.Context()
	e, fm := fileEnv(t,
		map[string]any{"name": "Ops TG", "chatId": groupID, "receive": true},
		map[string]any{"name": "Ops MM", "apiUrl": "fake", "channelId": testMMChanID}, true, nil)
	tg := ChannelInput{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true}
	mm := ChannelInput{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true}
	with := func(c ChannelInput, f func(*ChannelInput)) ChannelInput { f(&c); return c }
	for name, tc := range map[string]struct {
		in   []ChannelInput
		want error
	}{
		"telegram removed": {[]ChannelInput{mm}, ErrConfigFromFile},
		"mm removed":       {[]ChannelInput{tg}, ErrConfigFromFile},
		"telegram retyped": {[]ChannelInput{with(tg, func(c *ChannelInput) {
			c.Type, c.APIURL, c.Token = ChannelMattermost, fm.URL, testMMToken
		}), mm}, ErrConfigFromFile},
		"renamed":   {[]ChannelInput{with(tg, func(c *ChannelInput) { c.Name = "Mine" }), mm}, ErrConfigFromFile},
		"tg token":  {[]ChannelInput{with(tg, func(c *ChannelInput) { c.Token = testToken2 }), mm}, ErrTokenFromFile},
		"mm token":  {[]ChannelInput{tg, with(mm, func(c *ChannelInput) { c.Token = testMMToken2 })}, ErrTokenFromFile},
		"chat id":   {[]ChannelInput{with(tg, func(c *ChannelInput) { c.ChatID = ptr("-1") }), mm}, ErrConfigFromFile},
		"send only": {[]ChannelInput{with(tg, func(c *ChannelInput) { c.Receive = ptr(false) }), mm}, ErrConfigFromFile},
	} {
		if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: tc.in}, "root"); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{tg, mm}}, "root"); err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{ChannelTelegram, ChannelMattermost} {
		if _, _, err := e.s.LinkCodeForChannel(ctx, primaryID, typ, typ); !errors.Is(err, ErrConfigFromFile) {
			t.Errorf("link code for %s: %v", typ, err)
		}
		if err := e.s.UnlinkChannel(ctx, primaryID, typ, typ); !errors.Is(err, ErrConfigFromFile) {
			t.Errorf("unlink %s: %v", typ, err)
		}
		if _, _, err := e.s.LinkCodeFor(ctx, primaryID, typ); !errors.Is(err, ErrConfigFromFile) {
			t.Errorf("legacy link code for %s: %v", typ, err)
		}
	}
	if _, _, err := e.s.LinkCode(ctx, primaryID); !errors.Is(err, ErrConfigFromFile) {
		t.Errorf("link code with every channel from Helm: %v", err)
	}
	if err := e.s.ClearMattermost(ctx, primaryID); !errors.Is(err, ErrConfigFromFile) {
		t.Errorf("clearing a Helm channel: %v", err)
	}
	// The test of the deployment's own channel uses the deployment's values.
	res, err := e.s.TestMattermostFor(ctx, primaryID, ChannelMattermost, MMConfigInput{APIURL: "https://elsewhere.example.com", Token: "typed"})
	if err != nil || !res.OK || res.ChannelName == "" {
		t.Errorf("test of the Helm channel: %+v %v", res, err)
	}
}

func TestShadowedConsoleFieldsAreReportedAndCleared(t *testing.T) {
	ctx := t.Context()
	e, _ := fileEnv(t,
		map[string]any{"name": "Ops TG", "chatId": groupID, "receive": true},
		map[string]any{"name": "Ops MM", "apiUrl": "fake", "channelId": testMMChanID}, true, nil)
	tok := &tokenRecord{V: tokenVersion, Sealed: []byte("x")}
	storeChannels(t, e,
		ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Name: "Old", Enabled: true, SendOnly: true, Token: tok, Link: &Link{ChatID: -1}},
		ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost, Name: "Old", Enabled: true, MMToken: tok,
			MM: &mmConfig{APIURL: "https://old.example.com", WSURL: "wss://old.example.com", ChannelID: testMMChanID2}},
		ChannelRecord{ID: "extra", Type: ChannelTelegram, Enabled: true, Token: tok},
	)
	snap, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chs, err := e.s.channelsFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{{"token", "receive", "name", "chatId"}, {"token", "name", "apiUrl", "wsUrl", "channelId"}} {
		if !slices.Equal(chs[i].shadowedFields, want) {
			t.Errorf("shadowed fields of %s: %v", chs[i].rec.ID, chs[i].shadowedFields)
		}
		if err := e.s.ClearShadowedChannelFields(ctx, primaryID, chs[i].rec.ID); err != nil {
			t.Fatal(err)
		}
	}
	// Nothing the console had for the primary channels is left to resurface.
	got := storedChannels(t, e)
	for _, c := range got {
		if c.ID != "extra" && (c.Token != nil || c.MMToken != nil || c.Link != nil || c.MM != nil || c.SendOnly || c.Name == "Old") {
			t.Errorf("shadowed data kept: %+v", c)
		}
	}
	if len(got) == 0 || got[len(got)-1].ID != "extra" && got[1].ID != "extra" {
		t.Errorf("the other channel must stay: %+v", got)
	}
	for id, want := range map[string]error{"extra": ErrInvalid, ChannelTelegram: nil} {
		if err := e.s.ClearShadowedChannelFields(ctx, primaryID, id); !errors.Is(err, want) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if err := e.s.ClearShadowedChannelFields(ctx, "no such cluster", ChannelTelegram); err == nil {
		t.Error("bad cluster accepted")
	}
}

// A console channel ID is only kept for the API URL it was chosen for.
func TestClearShadowedDropsChannelBoundToAnotherServer(t *testing.T) {
	ctx := t.Context()
	e, _ := fileEnv(t, nil, map[string]any{"apiUrl": "fake"}, false, nil)
	storeChannels(t, e, ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: false,
		MM: &mmConfig{ChannelID: testMMChanID2, ChannelBoundURL: "https://old.example.com"}})
	if err := e.s.ClearShadowedChannelFields(ctx, primaryID, ChannelMattermost); err != nil {
		t.Fatal(err)
	}
	if got := storedChannels(t, e); slices.ContainsFunc(got, func(c ChannelRecord) bool { return c.MM != nil }) {
		t.Errorf("stale channel kept: %+v", got)
	}
}

// A channel linked against a removed Helm apiUrl is not paired with a console one.
func TestChannelBoundElsewhereIsNotUsed(t *testing.T) {
	e, fm := mmWeb(t)
	storeChannels(t, e, ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true,
		MM: &mmConfig{APIURL: fm.URL, ChannelID: testMMChanID, ChannelBoundURL: "https://gone.example.com", LinkedBy: "x"}})
	v, err := e.s.View(t.Context(), primaryID)
	if err != nil || len(v.Channels) != 1 || v.Channels[0].ChannelID != "" {
		t.Errorf("view: %+v %v", v.Channels, err)
	}
}

func TestTestChannelToken(t *testing.T) {
	ctx := t.Context()
	e, _ := mmWeb(t)
	storeChannels(t, e,
		ChannelRecord{ID: "none", Type: ChannelTelegram},
		ChannelRecord{ID: "broken", Type: ChannelTelegram, Token: &tokenRecord{V: tokenVersion, Sealed: []byte("garbage")}},
	)
	for _, id := range []string{"none", "missing"} {
		res, err := e.s.TestClusterChannelToken(ctx, primaryID, id)
		if err != nil || res.OK || res.Error != errNoToken.Error() {
			t.Errorf("%s: %+v %v", id, res, err)
		}
	}
	if _, err := e.s.TestClusterChannelToken(ctx, primaryID, "broken"); err == nil {
		t.Error("an unreadable stored token was tested")
	}
	if _, err := e.s.TestClusterChannelToken(ctx, "no such cluster", "x"); err == nil {
		t.Error("bad cluster accepted")
	}
	if res, _ := e.s.TestClusterChannelToken(ctx, primaryID, ""); res.OK {
		t.Errorf("no channel id falls back to the cluster token: %+v", res)
	}
}

func TestTestMattermostForChannel(t *testing.T) {
	ctx := t.Context()
	e, fm := mmWeb(t)
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "x", Type: ChannelMattermost, APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken},
	}}, "root"); err != nil {
		t.Fatal(err)
	}
	res, err := e.s.TestMattermostFor(ctx, primaryID, "x", MMConfigInput{})
	if err != nil || !res.OK || res.ChannelName == "" {
		t.Errorf("saved channel: %+v %v", res, err)
	}
	res, err = e.s.TestMattermostFor(ctx, primaryID, "x", MMConfigInput{ChannelID: "qqqqqqqqqqqqqqqqqqqqqqqqqq"})
	if err != nil || res.OK || res.Error == "" || res.BotName == "" {
		t.Errorf("unknown chat channel: %+v %v", res, err)
	}
	res, err = e.s.TestMattermostFor(ctx, primaryID, "x", MMConfigInput{APIURL: fm.URL, Token: testMMToken})
	if err != nil || !res.OK || res.ChannelName != "" {
		t.Errorf("no chat channel: %+v %v", res, err)
	}
	res, err = e.s.TestMattermostFor(ctx, primaryID, "x", MMConfigInput{Token: "wrong-token"})
	if err != nil || res.OK || res.Error == "" || strings.Contains(res.Error, "wrong-token") {
		t.Errorf("bad token: %+v %v", res, err)
	}
	for name, in := range map[string]MMConfigInput{
		"api":      {APIURL: "ftp://x"},
		"ws":       {WSURL: "ftp://x"},
		"metadata": {APIURL: "https://169.254.169.254"},
		"channel":  {ChannelID: "short"},
		"token":    {APIURL: fm.URL, Token: "a b"},
	} {
		if _, err := e.s.TestMattermostFor(ctx, primaryID, "x", in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.s.TestMattermostFor(ctx, "no such cluster", "x", MMConfigInput{}); err == nil {
		t.Error("bad cluster accepted")
	}
	if res, err := e.s.TestMattermostFor(ctx, primaryID, " ", MMConfigInput{APIURL: fm.URL, Token: testMMToken}); err != nil || !res.OK {
		t.Errorf("without a channel id: %+v %v", res, err)
	}
}

func TestTestMattermostForBrokenDeploymentConfig(t *testing.T) {
	e, _ := fileEnv(t, nil, map[string]any{"apiUrl": "ftp://nowhere"}, false, nil)
	if _, err := e.s.TestMattermostFor(t.Context(), primaryID, ChannelMattermost, MMConfigInput{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("invalid Helm config: %v", err)
	}
	v, err := e.s.View(t.Context(), primaryID)
	if err != nil || len(v.Channels) != 2 || v.Channels[1].State != MMStateError || v.Channels[1].LastError == "" {
		t.Errorf("view of an invalid Helm channel: %+v %v", v.Channels, err)
	}
	if err := e.s.SendTestChannel(t.Context(), primaryID, ChannelMattermost); err == nil {
		t.Error("a test was sent with an invalid configuration")
	}
}

func TestMattermostChannelViewStates(t *testing.T) {
	ctx := t.Context()
	e, fm := mmWeb(t)
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: "x", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken},
		{ID: "broken", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, Token: testMMToken2},
	}}, "root"); err != nil {
		t.Fatal(err)
	}
	recs := storedChannels(t, e)
	recs[1].MMToken.Sealed = []byte("garbage")
	storeChannels(t, e, recs...)
	view := func() []ChannelView {
		t.Helper()
		snap, err := e.s.loadSnap(ctx)
		if err != nil {
			t.Fatal(err)
		}
		chs, err := e.s.channelsFromData(snap.Data, primaryID)
		if err != nil {
			t.Fatal(err)
		}
		return []ChannelView{e.s.channelViewFromResolved(snap.Data, primaryID, true, chs[0]), e.s.channelViewFromResolved(snap.Data, primaryID, true, chs[1])}
	}
	if v := view()[1]; v.State != MMStateError || v.LastError == "" || v.Configured {
		t.Errorf("unreadable token: %+v", v)
	}
	// The rate-limit gate of this replica suspends before the state is stored.
	g := e.s.mmGateFor(tokenHash(testMMToken))
	until := time.Now().Add(time.Hour)
	g.seedSuspension(until)
	if v := view()[0]; v.State != MMStateSuspended || v.SuspendedUntil == "" {
		t.Errorf("suspended gate: %+v", v)
	}
	g2 := func(state mmBotState) ChannelView {
		if err := mutate(ctx, e.s.o.Backend, mmBotKey(tokenHash(testMMToken)), func(bs *mmBotState) error { *bs = state; return nil }); err != nil {
			t.Fatal(err)
		}
		e.s.mmGateMu.Lock()
		delete(e.s.mmGates, tokenHash(testMMToken))
		e.s.mmGateMu.Unlock()
		return view()[0]
	}
	// A stored "suspended" whose time passed reads as the last connection.
	if v := g2(mmBotState{State: MMStateSuspended, LastConnect: e.clock.now()}); v.State != MMStateOK {
		t.Errorf("expired suspension after a connect: %+v", v)
	}
	if v := g2(mmBotState{State: MMStateSuspended}); v.State != MMStateOff {
		t.Errorf("expired suspension, never connected: %+v", v)
	}
}

func TestLinkCodeForChannelKinds(t *testing.T) {
	ctx := t.Context()
	e, _ := mmWeb(t)
	storeChannels(t, e,
		ChannelRecord{ID: "t", Type: ChannelTelegram},
		ChannelRecord{ID: "so", Type: ChannelTelegram, SendOnly: true},
		ChannelRecord{ID: "odd", Type: "sms"},
	)
	code, exp, err := e.s.LinkCodeForChannel(ctx, primaryID, "", "t")
	if err != nil || code == "" || !exp.After(e.clock.now()) {
		t.Fatal(code, exp, err)
	}
	for id, want := range map[string]error{"so": errSendOnlyLinkCode, "odd": ErrInvalid, "missing": ErrInvalid} {
		if _, _, err := e.s.LinkCodeForChannel(ctx, primaryID, "", id); !errors.Is(err, want) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, _, err := e.s.LinkCodeForChannel(ctx, "no such cluster", "", "t"); err == nil {
		t.Error("bad cluster accepted")
	}
	if _, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, " "); err != nil {
		t.Errorf("without a channel id: %v", err)
	}
	if err := e.s.UnlinkChannel(ctx, "no such cluster", ChannelTelegram, ""); err == nil {
		t.Error("bad cluster accepted")
	}
	for _, typ := range []string{ChannelTelegram, ChannelMattermost} {
		if err := e.s.UnlinkChannel(ctx, primaryID, typ, ""); err != nil {
			t.Errorf("unlink %s without a channel id: %v", typ, err)
		}
	}
	// Claiming a code needs a bot and a valid cluster.
	if _, _, _, _, ok, err := e.s.claimTGLinkCode(ctx, primaryID, "", code, tgChat{}, "u", false); ok || err != nil {
		t.Error(ok, err)
	}
	if _, _, _, _, ok, err := e.s.claimMMLinkCode(ctx, primaryID, "", code, testMMChanID, "n", "u", false); ok || err != nil {
		t.Error(ok, err)
	}
	if _, _, _, _, _, err := e.s.claimTGLinkCode(ctx, "no such cluster", "h", code, tgChat{}, "u", false); err == nil {
		t.Error("bad cluster accepted")
	}
}

func TestChannelTokenReading(t *testing.T) {
	e, _, _ := newMMEnv(t, nil)
	legacy, err := store.Seal(e.s.o.TokenKey, tokenAADLegacy, []byte(testToken))
	if err != nil {
		t.Fatal(err)
	}
	// A token sealed before per-cluster AADs is still readable as the primary.
	tok, src, err := e.s.openChannelTGToken(primaryID, ChannelTelegram, &tokenRecord{V: 1, Sealed: legacy})
	if tok != testToken || src != SourceWeb || err != nil {
		t.Error(tok, src, err)
	}
	for _, rec := range []*tokenRecord{nil, {}} {
		if _, _, err := e.s.openChannelMMToken(primaryID, "x", rec); !errors.Is(err, errNoMMToken) {
			t.Error(err)
		}
	}
	if DefaultIDString() != primaryID {
		t.Error(DefaultIDString())
	}
	// A display name falls back from the channel to the chat to the type.
	for want, c := range map[string]resolvedChannel{
		"#ops":     {rec: ChannelRecord{Type: ChannelMattermost}, mmCfg: mmConfig{ChannelName: "ops"}},
		"-5":       {rec: ChannelRecord{Type: ChannelTelegram}, link: Link{ChatID: -5}},
		"Telegram": {rec: ChannelRecord{Type: ChannelTelegram}},
	} {
		if got := c.displayName(); got != want {
			t.Errorf("display name %q, want %q", got, want)
		}
	}
	if !deliveryAllowsChannel("", ChannelTelegram) || deliveryAllowsChannel(ChannelMattermost, ChannelTelegram) || !deliveryAllowsChannel("other", ChannelTelegram) {
		t.Error("delivery restriction")
	}
	e.s.warnLegacyDeliveryOnce(primaryID, "")
	e.s.warnLegacyDeliveryOnce(primaryID, ChannelTelegram)
	e.s.warnLegacyDeliveryOnce(primaryID, ChannelTelegram)
	if n := strings.Count(e.logs.String(), "is ignored because per-channel"); n != 1 {
		t.Errorf("warned %d times", n)
	}
	if id, err := validateTGChatID("  "); id != 0 || err != nil {
		t.Error(id, err)
	}
}

func TestMutateChannelsFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e, _, _ := newMMEnv(t, nil)
	// A conflicting write backs off, and a cancelled caller stops retrying.
	e.s.o.Backend = &faultStore{conflict: true}
	same := func(c []ChannelRecord) ([]ChannelRecord, error) { return c, nil }
	if err := e.s.mutateChannels(ctx, primaryID, same); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if _, err := e.s.mutateLegacyOrChannels(ctx, primaryID, nil, func(map[string][]byte) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	// A first write on an empty store creates the data map.
	empty := newEnv(t, func(o *Options) { o.Backend = &faultStore{} })
	boom := errors.New("boom")
	if _, err := empty.s.mutateLegacyOrChannels(t.Context(), primaryID, nil, func(map[string][]byte) error { return boom }); !errors.Is(err, boom) {
		t.Error(err)
	}
	if err := empty.s.mutateChannels(t.Context(), primaryID, func([]ChannelRecord) ([]ChannelRecord, error) { return nil, nil }); err != nil {
		t.Error(err)
	}
	if err := setStoredJSON(map[string][]byte{}, "k", func() {}); err == nil {
		t.Error("encoded a func")
	}
}

func ptr[T any](v T) *T { return &v }

// With the chat channel left to the console, its ID is still validated, and
// clearing it drops the server it was bound to.
func TestConsoleChannelIDUnderDeploymentServer(t *testing.T) {
	ctx := t.Context()
	e, _ := fileEnv(t, map[string]any{"chatId": groupID}, map[string]any{"apiUrl": "fake"}, true, nil)
	set := func(id string) error {
		return e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
			{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true},
			{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true, ChannelID: id},
			{ID: "x", Type: ChannelTelegram, Enabled: true, Token: testToken2},
		}}, "root")
	}
	if err := set("short"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad channel id: %v", err)
	}
	if err := set(testMMChanID); err != nil {
		t.Fatal(err)
	}
	if got := storedChannels(t, e)[1].MM; got.ChannelID != testMMChanID || got.ChannelBoundURL == "" {
		t.Errorf("chosen channel: %+v", got)
	}
	if err := set(""); err != nil {
		t.Fatal(err)
	}
	if got := storedChannels(t, e)[1].MM; got.ChannelID != "" || got.ChannelBoundURL != "" {
		t.Errorf("cleared channel: %+v", got)
	}
	// The deployment's chat still counts as linked when another is unlinked.
	if err := e.s.UnlinkChannel(ctx, primaryID, ChannelTelegram, "x"); err != nil {
		t.Fatal(err)
	}
	// Nothing to unlink on a chat channel that was never linked.
	before := storedChannels(t, e)
	if err := e.s.UnlinkChannel(ctx, primaryID, ChannelMattermost, ChannelMattermost); !errors.Is(err, ErrConfigFromFile) && err != nil {
		t.Fatal(err)
	}
	if len(storedChannels(t, e)) != len(before) {
		t.Error("channels changed")
	}
}

func TestSetChannelsClearsTokenAndOldDeliveryChoice(t *testing.T) {
	ctx := t.Context()
	e, fm := mmWeb(t)
	if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keySettings), func(st *Settings) error {
		*st = DefaultSettings()
		st.Delivery = ChannelTelegram
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	set := func(c ...ChannelInput) {
		t.Helper()
		if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: c}, "root"); err != nil {
			t.Fatal(err)
		}
	}
	mm := ChannelInput{ID: "m", Type: ChannelMattermost, APIURL: fm.URL, Token: testMMToken}
	set(ChannelInput{ID: "x", Type: ChannelTelegram, Token: testToken}, mm)
	set(ChannelInput{ID: "x", Type: ChannelTelegram, ClearToken: true}, mm)
	if got := storedChannels(t, e)[0]; got.Token != nil {
		t.Error("token kept")
	}
	st, err := read[Settings](ctx, e.s.o.Backend, clusterKey(primaryID, keySettings))
	if err != nil || st.Delivery != "" {
		t.Errorf("delivery restriction kept: %q %v", st.Delivery, err)
	}
	if err := e.s.UnlinkChannel(ctx, primaryID, ChannelMattermost, "m"); err != nil {
		t.Fatal(err)
	}
	// An emptied stub of a primary chat channel is not listed.
	storeChannels(t, e, ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost})
	recs, _, err := e.s.loadChannelRecords(snapData(t, e), primaryID)
	if err != nil || len(recs) != 0 {
		t.Errorf("stub listed: %+v %v", recs, err)
	}
}

func snapData(t *testing.T, e *env) map[string][]byte {
	t.Helper()
	snap, err := e.s.loadSnap(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return snap.Data
}

// Ten wrong codes burn the pending code on every channel that shares it.
func TestWrongLinkCodesLockTheCode(t *testing.T) {
	ctx := t.Context()
	e, _ := fileEnv(t, map[string]any{"chatId": groupID}, nil, false, func(o *Options) { o.TokenFile = "" })
	exp := e.clock.now().Add(codeTTL)
	sealed, err := store.Seal(e.s.o.TokenKey, tokenAADForChannel(primaryID, "x"), []byte(testToken2))
	if err != nil {
		t.Fatal(err)
	}
	h := hashCode("ABCDE")
	storeChannels(t, e,
		ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Link: &Link{CodeHash: h, CodeExpires: exp}},
		ChannelRecord{ID: "x", Type: ChannelTelegram, Token: &tokenRecord{V: tokenVersion, Sealed: sealed}, Link: &Link{CodeHash: h, CodeExpires: exp}},
	)
	for range maxCodeTries {
		if _, _, _, _, ok, err := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken2), "WRONG", tgChat{ID: 5}, "u", true); ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	for _, c := range storedChannels(t, e) {
		if c.Link.CodeHash != "" {
			t.Errorf("%s: the code survived", c.ID)
		}
	}
}

func TestMMClientForChannelRefusals(t *testing.T) {
	e, _ := mmWeb(t)
	broken := errors.New("broken token")
	for want, ch := range map[string]resolvedChannel{
		"broken token":   {tokErr: broken},
		"bad config":     {tok: "t", mmCfgErr: "bad config"},
		"is linked":      {tok: "t"},
		"must use https": {tok: "t", mmCfg: mmConfig{APIURL: "http://chat.example.com"}},
	} {
		if _, _, _, err := e.s.mmClientForChannel(nil, ch); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q: %v", want, err)
		}
	}
}

// A record that cannot be encoded is reported and nothing is stored.
func TestUnencodableChannelIsNotSaved(t *testing.T) {
	e, _ := mmWeb(t)
	bad := func(_ map[string][]byte, _ []ChannelRecord) ([]ChannelRecord, error) {
		return []ChannelRecord{{ID: "x", CodeExpires: time.Date(20000, 1, 1, 0, 0, 0, 0, time.UTC)}}, nil
	}
	if err := e.s.mutateChannelsWithData(context.Background(), primaryID, bad); err == nil {
		t.Error("saved")
	}
	storeChannels(t, e, ChannelRecord{ID: "y", Type: ChannelTelegram})
	if _, err := e.s.mutateLegacyOrChannels(context.Background(), primaryID, bad, nil); err == nil {
		t.Error("saved")
	}
	if got := storedChannels(t, e); len(got) != 1 || got[0].ID != "y" {
		t.Errorf("stored %+v", got)
	}
}
