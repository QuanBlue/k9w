package objbackup

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// The scheduler's shared entry. In a cluster it is the data key
// "backup-schedule" of the Secret k9w-activity: every replica already reads
// and updates that Secret (session activity, which keeps the other keys of the
// map), it is not part of a backup (a restore does not bring back an old
// schedule state), and the chart's Role covers it, so no Lease (whose create
// cannot be limited to a name) and no new RBAC. In local mode it is the file
// backup-schedule.json next to the users file.
//
// A run is claimed with a compare-and-swap of the entry. The claim holds no
// expiry time, because hosts' clocks differ: each process counts its TTL from
// when it first saw that claim ID, by its own clock, as the restore lock does
// (store.LockClock).

// DataKey is the key of the entry in its store.
const DataKey = "backup-schedule"

// Claim is a run in progress.
type Claim struct {
	ID string `json:"id"`
	// Slot is the scheduled time it runs for (zero for a manual run).
	Slot    time.Time `json:"slot,omitzero"`
	Trigger string    `json:"trigger"`
	// By names the replica (pod) that runs it.
	By         string    `json:"by,omitempty"`
	At         time.Time `json:"at"`
	TTLSeconds int64     `json:"ttlSeconds"`
}

// Result is a finished run.
type Result struct {
	ID       string    `json:"id"`
	Trigger  string    `json:"trigger"`
	Slot     time.Time `json:"slot,omitzero"`
	By       string    `json:"by,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	OK       bool      `json:"ok"`
	// Key, Bytes and SHA256 describe the uploaded object.
	Key    string `json:"key,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	// Error says why it failed (never a credential).
	Error string `json:"error,omitempty"`
	// Deleted counts the old backups removed after the upload; PruneError
	// says why some were not (the upload itself succeeded).
	Deleted    int    `json:"deleted,omitempty"`
	PruneError string `json:"pruneError,omitempty"`
}

// State is the entry.
type State struct {
	Run *Claim `json:"run,omitempty"`
	// Done is the latest scheduled slot handled: run, or given up after
	// MaxAttempts.
	Done time.Time `json:"done,omitzero"`
	// Retry is the slot whose run failed, Attempts how often, and RetryAfter
	// when the next attempt may start (by the clock of the replica that
	// failed; RetryDelay is far above the clock differences of a cluster).
	Retry      time.Time `json:"retry,omitzero"`
	Attempts   int       `json:"attempts,omitempty"`
	RetryAfter time.Time `json:"retryAfter,omitzero"`
	Last       *Result   `json:"last,omitempty"`
	LastOK     *Result   `json:"lastOK,omitempty"`
}

func decodeState(data map[string][]byte) State {
	var s State
	if raw := data[DataKey]; len(raw) > 0 {
		// A damaged entry starts over: the worst case is one more backup.
		if json.Unmarshal(raw, &s) != nil {
			return State{}
		}
	}
	return s
}

// claimClock decides, in one process, whether a claim still holds: for its
// TTL from when this process first saw its ID.
type claimClock struct {
	mu    sync.Mutex
	id    string
	first time.Time
}

func (c *claimClock) active(cl *Claim, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl == nil || cl.ID == "" || cl.TTLSeconds <= 0 {
		c.id = ""
		return false
	}
	if cl.ID != c.id {
		c.id, c.first = cl.ID, now
	}
	// The entry is shared and writable by whoever can write the Secret: a TTL
	// of years (or one that overflows a Duration) would hold off every replica
	// for good. Never longer than twice what this build claims for.
	secs := min(cl.TTLSeconds, int64(2*ClaimTTL/time.Second))
	return now.Sub(c.first) < time.Duration(secs)*time.Second
}

// errNotNow: the entry changed so that this process must not run (another
// replica claimed the slot, or it was done meanwhile).
var errNotNow = errors.New("objbackup: not this replica's run")

// update applies fn to the entry with a compare-and-swap, retrying on
// conflicts. fn returns errNotNow to leave the entry as it is.
func update(ctx context.Context, b store.Backend, fn func(*State) error) (State, error) {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return State{}, err
		}
		snap, err := b.Load(ctx)
		if err != nil {
			return State{}, err
		}
		s := decodeState(snap.Data)
		if err := fn(&s); err != nil {
			return s, err
		}
		raw, err := json.Marshal(s)
		if err != nil {
			return s, err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[DataKey] = raw
		err = b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return s, err
	}
	return State{}, store.ErrConflict
}

// Read returns the entry.
func Read(ctx context.Context, b store.Backend) (State, error) {
	snap, err := b.Load(ctx)
	if err != nil {
		return State{}, err
	}
	return decodeState(snap.Data), nil
}
