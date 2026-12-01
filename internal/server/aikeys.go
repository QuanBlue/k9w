package server

// Personal API keys for the assistant (docs/api.md, appendix F):
//
//	GET    /api/ai/keys             the providers and the state of the caller's keys
//	PUT    /api/ai/keys/{provider}  {"key":"..."} -> 204
//	DELETE /api/ai/keys/{provider}  -> 204
//
// A key goes in and never comes out. Changes need the CSRF token (middleware)
// and a two-factor step-up, like the other writes of a signed-in user.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// AIKeys stores the personal API keys. *ai.Admin implements it.
type AIKeys interface {
	UserKeys(user string) ([]ai.UserKeyInfo, error)
	SetUserKey(ctx context.Context, user, provider, key string) error
	DeleteUserKey(ctx context.Context, user, provider string) error
}

// maxKeyBody bounds the body of a key PUT.
const maxKeyBody = 4 << 10

func (s *Server) aiKeyRoutes(mux *http.ServeMux) {
	mux.Handle("/api/ai/keys", getOnly(s.authed(s.aiKeyList)))
	mux.Handle("/api/ai/keys/{provider}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut, http.MethodDelete:
			// The CSRF middleware has already run.
			s.authed(s.aiKeyChange).ServeHTTP(w, r)
		default:
			w.Header().Set("Allow", "PUT, DELETE")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		}
	}))
}

// aiKeysReady answers for the cases where there is nothing to do: the
// assistant is off or not for this account (403), dev mode or no store (501).
func (s *Server) aiKeysReady(w http.ResponseWriter, id kube.Identity) bool {
	switch {
	case s.ai == nil || !s.ai.Allowed(id):
		aiDisabled(w)
	case s.cfg.Dev || id.Dev:
		writeError(w, http.StatusNotImplemented, "ai_unavailable", "personal API keys need accounts; dev mode has none")
	case s.aiKeys == nil:
		writeError(w, http.StatusNotImplemented, "ai_unavailable", "personal API keys cannot be stored on this server")
	default:
		return true
	}
	return false
}

func (s *Server) aiKeyList(w http.ResponseWriter, _ *http.Request, id kube.Identity) {
	if !s.aiKeysReady(w, id) {
		return
	}
	list, err := s.aiKeys.UserKeys(id.Username)
	if err != nil {
		writeAIKeyError(w, s.log, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": list})
}

func (s *Server) aiKeyChange(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if !s.aiKeysReady(w, id) {
		return
	}
	if _, ok := s.auth.StepUp(r); !ok {
		writeError(w, http.StatusUnauthorized, "stepup_required", "verify your second factor to continue")
		return
	}
	provider := r.PathValue("provider")
	ev := audit.Event{
		User: id.Username, SourceIP: s.sourceIP(r), Resource: "ai", Name: provider, Outcome: audit.Success, Detail: "scope=user",
	}
	var err error
	if r.Method == http.MethodPut {
		ev.Action = audit.AIKeySet
		var req struct {
			Key string `json:"key"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxKeyBody))
		dec.DisallowUnknownFields()
		if derr := dec.Decode(&req); derr != nil || dec.More() {
			err = ai.ErrInvalidKey
		} else {
			err = s.aiKeys.SetUserKey(r.Context(), id.Username, provider, req.Key)
		}
	} else {
		ev.Action = audit.AIKeyDelete
		err = s.aiKeys.DeleteUserKey(r.Context(), id.Username, provider)
	}
	if err != nil {
		writeAIKeyError(w, s.log, err)
		return
	}
	s.audit.Record(ev)
	w.WriteHeader(http.StatusNoContent)
}

// writeAIKeyError answers an error of internal/ai. Its messages never contain
// a key; any other error is logged and answered without detail.
func writeAIKeyError(w http.ResponseWriter, log *slog.Logger, err error) {
	codes := []struct {
		err    error
		status int
		code   string
	}{
		{ai.ErrDisabled, http.StatusConflict, "ai_disabled"},
		{ai.ErrUnavailable, http.StatusNotImplemented, "ai_unavailable"},
		{ai.ErrUnknownProvider, http.StatusNotFound, "unknown_provider"},
		{ai.ErrInvalidKey, http.StatusBadRequest, "invalid_key"},
		{ai.ErrUserKeysDisabled, http.StatusForbidden, "user_keys_disabled"},
		{ai.ErrStoreConflict, http.StatusConflict, "store_conflict"},
	}
	for _, c := range codes {
		if errors.Is(err, c.err) {
			writeError(w, c.status, c.code, err.Error())
			return
		}
	}
	log.Error("assistant key store", "err", err)
	writeError(w, http.StatusServiceUnavailable, "unavailable", "cannot read or write the API keys")
}
