package clusters

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
)

// TestResult is the outcome of a connection test.
type TestResult struct {
	// OK means the API server answered /version with these credentials.
	OK      bool   `json:"ok"`
	Version string `json:"version,omitempty"`
	// CanImpersonate means the credentials may impersonate what k9w sends: the
	// install user (kube.InstallUser), its k9w.io/user extra and k9w's groups.
	CanImpersonate bool `json:"canImpersonate"`
	// ImpersonatesAnyUser means the credentials may impersonate other users too
	// (system:kube-controller-manager was asked): whoever holds them is as good as
	// cluster admin. The current manifest limits users to the install user.
	ImpersonatesAnyUser bool     `json:"impersonatesAnyUser"`
	Warnings            []string `json:"warnings"`
	// Mode is how k9w would serve the cluster: "impersonation", or "shared"
	// (the credential may not impersonate: every user is sent as its own
	// identity, see ceiling.go); "" when it could not be told. Ceiling is what
	// the credential can back, in shared-identity mode.
	Mode    string   `json:"mode,omitempty"`
	Ceiling *Ceiling `json:"ceiling,omitempty"`
	// Error says why OK is false, without credentials: a short class of failure,
	// never the text the server sent.
	Error string `json:"error,omitempty"`
	// ClusterUID is the UID of the kube-system namespace as these credentials
	// read it ("" when they may not). It tells whether the cluster is the one
	// k9w runs in; it is not part of any answer.
	ClusterUID string `json:"-"`
	// ServerCerts are the certificates the server presented (leaf first), read
	// without trusting them: they tell whether the cluster is the one k9w runs
	// in (home.go).
	ServerCerts []*x509.Certificate `json:"-"`
	// refused is 401 or 403 when the API server refused the credential (0
	// otherwise): a stored cluster then drops its ceiling (markRefused).
	refused int
}

const testTimeout = 10 * time.Second

// restConfig is the client configuration of a remote cluster.
func restConfig(c Credentials, userAgent string, np *NetPolicy) *rest.Config {
	cfg := &rest.Config{
		Host:        c.Server,
		BearerToken: c.Token,
		UserAgent:   userAgent,
		TLSClientConfig: rest.TLSClientConfig{
			CAData: []byte(c.CAData), CertData: []byte(c.ClientCert), KeyData: []byte(c.ClientKey),
			ServerName: c.TLSServerName, Insecure: c.SkipTLS,
		},
	}
	// Every connection goes through the network policy (nil: the strictest).
	np.Apply(cfg)
	return cfg
}

var newTestClientset = kube.NewClientset

// testCredentials connects, reads /version and checks, with
// SelfSubjectAccessReviews, what the credentials may impersonate (see
// checkImpersonation). installUser is the user k9w impersonates.
func testCredentials(ctx context.Context, c Credentials, userAgent string, np *NetPolicy, installUser string) TestResult {
	res := TestResult{Warnings: []string{}}
	cfg := restConfig(c, userAgent, np)
	cfg.Timeout = testTimeout
	cs, err := newTestClientset(cfg)
	if err != nil {
		res.Error = "cannot build a client from these credentials"
		return res
	}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	v, err := cs.Discovery().ServerVersion()
	if err != nil {
		res.Error = "cannot read /version: " + errorClass(err)
		res.refused = refusedCode(err)
		return res
	}
	res.OK, res.Version = true, v.GitVersion
	if ns, err := cs.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{}); err == nil {
		res.ClusterUID = string(ns.UID)
	}
	res.ServerCerts = serverChain(ctx, c.Server, c.TLSServerName, np.DialContext)
	if c.Insecure {
		res.Warnings = append(res.Warnings, "the connection is not verified (http or skipped TLS verification); credentials can be read or forged on the way")
	}
	if c.CAData == "" && !c.SkipTLS && strings.HasPrefix(c.Server, "https") {
		res.Warnings = append(res.Warnings, "no CA given: the server certificate is checked against the system roots")
	}
	res.CanImpersonate, res.ImpersonatesAnyUser, res.Warnings = checkImpersonation(ctx, cs, installUser, "these credentials", res.Warnings)
	return res
}

// probeUser is a built-in user that kubeadm and kind bind to strong roles (all
// Secrets, ServiceAccount tokens): credentials that may impersonate it are as
// good as cluster admin.
const probeUser = "system:kube-controller-manager"

// checkImpersonation asks, with SelfSubjectAccessReviews of cs, whether the
// credentials may impersonate what k9w sends (the install user, the
// k9w.io/user extra, one of k9w's role groups) and whether they may impersonate
// another user as well (wide). who names the credentials in the warnings.
func checkImpersonation(ctx context.Context, cs kubernetes.Interface, installUser, who string, warnings []string) (can, wide bool, out []string) {
	can = true
	ask := func(what string, a authv1.ResourceAttributes) bool {
		ok, err := allowed(ctx, cs, a)
		if err != nil {
			warnings = append(warnings, "cannot check the permission to impersonate "+what+": "+errorClass(err))
			can = false
			return false
		}
		return ok
	}
	if !ask("the user "+installUser, authv1.ResourceAttributes{Verb: "impersonate", Resource: "users", Name: installUser}) {
		if can {
			warnings = append(warnings, who+" may not impersonate the user "+installUser+"; users get errors on this cluster until the manifest is applied")
		}
		can = false
	}
	if !ask("the extra "+kube.UserExtraKey, authv1.ResourceAttributes{Verb: "impersonate", Group: "authentication.k8s.io", Resource: "userextras", Subresource: kube.UserExtraKey}) {
		if can {
			warnings = append(warnings, who+" may not impersonate the extra "+kube.UserExtraKey+" (the k9w username); users get errors on this cluster until the manifest is applied")
		}
		can = false
	}
	group := false
	for _, g := range append([]string{""}, kube.RoleGroups...) {
		if ask("groups", authv1.ResourceAttributes{Verb: "impersonate", Resource: "groups", Name: g}) {
			group = true
			break
		}
	}
	if !group {
		warnings = append(warnings, who+" may not impersonate k9w's groups; users get errors on this cluster until the manifest is applied")
		can = false
	}
	if ok, err := allowed(ctx, cs, authv1.ResourceAttributes{Verb: "impersonate", Resource: "users", Name: probeUser}); err == nil && ok {
		wide = true
		warnings = append(warnings, who+" may impersonate any user ("+probeUser+", for example), so whoever holds them is as good as cluster admin: limit the impersonate rule on users to "+installUser+" (apply the current RBAC manifest)")
	}
	return can, wide, warnings
}

func allowed(ctx context.Context, cs kubernetes.Interface, a authv1.ResourceAttributes) (bool, error) {
	r, err := cs.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authv1.SelfSubjectAccessReview{
		Spec: authv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &a},
	}, metav1.CreateOptions{})
	if err != nil {
		return false, err
	}
	return r.Status.Allowed, nil
}

// errorClass names what went wrong with a request to an API server in a few
// words: a class and, where there is one, the HTTP status. It never quotes the
// error, because the text of a failed request can carry what the server sent
// (up to a whole response body), and a test is a way to make k9w send a request
// to an address the admin chose.
func errorClass(err error) string {
	var st apierrors.APIStatus
	var ne net.Error
	low := strings.ToLower(err.Error())
	switch {
	case IsBlocked(err):
		// The text of the policy names the address that was refused and the
		// rule, and nothing the server sent.
		return err.Error()
	case errors.As(err, &st):
		code := int(st.Status().Code)
		switch {
		case code == http.StatusUnauthorized || code == http.StatusForbidden:
			return fmt.Sprintf("the credentials were refused (HTTP %d)", code)
		case code == http.StatusNotFound:
			return "not found (HTTP 404); is this a Kubernetes API server?"
		case code == http.StatusTooManyRequests:
			return "the server asks to slow down (HTTP 429)"
		case code >= 500:
			return fmt.Sprintf("the server has a problem (HTTP %d)", code)
		case code > 0:
			return fmt.Sprintf("the server refused the request (HTTP %d)", code)
		}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return Unreachable
	case strings.Contains(low, "x509"), strings.Contains(low, "certificate"):
		// A TLS server answered: the address was reached.
		return "the server certificate is not trusted"
	}
	return Unreachable
}

// Unreachable is the one answer for every failure before a TLS server
// answered: refused, no answer in time, a name that does not resolve, a server
// that does not speak TLS (authz-8 of assessment 1). Telling them apart would
// make a test a port scan of the addresses the policy allows.
const Unreachable = "cannot reach the server: refused, no answer in time, the name does not resolve, or it is not a TLS server"

// withMode adds the mode and the ceiling to a test result. In shared-identity
// mode the warnings that the credential may not impersonate are replaced by
// what that mode means.
func (res *TestResult) withMode(st *sharedState) {
	if st == nil {
		return
	}
	res.Mode = st.mode
	if !st.shared() {
		return
	}
	res.Ceiling = cloneCeiling(st.ceiling)
	res.Warnings = slices.DeleteFunc(res.Warnings, func(w string) bool {
		return strings.Contains(w, "may not impersonate") && strings.Contains(w, "until the manifest is applied")
	})
	res.Warnings = append(res.Warnings, SharedAuditNote)
	if c := st.ceiling; c != nil && !c.Known {
		res.Warnings = append(res.Warnings, "the kubeconfig's rights could not be read ("+c.Error+"): nobody has access until they are")
	}
}
