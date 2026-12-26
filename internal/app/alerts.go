package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/ws"
)

// alertTee is the audit log, which also tells the alerts about security
// events. The service is set once it runs.
type alertTee struct {
	next audit.Auditor
	to   atomic.Pointer[alerts.Service]
}

func (t *alertTee) Record(e audit.Event) {
	t.next.Record(e)
	if cluster, ev, ok := securityEvent(e.Action.String(), e); ok {
		t.to.Load().Notify(cluster, ev)
	}
	t.notifyAccount(e)
}

// securityEvent is the alert of an audit line of the action suspected_attack
// (Detail "signal=<name> count=<n> window=<n>m [cluster=<id>]"). Events without
// a cluster belong to the primary cluster.
func securityEvent(action string, e audit.Event) (string, alerts.Event, bool) {
	if action != audit.SuspectedAttack.String() {
		return "", alerts.Event{}, false
	}
	var name []string
	cluster := clusters.DefaultID
	for _, kv := range strings.Fields(e.Detail) {
		if v, ok := strings.CutPrefix(kv, "signal="); ok {
			name = append(name, strings.ReplaceAll(v, "_", " "))
		} else if v, ok := strings.CutPrefix(kv, "cluster="); ok && v != "" {
			cluster = v
		}
	}
	if e.User != "" {
		name = append(name, "user "+e.User)
	}
	if e.SourceIP.IsValid() {
		name = append(name, "from "+e.SourceIP.String())
	}
	return cluster, alerts.Event{Kind: alerts.KindSecurity, Name: strings.Join(name, " "), Detail: e.Detail, At: e.Time}, true
}

// alertsAuth adapts *auth.Service to alerts.PrivateAuth without introducing a
// dependency from internal/alerts to internal/auth.
type alertsAuth struct {
	svc *auth.Service
}

func accountInfoFrom(st auth.AccountState) alerts.AccountInfo {
	return alerts.AccountInfo{
		Username:        st.Username,
		ID:              st.ID,
		Groups:          st.Groups,
		SessionEpoch:    st.SessionEpoch,
		TOTPEnabled:     st.TOTPEnabled,
		TOTPFingerprint: st.TOTPFingerprint,
	}
}

func (a alertsAuth) Account(ctx context.Context, username string) (alerts.AccountInfo, error) {
	st, err := a.svc.Account(ctx, username)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) || errors.Is(err, auth.ErrGroupNotAllowed) {
			return alerts.AccountInfo{}, alerts.ErrAccountInactive
		}
		return alerts.AccountInfo{}, err
	}
	return accountInfoFrom(st), nil
}

func (a alertsAuth) VerifyTOTP(ctx context.Context, username, code string) (alerts.AccountInfo, error) {
	st, err := a.svc.VerifyTOTPForUser(ctx, username, code)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrTOTPNotEnrolled):
			return alerts.AccountInfo{}, alerts.ErrTOTPNotEnrolled
		case errors.Is(err, auth.ErrInvalidCredentials):
			return alerts.AccountInfo{}, alerts.ErrInvalidOTP
		case errors.Is(err, auth.ErrUnauthenticated) || errors.Is(err, auth.ErrGroupNotAllowed):
			return alerts.AccountInfo{}, alerts.ErrAccountInactive
		}
		return alerts.AccountInfo{}, err
	}
	return accountInfoFrom(st), nil
}

// groupAssistant answers a Telegram group (as the group's identity) or a paired
// user in private chat (as the person's own identity, ADR 0021 item 4).
type groupAssistant struct {
	cfg *config.Config
	reg *clusters.Registry
	ai  *ai.Service
}

// reader is the cluster view of the group: its role's RBAC, the namespace
// protection, then no Secrets and only the namespaces the admin chose.
func (g groupAssistant) reader(cluster string, id alerts.GroupIdentity, privateSecrets bool, onSecretRefused func(ns, name string)) (ai.Reader, error) {
	return g.readerFor(cluster, id, "", privateSecrets, onSecretRefused)
}

func (g groupAssistant) readerFor(cluster string, id alerts.GroupIdentity, channel string, privateSecrets bool, onSecretRefused func(ns, name string)) (ai.Reader, error) {
	kid := id.KubeFor(cluster)
	f, err := g.reg.FactoryByID(cluster)
	if err != nil {
		return nil, err
	}
	c, err := f.For(kid)
	if err != nil {
		return nil, err
	}
	r := protect.ForConfig(g.cfg).WithMaybeHome(g.reg.MaybeHome).GuardReader(kid, c.ReadOnly())
	return alerts.GuardReaderWith(r, alerts.GuardOptions{
		Namespaces:      id.Namespaces,
		Channel:         channel,
		PrivateSecrets:  privateSecrets,
		OnSecretRefused: onSecretRefused,
	}), nil
}

// privateReader is the cluster view of a paired person in private chat: their
// own cluster access and RBAC, protected namespaces, and never reading Secrets.
// cards is the same view with nothing taken out: it serves what only k9w's web
// UI shows this person, the card of a proposal.
func (g groupAssistant) privateReader(cluster string, user kube.Identity, privateSecrets bool, onSecretRefused func(ns, name string)) (id kube.Identity, cards, guarded ai.Reader, err error) {
	return g.privateReaderFor(cluster, user, "", privateSecrets, onSecretRefused)
}

func (g groupAssistant) privateReaderFor(cluster string, user kube.Identity, channel string, privateSecrets bool, onSecretRefused func(ns, name string)) (id kube.Identity, cards, guarded ai.Reader, err error) {
	user.Cluster = cluster
	if user.Cluster == clusters.DefaultID {
		user.Cluster = ""
	}
	res, err := g.reg.Resolve(user)
	if err != nil {
		return kube.Identity{}, nil, nil, err
	}
	c, err := res.Factory.For(res.Identity)
	if err != nil {
		return kube.Identity{}, nil, nil, err
	}
	r := protect.ForConfig(g.cfg).WithMaybeHome(g.reg.MaybeHome).GuardReader(res.Identity, c.ReadOnly())
	return res.Identity, r, alerts.GuardReaderWith(r, alerts.GuardOptions{
		PrivateChat:     true,
		Channel:         channel,
		PrivateSecrets:  privateSecrets,
		OnSecretRefused: onSecretRefused,
	}), nil
}

func (g groupAssistant) Ask(ctx context.Context, q alerts.Question) alerts.Answer {
	var mu sync.Mutex
	var refused *alerts.SecretRef
	onRefused := func(ns, name string) {
		mu.Lock()
		if refused == nil {
			refused = &alerts.SecretRef{Namespace: ns, Name: name}
		}
		mu.Unlock()
	}
	var kid kube.Identity
	var r, cards ai.Reader
	var err error
	lang := ""
	if q.PrivateUser != nil {
		kid, cards, r, err = g.privateReaderFor(q.Cluster, *q.PrivateUser, q.Channel, q.PrivateSecrets, onRefused)
		if err != nil {
			const msg = "You do not have access to this cluster."
			return alerts.Answer{End: ai.EndError, Code: "forbidden", Note: msg, Text: msg}
		}
		// The group identity is the admin's choice; a person needs the same right
		// to the assistant here as in the web UI.
		if !g.ai.Allowed(kid) {
			const msg = "Your k9w account may not use the assistant. Ask an administrator."
			return alerts.Answer{End: ai.EndError, Code: "forbidden", Note: msg, Text: msg}
		}
	} else {
		// A group serves everyone in it: the answer follows the answer language
		// of the asker's paired account when they chose one, else the language
		// of the question.
		lang = ai.LangAuto
		if l := g.ai.LanguageOf(ctx, q.LanguageUser); l != "" {
			lang = l
		}
		kid = q.Identity.KubeFor(q.Cluster)
		r, err = g.readerFor(q.Cluster, q.Identity, q.Channel, q.PrivateSecrets, onRefused)
		if err != nil {
			const msg = "I cannot reach the cluster."
			return alerts.Answer{End: ai.EndError, Code: "cluster_unreachable", Note: msg, Text: msg}
		}
	}
	channel := q.Channel
	if channel == "" {
		channel = events.ChannelTelegram
	}
	a := g.ai.AskService(ctx, ai.ServiceQuestion{
		Identity: kid, Reader: r, Conv: q.Conv, Model: q.Model, Text: q.Text, Data: q.Data, Asker: q.Asker,
		Cards: cards, NodeMetrics: q.PrivateUser == nil && len(q.Identity.Namespaces) == 0,
		OnTool: q.OnTool, Language: lang, Channel: channel, Sender: q.Sender, Account: q.Account,
	})
	mu.Lock()
	ref := refused
	mu.Unlock()
	return alerts.Answer{
		Conv: a.Conv, Text: a.Text, Tools: a.Tools, RefusedSecret: ref,
		End: a.End, Code: a.Code, Note: a.Note, Proposal: a.Proposal,
	}
}

func (g groupAssistant) Models() []string { return g.ai.UsableModels(alerts.Username) }

func (g groupAssistant) ModelsFor(cluster string) []string {
	return g.ai.UsableModelsFor(alerts.UsernameFor(cluster), cluster)
}

func (g groupAssistant) EnabledFor(cluster string) bool {
	return g.ai.ConfiguredFor(cluster)
}

func (g groupAssistant) Forget(ctx context.Context, cluster string) error {
	return g.ai.DeleteUser(ctx, alerts.UsernameFor(cluster))
}

func clusterClientset(reg *clusters.Registry, id string) (kubernetes.Interface, error) {
	f, err := reg.FactoryByID(id)
	if err != nil {
		return nil, err
	}
	return f.OwnClientset()
}

// alertsBackend returns the store of the alerts: the Secret k9w-alerts in a
// cluster (checked with the central state), alerts.json next to the users file
// in local mode. sourceFile is the local file path ("" for non-file backends).
func alertsBackend(cfg *config.Config, d Deps, central store.Backend) (b store.Backend, sourceFile string, err error) {
	switch {
	case central != nil:
		return central, "", nil
	case d.AlertsBackend != nil:
		return d.AlertsBackend, "", nil
	case d.UsersBackend != nil:
		// Tests that give their own user store.
		return store.NewMemoryBackend(), "", nil
	case cfg.UsersFile != "":
		p := store.DefaultAlertsFile(cfg.UsersFile)
		return store.NewFileBackend(p), p, nil
	}
	return nil, "", errors.New("no store for the alerts")
}

// alertsNetPolicy is the outbound address policy for admin-configured chat
// endpoints (Mattermost-compatible REST and WebSocket, docs/security.md):
// link-local, cloud metadata, unspecified and multicast addresses are always
// refused; private ranges are allowed (chat servers often run on internal
// networks); loopback is allowed outside a cluster (local mode and tests) and
// refused in a cluster along with k9w's own cluster addresses.
func alertsNetPolicy(cfg *config.Config, own []netip.Addr) *netguard.Policy {
	return &netguard.Policy{
		AllowLoopback: cfg.Mode != config.ModeInCluster,
		Own:           slices.Clone(own),
		AllowFlag:     netguard.NoOption,
	}
}

// newAlerts builds, migrates (v1 global -> primary cluster) and starts the
// per-cluster Telegram alerts. --alerts sets the primary cluster's default.
func (a *App) newAlerts(ctx context.Context, cfg *config.Config, d Deps, central store.Backend, reg *clusters.Registry, vs ws.VolumeStats, al audit.Auditor, log *slog.Logger, now func() time.Time, np *netguard.Policy) (*alerts.Service, error) {
	b, srcFile, err := alertsBackend(cfg, d, central)
	if err != nil {
		return nil, fmt.Errorf("alerts: %w", err)
	}
	bakFile := ""
	if srcFile != "" {
		bakFile = srcFile + ".v1.bak"
	}
	public := cfg.Alerts.PublicURL
	if public == "" && cfg.ExternalURL != nil {
		public = cfg.AppURL()
	}
	prot := protect.ForConfig(cfg).WithMaybeHome(reg.MaybeHome)
	o := alerts.Options{
		Backend: d.guard.wrap(b), Events: d.Events, Enabled: cfg.Alerts.Enabled, SendResolved: cfg.Alerts.SendResolved, TokenFile: cfg.Alerts.TokenFile, TokensDir: cfg.Alerts.TokensDir, MMTokensDir: cfg.Alerts.MMTokensDir, ConfigFile: cfg.Alerts.ConfigFile, TokenKey: a.keys.AI,
		SourceFile: srcFile, BackupFile: bakFile,
		APIBase: d.TelegramAPI, Net: np, Tick: d.AlertsTick, PollTimeout: cfg.Alerts.PollTimeout, PublicURL: public,
		QuestionsPerHour: cfg.Alerts.QuestionsPerHour, QuestionsPerMinute: cfg.Alerts.QuestionsPerUserMinute,
		MMReqsPerMin: cfg.Alerts.MMRequestsPerMin, MMBurst: cfg.Alerts.MMBurst, MMPostsPerMin: cfg.Alerts.MMPostsPerMin,
		MMEditInterval: cfg.Alerts.MMEditInterval, MMSuspendFor: cfg.Alerts.MMSuspendDuration,
		Clusters: func() []alerts.ClusterInfo {
			all := reg.Known()
			out := make([]alerts.ClusterInfo, 0, len(all))
			for _, c := range all {
				out = append(out, alerts.ClusterInfo{ID: c.ID, DisplayName: alertName(c), Primary: c.Primary})
			}
			return out
		},
		Client: func(id string) (kubernetes.Interface, error) {
			return clusterClientset(reg, id)
		},
		Volumes: func(id string) alerts.VolumeStats {
			if id == clusters.DefaultID && vs != nil {
				return vs
			}
			return nil
		},
		SecurityCheckOn: func(id string) bool { return a.securityOn(context.Background(), cfg, id, false) },
		ForecastMetrics: func(id string) (rightsizing.Query, error) {
			if a.sources == nil {
				return nil, nil
			}
			if q, _ := a.sources.Query(id); q != nil {
				return q, nil
			}
			v, _ := a.sources.View(context.Background(), id)
			if v.Source != "" && v.Source != "none" {
				return nil, errors.New("the metrics source is unavailable")
			}
			return nil, nil
		},
		ClusterHealth: func() []alerts.ClusterHealth {
			all := reg.HealthSnapshots()
			out := make([]alerts.ClusterHealth, 0, len(all))
			for _, h := range all {
				out = append(out, alerts.ClusterHealth{
					ID:               h.ID,
					DisplayName:      h.DisplayName,
					Primary:          h.Primary,
					Status:           h.Status,
					LastError:        h.LastError,
					LastErrorAt:      h.LastErrorAt,
					CheckedAt:        h.CheckedAt,
					UnreachableSince: h.DownSince,
				})
			}
			return out
		},
		Hidden: func(cluster, ns, name string) bool {
			fn := prot.HiddenIn(alerts.GroupIdentity{}.KubeFor(cluster))
			return fn != nil && fn(ns, name)
		},
		CanMute: func(account alerts.AccountInfo, cluster, ns string) bool {
			id := account.Identity()
			id.Cluster = cluster
			res, err := reg.Resolve(id)
			return err == nil && canMuteAlert(prot, res, ns)
		},
		Audit: al, Logger: log, Now: now, Replica: cfg.ReplicaName, Paused: a.restore.Paused,
	}
	if a.ingest != nil || a.pull != nil {
		o.External = a.externalAlerts()
	}
	if a.ingest != nil {
		o.AMBackend = a.amStateBackend()
	}
	if a.objBackup != nil {
		ob := a.objBackup
		o.BackupStatus = func(ctx context.Context) (alerts.BackupStatus, error) {
			st, err := ob.sched.Status(ctx, ob.endpoint, ob.creds)
			if err != nil {
				return alerts.BackupStatus{}, err
			}
			bs := alerts.BackupStatus{
				Configured: true,
				Scheduled:  st.Schedule != "",
			}
			if st.Last != nil {
				bs.LastAt = st.Last.Finished
				if !st.Last.OK {
					bs.LastFailed = true
					bs.LastError = st.Last.Error
				}
			}
			if st.LastOK != nil {
				bs.LastOKAt = st.LastOK.Finished
			}
			return bs, nil
		}
	}
	if a.ai != nil {
		o.AI = groupAssistant{cfg: cfg, reg: reg, ai: a.ai}
		o.AIOn = a.ai.Enabled
	}
	if a.Auth != nil {
		o.Auth = alertsAuth{svc: a.Auth}
	}
	o.UserTimezone = func(ctx context.Context, user string) string {
		if a.prefs != nil && user != "" {
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			p, _, err := a.prefs.Get(pctx, user)
			if err != nil {
				log.Warn("alerts: cannot read user timezone preference", "user", user, "err", err)
			} else if tz := p[prefs.KeyTimezone]; tz != "" {
				if tz == "browser" {
					return ""
				}
				return tz
			}
		}
		if a.runtime != nil {
			return a.runtime.Timezone()
		}
		return cfg.Timezone
	}
	svc, _ := alerts.New(o)
	if _, err := svc.Migrate(ctx); err != nil {
		return nil, fmt.Errorf("alerts migration: %w", err)
	}
	if a.pull != nil {
		// Only the replica that runs the engines reads the metrics sources.
		a.pull.SetLeader(svc.HoldsLease)
	}
	return svc, nil
}

// alertsAPI serves the Alerts overview (/api/admin/alerts) and per-cluster
// alert routes (/api/admin/clusters/{id}/alerts/...).
//
// Permissions:
//   - Super-admin, plus the k9w cluster admin of cluster {id}, may view {id}'s
//     alerts and edit its switch, rules and limits (and send a test message).
//   - Setting or clearing {id}'s bot token, linking or unlinking its Telegram
//     group, and changing its group assistant settings stay super-admin only
//     (with CSRF and step-up). Listing the groups a channel's bot sees is
//     super-admin only too.
//   - Everyone else gets 403.
type alertsAPI struct {
	// alerts is nil without accounts (dev mode).
	alerts    *alerts.Service
	reg       *clusters.Registry
	svc       *auth.Service
	audit     audit.Auditor
	now       func() time.Time
	log       *slog.Logger
	limit     *netLimiter // test messages per administrator
	inCluster bool
}

// alertTestsPerMinute bounds the test messages of one administrator.
const alertTestsPerMinute = 6

func (s *alertsAPI) mount(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/alerts", s.svc.Scoped(false, s.list))
	adm.Handle("GET /api/admin/clusters/{id}/alerts", s.svc.Scoped(false, s.get))
	adm.Handle("PUT /api/admin/clusters/{id}/alerts/enabled", s.svc.Scoped(true, s.putEnabled))
	adm.Handle("PUT /api/admin/clusters/{id}/alerts/settings", s.svc.Scoped(true, s.putSettings))
	adm.Handle("GET /api/admin/clusters/{id}/alerts/mutes", s.svc.Scoped(false, s.listMutes))
	adm.Handle("POST /api/admin/clusters/{id}/alerts/mutes", s.svc.Scoped(true, s.muteOpen))
	adm.Handle("DELETE /api/admin/clusters/{id}/alerts/mutes", s.svc.Scoped(true, s.unmute))
	adm.Handle("PUT /api/admin/clusters/{id}/alerts/token", s.svc.AdminOnly(true, s.putToken))
	adm.Handle("POST /api/admin/clusters/{id}/alerts/token/test", s.svc.AdminAction(s.testToken))
	adm.Handle("DELETE /api/admin/clusters/{id}/alerts/token", s.svc.AdminOnly(true, s.deleteToken))
	adm.Handle("POST /api/admin/clusters/{id}/alerts/link-code", s.svc.AdminOnly(true, s.linkCode))
	adm.Handle("DELETE /api/admin/clusters/{id}/alerts/link", s.svc.AdminOnly(true, s.unlink))
	adm.Handle("PUT /api/admin/clusters/{id}/alerts/mattermost", s.svc.AdminOnly(true, s.putMattermost))
	adm.Handle("DELETE /api/admin/clusters/{id}/alerts/mattermost", s.svc.AdminOnly(true, s.deleteMattermost))
	adm.Handle("POST /api/admin/clusters/{id}/alerts/mattermost/test", s.svc.AdminAction(s.testMattermost))
	adm.Handle("PUT /api/admin/clusters/{id}/alerts/channels", s.svc.AdminOnly(true, s.putChannels))
	adm.Handle("DELETE /api/admin/clusters/{id}/alerts/channels/{cid}/shadowed", s.svc.AdminOnly(true, s.clearShadowedChannel))
	adm.Handle("GET /api/admin/clusters/{id}/alerts/channels/{cid}/telegram-chats", s.svc.AdminOnly(false, s.telegramChats))
	adm.Handle("POST /api/admin/clusters/{id}/alerts/test", s.svc.ScopedAction(s.test))
	s.mountConfig(adm)
}

var errAlertsOff = settingsErr(http.StatusConflict, "alerts_disabled", "alerts are off for this cluster: turn them on first")

var errBotSettingsAdminOnly = &auth.Error{
	Status:  http.StatusForbidden,
	Code:    auth.ErrClusterAdminRequired.Code,
	Message: "only members of " + auth.AdminGroup + " can change the Telegram group's assistant settings",
}

// target checks that {id} is administered by the caller and exists.
func (s *alertsAPI) target(r *http.Request) (string, error) {
	id := r.PathValue("id")
	if !auth.ScopeOf(r).Has(id) {
		return id, errNotYours
	}
	if _, err := s.reg.FactoryByID(id); err != nil {
		return id, &auth.Error{Status: http.StatusNotFound, Code: "unknown_cluster", Message: "unknown cluster"}
	}
	return id, nil
}

// off reports the error when cluster's alerts are not running (link-code and
// test need them on).
func (s *alertsAPI) off(r *http.Request, id string) error {
	if s.alerts == nil {
		return errAlertsOff
	}
	on, err := s.alerts.Enabled(r.Context(), id)
	switch {
	case err != nil:
		return s.failed(err)
	case !on:
		return errAlertsOff
	}
	return nil
}

func (s *alertsAPI) failed(err error) *auth.Error {
	s.log.Error("alerts store", "err", err)
	return settingsErr(http.StatusServiceUnavailable, "unavailable", "cannot read or write the alert settings")
}

func (s *alertsAPI) record(r *http.Request, sess auth.Session, action audit.Action, cluster string, outcome audit.Outcome, detail string) {
	if cluster != "" {
		prefix := "cluster=" + cluster
		if detail != "" {
			detail = prefix + " " + detail
		} else {
			detail = prefix
		}
	}
	if len(detail) > 160 {
		detail = detail[:160]
	}
	s.audit.Record(audit.Event{
		Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r), Action: action,
		Resource: "alerts", Name: auditName(cluster), Outcome: outcome, Detail: detail,
	})
}

func (s *alertsAPI) list(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	sc := auth.ScopeOf(r)
	all := s.reg.Known()
	shown := make([]alerts.ClusterInfo, 0, len(all))
	for _, c := range all {
		if sc.Has(c.ID) {
			shown = append(shown, alerts.ClusterInfo{ID: c.ID, DisplayName: alertName(c), Primary: c.Primary})
		}
	}
	if s.alerts == nil {
		writeSettingsJSON(w, http.StatusOK, map[string]any{"clusters": []alerts.Summary{}, "superAdmin": sc.Super})
		return nil
	}
	rows, err := s.alerts.List(r.Context(), shown)
	if err != nil {
		return s.failed(err)
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{"clusters": rows, "superAdmin": sc.Super})
	return nil
}

func (s *alertsAPI) writeView(w http.ResponseWriter, r *http.Request, id string) error {
	if s.alerts == nil {
		writeSettingsJSON(w, http.StatusOK, map[string]any{"cluster": id, "enabled": false, "canManageBot": auth.ScopeOf(r).Super})
		return nil
	}
	v, err := s.alerts.View(r.Context(), id)
	if err != nil {
		return s.failed(err)
	}
	v.CanManageBot = auth.ScopeOf(r).Super
	if s.inCluster && (id == "" || id == clusters.DefaultID) && v.Enabled && !v.DeploymentEnabled {
		hasPrimaryFile := false
		for _, ch := range v.Channels {
			if (ch.ID == alerts.ChannelTelegram || ch.ID == alerts.ChannelMattermost) &&
				(ch.TokenSource == alerts.SourceFile || ch.LinkSource == alerts.SourceFile || ch.ConfigSource == alerts.SourceFile) {
				hasPrimaryFile = true
				break
			}
		}
		if !hasPrimaryFile {
			v.HelmWarning = "Alerts are enabled in the console while Helm has alerts.enabled=false (and no primary Helm alert config). The alerts ClusterRole and NetworkPolicy egress rules are not rendered by Helm until you run helm upgrade --set alerts.enabled=true (and alerts.certificateExpiry=true for TLS expiry checks, or configure networkPolicy.*)."
		}
	}
	if !v.CanManageBot {
		v.CodeExpires = ""
		for i := range v.Channels {
			v.Channels[i].CodeExpires = ""
		}
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func (s *alertsAPI) get(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	return s.writeView(w, r, id)
}

// decodeAlertBody reads a small JSON object; its errors never quote the body (it
// may hold the token).
func decodeAlertBody(r *http.Request, to any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	dec.DisallowUnknownFields()
	return dec.Decode(to) == nil && !dec.More()
}

func (s *alertsAPI) putEnabled(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		if errors.Is(err, errNotYours) {
			s.record(r, sess, audit.AlertSwitch, id, audit.Denied, "reason="+auth.ErrClusterAdminRequired.Code)
		}
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeAlertBody(r, &in) || in.Enabled == nil {
		return settingsErr(http.StatusBadRequest, "invalid_settings", `the request must be {"enabled": true or false}`)
	}
	// The deployment turns the alerts on (alerts.enabled / --alerts): the console
	// does not switch them off. Writing the value in effect (or the deployment's
	// own, which clears an older console override) stays allowed.
	if s.alerts.DeploymentSetsEnabled(id) && !*in.Enabled {
		cur, err := s.alerts.Enabled(r.Context(), id)
		if err != nil {
			return s.failed(err)
		}
		if cur {
			s.record(r, sess, audit.AlertSwitch, id, audit.Denied, "reason=helm_managed")
			return helmManagedFieldErr("the Alerts switch", "alerts.enabled", "the --alerts flag", s.inCluster)
		}
	}
	if err := s.alerts.SetEnabled(r.Context(), id, *in.Enabled, sess.Username); err != nil {
		return s.failed(err)
	}
	state := "off"
	if *in.Enabled {
		state = "on"
	}
	s.record(r, sess, audit.AlertSwitch, id, audit.Success, "enabled="+state)
	return s.writeView(w, r, id)
}

// tokenError maps the errors of the token routes; none carries the token.
func (s *alertsAPI) tokenError(err error) error {
	switch {
	case errors.Is(err, alerts.ErrInvalid):
		return settingsErr(http.StatusBadRequest, "invalid_token", strings.TrimPrefix(err.Error(), alerts.ErrInvalid.Error()+": "))
	case errors.Is(err, alerts.ErrTokenFromFile):
		return settingsErr(http.StatusConflict, "token_from_file", "the bot token comes from the deployment (alerts.telegram.*); change it there")
	case errors.Is(err, alerts.ErrNoTokenKey):
		return settingsErr(http.StatusNotImplemented, "token_unavailable", "this installation has no key to store a bot token with")
	}
	return s.failed(err)
}

func (s *alertsAPI) putToken(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var in struct {
		Token string `json:"token"`
	}
	if !decodeAlertBody(r, &in) {
		return settingsErr(http.StatusBadRequest, "invalid_token", `the request must be {"token": "..."}`)
	}
	if err := s.alerts.SetToken(r.Context(), id, in.Token, sess.Username); err != nil {
		return s.tokenError(err)
	}
	s.record(r, sess, audit.AlertToken, id, audit.Success, "set")
	return s.writeView(w, r, id)
}

func (s *alertsAPI) testToken(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var in struct {
		Token     string `json:"token"`
		ChannelID string `json:"channelId"`
	}
	if !decodeAlertBody(r, &in) {
		return settingsErr(http.StatusBadRequest, "invalid_token", `the request must be {"token": "..."}`)
	}
	if s.limit != nil {
		if _, ok := s.limit.allow(sess.Username, s.now()); !ok {
			return settingsErr(http.StatusTooManyRequests, "rate_limited", "too many token tests; wait a minute")
		}
	}
	var res alerts.TokenTestResult
	if strings.TrimSpace(in.Token) == "" {
		res, err = s.alerts.TestClusterChannelToken(r.Context(), id, in.ChannelID)
	} else {
		res, err = s.alerts.TestToken(r.Context(), in.Token)
	}
	if err != nil {
		return s.tokenError(err)
	}
	outcome := audit.Success
	if !res.OK {
		outcome = audit.Failure
	}
	s.record(r, sess, audit.AlertToken, id, outcome, "test")
	if !res.OK {
		writeSettingsJSON(w, http.StatusOK, map[string]any{"ok": false, "error": res.Error})
		return nil
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"botName": res.BotName,
		"ms":      res.Took.Milliseconds(),
	})
	return nil
}

func (s *alertsAPI) deleteToken(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	if err := s.alerts.ClearToken(r.Context(), id); err != nil {
		return s.tokenError(err)
	}
	s.record(r, sess, audit.AlertToken, id, audit.Success, "cleared")
	return s.writeView(w, r, id)
}

type alertSettingsInput struct {
	Rules           map[string]alerts.Rule `json:"rules"`
	RepeatHours     *int                   `json:"repeatHours"`
	MaxPerHour      *int                   `json:"maxPerHour"`
	SendResolved    *bool                  `json:"sendResolved"`
	Chat            *bool                  `json:"chat"`
	PrivateSecrets  *bool                  `json:"privateSecrets"`
	SecretsInChat   *bool                  `json:"secretsInChat"`
	MMSecretsInChat *bool                  `json:"mmSecretsInChat"`
	Identity        *alerts.GroupIdentity  `json:"identity"`
	Model           *string                `json:"model"`
	Delivery        *string                `json:"delivery"`
}

func sameGroupIdentity(a, b alerts.GroupIdentity) bool {
	if a.Role != b.Role {
		return false
	}
	return slices.Equal(a.Namespaces, b.Namespaces)
}

func (s *alertsAPI) putSettings(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		if errors.Is(err, errNotYours) {
			s.record(r, sess, audit.AlertSettings, id, audit.Denied, "reason="+auth.ErrClusterAdminRequired.Code)
		}
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var in alertSettingsInput
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() {
		return settingsErr(http.StatusBadRequest, "invalid_settings", "the request is not valid alert settings")
	}
	cur, err := s.alerts.Settings(r.Context(), id)
	if err != nil {
		return s.failed(err)
	}
	if !auth.ScopeOf(r).Super {
		if (in.Chat != nil && *in.Chat != cur.Chat) ||
			(in.PrivateSecrets != nil && *in.PrivateSecrets != cur.PrivateSecrets) ||
			(in.SecretsInChat != nil && *in.SecretsInChat != cur.SecretsInChat) ||
			(in.MMSecretsInChat != nil && *in.MMSecretsInChat != cur.MMSecretsInChat) ||
			(in.Model != nil && *in.Model != cur.Model) ||
			(in.Delivery != nil && normDelivery(*in.Delivery) != normDelivery(cur.Delivery)) ||
			(in.Identity != nil && !sameGroupIdentity(*in.Identity, cur.Identity)) {
			s.record(r, sess, audit.AlertSettings, id, audit.Denied, "reason="+auth.ErrClusterAdminRequired.Code)
			return errBotSettingsAdminOnly
		}
	}
	// The deployment turns the resolved messages on: the console does not
	// switch them off.
	if in.SendResolved != nil && !*in.SendResolved && s.alerts.DeploymentSendsResolved() {
		s.record(r, sess, audit.AlertSettings, id, audit.Denied, "reason=helm_managed")
		return helmManagedFieldErr("Resolved messages", "alerts.sendResolved", "the --alerts-send-resolved flag", s.inCluster)
	}
	next := cur.WithRuleOverrides(in.Rules)
	if in.RepeatHours != nil {
		next.RepeatHours = *in.RepeatHours
	}
	if in.MaxPerHour != nil {
		next.MaxPerHour = *in.MaxPerHour
	}
	if in.SendResolved != nil {
		next.SendResolved = *in.SendResolved
	}
	if in.Chat != nil {
		next.Chat = *in.Chat
	}
	if in.PrivateSecrets != nil {
		next.PrivateSecrets = *in.PrivateSecrets
	}
	if in.SecretsInChat != nil {
		next.SecretsInChat = *in.SecretsInChat
	}
	if in.MMSecretsInChat != nil {
		next.MMSecretsInChat = *in.MMSecretsInChat
	}
	if in.Identity != nil {
		next.Identity = *in.Identity
	}
	if in.Model != nil {
		next.Model = *in.Model
	}
	var out alerts.Settings
	if in.Delivery != nil {
		next.Delivery = *in.Delivery
		out, err = s.alerts.PutSettings(r.Context(), id, next)
	} else {
		out, err = s.alerts.PutSettingsKeepDelivery(r.Context(), id, next)
	}
	switch {
	case errors.Is(err, alerts.ErrInvalid):
		return settingsErr(http.StatusBadRequest, "invalid_settings", strings.TrimPrefix(err.Error(), alerts.ErrInvalid.Error()+": "))
	case err != nil:
		return s.failed(err)
	}
	s.record(r, sess, audit.AlertSettings, id, audit.Success, alertSummary(out))
	writeSettingsJSON(w, http.StatusOK, out)
	return nil
}

// alertSummary is the audit detail of the settings, within the audit detail limit.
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
	priv := "off"
	if s.PrivateSecrets {
		priv = "on"
		if s.SecretsInChat {
			priv = "chat"
		}
		if s.MMSecretsInChat {
			priv += "+mmchat"
		}
	}
	resolved := "off"
	if s.SendResolved {
		resolved = "on"
	}
	out := fmt.Sprintf("rules=%s role=%s ns=%d chat=%s privateSecrets=%s repeat=%dh max=%d resolved=%s",
		strings.Join(on, ","), s.Identity.Role, len(s.Identity.Namespaces), chat, priv, s.RepeatHours, s.MaxPerHour, resolved)
	if s.Delivery != "" {
		out += " delivery=" + s.Delivery
	}
	return out
}

func (s *alertsAPI) putChannels(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var in alerts.ChannelsInput
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() || in.Channels == nil {
		return settingsErr(http.StatusBadRequest, "invalid_settings", "the request must be {\"channels\": [...]}")
	}
	if err := s.alerts.SetChannels(r.Context(), id, in, sess.Username); err != nil {
		switch {
		case errors.Is(err, alerts.ErrInvalid):
			return settingsErr(http.StatusBadRequest, "invalid_settings", strings.TrimPrefix(err.Error(), alerts.ErrInvalid.Error()+": "))
		case errors.Is(err, alerts.ErrConfigFromFile):
			return settingsErr(http.StatusConflict, "config_from_file", "the alert target comes from the deployment (alerts.*); change it there")
		case errors.Is(err, alerts.ErrTokenFromFile):
			return settingsErr(http.StatusConflict, "token_from_file", "the bot token comes from the deployment (alerts.*); change it there")
		case errors.Is(err, alerts.ErrNoTokenKey):
			return settingsErr(http.StatusNotImplemented, "token_unavailable", "this installation has no key to store a bot token with")
		}
		return s.failed(err)
	}
	enabledCount := 0
	for _, ch := range in.Channels {
		if ch.Enabled {
			enabledCount++
		}
	}
	s.record(r, sess, audit.AlertSettings, id, audit.Success, fmt.Sprintf("channels=%d enabled=%d", len(in.Channels), enabledCount))
	return s.writeView(w, r, id)
}

func (s *alertsAPI) clearShadowedChannel(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	cid := r.PathValue("cid")
	if err := s.alerts.ClearShadowedChannelFields(r.Context(), id, cid); err != nil {
		if errors.Is(err, alerts.ErrInvalid) {
			return settingsErr(http.StatusBadRequest, "invalid_settings", strings.TrimPrefix(err.Error(), alerts.ErrInvalid.Error()+": "))
		}
		return s.failed(err)
	}
	s.record(r, sess, audit.AlertSettings, id, audit.Success, "action=clear_shadowed_fields channel="+cid)
	return s.writeView(w, r, id)
}

// telegramChats lists the groups the bot of a Telegram channel sees and its
// status in each (super-admin only: it names every group the bot is in).
func (s *alertsAPI) telegramChats(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	// ?chatId= tests a typed chat ID before it is saved.
	var chatID int64
	if raw := r.URL.Query().Get("chatId"); raw != "" {
		if chatID, err = strconv.ParseInt(raw, 10, 64); err != nil || chatID >= 0 {
			return settingsErr(http.StatusBadRequest, "invalid", "chatId must be a negative group chat ID")
		}
	}
	v, err := s.alerts.TelegramChatsFor(r.Context(), id, r.PathValue("cid"), chatID)
	if err != nil {
		if errors.Is(err, alerts.ErrInvalid) {
			return settingsErr(http.StatusNotFound, "unknown_channel", strings.TrimPrefix(err.Error(), alerts.ErrInvalid.Error()+": "))
		}
		return s.failed(err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func (s *alertsAPI) linkCode(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if err := s.off(r, id); err != nil {
		return err
	}
	ch := strings.TrimSpace(r.URL.Query().Get("channel"))
	chID := strings.TrimSpace(r.URL.Query().Get("channelId"))
	code, expires, err := s.alerts.LinkCodeForChannel(r.Context(), id, ch, chID)
	if err != nil {
		if errors.Is(err, alerts.ErrConfigFromFile) {
			return settingsErr(http.StatusConflict, "config_from_file", "the alert target comes from the deployment (alerts.*); change it there")
		}
		if errors.Is(err, alerts.ErrInvalid) {
			return settingsErr(http.StatusBadRequest, "invalid_settings", strings.TrimPrefix(err.Error(), alerts.ErrInvalid.Error()+": "))
		}
		return s.failed(err)
	}
	var parts []string
	if ch != "" {
		parts = append(parts, "channel="+ch)
	}
	if chID != "" {
		parts = append(parts, "channelId="+chID)
	}
	s.record(r, sess, audit.AlertCode, id, audit.Success, strings.Join(parts, " "))
	writeSettingsJSON(w, http.StatusOK, map[string]string{"code": code, "expires": expires.Format(time.RFC3339)})
	return nil
}

func (s *alertsAPI) unlink(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	ch := strings.TrimSpace(r.URL.Query().Get("channel"))
	chID := strings.TrimSpace(r.URL.Query().Get("channelId"))
	if ch != "" && ch != alerts.ChannelTelegram && ch != alerts.ChannelMattermost {
		return settingsErr(http.StatusBadRequest, "invalid_settings", "channel must be telegram or mattermost")
	}
	if uerr := s.alerts.UnlinkChannel(r.Context(), id, ch, chID); uerr != nil {
		if errors.Is(uerr, alerts.ErrConfigFromFile) {
			return settingsErr(http.StatusConflict, "config_from_file", "the alert target comes from the deployment (alerts.*); change it there")
		}
		if errors.Is(uerr, alerts.ErrInvalid) {
			return settingsErr(http.StatusBadRequest, "invalid_settings", strings.TrimPrefix(uerr.Error(), alerts.ErrInvalid.Error()+": "))
		}
		return s.failed(uerr)
	}
	var parts []string
	if ch == alerts.ChannelMattermost {
		parts = append(parts, "channel=mattermost")
	}
	if chID != "" {
		parts = append(parts, "channelId="+chID)
	}
	s.record(r, sess, audit.TelegramUnlink, id, audit.Success, strings.Join(parts, " "))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *alertsAPI) test(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		if errors.Is(err, errNotYours) {
			s.record(r, sess, audit.AlertTest, id, audit.Denied, "reason="+auth.ErrClusterAdminRequired.Code)
		}
		return err
	}
	if err := s.off(r, id); err != nil {
		return err
	}
	var in struct {
		ChannelID string `json:"channelId"`
	}
	// Empty body (or {}) is allowed; reject malformed JSON or unknown fields.
	if r.Body != nil {
		raw, rerr := io.ReadAll(io.LimitReader(r.Body, 4<<10))
		if rerr == nil && len(strings.TrimSpace(string(raw))) > 0 {
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.DisallowUnknownFields()
			if derr := dec.Decode(&in); derr != nil || dec.More() {
				return settingsErr(http.StatusBadRequest, "invalid_settings", "the request is not valid")
			}
		}
	}
	if _, ok := s.limit.allow(sess.Username, s.now()); !ok {
		return settingsErr(http.StatusTooManyRequests, "rate_limited", "too many test messages; wait a minute")
	}
	detail := ""
	if in.ChannelID != "" {
		detail = "channelId=" + in.ChannelID
	}
	err = s.alerts.SendTestChannel(r.Context(), id, in.ChannelID)
	switch {
	case errors.Is(err, alerts.ErrNotLinked):
		msg := "no Telegram group is linked"
		if v, verr := s.alerts.View(r.Context(), id); verr == nil && (len(v.Channels) > 0 || v.Settings.Delivery == alerts.ChannelMattermost || v.Settings.Delivery == alerts.ChannelBoth || v.Mattermost.Configured) {
			msg = "no alert channel is linked or configured"
		}
		s.record(r, sess, audit.AlertTest, id, audit.Failure, strings.TrimSpace(detail+" reason=not_linked"))
		return settingsErr(http.StatusConflict, "not_linked", msg)
	case err != nil:
		s.record(r, sess, audit.AlertTest, id, audit.Failure, detail)
		// The errors of internal/alerts never carry the token.
		return settingsErr(http.StatusBadGateway, "telegram_failed", err.Error())
	}
	s.record(r, sess, audit.AlertTest, id, audit.Success, detail)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// alertName is how alert messages name a cluster: the label an administrator
// gave it (the only name the primary cluster can be given), else its display name.
func alertName(c clusters.Info) string {
	if c.Label != "" {
		return c.Label
	}
	return c.DisplayName
}
