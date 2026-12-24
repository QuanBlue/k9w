package alerts

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/promcache"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

type changingSource struct{ ch chan string }

func (c changingSource) Snapshot(context.Context, string) ([]*alert.Alert, error) { return nil, nil }
func (c changingSource) Changed() <-chan string                                   { return c.ch }

func TestExternalChangesWakeTheClusterEngine(t *testing.T) {
	src := changingSource{ch: make(chan string)}
	e := newEnv(t, func(o *Options) { o.External = src })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.s.forwardExternal(ctx) }()
	src.ch <- "prod"
	src.ch <- "prod" // a second change while the first is pending is not queued
	src.ch <- "other"
	if len(e.s.extKick("prod")) != 1 {
		t.Fatal("the engine was not woken")
	}
	cancel()
	<-done
	closed := make(chan struct{})
	close(src.ch)
	go func() { defer close(closed); e.s.forwardExternal(t.Context()) }()
	<-closed
}

func TestExternalSourceIsReadWhileRunning(t *testing.T) {
	src := changingSource{ch: make(chan string, 1)}
	e := newEnv(t, func(o *Options) { o.External = src })
	e.s.Start()
	src.ch <- primaryID
	waitFor(t, "the change is taken", func() bool { return len(src.ch) == 0 })
	e.s.Close()
}

func TestServiceDefaults(t *testing.T) {
	var none *Service
	if none.HoldsLease(primaryID) {
		t.Fatal("no service holds nothing")
	}
	e := newEnv(t, nil)
	if e.s.sendTimeout() != 15*time.Second || (&Service{}).sendTimeout() != 15*time.Second || !e.s.DeploymentSendsResolved() {
		t.Fatal(e.s.sendTimeout())
	}
}

// Alerts on with no usable bot token: the status says why.
func TestUnusableBotTokenIsShownInTheStatus(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.TokenKey, o.TokenFile, o.Tick, o.LeaseTTL = mmTestKey(), "", 5*time.Millisecond, 300*time.Millisecond
	})
	storeChannels(t, e,
		ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Name: "Telegram", Enabled: true, Token: &tokenRecord{Sealed: []byte("x")}, Link: &Link{ChatID: -1}},
		ChannelRecord{ID: "b", Type: ChannelTelegram, Name: "B", Enabled: true})
	e.s.Start()
	waitFor(t, "the reason is recorded", func() bool {
		rt, err := read[runtime](t.Context(), e.s.o.Backend, clusterKey(primaryID, keyRuntime))
		return err == nil && strings.Contains(rt.Status.LastError, "cannot be read")
	})
	e.s.Close()
}

// A cluster whose records cannot be read starts no bot and stops nothing else.
func TestUnreadableChannelRecordsStartNoBot(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Tick, o.LeaseTTL = 5*time.Millisecond, 300*time.Millisecond })
	storeRaw(t, e, map[string]string{clusterKey(primaryID, keyLink): "{"})
	e.s.Start()
	waitFor(t, "leading", func() bool { return e.s.HoldsLease("") })
	time.Sleep(30 * time.Millisecond) // a few passes over the records
	e.s.Close()
	if n := e.tg.pollCount(); n != 0 {
		t.Fatal("polled ", n)
	}
}

func nilQuery(context.Context, string) ([]promcache.Sample, error) { return nil, nil }

func TestViewSaysWhyForecastsAreOff(t *testing.T) {
	ctx := t.Context()
	var q rightsizing.Query
	var qerr error
	e := newEnv(t, func(o *Options) {
		o.ForecastMetrics = func(string) (rightsizing.Query, error) { return q, qerr }
	})
	status := func() string {
		v, err := e.s.View(ctx, primaryID)
		if err != nil {
			t.Fatal(err)
		}
		return v.Status.RuleErrors[KindDiskFillForecast]
	}
	if got := status(); got != forecastNeedsMetrics {
		t.Fatal(got)
	}
	qerr = errors.New("metrics URL is wrong")
	if got := status(); got != readError(qerr) {
		t.Fatal(got)
	}
	// Once metrics are set up, the old stored note is dropped.
	q, qerr = nilQuery, nil
	if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Status.RuleErrors = map[string]string{KindDiskFillForecast: forecastNeedsMetrics}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != "" {
		t.Fatal(got)
	}
	// Backups that are not set up are reported for the backup rule.
	st := DefaultSettings()
	r := st.Rules[KindBackupFailed]
	r.Enabled = true
	st.Rules[KindBackupFailed] = r
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}
	storeRaw(t, e, map[string]string{clusterKey(primaryID, keyRuntime): "{}"})
	v, err := e.s.View(ctx, primaryID)
	if err != nil || v.Status.RuleErrors[KindBackupFailed] != backupsNotConfigured {
		t.Fatal(v.Status.RuleErrors, err)
	}
}

func TestListShowsTheStateOfEachTelegramChannel(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, func(o *Options) { o.TokenKey, o.TokenFile = mmTestKey(), "" })
	sealed, err := store.Seal(e.s.o.TokenKey, tokenAADForChannel(primaryID, "broken"), []byte(testToken))
	if err != nil {
		t.Fatal(err)
	}
	storeChannels(t, e,
		ChannelRecord{ID: "off", Type: ChannelTelegram, Name: "Off"},
		ChannelRecord{ID: "broken", Type: ChannelTelegram, Name: "Broken", Enabled: true, Token: &tokenRecord{V: tokenVersion, Sealed: sealed}})
	if err := mutate(ctx, e.s.o.Backend, botKey(tokenHash(testToken)), func(bs *botState) error {
		bs.LastError, bs.LastErrAt = "telegram: 409 Conflict", e.clock.now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := e.s.List(ctx, []ClusterInfo{{ID: primaryID, Primary: true}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range rows[0].Channels {
		got[c.ID] = c.State
	}
	if got["off"] != "off" || got["broken"] != "error" {
		t.Fatalf("%v", rows[0].Channels)
	}
}

func TestLinkCodeNeedsAChannelThatCanBeLinked(t *testing.T) {
	ctx := t.Context()
	e, _ := mmWeb(t)
	tg := ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Name: "T", Enabled: true}
	sendOnly := tg
	sendOnly.SendOnly = true
	mm := ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost, Name: "M", Enabled: true, MM: &mmConfig{APIURL: "https://c.example.com"}}
	for name, c := range map[string]struct {
		channel string
		recs    []ChannelRecord
		want    string
	}{
		"no chat channel":  {ChannelMattermost, []ChannelRecord{tg}, "no Mattermost-compatible channel"},
		"no Telegram":      {ChannelTelegram, []ChannelRecord{mm}, "no Telegram channel"},
		"send only":        {ChannelTelegram, []ChannelRecord{mm, sendOnly}, "only sends alerts"},
		"nothing linkable": {"", []ChannelRecord{sendOnly}, "no linkable channel"},
		"unknown kind":     {"slack", nil, "telegram or mattermost"},
	} {
		storeChannels(t, e, c.recs...)
		if _, _, err := e.s.LinkCodeFor(ctx, primaryID, c.channel); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Without a name both kinds get the code, the send-only channel does not.
	storeChannels(t, e, mm, sendOnly, ChannelRecord{ID: "two", Type: ChannelTelegram, Name: "2", Enabled: true})
	code, _, err := e.s.LinkCode(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	got := storedChannels(t, e)
	if got[0].CodeHash != hashCode(code) || got[1].Link != nil || got[2].Link == nil || got[2].Link.CodeHash != hashCode(code) {
		t.Fatalf("%+v", got)
	}
}

// Codes for a channel the deployment sets cannot be made in the console.
func TestLinkCodeLeavesDeploymentChannelsAlone(t *testing.T) {
	ctx := t.Context()
	e, fm := fileEnv(t, map[string]any{"chatId": -100}, map[string]any{"apiUrl": "fake", "channelId": testMMChanID}, true, nil)
	recs := []ChannelRecord{
		{ID: ChannelTelegram, Type: ChannelTelegram, Name: "T", Enabled: true},
		{ID: ChannelMattermost, Type: ChannelMattermost, Name: "M", Enabled: true, MM: &mmConfig{APIURL: fm.URL}},
	}
	storeChannels(t, e, recs...)
	for _, kind := range []string{ChannelTelegram, ChannelMattermost, ""} {
		if _, _, err := e.s.LinkCodeFor(ctx, primaryID, kind); !errors.Is(err, ErrConfigFromFile) {
			t.Errorf("%q: %v", kind, err)
		}
	}
	// The list changes between the check and the write: the same refusal.
	run := func(chFn string) {
		_, _, err := e.s.LinkCodeFor(ctx, primaryID, chFn)
		if !errors.Is(err, ErrConfigFromFile) {
			t.Errorf("%q: %v", chFn, err)
		}
	}
	run(ChannelTelegram)
}

func TestLinkCodeWithADamagedLegacyRecord(t *testing.T) {
	e := newEnv(t, nil)
	storeRaw(t, e, map[string]string{clusterKey(primaryID, keyLink): "{"})
	if _, _, err := e.s.LinkCode(t.Context(), primaryID); err == nil {
		t.Fatal("overwrote a damaged record")
	}
	if ok, err := e.s.useCode(t.Context(), primaryID, "ABC", tgChat{ID: -1}, "x", true); ok || err == nil {
		t.Fatal(ok, err)
	}
	if ok, err := e.s.useCode(t.Context(), "Not A Cluster", "ABC", tgChat{ID: -1}, "x", true); ok || err == nil {
		t.Fatal(ok, err)
	}
}

func TestLinkCodeIsClaimedByOneReceivingChannel(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, nil)
	now := e.clock.now()
	code := func(h string, tries int) *Link {
		return &Link{CodeHash: hashCode(h), CodeExpires: now.Add(time.Minute), Tries: tries}
	}
	storeChannels(t, e,
		ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost},
		ChannelRecord{ID: "nolink", Type: ChannelTelegram},
		ChannelRecord{ID: "quiet", Type: ChannelTelegram, SendOnly: true, Link: code("GOOD", 0)},
		ChannelRecord{ID: "expired", Type: ChannelTelegram, Link: &Link{CodeHash: hashCode("GOOD"), CodeExpires: now}},
		ChannelRecord{ID: "last", Type: ChannelTelegram, Link: code("GOOD", maxCodeTries-1)})
	raw := func() string { return string(storeData(t, e)[clusterKey(primaryID, keyChannels)]) }
	before := raw()
	ok, err := e.s.useCode(ctx, primaryID, "BAD", tgChat{ID: -7}, "u", false)
	if ok || err != nil || raw() != before {
		t.Fatal("an uncounted wrong code must change nothing: ", ok, err)
	}
	// One more wrong try locks the code.
	if ok, err := e.s.useCode(ctx, primaryID, "BAD", tgChat{ID: -7}, "u", true); ok || err != nil {
		t.Fatal(ok, err)
	}
	if l := storedChannels(t, e)[4].Link; l.CodeHash != "" {
		t.Fatalf("not locked: %+v", l)
	}
	storeChannels(t, e, ChannelRecord{ID: "c", Type: ChannelTelegram, Link: code("GOOD", 0)})
	if ok, err := e.s.useCode(ctx, primaryID, "GOOD", tgChat{ID: -7, Title: "Ops"}, "u", true); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if l := storedChannels(t, e)[0].Link; l.ChatID != -7 || l.Title != "Ops" || l.LinkedBy != "u" || l.CodeHash != "" {
		t.Fatalf("%+v", l)
	}

	// Legacy records: an uncounted wrong code changes nothing either.
	old := newEnv(t, nil)
	if err := mutate(ctx, old.s.o.Backend, clusterKey(primaryID, keyLink), func(l *Link) error { *l = *code("GOOD", 0); return nil }); err != nil {
		t.Fatal(err)
	}
	before = string(storeData(t, old)[clusterKey(primaryID, keyLink)])
	if ok, err := old.s.useCode(ctx, primaryID, "BAD", tgChat{ID: -7}, "u", false); ok || err != nil || string(storeData(t, old)[clusterKey(primaryID, keyLink)]) != before {
		t.Fatal(ok, err)
	}
}

func TestDeploymentGroupIgnoresLinkCodes(t *testing.T) {
	e, _ := fileEnv(t, map[string]any{"chatId": -100}, nil, false, nil)
	storeChannels(t, e, ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Link: &Link{CodeHash: hashCode("GOOD"), CodeExpires: e.clock.now().Add(time.Minute)}})
	if ok, err := e.s.useCode(t.Context(), primaryID, "GOOD", tgChat{ID: -7}, "u", true); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestForgettingAGroupKeepsMutedAlertsOnly(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, nil)
	e.linkGroup(t)
	muted := &Open{Kind: KindCrashLoop, Namespace: "web", Name: "api", Sent: e.clock.now(), Channels: map[string]*openChannel{"c": {}}}
	other := &Open{Kind: KindCrashLoop, Namespace: "web", Name: "gone", Channels: map[string]*openChannel{"c": {}}}
	mkey := Finding{Kind: muted.Kind, Namespace: muted.Namespace, Name: muted.Name}.key()
	okey := Finding{Kind: other.Kind, Namespace: other.Namespace, Name: other.Name}.key()
	if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Open = map[string]*Open{mkey: muted, okey: other}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.MuteOpen(ctx, primaryID, AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "api"}, "1h", "root"); err != nil {
		t.Fatal(err)
	}
	e.s.forget(ctx, primaryID)
	rt, err := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if err != nil {
		t.Fatal(err)
	}
	if o := rt.Open[mkey]; len(rt.Open) != 1 || o == nil || !o.Sent.IsZero() || o.Channels != nil {
		t.Fatalf("%+v", rt.Open)
	}

	// Store trouble is logged.
	fs := &faultStore{failLoad: 1}
	e.s.o.Backend = fs
	e.s.forget(ctx, primaryID)
	if !strings.Contains(e.logs.String(), "cannot move the mutes") {
		t.Fatal(e.logs.String())
	}
}

func TestForgettingOneChannelDropsItsAlertsOnly(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, nil)
	if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Open = map[string]*Open{"k": {Channels: map[string]*openChannel{"a": {}, "b": {}}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.s.forgetChannel(ctx, primaryID, ChannelTelegram, "a", true, true)
	rt, err := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if err != nil || len(rt.Open["k"].Channels) != 1 || rt.Open["k"].Channels["b"] == nil {
		t.Fatal(rt.Open["k"], err)
	}
}

func TestUnlinkKeepsTheDeploymentGroup(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, nil)
	storeChannels(t, e, ChannelRecord{ID: "x", Type: ChannelTelegram, Name: "x"})
	raw := string(storeData(t, e)[clusterKey(primaryID, keyChannels)])
	if err := e.s.Unlink(ctx, primaryID); err != nil || string(storeData(t, e)[clusterKey(primaryID, keyChannels)]) != raw {
		t.Fatal("nothing linked: ", err)
	}
	f, _ := fileEnv(t, map[string]any{"chatId": -100}, nil, false, nil)
	if err := f.s.Unlink(ctx, primaryID); !errors.Is(err, ErrConfigFromFile) {
		t.Fatal(err)
	}
}

func TestTestMessageReportsAChannelThatCannotSend(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, func(o *Options) { o.TokenKey, o.TokenFile = mmTestKey(), "" })
	sealed := func(id, tok string) *tokenRecord {
		b, err := store.Seal(e.s.o.TokenKey, tokenAADForChannel(primaryID, id), []byte(tok))
		if err != nil {
			t.Fatal(err)
		}
		return &tokenRecord{V: tokenVersion, Sealed: b}
	}
	mmSealed, err := store.Seal(e.s.o.TokenKey, mmTokenAADForChannel(primaryID, ChannelMattermost), []byte(testMMToken))
	if err != nil {
		t.Fatal(err)
	}
	for name, recs := range map[string][]ChannelRecord{
		"unreadable token": {
			{ID: "a", Type: ChannelTelegram, Enabled: true, Token: &tokenRecord{Sealed: []byte("x")}, Link: &Link{ChatID: -1}},
			{ID: "b", Type: ChannelTelegram, Enabled: true, Token: &tokenRecord{Sealed: []byte("x")}, Link: &Link{ChatID: -1}},
		},
		"malformed token": {
			{ID: "a", Type: ChannelTelegram, Enabled: true, Token: sealed("a", "nonsense"), Link: &Link{ChatID: -1}},
			{ID: "b", Type: ChannelTelegram, Enabled: true, Token: sealed("b", "nonsense"), Link: &Link{ChatID: -1}},
		},
		"refused chat server": {
			{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true, MM: &mmConfig{APIURL: "http://chat.example.com", ChannelID: testMMChanID}, MMToken: &tokenRecord{Sealed: mmSealed}},
			{ID: "m2", Type: ChannelMattermost, Enabled: true, MM: &mmConfig{APIURL: "http://chat.example.com", ChannelID: testMMChanID}, MMToken: &tokenRecord{Sealed: mmSealed}},
		},
	} {
		storeChannels(t, e, recs...)
		err := e.s.SendTest(ctx, primaryID)
		if err == nil || errors.Is(err, ErrNotLinked) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := len(e.tg.messages()); n != 0 {
		t.Fatal("sent ", n)
	}
}

func TestDeliveryLogKeepsMuteTargetsWithinABudget(t *testing.T) {
	e := newEnv(t, nil)
	rt := &runtime{}
	keys := slices.Repeat([]string{"k"}, maxOpen)
	for range 3 {
		e.s.logDelivery(rt, Delivery{MuteKeys: keys, TelegramChat: "-1", TelegramMessage: "5"})
	}
	if d := rt.Deliveries; d[0].MuteKeys != nil || d[0].TelegramChat != "" || d[0].TelegramMessage != "" || len(d[1].MuteKeys) != maxOpen || len(d[2].MuteKeys) != maxOpen {
		t.Fatalf("%d %d %d", len(d[0].MuteKeys), len(d[1].MuteKeys), len(d[2].MuteKeys))
	}
}

func TestForgettingAChannelRemovesItFromTheNotificationLog(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, nil)
	now := e.clock.now()
	l, err := am.LoadLog(nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range []string{"a", "b"} {
		if err := l.Set("g", am.Receiver("k9w", ch), 1, am.Told{}, now); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := l.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	key := clusterKey(primaryID, keyNflog)
	if err := e.s.mutateAM(ctx, key, func([]byte) ([]byte, error) { return raw, nil }); err != nil {
		t.Fatal(err)
	}
	e.s.forgetChannel(ctx, primaryID, ChannelTelegram, "a", true, true)
	left, err := am.LoadLog(storeData(t, e)[key], time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, a := left.Get("g", am.Receiver("k9w", "a"), 1)
	_, b := left.Get("g", am.Receiver("k9w", "b"), 1)
	if a || !b {
		t.Fatal("kept a: ", a, ", kept b: ", b)
	}
}

// With the group from the deployment, an unnamed code goes to the chat bot
// only; with its channel also from there, none can be made.
func TestUnnamedLinkCodeBesideDeploymentChannels(t *testing.T) {
	ctx := t.Context()
	e, fm := fileEnv(t, map[string]any{"chatId": -100}, nil, true, nil)
	storeChannels(t, e,
		ChannelRecord{ID: ChannelTelegram, Type: ChannelTelegram, Name: "T", Enabled: true},
		ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost, Name: "M", Enabled: true, MM: &mmConfig{APIURL: fm.URL}})
	code, _, err := e.s.LinkCode(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if got := storedChannels(t, e); got[0].Link != nil || got[1].CodeHash != hashCode(code) {
		t.Fatalf("%+v", got)
	}
	f, fm2 := fileEnv(t, nil, map[string]any{"apiUrl": "fake", "channelId": testMMChanID}, true, nil)
	storeChannels(t, f, ChannelRecord{ID: ChannelMattermost, Type: ChannelMattermost, Name: "M", Enabled: true, MM: &mmConfig{APIURL: fm2.URL}})
	if _, _, err := f.s.LinkCode(ctx, primaryID); !errors.Is(err, ErrConfigFromFile) {
		t.Fatal(err)
	}
}
