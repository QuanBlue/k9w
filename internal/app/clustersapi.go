package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/store"
)

// maxClusterBody bounds a cluster request: a kubeconfig with embedded
// certificates, with headroom.
const maxClusterBody = 512 << 10

// clustersAPI serves /api/admin/clusters. Credentials go in and never come
// out: no answer, audit line or log line carries one.
type clustersAPI struct {
	reg     *clusters.Registry
	svc     *auth.Service
	sources *metricsrc.Sources
	// audit records cluster_add, cluster_update, cluster_remove and cluster_test.
	audit audit.Auditor
	now   func() time.Time
	log   *slog.Logger
	// problem is why clusters cannot be saved ("" when they can).
	problem string
	// limit bounds how often one admin makes k9w connect to a cluster (test,
	// add, update): 5 a minute. Nil: no limit.
	limit *netLimiter
	// userExists says whether an account exists: a cluster admin may name only
	// existing accounts in rows. Nil: none does.
	userExists func(ctx context.Context, name string) (bool, error)
	// administrator says whether an account is one a k9w cluster admin may not
	// manage: a super-admin, or a k9w cluster admin of any cluster (the accounts
	// its users list hides). A cluster admin may not name it in a new or changed
	// row. Nil: none is.
	administrator func(ctx context.Context, name string) (bool, error)
}

// The k9w cluster admin of a cluster may list it, test it as stored, change its
// name, label, colour and the rows of its access table it may give
// (clusters.Delegable). Everything else is for super-admins.
func (c *clustersAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/clusters", c.svc.Scoped(false, c.list))
	adm.Handle("POST /api/admin/clusters", c.svc.AdminOnlyBody(maxClusterBody, c.add))
	adm.Handle("PUT /api/admin/clusters/{id}", c.svc.ScopedBody(maxClusterBody, c.update))
	adm.Handle("DELETE /api/admin/clusters/{id}", c.svc.AdminOnly(true, c.remove))
	adm.Handle("DELETE /api/admin/clusters/{id}/shadowed", c.svc.AdminOnly(true, c.clearShadowed))
	// The admin says the RBAC manifest of the cluster, as it is now, was applied.
	adm.Handle("POST /api/admin/clusters/{id}/rbac-applied", c.svc.AdminOnly(true, c.rbacApplied))
	// Every test makes k9w connect to an address the admin chose, so like an add
	// it needs the step-up (authz-8 of assessment 1: a stolen admin cookie without
	// it could map the internal network); a test of a stored cluster also uses
	// its stored credential.
	adm.Handle("POST /api/admin/clusters/test", c.svc.AdminOnlyBody(maxClusterBody, c.testNew))
	adm.Handle("POST /api/admin/clusters/{id}/test", c.svc.ScopedBody(maxClusterBody, c.testStored))
	// The RBAC manifest to apply to the cluster k9w is going to serve: one that
	// does not exist yet (the Add dialog), or a stored one.
	adm.Handle("GET /api/admin/clusters/rbac.yaml", c.svc.AdminOnly(false, c.rbac))
	adm.Handle("GET /api/admin/clusters/{id}/rbac.yaml", c.svc.AdminOnly(false, c.rbac))
	// Live impersonation + RoleBinding readiness check for namespace-scoped rows
	// (read-only, cached 2m per cluster, ?refresh=1 bypasses cache).
	adm.Handle("GET /api/admin/clusters/{id}/access/check", c.svc.Scoped(false, c.accessCheck))
}

// throttle refuses the call (429 rate_limited, with Retry-After) when the
// admin has already made netLimitPerMinute calls that connect to a cluster in
// the last minute.
func (c *clustersAPI) throttle(sess auth.Session) error {
	if c.limit == nil {
		return nil
	}
	wait, ok := c.limit.allow(sess.Username, c.now())
	if ok {
		return nil
	}
	secs := int((wait + time.Second - 1) / time.Second)
	return &auth.Error{
		Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: wait,
		Message: "too many connection attempts to clusters (" + strconv.Itoa(netLimitPerMinute) + " a minute per administrator); try again in " + strconv.Itoa(secs) + " s",
	}
}

// refund gives the slot back when the call was refused by validation before
// anything was looked up or connected to. A refusal about the server field is
// counted: it can follow a name lookup or a connection.
func (c *clustersAPI) refund(sess auth.Session, err error) {
	if c.limit == nil {
		return
	}
	var inv *clusters.InvalidError
	if errors.As(err, &inv) && inv.Field != "server" || errors.Is(err, clusters.ErrUnknown) || errors.Is(err, clusters.ErrNoStore) || errors.Is(err, clusters.ErrManaged) {
		c.limit.refund(sess.Username)
	}
}

// rbac answers the manifest as YAML.
func (c *clustersAPI) rbac(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id := r.PathValue("id")
	y, err := c.reg.RBACManifest(id)
	if err != nil {
		return c.clusterError(err)
	}
	if id != "" && id != clusters.DefaultID && c.sources != nil {
		if target, ok := c.sources.InClusterProxyTarget(id); ok {
			y += clusters.MetricsProxyRBACYAML(target.Namespace, target.Service, target.ServiceSegment())
		}
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, y)
	return nil
}

// accessCheck verifies, per namespace-scoped (namespace, role) entry of cluster
// id's access table, whether impersonation and baseline RBAC bindings work.
func (c *clustersAPI) accessCheck(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id := r.PathValue("id")
	sc := auth.ScopeOf(r)
	if !sc.Has(id) && !(id == "" && sc.Has(clusters.DefaultID)) {
		return errNotYours
	}
	q := r.URL.Query().Get("refresh")
	refresh := q == "1" || strings.EqualFold(q, "true")
	res, err := c.reg.CheckAccess(r.Context(), id, sess.Username, refresh)
	if err != nil {
		return c.clusterError(err)
	}
	writeSettingsJSON(w, http.StatusOK, res)
	return nil
}

// clusterBody is the request of add, update and test.
type clusterBody struct {
	ID            string    `json:"id"`
	DisplayName   string    `json:"displayName"`
	Kubeconfig    string    `json:"kubeconfig"`
	Context       string    `json:"context"`
	Server        string    `json:"server"`
	CAData        string    `json:"caData"`
	Token         string    `json:"token"`
	ClientCert    string    `json:"clientCert"`
	ClientKey     string    `json:"clientKey"`
	AllowedGroups *[]string `json:"allowedGroups"`
	// Access is the access table (clusters.AccessEntry); it replaces allowedGroups.
	Access   *[]clusters.AccessEntry `json:"access"`
	Label    *string                 `json:"label"`
	Color    *string                 `json:"color"`
	Insecure *bool                   `json:"insecure"`
	Force    bool                    `json:"force"`
}

func (b clusterBody) spec(id string) clusters.Spec {
	if id == "" {
		id = b.ID
	}
	return clusters.Spec{
		ID: id, DisplayName: b.DisplayName, Kubeconfig: b.Kubeconfig, Context: b.Context, Server: b.Server,
		CAData: b.CAData, Token: b.Token, ClientCert: b.ClientCert, ClientKey: b.ClientKey,
		AllowedGroups: b.AllowedGroups, Access: b.Access, Label: b.Label, Color: b.Color, Insecure: b.Insecure,
	}
}

func (c *clustersAPI) decode(r *http.Request) (clusterBody, error) {
	var b clusterBody
	return b, decodeBody(r, &b)
}

// errClusterConnection: the server address and the credentials of a cluster
// decide as what k9w acts there, and so what everyone it impersonates can be.
var errClusterConnection = &auth.Error{Status: http.StatusForbidden, Code: auth.ErrClusterAdminRequired.Code,
	Message: "only members of " + auth.AdminGroup + " can add a cluster or change its kubeconfig, server or credentials"}

// errAdminRows answers clusters.ErrAdminRows.
var errAdminRows = &auth.Error{Status: http.StatusForbidden, Code: auth.ErrClusterAdminRequired.Code,
	Message: "only members of " + auth.AdminGroup + " can add, change or remove this access row: a cluster admin gives a user viewer or editor in listed namespaces, never kube-system or a protected namespace"}

// errNotYours refuses a cluster the caller does not administer.
var errNotYours = &auth.Error{Status: http.StatusForbidden, Code: auth.ErrClusterAdminRequired.Code,
	Message: "you are not the cluster admin of this cluster"}

// errNamesAdministrator refuses a new or changed row a cluster admin sends that
// names an account it may not manage (D4 of the authorization test).
var errNamesAdministrator = &auth.Error{Status: http.StatusForbidden, Code: "access_names_administrator",
	Message: "access: a new or changed row names an administrator (a super-admin or a k9w cluster admin), whose rows only a super-admin may add or change"}

// errNoSuchUser refuses a row a cluster admin adds for an account that does not exist.
var errNoSuchUser = &auth.Error{Status: http.StatusBadRequest, Code: "invalid_cluster",
	Message: "access: a row names an account that does not exist; create the account first"}

// clusterError maps the errors of internal/clusters to API errors. Their
// messages name a field and never carry a credential; anything else is
// logged and answered without detail.
func (c *clustersAPI) clusterError(err error) *auth.Error {
	var inv *clusters.InvalidError
	var unr *clusters.UnreachableError
	var ceil *clusters.CeilingError
	var nse *clusters.AccessNamespaceError
	switch {
	case errors.Is(err, clusters.ErrAdminRows):
		return errAdminRows
	case errors.As(err, &ceil):
		// Shared-identity mode: the row gives more than the kubeconfig can back.
		return &auth.Error{Status: http.StatusBadRequest, Code: "access_above_ceiling", Message: ceil.Error()}
	case errors.As(err, &nse):
		// In-cluster primary: new namespace-scoped row outside Helm rbac.accessNamespaces.
		return &auth.Error{Status: http.StatusBadRequest, Code: "namespace_not_in_helm", Message: nse.Error()}
	case errors.As(err, &inv):
		return &auth.Error{Status: http.StatusBadRequest, Code: "invalid_cluster", Message: inv.Error()}
	case errors.As(err, &unr):
		return &auth.Error{Status: http.StatusBadGateway, Code: "cluster_unreachable", Message: "the cluster did not answer with these credentials (" + unr.Result.Error + "); fix them or set force to save anyway"}
	case errors.Is(err, clusters.ErrExists):
		return &auth.Error{Status: http.StatusConflict, Code: "cluster_exists", Message: "a cluster with this id already exists"}
	case errors.Is(err, clusters.ErrManaged):
		return &auth.Error{Status: http.StatusConflict, Code: "cluster_managed", Message: "this cluster is managed by --clusters-config (Helm clusters.remote); change it there"}
	case errors.Is(err, clusters.ErrUnknown):
		return &auth.Error{Status: http.StatusNotFound, Code: "unknown_cluster", Message: "unknown cluster"}
	case errors.Is(err, clusters.ErrNoStore):
		msg := "clusters cannot be saved here"
		if c.problem != "" {
			msg += ": " + c.problem
		}
		return &auth.Error{Status: http.StatusNotImplemented, Code: "clusters_unavailable", Message: msg}
	case errors.Is(err, store.ErrFull):
		return &auth.Error{Status: http.StatusInsufficientStorage, Code: "state_full", Message: "the clusters store is full (Secret k9w-clusters holds 1 MiB): remove clusters that are not used"}
	case errors.Is(err, store.ErrConflict):
		return &auth.Error{Status: http.StatusConflict, Code: "store_conflict", Message: "the clusters were changed at the same time; try again"}
	}
	c.log.Error("clusters store", "err", err)
	return &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "cannot read or write the clusters"}
}

func (c *clustersAPI) record(r *http.Request, sess auth.Session, action audit.Action, id string, err error, detail string) {
	o := audit.Success
	if err != nil {
		o = audit.Failure
		detail = ""
	}
	var ae *auth.Error
	if errors.Is(err, clusters.ErrAdminRows) || errors.As(err, &ae) && ae.Code == auth.ErrClusterAdminRequired.Code {
		o, detail = audit.Denied, "reason="+auth.ErrClusterAdminRequired.Code
	}
	c.audit.Record(audit.Event{
		Time: c.now(), User: sess.Username, SourceIP: c.svc.ClientIP(r), Action: action,
		Resource: "clusters", Name: id, Outcome: o, Detail: detail,
	})
}

func (c *clustersAPI) list(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	sc := auth.ScopeOf(r)
	all := c.reg.Admin()
	shown := all
	if !sc.Super {
		// A cluster admin sees its clusters, without what they connect with.
		shown = []clusters.AdminInfo{}
		for _, a := range all {
			if sc.Has(a.ID) {
				a.Server, a.CAFingerprint, a.LastError = "", "", ""
				shown = append(shown, a)
			}
		}
	}
	out := map[string]any{"clusters": shown, "writable": c.reg.Writable(), "scope": sc}
	// A problem of the start stays while the store cannot be saved to or read.
	if c.problem != "" && (!c.reg.Writable() || c.reg.Unread()) {
		out["storeProblem"] = c.problem
	}
	writeSettingsJSON(w, http.StatusOK, out)
	return nil
}

func detailOf(a clusters.AdminInfo, force bool) string {
	d := "auth=" + a.AuthKind + " groups=" + strconv.Itoa(len(a.AllowedGroups))
	if force {
		d += " force=true"
	}
	return d
}

func (c *clustersAPI) add(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if !auth.IsSuperAdmin(sess) {
		b, _ := c.decode(r) // for the id in the audit line
		c.record(r, sess, audit.ClusterAdd, auditID(b.ID), errClusterConnection, "")
		return errClusterConnection
	}
	if err := c.throttle(sess); err != nil {
		return err
	}
	b, err := c.decode(r)
	if err != nil {
		if c.limit != nil {
			c.limit.refund(sess.Username)
		}
		return err
	}
	secure := c.svc.WatchPromotions(r, sess)
	a, err := c.reg.Add(actor(r, sess), b.spec(""), b.Force)
	c.refund(sess, err)
	c.record(r, sess, audit.ClusterAdd, auditID(b.ID), err, detailOf(a, b.Force))
	if err != nil {
		return c.fail(w, err)
	}
	writeCluster(w, http.StatusCreated, a, secure())
	return nil
}

// writeCluster answers a saved cluster, with the new links of the accounts the
// change gave rights to.
func writeCluster(w http.ResponseWriter, status int, a clusters.AdminInfo, promoted []auth.PromotedLink) {
	out := map[string]any{"cluster": a}
	if len(promoted) > 0 {
		out["promoted"] = promoted
	}
	writeSettingsJSON(w, status, out)
}

func (c *clustersAPI) update(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id := r.PathValue("id")
	sc := auth.ScopeOf(r)
	if !sc.Has(id) && !(id == "" && sc.Has(clusters.DefaultID)) {
		c.record(r, sess, audit.ClusterUpdate, auditName(id), errNotYours, "")
		return errNotYours
	}
	b, err := c.decode(r)
	if err != nil {
		return err
	}
	if b.connects() && !sc.Super {
		c.record(r, sess, audit.ClusterUpdate, auditName(id), errClusterConnection, "")
		return errClusterConnection
	}
	// Saving a cluster connects to it, except a change of the access table or of the
	// label and colour alone.
	if !b.accessOnly() && !b.lookOnly() {
		if err := c.throttle(sess); err != nil {
			return err
		}
	}
	if b.ID != "" && b.ID != id {
		return &auth.Error{Status: http.StatusBadRequest, Code: "invalid_cluster", Message: "id: the id of a cluster cannot be changed"}
	}
	var a clusters.AdminInfo
	if !sc.Super && b.AllowedGroups != nil {
		return errAdminRows // the old field names groups only
	}
	if !sc.Super && b.Access != nil {
		if err := c.namesExist(r.Context(), id, *b.Access); err != nil {
			c.record(r, sess, audit.ClusterAccessUpdate, auditName(id), err, "")
			return err
		}
	}
	// Only a change of the table can give rights.
	var secure func() []auth.PromotedLink
	if b.Access != nil || b.AllowedGroups != nil {
		secure = c.svc.WatchPromotions(r, sess)
	}
	if b.lookOnly() {
		a, err = c.reg.SetLook(actor(r, sess), id, b.spec(id))
	} else {
		spec := b.spec(id)
		spec.Delegated = !sc.Super
		a, err = c.reg.Update(actor(r, sess), id, spec, b.Force)
		if !b.accessOnly() {
			c.refund(sess, err)
		}
	}
	switch {
	case b.lookOnly():
		c.record(r, sess, audit.ClusterUpdate, auditName(id), err, "look label="+strconv.FormatBool(a.Label != "")+" color="+a.Color)
	case b.accessOnly():
		c.record(r, sess, audit.ClusterAccessUpdate, auditName(id), err, accessDetail(a.Access))
	case b.Access != nil || b.AllowedGroups != nil:
		c.record(r, sess, audit.ClusterAccessUpdate, auditName(id), err, accessDetail(a.Access))
		c.record(r, sess, audit.ClusterUpdate, auditID(id), err, detailOf(a, b.Force))
	default:
		c.record(r, sess, audit.ClusterUpdate, auditID(id), err, detailOf(a, b.Force))
	}
	if err != nil {
		return c.fail(w, err)
	}
	var promoted []auth.PromotedLink
	if secure != nil {
		promoted = secure()
	}
	writeCluster(w, http.StatusOK, a, promoted)
	return nil
}

func (c *clustersAPI) remove(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id := r.PathValue("id")
	err := c.reg.Remove(r.Context(), id)
	c.record(r, sess, audit.ClusterRemove, auditID(id), err, "")
	if err != nil {
		return c.clusterError(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// fail answers an unreachable cluster with the test result as well, so the
// console can show the reason and offer force; any other error as usual.
func (c *clustersAPI) fail(w http.ResponseWriter, err error) error {
	var unr *clusters.UnreachableError
	if errors.As(err, &unr) {
		ae := c.clusterError(err)
		writeSettingsJSON(w, ae.Status, map[string]any{
			"error": map[string]string{"code": ae.Code, "message": ae.Message},
			"test":  unr.Result,
		})
		return nil
	}
	return c.clusterError(err)
}

func (c *clustersAPI) testNew(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if err := c.throttle(sess); err != nil {
		return err
	}
	b, err := c.decode(r)
	if err != nil {
		return err
	}
	return c.test(w, r, sess, "", b)
}

func (c *clustersAPI) testStored(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id := r.PathValue("id")
	sc := auth.ScopeOf(r)
	if !sc.Has(id) {
		c.record(r, sess, audit.ClusterTest, auditName(id), errNotYours, "")
		return errNotYours
	}
	if err := c.throttle(sess); err != nil {
		return err
	}
	b, err := c.decode(r)
	if err != nil {
		return err
	}
	if !sc.Super && b.connects() {
		// A cluster admin tests the cluster as it is stored.
		c.record(r, sess, audit.ClusterTest, auditName(id), errClusterConnection, "")
		return errClusterConnection
	}
	return c.test(w, r, sess, r.PathValue("id"), b)
}

// test runs a connection test and audits it as cluster_test: who, from where,
// which stored cluster (if any) and whether it worked. The server URL and the
// credentials are not logged.
func (c *clustersAPI) test(w http.ResponseWriter, r *http.Request, sess auth.Session, id string, b clusterBody) error {
	res, err := c.reg.Test(actor(r, sess), id, b.spec(id))
	c.refund(sess, err)
	if err == nil && !res.OK {
		c.record(r, sess, audit.ClusterTest, auditID(id), errors.New("test failed"), "")
	} else {
		detail := "stored=false"
		if id != "" {
			detail = "stored=true"
		}
		c.record(r, sess, audit.ClusterTest, auditID(id), err, detail)
	}
	if err != nil {
		return c.clusterError(err)
	}
	writeSettingsJSON(w, http.StatusOK, res)
	return nil
}

// actor is the request's context carrying who is asking, so that the registry
// can read the identity of the primary cluster as that administrator.
func actor(r *http.Request, sess auth.Session) context.Context {
	return clusters.WithActor(r.Context(), kube.Identity{Username: sess.Username, Groups: sess.Groups})
}

// auditID keeps what the audit log accepts: a valid id, or nothing.
func auditID(id string) string {
	if clusters.ValidID(id) != nil {
		return ""
	}
	return id
}

// clusterBackend is the clusters store of the mode, or why there is none.
func clusterBackend(cfg *config.Config, d Deps) (store.Backend, string) {
	switch {
	case d.ClustersBackend != nil:
		return d.ClustersBackend, ""
	case d.UsersBackend != nil:
		// Tests that give their own user store get an in-memory one.
		return store.NewMemoryBackend(), ""
	case cfg.Mode == config.ModeLocal:
		p := store.DefaultClustersFile(cfg.UsersFile)
		if p == cfg.UsersFile {
			return nil, "the users file is named clusters.json; rename it to keep the clusters apart"
		}
		return store.NewFileBackend(p), ""
	case cfg.Mode == config.ModeInCluster:
		b, err := inClusterClustersBackend("")
		if err != nil {
			return nil, "the in-cluster store is not available: " + err.Error()
		}
		return b, ""
	}
	return nil, "dev mode has no clusters store"
}

// setupClusters gives the registry its store (sealed with the key of the
// TOTP secrets) and loads the stored clusters. A store that is missing or
// unreadable does not stop the start: the admin console says why it cannot
// save (problem), and the stored clusters are not served. With several
// replicas a store that exists must be readable: err stops the start, so that
// no replica serves other clusters than the rest.
func (a *App) setupClusters(ctx context.Context, cfg *config.Config, d Deps, reg *clusters.Registry, groups kube.GroupSource, log *slog.Logger) (problem string, err error) {
	b, problem := clusterBackend(cfg, d)
	b = d.guard.wrap(b)
	var st *clusters.Store
	if b != nil {
		lctx, cancel := context.WithTimeout(ctx, startupTimeout)
		_, err := b.Load(lctx)
		cancel()
		switch {
		case errors.Is(err, store.ErrNotFound):
			problem = "Secret " + store.ClustersSecretName + " does not exist; the Helm chart creates it"
		case err != nil && cfg.Shared():
			return "", fmt.Errorf("reading the clusters store: %w", err)
		default:
			// A store that exists but cannot be read now is still the store: the
			// registry gives administrators only access to the primary cluster
			// (the saved table is not known, and the allowlist could give back
			// what was removed) and reads it again until it can.
			var serr error
			if st, serr = clusters.NewStore(b, a.keys.TOTP, log); serr != nil {
				problem = serr.Error()
				st = nil
			} else if err != nil {
				problem = "the clusters store cannot be read: " + err.Error()
			} else if _, merr := st.Migrate(ctx); merr != nil {
				// Not fatal: the records stay readable; the migration runs again at the next start.
				log.Warn("clusters store: cannot bind the stored records to their credentials", "err", merr.Error())
			}
		}
	}
	reg.Configure(st, groups)
	if cfg.ClustersConfig != "" {
		staticClusters, serr := clusters.LoadConfigFile(cfg.ClustersConfig, groups.Allowed())
		if serr != nil {
			return "", fmt.Errorf("--clusters-config: %w", serr)
		}
		reg.SetStatic(staticClusters)
	}
	if st == nil {
		if cfg.ClustersConfig != "" {
			lctx, cancel := context.WithTimeout(ctx, startupTimeout)
			_ = reg.Load(lctx)
			cancel()
		}
		log.Warn("clusters cannot be saved on the web", "reason", problem)
		return problem, nil
	}
	lctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	if err := reg.Load(lctx); err != nil {
		if cfg.Shared() {
			return "", fmt.Errorf("reading the stored clusters: %w", err)
		}
		log.Warn("the stored clusters cannot be read; none is served", "err", fmt.Sprint(err))
		return "the stored clusters cannot be read", nil
	}
	return "", nil
}

// staticReload reads --clusters-config and the credential files it names again
// (a rotated Secret of the deployment), and applies what changed. Nil without
// the flag.
func staticReload(cfg *config.Config, reg *clusters.Registry) func(context.Context) error {
	if cfg.ClustersConfig == "" {
		return nil
	}
	return func(ctx context.Context) error {
		list, err := clusters.LoadConfigFile(cfg.ClustersConfig, reg.GroupsAllowed())
		if err != nil {
			return err // what is served stays: a file may be read while it is replaced
		}
		return reg.ReloadStatic(ctx, list)
	}
}

// connects reports whether the request carries a credential, which makes k9w
// connect to the cluster.
func (b clusterBody) connects() bool {
	return b.Kubeconfig != "" || b.Context != "" || b.Server != "" || b.CAData != "" || b.Token != "" || b.ClientCert != "" || b.ClientKey != "" || b.Insecure != nil
}

// accessOnly reports whether the request changes the access table and nothing else.
func (b clusterBody) accessOnly() bool {
	return (b.Access != nil || b.AllowedGroups != nil) && !b.connects() && b.DisplayName == "" && b.Label == nil && b.Color == nil
}

// lookOnly reports whether the request changes the label and colour and nothing else.
func (b clusterBody) lookOnly() bool {
	return (b.Label != nil || b.Color != nil) && !b.connects() && b.DisplayName == "" && b.Access == nil && b.AllowedGroups == nil
}

// auditName is a cluster id for the audit log, "default" included.
func auditName(id string) string {
	if id == clusters.DefaultID {
		return id
	}
	return auditID(id)
}

// accessDetail summarises an access table for the audit log (at most 160
// characters of "key=value" notes): the number of entries, those per role, the
// namespaces, and as many entries as fit. Names that the log cannot carry are
// shown as "?". No secret is in a table.
func accessDetail(t []clusters.AccessEntry) string {
	roles := map[string]int{}
	nss := map[string]bool{}
	for _, e := range t {
		roles[e.Role]++
		for _, n := range e.Namespaces {
			nss[n] = true
		}
	}
	var parts []string
	for _, r := range []string{clusters.RoleViewer, clusters.RoleEditor, clusters.RoleAdmin, clusters.RoleCustom} {
		if roles[r] > 0 {
			parts = append(parts, r+":"+strconv.Itoa(roles[r]))
		}
	}
	d := "entries=" + strconv.Itoa(len(t)) + " roles=" + strings.Join(parts, ",") + " ns=" + strconv.Itoa(len(nss))
	for _, e := range t {
		where := "all"
		if e.None {
			where = "none"
		} else if len(e.Namespaces) > 0 {
			where = strings.Join(e.Namespaces, ",")
		}
		item := " " + e.Subject + ":" + auditSafe(e.Name) + "=" + e.Role + "/" + where
		if len(d)+len(item) > 150 {
			d += " ..."
			break
		}
		d += item
	}
	return d
}

// auditSafe keeps the characters the audit log accepts in a note.
func auditSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':') {
			b.WriteRune(r)
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}

// rbacApplied records that the manifest of the cluster, as it is now, was applied.
func (c *clustersAPI) rbacApplied(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id := r.PathValue("id")
	a, err := c.reg.MarkApplied(r.Context(), id)
	c.record(r, sess, audit.ClusterRBACApplied, auditName(id), err, "manifest="+a.RBACHash)
	if err != nil {
		return c.clusterError(err)
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{"cluster": a})
	return nil
}

// clearShadowed removes a stale console-saved cluster record in k9w-clusters
// that is currently shadowed by a Helm-managed clusters.remote[] entry.
func (c *clustersAPI) clearShadowed(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id := r.PathValue("id")
	err := c.reg.ClearShadowed(r.Context(), id)
	c.record(r, sess, audit.ClusterUpdate, auditName(id), err, "action=clear_shadowed_console_state")
	if err != nil {
		return c.clusterError(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// namesExist refuses a table that names, in a user row the table of cluster id
// does not have yet, an account that does not exist: a cluster admin cannot
// leave a row for a name somebody may get later. It also refuses a new or
// changed row naming an administrator; rows sent back unchanged are kept.
func (c *clustersAPI) namesExist(ctx context.Context, id string, next []clusters.AccessEntry) error {
	cur, err := c.reg.Access(id)
	if err != nil {
		return c.clusterError(err)
	}
	if c.administrator != nil {
		for _, e := range clusters.ChangedRows(cur, next) {
			// A row a cluster admin may not give at all keeps its own refusal
			// (cluster_admin_required, from the registry).
			if e.Subject != clusters.SubjectUser || !clusters.Delegable(e, c.reg.Excluded) {
				continue
			}
			adm, err := c.administrator(ctx, e.Name)
			if err != nil {
				c.log.Error("clusters: reading an account", "err", err)
				return &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "the accounts cannot be read right now"}
			}
			if adm {
				return errNamesAdministrator
			}
		}
	}
	for _, name := range clusters.AddedUsers(cur, next) {
		ok := false
		if c.userExists != nil {
			if ok, err = c.userExists(ctx, name); err != nil {
				c.log.Error("clusters: reading an account", "err", err)
				return &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "the accounts cannot be read right now"}
			}
		}
		if !ok {
			return errNoSuchUser
		}
	}
	return nil
}

// assign gives a new account its row (auth.AssignFunc): as the caller, so a
// cluster admin's row must be one it may give on a cluster it administers.
func (c *clustersAPI) assign(r *http.Request, sess auth.Session, username string, na auth.NewAccess) error {
	sc := auth.ScopeOf(r)
	id := na.Cluster
	if !sc.Has(id) {
		return errNotYours
	}
	row := clusters.AccessEntry{Subject: clusters.SubjectUser, Name: username, Role: na.Role, Namespaces: na.Namespaces}
	a, err := c.reg.AddRow(r.Context(), id, row, !sc.Super)
	c.record(r, sess, audit.ClusterAccessUpdate, auditName(id), err, accessDetail(a.Access))
	if err != nil {
		return c.clusterError(err)
	}
	return nil
}
