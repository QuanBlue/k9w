package metricsrc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

// The entries of the store (the clusters store: the Secret k9w-clusters or the
// file clusters.json). The clusters store reads only the entries that start with
// "cluster.", so these are invisible to it and travel with it in a backup.
const (
	entryPrefix   = "metrics.cluster."
	entrySettings = "metrics.settings"
	recordVersion = 1

	storeTimeout = 10 * time.Second
	// snapshotTTL is how long the entries read from the store are reused. A
	// change another replica made applies within it; one made here, at once.
	snapshotTTL = 15 * time.Second
)

// ErrSecretRequired: a source with authentication needs its secret (typed now,
// or the one stored for the same server).
var ErrSecretRequired = invalidf("secret: required for bearer or basic authentication; type it (it is not shown again)")

type record struct {
	V      int    `json:"v"`
	Config Config `json:"config"`
	// FP is the fingerprint of the configuration; the sealed secret is bound to
	// it and to the cluster.
	FP        string    `json:"fp"`
	Sealed    []byte    `json:"sealed,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
	By        string    `json:"by,omitempty"`
}

func aad(cluster, fp string) []byte {
	return []byte("k9w/metrics-source/v1\x00" + cluster + "\x00" + fp)
}

func entryOf(cluster string) string { return entryPrefix + cluster }

// Options of Sources.
type Options struct {
	// Backend is the clusters store; nil: sources cannot be saved.
	Backend store.Backend
	// Key seals the secrets (store.KeySize bytes); empty: a source with a secret
	// cannot be saved.
	Key []byte
	// Net is the address policy of every connection (nil: the assistant's).
	Net *netguard.Policy
	// HTTP replaces the client (tests).
	HTTP *http.Client
	// Default is the Prometheus of the deployment for the primary cluster, nil
	// when there is none.
	Default func() *ai.PromEndpoint
	// DefaultInfo describes it for the console; nil: none.
	DefaultInfo func() *DefaultInfo
	Log         *slog.Logger
	Now         func() time.Time
}

// DefaultInfo is the Prometheus of the deployment, as the console shows it. It
// never carries a secret.
type DefaultInfo struct {
	URL      string `json:"url"`
	AuthType string `json:"authType"`
}

// Sources holds the metrics sources of the clusters. It is safe for concurrent
// use.
type Sources struct {
	o Options

	mu    sync.Mutex
	snap  map[string][]byte
	snapT time.Time
	eps   map[string]cachedEndpoint
}

type cachedEndpoint struct {
	raw []byte
	ep  *ai.PromEndpoint
}

// New builds the sources.
func New(o Options) *Sources {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Sources{o: o, eps: map[string]cachedEndpoint{}}
}

// Configure gives the sources their store and the key that seals secrets. Call
// it once, before the first request is served: the store and the key exist only
// after the rest of the application is built.
func (s *Sources) Configure(backend store.Backend, key []byte) {
	s.o.Backend, s.o.Key = backend, key
}

// Writable reports whether sources can be saved.
func (s *Sources) Writable() bool { return s != nil && s.o.Backend != nil }

func checkCluster(cluster string) error {
	if cluster == clusters.DefaultID {
		return nil
	}
	if err := clusters.ValidID(cluster); err != nil {
		return invalidf("cluster: not a valid cluster id")
	}
	return nil
}

// ---- reading ----

// entries returns the entries of the store, from the snapshot when it is fresh.
func (s *Sources) entries(ctx context.Context) (map[string][]byte, error) {
	if s == nil || s.o.Backend == nil {
		return nil, nil
	}
	s.mu.Lock()
	if s.snap != nil && s.o.Now().Sub(s.snapT) < snapshotTTL {
		m := s.snap
		s.mu.Unlock()
		return m, nil
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	snap, err := s.o.Backend.Load(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.snap, s.snapT = snap.Data, s.o.Now()
	s.mu.Unlock()
	return snap.Data, nil
}

func (s *Sources) forget() {
	s.mu.Lock()
	s.snap = nil
	s.mu.Unlock()
}

// decode reads and checks one record.
func decode(cluster string, raw []byte) (record, error) {
	var r record
	if err := json.Unmarshal(raw, &r); err != nil || r.V != recordVersion {
		return record{}, errors.New("not a record this k9w reads")
	}
	cfg, err := r.Config.normalize()
	if err != nil {
		return record{}, err
	}
	// The plaintext part was edited: the secret would go to another server.
	if cfg.fingerprint() != r.FP {
		return record{}, errors.New("the record was edited")
	}
	r.Config = cfg
	return r, nil
}

// secret opens the sealed secret of r; "" when there is none.
func (s *Sources) secret(cluster string, r record) (string, error) {
	if len(r.Sealed) == 0 {
		return "", nil
	}
	if len(s.o.Key) != store.KeySize {
		return "", errors.New("no key to open the stored secret")
	}
	b, err := store.Open(s.o.Key, aad(cluster, r.FP), r.Sealed)
	if err != nil {
		return "", errors.New("the stored secret does not open: set it again")
	}
	return string(b), nil
}

func (s *Sources) endpoint(cluster string, raw []byte) (*ai.PromEndpoint, error) {
	r, err := decode(cluster, raw)
	if err != nil {
		return nil, err
	}
	sec, err := s.secret(cluster, r)
	if err != nil {
		return nil, err
	}
	if r.Config.AuthType != AuthNone && sec == "" {
		return nil, errors.New("no secret is stored")
	}
	return ai.NewPromEndpoint(s.o.Net, r.Config.spec(sec), s.o.HTTP)
}

// Override is the endpoint of the source an admin set for the cluster, nil when
// there is none or it cannot be used (the reason is logged, once per change).
func (s *Sources) Override(cluster string) *ai.PromEndpoint {
	ep, _ := s.override(cluster)
	return ep
}

func (s *Sources) override(cluster string) (*ai.PromEndpoint, string) {
	if s == nil || s.o.Backend == nil {
		return nil, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	data, err := s.entries(ctx)
	if err != nil {
		s.o.Log.Warn("metrics sources: cannot read the store", "err", err)
		return nil, ""
	}
	raw := data[entryOf(cluster)]
	if len(raw) == 0 {
		return nil, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.eps[cluster]; ok && bytes.Equal(c.raw, raw) {
		return c.ep, scopeOf(raw)
	}
	ep, err := s.endpoint(cluster, raw)
	if err != nil {
		s.o.Log.Warn("metrics sources: the source of a cluster cannot be used", "cluster", cluster, "reason", err.Error())
	}
	s.eps[cluster] = cachedEndpoint{raw: raw, ep: ep}
	return ep, scopeOf(raw)
}

func scopeOf(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:6])
}

// Effective is the endpoint a report or the assistant uses for the cluster: the
// source set in the console, else (primary cluster only) the Prometheus of the
// deployment. scope changes whenever the source does, for cache keys. ok is
// false when there is none.
func (s *Sources) Effective(cluster string) (ep *ai.PromEndpoint, scope string, ok bool) {
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	if ep, sc := s.override(cluster); ep != nil {
		return ep, cluster + "#o" + sc, true
	}
	if cluster == clusters.DefaultID && s != nil && s.o.Default != nil {
		if ep := s.o.Default(); ep != nil {
			return ep, cluster + "#d" + ep.ID(), true
		}
	}
	return nil, "", false
}

// Query is Effective as a right-sizing query function; nil when the cluster has
// no source. scope names the source for the report's cache.
func (s *Sources) Query(cluster string) (q rightsizing.Query, scope string) {
	ep, scope, ok := s.Effective(cluster)
	if !ok {
		return nil, ""
	}
	return func(ctx context.Context, expr string) ([]rightsizing.Sample, error) {
		values, err := ep.Query(ctx, expr)
		if err != nil {
			return nil, err
		}
		out := make([]rightsizing.Sample, len(values))
		for i, v := range values {
			out[i] = rightsizing.Sample{Labels: v.Labels, Value: v.Value}
		}
		return out, nil
	}, scope
}

// ---- views ----

// Secret states of a view.
const (
	SecretSet    = "set"
	SecretNotSet = "not set"
)

// ConfigView is a stored source as the console sees it: the configuration and
// whether its secret is set, never the secret.
type ConfigView struct {
	Config
	// Secret is "set" or "not set" for bearer and basic authentication, empty for none.
	Secret    string    `json:"secret,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
	By        string    `json:"by,omitempty"`
	// Problem says why the stored source cannot be used (a record that does not
	// open, a secret that does not decrypt).
	Problem string `json:"problem,omitempty"`
}

// View is the source of one cluster as the console shows it.
type View struct {
	Cluster string `json:"cluster"`
	// Source is "override" (set in the console), "default" (the deployment's
	// Prometheus) or "none".
	Source   string       `json:"source"`
	Override *ConfigView  `json:"override,omitempty"`
	Default  *DefaultInfo `json:"default,omitempty"`
	Writable bool         `json:"writable"`
}

// View describes the source of a cluster.
func (s *Sources) View(ctx context.Context, cluster string) (View, error) {
	if err := checkCluster(cluster); err != nil {
		return View{}, err
	}
	v := View{Cluster: cluster, Source: "none", Writable: s.Writable()}
	if cluster == clusters.DefaultID && s.o.DefaultInfo != nil {
		v.Default = s.o.DefaultInfo()
		if v.Default != nil {
			v.Source = "default"
		}
	}
	data, err := s.entries(ctx)
	if err != nil {
		return v, err
	}
	if raw := data[entryOf(cluster)]; len(raw) > 0 {
		cv := ConfigView{}
		r, derr := decode(cluster, raw)
		if derr != nil {
			cv.Problem = derr.Error()
		} else {
			cv.Config, cv.UpdatedAt, cv.By = r.Config, r.UpdatedAt, r.By
			if r.Config.AuthType != AuthNone {
				cv.Secret = SecretNotSet
				if len(r.Sealed) > 0 {
					cv.Secret = SecretSet
					if _, serr := s.secret(cluster, r); serr != nil {
						cv.Secret, cv.Problem = SecretNotSet, serr.Error()
					}
				}
			}
		}
		v.Override, v.Source = &cv, "override"
	}
	return v, nil
}

// ---- writing ----

// PutInput is a source to save. Secret is write-only: nil keeps the stored one
// when the server is the same; a new server needs a secret.
type PutInput struct {
	Config
	Secret *string `json:"secret,omitempty"`
}

func (s *Sources) mutate(ctx context.Context, fn func(data map[string][]byte) error) error {
	if s == nil || s.o.Backend == nil {
		return ErrNoStore
	}
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	defer s.forget()
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := s.o.Backend.Load(ctx)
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
		err = s.o.Backend.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// Put saves the source of a cluster. by is the administrator. The errors never
// carry the secret.
func (s *Sources) Put(ctx context.Context, cluster string, in PutInput, by string) (View, error) {
	if err := checkCluster(cluster); err != nil {
		return View{}, err
	}
	cfg, err := in.Config.normalize()
	if err != nil {
		return View{}, err
	}
	typed := ""
	if in.Secret != nil {
		typed = strings.TrimSpace(*in.Secret)
	}
	if cfg.AuthType == AuthNone && typed != "" {
		return View{}, invalidf("secret: only for bearer or basic authentication")
	}
	if typed != "" {
		if _, err := ai.CleanKey(typed); err != nil {
			return View{}, invalidf("secret: %s", ai.ErrInvalidKey.Error())
		}
	}
	if cfg.AuthType != AuthNone && typed != "" && len(s.o.Key) != store.KeySize {
		return View{}, invalidf("secret: this installation has no key to store it with")
	}
	// A configuration that cannot build a client is refused now.
	probe := typed
	if cfg.AuthType != AuthNone && probe == "" {
		probe = "x"
	}
	if _, err := ai.NewPromEndpoint(s.o.Net, cfg.spec(probe), s.o.HTTP); err != nil {
		return View{}, invalidf("%s", strings.TrimPrefix(err.Error(), ai.ErrPromSpec.Error()+": "))
	}
	fp := cfg.fingerprint()
	err = s.mutate(ctx, func(data map[string][]byte) error {
		r := record{V: recordVersion, Config: cfg, FP: fp, UpdatedAt: s.o.Now().UTC(), By: clipRunes(by, 64)}
		if cfg.AuthType != AuthNone {
			switch {
			case typed != "":
				sealed, err := store.Seal(s.o.Key, aad(cluster, fp), []byte(typed))
				if err != nil {
					return errors.New("metricsrc: cannot seal the secret")
				}
				r.Sealed = sealed
			default:
				// The stored secret stays only for the server it was entered for.
				if old, err := decode(cluster, data[entryOf(cluster)]); err == nil && old.FP == fp && len(old.Sealed) > 0 {
					r.Sealed = old.Sealed
				} else {
					return ErrSecretRequired
				}
			}
		}
		raw, err := json.Marshal(r)
		if err != nil {
			return err
		}
		data[entryOf(cluster)] = raw
		return nil
	})
	if err != nil {
		return View{}, err
	}
	return s.View(ctx, cluster)
}

// Clear removes the source set for a cluster; the default applies again.
func (s *Sources) Clear(ctx context.Context, cluster string) error {
	if err := checkCluster(cluster); err != nil {
		return err
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		delete(data, entryOf(cluster))
		return nil
	})
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// ---- settings ----

// Settings are the defaults of the right-sizing report the admin set.
func (s *Sources) Settings(ctx context.Context) (rightsizing.Settings, error) {
	var out rightsizing.Settings
	data, err := s.entries(ctx)
	if err != nil {
		return out, err
	}
	if raw := data[entrySettings]; len(raw) > 0 {
		if json.Unmarshal(raw, &out) != nil || out.Validate() != nil {
			// A record that is not valid is ignored: the built-in defaults apply.
			return rightsizing.Settings{}, nil
		}
	}
	return out, nil
}

// Params are the numbers of a report with nothing asked: the built-in defaults
// changed by the settings.
func (s *Sources) Params(ctx context.Context) (rightsizing.Params, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return rightsizing.DefaultParams(), err
	}
	return st.Params(), nil
}

// PutSettings saves the defaults of the report.
func (s *Sources) PutSettings(ctx context.Context, in rightsizing.Settings) (rightsizing.Settings, error) {
	if err := in.Validate(); err != nil {
		return in, invalidf("%s", strings.TrimPrefix(err.Error(), rightsizing.ErrSettings.Error()+": "))
	}
	err := s.mutate(ctx, func(data map[string][]byte) error {
		// The defaults are one thing and the on/off switch another: this keeps the switch.
		var cur rightsizing.Settings
		_ = json.Unmarshal(data[entrySettings], &cur)
		in.Enabled = cur.Enabled
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		data[entrySettings] = raw
		return nil
	})
	return in, err
}

// SetEnabled turns right-sizing on or off for every replica (they follow within
// seconds), over the deployment's default; the defaults of the report stay.
func (s *Sources) SetEnabled(ctx context.Context, on bool) error {
	return s.mutate(ctx, func(data map[string][]byte) error {
		var cur rightsizing.Settings
		_ = json.Unmarshal(data[entrySettings], &cur)
		cur.Enabled = &on
		raw, err := json.Marshal(cur)
		if err != nil {
			return err
		}
		data[entrySettings] = raw
		return nil
	})
}
