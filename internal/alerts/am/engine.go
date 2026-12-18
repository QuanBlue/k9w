// Package am runs the alerts of one cluster on the packages of Prometheus
// Alertmanager (ADR 0029): the configuration (config), the routing tree
// (dispatch.Route), inhibit rules (inhibit.NewInhibitRule), silences,
// a notification log, time intervals and templates.
//
// Upstream's Dispatcher, Inhibitor and alert store run timers and caches on
// the wall clock. k9w drives the engine from its own clock (the alerts
// service's Now, which tests move by hours) at every tick of its leader:
// the caller keeps one timer per aggregation group with Alertmanager's
// group_wait, group_interval and repeat_interval, and the engine evaluates
// routes, inhibition and silences at the time it is given. In production
// both clocks are the same.
package am

import (
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/config"
	amcommoncfg "github.com/prometheus/alertmanager/config/common"
	"github.com/prometheus/alertmanager/dispatch"
	"github.com/prometheus/alertmanager/notify"
	"github.com/prometheus/common/model"
)

// Labels k9w sets on its own alerts.
const (
	LabelAlertname = model.AlertNameLabel
	LabelSeverity  = "severity"
	LabelNamespace = "namespace"
	// LabelKind is the k9w rule ("crashloop"); only built-in alerts have it.
	LabelKind = "k9w_kind"
	// LabelSource is "builtin" for k9w's rules.
	LabelSource = "k9w_source"
	// LabelName is the object name whatever its type, so that a mute of an
	// object (kind, namespace, name) is one silence.
	LabelName = "k9w_name"
	// LabelCluster names the cluster an alert of the primary cluster is about
	// (K9wClusterUnreachable).
	LabelCluster = "k9w_cluster"

	SourceBuiltin = "builtin"

	// AnnotationSummary and AnnotationDescription follow the Prometheus convention.
	AnnotationSummary     = "summary"
	AnnotationDescription = "description"

	// DefaultReceiver gets every alert in the generated configuration.
	DefaultReceiver = "default"
)

// Timing of the generated route.
type Timing struct {
	GroupWait, GroupInterval, RepeatInterval time.Duration
}

// Group is one aggregation group: the alerts a route puts together.
type Group struct {
	// Key is the group key of upstream ("{}:{alertname=\"X\"}").
	Key    string
	Labels model.LabelSet
	Opts   dispatch.RouteOpts
	Alerts []*alert.Alert
}

// Engine holds the alerts of one cluster and its configuration.
type Engine struct {
	mu      sync.Mutex
	cfg     *config.Config
	route   *dispatch.Route
	current map[model.Fingerprint]*alert.Alert
	// sources only inhibit; they are routed nowhere.
	sources []*alert.Alert
}

// NewEngine returns an engine with the given configuration.
func NewEngine(cfg *config.Config) *Engine {
	e := &Engine{current: map[model.Fingerprint]*alert.Alert{}}
	e.SetConfig(cfg)
	return e
}

// SetConfig replaces the configuration.
func (e *Engine) SetConfig(cfg *config.Config) {
	r := dispatch.NewRoute(cfg.Route, nil)
	e.mu.Lock()
	e.cfg, e.route = cfg, r
	e.mu.Unlock()
}

// Config is the configuration in force.
func (e *Engine) Config() *config.Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

// Close releases the engine.
func (e *Engine) Close() {}

// Sync makes alerts the alerts of the engine; sources only inhibit others.
func (e *Engine) Sync(alerts, sources []*alert.Alert) {
	next := make(map[model.Fingerprint]*alert.Alert, len(alerts))
	for _, a := range alerts {
		next[a.Fingerprint()] = a
	}
	e.mu.Lock()
	e.current, e.sources = next, sources
	e.mu.Unlock()
}

// Alerts returns the alerts of the last Sync.
func (e *Engine) Alerts() []*alert.Alert {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]*alert.Alert, 0, len(e.current))
	for _, a := range e.current {
		out = append(out, a)
	}
	return out
}

// Inhibition is the inhibit rules over the alerts of the last Sync at now.
func (e *Engine) Inhibition(now time.Time) *Inhibition {
	e.mu.Lock()
	all := make([]*alert.Alert, 0, len(e.current)+len(e.sources))
	for _, a := range e.current {
		all = append(all, a)
	}
	all = append(all, e.sources...)
	rules := e.cfg.InhibitRules
	e.mu.Unlock()
	return NewInhibition(rules, all, now)
}

// Groups routes the alerts of the last Sync as the dispatcher would, sorted
// by key. Alerts in a group keep the order of their fingerprints.
func (e *Engine) Groups() []Group {
	e.mu.Lock()
	route := e.route
	alerts := make([]*alert.Alert, 0, len(e.current))
	for _, a := range e.current {
		alerts = append(alerts, a)
	}
	e.mu.Unlock()
	return GroupAlerts(route, alerts)
}

// GroupAlerts puts alerts into the aggregation groups of route.
func GroupAlerts(route *dispatch.Route, alerts []*alert.Alert) []Group {
	alerts = slices.Clone(alerts)
	sort.Slice(alerts, func(i, j int) bool { return alerts[i].Fingerprint() < alerts[j].Fingerprint() })
	groups := map[string]*Group{}
	for _, a := range alerts {
		for _, r := range route.Match(a.Labels) {
			gl := groupLabels(a.Labels, r)
			key := r.Key() + ":" + gl.String()
			g := groups[key]
			if g == nil {
				g = &Group{Key: key, Labels: gl, Opts: r.RouteOpts}
				groups[key] = g
			}
			g.Alerts = append(g.Alerts, a)
		}
	}
	out := make([]Group, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b Group) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// groupLabels is dispatch's getGroupLabels, which is not exported.
func groupLabels(ls model.LabelSet, r *dispatch.Route) model.LabelSet {
	out := model.LabelSet{}
	for ln, lv := range ls {
		if _, ok := r.RouteOpts.GroupBy[ln]; ok || r.RouteOpts.GroupByAll {
			out[ln] = lv
		}
	}
	return out
}

// Muted says why an alert of a group is not notified.
type Muted struct {
	SilencedBy, InhibitedBy []string
}

// Silencer answers which silences mute a label set.
type Silencer interface {
	SilencedBy(ls model.LabelSet) []string
}

// Filter applies inhibition, then silences, to a group at now, as the mute
// stages of the notification pipeline. It returns the alerts left and why
// the others are muted.
func (e *Engine) Filter(g Group, in *Inhibition, sil Silencer) ([]*alert.Alert, map[model.Fingerprint]Muted) {
	var left []*alert.Alert
	muted := map[model.Fingerprint]Muted{}
	for _, a := range g.Alerts {
		var m Muted
		m.InhibitedBy = in.By(a.Labels)
		if len(m.InhibitedBy) == 0 && sil != nil {
			m.SilencedBy = sil.SilencedBy(a.Labels)
		}
		if len(m.InhibitedBy) > 0 || len(m.SilencedBy) > 0 {
			muted[a.Fingerprint()] = m
			continue
		}
		left = append(left, a)
	}
	return left, muted
}

// RouteMatch is one route an alert goes to.
type RouteMatch struct {
	GroupKey string
	Opts     dispatch.RouteOpts
	Labels   model.LabelSet
	// Continue: the route's continue, so its later siblings match too.
	Continue bool
}

// Routes are the routes ls goes to, with their group keys.
func (e *Engine) Routes(ls model.LabelSet) []RouteMatch {
	e.mu.Lock()
	route := e.route
	e.mu.Unlock()
	return Routes(route, ls)
}

// Routes are the routes of route that ls goes to.
func Routes(route *dispatch.Route, ls model.LabelSet) []RouteMatch {
	var out []RouteMatch
	for _, r := range route.Match(ls) {
		gl := groupLabels(ls, r)
		out = append(out, RouteMatch{GroupKey: r.Key() + ":" + gl.String(), Opts: r.RouteOpts, Labels: gl, Continue: r.Continue})
	}
	return out
}

// GroupKeys are the keys of the groups the routing tree puts ls in.
func (e *Engine) GroupKeys(ls model.LabelSet) []string {
	var out []string
	for _, r := range e.Routes(ls) {
		out = append(out, r.GroupKey)
	}
	return out
}

// TimeMuted says whether the time intervals of a route mute it at now,
// with upstream's rule (notify.MutedByTimeIntervals).
func TimeMuted(cfg *config.Config, opts dispatch.RouteOpts, now time.Time) bool {
	if len(opts.ActiveTimeIntervals) == 0 && len(opts.MuteTimeIntervals) == 0 {
		return false
	}
	active, mute, err := notify.MutedByTimeIntervals(Intervener(cfg), opts.ActiveTimeIntervals, opts.MuteTimeIntervals, now)
	return err == nil && (len(active) > 0 || len(mute) > 0)
}

// InhibitRules of a configuration.
func InhibitRules(cfg *config.Config) []amcommoncfg.InhibitRule { return cfg.InhibitRules }
