package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/ws"
)

type apiHandler func(w http.ResponseWriter, r *http.Request, id kube.Identity)

// api wraps a GET API handler: authentication, the cluster the request names
// (see scoped), timeout, no caching.
func (s *Server) api(h apiHandler) http.Handler { return s.apiTimed(s.apiTimeout(), h) }

// apiTimed is api with its own timeout.
func (s *Server) apiTimed(timeout time.Duration, h apiHandler) http.Handler {
	return getOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id, err := s.auth.Identify(r)
		if err != nil {
			writeAuthError(w, err)
			return
		}
		r, id, ok := s.scoped(w, r, id)
		if !ok || s.denyPath(w, r, id) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		h(w, r.WithContext(ctx), id)
	}))
}

// apiPost is api for a POST that only reads: the body asks a question and
// nothing is changed. The CSRF check of every POST has already run.
func (s *Server) apiPost(h apiHandler) http.Handler {
	return postOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id, err := s.auth.Identify(r)
		if err != nil {
			writeAuthError(w, err)
			return
		}
		r, id, ok := s.scoped(w, r, id)
		if !ok || s.denyPath(w, r, id) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), sizingTimeout)
		defer cancel()
		h(w, r.WithContext(ctx), id)
	}))
}

// writeAuthError sends a CodedError as is; anything else becomes 401.
func writeAuthError(w http.ResponseWriter, err error) {
	var ce CodedError
	if errors.As(err, &ce) && ce.HTTPStatus() >= 400 && ce.ErrorCode() != "" {
		msg := "authentication required"
		if ae, ok := ce.(*AuthError); ok && ae.Message != "" {
			msg = ae.Message
		}
		writeError(w, ce.HTTPStatus(), ce.ErrorCode(), msg)
		return
	}
	writeError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
}

// meAPI answers /api/me. It is the one API that works for an account the access
// table of the cluster gives nothing: the page needs to know who signed in (and
// to offer the logout and the other clusters), so it answers 200 with
// "noAccess" and nothing about the cluster. Every other API answers 403.
func (s *Server) meAPI() http.Handler {
	return getOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id, err := s.auth.Identify(r)
		if err != nil {
			writeAuthError(w, err)
			return
		}
		r2, id2, ok := s.scopedFor(w, r, id, true)
		if !ok {
			return
		}
		if _, resolved := r2.Context().Value(scopeKey{}).(scope); !resolved {
			s.handleMeDenied(w, r, id)
			return
		}
		if s.denyPath(w, r2, id2) {
			return
		}
		ctx, cancel := context.WithTimeout(r2.Context(), s.apiTimeout())
		defer cancel()
		s.handleMe(w, r2.WithContext(ctx), id2)
	}))
}

// sessionAPI answers 200 whether there is a session or not, so that the first load of the sign-in
// page does not log a 401 in the browser. It tells what /api/me would: the code of the refusal.
// Anything that is not a missing or unfinished sign-in stays an error.
func (s *Server) sessionAPI() http.Handler {
	return getOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		_, err := s.auth.Identify(r)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"authenticated": true})
			return
		}
		code := "unauthenticated"
		var ce CodedError
		if errors.As(err, &ce) && ce.HTTPStatus() >= 400 && ce.ErrorCode() != "" {
			if ce.HTTPStatus() != http.StatusUnauthorized {
				writeAuthError(w, err)
				return
			}
			code = ce.ErrorCode()
		}
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "code": code})
	}))
}

// handleMeDenied is /api/me for an account that has no access to the cluster.
func (s *Server) handleMeDenied(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	groups := id.Groups
	if groups == nil {
		groups = []string{}
	}
	mode := "local"
	if s.cfg.Dev {
		mode = "dev"
	}
	var expiresAt, idleExpiresAt string
	if st, ok := s.auth.(sessionTimer); ok && !s.cfg.Dev {
		if exp, idle, ok := st.SessionTimes(r); ok {
			expiresAt = exp.UTC().Format(time.RFC3339)
			idleExpiresAt = idle.UTC().Format(time.RFC3339)
		}
	}
	m := map[string]any{
		"username": id.Username, "groups": groups, "csrfToken": s.auth.CSRFToken(r), "mode": mode, "version": s.version,
		"basePath": s.cfg.BasePath, "noAccess": true, "expiresAt": expiresAt, "idleExpiresAt": idleExpiresAt,
		"features": s.meFeatures(s.features(), id, false), "inCluster": s.cfg.Mode == config.ModeInCluster,
		"superAdmin": !s.cfg.Dev && kube.IsSuperAdmin(groups), "adminClusters": s.adminClusters(id.Username, groups),
		"topRole": s.topRole(id.Username, groups),
	}
	if tz := s.timezone(); tz != "" {
		m["timezone"] = tz
	}
	writeJSON(w, http.StatusOK, m)
}

// adminClusters are the clusters whose k9w cluster admin the account is (its
// own groups), for the admin console; never nil.
func (s *Server) adminClusters(username string, groups []string) []string {
	var out []string
	if !s.cfg.Dev && s.clusters != nil {
		out = s.clusters.AdminOf(username, groups)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// readsNotice is what /api/me says about the audit of reads.
func (s *Server) readsNotice() audit.ReadLevel {
	if l := s.reads.Level(); l != audit.ReadsOff {
		return l
	}
	return ""
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	groups := id.AccountGroups()
	if groups == nil {
		groups = []string{}
	}
	mode := "local"
	if s.cfg.Dev {
		mode = "dev"
	}
	// The API server version is public information; serve from cache without
	// blocking /api/me on a slow or unreachable API server.
	sc := requestScope(r)
	k8s := sc.factory.ServerVersionFast(r.Context())
	var stepUp string
	if !s.cfg.Dev {
		if t, ok := s.auth.StepUp(r); ok && !t.IsZero() {
			stepUp = t.UTC().Format(time.RFC3339)
		}
	}
	var expiresAt, idleExpiresAt string
	if st, ok := s.auth.(sessionTimer); ok && !s.cfg.Dev {
		if exp, idle, ok := st.SessionTimes(r); ok {
			expiresAt = exp.UTC().Format(time.RFC3339)
			idleExpiresAt = idle.UTC().Format(time.RFC3339)
		}
	}
	// The assistant is on for this person only when the server has it on and
	// the account may use it. The copy keeps the shared config as it is.
	// It is offered only when a provider with a model is set up: with none,
	// the panel would have nothing to ask. ai says why, so the browser can
	// tell "off" from "not configured yet".
	features := s.featuresFor(id.Cluster)
	type aiState struct {
		Enabled    bool `json:"enabled"`
		Configured bool `json:"configured"`
	}
	var ai *aiState // absent while the assistant is off on this server
	if features.AI && s.ai != nil {
		ai = &aiState{Enabled: true, Configured: s.ai.ConfiguredFor(id.Cluster)}
	}
	features.AI = ai != nil && ai.Configured && s.ai.Allowed(id)
	superAdmin := !s.cfg.Dev && kube.IsSuperAdmin(groups)
	adminCl := s.adminClusters(id.Username, groups)
	writeJSON(w, http.StatusOK, struct {
		Username         string     `json:"username"`
		Groups           []string   `json:"groups"`
		Features         meFeatures `json:"features"`
		CSRFToken        string     `json:"csrfToken"`
		Mode             string     `json:"mode"`
		Cluster          string     `json:"cluster"`
		Version          string     `json:"version"`
		K8sVersion       string     `json:"k8sVersion"`
		StepUpValidUntil string     `json:"stepUpValidUntil,omitempty"`
		BasePath         string     `json:"basePath"`
		ClusterID        string     `json:"clusterId"`
		// Access is what the account may do on this cluster: its highest role, whether a
		// role covers every namespace, and the namespaces of the namespace-scoped ones.
		Access        *accessInfo `json:"access,omitempty"`
		AI            *aiState    `json:"ai,omitempty"`
		ExpiresAt     string      `json:"expiresAt,omitempty"`
		IdleExpiresAt string      `json:"idleExpiresAt,omitempty"`
		// InCluster: k9w runs in a cluster, where the settings and the group
		// allowlist come from the Helm chart values and the audit log is kept
		// in memory (the admin console explains it).
		InCluster bool `json:"inCluster,omitempty"`
		// AuditReads tells the person that what they look at is recorded
		// ("objects" or "all"); absent when it is not.
		AuditReads audit.ReadLevel `json:"auditReads,omitempty"`
		// ProtectedNamespaces is told to those who may write in them only (the
		// others do not see them at all): a bulk confirm asks more for them.
		ProtectedNamespaces []string `json:"protectedNamespaces,omitempty"`
		// AccessNamespaces is the in-cluster Helm rbac.accessNamespaces list
		// (K9W_ACCESS_NAMESPACES) for the primary cluster, told only to users who
		// can administer it. Omitted (nil) for remote clusters, non-in-cluster
		// modes, or non-admin users.
		AccessNamespaces *[]string `json:"accessNamespaces,omitempty"`
		// SuperAdmin: the account is in k9w:super-admin. AdminClusters are the
		// clusters it is the k9w cluster admin of: the admin console shows their
		// sections; the server checks every request again.
		SuperAdmin    bool     `json:"superAdmin"`
		AdminClusters []string `json:"adminClusters"`
		// TopRole is the highest access-table role of the account on any cluster,
		// for the user guide only (it hides what the account can do nowhere).
		TopRole  string `json:"topRole"`
		Timezone string `json:"timezone,omitempty"`
		// Terminal holds the live terminal limits: sessions per user, and the
		// largest file a terminal uploads or downloads.
		Terminal terminalInfo `json:"terminal"`
	}{id.Username, groups, s.meFeatures(features, id, true), s.auth.CSRFToken(r), mode, sc.info.DisplayName, s.version, k8s, stepUp, s.cfg.BasePath, sc.info.ID, accessOf(sc), ai, expiresAt, idleExpiresAt, s.cfg.Mode == config.ModeInCluster, s.readsNotice(), s.protectedFor(id),
		s.accessNamespacesFor(sc.info.ID, superAdmin, adminCl), superAdmin, adminCl, s.topRole(id.Username, groups), s.timezone(), s.terminalInfo()})
}

// accessNamespacesFor returns the known in-cluster rbac.accessNamespaces list
// for users who can administer the primary cluster, or nil when unknown or
// outside scope (remote cluster, local/dev mode, non-admin).
func (s *Server) accessNamespacesFor(clusterID string, superAdmin bool, adminClusters []string) *[]string {
	if s.cfg.Mode != config.ModeInCluster || !homeCluster(clusterID) {
		return nil
	}
	if !superAdmin && !slices.Contains(adminClusters, "default") {
		return nil
	}
	out := slices.Clone(s.cfg.AccessNamespaces)
	if out == nil {
		out = []string{}
	}
	return &out
}

// debugFeatures is the "debug" object inside /api/me features (ADR 0027),
// computed for the selected cluster.
type debugFeatures struct {
	Enabled       bool                `json:"enabled"`
	Node          bool                `json:"node"`
	NodeNamespace string              `json:"nodeNamespace,omitempty"`
	Images        []config.DebugImage `json:"images"`
	Profiles      []string            `json:"profiles"`
}

type meFeatures struct {
	config.Features
	TrafficMap bool           `json:"trafficmap"`
	Security   bool           `json:"security"`
	Debug      *debugFeatures `json:"debug,omitempty"`
}

func (s *Server) meFeatures(f config.Features, id kube.Identity, hasAccess bool) meFeatures {
	dbg := s.debugConfig()
	cdbg := s.clusterDebugFor(id.Cluster)
	imgs := dbg.Images
	if imgs == nil {
		imgs = []config.DebugImage{}
	}
	podOn := hasAccess && f.Exec && f.Debug && cdbg.Enabled
	nodeOn := podOn && cdbg.NodeEnabled && ws.IsNodeDebugAdmin(id, dbg.NodeRole)
	nodeNS := ""
	if nodeOn {
		nodeNS = cdbg.NodeNamespace
	}
	return meFeatures{
		Features:   f,
		TrafficMap: hasAccess && s.trafficOnFor(id.Cluster),
		Security:   hasAccess && s.securityCheckOnFor(context.Background(), id.Cluster, false),
		Debug: &debugFeatures{
			Enabled:       podOn,
			Node:          nodeOn,
			NodeNamespace: nodeNS,
			Images:        imgs,
			Profiles:      kube.DebugProfiles(dbg.SysadminProfile),
		},
	}
}

// topRole is the highest access-table role of the account on any cluster
// (clusters.Registry.TopRole); "" in dev mode or when nothing gives it a role.
func (s *Server) topRole(username string, groups []string) string {
	if s.cfg.Dev || s.clusters == nil {
		return ""
	}
	return s.clusters.TopRole(username, groups)
}

// protectedFor is the protected namespaces to name to id: an administrator on
// the cluster they are namespaces of, else none.
func (s *Server) protectedFor(id kube.Identity) []string {
	if !protect.IsAdmin(id) || (id.Cluster != "" && id.Cluster != "default") {
		return nil
	}
	return s.protect.Namespaces()
}

// accessInfo is the access of an account to a cluster, for the header and the
// namespace picker.
type accessInfo struct {
	Role       string            `json:"role"`
	All        bool              `json:"all"`
	Namespaces []string          `json:"namespaces"`
	NSRoles    map[string]string `json:"nsRoles,omitempty"`
}

func accessOf(sc scope) *accessInfo {
	ns := sc.grant.Namespaces
	if ns == nil {
		ns = []string{}
	}
	return &accessInfo{Role: sc.grant.Role, All: sc.grant.All, Namespaces: ns, NSRoles: sc.grant.NSRoles}
}

// sessionTimer is implemented by an Authenticator that has sessions with an
// end: /api/me reports it so the page can warn before it.
type sessionTimer interface {
	SessionTimes(r *http.Request) (expires, idleExpires time.Time, ok bool)
}

const unknownResource = "the API server does not list this resource"

// objectTarget parses {group}/{version}/{resource}/{ns}/{name} and resolves
// the scope from discovery: the namespace of a cluster-scoped resource is
// ignored, a namespaced one needs a namespace.
func (s *Server) objectTarget(w http.ResponseWriter, r *http.Request, c *kube.Client) (kube.GVR, string, string, bool) {
	gvr, err := kube.ParseGVR(r.PathValue("group") + "/" + r.PathValue("version") + "/" + r.PathValue("resource"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid group, version or resource")
		return kube.GVR{}, "", "", false
	}
	ns, name := r.PathValue("ns"), r.PathValue("name")
	if ns == "_" {
		ns = ""
	}
	if ns != "" && !kube.ValidNamespace(ns) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid namespace")
		return kube.GVR{}, "", "", false
	}
	if !kube.ValidName(name) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid name")
		return kube.GVR{}, "", "", false
	}
	// Only resources discovery lists are read; without discovery nothing is.
	namespaced, found, err := c.Scope(r.Context(), gvr)
	switch {
	case err != nil:
		s.kubeError(w, r, err)
	case !found:
		writeError(w, http.StatusNotFound, "not_found", unknownResource)
	case !namespaced:
		return gvr, "", name, true
	case ns == "":
		writeError(w, http.StatusBadRequest, "bad_request", "this resource is namespaced; give a namespace")
	default:
		return gvr, ns, name, true
	}
	return kube.GVR{}, "", "", false
}

// handleObject is the masked read; ?reveal=true goes to revealSecret.
func (s *Server) handleObject(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	format := r.URL.Query().Get("format")
	if format != "" && format != "json" && format != "yaml" {
		writeError(w, http.StatusBadRequest, "bad_request", "format must be json or yaml")
		return
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	gvr, ns, name, ok := s.objectTarget(w, r, c)
	if !ok {
		return
	}
	obj, err := c.GetObject(r.Context(), gvr, ns, name)
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	if s.protect.HiddenObject(id, gvr, obj) {
		s.hiddenObject(w, id, r, gvr, name)
		return
	}
	masked := kube.Sanitize(gvr, obj)
	if format == "yaml" {
		y, err := toYAML(obj)
		if err != nil {
			s.log.Error("yaml encoding failed", "err", err)
			writeError(w, http.StatusInternalServerError, "internal", "cannot render YAML")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"yaml": y, "masked": masked})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": obj, "masked": masked})
}

func (s *Server) handleDescribe(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	gvr, ns, name, ok := s.objectTarget(w, r, c)
	if !ok {
		return
	}
	if gvr == kube.PVsGVR && s.protect.HiddenIn(id) != nil {
		obj, err := c.GetObject(r.Context(), gvr, ns, name)
		if err != nil {
			s.kubeError(w, r, err)
			return
		}
		if s.protect.HiddenObject(id, gvr, obj) {
			s.hiddenObject(w, id, r, gvr, name)
			return
		}
	}
	text, err := c.DescribeHiding(r.Context(), gvr, ns, name, s.protect.HiddenIn(id))
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"text": text})
}

func (s *Server) handleNamespaces(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	// An account whose roles are all namespace-scoped may not list namespaces (the
	// cluster says no); it is offered the namespaces its table entries name. This is
	// for the pickers only: the cluster's RBAC is what refuses the rest.
	if sc := requestScope(r); !id.Dev && !sc.grant.All && len(sc.grant.Namespaces) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"namespaces": s.visibleNamespaces(id, append([]string{}, sc.grant.Namespaces...))})
		return
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	ns, err := c.Namespaces(r.Context())
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	if ns == nil {
		ns = []string{}
	}
	// Non-admins do not see protected namespaces at all.
	ns = s.visibleNamespaces(id, ns)
	writeJSON(w, http.StatusOK, map[string]any{"namespaces": ns})
}

func (s *Server) handleResources(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	rs, err := c.Resources(r.Context())
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"resources": rs})
}

// client returns the client of id on the cluster of r.
func (s *Server) client(w http.ResponseWriter, r *http.Request, id kube.Identity) (*kube.Client, bool) {
	c, err := requestScope(r).factory.For(id)
	if err != nil {
		s.log.Warn("no client for identity", "err", err)
		writeError(w, http.StatusForbidden, "forbidden", "no Kubernetes client for this user")
		return nil, false
	}
	return c, true
}

// handleHealthz says the process is up. It reveals nothing else.
func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleReadyz reports whether the API server is reachable. The result is
// cached so an unauthenticated caller cannot amplify load on the API server.
func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if s.ready(r.Context()) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	writeError(w, http.StatusServiceUnavailable, "not_ready", "not ready")
}

type readyCall struct {
	done chan struct{}
	ok   bool
}

func (s *Server) ready(ctx context.Context) bool {
	s.readyMu.Lock()
	if time.Since(s.readyAt) < s.readyTTL {
		ok := s.readyOK
		s.readyMu.Unlock()
		return ok
	}
	call := s.readyCall
	if call == nil {
		call = &readyCall{done: make(chan struct{})}
		s.readyCall = call
		fn := s.readyFunc
		go func() {
			// The result is shared by every caller, so a caller that goes away
			// must not cancel the check and leave "not ready" cached.
			pctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			err := fn(pctx)
			if err != nil {
				s.log.Warn("readiness check failed", "err", err)
			}
			s.readyMu.Lock()
			call.ok = err == nil
			s.readyOK, s.readyAt = call.ok, time.Now()
			if s.readyCall == call {
				s.readyCall = nil
			}
			s.readyMu.Unlock()
			close(call.done)
		}()
	}
	s.readyMu.Unlock()
	select {
	case <-call.done:
		return call.ok
	case <-ctx.Done():
		return false
	}
}

func apiNotFound(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
}

// kubeError passes Kubernetes errors through with their status. API server
// timeouts become 504 apiserver_timeout; unreachable/transport errors become
// 503 apiserver_unavailable.
func (s *Server) kubeError(w http.ResponseWriter, r *http.Request, err error) {
	if se, ok := kube.AsStatus(err); ok && se.Code >= 400 && se.Code < 600 {
		if se.Code == http.StatusGatewayTimeout {
			writeError(w, http.StatusGatewayTimeout, "apiserver_timeout", se.Message)
			return
		}
		if se.Code == http.StatusForbidden {
			markClusterRefusal(r)
			if im, ok := kube.AsImpersonationForbidden(err); ok {
				writeJSON(w, http.StatusForbidden, map[string]any{
					"error": map[string]string{
						"code":      "impersonation_not_allowed",
						"message":   se.Message,
						"group":     im.Group,
						"namespace": im.Namespace,
						"role":      im.Role,
					},
				})
				return
			}
		}
		writeError(w, se.Code, snake(se.Reason), se.Message)
		return
	}
	if kube.IsTimeout(err) {
		s.log.Warn("kubernetes request timed out", "path", r.URL.Path, "err", err)
		if !errors.Is(r.Context().Err(), context.Canceled) {
			s.clusters.Suspect(requestScope(r).info.ID)
		}
		writeError(w, http.StatusGatewayTimeout, "apiserver_timeout", "the Kubernetes API server did not answer in time")
		return
	}
	s.log.Error("kubernetes request failed", "err", err)
	// A request the caller gave up says nothing about the cluster.
	if r.Context().Err() == nil {
		s.clusters.Suspect(requestScope(r).info.ID)
	}
	writeError(w, http.StatusServiceUnavailable, "apiserver_unavailable", "cannot reach the Kubernetes API server")
}

// snake turns a Kubernetes reason ("NotFound") into an error code ("not_found").
func snake(reason string) string {
	if reason == "" {
		return "error"
	}
	var b strings.Builder
	for i, r := range reason {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// toYAML renders an object as YAML; a test replaces it to make the rendering fail.
var toYAML = kube.ToYAML

// jsonMarshal is json.Marshal; a test replaces it to reach marshal error paths.
var jsonMarshal = json.Marshal
