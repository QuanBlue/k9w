package rightsizing

// The same numbers from Prometheus: four instant queries over the window for
// the whole cluster, whatever the number of workloads. The workload of a pod
// is read from its name (as the controllers build it), so pods of earlier
// rollouts count too. The series of a workload a person may not read are never
// shown to them: a report starts from the workloads they listed.

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/promcache"
)

// Sample is one series of an instant query.
type Sample = promcache.Sample

// Query runs one PromQL instant query.
type Query = promcache.Query

const (
	// The characters the controllers use in generated name suffixes
	// (apimachinery rand.SafeEncodeString): no vowels, no 0, 1, 3.
	nameChars = "bcdfghjklmnpqrstvwxz2456789"

	// A DaemonSet pod, a StatefulSet pod and a Deployment pod: later rules
	// win, so "web-7d9f8c-x2x4z" is Deployment web.
	reDaemonPod = "(.+)-[" + nameChars + "]{5}"
	reSetPod    = "(.+)-[0-9]+"
	reDeployPod = "(.+)-[" + nameChars + "]{6,10}-[" + nameChars + "]{5}"

	promSelector = `{container!="",container!="POD",pod!=""}`

	// A long window is read at a coarser step: 90 days at 5m is 26000 points
	// per series.
	longWindow = 30 * 24 * time.Hour
)

// steps are the resolutions of a window: of the p95s, of the peak and of the
// count that tells how much of the window has data.
func steps(window time.Duration) (p95, peak time.Duration) {
	if window > longWindow {
		return 30 * time.Minute, 10 * time.Minute
	}
	if window > 7*24*time.Hour {
		return 15 * time.Minute, 5 * time.Minute
	}
	return 5 * time.Minute, time.Minute
}

// byWorkload is expr reduced to the busiest pod of each workload container.
func byWorkload(expr string) string {
	for _, re := range []string{reDaemonPod, reSetPod, reDeployPod} {
		expr = fmt.Sprintf(`label_replace(%s, "workload", "$1", "pod", "%s")`, expr, re)
	}
	return "max by (namespace, workload, container) (" + expr + ")"
}

type promQueries struct{ cpuP95, memP95, memMax, points string }

func promStep(d time.Duration) string { return strconv.Itoa(int(d/time.Minute)) + "m" }

func queries(window time.Duration) promQueries {
	w := strconv.Itoa(int(window/time.Hour)) + "h"
	s95, speak := steps(window)
	r95, rpeak := promStep(s95), promStep(speak)
	cpu := byWorkload("rate(container_cpu_usage_seconds_total" + promSelector + "[5m])")
	mem := byWorkload("container_memory_working_set_bytes" + promSelector)
	return promQueries{
		cpuP95: "quantile_over_time(0.95, (" + cpu + ")[" + w + ":" + r95 + "])",
		memP95: "quantile_over_time(0.95, (" + mem + ")[" + w + ":" + r95 + "])",
		memMax: "max_over_time((" + mem + ")[" + w + ":" + rpeak + "])",
		points: "count_over_time((" + mem + ")[" + w + ":" + r95 + "])",
	}
}

// Why a Prometheus that answers has nothing to say: waiting does not help, so
// the report says what to do instead of "collecting data".
const (
	NoContainerMetrics = "no usage data: this Prometheus holds no container metrics (container_memory_working_set_bytes), and waiting will not change that. " +
		"Let it scrape /metrics/cadvisor of the kubelet on every node (kube-prometheus-stack: kubelet.enabled=true). If it serves several clusters, check the PromQL filter of the metrics source"
	NoContainerLabels = "no usage data: this Prometheus holds container metrics, but none with the labels namespace, pod and container that k9w needs. " +
		"Check the relabelling of the kubelet (cAdvisor) scrape job: the labels may be dropped or renamed (exported_namespace, pod_name)"
	NoVolumeMetrics = "no volume usage: this Prometheus holds no volume statistics (kubelet_volume_stats_used_bytes). " +
		"Let it scrape /metrics of the kubelet on every node; some storage drivers (hostPath, local-path) report none"
)

// missingUsage says why the usage of a whole cluster is empty; "" when the
// reason cannot be asked.
func missingUsage(ctx context.Context, q Query) string {
	s, err := q(ctx, "count(container_memory_working_set_bytes)")
	switch {
	case err != nil:
		return ""
	case len(s) > 0 && s[0].Value > 0:
		return NoContainerLabels
	}
	return NoContainerMetrics
}

type promKey struct{ ns, workload, container string }

// promUsage reads the window from Prometheus.
func promUsage(ctx context.Context, q Query, window time.Duration) (map[promKey]Usage, error) {
	pq := queries(window)
	coverage, _ := steps(window)
	out := map[promKey]Usage{}
	for _, step := range []struct {
		expr string
		set  func(u *Usage, v float64)
	}{
		{pq.points, func(u *Usage, v float64) { u.Hours = v * coverage.Hours() }},
		{pq.cpuP95, func(u *Usage, v float64) { u.CPUP95 = int64(math.Ceil(v*1000 - 1e-6)) }},
		{pq.memP95, func(u *Usage, v float64) { u.MemP95 = int64(v) }},
		{pq.memMax, func(u *Usage, v float64) { u.MemMax = int64(v) }},
	} {
		samples, err := q(ctx, step.expr)
		if err != nil {
			return nil, err
		}
		for _, s := range samples {
			k := promKey{s.Labels["namespace"], s.Labels["workload"], s.Labels["container"]}
			if k.ns == "" || k.workload == "" || k.container == "" || math.IsNaN(s.Value) || s.Value < 0 || s.Value > 1e15 {
				continue
			}
			u := out[k]
			step.set(&u, s.Value)
			out[k] = u
		}
	}
	return out, nil
}
