package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/alertmanager/config"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/clusters"
)

// The Alertmanager configuration of a cluster: set in the console (stored
// under cluster.<id>.amconfig of the engine store), set by Helm
// (alerts.clusters.<id>.config in the deployment alerts file, which locks
// the YAML), or generated from the settings while neither is.

// Engine-store keys of a cluster.
const (
	keyAMConfig  = "amconfig"
	keyAMHistory = "amhistory"
	keyAMSource  = "amsource"
)

// Where a configuration comes from.
const (
	ConfigDefault = "default"
	ConfigConsole = "console"
	ConfigHelm    = "helm"
)

// amConf is the configuration in force for a cluster.
type amConf struct {
	cfg      *config.Config
	source   string
	bindings am.Bindings
	// hash tells configurations apart, for the engine.
	hash string
	// err says why a stored or Helm configuration is not in force.
	err string
}

// stored says whether the configuration is the admin's, not generated.
func (c amConf) stored() bool { return c.source != ConfigDefault }

// amTiming is the generated route's timing: group_wait is Window (30s).
// groupInterval is the group_interval of the default configuration.
const groupInterval = 5 * time.Minute

func (s *Service) amTiming(st Settings) am.Timing {
	return am.Timing{GroupWait: s.o.Window, GroupInterval: groupInterval, RepeatInterval: time.Duration(st.RepeatHours) * time.Hour}
}

// amCfgCache keeps parsed configurations by hash.
var amCfgCache sync.Map // string -> *config.Config

func parseCached(yaml string, b am.Bindings) (*config.Config, string, error) {
	bj, _ := json.Marshal(b)
	sum := sha256.Sum256(append([]byte(yaml+"\x00"), bj...))
	h := fmt.Sprintf("%x", sum[:12])
	if c, ok := amCfgCache.Load(h); ok {
		return c.(*config.Config), h, nil
	}
	cfg, err := am.ParseConfig(yaml, b, am.Checks{})
	if err != nil {
		return nil, h, err
	}
	amCfgCache.Store(h, cfg)
	return cfg, h, nil
}

// storedAMConfig is the console's document of cluster (nil: none).
func (s *Service) storedAMConfig(ctx context.Context, cluster string) (*am.Stored, error) {
	raw, err := s.readAM(ctx, clusterKey(cluster, keyAMConfig))
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	var d am.Stored
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("alerts: the stored Alertmanager configuration cannot be read: %w", err)
	}
	return &d, nil
}

// amConfigFor is the configuration in force for cluster.
func (s *Service) amConfigFor(ctx context.Context, cluster string, st Settings) amConf {
	d, err := s.storedAMConfig(ctx, cluster)
	var conf amConf
	if err != nil {
		conf.err = err.Error()
	}
	yaml, source := "", ConfigDefault
	var b am.Bindings
	if d != nil {
		b = d.Bindings
		if strings.TrimSpace(d.YAML) != "" {
			yaml, source = d.YAML, ConfigConsole
		}
	}
	if h := s.helmAMConfig(cluster); h != "" {
		yaml, source = h, ConfigHelm
	}
	if yaml != "" {
		cfg, h, perr := parseCached(yaml, b)
		if perr == nil {
			return amConf{cfg: cfg, source: source, bindings: b, hash: h}
		}
		conf.err = "the " + source + " configuration is not used: " + perr.Error()
		s.log.Warn("alerts: the Alertmanager configuration is not valid; the generated one is used", "cluster", cluster, "source", source, "err", perr)
	}
	t := s.amTiming(st)
	conf.cfg = am.DefaultConfig(t)
	conf.source = ConfigDefault
	conf.hash = "default/" + t.GroupWait.String() + "/" + t.GroupInterval.String() + "/" + t.RepeatInterval.String()
	return conf
}

// helmAMConfig is the YAML Helm sets for cluster ("" none).
func (s *Service) helmAMConfig(cluster string) string {
	if s.o.ConfigFile == "" {
		return ""
	}
	raw, err := readAlertsConfigBytes(s.o.ConfigFile)
	if err != nil {
		return ""
	}
	var doc struct {
		Alertmanager struct {
			Clusters map[string]struct {
				Config string `json:"config"`
			} `json:"clusters"`
		} `json:"alertmanager"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	return doc.Alertmanager.Clusters[cluster].Config
}

// ConfigView is the Alertmanager configuration of a cluster for the console.
type ConfigView struct {
	Cluster string `json:"cluster"`
	// YAML is the configuration in force; for the generated one, what k9w
	// generates from the settings.
	YAML     string      `json:"yaml"`
	Bindings am.Bindings `json:"bindings"`
	// Source is default, console or helm. Locked: Helm sets the YAML.
	Source    string    `json:"source"`
	Locked    bool      `json:"locked"`
	UpdatedBy string    `json:"updatedBy,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
	// Error says why the stored or Helm configuration is not in force.
	Error string `json:"error,omitempty"`
	// TemplateErrors are the last template failure of each receiver.
	TemplateErrors map[string]string `json:"templateErrors,omitempty"`
	// DefaultInhibitRules is the block of default inhibit_rules, offered when
	// a configuration has none.
	DefaultInhibitRules string `json:"defaultInhibitRules"`
	HasInhibitRules     bool   `json:"hasInhibitRules"`
	// Channels are the channels a receiver may be bound to.
	Channels []ConfigChannel `json:"channels"`
}

// ConfigChannel is a channel of the cluster.
type ConfigChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// AMConfig returns the configuration view of cluster.
func (s *Service) AMConfig(ctx context.Context, cluster string) (ConfigView, error) {
	cid, err := normCluster(cluster)
	if err != nil {
		return ConfigView{}, err
	}
	st, err := s.Settings(ctx, cid)
	if err != nil {
		return ConfigView{}, err
	}
	d, err := s.storedAMConfig(ctx, cid)
	if err != nil {
		return ConfigView{}, err
	}
	conf := s.amConfigFor(ctx, cid, st)
	v := ConfigView{
		Cluster: cid, Source: conf.source, Error: conf.err, Locked: s.helmAMConfig(cid) != "",
		DefaultInhibitRules: am.DefaultInhibitRules, HasInhibitRules: len(conf.cfg.InhibitRules) > 0,
		Bindings: am.Bindings{},
	}
	switch conf.source {
	case ConfigHelm:
		v.YAML = s.helmAMConfig(cid)
	case ConfigConsole:
		v.YAML = d.YAML
	default:
		v.YAML = am.DefaultYAML(s.amTiming(st))
	}
	if d != nil {
		v.UpdatedBy, v.UpdatedAt = d.UpdatedBy, d.UpdatedAt
		if d.Bindings != nil {
			v.Bindings = d.Bindings
		}
	}
	v.Channels = s.configChannels(ctx, cid)
	if rt, err := read[runtime](ctx, s.o.Backend, clusterKey(cid, keyRuntime)); err == nil && len(rt.Status.TemplateErrors) > 0 {
		v.TemplateErrors = rt.Status.TemplateErrors
	}
	return v, nil
}

func (s *Service) configChannels(ctx context.Context, cluster string) []ConfigChannel {
	out := []ConfigChannel{}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return out
	}
	chs, err := s.channelsFromData(snap.Data, cluster)
	if err != nil {
		return out
	}
	for _, ch := range chs {
		out = append(out, ConfigChannel{ID: ch.rec.ID, Name: ch.displayName(), Type: ch.rec.Type})
	}
	return out
}

// ErrConfigLocked: Helm sets the YAML of the cluster.
var ErrConfigLocked = errors.New("alerts: the Alertmanager configuration is set by Helm")

// ConfigChange describes a saved configuration for the audit log.
type ConfigChange struct {
	Receivers []string
	// Webhooks are the hosts of the webhook URLs, by receiver.
	Webhooks map[string][]string
	// Bindings are the channels of each receiver.
	Bindings map[string][]string
	Reset    bool
}

// PutAMConfig stores the configuration of cluster. yaml "" with Helm's lock
// keeps Helm's YAML and changes only the bindings. checkURL checks a webhook
// address (nil: none).
func (s *Service) PutAMConfig(ctx context.Context, cluster, yaml string, b am.Bindings, by string, checkURL func(string) error) (ConfigChange, error) {
	cid, err := normCluster(cluster)
	if err != nil {
		return ConfigChange{}, err
	}
	b = am.NormBindings(b)
	helm := s.helmAMConfig(cid)
	if helm != "" {
		if strings.TrimSpace(yaml) != "" && yaml != helm {
			return ConfigChange{}, ErrConfigLocked
		}
		yaml = ""
	}
	known := map[string]bool{}
	for _, c := range s.configChannels(ctx, cid) {
		known[c.ID] = true
	}
	effective := yaml
	if helm != "" {
		effective = helm
	}
	if strings.TrimSpace(effective) == "" {
		return ConfigChange{}, &am.ConfigError{Message: "the configuration is empty"}
	}
	cfg, err := am.ParseConfig(effective, b, am.Checks{Channel: func(id string) bool { return known[id] }, URL: checkURL})
	if err != nil {
		return ConfigChange{}, err
	}
	doc := am.Stored{YAML: yaml, Bindings: b, UpdatedBy: by, UpdatedAt: s.now().UTC()}
	raw, err := json.Marshal(doc)
	if err != nil {
		return ConfigChange{}, err
	}
	if err := s.mutateAM(ctx, clusterKey(cid, keyAMConfig), func([]byte) ([]byte, error) { return raw, nil }); err != nil {
		return ConfigChange{}, err
	}
	s.Kick()
	return describeConfig(cfg, b), nil
}

// DeleteAMConfig drops the console's configuration: the generated one (or
// Helm's) applies again.
func (s *Service) DeleteAMConfig(ctx context.Context, cluster string) error {
	cid, err := normCluster(cluster)
	if err != nil {
		return err
	}
	return s.mutateAM(ctx, clusterKey(cid, keyAMConfig), func([]byte) ([]byte, error) { return nil, nil })
}

func describeConfig(cfg *config.Config, b am.Bindings) ConfigChange {
	c := ConfigChange{Webhooks: map[string][]string{}, Bindings: map[string][]string{}}
	for _, r := range cfg.Receivers {
		c.Receivers = append(c.Receivers, r.Name)
		for _, w := range r.WebhookConfigs {
			host := string(w.URL)
			if i := strings.Index(host, "://"); i >= 0 {
				host = host[i+3:]
			}
			if i := strings.IndexAny(host, "/?#"); i >= 0 {
				host = host[:i]
			}
			c.Webhooks[r.Name] = append(c.Webhooks[r.Name], host)
		}
	}
	for name, bd := range b {
		c.Bindings[name] = slices.Clone(bd.Channels)
	}
	return c
}

// Summary is the audit detail of a change.
func (c ConfigChange) Summary() string {
	var parts []string
	names := slices.Clone(c.Receivers)
	sort.Strings(names)
	for _, n := range names {
		p := "receiver=" + n
		if w := c.Webhooks[n]; len(w) > 0 {
			p += " webhooks=" + strings.Join(w, ",")
		}
		if ch := c.Bindings[n]; len(ch) > 0 {
			p += " channels=" + strings.Join(ch, ",")
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "; ")
}

// RouteTest is where alerts with some labels would go.
type RouteTest struct {
	Routes      []RouteResult `json:"routes"`
	SilencedBy  []string      `json:"silencedBy"`
	InhibitedBy []string      `json:"inhibitedBy"`
}

// RouteResult is one matched route.
type RouteResult struct {
	Receiver       string   `json:"receiver"`
	GroupBy        []string `json:"groupBy"`
	GroupByAll     bool     `json:"groupByAll,omitempty"`
	GroupWait      string   `json:"groupWait"`
	GroupInterval  string   `json:"groupInterval"`
	RepeatInterval string   `json:"repeatInterval"`
	// Channels are the k9w channels of the receiver; Webhooks counts its webhooks.
	Channels []string `json:"channels"`
	Webhooks int      `json:"webhooks"`
	// TimeMuted: the route's time intervals mute it now.
	TimeMuted bool `json:"timeMuted,omitempty"`
}

// TestRoute routes labels through the configuration in force and says
// whether an alert with them would be silenced or inhibited now.
func (s *Service) TestRoute(ctx context.Context, cluster string, labels map[string]string) (RouteTest, error) {
	cid, err := normCluster(cluster)
	if err != nil {
		return RouteTest{}, err
	}
	ls := model.LabelSet{}
	for k, v := range labels {
		ln, lv := model.LabelName(k), model.LabelValue(v)
		if !ln.IsValid() || !lv.IsValid() || len(labels) > 64 {
			return RouteTest{}, invalidf("invalid label %q", clipRunes(k, 64))
		}
		ls[ln] = lv
	}
	if len(ls) == 0 {
		return RouteTest{}, invalidf("give at least one label")
	}
	q, err := s.queryState(ctx, cid)
	if err != nil {
		return RouteTest{}, err
	}
	out := RouteTest{SilencedBy: []string{}, InhibitedBy: []string{}}
	for _, r := range am.Routes(q.route, ls) {
		rr := RouteResult{
			Receiver: r.Opts.Receiver, GroupByAll: r.Opts.GroupByAll, GroupBy: []string{},
			GroupWait: model.Duration(r.Opts.GroupWait).String(), GroupInterval: model.Duration(r.Opts.GroupInterval).String(),
			RepeatInterval: model.Duration(r.Opts.RepeatInterval).String(),
			Channels:       q.channelsOf(r.Opts.Receiver), TimeMuted: am.TimeMuted(q.conf.cfg, r.Opts, q.now),
		}
		for ln := range r.Opts.GroupBy {
			rr.GroupBy = append(rr.GroupBy, string(ln))
		}
		sort.Strings(rr.GroupBy)
		for _, rc := range q.conf.cfg.Receivers {
			if rc.Name == r.Opts.Receiver {
				rr.Webhooks = len(rc.WebhookConfigs)
			}
		}
		out.Routes = append(out.Routes, rr)
	}
	if s := q.sil.At(q.now).SilencedBy(ls); len(s) > 0 {
		out.SilencedBy = s
	}
	if in := q.inhibition().By(ls); len(in) > 0 {
		out.InhibitedBy = in
	}
	return out, nil
}

// History returns the history of cluster, newest first; fingerprint "" all.
func (s *Service) History(ctx context.Context, cluster, fingerprint string, limit int) ([]am.Record, error) {
	cid, err := normCluster(cluster)
	if err != nil {
		return nil, err
	}
	raw, err := s.readAM(ctx, clusterKey(cid, keyAMHistory))
	if err != nil {
		return nil, err
	}
	rs, err := am.DecodeHistory(raw)
	if err != nil {
		return nil, err
	}
	out := make([]am.Record, 0, len(rs))
	for i := len(rs) - 1; i >= 0; i-- {
		if fingerprint != "" && rs[i].Fingerprint != fingerprint {
			continue
		}
		out = append(out, rs[i])
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// isDefaultCluster says whether id is the primary cluster.
func isDefaultCluster(id string) bool { return id == clusters.DefaultID }
