package clusters

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	authv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Shared-identity mode (owner decisions of 2026-12-05). A joined cluster whose
// credential may impersonate what k9w sends is served as before: each account
// is impersonated and the cluster's RBAC enforces the access table. A credential
// that may not impersonate (a view-only kubeconfig, say) puts the cluster in
// shared-identity mode: every account granted on it calls the API server with
// the credential's own identity, and k9w alone tells the accounts apart
// (kube/shared.go enforces the k9w roles in the transport). The cluster's own
// audit log then names only the credential; k9w's audit log names the account.
//
// The ceiling is what the credential can back: per namespace the highest role
// (viewer, editor, admin) whose needed rights (kube.NeededRules) the credential
// has there, and on the whole cluster the highest role of a row on all
// namespaces. It is read with SelfSubjectRulesReviews as the credential, on add,
// test and edit of the cluster, every 5 minutes with the monitor, and at once
// when the cluster refuses a write k9w let through. In shared-identity mode:
//
//   - a new access row above the ceiling is refused (CeilingError);
//   - an existing row above it (the credential lost rights) is kept and marked,
//     and what it gives is capped: the effective role is the lower of the row's
//     and the ceiling (capTable);
//   - the namespaces are those the credential may list, or the context's
//     namespace when it may not; a namespace it cannot read is hidden;
//   - a ceiling that is not known gives nobody anything (fail closed).

// Modes of a cluster.
const (
	ModeImpersonation = "impersonation"
	ModeShared        = "shared"
)

// CeilingInterval is how often the monitor reads the ceiling again.
var CeilingInterval = 5 * time.Minute

// maxCeilingNamespaces bounds the namespaces whose ceiling is read; past it the
// others count with the ceiling of the whole cluster.
const maxCeilingNamespaces = 1000

// SharedAuditNote is what the cluster list, the test and the cluster's info say
// about a shared-identity cluster.
const SharedAuditNote = "shared identity: every k9w user calls this cluster as the kubeconfig's own identity, so the cluster's Kubernetes audit log shows only the kubeconfig's name; per-user attribution is k9w's audit log. k9w enforces each user's role itself."

// NamespaceCeiling is the ceiling in one namespace.
type NamespaceCeiling struct {
	Name string `json:"name"`
	// Max is the highest role k9w may give there: viewer, editor or admin.
	Max string `json:"max"`
	// Reason says why the next role up cannot be given ("" at admin).
	Reason string `json:"reason,omitempty"`
}

// Ceiling is what the credential of a shared-identity cluster can back.
type Ceiling struct {
	// Known: the last reading succeeded. A ceiling that is not known gives nothing.
	Known     bool       `json:"known"`
	CheckedAt *time.Time `json:"checkedAt,omitempty"`
	// Error says why the last reading failed.
	Error string `json:"error,omitempty"`
	// Identity is the credential's user name as the cluster sees it (when it
	// may read it): what the cluster's audit log shows for every k9w user.
	Identity string `json:"identity,omitempty"`
	// Wide is the highest role of a row on all namespaces: none, viewer, editor,
	// cluster-admin or admin; WideReason why the next one up cannot be given.
	Wide       string `json:"wide"`
	WideReason string `json:"wideReason,omitempty"`
	// Listed: the namespaces were listed. Otherwise the credential may not list
	// them and Namespaces has the kubeconfig context's namespace only.
	Listed bool `json:"listed"`
	// Namespaces are the namespaces the credential can read, with their ceiling.
	Namespaces []NamespaceCeiling `json:"namespaces"`
	// Hidden counts the namespaces the credential cannot read: they are hidden.
	Hidden int `json:"hidden"`

	wide kube.Level
	ns   map[string]kube.Level
}

// sharedState is the mode of a cluster and, in shared-identity mode, its ceiling.
// It is replaced as a whole. A cluster whose mode is not known yet (nil) is not
// served: Resolve answers ErrChecking (503) until the first reading, read for
// every cluster before the server listens (ReadModes) and then by the monitor.
type sharedState struct {
	mode    string
	ceiling *Ceiling
}

func (st *sharedState) shared() bool { return st != nil && st.mode == ModeShared }

// wideLevelName names a level of the whole cluster as the access table names roles.
func wideLevelName(l kube.Level) string {
	switch l {
	case kube.LevelFull:
		return RoleAdmin
	case kube.LevelClusterAdmin:
		return RoleClusterAdmin
	case kube.LevelEditor:
		return RoleEditor
	case kube.LevelViewer:
		return RoleViewer
	}
	return "none"
}

// nsLevel is the ceiling in namespace ns: its own, or the whole cluster's for a
// namespace that was not read (not listed, or made since), capped at admin.
func (c *Ceiling) nsLevel(ns string) kube.Level {
	if c == nil || !c.Known {
		return kube.LevelNone
	}
	if l, ok := c.ns[ns]; ok {
		return l
	}
	return min(c.wide, kube.LevelAdmin)
}

func (c *Ceiling) nsReason(ns string) string {
	for _, n := range c.Namespaces {
		if n.Name == ns {
			return n.Reason
		}
	}
	return c.WideReason
}

// roleLevel is the level a role of a row needs: on all namespaces (wide) or in one.
func roleLevel(role string, wide bool) kube.Level {
	switch role {
	case RoleViewer:
		return kube.LevelViewer
	case RoleEditor:
		return kube.LevelEditor
	case RoleAdmin:
		if wide {
			return kube.LevelFull
		}
		return kube.LevelAdmin
	case RoleClusterAdmin:
		return kube.LevelClusterAdmin
	}
	return kube.LevelNone
}

// levelRole is the role of a namespace row at level l ("" for none).
func levelRole(l kube.Level) string {
	switch min(l, kube.LevelAdmin) {
	case kube.LevelViewer:
		return RoleViewer
	case kube.LevelEditor:
		return RoleEditor
	case kube.LevelAdmin:
		return RoleAdmin
	}
	return ""
}

func canOnly(l kube.Level) string {
	switch l {
	case kube.LevelNone:
		return "cannot read"
	case kube.LevelViewer:
		return "can only read"
	case kube.LevelEditor:
		return "can read and edit, not administer"
	case kube.LevelAdmin, kube.LevelClusterAdmin:
		return "can administer namespaces, not everything"
	}
	return "can do everything"
}

// rowExcess says why a row gives more than the ceiling allows ("" when it does
// not): "the kubeconfig can only read in team-a". A row without namespaces
// ("none") gives nothing and never exceeds; a custom row always does (its
// rights live in bindings a shared identity does not have).
func rowExcess(e AccessEntry, c *Ceiling) string {
	switch {
	case e.None:
		return ""
	case c == nil || !c.Known:
		return "the kubeconfig's rights are not known yet"
	case e.Role == RoleCustom:
		return "the custom role needs impersonation; with a shared identity it gives nothing"
	case len(e.Namespaces) == 0 || e.Role == RoleClusterAdmin:
		if need := roleLevel(e.Role, true); c.wide < need {
			why := "the kubeconfig " + canOnly(c.wide) + " on the whole cluster"
			if c.wide == kube.LevelNone {
				why = "the kubeconfig has no right on all namespaces"
			}
			return why + wideDetail(c.WideReason)
		}
		return ""
	}
	var parts []string
	for _, ns := range e.Namespaces {
		if l := c.nsLevel(ns); l < roleLevel(e.Role, false) {
			parts = append(parts, "the kubeconfig "+canOnly(l)+" in "+ns+wideDetail(c.nsReason(ns)))
		}
	}
	return strings.Join(parts, "; ")
}

func wideDetail(reason string) string {
	if reason == "" {
		return ""
	}
	return " (missing " + reason + ")"
}

// capTable is the table as a shared-identity cluster applies it: each row capped
// at the ceiling (the lower of the row's role and the ceiling, per namespace),
// custom rows dropped. A row on all namespaces above the ceiling of the whole
// cluster becomes its capped role on all namespaces and, per namespace the
// credential reads, the namespace role it can still back there (never in
// excluded namespaces for a cluster-admin row). An unknown ceiling gives an
// empty table: nobody has access.
func capTable(table []AccessEntry, c *Ceiling, excluded func(string) bool) (out []AccessEntry) {
	// Without a k9w:super-admin row, Compute would add the implicit one (admin on
	// all namespaces): a row that gives nothing stands in for a capped-away one.
	noAdmin := AccessEntry{Subject: SubjectGroup, Name: AdminGroup, Role: RoleViewer, Namespaces: []string{}, None: true}
	if c == nil || !c.Known {
		return []AccessEntry{noAdmin}
	}
	out = []AccessEntry{}
	defer func() {
		if !slices.ContainsFunc(out, isAdminRow) {
			out = append(out, noAdmin)
		}
		// A user's row that gives nothing here still sets the rows of its groups
		// aside (rowsFor): keep it as one that gives nothing.
		for _, e := range table {
			if e.Subject == SubjectUser && !slices.ContainsFunc(out, func(o AccessEntry) bool { return o.Subject == SubjectUser && o.Name == e.Name }) {
				out = append(out, AccessEntry{Subject: SubjectUser, Name: e.Name, Role: RoleViewer, Namespaces: []string{}, None: true})
			}
		}
	}()
	for _, e := range Effective(table) {
		if e.None {
			continue
		}
		if e.Role == RoleCustom {
			continue
		}
		wide := len(e.Namespaces) == 0 || e.Role == RoleClusterAdmin
		if !wide {
			for _, ns := range e.Namespaces {
				if r := levelRole(min(c.nsLevel(ns), roleLevel(e.Role, false))); r != "" {
					out = append(out, AccessEntry{Subject: e.Subject, Name: e.Name, Role: r, Namespaces: []string{ns}})
				}
			}
			continue
		}
		need := roleLevel(e.Role, true)
		if c.wide >= need {
			out = append(out, e)
			continue
		}
		// What stays on all namespaces: viewer or editor at most (cluster-admin and
		// admin on all namespaces are more than a namespace role).
		w := min(c.wide, need, kube.LevelEditor)
		if r := levelRole(w); r != "" {
			out = append(out, AccessEntry{Subject: e.Subject, Name: e.Name, Role: r, Namespaces: []string{}})
		}
		perNS := min(need, kube.LevelAdmin)
		for _, n := range c.Namespaces {
			if e.Role == RoleClusterAdmin && excluded != nil && excluded(n.Name) {
				continue
			}
			l := min(c.ns[n.Name], perNS)
			if l > w {
				out = append(out, AccessEntry{Subject: e.Subject, Name: e.Name, Role: levelRole(l), Namespaces: []string{n.Name}})
			}
		}
	}
	return out
}

// CeilingError refuses a new access row above the ceiling of a shared-identity
// cluster (or any new row while the ceiling is not known).
type CeilingError struct {
	Row    int // 1-based, in the table as sent
	Entry  AccessEntry
	Reason string
}

func (e *CeilingError) Error() string {
	who := e.Entry.Subject + " " + e.Entry.Name
	return fmt.Sprintf("access: entry %d (%s, %s in %s): above what the kubeconfig can back: %s", e.Row, who, e.Entry.Role, nsList(e.Entry.Namespaces), e.Reason)
}

func nsList(ns []string) string {
	if len(ns) == 0 {
		return "all namespaces"
	}
	return strings.Join(ns, ", ")
}

// ErrCeiling is wrapped by every CeilingError.
var ErrCeiling = errors.New("access row above the kubeconfig's rights")

func (e *CeilingError) Unwrap() error { return ErrCeiling }

// checkCeiling refuses a row of next that is not in old (rows that were there
// stay, marked, even when the ceiling dropped under them) and gives more than the
// ceiling of a shared-identity cluster. Nothing is checked in impersonation mode.
func checkCeiling(st *sharedState, old, next []AccessEntry) error {
	if !st.shared() {
		return nil
	}
	for i, e := range next {
		if slices.ContainsFunc(old, func(o AccessEntry) bool { return entryEqual(o, e) }) {
			continue
		}
		if isAdminRow(e) && entryEqual(e, adminEntry()) {
			continue // the implicit row, sent as it is
		}
		if why := rowExcess(e, st.ceiling); why != "" {
			return &CeilingError{Row: i + 1, Entry: e, Reason: why}
		}
	}
	return nil
}

// readCeiling asks the cluster, as the credential, whether it may impersonate
// and, when it may not, what it can back. An error means the answer is not
// known.
func readCeiling(ctx context.Context, cs kubernetes.Interface, installUser, contextNS string) (*sharedState, error) {
	can, err := mayImpersonate(ctx, cs, installUser)
	if err != nil {
		return nil, err
	}
	if can {
		return &sharedState{mode: ModeImpersonation}, nil
	}
	c, err := computeCeiling(ctx, cs, contextNS)
	if err != nil {
		return nil, err
	}
	return &sharedState{mode: ModeShared, ceiling: c}, nil
}

// mayImpersonate is checkImpersonation's question without the warnings: may the
// credential impersonate the install user, the k9w.io/user extra and a k9w group?
func mayImpersonate(ctx context.Context, cs kubernetes.Interface, installUser string) (bool, error) {
	for _, a := range []authv1.ResourceAttributes{
		{Verb: "impersonate", Resource: "users", Name: installUser},
		{Verb: "impersonate", Group: "authentication.k8s.io", Resource: "userextras", Subresource: kube.UserExtraKey},
	} {
		ok, err := allowed(ctx, cs, a)
		if err != nil || !ok {
			return false, err
		}
	}
	for _, g := range append([]string{""}, kube.RoleGroups...) {
		ok, err := allowed(ctx, cs, authv1.ResourceAttributes{Verb: "impersonate", Resource: "groups", Name: g})
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

func rulesIn(ctx context.Context, cs kubernetes.Interface, ns string) ([]kube.ResourceRule, error) {
	r, err := cs.AuthorizationV1().SelfSubjectRulesReviews().Create(ctx, &authv1.SelfSubjectRulesReview{Spec: authv1.SelfSubjectRulesReviewSpec{Namespace: ns}}, metav1.CreateOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]kube.ResourceRule, 0, len(r.Status.ResourceRules))
	for _, x := range r.Status.ResourceRules {
		out = append(out, kube.ResourceRule{Verbs: x.Verbs, APIGroups: x.APIGroups, Resources: x.Resources, ResourceNames: x.ResourceNames})
	}
	return out, nil
}

// computeCeiling reads the ceiling of a credential that may not impersonate.
func computeCeiling(ctx context.Context, cs kubernetes.Interface, contextNS string) (*Ceiling, error) {
	now := time.Now()
	c := &Ceiling{CheckedAt: &now, ns: map[string]kube.Level{}, Namespaces: []NamespaceCeiling{}}
	if r, err := cs.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authnv1.SelfSubjectReview{}, metav1.CreateOptions{}); err == nil {
		c.Identity = r.Status.UserInfo.Username
	}
	// Rules bound on the whole cluster: those of a namespace that does not exist.
	var b [6]byte
	_, _ = rand.Read(b[:])
	wide, err := rulesIn(ctx, cs, "k9w-ceiling-probe-"+hex.EncodeToString(b[:]))
	if err != nil {
		return nil, fmt.Errorf("cannot read the kubeconfig's rights: %s", errorClass(err))
	}
	var missing []string
	c.wide, missing = kube.WideLevel(wide)
	c.Wide = wideLevelName(c.wide)
	c.WideReason = strings.Join(missing, ", ")

	var names []string
	listOK, err := allowed(ctx, cs, authv1.ResourceAttributes{Verb: "list", Resource: "namespaces"})
	if err != nil {
		return nil, fmt.Errorf("cannot read the kubeconfig's rights: %s", errorClass(err))
	}
	if listOK {
		cont := ""
		for {
			l, err := cs.CoreV1().Namespaces().List(ctx, metav1.ListOptions{Limit: 500, Continue: cont})
			if err != nil {
				return nil, fmt.Errorf("cannot list the namespaces: %s", errorClass(err))
			}
			for _, n := range l.Items {
				names = append(names, n.Name)
			}
			if cont = l.Continue; cont == "" || len(names) >= maxCeilingNamespaces {
				break
			}
		}
		c.Listed = true
	} else {
		ns := contextNS
		if ns == "" {
			// A ServiceAccount's token names its namespace.
			if parts := strings.Split(c.Identity, ":"); len(parts) == 4 && parts[0] == "system" && parts[1] == "serviceaccount" && kube.ValidNamespace(parts[2]) {
				ns = parts[2]
			}
		}
		if ns == "" {
			ns = "default"
		}
		names = []string{ns}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) > maxCeilingNamespaces {
		names = names[:maxCeilingNamespaces]
	}

	type res struct {
		l      kube.Level
		reason string
		err    error
	}
	results := make([]res, len(names))
	if c.wide >= kube.LevelClusterAdmin {
		for i := range names {
			results[i] = res{l: kube.LevelAdmin}
		}
	} else {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for i, n := range names {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				rules, err := rulesIn(ctx, cs, n)
				if err != nil {
					results[i] = res{err: err}
					return
				}
				l, m := kube.NamespaceLevel(rules)
				results[i] = res{l: l, reason: strings.Join(m, ", ")}
			}()
		}
		wg.Wait()
	}
	for i, n := range names {
		r := results[i]
		if r.err != nil {
			return nil, fmt.Errorf("cannot read the kubeconfig's rights in %s: %s", n, errorClass(r.err))
		}
		c.ns[n] = r.l
		if r.l == kube.LevelNone {
			c.Hidden++
			continue
		}
		c.Namespaces = append(c.Namespaces, NamespaceCeiling{Name: n, Max: levelRole(r.l), Reason: r.reason})
	}
	c.Known = true
	return c, nil
}

// Visible reports whether the credential can read namespace ns: a namespace it
// cannot read is hidden from everyone on a shared-identity cluster.
func (c *Ceiling) Visible(ns string) bool { return c.nsLevel(ns) >= kube.LevelViewer }
