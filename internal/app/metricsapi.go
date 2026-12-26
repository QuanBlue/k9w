package app

// The metrics source of a cluster and the defaults of the sizing report, in
// Admin > Clusters (internal/metricsrc). The secret of a source goes in and never
// comes out: no answer, audit line or log line carries it, nor the URL.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts/ampull"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

// maxMetricsBody bounds a source request: a CA bundle with headroom.
const maxMetricsBody = 128 << 10

// trafficDetectTimeout bounds how long GET /api/admin/clusters/{id}/traffic
// waits when probing the cluster's metrics source for traffic map series.
var trafficDetectTimeout = 5 * time.Second

// TrafficDetection is the result of probing a cluster's metrics source for
// traffic map series and Kubernetes workload labels.
type TrafficDetection struct {
	OTel   bool   `json:"otel"`
	OBI    bool   `json:"obi"`
	Labels bool   `json:"labels"`
	Error  string `json:"error,omitempty"`
}

// metricsAPI serves /api/admin/clusters/{id}/metrics and
// /api/admin/rightsizing/settings.
type metricsAPI struct {
	src   *metricsrc.Sources
	reg   *clusters.Registry
	svc   *auth.Service
	audit audit.Auditor
	now   func() time.Time
	log   *slog.Logger
	// limit bounds how often one admin makes k9w connect to a metrics server
	// (test, save): netLimitPerMinute a minute. Nil: no limit.
	limit *netLimiter
	// detectLimit bounds traffic map detection probes separately from limit so
	// opening ClusterEditModal does not starve metrics source tests. Nil falls
	// back to limit.
	detectLimit *netLimiter
	// deployOn is the deployment's default of the right-sizing switch.
	deployOn         bool
	deploySecurityOn bool
	// deployTrafficOn is the deployment's default of the traffic map switch.
	deployTrafficOn bool
	// deployTrafficSource is the deployment's default traffic map source
	// ("auto", "otel", or "obi").
	deployTrafficSource string
	// deployTrafficSourceSet reports whether the deployment explicitly set
	// trafficMap.source / --traffic-map-source (locks source in the console).
	deployTrafficSourceSet bool
	// detectTraffic probes the cluster's metrics source for traffic map series.
	// Nil until wired to internal/traffic.Detect at merge.
	detectTraffic func(ctx context.Context, cluster string) (*TrafficDetection, error)
	inCluster     bool
	ai            *ai.Service
	aiOn          func() bool
	// pull is the alerts pull whose status is shown; nil: none.
	pull *ampull.Puller
}

// A super-admin sets, clears and tests the source of a cluster (an outbound URL k9w
// connects to is SSRF-like: the same rule as a cluster's server address; a change
// needs the second-factor step-up). The k9w cluster admin of a cluster may only
// see whether it has a source and of which kind, without the address. The defaults
// of the report are for super-admins.
func (m *metricsAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/clusters/{id}/metrics", m.svc.Scoped(false, m.get))
	adm.Handle("PUT /api/admin/clusters/{id}/metrics", m.svc.AdminOnlyBody(maxMetricsBody, m.put))
	adm.Handle("DELETE /api/admin/clusters/{id}/metrics", m.svc.AdminOnly(true, m.clear))
	adm.Handle("POST /api/admin/clusters/{id}/metrics/test", m.svc.AdminOnlyBody(maxMetricsBody, m.test))
	adm.Handle("GET /api/admin/rightsizing/settings", m.svc.AdminOnly(false, m.getSettings))
	adm.Handle("PUT /api/admin/rightsizing/settings", m.svc.AdminOnlyBody(maxMetricsBody, m.putSettings))
	adm.Handle("PUT /api/admin/rightsizing/enabled", m.svc.AdminOnlyBody(maxMetricsBody, m.putEnabled))
	adm.Handle("GET /api/admin/clusters/{id}/rightsizing", m.svc.AdminOnly(false, m.getClusterRightSizing))
	adm.Handle("PUT /api/admin/clusters/{id}/rightsizing", m.svc.AdminOnlyBody(maxMetricsBody, m.putClusterRightSizing))
	adm.Handle("GET /api/admin/clusters/{id}/security", m.svc.AdminOnly(false, m.getClusterSecurity))
	adm.Handle("PUT /api/admin/clusters/{id}/security", m.svc.AdminOnlyBody(maxMetricsBody, m.putClusterSecurity))
	adm.Handle("GET /api/admin/clusters/{id}/traffic", m.svc.AdminOnly(false, m.getClusterTraffic))
	adm.Handle("PUT /api/admin/clusters/{id}/traffic", m.svc.AdminOnlyBody(maxMetricsBody, m.putClusterTraffic))
	adm.Handle("GET /api/admin/clusters/{id}/alerts/pull", m.svc.Scoped(false, m.getAlertsPull))
	adm.Handle("PUT /api/admin/clusters/{id}/alerts/pull", m.svc.AdminOnlyBody(maxMetricsBody, m.putAlertsPull))
	adm.Handle("GET /api/admin/clusters/{id}/ai", m.svc.AdminOnly(false, m.getClusterAI))
	adm.Handle("PUT /api/admin/clusters/{id}/ai", m.svc.AdminOnlyBody(maxMetricsBody, m.putClusterAI))
}

// helmManagedFieldErr refuses a console write that would change a value the
// deployment sets (a Helm value in a cluster; a flag or a config file outside
// one): such a value is changed where it is set, never overridden in the console.
func helmManagedFieldErr(what, helmKey, localSource string, inCluster bool) *auth.Error {
	how := "change " + localSource + " and restart k9w"
	if inCluster {
		how = "change it with helm upgrade --set " + helmKey
	}
	return &auth.Error{Status: http.StatusConflict, Code: "helm_managed", Message: what + " is set by the deployment: " + how}
}

func (m *metricsAPI) refund(sess auth.Session) {
	if m.limit != nil {
		m.limit.refund(sess.Username)
	}
}

func (m *metricsAPI) throttle(sess auth.Session) error {
	if m.limit == nil {
		return nil
	}
	wait, ok := m.limit.allow(sess.Username, m.now())
	if ok {
		return nil
	}
	secs := int((wait + time.Second - 1) / time.Second)
	return &auth.Error{
		Status: http.StatusTooManyRequests, Code: "rate_limited", RetryAfter: wait,
		Message: "too many connection attempts (" + strconv.Itoa(netLimitPerMinute) + " a minute per administrator); try again in " + strconv.Itoa(secs) + " s",
	}
}

// target checks the cluster of the path: it exists and the caller administers it.
func (m *metricsAPI) target(r *http.Request) (string, error) {
	id := r.PathValue("id")
	if !auth.ScopeOf(r).Has(id) {
		return id, errNotYours
	}
	if _, err := m.reg.AdminGet(id); err != nil {
		return id, m.fail(err)
	}
	return id, nil
}

func (m *metricsAPI) fail(err error) *auth.Error {
	switch {
	case errors.Is(err, clusters.ErrUnknown):
		return &auth.Error{Status: http.StatusNotFound, Code: "unknown_cluster", Message: "unknown cluster"}
	case errors.Is(err, metricsrc.ErrNoStore):
		return &auth.Error{Status: http.StatusNotImplemented, Code: "metrics_unavailable", Message: "metrics sources cannot be saved here: there is no clusters store"}
	case errors.Is(err, metricsrc.ErrNoSource):
		return &auth.Error{Status: http.StatusConflict, Code: "no_metrics_source", Message: "this cluster has no metrics source"}
	case errors.Is(err, metricsrc.ErrInvalid):
		// The messages name a field and never carry a secret or the URL.
		return &auth.Error{Status: http.StatusBadRequest, Code: "invalid_metrics_source", Message: err.Error()}
	case errors.Is(err, store.ErrFull):
		return &auth.Error{Status: http.StatusInsufficientStorage, Code: "state_full", Message: "the clusters store is full (Secret k9w-clusters holds 1 MiB)"}
	case errors.Is(err, store.ErrConflict):
		return &auth.Error{Status: http.StatusConflict, Code: "store_conflict", Message: "the sources were changed at the same time; try again"}
	}
	m.log.Error("metrics sources", "err", err)
	return &auth.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "cannot read or write the metrics sources"}
}

func (m *metricsAPI) record(r *http.Request, sess auth.Session, action audit.Action, resource, name string, err error, detail string) {
	o := audit.Success
	if err != nil {
		o, detail = audit.Failure, ""
		var ae *auth.Error
		if errors.As(err, &ae) && ae.Code == auth.ErrClusterAdminRequired.Code {
			o, detail = audit.Denied, "reason="+auth.ErrClusterAdminRequired.Code
		}
	}
	m.audit.Record(audit.Event{
		Time: m.now(), User: sess.Username, SourceIP: m.svc.ClientIP(r), Action: action,
		Resource: resource, Name: name, Outcome: o, Detail: detail,
	})
}

func (m *metricsAPI) get(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		return err
	}
	v, err := m.src.View(r.Context(), id)
	if err != nil {
		return m.fail(err)
	}
	if !auth.ScopeOf(r).Super {
		v = hideConnection(v)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

// hideConnection is what a cluster admin sees of a source: that there is one and
// of which kind, not where it is or how k9w signs in.
func hideConnection(v metricsrc.View) metricsrc.View {
	if o := v.Override; o != nil {
		v.Override = &metricsrc.ConfigView{
			Config:    metricsrc.Config{Kind: o.Kind, AuthType: o.AuthType},
			UpdatedAt: o.UpdatedAt, By: o.By,
		}
	}
	if v.Default != nil {
		v.Default = &metricsrc.DefaultInfo{Kind: v.Default.Kind}
	}
	return v
}

func (m *metricsAPI) put(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		if errors.Is(err, errNotYours) {
			m.record(r, sess, audit.MetricsSource, "clusters", auditName(id), err, "")
		}
		return err
	}
	if err := m.throttle(sess); err != nil {
		return err
	}
	var in metricsrc.PutInput
	if err := decodeBody(r, &in); err != nil {
		m.refund(sess)
		return err
	}
	v, err := m.src.Put(r.Context(), id, in, sess.Username)
	if err != nil {
		if errors.Is(err, metricsrc.ErrInvalid) {
			m.refund(sess)
		}
		if errors.Is(err, metricsrc.ErrDeploymentManaged) {
			m.refund(sess)
			e := helmManagedFieldErr("The metrics source of this cluster", "metrics.clusters."+id, "--metrics-config", m.inCluster)
			m.record(r, sess, audit.MetricsSource, "clusters", auditName(id), e, "")
			return e
		}
		m.record(r, sess, audit.MetricsSource, "clusters", auditName(id), err, "")
		return m.fail(err)
	}
	// The detail says what was set and whether a secret came with it, never
	// the URL or the secret.
	secret := "none"
	switch {
	case in.AuthType != metricsrc.AuthNone && in.AuthType != "" && in.Secret != nil && *in.Secret != "":
		secret = "set"
	case in.AuthType != metricsrc.AuthNone && in.AuthType != "":
		secret = "kept"
	}
	m.record(r, sess, audit.MetricsSource, "clusters", auditName(id), nil, fmt.Sprintf("set kind=%s auth=%s secret=%s", v.Override.Kind, v.Override.AuthType, secret))
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func (m *metricsAPI) clear(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		if errors.Is(err, errNotYours) {
			m.record(r, sess, audit.MetricsSource, "clusters", auditName(id), err, "")
		}
		return err
	}
	if err := m.src.Clear(r.Context(), id); err != nil {
		m.record(r, sess, audit.MetricsSource, "clusters", auditName(id), err, "")
		return m.fail(err)
	}
	m.record(r, sess, audit.MetricsSource, "clusters", auditName(id), nil, "cleared")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// test runs a test of the source in use, or of the one in the body (saved or
// not). It connects to an address the admin chose, so it is rate-limited.
func (m *metricsAPI) test(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		if errors.Is(err, errNotYours) {
			m.record(r, sess, audit.MetricsSourceTest, "clusters", auditName(id), err, "")
		}
		return err
	}
	if err := m.throttle(sess); err != nil {
		return err
	}
	var in metricsrc.TestInput
	if r.ContentLength != 0 {
		if err := decodeBody(r, &in); err != nil {
			m.refund(sess)
			return err
		}
	}
	res, err := m.src.Test(r.Context(), id, in)
	if err != nil {
		if errors.Is(err, metricsrc.ErrInvalid) || errors.Is(err, metricsrc.ErrNoSource) {
			m.refund(sess)
		}
		m.record(r, sess, audit.MetricsSourceTest, "clusters", auditName(id), err, "")
		return m.fail(err)
	}
	which := "stored"
	if in.Config != nil {
		which = "typed"
	}
	m.record(r, sess, audit.MetricsSourceTest, "clusters", auditName(id), nil, fmt.Sprintf("ok=%t source=%s", res.OK, which))
	writeSettingsJSON(w, http.StatusOK, res)
	return nil
}

// settingsView is the defaults of the report: what the admin set and what the
// report uses now.
type settingsView struct {
	Settings  rightsizing.Settings `json:"settings"`
	Effective effectiveSettings    `json:"effective"`
	Writable  bool                 `json:"writable"`
	// Enabled is whether right-sizing is on now; EnabledSource says who decided
	// ("web": the switch, "deployment": --rightsizing / rightsizing.enabled).
	Enabled           bool   `json:"enabled"`
	EnabledSource     string `json:"enabledSource"`
	DeploymentEnabled bool   `json:"deploymentEnabled"`
}

// effectiveSettings are the numbers a report uses with nothing asked.
type effectiveSettings struct {
	HeadroomPercent   int `json:"headroomPercent"`
	HorizonDays       int `json:"horizonDays"`
	PVCStepGiB        int `json:"pvcStepGiB"`
	PVCStepLargeGiB   int `json:"pvcStepLargeGiB"`
	TargetUtilPercent int `json:"targetUtilisationPercent"`
}

func effective(p rightsizing.Params) effectiveSettings {
	const gib = 1 << 30
	return effectiveSettings{
		HeadroomPercent: int(p.Headroom*100 + 0.5), HorizonDays: p.HorizonDays,
		PVCStepGiB: int(p.PVCStep / gib), PVCStepLargeGiB: int(p.PVCStepLarge / gib),
		TargetUtilPercent: int(p.Target*100 + 0.5),
	}
}

func (m *metricsAPI) viewSettings(ctx context.Context) (settingsView, error) {
	st, err := m.src.Settings(ctx)
	if err != nil {
		return settingsView{}, err
	}
	v := settingsView{Settings: st, Effective: effective(st.Params()), Writable: m.src.Writable(), Enabled: m.deployOn, EnabledSource: "deployment", DeploymentEnabled: m.deployOn}
	if st.Enabled != nil {
		v.Enabled, v.EnabledSource = *st.Enabled, "web"
	}
	return v, nil
}

func (m *metricsAPI) getSettings(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	v, err := m.viewSettings(r.Context())
	if err != nil {
		return m.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func (m *metricsAPI) putSettings(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	var in rightsizing.Settings
	if err := decodeBody(r, &in); err != nil {
		return err
	}
	st, err := m.src.PutSettings(r.Context(), in)
	if err != nil {
		m.record(r, sess, audit.SizingSettings, "rightsizing", "", err, "")
		return m.fail(err)
	}
	e := effective(st.Params())
	m.record(r, sess, audit.SizingSettings, "rightsizing", "", nil,
		fmt.Sprintf("headroom=%d horizon=%d step=%d/%d target=%d", e.HeadroomPercent, e.HorizonDays, e.PVCStepGiB, e.PVCStepLargeGiB, e.TargetUtilPercent))
	v, err := m.viewSettings(r.Context())
	if err != nil {
		return m.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

// putEnabled switches right-sizing on or off for every replica, without a restart.
func (m *metricsAPI) putEnabled(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeBody(r, &in); err != nil {
		return err
	}
	if in.Enabled == nil {
		return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "enabled: true or false"}
	}
	if m.deployOn && !*in.Enabled {
		cur, err := m.viewSettings(r.Context())
		if err != nil {
			return m.fail(err)
		}
		if cur.Enabled {
			e := helmManagedFieldErr("Right-sizing", "rightsizing.enabled", "the --rightsizing flag", m.inCluster)
			m.record(r, sess, audit.RightSizingSwitch, "rightsizing", "", e, "")
			return e
		}
	}
	if err := m.src.SetEnabledWithDefault(r.Context(), *in.Enabled, m.deployOn); err != nil {
		m.record(r, sess, audit.RightSizingSwitch, "rightsizing", "", err, "")
		return m.fail(err)
	}
	on := "off"
	if *in.Enabled {
		on = "on"
	}
	m.record(r, sess, audit.RightSizingSwitch, "rightsizing", "", nil, "enabled="+on)
	v, err := m.viewSettings(r.Context())
	if err != nil {
		return m.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

type clusterRightSizingView struct {
	Cluster           string `json:"cluster"`
	Enabled           bool   `json:"enabled"`
	EnabledSource     string `json:"enabledSource"`
	DeploymentEnabled bool   `json:"deploymentEnabled"`
	Writable          bool   `json:"writable"`
	HelmWarning       string `json:"helmWarning,omitempty"`
}

func (m *metricsAPI) clusterRightSizingView(ctx context.Context, cluster string) (clusterRightSizingView, error) {
	enabled, src := m.deployOn, "deployment"
	on, set, err := m.src.ClusterRightSizingWithError(ctx, cluster)
	if err != nil && !errors.Is(err, metricsrc.ErrCorrupt) {
		return clusterRightSizingView{}, err
	}
	if set {
		enabled, src = on, "web"
	}
	var helmWarn string
	if m.inCluster && (cluster == "" || cluster == clusters.DefaultID) && enabled && !m.deployOn {
		helmWarn = "Right-sizing is enabled in the console while Helm has rightsizing.enabled=false. Without a Prometheus/VictoriaMetrics metrics source, the primary cluster lacks the metrics-server RBAC ClusterRole until you run helm upgrade --set rightsizing.enabled=true."
	}
	return clusterRightSizingView{
		Cluster:           cluster,
		Enabled:           enabled,
		EnabledSource:     src,
		DeploymentEnabled: m.deployOn,
		Writable:          m.src.Writable(),
		HelmWarning:       helmWarn,
	}, nil
}

func (m *metricsAPI) getClusterRightSizing(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		return err
	}
	v, err := m.clusterRightSizingView(r.Context(), id)
	if err != nil {
		return m.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func (m *metricsAPI) putClusterRightSizing(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		return err
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeBody(r, &in); err != nil {
		return err
	}
	if in.Enabled == nil {
		return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "enabled: true or false"}
	}
	// The deployment turns right-sizing on (rightsizing.enabled / --rightsizing):
	// the console does not switch it off. The value in effect stays writable.
	if m.deployOn && !*in.Enabled {
		cur, err := m.clusterRightSizingView(r.Context(), id)
		if err != nil {
			return m.fail(err)
		}
		if cur.Enabled {
			e := helmManagedFieldErr("Right-sizing", "rightsizing.enabled", "the --rightsizing flag", m.inCluster)
			m.record(r, sess, audit.RightSizingSwitch, "clusters", auditName(id), e, "")
			return e
		}
	}
	if err := m.src.SetClusterRightSizing(r.Context(), id, *in.Enabled, m.deployOn); err != nil {
		m.record(r, sess, audit.RightSizingSwitch, "clusters", auditName(id), err, "")
		return m.fail(err)
	}
	on := "off"
	if *in.Enabled {
		on = "on"
	}
	m.record(r, sess, audit.RightSizingSwitch, "clusters", auditName(id), nil, "enabled="+on)
	v, err := m.clusterRightSizingView(r.Context(), id)
	if err != nil {
		return m.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func trafficSourceHelmSet(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	if cfg.TrafficMap.Source != "" && cfg.TrafficMap.Source != config.DefaultTrafficMapSource {
		return true
	}
	src := cfg.Sources["traffic-map-source"]
	return src == "flag" || src == "env"
}

type clusterTrafficView struct {
	Cluster           string            `json:"cluster"`
	Enabled           bool              `json:"enabled"`
	EnabledSource     string            `json:"enabledSource"`
	DeploymentEnabled bool              `json:"deploymentEnabled"`
	Writable          bool              `json:"writable"`
	Source            string            `json:"source"`
	SourceSource      string            `json:"sourceSource"`
	DeploymentSource  string            `json:"deploymentSource"`
	HelmSource        bool              `json:"helmSource"`
	Detected          *TrafficDetection `json:"detected,omitempty"`
}

func (m *metricsAPI) deployTrafficSourceOrDefault() string {
	if config.ValidTrafficMapSource(m.deployTrafficSource) {
		return m.deployTrafficSource
	}
	return config.DefaultTrafficMapSource
}

func (m *metricsAPI) allowDetect(sess auth.Session) bool {
	lim := m.detectLimit
	if lim == nil {
		lim = m.limit
	}
	if lim == nil {
		return true
	}
	_, ok := lim.allow(sess.Username, m.now())
	return ok
}

// sanitizeTrafficDetectError maps probe errors to fixed safe messages so a
// source URL, host, IP, header or secret can never leak into the API response.
func sanitizeTrafficDetectError(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "metrics source timed out"
	case errors.Is(err, context.Canceled):
		return "detection cancelled"
	case errors.Is(err, metricsrc.ErrNoSource):
		return "no metrics source configured"
	default:
		return "metrics source could not be reached"
	}
}

func sanitizeTrafficDetection(det *TrafficDetection, err error) *TrafficDetection {
	if err != nil {
		out := TrafficDetection{Error: sanitizeTrafficDetectError(err)}
		if det != nil {
			out.OTel, out.OBI, out.Labels = det.OTel, det.OBI, det.Labels
		}
		return &out
	}
	if det == nil {
		return nil
	}
	out := *det
	if out.Error != "" {
		low := strings.ToLower(out.Error)
		if len(out.Error) > 120 ||
			strings.ContainsAny(out.Error, "\r\n@") ||
			strings.Contains(low, "://") ||
			strings.Contains(low, "bearer") ||
			strings.Contains(low, "basic") ||
			strings.Contains(low, "authorization") ||
			strings.Contains(low, "secret") ||
			strings.Contains(low, "token") ||
			strings.Contains(low, "password") {
			out.Error = "metrics source could not be reached"
		}
	}
	return &out
}

func (m *metricsAPI) clusterTrafficView(ctx context.Context, cluster string, sess *auth.Session, probe bool) (clusterTrafficView, error) {
	deploySrc := m.deployTrafficSourceOrDefault()
	enabled, enabledSource := m.deployTrafficOn, "deployment"
	source, sourceSource := deploySrc, "deployment"
	rec, err := m.src.ClusterTrafficMapWithError(ctx, cluster)
	if err != nil && !errors.Is(err, metricsrc.ErrCorrupt) {
		return clusterTrafficView{}, err
	}
	if rec.Enabled != nil {
		enabled, enabledSource = *rec.Enabled, "web"
	}
	if rec.Source != "" && config.ValidTrafficMapSource(rec.Source) {
		source, sourceSource = rec.Source, "web"
	}
	v := clusterTrafficView{
		Cluster:           cluster,
		Enabled:           enabled,
		EnabledSource:     enabledSource,
		DeploymentEnabled: m.deployTrafficOn,
		Writable:          m.src.Writable(),
		Source:            source,
		SourceSource:      sourceSource,
		DeploymentSource:  deploySrc,
		HelmSource:        m.deployTrafficSourceSet,
	}
	if probe && m.detectTraffic != nil {
		if sess != nil && !m.allowDetect(*sess) {
			v.Detected = &TrafficDetection{Error: "too many detection attempts; try again shortly"}
		} else {
			dctx, cancel := context.WithTimeout(ctx, trafficDetectTimeout)
			det, derr := m.detectTraffic(dctx, cluster)
			cancel()
			if derr != nil && m.log != nil {
				m.log.Warn("traffic map detection failed", "cluster", cluster, "reason", sanitizeTrafficDetectError(derr))
			}
			v.Detected = sanitizeTrafficDetection(det, derr)
		}
	}
	return v, nil
}

func (m *metricsAPI) getClusterTraffic(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		return err
	}
	v, err := m.clusterTrafficView(r.Context(), id, &sess, true)
	if err != nil {
		return m.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func (m *metricsAPI) putClusterTraffic(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		return err
	}
	var in struct {
		Enabled *bool   `json:"enabled"`
		Source  *string `json:"source"`
	}
	if err := decodeBody(r, &in); err != nil {
		return err
	}
	if in.Enabled == nil && in.Source == nil {
		return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "enabled or source is required"}
	}
	if in.Source != nil {
		clean := strings.TrimSpace(*in.Source)
		if !config.ValidTrafficMapSource(clean) {
			return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "source: must be auto, otel, or obi"}
		}
		in.Source = &clean
	}
	cur, err := m.clusterTrafficView(r.Context(), id, nil, false)
	if err != nil {
		return m.fail(err)
	}
	if in.Enabled != nil && m.deployTrafficOn && !*in.Enabled && cur.Enabled {
		e := helmManagedFieldErr("Traffic map", "trafficMap.enabled", "the --traffic-map flag", m.inCluster)
		m.record(r, sess, audit.TrafficMapSwitch, "clusters", auditName(id), e, "")
		return e
	}
	deploySrc := m.deployTrafficSourceOrDefault()
	if in.Source != nil && m.deployTrafficSourceSet && *in.Source != deploySrc && *in.Source != cur.Source {
		e := helmManagedFieldErr("Traffic map source", "trafficMap.source", "the --traffic-map-source flag", m.inCluster)
		m.record(r, sess, audit.TrafficMapSwitch, "clusters", auditName(id), e, "")
		return e
	}
	if err := m.src.SetClusterTrafficMap(r.Context(), id, in.Enabled, in.Source, m.deployTrafficOn, deploySrc); err != nil {
		m.record(r, sess, audit.TrafficMapSwitch, "clusters", auditName(id), err, "")
		return m.fail(err)
	}
	v, err := m.clusterTrafficView(r.Context(), id, nil, false)
	if err != nil {
		return m.fail(err)
	}
	on := "off"
	if v.Enabled {
		on = "on"
	}
	m.record(r, sess, audit.TrafficMapSwitch, "clusters", auditName(id), nil, fmt.Sprintf("enabled=%s source=%s", on, v.Source))
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

type clusterAIView struct {
	Cluster         string         `json:"cluster"`
	Mode            string         `json:"mode"`
	Models          []string       `json:"models"`
	AvailableModels []ai.ModelInfo `json:"availableModels"`
	AIEnabled       bool           `json:"aiEnabled"`
	Writable        bool           `json:"writable"`
}

func (m *metricsAPI) clusterAIView(ctx context.Context, cluster string) (clusterAIView, error) {
	p, err := m.src.ClusterAIWithError(ctx, cluster)
	if err != nil && !errors.Is(err, metricsrc.ErrCorrupt) {
		return clusterAIView{}, err
	}
	models := p.Models
	if models == nil {
		models = []string{}
	}
	avail := []ai.ModelInfo{}
	if m.ai != nil {
		avail = m.ai.ConfiguredModels()
	}
	aiOn := m.ai != nil
	if m.aiOn != nil {
		aiOn = aiOn && m.aiOn()
	}
	return clusterAIView{
		Cluster:         cluster,
		Mode:            p.Mode,
		Models:          models,
		AvailableModels: avail,
		AIEnabled:       aiOn,
		Writable:        m.src.Writable(),
	}, nil
}

func (m *metricsAPI) getClusterAI(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		return err
	}
	v, err := m.clusterAIView(r.Context(), id)
	if err != nil {
		return m.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func (m *metricsAPI) putClusterAI(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		return err
	}
	var in metricsrc.ClusterAIPolicy
	if err := decodeBody(r, &in); err != nil {
		return err
	}
	if in.Mode == metricsrc.AIModeSelected && m.ai != nil {
		known := map[string]bool{}
		for _, mod := range m.ai.ConfiguredModels() {
			known[mod.Ref] = true
		}
		for _, ref := range in.Models {
			if !known[ref] {
				return &auth.Error{Status: http.StatusBadRequest, Code: "invalid_metrics_source", Message: fmt.Sprintf("models: %q is not a configured model", ref)}
			}
		}
	}
	saved, err := m.src.PutClusterAI(r.Context(), id, in, sess.Username)
	if err != nil {
		m.record(r, sess, audit.ClusterAISettings, "clusters", auditName(id), err, "")
		return m.fail(err)
	}
	if m.ai != nil {
		m.ai.StopClusterTurns(id)
	}
	detail := "mode=" + saved.Mode
	if saved.Mode == metricsrc.AIModeSelected {
		detail += fmt.Sprintf(" count=%d", len(saved.Models))
	}
	m.record(r, sess, audit.ClusterAISettings, "clusters", auditName(id), nil, detail)
	v, err := m.clusterAIView(r.Context(), id)
	if err != nil {
		return m.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}
