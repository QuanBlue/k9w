package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/pulses"
)

func newPulsesSSARServer(t *testing.T, allow func(group, resource, ns string) bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews" {
			var req struct {
				Spec struct {
					ResourceAttributes struct {
						Group     string `json:"group"`
						Resource  string `json:"resource"`
						Namespace string `json:"namespace"`
					} `json:"resourceAttributes"`
				} `json:"spec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			ra := req.Spec.ResourceAttributes
			ok := allow(ra.Group, ra.Resource, ra.Namespace)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": map[string]any{"allowed": ok},
			})
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func seedPulsesStore() *pulses.Store {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	st := pulses.New(func() time.Time { return now })
	var snap pulses.Snapshot
	snap.Sampled[pulses.KindPods] = true
	snap.Counts[pulses.KindPods] = pulses.KindCounts{
		Total: pulses.Count{OK: 10, Bad: 2},
		ByNS: map[string]pulses.Count{
			"app": {OK: 6, Bad: 1},
			"k9w": {OK: 4, Bad: 1},
		},
	}
	snap.Sampled[pulses.KindEvents] = true
	snap.Counts[pulses.KindEvents] = pulses.KindCounts{
		Total: pulses.Count{OK: 5, Bad: 3},
		ByNS: map[string]pulses.Count{
			"app": {OK: 3, Bad: 1},
			"k9w": {OK: 2, Bad: 2},
		},
	}
	snap.Sampled[pulses.KindPersistentVolumes] = true
	snap.Counts[pulses.KindPersistentVolumes] = pulses.KindCounts{
		Total: pulses.Count{OK: 3, Bad: 0},
		ByNS: map[string]pulses.Count{
			"k9w": {OK: 1, Bad: 0},
		},
	}
	st.RecordSnapshot("default", snap)
	st.RecordUsage("default", 25, 50)
	return st
}

func TestPulsesHistoryEndpoint(t *testing.T) {
	// Allow pods, persistentvolumes, nodes and metrics, but forbid events.
	api := newPulsesSSARServer(t, func(group, resource, _ string) bool {
		return resource != "events"
	})
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	e := newEnvFor(t, api.URL, false, &writeAuth{id: &id}, "--protected-namespaces=k9w")

	// Nil store -> empty 200 OK
	w := e.do("GET", "/api/pulses/history", "", false)
	if w.Code != http.StatusOK {
		t.Fatalf("nil store: %d %s", w.Code, w.Body)
	}
	var empty pulses.History
	if err := json.Unmarshal(w.Body.Bytes(), &empty); err != nil || empty.Range != "20m" || len(empty.Counts) != 0 {
		t.Fatalf("nil store body: %s", w.Body)
	}

	// Attach populated store
	e.s.pulses = seedPulsesStore()

	// Invalid range / invalid namespace / protected namespace
	if w := e.do("GET", "/api/pulses/history?range=99h", "", false); w.Code != http.StatusBadRequest {
		t.Fatalf("bad range: %d", w.Code)
	}
	if w := e.do("GET", "/api/pulses/history?ns=Bad_NS", "", false); w.Code != http.StatusBadRequest {
		t.Fatalf("bad ns: %d", w.Code)
	}
	if w := e.do("GET", "/api/pulses/history?ns=k9w", "", false); w.Code != http.StatusForbidden {
		t.Fatalf("protected ns: %d %s", w.Code, w.Body)
	}

	// All namespaces (_all): protected k9w excluded, forbidden events omitted, usage included
	w = e.do("GET", "/api/pulses/history?ns=_all&range=1h", "", false)
	if w.Code != http.StatusOK {
		t.Fatalf("all ns: %d %s", w.Code, w.Body)
	}
	var h pulses.History
	if err := json.Unmarshal(w.Body.Bytes(), &h); err != nil {
		t.Fatal(err)
	}
	if h.Range != "1h" || h.StepSec != 60 || h.Slots != 60 {
		t.Fatalf("meta = %+v", h)
	}
	if _, hasEvents := h.Counts["events"]; hasEvents {
		t.Fatal("forbidden events leaked")
	}
	if got := h.Counts["pods"]; len(got) == 0 || *got[len(got)-1] != (pulses.Pair{6, 1}) {
		t.Fatalf("pods = %+v, want [6 1]", got)
	}
	if got := h.Counts["persistentvolumes"]; len(got) == 0 || *got[len(got)-1] != (pulses.Pair{2, 0}) {
		t.Fatalf("pv = %+v, want [2 0]", got)
	}
	if h.Usage == nil || len(h.Usage.CPU) == 0 || *h.Usage.CPU[len(h.Usage.CPU)-1] != 25 {
		t.Fatalf("usage = %+v", h.Usage)
	}

	// Specific allowed namespace
	w = e.do("GET", "/api/pulses/history?ns=app&range=6h", "", false)
	if w.Code != http.StatusOK {
		t.Fatalf("app ns: %d %s", w.Code, w.Body)
	}
	h = pulses.History{}
	_ = json.Unmarshal(w.Body.Bytes(), &h)
	if got := h.Counts["pods"]; len(got) == 0 || *got[len(got)-1] != (pulses.Pair{6, 1}) {
		t.Fatalf("app pods = %+v", got)
	}

	// Timeout / cancelled context on pulsesAccess.Get -> 504
	req := httptest.NewRequest("GET", "http://127.0.0.1:8080/api/pulses/history?ns=other&range=24h", nil)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	rec := httptest.NewRecorder()
	e.s.Handler().ServeHTTP(rec, req.WithContext(ctx))
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("cancelled ctx: %d %s", rec.Code, rec.Body)
	}
}

func TestPulsesHistoryNamespaceScopedAndClientError(t *testing.T) {
	api := newPulsesSSARServer(t, func(_, resource, ns string) bool {
		if resource == "persistentvolumes" {
			return true
		}
		return resource == "pods" && ns == "app"
	})
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	e := newEnvFor(t, api.URL, false, &writeAuth{id: &id}, "--protected-namespaces=k9w")
	e.s.pulses = seedPulsesStore()

	// Grant > maxPulsesScopeNS namespaces to also cover truncation cap
	nss := []string{"app", "k9w"}
	for i := range maxPulsesScopeNS + 2 {
		nss = append(nss, fmt.Sprintf("team-%d", i))
	}
	if _, err := e.s.clusters.SetAccess(context.Background(), "default", []clusters.AccessEntry{nsEntry("user", "alice", "viewer", nss...)}); err != nil {
		t.Fatal(err)
	}

	// Specific namespace outside grant -> 403
	if w := e.do("GET", "/api/pulses/history?ns=other", "", false); w.Code != http.StatusForbidden {
		t.Fatalf("outside grant: %d %s", w.Code, w.Body)
	}

	// All namespaces (_) -> scoped to allowed visible namespaces only
	w := e.do("GET", "/api/pulses/history?ns=_", "", false)
	if w.Code != http.StatusOK {
		t.Fatalf("scoped all: %d %s", w.Code, w.Body)
	}
	var h pulses.History
	_ = json.Unmarshal(w.Body.Bytes(), &h)
	if got := h.Counts["pods"]; len(got) == 0 || *got[len(got)-1] != (pulses.Pair{6, 1}) {
		t.Fatalf("scoped pods = %+v", got)
	}
	if got := h.Counts["persistentvolumes"]; len(got) == 0 || *got[len(got)-1] != (pulses.Pair{2, 0}) {
		t.Fatalf("scoped pv = %+v", got)
	}
	if h.Usage != nil {
		t.Fatalf("usage should be omitted without node metrics RBAC, got %+v", h.Usage)
	}

	// Client error branch (unusable identity with no groups -> s.client returns error)
	badID := kube.Identity{Username: "alice", Groups: nil}
	eBad := newEnvFor(t, api.URL, false, &writeAuth{id: &badID})
	eBad.s.pulses = seedPulsesStore()
	// Make primary factory reject identity by closing or invalidating: use dev=false with empty groups -> forbidden/client err
	w = eBad.do("GET", "/api/pulses/history", "", false)
	if w.Code != http.StatusForbidden {
		t.Fatalf("no access: %d", w.Code)
	}
}

func TestPulsesHistoryClientFactoryError(t *testing.T) {
	// Exercise s.client failure inside handlePulsesHistory by giving a disallowed group.
	api := newPulsesSSARServer(t, func(_, _, _ string) bool { return true })
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	e := newEnvFor(t, api.URL, false, &writeAuth{id: &id})
	e.s.pulses = seedPulsesStore()
	// Call handlePulsesHistory directly with an identity whose group is not in the factory allowlist.
	req := httptest.NewRequest("GET", "/api/pulses/history", nil)
	req = req.WithContext(context.WithValue(req.Context(), scopeKey{}, scope{
		factory: e.s.kube,
		grant:   clusters.Grant{All: true},
	}))
	rec := httptest.NewRecorder()
	e.s.handlePulsesHistory(rec, req, kube.Identity{Username: "alice", Groups: []string{"not-allowed"}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("client err: %d %s", rec.Code, rec.Body)
	}
}
