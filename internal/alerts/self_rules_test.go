package alerts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/rightsizing"
)

func TestClusterUnreachableFiresResolvesAndFansOutToSecondary(t *testing.T) {
	ctx := t.Context()
	var health []ClusterHealth
	e := webEnv(t, func(o *Options) {
		o.Now = nil
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: primaryID, DisplayName: "Primary", Primary: true},
				{ID: "prod", DisplayName: "Production"},
				{ID: "staging", DisplayName: "Staging"},
			}
		}
		o.ClusterHealth = func() []ClusterHealth { return health }
		o.BackupStatus = func(context.Context) (BackupStatus, error) {
			return BackupStatus{Configured: true, Scheduled: true, LastOKAt: time.Date(2026, 7, 1, 11, 0, 0, 0, time.UTC)}, nil
		}
	})
	e.s.now = e.clock.now
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetToken(ctx, "prod", testToken2, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetEnabled(ctx, "prod", true, "root"); err != nil {
		t.Fatal(err)
	}
	e.linkClusterGroup(t, primaryID, groupID, "Default Ops")
	e.linkClusterGroup(t, "prod", groupID2, "Prod Ops")

	st := DefaultSettings()
	downAt := e.clock.now()
	health = []ClusterHealth{
		{ID: primaryID, DisplayName: "Primary", Primary: true, Status: clusters.StatusOK, CheckedAt: downAt},
		{
			ID:               "prod",
			DisplayName:      "Production",
			Status:           clusters.StatusUnreachable,
			LastError:        `GET https://admin:supersecret@api.prod.internal:6443/readyz failed: User "system:serviceaccount:k9w:k9w" Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig ` + strings.Repeat("detail ", 40),
			LastErrorAt:      downAt,
			CheckedAt:        downAt,
			UnreachableSince: downAt,
		},
		{ID: "staging", DisplayName: "Staging", Status: clusters.StatusUnknown},
	}

	// Below threshold (4m < 5m): nothing fires.
	e.clock.add(4 * time.Minute)
	e.s.check(ctx, primaryID, st)
	e.clock.add(30 * time.Second)
	e.s.flush(ctx, primaryID, st, 0)
	if m := e.tg.messages(); len(m) != 0 {
		t.Fatalf("fired before 5m threshold: %+v", m)
	}

	// At 5m+: opens and fires on BOTH primary's channel and prod's own channel.
	e.clock.add(30 * time.Second)
	e.s.check(ctx, primaryID, st)
	e.clock.add(3 * time.Minute)
	e.s.flush(ctx, primaryID, st, 0)

	msgs := e.tg.messages()
	if len(msgs) != 2 {
		t.Fatalf("expected 2 firing messages (primary + prod), got %d: %+v", len(msgs), msgs)
	}
	var primaryMsg, prodMsg *sentMessage
	for i := range msgs {
		switch msgs[i].Chat {
		case groupID:
			primaryMsg = &msgs[i]
		case groupID2:
			prodMsg = &msgs[i]
		}
	}
	if primaryMsg == nil || prodMsg == nil {
		t.Fatalf("missing primary or prod delivery: %+v", msgs)
	}
	for label, m := range map[string]*sentMessage{"primary": primaryMsg, "prod": prodMsg} {
		if !strings.Contains(m.Text, "Cluster unreachable") || !strings.Contains(m.Text, "<b>prod</b>") {
			t.Fatalf("%s message text: %s", label, m.Text)
		}
		for _, leaked := range []string{"supersecret", "system:serviceaccount", "eyJhbGciOi"} {
			if strings.Contains(m.Text, leaked) {
				t.Fatalf("%s message leaked %q: %s", label, leaked, m.Text)
			}
		}
		hasClustersLink := false
		for _, b := range m.Buttons {
			if b.URL == "https://k9w.example.com/ns/_/admin/clusters" {
				hasClustersLink = true
			}
		}
		if !hasClustersLink {
			t.Fatalf("%s message missing Admin > Clusters link button: %+v", label, m.Buttons)
		}
	}
	if !strings.Contains(primaryMsg.Text, "[default]") || !strings.Contains(prodMsg.Text, "[prod]") {
		t.Fatalf("cluster tags wrong: primary=%s prod=%s", primaryMsg.Text, prodMsg.Text)
	}
	// Secondary cluster's own delivery log recorded the alert.
	prodView, err := e.s.View(ctx, "prod")
	if err != nil || len(prodView.Deliveries) != 1 || prodView.Deliveries[0].Kind != KindClusterUnreachable || prodView.Deliveries[0].State != "firing" {
		t.Fatalf("prod delivery log: err=%v deliveries=%+v", err, prodView.Deliveries)
	}

	// Secondary cluster's own check() must not evaluate primary-only rules.
	e.s.check(ctx, "prod", st)
	prodView, _ = e.s.View(ctx, "prod")
	if prodView.Open != 0 || prodView.Status.RuleErrors[KindBackupFailed] != "" {
		t.Fatalf("secondary check ran primary-only rules: open=%d errs=%+v", prodView.Open, prodView.Status.RuleErrors)
	}

	// Refresh LastSeen while still down, then recover (StatusOK, CheckedAt > LastErrorAt,
	// historical LastError retained).
	e.s.check(ctx, primaryID, st)
	recoveredAt := e.clock.now()
	health[1].Status = clusters.StatusOK
	health[1].CheckedAt = recoveredAt
	health[1].UnreachableSince = time.Time{}

	beforeResolve := len(e.tg.messages())
	e.s.check(ctx, primaryID, st)
	e.s.flush(ctx, primaryID, st, 0)
	if len(e.tg.messages()) != beforeResolve {
		t.Fatal("resolved too early before ResolveAfter")
	}

	// The resolution goes out with the group's next flush.
	e.clock.add(groupInterval)
	e.s.check(ctx, primaryID, st)
	e.s.flush(ctx, primaryID, st, 0)

	after := e.tg.messages()[beforeResolve:]
	if len(after) != 2 {
		t.Fatalf("expected 2 resolved messages (primary + prod), got %d: %+v", len(after), after)
	}
	seenChats := map[int64]bool{}
	for _, m := range after {
		if !strings.Contains(m.Text, "✅") || !strings.Contains(m.Text, "Resolved: Cluster unreachable") {
			t.Fatalf("unexpected resolved message: %+v", m)
		}
		seenChats[m.Chat] = true
	}
	if !seenChats[groupID] || !seenChats[groupID2] {
		t.Fatalf("resolved not sent to both chats: %+v", seenChats)
	}
	v, _ := e.s.View(ctx, primaryID)
	if v.Open != 0 {
		t.Fatalf("expected 0 open alerts after resolution, got %d", v.Open)
	}
}

func TestClusterUnreachableFirstSeenAndPrimaryDown(t *testing.T) {
	ctx := t.Context()
	health := []ClusterHealth{
		{
			ID:        primaryID,
			Primary:   true,
			Status:    clusters.StatusUnreachable,
			LastError: "cannot reach the server: refused",
		},
	}
	e := newEnv(t, func(o *Options) {
		o.Client = func(string) (kubernetes.Interface, error) { return nil, errors.New("apiserver down") }
		o.ClusterHealth = func() []ClusterHealth { return health }
		o.BackupStatus = func(context.Context) (BackupStatus, error) {
			return BackupStatus{Configured: true, Scheduled: false}, nil
		}
	})
	e.linkGroup(t)
	st := DefaultSettings()

	// Without UnreachableSince, pending tracks first observation for 5m.
	e.s.check(ctx, primaryID, st)
	e.clock.add(4 * time.Minute)
	e.s.check(ctx, primaryID, st)
	e.s.flush(ctx, primaryID, st, groupID)
	if len(e.tg.messages()) != 0 {
		t.Fatal("fired before first-seen wait elapsed")
	}

	e.clock.add(time.Minute)
	e.s.check(ctx, primaryID, st)
	e.clock.add(3 * time.Minute)
	e.s.flush(ctx, primaryID, st, groupID)
	msgs := e.tg.messages()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "Cluster unreachable") || !strings.Contains(msgs[0].Text, "<b>default</b>") {
		t.Fatalf("primary unreachable alert: %+v", msgs)
	}
}

func TestForecastAndBackupChecksRunWithoutKubernetesClient(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, func(o *Options) {
		o.Client = func(string) (kubernetes.Interface, error) {
			return nil, errors.New("apiserver down")
		}
		o.ForecastMetrics = func(string) (rightsizing.Query, error) {
			return func(context.Context, string) ([]rightsizing.Sample, error) {
				return nil, errors.New("metrics server did not answer")
			}, nil
		}
		o.BackupStatus = func(context.Context) (BackupStatus, error) {
			return BackupStatus{Configured: true, LastFailed: true}, nil
		}
	})
	st, err := e.s.Settings(ctx, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	e.s.check(ctx, primaryID, st)
	rt, err := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if err != nil {
		t.Fatal(err)
	}
	ruleErrors := rt.Status.RuleErrors
	if ruleErrors[KindRolloutStuck] != "no Kubernetes client" ||
		!strings.Contains(ruleErrors[KindDiskFillForecast], "metrics server did not answer") ||
		ruleErrors[KindBackupFailed] != "" {
		t.Fatalf("rule errors: %v", ruleErrors)
	}
	backup := Finding{Kind: KindBackupFailed, Name: backupAlertName}
	if o := rt.Open[backup.key()]; o == nil || o.Resolved {
		t.Fatalf("backup alert not open: %+v", o)
	}
}

func TestClusterUnreachableDeduplicatesSharedChat(t *testing.T) {
	ctx := t.Context()
	downAt := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	e := webEnv(t, func(o *Options) {
		o.Now = nil
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: primaryID, DisplayName: "Primary", Primary: true},
				{ID: "prod", DisplayName: "Production"},
			}
		}
		o.ClusterHealth = func() []ClusterHealth {
			return []ClusterHealth{
				{ID: "prod", Status: clusters.StatusUnreachable, LastError: "timeout", LastErrorAt: downAt, CheckedAt: downAt, UnreachableSince: downAt},
			}
		}
		o.BackupStatus = func(context.Context) (BackupStatus, error) {
			return BackupStatus{Configured: true}, nil
		}
	})
	e.s.now = e.clock.now
	if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetToken(ctx, "prod", testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetEnabled(ctx, "prod", true, "root"); err != nil {
		t.Fatal(err)
	}
	// Both clusters linked to the exact same groupID.
	e.linkClusterGroup(t, primaryID, groupID, "Shared Ops")
	e.linkClusterGroup(t, "prod", groupID, "Shared Ops")

	st := DefaultSettings()
	e.s.check(ctx, primaryID, st)
	e.clock.add(3 * time.Minute)
	e.s.flush(ctx, primaryID, st, 0)
	if len(e.tg.messages()) != 1 {
		t.Fatalf("expected 1 deduplicated message for shared chat, got %d", len(e.tg.messages()))
	}
}

func TestBackupFailedFailureStaleNotConfiguredAndResolves(t *testing.T) {
	ctx := t.Context()

	t.Run("not configured via nil option and View()", func(t *testing.T) {
		e := newEnv(t, nil)
		e.linkGroup(t)
		// View reports "backups are not configured" even before any check runs.
		v, err := e.s.View(ctx, primaryID)
		if err != nil || v.Status.RuleErrors[KindBackupFailed] != "backups are not configured" {
			t.Fatalf("view ruleErrors: err=%v errs=%+v", err, v.Status.RuleErrors)
		}
		st := DefaultSettings()
		e.s.check(ctx, primaryID, st)
		e.clock.add(3 * time.Minute)
		e.s.flush(ctx, primaryID, st, groupID)
		if len(e.tg.messages()) != 0 {
			t.Fatalf("unconfigured backup fired alert: %+v", e.tg.messages())
		}
		rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
		if rt.Status.RuleErrors[KindBackupFailed] != "backups are not configured" {
			t.Fatalf("check ruleErrors: %+v", rt.Status.RuleErrors)
		}
	})

	t.Run("not configured via Configured=false", func(t *testing.T) {
		e := newEnv(t, func(o *Options) {
			o.BackupStatus = func(context.Context) (BackupStatus, error) {
				return BackupStatus{Configured: false}, nil
			}
		})
		e.linkGroup(t)
		st := DefaultSettings()
		e.s.check(ctx, primaryID, st)
		e.clock.add(3 * time.Minute)
		e.s.flush(ctx, primaryID, st, groupID)
		rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
		if len(e.tg.messages()) != 0 || rt.Status.RuleErrors[KindBackupFailed] != "backups are not configured" {
			t.Fatalf("Configured=false: msgs=%d errs=%+v", len(e.tg.messages()), rt.Status.RuleErrors)
		}
	})

	t.Run("last run failed scrubs credentials and sends only to primary", func(t *testing.T) {
		var bs BackupStatus
		e := webEnv(t, func(o *Options) {
			o.Now = nil
			o.Clusters = func() []ClusterInfo {
				return []ClusterInfo{
					{ID: primaryID, DisplayName: "Primary", Primary: true},
					{ID: "prod", DisplayName: "Production"},
				}
			}
			o.BackupStatus = func(context.Context) (BackupStatus, error) { return bs, nil }
		})
		e.s.now = e.clock.now
		if err := e.s.SetToken(ctx, primaryID, testToken, "root"); err != nil {
			t.Fatal(err)
		}
		if err := e.s.SetToken(ctx, "prod", testToken2, "root"); err != nil {
			t.Fatal(err)
		}
		if err := e.s.SetEnabled(ctx, "prod", true, "root"); err != nil {
			t.Fatal(err)
		}
		e.linkClusterGroup(t, primaryID, groupID, "Default Ops")
		e.linkClusterGroup(t, "prod", groupID2, "Prod Ops")

		bs = BackupStatus{
			Configured: true,
			Scheduled:  true,
			LastFailed: true,
			LastAt:     e.clock.now().Add(-10 * time.Minute),
			LastError:  "put https://key:bucketsecret@s3.example.com/k9w: AccessDenied AKIAIOSFODNN7EXAMPLE secretAccessKey=wJalrXUtnFEMI/K7MDENG/bPxRfiCY X-Amz-Signature=deadbeef1234",
		}
		st := DefaultSettings()
		e.s.check(ctx, primaryID, st)
		e.clock.add(3 * time.Minute)
		e.s.flush(ctx, primaryID, st, 0)

		msgs := e.tg.messages()
		if len(msgs) != 1 || msgs[0].Chat != groupID {
			t.Fatalf("expected 1 message on primary channel only, got %+v", msgs)
		}
		if !strings.Contains(msgs[0].Text, "k9w backup failed") || !strings.Contains(msgs[0].Text, "AccessDenied") {
			t.Fatalf("backup failed message: %s", msgs[0].Text)
		}
		for _, secret := range []string{"bucketsecret", "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI", "deadbeef1234"} {
			if strings.Contains(msgs[0].Text, secret) {
				t.Fatalf("backup alert leaked %q: %s", secret, msgs[0].Text)
			}
		}
		hasBackupLink := false
		for _, b := range msgs[0].Buttons {
			if b.URL == "https://k9w.example.com/ns/_/admin/backup" {
				hasBackupLink = true
			}
		}
		if !hasBackupLink {
			t.Fatalf("missing Admin > Backup button: %+v", msgs[0].Buttons)
		}

		// Recovery resolves the alert.
		bs = BackupStatus{
			Configured: true,
			Scheduled:  true,
			LastFailed: false,
			LastOKAt:   e.clock.now(),
		}
		e.s.check(ctx, primaryID, st)
		// The resolution goes out with the group's next flush.
		e.clock.add(groupInterval)
		e.s.check(ctx, primaryID, st)
		e.s.flush(ctx, primaryID, st, 0)
		if m := last(t, e); !strings.Contains(m.Text, "✅") || !strings.Contains(m.Text, "Resolved: k9w backup failed") {
			t.Fatalf("expected resolved backup alert: %+v", m)
		}
	})

	t.Run("stale scheduled backup fires after threshold hours", func(t *testing.T) {
		var bs BackupStatus
		e := newEnv(t, func(o *Options) {
			o.BackupStatus = func(context.Context) (BackupStatus, error) { return bs, nil }
		})
		e.linkGroup(t)
		st := DefaultSettings()

		// 25h old (< 26h default): quiet.
		bs = BackupStatus{
			Configured: true,
			Scheduled:  true,
			LastOKAt:   e.clock.now().Add(-25 * time.Hour),
		}
		e.s.check(ctx, primaryID, st)
		e.clock.add(3 * time.Minute)
		e.s.flush(ctx, primaryID, st, groupID)
		if len(e.tg.messages()) != 0 {
			t.Fatalf("fired before 26h staleness threshold: %+v", e.tg.messages())
		}

		// 27h old (>= 26h): fires.
		e.clock.add(2 * time.Hour)
		e.s.check(ctx, primaryID, st)
		e.clock.add(3 * time.Minute)
		e.s.flush(ctx, primaryID, st, groupID)
		msgs := e.tg.messages()
		if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "k9w backup failed") || !strings.Contains(msgs[0].Text, "older than 26 hours") {
			t.Fatalf("stale backup alert: %+v", msgs)
		}
	})

	t.Run("scheduled with no successful backup yet waits threshold hours", func(t *testing.T) {
		e := newEnv(t, func(o *Options) {
			o.BackupStatus = func(context.Context) (BackupStatus, error) {
				return BackupStatus{Configured: true, Scheduled: true}, nil
			}
		})
		e.linkGroup(t)
		st := DefaultSettings()

		e.s.check(ctx, primaryID, st)
		e.clock.add(25 * time.Hour)
		e.s.check(ctx, primaryID, st)
		e.s.flush(ctx, primaryID, st, groupID)
		if len(e.tg.messages()) != 0 {
			t.Fatalf("fired before 26h grace on fresh install: %+v", e.tg.messages())
		}

		e.clock.add(time.Hour)
		e.s.check(ctx, primaryID, st)
		e.clock.add(3 * time.Minute)
		e.s.flush(ctx, primaryID, st, groupID)
		if msgs := e.tg.messages(); len(msgs) != 1 || !strings.Contains(msgs[0].Text, "no successful backup in the last 26 hours") {
			t.Fatalf("expected missing backup alert after 26h: %+v", msgs)
		}
	})

	t.Run("manual-only without schedule does not alert on age", func(t *testing.T) {
		e := newEnv(t, func(o *Options) {
			o.BackupStatus = func(context.Context) (BackupStatus, error) {
				return BackupStatus{Configured: true, Scheduled: false, LastOKAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)}, nil
			}
		})
		e.linkGroup(t)
		st := DefaultSettings()
		e.s.check(ctx, primaryID, st)
		e.clock.add(3 * time.Minute)
		e.s.flush(ctx, primaryID, st, groupID)
		if len(e.tg.messages()) != 0 {
			t.Fatalf("manual-only backup fired stale alert: %+v", e.tg.messages())
		}
	})

	t.Run("status read error records rule error", func(t *testing.T) {
		e := newEnv(t, func(o *Options) {
			o.BackupStatus = func(context.Context) (BackupStatus, error) {
				return BackupStatus{}, errors.New("store unavailable")
			}
		})
		e.linkGroup(t)
		st := DefaultSettings()
		e.s.check(ctx, primaryID, st)
		rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
		if !strings.Contains(rt.Status.RuleErrors[KindBackupFailed], "store unavailable") {
			t.Fatalf("expected status error in ruleErrors: %+v", rt.Status.RuleErrors)
		}
	})
}

func TestSelfAlertLinksAIHintsAndScrubbing(t *testing.T) {
	if got := alertPath(KindClusterUnreachable, []alertItem{{name: "prod"}}); got != pathAdminClusters {
		t.Fatalf("cluster-unreachable single path = %q", got)
	}
	if got := alertPath(KindClusterUnreachable, []alertItem{{name: "prod"}, {name: "staging"}}); got != pathAdminClusters {
		t.Fatalf("cluster-unreachable multi path = %q", got)
	}
	if got := alertPath(KindBackupFailed, []alertItem{{name: backupAlertName}}); got != pathAdminBackup {
		t.Fatalf("backup-failed path = %q", got)
	}

	q1, d1 := alertAnalysisPrompt(KindClusterUnreachable, []string{"prod: timeout"})
	if !strings.Contains(q1, "Admin > Clusters") || !strings.Contains(d1, "Cluster unreachable alert:") {
		t.Fatalf("cluster-unreachable prompt: q=%q d=%q", q1, d1)
	}
	q2, d2 := alertAnalysisPrompt(KindBackupFailed, []string{"object-storage: 403"})
	if !strings.Contains(q2, "Admin > Backup") || !strings.Contains(d2, "k9w backup failed alert:") {
		t.Fatalf("backup-failed prompt: q=%q d=%q", q2, d2)
	}

	cases := []struct {
		in     string
		forbid []string
		want   string
	}{
		{
			in:     `pods is forbidden: User "k9w:install:monitoring" cannot list`,
			forbid: []string{"k9w:install:monitoring", `User "`},
			want:   "pods is forbidden: cannot list",
		},
		{
			in:     "identity system:serviceaccount:k9w:k9w denied with Basic dXNlcjpwYXNz",
			forbid: []string{"system:serviceaccount:k9w:k9w", "dXNlcjpwYXNz"},
		},
		{
			in:     "https://ak:sk@s3.local/b?X-Amz-Credential=AKIAIOSFODNN7EXAMPLE&X-Amz-Signature=abcdef0123",
			forbid: []string{"ak:sk", "AKIAIOSFODNN7EXAMPLE", "abcdef0123"},
		},
		{
			in:   strings.Repeat("x", 250),
			want: strings.Repeat("x", 200) + "…",
		},
	}
	for _, tc := range cases {
		got := scrubAlertError(tc.in)
		for _, f := range tc.forbid {
			if strings.Contains(got, f) {
				t.Errorf("scrubAlertError(%q) = %q still contains %q", tc.in, got, f)
			}
		}
		if tc.want != "" && got != tc.want {
			t.Errorf("scrubAlertError(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
