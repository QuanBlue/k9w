package ai

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"sigs.k8s.io/yaml"

	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/roles"
)

// Config is the assistant configuration (file given by --ai-config).
type Config struct {
	Providers []ProviderConfig `json:"providers"`
	// AllowedGroups are the k9w groups that may use the assistant. Empty means
	// the default: k9w:editor and k9w:super-admin.
	AllowedGroups []string `json:"allowedGroups"`
	Limits        Limits   `json:"limits"`
	// OwnKeyLimits apply to a turn that uses the person's own API key; that
	// usage is counted apart from the usage of the shared keys.
	OwnKeyLimits RateLimits `json:"ownKeyLimits"`
	// GroupLimits and UserLimits replace Limits for members of a group or for
	// one user (see Config.limitsFor).
	GroupLimits map[string]RateLimits `json:"groupLimits"`
	UserLimits  map[string]RateLimits `json:"userLimits"`
	// Guard is the input guard (guard.go): "standard" (also when empty) blocks
	// jailbreak, bypass and clearly harmful messages before they reach the
	// model, "strict" also blocks obviously off-topic ones, "off" turns the
	// guard off.
	Guard string `json:"guard"`
	// QuestionLog says which questions admins can read in the event log
	// (internal/events): "refused" (also when empty) those that were refused,
	// "all" every one, "off" none.
	QuestionLog string `json:"questionLog"`
	// Metrics is the metrics source the assistant may query (prom_config.go).
	Metrics MetricsConfig `json:"metrics"`
	// FileFields lists the fields the file sets, named as ConfigOverride.Fields
	// names them ("providers", "limits.requestsPerMinute", ...). The admin
	// console cannot change them; the others it may set (ParseConfig only).
	FileFields []string `json:"-"`
}

// fileFields lists the fields data sets, in the order and with the names of
// ConfigOverride.Fields: the per-field granularity of the console overlay.
func fileFields(data []byte) []string {
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil || m == nil {
		return nil
	}
	var out []string
	has := func(name string) {
		if _, ok := m[name]; ok {
			out = append(out, name)
		}
	}
	sub := func(name string, keys ...string) {
		sm, _ := m[name].(map[string]any)
		for _, k := range keys {
			if _, ok := sm[k]; ok {
				out = append(out, name+"."+k)
			}
		}
	}
	has("providers")
	has("allowedGroups")
	sub("limits", "requestsPerMinute", "tokensPerDay", "toolCallsPerTurn", "compactAt", "keepToolResults")
	sub("ownKeyLimits", "requestsPerMinute", "tokensPerDay")
	has("groupLimits")
	has("userLimits")
	has("guard")
	has("questionLog")
	has("metrics")
	return out
}

// ProviderConfig is one model provider: where it is, how to reach it and which
// models the person may pick. The resolved API key is kept in an unexported
// field, so it never appears in JSON output.
type ProviderConfig struct {
	// ID is [a-z0-9-]{1,32} and unique.
	ID string `json:"id"`
	// Label is shown in the UI; it defaults to ID.
	Label string `json:"label"`
	// Type is "anthropic", "openai" or "openai-compatible".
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
	// AllowUserKeys lets each person store their own API key for this
	// provider (not in dev mode); their key then comes first.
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
	// ContextTokens is the context window the conversation is kept within:
	// 0 (DefaultContextTokens) or 8000..2000000. See memory.go.
	ContextTokens int `json:"contextTokens,omitempty"`
	// PriceIn and PriceOut are what the admin pays per million input and output
	// tokens, in USD, for the cost estimate of the Statistics page. 0 means unset.
	PriceIn  float64 `json:"priceIn,omitempty"`
	PriceOut float64 `json:"priceOut,omitempty"`
}

// maxPrice bounds a price (USD per million tokens).
const maxPrice = 100000

// Limits are the usage limits. For RequestsPerMinute and TokensPerDay, 0 means
// no limit. ToolCallsPerTurn 0 means DefaultToolCallsPerTurn; allowed 1..100.
type Limits struct {
	RequestsPerMinute int `json:"requestsPerMinute"`
	TokensPerDay      int `json:"tokensPerDay"`
	ToolCallsPerTurn  int `json:"toolCallsPerTurn"`
	// CompactAt is the percent of a model's context window at which the
	// conversation is compacted: 0 (DefaultCompactAt) or 50..95.
	CompactAt int `json:"compactAt,omitempty"`
	// KeepToolResults is how many of the latest tool results go to the model in
	// full: 0 (DefaultKeepToolResults) or 1..50.
	KeepToolResults int `json:"keepToolResults,omitempty"`
}

// RateLimits are the per-user limits that can differ by group, by user and
// for turns made with the person's own key. 0 means no limit.
type RateLimits struct {
	RequestsPerMinute int `json:"requestsPerMinute"`
	TokensPerDay      int `json:"tokensPerDay"`
}

// Defaults of Limits for a configuration that does not set them. A limit that
// is written as 0 is still "no limit": only an absent field gets the default,
// so configurations saved before the defaults existed (which hold explicit
// zeros) keep working as they were.
const (
	DefaultRequestsPerMinute = 20
	DefaultTokensPerDay      = 2_000_000
)

// defaultLimits is what a decoder starts from before it reads a configuration.
func defaultLimits() Limits {
	return Limits{RequestsPerMinute: DefaultRequestsPerMinute, TokensPerDay: DefaultTokensPerDay}
}

// DefaultToolCallsPerTurn is the tool call cap of one turn when none is set.
const DefaultToolCallsPerTurn = 40

// migrateGroupNames rewrites the group names of older releases in an
// allowlist and its group limits (changed in place): k9w:admin is
// k9w:super-admin, k9w:app-admin is gone. A list of nothing but k9w:app-admin
// becomes k9w:super-admin, never empty: an empty list means the defaults, which
// let editors in.
func migrateGroupNames(allowed []string, limits map[string]RateLimits) []string {
	out, changed := roles.MigrateGroups(allowed)
	if changed && len(out) == 0 {
		out = []string{roles.SuperAdmin}
	}
	if l, ok := limits[roles.LegacyAdmin]; ok {
		if _, taken := limits[roles.SuperAdmin]; !taken {
			limits[roles.SuperAdmin] = l
		}
		delete(limits, roles.LegacyAdmin)
	}
	delete(limits, roles.LegacyAppAdmin)
	return out
}

// DefaultAllowedGroups may use the assistant when the file names no groups.
var DefaultAllowedGroups = []string{"k9w:editor", roles.SuperAdmin}

const (
	maxKeyFileBytes  = 4 << 10
	maxConfigBytes   = 1 << 20
	configOpenAIBase = "https://api.openai.com/v1"
)

// TypeOpenAICompatible is the provider type for any Chat Completions server:
// baseURL is required and the key is optional.
const TypeOpenAICompatible = "openai-compatible"

var providerIDRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// Bounds of names in a configuration.
const (
	maxLabelLen   = 80
	maxModelIDLen = 128
)

// printable reports whether s is valid UTF-8 without control characters.
func printable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// usernameRe is store.ValidateUsername as a pattern: 1-64 of a-z, 0-9, '-',
// '_' and '.', starting and ending with a letter or digit.
var usernameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`)

func validUsername(name string) bool { return usernameRe.MatchString(name) }

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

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
	c := Config{Limits: defaultLimits()}
	if err := yaml.UnmarshalStrict(data, &c); err != nil {
		return nil, fmt.Errorf("ai config: %w", err)
	}
	c.FileFields = fileFields(data)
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
	if err := c.validateLimits(); err != nil {
		return nil, err
	}
	if err := c.validateGuard(); err != nil {
		return nil, err
	}
	if p := c.Metrics.Prometheus; p != nil {
		if err := p.check(); err != nil {
			return nil, err
		}
		if err := p.resolve(getenv, readFile); err != nil {
			return nil, err
		}
	}
	c.AllowedGroups = migrateGroupNames(c.AllowedGroups, c.GroupLimits)
	if len(c.AllowedGroups) == 0 {
		c.AllowedGroups = append([]string(nil), DefaultAllowedGroups...)
	}
	groupOK := func(g string) bool { return strings.HasPrefix(g, "k9w:") && len(g) > len("k9w:") }
	for _, g := range c.AllowedGroups {
		if !groupOK(g) {
			return nil, fmt.Errorf("ai config: allowedGroups: %q must have the prefix \"k9w:\" and a name", g)
		}
	}
	for _, g := range sortedNames(c.GroupLimits) {
		if !groupOK(g) {
			return nil, fmt.Errorf("ai config: groupLimits: %q must have the prefix \"k9w:\" and a name", g)
		}
	}
	return &c, nil
}

// GuardMode is the effective mode of the input guard: GuardStandard when none
// is set.
func (c *Config) GuardMode() string {
	if c == nil || c.Guard == "" {
		return GuardStandard
	}
	return c.Guard
}

func (c *Config) validateGuard() error {
	if !ValidGuard(c.Guard) {
		return fmt.Errorf("ai config: guard: must be %q, %q or %q", GuardStrict, GuardStandard, GuardOff)
	}
	if !ValidQuestionLog(c.QuestionLog) {
		return fmt.Errorf("ai config: questionLog: must be %q, %q or %q", events.LevelOff, events.LevelRefused, events.LevelAll)
	}
	return nil
}

// validateLimits checks every limit and applies the tool-call default.
func (c *Config) validateLimits() error {
	if err := c.Limits.validate(); err != nil {
		return err
	}
	if err := c.OwnKeyLimits.validate("ownKeyLimits"); err != nil {
		return err
	}
	for _, g := range sortedNames(c.GroupLimits) {
		if err := c.GroupLimits[g].validate(fmt.Sprintf("groupLimits[%q]", g)); err != nil {
			return err
		}
	}
	for _, u := range sortedNames(c.UserLimits) {
		if !validUsername(u) {
			return fmt.Errorf("ai config: userLimits: %q is not a valid username", u)
		}
		if err := c.UserLimits[u].validate(fmt.Sprintf("userLimits[%q]", u)); err != nil {
			return err
		}
	}
	return nil
}

func (l RateLimits) validate(field string) error {
	if l.RequestsPerMinute < 0 {
		return fmt.Errorf("ai config: %s.requestsPerMinute: must not be negative", field)
	}
	if l.TokensPerDay < 0 {
		return fmt.Errorf("ai config: %s.tokensPerDay: must not be negative", field)
	}
	return nil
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
	if l.CompactAt != 0 && (l.CompactAt < 50 || l.CompactAt > 95) {
		return errors.New("ai config: limits.compactAt: must be between 50 and 95 (0 means the default)")
	}
	if l.KeepToolResults < 0 || l.KeepToolResults > 50 {
		return errors.New("ai config: limits.keepToolResults: must be between 1 and 50 (0 means the default)")
	}
	return nil
}

// resolve validates p, applies its defaults and reads its key.
func (p *ProviderConfig) resolve(getenv func(string) string, readFile func(string) ([]byte, error)) error {
	if !providerIDRe.MatchString(p.ID) {
		return fmt.Errorf("ai config: provider %q: id: must match [a-z0-9-]{1,32}", p.ID)
	}
	if err := p.check(); err != nil {
		return err
	}
	name := fmt.Sprintf("ai config: provider %q", p.ID)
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
	return nil
}

// check validates everything of p but its id and its key, and applies the
// defaults. The file and the web configuration share it.
func (p *ProviderConfig) check() error {
	name := fmt.Sprintf("ai config: provider %q", p.ID)
	switch p.Type {
	case "anthropic", "openai", TypeOpenAICompatible:
	default:
		return fmt.Errorf("%s: type: %q is not one of anthropic, openai, openai-compatible", name, p.Type)
	}
	if p.Type == TypeOpenAICompatible && p.BaseURL == "" {
		return fmt.Errorf("%s: baseURL: required for type openai-compatible", name)
	}
	if p.BaseURL == "" && p.Type == "openai" {
		p.BaseURL = configOpenAIBase
	}
	if p.BaseURL != "" {
		if err := checkBaseURL(p.BaseURL, p.AllowInsecure); err != nil {
			return fmt.Errorf("%s: baseURL: %w", name, err)
		}
	}
	if len(p.Label) > maxLabelLen || !printable(p.Label) {
		return fmt.Errorf("%s: label: at most %d printable characters", name, maxLabelLen)
	}
	if p.Label == "" {
		p.Label = p.ID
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
		if len(m.ID) > maxModelIDLen || !printable(m.ID) {
			return fmt.Errorf("%s: models[%d].id: at most %d printable characters", name, i, maxModelIDLen)
		}
		if len(m.Label) > maxLabelLen || !printable(m.Label) {
			return fmt.Errorf("%s: models[%d].label: at most %d printable characters", name, i, maxLabelLen)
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
		if m.ContextTokens != 0 && (m.ContextTokens < MinContextTokens || m.ContextTokens > MaxContextTokens) {
			return fmt.Errorf("%s: contextTokens: must be 0 or between %d and %d", mname, MinContextTokens, MaxContextTokens)
		}
		for _, pr := range []struct {
			name string
			v    float64
		}{{"priceIn", m.PriceIn}, {"priceOut", m.PriceOut}} {
			if !(pr.v >= 0 && pr.v <= maxPrice) { // also false for NaN
				return fmt.Errorf("%s: %s: must be between 0 and %d (USD per million tokens)", mname, pr.name, maxPrice)
			}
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
	return p.newProvider(hc, slog.Default())
}

func (p *ProviderConfig) newProvider(hc *http.Client, log *slog.Logger) (Provider, error) {
	switch p.Type {
	case "anthropic":
		return NewAnthropic(p.BaseURL, p.key, hc), nil
	case "openai", TypeOpenAICompatible:
		return newOpenAI(p.BaseURL, p.key, hc, p.Type == TypeOpenAICompatible, log), nil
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
	// Key is which API key a turn with this model would use for the person
	// asking: KeyOwn, KeyShared or KeyNone. Empty from Config.ModelList.
	Key string `json:"key,omitempty"`
	// Unavailable marks a model whose provider needs a key and has none.
	Unavailable bool `json:"unavailable,omitempty"`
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
