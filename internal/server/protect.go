package server

// Protected namespaces (internal/protect). The check is central: s.api runs it
// for every GET route whose path names a namespace (objects, describe, Helm),
// gate runs it for every write, reveal and Helm values call, the WebSocket
// handler runs it for subscriptions, logs and exec (Handler.Protect), and the
// namespace list and the all-namespaces watches are filtered. A refusal is 403
// "namespace_protected" and one audit event, protected_namespace_denied.

import (
	"net/http"
	"net/netip"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// auditProtected records a refused request.
func (s *Server) auditProtected(id kube.Identity, ip, verb, resource, ns, name string) {
	s.record(audit.Event{
		User: id.Username, Action: audit.ProtectedNamespaceDenied, Outcome: audit.Denied,
		Resource: resource, Namespace: ns, Name: name, SourceIP: parseIP(ip),
		Verb: verb, Cluster: clusterOf(id),
	})
}

// denyPath refuses the request when the object its path names is protected
// from id. It writes the answer and returns true when it refused.
func (s *Server) denyPath(w http.ResponseWriter, r *http.Request, id kube.Identity) bool {
	if !s.protect.Applies(id) {
		return false
	}
	ns, name := r.PathValue("ns"), r.PathValue("name")
	if ns == "_" {
		ns = ""
	}
	var gvr kube.GVR
	if v := r.PathValue("resource"); v != "" {
		g, err := kube.ParseGVR(r.PathValue("group") + "/" + r.PathValue("version") + "/" + v)
		if err == nil {
			gvr = g
		}
	} else if r.PathValue("ns") != "" {
		gvr = kube.HelmGVR // /api/helm/{ns}/{name}/...
	}
	msg, notFound := s.protect.Refusal(id, gvr, ns, name, false)
	if msg == "" {
		return false
	}
	s.auditProtected(id, s.clientIP(r), requestVerb(r), gvr.String(), ns, name)
	if notFound {
		// An object of k9w in the shared namespace: the answer does not say why.
		writeError(w, http.StatusNotFound, "not_found", msg)
		return true
	}
	writeError(w, http.StatusForbidden, "namespace_protected", msg)
	return true
}

// hiddenObject answers a request for an object of a protected namespace that
// is not in it (a volume bound to a claim there) as not found, so the answer
// does not name the namespace. It is audited like the other refusals.
func (s *Server) hiddenObject(w http.ResponseWriter, id kube.Identity, r *http.Request, gvr kube.GVR, name string) {
	s.auditProtected(id, s.clientIP(r), requestVerb(r), gvr.String(), "", name)
	writeError(w, http.StatusNotFound, "not_found", gvr.Resource+" \""+name+"\" not found")
}

// wsProtect is ws.Handler.Protect. Logs name a pod, which may be k9w's own in
// a shared namespace; a shell is a write there (the namespace is read-only).
func (s *Server) wsProtect(id kube.Identity, ip, op, ns, pod string) string {
	var msg string
	var denied bool
	res := "v1/pods"
	switch op {
	case "logs":
		res = "pods/log"
		msg, _ = s.protect.DeniedObject(id, kube.GVR{Version: "v1", Resource: "pods"}, ns, pod)
		denied = msg != ""
	case "exec":
		res = "pods/exec"
		msg, denied = s.protect.DeniedWrite(id, ns)
	case "debug":
		res = "pods/debug"
		msg, denied = s.protect.DeniedWrite(id, ns)
	default:
		msg, denied = s.protect.Denied(id, ns)
	}
	if !denied {
		return ""
	}
	s.auditProtected(id, ip, op, res, ns, "")
	return msg
}

// visibleNamespaces drops the protected namespaces from a list for id.
func (s *Server) visibleNamespaces(id kube.Identity, list []string) []string {
	return s.protect.Visible(id, list)
}

func parseIP(s string) netip.Addr {
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}
	}
	return ip.Unmap()
}
