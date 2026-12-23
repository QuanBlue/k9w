package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/store"
)

// AdminOptions for NewAdmin.
type AdminOptions struct {
	// Service is the running assistant; nil when --feature-ai is off. The
	// configuration can then be read but not changed.
	Service *Service
	// File is the --ai-config configuration and FilePath its path; nil and ""
	// when there is none.
	File     *Config
	FilePath string
	// Store keeps what the admin console saves. Nil means nothing can be
	// saved here; StoreProblem then says why, for the console.
	Store        *Store
	StoreProblem string
	// Groups returns the server's group allowlist as it is now. It is called on
	// every request that validates or shows groups, because the allowlist
	// changes while the server runs (groups are created and deleted in the
	// admin console). Nil means no group is allowed.
	Groups func() []string
	Logger *slog.Logger
	Now    func() time.Time
	// Net is the address policy of the probes (model list, checks); nil is
	// DefaultNetPolicy. Service has its own for chat.
	Net *netguard.Policy
}

// Admin is the assistant's configuration as the admin console and the
// personal key routes change it: the file configuration, what the store holds
// and the Service it applies everything to, live. It has no HTTP code; the
// handlers in internal/app and internal/server call it.
type Admin struct {
	svc      *Service
	file     *Config
	filePath string
	store    *Store
	problem  string
	groups   func() []string
	log      *slog.Logger
	created  time.Time
	// hc is the client of the probes: the service's own when it has one, else a
	// guarded one. It never connects to an address the policy refuses.
	hc *http.Client
	// net and promHC reach the Prometheus of a test: the policy of the
	// providers, and a client injected by tests.
	net    *netguard.Policy
	promHC *http.Client

	// mu serialises writes and reloads; the store's compare-and-swap guards
	// against other processes.
	mu  sync.Mutex
	st  *state
	cur stored
	// warned is the set of dropped groups already logged, so that a stored
	// configuration naming a deleted group warns once, not on every read.
	warned string
}

// NewAdmin reads the store and applies what it holds to the Service. A store
// that cannot be read is logged and treated as empty; it never stops the
// start.
func NewAdmin(ctx context.Context, o AdminOptions) *Admin {
	a := &Admin{
		svc: o.Service, file: o.File, filePath: o.FilePath, store: o.Store, problem: o.StoreProblem,
		groups: o.Groups, log: o.Logger,
	}
	if a.log == nil {
		a.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	a.net = o.Net
	if a.net == nil && o.Service != nil {
		a.net = o.Service.opt.Net
	}
	if o.Service != nil {
		a.promHC = o.Service.opt.PromHTTPClient
	}
	if o.Service != nil && o.Service.opt.HTTPClient != nil {
		a.hc = o.Service.opt.HTTPClient
	} else {
		a.hc = GuardedClient(o.Net)
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	if a.groups == nil {
		a.groups = func() []string { return nil }
	}
	a.created = now()
	if a.store == nil && a.problem == "" {
		a.problem = "there is no store for the assistant settings in this mode"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.reloadLocked(ctx); err != nil {
		a.log.Warn("ai store: cannot read the stored assistant settings; using the file configuration", "err", err)
	} else if a.file != nil && a.cur.override != nil {
		a.log.Warn("ai store: console overrides in k9w-ai are active alongside ai.config", "overriddenFields", a.cur.override.Fields())
	}
	return a
}

func (a *Admin) baseDoc() ConfigDoc {
	if a.file != nil {
		return a.file.Doc()
	}
	return EmptyConfig().Doc()
}

// reloadLocked reads the store and applies it. On a read error the state is
// rebuilt from what was read last.
func (a *Admin) reloadLocked(ctx context.Context) error {
	var err error
	if a.store != nil {
		var cur stored
		if cur, err = a.store.load(ctx); err == nil {
			a.cur = cur
		}
	}
	var webCfg *Config
	var overriddenFields []string
	var staleGroups []string
	var configWarning string
	switch {
	case a.cur.docErr != "":
		// Fail closed: never silently fall back to a potentially wider file config.
		webCfg = failClosedConfig()
		configWarning = "stored assistant configuration is unreadable: " + a.cur.docErr
		a.log.Warn("ai store: stored assistant configuration is unreadable; disabling assistant access until fixed or reset", "problem", a.cur.docErr)
	case a.cur.override != nil:
		d := a.cur.override.Apply(a.baseDoc())
		d.GroupLimits = cloneLimits(d.GroupLimits)
		allowlist := a.groups()
		dropped := d.prune(allowlist)
		if len(dropped) > 0 {
			staleGroups = dropped
		}
		if key := strings.Join(dropped, ","); key != a.warned {
			a.warned = key
			if len(dropped) > 0 {
				a.log.Warn("ai store: the stored assistant configuration names groups that are no longer allowed; ignoring them", "groups", dropped)
			}
		}
		overriddenFields = a.cur.override.Fields()
		c, cerr := d.Config(allowlist)
		if cerr != nil {
			// Fail closed: never silently fall back to a potentially wider file config.
			webCfg = failClosedConfig()
			configWarning = cerr.Error()
			a.log.Warn("ai store: the stored assistant configuration is invalid; disabling assistant access until fixed or reset", "problem", cerr.Error())
		} else {
			webCfg = c
		}
	}
	a.st = buildState(a.file, a.cur, webCfg, a.store != nil)
	a.st.overriddenFields = overriddenFields
	a.st.staleGroups = staleGroups
	a.st.configWarning = configWarning
	if err == nil && a.store != nil {
		a.adoptLocked(ctx)
	}
	if a.svc != nil {
		a.svc.setState(a.st)
	}
	return err
}

// Reload applies what another process (a replica) saved, if the store changed
// since it was read last. When the store cannot be read the configuration in
// effect stays.
func (a *Admin) Reload(ctx context.Context) error {
	if a.store == nil {
		return nil
	}
	v, err := a.store.version(ctx)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if v == a.cur.version {
		return nil
	}
	return a.reloadLocked(ctx)
}

// adoptLocked records the endpoint of the stored keys that have none (see
// Store.adoptBindings). A failure only means they are tried again next time.
func (a *Admin) adoptLocked(ctx context.Context) {
	shared, user := unbound(a.cur, a.st.cfg)
	if len(shared) == 0 && len(user) == 0 {
		return
	}
	if err := a.store.adoptBindings(ctx, shared, user); err != nil {
		a.log.Warn("ai store: cannot record the endpoint of the stored API keys", "err", err)
		return
	}
	for p, fp := range shared {
		a.cur.sharedBind[p] = fp
	}
	for u, m := range user {
		if a.cur.userBind[u] == nil {
			a.cur.userBind[u] = map[string]string{}
		}
		for p, fp := range m {
			a.cur.userBind[u][p] = fp
		}
	}
}

// writable says why a change cannot be made, or nil.
func (a *Admin) writable() error {
	switch {
	case a.svc == nil:
		return ErrDisabled
	case a.store == nil:
		return withDetail(ErrUnavailable, "%s: %s", ErrUnavailable.Error(), a.problem)
	}
	return nil
}

// storeErr maps a store failure to the errors of this package.
func storeErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrStoreConflict), errors.Is(err, store.ErrConflict):
		return ErrStoreConflict
	}
	return fmt.Errorf("ai store: %w", err)
}

// write runs fn on the store and reloads, holding mu.
func (a *Admin) write(ctx context.Context, fn func(st *state) error) error {
	if err := a.writable(); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.reloadLocked(ctx); err != nil {
		return storeErr(err)
	}
	if err := fn(a.st); err != nil {
		return err
	}
	if err := a.reloadLocked(ctx); err != nil {
		return storeErr(err)
	}
	return nil
}

// fileFields is the fields the file configuration sets (nil without one).
func (a *Admin) fileFields() []string {
	if a.file == nil {
		return nil
	}
	return slices.Clone(a.file.FileFields)
}

// fileProviders is the providers of the file configuration as documents.
func (a *Admin) fileProviders() []ProviderDoc {
	if a.file == nil {
		return nil
	}
	return a.file.Doc().Providers
}

// PutConfig validates d and saves only the fields that differ from the file
// configuration (per-field overrides), so unchanged fields continue to follow
// future Helm ai.config upgrades. Saving a configuration matching the file on
// all fields clears the stored override. Keys of providers d does not have or
// whose endpoint changed are deleted in the same write.
func (a *Admin) PutConfig(ctx context.Context, d ConfigDoc) (*Config, []KeyClear, error) {
	if err := a.writable(); err != nil {
		return nil, nil, err
	}
	c, err := d.Config(a.groups())
	if err != nil {
		return nil, nil, err
	}
	var clears []KeyClear
	err = a.write(ctx, func(st *state) error {
		if d.QuestionLog == "" && st != nil {
			// A client that does not know the field never turns the log on.
			d.QuestionLog = st.cfg.QuestionLogLevel()
			if c, err = d.Config(a.groups()); err != nil {
				return err
			}
		}
		eff := c.Doc()
		ov := DiffConfig(eff, a.baseDoc())
		if err := a.checkFileFields(ov, eff, st); err != nil {
			return err
		}
		var perr error
		clears, perr = a.store.putOverride(ctx, ov, eff, a.fileProviders(), a.file.Prom().Doc())
		return storeErr(perr)
	})
	if err != nil {
		return nil, nil, err
	}
	return c, clears, nil
}

// checkFileFields refuses a change of a field the file sets: ov holds the
// fields eff takes from the console, and one the file sets may only keep the
// value in effect (an override stored before this rule) or go back to the
// file's. The others are the console's to set.
func (a *Admin) checkFileFields(ov ConfigOverride, eff ConfigDoc, st *state) error {
	if a.file == nil || len(a.file.FileFields) == 0 {
		return nil
	}
	var changed []string
	if st != nil && st.cfg != nil {
		changed = DiffConfig(eff, st.cfg.Doc()).Fields()
	} else {
		changed = ov.Fields()
	}
	for _, f := range ov.Fields() {
		if slices.Contains(a.file.FileFields, f) && slices.Contains(changed, f) {
			where := "--ai-config"
			if a.filePath != "" {
				where = a.filePath
			}
			return withDetail(ErrFileField, "%s is set by the assistant configuration file (Helm ai.config, or %s outside a cluster) and cannot be changed in the console: change it there", f, where)
		}
	}
	return nil
}

// ResetConfig deletes the web configuration overrides so the file configuration
// (or none) applies again. Console-entered API keys are preserved (bound to
// their endpoints so they are never sent to a different server).
func (a *Admin) ResetConfig(ctx context.Context) ([]KeyClear, error) {
	return a.ResetConfigWithKeys(ctx, false)
}

// ResetConfigWithKeys deletes the web configuration overrides; when resetKeys
// is true, it also deletes all console-entered API keys (shared, personal, and
// Prometheus secret).
func (a *Admin) ResetConfigWithKeys(ctx context.Context, resetKeys bool) ([]KeyClear, error) {
	var clears []KeyClear
	err := a.write(ctx, func(*state) error {
		var perr error
		clears, perr = a.store.deleteDoc(ctx, resetKeys)
		return storeErr(perr)
	})
	if err != nil {
		return nil, err
	}
	return clears, nil
}

func providerOf(st *state, id string) *ProviderConfig {
	for i := range st.cfg.Providers {
		if st.cfg.Providers[i].ID == id {
			return &st.cfg.Providers[i]
		}
	}
	return nil
}

// SetSharedKey stores the shared key of a provider of the configuration in
// effect.
func (a *Admin) SetSharedKey(ctx context.Context, provider, key string) error {
	key, err := CleanKey(key)
	if err != nil {
		return err
	}
	return a.write(ctx, func(st *state) error {
		p := providerOf(st, provider)
		if p == nil {
			return ErrUnknownProvider
		}
		return storeErr(a.store.setShared(ctx, provider, key, providerFP(p)))
	})
}

// DeleteSharedKey deletes the shared key stored on the web; a key from the
// file then applies again.
func (a *Admin) DeleteSharedKey(ctx context.Context, provider string) error {
	return a.write(ctx, func(st *state) error {
		if providerOf(st, provider) == nil {
			return ErrUnknownProvider
		}
		return storeErr(a.store.deleteEntry(ctx, sharedEntry(provider)))
	})
}

// SetUserKey stores user's own key for a provider that allows it.
func (a *Admin) SetUserKey(ctx context.Context, user, provider, key string) error {
	if err := a.writable(); err != nil {
		return err
	}
	if !validUsername(user) {
		return ErrUnknownProvider
	}
	key, err := CleanKey(key)
	if err != nil {
		return err
	}
	return a.write(ctx, func(st *state) error {
		p := providerOf(st, provider)
		switch {
		case p == nil:
			return ErrUnknownProvider
		case !p.AllowUserKeys:
			return ErrUserKeysDisabled
		}
		return storeErr(a.store.setUser(ctx, user, provider, key, providerFP(p)))
	})
}

// DeleteUserKey deletes user's own key for a provider.
func (a *Admin) DeleteUserKey(ctx context.Context, user, provider string) error {
	if err := a.writable(); err != nil {
		return err
	}
	return a.write(ctx, func(st *state) error {
		if providerOf(st, provider) == nil {
			return ErrUnknownProvider
		}
		return storeErr(a.store.deleteEntry(ctx, userEntry(user, provider)))
	})
}

// KeyOwners lists the usernames that have a personal key stored, as read
// last, so that keys of accounts deleted elsewhere (the CLI) can be removed.
func (a *Admin) KeyOwners() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return sortedNames(a.cur.user)
}

// DeleteUser deletes every key of user (the account was deleted, or a new
// account got the name). It works with the assistant off too.
func (a *Admin) DeleteUser(ctx context.Context, user string) error {
	if a.store == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.store.deleteUser(ctx, user); err != nil {
		return storeErr(err)
	}
	return storeErr(a.reloadLocked(ctx))
}

// AdminView is the answer of GET /api/admin/ai (AdminAIView in docs/api.md).
type AdminView struct {
	Enabled bool      `json:"enabled"`
	Source  string    `json:"source"`
	Config  ConfigDoc `json:"config"`
	// Keys is where the shared key of each provider comes from.
	Keys map[string]string `json:"keys"`
	// UserKeys counts the personal keys stored per provider.
	UserKeys map[string]int `json:"userKeys"`
	Groups   []string       `json:"groups"`
	// MetricsSecret is where the Prometheus secret comes from: SourceWeb,
	// SourceFile, SourceNone, SourceStale, or "" when there is no Prometheus
	// or it needs no secret.
	MetricsSecret string     `json:"metricsSecret"`
	Usage         []UsageRow `json:"usage"`
	UsageSince    string     `json:"usageSince"`
	// UsageStore is where the usage is counted: UsageSecret, UsageFile or
	// UsageMemory.
	UsageStore string `json:"usageStore"`
	File       string `json:"file"`
	// Writable is false when changes cannot be stored (see StoreProblem).
	Writable     bool   `json:"writable"`
	StoreProblem string `json:"storeProblem,omitempty"`
	// OverriddenFields lists which fields of ai.config are overridden in k9w-ai.
	OverriddenFields []string `json:"overriddenFields,omitempty"`
	// FileFields lists the fields the file configuration (Helm ai.config,
	// --ai-config) sets, with the names of OverriddenFields: the console shows
	// them disabled and PUT /api/admin/ai/config refuses to change them.
	FileFields []string `json:"fileFields,omitempty"`
	// StaleGroups lists groups referenced in stored AI config that are no
	// longer in auth.groups.
	StaleGroups []string `json:"staleGroups,omitempty"`
	// ConfigWarning is set when the stored web AI configuration failed to load
	// or validate and k9w fell back to fail-closed mode.
	ConfigWarning string `json:"configWarning,omitempty"`
}

// View re-reads the store and describes the configuration in effect. A read
// error falls back to what was read last.
func (a *Admin) View(ctx context.Context) AdminView {
	a.mu.Lock()
	if err := a.reloadLocked(ctx); err != nil {
		a.log.Warn("ai store: cannot read the stored assistant settings", "err", err)
	}
	st, cur := a.st, a.cur
	a.mu.Unlock()

	v := AdminView{
		Enabled: a.svc != nil && a.svc.Enabled(), Source: st.source, Config: st.cfg.Doc(),
		Keys: map[string]string{}, UserKeys: map[string]int{}, Groups: slices.Clone(a.groups()),
		Usage: []UsageRow{}, File: a.filePath, Writable: a.store != nil,
		OverriddenFields: slices.Clone(st.overriddenFields),
		FileFields:       a.fileFields(),
		StaleGroups:      slices.Clone(st.staleGroups),
		ConfigWarning:    st.configWarning,
	}
	if v.Groups == nil {
		v.Groups = []string{}
	}
	if a.store == nil {
		v.StoreProblem = a.problem
	}
	for _, p := range st.cfg.Providers {
		v.Keys[p.ID] = SourceNone
		if r, ok := st.shared[p.ID]; ok {
			v.Keys[p.ID] = r.source
		} else if st.staleShared[p.ID] {
			v.Keys[p.ID] = SourceStale
		}
		n := 0
		for _, keys := range cur.user {
			if keys[p.ID] != "" {
				n++
			}
		}
		if n > 0 {
			v.UserKeys[p.ID] = n
		}
	}
	if pc := st.cfg.Prom(); pc != nil && pc.Auth.Type != PromAuthNone {
		switch {
		case st.promSecret.key != "":
			v.MetricsSecret = st.promSecret.source
		case st.stalePromSecret:
			v.MetricsSecret = SourceStale
		default:
			v.MetricsSecret = SourceNone
		}
	}
	since := a.created
	v.UsageStore = UsageMemory
	if a.svc != nil {
		v.Usage = a.svc.Usage()
		since = a.svc.UsageSince()
		v.UsageStore = a.svc.UsageStore()
	}
	v.UsageSince = since.UTC().Format(time.RFC3339)
	return v
}

// UserKeyInfo is one provider in GET /api/ai/keys.
type UserKeyInfo struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Type          string `json:"type"`
	AllowUserKeys bool   `json:"allowUserKeys"`
	HasOwnKey     bool   `json:"hasOwnKey"`
	HasSharedKey  bool   `json:"hasSharedKey"`
	// OwnKeyStale and SharedKeyStale say that a key is stored but was entered
	// for another endpoint than the provider has now: it is not used until it
	// is entered again.
	OwnKeyStale    bool `json:"ownKeyStale,omitempty"`
	SharedKeyStale bool `json:"sharedKeyStale,omitempty"`
}

// UserKeys lists the providers in effect with the state of user's keys.
func (a *Admin) UserKeys(user string) ([]UserKeyInfo, error) {
	if err := a.writable(); err != nil {
		return nil, err
	}
	a.mu.Lock()
	st := a.st
	a.mu.Unlock()
	out := []UserKeyInfo{}
	for _, p := range st.cfg.Providers {
		_, shared := st.shared[p.ID]
		out = append(out, UserKeyInfo{
			ID: p.ID, Label: p.Label, Type: p.Type, AllowUserKeys: p.AllowUserKeys,
			HasOwnKey: st.user[user][p.ID] != "", HasSharedKey: shared,
			OwnKeyStale: st.staleUser[user][p.ID], SharedKeyStale: st.staleShared[p.ID],
		})
	}
	return out, nil
}

// ProbeTarget is the host and port a probe of a provider of this type and base
// URL connects to ("" when the URL does not parse): the only thing the audit
// log says about the target.
func ProbeTarget(typ, baseURL string) (host, port string) {
	if baseURL == "" {
		switch typ {
		case "anthropic":
			baseURL = anthropicDefaultBase
		case "openai":
			baseURL = openAIDefaultBase
		}
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return "", ""
	}
	port = u.Port()
	if port == "" && u.Scheme == "https" {
		port = "443"
	} else if port == "" && u.Scheme == "http" {
		port = "80"
	}
	return strings.ToLower(u.Hostname()), port
}

// ProviderTarget is ProbeTarget of a saved provider.
func (a *Admin) ProviderTarget(id string) (host, port string) {
	a.mu.Lock()
	st := a.st
	a.mu.Unlock()
	if p := providerOf(st, id); p != nil {
		return ProbeTarget(p.Type, p.BaseURL)
	}
	return "", ""
}

// CheckTimeout bounds one check.
const CheckTimeout = 20 * time.Second

// CheckResult is the answer of a check: OK with the time taken, or a short
// message that never contains the key.
type CheckResult struct {
	OK    bool
	Took  time.Duration
	Error string
}

// Check sends the connectivity request to one model with the shared key (web,
// then file). Unknown provider or model: ErrUnknownProvider.
func (a *Admin) Check(ctx context.Context, provider, model string) (CheckResult, error) {
	if a.svc == nil {
		return CheckResult{}, ErrDisabled
	}
	a.mu.Lock()
	st := a.st
	a.mu.Unlock()
	p := providerOf(st, provider)
	if p == nil {
		return CheckResult{}, ErrUnknownProvider
	}
	var m *ModelConfig
	for i := range p.Models {
		if p.Models[i].ID == model {
			m = &p.Models[i]
		}
	}
	if m == nil {
		return CheckResult{}, withDetail(ErrUnknownProvider, "provider %q has no model %q", provider, model)
	}
	r := st.shared[provider]
	if r.key == "" && p.Type == "anthropic" {
		return CheckResult{Error: "no shared key: set one first"}, nil
	}
	prov, err := a.svc.build(p, r.key)
	if err != nil {
		return CheckResult{Error: "the provider is not set up correctly"}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()
	start := time.Now()
	if _, err := Probe(ctx, prov, m); err != nil {
		a.log.Info("ai check failed", "provider", provider, "model", model)
		return CheckResult{Error: ProbeError(err, CheckTimeout)}, nil
	}
	return CheckResult{OK: true, Took: time.Since(start)}, nil
}

// ModelsQuery is the input of Admin.ListModels.
type ModelsQuery struct {
	Type          string
	BaseURL       string
	AllowInsecure bool
	// APIKey is a key typed in the console and not saved yet; it wins over the
	// stored one.
	APIKey string
	// ProviderID names a provider whose stored shared key is used when APIKey
	// is empty and BaseURL is that provider's saved base URL.
	ProviderID string
}

// sameBase reports whether two base URLs of one type are the same server.
func sameBase(typ, a, b string) bool {
	return strings.EqualFold(normBase(typ, a), normBase(typ, b))
}

// normBase is base without trailing slashes, or the type's default when empty.
func normBase(typ, s string) string {
	s = strings.TrimRight(s, "/")
	if s == "" {
		switch typ {
		case "openai":
			return openAIDefaultBase
		case "anthropic":
			return anthropicDefaultBase
		}
	}
	return s
}

// draftKey resolves the key of a request about a provider that may not be
// saved yet: the typed key, else the stored shared key of q.ProviderID, but
// only when the type, base URL and allowInsecure are the saved ones, so the
// stored key is never sent to another server by a call that needs no step-up.
func (a *Admin) draftKey(q ModelsQuery) (string, error) {
	key := strings.TrimSpace(q.APIKey)
	if key != "" {
		if _, err := CleanKey(key); err != nil {
			return "", &ModelsError{Invalid: true, Message: ErrInvalidKey.Error()}
		}
		return key, nil
	}
	if q.ProviderID == "" {
		return "", nil
	}
	a.mu.Lock()
	st := a.st
	a.mu.Unlock()
	if p := providerOf(st, q.ProviderID); p != nil {
		if r := st.shared[q.ProviderID]; r.key != "" {
			if p.Type == q.Type && p.AllowInsecure == q.AllowInsecure && sameBase(q.Type, p.BaseURL, q.BaseURL) {
				return r.key, nil
			}
			return "", &ModelsError{Invalid: true, Message: "the saved key is only used with the saved type, base URL and allowInsecure; save the provider first, or type the key"}
		}
	}
	return "", nil
}

// ListModels lists the models of a provider that may not be saved yet. The
// stored key is only ever sent to the base URL it was stored for, so this
// call, which needs no step-up, cannot be used to send it elsewhere.
func (a *Admin) ListModels(ctx context.Context, q ModelsQuery) ([]ListedModel, error) {
	key, err := a.draftKey(q)
	if err != nil {
		return nil, err
	}
	out, err := ListModels(ctx, q.Type, q.BaseURL, q.AllowInsecure, key, a.hc)
	if err != nil {
		a.log.Info("ai model list failed", "type", q.Type, "provider", q.ProviderID)
	}
	return out, err
}

// DraftCheckTimeout bounds one check of a model of an unsaved provider.
const DraftCheckTimeout = 15 * time.Second

// DraftCheck is the input of Admin.CheckDraft: a model and the provider as
// the console shows it now, saved or not.
type DraftCheck struct {
	ModelsQuery
	Model     string
	Effort    string
	MaxTokens int
}

// CheckDraft sends the tiny connectivity request of Check to one model of a
// provider that may not be saved yet. Key rules are those of ListModels. A
// request that is wrong in itself (type, base URL, model id, effort, max
// tokens, key) is a *ModelsError with Invalid set; a provider that answers
// badly is a CheckResult with the error text (never the key).
func (a *Admin) CheckDraft(ctx context.Context, q DraftCheck) (CheckResult, error) {
	key, err := a.draftKey(q.ModelsQuery)
	if err != nil {
		return CheckResult{}, err
	}
	pc := ProviderConfig{
		ID: "draft", Type: q.Type, BaseURL: q.BaseURL, AllowInsecure: q.AllowInsecure,
		Models: []ModelConfig{{ID: q.Model, Effort: q.Effort, MaxTokens: q.MaxTokens}},
	}
	if err := pc.check(); err != nil {
		msg := strings.TrimPrefix(err.Error(), `ai config: provider "draft": `)
		return CheckResult{}, &ModelsError{Invalid: true, Message: msg}
	}
	if pc.Type == "anthropic" && key == "" {
		return CheckResult{Error: "no key: type one, or set the shared key first"}, nil
	}
	pc.key = key
	prov, _ := pc.newProvider(a.hc, a.log)
	ctx, cancel := context.WithTimeout(ctx, DraftCheckTimeout)
	defer cancel()
	start := time.Now()
	if _, err := Probe(ctx, prov, &pc.Models[0]); err != nil {
		a.log.Info("ai draft check failed", "type", q.Type, "provider", q.ProviderID, "model", q.Model)
		return CheckResult{Error: ProbeError(err, DraftCheckTimeout)}, nil
	}
	return CheckResult{OK: true, Took: time.Since(start)}, nil
}

// ConfigSummary is the audit detail of a configuration: "providers=2 models=5
// groups=k9w:super-admin,k9w:editor questionLog=refused", without the groups when
// they do not fit.
func ConfigSummary(c *Config) string {
	models := 0
	for _, p := range c.Providers {
		models += len(p.Models)
	}
	s := fmt.Sprintf("providers=%d models=%d", len(c.Providers), models)
	g := strings.Join(c.AllowedGroups, ",")
	ql := " questionLog=" + c.QuestionLogLevel()
	if len(s)+len(" groups=")+len(g)+len(ql) <= 160 {
		s += " groups=" + g
	}
	return s + ql
}
