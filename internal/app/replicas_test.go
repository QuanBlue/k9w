package app

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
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

// replicaSet is two in-cluster apps on the same stores, behind one address:
// pick chooses the one that answers, like a load balancer, unless alternate
// sends every request to the other one than the last.
type replicaSet struct {
	*env
	apps      []*App
	pick      atomic.Int32
	alternate atomic.Bool
	requests  atomic.Int32
}

// replicaOptions change what newReplicaSet builds.
type replicaOptions struct {
	// host is the host name of the external URL; "" is the listen address.
	host string
	// cluster is the API server both replicas use; nil: a fake one each.
	cluster *rest.Config
	args    []string
	deps    func(*Deps)
}

// replicaConfig is the configuration and the dependencies of replica i of two.
func replicaConfig(t *testing.T, origin, addr string, i int, extra ...string) (*config.Config, Deps) {
	t.Helper()
	args := append([]string{"--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url", origin,
		"--listen", addr, "--session-idle-timeout=30m", "--cluster-allow-cidrs=127.0.0.0/8"}, extra...)
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode, cfg.UsersFile = config.ModeInCluster, ""
	cfg.Replicas, cfg.ReplicaName = 2, []string{"k9w-a", "k9w-b"}[i]
	fk := newFakeKube(t)
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, Deps{Factory: f, ClusterTest: fakeClusterTest, ClusterRateLimit: 1000, PasswordParams: cheap,
		RecheckInterval: 20 * time.Millisecond, ReplicaPoll: 20 * time.Millisecond, Version: "v0.0.0-test"}
}

func newReplicaSet(t *testing.T, options ...replicaOptions) *replicaSet {
	t.Helper()
	var o replicaOptions
	if len(options) > 0 {
		o = options[0]
	}
	r := &replicaSet{}
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	if o.host != "" {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatal(err)
		}
		origin = "http://" + net.JoinHostPort(o.host, port)
	}
	ub, kb := store.NewMemoryBackend(), store.NewMemoryBackend()
	lb, act, aib, cb := store.NewMemoryBackend(), store.NewMemoryBackend(), store.NewMemoryBackend(), store.NewMemoryBackend()
	sb, usage, pfb, chb := store.NewMemoryBackend(), store.NewMemoryBackend(), store.NewMemoryBackend(), store.NewMemoryBackend()
	convs := make([]store.Backend, store.ConvShards)
	for i := range convs {
		convs[i] = store.NewMemoryBackend()
	}
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	out := &syncBuffer{}
	var handlers []http.Handler
	for i := range 2 {
		cfg, d := replicaConfig(t, origin, addr, i, o.args...)
		d.UsersBackend, d.KeysBackend, d.LoginsBackend, d.ActivityBackend = ub, kb, lb, act
		d.AIBackend, d.ClustersBackend, d.Audit, d.Now = aib, cb, out, clk.Now
		d.StatsBackend, d.AIUsageBackend, d.ForwardsBackend, d.ChallengesBackend = sb, usage, pfb, chb
		d.ConvBackends = convs
		if o.cluster != nil {
			f, err := kube.NewImpersonatingFactory(o.cluster, "test", cfg.Groups, 0)
			if err != nil {
				t.Fatal(err)
			}
			d.Factory = f
		}
		if o.deps != nil {
			o.deps(&d)
		}
		a, err := New(context.Background(), cfg, d)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		r.apps = append(r.apps, a)
		handlers = append(handlers, a.Server.Handler())
	}
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		i := r.pick.Load()
		if r.alternate.Load() {
			i = r.requests.Add(1) % 2
		}
		handlers[i].ServeHTTP(w, req)
	})
	srv.Start()
	t.Cleanup(srv.Close)
	if o.host != "" {
		srv.URL = origin // the Host header the server answers to
	}
	r.env = &env{t: t, srv: srv, origin: origin, app: r.apps[0], clock: clk, audit: out, users: signedUsers(t, r.apps[0], ub)}
	return r
}

func TestTwoReplicas(t *testing.T) {
	r := newReplicaSet(t)
	c := adminClient(t, r.env) // enrolls on the first replica

	// The session works on the other one, whose admin console shows the events
	// of that replica and says so.
	r.pick.Store(1)
	if res := c.me(); res.status != 200 {
		t.Fatalf("%d %s", res.status, res.body)
	}
	res := c.do(http.MethodGet, "/api/admin/audit", "")
	m := res.json()
	if res.status != 200 || m["source"] != "memory" || m["cluster"] != true || m["since"] == nil ||
		m["replica"] != "k9w-b" || m["replicas"] != float64(2) || m["webhook"] != nil {
		t.Fatalf("%d %s", res.status, res.body)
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
		cfg, d := replicaConfig(t, "http://127.0.0.1:1", "127.0.0.1:1", 0)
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
	cfg, d := replicaConfig(t, "http://127.0.0.1:1", "127.0.0.1:1", 0)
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

// One replica whose clusters store cannot be read at the start does not fall
// back to the group allowlist for the primary cluster: it may hold a table that
// removed someone, so only administrators have access until it can be read.
func TestUnreadClustersStoreGivesAdministratorsOnly(t *testing.T) {
	cfg, d := replicaConfig(t, "http://127.0.0.1:1", "127.0.0.1:1", 0)
	cfg.Replicas = 1
	d.UsersBackend, d.KeysBackend, d.Audit = store.NewMemoryBackend(), store.NewMemoryBackend(), io.Discard
	d.ClustersBackend = brokenBackend{}
	a, err := New(context.Background(), cfg, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if !a.Clusters.Unread() {
		t.Error("an unread store is not reported")
	}
	if _, err := a.Clusters.Resolve(kube.Identity{Username: "al", Groups: []string{"k9w:viewer"}}); !errors.Is(err, clusters.ErrNoAccess) {
		t.Errorf("a viewer of the allowlist has access: %v", err)
	}
	if _, err := a.Clusters.Resolve(kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}); err != nil {
		t.Errorf("an administrator has no access: %v", err)
	}
}

func TestAuditFileOfOneReplica(t *testing.T) {
	file := filepath.Join(t.TempDir(), "log.jsonl")

	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	cfg, d := replicaConfig(t, "http://"+addr, addr, 0)
	cfg.Replicas, cfg.AuditFile = 1, file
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
	if m["source"] != "file" || m["cluster"] != true || m["replicas"] != nil || m["since"] != nil {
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
	// A secret in the path of the URL is not shown to the console.
	e := newEnv(t, "--audit-webhook-url", hook.URL+"/in/s3cret")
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
