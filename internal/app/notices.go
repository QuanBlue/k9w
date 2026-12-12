package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
)

// telegramNoticeTestsPerMinute bounds self-service test security notices per account.
const telegramNoticeTestsPerMinute = 3

// telegramNoticeSwitchesPerMinute bounds how often an account turns its
// security notices on or off: each change is a write and may send a message.
const telegramNoticeSwitchesPerMinute = 6

// AccountID implements alerts.AccountIDLookup so account security notices can
// verify matchesUserID even while an account is disabled or awaiting a password
// reset (when Account returns ErrAccountInactive).
func (a alertsAuth) AccountID(ctx context.Context, username string) (string, bool, error) {
	id, err := a.svc.AccountID(ctx, username)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			return "", false, nil
		}
		return "", false, err
	}
	return id, true, nil
}

func (t *alertTee) notifyAccount(e audit.Event) {
	svc := t.to.Load()
	if svc == nil {
		return
	}
	if user, n, ok := accountNoticeFromAudit(e); ok {
		svc.NotifyAccount(user, n)
	}
}

func hasDetailToken(detail, want string) bool {
	for _, tok := range strings.Fields(detail) {
		if tok == want {
			return true
		}
	}
	return false
}

func detailValue(detail, key string) string {
	prefix := key + "="
	for _, tok := range strings.Fields(detail) {
		if v, ok := strings.CutPrefix(tok, prefix); ok {
			return v
		}
	}
	return ""
}

// accountNoticeFromAudit maps an audit event to at most one personal account
// security notice (ADR 0025). Only successful security changes plus lockouts
// produce a notice. For administrator actions on another account, only the
// administrator's name and action are kept (never their IP, browser or detail,
// per D5). An administrator acting on their own account produces one notice.
func accountNoticeFromAudit(e audit.Event) (string, alerts.AccountNotice, bool) {
	ip := ""
	if e.SourceIP.IsValid() {
		ip = e.SourceIP.String()
	}
	self := func(kind alerts.NoticeKind) (string, alerts.AccountNotice, bool) {
		if e.User == "" {
			return "", alerts.AccountNotice{}, false
		}
		return e.User, alerts.AccountNotice{
			User:    e.User,
			Kind:    kind,
			At:      e.Time,
			IP:      ip,
			Browser: e.Agent,
		}, true
	}
	admin := func(kind alerts.NoticeKind) (string, alerts.AccountNotice, bool) {
		if e.Outcome != audit.Success || e.Resource != "users" || e.Name == "" {
			return "", alerts.AccountNotice{}, false
		}
		n := alerts.AccountNotice{
			User: e.Name,
			Kind: kind,
			At:   e.Time,
		}
		if e.User == e.Name {
			n.IP = ip
			n.Browser = e.Agent
		} else if e.User != "" {
			n.Actor = e.User
		}
		return e.Name, n, true
	}

	switch e.Action {
	case audit.TOTPVerify, audit.WebAuthnLogin:
		if e.Outcome == audit.Success && hasDetailToken(e.Detail, "device=new") {
			return self(alerts.NoticeNewBrowserSignIn)
		}
	case audit.RecoveryCode:
		if e.Outcome == audit.Success && hasDetailToken(e.Detail, "device=new") {
			return self(alerts.NoticeNewBrowserRecoverySignIn)
		}
	case audit.PasswordChange:
		if e.Outcome == audit.Success {
			return self(alerts.NoticePasswordChanged)
		}
	case audit.TOTPEnroll:
		if e.Outcome != audit.Success {
			return "", alerts.AccountNotice{}, false
		}
		switch detailValue(e.Detail, "step") {
		case "replaced":
			return self(alerts.NoticeTOTPReplaced)
		case "removed":
			return self(alerts.NoticeTOTPRemoved)
		default:
			return self(alerts.NoticeTOTPAdded)
		}
	case audit.WebAuthnRegister:
		if e.Outcome == audit.Success {
			return self(alerts.NoticePasskeyAdded)
		}
	case audit.WebAuthnRename:
		if e.Outcome == audit.Success {
			return self(alerts.NoticePasskeyRenamed)
		}
	case audit.WebAuthnDelete:
		if e.Outcome == audit.Success {
			return self(alerts.NoticePasskeyRemoved)
		}
	case audit.RecoveryCodesRenew:
		if e.Outcome == audit.Success {
			return self(alerts.NoticeRecoveryCodesRenewed)
		}
	case audit.Lockout, audit.LoginCap:
		if e.Outcome == audit.Denied && e.User != "" {
			return self(alerts.NoticeLockout)
		}
	case audit.TelegramPair:
		if e.Outcome == audit.Success && hasDetailToken(e.Detail, "step=confirmed") {
			if hasDetailToken(e.Detail, "channel=mattermost") {
				return self(alerts.NoticeMattermostPaired)
			}
			return self(alerts.NoticeTelegramPaired)
		}
	case audit.UserReset2FA:
		return admin(alerts.NoticeAdminReset2FA)
	case audit.UserPasswd:
		return admin(alerts.NoticeAdminResetPassword)
	case audit.UserDisable:
		return admin(alerts.NoticeAdminDisabled)
	case audit.UserEnable:
		return admin(alerts.NoticeAdminEnabled)
	case audit.UserGroups:
		return admin(alerts.NoticeAdminGroupsChanged)
	}
	return "", alerts.AccountNotice{}, false
}

func (s *telegramAPI) noticeErr(err error) *auth.Error {
	switch {
	case errors.Is(err, alerts.ErrNotPaired):
		return settingsErr(http.StatusConflict, "not_paired", "this account is not paired with Telegram")
	case errors.Is(err, alerts.ErrNoBotConfigured):
		return settingsErr(http.StatusConflict, "no_bot", "no Telegram bot is configured on this server")
	default:
		return s.pairErr(err)
	}
}

// notifyUnpaired queues an unpair notice using the Pairing that Unpair just
// removed from the store. actor is non-empty when an admin unpaired the account.
func (s *telegramAPI) notifyUnpaired(r *http.Request, removed alerts.Pairing, actor string) {
	s.notifyUnpairedKind(r, removed, actor, alerts.NoticeTelegramUnpaired)
}

func (s *telegramAPI) notifyUnpairedKind(r *http.Request, removed alerts.Pairing, actor string, kind alerts.NoticeKind) {
	n := alerts.AccountNotice{
		User: removed.Username,
		Kind: kind,
		At:   s.now(),
	}
	if actor != "" && actor != removed.Username {
		n.Actor = actor
	} else {
		if ip := s.svc.ClientIP(r); ip.IsValid() {
			n.IP = ip.String()
		}
		n.Browser = auth.AgentName(r.UserAgent())
	}
	s.alerts.NotifyUnpaired(removed, n)
}

// handleNotices serves PUT /api/auth/telegram/notices {"security": bool}.
// Turning notices OFF requires a recent step-up and sends one last notice;
// turning notices ON does not require a step-up (D4, ADR 0025).
func (s *telegramAPI) handleNotices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", http.MethodPut)
		auth.WriteError(w, settingsErr(http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"))
		return
	}
	if err := s.svc.CheckRequestOrigin(r); err != nil {
		auth.WriteError(w, err)
		return
	}
	sess, err := s.svc.Authenticate(r)
	if err != nil {
		auth.WriteError(w, err)
		return
	}
	if err := s.svc.CheckCSRF(r); err != nil {
		auth.WriteError(w, err)
		return
	}
	var in struct {
		Security *bool `json:"security"`
	}
	if !s.decodeJSON(w, r, &in) {
		return
	}
	if in.Security == nil {
		auth.WriteError(w, settingsErr(http.StatusBadRequest, "bad_request", `the request must be {"security": true or false}`))
		return
	}
	if !*in.Security {
		if err := s.svc.CheckStepUp(sess); err != nil {
			auth.WriteError(w, err)
			return
		}
	}
	if s.noticeSwitchLimit != nil {
		if wait, allowed := s.noticeSwitchLimit.allow(sess.Username, s.now()); !allowed {
			w.Header().Set("Retry-After", strconv.FormatInt(max(int64((wait+time.Second-1)/time.Second), 1), 10))
			auth.WriteError(w, settingsErr(http.StatusTooManyRequests, "rate_limited", "too many changes; wait a minute"))
			return
		}
	}
	acct, err := s.svc.Account(r.Context(), sess.Username)
	if err != nil {
		auth.WriteError(w, err)
		return
	}
	p, changed, err := s.alerts.SetSecurityNotices(r.Context(), acct.Username, acct.ID, *in.Security)
	if err != nil {
		auth.WriteError(w, s.noticeErr(err))
		return
	}
	state := "off"
	if *in.Security {
		state = "on"
	}
	ip := s.svc.ClientIP(r)
	s.audit.Record(audit.Event{
		Time: s.now(), User: acct.Username, SourceIP: ip,
		Action: audit.TelegramNotices, Resource: "telegram", Outcome: audit.Success,
		Detail: fmt.Sprintf("%s security=%s", pairingAuditTarget(p), state),
	})
	if changed && !*in.Security {
		ipStr := ""
		if ip.IsValid() {
			ipStr = ip.String()
		}
		s.alerts.NotifyNoticesOff(p, alerts.AccountNotice{
			User:    acct.Username,
			Kind:    alerts.NoticeNoticesOff,
			At:      s.now(),
			IP:      ipStr,
			Browser: auth.AgentName(r.UserAgent()),
		})
	}
	writeSettingsJSON(w, http.StatusOK, s.alerts.NoticesStatus(r.Context(), true, &p))
}

// decodeEmptyJSON accepts either an empty body or an empty JSON object "{}"
// and rejects any fields or free text.
func (s *telegramAPI) decodeEmptyJSON(w http.ResponseWriter, r *http.Request) bool {
	b, err := io.ReadAll(io.LimitReader(r.Body, 4<<10+1))
	if err != nil {
		auth.WriteError(w, settingsErr(http.StatusBadRequest, "bad_request", "invalid request body"))
		return false
	}
	if len(b) > 4<<10 {
		auth.WriteError(w, settingsErr(http.StatusRequestEntityTooLarge, "body_too_large", "request body is too large"))
		return false
	}
	if ct := r.Header.Get("Content-Type"); ct != "" || len(bytes.TrimSpace(b)) > 0 {
		if mt, _, err := mime.ParseMediaType(ct); err != nil || mt != "application/json" {
			auth.WriteError(w, settingsErr(http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json"))
			return false
		}
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return true
	}
	var empty struct{}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&empty); err != nil {
		auth.WriteError(w, settingsErr(http.StatusBadRequest, "bad_request", "this endpoint accepts no parameters"))
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		auth.WriteError(w, settingsErr(http.StatusBadRequest, "bad_request", "this endpoint accepts no parameters"))
		return false
	}
	return true
}

// handleNoticesTest serves POST /api/auth/telegram/notices/test. It sends one
// fixed test notice to the caller's paired private Telegram chat (rate limited,
// no free text, audited).
func (s *telegramAPI) handleNoticesTest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		auth.WriteError(w, settingsErr(http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"))
		return
	}
	acct, ok := s.authedWrite(w, r, false)
	if !ok {
		return
	}
	if !s.decodeEmptyJSON(w, r) {
		return
	}
	if s.noticeTestLimit != nil {
		if wait, allowed := s.noticeTestLimit.allow(acct.Username, s.now()); !allowed {
			secs := max(int64((wait+time.Second-1)/time.Second), 1)
			w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
			auth.WriteError(w, settingsErr(http.StatusTooManyRequests, "rate_limited", "too many test messages; wait a minute"))
			return
		}
	}
	p, err := s.alerts.SendTestNotice(r.Context(), acct.Username, acct.ID)
	if err != nil {
		if errors.Is(err, alerts.ErrNotPaired) || errors.Is(err, alerts.ErrNoBotConfigured) || errors.Is(err, alerts.ErrNoTokenKey) {
			if s.noticeTestLimit != nil {
				s.noticeTestLimit.refund(acct.Username)
			}
			auth.WriteError(w, s.noticeErr(err))
			return
		}
		if p.TGUserID > 0 || p.MMUserID != "" {
			s.audit.Record(audit.Event{
				Time: s.now(), User: acct.Username, SourceIP: s.svc.ClientIP(r),
				Action: audit.TelegramNoticeTest, Resource: "telegram", Outcome: audit.Failure,
				Detail: pairingAuditTarget(p),
			})
			auth.WriteError(w, settingsErr(http.StatusBadGateway, "telegram_failed", strings.TrimPrefix(err.Error(), "alerts: ")))
			return
		}
		auth.WriteError(w, s.noticeErr(err))
		return
	}
	s.audit.Record(audit.Event{
		Time: s.now(), User: acct.Username, SourceIP: s.svc.ClientIP(r),
		Action: audit.TelegramNoticeTest, Resource: "telegram", Outcome: audit.Success,
		Detail: pairingAuditTarget(p),
	})
	w.WriteHeader(http.StatusNoContent)
}
