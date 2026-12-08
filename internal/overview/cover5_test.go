package overview

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestComputeHiddenWorkloadAndPartialPods(t *testing.T) {
	f := fixture()
	f.objs["deployments"] = []string{
		`{"metadata":{"name":"secret-app","namespace":"hidden-ns"},"spec":{"replicas":1},"status":{"readyReplicas":0}}`,
	}
	r := &pagedReader{
		fakeReader: fakeReader{objs: f.objs, denied: map[string]bool{}},
		listPages: map[string]func(cont string) (*kube.RawList, error){
			"pods": func(cont string) (*kube.RawList, error) {
				return &kube.RawList{
					Continue: "more",
					Items:    []json.RawMessage{json.RawMessage(`{"metadata":{"name":"p","namespace":"default"},"status":{"phase":"Running"}}`)},
				}, nil
			},
		},
	}
	rep := Compute(context.Background(), r, Options{
		Now:  func() time.Time { return now },
		Hide: func(ns, _ string) bool { return ns == "hidden-ns" },
	})
	for _, it := range rep.Attention {
		if it.Namespace == "hidden-ns" {
			t.Fatalf("hidden workload leaked into attention: %+v", it)
		}
	}
	hasPodNote := false
	for _, n := range rep.Notes {
		if strings.Contains(n, "pods") {
			hasPodNote = true
		}
	}
	if !hasPodNote {
		t.Fatalf("expected truncated pods note, got %v", rep.Notes)
	}
}
