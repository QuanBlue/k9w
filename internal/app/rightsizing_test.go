package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/rightsizing"
)

func TestSampleCluster(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/metrics.k8s.io/v1beta1/pods":
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"db-0","namespace":"ns"},"containers":[{"name":"c","usage":{"cpu":"5m","memory":"1Mi"}}]},
				{"metadata":{"name":"job","namespace":"ns"},"containers":[{"name":"c","usage":{"cpu":"5m","memory":"1Mi"}}]}]}`)
		case "/api/v1/pods":
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"db-0","namespace":"ns","ownerReferences":[{"kind":"StatefulSet","name":"db","controller":true}]}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	got, err := sampleCluster(f)(context.Background())
	want := rightsizing.PodSample{Key: rightsizing.Key{Namespace: "ns", Kind: "StatefulSet", Name: "db", Container: "c"}, CPU: 5, Mem: 1 << 20}
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("%+v %v", got, err)
	}
	if promSource(nil) != nil || rightSizingText(nil) != nil {
		t.Error("without the assistant or the feature there is nothing to give")
	}
}
