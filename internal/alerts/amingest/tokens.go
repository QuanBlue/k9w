package amingest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Token kinds. Only ingest is used by the receiver; read and silence are for
// the API v2 of a later phase.
const (
	KindIngest  = "ingest"
	KindRead    = "read"
	KindSilence = "silence"
)

// MaxTokens bounds the tokens of one cluster.
const MaxTokens = 10

// tokenPrefix marks a token, so a secret scanner and an operator recognise it.
const tokenPrefix = "k9wa_"

// lastUsedEvery is the least time between two updates of a token's last use.
const lastUsedEvery = time.Minute

// Errors of the token store, for the admin API.
var (
	ErrTokenLimit   = errors.New("amingest: a cluster has at most 10 tokens")
	ErrTokenKind    = errors.New("amingest: the kind must be ingest, read or silence")
	ErrTokenName    = errors.New("amingest: the name must be 1 to 64 characters without control characters")
	ErrTokenUnknown = errors.New("amingest: no such token")
)

// Token is a stored token. The secret itself is never kept, only its hash.
type Token struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Prefix    string    `json:"prefix"`
	Hash      string    `json:"hash"`
	CreatedBy string    `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
	LastUsed  time.Time `json:"lastUsed,omitzero"`
}

// TokenView is what the admin API shows of a token.
type TokenView struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Prefix    string    `json:"prefix"`
	CreatedBy string    `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
	LastUsed  time.Time `json:"lastUsed,omitzero"`
}

func (t Token) view() TokenView {
	return TokenView{ID: t.ID, Kind: t.Kind, Name: t.Name, Prefix: t.Prefix, CreatedBy: t.CreatedBy, CreatedAt: t.CreatedAt, LastUsed: t.LastUsed}
}

func tokenKey(cluster string) string { return "cluster." + cluster + ".amtokens" }

func hashToken(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

func newSecret() (secret, prefix, id string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", "", err
	}
	body := base64.RawURLEncoding.EncodeToString(b)
	i := make([]byte, 6)
	if _, err = rand.Read(i); err != nil {
		return "", "", "", err
	}
	return tokenPrefix + body, body[:4], hex.EncodeToString(i), nil
}

func validTokenName(n string) bool {
	if n == "" || len(n) > 64 {
		return false
	}
	for _, r := range n {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validKind(k string) bool { return k == KindIngest || k == KindRead || k == KindSilence }

// tokenCache is the tokens of every cluster as last read from the store: one
// read serves all clusters, so a request naming a cluster that does not exist
// costs no read and no memory.
type tokenCache struct {
	m    map[string][]Token
	read time.Time
}

// loadTokens reads the tokens of cluster from the store.
func (s *Service) loadTokens(ctx context.Context, cluster string) ([]Token, store.Snapshot, error) {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return nil, snap, err
	}
	return decodeTokens(snap.Data[tokenKey(cluster)]), snap, nil
}

func decodeTokens(b []byte) []Token {
	if len(b) == 0 {
		return nil
	}
	var out []Token
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

// mutateTokens applies f to the tokens of cluster with a compare-and-swap.
func (s *Service) mutateTokens(ctx context.Context, cluster string, f func([]Token) ([]Token, error)) ([]Token, error) {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return nil, err
		}
		cur, snap, err := s.loadTokens(ctx, cluster)
		if err != nil {
			return nil, err
		}
		next, err := f(slices.Clone(cur))
		if err != nil {
			return nil, err
		}
		data := cloneData(snap.Data)
		if len(next) == 0 {
			delete(data, tokenKey(cluster))
		} else {
			b, err := json.Marshal(next)
			if err != nil {
				return nil, err
			}
			data[tokenKey(cluster)] = b
		}
		err = s.b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.tokens.m == nil {
			s.tokens.m = map[string][]Token{}
		}
		s.tokens.m[cluster] = next
		s.mu.Unlock()
		return next, nil
	}
	return nil, store.ErrConflict
}

// CreateToken makes a token of kind for cluster. The secret is returned once.
func (s *Service) CreateToken(ctx context.Context, cluster, kind, name, by string) (TokenView, string, error) {
	return s.issue(ctx, cluster, kind, name, by, "")
}

// RotateToken replaces token id by a new one of the same kind and name; the
// old secret stops working at once. The new secret is returned once.
func (s *Service) RotateToken(ctx context.Context, cluster, id, by string) (TokenView, string, error) {
	return s.issue(ctx, cluster, "", "", by, id)
}

func (s *Service) issue(ctx context.Context, cluster, kind, name, by, rotate string) (TokenView, string, error) {
	secret, prefix, id, err := newSecret()
	if err != nil {
		return TokenView{}, "", err
	}
	var made Token
	_, err = s.mutateTokens(ctx, cluster, func(cur []Token) ([]Token, error) {
		k, n := kind, strings.TrimSpace(name)
		if rotate != "" {
			i := slices.IndexFunc(cur, func(t Token) bool { return t.ID == rotate })
			if i < 0 {
				return nil, ErrTokenUnknown
			}
			k, n = cur[i].Kind, cur[i].Name
			cur = slices.Delete(cur, i, i+1)
		}
		if !validKind(k) {
			return nil, ErrTokenKind
		}
		if !validTokenName(n) {
			return nil, ErrTokenName
		}
		if len(cur) >= MaxTokens {
			return nil, ErrTokenLimit
		}
		made = Token{ID: id, Kind: k, Name: n, Prefix: prefix, Hash: hashToken(secret), CreatedBy: by, CreatedAt: s.now().UTC()}
		return append(cur, made), nil
	})
	if err != nil {
		return TokenView{}, "", err
	}
	return made.view(), secret, nil
}

// RevokeToken deletes token id; it stops working at once.
func (s *Service) RevokeToken(ctx context.Context, cluster, id string) error {
	_, err := s.mutateTokens(ctx, cluster, func(cur []Token) ([]Token, error) {
		i := slices.IndexFunc(cur, func(t Token) bool { return t.ID == id })
		if i < 0 {
			return nil, ErrTokenUnknown
		}
		return slices.Delete(cur, i, i+1), nil
	})
	return err
}

// Tokens lists the tokens of cluster, with the last use this replica knows.
func (s *Service) Tokens(ctx context.Context, cluster string) ([]TokenView, error) {
	cur, _, err := s.loadTokens(ctx, cluster)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]TokenView, 0, len(cur))
	for _, t := range cur {
		if u := s.used[t.ID]; u.After(t.LastUsed) {
			t.LastUsed = u
		}
		out = append(out, t.view())
	}
	return out, nil
}

// authenticate finds the token of cluster with this secret. It compares the
// hash with every stored hash in constant time, so how long it takes does not
// tell how much of a guess is right. The tokens are cached a few seconds, which
// bounds how long a revoked token works on another replica.
func (s *Service) authenticate(ctx context.Context, cluster, secret string) (Token, bool) {
	if !strings.HasPrefix(secret, tokenPrefix) || len(secret) > 128 {
		// Still spend the comparison below on a fixed value.
		secret = tokenPrefix
	}
	toks := s.cachedTokens(ctx, cluster)
	want := []byte(hashToken(secret))
	var found Token
	ok := 0
	for _, t := range toks {
		eq := subtle.ConstantTimeCompare(want, []byte(t.Hash))
		if eq == 1 {
			found = t
		}
		ok |= eq
	}
	if ok != 1 || secret == tokenPrefix {
		return Token{}, false
	}
	s.touch(found.ID)
	return found, true
}

func (s *Service) cachedTokens(ctx context.Context, cluster string) []Token {
	now := s.now()
	s.mu.Lock()
	fresh := s.tokens.m != nil && now.Sub(s.tokens.read) < s.tokenTTL
	toks := s.tokens.m[cluster]
	s.mu.Unlock()
	if fresh {
		return toks
	}
	snap, err := s.b.Load(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Even a failed read is not repeated before the next TTL.
	s.tokens.read = now
	if err != nil {
		s.log.Warn("amingest: cannot read the tokens", "err", err)
		return s.tokens.m[cluster]
	}
	m := map[string][]Token{}
	for key, val := range snap.Data {
		if rest, ok := strings.CutPrefix(key, "cluster."); ok {
			if id, ok := strings.CutSuffix(rest, ".amtokens"); ok {
				m[id] = decodeTokens(val)
			}
		}
	}
	s.tokens.m = m
	return m[cluster]
}

// touch notes a use; it is written by the next Sync, at most once a minute.
func (s *Service) touch(id string) {
	now := s.now()
	s.mu.Lock()
	if now.Sub(s.used[id]) >= lastUsedEvery || s.used[id].IsZero() {
		s.used[id] = now
		s.usedDirty = true
	}
	s.mu.Unlock()
}

// flushUsed writes the last-use times that are a minute newer than the stored
// ones, with the same compare-and-swap as other token changes.
func (s *Service) flushUsed(ctx context.Context) error {
	s.mu.Lock()
	if !s.usedDirty {
		s.mu.Unlock()
		return nil
	}
	used := make(map[string]time.Time, len(s.used))
	for k, v := range s.used {
		used[k] = v
	}
	s.usedDirty = false
	clusters := make([]string, 0, len(s.tokens.m))
	for c := range s.tokens.m {
		clusters = append(clusters, c)
	}
	s.mu.Unlock()
	var errs []error
	for _, c := range clusters {
		_, err := s.mutateTokens(ctx, c, func(cur []Token) ([]Token, error) {
			changed := false
			for i := range cur {
				if u := used[cur[i].ID]; u.Sub(cur[i].LastUsed) >= lastUsedEvery {
					cur[i].LastUsed, changed = u.UTC(), true
				}
			}
			if !changed {
				return cur, errNoChange
			}
			return cur, nil
		})
		if err != nil && !errors.Is(err, errNoChange) {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		// Try again at the next sync.
		s.mu.Lock()
		s.usedDirty = true
		s.mu.Unlock()
	}
	return errors.Join(errs...)
}

var errNoChange = errors.New("no change")

func cloneData(m map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}
