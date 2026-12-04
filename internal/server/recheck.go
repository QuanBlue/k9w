package server

import (
	"net/http"
	"strings"
)

// After a change to accounts or sessions that succeeded, the open sockets it
// concerns are re-checked at once instead of at their next periodic check: a
// logout, a revoked session or a disabled or deleted user ends its shells and
// streams immediately. This reaches the sockets of this replica; the others,
// and changes made with the CLI, follow at the periodic check.

// recheckAllSockets wraps the administration routes: after a change to users or
// groups any account may be the one that changed. Other administration routes
// end what they affect themselves (a removed cluster tells its streams why
// before anything closes the socket).
func (s *Server) recheckAllSockets(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accounts := strings.HasPrefix(r.URL.Path, "/api/admin/users") || strings.HasPrefix(r.URL.Path, "/api/admin/groups")
		if !accounts {
			next.ServeHTTP(w, r)
			return
		}
		if changed(next, w, r) {
			s.ws.RecheckAll()
		}
	})
}

// recheckOwnSockets wraps the authentication routes, which change only the
// account that calls them. It is identified before the handler runs, because
// the handler may end its session.
func (s *Server) recheckOwnSockets(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if readsOnly(r) {
			next.ServeHTTP(w, r)
			return
		}
		id, err := s.auth.Identify(r)
		if changed(next, w, r) && err == nil {
			s.ws.RecheckUser(id.Username)
		}
	})
}

func readsOnly(r *http.Request) bool {
	return r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
}

// changed serves r and reports whether it was a change that succeeded.
func changed(next http.Handler, w http.ResponseWriter, r *http.Request) bool {
	if readsOnly(r) {
		next.ServeHTTP(w, r)
		return false
	}
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	next.ServeHTTP(sw, r)
	return sw.status >= 200 && sw.status < 300
}
