package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts/amingest"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	amTokensPath   = "/api/admin/clusters/default/alerts/tokens"
	amReceiverPath = "/api/admin/clusters/default/alerts/receiver"
)

func sendAlert(t *testing.T, e *env, cluster, secret, name string) int {
	t.Helper()
	body := `[{"labels":{"alertname":"` + name + `"},"startsAt":"` + time.Now().Add(-time.Minute).UTC().Format(time.RFC3339) + `"}]`
	req := httptest.NewRequest(http.MethodPost, "/alertmanager/"+cluster+"/api/v2/alerts", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	e.app.ingest.Handler().ServeHTTP(rec, req)
	return rec.Code
}

func TestAlertsReceiverTokens(t *testing.T) {
	backend := store.NewMemoryBackend()
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertmanagerBackend = backend }, "--alerts-listen=:19094")
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root := e.client()
	rootSecret, _ := root.enroll("root")
	bob := e.client()
	bob.enroll("bob")

	// Only a super-admin: others get 403 on every route.
	for _, r := range []resp{
		bob.do("GET", amReceiverPath, ""),
		bob.do("GET", amTokensPath, ""),
		bob.do("POST", amTokensPath, `{"kind":"ingest","name":"p"}`),
		bob.do("DELETE", amTokensPath+"/abc", ""),
	} {
		expect(t, r, 403, "admin_required")
	}
	// Without a session: 401.
	anon := e.client()
	expect(t, anon.do("GET", amTokensPath, ""), 401, "unauthenticated")

	if v := root.do("GET", amTokensPath, "").json(); v["max"] != float64(amingest.MaxTokens) || len(v["tokens"].([]any)) != 0 {
		t.Fatalf("empty list: %v", v)
	}
	st := root.do("GET", amReceiverPath, "").json()
	if st["enabled"] != true || st["active"] != float64(0) {
		t.Fatalf("status: %v", st)
	}
	expect(t, root.do("GET", "/api/admin/clusters/nope/alerts/tokens", ""), 404, "unknown_cluster")

	// A change needs a recent step-up.
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, root.do("POST", amTokensPath, `{"kind":"ingest","name":"prom"}`), 401, "stepup_required")
	expect(t, root.do("DELETE", amTokensPath+"/abc", ""), 401, "stepup_required")
	if r := root.post("/api/auth/stepup", `{"code":"`+e.code(rootSecret)+`"}`); r.status != 200 {
		t.Fatalf("stepup %d %s", r.status, r.body)
	}
	root.me()

	// Bad bodies.
	expect(t, root.do("POST", amTokensPath, `{"kind":"admin","name":"p"}`), 400, "invalid_kind")
	expect(t, root.do("POST", amTokensPath, `{"kind":"ingest","name":""}`), 400, "invalid_name")
	expect(t, root.do("POST", amTokensPath, `{"kind":"ingest","name":"p","extra":1}`), 400, "invalid_body")
	expect(t, root.do("POST", amTokensPath, `{"rotate":"nope"}`), 404, "unknown_token")

	// Create: the secret is in this answer only.
	made := root.do("POST", amTokensPath, `{"kind":"ingest","name":"prom"}`).json()
	secret, _ := made["secret"].(string)
	tok, _ := made["token"].(map[string]any)
	if !strings.HasPrefix(secret, "k9wa_") || tok["id"] == nil || tok["kind"] != "ingest" || tok["createdBy"] != "root" {
		t.Fatalf("created: %v", made)
	}
	list := root.do("GET", amTokensPath, "")
	if strings.Contains(string(list.body), secret) || strings.Contains(string(list.body), "hash") {
		t.Fatalf("the list shows a secret or hash: %s", list.body)
	}
	if code := sendAlert(t, e, "default", secret, "Down"); code != 200 {
		t.Fatalf("send: %d", code)
	}
	if code := sendAlert(t, e, "prod", secret, "Down"); code != 401 {
		t.Fatalf("token on another cluster: %d", code)
	}
	if l, err := e.app.ingest.Snapshot(t.Context(), "default"); err != nil || len(l) != 1 {
		t.Fatalf("snapshot: %v %v", l, err)
	}

	// Rotate: the old secret stops.
	id := tok["id"].(string)
	rot := root.do("POST", amTokensPath, `{"rotate":"`+id+`"}`).json()
	secret2, _ := rot["secret"].(string)
	if secret2 == "" || secret2 == secret || rot["token"].(map[string]any)["id"] == id {
		t.Fatalf("rotated: %v", rot)
	}
	if code := sendAlert(t, e, "default", secret, "Down"); code != 401 {
		t.Errorf("old secret after rotate: %d", code)
	}
	if code := sendAlert(t, e, "default", secret2, "Down"); code != 200 {
		t.Errorf("new secret: %d", code)
	}

	// Revoke.
	id2 := rot["token"].(map[string]any)["id"].(string)
	if v := root.do("DELETE", amTokensPath+"/"+id2, "").json(); len(v["tokens"].([]any)) != 0 {
		t.Fatalf("after revoke: %v", v)
	}
	if code := sendAlert(t, e, "default", secret2, "Down"); code != 401 {
		t.Errorf("revoked secret: %d", code)
	}
	expect(t, root.do("DELETE", amTokensPath+"/"+id2, ""), 404, "unknown_token")

	// At most ten.
	for range amingest.MaxTokens {
		expect(t, root.do("POST", amTokensPath, `{"kind":"read","name":"r"}`), 200, "")
	}
	expect(t, root.do("POST", amTokensPath, `{"kind":"read","name":"r"}`), 409, "token_limit")

	logged := e.audit.String()
	for _, want := range []string{"alertmanager_token", "cluster=default", "create id=", "rotate id=", "revoke id=", "kind=ingest", "name=prom"} {
		if !strings.Contains(logged, want) {
			t.Errorf("audit lacks %q", want)
		}
	}
	for _, s := range []string{secret, secret2} {
		if strings.Contains(logged, s) {
			t.Error("a token secret is in the audit log")
		}
	}
	snap, _ := backend.Load(t.Context())
	if strings.Contains(string(snap.Data["cluster.default.amtokens"]), secret2) {
		t.Error("a token secret is in the store")
	}
}
