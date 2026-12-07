package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/ws"
)

// suspectedAttack is the audit action of a security event; the alerts follow
// the audit log for it.
const suspectedAttack = "suspected_attack"

// alertTee is the audit log, which also tells the alerts about security
// events. The service is set once it runs.
type alertTee struct {
	next audit.Auditor
	to   atomic.Pointer[alerts.Service]
}

func (t *alertTee) Record(e audit.Event) {
	t.next.Record(e)
	if ev, ok := securityEvent(e.Action.String(), e); ok {
		t.to.Load().Notify(ev)
	}
}

// securityEvent is the alert of an audit line of the action suspected_attack
// (Detail "signal=<name> count=<n> window=<n>m").
func securityEvent(action string, e audit.Event) (alerts.Event, bool) {
	if action != suspectedAttack {
		return alerts.Event{}, false
	}
	var name []string
	for _, kv := range strings.Fields(e.Detail) {
		if v, ok := strings.CutPrefix(kv, "signal="); ok {
			name = append(name, strings.ReplaceAll(v, "_", " "))
		}
	}
	if e.User != "" {
		name = append(name, "user "+e.User)
	}
	if e.SourceIP.IsValid() {
		name = append(name, "from "+e.SourceIP.String())
	}
	return alerts.Event{Kind: alerts.KindSecurity, Name: strings.Join(name, " "), Detail: e.Detail, At: e.Time}, true
}

// groupAssistant answers the Telegram group with the assistant, as the group's
// own identity on the primary cluster.
type groupAssistant struct {
	cfg *config.Config
	reg *clusters.Registry
	ai  *ai.Service
}

// reader is the cluster view of the group: its role's RBAC, the namespace
// protection, then no Secrets and only the namespaces the admin chose.
func (g groupAssistant) reader(id alerts.GroupIdentity) (ai.Reader, error) {
	kid := id.Kube()
	c, err := g.reg.Primary().For(kid)
	if err != nil {
		return nil, err
	}
	r := protect.ForConfig(g.cfg).WithMaybeHome(g.reg.MaybeHome).GuardReader(kid, c.ReadOnly())
	return alerts.GuardReader(r, id.Namespaces), nil
}

func (g groupAssistant) Ask(ctx context.Context, q alerts.Question) alerts.Answer {
	r, err := g.reader(q.Identity)
	if err != nil {
		return alerts.Answer{Text: "I cannot reach the cluster."}
	}
	a := g.ai.AskService(ctx, ai.ServiceQuestion{
		Identity: q.Identity.Kube(), Reader: r, Conv: q.Conv, Model: q.Model, Text: q.Text, Data: q.Data, Asker: q.Asker,
	})
	return alerts.Answer{Conv: a.Conv, Text: a.Text, Tools: a.Tools}
}

func (g groupAssistant) Models() []string { return g.ai.UsableModels(alerts.Username) }

func (g groupAssistant) Forget(ctx context.Context) error {
	return g.ai.DeleteUser(ctx, alerts.Username)
}

// alertsBackend returns the store of the alerts: the Secret k9w-alerts in a
// cluster (checked with the central state), alerts.json next to the users file
// in local mode.
func alertsBackend(cfg *config.Config, d Deps, central store.Backend) (store.Backend, error) {
	switch {
	case central != nil:
		return central, nil
	case d.AlertsBackend != nil:
		return d.AlertsBackend, nil
	case d.UsersBackend != nil:
		// Tests that give their own user store.
		return store.NewMemoryBackend(), nil
	case cfg.UsersFile != "":
		return store.NewFileBackend(store.DefaultAlertsFile(cfg.UsersFile)), nil
	}
	return nil, errors.New("no store for the alerts")
}

// newAlerts builds and starts the Telegram alerts of --alerts.
func (a *App) newAlerts(cfg *config.Config, d Deps, central store.Backend, reg *clusters.Registry, vs ws.VolumeStats, al audit.Auditor, log *slog.Logger, now func() time.Time) (*alerts.Service, error) {
	b, err := alertsBackend(cfg, d, central)
	if err != nil {
		return nil, fmt.Errorf("alerts: %w", err)
	}
	public := cfg.Alerts.PublicURL
	if public == "" && cfg.ExternalURL != nil {
		public = cfg.AppURL()
	}
	o := alerts.Options{
		Backend: d.guard.wrap(b), TokenFile: cfg.Alerts.TokenFile,
		APIBase: d.TelegramAPI, PollTimeout: cfg.Alerts.PollTimeout, PublicURL: public,
		QuestionsPerHour: cfg.Alerts.QuestionsPerHour, QuestionsPerMinute: cfg.Alerts.QuestionsPerUserMinute,
		Cluster: func() (kubernetes.Interface, error) { return reg.Primary().OwnClientset() },
		Hidden:  protect.ForConfig(cfg).WithMaybeHome(reg.MaybeHome).HiddenIn(alerts.GroupIdentity{}.Kube()),
		Audit:   al, Logger: log, Now: now, Replica: cfg.ReplicaName, Paused: a.restore.Paused,
	}
	if vs != nil {
		o.Volumes = vs
	}
	if a.ai != nil {
		o.AI = groupAssistant{cfg: cfg, reg: reg, ai: a.ai}
	}
	svc, err := alerts.New(o)
	if err != nil {
		return nil, err
	}
	svc.Start()
	log.Info("alerts enabled: cluster incidents, and the answers of the assistant, go to the linked Telegram group")
	return svc, nil
}

// alertsAPI serves /api/admin/alerts. The bot token has no route: it comes
// from a file, and no answer carries it.
type alertsAPI struct {
	// alerts is nil when --alerts is off.
	alerts *alerts.Service
	svc    *auth.Service
	audit  audit.Auditor
	now    func() time.Time
	log    *slog.Logger
	limit  *netLimiter // test messages per administrator
}

// alertTestsPerMinute bounds the test messages of one administrator.
const alertTestsPerMinute = 6

func (s *alertsAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/alerts", s.svc.AdminOnly(false, s.get))
	adm.Handle("PUT /api/admin/alerts/settings", s.svc.AdminOnly(true, s.put))
	adm.Handle("POST /api/admin/alerts/link-code", s.svc.AdminOnly(true, s.linkCode))
	adm.Handle("DELETE /api/admin/alerts/link", s.svc.AdminOnly(true, s.unlink))
	adm.Handle("POST /api/admin/alerts/test", s.svc.AdminAction(s.test))
}

var errAlertsOff = settingsErr(http.StatusConflict, "alerts_disabled", "alerts are off: set alerts.enabled in the chart values, or --alerts")

func (s *alertsAPI) failed(err error) *auth.Error {
	s.log.Error("alerts store", "err", err)
	return settingsErr(http.StatusServiceUnavailable, "unavailable", "cannot read or write the alert settings")
}

func (s *alertsAPI) record(r *http.Request, sess auth.Session, action audit.Action, detail string) {
	s.audit.Record(audit.Event{
		Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r), Action: action,
		Resource: "alerts", Outcome: audit.Success, Detail: detail,
	})
}

func (s *alertsAPI) get(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	if s.alerts == nil {
		writeSettingsJSON(w, http.StatusOK, map[string]bool{"enabled": false})
		return nil
	}
	v, err := s.alerts.View(r.Context())
	if err != nil {
		return s.failed(err)
	}
	writeSettingsJSON(w, http.StatusOK, struct {
		Enabled bool `json:"enabled"`
		alerts.View
	}{true, v})
	return nil
}

func (s *alertsAPI) put(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if s.alerts == nil {
		return errAlertsOff
	}
	var in alerts.Settings
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return settingsErr(http.StatusBadRequest, "invalid_settings", "the request is not valid alert settings")
	}
	out, err := s.alerts.PutSettings(r.Context(), in)
	switch {
	case errors.Is(err, alerts.ErrInvalid):
		return settingsErr(http.StatusBadRequest, "invalid_settings", strings.TrimPrefix(err.Error(), alerts.ErrInvalid.Error()+": "))
	case err != nil:
		return s.failed(err)
	}
	s.record(r, sess, audit.AlertSettings, alertSummary(out))
	writeSettingsJSON(w, http.StatusOK, out)
	return nil
}

// alertSummary is the audit detail of the settings, within 160 characters.
func alertSummary(s alerts.Settings) string {
	var on []string
	for _, k := range alerts.Kinds {
		if s.Rules[k].Enabled {
			on = append(on, k)
		}
	}
	chat := "off"
	if s.Chat {
		chat = "on"
	}
	return fmt.Sprintf("rules=%s role=%s ns=%d chat=%s repeat=%dh max=%d",
		strings.Join(on, ","), s.Identity.Role, len(s.Identity.Namespaces), chat, s.RepeatHours, s.MaxPerHour)
}

func (s *alertsAPI) linkCode(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if s.alerts == nil {
		return errAlertsOff
	}
	code, expires, err := s.alerts.LinkCode(r.Context())
	if err != nil {
		return s.failed(err)
	}
	s.record(r, sess, audit.AlertCode, "")
	writeSettingsJSON(w, http.StatusOK, map[string]string{"code": code, "expires": expires.Format(time.RFC3339)})
	return nil
}

func (s *alertsAPI) unlink(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if s.alerts == nil {
		return errAlertsOff
	}
	if err := s.alerts.Unlink(r.Context()); err != nil {
		return s.failed(err)
	}
	s.record(r, sess, audit.TelegramUnlink, "")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *alertsAPI) test(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	if s.alerts == nil {
		return errAlertsOff
	}
	if _, ok := s.limit.allow(sess.Username, s.now()); !ok {
		return settingsErr(http.StatusTooManyRequests, "rate_limited", "too many test messages; wait a minute")
	}
	err := s.alerts.SendTest(r.Context())
	switch {
	case errors.Is(err, alerts.ErrNotLinked):
		return settingsErr(http.StatusConflict, "not_linked", "no Telegram group is linked")
	case err != nil:
		// The errors of internal/alerts never carry the token.
		return settingsErr(http.StatusBadGateway, "telegram_failed", err.Error())
	}
	s.record(r, sess, audit.AlertTest, "")
	w.WriteHeader(http.StatusNoContent)
	return nil
}
