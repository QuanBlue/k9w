package kube

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/client-go/rest"
)

func TestRightSizingReads(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/metrics.k8s.io/v1beta1/pods":
			io.WriteString(w, `{"items":[{"metadata":{"name":"p","namespace":"ns"},"containers":[{"name":"a","usage":{"cpu":"250m","memory":"1Mi"}},{"name":"b","usage":{"cpu":"1","memory":"2Mi"}}]}]}`)
		case "/api/v1/pods":
			if !strings.Contains(r.Header.Get("Accept"), "PartialObjectMetadataList") {
				t.Errorf("accept %q: whole pods are not needed", r.Header.Get("Accept"))
			}
			io.WriteString(w, `{"items":[
				{"metadata":{"name":"web-1","namespace":"ns","labels":{"pod-template-hash":"7d9f"},"ownerReferences":[{"kind":"ReplicaSet","name":"web-7d9f","controller":true}]}},
				{"metadata":{"name":"db-0","namespace":"ns","ownerReferences":[{"kind":"StatefulSet","name":"db","controller":true}]}},
				{"metadata":{"name":"ag-x","namespace":"ns","ownerReferences":[{"kind":"DaemonSet","name":"ag","controller":true}]}},
				{"metadata":{"name":"rs-x","namespace":"ns","ownerReferences":[{"kind":"ReplicaSet","name":"bare","controller":true}]}},
				{"metadata":{"name":"job-x","namespace":"ns","ownerReferences":[{"kind":"Job","name":"j","controller":true}]}},
				{"metadata":{"name":"alone","namespace":"ns"}}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	u, err := c.ContainerMetrics(context.Background())
	if err != nil || len(u) != 2 || u[0] != (ContainerUsage{"ns", "p", "a", Usage{CPU: 250, Mem: 1 << 20}}) {
		t.Fatalf("%+v %v", u, err)
	}
	w, err := c.PodWorkloads(context.Background())
	if err != nil || len(w) != 3 || w["ns/web-1"] != (Workload{"Deployment", "web"}) || w["ns/db-0"] != (Workload{"StatefulSet", "db"}) || w["ns/ag-x"] != (Workload{"DaemonSet", "ag"}) {
		t.Fatalf("%+v %v", w, err)
	}
}

func TestResourcesPatch(t *testing.T) {
	obj := Object{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
		"containers": []any{map[string]any{"name": "a"}, map[string]any{"name": "b", "resources": map[string]any{
			"requests": map[string]any{"cpu": "1", "ephemeral-storage": "1Gi"}, "limits": map[string]any{"memory": "1Gi"}}}},
		"initContainers": []any{map[string]any{"name": "side"}},
	}}}}
	p, err := ResourcesPatch(obj, []ResourceChange{{Name: "b", Requests: map[string]string{"cpu": "10m"}}, {Name: "side", Init: true, Limits: map[string]string{"memory": "32Mi"}}})
	want := `[{"op":"test","path":"/spec/template/spec/containers/1/name","value":"b"},` +
		`{"op":"add","path":"/spec/template/spec/containers/1/resources","value":{"limits":{"memory":"1Gi"},"requests":{"cpu":"10m","ephemeral-storage":"1Gi"}}},` +
		`{"op":"test","path":"/spec/template/spec/initContainers/0/name","value":"side"},` +
		`{"op":"add","path":"/spec/template/spec/initContainers/0/resources","value":{"limits":{"memory":"32Mi"}}}]`
	if err != nil || string(p) != want {
		t.Fatalf("%s %v", p, err)
	}
	// The object itself is not changed.
	if obj["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[1].(map[string]any)["resources"].(map[string]any)["requests"].(map[string]any)["cpu"] != "1" {
		t.Error("the object was changed")
	}
	for _, o := range []Object{obj, {}} {
		if _, err := ResourcesPatch(o, []ResourceChange{{Name: "nope"}}); !errors.Is(err, ErrUnknownContainer) {
			t.Error(err)
		}
	}
	if _, err := ResourcesPatch(obj, nil); err == nil {
		t.Error("no changes")
	}
}
