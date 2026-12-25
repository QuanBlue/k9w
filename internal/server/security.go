package server

// Security events for the statistics (internal/stats, security.go). What k9w
// refuses with an audit line is counted from that line; here is what has none,
// read off the answer: a foreign origin, a bad CSRF token, a 403 of a role or
// of the cluster, and a body that is not JSON. A read the cluster refuses is not
// one: browsing past one's rights is no attempt to do more; it only gets an
// audit line (reads.go). Only the kind, the
// user name and the client address go to the statistics; the event log
// (internal/events) also gets the object the path names.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/stats"
)

// forbiddenCodes are the refusals of a role, of k9w's or of the cluster.
// namespace_protected and feature_disabled have audit lines and are counted
// from those.
var forbiddenCodes = map[string]bool{
	"forbidden": true, "cluster_forbidden": true, "admin_required": true, "cluster_admin_required": true,
	"bind_forbidden": true, "access_names_administrator": true,
}

// ceilingCode refuses an access row above what a cluster's credential backs.
const ceilingCode = "access_above_ceiling"

// maxErrorBody is how much of an error answer is looked at for its code.
const maxErrorBody = 512

// clusterRefusal is the context key of a *bool that markClusterRefusal sets:
// the 403 of this answer is the cluster's, not one of k9w's own gates.
type clusterRefusal struct{}

func markClusterRefusal(r *http.Request) {
	if f, ok := r.Context().Value(clusterRefusal{}).(*bool); ok {
		*f = true
	}
}

// noteSecurity reports a security event; it never blocks.
func (s *Server) noteSecurity(kind, user, ip string) {
	s.noteSecurityCluster(kind, user, ip, "", wanted{})
}

func (s *Server) noteSecurityCluster(kind, user, ip, cluster string, t wanted) {
	if s.securityAt != nil {
		var at stats.Target
		if t.inCluster {
			at = stats.Target{Resource: t.resource, Namespace: t.ns, Name: t.name}
		}
		s.securityAt(kind, user, ip, cluster, at)
	} else if s.securityCluster != nil {
		s.securityCluster(kind, user, ip, cluster)
	} else if s.security != nil {
		s.security(kind, user, ip)
	}
}

// noteSecurityReq reports what was refused to r; code is the error code of the
// answer.
func (s *Server) noteSecurityReq(r *http.Request, kind, code, user, ip string) {
	s.noteSecurityTarget(r, kind, code, user, ip, refusedTarget(r))
}

func (s *Server) noteSecurityTarget(r *http.Request, kind, code, user, ip string, t wanted) {
	cluster := requestCluster(r)
	s.noteSecurityCluster(kind, user, ip, cluster, t)
	if s.events == nil {
		return
	}
	ev := events.Event{
		Time: time.Now(), User: user, IP: ip, Channel: events.ChannelWeb, Type: events.TypeAbnormal, Reason: kind,
		Cluster: cluster, Namespace: t.ns, Resource: t.resource, Name: t.name, Verb: t.verb, Outcome: "denied",
	}
	if kind == stats.SecForbidden {
		ev.Type, ev.Reason = events.TypeForbidden, code
	}
	if ev.User == "" {
		ev.User = events.UnknownUser
	}
	if ev.Cluster == "" && t.inCluster {
		ev.Cluster = clusters.DefaultID
	}
	s.events.Add(ev)
}

// wanted is what a refused request wanted.
type wanted struct {
	verb, resource, ns, name string
	inCluster                bool // an object of a cluster, not of k9w
}

var routeWordRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// refusedTarget reads the object off the path of r: what is refused before the
// router or by it has the same form. Only what is valid as a kind, a namespace
// and a name is taken, since a path can hold anything.
func refusedTarget(r *http.Request) wanted {
	t := wanted{verb: requestVerb(r)}
	rest, ok := strings.CutPrefix(r.URL.Path, "/api/")
	if !ok {
		return t
	}
	p := strings.Split(rest, "/")
	switch {
	case len(p) == 6:
		if gvr, ns, name, err := pathTarget(p[1], p[2], p[3], p[4], p[5]); err == nil {
			t.resource, t.ns, t.name, t.inCluster = gvr.String(), ns, name, true
			return t
		}
	case len(p) >= 3 && p[0] == "helm" && helmTargetErr(p[1], p[2]) == nil:
		t.resource, t.ns, t.name, t.inCluster = kube.HelmGVR.String(), p[1], p[2], true
		return t
	}
	if len(p) > 2 {
		p = p[:2]
	}
	if p[0] != "admin" {
		p = p[:1]
	}
	for _, w := range p {
		if !routeWordRe.MatchString(w) {
			return t
		}
	}
	t.resource = strings.Join(p, "/")
	q := r.URL.Query()
	for _, k := range []string{"ns", "namespace"} {
		if ns := q.Get(k); ns != "" && kube.ValidNamespace(ns) {
			t.ns, t.inCluster = ns, true
		}
	}
	return t
}

// requestVerb is what r does, in one word.
func requestVerb(r *http.Request) string {
	rest := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/"), "/")
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		return "read"
	case http.MethodPut:
		if rest[0] == "object" {
			return "apply"
		}
		return "update"
	case http.MethodPatch:
		return "update"
	case http.MethodDelete:
		return "delete"
	}
	if len(rest) == 6 && routeWordRe.MatchString(rest[0]) && rest[0] != "object" {
		return rest[0] // scale, restart, ...
	}
	if len(rest) == 4 && rest[0] == "helm" && routeWordRe.MatchString(rest[3]) {
		return rest[3]
	}
	return "create"
}

// clusterOf is the cluster of id by its public name.
func clusterOf(id kube.Identity) string {
	if id.Cluster == "" {
		return clusters.DefaultID
	}
	return id.Cluster
}

// requestCluster returns the cluster id targeted by r, or "" for global routes.
func requestCluster(r *http.Request) string {
	if r == nil {
		return ""
	}
	id := r.URL.Query().Get("cluster")
	if id == "" {
		id = r.Header.Get(ClusterHeader)
	}
	if id == "" {
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/admin/clusters/"); ok {
			seg, _, _ := strings.Cut(rest, "/")
			if seg != "" && seg != "test" && seg != "rbac.yaml" {
				id = seg
			}
		}
	}
	if id == clusters.DefaultID || (id != "" && clusters.ValidID(id) == nil) {
		return id
	}
	return ""
}

// securityUser is the user of r, "" when it has no session.
func (s *Server) securityUser(r *http.Request) string {
	id, err := s.auth.Identify(r)
	if err != nil {
		return ""
	}
	return id.Username
}

// watchRefusals reads the security events off the answers of the API. It sits
// inside the session middleware, so that the user is known.
func (s *Server) watchRefusals(next http.Handler) http.Handler {
	if s.security == nil && s.securityCluster == nil && s.securityAt == nil && s.events == nil && s.reads == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p := r.URL.Path; p != "/api" && !strings.HasPrefix(p, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		rw := &refusalWriter{ResponseWriter: w}
		var body *tapBody
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Body != nil {
			if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); !strings.HasPrefix(mt, "multipart/") {
				body = &tapBody{ReadCloser: r.Body}
				r.Body = body
			}
		}
		byCluster := new(bool)
		r = r.WithContext(context.WithValue(r.Context(), clusterRefusal{}, byCluster))
		next.ServeHTTP(rw, r)
		s.auditRead(r, rw.status, *byCluster)
		switch rw.status {
		case http.StatusBadRequest:
			if rw.code() == ceilingCode {
				s.noteSecurityReq(r, stats.SecForbidden, ceilingCode, s.securityUser(r), s.clientIP(r))
			} else if body != nil && body.malformed() {
				s.noteSecurityReq(r, stats.SecBadBody, "", s.securityUser(r), s.clientIP(r))
			}
		case http.StatusForbidden:
			if *byCluster && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				return
			}
			s.noteForbidden(r, rw.code())
		}
	})
}

func (s *Server) noteForbidden(r *http.Request, code string) {
	var kind string
	switch {
	case code == "invalid_origin":
		kind = stats.SecOrigin
	case code == "csrf_failed":
		// A cookie that no longer signs in is a bad session, counted by the
		// auth middleware, not a second event.
		if _, err := s.auth.Identify(r); err != nil && r.Header.Get("Cookie") != "" {
			return
		}
		kind = stats.SecCSRF
	case forbiddenCodes[code]:
		// What the page reads on its own is not the user trying something.
		if r.Method == http.MethodGet && r.Header.Get(auth.BackgroundHeader) != "" {
			return
		}
		kind = stats.SecForbidden
	default:
		return
	}
	s.noteSecurityReq(r, kind, code, s.securityUser(r), s.clientIP(r))
}

// refusalWriter keeps the status and the start of an error answer.
type refusalWriter struct {
	http.ResponseWriter
	status int
	head   []byte
}

func (w *refusalWriter) WriteHeader(code int) {
	if w.status == 0 && code >= http.StatusOK {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *refusalWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status == http.StatusForbidden || w.status == http.StatusBadRequest {
		w.head = append(w.head, b[:min(len(b), maxErrorBody-len(w.head))]...)
	}
	return w.ResponseWriter.Write(b)
}

// code is the error code of the answer ({"error":{"code":...}}).
func (w *refusalWriter) code() string {
	// Not a JSON decode: a long message leaves what is kept cut off.
	_, rest, ok := bytes.Cut(w.head, []byte(`"code":"`))
	if !ok {
		return ""
	}
	code, _, ok := bytes.Cut(rest, []byte{'"'})
	if !ok {
		return ""
	}
	return string(code)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *refusalWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *refusalWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// tapBody keeps what the handler read of the body, for the one question whether
// it was JSON. It is dropped with the request.
type tapBody struct {
	io.ReadCloser
	seen bytes.Buffer
	over bool
}

func (b *tapBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.seen.Len()+n > maxBodyBytes {
		b.over = true
	} else {
		b.seen.Write(p[:n])
	}
	return n, err
}

// malformed reports a body that is not empty and not JSON.
func (b *tapBody) malformed() bool {
	// The rest, which a decoder that gave up did not read.
	if _, err := io.Copy(io.Discard, io.LimitReader(b, maxBodyBytes+1)); err != nil || b.over {
		return false
	}
	data := bytes.TrimSpace(b.seen.Bytes())
	return len(data) > 0 && !json.Valid(data)
}
