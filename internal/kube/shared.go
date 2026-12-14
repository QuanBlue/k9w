package kube

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
)

// Shared-identity mode. A joined cluster whose credential may not impersonate
// (a view-only kubeconfig, say) is served with that credential's own identity
// for every account: no Impersonate-* header leaves, so Kubernetes sees one user
// and can no longer tell the accounts apart. k9w then enforces each account's
// role itself, here, in the transport of every client the factory hands out:
// each request is turned into RBAC attributes (verb, group, resource,
// subresource, namespace, name) and checked against the rules of the k9w roles
// the account holds (sharedrules.go), before it leaves. A request the role does
// not allow gets a 403 that never reached the cluster. SelfSubjectAccessReviews
// and SelfSubjectRulesReviews are answered here from the same rules, so every
// "can I" of k9w (the UI's hints, the write gate, can-i) speaks of the account,
// not of the kubeconfig. Kubernetes still checks every request that leaves
// against the kubeconfig's rights: the account gets at most the lower of the two.
//
// Every request path goes through For (REST lists and writes, watches, logs,
// exec, port-forward, the assistant's tools, the overview), so this one check
// covers them all; there is no other client of an account.

// ErrSharedDenied is wrapped by the error of a refused upgrade (exec, attach,
// port-forward): a refused plain request gets a 403 response instead.
var ErrSharedDenied = errors.New("kube: refused by k9w (shared identity)")

// SetShared switches the factory to shared-identity mode (on) or back to
// impersonation. Clients made in the other mode are dropped. onRefused, when not
// nil, is called (in a goroutine) when the cluster refuses a write that k9w let
// through: the credential's rights may have dropped (the ceiling is checked again).
func (f *Factory) SetShared(on bool, onRefused func()) {
	if f.dev {
		return
	}
	f.sharedMu.Lock()
	f.onRefused = onRefused
	f.sharedMu.Unlock()
	if f.shared.Swap(on) != on && f.cache != nil {
		f.cache.clear()
	}
}

// Shared reports whether the factory serves accounts with its own identity.
func (f *Factory) Shared() bool { return f.shared.Load() }

func (f *Factory) refused() {
	f.sharedMu.Lock()
	fn := f.onRefused
	f.sharedMu.Unlock()
	if fn != nil {
		go fn()
	}
}

// sharedFor is For in shared-identity mode: every group must be a k9w role group
// (the access table's; nothing else can be enforced here), and the client
// enforces them.
func (f *Factory) sharedFor(id Identity) (*Client, error) {
	pol, err := sharedPolicyOf(id)
	if err != nil {
		return nil, err
	}
	key := "shared|" + id.Key()
	if c, ok := f.cache.get(key); ok {
		return c, nil
	}
	cfg := rest.CopyConfig(f.base)
	if cfg.Impersonate.UserName != "" || len(cfg.Impersonate.Groups) > 0 || len(cfg.Impersonate.Extra) > 0 || cfg.Impersonate.UID != "" {
		return nil, ErrInvalidIdentity
	}
	base, _, err := rest.DefaultServerUrlFor(cfg)
	if err != nil {
		return nil, err
	}
	prefix := strings.TrimSuffix(base.Path, "/")
	inner := cfg.WrapTransport
	cfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		if inner != nil {
			rt = inner(rt)
		}
		// noteGuard without a note: it only takes the subject out of a 403.
		return &noteGuard{next: &sharedGuard{next: rt, pol: pol, prefix: prefix, refused: f.refused}}
	}
	c, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	return f.cache.add(key, c), nil
}

// SharedPolicy is what a shared-identity client lets an account do: a role on
// the whole cluster and roles in namespaces.
type SharedPolicy struct {
	Account string
	Wide    Level
	NS      map[string]Level
}

// sharedPolicyOf reads the policy of an identity from its role groups.
func sharedPolicyOf(id Identity) (SharedPolicy, error) {
	if err := checkUsername(id.Username); err != nil {
		return SharedPolicy{}, err
	}
	p := SharedPolicy{Account: id.Username, NS: map[string]Level{}}
	for _, g := range id.Groups {
		if err := checkGroupName(g); err != nil {
			return SharedPolicy{}, err
		}
		switch g {
		case "k9w:viewer":
			p.Wide = max(p.Wide, LevelViewer)
		case "k9w:editor":
			p.Wide = max(p.Wide, LevelEditor)
		case ClusterAdminGroup:
			p.Wide = max(p.Wide, LevelClusterAdmin)
		case "k9w:admin":
			p.Wide = max(p.Wide, LevelFull)
		default:
			ns, role, ok := ParseNSGroup(g)
			if !ok {
				// A custom group: its rights live in the cluster's bindings, which a
				// shared identity does not have. Refused, never let through.
				return SharedPolicy{}, fmt.Errorf("%w: group %q cannot be enforced with a shared identity", ErrInvalidIdentity, g)
			}
			p.NS[ns] = max(p.NS[ns], levelOfRole(role))
		}
	}
	return p, nil
}

func levelOfRole(role string) Level {
	switch role {
	case "viewer":
		return LevelViewer
	case "editor":
		return LevelEditor
	case "admin":
		return LevelAdmin
	}
	return LevelNone
}

// Allows reports whether the policy lets the request a through.
func (p SharedPolicy) Allows(a Attributes) bool {
	if a.NonResource {
		return p.Wide == LevelFull || (a.Verb == "get" || a.Verb == "head") && publicPath(a.Path)
	}
	if RulesAllow(RoleRules(p.Wide), a) {
		return true
	}
	if a.Namespace != "" {
		if l, ok := p.NS[a.Namespace]; ok && RulesAllow(RoleRules(l), a) {
			return true
		}
	}
	return false
}

// Rules are the rules of the policy in namespace ns, as a rules review answers.
func (p SharedPolicy) Rules(ns string) ([]ResourceRule, []NonResourceRule) {
	rules := RoleRules(p.Wide)
	if l, ok := p.NS[ns]; ok && ns != "" {
		rules = append(rules, RoleRules(l)...)
	}
	if rules == nil {
		rules = []ResourceRule{}
	}
	urls := []NonResourceRule{{Verbs: []string{"get"}, NonResourceURLs: slices.Clone(publicPaths)}}
	if p.Wide == LevelFull {
		urls = append(urls, NonResourceRule{Verbs: []string{"*"}, NonResourceURLs: []string{"*"}})
	}
	return rules, urls
}

// publicPaths are the URLs every authenticated user may read (system:discovery,
// system:public-info-viewer).
var publicPaths = []string{"/api", "/api/*", "/apis", "/apis/*", "/healthz", "/livez", "/readyz", "/version", "/version/", "/openapi", "/openapi/*"}

func publicPath(p string) bool {
	for _, pp := range publicPaths {
		if base, ok := strings.CutSuffix(pp, "*"); ok {
			if strings.HasPrefix(p, base) {
				return true
			}
		} else if p == pp {
			return true
		}
	}
	return strings.HasPrefix(p, "/healthz/") || strings.HasPrefix(p, "/livez/") || strings.HasPrefix(p, "/readyz/")
}

// connectVerbsCreate are the subresources that open a stream into a pod: they
// are checked as "create" whatever the method (the API server does the same for
// a WebSocket upgrade since 1.30).
var connectVerbsCreate = []string{"exec", "attach", "portforward"}

// namespaceSubresources are what follows /namespaces/<name>/ that is not a resource.
var namespaceSubresources = []string{"status", "finalize"}

// RequestAttributes turns a request to the API server into RBAC attributes, as
// the API server's request info does. prefix is the path of the server URL (a
// proxy may serve the API under a path). ok is false for a request that cannot
// be read: it is refused.
func RequestAttributes(method string, u *url.URL, prefix string) (Attributes, bool) {
	if u.RawPath != "" && u.RawPath != u.EscapedPath() || strings.Contains(u.Path, "//") || strings.Contains(u.Path, "/../") || strings.HasSuffix(u.Path, "/..") || strings.Contains(u.Path, "/./") {
		return Attributes{}, false
	}
	if u.RawPath != "" && strings.Contains(strings.ToLower(u.RawPath), "%2f") {
		return Attributes{}, false
	}
	p, found := strings.CutPrefix(u.Path, prefix)
	if !found || !strings.HasPrefix(p, "/") && p != "" {
		return Attributes{}, false
	}
	if p == "" {
		p = "/"
	}
	verb := ""
	switch method {
	case http.MethodGet, http.MethodHead:
		verb = "get"
	case http.MethodPost:
		verb = "create"
	case http.MethodPut:
		verb = "update"
	case http.MethodPatch:
		verb = "patch"
	case http.MethodDelete:
		verb = "delete"
	default:
		return Attributes{}, false
	}
	segs := strings.Split(strings.Trim(p, "/"), "/")
	var a Attributes
	var rest []string
	switch {
	case len(segs) >= 3 && segs[0] == "api" && len(segs) > 2:
		a.Group, rest = "", segs[2:]
	case len(segs) >= 4 && segs[0] == "apis":
		a.Group, rest = segs[1], segs[3:]
	default:
		// Not a resource: discovery, /version, /openapi, the health URLs.
		if method != http.MethodGet && method != http.MethodHead {
			verb = strings.ToLower(method)
		}
		return Attributes{NonResource: true, Path: p, Verb: verb}, true
	}
	watch := false
	if rest[0] == "watch" {
		watch, rest = true, rest[1:]
		if len(rest) == 0 {
			return Attributes{}, false
		}
	}
	if w := u.Query().Get("watch"); w != "" {
		if b, err := strconv.ParseBool(w); err == nil && b {
			watch = true
		}
	}
	if rest[0] == "namespaces" && len(rest) >= 2 {
		a.Namespace = rest[1]
		if len(rest) == 2 || slices.Contains(namespaceSubresources, rest[2]) {
			// The namespace object itself, or its status or finalize.
			a.Resource, a.Name = "namespaces", rest[1]
			if len(rest) >= 3 {
				a.Subresource = rest[2]
			}
			if len(rest) > 3 {
				return Attributes{}, false
			}
		} else {
			rest = rest[2:]
		}
	}
	if a.Resource == "" {
		a.Resource = rest[0]
		if len(rest) >= 2 {
			a.Name = rest[1]
		}
		if len(rest) >= 3 {
			a.Subresource = rest[2]
		}
		// Only a proxy subresource carries a path after it.
		if len(rest) > 3 && a.Subresource != "proxy" {
			return Attributes{}, false
		}
	}
	for _, s := range []string{a.Namespace, a.Resource, a.Name, a.Subresource} {
		if strings.ContainsAny(s, "\x00") {
			return Attributes{}, false
		}
	}
	if a.Namespace != "" && !ValidNamespace(a.Namespace) || a.Resource == "" {
		return Attributes{}, false
	}
	switch {
	case slices.Contains(connectVerbsCreate, a.Subresource) && a.Name != "":
		verb = "create"
	case verb == "get" && watch:
		verb = "watch"
	case verb == "get" && a.Name == "":
		verb = "list"
	case verb == "delete" && a.Name == "":
		verb = "deletecollection"
	}
	if watch && verb != "watch" {
		return Attributes{}, false
	}
	a.Verb = verb
	return a, true
}

// sharedGuard is the transport of a shared-identity client.
type sharedGuard struct {
	next    http.RoundTripper
	pol     SharedPolicy
	prefix  string
	refused func()
}

// maxReviewBody bounds the body of an access or rules review sent by k9w.
const maxReviewBody = 64 << 10

func (g *sharedGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	for k := range req.Header {
		if strings.HasPrefix(http.CanonicalHeaderKey(k), "Impersonate-") {
			closeBody(req)
			return nil, ErrImpersonationHeaders
		}
	}
	a, ok := RequestAttributes(req.Method, req.URL, g.prefix)
	if !ok {
		closeBody(req)
		return g.deny(req, Attributes{}, "the request cannot be read")
	}
	if !a.NonResource && a.Group == "authorization.k8s.io" && a.Verb == "create" && a.Namespace == "" && a.Name == "" && a.Subresource == "" {
		switch a.Resource {
		case "selfsubjectaccessreviews":
			return g.accessReview(req)
		case "selfsubjectrulesreviews":
			return g.rulesReview(req)
		}
	}
	if !g.pol.Allows(a) {
		closeBody(req)
		return g.deny(req, a, "")
	}
	resp, err := g.next.RoundTrip(req)
	if err == nil && resp.StatusCode == http.StatusForbidden && !a.NonResource && !slices.Contains(readVerbs, a.Verb) && g.refused != nil {
		// k9w allowed it, the cluster did not: the credential may have lost rights.
		g.refused()
	}
	return resp, err
}

func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}

func upgrade(req *http.Request) bool {
	return req.Header.Get("Upgrade") != "" || strings.Contains(strings.ToLower(req.Header.Get("Connection")), "upgrade")
}

// deny answers a 403 that never reached the cluster.
func (g *sharedGuard) deny(req *http.Request, a Attributes, why string) (*http.Response, error) {
	msg := deniedMessage(g.pol.Account, a, why)
	res := a.Resource
	if a.Subresource != "" {
		res += "/" + a.Subresource
	}
	// A stream (exec, attach, port-forward; any upgrade) gets an error: its
	// executors take any response as a connection made. So does a request that
	// cannot be read.
	if upgrade(req) || slices.Contains(connectVerbsCreate, a.Subresource) || why != "" {
		return nil, fmt.Errorf("%w: %w", ErrSharedDenied, apierrors.NewForbidden(schema.GroupResource{Group: a.Group, Resource: res}, a.Name, errors.New(msg)))
	}
	st := map[string]any{
		"kind": "Status", "apiVersion": "v1", "metadata": map[string]any{}, "status": "Failure",
		"message": msg, "reason": "Forbidden", "code": http.StatusForbidden,
		"details": map[string]any{"name": a.Name, "group": a.Group, "kind": res},
	}
	return jsonResponse(req, http.StatusForbidden, st)
}

func deniedMessage(account string, a Attributes, why string) string {
	if why != "" {
		return "k9w refuses this request for " + strconv.Quote(account) + ": " + why + " (shared identity)"
	}
	if a.NonResource {
		return fmt.Sprintf("k9w account %q cannot %s path %q (shared identity: k9w enforces the access table)", account, a.Verb, a.Path)
	}
	res := a.Resource
	if a.Subresource != "" {
		res += "/" + a.Subresource
	}
	where := "at the cluster scope"
	if a.Namespace != "" {
		where = "in the namespace " + strconv.Quote(a.Namespace)
	}
	return fmt.Sprintf("k9w account %q cannot %s resource %q in API group %q %s (shared identity: k9w enforces the access table)", account, a.Verb, res, a.Group, where)
}

func jsonResponse(req *http.Request, code int, v any) (*http.Response, error) {
	b, err := jsonMarshal(v)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		Status: strconv.Itoa(code) + " " + http.StatusText(code), StatusCode: code,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:        http.Header{"Content-Type": {"application/json"}},
		Body:          io.NopCloser(bytes.NewReader(b)),
		ContentLength: int64(len(b)), Request: req,
	}, nil
}

func readReview(req *http.Request, v any) error {
	if req.Body == nil {
		return errors.New("no body")
	}
	defer req.Body.Close()
	b, err := io.ReadAll(io.LimitReader(req.Body, maxReviewBody+1))
	if err != nil {
		return err
	}
	if len(b) > maxReviewBody {
		return errors.New("review too large")
	}
	return json.Unmarshal(b, v)
}

// accessReview answers a SelfSubjectAccessReview from the policy.
func (g *sharedGuard) accessReview(req *http.Request) (*http.Response, error) {
	var in struct {
		Spec struct {
			ResourceAttributes *struct {
				Namespace   string `json:"namespace"`
				Verb        string `json:"verb"`
				Group       string `json:"group"`
				Resource    string `json:"resource"`
				Subresource string `json:"subresource"`
				Name        string `json:"name"`
			} `json:"resourceAttributes"`
			NonResourceAttributes *struct {
				Path string `json:"path"`
				Verb string `json:"verb"`
			} `json:"nonResourceAttributes"`
		} `json:"spec"`
	}
	if err := readReview(req, &in); err != nil {
		return jsonResponse(req, http.StatusBadRequest, map[string]any{"kind": "Status", "apiVersion": "v1", "status": "Failure", "reason": "BadRequest", "code": 400, "message": "k9w: cannot read the access review"})
	}
	var a Attributes
	switch {
	case in.Spec.ResourceAttributes != nil:
		r := in.Spec.ResourceAttributes
		a = Attributes{Verb: r.Verb, Group: r.Group, Resource: r.Resource, Subresource: r.Subresource, Namespace: r.Namespace, Name: r.Name}
		if a.Resource == "namespaces" && a.Namespace == "" && a.Name != "" {
			a.Namespace = a.Name // a namespace's own object, as the request info sees it
		}
	case in.Spec.NonResourceAttributes != nil:
		a = Attributes{NonResource: true, Path: in.Spec.NonResourceAttributes.Path, Verb: in.Spec.NonResourceAttributes.Verb}
	}
	allowed := a.Verb != "" && a.Verb != "*" && a.Resource != "*" && g.pol.Allows(a)
	reason := ""
	if allowed {
		reason = "k9w: allowed by the account's role (shared identity)"
	}
	return jsonResponse(req, http.StatusCreated, map[string]any{
		"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview", "metadata": map[string]any{},
		"spec": in.Spec, "status": map[string]any{"allowed": allowed, "reason": reason},
	})
}

// rulesReview answers a SelfSubjectRulesReview from the policy.
func (g *sharedGuard) rulesReview(req *http.Request) (*http.Response, error) {
	var in struct {
		Spec struct {
			Namespace string `json:"namespace"`
		} `json:"spec"`
	}
	if err := readReview(req, &in); err != nil || in.Spec.Namespace != "" && !ValidNamespace(in.Spec.Namespace) {
		return jsonResponse(req, http.StatusBadRequest, map[string]any{"kind": "Status", "apiVersion": "v1", "status": "Failure", "reason": "BadRequest", "code": 400, "message": "k9w: cannot read the rules review"})
	}
	rules, urls := g.pol.Rules(in.Spec.Namespace)
	return jsonResponse(req, http.StatusCreated, map[string]any{
		"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectRulesReview", "metadata": map[string]any{},
		"spec":   in.Spec,
		"status": map[string]any{"resourceRules": rules, "nonResourceRules": urls, "incomplete": false},
	})
}
