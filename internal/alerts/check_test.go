package alerts

import (
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestNewAlertRules(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) metav1.Time { return metav1.NewTime(now.Add(-d)) }
	meta := metav1.ObjectMeta{Name: "sample", Namespace: "prod", CreationTimestamp: ago(48 * time.Hour), UID: "sample-uid"}
	clusterMeta := metav1.ObjectMeta{Name: "sample"}
	three, deadline := int32(3), int64(600)
	utc := "UTC"
	deployment := func(age time.Duration) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: meta, Spec: appsv1.DeploymentSpec{Replicas: &three},
			Status: appsv1.DeploymentStatus{AvailableReplicas: 2, Conditions: []appsv1.DeploymentCondition{{
				Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse, LastTransitionTime: ago(age),
			}}},
		}
	}
	statefulSet := &appsv1.StatefulSet{
		ObjectMeta: meta, Spec: appsv1.StatefulSetSpec{Replicas: &three},
		Status: appsv1.StatefulSetStatus{ReadyReplicas: 2},
	}
	daemonSet := &appsv1.DaemonSet{
		ObjectMeta: meta, Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 3, NumberUnavailable: 1},
	}
	job := func(age time.Duration) *batchv1.Job {
		m := meta
		m.OwnerReferences = []metav1.OwnerReference{{Kind: "CronJob", Name: "nightly"}}
		return &batchv1.Job{ObjectMeta: m, Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{
			Type: batchv1.JobFailed, Status: corev1.ConditionTrue, LastTransitionTime: ago(age),
			Reason: "BackoffLimitExceeded", Message: strings.Repeat("retry limit ", 30),
		}}}}
	}
	cronJob := func(age time.Duration) *batchv1.CronJob {
		last := ago(age)
		return &batchv1.CronJob{
			ObjectMeta: meta,
			Spec:       batchv1.CronJobSpec{Schedule: "0 * * * *", TimeZone: &utc, StartingDeadlineSeconds: &deadline},
			Status:     batchv1.CronJobStatus{LastScheduleTime: &last},
		}
	}
	imagePull := &corev1.Pod{ObjectMeta: meta, Status: corev1.PodStatus{
		Phase: corev1.PodPending, InitContainerStatuses: []corev1.ContainerStatus{{
			Name: "init", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "InvalidImageName"}},
		}},
	}}
	podPending := func(age time.Duration) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: meta, Status: corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{{
			Type: corev1.PodScheduled, Status: corev1.ConditionFalse, LastTransitionTime: ago(age),
			Reason: "Unschedulable", Message: "Insufficient cpu",
		}}}}
	}
	node := func(status corev1.ConditionStatus) *corev1.Node {
		return &corev1.Node{ObjectMeta: clusterMeta, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{
			{Type: corev1.NodeMemoryPressure, Status: status}, {Type: corev1.NodePIDPressure, Status: status},
			{Type: corev1.NodeDiskPressure, Status: corev1.ConditionFalse},
		}}}
	}
	hpa := func(lastScale *metav1.Time) *autoscalingv2.HorizontalPodAutoscaler {
		return &autoscalingv2.HorizontalPodAutoscaler{
			ObjectMeta: meta, Spec: autoscalingv2.HorizontalPodAutoscalerSpec{MaxReplicas: 3},
			Status: autoscalingv2.HorizontalPodAutoscalerStatus{CurrentReplicas: 3, LastScaleTime: lastScale},
		}
	}
	claim := func(age time.Duration) *corev1.PersistentVolumeClaim {
		m := meta
		m.CreationTimestamp = ago(age)
		return &corev1.PersistentVolumeClaim{ObjectMeta: m, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}}
	}
	for _, tc := range []struct {
		kind, resource, detail string
		firing, quiet          k8sruntime.Object
		clusterScoped          bool
		firstSeen              bool
	}{
		{KindWorkloadUnavailable, "deployments", "2/3 ready", deployment(10 * time.Minute), deployment(9 * time.Minute), false, false},
		{KindWorkloadUnavailable, "statefulsets", "2/3 ready", statefulSet, statefulSet, false, true},
		{KindWorkloadUnavailable, "daemonsets", "2/3 ready", daemonSet, daemonSet, false, true},
		{KindJobFailed, "jobs", "CronJob nightly: BackoffLimitExceeded: retry limit", job(time.Hour), job(25 * time.Hour), false, false},
		{KindCronJobMissed, "cronjobs", "last scheduled at", cronJob(3 * time.Hour), cronJob(2 * time.Hour), false, false},
		{KindImagePull, "pods", "container init: InvalidImageName", imagePull, imagePull, false, true},
		{KindPodPending, "pods", "Unschedulable: Insufficient cpu", podPending(15 * time.Minute), podPending(14 * time.Minute), false, false},
		{KindNodePressure, "nodes", "MemoryPressure, PIDPressure", node(corev1.ConditionTrue), node(corev1.ConditionUnknown), true, false},
		{KindHPAMaxed, "horizontalpodautoscalers", "3 replicas (maximum 3)", hpa(new(ago(30 * time.Minute))), hpa(new(ago(29 * time.Minute))), false, false},
		{KindHPAMaxed, "horizontalpodautoscalers", "3 replicas (maximum 3)", hpa(nil), hpa(nil), false, true},
		{KindPVCPending, "persistentvolumeclaims", "phase Pending", claim(10 * time.Minute), claim(9 * time.Minute), false, false},
	} {
		name := tc.kind + "/" + tc.resource
		if tc.firstSeen {
			name += "/first-seen"
		}
		t.Run(name, func(t *testing.T) {
			rule := DefaultSettings().Rules[tc.kind]
			rule.Enabled = true
			for _, scenario := range []struct {
				name      string
				object    k8sruntime.Object
				wait      time.Duration
				exclude   bool
				forbidden bool
				wantAlert bool
			}{
				{name: "fires", object: tc.firing, wait: time.Duration(rule.Threshold) * time.Minute, wantAlert: true},
				{name: "below threshold or healthy", object: tc.quiet},
				{name: "namespace excluded", object: tc.firing, wait: time.Duration(rule.Threshold) * time.Minute, exclude: true, wantAlert: tc.clusterScoped},
				{name: "list forbidden", object: tc.firing, forbidden: true},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					config := rule
					if scenario.exclude {
						config.Include = []string{meta.Namespace}
						config.Exclude = []string{meta.Namespace}
					}
					st := Settings{Rules: map[string]Rule{tc.kind: config}}
					cs := fake.NewClientset(scenario.object)
					if scenario.forbidden {
						cs.PrependReactor("list", tc.resource, func(k8stesting.Action) (bool, k8sruntime.Object, error) {
							return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: tc.resource}, "", errors.New("denied"))
						})
					}
					check := checker{cs: cs, now: now}
					svc := Service{now: func() time.Time { return check.now }}
					var rt runtime
					run := func() {
						found, failed := check.collect(t.Context(), st)
						if scenario.forbidden {
							if !strings.Contains(failed[tc.kind], "may not list these objects") {
								t.Fatalf("expected forbidden rule error, got %v", failed)
							}
						} else if len(failed) > 0 {
							t.Fatalf("unexpected rule errors: %v", failed)
						}
						svc.reconcile(&rt, st, found, failed, nil)
					}
					run()
					if tc.firstSeen {
						if len(rt.Open) != 0 {
							t.Fatal("opened before the first-seen threshold")
						}
						check.now = now.Add(scenario.wait)
						run()
					}
					if (len(rt.Open) == 1) != scenario.wantAlert || len(rt.Open) > 1 {
						t.Fatalf("open findings: %+v", rt.Open)
					}
					for _, o := range rt.Open {
						if !strings.HasPrefix(o.Detail, tc.detail) || len([]rune(o.Detail)) > 201 {
							t.Fatalf("detail %q should start with %q and be clipped", o.Detail, tc.detail)
						}
					}
				})
			}
		})
	}
}

func TestDeploymentRolloutGrace(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	desired := int32(3)
	deploy := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "prod", Generation: 2},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status: appsv1.DeploymentStatus{ObservedGeneration: 2, AvailableReplicas: 2, Conditions: []appsv1.DeploymentCondition{
			{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionFalse, LastTransitionTime: metav1.NewTime(now.Add(-time.Hour))},
			{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue, Reason: "ReplicaSetUpdated", LastUpdateTime: metav1.NewTime(now.Add(-time.Minute))},
		}},
	}
	for _, tc := range []struct {
		name   string
		mutate func(*appsv1.Deployment)
		fire   bool
	}{
		{"recent rollout", func(*appsv1.Deployment) {}, false},
		{"stuck rollout", func(d *appsv1.Deployment) {
			d.Status.Conditions[1].LastUpdateTime = metav1.NewTime(now.Add(-time.Hour))
		}, true},
		{"completed rollout with recent update", func(d *appsv1.Deployment) {
			d.Status.Conditions[1].Reason = "NewReplicaSetAvailable"
		}, true},
		{"paused", func(d *appsv1.Deployment) { d.Spec.Paused = true }, false},
		{"scaled to zero", func(d *appsv1.Deployment) { d.Spec.Replicas = new(int32) }, false},
		{"new generation", func(d *appsv1.Deployment) { d.Generation++ }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := deploy.DeepCopy()
			tc.mutate(d)
			st := Settings{Rules: map[string]Rule{KindWorkloadUnavailable: {Enabled: true, Threshold: 10}}}
			found, failed := (checker{cs: fake.NewClientset(d), now: now}).collect(t.Context(), st)
			if (len(found) == 1) != tc.fire || len(failed) > 0 {
				t.Fatalf("findings %+v, errors %v", found, failed)
			}
		})
	}
}

func TestMissedCronJobCalendar(t *testing.T) {
	// The second expected start after Friday falls on the first day of daylight saving time.
	friday := metav1.NewTime(time.Date(2026, 3, 6, 13, 0, 0, 0, time.UTC))
	due := time.Date(2026, 3, 8, 12, 40, 0, 0, time.UTC)
	job := &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "daily", Namespace: "prod", CreationTimestamp: friday},
		Spec: batchv1.CronJobSpec{
			Schedule: "0 8 * * *", TimeZone: new("America/New_York"), StartingDeadlineSeconds: new(int64(600)),
		},
	}
	for _, last := range []*metav1.Time{nil, &friday} {
		job.Status.LastScheduleTime = last
		if detail := missedCronJob(job, due.Add(-time.Second), 30*time.Minute); detail != "" {
			t.Fatalf("fired before deadline: %s", detail)
		}
		if detail := missedCronJob(job, due, 30*time.Minute); detail == "" {
			t.Fatal("did not fire after two starts and deadline slack")
		}
	}
	job.Spec.Suspend = new(true)
	st := Settings{Rules: map[string]Rule{KindCronJobMissed: {Enabled: true, Threshold: 30}}}
	found, failed := (checker{cs: fake.NewClientset(job), now: due}).collect(t.Context(), st)
	if len(found) > 0 || len(failed) > 0 {
		t.Fatalf("suspended CronJob: findings %v, errors %v", found, failed)
	}
}

func TestPodAndNodeRulesSharePaginatedLists(t *testing.T) {
	cs := fake.NewClientset()
	for _, resource := range []string{"pods", "nodes"} {
		cs.PrependReactor("list", resource, func(a k8stesting.Action) (bool, k8sruntime.Object, error) {
			opts := a.(k8stesting.ListActionImpl).GetListOptions()
			if opts.Limit != listPage {
				t.Errorf("%s limit = %d", resource, opts.Limit)
			}
			var meta metav1.ListMeta
			if opts.Continue == "" {
				meta.Continue = "next"
			} else if opts.Continue != "next" {
				t.Errorf("%s continuation = %q", resource, opts.Continue)
			}
			if resource == "pods" {
				return true, &corev1.PodList{ListMeta: meta}, nil
			}
			return true, &corev1.NodeList{ListMeta: meta}, nil
		})
	}
	st := Settings{Rules: map[string]Rule{}}
	check := checker{cs: cs}
	check.collect(t.Context(), st)
	if len(cs.Actions()) > 0 {
		t.Fatalf("disabled rules made requests: %v", cs.Actions())
	}
	for _, kind := range []string{KindCrashLoop, KindOOM, KindPodFailed, KindImagePull, KindPodPending, KindNodeNotReady, KindNodePressure} {
		st.Rules[kind] = DefaultSettings().Rules[kind]
	}
	check.collect(t.Context(), st)
	counts := map[string]int{}
	for _, call := range cs.Actions() {
		counts[call.GetResource().Resource]++
	}
	if !maps.Equal(counts, map[string]int{"pods": 2, "nodes": 2}) {
		t.Fatalf("calls per resource: %v", counts)
	}
	for _, resource := range []string{"pods", "nodes"} {
		cs.PrependReactor("list", resource, func(k8stesting.Action) (bool, k8sruntime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: resource}, "", errors.New("denied"))
		})
	}
	_, failed := check.collect(t.Context(), st)
	for kind := range st.Rules {
		if !strings.Contains(failed[kind], "may not list these objects") {
			t.Errorf("%s error: %q", kind, failed[kind])
		}
	}
}

func TestImagePullFirstSeenTracksIndividualContainers(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	svc := Service{now: func() time.Time { return now }}
	st := Settings{Rules: map[string]Rule{KindImagePull: {Enabled: true, Threshold: 5}, KindPodPending: {Enabled: true, Threshold: 15}}}
	var rt runtime
	waiting := func(name, reason string) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}}
	}
	run := func(statuses ...corev1.ContainerStatus) {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "prod", CreationTimestamp: metav1.NewTime(now.Add(-time.Hour))},
			Status:     corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: statuses},
		}
		found, failed := (checker{cs: fake.NewClientset(pod), now: now}).collect(t.Context(), st)
		svc.reconcile(&rt, st, found, failed, nil)
	}
	run(waiting("first", "ErrImagePull"))
	now = now.Add(4 * time.Minute)
	run(waiting("first", "ImagePullBackOff"), waiting("second", "ErrImagePull"))
	now = now.Add(time.Minute)
	run(waiting("second", "ImagePullBackOff"))
	if len(rt.Open) > 0 {
		t.Fatalf("a different container or Pending fired early: %v", rt.Open)
	}

	// The timer survives storing and reloading the cluster's runtime.
	data, err := json.Marshal(rt)
	if err != nil {
		t.Fatal(err)
	}
	rt = runtime{}
	if err := json.Unmarshal(data, &rt); err != nil {
		t.Fatal(err)
	}
	now = now.Add(4 * time.Minute)
	run(waiting("second", "ImagePullBackOff"))
	if o := rt.Open["image-pull|prod|app"]; len(rt.Open) != 1 || o == nil || !strings.Contains(o.Detail, "second") {
		t.Fatalf("expected the second container to be open: %v", rt.Open)
	}
}

func TestNormaliseOldAlertRules(t *testing.T) {
	var st Settings
	if err := json.Unmarshal([]byte(`{"rules":{"crashloop":{"enabled":false,"include":["prod"],"exclude":["dev"]},"podfailed":{"enabled":true,"threshold":42}}}`), &st); err != nil {
		t.Fatal(err)
	}
	got := st.normalise()
	if len(got.Rules) != len(Kinds) || got.Rules[KindCrashLoop].Enabled ||
		!got.Rules[KindCrashLoop].matches("prod") || got.Rules[KindCrashLoop].matches("dev") ||
		got.Rules[KindPodFailed].Threshold != 42 {
		t.Fatalf("old settings changed: %+v", got.Rules)
	}
	for _, tc := range []struct {
		kind      string
		enabled   bool
		threshold int
	}{
		{KindWorkloadUnavailable, true, 10}, {KindJobFailed, true, 0}, {KindCronJobMissed, false, 30},
		{KindImagePull, true, 5}, {KindPodPending, true, 15}, {KindNodePressure, true, 0},
		{KindHPAMaxed, false, 30}, {KindPVCPending, true, 10},
		{KindRolloutStuck, true, 0}, {KindServiceNoEndpoints, true, 5}, {KindDiskFillForecast, false, 24},
	} {
		r := got.Rules[tc.kind]
		if r.Enabled != tc.enabled || r.Threshold != tc.threshold {
			t.Errorf("%s default = %+v", tc.kind, r)
		}
		if tc.threshold > 0 {
			for _, limit := range []int{-1, 1441} {
				invalid := got
				invalid.Rules = maps.Clone(got.Rules)
				invalid.Rules[tc.kind] = Rule{Enabled: true, Threshold: limit}
				if _, err := invalid.Validate(); !errors.Is(err, ErrInvalid) {
					t.Errorf("%s accepted threshold %d: %v", tc.kind, limit, err)
				}
			}
		}
	}
}
