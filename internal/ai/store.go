package ai

import (
	"context"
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
	maxStoreRetries = 10
)

func sharedEntry(provider string) string { return entrySharedPfx + provider }
func userEntry(user, provider string) string {
	return entryUserPfx + user + "." + provider
}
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
	doc    *ConfigDoc                   // nil: no web configuration
	shared map[string]string            // provider -> key
	user   map[string]map[string]string // username -> provider -> key
}

// load reads and opens everything. An entry that does not open or parse is
// left out with one warning naming the entry, never its content: a damaged
// key counts as no key and never stops the server.
func (s *Store) load(ctx context.Context) (stored, error) {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return stored{}, err
	}
	out := stored{shared: map[string]string{}, user: map[string]map[string]string{}}
	for _, name := range sortedNames(snap.Data) {
		raw := snap.Data[name]
		switch {
		case name == entryConfig:
			d, err := DecodeDoc(raw)
			if err != nil {
				s.log.Warn("ai store: the stored assistant configuration is unreadable; ignoring it", "entry", name)
				continue
			}
			out.doc = &d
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

// putDoc stores d and deletes every key of a provider d does not have.
func (s *Store) putDoc(ctx context.Context, d ConfigDoc) error {
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, p := range d.Providers {
		keep[p.ID] = true
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		data[entryConfig] = raw
		dropKeysExcept(data, keep)
		return nil
	})
}

// deleteDoc removes the web configuration and the keys of every provider not
// in keep (the providers of the file configuration).
func (s *Store) deleteDoc(ctx context.Context, keep map[string]bool) error {
	return s.mutate(ctx, func(data map[string][]byte) error {
		delete(data, entryConfig)
		dropKeysExcept(data, keep)
		return nil
	})
}

func dropKeysExcept(data map[string][]byte, keep map[string]bool) {
	for name := range data {
		if p, ok := strings.CutPrefix(name, entrySharedPfx); ok && !keep[p] {
			delete(data, name)
		}
		if _, p, ok := parseUserEntry(name); ok && !keep[p] {
			delete(data, name)
		}
	}
}

// setShared seals and stores the shared key of provider.
func (s *Store) setShared(ctx context.Context, provider, key string) error {
	sealed, err := store.Seal(s.key, sharedAAD(provider), []byte(key))
	if err != nil {
		return fmt.Errorf("ai store: sealing a key: %w", err)
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		data[sharedEntry(provider)] = sealed
		return nil
	})
}

// setUser seals and stores user's own key for provider.
func (s *Store) setUser(ctx context.Context, user, provider, key string) error {
	sealed, err := store.Seal(s.key, userAAD(user, provider), []byte(key))
	if err != nil {
		return fmt.Errorf("ai store: sealing a key: %w", err)
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		data[userEntry(user, provider)] = sealed
		return nil
	})
}

// deleteEntry removes one entry; a missing entry is not an error.
func (s *Store) deleteEntry(ctx context.Context, name string) error {
	return s.mutate(ctx, func(data map[string][]byte) error {
		delete(data, name)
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
