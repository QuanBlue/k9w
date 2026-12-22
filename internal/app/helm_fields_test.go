package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A value the deployment sets (Helm / a flag / the config file) is refused in the
// console with 409 helm_managed; a value it leaves alone is saved directly.
func TestHelmSetFieldsRefusedInConsole(t *testing.T) {
	mPath := filepath.Join(t.TempDir(), "metrics.yaml")
	if err := os.WriteFile(mPath, []byte("clusters:\n  default:\n    url: http://prom.example:9090\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newClusterEnvWithDeps(t, "", nil,
		"--feature-exec=true", "--feature-debug=true",
		`--debug-clusters={"default":{"enabled":true}}`,
		"--rightsizing", "--traffic-map", "--traffic-map-source=otel", "--alerts", "--alerts-send-resolved", "--alerts-telegram-poll-timeout=1s",
		"--metrics-config="+mPath)
	c := adminClient(t, e)

	// Debug: enabled comes from debug.clusters.default.enabled; the node fields do not.
	r := c.do(http.MethodGet, "/api/admin/clusters/default/debug", "")
	var dv clusterDebugView
	if err := json.Unmarshal([]byte(r.body), &dv); err != nil || r.status != http.StatusOK {
		t.Fatalf("GET debug = %d %s", r.status, r.body)
	}
	if !slices.Equal(dv.HelmFields, []string{"enabled"}) {
		t.Fatalf("debug helmFields = %v", dv.HelmFields)
	}
	expect(t, c.do(http.MethodPut, "/api/admin/clusters/default/debug", `{"enabled":false,"nodeEnabled":false,"nodeNamespace":"default"}`), http.StatusConflict, "helm_managed")
	r = c.do(http.MethodPut, "/api/admin/clusters/default/debug", `{"enabled":true,"nodeEnabled":true,"nodeNamespace":"ops"}`)
	if r.status != http.StatusOK {
		t.Fatalf("PUT debug node fields = %d %s", r.status, r.body)
	}
	if err := json.Unmarshal([]byte(r.body), &dv); err != nil || !dv.Enabled || !dv.NodeEnabled || dv.NodeNamespace != "ops" || dv.Source != "web" {
		t.Fatalf("debug after save = %+v", dv)
	}

	// Right-sizing on from Helm: not switched off here; on (unchanged) is fine.
	expect(t, c.do(http.MethodPut, "/api/admin/clusters/default/rightsizing", `{"enabled":false}`), http.StatusConflict, "helm_managed")
	expect(t, c.do(http.MethodPut, "/api/admin/rightsizing/enabled", `{"enabled":false}`), http.StatusConflict, "helm_managed")
	if r := c.do(http.MethodPut, "/api/admin/clusters/default/rightsizing", `{"enabled":true}`); r.status != http.StatusOK {
		t.Fatalf("PUT rightsizing unchanged = %d %s", r.status, r.body)
	}

	// Traffic map on and source=otel from Helm: neither can be changed here; unchanged is fine.
	expect(t, c.do(http.MethodPut, "/api/admin/clusters/default/traffic", `{"enabled":false}`), http.StatusConflict, "helm_managed")
	expect(t, c.do(http.MethodPut, "/api/admin/clusters/default/traffic", `{"source":"obi"}`), http.StatusConflict, "helm_managed")
	expect(t, c.do(http.MethodPut, "/api/admin/clusters/default/traffic", `{"source":"auto"}`), http.StatusConflict, "helm_managed")
	if r := c.do(http.MethodPut, "/api/admin/clusters/default/traffic", `{"enabled":true,"source":"otel"}`); r.status != http.StatusOK {
		t.Fatalf("PUT traffic unchanged = %d %s", r.status, r.body)
	}
	if r := c.do(http.MethodGet, "/api/admin/clusters/default/traffic", ""); r.status != http.StatusOK || !strings.Contains(string(r.body), `"helmSource":true`) || !strings.Contains(string(r.body), `"deploymentEnabled":true`) {
		t.Fatalf("GET traffic = %d %s", r.status, r.body)
	}

	// Alerts on from Helm: same.
	expect(t, c.do(http.MethodPut, "/api/admin/clusters/default/alerts/enabled", `{"enabled":false}`), http.StatusConflict, "helm_managed")
	if r := c.do(http.MethodPut, "/api/admin/clusters/default/alerts/enabled", `{"enabled":true}`); r.status != http.StatusOK {
		t.Fatalf("PUT alerts unchanged = %d %s", r.status, r.body)
	}
	const settings = "/api/admin/clusters/default/alerts/settings"
	expect(t, c.do(http.MethodPut, settings, `{"sendResolved":false}`), http.StatusConflict, "helm_managed")
	if r := c.do(http.MethodPut, settings, `{"sendResolved":true,"repeatHours":6}`); r.status != http.StatusOK || !strings.Contains(string(r.body), `"sendResolved":true`) {
		t.Fatalf("PUT resolved messages unchanged = %d %s", r.status, r.body)
	}
	if r := c.do(http.MethodGet, "/api/admin/clusters/default/alerts", ""); !strings.Contains(string(r.body), `"deploymentSendResolved":true`) {
		t.Fatalf("GET alerts = %d %s", r.status, r.body)
	}

	// Metrics source from metrics.clusters.default: every connection field is Helm's.
	r = c.do(http.MethodGet, "/api/admin/clusters/default/metrics", "")
	var mv struct {
		Source     string   `json:"source"`
		HelmFields []string `json:"helmFields"`
	}
	if err := json.Unmarshal([]byte(r.body), &mv); err != nil || mv.Source != "default" || !slices.Contains(mv.HelmFields, "url") {
		t.Fatalf("GET metrics = %d %s", r.status, r.body)
	}
	expect(t, c.do(http.MethodPut, "/api/admin/clusters/default/metrics", `{"url":"http://other.example:9090","authType":"none"}`), http.StatusConflict, "helm_managed")
}
