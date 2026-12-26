package server

// The assistant over HTTP (docs/api.md, appendix F): its configuration, the
// conversations of the signed-in user, and the proposal header the write
// endpoints accept. The turns themselves run over the WebSocket (internal/ws).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/portforward"
)

// proposalHeader names the proposal a write request carries out.
const proposalHeader = "X-K9w-AI-Proposal"

// maxProposalIDLen bounds the id in the header and in a conversation path.
const maxProposalIDLen = 64

// proposals is what the write handlers need from the assistant. *ai.Service
// implements it; tests put a fake in its place.
type proposals interface {
	BeginProposal(id kube.Identity, proposal string, ex ai.Executed) (finish func(outcome, detail string), err error)
}

// validHexID reports whether s is 1..64 hexadecimal characters.
func validHexID(s string) bool {
	if s == "" || len(s) > maxProposalIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// aiRoutes registers /api/ai/. Without a service every route answers 403, so
// the browser can tell "off" from "no such endpoint".
func (s *Server) aiRoutes(mux *http.ServeMux) {
	mux.Handle("/api/ai/config", getOnly(s.authed(s.aiConfig)))
	mux.Handle("/api/ai/conversations", getOnly(s.authed(s.aiConversations)))
	mux.Handle("/api/ai/conversations/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			s.authed(s.aiConversation).ServeHTTP(w, r)
		case http.MethodPatch:
			s.authed(s.aiRename).ServeHTTP(w, r)
		case http.MethodDelete:
			// The CSRF middleware has already run: DELETE is state-changing.
			s.authed(s.aiDelete).ServeHTTP(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, PATCH, DELETE")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		}
	}))
}

// authed is api without the method check: authentication, timeout, no caching.
func (s *Server) authed(h apiHandler) http.Handler {
	return s.authedWithin(s.apiTimeout(), h)
}

func (s *Server) authedWithin(timeout time.Duration, h apiHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id, err := s.auth.Identify(r)
		if err != nil {
			writeAuthError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		h(w, r.WithContext(ctx), id)
	})
}

func aiDisabled(w http.ResponseWriter) {
	writeError(w, http.StatusForbidden, "feature_disabled", "the assistant is not enabled for this account")
}

func (s *Server) aiConfig(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if s.ai == nil {
		aiDisabled(w)
		return
	}
	var ok bool
	if _, id, ok = s.scoped(w, r, id); !ok {
		return
	}
	info, err := s.ai.Info(id)
	if err != nil {
		aiDisabled(w)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// The conversations of a person are kept per cluster, like everything the
// assistant reads (the identity key carries the cluster), and /api/ai/config
// follows the cluster's model allowlist: these routes take the cluster selector
// (?cluster= or X-K9w-Cluster) as the other APIs do. Without one they are the
// primary cluster's. The user's personal API keys are not tied to a cluster and
// stay unscoped.
func (s *Server) aiConversations(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if s.ai == nil {
		aiDisabled(w)
		return
	}
	var ok bool
	if _, id, ok = s.scoped(w, r, id); !ok {
		return
	}
	if !s.ai.Allowed(id) {
		aiDisabled(w)
		return
	}
	list := s.ai.Conversations(id)
	writeJSON(w, http.StatusOK, map[string]any{"conversations": list})
}

func noConversation(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "not_found", "no such conversation")
}

func (s *Server) aiConversation(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if s.ai == nil {
		aiDisabled(w)
		return
	}
	var ok bool
	if _, id, ok = s.scoped(w, r, id); !ok {
		return
	}
	if !s.ai.Allowed(id) {
		aiDisabled(w)
		return
	}
	conv := r.PathValue("id")
	if !validHexID(conv) {
		noConversation(w)
		return
	}
	snap, ok, err := s.ai.ReadConversation(id, conv)
	if err != nil {
		// Not a 404: the browser would take the conversation off its lists.
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the stored conversations cannot be read just now; try again in a moment")
		return
	}
	if !ok {
		noConversation(w)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) aiDelete(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if s.ai == nil {
		aiDisabled(w)
		return
	}
	var ok bool
	if _, id, ok = s.scoped(w, r, id); !ok {
		return
	}
	if !s.ai.Allowed(id) {
		aiDisabled(w)
		return
	}
	conv := r.PathValue("id")
	if !validHexID(conv) || !s.ai.Delete(id, conv) {
		noConversation(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

const maxRenameBody = 4 << 10

// aiRename sets the title of one of the caller's conversations:
// PATCH {"title": "..."}. The answer is the new summary.
func (s *Server) aiRename(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if s.ai == nil {
		aiDisabled(w)
		return
	}
	var ok bool
	if _, id, ok = s.scoped(w, r, id); !ok {
		return
	}
	if !s.ai.Allowed(id) {
		aiDisabled(w)
		return
	}
	conv := r.PathValue("id")
	if !validHexID(conv) {
		noConversation(w)
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRenameBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		writeError(w, http.StatusBadRequest, "bad_request", "the body must be {\"title\": \"...\"}")
		return
	}
	sum, found, err := s.ai.Rename(id, conv, req.Title)
	switch {
	case !found:
		noConversation(w)
	case errors.Is(err, ai.ErrBadTitle):
		writeError(w, http.StatusBadRequest, "bad_title", err.Error())
	case err != nil:
		s.log.Warn("assistant conversation rename", "err", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the title could not be saved; try again")
	default:
		writeJSON(w, http.StatusOK, sum)
	}
}

// dropOnLogout wraps the authentication handler: after a logout that
// succeeded, the user's conversations are dropped and the port forwards of the
// session (of every session after logout-all) are stopped. The user is
// identified before the handler runs, because the handler ends the session.
func (s *Server) dropOnLogout(next http.Handler) http.Handler {
	if next == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		all := strings.HasSuffix(p, "/logout-all")
		if s.ai == nil && s.pf == nil || r.Method != http.MethodPost || !(all || strings.HasSuffix(p, "/logout")) {
			next.ServeHTTP(w, r)
			return
		}
		id, err := s.auth.Identify(r)
		session := ""
		if b, ok := s.auth.(SessionBinder); ok && s.pf != nil {
			session, _, _, _ = b.BindSession(r)
		}
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		if err != nil || sw.status < 200 || sw.status >= 300 {
			return
		}
		if s.ai != nil {
			s.ai.DropUser(id.Username)
		}
		if s.pf != nil {
			if all {
				s.pf.StopUser(id.Username, portforward.ReasonLogout)
			} else {
				s.pf.StopSession(session, portforward.ReasonLogout)
			}
		}
	})
}

// proposalState is a write request that names a proposal. It lives in the
// request context from the gate to the handler that is about to write.
type proposalState struct {
	s        *Server
	identity kube.Identity
	proposal string
	// body is the request body, byte for byte; the handler reads a copy.
	body []byte
	// finish is set once BeginProposal accepted the request.
	finish func(outcome, detail string)
}

type proposalKey struct{}

// proposalMismatch is the answer to a request that does not match its proposal.
var proposalMismatch = &refusal{
	status: http.StatusConflict, code: "proposal_mismatch", outcome: audit.Denied,
	msg: "this request does not match the proposal, or the proposal is no longer valid",
}

// proposalNotStored is the answer when the proposal could not be recorded as
// used: nothing ran.
var proposalNotStored = &refusal{
	status: http.StatusServiceUnavailable, code: "proposal_unavailable", outcome: audit.Failure,
	msg: "the proposal could not be recorded as used (it may have been); nothing was changed. Ask the assistant again",
}

// proposalStale is the answer to an apply proposal whose object changed.
var proposalStale = &refusal{
	status: http.StatusConflict, code: "proposal_stale", outcome: audit.Failure,
	msg: "the object changed after this proposal was made; ask the assistant to look again",
}

// checkProposalFresh refuses an apply that carries a proposal when the live
// object is no longer the one the card was made from. The card pins the
// generation (or the resourceVersion for objects without one); the apply
// itself drops resourceVersion, so this is what catches a change made by
// someone else in between. A request without a proposal passes.
func checkProposalFresh(r *http.Request, c *kube.Client, t target, gen, rv any) error {
	if ps, _ := r.Context().Value(proposalKey{}).(*proposalState); ps == nil {
		return nil
	}
	live, err := c.GetObject(r.Context(), t.gvr, t.ns, t.name)
	if err != nil {
		if se, ok := kube.AsStatus(err); ok && se.Code == http.StatusNotFound {
			return proposalStale
		}
		return err
	}
	lm, _ := live["metadata"].(map[string]any)
	if lg := lm["generation"]; lg != nil {
		if !sameNumber(lg, gen) {
			return proposalStale
		}
		return nil
	}
	lrv, _ := lm["resourceVersion"].(string)
	if srv, _ := rv.(string); lrv == "" || srv != lrv {
		return proposalStale
	}
	return nil
}

// sameNumber compares two decoded JSON numbers (json.Number, float64 or an
// integer type). Anything that is not a number is never equal.
func sameNumber(a, b any) bool {
	x, ok1 := asInt64(a)
	y, ok2 := asInt64(b)
	return ok1 && ok2 && x == y
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case float64:
		return int64(n), n == float64(int64(n))
	case int64:
		return n, true
	case int:
		return int64(n), true
	}
	return 0, false
}

// proposalDetail is the audit note of a write that names a proposal.
func proposalDetail(id string) string { return "via=ai proposal=" + id[:min(len(id), 12)] }

// clientMessage is the text of err as kubeError shows it to the client, with
// no internal detail.
func clientMessage(err error) string {
	if se, ok := kube.AsStatus(err); ok && se.Code >= 400 && se.Code < 600 {
		return se.Message
	}
	return "cannot reach the Kubernetes API server"
}

// proposalFromRequest reads the header at the gate. It returns nil when the
// header is absent. Every refusal is a 400: the header is malformed, the
// action cannot carry a proposal, or the assistant is off.
func (s *Server) proposalFromRequest(r *http.Request, a attempt, id kube.Identity) (*proposalState, error) {
	vals := r.Header.Values(proposalHeader)
	if len(vals) == 0 {
		return nil, nil
	}
	if len(vals) != 1 || !validHexID(vals[0]) {
		return nil, badRequest("bad_request", proposalHeader+" must be 1 to 64 hexadecimal characters")
	}
	if !a.proposal {
		return nil, badRequest("bad_request", proposalHeader+" does not apply to this request")
	}
	if s.proposals == nil {
		return nil, badRequest("bad_request", "the assistant is not enabled on this server")
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return nil, &refusal{status: http.StatusRequestEntityTooLarge, code: "body_too_large", msg: "request body too large", outcome: audit.Failure}
		}
		return nil, badRequest("bad_request", "cannot read the request body")
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return &proposalState{s: s, identity: id, proposal: vals[0], body: body}, nil
}

// claimProposal is called by a write handler once it has checked the request
// and before it changes anything. ex describes what the handler is about to
// do; the body of an apply is filled in here. A request that names no
// proposal passes. A request that does not match is refused with 409.
func claimProposal(r *http.Request, ex ai.Executed) error {
	ps, _ := r.Context().Value(proposalKey{}).(*proposalState)
	if ps == nil {
		return nil
	}
	if ex.Kind == ai.ActionApply {
		ex.Body = ps.body
	}
	finish, err := ps.s.proposals.BeginProposal(ps.identity, ps.proposal, ex)
	if errors.Is(err, ai.ErrProposalNotStored) {
		return proposalNotStored
	}
	if err != nil || finish == nil {
		return proposalMismatch
	}
	ps.finish = finish
	return nil
}

// report tells the assistant how the write ended. It is safe on a nil
// receiver and reports at most once.
func (ps *proposalState) report(outcome, detail string) {
	if ps == nil || ps.finish == nil {
		return
	}
	f := ps.finish
	ps.finish = nil
	if len(detail) > 300 {
		detail = strings.ToValidUTF8(detail[:300], "") + "..."
	}
	f(outcome, detail)
}

// reportProposal records a proposal outcome from inside a handler (for example
// a connect probe whose summary is returned to the model). Subsequent calls
// from the gate are no-ops.
func reportProposal(r *http.Request, outcome, detail string) {
	if ps, _ := r.Context().Value(proposalKey{}).(*proposalState); ps != nil {
		ps.report(outcome, detail)
	}
}
