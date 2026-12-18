package app

import (
	"context"
	"encoding/json"
	"github.com/QuanBlue/k9w/internal/alerts/ampull"
	"net/http"
	"testing"
)

// The pull switch and status of a cluster (GET and PUT .../alerts/pull).
func TestAlertsPullSwitchAndStatus(t *testing.T) {
	e := newClusterEnvWithDeps(t, "", nil)
	c := adminClient(t, e)

	var v struct {
		Cluster         string `json:"cluster"`
		Enabled         bool   `json:"enabled"`
		IntervalSeconds int    `json:"intervalSeconds"`
		Alerts          int    `json:"alerts"`
		Writable        bool   `json:"writable"`
	}
	get := func() {
		t.Helper()
		r := c.do(http.MethodGet, "/api/admin/clusters/default/alerts/pull", "")
		if r.status != http.StatusOK {
			t.Fatalf("GET = %d %s", r.status, r.body)
		}
		v.Enabled = true
		if err := json.Unmarshal([]byte(r.body), &v); err != nil {
			t.Fatal(err)
		}
	}
	get()
	if v.Enabled || v.Cluster != "default" || v.IntervalSeconds != 30 || v.Alerts != 0 {
		t.Fatalf("initial status = %+v", v)
	}

	r := c.do(http.MethodPut, "/api/admin/clusters/default/alerts/pull", `{"enabled":true}`)
	if r.status != http.StatusOK {
		t.Fatalf("PUT = %d %s", r.status, r.body)
	}
	get()
	if !v.Enabled {
		t.Fatalf("the switch did not stick: %+v", v)
	}
	if r := c.do(http.MethodPut, "/api/admin/clusters/default/alerts/pull", `{"enabled":false}`); r.status != http.StatusOK {
		t.Fatalf("PUT off = %d %s", r.status, r.body)
	}
	get()
	if v.Enabled {
		t.Fatalf("the switch did not go off: %+v", v)
	}

	expect(t, c.do(http.MethodPut, "/api/admin/clusters/default/alerts/pull", `{}`), http.StatusBadRequest, "bad_request")
	expect(t, c.do(http.MethodGet, "/api/admin/clusters/nope/alerts/pull", ""), http.StatusNotFound, "unknown_cluster")
	expect(t, c.do(http.MethodPut, "/api/admin/clusters/nope/alerts/pull", `{"enabled":true}`), http.StatusNotFound, "unknown_cluster")
}

// externalAlerts joins the receiver and the pull; with neither it is empty.
func TestExternalAlertsJoinsSources(t *testing.T) {
	a := &App{}
	as, err := a.externalAlerts().Snapshot(context.Background(), "default")
	if err != nil || len(as) != 0 {
		t.Fatalf("= %v, %v", as, err)
	}
	a.pull = ampull.New(ampull.Options{})
	if a.externalAlerts().Changed() == nil {
		t.Fatal("no change channel")
	}
}
