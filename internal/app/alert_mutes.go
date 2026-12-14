package app

import (
	"errors"
	"net/http"
	"slices"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/protect"
)

func canMuteAlert(policy *protect.Policy, res clusters.Resolved, ns string) bool {
	groups := res.Identity.Groups
	admin := slices.Contains(groups, "k9w:admin")
	if ns == "" {
		return admin && !protect.ScopedAdmin(res.Identity)
	}
	if _, denied := policy.DeniedWrite(res.Identity, ns); denied {
		return false
	}
	role := res.Grant.NSRoles[ns]
	return admin || slices.Contains(groups, "k9w:editor") ||
		slices.Contains(groups, kube.ClusterAdminGroup) || role == clusters.RoleEditor || role == clusters.RoleAdmin
}

func (s *alertsAPI) listMutes(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	mutes, err := s.alerts.Mutes(r.Context(), id)
	if err != nil {
		return s.failed(err)
	}
	writeSettingsJSON(w, http.StatusOK, mutes)
	return nil
}

func (s *alertsAPI) muteOpen(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var in struct {
		alerts.AlertObject
		Duration string `json:"duration"`
	}
	if !decodeAlertBody(r, &in) || !in.Valid() {
		return settingsErr(http.StatusBadRequest, "invalid_alert", "Provide a valid alert object.")
	}
	err = s.alerts.MuteOpen(r.Context(), id, in.AlertObject, in.Duration, sess.Username)
	switch {
	case errors.Is(err, alerts.ErrMuteDuration), errors.Is(err, alerts.ErrMuteEvent):
		return settingsErr(http.StatusBadRequest, "invalid_mute_duration", err.Error())
	case errors.Is(err, alerts.ErrMuteInactive), errors.Is(err, alerts.ErrMuteLimit):
		return settingsErr(http.StatusConflict, "cannot_mute", err.Error())
	case err != nil:
		return s.failed(err)
	}
	s.record(r, sess, audit.AlertMute, id, audit.Success, muteAuditObject(in.AlertObject)+" duration="+in.Duration)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *alertsAPI) unmute(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var obj alerts.AlertObject
	if !decodeAlertBody(r, &obj) || !obj.Valid() {
		return settingsErr(http.StatusBadRequest, "invalid_alert", "Provide a valid alert object.")
	}
	if err := s.alerts.Unmute(r.Context(), id, obj); err != nil {
		return s.failed(err)
	}
	s.record(r, sess, audit.AlertUnmute, id, audit.Success, muteAuditObject(obj))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func muteAuditObject(obj alerts.AlertObject) string {
	return "kind=" + obj.Kind + " namespace=" + auditName(obj.Namespace) + " name=" + auditName(obj.Name)
}
