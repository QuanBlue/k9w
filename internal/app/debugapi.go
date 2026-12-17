package app

// Per-cluster debug container settings and read-only readiness test in
// Admin > Clusters > Edit > Debug (ADR 0027).

import (
	"encoding/json"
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
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/store"
)

const maxDebugBody = 16 << 10

type debugAPI struct {
	reg         *clusters.Registry
	svc         *auth.Service
	audit       audit.Auditor
	now         func() time.Time
	log         *slog.Logger
	protect     *protect.Policy
	features    func() config.Features
	inCluster   bool
	deployDebug bool
	limit       *netLimiter
}

// A super-admin reads, saves, and tests per-cluster debug settings. A cluster
// admin of a cluster may read its debug settings and run the read-only Test
// check, but cannot change the switches (enabling node debug grants hostPID /
// host-root access, which must remain super-admin controlled).
func (d *debugAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/clusters/{id}/debug", d.svc.Scoped(false, d.get))
	adm.Handle("PUT /api/admin/clusters/{id}/debug", d.svc.AdminOnlyBody(maxDebugBody, d.put))
	adm.Handle("DELETE /api/admin/clusters/{id}/debug", d.svc.AdminOnly(true, d.reset))
	adm.Handle("POST /api/admin/clusters/{id}/debug/test", d.svc.ScopedBody(maxDebugBody, d.test))
}

func (d *debugAPI) throttle(sess auth.Session) error {
	if d.limit == nil {
		return nil
	}
	wait, ok := d.limit.allow(sess.Username, d.now())
	if ok {
		return nil
	}
	secs := int((wait + time.Second - 1) / time.Second)
	return &auth.Error{
		Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: wait,
		Message: "too many cluster checks (" + strconv.Itoa(netLimitPerMinute) + " a minute per administrator); try again in " + strconv.Itoa(secs) + " s",
	}
}

func (d *debugAPI) refund(sess auth.Session) {
	if d.limit != nil {
		d.limit.refund(sess.Username)
	}
}

func (d *debugAPI) target(r *http.Request) (string, error) {
	id := r.PathValue("id")
	if !auth.ScopeOf(r).Has(id) {
		return id, errNotYours
	}
	if _, err := d.reg.AdminGet(id); err != nil {
		return id, d.fail(err)
	}
	return id, nil
}

func (d *debugAPI) fail(err error) *auth.Error {
	var inv *clusters.InvalidError
	switch {
	case errors.As(err, &inv):
		return &auth.Error{Status: http.StatusBadRequest, Code: "invalid_debug_settings", Message: inv.Error()}
	case errors.Is(err, clusters.ErrUnknown):
		return &auth.Error{Status: http.StatusNotFound, Code: "unknown_cluster", Message: "unknown cluster"}
	case errors.Is(err, clusters.ErrNoAccess):
		return &auth.Error{Status: http.StatusForbidden, Code: "no_access", Message: "your account has no access to this cluster"}
	case errors.Is(err, clusters.ErrChecking):
		return &auth.Error{Status: http.StatusServiceUnavailable, Code: "cluster_checking", Message: "checking this cluster's credentials; try again in a moment"}
	case errors.Is(err, clusters.ErrNoStore):
		return &auth.Error{Status: http.StatusNotImplemented, Code: "debug_unavailable", Message: "per-cluster debug settings cannot be saved here: there is no clusters store"}
	case errors.Is(err, store.ErrFull):
		return &auth.Error{Status: http.StatusInsufficientStorage, Code: "state_full", Message: "the clusters store is full (Secret k9w-clusters holds 1 MiB)"}
	case errors.Is(err, store.ErrConflict):
		return &auth.Error{Status: http.StatusConflict, Code: "store_conflict", Message: "debug settings were changed at the same time; try again"}
	}
	if d.log != nil {
		d.log.Error("cluster debug settings", "err", err)
	}
	return &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "cannot read or write cluster debug settings"}
}

type clusterDebugView struct {
	Enabled       bool      `json:"enabled"`
	NodeEnabled   bool      `json:"nodeEnabled"`
	NodeNamespace string    `json:"nodeNamespace"`
	Source        string    `json:"source"`
	GlobalEnabled bool      `json:"globalEnabled"`
	ExecEnabled   bool      `json:"execEnabled"`
	Writable      bool      `json:"writable"`
	CanEdit       bool      `json:"canEdit"`
	UpdatedAt     time.Time `json:"updatedAt,omitempty"`
	By            string    `json:"by,omitempty"`
	HelmWarning   string    `json:"helmWarning,omitempty"`
	// HelmFields are the fields the deployment sets (debug.clusters.<id> /
	// --debug-clusters): shown, not changed in the console.
	HelmFields []string `json:"helmFields,omitempty"`
	// ConsoleFields are the fields saved in the console (source "web"); a record
	// of an older release sets all three.
	ConsoleFields []string `json:"consoleFields,omitempty"`
}

func (d *debugAPI) view(id string, st clusters.DebugState, super bool) clusterDebugView {
	f := config.Features{}
	if d.features != nil {
		f = d.features()
	}
	writable := d.reg.Writable()
	var consoleFields []string
	if st.Source == "web" {
		consoleFields = st.Fields
		if consoleFields == nil {
			consoleFields = []string{config.DebugFieldEnabled, config.DebugFieldNodeEnabled, config.DebugFieldNodeNamespace}
		}
	}
	var helmWarn string
	if d.inCluster && (id == "" || id == clusters.DefaultID) && f.Debug && !d.deployDebug {
		helmWarn = "Global feature-debug is enabled in the console while Helm has features.debug=false. Helm only grants pods/ephemeralcontainers on the primary cluster when features.debug=true; run helm upgrade --set features.debug=true."
	}
	return clusterDebugView{
		Enabled:       st.Enabled,
		NodeEnabled:   st.NodeEnabled,
		NodeNamespace: st.NodeNamespace,
		Source:        st.Source,
		GlobalEnabled: f.Debug,
		ExecEnabled:   f.Exec,
		Writable:      writable,
		CanEdit:       super && writable,
		UpdatedAt:     st.UpdatedAt,
		By:            st.By,
		HelmWarning:   helmWarn,
		HelmFields:    st.HelmFields,
		ConsoleFields: consoleFields,
	}
}

func (d *debugAPI) get(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := d.target(r)
	if err != nil {
		return err
	}
	st, err := d.reg.DebugState(id)
	if err != nil {
		return d.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, d.view(id, st, auth.ScopeOf(r).Super))
	return nil
}

type clusterDebugBody struct {
	Enabled       bool   `json:"enabled"`
	NodeEnabled   bool   `json:"nodeEnabled"`
	NodeNamespace string `json:"nodeNamespace"`
}

func (d *debugAPI) put(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id := r.PathValue("id")
	if _, err := d.reg.AdminGet(id); err != nil {
		return d.fail(err)
	}
	var body clusterDebugBody
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || dec.More() {
		return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "invalid debug settings body"}
	}
	// A field the deployment sets keeps the value in effect: writing it unchanged
	// (a whole-form save) is fine, changing it is not.
	cur, err := d.reg.DebugState(id)
	if err != nil {
		return d.fail(err)
	}
	for _, f := range cur.HelmFields {
		changed := false
		switch f {
		case config.DebugFieldEnabled:
			changed = body.Enabled != cur.Enabled
		case config.DebugFieldNodeEnabled:
			changed = body.NodeEnabled != cur.NodeEnabled
		case config.DebugFieldNodeNamespace:
			ns := strings.TrimSpace(body.NodeNamespace)
			if ns == "" {
				ns = config.DefaultDebugNodeNamespace
			}
			changed = ns != cur.NodeNamespace
		}
		if changed {
			d.audit.Record(audit.Event{
				Time: d.now(), User: sess.Username, SourceIP: d.svc.ClientIP(r),
				Action: audit.ClusterDebugSettings, Resource: "clusters", Name: auditName(id),
				Outcome: audit.Denied, Detail: "reason=helm_managed field=" + f,
			})
			key := map[string]string{config.DebugFieldEnabled: "enabled", config.DebugFieldNodeEnabled: "node.enabled", config.DebugFieldNodeNamespace: "node.namespace"}[f]
			helmID := id
			if helmID == "" {
				helmID = clusters.DefaultID
			}
			return helmManagedFieldErr("Debug "+f, "debug.clusters."+helmID+"."+key, "--debug-clusters", d.inCluster)
		}
	}
	st, err := d.reg.SetDebug(r.Context(), id, clusters.DebugConfig{
		Enabled:       body.Enabled,
		NodeEnabled:   body.NodeEnabled,
		NodeNamespace: body.NodeNamespace,
	}, sess.Username)
	onOff := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	detail := fmt.Sprintf("enabled=%s node=%s ns=%s", onOff(st.Enabled), onOff(st.NodeEnabled), st.NodeNamespace)
	outcome := audit.Success
	if err != nil {
		outcome, detail = audit.Failure, ""
	}
	d.audit.Record(audit.Event{
		Time: d.now(), User: sess.Username, SourceIP: d.svc.ClientIP(r),
		Action: audit.ClusterDebugSettings, Resource: "clusters", Name: auditName(id),
		Outcome: outcome, Detail: detail,
	})
	if err != nil {
		return d.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, d.view(id, st, true))
	return nil
}

func (d *debugAPI) reset(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id := r.PathValue("id")
	if _, err := d.reg.AdminGet(id); err != nil {
		return d.fail(err)
	}
	st, err := d.reg.ResetDebug(r.Context(), id)
	outcome, detail := audit.Success, "reset to deployment default"
	if err != nil {
		outcome, detail = audit.Failure, ""
	}
	d.audit.Record(audit.Event{
		Time: d.now(), User: sess.Username, SourceIP: d.svc.ClientIP(r),
		Action: audit.ClusterDebugSettings, Resource: "clusters", Name: auditName(id),
		Outcome: outcome, Detail: detail,
	})
	if err != nil {
		return d.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, d.view(id, st, true))
	return nil
}

type clusterDebugTestBody struct {
	NodeNamespace string `json:"nodeNamespace"`
}

func (d *debugAPI) test(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := d.target(r)
	if err != nil {
		return err
	}
	var body clusterDebugTestBody
	if r.Body != nil {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "invalid test request body"}
		} else if err == nil && dec.More() {
			return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "invalid test request body"}
		}
	}
	if ns := strings.TrimSpace(body.NodeNamespace); ns != "" {
		if _, err := config.ValidateDebugNamespace(ns); err != nil {
			return &auth.Error{Status: http.StatusBadRequest, Code: "invalid_debug_settings", Message: "nodeNamespace: " + err.Error()}
		}
	}
	if err := d.throttle(sess); err != nil {
		return err
	}
	res, err := d.reg.Resolve(kube.Identity{
		Username: sess.Username,
		Groups:   sess.Groups,
		Cluster:  id,
	})
	if err != nil {
		d.refund(sess)
		return d.fail(err)
	}
	sc := auth.ScopeOf(r)
	out, err := d.reg.TestDebug(r.Context(), clusters.DebugTestOptions{
		Cluster:       id,
		NodeNamespace: body.NodeNamespace,
		Caller:        res.Identity,
		SuperAdmin:    sc.Super,
		Protect:       d.protect,
	})
	outcome := audit.Success
	detail := fmt.Sprintf("ns=%s ok=%t", out.NodeNamespace, out.OK)
	if err != nil {
		outcome, detail = audit.Failure, ""
	}
	d.audit.Record(audit.Event{
		Time: d.now(), User: sess.Username, SourceIP: d.svc.ClientIP(r),
		Action: audit.ClusterDebugTest, Resource: "clusters", Name: auditName(id),
		Outcome: outcome, Detail: detail,
	})
	if err != nil {
		return d.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, out)
	return nil
}
