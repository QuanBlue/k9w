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
)

// The Alertmanager configuration of a cluster: set in the console (stored
// under cluster.<id>.amconfig of the engine store), or generated from the
// settings while none is stored. Helm (alerts.clusters.<id>.config and
// .bindings in the deployment alerts file) may set some top-level sections
// and the bindings: those are locked, the others stay the console's.

// Engine-store keys of a cluster.
const (
	keyAMConfig  = "amconfig"
	keyAMHistory = "amhistory"
	keyAMSource  = "amsource"
)

// Where a configuration comes from.
const (
	ConfigDefault = "default"
	ConfigStored  = "stored"
	ConfigHelm    = "helm"
)

// amConf is the configuration in force for a cluster.
type amConf struct {
	cfg      *config.Config
	source   string
	bindings am.Bindings
	// generated: the receivers are the generated ones, which send to every
	// enabled channel; the bindings are not used.
	generated bool
	// hash tells configurations apart, for the engine.
	hash string
	// err says why a stored or Helm configuration is not in force.
	err string
}

// stored says whether the receivers are the admin's, not generated.
func (c amConf) stored() bool { return !c.generated }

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

// helmAM is what the deployment sets for a cluster.
type helmAM struct {
	// YAML holds the locked top-level sections ("" none).
	YAML string
	// Bindings are locked when HasBindings.
	Bindings    am.Bindings
	HasBindings bool
}

func (h helmAM) any() bool { return strings.TrimSpace(h.YAML) != "" || h.HasBindings }

// sections are the locked top-level sections; "yaml" when they cannot be read.
func (h helmAM) sections() []string {
	if strings.TrimSpace(h.YAML) == "" {
		return nil
	}
	secs, err := am.Sections(h.YAML)
	if err != nil {
		return []string{am.LockYAML}
	}
	return secs
}

// locked names what the deployment sets, for the console.
func (h helmAM) locked() []string {
	out := h.sections()
	if h.HasBindings {
		out = append(out, am.LockBindings)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// helmAM is what Helm sets for cluster.
func (s *Service) helmAM(cluster string) helmAM {
	if s.o.ConfigFile == "" {
		return helmAM{}
	}
	raw, err := readAlertsConfigBytes(s.o.ConfigFile)
	if err != nil {
		return helmAM{}
	}
	var doc struct {
		Alertmanager struct {
			Clusters map[string]struct {
				Config   string       `json:"config"`
				Bindings *am.Bindings `json:"bindings"`
			} `json:"clusters"`
		} `json:"alertmanager"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return helmAM{}
	}
	c := doc.Alertmanager.Clusters[cluster]
	h := helmAM{YAML: c.Config}
	if c.Bindings != nil {
		h.Bindings, h.HasBindings = am.NormBindings(*c.Bindings), true
	}
	return h
}

// intended is the configuration text and bindings of cluster before
// validation, and where they come from ("" text: the generated one).
func (s *Service) intended(d *am.Stored, h helmAM, t am.Timing) (text string, b am.Bindings, source string, generated bool) {
	source, generated = ConfigDefault, true
	if d != nil {
		b = d.Bindings
		if strings.TrimSpace(d.YAML) != "" {
			text, source, generated = d.YAML, ConfigStored, false
		}
	}
	if h.HasBindings {
		b, generated = h.Bindings, false
	}
	if strings.TrimSpace(h.YAML) != "" {
		if slices.Contains(h.sections(), "receivers") || slices.Contains(h.sections(), am.LockYAML) {
			generated = false
		}
		base := text
		if base == "" {
			base = am.DefaultYAML(t)
		}
		merged, err := am.MergeLocked(base, h.YAML)
		if err != nil {
			merged = h.YAML // ParseConfig reports what is wrong
		}
		text = merged
	}
	if h.any() {
		source = ConfigHelm
	}
	if generated && text == "" {
		b = nil
	}
	return text, b, source, generated
}

// amConfigFor is the configuration in force for cluster.
func (s *Service) amConfigFor(ctx context.Context, cluster string, st Settings) amConf {
	d, err := s.storedAMConfig(ctx, cluster)
	var conf amConf
	if err != nil {
		conf.err = err.Error()
	}
	t := s.amTiming(st)
	text, b, source, generated := s.intended(d, s.helmAM(cluster), t)
	if text != "" {
		cfg, h, perr := parseCached(text, b)
		if perr == nil {
			return amConf{cfg: cfg, source: source, bindings: b, generated: generated, hash: h}
		}
		conf.err = "the " + source + " configuration is not used: " + perr.Error()
		s.log.Warn("alerts: the Alertmanager configuration is not valid; the generated one is used", "cluster", cluster, "source", source, "err", perr)
	}
	conf.cfg = am.DefaultConfig(t)
	conf.source = ConfigDefault
	conf.generated = true
	conf.hash = "default/" + t.GroupWait.String() + "/" + t.GroupInterval.String() + "/" + t.RepeatInterval.String()
	return conf
}

// ConfigView is the Alertmanager configuration of a cluster for the console.
type ConfigView struct {
	Cluster string `json:"cluster"`
	// YAML is the configuration in force; for the generated one, what k9w
	// generates from the settings.
	YAML     string      `json:"yaml"`
	Bindings am.Bindings `json:"bindings"`
	// Source is default, stored or helm. Locked names what Helm sets: its
	// top-level sections and "bindings" ("yaml" when the sections cannot
	// be read).
	Source    string    `json:"source"`
	Locked    []string  `json:"locked"`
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
	h := s.helmAM(cid)
	conf := s.amConfigFor(ctx, cid, st)
	text, b, source, _ := s.intended(d, h, s.amTiming(st))
	v := ConfigView{
		Cluster: cid, Source: source, Error: conf.err, Locked: h.locked(),
		DefaultInhibitRules: am.DefaultInhibitRules, HasInhibitRules: len(conf.cfg.InhibitRules) > 0,
		Bindings: am.Bindings{},
	}
	v.YAML = text
	if v.YAML == "" {
		v.YAML = am.DefaultYAML(s.amTiming(st))
	}
	if b != nil {
		v.Bindings = b
	}
	if d != nil {
		v.UpdatedBy, v.UpdatedAt = d.UpdatedBy, d.UpdatedAt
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

// ErrConfigLocked: Helm sets the part of the configuration a change touches.
var ErrConfigLocked = errors.New("alerts: this part of the Alertmanager configuration is set by Helm")

// ConfigChange describes a saved configuration for the audit log.
type ConfigChange struct {
	Receivers []string
	// Webhooks are the hosts of the webhook URLs, by receiver.
	Webhooks map[string][]string
	// Bindings are the channels of each receiver.
	Bindings map[string][]string
	Reset    bool
}

// PutAMConfig stores the configuration of cluster. The sections and bindings
// Helm sets are kept as Helm has them: the same values (or none) may be
// sent, others are refused with ErrConfigLocked. checkURL checks a webhook
// address (nil: the outbound address rules).
func (s *Service) PutAMConfig(ctx context.Context, cluster, yaml string, b am.Bindings, by string, checkURL func(string) error) (ConfigChange, error) {
	cid, err := normCluster(cluster)
	if err != nil {
		return ConfigChange{}, err
	}
	if checkURL == nil {
		pol := s.mmNetPolicy()
		checkURL = func(u string) error { return pol.CheckServer(ctx, u) }
	}
	b = am.NormBindings(b)
	h := s.helmAM(cid)
	if secs := h.sections(); len(secs) > 0 {
		if slices.Contains(secs, am.LockYAML) {
			if strings.TrimSpace(yaml) != "" && yaml != h.YAML {
				return ConfigChange{}, ErrConfigLocked
			}
			yaml = ""
		} else {
			changed, err := am.ChangedSections(yaml, h.YAML)
			if err != nil {
				return ConfigChange{}, err
			}
			if len(changed) > 0 {
				return ConfigChange{}, fmt.Errorf("%w: %s", ErrConfigLocked, strings.Join(changed, ", "))
			}
			if yaml, err = am.StripSections(yaml, secs); err != nil {
				return ConfigChange{}, err
			}
		}
	}
	if h.HasBindings {
		if len(b) > 0 && !sameBindings(b, h.Bindings) {
			return ConfigChange{}, fmt.Errorf("%w: bindings", ErrConfigLocked)
		}
		b = nil
	}
	if !h.any() && strings.TrimSpace(yaml) == "" {
		return ConfigChange{}, &am.ConfigError{Message: "the configuration is empty"}
	}
	st, err := s.Settings(ctx, cid)
	if err != nil {
		return ConfigChange{}, err
	}
	doc := am.Stored{YAML: yaml, Bindings: b, UpdatedBy: by, UpdatedAt: s.now().UTC()}
	text, eb, _, _ := s.intended(&doc, h, s.amTiming(st))
	if text == "" {
		text = am.DefaultYAML(s.amTiming(st))
	}
	known := map[string]bool{}
	for _, c := range s.configChannels(ctx, cid) {
		known[c.ID] = true
	}
	cfg, err := am.ParseConfig(text, eb, am.Checks{Channel: func(id string) bool { return known[id] }, URL: checkURL, Save: true})
	if err != nil {
		return ConfigChange{}, err
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return ConfigChange{}, err
	}
	if err := s.mutateAM(ctx, clusterKey(cid, keyAMConfig), func([]byte) ([]byte, error) { return raw, nil }); err != nil {
		return ConfigChange{}, err
	}
	s.Kick()
	return describeConfig(cfg, eb), nil
}

func sameBindings(a, b am.Bindings) bool {
	aj, _ := json.Marshal(am.NormBindings(a))
	bj, _ := json.Marshal(am.NormBindings(b))
	return string(aj) == string(bj)
}

// DeleteAMConfig drops the console's configuration: the generated one (with
// what Helm sets) applies again.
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
	return strings.Join(parts, ", ") // audit details allow no ";"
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
	// Continue: the route lets the alert go on to its next siblings.
	Continue bool `json:"continue"`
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
		if !model.LegacyValidation.IsValidLabelName(k) || !lv.IsValid() || len(labels) > 64 {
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
	out := RouteTest{Routes: []RouteResult{}, SilencedBy: []string{}, InhibitedBy: []string{}}
	for _, r := range am.Routes(q.route, ls) {
		rr := RouteResult{
			Receiver: r.Opts.Receiver, GroupByAll: r.Opts.GroupByAll, GroupBy: []string{},
			GroupWait: model.Duration(r.Opts.GroupWait).String(), GroupInterval: model.Duration(r.Opts.GroupInterval).String(),
			RepeatInterval: model.Duration(r.Opts.RepeatInterval).String(), Continue: r.Continue,
			Channels: q.channelsOf(r.Opts.Receiver), TimeMuted: am.TimeMuted(q.conf.cfg, r.Opts, q.now),
		}
		for ln := range r.Opts.GroupBy {
			rr.GroupBy = append(rr.GroupBy, string(ln))
		}
		sort.Strings(rr.GroupBy)
		if rr.GroupByAll {
			rr.GroupBy = []string{"..."}
		}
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

// HistoryEntry is a history record as the console shows it.
type HistoryEntry struct {
	am.Record
	// Detail says what silenced or inhibited the alert, or why a send failed.
	Detail string `json:"detail,omitempty"`
}

// HistoryQuery selects history records, newest first.
type HistoryQuery struct {
	// Fingerprint "" is every alert.
	Fingerprint string
	// Before, when set, takes only records older than it.
	Before time.Time
	// BeforeSequence also takes records at Before with a lower sequence.
	BeforeSequence uint64
	// Limit is the most records (0: all).
	Limit int
}

// History returns the history of cluster, newest first, and whether older
// records match too.
func (s *Service) History(ctx context.Context, cluster string, hq HistoryQuery) ([]HistoryEntry, bool, error) {
	cid, err := normCluster(cluster)
	if err != nil {
		return nil, false, err
	}
	raw, err := s.readAM(ctx, clusterKey(cid, keyAMHistory))
	if err != nil {
		return nil, false, err
	}
	rs, err := am.DecodeHistory(raw)
	if err != nil {
		return nil, false, err
	}
	out := make([]HistoryEntry, 0, min(len(rs), max(hq.Limit, 0)))
	for i := len(rs) - 1; i >= 0; i-- {
		r := rs[i]
		if hq.Fingerprint != "" && r.Fingerprint != hq.Fingerprint {
			continue
		}
		if !hq.Before.IsZero() && (r.At.After(hq.Before) || r.At.Equal(hq.Before) && r.Sequence >= hq.BeforeSequence) {
			continue
		}
		if hq.Limit > 0 && len(out) >= hq.Limit {
			return out, true, nil
		}
		out = append(out, HistoryEntry{Record: r, Detail: historyDetail(r)})
	}
	return out, false, nil
}

func historyDetail(r am.Record) string {
	switch {
	case r.Error != "":
		return r.Error
	case len(r.SilencedBy) > 0:
		return "silenced by " + strings.Join(r.SilencedBy, ", ")
	case len(r.InhibitedBy) > 0:
		return "inhibited by " + strings.Join(r.InhibitedBy, ", ")
	}
	return ""
}
