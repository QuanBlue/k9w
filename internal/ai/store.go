package ai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"strings"

	"github.com/QuanBlue/k9w/internal/store"
)

// Store keeps what the admin console saves for the assistant in a
// store.Backend (file ai.json in local mode, Secret k9w-ai in the cluster):
//
//	config                      the ConfigDoc as JSON
//	key.<provider>              a shared API key
//	ukey.<username>.<provider>  a person's own API key
//	prom.secret                 the bearer token or password of the Prometheus
//
// Keys are sealed with AES-256-GCM (store.Seal) under Keys.AI, with the entry
// they belong to as additional data, so a key copied to another entry does not
// open. Usernames may contain '.', provider ids never do: the provider id is
// what follows the last '.'.
type Store struct {
	b   store.Backend
	key []byte
	log *slog.Logger
}

// Entry names and additional data.
const (
	entryConfig     = "config"
	entrySharedPfx  = "key."
	entryUserPfx    = "ukey."
	entryPromSecret = "prom.secret"
	entryBindPfx    = "bind." // bind.<key entry name>: fingerprint of the endpoint the key was entered for
	maxStoreRetries = 10
)

// bindEntry is the entry that records the endpoint of key entry name.
func bindEntry(name string) string { return entryBindPfx + name }

// bindFP is the fingerprint of the endpoint a provider sends its requests to:
// type, normalised base URL and allowInsecure. It is not secret.
func bindFP(typ, baseURL string, insecure bool) string {
	h := sha256.Sum256([]byte(typ + "\x00" + strings.ToLower(normBase(typ, baseURL)) + "\x00" + fmt.Sprint(insecure)))
	return hex.EncodeToString(h[:16])
}

func providerFP(p *ProviderConfig) string { return bindFP(p.Type, p.BaseURL, p.AllowInsecure) }

func sharedEntry(provider string) string { return entrySharedPfx + provider }
func userEntry(user, provider string) string {
	return entryUserPfx + user + "." + provider
}
func promAAD() []byte                  { return []byte("prometheus\x00secret") }
func sharedAAD(provider string) []byte { return []byte("provider\x00" + provider) }
func userAAD(user, provider string) []byte {
	return []byte("user\x00" + user + "\x00" + provider)
}

// parseUserEntry splits "ukey.<user>.<provider>".
func parseUserEntry(name string) (user, provider string, ok bool) {
	rest, ok := strings.CutPrefix(name, entryUserPfx)
	if !ok {
		return "", "", false
	}
	i := strings.LastIndexByte(rest, '.')
	if i <= 0 || i == len(rest)-1 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

// NewStore returns the store on b; key is the 32-byte Keys.AI.
func NewStore(b store.Backend, key []byte, log *slog.Logger) (*Store, error) {
	if b == nil {
		return nil, errors.New("ai store: no backend")
	}
	if len(key) != store.KeySize {
		return nil, errors.New("ai store: the encryption key must be 32 bytes")
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Store{b: b, key: key, log: log}, nil
}

// stored is one read of the store, with the keys opened.
type stored struct {
	override *ConfigOverride              // nil: no web configuration
	docErr   string                       // non-empty when entryConfig exists but could not be decoded
	shared   map[string]string            // provider -> key
	user     map[string]map[string]string // username -> provider -> key
	// sharedBind and userBind are the endpoint fingerprints the keys were
	// entered for (bindFP); a key with none predates them.
	sharedBind map[string]string
	userBind   map[string]map[string]string
	// promSecret is the Prometheus secret and promBind the fingerprint of the
	// server it was entered for (promFP).
	promSecret, promBind string
	// version is the backend version that was read.
	version string
}

// version is the backend version of what is stored now.
func (s *Store) version(ctx context.Context) (string, error) {
	snap, err := s.b.Load(ctx)
	return snap.Version, err
}

// load reads and opens everything. An entry that does not open or parse is
// left out with one warning naming the entry, never its content: a damaged
// key counts as no key and never stops the server.
func (s *Store) load(ctx context.Context) (stored, error) {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return stored{}, err
	}
	out := stored{
		shared: map[string]string{}, user: map[string]map[string]string{},
		sharedBind: map[string]string{}, userBind: map[string]map[string]string{},
		version: snap.Version,
	}
	for _, name := range sortedNames(snap.Data) {
		raw := snap.Data[name]
		switch {
		case strings.HasPrefix(name, entryBindPfx):
			inner := strings.TrimPrefix(name, entryBindPfx)
			if inner == entryPromSecret {
				out.promBind = string(raw)
			} else if p, ok := strings.CutPrefix(inner, entrySharedPfx); ok {
				out.sharedBind[p] = string(raw)
			} else if u, p, ok := parseUserEntry(inner); ok {
				if out.userBind[u] == nil {
					out.userBind[u] = map[string]string{}
				}
				out.userBind[u][p] = string(raw)
			}
		case name == entryConfig:
			ov, err := DecodeOverride(raw)
			if err != nil {
				s.log.Warn("ai store: the stored assistant configuration is unreadable", "entry", name, "err", err)
				out.docErr = err.Error()
				continue
			}
			out.override = &ov
		case name == entryPromSecret:
			k, err := store.Open(s.key, promAAD(), raw)
			if err != nil || !validKey(string(k)) {
				s.log.Warn("ai store: the stored Prometheus secret does not decrypt; treating it as unset", "entry", name)
				continue
			}
			out.promSecret = string(k)
		case strings.HasPrefix(name, entrySharedPfx):
			p := strings.TrimPrefix(name, entrySharedPfx)
			k, err := store.Open(s.key, sharedAAD(p), raw)
			if err != nil || !validKey(string(k)) {
				s.log.Warn("ai store: a stored API key does not decrypt; treating it as unset", "entry", name)
				continue
			}
			out.shared[p] = string(k)
		case strings.HasPrefix(name, entryUserPfx):
			u, p, ok := parseUserEntry(name)
			if !ok {
				s.log.Warn("ai store: unexpected entry; ignoring it", "entry", name)
				continue
			}
			k, err := store.Open(s.key, userAAD(u, p), raw)
			if err != nil || !validKey(string(k)) {
				s.log.Warn("ai store: a stored API key does not decrypt; treating it as unset", "entry", name)
				continue
			}
			if out.user[u] == nil {
				out.user[u] = map[string]string{}
			}
			out.user[u][p] = string(k)
		}
	}
	return out, nil
}

// mutate runs a compare-and-swap loop over the whole blob, like
// store.UserStore does. fn may run more than once.
func (s *Store) mutate(ctx context.Context, fn func(data map[string][]byte) error) error {
	for range maxStoreRetries {
		snap, err := s.b.Load(ctx)
		if err != nil {
			return err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		if err := fn(data); err != nil {
			return err
		}
		err = s.b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return ErrStoreConflict
}

// KeyClear says which stored keys of one provider were deleted because the
// provider's endpoint (type, base URL or allowInsecure) changed, or because
// the provider is not what the key was entered for.
type KeyClear struct {
	Provider string
	// Shared is true when the shared key stored on the web was deleted.
	Shared bool
	// Users is how many personal keys were deleted.
	Users int
	// Metrics is true for the Prometheus secret (Provider is then empty).
	Metrics bool
}

// sameEndpoint reports whether two providers send their requests to the same
// server in the same way: a stored key is bound to it.
func sameEndpoint(a, b ProviderDoc) bool {
	return a.Type == b.Type && a.AllowInsecure == b.AllowInsecure && sameBase(a.Type, a.BaseURL, b.BaseURL)
}

// rebindKeys deletes from data the keys that must not outlive a change of
// configuration: those of a provider next does not have, and those of a
// provider whose endpoint is not the one it had in old (a provider old does
// not have, or an old that is unknown, counts as changed). It returns the
// deletions caused by an endpoint change, so that they can be audited.
func rebindKeys(data map[string][]byte, old []ProviderDoc, next []ProviderDoc) []KeyClear {
	oldBy := map[string]ProviderDoc{}
	for _, p := range old {
		oldBy[p.ID] = p
	}
	nextBy := map[string]ProviderDoc{}
	for _, p := range next {
		nextBy[p.ID] = p
	}
	// drop says whether the keys of provider id are deleted, and whether it is
	// because of an endpoint change (to be reported).
	drop := func(id string) (del, report bool) {
		n, ok := nextBy[id]
		if !ok {
			return true, false
		}
		o, ok := oldBy[id]
		return !ok || !sameEndpoint(o, n), true
	}
	clears := map[string]*KeyClear{}
	note := func(id string) *KeyClear {
		c := clears[id]
		if c == nil {
			c = &KeyClear{Provider: id}
			clears[id] = c
		}
		return c
	}
	for name := range data {
		if p, ok := strings.CutPrefix(name, entrySharedPfx); ok {
			if del, rep := drop(p); del {
				delete(data, name)
				delete(data, bindEntry(name))
				if rep {
					note(p).Shared = true
				}
			}
			continue
		}
		if _, p, ok := parseUserEntry(name); ok {
			if del, rep := drop(p); del {
				delete(data, name)
				delete(data, bindEntry(name))
				if rep {
					note(p).Users++
				}
			}
		}
	}
	out := make([]KeyClear, 0, len(clears))
	for _, id := range sortedNames(clears) {
		out = append(out, *clears[id])
	}
	return out
}

// storedProviders is the effective providers of the document in data (falling
// back to fallback when a partial override does not override providers): known
// is false when there is none, or it does not parse (then nothing is known of
// what the keys were entered for).
func storedProviders(data map[string][]byte, fallback []ProviderDoc) (ps []ProviderDoc, known bool) {
	raw, ok := data[entryConfig]
	if !ok {
		return nil, false
	}
	ov, err := DecodeOverride(raw)
	if err != nil {
		return nil, false
	}
	if ov.Providers != nil {
		return *ov.Providers, true
	}
	return fallback, true
}

// storedPromFP is the fingerprint of the Prometheus of the document in data,
// falling back to fallbackProm when a partial override does not override
// metrics; "" when there is none or it does not parse.
func storedPromFP(data map[string][]byte, fallbackProm *PrometheusDoc) string {
	raw, ok := data[entryConfig]
	if !ok {
		return ""
	}
	ov, err := DecodeOverride(raw)
	if err != nil {
		return ""
	}
	if ov.Metrics != nil {
		return promDocFP(ov.Metrics.Prometheus)
	}
	return promDocFP(fallbackProm)
}

// rebindProm deletes the stored Prometheus secret when the server it was
// entered for (old) is not the one next, or next needs none. It reports the
// deletion.
func rebindProm(data map[string][]byte, old, next string, nd *PrometheusDoc) []KeyClear {
	if _, has := data[entryPromSecret]; !has {
		return nil
	}
	if next != "" && next == old && nd != nil && nd.AuthType != PromAuthNone && nd.AuthType != "" {
		return nil
	}
	delete(data, entryPromSecret)
	delete(data, bindEntry(entryPromSecret))
	return []KeyClear{{Metrics: true}}
}

// clearAllConsoleKeys deletes every console-entered API key (shared, personal,
// and Prometheus secret) and their endpoint bindings from data, returning the
// cleared keys for auditing.
func clearAllConsoleKeys(data map[string][]byte) []KeyClear {
	clears := map[string]*KeyClear{}
	note := func(id string) *KeyClear {
		c := clears[id]
		if c == nil {
			c = &KeyClear{Provider: id}
			clears[id] = c
		}
		return c
	}
	var metricsCleared bool
	for name := range data {
		switch {
		case name == entryPromSecret:
			delete(data, name)
			delete(data, bindEntry(name))
			metricsCleared = true
		case strings.HasPrefix(name, entrySharedPfx):
			p := strings.TrimPrefix(name, entrySharedPfx)
			delete(data, name)
			delete(data, bindEntry(name))
			note(p).Shared = true
		case strings.HasPrefix(name, entryUserPfx):
			if _, p, ok := parseUserEntry(name); ok {
				delete(data, name)
				delete(data, bindEntry(name))
				note(p).Users++
			}
		}
	}
	out := make([]KeyClear, 0, len(clears)+1)
	for _, id := range sortedNames(clears) {
		out = append(out, *clears[id])
	}
	if metricsCleared {
		out = append(out, KeyClear{Metrics: true})
	}
	return out
}

// setPromSecret seals and stores the Prometheus secret, bound to fp.
func (s *Store) setPromSecret(ctx context.Context, secret, fp string) error {
	sealed, err := store.Seal(s.key, promAAD(), []byte(secret))
	if err != nil {
		return fmt.Errorf("ai store: sealing a secret: %w", err)
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		data[entryPromSecret] = sealed
		data[bindEntry(entryPromSecret)] = []byte(fp)
		return nil
	})
}

// putDoc stores a full ConfigDoc d (kept for direct store tests).
func (s *Store) putDoc(ctx context.Context, d ConfigDoc, fallback []ProviderDoc, fallbackProm *PrometheusDoc) ([]KeyClear, error) {
	return s.putOverride(ctx, fullDocOverride(d), d, fallback, fallbackProm)
}

// putOverride stores per-field override ov (or deletes entryConfig when ov is
// empty, meaning all fields match the file configuration). In the same write it
// deletes every key of a provider effective does not have and every key of a
// provider whose type, base URL or allowInsecure is not what it was: a key is
// only kept for the server it was entered for.
func (s *Store) putOverride(ctx context.Context, ov ConfigOverride, effective ConfigDoc, fallback []ProviderDoc, fallbackProm *PrometheusDoc) ([]KeyClear, error) {
	var raw []byte
	if !ov.Empty() {
		var err error
		raw, err = json.Marshal(ov)
		if err != nil {
			return nil, err
		}
	}
	var clears []KeyClear
	err := s.mutate(ctx, func(data map[string][]byte) error {
		old, known := storedProviders(data, fallback)
		oldProm := storedPromFP(data, fallbackProm)
		if _, has := data[entryConfig]; !has {
			old, known = fallback, true
			oldProm = promDocFP(fallbackProm)
		}
		if !known {
			old = nil
		}
		if ov.Empty() {
			delete(data, entryConfig)
		} else {
			data[entryConfig] = raw
		}
		clears = rebindKeys(data, old, effective.Providers)
		clears = append(clears, rebindProm(data, oldProm, promDocFP(effective.Metrics.Prometheus), effective.Metrics.Prometheus)...)
		return nil
	})
	return clears, err
}

// deleteDoc removes the web configuration override. Console-entered API keys
// and their endpoint bindings are kept unless resetKeys is true (stored keys
// remain bound to the endpoint they were entered for and are never sent to a
// different endpoint).
func (s *Store) deleteDoc(ctx context.Context, resetKeys bool) ([]KeyClear, error) {
	var clears []KeyClear
	err := s.mutate(ctx, func(data map[string][]byte) error {
		delete(data, entryConfig)
		if resetKeys {
			clears = clearAllConsoleKeys(data)
		}
		return nil
	})
	return clears, err
}

// setShared seals and stores the shared key of provider.
func (s *Store) setShared(ctx context.Context, provider, key, fp string) error {
	sealed, err := store.Seal(s.key, sharedAAD(provider), []byte(key))
	if err != nil {
		return fmt.Errorf("ai store: sealing a key: %w", err)
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		data[sharedEntry(provider)] = sealed
		data[bindEntry(sharedEntry(provider))] = []byte(fp)
		return nil
	})
}

// setUser seals and stores user's own key for provider.
func (s *Store) setUser(ctx context.Context, user, provider, key, fp string) error {
	sealed, err := store.Seal(s.key, userAAD(user, provider), []byte(key))
	if err != nil {
		return fmt.Errorf("ai store: sealing a key: %w", err)
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		data[userEntry(user, provider)] = sealed
		data[bindEntry(userEntry(user, provider))] = []byte(fp)
		return nil
	})
}

// deleteEntry removes one entry; a missing entry is not an error.
func (s *Store) deleteEntry(ctx context.Context, name string) error {
	return s.mutate(ctx, func(data map[string][]byte) error {
		delete(data, name)
		delete(data, bindEntry(name))
		return nil
	})
}

// deleteUser removes every key of user. It writes only when there is one.
func (s *Store) deleteUser(ctx context.Context, user string) error {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return err
	}
	if !hasUserEntry(snap.Data, user) {
		return nil
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		for name := range data {
			if u, _, ok := parseUserEntry(name); ok && u == user {
				delete(data, name)
				delete(data, bindEntry(name))
			}
		}
		return nil
	})
}

func hasUserEntry(data map[string][]byte, user string) bool {
	for name := range data {
		if u, _, ok := parseUserEntry(name); ok && u == user {
			return true
		}
	}
	return false
}

// MaxKeyLen bounds an API key.
const MaxKeyLen = 512

// CleanKey trims k and checks it: 1 to MaxKeyLen printable ASCII characters.
// The error wraps ErrInvalidKey and never contains the key.
func CleanKey(k string) (string, error) {
	k = strings.TrimSpace(k)
	if !validKey(k) {
		return "", ErrInvalidKey
	}
	return k, nil
}

func validKey(k string) bool {
	if k == "" || len(k) > MaxKeyLen {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x20 || k[i] > 0x7e {
			return false
		}
	}
	return true
}

// adoptBindings records, for keys that have no recorded endpoint (stored
// before keys were bound), the endpoint they now apply to: the first load of
// such a key decides, as there is nothing older to compare with. shared is
// provider -> fingerprint; user is username -> provider -> fingerprint. An
// entry that has a binding, or no key, is left alone.
func (s *Store) adoptBindings(ctx context.Context, shared map[string]string, user map[string]map[string]string) error {
	return s.mutate(ctx, func(data map[string][]byte) error {
		adopt := func(name, fp string) {
			if _, ok := data[name]; !ok {
				return
			}
			if _, bound := data[bindEntry(name)]; !bound {
				data[bindEntry(name)] = []byte(fp)
			}
		}
		for p, fp := range shared {
			adopt(sharedEntry(p), fp)
		}
		for u, m := range user {
			for p, fp := range m {
				adopt(userEntry(u, p), fp)
			}
		}
		return nil
	})
}
