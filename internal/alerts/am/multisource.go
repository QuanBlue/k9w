package am

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/prometheus/alertmanager/alert"
)

// MultiSource joins sources into one. Snapshot merges theirs and keeps one
// alert for each fingerprint, the one that ends later (the first on a tie);
// Changed carries the changes of all of them.
//
// A source that fails does not hide the alerts of the others: the merged alerts
// are returned without an error as long as one source answered, and the errors
// are joined only when every source failed. Nil sources are skipped.
func MultiSource(sources ...Source) Source {
	m := &multiSource{}
	for _, s := range sources {
		if s != nil {
			m.src = append(m.src, s)
		}
	}
	return m
}

type multiSource struct {
	src []Source

	once sync.Once
	ch   chan string
}

// Snapshot implements Source.
func (m *multiSource) Snapshot(ctx context.Context, cluster string) ([]*alert.Alert, error) {
	var errs []error
	byFP := map[string]*alert.Alert{}
	answered := 0
	for _, s := range m.src {
		as, err := s.Snapshot(ctx, cluster)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		answered++
		for _, a := range as {
			fp := a.Fingerprint().String()
			if old, ok := byFP[fp]; !ok || a.EndsAt.After(old.EndsAt) {
				byFP[fp] = a
			}
		}
	}
	if answered == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	out := make([]*alert.Alert, 0, len(byFP))
	for _, a := range byFP {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b *alert.Alert) int {
		return strings.Compare(a.Fingerprint().String(), b.Fingerprint().String())
	})
	return out, nil
}

// Changed implements Source. The first call starts one goroutine for each
// source; they end when the source closes its channel.
func (m *multiSource) Changed() <-chan string {
	m.once.Do(func() {
		m.ch = make(chan string, 64)
		for _, s := range m.src {
			in := s.Changed()
			go func() {
				for id := range in {
					select {
					case m.ch <- id:
					default:
					}
				}
			}()
		}
	})
	return m.ch
}
