package app

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/config"
)

// Without TLS verification the stats token goes to whatever address a Node's
// status names: every start says so, and a verified setup does not.
func TestVolumeStatsWarnsWithoutTLSVerification(t *testing.T) {
	for name, c := range map[string]struct {
		v    config.VolumeStats
		warn bool
	}{
		"insecure":             {config.VolumeStats{Enabled: true, TokenFile: "/t", InsecureSkipTLSVerify: true}, true},
		"insecure, account":    {config.VolumeStats{Enabled: true, ServiceAccount: "sa", InsecureSkipTLSVerify: true}, true},
		"verified":             {config.VolumeStats{Enabled: true, TokenFile: "/t"}, false},
		"verified, kubeconfig": {config.VolumeStats{Enabled: true}, false},
	} {
		var buf bytes.Buffer
		announceVolumeStats(slog.New(slog.NewTextHandler(&buf, nil)), c.v)
		got := strings.Contains(buf.String(), "level=WARN") && strings.Contains(buf.String(), "status.addresses")
		if got != c.warn {
			t.Errorf("%s: warned %v, want %v (%q)", name, got, c.warn, buf.String())
		}
	}
}
