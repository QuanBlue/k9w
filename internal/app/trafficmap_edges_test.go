package app

import (
	"context"
	"errors"
	"testing"

	"github.com/QuanBlue/k9w/internal/metricsrc"
)

func TestTrafficMapIsOffWithoutAConfiguration(t *testing.T) {
	var none *App
	if none.trafficMapOnCluster(nil, "") || (&App{}).trafficMapOnCluster(nil, "prod") {
		t.Fatal("on without a configuration")
	}
}

func TestTrafficDetectionProbesTheClustersSource(t *testing.T) {
	ctx := context.Background()
	if _, err := (&App{}).detectTraffic(ctx, "default"); !errors.Is(err, metricsrc.ErrNoSource) {
		t.Fatalf("before the server exists: %v", err)
	}
	e := newClusterEnv(t, "--ai-allow-cidrs=127.0.0.0/8")
	if _, err := e.app.detectTraffic(ctx, "default"); !errors.Is(err, metricsrc.ErrNoSource) {
		t.Fatalf("without a source: %v", err)
	}
	prom := newFakeProm(t)
	if _, err := e.app.sources.Put(ctx, "default", metricsrc.PutInput{Config: metricsrc.Config{Kind: metricsrc.KindPrometheus, URL: prom.srv.URL}}, "root"); err != nil {
		t.Fatal(err)
	}
	det, err := e.app.detectTraffic(ctx, "default")
	if err != nil || det == nil || det.Error != "" {
		t.Fatalf("%+v %v", det, err)
	}
	if len(prom.seen()) == 0 {
		t.Fatal("the source was not asked")
	}
	if !det.OTel || !det.OBI || !det.Labels {
		t.Fatalf("a source that has series: %+v", det)
	}
}
