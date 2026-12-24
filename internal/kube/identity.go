package kube

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/roles"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Identity is who a request is made for. Every client is obtained through
// Factory.For(identity).
type Identity struct {
	Username string
	Groups   []string
	// Dev marks the local-kubeconfig identity: requests use the kubeconfig
	// user and nothing is impersonated.
	Dev bool
	// Cluster names the cluster the request is for ("" is the primary one).
	// A Factory ignores it; the cluster registry uses it to pick the Factory.
	// It is part of Key, so watches are never shared between clusters.
	Cluster string
	// Member is who the account is: the groups the account itself has, before
	// the access table of a cluster turned them into the groups that are
	// impersonated (Groups). The cluster registry sets it. It is not part of
	// Key (Groups already is) and never reaches a cluster.
	Member []string
}

// DevIdentity is the identity used in dev mode.
func DevIdentity() Identity { return Identity{Username: "dev", Dev: true} }

// Key returns a stable key that distinguishes identities. Watches and
// clients are shared only between callers with the same key.
func (id Identity) Key() string {
	g := slices.Clone(id.Groups)
	slices.Sort(g)
	// JSON encoding keeps the parts unambiguous whatever they contain.
	b, _ := json.Marshal(struct {
		Dev    bool     `json:"d"`
		User   string   `json:"u"`
		Groups []string `json:"g"`
		// Cluster is last and omitted when empty: keys of the primary
		// cluster are the same as before clusters existed.
		Cluster string `json:"c,omitempty"`
	}{id.Dev, id.Username, g, id.Cluster})
	return string(b)
}

// k9w impersonates one fixed user per install, never a name derived from the
// account. Kubernetes cannot restrict impersonated user names by prefix, so
// the credential k9w holds may impersonate exactly that user (resourceNames)
// and no other, which keeps the built-in User subjects
// (system:kube-controller-manager, system:kube-scheduler, kubernetes-admin, ...)
// out of reach. Who the person is travels as the impersonation extra
// UserExtraKey, so the API server's audit log still names them; RBAC grants
// nothing to extras.
const (
	// InstallUserPrefix starts the impersonated user: k9w:install:<install name>.
	InstallUserPrefix = "k9w:install:"
	// DefaultInstallName names an install that was not given a name (local mode).
	DefaultInstallName = "local"
	// UserExtraKey is the impersonation extra that carries the k9w username.
	UserExtraKey = "k9w.io/user"
)

// InstallUser is the user k9w impersonates for every account of the install name.
func InstallUser(name string) string { return InstallUserPrefix + name }

// CheckInstallName reports whether name can name an install: DNS-1123 labels
// joined by dots, at most 63 characters in all.
func CheckInstallName(name string) error {
	if name == "" || len(name) > 63 {
		return errors.New("an install name has 1 to 63 characters")
	}
	for _, part := range strings.Split(name, ".") {
		if part == "" || !ValidNamespace(part) {
			return errors.New("an install name is lowercase letters, digits, '-' and '.', and starts and ends with a letter or digit")
		}
	}
	return nil
}

// Groups of k9w accounts with a fixed meaning (see internal/roles).
const (
	// AdminGroup is k9w:super-admin: it administers k9w (accounts, settings,
	// clusters, backups). On a cluster it has what the cluster's access table
	// gives the group: admin on all namespaces unless the table says otherwise
	// (see internal/clusters), so a super-admin can lower it per cluster.
	AdminGroup = roles.SuperAdmin
	// ClusterAdminGroup is impersonated for the k9w cluster admin of a cluster
	// (the access-table role "cluster-admin"); never an account group.
	ClusterAdminGroup = roles.ClusterAdmin
)

// IsSuperAdmin reports whether an account with these (own) groups is a super-admin.
func IsSuperAdmin(groups []string) bool { return roles.IsSuperAdmin(groups) }

// DefaultGroups is the default group allowlist.
var DefaultGroups = []string{"k9w:viewer", "k9w:editor", AdminGroup}

// DefaultClientCacheSize bounds the per-identity client cache.
const DefaultClientCacheSize = 128

// DiscoveryTTL is how long a client keeps its discovery result.
var DiscoveryTTL = 60 * time.Second

var (
	// ErrNoImpersonation is returned when a client is requested for an
	// identity this factory cannot serve: a user identity from a dev factory,
	// or the dev identity from an impersonating one. Failing closed here
	// means a bug never falls back to the server's own credentials.
	ErrNoImpersonation = errors.New("kube: no client for this identity in this mode")
	// ErrInvalidIdentity is returned when an identity must not be impersonated.
	ErrInvalidIdentity = errors.New("kube: identity refused")
	// ErrImpersonationHeaders is returned by the transport guard when a
	// request of a user client would leave without its impersonation headers.
	ErrImpersonationHeaders = errors.New("kube: impersonation headers missing or altered; request not sent")
)

// IsIdentityError reports whether err means the identity cannot get a client.
func IsIdentityError(err error) bool {
	return errors.Is(err, ErrNoImpersonation) || errors.Is(err, ErrInvalidIdentity)
}

// Factory hands out API clients per identity. A dev factory serves only the
// dev identity with the kubeconfig credentials. An impersonating factory
// serves only user identities, each through impersonation.
type Factory struct {
	base *rest.Config
	// forbidNote is SetForbiddenNote's function; nil: none.
	forbidNote atomic.Pointer[func() string]
	dev        bool
	cluster    string
	allowed    map[string]bool
	// live, when set, replaces allowed: the allowlist the server changes at
	// run time.
	live GroupSource

	once   sync.Once
	devCli *Client
	devErr error

	cache *clientCache

	// user is the impersonated user (InstallUser).
	user string

	// probe uses the server's own credentials, only for /readyz and /version.
	probeOnce sync.Once
	probe     *Client
	probeErr  error

	verMu       sync.Mutex
	ver         string
	verAt       time.Time
	verFailedAt time.Time
	verCall     *verCall

	// shared: the cluster is served in shared-identity mode (shared.go): every
	// account with the factory's own credential, k9w enforcing the roles.
	shared    atomic.Bool
	sharedMu  sync.Mutex
	onRefused func()
}

func loadKubeconfig(path, context string) (*rest.Config, string, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if path != "" {
		rules.ExplicitPath = path
	}
	overrides := &clientcmd.ConfigOverrides{CurrentContext: context}
	cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)
	cfg, err := cc.ClientConfig()
	if err != nil {
		return nil, "", err
	}
	name := context
	if name == "" {
		if raw, err := cc.RawConfig(); err == nil {
			name = raw.CurrentContext
		}
	}
	return cfg, name, nil
}

func prepare(cfg *rest.Config, userAgent string) {
	cfg.UserAgent = userAgent
	// Watches, logs and exec are long-lived; per-request timeouts come from contexts.
	cfg.Timeout = 0
}

// NewDevFactory builds a dev-mode factory from a local kubeconfig. An empty
// path uses the client-go loading rules ($KUBECONFIG, then ~/.kube/config);
// an empty context uses the current context.
func NewDevFactory(path, context, userAgent string) (*Factory, error) {
	cfg, name, err := loadKubeconfig(path, context)
	if err != nil {
		return nil, err
	}
	prepare(cfg, userAgent)
	f := NewDevFactoryForConfig(cfg)
	f.cluster = name
	return f, nil
}

// NewDevFactoryForConfig builds a dev-mode factory from a ready rest.Config.
func NewDevFactoryForConfig(cfg *rest.Config) *Factory {
	return &Factory{base: cfg, dev: true}
}

// NewKubeconfigFactory builds an impersonating factory from a kubeconfig
// (local auth mode). The kubeconfig identity needs the impersonate verb.
func NewKubeconfigFactory(path, context, userAgent string, groups []string) (*Factory, error) {
	cfg, name, err := loadKubeconfig(path, context)
	if err != nil {
		return nil, err
	}
	prepare(cfg, userAgent)
	return NewImpersonatingFactory(cfg, name, groups, DefaultClientCacheSize)
}

// inClusterConfig is rest.InClusterConfig; tests replace it, as they do not
// run in a pod.
var inClusterConfig = rest.InClusterConfig

// NewInClusterFactory builds an impersonating factory from the pod's
// ServiceAccount.
func NewInClusterFactory(userAgent string, groups []string) (*Factory, error) {
	cfg, err := inClusterConfig()
	if err != nil {
		return nil, err
	}
	prepare(cfg, userAgent)
	return NewImpersonatingFactory(cfg, "in-cluster", groups, DefaultClientCacheSize)
}

// NewImpersonatingFactory builds a factory whose clients impersonate user
// identities. groups is the allowlist checked on every For call; cacheSize
// bounds the number of cached clients (0 = default).
func NewImpersonatingFactory(cfg *rest.Config, cluster string, groups []string, cacheSize int) (*Factory, error) {
	if cfg.Impersonate.UserName != "" || cfg.Impersonate.UID != "" || len(cfg.Impersonate.Groups) > 0 || len(cfg.Impersonate.Extra) > 0 {
		return nil, errors.New("kube: the base credentials already impersonate someone; remove 'as' from the kubeconfig")
	}
	if len(groups) == 0 {
		return nil, errors.New("kube: empty group allowlist")
	}
	allowed := map[string]bool{}
	for _, g := range groups {
		if err := checkGroupName(g); err != nil {
			return nil, fmt.Errorf("kube: group allowlist: %w", err)
		}
		allowed[g] = true
	}
	if cacheSize <= 0 {
		cacheSize = DefaultClientCacheSize
	}
	return &Factory{base: cfg, cluster: cluster, allowed: allowed, cache: newClientCache(cacheSize), user: InstallUser(DefaultInstallName)}, nil
}

// SetInstall makes the factory impersonate the user of the install name
// (InstallUser). Call it before the factory serves a request.
func (f *Factory) SetInstall(name string) error {
	if err := CheckInstallName(name); err != nil {
		return fmt.Errorf("kube: %w", err)
	}
	f.user = InstallUser(name)
	return nil
}

// ImpersonatedUser is the user this factory impersonates for every account
// ("" in dev mode and in shared-identity mode).
func (f *Factory) ImpersonatedUser() string {
	if f.dev || f.shared.Load() {
		return ""
	}
	return f.user
}

// GroupSource is a group allowlist that can change while the server runs.
type GroupSource interface{ Allowed() []string }

// UseAllowlist makes the factory read its group allowlist from src on every
// check, instead of the list it was built with.
func (f *Factory) UseAllowlist(src GroupSource) { f.live = src }

// RESTConfig returns a copy of the credentials k9w itself holds: the kubeconfig,
// or the pod's ServiceAccount. It is not an impersonated identity; the volume
// statistics use it only when no dedicated token is configured.
func (f *Factory) RESTConfig() *rest.Config { return rest.CopyConfig(f.base) }

// OwnClientset returns a typed client with k9w's own credentials (the
// kubeconfig, or the ServiceAccount in a cluster), not an impersonated
// identity. It is for what k9w itself manages, such as the RBAC bindings of
// groups.
func (f *Factory) OwnClientset() (kubernetes.Interface, error) {
	return asInterface(NewClientset(rest.CopyConfig(f.base)))
}

// asInterface keeps a failed build from becoming a nil pointer inside a
// non-nil interface, which callers that test for nil would then use.
func asInterface(cs *kubernetes.Clientset, err error) (kubernetes.Interface, error) {
	if err != nil {
		return nil, err
	}
	return cs, nil
}

// For returns a client acting as id. User identities are checked against
// the rules of section 9 on every call, before the cache is consulted.
func (f *Factory) For(id Identity) (*Client, error) {
	if id.Dev {
		if !f.dev {
			return nil, ErrNoImpersonation
		}
		f.once.Do(func() { f.devCli, f.devErr = newClient(f.base) })
		return f.devCli, f.devErr
	}
	if f.dev {
		return nil, ErrNoImpersonation
	}
	if f.shared.Load() {
		return f.sharedFor(id)
	}
	user, groups, err := f.check(id)
	if err != nil {
		return nil, err
	}
	key := id.Key()
	if c, ok := f.cache.get(key); ok {
		return c, nil
	}
	c, err := f.impersonated(user, id.Username, groups)
	if err != nil {
		return nil, err
	}
	return f.cache.add(key, c), nil
}

// CheckIdentity applies the impersonation rules to id without building a client.
func (f *Factory) CheckIdentity(id Identity) error {
	if id.Dev || f.dev {
		return ErrNoImpersonation
	}
	if f.shared.Load() {
		_, err := sharedPolicyOf(id)
		return err
	}
	_, _, err := f.check(id)
	return err
}

func (f *Factory) check(id Identity) (string, []string, error) {
	if err := checkUsername(id.Username); err != nil {
		return "", nil, err
	}
	if !strings.HasPrefix(f.user, InstallUserPrefix) {
		return "", nil, fmt.Errorf("%w: no install user", ErrInvalidIdentity)
	}
	groups := slices.Clone(id.Groups)
	slices.Sort(groups)
	groups = slices.Compact(groups)
	for _, g := range groups {
		if err := checkGroupName(g); err != nil {
			return "", nil, err
		}
		// An identity the cluster registry resolved (Member set) may carry the role groups of
		// its access table; an account's own groups must be on the allowlist.
		if !f.groupAllowed(g) && !(id.Member != nil && roleGroup(g)) {
			return "", nil, fmt.Errorf("%w: group %q is not in the allowlist", ErrInvalidIdentity, g)
		}
	}
	return f.user, groups, nil
}

func checkUsername(u string) error {
	switch {
	case u == "":
		return fmt.Errorf("%w: empty username", ErrInvalidIdentity)
	case len(u) > 128 || !utf8.ValidString(u):
		return fmt.Errorf("%w: invalid username", ErrInvalidIdentity)
	case strings.Contains(u, ":"):
		// Blocks "system:...", "system:serviceaccount:..." and prefix games.
		return fmt.Errorf("%w: username must not contain ':'", ErrInvalidIdentity)
	}
	for _, r := range u {
		if r <= ' ' || r == 0x7f {
			return fmt.Errorf("%w: username contains a space or control character", ErrInvalidIdentity)
		}
	}
	return nil
}

func checkGroupName(g string) error {
	switch {
	case g == "" || len(g) > 253 || !utf8.ValidString(g):
		return fmt.Errorf("%w: invalid group name", ErrInvalidIdentity)
	case ReservedGroup(g):
		// system:masters, system:authenticated, system:serviceaccounts:..., and
		// kubeadm:cluster-admins (bound to cluster-admin by kubeadm 1.29 and later).
		return fmt.Errorf("%w: group %q is reserved", ErrInvalidIdentity, g)
	}
	for _, r := range g {
		if r <= ' ' || r == 0x7f {
			return fmt.Errorf("%w: group name contains a space or control character", ErrInvalidIdentity)
		}
	}
	return nil
}

// reservedGroupPrefixes are the group name prefixes of Kubernetes and kubeadm
// that k9w never impersonates or accepts (case-insensitive).
var reservedGroupPrefixes = []string{"system:", "kubeadm:"}

// ReservedGroup reports whether g starts with a prefix Kubernetes or kubeadm
// reserves (system:, kubeadm:), ignoring case.
func ReservedGroup(g string) bool {
	l := strings.ToLower(g)
	for _, p := range reservedGroupPrefixes {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

func (f *Factory) impersonated(user, account string, groups []string) (*Client, error) {
	return newClient(f.impersonatedConfig(user, account, groups))
}

// impersonatedConfig is the client configuration of every user client: the
// install user, the account in the k9w.io/user extra, the groups, and the guard
// that refuses a request without exactly these headers.
func (f *Factory) impersonatedConfig(user, account string, groups []string) *rest.Config {
	cfg := rest.CopyConfig(f.base)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: groups, Extra: map[string][]string{UserExtraKey: {account}}}
	inner := cfg.WrapTransport
	// WrapTransport is the innermost wrapper, so the guard sees each request
	// after client-go's impersonation wrapper has set the headers. This
	// covers plain requests and the exec upgrade transports alike.
	cfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		if inner != nil {
			rt = inner(rt)
		}
		// Outside the guard: a 403 of the API server may carry a note (SetForbiddenNote).
		return &noteGuard{next: &impersonationGuard{next: rt, user: user, account: account, groups: slices.Clone(groups)}, note: f.forbiddenNote}
	}
	return cfg
}

// impersonationGuard refuses to send a request unless it carries exactly
// the impersonation headers of its identity.
type impersonationGuard struct {
	next    http.RoundTripper
	user    string
	account string
	groups  []string
}

// extraHeader is the header client-go sends for UserExtraKey (the key
// percent-encoded the way client-go does it), canonicalised.
var extraHeader = http.CanonicalHeaderKey("Impersonate-Extra-" + strings.ReplaceAll(UserExtraKey, "/", "%2F"))

func (g *impersonationGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	h := req.Header
	ok := g.user != "" && g.account != "" && len(h.Values("Impersonate-User")) == 1 && h.Get("Impersonate-User") == g.user &&
		slices.Equal(h.Values("Impersonate-Group"), g.groups) && h.Get("Impersonate-Uid") == ""
	// Exactly one extra: the k9w username, once.
	extras := 0
	for k, v := range h {
		if !strings.HasPrefix(http.CanonicalHeaderKey(k), "Impersonate-Extra-") {
			continue
		}
		extras++
		if !strings.EqualFold(k, extraHeader) || len(v) != 1 || v[0] != g.account {
			ok = false
		}
	}
	if extras != 1 {
		ok = false
	}
	if !ok {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, ErrImpersonationHeaders
	}
	return g.next.RoundTrip(req)
}

// Host returns the API server URL, for logging.
func (f *Factory) Host() string { return f.base.Host }

// Cluster names the cluster: the kubeconfig context, or "in-cluster".
func (f *Factory) Cluster() string { return f.cluster }

// Dev reports whether this is a dev-mode factory.
func (f *Factory) Dev() bool { return f.dev }

// probeClient returns a client with the server's own credentials. It is
// used only for the fixed, non-sensitive paths /readyz and /version.
func (f *Factory) probeClient() (*Client, error) {
	if f.dev {
		return f.For(DevIdentity())
	}
	f.probeOnce.Do(func() { f.probe, f.probeErr = newClient(f.base) })
	return f.probe, f.probeErr
}

// Ready checks that the API server answers /readyz.
func (f *Factory) Ready(ctx context.Context) error {
	c, err := f.probeClient()
	if err != nil {
		return err
	}
	return c.Ready(ctx)
}

const (
	serverVersionTTL         = 10 * time.Minute
	serverVersionFailBackoff = 30 * time.Second
	serverVersionFastWait    = 150 * time.Millisecond
)

type verCall struct {
	done    chan struct{}
	started time.Time
	ver     string
	err     error
}

func (f *Factory) startVersionFetchLocked() *verCall {
	if f.verCall != nil {
		return f.verCall
	}
	call := &verCall{done: make(chan struct{}), started: time.Now()}
	f.verCall = call
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), DefaultReadTimeout)
		defer cancel()
		ver, err := f.fetchServerVersion(ctx)
		f.verMu.Lock()
		if err == nil {
			f.ver, f.verAt, f.verFailedAt = ver, time.Now(), time.Time{}
		} else {
			f.verFailedAt = time.Now()
		}
		call.ver, call.err = ver, err
		if f.verCall == call {
			f.verCall = nil
		}
		f.verMu.Unlock()
		close(call.done)
	}()
	return call
}

func (f *Factory) fetchServerVersion(ctx context.Context) (string, error) {
	c, err := f.probeClient()
	if err != nil {
		return "", err
	}
	var v struct {
		GitVersion string `json:"gitVersion"`
	}
	resp, err := c.get(ctx, []string{"version"}, nil, "application/json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&v); err != nil {
		return "", err
	}
	return v.GitVersion, nil
}

// ServerVersion returns the API server's gitVersion, cached for 10 minutes.
// Concurrent callers share one in-flight request without holding a lock over
// network I/O.
func (f *Factory) ServerVersion(ctx context.Context) (string, error) {
	if ctx == nil {
		return f.fetchServerVersion(ctx)
	}
	f.verMu.Lock()
	if f.ver != "" && time.Since(f.verAt) < serverVersionTTL {
		v := f.ver
		f.verMu.Unlock()
		return v, nil
	}
	call := f.startVersionFetchLocked()
	f.verMu.Unlock()
	select {
	case <-call.done:
		return call.ver, call.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// ServerVersionFast returns the cached API server gitVersion without blocking
// hot paths (such as /api/me) when the API server is slow or unreachable. On a
// warm cache it returns immediately and refreshes asynchronously past TTL. On a
// cold cache it waits briefly for a singleflight fetch, then returns "" while
// the fetch completes in the background.
func (f *Factory) ServerVersionFast(ctx context.Context) string {
	f.verMu.Lock()
	if f.ver != "" {
		v := f.ver
		if time.Since(f.verAt) >= serverVersionTTL &&
			(f.verFailedAt.IsZero() || time.Since(f.verFailedAt) >= serverVersionFailBackoff) {
			f.startVersionFetchLocked()
		}
		f.verMu.Unlock()
		return v
	}
	if !f.verFailedAt.IsZero() && time.Since(f.verFailedAt) < serverVersionFailBackoff {
		f.verMu.Unlock()
		return ""
	}
	call := f.startVersionFetchLocked()
	wait := serverVersionFastWait - time.Since(call.started)
	f.verMu.Unlock()
	if wait <= 0 {
		select {
		case <-call.done:
			if call.err == nil {
				return call.ver
			}
		default:
		}
		return ""
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-call.done:
		if call.err == nil {
			return call.ver
		}
		return ""
	case <-t.C:
		return ""
	case <-ctx.Done():
		return ""
	}
}

// clientCache is a small LRU of clients keyed by identity.
type clientCache struct {
	mu    sync.Mutex
	max   int
	ll    *list.List
	items map[string]*list.Element
}

type cacheEntry struct {
	key string
	c   *Client
}

func newClientCache(max int) *clientCache {
	return &clientCache{max: max, ll: list.New(), items: map[string]*list.Element{}}
}

func (c *clientCache) get(key string) (*Client, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.ll.MoveToFront(e)
		return e.Value.(*cacheEntry).c, true
	}
	return nil, false
}

// add stores cl unless another goroutine stored one first; it returns the
// client to use.
func (c *clientCache) add(key string, cl *Client) *Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.ll.MoveToFront(e)
		return e.Value.(*cacheEntry).c
	}
	c.items[key] = c.ll.PushFront(&cacheEntry{key, cl})
	for c.ll.Len() > c.max {
		last := c.ll.Back()
		c.ll.Remove(last)
		delete(c.items, last.Value.(*cacheEntry).key)
	}
	return cl
}

func (c *clientCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ll.Init()
	clear(c.items)
}

func (c *clientCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

// RoleGroups are the groups of the cluster-wide roles of a cluster's access
// table.
var RoleGroups = []string{"k9w:viewer", "k9w:editor", "k9w:admin", ClusterAdminGroup}

// NSGroupPrefix starts the name of a group that holds a role in one namespace:
// k9w:ns:<namespace>:<role>. Account groups can never start with it (the group
// policy refuses it); only the cluster registry produces such names, from the
// access table of a cluster.
const NSGroupPrefix = "k9w:ns:"

// NSGroup is the group of a role in one namespace.
func NSGroup(ns, role string) string { return NSGroupPrefix + ns + ":" + role }

// ParseNSGroup splits k9w:ns:<namespace>:<viewer|editor|admin>. The namespace
// must be a DNS-1123 label.
func ParseNSGroup(g string) (ns, role string, ok bool) {
	rest, found := strings.CutPrefix(g, NSGroupPrefix)
	if !found {
		return "", "", false
	}
	i := strings.LastIndexByte(rest, ':')
	if i < 0 {
		return "", "", false
	}
	ns, role = rest[:i], rest[i+1:]
	if ns == "" || !ValidNamespace(ns) || !slices.Contains([]string{"viewer", "editor", "admin"}, role) {
		return "", "", false
	}
	return ns, role, true
}

// roleGroup reports whether g is a group the access table produces by itself:
// a cluster-wide role group or a namespace role group.
func roleGroup(g string) bool {
	if slices.Contains(RoleGroups, g) {
		return true
	}
	_, _, ok := ParseNSGroup(g)
	return ok
}

func (f *Factory) groupAllowed(g string) bool {
	if f.live != nil {
		return slices.Contains(f.live.Allowed(), g)
	}
	return f.allowed[g]
}

// CheckUsername applies the impersonation rules for usernames.
func CheckUsername(u string) error { return checkUsername(u) }

// CheckGroupName applies the impersonation rules for group names (no system:
// names, no spaces or control characters).
func CheckGroupName(g string) error { return checkGroupName(g) }

// AccountGroups are the groups the account itself has (Member), or Groups for an
// identity that was not resolved for a cluster. Decisions about the account
// (administrator, the assistant's allowed groups and limits) use these; what is
// impersonated on a cluster is Groups.
func (id Identity) AccountGroups() []string {
	if id.Member != nil {
		return id.Member
	}
	return id.Groups
}
