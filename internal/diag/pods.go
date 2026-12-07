package diag

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

type containerStatus struct {
	Name         string `json:"name"`
	RestartCount int    `json:"restartCount"`
	State        cstate `json:"state"`
	LastState    cstate `json:"lastState"`
}

type cstate struct {
	Waiting *struct {
		Reason string `json:"reason"`
	} `json:"waiting"`
	Terminated *struct {
		Reason     string    `json:"reason"`
		ExitCode   int       `json:"exitCode"`
		FinishedAt time.Time `json:"finishedAt"`
	} `json:"terminated"`
}

// crashLooping reports whether a container restarts in a loop. Up to Kubernetes
// 1.3x a container waiting for its next start says so (waiting, reason
// CrashLoopBackOff); newer kubelets keep it in its terminated state (reason
// Error) while it waits. So a container that has restarted and is terminated,
// in a pod that will start it again, loops too. An init container that ended
// well (exit 0) is done, whatever its restarts were.
func crashLooping(c containerStatus, policy string, init bool) bool {
	if w := c.State.Waiting; w != nil && w.Reason == "CrashLoopBackOff" {
		return true
	}
	t := c.State.Terminated
	if t == nil || c.RestartCount == 0 || policy == "Never" {
		return false
	}
	if init || policy == "OnFailure" {
		return t.ExitCode != 0
	}
	return true // Always (the default): any end is followed by a start
}

// crashLoop returns the first container of p that restarts in a loop, if any.
func (p podJSON) crashLoop() (containerStatus, bool) {
	for _, c := range p.Status.InitContainerStatuses {
		if crashLooping(c, p.Spec.RestartPolicy, true) {
			return c, true
		}
	}
	for _, c := range p.Status.ContainerStatuses {
		if crashLooping(c, p.Spec.RestartPolicy, false) {
			return c, true
		}
	}
	return containerStatus{}, false
}

type podJSON struct {
	Metadata struct {
		Name              string     `json:"name"`
		Namespace         string     `json:"namespace"`
		CreationTimestamp time.Time  `json:"creationTimestamp"`
		DeletionTimestamp *time.Time `json:"deletionTimestamp"`
	} `json:"metadata"`
	Spec struct {
		RestartPolicy string `json:"restartPolicy"`
	} `json:"spec"`
	Status struct {
		Phase                 string            `json:"phase"`
		Reason                string            `json:"reason"`
		ContainerStatuses     []containerStatus `json:"containerStatuses"`
		InitContainerStatuses []containerStatus `json:"initContainerStatuses"`
		Conditions            []struct {
			Type    string `json:"type"`
			Status  string `json:"status"`
			Reason  string `json:"reason"`
			Message string `json:"message"`
		} `json:"conditions"`
	} `json:"status"`
}

// Pod problem kinds, in the order they are tried: a pod is counted once.
const (
	KindEvicted   = "Evicted"
	KindCrashLoop = "CrashLoopBackOff"
	KindImagePull = "ImagePullBackOff"
	KindOOM       = "OOMKilled"
	KindPending   = "Pending"
)

var podKinds = []string{KindCrashLoop, KindImagePull, KindOOM, KindPending, KindEvicted}

// classifyPod returns the problem of a pod, or nil. A pod that is being
// deleted or has finished is not a problem.
func classifyPod(p podJSON, now time.Time) *Finding {
	if p.Metadata.DeletionTimestamp != nil || p.Status.Phase == "Succeeded" {
		return nil
	}
	obj := &Object{Kind: "Pod", Namespace: p.Metadata.Namespace, Name: p.Metadata.Name}
	mk := func(kind, msg string) *Finding {
		return &Finding{Severity: SevWarn, Kind: kind, Message: msg, Object: obj}
	}
	if p.Status.Reason == "Evicted" {
		return mk(KindEvicted, "evicted")
	}
	all := append(append([]containerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...)
	if c, ok := p.crashLoop(); ok {
		return mk(KindCrashLoop, fmt.Sprintf("container %s restarts in a loop (%d restarts)", c.Name, c.RestartCount))
	}
	for _, c := range all {
		if w := c.State.Waiting; w != nil && (w.Reason == "ImagePullBackOff" || w.Reason == "ErrImagePull") {
			return mk(KindImagePull, fmt.Sprintf("container %s cannot pull its image (%s)", c.Name, w.Reason))
		}
	}
	for _, c := range all {
		for _, st := range []cstate{c.LastState, c.State} {
			if t := st.Terminated; t != nil && t.Reason == "OOMKilled" && now.Sub(t.FinishedAt) <= OOMWindow {
				return mk(KindOOM, fmt.Sprintf("container %s was OOM killed %s ago (%d restarts)", c.Name, shortAge(now.Sub(t.FinishedAt)), c.RestartCount))
			}
		}
	}
	if p.Status.Phase == "Pending" && !p.Metadata.CreationTimestamp.IsZero() && now.Sub(p.Metadata.CreationTimestamp) > PendingAge {
		why := ""
		for _, c := range p.Status.Conditions {
			if c.Type == "PodScheduled" && c.Status == "False" {
				why = capText(c.Reason + ": " + c.Message)
			}
		}
		if why == "" {
			for _, c := range all {
				if w := c.State.Waiting; w != nil && w.Reason != "" {
					why = w.Reason
					break
				}
			}
		}
		msg := "pending for " + shortAge(now.Sub(p.Metadata.CreationTimestamp))
		if why != "" {
			msg += ": " + why
		}
		return mk(KindPending, msg)
	}
	return nil
}

func shortAge(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func checkPods(ctx context.Context, r Reader, o Options, now time.Time) (Section, error) {
	s := Section{Status: StatusOK, Severity: SevOK, Counts: map[string]int{"total": 0, "failing": 0}}
	var fs []Finding
	trunc, err := listAll(ctx, r, podsGVR, o.Namespace, sel0, PodPage, PodPages, func(raw json.RawMessage) {
		var p podJSON
		if json.Unmarshal(raw, &p) != nil || (o.Hide != nil && o.Hide(p.Metadata.Namespace, p.Metadata.Name)) {
			return
		}
		s.Counts["total"]++
		if f := classifyPod(p, now); f != nil {
			s.Counts["failing"]++
			s.Counts[f.Kind]++
			fs = append(fs, *f)
		}
	})
	if err != nil {
		return Section{}, err
	}
	s.Truncated = trunc
	finishPods(&s, fs)
	return s, nil
}

// finishPods sets the severity: a few failing pods are a warning; a quarter
// of all (from five on) is critical.
func finishPods(s *Section, fs []Finding) {
	for _, k := range podKinds {
		if _, ok := s.Counts[k]; !ok {
			s.Counts[k] = 0
		}
	}
	if n := s.Counts["failing"]; n > 0 {
		s.Severity = SevWarn
		if n >= 5 && n*4 >= s.Counts["total"] {
			s.Severity = SevCrit
			for i := range fs {
				fs[i].Severity = SevCrit
			}
		}
	}
	s.Findings = sortFindings(fs)
}

// PodSignals is what the alerts watch for in one pod.
type PodSignals struct {
	// CrashContainer restarts in a loop; "" when none does.
	CrashContainer string
	CrashRestarts  int
	// OOMContainer was OOM killed within OOMWindow; "" when none was.
	OOMContainer string
	OOMAt        time.Time
}

// Signals reads the signals of one pod, as the API returns it, with the same
// rules as the diagnostic. A pod being deleted or finished well has none.
func Signals(raw []byte, now time.Time) PodSignals {
	var p podJSON
	var s PodSignals
	if json.Unmarshal(raw, &p) != nil || p.Metadata.DeletionTimestamp != nil || p.Status.Phase == "Succeeded" {
		return s
	}
	if c, ok := p.crashLoop(); ok {
		s.CrashContainer, s.CrashRestarts = c.Name, c.RestartCount
	}
	for _, c := range append(append([]containerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
		for _, st := range []cstate{c.LastState, c.State} {
			if t := st.Terminated; t != nil && t.Reason == "OOMKilled" && now.Sub(t.FinishedAt) <= OOMWindow && t.FinishedAt.After(s.OOMAt) {
				s.OOMContainer, s.OOMAt = c.Name, t.FinishedAt
			}
		}
	}
	return s
}
