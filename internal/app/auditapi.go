package app

import (
	"encoding/json"
	"maps"
	"net/http"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
)

func badAuditParam(msg string) *auth.Error {
	return &auth.Error{Status: http.StatusBadRequest, Code: "bad_request", Message: msg}
}

func writeAuditJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// auditRead answers a query; extra are fields of this answer.
type auditRead func(q audit.Query) (events []audit.Entry, more bool, extra map[string]any, err error)

// auditRoute serves GET /api/admin/audit from what the sinks keep; nil: there
// is nothing to read. "source" says what is read: "file" or "memory". With
// several replicas the answer also names the one that gave it ("replica") and
// their number ("replicas").
func auditRoute(cfg *config.Config, s *auditSinks) func(http.ResponseWriter, *http.Request, auth.Session) error {
	meta := map[string]any{}
	if cfg.Shared() {
		meta["replica"], meta["replicas"] = cfg.ReplicaName, cfg.Replicas
	}
	switch {
	case s.ring != nil:
		// A cluster without an audit file: the events this pod kept in memory,
		// "since" it started collecting. The full log is the pod's stdout.
		meta["source"], meta["since"] = "memory", s.ring.Since().UTC().Format(time.RFC3339)
		return auditHandler(func(q audit.Query) ([]audit.Entry, bool, map[string]any, error) {
			events, more := s.ring.Query(q)
			return events, more, nil, nil
		}, meta)
	case s.path == "":
		return nil
	}
	meta["source"] = "file"
	if cfg.Mode != config.ModeInCluster {
		return auditHandler(func(q audit.Query) ([]audit.Entry, bool, map[string]any, error) {
			events, more, err := audit.Read(s.path, q)
			return events, more, nil, err
		}, meta)
	}
	// In a cluster the volume may hold the files of other replicas and of
	// earlier pods: they are merged by time. "files" is how many were read.
	return auditHandler(func(q audit.Query) ([]audit.Entry, bool, map[string]any, error) {
		events, more, files, err := audit.ReadReplicas(s.path, q)
		return events, more, map[string]any{"files": files}, err
	}, meta)
}

func auditHandler(read auditRead, meta map[string]any) func(http.ResponseWriter, *http.Request, auth.Session) error {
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
		events, more, extra, err := read(q)
		if err != nil {
			return &auth.Error{Status: http.StatusInternalServerError, Code: "audit_unavailable", Message: "cannot read the audit log"}
		}
		if events == nil {
			events = []audit.Entry{}
		}
		out := map[string]any{"events": events, "more": more}
		maps.Copy(out, meta)
		maps.Copy(out, extra)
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
