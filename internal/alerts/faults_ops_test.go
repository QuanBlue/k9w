package alerts

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/prometheus/alertmanager/api/v2/models"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/store"
)

func faultFixture(t *testing.T) (*env, *fakeMM, *faultStore, map[string][]byte) {
	t.Helper()
	ctx := t.Context()
	fs := &faultStore{}
	e, fm, _ := newMMEnv(t, func(o *Options) { o.Backend, o.TokenFile = fs, "" })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(e.s.SetToken(ctx, primaryID, testToken, "root"))
	e.linkGroup(t)
	must(e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"))
	chat := "-100666"
	must(e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: []ChannelInput{
		{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true},
		{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID},
		{ID: "second", Name: "Second", Type: ChannelTelegram, Enabled: true, Token: testToken2, ChatID: &chat},
	}}, "root"))
	_, err := e.s.PutSettings(ctx, primaryID, DefaultSettings())
	must(err)
	must(mutate(ctx, fs, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		now := e.clock.now()
		rt.Open = map[string]*Open{}
		f := Finding{Kind: KindCrashLoop, Namespace: "web", Name: "api"}
		rt.Open[f.key()] = &Open{Kind: f.Kind, Namespace: f.Namespace, Name: f.Name, FirstSeen: now.Add(-time.Minute), LastSeen: now}
		rt.Deliveries = []Delivery{{ID: "d1", At: now, ChannelID: ChannelTelegram, ChannelType: ChannelTelegram, Kind: KindCrashLoop, State: "firing", Result: "sent", MuteKeys: []string{f.key()}}}
		return nil
	}))
	must(e.s.MuteOpen(ctx, primaryID, AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "api"}, "1h", "root"))
	code, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	must(err)
	_, _, err = e.s.ClaimMMPairCode(ctx, code, testMMUserID, "alice_mm", tokenHash(testMMToken))
	must(err)
	_, err = e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", testMMUserID)
	must(err)
	code, _, err = e.s.StartPairing(ctx, "alice", "uid-alice")
	must(err)
	_, _, err = e.s.ClaimPairCodeWithBot(ctx, code, 700, "alice_tg", "Alice", tokenHash(testToken))
	must(err)
	_, err = e.s.ConfirmPairing(ctx, "alice", "uid-alice", 700)
	must(err)
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return e, fm, fs, fs.data
}

func newSilence(now time.Time) *models.PostableSilence {
	start, end := strfmt.DateTime(now), strfmt.DateTime(now.Add(time.Hour))
	name, value, no, comment, by := "alertname", "x", false, "test", "root"
	return &models.PostableSilence{Silence: models.Silence{
		Matchers: models.Matchers{{Name: &name, Value: &value, IsRegex: &no}},
		StartsAt: &start, EndsAt: &end, Comment: &comment, CreatedBy: &by,
	}}
}

func TestStoreFaults(t *testing.T) {
	e, fm, fs, seed := faultFixture(t)
	sweepFaults(t, e, fs, seed, storeOps(e, fm), true)
}

// The same operations on the single-channel keys of before channel lists,
// which every write must migrate or keep.
func TestStoreFaultsLegacyKeys(t *testing.T) {
	e, fm, fs, seed := faultFixture(t)
	legacy := maps.Clone(seed)
	delete(legacy, clusterKey(primaryID, keyChannels))
	seal := func(suffix, token string, aad []byte, v int) {
		sealed, err := store.Seal(e.s.o.TokenKey, aad, []byte(token))
		if err != nil {
			t.Fatal(err)
		}
		if err := setStoredJSON(legacy, clusterKey(primaryID, suffix), tokenRecord{V: v, Sealed: sealed}); err != nil {
			t.Fatal(err)
		}
	}
	seal(keyToken, testToken, tokenAAD(primaryID), tokenVersion)
	seal(keyMMToken, testMMToken, mmTokenAAD(primaryID), mmTokenVersion)
	for suffix, v := range map[string]any{
		keyLink: Link{ChatID: groupID, Title: "Ops team", LinkedAt: e.clock.now()},
		keyMM:   mmConfig{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, LinkedAt: e.clock.now()},
	} {
		if err := setStoredJSON(legacy, clusterKey(primaryID, suffix), v); err != nil {
			t.Fatal(err)
		}
	}
	// The legacy state has no second channel: those operations refuse it.
	sweepFaults(t, e, fs, legacy, storeOps(e, fm), false)
}

func storeOps(e *env, fm *fakeMM) []faultOp {
	chat := "-100777"
	mm := MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}
	obj := AlertObject{Kind: KindCrashLoop, Namespace: "web", Name: "api"}
	channels := ChannelsInput{Channels: []ChannelInput{
		{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true},
		{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, ChannelID: testMMChanID},
		{ID: "second", Type: ChannelTelegram, Enabled: true, ChatID: &chat},
		{Type: ChannelTelegram, Enabled: true, Token: testToken},
	}}
	e2 := func(_ any, err error) error { return err }
	return []faultOp{
		{"SetChannels", func(c context.Context, s *Service) error { return s.SetChannels(c, primaryID, channels, "root") }},
		{"UnlinkChannelTG", func(c context.Context, s *Service) error {
			return s.UnlinkChannel(c, primaryID, ChannelTelegram, "second")
		}},
		{"UnlinkChannelMM", func(c context.Context, s *Service) error {
			return s.UnlinkChannel(c, primaryID, ChannelMattermost, ChannelMattermost)
		}},
		{"LinkCodeForChannel", func(c context.Context, s *Service) error {
			_, _, err := s.LinkCodeForChannel(c, primaryID, ChannelTelegram, "second")
			return err
		}},
		{"LinkCodeTG", func(c context.Context, s *Service) error {
			_, _, err := s.LinkCodeFor(c, primaryID, ChannelTelegram)
			return err
		}},
		{"LinkCodeMM", func(c context.Context, s *Service) error {
			_, _, err := s.LinkCodeFor(c, primaryID, ChannelMattermost)
			return err
		}},
		{"LinkCodeAny", func(c context.Context, s *Service) error { _, _, err := s.LinkCode(c, primaryID); return err }},
		{"TestChannelToken", func(c context.Context, s *Service) error {
			return e2(s.TestClusterChannelToken(c, primaryID, "second"))
		}},
		{"TestClusterToken", func(c context.Context, s *Service) error { return e2(s.TestClusterToken(c, primaryID)) }},
		{"TestMMFor", func(c context.Context, s *Service) error {
			return e2(s.TestMattermostFor(c, primaryID, ChannelMattermost, MMConfigInput{}))
		}},
		{"TestMM", func(c context.Context, s *Service) error { return e2(s.TestMattermost(c, primaryID, MMConfigInput{})) }},
		{"ExpireExisting", func(c context.Context, s *Service) error {
			list, err := s.Silences(c, primaryID)
			if err != nil || len(list) == 0 {
				return err
			}
			if _, err := s.Silence(c, primaryID, *list[0].ID); err != nil {
				return err
			}
			return s.ExpireSilence(c, primaryID, *list[0].ID)
		}},
		{"ClearShadowedTG", func(c context.Context, s *Service) error {
			return s.ClearShadowedChannelFields(c, primaryID, ChannelTelegram)
		}},
		{"SetMM", func(c context.Context, s *Service) error { return s.SetMattermost(c, primaryID, mm, "root") }},
		{"UnlinkMM", func(c context.Context, s *Service) error { return s.UnlinkMattermost(c, primaryID) }},
		{"ClearMM", func(c context.Context, s *Service) error { return s.ClearMattermost(c, primaryID) }},
		{"MMBotNames", func(c context.Context, s *Service) error { s.MMBotNames(c); return nil }},
		{"BotNames", func(c context.Context, s *Service) error { s.BotNames(c); return nil }},
		{"SetToken", func(c context.Context, s *Service) error { return s.SetToken(c, primaryID, testToken2, "root") }},
		{"ClearToken", func(c context.Context, s *Service) error { return s.ClearToken(c, primaryID) }},
		{"SetEnabled", func(c context.Context, s *Service) error { return s.SetEnabled(c, primaryID, false, "root") }},
		{"Enabled", func(c context.Context, s *Service) error { return e2(s.Enabled(c, primaryID)) }},
		{"Settings", func(c context.Context, s *Service) error { return e2(s.Settings(c, primaryID)) }},
		{"View", func(c context.Context, s *Service) error { return e2(s.View(c, primaryID)) }},
		{"List", func(c context.Context, s *Service) error { return e2(s.List(c, []ClusterInfo{{ID: primaryID}})) }},
		{"PutSettings", func(c context.Context, s *Service) error { return e2(s.PutSettings(c, primaryID, DefaultSettings())) }},
		{"PutSettingsKeep", func(c context.Context, s *Service) error {
			return e2(s.PutSettingsKeepDelivery(c, primaryID, DefaultSettings()))
		}},
		{"Unlink", func(c context.Context, s *Service) error { return s.Unlink(c, primaryID) }},
		{"SendTest", func(c context.Context, s *Service) error { return s.SendTest(c, primaryID) }},
		{"SendTestChannel", func(c context.Context, s *Service) error { return s.SendTestChannel(c, primaryID, "second") }},
		{"Migrate", func(c context.Context, s *Service) error { return e2(s.Migrate(c)) }},
		{"TelegramChats", func(c context.Context, s *Service) error { return e2(s.TelegramChats(c, primaryID, "second")) }},
		{"TelegramChatsFor", func(c context.Context, s *Service) error {
			return e2(s.TelegramChatsFor(c, primaryID, ChannelTelegram, groupID))
		}},
		{"MuteOpen", func(c context.Context, s *Service) error { return s.MuteOpen(c, primaryID, obj, "1h", "root") }},
		{"Unmute", func(c context.Context, s *Service) error { return s.Unmute(c, primaryID, obj) }},
		{"Mutes", func(c context.Context, s *Service) error { return e2(s.Mutes(c, primaryID)) }},
		{"AMConfig", func(c context.Context, s *Service) error { return e2(s.AMConfig(c, primaryID)) }},
		{"PutAMConfig", func(c context.Context, s *Service) error {
			return e2(s.PutAMConfig(c, primaryID, "route:\n  receiver: k9w\nreceivers:\n  - name: k9w\n", nil, "root", nil))
		}},
		{"DeleteAMConfig", func(c context.Context, s *Service) error { return s.DeleteAMConfig(c, primaryID) }},
		{"TestRoute", func(c context.Context, s *Service) error {
			return e2(s.TestRoute(c, primaryID, map[string]string{"alertname": "x"}))
		}},
		{"History", func(c context.Context, s *Service) error {
			_, _, err := s.History(c, primaryID, HistoryQuery{})
			return err
		}},
		{"Status", func(c context.Context, s *Service) error { return e2(s.Status(c, primaryID)) }},
		{"Receivers", func(c context.Context, s *Service) error { return e2(s.Receivers(c, primaryID)) }},
		{"Alerts", func(c context.Context, s *Service) error {
			return e2(s.Alerts(c, primaryID, am.AlertFilter{Active: true}))
		}},
		{"Groups", func(c context.Context, s *Service) error {
			return e2(s.Groups(c, primaryID, am.AlertFilter{Active: true}))
		}},
		{"Silences", func(c context.Context, s *Service) error { return e2(s.Silences(c, primaryID)) }},
		{"Silence", func(c context.Context, s *Service) error { return e2(s.Silence(c, primaryID, "none")) }},
		{"PutSilence", func(c context.Context, s *Service) error {
			return e2(s.PutSilence(c, primaryID, newSilence(e.clock.now()), "root"))
		}},
		{"ExpireSilence", func(c context.Context, s *Service) error { return s.ExpireSilence(c, primaryID, "none") }},
		{"Check", func(c context.Context, s *Service) error {
			s.check(c, primaryID, DefaultSettings())
			return nil
		}},
		{"Flush", func(c context.Context, s *Service) error {
			s.flush(c, primaryID, DefaultSettings(), 0)
			return nil
		}},
		{"ClusterEngineSilences", func(c context.Context, s *Service) error {
			s.mutesAt(c, primaryID, DefaultSettings())
			return nil
		}},
		{"StartPairing", func(c context.Context, s *Service) error {
			_, _, err := s.StartPairing(c, "bob", "uid-bob")
			return err
		}},
		{"GetPairingStatus", func(c context.Context, s *Service) error { return e2(s.GetPairingStatus(c, "alice", "uid-alice")) }},
		{"UnpairMM", func(c context.Context, s *Service) error { _, _, err := s.UnpairMattermost(c, "alice"); return err }},
		{"UnpairTG", func(c context.Context, s *Service) error { _, _, err := s.UnpairTelegram(c, "alice"); return err }},
		{"SetSecurityNotices", func(c context.Context, s *Service) error {
			_, _, err := s.SetSecurityNotices(c, "alice", "uid-alice", false)
			return err
		}},
		{"SendTestNotice", func(c context.Context, s *Service) error { return e2(s.SendTestNotice(c, "alice", "uid-alice")) }},
		{"OpenMMWindow", func(c context.Context, s *Service) error {
			return e2(s.OpenMMAuthWindow(c, AuthWindow{Username: "alice", MMUserID: testMMUserID}))
		}},
		{"GetMMWindow", func(c context.Context, s *Service) error { _, _, err := s.GetMMAuthWindow(c, "alice"); return err }},
		{"SetMMConv", func(c context.Context, s *Service) error {
			return s.SetMMPrivateConv(c, testMMUserID, "h", primaryID, "conv")
		}},
		{"GetMMConv", func(c context.Context, s *Service) error {
			_, _, err := s.GetMMPrivateConv(c, testMMUserID, "h")
			return err
		}},
		{"ClearMMConv", func(c context.Context, s *Service) error { return s.ClearMMPrivateConv(c, testMMUserID, "h") }},
	}
}
