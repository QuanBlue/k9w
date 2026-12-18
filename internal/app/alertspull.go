package app

// The alerts pull (internal/alerts/ampull, docs/decisions/0029-alertmanager.md,
// item 5): k9w reads /api/v1/alerts of a cluster's metrics source when its
// Prometheus cannot push to the receiver. Here: the Puller's wiring, and the
// admin route of its switch and status.

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/alerts/ampull"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
)

// newPull builds the Puller of the metrics sources. It reads nothing until
// started and only for clusters whose switch is on.
func (a *App) newPull(reg *clusters.Registry, now func() time.Time, log *slog.Logger) *ampull.Puller {
	return ampull.New(ampull.Options{
		Endpoints: a.sources,
		Clusters: func() []string {
			known := reg.Known()
			ids := make([]string, 0, len(known))
			for _, c := range known {
				ids = append(ids, c.ID)
			}
			return ids
		},
		Enabled: a.sources.AlertsPull,
		Now:     now,
		Logger:  log,
	})
}

// startPull reads the alerts of the clusters in the background.
func (a *App) startPull(ctx context.Context) {
	if a.pull == nil || a.stopPull != nil {
		return
	}
	pctx, cancel := context.WithCancel(ctx)
	a.pull.Start(pctx)
	a.stopPull = func() {
		cancel()
		a.pull.Close()
	}
}

// externalAlerts is the source of the alerts from outside k9w for the alerts
// service (alerts.Options.External): what the receiver was given and what the
// pull read.
//
// TODO(ADR 0029 P3): connect it. After P3 merges, set
//
//	o.External = a.externalAlerts()
//
// in newAlerts (internal/app/alerts.go), and give the Puller the leadership of
// the alerts service so that only the leader reads:
//
//	a.pull.SetLeader(svc.HoldsClaim) // a func(cluster string) bool of the alerts service
//
// Without SetLeader every replica reads (harmless, only more load on the
// metrics source).
func (a *App) externalAlerts() am.Source {
	var srcs []am.Source
	if a.ingest != nil {
		srcs = append(srcs, a.ingest)
	}
	if a.pull != nil {
		srcs = append(srcs, a.pull)
	}
	return am.MultiSource(srcs...)
}

// The metrics API serves the pull:
//
//	GET /api/admin/clusters/{id}/alerts/pull   status: cluster admin of {id}, and up
//	PUT /api/admin/clusters/{id}/alerts/pull   {"enabled": true|false}: super-admin, with step-up
//
// alertsPullView is the answer of both.
type alertsPullView struct {
	Cluster string `json:"cluster"`
	ampull.Status
	Writable bool `json:"writable"`
}

func (m *metricsAPI) pullView(ctx context.Context, cluster string) (alertsPullView, error) {
	on, err := m.src.AlertsPullWithError(ctx, cluster)
	if err != nil {
		return alertsPullView{}, err
	}
	var st ampull.Status
	if m.pull != nil {
		st = m.pull.Status(cluster)
	}
	st.Enabled = on
	return alertsPullView{Cluster: cluster, Status: st, Writable: m.src.Writable()}, nil
}

func (m *metricsAPI) getAlertsPull(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := m.target(r)
	if err != nil {
		return err
	}
	v, err := m.pullView(r.Context(), id)
	if err != nil {
		return m.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func (m *metricsAPI) putAlertsPull(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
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
	if err := m.src.SetAlertsPull(r.Context(), id, *in.Enabled); err != nil {
		m.record(r, sess, audit.AlertSwitch, "clusters", auditName(id), err, "")
		return m.fail(err)
	}
	on := "off"
	if *in.Enabled {
		on = "on"
	}
	m.record(r, sess, audit.AlertSwitch, "clusters", auditName(id), nil, "alerts_pull="+on)
	v, err := m.pullView(r.Context(), id)
	if err != nil {
		return m.fail(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}
