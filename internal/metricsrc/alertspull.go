package metricsrc

import (
	"context"
	"encoding/json"

	"github.com/QuanBlue/k9w/internal/clusters"
)

// The per-cluster switch of the alerts pull (docs/decisions/0029-alertmanager.md,
// item 5): k9w reads /api/v1/alerts of the cluster's metrics source. It lives
// next to the right-sizing switch in the clusters store, so it travels with a
// backup of it. Off unless the console turns it on; there is no deployment default.

const entryAlertsPullPrefix = "metrics.alertspull."

type alertsPullRecord struct {
	AlertsPull bool `json:"alertsPull"`
}

func (s *Sources) alertsPullFrom(cluster string, data map[string][]byte, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	raw, ok := data[entryAlertsPullPrefix+cluster]
	if !ok {
		return false, nil
	}
	var rec alertsPullRecord
	if len(raw) == 0 || json.Unmarshal(raw, &rec) != nil {
		s.o.Log.Warn("metrics sources: corrupt alerts pull record; failing closed", "cluster", cluster)
		return false, ErrCorrupt
	}
	return rec.AlertsPull, nil
}

// AlertsPullWithError reports whether the alerts pull is on for cluster. A store
// read error or a corrupt record fails closed (off) with a non-nil error.
func (s *Sources) AlertsPullWithError(ctx context.Context, cluster string) (bool, error) {
	if s == nil || s.o.Backend == nil {
		return false, nil
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	data, err := s.entries(ctx)
	return s.alertsPullFrom(cluster, data, err)
}

// AlertsPull is AlertsPullWithError for the poller: it never blocks on the store
// for long (it uses the snapshot) and fails closed.
func (s *Sources) AlertsPull(cluster string) bool {
	if s == nil || s.o.Backend == nil {
		return false
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	data, err := s.entriesHot()
	on, _ := s.alertsPullFrom(cluster, data, err)
	return on
}

// SetAlertsPull stores the switch; off removes the record.
func (s *Sources) SetAlertsPull(ctx context.Context, cluster string, on bool) error {
	if err := checkCluster(cluster); err != nil {
		return err
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		if !on {
			delete(data, entryAlertsPullPrefix+cluster)
			return nil
		}
		raw, _ := json.Marshal(alertsPullRecord{AlertsPull: true})
		data[entryAlertsPullPrefix+cluster] = raw
		return nil
	})
}
