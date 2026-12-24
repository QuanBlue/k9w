package alerts

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/rightsizing"
)

func TestDeletedPodAndStaleAutoscalerAreNotReported(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	gone := metav1.NewTime(now)
	observed := int64(1)
	cs := fake.NewClientset(
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "leaving", DeletionTimestamp: &gone}, Status: corev1.PodStatus{Phase: corev1.PodFailed}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "dead"}, Status: corev1.PodStatus{Phase: corev1.PodFailed}},
		&autoscalingv2.HorizontalPodAutoscaler{
			ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "stale", Generation: 2},
			Spec:       autoscalingv2.HorizontalPodAutoscalerSpec{MaxReplicas: 2},
			Status:     autoscalingv2.HorizontalPodAutoscalerStatus{CurrentReplicas: 2, ObservedGeneration: &observed},
		},
	)
	st := DefaultSettings()
	for k, r := range st.Rules {
		r.Enabled = k == KindPodFailed || k == KindHPAMaxed
		st.Rules[k] = r
	}
	found, failed := checker{cluster: "prod", cs: cs, now: now}.collect(t.Context(), st)
	if len(failed) != 0 || len(found) != 1 || found[0].Name != "dead" {
		t.Fatalf("found %+v, failed %v", found, failed)
	}
}

func TestPendingPodSinceItsSchedulingCondition(t *testing.T) {
	created := metav1.NewTime(time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC))
	later := metav1.NewTime(created.Add(time.Hour))
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "p", CreationTimestamp: created},
		Status: corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{
			{Type: corev1.PodReady, Status: corev1.ConditionFalse, Reason: "Unready", LastTransitionTime: metav1.NewTime(later.Add(time.Hour))},
			{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "no nodes", LastTransitionTime: later},
		}},
	}
	var got []Finding
	var since []time.Time
	checkWaitingPod(p, func(f Finding, at time.Time) { got, since = append(got, f), append(since, at) })
	if len(got) != 1 || !strings.Contains(got[0].Detail, "Unschedulable") || !since[0].Equal(later.Time) {
		t.Fatalf("findings %+v since %v", got, since)
	}
}

func TestRolloutWithoutUpdateTimeCountsFromItsTransition(t *testing.T) {
	down := metav1.NewTime(time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC))
	moved := metav1.NewTime(down.Add(time.Hour))
	d := &appsv1.Deployment{Status: appsv1.DeploymentStatus{Conditions: []appsv1.DeploymentCondition{
		{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse, LastTransitionTime: down},
		{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue, Reason: "ReplicaSetUpdated", LastTransitionTime: moved},
	}}}
	if got := deploymentUnavailableSince(d); !got.Equal(moved.Time) {
		t.Fatalf("since = %v, want %v", got, moved)
	}
}

func TestFailedJobUsesCompletionTimeAndDefaultDetail(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	done := metav1.NewTime(now.Add(-time.Hour))
	cs := fake.NewClientset(&batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: "a", Name: "j"},
		Status: batchv1.JobStatus{CompletionTime: &done, Conditions: []batchv1.JobCondition{
			{Type: batchv1.JobSuspended, Status: corev1.ConditionTrue},
			{Type: batchv1.JobFailed, Status: corev1.ConditionTrue},
		}},
	})
	var got []string
	err := checker{cs: cs, now: now}.collectFailedJobs(t.Context(), func(kind, ns, name, detail string) { got = append(got, kind+" "+ns+"/"+name+" "+detail) })
	if err != nil || len(got) != 1 || got[0] != KindJobFailed+" a/j Job Failed" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestCronJobsThatCannotBeJudgedAreNotMissed(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	old := metav1.NewTime(now.Add(-48 * time.Hour))
	bad := "Nowhere/City"
	job := func(schedule string, created metav1.Time, zone *string) *batchv1.CronJob {
		return &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: created}, Spec: batchv1.CronJobSpec{Schedule: schedule, TimeZone: zone}}
	}
	utc := "UTC"
	for name, j := range map[string]*batchv1.CronJob{
		"unparsable schedule": job("nonsense", old, &utc),
		"unknown time zone":   job("* * * * *", old, &bad),
		"no start time":       job("* * * * *", metav1.Time{}, &utc),
		"never fires":         job("0 0 30 2 *", old, &utc),
		// The last leap day the library can still see: the next one is beyond its horizon.
		"fires once only": job("0 0 29 2 *", metav1.NewTime(time.Date(2096, 1, 1, 0, 0, 0, 0, time.UTC)), &utc),
	} {
		if got := missedCronJob(j, now, time.Minute); got != "" {
			t.Errorf("%s: reported %q", name, got)
		}
	}
	if got := missedCronJob(job("0 * * * *", old, &utc), now, time.Minute); got != "no Jobs scheduled since creation" {
		t.Errorf("hourly job: %q", got)
	}
}

func TestForecastIgnoresUnusableSamples(t *testing.T) {
	stat := func(name string, v float64, labels map[string]string) rightsizing.Sample {
		l := map[string]string{"k9w_forecast_stat": name}
		for k, val := range labels {
			l[k] = val
		}
		return rightsizing.Sample{Labels: l, Value: v}
	}
	node := map[string]string{"instance": "10.0.0.8:9100", "mountpoint": "/"}
	pvc := map[string]string{"namespace": "a", "persistentvolumeclaim": "v"}
	q := func(_ context.Context, expr string) ([]rightsizing.Sample, error) {
		if strings.Contains(expr, "kubelet_volume") {
			// No usage sample: the volume is left out.
			return []rightsizing.Sample{stat("hours", 2, pvc), stat("rate", 1, pvc), stat("unknown", 1, pvc)}, nil
		}
		return []rightsizing.Sample{
			stat("hours", math.NaN(), node),
			stat("used", math.Inf(1), node),
			stat("hours", 1, map[string]string{"instance": "nomount"}),
			stat("hours", 1, map[string]string{"mountpoint": "/nowhere"}),
			stat("hours", 0.4, node), stat("used", 90, node), stat("rate", 2, node),
			// A filesystem that is not filling.
			stat("hours", 1, map[string]string{"instance": "b", "mountpoint": "/x"}),
		}, nil
	}
	got, err := checker{metrics: q}.collectDiskForecast(t.Context(), Rule{Enabled: true, Threshold: 24}, Rule{})
	if err != nil || len(got) != 1 || got[0].Name != "10.0.0.8" || got[0].Detail != "/: full in ~0.4 h (90% used, +2%/h)" {
		t.Fatalf("findings %+v, %v", got, err)
	}

	// The second query fails, or returns more than can be judged.
	for name, tc := range map[string]struct {
		samples []rightsizing.Sample
		err     error
	}{
		"node filesystem forecast: down": {err: errors.New("down")},
		"too many filesystem forecasts":  {samples: make([]rightsizing.Sample, 4*(forecastMaxSeries+1)+1)},
	} {
		q := func(_ context.Context, expr string) ([]rightsizing.Sample, error) {
			if strings.Contains(expr, "kubelet_volume") {
				return nil, nil
			}
			return tc.samples, tc.err
		}
		if _, err := (checker{metrics: q}).collectDiskForecast(t.Context(), Rule{Threshold: 24}, Rule{}); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	many := make([]rightsizing.Sample, forecastMaxSeries+1)
	for i := range many {
		many[i] = stat("hours", 1, map[string]string{"namespace": "a", "persistentvolumeclaim": strconv.Itoa(i)})
	}
	_, _, err = readForecasts(t.Context(), func(context.Context, string) ([]rightsizing.Sample, error) { return many, nil }, pvcForecastMetrics, Rule{Threshold: 24})
	if err == nil {
		t.Fatal("too many series accepted")
	}
}

func TestRecoveredClusterIsSilentAndUnexplainedOneHasADefault(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	c := checker{cluster: primaryID, clusterHealth: func() []ClusterHealth {
		return []ClusterHealth{
			{ID: "back", Status: clusters.StatusUnreachable, CheckedAt: now, LastErrorAt: now.Add(-time.Minute)},
			{ID: "mute", Status: clusters.StatusUnreachable},
		}
	}}
	st := DefaultSettings()
	r := st.Rules[KindClusterUnreachable]
	r.Enabled = true
	st.Rules[KindClusterUnreachable] = r
	b := st.Rules[KindBackupFailed]
	b.Enabled = false
	st.Rules[KindBackupFailed] = b
	var got []Finding
	c.collectSelf(t.Context(), st, nil, func(f Finding, _ time.Time) { got = append(got, f) }, map[string]string{})
	if len(got) != 1 || got[0].Name != "mute" || got[0].Detail != defaultUnreachableText {
		t.Fatalf("findings %+v", got)
	}
}

func TestForecastWithAnUnusableMetricsSourceFails(t *testing.T) {
	bad := errors.New("bad address")
	if _, err := (checker{metricsErr: bad}).collectDiskForecast(t.Context(), Rule{}, Rule{}); !errors.Is(err, bad) {
		t.Fatalf("err = %v", err)
	}
}

func TestOneCheckUpdatesTheOpenAlerts(t *testing.T) {
	e := newEnv(t, nil)
	now := e.clock.now()
	st := DefaultSettings()
	f := Finding{Kind: KindCrashLoop, Namespace: "web", Name: "a", Detail: "new"}
	twice := f
	twice.Detail = "second"
	rt := &runtime{
		Open:    map[string]*Open{f.key(): {Kind: f.Kind, Namespace: f.Namespace, Name: f.Name, Resolved: true, ResolvedAt: now, FirstSeen: now.Add(-time.Hour)}},
		Pending: map[string]time.Time{KindPodPending + "|a|p|i": now.Add(-time.Minute), KindOOM + "|a|q|i": now},
	}
	e.s.reconcile(rt, st, []Finding{f, twice}, map[string]string{KindPodPending: "forbidden"}, nil)
	o := rt.Open[f.key()]
	if o.Resolved || !o.Reset || !o.ResolvedAt.IsZero() || o.Detail != "new" {
		t.Fatalf("refired alert: %+v", o)
	}
	if _, kept := rt.Pending[KindPodPending+"|a|p|i"]; !kept || len(rt.Pending) != 1 {
		t.Fatalf("pending: %v", rt.Pending)
	}
}
