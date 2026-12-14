package metricsrc

import (
	"context"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/clusters"
)

// TestInput is a test of a source. Config nil tests the source the cluster uses
// now (the one set in the console, else the deployment's). With a Config, that
// one is tested, saved or not; Secret is the one typed, else the stored one of
// the same server.
type TestInput struct {
	Config *Config `json:"config,omitempty"`
	Secret string  `json:"secret,omitempty"`
}

// Has says which metrics the report needs the server has.
type Has struct {
	// Volumes: kubelet_volume_stats_used_bytes, for the volumes' use.
	Volumes bool `json:"volumes"`
	// NodeExporter: node_uname_info, for the nodes' use.
	NodeExporter bool `json:"nodeExporter"`
	// Containers: the kubelet's cadvisor metrics, for the workloads' use.
	Containers bool `json:"containers"`
	// KubeState: kube-state-metrics (kube_pod_container_status_restarts_total),
	// for restarts and OOM kills in the assistant.
	KubeState bool `json:"kubeState"`
}

// TestResult is the answer of a test. It never carries the URL or a secret.
type TestResult struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	TookMS  int64  `json:"tookMs"`
	Version string `json:"version,omitempty"`
	// Targets is how many series `up` has; Has what the report needs.
	Targets int    `json:"targets"`
	Has     Has    `json:"has"`
	Source  string `json:"source"`
}

// Test asks the server `vector(1)` (its build information first), then `up` and
// the presence of the metrics the report reads. A request that is wrong in itself
// is an ErrInvalid error; a server that answers badly is a result with the
// error text.
func (s *Sources) Test(ctx context.Context, cluster string, in TestInput) (TestResult, error) {
	if err := checkCluster(cluster); err != nil {
		return TestResult{}, err
	}
	var ep *ai.PromEndpoint
	source := "override"
	if in.Config == nil {
		var ok bool
		ep, _, ok = s.Effective(cluster)
		if !ok {
			return TestResult{}, ErrNoSource
		}
		if v, err := s.View(ctx, cluster); err == nil {
			source = v.Source
		}
	} else {
		cfg, err := in.Config.normalize()
		if err != nil {
			return TestResult{}, err
		}
		if err := checkClusterTarget(cluster, cfg); err != nil {
			return TestResult{}, err
		}
		secret := strings.TrimSpace(in.Secret)
		switch {
		case cfg.AuthType == AuthNone:
			if secret != "" {
				return TestResult{}, invalidf("secret: only for bearer or basic authentication")
			}
		case secret != "":
			if _, err := ai.CleanKey(secret); err != nil {
				return TestResult{}, invalidf("secret: %s", ai.ErrInvalidKey.Error())
			}
		default:
			// The stored secret goes only to the server it was entered for.
			data, err := s.entries(ctx)
			if err != nil {
				return TestResult{}, err
			}
			if r, derr := decode(cluster, data[entryOf(cluster)]); derr == nil && r.FP == cfg.fingerprint() {
				secret, _ = s.secret(cluster, r)
			}
			if secret == "" {
				return TestResult{Error: "no secret: type one, or save it first", Source: source}, nil
			}
		}
		var viaProxy bool
		ep, viaProxy, err = s.buildEndpoint(cluster, cfg, secret)
		if err != nil {
			if viaProxy {
				return TestResult{Error: err.Error(), Source: source}, nil
			}
			return TestResult{}, invalidf("%s", strings.TrimPrefix(err.Error(), ai.ErrPromSpec.Error()+": "))
		}
	}
	return runTest(ctx, ep, source), nil
}

func runTest(ctx context.Context, ep *ai.PromEndpoint, source string) TestResult {
	start := time.Now()
	res := TestResult{Source: source}
	t := ep.Test(ctx)
	res.Version = t.Version
	if !t.OK {
		res.Error, res.TookMS = t.Error, time.Since(start).Milliseconds()
		return res
	}
	res.OK = true
	// The rest is information: a failure of one count leaves it false.
	count := func(metric string) int {
		qctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		v, err := ep.Query(qctx, "count("+metric+")")
		if err != nil || len(v) == 0 {
			return 0
		}
		return int(v[0].Value)
	}
	res.Targets = count("up")
	res.Has = Has{
		Volumes:      count("kubelet_volume_stats_used_bytes") > 0,
		NodeExporter: count("node_uname_info") > 0,
		Containers:   count("container_memory_working_set_bytes") > 0,
		KubeState:    count("kube_pod_container_status_restarts_total") > 0,
	}
	res.TookMS = time.Since(start).Milliseconds()
	return res
}

// IsPrimary reports whether cluster is the primary one.
func IsPrimary(cluster string) bool { return cluster == "" || cluster == clusters.DefaultID }
