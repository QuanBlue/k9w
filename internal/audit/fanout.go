package audit

import (
	"io"
	"sync"
	"time"
)

// Fanout writes every audit line to each of its writers, in order. One that
// fails does not keep the line from the others; failed, if not nil, is told at
// most once a minute per writer. Write itself never fails.
func Fanout(failed func(error), writers ...io.Writer) io.Writer {
	return &fanout{failed: failed, w: writers, told: make([]time.Time, len(writers))}
}

type fanout struct {
	failed func(error)
	w      []io.Writer

	mu   sync.Mutex
	told []time.Time
}

// Write implements io.Writer.
func (f *fanout) Write(p []byte) (int, error) {
	for i, w := range f.w {
		if _, err := w.Write(p); err != nil && f.failed != nil {
			f.mu.Lock()
			tell := time.Since(f.told[i]) >= time.Minute
			if tell {
				f.told[i] = time.Now()
			}
			f.mu.Unlock()
			if tell {
				f.failed(err)
			}
		}
	}
	return len(p), nil
}
