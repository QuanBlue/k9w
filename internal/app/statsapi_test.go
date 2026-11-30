package app

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestStatsAPIAdminOnly(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e) // enrolling writes login events
	r := c.do(http.MethodGet, "/api/admin/stats", "")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	m := r.json()
	if m["range"] != "7d" || m["step"] != "day" || m["persisted"] != false {
		t.Fatalf("defaults: %s", r.body)
	}
	if pts, _ := m["points"].([]any); len(pts) != 7 {
		t.Fatalf("points: %s", r.body)
	}
	tot := m["totals"].(map[string]any)
	if tot["loginsOk"].(float64) < 1 || tot["activeSessions"].(float64) < 1 {
		t.Fatalf("the admin's own login and session are not counted: %v", tot)
	}
	if r = c.do(http.MethodGet, "/api/admin/stats?range=24h", ""); r.status != 200 || r.json()["step"] != "hour" {
		t.Fatalf("24h: %d %s", r.status, r.body)
	}
	expect(t, c.do(http.MethodGet, "/api/admin/stats?range=1y", ""), 400, "bad_request")

	e.addUser("eve", "k9w:editor")
	ec := e.client()
	ec.enroll("eve")
	expect(t, ec.do(http.MethodGet, "/api/admin/stats", ""), 403, "admin_required")
	// Read only: no other method.
	if r = c.do(http.MethodDelete, "/api/admin/stats", ""); r.status < 400 {
		t.Fatalf("DELETE: %d", r.status)
	}
}

func TestClusterDataDirKeepsAuditAndStats(t *testing.T) {
	dir := t.TempDir()
	e := newClusterEnvDir(t, dir)
	c := adminClient(t, e)
	r := c.do(http.MethodGet, "/api/admin/audit", "")
	if r.status != 200 || r.json()["source"] != "file" {
		t.Fatalf("the audit log should be read from the data dir: %d %s", r.status, r.body)
	}
	if st, err := os.Stat(filepath.Join(dir, "audit.jsonl")); err != nil || st.Size() == 0 {
		t.Fatalf("audit.jsonl: %v", err)
	}
	if r = c.do(http.MethodGet, "/api/admin/stats", ""); r.status != 200 || r.json()["persisted"] != true {
		t.Fatalf("stats: %d %s", r.status, r.body)
	}
	_ = e.app.stats.Close()
	if st, err := os.Stat(filepath.Join(dir, "stats.json")); err != nil || st.Size() == 0 {
		t.Fatalf("stats.json is written at shutdown: %v", err)
	}
}
