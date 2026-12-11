package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// queryMetricsOnceProvider invokes query_metrics once and echoes the tool output.
type queryMetricsOnceProvider struct{}

func (queryMetricsOnceProvider) Complete(_ context.Context, req ai.Request, onText func(string)) (*ai.Response, error) {
	for _, m := range req.Messages {
		if len(m.ToolResults) > 0 {
			txt := "metrics-reply:" + m.ToolResults[0].Content
			if onText != nil {
				onText(txt)
			}
			return &ai.Response{Message: ai.Message{Role: ai.RoleAssistant, Text: txt}, Stop: ai.StopEnd}, nil
		}
	}
	return &ai.Response{
		Message: ai.Message{
			Role: ai.RoleAssistant,
			ToolCalls: []ai.ToolCall{{
				ID:    "c1",
				Name:  ai.ToolQueryMetrics,
				Input: json.RawMessage(`{"template":"raw","namespace":"","pod":"","container":"","node":"","range":"1h","promql":"up"}`),
			}},
		},
		Stop: ai.StopToolUse,
	}, nil
}

// TestUpgradeFrom015AdminAIPrometheus verifies that a Prometheus source saved
// in v0.1.5 under Admin > AI (in k9w-ai, with a sealed bearer token) continues
// working after upgrading to v0.2.0 for both right-sizing and the assistant on
// the primary cluster, survives unrelated Admin > AI saves, is shown as default
// in Admin > Clusters, can be overridden per cluster, and never leaks to remote
// clusters.
func TestUpgradeFrom015AdminAIPrometheus(t *testing.T) {
	ctx := context.Background()
	const legacyToken = "v015-prom-bearer-secret-999"
	var mu sync.Mutex
	var seenAuth []string
	legacyProm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/api/v1/query_range") {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"pod":"web-1"},"values":[[1,"1"]]}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"legacy-job"},"value":[1,"1"]}]}}`))
	}))
	defer legacyProm.Close()

	// Prepare v0.1.5 stores: keys + k9w-ai with a Prometheus saved in Admin > AI,
	// and k9w-clusters with no metrics.cluster.*, metrics.rightsizing.*, or ai.cluster.* entries.
	keysB := store.NewMemoryBackend()
	aiB := store.NewMemoryBackend()
	clustersB := store.NewMemoryBackend()

	keys, err := store.LoadOrCreateKeys(ctx, keysB)
	if err != nil {
		t.Fatal(err)
	}
	v015Doc := ai.ConfigDoc{
		Providers: []ai.ProviderDoc{{
			ID:     "p1",
			Type:   "openai",
			Models: []ai.ModelConfig{{ID: "m1", Label: "M1"}},
		}},
		AllowedGroups: []string{"k9w:super-admin"},
		Metrics: ai.MetricsDoc{
			Prometheus: &ai.PrometheusDoc{
				URL:            legacyProm.URL,
				AuthType:       ai.PromAuthBearer,
				Timeout:        "10s",
				AllowRawPromQL: true,
			},
		},
	}
	// Seed v0.1.5 Admin > AI store via ai.Admin so it writes the exact v0.1.5 format + sealed secrets.
	seedSvc, err := ai.NewService(ai.Options{
		Config:         &ai.Config{},
		Reader:         func(kube.Identity) (ai.Reader, error) { return nil, nil },
		PromHTTPClient: legacyProm.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	aiStore, err := ai.NewStore(aiB, keys.AI, nil)
	if err != nil {
		t.Fatal(err)
	}
	seedAdm := ai.NewAdmin(ctx, ai.AdminOptions{
		Service: seedSvc,
		Store:   aiStore,
		Groups:  func() []string { return []string{"k9w:super-admin", "k9w:editor", "k9w:viewer"} },
	})
	if _, _, err := seedAdm.PutConfig(ctx, v015Doc); err != nil {
		t.Fatalf("seed v0.1.5 AI config: %v", err)
	}
	if err := seedAdm.SetSharedKey(ctx, "p1", "sk-v015-provider-key"); err != nil {
		t.Fatalf("seed v0.1.5 provider key: %v", err)
	}
	if err := seedAdm.SetMetricsSecret(ctx, legacyToken); err != nil {
		t.Fatalf("seed v0.1.5 metrics secret: %v", err)
	}
	seedSvc.Close()

	// Start v0.2.0 App against the upgraded v0.1.5 stores.
	e := newEnvDeps(t, "", func(d *Deps) {
		d.KeysBackend = keysB
		d.AIBackend = aiB
		d.ClustersBackend = clustersB
		d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return queryMetricsOnceProvider{}, nil }
	}, "--feature-ai", "--rightsizing", "--ai-allow-cidrs=127.0.0.1/32")
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()

	// 1. Admin > Clusters shows the v0.1.5 Admin > AI Prometheus as the primary cluster's default (never the secret).
	vResp := root.do("GET", clustersPath+"/default/metrics", "")
	expect(t, vResp, 200, "")
	if strings.Contains(string(vResp.body), legacyToken) {
		t.Fatalf("legacy token leaked in GET metrics view: %s", vResp.body)
	}
	v := vResp.json()
	def, _ := v["default"].(map[string]any)
	if v["source"] != "default" || def["url"] != legacyProm.URL || def["authType"] != "bearer" {
		t.Fatalf("primary cluster default view = %+v", v)
	}

	// 2. Right-sizing on primary cluster queries the v0.1.5 Prometheus with its sealed bearer token.
	q, scope := e.app.sources.Query("default")
	if q == nil || !strings.HasPrefix(scope, "default#d") {
		t.Fatalf("default Query = (%v, %q), want #d fallback", q, scope)
	}
	if _, err := q(ctx, "up"); err != nil {
		t.Fatalf("right-sizing query against legacy Prometheus: %v", err)
	}
	mu.Lock()
	gotAuth := append([]string(nil), seenAuth...)
	mu.Unlock()
	if len(gotAuth) == 0 || gotAuth[len(gotAuth)-1] != "Bearer "+legacyToken {
		t.Fatalf("legacy Prometheus auth = %v, want Bearer token", gotAuth)
	}

	// 3. AI assistant on primary cluster also queries the v0.1.5 Prometheus via query_metrics.
	ws := root.mustDial()
	wsCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ws.Write(wsCtx, websocket.MessageText, []byte(`{"op":"ai","id":"u1","ai":{"kind":"ask","model":"p1/m1","text":"check metrics"}}`)); err != nil {
		t.Fatal(err)
	}
	var gotText strings.Builder
	for {
		_, data, err := ws.Read(wsCtx)
		if err != nil {
			t.Fatalf("ws read: %v", err)
		}
		var f struct {
			ID, T, Ev, Text, End, Msg string
		}
		if json.Unmarshal(data, &f) == nil && f.T == "ai" {
			switch f.Ev {
			case ai.EvText:
				gotText.WriteString(f.Text)
			case ai.EvDone:
				if f.End != ai.EndAnswer {
					t.Fatalf("AI turn end = %q (%s)", f.End, data)
				}
				goto doneAI
			}
		}
	}
doneAI:
	if !strings.Contains(gotText.String(), "pod=web-1") {
		t.Fatalf("AI query_metrics did not reach v0.1.5 Prometheus, reply = %q", gotText.String())
	}

	// 4. Test button on primary cluster works against the v0.1.5 default source.
	testRes := root.post(clustersPath+"/default/metrics/test", `{}`).json()
	if testRes["ok"] != true || testRes["source"] != "default" {
		t.Fatalf("test legacy default = %+v", testRes)
	}

	// 5. Remote cluster NEVER inherits the primary cluster's v0.1.5 Prometheus.
	remote := newFakeKube(t)
	if r := root.post(clustersPath, addBody("prod", remote.srv.URL, "")); r.status != 201 {
		t.Fatalf("add cluster: %d %s", r.status, r.body)
	}
	if rq, _ := e.app.sources.Query("prod"); rq != nil {
		t.Fatal("remote cluster inherited primary cluster's legacy Prometheus")
	}

	// 6. Saving unrelated Admin > AI settings (carrying forward doc.metrics) keeps the v0.1.5 Prometheus working.
	aiView := root.do("GET", "/api/admin/ai", "").json()
	cfgDoc, _ := aiView["config"].(map[string]any)
	cfgDoc["guard"] = "strict"
	rawCfg, _ := json.Marshal(cfgDoc)
	expect(t, root.do("PUT", "/api/admin/ai/config", string(rawCfg)), 200, "")
	qAfter, _ := e.app.sources.Query("default")
	if qAfter == nil {
		t.Fatal("legacy Prometheus lost after unrelated Admin > AI save")
	}
	if _, err := qAfter(ctx, "up"); err != nil {
		t.Fatalf("query after Admin > AI save: %v", err)
	}

	// 7. Setting an override in Admin > Clusters replaces the v0.1.5 Prometheus, and clearing falls back cleanly.
	newProm := newFakeProm(t)
	expect(t, root.do("PUT", clustersPath+"/default/metrics", `{"url":"`+newProm.srv.URL+`"}`), 200, "")
	qOver, scOver := e.app.sources.Query("default")
	if qOver == nil || !strings.HasPrefix(scOver, "default#o") {
		t.Fatalf("override scope = %q", scOver)
	}
	if _, err := qOver(ctx, "up"); err != nil {
		t.Fatal(err)
	}
	if len(newProm.seen()) == 0 {
		t.Fatal("override Prometheus was not queried")
	}
	expect(t, root.do("DELETE", clustersPath+"/default/metrics", ""), 204, "")
	if v2 := root.do("GET", clustersPath+"/default/metrics", "").json(); v2["source"] != "default" {
		t.Fatalf("after clearing override, source = %v, want default", v2["source"])
	}
}
