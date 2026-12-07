package app

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/stats"
)

// The security events of a real server: what is refused shows in the statistics
// with the client address, and a crossed threshold is one audit line.
func TestSecurityEvents(t *testing.T) {
	e := newClusterEnvDir(t, t.TempDir())
	admin := adminClient(t, e)

	// A wrong password, an origin that is not ours, a body that is not JSON, a
	// cookie nobody issued and an upgrade without a session.
	expect(t, e.client().login("root", "not the password"), 401, "invalid_credentials")
	expect(t, e.client().do(http.MethodGet, "/api/me", "", "Origin", "https://evil.example"), 403, "invalid_origin")
	expect(t, e.client().post("/api/auth/login", `{"username":`), 400, "bad_request")
	forged := e.client()
	forged.login("root", testPassword)
	if forged.cookie == "" {
		t.Fatal("no cookie")
	}
	forged.cookie = "forged-cookie-value"
	for range 3 { // the same cookie in a burst counts once
		forged.me()
	}
	if _, _, err := e.client().dial(); err == nil {
		t.Fatal("an upgrade without a session")
	}
	expect(t, admin.do(http.MethodPost, "/api/admin/users", `{}`, "X-CSRF-Token", "wrong"), 403, "csrf_failed")
	e.addUser("eve", "k9w:editor")
	eve := e.client()
	eve.enroll("eve")
	for range stats.OverThreshold {
		expect(t, eve.do(http.MethodGet, "/api/admin/stats", ""), 403, "admin_required")
	}
	if err := e.app.stats.Flush(); err != nil {
		t.Fatal(err)
	}

	r := admin.do(http.MethodGet, "/api/admin/stats?range=24h", "")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	sec, _ := r.json()["security"].(map[string]any)
	got := map[string]float64{}
	for _, k := range sec["kinds"].([]any) {
		m := k.(map[string]any)
		got[m["name"].(string)] = m["count"].(float64)
	}
	for kind, n := range map[string]float64{
		stats.SecFailedLogin: 1, stats.SecOrigin: 1, stats.SecBadBody: 1, stats.SecSession: 1,
		stats.SecWebSocket: 1, stats.SecCSRF: 1, stats.SecForbidden: float64(stats.OverThreshold),
	} {
		if got[kind] != n {
			t.Errorf("%s: %v, want %v (%v)", kind, got[kind], n, got)
		}
	}
	if sec["flagged"] != true {
		t.Fatalf("eve crossed the threshold: %v", sec)
	}
	first := sec["users"].([]any)[0].(map[string]any)
	if first["name"] != "eve" || first["flagged"] != true {
		t.Fatalf("users: %v", sec["users"])
	}
	if ips := sec["ips"].([]any); ips[0].(map[string]any)["name"] != "127.0.0.1" {
		t.Fatalf("ips: %v", ips)
	}

	a := admin.do(http.MethodGet, "/api/admin/audit?action=suspected_attack", "")
	events, _ := a.json()["events"].([]any)
	if len(events) != 1 {
		t.Fatalf("one audit line: %s", a.body)
	}
	ev := events[0].(map[string]any)
	if ev["user"] != "eve" || ev["resource"] != "security" || ev["detail"] != "signal=user_overreach count=10 window=10m" {
		t.Fatalf("%v", ev)
	}
	// The audit log filters by address, exactly.
	if a = admin.do(http.MethodGet, "/api/admin/audit?ip=127.0.0.1", ""); len(a.json()["events"].([]any)) == 0 {
		t.Fatalf("ip filter: %s", a.body)
	}
	if a = admin.do(http.MethodGet, "/api/admin/audit?ip=127.0.0", ""); len(a.json()["events"].([]any)) != 0 {
		t.Fatalf("a part of an address matches nothing: %s", a.body)
	}
	if strings.Contains(string(r.body), "forged-cookie") || strings.Contains(string(r.body), "not the password") {
		t.Fatalf("the statistics hold a secret: %s", r.body)
	}
}
