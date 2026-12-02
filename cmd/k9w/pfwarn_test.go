package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/config"
)

func TestWarnPortForwardOrigin(t *testing.T) {
	for name, c := range map[string]struct {
		cfg  config.Config
		warn bool
	}{
		"on, no origin":      {config.Config{Mode: config.ModeLocal, Features: config.Features{PortForward: true}}, true},
		"on, in cluster":     {config.Config{Mode: config.ModeInCluster, Features: config.Features{PortForward: true}}, true},
		"on, with origin":    {config.Config{Mode: config.ModeLocal, Features: config.Features{PortForward: true}, PortForwardOrigin: "https://pf.example.com"}, false},
		"off":                {config.Config{Mode: config.ModeLocal}, false},
		"dev mode, no login": {config.Config{Mode: config.ModeDev, Features: config.Features{PortForward: true}}, false},
	} {
		var buf bytes.Buffer
		warnPortForwardOrigin(slog.New(slog.NewTextHandler(&buf, nil)), &c.cfg)
		got := strings.Contains(buf.String(), "--port-forward-origin") && strings.Contains(buf.String(), "level=WARN")
		if got != c.warn {
			t.Errorf("%s: warned %v, want %v (%q)", name, got, c.warn, buf.String())
		}
	}
}
