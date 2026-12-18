package alerts

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestRolloutStuck(t *testing.T) {
	detail := strings.Repeat("deployment exceeded the progress deadline. ", 10)
	for _, tc := range []struct {
		name        string
		change      func(*appsv1.Deployment, *Rule)
		both        bool
		forbidden   bool
		wantRollout bool
	}{
		{name: "deadline exceeded", wantRollout: true},
		{name: "workload rule shares list", both: true, wantRollout: true},
		{name: "other reason", change: func(d *appsv1.Deployment, _ *Rule) { d.Status.Conditions[0].Reason = "ReplicaSetUpdated" }},
		{name: "progressing", change: func(d *appsv1.Deployment, _ *Rule) { d.Status.Conditions[0].Status = corev1.ConditionTrue }},
		{name: "stale generation", change: func(d *appsv1.Deployment, _ *Rule) { d.Generation++ }},
		{name: "paused", change: func(d *appsv1.Deployment, _ *Rule) { d.Spec.Paused = true }},
		{name: "excluded", change: func(_ *appsv1.Deployment, r *Rule) { r.Include, r.Exclude = []string{"prod"}, []string{"prod"} }},
		{name: "forbidden", both: true, forbidden: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Namespace: "prod", Name: "web", Generation: 2},
				Status: appsv1.DeploymentStatus{ObservedGeneration: 2, Conditions: []appsv1.DeploymentCondition{{
					Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse,
					Reason: "ProgressDeadlineExceeded", Message: detail,
				}}},
			}
			rule := Rule{Enabled: true}
			if tc.change != nil {
				tc.change(d, &rule)
			}
			cs := fake.NewClientset(d)
			if tc.forbidden {
				forbidAlertList(cs, "apps", "deployments")
			}
			st := Settings{Rules: map[string]Rule{
				KindRolloutStuck: rule, KindWorkloadUnavailable: {Enabled: tc.both, Threshold: 10},
			}}
			found, failed := (checker{cs: cs}).collect(t.Context(), st)
			rollout, workload := 0, 0
			for _, f := range found {
				switch f.Kind {
				case KindRolloutStuck:
					rollout++
					if f.Detail != clipRunes(detail, 200) || f.Wait != 0 {
						t.Errorf("rollout finding = %+v", f)
					}
				case KindWorkloadUnavailable:
					workload++
				}
			}
			wantWorkload := tc.both && !tc.forbidden
			if (rollout == 1) != tc.wantRollout || (workload == 1) != wantWorkload {
				t.Errorf("findings = %+v", found)
			}
			if tc.forbidden && (!strings.Contains(failed[KindRolloutStuck], "may not list") || failed[KindRolloutStuck] != failed[KindWorkloadUnavailable]) ||
				!tc.forbidden && len(failed) != 0 {
				t.Errorf("rule errors = %v", failed)
			}
			lists := 0
			for _, a := range cs.Actions() {
				if a.Matches("list", "deployments") {
					lists++
				} else if !tc.both {
					t.Errorf("rollout rule listed %s", a.GetResource().Resource)
				}
			}
			if lists != 1 {
				t.Errorf("Deployment lists = %d", lists)
			}
		})
	}
}

func forbidAlertList(cs *fake.Clientset, group, resource string) {
	cs.PrependReactor("list", resource, func(k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: group, Resource: resource}, "", errors.New("denied"))
	})
}

func TestServiceWithoutEndpoints(t *testing.T) {
	ready, unready := true, false
	meta := metav1.ObjectMeta{Namespace: "prod", Name: "web", UID: "service-uid"}
	makeSlice := func(name string, conditions []*bool) *discoveryv1.EndpointSlice {
		s := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{
			Namespace: "prod", Name: name, Labels: map[string]string{discoveryv1.LabelServiceName: "web"},
		}}
		for _, cond := range conditions {
			s.Endpoints = append(s.Endpoints, discoveryv1.Endpoint{Conditions: discoveryv1.EndpointConditions{Ready: cond}})
		}
		return s
	}
	for _, tc := range []struct {
		name      string
		slices    [][]*bool
		kind      corev1.ServiceType
		noSel     bool
		exclude   bool
		forbidden string
		detail    string
	}{
		{name: "no matching pods", detail: "no pods match the selector"},
		{name: "all endpoints unready", slices: [][]*bool{{&unready}, {&unready, &unready}}, detail: "0 ready of 3"},
		{name: "ready in another slice", slices: [][]*bool{{&unready}, {&ready}}},
		{name: "readiness unset", slices: [][]*bool{{nil}}},
		{name: "external name", kind: corev1.ServiceTypeExternalName},
		{name: "selectorless", noSel: true},
		{name: "excluded namespace", exclude: true},
		{name: "service forbidden", forbidden: "services"},
		{name: "slice forbidden", forbidden: "endpointslices"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &corev1.Service{ObjectMeta: meta, Spec: corev1.ServiceSpec{Type: tc.kind}}
			if !tc.noSel {
				svc.Spec.Selector = map[string]string{"app": "web"}
			}
			otherSlice := makeSlice("other", []*bool{&ready})
			otherSlice.Namespace = "other"
			objects := []k8sruntime.Object{svc, otherSlice}
			for i, slice := range tc.slices {
				objects = append(objects, makeSlice(string(rune('a'+i)), slice))
			}
			cs := fake.NewClientset(objects...)
			if tc.forbidden != "" {
				forbidAlertList(cs, "", tc.forbidden)
			}
			r := Rule{Enabled: true, Threshold: 5, Include: []string{"prod"}}
			if tc.exclude {
				r.Exclude = []string{"prod"}
			}
			settings := Settings{Rules: map[string]Rule{KindServiceNoEndpoints: r}}
			found, failed := (checker{cs: cs}).collect(t.Context(), settings)
			if tc.detail == "" {
				if len(found) != 0 {
					t.Errorf("unexpected findings: %+v", found)
				}
			} else if len(found) != 1 || found[0].Detail != tc.detail || found[0].Wait != 5*time.Minute || !strings.Contains(found[0].Instance, string(meta.UID)) {
				t.Errorf("findings = %+v", found)
			} else {
				now := time.Now()
				s := Service{now: func() time.Time { return now }}
				var rt runtime
				s.reconcile(&rt, settings, found, failed, nil)
				now = now.Add(4 * time.Minute)
				s.reconcile(&rt, settings, found, failed, nil)
				if len(rt.Open) != 0 {
					t.Errorf("opened below threshold: %+v", rt.Open)
				}
				now = now.Add(time.Minute)
				s.reconcile(&rt, settings, found, failed, nil)
				if len(rt.Open) != 1 {
					t.Errorf("did not open at the threshold: %+v", rt.Open)
				}
			}
			if tc.forbidden == "" && len(failed) != 0 || tc.forbidden != "" && !strings.Contains(failed[KindServiceNoEndpoints], "may not list") {
				t.Errorf("rule errors = %v", failed)
			}
		})
	}
}

func TestDiskFillForecast(t *testing.T) {
	samples := func(labels map[string]string, hours, used, rate float64) []rightsizing.Sample {
		var samples []rightsizing.Sample
		for stat, value := range map[string]float64{"hours": hours, "used": used, "rate": rate} {
			l := maps.Clone(labels)
			l["k9w_forecast_stat"] = stat
			samples = append(samples, rightsizing.Sample{Labels: l, Value: value})
		}
		return samples
	}
	pvc := map[string]string{"namespace": "prod", "persistentvolumeclaim": "data"}
	node := map[string]string{"instance": "10.0.0.8:9100", "device": "sda", "mountpoint": "/"}
	for _, tc := range []struct {
		name        string
		hours, rate float64
		filtered    bool
		pvcUsage    Rule
		nodes       bool
		noSource    bool
		queryError  bool
		overflow    bool
		detail      string
		failure     string
	}{
		{name: "PVC fills within threshold", hours: 7, rate: 3, detail: "full in ~7 h (82% used, +3%/h)"},
		{name: "PVC fills outside threshold", hours: 25, rate: 3},
		{name: "flat trend", hours: 7},
		{name: "excluded namespace", hours: 7, rate: 3, filtered: true},
		{name: "duplicate PVC usage alert", hours: 7, rate: 3, pvcUsage: Rule{Enabled: true, Threshold: 80}},
		{name: "usage rule excludes PVC", hours: 7, rate: 3, pvcUsage: Rule{Enabled: true, Threshold: 80, Exclude: []string{"prod"}}, detail: "full in ~7 h (82% used, +3%/h)"},
		{name: "node still in scope", hours: 7, rate: 3, filtered: true, nodes: true, detail: "/: full in ~4 h (90% used, +2.5%/h)"},
		{name: "query fails", queryError: true, failure: "metrics server did not answer"},
		{name: "too many results", overflow: true, failure: "too many filesystem forecasts"},
		{name: "no source", noSource: true, failure: forecastNeedsMetrics},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Rule{Enabled: true, Threshold: 24}
			if tc.filtered {
				r.Include, r.Exclude = []string{"prod"}, []string{"prod"}
			}
			q := func(ctx context.Context, expr string) ([]rightsizing.Sample, error) {
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > forecastTimeout {
					t.Error("forecast query has no timeout")
				}
				for _, part := range []string{"predict_linear(", "[6h]", "deriv(", "bottomk(501,", "<= 24"} {
					if !strings.Contains(expr, part) {
						t.Errorf("query is missing %q: %s", part, expr)
					}
				}
				switch {
				case strings.Contains(expr, "kubelet_volume_stats_available_bytes"):
					if tc.overflow {
						tooMany := make([]rightsizing.Sample, forecastMaxSeries+1)
						for i := range tooMany {
							tooMany[i] = rightsizing.Sample{Labels: map[string]string{"k9w_forecast_stat": "hours"}, Value: 7}
						}
						return tooMany, nil
					}
					return samples(pvc, tc.hours, 82, tc.rate), nil
				case strings.Contains(expr, "node_filesystem_avail_bytes"):
					if tc.queryError {
						return nil, errors.New("metrics server did not answer")
					}
					if tc.nodes {
						other := maps.Clone(node)
						other["mountpoint"] = "/data"
						out := append(samples(node, 4, 90, 2.5), samples(other, 10, 80, 2)...)
						return append(out, rightsizing.Sample{Labels: map[string]string{
							"k9w_forecast_stat": "nodename", "instance": node["instance"], "nodename": "worker-1",
						}, Value: 1}), nil
					}
					return nil, nil
				default:
					t.Fatalf("unexpected query: %s", expr)
					return nil, nil
				}
			}
			c := checker{cs: fake.NewClientset(), metrics: q}
			if tc.noSource {
				c.metrics = nil
			}
			found, failed := c.collect(t.Context(), Settings{Rules: map[string]Rule{KindDiskFillForecast: r, KindPVCUsage: tc.pvcUsage}})
			var forecasts []Finding
			for _, f := range found {
				if f.Kind == KindDiskFillForecast {
					forecasts = append(forecasts, f)
				}
			}
			if tc.detail == "" {
				if len(forecasts) != 0 {
					t.Errorf("unexpected findings = %+v", forecasts)
				}
			} else if len(forecasts) != 1 || forecasts[0].Detail != tc.detail {
				t.Errorf("findings = %+v", forecasts)
			} else if tc.nodes && (forecasts[0].Namespace != "" || forecasts[0].Name != "worker-1") {
				t.Errorf("node finding = %+v", forecasts[0])
			}
			if got := failed[KindDiskFillForecast]; tc.failure == "" && got != "" || tc.failure != "" && !strings.Contains(got, tc.failure) {
				t.Errorf("forecast error = %q, want %q", got, tc.failure)
			}
		})
	}
}

func TestForecastDefaultFollowsClusterMetrics(t *testing.T) {
	configured := false
	s, err := New(Options{
		Backend: store.NewMemoryBackend(),
		ForecastMetrics: func(cluster string) (rightsizing.Query, error) {
			if configured && (cluster == "prod" || cluster == "opt-out") {
				return func(context.Context, string) ([]rightsizing.Sample, error) { return nil, nil }, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.Settings(t.Context(), "prod")
	if err != nil || st.Rules[KindDiskFillForecast].Enabled || st.Rules[KindDiskFillForecast].Threshold != 24 {
		t.Fatalf("default without metrics = %+v, %v", st, err)
	}
	st.MaxPerHour++
	if _, err := s.PutSettingsKeepDelivery(t.Context(), "prod", st); err != nil {
		t.Fatal(err)
	}
	v, err := s.View(t.Context(), "prod")
	if err != nil || v.ForecastMetricsConfigured || v.Status.RuleErrors[KindDiskFillForecast] != forecastNeedsMetrics {
		t.Fatalf("view without metrics = %+v, %v", v, err)
	}
	off, err := s.Settings(t.Context(), "opt-out")
	if err != nil {
		t.Fatal(err)
	}
	off = off.WithRuleOverrides(map[string]Rule{KindDiskFillForecast: {Enabled: false, Threshold: 24}})
	if _, err := s.PutSettings(t.Context(), "opt-out", off); err != nil {
		t.Fatal(err)
	}
	configured = true
	st, err = s.Settings(t.Context(), "prod")
	if err != nil || !st.Rules[KindDiskFillForecast].Enabled {
		t.Fatalf("default with metrics = %+v, %v", st, err)
	}
	off, err = s.Settings(t.Context(), "opt-out")
	if err != nil || off.Rules[KindDiskFillForecast].Enabled {
		t.Fatalf("explicit override before metrics were configured = %+v, %v", off, err)
	}
	st.Rules[KindDiskFillForecast] = Rule{Enabled: false, Threshold: 24}
	if saved, err := s.PutSettings(t.Context(), "prod", st); err != nil || saved.Rules[KindDiskFillForecast].Enabled {
		t.Fatalf("explicit override = %+v, %v", saved, err)
	}
}

func TestForecastQueriesRespectClusterFilter(t *testing.T) {
	filter, err := ai.ParsePromFilter(`cluster="prod"`)
	if err != nil {
		t.Fatal(err)
	}
	for _, metrics := range []forecastMetrics{pvcForecastMetrics, nodeForecastMetrics} {
		scoped, err := ai.InjectPromFilter(metrics.query(24), filter)
		if err != nil {
			t.Fatalf("scope forecast query: %v", err)
		}
		if strings.Count(scoped, `cluster="prod"`) < 5 {
			t.Errorf("forecast series are not scoped: %s", scoped)
		}
	}
}
