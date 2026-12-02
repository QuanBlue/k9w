package kube

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

// redirectingAPI answers every request with a redirect to another listener,
// which counts what reaches it.
func redirectingAPI(t *testing.T) (api *httptest.Server, reached *atomic.Int32) {
	t.Helper()
	reached = new(atomic.Int32)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"metadata":{},"items":[]}`))
	}))
	t.Cleanup(other.Close)
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	}))
	t.Cleanup(api.Close)
	return api, reached
}

// No client k9w builds for an API server follows a redirect: the token and
// the Impersonate-* headers would go to the new address.
func TestClientsRefuseRedirects(t *testing.T) {
	api, reached := redirectingAPI(t)
	f, err := NewImpersonatingFactory(&rest.Config{Host: api.URL, BearerToken: "secret"}, "ctx", []string{"k9w:viewer"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	id := Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	c, err := f.For(id)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if rc, err := c.Logs(ctx, "default", "p", LogOptions{}); err == nil {
		rc.Close()
		t.Error("logs: a redirect was followed")
	}
	if _, err := c.ListTable(ctx, GVR{Version: "v1", Resource: "pods"}, "default", Selectors{}, ""); err == nil {
		t.Error("list: a redirect was followed")
	}
	cs, err := f.ClientsetFor(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.CoreV1().Pods("default").List(ctx, metav1.ListOptions{}); err == nil {
		t.Error("impersonated clientset: a redirect was followed")
	}
	own, err := f.OwnClientset()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := own.CoreV1().Namespaces().List(ctx, metav1.ListOptions{}); err == nil {
		t.Error("own clientset: a redirect was followed")
	}
	if n := reached.Load(); n != 0 {
		t.Fatalf("%d requests reached the redirect target", n)
	}
}

// The shared http.DefaultClient is never changed: rest.HTTPClientFor returns it
// for a plain configuration.
func TestHTTPClientForLeavesDefaultClient(t *testing.T) {
	hc, err := HTTPClientFor(&rest.Config{Host: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	if hc == http.DefaultClient || http.DefaultClient.CheckRedirect != nil {
		t.Fatal("http.DefaultClient was changed")
	}
}
