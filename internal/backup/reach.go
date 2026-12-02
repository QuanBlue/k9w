package backup

// The reachability check of a preview: it connects to the remote clusters a
// backup holds, from here. A backup is not trusted (it may hold any number of
// records, each pointing anywhere the network policy allows), and the check
// runs under the process's one backup slot, so it is bounded: a few at a time,
// a cap on how many, and one deadline for all of them.

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
)

const (
	// MaxReachChecks is how many remote clusters of a backup a preview tests;
	// the others are reported as not tested.
	MaxReachChecks = 20
	// reachParallel is how many are tested at the same time.
	reachParallel = 4
	// ReachDeadline bounds the whole check: a cluster not started by then is
	// not tested, one in progress is cut.
	ReachDeadline = 20 * time.Second
	// clusterEntryPrefix starts the keys of the cluster records.
	clusterEntryPrefix = "cluster."
)

// Reach is the answer of one cluster of a backup to a connection test.
type Reach struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// checkReach tests the clusters of data (a backup's clusters part, opened with
// key) at most max at a time of reachParallel, within deadline. It returns the
// answers in the order of the records and how many records were not tested
// (past max, or not started when the deadline passed).
func checkReach(ctx context.Context, data map[string][]byte, key []byte, userAgent string, np *clusters.NetPolicy, o PreviewOptions) ([]Reach, int) {
	maxChecks, deadline := o.reachMax, o.reachDeadline
	if maxChecks <= 0 {
		maxChecks = MaxReachChecks
	}
	if deadline <= 0 {
		deadline = ReachDeadline
	}
	var names []string
	rest := map[string][]byte{}
	for k, v := range data {
		if strings.HasPrefix(k, clusterEntryPrefix) {
			names = append(names, k)
		} else {
			rest[k] = v
		}
	}
	slices.Sort(names)
	skipped := 0
	if len(names) > maxChecks {
		skipped = len(names) - maxChecks
		names = names[:maxChecks]
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	out := make([]*Reach, len(names))
	sem := make(chan struct{}, reachParallel)
	var wg sync.WaitGroup
	for i, name := range names {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			one := maps.Clone(rest)
			one[name] = data[name]
			// One record at a time through the clusters package, which opens it
			// and tests it with its own limit. That test does not stop when ctx
			// ends (the discovery call has its own timeout), so the deadline
			// is enforced here: the answer is awaited until ctx ends, and a
			// test still running then ends by itself within its own limit.
			id := strings.TrimPrefix(name, clusterEntryPrefix)
			done := make(chan []clusters.Reach, 1)
			go func() { done <- clusters.CheckReachable(ctx, one, key, userAgent, np) }()
			select {
			case got := <-done:
				if len(got) == 0 {
					out[i] = &Reach{ID: id, Name: id, Error: "the record cannot be read"}
					return
				}
				out[i] = &Reach{ID: got[0].ID, Name: got[0].Name, OK: got[0].OK, Error: got[0].Error}
			case <-ctx.Done():
				out[i] = &Reach{ID: id, Name: id, Error: "no answer in time"}
			}
		}()
	}
	wg.Wait()
	res := make([]Reach, 0, len(out))
	for _, r := range out {
		if r == nil {
			skipped++
			continue
		}
		res = append(res, *r)
	}
	return res, skipped
}

// reachNote is the warning for the clusters not tested.
func reachNote(skipped int) string {
	return fmt.Sprintf("%d remote cluster(s) of the backup were not tested from here (a check tests at most %d, within %d s).", skipped, MaxReachChecks, int(ReachDeadline/time.Second))
}
