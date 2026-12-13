package app

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
)

// Mattermost-compatible admin routes and pairing unpair handler (ADR 0026).

func normDelivery(d string) string {
	return strings.TrimSpace(d)
}

// mmError maps Mattermost-compatible configuration errors; none carries the token.
func (s *alertsAPI) mmError(err error) error {
	switch {
	case errors.Is(err, alerts.ErrInvalid):
		return settingsErr(http.StatusBadRequest, "invalid_mattermost", strings.TrimPrefix(err.Error(), alerts.ErrInvalid.Error()+": "))
	case errors.Is(err, alerts.ErrConfigFromFile):
		return settingsErr(http.StatusConflict, "config_from_file", "the Mattermost-compatible configuration comes from the deployment (alerts.mattermostCompatible.*); change it there")
	case errors.Is(err, alerts.ErrTokenFromFile):
		return settingsErr(http.StatusConflict, "token_from_file", "the bot token comes from the deployment (alerts.mattermostCompatible.*); change it there")
	case errors.Is(err, alerts.ErrNoTokenKey):
		return settingsErr(http.StatusNotImplemented, "token_unavailable", "this installation has no key to store a bot token with")
	}
	return s.failed(err)
}

func (s *alertsAPI) putMattermost(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var in alerts.MMConfigInput
	if !decodeAlertBody(r, &in) {
		return settingsErr(http.StatusBadRequest, "invalid_mattermost", "the request is not a valid Mattermost-compatible configuration")
	}
	if err := s.alerts.SetMattermost(r.Context(), id, in, sess.Username); err != nil {
		return s.mmError(err)
	}
	s.record(r, sess, audit.AlertToken, id, audit.Success, "channel=mattermost set")
	return s.writeView(w, r, id)
}

func (s *alertsAPI) deleteMattermost(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	if err := s.alerts.ClearMattermost(r.Context(), id); err != nil {
		return s.mmError(err)
	}
	s.record(r, sess, audit.AlertToken, id, audit.Success, "channel=mattermost cleared")
	return s.writeView(w, r, id)
}

func (s *alertsAPI) testMattermost(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	id, err := s.target(r)
	if err != nil {
		return err
	}
	if s.alerts == nil {
		return errAlertsOff
	}
	var in struct {
		APIURL         string `json:"apiUrl"`
		WSURL          string `json:"wsUrl,omitempty"`
		ChannelID      string `json:"channelId,omitempty"`
		Token          string `json:"token,omitempty"`
		AlertChannelID string `json:"alertChannelId,omitempty"`
	}
	if !decodeAlertBody(r, &in) {
		return settingsErr(http.StatusBadRequest, "invalid_mattermost", "the request is not a valid Mattermost-compatible configuration")
	}
	if s.limit != nil {
		if _, ok := s.limit.allow(sess.Username, s.now()); !ok {
			return settingsErr(http.StatusTooManyRequests, "rate_limited", "too many connection tests; wait a minute")
		}
	}
	res, err := s.alerts.TestMattermostFor(r.Context(), id, in.AlertChannelID, alerts.MMConfigInput{
		APIURL:    in.APIURL,
		WSURL:     in.WSURL,
		ChannelID: in.ChannelID,
		Token:     in.Token,
	})
	if err != nil {
		return s.mmError(err)
	}
	outcome := audit.Success
	if !res.OK {
		outcome = audit.Failure
	}
	s.record(r, sess, audit.AlertToken, id, outcome, "channel=mattermost test")
	if !res.OK {
		out := map[string]any{"ok": false, "error": res.Error}
		if res.BotName != "" {
			out["botName"] = res.BotName
		}
		writeSettingsJSON(w, http.StatusOK, out)
		return nil
	}
	out := map[string]any{
		"ok":      true,
		"botName": res.BotName,
		"ms":      res.Took.Milliseconds(),
	}
	if res.ChannelName != "" {
		out["channelName"] = res.ChannelName
	}
	writeSettingsJSON(w, http.StatusOK, out)
	return nil
}

// handleMattermostUnpair serves DELETE /api/auth/mattermost using the same
// session, Origin, and CSRF rules as DELETE /api/auth/telegram.
func (s *telegramAPI) handleMattermostUnpair(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodDelete {
		w.Header().Set("Allow", http.MethodDelete)
		auth.WriteError(w, settingsErr(http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"))
		return
	}
	acct, ok := s.authedWrite(w, r, false)
	if !ok {
		return
	}
	removed, existed, err := s.alerts.UnpairMattermost(r.Context(), acct.Username)
	if err != nil {
		auth.WriteError(w, s.pairErr(err))
		return
	}
	if existed {
		s.audit.Record(audit.Event{
			Time: s.now(), User: acct.Username, SourceIP: s.svc.ClientIP(r),
			Action: audit.TelegramUnpair, Resource: "mattermost", Outcome: audit.Success,
			Detail: fmt.Sprintf("channel=mattermost mm_user=%s via=web", removed.MMUserID),
		})
		s.notifyUnpairedKind(r, removed, "", alerts.NoticeMattermostUnpaired)
	}
	w.WriteHeader(http.StatusNoContent)
}

func pairingAuditTarget(p alerts.Pairing) string {
	if p.TGUserID > 0 {
		return fmt.Sprintf("tg_user=%d", p.TGUserID)
	}
	return fmt.Sprintf("channel=mattermost mm_user=%s", p.MMUserID)
}
