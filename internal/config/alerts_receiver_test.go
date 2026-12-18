package config

import (
	"io"
	"strings"
	"testing"
)

func TestAlertsListen(t *testing.T) {
	load := func(env map[string]string, args ...string) (*Config, error) {
		return Load(args, func(k string) string { return env[k] }, io.Discard)
	}
	local := []string{"--kubeconfig=/k", "--users-file=/tmp/u.json", "--external-url=https://k9w.test", "--listen=:8080"}
	got := func(env map[string]string, args ...string) string {
		t.Helper()
		c, err := load(env, append(append([]string{}, local...), args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return c.AlertsListen
	}
	if v := got(nil); v != "" {
		t.Errorf("default %q", v)
	}
	if v := got(map[string]string{"K9W_ALERTS_LISTEN": ":9094"}); v != ":9094" {
		t.Errorf("env %q", v)
	}
	if v := got(map[string]string{"K9W_ALERTS_LISTEN": ":9094"}, "--alerts-listen=0.0.0.0:9100"); v != "0.0.0.0:9100" {
		t.Errorf("flag over env %q", v)
	}
	for in, want := range map[string]string{
		"9094":       "--alerts-listen",
		":0":         "invalid port",
		":99999":     "invalid port",
		":x":         "invalid port",
		"localhost:": "invalid port",
		":8080":      "must differ",
	} {
		_, err := load(nil, append(append([]string{}, local...), "--alerts-listen="+in)...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
	if v := got(nil, "--alerts-listen=127.0.0.1:1"); v != "127.0.0.1:1" {
		t.Errorf("loopback %q", v)
	}
	if _, err := load(nil, "--dev-kubeconfig", "--alerts-listen=:9094"); err == nil || !strings.Contains(err.Error(), "needs accounts") {
		t.Errorf("dev mode: %v", err)
	}
}

func TestAlertsIngestOnMain(t *testing.T) {
	local := []string{"--kubeconfig=/k", "--users-file=/tmp/u.json", "--external-url=https://k9w.test", "--listen=:8080"}
	load := func(env map[string]string, args ...string) (*Config, error) {
		return Load(append(append([]string{}, local...), args...), func(k string) string { return env[k] }, io.Discard)
	}
	c, err := load(nil)
	if err != nil || c.AlertsIngestOnMain {
		t.Fatalf("default: %v %v", c, err)
	}
	c, err = load(map[string]string{"K9W_ALERTS_LISTEN": ":9094", "K9W_ALERTS_INGEST_ON_MAIN": "true"})
	if err != nil || !c.AlertsIngestOnMain {
		t.Fatalf("env: %v", err)
	}
	c, err = load(nil, "--alerts-listen=:9094", "--alerts-ingest-on-main")
	if err != nil || !c.AlertsIngestOnMain {
		t.Fatalf("flag: %v", err)
	}
	if _, err = load(nil, "--alerts-ingest-on-main"); err == nil || !strings.Contains(err.Error(), "needs --alerts-listen") {
		t.Errorf("without the receiver: %v", err)
	}
	if _, err = load(map[string]string{"K9W_ALERTS_INGEST_ON_MAIN": "maybe"}); err == nil {
		t.Error("a bad boolean was accepted")
	}
}
