package clusters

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
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

// AdminGroup is kube.AdminGroup: its rights on a cluster are its row of the
// cluster's access table (admin on all namespaces when the table has none).
const AdminGroup = kube.AdminGroup

// Health states.
const (
	StatusOK          = "ok"
	StatusUnreachable = "unreachable"
	StatusUnknown     = "unknown"
)

// Info is what a signed-in user sees of a cluster.
type Info struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Server      string `json:"server,omitempty"`
	Primary     bool   `json:"primary"`
	// Label and Color are what an administrator gave the cluster to tell it apart (look.go).
	Label   string `json:"label,omitempty"`
	Color   string `json:"color,omitempty"`
	Status  string `json:"status"`
	Version string `json:"version,omitempty"`
	// Role and Namespaces are what the signed-in user may do here: the highest role
	// they hold, and the namespaces of their namespace-scoped roles (the role then
	// holds there only; "all" is true when a role covers every namespace).
	Role       string   `json:"role,omitempty"`
	All        bool     `json:"all,omitempty"`
	Namespaces []string `json:"namespaces,omitempty"`
	// SharedIdentity: the cluster is served in shared-identity mode (ceiling.go):
	// every k9w user calls it as the kubeconfig's own identity, so its Kubernetes
	// audit log names only the kubeconfig; k9w's audit log names the user.
	SharedIdentity bool `json:"sharedIdentity,omitempty"`
}

// hideServer blanks the API server URL of every cluster for a user who is not
// an administrator of k9w: it is topology they do not need.
func hideServer(in Info, groups []string) Info {
	if !kube.IsSuperAdmin(groups) {
		in.Server = ""
	}
	return in
}

// AdminInfo is what an admin sees of a cluster. There is no credential in it.
type AdminInfo struct {
	Info
	// Health is the latest monitor snapshot (docs/api.md, appendix G).
	Health
	AuthKind             string `json:"authKind"`
	FromKubeconfig       bool   `json:"fromKubeconfig"`
	CAFingerprint        string `json:"caFingerprint"`
	Insecure             bool   `json:"insecure"`
	Managed              bool   `json:"managed,omitempty"`
	ShadowedConsoleState bool   `json:"shadowedConsoleState,omitempty"`
	// AllowedGroups are the group subjects of Access (the old field).
	AllowedGroups []string `json:"allowedGroups"`
	// Access is the access table; RBACStale: the manifest changed since the admin
	// last applied it (RBACHash is the hash of the manifest as it is now).
	Access    []AccessEntry `json:"access"`
	RBACStale bool          `json:"rbacStale"`
	RBACHash  string        `json:"rbacHash"`
	// Mode is "impersonation" or "shared" (ceiling.go); "" until the first
	// reading. Ceiling is what the kubeconfig can back, in shared-identity mode.
	Mode    string   `json:"mode,omitempty"`
	Ceiling *Ceiling `json:"ceiling,omitempty"`
	// AccessExceeds says, per row of Access (same order), why the row gives more
	// than the kubeconfig can back ("" when it does not); shared-identity mode only.
	// Such a row is kept and capped, never rewritten.
	AccessExceeds []string `json:"accessExceeds,omitempty"`
	// AccessNamespaces is the in-cluster Helm rbac.accessNamespaces list
	// (K9W_ACCESS_NAMESPACES) for the primary cluster. Non-nil (including empty
	// slice) only when running in-cluster on the primary cluster; nil/omitted
	// for remote clusters and local/dev modes so the UI never warns falsely.
	AccessNamespaces *[]string `json:"accessNamespaces,omitempty"`
	// StaleGroups lists group subjects in Access that are no longer in the
	// server's group allowlist (auth.groups). They grant no access and are
	// preserved on save until explicitly removed.
	StaleGroups []string  `json:"staleGroups,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Options of New.
type Options struct {
	// Groups is the live group allowlist the factories check; nil uses the
	// default groups.
	Groups kube.GroupSource
	// UserAgent is sent to remote API servers.
	UserAgent string
	Logger    *slog.Logger
	Now       func() time.Time
	// HealthTTL is how long a health check result is served (30 s).
	HealthTTL time.Duration
	// ProbeTimeout bounds one health check (5 s).
	ProbeTimeout time.Duration
	// Test replaces the connection test, for tests.
	Test func(context.Context, Credentials) TestResult
	// Net decides which addresses a remote cluster may be dialed at. Nil is the
	// strictest policy (no loopback); the app passes the one its mode and flags
	// make.
	Net *NetPolicy
	// MonitorInterval is the time between two checks of StartMonitor (60 s)
	// and MonitorMaxBackoff the longest wait after failures (5 min).
	MonitorInterval   time.Duration
	MonitorMaxBackoff time.Duration
	// OnState is told once when a cluster goes down or comes back.
	OnState StateChange
	// OnUsage is told the CPU and memory of a cluster after each check that read them.
	OnUsage UsageRead
	// HomeUID replaces the lookup of the UID of the kube-system namespace of the
	// cluster k9w runs in, for tests. "" means unknown.
	HomeUID func(context.Context) string
	// HomeTLS replaces the reading of the primary cluster's TLS identity (its CA
	// and the key its API server presents), for tests. nil from it: unknown.
	HomeTLS func(context.Context) *HomeTLS
	// NoBackgroundChecks stops listing clusters from starting health checks
	// (the CLI, which does not wait for them).
	NoBackgroundChecks bool
	// MaxStale is set when several replicas share the store (reload.go): call
	// Reload regularly; while the store was not read for this long only
	// administrators have access. Changes read the store first and fail with
	// store.ErrConflict when it changes under them.
	MaxStale time.Duration
	// ReadMode replaces the reading of a cluster's mode and ceiling, for tests.
	ReadMode func(context.Context, Credentials) (*sharedState, error)
	// Install is the install name (kube.InstallUser): the user every cluster's
	// factory impersonates and the manifest lets the credential impersonate.
	// "" is kube.DefaultInstallName.
	Install string
}

type entry struct {
	id      string
	primary bool
	managed bool
	stored  Stored // empty for the primary cluster
	factory *kube.Factory
	// acc is the access table; the primary entry has none until one is saved (the
	// table of the migration then applies).
	acc atomic.Pointer[accessState]
	// look is the label and colour (look.go); nil: none.
	look atomic.Pointer[Look]
	// debug is the stored per-cluster debug override (debug.go); nil: use deployment/default.
	debug atomic.Pointer[DebugConfig]
	// home is set when the monitor finds that a stored cluster is the cluster
	// k9w runs in (a record from a backup or another installation, never vetted
	// by Add): it is refused like an unknown cluster.
	home atomic.Bool
	// verified is set once checkHome told whether the entry is the home cluster
	// (home then says which). Until then the protected namespaces apply to it.
	verified atomic.Bool

	mu        sync.Mutex
	status    string
	version   string
	checkedAt time.Time
	checking  bool
	// started numbers the checks in the order they were asked for, published
	// is the number of the one whose result is stored: a check that ends after
	// a newer one is dropped.
	started, published uint64
	health             Health
	// downSince is when the current StatusUnreachable run began (zero when up).
	downSince time.Time

	// shared is the mode and ceiling (ceiling.go); nil until the first reading.
	shared atomic.Pointer[sharedState]
	// modeErr says why the last reading of the mode failed (nil: it did not):
	// the admin view shows it while the mode is not known.
	modeErr atomic.Pointer[string]
	// ceilMu guards ceilCall and state transitions (never held across network I/O);
	// ceilAt is when the last one was installed and refusedAt when a refused write
	// last asked for one (Unix ns).
	ceilMu    sync.Mutex
	ceilCall  *ceilCall
	ceilAt    atomic.Int64
	refusedAt atomic.Int64

	// acCheckMu guards acCheck (per-cluster access-check cache; never held across network I/O).
	acCheckMu sync.Mutex
	acCheck   *accessCheckCache

	// stop ends the monitor of this entry; guarded by Registry.wmu.
	stop context.CancelFunc

	// life ends when the entry is removed or replaced (end, called by
	// stopEntry): a probe still running then is cancelled with it.
	life context.Context
	end  context.CancelFunc
}

func (e *entry) startLife() *entry {
	e.life, e.end = context.WithCancel(context.Background())
	return e
}

func (e *entry) display() string {
	if e.primary {
		return e.factory.Cluster()
	}
	return e.stored.DisplayName
}

func (e *entry) server() string {
	if e.primary {
		return e.factory.Host()
	}
	return e.stored.Creds.Server
}

// Registry holds the primary cluster and the stored ones. It is safe for
// concurrent use; changes take effect at once.
type Registry struct {
	opt     Options
	store   *Store // nil: clusters cannot be added
	primary *entry
	// protected are the protected namespaces (SetProtected).
	protected []string
	// accessNS is the known in-cluster rbac.accessNamespaces list for the primary
	// cluster (SetAccessNamespaces). Nil when unknown (local/dev mode).
	accessNS *[]string

	wmu sync.Mutex // one change at a time

	static map[string]StaticCluster // declarative clusters from --clusters-config (guarded by wmu)

	homeUID atomic.Pointer[string]  // the UID of kube-system of the primary cluster, once read
	homeTLS atomic.Pointer[HomeTLS] // the TLS identity of the primary cluster, once read

	monCtx     context.Context // set by StartMonitor; guarded by wmu
	monitoring atomic.Bool
	onGone     func(id string)                       // guarded by wmu
	onAccess   func(id string)                       // guarded by wmu
	onDebug    func(id string, old, now DebugConfig) // guarded by wmu

	debugDefaults config.Debug // guarded by wmu before serving
	debugDev      bool

	mu       sync.RWMutex
	entries  map[string]*entry
	shadowed map[string]bool // static cluster ids that shadow a stored record in k9w-clusters

	// With a shared store: the version of the snapshot applied last, when the
	// store was last read, and whether it has held a table of the primary
	// cluster (guarded by wmu).
	version      atomic.Pointer[string]
	synced       atomic.Pointer[time.Time]
	primarySaved bool

	// unread: the last read of the store failed, so the table of the primary
	// cluster is not known. retrying: a single writer reads the store again in
	// the background (guarded by wmu).
	unread   atomic.Bool
	retrying bool
}

// StaticGroups is a fixed GroupSource.
type StaticGroups []string

// Allowed implements kube.GroupSource.
func (s StaticGroups) Allowed() []string { return s }

// New returns a registry whose primary cluster is primary. st may be nil:
// then there are no stored clusters and the admin API answers "no store".
func New(primary *kube.Factory, st *Store, o Options) *Registry {
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.HealthTTL == 0 {
		o.HealthTTL = 30 * time.Second
	}
	if o.ProbeTimeout == 0 {
		o.ProbeTimeout = 5 * time.Second
	}
	if o.UserAgent == "" {
		o.UserAgent = "k9w"
	}
	if o.Net == nil {
		o.Net = &NetPolicy{}
	}
	if o.MonitorInterval == 0 {
		o.MonitorInterval = 60 * time.Second
	}
	if o.MonitorMaxBackoff == 0 {
		o.MonitorMaxBackoff = 5 * time.Minute
	}
	r := &Registry{opt: o, store: st, entries: map[string]*entry{}}
	r.primary = (&entry{id: DefaultID, primary: true, factory: primary, status: StatusUnknown}).startLife()
	if primary != nil {
		primary.SetForbiddenNote(func() string { return r.staleNote(DefaultID) })
	}
	return r
}

// Configure gives the registry its store (nil: clusters cannot be saved) and
// the live group allowlist. Call it before Load and before serving.
func (r *Registry) Configure(st *Store, groups kube.GroupSource) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.store = st
	if groups != nil {
		r.opt.Groups = groups
	}
}

// SetStatic registers declarative remote clusters (from --clusters-config).
// They are loaded read-only alongside stored clusters and always take
// precedence over stored records with the same id. Call before Load.
func (r *Registry) SetStatic(list []StaticCluster) {
	m := staticMap(list)
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.static = m
}

// GroupsAllowed is the group allowlist the access tables are checked against.
func (r *Registry) GroupsAllowed() []string { return r.groupSource().Allowed() }

func staticMap(list []StaticCluster) map[string]StaticCluster {
	m := make(map[string]StaticCluster, len(list))
	for _, c := range list {
		c.Stored.Access = cloneAccess(c.Stored.Access)
		c.Stored.AllowedGroups = slices.Clone(c.Stored.AllowedGroups)
		m[c.Stored.ID] = c
	}
	return m
}

// ReloadStatic replaces the static clusters while the registry serves. A
// cluster whose credentials did not change keeps its connection; one that went
// away or has new credentials ends what is open on it (OnGone).
func (r *Registry) ReloadStatic(ctx context.Context, list []StaticCluster) error {
	m := staticMap(list)
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if maps.EqualFunc(m, r.static, func(a, b StaticCluster) bool { return reflect.DeepEqual(a, b) }) {
		return nil
	}
	old := r.static
	r.static = m
	if r.store == nil {
		r.loadStaticLocked()
		return nil
	}
	if err := r.syncLocked(ctx); err != nil {
		r.static = old // tried again at the next reload
		return err
	}
	return nil
}

// loadStaticLocked makes the registry serve the static clusters only: there is
// no store.
func (r *Registry) loadStaticLocked() {
	current := r.snapshotEntriesLocked()
	next := map[string]*entry{}
	added := r.populateStaticLocked(next, current)
	r.mu.Lock()
	r.entries = next
	r.mu.Unlock()
	for id, old := range current {
		if next[id] != old {
			stopEntry(old)
			if next[id] == nil || next[id].stored.Creds != old.stored.Creds {
				r.gone(id)
			}
		}
	}
	for _, e := range added {
		r.startEntry(e)
	}
}

func (r *Registry) snapshotEntriesLocked() map[string]*entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	current := make(map[string]*entry, len(r.entries))
	for id, e := range r.entries {
		current[id] = e
	}
	return current
}

func (r *Registry) populateStaticLocked(next, current map[string]*entry) []*entry {
	if len(r.static) == 0 {
		return nil
	}
	ids := make([]string, 0, len(r.static))
	for id := range r.static {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var added []*entry
	for _, id := range ids {
		sc := r.static[id]
		c := sc.Stored
		l := sc.Look
		if old := current[id]; old != nil && old.managed && old.stored.Creds == c.Creds && old.stored.DisplayName == c.DisplayName {
			old.look.Store(&l)
			was, now := r.accessOf(old), &accessState{entries: normalAccess(c.Access), applied: c.RBACApplied}
			if same := sameAccess(was.entries, now.entries); !same || was.applied != now.applied {
				old.acc.Store(now)
				if !same {
					r.accessChanged(id)
				}
			}
			next[id] = old
			continue
		}
		f, err := r.build(c)
		if err != nil {
			r.opt.Logger.Warn("clusters: skipping a configured cluster that cannot be used", "cluster", c.ID, "reason", err.Error())
			continue
		}
		e := newEntry(c, f)
		e.managed = true
		e.look.Store(&l)
		next[id] = e
		added = append(added, e)
	}
	return added
}

// OnGone sets the function called, with the cluster id, after a cluster was
// removed or its credentials were replaced: everything still open on it (watches,
// log streams, shells) must end. It runs without the registry's locks held.
func (r *Registry) OnGone(fn func(id string)) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.onGone = fn
}

// OnStateChange sets the function called once when a cluster goes down or
// comes back (see StateChange). Call it before StartMonitor.
func (r *Registry) OnStateChange(fn StateChange) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.opt.OnState = fn
}

// OnUsageRead sets the function called after each check that read the CPU and
// memory of a cluster. Call it before StartMonitor.
func (r *Registry) OnUsageRead(fn UsageRead) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.opt.OnUsage = fn
}

// Writable reports whether clusters can be added.
func (r *Registry) Writable() bool { return r.store != nil }

// Primary returns the factory of the primary cluster.
func (r *Registry) Primary() *kube.Factory { return r.primary.factory }

// Load reads the stored clusters and any static clusters from SetStatic. An entry
// that cannot be used is skipped with a warning: the server starts without it.
func (r *Registry) Load(ctx context.Context) error {
	if r.store == nil {
		r.wmu.Lock()
		defer r.wmu.Unlock()
		r.loadStaticLocked()
		return nil
	}
	if r.opt.MaxStale > 0 {
		// One snapshot, and nothing counts as read unless all of it was.
		r.wmu.Lock()
		defer r.wmu.Unlock()
		return r.syncLocked(ctx)
	}
	snap, err := r.store.b.Load(ctx)
	if err != nil {
		// Whether a table of the primary cluster was saved is not known.
		r.wmu.Lock()
		r.unreadLocked(err)
		current := r.snapshotEntriesLocked()
		next := map[string]*entry{}
		added := r.populateStaticLocked(next, current)
		r.mu.Lock()
		r.entries = next
		r.mu.Unlock()
		for id, old := range current {
			if next[id] != old {
				stopEntry(old)
			}
		}
		for _, e := range added {
			r.startEntry(e)
		}
		r.wmu.Unlock()
		return err
	}
	list := r.store.parse(snap)
	r.wmu.Lock()
	defer r.wmu.Unlock()
	// The version read: a change made later (Reload, freshLocked) applies the
	// store again when another process (the CLI) moved it.
	r.version.Store(&snap.Version)
	current := r.snapshotEntriesLocked()
	next := map[string]*entry{}
	shadowed := map[string]bool{}
	added := r.populateStaticLocked(next, current)
	for _, c := range list {
		if _, isStatic := r.static[c.ID]; isStatic {
			shadowed[c.ID] = true
			r.opt.Logger.Warn("clusters: Helm-managed cluster is shadowing a stored console cluster in k9w-clusters", "cluster", c.ID)
			continue
		}
		f, err := r.build(c)
		if err != nil {
			r.opt.Logger.Warn("clusters: skipping a stored cluster that cannot be used", "cluster", c.ID, "reason", err.Error())
			continue
		}
		// Keep rows referencing groups removed from auth.groups intact so they are
		// flagged stale instead of silently dropped on save; Compute() ignores them.
		next[c.ID] = newEntry(c, f)
	}
	r.mu.Lock()
	r.entries = next
	r.shadowed = shadowed
	r.mu.Unlock()
	for id, old := range current {
		if next[id] != old {
			stopEntry(old)
		}
	}
	for _, e := range added {
		r.startEntry(e)
	}
	_ = r.loadPrimaryAccess(ctx) // logged there; an unread table gives administrators only
	// The looks are decoration; per-cluster debug settings are loaded alongside them.
	if snap, err := r.store.b.Load(ctx); err == nil {
		r.setLooks(snap)
		r.setDebugs(snap, false)
	}
	return nil
}

func newEntry(c Stored, f *kube.Factory) *entry {
	e := (&entry{id: c.ID, stored: c, factory: f, status: StatusUnknown}).startLife()
	e.acc.Store(&accessState{entries: normalAccess(c.Access), applied: c.RBACApplied})
	return e
}

// install is the install name of Options.Install, or the default one.
func (r *Registry) install() string {
	if r.opt.Install != "" {
		return r.opt.Install
	}
	return kube.DefaultInstallName
}

// InstallUser is the user k9w impersonates on every cluster.
func (r *Registry) InstallUser() string { return kube.InstallUser(r.install()) }

func (r *Registry) groupSource() kube.GroupSource {
	if r.opt.Groups != nil && len(r.opt.Groups.Allowed()) > 0 {
		return r.opt.Groups
	}
	return StaticGroups(kube.DefaultGroups)
}

// build makes the impersonating factory of a stored cluster.
func (r *Registry) build(c Stored) (*kube.Factory, error) {
	cfg := restConfig(c.Creds, r.opt.UserAgent, r.opt.Net)
	cfg.Timeout = 0 // watches, logs and exec are long-lived
	src := r.groupSource()
	f, err := kube.NewImpersonatingFactory(cfg, c.DisplayName, slices.Clone(src.Allowed()), 0)
	if err != nil {
		return nil, err
	}
	if err := f.SetInstall(r.install()); err != nil {
		return nil, err
	}
	f.UseAllowlist(src)
	id := c.ID
	f.SetForbiddenNote(func() string { return r.staleNote(id) })
	return f, nil
}

func (r *Registry) lookup(clusterID string) *entry {
	if clusterID == "" || clusterID == DefaultID {
		return r.primary
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.entries[clusterID]
}

// ErrNoAccess is returned for a cluster that exists but whose access table gives
// the account nothing. The server answers 403.
var ErrNoAccess = errors.New("clusters: no access to this cluster")

// ErrChecking is returned for a stored cluster the account has access to whose
// mode (impersonation or shared identity) is not known yet: the credentials are
// being checked. The server answers 503.
var ErrChecking = errors.New("clusters: checking this cluster's credentials, try again in a moment")

// Resolved is a cluster as one account may use it.
type Resolved struct {
	Factory *kube.Factory
	Info    Info
	// Identity is the account's identity on this cluster: Groups are the groups to
	// impersonate, computed from the access table alone (the account's other
	// groups are not passed on), and Member keeps the account's own groups. Every
	// cache and watch keyed by Identity.Key follows a change of the table at once.
	Identity kube.Identity
	Grant    Grant
}

// Resolve is the one place where an account becomes an identity on a cluster.
// id carries the account (Username, Groups = the account's own groups, or
// Member, once resolved) and the cluster (Cluster; "" or "default" is the
// primary one). ErrUnknown: no such cluster (or the dev identity on a stored
// one); ErrNoAccess: the table gives the account nothing there; ErrChecking:
// the stored cluster's mode is not read yet (ReadModes). The dev identity
// has the primary cluster and nothing is impersonated.
func (r *Registry) Resolve(id kube.Identity) (Resolved, error) { return r.resolve(id, false) }

// resolve is Resolve; listing lets a stored cluster whose mode is not known yet
// through (Visible lists it: only requests to it answer ErrChecking).
func (r *Registry) resolve(id kube.Identity, listing bool) (Resolved, error) {
	e := r.lookup(id.Cluster)
	if e == nil || e.home.Load() {
		return Resolved{}, ErrUnknown
	}
	if id.Dev {
		if !e.primary {
			return Resolved{}, ErrUnknown
		}
		return Resolved{Factory: e.factory, Info: r.info(e, false), Identity: id, Grant: Grant{All: true, Role: RoleAdmin}}, nil
	}
	member := id.Member
	if member == nil {
		member = id.Groups
	}
	if r.stale() && !kube.IsSuperAdmin(member) {
		// Access may have been taken away on another replica: refuse.
		return Resolved{}, ErrNoAccess
	}
	g := Compute(r.appliedTable(e), id.Username, member, r.groupSource().Allowed())
	if g.None() {
		return Resolved{}, ErrNoAccess
	}
	if !listing && !e.primary && e.shared.Load() == nil {
		// The mode is not known yet (just after a start, or new credentials the
		// cluster did not answer for): impersonation may be refused by a
		// credential that may not impersonate, and a shared identity is not
		// known to be safe. Nothing is tried until it is read (fail closed).
		// Only an account the table grants learns this; others get ErrNoAccess.
		return Resolved{}, ErrChecking
	}
	out := id
	out.Member = slices.Clone(member)
	if out.Member == nil {
		out.Member = []string{}
	}
	out.Groups = slices.Clone(g.Groups)
	info := hideServer(r.info(e, false), out.Member)
	info.Role, info.All, info.Namespaces = g.Role, g.All, slices.Clone(g.Namespaces)
	return Resolved{Factory: e.factory, Info: info, Identity: out, Grant: g}, nil
}

// CredentialsID tells the connection data a cluster is served with from any
// other without giving it away; "" for the primary cluster and unknown ones.
// Keep it where the credentials may be: it is a plain hash of them.
func (r *Registry) CredentialsID(clusterID string) string {
	e := r.lookup(clusterID)
	if e == nil || e.primary {
		return ""
	}
	b, _ := json.Marshal(e.stored.Creds)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// FactoryFor returns the factory of the cluster id.Cluster names ("" or
// "default": the primary one), ErrUnknown or ErrNoAccess (see Resolve).
func (r *Registry) FactoryFor(id kube.Identity) (*kube.Factory, error) {
	res, err := r.Resolve(id)
	if err != nil {
		return nil, err
	}
	return res.Factory, nil
}

// FactoryByID returns the factory of cluster id ("" or DefaultID: the primary
// one) without checking an account's access table; ErrUnknown if there is none
// or it is the home cluster. For internal services (alerts, group assistant).
func (r *Registry) FactoryByID(id string) (*kube.Factory, error) {
	e := r.lookup(id)
	if e == nil || e.home.Load() || e.factory == nil {
		return nil, ErrUnknown
	}
	return e.factory, nil
}

func (r *Registry) info(e *entry, refresh bool) Info {
	if refresh {
		r.refreshIfStale(e)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	l := e.lookNow()
	return Info{ID: e.id, DisplayName: e.display(), Server: e.server(), Primary: e.primary, Label: l.Label, Color: l.Color, Status: e.status, Version: e.version, SharedIdentity: r.sharedOf(e).shared()}
}

// Visible lists the clusters the account may use, the primary one first when it
// may. The status is the cached result of the last health check; a stale one is
// refreshed in the background. The dev identity has the primary cluster only.
func (r *Registry) Visible(id kube.Identity) []Info {
	var out []Info
	for _, e := range append([]*entry{r.primary}, r.sorted()...) {
		id := id
		id.Cluster = e.id
		if res, err := r.resolve(id, true); err == nil {
			info := res.Info
			info.Status, info.Version = r.info(e, true).Status, r.info(e, false).Version
			out = append(out, info)
		}
	}
	if out == nil {
		out = []Info{}
	}
	return out
}

func (r *Registry) sorted() []*entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*entry, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// Known lists every registered cluster (primary first) without triggering
// background health probes. Used by internal services such as alerts.
func (r *Registry) Known() []Info {
	out := []Info{r.info(r.primary, false)}
	for _, e := range r.sorted() {
		out = append(out, r.info(e, false))
	}
	return out
}

// HealthSnapshot is a lightweight read-only view of one cluster's latest
// monitor state, for internal consumers such as alerts (triggers no probes).
type HealthSnapshot struct {
	ID          string
	DisplayName string
	Primary     bool
	Status      string
	LastError   string
	LastErrorAt time.Time
	CheckedAt   time.Time
	DownSince   time.Time
}

// HealthSnapshots returns the latest monitor state of every registered cluster
// (primary first) without triggering background health probes.
func (r *Registry) HealthSnapshots() []HealthSnapshot {
	all := append([]*entry{r.primary}, r.sorted()...)
	out := make([]HealthSnapshot, 0, len(all))
	for _, e := range all {
		e.mu.Lock()
		s := HealthSnapshot{
			ID:          e.id,
			DisplayName: e.display(),
			Primary:     e.primary,
			Status:      e.status,
			LastError:   e.health.LastError,
			DownSince:   e.downSince,
		}
		if e.health.LastErrorAt != nil {
			s.LastErrorAt = *e.health.LastErrorAt
		}
		if e.health.CheckedAt != nil {
			s.CheckedAt = *e.health.CheckedAt
		}
		e.mu.Unlock()
		if l := e.lookNow(); l.Label != "" {
			s.DisplayName = l.Label
		}
		out = append(out, s)
	}
	return out
}

// Admin lists every cluster with its settings, the primary one first.
func (r *Registry) Admin() []AdminInfo {
	out := []AdminInfo{r.adminInfo(r.primary)}
	for _, e := range r.sorted() {
		out = append(out, r.adminInfo(e))
	}
	return out
}

// Stored lists the clusters an admin added, without the primary one.
func (r *Registry) Stored() []AdminInfo {
	var out []AdminInfo
	for _, e := range r.sorted() {
		out = append(out, r.adminInfo(e))
	}
	return out
}

// AdminGet returns one cluster, ErrUnknown if there is none.
func (r *Registry) AdminGet(id string) (AdminInfo, error) {
	e := r.lookup(id)
	if e == nil {
		return AdminInfo{}, ErrUnknown
	}
	return r.adminInfo(e), nil
}

func (r *Registry) adminInfo(e *entry) AdminInfo {
	a := AdminInfo{Info: r.info(e, true), AllowedGroups: []string{}}
	e.mu.Lock()
	a.Health = e.health
	e.mu.Unlock()
	if e.home.Load() {
		a.LastError = homeRefused
	}
	st := r.accessOf(e)
	a.Access = cloneAccess(Effective(st.entries))
	a.StaleGroups = r.staleGroupsIn(a.Access)
	a.AllowedGroups = groupNames(st.entries)
	a.RBACHash, a.RBACStale = r.rbacState(e, st)
	if e.primary {
		a.Mode = ModeImpersonation
		if r.accessNS != nil {
			cp := slices.Clone(*r.accessNS)
			a.AccessNamespaces = &cp
		}
		return a
	}
	if ss := r.sharedOf(e); ss != nil {
		a.Mode = ss.mode
		if ss.shared() {
			a.Ceiling = cloneCeiling(ss.ceiling)
			a.AccessExceeds = exceeds(ss, a.Access)
			a.RBACStale = false // nothing to apply: see the manifest's explanation
		}
	} else if why := e.modeErr.Load(); why != nil {
		// Not known: the view says why the reading failed (Mode stays "").
		a.Ceiling = &Ceiling{Error: *why, Namespaces: []NamespaceCeiling{}, Wide: "none"}
	}
	a.AuthKind = e.stored.Creds.AuthKind()
	a.FromKubeconfig = e.stored.Creds.FromKubeconfig
	a.CAFingerprint = e.stored.Creds.Fingerprint()
	a.Insecure = e.stored.Creds.Insecure
	a.Managed = e.managed
	if e.managed {
		a.ShadowedConsoleState = r.isShadowed(e.id)
	}
	a.CreatedAt, a.UpdatedAt = e.stored.CreatedAt, e.stored.UpdatedAt
	return a
}

// refreshIfStale starts a health check in the background when the cached one
// is older than the TTL and none is running.
func (r *Registry) refreshIfStale(e *entry) {
	if r.monitoring.Load() || r.opt.NoBackgroundChecks {
		return // the monitor keeps the snapshot fresh
	}
	e.mu.Lock()
	if e.checking || (!e.checkedAt.IsZero() && time.Since(e.checkedAt) < r.opt.HealthTTL) {
		e.mu.Unlock()
		return
	}
	e.checking = true
	seq := e.nextCheck()
	e.mu.Unlock()
	go r.probeAs(e.life, e, seq)
}

// Test connects with the credentials a spec resolves to. With id set, the
// stored credentials of that cluster fill what the spec leaves out.
//
// The stored credential of a cluster is only used for the address it was stored
// for: when the spec changes the server, the TLS settings or the CA, it must
// bring a credential of its own (resolve refuses otherwise), so a test cannot
// be used to send the stored token to another server.
func (r *Registry) Test(ctx context.Context, id string, spec Spec) (TestResult, error) {
	var base *Credentials
	if id == DefaultID {
		return r.testPrimary(ctx)
	}
	if id != "" {
		e := r.lookup(id)
		if e == nil || e.primary {
			return TestResult{}, ErrUnknown
		}
		base = &e.stored.Creds
	}
	c, err := resolve(spec, base)
	if err != nil {
		return TestResult{}, err
	}
	if err := r.checkServer(ctx, c); err != nil {
		return TestResult{}, err
	}
	res := r.test(ctx, c)
	switch r.homeVerdict(ctx, res) {
	case HomeYes:
		res.Warnings = append(res.Warnings, ErrHomeCluster.Error())
	case HomeUnknown:
		if res.OK {
			res.Warnings = append(res.Warnings, ErrHomeUnknown.Error())
		}
	}
	if res.OK {
		var st *sharedState
		if base != nil && *base == c {
			// The stored cluster as it is: its ceiling is read again and installed.
			st = r.recheck(ctx, r.lookup(id))
		} else if read, err := r.readMode(ctx, c); err == nil {
			st = read
		} else {
			res.Warnings = append(res.Warnings, "cannot tell whether the cluster would be served by impersonation or with a shared identity: "+err.Error())
		}
		res.withMode(st)
	} else if res.refused != 0 && base != nil && *base == c {
		// The stored credential was refused: the ceiling read with it before no
		// longer holds (D2 of the authorization test).
		e := r.lookup(id)
		r.markRefused(e, res.refused)
		if st := r.sharedOf(e); st.shared() {
			res.withMode(st)
		}
	}
	return res, nil
}

// testPrimary checks the primary cluster now, with k9w's own credential (the
// kubeconfig or the ServiceAccount it started with): the same probe the monitor
// runs, plus the permission to impersonate. The primary has no stored
// credentials, so the request's spec plays no part.
func (r *Registry) testPrimary(ctx context.Context) (TestResult, error) {
	e := r.primary
	if e == nil || e.factory == nil {
		return TestResult{}, ErrUnknown
	}
	r.probe(ctx, e)
	e.mu.Lock()
	status, version, lastErr := e.status, e.version, e.health.LastError
	e.mu.Unlock()
	res := TestResult{Warnings: []string{}}
	if status != StatusOK {
		res.Error = "cannot reach the API server"
		if lastErr != "" {
			res.Error += ": " + lastErr
		}
		return res, nil
	}
	res.OK, res.Version = true, version
	cs, err := e.factory.OwnClientset()
	if err != nil {
		res.Warnings = append(res.Warnings, "cannot check the permission to impersonate")
		return res, nil
	}
	tctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	res.CanImpersonate, res.ImpersonatesAnyUser, res.Warnings = checkImpersonation(tctx, cs, e.factory.ImpersonatedUser(), "k9w's own credentials", res.Warnings)
	return res, nil
}

// checkServer refuses a server whose host is an address k9w must not connect
// to (the answer names the field). A name is resolved here as well, but only
// the dialer's check is final: see NetPolicy.
func (r *Registry) checkServer(ctx context.Context, c Credentials) error {
	if err := r.opt.Net.CheckServer(ctx, c.Server); err != nil {
		return invalid("server", "%v", err)
	}
	return nil
}

func (r *Registry) test(ctx context.Context, c Credentials) TestResult {
	if r.opt.Test != nil {
		return r.opt.Test(ctx, c)
	}
	return testCredentials(ctx, c, r.opt.UserAgent, r.opt.Net, r.InstallUser())
}

// Add stores a new cluster. Unless force is set, the cluster must answer a
// connection test first (UnreachableError carries the result).
func (r *Registry) Add(ctx context.Context, spec Spec, force bool) (AdminInfo, error) {
	if r.store == nil {
		return AdminInfo{}, ErrNoStore
	}
	if err := ValidID(spec.ID); err != nil {
		return AdminInfo{}, err
	}
	name, err := cleanDisplayName(spec.DisplayName, spec.ID)
	if err != nil {
		return AdminInfo{}, err
	}
	table, _, err := r.accessFromSpec(spec)
	if err != nil {
		return AdminInfo{}, err
	}
	if spec.Delegated {
		return AdminInfo{}, ErrAdminRows // adding a cluster is for super-admins
	}
	look, err := cleanLook(Look{}.apply(spec))
	if err != nil {
		return AdminInfo{}, err
	}
	creds, err := resolve(spec, nil)
	if err != nil {
		return AdminInfo{}, err
	}
	if err := r.checkServer(ctx, creds); err != nil {
		return AdminInfo{}, err
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return AdminInfo{}, err
	}
	if r.lookup(spec.ID) != nil {
		return AdminInfo{}, ErrExists
	}
	if _, isStatic := r.static[spec.ID]; isStatic {
		return AdminInfo{}, ErrExists
	}
	if strings.TrimSpace(spec.DisplayName) != "" {
		if err := r.nameFree(name, spec.ID); err != nil {
			return AdminInfo{}, err
		}
	}
	reached, err := r.vet(ctx, creds, force)
	if err != nil {
		return AdminInfo{}, err
	}
	// A cluster saved while it does not answer (force) is not read now, which
	// would wait for the dial to time out: the monitor reads it.
	var mode *sharedState
	if reached {
		if m, merr := r.readMode(ctx, creds); merr == nil {
			mode = m // else not known: ErrChecking until the monitor reads it
		}
	}
	if err := checkCeiling(mode, nil, table); err != nil {
		return AdminInfo{}, err
	}
	now := r.opt.Now().UTC()
	st := Stored{ID: spec.ID, DisplayName: name, Access: table, RBACApplied: ManifestHash(r.manifest(spec.ID, table)), CreatedAt: now, UpdatedAt: now, Creds: creds}
	f, err := r.build(st)
	if err != nil {
		return AdminInfo{}, invalid("server", "%v", err)
	}
	if err := r.store.Create(ctx, st); err != nil {
		return AdminInfo{}, err
	}
	e := newEntry(st, f)
	if mode != nil {
		r.applyMode(e, mode, false)
	}
	r.mu.Lock()
	r.entries[st.ID] = e
	r.mu.Unlock()
	r.startEntry(e)
	// Also removes what a deleted cluster of the same id may have left.
	if err := r.setLookLocked(ctx, e, look); err != nil {
		r.opt.Logger.Warn("clusters: cannot save the label and colour", "cluster", e.id, "reason", err.Error())
	}
	return r.adminInfo(e), nil
}

// nameFree refuses a display name another cluster shows: the header shows the name only.
func (r *Registry) nameFree(name, id string) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for other, e := range r.entries {
		if other != id && strings.EqualFold(e.display(), name) {
			return invalid("displayName", "cluster %q has this name already", other)
		}
	}
	// The command line has no connection to the primary cluster, so no name of it.
	if r.primary != nil && r.primary.factory != nil && id != DefaultID && strings.EqualFold(r.primary.display(), name) {
		return invalid("displayName", "the primary cluster has this name already")
	}
	return nil
}

// Update changes a stored cluster. Credential fields the spec leaves out keep
// their stored value; the factory is rebuilt.
func (r *Registry) Update(ctx context.Context, id string, spec Spec, force bool) (AdminInfo, error) {
	if id == DefaultID {
		return r.updatePrimary(ctx, spec)
	}
	if e := r.lookup(id); e != nil && e.managed {
		return AdminInfo{}, ErrManaged
	}
	if r.store == nil {
		return AdminInfo{}, ErrNoStore
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return AdminInfo{}, err
	}
	old := r.lookup(id)
	if old == nil || old.primary {
		return AdminInfo{}, ErrUnknown
	}
	if old.managed {
		return AdminInfo{}, ErrManaged
	}
	look, err := cleanLook(old.lookNow().apply(spec))
	if err != nil {
		return AdminInfo{}, err
	}
	st := old.stored
	oldAcc := r.accessOf(old)
	st.Access, st.RBACApplied = oldAcc.entries, oldAcc.applied
	// A name stored before these rules is kept as long as it is not changed.
	if spec.DisplayName != "" && strings.TrimSpace(spec.DisplayName) != st.DisplayName {
		name, err := cleanDisplayName(spec.DisplayName, id)
		if err != nil {
			return AdminInfo{}, err
		}
		if err := r.nameFree(name, id); err != nil {
			return AdminInfo{}, err
		}
		st.DisplayName = name
	}
	table, given, err := r.accessFromSpecFor(spec, oldAcc.entries)
	if err != nil {
		return AdminInfo{}, err
	}
	if given && spec.Delegated && !r.sameKeptRows(oldAcc.entries, table) {
		return AdminInfo{}, ErrAdminRows
	}
	if given {
		st.RBACApplied = r.settled(old, oldAcc)
		st.Access = table
	}
	creds, err := resolve(spec, &st.Creds)
	if err != nil {
		return AdminInfo{}, err
	}
	changed := creds != st.Creds
	old.mu.Lock() // the monitor writes the status
	reached := old.status != StatusUnreachable
	old.mu.Unlock()
	if changed {
		if err := r.checkServer(ctx, creds); err != nil {
			return AdminInfo{}, err
		}
		if reached, err = r.vet(ctx, creds, force); err != nil {
			return AdminInfo{}, err
		}
	}
	// An edit reads the mode and ceiling again (of the new credentials, if they
	// changed), unless the cluster does not answer: the monitor reads it then.
	var mode *sharedState
	merr := errUnreached
	if reached {
		mode, merr = r.readMode(ctx, creds)
	}
	switch {
	case changed:
		mode = settleMode(nil, mode, merr)
	case !reached:
		mode = old.shared.Load() // a cluster that is down keeps what was read last
	default:
		mode = settleMode(old.shared.Load(), mode, merr)
	}
	if given {
		if err := checkCeiling(mode, oldAcc.entries, table); err != nil {
			return AdminInfo{}, err
		}
	}
	st.Creds = creds
	st.UpdatedAt = r.opt.Now().UTC()
	f, err := r.build(st)
	if err != nil {
		return AdminInfo{}, invalid("server", "%v", err)
	}
	if err := r.replace(ctx, old, st); err != nil {
		return AdminInfo{}, err
	}
	e := newEntry(st, f)
	// The old state (same credentials), so that installing the new one below tells
	// whether rights changed. New credentials start unknown (ErrChecking).
	if !changed {
		e.shared.Store(old.shared.Load())
	}
	prev := old.lookNow()
	e.look.Store(&prev)
	if dbg := old.debug.Load(); dbg != nil {
		cp := *dbg
		e.debug.Store(&cp)
	}
	r.mu.Lock()
	r.entries[id] = e
	r.mu.Unlock()
	stopEntry(old)
	if mode != nil {
		r.applyMode(e, mode, !changed)
	}
	r.startEntry(e)
	if spec.Label != nil || spec.Color != nil {
		if err := r.setLookLocked(ctx, e, look); err != nil {
			return AdminInfo{}, err
		}
	}
	if changed {
		// The old credentials are gone: what is open with them ends.
		r.gone(id)
	} else if !sameAccess(oldAcc.entries, st.Access) {
		// Users that lost access must not keep what they have open.
		r.accessChanged(id)
	}
	return r.adminInfo(e), nil
}

// Remove deletes a stored cluster.
func (r *Registry) Remove(ctx context.Context, id string) error {
	return r.remove(ctx, id)
}

func (r *Registry) remove(ctx context.Context, id string) error {
	if e := r.lookup(id); e != nil && e.managed {
		return ErrManaged
	}
	if r.store == nil {
		return ErrNoStore
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return err
	}
	e := r.lookup(id)
	if e == nil || e.primary {
		return ErrUnknown
	}
	if e.managed {
		return ErrManaged
	}
	if err := r.store.Delete(ctx, id); err != nil && !errors.Is(err, ErrUnknown) {
		return err
	}
	r.mu.Lock()
	old := r.entries[id]
	delete(r.entries, id)
	r.mu.Unlock()
	stopEntry(old)
	r.gone(id)
	return nil
}

func (r *Registry) isShadowed(id string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.shadowed[id]
}

// ClearShadowed deletes the stale stored console record in k9w-clusters for a
// Helm-managed cluster without touching the live Helm-managed cluster entry.
func (r *Registry) ClearShadowed(ctx context.Context, id string) error {
	if r.store == nil {
		return ErrNoStore
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return err
	}
	e := r.lookup(id)
	if e == nil || !e.managed {
		return ErrUnknown
	}
	if err := r.store.Delete(ctx, id); err != nil && !errors.Is(err, ErrUnknown) {
		return err
	}
	r.mu.Lock()
	delete(r.shadowed, id)
	r.mu.Unlock()
	return nil
}

// OnAccessChange sets the function called, with the cluster id, after the
// groups allowed to use a cluster changed: what users that lost access have
// open on it (watches, log streams, shells) must end now, not at the next
// periodic session check. It runs without the registry's locks held.
func (r *Registry) OnAccessChange(fn func(id string)) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.onAccess = fn
}

func (r *Registry) accessChanged(id string) {
	if r.onAccess != nil {
		fn := r.onAccess
		go fn(id)
	}
}

// gone tells the OnGone function, in a goroutine of its own so that no lock
// of the registry is held while sockets are closed.
func (r *Registry) gone(id string) {
	if r.onGone != nil {
		fn := r.onGone
		go fn(id)
	}
}

// UnreachableError is returned by Add and Update when the test failed and
// force was not set. It wraps ErrUnreachable.
type UnreachableError struct{ Result TestResult }

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("%v: %s", ErrUnreachable, e.Result.Error)
}
func (e *UnreachableError) Unwrap() error { return ErrUnreachable }

// vet runs the connection test of a cluster that is about to be saved. It
// refuses the cluster k9w itself runs in (it is the primary cluster, and
// registering it again under another id would escape the protected-namespace
// rules and the allowed groups of the primary one), a cluster that answered but
// cannot be told apart from it (home.go), and, unless force is set, a cluster
// that does not answer. The test runs with force as well: the identity of the
// cluster is checked either way.
// vet tests the credentials before they are saved; reached tells whether the
// cluster answered.
func (r *Registry) vet(ctx context.Context, c Credentials, force bool) (reached bool, err error) {
	res := r.test(ctx, c)
	switch r.homeVerdict(ctx, res) {
	case HomeYes:
		return false, invalid("server", "%s", ErrHomeCluster)
	case HomeUnknown:
		if res.OK {
			return false, invalid("server", "%s", ErrHomeUnknown)
		}
	}
	if !force && !res.OK {
		return false, &UnreachableError{Result: res}
	}
	return res.OK, nil
}

// errUnreached: the mode was not read because the cluster does not answer.
var errUnreached = errors.New("the cluster does not answer")

// ErrHomeCluster is why a cluster is refused when it is the one k9w runs in.
var ErrHomeCluster = errors.New("this is the cluster k9w runs in; it is already the primary cluster")

type actorKey struct{}

// WithActor tells the registry who is asking, so that the UID of the primary
// cluster is read as that person (an administrator, who can read kube-system)
// when k9w's own credentials may not.
func WithActor(ctx context.Context, id kube.Identity) context.Context {
	return context.WithValue(ctx, actorKey{}, id)
}

var kubeSystem = kube.GVR{Version: "v1", Resource: "namespaces"}

// primaryUID is the UID of kube-system of the primary cluster, "" when it
// cannot be read. A UID that was read is kept: it never changes.
func (r *Registry) primaryUID(ctx context.Context) string {
	if p := r.homeUID.Load(); p != nil {
		return *p
	}
	var uid string
	if r.opt.HomeUID != nil {
		uid = r.opt.HomeUID(ctx)
	} else {
		uid = r.readPrimaryUID(ctx)
	}
	if uid != "" {
		r.homeUID.Store(&uid)
	}
	return uid
}

const homeRefused = "this is the cluster k9w runs in; it is refused under another id: remove it"

func (r *Registry) readPrimaryUID(ctx context.Context) string {
	if r.primary == nil || r.primary.factory == nil {
		return "" // the CLI has no primary cluster: nothing to compare with
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	read := func(c *kube.Client, err error) string {
		if err != nil {
			return ""
		}
		o, err := c.GetObject(ctx, kubeSystem, "", "kube-system")
		if err != nil {
			return ""
		}
		meta, _ := o["metadata"].(map[string]any)
		uid, _ := meta["uid"].(string)
		return uid
	}
	if id, ok := ctx.Value(actorKey{}).(kube.Identity); ok {
		if uid := read(r.primary.factory.For(id)); uid != "" {
			return uid
		}
	}
	return read(r.primary.factory.Own())
}
