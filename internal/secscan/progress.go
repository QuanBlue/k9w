package secscan

import (
	"context"
	"time"
)

// The phases of a scan, in the order they run.
const (
	PhaseInventory = "inventory"
	PhaseSettings  = "settings"
	PhaseEndpoints = "endpoints"
	PhaseImages    = "images"
)

// Progress is how far the running scan is. Done and Total count the endpoints
// of that phase; the other phases have no count.
type Progress struct {
	Phase string `json:"phase"`
	Done  int    `json:"done,omitempty"`
	Total int    `json:"total,omitempty"`
}

type progressKey struct{}

// WithProgress has Scan tell fn how far it is. Scan calls it from its own
// goroutine only, and never after it returned.
func WithProgress(ctx context.Context, fn func(Progress)) context.Context {
	return context.WithValue(ctx, progressKey{}, fn)
}

func progress(ctx context.Context, phase string, done, total int) {
	if fn, ok := ctx.Value(progressKey{}).(func(Progress)); ok {
		fn(Progress{Phase: phase, Done: done, Total: total})
	}
}

// progressPause is the least time between two writes of the progress.
const progressPause = time.Second

// follow stores the newest progress in the report, so that every replica can
// show it. stop returns when nothing more is written.
func (s *Service) follow(cluster, id string) (tell func(Progress), stop func()) {
	latest := make(chan Progress, 1)
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			var p Progress
			select {
			case <-quit:
				return
			case p = <-latest:
			}
			ctx, cancel := context.WithTimeout(s.ctx, readTimeout)
			// Only for the screen: a write that fails is made up by the next one.
			_ = s.update(ctx, cluster, func(st *clusterState) error {
				if st.Lease == nil || st.Lease.ID != id {
					return errLeaseLost
				}
				st.Report.Progress = &p
				return nil
			})
			cancel()
			select {
			case <-quit:
				return
			case <-time.After(progressPause):
			}
		}
	}()
	tell = func(p Progress) {
		select {
		case <-latest: // not written yet: the newer one takes its place
		default:
		}
		latest <- p
	}
	return tell, func() { close(quit); <-done }
}
