package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestRevealSecretForRunsAllGates(t *testing.T) {
	// Fake Kubernetes API serving Secrets and enforcing RBAC by Impersonate-Group header.
	var lastHost string
	makeAPI := func(tag string, allowImpersonate bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
				if allowImpersonate {
					_, _ = io.WriteString(w, `{"status":{"allowed":true}}`)
				} else {
					w.WriteHeader(http.StatusInternalServerError)
				}
				return
			case "/api/v1/namespaces/app/secrets/db-pass":
				groups := r.Header.Values("Impersonate-Group")
				allowed := false
				for _, g := range groups {
					if g == "k9w:admin" || g == "k9w:super-admin" {
						allowed = true
					}
				}
				if !allowed {
					w.WriteHeader(http.StatusForbidden)
					_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,"message":"secrets is forbidden"}`)
					return
				}
				lastHost = tag
				val := base64.StdEncoding.EncodeToString([]byte("secret-" + tag))
				_ = json.NewEncoder(w).Encode(map[string]any{
					"apiVersion": "v1",
					"kind":       "Secret",
					"type":       "Opaque",
					"metadata": map[string]any{
						"name":      "db-pass",
						"namespace": "app",
						"annotations": map[string]any{
							"kubectl.kubernetes.io/last-applied-configuration": "strip-me",
						},
					},
					"data": map[string]any{"password": val},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404,"message":"not found"}`)
		}))
	}
	primaryAPI := makeAPI("primary", true)
	defer primaryAPI.Close()
	remoteAPI := makeAPI("remote", true)
	defer remoteAPI.Close()
	checkingAPI := makeAPI("chk", false)
	defer checkingAPI.Close()

	featureSecret := true
	e := newEnvWith(t, primaryAPI.URL, false, &writeAuth{stepUp: false}, func(o *Options) {
		o.Config.Features.SecretReveal = true
		o.Config.ProtectedNamespaces = []string{"k9w"}
		o.FeaturesFn = func() config.Features {
			return config.Features{ReadOnly: true, SecretReveal: featureSecret}
		}
	})

	groups := clusters.StaticGroups{"k9w:viewer", "k9w:editor", "k9w:admin", "k9w:super-admin"}
	cs, err := clusters.NewStore(store.NewMemoryBackend(), make([]byte, store.KeySize), nil)
	if err != nil {
		t.Fatal(err)
	}
	primaryF, err := kube.NewImpersonatingFactory(&rest.Config{Host: primaryAPI.URL}, "primary", groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	reg := clusters.New(primaryF, cs, clusters.Options{
		Groups: groups,
		Net:    &clusters.NetPolicy{AllowLoopback: true},
		Test:   func(context.Context, clusters.Credentials) clusters.TestResult { return clusters.TestResult{OK: true} },
	})
	yes := true
	access := []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "bob", Role: clusters.RoleViewer},
	}
	if _, err := reg.Add(t.Context(), clusters.Spec{ID: "prod", DisplayName: "Prod", Server: remoteAPI.URL, Token: "t", Insecure: &yes, Access: &access}, false); err != nil {
		t.Fatal(err)
	}
	// Trigger mode probe for prod so it resolves in impersonation mode.
	reg.ReadModes(t.Context(), 5*time.Second)
	// Add a cluster whose mode stays unknown ("checking") by not calling ReadModes after Add.
	if _, err := reg.Add(t.Context(), clusters.Spec{ID: "chk", DisplayName: "Checking", Server: checkingAPI.URL, Token: "t", Insecure: &yes, Access: &access}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.SetAccess(t.Context(), clusters.DefaultID, access); err != nil {
		t.Fatal(err)
	}
	e.s.clusters = reg

	call := func(req SecretRedeem) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/auth/telegram-secret", nil)
		r.RemoteAddr = "198.51.100.10:1234"
		e.s.RevealSecretFor(w, r, req)
		return w
	}

	alice := kube.Identity{Username: "alice", Groups: []string{"k9w:admin"}}
	bob := kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}}
	charlie := kube.Identity{Username: "charlie", Groups: []string{"k9w:viewer"}}

	// 1. Primary cluster success (both "" and "default"), ExtraGate nil works too.
	for _, cid := range []string{"", clusters.DefaultID} {
		w := call(SecretRedeem{Identity: alice, Cluster: cid, Namespace: "app", Name: "db-pass", Detail: "via=telegram tg_user=700"})
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || lastHost != "primary" {
			t.Fatalf("primary %q: code=%d host=%q body=%s", cid, w.Code, lastHost, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out["cluster"] != clusters.DefaultID || out["namespace"] != "app" || out["name"] != "db-pass" || out["type"] != "Opaque" {
			t.Fatalf("primary json: %+v", out)
		}
		data := out["data"].(map[string]any)
		if data["password"] != base64.StdEncoding.EncodeToString([]byte("secret-primary")) {
			t.Fatalf("unexpected data: %+v", data)
		}
	}
	ev := e.rec.Events()[len(e.rec.Events())-1]
	if ev.Action != audit.SecretReveal || ev.User != "alice" || ev.Outcome != audit.Success || ev.Detail != "via=telegram tg_user=700 cluster=default" {
		t.Fatalf("audit primary: %+v", ev)
	}

	// 2. Remote cluster ("prod") success!
	w := call(SecretRedeem{Identity: alice, Cluster: "prod", Namespace: "app", Name: "db-pass", Detail: "via=telegram tg_user=700", ExtraGate: func(context.Context) error { return nil }})
	if w.Code != http.StatusOK || lastHost != "remote" {
		t.Fatalf("remote prod: code=%d host=%q body=%s", w.Code, lastHost, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"cluster":"prod"`) {
		t.Fatalf("remote cluster field: %s", w.Body.String())
	}
	ev = e.rec.Events()[len(e.rec.Events())-1]
	if ev.Detail != "via=telegram tg_user=700 cluster=prod" {
		t.Fatalf("audit remote: %+v", ev)
	}

	// 3. Cluster access refused (charlie has no access to primary -> 403; checking cluster -> 503 + Retry-After).
	if w := call(SecretRedeem{Identity: charlie, Cluster: clusters.DefaultID, Namespace: "app", Name: "db-pass"}); w.Code != http.StatusForbidden {
		t.Fatalf("no cluster access: %d %s", w.Code, w.Body.String())
	}
	// A fresh Registry loaded from the store before ReadModes leaves "chk" in ErrChecking state.
	reg2 := clusters.New(primaryF, cs, clusters.Options{Groups: groups, Net: &clusters.NetPolicy{AllowLoopback: true}})
	if err := reg2.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.s.clusters = reg2
	if w := call(SecretRedeem{Identity: alice, Cluster: "chk", Namespace: "app", Name: "db-pass"}); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "5" {
		t.Fatalf("checking cluster: %d %q %s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
	e.s.clusters = reg

	// 4. Invalid namespace/name -> 400.
	if w := call(SecretRedeem{Identity: alice, Cluster: clusters.DefaultID, Namespace: "BAD NS", Name: "db-pass"}); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid target: %d %s", w.Code, w.Body.String())
	}

	// 5. Protected namespace ("k9w") -> 403 namespace_protected + protected_namespace_denied audit.
	if w := call(SecretRedeem{Identity: alice, Cluster: clusters.DefaultID, Namespace: "k9w", Name: "k9w-keys", Detail: "via=telegram tg_user=700"}); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "namespace_protected") {
		t.Fatalf("protected ns: %d %s", w.Code, w.Body.String())
	}
	if ev := e.rec.Events()[len(e.rec.Events())-1]; ev.Action != audit.ProtectedNamespaceDenied || ev.Outcome != audit.Denied {
		t.Fatalf("protected audit: %+v", ev)
	}

	// 6. features.secretReveal switched off live -> 403 feature_disabled + feature_denied audit.
	featureSecret = false
	if w := call(SecretRedeem{Identity: alice, Cluster: clusters.DefaultID, Namespace: "app", Name: "db-pass"}); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "feature_disabled") {
		t.Fatalf("secretReveal off: %d %s", w.Code, w.Body.String())
	}
	if ev := e.rec.Events()[len(e.rec.Events())-1]; ev.Action != audit.FeatureDenied {
		t.Fatalf("feature_denied audit: %+v", ev)
	}
	featureSecret = true

	// 7. ExtraGate (per-cluster privateSecrets off) -> 403 feature_disabled + secret_reveal denied audit.
	if w := call(SecretRedeem{
		Identity: alice, Cluster: clusters.DefaultID, Namespace: "app", Name: "db-pass",
		ExtraGate: func(context.Context) error { return errors.New("private Secret viewing is disabled for this cluster") },
	}); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "feature_disabled") {
		t.Fatalf("ExtraGate refused: %d %s", w.Code, w.Body.String())
	}
	if ev := e.rec.Events()[len(e.rec.Events())-1]; ev.Action != audit.SecretReveal || ev.Outcome != audit.Denied {
		t.Fatalf("ExtraGate audit: %+v", ev)
	}

	// 8. Viewer (bob) passes all k9w gates and is refused by Kubernetes RBAC -> 403 + secret_reveal denied audit.
	if w := call(SecretRedeem{Identity: bob, Cluster: clusters.DefaultID, Namespace: "app", Name: "db-pass", Detail: "via=telegram tg_user=800"}); w.Code != http.StatusForbidden {
		t.Fatalf("viewer RBAC: %d %s", w.Code, w.Body.String())
	}
	if ev := e.rec.Events()[len(e.rec.Events())-1]; ev.Action != audit.SecretReveal || ev.User != "bob" || ev.Outcome != audit.Denied {
		t.Fatalf("viewer audit: %+v", ev)
	}
}
