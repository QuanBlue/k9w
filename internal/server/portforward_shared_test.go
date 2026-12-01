package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/portforward"
	"github.com/QuanBlue/k9w/internal/store"
)

// sharingAuth is pfAuth for replicas: a session travels as its id, and sealing
// only binds the data to the aad (the real one encrypts, see internal/auth).
type sharingAuth struct{ *pfAuth }

func (a sharingAuth) ShareSession(*http.Request) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return []byte(a.session), nil
}

func (a sharingAuth) ResumeSession(data []byte) (string, func(context.Context) error, error) {
	id := string(data)
	return id, func(context.Context) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.ended[id]
	}, nil
}

func (a sharingAuth) Seal(aad, data []byte) ([]byte, error) {
	h := sha256.Sum256(aad)
	return append(h[:], data...), nil
}

func (a sharingAuth) Open(aad, sealed []byte) ([]byte, error) {
	h := sha256.Sum256(aad)
	data, ok := bytes.CutPrefix(sealed, h[:])
	if !ok {
		return nil, errors.New("not sealed for this")
	}
	return data, nil
}

// pfReplicas are two servers that share their port forwards, in front of one
// cluster.
func pfReplicas(t *testing.T) (a, b *pfEnv, backend *store.MemoryBackend) {
	t.Helper()
	cluster := newPFCluster(t)
	auth := &pfAuth{writeAuth: writeAuth{stepUp: true}, session: "s1", ended: map[string]error{}}
	backend = store.NewMemoryBackend()
	replica := func() *pfEnv {
		e := newEnvWith(t, cluster.srv.URL, false, sharingAuth{auth}, func(o *Options) {
			o.PortForwards = portforward.NewRecords(backend, nil)
		}, "--feature-port-forward")
		web := httptest.NewServer(e.s.Handler())
		t.Cleanup(web.Close)
		t.Cleanup(e.s.Close)
		return &pfEnv{writeEnv: e, cluster: cluster, auth: auth, web: web}
	}
	return replica(), replica(), backend
}

// waitStatus waits for e to answer path with status: it learns what another
// replica did within a few seconds.
func (e *pfEnv) waitStatus(t *testing.T, path string, status int) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		res, body := e.get(t, appHost, path)
		if res.StatusCode == status {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d %q, want %d", res.StatusCode, body, status)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestPortForwardAcrossReplicas(t *testing.T) {
	a, b, backend := pfReplicas(t)
	f := a.start(t, webPod)
	token := strings.Trim(strings.TrimPrefix(f.path, "/_pf/"), "/")
	snap, err := backend.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range snap.Data {
		if bytes.Contains(v, []byte(token)) {
			t.Fatalf("the token is in the key %q of the Secret", k)
		}
	}

	// Either replica serves it, through its own stream as the user.
	for range 2 {
		for _, e := range []*pfEnv{b, a} {
			res, body := e.get(t, appHost, f.path)
			if res.StatusCode != 200 || body != "<h1>hello from the pod</h1>" || res.Header.Get("Content-Security-Policy") != sandboxCSP {
				t.Fatalf("%d %q", res.StatusCode, body)
			}
		}
	}
	if n := a.cluster.streams(); n < 2 {
		t.Fatalf("%d port-forward streams for two replicas", n)
	}
	if !slices.ContainsFunc(a.cluster.apiCalls(), func(s string) bool {
		return strings.HasSuffix(s, "/portforward as k9w:alice")
	}) {
		t.Fatalf("calls %q", a.cluster.apiCalls())
	}

	// Both list it, and either stops it for both.
	if l := b.do("GET", "/api/portforward", "", false); l.Code != 200 || !strings.Contains(l.Body.String(), f.ID) || strings.Contains(l.Body.String(), token) {
		t.Fatalf("%d %s", l.Code, l.Body)
	}
	if w := b.do("DELETE", "/api/portforward/"+f.ID, "", true); w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := lastAudit(t, b.rec); !strings.Contains(got, "op=stop id="+f.ID+" end=stopped") {
		t.Fatalf("audit %q", got)
	}
	b.waitStatus(t, f.path, 404)
	a.waitStatus(t, f.path, 404)
	for _, line := range pfAudit(a.rec) {
		if strings.Contains(line, "op=stop id="+f.ID) {
			t.Fatalf("reported twice: %q", line)
		}
	}
}

// A replica that adopts a forward makes the checks of the one that created it.
func TestPortForwardAdoptionChecks(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(a *pfEnv)
		reason string
	}{
		"session ended":     {func(a *pfEnv) { a.auth.end("s1", &AuthError{Status: 401, Code: "unauthenticated"}) }, "session-ended"},
		"no longer allowed": {func(a *pfEnv) { a.cluster.set(func() { a.cluster.denyReview = true }) }, "access-revoked"},
		"pod replaced":      {func(a *pfEnv) { a.cluster.set(func() { a.cluster.uid = "uid-2" }) }, "pod-gone"},
		"stream refused":    {func(a *pfEnv) { a.cluster.set(func() { a.cluster.denyStream = true }) }, "access-revoked"},
	} {
		t.Run(name, func(t *testing.T) {
			a, b, _ := pfReplicas(t)
			f := a.start(t, webPod)
			tt.change(a)
			res, _ := b.get(t, appHost, f.path)
			if res.StatusCode != 404 {
				t.Fatalf("%d", res.StatusCode)
			}
			if got := lastAudit(t, b.rec); !strings.Contains(got, "op=stop id="+f.ID+" end="+tt.reason) {
				t.Fatalf("audit %q", got)
			}
			a.waitStatus(t, f.path, 404)
		})
	}
}

func TestPortForwardSharedLogoutAndLimit(t *testing.T) {
	a, b, _ := pfReplicas(t)
	var all []created
	for i := range portforward.DefaultMaxPerUser {
		all = append(all, []*pfEnv{a, b}[i%2].start(t, webPod))
	}
	// The limit counts the forwards of both.
	if w := a.do("POST", "/api/portforward", webPod, true); w.Code != 429 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// A logout on one replica ends what was made on either.
	h := b.s.dropOnLogout(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/auth/logout-all", nil))
	for _, f := range all {
		a.waitStatus(t, f.path, 404)
		b.waitStatus(t, f.path, 404)
	}
	if w := a.do("GET", "/api/portforward", "", false); !strings.Contains(w.Body.String(), `"forwards":[]`) {
		t.Fatalf("%s", w.Body)
	}
}
