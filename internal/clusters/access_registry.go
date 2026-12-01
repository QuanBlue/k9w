package clusters

import (
	"context"
	"slices"
)

// accessState is the access table of a cluster and the hash of the manifest the
// admin last applied. It is replaced as a whole, never changed in place, so that
// a request reads it without a lock.
type accessState struct {
	entries []AccessEntry
	applied string
}

// accessOf is the access table of e. The primary cluster has the table of the
// migration (its group allowlist) until one is saved.
func (r *Registry) accessOf(e *entry) *accessState {
	if st := e.acc.Load(); st != nil {
		return st
	}
	return &accessState{entries: MigrateAccess(r.groupSource().Allowed()), applied: AppliedBaseline}
}

// rbacState is the hash of the manifest as it is now and whether it differs from
// the one the admin applied.
func (r *Registry) rbacState(e *entry, st *accessState) (hash string, stale bool) {
	hash = ManifestHash(r.manifest(e.id, st.entries))
	return hash, st.applied != AppliedBaseline && st.applied != hash
}

// loadPrimaryAccess reads the table of the primary cluster, or saves the one the
// migration makes from the group allowlist (every group that could use the
// cluster keeps its role; nobody loses access). A table that does not open is
// refused: until an administrator saves a new one, only they have access.
// Call it with wmu held.
func (r *Registry) loadPrimaryAccess(ctx context.Context) {
	if r.store == nil {
		r.primary.acc.Store(nil)
		return
	}
	entries, applied, found, err := r.store.LoadPrimaryAccess(ctx)
	switch {
	case err != nil && found:
		r.opt.Logger.Warn("clusters: the access table of the primary cluster is refused; only administrators have access until they save one", "reason", err.Error())
		r.primary.acc.Store(&accessState{entries: []AccessEntry{}, applied: AppliedBaseline})
	case err != nil:
		r.opt.Logger.Warn("clusters: cannot read the access table of the primary cluster; the table of the group allowlist applies", "reason", err.Error())
		r.primary.acc.Store(nil)
	case !found:
		seed := &accessState{entries: MigrateAccess(r.groupSource().Allowed()), applied: AppliedBaseline}
		if err := r.store.SavePrimaryAccess(ctx, seed.entries, seed.applied, r.opt.Now()); err != nil {
			r.opt.Logger.Warn("clusters: cannot save the access table of the primary cluster", "reason", err.Error())
			r.primary.acc.Store(nil)
			return
		}
		r.primary.acc.Store(seed)
	default:
		r.primary.acc.Store(&accessState{entries: entries, applied: applied})
	}
}

// settled gives a state whose applied marker is a hash: the baseline becomes the
// hash of the manifest the cluster has been running with, before the table changes.
func (r *Registry) settled(e *entry, st *accessState) string {
	if st.applied == AppliedBaseline {
		return ManifestHash(r.manifest(e.id, st.entries))
	}
	return st.applied
}

// SetAccess replaces the access table of a cluster (the primary one included).
// The manifest is out of date until MarkApplied: users that lost access lose
// what they have open at once.
func (r *Registry) SetAccess(ctx context.Context, id string, table []AccessEntry) (AdminInfo, error) {
	if r.store == nil && id != DefaultID && id != "" {
		return AdminInfo{}, ErrNoStore
	}
	clean, err := CleanAccess(table, r.groupSource().Allowed())
	if err != nil {
		return AdminInfo{}, err
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	return r.setAccessLocked(ctx, id, clean, nil)
}

// setAccessLocked stores clean. applied, when not nil, is the new applied marker;
// nil keeps the hash of the manifest that was applied.
func (r *Registry) setAccessLocked(ctx context.Context, id string, clean []AccessEntry, applied *string) (AdminInfo, error) {
	e := r.lookup(id)
	if e == nil {
		return AdminInfo{}, ErrUnknown
	}
	old := r.accessOf(e)
	next := &accessState{entries: clean, applied: r.settled(e, old)}
	if applied != nil {
		next.applied = *applied
	}
	if err := r.persistAccess(ctx, e, next); err != nil {
		return AdminInfo{}, err
	}
	e.acc.Store(next)
	if !sameAccess(old.entries, next.entries) {
		r.accessChanged(e.id)
	}
	return r.adminInfo(e), nil
}

// persistAccess writes the state of e to the store.
func (r *Registry) persistAccess(ctx context.Context, e *entry, st *accessState) error {
	if e.primary {
		if r.store == nil {
			return nil // kept in memory only
		}
		return r.store.SavePrimaryAccess(ctx, st.entries, st.applied, r.opt.Now())
	}
	if r.store == nil {
		return ErrNoStore
	}
	cur := e.stored
	cur.Access, cur.RBACApplied = st.entries, st.applied
	cur.UpdatedAt = r.opt.Now().UTC()
	return r.store.Replace(ctx, cur)
}

// MarkApplied records that the admin applied the manifest as it is now.
func (r *Registry) MarkApplied(ctx context.Context, id string) (AdminInfo, error) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	e := r.lookup(id)
	if e == nil {
		return AdminInfo{}, ErrUnknown
	}
	st := r.accessOf(e)
	hash := ManifestHash(r.manifest(e.id, st.entries))
	next := &accessState{entries: st.entries, applied: hash}
	if err := r.persistAccess(ctx, e, next); err != nil {
		return AdminInfo{}, err
	}
	e.acc.Store(next)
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

// Grants lists, for an account, the clusters it may use and how: for the
// read-only view of the admin console. ids are sorted, the primary one first.
func (r *Registry) Grants(username string, member []string) map[string]Grant {
	out := map[string]Grant{}
	for _, e := range append([]*entry{r.primary}, r.sorted()...) {
		g := Compute(r.accessOf(e).entries, username, member, r.groupSource().Allowed())
		if !g.None() {
			out[e.id] = g
		}
	}
	return out
}

// accessFromSpec is the table a spec carries: access, or the old allowedGroups
// as the table that gives those groups the role they had. given is false when
// the spec has neither; a spec with both is refused.
func (r *Registry) accessFromSpec(spec Spec) (table []AccessEntry, given bool, err error) {
	allowed := r.groupSource().Allowed()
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
		spec.Token != "" || spec.ClientCert != "" || spec.ClientKey != "" || spec.Insecure != nil
	if other {
		return AdminInfo{}, invalid("id", "the primary cluster has only its access table to change here")
	}
	table, given, err := r.accessFromSpec(spec)
	if err != nil {
		return AdminInfo{}, err
	}
	if !given {
		return r.AdminGet(DefaultID)
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	return r.setAccessLocked(ctx, DefaultID, table, nil)
}

// GrantGroup gives a group that was just added to the group allowlist (with
// bindings the groups API made on the cluster k9w runs in) access to the primary
// cluster as a custom entry: its members are impersonated with the group, and
// the bindings decide what they may do. It keeps what is there.
func (r *Registry) GrantGroup(ctx context.Context, group string) error {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	cur := r.accessOf(r.primary).entries
	if slices.ContainsFunc(cur, func(e AccessEntry) bool { return e.Subject == SubjectGroup && e.Name == group }) {
		return nil
	}
	next, err := CleanAccess(append(cloneAccess(cur), AccessEntry{Subject: SubjectGroup, Name: group, Role: RoleCustom, Namespaces: []string{}}), append(r.groupSource().Allowed(), group))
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
	var firstErr error
	for _, e := range append([]*entry{r.primary}, r.sorted()...) {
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
