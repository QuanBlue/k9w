package server

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	hsts := s.cfg.ExternalURL.Scheme == "https"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", s.csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if hsts || r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// checkHost rejects requests whose Host header is not one of ours. Probes
// reach /healthz and /readyz by pod IP, so those are exempt.
func (s *Server) checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" && !s.hosts[strings.ToLower(r.Host)] {
			// http://localhost:8080 for an external URL of http://127.0.0.1:8080 (or the
			// reverse): send a page load to the one address the cookies belong to. A
			// rebinding page cannot send these Host values, so this stays safe.
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) && s.loopbackAlias(r.Host) {
				// Inside mountBase the path has lost the base path; put it back.
				http.Redirect(w, r, s.cfg.ExternalURL.Scheme+"://"+s.cfg.ExternalURL.Host+s.cfg.BasePath+r.URL.RequestURI(), http.StatusFound)
				return
			}
			writeError(w, http.StatusMisdirectedRequest, "invalid_host", "unknown host")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// loopbackAlias reports a Host that names the same loopback listener as the
// external URL under another loopback name: localhost, 127.0.0.1 or [::1], same port.
func (s *Server) loopbackAlias(host string) bool {
	u := s.cfg.ExternalURL
	if u == nil || !isLoopbackName(u.Hostname()) {
		return false
	}
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		h, port = host, ""
	}
	want := u.Port()
	if want == "" {
		want = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return port == want && isLoopbackName(h)
}

func isLoopbackName(h string) bool {
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.IsLoopback()
}

func (s *Server) limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > maxBodyBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("panic in handler", "path", r.URL.Path, "panic", v)
				writeError(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// logRequests logs method, path, status and duration. Query strings and
// headers are not logged.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)
		s.log.Debug("http", "method", r.Method, "path", r.URL.Path, "status", rw.status, "dur", time.Since(start).Round(time.Microsecond))
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Hijack is needed by the WebSocket upgrade.
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijack not supported")
	}
	w.status, w.wrote = http.StatusSwitchingProtocols, true
	return hj.Hijack()
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// checkSameOrigin refuses /api requests that a browser marks as coming from
// another origin, so that responses do not rest on the browser's same-origin
// policy alone (a proxy in front may add CORS grants). Both headers are
// optional: browsers omit Origin on same-origin GETs, other clients send
// neither. Sec-Fetch-Site "none" is a navigation the user started.
func (s *Server) checkSameOrigin(next http.Handler) http.Handler {
	origin := s.cfg.Origin()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p := r.URL.Path; p == "/api" || strings.HasPrefix(p, "/api/") {
			foreign := func(h string, allowed ...string) bool {
				return slices.ContainsFunc(r.Header.Values(h), func(v string) bool { return !slices.Contains(allowed, v) })
			}
			if foreign("Origin", origin) || foreign("Sec-Fetch-Site", "same-origin", "none") {
				w.Header().Set("Cache-Control", "no-store")
				writeError(w, http.StatusForbidden, "invalid_origin", "cross-origin request refused")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// checkCSRF requires a valid X-CSRF-Token on every state-changing /api/
// request. /api/auth/ protects itself (Origin check before a session exists).
func (s *Server) checkCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		safe := r.Method == http.MethodGet || r.Method == http.MethodHead
		if !safe && (p == "/api" || strings.HasPrefix(p, "/api/")) && !strings.HasPrefix(p, "/api/auth/") && !s.auth.CheckCSRF(r) {
			s.auditCSRFDenied(r)
			writeError(w, http.StatusForbidden, "csrf_failed", "missing or invalid CSRF token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// clientIP returns the client address. X-Forwarded-For is believed only
// when the peer is a trusted proxy; then the right-most untrusted hop wins.
func (s *Server) clientIP(r *http.Request) string {
	return ClientIP(r, s.cfg.TrustedProxies)
}

// ClientIP implements the trusted-proxy rule for any caller.
func ClientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	isTrusted := func(a netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(a.Unmap()) {
				return true
			}
		}
		return false
	}
	if !isTrusted(peer) {
		return peer.Unmap().String()
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break // unparsable: stop at the last trustworthy address
		}
		if !isTrusted(a) {
			return a.Unmap().String()
		}
		peer = a
	}
	return peer.Unmap().String()
}

// getOnly allows GET and HEAD.
func getOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}
