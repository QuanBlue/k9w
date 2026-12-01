package server

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/QuanBlue/k9w/internal/portforward"
)

// mountBase serves the inner handler under base (docs/api.md D.1). Inside,
// paths are root-relative ("/api/me"). Rules for base != "":
//
//   - GET/HEAD <base> redirects (308) to <base>/.
//   - <base>/... is passed on with the prefix removed. The prefix must match
//     on a segment boundary, in both the decoded and the raw path, and the
//     path must be canonical: no empty, "." or ".." segment anywhere, so an
//     encoded "/" or "." cannot move a request across the boundary.
//   - /healthz and /readyz are passed on as they are, for probes.
//   - Everything else is a plain 404.
//
// Root-relative Location headers from inside get the prefix back.
//
// The paths of a port forward (<base>/_pf/...) belong to the pod's application:
// they need not be canonical, since the whole request goes to the one pod the
// token names, and the proxy rewrites its redirects itself.
func mountBase(base string, next http.Handler) http.Handler {
	if base == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/healthz" || p == "/readyz":
			next.ServeHTTP(w, r)
			return
		case p == base && r.URL.RawPath == "":
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				outside(w, base)
				return
			}
			loc := base + "/"
			if r.URL.RawQuery != "" {
				loc += "?" + r.URL.RawQuery
			}
			w.Header().Set("Location", loc)
			w.WriteHeader(http.StatusPermanentRedirect)
			return
		}
		rest, ok := strings.CutPrefix(p, base+"/")
		forward := ok && strings.HasPrefix("/"+rest, portforward.Prefix)
		if !ok || !forward && !canonical(p) {
			outside(w, base)
			return
		}
		raw := ""
		if r.URL.RawPath != "" {
			rr, ok := strings.CutPrefix(r.URL.RawPath, base+"/")
			if !ok {
				outside(w, base)
				return
			}
			raw = "/" + rr
		}
		r2 := new(http.Request)
		*r2 = *r
		u := *r.URL
		u.Path, u.RawPath = "/"+rest, raw
		r2.URL = &u
		if forward {
			next.ServeHTTP(w, r2)
			return
		}
		next.ServeHTTP(&baseWriter{ResponseWriter: w, base: base}, r2)
	})
}

// canonical reports whether p has no empty, "." or ".." segment (a trailing
// slash is allowed).
func canonical(p string) bool {
	segs := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, s := range segs {
		if (s == "" && i != len(segs)-1) || s == "." || s == ".." {
			return false
		}
	}
	return true
}

// outside answers a request outside the base path. The text names the base
// path, which is no secret (it is in every URL of the app), so a proxy that
// strips the prefix is easy to diagnose.
func outside(w http.ResponseWriter, base string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(w, "404 not found: k9w is served under "+base+"/ (a reverse proxy must forward the full path)\n")
}

// baseWriter adds the base path to root-relative redirects.
type baseWriter struct {
	http.ResponseWriter
	base string
}

func (w *baseWriter) WriteHeader(code int) {
	if code >= 300 && code < 400 {
		h := w.Header()
		if loc := h.Get("Location"); strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") {
			h.Set("Location", w.base+loc)
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *baseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Hijack is needed by the WebSocket upgrade.
func (w *baseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijack not supported")
	}
	return hj.Hijack()
}

func (w *baseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
