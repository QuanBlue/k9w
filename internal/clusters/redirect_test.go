package clusters

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// The connection test of a remote cluster does not follow a redirect of its
// API server: the stored token would go to the new address.
func TestConnectionTestRefusesRedirects(t *testing.T) {
	var reached atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"gitVersion":"v1.30.0"}`))
	}))
	defer other.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	defer api.Close()
	res := testCredentials(context.Background(), Credentials{Server: api.URL, Token: "secret", Insecure: true}, "k9w-test", &NetPolicy{AllowLoopback: true}, kube.InstallUser("t"))
	if res.OK {
		t.Error("the test passed through a redirect")
	}
	if n := reached.Load(); n != 0 {
		t.Fatalf("%d requests reached the redirect target", n)
	}
}
