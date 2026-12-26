package alerts

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite testdata/golden_delivery.json from current output")

type goldenFixture struct {
	Name     string
	Cluster  string
	Kind     string
	Findings []Finding
}

// goldenSent is what one channel received for one alert message, with the
// random delivery ID replaced by "ID".
type goldenSent struct {
	Text    string   `json:"text"`
	Mode    string   `json:"mode,omitempty"`
	Buttons []button `json:"buttons,omitempty"`
}

// goldenDelivery is one line of the delivery log without times and IDs.
type goldenDelivery struct {
	ChannelType string   `json:"channelType"`
	ChannelName string   `json:"channelName"`
	Kind        string   `json:"kind"`
	State       string   `json:"state"`
	Count       int      `json:"count"`
	Items       []string `json:"items,omitempty"`
	Path        string   `json:"path,omitempty"`
	Result      string   `json:"result"`
	MuteKeys    []string `json:"muteKeys,omitempty"`
	HasTGMsg    bool     `json:"hasTelegramMessage,omitempty"`
}

type goldenCase struct {
	Telegram   []goldenSent     `json:"telegram"`
	Mattermost []goldenSent     `json:"mattermost"`
	Deliveries []goldenDelivery `json:"deliveries"`
}

func goldenFixtures() []goldenFixture {
	return []goldenFixture{
		{Name: "crashloop", Cluster: primaryID, Kind: KindCrashLoop,
			Findings: []Finding{{Kind: KindCrashLoop, Namespace: "prod", Name: "api-0", Detail: "container app restarts in a loop (12 restarts)"}}},
		{Name: "crashloop-multi", Cluster: "prod", Kind: KindCrashLoop,
			Findings: []Finding{
				{Kind: KindCrashLoop, Namespace: "prod", Name: "api-0", Detail: "container app restarts in a loop (12 restarts)"},
				{Kind: KindCrashLoop, Namespace: "prod", Name: "api-1", Detail: "container app restarts in a loop (5 restarts)"},
			}},
		{Name: "oomkilled", Cluster: primaryID, Kind: KindOOM,
			Findings: []Finding{{Kind: KindOOM, Namespace: "prod", Name: "worker-1", Detail: "container worker was OOM killed at 11:55 UTC"}}},
		{Name: "podfailed", Cluster: primaryID, Kind: KindPodFailed,
			Findings: []Finding{{Kind: KindPodFailed, Namespace: "prod", Name: "batch-1", Detail: "Evicted"}}},
		{Name: "image-pull", Cluster: primaryID, Kind: KindImagePull,
			Findings: []Finding{{Kind: KindImagePull, Namespace: "prod", Name: "web-0", Detail: "container web: ImagePullBackOff: pull access denied <x>"}}},
		{Name: "pod-pending", Cluster: primaryID, Kind: KindPodPending,
			Findings: []Finding{{Kind: KindPodPending, Namespace: "prod", Name: "ml-0", Detail: "Unschedulable: 0/3 nodes are available"}}},
		{Name: "workload-unavailable-deployment", Cluster: primaryID, Kind: KindWorkloadUnavailable,
			Findings: []Finding{{Kind: KindWorkloadUnavailable, Namespace: "prod", Name: "api", Resource: "deployments", Detail: "1/3 ready"}}},
		{Name: "workload-unavailable-multi", Cluster: primaryID, Kind: KindWorkloadUnavailable,
			Findings: []Finding{
				{Kind: KindWorkloadUnavailable, Namespace: "prod", Name: "api", Resource: "deployments", Detail: "1/3 ready"},
				{Kind: KindWorkloadUnavailable, Namespace: "prod", Name: "db", Resource: "statefulsets", Detail: "0/1 ready"},
				{Kind: KindWorkloadUnavailable, Namespace: "kube-system", Name: "agent", Resource: "daemonsets", Detail: "2/3 ready"},
			}},
		{Name: "hpa-maxed", Cluster: primaryID, Kind: KindHPAMaxed,
			Findings: []Finding{{Kind: KindHPAMaxed, Namespace: "prod", Name: "api-hpa", Detail: "10 replicas (maximum 10)"}}},
		{Name: "job-failed", Cluster: primaryID, Kind: KindJobFailed,
			Findings: []Finding{{Kind: KindJobFailed, Namespace: "prod", Name: "migrate-1", Detail: "CronJob nightly: BackoffLimitExceeded"}}},
		{Name: "cronjob-missed", Cluster: primaryID, Kind: KindCronJobMissed,
			Findings: []Finding{{Kind: KindCronJobMissed, Namespace: "prod", Name: "nightly", Detail: "last scheduled at 2026-07-01 02:00 UTC"}}},
		{Name: "nodenotready", Cluster: primaryID, Kind: KindNodeNotReady,
			Findings: []Finding{{Kind: KindNodeNotReady, Name: "worker-01", Detail: "not ready since 2026-07-01 11:50 UTC (KubeletNotReady)"}}},
		{Name: "node-pressure", Cluster: primaryID, Kind: KindNodePressure,
			Findings: []Finding{{Kind: KindNodePressure, Name: "worker-02", Detail: "MemoryPressure, DiskPressure"}}},
		{Name: "pvcusage", Cluster: primaryID, Kind: KindPVCUsage,
			Findings: []Finding{{Kind: KindPVCUsage, Namespace: "data", Name: "pg-0", Detail: "95% used (alert at 90%)"}}},
		{Name: "pvc-pending", Cluster: primaryID, Kind: KindPVCPending,
			Findings: []Finding{{Kind: KindPVCPending, Namespace: "data", Name: "logs-0", Detail: "phase Pending"}}},
		{Name: "certexpiry", Cluster: primaryID, Kind: KindCertExpiry,
			Findings: []Finding{{Kind: KindCertExpiry, Namespace: "ingress", Name: "api-tls", Detail: "expires on 2026-07-10"}}},
		{Name: "security", Cluster: primaryID, Kind: KindSecurity,
			Findings: []Finding{{Kind: KindSecurity, Name: "credential_guessing alice", Detail: "signal=credential_guessing count=9 window=5m"}}},
		{Name: "security-finding", Cluster: primaryID, Kind: KindSecurityFinding,
			Findings: []Finding{{Kind: KindSecurityFinding, Namespace: "shop", Name: "gateway", Detail: "critical endpoint finding"}}},
		{Name: "rollout-stuck", Cluster: primaryID, Kind: KindRolloutStuck,
			Findings: []Finding{{Kind: KindRolloutStuck, Namespace: "prod", Name: "api", Detail: "ReplicaSet api-7f9 has timed out progressing."}}},
		{Name: "service-no-endpoints", Cluster: primaryID, Kind: KindServiceNoEndpoints,
			Findings: []Finding{{Kind: KindServiceNoEndpoints, Namespace: "prod", Name: "api-svc", Detail: "0 ready of 2"}}},
		{Name: "disk-fill-forecast-pvc", Cluster: primaryID, Kind: KindDiskFillForecast,
			Findings: []Finding{{Kind: KindDiskFillForecast, Namespace: "data", Name: "pg-data", Detail: "full in ~6 h (84% used, +2.5%/h)"}}},
		{Name: "disk-fill-forecast-node", Cluster: primaryID, Kind: KindDiskFillForecast,
			Findings: []Finding{{Kind: KindDiskFillForecast, Name: "worker-01", Detail: "/var/lib/kubelet: full in ~8 h (88% used, +1.5%/h)"}}},
		{Name: "cluster-unreachable", Cluster: primaryID, Kind: KindClusterUnreachable,
			Findings: []Finding{{Kind: KindClusterUnreachable, Name: "prod", Detail: "dial tcp 10.0.0.5:6443: i/o timeout"}}},
		{Name: "alert-source-silent", Cluster: primaryID, Kind: KindAlertSourceSilent,
			Findings: []Finding{{Kind: KindAlertSourceSilent, Name: "external alerts", Detail: "nothing received for 20 minutes (last at 2026-07-01 11:40 UTC)"}}},
		{Name: "backup-failed", Cluster: primaryID, Kind: KindBackupFailed,
			Findings: []Finding{{Kind: KindBackupFailed, Name: backupAlertName, Detail: "last backup failed at 2026-07-01 03:00 UTC: AccessDenied"}}},
		{Name: "expandable-six-pods", Cluster: primaryID, Kind: KindPodFailed,
			Findings: []Finding{
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-01", Detail: "Evicted"},
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-02", Detail: "Evicted"},
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-03", Detail: "Evicted"},
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-04", Detail: "Evicted"},
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-05", Detail: "Evicted"},
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-06", Detail: "Evicted"},
			}},
	}
}

// goldenSeen feeds found to cluster's open alerts as one check would.
func goldenSeen(t *testing.T, e *env, cluster string, st Settings, found []Finding) {
	t.Helper()
	if err := mutate(t.Context(), e.s.o.Backend, clusterKey(cluster, keyRuntime), func(rt *runtime) error {
		e.s.reconcile(rt, st, found, map[string]string{}, e.s.mutesAt(t.Context(), cluster, st))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestGoldenDelivery sends every kind in every state through the real
// delivery path to one Telegram group and one Mattermost-compatible channel
// and compares what both received, and the delivery log, with the record
// taken before the engine moved to Alertmanager.
func TestGoldenDelivery(t *testing.T) {
	fixtures := goldenFixtures()
	covered := map[string]bool{}
	for _, fx := range fixtures {
		covered[fx.Kind] = true
	}
	for _, k := range Kinds {
		if !covered[k] {
			t.Fatalf("goldenFixtures misses kind %q", k)
		}
	}

	got := map[string]goldenCase{}
	for _, fx := range fixtures {
		e, fm, _ := newMMEnv(t, func(o *Options) {
			o.SecurityCheckOn = func(string) bool { return true }
			o.Clusters = func() []ClusterInfo {
				return []ClusterInfo{{ID: primaryID, DisplayName: "in-cluster", Primary: true}, {ID: "prod", DisplayName: "Production"}}
			}
		})
		ctx := t.Context()
		if fx.Cluster != primaryID {
			if err := e.s.SetToken(ctx, fx.Cluster, testToken2, "root"); err != nil {
				t.Fatal(err)
			}
		}
		e.linkClusterGroup(t, fx.Cluster, groupID, "Ops team")
		if err := e.s.SetMattermost(ctx, fx.Cluster, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
			t.Fatal(err)
		}
		st := DefaultSettings()
		st.Delivery = ChannelBoth
		for _, k := range Kinds {
			r := st.Rules[k]
			r.Enabled = true
			st.Rules[k] = r
		}
		if _, err := e.s.PutSettings(ctx, fx.Cluster, st); err != nil {
			t.Fatal(err)
		}
		st, _ = e.s.Settings(ctx, fx.Cluster)

		states := []string{"firing", "repeat", "resolved"}
		if oneTimeKind(fx.Kind) {
			states = []string{"firing"}
		}
		tgSeen, mmSeen := 0, 0
		var dSeen int
		for _, state := range states {
			switch state {
			case "firing":
				if oneTimeKind(fx.Kind) {
					f := fx.Findings[0]
					if err := mutate(ctx, e.s.o.Backend, clusterKey(fx.Cluster, keyRuntime), func(rt *runtime) error {
						rt.Inbox = append(rt.Inbox, Event{Kind: fx.Kind, Namespace: f.Namespace, Name: f.Name, Detail: f.Detail, At: e.clock.now()})
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				} else {
					goldenSeen(t, e, fx.Cluster, st, fx.Findings)
				}
				e.clock.add(e.s.o.Window + time.Second)
			case "repeat":
				e.clock.add(time.Duration(st.RepeatHours) * time.Hour)
				goldenSeen(t, e, fx.Cluster, st, fx.Findings)
			case "resolved":
				goldenSeen(t, e, fx.Cluster, st, nil)
				// A resolution goes out with the group's next flush, group_interval
				// after the repeat.
				e.clock.add(max(e.s.o.ResolveAfter, groupInterval) + time.Second)
				goldenSeen(t, e, fx.Cluster, st, nil)
			}
			e.s.flush(ctx, fx.Cluster, st, 0)

			rt, err := read[runtime](ctx, e.s.o.Backend, clusterKey(fx.Cluster, keyRuntime))
			if err != nil {
				t.Fatal(err)
			}
			var c goldenCase
			ids := map[string]bool{}
			for _, d := range rt.Deliveries[dSeen:] {
				ids[d.ID] = true
				c.Deliveries = append(c.Deliveries, goldenDelivery{
					ChannelType: d.ChannelType, ChannelName: d.ChannelName, Kind: d.Kind, State: d.State, Count: d.Count,
					Items: d.Items, Path: d.Path, Result: d.Result, MuteKeys: d.MuteKeys, HasTGMsg: d.TelegramMessage != "",
				})
			}
			dSeen = len(rt.Deliveries)
			norm := func(s string) string {
				for id := range ids {
					s = strings.ReplaceAll(s, id, "ID")
				}
				return s
			}
			tg := e.tg.messages()
			for _, m := range tg[tgSeen:] {
				gs := goldenSent{Text: norm(m.Text), Mode: m.Mode}
				for _, b := range m.Buttons {
					b.Data, b.URL = norm(b.Data), norm(b.URL)
					gs.Buttons = append(gs.Buttons, b)
				}
				c.Telegram = append(c.Telegram, gs)
			}
			tgSeen = len(tg)
			mm := fm.allPosts()
			for _, p := range mm[mmSeen:] {
				c.Mattermost = append(c.Mattermost, goldenSent{Text: norm(p.Message)})
			}
			mmSeen = len(mm)
			if len(c.Telegram) != 1 || len(c.Mattermost) != 1 {
				t.Fatalf("%s/%s: telegram %d, mattermost %d messages, want 1 each", fx.Name, state, len(c.Telegram), len(c.Mattermost))
			}
			got[fx.Name+"/"+state] = c
		}
	}

	path := filepath.Join("testdata", "golden_delivery.json")
	if *updateGolden {
		b, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]goldenCase
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("golden cases: got %d, want %d", len(got), len(want))
	}
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("missing case %q", k)
			continue
		}
		gb, _ := json.MarshalIndent(g, "", "  ")
		wb, _ := json.MarshalIndent(w, "", "  ")
		if string(gb) != string(wb) {
			t.Errorf("%s differs:\n--- got ---\n%s\n--- want ---\n%s", k, gb, wb)
		}
	}
}
