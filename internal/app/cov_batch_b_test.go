package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
)

type stubSup struct {
	st       *settings.Store
	args     []string
	getenv   func(string) string
	pending  *settings.Pending
	restarts int
}

func (s *stubSup) Store() *settings.Store { return s.st }
func (s *stubSup) Args() []string         { return s.args }
func (s *stubSup) Getenv(k string) string {
	if s.getenv != nil {
		return s.getenv(k)
	}
	return ""
}
func (s *stubSup) Restart(string)             { s.restarts++ }
func (s *stubSup) Confirm() error             { return nil }
func (s *stubSup) RestartedAt() time.Time     { return time.Unix(1700000000, 0).UTC() }
func (s *stubSup) Pending() *settings.Pending { return s.pending }

type seqBackend struct {
	loadCount atomic.Int32
	failLoad  func(int32) error
	failSave  func() error
	inner     store.Backend
}

func (b *seqBackend) Load(ctx context.Context) (store.Snapshot, error) {
	n := b.loadCount.Add(1)
	if b.failLoad != nil {
		if err := b.failLoad(n); err != nil {
			return store.Snapshot{}, err
		}
	}
	return b.inner.Load(ctx)
}

func (b *seqBackend) Save(ctx context.Context, prev store.Snapshot, data map[string][]byte) error {
	if b.failSave != nil {
		if err := b.failSave(); err != nil {
			return err
		}
	}
	return b.inner.Save(ctx, prev, data)
}

func TestSettingsAPIRemainingBranches(t *testing.T) {
	e := newClusterEnv(t, "--cluster-allow-cidrs=127.0.0.1/32")
	dir := t.TempDir()
	stPath := filepath.Join(dir, "settings.json")
	st := settings.NewStore(stPath)

	// Fake kubeconfig for preCheck tests.
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"major":"1","minor":"30","gitVersion":"v1.30.0"}`)
	}))
	defer apiSrv.Close()
	kcPath := filepath.Join(dir, "kc.yaml")
	kcBody := "apiVersion: v1\nkind: Config\nclusters: [{name: c, cluster: {server: " + apiSrv.URL + "}}]\nusers: [{name: u, user: {token: t}}]\ncontexts: [{name: x, context: {cluster: c, user: u}}]\ncurrent-context: x\n"
	if err := os.WriteFile(kcPath, []byte(kcBody), 0o600); err != nil {
		t.Fatal(err)
	}
	ufPath := filepath.Join(dir, "users.json")
	if err := os.WriteFile(ufPath, []byte(`{"version":1,"data":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listenAddr := ln.Addr().String()
	_ = ln.Close()

	baseArgs := []string{"--kubeconfig", kcPath, "--users-file", ufPath, "--listen", listenAddr, "--external-url", "http://127.0.0.1:18080"}
	cfg, err := config.Load(baseArgs, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	// Clear Sources to cover rows() default fallback (line 129).
	cfgNoSrc := *cfg
	cfgNoSrc.Sources = map[string]string{}

	sup := &stubSup{st: st, args: baseArgs}
	var auditBuf bytes.Buffer
	s := &settingsAPI{
		cfg:   &cfgNoSrc,
		sup:   sup,
		svc:   e.app.Auth,
		users: e.app.users,
		audit: audit.New(&auditBuf),
		now:   time.Now,
		log:   slog.New(slog.DiscardHandler),
	}

	// rows() sets Source="default" when cfg.Sources lacks the key.
	rows := s.rows(t.Context(), nil)
	if len(rows) == 0 || rows[0].Source != "default" {
		t.Fatalf("rows default source: %+v", rows[:1])
	}

	// get(): unknown key in settings.json + failedPath exists on disk.
	if err := os.WriteFile(stPath, []byte(`{"version":1,"values":{"future-key":"x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings.FailedPath(stPath), []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := s.get(rec, httptest.NewRequest(http.MethodGet, "/api/admin/settings", nil), auth.Session{}); err != nil {
		t.Fatalf("get with unknown+setAside: %v", err)
	}
	if !strings.Contains(rec.Body.String(), `"ignored"`) || !strings.Contains(rec.Body.String(), `"setAside"`) {
		t.Fatalf("get body = %s", rec.Body.String())
	}

	// get() and put() when settings file is unreadable/corrupt.
	if err := os.WriteFile(stPath, []byte(`{corrupt`), 0o600); err != nil {
		t.Fatal(err)
	}
	superSess := auth.Session{Username: "root", Groups: []string{auth.AdminGroup}}
	nonSuperSess := auth.Session{Username: "cadmin", Groups: []string{"k9w:editor"}}
	if err := s.get(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/admin/settings", nil), superSess); err == nil {
		t.Fatal("expected get error on corrupt settings file")
	}
	if err := s.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(`{"values":{"log-level":"debug"}}`)), superSess); err == nil {
		t.Fatal("expected put error on corrupt settings file")
	}
	// confirm() when settings file is corrupt -> settings_unwritable.
	if err := s.confirm(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/settings/confirm", nil), superSess); err == nil {
		t.Fatal("expected confirm error on corrupt settings file")
	}
	// Reset valid settings file.
	_ = os.Remove(stPath)

	// put(): non-super-admin changing connectionKeys -> denied + errSettingsConnectionAdmin.
	err = s.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(`{"values":{"kubeconfig":"/tmp/other"}}`)), nonSuperSess)
	if err != errSettingsConnectionAdmin {
		t.Fatalf("non-super connectionKeys err = %v", err)
	}
	// put(): non-super-admin changing groups -> denied + errSettingsGroupsAdmin.
	err = s.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(`{"values":{"groups":"k9w:super-admin,team:ops"}}`)), nonSuperSess)
	if err != errSettingsGroupsAdmin {
		t.Fatalf("non-super groups err = %v", err)
	}
	// confirm(): non-super-admin confirming pending connectionKeys -> denied + errSettingsConnectionAdmin.
	sup.pending = &settings.Pending{Keys: []string{"kubeconfig"}}
	err = s.confirm(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/settings/confirm", nil), nonSuperSess)
	if err != errSettingsConnectionAdmin {
		t.Fatalf("non-super confirm err = %v", err)
	}
	sup.pending = nil

	// checkGroups(): failing users store returns unavailable.
	sBadUsers := *s
	sBadUsers.users = store.NewUserStore(failingBackend{loadErr: errors.New("users down")})
	if err := sBadUsers.checkGroups(context.Background(), []string{auth.AdminGroup}); err == nil {
		t.Fatal("expected checkGroups users error")
	}

	// preCheck(): listen change with samePort (different host, same port) binds :0 and closes.
	_, port, _ := net.SplitHostPort(listenAddr)
	ncfgSamePort := *cfg
	ncfgSamePort.Listen = net.JoinHostPort("127.0.0.1", port)
	if err := s.preCheck(context.Background(), &ncfgSamePort, []string{"listen"}, map[string]string{"listen": ncfgSamePort.Listen}); err != nil {
		t.Fatalf("preCheck samePort: %v", err)
	}

	// preCheck(): default checkCluster closure (s.checkCluster == nil) — bad kubeconfig (newFactory err) and valid kubeconfig (ServerVersion ok).
	s.refuseKubeconfig = func(string, string) error { return nil }
	badKCCfg := *cfg
	badKCCfg.Kubeconfig = filepath.Join(dir, "missing-kc.yaml")
	if err := s.preCheck(context.Background(), &badKCCfg, []string{"kubeconfig"}, map[string]string{"kubeconfig": badKCCfg.Kubeconfig}); err == nil {
		t.Fatal("expected preCheck bad kubeconfig error")
	}
	if err := s.preCheck(context.Background(), cfg, []string{"kubeconfig"}, map[string]string{"kubeconfig": kcPath}); err != nil {
		t.Fatalf("preCheck valid kubeconfig: %v", err)
	}

	// put(): concurrent pending change created during preCheck -> hits cur.Pending != nil inside st.Update and auth.Error unwrapping.
	s.checkCluster = func(context.Context, *config.Config) error {
		_, uerr := st.Update(func(f *settings.File) error {
			f.Pending = &settings.Pending{Keys: []string{"listen"}, Deadline: time.Now().Add(time.Minute)}
			return nil
		})
		return uerr
	}
	kc2 := filepath.Join(dir, "kc2.yaml")
	if err := os.WriteFile(kc2, []byte(kcBody), 0o600); err != nil {
		t.Fatal(err)
	}
	sup.args = baseArgs[2:] // from here the kubeconfig is not a flag: the console may set it
	err = s.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(`{"values":{"kubeconfig":"`+kc2+`"}}`)), superSess)
	if err != errChangePending {
		t.Fatalf("concurrent pending err = %v, want errChangePending", err)
	}
	_ = os.Remove(stPath)

	// put(): unwritable settings store (make parent dir read-only during preCheck) -> settings_unwritable.
	roDir := filepath.Join(dir, "ro")
	if err := os.Mkdir(roDir, 0o700); err != nil {
		t.Fatal(err)
	}
	roStore := settings.NewStore(filepath.Join(roDir, "settings.json"))
	sup.st = roStore
	s.checkCluster = func(context.Context, *config.Config) error {
		return os.Chmod(roDir, 0o500)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })
	err = s.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(`{"values":{"kubeconfig":"`+kc2+`"}}`)), superSess)
	var ae *auth.Error
	if !errors.As(err, &ae) || ae.Code != "settings_unwritable" {
		t.Fatalf("unwritable err = %v, want settings_unwritable", err)
	}
}

func TestClustersAPIRemainingBranches(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	e := newClusterEnv(t, "--cluster-allow-cidrs=127.0.0.1/32")

	// throttle and refund with nil limit.
	ca := &clustersAPI{
		reg:     e.app.Clusters,
		svc:     e.app.Auth,
		audit:   audit.New(io.Discard),
		now:     time.Now,
		log:     log,
		problem: "read-only store",
	}
	if err := ca.throttle(auth.Session{Username: "root"}); err != nil {
		t.Fatalf("nil limit throttle: %v", err)
	}
	ca.refund(auth.Session{Username: "root"}, clusters.ErrUnknown)

	// clusterError branches: CeilingError, ErrNoStore (with and without problem), ErrFull, ErrConflict, generic.
	for _, tc := range []struct {
		err  error
		code string
	}{
		{&clusters.CeilingError{}, "access_above_ceiling"},
		{clusters.ErrNoStore, "clusters_unavailable"},
		{store.ErrFull, "state_full"},
		{store.ErrConflict, "store_conflict"},
		{errors.New("boom"), "unavailable"},
	} {
		ae := ca.clusterError(tc.err)
		if ae.Code != tc.code {
			t.Fatalf("clusterError(%v) = %s, want %s", tc.err, ae.Code, tc.code)
		}
	}
	caNoProb := *ca
	caNoProb.problem = ""
	if ae := caNoProb.clusterError(clusters.ErrNoStore); ae.Code != "clusters_unavailable" {
		t.Fatalf("ErrNoStore no problem: %+v", ae)
	}

	// list with problem on a non-writable registry sets storeProblem.
	c := adminClient(t, e)
	roReg := clusters.New(kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"}), nil, clusters.Options{NoBackgroundChecks: true})
	caRO := *ca
	caRO.reg = roReg
	rec := httptest.NewRecorder()
	reqList := httptest.NewRequest(http.MethodGet, "/api/admin/clusters", nil)
	reqList.AddCookie(&http.Cookie{Name: e.cookieName(), Value: c.cookie})
	e.app.Auth.Scoped(false, caRO.list).ServeHTTP(rec, reqList)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"storeProblem":"read-only store"`) {
		t.Fatalf("list storeProblem: %d %s", rec.Code, rec.Body.String())
	}

	// add by non-super-admin -> errClusterConnection.
	nonSuper := auth.Session{Username: "bob", Groups: []string{"k9w:editor"}}
	if err := ca.add(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/clusters", strings.NewReader(`{"id":"c1"}`)), nonSuper); err != errClusterConnection {
		t.Fatalf("add non-super = %v", err)
	}

	// update changing both DisplayName and Access (neither accessOnly nor lookOnly) -> covers lines 349-350.
	fakeK8s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"major":"1","minor":"30","gitVersion":"v1.30.0"}`)
	}))
	defer fakeK8s.Close()
	rAdd := c.do(http.MethodPost, "/api/admin/clusters", `{"id":"c1","displayName":"C1","server":"`+fakeK8s.URL+`","token":"tok","insecure":true,"force":true}`)
	if rAdd.status != http.StatusCreated {
		t.Fatalf("add c1: %d %s", rAdd.status, rAdd.body)
	}
	rUpd := c.do(http.MethodPut, "/api/admin/clusters/c1", `{"displayName":"C1-renamed","access":[{"subject":"group","name":"k9w:viewer","role":"viewer","namespaces":[]}],"force":true}`)
	if rUpd.status != http.StatusOK {
		t.Fatalf("update c1 displayName+access: %d %s", rUpd.status, rUpd.body)
	}

	// testNew and testStored bad JSON body -> decode errors.
	superReq := httptest.NewRequest(http.MethodPost, "/api/admin/clusters/test", strings.NewReader(`{bad`))
	if err := ca.testNew(httptest.NewRecorder(), superReq, auth.Session{Username: "root"}); err == nil {
		t.Fatal("expected testNew decode error")
	}
	recTS := httptest.NewRecorder()
	reqTS := httptest.NewRequest(http.MethodPost, "/api/admin/clusters/c1/test", strings.NewReader(`{bad`))
	reqTS.SetPathValue("id", "c1")
	reqTS.AddCookie(&http.Cookie{Name: e.cookieName(), Value: c.cookie})
	reqTS.Header.Set(auth.CSRFHeader, c.csrf)
	e.app.Auth.Scoped(false, ca.testStored).ServeHTTP(recTS, reqTS)
	if recTS.Code != http.StatusBadRequest {
		t.Fatalf("testStored decode: %d %s", recTS.Code, recTS.Body.String())
	}

	// rbacApplied with unknown cluster -> clusterError.
	reqRBAC := httptest.NewRequest(http.MethodPost, "/api/admin/clusters/no-such/rbac/applied", nil)
	reqRBAC.SetPathValue("id", "no-such")
	if err := ca.rbacApplied(httptest.NewRecorder(), reqRBAC, auth.Session{Username: "root"}); err == nil {
		t.Fatal("expected rbacApplied error on unknown cluster")
	}

	// namesExist: unknown cluster, administrator error, userExists error.
	if err := ca.namesExist(ctx, "no-such", nil); err == nil {
		t.Fatal("expected namesExist unknown cluster error")
	}
	caErrAdm := *ca
	caErrAdm.administrator = func(context.Context, string) (bool, error) { return false, errors.New("users db down") }
	err := caErrAdm.namesExist(ctx, "c1", []clusters.AccessEntry{{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleViewer, Namespaces: []string{"app"}}})
	var ae *auth.Error
	if !errors.As(err, &ae) || ae.Code != "unavailable" {
		t.Fatalf("namesExist admin err = %v", err)
	}
	caErrUser := *ca
	caErrUser.administrator = func(context.Context, string) (bool, error) { return false, nil }
	caErrUser.userExists = func(context.Context, string) (bool, error) { return false, errors.New("users db down") }
	err = caErrUser.namesExist(ctx, "c1", []clusters.AccessEntry{{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleViewer, Namespaces: []string{"app"}}})
	if !errors.As(err, &ae) || ae.Code != "unavailable" {
		t.Fatalf("namesExist userExists err = %v", err)
	}

	// assign when cluster is outside caller's scope (zero Scope has no clusters) -> errNotYours.
	reqAssign := httptest.NewRequest(http.MethodPost, "/", nil)
	if err := ca.assign(reqAssign, nonSuper, "alice", auth.NewAccess{Cluster: "c1", Role: "viewer"}); err != errNotYours {
		t.Fatalf("assign out-of-scope = %v, want errNotYours", err)
	}

	// accessDetail & auditSafe: None=true, >150 char truncation, non-ASCII name.
	var many []clusters.AccessEntry
	many = append(many, clusters.AccessEntry{Subject: clusters.SubjectUser, Name: "ann\u00e9", Role: clusters.RoleViewer, None: true})
	for range 12 {
		many = append(many, clusters.AccessEntry{Subject: clusters.SubjectUser, Name: "longusername", Role: clusters.RoleEditor, Namespaces: []string{"ns-one", "ns-two"}})
	}
	det := accessDetail(many)
	if !strings.Contains(det, "user:ann?=viewer/none") || !strings.HasSuffix(det, " ...") {
		t.Fatalf("accessDetail = %q", det)
	}

	// clusterBackend: usersFile named clusters.json, ModeInCluster (err + ok), ModeDev.
	if b, prob := clusterBackend(&config.Config{Mode: config.ModeLocal, UsersFile: "/tmp/clusters.json"}, Deps{}); b != nil || !strings.Contains(prob, "clusters.json") {
		t.Fatalf("clusters.json collision: %v %q", b, prob)
	}
	origCB := inClusterClustersBackend
	t.Cleanup(func() { inClusterClustersBackend = origCB })
	inClusterClustersBackend = func(string) (store.Backend, error) { return nil, errors.New("no pod") }
	if b, prob := clusterBackend(&config.Config{Mode: config.ModeInCluster}, Deps{}); b != nil || !strings.Contains(prob, "no pod") {
		t.Fatalf("inCluster err: %v %q", b, prob)
	}
	inClusterClustersBackend = func(string) (store.Backend, error) { return store.NewMemoryBackend(), nil }
	if b, prob := clusterBackend(&config.Config{Mode: config.ModeInCluster}, Deps{}); b == nil || prob != "" {
		t.Fatalf("inCluster ok: %v %q", b, prob)
	}
	inClusterClustersBackend = origCB
	if b, prob := clusterBackend(&config.Config{Mode: config.ModeDev}, Deps{}); b != nil || !strings.Contains(prob, "dev mode") {
		t.Fatalf("dev mode: %v %q", b, prob)
	}

	// setupClusters: ErrNotFound, bad TOTP key (NewStore error), Migrate failure, shared reg.Load failure.
	fac := kube.NewDevFactoryForConfig(&rest.Config{Host: fakeK8s.URL})
	goodKeys := &store.Keys{TOTP: make([]byte, 32)}
	aApp := &App{keys: goodKeys}
	reg1 := clusters.New(fac, nil, clusters.Options{NoBackgroundChecks: true})
	if prob, err := aApp.setupClusters(ctx, &config.Config{Mode: config.ModeInCluster}, Deps{ClustersBackend: failingBackend{loadErr: store.ErrNotFound}}, reg1, nil, log); err != nil || !strings.Contains(prob, "does not exist") {
		t.Fatalf("setupClusters ErrNotFound: %q %v", prob, err)
	}
	// Bad TOTP key makes clusters.NewStore fail.
	badKeyApp := &App{keys: &store.Keys{TOTP: []byte("short")}}
	reg2 := clusters.New(fac, nil, clusters.Options{NoBackgroundChecks: true})
	if prob, err := badKeyApp.setupClusters(ctx, &config.Config{Mode: config.ModeLocal}, Deps{ClustersBackend: store.NewMemoryBackend()}, reg2, nil, log); err != nil || prob == "" {
		t.Fatalf("setupClusters bad key: %q %v", prob, err)
	}
	// Shared mode: initial Load succeeds, then reg.Load fails.
	sb := &seqBackend{
		inner: store.NewMemoryBackend(),
		failLoad: func(n int32) error {
			if n >= 3 { // 1: setupClusters probe, 2: Migrate Load, 3: reg.Load
				return errors.New("api server gone")
			}
			return nil
		},
	}
	reg3 := clusters.New(fac, nil, clusters.Options{NoBackgroundChecks: true})
	if _, err := aApp.setupClusters(ctx, &config.Config{Mode: config.ModeInCluster, Replicas: 2}, Deps{ClustersBackend: sb}, reg3, nil, log); err == nil || !strings.Contains(err.Error(), "api server gone") {
		t.Fatalf("setupClusters shared reg.Load err = %v", err)
	}
	// Migrate failure (legacy v1 record + failing Save logs warning and continues).
	migMem := store.NewMemoryBackend()
	// Store a valid v1 cluster record sealed with empty AAD so Migrate tries to re-seal & Save it.
	sealed, err := store.Seal(goodKeys.TOTP, nil, []byte(`{"token":"t"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = sealed
	migBackend := &seqBackend{
		inner: migMem,
		failLoad: func(n int32) error {
			if n == 2 { // Migrate's Load
				return errors.New("migrate load boom")
			}
			return nil
		},
	}
	reg4 := clusters.New(fac, nil, clusters.Options{NoBackgroundChecks: true})
	if _, err := aApp.setupClusters(ctx, &config.Config{Mode: config.ModeLocal}, Deps{ClustersBackend: migBackend}, reg4, nil, log); err != nil {
		t.Fatalf("setupClusters migrate err should be non-fatal: %v", err)
	}
}

func TestGroupsAPIRemainingBranches(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	e := newClusterEnv(t, "--cluster-allow-cidrs=127.0.0.1/32")

	// ensureEditRole: Get returns NotFound, Create returns AlreadyExists -> nil.
	csRace := k8sfake.NewClientset()
	csRace.PrependReactor("create", "clusterroles", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewAlreadyExists(schema.GroupResource{Group: "rbac.authorization.k8s.io", Resource: "clusterroles"}, clusters.EditRoleName)
	})
	if err := ensureEditRole(ctx, csRace); err != nil {
		t.Fatalf("ensureEditRole AlreadyExists = %v, want nil", err)
	}

	// rbacClass: AlreadyExists and DeadlineExceeded.
	if s := rbacClass(apierrors.NewAlreadyExists(schema.GroupResource{}, "x")); !strings.Contains(s, "already exists") {
		t.Fatalf("rbacClass AlreadyExists = %q", s)
	}
	if s := rbacClass(context.DeadlineExceeded); !strings.Contains(s, "did not answer in time") {
		t.Fatalf("rbacClass timeout = %q", s)
	}

	// labelValue truncates > 63 chars.
	longName := strings.Repeat("a", 70)
	if got := labelValue(longName); len(got) != 63 {
		t.Fatalf("labelValue len = %d, want 63", len(got))
	}

	// collect: RoleBindings().List fails, and sorting by Name and Subject.
	csListErr := k8sfake.NewClientset()
	csListErr.PrependReactor("list", "rolebindings", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("rb list denied")
	})
	pol, err := auth.NewGroupPolicy([]string{auth.AdminGroup, "k9w:viewer", "k9w:editor", "team:ops"})
	if err != nil {
		t.Fatal(err)
	}
	g := &groupsAPI{
		svc:    e.app.Auth,
		users:  e.app.users,
		policy: pol,
		log:    log,
	}
	if err := g.collect(ctx, csListErr, &snapshot{bindings: map[string][]bindingView{}}); err == nil || !strings.Contains(err.Error(), "rb list denied") {
		t.Fatalf("collect RB err = %v", err)
	}

	// Sorting in collect (same kind+ns, different names) and snapshot.view (same kind+ns+name, different subjects).
	csSort := k8sfake.NewClientset(
		&rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "rb-b", Namespace: "app"},
			RoleRef:    rbacv1.RoleRef{Kind: "ClusterRole", Name: "view"},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.GroupKind, Name: "team:ops"}, {Kind: rbacv1.GroupKind, Name: "k9w:admin"}},
		},
		&rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "rb-a", Namespace: "app"},
			RoleRef:    rbacv1.RoleRef{Kind: "ClusterRole", Name: "view"},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.GroupKind, Name: "team:ops"}},
		},
	)
	sn := &snapshot{
		bindings: map[string][]bindingView{},
		members:  map[string][]string{},
		primary:  func(string) []string { return []string{"k9w:admin"} },
	}
	if err := g.collect(ctx, csSort, sn); err != nil {
		t.Fatal(err)
	}
	v := sn.view("team:ops")
	if len(v.Bindings) != 3 || v.Bindings[0].Name != "rb-a" || v.Bindings[1].Subject != "k9w:admin" || v.Bindings[2].Subject != "team:ops" {
		t.Fatalf("sorted bindings = %+v", v.Bindings)
	}

	// snapshot/list/entry/doRemove error when users.List fails.
	gBadUsers := *g
	gBadUsers.users = store.NewUserStore(failingBackend{loadErr: errors.New("users down")})
	st := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))
	gBadUsers.store = func() *settings.Store { return st }
	superSess := auth.Session{Username: "root", Groups: []string{auth.AdminGroup}}
	nonSuperSess := auth.Session{Username: "bob", Groups: []string{"k9w:editor"}}
	if err := gBadUsers.list(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/admin/groups", nil), superSess); err == nil {
		t.Fatal("expected list users error")
	}
	if _, err := gBadUsers.entry(ctx, "team:ops"); err == nil {
		t.Fatal("expected entry users error")
	}
	if err := gBadUsers.doRemove(httptest.NewRequest(http.MethodDelete, "/api/admin/groups/team:ops", nil), superSess, "team:ops"); err == nil {
		t.Fatal("expected doRemove users error")
	}

	// create bad JSON, non-super-admin, checkBind nil asUser, checkBind resolve error.
	if err := g.create(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/groups", strings.NewReader(`{bad`)), superSess); err == nil {
		t.Fatal("expected create decode error")
	}
	if err := g.doCreate(httptest.NewRequest(http.MethodPost, "/api/admin/groups", nil), nonSuperSess, &createGroupRequest{Name: "team:x", Role: "view"}); err != errGroupCreateAdmin {
		t.Fatalf("doCreate non-super = %v", err)
	}
	if err := g.checkBind(ctx, superSess, "view", nil); err == nil {
		t.Fatal("expected checkBind nil asUser error")
	}
	gResErr := *g
	gResErr.asUser = func(kube.Identity) (kubernetes.Interface, error) { return k8sfake.NewClientset(), nil }
	gResErr.resolve = func(kube.Identity) (kube.Identity, error) { return kube.Identity{}, errors.New("no access") }
	if err := gResErr.checkBind(ctx, superSess, "view", nil); err == nil {
		t.Fatal("expected checkBind resolve error")
	}

	// Helper fake client that allows all SelfSubjectAccessReviews.
	allowCS := func() *k8sfake.Clientset {
		cs := k8sfake.NewClientset()
		cs.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
			return true, &authv1.SelfSubjectAccessReview{Status: authv1.SubjectAccessReviewStatus{Allowed: true}}, nil
		})
		return cs
	}

	// doCreate: g.rbac() error, ensureEditRole error, persistGroups error (triggers CRB undo), g.grant error.
	gCreate := *g
	gCreate.store = func() *settings.Store { return st }
	gCreate.asUser = func(kube.Identity) (kubernetes.Interface, error) { return allowCS(), nil }
	gCreate.rbac = func() (kubernetes.Interface, error) { return nil, errors.New("no client") }
	if err := gCreate.doCreate(httptest.NewRequest(http.MethodPost, "/api/admin/groups", nil), superSess, &createGroupRequest{Name: "team:new1", Role: "view"}); err == nil {
		t.Fatal("expected doCreate rbac error")
	}
	csEditErr := k8sfake.NewClientset()
	csEditErr.PrependReactor("create", "clusterroles", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("cannot create edit role")
	})
	gCreate.rbac = func() (kubernetes.Interface, error) { return csEditErr, nil }
	if err := gCreate.doCreate(httptest.NewRequest(http.MethodPost, "/api/admin/groups", nil), superSess, &createGroupRequest{Name: "team:new1", Role: "edit"}); err == nil {
		t.Fatal("expected doCreate ensureEditRole error")
	}
	// persistGroups failure triggers ClusterRoleBinding undo (line 543) and returns settings_unwritable (501-503).
	roDir := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(roDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })
	roSt := settings.NewStore(filepath.Join(roDir, "settings.json"))
	csUndo := k8sfake.NewClientset()
	gCreate.store = func() *settings.Store { return roSt }
	gCreate.rbac = func() (kubernetes.Interface, error) { return csUndo, nil }
	if err := gCreate.doCreate(httptest.NewRequest(http.MethodPost, "/api/admin/groups", nil), superSess, &createGroupRequest{Name: "team:new1", Role: "view"}); err == nil {
		t.Fatal("expected doCreate persistGroups error")
	}
	// Verify undo deleted the ClusterRoleBinding.
	if list, _ := csUndo.RbacV1().ClusterRoleBindings().List(ctx, metav1.ListOptions{}); len(list.Items) != 0 {
		t.Fatalf("undo did not remove CRB: %+v", list.Items)
	}
	// g.grant failure logs warning and still succeeds.
	gCreate.store = func() *settings.Store { return st }
	gCreate.grant = func(context.Context, string) error { return errors.New("grant warn") }
	if err := gCreate.doCreate(httptest.NewRequest(http.MethodPost, "/api/admin/groups", nil), superSess, &createGroupRequest{Name: "team:new1", Role: "view"}); err != nil {
		t.Fatalf("doCreate grant error should be non-fatal: %v", err)
	}

	// persistGroups when f.Pending != nil updates f.Pending.Previous["groups"].
	if _, err := st.Update(func(f *settings.File) error {
		f.Pending = &settings.Pending{Previous: map[string]string{"listen": "127.0.0.1:8080"}, Deadline: time.Now().Add(time.Minute), Keys: []string{"listen"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := g.persistGroups(ctx, st, []string{auth.AdminGroup, "team:ops"}); err != nil {
		t.Fatalf("persistGroups with pending: %v", err)
	}
	fLoaded, err := st.Load()
	if err != nil || fLoaded.Pending == nil || fLoaded.Pending.Previous["groups"] != auth.AdminGroup+",team:ops" {
		t.Fatalf("pending previous groups = %+v", fLoaded.Pending)
	}

	// doRemove branches: not writable (596), non-super-admin (604), rbac error (615),
	// deleteManaged error (618), persistGroups error (622), policy.Set empty error (625), forget error (629).
	gNoStore := *g
	gNoStore.store = nil
	if err := gNoStore.doRemove(httptest.NewRequest(http.MethodDelete, "/", nil), superSess, "team:ops"); err == nil {
		t.Fatal("expected doRemove not writable error")
	}
	gRem := *g
	gRem.store = func() *settings.Store { return st }
	if err := gRem.doRemove(httptest.NewRequest(http.MethodDelete, "/", nil), nonSuperSess, "team:ops"); err != errGroupDeleteAdmin {
		t.Fatalf("doRemove non-super = %v", err)
	}
	gRem.rbac = func() (kubernetes.Interface, error) { return nil, errors.New("no client") }
	if err := gRem.doRemove(httptest.NewRequest(http.MethodDelete, "/", nil), superSess, "team:ops"); err == nil {
		t.Fatal("expected doRemove rbac error")
	}
	csDelFail := k8sfake.NewClientset()
	csDelFail.PrependReactor("list", "clusterrolebindings", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("list crb fail")
	})
	gRem.rbac = func() (kubernetes.Interface, error) { return csDelFail, nil }
	if err := gRem.doRemove(httptest.NewRequest(http.MethodDelete, "/", nil), superSess, "team:ops"); err == nil {
		t.Fatal("expected doRemove deleteManaged error")
	}
	gRem.rbac = func() (kubernetes.Interface, error) { return k8sfake.NewClientset(), nil }
	gRem.store = func() *settings.Store { return roSt }
	if err := gRem.doRemove(httptest.NewRequest(http.MethodDelete, "/", nil), superSess, "team:ops"); err == nil {
		t.Fatal("expected doRemove persistGroups error")
	}
	// policy.Set fails when deleting the only group in the policy.
	soloPol, err := auth.NewGroupPolicy([]string{"team:solo"})
	if err != nil {
		t.Fatal(err)
	}
	gSolo := gRem
	gSolo.policy = soloPol
	gSolo.store = func() *settings.Store { return st }
	if err := gSolo.doRemove(httptest.NewRequest(http.MethodDelete, "/", nil), superSess, "team:solo"); err == nil {
		t.Fatal("expected doRemove empty policy.Set error")
	}
	// g.forget failure logs warning and still succeeds.
	gRem.store = func() *settings.Store { return st }
	gRem.forget = func(context.Context, string) error { return errors.New("forget warn") }
	if err := gRem.doRemove(httptest.NewRequest(http.MethodDelete, "/", nil), superSess, "team:ops"); err != nil {
		t.Fatalf("doRemove forget error should be non-fatal: %v", err)
	}

	// deleteManaged: CRB list err, RB list err, skipped annotations, CRB delete err, RB delete err.
	if err := deleteManaged(ctx, csDelFail, "team:a"); err == nil {
		t.Fatal("expected deleteManaged CRB list err")
	}
	if err := deleteManaged(ctx, csListErr, "team:a"); err == nil {
		t.Fatal("expected deleteManaged RB list err")
	}
	lbls := map[string]string{labelManagedBy: managedByValue, labelGroup: labelValue("team:a")}
	csDel := k8sfake.NewClientset(
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "crb-other", Labels: lbls, Annotations: map[string]string{annotationGroup: "team-a"}}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "crb-match", Labels: lbls, Annotations: map[string]string{annotationGroup: "team:a"}}},
		&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "rb-other", Namespace: "app", Labels: lbls, Annotations: map[string]string{annotationGroup: "team-a"}}},
		&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "rb-match", Namespace: "app", Labels: lbls, Annotations: map[string]string{annotationGroup: "team:a"}}},
	)
	csDel.PrependReactor("delete", "clusterrolebindings", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("crb delete denied")
	})
	csDel.PrependReactor("delete", "rolebindings", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("rb delete denied")
	})
	err = deleteManaged(ctx, csDel, "team:a")
	if err == nil || !strings.Contains(err.Error(), "crb delete denied") || !strings.Contains(err.Error(), "rb delete denied") {
		t.Fatalf("deleteManaged delete errs = %v", err)
	}

	// members(): decode error (677) and g.entry error after SetGroupMembers succeeds (687).
	reqBadMem := httptest.NewRequest(http.MethodPost, "/api/admin/groups/k9w:viewer/members", strings.NewReader(`{bad`))
	reqBadMem.SetPathValue("name", "k9w:viewer")
	if err := g.members(httptest.NewRecorder(), reqBadMem, superSess); err == nil {
		t.Fatal("expected members decode error")
	}
	e.addUser("memuser", "k9w:editor")
	gMemEntryErr := *g
	gMemEntryErr.users = store.NewUserStore(failingBackend{loadErr: errors.New("users list down")})
	reqMem := httptest.NewRequest(http.MethodPost, "/api/admin/groups/k9w:viewer/members", strings.NewReader(`{"add":["memuser"]}`))
	reqMem.SetPathValue("name", "k9w:viewer")
	if err := gMemEntryErr.members(httptest.NewRecorder(), reqMem, superSess); err == nil {
		t.Fatal("expected members g.entry error")
	}
}
