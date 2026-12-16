package clusters

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// accessState is the access table of a cluster and the hash of the manifest the
// admin last applied. It is replaced as a whole, never changed in place, so that
// a request reads it without a lock.
type accessState struct {
	entries []AccessEntry
	applied string
}

// accessOf is the access table of e. The primary cluster has the table of the
// migration (its group allowlist) only after a read of the store found no saved
// table; without a store, where no administrator can assign namespaces, the
// allowlist keeps its roles on all namespaces (allowlistAccess). A store that
// could not be read gives administrators only (see unreadLocked).
func (r *Registry) accessOf(e *entry) *accessState {
	if st := e.acc.Load(); st != nil {
		return st
	}
	if r.store == nil {
		return &accessState{entries: allowlistAccess(r.groupSource().Allowed()), applied: AppliedBaseline}
	}
	return &accessState{entries: MigrateAccess(r.groupSource().Allowed()), applied: AppliedBaseline}
}

// rbacState is the hash of the manifest as it is now and whether it differs from
// the one the admin applied.
func (r *Registry) rbacState(e *entry, st *accessState) (hash string, stale bool) {
	hash = ManifestHash(r.manifest(e.id, st.entries))
	if r.sharedOf(e).shared() {
		return hash, false // nothing to apply for the table: the kubeconfig's identity is used as it is
	}
	return hash, st.applied != AppliedBaseline && st.applied != hash
}

// loadPrimaryAccess reads the table of the primary cluster, or saves the one the
// migration makes from the group allowlist (every group that could use the
// cluster keeps its role; nobody loses access). A table that does not open is
// refused: until an administrator saves a new one, only they have access.
// The error is a read or write that failed. Call it with wmu held.
func (r *Registry) loadPrimaryAccess(ctx context.Context) error {
	if r.store == nil {
		r.primary.acc.Store(nil)
		return nil
	}
	entries, applied, found, err := r.store.LoadPrimaryAccess(ctx)
	if err == nil && !found {
		seed := &accessState{entries: MigrateAccess(r.groupSource().Allowed()), applied: AppliedBaseline}
		written, serr := r.store.seedPrimaryAccess(ctx, seed.entries, seed.applied, r.opt.Now())
		switch {
		case serr != nil:
			r.opt.Logger.Warn("clusters: cannot save the access table of the primary cluster", "reason", serr.Error())
			r.primary.acc.Store(nil) // the read found no table: the allowlist applies
			r.unread.Store(false)
			return serr
		case written:
			r.primarySaved = true
			r.primary.acc.Store(seed)
			return nil
		}
		// Another process saved one meanwhile: that one applies.
		entries, applied, found, err = r.store.LoadPrimaryAccess(ctx)
		if err == nil && !found {
			err = errors.New("the table disappeared while it was read")
		}
	}
	switch {
	case err != nil && found:
		r.opt.Logger.Warn("clusters: the access table of the primary cluster is refused; only administrators have access until they save one", "reason", err.Error())
		r.primary.acc.Store(&accessState{entries: []AccessEntry{}, applied: AppliedBaseline})
	case err != nil:
		r.unreadLocked(err)
		return err
	default:
		r.primarySaved = true
		r.primary.acc.Store(&accessState{entries: entries, applied: applied})
	}
	r.unread.Store(false)
	return nil
}

// unreadLocked is the answer to a store that could not be read: whether a table
// was saved is not known, so until a read succeeds only administrators have
// access to the primary cluster (a table that was read before stays). The
// allowlist is not the answer: it can give back what an administrator removed.
// With one writer the store is read again in the background (see retryRead).
// Call it with wmu held.
func (r *Registry) unreadLocked(err error) {
	r.opt.Logger.Warn("clusters: cannot read the access table of the primary cluster; only administrators have access until it is read", "reason", err.Error())
	if r.primary.acc.Load() == nil {
		r.primary.acc.Store(&accessState{entries: []AccessEntry{}, applied: AppliedBaseline})
	}
	r.unread.Store(true)
	r.retryLocked()
}

// Unread reports that the store could not be read, so that the access table of
// the primary cluster is not known (administrators only, until it is).
func (r *Registry) Unread() bool { return r.unread.Load() }

// retryLocked starts the background read of a store that a single writer could
// not read, once the monitor runs. Call it with wmu held.
func (r *Registry) retryLocked() {
	if r.opt.MaxStale > 0 || r.monCtx == nil || r.retrying {
		return // with several writers the replica loop reads the store regularly
	}
	r.retrying = true
	go r.retryRead(r.monCtx)
}

// retryRead reads the store again, with a growing pause, until a read succeeds
// or ctx ends.
func (r *Registry) retryRead(ctx context.Context) {
	wait := min(r.opt.MonitorInterval, 5*time.Second)
	for {
		select {
		case <-ctx.Done():
			r.wmu.Lock()
			r.retrying = false
			r.wmu.Unlock()
			return
		case <-time.After(wait):
		}
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		r.wmu.Lock()
		err := r.syncLocked(rctx)
		cancel()
		if err == nil && !r.unread.Load() {
			r.retrying = false
			r.wmu.Unlock()
			r.opt.Logger.Info("clusters: the store can be read again")
			return
		}
		r.wmu.Unlock()
		wait = min(wait*2, r.opt.MonitorMaxBackoff)
	}
}

// DropUser removes the rows that name the account username from the access
// table of every cluster, so that an account created later with the same name
// does not inherit them. A table that cannot be written is an error; the others
// are still done.
func (r *Registry) DropUser(ctx context.Context, username string) error {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return err
	}
	ids := []string{DefaultID}
	r.mu.RLock()
	for id := range r.entries {
		ids = append(ids, id)
	}
	r.mu.RUnlock()
	var errs []error
	for _, id := range ids {
		e := r.lookup(id)
		if e == nil || e.managed {
			continue
		}
		old := r.accessOf(e)
		clean := slices.DeleteFunc(slices.Clone(old.entries), func(a AccessEntry) bool {
			return a.Subject == SubjectUser && a.Name == username
		})
		if len(clean) == len(old.entries) {
			continue
		}
		if _, err := r.storeAccessLocked(ctx, id, clean, nil); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// settled gives a state whose applied marker is a hash: the baseline becomes the
// hash of the manifest the cluster has been running with, before the table changes.
func (r *Registry) settled(e *entry, st *accessState) string {
	if st.applied == AppliedBaseline {
		return ManifestHash(r.manifest(e.id, st.entries))
	}
	return st.applied
}

// allowedWithExisting returns the live group allowlist plus any custom-role
// group names already stored in existing, so unrelated saves preserve stale
// rows instead of rejecting or stripping them while still rejecting new rows
// for groups outside auth.groups.
func (r *Registry) allowedWithExisting(existing []AccessEntry) []string {
	allowed := slices.Clone(r.groupSource().Allowed())
	for _, e := range existing {
		if e.Subject == SubjectGroup && e.Role == RoleCustom && !slices.Contains(allowed, e.Name) {
			allowed = append(allowed, e.Name)
		}
	}
	return allowed
}

// SetAccess replaces the access table of a cluster (the primary one included).
// The manifest is out of date until MarkApplied: users that lost access lose
// what they have open at once.
func (r *Registry) SetAccess(ctx context.Context, id string, table []AccessEntry) (AdminInfo, error) {
	if e := r.lookup(id); e != nil && e.managed {
		return AdminInfo{}, ErrManaged
	}
	if r.store == nil && id != DefaultID && id != "" {
		return AdminInfo{}, ErrNoStore
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return AdminInfo{}, err
	}
	var existing []AccessEntry
	if e := r.lookup(id); e != nil {
		existing = r.accessOf(e).entries
	}
	clean, err := CleanAccess(table, r.allowedWithExisting(existing))
	if err != nil {
		return AdminInfo{}, err
	}
	return r.setAccessLocked(ctx, id, clean, nil)
}

// StoreAccess is SetAccess for the CLI (`k9w cluster access --set`), where the
// primary cluster has no factory to describe it with.
func (r *Registry) StoreAccess(ctx context.Context, id string, table []AccessEntry) error {
	if r.store == nil {
		return ErrNoStore
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return err
	}
	var existing []AccessEntry
	if e := r.lookup(id); e != nil {
		existing = r.accessOf(e).entries
	}
	clean, err := CleanAccess(table, r.allowedWithExisting(existing))
	if err != nil {
		return err
	}
	_, err = r.storeAccessLocked(ctx, id, clean, nil)
	return err
}

// setAccessLocked stores clean. applied, when not nil, is the new applied marker;
// nil keeps the hash of the manifest that was applied.
func (r *Registry) setAccessLocked(ctx context.Context, id string, clean []AccessEntry, applied *string) (AdminInfo, error) {
	e, err := r.storeAccessLocked(ctx, id, clean, applied)
	if err != nil {
		return AdminInfo{}, err
	}
	return r.adminInfo(e), nil
}

// storeAccessLocked is setAccessLocked without the answer, which needs the
// cluster's factory (the primary one has none in the CLI).
func (r *Registry) storeAccessLocked(ctx context.Context, id string, clean []AccessEntry, applied *string) (*entry, error) {
	e := r.lookup(id)
	if e == nil {
		return nil, ErrUnknown
	}
	if e.managed {
		return nil, ErrManaged
	}
	old := r.accessOf(e)
	// A new row above what the kubeconfig of a shared-identity cluster can back is refused.
	if err := checkCeiling(r.sharedOf(e), old.entries, clean); err != nil {
		return nil, err
	}
	// On the in-cluster primary cluster with a known rbac.accessNamespaces list,
	// new namespace-scoped rows outside that list are refused; existing rows stay.
	if err := r.checkAccessNamespaces(e, old.entries, clean); err != nil {
		return nil, err
	}
	next := &accessState{entries: clean, applied: r.settled(e, old)}
	if applied != nil {
		next.applied = *applied
	}
	if err := r.persistAccess(ctx, e, next); err != nil {
		return nil, err
	}
	e.acc.Store(next)
	e.invalidateAccessCheck()
	if !sameAccess(old.entries, next.entries) {
		r.accessChanged(e.id)
	}
	return e, nil
}

// persistAccess writes the state of e to the store. With a shared store it
// fails with store.ErrConflict if someone else changed the record meanwhile.
func (r *Registry) persistAccess(ctx context.Context, e *entry, st *accessState) error {
	if e.primary {
		switch {
		case r.store == nil:
			return nil // kept in memory only
		case r.opt.MaxStale > 0:
			was := r.accessOf(e)
			err := r.store.savePrimaryAccessIf(ctx, st.entries, st.applied, r.opt.Now(), func(cur []AccessEntry, applied string) bool {
				return applied == was.applied && sameAccess(cur, was.entries)
			})
			if err == nil {
				r.primarySaved = true
			}
			return err
		}
		return r.store.SavePrimaryAccess(ctx, st.entries, st.applied, r.opt.Now())
	}
	if r.store == nil {
		return ErrNoStore
	}
	cur := e.stored
	cur.Access, cur.RBACApplied = st.entries, st.applied
	cur.UpdatedAt = r.opt.Now().UTC()
	return r.replace(ctx, e, cur)
}

// replace overwrites the stored cluster of e with next.
func (r *Registry) replace(ctx context.Context, e *entry, next Stored) error {
	if r.opt.MaxStale > 0 {
		return r.store.replaceIf(ctx, next, func(cur Stored) bool { return r.matches(cur, e) })
	}
	return r.store.Replace(ctx, next)
}

// MarkApplied records that the admin applied the manifest as it is now.
func (r *Registry) MarkApplied(ctx context.Context, id string) (AdminInfo, error) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return AdminInfo{}, err
	}
	e := r.lookup(id)
	if e == nil {
		return AdminInfo{}, ErrUnknown
	}
	if e.managed {
		return AdminInfo{}, ErrManaged
	}
	st := r.accessOf(e)
	hash := ManifestHash(r.manifest(e.id, st.entries))
	next := &accessState{entries: st.entries, applied: hash}
	if err := r.persistAccess(ctx, e, next); err != nil {
		return AdminInfo{}, err
	}
	e.acc.Store(next)
	e.invalidateAccessCheck()
	return r.adminInfo(e), nil
}

// Access returns the table of a cluster.
func (r *Registry) Access(id string) ([]AccessEntry, error) {
	e := r.lookup(id)
	if e == nil {
		return nil, ErrUnknown
	}
	return cloneAccess(r.accessOf(e).entries), nil
}

// PrimaryGroups are the groups k9w impersonates on the primary cluster for a
// member of group, from that cluster's access table (its implicit
// k9w:super-admin row included): the role groups (k9w:viewer, k9w:admin,
// k9w:ns:<ns>:<role>, ...) or the group itself for a custom row. Empty: the
// table gives the group nothing. k9w never impersonates the group's own name
// unless a custom row says so.
func (r *Registry) PrimaryGroups(group string) []string {
	if r.primary == nil {
		return nil
	}
	return Compute(r.appliedTable(r.primary), "", []string{group}, r.groupSource().Allowed()).Groups
}

// accessFromSpec is the table a spec carries: access, or the old allowedGroups
// as the table that gives those groups the role they had. given is false when
// the spec has neither; a spec with both is refused.
func (r *Registry) accessFromSpec(spec Spec) (table []AccessEntry, given bool, err error) {
	return r.accessFromSpecFor(spec, nil)
}

func (r *Registry) accessFromSpecFor(spec Spec, existing []AccessEntry) (table []AccessEntry, given bool, err error) {
	allowed := r.allowedWithExisting(existing)
	switch {
	case spec.Access != nil && spec.AllowedGroups != nil:
		return nil, false, invalid("access", "send access or allowedGroups, not both")
	case spec.Access != nil:
		t, err := CleanAccess(*spec.Access, allowed)
		return t, true, err
	case spec.AllowedGroups != nil:
		gs, err := cleanGroups(*spec.AllowedGroups)
		if err != nil {
			return nil, false, err
		}
		t := slices.DeleteFunc(MigrateAccess(gs), func(e AccessEntry) bool {
			return e.Role == RoleCustom && !slices.Contains(allowed, e.Name)
		})
		return t, true, nil
	}
	return []AccessEntry{}, false, nil
}

// updatePrimary changes the access table of the primary cluster: it has nothing
// else to change here (its credentials are k9w's own).
func (r *Registry) updatePrimary(ctx context.Context, spec Spec) (AdminInfo, error) {
	other := spec.DisplayName != "" || spec.Kubeconfig != "" || spec.Context != "" || spec.Server != "" || spec.CAData != "" ||
		spec.Token != "" || spec.ClientCert != "" || spec.ClientKey != "" || spec.Insecure != nil || spec.Label != nil || spec.Color != nil
	if other {
		return AdminInfo{}, invalid("id", "the primary cluster has only its access table to change here")
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return AdminInfo{}, err
	}
	cur := r.accessOf(r.primary).entries
	table, given, err := r.accessFromSpecFor(spec, cur)
	if err != nil {
		return AdminInfo{}, err
	}
	if !given {
		return r.adminInfo(r.primary), nil
	}
	if spec.Delegated && !r.sameKeptRows(cur, table) {
		return AdminInfo{}, ErrAdminRows
	}
	return r.setAccessLocked(ctx, DefaultID, table, nil)
}

// GrantGroup gives a group that was just added to the group allowlist (with
// bindings the groups API made on the cluster k9w runs in) access to the primary
// cluster as a custom entry: its members are impersonated with the group, and
// the bindings decide what they may do. It keeps what is there.
func (r *Registry) GrantGroup(ctx context.Context, group string) error {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return err
	}
	cur := r.accessOf(r.primary).entries
	if slices.ContainsFunc(cur, func(e AccessEntry) bool { return e.Subject == SubjectGroup && e.Name == group }) {
		return nil
	}
	next, err := CleanAccess(append(cloneAccess(cur), AccessEntry{Subject: SubjectGroup, Name: group, Role: RoleCustom, Namespaces: []string{}}), append(r.allowedWithExisting(cur), group))
	if err != nil {
		return err
	}
	_, err = r.setAccessLocked(ctx, DefaultID, next, nil)
	return err
}

// ForgetGroup removes the entries of a group that left the group allowlist, on
// every cluster.
func (r *Registry) ForgetGroup(ctx context.Context, group string) error {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return err
	}
	var firstErr error
	for _, e := range append([]*entry{r.primary}, r.sorted()...) {
		if e.managed {
			continue
		}
		cur := r.accessOf(e).entries
		next := slices.DeleteFunc(cloneAccess(cur), func(x AccessEntry) bool { return x.Subject == SubjectGroup && x.Name == group })
		if len(next) == len(cur) {
			continue
		}
		if _, err := r.setAccessLocked(ctx, e.id, next, nil); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// AddRow adds one row to the access table of cluster id. delegated: the caller
// is a k9w cluster admin, who may add only a Delegable row (ErrAdminRows).
func (r *Registry) AddRow(ctx context.Context, id string, row AccessEntry, delegated bool) (AdminInfo, error) {
	if e := r.lookup(id); e != nil && e.managed {
		return AdminInfo{}, ErrManaged
	}
	if r.store == nil && id != DefaultID && id != "" {
		return AdminInfo{}, ErrNoStore
	}
	if row.Namespaces == nil {
		row.Namespaces = []string{}
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return AdminInfo{}, err
	}
	e := r.lookup(id)
	if e == nil {
		return AdminInfo{}, ErrUnknown
	}
	if e.managed {
		return AdminInfo{}, ErrManaged
	}
	cur := r.accessOf(e).entries
	next, err := CleanAccess(append(cloneAccess(cur), row), r.groupSource().Allowed())
	if err != nil {
		return AdminInfo{}, err
	}
	if delegated && (!Delegable(row, r.Excluded) || !r.sameKeptRows(cur, next)) {
		return AdminInfo{}, ErrAdminRows
	}
	return r.setAccessLocked(ctx, e.id, next, nil)
}

// ErrNamespaceNotInHelm is wrapped by every AccessNamespaceError.
var ErrNamespaceNotInHelm = errors.New("namespace is not in Helm rbac.accessNamespaces")

// AccessNamespaceError refuses a new namespace-scoped access row naming a
// namespace outside the known in-cluster Helm rbac.accessNamespaces list.
type AccessNamespaceError struct {
	Row        int // 1-based, in the table
	Entry      AccessEntry
	Namespaces []string // offending namespaces, sorted
}

func (e *AccessNamespaceError) Error() string {
	who := e.Entry.Subject + " " + e.Entry.Name
	return fmt.Sprintf(
		"access: entry %d (%s, %s): namespace(s) %s not in Helm rbac.accessNamespaces; add them in Helm and run helm upgrade",
		e.Row, who, e.Entry.Role, strings.Join(e.Namespaces, ", "),
	)
}

func (e *AccessNamespaceError) Unwrap() error { return ErrNamespaceNotInHelm }

// checkAccessNamespaces rejects new namespace-scoped rows naming namespaces
// outside the known in-cluster Helm rbac.accessNamespaces list on the primary
// cluster. Existing rows (and namespaces already granted on the same subject,
// name, and role) are kept; remote clusters, shared-identity clusters, and
// unknown lists (accessNS == nil) are unrestricted.
func (r *Registry) checkAccessNamespaces(e *entry, old, next []AccessEntry) error {
	if !e.primary || e.shared.Load().shared() || r.accessNS == nil {
		return nil
	}
	allowed := *r.accessNS
	for i, row := range next {
		if row.None || len(row.Namespaces) == 0 || row.Role == RoleCustom || row.Role == RoleClusterAdmin {
			continue
		}
		var bad []string
		for _, ns := range row.Namespaces {
			if slices.Contains(allowed, ns) || hasExistingNamespace(old, row, ns) {
				continue
			}
			bad = append(bad, ns)
		}
		if len(bad) > 0 {
			return &AccessNamespaceError{Row: i + 1, Entry: row, Namespaces: bad}
		}
	}
	return nil
}

func hasExistingNamespace(old []AccessEntry, row AccessEntry, ns string) bool {
	for _, o := range old {
		if o.Subject == row.Subject && o.Name == row.Name && o.Role == row.Role && !o.None && slices.Contains(o.Namespaces, ns) {
			return true
		}
	}
	return false
}
