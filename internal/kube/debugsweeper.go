package kube

import (
	"context"
	"log/slog"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// DefaultSweepInterval is how often DebugSweeper checks for finished or expired
// debug pods when enabled.
const DefaultSweepInterval = 10 * time.Minute

// DebugSweeperSelector restricts listing to pods carrying both k9w.io/debug and
// app.kubernetes.io/managed-by=k9w so the sweeper never touches unrelated pods.
const DebugSweeperSelector = DebugLabel + "," + DebugManagedByLabel + "=" + FieldManager

// DebugSweeperStatus is the read-only runtime status of DebugSweeper shown in
// Admin > Server > Debug.
type DebugSweeperStatus struct {
	Enabled      bool       `json:"enabled"`
	LastRun      *time.Time `json:"lastRun,omitempty"`
	LastRemoved  int        `json:"lastRemoved"`
	TotalRemoved int        `json:"totalRemoved"`
	LastError    string     `json:"lastError,omitempty"`
}

// DebugSweeper periodically removes finished (Succeeded/Failed) or expired
// (> 2*TTL) pods labelled k9w.io/debug using k9w's own ServiceAccount.
// Off by default (Helm debug.sweeper.enabled).
type DebugSweeper struct {
	Clientset kubernetes.Interface
	Interval  time.Duration
	TTLFn     func() time.Duration
	Now       func() time.Time
	Logger    *slog.Logger

	mu           sync.Mutex
	lastRun      time.Time
	lastRemoved  int
	totalRemoved int
	lastError    string
}

// Status returns a read-only snapshot of the sweeper's configuration and run
// counters. Safe to call on a nil receiver (reports Enabled: false).
func (s *DebugSweeper) Status() DebugSweeperStatus {
	if s == nil || s.Clientset == nil {
		return DebugSweeperStatus{Enabled: false}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := DebugSweeperStatus{
		Enabled:      true,
		LastRemoved:  s.lastRemoved,
		TotalRemoved: s.totalRemoved,
		LastError:    s.lastError,
	}
	if !s.lastRun.IsZero() {
		t := s.lastRun.UTC()
		out.LastRun = &t
	}
	return out
}

func (s *DebugSweeper) recordRun(at time.Time, removed int, errMsg string) {
	s.mu.Lock()
	s.lastRun = at.UTC()
	s.lastRemoved = removed
	s.totalRemoved += removed
	s.lastError = errMsg
	s.mu.Unlock()
}

// Start runs SweepOnce every Interval until ctx ends.
func (s *DebugSweeper) Start(ctx context.Context) {
	if s == nil || s.Clientset == nil {
		return
	}
	iv := s.Interval
	if iv <= 0 {
		iv = DefaultSweepInterval
	}
	go func() {
		t := time.NewTicker(iv)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				n, err := s.SweepOnce(sctx)
				cancel()
				if err != nil && s.Logger != nil {
					s.Logger.Warn("debug sweeper: sweep failed", "err", err)
				} else if n > 0 && s.Logger != nil {
					s.Logger.Info("debug sweeper: deleted leftover debug pods", "count", n)
				}
			}
		}
	}()
}

// SweepOnce lists all pods carrying both k9w.io/debug and
// app.kubernetes.io/managed-by=k9w and deletes those whose phase is
// Succeeded/Failed or whose age exceeds 2*TTL.
func (s *DebugSweeper) SweepOnce(ctx context.Context) (int, error) {
	if s == nil || s.Clientset == nil {
		return 0, nil
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	ttl := time.Hour
	if s.TTLFn != nil {
		if d := s.TTLFn(); d > 0 {
			ttl = d
		}
	}
	maxAge := 2 * ttl
	list, err := s.Clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{LabelSelector: DebugSweeperSelector})
	if err != nil {
		s.recordRun(now, 0, err.Error())
		return 0, err
	}
	deleted := 0
	var firstDelErr string
	grace := int64(0)
	for i := range list.Items {
		p := &list.Items[i]
		if p.Labels[DebugLabel] == "" || p.Labels[DebugManagedByLabel] != FieldManager {
			continue
		}
		finished := p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed
		expired := !p.CreationTimestamp.IsZero() && now.Sub(p.CreationTimestamp.Time) > maxAge
		if !finished && !expired {
			continue
		}
		opts := metav1.DeleteOptions{GracePeriodSeconds: &grace}
		if p.UID != "" {
			uid := p.UID
			opts.Preconditions = &metav1.Preconditions{UID: &uid}
		}
		err := s.Clientset.CoreV1().Pods(p.Namespace).Delete(ctx, p.Name, opts)
		if err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			if firstDelErr == "" {
				firstDelErr = err.Error()
			}
			if s.Logger != nil {
				s.Logger.Warn("debug sweeper: delete failed", "ns", p.Namespace, "pod", p.Name, "err", err)
			}
			continue
		}
		deleted++
	}
	s.recordRun(now, deleted, firstDelErr)
	return deleted, nil
}
