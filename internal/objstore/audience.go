package objstore

// The web identity token goes to the STS endpoint. A token that the cluster's
// API server accepts would work there as k9w's ServiceAccount, so its
// audience is checked before it is sent (and when k9w starts).

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

// APITokenFile is where the kubelet mounts the token of the pod's own
// ServiceAccount: its audiences are those of the API server.
const APITokenFile = "/var/run/secrets/kubernetes.io/serviceaccount/token"

// The default API audiences of common distributions; the chart refuses the
// same ones (k9w.checkAudience).
var apiAudienceRE = regexp.MustCompile(`^(https?://)?kubernetes(\.default(\.svc(\.[a-z0-9.-]+)?)?)?\.?(:[0-9]+)?(/.*)?$`)

type jwtClaims struct {
	Issuer   string
	Audience []string
}

// claimsOf reads the claims of a JWT without verifying it. ok is false for
// anything that is not a JWT (it cannot be a ServiceAccount token).
func claimsOf(token []byte) (c jwtClaims, ok bool) {
	parts := strings.Split(strings.TrimSpace(string(token)), ".")
	if len(parts) != 3 {
		return c, false
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return c, false
	}
	var raw struct {
		Iss string          `json:"iss"`
		Aud json.RawMessage `json:"aud"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return c, false
	}
	c.Issuer = raw.Iss
	var one string
	if json.Unmarshal(raw.Aud, &one) == nil {
		if one != "" {
			c.Audience = []string{one}
		}
	} else if len(raw.Aud) > 0 && json.Unmarshal(raw.Aud, &c.Audience) != nil {
		return c, false
	}
	return c, true
}

func normalAudience(a string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(a)), "/")
}

// CheckTokenAudience refuses a web identity token that an API server accepts:
// one without an audience, or with a default audience of Kubernetes, the
// issuer of the token itself (the default of --api-audiences), one of
// declared (the operator's --api-audiences) or one that apiToken, the token of
// the pod's own ServiceAccount, carries too (nil: not in a pod). Something
// that is not a JWT passes. The error never holds the token.
func CheckTokenAudience(token, apiToken []byte, declared []string) error {
	c, ok := claimsOf(token)
	if !ok {
		return nil
	}
	if len(c.Audience) == 0 {
		return errors.New("objstore: web identity: the token has no audience, so the API server accepts it; project a token for your identity provider (sts.amazonaws.com on AWS)")
	}
	refused := []string{c.Issuer}
	refused = append(refused, declared...)
	if api, ok := claimsOf(apiToken); ok {
		refused = append(refused, api.Issuer)
		refused = append(refused, api.Audience...)
	}
	for i := range refused {
		refused[i] = normalAudience(refused[i])
	}
	for _, aud := range c.Audience {
		a := normalAudience(aud)
		if a == "" || a == "api" || a == "k3s" || a == "rke2" || apiAudienceRE.MatchString(a) ||
			strings.HasPrefix(a, "https://container.googleapis.com/") || slices.Contains(refused, a) {
			return fmt.Errorf("objstore: web identity: the audience %q of the token is one of the Kubernetes API server: whoever receives it at the STS endpoint could use it against the cluster as k9w. Use the audience of your identity provider (sts.amazonaws.com on AWS)", clean(aud, 200))
		}
	}
	return nil
}

// CheckTokenFileAudience runs CheckTokenAudience on the token in tokenFile,
// with the pod's own token when there is one (apiTokenFile "" means
// APITokenFile). A token file that cannot be read passes: the exchange, which
// reads it again, reports that.
func CheckTokenFileAudience(tokenFile, apiTokenFile string, declared []string) error {
	tok, err := os.ReadFile(tokenFile)
	if err != nil {
		return nil
	}
	return CheckTokenAudience(tok, readAPIToken(apiTokenFile), declared)
}

func readAPIToken(path string) []byte {
	if path == "" {
		path = APITokenFile
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return b
}
