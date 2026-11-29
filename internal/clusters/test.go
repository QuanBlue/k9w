package clusters

import (
	"context"
	"strings"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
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
	// Error says why OK is false, without credentials.
	Error string `json:"error,omitempty"`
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
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		res.Error = "cannot build a client from these credentials"
		return res
	}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	v, err := cs.Discovery().ServerVersion()
	if err != nil {
		res.Error = shorten("cannot read /version: " + err.Error())
		return res
	}
	res.OK, res.Version = true, v.GitVersion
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
			res.Warnings = append(res.Warnings, shorten("cannot check the permission to impersonate "+resource+": "+err.Error()))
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

func shorten(s string) string {
	const max = 240
	if len(s) > max {
		return s[:max] + "..."
	}
	return s
}
