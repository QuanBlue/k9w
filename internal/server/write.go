package server

// Write actions (docs/api.md D.2): apply, delete, scale, restart, and the
// Secret reveal read; the node, rollout, image and CronJob actions are in
// actions.go (D.3). Gates, in order: method and CSRF (middleware), feature
// flag, step-up outside dev mode, then Kubernetes RBAC via impersonation.
// Every attempt writes one audit line; YAML and Secret values never reach a
// log.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

// target is the object a write acts on, scope resolved from discovery.
type target struct {
	gvr      kube.GVR
	ns, name string
	// res is the discovery entry.
	res kube.APIResource
}

func (t target) isSecret() bool { return t.gvr.Group == "" && t.gvr.Resource == "secrets" }

// refusal is an error answered with its own status and code.
type refusal struct {
	status  int
	code    string
	msg     string
	outcome audit.Outcome
	// answered is set when the handler already wrote the response: the refusal
	// only decides the audit line.
	answered bool
}

func (e *refusal) Error() string { return e.code + ": " + e.msg }

func badRequest(code, msg string) error {
	return &refusal{status: http.StatusBadRequest, code: code, msg: msg, outcome: audit.Failure}
}

type writeOp struct {
	action audit.Action
	// verb names the action on a feature_denied line: "<gvr>/<verb>".
	verb    string
	enabled func(config.Features) bool
	run     func(s *Server, w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error
	// proposal is true when an assistant proposal can name this action.
	proposal bool
	// timeout bounds the whole request; zero means apiTimeout.
	timeout time.Duration
}

func writeEnabled(f config.Features) bool  { return !f.ReadOnly }
func revealEnabled(f config.Features) bool { return f.SecretReveal }

var (
	opApply   = writeOp{action: audit.ObjectApply, verb: "apply", enabled: writeEnabled, run: (*Server).applyObject, proposal: true}
	opDelete  = writeOp{action: audit.ObjectDelete, verb: "delete", enabled: writeEnabled, run: (*Server).deleteObject, proposal: true}
	opScale   = writeOp{action: audit.ObjectScale, verb: "scale", enabled: writeEnabled, run: (*Server).scaleObject, proposal: true}
	opRestart = writeOp{action: audit.ObjectRestart, verb: "restart", enabled: writeEnabled, run: (*Server).restartObject, proposal: true}
	opReveal  = writeOp{action: audit.SecretReveal, verb: "reveal", enabled: revealEnabled, run: (*Server).revealSecret}
)

// objectRoutes dispatches /api/object/... by method.
func (s *Server) objectRoutes() http.Handler {
	get, apply, del := s.api(s.handleObject), s.write(opApply), s.write(opDelete)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			if r.URL.Query().Has("reveal") {
				s.write(opReveal).ServeHTTP(w, r)
				return
			}
			get.ServeHTTP(w, r)
		case http.MethodPut:
			apply.ServeHTTP(w, r)
		case http.MethodDelete:
			del.ServeHTTP(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		}
	})
}

func postOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// fitDetail drops the longest facts of a detail that is too long, since the log
// would replace all of it. What pairs and places the line stays.
func fitDetail(d string) string {
	for len(d) > maxDetail {
		words := strings.Fields(d)
		drop := -1
		for i, w := range words {
			key, _, _ := strings.Cut(w, "=")
			if key != "op" && key != "action" && key != "cluster" && (drop < 0 || len(w) > len(words[drop])) {
				drop = i
			}
		}
		if drop < 0 {
			break
		}
		d = strings.Join(append(words[:drop], words[drop+1:]...), " ")
	}
	return d
}

func (s *Server) record(ev audit.Event) {
	if s.audit != nil {
		ev.Detail = fitDetail(ev.Detail)
		s.audit.Record(ev)
	}
}

func (s *Server) sourceIP(r *http.Request) netip.Addr {
	ip, err := netip.ParseAddr(s.clientIP(r))
	if err != nil {
		return netip.Addr{}
	}
	return ip.Unmap()
}

// attempt is one gated action: what is audited, which feature enables it, and
// what runs once every gate has passed.
type attempt struct {
	// ev has the action, resource, namespace and name that are known from the path.
	ev   audit.Event
	perr error // the path is invalid
	// verb names the action on a feature_denied line: "<resource>/<verb>".
	verb    string
	enabled func(config.Features) bool
	// disabledMsg is the 403 text when the feature is off.
	disabledMsg string
	// proposal is true when the action may carry the header X-K9w-AI-Proposal
	// (apply, delete, scale, restart, Helm rollback). On others it is a 400.
	proposal bool
	// timeout bounds the whole request; zero means apiTimeout.
	timeout time.Duration
	// run does the work with the user's client. It may refine ev (the
	// namespace of a scoped resource) and answers on w; an error is answered
	// and audited by gate.
	run func(r *http.Request, c *kube.Client, ev *audit.Event) error
	// overrideID, when non-nil, supplies an already-authenticated identity (e.g.
	// Telegram OTP flow, ADR 0021) instead of reading the HTTP session cookie.
	// Cluster access is still resolved through s.resolve.
	overrideID *kube.Identity
	// extraGate, when non-nil, replaces the HTTP step-up check and runs right
	// after features are checked and before Kubernetes RBAC.
	extraGate func(r *http.Request) error
}

// write runs the gates of op, then op itself, and audits the attempt.
func (s *Server) write(op writeOp) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gvr, ns, name, perr := pathTarget(r.PathValue("group"), r.PathValue("version"), r.PathValue("resource"), r.PathValue("ns"), r.PathValue("name"))
		a := attempt{ev: audit.Event{Action: op.action}, perr: perr, verb: op.verb, enabled: op.enabled, disabledMsg: "editing is disabled on this server (read-only)", proposal: op.proposal, timeout: op.timeout}
		if op.action == audit.SecretReveal {
			a.disabledMsg = "revealing Secrets is disabled on this server"
		}
		if perr == nil {
			a.ev.Resource, a.ev.Namespace, a.ev.Name = gvr.String(), ns, name
		}
		a.run = func(r *http.Request, c *kube.Client, ev *audit.Event) error {
			t, err := resolveTarget(r.Context(), c, gvr, ns, name)
			if err != nil {
				return err
			}
			ev.Namespace = t.ns
			return op.run(s, w, r.WithContext(context.WithValue(r.Context(), eventKey{}, ev)), c, t)
		}
		s.gate(w, r, a)
	})
}

// gate runs the gates in order: authentication (and the cluster the request is
// for, from the account's access table), the path, protected namespaces and
// RBAC objects, the feature flag, the step-up outside dev mode, the assistant
// proposal the request names (checked by the handler, before it writes), then
// the action with the user's client (Kubernetes RBAC decides there). Every
// attempt writes one audit line. The Origin and CSRF checks ran before, in the
// middleware.
func (s *Server) gate(w http.ResponseWriter, r *http.Request, a attempt) {
	w.Header().Set("Cache-Control", "no-store")
	ev := a.ev
	ev.SourceIP = s.sourceIP(r)
	finish := func(outcome audit.Outcome) {
		ev.Outcome = outcome
		s.record(ev)
	}
	var id kube.Identity
	if a.overrideID != nil {
		id = *a.overrideID
		ev.User = id.Username
		if id.Cluster == clusters.DefaultID {
			id.Cluster = ""
		}
		res, err := s.resolve(id)
		if err != nil {
			if err == errClusterChecking {
				w.Header().Set("Retry-After", "5")
			}
			finish(audit.Denied)
			writeAuthError(w, err)
			return
		}
		id = res.Identity
		r = r.WithContext(context.WithValue(r.Context(), scopeKey{}, scope{factory: res.Factory, info: res.Info, id: id, grant: res.Grant}))
	} else {
		var err error
		id, err = s.auth.Identify(r)
		if err != nil {
			finish(audit.Denied)
			writeAuthError(w, err)
			return
		}
		ev.User = id.Username
		var ok bool
		r, id, ok = s.scoped(w, r, id)
		if !ok {
			// The 404 is written; no write was attempted.
			finish(audit.Denied)
			return
		}
	}
	ev.Detail = clusterDetail(ev.Detail, id.Cluster)
	ev.Verb = a.verb
	if a.perr != nil {
		finish(audit.Failure)
		writeError(w, http.StatusBadRequest, "bad_request", a.perr.Error())
		return
	}
	// Protected namespaces and RBAC objects come first: they answer the same
	// to a request that would also be refused for another reason.
	// A target the check cannot read is refused, never let through unchecked.
	if s.protect.Applies(id) {
		gvr, perr := kube.ParseGVR(ev.Resource)
		if perr != nil {
			finish(audit.Failure)
			writeError(w, http.StatusBadRequest, "bad_request", "invalid resource")
			return
		}
		write := ev.Action != audit.SecretReveal && ev.Action != audit.HelmValues
		if msg, notFound := s.protect.Refusal(id, gvr, ev.Namespace, ev.Name, write); msg != "" {
			ev.Action = audit.ProtectedNamespaceDenied
			finish(audit.Denied)
			if notFound {
				writeError(w, http.StatusNotFound, "not_found", msg)
				return
			}
			writeError(w, http.StatusForbidden, "namespace_protected", msg)
			return
		}
	}
	if !a.enabled(s.featuresFor(id.Cluster)) {
		ev.Action, ev.Resource = audit.FeatureDenied, ev.Resource+"/"+a.verb
		finish(audit.Denied)
		writeError(w, http.StatusForbidden, "feature_disabled", a.disabledMsg)
		return
	}
	if a.extraGate != nil {
		if err := a.extraGate(r); err != nil {
			var rf *refusal
			errors.As(err, &rf)
			finish(rf.outcome)
			writeError(w, rf.status, rf.code, rf.msg)
			return
		}
	} else if !s.cfg.Dev {
		if _, ok := s.auth.StepUp(r); !ok {
			finish(audit.Denied)
			writeError(w, http.StatusUnauthorized, "stepup_required", "verify your second factor to continue")
			return
		}
	}
	// A request that names an assistant proposal is checked against it by the
	// handler, after its own validation and before it writes (claimProposal).
	ps, err := s.proposalFromRequest(r, a, id)
	if err != nil {
		var rf *refusal
		errors.As(err, &rf)
		finish(rf.outcome)
		writeError(w, rf.status, rf.code, rf.msg)
		return
	}
	limit := s.apiTimeout()
	if a.timeout > 0 {
		limit = a.timeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	defer cancel()
	if ps != nil {
		ev.Detail = clusterDetail(proposalDetail(ps.proposal), id.Cluster)
		ctx = context.WithValue(ctx, proposalKey{}, ps)
		// A panic after the proposal was taken must not leave it unanswered.
		defer ps.report("failed", "internal error")
	}
	r = r.WithContext(ctx)
	c, err := requestScope(r).factory.For(id)
	if err != nil {
		s.log.Warn("no client for identity", "err", err)
		finish(audit.Denied)
		writeError(w, http.StatusForbidden, "forbidden", "no Kubernetes client for this user")
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), writeStartKey{}, s.writeStart(&ev)))
	if err = a.run(r, c, &ev); err == nil {
		ps.report("done", "")
		finish(audit.Success)
		s.noteWrite(id.Cluster, c, ev)
		return
	}
	var rf *refusal
	switch {
	case errors.As(err, &rf):
		ev.Outcome = rf.outcome
		if rf.code == "apply_conflict" {
			// Nothing was written: the proposal stays open for a forced retry.
			ps.report("conflict", rf.msg)
		} else {
			ps.report("failed", rf.msg)
		}
		if !rf.answered {
			writeError(w, rf.status, rf.code, rf.msg)
		}
	case errors.Is(err, kube.ErrOutcomeUnknown):
		ev.Outcome = audit.Unknown
		s.log.Warn("write outcome unknown", "err", err)
		ps.report("failed", "outcome unknown: the change may or may not have been applied")
		writeError(w, http.StatusGatewayTimeout, "outcome_unknown",
			"no clear answer from the Kubernetes API server; the change may or may not have been applied, check the object before retrying")
	default:
		ev.Outcome = audit.Failure
		if se, ok := kube.AsStatus(err); ok && (se.Code == http.StatusForbidden || se.Code == http.StatusUnauthorized) {
			ev.Outcome = audit.Denied
		}
		ps.report("failed", clientMessage(err))
		s.kubeError(w, r, err)
	}
	s.record(ev)
}

// mutationContext is the context of a call that changes the cluster. A client
// that disconnects, or a shutdown, must not abandon a write on its way: the
// audit line has to carry the API server's answer. apiTimeout still bounds it.
// It writes the write_start line of the request first, so call it only when
// nothing but the call is left to do.
func (s *Server) mutationContext(r *http.Request) (context.Context, context.CancelFunc) {
	if start, ok := r.Context().Value(writeStartKey{}).(func()); ok {
		start()
	}
	return context.WithTimeout(context.WithoutCancel(r.Context()), s.apiTimeout())
}

type writeStartKey struct{}

// writeStart returns what records that the write of ev is about to be sent: a
// process that dies before the answer leaves that line without the one of the
// action. Both have the same op. It does so once, however many calls the write
// takes.
func (s *Server) writeStart(ev *audit.Event) func() {
	started := false
	return func() {
		if started {
			return
		}
		started = true
		var id [6]byte
		_, _ = rand.Read(id[:])
		op := "op=" + hex.EncodeToString(id[:])
		start := *ev
		start.Action, start.Outcome = audit.WriteStart, audit.Started
		start.Detail = strings.TrimSpace(op + " action=" + ev.Action.String() + " " + ev.Detail)
		ev.Detail = strings.TrimSpace(op + " " + ev.Detail)
		s.record(start)
	}
}

// auditCSRFDenied records a write refused by the CSRF check. The target is
// parsed from the raw path on a best-effort basis.
func (s *Server) auditCSRFDenied(r *http.Request) {
	action, rest, ok := writeAction(r.Method, r.URL.Path)
	if !ok {
		return
	}
	ev := audit.Event{Action: action, SourceIP: s.sourceIP(r), Outcome: audit.Denied}
	if id, err := s.auth.Identify(r); err == nil {
		ev.User = id.Username
	}
	p := strings.Split(rest, "/")
	switch {
	case isSecurityCheckAction(action):
		cluster, err := clusterSelector(r)
		if action == audit.SecuritySwitch {
			cluster = rest
		}
		if err == nil && (cluster == "" || kube.ValidNamespace(cluster)) {
			ev.Cluster = securityClusterID(cluster)
			ev.Name = ev.Cluster
			ev.Detail = clusterDetail("", ev.Cluster)
		}
		ev.Resource = "security"
	case len(p) == 5:
		if gvr, ns, name, err := pathTarget(p[0], p[1], p[2], p[3], p[4]); err == nil {
			ev.Resource, ev.Namespace, ev.Name = gvr.String(), ns, name
		}
	case len(p) == 2 && (action == audit.HelmRollback || action == audit.HelmUninstall):
		if err := helmTargetErr(p[0], p[1]); err == nil {
			ev.Resource, ev.Namespace, ev.Name = kube.HelmGVR.String(), p[0], p[1]
		}
	case len(p) == 2 && action == audit.PodConnect:
		if p[0] != "" && kube.ValidNamespace(p[0]) && p[1] != "" && kube.ValidName(p[1]) {
			ev.Resource, ev.Namespace, ev.Name = "v1/pods", p[0], p[1]
		}
	}
	s.record(ev)
}

func isSecurityCheckAction(action audit.Action) bool {
	return action == audit.SecurityScan || action == audit.SecurityAccept || action == audit.SecurityUnaccept || action == audit.SecuritySwitch
}

// writeAction maps a state-changing request to its audit action.
func writeAction(method, path string) (audit.Action, string, bool) {
	if method == http.MethodPost && path == "/api/security/scan" {
		return audit.SecurityScan, "", true
	}
	if strings.HasPrefix(path, "/api/security/accepted/") {
		switch method {
		case http.MethodPut:
			return audit.SecurityAccept, "", true
		case http.MethodDelete:
			return audit.SecurityUnaccept, "", true
		}
	}
	if method == http.MethodPut {
		if p, ok := strings.CutPrefix(path, "/api/admin/clusters/"); ok {
			if cluster, ok := strings.CutSuffix(p, "/security"); ok {
				return audit.SecuritySwitch, cluster, true
			}
		}
	}
	if rest, ok := strings.CutPrefix(path, "/api/object/"); ok {
		switch method {
		case http.MethodPut:
			return audit.ObjectApply, rest, true
		case http.MethodDelete:
			return audit.ObjectDelete, rest, true
		}
	}
	if rest, ok := strings.CutPrefix(path, "/api/scale/"); ok && method == http.MethodPost {
		return audit.ObjectScale, rest, true
	}
	if rest, ok := strings.CutPrefix(path, "/api/restart/"); ok && method == http.MethodPost {
		return audit.ObjectRestart, rest, true
	}
	if rest, ok := strings.CutPrefix(path, "/api/restore/"); ok && method == http.MethodPost {
		return audit.ObjectRestore, rest, true
	}
	if rest, ok := strings.CutPrefix(path, "/api/connect/"); ok && method == http.MethodPost {
		return audit.PodConnect, rest, true
	}
	if method == http.MethodPost {
		for _, op := range actionOps {
			if rest, ok := strings.CutPrefix(path, "/api/"+op.verb+"/"); ok {
				return op.action, rest, true
			}
		}
	}
	if path == "/api/portforward" && method == http.MethodPost ||
		strings.HasPrefix(path, "/api/portforward/") && method == http.MethodDelete {
		return audit.PortForward, "", true
	}
	if rest, ok := strings.CutPrefix(path, "/api/helm/"); ok {
		switch {
		case method == http.MethodPost && strings.HasSuffix(rest, "/rollback"):
			return audit.HelmRollback, strings.TrimSuffix(rest, "/rollback"), true
		case method == http.MethodDelete:
			return audit.HelmUninstall, rest, true
		}
	}
	return audit.Action{}, "", false
}

// pathTarget checks the path segments without asking the cluster.
func pathTarget(group, version, resource, ns, name string) (kube.GVR, string, string, error) {
	gvr, err := kube.ParseGVR(group + "/" + version + "/" + resource)
	if err != nil {
		return kube.GVR{}, "", "", errors.New("invalid group, version or resource")
	}
	if ns == "_" {
		ns = ""
	}
	if ns != "" && !kube.ValidNamespace(ns) {
		return kube.GVR{}, "", "", errors.New("invalid namespace")
	}
	if !kube.ValidName(name) {
		return kube.GVR{}, "", "", errors.New("invalid name")
	}
	return gvr, ns, name, nil
}

// resolveTarget applies the scope from discovery, as objectTarget does.
func resolveTarget(ctx context.Context, c *kube.Client, gvr kube.GVR, ns, name string) (target, error) {
	res, found, err := c.Lookup(ctx, gvr)
	if err != nil {
		return target{}, err
	}
	if !found {
		return target{}, &refusal{status: http.StatusNotFound, code: "not_found", msg: unknownResource, outcome: audit.Failure}
	}
	t := target{gvr: gvr, ns: ns, name: name, res: res}
	if !res.Namespaced {
		t.ns = ""
	} else if ns == "" {
		return target{}, badRequest("bad_request", "this resource is namespaced; give a namespace")
	}
	return t, nil
}

// decodeBody reads a JSON body into v. An empty body is accepted when
// optional; a non-empty one needs Content-Type application/json.
func decodeBody(r *http.Request, v any, optional bool) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return &refusal{status: http.StatusRequestEntityTooLarge, code: "body_too_large", msg: "request body too large", outcome: audit.Failure}
		}
		return badRequest("bad_request", "cannot read the request body")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		if optional {
			return nil
		}
		return badRequest("bad_request", "a JSON body is required")
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return &refusal{status: http.StatusUnsupportedMediaType, code: "unsupported_media_type", msg: "Content-Type must be application/json", outcome: audit.Failure}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.More() {
		return badRequest("bad_request", "invalid JSON body")
	}
	return nil
}

func boolParam(r *http.Request, name string) (bool, error) {
	switch r.URL.Query().Get(name) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, badRequest("bad_request", name+" must be true or false")
}

func formatParam(r *http.Request) (string, error) {
	f := r.URL.Query().Get("format")
	if f != "" && f != "json" && f != "yaml" {
		return "", badRequest("bad_request", "format must be json or yaml")
	}
	return f, nil
}

// writeObject answers with obj as in B.3.
func (s *Server) writeObject(w http.ResponseWriter, format string, obj kube.Object, masked bool) error {
	if format == "yaml" {
		y, err := toYAML(obj)
		if err != nil {
			s.log.Error("yaml encoding failed", "err", err)
			return &refusal{status: http.StatusInternalServerError, code: "internal", msg: "cannot render YAML", outcome: audit.Failure}
		}
		writeJSON(w, http.StatusOK, map[string]any{"yaml": y, "masked": masked})
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": obj, "masked": masked})
	return nil
}

// A document separator after the first line: more than one object.
var reDocSep = regexp.MustCompile(`(?m)^---\s*$`)

// maxApplyBytes bounds the YAML of one edit (etcd stores objects up to ~1.5 MiB;
// the request body limit is 1 MiB).
const maxApplyBytes = maxBodyBytes

func (s *Server) applyObject(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	format, err := formatParam(r)
	if err != nil {
		return err
	}
	force, err := boolParam(r, "force")
	if err != nil {
		return err
	}
	var body struct {
		YAML string `json:"yaml"`
	}
	if err := decodeBody(r, &body, false); err != nil {
		return err
	}
	src := strings.TrimPrefix(strings.TrimSpace(body.YAML), "---")
	switch {
	case strings.TrimSpace(src) == "":
		return badRequest("bad_request", "the YAML is empty")
	case len(body.YAML) > maxApplyBytes:
		return &refusal{status: http.StatusRequestEntityTooLarge, code: "body_too_large", msg: "the YAML is too large", outcome: audit.Failure}
	case reDocSep.MatchString(src):
		return badRequest("bad_request", "the YAML holds more than one document; edit one object at a time")
	}
	j, err := yaml.YAMLToJSON([]byte(src))
	if err != nil {
		// The parser's message may quote the input; it goes to the user only.
		return badRequest("bad_request", "invalid YAML: "+strings.TrimPrefix(err.Error(), "error converting YAML to JSON: "))
	}
	var obj kube.Object
	dec := json.NewDecoder(bytes.NewReader(j))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return badRequest("bad_request", "the YAML must be one object (a mapping)")
	}
	if err := matchTarget(obj, t); err != nil {
		return err
	}
	if t.isSecret() && kube.HasMaskedValue(obj) {
		return badRequest("masked_values", "the YAML holds masked values (********); reveal the Secret and edit the real values")
	}
	// Two ways to write. The editor replaces the object (editObject, edit.go);
	// an assistant proposal, which the gate put into the context, stays a
	// server-side apply.
	if ps, _ := r.Context().Value(proposalKey{}).(*proposalState); ps == nil {
		if force {
			return badRequest("bad_request", "force applies only to assistant proposals; an edit is refused when the object changed")
		}
		return s.editObject(w, r, c, t, format, obj)
	}
	meta := obj["metadata"].(map[string]any)
	// Server-side apply refuses managedFields; resourceVersion would turn
	// every status update in between into a conflict. Field ownership
	// still catches changes made by others.
	submitted := meta["generation"]
	submittedRV := meta["resourceVersion"]
	delete(meta, "managedFields")
	delete(meta, "resourceVersion")
	payload, err := jsonMarshal(obj)
	if err != nil {
		return badRequest("bad_request", "cannot encode the object")
	}
	if err := claimProposal(r, ai.Executed{Kind: ai.ActionApply, GVR: t.gvr.String(), Namespace: t.ns, Name: t.name, Force: force}); err != nil {
		return err
	}
	// The proposal is claimed first so that a stale refusal ends it as failed
	// (the gate reports the refusal's message), through the one path every
	// refusal takes. Nothing has been written yet.
	if err := checkProposalFresh(r, c, t, submitted, submittedRV); err != nil {
		return err
	}
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	res, err := c.Apply(ctx, t.gvr, t.ns, t.name, payload, force)
	if err != nil {
		if kube.IsFieldConflict(err) {
			se, _ := kube.AsStatus(err)
			return &refusal{status: http.StatusConflict, code: "apply_conflict", msg: se.Message, outcome: audit.Failure}
		}
		return explainWrite(err)
	}
	masked := kube.Sanitize(t.gvr, res)
	return s.writeObject(w, format, res, masked)
}

// matchTarget checks that the object is the one in the path.
func matchTarget(obj kube.Object, t target) error {
	wantAV := t.gvr.Version
	if t.gvr.Group != "" {
		wantAV = t.gvr.Group + "/" + t.gvr.Version
	}
	av, _ := obj["apiVersion"].(string)
	kind, _ := obj["kind"].(string)
	meta, _ := obj["metadata"].(map[string]any)
	if meta == nil {
		return badRequest("mismatch", "the YAML has no metadata")
	}
	name, _ := meta["name"].(string)
	ns, _ := meta["namespace"].(string)
	var bad []string
	if av != wantAV {
		bad = append(bad, fmt.Sprintf("apiVersion %q (want %q)", av, wantAV))
	}
	if kind != t.res.Kind {
		bad = append(bad, fmt.Sprintf("kind %q (want %q)", kind, t.res.Kind))
	}
	if name != t.name {
		bad = append(bad, fmt.Sprintf("name %q (want %q)", name, t.name))
	}
	if _, isStr := meta["namespace"].(string); meta["namespace"] != nil && !isStr {
		bad = append(bad, "namespace is not a string")
	} else if ns != t.ns {
		bad = append(bad, fmt.Sprintf("namespace %q (want %q)", ns, t.ns))
	}
	if len(bad) > 0 {
		return badRequest("mismatch", "the YAML does not match the object being edited: "+strings.Join(bad, ", "))
	}
	return nil
}

// maxGrace bounds gracePeriodSeconds (one day).
const maxGrace = 86400

func (s *Server) deleteObject(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	var body struct {
		GracePeriodSeconds *int64 `json:"gracePeriodSeconds"`
		Force              bool   `json:"force"`
		// PropagationPolicy is Background (default), Foreground or Orphan.
		PropagationPolicy string `json:"propagationPolicy"`
	}
	if err := decodeBody(r, &body, true); err != nil {
		return err
	}
	switch body.PropagationPolicy {
	case "", kube.PropagateBackground, kube.PropagateForeground, kube.PropagateOrphan:
	default:
		return badRequest("bad_request", "propagationPolicy must be Background, Foreground or Orphan")
	}
	if p := body.PropagationPolicy; p != "" && p != kube.PropagateBackground {
		auditNote(r, "propagation="+p)
	}
	grace := body.GracePeriodSeconds
	switch {
	case body.Force && grace == nil:
		grace = new(int64(0))
	case body.Force && *grace != 0:
		return badRequest("bad_request", "force needs gracePeriodSeconds 0")
	case !body.Force && grace != nil && *grace == 0:
		return badRequest("bad_request", "gracePeriodSeconds 0 needs force")
	case grace != nil && (*grace < 0 || *grace > maxGrace):
		return badRequest("bad_request", fmt.Sprintf("gracePeriodSeconds must be between 0 and %d", maxGrace))
	}
	if err := claimProposal(r, ai.Executed{Kind: ai.ActionDelete, GVR: t.gvr.String(), Namespace: t.ns, Name: t.name, Force: body.Force, GracePeriodSeconds: body.GracePeriodSeconds, PropagationPolicy: body.PropagationPolicy}); err != nil {
		return err
	}
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	if err := c.Delete(ctx, t.gvr, t.ns, t.name, grace, body.PropagationPolicy); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{})
	return nil
}

func (s *Server) scaleObject(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	var body struct {
		Replicas *int64 `json:"replicas"`
	}
	if err := decodeBody(r, &body, false); err != nil {
		return err
	}
	if body.Replicas == nil || *body.Replicas < 0 || *body.Replicas > math.MaxInt32 {
		return badRequest("bad_request", "replicas must be a number from 0")
	}
	if !t.res.Scalable {
		return badRequest("not_scalable", t.gvr.Resource+" have no scale subresource")
	}
	replicas := int32(*body.Replicas)
	if replicas == 0 {
		// The statistics count a scale to zero as destructive.
		auditNote(r, "replicas=0")
	}
	if err := claimProposal(r, ai.Executed{Kind: ai.ActionScale, GVR: t.gvr.String(), Namespace: t.ns, Name: t.name, Replicas: &replicas}); err != nil {
		return err
	}
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	n, err := c.Scale(ctx, t.gvr, t.ns, t.name, replicas)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"replicas": n})
	return nil
}

func (s *Server) restartObject(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	if err := decodeBody(r, &struct{}{}, true); err != nil {
		return err
	}
	if !kube.Restartable(t.gvr) {
		return badRequest("not_restartable", "only deployments, statefulsets and daemonsets can be restarted")
	}
	if err := claimProposal(r, ai.Executed{Kind: ai.ActionRestart, GVR: t.gvr.String(), Namespace: t.ns, Name: t.name}); err != nil {
		return err
	}
	at := time.Now().UTC().Truncate(time.Second)
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	if err := c.Restart(ctx, t.gvr, t.ns, t.name, at); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"restartedAt": at.Format(time.RFC3339)})
	return nil
}

// revealSecret answers GET /api/object/_/v1/secrets/{ns}/{name}?reveal=true
// with the values. The response is not stored anywhere on the server.
func (s *Server) revealSecret(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	format, err := formatParam(r)
	if err != nil {
		return err
	}
	if v := r.URL.Query().Get("reveal"); v != "true" {
		return badRequest("bad_request", "reveal must be true")
	}
	if !t.isSecret() {
		return badRequest("bad_request", "reveal applies to v1 Secrets only")
	}
	obj, err := c.GetObject(r.Context(), t.gvr, t.ns, t.name)
	if err != nil {
		return err
	}
	kube.RevealSecret(obj)
	return s.writeObject(w, format, obj, false)
}

// SecretRedeem describes a Secret reveal authenticated out-of-band (such as a
// Telegram one-time link, ADR 0021). RevealSecretFor runs it through gate() in
// the exact gate order: cluster access -> protect -> features.secretReveal ->
// ExtraGate (per-cluster switch, replacing step-up) -> Kubernetes RBAC -> audit.
type SecretRedeem struct {
	Identity  kube.Identity
	Cluster   string
	Namespace string
	Name      string
	// Detail is prepended to the audit detail (e.g. "via=telegram tg_user=7").
	// gate appends "cluster=<id>".
	Detail string
	// ExtraGate runs after features.secretReveal and before Kubernetes RBAC.
	// A non-nil error refuses the request with 403 feature_disabled (audited Denied).
	ExtraGate func(ctx context.Context) error
}

// RevealSecretFor reveals one Secret on behalf of req.Identity through gate().
func (s *Server) RevealSecretFor(w http.ResponseWriter, r *http.Request, req SecretRedeem) {
	secretsGVR := kube.GVR{Version: "v1", Resource: "secrets"}
	var perr error
	if !kube.ValidNamespace(req.Namespace) || !kube.ValidName(req.Name) {
		perr = errors.New("invalid Secret target")
	}
	id := req.Identity
	id.Cluster = req.Cluster
	a := attempt{
		ev: audit.Event{
			Action:    audit.SecretReveal,
			Resource:  secretsGVR.String(),
			Namespace: req.Namespace,
			Name:      req.Name,
			Detail:    req.Detail,
		},
		perr:        perr,
		verb:        opReveal.verb,
		enabled:     opReveal.enabled,
		disabledMsg: "revealing Secrets is disabled on this server",
		overrideID:  &id,
		extraGate: func(r *http.Request) error {
			if req.ExtraGate == nil {
				return nil
			}
			if err := req.ExtraGate(r.Context()); err != nil {
				return &refusal{status: http.StatusForbidden, code: "feature_disabled", msg: err.Error(), outcome: audit.Denied}
			}
			return nil
		},
		run: func(r *http.Request, c *kube.Client, _ *audit.Event) error {
			obj, err := c.GetObject(r.Context(), secretsGVR, req.Namespace, req.Name)
			if err != nil {
				return err
			}
			kube.RevealSecret(obj)
			data := map[string]string{}
			if raw, ok := obj["data"].(map[string]any); ok {
				for k, v := range raw {
					if str, ok := v.(string); ok {
						data[k] = str
					}
				}
			}
			typ, _ := obj["type"].(string)
			cluster := req.Cluster
			if cluster == "" {
				cluster = clusters.DefaultID
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"cluster":   cluster,
				"namespace": req.Namespace,
				"name":      req.Name,
				"type":      typ,
				"data":      data,
			})
			return nil
		},
	}
	s.gate(w, r, a)
}
