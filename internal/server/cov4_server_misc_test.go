package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// ---- actions ----

// A drain whose node cannot be read again keeps going (it does not take the
// failed read for an uncordon).
func TestC4Srv_DrainKeepsGoingWhenTheNodeCannotBeRead(t *testing.T) {
	e, api := newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false")
	api.add("default", "web-1", "ReplicaSet", "")
	api.pdb["web-1"] = -1
	inner := api.srv.Config.Handler
	var mu sync.Mutex
	cordoned := false
	api.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		down := cordoned && r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes/n1"
		if r.Method == http.MethodPatch && r.URL.Path == "/api/v1/nodes/n1" {
			cordoned = true
		}
		mu.Unlock()
		if down {
			c4SrvStatus(w, 500, "InternalError", "the node cannot be read")
			return
		}
		inner.ServeHTTP(w, r)
	})
	a := readDrain(t, e.do("POST", "/api/drain/"+nodePath, `{"timeoutSeconds":1}`, true))
	if *a.done.OK || !strings.Contains(a.done.Message, "timed out after 1s") || strings.Contains(a.done.Message, "uncordoned") {
		t.Fatalf("done %+v", a.done)
	}
}

// ---- the assistant ----

func TestC4Srv_AIRoutesOfAnotherCluster(t *testing.T) {
	svc := newTestService(t, testAIConfig(t, ""), &audit.Recorder{})
	e := newAIEnv(t, svc, &writeAuth{stepUp: true}, nil)
	id := "0123456789abcdef"
	for _, method := range []string{"GET", "DELETE"} {
		w := e.doWith(method, "/api/ai/conversations/"+id+"?cluster=nope", "", nil)
		if w.Code != 404 || errorCode(t, w) != "unknown_cluster" {
			t.Errorf("%s: %d %s", method, w.Code, w.Body)
		}
	}
}

func TestC4Srv_DropOnLogoutWithoutAHandler(t *testing.T) {
	if got := (&Server{}).dropOnLogout(nil); got != nil {
		t.Fatalf("%v", got)
	}
}

func TestC4Srv_AsInt64(t *testing.T) {
	for _, tt := range []struct {
		in   any
		want int64
		ok   bool
	}{
		{json.Number("7"), 7, true},
		{json.Number("7.5"), 0, false},
		{float64(9), 9, true},
		{float64(9.5), 9, false},
		{int64(11), 11, true},
		{13, 13, true},
		{"14", 0, false},
		{nil, 0, false},
	} {
		got, ok := asInt64(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("%#v: %d %v, want %d %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
	if !sameNumber(json.Number("3"), float64(3)) || sameNumber(1, "1") {
		t.Error("sameNumber")
	}
	if got := clientMessage(errors.New("dial tcp 10.0.0.1: refused")); got != "cannot reach the Kubernetes API server" {
		t.Errorf("clientMessage: %q", got)
	}
}

// c4SrvProposal puts a proposal in the request, as gate does.
func c4SrvProposal(r *http.Request, s *Server) (*http.Request, *proposalState) {
	ps := &proposalState{s: s, identity: c4SrvEditor, proposal: proposalID}
	return r.WithContext(context.WithValue(r.Context(), proposalKey{}, ps)), ps
}

func TestC4Srv_ProposalChecks(t *testing.T) {
	e := c4SrvEnv(t, nil, nil, nil)
	r, c := c4SrvCall(t, e, c4SrvEditor, "PUT", "/x", "")
	tg := target{gvr: kube.GVR{Version: "v1", Resource: "configmaps"}, ns: "default", name: "cm"}

	// Without a proposal nothing is checked, so the cluster is not asked.
	if err := checkProposalFresh(r, c, tg, nil, nil); err != nil {
		t.Errorf("no proposal: %v", err)
	}
	// With one, a live object that cannot be read is the error of the read.
	rp, _ := c4SrvProposal(r, e.s)
	err := checkProposalFresh(rp, c, tg, nil, nil)
	if se, ok := kube.AsStatus(err); !ok || se.Code != 500 {
		t.Errorf("unreadable live object: %v", err)
	}

	// A claim the assistant could not record.
	fp := &fakeProposals{err: ai.ErrProposalNotStored}
	e.s.proposals = fp
	if err := claimProposal(rp, ai.Executed{Kind: ai.ActionDelete}); !errors.Is(err, proposalNotStored) {
		t.Errorf("claim: %v", err)
	}

	// A long outcome detail is cut at 300 bytes, on a rune boundary.
	var got string
	ps := &proposalState{finish: func(_, detail string) { got = detail }}
	ps.report("failed", strings.Repeat("é", 200))
	if !strings.HasSuffix(got, "...") || len(got) > 303 || strings.ContainsRune(got, '�') {
		t.Errorf("detail %q (%d bytes)", got, len(got))
	}
	ps.report("failed", "again") // reports once
	if strings.HasSuffix(got, "again") {
		t.Error("reported twice")
	}
}

type c4SrvBrokenReader struct{ err error }

func (b c4SrvBrokenReader) Read([]byte) (int, error) { return 0, b.err }

func TestC4Srv_ProposalBodyThatCannotBeRead(t *testing.T) {
	s := &Server{proposals: &fakeProposals{}}
	a := attempt{proposal: true}
	req := func(body io.Reader) *http.Request {
		r := httptest.NewRequest("DELETE", "/x", body)
		r.Header.Set(proposalHeader, proposalID)
		return r
	}
	_, err := s.proposalFromRequest(req(c4SrvBrokenReader{errors.New("reset")}), a, c4SrvEditor)
	var rf *refusal
	if !errors.As(err, &rf) || rf.status != 400 || rf.msg != "cannot read the request body" {
		t.Errorf("a body that breaks: %v", err)
	}
	r := req(strings.NewReader(strings.Repeat("a", 100)))
	r.Body = http.MaxBytesReader(httptest.NewRecorder(), r.Body, 10)
	_, err = s.proposalFromRequest(r, a, c4SrvEditor)
	if !errors.As(err, &rf) || rf.status != 413 || rf.code != "body_too_large" {
		t.Errorf("a body over the limit: %v", err)
	}
}

type c4SrvKeysDown struct{ fakeKeys }

func (*c4SrvKeysDown) UserKeys(string) ([]ai.UserKeyInfo, error) {
	return nil, errors.New("the key store is down")
}

func TestC4Srv_KeyListWhenTheStoreIsDown(t *testing.T) {
	e := newKeysEnv(t, &c4SrvKeysDown{}, &writeAuth{stepUp: true}, false)
	w := e.doWith("GET", "/api/ai/keys", "", nil)
	if w.Code != 503 || errorCode(t, w) != "unavailable" || strings.Contains(w.Body.String(), "key store is down") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// ---- can-i ----

func c4SrvAdmin() *kube.Identity {
	return &kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}
}

func TestC4Srv_CanIAboutAnotherAccount(t *testing.T) {
	getCanI := func(t *testing.T, e *writeEnv, q string) (*httptest.ResponseRecorder, map[string]any) {
		t.Helper()
		w := e.do("GET", "/api/cani?"+q, "", false)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w, out
	}
	t.Run("a server without accounts", func(t *testing.T) {
		e := c4SrvEnv(t, nil, c4SrvAdmin(), nil)
		w, _ := getCanI(t, e, "namespace=default&user=bob")
		if w.Code != 400 || !strings.Contains(w.Body.String(), "no accounts to ask about") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	accounts := func(f func(name string) (Account, error)) func(*Options) {
		return func(o *Options) {
			o.Accounts = func(_ context.Context, name string) (Account, error) { return f(name) }
		}
	}
	t.Run("accounts that cannot be read", func(t *testing.T) {
		e := c4SrvEnv(t, nil, c4SrvAdmin(), accounts(func(string) (Account, error) { return Account{}, errors.New("store down") }))
		w, _ := getCanI(t, e, "namespace=default&user=bob")
		if w.Code != 503 || errorCode(t, w) != "unavailable" || strings.Contains(w.Body.String(), "store down") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("an account the access table gives nothing", func(t *testing.T) {
		e := c4SrvEnv(t, nil, c4SrvAdmin(), accounts(func(string) (Account, error) { return Account{}, nil }))
		w, out := getCanI(t, e, "namespace=default&user=bob")
		if w.Code != 200 || out["noAccess"] != true || out["reason"] != "the access table of this cluster gives the account nothing" {
			t.Fatalf("rules: %d %s", w.Code, w.Body)
		}
		w, out = getCanI(t, e, "namespace=default&user=bob&verb=get&resource=pods")
		if w.Code != 200 || out["allowed"] != false || out["reason"] != "the access table of this cluster gives the account nothing" {
			t.Fatalf("verb: %d %s", w.Code, w.Body)
		}
	})
	t.Run("a refused account asked about one verb", func(t *testing.T) {
		e := c4SrvEnv(t, nil, c4SrvAdmin(), accounts(func(string) (Account, error) { return Account{Refused: "the account is disabled"}, nil }))
		w, out := getCanI(t, e, "namespace=default&user=gone&verb=get&resource=pods")
		if w.Code != 200 || out["allowed"] != false || out["reason"] != "the account is disabled" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("a cluster that goes away meanwhile", func(t *testing.T) {
		var env *scopeEnv
		env = newScopeEnvWith(t, kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}, nil, func(o *Options) {
			o.Accounts = func(ctx context.Context, _ string) (Account, error) {
				if err := env.reg.Remove(ctx, "prod"); err != nil {
					t.Error(err)
				}
				return Account{Groups: []string{"k9w:viewer"}}, nil
			}
		})
		w := env.get("/api/cani?cluster=prod&namespace=default&user=bob")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"reason":"the account cannot use this cluster"`) {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("the cluster cannot answer the reviews", func(t *testing.T) {
		e := c4SrvEnv(t, nil, nil, nil)
		for _, q := range []string{"namespace=default&verb=get&resource=pods", "namespace=default"} {
			if w, _ := getCanI(t, e, q); w.Code != 500 {
				t.Errorf("%s: %d %s", q, w.Code, w.Body)
			}
		}
	})
}

// ---- helm, clusters ----

func TestC4Srv_HelmReadsOfWhatIsNotThere(t *testing.T) {
	e, _ := newHelmEnv(t, false, &writeAuth{stepUp: true})
	if w := e.do("GET", "/api/helm/BAD_NS/web/manifest", "", false); w.Code != 400 || errorCode(t, w) != "bad_request" {
		t.Errorf("manifest of a bad namespace: %d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/api/helm/default/nope/notes", "", false); w.Code != 404 {
		t.Errorf("notes of no release: %d %s", w.Code, w.Body)
	}
}

func TestC4Srv_IdentifyScopedNamesTheDefaultCluster(t *testing.T) {
	e := c4SrvEnv(t, nil, nil, nil)
	r := httptest.NewRequest("GET", "/ws?cluster=default", nil)
	id, err := e.s.identifyScoped(r)
	if err != nil || id.Cluster != "" {
		t.Fatalf("%+v %v", id, err)
	}
	r = httptest.NewRequest("GET", "/ws?cluster=a&cluster=b", nil)
	if _, err := e.s.identifyScoped(r); !errors.Is(err, errConflictingCluster) {
		t.Fatalf("%v", err)
	}
}
