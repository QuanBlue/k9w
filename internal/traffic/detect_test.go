package traffic

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuanBlue/k9w/internal/promcache"
)

func TestPlanSources(t *testing.T) {
	d := func(otel, otelLbl, obi, obiLbl bool) detectFull {
		return detectFull{Detection: Detection{OTel: otel, OBI: obi}, otelLabels: otelLbl, obiLabels: obiLbl}
	}
	cases := []struct {
		name      string
		mode      SourceMode
		d         detectFull
		otel, obi bool
		code      Code
		msg       string
		source    Source
	}{
		{"otel forced, absent", ModeOTel, d(false, false, true, true), false, false, CodeNoSeries, "traces_service_graph_request_total", ""},
		{"otel forced, unlabelled", ModeOTel, d(true, false, true, true), false, false, CodeNoLabels, "k8s_attributes", ""},
		{"otel forced", ModeOTel, d(true, true, true, true), true, false, "", "", SourceOTel},
		{"obi forced, absent", ModeOBI, d(true, true, false, false), false, false, CodeNoSeries, "obi_network_flow_bytes_total", ""},
		{"obi forced, unlabelled", ModeOBI, d(true, true, true, false), false, false, CodeNoLabels, "Kubernetes attributes in OBI", ""},
		{"obi forced", ModeOBI, d(true, true, true, true), false, true, "", "", SourceOBI},
		{"auto, nothing", ModeAuto, d(false, false, false, false), false, false, CodeNoSeries, "No service graph or network flow", ""},
		{"auto, unlabelled", ModeAuto, d(true, false, true, false), false, false, CodeNoLabels, "missing Kubernetes namespace labels", ""},
		{"auto, both", ModeAuto, d(true, true, true, true), true, true, "", "", SourceOTelOBI},
	}
	for _, c := range cases {
		otel, obi, code, msg := planSources(c.mode, c.d)
		if otel != c.otel || obi != c.obi || code != c.code || !strings.Contains(msg, c.msg) || activeSource(otel, obi) != c.source {
			t.Errorf("%s: %v %v %q %q", c.name, otel, obi, code, msg)
		}
	}
}

func TestDetectCachedAsksOnce(t *testing.T) {
	var calls atomic.Int32
	q := func(context.Context, string) ([]promcache.Sample, error) {
		calls.Add(1)
		return []promcache.Sample{{Value: 1}}, nil
	}
	col := &promcache.Collector{}
	for range 2 {
		d, err := DetectCached(context.Background(), col, "c#1", q)
		if err != nil || !d.OTel || !d.OBI || !d.Labels {
			t.Fatalf("%+v %v", d, err)
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("%d queries, want one for each of the 4 expressions", calls.Load())
	}
}
