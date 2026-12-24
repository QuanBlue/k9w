package alerts

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func storeRaw(t *testing.T, e *env, kv map[string]string) {
	t.Helper()
	snap, err := e.s.o.Backend.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	d := map[string][]byte{}
	for k, v := range snap.Data {
		d[k] = v
	}
	for k, v := range kv {
		d[k] = []byte(v)
	}
	if err := e.s.o.Backend.Save(t.Context(), snap, d); err != nil {
		t.Fatal(err)
	}
}

func storeData(t *testing.T, e *env) map[string][]byte {
	t.Helper()
	snap, err := e.s.o.Backend.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return snap.Data
}

func TestMMChannelBinding(t *testing.T) {
	const api = "https://Chat.example.com/"
	for name, c := range map[string]struct {
		cfg  mmConfig
		eff  string
		want bool
	}{
		"no channel":               {mmConfig{}, api, false},
		"no server":                {mmConfig{ChannelID: "c"}, "  ", false},
		"bound to it":              {mmConfig{ChannelID: "c", ChannelBoundURL: "https://chat.example.com"}, api, true},
		"saved with it":            {mmConfig{ChannelID: "c", APIURL: api}, api, true},
		"linked before binding":    {mmConfig{ChannelID: "c"}, api, true},
		"bound to another server":  {mmConfig{ChannelID: "c", ChannelBoundURL: "https://other.example.com", APIURL: api}, api, false},
		"saved for another server": {mmConfig{ChannelID: "c", APIURL: "https://other.example.com"}, api, false},
	} {
		if got := mmChannelBoundOK(c.cfg, c.eff); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestMMTokenSourcesWithoutDirectory(t *testing.T) {
	e := newEnv(t, nil)
	if tok, ok := e.s.mmDirToken(primaryID); ok || tok != "" {
		t.Fatal("a token without a directory")
	}
	dir := t.TempDir()
	e = newEnv(t, func(o *Options) { o.MMTokensDir = dir })
	if _, ok := e.s.mmDirToken("../x"); ok || e.s.mmTokenFromFile("../x") {
		t.Fatal("an invalid cluster id must not reach the file system")
	}
	e.s.mmGateMu.Lock()
	e.s.mmGates = nil
	e.s.mmGateMu.Unlock()
	if g := e.s.mmGateFor("h"); g == nil || g != e.s.mmGateFor("h") {
		t.Fatal("one gate for each token")
	}
}

// A damaged legacy link record must not hide a bot whose token and server
// are readable.
func TestConfiguredBotsSurviveADamagedLinkRecord(t *testing.T) {
	e, _, _ := newMMEnv(t, func(o *Options) { o.MMTokensDir = t.TempDir() })
	storeRaw(t, e, map[string]string{clusterKey(primaryID, keyLink): "{"})
	data := storeData(t, e)
	if !e.s.hasTGConfiguredData(data) {
		t.Fatal("the Telegram token file is there")
	}
	if e.s.mmReadyFromData(data, primaryID) {
		t.Fatal("no Mattermost bot is set up")
	}
	e2, fm, _ := newMMEnv(t, func(o *Options) { o.TokenFile = "" })
	if err := e2.s.SetMattermost(t.Context(), primaryID, MMConfigInput{APIURL: fm.URL, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	storeRaw(t, e2, map[string]string{clusterKey(primaryID, keyLink): "{"})
	if !e2.s.mmReadyFromData(storeData(t, e2), primaryID) || e2.s.hasTGConfiguredData(storeData(t, e2)) {
		t.Fatal("the Mattermost bot is set up, no Telegram bot")
	}
}

func TestMMClientNeedsAUsableConfiguration(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, func(o *Options) { o.TokenFile = "" })
	if _, _, err := e.s.mmMessengerCtx(ctx, primaryID); err == nil {
		t.Fatal("no token and no server")
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	m, cfg, err := e.s.mmMessengerCtx(ctx, primaryID)
	if err != nil || m.c == nil || cfg.APIURL != fm.URL {
		t.Fatal(err, cfg)
	}
	storeRaw(t, e, map[string]string{clusterKey(primaryID, keyMM): `{}`})
	if _, _, err := e.s.mmMessengerCtx(ctx, primaryID); !errors.Is(err, ErrNotLinked) {
		t.Fatal(err)
	}
	storeRaw(t, e, map[string]string{clusterKey(primaryID, keyMM): `{"apiUrl":"http://chat.example.com"}`})
	if _, _, err := e.s.mmMessengerCtx(ctx, primaryID); !errors.Is(err, ErrInvalid) {
		t.Fatal("a plain http server must be refused: ", err)
	}
	fs := &faultStore{failLoad: 1}
	e.s.o.Backend = fs
	if _, _, err := e.s.mmMessengerCtx(ctx, primaryID); !errors.Is(err, errStoreDown) {
		t.Fatal(err)
	}
}

func TestSetMattermostOnListedChannels(t *testing.T) {
	ctx := t.Context()
	e, fm := mmWeb(t)
	in := MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID}
	storeChannels(t, e, ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Name: "Telegram", Enabled: true})
	if err := e.s.SetMattermost(ctx, primaryID, in, "root"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "token is required") {
		t.Fatal(err)
	}
	withTok := in
	withTok.Token = testMMToken
	if err := e.s.SetMattermost(ctx, primaryID, withTok, "root"); err != nil {
		t.Fatal(err)
	}
	chs := storedChannels(t, e)
	if len(chs) != 2 || chs[1].ID != ChannelMattermost || chs[1].MM.ChannelID != testMMChanID || chs[1].MMToken == nil {
		t.Fatalf("appended: %+v", chs)
	}
	// An empty token keeps the stored one; no channel means direct messages only.
	noChan := MMConfigInput{APIURL: fm.URL}
	if err := e.s.SetMattermost(ctx, primaryID, noChan, "root"); err != nil {
		t.Fatal(err)
	}
	if mm := storedChannels(t, e)[1].MM; mm.ChannelID != "" || mm.ChannelBoundURL != "" || mm.Gen != 2 {
		t.Fatalf("direct only: %+v", mm)
	}
	// A second channel of the type is the one changed when the primary is absent.
	rec := storedChannels(t, e)[1]
	rec.ID, rec.MM = "extra", &mmConfig{APIURL: fm.URL}
	storeChannels(t, e, rec)
	if err := e.s.SetMattermost(ctx, primaryID, withTok, "root"); err != nil {
		t.Fatal(err)
	}
	if got := storedChannels(t, e); len(got) != 1 || got[0].ID != "extra" || got[0].MM.ChannelID != testMMChanID {
		t.Fatalf("extra: %+v", got)
	}
}

func TestMattermostChangesRefuseDamagedRecords(t *testing.T) {
	ctx := t.Context()
	e, fm := mmWeb(t)
	storeRaw(t, e, map[string]string{clusterKey(primaryID, keyMM): "{"})
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, Token: testMMToken}, "root"); err == nil {
		t.Fatal("set over a damaged record")
	}
	if err := e.s.UnlinkMattermost(ctx, primaryID); err == nil {
		t.Fatal("unlink of a damaged record")
	}
	if err := e.s.ClearMattermost(ctx, primaryID); err == nil {
		t.Fatal("clear of a damaged record")
	}
	storeRaw(t, e, map[string]string{clusterKey(primaryID, keyMM): "{}", clusterKey(primaryID, keyMMToken): "{"})
	if err := e.s.ClearMattermost(ctx, primaryID); err == nil {
		t.Fatal("clear over a damaged token record")
	}
	if got := string(storeData(t, e)[clusterKey(primaryID, keyMMToken)]); got != "{" {
		t.Fatal("rewritten: ", got)
	}
	// An empty token needs a readable stored one.
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestUnlinkAndClearWithoutAnythingToRemove(t *testing.T) {
	ctx := t.Context()
	e, _ := mmWeb(t)
	before := len(storeData(t, e))
	if err := e.s.UnlinkMattermost(ctx, primaryID); err != nil {
		t.Fatal(err)
	}
	if err := e.s.ClearMattermost(ctx, primaryID); err != nil {
		t.Fatal(err)
	}
	if len(storeData(t, e)) != before {
		t.Fatal("wrote records: ", storeData(t, e))
	}
	storeChannels(t, e, ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Name: "Telegram", Enabled: true})
	raw := string(storeData(t, e)[clusterKey(primaryID, keyChannels)])
	if err := e.s.ClearMattermost(ctx, primaryID); err != nil {
		t.Fatal(err)
	}
	if string(storeData(t, e)[clusterKey(primaryID, keyChannels)]) != raw {
		t.Fatal("changed the list")
	}
}

// The deployment's channel and token cannot be removed from the console.
func TestDeploymentMattermostSurvivesUnlinkAndClear(t *testing.T) {
	ctx := t.Context()
	e, fm := fileEnv(t, nil, map[string]any{"apiUrl": "fake"}, true, nil)
	storeChannels(t, e, ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost, Name: "M", Enabled: true, MM: &mmConfig{APIURL: fm.URL, ChannelID: testMMChanID}})
	if err := e.s.ClearMattermost(ctx, primaryID); !errors.Is(err, ErrConfigFromFile) {
		t.Fatal(err)
	}
	// Only the token comes from the deployment here: the stored config goes,
	// the channel entry stays for the token.
	e, fm = fileEnv(t, nil, nil, true, nil)
	storeChannels(t, e, ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost, Name: "M", Enabled: true, MM: &mmConfig{APIURL: fm.URL, ChannelID: testMMChanID}})
	if err := e.s.ClearMattermost(ctx, primaryID); err != nil {
		t.Fatal(err)
	}
	if got := storedChannels(t, e); len(got) != 1 || got[0].MM != nil {
		t.Fatalf("%+v", got)
	}
	raw := string(storeData(t, e)[clusterKey(primaryID, keyChannels)])
	if err := e.s.ClearMattermost(ctx, primaryID); err != nil || string(storeData(t, e)[clusterKey(primaryID, keyChannels)]) != raw {
		t.Fatal("nothing left to clear: ", err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL}, "root"); err != nil {
		t.Fatal("the token file is enough: ", err)
	}
	// A channel of the deployment is left alone by unlink.
	e, _ = fileEnv(t, nil, map[string]any{"apiUrl": "fake", "channelId": testMMChanID}, true, nil)
	if err := e.s.UnlinkMattermost(ctx, primaryID); !errors.Is(err, ErrConfigFromFile) {
		t.Fatal(err)
	}
}

func TestTestMattermostRefusesAnUnknownCluster(t *testing.T) {
	e, _ := mmWeb(t)
	if _, err := e.s.TestMattermost(t.Context(), "Not A Cluster", MMConfigInput{}); err == nil {
		t.Fatal("accepted")
	}
}

func TestMMViewShowsLinkTimeErrorsAndSuspension(t *testing.T) {
	ctx := t.Context()
	e, fm := mmWeb(t)
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	linked := time.Date(2026, 6, 30, 10, 0, 0, 0, time.UTC)
	if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyMM), func(c *mmConfig) error {
		c.ChannelID, c.LinkedAt, c.ChannelBoundURL = testMMChanID, linked, normMMURL(fm.URL)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	until := e.clock.now().Add(time.Hour)
	e.s.mmGateFor(tokenHash(testMMToken)).seedSuspension(until)
	v := e.s.mmViewFromData(storeData(t, e), primaryID, true)
	if v.LinkedAt != "2026-06-30T10:00:00Z" || v.State != MMStateSuspended || v.SuspendedUntil != until.UTC().Format(time.RFC3339) {
		t.Fatalf("%+v", v)
	}
	bad, _ := fileEnv(t, nil, map[string]any{"apiUrl": "http://chat.example.com"}, true, nil)
	if v := bad.s.mmViewFromData(storeData(t, bad), primaryID, true); v.State != MMStateError || v.LastError == "" || v.Configured {
		t.Fatalf("broken deployment entry: %+v", v)
	}
}

func TestAlertsConfigFileEdges(t *testing.T) {
	dir := t.TempDir()
	e := newEnv(t, func(o *Options) { o.ConfigFile = dir })
	if _, ok := e.s.tgFileCluster(primaryID); ok {
		t.Fatal("a directory is not a config file")
	}
	if !strings.Contains(e.logs.String(), "cannot read alerts config file") {
		t.Fatal(e.logs.String())
	}
	if name, err := validateFileChannelName("   "); name != "" || err != nil {
		t.Fatal(name, err)
	}

	path := filepath.Join(t.TempDir(), "c.json")
	writeAlertsConfigFile(t, path, `{"telegram":{"clusters":{"default":{"receive":false}}}}`)
	e = newEnv(t, func(o *Options) { o.ConfigFile = path })
	fc, ok := e.s.tgFileCluster(primaryID)
	if !ok || fc.hasChatID || !fc.receiveSet || fc.receive {
		t.Fatalf("%+v %v", fc, ok)
	}
	if !strings.Contains(e.logs.String(), "receive: false but no chatId") {
		t.Fatal(e.logs.String())
	}
}

func TestTelegramGroupOfTheDeploymentOnLegacyRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeAlertsConfigFile(t, path, `{"telegram":{"clusters":{"default":{"chatId":-100}}}}`)
	e := newEnv(t, func(o *Options) { o.ConfigFile = path })
	e.s.tgTitleMu.Lock()
	e.s.tgTitles = nil
	e.s.tgTitleMu.Unlock()
	data := map[string][]byte{clusterKey(primaryID, keyLink): []byte(`{"chatId":-5,"codeHash":"h","tries":2}`)}
	l, src, err := e.s.tgEffectiveLink(data, primaryID)
	if err != nil || src != SourceFile || l.ChatID != -100 || l.Title != "-100" || l.CodeHash != "h" || l.Tries != 2 {
		t.Fatal(l, src, err)
	}
	e.s.rememberTGChatTitle(-100, "Ops")
	if l, _, _ := e.s.tgEffectiveLink(data, primaryID); l.Title != "Ops" {
		t.Fatal(l)
	}
	if _, _, err := e.s.tgEffectiveLink(map[string][]byte{clusterKey(primaryID, keyLink): []byte("{")}, primaryID); err == nil {
		t.Fatal("a damaged link was read")
	}

	// An entry k9w cannot use links nothing, but keeps a pending code.
	bad := filepath.Join(t.TempDir(), "bad.json")
	writeAlertsConfigFile(t, bad, `{"telegram":{"clusters":{"default":{"chatId":5}}}}`)
	e = newEnv(t, func(o *Options) { o.ConfigFile = bad })
	l, src, err = e.s.tgEffectiveLink(data, primaryID)
	if err != nil || src != SourceFile || l.ChatID != 0 || l.CodeHash != "h" {
		t.Fatal(l, src, err)
	}
	// A group linked in the console says so.
	e = newEnv(t, nil)
	if l, src, _ := e.s.tgEffectiveLink(data, primaryID); src != SourceWeb || l.ChatID != -5 {
		t.Fatal(l, src)
	}
}

func TestMattermostTargetOnLegacyRecords(t *testing.T) {
	const api = "https://chat.example.com"
	entry := func(doc string) *env {
		path := filepath.Join(t.TempDir(), "c.json")
		writeAlertsConfigFile(t, path, doc)
		return newEnv(t, func(o *Options) { o.ConfigFile = path })
	}
	saved := func(bound string) map[string][]byte {
		return map[string][]byte{clusterKey(primaryID, keyMM): []byte(`{"apiUrl":"` + bound + `","channelId":"` + testMMChanID + `","channelName":"ops","gen":3}`)}
	}

	e := entry(`{"mattermost":{"clusters":{"default":{"apiUrl":"http://chat.example.com"}}}}`)
	_, cfgSrc, chanSrc, cfgErr, err := e.s.mmEffectiveConfig(nil, primaryID)
	if err != nil || cfgSrc != SourceFile || chanSrc != SourceFile || cfgErr == "" {
		t.Fatal(cfgSrc, chanSrc, cfgErr, err)
	}

	e = entry(`{"mattermost":{"clusters":{"default":{"apiUrl":"` + api + `"}}}}`)
	cfg, cfgSrc, chanSrc, _, _ := e.s.mmEffectiveConfig(saved(api), primaryID)
	if cfgSrc != SourceFile || chanSrc != SourceWeb || cfg.ChannelID != testMMChanID || cfg.ChannelName != "ops" {
		t.Fatal(cfg, cfgSrc, chanSrc)
	}
	cfg, cfgSrc, chanSrc, _, _ = e.s.mmEffectiveConfig(saved("https://other.example.com"), primaryID)
	if cfgSrc != SourceFile || chanSrc != "" || cfg.ChannelID != "" || cfg.APIURL != api {
		t.Fatal("a channel of another server: ", cfg, chanSrc)
	}

	e = newEnv(t, nil)
	data := map[string][]byte{clusterKey(primaryID, keyMM): []byte(`{"apiUrl":"` + api + `","channelId":"` + testMMChanID + `","channelBoundUrl":"https://other.example.com","channelName":"ops"}`)}
	cfg, cfgSrc, chanSrc, _, _ = e.s.mmEffectiveConfig(data, primaryID)
	if cfg.ChannelID != "" || cfg.ChannelName != "" || cfgSrc != SourceWeb || chanSrc != "" {
		t.Fatal(cfg, cfgSrc, chanSrc)
	}
	if _, _, _, _, err := e.s.mmEffectiveConfig(map[string][]byte{clusterKey(primaryID, keyMM): []byte("{")}, primaryID); err == nil {
		t.Fatal("a damaged record was read")
	}
}
