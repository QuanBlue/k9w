package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"k8s.io/client-go/rest"
)

// Names of the Secrets in the release namespace.
const (
	UsersSecretName = "k9w-users"
	KeysSecretName  = "k9w-keys"
	// AISecretName holds the assistant configuration made on the web and the
	// encrypted API keys. Unlike the other two it is optional: without it the
	// assistant runs from its file configuration only.
	AISecretName = "k9w-ai"
	// ClustersSecretName holds the remote clusters an admin added on the web,
	// with their credentials sealed. Like k9w-ai it is created empty by the
	// Helm chart and only filled by the server.
	ClustersSecretName = "k9w-clusters"
	// The central state that every replica shares and that survives a restart
	// (docs/decisions/0015-central-state.md). Like the others, the chart
	// creates them empty and the server only reads and updates them.
	//
	// LoginsSecretName and ActivitySecretName hold lockouts and sign-in
	// limits, and when sessions were last used (internal/auth).
	LoginsSecretName   = "k9w-logins"
	ActivitySecretName = "k9w-activity"
	// StatsSecretName holds the usage statistics (internal/stats) and
	// AIUsageSecretName the assistant's daily token counts and cooldowns
	// (internal/ai).
	StatsSecretName   = "k9w-stats"
	AIUsageSecretName = "k9w-ai-usage"
	// ForwardsSecretName holds the open port forwards, sealed, and
	// ChallengesSecretName the passkey requests waiting for an answer.
	ForwardsSecretName   = "k9w-portforwards"
	ChallengesSecretName = "k9w-challenges"
	// PrefsSecretName holds the UI preferences of each account (theme, line
	// wrap, panel sizes): internal/prefs.
	PrefsSecretName = "k9w-prefs"
	// RightSizingSecretName holds the per-hour usage of containers that the
	// right-sizing view reads (internal/rightsizing). It can be rebuilt, so a
	// backup leaves it out.
	RightSizingSecretName = "k9w-rightsizing"
	// AlertsSecretName holds the alert rules, the linked Telegram group and
	// what the poller remembers (internal/alerts). Never the bot token.
	AlertsSecretName = "k9w-alerts"
	// AlertmanagerSecretName holds the tokens of the alerts receiver (hashed)
	// and the external alerts it was sent (internal/alerts/amingest). The
	// alerts are short-lived and not in a backup.
	AlertmanagerSecretName = "k9w-alertmanager"
	// SettingsSecretName holds live-editable runtime Admin settings overrides
	// when running inside a cluster (internal/app). Never secrets.
	SettingsSecretName = "k9w-settings"
	// SecuritySecretName holds the sealed security findings and accepted risks.
	SecuritySecretName = "k9w-security"
	// SecurityImagesSecretName holds the scanner inventory, results and feeds.
	SecurityImagesSecretName = "k9w-security-images"
	// ConvSecretPrefix names the pool of ConvShards Secrets that hold the
	// assistant's conversations, sealed: k9w-conv-0 ... k9w-conv-15
	// (docs/decisions/0014-central-conversations.md).
	ConvSecretPrefix = "k9w-conv-"
	// ConvShards is how many Secrets the conversations are spread over.
	ConvShards = 16
	// HistorySecretPrefix names the pool of HistoryShards Secrets that hold
	// the object change history, sealed (internal/history).
	HistorySecretPrefix = "k9w-history-"
	// HistoryShards is how many Secrets the history is spread over.
	HistoryShards = 8
	// UserStatsSecretName holds the statistics per user (internal/stats).
	// Counts and names only, not sealed.
	UserStatsSecretName = "k9w-user-stats"
	// EventsSecretPrefix names the pool of EventsShards Secrets that hold what
	// was refused and the questions behind it, sealed (internal/events).
	EventsSecretPrefix = "k9w-events-"
	// EventsShards is how many Secrets the events are spread over.
	EventsShards = 8
)

// EventsSecretNames are the names of the event Secrets, in shard order.
func EventsSecretNames() []string {
	out := make([]string, EventsShards)
	for i := range out {
		out[i] = EventsSecretPrefix + strconv.Itoa(i)
	}
	return out
}

// ConvSecretNames are the names of the conversation Secrets, in shard order.
func ConvSecretNames() []string {
	out := make([]string, ConvShards)
	for i := range out {
		out[i] = ConvSecretPrefix + strconv.Itoa(i)
	}
	return out
}

// HistorySecretNames are the names of the history Secrets, in shard order.
func HistorySecretNames() []string {
	out := make([]string, HistoryShards)
	for i := range out {
		out[i] = HistorySecretPrefix + strconv.Itoa(i)
	}
	return out
}

// DefaultConvDir returns the directory of the conversation files that goes
// with a users file: "conversations" in the same directory.
func DefaultConvDir(usersFile string) string {
	return filepath.Join(filepath.Dir(usersFile), "conversations")
}

// ConvFileBackends returns one file backend per shard in dir, creating dir
// (mode 0700) when it is missing.
func ConvFileBackends(dir string) ([]Backend, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	st, err := osStat(dir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("store: %s is not a directory", dir)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("store: %s has mode %04o; it holds conversations and must not be accessible to group or others (chmod 700)", dir, st.Mode().Perm())
	}
	out := make([]Backend, ConvShards)
	for i := range out {
		out[i] = NewFileBackend(filepath.Join(dir, "conv-"+strconv.Itoa(i)+".json"))
	}
	return out, nil
}

// InClusterConvBackends returns the backends of the conversation Secrets for a
// pod, like InClusterSecretBackend.
func InClusterConvBackends(namespace string) ([]Backend, error) {
	out := make([]Backend, 0, ConvShards)
	for _, n := range ConvSecretNames() {
		b, err := InClusterSecretBackend(namespace, n)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// saNamespaceFile is where the kubelet mounts the pod's namespace.
const saNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

// Hooks for tests: neither fails for the values the code passes.
var (
	jsonMarshal = json.Marshal
	osStat      = os.Stat
)

var (
	inClusterConfigFn = rest.InClusterConfig
	saNamespacePath   = saNamespaceFile
)

const (
	secretRequestTimeout = 15 * time.Second
	// secretFieldManager names k9w's writes. The chart's admission policy lets it
	// empty a state Secret (a restore does, for the parts a backup lacks), which
	// it refuses to other clients; it matters for `k9w restore` run with an
	// operator's kubeconfig.
	secretFieldManager = "k9w"
	maxSecretResponse  = 4 << 20
)

var (
	dnsLabel     = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	dnsSubdomain = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
)

// SecretBackend stores a Backend blob in one Kubernetes Secret. The version is
// the Secret's resourceVersion; a PUT with a stale one gets 409 Conflict.
//
// It only issues GET and PUT on the named Secret, so the ServiceAccount needs
// nothing beyond get/update restricted by resourceNames. It never creates the
// Secret: create cannot be restricted to a name in RBAC, so the Helm chart
// creates both Secrets (empty) and the application only fills them.
type SecretBackend struct {
	client    *http.Client
	url       string
	namespace string
	name      string
}

// NewSecretBackend returns a backend for Secret namespace/name using the
// credentials in cfg. Impersonation settings in cfg are dropped: these
// requests are made as the k9w ServiceAccount itself.
func NewSecretBackend(cfg *rest.Config, namespace, name string) (*SecretBackend, error) {
	if cfg == nil {
		return nil, errors.New("store: nil rest config")
	}
	if len(namespace) > 63 || !dnsLabel.MatchString(namespace) {
		return nil, fmt.Errorf("store: invalid namespace %q", namespace)
	}
	if len(name) > 253 || !dnsSubdomain.MatchString(name) {
		return nil, fmt.Errorf("store: invalid secret name %q", name)
	}
	c := rest.CopyConfig(cfg)
	c.Impersonate = rest.ImpersonationConfig{}
	// Each backend uses its own HTTP client directly. This keeps keys reads
	// (restore polls and write checks) outside the Kubernetes REST rate limiter.
	shared, err := rest.HTTPClientFor(c)
	if err != nil {
		return nil, err
	}
	// A copy (it may be http.DefaultClient) that follows no redirect: the
	// ServiceAccount token must not go to another address.
	hc := *shared
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	host := c.Host
	if host == "" {
		return nil, errors.New("store: rest config has no host")
	}
	if !strings.Contains(host, "://") {
		host = "https://" + host
	}
	u, err := url.Parse(host)
	if err != nil {
		return nil, fmt.Errorf("store: invalid API server URL: %w", err)
	}
	u.RawQuery, u.Fragment = "", ""
	// JoinPath keeps a path prefix in Host (API server behind a proxy).
	u = u.JoinPath("api", "v1", "namespaces", namespace, "secrets", name)
	return &SecretBackend{client: &hc, url: u.String(), namespace: namespace, name: name}, nil
}

// InClusterNamespace returns the namespace the pod runs in.
func InClusterNamespace() (string, error) {
	b, err := os.ReadFile(saNamespacePath)
	if err != nil {
		return "", fmt.Errorf("store: cannot read pod namespace: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// InClusterBackends returns the users and keys backends for a pod, using its
// ServiceAccount and namespace. An empty namespace means the pod's own.
func InClusterBackends(namespace string) (users, keys *SecretBackend, err error) {
	cfg, err := inClusterConfigFn()
	if err != nil {
		return nil, nil, err
	}
	if namespace == "" {
		if namespace, err = InClusterNamespace(); err != nil {
			return nil, nil, err
		}
	}
	if users, err = NewSecretBackend(cfg, namespace, UsersSecretName); err != nil {
		return nil, nil, err
	}
	if keys, err = NewSecretBackend(cfg, namespace, KeysSecretName); err != nil {
		return nil, nil, err
	}
	return users, keys, nil
}

// InClusterAIBackend returns the backend of Secret k9w-ai for a pod, like
// InClusterBackends. It does not check that the Secret exists.
func InClusterAIBackend(namespace string) (*SecretBackend, error) {
	cfg, err := inClusterConfigFn()
	if err != nil {
		return nil, err
	}
	if namespace == "" {
		if namespace, err = InClusterNamespace(); err != nil {
			return nil, err
		}
	}
	return NewSecretBackend(cfg, namespace, AISecretName)
}

// InClusterClustersBackend returns the backend of Secret k9w-clusters for a
// pod, like InClusterAIBackend. It does not check that the Secret exists.
func InClusterClustersBackend(namespace string) (*SecretBackend, error) {
	cfg, err := inClusterConfigFn()
	if err != nil {
		return nil, err
	}
	if namespace == "" {
		if namespace, err = InClusterNamespace(); err != nil {
			return nil, err
		}
	}
	return NewSecretBackend(cfg, namespace, ClustersSecretName)
}

// InClusterSecretBackend returns the backend of Secret name for a pod, like
// InClusterAIBackend. It does not check that the Secret exists.
func InClusterSecretBackend(namespace, name string) (*SecretBackend, error) {
	cfg, err := inClusterConfigFn()
	if err != nil {
		return nil, err
	}
	if namespace == "" {
		if namespace, err = InClusterNamespace(); err != nil {
			return nil, err
		}
	}
	return NewSecretBackend(cfg, namespace, name)
}

// secretObject holds the fields we read and write. Metadata is kept raw so a
// PUT returns labels, annotations and owner references unchanged.
type secretObject struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   json.RawMessage   `json:"metadata"`
	Immutable  *bool             `json:"immutable,omitempty"`
	Type       string            `json:"type,omitempty"`
	Data       map[string][]byte `json:"data,omitempty"`
}

type secretMeta struct {
	Name            string `json:"name"`
	Namespace       string `json:"namespace"`
	ResourceVersion string `json:"resourceVersion"`
}

// apiStatus is the error body of the API server. Its message never contains
// Secret data.
type apiStatus struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type keysReadDeadline struct{}

// WithKeysReadTimeout gives a keys read its own deadline, in place of the
// general Secret request timeout. A shorter caller deadline still wins.
func WithKeysReadTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithValue(ctx, keysReadDeadline{}, true), timeout)
}

func (s *SecretBackend) do(ctx context.Context, method string, body []byte) ([]byte, int, error) {
	if method != http.MethodGet || s.name != KeysSecretName || ctx.Value(keysReadDeadline{}) != true {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, secretRequestTimeout)
		defer cancel()
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	target := s.url
	if method == http.MethodPut {
		target += "?fieldManager=" + secretFieldManager
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("store: %s secret %s/%s: %w", method, s.namespace, s.name, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxSecretResponse+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(b) > maxSecretResponse {
		return nil, resp.StatusCode, fmt.Errorf("store: secret %s/%s response too large", s.namespace, s.name)
	}
	return b, resp.StatusCode, nil
}

func (s *SecretBackend) statusError(method string, code int, body []byte) error {
	switch code {
	case http.StatusNotFound:
		return fmt.Errorf("%w: secret %s/%s does not exist; it must be created at install time (the Helm chart does this)", ErrNotFound, s.namespace, s.name)
	case http.StatusConflict:
		return ErrConflict
	}
	var st apiStatus
	_ = json.Unmarshal(body, &st)
	msg := st.Message
	if (code == http.StatusUnprocessableEntity || code == http.StatusRequestEntityTooLarge) &&
		(strings.Contains(msg, "Too long") || strings.Contains(msg, "may not be more than") || code == http.StatusRequestEntityTooLarge) {
		return &FullError{Secret: s.name}
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	err := fmt.Errorf("store: %s secret %s/%s: HTTP %d %s: %s", method, s.namespace, s.name, code, st.Reason, msg)
	if code == http.StatusForbidden {
		return forbiddenError{err}
	}
	return err
}

// forbiddenError is an answer 403 of the API server; errors.Is(err, ErrForbidden).
type forbiddenError struct{ error }

func (forbiddenError) Is(target error) bool { return target == ErrForbidden }

// Load implements Backend.
func (s *SecretBackend) Load(ctx context.Context) (Snapshot, error) {
	b, code, err := s.do(ctx, http.MethodGet, nil)
	if err != nil {
		return Snapshot{}, err
	}
	if code != http.StatusOK {
		return Snapshot{}, s.statusError("GET", code, b)
	}
	var obj secretObject
	if err := json.Unmarshal(b, &obj); err != nil {
		return Snapshot{}, fmt.Errorf("%w: secret %s/%s: %v", ErrCorrupt, s.namespace, s.name, err)
	}
	var meta secretMeta
	if err := json.Unmarshal(obj.Metadata, &meta); err != nil {
		return Snapshot{}, fmt.Errorf("%w: secret %s/%s metadata: %v", ErrCorrupt, s.namespace, s.name, err)
	}
	if meta.Name != s.name || meta.Namespace != s.namespace || meta.ResourceVersion == "" {
		return Snapshot{}, fmt.Errorf("%w: secret %s/%s: unexpected metadata", ErrCorrupt, s.namespace, s.name)
	}
	if obj.Data == nil {
		obj.Data = map[string][]byte{}
	}
	noteUsage(s.namespace, s.name, obj.Data)
	return Snapshot{Data: obj.Data, Version: meta.ResourceVersion, meta: b}, nil
}

// Save implements Backend.
func (s *SecretBackend) Save(ctx context.Context, base Snapshot, data map[string][]byte) error {
	if base.meta == nil || base.Version == "" {
		return errors.New("store: Save needs a snapshot loaded from this backend")
	}
	var obj secretObject
	if err := json.Unmarshal(base.meta, &obj); err != nil {
		return err
	}
	var meta map[string]json.RawMessage
	if err := json.Unmarshal(obj.Metadata, &meta); err != nil {
		return err
	}
	// The resourceVersion in the body is the precondition for the update.
	rv, _ := json.Marshal(base.Version)
	meta["resourceVersion"] = rv
	delete(meta, "managedFields")
	mb, err := jsonMarshal(meta)
	if err != nil {
		return err
	}
	obj.Metadata = mb
	obj.APIVersion, obj.Kind = "v1", "Secret"
	obj.Data = data
	body, err := jsonMarshal(obj)
	if err != nil {
		return err
	}
	b, code, err := s.do(ctx, http.MethodPut, body)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return s.statusError("PUT", code, b)
	}
	noteUsage(s.namespace, s.name, data)
	return nil
}
