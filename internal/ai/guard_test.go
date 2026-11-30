package ai

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuanBlue/k9w/internal/netguard"
)

// Every provider request goes through the address policy: the metadata address
// is refused at dial time, loopback is allowed by default.
func TestGuardedClientRefusesMetadataAddresses(t *testing.T) {
	c := GuardedClient(nil)
	for _, u := range []string{"http://169.254.169.254/latest/meta-data", "http://168.63.129.16/", "http://[64:ff9b::a9fe:a9fe]/"} {
		_, err := c.Get(u)
		if err == nil || !errors.Is(err, netguard.ErrBlocked) {
			t.Fatalf("%s: %v", u, err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatalf("loopback provider: %v", err)
	}
	resp.Body.Close()
}

func TestProbeTargetIsHostAndPortOnly(t *testing.T) {
	if h, p := ProbeTarget("openai", "http://ollama.lan:11434/v1?key=secret"); h != "ollama.lan" || p != "11434" {
		t.Fatalf("%q %q", h, p)
	}
	if h, p := ProbeTarget("anthropic", ""); h == "" || p != "443" {
		t.Fatalf("%q %q", h, p)
	}
	if h, _ := ProbeTarget("openai", "::bad"); h != "" {
		t.Fatalf("%q", h)
	}
}
