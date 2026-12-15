package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/flowcontrol"
)

// fakeAPI serves one Secret with resourceVersion semantics.
type fakeAPI struct {
	mu       sync.Mutex
	exists   bool
	rv       int
	data     map[string][]byte
	labels   map[string]string
	status   int // forced status for every request, 0 = normal
	puts     int
	lastPut  map[string]any
	authSeen []string
	impSeen  []string
	paths    []string
	managers []string // the fieldManager of each PUT
}

const fakeToken = "fake-test-token"

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authSeen = append(f.authSeen, r.Header.Get("Authorization"))
	f.impSeen = append(f.impSeen, r.Header.Get("Impersonate-User"))
	f.paths = append(f.paths, r.URL.Path)
	if f.status != 0 {
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, `{"kind":"Status","reason":"Forbidden","message":"secrets \"k9w-users\" is forbidden"}`)
		return
	}
	if !f.exists {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"kind":"Status","reason":"NotFound"}`)
		return
	}
	switch r.Method {
	case http.MethodGet:
		f.write(w)
	case http.MethodPut:
		f.managers = append(f.managers, r.URL.Query().Get("fieldManager"))
		var obj struct {
			Metadata struct {
				ResourceVersion string            `json:"resourceVersion"`
				Labels          map[string]string `json:"labels"`
			} `json:"metadata"`
			Data map[string][]byte `json:"data"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &f.lastPut)
		if err := json.Unmarshal(body, &obj); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if obj.Metadata.ResourceVersion != strconv.Itoa(f.rv) {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"kind":"Status","reason":"Conflict"}`)
			return
		}
		f.puts++
		f.rv++
		f.data = obj.Data
		f.labels = obj.Metadata.Labels
		f.write(w)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeAPI) write(w http.ResponseWriter) {
	obj := map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": "Opaque",
		"metadata": map[string]any{
			"name": "k9w-users", "namespace": "k9w", "resourceVersion": strconv.Itoa(f.rv),
			"labels":        f.labels,
			"annotations":   map[string]string{"helm.sh/resource-policy": "keep"},
			"managedFields": []any{map[string]any{"manager": "helm"}},
		},
	}
	if len(f.data) > 0 {
		obj["data"] = f.data
	}
	_ = json.NewEncoder(w).Encode(obj)
}

func newFake(t *testing.T, prefix string) (*fakeAPI, *SecretBackend) {
	t.Helper()
	f := &fakeAPI{exists: true, rv: 100, labels: map[string]string{"app.kubernetes.io/name": "k9w"}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg := &rest.Config{
		Host:        srv.URL + prefix,
		BearerToken: fakeToken,
		Impersonate: rest.ImpersonationConfig{UserName: "k9w:should-not-be-sent"},
	}
	b, err := NewSecretBackend(cfg, "k9w", "k9w-users")
	if err != nil {
		t.Fatal(err)
	}
	return f, b
}

func TestKeysReadsBypassRESTRateLimiter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"metadata":{"name":"k9w-keys","namespace":"k9w","resourceVersion":"1"}}`)
	}))
	defer srv.Close()
	cfg := &rest.Config{Host: srv.URL, RateLimiter: flowcontrol.NewFakeNeverRateLimiter()}
	b, err := NewSecretBackend(cfg, "k9w", KeysSecretName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestSecretBackendCRUDAndConflict(t *testing.T) {
	ctx := context.Background()
	f, b := newFake(t, "")
	s := NewUserStore(b)

	if err := s.Create(ctx, newUser("alice")); err != nil {
		t.Fatal(err)
	}
	u, err := s.Get(ctx, "alice")
	if err != nil || u.Username != "alice" {
		t.Fatalf("Get = %+v, %v", u, err)
	}

	// Another writer changes the Secret between our GET and PUT.
	stale, _ := b.Load(ctx)
	f.mu.Lock()
	f.rv++
	f.mu.Unlock()
	if err := b.Save(ctx, stale, map[string][]byte{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale PUT: %v", err)
	}
	// Update re-reads and succeeds.
	if _, err := s.Update(ctx, "alice", func(u *User) error { u.SessionEpoch = 3; return nil }); err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.puts != 2 {
		t.Fatalf("puts = %d", f.puts)
	}
	for i, a := range f.authSeen {
		if a != "Bearer "+fakeToken {
			t.Fatalf("request %d: Authorization %q", i, a)
		}
		if f.impSeen[i] != "" {
			t.Fatalf("request %d impersonated %q", i, f.impSeen[i])
		}
		if f.paths[i] != "/api/v1/namespaces/k9w/secrets/k9w-users" {
			t.Fatalf("path %q", f.paths[i])
		}
	}
	// Metadata survives the PUT, except managedFields.
	meta := f.lastPut["metadata"].(map[string]any)
	if meta["annotations"].(map[string]any)["helm.sh/resource-policy"] != "keep" {
		t.Fatal("annotations dropped")
	}
	if f.labels["app.kubernetes.io/name"] != "k9w" {
		t.Fatal("labels dropped")
	}
	if _, ok := meta["managedFields"]; ok {
		t.Fatal("managedFields sent")
	}
	if f.lastPut["type"] != "Opaque" || f.lastPut["kind"] != "Secret" {
		t.Fatalf("put = %v", f.lastPut)
	}
}

func TestSecretBackendPathPrefix(t *testing.T) {
	ctx := context.Background()
	f, b := newFake(t, "/k8s/clusters/c1")
	if _, err := b.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if f.paths[0] != "/k8s/clusters/c1/api/v1/namespaces/k9w/secrets/k9w-users" {
		t.Fatalf("path %q", f.paths[0])
	}
}

func TestSecretBackendErrors(t *testing.T) {
	ctx := context.Background()

	f, b := newFake(t, "")
	f.exists = false
	_, err := b.Load(ctx)
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "Helm chart") {
		t.Fatalf("missing secret: %v", err)
	}

	f, b = newFake(t, "")
	snap, _ := b.Load(ctx)
	f.status = http.StatusForbidden
	if _, err := b.Load(ctx); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("forbidden GET: %v", err)
	}
	if err := b.Save(ctx, snap, nil); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("forbidden PUT: %v", err)
	}
	if err := b.Save(ctx, Snapshot{Version: "1"}, nil); err == nil {
		t.Fatal("save without loaded snapshot")
	}

	// Malformed responses.
	for name, body := range map[string]string{
		"not json":    "{",
		"wrong name":  `{"metadata":{"name":"other","namespace":"k9w","resourceVersion":"1"}}`,
		"no rv":       `{"metadata":{"name":"k9w-users","namespace":"k9w"}}`,
		"bad meta":    `{"metadata":"x"}`,
		"bad base64":  `{"metadata":{"name":"k9w-users","namespace":"k9w","resourceVersion":"1"},"data":{"a":"!!"}}`,
		"wrong space": `{"metadata":{"name":"k9w-users","namespace":"other","resourceVersion":"1"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, body)
			}))
			defer srv.Close()
			b, err := NewSecretBackend(&rest.Config{Host: srv.URL}, "k9w", "k9w-users")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.Load(ctx); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("got %v", err)
			}
		})
	}

	// Unreachable server.
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	b, _ = NewSecretBackend(&rest.Config{Host: url}, "k9w", "k9w-users")
	if _, err := b.Load(ctx); err == nil {
		t.Fatal("no error from closed server")
	}
}

// The ServiceAccount token never follows a redirect to another address.
func TestSecretBackendRefusesRedirects(t *testing.T) {
	var reached atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reached.Store(true) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	b, err := NewSecretBackend(&rest.Config{Host: srv.URL, BearerToken: "sa-token"}, "k9w", "k9w-users")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Load(context.Background()); err == nil {
		t.Fatal("a redirect was taken for an answer")
	}
	if reached.Load() {
		t.Fatal("the redirect was followed")
	}
	if http.DefaultClient.CheckRedirect != nil {
		t.Fatal("the shared default client was changed")
	}
}

func TestNewSecretBackendValidation(t *testing.T) {
	ok := &rest.Config{Host: "https://192.0.2.1:6443"}
	tests := []struct {
		name    string
		cfg     *rest.Config
		ns, sec string
	}{
		{"nil config", nil, "k9w", "k9w-users"},
		{"no host", &rest.Config{}, "k9w", "k9w-users"},
		{"bad namespace", ok, "K9W", "k9w-users"},
		{"namespace traversal", ok, "../kube-system", "k9w-users"},
		{"bad name", ok, "k9w", "k9w/users"},
		{"empty name", ok, "k9w", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewSecretBackend(tt.cfg, tt.ns, tt.sec); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	b, err := NewSecretBackend(&rest.Config{Host: "192.0.2.1:6443"}, "k9w", "k9w-keys")
	if err != nil || b.url != "https://192.0.2.1:6443/api/v1/namespaces/k9w/secrets/k9w-keys" {
		t.Fatalf("url %q, %v", b.url, err)
	}
}

func TestSecretKeysFirstStart(t *testing.T) {
	ctx := context.Background()
	f, b := newFake(t, "")
	k1, err := LoadOrCreateKeys(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := LoadOrCreateKeys(ctx, b)
	if err != nil || string(k1.TOTP) != string(k2.TOTP) {
		t.Fatal("keys changed on second start")
	}
	if f.puts != 1 {
		t.Fatalf("puts = %d, want 1", f.puts)
	}
}

func TestInClusterOutsideCluster(t *testing.T) {
	if _, _, err := InClusterBackends(""); err == nil {
		t.Skip("running inside a cluster")
	}
	if _, err := InClusterNamespace(); err == nil {
		t.Skip("running inside a cluster")
	}
}

// The chart's admission policy refuses to empty a state Secret, except for the
// writes named "k9w": a restore from outside the cluster empties parts.
func TestSecretBackendNamesItsWrites(t *testing.T) {
	f := &fakeAPI{exists: true, rv: 1, data: map[string][]byte{"a": []byte("1")}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	b, err := NewSecretBackend(&rest.Config{Host: srv.URL, BearerToken: fakeToken}, "k9w", UsersSecretName)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Save(ctx, snap, map[string][]byte{}); err != nil {
		t.Fatal(err)
	}
	if len(f.managers) != 1 || f.managers[0] != "k9w" {
		t.Fatalf("fieldManager of the writes: %q, want [k9w]", f.managers)
	}
}

// HTTP 403 maps to ErrForbidden (so in-cluster startup can tell an older Role
// without k9w-settings from a transport failure), while 404 and 500 do not.
func TestSecretBackendForbiddenError(t *testing.T) {
	ctx := context.Background()

	f, b := newFake(t, "")
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	f.status = http.StatusForbidden
	f.mu.Unlock()
	if _, err := b.Load(ctx); !errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) {
		t.Fatalf("GET 403 = %v, want ErrForbidden", err)
	}
	if err := b.Save(ctx, snap, map[string][]byte{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("PUT 403 = %v, want ErrForbidden", err)
	}

	f.mu.Lock()
	f.status = http.StatusInternalServerError
	f.mu.Unlock()
	if _, err := b.Load(ctx); err == nil || errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) {
		t.Fatalf("GET 500 = %v, want non-forbidden non-notfound error", err)
	}

	f.mu.Lock()
	f.status = 0
	f.exists = false
	f.mu.Unlock()
	if _, err := b.Load(ctx); !errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
		t.Fatalf("GET 404 = %v, want ErrNotFound and not ErrForbidden", err)
	}
}

type deadlineTransport struct {
	deadline time.Time
}

func (tr *deadlineTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	tr.deadline, _ = r.Context().Deadline()
	return nil, errors.New("stop after inspecting the deadline")
}

func TestKeysReadDeadlineReplacesOnlyKeysGETTimeout(t *testing.T) {
	tr := &deadlineTransport{}
	b, err := NewSecretBackend(&rest.Config{Host: "https://example.test", Transport: tr}, "test", KeysSecretName)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := WithKeysReadTimeout(context.Background(), 90*time.Second)
	defer cancel()
	want, _ := ctx.Deadline()
	_, _ = b.Load(ctx)
	if !tr.deadline.Equal(want) {
		t.Fatalf("keys GET deadline = %v, want %v", tr.deadline, want)
	}
	for _, tc := range []struct {
		name, method string
		ctx          context.Context
	}{
		{KeysSecretName, http.MethodPut, ctx},
		{UsersSecretName, http.MethodGet, ctx},
		{KeysSecretName, http.MethodGet, context.Background()},
	} {
		b.name = tc.name
		start := time.Now()
		_, _, _ = b.do(tc.ctx, tc.method, nil)
		if tr.deadline.Before(start.Add(secretRequestTimeout)) || tr.deadline.After(time.Now().Add(secretRequestTimeout)) {
			t.Errorf("%s %s deadline = %v, want general timeout", tc.method, tc.name, tr.deadline)
		}
	}
}
