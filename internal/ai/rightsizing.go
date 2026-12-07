package ai

// Right-sizing in the assistant: the read tool that explains the suggestions
// of one workload, and the instant query the right-sizing view asks of the
// configured Prometheus.

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strconv"

	"github.com/QuanBlue/k9w/internal/kube"
)

// ToolRightSizing is the read tool for the suggestions of one workload.
const ToolRightSizing = "rightsizing"

// RightSizingFunc writes the suggestions of a workload object the person has
// just read: the tool never reads an object the person cannot.
type RightSizingFunc func(ctx context.Context, gvr kube.GVR, obj kube.Object) (string, error)

var rightSizingKinds = map[string]kube.GVR{
	"deployment":  {Group: "apps", Version: "v1", Resource: "deployments"},
	"statefulset": {Group: "apps", Version: "v1", Resource: "statefulsets"},
	"daemonset":   {Group: "apps", Version: "v1", Resource: "daemonsets"},
}

func rightSizingDef() ToolDef {
	return ToolDef{ToolRightSizing, "CPU and memory right-sizing of one Deployment, StatefulSet or DaemonSet: per container the requests and limits, the p95 and peak of real use over the last days, the status (over, under, ok, or still collecting data) and the suggested values with the rule behind them. Use it for questions about requests, limits, wasted capacity, OOM or throttling risk. You cannot apply a suggestion; the person applies it in the Right-sizing view.",
		objSchema(prop{"kind", `"type":"string","enum":["deployment","statefulset","daemonset"]`, "The workload type."}, pNS, pName)}
}

// EnableRightSizing lets Run answer rightsizing through fn. Without it the
// tool is refused.
func (t *Toolbox) EnableRightSizing(fn RightSizingFunc) { t.rightSizing = fn }

func (t *Toolbox) rightsizing(ctx context.Context, a args) outcome {
	if t.rightSizing == nil {
		return fail("disabled", "right-sizing is not available on this server or cluster")
	}
	gvr, okk := rightSizingKinds[a.Kind]
	if !okk {
		return bad("kind", "must be deployment, statefulset or daemonset")
	}
	if a.Namespace == "" || !kube.ValidNamespace(a.Namespace) {
		return bad("namespace", "is not a valid namespace name")
	}
	if !kube.ValidName(a.Name) {
		return bad("name", "is not a valid object name")
	}
	obj, err := t.r.GetObject(ctx, gvr, a.Namespace, a.Name)
	if err != nil {
		return kerr(err, "get", gvr.Resource, scopeOf(a.Namespace, true))
	}
	text, err := t.rightSizing(ctx, gvr, obj)
	if err != nil {
		return fail("unavailable", "the usage data cannot be read right now")
	}
	return ok(text, "suggestions")
}

// withRightSizing adds the tool to defs, before ask_user.
func withRightSizing(defs []ToolDef) []ToolDef {
	out := make([]ToolDef, 0, len(defs)+1)
	for _, d := range defs {
		if d.Name == ToolAskUser {
			out = append(out, rightSizingDef())
		}
		out = append(out, d)
	}
	return out
}

// PromValue is one series of an instant query.
type PromValue struct {
	Labels map[string]string
	Value  float64
}

// PromQuery returns an instant query against the configured Prometheus, nil
// when none is configured or its client cannot be built. Its caller builds its
// own fixed queries and shows a series only for what the person listed.
func (s *Service) PromQuery() func(context.Context, string) ([]PromValue, error) {
	st := s.state()
	pc := st.cfg.Prom()
	if pc == nil {
		return nil
	}
	cl := s.promClient(st, pc)
	if cl == nil {
		return nil
	}
	return func(ctx context.Context, expr string) ([]PromValue, error) {
		v, perr := cl.query(ctx, expr)
		if perr != nil {
			return nil, perr
		}
		return v, nil
	}
}

// query runs expr at the current time and returns the vector.
func (c *promClient) query(ctx context.Context, expr string) ([]PromValue, *promError) {
	body, perr := c.do(ctx, "/api/v1/query", url.Values{"query": {expr}})
	if perr != nil {
		return nil, perr
	}
	data, perr := c.decode(body)
	if perr != nil {
		return nil, perr
	}
	var d struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Value  [2]any            `json:"value"`
		} `json:"result"`
	}
	if json.Unmarshal(data, &d) != nil || d.ResultType != "vector" {
		return nil, &promError{"protocol", "the Prometheus server did not return a vector"}
	}
	out := make([]PromValue, 0, len(d.Result))
	for _, r := range d.Result {
		s, isStr := r.Value[1].(string)
		if !isStr {
			continue
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		out = append(out, PromValue{r.Metric, f})
	}
	return out, nil
}
