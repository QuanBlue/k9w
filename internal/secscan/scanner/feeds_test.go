package scanner

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFeedsRequireHTTPSAndProtectRedirects(t *testing.T) {
	var requests atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer plain.Close()
	feeds := testFeeds(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kev":
			http.Redirect(w, r, plain.URL, http.StatusFound)
		case "/epss":
			http.Redirect(w, r, strings.Replace(plain.URL, "http:", "https:", 1), http.StatusFound)
		}
	})
	if _, err := feeds.readKEV(t.Context()); err == nil || !strings.Contains(err.Error(), "redirect denied") {
		t.Fatalf("downgrade redirect = %v", err)
	}
	if _, err := feeds.readEPSS(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "redirect denied") {
		t.Fatalf("cross-origin redirect = %v", err)
	}
	feeds.kevURL = plain.URL
	if _, err := feeds.readKEV(t.Context()); err == nil || !strings.Contains(err.Error(), "requires HTTPS") {
		t.Fatalf("HTTP URL = %v", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("unexpectedly requested plaintext server %d times", requests.Load())
	}
}

func TestFeedSizeAndShape(t *testing.T) {
	tests := []struct {
		name string
		path string
		body string
		csv  bool
		size int
	}{
		{name: "KEV size", path: "/kev", size: maxKEV + 1},
		{name: "EPSS size", path: "/epss", size: maxEPSSCompressed + 1},
		{name: "KEV list required", path: "/kev", body: `{}`},
		{name: "KEV bad CVE", path: "/kev", body: `{"vulnerabilities":[{"cveID":"bad"}]}`},
		{name: "EPSS not compressed", path: "/epss", body: "cve,epss,percentile\n"},
		{name: "EPSS invalid header", path: "/epss", csv: true, body: "cve,id,percentile\n"},
		{name: "EPSS invalid row", path: "/epss", csv: true, body: "cve,epss,percentile\nCVE-2026-1000\n"},
		{name: "EPSS invalid score", path: "/epss", csv: true, body: "cve,epss,percentile\nCVE-2026-1000,NaN,1\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			feeds := testFeeds(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				if tc.size > 0 {
					w.Header().Set("Content-Length", strconv.Itoa(tc.size))
					w.WriteHeader(http.StatusOK)
					return
				}
				if tc.csv {
					writeCSV(w, tc.body)
				} else {
					fmt.Fprint(w, tc.body)
				}
			})
			var err error
			if tc.path == "/kev" {
				_, err = feeds.readKEV(t.Context())
			} else {
				_, err = feeds.readEPSS(t.Context(), map[string]struct{}{"CVE-2026-1000": {}})
			}
			if err == nil {
				t.Fatal("accepted invalid feed")
			}
		})
	}
}
