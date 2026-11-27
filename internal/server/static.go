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
}

func newStatic(fsys fs.FS, built bool) http.Handler {
	return &static{fsys: fsys, built: built && fsys != nil}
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
