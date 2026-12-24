package app

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/backup"
)

// A restore that leaves nothing alone answers an empty list, not null.
func TestBucketRestoreWithNothingSkippedAnswersAnEmptyList(t *testing.T) {
	e := newBucketEnv(t, true)
	// Without these stores there is no part the restore would leave.
	for name := range e.inst.Backends {
		if name == backup.PartAlertmanager || strings.HasPrefix(name, "events-") {
			delete(e.inst.Backends, name)
		}
	}
	c := adminClient(t, e.env)
	if r := c.post("/api/admin/backup/bucket/run", ""); r.status != 202 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	var key string
	waitFor(t, "the backup in the bucket", func() bool {
		objs, _ := c.do(http.MethodGet, "/api/admin/backup/bucket/objects", "").json()["objects"].([]any)
		if len(objs) == 0 {
			return false
		}
		key, _ = objs[0].(map[string]any)["key"].(string)
		return key != ""
	})
	pv := c.post("/api/admin/backup/bucket/preview", identityBody(key, e.id, "")).json()
	sha, _ := pv["sha256"].(string)
	tok, _ := pv["token"].(string)
	if tok == "" {
		t.Fatalf("preview: %v", pv)
	}
	e.clock.Advance(time.Minute)
	c.stepUp()
	r := c.post("/api/admin/backup/bucket/restore", identityBody(key, e.id, `,"token":"`+tok+`","sha256":"`+sha+`","confirm":"restore"`))
	res := r.json()
	if skipped, ok := res["skipped"].([]any); r.status != 200 || !ok || len(skipped) != 0 {
		t.Fatalf("%d %s", r.status, r.body)
	}
}
