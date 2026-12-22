package metricsrc

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/QuanBlue/k9w/internal/clusters"
)

const (
	entryTrafficMapPrefix = "metrics.trafficmap."

	// Valid traffic map metric source selectors.
	TrafficSourceAuto = "auto"
	TrafficSourceOTel = "otel"
	TrafficSourceOBI  = "obi"
)

// ValidTrafficSource reports whether s is a valid traffic map source selector.
func ValidTrafficSource(s string) bool {
	switch s {
	case TrafficSourceAuto, TrafficSourceOTel, TrafficSourceOBI:
		return true
	}
	return false
}

// ClusterTrafficMapConfig is the per-cluster web override for the traffic map
// stored in k9w-clusters alongside metrics.rightsizing.<cluster>. A nil Enabled
// or empty Source means that field follows the deployment default.
type ClusterTrafficMapConfig struct {
	Enabled *bool  `json:"enabled,omitempty"`
	Source  string `json:"source,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func (s *Sources) clusterTrafficMapFrom(cluster string, data map[string][]byte, err error) (ClusterTrafficMapConfig, error) {
	if err != nil {
		s.o.Log.Warn("metrics sources: cannot read cluster traffic map settings; failing closed", "cluster", cluster, "err", err)
		return ClusterTrafficMapConfig{Enabled: boolPtr(false)}, err
	}
	raw, exists := data[entryTrafficMapPrefix+cluster]
	if !exists {
		return ClusterTrafficMapConfig{}, nil
	}
	if len(raw) == 0 {
		s.o.Log.Warn("metrics sources: empty cluster traffic map record; failing closed", "cluster", cluster)
		return ClusterTrafficMapConfig{Enabled: boolPtr(false)}, ErrCorrupt
	}
	var rec ClusterTrafficMapConfig
	if json.Unmarshal(raw, &rec) != nil || (rec.Source != "" && !ValidTrafficSource(rec.Source)) || (rec.Enabled == nil && rec.Source == "") {
		s.o.Log.Warn("metrics sources: corrupt cluster traffic map record; failing closed", "cluster", cluster)
		return ClusterTrafficMapConfig{Enabled: boolPtr(false)}, ErrCorrupt
	}
	return rec, nil
}

// ClusterTrafficMapWithError returns the per-cluster web override for the
// traffic map. Missing records (or no store) return the zero value so
// deployment defaults apply. Any store read error or corrupt record fails
// closed (Enabled=false) with a non-nil error.
func (s *Sources) ClusterTrafficMapWithError(ctx context.Context, cluster string) (ClusterTrafficMapConfig, error) {
	if s == nil || s.o.Backend == nil {
		return ClusterTrafficMapConfig{}, nil
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	data, err := s.entries(ctx)
	return s.clusterTrafficMapFrom(cluster, data, err)
}

// ClusterTrafficMap returns the per-cluster web override for the traffic map
// without blocking hot paths (such as /api/me) on store I/O. Any store read
// error or corrupt record fails closed (Enabled=false).
func (s *Sources) ClusterTrafficMap(cluster string) ClusterTrafficMapConfig {
	if s == nil || s.o.Backend == nil {
		return ClusterTrafficMapConfig{}
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	data, err := s.entriesHot()
	rec, _ := s.clusterTrafficMapFrom(cluster, data, err)
	return rec
}

// SetClusterTrafficMap updates the per-cluster traffic map override. Either
// enabled or source may be nil to leave the other field untouched. Any field
// equal to its deployment default (defEnabled, defSource) is cleared as no
// override; when neither field overrides the deployment, the record is deleted
// so later deployment changes apply automatically.
func (s *Sources) SetClusterTrafficMap(ctx context.Context, cluster string, enabled *bool, source *string, defEnabled bool, defSource string) error {
	if err := checkCluster(cluster); err != nil {
		return err
	}
	defSource = strings.TrimSpace(defSource)
	if defSource == "" {
		defSource = TrafficSourceAuto
	}
	if source != nil {
		clean := strings.TrimSpace(*source)
		if !ValidTrafficSource(clean) {
			return invalidf("source: must be auto, otel, or obi")
		}
		source = &clean
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		var cur ClusterTrafficMapConfig
		if raw := data[entryTrafficMapPrefix+cluster]; len(raw) > 0 {
			var prev ClusterTrafficMapConfig
			if json.Unmarshal(raw, &prev) == nil && (prev.Source == "" || ValidTrafficSource(prev.Source)) {
				cur = prev
			}
		}
		if enabled != nil {
			cur.Enabled = boolPtr(*enabled)
		}
		if source != nil {
			cur.Source = *source
		}
		if cur.Enabled != nil && *cur.Enabled == defEnabled {
			cur.Enabled = nil
		}
		if cur.Source == defSource {
			cur.Source = ""
		}
		if cur.Enabled == nil && cur.Source == "" {
			delete(data, entryTrafficMapPrefix+cluster)
			return nil
		}
		raw, _ := json.Marshal(cur)
		data[entryTrafficMapPrefix+cluster] = raw
		return nil
	})
}
