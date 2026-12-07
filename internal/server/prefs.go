package server

// The signed-in account's UI preferences (internal/prefs):
//
//	GET /api/me/prefs  -> {"prefs":{...},"saved":bool}
//	PUT /api/me/prefs  {"prefs":{...}} -> 204 (replaces them all)
//
// A PUT needs the CSRF token and a same-origin request (middleware), like the
// other writes of a signed-in user. Dev mode has no accounts: 501, and the
// browser keeps them itself.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/store"
)

// Prefs stores the preferences of each account. *prefs.Store implements it.
type Prefs interface {
	Get(ctx context.Context, user string) (prefs.Prefs, bool, error)
	Put(ctx context.Context, user string, p prefs.Prefs) error
}

// maxPrefsBody bounds the body of a PUT: the document and its JSON wrapping.
const maxPrefsBody = 2 * prefs.MaxBytes

func (s *Server) prefsRoutes(mux *http.ServeMux) {
	mux.Handle("/api/me/prefs", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			s.authed(s.prefsGet).ServeHTTP(w, r)
		case http.MethodPut:
			// The CSRF middleware has already run.
			s.authed(s.prefsPut).ServeHTTP(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, PUT")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		}
	}))
}

func (s *Server) prefsReady(w http.ResponseWriter, id kube.Identity) bool {
	if s.cfg.Dev || id.Dev || s.prefs == nil || id.Username == "" {
		writeError(w, http.StatusNotImplemented, "prefs_unavailable", "preferences are kept in this browser only")
		return false
	}
	return true
}

func (s *Server) prefsGet(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if !s.prefsReady(w, id) {
		return
	}
	p, saved, err := s.prefs.Get(r.Context(), id.Username)
	if err != nil {
		s.prefsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"prefs": p, "saved": saved})
}

func (s *Server) prefsPut(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if !s.prefsReady(w, id) {
		return
	}
	var req struct {
		Prefs prefs.Prefs `json:"prefs"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPrefsBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "the preferences are too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_prefs", "the body must be {\"prefs\":{...}}")
		return
	}
	if err := s.prefs.Put(r.Context(), id.Username, req.Prefs); err != nil {
		s.prefsError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) prefsError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, prefs.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_prefs", err.Error())
	case errors.Is(err, store.ErrFull):
		writeError(w, http.StatusInsufficientStorage, "store_full", "the preferences store is full")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "store_conflict", "the preferences changed meanwhile; try again")
	default:
		s.log.Error("preferences store", "err", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "cannot read or write the preferences")
	}
}
