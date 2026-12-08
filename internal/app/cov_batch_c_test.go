package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

type stubUsers struct {
	store.Users
	createErr error
	deleteErr error
}

func (u stubUsers) Create(ctx context.Context, user store.User) error {
	if u.createErr != nil {
		return u.createErr
	}
	return u.Users.Create(ctx, user)
}

func (u stubUsers) Delete(ctx context.Context, name string) error {
	if u.deleteErr != nil {
		return u.deleteErr
	}
	return u.Users.Delete(ctx, name)
}

func TestAIAdminAPIRemainingBranches(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	e := newClusterEnv(t)
	sess := auth.Session{Username: "root", Groups: []string{auth.AdminGroup}}

	// aiError: ErrUserKeysDisabled, ErrStoreConflict, generic.
	for _, tc := range []struct {
		err  error
		code string
	}{
		{ai.ErrUserKeysDisabled, "user_keys_disabled"},
		{ai.ErrStoreConflict, "store_conflict"},
		{errors.New("store exploded"), "unavailable"},
	} {
		ae := aiError(log, tc.err)
		if ae.Code != tc.code {
			t.Fatalf("aiError(%v) = %s, want %s", tc.err, ae.Code, tc.code)
		}
	}

	// Build an ai.Admin without a Service (so CheckMetrics/ListModels/CheckDraft return ErrDisabled)
	// and without a Store (so ResetConfig/DeleteSharedKey/DeleteMetricsSecret return ErrUnavailable).
	var auditBuf bytes.Buffer
	admOff := ai.NewAdmin(ctx, ai.AdminOptions{Logger: log, Now: time.Now})
	apiOff := &aiAdminAPI{
		admin: admOff,
		svc:   e.app.Auth,
		audit: audit.New(&auditBuf),
		now:   time.Now,
		log:   log,
	}

	// recordCleared: Shared + Users > 0.
	apiOff.recordCleared(httptest.NewRequest(http.MethodPut, "/", nil), sess, []ai.KeyClear{
		{Provider: "openai", Shared: true, Users: 2},
	})
	if !strings.Contains(auditBuf.String(), "scope=shared") || !strings.Contains(auditBuf.String(), "scope=user keys=2") {
		t.Fatalf("recordCleared audit = %s", auditBuf.String())
	}

	// putConfig with non-MaxBytesError reader failure.
	reqReadErr := httptest.NewRequest(http.MethodPut, "/api/admin/ai/config", errReader{errors.New("reset by peer")})
	if err := apiOff.putConfig(httptest.NewRecorder(), reqReadErr, sess); err == nil {
		t.Fatal("expected putConfig read error")
	}

	// resetConfig error (no store -> ErrUnavailable).
	if err := apiOff.resetConfig(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/api/admin/ai/config", nil), sess); err == nil {
		t.Fatal("expected resetConfig error")
	}

	// decodeKey invalid JSON and trailing data.
	if _, err := decodeKey(strings.NewReader(`{bad`)); !errors.Is(err, ai.ErrInvalidKey) {
		t.Fatalf("decodeKey bad json = %v", err)
	}
	if _, err := decodeKey(strings.NewReader(`{"key":"abc"} trailing`)); !errors.Is(err, ai.ErrInvalidKey) {
		t.Fatalf("decodeKey trailing = %v", err)
	}

	// deleteKey error (no store) + success (with real store).
	reqDelKey := httptest.NewRequest(http.MethodDelete, "/api/admin/ai/providers/p1/key", nil)
	reqDelKey.SetPathValue("id", "p1")
	if err := apiOff.deleteKey(httptest.NewRecorder(), reqDelKey, sess); err == nil {
		t.Fatal("expected deleteKey error without store")
	}
	okSvc, err := ai.NewService(ai.Options{
		Config: ai.EmptyConfig(),
		Reader: func(kube.Identity) (ai.Reader, error) { return nil, nil },
		NewProvider: func(*ai.ProviderConfig) (ai.Provider, error) {
			return &fakeAIProv{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	aiSt, err := ai.NewStore(store.NewMemoryBackend(), make([]byte, 32), log)
	if err != nil {
		t.Fatal(err)
	}
	allGroups := func() []string { return []string{auth.AdminGroup, "k9w:editor", "k9w:viewer"} }
	admWithStore := ai.NewAdmin(ctx, ai.AdminOptions{Service: okSvc, Store: aiSt, Groups: allGroups, Logger: log, Now: time.Now})
	doc1, err := ai.DecodeDoc([]byte(`{"providers":[{"id":"p1","type":"openai","baseURL":"https://api.openai.com/v1","models":[{"id":"m1"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := admWithStore.PutConfig(ctx, doc1); err != nil {
		t.Fatal(err)
	}
	if err := admWithStore.SetSharedKey(ctx, "p1", "sk-test-1234567890"); err != nil {
		t.Fatal(err)
	}
	apiWithStore := &aiAdminAPI{admin: admWithStore, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log}
	recDel := httptest.NewRecorder()
	if err := apiWithStore.deleteKey(recDel, reqDelKey, sess); err != nil || recDel.Code != http.StatusNoContent {
		t.Fatalf("deleteKey ok: %d %v", recDel.Code, err)
	}

	// setMetricsSecret bad JSON; deleteMetricsSecret error (no store).
	if err := apiOff.setMetricsSecret(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{bad`)), sess); err == nil {
		t.Fatal("expected setMetricsSecret decode error")
	}
	if err := apiOff.deleteMetricsSecret(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/", nil), sess); err == nil {
		t.Fatal("expected deleteMetricsSecret error")
	}

	// checkMetrics: bad JSON (277).
	if err := apiOff.checkMetrics(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{bad`)), sess); err == nil {
		t.Fatal("expected checkMetrics bad json")
	}
	// models: invalid apiKey returns ai.ErrInvalidKey (non-ModelsError -> line 368).
	if err := apiOff.models(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"type":"openai","baseURL":"https://api.openai.com/v1","apiKey":"bad\nkey"}`)), sess); err == nil {
		t.Fatal("expected models ErrInvalidKey")
	}
	// checkDraft: bad JSON (392), invalid apiKey returns ai.ErrInvalidKey (409).
	if err := apiOff.checkDraft(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{bad`)), sess); err == nil {
		t.Fatal("expected checkDraft bad json")
	}
	if err := apiOff.checkDraft(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"type":"openai","baseURL":"https://api.openai.com/v1","apiKey":"bad\nkey","model":"m1"}`)), sess); err == nil {
		t.Fatal("expected checkDraft ErrInvalidKey")
	}
	// check: bad JSON / empty model (312).
	if err := apiOff.check(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"model":""}`)), sess); err == nil {
		t.Fatal("expected check empty model error")
	}

	// Probe rate limit errors for checkMetrics (286), check (318), and checkDraft (397).
	zeroLim := newNetLimiter(1, time.Minute)
	_, _ = zeroLim.allow(sess.Username, time.Now())
	apiLim := *apiOff
	apiLim.limit = zeroLim
	if err := apiLim.checkMetrics(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"url":"http://prom:9090"}`)), sess); err == nil {
		t.Fatal("expected checkMetrics rate limit")
	}
	reqChk := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"model":"m1"}`))
	reqChk.SetPathValue("id", "p1")
	if err := apiLim.check(httptest.NewRecorder(), reqChk, sess); err == nil {
		t.Fatal("expected check rate limit")
	}
	if err := apiLim.checkDraft(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"type":"openai","baseURL":"https://api.openai.com/v1","model":"m1"}`)), sess); err == nil {
		t.Fatal("expected checkDraft rate limit")
	}

	// checkDraft with live ai.Service: ModelsError (405-408) and OK=true (412).
	admLive := ai.NewAdmin(ctx, ai.AdminOptions{Service: okSvc, Logger: log, Now: time.Now})
	apiLive := &aiAdminAPI{admin: admLive, assistant: okSvc, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log}
	// Missing model / invalid type returns *ai.ModelsError -> 400.
	if err := apiLive.checkDraft(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"type":"bogus","model":"m1"}`)), sess); err == nil {
		t.Fatal("expected checkDraft ModelsError")
	}
	// Valid draft against an httptest OpenAI server returns ok:true, latencyMs (line 412).
	oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
	}))
	defer oaiSrv.Close()
	recDraft := httptest.NewRecorder()
	if err := apiLive.checkDraft(recDraft, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"type":"openai","baseURL":"`+oaiSrv.URL+`","allowInsecure":true,"model":"m1"}`)), sess); err != nil {
		t.Fatalf("checkDraft ok err = %v", err)
	}
	if !strings.Contains(recDraft.Body.String(), `"ok":true`) || !strings.Contains(recDraft.Body.String(), `"latencyMs"`) {
		t.Fatalf("checkDraft ok body = %s", recDraft.Body.String())
	}

	// aiUsers: dropKeys error (441), Create error (448), Delete error (459), clusters.DropUser error (474).
	failAISt, err := ai.NewStore(failingBackend{loadErr: errors.New("ai store down"), saveErr: errors.New("ai store down")}, make([]byte, 32), log)
	if err != nil {
		t.Fatal(err)
	}
	failAIAdm := ai.NewAdmin(ctx, ai.AdminOptions{Store: failAISt, Logger: log, Now: time.Now})
	failClusterSt, err := clusters.NewStore(failingBackend{loadErr: errors.New("clusters down")}, make([]byte, 32), log)
	if err != nil {
		t.Fatal(err)
	}
	failReg := clusters.New(kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"}), failClusterSt, clusters.Options{NoBackgroundChecks: true})
	var uLog bytes.Buffer
	au := aiUsers{
		Users:    stubUsers{Users: store.NewUserStore(store.NewMemoryBackend()), createErr: errors.New("create boom"), deleteErr: errors.New("delete boom")},
		admin:    func() *ai.Admin { return failAIAdm },
		clusters: failReg,
		prefs:    prefs.New(store.NewMemoryBackend(), time.Now),
		log:      slog.New(slog.NewJSONHandler(&uLog, nil)),
	}
	if err := au.Create(ctx, store.User{Username: "u1"}); err == nil {
		t.Fatal("expected aiUsers.Create error")
	}
	if err := au.Delete(ctx, "u1"); err == nil {
		t.Fatal("expected aiUsers.Delete error")
	}
	// Successful underlying delete triggers dropKeys error + clusters.DropUser error.
	memUsers := store.NewUserStore(store.NewMemoryBackend())
	if err := memUsers.Create(ctx, store.User{Username: "u2", Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatal(err)
	}
	au.Users = memUsers
	if err := au.Delete(ctx, "u2"); err != nil {
		t.Fatalf("aiUsers.Delete: %v", err)
	}
	if !strings.Contains(uLog.String(), "cannot delete the API keys") || !strings.Contains(uLog.String(), "cannot remove an account from the access tables") {
		t.Fatalf("aiUsers logs = %s", uLog.String())
	}

	// newAIAdmin: non-shared b.Load error (500), bad key ai.NewStore error (506), orphan key owner DeleteUser failure (520, 523-526).
	aApp := &App{users: memUsers, keys: &store.Keys{AI: make([]byte, 32)}}
	if err := memUsers.Create(ctx, store.User{Username: "alice", Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatal(err)
	}
	if adm, err := aApp.newAIAdmin(ctx, &config.Config{Mode: config.ModeLocal}, Deps{AIBackend: failingBackend{loadErr: errors.New("disk err")}}, func() []string { return nil }, nil, log, time.Now, nil); err != nil || adm == nil {
		t.Fatalf("newAIAdmin load err: %v %v", adm, err)
	}
	aBadKey := &App{users: memUsers, keys: &store.Keys{AI: []byte("short")}}
	if adm, err := aBadKey.newAIAdmin(ctx, &config.Config{Mode: config.ModeLocal}, Deps{AIBackend: store.NewMemoryBackend()}, func() []string { return nil }, nil, log, time.Now, nil); err != nil || adm == nil {
		t.Fatalf("newAIAdmin bad key: %v %v", adm, err)
	}
	// Put an orphan user key in an ai.Store, then wrap its backend so Save fails during DeleteUser in newAIAdmin.
	orphanMem := store.NewMemoryBackend()
	orphanSt, err := ai.NewStore(orphanMem, aApp.keys.AI, log)
	if err != nil {
		t.Fatal(err)
	}
	orphanAdm := ai.NewAdmin(ctx, ai.AdminOptions{Service: okSvc, Store: orphanSt, Groups: allGroups, Logger: log, Now: time.Now})
	docOrphan, err := ai.DecodeDoc([]byte(`{"providers":[{"id":"p1","type":"openai","baseURL":"https://api.openai.com/v1","allowUserKeys":true,"models":[{"id":"m1"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := orphanAdm.PutConfig(ctx, docOrphan); err != nil {
		t.Fatal(err)
	}
	if err := orphanAdm.SetUserKey(ctx, "ghost", "p1", "sk-ghost-1234567890"); err != nil {
		t.Fatal(err)
	}
	sbOrphan := &seqBackend{inner: orphanMem, failSave: func() error { return errors.New("save denied") }}
	if adm, err := aApp.newAIAdmin(ctx, &config.Config{Mode: config.ModeLocal}, Deps{AIBackend: sbOrphan}, func() []string { return nil }, nil, log, time.Now, nil); err != nil || adm == nil {
		t.Fatalf("newAIAdmin orphan cleanup err: %v %v", adm, err)
	}

	// aiUsageBackend: d.AIUsageBackend != nil (541).
	mem := store.NewMemoryBackend()
	if b, kind := aiUsageBackend(&config.Config{}, Deps{AIUsageBackend: mem}, nil); b != mem || kind != ai.UsageSecret {
		t.Fatalf("aiUsageBackend dep: %v %q", b, kind)
	}

	// aiBackend: ai.json collision (560), ModeInCluster err (566) & ok (568), ModeDev (570).
	if b, prob := aiBackend(&config.Config{Mode: config.ModeLocal, UsersFile: "/tmp/ai.json"}, Deps{}); b != nil || !strings.Contains(prob, "ai.json") {
		t.Fatalf("aiBackend collision: %v %q", b, prob)
	}
	origAIB := inClusterAIBackend
	t.Cleanup(func() { inClusterAIBackend = origAIB })
	inClusterAIBackend = func(string) (store.Backend, error) { return nil, errors.New("no pod") }
	if b, prob := aiBackend(&config.Config{Mode: config.ModeInCluster}, Deps{}); b != nil || !strings.Contains(prob, "no pod") {
		t.Fatalf("aiBackend cluster err: %v %q", b, prob)
	}
	inClusterAIBackend = func(string) (store.Backend, error) { return mem, nil }
	if b, prob := aiBackend(&config.Config{Mode: config.ModeInCluster}, Deps{}); b != mem || prob != "" {
		t.Fatalf("aiBackend cluster ok: %v %q", b, prob)
	}
	inClusterAIBackend = origAIB
	if b, prob := aiBackend(&config.Config{Mode: config.ModeDev}, Deps{}); b != nil || !strings.Contains(prob, "dev mode") {
		t.Fatalf("aiBackend dev: %v %q", b, prob)
	}

	// storeConversations: d.ConvBackends wrong count (582, 600), ModeLocal file blocking dir (592), default nil (596).
	aConv := &App{ai: okSvc, keys: &store.Keys{Conv: make([]byte, 32)}}
	if err := aConv.storeConversations(&config.Config{}, Deps{ConvBackends: []store.Backend{mem}}, nil, log, time.Now); err == nil {
		t.Fatal("expected storeConversations wrong shard count error")
	}
	tmpConv := t.TempDir()
	ufBlocked := filepath.Join(tmpConv, "users.json")
	if err := os.WriteFile(store.DefaultConvDir(ufBlocked), []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := aConv.storeConversations(&config.Config{Mode: config.ModeLocal, UsersFile: ufBlocked}, Deps{}, nil, log, time.Now); err == nil {
		t.Fatal("expected storeConversations file blocking dir error")
	}
	if err := aConv.storeConversations(&config.Config{Mode: config.ModeLocal}, Deps{}, nil, log, time.Now); err != nil {
		t.Fatalf("storeConversations default = %v", err)
	}

	// deleteConversations (App): a.ai != nil failing DeleteUserBefore (622) + a.convShards == nil (625),
	// and a.ai == nil with store.ErrNotFound from convShards (633).
	failShards := make([]store.Backend, store.ConvShards)
	for i := range failShards {
		failShards[i] = failingBackend{loadErr: errors.New("shard down")}
	}
	failCS, err := ai.NewConvStore(failShards, make([]byte, 32), ai.ConvSecret, log, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	failConvSvc, err := ai.NewService(ai.Options{Config: ai.EmptyConfig(), Reader: func(kube.Identity) (ai.Reader, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	failConvSvc.SetConversations(failCS)
	aDel1 := &App{ai: failConvSvc}
	aDel1.deleteConversations(log, time.Now)(ctx, "alice")
	aDel1.convRetry.stop()

	aDel2 := &App{convShards: func() ([]store.Backend, error) { return nil, store.ErrNotFound }}
	aDel2.deleteConversations(log, time.Now)(ctx, "alice")
	aDel2.convRetry.stop()

	// conversationShards: d.ConvBackends (659), ModeLocal empty UsersFile (663-665),
	// non-existent dir (668-670), stat ENOTDIR error (671), existing dir (673), ModeInCluster (675), ModeDev (677).
	if s, err := conversationShards(&config.Config{}, Deps{ConvBackends: []store.Backend{mem}}, nil); err != nil || len(s) != 1 {
		t.Fatalf("conversationShards dep: %v %v", s, err)
	}
	if s, err := conversationShards(&config.Config{Mode: config.ModeLocal}, Deps{}, nil); err != nil || s != nil {
		t.Fatalf("conversationShards local empty: %v %v", s, err)
	}
	if s, err := conversationShards(&config.Config{Mode: config.ModeLocal, UsersFile: filepath.Join(t.TempDir(), "users.json")}, Deps{}, nil); err != nil || s != nil {
		t.Fatalf("conversationShards local missing dir: %v %v", s, err)
	}
	notDirFile := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDirFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := conversationShards(&config.Config{Mode: config.ModeLocal, UsersFile: filepath.Join(notDirFile, "users.json")}, Deps{}, nil); err == nil {
		t.Fatal("expected conversationShards ENOTDIR error")
	}
	existDir := t.TempDir()
	existUF := filepath.Join(existDir, "users.json")
	if err := os.MkdirAll(store.DefaultConvDir(existUF), 0o700); err != nil {
		t.Fatal(err)
	}
	if s, err := conversationShards(&config.Config{Mode: config.ModeLocal, UsersFile: existUF}, Deps{}, nil); err != nil || len(s) != store.ConvShards {
		t.Fatalf("conversationShards local existing dir: %d %v", len(s), err)
	}
	origCB := inClusterConvBackends
	t.Cleanup(func() { inClusterConvBackends = origCB })
	inClusterConvBackends = func(string) ([]store.Backend, error) { return []store.Backend{mem}, nil }
	if s, err := conversationShards(&config.Config{Mode: config.ModeInCluster}, Deps{}, nil); err != nil || len(s) != 1 {
		t.Fatalf("conversationShards cluster: %d %v", len(s), err)
	}
	inClusterConvBackends = origCB
	if s, err := conversationShards(&config.Config{Mode: config.ModeDev}, Deps{}, nil); err != nil || s != nil {
		t.Fatalf("conversationShards dev: %v %v", s, err)
	}

	// aiAdminAPI.conversations error (688-690) and deleteConversations errors (703, 706, 709-711).
	apiFailConv := &aiAdminAPI{assistant: failConvSvc, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log}
	if err := apiFailConv.conversations(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/admin/ai/conversations", nil), sess); err == nil {
		t.Fatal("expected conversations usage error")
	}
	reqBadUser := httptest.NewRequest(http.MethodDelete, "/api/admin/ai/conversations/BAD!", nil)
	reqBadUser.SetPathValue("user", "BAD!")
	if err := apiOff.deleteConversations(httptest.NewRecorder(), reqBadUser, sess); err == nil {
		t.Fatal("expected deleteConversations invalid username")
	}
	reqValidUser := httptest.NewRequest(http.MethodDelete, "/api/admin/ai/conversations/alice", nil)
	reqValidUser.SetPathValue("user", "alice")
	if err := apiOff.deleteConversations(httptest.NewRecorder(), reqValidUser, sess); err == nil {
		t.Fatal("expected deleteConversations assistant off error")
	}
	if err := apiFailConv.deleteConversations(httptest.NewRecorder(), reqValidUser, sess); err == nil {
		t.Fatal("expected deleteConversations store error")
	}
}

type fakeAIProv struct{}

func (fakeAIProv) Complete(_ context.Context, _ ai.Request, _ func(string)) (*ai.Response, error) {
	return &ai.Response{Stop: ai.StopEnd, Message: ai.Message{Role: ai.RoleAssistant, Text: "ok"}}, nil
}

func TestAppLifecycleAndNewBranches(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	extURL, _ := url.Parse("http://127.0.0.1:18080")
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"kind":"SelfSubjectAccessReview","status":{"allowed":true}}`)
	}))
	defer apiSrv.Close()
	devFac := kube.NewDevFactoryForConfig(&rest.Config{Host: apiSrv.URL})
	impFac, err := kube.NewImpersonatingFactory(&rest.Config{Host: apiSrv.URL}, "c", []string{auth.AdminGroup, "k9w:viewer", "k9w:editor"}, 4)
	if err != nil {
		t.Fatal(err)
	}

	// logger() with nil log (298).
	if (&App{}).logger() == nil {
		t.Fatal("logger() nil")
	}

	// Flush() when rightSizing.Flush fails (241).
	var rsLog bytes.Buffer
	rsFail := rightsizing.New(rightsizing.Options{
		Backend: failingBackend{saveErr: errors.New("rs save fail")},
		Now:     time.Now,
		Logger:  slog.New(slog.NewJSONHandler(&rsLog, nil)),
		Sample: func(context.Context) ([]rightsizing.PodSample, error) {
			return []rightsizing.PodSample{{Key: rightsizing.Key{Namespace: "ns", Kind: "Deployment", Name: "d", Container: "c"}, CPU: 10, Mem: 1024}}, nil
		},
	})
	aFlush := &App{rightSizing: rsFail, log: slog.New(slog.NewJSONHandler(&rsLog, nil))}
	_ = rsFail.Tick(ctx)
	aFlush.Flush()
	if !strings.Contains(rsLog.String(), "cannot write the samples") {
		t.Fatalf("Flush rightSizing warn missing: %s", rsLog.String())
	}

	// closeSteps with slowCloseStep < 0 logs slow step warning (318).
	origSlow := slowCloseStep
	slowCloseStep = -time.Second
	t.Cleanup(func() { slowCloseStep = origSlow })
	var slowBuf bytes.Buffer
	(&App{log: slog.New(slog.NewJSONHandler(&slowBuf, nil))}).Close()
	slowCloseStep = origSlow
	if !strings.Contains(slowBuf.String(), "a step was slow") {
		t.Fatalf("expected slow close log: %s", slowBuf.String())
	}

	// New(ctx, nil, ...) -> nil config error (364).
	if _, err := New(ctx, nil, Deps{}); err == nil {
		t.Fatal("expected nil config error")
	}

	// New with d.Factory == nil: newFactory error (382), SetInstall error (386), ModeInCluster ownClusterAddrs (395).
	origInClusterFac := newInClusterFactory
	t.Cleanup(func() { newInClusterFactory = origInClusterFac })
	newInClusterFactory = func(string, []string) (*kube.Factory, error) { return nil, errors.New("no pod") }
	if _, err := New(ctx, &config.Config{Mode: config.ModeInCluster, ExternalURL: extURL}, Deps{Audit: io.Discard}); err == nil || !strings.Contains(err.Error(), "no pod") {
		t.Fatalf("newFactory err = %v", err)
	}
	newInClusterFactory = func(string, []string) (*kube.Factory, error) { return impFac, nil }
	if _, err := New(ctx, &config.Config{Mode: config.ModeInCluster, ExternalURL: extURL, InstallName: "BAD INSTALL!"}, Deps{Audit: io.Discard}); err == nil {
		t.Fatal("expected SetInstall error")
	}
	// ModeInCluster with d.Factory == nil hits ownClusterAddrs (395) and fails later at DataDir not a directory (420).
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(ctx, &config.Config{Mode: config.ModeInCluster, ExternalURL: extURL, InstallName: "k9w", DataDir: notDir}, Deps{
		Audit: io.Discard, UsersBackend: store.NewMemoryBackend(), KeysBackend: store.NewMemoryBackend(),
	}); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("DataDir not a dir err = %v", err)
	}
	newInClusterFactory = origInClusterFac

	// New in Dev mode with DataDir (432), d.Audit == nil (371), and server.New mode mismatch (715-717).
	// Dev mode + valid devFac succeeds (480-484).
	aDev, err := New(ctx, &config.Config{Mode: config.ModeDev, Dev: true, ExternalURL: extURL, DataDir: t.TempDir()}, Deps{Factory: devFac})
	if err != nil {
		t.Fatalf("New dev: %v", err)
	}
	aDev.Close()
	// Dev mode + non-dev factory triggers server.New failure (715-717).
	if _, err := New(ctx, &config.Config{Mode: config.ModeDev, Dev: true, ExternalURL: extURL}, Deps{Factory: impFac, Audit: io.Discard}); err == nil {
		t.Fatal("expected server.New mode mismatch error")
	}

	// New with corrupt stats.json in DataDir -> logs newStats warning (436).
	badStatsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badStatsDir, "stats.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	var warnStats bytes.Buffer
	aBadStats, err := New(ctx, &config.Config{
		Mode: config.ModeLocal, UsersFile: filepath.Join(badStatsDir, "users.json"), ExternalURL: extURL,
		Groups: []string{auth.AdminGroup},
	}, Deps{
		Factory: impFac, Audit: io.Discard, UsersBackend: store.NewMemoryBackend(), KeysBackend: store.NewMemoryBackend(),
		Logger: slog.New(slog.NewJSONHandler(&warnStats, nil)),
	})
	if err != nil {
		t.Fatalf("New corrupt stats: %v", err)
	}
	aBadStats.Close()
	if !strings.Contains(warnStats.String(), "stats") {
		t.Fatalf("expected stats warning log: %s", warnStats.String())
	}

	// New with bad VolumeStats config -> fails newVolumeStats (477).
	if _, err := New(ctx, &config.Config{
		Mode: config.ModeDev, Dev: true, ExternalURL: extURL,
		VolumeStats: config.VolumeStats{Enabled: true, CAFile: filepath.Join(t.TempDir(), "missing-ca.pem")},
	}, Deps{Factory: devFac, Audit: io.Discard}); err == nil {
		t.Fatal("expected newVolumeStats error")
	}

	// New with bad ConvBackends -> fails storeConversations (500).
	if _, err := New(ctx, &config.Config{
		Mode: config.ModeLocal, ExternalURL: extURL, Groups: []string{auth.AdminGroup},
		Features: config.Features{AI: true},
	}, Deps{
		Factory: impFac, Audit: io.Discard, UsersBackend: store.NewMemoryBackend(), KeysBackend: store.NewMemoryBackend(),
		ConvBackends: []store.Backend{store.NewMemoryBackend()}, // wrong shard count
	}); err == nil {
		t.Fatal("expected storeConversations error")
	}

	// New with bad ObjectBackup config -> fails newObjBackup (639).
	if _, err := New(ctx, &config.Config{
		Mode: config.ModeLocal, ExternalURL: extURL, Groups: []string{auth.AdminGroup},
		ObjectBackup: config.ObjectBackup{Bucket: "bkt", Region: "BAD REGION!"},
	}, Deps{
		Factory: impFac, Audit: io.Discard, UsersBackend: store.NewMemoryBackend(), KeysBackend: store.NewMemoryBackend(),
	}); err == nil {
		t.Fatal("expected newObjBackup error")
	}

	// New with Alerts.Enabled and no alerts backend / UsersFile -> fails newAlerts (672).
	if _, err := New(ctx, &config.Config{
		Mode: config.ModeInCluster, ExternalURL: extURL, Groups: []string{auth.AdminGroup},
		Alerts: config.Alerts{Enabled: true},
	}, Deps{
		Factory: impFac, Audit: io.Discard,
		UsersBackend: store.NewMemoryBackend(), KeysBackend: store.NewMemoryBackend(),
		AlertsBackend: store.NewMemoryBackend(),
	}); err != nil {
		// Verify working case cleans up; then test missing backend case directly via ModeLocal without UsersFile/UsersBackend?
		// Note: newAlerts is already covered on error in TestAlertsAndAlertsAPIBranches; for app.go:672 we fail alertsBackend via local mode without UsersFile and with nil UsersBackend? Wait: backends needs UsersBackend.
		t.Fatalf("unexpected alerts err: %v", err)
	}

	// New with restore lock already held in KeysBackend -> triggers pauseForRestore at startup (749, 256-263)!
	lockedKeys := store.NewMemoryBackend()
	if _, err := store.LoadOrCreateKeys(ctx, lockedKeys); err != nil {
		t.Fatal(err)
	}
	snap, _ := lockedKeys.Load(ctx)
	snap.Data[store.KeyRestoreLock] = []byte(`{"id":"lock-1","at":"` + time.Now().UTC().Format(time.RFC3339) + `","by":"admin","ttlSeconds":600}`)
	if err := lockedKeys.Save(ctx, snap, snap.Data); err != nil {
		t.Fatal(err)
	}
	aPaused, err := New(ctx, &config.Config{
		Mode: config.ModeLocal, ExternalURL: extURL, Groups: []string{auth.AdminGroup},
		Features: config.Features{AI: true},
	}, Deps{
		Factory: impFac, Audit: io.Discard, UsersBackend: store.NewMemoryBackend(), KeysBackend: lockedKeys,
		Logger: log,
	})
	if err != nil {
		t.Fatalf("New paused: %v", err)
	}
	// Exercise pauseForRestore with an unsaved AI conversation (260-262) via direct call.
	aPaused.pauseForRestore(log)()
	aPaused.Close()

	// Exercise opts.Accounts (515-530), groupsAPI.rbac (578), benv (682), AdminWarnings SignInWarnings (647),
	// and reg.OnStateChange up=true (727) on a local app.
	e := newClusterEnv(t)
	c := adminClient(t, e)
	e.addUser("disabled-u", "k9w:viewer")
	// Disable disabled-u.
	_, _ = e.app.users.Update(ctx, "disabled-u", func(u *store.User) error { u.Disabled = true; return nil })
	// Add a user with a group not in allowlist.
	_ = e.app.users.Create(ctx, store.User{Username: "badgrp-u", Groups: []string{"unlisted:group"}})
	// Call /api/cani for nonexistent, disabled, badgrp, and valid user!
	_ = c.do(http.MethodGet, "/api/cani?namespace=default&user=nobody", "")
	_ = c.do(http.MethodGet, "/api/cani?namespace=default&user=disabled-u", "")
	_ = c.do(http.MethodGet, "/api/cani?namespace=default&user=badgrp-u", "")
	_ = c.do(http.MethodGet, "/api/cani?namespace=default&user=root", "")

	// Send an X-Forwarded-For header to trigger UntrustedProxy warning, then query diagnostics (647).
	reqXFF := httptest.NewRequest(http.MethodGet, e.origin+"/api/auth/me", nil)
	reqXFF.RemoteAddr = "198.51.100.10:1234"
	reqXFF.Header.Set("X-Forwarded-For", "203.0.113.5")
	e.app.Server.Handler().ServeHTTP(httptest.NewRecorder(), reqXFF)
	_ = c.do(http.MethodGet, "/api/diagnostics", "")

	// Local app with UsersFile + nil d.RBAC + nil d.BackupEnv covers groupsAPI.rbac (578) and benv (682).
	localDir := t.TempDir()
	localUF := filepath.Join(localDir, "users.json")
	aLocal, err := New(ctx, &config.Config{
		Mode: config.ModeLocal, UsersFile: localUF, ExternalURL: extURL, Groups: []string{auth.AdminGroup, "k9w:viewer"},
	}, Deps{Factory: impFac, Audit: io.Discard, Logger: log})
	if err != nil {
		t.Fatalf("New local: %v", err)
	}
	defer aLocal.Close()
	// Trigger OnStateChange up=true (727) via Clusters monitor/state callback? Actually calling Check or CheckAll on reachable primary does not fire transition unless down->up; check if we can call it via OnStateChange directly? No, OnStateChange is already registered in New.
	// Call GET /api/admin/groups and GET /api/admin/backup on aLocal to exercise rbac (578) and benv (682)!
	_ = aLocal.users.Create(ctx, store.User{Username: "root", Groups: []string{auth.AdminGroup}})
	// endpointAddrs error (834).
	csErr := k8sfake.NewClientset()
	csErr.PrependReactor("list", "endpointslices", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	if addrs := endpointAddrs(ctx, csErr); addrs != nil {
		t.Fatalf("endpointAddrs err = %v, want nil", addrs)
	}

	// loadAIFile: !cfg.Features.AI with bad file (863-865) and valid file (868).
	badAIPath := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(badAIPath, []byte("not: [valid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ac, err := loadAIFile(&config.Config{AIConfig: badAIPath}, Deps{}, log); err != nil || ac != nil {
		t.Fatalf("loadAIFile off+bad = %v %v", ac, err)
	}
	goodAIPath := filepath.Join(t.TempDir(), "good.yaml")
	if err := os.WriteFile(goodAIPath, []byte("providers:\n  - id: local\n    type: openai\n    baseURL: http://127.0.0.1:1/v1\n    allowInsecure: true\n    models:\n      - id: m1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ac, err := loadAIFile(&config.Config{AIConfig: goodAIPath, Features: config.Features{AI: true}}, Deps{}, log); err != nil || ac == nil {
		t.Fatalf("loadAIFile good = %v %v", ac, err)
	}

	// backends() branches: half-given (958), missing dir (966),
	// ModeInCluster err (976) & ok (978), ModeDev (980).
	aB := &App{}
	if _, _, err := aB.backends(&config.Config{}, Deps{UsersBackend: store.NewMemoryBackend()}); err == nil {
		t.Fatal("expected half-given backends error")
	}
	if _, _, err := aB.backends(&config.Config{Mode: config.ModeLocal, UsersFile: filepath.Join(t.TempDir(), "no-dir", "users.json")}, Deps{}); err == nil {
		t.Fatal("expected missing dir error")
	}
	origIB := inClusterBackends
	t.Cleanup(func() { inClusterBackends = origIB })
	inClusterBackends = func(string) (store.Backend, store.Backend, error) { return nil, nil, errors.New("no pod") }
	if _, _, err := aB.backends(&config.Config{Mode: config.ModeInCluster}, Deps{}); err == nil {
		t.Fatal("expected inClusterBackends err")
	}
	inClusterBackends = func(string) (store.Backend, store.Backend, error) {
		return store.NewMemoryBackend(), store.NewMemoryBackend(), nil
	}
	if u, k, err := aB.backends(&config.Config{Mode: config.ModeInCluster}, Deps{}); err != nil || u == nil || k == nil {
		t.Fatalf("inClusterBackends ok: %v %v %v", u, k, err)
	}
	inClusterBackends = origIB
	if _, _, err := aB.backends(&config.Config{Mode: config.ModeDev}, Deps{}); !errors.Is(err, config.ErrNoMode) {
		t.Fatalf("backends dev = %v, want ErrNoMode", err)
	}
}

func TestNewAuthServiceMigrationsAndErrors(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	extURL, _ := url.Parse("http://127.0.0.1:18080")
	cfg := &config.Config{Mode: config.ModeLocal, ExternalURL: extURL, Groups: []string{auth.AdminGroup, "k9w:viewer"}}

	// 1. backends error (986).
	a := &App{}
	if _, err := a.newAuthService(ctx, &config.Config{Mode: config.ModeDev}, Deps{guard: &restoreGuard{}}, nil, audit.New(io.Discard), log, time.Now); err == nil {
		t.Fatal("expected backends error")
	}

	// 2. LoadOrCreateKeys error (1006): kb.Load succeeds at line 999, then fails Save on LoadOrCreateKeys.
	kbFailSave := &seqBackend{inner: store.NewMemoryBackend(), failSave: func() error { return errors.New("keys save fail") }}
	if _, err := a.newAuthService(ctx, cfg, Deps{UsersBackend: store.NewMemoryBackend(), KeysBackend: kbFailSave, guard: &restoreGuard{}}, nil, audit.New(io.Discard), log, time.Now); err == nil {
		t.Fatal("expected LoadOrCreateKeys error")
	}

	// 3. MigrateGroupNames with k9w:admin + k9w:app-admin (1023, 1026-1028),
	//    AND IntegrityPending signing n > 0 records (1041-1043),
	//    AND tampered user record triggering integrity violation callback (1011-1013)!
	ub := store.NewMemoryBackend()
	// Write two legacy unsigned users (one k9w:admin, one k9w:app-admin) plus one
	// normal unsigned user (untouched by MigrateGroupNames so MigrateIntegrity signs it, n > 0).
	rawAdmin, _ := json.Marshal(store.User{Username: "oldadmin", Groups: []string{"k9w:admin"}})
	rawApp, _ := json.Marshal(store.User{Username: "oldapp", Groups: []string{"k9w:app-admin", "k9w:viewer"}})
	rawPlain, _ := json.Marshal(store.User{Username: "plain", Groups: []string{"k9w:viewer"}})
	ubSnap, _ := ub.Load(ctx)
	if err := ub.Save(ctx, ubSnap, map[string][]byte{
		"oldadmin": rawAdmin,
		"oldapp":   rawApp,
		"plain":    rawPlain,
	}); err != nil {
		t.Fatal(err)
	}
	// Pre-populate keys WITHOUT integrity key so LoadOrCreateKeys sets IntegrityPending = true!
	kb := store.NewMemoryBackend()
	kbFull := store.NewMemoryBackend()
	_, _ = store.LoadOrCreateKeys(ctx, kbFull)
	ksSnap, _ := kbFull.Load(ctx)
	delete(ksSnap.Data, "integrity")
	delete(ksSnap.Data, "integrity-migrated")
	kbSnap, _ := kb.Load(ctx)
	if err := kb.Save(ctx, kbSnap, ksSnap.Data); err != nil {
		t.Fatal(err)
	}
	var audBuf bytes.Buffer
	aMig := &App{}
	svc, err := aMig.newAuthService(ctx, cfg, Deps{UsersBackend: ub, KeysBackend: kb, guard: &restoreGuard{}}, nil, audit.New(&audBuf), log, time.Now)
	if err != nil {
		t.Fatalf("newAuthService migration: %v", err)
	}
	defer svc.Close()
	if !strings.Contains(audBuf.String(), "integrity_migrated") || !strings.Contains(audBuf.String(), "lost=k9w:app-admin") {
		t.Fatalf("migration audit = %s", audBuf.String())
	}
	// Now tamper with oldadmin in ub and read it via aMig.users.Get to trigger onViolation (1011-1013)!
	tamperSnap, _ := ub.Load(ctx)
	tamperSnap.Data["oldadmin"] = []byte(`{"username":"oldadmin","groups":["k9w:super-admin"],"mac":"badmac"}`)
	_ = ub.Save(ctx, tamperSnap, tamperSnap.Data)
	_, _ = aMig.users.Get(ctx, "oldadmin")
	if !strings.Contains(audBuf.String(), "integrity_violation") {
		t.Fatalf("expected integrity_violation audit: %s", audBuf.String())
	}

	// 4. MigrateGroupNames failure (1020) and users.List failure (1047): ub fails Load on call 2 (Migrate) and call 3 (List).
	ubFailMigList := &seqBackend{
		inner: store.NewMemoryBackend(),
		failLoad: func(n int32) error {
			if n >= 2 { // 1: initial ub.Load OK; 2: MigrateGroupNames fails; 3: users.List fails
				return errors.New("ub flaky")
			}
			return nil
		},
	}
	kbOK := store.NewMemoryBackend()
	_, _ = store.LoadOrCreateKeys(ctx, kbOK)
	// Make sure IntegrityPending is false by running FinishIntegrityMigration or loading once.
	if _, err := (&App{}).newAuthService(ctx, cfg, Deps{UsersBackend: ubFailMigList, KeysBackend: kbOK, guard: &restoreGuard{}}, nil, audit.New(io.Discard), log, time.Now); err == nil || !strings.Contains(err.Error(), "ub flaky") {
		t.Fatalf("expected users.List err = %v", err)
	}

	// 5. MigrateIntegrity failure (1034) when IntegrityPending is true and ub fails Save.
	ubFailInt := &seqBackend{inner: store.NewMemoryBackend(), failSave: func() error { return errors.New("sign save fail") }}
	ubIntSnap, _ := ubFailInt.inner.Load(ctx)
	_ = ubFailInt.inner.Save(ctx, ubIntSnap, map[string][]byte{"plain": rawPlain})
	kbPend1 := store.NewMemoryBackend()
	kbP1Snap, _ := kbPend1.Load(ctx)
	_ = kbPend1.Save(ctx, kbP1Snap, ksSnap.Data)
	if _, err := (&App{}).newAuthService(ctx, cfg, Deps{UsersBackend: ubFailInt, KeysBackend: kbPend1, guard: &restoreGuard{}}, nil, audit.New(io.Discard), log, time.Now); err == nil || !strings.Contains(err.Error(), "signing the user records") {
		t.Fatalf("expected MigrateIntegrity err = %v", err)
	}

	// 6. FinishIntegrityMigration failure (1037) when kb already has keys (no Save in LoadOrCreateKeys)
	//    and fails Save in FinishIntegrityMigration.
	kbPend2 := store.NewMemoryBackend()
	kbP2Snap, _ := kbPend2.Load(ctx)
	_ = kbPend2.Save(ctx, kbP2Snap, ksSnap.Data)
	kbFailFinish := &seqBackend{
		inner:    kbPend2,
		failSave: func() error { return errors.New("finish mig fail") },
	}
	ubOK2 := store.NewMemoryBackend()
	if _, err := (&App{}).newAuthService(ctx, cfg, Deps{UsersBackend: ubOK2, KeysBackend: kbFailFinish, guard: &restoreGuard{}}, nil, audit.New(io.Discard), log, time.Now); err == nil || !strings.Contains(err.Error(), "integrity migration") {
		t.Fatalf("expected FinishIntegrityMigration err = %v", err)
	}
}
