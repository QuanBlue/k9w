package app

// The per-cluster Alertmanager configuration of the alerts engine
// (internal/alerts/amconfig.go): read, save, reset, route test and history.
// The cluster admins of {id} and the super-admins may use them, as the
// cluster's alert settings.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
)

func (s *alertsAPI) mountConfig(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/clusters/{id}/alerts/config", s.svc.Scoped(false, s.getConfig))
	adm.Handle("PUT /api/admin/clusters/{id}/alerts/config", s.svc.Scoped(true, s.putConfig))
	adm.Handle("DELETE /api/admin/clusters/{id}/alerts/config", s.svc.Scoped(true, s.deleteConfig))
	adm.Handle("POST /api/admin/clusters/{id}/alerts/config/test", s.svc.Scoped(true, s.testConfig))
	adm.Handle("GET /api/admin/clusters/{id}/alerts/history", s.svc.Scoped(false, s.history))
}

// configErr maps the errors of the configuration API.
func (s *alertsAPI) configErr(w http.ResponseWriter, id string, err error) error {
	var ce *am.ConfigError
	switch {
	case errors.As(err, &ce):
		body := map[string]any{"code": "invalid_config", "message": ce.Message}
		if ce.Line > 0 {
			body["line"] = ce.Line
		}
		writeSettingsJSON(w, http.StatusBadRequest, map[string]any{"error": body})
		return nil
	case errors.Is(err, alerts.ErrConfigLocked):
		return helmManagedFieldErr("The Alertmanager configuration", "alerts.clusters."+id+".config", "the alerts configuration file", s.inCluster)
	case errors.Is(err, alerts.ErrInvalid), errors.Is(err, am.ErrInvalid):
		return settingsErr(http.StatusBadRequest, "invalid_config", err.Error())
	}
	return s.failed(err)
}

func (s *alertsAPI) getConfig(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	v, err := s.alerts.AMConfig(r.Context(), id)
	if err != nil {
		return s.configErr(w, id, err)
	}
	writeSettingsJSON(w, http.StatusOK, v)
	return nil
}

func (s *alertsAPI) putConfig(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		if errors.Is(err, errNotYours) {
			s.record(r, sess, audit.AlertmanagerConfig, id, audit.Denied, "reason="+auth.ErrClusterAdminRequired.Code)
		}
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var in struct {
		YAML     string      `json:"yaml"`
		Bindings am.Bindings `json:"bindings"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, am.MaxConfigBytes+32<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.More() {
		return settingsErr(http.StatusBadRequest, "invalid_body", `the request must be {"yaml": "...", "bindings": {...}}`)
	}
	ch, err := s.alerts.PutAMConfig(r.Context(), id, in.YAML, in.Bindings, sess.Username, nil)
	if err != nil {
		if errors.Is(err, alerts.ErrConfigLocked) {
			s.record(r, sess, audit.AlertmanagerConfig, id, audit.Denied, "reason=helm_managed")
		}
		return s.configErr(w, id, err)
	}
	s.record(r, sess, audit.AlertmanagerConfig, id, audit.Success, ch.Summary())
	return s.getConfig(w, r, sess)
}

func (s *alertsAPI) deleteConfig(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		if errors.Is(err, errNotYours) {
			s.record(r, sess, audit.AlertmanagerConfig, id, audit.Denied, "reason="+auth.ErrClusterAdminRequired.Code)
		}
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	if err := s.alerts.DeleteAMConfig(r.Context(), id); err != nil {
		return s.configErr(w, id, err)
	}
	s.record(r, sess, audit.AlertmanagerConfig, id, audit.Success, "reset")
	return s.getConfig(w, r, sess)
}

func (s *alertsAPI) testConfig(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var in struct {
		Labels map[string]string `json:"labels"`
	}
	if !decodeAlertBody(r, &in) {
		return settingsErr(http.StatusBadRequest, "invalid_body", `the request must be {"labels": {"name": "value", ...}}`)
	}
	out, err := s.alerts.TestRoute(r.Context(), id, in.Labels)
	if err != nil {
		return s.configErr(w, id, err)
	}
	writeSettingsJSON(w, http.StatusOK, out)
	return nil
}

func (s *alertsAPI) history(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	limit := 200
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > am.MaxHistory {
			return settingsErr(http.StatusBadRequest, "invalid_limit", "limit must be 1 to "+strconv.Itoa(am.MaxHistory))
		}
		limit = n
	}
	hq := alerts.HistoryQuery{Fingerprint: r.URL.Query().Get("fingerprint"), Limit: limit}
	if v := r.URL.Query().Get("before"); v != "" {
		stamp, seq, cursor := strings.Cut(v, "/")
		t, timeErr := time.Parse(time.RFC3339Nano, stamp)
		n, seqErr := strconv.ParseUint(seq, 10, 64)
		if timeErr != nil || cursor && (seqErr != nil || n == 0) {
			return settingsErr(http.StatusBadRequest, "invalid_before", "before must be a history cursor or an RFC 3339 time")
		}
		hq.Before, hq.BeforeSequence = t, n
	}
	recs, more, err := s.alerts.History(r.Context(), id, hq)
	if err != nil {
		return s.configErr(w, id, err)
	}
	if recs == nil {
		recs = []alerts.HistoryEntry{}
	}
	out := map[string]any{"cluster": id, "records": recs, "more": more}
	if more {
		last := recs[len(recs)-1]
		out["nextBefore"] = last.At.UTC().Format(time.RFC3339Nano) + "/" + strconv.FormatUint(last.Sequence, 10)
	}
	writeSettingsJSON(w, http.StatusOK, out)
	return nil
}
