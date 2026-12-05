package portforward

import (
	"context"
	"errors"
	"time"
)

// A Manager with Options.Shared is one of several that serve the same
// forwards. The records are the truth of which forwards exist; a Manager holds
// the forwards it has served (made here or adopted at their first request),
// publishes their activity and bytes, ends them when their record is gone, and
// whoever removes a record reports its end.

// Vars, not consts, so that tests can run the sweeper fast.
var (
	// syncEvery is how often a Manager that holds forwards looks whether their
	// records are still there: what ends a stream stopped on another replica.
	syncEvery = 2 * time.Second
	// pushEvery is how often activity and byte counts are published.
	pushEvery = 15 * time.Second
)

// removeTimeout bounds one removal.
const removeTimeout = 10 * time.Second

// total is f as the deployment knows it: the central counts plus what is not
// published yet.
func (f *forward) total(r Record) Info {
	f.pmu.Lock()
	defer f.pmu.Unlock()
	i := f.info()
	i.BytesIn = r.BytesIn + f.in.Load() - f.pushedIn
	i.BytesOut = r.BytesOut + f.out.Load() - f.pushedOut
	if r.LastActive.After(i.LastActive) {
		i.LastActive = r.LastActive
	}
	return i
}

// seen takes over the activity other replicas published.
func (f *forward) seen(r Record) {
	for t := r.LastActive.UnixNano(); ; {
		last := f.last.Load()
		if t <= last || f.last.CompareAndSwap(last, t) {
			return
		}
	}
}

// find returns the forward held here whose record is r.
func (m *Manager) find(r Record) *forward {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byID[r.ID]
}

// resolve returns the forward of a token hash when the deployment knows it:
// the one held here if its record is still there, else one adopted from its
// record. nil: there is none.
func (m *Manager) resolve(ctx context.Context, hash [32]byte, local *forward) (*forward, error) {
	key := tokenKey(hash)
	if local != nil {
		recs, _, err := m.o.Shared.recent(ctx)
		if err != nil {
			return nil, err
		}
		if r, ok := recs[key]; ok && r.ID == local.id {
			local.seen(r)
			return local, nil
		}
		// Just made here and not in a copy read before: look once more.
		if recs, _, err = m.o.Shared.since(ctx, local.registered); err != nil {
			return nil, err
		}
		if r, ok := recs[key]; ok && r.ID == local.id {
			local.seen(r)
			return local, nil
		}
		m.drop(local)
		return nil, nil
	}
	// The record was written before the link left the server, so a read that
	// starts now has it.
	recs, _, err := m.o.Shared.since(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	r, ok := recs[key]
	if !ok {
		return nil, nil
	}
	return m.adopt(ctx, hash, r)
}

// resume rebuilds the Spec of a record and checks that it describes the same
// forward.
func (m *Manager) resume(ctx context.Context, r Record) (Spec, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkTimeout)
	defer cancel()
	s, err := m.o.Resume(ctx, r)
	if err != nil {
		return Spec{}, err
	}
	if s.User != r.User || s.Session != r.Session || s.Target != r.Target || !s.Expires.Equal(r.Expires) || s.Dial == nil {
		return Spec{}, &Ended{ReasonSession}
	}
	return s, nil
}

// adopt makes the forward of a record served here. Its first request verifies
// it with the cluster.
func (m *Manager) adopt(ctx context.Context, hash [32]byte, r Record) (*forward, error) {
	now := m.o.Now()
	var s Spec
	var err error
	switch {
	case !now.Before(r.Expires):
		err = &Ended{ReasonExpired}
	case now.Sub(r.LastActive) >= m.o.Idle:
		err = &Ended{ReasonIdle}
	default:
		s, err = m.resume(ctx, r)
	}
	var ended *Ended
	switch {
	case errors.As(err, &ended):
		m.removeRecord(ctx, r.ID, ended.Reason)
		return nil, nil
	case err != nil:
		return nil, err
	}
	f := m.newForward(r.ID, hash, s, r.Created)
	f.verified = time.Time{}
	f.last.Store(r.LastActive.UnixNano())
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		f.cancel(ErrClosed)
		return nil, ErrClosed
	}
	if other := m.byToken[hash]; other != nil {
		f.cancel(ErrClosed)
		return other, nil
	}
	f.registered = time.Now()
	m.byToken[hash] = f
	m.byID[f.id] = f
	return f, nil
}

// removeRecord deletes the record id and, if this call did it, ends what is
// held of it here and reports the end.
func (m *Manager) removeRecord(ctx context.Context, id, reason string) {
	m.removeWhere(ctx, reason, func(r Record) bool { return r.ID == id })
}

// removeWhere deletes the records that match, ends what is held of them here
// and reports their ends. It returns how many it removed.
func (m *Manager) removeWhere(ctx context.Context, reason string, match func(Record) bool) (int, error) {
	if !m.begin() {
		return 0, ErrClosed
	}
	defer m.ending.Done()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeTimeout)
	defer cancel()
	gone, err := m.o.Shared.remove(ctx, match)
	if err != nil {
		m.o.Logger.Warn("port forwards: cannot remove ended forwards from the shared list; their checks still refuse them", "reason", reason, "err", err)
		return 0, err
	}
	for _, r := range gone {
		info := r.info()
		if f := m.find(r); f != nil {
			info = f.total(r)
			m.drop(f)
		}
		m.report(info, reason)
	}
	return len(gone), nil
}

// begin counts work that Close waits for; false once the Manager is closed.
func (m *Manager) begin() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.ending.Add(1)
	return true
}

// drop ends what is held of f here without reporting it: its record is gone,
// or stays for the others.
func (m *Manager) drop(f *forward) {
	if m.unlink(f) {
		f.cut(ReasonStopped)
		m.ending.Done()
	}
}

// checkRecord ends a forward that is not held here when it may not go on, as
// far as that can be told without asking the cluster about the pod: its time,
// its idle time, and the check of its session and access.
func (m *Manager) checkRecord(ctx context.Context, r Record) {
	now := m.o.Now()
	var err error
	switch {
	case !now.Before(r.Expires):
		err = &Ended{ReasonExpired}
	case now.Sub(r.LastActive) >= m.o.Idle:
		err = &Ended{ReasonIdle}
	default:
		var s Spec
		if s, err = m.resume(ctx, r); err == nil && s.Check != nil {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkTimeout)
			err = s.Check(cctx)
			cancel()
		}
	}
	var ended *Ended
	if errors.As(err, &ended) {
		m.removeRecord(ctx, r.ID, ended.Reason)
	}
}

// sweepShared checks every record the deployment has that match: those held
// here fully, the others as far as checkRecord can.
func (m *Manager) sweepShared(ctx context.Context, match func(Record) bool) {
	recs, at, err := m.o.Shared.recent(ctx)
	if err != nil {
		// Without the records nothing is adopted or served; what is held still
		// ends on its own checks.
		for _, f := range m.all(func(*forward) bool { return true }) {
			_ = m.admit(ctx, f)
		}
		return
	}
	m.syncHeld(recs, at)
	for _, r := range recs {
		if ctx.Err() != nil {
			return
		}
		if !match(r) {
			continue
		}
		if f := m.find(r); f != nil {
			f.seen(r)
			_ = m.admit(ctx, f)
		} else {
			m.checkRecord(ctx, r)
		}
	}
}

// syncHeld ends the forwards held here whose record is gone from recs, the
// records as of at, and takes over the activity of the others.
func (m *Manager) syncHeld(recs map[string]Record, at time.Time) {
	for _, f := range m.all(func(*forward) bool { return true }) {
		r, ok := recs[tokenKey(f.token)]
		switch {
		case ok && r.ID == f.id:
			f.seen(r)
		case f.registered.Before(at):
			m.drop(f)
		}
	}
}

// publish writes the activity and byte counts of the forwards held here to
// their records.
func (m *Manager) publish(ctx context.Context) {
	type delta struct {
		in, out int64
		last    time.Time
	}
	due := map[string]delta{}
	byID := map[string]*forward{}
	for _, f := range m.all(func(*forward) bool { return true }) {
		f.pmu.Lock()
		d := delta{f.in.Load() - f.pushedIn, f.out.Load() - f.pushedOut, time.Unix(0, f.last.Load())}
		changed := d.in != 0 || d.out != 0 || d.last.UnixNano() > f.pushedLast
		f.pmu.Unlock()
		if changed {
			due[f.id], byID[f.id] = d, f
		}
	}
	if len(due) == 0 {
		return
	}
	var written []string
	err := m.o.Shared.update(ctx, func(recs map[string]Record) (bool, error) {
		written = written[:0]
		for k, r := range recs {
			d, ok := due[r.ID]
			if !ok {
				continue
			}
			r.BytesIn += d.in
			r.BytesOut += d.out
			if d.last.After(r.LastActive) {
				r.LastActive = d.last
			}
			recs[k] = r
			written = append(written, r.ID)
		}
		return len(written) > 0, nil
	})
	if err != nil {
		m.o.Logger.Warn("port forwards: cannot publish the activity of forwards", "err", err)
		return
	}
	for _, id := range written {
		f, d := byID[id], due[id]
		f.pmu.Lock()
		f.pushedIn += d.in
		f.pushedOut += d.out
		f.pushedLast = max(f.pushedLast, d.last.UnixNano())
		f.pmu.Unlock()
	}
}

// roomShared applies the limits to the records that are alive.
func (m *Manager) roomShared(recs map[string]Record, user string) error {
	now := m.o.Now()
	own, all := 0, 0
	for _, r := range recs {
		if !now.Before(r.Expires) || now.Sub(r.LastActive) >= m.o.Idle {
			continue // ended; the next sweep removes it
		}
		all++
		if r.User == user {
			own++
		}
	}
	switch {
	case own >= m.o.MaxPerUser:
		return ErrUserLimit
	case all >= m.o.MaxTotal:
		return ErrServerLimit
	}
	return nil
}
