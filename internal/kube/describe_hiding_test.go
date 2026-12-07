package kube

import (
	"strings"
	"testing"
	"time"
)

// fakeDescribeSource returns pods of two namespaces for the node describer.
type fakeDescribeSource struct{}

func (fakeDescribeSource) get(GVR, string, string) (Object, error) { return nil, errNoSource }

func (fakeDescribeSource) list(gvr GVR, _ string, _ Selectors, fn func(Object)) error {
	if gvr != gvrPods {
		return nil
	}
	pod := func(ns, name string) Object {
		return Object{
			"apiVersion": "v1", "kind": "Pod",
			"metadata": map[string]any{"namespace": ns, "name": name},
			"spec": map[string]any{"containers": []any{map[string]any{
				"name": "c", "resources": map[string]any{"requests": map[string]any{"cpu": "250m", "memory": "64Mi"}},
			}}},
			"status": map[string]any{"phase": "Running"},
		}
	}
	fn(pod("default", "web-1"))
	fn(pod("k9w", "k9w-7d9f"))
	return nil
}

func hidingNode() Object {
	return Object{
		"apiVersion": "v1", "kind": "Node",
		"metadata": map[string]any{"name": "n1"},
		"status":   map[string]any{"addresses": []any{map[string]any{"type": "InternalIP", "address": "10.0.0.1"}}},
	}
}

func hideK9w(ns, _ string) bool { return ns == "k9w" }

func TestNodeDescribeLeavesOutThePodsOfHiddenNamespaces(t *testing.T) {
	render := func(hide func(ns, name string) bool) string {
		return renderDescribe(hidingNode(), describeOptions{now: time.Unix(0, 0), loc: time.UTC, src: fakeDescribeSource{}, hideNS: hide})
	}
	all := render(nil)
	if !strings.Contains(all, "k9w-7d9f") || !strings.Contains(all, "web-1") {
		t.Fatalf("an unfiltered describe lists both pods:\n%s", all)
	}
	got := render(hideK9w)
	if strings.Contains(got, "k9w-7d9f") {
		t.Fatalf("a pod of a protected namespace is listed:\n%s", got)
	}
	if !strings.Contains(got, "web-1") {
		t.Fatalf("a visible pod is missing:\n%s", got)
	}
	// The totals do not count what is hidden, or the difference gives it away.
	if strings.Contains(got, "500m") || !strings.Contains(got, "250m") {
		t.Fatalf("the totals count the hidden pod:\n%s", got)
	}
}

func TestVolumeDescribeHidesAClaimInAHiddenNamespace(t *testing.T) {
	pv := func(ns string) Object {
		return Object{
			"apiVersion": "v1", "kind": "PersistentVolume",
			"metadata": map[string]any{"name": "pv1"},
			"spec": map[string]any{
				"claimRef":         map[string]any{"namespace": ns, "name": "data"},
				"capacity":         map[string]any{"storage": "1Gi"},
				"hostPath":         map[string]any{"path": "/tmp"},
				"storageClassName": "standard",
			},
			"status": map[string]any{"phase": "Bound"},
		}
	}
	render := func(ns string, hide func(ns, name string) bool) string {
		return renderDescribe(pv(ns), describeOptions{now: time.Unix(0, 0), loc: time.UTC, hideNS: hide})
	}
	if got := render("k9w", nil); !strings.Contains(got, "k9w/data") {
		t.Fatalf("unfiltered:\n%s", got)
	}
	got := render("k9w", hideK9w)
	if strings.Contains(got, "k9w/data") || strings.Contains(got, "data") && strings.Contains(got, "Claim:\tk9w") || !strings.Contains(got, "<hidden>") {
		t.Fatalf("the claim of a protected namespace is shown:\n%s", got)
	}
	if got := render("default", hideK9w); !strings.Contains(got, "default/data") {
		t.Fatalf("a visible claim is hidden:\n%s", got)
	}
}
