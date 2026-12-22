package config

import (
	"encoding/json"
	"io"
	"testing"
)

func TestTrafficMapFlags(t *testing.T) {
	load := func(env map[string]string, extra ...string) (*Config, error) {
		args := append([]string{"--dev-kubeconfig"}, extra...)
		return Load(args, func(k string) string { return env[k] }, io.Discard)
	}

	// Defaults: off, source=auto, readOnly=true, JSON key "trafficmap".
	cfg, err := load(nil)
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if cfg.Features.TrafficMap {
		t.Fatal("Features.TrafficMap default = true, want false")
	}
	if cfg.TrafficMap.Source != DefaultTrafficMapSource {
		t.Fatalf("TrafficMap.Source default = %q, want %q", cfg.TrafficMap.Source, DefaultTrafficMapSource)
	}
	if cfg.Sources["traffic-map"] != "default" || cfg.Sources["traffic-map-source"] != "default" {
		t.Fatalf("default sources = %q, %q", cfg.Sources["traffic-map"], cfg.Sources["traffic-map-source"])
	}
	raw, err := json.Marshal(cfg.Features)
	if err != nil {
		t.Fatal(err)
	}
	var feat map[string]any
	if err := json.Unmarshal(raw, &feat); err != nil {
		t.Fatal(err)
	}
	if v, ok := feat["trafficmap"]; !ok || v != false {
		t.Fatalf("Features JSON missing trafficmap=false: %s", raw)
	}

	// Environment variables and read-only independence: reading needs no write permission.
	cfg, err = load(map[string]string{
		"K9W_READ_ONLY":          "true",
		"K9W_TRAFFIC_MAP":        "true",
		"K9W_TRAFFIC_MAP_SOURCE": "otel",
	})
	if err != nil {
		t.Fatalf("env: %v", err)
	}
	if !cfg.Features.ReadOnly || !cfg.Features.TrafficMap || cfg.TrafficMap.Source != TrafficMapSourceOTel {
		t.Fatalf("env config = readOnly:%v trafficMap:%v source:%q", cfg.Features.ReadOnly, cfg.Features.TrafficMap, cfg.TrafficMap.Source)
	}
	if cfg.Sources["traffic-map"] != "env" || cfg.Sources["traffic-map-source"] != "env" {
		t.Fatalf("env sources = %q, %q", cfg.Sources["traffic-map"], cfg.Sources["traffic-map-source"])
	}

	// Flags win over env.
	cfg, err = load(map[string]string{
		"K9W_TRAFFIC_MAP":        "true",
		"K9W_TRAFFIC_MAP_SOURCE": "otel",
	}, "--traffic-map=false", "--traffic-map-source=obi")
	if err != nil {
		t.Fatalf("flags over env: %v", err)
	}
	if cfg.Features.TrafficMap || cfg.TrafficMap.Source != TrafficMapSourceOBI {
		t.Fatalf("flags config = trafficMap:%v source:%q", cfg.Features.TrafficMap, cfg.TrafficMap.Source)
	}
	if cfg.Sources["traffic-map"] != "flag" || cfg.Sources["traffic-map-source"] != "flag" {
		t.Fatalf("flag sources = %q, %q", cfg.Sources["traffic-map"], cfg.Sources["traffic-map-source"])
	}

	// Invalid bool and invalid source values are refused even when traffic-map is off.
	if _, err := load(map[string]string{"K9W_TRAFFIC_MAP": "maybe"}); err == nil {
		t.Error("K9W_TRAFFIC_MAP=maybe accepted")
	}
	if _, err := load(map[string]string{"K9W_TRAFFIC_MAP_SOURCE": "jaeger"}); err == nil {
		t.Error("K9W_TRAFFIC_MAP_SOURCE=jaeger accepted")
	}
	if _, err := load(nil, "--traffic-map=false", "--traffic-map-source=invalid"); err == nil {
		t.Error("--traffic-map-source=invalid accepted")
	}
	// TrafficMap is read-only and never reported as risky.
	cfg, err = load(nil, "--traffic-map=true")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Features.Risky()) != 0 {
		t.Fatalf("Features.Risky() with traffic-map = %v, want empty", cfg.Features.Risky())
	}
}
