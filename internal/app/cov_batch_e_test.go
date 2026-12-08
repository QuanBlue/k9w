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
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestBatchERemainingReachableLines(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	extURL, _ := url.Parse("http://127.0.0.1:18080")

	// 1. replicas.go:52-54 — invoke default inClusterBackends / inClusterAIBackend / inClusterClustersBackend outside a pod.
	if _, _, err := inClusterBackends(""); err == nil {
		t.Fatal("expected default inClusterBackends to fail outside pod")
	}
	if _, err := inClusterAIBackend(""); err == nil {
		t.Fatal("expected default inClusterAIBackend to fail outside pod")
	}
	if _, err := inClusterClustersBackend(""); err == nil {
		t.Fatal("expected default inClusterClustersBackend to fail outside pod")
	}

	// 2. app.go:261 — pauseForRestore when a.ai.DropUnsaved() > 0.
	failConvShards := make([]store.Backend, store.ConvShards)
	for i := range failConvShards {
		failConvShards[i] = failingBackend{loadErr: errors.New("shard err"), saveErr: errors.New("shard err")}
	}
	failCS, err := ai.NewConvStore(failConvShards, make([]byte, 32), ai.ConvSecret, log, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	aiSvcUnsaved, err := ai.NewService(ai.Options{
		Config: &ai.Config{
			Providers: []ai.ProviderConfig{{ID: "local", Type: "openai", BaseURL: "http://127.0.0.1:1/v1", AllowInsecure: true, Models: []ai.ModelConfig{{ID: "m1"}}}},
		},
		Reader:      func(kube.Identity) (ai.Reader, error) { return nil, nil },
		NewProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return fakeAIProv{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	aiSvcUnsaved.SetConversations(failCS)
	// Run one turn via AskService (creates a conversation with dirty/unsaved changes because failCS Save fails).
	_ = aiSvcUnsaved.AskService(ctx, ai.ServiceQuestion{
		Identity: kube.Identity{Username: "alice", Groups: []string{auth.AdminGroup}},
		Reader:   nil, Model: "local/m1", Text: "hello",
	})
	var pauseLog bytes.Buffer
	(&App{ai: aiSvcUnsaved}).pauseForRestore(slog.New(slog.NewJSONHandler(&pauseLog, nil)))()
	aiSvcUnsaved.Close()
	if !strings.Contains(pauseLog.String(), "unsaved changes were dropped") {
		t.Fatalf("expected pauseForRestore dropped log, got %s", pauseLog.String())
	}

	// 3. app.go:520 (opts.Accounts non-ErrNotFound error) & app.go:610 (ca.administrator non-ErrNotFound error).
	var failUsersLoad atomic.Bool
	memU := store.NewMemoryBackend()
	flakyU := &seqBackend{
		inner: memU,
		failLoad: func(int32) error {
			if failUsersLoad.Load() {
				return errors.New("users store down")
			}
			return nil
		},
	}
	// c-up is down after the first check, so Suspect will not check it again: the next poll
	// of the registry made in New (doubled once per failure) must see it come back.
	clusterMonitorInterval = 20 * time.Millisecond
	defer func() { clusterMonitorInterval = 0 }()
	eFlaky := newEnvDeps(t, "", func(d *Deps) {
		d.UsersBackend = flakyU
		d.KeysBackend = store.NewMemoryBackend()
	}, "--cluster-allow-cidrs=127.0.0.1/32")
	hash, err := auth.HashPassword(testPassword, cheap)
	if err != nil {
		t.Fatal(err)
	}
	if err := eFlaky.app.users.Create(ctx, store.User{Username: "root", PasswordHash: hash, Groups: []string{auth.AdminGroup}}); err != nil {
		t.Fatal(err)
	}
	cFlaky := eFlaky.client()
	cFlaky.enroll("root")
	// Add a cluster and make cadmin a cluster-admin on it so PUT access triggers ca.administrator.
	fakeAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"major":"1","minor":"30","gitVersion":"v1.30.0"}`)
	}))
	defer fakeAPI.Close()
	if r := cFlaky.do(http.MethodPost, "/api/admin/clusters", `{"id":"c1","displayName":"C1","server":"`+fakeAPI.URL+`","token":"tok","insecure":true,"force":true}`); r.status != http.StatusCreated {
		t.Fatalf("add c1: %d %s", r.status, r.body)
	}
	if err := eFlaky.app.users.Create(ctx, store.User{Username: "cadmin", PasswordHash: hash, Groups: []string{"k9w:editor"}}); err != nil {
		t.Fatal(err)
	}
	cAdm := eFlaky.client()
	cAdm.enroll("cadmin")
	if r := cFlaky.do(http.MethodPut, "/api/admin/clusters/c1", `{"access":[{"subject":"user","name":"cadmin","role":"cluster-admin","namespaces":[]}]}`); r.status != http.StatusOK {
		t.Fatalf("grant cadmin: %d %s", r.status, r.body)
	}
	// Flip flakyU to fail Load; /api/cani?user=cadmin hits app.go:520 and cAdm PUT access hits app.go:610.
	failUsersLoad.Store(true)
	_ = cFlaky.do(http.MethodGet, "/api/cani?namespace=default&user=cadmin", "")
	_ = cAdm.do(http.MethodPut, "/api/admin/clusters/c1", `{"access":[{"subject":"user","name":"cadmin","role":"cluster-admin","namespaces":[]},{"subject":"user","name":"newu","role":"viewer","namespaces":["app"]}]}`)
	failUsersLoad.Store(false)

	// 4. app.go:647 (opts.AdminWarnings SignInWarnings) — trigger UntrustedProxy via POST /api/auth/login with XFF, then GET /api/diag.
	eWarn := newClusterEnv(t)
	cWarn := adminClient(t, eWarn)
	reqXFF := httptest.NewRequest(http.MethodPost, eWarn.origin+"/api/auth/login", strings.NewReader(`{"username":"nobody","password":"wrong"}`))
	reqXFF.RemoteAddr = "198.51.100.20:5555"
	reqXFF.Header.Set("Origin", eWarn.origin)
	reqXFF.Header.Set("X-Forwarded-For", "203.0.113.9")
	reqXFF.Header.Set("Content-Type", "application/json")
	eWarn.app.Server.Handler().ServeHTTP(httptest.NewRecorder(), reqXFF)
	if r := cWarn.do(http.MethodGet, "/api/diag", ""); r.status != http.StatusOK || !strings.Contains(string(r.body), "UntrustedProxy") {
		t.Fatalf("diag warning: %d %s", r.status, r.body)
	}

	// 5. app.go:578 (groupsAPI.rbac calling factory.OwnClientset) & app.go:682 (benv calling installationEnv).
	localDir := t.TempDir()
	localUF := filepath.Join(localDir, "users.json")
	impFac, err := kube.NewImpersonatingFactory(&rest.Config{Host: fakeAPI.URL}, "c", []string{auth.AdminGroup, "k9w:viewer"}, 4)
	if err != nil {
		t.Fatal(err)
	}
	srvLocal := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srvLocal.Close()
	localExtURL, _ := url.Parse(srvLocal.URL)
	clkLocal := &fakeClock{t: time.Now()}
	aLocal, err := New(ctx, &config.Config{
		Mode: config.ModeLocal, UsersFile: localUF, ExternalURL: localExtURL, Groups: []string{auth.AdminGroup, "k9w:viewer"},
	}, Deps{Factory: impFac, Audit: io.Discard, Logger: log, Now: clkLocal.Now})
	if err != nil {
		t.Fatalf("New local: %v", err)
	}
	defer aLocal.Close()
	srvLocal.Config.Handler = aLocal.Server.Handler()
	if err := aLocal.users.Create(ctx, store.User{Username: "root", PasswordHash: hash, Groups: []string{auth.AdminGroup}}); err != nil {
		t.Fatal(err)
	}
	eLocal := &env{t: t, app: aLocal, srv: srvLocal, origin: srvLocal.URL, clock: clkLocal}
	cLocal := eLocal.client()
	cLocal.enroll("root")
	if r := cLocal.do(http.MethodGet, "/api/admin/groups", ""); r.status != http.StatusOK {
		t.Fatalf("local groups: %d %s", r.status, r.body)
	}
	if r := cLocal.do(http.MethodGet, "/api/admin/backup", ""); r.status != http.StatusOK {
		t.Fatalf("local backup info: %d %s", r.status, r.body)
	}

	// 6. app.go:727 (reg.OnStateChange up=true): add a cluster initially down, then flip server up and check!
	var upFlag atomic.Bool
	flakyK8s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !upFlag.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"major":"1","minor":"30","gitVersion":"v1.30.0"}`)
	}))
	defer flakyK8s.Close()
	if r := cFlaky.do(http.MethodPost, "/api/admin/clusters", `{"id":"c-up","displayName":"CUp","server":"`+flakyK8s.URL+`","token":"tok","insecure":true,"force":true}`); r.status != http.StatusCreated {
		t.Fatalf("add c-up: %d %s", r.status, r.body)
	}
	// Start monitor so first probe sees c-up down, then flip upFlag and Suspect to trigger up transition!
	monCtx, monCancel := context.WithCancel(ctx)
	defer monCancel()
	eFlaky.app.Clusters.StartMonitor(monCtx)
	// Another cluster of the fixture ("default") may go down first: wait for c-up's own line.
	cUpLine := func(action string) bool {
		for _, l := range strings.Split(eFlaky.audit.String(), "\n") {
			if strings.Contains(l, `"action":"`+action+`"`) && strings.Contains(l, `"name":"c-up"`) {
				return true
			}
		}
		return false
	}
	deadlineDown := time.Now().Add(10 * time.Second)
	for !cUpLine("cluster_down") && time.Now().Before(deadlineDown) {
		time.Sleep(10 * time.Millisecond)
	}
	if !cUpLine("cluster_down") {
		t.Fatalf("expected c-up cluster_down in audit: %s", eFlaky.audit.String())
	}
	upFlag.Store(true)
	deadlineUp := time.Now().Add(10 * time.Second)
	for !cUpLine("cluster_up") && time.Now().Before(deadlineUp) {
		time.Sleep(10 * time.Millisecond)
	}
	monCancel()
	if !cUpLine("cluster_up") {
		t.Fatalf("expected c-up cluster_up in audit: %s", eFlaky.audit.String())
	}

	// 7. app.go:887, 891, 898-906, 913 — newAssistant Reader/Can/Protect closures via propose_action tool call!
	k8sCan := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			_, _ = io.WriteString(w, `{"kind":"APIVersions","versions":["v1"]}`)
		case "/api/v1":
			_, _ = io.WriteString(w, `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"pods","namespaced":true,"kind":"Pod","verbs":["get","list","delete"]}]}`)
		case "/apis":
			_, _ = io.WriteString(w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"apps","versions":[{"groupVersion":"apps/v1","version":"v1"}],"preferredVersion":{"groupVersion":"apps/v1","version":"v1"}}]}`)
		case "/apis/apps/v1":
			_, _ = io.WriteString(w, `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"apps/v1","resources":[{"name":"deployments","namespaced":true,"kind":"Deployment","verbs":["get","list","patch","update"]}]}`)
		case "/apis/apps/v1/namespaces/default/deployments/web":
			_, _ = io.WriteString(w, `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"default","uid":"1"},"spec":{"replicas":1,"selector":{"matchLabels":{"a":"b"}},"template":{"metadata":{"labels":{"a":"b"}},"spec":{"containers":[{"name":"c","image":"nginx"}]}}}}`)
		default:
			_, _ = io.WriteString(w, `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true}}`)
		}
	}))
	defer k8sCan.Close()
	cfgAI := &config.Config{
		Mode: config.ModeLocal, UsersFile: filepath.Join(t.TempDir(), "users.json"), ProtectedNamespaces: []string{"kube-system"},
		Features: config.Features{AI: true, ReadOnly: false},
	}
	aiCfg := &ai.Config{Providers: []ai.ProviderConfig{{ID: "local", Type: "openai", BaseURL: "http://127.0.0.1:1/v1", AllowInsecure: true, Models: []ai.ModelConfig{{ID: "m1"}}}}}

	// 7a. Primary cluster (dev identity) with propose_action -> hits Can (898-899, 902-903, 906) and Protect (913).
	proposeProv := &proposeAIProvider{}
	goodFac := kube.NewDevFactoryForConfig(&rest.Config{Host: k8sCan.URL})
	regGood := clusters.New(goodFac, nil, clusters.Options{NoBackgroundChecks: true})
	svc1, err := newAssistant(cfgAI, Deps{AIProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return proposeProv, nil }}, nil, regGood, audit.New(io.Discard), log, time.Now, aiCfg, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc1.Close()
	runAITurn(svc1, kube.DevIdentity())
	// 7b. Unknown cluster -> Reader hits FactoryFor error (887).
	runAITurn(svc1, kube.Identity{Username: "alice", Groups: []string{auth.AdminGroup}, Cluster: "no-such"})

	// 7c. Bad CA PEM factory -> Reader hits For error (891).
	badCAFac := kube.NewDevFactoryForConfig(&rest.Config{Host: "https://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("not-pem")}})
	regBad := clusters.New(badCAFac, nil, clusters.Options{NoBackgroundChecks: true})
	svc2, err := newAssistant(cfgAI, Deps{AIProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return proposeProv, nil }}, nil, regBad, audit.New(io.Discard), log, time.Now, aiCfg, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	runAITurn(svc2, kube.DevIdentity())

	// 7d. Can hitting FactoryFor error (900): remove remote cluster inside provider Complete right before propose_action!
	cStore, err := clusters.NewStore(store.NewMemoryBackend(), make([]byte, 32), log)
	if err != nil {
		t.Fatal(err)
	}
	pol7d, err := auth.NewGroupPolicy([]string{auth.AdminGroup, "k9w:editor", "team:drop"})
	if err != nil {
		t.Fatal(err)
	}
	imp7d, err := kube.NewImpersonatingFactory(&rest.Config{Host: k8sCan.URL}, "c", []string{auth.AdminGroup, "k9w:editor", "team:drop"}, 4)
	if err != nil {
		t.Fatal(err)
	}
	imp7d.UseAllowlist(pol7d)
	reg7d := clusters.New(imp7d, cStore, clusters.Options{
		Groups: pol7d, Net: &clusters.NetPolicy{AllowLoopback: true}, NoBackgroundChecks: true,
		Test: func(context.Context, clusters.Credentials) clusters.TestResult { return clusters.TestResult{OK: true} },
	})
	if _, err := reg7d.Add(ctx, clusters.Spec{ID: "temp-c", DisplayName: "Temp", Server: k8sCan.URL, Token: "t", Insecure: new(true)}, true); err != nil {
		t.Fatal(err)
	}
	provRemoveCluster := &proposeAIProvider{onFirst: func() { _ = reg7d.Remove(ctx, "temp-c") }}
	svc3, err := newAssistant(cfgAI, Deps{AIProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return provRemoveCluster, nil }}, nil, reg7d, audit.New(io.Discard), log, time.Now, aiCfg, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc3.Close()
	runAITurn(svc3, kube.Identity{Username: "root", Groups: []string{auth.AdminGroup}, Cluster: "temp-c"})

	// 7e. Can hitting f.For error (904): FactoryFor uses static groups (succeeds), while f.For checks
	// imp7e's dynamic GroupPolicy (revoked inside Complete right before propose_action)!
	pol7e, err := auth.NewGroupPolicy([]string{auth.AdminGroup, "k9w:editor", "team:drop"})
	if err != nil {
		t.Fatal(err)
	}
	imp7e, err := kube.NewImpersonatingFactory(&rest.Config{Host: k8sCan.URL}, "c", []string{auth.AdminGroup, "k9w:editor", "team:drop"}, 4)
	if err != nil {
		t.Fatal(err)
	}
	imp7e.UseAllowlist(pol7e)
	reg7e := clusters.New(imp7e, nil, clusters.Options{
		Groups: clusters.StaticGroups([]string{auth.AdminGroup, "k9w:editor", "team:drop"}), NoBackgroundChecks: true,
	})
	provRevokeGroup := &proposeAIProvider{onFirst: func() { _ = pol7e.Set([]string{auth.AdminGroup}) }}
	svc4, err := newAssistant(cfgAI, Deps{AIProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return provRevokeGroup, nil }}, nil, reg7e, audit.New(io.Discard), log, time.Now, aiCfg, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc4.Close()
	runAITurn(svc4, kube.Identity{Username: "ed", Groups: []string{"k9w:editor", "team:drop"}})

	// 8. app.go:1049 — newAuthService users.List failure when IntegrityPending == false!
	kbDone := store.NewMemoryBackend()
	keysDone, err := store.LoadOrCreateKeys(ctx, kbDone)
	if err != nil {
		t.Fatal(err)
	}
	usDone, err := store.NewUserStoreWithKeys(store.NewMemoryBackend(), keysDone, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := usDone.FinishIntegrityMigration(ctx, kbDone); err != nil {
		t.Fatal(err)
	}
	ubListFail := &seqBackend{
		inner: store.NewMemoryBackend(),
		failLoad: func(n int32) error {
			if n >= 3 { // 1: initial ub.Load OK; 2: MigrateGroupNames OK; 3: users.List fails!
				return errors.New("users list boom")
			}
			return nil
		},
	}
	if _, err := (&App{}).newAuthService(ctx, &config.Config{Mode: config.ModeLocal, ExternalURL: extURL, Groups: []string{auth.AdminGroup}}, Deps{UsersBackend: ubListFail, KeysBackend: kbDone, guard: &restoreGuard{}}, nil, audit.New(io.Discard), log, time.Now); err == nil || !strings.Contains(err.Error(), "users list boom") {
		t.Fatalf("expected users.List error, got %v", err)
	}

	// 9. backupapi.go:229 — info() with non-empty store.Usage() populated via SecretBackend.Load!
	secSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"k9w-users","namespace":"k9w","resourceVersion":"1"},"data":{"a":"YQ=="}}`)
	}))
	defer secSrv.Close()
	sb, err := store.NewSecretBackend(&rest.Config{Host: secSrv.URL}, "k9w", "k9w-users")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sb.Load(ctx); err != nil {
		t.Fatal(err)
	}
	bInfo := newBackupAPI(&backupAPI{
		svc: eWarn.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return makeTestBackupEnv(t), nil },
	})
	recUsage := httptest.NewRecorder()
	if err := bInfo.info(recUsage, httptest.NewRequest(http.MethodGet, "/", nil), auth.Session{Username: "root", Groups: []string{auth.AdminGroup}}); err != nil {
		t.Fatalf("info with usage: %v", err)
	}
	if !strings.Contains(recUsage.Body.String(), `"usage"`) {
		t.Fatalf("expected usage in backup info: %s", recUsage.Body.String())
	}

	// 10. backupapi.go:450 — MaxBytesError specifically on mr.NextPart() for the 2nd part!
	// Prepend a 3850-byte RFC 2046 multipart preamble so part 1 + closing boundary finishes inside
	// bufio's first 4096-byte Read, while part 2's 300-byte filename header extends past 4096 bytes
	// and hits MaxBytesReader limit 4150 inside the 2nd mr.NextPart() call!
	reqMB2, _ := multipartUpload(t, [][3]string{{"passphrase", "", "correct-horse-battery-staple-1234"}, {"file", strings.Repeat("f", 300) + ".k9wb", "payload"}})
	rawPart, _ := io.ReadAll(reqMB2.Body)
	rawBody := append([]byte(strings.Repeat("x", 3850)+"\r\n"), rawPart...)
	recMB2 := httptest.NewRecorder()
	reqMB2.Body = http.MaxBytesReader(recMB2, io.NopCloser(bytes.NewReader(rawBody)), 4150)
	bPrev := newBackupAPI(&backupAPI{
		svc: eWarn.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return makeTestBackupEnv(t), nil },
	})
	err = bPrev.preview(recMB2, reqMB2, auth.Session{Username: "root", Groups: []string{auth.AdminGroup}})
	var ae *auth.Error
	if !errors.As(err, &ae) || ae.Code != "backup_too_large" {
		t.Fatalf("NextPart MaxBytesError = %v, want backup_too_large", err)
	}

	// 10b. backupapi.go:473-474 — b.keep returns backup_busy if another admin fills b.pending between reserve() and keep()!
	envSrc := makeTestBackupEnv(t)
	var bKeepRace *backupAPI
	bKeepRace = newBackupAPI(&backupAPI{
		svc: eWarn.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) {
			bKeepRace.mu.Lock()
			bKeepRace.pending["other-tok"] = &pendingRestore{user: "other", expires: time.Now().Add(time.Hour)}
			bKeepRace.mu.Unlock()
			return envSrc, nil
		},
	})
	bkRaw, _, _ := makeTestBackupBytes(t, envSrc, "correct-horse-battery-staple-1234")
	reqKeepRace, _ := multipartUpload(t, [][3]string{{"passphrase", "", "correct-horse-battery-staple-1234"}, {"file", "b.k9wb", string(bkRaw)}})
	err = bKeepRace.preview(httptest.NewRecorder(), reqKeepRace, auth.Session{Username: "root", Groups: []string{auth.AdminGroup}})
	if !errors.As(err, &ae) || ae.Code != "backup_busy" {
		t.Fatalf("preview keep race = %v, want backup_busy", err)
	}

	// 11. backupapi.go:797 & objbackupapi.go:670 — PartialError with Written != nil!
	// Let PartUsers succeed and fail PartClusters (2nd part written) so pe.Written is non-nil!
	_, bkBundle, bkPass := makeTestBackupBytes(t, envSrc, "correct-horse-battery-staple-1234")
	authReq := httptest.NewRequest(http.MethodGet, eWarn.origin+"/", nil)
	authReq.AddCookie(&http.Cookie{Name: eWarn.cookieName(), Value: cWarn.cookie})
	stepSess, err := eWarn.app.Auth.Authenticate(authReq)
	if err != nil {
		t.Fatal(err)
	}
	partEnv2 := makeTestBackupEnv(t)
	partEnv2.Backends[backup.PartClusters] = &seqBackend{inner: partEnv2.Backends[backup.PartClusters], failSave: func() error { return errors.New("clusters write failed") }}
	bPart2 := newBackupAPI(&backupAPI{
		svc: eWarn.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		envFn: func() (*backup.Env, error) { return partEnv2, nil },
		hold:  func() func() { return func() {} }, settle: time.Millisecond,
	})
	tokP2, _, err := bPart2.keep(stepSess, bkBundle, bkPass)
	if err != nil {
		t.Fatal(err)
	}
	bPart2.mu.Lock()
	bPart2.pending[tokP2].created = time.Now().Add(-time.Hour)
	bPart2.mu.Unlock()
	recP2 := httptest.NewRecorder()
	if err := bPart2.restore(recP2, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"token":"`+tokP2+`","confirm":"restore"}`)), stepSess); err != nil {
		t.Fatalf("backupAPI partial written: %v", err)
	}
	if !strings.Contains(recP2.Body.String(), `"written":["`) {
		t.Fatalf("expected non-empty written in partial restore: %s", recP2.Body.String())
	}

	// Same for objBackupAPI.restore (670) AND objBackupAPI.open StorageError non-404 (495)!
	id1, _ := backup.GenerateIdentity()
	var ageBuf bytes.Buffer
	if _, err := backup.Export(ctx, envSrc, &ageBuf, backup.ExportOptions{Version: "test", Now: time.Now}, id1.Recipient()); err != nil {
		t.Fatal(err)
	}
	ageBundle, _ := backup.Open(bytes.NewReader(ageBuf.Bytes()), id1)
	partEnv3 := makeTestBackupEnv(t)
	partEnv3.Backends[backup.PartClusters] = &seqBackend{inner: partEnv3.Backends[backup.PartClusters], failSave: func() error { return errors.New("clusters write failed") }}
	obPart3 := &objBackup{
		cfg:        config.ObjectBackup{Bucket: "bkt", Prefix: "k9w/"},
		bucket:     &memObjBucket{objs: map[string][]byte{"k9w/g.k9wb": ageBuf.Bytes()}},
		env:        func() (*backup.Env, error) { return partEnv3, nil },
		recipients: []backup.Recipient{id1.Recipient()},
	}
	apiPart3 := &objBackupAPI{ob: obPart3, svc: eWarn.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, hold: func() func() { return func() {} }, settle: time.Millisecond}
	apiPart3.mount(http.NewServeMux())
	tokOB3, _ := apiPart3.keepPreview(stepSess, "k9w/g.k9wb", ageBundle.FileSHA256)
	apiPart3.mu.Lock()
	apiPart3.previews[tokOB3].created = time.Now().Add(-time.Hour)
	apiPart3.mu.Unlock()
	recOB3 := httptest.NewRecorder()
	if err := apiPart3.restore(recOB3, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"key":"k9w/g.k9wb","confirm":"restore","sha256":"`+ageBundle.FileSHA256+`","token":"`+tokOB3+`","identity":"`+id1.String()+`"}`)), stepSess); err != nil {
		t.Fatalf("objBackupAPI partial written: %v", err)
	}
	if !strings.Contains(recOB3.Body.String(), `"written":["`) {
		t.Fatalf("expected non-empty written in objBackup partial restore: %s", recOB3.Body.String())
	}

	// objBackupAPI.open StorageError non-404 (495) + (*objBackup)(nil).warnings() (251) + newObjBackup activity (130), Keep=0 (151), Slot cancel (146).
	var nilOB *objBackup
	if nilOB.warnings() != nil {
		t.Fatal("nil objBackup warnings != nil")
	}
	ob500 := &objBackup{cfg: config.ObjectBackup{Bucket: "bkt", Prefix: "k9w/"}, bucket: &failObjBucket{err: errors.New("500 internal")}}
	api500 := &objBackupAPI{ob: ob500, svc: eWarn.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log}
	api500.mount(http.NewServeMux())
	if _, _, err := api500.open(httptest.NewRequest(http.MethodPost, "/", nil), stepSess, &bucketRestoreBody{Key: "k9w/g.k9wb", Identity: id1.String()}, audit.BackupBucketPreview); err == nil {
		t.Fatal("expected storage 500 error")
	}
	baseOC := config.ObjectBackup{
		Bucket: "bkt", Endpoint: "http://127.0.0.1:1", AllowHTTP: true, PathStyle: true, Region: "us-east-1",
		Schedule: "0 2 * * *", Recipients: id1.Recipient().String(), CredentialsDir: t.TempDir(), Keep: 0,
	}
	// Keep=0 fails objbackup.New (151) AND uses activity != nil (130).
	if _, err := newObjBackup(&config.Config{ObjectBackup: baseOC}, Deps{ObjectBackupBucket: &memObjBucket{objs: map[string][]byte{}}, ObjectBackupEnv: func() (*backup.Env, error) { return envSrc, nil }}, store.NewMemoryBackend(), audit.New(io.Discard), nil, make(chan struct{}, 1), log, time.Now, nil, nil); err == nil {
		t.Fatal("expected Keep=0 objbackup.New error")
	}
	// Slot cancelled context (146): fill slot, start a RunNow before any scheduled catchup, then Stop() cancels its context!
	fullSlot := make(chan struct{}, 1)
	fullSlot <- struct{}{}
	baseOC.Keep = 2
	baseOC.Schedule = "0 0 1 1 *"
	obSlot, err := newObjBackup(&config.Config{ObjectBackup: baseOC}, Deps{
		ObjectBackupBucket: &memObjBucket{objs: map[string][]byte{}},
		ObjectBackupEnv:    func() (*backup.Env, error) { return envSrc, nil },
		ObjectBackupTick:   time.Hour,
	}, store.NewMemoryBackend(), audit.New(io.Discard), nil, fullSlot, log, time.Now, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	obSlot.start()
	// RunNow blocks in Slot; ignore ErrBusy if catchup already started and blocked in Slot!
	_, _ = obSlot.sched.RunNow(ctx, "root")
	// Give the run goroutine a brief moment to block on Slot, then stop cancels ctx -> hits line 146!
	time.Sleep(30 * time.Millisecond)
	obSlot.stop()

	// 12. objbackupsettings.go:469, 485, 489 — concurrent Pending in st.Update + creds.restore failure!
	bsDir := t.TempDir()
	bsStPath := filepath.Join(bsDir, "settings.json")
	bsSt := settings.NewStore(bsStPath)
	bsUF := filepath.Join(bsDir, "users.json")
	_ = os.WriteFile(bsUF, []byte(`{"version":1,"data":{}}`), 0o600)
	bsKC := filepath.Join(bsDir, "kc.yaml")
	_ = os.WriteFile(bsKC, []byte("apiVersion: v1\nkind: Config\nclusters: [{name: c, cluster: {server: http://127.0.0.1:1}}]\nusers: [{name: u, user: {token: t}}]\ncontexts: [{name: x, context: {cluster: c, user: u}}]\ncurrent-context: x\n"), 0o600)
	bsArgs := []string{"--kubeconfig", bsKC, "--users-file", bsUF, "--external-url", "http://127.0.0.1:18080"}
	bsCfg, err := config.Load(bsArgs, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	bsCreds := newCredsStore(bsUF, make([]byte, 32))
	if err := bsCreds.save(webCreds{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", Secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", Updated: time.Now(), By: "root"}); err != nil {
		t.Fatal(err)
	}
	bsSup := &stubSup{st: bsSt, args: bsArgs}
	// Resolve hook injects Pending into bsSt right inside b.check -> hits 469 (cur.Pending != nil) and 489 (errors.As auth.Error)!
	bsAPI := &backupSettingsAPI{
		sup: bsSup, cfg: bsCfg, svc: eWarn.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		creds: bsCreds,
		np: &clusters.NetPolicy{
			AllowLoopback: true,
			Resolver: funcResolver(func(context.Context, string, string) ([]netip.Addr, error) {
				_, _ = bsSt.Update(func(f *settings.File) error {
					f.Pending = &settings.Pending{Keys: []string{"listen"}, Deadline: time.Now().Add(time.Minute)}
					return nil
				})
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			}),
		},
		limit: newNetLimiter(backupTestsPerMinute, time.Minute),
	}
	putBody := `{"values":{"backup-s3-bucket":"bkt","backup-s3-endpoint":"http://localhost:9000","backup-s3-allow-http":"true","backup-s3-region":"us-east-1","backup-schedule":"0 2 * * *","backup-recipients":"` + id1.Recipient().String() + `"}}`
	if err := bsAPI.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/", strings.NewReader(putBody)), stepSess); err != errChangePending {
		t.Fatalf("backupSettingsAPI concurrent pending = %v, want errChangePending", err)
	}
	_ = os.Remove(bsStPath)
	// Make creds dir read-only AND settings dir read-only so st.Update fails AND creds.restore(prev) fails -> hits line 485!
	roBoth := filepath.Join(t.TempDir(), "roboth")
	_ = os.Mkdir(roBoth, 0o700)
	t.Cleanup(func() { _ = os.Chmod(roBoth, 0o700) })
	roCreds := newCredsStore(filepath.Join(roBoth, "users.json"), make([]byte, 32))
	if err := roCreds.save(webCreds{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", Secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", Updated: time.Now(), By: "root"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roBoth, 0o500); err != nil {
		t.Fatal(err)
	}
	bsROBoth := &backupSettingsAPI{
		sup: &stubSup{st: settings.NewStore(filepath.Join(roBoth, "settings.json")), args: bsArgs},
		cfg: bsCfg, svc: eWarn.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log,
		creds: roCreds, np: &clusters.NetPolicy{AllowLoopback: true}, limit: newNetLimiter(backupTestsPerMinute, time.Minute),
	}
	if err := bsROBoth.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"values":{"backup-s3-prefix":"p/"}}`)), stepSess); err == nil {
		t.Fatal("expected settings_unwritable + creds.restore failure")
	}
}

type proposeAIProvider struct {
	step    atomic.Int32
	onFirst func()
}

func (p *proposeAIProvider) Complete(_ context.Context, _ ai.Request, _ func(string)) (*ai.Response, error) {
	if p.step.Add(1) == 1 {
		if p.onFirst != nil {
			p.onFirst()
		}
		return &ai.Response{
			Stop: ai.StopToolUse,
			Message: ai.Message{
				Role: ai.RoleAssistant,
				ToolCalls: []ai.ToolCall{{
					ID:    "tc1",
					Name:  ai.ToolProposeAction,
					Input: json.RawMessage(`{"kind":"restart","gvr":"apps/v1/deployments","namespace":"default","name":"web","reason":"test"}`),
				}},
			},
		}, nil
	}
	return &ai.Response{Stop: ai.StopEnd, Message: ai.Message{Role: ai.RoleAssistant, Text: "done"}}, nil
}

type funcResolver func(ctx context.Context, network, host string) ([]netip.Addr, error)

func (f funcResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f(ctx, network, host)
}

func runAITurn(svc *ai.Service, id kube.Identity) {
	msg := json.RawMessage(`{"kind":"ask","model":"local/m1","text":"restart"}`)
	svc.Turn(context.Background(), id, netip.Addr{}, msg, func(ai.Event) bool { return true })
}
