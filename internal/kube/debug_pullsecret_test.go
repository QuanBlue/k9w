package kube

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

// A node debug pod names the registry Secrets of its namespace and those of the
// default ServiceAccount: a Secret that only exists in the namespace is not
// used by Kubernetes unless the pod (or its ServiceAccount) names it.
func TestCreateNodeDebugPodUsesNamespacePullSecrets(t *testing.T) {
	var mu sync.Mutex
	var created corev1.Pod
	var selectors []string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/dbg/secrets":
			sel := r.URL.Query().Get("fieldSelector")
			mu.Lock()
			selectors = append(selectors, sel)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch sel {
			case "type=kubernetes.io/dockerconfigjson":
				_, _ = io.WriteString(w, `{"kind":"PartialObjectMetadataList","apiVersion":"meta.k8s.io/v1","items":[{"metadata":{"name":"regcred"}},{"metadata":{"name":"cr1-pull"}}]}`)
			default:
				_, _ = io.WriteString(w, `{"kind":"PartialObjectMetadataList","apiVersion":"meta.k8s.io/v1","items":[]}`)
			}
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/dbg/serviceaccounts/default":
			_, _ = io.WriteString(w, `{"metadata":{"name":"default"},"imagePullSecrets":[{"name":"regcred"},{"name":"sa-only"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/namespaces/dbg/pods":
			mu.Lock()
			_ = json.NewDecoder(r.Body).Decode(&created)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	})
	c := testClient(t, h)
	if _, _, err := c.CreateNodeDebugPod(t.Context(), "dbg", "master4", NodeOptions{Image: "cr1.example/busybox:1.36", Profile: "general", PodName: "p", ContainerName: "c"}); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range created.Spec.ImagePullSecrets {
		names = append(names, s.Name)
	}
	if want := []string{"cr1-pull", "regcred", "sa-only"}; !slices.Equal(names, want) {
		t.Fatalf("imagePullSecrets = %v, want %v", names, want)
	}
	if !slices.Contains(selectors, "type=kubernetes.io/dockerconfigjson") || !slices.Contains(selectors, "type=kubernetes.io/dockercfg") {
		t.Fatalf("secret list selectors = %v", selectors)
	}

	// Nothing readable: the pod is still created, with no pull secrets.
	c2 := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			mu.Lock()
			created = corev1.Pod{}
			_ = json.NewDecoder(r.Body).Decode(&created)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
			return
		}
		http.Error(w, `{"kind":"Status","code":403}`, http.StatusForbidden)
	}))
	if _, _, err := c2.CreateNodeDebugPod(t.Context(), "dbg", "master4", NodeOptions{Image: "busybox:1.36", Profile: "general", PodName: "p", ContainerName: "c"}); err != nil {
		t.Fatal(err)
	}
	if len(created.Spec.ImagePullSecrets) != 0 {
		t.Fatalf("unexpected pull secrets: %v", created.Spec.ImagePullSecrets)
	}
}
