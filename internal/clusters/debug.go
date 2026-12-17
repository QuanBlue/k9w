package clusters

// Per-cluster debug container settings (ADR 0027): each cluster's override is
// stored as its own sealed entry in the clusters store (debug.<id>, primary:
// debug.default), bound with AES-256-GCM under the cluster id so an entry
// cannot be edited or moved to another cluster. When no web override is stored,
// deployment defaults (--debug-clusters / Helm debug.clusters.<id>, plus
// --debug-node-enabled / --debug-node-namespace for the primary cluster) apply;
// new clusters default to debug off, node debug off, namespace "default".

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	debugPrefix      = "debug."
	debugMigratedKey = "meta.debug_migrated"
)

// EphemeralContainersRBACSnippet is the RBAC rule editors need for ephemeral
// debug containers (also included in ClusterRole k9w-edit from rbac.go).
const EphemeralContainersRBACSnippet = `# Included in ClusterRole k9w-edit (Admin > Clusters > Edit > Access > RBAC YAML)
rules:
  - apiGroups: [""]
    resources: [pods/ephemeralcontainers]
    verbs: [get, patch, update]`

// DebugConfig is the per-cluster debug container configuration.
type DebugConfig struct {
	Enabled       bool   `json:"enabled"`
	NodeEnabled   bool   `json:"nodeEnabled"`
	NodeNamespace string `json:"nodeNamespace"`
	// Fields, when set, are the fields the console set (config.DebugField*):
	// the others follow the deployment defaults. A record without Fields (older
	// releases) sets all three.
	Fields    []string  `json:"fields,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
	By        string    `json:"by,omitempty"`
}

// DebugState is what the admin API returns for one cluster's debug settings.
type DebugState struct {
	DebugConfig
	// Source is "web" (saved in Admin > Clusters > Edit > Debug), "deployment"
	// (from --debug-clusters or primary --debug-node-* flags/Helm), or "default".
	Source string `json:"source"`
	// HelmFields are the fields the deployment sets (config.Debug.ClusterHelmFields).
	HelmFields []string `json:"helmFields,omitempty"`
}

// DebugSeed carries legacy global debug values used once on first start to seed
// existing clusters when upgrading from global node-debug settings.
type DebugSeed struct {
	// HasLegacyKeys is true when settings.json or k9w-settings carried the
	// retired debug-node-enabled or debug-node-namespace keys.
	HasLegacyKeys bool
	FeatureDebug  bool
	NodeEnabled   bool
	NodeNamespace string
}

// DebugTestCheck is one read-only check line returned by TestDebug.
type DebugTestCheck struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Status  string `json:"status"` // "ok" | "fail" | "warn"
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

// DebugTestResult is the response of POST /api/admin/clusters/{id}/debug/test.
type DebugTestResult struct {
	OK            bool             `json:"ok"`
	Cluster       string           `json:"cluster"`
	NodeNamespace string           `json:"nodeNamespace"`
	Checks        []DebugTestCheck `json:"checks"`
}

// DebugTestOptions configures one read-only debug readiness test for a cluster.
type DebugTestOptions struct {
	Cluster         string
	NodeNamespace   string
	Caller          kube.Identity
	SuperAdmin      bool
	Protect         *protect.Policy
	CallerClientset kubernetes.Interface
	EditorClientset func(group string) (kubernetes.Interface, error)
}

func cleanDebugConfig(c DebugConfig) (DebugConfig, error) {
	ns := strings.TrimSpace(c.NodeNamespace)
	if ns == "" {
		ns = config.DefaultDebugNodeNamespace
	}
	validNS, err := config.ValidateDebugNamespace(ns)
	if err != nil {
		return DebugConfig{}, invalid("nodeNamespace", "%v", err)
	}
	c.NodeNamespace = validNS
	return c, nil
}

func debugAAD(id string) []byte { return []byte("k9w/cluster-debug/v1\x00" + id) }

func (s *Store) sealDebug(id string, c DebugConfig) ([]byte, error) {
	plain, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return store.Seal(s.key, debugAAD(id), plain)
}

func (s *Store) saveDebug(ctx context.Context, id string, c DebugConfig) error {
	sealed, err := s.sealDebug(id, c)
	if err != nil {
		return err
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		data[debugPrefix+id] = sealed
		return nil
	})
}

func (s *Store) deleteDebug(ctx context.Context, id string) error {
	return s.mutate(ctx, func(data map[string][]byte) error {
		delete(data, debugPrefix+id)
		return nil
	})
}

// parseDebugs decrypts every debug.<id> entry in snap. An entry that does not
// open (edited or copied to another id) is skipped with a warning (fail closed).
func (s *Store) parseDebugs(snap store.Snapshot) map[string]DebugConfig {
	out := map[string]DebugConfig{}
	for name, raw := range snap.Data {
		id, ok := strings.CutPrefix(name, debugPrefix)
		if !ok {
			continue
		}
		var c DebugConfig
		plain, err := store.Open(s.key, debugAAD(id), raw)
		if err == nil {
			err = json.Unmarshal(plain, &c)
		}
		if err == nil {
			c, err = cleanDebugConfig(c)
		}
		if err != nil {
			s.log.Warn("clusters store: skipping an unusable debug entry", "entry", name)
			continue
		}
		out[id] = c
	}
	return out
}

// SetDebugDefaults sets the deployment defaults for per-cluster debug settings
// (from config.Debug and whether k9w runs in dev mode). Call before Load.
func (r *Registry) SetDebugDefaults(cfg config.Debug, dev bool) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.debugDefaults = cfg
	r.debugDev = dev
}

// OnDebugChange sets the function called when a cluster's effective debug
// settings change (after SetDebug or Reload), so active debug sessions can be
// torn down when a switch turns off. Runs without registry locks held.
func (r *Registry) OnDebugChange(fn func(id string, old, now DebugConfig)) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.onDebug = fn
}

func (r *Registry) debugChanged(id string, old, now DebugConfig) {
	if r.onDebug != nil {
		fn := r.onDebug
		go fn(id, old, now)
	}
}

func (r *Registry) debugStateOfEntry(e *entry) DebugState {
	def, fromDeploy := r.debugDefaults.ClusterDefaults(e.id, r.debugDev)
	helm := r.debugDefaults.ClusterHelmFields(e.id)
	if p := e.debug.Load(); p != nil {
		c := *p
		if c.Fields != nil {
			// Only the fields the console set; the others follow the deployment.
			m := DebugConfig{Enabled: def.Enabled, NodeEnabled: def.NodeEnabled, NodeNamespace: def.NodeNamespace, Fields: slices.Clone(c.Fields), UpdatedAt: c.UpdatedAt, By: c.By}
			for _, f := range c.Fields {
				switch f {
				case config.DebugFieldEnabled:
					m.Enabled = c.Enabled
				case config.DebugFieldNodeEnabled:
					m.NodeEnabled = c.NodeEnabled
				case config.DebugFieldNodeNamespace:
					m.NodeNamespace = c.NodeNamespace
				}
			}
			c = m
		}
		if c.NodeNamespace == "" {
			c.NodeNamespace = config.DefaultDebugNodeNamespace
		}
		return DebugState{DebugConfig: c, Source: "web", HelmFields: helm}
	}
	src := "default"
	if fromDeploy {
		src = "deployment"
	}
	return DebugState{
		DebugConfig: DebugConfig{
			Enabled:       def.Enabled,
			NodeEnabled:   def.NodeEnabled,
			NodeNamespace: def.NodeNamespace,
		},
		Source:     src,
		HelmFields: helm,
	}
}

// debugFieldsOf lists the fields of c that differ from the deployment default
// def: what a console record has to keep.
func debugFieldsOf(c DebugConfig, def config.ClusterDebugSettings) []string {
	var out []string
	if c.Enabled != def.Enabled {
		out = append(out, config.DebugFieldEnabled)
	}
	if c.NodeEnabled != def.NodeEnabled {
		out = append(out, config.DebugFieldNodeEnabled)
	}
	if c.NodeNamespace != def.NodeNamespace {
		out = append(out, config.DebugFieldNodeNamespace)
	}
	return out
}

// DebugOf returns the effective per-cluster debug config for id ("" or
// "default" is the primary cluster). Unknown clusters return safe off defaults.
func (r *Registry) DebugOf(id string) DebugConfig {
	e := r.lookup(id)
	if e == nil || e.home.Load() {
		return DebugConfig{NodeNamespace: config.DefaultDebugNodeNamespace}
	}
	return r.debugStateOfEntry(e).DebugConfig
}

// DebugState returns the effective per-cluster debug settings and their source
// ("web", "deployment", or "default") for cluster id, or ErrUnknown.
func (r *Registry) DebugState(id string) (DebugState, error) {
	e := r.lookup(id)
	if e == nil || e.home.Load() {
		return DebugState{}, ErrUnknown
	}
	return r.debugStateOfEntry(e), nil
}

// setDebugs applies the debug.<id> entries from snap to every cluster (primary,
// stored, and config-managed static clusters). Call with wmu held. When notify
// is true, turning a switch off invokes OnDebugChange.
func (r *Registry) setDebugs(snap store.Snapshot, notify bool) {
	if r.store == nil {
		return
	}
	cfgs := r.store.parseDebugs(snap)
	for _, e := range append([]*entry{r.primary}, r.sorted()...) {
		old := r.debugStateOfEntry(e).DebugConfig
		if c, ok := cfgs[e.id]; ok {
			cp := c
			e.debug.Store(&cp)
		} else {
			e.debug.Store(nil)
		}
		if notify {
			now := r.debugStateOfEntry(e).DebugConfig
			if old.Enabled != now.Enabled || old.NodeEnabled != now.NodeEnabled || old.NodeNamespace != now.NodeNamespace {
				r.debugChanged(e.id, old, now)
			}
		}
	}
}

// SetDebug stores and activates per-cluster debug settings for cluster id
// (primary, stored, or config-managed). When the submitted values match the
// deployment default, any stored override is removed so future Helm upgrades
// apply again. Requires a writable store.
func (r *Registry) SetDebug(ctx context.Context, id string, cfg DebugConfig, by string) (DebugState, error) {
	if r.store == nil {
		return DebugState{}, ErrNoStore
	}
	clean, err := cleanDebugConfig(cfg)
	if err != nil {
		return DebugState{}, err
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return DebugState{}, err
	}
	e := r.lookup(id)
	if e == nil || e.home.Load() {
		return DebugState{}, ErrUnknown
	}
	old := r.debugStateOfEntry(e).DebugConfig
	def, _ := r.debugDefaults.ClusterDefaults(e.id, r.debugDev)
	// Only the fields that differ from the deployment are stored: the others keep
	// following it (a later helm upgrade applies to them).
	clean.Fields = debugFieldsOf(clean, def)
	if len(clean.Fields) == 0 {
		if err := r.store.deleteDebug(ctx, e.id); err != nil {
			return DebugState{}, err
		}
		e.debug.Store(nil)
		st := r.debugStateOfEntry(e)
		if old.Enabled != st.Enabled || old.NodeEnabled != st.NodeEnabled || old.NodeNamespace != st.NodeNamespace {
			r.debugChanged(e.id, old, st.DebugConfig)
		}
		return st, nil
	}
	clean.UpdatedAt = r.opt.Now().UTC()
	clean.By = by
	if err := r.store.saveDebug(ctx, e.id, clean); err != nil {
		return DebugState{}, err
	}
	cp := clean
	e.debug.Store(&cp)
	st := r.debugStateOfEntry(e)
	if old.Enabled != st.Enabled || old.NodeEnabled != st.NodeEnabled || old.NodeNamespace != st.NodeNamespace {
		r.debugChanged(e.id, old, st.DebugConfig)
	}
	return st, nil
}

// ResetDebug deletes any console override (debug.<id>) in k9w-clusters so the
// cluster returns to its deployment/built-in defaults and follows future Helm
// upgrades.
func (r *Registry) ResetDebug(ctx context.Context, id string) (DebugState, error) {
	if r.store == nil {
		return DebugState{}, ErrNoStore
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.freshLocked(ctx); err != nil {
		return DebugState{}, err
	}
	e := r.lookup(id)
	if e == nil || e.home.Load() {
		return DebugState{}, ErrUnknown
	}
	old := r.debugStateOfEntry(e).DebugConfig
	if err := r.store.deleteDebug(ctx, e.id); err != nil {
		return DebugState{}, err
	}
	e.debug.Store(nil)
	st := r.debugStateOfEntry(e)
	if old.Enabled != st.Enabled || old.NodeEnabled != st.NodeEnabled || old.NodeNamespace != st.NodeNamespace {
		r.debugChanged(e.id, old, st.DebugConfig)
	}
	return st, nil
}

var errDebugAlreadyMigrated = errors.New("clusters store: debug settings already migrated")

// MigrateDebug runs once on first start (guarded by meta.debug_migrated in the
// clusters store). When legacy global debug settings were present, it seeds
// every existing cluster (primary + stored + static) that does not already have
// a debug.<id> record or an explicit --debug-clusters entry. Subsequent starts
// and newly added clusters are unaffected.
func (r *Registry) MigrateDebug(ctx context.Context, seed DebugSeed) (int, error) {
	if r.store == nil {
		return 0, nil
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()

	ids := make([]string, 0, 1+len(r.entries))
	ids = append(ids, DefaultID)
	for _, e := range r.sorted() {
		if !e.home.Load() {
			ids = append(ids, e.id)
		}
	}

	// Only settings saved by an older build (retired keys) are seeded. Seeding
	// from deployment flags would write web records that silently override
	// later changes to --debug-node-* / Helm debug.node.*.
	shouldSeed := seed.HasLegacyKeys

	ns := strings.TrimSpace(seed.NodeNamespace)
	if validNS, err := config.ValidateDebugNamespace(ns); err == nil {
		ns = validNS
	} else {
		ns = config.DefaultDebugNodeNamespace
	}

	now := r.opt.Now().UTC()
	seeded := 0
	err := r.store.mutate(ctx, func(data map[string][]byte) error {
		if len(data[debugMigratedKey]) > 0 {
			return errDebugAlreadyMigrated
		}
		seeded = 0
		if shouldSeed {
			for _, id := range ids {
				if _, exists := data[debugPrefix+id]; exists {
					continue
				}
				if _, inDeploy := r.debugDefaults.Clusters[id]; inDeploy {
					continue
				}
				c := DebugConfig{
					Enabled:       seed.FeatureDebug,
					NodeEnabled:   seed.NodeEnabled,
					NodeNamespace: ns,
					UpdatedAt:     now,
					By:            "migration",
				}
				sealed, err := r.store.sealDebug(id, c)
				if err != nil {
					return err
				}
				data[debugPrefix+id] = sealed
				seeded++
			}
		}
		data[debugMigratedKey] = []byte(now.Format(time.RFC3339))
		return nil
	})
	if errors.Is(err, errDebugAlreadyMigrated) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if seeded > 0 {
		if snap, serr := r.store.b.Load(ctx); serr == nil {
			r.version.Store(&snap.Version)
			r.setDebugs(snap, false)
		}
		r.opt.Logger.Info("clusters: migrated legacy global debug settings to per-cluster defaults", "clusters", seeded, "enabled", seed.FeatureDebug, "nodeEnabled", seed.NodeEnabled, "nodeNamespace", ns)
	}
	return seeded, nil
}

// TestDebug runs read-only checks for debug containers and node debug on one
// cluster: namespace existence, k9w namespace protection, Pod Security
// Admission labels, and whether the editor role has pods/ephemeralcontainers.
// It never creates or modifies any object in Kubernetes.
func (r *Registry) TestDebug(ctx context.Context, opt DebugTestOptions) (DebugTestResult, error) {
	id := opt.Cluster
	if id == "" {
		id = DefaultID
	}
	e := r.lookup(id)
	if e == nil || e.home.Load() {
		return DebugTestResult{}, ErrUnknown
	}
	ns := strings.TrimSpace(opt.NodeNamespace)
	if ns == "" {
		ns = r.debugStateOfEntry(e).NodeNamespace
	}
	validNS, err := config.ValidateDebugNamespace(ns)
	if err != nil {
		return DebugTestResult{}, invalid("nodeNamespace", "%v", err)
	}
	ns = validNS

	tctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()

	// Check 2 (evaluated first): namespace protection in k9w.
	protectedCheck := DebugTestCheck{
		ID:      "namespace_protected",
		Label:   "Namespace not protected in k9w",
		Status:  "ok",
		Message: fmt.Sprintf("Namespace %q is not protected in k9w.", ns),
	}
	callerDenied := false
	if opt.Protect != nil {
		scopedID := kube.Identity{
			Username: "k9w-debug-test",
			Cluster:  e.id,
			Groups:   []string{kube.ClusterAdminGroup},
			Member:   []string{},
		}
		if msg, denied := opt.Protect.DeniedWrite(scopedID, ns); denied {
			protectedCheck.Status = "fail"
			protectedCheck.Message = msg
			protectedCheck.Fix = "Pick a non-protected namespace (such as default or a dedicated debug namespace) for node debug pods."
		}
		if !opt.SuperAdmin {
			if _, denied := opt.Protect.DeniedWrite(opt.Caller, ns); denied {
				callerDenied = true
			}
		}
	}

	// Build caller clientset for read-only namespace lookup.
	shared := r.sharedOf(e).shared()
	var callerCS kubernetes.Interface
	var csErr error
	if opt.CallerClientset != nil {
		callerCS = opt.CallerClientset
	} else if e.factory != nil {
		if shared || opt.Caller.Dev {
			callerCS, csErr = e.factory.OwnClientset()
		} else {
			callerCS, csErr = e.factory.ClientsetFor(opt.Caller)
			if errors.Is(csErr, kube.ErrNoImpersonation) {
				callerCS, csErr = e.factory.OwnClientset()
			}
		}
	} else {
		csErr = errors.New("cluster client unavailable")
	}

	// Check 1 (namespace exists) and Check 3 (Pod Security Admission labels).
	var existsCheck, psaCheck DebugTestCheck
	existsCheck.ID, existsCheck.Label = "namespace_exists", "Namespace exists"
	psaCheck.ID, psaCheck.Label = "pod_security", "Pod Security labels"

	switch {
	case callerDenied:
		existsCheck.Status = "fail"
		existsCheck.Message = fmt.Sprintf("Skipped: namespace %q is protected in k9w.", ns)
		psaCheck.Status = "fail"
		psaCheck.Message = fmt.Sprintf("Skipped: namespace %q is protected in k9w.", ns)
	case csErr != nil:
		existsCheck.Status = "fail"
		existsCheck.Message = "Cannot build cluster client: " + csErr.Error()
		psaCheck.Status = "fail"
		psaCheck.Message = "Skipped: could not read namespace labels."
	default:
		nsObj, gerr := callerCS.CoreV1().Namespaces().Get(tctx, ns, metav1.GetOptions{})
		switch {
		case gerr == nil:
			existsCheck.Status = "ok"
			existsCheck.Message = fmt.Sprintf("Namespace %q exists.", ns)
			enforce := strings.TrimSpace(nsObj.Labels["pod-security.kubernetes.io/enforce"])
			switch enforce {
			case "":
				psaCheck.Status = "ok"
				psaCheck.Message = fmt.Sprintf("Namespace %q has no pod-security.kubernetes.io/enforce label; privileged hostPID node debug pods are allowed.", ns)
			case "privileged":
				psaCheck.Status = "ok"
				psaCheck.Message = fmt.Sprintf("Namespace %q sets pod-security.kubernetes.io/enforce=privileged; privileged hostPID node debug pods are allowed.", ns)
			default:
				psaCheck.Status = "fail"
				psaCheck.Message = fmt.Sprintf("Namespace %q enforces Pod Security %q (pod-security.kubernetes.io/enforce=%s), which refuses privileged hostPID node debug pods.", ns, enforce, enforce)
				psaCheck.Fix = fmt.Sprintf("Switch Node debug namespace to a privileged namespace, or label %q to allow privileged pods:", ns)
				psaCheck.Snippet = fmt.Sprintf("kubectl label namespace %s pod-security.kubernetes.io/enforce=privileged --overwrite", ns)
			}
		case apierrors.IsNotFound(gerr):
			existsCheck.Status = "fail"
			existsCheck.Message = fmt.Sprintf("Namespace %q does not exist on this cluster.", ns)
			existsCheck.Fix = "Create the namespace or change Node debug namespace to an existing namespace."
			existsCheck.Snippet = fmt.Sprintf("kubectl create namespace %s", ns)
			psaCheck.Status = "fail"
			psaCheck.Message = fmt.Sprintf("Skipped: namespace %q does not exist.", ns)
		case apierrors.IsForbidden(gerr):
			existsCheck.Status = "fail"
			existsCheck.Message = fmt.Sprintf("Cannot read namespace %q: forbidden by Kubernetes RBAC.", ns)
			existsCheck.Fix = "Grant get on namespaces or apply the RBAC manifest from Admin > Clusters > Edit > Access > RBAC YAML."
			psaCheck.Status = "fail"
			psaCheck.Message = "Skipped: could not read namespace labels."
		default:
			existsCheck.Status = "fail"
			existsCheck.Message = "Cannot read namespace: " + errorClass(gerr)
			psaCheck.Status = "fail"
			psaCheck.Message = "Skipped: could not read namespace labels."
		}
	}

	// Check 4: editor role has pods/ephemeralcontainers.
	rbacNS := ns
	if callerDenied {
		rbacNS = config.DefaultDebugNodeNamespace
	}
	rbacCheck := r.checkEditorEphemeralRBAC(tctx, e, shared, rbacNS, callerCS, opt)

	checks := []DebugTestCheck{existsCheck, protectedCheck, psaCheck, rbacCheck}
	ok := true
	for _, c := range checks {
		if c.Status != "ok" {
			ok = false
			break
		}
	}
	return DebugTestResult{
		OK:            ok,
		Cluster:       e.id,
		NodeNamespace: ns,
		Checks:        checks,
	}, nil
}

func (r *Registry) editorGroupForCheck(e *entry, fallbackNS string) (group, ns string) {
	table := Effective(r.accessOf(e).entries)
	for _, row := range table {
		if row.Role == RoleEditor && !row.None && len(row.Namespaces) == 0 {
			return "k9w:editor", fallbackNS
		}
	}
	for _, row := range table {
		if row.Role == RoleEditor && !row.None && len(row.Namespaces) > 0 {
			if slices.Contains(row.Namespaces, fallbackNS) {
				return kube.NSGroup(fallbackNS, RoleEditor), fallbackNS
			}
			return kube.NSGroup(row.Namespaces[0], RoleEditor), row.Namespaces[0]
		}
	}
	return "k9w:editor", fallbackNS
}

func (r *Registry) checkEditorEphemeralRBAC(ctx context.Context, e *entry, shared bool, fallbackNS string, callerCS kubernetes.Interface, opt DebugTestOptions) DebugTestCheck {
	check := DebugTestCheck{
		ID:    "editor_rbac",
		Label: "Editor role has pods/ephemeralcontainers",
	}
	ssarCheck := func(cs kubernetes.Interface, ns string) (bool, error) {
		res, err := cs.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authv1.SelfSubjectAccessReview{
			Spec: authv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: &authv1.ResourceAttributes{
					Namespace:   ns,
					Verb:        "update",
					Group:       "",
					Resource:    "pods",
					Subresource: "ephemeralcontainers",
				},
			},
		}, metav1.CreateOptions{})
		if err != nil {
			return false, err
		}
		return res.Status.Allowed, nil
	}

	if shared || opt.Caller.Dev {
		cs := callerCS
		if cs == nil && e.factory != nil {
			var err error
			cs, err = e.factory.OwnClientset()
			if err != nil {
				check.Status = "fail"
				check.Message = "Cannot build cluster client: " + err.Error()
				return check
			}
		}
		if cs == nil {
			check.Status = "fail"
			check.Message = "Cluster client unavailable."
			return check
		}
		allowed, err := ssarCheck(cs, fallbackNS)
		if err != nil {
			check.Status = "fail"
			check.Message = "Cannot check pods/ephemeralcontainers permission: " + errorClass(err)
			return check
		}
		if allowed {
			check.Status = "ok"
			check.Message = fmt.Sprintf("Cluster kubeconfig identity can update pods/ephemeralcontainers in %q.", fallbackNS)
			return check
		}
		check.Status = "fail"
		check.Message = fmt.Sprintf("Cluster kubeconfig identity lacks pods/ephemeralcontainers update permission in %q (required for ephemeral debug containers).", fallbackNS)
		check.Fix = "Grant get, patch, update on pods/ephemeralcontainers to the kubeconfig credential's Role or ClusterRole on this cluster:"
		check.Snippet = EphemeralContainersRBACSnippet
		return check
	}

	editorGroup, checkNS := r.editorGroupForCheck(e, fallbackNS)
	var edCS kubernetes.Interface
	var err error
	if opt.EditorClientset != nil {
		edCS, err = opt.EditorClientset(editorGroup)
	} else if e.factory != nil {
		edCS, err = e.factory.ClientsetFor(kube.Identity{
			Username: opt.Caller.Username,
			Groups:   []string{editorGroup},
		})
	} else {
		err = errors.New("cluster client unavailable")
	}

	if err == nil {
		allowed, serr := ssarCheck(edCS, checkNS)
		switch {
		case serr == nil && allowed:
			check.Status = "ok"
			check.Message = fmt.Sprintf("Editor role (%s) can update pods/ephemeralcontainers in %q.", editorGroup, checkNS)
			return check
		case serr == nil && !allowed:
			check.Status = "fail"
			check.Message = fmt.Sprintf("Editor role (%s) cannot update pods/ephemeralcontainers in %q (ephemeral debug containers will be refused for editors).", editorGroup, checkNS)
			check.Fix = "Apply the generated RBAC manifest from Admin > Clusters > Edit > Access > RBAC YAML (ClusterRole k9w-edit includes this rule), or add it to the cluster's editor ClusterRole:"
			check.Snippet = EphemeralContainersRBACSnippet
			return check
		case apierrors.IsForbidden(serr):
			check.Status = "fail"
			check.Message = fmt.Sprintf("Cannot impersonate editor group %s on this cluster (403 Forbidden).", editorGroup)
			check.Fix = "Apply the generated RBAC manifest from Admin > Clusters > Edit > Access > RBAC YAML so k9w can impersonate the editor role and grant pods/ephemeralcontainers:"
			check.Snippet = EphemeralContainersRBACSnippet
			return check
		default:
			check.Status = "fail"
			check.Message = "Cannot check editor pods/ephemeralcontainers permission: " + errorClass(serr)
			return check
		}
	}

	// Fallback: if editorGroup is outside the server's group allowlist, try a
	// SubjectAccessReview as the caller so admins still get an answer.
	if callerCS != nil {
		impUser := kube.InstallUser(r.install())
		if e.factory != nil && e.factory.ImpersonatedUser() != "" {
			impUser = e.factory.ImpersonatedUser()
		}
		res, serr := callerCS.AuthorizationV1().SubjectAccessReviews().Create(ctx, &authv1.SubjectAccessReview{
			Spec: authv1.SubjectAccessReviewSpec{
				User:   impUser,
				Groups: []string{editorGroup},
				ResourceAttributes: &authv1.ResourceAttributes{
					Namespace:   checkNS,
					Verb:        "update",
					Group:       "",
					Resource:    "pods",
					Subresource: "ephemeralcontainers",
				},
			},
		}, metav1.CreateOptions{})
		if serr == nil {
			if res.Status.Allowed {
				check.Status = "ok"
				check.Message = fmt.Sprintf("Editor role (%s) can update pods/ephemeralcontainers in %q.", editorGroup, checkNS)
				return check
			}
			check.Status = "fail"
			check.Message = fmt.Sprintf("Editor role (%s) cannot update pods/ephemeralcontainers in %q.", editorGroup, checkNS)
			check.Fix = "Apply the generated RBAC manifest from Admin > Clusters > Edit > Access > RBAC YAML (ClusterRole k9w-edit includes this rule), or add it to the cluster's editor ClusterRole:"
			check.Snippet = EphemeralContainersRBACSnippet
			return check
		}
	}
	check.Status = "warn"
	check.Message = fmt.Sprintf("Could not check editor role (%s): %v", editorGroup, err)
	check.Fix = "Ensure k9w-edit grants pods/ephemeralcontainers (Admin > Clusters > Edit > Access > RBAC YAML)."
	check.Snippet = EphemeralContainersRBACSnippet
	return check
}
