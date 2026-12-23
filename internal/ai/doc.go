package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	// QuestionLog is "off", "refused" or "all"; missing or empty means refused.
	QuestionLog string `json:"questionLog"`
	// Metrics is the metrics source; its secret is stored apart (Store).
	Metrics MetricsDoc `json:"metrics"`
}

// ConfigOverride stores only the fields explicitly overridden by the admin
// console. When Partial is true, nil fields inherit from the file configuration
// (or defaults when there is no file). Legacy stored documents (Partial == false)
// replace all fields of the file configuration.
type ConfigOverride struct {
	Partial       bool                   `json:"_partial,omitempty"`
	Providers     *[]ProviderDoc         `json:"providers,omitempty"`
	AllowedGroups *[]string              `json:"allowedGroups,omitempty"`
	Limits        *LimitsOverride        `json:"limits,omitempty"`
	OwnKeyLimits  *RateLimitsOverride    `json:"ownKeyLimits,omitempty"`
	GroupLimits   *map[string]RateLimits `json:"groupLimits,omitempty"`
	UserLimits    *map[string]RateLimits `json:"userLimits,omitempty"`
	Guard         *string                `json:"guard,omitempty"`
	QuestionLog   *string                `json:"questionLog,omitempty"`
	Metrics       *MetricsDoc            `json:"metrics,omitempty"`
}

// LimitsOverride holds per-field overrides for Limits.
type LimitsOverride struct {
	RequestsPerMinute *int `json:"requestsPerMinute,omitempty"`
	TokensPerDay      *int `json:"tokensPerDay,omitempty"`
	ToolCallsPerTurn  *int `json:"toolCallsPerTurn,omitempty"`
	CompactAt         *int `json:"compactAt,omitempty"`
	KeepToolResults   *int `json:"keepToolResults,omitempty"`
}

// RateLimitsOverride holds per-field overrides for RateLimits.
type RateLimitsOverride struct {
	RequestsPerMinute *int `json:"requestsPerMinute,omitempty"`
	TokensPerDay      *int `json:"tokensPerDay,omitempty"`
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
	// ErrFileField refuses a console change of a field the file configuration
	// (Helm ai.config, --ai-config) sets.
	ErrFileField = errors.New("the field is set by the assistant configuration file")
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
		QuestionLog:   d.QuestionLog,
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
		QuestionLog:   c.QuestionLogLevel(),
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

// DecodeOverride reads a stored assistant configuration entry. Documents with
// "_partial": true carry only per-field overrides; legacy documents without it
// represent a whole-document override for backward compatibility.
func DecodeOverride(b []byte) (ConfigOverride, error) {
	if len(b) > MaxDocBytes {
		return ConfigOverride{}, withDetail(ErrInvalidConfig, "the configuration is larger than %d bytes", MaxDocBytes)
	}
	var probe struct {
		Partial bool `json:"_partial"`
	}
	if err := json.Unmarshal(b, &probe); err != nil {
		return ConfigOverride{}, withDetail(ErrInvalidConfig, "not a valid configuration document: %s", jsonProblem(err))
	}
	if probe.Partial {
		var ov ConfigOverride
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&ov); err != nil {
			return ConfigOverride{}, withDetail(ErrInvalidConfig, "not a valid configuration document: %s", jsonProblem(err))
		}
		if dec.More() {
			return ConfigOverride{}, withDetail(ErrInvalidConfig, "not a valid configuration document: data after the object")
		}
		if ov.GroupLimits != nil {
			gl := cloneLimits(*ov.GroupLimits)
			ov.GroupLimits = &gl
		}
		if ov.AllowedGroups != nil {
			var gl map[string]RateLimits
			if ov.GroupLimits != nil {
				gl = *ov.GroupLimits
			}
			ag := migrateGroupNames(*ov.AllowedGroups, gl)
			ov.AllowedGroups = &ag
		} else if ov.GroupLimits != nil {
			migrateGroupNames(nil, *ov.GroupLimits)
		}
		return ov, nil
	}
	d, err := DecodeDoc(b)
	if err != nil {
		return ConfigOverride{}, err
	}
	return fullDocOverride(d), nil
}

// fullDocOverride wraps a legacy full ConfigDoc as a non-partial ConfigOverride.
func fullDocOverride(d ConfigDoc) ConfigOverride {
	provs := cloneProviderDocs(d.Providers)
	ag := slices.Clone(d.AllowedGroups)
	gl := cloneLimits(d.GroupLimits)
	ul := cloneLimits(d.UserLimits)
	g := d.Guard
	m := cloneMetricsDoc(d.Metrics)
	rpm, tpd, tct, ca, ktr := d.Limits.RequestsPerMinute, d.Limits.TokensPerDay, d.Limits.ToolCallsPerTurn, d.Limits.CompactAt, d.Limits.KeepToolResults
	orpm, otpd := d.OwnKeyLimits.RequestsPerMinute, d.OwnKeyLimits.TokensPerDay
	var ql *string
	if d.QuestionLog != "" { // older documents do not have it: the file's applies
		ql = &d.QuestionLog
	}
	return ConfigOverride{
		Partial:       false,
		Providers:     &provs,
		AllowedGroups: &ag,
		Limits: &LimitsOverride{
			RequestsPerMinute: &rpm,
			TokensPerDay:      &tpd,
			ToolCallsPerTurn:  &tct,
			CompactAt:         &ca,
			KeepToolResults:   &ktr,
		},
		OwnKeyLimits: &RateLimitsOverride{
			RequestsPerMinute: &orpm,
			TokensPerDay:      &otpd,
		},
		GroupLimits: &gl,
		UserLimits:  &ul,
		Guard:       &g,
		QuestionLog: ql,
		Metrics:     &m,
	}
}

// Apply merges o on top of base and returns the effective ConfigDoc.
func (o ConfigOverride) Apply(base ConfigDoc) ConfigDoc {
	out := ConfigDoc{
		Providers:     cloneProviderDocs(base.Providers),
		AllowedGroups: slices.Clone(base.AllowedGroups),
		Limits:        base.Limits,
		OwnKeyLimits:  base.OwnKeyLimits,
		GroupLimits:   cloneLimits(base.GroupLimits),
		UserLimits:    cloneLimits(base.UserLimits),
		Guard:         base.Guard,
		QuestionLog:   base.QuestionLog,
		Metrics:       cloneMetricsDoc(base.Metrics),
	}
	if o.Providers != nil {
		out.Providers = cloneProviderDocs(*o.Providers)
	}
	if o.AllowedGroups != nil {
		out.AllowedGroups = slices.Clone(*o.AllowedGroups)
	}
	if o.Limits != nil {
		if o.Limits.RequestsPerMinute != nil {
			out.Limits.RequestsPerMinute = *o.Limits.RequestsPerMinute
		}
		if o.Limits.TokensPerDay != nil {
			out.Limits.TokensPerDay = *o.Limits.TokensPerDay
		}
		if o.Limits.ToolCallsPerTurn != nil {
			out.Limits.ToolCallsPerTurn = *o.Limits.ToolCallsPerTurn
		}
		if o.Limits.CompactAt != nil {
			out.Limits.CompactAt = *o.Limits.CompactAt
		}
		if o.Limits.KeepToolResults != nil {
			out.Limits.KeepToolResults = *o.Limits.KeepToolResults
		}
	}
	if o.OwnKeyLimits != nil {
		if o.OwnKeyLimits.RequestsPerMinute != nil {
			out.OwnKeyLimits.RequestsPerMinute = *o.OwnKeyLimits.RequestsPerMinute
		}
		if o.OwnKeyLimits.TokensPerDay != nil {
			out.OwnKeyLimits.TokensPerDay = *o.OwnKeyLimits.TokensPerDay
		}
	}
	if o.GroupLimits != nil {
		out.GroupLimits = cloneLimits(*o.GroupLimits)
	}
	if o.UserLimits != nil {
		out.UserLimits = cloneLimits(*o.UserLimits)
	}
	if o.Guard != nil {
		out.Guard = *o.Guard
	}
	if o.QuestionLog != nil {
		out.QuestionLog = *o.QuestionLog
	}
	if o.Metrics != nil {
		out.Metrics = cloneMetricsDoc(*o.Metrics)
	}
	return out
}

// DiffConfig returns a partial ConfigOverride containing only the fields where
// next differs from base. Both next and base should be canonicalized via Config.Doc().
func DiffConfig(next, base ConfigDoc) ConfigOverride {
	ov := ConfigOverride{Partial: true}
	if !equalProviderDocs(next.Providers, base.Providers) {
		p := cloneProviderDocs(next.Providers)
		ov.Providers = &p
	}
	if !slices.Equal(next.AllowedGroups, base.AllowedGroups) {
		ag := slices.Clone(next.AllowedGroups)
		ov.AllowedGroups = &ag
	}
	var lim LimitsOverride
	limChanged := false
	if next.Limits.RequestsPerMinute != base.Limits.RequestsPerMinute {
		v := next.Limits.RequestsPerMinute
		lim.RequestsPerMinute = &v
		limChanged = true
	}
	if next.Limits.TokensPerDay != base.Limits.TokensPerDay {
		v := next.Limits.TokensPerDay
		lim.TokensPerDay = &v
		limChanged = true
	}
	if next.Limits.ToolCallsPerTurn != base.Limits.ToolCallsPerTurn {
		v := next.Limits.ToolCallsPerTurn
		lim.ToolCallsPerTurn = &v
		limChanged = true
	}
	if next.Limits.CompactAt != base.Limits.CompactAt {
		v := next.Limits.CompactAt
		lim.CompactAt = &v
		limChanged = true
	}
	if next.Limits.KeepToolResults != base.Limits.KeepToolResults {
		v := next.Limits.KeepToolResults
		lim.KeepToolResults = &v
		limChanged = true
	}
	if limChanged {
		ov.Limits = &lim
	}
	var own RateLimitsOverride
	ownChanged := false
	if next.OwnKeyLimits.RequestsPerMinute != base.OwnKeyLimits.RequestsPerMinute {
		v := next.OwnKeyLimits.RequestsPerMinute
		own.RequestsPerMinute = &v
		ownChanged = true
	}
	if next.OwnKeyLimits.TokensPerDay != base.OwnKeyLimits.TokensPerDay {
		v := next.OwnKeyLimits.TokensPerDay
		own.TokensPerDay = &v
		ownChanged = true
	}
	if ownChanged {
		ov.OwnKeyLimits = &own
	}
	if !maps.Equal(next.GroupLimits, base.GroupLimits) {
		gl := cloneLimits(next.GroupLimits)
		ov.GroupLimits = &gl
	}
	if !maps.Equal(next.UserLimits, base.UserLimits) {
		ul := cloneLimits(next.UserLimits)
		ov.UserLimits = &ul
	}
	if next.Guard != base.Guard {
		g := next.Guard
		ov.Guard = &g
	}
	if next.QuestionLog != base.QuestionLog {
		q := next.QuestionLog
		ov.QuestionLog = &q
	}
	if !equalMetricsDoc(next.Metrics, base.Metrics) {
		m := cloneMetricsDoc(next.Metrics)
		ov.Metrics = &m
	}
	return ov
}

// Empty reports whether o overrides no fields.
func (o ConfigOverride) Empty() bool {
	return o.Providers == nil &&
		o.AllowedGroups == nil &&
		o.Limits == nil &&
		o.OwnKeyLimits == nil &&
		o.GroupLimits == nil &&
		o.UserLimits == nil &&
		o.Guard == nil &&
		o.QuestionLog == nil &&
		o.Metrics == nil
}

// Fields lists the overridden field names in deterministic order.
func (o ConfigOverride) Fields() []string {
	var out []string
	if o.Providers != nil {
		out = append(out, "providers")
	}
	if o.AllowedGroups != nil {
		out = append(out, "allowedGroups")
	}
	if o.Limits != nil {
		if o.Limits.RequestsPerMinute != nil {
			out = append(out, "limits.requestsPerMinute")
		}
		if o.Limits.TokensPerDay != nil {
			out = append(out, "limits.tokensPerDay")
		}
		if o.Limits.ToolCallsPerTurn != nil {
			out = append(out, "limits.toolCallsPerTurn")
		}
		if o.Limits.CompactAt != nil {
			out = append(out, "limits.compactAt")
		}
		if o.Limits.KeepToolResults != nil {
			out = append(out, "limits.keepToolResults")
		}
	}
	if o.OwnKeyLimits != nil {
		if o.OwnKeyLimits.RequestsPerMinute != nil {
			out = append(out, "ownKeyLimits.requestsPerMinute")
		}
		if o.OwnKeyLimits.TokensPerDay != nil {
			out = append(out, "ownKeyLimits.tokensPerDay")
		}
	}
	if o.GroupLimits != nil {
		out = append(out, "groupLimits")
	}
	if o.UserLimits != nil {
		out = append(out, "userLimits")
	}
	if o.Guard != nil {
		out = append(out, "guard")
	}
	if o.QuestionLog != nil {
		out = append(out, "questionLog")
	}
	if o.Metrics != nil {
		out = append(out, "metrics")
	}
	return out
}

func cloneProviderDocs(in []ProviderDoc) []ProviderDoc {
	if in == nil {
		return nil
	}
	out := make([]ProviderDoc, len(in))
	for i, p := range in {
		cp := p
		if p.Redact != nil {
			v := *p.Redact
			cp.Redact = &v
		}
		cp.Models = slices.Clone(p.Models)
		out[i] = cp
	}
	return out
}

func cloneMetricsDoc(m MetricsDoc) MetricsDoc {
	if m.Prometheus == nil {
		return MetricsDoc{}
	}
	cp := *m.Prometheus
	return MetricsDoc{Prometheus: &cp}
}

func boolPtrVal(b *bool, def bool) bool {
	if b == nil {
		return def
	}
	return *b
}

func equalModelConfigs(a, b []ModelConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Label == "" {
			x.Label = x.ID
		}
		if y.Label == "" {
			y.Label = y.ID
		}
		if x != y {
			return false
		}
	}
	return true
}

func equalProviderDocs(a, b []ProviderDoc) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Label == "" {
			x.Label = x.ID
		}
		if y.Label == "" {
			y.Label = y.ID
		}
		if x.ID != y.ID || x.Label != y.Label || x.Type != y.Type || x.BaseURL != y.BaseURL ||
			x.AllowInsecure != y.AllowInsecure || x.AllowUserKeys != y.AllowUserKeys ||
			boolPtrVal(x.Redact, true) != boolPtrVal(y.Redact, true) ||
			!equalModelConfigs(x.Models, y.Models) {
			return false
		}
	}
	return true
}

func equalMetricsDoc(a, b MetricsDoc) bool {
	if a.Prometheus == nil && b.Prometheus == nil {
		return true
	}
	if a.Prometheus == nil || b.Prometheus == nil {
		return false
	}
	return *a.Prometheus == *b.Prometheus
}
