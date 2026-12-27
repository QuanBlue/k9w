package config

import (
	"io"
	"slices"
	"testing"
	"time"
)

func TestSecurityCheckFlags(t *testing.T) {
	load := func(env map[string]string, flags ...string) (*Config, error) {
		return Load(append([]string{"--dev-kubeconfig"}, flags...), func(k string) string { return env[k] }, io.Discard)
	}
	c, err := load(nil)
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	if err != nil || c.Features.Security || !c.SecurityCheck.Probe || c.SecurityCheck.Schedule.Next(now).Hour() != 2 {
		t.Fatalf("security defaults: %v %v", c, err)
	}
	c, err = load(map[string]string{"K9W_SECURITY_SCHEDULE": "0 2 * * *"})
	if err != nil || c.SecurityCheck.ScheduleValue() != DefaultSecuritySchedule {
		t.Fatalf("chart schedule should match the built-in default: %v %v", c, err)
	}
	c, err = load(nil, "--security-schedule=TZ=Asia/Bangkok   15 9 * * MON")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.SecurityCheck.Schedule.Next(now); !got.Equal(time.Date(2026, 12, 28, 2, 15, 0, 0, time.UTC)) ||
		c.SecurityCheck.ScheduleValue() != "CRON_TZ=Asia/Bangkok 15 9 * * MON" {
		t.Fatalf("weekly schedule: %v %s", got, c.SecurityCheck.ScheduleValue())
	}
	env := map[string]string{"K9W_SECURITY": "true", "K9W_SECURITY_PROBE": "false",
		"K9W_SECURITY_SCHEDULE": "off", "K9W_SECURITY_SKIP_NAMESPACES": "shop, auth,shop"}
	c, err = load(env, "--security-probe=true")
	if err != nil || !c.Features.Security || !c.SecurityCheck.Probe || c.SecurityCheck.Schedule != nil ||
		!slices.Equal(c.SecurityCheck.SkipNamespaces, []string{"auth", "shop"}) {
		t.Fatalf("security overrides: %v %v", c, err)
	}
	for _, invalid := range []map[string]string{
		{"K9W_SECURITY": "yes"}, {"K9W_SECURITY_PROBE": "maybe"},
		{"K9W_SECURITY_SCHEDULE": "CRON_TZ=UTC"}, {"K9W_SECURITY_SCHEDULE": "0 2 30 2 *"},
		{"K9W_SECURITY_SCHEDULE": "CRON_TZ=Location/Unknown 0 2 * * *"}, {"K9W_SECURITY_SCHEDULE": "@daily"},
		{"K9W_SECURITY_SCHEDULE": "99 * * * *"}, {"K9W_SECURITY_SKIP_NAMESPACES": "not/a/namespace"},
	} {
		if _, err := load(invalid); err == nil {
			t.Errorf("accepted invalid security configuration %v", invalid)
		}
	}
}
