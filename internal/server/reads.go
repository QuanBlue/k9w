package server

// The audit of reads (audit.Reads): which GET is a read of cluster data, and
// the line it gets. The answer is looked at in watchRefusals, so that no
// handler can forget it.

import (
	"net/http"
	"net/netip"
	"strings"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
)

// readViews are the first segments of the API paths that read cluster data, and
// what the audit log calls them.
var readViews = map[string]string{
	"object": "yaml", "describe": "describe", "history": "history", "rollout": "rollout",
	"xray": "xray", "overview": "overview", "pulses": "pulses", "diag": "diag",
	"traffic": "traffic", "rightsizing": "rightsizing",
}

// unreadRoutes are the ones that do not: the account's own state and what the
// pickers of the page ask on their own, or routes with audit lines of their own.
var unreadRoutes = map[string]bool{
	"me": true, "session": true, "manifest.webmanifest": true, "clusters": true, "namespaces": true, "resources": true,
	"cani": true, "ai": true, "portforward": true, "terminal": true, "connect": true, "auth": true, "admin": true,
	"scale": true, "restart": true, "restore": true,
}

// readView is the view r reads, "" when it is not such a read.
func readView(r *http.Request) string {
	rest, ok := strings.CutPrefix(r.URL.Path, "/api/")
	if !ok {
		return ""
	}
	p := strings.Split(rest, "/")
	if r.Method == http.MethodPost {
		// It asks with a body and changes nothing.
		if rest == "rightsizing/projection" {
			return "rightsizing"
		}
		return ""
	}
	if r.Method != http.MethodGet {
		return ""
	}
	if p[0] == "helm" && len(p) == 4 {
		switch p[3] {
		case "history", "manifest", "notes":
			return "helm_" + p[3]
		}
		return "" // values have a line of their own (helm_values)
	}
	if p[0] == "object" && r.URL.Query().Has("reveal") {
		return "" // secret_reveal
	}
	return readViews[p[0]]
}

// auditRead records the read r was answered with status; refused says that a
// 403 was the cluster's. Every other refusal has its line already.
func (s *Server) auditRead(r *http.Request, status int, refused bool) {
	view := readView(r)
	if s.reads == nil || view == "" {
		return
	}
	out := audit.Success
	switch {
	case status == http.StatusForbidden && refused:
		out = audit.Denied
	case status != 0 && (status < 200 || status >= 300):
		return
	case s.reads.Level() == audit.ReadsOff:
		return
	}
	t := readTarget(r)
	cluster := requestCluster(r)
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	ev := audit.Event{Resource: t.resource, Namespace: t.ns, Name: t.name, Outcome: out}
	if ip, err := netip.ParseAddr(s.clientIP(r)); err == nil {
		ev.SourceIP = ip.Unmap()
	}
	s.reads.Record(audit.ReadEvent{User: s.securityUser(r), Cluster: cluster, Event: ev, View: view,
		Background: r.Header.Get(auth.BackgroundHeader) != ""})
}

// readTarget is refusedTarget for the paths of reads, which also name a kind in
// a namespace (/api/xray/<group>/<version>/<resource>/<ns>).
func readTarget(r *http.Request) wanted {
	p := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/"), "/")
	if len(p) == 5 && p[0] == "xray" {
		if gvr, ns, _, err := pathTarget(p[1], p[2], p[3], p[4], "x"); err == nil {
			return wanted{verb: "read", resource: gvr.String(), ns: ns, inCluster: true}
		}
	}
	return refusedTarget(r)
}
