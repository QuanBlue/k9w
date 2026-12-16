package clusters

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/QuanBlue/k9w/internal/kube"
)

// ceilingTimeout bounds one reading of the mode and ceiling of a cluster.
const ceilingTimeout = 30 * time.Second

// refusedGap is the least time between two readings asked for by refused writes.
const refusedGap = 10 * time.Second

// sharedOf is the mode and ceiling of e; nil: not known yet (impersonation),
// and always for the primary cluster.
func (r *Registry) sharedOf(e *entry) *sharedState {
	if e == nil || e.primary {
		return nil
	}
	return e.shared.Load()
}

// readMode reads the mode and ceiling of the credentials c.
func (r *Registry) readMode(ctx context.Context, c Credentials) (*sharedState, error) {
	if r.opt.ReadMode != nil {
		return r.opt.ReadMode(ctx, c)
	}
	if r.opt.Test != nil {
		// A test that replaced the connection test did not ask for a mode: its
		// clusters are served by impersonation.
		return &sharedState{mode: ModeImpersonation}, nil
	}
	cfg := restConfig(c, r.opt.UserAgent, r.opt.Net)
	cfg.Timeout = testTimeout
	cfg.ContentType = "application/json"
	cs, err := kube.NewClientset(cfg)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, ceilingTimeout)
	defer cancel()
	return readCeiling(ctx, cs, r.InstallUser(), c.Namespace)
}

// settleMode is the state to keep after a reading: the one read, or, when the
// reading failed, the previous one, with an unknown ceiling if it was shared
// (fail closed). Impersonation stays: the cluster's RBAC refuses what the
// credential may not do.
func settleMode(prev, read *sharedState, err error) *sharedState {
	if err == nil {
		return read
	}
	if !prev.shared() {
		return prev
	}
	return unknownCeiling(ceilingErrorText(err))
}

// unknownCeiling is a shared-identity state whose ceiling is not known: it
// gives nobody anything; why says what the admin view shows.
func unknownCeiling(why string) *sharedState {
	now := time.Now()
	return &sharedState{mode: ModeShared, ceiling: &Ceiling{Error: why, CheckedAt: &now, Namespaces: []NamespaceCeiling{}, Wide: "none"}}
}

// refusedCode is 401 or 403 when err is the API server refusing the credential
// (or the request made with it), 0 otherwise.
func refusedCode(err error) int {
	var st apierrors.APIStatus
	var ke *kube.StatusError
	code := 0
	switch {
	case err == nil:
	case errors.As(err, &ke):
		code = ke.Code
	case errors.As(err, &st):
		code = int(st.Status().Code)
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return code
	}
	return 0
}

// credentialRefused is what the admin view says when the API server refused the
// kubeconfig's credential (D2 of the authorization test): the ceiling read
// before is dropped, not shown as if it still held.
func credentialRefused(code int) string {
	if code == http.StatusUnauthorized {
		return fmt.Sprintf("the API server refused the kubeconfig's credential (HTTP %d): it is invalid, expired or revoked; nobody has access until it works again", code)
	}
	return fmt.Sprintf("the API server refused the kubeconfig's credential (HTTP %d): it may no longer read its own rights; nobody has access until it can", code)
}

// ceilingErrorText says why a reading failed, without what the server sent.
func ceilingErrorText(err error) string {
	if code := refusedCode(err); code != 0 {
		return credentialRefused(code)
	}
	var st apierrors.APIStatus
	var ke *kube.StatusError
	if errors.As(err, &st) || errors.As(err, &ke) {
		return "cannot read the kubeconfig's rights: " + errorClass(err)
	}
	return err.Error()
}

// markRefused is told that the API server refused the stored credential of a
// cluster with 401 or 403 (a failed test, or the monitor's check): a known
// ceiling is dropped (nobody has access, and the admin view says why) and read
// again at the next round. Impersonation stays: the cluster refuses everything
// such a credential sends anyway.
func (r *Registry) markRefused(e *entry, code int) {
	if e == nil || e.primary || code == 0 {
		return
	}
	e.ceilMu.Lock()
	defer e.ceilMu.Unlock()
	why := credentialRefused(code)
	prev := e.shared.Load()
	switch {
	case prev == nil:
		e.modeErr.Store(&why)
		return
	case !prev.shared():
		return
	case prev.ceiling != nil && !prev.ceiling.Known && prev.ceiling.Error == why:
		return
	}
	r.opt.Logger.Warn("clusters: the API server refused the kubeconfig's credential; the ceiling is not known", "cluster", e.id, "code", code)
	r.applyMode(e, unknownCeiling(why), true)
}

// applyMode installs st on e: the factory's mode and the state Resolve reads.
// Users whose rights change lose what they have open (not on a new entry: nobody
// has anything open on it).
func (r *Registry) applyMode(e *entry, st *sharedState, notify bool) {
	if e == nil || e.primary {
		return
	}
	prev := e.shared.Swap(st)
	e.ceilAt.Store(time.Now().UnixNano())
	if e.factory != nil {
		id := e.id
		e.factory.SetShared(st.shared(), func() { r.CeilingRefused(id) })
	}
	if notify && !sameMode(prev, st) {
		if st != nil && prev != nil {
			r.opt.Logger.Info("clusters: mode or ceiling changed", "cluster", e.id, "mode", st.mode)
		}
		r.accessChanged(e.id)
	}
}

// sameMode reports whether two states give the same rights. Not known yet
// (nil) is served by impersonation.
func sameMode(a, b *sharedState) bool {
	if a == nil {
		a = &sharedState{mode: ModeImpersonation}
	}
	if b == nil {
		b = &sharedState{mode: ModeImpersonation}
	}
	switch {
	case a.mode != b.mode:
		return false
	case a.mode != ModeShared:
		return true
	}
	ca, cb := a.ceiling, b.ceiling
	if ca == nil || cb == nil {
		return ca == cb
	}
	if ca.Known != cb.Known || ca.wide != cb.wide || len(ca.ns) != len(cb.ns) {
		return false
	}
	for k, v := range ca.ns {
		if w, ok := cb.ns[k]; !ok || w != v {
			return false
		}
	}
	return true
}

type ceilCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int // guarded by e.ceilMu
	st      *sharedState
}

// recheck reads the mode and ceiling of a stored cluster again and installs
// them. One reading at a time per cluster without holding ceilMu over I/O.
func (r *Registry) recheck(ctx context.Context, e *entry) *sharedState {
	if e == nil || e.primary {
		return nil
	}
	e.ceilMu.Lock()
	call := e.ceilCall
	if call == nil {
		parent := e.life
		if parent == nil {
			parent = context.Background()
		}
		rctx, cancel := context.WithTimeout(parent, ceilingTimeout)
		call = &ceilCall{done: make(chan struct{}), cancel: cancel, waiters: 1}
		e.ceilCall = call
		creds := e.stored.Creds
		go func() {
			defer cancel()
			read, err := r.readMode(rctx, creds)
			e.ceilMu.Lock()
			if err != nil {
				r.opt.Logger.Warn("clusters: cannot read the kubeconfig's rights", "cluster", e.id, "reason", ceilingErrorText(err))
				why := ceilingErrorText(err)
				e.modeErr.Store(&why)
			} else {
				e.modeErr.Store(nil)
			}
			st := settleMode(e.shared.Load(), read, err)
			r.applyMode(e, st, true)
			call.st = st
			if e.ceilCall == call {
				e.ceilCall = nil
			}
			e.ceilMu.Unlock()
			close(call.done)
		}()
	} else {
		call.waiters++
	}
	e.ceilMu.Unlock()
	select {
	case <-call.done:
		return call.st
	case <-ctx.Done():
		e.ceilMu.Lock()
		call.waiters--
		last := call.waiters == 0
		if last {
			call.cancel()
			if e.ceilCall == call {
				e.ceilCall = nil
			}
		}
		e.ceilMu.Unlock()
		if last {
			// The read was cancelled: give it a moment to record why, so the
			// admin view says so as soon as this returns.
			t := time.NewTimer(cancelSettle)
			select {
			case <-call.done:
			case <-t.C:
			}
			t.Stop()
		}
		return e.shared.Load()
	}
}

// cancelSettle bounds the wait for a cancelled read to record its outcome.
const cancelSettle = 500 * time.Millisecond

// StartupModeTimeout bounds the reading of one cluster's mode by ReadModes.
const StartupModeTimeout = 5 * time.Second

// ReadModes reads the mode and ceiling of every stored cluster, in parallel,
// each bounded by timeout (StartupModeTimeout when 0): call it before serving,
// so that a restart does not serve a shared-identity cluster by impersonation
// (D1 of the authorization test). A cluster still not known afterwards (it
// did not answer in time) answers ErrChecking until the monitor reads it.
// Nothing is kept on disk: a mode read before could be stale.
func (r *Registry) ReadModes(ctx context.Context, timeout time.Duration) {
	if timeout <= 0 {
		timeout = StartupModeTimeout
	}
	r.mu.RLock()
	list := make([]*entry, 0, len(r.entries))
	for _, e := range r.entries {
		list = append(list, e)
	}
	r.mu.RUnlock()
	var wg sync.WaitGroup
	for _, e := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			// The entry's life too: a cluster removed meanwhile stops its reading.
			stop := context.AfterFunc(e.life, cancel)
			defer stop()
			r.recheck(c, e)
		}()
	}
	wg.Wait()
	unknown := 0
	for _, e := range list {
		if e.shared.Load() == nil {
			unknown++
		}
	}
	if unknown > 0 {
		r.opt.Logger.Warn("clusters: some clusters' credentials could not be checked at the start; they answer 503 until the monitor reads them", "clusters", unknown)
	}
}

// Recheck reads the mode and ceiling of cluster id again now (an add, test or
// edit does it by itself).
func (r *Registry) Recheck(ctx context.Context, id string) error {
	e := r.lookup(id)
	if e == nil || e.primary {
		return ErrUnknown
	}
	r.recheck(ctx, e)
	return nil
}

// CeilingRefused is told that a cluster refused a write k9w let through in
// shared-identity mode: the credential may have lost rights, so the ceiling is
// read again at once (at most every refusedGap).
func (r *Registry) CeilingRefused(id string) {
	e := r.lookup(id)
	if e == nil || e.primary || r.opt.NoBackgroundChecks {
		return
	}
	now := time.Now().UnixNano()
	last := e.refusedAt.Load()
	if now-last < int64(refusedGap) || !e.refusedAt.CompareAndSwap(last, now) {
		return
	}
	go r.recheck(e.life, e)
}

// ceilingDue reports whether the monitor should read the ceiling of e again.
func (r *Registry) ceilingDue(e *entry) bool {
	if e.primary {
		return false
	}
	// Not known (never read, or the reading failed): every round, not every
	// CeilingInterval, so that a cluster that was down at the start or whose
	// credential was refused is served again soon after it answers.
	if st := e.shared.Load(); st == nil || (st.shared() && (st.ceiling == nil || !st.ceiling.Known)) {
		return true
	}
	at := e.ceilAt.Load()
	return at == 0 || time.Since(time.Unix(0, at)) >= CeilingInterval
}

// exceeds is, per row of the effective table, why it gives more than the ceiling
// ("" when it does not); nil outside shared-identity mode.
func exceeds(st *sharedState, table []AccessEntry) []string {
	if !st.shared() {
		return nil
	}
	out := make([]string, len(table))
	for i, e := range table {
		out[i] = rowExcess(e, st.ceiling)
	}
	return out
}

// appliedTable is the table Resolve computes grants from: as it is, or capped
// at the ceiling in shared-identity mode.
func (r *Registry) appliedTable(e *entry) []AccessEntry {
	t := r.accessOf(e).entries
	if st := r.sharedOf(e); st.shared() {
		return capTable(t, st.ceiling, r.Excluded)
	}
	return t
}

// Mode is the mode of cluster id ("" when not known yet; the primary cluster is
// always served by impersonation) and its ceiling in shared-identity mode.
func (r *Registry) Mode(id string) (string, *Ceiling) {
	e := r.lookup(id)
	if e == nil {
		return "", nil
	}
	if e.primary {
		return ModeImpersonation, nil
	}
	st := e.shared.Load()
	if st == nil {
		return "", nil
	}
	return st.mode, st.ceiling
}

// cloneCeiling copies a ceiling for an answer.
func cloneCeiling(c *Ceiling) *Ceiling {
	if c == nil {
		return nil
	}
	out := *c
	out.Namespaces = slices.Clone(c.Namespaces)
	return &out
}

// FixedCeiling is an Options.ReadMode for tests of other packages: every
// cluster is in shared-identity mode with this ceiling (wide on the whole
// cluster, ns per namespace, the namespaces listed).
func FixedCeiling(wide kube.Level, ns map[string]kube.Level) func(context.Context, Credentials) (*sharedState, error) {
	return func(context.Context, Credentials) (*sharedState, error) {
		now := time.Now()
		c := &Ceiling{Known: true, CheckedAt: &now, wide: wide, Wide: wideLevelName(wide), Listed: true, ns: map[string]kube.Level{}, Namespaces: []NamespaceCeiling{}}
		names := make([]string, 0, len(ns))
		for n := range ns {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			c.ns[n] = ns[n]
			if ns[n] == kube.LevelNone {
				c.Hidden++
				continue
			}
			c.Namespaces = append(c.Namespaces, NamespaceCeiling{Name: n, Max: levelRole(ns[n])})
		}
		return &sharedState{mode: ModeShared, ceiling: c}, nil
	}
}

// FailedReading is an Options.ReadMode for tests of other packages: every
// reading fails with err, so a new cluster's mode stays unknown.
func FailedReading(err error) func(context.Context, Credentials) (*sharedState, error) {
	return func(context.Context, Credentials) (*sharedState, error) { return nil, err }
}
