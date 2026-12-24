package am

import (
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/config"
	"github.com/prometheus/alertmanager/dispatch"
)

func TestEngineAccessors(t *testing.T) {
	cfg := DefaultConfig(timing)
	e := NewEngine(cfg)
	defer e.Close()
	if e.Config() != cfg || len(InhibitRules(cfg)) == 0 {
		t.Fatal("configuration not kept")
	}
	a := firing("A", "one", t0)
	e.Sync([]*alert.Alert{a}, []*alert.Alert{firing("Source", "x", t0)})
	// Sources only inhibit: they are not alerts of the engine.
	if got := e.Alerts(); len(got) != 1 || got[0] != a {
		t.Fatalf("alerts: %v", got)
	}
}

func TestNilInhibitionMutesNothing(t *testing.T) {
	var in *Inhibition
	if in.By(firing("A", "one", t0).Labels) != nil || in.Mutes(nil) {
		t.Fatal("a nil inhibition muted an alert")
	}
}

func TestTimeMutedFollowsBothKindsOfIntervals(t *testing.T) {
	cfg, err := config.Load("route:\n  receiver: r\nreceivers: [{name: r}]\n" +
		"mute_time_intervals:\n- name: old\n  time_intervals: [{times: [{start_time: '11:00', end_time: '13:00'}]}]\n")
	if err != nil {
		t.Fatal(err)
	}
	if TimeMuted(cfg, dispatch.RouteOpts{}, t0) {
		t.Error("a route without intervals is muted")
	}
	opts := dispatch.RouteOpts{MuteTimeIntervals: []string{"old"}}
	if !TimeMuted(cfg, opts, t0) {
		t.Error("not muted inside the older mute_time_intervals")
	}
	if TimeMuted(cfg, opts, t0.Add(3*time.Hour)) {
		t.Error("muted outside the interval")
	}
	if TimeMuted(cfg, dispatch.RouteOpts{MuteTimeIntervals: []string{"missing"}}, t0) {
		t.Error("an unknown interval muted the route")
	}
}
