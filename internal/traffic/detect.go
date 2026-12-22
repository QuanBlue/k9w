package traffic

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/promcache"
)

// ErrNoSource indicates that the cluster has no Prometheus-compatible metrics source.
var ErrNoSource = errors.New("traffic: no metrics source configured")

// Fixed detection query templates. No user input enters PromQL.
const (
	detectOTelExpr       = `count(traces_service_graph_request_total)`
	detectOTelLabelsExpr = `count(traces_service_graph_request_total{client_k8s_namespace_name!=""}) or count(traces_service_graph_request_total{server_k8s_namespace_name!=""})`
	detectOBIExpr        = `count(obi_network_flow_bytes_total)`
	detectOBILabelsExpr  = `count(obi_network_flow_bytes_total{k8s_src_namespace!=""}) or count(obi_network_flow_bytes_total{k8s_dst_namespace!=""})`

	detectCacheTTL = 30 * time.Second
	detectTimeout  = 10 * time.Second
)

// Detection reports which traffic metrics exist in a Prometheus source.
type Detection struct {
	OTel   bool   `json:"otel"`
	OBI    bool   `json:"obi"`
	Labels bool   `json:"labels"`
	Error  string `json:"error,omitempty"`
}

type detectFull struct {
	Detection
	otelLabels bool
	obiLabels  bool
}

func hasPositiveSample(samples []promcache.Sample) bool {
	for _, s := range samples {
		if validRate(s.Value) && s.Value > 0 {
			return true
		}
	}
	return false
}

// Detect probes q for OpenTelemetry service graph metrics, OBI network flow
// metrics, and Kubernetes namespace labels.
func Detect(ctx context.Context, q promcache.Query) (Detection, error) {
	f, err := detectInternal(ctx, nil, "", q)
	return f.Detection, err
}

// DetectCached is Detect backed by col with a 30 s cache TTL.
func DetectCached(ctx context.Context, col *promcache.Collector, scope string, q promcache.Query) (Detection, error) {
	f, err := detectInternal(ctx, col, scope, q)
	return f.Detection, err
}

// DetectCluster is a helper for admin routes: it probes q with a bounded timeout
// and records any query error in Detection.Error rather than failing the caller.
// Returns nil when q is nil (no metrics source configured).
func DetectCluster(ctx context.Context, q promcache.Query) *Detection {
	if q == nil {
		return nil
	}
	dctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	d, err := Detect(dctx, q)
	if err != nil {
		d.Error = err.Error()
	}
	return &d
}

func detectInternal(ctx context.Context, col *promcache.Collector, scope string, q promcache.Query) (detectFull, error) {
	if q == nil {
		return detectFull{}, ErrNoSource
	}
	run := func(expr string) ([]promcache.Sample, error) {
		if col != nil {
			return col.Do(ctx, scope, q, expr, detectCacheTTL)
		}
		return q(ctx, expr)
	}
	exprs := [4]string{detectOTelExpr, detectOTelLabelsExpr, detectOBIExpr, detectOBILabelsExpr}
	var results [4][]promcache.Sample
	var errs [4]error
	var wg sync.WaitGroup
	for i, expr := range exprs {
		wg.Add(1)
		go func(idx int, e string) {
			defer wg.Done()
			results[idx], errs[idx] = run(e)
		}(i, expr)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return detectFull{}, err
		}
	}
	otel := hasPositiveSample(results[0])
	otelLbl := hasPositiveSample(results[1])
	obi := hasPositiveSample(results[2])
	obiLbl := hasPositiveSample(results[3])
	return detectFull{
		Detection: Detection{
			OTel:   otel,
			OBI:    obi,
			Labels: otelLbl || obiLbl,
		},
		otelLabels: otelLbl,
		obiLabels:  obiLbl,
	}, nil
}

// planSources decides which adapters to run for mode given detection d.
// Returns useOTel, useOBI, and if neither can run, a Code and actionable message.
func planSources(mode SourceMode, d detectFull) (useOTel, useOBI bool, code Code, msg string) {
	switch mode {
	case ModeOTel:
		if !d.OTel {
			return false, false, CodeNoSeries, "No OpenTelemetry service graph metrics (traces_service_graph_request_total) were found in the metrics source. Configure the Collector service_graph connector and scrape it from Prometheus (see :guide)."
		}
		if !d.otelLabels {
			return false, false, CodeNoLabels, "OpenTelemetry service graph metrics are missing Kubernetes namespace labels. Enable the k8s_attributes processor and add k8s.* dimensions to the service_graph connector (see :guide)."
		}
		return true, false, "", ""
	case ModeOBI:
		if !d.OBI {
			return false, false, CodeNoSeries, "No OBI network flow metrics (obi_network_flow_bytes_total) were found in the metrics source. Enable trafficMap.obi.enabled in Helm and scrape OBI from Prometheus (see :guide)."
		}
		if !d.obiLabels {
			return false, false, CodeNoLabels, "OBI network flow metrics are missing Kubernetes namespace labels. Enable Kubernetes attributes in OBI (see :guide)."
		}
		return false, true, "", ""
	default:
		if !d.OTel && !d.OBI {
			return false, false, CodeNoSeries, "No service graph or network flow metrics were found in the metrics source. Enable the OpenTelemetry Collector service_graph connector or OBI DaemonSet and scrape it from Prometheus (see :guide)."
		}
		useOTel = d.OTel && d.otelLabels
		useOBI = d.OBI && d.obiLabels
		if !useOTel && !useOBI {
			return false, false, CodeNoLabels, "Traffic metrics are missing Kubernetes namespace labels. Enable the k8s_attributes processor on the Collector or Kubernetes attributes on OBI (see :guide)."
		}
		return useOTel, useOBI, "", ""
	}
}

func activeSource(useOTel, useOBI bool) Source {
	switch {
	case useOTel && useOBI:
		return SourceOTelOBI
	case useOTel:
		return SourceOTel
	case useOBI:
		return SourceOBI
	default:
		return ""
	}
}
