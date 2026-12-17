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
	entryPrefix            = "metrics.cluster."
	entrySettings          = "metrics.settings"
	entryRightSizingPrefix = "metrics.rightsizing."
	recordVersion          = 1

	storeTimeout = 10 * time.Second
	// snapshotTTL is how long the entries read from the store are reused. A
	// change another replica made applies within it; one made here, at once.
	snapshotTTL = 15 * time.Second
	// hotColdWait bounds how long a hot path (/api/me) waits on a cold cache
	// before failing closed and letting the singleflight load finish asynchronously.
	hotColdWait = 150 * time.Millisecond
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

// ProxyFunc returns an HTTP client and API server proxy base URL for an
// in-cluster Service on cluster.
type ProxyFunc func(cluster, namespace, serviceSeg, subPath string) (*http.Client, string, error)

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
	// Proxy routes remote *.svc metrics URLs through the cluster's API server.
	Proxy ProxyFunc
	// Deployment holds declarative per-cluster metrics sources (--metrics-config).
	Deployment *Deployment
	// Default is the Prometheus of the deployment for the primary cluster, nil
	// when there is none.
	Default func() *ai.PromEndpoint
	// DefaultInfo describes it for the console; nil: none.
	DefaultInfo func() *DefaultInfo
	Log         *slog.Logger
	Now         func() time.Time
}

// DefaultInfo is the metrics source of the deployment, as the console shows it.
// It never carries a secret.
type DefaultInfo struct {
	Kind     string `json:"kind,omitempty"`
	URL      string `json:"url"`
	Tenant   string `json:"tenant,omitempty"`
	Direct   bool   `json:"direct,omitempty"`
	Filter   string `json:"filter,omitempty"`
	AuthType string `json:"authType"`
	Username string `json:"username,omitempty"`
	// CustomCA: the deployment gives root certificates (a file, not shown here).
	CustomCA              bool   `json:"customCA,omitempty"`
	InsecureSkipTLSVerify bool   `json:"insecureSkipTLSVerify,omitempty"`
	Timeout               string `json:"timeout,omitempty"`
	// AllowRawPromQL is only in the deployment: a source set in the console has it off.
	AllowRawPromQL bool `json:"allowRawPromQL,omitempty"`
}

type sourcesLoad struct {
	done    chan struct{}
	started time.Time
	data    map[string][]byte
	err     error
}

// Sources holds the metrics sources of the clusters. It is safe for concurrent
// use.
type Sources struct {
	o Options

	mu       sync.Mutex
	snap     map[string][]byte
	snapT    time.Time
	failAt   time.Time
	lastErr  error
	loadCall *sourcesLoad
	eps      map[string]cachedEndpoint
}

type cachedEndpoint struct {
	raw []byte
	ep  *ai.PromEndpoint
	err string
}

// New builds the sources.
func New(o Options) *Sources {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	o.Deployment.setRuntime(o.Log, o.Now)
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

func (s *Sources) startLoadLocked() *sourcesLoad {
	if s.loadCall != nil {
		return s.loadCall
	}
	call := &sourcesLoad{done: make(chan struct{}), started: time.Now()}
	s.loadCall = call
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		snap, err := s.o.Backend.Load(ctx)
		now := s.o.Now()
		s.mu.Lock()
		if err == nil {
			s.snap, s.snapT, s.failAt, s.lastErr = snap.Data, now, time.Time{}, nil
			call.data = snap.Data
		} else {
			s.failAt, s.lastErr = now, err
			call.err = err
		}
		if s.loadCall == call {
			s.loadCall = nil
		}
		s.mu.Unlock()
		close(call.done)
	}()
	return call
}

// entries returns the entries of the store, from the snapshot when it is fresh.
// Concurrent misses share one bounded Backend.Load without holding s.mu over I/O.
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
	call := s.startLoadLocked()
	s.mu.Unlock()
	select {
	case <-call.done:
		return call.data, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// entriesHot returns the cached snapshot without blocking hot paths (such as
// /api/me) when the store Secret is slow or unreachable. A warm snapshot serves
// immediately and triggers a background refresh past snapshotTTL. A cold cache
// waits at most hotColdWait for a singleflight load, then fails closed.
func (s *Sources) entriesHot() (map[string][]byte, error) {
	if s == nil || s.o.Backend == nil {
		return nil, nil
	}
	s.mu.Lock()
	now := s.o.Now()
	if s.snap != nil {
		m := s.snap
		if now.Sub(s.snapT) >= snapshotTTL && (s.failAt.IsZero() || now.Sub(s.failAt) >= snapshotTTL) {
			s.startLoadLocked()
		}
		s.mu.Unlock()
		return m, nil
	}
	if !s.failAt.IsZero() && now.Sub(s.failAt) < snapshotTTL {
		err := s.lastErr
		s.mu.Unlock()
		return nil, err
	}
	call := s.startLoadLocked()
	wait := hotColdWait - time.Since(call.started)
	s.mu.Unlock()
	if wait <= 0 {
		select {
		case <-call.done:
			return call.data, call.err
		default:
			return nil, context.DeadlineExceeded
		}
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-call.done:
		return call.data, call.err
	case <-t.C:
		return nil, context.DeadlineExceeded
	}
}

func (s *Sources) forget() {
	s.mu.Lock()
	s.snap = nil
	s.failAt = time.Time{}
	s.lastErr = nil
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

// Forget drops cached clients for cluster (call when its API credentials change).
func (s *Sources) Forget(cluster string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.eps, cluster)
	s.mu.Unlock()
	s.o.Deployment.Forget(cluster)
}

func (s *Sources) buildEndpoint(cluster string, cfg Config, sec string) (*ai.PromEndpoint, bool, error) {
	target, isSvc, err := ParseInClusterServiceURL(cfg.baseURL())
	if err != nil {
		return nil, false, err
	}
	if cluster != "" && cluster != clusters.DefaultID && !cfg.Direct && isSvc {
		if cfg.AuthType != AuthNone {
			return nil, true, invalidf("in-cluster service %s.%s.svc on cluster %q routes through the Kubernetes API server service proxy, which does not forward Authorization headers; use authType \"none\" or enable direct", target.Service, target.Namespace, cluster)
		}
		if s == nil || s.o.Proxy == nil {
			return nil, true, errors.New("cluster API server service proxy is not available")
		}
		phc, pbase, err := s.o.Proxy(cluster, target.Namespace, target.ServiceSegment(), target.SubPath)
		if err != nil {
			return nil, true, err
		}
		ep, err := ai.NewPromEndpoint(nil, ai.PromSpec{
			URL:      pbase,
			AuthType: ai.PromAuthNone,
			Timeout:  cfg.Timeout,
			Filter:   cfg.Filter,
		}, phc)
		return ep, true, err
	}
	var netPol *netguard.Policy
	var hc *http.Client
	if s != nil {
		netPol, hc = s.o.Net, s.o.HTTP
	}
	ep, err := ai.NewPromEndpoint(netPol, cfg.spec(sec), hc)
	return ep, false, err
}

func (s *Sources) endpoint(cluster string, raw []byte) (*ai.PromEndpoint, bool, error) {
	r, err := decode(cluster, raw)
	if err != nil {
		return nil, false, err
	}
	sec, err := s.secret(cluster, r)
	if err != nil {
		return nil, false, err
	}
	if r.Config.AuthType != AuthNone && sec == "" {
		return nil, false, errors.New("no secret is stored")
	}
	return s.buildEndpoint(cluster, r.Config, sec)
}

// Override is the endpoint of the source an admin set for the cluster, nil when
// there is none or it cannot be used (the reason is logged, once per change).
func (s *Sources) Override(cluster string) *ai.PromEndpoint {
	ep, _ := s.override(cluster)
	return ep
}

func (s *Sources) override(cluster string) (*ai.PromEndpoint, string) {
	ep, sc, _ := s.overrideStatus(cluster)
	return ep, sc
}

func (s *Sources) overrideStatus(cluster string) (*ai.PromEndpoint, string, string) {
	if s == nil || s.o.Backend == nil {
		return nil, "", ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	data, err := s.entries(ctx)
	if err != nil {
		s.o.Log.Warn("metrics sources: cannot read the store", "err", err)
		return nil, "", ""
	}
	raw := data[entryOf(cluster)]
	if len(raw) == 0 {
		return nil, "", ""
	}
	s.mu.Lock()
	if c, ok := s.eps[cluster]; ok && bytes.Equal(c.raw, raw) {
		s.mu.Unlock()
		return c.ep, scopeOf(raw), c.err
	}
	s.mu.Unlock()
	ep, viaProxy, err := s.endpoint(cluster, raw)
	var reason string
	if err != nil {
		reason = err.Error()
		s.o.Log.Warn("metrics sources: the source of a cluster cannot be used", "cluster", cluster, "reason", reason)
		if viaProxy {
			// Do not permanently cache transient proxy/readiness errors.
			return nil, "", reason
		}
	}
	s.mu.Lock()
	s.eps[cluster] = cachedEndpoint{raw: raw, ep: ep, err: reason}
	s.mu.Unlock()
	return ep, scopeOf(raw), reason
}

func scopeOf(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:6])
}

// Effective is the endpoint a report or the assistant uses for the cluster: the
// source set in the console, else the per-cluster deployment source, else (primary
// cluster only) the Prometheus of the assistant configuration. scope changes
// whenever the source does, for cache keys. ok is false when there is none.
func (s *Sources) Effective(cluster string) (ep *ai.PromEndpoint, scope string, ok bool) {
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	if ep, sc, overrideErr := s.overrideStatus(cluster); ep != nil {
		return ep, cluster + "#o" + sc, true
	} else if overrideErr != "" {
		// Stored console override is broken/unreadable: fail closed rather than
		// silently falling back to the deployment metrics source.
		return nil, "", false
	}
	if s != nil && s.o.Deployment != nil {
		if ep := s.o.Deployment.endpoint(cluster, s.o.Net, s.o.HTTP, s.o.Proxy); ep != nil {
			return ep, cluster + "#m" + ep.ID(), true
		}
	}
	if cluster == clusters.DefaultID && s != nil && s.o.Default != nil {
		if ep := s.o.Default(); ep != nil {
			return ep, cluster + "#d" + ep.ID(), true
		}
	}
	return nil, "", false
}

// AssistantEndpoint returns the endpoint the assistant should use for cluster:
// a console override, else the cluster's deployment metrics source.
func (s *Sources) AssistantEndpoint(cluster string) *ai.PromEndpoint {
	ep, _ := s.AssistantEndpointStatus(cluster)
	return ep
}

// AssistantEndpointStatus is AssistantEndpoint along with a reason when a
// source is configured for cluster but cannot currently be built.
func (s *Sources) AssistantEndpointStatus(cluster string) (*ai.PromEndpoint, string) {
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	ep, _, overrideErr := s.overrideStatus(cluster)
	if ep != nil {
		return ep, ""
	}
	if overrideErr != "" {
		// Fail closed and surface the broken console override instead of silently
		// querying the deployment source.
		return nil, overrideErr
	}
	if s != nil && s.o.Deployment != nil {
		ep, deployErr := s.o.Deployment.endpointStatus(cluster, s.o.Net, s.o.HTTP, s.o.Proxy)
		if ep != nil {
			return ep, ""
		}
		return nil, deployErr
	}
	return nil, ""
}

// InClusterProxyTarget reports whether cluster's active metrics configuration
// routes via Kubernetes API server services/proxy (non-default cluster, Direct
// false, *.svc URL). Used to emit the least-privilege Role in rbac.yaml.
func (s *Sources) InClusterProxyTarget(cluster string) (InClusterTarget, bool) {
	if s == nil || cluster == "" || cluster == clusters.DefaultID {
		return InClusterTarget{}, false
	}
	var cfg Config
	var have bool
	if data, err := s.entries(context.Background()); err == nil {
		if raw := data[entryOf(cluster)]; len(raw) > 0 {
			if r, derr := decode(cluster, raw); derr == nil {
				cfg, have = r.Config, true
			}
		}
	}
	if !have && s.o.Deployment != nil {
		cfg, have = s.o.Deployment.Config(cluster)
	}
	if !have || cfg.Direct {
		return InClusterTarget{}, false
	}
	target, isSvc, err := ParseInClusterServiceURL(cfg.baseURL())
	if err != nil || !isSvc {
		return InClusterTarget{}, false
	}
	return target, true
}

// AllowRawPromQL reports whether cluster allows raw PromQL via the deployment
// metrics gate (metrics.clusters.<id>.allowRawPromQL). Saving a console metrics
// override (for example rotating a token or filter) preserves Helm's gate.
func (s *Sources) AllowRawPromQL(cluster string) bool {
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	return s != nil && s.o.Deployment != nil && s.o.Deployment.AllowRawPromQL(cluster)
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
	// HelmFields are the fields the deployment sets (Helm metrics.clusters.<id>
	// / --metrics-config): the console shows them and does not change them. The
	// connection is one unit (the secret is bound to the server, the trust and
	// the routing), so a deployment source sets all of them.
	HelmFields []string `json:"helmFields,omitempty"`
}

// ConnFields are the fields of a metrics source as the console edits them.
var ConnFields = []string{"kind", "url", "tenant", "direct", "filter", "authType", "username", "secret", "caPEM", "insecureSkipTLSVerify", "timeout"}

// DeploymentSet reports whether the deployment (--metrics-config / Helm
// metrics.clusters.<id>) sets the metrics source of cluster.
func (s *Sources) DeploymentSet(cluster string) bool {
	return s != nil && s.o.Deployment != nil && s.o.Deployment.Info(cluster) != nil
}

// View describes the source of a cluster.
func (s *Sources) View(ctx context.Context, cluster string) (View, error) {
	if err := checkCluster(cluster); err != nil {
		return View{}, err
	}
	v := View{Cluster: cluster, Source: "none", Writable: s.Writable()}
	if s != nil && s.o.Deployment != nil {
		v.Default = s.o.Deployment.Info(cluster)
	}
	if v.Default == nil && cluster == clusters.DefaultID && s.o.DefaultInfo != nil {
		v.Default = s.o.DefaultInfo()
	}
	if v.Default != nil {
		v.Source = "default"
	}
	if s.DeploymentSet(cluster) {
		v.HelmFields = ConnFields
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
//
// A cluster whose source the deployment sets (DeploymentSet) is refused with
// ErrDeploymentManaged, unless the request saves an older console override
// unchanged.
func (s *Sources) Put(ctx context.Context, cluster string, in PutInput, by string) (View, error) {
	return s.put(ctx, cluster, in, by, false)
}

// put is Put; legacy lets a console override be written over a deployment
// source (what releases before 0.15 allowed; tests seed such records with it).
func (s *Sources) put(ctx context.Context, cluster string, in PutInput, by string, legacy bool) (View, error) {
	if err := checkCluster(cluster); err != nil {
		return View{}, err
	}
	cfg, err := in.Config.normalize()
	if err != nil {
		return View{}, err
	}
	if err := checkClusterTarget(cluster, cfg); err != nil {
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
	fp := cfg.fingerprint()
	deploySet := !legacy && s.DeploymentSet(cluster)
	err = s.mutate(ctx, func(data map[string][]byte) error {
		if deploySet {
			// Only an older console override, saved unchanged, may be written
			// again; anything else would override the deployment's source.
			old, derr := decode(cluster, data[entryOf(cluster)])
			if len(data[entryOf(cluster)]) == 0 || derr != nil || old.Config != cfg || typed != "" {
				return ErrDeploymentManaged
			}
		}
		r := record{V: recordVersion, Config: cfg, FP: fp, UpdatedAt: s.o.Now().UTC(), By: clipRunes(by, 64)}
		if cfg.AuthType != AuthNone {
			switch {
			case typed != "":
				sealed, _ := store.Seal(s.o.Key, aad(cluster, fp), []byte(typed))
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
		raw, _ := json.Marshal(r)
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
		raw, _ := json.Marshal(in)
		data[entrySettings] = raw
		return nil
	})
	return in, err
}

type clusterRightSizingRecord struct {
	Enabled bool `json:"enabled"`
}

// SetEnabled turns right-sizing on or off for every replica (they follow within
// seconds), over the deployment's default; the defaults of the report stay.
func (s *Sources) SetEnabled(ctx context.Context, on bool) error {
	return s.mutate(ctx, func(data map[string][]byte) error {
		var cur rightsizing.Settings
		_ = json.Unmarshal(data[entrySettings], &cur)
		cur.Enabled = &on
		raw, _ := json.Marshal(cur)
		data[entrySettings] = raw
		return nil
	})
}

// SetEnabledWithDefault updates the legacy global right-sizing switch, clearing
// the override when on matches the deployment default def so future Helm
// upgrades to rightsizing.enabled take effect again.
func (s *Sources) SetEnabledWithDefault(ctx context.Context, on, def bool) error {
	return s.mutate(ctx, func(data map[string][]byte) error {
		var cur rightsizing.Settings
		_ = json.Unmarshal(data[entrySettings], &cur)
		if on == def {
			cur.Enabled = nil
		} else {
			cur.Enabled = &on
		}
		raw, _ := json.Marshal(cur)
		data[entrySettings] = raw
		return nil
	})
}

func (s *Sources) clusterRightSizingFrom(cluster string, data map[string][]byte, err error) (enabled, set bool, retErr error) {
	if err != nil {
		s.o.Log.Warn("metrics sources: cannot read cluster right-sizing switch; using deployment default", "cluster", cluster, "err", err)
		return false, false, err
	}
	if raw, exists := data[entryRightSizingPrefix+cluster]; exists {
		var rec clusterRightSizingRecord
		if len(raw) == 0 || json.Unmarshal(raw, &rec) != nil {
			s.o.Log.Warn("metrics sources: corrupt cluster right-sizing record; failing closed", "cluster", cluster)
			return false, true, ErrCorrupt
		}
		return rec.Enabled, true, nil
	}
	if cluster == clusters.DefaultID {
		if raw, exists := data[entrySettings]; exists && len(raw) > 0 {
			var st rightsizing.Settings
			if json.Unmarshal(raw, &st) != nil {
				s.o.Log.Warn("metrics sources: corrupt global right-sizing settings; failing closed", "cluster", cluster)
				return false, true, ErrCorrupt
			}
			if st.Enabled != nil {
				return *st.Enabled, true, nil
			}
		}
	}
	return false, false, nil
}

// ClusterRightSizingWithError reports whether cluster has an explicit web
// override for right-sizing on/off. The default cluster falls back to the
// legacy global metrics.settings.enabled value when no per-cluster key exists
// yet. Any store read error or corrupt record fails closed (enabled=false,
// set=true) with a non-nil error.
func (s *Sources) ClusterRightSizingWithError(ctx context.Context, cluster string) (enabled, set bool, err error) {
	if s == nil || s.o.Backend == nil {
		return false, false, nil
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	data, err := s.entries(ctx)
	return s.clusterRightSizingFrom(cluster, data, err)
}

// ClusterRightSizing reports whether cluster has an explicit web override for
// right-sizing on/off without blocking hot paths (such as /api/me) on store I/O.
// Any store read error or corrupt record fails closed.
func (s *Sources) ClusterRightSizing(cluster string) (enabled, set bool) {
	if s == nil || s.o.Backend == nil {
		return false, false
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	data, err := s.entriesHot()
	on, ok, _ := s.clusterRightSizingFrom(cluster, data, err)
	return on, ok
}

// SetClusterRightSizing stores the per-cluster right-sizing on/off switch. The
// deployment's own value (def) is no override: the cluster then follows the
// deployment again, so that a later change of rightsizing.enabled applies.
func (s *Sources) SetClusterRightSizing(ctx context.Context, cluster string, on, def bool) error {
	if err := checkCluster(cluster); err != nil {
		return err
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		if on == def {
			delete(data, entryRightSizingPrefix+cluster)
			var st rightsizing.Settings
			if raw := data[entrySettings]; cluster == clusters.DefaultID && len(raw) > 0 && json.Unmarshal(raw, &st) == nil && st.Enabled != nil {
				st.Enabled = nil // the switch of older releases, for the primary cluster
				data[entrySettings], _ = json.Marshal(st)
			}
			return nil
		}
		raw, _ := json.Marshal(clusterRightSizingRecord{Enabled: on})
		data[entryRightSizingPrefix+cluster] = raw
		return nil
	})
}
