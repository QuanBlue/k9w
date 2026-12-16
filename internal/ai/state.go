package ai

import (
	"sync"

	"github.com/QuanBlue/k9w/internal/roles"
)

// Which API key a model call uses (ModelInfo.Key).
const (
	KeyOwn    = "own"    // the person's own key for the provider
	KeyShared = "shared" // the key stored on the web, else the file's
	KeyNone   = "none"   // no key: fine for a local openai server, not for anthropic
)

// Where a configuration or a shared key comes from (AdminView).
const (
	SourceWeb  = "web"
	SourceFile = "file"
	SourceNone = "none"
	// SourceStale: a key is stored but was entered for another endpoint; it is
	// not used until it is entered again.
	SourceStale = "stale"
)

// state is the effective configuration of the Service with every key it may
// use. It is never changed once built: Service.setState swaps the whole of it,
// and a turn keeps the state it started with until it ends.
type state struct {
	cfg    *Config
	source string
	// gen numbers the states of one Service; the provider cache is only valid
	// for the current one.
	gen uint64
	// shared is the shared key per provider id, web before file.
	shared map[string]keyRef
	// user is username -> provider id -> the person's own key.
	user map[string]map[string]string
	// staleShared and staleUser are the stored keys (web) kept out of use
	// because they were entered for another endpoint than the provider has
	// now: they must be entered again.
	staleShared map[string]bool
	staleUser   map[string]map[string]bool
	// userKeys is false when personal keys cannot exist (dev mode, no store).
	userKeys bool

	// promSecret is the bearer token or basic password of the Prometheus of
	// cfg, web before file; stalePromSecret says a stored one was entered for
	// another server and is not used.
	promSecret      keyRef
	stalePromSecret bool
	// prom is the query client of the Prometheus of cfg, built on first use.
	promMu sync.Mutex
	prom   *promClient

	// overriddenFields lists the fields overridden in k9w-ai when a web
	// configuration is active.
	overriddenFields []string
	// staleGroups lists groups referenced in stored AI config that are no
	// longer in auth.groups.
	staleGroups []string
	// configWarning is non-empty when the stored web configuration could not
	// be loaded or validated (in which case k9w fails closed instead of
	// falling back to the file configuration).
	configWarning string
}

type keyRef struct{ key, source string }

// fileState is the state of a file configuration alone (or of none).
func fileState(cfg *Config) *state {
	st := &state{cfg: cfg, source: SourceFile, shared: map[string]keyRef{}}
	if len(cfg.Providers) == 0 {
		st.source = SourceNone
	}
	for _, p := range cfg.Providers {
		if p.key != "" {
			st.shared[p.ID] = keyRef{p.key, SourceFile}
		}
	}
	if p := cfg.Prom(); p != nil && p.secret != "" {
		st.promSecret = keyRef{p.secret, SourceFile}
	}
	return st
}

// buildState combines the file configuration (nil when there is none) with
// what the store holds. A stored document replaces the file configuration;
// the file still gives the key of a provider with the same id.
func buildState(file *Config, web stored, webCfg *Config, userKeys bool) *state {
	st := &state{
		shared: map[string]keyRef{}, user: map[string]map[string]string{}, userKeys: userKeys,
		staleShared: map[string]bool{}, staleUser: map[string]map[string]bool{},
	}
	switch {
	case webCfg != nil:
		st.cfg, st.source = webCfg, SourceWeb
	case file != nil:
		st.cfg, st.source = file, SourceFile
	default:
		st.cfg, st.source = EmptyConfig(), SourceNone
	}
	fileBy := map[string]*ProviderConfig{}
	if file != nil {
		for i := range file.Providers {
			fileBy[file.Providers[i].ID] = &file.Providers[i]
		}
	}
	for _, p := range st.cfg.Providers {
		want := providerFP(&p)
		k := web.shared[p.ID]
		if k != "" && bindOK(web.sharedBind[p.ID], want) {
			st.shared[p.ID] = keyRef{k, SourceWeb}
			continue
		}
		if k != "" {
			st.staleShared[p.ID] = true
		}
		if fp := fileBy[p.ID]; fp != nil && fp.key != "" && fileKeyFits(fp, &p) {
			st.shared[p.ID] = keyRef{fp.key, SourceFile}
		}
	}
	if pc := st.cfg.Prom(); pc != nil && pc.Auth.Type != PromAuthNone {
		fp := file.Prom()
		switch k := web.promSecret; {
		case k != "" && bindOK(web.promBind, promFP(pc)):
			st.promSecret = keyRef{k, SourceWeb}
		default:
			if k != "" {
				st.stalePromSecret = true
			}
			if fp != nil && fp.secret != "" && promFP(fp) == promFP(pc) {
				st.promSecret = keyRef{fp.secret, SourceFile}
			}
		}
	}
	for u, m := range web.user {
		for _, p := range st.cfg.Providers {
			k := m[p.ID]
			if k == "" {
				continue
			}
			if bindOK(web.userBind[u][p.ID], providerFP(&p)) {
				if st.user[u] == nil {
					st.user[u] = map[string]string{}
				}
				st.user[u][p.ID] = k
				continue
			}
			if st.staleUser[u] == nil {
				st.staleUser[u] = map[string]bool{}
			}
			st.staleUser[u][p.ID] = true
		}
	}
	return st
}

// bindOK says whether a key recorded for endpoint rec may be used for the
// endpoint want. A key with no record (stored before keys were bound) is taken
// as entered for the endpoint it first meets; see Store.adoptBindings.
func bindOK(rec, want string) bool { return rec == "" || rec == want }

// unbound lists, as fingerprints, the endpoints that the stored keys without a
// record apply to in cfg.
func unbound(web stored, cfg *Config) (shared map[string]string, user map[string]map[string]string) {
	shared, user = map[string]string{}, map[string]map[string]string{}
	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		if web.shared[p.ID] != "" && web.sharedBind[p.ID] == "" {
			shared[p.ID] = providerFP(p)
		}
		for u, m := range web.user {
			if m[p.ID] != "" && web.userBind[u][p.ID] == "" {
				if user[u] == nil {
					user[u] = map[string]string{}
				}
				user[u][p.ID] = providerFP(p)
			}
		}
	}
	return shared, user
}

// fileKeyFits reports whether the key the file gives to fp may be used for p,
// the provider of the same id in the configuration in effect: only when p
// sends its requests to the same server in the same way, so that a web
// configuration cannot make a file or Helm key follow the id to another host.
func fileKeyFits(fp, p *ProviderConfig) bool {
	return fp.Type == p.Type && fp.AllowInsecure == p.AllowInsecure && sameBase(fp.Type, fp.BaseURL, p.BaseURL)
}

// EmptyConfig is the configuration with no provider: the assistant is on but
// offers no model until an admin adds one.
func EmptyConfig() *Config {
	c := &Config{AllowedGroups: append([]string(nil), DefaultAllowedGroups...)}
	c.Limits = defaultLimits()
	c.Limits.ToolCallsPerTurn = DefaultToolCallsPerTurn
	return c
}

// failClosedConfig disables assistant access safely when a stored web
// configuration is corrupt or invalid (instead of falling back to a potentially
// wider file configuration).
func failClosedConfig() *Config {
	c := &Config{AllowedGroups: []string{roles.SuperAdmin}}
	c.Limits = defaultLimits()
	c.Limits.ToolCallsPerTurn = DefaultToolCallsPerTurn
	return c
}

// keyFor is the key a call to pc made by user uses, and which kind it is.
func (st *state) keyFor(pc *ProviderConfig, user string) (key, kind string) {
	if st.userKeys && pc.AllowUserKeys {
		if k := st.user[user][pc.ID]; k != "" {
			return k, KeyOwn
		}
	}
	if r, ok := st.shared[pc.ID]; ok {
		return r.key, KeyShared
	}
	return "", KeyNone
}

// usable reports whether pc can be called with a key of this kind: only an
// openai-type provider (a local server) works without a key.
func usable(pc *ProviderConfig, kind string) bool {
	return kind != KeyNone || pc.Type != "anthropic"
}

// limitsFor resolves the rate limits of one turn. A turn on the person's own
// key has OwnKeyLimits. Otherwise UserLimits[user] if present, else for each
// limit the most permissive value among the person's groups in GroupLimits
// (0, no limit, beats any number), else Limits.
func (c *Config) limitsFor(user string, groups []string, own bool) RateLimits {
	if own {
		return c.OwnKeyLimits
	}
	if l, ok := c.UserLimits[user]; ok {
		return l
	}
	var out RateLimits
	found := false
	for _, g := range groups {
		l, ok := c.GroupLimits[g]
		if !ok {
			continue
		}
		if !found {
			out, found = l, true
			continue
		}
		out.RequestsPerMinute = permissive(out.RequestsPerMinute, l.RequestsPerMinute)
		out.TokensPerDay = permissive(out.TokensPerDay, l.TokensPerDay)
	}
	if found {
		return out
	}
	return RateLimits{RequestsPerMinute: c.Limits.RequestsPerMinute, TokensPerDay: c.Limits.TokensPerDay}
}

func permissive(a, b int) int {
	if a == 0 || b == 0 {
		return 0
	}
	return max(a, b)
}

// toolLimit is the tool-call cap of one turn.
func (c *Config) toolLimit() int {
	if n := c.Limits.ToolCallsPerTurn; n > 0 {
		return n
	}
	return DefaultToolCallsPerTurn
}

// usageKey is the limiter key of user's usage; turns on the person's own key
// are counted apart.
func usageKey(user string, own bool) string {
	if own {
		return "o\x00" + user
	}
	return "s\x00" + user
}
