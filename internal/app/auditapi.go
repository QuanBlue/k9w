package app

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
)

func badAuditParam(msg string) *auth.Error {
	return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: msg}
}

func writeAuditJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// auditList serves GET /api/admin/audit from the audit file at path (local
// mode): "source" is "file".
func auditList(path string) func(http.ResponseWriter, *http.Request, auth.Session) error {
	return auditHandler(func(q audit.Query) ([]audit.Entry, bool, error) { return audit.Read(path, q) },
		map[string]any{"source": "file"})
}

// auditRingList serves GET /api/admin/audit from the events the pod kept in
// memory (a cluster has no audit file): "source" is "memory" and "since" is
// when the pod started collecting. The full log is the pod's stdout.
func auditRingList(r *audit.Ring) func(http.ResponseWriter, *http.Request, auth.Session) error {
	return auditHandler(func(q audit.Query) ([]audit.Entry, bool, error) {
		events, more := r.Query(q)
		return events, more, nil
	}, map[string]any{"source": "memory", "since": r.Since().UTC().Format(time.RFC3339)})
}

func auditHandler(read func(audit.Query) ([]audit.Entry, bool, error), meta map[string]any) func(http.ResponseWriter, *http.Request, auth.Session) error {
	return func(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
		v := r.URL.Query()
		q := audit.Query{User: v.Get("user"), Action: v.Get("action"), Outcome: v.Get("outcome"), Q: v.Get("q")}
		if s := v.Get("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 {
				return badAuditParam("limit must be a positive number")
			}
			q.Limit = min(n, 1000)
		}
		if s := v.Get("before"); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return badAuditParam("before must be an RFC 3339 time")
			}
			q.Before = t
		}
		events, more, err := read(q)
		if err != nil {
			return &auth.Error{Status: http.StatusInternalServerError, Code: "audit_unavailable", Message: "cannot read the audit log"}
		}
		if events == nil {
			events = []audit.Entry{}
		}
		out := map[string]any{"events": events, "more": more}
		for k, x := range meta {
			out[k] = x
		}
		writeAuditJSON(w, out)
		return nil
	}
}

// auditActions serves GET /api/admin/audit/actions.
func auditActions(w http.ResponseWriter, _ *http.Request, _ auth.Session) error {
	writeAuditJSON(w, map[string]any{
		"actions":  audit.Actions(),
		"outcomes": []string{audit.Success.String(), audit.Failure.String(), audit.Denied.String(), audit.Unknown.String()},
	})
	return nil
}
