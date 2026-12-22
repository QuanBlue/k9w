package alerts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Without resolved messages (the default) a chat gets the alert and its next
// occurrence, but nothing in between, and the resolved alert does not stay open.
func TestResolvedMessagesOffByDefault(t *testing.T) {
	for _, tc := range []struct {
		name               string
		deployment, stored bool
		want               []string
	}{
		{"default", false, false, []string{"firing", "firing"}},
		{"cluster switch", false, true, []string{"firing", "resolved", "firing"}},
		{"deployment", true, false, []string{"firing", "resolved", "firing"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			e := newEnv(t, func(o *Options) { o.SendResolved = tc.deployment })
			e.linkGroup(t)
			st, err := e.s.Settings(ctx, primaryID)
			if err != nil {
				t.Fatal(err)
			}
			if st.SendResolved != tc.deployment {
				t.Fatalf("sendResolved = %v before any save", st.SendResolved)
			}
			if tc.stored {
				st.SendResolved = true
				if st, err = e.s.PutSettings(ctx, primaryID, st); err != nil {
					t.Fatal(err)
				}
			}
			check := func(found ...Finding) {
				t.Helper()
				if err := mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
					e.s.reconcile(rt, st, found, nil, nil)
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				e.s.flush(ctx, primaryID, st, 0)
			}
			finding := Finding{Kind: KindCrashLoop, Namespace: "ns", Name: "pod"}
			fire := func() {
				t.Helper()
				check(finding)
				e.clock.add(time.Minute)
				check(finding)
			}
			fire()
			// Gone: past ResolveAfter, then past the group's next flush.
			for range 4 {
				e.clock.add(groupInterval)
				check()
			}
			rt, err := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
			if err != nil || len(rt.Open) != 0 {
				t.Fatalf("the resolved alert is still open: %+v, %v", rt.Open, err)
			}
			fire()

			var got []string
			for _, m := range e.tg.messages() {
				if strings.Contains(m.Text, "Resolved:") {
					got = append(got, "resolved")
				} else {
					got = append(got, "firing")
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("messages %v, want %v", got, tc.want)
			}
		})
	}
}

// Saving other settings while the deployment turns resolved messages on does
// not store its value as the cluster's own.
func TestDeploymentResolvedIsNotStored(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, nil)
	st, err := e.s.Settings(ctx, primaryID)
	if err != nil || !st.SendResolved {
		t.Fatalf("deployment value not in effect: %+v, %v", st, err)
	}
	st.RepeatHours = 6
	if _, err := e.s.PutSettingsKeepDelivery(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.PutSettings(ctx, primaryID, st); err != nil {
		t.Fatal(err)
	}
	stored, err := read[Settings](ctx, e.s.o.Backend, clusterKey(primaryID, keySettings))
	if err != nil || stored.RepeatHours != 6 || stored.SendResolved {
		t.Fatalf("stored: %+v, %v", stored, err)
	}
}

// The deployment's sendResolved of one channel wins over the cluster's switch,
// both ways, and does not touch the other channel.
func TestChannelSendResolvedFromFile(t *testing.T) {
	for _, tc := range []struct {
		name           string
		deployment     bool
		tg, mm         any // the file's sendResolved; nil leaves it out
		quietTG, quiet bool
	}{
		{"unset follows off", false, nil, nil, true, true},
		{"unset follows on", true, nil, nil, false, false},
		{"telegram on", false, true, nil, false, true},
		{"mattermost on", false, nil, true, true, false},
		{"telegram off", true, false, nil, true, false},
		{"mattermost off", true, nil, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			tmp := t.TempDir()
			mmDir := filepath.Join(tmp, "mm")
			if err := os.MkdirAll(mmDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(mmDir, primaryID), []byte(testMMToken), 0o600); err != nil {
				t.Fatal(err)
			}
			fm := newFakeMM(t)
			tg := map[string]any{"chatId": -1001234567890}
			mm := map[string]any{"apiUrl": fm.URL, "wsUrl": fm.wsURL(), "channelId": testMMChanID}
			if tc.tg != nil {
				tg["sendResolved"] = tc.tg
			}
			if tc.mm != nil {
				mm["sendResolved"] = tc.mm
			}
			cfg := filepath.Join(tmp, "alerts-config.json")
			writeAlertsConfigFile(t, cfg, map[string]any{
				"telegram":   map[string]any{"clusters": map[string]any{primaryID: tg}},
				"mattermost": map[string]any{"clusters": map[string]any{primaryID: mm}},
			})
			e := newEnv(t, func(o *Options) {
				o.SendResolved, o.ConfigFile, o.MMTokensDir, o.TokenKey = tc.deployment, cfg, mmDir, mmTestKey()
			})
			snap, err := e.s.o.Backend.Load(ctx)
			if err != nil {
				t.Fatal(err)
			}
			data := snap.Data
			st, err := e.s.Settings(ctx, primaryID)
			if err != nil {
				t.Fatal(err)
			}
			targets, err := e.s.deliveryTargetsFromData(ctx, data, primaryID, st, 0)
			if err != nil || len(targets) != 2 {
				t.Fatalf("targets %+v, %v", targets, err)
			}
			for _, tgt := range targets {
				want := tc.quiet
				if tgt.id == ChannelTelegram {
					want = tc.quietTG
				}
				if tgt.noResolved != want {
					t.Errorf("%s: noResolved = %v, want %v", tgt.id, tgt.noResolved, want)
				}
			}
			chs, err := e.s.channelsFromData(data, primaryID)
			if err != nil {
				t.Fatal(err)
			}
			for _, ch := range chs {
				want := tc.mm
				if ch.rec.Type == ChannelTelegram {
					want = tc.tg
				}
				got := e.s.channelViewFromResolved(data, primaryID, true, ch).SendResolved
				if (got == nil) != (want == nil) || got != nil && *got != want {
					t.Errorf("%s: view sendResolved = %v, want %v", ch.rec.ID, got, want)
				}
			}
		})
	}
}
