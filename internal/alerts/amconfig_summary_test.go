package alerts

import (
	"strings"
	"testing"
)

// The summary goes into the audit detail, which allows letters, digits, "-_.:/", "=", spaces and commas:
// a ";" between two receivers made the whole detail "<invalid>".
func TestConfigChangeSummaryIsAuditSafe(t *testing.T) {
	c := ConfigChange{
		Receivers: []string{"crit", "default"},
		Webhooks:  map[string][]string{"crit": {"hooks.example.com:443"}, "default": {"127.0.0.1:8080"}},
		Bindings:  map[string][]string{"default": {"tg1"}},
	}
	got := c.Summary()
	if strings.Contains(got, ";") {
		t.Fatalf("summary %q has a semicolon", got)
	}
	if want := "receiver=crit webhooks=hooks.example.com:443, receiver=default webhooks=127.0.0.1:8080 channels=tg1"; got != want {
		t.Fatalf("summary %q, want %q", got, want)
	}
}
