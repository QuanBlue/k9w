package metricsrc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
)

// ErrCorrupt is returned when a stored policy record is malformed or has an
// unknown mode (callers fail closed).
var ErrCorrupt = errors.New("metricsrc: stored policy record is corrupt")

const (
	entryAIPrefix = "ai.cluster."

	// Per-cluster AI governance modes.
	AIModeAll      = "all"
	AIModeSelected = "selected"
	AIModeOff      = "off"

	maxClusterAIModels = 128
	maxModelRefLen     = 200
)

// ClusterAIPolicy controls which globally configured AI models a cluster may
// use. Unset clusters default to Mode = AIModeAll.
type ClusterAIPolicy struct {
	Mode      string    `json:"mode"`
	Models    []string  `json:"models,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
	By        string    `json:"by,omitempty"`
}

func validAIMode(m string) bool {
	return m == AIModeAll || m == AIModeSelected || m == AIModeOff
}

func validModelRef(m string) bool {
	if len(m) == 0 || len(m) > maxModelRefLen || m != strings.TrimSpace(m) {
		return false
	}
	prov, mid, ok := strings.Cut(m, "/")
	return ok && prov != "" && mid != ""
}

func (s *Sources) clusterAIFrom(cluster string, data map[string][]byte, err error) (ClusterAIPolicy, error) {
	if err != nil {
		s.o.Log.Warn("metrics sources: cannot read cluster AI policy; refusing assistant", "cluster", cluster, "err", err)
		return ClusterAIPolicy{Mode: AIModeOff}, err
	}
	raw, exists := data[entryAIPrefix+cluster]
	if !exists {
		return ClusterAIPolicy{Mode: AIModeAll}, nil
	}
	if len(raw) == 0 {
		s.o.Log.Warn("metrics sources: empty cluster AI policy record; refusing assistant", "cluster", cluster)
		return ClusterAIPolicy{Mode: AIModeOff}, ErrCorrupt
	}
	var p ClusterAIPolicy
	if json.Unmarshal(raw, &p) != nil || !validAIMode(p.Mode) {
		s.o.Log.Warn("metrics sources: corrupt cluster AI policy record; refusing assistant", "cluster", cluster)
		return ClusterAIPolicy{Mode: AIModeOff}, ErrCorrupt
	}
	if p.Mode != AIModeSelected {
		p.Models = nil
	} else {
		if len(p.Models) > maxClusterAIModels {
			s.o.Log.Warn("metrics sources: invalid cluster AI model list; refusing assistant", "cluster", cluster)
			return ClusterAIPolicy{Mode: AIModeOff}, ErrCorrupt
		}
		for _, m := range p.Models {
			if !validModelRef(m) {
				s.o.Log.Warn("metrics sources: invalid cluster AI model ref; refusing assistant", "cluster", cluster)
				return ClusterAIPolicy{Mode: AIModeOff}, ErrCorrupt
			}
		}
		if len(p.Models) == 0 {
			p.Models = []string{}
		}
	}
	return p, nil
}

// ClusterAIWithError returns the stored AI policy for cluster. Only a missing
// record (or no store configured) defaults to AIModeAll; any store read error,
// empty/corrupt record, unknown mode or invalid model list fails closed with
// AIModeOff and a non-nil error.
func (s *Sources) ClusterAIWithError(ctx context.Context, cluster string) (ClusterAIPolicy, error) {
	if s == nil || s.o.Backend == nil {
		return ClusterAIPolicy{Mode: AIModeAll}, nil
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	data, err := s.entries(ctx)
	return s.clusterAIFrom(cluster, data, err)
}

// ClusterAI returns the stored AI policy for cluster without blocking hot paths
// (such as /api/me) on store I/O, defaulting to AIModeAll only when no record
// exists. Any read error or corrupt/unknown record fails closed with AIModeOff.
func (s *Sources) ClusterAI(cluster string) ClusterAIPolicy {
	if s == nil || s.o.Backend == nil {
		return ClusterAIPolicy{Mode: AIModeAll}
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	data, err := s.entriesHot()
	p, _ := s.clusterAIFrom(cluster, data, err)
	return p
}

// PutClusterAI validates and stores the per-cluster AI policy for cluster.
func (s *Sources) PutClusterAI(ctx context.Context, cluster string, in ClusterAIPolicy, by string) (ClusterAIPolicy, error) {
	if err := checkCluster(cluster); err != nil {
		return ClusterAIPolicy{}, err
	}
	if !validAIMode(in.Mode) {
		return ClusterAIPolicy{}, invalidf("mode: must be %s, %s, or %s", AIModeAll, AIModeSelected, AIModeOff)
	}
	var clean []string
	if in.Mode == AIModeSelected {
		if len(in.Models) > maxClusterAIModels {
			return ClusterAIPolicy{}, invalidf("models: at most %d models", maxClusterAIModels)
		}
		seen := make(map[string]bool, len(in.Models))
		for _, raw := range in.Models {
			m := strings.TrimSpace(raw)
			if m == "" {
				continue
			}
			if len(m) > maxModelRefLen {
				return ClusterAIPolicy{}, invalidf("models: model ref longer than %d characters", maxModelRefLen)
			}
			prov, mid, ok := strings.Cut(m, "/")
			if !ok || prov == "" || mid == "" {
				return ClusterAIPolicy{}, invalidf("models: %q must have the form provider/model", m)
			}
			if !seen[m] {
				seen[m] = true
				clean = append(clean, m)
			}
		}
		if len(clean) == 0 {
			return ClusterAIPolicy{}, invalidf("models: select at least one model when mode is %s", AIModeSelected)
		}
	}
	out := ClusterAIPolicy{
		Mode:      in.Mode,
		Models:    clean,
		UpdatedAt: s.o.Now().UTC(),
		By:        clipRunes(by, 64),
	}
	if err := s.mutate(ctx, func(data map[string][]byte) error {
		raw, _ := json.Marshal(out)
		data[entryAIPrefix+cluster] = raw
		return nil
	}); err != nil {
		return ClusterAIPolicy{}, err
	}
	return out, nil
}
