package kube

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestProxyHTTPClientValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer srv.Close()

	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cl := &Client{hc: srv.Client(), base: base}

	// Nil / uninitialized client fails.
	if _, _, err := (*Client)(nil).ProxyHTTPClient("monitoring", "prometheus:9090", ""); err == nil {
		t.Fatal("expected error for nil client")
	}

	// Valid targets succeed and disable redirects.
	hc, gotURL, err := cl.ProxyHTTPClient("monitoring", "https:vmselect:8481", "/select/0:1/prometheus/")
	if err != nil {
		t.Fatalf("valid proxy target failed: %v", err)
	}
	wantURL := srv.URL + "/api/v1/namespaces/monitoring/services/https:vmselect:8481/proxy/select/0:1/prometheus"
	if gotURL != wantURL {
		t.Fatalf("got %q, want %q", gotURL, wantURL)
	}
	resp, err := hc.Get(srv.URL)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected redirect not followed (302), got %d", resp.StatusCode)
	}

	// Valid service segment variants: bare, http:svc, svc:port, https:svc:port; empty and "/" subPath.
	for _, seg := range []string{"prometheus", "http:prometheus", "https:prometheus", "prometheus:9090", "http:prometheus:80", "https:prometheus:65535"} {
		for _, sub := range []string{"", "/"} {
			if _, _, err := cl.ProxyHTTPClient("monitoring", seg, sub); err != nil {
				t.Errorf("seg=%q sub=%q: unexpected error %v", seg, sub, err)
			}
		}
	}

	// Invalid namespaces.
	for _, ns := range []string{"", "Monitoring", "../kube-system", "a/b", "ns%2fother", "-bad"} {
		if _, _, err := cl.ProxyHTTPClient(ns, "prometheus:9090", ""); err == nil {
			t.Errorf("expected error for namespace %q", ns)
		}
	}

	// Invalid service segments (scheme, name, port, traversal).
	badSegs := []string{
		"",
		":prometheus",
		"ftp:prometheus:9090",
		"HTTP:prometheus:9090",
		"a:b:c:d",
		"1prom:9090",
		"Prom:9090",
		"prom/../../secrets",
		"prom:0",
		"prom:09090",
		"prom:65536",
		"prom:http",
		"prom:",
		"https:prom:",
		"https:prom:99999",
		"https:1bad:9090",
	}
	for _, seg := range badSegs {
		if _, _, err := cl.ProxyHTTPClient("monitoring", seg, ""); err == nil {
			t.Errorf("expected error for serviceSeg %q", seg)
		}
	}

	// Invalid SubPaths: dot segments, encoded slashes/dots, backslashes, query, fragment, empty segments, whitespace, too long.
	badSubPaths := []string{
		"select/0/prometheus", // missing leading slash
		"//",
		"/select//prometheus",
		"/.",
		"/..",
		"/select/../secrets",
		"/select/./prom",
		"/../../api/v1/secrets",
		"/%2e%2e/secrets",
		"/%2E%2E/secrets",
		"/select/%2f/prom",
		"/select/%5c/prom",
		"/select/%62/prom",
		"/select\\..\\secrets",
		"/select?foo=bar",
		"/select#frag",
		"/select prom",
		"/select\x00prom",
		"/select\nprom",
		"/select;evil",
		"/" + strings.Repeat("a", maxProxySubPathLen+1),
	}
	for _, sub := range badSubPaths {
		if _, _, err := cl.ProxyHTTPClient("monitoring", "prometheus:9090", sub); err == nil {
			t.Errorf("expected error for subPath %q", sub)
		}
	}

	// Base URL with query or fragment is refused.
	badBase, _ := url.Parse(srv.URL + "?x=1")
	if _, _, err := (&Client{hc: srv.Client(), base: badBase}).ProxyHTTPClient("monitoring", "prometheus:9090", ""); err == nil {
		t.Fatal("expected error for base URL with query")
	}
}
