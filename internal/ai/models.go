package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
)

// Bounds of a model listing.
const (
	// ModelsTimeout bounds one listing.
	ModelsTimeout = 10 * time.Second
	// MaxListedModels caps the entries returned.
	MaxListedModels = 500
	maxModelsBody   = 4 << 20
)

// ListedModel is one entry of a provider's model list.
type ListedModel struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
}

// ModelsError is a failed listing; its message is safe to show (never a key).
type ModelsError struct {
	// Invalid marks a request that is wrong in itself (type, base URL), as
	// opposed to a provider that did not answer well.
	Invalid bool
	Message string
}

func (e *ModelsError) Error() string { return e.Message }

// ListModels asks a provider for its models: GET {base}/models for openai and
// openai-compatible, GET {base}/v1/models with the Anthropic headers for
// anthropic. key may be empty (local servers). hc nil means a default client;
// redirects are never followed. The result is sorted by id, de-duplicated and
// capped at MaxListedModels.
func ListModels(ctx context.Context, typ, baseURL string, allowInsecure bool, key string, hc *http.Client) ([]ListedModel, error) {
	invalid := func(format string, args ...any) error {
		return &ModelsError{Invalid: true, Message: fmt.Sprintf(format, args...)}
	}
	switch typ {
	case "anthropic":
		if baseURL == "" {
			baseURL = anthropicDefaultBase
		}
		if key == "" {
			return nil, invalid("an API key is required to list the Anthropic models")
		}
	case "openai":
		if baseURL == "" {
			baseURL = openAIDefaultBase
		}
	case TypeOpenAICompatible:
		if baseURL == "" {
			return nil, invalid("the base URL is required")
		}
	default:
		return nil, invalid("type must be anthropic, openai or openai-compatible")
	}
	if err := checkBaseURL(baseURL, allowInsecure); err != nil {
		return nil, invalid("base URL: %s", err)
	}
	url := strings.TrimRight(baseURL, "/") + "/models"
	if typ == "anthropic" {
		url = strings.TrimRight(baseURL, "/") + "/v1/models?limit=1000"
	}
	if hc == nil {
		hc = newStreamClient()
	} else {
		hc = noRedirects(hc)
	}
	ctx, cancel := context.WithTimeout(ctx, ModelsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, invalid("base URL: not a valid URL")
	}
	req.Header.Set("accept", "application/json")
	if typ == "anthropic" {
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", anthropicVersion)
	} else if key != "" {
		req.Header.Set("authorization", "Bearer "+key)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, &ModelsError{Message: modelsTransport(ctx, err, key)}
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, &ModelsError{Message: "the server answered with a redirect; use its final base URL"}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &ModelsError{Message: fmt.Sprintf("the key was refused (HTTP %d)", resp.StatusCode)}
	case resp.StatusCode == http.StatusNotFound:
		return nil, &ModelsError{Message: "the server has no model list at this URL (HTTP 404); check the base URL, it usually ends in /v1"}
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, &ModelsError{Message: "the server asks to slow down (HTTP 429); try again later"}
	case resp.StatusCode >= 500:
		return nil, &ModelsError{Message: fmt.Sprintf("the server has a problem (HTTP %d); try again later", resp.StatusCode)}
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, &ModelsError{Message: fmt.Sprintf("the server refused the request (HTTP %d)", resp.StatusCode)}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBody+1))
	if err != nil {
		return nil, &ModelsError{Message: modelsTransport(ctx, err, key)}
	}
	if len(b) > maxModelsBody {
		return nil, &ModelsError{Message: "the model list is too large"}
	}
	out, ok := parseModelList(b)
	if !ok {
		return nil, &ModelsError{Message: "the answer is not a model list (not JSON in the usual shape); check the base URL"}
	}
	return out, nil
}

func modelsTransport(ctx context.Context, err error, key string) string {
	var ne net.Error
	low := strings.ToLower(redact(err.Error(), key))
	switch {
	case netguard.IsBlocked(err):
		return "the address is refused by the network policy (SSRF protection); see --ai-allow-cidrs and --ai-deny-cidrs"
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return modelsUnreachable
	case strings.Contains(low, "x509"), strings.Contains(low, "certificate"):
		// A TLS server answered: the address was reached.
		return "the server's certificate is not trusted"
	}
	return modelsUnreachable
}

// modelsUnreachable is the one answer for every failure before a server
// answered (ai-9 of assessment 1): refused, no answer in time, a name that does
// not resolve and a TLS handshake that failed look the same, so an admin cannot
// use the probe to map which ports of the pod or service network are open.
var modelsUnreachable = fmt.Sprintf("cannot reach the server: refused, no answer within %s, the name does not resolve, or it is not a TLS server (a plain http server needs allow insecure)", ModelsTimeout)

// parseModelList understands the OpenAI/Anthropic shape {"data":[{"id"}]},
// the {"models":[{"id"|"name"}]} variant, and a bare array.
func parseModelList(b []byte) ([]ListedModel, bool) {
	type entry struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		DisplayName string `json:"display_name"`
	}
	var env struct {
		Data   []entry `json:"data"`
		Models []entry `json:"models"`
	}
	var list []entry
	if err := json.Unmarshal(b, &env); err == nil && (env.Data != nil || env.Models != nil) {
		list = append(env.Data, env.Models...)
	} else if err := json.Unmarshal(b, &list); err != nil {
		return nil, false
	}
	seen := map[string]bool{}
	out := []ListedModel{}
	for _, e := range list {
		id := e.ID
		if id == "" {
			id = e.Name
		}
		if id == "" || len(id) > maxModelIDLen || !printable(id) || seen[id] {
			continue
		}
		seen[id] = true
		m := ListedModel{ID: id}
		if e.DisplayName != "" && e.DisplayName != id && len(e.DisplayName) <= maxLabelLen && printable(e.DisplayName) {
			m.Label = e.DisplayName
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > MaxListedModels {
		out = out[:MaxListedModels]
	}
	return out, true
}
