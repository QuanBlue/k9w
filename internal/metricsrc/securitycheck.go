package metricsrc

import (
	"context"
	"encoding/json"

	"github.com/QuanBlue/k9w/internal/clusters"
)

const entrySecurityPrefix = "security.enabled."

type SecuritySwitch struct {
	Enabled *bool `json:"enabled"`
}

func securitySwitchFrom(cluster string, data map[string][]byte, err error) (SecuritySwitch, error) {
	if err != nil {
		return SecuritySwitch{}, err
	}
	raw, exists := data[entrySecurityPrefix+cluster]
	if !exists {
		return SecuritySwitch{}, nil
	}
	var rec SecuritySwitch
	if json.Unmarshal(raw, &rec) != nil || rec.Enabled == nil {
		return SecuritySwitch{}, ErrCorrupt
	}
	return rec, nil
}

// ClusterSecurity returns the override, using the same hot snapshot as /api/me
// when fresh is false. A caller receiving an error must treat the feature as off.
func (s *Sources) ClusterSecurity(ctx context.Context, cluster string, fresh bool) (SecuritySwitch, error) {
	if s == nil || s.o.Backend == nil {
		return SecuritySwitch{}, nil
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	if fresh {
		snap, err := s.o.Backend.Load(ctx)
		return securitySwitchFrom(cluster, snap.Data, err)
	}
	data, err := s.entriesHot()
	s.mu.Lock()
	if s.lastErr != nil {
		err = s.lastErr
	}
	s.mu.Unlock()
	return securitySwitchFrom(cluster, data, err)
}

func (s *Sources) SetClusterSecurity(ctx context.Context, cluster string, enabled, deployment bool) error {
	if err := checkCluster(cluster); err != nil {
		return err
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		key := entrySecurityPrefix + cluster
		if enabled == deployment {
			delete(data, key)
		} else {
			raw, _ := json.Marshal(SecuritySwitch{Enabled: &enabled})
			data[key] = raw
		}
		return nil
	})
}
