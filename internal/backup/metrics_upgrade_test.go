package backup

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/store"
)

func sourcesOf(t *testing.T, env *Env, hc *http.Client) *metricsrc.Sources {
	t.Helper()
	keys, err := store.LoadOrCreateKeys(context.Background(), env.Backends[PartKeys])
	if err != nil {
		t.Fatal(err)
	}
	return metricsrc.New(metricsrc.Options{
		Backend: env.Backends[PartClusters],
		Key:     keys.AI,
		HTTP:    hc,
	})
}

// TestBackup015RestoreAndV020MetricsRecords verifies:
//  1. A backup made by v0.1.5 (metrics.cluster.* without direct/filter, legacy
//     metrics.settings.enabled, PartAI with metrics.prometheus, and no
//     metrics.rightsizing.* or ai.cluster.* entries) opens and restores cleanly.
//  2. New v0.2.0 records (metrics.cluster.* with direct/filter + sealed secret,
//     metrics.rightsizing.*, ai.cluster.*) are included in backups and survive
//     export -> restore to both local and cluster installations.
func TestBackup015RestoreAndV020MetricsRecords(t *testing.T) {
	ctx := context.Background()
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer prom.Close()

	t.Run("restore from v0.1.5 backup", func(t *testing.T) {
		src := localEnv(t)
		seed(t, src, "a")
		keys, err := store.LoadOrCreateKeys(ctx, src.Backends[PartKeys])
		if err != nil {
			t.Fatal(err)
		}
		// Write v0.1.5-shaped records directly: metrics.cluster.default (no direct/filter) + legacy metrics.settings.
		srcMetrics := sourcesOf(t, src, prom.Client())
		tok := "v015-cluster-metrics-token"
		if _, err := srcMetrics.Put(ctx, clusters.DefaultID, metricsrc.PutInput{
			Config: metricsrc.Config{Kind: metricsrc.KindPrometheus, URL: prom.URL, AuthType: metricsrc.AuthBearer},
			Secret: &tok,
		}, "admin"); err != nil {
			t.Fatal(err)
		}
		if err := srcMetrics.SetEnabled(ctx, true); err != nil {
			t.Fatal(err)
		}
		// Also seed a v0.1.5 Admin > AI Prometheus in PartAI.
		seedSvc, err := ai.NewService(ai.Options{Config: &ai.Config{}, Reader: func(kube.Identity) (ai.Reader, error) { return nil, nil }})
		if err != nil {
			t.Fatal(err)
		}
		aiStore, err := ai.NewStore(src.Backends[PartAI], keys.AI, nil)
		if err != nil {
			t.Fatal(err)
		}
		seedAdm := ai.NewAdmin(ctx, ai.AdminOptions{
			Service: seedSvc,
			Store:   aiStore,
			Groups:  func() []string { return []string{"k9w:super-admin"} },
		})
		if _, _, err := seedAdm.PutConfig(ctx, ai.ConfigDoc{
			Providers:     []ai.ProviderDoc{{ID: "p1", Type: "openai", Models: []ai.ModelConfig{{ID: "m1", Label: "M1"}}}},
			AllowedGroups: []string{"k9w:super-admin"},
			Metrics:       ai.MetricsDoc{Prometheus: &ai.PrometheusDoc{URL: prom.URL, AuthType: ai.PromAuthNone}},
		}); err != nil {
			t.Fatal(err)
		}
		seedSvc.Close()

		// Simulate v0.1.5 backup (explicitly verify no v0.2.0 keys exist in it).
		file, _ := export(t, src, ExportOptions{Version: "0.1.5"})
		b := open(t, file)
		if b.Parts[PartClusters]["ai.cluster.default"] != nil || b.Parts[PartClusters]["metrics.rightsizing.default"] != nil {
			t.Fatal("v0.1.5 backup unexpectedly has v0.2.0 keys")
		}

		dst := clusterEnv("b")
		seed(t, dst, "b")
		var s memSafety
		if _, err := Restore(ctx, b, dst, restoreOpts(t, &s, nil)); err != nil {
			t.Fatalf("Restore v0.1.5 backup: %v", err)
		}
		got := sourcesOf(t, dst, prom.Client())
		v, err := got.View(ctx, clusters.DefaultID)
		if err != nil || v.Source != "override" || v.Override == nil || v.Override.Secret != metricsrc.SecretSet || v.Override.Problem != "" {
			t.Fatalf("restored v0.1.5 metrics view = (%+v, %v)", v, err)
		}
		if on, set := got.ClusterRightSizing(clusters.DefaultID); !set || !on {
			t.Fatalf("restored v0.1.5 legacy right-sizing = (%v, %v), want (true, true)", on, set)
		}
		if p := got.ClusterAI(clusters.DefaultID); p.Mode != metricsrc.AIModeAll {
			t.Fatalf("restored v0.1.5 default ClusterAI = %+v, want all", p)
		}
		// Verify PartAI Prometheus survived restore.
		aiSnap, err := dst.Backends[PartAI].Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(aiSnap.Data["config"], &doc); err != nil || doc["metrics"] == nil {
			t.Fatalf("restored PartAI config missing v0.1.5 metrics: %s", aiSnap.Data["config"])
		}
	})

	for name, target := range map[string]func(*testing.T) *Env{
		"v0.2.0 records to local":   localEnv,
		"v0.2.0 records to cluster": func(*testing.T) *Env { return clusterEnv("b") },
	} {
		t.Run(name, func(t *testing.T) {
			src := localEnv(t)
			seed(t, src, "a")
			srcMetrics := sourcesOf(t, src, prom.Client())
			tok := "v020-direct-bearer-secret"
			if _, err := srcMetrics.Put(ctx, "remote-a", metricsrc.PutInput{
				Config: metricsrc.Config{
					URL:      prom.URL,
					Direct:   true,
					Filter:   `cluster="remote-a"`,
					AuthType: metricsrc.AuthBearer,
				},
				Secret: &tok,
			}, "admin"); err != nil {
				t.Fatal(err)
			}
			if err := srcMetrics.SetClusterRightSizing(ctx, "remote-a", true, false); err != nil {
				t.Fatal(err)
			}
			if err := srcMetrics.SetClusterRightSizing(ctx, clusters.DefaultID, false, true); err != nil {
				t.Fatal(err)
			}
			tmOn, tmOff := true, false
			tmOTel, tmOBI := metricsrc.TrafficSourceOTel, metricsrc.TrafficSourceOBI
			if err := srcMetrics.SetClusterTrafficMap(ctx, "remote-a", &tmOn, &tmOTel, false, metricsrc.TrafficSourceAuto); err != nil {
				t.Fatal(err)
			}
			if err := srcMetrics.SetClusterTrafficMap(ctx, clusters.DefaultID, &tmOff, &tmOBI, true, metricsrc.TrafficSourceAuto); err != nil {
				t.Fatal(err)
			}
			if _, err := srcMetrics.PutClusterAI(ctx, "remote-a", metricsrc.ClusterAIPolicy{
				Mode:   metricsrc.AIModeSelected,
				Models: []string{"p1/m1"},
			}, "admin"); err != nil {
				t.Fatal(err)
			}
			if _, err := srcMetrics.PutClusterAI(ctx, clusters.DefaultID, metricsrc.ClusterAIPolicy{
				Mode: metricsrc.AIModeOff,
			}, "admin"); err != nil {
				t.Fatal(err)
			}

			file, _ := export(t, src, ExportOptions{Version: "0.2.0"})
			b := open(t, file)
			for _, key := range []string{
				"metrics.cluster.remote-a",
				"metrics.rightsizing.remote-a",
				"metrics.rightsizing.default",
				"metrics.trafficmap.remote-a",
				"metrics.trafficmap.default",
				"ai.cluster.remote-a",
				"ai.cluster.default",
			} {
				if b.Parts[PartClusters][key] == nil {
					t.Fatalf("backup missing new record %q", key)
				}
			}

			dst := target(t)
			seed(t, dst, "b")
			var s memSafety
			if _, err := Restore(ctx, b, dst, restoreOpts(t, &s, nil)); err != nil {
				t.Fatalf("Restore v0.2.0 backup: %v", err)
			}
			got := sourcesOf(t, dst, prom.Client())
			v, err := got.View(ctx, "remote-a")
			if err != nil || v.Override == nil || !v.Override.Direct || v.Override.Filter != `cluster="remote-a"` || v.Override.Secret != metricsrc.SecretSet || v.Override.Problem != "" {
				t.Fatalf("restored metrics.cluster.remote-a = (%+v, %v)", v, err)
			}
			if on, set := got.ClusterRightSizing("remote-a"); !set || !on {
				t.Fatalf("restored remote-a right-sizing = (%v, %v)", on, set)
			}
			if on, set := got.ClusterRightSizing(clusters.DefaultID); !set || on {
				t.Fatalf("restored default right-sizing = (%v, %v)", on, set)
			}
			if tm := got.ClusterTrafficMap("remote-a"); tm.Enabled == nil || !*tm.Enabled || tm.Source != metricsrc.TrafficSourceOTel {
				t.Fatalf("restored remote-a traffic map = %+v", tm)
			}
			if tm := got.ClusterTrafficMap(clusters.DefaultID); tm.Enabled == nil || *tm.Enabled || tm.Source != metricsrc.TrafficSourceOBI {
				t.Fatalf("restored default traffic map = %+v", tm)
			}
			if p := got.ClusterAI("remote-a"); p.Mode != metricsrc.AIModeSelected || !slices.Equal(p.Models, []string{"p1/m1"}) {
				t.Fatalf("restored remote-a ClusterAI = %+v", p)
			}
			if p := got.ClusterAI(clusters.DefaultID); p.Mode != metricsrc.AIModeOff {
				t.Fatalf("restored default ClusterAI = %+v", p)
			}
		})
	}
}
