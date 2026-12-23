package server

// GET /api/diag?ns=<namespace>: the quick cluster diagnostic of the header
// (internal/diag). It is read with the caller's own credentials, so what it
// reports is what that user may read; a category they may not read says so.
// Reports are shared for diagTTL between callers with the same identity,
// cluster and scope, so any number of tabs cost one set of reads per window.

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/diag"
	"github.com/QuanBlue/k9w/internal/kube"
)

// diagTTL is how long a report is shared.
const diagTTL = 15 * time.Second

func (s *Server) handleDiag(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	ns := r.URL.Query().Get("ns")
	if ns == "_all" || ns == "_" {
		ns = ""
	}
	if ns != "" && !kube.ValidNamespace(ns) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid namespace")
		return
	}
	if msg, denied := s.protect.Denied(id, ns); ns != "" && denied {
		s.auditProtected(id, s.clientIP(r), "read", "v1/pods", ns, "")
		writeError(w, http.StatusForbidden, "namespace_protected", msg)
		return
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	hide := s.protect.HiddenIn(id)
	// The identity key leaves out the account's own groups, which decide the
	// filter: a report is never shared across it.
	key := id.Key() + "\x00" + strconv.FormatBool(hide != nil) + "\x00" + ns
	rep, err := s.diag.Get(r.Context(), key, func(ctx context.Context) *diag.Report {
		return diag.Compute(ctx, c, diag.Options{Namespace: ns, Hide: hide})
	})
	if err != nil {
		writeError(w, http.StatusGatewayTimeout, "timeout", "the diagnostic is not ready; try again")
		return
	}
	if s.adminWarnings != nil && isAdminIdentity(id) {
		rep = diag.WithK9W(rep, s.adminWarnings())
	}
	writeJSON(w, http.StatusOK, rep)
}

// diagReport is the shared report of id for the namespace scope ns ("" for all).
func (s *Server) diagReport(ctx context.Context, id kube.Identity, c *kube.Client, ns string, hide func(ns, name string) bool) (*diag.Report, error) {
	// The identity key leaves out the account's own groups, which decide the
	// filter: a report is never shared across it.
	key := id.Key() + "\x00" + strconv.FormatBool(hide != nil) + "\x00" + ns
	return s.diag.Get(ctx, key, func(ctx context.Context) *diag.Report {
		return diag.Compute(ctx, c, diag.Options{Namespace: ns, Hide: hide})
	})
}

// isAdminIdentity: the account administers k9w (its own groups, before the
// access table of a cluster mapped them).
func isAdminIdentity(id kube.Identity) bool { return kube.IsSuperAdmin(id.AccountGroups()) }
