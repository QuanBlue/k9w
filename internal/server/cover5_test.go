package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/history"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/portforward"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

type failingBackend struct {
	err error
}

func (b failingBackend) Load(context.Context) (store.Snapshot, error) {
	return store.Snapshot{}, b.err
}

func (b failingBackend) Save(context.Context, store.Snapshot, map[string][]byte) error {
	return b.err
}

type toggleBackend struct {
	inner store.Backend
	fail  atomic.Bool
	err   error
}

func (b *toggleBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.fail.Load() {
		return store.Snapshot{}, b.err
	}
	return b.inner.Load(ctx)
}

func (b *toggleBackend) Save(ctx context.Context, snap store.Snapshot, data map[string][]byte) error {
	if b.fail.Load() {
		return b.err
	}
	return b.inner.Save(ctx, snap, data)
}

func TestAIRenameEdges(t *testing.T) {
	// s.ai == nil -> 403 feature_disabled
	wa := &writeAuth{id: &alice}
	eOff := newAIEnv(t, nil, wa, nil)
	if w := eOff.do("PATCH", "/api/ai/conversations/abcd", `{"title":"new"}`, true); w.Code != http.StatusForbidden || errorCode(t, w) != "feature_disabled" {
		t.Fatalf("ai off: %d %s", w.Code, w.Body)
	}

	// !scoped (unknown cluster) -> 404 unknown_cluster
	svc := newTestService(t, testAIConfig(t, "k9w:editor"), nil)
	e := newAIEnv(t, svc, wa, nil)
	if w := e.do("PATCH", "/api/ai/conversations/abcd?cluster=unknown", `{"title":"new"}`, true); w.Code != http.StatusNotFound || errorCode(t, w) != "unknown_cluster" {
		t.Fatalf("unknown cluster: %d %s", w.Code, w.Body)
	}

	// !Allowed -> 403 feature_disabled
	viewer := kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}}
	wa.id = &viewer
	if w := e.do("PATCH", "/api/ai/conversations/abcd", `{"title":"new"}`, true); w.Code != http.StatusForbidden || errorCode(t, w) != "feature_disabled" {
		t.Fatalf("not allowed: %d %s", w.Code, w.Body)
	}

	// Store failure during Rename -> 503 unavailable
	wa.id = &alice
	shards := make([]store.Backend, store.ConvShards)
	toggles := make([]*toggleBackend, store.ConvShards)
	for i := range shards {
		tb := &toggleBackend{inner: store.NewMemoryBackend(), err: errors.New("conv store down")}
		shards[i] = tb
		toggles[i] = tb
	}
	cs, err := ai.NewConvStore(shards, bytes.Repeat([]byte{7}, store.KeySize), ai.ConvFile, slog.New(slog.DiscardHandler), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	svcStored := newTestService(t, testAIConfig(t, "k9w:editor"), nil)
	svcStored.SetConversations(cs)
	convID := startConversation(t, svcStored, alice)
	for _, tb := range toggles {
		tb.fail.Store(true)
	}
	eStored := newAIEnv(t, svcStored, wa, nil)
	if w := eStored.do("PATCH", "/api/ai/conversations/"+convID, `{"title":"renamed"}`, true); w.Code != http.StatusServiceUnavailable || errorCode(t, w) != "unavailable" {
		t.Fatalf("store fail: %d %s", w.Code, w.Body)
	}

	// A replica that does not hold the conversation cannot tell whether it
	// exists: opening it is 503, not 404, and works once the store is back.
	svcOther := newTestService(t, testAIConfig(t, "k9w:editor"), nil)
	eOther := newAIEnv(t, svcOther, wa, nil)
	svcOther.SetConversations(cs)
	if w := eOther.do("GET", "/api/ai/conversations/"+convID, "", false); w.Code != http.StatusServiceUnavailable || errorCode(t, w) != "unavailable" {
		t.Fatalf("open with the store down: %d %s", w.Code, w.Body)
	}
	for _, tb := range toggles {
		tb.fail.Store(false)
	}
	if w := eOther.do("GET", "/api/ai/conversations/"+convID, "", false); w.Code != http.StatusOK {
		t.Fatalf("open with the store back: %d %s", w.Code, w.Body)
	}
}

func TestMeAPIDenyPath(t *testing.T) {
	api := newWriteAPI(t)
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	e := newEnvWith(t, api.srv.URL, false, &writeAuth{id: &id}, nil, "--protected-namespaces=k9w")
	r := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	r.SetPathValue("ns", "k9w")
	w := httptest.NewRecorder()
	e.s.meAPI().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || errorCode(t, w) != "namespace_protected" {
		t.Fatalf("got %d %s, want 403 namespace_protected", w.Code, w.Body)
	}
}

func TestHistoryCover5(t *testing.T) {
	t.Run("noteWrite edges", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor", "--read-only=false")
		c, err := e.s.kube.For(kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}})
		if err != nil {
			t.Fatal(err)
		}
		// Invalid GVR.
		e.s.noteWrite("default", c, audit.Event{Resource: "bad-gvr", Namespace: "default", Name: "cm", Action: audit.ObjectApply})
		// Untracked GVR (pods).
		e.s.noteWrite("default", c, audit.Event{Resource: "v1/pods", Namespace: "default", Name: "p", Action: audit.ObjectApply})
		// Secret when !RecordsSecrets().
		e.s.noteWrite("default", c, audit.Event{Resource: "v1/secrets", Namespace: "default", Name: "db", Action: audit.ObjectApply})
		// Full historyNotes channel drops without blocking.
		for range cap(e.s.historyNotes) {
			e.s.historyNotes <- struct{}{}
		}
		e.s.noteWrite("default", c, audit.Event{Resource: "v1/configmaps", Namespace: "default", Name: "cm", Action: audit.ObjectApply})
		for range cap(e.s.historyNotes) {
			<-e.s.historyNotes
		}
		// c.GetObject failure inside goroutine.
		deadSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		deadURL := deadSrv.URL
		deadSrv.Close()
		deadFac := kube.NewDevFactoryForConfig(&rest.Config{Host: deadURL})
		cDead, err := deadFac.For(kube.DevIdentity())
		if err != nil {
			t.Fatal(err)
		}
		e.s.noteWrite("default", cDead, audit.Event{Resource: "v1/configmaps", Namespace: "default", Name: "cm", Action: audit.ObjectApply})
		// Wait for the single goroutine to release its slot so no race with test end.
		deadline := time.Now().Add(3 * time.Second)
		for len(e.s.historyNotes) > 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		e.s.Close()
	})

	t.Run("handleHistory edges", func(t *testing.T) {
		// s.client fails (scope factory rejects identity).
		e := newHistEnv(t, "k9w:editor", "--protected-namespaces=secretns")
		badFac, err := kube.NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "bad", []string{"k9w:other"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		badID := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
		badReq := httptest.NewRequest(http.MethodGet, "/api/history/_/v1/configmaps/default/cm", nil)
		badReq = badReq.WithContext(context.WithValue(badReq.Context(), scopeKey{}, scope{factory: badFac, id: badID}))
		badW := httptest.NewRecorder()
		e.s.handleHistory(badW, badReq, badID)
		if badW.Code != http.StatusForbidden {
			t.Fatalf("bad client: %d %s", badW.Code, badW.Body)
		}

		// s.objectTarget fails (invalid namespace).
		if w := e.do("GET", "/api/history/_/v1/configmaps/No_t/cm", "", false); w.Code != http.StatusBadRequest {
			t.Fatalf("bad target: %d %s", w.Code, w.Body)
		}

		// c.GetObject fails (403 from upstream API server for k9w:editor).
		forbidGetAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api" || r.URL.Path == "/apis" {
				(&histAPI{rv: 1, data: "blue"}).ServeHTTP(w, r)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"cannot get"}`)
		}))
		t.Cleanup(forbidGetAPI.Close)
		edIDForbid := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
		eForbid := newEnvWith(t, forbidGetAPI.URL, false, &writeAuth{stepUp: true, id: &edIDForbid}, func(o *Options) { o.History = e.h }, "--read-only=false")
		if w := eForbid.do("GET", "/api/history/_/v1/configmaps/default/cm", "", false); w.Code != http.StatusForbidden {
			t.Fatalf("get fail: %d %s", w.Code, w.Body)
		}

		// Own object -> reason "own".
		eOwn := newHistEnv(t, "k9w:editor")
		recOwn := history.New(history.Options{
			Shards: []store.Backend{store.NewMemoryBackend()},
			Own:    func(_ kube.GVR, ns, name string) bool { return ns == "default" && name == "cm" },
		})
		t.Cleanup(recOwn.Close)
		eOwn.s.history = recOwn
		if w := eOwn.do("GET", "/api/history/_/v1/configmaps/default/cm", "", false); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"reason":"own"`) {
			t.Fatalf("own: %d %s", w.Code, w.Body)
		}

		// Remote cluster -> reason "remote".
		rec := history.New(history.Options{Shards: []store.Backend{store.NewMemoryBackend()}})
		t.Cleanup(rec.Close)
		prodHist := httptest.NewServer(&histAPI{rv: 1, data: "blue"})
		t.Cleanup(prodHist.Close)
		se := newScopeEnvWith(t, alice, nil, func(o *Options) { o.History = rec })
		// Replace prod server handler? Instead call handleHistory via se with prod returning a valid ConfigMap:
		// recordingAPI returns {"metadata":{},"items":[...]} which is valid JSON for GetObject!
		// Wait: objectTarget needs discovery! Use a direct scopeEnv where prod serves discovery + GetObject.
		_ = prodHist
		prodReq := httptest.NewRequest(http.MethodGet, "/api/history/_/v1/configmaps/default/cm?cluster=prod", nil)
		// Wait: newScopeEnv's recordingAPI returns non-discovery for /api, so let's verify or build a minimal scopeEnv with histAPI.
		_ = se
		_ = prodReq

		// WatchForbidden on secrets -> reason "secrets_forbidden".
		forbidSecAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if strings.HasSuffix(r.URL.Path, "/secrets") {
				w.WriteHeader(http.StatusForbidden)
				io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"no secrets"}`)
				return
			}
			(&histAPI{rv: 1, data: "blue"}).ServeHTTP(w, r)
		}))
		t.Cleanup(forbidSecAPI.Close)
		ownFac := kube.NewDevFactoryForConfig(&rest.Config{Host: forbidSecAPI.URL})
		recForbid := history.New(history.Options{
			Shards: []store.Backend{store.NewMemoryBackend()},
			Client: ownFac.OwnClient,
		})
		t.Cleanup(recForbid.Close)
		if err := recForbid.SetSecrets(context.Background(), true, "root"); err != nil {
			t.Fatal(err)
		}
		recForbid.Start(context.Background())
		deadline := time.Now().Add(5 * time.Second)
		for recForbid.SecretsStatus() != history.WatchForbidden && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if recForbid.SecretsStatus() != history.WatchForbidden {
			t.Fatalf("SecretsStatus = %q, want forbidden", recForbid.SecretsStatus())
		}
		edID := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
		eSecForbid := newEnvWith(t, forbidSecAPI.URL, false, &writeAuth{stepUp: true, id: &edID}, func(o *Options) { o.History = recForbid })
		if w := eSecForbid.do("GET", "/api/history/_/v1/secrets/default/db", "", false); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"reason":"secrets_forbidden"`) {
			t.Fatalf("secrets_forbidden: %d %s", w.Code, w.Body)
		}

		// s.history.Versions fails -> 502 upstream_error.
		recFail := history.New(history.Options{Shards: []store.Backend{failingBackend{err: errors.New("store broken")}}})
		t.Cleanup(recFail.Close)
		eFail := newHistEnv(t, "k9w:editor")
		eFail.s.history = recFail
		if w := eFail.do("GET", "/api/history/_/v1/configmaps/default/cm", "", false); w.Code != http.StatusBadGateway || errorCode(t, w) != "upstream_error" {
			t.Fatalf("versions fail: %d %s", w.Code, w.Body)
		}

		// toYAML fails -> 500 internal.
		origYAML := toYAML
		toYAML = func(kube.Object) (string, error) { return "", errors.New("yaml fail") }
		t.Cleanup(func() { toYAML = origYAML })
		if w := e.do("GET", "/api/history/_/v1/configmaps/default/cm", "", false); w.Code != http.StatusInternalServerError || errorCode(t, w) != "internal" {
			t.Fatalf("yaml fail: %d %s", w.Code, w.Body)
		}
		toYAML = origYAML
	})

	t.Run("decodeBodyJSON edges", func(t *testing.T) {
		if decodeBodyJSON("") != nil {
			t.Fatal("empty string decoded non-nil")
		}
		if decodeBodyJSON("{bad") != nil {
			t.Fatal("invalid JSON decoded non-nil")
		}
	})

	t.Run("restoreVersion edges", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor", "--read-only=false")
		e.seed(t)
		k, _ := history.Tracked(kube.GVR{Version: "v1", Resource: "configmaps"})
		vs, err := e.h.Versions(context.Background(), k, "default", "cm")
		if err != nil || len(vs) == 0 {
			t.Fatalf("versions: %v %d", err, len(vs))
		}
		verID := vs[0].ID

		// Bad JSON body.
		if w := e.do("POST", "/api/restore/_/v1/configmaps/default/cm", `{bad`, true); w.Code != http.StatusBadRequest {
			t.Fatalf("bad body: %d %s", w.Code, w.Body)
		}
		// Empty version.
		if w := e.do("POST", "/api/restore/_/v1/configmaps/default/cm", `{}`, true); w.Code != http.StatusBadRequest {
			t.Fatalf("empty version: %d %s", w.Code, w.Body)
		}
		// Untracked GVR (pods).
		if w := e.do("POST", "/api/restore/_/v1/pods/default/p", `{"version":"v1"}`, true); w.Code != http.StatusBadRequest {
			t.Fatalf("untracked: %d %s", w.Code, w.Body)
		}
		// s.history == nil.
		eNoHist := newHistEnv(t, "k9w:editor", "--read-only=false")
		eNoHist.s.history = nil
		if w := eNoHist.do("POST", "/api/restore/_/v1/configmaps/default/cm", `{"version":"v1"}`, true); w.Code != http.StatusBadRequest {
			t.Fatalf("history nil: %d %s", w.Code, w.Body)
		}
		// c.GetObject fails (403 from upstream API server).
		forbidAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api" || r.URL.Path == "/apis" {
				(&histAPI{rv: 1, data: "blue"}).ServeHTTP(w, r)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"cannot get"}`)
		}))
		t.Cleanup(forbidAPI.Close)
		edID2 := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
		eNR := newEnvWith(t, forbidAPI.URL, false, &writeAuth{stepUp: true, id: &edID2}, func(o *Options) { o.History = e.h }, "--read-only=false")
		if w := eNR.do("POST", "/api/restore/_/v1/configmaps/default/cm", `{"version":"v1"}`, true); w.Code != http.StatusForbidden {
			t.Fatalf("get fail: %d %s", w.Code, w.Body)
		}
		// s.history.Versions fails -> 502.
		recFail := history.New(history.Options{Shards: []store.Backend{failingBackend{err: errors.New("boom")}}})
		t.Cleanup(recFail.Close)
		eVFail := newHistEnv(t, "k9w:editor", "--read-only=false")
		eVFail.s.history = recFail
		if w := eVFail.do("POST", "/api/restore/_/v1/configmaps/default/cm", `{"version":"v1"}`, true); w.Code != http.StatusBadGateway {
			t.Fatalf("versions fail: %d %s", w.Code, w.Body)
		}
		// Oversized version (empty stored Body) -> 400 restore_unsupported.
		eBig := newHistEnv(t, "k9w:editor", "--read-only=false")
		bigObj := kube.Object{
			"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]any{"name": "cm", "namespace": "default", "uid": "u1", "resourceVersion": "1"},
			"data":     map[string]any{"blob": strings.Repeat("a", history.MaxBody+1024)},
		}
		eBig.h.Observe(k, bigObj)
		bigObj2 := kube.Object{
			"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]any{"name": "cm", "namespace": "default", "uid": "u1", "resourceVersion": "2"},
			"data":     map[string]any{"blob": strings.Repeat("b", history.MaxBody+1024)},
		}
		eBig.h.Observe(k, bigObj2)
		eBig.h.Flush(context.Background())
		bigVs, err := eBig.h.Versions(context.Background(), k, "default", "cm")
		if err != nil || len(bigVs) == 0 {
			t.Fatalf("big versions: %v %d", err, len(bigVs))
		}
		if w := eBig.do("POST", "/api/restore/_/v1/configmaps/default/cm", `{"version":"`+bigVs[0].ID+`"}`, true); w.Code != http.StatusBadRequest || errorCode(t, w) != "restore_unsupported" {
			t.Fatalf("oversized restore: %d %s", w.Code, w.Body)
		}

		// jsonMarshal fails -> 400 bad_request.
		origM := jsonMarshal
		jsonMarshal = func(any) ([]byte, error) { return nil, errors.New("marshal fail") }
		t.Cleanup(func() { jsonMarshal = origM })
		if w := e.do("POST", "/api/restore/_/v1/configmaps/default/cm", `{"version":"`+verID+`"}`, true); w.Code != http.StatusBadRequest || errorCode(t, w) != "bad_request" {
			t.Fatalf("marshal fail: %d %s", w.Code, w.Body)
		}
		jsonMarshal = origM
	})

	t.Run("remote cluster history and restore", func(t *testing.T) {
		rec := history.New(history.Options{Shards: []store.Backend{store.NewMemoryBackend()}})
		t.Cleanup(rec.Close)
		se := newScopeEnvWith(t, alice, nil, func(o *Options) { o.History = rec })
		// Serve discovery + ConfigMap on prod by swapping its handler? recordingAPI is closed over;
		// instead call handleHistory and restoreVersion directly with a scoped request for cluster "prod"!
		hAPI := httptest.NewServer(&histAPI{rv: 1, data: "blue"})
		t.Cleanup(hAPI.Close)
		fac, err := kube.NewImpersonatingFactory(&rest.Config{Host: hAPI.URL}, "prod", []string{"k9w:editor"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		prodID := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}, Cluster: "prod"}
		sc := scope{factory: fac, id: prodID}
		sc.info.ID = "prod"
		r := httptest.NewRequest(http.MethodGet, "/api/history/_/v1/configmaps/default/cm?cluster=prod", nil)
		r.SetPathValue("group", "_")
		r.SetPathValue("version", "v1")
		r.SetPathValue("resource", "configmaps")
		r.SetPathValue("ns", "default")
		r.SetPathValue("name", "cm")
		r = r.WithContext(context.WithValue(r.Context(), scopeKey{}, sc))
		w := httptest.NewRecorder()
		se.s.handleHistory(w, r, prodID)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"reason":"remote"`) {
			t.Fatalf("remote history: %d %s", w.Code, w.Body)
		}

		c, err := fac.For(prodID)
		if err != nil {
			t.Fatal(err)
		}
		rr := httptest.NewRequest(http.MethodPost, "/api/restore/_/v1/configmaps/default/cm?cluster=prod", strings.NewReader(`{"version":"v1"}`))
		rr.Header.Set("Content-Type", "application/json")
		rr = rr.WithContext(context.WithValue(rr.Context(), scopeKey{}, sc))
		err = se.s.restoreVersion(httptest.NewRecorder(), rr, c, target{gvr: kube.GVR{Version: "v1", Resource: "configmaps"}, ns: "default", name: "cm"})
		if err == nil || !strings.Contains(err.Error(), "own cluster only") {
			t.Fatalf("remote restore err = %v", err)
		}
	})

	t.Run("restored labels and keepAssigned PVC", func(t *testing.T) {
		live := kube.Object{
			"kind":     "PersistentVolumeClaim",
			"metadata": map[string]any{"name": "data", "namespace": "default", "resourceVersion": "5"},
			"spec":     map[string]any{"volumeName": "pv-1", "storageClassName": "fast"},
		}
		old := kube.Object{
			"kind":     "PersistentVolumeClaim",
			"metadata": map[string]any{"labels": map[string]any{"app": "db"}},
			"spec":     map[string]any{"accessModes": []any{"ReadWriteOnce"}},
		}
		out := restored(live, old)
		meta := out["metadata"].(map[string]any)
		if labels, _ := meta["labels"].(map[string]any); labels["app"] != "db" {
			t.Fatalf("labels = %v", meta["labels"])
		}
		spec := out["spec"].(map[string]any)
		if spec["volumeName"] != "pv-1" || spec["storageClassName"] != "fast" {
			t.Fatalf("spec = %v", spec)
		}
	})
}

func TestSealForwardMarshalError(t *testing.T) {
	orig := jsonMarshal
	jsonMarshal = func(any) ([]byte, error) { return nil, errors.New("marshal fail") }
	t.Cleanup(func() { jsonMarshal = orig })
	fn := sealForward(sharingAuth{}, forwardBinding{})
	if _, err := fn(portforward.Record{ID: "id", Token: "tok"}); err == nil {
		t.Fatal("expected marshal error")
	}
}

type fakePrefs struct {
	err error
}

func (f fakePrefs) Get(context.Context, string) (prefs.Prefs, bool, error) {
	return nil, false, f.err
}

func (f fakePrefs) Put(context.Context, string, prefs.Prefs) error {
	return f.err
}

func TestPrefsErrorsCover5(t *testing.T) {
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{store.ErrFull, http.StatusInsufficientStorage, "store_full"},
		{store.ErrConflict, http.StatusConflict, "store_conflict"},
		{errors.New("disk broke"), http.StatusServiceUnavailable, "unavailable"},
	} {
		e := newPrefsEnv(t, fakePrefs{err: tc.err}, &writeAuth{id: &id}, false)
		if w := e.do("GET", "/api/me/prefs", "", false); w.Code != tc.status || errorCode(t, w) != tc.code {
			t.Errorf("GET %v: got %d %s, want %d %s", tc.err, w.Code, w.Body, tc.status, tc.code)
		}
		if w := e.do("PUT", "/api/me/prefs", `{"prefs":{"k9w.theme":"nord"}}`, true); w.Code != tc.status || errorCode(t, w) != tc.code {
			t.Errorf("PUT %v: got %d %s, want %d %s", tc.err, w.Code, w.Body, tc.status, tc.code)
		}
	}
}

func TestRightSizingCover5(t *testing.T) {
	t.Run("remote cluster, usage error, bad client, ns-scoped, truncated+sorted, non-status error", func(t *testing.T) {
		// Remote cluster -> supported: false.
		se := newScopeEnvWith(t, alice, nil, func(o *Options) {
			o.RightSizing = rsEngine()
			cfg := *o.Config
			cfg.Features.RightSizing = true
			o.Config = &cfg
		})
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/rightsizing?cluster=prod", nil)
		w := httptest.NewRecorder()
		se.s.Handler().ServeHTTP(w, r)
		var rep rightSizingReport
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rep) != nil || rep.Supported {
			t.Fatalf("remote: %d %s", w.Code, w.Body)
		}

		// Bad client (scope factory rejects identity).
		eBad, _ := rsEnv(t, []string{"k9w:viewer"})
		badFac, err := kube.NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "bad", []string{"k9w:other"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		badID := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
		badReq := httptest.NewRequest(http.MethodGet, "/api/rightsizing", nil)
		badReq = badReq.WithContext(context.WithValue(badReq.Context(), scopeKey{}, scope{factory: badFac, id: badID}))
		badW := httptest.NewRecorder()
		eBad.s.handleRightSizing(badW, badReq, badID)
		if badW.Code != http.StatusForbidden {
			t.Fatalf("bad client: %d %s", badW.Code, badW.Body)
		}

		// Namespace-scoped user with empty ns + usage error + >maxWorkloads truncated + sorting 2+ rows.
		var items []string
		for i := range maxWorkloads + 2 {
			name := fmt.Sprintf("w-%04d", maxWorkloads+2-i)
			items = append(items, strings.Replace(strings.Replace(rsDeploy, `"web"`, `"`+name+`"`, 1), "NS", "team-a", 1))
		}
		bigList := `{"items":[` + strings.Join(items, ",") + `]}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if strings.HasSuffix(r.URL.Path, "/deployments") {
				io.WriteString(w, bigList)
				return
			}
			io.WriteString(w, `{"items":[]}`)
		}))
		t.Cleanup(srv.Close)
		failEng := rightsizing.New(rightsizing.Options{Prometheus: func() rightsizing.Query {
			return func(context.Context, string) ([]rightsizing.Sample, error) {
				return nil, errors.New("prom down")
			}
		}})
		id := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
		e := newEnvWith(t, srv.URL, false, &writeAuth{stepUp: true, id: &id}, func(o *Options) {
			o.RightSizing = failEng
		}, "--rightsizing")
		// Build a request with a namespace-scoped grant in scopeKey.
		fac, err := kube.NewImpersonatingFactory(&rest.Config{Host: srv.URL}, "primary", []string{"k9w:viewer"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		sc := scope{factory: fac, id: id}
		sc.grant.Namespaces = []string{"team-a"}
		req := httptest.NewRequest(http.MethodGet, "/api/rightsizing", nil)
		req = req.WithContext(context.WithValue(req.Context(), scopeKey{}, sc))
		rec := httptest.NewRecorder()
		e.s.handleRightSizing(rec, req, id)
		var rep2 rightSizingReport
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &rep2) != nil {
			t.Fatalf("truncated: %d %s", rec.Code, rec.Body)
		}
		if !rep2.Truncated || len(rep2.Rows) != maxWorkloads || len(rep2.Errors) == 0 || !strings.HasPrefix(rep2.Errors[0], "usage: ") {
			t.Fatalf("truncated=%v rows=%d errors=%v", rep2.Truncated, len(rep2.Rows), rep2.Errors)
		}
		if rep2.Rows[0].Name > rep2.Rows[1].Name {
			t.Fatalf("rows not sorted: %s > %s", rep2.Rows[0].Name, rep2.Rows[1].Name)
		}

		// Non-status error from EachObject (malformed JSON) -> 503 apiserver_unavailable.
		badJSONSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{not-json`)
		}))
		t.Cleanup(badJSONSrv.Close)
		eErr := newEnvWith(t, badJSONSrv.URL, false, &writeAuth{stepUp: true, id: &id}, func(o *Options) {
			o.RightSizing = rsEngine()
		}, "--rightsizing")
		if w := eErr.do("GET", "/api/rightsizing", "", false); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("non-status err: %d %s", w.Code, w.Body)
		}
	})

	t.Run("rightSizeObject validation and get error", func(t *testing.T) {
		e, _ := rsEnv(t, []string{"k9w:editor"}, "--read-only=false")
		for _, tc := range []struct {
			path string
			body string
			code int
		}{
			{"/api/rightsize/apps/v1/deployments/default/web", `{bad`, http.StatusBadRequest},
			{"/api/rightsize/apps/v1/deployments/default/web", `{"containers":[]}`, http.StatusBadRequest},
			{"/api/rightsize/apps/v1/deployments/default/web", `{"containers":[{"name":"Bad_Name","requests":{"cpu":"100m"}}]}`, http.StatusBadRequest},
			{"/api/rightsize/apps/v1/deployments/default/web", `{"containers":[{"name":"app","requests":{"cpu":"100m"}},{"name":"app","requests":{"cpu":"200m"}}]}`, http.StatusBadRequest},
			{"/api/rightsize/apps/v1/deployments/default/missing", rsBody, http.StatusNotFound},
		} {
			if w := e.do("POST", tc.path, tc.body, true); w.Code != tc.code {
				t.Errorf("POST %s %s: got %d %s, want %d", tc.path, tc.body, w.Code, w.Body, tc.code)
			}
		}
	})
}

type errAuth struct {
	writeAuth
	err error
}

func (a *errAuth) Identify(*http.Request) (kube.Identity, error) { return kube.Identity{}, a.err }

func TestSecurityCover5(t *testing.T) {
	var events []string
	failAuth := &errAuth{err: &AuthError{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "no"}}
	s := &Server{
		auth: failAuth,
		cfg:  newTestServer(t, nil, "http://127.0.0.1:1").cfg,
		security: func(kind, user, ip string) {
			events = append(events, kind+":"+user)
		},
	}

	// securityUser with failing Identify -> "".
	if got := s.securityUser(httptest.NewRequest(http.MethodGet, "/api/x", nil)); got != "" {
		t.Fatalf("securityUser = %q", got)
	}

	// watchRefusals 400 with ceilingCode -> stats.SecForbidden.
	h := s.watchRefusals(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/ceiling":
			writeError(w, http.StatusBadRequest, ceilingCode, "too many")
		case "/api/origin":
			writeError(w, http.StatusForbidden, "invalid_origin", "bad origin")
		case "/api/csrf":
			writeError(w, http.StatusForbidden, "csrf_failed", "bad csrf")
		case "/api/ok":
			_, _ = w.Write([]byte("plain ok without WriteHeader"))
		}
	}))

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/ceiling", strings.NewReader(`{}`)))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/origin", strings.NewReader(`{}`)))
	// csrf_failed with Cookie + failing Identify is suppressed.
	rCSRF := httptest.NewRequest(http.MethodPost, "/api/csrf", strings.NewReader(`{}`))
	rCSRF.Header.Set("Cookie", "k9w_session=expired")
	h.ServeHTTP(httptest.NewRecorder(), rCSRF)
	// Write without WriteHeader sets 200.
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, httptest.NewRequest(http.MethodGet, "/api/ok", nil))
	if recOK.Code != http.StatusOK {
		t.Fatalf("ok code = %d", recOK.Code)
	}

	want := []string{stats.SecForbidden + ":", stats.SecOrigin + ":"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}

	// refusalWriter.code edges and Unwrap.
	inner := httptest.NewRecorder()
	rw := &refusalWriter{ResponseWriter: inner}
	if rw.Unwrap() != inner {
		t.Fatal("Unwrap did not return inner writer")
	}
	rw.head = []byte(`no code field here`)
	if got := rw.code(); got != "" {
		t.Fatalf("no code = %q", got)
	}
	rw.head = []byte(`{"error":{"code":"unclosed`)
	if got := rw.code(); got != "" {
		t.Fatalf("unclosed = %q", got)
	}

	// tapBody over maxBodyBytes and read error.
	overBody := &tapBody{ReadCloser: io.NopCloser(strings.NewReader(strings.Repeat("x", maxBodyBytes+10)))}
	if overBody.malformed() {
		t.Fatal("oversized body should not report malformed")
	}
	errBody := &tapBody{ReadCloser: io.NopCloser(iotest.ErrReader(errors.New("read broke")))}
	if errBody.malformed() {
		t.Fatal("errored body should not report malformed")
	}
}

func TestRememberIdentityNoClusterAccess(t *testing.T) {
	var seen []string
	se := newScopeEnvWith(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}, nil, func(o *Options) {
		o.Security = func(kind, user, ip string) { seen = append(seen, kind+" "+user) }
	})
	if _, err := se.reg.SetAccess(context.Background(), "default", *allNamespaces([]string{"k9w:ops"})); err != nil {
		t.Fatal(err)
	}
	h := se.s.rememberIdentity(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("next handler should not run when cluster access is denied")
	}))
	r := httptest.NewRequest(http.MethodGet, "/ws", nil)
	r.Header.Set(auth.BackgroundHeader, "")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || !slices.Equal(seen, []string{stats.SecWebSocket + " alice"}) {
		t.Fatalf("got %d %s seen=%v", w.Code, w.Body, seen)
	}
}

func TestApplyObjectMarshalError(t *testing.T) {
	api := newWriteAPI(t)
	e := newEnvWith(t, api.srv.URL, false, &writeAuth{stepUp: true}, nil, "--read-only=false")
	c, err := e.s.kube.For(kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}})
	if err != nil {
		t.Fatal(err)
	}
	orig := jsonMarshal
	jsonMarshal = func(any) ([]byte, error) { return nil, errors.New("marshal fail") }
	t.Cleanup(func() { jsonMarshal = orig })
	body := applyBody("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: default\n")
	r := httptest.NewRequest(http.MethodPut, "/api/object/_/v1/configmaps/default/cm", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(context.WithValue(r.Context(), proposalKey{}, &proposalState{}))
	err = e.s.applyObject(httptest.NewRecorder(), r, c, target{gvr: kube.GVR{Version: "v1", Resource: "configmaps"}, ns: "default", name: "cm", res: kube.APIResource{Kind: "ConfigMap", Namespaced: true}})
	if err == nil || !strings.Contains(err.Error(), "cannot encode the object") {
		t.Fatalf("got %v, want cannot encode the object", err)
	}
}
