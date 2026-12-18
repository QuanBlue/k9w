package alerts

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/diag"
	"github.com/QuanBlue/k9w/internal/rightsizing"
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
	// Node is the node of a pod, for its alert's "node" label.
	Node string
	// Resource distinguishes workload types that can have the same name.
	Resource string
	// Wait is the required age when Kubernetes has no timestamp for the condition.
	// Instance distinguishes successive conditions on the same object.
	Wait     time.Duration
	Instance string
}

func (f Finding) key() string {
	key := f.Kind + "|" + f.Namespace + "|" + f.Name
	if f.Resource != "" {
		key += "|" + f.Resource
	}
	return key
}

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
	cluster       string
	cs            kubernetes.Interface
	volumes       VolumeStats
	metrics       rightsizing.Query
	metricsErr    error
	clusterHealth func() []ClusterHealth
	backupStatus  func(ctx context.Context) (BackupStatus, error)
	now           time.Time
}

// collect checks every enabled rule. A kind in failed could not be read: what
// is open of it stays as it is.
func (c checker) collect(ctx context.Context, s Settings) (found []Finding, failed map[string]string) {
	failed = map[string]string{}
	record := func(f Finding) {
		if r := s.Rules[f.Kind]; r.Enabled && r.matches(f.Namespace) {
			f.Detail = clipRunes(f.Detail, 200)
			found = append(found, f)
		}
	}
	add := func(kind, ns, name, detail string) {
		record(Finding{Kind: kind, Namespace: ns, Name: name, Detail: detail})
	}
	after := func(kind string) time.Duration { return time.Duration(s.Rules[kind].Threshold) * time.Minute }
	addTimed := func(f Finding, since time.Time) {
		if since.IsZero() {
			f.Wait = after(f.Kind)
		} else if c.now.Sub(since) < after(f.Kind) {
			return
		}
		record(f)
	}
	on := func(kind string) bool { return s.Rules[kind].Enabled }
	fail := func(err error, kinds ...string) {
		for _, k := range kinds {
			if on(k) && (failed[k] == "" || apierrors.IsForbidden(err)) {
				failed[k] = readError(err)
			}
		}
	}

	if on(KindDiskFillForecast) {
		findings, err := c.collectDiskForecast(ctx, s.Rules[KindDiskFillForecast], s.Rules[KindPVCUsage])
		if err != nil {
			fail(err, KindDiskFillForecast)
		}
		for _, f := range findings {
			record(f)
		}
	}
	c.collectSelf(ctx, s, record, addTimed, failed)
	if c.cs == nil {
		return
	}

	checkSignals := on(KindCrashLoop) || on(KindOOM)
	checkPodWaiting := on(KindImagePull) || on(KindPodPending)
	if checkSignals || on(KindPodFailed) || checkPodWaiting {
		err := pages(func(o metav1.ListOptions) (string, error) {
			l, err := c.cs.CoreV1().Pods("").List(ctx, o)
			if err != nil {
				return "", err
			}
			for i := range l.Items {
				p := &l.Items[i]
				if checkSignals {
					raw, err := json.Marshal(p)
					if err == nil {
						sig := diag.Signals(raw, c.now)
						if sig.CrashContainer != "" {
							record(Finding{Kind: KindCrashLoop, Namespace: p.Namespace, Name: p.Name, Node: p.Spec.NodeName, Detail: fmt.Sprintf("container %s restarts in a loop (%d restarts)", sig.CrashContainer, sig.CrashRestarts)})
						}
						if sig.OOMContainer != "" {
							record(Finding{Kind: KindOOM, Namespace: p.Namespace, Name: p.Name, Node: p.Spec.NodeName, Detail: fmt.Sprintf("container %s was OOM killed at %s", sig.OOMContainer, sig.OOMAt.UTC().Format("15:04 MST"))})
						}
					}
				}
				if p.DeletionTimestamp != nil {
					continue
				}
				if on(KindPodFailed) && p.Status.Phase == corev1.PodFailed {
					reason := p.Status.Reason
					if reason == "" {
						reason = "phase Failed"
					}
					addTimed(Finding{Kind: KindPodFailed, Namespace: p.Namespace, Name: p.Name, Node: p.Spec.NodeName, Detail: reason, Instance: string(p.UID)}, failedSince(p))
				}
				if checkPodWaiting {
					checkWaitingPod(p, addTimed)
				}
			}
			return l.Continue, nil
		})
		if err != nil {
			fail(err, KindCrashLoop, KindOOM, KindPodFailed, KindImagePull, KindPodPending)
		}
	}

	if on(KindWorkloadUnavailable) || on(KindRolloutStuck) {
		c.collectWorkloads(ctx, on, add, addTimed, fail)
	}
	if on(KindServiceNoEndpoints) {
		if err := c.collectServicesWithoutEndpoints(ctx, s.Rules[KindServiceNoEndpoints], addTimed); err != nil {
			fail(err, KindServiceNoEndpoints)
		}
	}
	if on(KindHPAMaxed) {
		if err := c.collectAutoscalers(ctx, addTimed); err != nil {
			fail(err, KindHPAMaxed)
		}
	}
	if on(KindJobFailed) {
		if err := c.collectFailedJobs(ctx, add); err != nil {
			fail(err, KindJobFailed)
		}
	}
	if on(KindCronJobMissed) {
		if err := c.collectMissedCronJobs(ctx, after(KindCronJobMissed), add); err != nil {
			fail(err, KindCronJobMissed)
		}
	}

	if on(KindNodeNotReady) || on(KindNodePressure) {
		readyAfter := after(KindNodeNotReady)
		err := pages(func(o metav1.ListOptions) (string, error) {
			l, err := c.cs.CoreV1().Nodes().List(ctx, o)
			if err != nil {
				return "", err
			}
			for i := range l.Items {
				n := &l.Items[i]
				var pressure []string
				for _, cond := range n.Status.Conditions {
					switch cond.Type {
					case corev1.NodeReady:
						if on(KindNodeNotReady) && cond.Status != corev1.ConditionTrue && c.now.Sub(cond.LastTransitionTime.Time) >= readyAfter {
							add(KindNodeNotReady, "", n.Name, fmt.Sprintf("not ready since %s (%s)", cond.LastTransitionTime.UTC().Format("2006-01-02 15:04 MST"), cond.Reason))
						}
					case corev1.NodeMemoryPressure, corev1.NodeDiskPressure, corev1.NodePIDPressure:
						if on(KindNodePressure) && cond.Status == corev1.ConditionTrue {
							pressure = append(pressure, string(cond.Type))
						}
					}
				}
				if len(pressure) != 0 {
					add(KindNodePressure, "", n.Name, strings.Join(pressure, ", "))
				}
			}
			return l.Continue, nil
		})
		if err != nil {
			fail(err, KindNodeNotReady, KindNodePressure)
		}
	}
	if on(KindPVCPending) {
		if err := c.collectPendingClaims(ctx, addTimed); err != nil {
			fail(err, KindPVCPending)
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
