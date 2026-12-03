package kube

// Drain a node: decide what happens to each pod on it (the filters of kubectl
// drain), then evict through the Eviction API (policy/v1) until the pods are
// gone, retrying the refusals of a PodDisruptionBudget (ADR 0009).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// mirrorAnnotation marks the API object of a static pod.
const mirrorAnnotation = "kubernetes.io/config.mirror"

// maxNodePods bounds the pods read for one node (kubelets allow 110 by default).
const maxNodePods = 5000

// DrainOptions are the choices of a drain, as the flags of kubectl drain.
type DrainOptions struct {
	// GracePeriodSeconds overrides the pod's own grace period when set.
	GracePeriodSeconds *int64
	DeleteEmptyDirData bool
	IgnoreDaemonSets   bool
	// Force evicts pods that no controller manages.
	Force bool
	// Poll is the pause between two looks at the node and Retry the pause
	// before a refused eviction is tried again; zero means 1 s and 5 s.
	Poll, Retry time.Duration
}

// What a drain does with a pod.
const (
	PlanEvict  = "evict"
	PlanSkip   = "skip"
	PlanRefuse = "refuse"
)

// PlanPod is one pod on the node and what a drain does with it.
type PlanPod struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Owner is "Kind/name" of the controller, "" for none.
	Owner  string `json:"owner"`
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
	UID    string `json:"-"`
}

// PodsOnNode lists the pods bound to node, in every namespace.
func (c *Client) PodsOnNode(ctx context.Context, node string) ([]Object, error) {
	var out []Object
	err := c.EachObject(ctx, PodsGVR, "", Selectors{Field: "spec.nodeName=" + node}, maxNodePods+1, func(o Object) { out = append(out, o) })
	if err == nil && len(out) > maxNodePods {
		err = errors.New("kube: too many pods on the node to drain it safely")
	}
	return out, err
}

// PlanDrain applies the filters of kubectl drain to pods: static (mirror) pods
// are left alone; DaemonSet pods are left alone or refuse the drain; pods with
// emptyDir volumes and pods without a controller refuse it unless the option
// says otherwise. A finished pod is always evicted.
func PlanDrain(pods []Object, o DrainOptions) []PlanPod {
	out := make([]PlanPod, 0, len(pods))
	for _, pod := range pods {
		p := PlanPod{Namespace: str(pod, "metadata", "namespace"), Name: str(pod, "metadata", "name"), UID: str(pod, "metadata", "uid"), Action: PlanEvict, Owner: controller(pod)}
		kind, _, _ := strings.Cut(p.Owner, "/")
		meta, _ := pod["metadata"].(map[string]any)
		ann, _ := meta["annotations"].(map[string]any)
		status, _ := pod["status"].(map[string]any)
		finished := status["phase"] == "Succeeded" || status["phase"] == "Failed"
		_, mirror := ann[mirrorAnnotation]
		var refused []string
		switch {
		case mirror:
			p.Action, p.Reason = PlanSkip, "static (mirror) pod"
		case finished:
		case kind == "DaemonSet":
			if o.IgnoreDaemonSets {
				p.Action, p.Reason = PlanSkip, "managed by a DaemonSet"
			} else {
				refused = append(refused, "managed by a DaemonSet (needs ignore DaemonSets)")
			}
		default:
			if kind == "" && !o.Force {
				refused = append(refused, "not managed by a controller (needs force)")
			}
			if hasEmptyDir(pod) && !o.DeleteEmptyDirData {
				refused = append(refused, "uses an emptyDir volume (needs delete emptyDir data)")
			}
		}
		if len(refused) > 0 {
			p.Action, p.Reason = PlanRefuse, strings.Join(refused, "; ")
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b PlanPod) int {
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	return out
}

func hasEmptyDir(pod Object) bool {
	spec, _ := pod["spec"].(map[string]any)
	vols, _ := spec["volumes"].([]any)
	for _, v := range vols {
		m, _ := v.(map[string]any)
		if _, ok := m["emptyDir"]; ok {
			return true
		}
	}
	return false
}

// Evict asks the API server to evict one pod (policy/v1), only if it is still
// the pod with that uid. A PodDisruptionBudget that does not allow it answers
// 429.
func (c *Client) Evict(ctx context.Context, ns, name, uid string, grace *int64) error {
	opts := map[string]any{}
	if uid != "" {
		opts["preconditions"] = map[string]any{"uid": uid}
	}
	if grace != nil {
		opts["gracePeriodSeconds"] = *grace
	}
	body, err := json.Marshal(map[string]any{
		"apiVersion": "policy/v1", "kind": "Eviction",
		"metadata":      map[string]any{"name": name, "namespace": ns},
		"deleteOptions": opts,
	})
	if err != nil {
		return err
	}
	resp, err := c.send(ctx, http.MethodPost, append(PodsGVR.path(ns), name, "eviction"), nil, "application/json", body)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxObjectBytes))
	_ = resp.Body.Close()
	return nil
}

// Where a pod of a drain ends up.
const (
	// DrainEvicting: the eviction was accepted and the pod is stopping.
	DrainEvicting = "evicting"
	// DrainEvicted: the pod is gone from the node.
	DrainEvicted = "evicted"
	// DrainBlocked: a PodDisruptionBudget refuses the eviction (it is retried).
	DrainBlocked = "blocked"
	DrainFailed  = "failed"
	// DrainTerminating: accepted, but the pod was still there when the drain ended.
	DrainTerminating = "terminating"
	// DrainPending: the drain ended before the pod could be evicted.
	DrainPending = "pending"
	// DrainUnknown: the eviction was sent and no clear answer came back.
	DrainUnknown = "unknown"
)

// DrainResult is the state of one pod.
type DrainResult struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Message   string `json:"message,omitempty"`
	// Attempt counts the evictions a disruption budget has refused so far.
	Attempt int `json:"attempt,omitempty"`
}

// callTimeout bounds one eviction or one look at the node.
const callTimeout = 15 * time.Second

// Drain evicts the pods of plan whose action is PlanEvict and waits until they
// have left node. ctx bounds the whole drain: when it ends no new eviction is
// sent; one already on its way is finished, so that its outcome is known.
// report is told every change of a pod; tick is called once per round, and an
// error from it stops the drain. The results are in plan order.
func (c *Client) Drain(ctx context.Context, node string, plan []PlanPod, o DrainOptions, report func(DrainResult), tick func() error) []DrainResult {
	poll, retry := o.Poll, o.Retry
	if poll <= 0 {
		poll = time.Second
	}
	if retry <= 0 {
		retry = 5 * time.Second
	}
	type state struct {
		pod  PlanPod
		res  DrainResult
		next time.Time // when to send the eviction (again)
		sent bool      // accepted, or possibly accepted
		done bool
	}
	var pods []*state
	for _, p := range plan {
		if p.Action == PlanEvict {
			pods = append(pods, &state{pod: p, res: DrainResult{Namespace: p.Namespace, Name: p.Name, Status: DrainPending}})
		}
	}
	var reported = map[*state]DrainResult{}
	set := func(s *state, status, msg string) {
		s.res.Status, s.res.Message = status, msg
		if last, ok := reported[s]; ok && last == s.res {
			return
		}
		reported[s] = s.res
		report(s.res)
	}
	left := len(pods)
	for left > 0 && ctx.Err() == nil {
		if tick != nil && tick() != nil {
			break
		}
		for _, s := range pods {
			if s.done || s.sent || time.Now().Before(s.next) {
				continue
			}
			if ctx.Err() != nil {
				break
			}
			call, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
			err := c.Evict(call, s.pod.Namespace, s.pod.Name, s.pod.UID, o.GracePeriodSeconds)
			cancel()
			se, isStatus := AsStatus(err)
			switch {
			case err == nil:
				s.sent = true
				set(s, DrainEvicting, "")
			case errors.Is(err, ErrOutcomeUnknown):
				s.sent = true
				set(s, DrainUnknown, "no clear answer to the eviction")
			case isStatus && se.Code == http.StatusNotFound:
				s.done, left = true, left-1
				set(s, DrainEvicted, "already gone")
			case isStatus && se.Code == http.StatusTooManyRequests:
				wait := max(retry, se.RetryAfter)
				s.next = time.Now().Add(wait)
				// Every refusal is reported, so that a budget which will never
				// allow the eviction does not look like a hang.
				s.res.Attempt++
				set(s, DrainBlocked, fmt.Sprintf("%s (attempt %d, next in %s)", blockedBy(se), s.res.Attempt, wait.Round(time.Second)))
			case isStatus && se.Code == http.StatusConflict:
				// Another pod of that name, or a concurrent change: the look
				// below tells whether ours is still there.
				s.next = time.Now().Add(retry)
				set(s, DrainPending, se.Message)
			case isStatus:
				s.done, left = true, left-1
				set(s, DrainFailed, se.Message)
			default:
				s.next = time.Now().Add(retry)
				set(s, DrainPending, "cannot reach the Kubernetes API server")
			}
		}
		call, cancel := context.WithTimeout(ctx, callTimeout)
		now, err := c.PodsOnNode(call, node)
		cancel()
		if err == nil {
			present := make(map[string]bool, len(now))
			for _, p := range now {
				present[str(p, "metadata", "uid")] = true
			}
			for _, s := range pods {
				if !s.done && !present[s.pod.UID] {
					s.done, left = true, left-1
					set(s, DrainEvicted, "")
				}
			}
		}
		if left == 0 {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(poll):
		}
	}
	out := make([]DrainResult, len(pods))
	for i, s := range pods {
		if !s.done && s.res.Status == DrainEvicting {
			s.res.Status, s.res.Message = DrainTerminating, "still stopping when the drain ended"
		}
		out[i] = s.res
	}
	return out
}

// blockedBy is the API server's reason for refusing an eviction, with its
// causes: they name the disruption budget and what it needs.
func blockedBy(se *StatusError) string {
	msg := se.Message
	for _, c := range se.Causes {
		if c.Message != "" && !strings.Contains(msg, c.Message) {
			msg += " " + c.Message
		}
	}
	return msg
}
