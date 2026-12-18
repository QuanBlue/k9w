package alerts

import (
	"context"
	"errors"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/api/v2/models"
	"github.com/prometheus/alertmanager/dispatch"
	"github.com/prometheus/alertmanager/silence"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

// The alerts service is the Querier of API v2 (internal/alerts/am). It reads
// the stored state on any replica: the open conditions and the external
// alerts, the configuration and the silences. Silences are written with a
// compare-and-swap; the leader reads them at its next tick.

var _ am.Querier = (*Service)(nil)

var startedAt = time.Now()

// qstate is what a query reads of one cluster.
type qstate struct {
	cluster string
	conf    amConf
	route   *dispatch.Route
	now     time.Time
	// alerts are the routed alerts; sources only inhibit.
	alerts, sources []*alert.Alert
	sil             *am.Silences
	allChannels     []string
}

func (q *qstate) inhibition() *am.Inhibition {
	return am.NewInhibition(q.conf.cfg.InhibitRules, append(slices.Clone(q.alerts), q.sources...), q.now)
}

// channelsOf are the channel IDs receiver sends to.
func (q *qstate) channelsOf(receiver string) []string {
	if !q.conf.stored() {
		return slices.Clone(q.allChannels)
	}
	out := slices.Clone(q.conf.bindings[receiver].Channels)
	if out == nil {
		out = []string{}
	}
	return out
}

// queryCluster checks that cluster is one k9w knows.
func (s *Service) queryCluster(cluster string) (string, error) {
	cid, err := normCluster(cluster)
	if err != nil {
		return "", am.ErrNotFound
	}
	for _, c := range s.clusters() {
		if c.ID == cid {
			return cid, nil
		}
	}
	return "", am.ErrNotFound
}

func (s *Service) queryState(ctx context.Context, cluster string) (*qstate, error) {
	cid, err := s.queryCluster(cluster)
	if err != nil {
		return nil, err
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.settingsFromData(snap.Data, cid)
	if err != nil {
		return nil, err
	}
	rt, err := decode[runtime](snap.Data, clusterKey(cid, keyRuntime))
	if err != nil {
		return nil, err
	}
	sil, err := s.loadSilences(ctx, cid)
	if err != nil {
		return nil, err
	}
	q := &qstate{cluster: cid, conf: s.amConfigFor(ctx, cid, st), now: s.now(), sil: sil, allChannels: []string{}}
	q.route = dispatch.NewRoute(q.conf.cfg.Route, nil)
	for _, o := range rt.Open {
		if o.Kind != KindSecurity && (!st.Rules[o.Kind].Enabled || !st.Rules[o.Kind].matches(o.Namespace)) {
			continue
		}
		q.alerts = append(q.alerts, alertOf(o, st, q.now, 3*s.o.CheckEvery))
	}
	seen := map[model.Fingerprint]bool{}
	for _, a := range q.alerts {
		seen[a.Fingerprint()] = true
	}
	for _, a := range s.external(ctx, cid) {
		if !seen[a.Fingerprint()] {
			q.alerts = append(q.alerts, a)
		}
	}
	q.sources = s.inhibitSources(snap.Data, cid)
	if chs, err := s.channelsFromData(snap.Data, cid); err == nil {
		for _, ch := range chs {
			if ch.isEnabledForDelivery(st) {
				q.allChannels = append(q.allChannels, ch.rec.ID)
			}
		}
	}
	return q, nil
}

// inhibitSources are the alerts that only inhibit in cluster: the primary
// cluster's K9wClusterUnreachable about it, without its k9w_cluster label,
// so that the default rule mutes everything else of the cluster.
func (s *Service) inhibitSources(data map[string][]byte, cluster string) []*alert.Alert {
	if isPrimaryCluster(cluster) {
		return nil
	}
	var primary string
	for _, c := range s.clusters() {
		if c.Primary {
			primary = c.ID
		}
	}
	if primary == "" {
		primary = "default"
	}
	rt, err := decode[runtime](data, clusterKey(primary, keyRuntime))
	if err != nil {
		return nil
	}
	now := s.now()
	for _, o := range rt.Open {
		if o.Kind != KindClusterUnreachable || o.Name != cluster || o.Resolved {
			continue
		}
		return []*alert.Alert{alert.New(model.Alert{
			Labels: model.LabelSet{
				am.LabelAlertname: model.LabelValue(alertNames[KindClusterUnreachable]),
				am.LabelSeverity:  SeverityCritical,
				am.LabelSource:    am.SourceBuiltin,
			},
			StartsAt: o.FirstSeen, EndsAt: now.Add(3 * s.o.CheckEvery),
		}, now, false)}
	}
	return nil
}

type queried struct {
	a         *alert.Alert
	st        am.AlertStatus
	receivers []string
}

// matching returns the active alerts that pass f, sorted by fingerprint.
func (q *qstate) matching(f am.AlertFilter) ([]queried, error) {
	var re *regexp.Regexp
	if f.Receiver != "" {
		var err error
		// The caller anchors it (API v2 sends ^(?:…)$).
		if re, err = regexp.Compile(f.Receiver); err != nil {
			return nil, am.ErrInvalid
		}
	}
	in := q.inhibition()
	silAt := q.sil.At(q.now)
	var out []queried
	for _, a := range q.alerts {
		if a.ResolvedAt(q.now) {
			continue
		}
		qa := queried{a: a, st: am.AlertStatus{SilencedBy: silAt.SilencedBy(a.Labels), InhibitedBy: in.By(a.Labels)}}
		for _, r := range am.Routes(q.route, a.Labels) {
			if !slices.Contains(qa.receivers, r.Opts.Receiver) {
				qa.receivers = append(qa.receivers, r.Opts.Receiver)
			}
		}
		if !f.Active && len(qa.st.SilencedBy) == 0 && len(qa.st.InhibitedBy) == 0 {
			continue
		}
		if !f.Silenced && len(qa.st.SilencedBy) > 0 {
			continue
		}
		if !f.Inhibited && len(qa.st.InhibitedBy) > 0 {
			continue
		}
		if re != nil && !slices.ContainsFunc(qa.receivers, re.MatchString) {
			continue
		}
		ok := true
		for _, m := range f.Matchers {
			if !m.Matches(string(a.Labels[model.LabelName(m.Name)])) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, qa)
		}
	}
	slices.SortFunc(out, func(a, b queried) int { return strings.Compare(a.a.Fingerprint().String(), b.a.Fingerprint().String()) })
	return out, nil
}

// Status implements am.Querier.
func (s *Service) Status(ctx context.Context, cluster string) (*models.AlertmanagerStatus, error) {
	q, err := s.queryState(ctx, cluster)
	if err != nil {
		return nil, err
	}
	original := q.conf.cfg.String()
	ready := "ready"
	up := strfmt.DateTime(startedAt)
	version, revision, goVersion, empty := "unknown", "", "", ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		version, goVersion = bi.Main.Version, bi.GoVersion
		for _, kv := range bi.Settings {
			if kv.Key == "vcs.revision" {
				revision = kv.Value
			}
		}
	}
	return &models.AlertmanagerStatus{
		Cluster:     &models.ClusterStatus{Name: "k9w", Status: &ready, Peers: []*models.PeerStatus{}},
		Config:      &models.AlertmanagerConfig{Original: &original},
		Uptime:      &up,
		VersionInfo: &models.VersionInfo{Version: &version, Revision: &revision, GoVersion: &goVersion, Branch: &empty, BuildDate: &empty, BuildUser: &empty},
	}, nil
}

// Receivers implements am.Querier.
func (s *Service) Receivers(ctx context.Context, cluster string) ([]*models.Receiver, error) {
	q, err := s.queryState(ctx, cluster)
	if err != nil {
		return nil, err
	}
	out := make([]*models.Receiver, 0, len(q.conf.cfg.Receivers))
	for _, r := range q.conf.cfg.Receivers {
		n := r.Name
		out = append(out, &models.Receiver{Name: &n})
	}
	return out, nil
}

// Alerts implements am.Querier.
func (s *Service) Alerts(ctx context.Context, cluster string, f am.AlertFilter) (models.GettableAlerts, error) {
	q, err := s.queryState(ctx, cluster)
	if err != nil {
		return nil, err
	}
	ms, err := q.matching(f)
	if err != nil {
		return nil, err
	}
	out := models.GettableAlerts{}
	for _, m := range ms {
		out = append(out, am.GettableAlert(m.a, m.st, m.receivers))
	}
	return out, nil
}

// Groups implements am.Querier.
func (s *Service) Groups(ctx context.Context, cluster string, f am.AlertFilter) (models.AlertGroups, error) {
	q, err := s.queryState(ctx, cluster)
	if err != nil {
		return nil, err
	}
	// The receiver filter applies to the group's receiver.
	recv := f.Receiver
	f.Receiver = ""
	ms, err := q.matching(f)
	if err != nil {
		return nil, err
	}
	var re *regexp.Regexp
	if recv != "" {
		var err error
		if re, err = regexp.Compile("^(?:" + recv + ")$"); err != nil {
			return nil, am.ErrInvalid
		}
	}
	byFP := map[model.Fingerprint]queried{}
	var alerts []*alert.Alert
	for _, m := range ms {
		byFP[m.a.Fingerprint()] = m
		alerts = append(alerts, m.a)
	}
	out := models.AlertGroups{}
	for _, g := range am.GroupAlerts(q.route, alerts) {
		if re != nil && !re.MatchString(g.Opts.Receiver) {
			continue
		}
		name := g.Opts.Receiver
		ag := &models.AlertGroup{Labels: am.LabelSetToAPI(g.Labels), RouteLabels: am.LabelSetToAPI(g.Opts.Labels), Receiver: &models.ReceiverReference{Name: &name}}
		for _, a := range g.Alerts {
			m := byFP[a.Fingerprint()]
			ag.Alerts = append(ag.Alerts, am.GettableAlert(a, m.st, m.receivers))
		}
		out = append(out, ag)
	}
	return out, nil
}

// Silences implements am.Querier.
func (s *Service) Silences(ctx context.Context, cluster string) (models.GettableSilences, error) {
	cid, err := s.queryCluster(cluster)
	if err != nil {
		return nil, err
	}
	x, err := s.loadSilences(ctx, cid)
	if err != nil {
		return nil, err
	}
	all, err := x.All()
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := models.GettableSilences{}
	for _, sil := range all {
		g, err := am.GettableSilence(sil, now)
		if err != nil {
			continue
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b *models.GettableSilence) int { return strings.Compare(*a.ID, *b.ID) })
	return out, nil
}

// Silence implements am.Querier.
func (s *Service) Silence(ctx context.Context, cluster, id string) (*models.GettableSilence, error) {
	cid, err := s.queryCluster(cluster)
	if err != nil {
		return nil, err
	}
	x, err := s.loadSilences(ctx, cid)
	if err != nil {
		return nil, err
	}
	sil, err := x.Get(id)
	if errors.Is(err, silence.ErrNotFound) {
		return nil, am.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return am.GettableSilence(sil, s.now())
}

// PutSilence implements am.Querier. by, when set, is the author recorded
// instead of the createdBy of the body.
func (s *Service) PutSilence(ctx context.Context, cluster string, ps *models.PostableSilence, by string) (string, error) {
	cid, err := s.queryCluster(cluster)
	if err != nil {
		return "", err
	}
	sil, err := am.PostableSilence(ps, s.now())
	if err != nil {
		return "", err
	}
	if by != "" {
		sil.CreatedBy = by
	}
	var id string
	err = s.changeSilences(ctx, cid, func(x *am.Silences) error {
		var perr error
		id, perr = x.Put(sil, s.now())
		return perr
	})
	switch {
	case errors.Is(err, silence.ErrNotFound):
		return "", am.ErrNotFound
	case errors.Is(err, am.ErrSilenceLimit):
		return "", errors.Join(am.ErrInvalid, err)
	case err != nil && !errors.Is(err, am.ErrInvalid) && strings.HasPrefix(err.Error(), "am: "):
		return "", errors.Join(am.ErrInvalid, err)
	}
	return id, err
}

// ExpireSilence implements am.Querier.
func (s *Service) ExpireSilence(ctx context.Context, cluster, id string) error {
	cid, err := s.queryCluster(cluster)
	if err != nil {
		return err
	}
	err = s.changeSilences(ctx, cid, func(x *am.Silences) error { return x.Expire(id, s.now()) })
	if errors.Is(err, silence.ErrNotFound) {
		return am.ErrNotFound
	}
	return err
}
