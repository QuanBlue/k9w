package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

const notBuiltPage = "k9w: the frontend is not built into this binary.\n" +
	"Build it with `make build`, or run `make dev` for the Vite dev server.\n"

// static serves the embedded frontend with SPA fallback: the addresses of the
// app's pages get index.html so client-side routes work; any other unknown
// path is a 404 (with index.html as the body, which says so in the page; under
// /assets/ a plain one). Files the build compressed are sent compressed.
type static struct {
	fsys  fs.FS
	built bool
	// index is index.html with <base href> set; nil if missing.
	index   []byte
	indexGz []byte
}

// pagePath matches the addresses of the app's pages (web/src/router.ts):
// [c/<cluster>/]ns/<namespace>/<resource>[/<name>[/<view>]].
var pagePath = regexp.MustCompile(`^(c/[^/]+/)?ns/[^/]+/[^/]+(/[^/]+){0,2}$`)

func gzipped(b []byte) []byte {
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return buf.Bytes()
}

// accepts reports whether Accept-Encoding allows the coding (a q of 0 refuses it).
func accepts(r *http.Request, coding string) bool {
	for _, v := range r.Header.Values("Accept-Encoding") {
		for part := range strings.SplitSeq(v, ",") {
			name, params, _ := strings.Cut(part, ";")
			if !strings.EqualFold(strings.TrimSpace(name), coding) {
				continue
			}
			q, ok := strings.CutPrefix(strings.ReplaceAll(params, " ", ""), "q=")
			return !ok || strings.Trim(q, "0.") != ""
		}
	}
	return false
}

func newStatic(fsys fs.FS, built bool, base string) http.Handler {
	s := &static{fsys: fsys, built: built && fsys != nil}
	if s.built {
		if b, err := fs.ReadFile(fsys, "index.html"); err == nil {
			s.index = withBase(b, base)
			s.indexGz = gzipped(s.index)
		}
	}
	return s
}

// withBase puts <base href="<base>/"> first in <head>, before any relative
// URL. The base path is limited to URL-safe characters (config.ValidBasePath),
// so it needs no escaping. Browsers use the first <base>.
func withBase(html []byte, base string) []byte {
	tag := []byte(`<base href="` + base + `/" />`)
	i := bytes.Index(html, []byte("<head>"))
	switch {
	case i >= 0:
		i += len("<head>")
	case bytes.HasPrefix(bytes.ToLower(html), []byte("<!doctype")) && bytes.IndexByte(html, '>') > 0:
		i = bytes.IndexByte(html, '>') + 1
	default:
		i = 0
	}
	out := make([]byte, 0, len(html)+len(tag))
	out = append(out, html[:i]...)
	out = append(out, tag...)
	return append(out, html[i:]...)
}

func (s *static) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.built {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, notBuiltPage)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if s.serveFile(w, r, name) {
		return
	}
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "not found\n")
		return
	}
	if s.index == nil {
		http.Error(w, "index.html missing", http.StatusInternalServerError)
		return
	}
	if pagePath.MatchString(name) {
		s.serveFile(w, r, "index.html")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write(s.index)
}

func (s *static) serveFile(w http.ResponseWriter, r *http.Request, name string) bool {
	if name == "index.html" {
		if s.index == nil {
			return false
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Vary", "Accept-Encoding")
		body := s.index
		if accepts(r, "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			body = s.indexGz
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
		return true
	}
	f, err := s.fsys.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return false
	}
	if strings.HasPrefix(name, "assets/") {
		// Vite puts content hashes in asset file names.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if path.Ext(name) == ".webmanifest" {
		w.Header().Set("Content-Type", "application/manifest+json")
	}
	for _, enc := range []struct{ coding, ext string }{{"br", ".br"}, {"gzip", ".gz"}} {
		b, err := fs.ReadFile(s.fsys, name+enc.ext)
		if err != nil {
			continue
		}
		w.Header().Set("Vary", "Accept-Encoding")
		if accepts(r, enc.coding) {
			// The type comes from the name of the original, not from the compressed bytes.
			w.Header().Set("Content-Encoding", enc.coding)
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
			return true
		}
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		b, err := io.ReadAll(f)
		if err != nil {
			return false
		}
		rs = bytes.NewReader(b)
	}
	http.ServeContent(w, r, name, time.Time{}, rs)
	return true
}
