package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/tools/clientcmd"
)

// Supervisor is what the settings API needs from the process that runs the
// app (cmd/k9w): restarting it with new settings, and the facts the API
// reports. A nil Supervisor (tests, a server started with --ignore-settings)
// makes the settings routes answer 501.
type Supervisor interface {
	// Restart asks for an in-process restart with the settings now on disk.
	Restart(reason string)
	// Confirm clears the pending change; settings.ErrNothingPending if none.
	Confirm() error
	// Pending returns the change awaiting confirmation, or nil.
	Pending() *settings.Pending
	// RestartedAt is when the running app was started.
	RestartedAt() time.Time
	// Args are the serve arguments as given, without the settings overlay,
	// and Getenv the environment they were loaded with.
	Args() []string
	Getenv(string) string
	// Store is the settings file.
	Store() *settings.Store
}

// settingsAPI serves /api/admin/settings.
type settingsAPI struct {
	restore *restoreWatch
	sup     Supervisor
	cfg     *config.Config
	users   *store.UserStore
	svc     *auth.Service
	audit   audit.Auditor
	now     func() time.Time
	version string
	// checkCluster verifies that a changed kubeconfig or context reaches a
	// cluster (tests replace it).
	checkCluster func(context.Context, *config.Config) error
	// refuseKubeconfig refuses a kubeconfig and context set on the web that
	// would run code or read what the settings page should not reach (tests
	// replace it); nil is kubeconfigPolicy.
	refuseKubeconfig func(path, context string) error
	log              *slog.Logger
	// policy is the live group allowlist: the groups API changes it without
	// a restart, so it, not the start-up config, is what is shown.
	policy *auth.GroupPolicy
	// managed: in a cluster without k9w-settings, all settings are read-only,
	// set by the chart values. get shows the effective values; put and confirm
	// answer 409. When runtime is set, runtime-safe settings edit live.
	managed                 bool
	runtime                 *runtimeSettings
	started                 time.Time
	sweeperStatus           func() kube.DebugSweeperStatus
	securityScheduleVisible func(context.Context) bool
}

func (s *settingsAPI) sweeper() kube.DebugSweeperStatus {
	if s.sweeperStatus != nil {
		return s.sweeperStatus()
	}
	return kube.DebugSweeperStatus{Enabled: s.cfg != nil && s.cfg.Debug.Sweeper}
}

// Local settings.json bypasses store.Backend. Fence admin writes even when
// the restore poll cannot read the keys and requests are still being served.
func (w *restoreWatch) allowSettingsWrite(ctx context.Context) error {
	if w != nil && w.allowWrite(ctx) != nil {
		return settingsErr(http.StatusServiceUnavailable, "settings_unwritable", "cannot safely write the settings file right now")
	}
	return nil
}

func settingsErr(status int, code, msg string) *auth.Error {
	return &auth.Error{Status: status, Code: code, Message: msg}
}

var (
	errSettingsUnavailable = settingsErr(http.StatusNotImplemented, "settings_unavailable", "settings are not editable here (server started with --ignore-settings, or without the supervisor)")
	errSettingsManaged     = settingsErr(http.StatusConflict, "settings_managed", "in a cluster the settings come from the Helm chart values: change them with helm upgrade --set")
	errNothingToChange     = settingsErr(http.StatusBadRequest, "nothing_to_change", "no setting would change")
	errNothingPending      = settingsErr(http.StatusConflict, "nothing_pending", "no change is waiting for confirmation")
	errConfirmExpired      = settingsErr(http.StatusConflict, "confirm_expired", "the time to confirm has passed; the previous settings come back")
	errChangePending       = settingsErr(http.StatusConflict, "change_pending", "a previous change is waiting for confirmation; confirm it or wait for the rollback first")
)

// maxSettingsBody bounds PUT /api/admin/settings (structured list settings like
// debug-images can hold up to 32 entries with 255-char refs and descriptions).
const maxSettingsBody = 64 << 10

// mount adds the settings routes to the admin mux.
func (s *settingsAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/settings", s.svc.AdminOnly(false, s.get))
	adm.Handle("PUT /api/admin/settings", s.svc.AdminOnlyBody(maxSettingsBody, s.put))
	adm.Handle("POST /api/admin/settings/confirm", s.svc.AdminOnly(true, s.confirm))
}

type settingRow struct {
	Key     string `json:"key"`
	Group   string `json:"group"`
	Value   string `json:"value"`
	Default string `json:"default"`
	Source  string `json:"source"`
	Confirm bool   `json:"confirm"`
	Kind    string `json:"kind"`
	Help    string `json:"help"`
	// Options are the only values the setting accepts (a dropdown); absent for free text.
	Options []string `json:"options,omitempty"`
	// ReadOnly and ReadOnlyReason mark deployment/Helm-only rows when in-cluster
	// live editing is active.
	ReadOnly       bool   `json:"readOnly,omitempty"`
	ReadOnlyReason string `json:"readOnlyReason,omitempty"`
	// HelmWarning flags when a console-enabled feature lacks a Helm-gated RBAC
	// or NetworkPolicy rule in the cluster.
	HelmWarning string `json:"helmWarning,omitempty"`
	// DeploymentSet says the deployment sets the value (in a cluster a Helm
	// value other than k9w's default; outside one a flag or the environment).
	// The console cannot change it: the field is shown disabled and a write
	// that changes it is refused (errDeploymentSet). A console value stored
	// before this rule still applies and can be removed.
	DeploymentSet bool `json:"deploymentSet,omitempty"`
	// Next is the next scheduled security scan, when automatic scans are on.
	Next *time.Time `json:"next,omitempty"`
}

// errDeploymentSet refuses a console write that changes a value the deployment
// sets: Helm values (or a flag, the environment) win, without an override step.
func errDeploymentSet(name, how string) *auth.Error {
	return settingsErr(http.StatusConflict, "helm_managed", fmt.Sprintf("--%s is set by the deployment and cannot be changed in the console: %s", name, how))
}

const (
	howHelm  = "change it with helm upgrade --set"
	howLocal = "change the flag or the environment variable k9w starts with"
)

// deploymentSetLocal says a flag or the environment sets name in base, the
// configuration without the web values.
func deploymentSetLocal(base *config.Config, name string) bool {
	if base == nil {
		return false
	}
	src := base.Sources[name]
	return src == "flag" || src == "env"
}

// baseConfig is the configuration of the flags and the environment alone,
// without the web values of the settings file: what the deployment sets.
func baseConfigOf(sup Supervisor) *config.Config {
	if sup == nil {
		return nil
	}
	c, err := config.Load(slices.Clone(sup.Args()), sup.Getenv, io.Discard)
	if err != nil {
		return nil
	}
	return c
}

type pendingView struct {
	Deadline    time.Time `json:"deadline"`
	Keys        []string  `json:"keys"`
	SecondsLeft int       `json:"secondsLeft"`
}

// rows lists the settings with their effective values. web holds the keys the
// settings file overrides (nil in a cluster, where there is none). None of the
// settings is a secret: they are flags such as timeouts, feature switches and
// addresses.
func (s *settingsAPI) rows(ctx context.Context, web map[string]string) []settingRow {
	rows := make([]settingRow, 0, len(settings.Keys))
	cfg := s.cfg
	var ov map[string]string
	var base *config.Config
	if s.runtime != nil {
		eff := s.runtime.Effective()
		cfg = &eff
		ov = s.runtime.Overrides()
	} else if !s.managed {
		base = baseConfigOf(s.sup)
	}
	for _, k := range settings.Keys {
		if k.Group == settings.GroupBackup {
			// Admin > Backup shows and edits them (backupSettingsAPI).
			continue
		}
		src := cfg.Sources[k.Name]
		if _, ok := web[k.Name]; ok {
			src = "web"
		}
		if _, ok := ov[k.Name]; ok {
			src = "web"
		}
		if src == "" {
			src = "default"
		}
		val := settings.Value(cfg, k.Name)
		if k.Name == "groups" && s.policy != nil {
			val = strings.Join(s.policy.Allowed(), ",")
		}
		row := settingRow{
			Key: k.Name, Group: k.Group, Value: val, Default: k.Default,
			Source: src, Confirm: k.Confirm, Kind: k.Kind, Help: cfg.Usage[k.Name], Options: k.Options,
		}
		if k.Group == settings.GroupSecurity {
			if s.securityScheduleVisible == nil || !s.securityScheduleVisible(ctx) {
				continue
			}
			if base != nil {
				row.Default = settings.Value(base, k.Name)
			} else if s.managed {
				row.Default = val
			}
			if schedule := cfg.SecurityCheck.Schedule; schedule != nil {
				if next := schedule.Next(s.now().UTC()); !next.IsZero() {
					row.Next = &next
				}
			}
		}
		if s.runtime != nil {
			// What a reset brings back: the value of the Helm chart, not the one
			// built into k9w.
			row.Default = settings.Value(&s.runtime.base, k.Name)
			live, reason := s.runtime.canEditLive(k.Name)
			row.DeploymentSet = s.runtime.deploymentSet(k.Name)
			switch {
			case row.Source == "web":
			case !live && (row.Source == "flag" || row.Source == "env" || row.DeploymentSet):
				row.Source = "helm"
			case live && row.DeploymentSet:
				row.Source = "helm"
			case live:
				// The chart passes its default, which is k9w's: nothing the
				// deployment chose, so the console may set it.
				row.Source = "default"
			}
			if !live {
				row.ReadOnly = true
				row.ReadOnlyReason = reason
			}
		} else if s.managed && row.Source != "web" && (row.Source == "flag" || row.Source == "env" || val != k.Default) {
			row.Source = "helm"
			row.DeploymentSet = true
		} else if base != nil {
			row.DeploymentSet = deploymentSetLocal(base, k.Name)
		}
		rows = append(rows, row)
	}
	return rows
}

var errSettingsGroupsAdmin = &auth.Error{Status: http.StatusForbidden, Code: auth.ErrClusterAdminRequired.Code,
	Message: "only members of " + auth.AdminGroup + " can change the group allowlist: a group in it can have an access row that grants cluster-admin rights"}

// connectionKeys are the settings that say as what k9w acts on the primary
// cluster, and so what everyone it impersonates there can be.
var connectionKeys = []string{"kubeconfig", "context"}

var errSettingsConnectionAdmin = &auth.Error{Status: http.StatusForbidden, Code: auth.ErrClusterAdminRequired.Code,
	Message: "only members of " + auth.AdminGroup + " can change the kubeconfig and context of the primary cluster"}

// denied records a settings change refused to a caller outside k9w:super-admin.
func (s *settingsAPI) denied(r *http.Request, sess auth.Session, keys []string) {
	s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r), Action: audit.SettingsChange, Resource: "settings", Name: strings.Join(keys, ","), Outcome: audit.Denied, Detail: "reason=" + auth.ErrClusterAdminRequired.Code})
}

// managedHint tells the console why the settings cannot be edited in a cluster.
const managedHint = "These are the values this pod runs with. In a cluster they come from the Helm chart values (flags and environment of the Deployment): change them with helm upgrade --set and the pod restarts."

const liveClusterHint = "Runtime settings (features, session, exec and state timeouts, security scan schedule, log level, timezone) apply live across replicas via Secret k9w-settings without restarting pods. Deployment settings stay read-only and come from Helm chart values."

// getManaged answers GET in a cluster: the effective values, read-only.
func (s *settingsAPI) getManaged(ctx context.Context, w http.ResponseWriter) {
	writeSettingsJSON(w, http.StatusOK, map[string]any{
		"settings": s.rows(ctx, nil), "pending": nil, "file": "",
		"restartedAt": s.started.UTC().Format(time.RFC3339Nano),
		"readOnly":    true, "hint": managedHint,
		"debugSweeper": s.sweeper(),
	})
}

func (s *settingsAPI) get(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	if s.runtime != nil {
		rows := s.rows(r.Context(), nil)
		warns := s.runtime.Warnings()
		for i := range rows {
			if rows[i].Key == "feature-debug" && rows[i].Value == "true" && s.cfg != nil && !s.cfg.Features.Debug {
				msg := "Debug containers are enabled in the console while Helm has features.debug=false. Helm only grants pods/ephemeralcontainers on the primary cluster when features.debug=true; run helm upgrade --set features.debug=true."
				rows[i].HelmWarning = msg
				warns = append(warns, msg)
			}
		}
		out := map[string]any{
			"settings": rows, "pending": nil,
			"file":        "Secret " + store.SettingsSecretName,
			"restartedAt": s.started.UTC().Format(time.RFC3339Nano),
			"readOnly":    false, "live": true, "hint": liveClusterHint,
			"debugSweeper": s.sweeper(),
		}
		if len(warns) > 0 {
			out["warnings"] = warns
		}
		writeSettingsJSON(w, http.StatusOK, out)
		return nil
	}
	if s.managed {
		s.getManaged(r.Context(), w)
		return nil
	}
	if s.sup == nil {
		return errSettingsUnavailable
	}
	f, err := s.sup.Store().Load()
	if err != nil {
		return settingsErr(http.StatusInternalServerError, "settings_unreadable", "cannot read the settings file")
	}
	rows := s.rows(r.Context(), f.Values)
	var pending *pendingView
	if p := f.Pending; p != nil {
		pending = &pendingView{Deadline: p.Deadline, Keys: p.Keys, SecondsLeft: max(0, int(p.Deadline.Sub(s.now()).Round(time.Second)/time.Second))}
	}
	path := absPath(s.sup.Store().Path())
	out := map[string]any{
		"settings": rows, "pending": pending, "file": path,
		"restartedAt":  s.sup.RestartedAt().UTC().Format(time.RFC3339Nano),
		"debugSweeper": s.sweeper(),
	}
	// What a downgrade or an unusable file left behind, for the console to say.
	if u := f.Unknown(); len(u) > 0 {
		out["ignored"] = u
	}
	if failed := settings.FailedPath(path); fileExists(failed) {
		out["setAside"] = failed
	}
	writeSettingsJSON(w, http.StatusOK, out)
	return nil
}

type putRequest struct {
	Values map[string]*string `json:"values"`
}

func (s *settingsAPI) put(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if s.runtime == nil && s.managed {
		return errSettingsManaged
	}
	if s.runtime == nil && s.sup == nil {
		return errSettingsUnavailable
	}
	var req putRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return settingsErr(http.StatusRequestEntityTooLarge, "body_too_large", "request body is too large")
		}
		return settingsErr(http.StatusBadRequest, "bad_request", `body must be {"values":{"key":"value"|null}}`)
	}
	if len(req.Values) == 0 {
		return errNothingToChange
	}
	if s.runtime != nil {
		if !auth.IsSuperAdmin(sess) {
			s.denied(r, sess, sortedKeys(req.Values))
			return auth.ErrAdminRequired
		}
		changes, err := s.runtime.Update(r.Context(), req.Values)
		if err != nil {
			return err
		}
		if len(changes) > 0 {
			changed := make([]string, len(changes))
			for i, ch := range changes {
				changed[i] = ch.Key
			}
			for _, detail := range settings.AuditDetails(changes) {
				s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r), Action: audit.SettingsChange, Resource: "settings", Name: strings.Join(changed, ","), Outcome: audit.Success, Detail: detail})
			}
		} else {
			s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r), Action: audit.SettingsChange, Resource: "settings", Name: strings.Join(sortedKeys(req.Values), ","), Outcome: audit.Success, Detail: "reset to deployment value"})
		}
		writeSettingsJSON(w, http.StatusOK, map[string]any{"restarting": false, "confirmBy": nil, "url": s.cfg.AppURL()})
		return nil
	}
	// Any write of them counts, a reset or the value they have now included: a
	// web value overrides the flags from then on.
	if !auth.IsSuperAdmin(sess) {
		var conn []string
		for _, k := range connectionKeys {
			if _, ok := req.Values[k]; ok {
				conn = append(conn, k)
			}
		}
		if len(conn) > 0 {
			s.denied(r, sess, conn)
			return errSettingsConnectionAdmin
		}
	}
	st := s.sup.Store()
	f, err := st.Load()
	if err != nil {
		return settingsErr(http.StatusInternalServerError, "settings_unreadable", "cannot read the settings file")
	}
	if f.Pending != nil {
		return errChangePending
	}
	// diff is what this request changes; it is applied to the file inside
	// Update, so a change made meanwhile (the groups API) is not overwritten.
	diff := map[string]*string{}
	next := f.Clone().Values
	for _, name := range sortedKeys(req.Values) {
		k, ok := settings.Lookup(name)
		if !ok {
			return settingsErr(http.StatusBadRequest, "unknown_setting", fmt.Sprintf("%q is not an editable setting", name))
		}
		if k.Group == settings.GroupBackup {
			// Only a super-admin changes them, in Admin > Backup, after a test.
			return settingsErr(http.StatusBadRequest, "unknown_setting", fmt.Sprintf("%q is changed in Admin > Backup (PUT /api/admin/backup/settings)", name))
		}
		v := req.Values[name]
		switch {
		case v == nil:
			delete(next, name)
			diff[name] = nil
		case !settings.ValidValueFor(name, *v):
			return settingsErr(http.StatusBadRequest, "invalid_setting", fmt.Sprintf("--%s: the value is too long or has control characters", name))
		default:
			tv := strings.TrimSpace(*v)
			next[name] = tv
			diff[name] = &tv
		}
	}

	// config.Load is the one validator: the same arguments the restart uses.
	args := append(slices.Clone(s.sup.Args()), settings.OverlayOf(next)...)
	ncfg, err := config.Load(args, s.sup.Getenv, io.Discard)
	if err != nil {
		return settingsErr(http.StatusBadRequest, "invalid_setting", err.Error())
	}
	// Compare with what the file says now, which is what the running app has
	// or is about to have; not with a config that a pending restart replaces.
	curCfg := s.cfg
	if c, err := config.Load(append(slices.Clone(s.sup.Args()), f.Overlay()...), s.sup.Getenv, io.Discard); err == nil {
		curCfg = c
	}
	// A value a flag or the environment sets is not changed here: keeping it,
	// going back to the deployment's value or removing an older web value is.
	if base := baseConfigOf(s.sup); base != nil {
		for _, name := range sortedKeys(diff) {
			if diff[name] == nil || !deploymentSetLocal(base, name) {
				continue
			}
			if nv := settings.Value(ncfg, name); nv != settings.Value(curCfg, name) && nv != settings.Value(base, name) {
				return errDeploymentSet(name, howLocal)
			}
		}
	}
	var changed, confirmKeys []string
	for _, k := range settings.Keys {
		if settings.Value(ncfg, k.Name) != settings.Value(curCfg, k.Name) {
			changed = append(changed, k.Name)
			if k.Confirm {
				confirmKeys = append(confirmKeys, k.Name)
			}
		}
	}
	if len(changed) == 0 {
		return errNothingToChange
	}
	// A group added to the allowlist can bring back a custom access row, and
	// one taken out loses its rows.
	if slices.Contains(changed, "groups") && !auth.IsSuperAdmin(sess) {
		s.denied(r, sess, changed)
		return errSettingsGroupsAdmin
	}
	if err := s.preCheck(r.Context(), ncfg, changed, next); err != nil {
		return err
	}
	if slices.Contains(changed, "groups") {
		// Check the users against the allowlist and write it under the lock
		// the groups API and the account calls hold, so that no user is given
		// a group this change removes in between.
		mu := s.svc.GroupsMu()
		mu.Lock()
		defer mu.Unlock()
		if err := s.checkGroups(r.Context(), ncfg.Groups); err != nil {
			return err
		}
	}

	var deadline time.Time
	_, err = st.Update(func(cur *settings.File) error {
		if err := s.restore.allowSettingsWrite(r.Context()); err != nil {
			return err
		}
		if cur.Pending != nil {
			return errChangePending
		}
		prev := cur.Clone().Values
		for name, v := range diff {
			if v == nil {
				delete(cur.Values, name)
			} else if k, ok := settings.Lookup(name); ok && k.Kind == settings.KindJSONList {
				cur.Values[name] = settings.Value(ncfg, name)
			} else {
				cur.Values[name] = *v
			}
		}
		if len(confirmKeys) > 0 {
			deadline = s.now().Add(settings.ConfirmWindow)
			cur.Pending = &settings.Pending{Previous: prev, Deadline: deadline, Keys: confirmKeys}
		}
		return nil
	})
	if err != nil {
		var ae *auth.Error
		if errors.As(err, &ae) {
			return ae
		}
		return settingsErr(http.StatusInternalServerError, "settings_unwritable", "cannot write the settings file")
	}
	var diffs []settings.Change
	for _, k := range changed {
		diffs = append(diffs, settings.Change{Key: k, Old: settings.Value(curCfg, k), New: settings.Value(ncfg, k)})
	}
	for _, detail := range settings.AuditDetails(diffs) {
		s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r), Action: audit.SettingsChange, Resource: "settings", Name: strings.Join(changed, ","), Outcome: audit.Success, Detail: detail})
	}
	s.sup.Restart("settings change by " + sess.Username)

	var confirmBy any
	if !deadline.IsZero() {
		confirmBy = deadline.UTC().Format(time.RFC3339)
	}
	writeSettingsJSON(w, http.StatusAccepted, map[string]any{"restarting": true, "confirmBy": confirmBy, "url": ncfg.AppURL()})
	return nil
}

func (s *settingsAPI) confirm(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if s.runtime != nil {
		return errNothingPending
	}
	if s.managed {
		return errSettingsManaged
	}
	if s.sup == nil {
		return errSettingsUnavailable
	}
	// Confirming keeps the connection as it was changed: k9w:super-admin's call.
	if p := s.sup.Pending(); p != nil && !auth.IsSuperAdmin(sess) && slices.ContainsFunc(p.Keys, func(k string) bool { return slices.Contains(connectionKeys, k) }) {
		s.denied(r, sess, p.Keys)
		return errSettingsConnectionAdmin
	}
	if err := s.restore.allowSettingsWrite(r.Context()); err != nil {
		return err
	}
	keys, err := s.sup.Store().Confirm(s.now())
	switch {
	case errors.Is(err, settings.ErrNothingPending):
		return errNothingPending
	case errors.Is(err, settings.ErrExpired):
		return errConfirmExpired
	case err != nil:
		return settingsErr(http.StatusInternalServerError, "settings_unwritable", "cannot write the settings file")
	}
	s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r), Action: audit.SettingsConfirm, Resource: "settings", Name: strings.Join(keys, ","), Outcome: audit.Success})
	writeSettingsJSON(w, http.StatusOK, map[string]any{})
	return nil
}

// checkGroups refuses an allowlist without an admin group, or without a group a
// user still has: that user could no longer act in the cluster.
func (s *settingsAPI) checkGroups(ctx context.Context, groups []string) error {
	if !slices.Contains(groups, auth.AdminGroup) {
		return settingsErr(http.StatusConflict, "groups_admin", "the allowlist must contain "+auth.AdminGroup)
	}
	users, err := s.users.List(ctx)
	if err != nil {
		return settingsErr(http.StatusServiceUnavailable, "unavailable", "cannot read the users")
	}
	used := map[string][]string{}
	for _, u := range users {
		for _, g := range u.Groups {
			if !slices.Contains(groups, g) {
				used[g] = append(used[g], u.Username)
			}
		}
	}
	if len(used) == 0 {
		return nil
	}
	names := sortedKeys(used)
	g := names[0]
	sort.Strings(used[g])
	return settingsErr(http.StatusConflict, "groups_in_use", fmt.Sprintf("group %s is still used by: %s", g, strings.Join(used[g], ", ")))
}

// preCheck tries the network keys that changed before they are saved.
//
// A kubeconfig or context that the web sets is first read as data and refused
// if the context it selects authenticates with an exec plugin or an auth
// provider (kubeconfigPolicy): building a client would run that command, before
// anything was confirmed. Such a kubeconfig works when it is given with
// --kubeconfig/--context at start. The reachability error is a class, not the
// text of the failure (which can carry paths and addresses); the detail is
// logged.
func (s *settingsAPI) preCheck(ctx context.Context, ncfg *config.Config, changed []string, web map[string]string) error {
	if slices.Contains(changed, "listen") {
		addr := ncfg.Listen
		if samePort(s.cfg.Listen, addr) {
			// The port is held by this server until the restart replaces
			// its socket: check only that the new host can be bound.
			host, _, _ := net.SplitHostPort(addr)
			addr = net.JoinHostPort(host, "0")
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return settingsErr(http.StatusBadRequest, "listen_unavailable", fmt.Sprintf("--listen %s: cannot bind: %v", ncfg.Listen, err))
		}
		_ = ln.Close()
	}
	if slices.Contains(changed, "kubeconfig") || slices.Contains(changed, "context") {
		_, webKC := web["kubeconfig"]
		_, webCtx := web["context"]
		if webKC || webCtx {
			policy := s.refuseKubeconfig
			if policy == nil {
				policy = s.kubeconfigPolicy
			}
			if err := policy(ncfg.Kubeconfig, ncfg.Context); err != nil {
				return err
			}
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		check := s.checkCluster
		if check == nil {
			check = func(ctx context.Context, c *config.Config) error {
				f, err := newFactory(c, s.version)
				if err != nil {
					return err
				}
				_, err = f.ServerVersion(ctx)
				return err
			}
		}
		if err := check(cctx, ncfg); err != nil {
			s.logWarn("settings: kubeconfig check failed", err)
			return settingsErr(http.StatusBadRequest, "cluster_unreachable", "the cluster is not reachable with this kubeconfig and context (see the server log for the reason)")
		}
	}
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// samePort reports whether two listen addresses use one port, other than "any".
func samePort(a, b string) bool {
	_, pa, errA := net.SplitHostPort(a)
	_, pb, errB := net.SplitHostPort(b)
	return errA == nil && errB == nil && pa == pb && pa != "0"
}

func (s *settingsAPI) logWarn(msg string, err error) {
	if s.log != nil {
		s.log.Warn(msg, "err", err)
	}
}

// kubeconfigPolicy is KubeconfigPolicy with the read error logged.
func (s *settingsAPI) kubeconfigPolicy(path, ctxName string) error {
	return KubeconfigPolicy(path, ctxName, s.logWarn)
}

// KubeconfigPolicy reads the kubeconfig as data (no client, no command run)
// and refuses a context that needs an external program or auth provider, or
// that does not exist. It is checked when an admin saves a kubeconfig or
// context on the web and again by the supervisor each time it builds an app
// from one, as the file may have changed since. logErr, if set, gets the
// detail of a read failure (it can carry paths).
func KubeconfigPolicy(path, ctxName string, logErr func(msg string, err error)) error {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if path != "" {
		rules.ExplicitPath = path
	}
	raw, err := rules.Load()
	if err != nil {
		if logErr != nil {
			logErr("settings: reading the kubeconfig", err)
		}
		return settingsErr(http.StatusBadRequest, "kubeconfig_unusable", "the kubeconfig cannot be read (see the server log for the reason)")
	}
	name := ctxName
	if name == "" {
		name = raw.CurrentContext
	}
	c := raw.Contexts[name]
	if c == nil {
		return settingsErr(http.StatusBadRequest, "kubeconfig_unusable", "the kubeconfig has no such context")
	}
	if a := raw.AuthInfos[c.AuthInfo]; a != nil && (a.Exec != nil || a.AuthProvider != nil) {
		return settingsErr(http.StatusBadRequest, "kubeconfig_refused", "this context signs in with an external command or an auth provider; such a kubeconfig can only be given with --kubeconfig and --context when k9w starts, not set here")
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var filepathAbs = filepath.Abs

func absPath(p string) string {
	if a, err := filepathAbs(p); err == nil {
		return a
	}
	return p
}

func writeSettingsJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
