package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/alerts/ampull"
	"github.com/QuanBlue/k9w/internal/store"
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

func TestAlertmanagerAPIReadsPulledAlertsOnFollower(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/alerts" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"alerts":[{"labels":{"alertname":"FromPull"},"state":"firing"}]}}`))
	}))
	t.Cleanup(prom.Close)
	backend := store.NewMemoryBackend()
	deps := func(d *Deps) { d.AlertmanagerBackend = backend }
	leader := newClusterEnvWithDeps(t, "", deps, "--ai-allow-cidrs=127.0.0.1/32")
	follower := newClusterEnvWithDeps(t, "", deps)
	leader.app.pull.SetLeader(func(string) bool { return true })
	follower.app.pull.SetLeader(func(string) bool { return false })
	a, b := adminClient(t, leader), adminClient(t, follower)
	const pullPath = "/api/admin/clusters/default/alerts/pull"
	expect(t, a.do("PUT", "/api/admin/clusters/default/metrics", `{"kind":"prometheus","url":"`+prom.URL+`"}`), 200, "")
	for _, r := range []resp{
		a.do("PUT", pullPath, `{"enabled":true}`),
		b.do("PUT", pullPath, `{"enabled":true}`),
	} {
		expect(t, r, 200, "")
	}
	leader.app.pull.Poll(t.Context())
	status := b.do("GET", pullPath, "")
	if v := status.json(); status.status != 200 || v["alerts"] != float64(1) || v["lastSuccess"] == nil {
		t.Fatalf("follower pull status: %d %s", status.status, status.body)
	}
	alerts := b.do("GET", amBase+"alerts", "")
	if alerts.status != 200 || !strings.Contains(string(alerts.body), `"alertname":"FromPull"`) {
		t.Fatalf("follower alerts: %d %s", alerts.status, alerts.body)
	}
}
