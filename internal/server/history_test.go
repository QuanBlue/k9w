package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/history"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// histAPI serves one ConfigMap and one Secret that a PUT changes. Viewers may
// read, not write; "noread" may not read.
type histAPI struct {
	mu       sync.Mutex
	rv       int
	data     string
	puts     []string
	conflict bool
}

func (a *histAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	refuse := func(code int, reason string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "code": code, "reason": reason, "message": strings.ToLower(reason)})
	}
	switch r.URL.Path {
	case "/api":
		io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[
			{"resource":"pods","responseKind":{"kind":"Pod"},"scope":"Namespaced","verbs":["list"]},
			{"resource":"configmaps","responseKind":{"kind":"ConfigMap"},"scope":"Namespaced","verbs":["list"]},
			{"resource":"secrets","responseKind":{"kind":"Secret"},"scope":"Namespaced","verbs":["list"]}]}]}]}`)
		return
	case "/apis":
		io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[]}`)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	groups := r.Header.Values("Impersonate-Group")
	if slices.Contains(groups, "k9w:noread") {
		refuse(403, "Forbidden")
		return
	}
	if strings.Contains(r.URL.Path, "/secrets/") {
		io.WriteString(w, `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"db","namespace":"default","resourceVersion":"1"},"data":{"pw":"`+fakeSecretB64+`"}}`)
		return
	}
	if r.Method == http.MethodPut {
		if slices.Contains(groups, "k9w:viewer") {
			refuse(403, "Forbidden")
			return
		}
		if a.conflict {
			refuse(409, "Conflict")
			return
		}
		b, _ := io.ReadAll(r.Body)
		a.puts = append(a.puts, string(b))
		var o struct {
			Data map[string]string `json:"data"`
		}
		_ = json.Unmarshal(b, &o)
		a.data, a.rv = o.Data["mode"], a.rv+1
		w.Write(b)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "cm", "namespace": "default", "uid": "u1", "resourceVersion": strconv.Itoa(a.rv)},
		"data":     map[string]any{"mode": a.data},
	})
}

type histEnv struct {
	*writeEnv
	api *histAPI
	h   *history.Recorder
}

func newHistEnv(t *testing.T, group string, flags ...string) *histEnv {
	t.Helper()
	api := &histAPI{rv: 10, data: "blue"}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	rec := history.New(history.Options{Shards: []store.Backend{store.NewMemoryBackend()}, Own: func(_ kube.GVR, ns, _ string) bool { return ns == "k9w" }})
	t.Cleanup(rec.Close)
	id := kube.Identity{Username: "alice", Groups: []string{group}}
	e := newEnvWith(t, srv.URL, false, &writeAuth{stepUp: true, id: &id}, func(o *Options) {
		o.History = rec
		// The fake group of a refused read is on the allowlist of this server.
		if group == "k9w:noread" {
			cfg := *o.Config
			cfg.Groups = append(cfg.Groups, group)
			o.Config = &cfg
		}
	}, flags...)
	return &histEnv{writeEnv: e, api: api, h: rec}
}

// seed records one change of the ConfigMap made outside k9w: green, then blue.
func (e *histEnv) seed(t *testing.T) {
	t.Helper()
	k, _ := history.Tracked(kube.GVR{Version: "v1", Resource: "configmaps"})
	obj := func(rv, mode string) kube.Object {
		return kube.Object{"metadata": map[string]any{"name": "cm", "namespace": "default", "uid": "u1", "resourceVersion": rv,
			"managedFields": []any{map[string]any{"manager": "helm"}}}, "data": map[string]any{"mode": mode}}
	}
	e.h.Observe(k, obj("1", "green"))
	e.h.Observe(k, obj("2", "blue"))
	e.h.Flush(context.Background())
}

func (e *histEnv) read(t *testing.T) historyReply {
	t.Helper()
	w := e.do("GET", "/api/history/_/v1/configmaps/default/cm", "", true)
	if w.Code != 200 {
		t.Fatalf("history: %d %s", w.Code, w.Body)
	}
	var out historyReply
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

const restoreCM = "/api/restore/_/v1/configmaps/default/cm"

func restoreBody(version, current string) string {
	b, _ := json.Marshal(map[string]string{"version": version, "current": current})
	return string(b)
}

func TestHistoryReadAndRestore(t *testing.T) {
	e := newHistEnv(t, "k9w:editor", "--read-only=false")
	e.seed(t)
	h := e.read(t)
	if !h.Recording || !h.Restorable || len(h.Versions) != 2 {
		t.Fatalf("%+v", h)
	}
	newest, base := h.Versions[0], h.Versions[1]
	if newest.User != "" || newest.Manager != "helm" || !slices.Equal(newest.Changes, []string{"data.mode green→blue"}) || !base.Baseline {
		t.Fatalf("%+v", h.Versions)
	}
	// A diff confirmed against another state is refused.
	if w := e.do("POST", restoreCM, restoreBody(base.ID, "other"), true); w.Code != 409 || errorCode(t, w) != "edit_conflict" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	w := e.do("POST", restoreCM, restoreBody(base.ID, h.Current.Hash), true)
	if w.Code != 200 {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if len(e.api.puts) != 1 || !strings.Contains(e.api.puts[0], `"mode":"green"`) || !strings.Contains(e.api.puts[0], `"resourceVersion":"10"`) {
		t.Fatalf("sent: %v", e.api.puts)
	}
	if !hasAction(e.writeEnv, audit.ObjectRestore) {
		t.Fatalf("not audited: %v", e.rec.Events())
	}
	// The restore is recorded with the account.
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.h.Flush(context.Background())
		if h = e.read(t); len(h.Versions) == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the restore was not recorded: %+v", h.Versions)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if v := h.Versions[0]; v.User != "alice" || v.Via != "restore" {
		t.Fatalf("%+v", v)
	}
}

func TestRestoreConflictFromTheServer(t *testing.T) {
	e := newHistEnv(t, "k9w:editor", "--read-only=false")
	e.seed(t)
	h := e.read(t)
	e.api.conflict = true
	w := e.do("POST", restoreCM, restoreBody(h.Versions[1].ID, ""), true)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "try again") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestRestoreRefused(t *testing.T) {
	t.Run("viewer", func(t *testing.T) {
		e := newHistEnv(t, "k9w:viewer", "--read-only=false")
		e.seed(t)
		h := e.read(t) // a viewer reads the history of what they may read
		w := e.do("POST", restoreCM, restoreBody(h.Versions[1].ID, h.Current.Hash), true)
		if w.Code != 403 || len(e.api.puts) != 0 {
			t.Fatalf("%d %s %v", w.Code, w.Body, e.api.puts)
		}
	})
	t.Run("protected namespace", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor", "--read-only=false", "--protected-namespaces=default")
		e.seed(t)
		for _, w := range []*httptest.ResponseRecorder{
			e.do("POST", restoreCM, restoreBody("x", ""), true),
			e.do("GET", "/api/history/_/v1/configmaps/default/cm", "", true),
		} {
			if w.Code != 403 || errorCode(t, w) != "namespace_protected" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		}
		if len(e.api.puts) != 0 {
			t.Fatalf("written: %v", e.api.puts)
		}
	})
	t.Run("read-only server", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor")
		if w := e.do("POST", restoreCM, restoreBody("x", ""), true); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("no CSRF token", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor", "--read-only=false")
		if w := e.do("POST", restoreCM, restoreBody("x", ""), false); w.Code != 403 || !hasAction(e.writeEnv, audit.ObjectRestore) {
			t.Fatalf("%d %s %v", w.Code, w.Body, e.rec.Events())
		}
	})
	t.Run("secret", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor", "--read-only=false")
		w := e.do("POST", "/api/restore/_/v1/secrets/default/db", restoreBody("x", ""), true)
		if w.Code != 400 || errorCode(t, w) != "restore_unsupported" || len(e.api.puts) != 0 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("unknown version", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor", "--read-only=false")
		if w := e.do("POST", restoreCM, restoreBody("nope", ""), true); w.Code != 404 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
}

func TestHistoryAccess(t *testing.T) {
	t.Run("no read, no history", func(t *testing.T) {
		e := newHistEnv(t, "k9w:noread")
		e.seed(t)
		w := e.do("GET", "/api/history/_/v1/configmaps/default/cm", "", true)
		if w.Code != 403 || strings.Contains(w.Body.String(), "green") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("secret values never leave", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor")
		w := e.do("GET", "/api/history/_/v1/secrets/default/db", "", true)
		if w.Code != 200 || strings.Contains(w.Body.String(), fakeSecretB64) || !strings.Contains(w.Body.String(), "hmac:") || !strings.Contains(w.Body.String(), `"restorable":false`) {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("secret history is off by default", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor")
		read := func() (h historyReply) {
			w := e.do("GET", "/api/history/_/v1/secrets/default/db", "", true)
			if err := json.Unmarshal(w.Body.Bytes(), &h); w.Code != 200 || err != nil {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			return h
		}
		if h := read(); h.Recording || h.Reason != "secrets_off" {
			t.Fatalf("%+v", h)
		}
		if err := e.h.SetSecrets(context.Background(), true, "root"); err != nil {
			t.Fatal(err)
		}
		if h := read(); !h.Recording || h.Reason != "" {
			t.Fatalf("%+v", h)
		}
	})
	t.Run("untracked kind", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor")
		if w := e.do("GET", "/api/history/_/v1/pods/default/web", "", true); w.Code != 400 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("off", func(t *testing.T) {
		e := newHistEnv(t, "k9w:editor")
		e.s.history = nil
		if h := e.read(t); h.Recording || h.Reason != "disabled" {
			t.Fatalf("%+v", h)
		}
	})
}

func TestRestoredKeepsWhatTheClusterOwns(t *testing.T) {
	live := kube.Object{"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]any{"name": "s", "resourceVersion": "9", "managedFields": []any{}, "finalizers": []any{"f"},
			"labels": map[string]any{"new": "1"}, "annotations": map[string]any{"deployment.kubernetes.io/revision": "3", "added": "x"}},
		"spec": map[string]any{"clusterIP": "10.0.0.1", "type": "ClusterIP"}, "status": map[string]any{}}
	old := kube.Object{"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]any{"name": "s", "annotations": map[string]any{"a": "b"}},
		"spec":     map[string]any{"type": "NodePort"}}
	b, _ := json.Marshal(restored(live, old))
	want := `{"apiVersion":"v1","kind":"Service","metadata":{"annotations":{"a":"b","deployment.kubernetes.io/revision":"3"},"finalizers":["f"],"name":"s","resourceVersion":"9"},"spec":{"clusterIP":"10.0.0.1","type":"NodePort"}}`
	if string(b) != want {
		t.Fatalf("%s", b)
	}
}
