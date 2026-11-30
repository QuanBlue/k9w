package ws

import (
	"context"
	"time"

	"github.com/QuanBlue/k9w/internal/volstats"
)

// VolumeStats is the shared source of the used space of volumes (the kubelets of
// the primary cluster). One poll serves every watch: it runs while at least one
// has acquired it.
type VolumeStats interface {
	// Acquire starts the poll if it is not running; the returned function ends
	// this watch's interest and may be called more than once.
	Acquire() (release func())
	// Snapshot returns the figures by "namespace/claim" (nil: none) and a channel
	// that is closed when they change.
	Snapshot() (map[string]volstats.Usage, <-chan struct{})
}

// volumeCheck is how often a watch looks whether it still has subscribers, so
// that the poll stops soon after the last table is closed.
const volumeCheck = time.Second

// pollVolumes feeds the watch of a volume table from the shared poll while the
// watch has subscribers. A watch of another cluster than the primary one has no
// figures: its USED cells stay n/a.
func (w *watch) pollVolumes(ctx context.Context, vs VolumeStats, out chan<- pollResult) {
	select {
	case <-w.listed:
	case <-ctx.Done():
		return
	}
	if !homeCluster(w.key.cluster) {
		return
	}
	var release func()
	defer func() {
		if release != nil {
			release()
		}
	}()
	t := time.NewTicker(volumeCheck)
	defer t.Stop()
	var changed <-chan struct{}
	for {
		switch subs := w.hasSubs(); {
		case subs && release == nil:
			release = vs.Acquire()
			var ok bool
			if changed, ok = pushVolumes(ctx, vs, out); !ok {
				return
			}
		case !subs && release != nil:
			release()
			release = nil
			// The figures are dropped with the poll; show n/a until it runs again.
			if _, ok := pushVolumes(ctx, vs, out); !ok {
				return
			}
			changed = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-changed:
			var ok bool
			if changed, ok = pushVolumes(ctx, vs, out); !ok {
				return
			}
		}
	}
}

// pushVolumes hands the current figures to the watch and returns the channel
// that says when they change; false when the context ended.
func pushVolumes(ctx context.Context, vs VolumeStats, out chan<- pollResult) (<-chan struct{}, bool) {
	snap, changed := vs.Snapshot()
	select {
	case out <- pollResult{vols: snap}:
		return changed, true
	case <-ctx.Done():
		return nil, false
	}
}

// homeCluster reports whether a cluster name is the primary cluster.
func homeCluster(c string) bool { return c == "" || c == "default" }
