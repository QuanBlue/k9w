package alerts

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

var errStoreDown = errors.New("store down")

// faultStore is a store.Backend that fails one chosen Load or Save.
type faultStore struct {
	mu                 sync.Mutex
	data               map[string][]byte
	loads, saves       int
	failLoad, failSave int // 1-based; 0: never
	conflict           bool
	// From Load number spoilFrom on, the record spoilKey reads as garbage.
	spoilFrom int
	spoilKey  string
}

func (f *faultStore) Load(context.Context) (store.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loads++
	if f.loads == f.failLoad {
		return store.Snapshot{}, errStoreDown
	}
	d := maps.Clone(f.data)
	if f.spoilFrom > 0 && f.loads >= f.spoilFrom {
		d[f.spoilKey] = []byte("{")
	}
	return store.Snapshot{Data: d}, nil
}

func (f *faultStore) Save(_ context.Context, _ store.Snapshot, d map[string][]byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saves++
	if f.conflict {
		return store.ErrConflict
	}
	if f.saves == f.failSave {
		return errStoreDown
	}
	f.data = maps.Clone(d)
	return nil
}

func (f *faultStore) reset(data map[string][]byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data = maps.Clone(data)
	f.loads, f.saves, f.failLoad, f.failSave, f.conflict = 0, 0, 0, 0, false
	f.spoilFrom, f.spoilKey = 0, ""
}

func (f *faultStore) get(key string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.data[key]
}

func (f *faultStore) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loads, f.saves
}

type faultOp struct {
	name string
	run  func(ctx context.Context, s *Service) error
}

// bestEffort names the operations that still succeed when a secondary read or
// write fails: views that drop one part, sends whose delivery log is extra,
// clean-up after a change that was already saved, and the background engine.
var bestEffort = map[string]bool{
	"UnlinkChannelTG": true, "UnlinkChannelMM": true, "UnlinkMM": true, "ClearMM": true, "Unlink": true,
	"MMBotNames": true, "BotNames": true, "View": true, "List": true, "SendTest": true, "SendTestChannel": true,
	"AMConfig": true, "TestRoute": true, "Status": true, "Receivers": true, "Alerts": true, "Groups": true,
	"Check": true, "Flush": true, "ClusterEngineSilences": true,
	"SetChannels": true, "PutAMConfig": true, "SendTestNotice": true,
}

// sweepFaults runs every operation against the seeded state with, in turn,
// each of its reads failing, each of its writes failing, every write
// conflicting and each stored record unreadable. An unreadable record must
// never be overwritten by the operation that could not read it.
func sweepFaults(t *testing.T, e *env, fs *faultStore, seed map[string][]byte, ops []faultOp, allWork bool) {
	t.Helper()
	ctx := t.Context()
	// silentBy holds, per operation, the faults it did not report; writers the
	// operations that write (negative when they fail with a working store).
	var silentBy [][]string
	var writers []int
	for _, op := range ops {
		fs.reset(seed)
		clean := op.run(ctx, e.s)
		loads, saves := fs.counts()
		silent := []string{}
		check := func(what string, err error) {
			if err == nil && clean == nil {
				silent = append(silent, what)
			}
		}
		for k := 1; k <= loads; k++ {
			fs.reset(seed)
			fs.failLoad = k
			check("load", op.run(ctx, e.s))
		}
		for k := 1; k <= saves; k++ {
			fs.reset(seed)
			fs.failSave = k
			check("save", op.run(ctx, e.s))
		}
		if saves > 0 && clean == nil {
			writers = append(writers, len(silentBy))
		} else if saves > 0 {
			writers = append(writers, -1-len(silentBy))
		}
		for _, key := range slices.Sorted(maps.Keys(seed)) {
			bad := maps.Clone(seed)
			bad[key] = []byte("{")
			fs.reset(bad)
			err := op.run(ctx, e.s)
			if got := string(fs.get(key)); err != nil && got != "{" && key != keySchema {
				t.Errorf("%s: failed with %v yet rewrote the unreadable %s to %q", op.name, err, key, got)
			}
		}
		silentBy = append(silentBy, silent)
		if allWork && clean != nil && loads > 0 && op.name != "Silence" && op.name != "ExpireSilence" {
			t.Errorf("%s: fails with a working store: %v", op.name, clean)
		}
	}
	// Every write conflicting makes each operation back off for over half a
	// second. No write lands then, so all of them run against the seed at once.
	fs.reset(seed)
	fs.conflict = true
	errs := make([]error, len(writers))
	var wg sync.WaitGroup
	for n, i := range writers {
		if i < 0 {
			i = -1 - i
		}
		wg.Go(func() { errs[n] = ops[i].run(ctx, e.s) })
	}
	wg.Wait()
	for n, i := range writers {
		if i >= 0 && errs[n] == nil {
			silentBy[i] = append(silentBy[i], "conflict")
		}
	}
	if got := fs.get(keySchema); string(got) != string(seed[keySchema]) {
		t.Errorf("a conflicting write changed the state")
	}
	for i, op := range ops {
		silent := silentBy[i]
		slices.Sort(silent)
		if len(silent) > 0 && !bestEffort[op.name] {
			t.Errorf("%s: reported success although the store failed (%v)", op.name, slices.Compact(silent))
		}
	}
}
