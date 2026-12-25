package alerts

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestEveryRuleHasAnAnalysisHint(t *testing.T) {
	seen := map[string]bool{}
	for _, kind := range []string{
		KindOOM, KindCrashLoop, KindNodeNotReady, KindPVCUsage, KindImagePull, KindPodPending, KindWorkloadUnavailable,
		KindHPAMaxed, KindJobFailed, KindCronJobMissed, KindPVCPending, KindRolloutStuck, KindServiceNoEndpoints,
		KindDiskFillForecast, KindClusterUnreachable, KindBackupFailed, KindAlertSourceSilent,
	} {
		h := alertMetricsHint(kind)
		if h == "" || seen[h] {
			t.Errorf("%s: hint %q", kind, h)
		}
		seen[h] = true
	}
	if q, data := alertAnalysisPrompt("unknown-kind", []string{"a", "b"}); !strings.HasPrefix(q, alertAnalyseQuestion) || !strings.Contains(q, ai.ToolQueryExternal) || data != "External alert:\na\nb" {
		t.Errorf("prompt for an external alert: %q %q", q, data)
	}
}

func TestRedirectForAnUnnamedBot(t *testing.T) {
	got := formatK9wRedirect("", " prod ")
	if !strings.Contains(got, "another k9w bot (cluster prod)") || strings.Contains(got, "@") {
		t.Fatalf("redirect: %q", got)
	}
}

func TestOnlyWellFormedAlertHeadersAreRecognised(t *testing.T) {
	for name, line := range map[string]string{
		"no space after cluster": "🔴 [prod]Crash loop",
		"nothing after cluster":  "🔴 [prod]",
		"space in cluster":       "🔴 [a b] Crash loop",
		"empty title":            "🔴 [prod]  ",
	} {
		if _, _, _, ok := parseK9wAlertHeader(line); ok {
			t.Errorf("%s: %q accepted", name, line)
		}
	}
	for name, tc := range map[string][2]string{
		"no cluster":       {"prod", ""},
		"two lines":        {"prod\nx", "prod"},
		"empty link label": {"prod ·  ", "prod"},
		"another cluster":  {"stage", "prod"},
		"name alone":       {" (prod)", "prod"},
	} {
		if _, _, ok := footerClusterLabel(tc[0], tc[1]); ok {
			t.Errorf("%s: %q accepted", name, tc[0])
		}
	}
}

func TestFooterLinkMustPointWhereItsLabelSays(t *testing.T) {
	link := func(u string) []tgEntity { return []tgEntity{{Type: "text_link", URL: u}} }
	for _, tc := range []struct {
		name  string
		url   string
		label string
		want  bool
	}{
		{"same host and path", "https://k9w.example.com/base/", "k9w.example.com/base", true},
		{"default port is dropped", "https://k9w.example.com:443", "k9w.example.com", true},
		{"other port is kept", "http://k9w.example.com:8080", "k9w.example.com:8080", true},
		{"ipv6", "http://[::1]:8080/x", "[::1]:8080/x", true},
		{"clipped label", "https://k9w.example.com/very/long", "k9w.example.com/very…", true},
		{"no address", "", "k9w.example.com", false},
		{"another scheme", "ftp://k9w.example.com", "k9w.example.com", false},
		{"no host", "https:///x", "x", false},
		{"unparsable", "https://%zz", "%zz", false},
		{"another host", "https://evil.example.com", "k9w.example.com", false},
	} {
		if got := hasTextLinkForLabel(link(tc.url), tc.label); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

func TestExternalAlertLinksAndSeverityMark(t *testing.T) {
	now := time.Now()
	a := alert.New(model.Alert{
		Labels:      model.LabelSet{"alertname": "x", "severity": "info"},
		Annotations: model.LabelSet{"runbook_url": "https://runbooks.example.com/x"},
		StartsAt:    now,
	}, now, false)
	it := alertItem{ext: a, target: externalTarget(a)}
	if got := externalItem(it, "firing"); !strings.Contains(got, `<a href="https://runbooks.example.com/x">runbook</a>`) {
		t.Fatalf("item: %q", got)
	}
	if got := externalEmoji([]alertItem{it}, "firing"); got != "🔵" {
		t.Fatalf("emoji: %q", got)
	}
}

func TestPageOfAlertsWithoutAResource(t *testing.T) {
	items := []alertItem{{name: "a"}, {name: "b"}}
	if got := alertPath(KindSecurity, items); got != "" {
		t.Fatalf("path: %q", got)
	}
}

func TestGroupReaderWithoutProtectionHidesOnlyOutsideItsNamespaces(t *testing.T) {
	var r ai.Reader
	g := &groupReader{r: r, ns: []string{"web"}}
	if g.HidesObject("pods", "web", "a") || !g.HidesObject("pods", "db", "a") {
		t.Fatal("scope not applied")
	}
}

func TestExplicitForecastOverrideIsNotADefault(t *testing.T) {
	base := DefaultSettings()
	base.forecastDefault = &Rule{}
	got := base.WithRuleOverrides(map[string]Rule{KindDiskFillForecast: base.Rules[KindDiskFillForecast]})
	if got.forecastDefault != nil {
		t.Fatal("an explicit choice is still taken for the default")
	}
	if same := base.WithRuleOverrides(nil); same.forecastDefault != base.forecastDefault {
		t.Fatal("no override changed the settings")
	}
}

func TestBackupCheckNamesTheBrokenKey(t *testing.T) {
	cfgKey, silKey := clusterKey("prod", keyAMConfig), clusterKey("prod", keySilences)
	for name, data := range map[string]map[string][]byte{
		"config is not JSON": {cfgKey: []byte("{")},
		"config is too big":  {cfgKey: []byte(`{"yaml":"` + strings.Repeat("a", 1<<20) + `"}`)},
		"silences are junk":  {silKey: []byte("junk")},
	} {
		if err := CheckAM(data); err == nil || !strings.Contains(err.Error(), clusterPrefix+"prod.") {
			t.Errorf("%s: %v", name, err)
		}
	}
	other := map[string][]byte{"token": []byte("secret"), cfgKey: nil}
	if err := CheckAM(other); err != nil {
		t.Errorf("unrelated keys: %v", err)
	}
	got := AMRestore(map[string][]byte{cfgKey: []byte("new")}, nil)
	if string(got[cfgKey]) != "new" || len(got) != 1 {
		t.Errorf("restore into an empty store: %v", got)
	}
}

func TestStateCheckReadsEveryClusterKey(t *testing.T) {
	for _, suffix := range []string{keyChannels, keySilences, keyNflog} {
		if err := Check(map[string][]byte{clusterKey("prod", suffix): []byte("{")}); err == nil {
			t.Errorf("%s: unreadable record accepted", suffix)
		}
	}
	data := map[string][]byte{
		clusterKey("a", keyChannels): []byte("{"),
		clusterKey("b", keyChannels): []byte(`{"initialized":false}`),
		clusterKey("a", keyToken):    []byte("x"),
		clusterKey("b", keyToken):    []byte("x"),
	}
	if hasInitializedLegacyKeys(data) {
		t.Fatal("unreadable or unfinished channel lists count as initialized")
	}
	pruneInitializedLegacyKeys(data)
	if len(data) != 4 {
		t.Fatalf("keys pruned: %v", data)
	}
}

func TestSecurityEventsOfAMutedObjectAreNotOpened(t *testing.T) {
	e := newEnv(t, nil)
	now := e.clock.now()
	st := DefaultSettings()
	r := st.Rules[KindSecurity]
	r.Enabled = true
	st.Rules[KindSecurity] = r
	if err := e.s.muteObjects(t.Context(), primaryID, []string{"security||bruteforce"}, "1h", "root", false); err != nil {
		t.Fatal(err)
	}
	rt := &runtime{Inbox: []Event{{Kind: KindSecurity, Name: "bruteforce", At: now}, {Kind: KindSecurity, Name: "other", At: now}}}
	if !e.s.takeInbox(rt, st, e.s.mutesAt(t.Context(), primaryID, st)) {
		t.Fatal("inbox not taken")
	}
	if len(rt.Open) != 1 || rt.Open["security||other"] == nil || rt.Inbox != nil {
		t.Fatalf("open %v", rt.Open)
	}
}

func TestEventsBeyondTheQueueAreDroppedAndSaidSo(t *testing.T) {
	e := newEnv(t, nil)
	for range cap(e.s.events) + 1 {
		e.s.Notify(primaryID, Event{Kind: KindSecurity, Name: "x"})
	}
	if !strings.Contains(e.logs.String(), "too many events at once") {
		t.Fatalf("log: %s", e.logs.String())
	}
}

func TestAlertTargetsNeedReadableChannels(t *testing.T) {
	e := newEnv(t, nil)
	ctx := t.Context()
	st := DefaultSettings()
	bad := map[string][]byte{clusterKey(primaryID, keyChannels): []byte("{")}
	if e.s.hasAnyAlertTarget(bad, primaryID) || e.s.hasEnabledAlertTarget(bad, primaryID, st) {
		t.Fatal("target from an unreadable list")
	}
	if _, err := e.s.deliveryTargetsFromData(ctx, bad, primaryID, st, 0); err == nil {
		t.Fatal("targets from an unreadable list")
	}
	dead := &faultStore{failLoad: 1}
	e.s.o.Backend = dead
	if _, err := e.s.deliveryTargets(ctx, primaryID, st, 0); !errors.Is(err, errStoreDown) {
		t.Fatalf("targets without a store: %v", err)
	}
}

func TestLinkedMattermostChannelIsAnAlertTarget(t *testing.T) {
	e, _, _, seed := faultFixture(t)
	st := DefaultSettings()
	only := map[string][]byte{}
	for k, v := range seed {
		only[k] = v
	}
	var chs channelStore
	chs, err := decode[channelStore](only, clusterKey(primaryID, keyChannels))
	if err != nil {
		t.Fatal(err)
	}
	chs.Channels = slices.DeleteFunc(chs.Channels, func(r ChannelRecord) bool { return r.Type != ChannelMattermost })
	if err := setStoredJSON(only, clusterKey(primaryID, keyChannels), chs); err != nil {
		t.Fatal(err)
	}
	if !e.s.hasAnyAlertTarget(only, primaryID) || !e.s.hasEnabledAlertTarget(only, primaryID, st) {
		t.Fatal("linked Mattermost channel is no target")
	}
}

// A secondary cluster with alerts on and its own channel makes the primary's
// engine run, for the cluster-unreachable alert.
func TestPrimaryEngineRunsForASecondaryClustersChannel(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.Backend = store.NewMemoryBackend()
		o.TokenFile, o.TokenKey = "", key32()
		o.Clusters = func() []ClusterInfo { return []ClusterInfo{{ID: primaryID, Primary: true}, {ID: "off"}, {ID: "prod"}} }
	})
	ctx := context.Background()
	st := DefaultSettings()
	r := st.Rules[KindClusterUnreachable]
	r.Enabled = true
	st.Rules[KindClusterUnreachable] = r
	if err := e.s.SetToken(ctx, "prod", testToken2, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetEnabled(ctx, "prod", true, "root"); err != nil {
		t.Fatal(err)
	}
	e.linkClusterGroup(t, "prod", groupID2, "Prod")
	snap, err := e.s.loadSnap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !e.s.hasEngineAlertTarget(ctx, snap.Data, primaryID, st) {
		t.Fatal("no target found")
	}
	if e.s.hasEngineAlertTarget(ctx, snap.Data, "off", st) {
		t.Fatal("a secondary cluster borrowed another's channel")
	}
}

func TestTestMessageWithoutAFooterNamesItsCluster(t *testing.T) {
	ok, label := parseK9wMessage(&tgMessage{Text: "🔔 [prod] k9w test message"})
	if !ok || label != "prod" {
		t.Fatalf("%v %q", ok, label)
	}
}

func TestSecondaryTargetsSkipClustersThatCannotBeRead(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, Primary: true}, {ID: "settings"}, {ID: "channels"}}
		}
	})
	ctx := t.Context()
	data := map[string][]byte{
		clusterKey("settings", keySwitch):   []byte(`{"set":true,"enabled":true}`),
		clusterKey("settings", keySettings): []byte("{"),
		clusterKey("channels", keySwitch):   []byte(`{"set":true,"enabled":true}`),
		clusterKey("channels", keyChannels): []byte("{"),
	}
	if got := e.s.secondaryUnreachableTargets(ctx, data, nil); len(got) != 0 {
		t.Fatalf("targets: %+v", got)
	}
}

func TestEngineSaysWhenTheSettingsCannotBeRead(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.Tick = time.Millisecond })
	if err := mutateRaw(t.Context(), e.s.o.Backend, clusterKey(primaryID, keySettings), true, func([]byte) ([]byte, error) { return []byte("{"), nil }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		e.s.clusterEngine(ctx, primaryID)
		close(done)
	}()
	waitFor(t, "warning", func() bool { return strings.Contains(e.logs.String(), "cannot read the settings") })
	cancel()
	<-done
	if len(e.tg.messages()) != 0 {
		t.Fatal("sent without settings")
	}
}
