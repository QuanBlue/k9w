package ai

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	"sigs.k8s.io/yaml"
)

// Config is the assistant configuration (file given by --ai-config).
type Config struct {
	Providers []ProviderConfig `json:"providers"`
	// AllowedGroups are the w9s groups that may use the assistant. Empty means
	// the default: w9s:editor and w9s:admin.
	AllowedGroups []string `json:"allowedGroups"`
	Limits        Limits   `json:"limits"`
}

// ProviderConfig is one model provider: where it is, how to reach it and which
// models the person may pick. The resolved API key is kept in an unexported
// field, so it never appears in JSON output.
type ProviderConfig struct {
	// ID is [a-z0-9-]{1,32} and unique.
	ID string `json:"id"`
	// Type is "anthropic" or "openai".
	Type string `json:"type"`
	// BaseURL is optional for anthropic. For openai it defaults to
	// https://api.openai.com/v1 and is set to a local server for self-hosting.
	BaseURL    string `json:"baseURL"`
	APIKeyFile string `json:"apiKeyFile"`
	APIKeyEnv  string `json:"apiKeyEnv"`
	// AllowInsecure permits an http:// base URL.
	AllowInsecure bool `json:"allowInsecure"`
	// Redact is the secret filter; nil means on.
	Redact *bool `json:"redact"`
	// AllowUserKeys is reserved for per-user keys; it is parsed and kept.
	AllowUserKeys bool          `json:"allowUserKeys"`
	Models        []ModelConfig `json:"models"`

	key string
}

// ModelConfig is one model of a provider.
type ModelConfig struct {
	// ID is sent to the provider as is.
	ID string `json:"id"`
	// Label is shown in the UI; it defaults to ID.
	Label string `json:"label"`
	// Effort is "", low, medium, high, xhigh or max.
	Effort string `json:"effort"`
	// MaxTokens is 0 (the adapter default) or 256..128000.
	MaxTokens int `json:"maxTokens"`
}

// Limits are the usage limits. For RequestsPerMinute and TokensPerDay, 0 means
// no limit. ToolCallsPerTurn 0 means DefaultToolCallsPerTurn; allowed 1..100.
type Limits struct {
	RequestsPerMinute int `json:"requestsPerMinute"`
	TokensPerDay      int `json:"tokensPerDay"`
	ToolCallsPerTurn  int `json:"toolCallsPerTurn"`
}

// DefaultToolCallsPerTurn is the tool call cap of one turn when none is set.
const DefaultToolCallsPerTurn = 25

// DefaultAllowedGroups may use the assistant when the file names no groups.
var DefaultAllowedGroups = []string{"w9s:editor", "w9s:admin"}

const (
	maxKeyFileBytes  = 4 << 10
	maxConfigBytes   = 1 << 20
	configOpenAIBase = "https://api.openai.com/v1"
)

var providerIDRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// LoadConfig reads and validates the YAML or JSON file at path, resolves each
// provider's API key (file first, then env through getenv) and applies defaults.
func LoadConfig(path string, getenv func(string) string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("ai config: %w", err)
	}
	defer f.Close()
	data, err := readLimited(f, maxConfigBytes)
	if err != nil {
		return nil, fmt.Errorf("ai config %s: %w", path, err)
	}
	return ParseConfig(data, getenv, os.ReadFile)
}

// ParseConfig is LoadConfig for bytes; readFile reads key files (os.ReadFile in production).
func ParseConfig(data []byte, getenv func(string) string, readFile func(string) ([]byte, error)) (*Config, error) {
	var c Config
	if err := yaml.UnmarshalStrict(data, &c); err != nil {
		return nil, fmt.Errorf("ai config: %w", err)
	}
	if len(c.Providers) == 0 {
		return nil, errors.New("ai config: providers: at least one provider is required")
	}
	seen := map[string]bool{}
	for i := range c.Providers {
		p := &c.Providers[i]
		if err := p.resolve(getenv, readFile); err != nil {
			return nil, err
		}
		if seen[p.ID] {
			return nil, fmt.Errorf("ai config: provider %q: id is not unique", p.ID)
		}
		seen[p.ID] = true
	}
	if err := c.Limits.validate(); err != nil {
		return nil, err
	}
	if len(c.AllowedGroups) == 0 {
		c.AllowedGroups = append([]string(nil), DefaultAllowedGroups...)
	}
	for _, g := range c.AllowedGroups {
		if !strings.HasPrefix(g, "w9s:") || len(g) == len("w9s:") {
			return nil, fmt.Errorf("ai config: allowedGroups: %q must have the prefix \"w9s:\" and a name", g)
		}
	}
	return &c, nil
}

func (l *Limits) validate() error {
	if l.RequestsPerMinute < 0 {
		return errors.New("ai config: limits.requestsPerMinute: must not be negative")
	}
	if l.TokensPerDay < 0 {
		return errors.New("ai config: limits.tokensPerDay: must not be negative")
	}
	if l.ToolCallsPerTurn < 0 || l.ToolCallsPerTurn > 100 {
		return errors.New("ai config: limits.toolCallsPerTurn: must be between 1 and 100 (0 means the default)")
	}
	if l.ToolCallsPerTurn == 0 {
		l.ToolCallsPerTurn = DefaultToolCallsPerTurn
	}
	return nil
}

// resolve validates p, applies its defaults and reads its key.
func (p *ProviderConfig) resolve(getenv func(string) string, readFile func(string) ([]byte, error)) error {
	if !providerIDRe.MatchString(p.ID) {
		return fmt.Errorf("ai config: provider %q: id: must match [a-z0-9-]{1,32}", p.ID)
	}
	name := fmt.Sprintf("ai config: provider %q", p.ID)
	switch p.Type {
	case "anthropic", "openai":
	default:
		return fmt.Errorf("%s: type: %q is not one of anthropic, openai", name, p.Type)
	}
	if p.BaseURL == "" && p.Type == "openai" {
		p.BaseURL = configOpenAIBase
	}
	if p.BaseURL != "" {
		if err := checkBaseURL(p.BaseURL, p.AllowInsecure); err != nil {
			return fmt.Errorf("%s: baseURL: %w", name, err)
		}
	}
	if p.APIKeyFile != "" && p.APIKeyEnv != "" {
		return fmt.Errorf("%s: apiKeyFile and apiKeyEnv exclude each other", name)
	}
	switch {
	case p.APIKeyFile != "":
		b, err := readFile(p.APIKeyFile)
		if err != nil {
			return fmt.Errorf("%s: apiKeyFile: cannot read %s: %w", name, p.APIKeyFile, unwrapPath(err))
		}
		if len(b) > maxKeyFileBytes {
			return fmt.Errorf("%s: apiKeyFile: %s is larger than %d bytes", name, p.APIKeyFile, maxKeyFileBytes)
		}
		p.key = strings.TrimSpace(string(b))
		if p.key == "" {
			return fmt.Errorf("%s: apiKeyFile: %s is empty", name, p.APIKeyFile)
		}
	case p.APIKeyEnv != "":
		p.key = strings.TrimSpace(getenv(p.APIKeyEnv))
		if p.key == "" {
			return fmt.Errorf("%s: apiKeyEnv: environment variable %s is empty or unset", name, p.APIKeyEnv)
		}
	case p.Type == "anthropic":
		return fmt.Errorf("%s: an API key is required: set apiKeyFile or apiKeyEnv", name)
	}
	if len(p.Models) == 0 {
		return fmt.Errorf("%s: models: at least one model is required", name)
	}
	ids := map[string]bool{}
	for i := range p.Models {
		m := &p.Models[i]
		if m.ID == "" {
			return fmt.Errorf("%s: models[%d].id: must not be empty", name, i)
		}
		mname := fmt.Sprintf("%s model %q", name, m.ID)
		if ids[m.ID] {
			return fmt.Errorf("%s: id is not unique", mname)
		}
		ids[m.ID] = true
		switch m.Effort {
		case "", "low", "medium", "high", "xhigh", "max":
		default:
			return fmt.Errorf("%s: effort: %q is not one of low, medium, high, xhigh, max", mname, m.Effort)
		}
		if m.MaxTokens != 0 && (m.MaxTokens < 256 || m.MaxTokens > 128000) {
			return fmt.Errorf("%s: maxTokens: must be 0 or between 256 and 128000", mname)
		}
		if m.Label == "" {
			m.Label = m.ID
		}
	}
	return nil
}

// unwrapPath drops the path from a *PathError, which the caller prints itself.
func unwrapPath(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// checkBaseURL requires an absolute https URL (http with insecure) with a host
// and no credentials, query or fragment.
func checkBaseURL(s string, insecure bool) error {
	if strings.ContainsAny(s, "?#") {
		return errors.New("must not have a query or fragment")
	}
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("not a valid URL")
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("missing host")
	}
	if u.User != nil {
		return errors.New("must not contain credentials")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return errors.New("must not have a query or fragment")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !insecure {
			return errors.New("http needs allowInsecure: true; use https")
		}
	default:
		return errors.New("scheme must be https (or http with allowInsecure)")
	}
	return nil
}

// readLimited reads at most max bytes and fails when there is more.
func readLimited(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("larger than %d bytes", max)
	}
	return b, nil
}

// RedactOn reports whether the secret filter is on for this provider.
func (p *ProviderConfig) RedactOn() bool { return p.Redact == nil || *p.Redact }

// NewProvider builds the adapter for p with its resolved key. hc may be nil.
func (p *ProviderConfig) NewProvider(hc *http.Client) (Provider, error) {
	switch p.Type {
	case "anthropic":
		return NewAnthropic(p.BaseURL, p.key, hc), nil
	case "openai":
		return NewOpenAI(p.BaseURL, p.key, hc), nil
	}
	return nil, fmt.Errorf("provider %q: unknown type %q", p.ID, p.Type)
}

// Model finds a model by "<providerID>/<modelID>"; ok is false when unknown.
// Model ids may contain "/", so the provider id is the part before the first one.
func (c *Config) Model(ref string) (*ProviderConfig, *ModelConfig, bool) {
	pid, mid, found := strings.Cut(ref, "/")
	if !found {
		return nil, nil, false
	}
	for i := range c.Providers {
		p := &c.Providers[i]
		if p.ID != pid {
			continue
		}
		for j := range p.Models {
			if p.Models[j].ID == mid {
				return p, &p.Models[j], true
			}
		}
	}
	return nil, nil, false
}

// ModelInfo is a model as the browser sees it. Ref is what the browser sends
// back to choose it.
type ModelInfo struct {
	Ref      string `json:"ref"`
	Label    string `json:"label"`
	Provider string `json:"provider"`
	Redact   bool   `json:"redact"`
}

// ModelList lists every model in config order.
func (c *Config) ModelList() []ModelInfo {
	var out []ModelInfo
	for i := range c.Providers {
		p := &c.Providers[i]
		for _, m := range p.Models {
			out = append(out, ModelInfo{Ref: p.ID + "/" + m.ID, Label: m.Label, Provider: p.ID, Redact: p.RedactOn()})
		}
	}
	return out
}

// Allowed reports whether a user with these groups may use the assistant; dev
// is the dev-mode identity, which is always allowed.
func (c *Config) Allowed(groups []string, dev bool) bool {
	if dev {
		return true
	}
	allowed := c.AllowedGroups
	if len(allowed) == 0 {
		allowed = DefaultAllowedGroups
	}
	for _, g := range groups {
		for _, a := range allowed {
			if g == a {
				return true
			}
		}
	}
	return false
}
