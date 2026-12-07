package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEnvLabelFileNameAndOriginTag(t *testing.T) {
	if got := (&Env{Mode: ModeCluster, Namespace: "k9w"}).Label(); got != "namespace k9w" {
		t.Fatalf("cluster Label = %q", got)
	}
	if got := (&Env{Mode: ModeLocal, Dir: "/var/lib/k9w"}).Label(); got != "data directory /var/lib/k9w" {
		t.Fatalf("local Label = %q", got)
	}

	// LocalEnv error paths.
	if _, err := LocalEnv(""); err == nil {
		t.Fatal("expected empty usersFile error")
	}
	dir := t.TempDir()
	if _, err := LocalEnv(filepath.Join(dir, "missing-dir", "users.json")); err == nil {
		t.Fatal("expected missing dir error")
	}
	f := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LocalEnv(filepath.Join(f, "users.json")); err == nil {
		t.Fatal("expected not-a-dir error")
	}

	// FileName.
	tm := time.Date(2026, 6, 1, 15, 4, 5, 0, time.UTC)
	if got := FileName(tm); got != "k9w-backup-20260601-150405.k9wb" {
		t.Fatalf("FileName = %q", got)
	}

	// ExportResult.OriginTag: nil origin vs non-nil origin.
	var empty ExportResult
	if got := empty.OriginTag("k", "sha"); got != "" {
		t.Fatalf("empty OriginTag = %q", got)
	}
	r := ExportResult{origin: make([]byte, 32)}
	tag1 := r.OriginTag("k1", "sha1")
	tag2 := r.OriginTag("k2", "sha1")
	if len(tag1) != 64 || tag1 == tag2 || strings.TrimSpace(tag1) != tag1 {
		t.Fatalf("OriginTag = %q vs %q", tag1, tag2)
	}
}
