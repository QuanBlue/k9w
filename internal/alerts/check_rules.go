package alerts

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"
	"time"

	"github.com/robfig/cron/v3"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

func conditionDetail(reason, message string) string {
	if reason != "" && message != "" {
		return reason + ": " + message
	}
	return reason + message
}

func checkWaitingPod(p *corev1.Pod, add func(Finding, time.Time)) {
	if p.Status.Phase == corev1.PodFailed || p.Status.Phase == corev1.PodSucceeded {
		return
	}
	imagePull := false
	for _, statuses := range [][]corev1.ContainerStatus{p.Status.InitContainerStatuses, p.Status.ContainerStatuses, p.Status.EphemeralContainerStatuses} {
		for _, status := range statuses {
			if w := status.State.Waiting; w != nil {
				switch w.Reason {
				case "ImagePullBackOff", "ErrImagePull", "InvalidImageName":
					imagePull = true
					add(Finding{
						Kind: KindImagePull, Namespace: p.Namespace, Name: p.Name, Node: p.Spec.NodeName,
						Detail:   fmt.Sprintf("container %s: %s", status.Name, conditionDetail(w.Reason, w.Message)),
						Instance: fmt.Sprintf("%s|%s|%x", p.UID, status.Name, sha256.Sum256([]byte(status.Image))),
					}, time.Time{}) // ContainerStateWaiting has no transition time.
				}
			}
		}
	}
	if imagePull || p.Status.Phase != corev1.PodPending {
		return
	}
	detail, since := "phase Pending", p.CreationTimestamp.Time
	for _, cond := range p.Status.Conditions {
		if cond.Type != corev1.PodScheduled {
			continue
		}
		if text := conditionDetail(cond.Reason, cond.Message); text != "" {
			detail = text
		}
		if at := cond.LastTransitionTime.Time; cond.Status != corev1.ConditionTrue && at.After(since) {
			since = at
		}
		break
	}
	add(Finding{Kind: KindPodPending, Namespace: p.Namespace, Name: p.Name, Node: p.Spec.NodeName, Detail: detail, Instance: string(p.UID)}, since)
}

func (c checker) collectWorkloads(ctx context.Context, on func(string) bool, add func(kind, ns, name, detail string), addTimed func(Finding, time.Time), fail func(error, ...string)) {
	apps := c.cs.AppsV1()
	addWorkload := func(resource string, meta metav1.ObjectMeta, ready, desired int32, since time.Time) {
		addTimed(Finding{
			Kind: KindWorkloadUnavailable, Namespace: meta.Namespace, Name: meta.Name, Resource: resource,
			Detail: fmt.Sprintf("%d/%d ready", ready, desired), Instance: fmt.Sprintf("%s|%d", meta.UID, meta.Generation),
		}, since)
	}
	if err := pages(func(o metav1.ListOptions) (string, error) {
		l, err := apps.Deployments("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			d := &l.Items[i]
			if d.Spec.Paused || d.DeletionTimestamp != nil || d.Status.ObservedGeneration < d.Generation {
				continue
			}
			if on(KindRolloutStuck) {
				for _, cond := range d.Status.Conditions {
					if cond.Type == appsv1.DeploymentProgressing && cond.Status == corev1.ConditionFalse && cond.Reason == "ProgressDeadlineExceeded" {
						add(KindRolloutStuck, d.Namespace, d.Name, cond.Message)
						break
					}
				}
			}
			desired := desiredReplicas(d.Spec.Replicas)
			if on(KindWorkloadUnavailable) && desired > 0 && d.Status.AvailableReplicas < desired {
				addWorkload("deployments", d.ObjectMeta, d.Status.AvailableReplicas, desired, deploymentUnavailableSince(d))
			}
		}
		return l.Continue, nil
	}); err != nil {
		fail(err, KindWorkloadUnavailable, KindRolloutStuck)
	}
	if !on(KindWorkloadUnavailable) {
		return
	}
	if err := pages(func(o metav1.ListOptions) (string, error) {
		l, err := apps.StatefulSets("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			s := &l.Items[i]
			desired := desiredReplicas(s.Spec.Replicas)
			if s.DeletionTimestamp == nil && s.Status.ObservedGeneration >= s.Generation && desired > 0 && s.Status.ReadyReplicas < desired {
				addWorkload("statefulsets", s.ObjectMeta, s.Status.ReadyReplicas, desired, time.Time{})
			}
		}
		return l.Continue, nil
	}); err != nil {
		fail(err, KindWorkloadUnavailable)
	}
	if err := pages(func(o metav1.ListOptions) (string, error) {
		l, err := apps.DaemonSets("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			d := &l.Items[i]
			if d.DeletionTimestamp == nil && d.Status.ObservedGeneration >= d.Generation && d.Status.NumberUnavailable > 0 {
				desired := d.Status.DesiredNumberScheduled
				addWorkload("daemonsets", d.ObjectMeta, max(0, desired-d.Status.NumberUnavailable), desired, time.Time{})
			}
		}
		return l.Continue, nil
	}); err != nil {
		fail(err, KindWorkloadUnavailable)
	}
}

func (c checker) collectServicesWithoutEndpoints(ctx context.Context, rule Rule, add func(Finding, time.Time)) error {
	var services []corev1.Service
	if err := pages(func(o metav1.ListOptions) (string, error) {
		l, err := c.cs.CoreV1().Services("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for _, svc := range l.Items {
			if svc.DeletionTimestamp == nil && svc.Spec.Type != corev1.ServiceTypeExternalName && len(svc.Spec.Selector) > 0 && rule.matches(svc.Namespace) {
				services = append(services, svc)
			}
		}
		return l.Continue, nil
	}); err != nil || len(services) == 0 {
		return err
	}

	type endpoints struct {
		total int
		ready bool
	}
	counts := make(map[string]endpoints)
	if err := pages(func(o metav1.ListOptions) (string, error) {
		o.LabelSelector = discoveryv1.LabelServiceName
		l, err := c.cs.DiscoveryV1().EndpointSlices("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for _, slice := range l.Items {
			if slice.DeletionTimestamp != nil || !rule.matches(slice.Namespace) {
				continue
			}
			key := slice.Namespace + "/" + slice.Labels[discoveryv1.LabelServiceName]
			count := counts[key]
			count.total += len(slice.Endpoints)
			for _, ep := range slice.Endpoints {
				// An unset Ready condition is treated as ready by EndpointSlice consumers.
				if ep.Conditions.Ready == nil || *ep.Conditions.Ready {
					count.ready = true
					break
				}
			}
			counts[key] = count
		}
		return l.Continue, nil
	}); err != nil {
		return err
	}
	for _, svc := range services {
		count := counts[svc.Namespace+"/"+svc.Name]
		if count.ready {
			continue
		}
		detail := "no pods match the selector"
		if count.total > 0 {
			detail = fmt.Sprintf("0 ready of %d", count.total)
		}
		add(Finding{
			Kind: KindServiceNoEndpoints, Namespace: svc.Namespace, Name: svc.Name,
			Detail: detail, Instance: fmt.Sprintf("%s|%s", svc.UID, labels.Set(svc.Spec.Selector)),
		}, time.Time{})
	}
	return nil
}

func desiredReplicas(replicas *int32) int32 {
	if replicas == nil {
		return 1 // Kubernetes defaults an omitted replica count to one.
	}
	return *replicas
}

func deploymentUnavailableSince(d *appsv1.Deployment) time.Time {
	var since, rolling time.Time
	for _, cond := range d.Status.Conditions {
		switch cond.Type {
		case appsv1.DeploymentAvailable:
			if cond.Status == corev1.ConditionFalse {
				since = cond.LastTransitionTime.Time
			}
		case appsv1.DeploymentProgressing:
			// A rollout can leave Available=False from an earlier revision. Give
			// the new rollout time from its most recent progress before alerting.
			if cond.Status == corev1.ConditionTrue && cond.Reason != "NewReplicaSetAvailable" {
				rolling = cond.LastUpdateTime.Time
				if rolling.IsZero() {
					rolling = cond.LastTransitionTime.Time
				}
			}
		}
	}
	if !since.IsZero() && rolling.After(since) {
		return rolling
	}
	return since
}

func (c checker) collectFailedJobs(ctx context.Context, add func(kind, ns, name, detail string)) error {
	return pages(func(o metav1.ListOptions) (string, error) {
		l, err := c.cs.BatchV1().Jobs("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			j := &l.Items[i]
			for _, cond := range j.Status.Conditions {
				if cond.Type != batchv1.JobFailed || cond.Status != corev1.ConditionTrue {
					continue
				}
				finished := cond.LastTransitionTime.Time
				if finished.IsZero() && j.Status.CompletionTime != nil {
					finished = j.Status.CompletionTime.Time
				}
				if age := c.now.Sub(finished); finished.IsZero() || age < 0 || age > 24*time.Hour {
					continue
				}
				detail := conditionDetail(cond.Reason, cond.Message)
				if detail == "" {
					detail = "Job Failed"
				}
				for _, owner := range j.OwnerReferences {
					if owner.Kind == "CronJob" {
						detail = "CronJob " + owner.Name + ": " + detail
						break
					}
				}
				add(KindJobFailed, j.Namespace, j.Name, detail)
				break
			}
		}
		return l.Continue, nil
	})
}

func (c checker) collectMissedCronJobs(ctx context.Context, grace time.Duration, add func(kind, ns, name, detail string)) error {
	return pages(func(o metav1.ListOptions) (string, error) {
		l, err := c.cs.BatchV1().CronJobs("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			j := &l.Items[i]
			if j.DeletionTimestamp != nil || j.Spec.Suspend != nil && *j.Spec.Suspend {
				continue
			}
			if detail := missedCronJob(j, c.now, grace); detail != "" {
				add(KindCronJobMissed, j.Namespace, j.Name, detail)
			}
		}
		return l.Continue, nil
	})
}

func missedCronJob(j *batchv1.CronJob, now time.Time, grace time.Duration) string {
	schedule, err := cron.ParseStandard(j.Spec.Schedule)
	if err != nil {
		return ""
	}
	loc := time.Local
	if j.Spec.TimeZone != nil {
		loc, err = time.LoadLocation(*j.Spec.TimeZone)
		if err != nil {
			return ""
		}
	}
	last := j.CreationTimestamp.Time
	if j.Status.LastScheduleTime != nil {
		last = j.Status.LastScheduleTime.Time
	}
	if last.IsZero() {
		return ""
	}
	// Two expected starts handle irregular calendars and daylight saving changes.
	first := schedule.Next(last.In(loc))
	if first.IsZero() {
		return ""
	}
	second := schedule.Next(first)
	if second.IsZero() {
		return ""
	}
	elapsed := now.Sub(second.Add(grace))
	if elapsed < 0 || j.Spec.StartingDeadlineSeconds != nil && int64(elapsed/time.Second) < *j.Spec.StartingDeadlineSeconds {
		return ""
	}
	if j.Status.LastScheduleTime == nil {
		return "no Jobs scheduled since creation"
	}
	return "last scheduled at " + last.UTC().Format("2006-01-02 15:04 MST")
}

func (c checker) collectAutoscalers(ctx context.Context, add func(Finding, time.Time)) error {
	return pages(func(o metav1.ListOptions) (string, error) {
		l, err := c.cs.AutoscalingV2().HorizontalPodAutoscalers("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			h := &l.Items[i]
			if h.DeletionTimestamp != nil || h.Spec.MaxReplicas <= 0 || h.Status.CurrentReplicas < h.Spec.MaxReplicas ||
				h.Status.ObservedGeneration != nil && *h.Status.ObservedGeneration < h.Generation {
				continue
			}
			var since time.Time
			if h.Status.LastScaleTime != nil {
				since = h.Status.LastScaleTime.Time
			}
			add(Finding{
				Kind: KindHPAMaxed, Namespace: h.Namespace, Name: h.Name,
				Detail:   fmt.Sprintf("%d replicas (maximum %d)", h.Status.CurrentReplicas, h.Spec.MaxReplicas),
				Instance: string(h.UID) + "|" + strconv.FormatInt(int64(h.Spec.MaxReplicas), 10),
			}, since)
		}
		return l.Continue, nil
	})
}

func (c checker) collectPendingClaims(ctx context.Context, add func(Finding, time.Time)) error {
	return pages(func(o metav1.ListOptions) (string, error) {
		l, err := c.cs.CoreV1().PersistentVolumeClaims("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			p := &l.Items[i]
			if p.DeletionTimestamp == nil && p.Status.Phase == corev1.ClaimPending {
				add(Finding{Kind: KindPVCPending, Namespace: p.Namespace, Name: p.Name, Detail: "phase Pending", Instance: string(p.UID)}, p.CreationTimestamp.Time)
			}
		}
		return l.Continue, nil
	})
}
