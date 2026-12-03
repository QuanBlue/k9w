package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestStaticCompression(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":         {Data: []byte("<!doctype html><title>k9w</title>")},
		"assets/app-1.js":    {Data: []byte("console.log(1)")},
		"assets/app-1.js.br": {Data: []byte("BR")},
		"assets/app-1.js.gz": {Data: []byte("GZ")},
		"site.webmanifest":   {Data: []byte(`{"name":"k9w"}`)},
	}
	s := newTestServer(t, fsys, fakeAPI(t).URL)
	get := func(path, accept string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Host = "127.0.0.1:8080"
		if accept != "" {
			r.Header.Set("Accept-Encoding", accept)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	for _, tt := range []struct{ accept, encoding, body string }{
		{"gzip, deflate, br", "br", "BR"},
		{"gzip", "gzip", "GZ"},
		{"br;q=0, gzip;q=0.5", "gzip", "GZ"},
		{"", "", "console.log(1)"},
		{"identity", "", "console.log(1)"},
	} {
		w := get("/assets/app-1.js", tt.accept)
		if got := w.Header().Get("Content-Encoding"); got != tt.encoding || w.Body.String() != tt.body {
			t.Errorf("%q: encoding %q body %q", tt.accept, got, w.Body)
		}
		if w.Header().Get("Vary") != "Accept-Encoding" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") {
			t.Errorf("%q: %v", tt.accept, w.Header())
		}
	}
	w := get("/", "gzip")
	zr, err := gzip.NewReader(w.Body)
	if w.Header().Get("Content-Encoding") != "gzip" || err != nil {
		t.Fatalf("index: %v %v", w.Header(), err)
	}
	if b, _ := io.ReadAll(zr); !strings.Contains(string(b), "<title>k9w</title>") {
		t.Fatalf("index body %q", b)
	}
	if w := get("/site.webmanifest", ""); w.Header().Get("Content-Type") != "application/manifest+json" {
		t.Errorf("manifest type %q", w.Header().Get("Content-Type"))
	}
	if got := get("/", "").Header().Get("Permissions-Policy"); !strings.Contains(got, "camera=()") {
		t.Errorf("Permissions-Policy %q", got)
	}
	for _, p := range []string{"/healthz", "/api/nope"} {
		if got := get(p, "").Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control %q", p, got)
		}
	}
}
