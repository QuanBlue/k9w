package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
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
var builtinGroups = []string{"k9w:viewer", "k9w:editor", "k9w:admin"}

// groupRoles are the default ClusterRoles a group can get.
var groupRoles = []string{"view", "edit", "admin", "cluster-admin"}

var reGroupName = regexp.MustCompile(`^[a-z0-9]([a-z0-9:._-]{0,62}[a-z0-9])?$`)

func groupsErr(status int, code, msg string) *auth.Error {
	return &auth.Error{Status: status, Code: code, Message: msg}
}

// groupsAPI serves /api/admin/groups. The allowlist is the one the auth
// service and the Kubernetes factory share; it is persisted as the "groups"
// setting, without a restart.
type groupsAPI struct {
	svc    *auth.Service
	users  *store.UserStore
	policy *auth.GroupPolicy
	// store is the settings file; nil: groups cannot be changed.
	store func() *settings.Store
	// rbac returns a client with k9w's own identity.
	rbac func() (kubernetes.Interface, error)

	mu sync.Mutex // one change at a time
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
}

type groupView struct {
	Name      string        `json:"name"`
	Builtin   bool          `json:"builtin"`
	Members   []string      `json:"members"`
	Bindings  []bindingView `json:"bindings"`
	RBACError string        `json:"rbacError"`
}

// snapshot reads the bindings (one list per kind) and the users once.
type snapshot struct {
	bindings map[string][]bindingView // by group
	rbacErr  string
	members  map[string][]string
}

func (g *groupsAPI) snapshot(ctx context.Context) (*snapshot, error) {
	us, err := g.users.List(ctx)
	if err != nil {
		return nil, groupsErr(http.StatusServiceUnavailable, "unavailable", "cannot read the users")
	}
	sn := &snapshot{bindings: map[string][]bindingView{}, members: map[string][]string{}}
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
		sn.bindings = map[string][]bindingView{}
		sn.rbacErr = err.Error()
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
				Kind: kind, Name: name, Role: ref.Name, Namespace: ns, Managed: labels[labelManagedBy] == managedByValue,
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

func (sn *snapshot) view(name string) groupView {
	v := groupView{Name: name, Builtin: slices.Contains(builtinGroups, name), RBACError: sn.rbacErr,
		Members: sn.members[name], Bindings: sn.bindings[name]}
	if v.Members == nil {
		v.Members = []string{}
	}
	if v.Bindings == nil {
		v.Bindings = []bindingView{}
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

func (g *groupsAPI) writable() (*settings.Store, error) {
	if g.store != nil {
		if st := g.store(); st != nil {
			return st, nil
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
	err := g.doCreate(r, &req)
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

func (g *groupsAPI) doCreate(r *http.Request, req *createGroupRequest) error {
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
	st, err := g.writable()
	if err != nil {
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	cur := g.policy.Allowed()
	if slices.Contains(cur, req.Name) {
		return groupsErr(http.StatusConflict, "group_exists", "this group already exists")
	}
	cs, err := g.rbac()
	if err != nil {
		return groupsErr(http.StatusBadGateway, "rbac_failed", err.Error())
	}
	undo, err := createBindings(r.Context(), cs, req.Name, req.Role, nss)
	if err != nil {
		undo()
		var ae *auth.Error
		if errors.As(err, &ae) {
			return ae
		}
		return groupsErr(http.StatusBadGateway, "rbac_failed", err.Error())
	}
	next := append(slices.Clone(cur), req.Name)
	slices.Sort(next)
	if err := persistGroups(st, next); err != nil {
		undo()
		return groupsErr(http.StatusInternalServerError, "settings_unwritable", "cannot write the settings file")
	}
	if err := g.policy.Set(next); err != nil {
		undo()
		return groupsErr(http.StatusBadRequest, "invalid_group", err.Error())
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
func persistGroups(st *settings.Store, groups []string) error {
	v := strings.Join(groups, ",")
	_, err := st.Update(func(f *settings.File) error {
		f.Values["groups"] = v
		if f.Pending != nil {
			if f.Pending.Previous == nil {
				f.Pending.Previous = map[string]string{}
			}
			f.Pending.Previous["groups"] = v
		}
		return nil
	})
	return err
}

func (g *groupsAPI) remove(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	name := r.PathValue("name")
	err := g.doRemove(r, name)
	g.svc.RecordGroup(r, sess, audit.GroupDelete, name, err)
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (g *groupsAPI) doRemove(r *http.Request, name string) error {
	if slices.Contains(builtinGroups, name) {
		return groupsErr(http.StatusConflict, "group_builtin", "built-in groups cannot be deleted")
	}
	st, err := g.writable()
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	cur := g.policy.Allowed()
	if !slices.Contains(cur, name) {
		return groupsErr(http.StatusNotFound, "group_not_found", "no such group")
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
		return groupsErr(http.StatusBadGateway, "rbac_failed", err.Error())
	}
	if err := deleteManaged(r.Context(), cs, name); err != nil {
		return groupsErr(http.StatusBadGateway, "rbac_failed", err.Error())
	}
	next := slices.DeleteFunc(slices.Clone(cur), func(x string) bool { return x == name })
	if err := persistGroups(st, next); err != nil {
		return groupsErr(http.StatusInternalServerError, "settings_unwritable", "cannot write the settings file")
	}
	if err := g.policy.Set(next); err != nil {
		return groupsErr(http.StatusInternalServerError, "invalid_group", err.Error())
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
	g.mu.Lock()
	err := g.svc.SetGroupMembers(r, sess, name, req.Add, req.Remove)
	g.mu.Unlock()
	if err != nil {
		return err
	}
	v, err := g.entry(r.Context(), name)
	if err != nil {
		return err
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{"group": v})
	return nil
}
