package clusters

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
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
	// CanImpersonate means the credentials may impersonate users and groups,
	// which k9w needs to act as the signed-in user.
	CanImpersonate bool     `json:"canImpersonate"`
	Warnings       []string `json:"warnings"`
	// Error says why OK is false, without credentials: a short class of failure,
	// never the text the server sent.
	Error string `json:"error,omitempty"`
	// ClusterUID is the UID of the kube-system namespace as these credentials
	// read it ("" when they may not). It tells whether the cluster is the one
	// k9w runs in; it is not part of any answer.
	ClusterUID string `json:"-"`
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

// testCredentials connects, reads /version and checks, with
// SelfSubjectAccessReviews, that the credentials may impersonate users and
// groups.
func testCredentials(ctx context.Context, c Credentials, userAgent string, np *NetPolicy) TestResult {
	res := TestResult{Warnings: []string{}}
	cfg := restConfig(c, userAgent, np)
	cfg.Timeout = testTimeout
	cs, err := kube.NewClientset(cfg)
	if err != nil {
		res.Error = "cannot build a client from these credentials"
		return res
	}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	v, err := cs.Discovery().ServerVersion()
	if err != nil {
		res.Error = "cannot read /version: " + errorClass(err)
		return res
	}
	res.OK, res.Version = true, v.GitVersion
	if ns, err := cs.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{}); err == nil {
		res.ClusterUID = string(ns.UID)
	}
	if c.Insecure {
		res.Warnings = append(res.Warnings, "the connection is not verified (http or skipped TLS verification); credentials can be read or forged on the way")
	}
	if c.CAData == "" && !c.SkipTLS && strings.HasPrefix(c.Server, "https") {
		res.Warnings = append(res.Warnings, "no CA given: the server certificate is checked against the system roots")
	}
	can := true
	for _, resource := range []string{"users", "groups"} {
		ok, err := canDo(ctx, cs, "impersonate", resource)
		if err != nil {
			res.Warnings = append(res.Warnings, "cannot check the permission to impersonate "+resource+": "+errorClass(err))
			can = false
			continue
		}
		if !ok {
			res.Warnings = append(res.Warnings, "these credentials may not impersonate "+resource+"; users will get errors on this cluster until the credentials get the impersonate verb")
			can = false
		}
	}
	res.CanImpersonate = can
	return res
}

func canDo(ctx context.Context, cs kubernetes.Interface, verb, resource string) (bool, error) {
	r, err := cs.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authv1.SelfSubjectAccessReview{
		Spec: authv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authv1.ResourceAttributes{Verb: verb, Resource: resource}},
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
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout(), strings.Contains(low, "connection refused"):
		// One class for "closed" and "filtered": telling them apart would make a
		// test a port scan of the addresses the policy allows.
		return "cannot reach the server (refused, or no answer in time)"
	case strings.Contains(low, "x509"), strings.Contains(low, "certificate"):
		return "the server certificate is not trusted"
	case strings.Contains(low, "tls"), strings.Contains(low, "http: server gave http response"):
		return "the TLS handshake failed"
	case strings.Contains(low, "no such host"), strings.Contains(low, "server misbehaving"):
		return "the host name does not resolve"
	}
	return "cannot reach the server"
}
