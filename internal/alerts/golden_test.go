package alerts

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite testdata/golden_messages.json from current output")

type goldenFixture struct {
	Name        string
	Cluster     string
	DisplayName string
	Kind        string
	Findings    []Finding
}

type goldenRendered struct {
	TelegramHTML   string   `json:"telegramHTML"`
	MattermostText string   `json:"mattermostText"`
	Buttons        []button `json:"buttons,omitempty"`
}

func goldenFixtures() []goldenFixture {
	return []goldenFixture{
		{
			Name: "crashloop", Cluster: "default", DisplayName: "in-cluster", Kind: KindCrashLoop,
			Findings: []Finding{{Kind: KindCrashLoop, Namespace: "prod", Name: "api-0", Detail: "container app restarts in a loop (12 restarts)"}},
		},
		{
			Name: "crashloop-multi", Cluster: "prod", DisplayName: "Production", Kind: KindCrashLoop,
			Findings: []Finding{
				{Kind: KindCrashLoop, Namespace: "prod", Name: "api-0", Detail: "container app restarts in a loop (12 restarts)"},
				{Kind: KindCrashLoop, Namespace: "prod", Name: "api-1", Detail: "container app restarts in a loop (5 restarts)"},
			},
		},
		{
			Name: "oomkilled", Cluster: "default", DisplayName: "in-cluster", Kind: KindOOM,
			Findings: []Finding{{Kind: KindOOM, Namespace: "prod", Name: "worker-1", Detail: "container worker was OOM killed at 11:55 UTC"}},
		},
		{
			Name: "podfailed", Cluster: "default", DisplayName: "in-cluster", Kind: KindPodFailed,
			Findings: []Finding{{Kind: KindPodFailed, Namespace: "prod", Name: "batch-1", Detail: "Evicted"}},
		},
		{
			Name: "image-pull", Cluster: "default", DisplayName: "in-cluster", Kind: KindImagePull,
			Findings: []Finding{{Kind: KindImagePull, Namespace: "prod", Name: "web-0", Detail: "container web: ImagePullBackOff: pull access denied"}},
		},
		{
			Name: "pod-pending", Cluster: "default", DisplayName: "in-cluster", Kind: KindPodPending,
			Findings: []Finding{{Kind: KindPodPending, Namespace: "prod", Name: "ml-0", Detail: "Unschedulable: 0/3 nodes are available"}},
		},
		{
			Name: "workload-unavailable-deployment", Cluster: "default", DisplayName: "in-cluster", Kind: KindWorkloadUnavailable,
			Findings: []Finding{{Kind: KindWorkloadUnavailable, Namespace: "prod", Name: "api", Resource: "deployments", Detail: "1/3 ready"}},
		},
		{
			Name: "workload-unavailable-multi", Cluster: "default", DisplayName: "in-cluster", Kind: KindWorkloadUnavailable,
			Findings: []Finding{
				{Kind: KindWorkloadUnavailable, Namespace: "prod", Name: "api", Resource: "deployments", Detail: "1/3 ready"},
				{Kind: KindWorkloadUnavailable, Namespace: "prod", Name: "db", Resource: "statefulsets", Detail: "0/1 ready"},
				{Kind: KindWorkloadUnavailable, Namespace: "kube-system", Name: "agent", Resource: "daemonsets", Detail: "2/3 ready"},
			},
		},
		{
			Name: "hpa-maxed", Cluster: "default", DisplayName: "in-cluster", Kind: KindHPAMaxed,
			Findings: []Finding{{Kind: KindHPAMaxed, Namespace: "prod", Name: "api-hpa", Detail: "10 replicas (maximum 10)"}},
		},
		{
			Name: "job-failed", Cluster: "default", DisplayName: "in-cluster", Kind: KindJobFailed,
			Findings: []Finding{{Kind: KindJobFailed, Namespace: "prod", Name: "migrate-1", Detail: "CronJob nightly: BackoffLimitExceeded"}},
		},
		{
			Name: "cronjob-missed", Cluster: "default", DisplayName: "in-cluster", Kind: KindCronJobMissed,
			Findings: []Finding{{Kind: KindCronJobMissed, Namespace: "prod", Name: "nightly", Detail: "last scheduled at 2026-07-01 02:00 UTC"}},
		},
		{
			Name: "nodenotready", Cluster: "default", DisplayName: "in-cluster", Kind: KindNodeNotReady,
			Findings: []Finding{{Kind: KindNodeNotReady, Name: "worker-01", Detail: "not ready since 2026-07-01 11:50 UTC (KubeletNotReady)"}},
		},
		{
			Name: "node-pressure", Cluster: "default", DisplayName: "in-cluster", Kind: KindNodePressure,
			Findings: []Finding{{Kind: KindNodePressure, Name: "worker-02", Detail: "MemoryPressure, DiskPressure"}},
		},
		{
			Name: "pvcusage", Cluster: "default", DisplayName: "in-cluster", Kind: KindPVCUsage,
			Findings: []Finding{{Kind: KindPVCUsage, Namespace: "data", Name: "pg-0", Detail: "95% used (alert at 90%)"}},
		},
		{
			Name: "pvc-pending", Cluster: "default", DisplayName: "in-cluster", Kind: KindPVCPending,
			Findings: []Finding{{Kind: KindPVCPending, Namespace: "data", Name: "logs-0", Detail: "phase Pending"}},
		},
		{
			Name: "certexpiry", Cluster: "default", DisplayName: "in-cluster", Kind: KindCertExpiry,
			Findings: []Finding{{Kind: KindCertExpiry, Namespace: "ingress", Name: "api-tls", Detail: "expires on 2026-07-10"}},
		},
		{
			Name: "security", Cluster: "default", DisplayName: "in-cluster", Kind: KindSecurity,
			Findings: []Finding{{Kind: KindSecurity, Name: "credential_guessing alice", Detail: "signal=credential_guessing count=9 window=5m"}},
		},
		{
			Name: "rollout-stuck", Cluster: "default", DisplayName: "in-cluster", Kind: KindRolloutStuck,
			Findings: []Finding{{Kind: KindRolloutStuck, Namespace: "prod", Name: "api", Detail: "ReplicaSet api-7f9 has timed out progressing."}},
		},
		{
			Name: "service-no-endpoints", Cluster: "default", DisplayName: "in-cluster", Kind: KindServiceNoEndpoints,
			Findings: []Finding{{Kind: KindServiceNoEndpoints, Namespace: "prod", Name: "api-svc", Detail: "0 ready of 2"}},
		},
		{
			Name: "disk-fill-forecast-pvc", Cluster: "default", DisplayName: "in-cluster", Kind: KindDiskFillForecast,
			Findings: []Finding{{Kind: KindDiskFillForecast, Namespace: "data", Name: "pg-data", Detail: "full in ~6 h (84% used, +2.5%/h)"}},
		},
		{
			Name: "disk-fill-forecast-node", Cluster: "default", DisplayName: "in-cluster", Kind: KindDiskFillForecast,
			Findings: []Finding{{Kind: KindDiskFillForecast, Name: "worker-01", Detail: "/var/lib/kubelet: full in ~8 h (88% used, +1.5%/h)"}},
		},
		{
			Name: "cluster-unreachable", Cluster: "default", DisplayName: "in-cluster", Kind: KindClusterUnreachable,
			Findings: []Finding{{Kind: KindClusterUnreachable, Name: "prod", Detail: "dial tcp 10.0.0.5:6443: i/o timeout"}},
		},
		{
			Name: "backup-failed", Cluster: "default", DisplayName: "in-cluster", Kind: KindBackupFailed,
			Findings: []Finding{{Kind: KindBackupFailed, Name: backupAlertName, Detail: "last backup failed at 2026-07-01 03:00 UTC: AccessDenied"}},
		},
		{
			Name: "expandable-six-pods", Cluster: "default", DisplayName: "in-cluster", Kind: KindPodFailed,
			Findings: []Finding{
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-01", Detail: "Evicted"},
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-02", Detail: "Evicted"},
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-03", Detail: "Evicted"},
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-04", Detail: "Evicted"},
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-05", Detail: "Evicted"},
				{Kind: KindPodFailed, Namespace: "prod", Name: "p-06", Detail: "Evicted"},
			},
		},
	}
}

func TestGoldenMessages(t *testing.T) {
	fixtures := goldenFixtures()

	// Ensure every single kind in Kinds is covered by goldenFixtures.
	covered := map[string]bool{}
	for _, fx := range fixtures {
		covered[fx.Kind] = true
	}
	for _, k := range Kinds {
		if !covered[k] {
			t.Fatalf("goldenFixtures missing kind %q", k)
		}
	}

	e := newEnv(t, func(o *Options) {
		o.PublicURL = "https://k9w.example.com/"
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: primaryID, DisplayName: "in-cluster", Primary: true},
				{ID: "prod", DisplayName: "Production"},
			}
		}
	})
	st := DefaultSettings()
	for _, k := range Kinds {
		r := st.Rules[k]
		r.Enabled = true
		st.Rules[k] = r
	}

	got := map[string]goldenRendered{}
	baseTime := e.clock.now()
	for _, fx := range fixtures {
		states := []string{"firing", "repeat", "resolved"}
		if fx.Kind == KindSecurity {
			states = []string{"firing"}
		}
		for _, state := range states {
			rt := &runtime{Open: map[string]*Open{}}
			for _, f := range fx.Findings {
				o := &Open{
					Kind:      f.Kind,
					Namespace: f.Namespace,
					Name:      f.Name,
					Resource:  f.Resource,
					Detail:    f.Detail,
					FirstSeen: baseTime.Add(-time.Hour),
					LastSeen:  baseTime.Add(-10 * time.Minute),
				}
				switch state {
				case "repeat":
					o.Sent = baseTime.Add(-time.Duration(st.RepeatHours+1) * time.Hour)
				case "resolved":
					o.Sent = baseTime.Add(-30 * time.Minute)
					o.Resolved = true
				}
				rt.Open[f.key()] = o
			}
			msgs := e.s.due(fx.Cluster, rt, st)
			if len(msgs) != 1 {
				t.Fatalf("%s/%s: due returned %d messages, want 1", fx.Name, state, len(msgs))
			}
			m := msgs[0]
			m.id = "goldenid"

			var buttons []button
			if m.state != "resolved" && st.Chat && e.s.aiOnFor(fx.Cluster) {
				buttons = append(buttons, button{Text: "Ask AI", Data: "ask:" + m.id})
			}
			if u := e.s.pageFor(fx.Cluster, alertPath(m.kind, m.items)); u != "" {
				buttons = append(buttons, button{Text: "Open in k9w", URL: u})
			}
			if m.state != "resolved" {
				buttons = append(buttons, muteButtons(m.id, m.kind)...)
			}

			tgHTML := m.html()
			mmText := appendMMButtons(HTMLToMarkdown(tgHTML), buttons)
			got[fx.Name+"/"+state] = goldenRendered{
				TelegramHTML:   tgHTML,
				MattermostText: mmText,
				Buttons:        buttons,
			}
		}
	}

	goldenPath := filepath.Join("testdata", "golden_messages.json")
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
			t.Fatal(err)
		}
		b, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(goldenPath, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s: %v", goldenPath, err)
	}
	var want map[string]goldenRendered
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("parse golden: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("golden count mismatch: got %d, want %d", len(got), len(want))
	}
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("missing key %q", k)
			continue
		}
		if g.TelegramHTML != w.TelegramHTML {
			t.Errorf("%s TelegramHTML mismatch:\n--- got ---\n%s\n--- want ---\n%s", k, g.TelegramHTML, w.TelegramHTML)
		}
		if g.MattermostText != w.MattermostText {
			t.Errorf("%s MattermostText mismatch:\n--- got ---\n%s\n--- want ---\n%s", k, g.MattermostText, w.MattermostText)
		}
		if !slices.Equal(g.Buttons, w.Buttons) {
			t.Errorf("%s Buttons mismatch:\ngot:  %+v\nwant: %+v", k, g.Buttons, w.Buttons)
		}
	}
}
