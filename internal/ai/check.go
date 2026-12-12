package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Probe sends the connectivity request of `k9w ai check` and of the admin
// console's check button: one tiny question, no tools.
func Probe(ctx context.Context, prov Provider, m *ModelConfig) (*Response, error) {
	resp, err := prov.Complete(ctx, Request{
		Model:     m.ID,
		Effort:    m.Effort,
		System:    "You are a connectivity check.",
		Messages:  []Message{{Role: RoleUser, Text: "Reply with the single word: ok"}},
		MaxTokens: 256,
	}, nil)
	if err == nil && resp == nil {
		err = errors.New("ai: provider returned nothing")
	}
	return resp, err
}

// ProbeError phrases a failed probe for the admin console from the class of
// the error alone: HTTP status, timeout, name resolution, connection. It never
// includes the provider's own message or response body, which may quote the
// key.
func ProbeError(err error, timeout time.Duration) string {
	// One answer for every failure before a server answered (ai-9 of assessment
	// 1): refused, no answer, a name that does not resolve and a failed TLS
	// handshake look the same, so a probe does not map open ports.
	unreachable := "network: cannot reach the provider: refused, no answer in time, the name does not resolve, or it is not a TLS server"
	if timeout > 0 {
		unreachable = fmt.Sprintf("network: cannot reach the provider: refused, no answer within %s, the name does not resolve, or it is not a TLS server", timeout)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return unreachable
	}
	var pe *ProviderError
	if !errors.As(err, &pe) {
		return "the provider returned an unexpected answer"
	}
	status := ""
	if pe.Status != 0 {
		status = " (" + strings.TrimSpace(fmt.Sprintf("HTTP %d %s", pe.Status, http.StatusText(pe.Status))) + ")"
	}
	low := strings.ToLower(pe.Message)
	switch pe.Code {
	case "auth":
		return "auth" + status + ": the provider refused the key"
	case "not_found":
		return "not_found" + status + ": unknown model or wrong base URL"
	case "rate_limited":
		return "rate_limited" + status + ": the provider asks to slow down or the quota is used up"
	case "overloaded":
		return "overloaded" + status + ": the provider has a problem; try again later"
	case "bad_request":
		return "bad_request" + status + ": the provider refused the request (model id, effort or max tokens)"
	case "timeout":
		return "timeout" + status + ": the provider did not answer in time"
	case "network":
		switch {
		case strings.Contains(low, "ssrf protection"):
			return "network: the address is refused by the network policy (SSRF protection); see --ai-allow-cidrs and --ai-deny-cidrs"
		case strings.Contains(low, "x509"), strings.Contains(low, "certificate"):
			return "tls: the provider's certificate is not trusted"
		}
		return unreachable
	case "protocol":
		return "protocol: the provider's answer was not understood"
	}
	return "error" + status
}
