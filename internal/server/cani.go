package server

// can-i (docs/api.md, docs/security.md): what an account may do, asked of the
// API server with impersonation (SelfSubjectRulesReview and
// SelfSubjectAccessReview). Read only. The caller asks about their own
// account; administrators of k9w may ask about another one, which k9w turns
// into the groups the cluster's access table gives that account.
//
// A namespace protected from the caller is refused, and never shows up in an
// answer. What k9w itself refuses on top of Kubernetes RBAC (protected
// namespaces, read-only mode, features that are off) is applied to the answer,
// so that it does not promise what a request would not get.

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
)

// Account is a stored account as can-i needs it.
type Account struct {
	Groups []string
	// Refused, when set, says why the account cannot use k9w at all.
	Refused string
}

// ErrNoAccount is returned by Options.Accounts for a name without an account.
var ErrNoAccount = errors.New("server: no such account")

type canIRules struct {
	// User is whose rights these are.
	User      string `json:"user"`
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster"`
	// NoAccess: k9w refuses this account here altogether; Reason says why.
	NoAccess bool                   `json:"noAccess,omitempty"`
	Reason   string                 `json:"reason,omitempty"`
	Rules    []kube.ResourceRule    `json:"resourceRules"`
	URLRules []kube.NonResourceRule `json:"nonResourceRules"`
	// Incomplete: the API server could not list every rule.
	Incomplete bool `json:"incomplete,omitempty"`
	// ReadOnly: this server refuses every change, whatever the rules say.
	ReadOnly bool `json:"readOnly,omitempty"`
}

type canIAnswer struct {
	User      string `json:"user"`
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster"`
	Allowed   bool   `json:"allowed"`
	// Reason says why k9w refuses what Kubernetes might allow.
	Reason string `json:"reason,omitempty"`
}

var (
	canIVerb     = regexp.MustCompile(`^([a-z]{1,32}|\*)$`)
	canIResource = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]{0,62})|\*)(/([a-z0-9]{1,63}|\*))?$`)
	canIGroup    = regexp.MustCompile(`^([a-z0-9]([-a-z0-9.]{0,252})|\*)?$`)
)

var readVerbs = []string{"get", "list", "watch"}

// subject is whose rights are asked about.
type subject struct {
	// name is the account.
	name string
	// id is what is impersonated; noAccess says why there is none.
	id       kube.Identity
	noAccess string
}

// subjectOf resolves the account a request asks about. It writes the answer
// and returns false when the caller may not ask.
func (s *Server) subjectOf(w http.ResponseWriter, r *http.Request, caller kube.Identity, user, ns string) (subject, bool) {
	if user == "" || user == caller.Username {
		return subject{name: caller.Username, id: caller}, true
	}
	ev := audit.Event{User: caller.Username, SourceIP: s.sourceIP(r), Action: audit.AccessCheck, Resource: "users", Namespace: ns, Outcome: audit.Denied}
	if kube.CheckUsername(user) == nil && len(user) <= 128 {
		ev.Name = user
	}
	ev.Detail = clusterDetail("", caller.Cluster)
	if caller.Dev || s.accounts == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "this server has no accounts to ask about")
		return subject{}, false
	}
	if !kube.IsSuperAdmin(caller.AccountGroups()) {
		s.record(ev)
		writeError(w, http.StatusForbidden, "admin_required", "only k9w administrators may check another account")
		return subject{}, false
	}
	account, err := s.accounts(r.Context(), user)
	switch {
	case errors.Is(err, ErrNoAccount):
		ev.Outcome = audit.Failure
		s.record(ev)
		writeError(w, http.StatusNotFound, "not_found", "no such account")
		return subject{}, false
	case err != nil:
		s.log.Warn("can-i: cannot read an account", "err", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the accounts cannot be read right now; try again")
		return subject{}, false
	}
	ev.Outcome = audit.Success
	s.record(ev)
	out := subject{name: user}
	if account.Refused != "" {
		out.noAccess = account.Refused
		return out, true
	}
	res, err := s.clusters.Resolve(kube.Identity{Username: user, Groups: slices.Clone(account.Groups), Cluster: caller.Cluster})
	switch {
	case errors.Is(err, clusters.ErrNoAccess):
		out.noAccess = "the access table of this cluster gives the account nothing"
		return out, true
	case err != nil:
		out.noAccess = "the account cannot use this cluster"
		return out, true
	}
	out.id = res.Identity
	// The request is made in the caller's name, with the other account's
	// groups: rights come from the groups alone, and the API server's audit
	// log names the person who really asked.
	out.id.Username = caller.Username
	return out, true
}

// handleCanI is GET /api/cani?namespace=[&user=][&verb=&resource=[&group=&name=]].
func (s *Server) handleCanI(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	q := r.URL.Query()
	ns, user, verb := q.Get("namespace"), q.Get("user"), q.Get("verb")
	if ns != "" && !kube.ValidNamespace(ns) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid namespace")
		return
	}
	if ns == "" && verb == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "a namespace is required")
		return
	}
	// The caller never learns about a namespace protected from them.
	if msg, denied := s.protect.Denied(id, ns); denied {
		s.auditProtected(id, s.clientIP(r), "read", "rbac", ns, "")
		writeError(w, http.StatusForbidden, "namespace_protected", msg)
		return
	}
	var access kube.Access
	if verb != "" {
		access = kube.Access{Verb: verb, Group: q.Get("group"), Namespace: ns, Name: q.Get("name")}
		res := q.Get("resource")
		if !canIVerb.MatchString(verb) || !canIResource.MatchString(res) || !canIGroup.MatchString(access.Group) ||
			access.Name != "" && !kube.ValidName(access.Name) {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid verb, resource, group or name")
			return
		}
		access.Resource, access.Subresource, _ = strings.Cut(res, "/")
	}
	sub, ok := s.subjectOf(w, r, id, user, ns)
	if !ok {
		return
	}
	cluster := id.Cluster
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	// What k9w refuses the account here, whatever Kubernetes says. The account
	// is judged by its own groups, not by the name the request is made in.
	if sub.noAccess == "" {
		if msg, denied := s.protect.Denied(sub.id, ns); denied {
			sub.noAccess = msg
		}
	}
	if verb != "" {
		answer := canIAnswer{User: sub.name, Namespace: ns, Cluster: cluster}
		if sub.noAccess != "" {
			answer.Reason = sub.noAccess
			writeJSON(w, http.StatusOK, answer)
			return
		}
		c, ok := s.subjectClient(w, r, sub)
		if !ok {
			return
		}
		allowed, err := c.Can(r.Context(), access)
		if err != nil {
			s.kubeError(w, r, err)
			return
		}
		answer.Allowed = allowed
		if reason := s.k9wRefuses(sub.id, access); reason != "" && allowed {
			answer.Allowed, answer.Reason = false, reason
		}
		writeJSON(w, http.StatusOK, answer)
		return
	}
	out := canIRules{User: sub.name, Namespace: ns, Cluster: cluster, Rules: []kube.ResourceRule{}, URLRules: []kube.NonResourceRule{}, ReadOnly: s.features().ReadOnly}
	if sub.noAccess != "" {
		out.NoAccess, out.Reason = true, sub.noAccess
		writeJSON(w, http.StatusOK, out)
		return
	}
	c, ok := s.subjectClient(w, r, sub)
	if !ok {
		return
	}
	rules, err := c.Rules(r.Context(), ns)
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	// The evaluation error is not passed on: it can name roles and bindings
	// that the caller may not read.
	out.Incomplete = rules.Incomplete || rules.Error != ""
	out.Rules = append(out.Rules, s.hideProtected(id, rules.Resources)...)
	out.URLRules = append(out.URLRules, rules.NonResources...)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) subjectClient(w http.ResponseWriter, r *http.Request, sub subject) (*kube.Client, bool) {
	c, err := requestScope(r).factory.For(sub.id)
	if err != nil {
		s.log.Warn("no client for identity", "err", err)
		writeError(w, http.StatusForbidden, "forbidden", "no Kubernetes client for this account: it may have groups that are not allowed")
		return nil, false
	}
	return c, true
}

// k9wRefuses says why k9w refuses a request that Kubernetes RBAC allows.
func (s *Server) k9wRefuses(id kube.Identity, a kube.Access) string {
	write := !slices.Contains(readVerbs, a.Verb)
	if s.protect.Applies(id) {
		gvr := kube.GVR{Group: a.Group, Version: "v1", Resource: a.Resource}
		if msg := s.protect.Target(id, gvr, a.Namespace, a.Name, write); msg != "" {
			return msg
		}
	}
	f := s.features()
	core := a.Group == ""
	switch {
	case core && a.Resource == "pods" && a.Subresource == "exec" && !f.Exec:
		return "the shell is off on this server"
	case core && a.Resource == "pods" && a.Subresource == "portforward" && !f.PortForward:
		return portForwardOff
	case write && f.ReadOnly && !(core && a.Resource == "pods" && (a.Subresource == "exec" || a.Subresource == "portforward")):
		return "this server is read-only"
	}
	return ""
}

// hideProtected removes the names of namespaces protected from the caller out
// of the rules that name namespaces; a rule left without a name is dropped.
func (s *Server) hideProtected(caller kube.Identity, rules []kube.ResourceRule) []kube.ResourceRule {
	hide := s.protect.HiddenIn(caller)
	if hide == nil {
		return rules
	}
	var out []kube.ResourceRule
	for _, rule := range rules {
		namesNamespaces := slices.ContainsFunc(rule.Resources, func(res string) bool {
			res, _, _ = strings.Cut(res, "/")
			return res == "namespaces" || res == "projects"
		})
		if namesNamespaces && len(rule.ResourceNames) > 0 {
			rule.ResourceNames = slices.DeleteFunc(slices.Clone(rule.ResourceNames), func(n string) bool { return hide(n, "") })
			if len(rule.ResourceNames) == 0 {
				continue
			}
		}
		out = append(out, rule)
	}
	return out
}
