package server

// The k9s write actions beyond D.2 (docs/api.md D.3, ADR 0009): cordon,
// uncordon and drain of a node, rollout history and undo, set image, and
// CronJob trigger, suspend and resume. Every write goes through gate like the
// others; none can carry an assistant proposal.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

const (
	defaultDrainTimeout = 2 * time.Minute
	maxDrainTimeout     = 10 * time.Minute
	// maxImageChanges bounds one set image request.
	maxImageChanges = 100
)

var (
	// drainHeartbeat is the longest silence on a drain stream, so that a proxy
	// does not take the connection for idle. A variable so that a test can shorten it.
	drainHeartbeat = 10 * time.Second
	// drainRecheck is how often a running drain checks that the session behind
	// it is still valid. A variable so that a test can shorten it.
	drainRecheck = 10 * time.Second
)

// actionOps are the POST actions of D.3, each on /api/<verb>/<target>.
var actionOps = []writeOp{
	{action: audit.NodeCordon, verb: "cordon", enabled: writeEnabled, run: (*Server).cordonNode},
	{action: audit.NodeUncordon, verb: "uncordon", enabled: writeEnabled, run: (*Server).uncordonNode},
	// A drain answers for as long as its own timeout; the margin covers the
	// reads and the cordon before it.
	{action: audit.NodeDrain, verb: "drain", enabled: writeEnabled, run: (*Server).drainNode, timeout: maxDrainTimeout + 2*apiTimeout},
	{action: audit.RolloutUndo, verb: "undo", enabled: writeEnabled, run: (*Server).undoRollout},
	{action: audit.SetImage, verb: "image", enabled: writeEnabled, run: (*Server).setImage},
	{action: audit.CronJobTrigger, verb: "trigger", enabled: writeEnabled, run: (*Server).triggerCronJob},
	{action: audit.CronJobSuspend, verb: "suspend", enabled: writeEnabled, run: (*Server).suspendCronJob},
	{action: audit.CronJobResume, verb: "resume", enabled: writeEnabled, run: (*Server).resumeCronJob},
}

// The right-sizing apply is one of them (rightsizing.go).
func init() { actionOps = append(actionOps, opRightSize) }

const targetPattern = "/{group}/{version}/{resource}/{ns}/{name}"

func (s *Server) actionRoutes(mux *http.ServeMux) {
	for _, op := range actionOps {
		mux.Handle("/api/"+op.verb+targetPattern, postOnly(s.write(op)))
	}
	mux.Handle("/api/rollout"+targetPattern, s.api(s.handleRollout))
}

type eventKey struct{}

// auditEvent is the event gate records for the request.
func auditEvent(r *http.Request) *audit.Event {
	if ev, ok := r.Context().Value(eventKey{}).(*audit.Event); ok {
		return ev
	}
	return &audit.Event{}
}

// auditNote adds "key=value" facts to the audit line of the request.
func auditNote(r *http.Request, note string) {
	ev := auditEvent(r)
	ev.Detail = strings.TrimSpace(note + " " + ev.Detail)
}

func requireNode(t target) error {
	if !kube.IsNodes(t.gvr) {
		return badRequest("not_a_node", "this action applies to nodes only")
	}
	return nil
}

func requireCronJob(t target) error {
	if !kube.IsCronJobs(t.gvr) {
		return badRequest("not_a_cronjob", "this action applies to cronjobs only")
	}
	return nil
}

// ---- cordon ----

func (s *Server) cordonNode(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	return s.setUnschedulable(w, r, c, t, true)
}

func (s *Server) uncordonNode(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	return s.setUnschedulable(w, r, c, t, false)
}

func (s *Server) setUnschedulable(w http.ResponseWriter, r *http.Request, c *kube.Client, t target, on bool) error {
	if err := decodeBody(r, &struct{}{}, true); err != nil {
		return err
	}
	if err := requireNode(t); err != nil {
		return err
	}
	// Cordoning a node that runs protected pods is the first step of a drain,
	// so the rule of the drain applies: only k9w:super-admin.
	if s.protect.HiddenIn(requestScope(r).id) != nil {
		if _, err := s.planDrain(r, c, t.name, kube.DrainOptions{}, false); err != nil {
			return err
		}
	}
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	if err := c.SetUnschedulable(ctx, t.name, on); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"unschedulable": on})
	return nil
}

// ---- drain ----

type drainRequest struct {
	DryRun             bool   `json:"dryRun"`
	GracePeriodSeconds *int64 `json:"gracePeriodSeconds"`
	TimeoutSeconds     *int64 `json:"timeoutSeconds"`
	DeleteEmptyDirData bool   `json:"deleteEmptyDirData"`
	IgnoreDaemonSets   *bool  `json:"ignoreDaemonSets"`
	Force              bool   `json:"force"`
}

func (b drainRequest) options() (kube.DrainOptions, time.Duration, error) {
	o := kube.DrainOptions{GracePeriodSeconds: b.GracePeriodSeconds, DeleteEmptyDirData: b.DeleteEmptyDirData, IgnoreDaemonSets: b.IgnoreDaemonSets == nil || *b.IgnoreDaemonSets, Force: b.Force}
	// Grace 0 is a force delete (kill), which a drain does not do.
	if g := b.GracePeriodSeconds; g != nil && (*g < 1 || *g > maxGrace) {
		return o, 0, badRequest("bad_request", fmt.Sprintf("gracePeriodSeconds must be between 1 and %d", maxGrace))
	}
	timeout := defaultDrainTimeout
	if n := b.TimeoutSeconds; n != nil {
		if *n < 1 || *n > int64(maxDrainTimeout/time.Second) {
			return o, 0, badRequest("bad_request", fmt.Sprintf("timeoutSeconds must be between 1 and %d", int64(maxDrainTimeout/time.Second)))
		}
		timeout = time.Duration(*n) * time.Second
	}
	return o, timeout, nil
}

// planDrain reads the pods of the node and applies the protect policy and the
// filters. A caller outside k9w:super-admin may not drain, cordon or uncordon a node
// that runs any pod of a protected namespace or any pod of k9w; the answer does not
// say which. A drain also refuses a node that runs any pod of k9w's namespace when
// that is shared with other software (objects mode): the namespace is read-only,
// and evicting a pod there is a write. Cordoning such a node is allowed.
func (s *Server) planDrain(r *http.Request, c *kube.Client, node string, o kube.DrainOptions, drain bool) ([]kube.PlanPod, error) {
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	pods, err := c.PodsOnNode(ctx, node)
	if err != nil {
		return nil, err
	}
	plan := kube.PlanDrain(pods, o)
	id := requestScope(r).id
	// Every node runs pods of Kubernetes' own namespaces (kube-system): they do
	// not stop a cordon or a drain that leaves them, but outside k9w:super-admin
	// the drain may not evict one, so the plan refuses it (and a drain answers 409).
	for i := range plan {
		if plan[i].Action == kube.PlanEvict && s.protect.SystemOnly(id, plan[i].Namespace) {
			plan[i].Action, plan[i].Reason = kube.PlanRefuse, "only k9w:super-admin may evict pods of "+plan[i].Namespace
		}
	}
	if hidden := s.protect.HiddenIn(id); hidden != nil {
		if slices.ContainsFunc(plan, func(p kube.PlanPod) bool {
			if s.protect.SystemOnly(id, p.Namespace) {
				return false
			}
			evict := drain && p.Action == kube.PlanEvict
			return hidden(p.Namespace, p.Name) || (evict && s.protect.ReadOnlyNamespace(id, p.Namespace))
		}) {
			auditEvent(r).Action = audit.ProtectedNamespaceDenied
			return nil, &refusal{status: http.StatusForbidden, code: "namespace_protected", outcome: audit.Denied,
				msg: "node " + node + " runs pods of a protected namespace: only k9w:super-admin may cordon, uncordon or drain it"}
		}
	}
	return plan, nil
}

// drainBlockers is the refusal for a plan with pods the options do not cover.
func drainBlockers(plan []kube.PlanPod, prefix string) error {
	var why []string
	n := 0
	for _, p := range plan {
		if p.Action != kube.PlanRefuse {
			continue
		}
		if n++; n <= 5 {
			why = append(why, p.Namespace+"/"+p.Name+": "+p.Reason)
		}
	}
	if n == 0 {
		return nil
	}
	if n > len(why) {
		why = append(why, fmt.Sprintf("and %d more", n-len(why)))
	}
	return &refusal{status: http.StatusConflict, code: "drain_blocked", outcome: audit.Failure,
		msg: prefix + strings.Join(why, ". ")}
}

type drainLine struct {
	// Type is "start", "pod", "alive" or "done".
	Type    string              `json:"type"`
	Pods    []kube.PlanPod      `json:"pods,omitempty"`
	Pod     *kube.DrainResult   `json:"pod,omitempty"`
	OK      *bool               `json:"ok,omitempty"`
	Message string              `json:"message,omitempty"`
	Results *[]kube.DrainResult `json:"results,omitempty"`
}

// drainNode cordons the node and evicts its pods. With dryRun it answers the
// plan and changes nothing. Otherwise the answer is a stream of JSON lines
// (application/x-ndjson) that lasts as long as the drain; closing the request
// stops it.
func (s *Server) drainNode(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	var body drainRequest
	if err := decodeBody(r, &body, true); err != nil {
		return err
	}
	if err := requireNode(t); err != nil {
		return err
	}
	o, timeout, err := body.options()
	if err != nil {
		return err
	}
	if body.DryRun {
		auditNote(r, "dryrun")
	}
	read, cancelRead := context.WithTimeout(r.Context(), apiTimeout)
	node, err := c.GetObject(read, t.gvr, "", t.name)
	cancelRead()
	if err != nil {
		return err
	}
	plan, err := s.planDrain(r, c, t.name, o, true)
	if err != nil {
		return err
	}
	if body.DryRun {
		spec, _ := node["spec"].(map[string]any)
		writeJSON(w, http.StatusOK, map[string]any{"pods": plan, "unschedulable": spec["unschedulable"] == true})
		return nil
	}
	// A drain that would be refused changes nothing, not even the cordon.
	if err := drainBlockers(plan, "nothing was changed. "); err != nil {
		auditNote(r, podList(r, "blocked=", refused(plan)))
		return err
	}
	// One drain of a node at a time (per replica).
	key := requestScope(r).info.ID + "/" + t.name
	if _, running := s.drains.LoadOrStore(key, true); running {
		return &refusal{status: http.StatusConflict, code: "drain_running", outcome: audit.Failure,
			msg: "node " + t.name + " is already being drained: wait for that drain to end"}
	}
	defer s.drains.Delete(key)
	cordon, cancelCordon := s.mutationContext(r)
	err = c.SetUnschedulable(cordon, t.name, true)
	cancelCordon()
	if err != nil {
		return err
	}
	// Pods may have been scheduled before the cordon took effect: look again.
	plan, err = s.planDrain(r, c, t.name, o, true)
	if err != nil {
		var rf *refusal
		if errors.As(err, &rf) {
			rf.msg += "; the node stays cordoned"
		}
		return err
	}
	if err := drainBlockers(plan, "the node is cordoned and no pod was evicted. "); err != nil {
		auditNote(r, podList(r, "blocked=", refused(plan)))
		return err
	}
	o.Poll, o.Retry = s.drainPoll, s.drainRetry
	return s.streamDrain(w, r, c, t, plan, o, timeout)
}

var (
	errSessionEnded = errors.New("the session ended")
	errUncordoned   = errors.New("the node was uncordoned by someone else")
)

// maxDetail is the longest audit detail that is written (a longer one is
// replaced as a whole).
const maxDetail = 160

func refused(plan []kube.PlanPod) (out []string) {
	for _, p := range plan {
		if p.Action == kube.PlanRefuse {
			out = append(out, p.Namespace+"/"+p.Name)
		}
	}
	return out
}

// podList names the pods for an audit detail, as many as fit.
func podList(r *http.Request, prefix string, pods []string) string {
	return fitPods(prefix, pods, noteRoom(r))
}

// noteRoom is how long a note of auditNote may be.
func noteRoom(r *http.Request) int { return maxDetail - len(auditEvent(r).Detail) - 1 }

// fitPods is prefix and the pod names, cut to max bytes with a count of those
// left out; empty when not even one name fits.
func fitPods(prefix string, pods []string, max int) string {
	for n := len(pods); n > 0; n-- {
		out := prefix + strings.Join(pods[:n], ",")
		if more := len(pods) - n; more > 0 {
			out += fmt.Sprintf(" more=%d", more)
		}
		if len(out) <= max {
			return out
		}
	}
	return ""
}

func (s *Server) streamDrain(w http.ResponseWriter, r *http.Request, c *kube.Client, t target, plan []kube.PlanPod, o kube.DrainOptions, timeout time.Duration) error {
	node := t.name
	// A line before the first eviction: a drain cut by a crash is still on
	// record, with who ran it.
	start := *auditEvent(r)
	// The notes of the request so far (its cluster) follow, as on the last line.
	start.Time, start.Outcome, start.Detail = time.Time{}, audit.Unknown, strings.TrimSpace(fmt.Sprintf("start pods=%d", len(plan))+" "+start.Detail)
	s.record(start)
	rc := http.NewResponseController(w)
	// The server's write timeout is for ordinary answers.
	_ = rc.SetWriteDeadline(time.Now().Add(timeout + 2*apiTimeout))
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	last := time.Now()
	send := func(l drainLine) {
		// A client that is gone fails here; the request context then ends the drain.
		if json.NewEncoder(w).Encode(l) == nil {
			_ = rc.Flush()
		}
		last = time.Now()
	}
	send(drainLine{Type: "start", Pods: plan})

	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	defer context.AfterFunc(s.stopping, cancel)()
	// The session behind a long drain is checked as that of a socket is.
	check := r.WithContext(context.WithValue(r.Context(), identityKey{}, requestScope(r).id.Key()))
	checked := time.Now()
	var ended error
	uncordoned := false
	// cordoned reads the node again; a read that fails changes nothing.
	cordoned := func(ctx context.Context) bool {
		read, cancel := context.WithTimeout(ctx, apiTimeout)
		defer cancel()
		obj, err := c.GetObject(read, t.gvr, "", node)
		if err != nil {
			return true
		}
		spec, _ := obj["spec"].(map[string]any)
		return spec["unschedulable"] == true
	}
	tick := func() error {
		// Someone who uncordons the node wants pods on it: stop evicting.
		if !cordoned(ctx) && ctx.Err() == nil {
			uncordoned, ended = true, errUncordoned
			return ended
		}
		if s.recheck != nil && time.Since(checked) >= drainRecheck {
			checked = time.Now()
			if err := s.recheck(check); err != nil {
				ended = errSessionEnded
				return ended
			}
		}
		if time.Since(last) >= drainHeartbeat {
			send(drainLine{Type: "alive"})
		}
		return nil
	}
	results := c.Drain(ctx, node, plan, o, func(p kube.DrainResult) { send(drainLine{Type: "pod", Pod: &p}) }, tick)

	count := map[string]int{}
	for _, p := range results {
		count[p.Status]++
	}
	skipped := len(plan) - len(results)
	evicted := count[kube.DrainEvicted]
	ok := evicted == len(results)
	// The request may be over; what the node looks like now is read anyway.
	if !uncordoned {
		uncordoned = !cordoned(context.WithoutCancel(r.Context()))
	}
	state := "the node stays cordoned"
	if uncordoned {
		state = "the node is no longer cordoned"
	}
	msg := fmt.Sprintf("drained: %d pods evicted, %d left in place", evicted, skipped)
	if uncordoned {
		msg += "; " + state
	}
	reason := ""
	if !ok {
		why := "some pods could not be evicted"
		switch {
		case errors.Is(ended, errUncordoned):
			why, reason = ended.Error(), "uncordoned"
		case ended != nil:
			why, reason = ended.Error(), "session_end"
		case s.stopping.Err() != nil:
			why, reason = "the server is shutting down", "shutdown"
		case r.Context().Err() != nil:
			why, reason = "cancelled", "cancelled"
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			why, reason = "timed out after "+timeout.String(), "timeout"
		}
		msg = fmt.Sprintf("drain incomplete (%s): %d of %d pods evicted; %s", why, evicted, len(results), state)
	}
	send(drainLine{Type: "done", OK: &ok, Message: msg, Results: &results})
	note := fmt.Sprintf("evicted=%d of=%d skipped=%d", evicted, len(results), skipped)
	if reason != "" {
		note += " reason=" + reason
	}
	var left []string
	for _, p := range results {
		if p.Status != kube.DrainEvicted {
			left = append(left, p.Namespace+"/"+p.Name)
		}
	}
	if len(left) > 0 {
		note += fitPods(" left=", left, noteRoom(r)-len(note))
	}
	auditNote(r, note)
	if ok {
		return nil
	}
	outcome := audit.Failure
	if count[kube.DrainUnknown] > 0 {
		outcome = audit.Unknown
	}
	return &refusal{status: http.StatusOK, code: "drain_incomplete", msg: msg, outcome: outcome, answered: true}
}

// ---- rollout history and undo ----

type rolloutAnswer struct {
	Revisions []kube.Revision `json:"revisions"`
}

// handleRollout answers GET /api/rollout/<target>: the revisions of a
// workload, newest first, read with the caller's identity.
func (s *Server) handleRollout(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	gvr, ns, name, perr := pathTarget(r.PathValue("group"), r.PathValue("version"), r.PathValue("resource"), r.PathValue("ns"), r.PathValue("name"))
	switch {
	case perr != nil:
		writeError(w, http.StatusBadRequest, "bad_request", perr.Error())
		return
	case !kube.Rollable(gvr):
		writeError(w, http.StatusBadRequest, "not_rollable", notRollable)
		return
	case ns == "":
		writeError(w, http.StatusBadRequest, "bad_request", "this resource is namespaced; give a namespace")
		return
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	h, err := c.RolloutHistory(r.Context(), gvr, ns, name)
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	out := h.Revisions
	if out == nil {
		out = []kube.Revision{}
	}
	writeJSON(w, http.StatusOK, rolloutAnswer{Revisions: out})
}

const notRollable = "only deployments, statefulsets and daemonsets keep a rollout history"

func (s *Server) undoRollout(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	var body struct {
		// Revision to restore; 0 or absent: the previous one.
		Revision int64 `json:"revision"`
	}
	if err := decodeBody(r, &body, true); err != nil {
		return err
	}
	if !kube.Rollable(t.gvr) {
		return badRequest("not_rollable", notRollable)
	}
	if body.Revision < 0 {
		return badRequest("bad_request", "revision must be a positive number")
	}
	h, err := c.RolloutHistory(r.Context(), t.gvr, t.ns, t.name)
	if err != nil {
		return err
	}
	to, contentType, patch, err := h.Undo(body.Revision)
	if err != nil {
		code, status := "", http.StatusConflict
		switch {
		case errors.Is(err, kube.ErrPaused):
			code = "paused"
		case errors.Is(err, kube.ErrNoPrevious):
			code = "no_revision"
		case errors.Is(err, kube.ErrNoRevision):
			code, status = "no_revision", http.StatusNotFound
		default: // kube.ErrSameTemplate
			code = "no_change"
		}
		return &refusal{status: status, code: code, msg: err.Error(), outcome: audit.Failure}
	}
	auditNote(r, fmt.Sprintf("revision=%d", to))
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	if err := c.PatchWorkload(ctx, t.gvr, t.ns, t.name, contentType, patch); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"revision": to})
	return nil
}

// ---- set image ----

func (s *Server) setImage(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	var body struct {
		Containers []kube.ImageChange `json:"containers"`
	}
	if err := decodeBody(r, &body, false); err != nil {
		return err
	}
	path, ok := kube.PodSpecPath(t.gvr)
	if !ok {
		return badRequest("not_supported", "images can be changed on pods, deployments, statefulsets, daemonsets, replicasets and cronjobs")
	}
	if n := len(body.Containers); n == 0 || n > maxImageChanges {
		return badRequest("bad_request", fmt.Sprintf("give 1 to %d containers", maxImageChanges))
	}
	seen := map[string]bool{}
	for _, ch := range body.Containers {
		switch {
		case ch.Name == "" || !kube.ValidContainerName(ch.Name):
			return badRequest("bad_request", "invalid container name")
		case seen[ch.Name]:
			return badRequest("bad_request", "container "+ch.Name+" is named twice")
		case !kube.ValidImage(ch.Image):
			return badRequest("bad_image", "the image of "+ch.Name+" must be 1 to 512 characters without spaces")
		}
		seen[ch.Name] = true
	}
	obj, err := c.GetObject(r.Context(), t.gvr, t.ns, t.name)
	if err != nil {
		return err
	}
	patch, err := kube.ImagePatch(obj, path, body.Containers)
	if err != nil {
		return badRequest("unknown_container", err.Error())
	}
	auditNote(r, fmt.Sprintf("containers=%d", len(body.Containers)))
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	if err := c.SetImages(ctx, t.gvr, t.ns, t.name, patch); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"containers": len(body.Containers)})
	return nil
}

// ---- CronJobs ----

func (s *Server) triggerCronJob(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	if err := decodeBody(r, &struct{}{}, true); err != nil {
		return err
	}
	if err := requireCronJob(t); err != nil {
		return err
	}
	cronJob, err := c.GetObject(r.Context(), t.gvr, t.ns, t.name)
	if err != nil {
		return err
	}
	// The Job is a write of its own kind in the CronJob's namespace.
	if msg := s.protect.Target(requestScope(r).id, kube.GVR{Group: "batch", Version: "v1", Resource: "jobs"}, t.ns, "", true); msg != "" {
		auditEvent(r).Action = audit.ProtectedNamespaceDenied
		return &refusal{status: http.StatusForbidden, code: "namespace_protected", msg: msg, outcome: audit.Denied}
	}
	name := kube.ManualJobName(t.name)
	job, err := kube.ManualJob(cronJob, name)
	if err != nil {
		return &refusal{status: http.StatusConflict, code: "no_template", msg: err.Error(), outcome: audit.Failure}
	}
	auditNote(r, "job="+name)
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	if err := c.CreateJob(ctx, t.ns, job); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": name})
	return nil
}

func (s *Server) suspendCronJob(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	return s.setSuspend(w, r, c, t, true)
}

func (s *Server) resumeCronJob(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	return s.setSuspend(w, r, c, t, false)
}

func (s *Server) setSuspend(w http.ResponseWriter, r *http.Request, c *kube.Client, t target, on bool) error {
	if err := decodeBody(r, &struct{}{}, true); err != nil {
		return err
	}
	if err := requireCronJob(t); err != nil {
		return err
	}
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	if err := c.SetSuspend(ctx, t.gvr, t.ns, t.name, on); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"suspend": on})
	return nil
}
