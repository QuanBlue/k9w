package backup

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

// Defaults of a restore.
const (
	// DefaultLockFor is how long the write lock holds if the restore dies.
	DefaultLockFor = 10 * time.Minute
	// DefaultSettle is how long the restore waits after taking the lock, and
	// again after writing the keys before it lets go: replicas read the keys
	// every RestorePoll.
	DefaultSettle = 3 * RestorePoll
	// RestorePoll is how often a running server reads the keys for a lock or
	// a finished restore (internal/app).
	RestorePoll = 2 * time.Second
)

// ErrLocked: another restore holds the lock.
var ErrLocked = errors.New("backup: another restore is running")

// ErrLockLost: the restore no longer holds its lock (it ran past LockFor,
// or the lock was removed or taken over): it stops before the next write.
var ErrLockLost = errors.New("backup: the restore lock was lost")

// RestoreOptions are the inputs of a restore.
type RestoreOptions struct {
	// Recipient encrypts the safety backup: the same passphrase as the
	// backup being restored.
	Recipient Recipient
	// Safety opens where the safety backup goes and names it.
	Safety func() (io.WriteCloser, string, error)
	// By names who restores, for the lock and the audit log ("" for the CLI).
	By string
	// Source names where the backup came from in the audit detail
	// ("s3" for the bucket; "" for a file).
	Source string
	// Version is the release of this binary.
	Version string
	Audit   audit.Auditor
	Now     func() time.Time
	LockFor time.Duration
	Settle  time.Duration
	// Sleep waits (tests replace it).
	Sleep func(context.Context, time.Duration) error
}

// Result is what a restore did.
type Result struct {
	RestoreID string
	// Written lists the parts written, in order.
	Written []string
	// Skipped lists parts left alone, with why.
	Skipped []string
	// Safety is the name of the safety backup and SafetySHA256 its hash.
	Safety, SafetySHA256 string
	// LockReleased is false when the lock is left to expire.
	LockReleased bool
}

// PartialError is a restore that stopped after writing some parts.
type PartialError struct {
	Part    string
	Written []string
	Safety  string
	Err     error
}

func (e *PartialError) Error() string {
	if len(e.Written) == 0 {
		return fmt.Sprintf("restore failed writing %s; nothing was written: %v", e.Part, e.Err)
	}
	return fmt.Sprintf("restore failed writing %s after writing %s: %v; the state is mixed: restore the safety backup %s (k9w restore --in %s), then 'k9w restore --unlock' if the lock is still held",
		e.Part, strings.Join(e.Written, ", "), e.Err, e.Safety, e.Safety)
}

func (e *PartialError) Unwrap() error { return e.Err }

func (o *RestoreOptions) defaults() {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.LockFor == 0 {
		o.LockFor = DefaultLockFor
	}
	if o.Settle == 0 {
		o.Settle = DefaultSettle
	}
	if o.Sleep == nil {
		o.Sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	if o.Audit == nil {
		o.Audit = audit.Nop{}
	}
}

// Restore replaces the whole state of env with a bundle from Open (steps 4 to
// 6 of the plan; steps 1 to 3 are Open, MakePreview and the confirmation):
//
//  1. take the write lock in the keys (replicas answer 503 meanwhile);
//  2. write a safety backup of the current state with the same recipient;
//  3. write every part with a compare-and-swap, the keys last; the user
//     records get versions above the current ones (rollback check) and new
//     session epochs (everyone signs in again), signed with the restored
//     integrity key; parts the backup lacks are emptied;
//  4. the keys carry a new restore ID: every server reloads;
//  5. release the lock and audit backup_restore.
//
// A failure before any part is written releases the lock and changes nothing.
// A failure after returns a *PartialError naming what was written; the lock
// is left to expire. Before each write the restore checks that it still holds
// the lock, within LockFor by its clock: past that, replicas resume with the
// old keys and another restore may take the lock over, so it stops
// (ErrLockLost) as a restore that failed part way.
func Restore(ctx context.Context, b *Bundle, env *Env, opts RestoreOptions) (*Result, error) {
	opts.defaults()
	if opts.Recipient == nil || opts.Safety == nil {
		return nil, errors.New("backup: a restore needs a safety backup")
	}
	for _, p := range parts() {
		if p.required && env.Backends[p.name] == nil {
			return nil, fmt.Errorf("backup: the installation has no store for %s", p.name)
		}
	}
	res := &Result{RestoreID: rand.Text()}
	lock := store.RestoreLock{ID: res.RestoreID, TTLSeconds: int64(max(opts.LockFor/time.Second, 1)), At: opts.Now().UTC(), By: opts.By}
	keysB := env.Backends[PartKeys]
	fail := func(part string, err error) (*Result, error) {
		pe := &PartialError{Part: part, Written: res.Written, Safety: res.Safety, Err: err}
		if len(res.Written) == 0 {
			res.LockReleased = releaseLock(context.WithoutCancel(ctx), keysB, lock.ID) == nil
		}
		opts.Audit.Record(audit.Event{Action: audit.BackupRestore, User: opts.By, Resource: "backup", Name: envName(env), Outcome: audit.Failure,
			Detail: sourceDetail(opts.Source) + fmt.Sprintf("sha256=%s part=%s written=%d", short(b.FileSHA256), part, len(res.Written))})
		return res, pe
	}

	if err := takeLock(ctx, keysB, lock, opts.Now()); err != nil {
		return nil, err
	}
	// Replicas see the lock within RestorePoll and refuse writes from then on;
	// a write accepted just before is in the safety backup, read after this.
	if err := opts.Sleep(ctx, opts.Settle); err != nil {
		return fail("lock", err)
	}

	// The safety backup: the state as it is now, whatever it holds.
	cur, err := collectRaw(ctx, env, opts)
	if err != nil {
		return fail("safety backup", err)
	}
	if err := writeSafety(cur, opts, res); err != nil {
		return fail("safety backup", err)
	}

	writes, skipped, err := prepare(b, cur, env, opts.Now())
	if err != nil {
		return fail("prepare", err)
	}
	res.Skipped = skipped

	for _, w := range writes {
		if err := holdsLock(ctx, keysB, lock, opts.Now()); err != nil {
			return fail(w.name, err)
		}
		var err error
		if w.name == PartKeys {
			err = writeKeys(ctx, keysB, w.data, lock)
		} else {
			err = writePart(ctx, env.Backends[w.name], w.data)
		}
		if p, _ := partByName(w.name); absent(p, err) {
			res.Skipped = append(res.Skipped, w.name+": the Secret does not exist here (an older chart); upgrade the chart and restore again to include it")
			continue
		}
		if err != nil {
			return fail(w.name, err)
		}
		res.Written = append(res.Written, w.name)
	}

	// Servers reload when they see the new restore ID; give them the time to
	// do it under the lock, then let go.
	_ = opts.Sleep(ctx, opts.Settle)
	res.LockReleased = releaseLock(context.WithoutCancel(ctx), keysB, lock.ID) == nil
	opts.Audit.Record(audit.Event{Action: audit.BackupRestore, User: opts.By, Resource: "backup", Name: envName(env), Outcome: audit.Success,
		Detail: restoreDetail(opts.Source, b, res)})
	return res, nil
}

// restoreDetail is the audit detail of a successful restore. The log refuses a
// detail over 160 characters as a whole ("<invalid>"), so the hashes are cut to
// 16 characters (as backup_upload does): the worst case stays under it.
func restoreDetail(source string, b *Bundle, res *Result) string {
	c := b.Manifest.Counts
	return sourceDetail(source) + fmt.Sprintf("sha256=%s users=%d admins=%d clusters=%d conversations=%d from=%s safety=%s",
		short(b.FileSHA256), c.Users, c.Admins, c.Clusters, c.Conversations, b.Manifest.Mode, short(res.SafetySHA256))
}

func short(s string) string {
	if len(s) > 16 {
		return s[:16]
	}
	return s
}

// envName names an installation in the audit log.
func envName(env *Env) string {
	if env.Mode == ModeCluster {
		return env.Namespace
	}
	return "local"
}

type partWrite struct {
	name string
	data map[string][]byte
}

// prepare computes what is written to every part, before anything is.
func prepare(b *Bundle, cur *Bundle, env *Env, now time.Time) ([]partWrite, []string, error) {
	var out []partWrite
	var skipped []string
	for _, p := range parts() {
		if env.Backends[p.name] == nil {
			if _, ok := b.Parts[p.name]; ok {
				skipped = append(skipped, p.name+": not used in "+env.Mode+" mode")
			}
			continue
		}
		if _, ok := b.Parts[p.name]; !ok && p.cluster {
			skipped = append(skipped, p.name+": the backup has none; what is set here stays")
			continue
		}
		if keepsUserLog(b, cur.Parts[PartKeys], p.name) {
			skipped = append(skipped, p.name+": "+keptUserLogNote)
			continue
		}
		data := maps.Clone(b.Parts[p.name])
		if data == nil {
			data = map[string][]byte{}
		}
		switch p.name {
		case PartUsers:
			ik, pending := store.IntegrityKeyOf(b.Parts[PartKeys])
			// A safety backup restored with its problems: a record that does
			// not verify is written as it is, so it stays refused; re-signing
			// it would make a tampered record valid.
			bad := map[string]bool{}
			if b.unchecked {
				bad = store.UnverifiedUsers(data, ik, pending)
			}
			good := maps.Clone(data)
			maps.DeleteFunc(good, func(name string, _ []byte) bool { return bad[name] })
			out, err := store.RestampUsers(good, cur.Parts[PartUsers], ik)
			if err != nil {
				return nil, nil, fmt.Errorf("users: %w", err)
			}
			for name := range bad {
				out[name] = data[name]
			}
			data = out
		case PartAIUsage:
			// What was used today stays used (state-4).
			d, err := ai.KeepUsedToday(data, cur.Parts[PartAIUsage], now)
			if err != nil {
				return nil, nil, fmt.Errorf("assistant usage: %w", err)
			}
			data = d
		case PartStats:
			if raw := data[stats.DataKey]; env.Mode == ModeCluster && len(raw) > 0 {
				// A stats.json of local mode is plain JSON of any size; a
				// Secret keeps it compressed and bounded.
				s, err := stats.ForSecret(raw)
				if err != nil {
					return nil, nil, fmt.Errorf("statistics: %w", err)
				}
				data[stats.DataKey] = s
			}
		case PartUserStats:
			if raw := data[stats.DataKey]; env.Mode == ModeCluster && len(raw) > 0 {
				s, err := stats.UsersForSecret(raw)
				if err != nil {
					return nil, nil, fmt.Errorf("statistics per user: %w", err)
				}
				data[stats.DataKey] = s
			}
		case PartRightSizing:
			if raw := data[rightsizing.DataKey]; env.Mode == ModeCluster && len(raw) > 0 {
				s, err := rightsizing.ForSecret(raw)
				if err != nil {
					return nil, nil, fmt.Errorf("right-sizing: %w", err)
				}
				data[rightsizing.DataKey] = s
			}
		case PartSecurity:
			oldKey := store.KeyOf(cur.Parts[PartKeys], store.DataKeyConv)
			if err := secscan.CheckState(cur.Parts[PartSecurity], oldKey); errors.Is(err, store.ErrNewerSchema) {
				return nil, nil, fmt.Errorf("%w: the target has newer security check state", ErrNewer)
			}
			if !b.unchecked {
				key := store.KeyOf(b.Parts[PartKeys], store.DataKeyConv)
				if err := secscan.RestoreState(data, key); err != nil {
					return nil, nil, fmt.Errorf("security check: %w", err)
				}
			}
		case PartAlertmanager:
			// Only the configuration and the silences come back; the
			// external alerts, tokens, notification log and history stay.
			if _, ok := b.Parts[p.name]; !ok {
				skipped = append(skipped, p.name+": the backup has none; what is set here stays")
				continue
			}
			data = alerts.AMRestore(data, cur.Parts[PartAlertmanager])
		case PartKeys:
			delete(data, store.KeyRestoreLock)
			delete(data, store.KeyRestoreID)
			// The installation stays itself; without an ID, its next start
			// makes one.
			delete(data, store.KeyInstallation)
			if id := cur.Parts[PartKeys][store.KeyInstallation]; len(id) > 0 {
				data[store.KeyInstallation] = id
			}
		}
		out = append(out, partWrite{name: p.name, data: data})
	}
	return out, skipped, nil
}

// collectRaw reads the current state for the safety backup, without the
// checks of an export: a damaged state is what one restores over.
func collectRaw(ctx context.Context, env *Env, opts RestoreOptions) (*Bundle, error) {
	snaps, err := snapshot(ctx, env, func(string) bool { return true })
	if err != nil {
		return nil, err
	}
	b := &Bundle{Parts: map[string]map[string][]byte{}, Values: env.Values}
	for name, s := range snaps {
		data := maps.Clone(s.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		if name == PartKeys {
			delete(data, store.KeyRestoreLock)
			delete(data, store.KeyRestoreID)
		}
		b.Parts[name] = data
	}
	sm := summarize(b.Parts)
	b.Manifest = Manifest{K9WVersion: opts.Version, Created: opts.Now().UTC(), Mode: env.Mode, Namespace: env.Namespace,
		ExternalURL: env.ExternalURL, Conversations: true, Counts: sm.Counts,
		Installation: store.InstallationID(b.Parts[PartKeys]), Safety: true}
	return b, nil
}

func writeSafety(cur *Bundle, opts RestoreOptions, res *Result) error {
	w, name, err := opts.Safety()
	if err != nil {
		return err
	}
	out, err := Write(w, cur, 0, opts.Recipient)
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	res.Safety, res.SafetySHA256 = name, out.SHA256
	return nil
}

// writePart replaces the data of b, whatever a replica wrote meanwhile.
func writePart(ctx context.Context, b store.Backend, data map[string][]byte) error {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := b.Load(ctx)
		if err != nil {
			return err
		}
		err = b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// writeKeys writes the restored keys with the new restore ID, keeping the
// lock, if the lock is still this restore's.
func writeKeys(ctx context.Context, b store.Backend, data map[string][]byte, lock store.RestoreLock) error {
	lb, err := json.Marshal(lock)
	if err != nil {
		return err
	}
	data = maps.Clone(data)
	data[store.KeyRestoreID] = []byte(lock.ID)
	data[store.KeyRestoreLock] = lb
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := b.Load(ctx)
		if err != nil {
			return err
		}
		if l, ok := store.ReadRestoreLock(snap.Data); !ok || l.ID != lock.ID {
			return errors.New("the restore lock was lost (removed, or taken over as abandoned) before the keys were written")
		}
		err = b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// holdsLock reports ErrLockLost unless the keys still hold this restore's
// lock and now is within its time (lock.At is this restore's clock).
func holdsLock(ctx context.Context, b store.Backend, lock store.RestoreLock, now time.Time) error {
	if !now.Before(lock.At.Add(lock.TTL())) {
		return fmt.Errorf("%w: the restore ran past its %s; replicas may have written meanwhile", ErrLockLost, lock.TTL())
	}
	snap, err := b.Load(ctx)
	if err != nil {
		return fmt.Errorf("reading the keys: %w", err)
	}
	if l, ok := store.ReadRestoreLock(snap.Data); !ok || l.ID != lock.ID {
		return fmt.Errorf("%w (removed, or taken over as abandoned)", ErrLockLost)
	}
	return nil
}

// takeLock writes the lock into the keys, unless another restore holds one.
func takeLock(ctx context.Context, b store.Backend, lock store.RestoreLock, now time.Time) error {
	lb, err := json.Marshal(lock)
	if err != nil {
		return err
	}
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := b.Load(ctx)
		if err != nil {
			return fmt.Errorf("reading the keys: %w", err)
		}
		if l, ok := store.ReadRestoreLock(snap.Data); ok && !l.Stale(now) {
			by := l.By
			if by == "" {
				by = "the CLI"
			}
			return fmt.Errorf("%w (started by %s at %s by its clock, for %s; if it died, 'k9w restore --unlock' removes the lock)", ErrLocked, by, l.At.UTC().Format(time.RFC3339), l.TTL())
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[store.KeyRestoreLock] = lb
		err = b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return fmt.Errorf("taking the restore lock: %w", err)
		}
		return nil
	}
	return store.ErrConflict
}

// releaseLock removes the lock if it is id's ("" removes any lock).
func releaseLock(ctx context.Context, b store.Backend, id string) error {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := b.Load(ctx)
		if err != nil {
			return err
		}
		raw, ok := snap.Data[store.KeyRestoreLock]
		if !ok {
			return nil
		}
		var l store.RestoreLock
		if id != "" && json.Unmarshal(raw, &l) == nil && l.ID != id {
			return nil // someone else's
		}
		data := maps.Clone(snap.Data)
		delete(data, store.KeyRestoreLock)
		err = b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// Unlock removes the restore lock of env, whoever holds it: the way out after
// a restore that died. It reports whether there was one.
func Unlock(ctx context.Context, env *Env) (bool, error) {
	b := env.Backends[PartKeys]
	snap, err := b.Load(ctx)
	if err != nil {
		return false, err
	}
	if _, ok := snap.Data[store.KeyRestoreLock]; !ok {
		return false, nil
	}
	return true, releaseLock(ctx, b, "")
}

// sourceDetail starts the audit detail of a restore from elsewhere than a
// file ("source=s3 "): first, so that the 160 characters of a detail never
// cut it.
func sourceDetail(s string) string {
	if s == "" {
		return ""
	}
	return "source=" + s + " "
}
