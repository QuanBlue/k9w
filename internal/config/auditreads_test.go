package config

import (
	"io"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
)

func TestAuditReadsAndLoki(t *testing.T) {
	load := func(vars map[string]string, args ...string) (*Config, error) {
		return Load(append([]string{"--kubeconfig=/k", "--users-file=/tmp/u.json", "--external-url", "http://localhost:8080"}, args...),
			func(k string) string { return vars[k] }, io.Discard)
	}
	const loki = "--audit-webhook-url=http://loki.monitoring.svc:3100/loki/api/v1/push"
	c, err := load(nil)
	if err != nil || c.AuditReads != audit.ReadsOff || c.AuditWebhook.Format != audit.FormatNDJSON {
		t.Fatalf("defaults: %v %+v", err, c)
	}
	c, err = load(map[string]string{"K9W_AUDIT_READS": "all", "K9W_AUDIT_WEBHOOK_ALLOW_HTTP": "true", "K9W_AUDIT_WEBHOOK_FORMAT": "loki", "K9W_AUDIT_WEBHOOK_LOKI_TENANT": "team-a"}, loki)
	if err != nil || c.AuditReads != audit.ReadsAll || c.AuditWebhook.LokiTenant != "team-a" {
		t.Fatalf("env: %v %+v", err, c)
	}
	if u, err := c.AuditWebhook.ParseURL(); err != nil || u.String() != "http://loki.monitoring.svc:3100/loki/api/v1/push" {
		t.Fatalf("%v %v", u, err)
	}
	for name, args := range map[string][]string{
		"unknown level":          {"--audit-reads=some"},
		"unknown format":         {"--audit-webhook-url=https://x.example", "--audit-webhook-format=xml"},
		"tenant without loki":    {"--audit-webhook-url=https://x.example", "--audit-webhook-loki-tenant=a"},
		"tenant with a newline":  {"--audit-webhook-url=https://x.example", "--audit-webhook-format=loki", "--audit-webhook-loki-tenant=a\nb"},
		"http not allowed":       {loki},
		"a token over http":      {loki, "--audit-webhook-allow-http", "--audit-webhook-token-file=/t"},
		"http with credentials":  {"--audit-webhook-url=http://u:p@loki/x", "--audit-webhook-allow-http"},
		"a scheme still refused": {"--audit-webhook-url=ftp://loki/x", "--audit-webhook-allow-http"},
	} {
		if _, err := load(nil, args...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := load(map[string]string{"K9W_AUDIT_WEBHOOK_ALLOW_HTTP": "perhaps"}); err == nil {
		t.Error("a value that is no boolean was accepted")
	}
}
