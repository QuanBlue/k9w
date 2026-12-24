package alerts

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

func TestChannelsAutoMigrationLegacySingleAndBoth(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)

	// 1. Legacy single Telegram + Mattermost stored under old keys (no cluster.<id>.channels key),
	// with Settings.Delivery = "both". Must auto-load as 2 channels without manual migration.
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
	})
	if err := e.s.SetToken(ctx, primaryID, testToken, "admin"); err != nil {
		t.Fatalf("SetToken: %v", err)
	}
	e.linkClusterGroup(t, primaryID, groupID, "Legacy Ops TG")
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{
		APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken, ChannelID: testMMChanID,
	}, "admin"); err != nil {
		t.Fatalf("SetMattermost: %v", err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelBoth
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatalf("PutSettings: %v", err)
	}
	// Remove keyChannels so we exercise on-read migration from legacy keys directly.
	snap, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	delete(snap.Data, clusterKey(primaryID, keyChannels))
	if err := e.s.o.Backend.Save(ctx, snap, snap.Data); err != nil {
		t.Fatal(err)
	}

	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if len(v.Channels) != 2 {
		t.Fatalf("expected 2 migrated channels, got %d: %+v", len(v.Channels), v.Channels)
	}
	if v.Channels[0].Type != ChannelTelegram || !v.Channels[0].Enabled || !v.Channels[0].TokenSet || !v.Channels[0].Linked || v.Channels[0].ChatTitle != "Legacy Ops TG" {
		t.Fatalf("unexpected migrated TG channel: %+v", v.Channels[0])
	}
	if v.Channels[1].Type != ChannelMattermost || !v.Channels[1].Enabled || !v.Channels[1].Configured || v.Channels[1].ChannelID != testMMChanID {
		t.Fatalf("unexpected migrated MM channel: %+v", v.Channels[1])
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), testToken) || strings.Contains(string(raw), testMMToken) {
		t.Fatalf("plaintext secret leaked in View JSON: %s", raw)
	}

	// 2. Legacy cluster with Delivery="telegram" and both configured disables MM channel on migration.
	st.Delivery = ChannelTelegram
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatalf("PutSettings: %v", err)
	}
	snap2, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	delete(snap2.Data, clusterKey(primaryID, keyChannels))
	if err := e.s.o.Backend.Save(ctx, snap2, snap2.Data); err != nil {
		t.Fatal(err)
	}
	v2, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatalf("View telegram-only delivery: %v", err)
	}
	if len(v2.Channels) != 2 || !v2.Channels[0].Enabled || v2.Channels[1].Enabled {
		t.Fatalf("expected TG enabled and MM disabled for delivery=telegram: %+v", v2.Channels)
	}
}

func TestSetChannelsMultiTelegramAndMattermost(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, DisplayName: "Primary", Primary: true}}
		}
	})

	in := ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-oncall", Name: "On-Call TG", Type: ChannelTelegram, Enabled: true, Token: testToken},
			{ID: "tg-sec", Name: "Security TG", Type: ChannelTelegram, Enabled: true, Token: testToken2},
			{ID: "mm-ops", Name: "Ops MM", Type: ChannelMattermost, Enabled: false, APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken, ChannelID: testMMChanID},
		},
	}
	if err := e.s.SetChannels(ctx, primaryID, in, "admin"); err != nil {
		t.Fatalf("SetChannels: %v", err)
	}

	// Link both Telegram channels independently.
	code1, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-oncall")
	if err != nil {
		t.Fatalf("LinkCode tg-oncall: %v", err)
	}
	chID1, _, _, _, ok1, err := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), code1, tgChat{ID: groupID, Type: "supergroup", Title: "OnCall"}, "1", true)
	if err != nil || !ok1 || chID1 != "tg-oncall" {
		t.Fatalf("claimTGLinkCode tg-oncall: chID=%q ok=%v err=%v", chID1, ok1, err)
	}

	code2, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-sec")
	if err != nil {
		t.Fatalf("LinkCode tg-sec: %v", err)
	}
	chID2, _, _, _, ok2, err := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken2), code2, tgChat{ID: groupID2, Type: "supergroup", Title: "Security"}, "2", true)
	if err != nil || !ok2 || chID2 != "tg-sec" {
		t.Fatalf("claimTGLinkCode tg-sec: chID=%q ok=%v err=%v", chID2, ok2, err)
	}

	// Updating without resending tokens must preserve existing sealed tokens & links.
	inUpdate := ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-oncall", Name: "On-Call TG Renamed", Type: ChannelTelegram, Enabled: true},
			{ID: "tg-sec", Name: "Security TG", Type: ChannelTelegram, Enabled: true},
			{ID: "mm-ops", Name: "Ops MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID},
		},
	}
	if err := e.s.SetChannels(ctx, primaryID, inUpdate, "admin"); err != nil {
		t.Fatalf("SetChannels update: %v", err)
	}

	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if len(v.Channels) != 3 {
		t.Fatalf("expected 3 channels, got %d", len(v.Channels))
	}
	if v.Channels[0].Name != "On-Call TG Renamed" || !v.Channels[0].TokenSet || !v.Channels[0].Linked || v.Channels[0].ChatTitle != "OnCall" {
		t.Fatalf("tg-oncall lost token/link on update: %+v", v.Channels[0])
	}
	if !v.Channels[1].TokenSet || !v.Channels[1].Linked || v.Channels[1].ChatTitle != "Security" {
		t.Fatalf("tg-sec lost token/link on update: %+v", v.Channels[1])
	}
	if !v.Channels[2].Configured || !v.Channels[2].Enabled || v.Channels[2].ChannelID != testMMChanID {
		t.Fatalf("mm-ops state unexpected: %+v", v.Channels[2])
	}

	// Secrets stay write-only in View & List.
	list, err := e.s.List(ctx, []ClusterInfo{{ID: primaryID, DisplayName: "Primary", Primary: true}})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	rawView, _ := json.Marshal(v)
	rawList, _ := json.Marshal(list)
	for _, secret := range []string{testToken, testToken2, testMMToken} {
		if strings.Contains(string(rawView), secret) || strings.Contains(string(rawList), secret) {
			t.Fatalf("secret %q leaked in View or List", secret)
		}
	}

	// Unlinking one channel keeps the other linked.
	if err := e.s.UnlinkChannel(ctx, primaryID, ChannelTelegram, "tg-sec"); err != nil {
		t.Fatalf("UnlinkChannel: %v", err)
	}
	vAfterUnlink, _ := e.s.View(ctx, primaryID)
	if !vAfterUnlink.Channels[0].Linked || vAfterUnlink.Channels[1].Linked {
		t.Fatalf("expected tg-oncall linked and tg-sec unlinked: %+v", vAfterUnlink.Channels)
	}

	// Invalid type rejected.
	err = e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{{ID: "bad", Type: "both", Enabled: true}},
	}, "admin")
	if err == nil {
		t.Fatal("expected error for unsupported channel type")
	}

	// Removing all channels leaves empty list and resets top-level compatibility flags.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{Channels: nil}, "admin"); err != nil {
		t.Fatalf("SetChannels empty: %v", err)
	}
	vEmpty, _ := e.s.View(ctx, primaryID)
	if len(vEmpty.Channels) != 0 || vEmpty.TokenSet || vEmpty.Mattermost.Configured {
		t.Fatalf("expected empty channels and false compat flags: %+v", vEmpty)
	}
}

func TestMultiChannelFanOutAndFailureIsolation(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	cs := fake.NewClientset(crashPod("prod", "api-1"))
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.Window = time.Minute
		o.Client = func(cluster string) (kubernetes.Interface, error) { return cs, nil }
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, DisplayName: "Primary", Primary: true}}
		}
	})

	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-1", Name: "Primary Ops", Type: ChannelTelegram, Enabled: true, Token: testToken},
			{ID: "tg-2", Name: "Secondary Ops", Type: ChannelTelegram, Enabled: true, Token: testToken2},
			{ID: "tg-off", Name: "Muted TG", Type: ChannelTelegram, Enabled: false, Token: testToken},
			{ID: "mm-1", Name: "MM Ops", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken, ChannelID: testMMChanID},
		},
	}, "admin"); err != nil {
		t.Fatalf("SetChannels: %v", err)
	}

	// Link all 3 TG channels.
	for _, item := range []struct {
		id    string
		tok   string
		chat  int64
		title string
	}{
		{"tg-1", testToken, groupID, "Primary"},
		{"tg-2", testToken2, groupID2, "Secondary"},
		{"tg-off", testToken, -100777, "Muted"},
	} {
		code, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, item.id)
		if err != nil {
			t.Fatalf("LinkCode %s: %v", item.id, err)
		}
		_, _, _, _, ok, err := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(item.tok), code, tgChat{ID: item.chat, Type: "supergroup", Title: item.title}, "1", true)
		if err != nil || !ok {
			t.Fatalf("claimTGLinkCode %s: ok=%v err=%v", item.id, ok, err)
		}
	}

	// Make MM fail while TG succeeds -> tg-1 and tg-2 must still receive test alerts.
	failMM := true
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		if failMM && r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts" {
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		return false
	}
	fm.mu.Unlock()

	err := e.s.SendTestChannel(ctx, primaryID, "")
	if err == nil {
		t.Fatal("expected error when MM fails in multi-channel SendTestChannel")
	}
	sent := e.tg.messages()
	var toG1, toG2, toGOff int
	for _, m := range sent {
		switch m.Chat {
		case groupID:
			toG1++
		case groupID2:
			toG2++
		case -100777:
			toGOff++
		}
	}
	if toG1 != 1 || toG2 != 1 || toGOff != 0 {
		t.Fatalf("expected 1 test msg each to tg-1 and tg-2 and 0 to disabled tg-off, got tg-1=%d tg-2=%d tg-off=%d", toG1, toG2, toGOff)
	}

	// Delivery log must have per-channel records: 2 sent (TG) + 1 failed (MM).
	v, _ := e.s.View(ctx, primaryID)
	if len(v.Deliveries) != 3 {
		t.Fatalf("expected 3 delivery log entries, got %d: %+v", len(v.Deliveries), v.Deliveries)
	}
	var sentCount, failedCount int
	seenChans := map[string]bool{}
	for _, d := range v.Deliveries {
		seenChans[d.ChannelID] = true
		if d.Result == "sent" {
			sentCount++
		} else if d.Result == "failed" {
			failedCount++
		}
	}
	if sentCount != 2 || failedCount != 1 || !seenChans["tg-1"] || !seenChans["tg-2"] || !seenChans["mm-1"] {
		t.Fatalf("unexpected per-channel deliveries: %+v", v.Deliveries)
	}

	// Fix MM, run check + advance past Window + flush -> firing alert goes to tg-1, tg-2, AND mm-1 (skipping tg-off).
	fm.mu.Lock()
	failMM = false
	fm.mu.Unlock()
	st := DefaultSettings()
	e.s.check(ctx, primaryID, st)
	e.clock.add(2 * time.Minute)
	e.s.flush(ctx, primaryID, st, 0)

	if posts := fm.allPosts(); len(posts) != 1 || !strings.Contains(posts[0].Message, "api-1") {
		t.Fatalf("expected 1 MM firing post for api-1, got %+v", posts)
	}
	sentAfter := e.tg.messages()
	toG1, toG2, toGOff = 0, 0, 0
	for _, m := range sentAfter {
		switch m.Chat {
		case groupID:
			toG1++
		case groupID2:
			toG2++
		case -100777:
			toGOff++
		}
	}
	if toG1 != 2 || toG2 != 2 || toGOff != 0 {
		t.Fatalf("expected firing alert delivered to tg-1 and tg-2 too, got tg-1=%d tg-2=%d tg-off=%d", toG1, toG2, toGOff)
	}

	// Targeted single-channel SendTestChannel only sends to that channel.
	if err := e.s.SendTestChannel(ctx, primaryID, "mm-1"); err != nil {
		t.Fatalf("SendTestChannel mm-1: %v", err)
	}
	if len(fm.allPosts()) != 2 {
		t.Fatalf("expected second MM post from targeted test, got %d", len(fm.allPosts()))
	}
	if len(e.tg.messages()) != len(sentAfter) {
		t.Fatalf("expected no extra TG messages during targeted mm-1 test")
	}
}

func TestChannelAADSeparationPreventsCrossChannelSwap(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, store.KeySize)
	sealed, err := store.Seal(key, tokenAADForChannel(clusters.DefaultID, "tg-1"), []byte(testToken))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Open(key, tokenAADForChannel(clusters.DefaultID, "tg-2"), sealed); err == nil {
		t.Fatal("expected sealed token from tg-1 to fail authentication under tg-2 AAD")
	}
}

func TestSchemaV3LegacyKeyDeletionAndReaderGating(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
	})
	if err := e.s.SetToken(ctx, primaryID, testToken, "admin"); err != nil {
		t.Fatal(err)
	}
	e.linkClusterGroup(t, primaryID, groupID, "Legacy Ops")
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken, ChannelID: testMMChanID}, "admin"); err != nil {
		t.Fatal(err)
	}

	// SetChannels removes Mattermost and replaces Telegram token: legacy keys must be deleted and schema bumped to 3.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Name: "TG", Type: ChannelTelegram, Enabled: true, Token: testToken2},
		},
	}, "admin"); err != nil {
		t.Fatalf("SetChannels: %v", err)
	}
	snap, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(snap.Data[keySchema]) != strconv.Itoa(Schema) {
		t.Fatalf("schema = %q, want the current one", snap.Data[keySchema])
	}
	for _, suffix := range []string{keyToken, keyLink, keyMM, keyMMToken} {
		if _, exists := snap.Data[clusterKey(primaryID, suffix)]; exists {
			t.Fatalf("legacy key %s still present after SetChannels", suffix)
		}
	}
	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Mattermost.Configured || v.Mattermost.APIURL != "" {
		t.Fatalf("deleted MM resurrected in View: %+v", v.Mattermost)
	}
	if _, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{}); err == nil {
		t.Fatal("expected TestMattermost with empty body to fail after all MM channels removed")
	}

	// Inject stale legacy keys while cs.Initialized=true: legacy readers must ignore them.
	injected := map[string][]byte{
		clusterKey(primaryID, keyChannels): snap.Data[clusterKey(primaryID, keyChannels)],
		clusterKey(primaryID, keyToken):    []byte(`{"v":2,"sealed":"bogus"}`),
		clusterKey(primaryID, keyLink):     []byte(`{"chatId":-100999,"title":"Stale"}`),
		clusterKey(primaryID, keyMM):       []byte(`{"apiUrl":"https://stale.example.com","channelId":"` + testMMChanID2 + `"}`),
		clusterKey(primaryID, keyMMToken):  []byte(`{"v":1,"sealed":"bogus"}`),
	}
	if _, _, err := e.s.mmTokenFromData(injected, primaryID); !errors.Is(err, errNoMMToken) {
		t.Fatalf("mmTokenFromData read stale key: %v", err)
	}
	if cfg, _, _, _, err := e.s.mmEffectiveConfig(injected, primaryID); err != nil || cfg.APIURL != "" {
		t.Fatalf("mmEffectiveConfig read stale key: %+v err=%v", cfg, err)
	}
	if l, _, err := e.s.tgEffectiveLink(injected, primaryID); err != nil || l.ChatID != groupID {
		t.Fatalf("tgEffectiveLink read stale key: %+v err=%v", l, err)
	}
	if tok, _, err := e.s.tokenFromData(injected, primaryID); err != nil || tok != testToken2 {
		t.Fatalf("tokenFromData read stale key: tok=%q err=%v", tok, err)
	}

	// Legacy mutators after initialization must not recreate legacy keys.
	if _, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelTelegram); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetToken(ctx, primaryID, testToken, "admin"); err != nil {
		t.Fatal(err)
	}
	snap2, _ := e.s.loadSnap(ctx)
	for _, suffix := range []string{keyToken, keyLink, keyMM, keyMMToken} {
		if _, exists := snap2.Data[clusterKey(primaryID, suffix)]; exists {
			t.Fatalf("legacy key %s recreated after init", suffix)
		}
	}

	// Startup Migrate rejects newer schema with ErrNewerSchema and prunes stale legacy keys from initialized v2 stores.
	newerMem := store.NewMemoryBackend()
	newerSnap, _ := newerMem.Load(ctx)
	if err := newerMem.Save(ctx, newerSnap, map[string][]byte{keySchema: []byte(strconv.Itoa(Schema + 1))}); err != nil {
		t.Fatal(err)
	}
	newerSvc, err := New(Options{Backend: newerMem, TokenKey: mmTestKey()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newerSvc.Migrate(ctx); !errors.Is(err, store.ErrNewerSchema) {
		t.Fatalf("Migrate newer schema = %v, want ErrNewerSchema", err)
	}
	pruneMem := store.NewMemoryBackend()
	pruneInitSnap, _ := pruneMem.Load(ctx)
	if err := pruneMem.Save(ctx, pruneInitSnap, map[string][]byte{
		keySchema:                          []byte("2"),
		clusterKey(primaryID, keyChannels): snap.Data[clusterKey(primaryID, keyChannels)],
		clusterKey(primaryID, keyToken):    []byte(`{"v":2,"sealed":"stale"}`),
		clusterKey(primaryID, keyMMToken):  []byte(`{"v":1,"sealed":"stale"}`),
	}); err != nil {
		t.Fatal(err)
	}
	pruneSvc, _ := New(Options{Backend: pruneMem, TokenKey: mmTestKey()})
	migrated, err := pruneSvc.Migrate(ctx)
	if err != nil || !migrated {
		t.Fatalf("Migrate prune initialized legacy keys: migrated=%v err=%v", migrated, err)
	}
	snapPruned, _ := pruneMem.Load(ctx)
	if string(snapPruned.Data[keySchema]) != strconv.Itoa(Schema) {
		t.Fatalf("schema after prune = %q", snapPruned.Data[keySchema])
	}
	if _, ok := snapPruned.Data[clusterKey(primaryID, keyToken)]; ok {
		t.Fatal("Migrate left stale keyToken behind")
	}
}

func TestLinkCodesScopedToReceivingBotAndSingleClaim(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	fm := newFakeMM(t)
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"apiUrl": fm.URL, "wsUrl": fm.wsURL(), "channelId": testMMChanID},
			},
		},
	})
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.ConfigFile = cfgPath
	})
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-a", Name: "Bot A", Type: ChannelTelegram, Enabled: true, Token: testToken},
			{ID: "tg-b", Name: "Bot B", Type: ChannelTelegram, Enabled: true, Token: testToken2},
			{ID: ChannelMattermost, Name: "File MM", Type: ChannelMattermost, Enabled: true, Token: testMMToken},
			{ID: "mm-web", Name: "Web MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken},
			{ID: "mm-other", Name: "Other MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken2},
		},
	}, "admin"); err != nil {
		t.Fatalf("SetChannels: %v", err)
	}

	// Code generated for tg-b (testToken2) must NOT be claimable by bot A (testToken), and wrong guesses on bot A must not burn tries on tg-b.
	codeB, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, ok, err := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), codeB, tgChat{ID: -100111, Title: "Wrong Bot"}, "1", false); err != nil || ok {
		t.Fatalf("bot A claimed bot B code: ok=%v err=%v", ok, err)
	}
	for i := 0; i < maxCodeTries+2; i++ {
		_, _, _, _, _, _ = e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), "BAD-TRY", tgChat{ID: -100111, Title: "Wrong"}, "1", true)
	}
	matchedID, _, _, _, ok, err := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken2), codeB, tgChat{ID: groupID2, Title: "Bot B Group"}, "2", false)
	if err != nil || !ok || matchedID != "tg-b" {
		t.Fatalf("bot B should still claim its unburned code: id=%q ok=%v err=%v", matchedID, ok, err)
	}

	// After init, LinkCodeFor(ChannelTelegram) does not write keyLink and cannot be claimed twice via Mattermost.
	codeTGOnly, _, err := e.s.LinkCodeFor(ctx, primaryID, ChannelTelegram)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, okMM, _ := e.s.claimMMLinkCode(ctx, primaryID, tokenHash(testMMToken), codeTGOnly, testMMChanID2, "Chan2", "alice", false); okMM {
		t.Fatal("MM claimed a Telegram-only link code")
	}

	// Unscoped LinkCodeFor("") clears everywhere once claimed (cannot be claimed twice: TG then MM).
	sharedCode, _, err := e.s.LinkCodeFor(ctx, primaryID, "")
	if err != nil {
		t.Fatal(err)
	}
	if ch, _, _, _, okTG, _ := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), sharedCode, tgChat{ID: groupID, Title: "Bot A Group"}, "1", false); !okTG || ch != "tg-a" {
		t.Fatalf("TG claim of unscoped code failed: ch=%q ok=%v", ch, okTG)
	}
	if _, _, _, _, okMM, _ := e.s.claimMMLinkCode(ctx, primaryID, tokenHash(testMMToken), sharedCode, testMMChanID2, "Chan2", "alice", false); okMM {
		t.Fatal("unscoped code claimed twice across TG and MM")
	}

	// claimMMLinkCode skips file-locked primary "mattermost" and matches non-file "mm-web" for same bot token, ignoring mismatched token "mm-other".
	codeMM, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelMattermost, "mm-web")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, okWrongMM, _ := e.s.claimMMLinkCode(ctx, primaryID, tokenHash(testMMToken2), codeMM, testMMChanID2, "Chan2", "alice", false); okWrongMM {
		t.Fatal("wrong MM bot token claimed mm-web code")
	}
	mmCh, _, _, _, okMM, err := e.s.claimMMLinkCode(ctx, primaryID, tokenHash(testMMToken), codeMM, testMMChanID2, "Chan2", "alice", false)
	if err != nil || !okMM || mmCh != "mm-web" {
		t.Fatalf("claimMMLinkCode = (%q, %v, %v), want mm-web", mmCh, okMM, err)
	}
}

func TestSetChannelsIgnoresFileDeliveryDefault(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	fm := newFakeMM(t)
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"apiUrl": fm.URL, "channelId": testMMChanID, "delivery": ChannelMattermost},
			},
		},
	})
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.ConfigFile = cfgPath
	})
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-1", Name: "TG", Type: ChannelTelegram, Enabled: true, Token: testToken},
			{ID: ChannelMattermost, Name: "MM", Type: ChannelMattermost, Enabled: true, Token: testMMToken},
		},
	}, "admin"); err != nil {
		t.Fatalf("SetChannels: %v", err)
	}
	code, _, _ := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-1")
	if _, _, _, _, ok, _ := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), code, tgChat{ID: groupID, Title: "Ops"}, "1", false); !ok {
		t.Fatal("failed to link tg-1")
	}
	st, err := e.s.Settings(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Delivery != "" {
		t.Fatalf("expected empty Settings.Delivery after SetChannels, got %q", st.Delivery)
	}
	if err := e.s.SendTest(ctx, primaryID); err != nil {
		t.Fatalf("SendTest: %v", err)
	}
	if len(e.tg.messages()) != 1 || len(fm.allPosts()) != 1 {
		t.Fatalf("expected both TG and MM delivery regardless of file delivery default, got tg=%d mm=%d", len(e.tg.messages()), len(fm.allPosts()))
	}
}

func TestDisabledAndWrongBotChannelsCannotServeChat(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	aiStub := &fakeAI{}
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.AI = aiStub
		o.Auth = &fakeMMAuth{accounts: map[string]AccountInfo{"alice": {Username: "alice", ID: "u1", TOTPEnabled: true}}}
	})
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Name: "TG Off", Type: ChannelTelegram, Enabled: false},
			{ID: "tg-on", Name: "TG On", Type: ChannelTelegram, Enabled: true, Token: testToken},
			{ID: "mm-off", Name: "MM Off", Type: ChannelMattermost, Enabled: false, APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken, ChannelID: testMMChanID},
		},
	}, "admin"); err != nil {
		t.Fatal(err)
	}
	// Link disabled TG channel and enabled TG channel.
	codeOff, _, _ := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, ChannelTelegram)
	_, _, _, _, ok1, _ := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), codeOff, tgChat{ID: groupID2, Title: "Off Group"}, "1", false)
	codeOn, _, _ := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-on")
	_, _, _, _, ok2, _ := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), codeOn, tgChat{ID: groupID, Title: "On Group"}, "1", false)
	if !ok1 || !ok2 {
		t.Fatal("failed linking test channels")
	}

	// Disabled TG group must reject onMessage, MigrateToChatID, and onCallback.
	c1, _ := newClient(e.tg.URL, testToken, e.tg.Client())
	uAskOff := update(groupID2, 7, "/ask status")
	e.s.onMessage(ctx, c1, tokenHash(testToken), botSelf{id: 1, name: "k9w_test_bot"}, uAskOff.Message, []string{primaryID})
	uMigOff := update(groupID2, 7, "")
	uMigOff.Message.MigrateToChatID = -100999
	e.s.onMessage(ctx, c1, tokenHash(testToken), botSelf{id: 1, name: "k9w_test_bot"}, uMigOff.Message, []string{primaryID})
	e.s.onCallback(ctx, c1, tokenHash(testToken), botSelf{id: 1, name: "k9w_test_bot"}, &tgCallback{
		ID: "cb-off", From: tgUser{ID: 7}, Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: groupID2}}, Data: "new:" + primaryID,
	}, []string{primaryID})
	// Enabled group with WRONG bot hash must also reject onMessage & onCallback.
	e.s.onCallback(ctx, c1, tokenHash(testToken2), botSelf{id: 2, name: "other"}, &tgCallback{
		ID: "cb-wrong-bot", From: tgUser{ID: 7}, Message: &tgMessage{MessageID: 1, Chat: tgChat{ID: groupID}}, Data: "new:" + primaryID,
	}, []string{primaryID})

	if len(e.s.asks) != 0 {
		t.Fatalf("disabled channel enqueued asks: %d", len(e.s.asks))
	}
	vCheck, _ := e.s.View(ctx, primaryID)
	if vCheck.Channels[0].ChatTitle != "Off Group" {
		t.Fatalf("supergroup migration mutated disabled channel")
	}
	e.tg.mu.Lock()
	cbAnswers := append([]string(nil), e.tg.callbacks...)
	e.tg.mu.Unlock()
	if len(cbAnswers) < 2 || cbAnswers[len(cbAnswers)-1] != notLinkedText || cbAnswers[len(cbAnswers)-2] != notLinkedText {
		t.Fatalf("expected disabled/wrong-bot callbacks to reject as not linked, got %+v", cbAnswers)
	}

	// Disabled Mattermost channel must ignore onMMChannelMessage.
	mc, _ := newMMClient(fm.URL, fm.wsURL(), testMMToken, fm.Client(), nil)
	mmm := &mmMessenger{c: mc, botUserID: testMMBotID, editInterval: time.Second}
	e.s.onMMChannelMessage(ctx, mc, mmm, tokenHash(testMMToken), mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"},
		mmPost{ID: "p-off", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot status?"},
		func() string { return "alice" }, "@k9w_mm_bot status?", []string{primaryID})
	if len(e.s.asks) != 0 {
		t.Fatalf("disabled MM channel enqueued ask")
	}

	// answerOne checks Enabled & botHash on all 4 paths: disabled TG private/group, wrong-bot TG group, disabled MM private/group.
	e.s.answerOne(ctx, ask{cluster: primaryID, chat: formatTGID(groupID2), text: "q", botHash: tokenHash(testToken), user: tgUser{ID: 7}, msg: e.s.tgMessenger(c1)})
	e.s.answerOne(ctx, ask{cluster: primaryID, chat: formatTGID(groupID), text: "q", botHash: tokenHash(testToken2), user: tgUser{ID: 7}, msg: e.s.tgMessenger(c1)})
	e.s.answerOne(ctx, ask{cluster: primaryID, chat: "700", private: true, username: "alice", text: "q", botHash: tokenHash(testToken2), user: tgUser{ID: 700}, msg: e.s.tgMessenger(c1)})
	e.s.answerOne(ctx, ask{cluster: primaryID, channel: ChannelMattermost, chat: testMMChanID, text: "q", botHash: tokenHash(testMMToken), mmUserID: testMMUserID, msg: mmm})
	e.s.answerOne(ctx, ask{cluster: primaryID, channel: ChannelMattermost, chat: testMMDMChan, private: true, username: "alice", text: "q", botHash: tokenHash(testMMToken), mmUserID: testMMUserID, msg: mmm})
	aiStub.mu.Lock()
	askedCount := len(aiStub.questions)
	aiStub.mu.Unlock()
	if askedCount != 0 {
		t.Fatalf("expected 0 AI calls on disabled/wrong-bot channels, got %d", askedCount)
	}
}

func TestSetChannelsRejectsTypeChangeOnFileManagedIDs(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"mattermost": map[string]any{
			"clusters": map[string]any{primaryID: map[string]any{"apiUrl": "https://chat.example.com", "channelId": testMMChanID}},
		},
	})
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.ConfigFile = cfgPath
	})
	err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Type: ChannelMattermost, Enabled: true, APIURL: "https://chat.example.com", Token: testMMToken},
			{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true, Token: testMMToken},
		},
	}, "admin")
	if !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("type change on file TG id = %v, want ErrConfigFromFile", err)
	}
	err = e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true},
			{ID: ChannelMattermost, Type: ChannelTelegram, Enabled: true, Token: testToken},
		},
	}, "admin")
	if !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("type change on file MM id = %v, want ErrConfigFromFile", err)
	}
}

type blockingTGTransport struct {
	base    http.RoundTripper
	blockOn string
	unblock chan struct{}
	entered atomic.Bool
}

func (b *blockingTGTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if b.blockOn != "" && strings.Contains(req.URL.Path, "/bot"+b.blockOn+"/sendMessage") {
		b.entered.Store(true)
		select {
		case <-b.unblock:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	return b.base.RoundTrip(req)
}

func TestConcurrentDeliveryTimeoutAndPerChannelRetry(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	rtBlock := &blockingTGTransport{
		base:    http.DefaultTransport,
		blockOn: testToken,
		unblock: make(chan struct{}),
	}
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.SendTimeout = 400 * time.Millisecond // room for the healthy channel on a busy machine
		o.HTTPClient = &http.Client{Transport: rtBlock}
	})
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-slow", Name: "Slow TG", Type: ChannelTelegram, Enabled: true, Token: testToken},
			{ID: "mm-fast", Name: "Fast MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken, ChannelID: testMMChanID},
		},
	}, "admin"); err != nil {
		t.Fatal(err)
	}
	code, _, _ := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-slow")
	_, _, _, _, _, _ = e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), code, tgChat{ID: groupID, Title: "Slow"}, "1", false)

	// SendTestChannel fans out concurrently and bounds slow channel 0 with SendTimeout.
	start := time.Now()
	err := e.s.SendTestChannel(ctx, primaryID, "")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected error from timed-out channel")
	}
	if !rtBlock.entered.Load() {
		t.Fatal("expected blocked channel request to execute")
	}
	if len(fm.allPosts()) != 1 {
		t.Fatalf("expected fast channel to receive test post despite slow channel 0, got %d", len(fm.allPosts()))
	}
	if elapsed > 2*time.Second {
		t.Fatalf("SendTestChannel took too long (%v), expected ~400ms per-channel timeout", elapsed)
	}

	// Partial failure during flush: retry on failed channel without duplicating healthy channel, including resolved notices.
	rtBlock.blockOn = "" // unblock TG; fail MM instead so TG succeeds & MM fails
	failMM := true
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		if failMM && r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts" {
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		return false
	}
	fm.mu.Unlock()

	st := DefaultSettings()
	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Deliveries = nil
		rt.Open = map[string]*Open{"k1": {Kind: KindCrashLoop, Namespace: "web", Name: "api-1", FirstSeen: e.clock.now().Add(-time.Hour)}}
		return nil
	})

	// Flush #1: tg-slow gets firing, mm-fast fails -> mm-fast has Fails=1, no cluster-wide Sent lockout.
	e.s.flush(ctx, primaryID, st, 0)
	if len(e.tg.messages()) != 1 || len(fm.allPosts()) != 1 {
		t.Fatalf("after flush #1: tg=%d mm=%d", len(e.tg.messages()), len(fm.allPosts()))
	}

	// Recover MM and flush #2: mm-fast receives firing retry; tg-slow gets NO duplicate.
	failMM = false
	e.s.flush(ctx, primaryID, st, 0)
	if len(e.tg.messages()) != 1 || len(fm.allPosts()) != 2 {
		t.Fatalf("after flush #2 retry: tg=%d (want 1) mm=%d (want 2)", len(e.tg.messages()), len(fm.allPosts()))
	}

	// Resolve condition, break MM again for flush #3: tg-slow gets resolved, mm-fast fails -> Open stays pending.
	e.clock.add(10 * time.Minute)
	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		e.s.reconcile(rt, st, nil, nil, nil)
		return nil
	})
	failMM = true
	e.s.flush(ctx, primaryID, st, 0)
	if len(e.tg.messages()) != 2 || len(fm.allPosts()) != 2 {
		t.Fatalf("after flush #3 resolved partial fail: tg=%d (want 2) mm=%d (want 2)", len(e.tg.messages()), len(fm.allPosts()))
	}
	rtMid, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if rtMid.Open["k1"] == nil {
		t.Fatal("expected Open[k1] to remain until failed channel gets resolved alert")
	}

	// Recover MM and flush #4: mm-fast receives resolved retry, tg-slow gets NO duplicate, Open[k1] removed.
	failMM = false
	e.s.flush(ctx, primaryID, st, 0)
	if len(e.tg.messages()) != 2 || len(fm.allPosts()) != 3 {
		t.Fatalf("after flush #4 resolved retry: tg=%d (want 2) mm=%d (want 3)", len(e.tg.messages()), len(fm.allPosts()))
	}
	rtDone, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if rtDone.Open["k1"] != nil {
		t.Fatalf("expected Open[k1] deleted once all channels got resolved, still %+v", rtDone.Open["k1"])
	}

	// Retries are bounded by maxDeliveryRetries.
	failMM = true
	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Open = map[string]*Open{"k-bound": {Kind: KindCrashLoop, Namespace: "web", Name: "api-2", FirstSeen: e.clock.now().Add(-time.Hour)}}
		return nil
	})
	// The new alert joins a group that just flushed: it waits group_interval.
	e.clock.add(groupInterval)
	for i := 0; i < maxDeliveryRetries+2; i++ {
		e.s.flush(ctx, primaryID, st, 0)
	}
	rtBound, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	told, _ := storedTold(t, e.s, primaryID, rtBound.Open["k-bound"], "mm-fast")
	if got := told.Fails; got != maxDeliveryRetries {
		t.Fatalf("expected Fails capped at %d, got %d", maxDeliveryRetries, got)
	}
}

func TestUnlinkAndRelinkPreserveSiblingChannelState(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
	})
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-1", Name: "TG 1", Type: ChannelTelegram, Enabled: true, Token: testToken},
			{ID: "tg-2", Name: "TG 2", Type: ChannelTelegram, Enabled: true, Token: testToken2},
			{ID: "mm-1", Name: "MM 1", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken, ChannelID: testMMChanID},
			{ID: "mm-2", Name: "MM 2", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken2, ChannelID: testMMChanID2},
		},
	}, "admin"); err != nil {
		t.Fatal(err)
	}
	c1, _, _ := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-1")
	_, _, _, _, _, _ = e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), c1, tgChat{ID: groupID, Title: "G1"}, "1", false)
	c2, _, _ := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-2")
	_, _, _, _, _, _ = e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken2), c2, tgChat{ID: groupID2, Title: "G2"}, "1", false)

	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Open = map[string]*Open{"k1": {Kind: KindCrashLoop, Name: "p1"}}
		rt.Sent = []time.Time{e.clock.now()}
		rt.Inbox = []Event{{Kind: KindSecurity, Name: "ev1", At: e.clock.now()}}
		rt.Threads = []thread{
			{Message: 10, ChannelID: "tg-1", Conv: "conv-tg1"},
			{Message: 20, ChannelID: "tg-2", Conv: "conv-tg2"},
		}
		rt.MMThreads = []mmThread{
			{Message: "m10", ChannelID: "mm-1", Conv: "conv-mm1"},
			{Message: "m20", ChannelID: "mm-2", Conv: "conv-mm2"},
		}
		rt.MMAlerts = []mmAlertPost{
			{PostID: "a1", ChannelID: "mm-1", Kind: KindCrashLoop},
			{PostID: "a2", ChannelID: "mm-2", Kind: KindCrashLoop},
		}
		rt.ActiveChannels = map[string]activeConv{
			"tg-1": {Conv: "conv-tg1", At: e.clock.now()},
			"tg-2": {Conv: "conv-tg2", At: e.clock.now()},
			"mm-1": {Conv: "conv-mm1", At: e.clock.now()},
			"mm-2": {Conv: "conv-mm2", At: e.clock.now()},
		}
		return nil
	})

	// Unlinking tg-1 must not touch tg-2, mm-*, Open, Sent, Inbox, or AI conversations.
	if err := e.s.UnlinkChannel(ctx, primaryID, ChannelTelegram, "tg-1"); err != nil {
		t.Fatal(err)
	}
	rt1, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if e.ai.forgotten != 0 || rt1.Open["k1"] == nil || len(rt1.Sent) != 1 || len(rt1.Inbox) != 1 {
		t.Fatalf("UnlinkChannel wiped sibling cluster state: ai.forgotten=%d rt=%+v", e.ai.forgotten, rt1)
	}
	if len(rt1.Threads) != 1 || rt1.Threads[0].ChannelID != "tg-2" {
		t.Fatalf("expected only tg-2 thread left, got %+v", rt1.Threads)
	}
	if rt1.ActiveChannels["tg-2"].Conv != "conv-tg2" || rt1.ActiveChannels["tg-1"].Conv != "" {
		t.Fatalf("unexpected ActiveChannels after tg-1 unlink: %+v", rt1.ActiveChannels)
	}

	// Relinking tg-2 via /link must not wipe mm-* or AI or Open.
	cRelink, _, _ := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-2")
	uRelink := update(-100888, 1, "/link "+cRelink)
	uRelink.Message.Chat.Type = "supergroup"
	c2Client, _ := newClient(e.tg.URL, testToken2, e.tg.Client())
	e.s.onMessage(ctx, c2Client, tokenHash(testToken2), botSelf{id: 2, name: "k9w_second_bot"}, uRelink.Message, []string{primaryID})
	rt2, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if e.ai.forgotten != 0 || rt2.Open["k1"] == nil || len(rt2.MMThreads) != 2 || len(rt2.MMAlerts) != 2 {
		t.Fatalf("/link relink wiped sibling MM/cluster state: ai=%d rt=%+v", e.ai.forgotten, rt2)
	}

	// Unlinking mm-1 preserves mm-2's MMThreads & MMAlerts.
	if err := e.s.UnlinkChannel(ctx, primaryID, ChannelMattermost, "mm-1"); err != nil {
		t.Fatal(err)
	}
	rt3, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if len(rt3.MMThreads) != 1 || rt3.MMThreads[0].ChannelID != "mm-2" || len(rt3.MMAlerts) != 1 || rt3.MMAlerts[0].ChannelID != "mm-2" {
		t.Fatalf("expected mm-2 state preserved, got threads=%+v alerts=%+v", rt3.MMThreads, rt3.MMAlerts)
	}
}

func TestMMWorkersKeyedByURLAndAllChannelGens(t *testing.T) {
	ctx := t.Context()
	fm1 := newFakeMM(t)
	fm2 := newFakeMM(t)
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.Tick = 40 * time.Millisecond
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: primaryID, DisplayName: "P", Primary: true},
				{ID: "c2", DisplayName: "C2"},
				{ID: "c3", DisplayName: "C3"},
			}
		}
	})
	// Save primaryID with Gen=1, update twice so primaryID Gen > 1.
	for i := 0; i < 3; i++ {
		if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
			Channels: []ChannelInput{
				{ID: "mm-1", Type: ChannelMattermost, Enabled: true, APIURL: fm1.URL, WSURL: fm1.wsURL(), Token: testMMToken, ChannelID: testMMChanID},
			},
		}, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	// c2 uses SAME token & SAME URL with lower Gen=1; c3 uses SAME token on DIFFERENT URL fm2.
	if err := e.s.SetChannels(ctx, "c2", ChannelsInput{
		Channels: []ChannelInput{
			{ID: "mm-2", Type: ChannelMattermost, Enabled: true, APIURL: fm1.URL, WSURL: fm1.wsURL(), Token: testMMToken, ChannelID: testMMChanID2},
		},
	}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetChannels(ctx, "c3", ChannelsInput{
		Channels: []ChannelInput{
			{ID: "mm-3", Type: ChannelMattermost, Enabled: true, APIURL: fm2.URL, WSURL: fm2.wsURL(), Token: testMMToken, ChannelID: testMMChanID3},
		},
	}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetEnabled(ctx, "c2", true, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetEnabled(ctx, "c3", true, "admin"); err != nil {
		t.Fatal(err)
	}

	e.s.Start()
	defer e.s.Close()
	waitFor(t, "both fm1 and fm2 connected concurrently", func() bool {
		v1, _ := e.s.View(ctx, primaryID)
		v3, _ := e.s.View(ctx, "c3")
		return len(v1.Channels) > 0 && v1.Channels[0].State == MMStateOK &&
			len(v3.Channels) > 0 && v3.Channels[0].State == MMStateOK
	})

	// Count WebSocket hellos on fm1, then save c2 (Gen 1 -> 2, still < primaryID Gen 3). Worker must restart!
	var hellos1 atomic.Int32
	fm1.mu.Lock()
	origOnREST := fm1.onREST
	fm1.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v4/users/me" {
			hellos1.Add(1)
		}
		if origOnREST != nil {
			return origOnREST(w, r)
		}
		return false
	}
	fm1.mu.Unlock()

	if err := e.s.SetChannels(ctx, "c2", ChannelsInput{
		Channels: []ChannelInput{
			{ID: "mm-2", Type: ChannelMattermost, Enabled: true, APIURL: fm1.URL, WSURL: fm1.wsURL(), Token: testMMToken, ChannelID: testMMChanID2},
		},
	}, "admin"); err != nil {
		t.Fatal(err)
	}
	e.s.Kick()
	waitFor(t, "worker on fm1 restarted when lower-gen channel c2 changed", func() bool {
		return hellos1.Load() >= 1
	})
}

func TestQueuedQuestionDroppedWhenBotRemoved(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	aiStub := &fakeAI{}
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.AI = aiStub
	})
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-keep", Name: "Keep TG", Type: ChannelTelegram, Enabled: true, Token: testToken2},
			{ID: "mm-keep", Name: "Keep MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken2, ChannelID: testMMChanID2},
		},
	}, "admin"); err != nil {
		t.Fatal(err)
	}
	code, _, _ := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-keep")
	_, _, _, _, _, _ = e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken2), code, tgChat{ID: groupID, Title: "Keep"}, "1", false)

	staleTGClient, _ := newClient(e.tg.URL, testToken, e.tg.Client())
	staleMMClient, _ := newMMClient(fm.URL, fm.wsURL(), testMMToken, fm.Client(), nil)
	staleMMMsg := &mmMessenger{c: staleMMClient, botUserID: testMMBotID, editInterval: time.Second}

	qTG := ask{cluster: primaryID, chat: formatTGID(groupID), botHash: tokenHash(testToken), text: "hi", user: tgUser{ID: 7}, msg: e.s.tgMessenger(staleTGClient)}
	qMM := ask{cluster: primaryID, channel: ChannelMattermost, chat: testMMChanID, botHash: tokenHash(testMMToken), text: "hi", mmUserID: testMMUserID, msg: staleMMMsg}

	if m, err := e.s.resolveAskMessenger(ctx, qTG); m != nil || err == nil {
		t.Fatalf("resolveAskMessenger returned fallback for removed TG bot: m=%v err=%v", m, err)
	}
	if m, err := e.s.resolveAskMessenger(ctx, qMM); m != nil || err == nil {
		t.Fatalf("resolveAskMessenger returned fallback for removed MM bot: m=%v err=%v", m, err)
	}

	e.s.answerOne(ctx, qTG)
	e.s.answerOne(ctx, qMM)
	aiStub.mu.Lock()
	droppedAsked := len(aiStub.questions)
	aiStub.mu.Unlock()
	if droppedAsked != 0 {
		t.Fatalf("expected 0 AI questions answered for removed bots, got %d", droppedAsked)
	}
	if len(e.tg.messages()) != 0 || len(fm.allPosts()) != 0 {
		t.Fatalf("expected 0 messages sent on fallback or removed bots: tg=%d mm=%d", len(e.tg.messages()), len(fm.allPosts()))
	}
	if !strings.Contains(e.logs.String(), "dropping queued question") {
		t.Fatalf("expected drop warning in logs, got %s", e.logs.String())
	}
}

func TestMattermostWebTokenClearTokenAndPendingLinkMigration(t *testing.T) {
	ctx := t.Context()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	fm := newFakeMM(t)
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"apiUrl": fm.URL, "wsUrl": fm.wsURL()},
			},
		},
	})
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.ConfigFile = cfgPath
	})

	// 10(c): when only apiUrl comes from file (no MMTokensDir), ChannelView.Storable is true and SetChannels accepts web token.
	vBefore, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(vBefore.Channels) != 1 || !vBefore.Channels[0].Storable || vBefore.Channels[0].ConfigSource != SourceFile {
		t.Fatalf("expected file apiUrl channel to allow web token (Storable=true), got %+v", vBefore.Channels)
	}
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true, Token: testMMToken, ChannelID: testMMChanID},
		},
	}, "admin"); err != nil {
		t.Fatalf("SetChannels web token with file apiUrl: %v", err)
	}
	vAfter, _ := e.s.View(ctx, primaryID)
	if !vAfter.Channels[0].Configured || vAfter.Channels[0].Source != SourceWeb || !vAfter.Channels[0].Storable {
		t.Fatalf("unexpected channel after saving web token: %+v", vAfter.Channels[0])
	}

	// 10(d): ClearToken on a web Mattermost channel is rejected cleanly.
	err = e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true, ClearToken: true, ChannelID: testMMChanID},
		},
	}, "admin")
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("ClearToken on web Mattermost channel = %v, want ErrInvalid", err)
	}

	// 10(e): legacy Mattermost-only cluster with pending keyLink code migrates without spurious Telegram channel.
	eMig := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
	})
	if err := eMig.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken}, "admin"); err != nil {
		t.Fatal(err)
	}
	mmCode, _, err := eMig.s.LinkCodeFor(ctx, primaryID, ChannelMattermost)
	if err != nil {
		t.Fatal(err)
	}
	vMig, err := eMig.s.View(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(vMig.Channels) != 1 || vMig.Channels[0].Type != ChannelMattermost {
		t.Fatalf("expected ONLY Mattermost channel after migration, got %+v", vMig.Channels)
	}
	if ch, _, _, _, ok, err := eMig.s.claimMMLinkCode(ctx, primaryID, tokenHash(testMMToken), mmCode, testMMChanID, "Ops", "alice", false); err != nil || !ok || ch != ChannelMattermost {
		t.Fatalf("expected migrated pending code to link MM channel, ch=%q ok=%v err=%v", ch, ok, err)
	}
}

func strPtr(s string) *string { return &s }

func TestSetChannelsTelegramManualChatID(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, DisplayName: "Primary", Primary: true}}
		}
	})

	// Create two Telegram channels (distinct tokens) + one Mattermost channel.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-1", Name: "Primary TG", Type: ChannelTelegram, Enabled: true, Token: testToken},
			{ID: "tg-2", Name: "Secondary TG", Type: ChannelTelegram, Enabled: true, Token: testToken2},
			{ID: "mm-1", Name: "Ops MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), Token: testMMToken, ChannelID: testMMChanID},
		},
	}, "admin"); err != nil {
		t.Fatalf("SetChannels setup: %v", err)
	}

	// Generate pending link codes for both Telegram channels.
	code1, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-1")
	if err != nil {
		t.Fatalf("LinkCode tg-1: %v", err)
	}
	code2, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-2")
	if err != nil {
		t.Fatalf("LinkCode tg-2: %v", err)
	}

	// 1. Set manual chat ID on tg-1; leave tg-2 and mm-1 untouched (ChatID omitted/nil).
	const chat1 int64 = -1001234567890
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-1", Name: "Primary TG", Type: ChannelTelegram, Enabled: true, ChatID: strPtr(" -1001234567890 ")},
			{ID: "tg-2", Name: "Secondary TG", Type: ChannelTelegram, Enabled: true},
			{ID: "mm-1", Name: "Ops MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID},
		},
	}, "alice"); err != nil {
		t.Fatalf("SetChannels set chatId: %v", err)
	}

	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	tg1 := v.Channels[0]
	tg2 := v.Channels[1]
	mm1 := v.Channels[2]
	if !tg1.Linked || tg1.LinkSource != SourceWeb || tg1.ChatID != "-1001234567890" || tg1.ChatTitle != "-1001234567890" || tg1.LinkedAt == "" || tg1.CodeExpires != "" {
		t.Fatalf("tg-1 after manual chatId = %+v", tg1)
	}
	if v.ChatID != "-1001234567890" || !v.Linked || v.LinkSource != SourceWeb {
		t.Fatalf("top-level view compat fields = linked:%v src:%q chatId:%q", v.Linked, v.LinkSource, v.ChatID)
	}
	if tg2.Linked || tg2.CodeExpires == "" {
		t.Fatalf("tg-2 must remain untouched with pending code: %+v", tg2)
	}
	if !mm1.Configured || mm1.ChannelID != testMMChanID {
		t.Fatalf("mm-1 must remain untouched: %+v", mm1)
	}

	// tg-1's old link code must be cleared and unclaimable; tg-2's code must still work.
	if _, _, _, _, ok, err := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken), code1, tgChat{ID: -100777, Title: "Stale"}, "1", false); err != nil || ok {
		t.Fatalf("tg-1 old link code should be cleared: ok=%v err=%v", ok, err)
	}
	if matched, _, _, _, ok, err := e.s.claimTGLinkCode(ctx, primaryID, tokenHash(testToken2), code2, tgChat{ID: groupID2, Title: "Sec Group"}, "2", false); err != nil || !ok || matched != "tg-2" {
		t.Fatalf("tg-2 pending link code should still claim: matched=%q ok=%v err=%v", matched, ok, err)
	}

	// Audit recorded TelegramLink with "manual chat id".
	hasManualAudit := func(action audit.Action, wantSubstr string) bool {
		for _, ev := range e.audit.events {
			if ev.Action == action && ev.User == "alice" && strings.Contains(ev.Detail, "manual chat id") && strings.Contains(ev.Detail, wantSubstr) {
				return true
			}
		}
		return false
	}
	if !hasManualAudit(audit.TelegramLink, "group=-1001234567890") {
		t.Fatalf("missing manual chat id audit event: %+v", e.audit.events)
	}

	// SendTestChannel delivers to the manually configured chat ID.
	if err := e.s.SendTestChannel(ctx, primaryID, "tg-1"); err != nil {
		t.Fatalf("SendTestChannel tg-1: %v", err)
	}
	if got := e.tg.messages(); len(got) == 0 || got[len(got)-1].Chat != chat1 {
		t.Fatalf("expected test message to chat %d, got %+v", chat1, got)
	}

	// Saving again with the same chatId preserves LinkedAt and emits no duplicate TelegramLink audit.
	auditBefore := len(e.audit.events)
	e.clock.add(5 * time.Minute)
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-1", Name: "Primary TG Renamed", Type: ChannelTelegram, Enabled: true, ChatID: strPtr("-1001234567890")},
			{ID: "tg-2", Name: "Secondary TG", Type: ChannelTelegram, Enabled: true},
			{ID: "mm-1", Name: "Ops MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID},
		},
	}, "alice"); err != nil {
		t.Fatalf("SetChannels same chatId: %v", err)
	}
	vSame, _ := e.s.View(ctx, primaryID)
	if vSame.Channels[0].LinkedAt != tg1.LinkedAt || len(e.audit.events) != auditBefore {
		t.Fatalf("unchanged chatId re-linked or emitted extra audit: linkedAt=%q->%q audits=%d->%d",
			tg1.LinkedAt, vSame.Channels[0].LinkedAt, auditBefore, len(e.audit.events))
	}

	// 2. Change chatId to a different group (and positive private chat ID); old tg-1 runtime thread is forgotten while tg-2 stays intact.
	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Threads = []thread{
			{Message: 11, ChannelID: "tg-1", Conv: "conv-tg1"},
			{Message: 22, ChannelID: "tg-2", Conv: "conv-tg2"},
		}
		return nil
	})
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-1", Name: "Primary TG", Type: ChannelTelegram, Enabled: true, ChatID: strPtr("123456789")},
			{ID: "tg-2", Name: "Secondary TG", Type: ChannelTelegram, Enabled: true},
			{ID: "mm-1", Name: "Ops MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID},
		},
	}, "alice"); err != nil {
		t.Fatalf("SetChannels positive chatId: %v", err)
	}
	vPos, _ := e.s.View(ctx, primaryID)
	if !vPos.Channels[0].Linked || vPos.Channels[0].ChatID != "123456789" || vPos.Channels[0].ChatTitle != "123456789" {
		t.Fatalf("tg-1 after positive chatId = %+v", vPos.Channels[0])
	}
	if !vPos.Channels[1].Linked || vPos.Channels[1].ChatTitle != "Sec Group" {
		t.Fatalf("tg-2 must stay linked after changing tg-1: %+v", vPos.Channels[1])
	}
	if !hasManualAudit(audit.TelegramLink, "group=123456789") {
		t.Fatalf("missing manual chat id audit for positive chatId: %+v", e.audit.events)
	}
	rtAfterChange, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if len(rtAfterChange.Threads) != 1 || rtAfterChange.Threads[0].ChannelID != "tg-2" {
		t.Fatalf("expected only tg-1 threads forgotten, got %+v", rtAfterChange.Threads)
	}

	// 3. Clear / unlink via empty chatId (""); tg-2 stays linked and untouched.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-1", Name: "Primary TG", Type: ChannelTelegram, Enabled: true, ChatID: strPtr("")},
			{ID: "tg-2", Name: "Secondary TG", Type: ChannelTelegram, Enabled: true},
			{ID: "mm-1", Name: "Ops MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID},
		},
	}, "alice"); err != nil {
		t.Fatalf("SetChannels clear chatId: %v", err)
	}
	vClear, _ := e.s.View(ctx, primaryID)
	if vClear.Channels[0].Linked || vClear.Channels[0].ChatID != "" || vClear.Channels[0].LinkSource != "" {
		t.Fatalf("tg-1 should be unlinked after empty chatId: %+v", vClear.Channels[0])
	}
	if !vClear.Channels[1].Linked || vClear.Channels[1].ChatTitle != "Sec Group" {
		t.Fatalf("tg-2 should stay linked after clearing tg-1: %+v", vClear.Channels[1])
	}
	if !hasManualAudit(audit.TelegramUnlink, "channelId=tg-1") {
		t.Fatalf("missing manual unlink audit event: %+v", e.audit.events)
	}

	// Sending empty chatId on an already unlinked channel preserves a pending link code.
	codeAgain, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-1")
	if err != nil {
		t.Fatalf("LinkCode again: %v", err)
	}
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: "tg-1", Name: "Primary TG", Type: ChannelTelegram, Enabled: true, ChatID: strPtr("   ")},
			{ID: "tg-2", Name: "Secondary TG", Type: ChannelTelegram, Enabled: true},
			{ID: "mm-1", Name: "Ops MM", Type: ChannelMattermost, Enabled: true, APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID},
		},
	}, "alice"); err != nil {
		t.Fatalf("SetChannels empty chatId on unlinked: %v", err)
	}
	if vKeepCode, _ := e.s.View(ctx, primaryID); vKeepCode.Channels[0].CodeExpires == "" || codeAgain == "" {
		t.Fatalf("pending code should be kept on unlinked channel save: %+v", vKeepCode.Channels[0])
	}

	// 4. Invalid values rejected with ErrInvalid, int64 extremes accepted.
	for _, bad := range []string{
		"0", "-0", "000", "abc", "-100.5", "+12345", "-100 123", "-",
		"9223372036854775808", "-9223372036854775809",
	} {
		err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
			Channels: []ChannelInput{{ID: "tg-1", Type: ChannelTelegram, Enabled: true, ChatID: strPtr(bad)}},
		}, "alice")
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("chatId %q: err=%v, want ErrInvalid", bad, err)
		}
	}
	for _, edge := range []string{"-9223372036854775808", "9223372036854775807"} {
		if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
			Channels: []ChannelInput{
				{ID: "tg-1", Type: ChannelTelegram, Enabled: true, ChatID: strPtr(edge)},
				{ID: "tg-2", Type: ChannelTelegram, Enabled: true},
			},
		}, "alice"); err != nil {
			t.Fatalf("int64 edge %q rejected: %v", edge, err)
		}
		if ve, _ := e.s.View(ctx, primaryID); ve.Channels[0].ChatID != edge {
			t.Fatalf("int64 edge %q stored as %q", edge, ve.Channels[0].ChatID)
		}
	}

	// 5. File-managed Telegram link refuses any chatId (set or clear), while allowing nil chatId and extra TG channels.
	cfgPath := filepath.Join(t.TempDir(), "alerts-config.json")
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"chatId": int64(-100555666777)},
			},
		},
	})
	ef := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.ConfigFile = cfgPath
	})
	vf, err := ef.s.View(ctx, primaryID)
	if err != nil || len(vf.Channels) != 1 || vf.Channels[0].LinkSource != SourceFile || vf.Channels[0].ChatID != "-100555666777" {
		t.Fatalf("file-managed TG view = %+v err=%v", vf.Channels, err)
	}
	for _, attempt := range []string{"-100999", ""} {
		err := ef.s.SetChannels(ctx, primaryID, ChannelsInput{
			Channels: []ChannelInput{{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true, ChatID: strPtr(attempt)}},
		}, "alice")
		if !errors.Is(err, ErrConfigFromFile) {
			t.Fatalf("file-managed TG chatId=%q: err=%v, want ErrConfigFromFile", attempt, err)
		}
	}
	// Omitting chatId on the file-managed primary channel succeeds and allows an extra web Telegram channel with manual chatId.
	if err := ef.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Name: "Helm TG", Type: ChannelTelegram, Enabled: true, Token: testToken},
			{ID: "tg-extra", Name: "Extra TG", Type: ChannelTelegram, Enabled: true, Token: testToken2, ChatID: strPtr("-100444555666")},
		},
	}, "alice"); err != nil {
		t.Fatalf("file-managed primary (nil chatId) + extra manual chatId: %v", err)
	}
	vf2, _ := ef.s.View(ctx, primaryID)
	if len(vf2.Channels) != 2 || vf2.Channels[0].LinkSource != SourceFile || vf2.Channels[0].ChatID != "-100555666777" ||
		vf2.Channels[1].LinkSource != SourceWeb || vf2.Channels[1].ChatID != "-100444555666" {
		t.Fatalf("unexpected channels after file+extra save: %+v", vf2.Channels)
	}
}

func TestDeploymentFileChannelName(t *testing.T) {
	ctx := t.Context()
	cfgPath := filepath.Join(t.TempDir(), "alerts-config.json")
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{
					"name":   "  Prod Telegram  ",
					"chatId": int64(-100555666777),
				},
			},
		},
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{
					"name":      "  Prod Mattermost  ",
					"apiUrl":    "https://chat.example.com",
					"channelId": testMMChanID,
				},
			},
		},
	})

	mmTokDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(mmTokDir, primaryID), []byte(testMMToken), 0o600); err != nil {
		t.Fatal(err)
	}

	e := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.ConfigFile = cfgPath
		o.MMTokensDir = mmTokDir
	})

	// 1. Synthesized primary channels pick up trimmed deployment names with NameSource=SourceFile.
	v, err := e.s.View(ctx, primaryID)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if len(v.Channels) != 2 {
		t.Fatalf("expected 2 channels, got %+v", v.Channels)
	}
	if v.Channels[0].ID != ChannelTelegram || v.Channels[0].Name != "Prod Telegram" || v.Channels[0].NameSource != SourceFile {
		t.Fatalf("unexpected TG channel view: %+v", v.Channels[0])
	}
	if v.Channels[1].ID != ChannelMattermost || v.Channels[1].Name != "Prod Mattermost" || v.Channels[1].NameSource != SourceFile {
		t.Fatalf("unexpected MM channel view: %+v", v.Channels[1])
	}
	sum, err := e.s.List(ctx, []ClusterInfo{{ID: primaryID, Primary: true}})
	if err != nil || len(sum) == 0 || len(sum[0].Channels) != 2 ||
		sum[0].Channels[0].Name != "Prod Telegram" || sum[0].Channels[1].Name != "Prod Mattermost" {
		t.Fatalf("unexpected List channels: %+v err=%v", sum, err)
	}

	// 2. Console rename is refused with ErrConfigFromFile for both TG and MM.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Name: "Renamed TG", Type: ChannelTelegram, Enabled: true},
			{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true},
		},
	}, "alice"); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("TG console rename: got %v, want ErrConfigFromFile", err)
	}
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true},
			{ID: ChannelMattermost, Name: "Renamed MM", Type: ChannelMattermost, Enabled: true},
		},
	}, "alice"); !errors.Is(err, ErrConfigFromFile) {
		t.Fatalf("MM console rename: got %v, want ErrConfigFromFile", err)
	}

	// 3. Omitting name or sending the matching deployment name succeeds (e.g., toggling Enabled + adding an extra channel).
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: false},
			{ID: ChannelMattermost, Name: "Prod Mattermost", Type: ChannelMattermost, Enabled: true},
			{ID: "tg-extra", Name: "Console TG", Type: ChannelTelegram, Enabled: true, Token: testToken2},
		},
	}, "alice"); err != nil {
		t.Fatalf("SetChannels with omitted/matching deployment name: %v", err)
	}
	v2, _ := e.s.View(ctx, primaryID)
	if len(v2.Channels) != 3 ||
		v2.Channels[0].Name != "Prod Telegram" || v2.Channels[0].NameSource != SourceFile || v2.Channels[0].Enabled ||
		v2.Channels[1].Name != "Prod Mattermost" || v2.Channels[1].NameSource != SourceFile ||
		v2.Channels[2].Name != "Console TG" || v2.Channels[2].NameSource != "" {
		t.Fatalf("unexpected channels after save: %+v", v2.Channels)
	}

	// 4. Removing name from deployment config restores the stored fallback name and clears NameSource.
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"chatId": int64(-100555666777)},
			},
		},
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"apiUrl": "https://chat.example.com", "channelId": testMMChanID},
			},
		},
	})
	v3, _ := e.s.View(ctx, primaryID)
	if v3.Channels[0].Name != "Telegram" || v3.Channels[0].NameSource != "" ||
		v3.Channels[1].Name != "Mattermost-compatible" || v3.Channels[1].NameSource != "" {
		t.Fatalf("expected fallback names after removing file name, got %+v", v3.Channels)
	}
	// Console rename succeeds once deployment name is gone, then deployment name wins again when restored.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Name: "Stored TG", Type: ChannelTelegram, Enabled: true},
			{ID: ChannelMattermost, Name: "Stored MM", Type: ChannelMattermost, Enabled: true},
		},
	}, "alice"); err != nil {
		t.Fatalf("console rename without file name: %v", err)
	}
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"name": "Override TG", "chatId": int64(-100555666777)},
			},
		},
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"name": "Override MM", "apiUrl": "https://chat.example.com", "channelId": testMMChanID},
			},
		},
	})
	v4, _ := e.s.View(ctx, primaryID)
	if v4.Channels[0].Name != "Override TG" || v4.Channels[0].NameSource != SourceFile ||
		v4.Channels[1].Name != "Override MM" || v4.Channels[1].NameSource != SourceFile {
		t.Fatalf("deployment name did not win over stored name: %+v", v4.Channels)
	}

	// 5. Token-from-file + name-only config (no chatId / no apiUrl) applies name without locking link/apiUrl.
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"name": "Token-Only TG"},
			},
		},
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"name": "Token-Only MM"},
			},
		},
	})
	v5, _ := e.s.View(ctx, primaryID)
	if v5.Channels[0].Name != "Token-Only TG" || v5.Channels[0].NameSource != SourceFile || v5.Channels[0].LinkSource == SourceFile {
		t.Fatalf("unexpected token+name TG view: %+v", v5.Channels[0])
	}
	if v5.Channels[1].Name != "Token-Only MM" || v5.Channels[1].NameSource != SourceFile || v5.Channels[1].ConfigSource == SourceFile {
		t.Fatalf("unexpected token+name MM view: %+v", v5.Channels[1])
	}
	// Manual TG chatId and MM apiUrl remain editable in console when only name+token are from file.
	if err := e.s.SetChannels(ctx, primaryID, ChannelsInput{
		Channels: []ChannelInput{
			{ID: ChannelTelegram, Type: ChannelTelegram, Enabled: true, ChatID: strPtr("-100999888777")},
			{ID: ChannelMattermost, Type: ChannelMattermost, Enabled: true, APIURL: "https://console.example.com"},
		},
	}, "alice"); err != nil {
		t.Fatalf("console chatId/apiUrl with file name+token: %v", err)
	}
	v6, _ := e.s.View(ctx, primaryID)
	if v6.Channels[0].Name != "Token-Only TG" || v6.Channels[0].LinkSource != SourceWeb || v6.Channels[0].ChatID != "-100999888777" ||
		v6.Channels[1].Name != "Token-Only MM" || v6.Channels[1].ConfigSource != SourceWeb || v6.Channels[1].APIURL != "https://console.example.com" {
		t.Fatalf("unexpected view after console link/apiUrl with file name: %+v", v6.Channels)
	}

	// 6. Invalid names (>64 chars or control chars) are ignored without breaking chatId/apiUrl.
	writeAlertsConfigFile(t, cfgPath, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"name": "bad\nname", "chatId": int64(-100555666777)},
			},
		},
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"name": strings.Repeat("x", 65), "apiUrl": "https://chat.example.com"},
			},
		},
	})
	v7, _ := e.s.View(ctx, primaryID)
	if v7.Channels[0].NameSource != "" || v7.Channels[0].LinkSource != SourceFile || v7.Channels[0].ChatID != "-100555666777" ||
		v7.Channels[1].NameSource != "" || v7.Channels[1].ConfigSource != SourceFile || v7.Channels[1].APIURL != "https://chat.example.com" {
		t.Fatalf("invalid file names broke valid targets: %+v", v7.Channels)
	}

	// 7. Name alone (no file token, no chatId, no apiUrl) does not synthesize a channel.
	cfgNameOnly := filepath.Join(t.TempDir(), "alerts-name-only.json")
	writeAlertsConfigFile(t, cfgNameOnly, map[string]any{
		"telegram": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"name": "Orphan TG"},
			},
		},
		"mattermost": map[string]any{
			"clusters": map[string]any{
				primaryID: map[string]any{"name": "Orphan MM"},
			},
		},
	})
	eOrphan := newEnv(t, func(o *Options) {
		o.TokenKey = mmTestKey()
		o.TokenFile = ""
		o.ConfigFile = cfgNameOnly
	})
	vOrphan, err := eOrphan.s.View(ctx, primaryID)
	if err != nil {
		t.Fatalf("View orphan: %v", err)
	}
	if len(vOrphan.Channels) != 0 {
		t.Fatalf("name alone synthesized channels: %+v", vOrphan.Channels)
	}
}
