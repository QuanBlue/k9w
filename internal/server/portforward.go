package server

// Port forwarding (docs/api.md, ADR 0010). /api/portforward creates, lists and
// stops forwards, behind the same gates as a write. The proxy itself
// (internal/portforward) answers <base>/_pf/<token>/..., past the session and
// CSRF checks: the token is its only credential.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/portforward"
)

// SessionBinder ties something that outlives a request, a port forward, to the
// login session of the request. The Authenticator must implement it for port
// forwarding outside dev mode.
type SessionBinder interface {
	// BindSession returns an opaque id of r's session, the latest moment the
	// session can last, and a check that fails once it has ended: logout, a
	// step-up that replaced it, a raised epoch, a timeout, a disabled or
	// changed account. An error with a 5xx status (CodedError) means the check
	// could not be made.
	BindSession(r *http.Request) (id string, expires time.Time, check func(context.Context) error, err error)
}

// portForwardRecheck bounds the checks after the access table of a cluster changed.
const portForwardRecheck = 30 * time.Second

func portForwardEnabled(f config.Features) bool { return f.PortForward }

const portForwardOff = "port forwarding is disabled on this server"

const portForwardUnavailable = "the list of port forwards cannot be reached right now; try again"

func (s *Server) portForwardRoutes(mux *http.ServeMux) {
	list := s.authed(s.listPortForwards)
	mux.Handle("/api/portforward", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			list.ServeHTTP(w, r)
		case http.MethodPost:
			s.createPortForward(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		}
	}))
	stop := s.authed(s.stopPortForward)
	mux.Handle("/api/portforward/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", "DELETE")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		// The CSRF middleware has already run.
		stop.ServeHTTP(w, r)
	}))
}

// routePortForward serves the proxied requests of port forwards before
// anything that belongs to k9w's own pages: no session, no CSRF or origin
// check, no body limit. With --port-forward-origin, forwards answer on that
// host only, and it serves nothing else.
func (s *Server) routePortForward(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		forward := p == "/_pf" || strings.HasPrefix(p, portforward.Prefix)
		own := s.pfHosts[strings.ToLower(r.Host)]
		switch {
		case forward && s.pf != nil && s.features().PortForward && (len(s.pfHosts) == 0 || own):
			s.pf.ServeHTTP(w, r)
		case forward || own && p != "/healthz" && p != "/readyz":
			// Never the app's page.
			w.Header().Set("Cache-Control", "no-store")
			writeError(w, http.StatusNotFound, "not_found", "no such page")
		default:
			next.ServeHTTP(w, r)
		}
	})
}

// loggedPath hides the token of a port forward, and the rest of the path, which
// belongs to the pod's application.
func loggedPath(p string) string {
	if i := strings.Index(p, portforward.Prefix); i >= 0 {
		return p[:i] + portforward.Prefix + "[redacted]"
	}
	return p
}

// portForwardHosts are the Host values of --port-forward-origin, none while the
// feature is off.
func portForwardHosts(c *config.Config) map[string]bool {
	return portForwardHostsFor(c, c.Features.PortForward)
}

func portForwardHostsFor(c *config.Config, enabled bool) map[string]bool {
	if !enabled || c.PortForwardOrigin == "" {
		return nil
	}
	u, err := url.Parse(c.PortForwardOrigin)
	if err != nil {
		return nil
	}
	return hostNames(u)
}

type portForwardRequest struct {
	Namespace string `json:"namespace"`
	// Pod or Service, exactly one.
	Pod     string `json:"pod,omitempty"`
	Service string `json:"service,omitempty"`
	// Port is a port of the pod, or of the Service.
	Port int `json:"port"`
	// TCP asks for a raw TCP tunnel (k9w port-forward) instead of the HTTP link.
	TCP bool `json:"tcp,omitempty"`
}

func (q portForwardRequest) check() error {
	switch {
	case q.Namespace == "" || !kube.ValidNamespace(q.Namespace):
		return errors.New("a valid namespace is required")
	case (q.Pod == "") == (q.Service == ""):
		return errors.New("give either a pod or a service")
	case q.Pod != "" && !kube.ValidPodName(q.Pod):
		return errors.New("invalid pod name")
	case q.Service != "" && !kube.ValidNamespace(q.Service): // a DNS label, like a namespace
		return errors.New("invalid service name")
	case q.Port < 1 || q.Port > 65535:
		return errors.New("port must be between 1 and 65535")
	}
	return nil
}

// forwardView is a forward in an API answer. URL, which holds the token, is in
// the answer that creates it and nowhere else.
type forwardView struct {
	ID           string    `json:"id"`
	URL          string    `json:"url,omitempty"`
	Cluster      string    `json:"cluster"`
	Namespace    string    `json:"namespace"`
	Pod          string    `json:"pod"`
	Port         int       `json:"port"`
	Service      string    `json:"service,omitempty"`
	TCP          bool      `json:"tcp,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	ExpiresAt    time.Time `json:"expiresAt"`
	LastActiveAt time.Time `json:"lastActiveAt"`
	BytesIn      int64     `json:"bytesIn"`
	BytesOut     int64     `json:"bytesOut"`
}

func viewForward(i portforward.Info) forwardView {
	cluster := i.Target.Cluster
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	return forwardView{
		ID: i.ID, Cluster: cluster, Namespace: i.Target.Namespace, Pod: i.Target.Pod, Port: i.Target.Port, Service: i.Target.Service, TCP: i.Target.TCP,
		CreatedAt: i.Created.UTC(), ExpiresAt: i.Expires.UTC(), LastActiveAt: i.LastActive.UTC(), BytesIn: i.BytesIn, BytesOut: i.BytesOut,
	}
}

// createPortForward is POST /api/portforward: the gates of a write, then the
// Kubernetes checks as the user, then the token.
func (s *Server) createPortForward(w http.ResponseWriter, r *http.Request) {
	var q portForwardRequest
	perr := decodeBody(r, &q, false)
	var rf *refusal
	if errors.As(perr, &rf) {
		perr = errors.New(rf.msg)
	}
	if perr == nil {
		perr = q.check()
	}
	a := attempt{
		ev: audit.Event{Action: audit.PortForward}, perr: perr, verb: "portforward",
		enabled: portForwardEnabled, disabledMsg: portForwardOff,
	}
	if perr == nil {
		a.ev.Namespace, a.ev.Resource, a.ev.Name = q.Namespace, "v1/pods", q.Pod
		if q.Service != "" {
			a.ev.Resource, a.ev.Name = "v1/services", q.Service
		}
		a.ev.Detail = fmt.Sprintf("op=start port=%d%s", q.Port, protoDetail(q.TCP))
	}
	a.run = func(r *http.Request, c *kube.Client, ev *audit.Event) error {
		return s.startPortForward(w, r, c, q, ev)
	}
	s.gate(w, r, a)
}

// protoDetail marks the audit lines of a TCP tunnel.
func protoDetail(tcp bool) string {
	if tcp {
		return " proto=tcp"
	}
	return ""
}

func (s *Server) startPortForward(w http.ResponseWriter, r *http.Request, c *kube.Client, q portForwardRequest, ev *audit.Event) error {
	ctx, sc := r.Context(), requestScope(r)
	user := sc.id.Username
	if err := s.pf.Room(ctx, user); err != nil {
		return limitRefusal(err)
	}
	target := portforward.Target{Cluster: sc.id.Cluster, Namespace: q.Namespace, Pod: q.Pod, Port: q.Port, TCP: q.TCP}
	var aliases []string
	if q.Service != "" {
		pod, port, err := c.ServiceBackend(ctx, q.Namespace, q.Service, q.Port)
		if err != nil {
			return err
		}
		target.Pod, target.Port, target.Service = pod, port, q.Service
		host := q.Service + "." + q.Namespace
		aliases = []string{q.Service, host, host + ".svc", host + ".svc.cluster.local"}
	}
	// The audit line names the pod the request leads to.
	ev.Resource, ev.Name = "v1/pods", target.Pod
	if err := c.CanPortForward(ctx, target.Namespace, target.Pod); err != nil {
		return err
	}
	pod, err := c.PodForForward(ctx, target.Namespace, target.Pod)
	if err != nil {
		return err
	}
	if pod.Phase != "Running" || pod.Terminating {
		return &refusal{status: http.StatusConflict, code: "pod_not_running", msg: "the pod is not running", outcome: audit.Failure}
	}
	// The account as it signed in, to resolve it again later.
	account, err := s.auth.Identify(r)
	if err != nil {
		return err
	}
	account.Cluster = sc.id.Cluster
	var session string
	var expires time.Time
	var alive func(context.Context) error
	if b, ok := s.auth.(SessionBinder); ok {
		if session, expires, alive, err = b.BindSession(r); err != nil {
			return &refusal{status: http.StatusUnauthorized, code: "unauthenticated", msg: "authentication required", outcome: audit.Denied}
		}
	}
	aliases = append(aliases, target.Pod, pod.IP)
	spec := portforward.Spec{
		User: user, Session: session, Target: target, Expires: expires, Aliases: aliases,
		Dial:   dialForward(c, target),
		Check:  s.checkForward(account, sc.id.Key(), sc.factory, target.Namespace, alive),
		Verify: verifyForward(c, target, pod.UID),
	}
	if s.pfShared {
		sharer, ok := s.auth.(SessionSharer)
		if !ok {
			return errors.New("the authenticator cannot share sessions")
		}
		shared, err := sharer.ShareSession(r)
		if err != nil {
			return &refusal{status: http.StatusUnauthorized, code: "unauthenticated", msg: "authentication required", outcome: audit.Denied}
		}
		spec.Seal = sealForward(sharer, forwardBinding{
			Session: shared, Account: account, Identity: sc.id.Key(), Credentials: s.clusters.CredentialsID(sc.id.Cluster),
			PodUID: pod.UID, Aliases: aliases,
		})
	}
	info, token, err := s.pf.Create(ctx, spec)
	if err != nil {
		return limitRefusal(err)
	}
	detail := fmt.Sprintf("op=start id=%s port=%d%s", info.ID, target.Port, protoDetail(target.TCP))
	if target.Service != "" {
		detail += " service=" + target.Service
	}
	ev.Detail = clusterDetail(detail, sc.id.Cluster)
	view := viewForward(info)
	origin := s.cfg.PortForwardOrigin
	if origin == "" {
		origin = s.cfg.Origin()
	}
	view.URL = origin + s.cfg.BasePath + portforward.Prefix + token + "/"
	writeJSON(w, http.StatusCreated, view)
	return nil
}

func limitRefusal(err error) error {
	switch {
	case errors.Is(err, portforward.ErrUserLimit):
		return &refusal{status: http.StatusTooManyRequests, code: "too_many_port_forwards", outcome: audit.Denied,
			msg: "you have too many port forwards open; stop one first (:pf)"}
	case errors.Is(err, portforward.ErrServerLimit):
		return &refusal{status: http.StatusTooManyRequests, code: "too_many_port_forwards", outcome: audit.Denied,
			msg: "this server has too many port forwards open; try again later"}
	case errors.Is(err, portforward.ErrClosed):
		return &refusal{status: http.StatusServiceUnavailable, code: "unavailable", msg: "the server is shutting down", outcome: audit.Failure}
	case errors.Is(err, portforward.ErrUnavailable):
		return &refusal{status: http.StatusServiceUnavailable, code: "unavailable", msg: portForwardUnavailable, outcome: audit.Failure}
	}
	return &refusal{status: http.StatusInternalServerError, code: "internal", msg: "cannot start the port forward", outcome: audit.Failure}
}

// dialForward opens a connection of a forward with the user's client. The API
// server authorizes each one; its refusal ends the forward.
func dialForward(c *kube.Client, t portforward.Target) func(context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) {
		conn, err := c.DialPod(ctx, t.Namespace, t.Pod, t.Port)
		if err != nil {
			return nil, endedBy(err)
		}
		return conn, nil
	}
}

// endedBy turns the API server's "no" into the end of the forward.
func endedBy(err error) error {
	if se, ok := kube.AsStatus(err); ok {
		switch se.Code {
		case http.StatusUnauthorized, http.StatusForbidden:
			return &portforward.Ended{Reason: portforward.ReasonAccess}
		case http.StatusNotFound:
			return &portforward.Ended{Reason: portforward.ReasonPodGone}
		}
	}
	return err
}

// verifyForward asks the cluster again: may the user still forward to this pod,
// and is it still the same pod.
func verifyForward(c *kube.Client, t portforward.Target, uid string) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := c.CanPortForward(ctx, t.Namespace, t.Pod); err != nil {
			return endedBy(err)
		}
		pod, err := c.PodForForward(ctx, t.Namespace, t.Pod)
		if err != nil {
			return endedBy(err)
		}
		if pod.UID != uid || pod.Phase == "Succeeded" || pod.Phase == "Failed" {
			return &portforward.Ended{Reason: portforward.ReasonPodGone}
		}
		return nil
	}
}

// forwardCheckDown is how long the session check of a forward may fail with a
// 5xx (the session store does not answer) before the forward ends: twice the
// sweep that makes the check (a variable for the tests).
var forwardCheckDown = 2 * portforward.DefaultSweep

// checkForward is the check made before every proxied request: the login is
// still good, the cluster still gives the account the same identity, and the
// namespace is not protected from it.
func (s *Server) checkForward(account kube.Identity, key string, factory *kube.Factory, ns string, alive func(context.Context) error) func(context.Context) error {
	var mu sync.Mutex
	var downSince time.Time // since when the session check has failed without an answer
	return func(ctx context.Context) error {
		if alive != nil {
			err := alive(ctx)
			mu.Lock()
			if err == nil {
				downSince = time.Time{}
			} else if downSince.IsZero() {
				downSince = time.Now()
			}
			gone := !downSince.IsZero() && time.Since(downSince) >= forwardCheckDown
			mu.Unlock()
			if err != nil {
				var ce CodedError
				// A store that does not answer refuses the request at hand, but only
				// for a while: an admitted WebSocket or stream must not outlive a
				// revoked session for as long as the store stays unreachable.
				if errors.As(err, &ce) && ce.HTTPStatus() >= 500 && !gone {
					return err
				}
				return &portforward.Ended{Reason: portforward.ReasonSession}
			}
		}
		res, err := s.clusters.Resolve(account)
		switch {
		case errors.Is(err, clusters.ErrNoAccess):
			return &portforward.Ended{Reason: portforward.ReasonAccess}
		case err != nil || res.Factory != factory:
			// Removed, or its credentials were replaced.
			return &portforward.Ended{Reason: portforward.ReasonCluster}
		case res.Identity.Key() != key:
			return &portforward.Ended{Reason: portforward.ReasonAccess}
		}
		if _, denied := s.protect.DeniedWrite(res.Identity, ns); denied {
			return &portforward.Ended{Reason: portforward.ReasonAccess}
		}
		return nil
	}
}

// portForwardStopped writes the audit line of a forward's end.
func (s *Server) portForwardStopped(i portforward.Info, reason string) {
	detail := fmt.Sprintf("op=stop id=%s end=%s in=%d out=%d seconds=%d%s",
		i.ID, reason, i.BytesIn, i.BytesOut, int64(time.Since(i.Created).Round(time.Second)/time.Second), protoDetail(i.Target.TCP))
	s.record(audit.Event{
		User: i.User, Action: audit.PortForward, Outcome: audit.Success,
		Resource: "v1/pods", Namespace: i.Target.Namespace, Name: i.Target.Pod,
		Detail: clusterDetail(detail, i.Target.Cluster),
	})
}

// listPortForwards is GET /api/portforward: the caller's own forwards, on any cluster.
func (s *Server) listPortForwards(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if s.pf == nil || !s.features().PortForward {
		writeError(w, http.StatusForbidden, "feature_disabled", portForwardOff)
		return
	}
	list, err := s.pf.List(r.Context(), id.Username)
	if err != nil {
		s.log.Warn("cannot list port forwards", "err", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", portForwardUnavailable)
		return
	}
	out := []forwardView{}
	for _, i := range list {
		out = append(out, viewForward(i))
	}
	limit, idle := s.pf.Limits()
	writeJSON(w, http.StatusOK, map[string]any{"forwards": out, "limit": limit, "idleTimeoutSeconds": int(idle / time.Second)})
}

// stopPortForward is DELETE /api/portforward/{id}. Only the owner's forwards
// are found; it needs no step-up, since it only takes access away.
func (s *Server) stopPortForward(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if s.pf == nil || !s.features().PortForward {
		writeError(w, http.StatusForbidden, "feature_disabled", portForwardOff)
		return
	}
	fid := r.PathValue("id")
	if stopped, err := s.pf.Stop(r.Context(), id.Username, fid); !stopped {
		ev := audit.Event{User: id.Username, SourceIP: s.sourceIP(r), Action: audit.PortForward, Resource: "v1/pods", Outcome: audit.Failure, Detail: "op=stop"}
		if validHexID(fid) {
			ev.Detail += " id=" + fid
		}
		s.record(ev)
		if err != nil {
			s.log.Warn("cannot stop a port forward", "err", err)
			writeError(w, http.StatusServiceUnavailable, "unavailable", portForwardUnavailable)
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "no such port forward")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
