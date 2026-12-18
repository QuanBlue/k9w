// Package am runs the alerts of one cluster on the packages of Prometheus
// Alertmanager (ADR 0029): an alert store (provider/mem), an inhibitor, the
// routing tree of dispatch, silences and a notification log.
//
// Upstream runs its timers, silences and notification log on the wall clock.
// k9w drives them from its own clock (the alerts service's Now, which tests
// move by hours), so the engine evaluates the routing tree at every tick of
// the caller and keeps silences and the notification log through their
// snapshot and merge interfaces, with timestamps taken from that clock. In
// production both clocks are the same.
package am

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/config"
	"github.com/prometheus/alertmanager/dispatch"
	"github.com/prometheus/alertmanager/eventrecorder"
	"github.com/prometheus/alertmanager/featurecontrol"
	"github.com/prometheus/alertmanager/inhibit"
	"github.com/prometheus/alertmanager/notify"
	"github.com/prometheus/alertmanager/provider/mem"
	"github.com/prometheus/client_golang/prometheus"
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

// DefaultConfig is the configuration k9w generates from its settings while
// no Alertmanager configuration is stored (P1): one receiver with every
// channel, grouped by alertname.
func DefaultConfig(t Timing) *config.Config {
	gw, gi, ri := model.Duration(t.GroupWait), model.Duration(t.GroupInterval), model.Duration(t.RepeatInterval)
	return &config.Config{
		Route: &config.Route{
			Receiver:       DefaultReceiver,
			GroupByStr:     []string{string(model.AlertNameLabel)},
			GroupBy:        []model.LabelName{model.AlertNameLabel},
			GroupWait:      &gw,
			GroupInterval:  &gi,
			RepeatInterval: &ri,
		},
		Receivers: []config.Receiver{{Name: DefaultReceiver}},
	}
}

// Group is one aggregation group: the alerts a route puts together.
type Group struct {
	// Key is the group key of upstream ("{}:{alertname=\"X\"}").
	Key    string
	Labels model.LabelSet
	Opts   dispatch.RouteOpts
	Alerts []*alert.Alert
}

// Engine holds the alerts of one cluster.
type Engine struct {
	log       *slog.Logger
	alerts    *mem.Alerts
	inhibitor *inhibit.Inhibitor
	metrics   *notify.Metrics
	cancel    context.CancelFunc
	done      chan struct{}

	mu      sync.Mutex
	route   *dispatch.Route
	current map[model.Fingerprint]*alert.Alert
}

// NewEngine starts an engine with the given configuration.
func NewEngine(cfg *config.Config, logger *slog.Logger) (*Engine, error) {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	ctx, cancel := context.WithCancel(context.Background())
	reg := prometheus.NewRegistry()
	// The store forgets resolved alerts after the GC interval; the caller
	// puts every alert again at each tick, so nothing waiting for a
	// "resolved" message is lost.
	alerts, err := mem.NewAlerts(ctx, 30*time.Minute, 0, nil, logger, eventrecorder.NopRecorder(), reg, featurecontrol.NoopFlags{})
	if err != nil {
		cancel()
		return nil, err
	}
	e := &Engine{
		log:     logger,
		alerts:  alerts,
		metrics: notify.NewMetrics(reg, featurecontrol.NoopFlags{}),
		cancel:  cancel,
		done:    make(chan struct{}),
		current: map[model.Fingerprint]*alert.Alert{},
	}
	e.inhibitor = inhibit.NewInhibitor(alerts, cfg.InhibitRules, logger, eventrecorder.NopRecorder())
	go func() {
		defer close(e.done)
		e.inhibitor.Run()
	}()
	// Run has set up its cancel function once loading is done, so Close can stop it.
	e.inhibitor.WaitForLoading()
	e.SetConfig(cfg)
	return e, nil
}

// SetConfig replaces the routing tree.
func (e *Engine) SetConfig(cfg *config.Config) {
	r := dispatch.NewRoute(cfg.Route, nil)
	e.mu.Lock()
	e.route = r
	e.mu.Unlock()
}

// Close stops the engine.
func (e *Engine) Close() {
	e.inhibitor.Stop()
	<-e.done
	e.cancel()
	e.alerts.Close()
}

// Sync makes alerts the alerts of the engine. An alert that is no longer
// given is put once more as resolved at now, so readers of the store see it
// end, and is then forgotten.
func (e *Engine) Sync(ctx context.Context, alerts []*alert.Alert, now time.Time) error {
	next := make(map[model.Fingerprint]*alert.Alert, len(alerts))
	for _, a := range alerts {
		next[a.Fingerprint()] = a
	}
	e.mu.Lock()
	var gone []*alert.Alert
	for fp, a := range e.current {
		if _, ok := next[fp]; !ok && !a.ResolvedAt(now) {
			ended := a.Alert
			ended.EndsAt = now
			gone = append(gone, alert.New(ended, now, false))
		}
	}
	e.current = next
	e.mu.Unlock()
	return e.alerts.Put(ctx, append(gone, alerts...)...)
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
	slices.SortFunc(out, func(a, b Group) int {
		switch {
		case a.Key < b.Key:
			return -1
		case a.Key > b.Key:
			return 1
		}
		return 0
	})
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

// Filter runs the mute stages of the notification pipeline on a group at
// now: inhibition, then silences. It returns the alerts left to notify.
func (e *Engine) Filter(ctx context.Context, g Group, now time.Time, silences notify.Muter) ([]*alert.Alert, error) {
	ctx = notify.WithNow(ctx, now)
	ctx = notify.WithGroupKey(ctx, g.Key)
	ctx = notify.WithGroupLabels(ctx, g.Labels)
	ctx = notify.WithReceiverName(ctx, g.Opts.Receiver)
	ctx = notify.WithRepeatInterval(ctx, g.Opts.RepeatInterval)
	stages := notify.MultiStage{notify.NewMuteStage(e.inhibitor, e.metrics)}
	if silences != nil {
		stages = append(stages, notify.NewMuteStage(silences, e.metrics))
	}
	_, out, err := stages.Exec(ctx, e.log, g.Alerts...)
	return out, err
}

// GroupKeys are the keys of the groups the routing tree puts ls in.
func (e *Engine) GroupKeys(ls model.LabelSet) []string {
	e.mu.Lock()
	route := e.route
	e.mu.Unlock()
	var out []string
	for _, r := range route.Match(ls) {
		out = append(out, r.Key()+":"+groupLabels(ls, r).String())
	}
	return out
}
