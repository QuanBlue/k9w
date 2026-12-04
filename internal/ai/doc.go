package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/roles"
)

// ConfigDoc is the assistant configuration as the admin console edits it
// (AIConfigDoc in docs/api.md). It is the file configuration without the
// apiKey* fields: keys are set one by one and never read back. A document
// saved on the web replaces the file configuration completely.
type ConfigDoc struct {
	Providers     []ProviderDoc         `json:"providers"`
	AllowedGroups []string              `json:"allowedGroups"`
	Limits        Limits                `json:"limits"`
	OwnKeyLimits  RateLimits            `json:"ownKeyLimits"`
	GroupLimits   map[string]RateLimits `json:"groupLimits"`
	UserLimits    map[string]RateLimits `json:"userLimits"`
	// Guard is "strict", "standard" or "off"; missing or empty means standard.
	Guard string `json:"guard"`
	// Metrics is the metrics source; its secret is stored apart (Store).
	Metrics MetricsDoc `json:"metrics"`
}

// ProviderDoc is one provider of a ConfigDoc; the fields mean what they mean
// in ProviderConfig. Redact nil means on.
type ProviderDoc struct {
	ID            string        `json:"id"`
	Label         string        `json:"label"`
	Type          string        `json:"type"`
	BaseURL       string        `json:"baseURL"`
	AllowInsecure bool          `json:"allowInsecure"`
	Redact        *bool         `json:"redact"`
	AllowUserKeys bool          `json:"allowUserKeys"`
	Models        []ModelConfig `json:"models"`
}

// Bounds of a ConfigDoc.
const (
	MaxDocBytes     = 64 << 10
	maxDocProviders = 16
	maxDocModels    = 32
)

// webProviderIDRe is stricter than the file's pattern: a leading letter or
// digit keeps the store entry names ("key.<id>", "ukey.<user>.<id>") plain.
var webProviderIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// Errors of the configuration and key operations. The API maps them to its
// error codes; an error that wraps one carries a message that is safe to show
// (never a key).
var (
	ErrDisabled         = errors.New("the assistant is off (--feature-ai)")
	ErrUnavailable      = errors.New("the assistant settings cannot be stored here")
	ErrInvalidConfig    = errors.New("invalid assistant configuration")
	ErrUnknownProvider  = errors.New("no such provider")
	ErrInvalidKey       = errors.New("the key must be 1 to 512 printable ASCII characters")
	ErrUserKeysDisabled = errors.New("this provider does not accept personal API keys")
	ErrStoreConflict    = errors.New("the assistant settings were changed at the same time; reload and try again")
)

// detailError is one of the errors above with a more precise message.
type detailError struct {
	kind error
	msg  string
}

func (e *detailError) Error() string { return e.msg }
func (e *detailError) Unwrap() error { return e.kind }

func withDetail(kind error, format string, args ...any) error {
	return &detailError{kind: kind, msg: fmt.Sprintf(format, args...)}
}

// DecodeDoc reads one ConfigDoc, refusing unknown fields and trailing data.
func DecodeDoc(b []byte) (ConfigDoc, error) {
	d := ConfigDoc{Limits: defaultLimits()}
	if len(b) > MaxDocBytes {
		return d, withDetail(ErrInvalidConfig, "the configuration is larger than %d bytes", MaxDocBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return ConfigDoc{}, withDetail(ErrInvalidConfig, "not a valid configuration document: %s", jsonProblem(err))
	}
	if dec.More() {
		return ConfigDoc{}, withDetail(ErrInvalidConfig, "not a valid configuration document: data after the object")
	}
	d.GroupLimits = cloneLimits(d.GroupLimits)
	d.AllowedGroups = migrateGroupNames(d.AllowedGroups, d.GroupLimits)
	return d, nil
}

// jsonProblem phrases a decoding error without echoing the input.
func jsonProblem(err error) string {
	var se *json.SyntaxError
	var te *json.UnmarshalTypeError
	switch {
	case errors.As(err, &se):
		return fmt.Sprintf("syntax error at byte %d", se.Offset)
	case errors.As(err, &te):
		return fmt.Sprintf("%s: wrong type", te.Field)
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return "unknown field " + strings.TrimPrefix(err.Error(), "json: unknown field ")
	}
	return "malformed JSON"
}

// Config validates d with the rules of the file configuration and returns the
// configuration it describes. Groups (allowedGroups, groupLimits) must be in
// allowlist, the server's group allowlist. The error wraps ErrInvalidConfig
// and names the field.
func (d ConfigDoc) Config(allowlist []string) (*Config, error) {
	bad := func(format string, args ...any) error { return withDetail(ErrInvalidConfig, format, args...) }
	if len(d.Providers) > maxDocProviders {
		return nil, bad("providers: at most %d", maxDocProviders)
	}
	c := &Config{
		AllowedGroups: slices.Clone(d.AllowedGroups),
		Limits:        d.Limits,
		OwnKeyLimits:  d.OwnKeyLimits,
		GroupLimits:   cloneLimits(d.GroupLimits),
		UserLimits:    cloneLimits(d.UserLimits),
		Guard:         d.Guard,
	}
	prom, perr := d.Metrics.Prometheus.config()
	if perr != nil {
		return nil, bad("%s", strings.TrimPrefix(perr.Error(), "ai config: "))
	}
	c.Metrics.Prometheus = prom
	seen := map[string]bool{}
	for i, pd := range d.Providers {
		if !webProviderIDRe.MatchString(pd.ID) {
			return nil, bad("providers[%d].id: must match ^[a-z0-9][a-z0-9-]{0,31}$", i)
		}
		if seen[pd.ID] {
			return nil, bad("provider %q: id is not unique", pd.ID)
		}
		seen[pd.ID] = true
		if len(pd.Models) > maxDocModels {
			return nil, bad("provider %q: models: at most %d", pd.ID, maxDocModels)
		}
		p := ProviderConfig{
			ID: pd.ID, Label: pd.Label, Type: pd.Type, BaseURL: pd.BaseURL, AllowInsecure: pd.AllowInsecure,
			AllowUserKeys: pd.AllowUserKeys, Models: slices.Clone(pd.Models),
		}
		if pd.Redact != nil {
			v := *pd.Redact
			p.Redact = &v
		}
		if err := p.check(); err != nil {
			return nil, bad("%s", strings.TrimPrefix(err.Error(), "ai config: "))
		}
		c.Providers = append(c.Providers, p)
	}
	if err := c.validateLimits(); err != nil {
		return nil, bad("%s", strings.TrimPrefix(err.Error(), "ai config: "))
	}
	if err := c.validateGuard(); err != nil {
		return nil, bad("%s", strings.TrimPrefix(err.Error(), "ai config: "))
	}
	if len(c.AllowedGroups) == 0 {
		c.AllowedGroups = slices.Clone(DefaultAllowedGroups)
	}
	for _, g := range c.AllowedGroups {
		if !slices.Contains(allowlist, g) {
			return nil, bad("allowedGroups: %q is not in the server's group allowlist", g)
		}
	}
	for _, g := range sortedNames(c.GroupLimits) {
		if !slices.Contains(allowlist, g) {
			return nil, bad("groupLimits: %q is not in the server's group allowlist", g)
		}
	}
	return c, nil
}

// prune drops the groups that are no longer in the allowlist and reports
// which. A stored document from before a change of the allowlist still loads.
func (d *ConfigDoc) prune(allowlist []string) []string {
	var dropped []string
	d.AllowedGroups = migrateGroupNames(d.AllowedGroups, d.GroupLimits)
	had := len(d.AllowedGroups) > 0
	d.AllowedGroups = slices.DeleteFunc(slices.Clone(d.AllowedGroups), func(g string) bool {
		if slices.Contains(allowlist, g) {
			return false
		}
		dropped = append(dropped, g)
		return true
	})
	if had && len(d.AllowedGroups) == 0 {
		// Not the defaults, which may be wider: the super-admins only.
		d.AllowedGroups = []string{roles.SuperAdmin}
	}
	for _, g := range sortedNames(d.GroupLimits) {
		if !slices.Contains(allowlist, g) {
			delete(d.GroupLimits, g)
			dropped = append(dropped, g)
		}
	}
	return dropped
}

func cloneLimits(m map[string]RateLimits) map[string]RateLimits {
	if m == nil {
		return nil
	}
	out := make(map[string]RateLimits, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Doc is c as a ConfigDoc, with every default filled in and no key field.
// Slices and maps are never nil, so the JSON has [] and {}.
func (c *Config) Doc() ConfigDoc {
	d := ConfigDoc{
		Providers:     []ProviderDoc{},
		AllowedGroups: slices.Clone(c.AllowedGroups),
		Limits:        c.Limits,
		OwnKeyLimits:  c.OwnKeyLimits,
		GroupLimits:   cloneLimits(c.GroupLimits),
		UserLimits:    cloneLimits(c.UserLimits),
		Guard:         c.GuardMode(),
		Metrics:       MetricsDoc{Prometheus: c.Prom().Doc()},
	}
	if len(d.AllowedGroups) == 0 {
		d.AllowedGroups = slices.Clone(DefaultAllowedGroups)
	}
	if d.Limits.ToolCallsPerTurn == 0 {
		d.Limits.ToolCallsPerTurn = DefaultToolCallsPerTurn
	}
	if d.GroupLimits == nil {
		d.GroupLimits = map[string]RateLimits{}
	}
	if d.UserLimits == nil {
		d.UserLimits = map[string]RateLimits{}
	}
	for _, p := range c.Providers {
		on := p.RedactOn()
		label := p.Label
		if label == "" {
			label = p.ID
		}
		models := slices.Clone(p.Models)
		if models == nil {
			models = []ModelConfig{}
		}
		d.Providers = append(d.Providers, ProviderDoc{
			ID: p.ID, Label: label, Type: p.Type, BaseURL: p.BaseURL, AllowInsecure: p.AllowInsecure,
			Redact: &on, AllowUserKeys: p.AllowUserKeys, Models: models,
		})
	}
	return d
}
