package alerts

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"time"

	"github.com/QuanBlue/k9w/internal/rightsizing"
)

const (
	forecastNeedsMetrics = "needs a metrics source"
	forecastMaxSeries    = 500
	forecastTimeout      = 10 * time.Second
)

type forecastMetrics struct {
	keys, available, capacity, used string
}

var (
	pvcForecastMetrics = forecastMetrics{
		keys:      "namespace, persistentvolumeclaim",
		available: "kubelet_volume_stats_available_bytes",
		capacity:  "kubelet_volume_stats_capacity_bytes",
		used:      "kubelet_volume_stats_used_bytes",
	}
	nodeForecastMetrics = forecastMetrics{
		keys:      "node, instance, device, mountpoint",
		available: `node_filesystem_avail_bytes{fstype!~"tmpfs|overlay|squashfs|rootfs"}`,
		capacity:  `node_filesystem_size_bytes{fstype!~"tmpfs|overlay|squashfs|rootfs"}`,
	}
)

func forecastStat(expr, stat string) string {
	return fmt.Sprintf(`label_replace(%s, "k9w_forecast_stat", "%s", "__name__", ".*")`, expr, stat)
}

func (m forecastMetrics) query(hours int) string {
	drain := "-deriv(" + m.available + "[6h])"
	// Divide the fitted current value by the fitted loss per hour to get the
	// zero crossing. The clamp makes a flat or growing series ineligible.
	untilFull := fmt.Sprintf("clamp_min(predict_linear(%s[6h], 0), 0) / (3600 * clamp_min(%s, 0))", m.available, drain)
	candidates := fmt.Sprintf("bottomk(%d, min by (%s) (((%s) >= 0) <= %d))", forecastMaxSeries+1, m.keys, untilFull, hours)
	group := " by (" + m.keys + ") "
	capacity := "max" + group + "(" + m.capacity + ")"
	used := "100 * (1 - min" + group + "(" + m.available + ") / " + capacity + ")"
	if m.used != "" {
		used = "((100 * max" + group + "(" + m.used + ") / " + capacity + ") or (" + used + "))"
	}
	rate := "360000 * max" + group + "(" + drain + ") / " + capacity
	stats := forecastStat(used, "used") + " or " + forecastStat(rate, "rate")
	expr := forecastStat(candidates, "hours") + " or ((" + stats + ") and on (" + m.keys + ") " + candidates + ")"
	if m.used == "" {
		// Standard node exporter exposes the host name through node_uname_info.
		names := fmt.Sprintf("topk(%d, group by (instance, nodename) (node_uname_info) and on (instance) %s)", forecastMaxSeries+1, candidates)
		expr += " or " + forecastStat(names, "nodename")
	}
	return expr
}

type forecastKey struct {
	namespace, name, instance, device, mount string
}

type diskForecast struct {
	hours, used, rate float64
	hasHours, hasUsed bool
}

func (d diskForecast) detail() string {
	hours := math.Round(d.hours)
	if d.hours < 1 {
		hours = math.Round(d.hours*10) / 10
	}
	rate := math.Round(d.rate*10) / 10
	return fmt.Sprintf("full in ~%g h (%.0f%% used, +%g%%/h)", hours, d.used, rate)
}

func readForecasts(ctx context.Context, q rightsizing.Query, metrics forecastMetrics, rule Rule) (map[forecastKey]diskForecast, map[string]string, error) {
	samples, err := q(ctx, metrics.query(rule.Threshold))
	if err != nil {
		return nil, nil, err
	}
	// Each forecast contributes hours, usage and rate. A node can also have a
	// name sample. Fail on overflow so we don't resolve findings we couldn't read.
	if len(samples) > 4*(forecastMaxSeries+1) {
		return nil, nil, errors.New("too many filesystem forecasts to check")
	}
	disks := make(map[forecastKey]diskForecast)
	nodeNames := make(map[string]string)
	forecasts := 0
	for _, s := range samples {
		if math.IsNaN(s.Value) || math.IsInf(s.Value, 0) {
			continue
		}
		l := s.Labels
		stat := l["k9w_forecast_stat"]
		if stat == "nodename" {
			name, instance := l["nodename"], l["instance"]
			if old := nodeNames[instance]; name != "" && (old == "" || name < old) {
				nodeNames[instance] = name
			}
			continue
		}
		if stat == "hours" {
			forecasts++
			if forecasts > forecastMaxSeries {
				return nil, nil, errors.New("too many filesystem forecasts to check")
			}
		}
		key := forecastKey{namespace: l["namespace"], name: l["persistentvolumeclaim"]}
		if metrics.used == "" {
			key = forecastKey{name: l["node"], instance: l["instance"], device: l["device"], mount: l["mountpoint"]}
			if key.mount == "" || key.name == "" && key.instance == "" {
				continue
			}
		} else if key.namespace == "" || key.name == "" || !rule.matches(key.namespace) {
			continue
		}
		d := disks[key]
		switch stat {
		case "hours":
			d.hours, d.hasHours = s.Value, s.Value >= 0 && s.Value <= float64(rule.Threshold)
		case "used":
			d.used, d.hasUsed = s.Value, s.Value >= 0 && s.Value <= 100
		case "rate":
			d.rate = s.Value
		default:
			continue
		}
		disks[key] = d
	}
	return disks, nodeNames, nil
}

func (c checker) collectDiskForecast(ctx context.Context, rule, pvcUsage Rule) ([]Finding, error) {
	switch {
	case c.metricsErr != nil:
		return nil, c.metricsErr
	case c.metrics == nil:
		return nil, errors.New(forecastNeedsMetrics)
	}
	ctx, cancel := context.WithTimeout(ctx, forecastTimeout)
	defer cancel()

	claims, _, err := readForecasts(ctx, c.metrics, pvcForecastMetrics, rule)
	if err != nil {
		return nil, fmt.Errorf("volume forecast: %w", err)
	}
	filesystems, names, err := readForecasts(ctx, c.metrics, nodeForecastMetrics, rule)
	if err != nil {
		return nil, fmt.Errorf("node filesystem forecast: %w", err)
	}

	var found []Finding
	for key, d := range claims {
		if !d.hasHours || !d.hasUsed || d.rate <= 0 || pvcUsage.Enabled && pvcUsage.matches(key.namespace) && d.used >= float64(pvcUsage.Threshold) {
			continue
		}
		found = append(found, Finding{Kind: KindDiskFillForecast, Namespace: key.namespace, Name: key.name, Detail: d.detail()})
	}
	// One finding per node can link to the node and has the same mute and
	// lifecycle as other node alerts. Report its soonest filling filesystem.
	type nodeForecast struct {
		diskForecast
		mount string
	}
	nodes := make(map[string]nodeForecast)
	for key, d := range filesystems {
		if !d.hasHours || !d.hasUsed || d.rate <= 0 {
			continue
		}
		name := key.name
		if name == "" {
			name = names[key.instance]
		}
		if name == "" {
			name = key.instance
			if host, _, err := net.SplitHostPort(name); err == nil {
				name = host
			}
		}
		if prev, ok := nodes[name]; !ok || d.hours < prev.hours || d.hours == prev.hours && key.mount < prev.mount {
			nodes[name] = nodeForecast{d, key.mount}
		}
	}
	for name, d := range nodes {
		found = append(found, Finding{Kind: KindDiskFillForecast, Name: name, Detail: d.mount + ": " + d.detail()})
	}
	return found, nil
}
