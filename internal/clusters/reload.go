package clusters

// A store that several replicas write (Options.MaxStale > 0): each replica
// reads it again regularly (Reload) and before every change of its own.

import (
	"context"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Reload applies what changed in the store since it was last read: clusters
// added, changed or removed and access tables. Whatever an account lost is
// closed like after a change made here (OnGone, OnAccessChange).
func (r *Registry) Reload(ctx context.Context) error {
	st := r.store // set by Configure, before serving
	if st == nil {
		return nil
	}
	started := r.opt.Now()
	snap, err := st.b.Load(ctx)
	if err != nil {
		return err
	}
	// Nothing changed: fresh, without waiting for a change in progress.
	if v := r.version.Load(); v != nil && *v == snap.Version {
		r.markSynced(started)
		return nil
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	return r.syncLocked(ctx)
}

// freshLocked reads the store before a change, so that the change is made to
// what is stored now and not to what this replica saw last. Call it with wmu
// held. With one writer the store is applied again only when its version moved:
// the CLI (k9w user delete, k9w cluster) writes it while the server runs
// (authz-5 of assessment 1: the server saved its old table over the CLI's
// change and brought deleted rows back).
func (r *Registry) freshLocked(ctx context.Context) error {
	if r.store == nil {
		return nil
	}
	if r.opt.MaxStale > 0 {
		return r.syncLocked(ctx)
	}
	snap, err := r.store.b.Load(ctx)
	if err != nil {
		return err
	}
	if v := r.version.Load(); v != nil && *v == snap.Version {
		return nil
	}
	return r.applySnapLocked(ctx, snap)
}

func (r *Registry) syncLocked(ctx context.Context) error {
	snap, err := r.store.b.Load(ctx)
	if err != nil {
		return err
	}
	return r.applySnapLocked(ctx, snap)
}

func (r *Registry) applySnapLocked(ctx context.Context, snap store.Snapshot) error {
	started := r.opt.Now()
	if err := r.applyLocked(ctx, snap); err != nil {
		return err
	}
	r.version.Store(&snap.Version)
	r.markSynced(started)
	r.unread.Store(false)
	return nil
}

func (r *Registry) markSynced(at time.Time) {
	for {
		old := r.synced.Load()
		if old != nil && !at.After(*old) {
			return
		}
		if r.synced.CompareAndSwap(old, &at) {
			return
		}
	}
}

// stale reports that the registry may no longer know who has access: the
// shared store was not read for longer than MaxStale.
func (r *Registry) stale() bool {
	if r.opt.MaxStale <= 0 || r.store == nil {
		return false
	}
	at := r.synced.Load()
	return at == nil || r.opt.Now().Sub(*at) > r.opt.MaxStale
}

// staleGroupsIn lists sorted unique group subjects in table that are not in the
// live group allowlist (auth.groups).
func (r *Registry) staleGroupsIn(table []AccessEntry) []string {
	allowed := r.groupSource().Allowed()
	var out []string
	for _, e := range table {
		if e.Subject == SubjectGroup && !slices.Contains(allowed, e.Name) {
			out = append(out, e.Name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// matches reports whether a stored cluster is still what e serves.
func (r *Registry) matches(c Stored, e *entry) bool {
	acc := r.accessOf(e)
	return c.DisplayName == e.stored.DisplayName && c.Creds == e.stored.Creds &&
		c.RBACApplied == acc.applied && sameAccess(normalAccess(c.Access), acc.entries)
}

// applyLocked makes the registry serve what a snapshot holds. Entries whose
// connection did not change are kept, with their health and monitor.
func (r *Registry) applyLocked(ctx context.Context, snap store.Snapshot) error {
	current := r.snapshotEntriesLocked()

	next := map[string]*entry{}
	shadowed := map[string]bool{}
	added := r.populateStaticLocked(next, current)
	for _, c := range r.store.parse(snap) {
		if _, isStatic := r.static[c.ID]; isStatic {
			shadowed[c.ID] = true
			r.opt.Logger.Warn("clusters: Helm-managed cluster is shadowing a stored console cluster in k9w-clusters", "cluster", c.ID)
			continue
		}
		if old := current[c.ID]; old != nil && old.stored.Creds == c.Creds && old.stored.DisplayName == c.DisplayName {
			next[c.ID] = old
			was, now := r.accessOf(old), &accessState{entries: normalAccess(c.Access), applied: c.RBACApplied}
			if same := sameAccess(was.entries, now.entries); !same || was.applied != now.applied {
				old.acc.Store(now)
				if !same {
					r.accessChanged(c.ID)
				}
			}
			continue
		}
		f, err := r.build(c)
		if err != nil {
			r.opt.Logger.Warn("clusters: skipping a stored cluster that cannot be used", "cluster", c.ID, "reason", err.Error())
			continue
		}
		e := newEntry(c, f)
		next[c.ID] = e
		added = append(added, e)
	}
	r.mu.Lock()
	r.entries = next
	r.shadowed = shadowed
	r.mu.Unlock()
	for id, old := range current {
		e := next[id]
		if e == old {
			continue
		}
		stopEntry(old)
		switch {
		case e == nil || e.stored.Creds != old.stored.Creds:
			r.gone(id)
		case !sameAccess(r.accessOf(old).entries, r.accessOf(e).entries):
			r.accessChanged(id)
		}
	}
	for _, e := range added {
		r.startEntry(e)
	}
	r.setLooks(snap)
	r.setDebugs(snap, true)
	return r.applyPrimaryLocked(ctx, snap)
}

func (r *Registry) applyPrimaryLocked(ctx context.Context, snap store.Snapshot) error {
	entries, applied, found, err := r.store.parsePrimary(snap)
	var next *accessState
	switch {
	case err != nil:
		r.opt.Logger.Warn("clusters: the access table of the primary cluster is refused; only administrators have access until they save one", "reason", err.Error())
		next = &accessState{entries: []AccessEntry{}, applied: AppliedBaseline}
	case found:
		r.primarySaved = true
		next = &accessState{entries: entries, applied: applied}
	case r.primarySaved:
		// It existed: its removal must not widen access to the default table.
		r.opt.Logger.Warn("clusters: the access table of the primary cluster is gone from the store; only administrators have access until they save one")
		next = &accessState{entries: []AccessEntry{}, applied: AppliedBaseline}
	default:
		return r.loadPrimaryAccess(ctx)
	}
	old := r.accessOf(r.primary)
	r.primary.acc.Store(next)
	if !sameAccess(old.entries, next.entries) {
		r.accessChanged(DefaultID)
	}
	return nil
}
