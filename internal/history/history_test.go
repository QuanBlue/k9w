package history

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

var (
	deploys, _ = Tracked(kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"})
	secrets, _ = Tracked(kube.GVR{Version: "v1", Resource: "secrets"})
	cms, _     = Tracked(kube.GVR{Version: "v1", Resource: "configmaps"})
)

func object(t *testing.T, j string) kube.Object {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(j))
	d.UseNumber()
	var o kube.Object
	if err := d.Decode(&o); err != nil {
		t.Fatal(err)
	}
	return o
}

func deploy(t *testing.T, rv string, replicas int) kube.Object {
	return object(t, fmt.Sprintf(`{"metadata":{"name":"web","namespace":"default","uid":"u1","resourceVersion":%q,"generation":2,
		"creationTimestamp":"2026-01-01T00:00:00Z","annotations":{"deployment.kubernetes.io/revision":%q,"kubectl.kubernetes.io/last-applied-configuration":"{}"},
		"managedFields":[{"manager":"kubectl","time":"2026-01-01T00:00:00Z"},{"manager":"argocd","time":"2026-02-01T00:00:00Z"},{"manager":"kube-controller-manager","subresource":"status","time":"2026-03-01T00:00:00Z"}]},
		"spec":{"replicas":%d},"status":{"replicas":%d}}`, rv, rv, replicas, replicas))
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newRecorder(t *testing.T, o Options) (*Recorder, *clock) {
	t.Helper()
	c := &clock{t: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)}
	if o.Shards == nil {
		o.Shards = []store.Backend{store.NewMemoryBackend(), store.NewMemoryBackend()}
	}
	o.Now = c.now
	r := New(o)
	t.Cleanup(r.Close)
	return r, c
}

func versions(t *testing.T, r *Recorder, k Kind, name string) []*Version {
	t.Helper()
	r.Flush(context.Background())
	vs, err := r.Versions(context.Background(), k, "default", name)
	if err != nil {
		t.Fatal(err)
	}
	return vs
}

func TestNormalize(t *testing.T) {
	o := deploy(t, "5", 3)
	n := Normalize(deploys, o, nil)
	body, _, _ := Canonical(n)
	want := `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"default"},"spec":{"replicas":3}}`
	if body != want {
		t.Fatalf("%s", body)
	}
	if _, ok := o["status"]; !ok || o["metadata"].(map[string]any)["managedFields"] == nil {
		t.Fatal("the object itself was changed")
	}
	if got := Manager(o); got != "argocd" {
		t.Fatalf("manager %q", got)
	}
}

func TestSecretsAreHashedOnly(t *testing.T) {
	key := []byte("k")
	sec := func(pw, extra string) kube.Object {
		return object(t, `{"type":"Opaque","metadata":{"name":"db","namespace":"default","annotations":{"copy":"`+pw+`","kubectl.kubernetes.io/last-applied-configuration":"`+pw+`"}},
			"data":{"password":"`+pw+`"`+extra+`},"stringData":{"plain":"`+pw+`"},"other":"`+pw+`"}`)
	}
	a := Normalize(secrets, sec("aHVudGVyMg==", ""), key)
	b := Normalize(secrets, sec("bmV3", `,"user":"cm9vdA=="`), key)
	for _, o := range []kube.Object{a, b} {
		body, _, _ := Canonical(o)
		for _, v := range []string{"aHVudGVyMg==", "bmV3", "cm9vdA=="} {
			if strings.Contains(body, v) {
				t.Fatalf("a value is stored: %s", body)
			}
		}
	}
	got := Changes(a, b, true)
	want := []string{"data.password changed", "data.plain changed", "data.user added", "metadata.annotations.copy changed"}
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	c := Normalize(secrets, sec("aHVudGVyMg==", ""), []byte("another"))
	if c["data"].(map[string]any)["password"] == a["data"].(map[string]any)["password"] {
		t.Fatal("the hash is not keyed")
	}
}

func TestChanges(t *testing.T) {
	a := object(t, `{"spec":{"replicas":3,"paused":true,"containers":[{"name":"app","image":"nginx:1"},{"name":"gone"}],"args":["a"]}}`)
	b := object(t, `{"spec":{"replicas":5,"containers":[{"name":"app","image":"nginx:2"},{"name":"side"}],"args":["a","b"]},"metadata":{"labels":{"app.kubernetes.io/name":"x"}}}`)
	got := Changes(a, b, false)
	want := []string{"metadata added", "spec.args changed", "spec.containers[app].image nginx:1→nginx:2", "spec.containers[gone] removed", "spec.containers[side] added", "spec.paused removed", "and 1 more"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestOutsideChangesStatusAndWrites(t *testing.T) {
	r, c := newRecorder(t, Options{Key: make([]byte, 32)})
	r.Observe(deploys, deploy(t, "1", 3))
	status := deploy(t, "2", 3)
	status["status"] = map[string]any{"replicas": 9}
	r.Observe(deploys, status)
	if vs := versions(t, r, deploys, "web"); len(vs) != 0 {
		t.Fatalf("a status change was recorded: %v", vs)
	}
	c.add(time.Second)
	r.Observe(deploys, deploy(t, "3", 5))
	vs := versions(t, r, deploys, "web")
	if len(vs) != 2 || !vs[0].Baseline || vs[1].User != "" || vs[1].Manager != "argocd" {
		t.Fatalf("%+v", vs)
	}
	// The write through k9w that the watch saw first names its author.
	r.Written(deploys, deploy(t, "4", 5), "alice", "scale")
	vs = versions(t, r, deploys, "web")
	if len(vs) != 2 || vs[1].User != "alice" || vs[1].Via != "scale" || vs[1].Manager != "" {
		t.Fatalf("%+v", vs)
	}
	// And one seen by k9w first is not recorded again by the watch.
	c.add(time.Hour)
	r.Written(deploys, deploy(t, "6", 7), "bob", "apply")
	r.Observe(deploys, deploy(t, "6", 7))
	vs = versions(t, r, deploys, "web")
	if len(vs) != 3 || vs[2].User != "bob" {
		t.Fatalf("%+v", vs)
	}
	// A write that changes nothing, long after, takes no authorship.
	c.add(time.Hour)
	r.Written(deploys, deploy(t, "8", 7), "eve", "apply")
	if vs = versions(t, r, deploys, "web"); len(vs) != 3 || vs[2].User != "bob" {
		t.Fatalf("%+v", vs)
	}
}

func TestNoopWriteIsNotAVersion(t *testing.T) {
	r, _ := newRecorder(t, Options{})
	r.Observe(deploys, deploy(t, "1", 3))
	r.Written(deploys, deploy(t, "2", 3), "alice", "apply")
	if vs := versions(t, r, deploys, "web"); len(vs) != 0 {
		t.Fatalf("%+v", vs)
	}
}

// Two replicas see the same change; one of them made it.
func TestReplicasStoreAChangeOnce(t *testing.T) {
	shards := []store.Backend{store.NewMemoryBackend()}
	a, _ := newRecorder(t, Options{Shards: shards, Key: make([]byte, 32)})
	b, _ := newRecorder(t, Options{Shards: shards, Key: make([]byte, 32)})
	for _, r := range []*Recorder{a, b} {
		r.Observe(deploys, deploy(t, "1", 1))
	}
	a.Observe(deploys, deploy(t, "2", 2))
	a.Flush(context.Background())
	b.Observe(deploys, deploy(t, "2", 2))
	b.Written(deploys, deploy(t, "2", 2), "alice", "scale")
	vs := versions(t, b, deploys, "web")
	if len(vs) != 2 || vs[1].User != "alice" {
		t.Fatalf("%+v", vs)
	}
}

func TestMergeOrdersByResourceVersion(t *testing.T) {
	v := func(rv, hash, user string) entry {
		return entry{v: Version{T: 1, UID: "u", RV: rv, Hash: hash, User: user}}
	}
	vs, _ := merge(nil, v("10", "b", ""))
	vs, _ = merge(vs, v("9", "a", ""))
	vs, changed := merge(vs, v("10", "b", ""))
	if changed || len(vs) != 2 || vs[0].Hash != "a" || vs[1].Hash != "b" {
		t.Fatalf("%+v %v", vs, changed)
	}
}

func TestRetentionAndLimit(t *testing.T) {
	r, c := newRecorder(t, Options{MaxVersions: 3, Retention: 48 * time.Hour})
	for i := 1; i <= 6; i++ {
		c.add(time.Minute)
		r.Observe(deploys, deploy(t, strconv.Itoa(i), i))
	}
	vs := versions(t, r, deploys, "web")
	if len(vs) != 3 || !strings.Contains(vs[0].Body, `"replicas":4`) {
		t.Fatalf("%d %s", len(vs), vs[0].Body)
	}
	c.add(49 * time.Hour)
	if vs = versions(t, r, deploys, "web"); len(vs) != 0 {
		t.Fatalf("kept past the retention: %+v", vs)
	}
}

func TestDocumentStaysWithinItsStore(t *testing.T) {
	b := store.NewMemoryBackend()
	r, c := newRecorder(t, Options{Shards: []store.Backend{b}, Key: make([]byte, 32), MaxVersions: 500})
	// Random text does not compress.
	for i := range 30 {
		c.add(time.Second)
		noise := make([]string, 4000)
		for j := range noise {
			noise[j] = newID()
		}
		r.Observe(cms, object(t, fmt.Sprintf(`{"metadata":{"name":"big","namespace":"default","resourceVersion":"%d"},"data":{"x":%q}}`, i+1, strings.Join(noise, ""))))
		r.Flush(context.Background())
	}
	snap, _ := b.Load(context.Background())
	if n := len(snap.Data[dataKey]); n == 0 || n > maxStored+64 {
		t.Fatalf("stored %d bytes", n)
	}
	vs := versions(t, r, cms, "big")
	if len(vs) == 0 || len(vs) >= 30 || vs[len(vs)-1].RV != "30" {
		t.Fatalf("%d versions", len(vs))
	}
	if _, err := (&docStore{}).decode(0, snap.Data[dataKey]); err == nil {
		t.Fatal("not sealed: decoded without key")
	}
	if strings.Contains(string(snap.Data[dataKey]), cms.key("default", "big")) {
		t.Fatal("not sealed")
	}
}

func TestOwnAndNoiseAreNotRecorded(t *testing.T) {
	r, _ := newRecorder(t, Options{Own: func(_ kube.GVR, ns, _ string) bool { return ns == "k9w" }})
	if err := r.SetSecrets(context.Background(), true, "root"); err != nil {
		t.Fatal(err)
	}
	for i, o := range []string{
		`{"type":"Opaque","metadata":{"name":"k9w-users","namespace":"k9w"},"data":{"a":"%d"}}`,
		`{"type":"Opaque","metadata":{"name":"k9w-history-0","namespace":"default"},"data":{"a":"%d"}}`,
		`{"type":"Opaque","metadata":{"name":"k9w-events-0","namespace":"default"},"data":{"a":"%d"}}`,
		`{"type":"Opaque","metadata":{"name":"k9w-user-stats","namespace":"default"},"data":{"a":"%d"}}`,
		`{"type":"helm.sh/release.v1","metadata":{"name":"sh.helm.release.v1.x.v1","namespace":"default"},"data":{"a":"%d"}}`,
	} {
		for n := range 2 {
			r.Observe(secrets, object(t, fmt.Sprintf(o, i*10+n)))
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.cache) != 0 || len(r.queue) != 0 {
		t.Fatalf("recorded: %v", r.cache)
	}
}

// The watches: a change while k9w watches, a kind it may not list, and a
// change made while it was down.
func TestWatch(t *testing.T) {
	var mu sync.Mutex
	value, events := "one", make(chan string, 1)
	cm := func(rv, v string) string {
		return fmt.Sprintf(`{"metadata":{"name":"c","namespace":"default","uid":"u","resourceVersion":%q},"data":{"v":%q}}`, rv, v)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/secrets"):
			w.WriteHeader(403)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden"}`)
		case r.URL.Path != "/api/v1/configmaps":
			w.WriteHeader(404)
			io.WriteString(w, `{"kind":"Status","code":404,"reason":"NotFound"}`)
		case r.URL.Query().Get("watch") == "":
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(w, `{"kind":"ConfigMapList","metadata":{"resourceVersion":"1"},"items":[%s]}`, cm("1", value))
		default:
			w.(http.Flusher).Flush()
			for {
				select {
				case v := <-events:
					fmt.Fprintf(w, `{"type":"MODIFIED","object":%s}`+"\n", cm("2", v))
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
			}
		}
	}))
	defer srv.Close()
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	shards := []store.Backend{store.NewMemoryBackend()}
	key := make([]byte, 32)
	wait := func(ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("timed out")
			}
		}
	}
	run := func() *Recorder {
		r := New(Options{Shards: shards, Key: key, Client: f.OwnClient})
		if err := r.SetSecrets(context.Background(), true, "root"); err != nil {
			t.Fatal(err)
		}
		r.Start(context.Background())
		wait(func() bool { return r.Status(cms.GVR) == WatchOK && r.Status(secrets.GVR) == WatchForbidden })
		return r
	}
	r := run()
	events <- "two"
	wait(func() bool { return len(versions(t, r, cms, "c")) == 2 })
	r.Close()
	mu.Lock()
	value = "three"
	mu.Unlock()
	r = run()
	defer r.Close()
	wait(func() bool { return len(versions(t, r, cms, "c")) == 3 })
}
