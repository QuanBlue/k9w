package server

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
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

func TestManifestIncludesClusterLabel(t *testing.T) {
	raw := `{"id":"./","name":"k9w","short_name":"k9w","start_url":"./","scope":"./","display":"standalone","icons":[{"src":"icon-192.png","sizes":"192x192"}]}`
	fsys := fstest.MapFS{
		"index.html":       {Data: []byte("<!doctype html><title>k9w</title>")},
		"site.webmanifest": {Data: []byte(raw)},
	}
	s := newTestServer(t, fsys, fakeAPI(t).URL)
	st, err := clusters.NewStore(store.NewMemoryBackend(), make([]byte, store.KeySize), nil)
	if err != nil {
		t.Fatal(err)
	}
	reg := clusters.New(s.kube, st, clusters.Options{})
	label := "VietNam"
	if _, err := reg.SetLook(context.Background(), clusters.DefaultID, clusters.Spec{Label: &label}); err != nil {
		t.Fatal(err)
	}
	s.clusters = reg

	get := func(path string) map[string]any {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Host = "127.0.0.1:8080"
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", path, w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/manifest+json" {
			t.Fatalf("%s: Content-Type %q", path, ct)
		}
		var m map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatalf("%s: invalid json: %v", path, err)
		}
		return m
	}

	m := get("/site.webmanifest")
	if m["name"] != "k9w - VietNam" || m["short_name"] != "k9w - VietNam" {
		t.Fatalf("/site.webmanifest: got name=%v short_name=%v", m["name"], m["short_name"])
	}
	mAPI := get("/api/manifest.webmanifest")
	if mAPI["name"] != "k9w - VietNam" || mAPI["short_name"] != "k9w - VietNam" || mAPI["start_url"] != "/" || mAPI["scope"] != "/" {
		t.Fatalf("/api/manifest.webmanifest: %v", mAPI)
	}
	icons := mAPI["icons"].([]any)
	if icons[0].(map[string]any)["src"] != "/icon-192.png" {
		t.Fatalf("api icon src: %v", icons[0])
	}
}
