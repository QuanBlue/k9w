package rightsizing

// The PromQL of the sizing report for volumes and nodes (the workloads' is in
// prom.go). Every query is one instant query over the whole cluster, however
// many volumes or nodes there are, built from fixed text and a window: nothing
// a user typed is ever put into a query. They use only functions that
// Prometheus and VictoriaMetrics share.

import (
	"strconv"
	"time"
)

// windowText is a window as PromQL writes it: 168h.
func windowText(d time.Duration) string { return strconv.Itoa(int(d/time.Hour)) + "h" }

// subquery is expr evaluated over the window at step, as a range.
func subquery(expr string, window time.Duration, step time.Duration) string {
	return "(" + expr + ")[" + windowText(window) + ":" + promStep(step) + "]"
}

// PVCQueries are the queries about the use of the volumes: the use now, its p95
// and maximum over the window, the use at the start of the window, and the
// slope of the trend (bytes a day).
type PVCQueries struct{ Now, P95, Max, Start, SlopePerDay string }

// pvcUsed is the use of each volume; max by drops the duplicates of a
// Prometheus that is scraped twice.
const pvcUsed = "max by (namespace, persistentvolumeclaim) (kubelet_volume_stats_used_bytes)"

// BuildPVCQueries builds the queries of the volumes for a window.
func BuildPVCQueries(window time.Duration) PVCQueries {
	s95, speak := steps(window)
	// The value at the start of the window is read over one hour there: a volume
	// is sampled every minute or so, but a scrape can be missing at one instant.
	offset := windowText(max(window-time.Hour, time.Hour))
	return PVCQueries{
		Now:         pvcUsed,
		P95:         "quantile_over_time(0.95, " + subquery(pvcUsed, window, s95) + ")",
		Max:         "max_over_time(" + subquery(pvcUsed, window, speak) + ")",
		Start:       "max by (namespace, persistentvolumeclaim) (max_over_time(kubelet_volume_stats_used_bytes[1h] offset " + offset + "))",
		SlopePerDay: "deriv(" + subquery(pvcUsed, window, s95) + ") * 86400",
	}
}

// NodeQueries are the p95 and the maximum over the window of what a machine
// uses: CPU in millicores, memory in bytes, each by the label that names the
// machine (Label).
type NodeQueries struct {
	Label                          string
	CPUP95, CPUMax, MemP95, MemMax string
}

const (
	// node-exporter: by instance, matched to the node by address or name.
	nodeExporterCPU = `sum by (instance) (rate(node_cpu_seconds_total{mode!="idle"}[5m])) * 1000`
	nodeExporterMem = `max by (instance) (node_memory_MemTotal_bytes - node_memory_MemAvailable_bytes)`
	// The kubelet's cadvisor, when there is no node-exporter: the containers on
	// each node (they miss what the system itself uses). Needs the node label.
	cadvisorCPU = `sum by (node) (rate(container_cpu_usage_seconds_total` + promSelector + `[5m])) * 1000`
	cadvisorMem = `sum by (node) (container_memory_working_set_bytes` + promSelector + `)`
)

func nodeQueries(label, cpu, mem string, window time.Duration) NodeQueries {
	s95, speak := steps(window)
	return NodeQueries{
		Label:  label,
		CPUP95: "quantile_over_time(0.95, " + subquery(cpu, window, s95) + ")",
		CPUMax: "max_over_time(" + subquery(cpu, window, speak) + ")",
		MemP95: "quantile_over_time(0.95, " + subquery(mem, window, s95) + ")",
		MemMax: "max_over_time(" + subquery(mem, window, speak) + ")",
	}
}

// BuildNodeExporterQueries are the queries of node-exporter (label "instance").
func BuildNodeExporterQueries(window time.Duration) NodeQueries {
	return nodeQueries("instance", nodeExporterCPU, nodeExporterMem, window)
}

// BuildCadvisorQueries are the queries of the kubelet's cadvisor (label "node").
func BuildCadvisorQueries(window time.Duration) NodeQueries {
	return nodeQueries("node", cadvisorCPU, cadvisorMem, window)
}
