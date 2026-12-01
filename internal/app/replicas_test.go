package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

type brokenBackend struct{}

func (brokenBackend) Load(context.Context) (store.Snapshot, error) {
	return store.Snapshot{}, errors.New("the API server is away")
}

func (brokenBackend) Save(context.Context, store.Snapshot, map[string][]byte) error {
	return errors.New("the API server is away")
}

// replicaSet is two in-cluster apps on the same stores and audit volume,
// behind one address: pick chooses the one that answers, like a load balancer.
type replicaSet struct {
	*env
	apps  []*App
	pick  atomic.Int32
	audit string // the audit file flag
}

// replicaConfig is the configuration and the dependencies of replica i of two.
func replicaConfig(t *testing.T, origin, addr, auditFile string, i int) (*config.Config, Deps) {
	t.Helper()
	args := []string{"--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url", origin,
		"--listen", addr, "--session-idle-timeout=30m", "--cluster-allow-cidrs=127.0.0.0/8"}
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode, cfg.UsersFile = config.ModeInCluster, ""
	cfg.Replicas, cfg.ReplicaName, cfg.AuditFile = 2, []string{"k9w-a", "k9w-b"}[i], auditFile
	fk := newFakeKube(t)
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, Deps{Factory: f, ClusterTest: fakeClusterTest, ClusterRateLimit: 1000, PasswordParams: cheap,
		RecheckInterval: 20 * time.Millisecond, ReplicaPoll: 20 * time.Millisecond, Version: "v0.0.0-test"}
}

func newReplicaSet(t *testing.T) *replicaSet {
	t.Helper()
	r := &replicaSet{audit: filepath.Join(t.TempDir(), "audit.jsonl")}
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	ub, kb := store.NewMemoryBackend(), store.NewMemoryBackend()
	lb, act, aib, cb := store.NewMemoryBackend(), store.NewMemoryBackend(), store.NewMemoryBackend(), store.NewMemoryBackend()
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	out := &syncBuffer{}
	var handlers []http.Handler
	for i := range 2 {
		cfg, d := replicaConfig(t, origin, addr, r.audit, i)
		d.UsersBackend, d.KeysBackend, d.LoginsBackend, d.ActivityBackend = ub, kb, lb, act
		d.AIBackend, d.ClustersBackend, d.Audit, d.Now = aib, cb, out, clk.Now
		a, err := New(context.Background(), cfg, d)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		r.apps = append(r.apps, a)
		handlers = append(handlers, a.Server.Handler())
	}
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		handlers[r.pick.Load()].ServeHTTP(w, req)
	})
	srv.Start()
	t.Cleanup(srv.Close)
	r.env = &env{t: t, srv: srv, origin: origin, app: r.apps[0], clock: clk, audit: out, users: signedUsers(t, r.apps[0], ub)}
	return r
}

func TestTwoReplicas(t *testing.T) {
	r := newReplicaSet(t)
	c := adminClient(t, r.env) // enrolls on the first replica

	// The session works on the other one, whose admin console reads the files
	// of both.
	r.pick.Store(1)
	if res := c.me(); res.status != 200 {
		t.Fatalf("%d %s", res.status, res.body)
	}
	res := c.do(http.MethodGet, "/api/admin/audit?user=root", "")
	m := res.json()
	if res.status != 200 || m["source"] != "file" || m["replica"] != "k9w-b" || m["replicas"] != float64(2) || m["files"] != float64(2) {
		t.Fatalf("%d %s", res.status, res.body)
	}
	if events, _ := m["events"].([]any); len(events) == 0 {
		t.Fatalf("the events of the first replica are missing: %s", res.body)
	}
	for _, name := range []string{"audit-k9w-a.jsonl", "audit-k9w-b.jsonl"} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(r.audit), name)); err != nil {
			t.Fatal(err)
		}
	}

	// A cluster added on one replica is served by the other.
	remote := newFakeKube(t)
	r.pick.Store(0)
	if res := c.post(clustersPath, addBody("east", remote.srv.URL, "")); res.status >= 300 {
		t.Fatalf("add: %d %s", res.status, res.body)
	}
	r.pick.Store(1)
	deadline := time.Now().Add(5 * time.Second)
	for {
		res := c.do(http.MethodGet, clustersPath, "")
		if strings.Contains(string(res.body), `"east"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the other replica never saw the cluster: %s", res.body)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Signing out on one replica ends the session on the other.
	old := c.cookie
	r.pick.Store(0)
	if res := c.post("/api/auth/logout", ""); res.status >= 300 {
		t.Fatalf("logout: %d %s", res.status, res.body)
	}
	r.pick.Store(1)
	r.clock.Advance(3 * time.Second)
	c.cookie = old
	if res := c.me(); res.status != http.StatusUnauthorized {
		t.Fatalf("the other replica still accepts the session: %d %s", res.status, res.body)
	}
}

func TestReplicaStartNeedsTheSharedStores(t *testing.T) {
	for name, break_ := range map[string]func(*Deps){
		store.LoginsSecretName:     func(d *Deps) { d.LoginsBackend = brokenBackend{} },
		store.ActivitySecretName:   func(d *Deps) { d.ActivityBackend = brokenBackend{} },
		store.StatsSecretName:      func(d *Deps) { d.StatsBackend = brokenBackend{} },
		store.ChallengesSecretName: func(d *Deps) { d.ChallengesBackend = brokenBackend{} },
		"clusters store":           func(d *Deps) { d.ClustersBackend = brokenBackend{} },
		"assistant store":          func(d *Deps) { d.AIBackend = brokenBackend{} },
	} {
		cfg, d := replicaConfig(t, "http://127.0.0.1:1", "127.0.0.1:1", "", 0)
		d.UsersBackend, d.KeysBackend, d.Audit = store.NewMemoryBackend(), store.NewMemoryBackend(), io.Discard
		d.LoginsBackend, d.ActivityBackend = store.NewMemoryBackend(), store.NewMemoryBackend()
		break_(&d)
		a, err := New(context.Background(), cfg, d)
		if err == nil {
			a.Close()
			t.Errorf("%s: started", name)
		} else if !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// One replica needs the central state too, but starts with a clusters
	// store it cannot read.
	cfg, d := replicaConfig(t, "http://127.0.0.1:1", "127.0.0.1:1", "", 0)
	cfg.Replicas = 1
	d.UsersBackend, d.KeysBackend, d.Audit = store.NewMemoryBackend(), store.NewMemoryBackend(), io.Discard
	d.StatsBackend = brokenBackend{}
	if a, err := New(context.Background(), cfg, d); err == nil {
		a.Close()
		t.Error("one replica started without its statistics Secret")
	}
	d.StatsBackend, d.ClustersBackend = nil, brokenBackend{}
	a, err := New(context.Background(), cfg, d)
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
}

func TestAuditFileOfOneReplica(t *testing.T) {
	file := filepath.Join(t.TempDir(), "log.jsonl")

	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	cfg, d := replicaConfig(t, "http://"+addr, addr, file, 0)
	cfg.Replicas = 1
	ub := store.NewMemoryBackend()
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	out := &syncBuffer{}
	d.UsersBackend, d.KeysBackend, d.Audit, d.Now = ub, store.NewMemoryBackend(), out, clk.Now
	a, err := New(context.Background(), cfg, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	srv.Config.Handler = a.Server.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	one := &env{t: t, srv: srv, origin: "http://" + addr, app: a, clock: clk, audit: out, users: signedUsers(t, a, ub)}
	c := adminClient(t, one)
	m := c.do(http.MethodGet, "/api/admin/audit", "").json()
	if m["source"] != "file" || m["files"] != float64(1) || m["replicas"] != nil || m["since"] != nil {
		t.Fatalf("%v", m)
	}
	// The file has the name given, and what stdout has.
	b, err := os.ReadFile(file)
	if err != nil || string(b) != out.String() {
		t.Fatalf("%v\nfile: %s\nstdout: %s", err, b, out.String())
	}
	// A directory that does not exist stops the start.
	cfg.AuditFile = "/nonexistent-k9w/audit.jsonl"
	if a, err := New(context.Background(), cfg, d); err == nil {
		a.Close()
		t.Fatal("started without the directory")
	}
}

func TestAuditWebhookGetsTheLog(t *testing.T) {
	var mu sync.Mutex
	var got strings.Builder
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		got.Write(b)
	}))
	defer hook.Close()
	e := newEnv(t, "--audit-webhook-url", hook.URL)
	c := adminClient(t, e)
	if res := c.me(); res.status != 200 {
		t.Fatalf("%d", res.status)
	}
	e.app.Close() // sends what waits
	mu.Lock()
	defer mu.Unlock()
	if got.Len() == 0 || got.String() != e.audit.String() {
		t.Fatalf("webhook:\n%s\nstdout:\n%s", got.String(), e.audit.String())
	}
}
