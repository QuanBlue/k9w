package app

import (
	"context"
	"errors"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/traffic"
)

// trafficMapOnCluster reports whether the traffic map is enabled for cluster:
// the per-cluster web switch over the deployment default (--traffic-map /
// trafficMap.enabled). Reading needs no write permission, so read-only mode
// does not turn it off. Corrupt or unreadable store records fail closed.
func (a *App) trafficMapOnCluster(cfg *config.Config, cluster string) bool {
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	if a != nil && a.sources != nil {
		if rec := a.sources.ClusterTrafficMap(cluster); rec.Enabled != nil {
			return *rec.Enabled
		}
	}
	if cfg == nil {
		return false
	}
	return cfg.Features.TrafficMap
}

// trafficMapSource returns the effective traffic map metrics source for cluster
// ("auto", "otel", or "obi"): the per-cluster web override over the deployment
// default (--traffic-map-source / trafficMap.source).
func (a *App) trafficMapSource(cfg *config.Config, cluster string) string {
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	if a != nil && a.sources != nil {
		if rec := a.sources.ClusterTrafficMap(cluster); rec.Source != "" && config.ValidTrafficMapSource(rec.Source) {
			return rec.Source
		}
	}
	if cfg != nil && config.ValidTrafficMapSource(cfg.TrafficMap.Source) {
		return cfg.TrafficMap.Source
	}
	return config.DefaultTrafficMapSource
}

// detectTraffic probes which traffic metrics the cluster's metrics source holds,
// for Admin > Clusters. It runs only on requests, after a.Server is set.
func (a *App) detectTraffic(ctx context.Context, cluster string) (*TrafficDetection, error) {
	if a.Server == nil {
		return nil, metricsrc.ErrNoSource
	}
	d, err := a.Server.DetectTraffic(ctx, cluster)
	if errors.Is(err, traffic.ErrNoSource) {
		err = metricsrc.ErrNoSource
	}
	if err != nil {
		return nil, err
	}
	return &TrafficDetection{OTel: d.OTel, OBI: d.OBI, Labels: d.Labels}, nil
}
