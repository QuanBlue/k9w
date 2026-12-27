package app

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

// SecurityCheckEngine supplies the scan, endpoint probes, image data, and advice.
type SecurityCheckEngine struct {
	Scan           func(context.Context, secscan.Input) (secscan.Result, error)
	DirectProber   func() secscan.Prober
	ProxyProber    func(rest.Interface) secscan.Prober
	Images         func(secscan.Reader) secscan.ImageSource
	WriteImageList func(context.Context, string, []string) error
	Advice         func(string) secscan.Advice
}

type securityReader struct{ client rest.Interface }

func (s securityReader) Get(ctx context.Context, path string, query url.Values) ([]byte, error) {
	req := s.client.Get().AbsPath(path)
	for key, vals := range query {
		for _, v := range vals {
			req.Param(key, v)
		}
	}
	return req.Do(ctx).Raw()
}

func (a *App) securityOn(ctx context.Context, cfg *config.Config, cluster string, fresh bool) bool {
	rec, err := a.sources.ClusterSecurity(ctx, cluster, fresh)
	if err != nil {
		return false
	}
	if cfg.Features.Security || rec.Enabled == nil {
		return cfg.Features.Security
	}
	return *rec.Enabled
}

func (a *App) securityScheduleVisible(ctx context.Context, cfg *config.Config) bool {
	if cfg.Features.Security {
		return true
	}
	return slices.ContainsFunc(a.Clusters.Known(), func(c clusters.Info) bool {
		return a.securityOn(ctx, cfg, c.ID, false)
	})
}

func (a *App) newSecurityCheck(ctx context.Context, cfg *config.Config, d Deps, dataDir string, own []netip.Addr, now func() time.Time, log *slog.Logger, aud audit.Auditor) *secscan.Service {
	var key []byte
	if a.keys != nil {
		key = a.keys.Conv
	}
	engine := securityCheckGlue(cfg, d, dataDir, own, log)
	if d.SecurityCheckEngine != nil {
		engine = *d.SecurityCheckEngine
	}
	var scan func(context.Context, string) (secscan.Result, error)
	if engine.Scan != nil {
		scan = a.securityScan(cfg, engine, now)
	}
	schedule := cfg.SecurityCheck.Schedule
	if a.runtime != nil {
		schedule = a.runtime.Effective().SecurityCheck.Schedule
	}
	return secscan.NewService(ctx, secscan.ServiceOptions{
		Backend: securityStateBackend(cfg, d, dataDir, log), Key: key, Now: now, Logger: log,
		Schedule: schedule,
		Clusters: func() []string {
			var ids []string
			for _, c := range a.Clusters.Known() {
				ids = append(ids, c.ID)
			}
			return ids
		},
		Enabled: func(ctx context.Context, cluster string) bool { return a.securityOn(ctx, cfg, cluster, true) },
		Scan:    scan, Advice: engine.Advice,
		Audit: func(ev secscan.ScanEvent) {
			ip, _ := netip.ParseAddr(ev.Trigger.SourceIP)
			outcome, phase := audit.Success, "end"
			if ev.Started {
				outcome, phase = audit.Started, "start"
			} else if !ev.OK {
				outcome = audit.Failure
			}
			aud.Record(audit.Event{Time: now(), User: ev.Trigger.User, Account: ev.Trigger.Account,
				SourceIP: ip, Action: audit.SecurityScan, Resource: "security", Name: ev.Cluster,
				Cluster: ev.Cluster, Outcome: outcome,
				Detail: fmt.Sprintf("phase=%s findings=%d gaps=%d truncated=%d cluster=%s", phase, ev.Findings, ev.Gaps, ev.Dropped, ev.Cluster)})
		},
		Critical: a.securityAlerts,
	})
}

func securityStateBackend(cfg *config.Config, d Deps, dataDir string, log *slog.Logger) store.Backend {
	switch {
	case d.SecurityCheckBackend != nil:
		return d.guard.wrap(d.SecurityCheckBackend)
	case cfg.Dev || d.UsersBackend != nil:
		return store.NewMemoryBackend()
	case cfg.Mode == config.ModeInCluster:
		return d.guard.wrap(&securityBackend{name: store.SecuritySecretName, log: log})
	case dataDir != "":
		return d.guard.wrap(store.NewFileBackend(filepath.Join(dataDir, secscan.FileName)))
	default:
		return store.NewMemoryBackend()
	}
}

// securityBackend builds the Secret client only on use. A missing Secret
// never falls back to a process-local lease.
type securityBackend struct {
	name string
	log  *slog.Logger
}

func (s *securityBackend) Load(ctx context.Context) (store.Snapshot, error) {
	b, err := inClusterSecretBackend("", s.name)
	if err != nil {
		s.log.Warn("cannot open a security check Secret", "secret", s.name)
		return store.Snapshot{}, err
	}
	return b.Load(ctx)
}

func (s *securityBackend) Save(ctx context.Context, snap store.Snapshot, data map[string][]byte) error {
	b, err := inClusterSecretBackend("", s.name)
	if err != nil {
		return err
	}
	return b.Save(ctx, snap, data)
}

func (a *App) securityScan(cfg *config.Config, e SecurityCheckEngine, now func() time.Time) func(context.Context, string) (secscan.Result, error) {
	skip := slices.Clone(cfg.SecurityCheck.SkipNamespaces)
	if cfg.Mode == config.ModeInCluster {
		if own := cmp.Or(config.OwnNamespace(os.Getenv), cfg.ReleaseNamespace); own != "" {
			skip = append(skip, own)
		}
	}
	return func(ctx context.Context, cluster string) (secscan.Result, error) {
		cs, err := clusterClientset(a.Clusters, cluster)
		if err != nil {
			return secscan.Result{}, err
		}
		api := cs.Discovery().RESTClient()
		input := secscan.Input{Cluster: cluster, Reader: securityReader{api}, Now: now().UTC(), SkipNamespaces: skip}
		if cfg.SecurityCheck.Probe {
			switch {
			case cluster == clusters.DefaultID && e.DirectProber != nil:
				input.Prober = e.DirectProber()
			case e.ProxyProber != nil:
				input.Prober = e.ProxyProber(api)
			}
		}
		if e.Images != nil {
			input.Images = e.Images(input.Reader)
		}
		result, err := e.Scan(ctx, input)
		if err != nil {
			return result, err
		}
		if input.Prober != nil {
			for _, ns := range skip {
				result.Gaps = append(result.Gaps, secscan.Gap{Category: secscan.CategoryEndpoint, Code: "namespace_skipped",
					Text: "Endpoint checks are skipped in this namespace.", Object: &secscan.ObjectRef{Kind: "Namespace", Name: ns}})
			}
		}
		if e.WriteImageList != nil {
			if err := e.WriteImageList(ctx, cluster, result.ImageRefs); err != nil {
				result.Gaps = append(result.Gaps, secscan.Gap{Category: secscan.CategoryImage, Code: "image_list_unavailable", Text: "the scanner image list could not be updated"})
			}
		}
		return result, err
	}
}

func (a *App) securityAlerts(cluster string, first bool, findings []secscan.Finding) {
	if a.alerts == nil {
		return
	}
	events := make([]alerts.Event, 0, len(findings))
	for _, f := range findings {
		events = append(events, alerts.Event{Kind: alerts.KindSecurityFinding, Namespace: f.Object.Namespace,
			Name: f.Object.Name, FindingID: f.ID, Detail: string(f.Severity) + " " + string(f.Category) + " finding"})
	}
	if first {
		ctx, cancel := context.WithTimeout(context.Background(), startupTimeout)
		defer cancel()
		a.alerts.NotifySecuritySummary(ctx, cluster, events)
		return
	}
	for _, e := range events {
		a.alerts.Notify(cluster, e)
	}
}

type clusterSecurityView struct {
	Cluster           string `json:"cluster"`
	Enabled           bool   `json:"enabled"`
	EnabledSource     string `json:"enabledSource"`
	DeploymentEnabled bool   `json:"deploymentEnabled"`
	Writable          bool   `json:"writable"`
	HelmEnabled       bool   `json:"helmEnabled"`
}

func (m *metricsAPI) clusterSecurityView(ctx context.Context, cluster string) clusterSecurityView {
	rec, err := m.src.ClusterSecurity(ctx, cluster, true)
	v := clusterSecurityView{Cluster: cluster, DeploymentEnabled: m.deploySecurityOn, HelmEnabled: m.deploySecurityOn,
		Writable: m.src.Writable(), EnabledSource: "deployment", Enabled: m.deploySecurityOn}
	switch {
	case err != nil:
		v.Enabled, v.EnabledSource = false, "unavailable"
	case rec.Enabled != nil && !m.deploySecurityOn:
		v.Enabled, v.EnabledSource = *rec.Enabled, "web"
	}
	return v
}

func (m *metricsAPI) getClusterSecurity(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		return err
	}
	writeSettingsJSON(w, http.StatusOK, m.clusterSecurityView(r.Context(), id))
	return nil
}

func (m *metricsAPI) putClusterSecurity(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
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
		return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "enabled is required"}
	}
	if m.deploySecurityOn && !*in.Enabled {
		err := helmManagedFieldErr("Security check", "security.enabled", "the --security flag", m.inCluster)
		m.record(r, sess, audit.SecuritySwitch, "clusters", auditName(id), err, "")
		return err
	}
	if err := m.src.SetClusterSecurity(r.Context(), id, *in.Enabled, m.deploySecurityOn); err != nil {
		m.record(r, sess, audit.SecuritySwitch, "clusters", auditName(id), err, "")
		return m.fail(err)
	}
	on := "off"
	if *in.Enabled {
		on = "on"
	}
	m.record(r, sess, audit.SecuritySwitch, "clusters", auditName(id), nil, "enabled="+on+" cluster="+id)
	writeSettingsJSON(w, http.StatusOK, m.clusterSecurityView(r.Context(), id))
	return nil
}
