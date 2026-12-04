package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// reviewAPI answers the two reviews and records who asked with which groups.
type reviewAPI struct {
	srv *httptest.Server
	mu  sync.Mutex
	as  []string // "user groups"
}

func newReviewAPI(t *testing.T) *reviewAPI {
	a := &reviewAPI{}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.as = append(a.as, sentAs(r)+" "+strings.Join(r.Header.Values("Impersonate-Group"), ","))
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		if strings.HasSuffix(r.URL.Path, "selfsubjectaccessreviews") {
			_, _ = io.WriteString(w, `{"status":{"allowed":true}}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":{"incomplete":false,"evaluationError":"role secret-role not found",
			"resourceRules":[
				{"verbs":["get","list"],"apiGroups":[""],"resources":["pods"]},
				{"verbs":["get"],"apiGroups":[""],"resources":["namespaces"],"resourceNames":["k9w"]},
				{"verbs":["get"],"apiGroups":[""],"resources":["namespaces"],"resourceNames":["k9w","team"]}],
			"nonResourceRules":[{"verbs":["get"],"nonResourceURLs":["/healthz"]}]}}`)
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *reviewAPI) calls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.as)
}

func caniEnv(t *testing.T, api *reviewAPI, groups []string, flags ...string) *writeEnv {
	t.Helper()
	id := kube.Identity{Username: "alice", Groups: groups}
	accounts := map[string]Account{
		"bob":  {Groups: []string{"k9w:viewer"}},
		"gone": {Refused: "the account is disabled"},
	}
	return newEnvWith(t, api.srv.URL, false, &writeAuth{id: &id}, func(o *Options) {
		o.Accounts = func(_ context.Context, name string) (Account, error) {
			if a, ok := accounts[name]; ok {
				return a, nil
			}
			return Account{}, ErrNoAccount
		}
	}, append([]string{"--protected-namespaces=k9w"}, flags...)...)
}

func caniRulesOf(t *testing.T, w *httptest.ResponseRecorder) canIRules {
	t.Helper()
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var v canIRules
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCanIOwnRules(t *testing.T) {
	api := newReviewAPI(t)
	e := caniEnv(t, api, []string{"k9w:editor"})
	v := caniRulesOf(t, e.do("GET", "/api/cani?namespace=team", "", false))
	if v.User != "alice" || v.Namespace != "team" || !v.ReadOnly || !v.Incomplete {
		t.Fatalf("%+v", v)
	}
	// The protected namespace is named nowhere, and the evaluation error stays here.
	body := e.do("GET", "/api/cani?namespace=team", "", false).Body.String()
	if strings.Contains(body, `"k9w"`) || strings.Contains(body, "secret-role") || !strings.Contains(body, `"team"`) {
		t.Fatalf("body %s", body)
	}
	if len(v.Rules) != 2 || len(v.URLRules) != 1 {
		t.Fatalf("rules %+v", v.Rules)
	}
	if got := api.calls()[0]; got != "k9w:alice k9w:editor" {
		t.Fatalf("asked as %q", got)
	}
	if len(pfAudit(e.rec)) != 0 {
		t.Fatalf("audit %q", pfAudit(e.rec))
	}
}

func TestCanIRefusals(t *testing.T) {
	for _, tt := range []struct {
		name, target string
		status       int
		code         string
	}{
		{"protected", "/api/cani?namespace=k9w", 403, "namespace_protected"},
		{"protected single", "/api/cani?namespace=k9w&verb=get&resource=pods", 403, "namespace_protected"},
		{"no namespace", "/api/cani", 400, "bad_request"},
		{"bad namespace", "/api/cani?namespace=A%20b", 400, "bad_request"},
		{"bad verb", "/api/cani?namespace=team&verb=GET&resource=pods", 400, "bad_request"},
		{"bad resource", "/api/cani?namespace=team&verb=get&resource=../x", 400, "bad_request"},
		{"another account", "/api/cani?namespace=team&user=bob", 403, "admin_required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := newReviewAPI(t)
			e := caniEnv(t, api, []string{"k9w:editor"})
			w := e.do("GET", tt.target, "", false)
			if w.Code != tt.status || errorCode(t, w) != tt.code {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if len(api.calls()) != 0 {
				t.Fatalf("asked the API server: %v", api.calls())
			}
		})
	}
}

func TestCanIAnotherAccount(t *testing.T) {
	api := newReviewAPI(t)
	e := caniEnv(t, api, []string{"k9w:super-admin", "k9w:editor"})
	v := caniRulesOf(t, e.do("GET", "/api/cani?namespace=team&user=bob", "", false))
	if v.User != "bob" || v.NoAccess || len(v.Rules) == 0 {
		t.Fatalf("%+v", v)
	}
	// Bob's groups, in the administrator's name.
	if got := api.calls()[0]; got != "k9w:alice k9w:viewer" {
		t.Fatalf("asked as %q", got)
	}
	if got := lastAudit(t, e.rec); got != "alice access_check success users team bob cluster=default" {
		t.Fatalf("audit %q", got)
	}
	// k9w refuses bob the protected namespace, whatever the cluster would say.
	v = caniRulesOf(t, e.do("GET", "/api/cani?namespace=k9w&user=bob", "", false))
	if !v.NoAccess || !strings.Contains(v.Reason, "protected") || len(v.Rules) != 0 {
		t.Fatalf("%+v", v)
	}
	v = caniRulesOf(t, e.do("GET", "/api/cani?namespace=team&user=gone", "", false))
	if !v.NoAccess || v.Reason != "the account is disabled" {
		t.Fatalf("%+v", v)
	}
	if w := e.do("GET", "/api/cani?namespace=team&user=nobody", "", false); w.Code != 404 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestCanISingleCheckSaysWhatK9wRefuses(t *testing.T) {
	for _, tt := range []struct {
		name, query string
		flags       []string
		allowed     bool
		reason      string
	}{
		{"read", "verb=get&resource=pods", nil, true, ""},
		{"read-only", "verb=delete&resource=pods", nil, false, "read-only"},
		{"writable", "verb=delete&resource=pods", []string{"--read-only=false"}, true, ""},
		{"shell off", "verb=create&resource=pods/exec", nil, false, "shell is off"},
		{"port forward off", "verb=create&resource=pods/portforward", nil, false, "disabled"},
		{"rbac write", "verb=create&resource=rolebindings&group=rbac.authorization.k8s.io", []string{"--read-only=false"}, false, "roles and bindings"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := newReviewAPI(t)
			e := caniEnv(t, api, []string{"k9w:editor"}, tt.flags...)
			w := e.do("GET", "/api/cani?namespace=team&"+tt.query, "", false)
			var v canIAnswer
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if v.Allowed != tt.allowed || !strings.Contains(v.Reason, tt.reason) {
				t.Fatalf("%+v", v)
			}
		})
	}
}
