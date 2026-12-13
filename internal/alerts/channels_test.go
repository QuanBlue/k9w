package alerts

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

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
	chID1, _, ok1, err := e.s.claimTGLinkCode(ctx, primaryID, code1, tgChat{ID: groupID, Type: "supergroup", Title: "OnCall"}, "1", true)
	if err != nil || !ok1 || chID1 != "tg-oncall" {
		t.Fatalf("claimTGLinkCode tg-oncall: chID=%q ok=%v err=%v", chID1, ok1, err)
	}

	code2, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, "tg-sec")
	if err != nil {
		t.Fatalf("LinkCode tg-sec: %v", err)
	}
	chID2, _, ok2, err := e.s.claimTGLinkCode(ctx, primaryID, code2, tgChat{ID: groupID2, Type: "supergroup", Title: "Security"}, "2", true)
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
		chat  int64
		title string
	}{
		{"tg-1", groupID, "Primary"},
		{"tg-2", groupID2, "Secondary"},
		{"tg-off", -100777, "Muted"},
	} {
		code, _, err := e.s.LinkCodeForChannel(ctx, primaryID, ChannelTelegram, item.id)
		if err != nil {
			t.Fatalf("LinkCode %s: %v", item.id, err)
		}
		_, _, ok, err := e.s.claimTGLinkCode(ctx, primaryID, code, tgChat{ID: item.chat, Type: "supergroup", Title: item.title}, "1", true)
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
