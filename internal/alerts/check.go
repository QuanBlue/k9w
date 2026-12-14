package alerts

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/diag"
	"github.com/QuanBlue/k9w/internal/volstats"
)

// The conditions of the primary cluster, read with k9w's own ServiceAccount
// (the ClusterRole <release>-alerts of the chart). Only names, states and
// certificate dates are kept; the values of a Secret never leave certExpiry.

// VolumeStats is the poller of the used space of volumes.
type VolumeStats interface {
	Acquire() (release func())
	Snapshot() (map[string]volstats.Usage, <-chan struct{})
}

// Finding is one condition that is true now.
type Finding struct {
	Kind, Namespace, Name, Detail string
}

func (f Finding) key() string { return f.Kind + "|" + f.Namespace + "|" + f.Name }

const (
	listPage     = 500
	maxListPages = 40
)

func readError(err error) string {
	switch {
	case apierrors.IsForbidden(err):
		return "k9w's ServiceAccount may not list these objects (see the chart's alerts values)"
	case errors.Is(err, context.DeadlineExceeded):
		return "the cluster did not answer in time"
	}
	return clipRunes(err.Error(), 200)
}

// pages calls list until there is no more.
func pages(list func(metav1.ListOptions) (string, error)) error {
	o := metav1.ListOptions{Limit: listPage}
	for range maxListPages {
		next, err := list(o)
		if err != nil || next == "" {
			return err
		}
		o.Continue = next
	}
	return errors.New("too many objects to check")
}

type checker struct {
	cluster string
	cs      kubernetes.Interface
	volumes VolumeStats
	now     time.Time
}

// collect checks every enabled rule. A kind in failed could not be read: what
// is open of it stays as it is.
func (c checker) collect(ctx context.Context, s Settings) (found []Finding, failed map[string]string) {
	failed = map[string]string{}
	add := func(kind, ns, name, detail string) {
		if r := s.Rules[kind]; r.Enabled && r.matches(ns) {
			found = append(found, Finding{Kind: kind, Namespace: ns, Name: name, Detail: clipRunes(detail, 200)})
		}
	}
	on := func(kind string) bool { return s.Rules[kind].Enabled }
	fail := func(err error, kinds ...string) {
		for _, k := range kinds {
			if on(k) {
				failed[k] = readError(err)
			}
		}
	}

	if on(KindCrashLoop) || on(KindOOM) || on(KindPodFailed) {
		after := time.Duration(s.Rules[KindPodFailed].Threshold) * time.Minute
		err := pages(func(o metav1.ListOptions) (string, error) {
			l, err := c.cs.CoreV1().Pods("").List(ctx, o)
			if err != nil {
				return "", err
			}
			for i := range l.Items {
				p := &l.Items[i]
				raw, err := json.Marshal(p)
				if err != nil {
					continue
				}
				sig := diag.Signals(raw, c.now)
				if on(KindCrashLoop) && sig.CrashContainer != "" {
					add(KindCrashLoop, p.Namespace, p.Name, fmt.Sprintf("container %s restarts in a loop (%d restarts)", sig.CrashContainer, sig.CrashRestarts))
				}
				if on(KindOOM) && sig.OOMContainer != "" {
					add(KindOOM, p.Namespace, p.Name, fmt.Sprintf("container %s was OOM killed at %s", sig.OOMContainer, sig.OOMAt.UTC().Format("15:04 MST")))
				}
				if on(KindPodFailed) && p.Status.Phase == corev1.PodFailed && p.DeletionTimestamp == nil {
					// Without a time in the status, the engine waits from the first sight.
					since := failedSince(p)
					if since.IsZero() || c.now.Sub(since) >= after {
						reason := p.Status.Reason
						if reason == "" {
							reason = "phase Failed"
						}
						add(KindPodFailed, p.Namespace, p.Name, reason)
					}
				}
			}
			return l.Continue, nil
		})
		if err != nil {
			fail(err, KindCrashLoop, KindOOM, KindPodFailed)
		}
	}

	if on(KindNodeNotReady) {
		after := time.Duration(s.Rules[KindNodeNotReady].Threshold) * time.Minute
		err := pages(func(o metav1.ListOptions) (string, error) {
			l, err := c.cs.CoreV1().Nodes().List(ctx, o)
			if err != nil {
				return "", err
			}
			for i := range l.Items {
				n := &l.Items[i]
				for _, cond := range n.Status.Conditions {
					if cond.Type == corev1.NodeReady && cond.Status != corev1.ConditionTrue && c.now.Sub(cond.LastTransitionTime.Time) >= after {
						add(KindNodeNotReady, "", n.Name, fmt.Sprintf("not ready since %s (%s)", cond.LastTransitionTime.UTC().Format("2006-01-02 15:04 MST"), cond.Reason))
					}
				}
			}
			return l.Continue, nil
		})
		if err != nil {
			fail(err, KindNodeNotReady)
		}
	}

	if on(KindPVCUsage) {
		var snap map[string]volstats.Usage
		if c.volumes != nil {
			snap, _ = c.volumes.Snapshot()
		}
		switch {
		case c.volumes == nil && c.cluster != "" && c.cluster != clusters.DefaultID:
			failed[KindPVCUsage] = "volume statistics are only available on the primary cluster"
		case c.volumes == nil:
			failed[KindPVCUsage] = "volume statistics are off (volumeStats.enabled)"
		case snap == nil:
			failed[KindPVCUsage] = "no volume statistics yet"
		}
		limit := s.Rules[KindPVCUsage].Threshold
		for key, u := range snap {
			if u.Capacity <= 0 {
				continue
			}
			ns, name, ok := cutKey(key)
			if pct := float64(u.Used) * 100 / float64(u.Capacity); ok && pct >= float64(limit) {
				add(KindPVCUsage, ns, name, fmt.Sprintf("%.0f%% used (alert at %d%%)", pct, limit))
			}
		}
	}

	if on(KindCertExpiry) {
		within := time.Duration(s.Rules[KindCertExpiry].Threshold) * 24 * time.Hour
		err := pages(func(o metav1.ListOptions) (string, error) {
			o.FieldSelector = "type=" + string(corev1.SecretTypeTLS)
			l, err := c.cs.CoreV1().Secrets("").List(ctx, o)
			if err != nil {
				return "", err
			}
			for i := range l.Items {
				sec := &l.Items[i]
				if sec.Type != corev1.SecretTypeTLS {
					continue
				}
				end, ok := certEnd(sec.Data[corev1.TLSCertKey])
				if !ok || end.Sub(c.now) > within {
					continue
				}
				word := "expires"
				if !end.After(c.now) {
					word = "expired"
				}
				add(KindCertExpiry, sec.Namespace, sec.Name, word+" on "+end.UTC().Format("2006-01-02"))
			}
			return l.Continue, nil
		})
		if err != nil {
			fail(err, KindCertExpiry)
		}
	}
	return found, failed
}

func cutKey(k string) (ns, name string, ok bool) {
	for i := range len(k) {
		if k[i] == '/' {
			return k[:i], k[i+1:], true
		}
	}
	return "", "", false
}

// failedSince is when a Failed pod failed, as far as its status says.
func failedSince(p *corev1.Pod) time.Time {
	var at time.Time
	later := func(t time.Time) {
		if t.After(at) {
			at = t
		}
	}
	for _, c := range p.Status.ContainerStatuses {
		if t := c.State.Terminated; t != nil {
			later(t.FinishedAt.Time)
		}
	}
	if at.IsZero() {
		for _, c := range p.Status.Conditions {
			if c.Status != corev1.ConditionTrue {
				later(c.LastTransitionTime.Time)
			}
		}
	}
	return at
}

// certEnd is when the leaf certificate of a PEM chain ends.
func certEnd(chain []byte) (time.Time, bool) {
	for {
		b, rest := pem.Decode(chain)
		if b == nil {
			return time.Time{}, false
		}
		if b.Type == "CERTIFICATE" {
			c, err := x509.ParseCertificate(b.Bytes)
			if err != nil {
				return time.Time{}, false
			}
			return c.NotAfter, true
		}
		chain = rest
	}
}
