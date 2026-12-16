package kube

import (
	"net/http"
	"regexp"
)

// ImpersonationForbidden describes a 403 Forbidden from the Kubernetes API
// server when k9w's credentials are not allowed to impersonate a per-namespace
// access-table group (k9w:ns:<namespace>:<viewer|editor|admin>).
type ImpersonationForbidden struct {
	Group     string
	Namespace string
	Role      string
}

// reImpersonateGroupForbidden matches the Kubernetes Forbidden status message
// produced when impersonation of a group is denied by RBAC, both in its raw
// form (with `User "..."`) and after ScrubForbidden strips the subject, and
// regardless of any trailing note appended by SetForbiddenNote.
var reImpersonateGroupForbidden = regexp.MustCompile(`^groups "([^"]+)" is forbidden: (?:User "[^"]*" )?cannot impersonate resource "groups"(?:\s|$)`)

// AsImpersonationForbidden reports whether err is a 403 Forbidden caused by
// Kubernetes refusing to impersonate a per-namespace access-table group
// (k9w:ns:<namespace>:<viewer|editor|admin>).
func AsImpersonationForbidden(err error) (ImpersonationForbidden, bool) {
	se, ok := AsStatus(err)
	if !ok || se.Code != http.StatusForbidden {
		return ImpersonationForbidden{}, false
	}
	m := reImpersonateGroupForbidden.FindStringSubmatch(se.Message)
	if len(m) != 2 {
		return ImpersonationForbidden{}, false
	}
	ns, role, ok := ParseNSGroup(m[1])
	if !ok {
		return ImpersonationForbidden{}, false
	}
	return ImpersonationForbidden{
		Group:     m[1],
		Namespace: ns,
		Role:      role,
	}, true
}
