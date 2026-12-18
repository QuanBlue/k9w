package am

import (
	"context"

	"github.com/prometheus/alertmanager/alert"
)

// Source supplies alerts that came from outside k9w (Prometheus, vmalert).
//
// Upstream v0.35 has no "types" package any more: its internal alert type is
// alert.Alert (github.com/prometheus/alertmanager/alert).
type Source interface {
	// Snapshot returns the active external alerts of cluster, EndsAt set.
	Snapshot(ctx context.Context, cluster string) ([]*alert.Alert, error)
	// Changed receives a cluster ID, without blocking the sender, when its external alerts change.
	Changed() <-chan string
}
