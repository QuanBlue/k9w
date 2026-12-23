package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// Obviously fake API keys; none may appear in any answer, audit or log line.
const (
	sharedKeySecret = "sk-ant-fake-shared-0123456789abcdef"
	bobKeySecret    = "sk-ant-fake-bob-own-9876543210"
)

// checkProvider answers the connectivity check: fine for model "qwen", an
// auth error quoting the key for anything else (as some providers do).
type checkProvider struct{}

func (checkProvider) Complete(_ context.Context, req ai.Request, on func(string)) (*ai.Response, error) {
	if req.Model != "qwen" {
		return nil, &ai.ProviderError{Status: 401, Code: "auth", Message: "Incorrect API key provided: " + sharedKeySecret}
	}
	if on != nil {
		on("ok")
	}
	return &ai.Response{Message: ai.Message{Role: ai.RoleAssistant, Text: "ok"}, Stop: ai.StopEnd}, nil
}

// newAILocalEnv is a local-mode server on real files in a temporary
// directory, with the assistant on and no --ai-config. It returns the
// directory and the log.
func newAILocalEnv(t *testing.T) (*env, string, *syncBuffer) {
	t.Helper()
	dir := t.TempDir()
	usersFile := filepath.Join(dir, "users.json")
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	cfg, err := config.Load([]string{"--kubeconfig=/unused", "--users-file=" + usersFile, "--external-url", origin, "--listen", addr, "--feature-ai"},
		func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	fk := newFakeKube(t)
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	ab, logs := &syncBuffer{}, &syncBuffer{}
	a, err := New(context.Background(), cfg, Deps{
		Factory: f, Audit: ab, Now: clk.Now, PasswordParams: cheap, RecheckInterval: 20 * time.Millisecond, Version: "v0.0.0-test",
		Logger:     slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		AIProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return checkProvider{}, nil },
	})
	if err != nil {
		t.Fatalf("the server does not start with --feature-ai and no --ai-config: %v", err)
	}
	t.Cleanup(a.Close)
	openPrimary(t, a, cfg.Groups)
	srv.Config.Handler = a.Server.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	e := &env{t: t, srv: srv, origin: origin, app: a, clock: clk, audit: ab, users: signedUsers(t, a, store.NewFileBackend(usersFile)), kube: fk}
	return e, dir, logs
}

const consoleDoc = `{"providers":[
	{"id":"claude","label":"Claude","type":"anthropic","allowUserKeys":true,"models":[{"id":"opus","label":"Opus","effort":"medium"}]},
	{"id":"local","type":"openai","baseURL":"http://ollama:11434/v1","allowInsecure":true,"models":[{"id":"qwen"}]}
],"allowedGroups":["k9w:editor","k9w:super-admin"],"groupLimits":{"k9w:editor":{"requestsPerMinute":5,"tokensPerDay":0}}}`

func TestAIAdminConsole(t *testing.T) {
	e, dir, logs := newAILocalEnv(t)
	var bodies []string
	keep := func(r resp) resp { bodies = append(bodies, string(r.body)); return r }

	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root := e.client()
	rootSecret, _ := root.enroll("root")
	bob := e.client()
	bob.enroll("bob")

	// Only admins.
	expect(t, keep(bob.do("GET", "/api/admin/ai", "")), 403, "admin_required")
	expect(t, keep(bob.do("PUT", "/api/admin/ai/config", consoleDoc)), 403, "admin_required")
	expect(t, keep(bob.do("PUT", "/api/admin/ai/providers/claude/key", `{"key":"x"}`)), 403, "admin_required")
	expect(t, keep(bob.post("/api/admin/ai/providers/claude/check", `{"model":"opus"}`)), 403, "admin_required")

	// No file, nothing on the web yet.
	r := keep(root.do("GET", "/api/admin/ai", ""))
	v := r.json()
	if r.status != 200 || v["enabled"] != true || v["source"] != "none" || v["file"] != "" || v["writable"] != true || len(v["groups"].([]any)) != 3 {
		t.Fatalf("view %d %s", r.status, r.body)
	}
	expect(t, keep(bob.do("GET", "/api/ai/config", "")), 200, "")

	// Validation names the field; key fields are refused.
	r = keep(root.do("PUT", "/api/admin/ai/config", `{"providers":[{"id":"c","type":"anthropic","apiKeyEnv":"K","models":[{"id":"m"}]}]}`))
	expect(t, r, 400, "invalid_config")
	if !strings.Contains(string(r.body), "unknown field") {
		t.Fatalf("message %s", r.body)
	}
	r = keep(root.do("PUT", "/api/admin/ai/config", `{"allowedGroups":["k9w:ops"]}`))
	expect(t, r, 400, "invalid_config")
	if !strings.Contains(string(r.body), "allowedGroups") {
		t.Fatalf("message %s", r.body)
	}
	expect(t, keep(root.do("PUT", "/api/admin/ai/config", `{"providers":[`+strings.Repeat(" ", ai.MaxDocBytes)+`]}`)), 413, "body_too_large")

	r = keep(root.do("PUT", "/api/admin/ai/config", consoleDoc))
	if r.status != 200 || r.json()["source"] != "web" {
		t.Fatalf("put %d %s", r.status, r.body)
	}
	expect(t, keep(root.do("PUT", "/api/admin/ai/providers/claude/key", `{"key":"  "}`)), 400, "invalid_key")
	expect(t, keep(root.do("PUT", "/api/admin/ai/providers/nope/key", `{"key":"k"}`)), 404, "unknown_provider")
	if r := keep(root.do("PUT", "/api/admin/ai/providers/claude/key", `{"key":"`+sharedKeySecret+`"}`)); r.status != 204 {
		t.Fatalf("set key %d %s", r.status, r.body)
	}

	// The check: ok with the time, or a short message without the key.
	r = keep(root.post("/api/admin/ai/providers/local/check", `{"model":"qwen"}`))
	if r.status != 200 || r.json()["ok"] != true || r.json()["ms"] == nil {
		t.Fatalf("check %d %s", r.status, r.body)
	}
	r = keep(root.post("/api/admin/ai/providers/claude/check", `{"model":"opus"}`))
	if r.status != 200 || r.json()["ok"] != false || !strings.Contains(string(r.body), "refused the key") {
		t.Fatalf("check %d %s", r.status, r.body)
	}
	expect(t, keep(root.post("/api/admin/ai/providers/claude/check", `{"model":"nope"}`)), 404, "unknown_provider")

	// What the user sees: which key each model uses, and the personal keys.
	r = keep(bob.do("GET", "/api/ai/config", ""))
	if s := string(r.body); r.status != 200 || !strings.Contains(s, `"ref":"claude/opus","label":"Opus","provider":"claude","redact":true,"key":"shared"`) ||
		!strings.Contains(s, `"ref":"local/qwen","label":"qwen","provider":"local","redact":true,"key":"none"}`) || !strings.Contains(s, `"userKeys":true`) {
		t.Fatalf("config %s", s)
	}
	expect(t, keep(bob.do("PUT", "/api/ai/keys/local", `{"key":"k"}`)), 403, "user_keys_disabled")
	if r := keep(bob.do("PUT", "/api/ai/keys/claude", `{"key":"`+bobKeySecret+`"}`)); r.status != 204 {
		t.Fatalf("own key %d %s", r.status, r.body)
	}
	r = keep(bob.do("GET", "/api/ai/keys", ""))
	if !strings.Contains(string(r.body), `{"id":"claude","label":"Claude","type":"anthropic","allowUserKeys":true,"hasOwnKey":true,"hasSharedKey":true}`) {
		t.Fatalf("keys %s", r.body)
	}
	if r := keep(bob.do("GET", "/api/ai/config", "")); !strings.Contains(string(r.body), `"provider":"claude","redact":true,"key":"own"`) {
		t.Fatalf("config %s", r.body)
	}
	r = keep(root.do("GET", "/api/admin/ai", ""))
	if s := string(r.body); !strings.Contains(s, `"keys":{"claude":"web","local":"none"}`) || !strings.Contains(s, `"userKeys":{"claude":1}`) {
		t.Fatalf("view %s", s)
	}

	// The store file: private, keys sealed.
	aiFile := filepath.Join(dir, "ai.json")
	st, err := os.Stat(aiFile)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("ai.json %v %v", st, err)
	}
	raw, _ := os.ReadFile(aiFile)
	if strings.Contains(string(raw), sharedKeySecret) || strings.Contains(string(raw), bobKeySecret) || !strings.Contains(string(raw), `"ukey.bob.claude"`) {
		t.Fatalf("ai.json %s", raw)
	}

	// Changes need a recent step-up; the check does not.
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, keep(root.do("PUT", "/api/admin/ai/config", consoleDoc)), 401, "stepup_required")
	expect(t, keep(root.do("DELETE", "/api/admin/ai/providers/claude/key", "")), 401, "stepup_required")
	// The check uses the stored key, so it needs the step-up too.
	expect(t, keep(root.post("/api/admin/ai/providers/local/check", `{"model":"qwen"}`)), 401, "stepup_required")
	expect(t, keep(root.post("/api/admin/ai/providers/local/check", `{"model":"qwen"}`, "X-CSRF-Token", "")), 403, "csrf_failed")
	if r := root.post("/api/auth/stepup", `{"code":"`+e.code(rootSecret)+`"}`); r.status != 200 {
		t.Fatalf("stepup %d %s", r.status, r.body)
	}
	root.me()
	if r := keep(root.post("/api/admin/ai/providers/local/check", `{"model":"qwen"}`)); r.status != 200 {
		t.Fatalf("check after the step-up %d %s", r.status, r.body)
	}

	// Deleting the account deletes its keys.
	if r := keep(root.do("DELETE", "/api/admin/users/bob", "")); r.status != 204 {
		t.Fatalf("delete bob %d %s", r.status, r.body)
	}
	if raw, _ := os.ReadFile(aiFile); strings.Contains(string(raw), "ukey.bob.") {
		t.Fatalf("bob's key survived the account: %s", raw)
	}

	// Removing a provider removes its keys; reset goes back to no config.
	r = keep(root.do("PUT", "/api/admin/ai/config", `{"providers":[{"id":"local","type":"openai","baseURL":"http://ollama:11434/v1","allowInsecure":true,"models":[{"id":"qwen"}]}]}`))
	if r.status != 200 || strings.Contains(string(r.body), "claude") {
		t.Fatalf("put %d %s", r.status, r.body)
	}
	if raw, _ := os.ReadFile(aiFile); strings.Contains(string(raw), "key.claude") {
		t.Fatalf("claude's key survived the provider: %s", raw)
	}
	r = keep(root.do("DELETE", "/api/admin/ai/config", ""))
	if r.status != 200 || r.json()["source"] != "none" {
		t.Fatalf("reset %d %s", r.status, r.body)
	}

	lines := e.audit.String()
	for _, want := range []string{
		`"user":"root","sourceIP":"127.0.0.1","action":"ai_config_change","resource":"ai","namespace":"","name":"","outcome":"success","detail":"providers=2 models=2 groups=k9w:editor,k9w:super-admin questionLog=refused"`,
		`"user":"root","sourceIP":"127.0.0.1","action":"ai_key_set","resource":"ai","namespace":"","name":"claude","outcome":"success","detail":"scope=shared"`,
		`"user":"bob","sourceIP":"127.0.0.1","action":"ai_key_set","resource":"ai","namespace":"","name":"claude","outcome":"success","detail":"scope=user"`,
		`"action":"ai_config_reset"`,
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("audit lacks %s\n%s", want, lines)
		}
	}
	all := strings.Join(bodies, "\n") + lines + logs.String()
	for _, secret := range []string{sharedKeySecret, bobKeySecret} {
		if strings.Contains(all, secret) {
			t.Fatalf("a key leaked into an answer, the audit log or the log")
		}
	}
}

func TestAIAdminWithTheFeatureOff(t *testing.T) {
	e := newEnv(t)
	c := adminClient(t, e)
	r := c.do("GET", "/api/admin/ai", "")
	if r.status != 200 || r.json()["enabled"] != false || r.json()["source"] != "none" {
		t.Fatalf("view %d %s", r.status, r.body)
	}
	expect(t, c.do("PUT", "/api/admin/ai/config", `{}`), 409, "ai_disabled")
	expect(t, c.post("/api/admin/ai/providers/p/check", `{"model":"m"}`), 409, "ai_disabled")
	expect(t, c.do("GET", "/api/ai/keys", ""), 403, "feature_disabled")
}

func TestAIStoreMissingDoesNotStopTheStart(t *testing.T) {
	// The in-cluster Secret k9w-ai is missing: the assistant runs from its
	// file configuration and the console cannot save.
	missing := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"kind":"Status","code":404,"reason":"NotFound","message":"secrets \"k9w-ai\" not found"}`)
	})
	api := httptest.NewServer(missing)
	defer api.Close()
	aiBackend, err := store.NewSecretBackend(&rest.Config{Host: api.URL}, "k9w", store.AISecretName)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	cfg, err := config.Load([]string{"--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url", origin, "--listen", addr,
		"--feature-ai", "--ai-config=/unused/ai.yaml"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	fk := newFakeKube(t)
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	ub := store.NewMemoryBackend()
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	a, err := New(context.Background(), cfg, Deps{
		Factory: f, UsersBackend: ub, KeysBackend: store.NewMemoryBackend(), AIBackend: aiBackend,
		Audit: &syncBuffer{}, Now: clk.Now, PasswordParams: cheap, Version: "v0.0.0-test",
		AIConfig:   testAIConfig(t),
		AIProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return answerProvider{}, nil },
	})
	if err != nil {
		t.Fatalf("a missing Secret k9w-ai stopped the start: %v", err)
	}
	t.Cleanup(a.Close)
	openPrimary(t, a, cfg.Groups)
	srv.Config.Handler = a.Server.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	e := &env{t: t, srv: srv, origin: origin, app: a, clock: clk, audit: &syncBuffer{}, users: signedUsers(t, a, ub), kube: fk}

	c := adminClient(t, e)
	r := c.do("GET", "/api/admin/ai", "")
	if v := r.json(); r.status != 200 || v["source"] != "file" || v["writable"] != false || !strings.Contains(v["storeProblem"].(string), "k9w-ai") {
		t.Fatalf("view %d %s", r.status, r.body)
	}
	expect(t, c.do("PUT", "/api/admin/ai/config", `{}`), 501, "ai_unavailable")
	expect(t, c.do("PUT", "/api/admin/ai/providers/p/key", `{"key":"k"}`), 501, "ai_unavailable")
	expect(t, c.do("PUT", "/api/ai/keys/p", `{"key":"k"}`), 501, "ai_unavailable")
	if r := c.do("GET", "/api/ai/config", ""); r.status != 200 || !strings.Contains(string(r.body), `"ref":"p/m"`) || strings.Contains(string(r.body), "userKeys") {
		t.Fatalf("config %d %s", r.status, r.body)
	}
}

// The AI settings follow the live group allowlist: a group created in the console can be
// allowed for the assistant at once, and one that is deleted stops being offered or matched.
func TestAIAdminUsesTheLiveGroupAllowlist(t *testing.T) {
	e, _, _ := newAILocalEnv(t)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	policy := e.app.Auth.GroupPolicy()
	custom := append(policy.Allowed(), "team-a:dev")

	doc := func(groups string) string {
		return `{"providers":[{"id":"claude","type":"anthropic","models":[{"id":"opus"}]}],"allowedGroups":` + groups + `}`
	}
	expect(t, root.do("PUT", "/api/admin/ai/config", doc(`["k9w:super-admin","team-a:dev"]`)), 400, "invalid_config")
	if err := policy.Set(custom); err != nil {
		t.Fatal(err)
	}
	if r := root.do("PUT", "/api/admin/ai/config", doc(`["k9w:super-admin","team-a:dev"]`)); r.status != 200 {
		t.Fatalf("a custom group of the allowlist is refused: %d %s", r.status, r.body)
	}
	if r := root.do("GET", "/api/admin/ai", ""); !strings.Contains(string(r.body), `"team-a:dev"`) {
		t.Fatalf("the view lacks the new group: %s", r.body)
	}

	// The group is deleted: still no error; it is no longer in the live
	// allowlist or active allowedGroups, and is surfaced in staleGroups.
	if err := policy.Set(policy.Allowed()[:0:0]); err == nil {
		t.Fatal("an empty allowlist was accepted")
	}
	var rest []string
	for _, g := range custom {
		if g != "team-a:dev" {
			rest = append(rest, g)
		}
	}
	if err := policy.Set(rest); err != nil {
		t.Fatal(err)
	}
	r := root.do("GET", "/api/admin/ai", "")
	if r.status != 200 {
		t.Fatalf("GET /api/admin/ai = %d %s", r.status, r.body)
	}
	var view struct {
		Config struct {
			AllowedGroups []string `json:"allowedGroups"`
		} `json:"config"`
		Groups      []string `json:"groups"`
		StaleGroups []string `json:"staleGroups"`
	}
	if err := json.Unmarshal(r.body, &view); err != nil {
		t.Fatalf("decode view: %v (%s)", err, r.body)
	}
	if slices.Contains(view.Groups, "team-a:dev") || slices.Contains(view.Config.AllowedGroups, "team-a:dev") {
		t.Fatalf("deleted group still active: groups=%v allowedGroups=%v", view.Groups, view.Config.AllowedGroups)
	}
	if !slices.Contains(view.StaleGroups, "team-a:dev") {
		t.Fatalf("deleted group not surfaced in staleGroups: %v", view.StaleGroups)
	}
}

// A fake provider with a model list: 401 unless the key is "good" (when a key
// is required), and it counts what it saw.
func TestAIAdminModels(t *testing.T) {
	const good = "sk-models-good-key-0123456789"
	var sawAuth string
	prov := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("authorization")
		if r.URL.Path == "/locked/models" && sawAuth != "Bearer "+good {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":{"message":"bad key `+sawAuth+`"}}`)
			return
		}
		io.WriteString(w, `{"data":[{"id":"zeta"},{"id":"alpha"}]}`)
	}))
	defer prov.Close()

	e, _, logs := newAILocalEnv(t)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root := e.client()
	root.enroll("root")
	bob := e.client()
	bob.enroll("bob")

	body := func(base, extra string) string {
		return `{"type":"openai-compatible","baseURL":"` + base + `","allowInsecure":true` + extra + `}`
	}
	expect(t, bob.post("/api/admin/ai/models", body(prov.URL, "")), 403, "admin_required")
	expect(t, root.post("/api/admin/ai/models", body(prov.URL, ""), "X-CSRF-Token", ""), 403, "csrf_failed")
	expect(t, root.post("/api/admin/ai/models", `{"nope":1}`), 400, "bad_request")
	expect(t, root.post("/api/admin/ai/models", `{"type":"openai-compatible","baseURL":""}`), 400, "bad_request")

	// No key needed.
	r := root.post("/api/admin/ai/models", body(prov.URL, ""))
	if r.status != 200 || !strings.Contains(string(r.body), `"models":[{"id":"alpha"},{"id":"zeta"}]`) {
		t.Fatalf("list %d %s", r.status, r.body)
	}
	if sawAuth != "" {
		t.Fatalf("auth sent without a key: %q", sawAuth)
	}

	// A refused key: a clear message, the key is not echoed.
	r = root.post("/api/admin/ai/models", body(prov.URL+"/locked", `,"apiKey":"sk-wrong-key-0123456789"`))
	expect(t, r, 502, "models_failed")
	if !strings.Contains(string(r.body), "the key was refused") || strings.Contains(string(r.body), "sk-wrong-key") {
		t.Fatalf("401 %s", r.body)
	}
	r = root.post("/api/admin/ai/models", body(prov.URL+"/locked", `,"apiKey":"`+good+`"`))
	if r.status != 200 || !strings.Contains(string(r.body), `"alpha"`) {
		t.Fatalf("good key %d %s", r.status, r.body)
	}

	// The stored shared key of a saved provider is the fallback.
	doc := `{"providers":[{"id":"lm","type":"openai-compatible","baseURL":"` + prov.URL + `/locked","allowInsecure":true,"models":[{"id":"alpha"}]}]}`
	if r := root.do("PUT", "/api/admin/ai/config", doc); r.status != 200 {
		t.Fatalf("put %d %s", r.status, r.body)
	}
	if r := root.do("PUT", "/api/admin/ai/providers/lm/key", `{"key":"`+good+`"}`); r.status != 204 {
		t.Fatalf("key %d %s", r.status, r.body)
	}
	r = root.post("/api/admin/ai/models", body(prov.URL+"/locked", `,"providerId":"lm"`))
	if r.status != 200 || !strings.Contains(string(r.body), `"zeta"`) {
		t.Fatalf("stored key %d %s", r.status, r.body)
	}
	// ... but only for its own base URL.
	r = root.post("/api/admin/ai/models", body(prov.URL+"/other", `,"providerId":"lm"`))
	expect(t, r, 400, "bad_request")

	if strings.Contains(logs.String()+e.audit.String(), good) {
		t.Fatal("a key leaked into the log or the audit")
	}
}

func TestAIAdminMetrics(t *testing.T) {
	const secret = "prom-token-0123456789-secret"
	var sawAuth []string
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = append(sawAuth, r.Header.Get("authorization"))
		if r.Header.Get("authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		io.WriteString(w, `{"status":"success","data":{"version":"3.0.0"}}`)
	}))
	defer prom.Close()

	e, dir, logs := newAILocalEnv(t)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root := e.client()
	root.enroll("root")
	bob := e.client()
	bob.enroll("bob")

	doc := `{"providers":[{"id":"local","type":"openai","baseURL":"http://ollama:11434/v1","allowInsecure":true,"models":[{"id":"qwen"}]}],
"metrics":{"prometheus":{"url":"` + prom.URL + `","authType":"bearer","username":"","caPEM":"","insecureSkipTLSVerify":false,"timeout":"5s","allowRawPromQL":false}}}`
	var bodies []string
	keep := func(r resp) resp { bodies = append(bodies, string(r.body)); return r }

	expect(t, bob.do("PUT", "/api/admin/ai/metrics/secret", `{"secret":"x"}`), 403, "admin_required")
	expect(t, bob.post("/api/admin/ai/metrics/check", `{"url":"`+prom.URL+`","authType":"none"}`), 403, "admin_required")
	// A secret needs a Prometheus with authentication first.
	expect(t, keep(root.do("PUT", "/api/admin/ai/metrics/secret", `{"secret":"`+secret+`"}`)), 400, "invalid_config")
	expect(t, keep(root.do("PUT", "/api/admin/ai/config", strings.Replace(doc, `"url":"`+prom.URL+`"`, `"url":"ftp://x"`, 1))), 400, "invalid_config")
	if r := keep(root.do("PUT", "/api/admin/ai/config", doc)); r.status != 200 {
		t.Fatalf("put %d %s", r.status, r.body)
	}
	expect(t, keep(root.do("PUT", "/api/admin/ai/metrics/secret", `{"secret":" "}`)), 400, "invalid_key")
	if r := keep(root.do("PUT", "/api/admin/ai/metrics/secret", `{"secret":"`+secret+`"}`)); r.status != 204 {
		t.Fatalf("set %d %s", r.status, r.body)
	}
	r := keep(root.do("GET", "/api/admin/ai", ""))
	if !strings.Contains(string(r.body), `"metricsSecret":"web"`) || !strings.Contains(string(r.body), `"authType":"bearer"`) || strings.Contains(string(r.body), secret) {
		t.Fatalf("view %s", r.body)
	}

	// The test button, with the stored secret (same server and type) and with a typed one.
	check := `{"url":"` + prom.URL + `","authType":"bearer","username":"","caPEM":"","insecureSkipTLSVerify":false,"timeout":"5s"`
	r = keep(root.post("/api/admin/ai/metrics/check", check+`}`))
	if r.status != 200 || r.json()["ok"] != true || r.json()["version"] != "3.0.0" {
		t.Fatalf("check %d %s", r.status, r.body)
	}
	r = keep(root.post("/api/admin/ai/metrics/check", check+`,"secret":"wrong-secret-0123456789"}`))
	if r.status != 200 || r.json()["ok"] != false || !strings.Contains(string(r.body), "refused the credentials") || strings.Contains(string(r.body), "wrong-secret") {
		t.Fatalf("wrong secret %d %s", r.status, r.body)
	}
	// The stored secret is not sent to another server: a check of another URL needs a secret typed.
	n := len(sawAuth)
	r = keep(root.post("/api/admin/ai/metrics/check", `{"url":"`+prom.URL+`/other","authType":"bearer"}`))
	if r.json()["ok"] != false || !strings.Contains(string(r.body), "no secret") || len(sawAuth) != n {
		t.Fatalf("the stored secret went to another URL: %s", r.body)
	}
	r = keep(root.post("/api/admin/ai/metrics/check", `{"url":"ftp://x","authType":"none"}`))
	expect(t, r, 400, "bad_request")
	r = keep(root.post("/api/admin/ai/metrics/check", `{"url":"http://169.254.169.254","authType":"none"}`))
	if r.status != 200 || r.json()["ok"] != false || !strings.Contains(string(r.body), "network policy") {
		t.Fatalf("metadata address %d %s", r.status, r.body)
	}
	expect(t, root.post("/api/admin/ai/metrics/check", check+`}`, "X-CSRF-Token", ""), 403, "csrf_failed")

	// The sealed store, and a change of server drops the secret.
	raw, _ := os.ReadFile(filepath.Join(dir, "ai.json"))
	if strings.Contains(string(raw), secret) || !strings.Contains(string(raw), `"prom.secret"`) {
		t.Fatalf("ai.json %s", raw)
	}
	other := strings.Replace(doc, prom.URL, "http://127.0.0.1:1", 1)
	if r := keep(root.do("PUT", "/api/admin/ai/config", other)); r.status != 200 || !strings.Contains(string(r.body), `"metricsSecret":"none"`) {
		t.Fatalf("put %d %s", r.status, r.body)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "ai.json")); strings.Contains(string(raw), `"prom.secret"`) {
		t.Fatalf("the secret followed the URL: %s", raw)
	}
	if r := keep(root.do("DELETE", "/api/admin/ai/metrics/secret", "")); r.status != 204 {
		t.Fatalf("delete %d %s", r.status, r.body)
	}

	lines := e.audit.String()
	for _, want := range []string{
		`"action":"ai_key_set","resource":"ai","namespace":"","name":"prometheus","outcome":"success","detail":"scope=metrics"`,
		`"action":"ai_key_delete","resource":"ai","namespace":"","name":"prometheus","outcome":"success","detail":"scope=metrics reason=endpoint_changed"`,
		`"action":"ai_probe"`,
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("audit lacks %s\n%s", want, lines)
		}
	}
	all := strings.Join(bodies, "\n") + lines + logs.String()
	if strings.Contains(all, secret) || strings.Contains(all, "wrong-secret") {
		t.Fatal("a secret leaked into an answer, the audit log or the log")
	}
}
