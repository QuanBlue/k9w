package metricsrc

import (
	"bytes"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/netguard"
)

const (
	maxMetricsFileBytes = 256 << 10
	maxCAPEMBytes       = 64 << 10
	maxSecretFileBytes  = 4 << 10
)

type fileDoc struct {
	SecretsDir string                `json:"secretsDir"`
	Clusters   map[string]clusterDoc `json:"clusters"`
}

type clusterDoc struct {
	Kind                  string  `json:"kind"`
	URL                   string  `json:"url"`
	Tenant                string  `json:"tenant"`
	Direct                bool    `json:"direct"`
	Filter                string  `json:"filter"`
	Auth                  authDoc `json:"auth"`
	CAFile                string  `json:"caFile"`
	InsecureSkipTLSVerify bool    `json:"insecureSkipTLSVerify"`
	Timeout               string  `json:"timeout"`
	AllowRawPromQL        bool    `json:"allowRawPromQL"`
}

type authDoc struct {
	Type       string `json:"type"`
	Username   string `json:"username"`
	SecretFile string `json:"secretFile"`
}

type deployEntry struct {
	cfg            Config
	secretFile     string
	caFile         string
	allowRawPromQL bool

	mu            sync.Mutex
	checkedAt     time.Time
	lastSec       string
	lastCA        string
	lastProxyBase string
	ep            *ai.PromEndpoint
	lastErr       string
}

// Deployment holds declarative per-cluster Prometheus / VictoriaMetrics metrics
// sources loaded from --metrics-config. The config file, secrets, and CA
// bundles live on disk and are re-read periodically (bounded and regular-file
// checked) so Secret/ConfigMap rotations take effect safely.
type Deployment struct {
	mu            sync.RWMutex
	path          string
	lastRaw       []byte
	fileCheckedAt time.Time
	lastFileErr   string
	entries       map[string]*deployEntry
	log           *slog.Logger
	now           func() time.Time
}

func readBoundedReader(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, unwrapPath(err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("file is larger than %d bytes", limit)
	}
	return b, nil
}

// readBoundedFile opens path (following symlinks such as Kubernetes ..data
// projected mounts), verifies it is a regular file, and reads at most limit
// bytes. Errors never include file contents.
func readBoundedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, unwrapPath(err)
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return readBoundedReader(f, limit)
}

// LoadFile reads and validates the YAML or JSON file at path.
func LoadFile(path string) (*Deployment, error) {
	data, err := readBoundedFile(path, maxMetricsFileBytes)
	if err != nil {
		return nil, fmt.Errorf("metrics config %s: %w", path, err)
	}
	dep, err := ParseDeployment(data)
	if err != nil {
		return nil, err
	}
	dep.path = path
	dep.lastRaw = data
	return dep, nil
}

// ParseDeployment parses and validates per-cluster metrics sources from bytes.
func ParseDeployment(data []byte) (*Deployment, error) {
	var doc fileDoc
	if err := yaml.UnmarshalStrict(data, &doc); err != nil {
		return nil, fmt.Errorf("metrics config: %w", err)
	}
	secretsDir := strings.TrimSpace(doc.SecretsDir)
	entries := make(map[string]*deployEntry, len(doc.Clusters))
	ids := make([]string, 0, len(doc.Clusters))
	for id := range doc.Clusters {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := checkCluster(id); err != nil {
			return nil, fmt.Errorf("metrics config: clusters[%q]: invalid cluster id", id)
		}
		raw := doc.Clusters[id]
		kind := strings.TrimSpace(raw.Kind)
		if kind == "" {
			kind = KindPrometheus
		}
		authType := strings.TrimSpace(raw.Auth.Type)
		if authType == "" {
			authType = AuthNone
		}
		caFile := strings.TrimSpace(raw.CAFile)
		if caFile != "" && raw.InsecureSkipTLSVerify {
			return nil, fmt.Errorf("metrics config: clusters.%s: caFile and insecureSkipTLSVerify exclude each other", id)
		}
		var caPEM string
		if caFile != "" {
			pem, err := readCAFile(caFile)
			if err != nil {
				return nil, fmt.Errorf("metrics config: clusters.%s: caFile: %w", id, err)
			}
			caPEM = pem
		}
		secretFile := strings.TrimSpace(raw.Auth.SecretFile)
		if secretFile == "" && secretsDir != "" && authType != AuthNone {
			secretFile = filepath.Join(secretsDir, id)
		}
		if authType == AuthNone && secretFile != "" {
			return nil, fmt.Errorf("metrics config: clusters.%s: auth.secretFile is only for bearer or basic authentication", id)
		}
		cfg, err := (Config{
			Kind:                  kind,
			URL:                   raw.URL,
			Tenant:                strings.TrimSpace(raw.Tenant),
			Direct:                raw.Direct,
			Filter:                strings.TrimSpace(raw.Filter),
			AuthType:              authType,
			Username:              strings.TrimSpace(raw.Auth.Username),
			CAPEM:                 caPEM,
			InsecureSkipTLSVerify: raw.InsecureSkipTLSVerify,
			Timeout:               strings.TrimSpace(raw.Timeout),
		}).normalize()
		if err != nil {
			return nil, fmt.Errorf("metrics config: clusters.%s: %s", id, strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
		}
		if err := checkClusterTarget(id, cfg); err != nil {
			return nil, fmt.Errorf("metrics config: clusters.%s: %s", id, strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
		}
		var sec string
		if authType != AuthNone {
			if secretFile == "" {
				return nil, fmt.Errorf("metrics config: clusters.%s: auth.secretFile or secretsDir is required for auth.type %s", id, authType)
			}
			sec, err = readSecretFile(secretFile)
			if err != nil {
				return nil, fmt.Errorf("metrics config: clusters.%s: auth.secretFile: %w", id, err)
			}
		}
		entries[id] = &deployEntry{
			cfg:            cfg,
			secretFile:     secretFile,
			caFile:         caFile,
			allowRawPromQL: raw.AllowRawPromQL,
			lastSec:        sec,
			lastCA:         caPEM,
		}
	}
	return &Deployment{entries: entries, log: slog.New(slog.DiscardHandler), now: time.Now}, nil
}

func readCAFile(path string) (string, error) {
	b, err := readBoundedFile(path, maxCAPEMBytes)
	if err != nil {
		return "", err
	}
	if !x509.NewCertPool().AppendCertsFromPEM(b) {
		return "", errors.New("no PEM certificate found")
	}
	return string(b), nil
}

func readSecretFile(path string) (string, error) {
	b, err := readBoundedFile(path, maxSecretFileBytes)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", errors.New("secret file is empty")
	}
	if _, err := ai.CleanKey(s); err != nil {
		return "", ai.ErrInvalidKey
	}
	return s, nil
}

func unwrapPath(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func (d *Deployment) setRuntime(log *slog.Logger, now func() time.Time) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if log != nil {
		d.log = log
	}
	if now != nil {
		d.now = now
	}
}

func (d *Deployment) nowTime() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

// reload re-reads d.path after snapshotTTL so ConfigMap or file rotations
// take effect safely. Any read or validation error keeps the last valid entries.
func (d *Deployment) reload() {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.nowTime()
	if d.path == "" || (!d.fileCheckedAt.IsZero() && now.Sub(d.fileCheckedAt) < snapshotTTL) {
		return
	}
	d.fileCheckedAt = now
	data, err := readBoundedFile(d.path, maxMetricsFileBytes)
	if err != nil {
		if d.lastFileErr != err.Error() {
			d.lastFileErr = err.Error()
			if d.log != nil {
				d.log.Warn("metrics deployment: config file cannot be re-read; keeping previous config", "reason", err.Error())
			}
		}
		return
	}
	if bytes.Equal(data, d.lastRaw) {
		d.lastFileErr = ""
		return
	}
	next, err := ParseDeployment(data)
	if err != nil {
		if d.lastFileErr != err.Error() {
			d.lastFileErr = err.Error()
			if d.log != nil {
				d.log.Warn("metrics deployment: rotated config file is invalid; keeping previous config", "reason", err.Error())
			}
		}
		return
	}
	d.entries = next.entries
	d.lastRaw = data
	d.lastFileErr = ""
}

func (d *Deployment) entryFor(cluster string) (*deployEntry, *slog.Logger, func() time.Time) {
	if d == nil {
		return nil, nil, nil
	}
	d.mu.RLock()
	needReload := d.path != "" && (d.fileCheckedAt.IsZero() || d.nowTime().Sub(d.fileCheckedAt) >= snapshotTTL)
	if !needReload {
		e, log, now := d.entries[cluster], d.log, d.now
		d.mu.RUnlock()
		return e, log, now
	}
	d.mu.RUnlock()
	d.reload()
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.entries[cluster], d.log, d.now
}

// Info describes the deployment metrics source for cluster, or nil if none. It
// never carries a secret.
func (d *Deployment) Info(cluster string) *DefaultInfo {
	e, _, _ := d.entryFor(cluster)
	if e == nil {
		return nil
	}
	return &DefaultInfo{
		Kind:     e.cfg.Kind,
		URL:      e.cfg.URL,
		Tenant:   e.cfg.Tenant,
		Direct:   e.cfg.Direct,
		Filter:   e.cfg.Filter,
		AuthType: e.cfg.AuthType,
		Username: e.cfg.Username,
		CustomCA: e.caFile != "",

		InsecureSkipTLSVerify: e.cfg.InsecureSkipTLSVerify,
		Timeout:               e.cfg.Timeout,
		AllowRawPromQL:        e.allowRawPromQL,
	}
}

// Config returns the normalized declarative Config for cluster, if present.
func (d *Deployment) Config(cluster string) (Config, bool) {
	e, _, _ := d.entryFor(cluster)
	if e == nil {
		return Config{}, false
	}
	return e.cfg, true
}

// Forget drops cached endpoints for cluster so proxy clients rebuild on change.
func (d *Deployment) Forget(cluster string) {
	e, _, _ := d.entryFor(cluster)
	if e == nil {
		return
	}
	e.mu.Lock()
	e.ep = nil
	e.checkedAt = time.Time{}
	e.lastProxyBase = ""
	e.lastErr = ""
	e.mu.Unlock()
}

// AllowRawPromQL reports whether cluster is configured in the deployment with
// raw PromQL enabled for k9w:super-admin.
func (d *Deployment) AllowRawPromQL(cluster string) bool {
	e, _, _ := d.entryFor(cluster)
	return e != nil && e.allowRawPromQL
}

// Endpoint returns the client for cluster, or nil when cluster has no deployment
// metrics source or its credentials/endpoint cannot currently be loaded.
func (d *Deployment) Endpoint(cluster string, net *netguard.Policy, hc *http.Client) *ai.PromEndpoint {
	return d.endpoint(cluster, net, hc, nil)
}

func (d *Deployment) endpoint(cluster string, net *netguard.Policy, hc *http.Client, proxy ProxyFunc) *ai.PromEndpoint {
	ep, _ := d.endpointStatus(cluster, net, hc, proxy)
	return ep
}

func (d *Deployment) endpointStatus(cluster string, net *netguard.Policy, hc *http.Client, proxy ProxyFunc) (*ai.PromEndpoint, string) {
	e, log, nowFn := d.entryFor(cluster)
	if e == nil {
		return nil, ""
	}
	now := time.Now
	if nowFn != nil {
		now = nowFn
	}
	target, isSvc, _ := ParseInClusterServiceURL(e.cfg.baseURL())
	useProxy := cluster != "" && cluster != clusters.DefaultID && !e.cfg.Direct && isSvc

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ep != nil && now().Sub(e.checkedAt) < snapshotTTL {
		return e.ep, ""
	}
	if useProxy {
		e.checkedAt = now()
		if proxy == nil {
			const msg = "cluster API server service proxy is not available"
			if e.lastErr != msg {
				e.lastErr = msg
				if log != nil {
					log.Warn("metrics deployment: client cannot be built", "cluster", cluster, "reason", msg)
				}
			}
			e.ep = nil
			return nil, e.lastErr
		}
		phc, pbase, err := proxy(cluster, target.Namespace, target.ServiceSegment(), target.SubPath)
		if err != nil {
			if e.lastErr != err.Error() {
				e.lastErr = err.Error()
				if log != nil {
					log.Warn("metrics deployment: proxy client unavailable", "cluster", cluster, "reason", err.Error())
				}
			}
			e.ep = nil
			return nil, e.lastErr
		}
		if e.ep != nil && pbase == e.lastProxyBase {
			e.lastErr = ""
			return e.ep, ""
		}
		spec := ai.PromSpec{
			URL:      pbase,
			AuthType: ai.PromAuthNone,
			Timeout:  e.cfg.Timeout,
			Filter:   e.cfg.Filter,
		}
		ep, err := ai.NewPromEndpoint(nil, spec, phc)
		if err != nil {
			if e.lastErr != err.Error() {
				e.lastErr = err.Error()
				if log != nil {
					log.Warn("metrics deployment: proxy endpoint failed", "cluster", cluster, "reason", err.Error())
				}
			}
			e.ep = nil
			return nil, e.lastErr
		}
		e.lastProxyBase, e.ep, e.lastErr = pbase, ep, ""
		return ep, ""
	}

	sec := e.lastSec
	if e.cfg.AuthType != AuthNone && e.secretFile != "" {
		s, err := readSecretFile(e.secretFile)
		if err != nil {
			e.checkedAt = now()
			if e.lastErr != err.Error() {
				e.lastErr = err.Error()
				if log != nil {
					log.Warn("metrics deployment: secret cannot be read", "cluster", cluster, "reason", err.Error())
				}
			}
			if e.ep != nil {
				return e.ep, ""
			}
			return nil, e.lastErr
		}
		sec = s
	}
	ca := e.lastCA
	if e.caFile != "" {
		p, err := readCAFile(e.caFile)
		if err != nil {
			e.checkedAt = now()
			if e.lastErr != err.Error() {
				e.lastErr = err.Error()
				if log != nil {
					log.Warn("metrics deployment: CA bundle cannot be read", "cluster", cluster, "reason", err.Error())
				}
			}
			if e.ep != nil {
				return e.ep, ""
			}
			return nil, e.lastErr
		}
		ca = p
	}
	e.checkedAt = now()
	if e.ep != nil && sec == e.lastSec && ca == e.lastCA {
		e.lastErr = ""
		return e.ep, ""
	}
	cfg := e.cfg
	cfg.CAPEM = ca
	ep, err := ai.NewPromEndpoint(net, cfg.spec(sec), hc)
	if err != nil {
		if e.lastErr != err.Error() {
			e.lastErr = err.Error()
			if log != nil {
				log.Warn("metrics deployment: client cannot be built", "cluster", cluster, "reason", err.Error())
			}
		}
		if e.ep != nil {
			return e.ep, ""
		}
		return nil, e.lastErr
	}
	e.lastSec, e.lastCA, e.ep, e.lastErr = sec, ca, ep, ""
	return ep, ""
}
