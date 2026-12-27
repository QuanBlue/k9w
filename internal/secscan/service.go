package secscan

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
	"github.com/robfig/cron/v3"
)

const (
	scanTimeout  = 10 * time.Minute
	leaseTime    = scanTimeout + time.Minute
	ManualDelay  = time.Minute
	readTimeout  = 10 * time.Second
	MaxReasonLen = 500
)

var (
	ErrRunning     = errors.New("a security check is already running")
	ErrRateLimited = errors.New("wait one minute between manual security checks")
	ErrUnavailable = errors.New("the security check is unavailable")
	errAlreadyRun  = errors.New("the scheduled security check already ran")
	errRescheduled = errors.New("the security check schedule changed")
	errLeaseLost   = errors.New("the security check lease expired or changed")
)

// Trigger identifies the scan initiator for audit.
type Trigger struct {
	User, Account, SourceIP string
}

// ScanEvent contains scan metadata suitable for audit logs.
type ScanEvent struct {
	Cluster                 string
	Trigger                 Trigger
	Started, OK             bool
	Findings, Gaps, Dropped int
}

type ServiceOptions struct {
	Backend store.Backend
	Key     []byte
	Now     func() time.Time
	Logger  *slog.Logger

	Schedule cron.Schedule
	Clusters func() []string
	Enabled  func(context.Context, string) bool
	Scan     func(context.Context, string) (Result, error)
	Advice   func(string) Advice
	Audit    func(ScanEvent)
	Critical func(cluster string, firstScan bool, findings []Finding)
}

// Service runs security checks and maintains their shared state.
type Service struct {
	o   ServiceOptions
	key []byte
	ctx context.Context
	end context.CancelFunc

	mu sync.Mutex
	wg sync.WaitGroup

	// The scheduler observes a new channel with each schedule, including off.
	scheduled       cron.Schedule
	scheduleChanged chan struct{}
}

func NewService(ctx context.Context, o ServiceOptions) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	ctx, end := context.WithCancel(ctx)
	s := &Service{
		o: o, key: sealKey(o.Key), ctx: ctx, end: end,
		scheduled: o.Schedule, scheduleChanged: make(chan struct{}),
	}
	if o.Clusters != nil && o.Scan != nil {
		s.wg.Go(s.schedule)
	}
	return s
}

func (s *Service) Close() {
	s.mu.Lock()
	s.end()
	s.mu.Unlock()
	s.wg.Wait()
}

// SetSchedule replaces the timer on this replica. A nil schedule leaves
// manual scans available and keeps the scheduler waiting for a new schedule.
func (s *Service) SetSchedule(schedule cron.Schedule) {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.scheduleChanged)
	s.scheduled, s.scheduleChanged = schedule, make(chan struct{})
}

func (s *Service) scheduleSnapshot() (cron.Schedule, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scheduled, s.scheduleChanged
}

func (s *Service) schedule() {
	for {
		schedule, changed := s.scheduleSnapshot()
		next := nextScan(schedule, s.o.Now())
		if next.IsZero() {
			select {
			case <-s.ctx.Done():
				return
			case <-changed:
				continue
			}
		}
		t := time.NewTimer(next.Sub(s.o.Now()))
		select {
		case <-s.ctx.Done():
			t.Stop()
			return
		case <-changed:
			t.Stop()
			continue
		case <-t.C:
		}
		for _, cluster := range s.o.Clusters() {
			ctx, cancel := context.WithTimeout(s.ctx, readTimeout)
			err := s.start(ctx, cluster, Trigger{User: "system"}, next, changed)
			cancel()
			if errors.Is(err, errRescheduled) {
				break
			}
			switch {
			case err == nil, errors.Is(err, errAlreadyRun), errors.Is(err, ErrRunning), errors.Is(err, ErrUnavailable):
			default:
				s.o.Logger.Warn("scheduled security check could not start", "cluster", cluster)
			}
		}
	}
}

func nextScan(schedule cron.Schedule, now time.Time) time.Time {
	if schedule == nil {
		return time.Time{}
	}
	return schedule.Next(now.UTC())
}

// Start acquires a shared lease and starts a manual scan independently of the
// request lifetime. The rate limit and lease apply across replicas.
func (s *Service) Start(ctx context.Context, cluster string, trigger Trigger) error {
	return s.start(ctx, cluster, trigger, time.Time{}, nil)
}

func (s *Service) start(ctx context.Context, cluster string, trigger Trigger, slot time.Time, scheduleChanged <-chan struct{}) error {
	if s.o.Scan == nil || s.o.Enabled != nil && !s.o.Enabled(ctx, cluster) {
		return ErrUnavailable
	}
	leaseID := make([]byte, 16)
	if _, err := rand.Read(leaseID); err != nil {
		return err
	}
	id := hex.EncodeToString(leaseID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if scheduleChanged != nil && scheduleChanged != s.scheduleChanged {
		return errRescheduled
	}
	if s.ctx.Err() != nil {
		return ErrUnavailable
	}
	var deadline time.Time
	err := s.update(ctx, cluster, func(st *clusterState) error {
		now := s.o.Now().UTC()
		if st.Lease != nil && st.Lease.Expires.After(now) {
			return ErrRunning
		}
		if slot.IsZero() {
			if st.LastManual.Add(ManualDelay).After(now) {
				return ErrRateLimited
			}
			st.LastManual = now
		} else {
			if !slot.After(st.LastSchedule) {
				return errAlreadyRun
			}
			st.LastSchedule = slot
		}
		deadline = time.Now().Add(scanTimeout)
		st.Lease = &scanLease{ID: id, Expires: now.Add(leaseTime)}
		st.Report.Started, st.Report.Progress = &now, nil
		return nil
	})
	if err == nil {
		s.wg.Go(func() { s.run(cluster, id, trigger, deadline) })
	}
	return err
}

func (s *Service) run(cluster, id string, trigger Trigger, deadline time.Time) {
	ev := ScanEvent{Cluster: cluster, Trigger: trigger, Started: true, OK: true}
	if s.o.Audit != nil {
		s.o.Audit(ev)
	}
	ctx, cancel := context.WithDeadline(s.ctx, deadline)
	var result Result
	err := ctx.Err()
	if err == nil {
		tell, stop := s.follow(cluster, id)
		result, err = s.o.Scan(WithProgress(ctx, tell), cluster)
		stop()
		if err == nil {
			err = ctx.Err()
		}
	}
	cancel()

	var first bool
	var critical []Finding
	ev.Started, ev.OK = false, false
	ctx, cancel = context.WithTimeout(context.WithoutCancel(s.ctx), readTimeout)
	defer cancel()
	saveErr := s.update(ctx, cluster, func(st *clusterState) error {
		now := s.o.Now().UTC()
		if st.Lease == nil || st.Lease.ID != id || !st.Lease.Expires.After(now) {
			return errLeaseLost
		}
		st.Lease, st.Report.Progress = nil, nil
		first = !st.Scanned
		if err != nil {
			expire(st, now)
			st.Report.State, st.Report.Error = "failed", "the scan could not finish"
			if errors.Is(err, context.DeadlineExceeded) {
				st.Report.Error = "the scan timed out"
			}
			st.Report.Finished = &now
		} else {
			uncertainFirstSeen := st.CriticalTruncated
			critical = merge(st, result, now)
			if started := st.Report.Started; started != nil {
				st.Report.Took = max(1, int(now.Sub(*started).Seconds()))
			}
			if uncertainFirstSeen {
				// A missing stored ID could have been dropped for space.
				critical = nil
			}
		}
		return nil
	}, func(st *clusterState) {
		ev.Findings, ev.Gaps, ev.Dropped = len(st.Report.Findings), len(st.Report.Gaps), st.Report.Truncated
		if !first && len(critical) > 0 {
			kept := make(map[string]bool, len(st.Report.Findings))
			for _, f := range st.Report.Findings {
				kept[f.ID] = true
			}
			critical = slices.DeleteFunc(critical, func(f Finding) bool { return !kept[f.ID] })
		}
	})
	ev.OK = err == nil && saveErr == nil
	if !ev.OK {
		s.o.Logger.Warn("security check did not finish", "cluster", cluster)
	}
	if s.o.Audit != nil {
		s.o.Audit(ev)
	}
	if ev.OK && len(critical) > 0 && s.o.Critical != nil {
		s.o.Critical(cluster, first, critical)
	}
}

// update merges every change with the latest document, including acceptance
// updates that were made while the scan ran.
func (s *Service) update(ctx context.Context, cluster string, change func(*clusterState) error, saved ...func(*clusterState)) error {
	if s.o.Backend == nil {
		return ErrUnavailable
	}
	for i := range store.CASAttempts {
		if err := store.CASBackoff(ctx, i); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		snap, err := s.o.Backend.Load(ctx)
		if err != nil {
			return err
		}
		d, err := decodeState(snap.Data[documentKey], s.key)
		if err != nil {
			return err
		}
		st := d.Clusters[cluster]
		if st == nil {
			st = &clusterState{}
			d.Clusters[cluster] = st
		}
		if err := change(st); err != nil {
			return err
		}
		raw, err := encodeState(d, s.key, stateBudget-otherSize(snap.Data))
		if err != nil {
			return err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[documentKey] = raw
		err = s.o.Backend.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err == nil {
			for _, fn := range saved {
				fn(st)
			}
		}
		return err
	}
	return store.ErrConflict
}

func (s *Service) Report(ctx context.Context, cluster string) (Report, error) {
	if s.o.Backend == nil {
		return Report{}, ErrUnavailable
	}
	snap, err := s.o.Backend.Load(ctx)
	if err != nil {
		return Report{}, err
	}
	d, err := decodeState(snap.Data[documentKey], s.key)
	if err != nil {
		return Report{}, err
	}
	st := d.Clusters[cluster]
	if st == nil {
		st = &clusterState{}
	}
	now := s.o.Now().UTC()
	expire(st, now)
	v := st.Report
	if st.Lease == nil || !st.Lease.Expires.After(now) {
		v.Progress = nil
	}
	switch {
	case st.Lease != nil && st.Lease.Expires.After(now):
		v.State, v.Error = "running", ""
	case st.Lease != nil:
		v.State, v.Error = "failed", "the scan was interrupted"
	case v.State == "":
		v.State = "never"
	}
	v.Next = nil
	schedule, _ := s.scheduleSnapshot()
	if next := nextScan(schedule, now); !next.IsZero() {
		v.Next = &next
	}
	v.Findings = nonNil(v.Findings)
	v.Gaps = nonNil(v.Gaps)
	if v.Checked == nil {
		v.Checked = map[string]int{}
	}
	v.Advice = map[string]Advice{}
	if s.o.Advice != nil {
		for _, f := range v.Findings {
			if _, seen := v.Advice[f.Rule]; !seen {
				if a := s.o.Advice(f.Rule); a.Rule != "" {
					v.Advice[f.Rule] = a
				}
			}
		}
	}
	for _, r := range st.Resolved {
		v.Resolved = append(v.Resolved, r.Finding)
	}
	return v, nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (s *Service) SetAcceptance(ctx context.Context, cluster, id, by, reason string, days int) (Acceptance, error) {
	if len(reason) == 0 || len(reason) > MaxReasonLen || days < 1 || days > MaxAcceptDays {
		return Acceptance{}, fmt.Errorf("acceptance needs a reason of 1 to %d bytes and days between 1 and %d", MaxReasonLen, MaxAcceptDays)
	}
	now := s.o.Now().UTC()
	a := Acceptance{By: by, At: now, Until: now.AddDate(0, 0, days), Reason: reason}
	return a, s.changeAcceptance(ctx, cluster, id, &a)
}

func (s *Service) Unaccept(ctx context.Context, cluster, id string) error {
	return s.changeAcceptance(ctx, cluster, id, nil)
}

func (s *Service) changeAcceptance(ctx context.Context, cluster, id string, a *Acceptance) error {
	return s.update(ctx, cluster, func(st *clusterState) error {
		expire(st, s.o.Now())
		for i := range st.Report.Findings {
			if st.Report.Findings[i].ID == id {
				st.Report.Findings[i].Accepted = a
				return nil
			}
		}
		for i := range st.Resolved {
			if st.Resolved[i].Finding.ID == id {
				st.Resolved[i].Finding.Accepted = a
				return nil
			}
		}
		return store.ErrNotFound
	})
}
