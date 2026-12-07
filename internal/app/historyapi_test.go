package app

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/auth"
)

const historyPath = "/api/admin/history"

// In a cluster the settings are the chart's, but this switch is k9w's own: off
// by default, changed at runtime by a super-admin, audited. The fake API refuses
// every list, as a ServiceAccount without the right would be.
func TestHistorySecretsSwitch(t *testing.T) {
	e := newClusterEnv(t)
	c := adminClient(t, e)
	e.app.history.Start(context.Background())

	r := c.do(http.MethodGet, historyPath, "")
	if m := r.json(); r.status != 200 || m["available"] != true || m["secrets"] != false || m["status"] != "off" || m["warning"] != nil {
		t.Fatalf("default: %d %s", r.status, r.body)
	}
	expect(t, c.do(http.MethodPut, historyPath, `{}`), 400, "bad_request")
	expect(t, c.do(http.MethodPut, historyPath, `{"secrets":true}`, auth.CSRFHeader, ""), 403, "csrf_failed")

	r = c.do(http.MethodPut, historyPath, `{"secrets":true}`)
	if m := r.json(); r.status != 200 || m["secrets"] != true || m["status"] != "forbidden" || m["warning"] != secretsForbidden {
		t.Fatalf("on: %d %s", r.status, r.body)
	}
	r = c.do(http.MethodPut, historyPath, `{"secrets":false}`)
	if m := r.json(); r.status != 200 || m["secrets"] != false || m["status"] != "off" || m["warning"] != nil {
		t.Fatalf("off: %d %s", r.status, r.body)
	}
	log := e.audit.String()
	for _, want := range []string{"settings_change", "history-secrets=true", "history-secrets=false"} {
		if !strings.Contains(log, want) {
			t.Fatalf("audit lacks %q", want)
		}
	}

	// The step-up of the sign-in runs out.
	e.clock.Advance(20 * 60 * 1e9)
	expect(t, c.do(http.MethodPut, historyPath, `{"secrets":true}`), 401, "stepup_required")

	e.addUser("eve", "k9w:editor")
	ec := e.client()
	ec.enroll("eve")
	expect(t, ec.do(http.MethodGet, historyPath, ""), 403, "admin_required")
	expect(t, ec.do(http.MethodPut, historyPath, `{"secrets":true}`), 403, "admin_required")
}

func TestHistorySwitchWhenHistoryIsOff(t *testing.T) {
	e := newClusterEnv(t, "--history=false")
	c := adminClient(t, e)
	r := c.do(http.MethodGet, historyPath, "")
	if m := r.json(); r.status != 200 || m["available"] != false || m["secrets"] != false {
		t.Fatalf("%d %s", r.status, r.body)
	}
	expect(t, c.do(http.MethodPut, historyPath, `{"secrets":true}`), 409, "history_off")
}
