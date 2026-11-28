package server

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

const notBuiltPage = "w9s: the frontend is not built into this binary.\n" +
	"Build it with `make build`, or run `make dev` for the Vite dev server.\n"

// static serves the embedded frontend with SPA fallback: unknown paths get
// index.html so client-side routes work, except under /assets/ where a
// missing file is a real 404.
type static struct {
	fsys  fs.FS
	built bool
	// index is index.html with <base href> set; nil if missing.
	index []byte
}

func newStatic(fsys fs.FS, built bool, base string) http.Handler {
	s := &static{fsys: fsys, built: built && fsys != nil}
	if s.built {
		if b, err := fs.ReadFile(fsys, "index.html"); err == nil {
			s.index = withBase(b, base)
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
	if !s.serveFile(w, r, "index.html") {
		http.Error(w, "index.html missing", http.StatusInternalServerError)
	}
}

func (s *static) serveFile(w http.ResponseWriter, r *http.Request, name string) bool {
	if name == "index.html" {
		if s.index == nil {
			return false
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(s.index))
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
