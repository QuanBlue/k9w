package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
	authv1 "k8s.io/api/authorization/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Labels and annotation of the bindings k9w manages for a group.
const (
	labelManagedBy  = "app.kubernetes.io/managed-by"
	labelGroup      = "k9w.io/group"
	annotationGroup = "k9w.io/group"
	managedByValue  = "k9w"
	bindingPrefix   = "k9w-group-"
)

// builtinGroups cannot be deleted.
var builtinGroups = []string{"k9w:viewer", "k9w:editor", auth.AdminGroup}

// groupRoles are the roles a group can get: the ClusterRole of each is
// clusterRoleOf. "edit" is k9w's Secret-free k9w-edit, as in the access-table
// manifest (assess-1 authz-10); "admin" and "cluster-admin" include Secrets.
var groupRoles = []string{"view", "edit", "admin", "cluster-admin"}

// clusterRoleOf is the ClusterRole bound for a role of groupRoles.
func clusterRoleOf(role string) string {
	if role == "edit" {
		return clusters.EditRoleName
	}
	return role
}

// ensureEditRole creates the ClusterRole k9w-edit when it is missing (the
// manifest of the access table makes it too); an existing one is kept.
func ensureEditRole(ctx context.Context, cs kubernetes.Interface) error {
	_, err := cs.RbacV1().ClusterRoles().Get(ctx, clusters.EditRoleName, metav1.GetOptions{})
	if !apierrors.IsNotFound(err) {
		return err
	}
	_, err = cs.RbacV1().ClusterRoles().Create(ctx, clusters.EditRole(), metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

var reGroupName = regexp.MustCompile(`^[a-z0-9]([a-z0-9:._-]{0,62}[a-z0-9])?$`)

func groupsErr(status int, code, msg string) *auth.Error {
	return &auth.Error{Status: status, Code: code, Message: msg}
}

// groupsAPI serves /api/admin/groups. The allowlist is the one the auth
// service and the Kubernetes factory share; it is persisted as the "groups"
// setting, without a restart.
type groupsAPI struct {
	restore *restoreWatch
	svc     *auth.Service
	users   *store.UserStore
	policy  *auth.GroupPolicy
	// store is the settings file; nil: groups cannot be changed.
	store func() *settings.Store
	// rbac returns a client with k9w's own identity.
	rbac func() (kubernetes.Interface, error)
	// asUser returns a client that acts as the given admin (impersonated):
	// k9w creates the bindings with its own credential, so what the admin may
	// bind is asked of the API server in their name (checkBind).
	asUser func(kube.Identity) (kubernetes.Interface, error)
	// resolve turns the admin's account into its identity on the primary
	// cluster (the groups its access table gives); nil: the account's groups.
	resolve func(kube.Identity) (kube.Identity, error)
	// grant and forget keep the access tables of the clusters in step with the
	// allowlist: a group that is created can use the primary cluster (its bindings
	// decide what it may do); a group that is deleted leaves every table. Nil: none.
	grant  func(ctx context.Context, group string) error
	forget func(ctx context.Context, group string) error
	// primaryGroups are the groups k9w impersonates on the primary cluster for
	// a member of a group (its access table: role groups such as k9w:admin or
	// k9w:ns:<ns>:<role>, the group itself for a custom row). Nil: the group
	// itself, as before there were access tables.
	primaryGroups func(group string) []string
	log           *slog.Logger
}

// lock serialises the changes that depend on the allowlist: this API, the
// settings API's allowlist change and the account create/patch calls share it.
func (g *groupsAPI) lock() func() {
	mu := g.svc.GroupsMu()
	mu.Lock()
	return mu.Unlock
}

// logErr records the detail of a Kubernetes error that the admin only gets as
// a class (it can carry object names, addresses and server text).
func (g *groupsAPI) logErr(op string, err error) {
	if g.log != nil {
		g.log.Warn("groups: Kubernetes request failed", "op", op, "err", err)
	}
}

// rbacFailure maps a Kubernetes error to a generic answer and logs the detail.
func (g *groupsAPI) rbacFailure(op string, err error) *auth.Error {
	g.logErr(op, err)
	return groupsErr(http.StatusBadGateway, "rbac_failed", rbacClass(err))
}

// rbacClass names the kind of failure, never its text.
func rbacClass(err error) string {
	switch {
	case apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		return "Kubernetes refused the request: k9w's own account may not manage these RBAC objects (see the server log)"
	case apierrors.IsAlreadyExists(err):
		return "a binding with this name already exists in the cluster (see the server log)"
	case apierrors.IsTimeout(err), apierrors.IsServerTimeout(err), errors.Is(err, context.DeadlineExceeded):
		return "the Kubernetes API did not answer in time (see the server log)"
	}
	return "the Kubernetes API request failed (see the server log)"
}

func (g *groupsAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/groups", g.svc.AdminOnly(false, g.list))
	adm.Handle("POST /api/admin/groups", g.svc.AdminOnly(true, g.create))
	adm.Handle("DELETE /api/admin/groups/{name}", g.svc.AdminOnly(true, g.remove))
	adm.Handle("POST /api/admin/groups/{name}/members", g.svc.AdminOnly(true, g.members))
}

// mountManagedGroups answers the group routes in a cluster, where the allowlist
// comes from the chart values (--groups) and cannot be changed from the
// console: a clear 409 instead of a bare 404. Users still get their groups
// through the accounts API.
func mountManagedGroups(adm *http.ServeMux, svc *auth.Service) {
	managed := func(http.ResponseWriter, *http.Request, auth.Session) error {
		return groupsErr(http.StatusConflict, "groups_managed", "in a cluster the group allowlist comes from the Helm chart values (groups): change it with helm upgrade --set, and create the RBAC bindings with Helm or kubectl")
	}
	adm.Handle("GET /api/admin/groups", svc.AdminOnly(false, managed))
	adm.Handle("POST /api/admin/groups", svc.AdminOnly(true, managed))
	adm.Handle("DELETE /api/admin/groups/{name}", svc.AdminOnly(true, managed))
	adm.Handle("POST /api/admin/groups/{name}/members", svc.AdminOnly(true, managed))
}

type bindingView struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	Namespace string `json:"namespace"`
	Managed   bool   `json:"managed"`
	// Subject is the group the binding names: the group itself, or a role
	// group k9w impersonates for it (k9w:admin, k9w:ns:<ns>:<role>, ...).
	Subject string `json:"subject"`
}

type groupView struct {
	Name    string   `json:"name"`
	Builtin bool     `json:"builtin"`
	Members []string `json:"members"`
	// Impersonates are the groups k9w impersonates on the primary cluster for
	// a member of the group (from that cluster's access table); empty: the
	// table gives the group nothing there.
	Impersonates []string `json:"impersonates"`
	// Bindings are the bindings of those groups and of the group's own name:
	// what a member gets on the primary cluster.
	Bindings  []bindingView `json:"bindings"`
	RBACError string        `json:"rbacError"`
}

// snapshot reads the bindings (one list per kind) and the users once.
type snapshot struct {
	bindings map[string][]bindingView // by group
	rbacErr  string
	members  map[string][]string
	// primary maps a group to the groups k9w impersonates for it on the
	// primary cluster (groupsAPI.primaryGroups); nil: the group itself.
	primary func(group string) []string
}

func (g *groupsAPI) snapshot(ctx context.Context) (*snapshot, error) {
	us, err := g.users.List(ctx)
	if err != nil {
		return nil, groupsErr(http.StatusServiceUnavailable, "unavailable", "cannot read the users")
	}
	sn := &snapshot{bindings: map[string][]bindingView{}, members: map[string][]string{}, primary: g.primaryGroups}
	for _, u := range us {
		for _, gr := range u.Groups {
			sn.members[gr] = append(sn.members[gr], u.Username)
		}
	}
	for _, m := range sn.members {
		sort.Strings(m)
	}
	cs, err := g.rbac()
	if err == nil {
		err = g.collect(ctx, cs, sn)
	}
	if err != nil {
		g.logErr("list bindings", err)
		sn.bindings = map[string][]bindingView{}
		sn.rbacErr = rbacClass(err)
	}
	return sn, nil
}

func (g *groupsAPI) collect(ctx context.Context, cs kubernetes.Interface, sn *snapshot) error {
	crbs, err := cs.RbacV1().ClusterRoleBindings().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing ClusterRoleBindings: %w", err)
	}
	rbs, err := cs.RbacV1().RoleBindings(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing RoleBindings: %w", err)
	}
	add := func(kind, name, ns string, labels map[string]string, ref rbacv1.RoleRef, subs []rbacv1.Subject) {
		for _, s := range subs {
			if s.Kind != rbacv1.GroupKind {
				continue
			}
			sn.bindings[s.Name] = append(sn.bindings[s.Name], bindingView{
				Kind: kind, Name: name, Role: ref.Name, Namespace: ns, Managed: labels[labelManagedBy] == managedByValue, Subject: s.Name,
			})
		}
	}
	for _, b := range crbs.Items {
		add("ClusterRoleBinding", b.Name, "", b.Labels, b.RoleRef, b.Subjects)
	}
	for _, b := range rbs.Items {
		add("RoleBinding", b.Name, b.Namespace, b.Labels, b.RoleRef, b.Subjects)
	}
	for _, bs := range sn.bindings {
		sort.Slice(bs, func(i, j int) bool {
			a, b := bs[i], bs[j]
			if a.Kind != b.Kind {
				return a.Kind < b.Kind
			}
			if a.Namespace != b.Namespace {
				return a.Namespace < b.Namespace
			}
			return a.Name < b.Name
		})
	}
	return nil
}

// view is what a group gives on the primary cluster. k9w never impersonates a
// group's own name there (a custom row of the access table aside): it
// impersonates the role groups the table maps the group to, so the bindings
// shown are theirs (k9w:super-admin without a row of its own is admin on all
// namespaces, k9w:admin, which the Helm chart binds to cluster-admin), with any
// binding that names the group itself.
func (sn *snapshot) view(name string) groupView {
	v := groupView{Name: name, Builtin: slices.Contains(builtinGroups, name), RBACError: sn.rbacErr,
		Members: sn.members[name], Impersonates: []string{name}}
	if sn.primary != nil {
		v.Impersonates = slices.Clone(sn.primary(name))
	}
	if v.Members == nil {
		v.Members = []string{}
	}
	v.Bindings = []bindingView{}
	seen := map[string]bool{}
	for _, gr := range append(slices.Clone(v.Impersonates), name) {
		if seen[gr] {
			continue
		}
		seen[gr] = true
		v.Bindings = append(v.Bindings, sn.bindings[gr]...)
	}
	sort.SliceStable(v.Bindings, func(i, j int) bool {
		a, b := v.Bindings[i], v.Bindings[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Subject < b.Subject
	})
	if v.Impersonates == nil {
		v.Impersonates = []string{}
	}
	return v
}

func (g *groupsAPI) list(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	sn, err := g.snapshot(r.Context())
	if err != nil {
		return err
	}
	names := g.policy.Allowed()
	out := make([]groupView, 0, len(names))
	for _, n := range names {
		out = append(out, sn.view(n))
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{"groups": out})
	return nil
}

func (g *groupsAPI) entry(ctx context.Context, name string) (groupView, error) {
	sn, err := g.snapshot(ctx)
	if err != nil {
		return groupView{}, err
	}
	return sn.view(name), nil
}

type createGroupRequest struct {
	Name       string   `json:"name"`
	Role       string   `json:"role"`
	Namespaces []string `json:"namespaces"`
}

func decodeBody(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.More() {
		return groupsErr(http.StatusBadRequest, "bad_request", "the request body is not valid JSON of the expected shape")
	}
	return nil
}

func (g *groupsAPI) writable(ctx context.Context) (*settings.Store, error) {
	if g.store != nil {
		if st := g.store(); st != nil {
			// Check before changing bindings, then again when saving the allowlist.
			return st, g.restore.allowSettingsWrite(ctx)
		}
	}
	return nil, groupsErr(http.StatusNotImplemented, "settings_unavailable", "groups cannot be changed here (server started with --ignore-settings, or without the supervisor): the allowlist could not be saved")
}

// sanitize maps a group name to what is valid in an object name.
func sanitize(group string) string {
	return strings.Map(func(c rune) rune {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '-' {
			return c
		}
		return '-'
	}, group)
}

func bindingName(group string) string { return bindingPrefix + sanitize(group) }

func labelValue(group string) string {
	v := sanitize(group)
	if len(v) > 63 {
		v = v[:63]
	}
	return strings.TrimRight(v, "-.")
}

func (g *groupsAPI) create(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	var req createGroupRequest
	if err := decodeBody(r, &req); err != nil {
		return err
	}
	err := g.doCreate(r, sess, &req)
	var resp groupView
	if err == nil {
		resp, err = g.entry(r.Context(), req.Name)
	}
	g.svc.RecordGroup(r, sess, audit.GroupCreate, req.Name, err)
	if err != nil {
		return err
	}
	writeSettingsJSON(w, http.StatusCreated, resp)
	return nil
}

// checkBind refuses a binding the acting admin could not make themselves.
// k9w creates the bindings with its own credential, which may be far broader
// than the admin's (up to cluster-admin), so Kubernetes' own escalation check
// is not applied to the admin. It is asked for explicitly: a
// SelfSubjectAccessReview as the impersonated admin for the "bind" verb on the
// ClusterRole (in each namespace of a RoleBinding, as the API server checks
// it). An admin who holds the "bind" permission, or "*" (cluster-admin),
// passes; one who only holds the rules of the role does not, and uses kubectl.
func (g *groupsAPI) checkBind(ctx context.Context, sess auth.Session, role string, nss []string) error {
	if g.asUser == nil {
		return groupsErr(http.StatusNotImplemented, "bind_unchecked", "cannot check the RBAC permissions of your account here")
	}
	id := kube.Identity{Username: sess.Username, Groups: slices.Clone(sess.Groups)}
	if g.resolve != nil {
		var err error
		if id, err = g.resolve(id); err != nil {
			return groupsErr(http.StatusForbidden, "bind_forbidden", "your account has no access to this cluster in its access table, so it cannot bind roles here")
		}
	}
	cs, err := g.asUser(id)
	if err != nil {
		return g.rbacFailure("impersonate admin", err)
	}
	targets := nss
	if len(targets) == 0 {
		targets = []string{""}
	}
	for _, ns := range targets {
		rv, err := cs.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authv1.SelfSubjectAccessReview{
			Spec: authv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authv1.ResourceAttributes{
				Namespace: ns, Verb: "bind", Group: rbacv1.GroupName, Resource: "clusterroles", Name: role,
			}},
		}, metav1.CreateOptions{})
		if err != nil {
			return g.rbacFailure("access review", err)
		}
		if !rv.Status.Allowed {
			where := "cluster-wide"
			if ns != "" {
				where = "in namespace " + ns
			}
			return groupsErr(http.StatusForbidden, "bind_forbidden", fmt.Sprintf("Kubernetes RBAC does not let your account bind the ClusterRole %s %s: you cannot give a group more than you may grant (it needs the \"bind\" verb on that role)", role, where))
		}
	}
	return nil
}

// A new group gets a custom row on the primary cluster, and deleting a group
// takes its rows away: only a k9w:super-admin may do either to a row that grants
// cluster-admin rights.
var (
	errGroupCreateAdmin = &auth.Error{Status: http.StatusForbidden, Code: auth.ErrClusterAdminRequired.Code,
		Message: "only members of " + auth.AdminGroup + " can create a group: it gets a custom access row, which can grant cluster-admin rights"}
	errGroupDeleteAdmin = &auth.Error{Status: http.StatusForbidden, Code: auth.ErrClusterAdminRequired.Code,
		Message: "only members of " + auth.AdminGroup + " can delete this group: an access row gives it cluster-admin rights"}
)

func (g *groupsAPI) doCreate(r *http.Request, sess auth.Session, req *createGroupRequest) error {
	if !auth.IsSuperAdmin(sess) {
		return errGroupCreateAdmin
	}
	if !reGroupName.MatchString(req.Name) {
		return groupsErr(http.StatusBadRequest, "invalid_group", "a group name is lowercase letters, digits and : . _ -, starts and ends with a letter or digit, and has at most 64 characters")
	}
	if _, err := auth.NewGroupPolicy([]string{req.Name}); err != nil {
		return groupsErr(http.StatusBadRequest, "invalid_group", err.Error())
	}
	if !slices.Contains(groupRoles, req.Role) {
		return groupsErr(http.StatusBadRequest, "invalid_role", "the role must be one of "+strings.Join(groupRoles, ", "))
	}
	nss := slices.Clone(req.Namespaces)
	slices.Sort(nss)
	nss = slices.Compact(nss)
	for _, ns := range nss {
		if ns == "" || !kube.ValidNamespace(ns) {
			return groupsErr(http.StatusBadRequest, "invalid_namespace", fmt.Sprintf("%q is not a valid namespace name", ns))
		}
	}
	st, err := g.writable(r.Context())
	if err != nil {
		return err
	}

	defer g.lock()()
	cur := g.policy.Allowed()
	if slices.Contains(cur, req.Name) {
		return groupsErr(http.StatusConflict, "group_exists", "this group already exists")
	}
	role := clusterRoleOf(req.Role)
	if err := g.checkBind(r.Context(), sess, role, nss); err != nil {
		return err
	}
	cs, err := g.rbac()
	if err != nil {
		return g.rbacFailure("own client", err)
	}
	if role == clusters.EditRoleName {
		if err := ensureEditRole(r.Context(), cs); err != nil {
			return g.rbacFailure("create k9w-edit", err)
		}
	}
	undo, err := createBindings(r.Context(), cs, req.Name, role, nss)
	if err != nil {
		undo()
		var ae *auth.Error
		if errors.As(err, &ae) {
			return ae
		}
		return g.rbacFailure("create bindings", err)
	}
	next := append(slices.Clone(cur), req.Name)
	slices.Sort(next)
	if err := g.persistGroups(r.Context(), st, next); err != nil {
		undo()
		return groupsErr(http.StatusInternalServerError, "settings_unwritable", "cannot write the settings file")
	}
	_ = g.policy.Set(next)
	if g.grant != nil {
		if err := g.grant(r.Context(), req.Name); err != nil {
			g.log.Warn("groups: cannot give the new group access to the primary cluster", "group", req.Name, "err", err.Error())
		}
	}
	return nil
}

func objectMeta(name, group string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:        name,
		Labels:      map[string]string{labelManagedBy: managedByValue, labelGroup: labelValue(group)},
		Annotations: map[string]string{annotationGroup: group},
	}
}

// createBindings creates the ClusterRoleBinding, or one RoleBinding per
// namespace, and returns a function that deletes what was created (with a
// fresh context, so a cancelled request still cleans up).
func createBindings(ctx context.Context, cs kubernetes.Interface, group, role string, nss []string) (func(), error) {
	ref := rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role}
	subs := []rbacv1.Subject{{Kind: rbacv1.GroupKind, APIGroup: rbacv1.GroupName, Name: group}}
	name := bindingName(group)
	var undos []func()
	undo := func() {
		for i := len(undos) - 1; i >= 0; i-- {
			undos[i]()
		}
	}
	bg := context.WithoutCancel(ctx)
	if len(nss) == 0 {
		_, err := cs.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: objectMeta(name, group), RoleRef: ref, Subjects: subs}, metav1.CreateOptions{})
		if err != nil {
			return undo, fmt.Errorf("creating ClusterRoleBinding %s: %w", name, err)
		}
		undos = append(undos, func() { _ = cs.RbacV1().ClusterRoleBindings().Delete(bg, name, metav1.DeleteOptions{}) })
		return undo, nil
	}
	for _, ns := range nss {
		om := objectMeta(name, group)
		om.Namespace = ns
		_, err := cs.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: om, RoleRef: ref, Subjects: subs}, metav1.CreateOptions{})
		if apierrors.IsNotFound(err) {
			return undo, groupsErr(http.StatusBadRequest, "namespace_not_found", fmt.Sprintf("namespace %q does not exist", ns))
		}
		if err != nil {
			return undo, fmt.Errorf("creating RoleBinding %s/%s: %w", ns, name, err)
		}
		undos = append(undos, func() { _ = cs.RbacV1().RoleBindings(ns).Delete(bg, name, metav1.DeleteOptions{}) })
	}
	return undo, nil
}

// persistGroups saves the allowlist as the "groups" setting (a web value) and
// in the previous values of a pending change, so that a rollback keeps it.
// It does not ask the supervisor to restart.
func (g *groupsAPI) persistGroups(ctx context.Context, st *settings.Store, groups []string) error {
	v := strings.Join(groups, ",")
	_, err := st.Update(func(f *settings.File) error {
		if err := g.restore.allowSettingsWrite(ctx); err != nil {
			return err
		}
		f.Values["groups"] = v
		if f.Pending != nil {
			f.Pending.Previous["groups"] = v
		}
		return nil
	})
	return err
}

func (g *groupsAPI) remove(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	name := r.PathValue("name")
	err := g.doRemove(r, sess, name)
	g.svc.RecordGroup(r, sess, audit.GroupDelete, name, err)
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (g *groupsAPI) doRemove(r *http.Request, sess auth.Session, name string) error {
	if slices.Contains(builtinGroups, name) {
		return groupsErr(http.StatusConflict, "group_builtin", "built-in groups cannot be deleted")
	}
	st, err := g.writable(r.Context())
	if err != nil {
		return err
	}
	defer g.lock()()
	cur := g.policy.Allowed()
	if !slices.Contains(cur, name) {
		return groupsErr(http.StatusNotFound, "group_not_found", "no such group")
	}
	if !auth.IsSuperAdmin(sess) {
		return errGroupDeleteAdmin
	}
	sn, err := g.snapshot(r.Context())
	if err != nil {
		return err
	}
	if m := sn.members[name]; len(m) > 0 {
		return groupsErr(http.StatusConflict, "group_in_use", fmt.Sprintf("group %s still has members: %s", name, strings.Join(m, ", ")))
	}
	cs, err := g.rbac()
	if err != nil {
		return g.rbacFailure("own client", err)
	}
	if err := deleteManaged(r.Context(), cs, name); err != nil {
		return g.rbacFailure("delete bindings", err)
	}
	next := slices.DeleteFunc(slices.Clone(cur), func(x string) bool { return x == name })
	if err := g.persistGroups(r.Context(), st, next); err != nil {
		return groupsErr(http.StatusInternalServerError, "settings_unwritable", "cannot write the settings file")
	}
	if err := g.policy.Set(next); err != nil {
		return groupsErr(http.StatusInternalServerError, "invalid_group", err.Error())
	}
	if g.forget != nil {
		if err := g.forget(r.Context(), name); err != nil {
			g.log.Warn("groups: cannot remove the deleted group from the access tables", "group", name, "err", err.Error())
		}
	}
	return nil
}

// deleteManaged deletes the bindings k9w created for group: those with the
// managed-by and group labels, and the group annotation (the label alone is
// shared by names that sanitize alike).
func deleteManaged(ctx context.Context, cs kubernetes.Interface, group string) error {
	opts := metav1.ListOptions{LabelSelector: labelManagedBy + "=" + managedByValue + "," + labelGroup + "=" + labelValue(group)}
	crbs, err := cs.RbacV1().ClusterRoleBindings().List(ctx, opts)
	if err != nil {
		return fmt.Errorf("listing ClusterRoleBindings: %w", err)
	}
	rbs, err := cs.RbacV1().RoleBindings(metav1.NamespaceAll).List(ctx, opts)
	if err != nil {
		return fmt.Errorf("listing RoleBindings: %w", err)
	}
	var errs []error
	for _, b := range crbs.Items {
		if b.Annotations[annotationGroup] != group {
			continue
		}
		if err := cs.RbacV1().ClusterRoleBindings().Delete(ctx, b.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("deleting ClusterRoleBinding %s: %w", b.Name, err))
		}
	}
	for _, b := range rbs.Items {
		if b.Annotations[annotationGroup] != group {
			continue
		}
		if err := cs.RbacV1().RoleBindings(b.Namespace).Delete(ctx, b.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("deleting RoleBinding %s/%s: %w", b.Namespace, b.Name, err))
		}
	}
	return errors.Join(errs...)
}

type membersRequest struct {
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
}

func (g *groupsAPI) members(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	name := r.PathValue("name")
	var req membersRequest
	if err := decodeBody(r, &req); err != nil {
		return err
	}
	unlock := g.lock()
	promoted, err := g.svc.SetGroupMembers(r, sess, name, req.Add, req.Remove)
	unlock()
	if err != nil {
		return err
	}
	v, err := g.entry(r.Context(), name)
	if err != nil {
		return err
	}
	out := map[string]any{"group": v}
	if len(promoted) > 0 {
		out["promoted"] = promoted
	}
	writeSettingsJSON(w, http.StatusOK, out)
	return nil
}
