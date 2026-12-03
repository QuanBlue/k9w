package backup

import (
	"bytes"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
)

// The log drops a detail over 160 characters as a whole, so the longest
// restore line (from a bucket, with large counts) must stay under it.
func TestRestoreDetailFitsTheAuditLog(t *testing.T) {
	sum := strings.Repeat("a", 64)
	b := &Bundle{FileSHA256: sum, Manifest: Manifest{Mode: ModeCluster, Counts: Counts{Users: 99999, Admins: 99999, Clusters: 9999, Conversations: 999999}}}
	d := restoreDetail("s3", b, &Result{SafetySHA256: sum})
	var buf bytes.Buffer
	audit.New(&buf).Record(audit.Event{Action: audit.BackupRestore, Detail: d})
	for _, want := range []string{"source=s3", "sha256=" + sum[:16], "users=99999", "from=" + ModeCluster, "safety=" + sum[:16]} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("audit line lacks %q (detail %d chars): %s", want, len(d), buf.String())
		}
	}
}
