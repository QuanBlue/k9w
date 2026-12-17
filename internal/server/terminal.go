package server

import (
	"net/http"
	"strings"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
)

// handleTerminalFile serves POST /api/terminal/{session}/upload and GET
// /api/terminal/{session}/download: a file into or out of the container of an
// open terminal (docs/api.md). The origin and CSRF checks of every /api request
// have run; this authenticates the caller, and the ws handler checks the rest
// (the session is theirs, shell access, step-up, limits) and audits.
func (s *Server) handleTerminalFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	op := r.PathValue("op")
	switch {
	case op == "upload" && r.Method == http.MethodPost, op == "download" && r.Method == http.MethodGet:
	case op == "upload":
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	case op == "download":
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	default:
		apiNotFound(w, r)
		return
	}
	id, err := s.auth.Identify(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	s.ws.ServeTerminalFile(w, r, id, r.PathValue("session"), op)
}

// termResolve is the identity id has now on cluster (a session's), as the
// WebSocket's identity would be resolved for it.
func (s *Server) termResolve(_ *http.Request, id kube.Identity, cluster string) (kube.Identity, error) {
	if cluster == clusters.DefaultID {
		cluster = ""
	}
	id.Cluster = cluster
	res, err := s.resolve(id)
	if err != nil {
		return kube.Identity{}, err
	}
	return res.Identity, nil
}

// isTerminalUpload is the route whose body the handler bounds itself, with
// the live terminal-file-max-bytes (up to 100 MiB), above maxBodyBytes.
func isTerminalUpload(r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, "/api/terminal/")
	if !ok || r.Method != http.MethodPost {
		return false
	}
	sess, op, ok := strings.Cut(rest, "/")
	return ok && sess != "" && op == "upload"
}

// terminalInfo is "terminal" in /api/me: the live terminal limits.
type terminalInfo struct {
	MaxSessions  int   `json:"maxSessions"`
	FileMaxBytes int64 `json:"fileMaxBytes"`
}

func (s *Server) terminalInfo() terminalInfo {
	return terminalInfo{MaxSessions: s.ws.TerminalSessionLimit(), FileMaxBytes: s.ws.TerminalFileLimit()}
}
