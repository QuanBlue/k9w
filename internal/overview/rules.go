package overview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"k8s.io/apimachinery/pkg/api/resource"
)

type meta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace"`
	CreationTimestamp time.Time         `json:"creationTimestamp"`
	DeletionTimestamp *time.Time        `json:"deletionTimestamp"`
	Annotations       map[string]string `json:"annotations"`
	Labels            map[string]string `json:"labels"`
	ManagedFields     []managedField    `json:"managedFields"`
}

type managedField struct {
	Manager     string                     `json:"manager"`
	Operation   string                     `json:"operation"`
	Subresource string                     `json:"subresource"`
	Time        time.Time                  `json:"time"`
	FieldsV1    map[string]json.RawMessage `json:"fieldsV1"`
}

type condition struct {
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason"`
	Message            string    `json:"message"`
	LastTransitionTime time.Time `json:"lastTransitionTime"`
	LastUpdateTime     time.Time `json:"lastUpdateTime"`
}

// ---- pods ----

type cstate struct {
	Waiting *struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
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

type containerStatus struct {
	Name         string `json:"name"`
	Image        string `json:"image"`
	RestartCount int    `json:"restartCount"`
	State        cstate `json:"state"`
	LastState    cstate `json:"lastState"`
}

type podResources struct {
	Resources struct {
		Requests map[string]resource.Quantity `json:"requests"`
	} `json:"resources"`
}

type podJSON struct {
	Metadata meta `json:"metadata"`
	Spec     struct {
		NodeName       string         `json:"nodeName"`
		RestartPolicy  string         `json:"restartPolicy"`
		Containers     []podResources `json:"containers"`
		InitContainers []podResources `json:"initContainers"`
	} `json:"spec"`
	Status struct {
		Phase                 string            `json:"phase"`
		Reason                string            `json:"reason"`
		Message               string            `json:"message"`
		StartTime             *time.Time        `json:"startTime"`
		ContainerStatuses     []containerStatus `json:"containerStatuses"`
		InitContainerStatuses []containerStatus `json:"initContainerStatuses"`
		Conditions            []condition       `json:"conditions"`
	} `json:"status"`
}

// Pod reasons, in the order they are tried: a pod is listed once, for the first that fits.
const (
	ReasonCrashLoop    = "CrashLoopBackOff"
	ReasonImagePull    = "ImagePullBackOff"
	ReasonConfig       = "CreateContainerConfigError"
	ReasonOOM          = "OOMKilled"
	ReasonPending      = "Pending"
	ReasonRestarts     = "Restarts"
	ReasonEvicted      = "Evicted"
	ReasonFailed       = "Failed"
	ReasonNotReady     = "NotReady"
	ReasonCordoned     = "Cordoned"
	ReasonPVCPending   = "Pending"
	ReasonJobFailed    = "Failed"
	ReasonReplicasDown = "NotReady"
)

// requests is what the scheduler reserves for the pod: the sum over its
// containers, or the largest init container's if that is more (per resource).
func (p podJSON) requests() (cpu, mem int64) {
	q := func(c podResources, name string) int64 {
		v, ok := c.Resources.Requests[name]
		if !ok {
			return 0
		}
		if name == "cpu" {
			return v.MilliValue()
		}
		return v.Value()
	}
	for _, c := range p.Spec.Containers {
		cpu, mem = cpu+q(c, "cpu"), mem+q(c, "memory")
	}
	for _, c := range p.Spec.InitContainers {
		cpu, mem = max(cpu, q(c, "cpu")), max(mem, q(c, "memory"))
	}
	return cpu, mem
}

// countPod counts p in its phase, or in CrashLoop when a container of it loops.
func countPod(pc *PodCounts, p podJSON) {
	pc.Total++
	if p.Status.Phase != "Succeeded" && p.Status.Phase != "Failed" {
		if _, ok := p.crashLoop(); ok {
			pc.CrashLoop++
			return
		}
	}
	switch p.Status.Phase {
	case "Running":
		pc.Running++
	case "Pending":
		pc.Pending++
	case "Failed":
		pc.Failed++
	case "Succeeded":
		pc.Succeeded++
	default:
		pc.Unknown++
	}
}

// classifyPod returns why a pod needs attention, or nil. A pod being deleted
// or one that finished well does not.
func classifyPod(p podJSON, now time.Time) *Item {
	if p.Metadata.DeletionTimestamp != nil || p.Status.Phase == "Succeeded" {
		return nil
	}
	created := p.Metadata.CreationTimestamp
	mk := func(sev, reason, msg string, since time.Time) *Item {
		if since.IsZero() {
			since = created
		}
		return &Item{Severity: sev, Kind: "Pod", Namespace: p.Metadata.Namespace, Name: p.Metadata.Name, Reason: reason, Message: capText(msg), Since: since.UTC()}
	}
	all := append(append([]containerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...)
	if p.Status.Phase == "Failed" {
		reason := p.Status.Reason
		if reason == "" {
			reason = ReasonFailed
		}
		msg := "failed"
		if p.Status.Message != "" {
			msg = p.Status.Message
		}
		if reason == ReasonEvicted {
			return mk(SevWarn, ReasonEvicted, msg, time.Time{})
		}
		return mk(SevWarn, reason, msg, lastFinish(all))
	}
	if c, ok := p.crashLoop(); ok {
		return mk(SevCrit, ReasonCrashLoop, fmt.Sprintf("container %s restarts in a loop (%d restarts)", c.Name, c.RestartCount), firstCrash(c))
	}
	for _, c := range all {
		if w := c.State.Waiting; w != nil && (w.Reason == "ImagePullBackOff" || w.Reason == "ErrImagePull" || w.Reason == "InvalidImageName") {
			return mk(SevCrit, ReasonImagePull, fmt.Sprintf("container %s cannot pull %s (%s)", c.Name, c.Image, w.Reason), time.Time{})
		}
	}
	for _, c := range all {
		if w := c.State.Waiting; w != nil && (w.Reason == "CreateContainerConfigError" || w.Reason == "CreateContainerError") {
			msg := fmt.Sprintf("container %s cannot start", c.Name)
			if w.Message != "" {
				msg += ": " + w.Message
			}
			return mk(SevCrit, ReasonConfig, msg, time.Time{})
		}
	}
	for _, c := range all {
		for _, st := range []cstate{c.State, c.LastState} {
			if t := st.Terminated; t != nil && t.Reason == "OOMKilled" && now.Sub(t.FinishedAt) <= OOMWindow {
				return mk(SevCrit, ReasonOOM, fmt.Sprintf("container %s ran out of memory %s ago (%d restarts)", c.Name, shortAge(now.Sub(t.FinishedAt)), c.RestartCount), t.FinishedAt)
			}
		}
	}
	if p.Status.Phase == "Pending" && !created.IsZero() && now.Sub(created) > PendingAge {
		why := ""
		for _, c := range p.Status.Conditions {
			if c.Type == "PodScheduled" && c.Status == "False" {
				why = c.Reason
				if c.Message != "" {
					why += ": " + c.Message
				}
			}
		}
		if why == "" {
			for _, c := range all {
				if w := c.State.Waiting; w != nil && w.Reason != "" {
					why = fmt.Sprintf("container %s: %s", c.Name, w.Reason)
					break
				}
			}
		}
		msg := "pending for " + shortAge(now.Sub(created))
		if why != "" {
			msg += ": " + why
		}
		return mk(SevWarn, ReasonPending, msg, created)
	}
	for _, c := range all {
		if c.RestartCount < HighRestarts {
			continue
		}
		last := time.Time{}
		if t := c.LastState.Terminated; t != nil {
			last = t.FinishedAt
		}
		if !last.IsZero() && now.Sub(last) <= RestartWindow {
			return mk(SevWarn, ReasonRestarts, fmt.Sprintf("container %s restarted %d times, the last %s ago", c.Name, c.RestartCount, shortAge(now.Sub(last))), last)
		}
	}
	return nil
}

// firstCrash is when a crash loop is known to go on since: the last finish of the container.
func firstCrash(c containerStatus) time.Time {
	if t := c.LastState.Terminated; t != nil {
		return t.FinishedAt
	}
	return time.Time{}
}

func lastFinish(cs []containerStatus) time.Time {
	var t time.Time
	for _, c := range cs {
		for _, st := range []cstate{c.State, c.LastState} {
			if x := st.Terminated; x != nil && x.FinishedAt.After(t) {
				t = x.FinishedAt
			}
		}
	}
	return t
}

// ---- workloads ----

type workloadJSON struct {
	Kind     string `json:"-"`
	Metadata meta   `json:"metadata"`
	Spec     struct {
		Replicas *int32 `json:"replicas"`
		Paused   bool   `json:"paused"`
	} `json:"spec"`
	Status struct {
		Replicas               int32       `json:"replicas"`
		ReadyReplicas          int32       `json:"readyReplicas"`
		DesiredNumberScheduled int32       `json:"desiredNumberScheduled"`
		NumberReady            int32       `json:"numberReady"`
		Conditions             []condition `json:"conditions"`
	} `json:"status"`
}

// desiredReady is how many replicas a workload wants and how many are ready.
func (w workloadJSON) desiredReady() (desired, ready int32) {
	if w.Kind == "DaemonSet" {
		return w.Status.DesiredNumberScheduled, w.Status.NumberReady
	}
	desired = 1
	if w.Spec.Replicas != nil {
		desired = *w.Spec.Replicas
	}
	return desired, w.Status.ReadyReplicas
}

// classifyWorkload: a Deployment, StatefulSet or DaemonSet with fewer ready
// replicas than it wants. None ready is critical.
func classifyWorkload(w workloadJSON, _ time.Time) *Item {
	if w.Metadata.DeletionTimestamp != nil {
		return nil
	}
	desired, ready := w.desiredReady()
	if desired <= 0 || ready >= desired {
		return nil
	}
	sev := SevWarn
	if ready == 0 {
		sev = SevCrit
	}
	since := w.Metadata.CreationTimestamp
	for _, c := range w.Status.Conditions {
		if c.Type == "Available" && c.Status == "False" && !c.LastTransitionTime.IsZero() {
			since = c.LastTransitionTime
		}
	}
	msg := fmt.Sprintf("%d of %d ready", ready, desired)
	if w.Kind == "DaemonSet" {
		msg = fmt.Sprintf("%d of %d scheduled pods ready", ready, desired)
	}
	if w.Spec.Paused {
		msg += " (rollout paused)"
	}
	return &Item{Severity: sev, Kind: w.Kind, Namespace: w.Metadata.Namespace, Name: w.Metadata.Name, Reason: ReasonReplicasDown, Message: msg, Since: since.UTC()}
}

// changes lists the workloads whose spec someone changed in the last
// ChangeWindow, from the managed fields of the object: a scale (the scale
// subresource), a restart (kubectl rollout restart), another change of the
// spec (a rollout of a new template, mostly), or the creation. The newest
// change of each workload is listed, newest first.
func changes(ws []workloadJSON, now time.Time) []Change {
	out := []Change{}
	for _, w := range ws {
		var best *managedField
		for i := range w.Metadata.ManagedFields {
			f := &w.Metadata.ManagedFields[i]
			if f.Time.IsZero() || now.Sub(f.Time) > ChangeWindow || f.Subresource == "status" {
				continue
			}
			if f.Subresource != "scale" && !touchesSpec(f.FieldsV1) {
				continue
			}
			if best == nil || f.Time.After(best.Time) {
				best = f
			}
		}
		if best == nil {
			continue
		}
		desired, _ := w.desiredReady()
		what := ""
		switch {
		case best.Subresource == "scale":
			what = fmt.Sprintf("scaled to %d", desired)
		case best.Time.Sub(w.Metadata.CreationTimestamp).Abs() < 2*time.Second:
			what = "created"
		case best.Manager == "kubectl-rollout":
			what = "restarted or rolled back"
		default:
			what = "spec changed"
			if rev := w.Metadata.Annotations["deployment.kubernetes.io/revision"]; rev != "" && w.Kind == "Deployment" {
				if _, err := strconv.Atoi(rev); err == nil {
					what = "rolled out revision " + rev
				}
			}
		}
		out = append(out, Change{Kind: w.Kind, Namespace: w.Metadata.Namespace, Name: w.Metadata.Name, What: what, By: capText(best.Manager), At: best.Time.UTC()})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	if len(out) > MaxChanges {
		out = out[:MaxChanges]
	}
	return out
}

func touchesSpec(f map[string]json.RawMessage) bool {
	raw, ok := f["f:spec"]
	return ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("{}"))
}

// ---- claims and jobs ----

type pvcJSON struct {
	Metadata meta `json:"metadata"`
	Spec     struct {
		StorageClassName *string `json:"storageClassName"`
	} `json:"spec"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

type scJSON struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	VolumeBindingMode string `json:"volumeBindingMode"`
}

// classifyPVC: a claim pending longer than PVCPendingAge. One whose storage
// class binds on first use and that no pod uses yet is waiting as it should.
func classifyPVC(p pvcJSON, now time.Time, waitFirst map[string]bool) *Item {
	if p.Status.Phase != "Pending" || p.Metadata.DeletionTimestamp != nil || now.Sub(p.Metadata.CreationTimestamp) <= PVCPendingAge {
		return nil
	}
	if sc := p.Spec.StorageClassName; sc != nil && waitFirst[*sc] && p.Metadata.Annotations["volume.kubernetes.io/selected-node"] == "" {
		return nil
	}
	return &Item{Severity: SevWarn, Kind: "PersistentVolumeClaim", Namespace: p.Metadata.Namespace, Name: p.Metadata.Name, Reason: ReasonPVCPending,
		Message: "pending for " + shortAge(now.Sub(p.Metadata.CreationTimestamp)), Since: p.Metadata.CreationTimestamp.UTC()}
}

type jobJSON struct {
	Metadata meta `json:"metadata"`
	Status   struct {
		Conditions []condition `json:"conditions"`
	} `json:"status"`
}

// classifyJob: a Job whose Failed condition is true.
func classifyJob(j jobJSON) *Item {
	for _, c := range j.Status.Conditions {
		if c.Type == "Failed" && c.Status == "True" {
			msg := "failed"
			if c.Reason != "" {
				msg += ": " + c.Reason
			}
			if c.Message != "" {
				msg += " (" + c.Message + ")"
			}
			since := c.LastTransitionTime
			if since.IsZero() {
				since = j.Metadata.CreationTimestamp
			}
			return &Item{Severity: SevWarn, Kind: "Job", Namespace: j.Metadata.Namespace, Name: j.Metadata.Name, Reason: ReasonJobFailed, Message: capText(msg), Since: since.UTC()}
		}
	}
	return nil
}

// ---- nodes ----

type nodeJSON struct {
	Metadata meta `json:"metadata"`
	Spec     struct {
		Unschedulable bool `json:"unschedulable"`
	} `json:"spec"`
	Status struct {
		Conditions  []condition                  `json:"conditions"`
		Allocatable map[string]resource.Quantity `json:"allocatable"`
		NodeInfo    struct {
			KubeletVersion string `json:"kubeletVersion"`
		} `json:"nodeInfo"`
	} `json:"status"`
}

func nodeReady(n nodeJSON) (ready bool, c *condition) {
	for i := range n.Status.Conditions {
		if n.Status.Conditions[i].Type == "Ready" {
			return n.Status.Conditions[i].Status == "True", &n.Status.Conditions[i]
		}
	}
	return false, nil
}

// classifyNode: NotReady (critical) and cordoned (a warning).
func classifyNode(n nodeJSON) []Item {
	var out []Item
	ready, c := nodeReady(n)
	if !ready {
		msg, since := "has no Ready condition", n.Metadata.CreationTimestamp
		if c != nil {
			msg = "not ready"
			if c.Reason != "" || c.Message != "" {
				msg += ": " + c.Reason + " " + c.Message
			}
			if !c.LastTransitionTime.IsZero() {
				since = c.LastTransitionTime
			}
		}
		out = append(out, Item{Severity: SevCrit, Kind: "Node", Name: n.Metadata.Name, Reason: ReasonNotReady, Message: capText(msg), Since: since.UTC()})
	}
	if n.Spec.Unschedulable {
		since := n.Metadata.CreationTimestamp
		for _, f := range n.Metadata.ManagedFields {
			if touchesSpec(f.FieldsV1) && f.Time.After(since) {
				since = f.Time
			}
		}
		out = append(out, Item{Severity: SevWarn, Kind: "Node", Name: n.Metadata.Name, Reason: ReasonCordoned, Message: "cordoned: no new pods are scheduled here", Since: since.UTC()})
	}
	return out
}

// summariseNodes counts the nodes and sums usage over allocatable, over the
// nodes that have both (as the header does).
func summariseNodes(nodes []nodeJSON, use map[string]kube.Usage, useErr error) *Cluster {
	cl := &Cluster{Nodes: len(nodes)}
	alloc := map[string]kube.Usage{}
	var all Resources
	for _, n := range nodes {
		if ok, _ := nodeReady(n); ok {
			cl.Ready++
		}
		if n.Spec.Unschedulable {
			cl.Cordoned++
		}
		cpu, okc := n.Status.Allocatable["cpu"]
		mem, okm := n.Status.Allocatable["memory"]
		if okc && okm {
			alloc[n.Metadata.Name] = kube.Usage{CPU: cpu.MilliValue(), Mem: mem.Value()}
			all.CPU, all.Mem = all.CPU+cpu.MilliValue(), all.Mem+mem.Value()
		}
	}
	if all.CPU > 0 && all.Mem > 0 {
		cl.Allocatable = &all
	}
	cl.NodeRows = nodeRows(nodes, alloc, use, useErr)
	if useErr != nil || use == nil {
		cl.MetricsNote = metricsNote(useErr)
		return cl
	}
	var cpu, mem Amount
	for name, u := range use {
		a, ok := alloc[name]
		if !ok {
			continue
		}
		cpu.Used, cpu.Alloc = cpu.Used+u.CPU, cpu.Alloc+a.CPU
		mem.Used, mem.Alloc = mem.Used+u.Mem, mem.Alloc+a.Mem
	}
	if cpu.Alloc <= 0 || mem.Alloc <= 0 {
		cl.MetricsNote = "no node reports its usage"
		return cl
	}
	cl.CPU, cl.Mem = &cpu, &mem
	return cl
}

func metricsNote(err error) string {
	if err == nil {
		return "metrics-server is not available"
	}
	if isForbidden(err) {
		return "you may not read the node metrics"
	}
	if se, ok := kube.AsStatus(err); ok && se.Code == 404 {
		return "metrics-server is not installed"
	}
	return "metrics-server is not available"
}

// ---- events ----

type eventJSON struct {
	Metadata struct {
		Name              string    `json:"name"`
		Namespace         string    `json:"namespace"`
		CreationTimestamp time.Time `json:"creationTimestamp"`
	} `json:"metadata"`
	Type          string    `json:"type"`
	Reason        string    `json:"reason"`
	Message       string    `json:"message"`
	Count         int       `json:"count"`
	LastTimestamp time.Time `json:"lastTimestamp"`
	EventTime     time.Time `json:"eventTime"`
	Series        *struct {
		Count            int       `json:"count"`
		LastObservedTime time.Time `json:"lastObservedTime"`
	} `json:"series"`
	InvolvedObject struct {
		Kind      string `json:"kind"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	} `json:"involvedObject"`
}

// at is the last time the event happened.
func (e eventJSON) at() time.Time {
	t := e.LastTimestamp
	for _, c := range []time.Time{e.EventTime, e.Metadata.CreationTimestamp} {
		if t.IsZero() {
			t = c
		}
	}
	if e.Series != nil && e.Series.LastObservedTime.After(t) {
		t = e.Series.LastObservedTime
	}
	return t
}

func (e eventJSON) occurrences() int {
	n := e.Count
	if e.Series != nil && e.Series.Count > n {
		n = e.Series.Count
	}
	return max(n, 1)
}

// groupEvents groups the Warning events of the last EventWindow by reason,
// the most frequent first, each with its newest event.
func groupEvents(evs []eventJSON, now time.Time) []EventGroup {
	groups := map[string]*EventGroup{}
	for _, e := range evs {
		if e.Type != "" && e.Type != "Warning" {
			continue
		}
		t := e.at()
		if t.IsZero() || now.Sub(t) > EventWindow {
			continue
		}
		g := groups[e.Reason]
		if g == nil {
			g = &EventGroup{Reason: e.Reason}
			groups[e.Reason] = g
		}
		g.Count++
		g.Occurrences += e.occurrences()
		if t.After(g.Newest) {
			g.Newest = t.UTC()
			g.Message = capText(e.Message)
			g.Object = nil
			if io := e.InvolvedObject; io.Name != "" {
				ns := io.Namespace
				if ns == "" {
					ns = e.Metadata.Namespace
				}
				g.Object = &Object{Kind: io.Kind, Namespace: ns, Name: io.Name}
			}
		}
	}
	out := make([]EventGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Occurrences != out[j].Occurrences {
			return out[i].Occurrences > out[j].Occurrences
		}
		return out[i].Reason < out[j].Reason
	})
	if len(out) > MaxGroups {
		out = out[:MaxGroups]
	}
	return out
}

// warningTimeline counts the Warning events of the last EventWindow by the
// TimelineStep they last happened in, the oldest slot first. An event is
// counted once, however often it repeated (its occurrences are in the groups).
// The second result is, per slot, its top SlotTopN reasons and objects
// (nil for an empty slot), for the chart's tooltip.
func warningTimeline(evs []eventJSON, now time.Time) ([]int, []*SlotTop) {
	out := make([]int, Buckets)
	reasons := make([]map[string]int, Buckets)
	objects := make([]map[string]int, Buckets)
	for _, e := range evs {
		if e.Type != "" && e.Type != "Warning" {
			continue
		}
		t := e.at()
		if t.IsZero() {
			continue
		}
		d := now.Sub(t)
		if d < 0 {
			d = 0
		}
		if d > EventWindow { // the window of groupEvents, so the slots add up to its counts
			continue
		}
		i := Buckets - 1 - min(int(d/TimelineStep), Buckets-1)
		out[i]++
		if reasons[i] == nil {
			reasons[i], objects[i] = map[string]int{}, map[string]int{}
		}
		reasons[i][e.Reason]++
		if io := e.InvolvedObject; io.Name != "" {
			ns := io.Namespace
			if ns == "" {
				ns = e.Metadata.Namespace
			}
			name := io.Name
			if ns != "" {
				name = ns + "/" + name
			}
			objects[i][io.Kind+"/"+name]++
		}
	}
	tops := make([]*SlotTop, Buckets)
	for i := range tops {
		if reasons[i] != nil {
			tops[i] = &SlotTop{Reasons: topCounts(reasons[i], SlotTopN), Objects: topCounts(objects[i], SlotTopN)}
		}
	}
	return out, tops
}

// topCounts is the n most counted names of m, the most first, then by name.
func topCounts(m map[string]int, n int) []NameCount {
	out := make([]NameCount, 0, len(m))
	for k, v := range m {
		out = append(out, NameCount{Name: capText(k), Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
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

// nodeRows is one bounded row per node: the NotReady first, then the cordoned, then by name.
// The usage is a percentage of the node's allocatable, only for a node metrics-server reports.
func nodeRows(nodes []nodeJSON, alloc map[string]kube.Usage, use map[string]kube.Usage, useErr error) []NodeRow {
	rows := make([]NodeRow, 0, len(nodes))
	for _, n := range nodes {
		ready, _ := nodeReady(n)
		row := NodeRow{Name: n.Metadata.Name, Ready: ready, Cordoned: n.Spec.Unschedulable, Version: n.Status.NodeInfo.KubeletVersion, Since: n.Metadata.CreationTimestamp.UTC()}
		for k := range n.Metadata.Labels {
			if role, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok && role != "" {
				row.Roles = append(row.Roles, role)
			}
		}
		sort.Strings(row.Roles)
		if useErr == nil && use != nil {
			u, okU := use[n.Metadata.Name]
			a, okA := alloc[n.Metadata.Name]
			if okU && okA && a.CPU > 0 && a.Mem > 0 {
				cpu, mem := int(u.CPU*100/a.CPU), int(u.Mem*100/a.Mem)
				row.CPU, row.Mem = &cpu, &mem
			}
		}
		rows = append(rows, row)
	}
	rank := func(r NodeRow) int {
		if !r.Ready {
			return 0
		}
		if r.Cordoned {
			return 1
		}
		return 2
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if ri, rj := rank(rows[i]), rank(rows[j]); ri != rj {
			return ri < rj
		}
		return rows[i].Name < rows[j].Name
	})
	if len(rows) > MaxNodeRows {
		rows = rows[:MaxNodeRows]
	}
	return rows
}
