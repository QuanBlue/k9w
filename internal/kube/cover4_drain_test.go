package kube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// drainServer answers evictions with evict and lists the pods still present.
func drainServer(t *testing.T, evict func(w http.ResponseWriter, name string), present func() string) *Client {
	return c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/eviction") {
			parts := strings.Split(r.URL.Path, "/")
			evict(w, parts[len(parts)-2])
			return
		}
		_, _ = io.WriteString(w, `{"metadata":{},"items":[`+present()+`]}`)
	})
}

func evictPlan(names ...string) []PlanPod {
	var plan []PlanPod
	for _, n := range names {
		plan = append(plan, PlanPod{Namespace: "default", Name: n, UID: "uid-" + n, Action: PlanEvict})
	}
	return plan
}

func podsJSON(names ...string) string {
	var b []string
	for _, n := range names {
		b = append(b, fmt.Sprintf(`{"metadata":{"name":%q,"uid":"uid-%s"}}`, n, n))
	}
	return strings.Join(b, ",")
}

// A drain stopped by its caller before anything was sent leaves the pods
// pending; the default poll and retry are used when none is set.
func TestDrainStoppedAtOnce(t *testing.T) {
	c := drainServer(t, func(w http.ResponseWriter, _ string) { t.Error("an eviction was sent") }, func() string { return "" })
	res := c.Drain(context.Background(), "n1", evictPlan("a"), DrainOptions{}, func(DrainResult) {}, func() error { return errors.New("stop") })
	if len(res) != 1 || res[0].Status != DrainPending {
		t.Fatalf("%+v", res)
	}
}

// An eviction taken but a pod that has not stopped when the drain ends is
// "terminating"; one with no clear answer is "unknown"; one the API server
// cannot be reached for stays pending, reported once however often it is tried.
func TestDrainOutcomes(t *testing.T) {
	var ticks atomic.Int32
	c := drainServer(t, func(w http.ResponseWriter, name string) {
		switch name {
		case "taken":
			_, _ = io.WriteString(w, `{}`)
		case "gateway":
			w.WriteHeader(http.StatusBadGateway)
		case "conflict":
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"kind":"Status","code":409,"message":"changed"}`)
		}
	}, func() string { return podsJSON("taken", "gateway", "unreachable", "conflict") })
	inner := c.hc.Transport
	if inner == nil {
		inner = http.DefaultTransport
	}
	c.hc.Transport = rtFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "/unreachable/eviction") {
			return nil, errors.New("dial refused")
		}
		return inner.RoundTrip(r)
	})
	var reports []DrainResult
	res := c.Drain(context.Background(), "n1", evictPlan("taken", "gateway", "unreachable", "conflict"),
		DrainOptions{Poll: time.Millisecond, Retry: time.Nanosecond},
		func(r DrainResult) { reports = append(reports, r) },
		func() error {
			if ticks.Add(1) > 3 {
				return errors.New("stop")
			}
			return nil
		})
	got := map[string]string{}
	for _, r := range res {
		got[r.Name] = r.Status
	}
	if got["taken"] != DrainTerminating || got["gateway"] != DrainUnknown || got["unreachable"] != DrainPending || got["conflict"] != DrainPending {
		t.Fatalf("%+v", res)
	}
	n := 0
	for _, r := range reports {
		if r.Name == "unreachable" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("unreachable reported %d times: %+v", n, reports)
	}
}

// A drain cancelled while it sends evictions sends no more.
func TestDrainCancelledMidway(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var sent atomic.Int32
	c := drainServer(t, func(w http.ResponseWriter, _ string) {
		sent.Add(1)
		cancel()
		_, _ = io.WriteString(w, `{}`)
	}, func() string { return podsJSON("a", "b") })
	c.Drain(ctx, "n1", evictPlan("a", "b"), DrainOptions{Poll: time.Millisecond}, func(DrainResult) {}, nil)
	if n := sent.Load(); n != 1 {
		t.Fatalf("%d evictions sent", n)
	}
}

// A node with more pods than a drain handles safely is refused.
func TestPodsOnNodeTooMany(t *testing.T) {
	c := c4Client(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		page, _ := strconv.Atoi(r.URL.Query().Get("continue"))
		var items []string
		for i := range listPageSize {
			items = append(items, fmt.Sprintf(`{"metadata":{"name":"p%d-%d"}}`, page, i))
		}
		_, _ = fmt.Fprintf(w, `{"metadata":{"continue":"%d"},"items":[%s]}`, page+1, strings.Join(items, ","))
	})
	out, err := c.PodsOnNode(context.Background(), "n1")
	if err == nil || !strings.Contains(err.Error(), "too many pods") || len(out) != maxNodePods+1 {
		t.Fatalf("%d pods, %v", len(out), err)
	}
}
