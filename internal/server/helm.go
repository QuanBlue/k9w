package server

// Helm release endpoints (docs/api.md appendix E, ADR 0007).
//
// Reads (history, manifest, notes) need only the session. Values are as
// sensitive as Secrets: they go through the same gates as a Secret reveal.
// Rollback and uninstall go through the gates of every write. Raw release
// Secrets never leave the kube package.

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

// helmTargetErr checks the release path segments without asking the cluster.
func helmTargetErr(ns, name string) error {
	if ns == "" || !kube.ValidNamespace(ns) {
		return errors.New("invalid namespace")
	}
	if !kube.ValidReleaseName(name) {
		return errors.New("invalid release name")
	}
	return nil
}

func (s *Server) helmRoutes(mux *http.ServeMux) {
	mux.Handle("/api/helm/{ns}/{name}/history", s.api(s.helmHistory))
	mux.Handle("/api/helm/{ns}/{name}/manifest", s.api(s.helmManifest))
	mux.Handle("/api/helm/{ns}/{name}/notes", s.api(s.helmNotes))
	mux.Handle("/api/helm/{ns}/{name}/values", s.helmValuesHandler())
	mux.Handle("/api/helm/{ns}/{name}/rollback", postOnly(s.helmWrite(audit.HelmRollback, "rollback", s.helmRollback)))
	mux.Handle("/api/helm/{ns}/{name}", deleteOnly(s.helmWrite(audit.HelmUninstall, "uninstall", s.helmUninstall)))
}

func deleteOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", "DELETE")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// helmAttempt starts an attempt for the release in the path.
func helmAttempt(r *http.Request, action audit.Action, verb string, enabled func(config.Features) bool, msg string) attempt {
	ns, name := r.PathValue("ns"), r.PathValue("name")
	a := attempt{ev: audit.Event{Action: action}, perr: helmTargetErr(ns, name), verb: verb, enabled: enabled, disabledMsg: msg}
	if a.perr == nil {
		a.ev.Resource, a.ev.Namespace, a.ev.Name = kube.HelmGVR.String(), ns, name
	}
	return a
}

type helmRun func(w http.ResponseWriter, r *http.Request, c *kube.Client, ns, name string) error

func (s *Server) helmWrite(action audit.Action, verb string, run helmRun) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := helmAttempt(r, action, verb, writeEnabled, "Helm changes are disabled on this server (read-only)")
		a.proposal = action == audit.HelmRollback
		a.run = func(r *http.Request, c *kube.Client, ev *audit.Event) error {
			err := run(w, r, c, r.PathValue("ns"), r.PathValue("name"))
			var ge *kube.GuardError
			if errors.As(err, &ge) {
				ev.Action = audit.ProtectedNamespaceDenied
				return &refusal{status: http.StatusForbidden, code: "namespace_protected", msg: ge.Message, outcome: audit.Denied}
			}
			return err
		}
		s.gate(w, r, a)
	})
}

func (s *Server) helmValuesHandler() http.Handler {
	return getOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := helmAttempt(r, audit.HelmValues, "values", revealEnabled, "revealing Helm values is disabled on this server (values are treated like Secrets)")
		a.run = func(r *http.Request, c *kube.Client, _ *audit.Event) error {
			return s.helmValues(w, r, c, r.PathValue("ns"), r.PathValue("name"))
		}
		s.gate(w, r, a)
	}))
}

// revisionParam reads the optional ?revision=N (0 when absent).
func revisionParam(r *http.Request) (int, error) {
	v := r.URL.Query().Get("revision")
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 1_000_000 {
		return 0, badRequest("bad_request", "revision must be a positive number")
	}
	return n, nil
}

// helmPath validates the path of a read handler and answers 400 itself.
func (s *Server) helmPath(w http.ResponseWriter, r *http.Request) (ns, name string, rev int, ok bool) {
	ns, name = r.PathValue("ns"), r.PathValue("name")
	if err := helmTargetErr(ns, name); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	rev, err := revisionParam(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	return ns, name, rev, true
}

func updated(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func (s *Server) helmHistory(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	ns, name, _, ok := s.helmPath(w, r)
	if !ok {
		return
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	hist, err := c.HelmHistory(r.Context(), ns, name)
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	type rev struct {
		Revision    int    `json:"revision"`
		Updated     string `json:"updated"`
		Status      string `json:"status"`
		Chart       string `json:"chart"`
		AppVersion  string `json:"appVersion"`
		Description string `json:"description"`
	}
	out := make([]rev, len(hist))
	for i, h := range hist {
		out[i] = rev{h.Revision, updated(h.Updated), h.Status, h.Chart, h.AppVersion, h.Description}
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": out})
}

func (s *Server) helmManifest(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	ns, name, rev, ok := s.helmPath(w, r)
	if !ok {
		return
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	rel, err := c.HelmGet(r.Context(), ns, name, rev)
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	y, masked := kube.MaskManifest(rel.Manifest)
	writeJSON(w, http.StatusOK, map[string]any{"yaml": y, "masked": masked, "revision": rel.Revision})
}

func (s *Server) helmNotes(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	ns, name, rev, ok := s.helmPath(w, r)
	if !ok {
		return
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	rel, err := c.HelmGet(r.Context(), ns, name, rev)
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": rel.MaskedNotes(), "revision": rel.Revision})
}

// helmValues answers with the values in clear. Like a Secret reveal, the
// response is never stored and the audit line names the release only.
func (s *Server) helmValues(w http.ResponseWriter, r *http.Request, c *kube.Client, ns, name string) error {
	all, err := boolParam(r, "all")
	if err != nil {
		return err
	}
	rev, err := revisionParam(r)
	if err != nil {
		return err
	}
	rel, err := c.HelmGet(r.Context(), ns, name, rev)
	if err != nil {
		return err
	}
	y, err := rel.ValuesYAML(all)
	if err != nil {
		s.log.Error("values encoding failed", "err", err)
		return &refusal{status: http.StatusInternalServerError, code: "internal", msg: "cannot render the values", outcome: audit.Failure}
	}
	writeJSON(w, http.StatusOK, map[string]any{"yaml": y, "revision": rel.Revision, "all": all})
	return nil
}

// manifestGuard applies the protect policy to every object a release
// manifest names (a revision is data a user can write), as a write by the
// caller on the cluster of the request.
func (s *Server) manifestGuard(r *http.Request) kube.ObjectGuard {
	id := requestScope(r).id
	return func(gvr kube.GVR, ns, name string) string {
		return s.protect.Target(id, gvr, ns, name, true)
	}
}

func (s *Server) helmRollback(w http.ResponseWriter, r *http.Request, c *kube.Client, ns, name string) error {
	var body struct {
		Revision *int `json:"revision"`
	}
	if err := decodeBody(r, &body, false); err != nil {
		return err
	}
	if body.Revision == nil || *body.Revision < 1 || *body.Revision > 1_000_000 {
		return badRequest("bad_request", "revision must be a positive number")
	}
	if err := claimProposal(r, ai.Executed{Kind: ai.ActionHelmRollback, GVR: kube.HelmGVR.String(), Namespace: ns, Name: name, Revision: *body.Revision}); err != nil {
		return err
	}
	// A client that goes away must not stop the rollback half-way.
	ctx, cancel := mutationContext(r)
	defer cancel()
	n, err := c.HelmRollback(ctx, ns, name, *body.Revision, s.manifestGuard(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"revision": n})
	return nil
}

func (s *Server) helmUninstall(w http.ResponseWriter, r *http.Request, c *kube.Client, ns, name string) error {
	if err := decodeBody(r, &struct{}{}, true); err != nil {
		return err
	}
	// A client that goes away must not stop the uninstall half-way.
	ctx, cancel := mutationContext(r)
	defer cancel()
	if err := c.HelmUninstall(ctx, ns, name, s.manifestGuard(r)); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{})
	return nil
}
