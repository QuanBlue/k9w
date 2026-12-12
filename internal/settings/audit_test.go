package settings

import (
	"bytes"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
)

func TestAuditDetails(t *testing.T) {
	long := strings.Repeat("g", 500)
	lines := AuditDetails([]Change{
		{"read-only", "true", "false"},
		{"external-url", "", "https://k9w.example.com/"},
		{"groups", "k9w:super-admin", "k9w:super-admin," + long},
		{"kubeconfig", "/home/a b/kube~config", long},
		{"debug-images", `[{"image":"busybox:1.36","description":"basic shell tools"}]`, `[{"image":"alpine:3.21","description":"apk tools"}]`},
	})
	if len(lines) < 2 {
		t.Fatalf("%q", lines)
	}
	var buf bytes.Buffer
	l := audit.New(&buf)
	for _, d := range lines {
		l.Record(audit.Event{Action: audit.SettingsChange, Detail: d})
	}
	got := buf.String()
	if strings.Contains(got, "<invalid>") || !strings.Contains(got, "read-only=false was=true") ||
		!strings.Contains(got, "external-url=https://k9w.example.com/ was=-") ||
		!strings.Contains(got, "debug-images=alpine:3.21 was=busybox:1.36") {
		t.Fatalf("%s", got)
	}
}
