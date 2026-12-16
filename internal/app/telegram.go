package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/server"
)

const telegramRedeemPerMinute = 20

// telegramAPI serves Telegram pairing routes for signed-in users, super-admin
// pairing list/unpair routes, and the public POST that redeems a one-time
// Secret link (ADR 0021).
type telegramAPI struct {
	alerts            *alerts.Service
	svc               *auth.Service
	srv               *server.Server
	audit             audit.Auditor
	now               func() time.Time
	log               *slog.Logger
	redeemLimit       *netLimiter
	noticeTestLimit   *netLimiter
	noticeSwitchLimit *netLimiter
}

// errInvalidSecretLink is the one identical error returned for unknown,
// expired, and already-used Telegram Secret links.
var errInvalidSecretLink = &auth.Error{
	Status:  http.StatusForbidden,
	Code:    "invalid_link",
	Message: "this link is invalid, expired or already used",
}

func (s *telegramAPI) mountAuth(base http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/telegram", s.handlePairing)
	mux.HandleFunc("/api/auth/telegram/code", s.handlePairCode)
	mux.HandleFunc("/api/auth/telegram/confirm", s.handleConfirm)
	mux.HandleFunc("/api/auth/telegram/notices", s.handleNotices)
	mux.HandleFunc("/api/auth/telegram/notices/test", s.handleNoticesTest)
	mux.HandleFunc("/api/auth/telegram-secret", s.handleRedeemSecret)
	mux.HandleFunc("/api/auth/mattermost", s.handleMattermostUnpair)
	mux.Handle("/api/auth/", base)
	return mux
}

func (s *telegramAPI) mountAdmin(adm *http.ServeMux) {
	adm.Handle("GET /api/admin/telegram/pairings", s.svc.AdminOnly(false, s.adminListPairings))
	adm.Handle("DELETE /api/admin/users/{name}/telegram", s.svc.AdminOnly(true, s.adminUnpairTelegram))
	adm.Handle("DELETE /api/admin/users/{name}/mattermost", s.svc.AdminOnly(true, s.adminUnpairMattermost))
}

func (s *telegramAPI) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		auth.WriteError(w, settingsErr(http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json"))
		return false
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil || dec.More() {
		auth.WriteError(w, settingsErr(http.StatusBadRequest, "bad_request", "invalid request body"))
		return false
	}
	return true
}

// authedWrite verifies Origin, CSRF, active session, optional step-up, and
// returns the current AccountState.
func (s *telegramAPI) authedWrite(w http.ResponseWriter, r *http.Request, needStepUp bool) (auth.AccountState, bool) {
	if err := s.svc.CheckRequestOrigin(r); err != nil {
		auth.WriteError(w, err)
		return auth.AccountState{}, false
	}
	sess, err := s.svc.Authenticate(r)
	if err != nil {
		auth.WriteError(w, err)
		return auth.AccountState{}, false
	}
	if err := s.svc.CheckCSRF(r); err != nil {
		auth.WriteError(w, err)
		return auth.AccountState{}, false
	}
	if needStepUp {
		if err := s.svc.CheckStepUp(sess); err != nil {
			auth.WriteError(w, err)
			return auth.AccountState{}, false
		}
	}
	acct, err := s.svc.Account(r.Context(), sess.Username)
	if err != nil {
		auth.WriteError(w, err)
		return auth.AccountState{}, false
	}
	return acct, true
}

func (s *telegramAPI) pairErr(err error) *auth.Error {
	switch {
	case errors.Is(err, alerts.ErrAlreadyPaired):
		return settingsErr(http.StatusConflict, "already_paired", "this account or Telegram user is already paired")
	case errors.Is(err, alerts.ErrNoPendingPair):
		return settingsErr(http.StatusNotFound, "no_pending_pair", "no active pairing code; generate a new one")
	case errors.Is(err, alerts.ErrPairNotClaimed):
		return settingsErr(http.StatusConflict, "pair_not_claimed", "send /pair <code> to the bot in private chat first")
	case errors.Is(err, alerts.ErrPairMismatch):
		return settingsErr(http.StatusConflict, "pair_mismatch", "the Telegram account does not match the pending pairing")
	case errors.Is(err, alerts.ErrPrivateFull):
		return settingsErr(http.StatusConflict, "storage_full", "Telegram pairing storage is full")
	case errors.Is(err, alerts.ErrNoTokenKey):
		return settingsErr(http.StatusNotImplemented, "unavailable", "Telegram pairing is not available on this server")
	default:
		s.log.Error("telegram pairing store", "err", err)
		return settingsErr(http.StatusServiceUnavailable, "unavailable", "Telegram pairing is currently unavailable")
	}
}

func (s *telegramAPI) handlePairing(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		sess, err := s.svc.Authenticate(r)
		if err != nil {
			auth.WriteError(w, err)
			return
		}
		acct, err := s.svc.Account(r.Context(), sess.Username)
		if err != nil {
			auth.WriteError(w, err)
			return
		}
		st, err := s.alerts.GetPairingStatus(r.Context(), acct.Username, acct.ID)
		if err != nil {
			auth.WriteError(w, s.pairErr(err))
			return
		}
		bots := append([]string{}, s.alerts.BotNames(r.Context())...)
		mmBots := append([]string{}, s.alerts.MMBotNames(r.Context())...)
		writeSettingsJSON(w, http.StatusOK, map[string]any{
			"available":   st.Available,
			"paired":      st.Paired,
			"pairing":     st.Pairing,
			"mattermost":  st.Mattermost,
			"pending":     st.Pending,
			"totpEnabled": acct.TOTPEnabled,
			"bots":        bots,
			"mmBots":      mmBots,
			"notices":     s.alerts.NoticesStatus(r.Context(), st.Paired || st.Mattermost.Paired, st.AnyPairing()),
		})
	case http.MethodDelete:
		acct, ok := s.authedWrite(w, r, false)
		if !ok {
			return
		}
		removed, existed, err := s.alerts.UnpairTelegram(r.Context(), acct.Username)
		if err != nil {
			auth.WriteError(w, s.pairErr(err))
			return
		}
		if existed {
			s.audit.Record(audit.Event{
				Time: s.now(), User: acct.Username, SourceIP: s.svc.ClientIP(r),
				Action: audit.TelegramUnpair, Resource: "telegram", Outcome: audit.Success,
				Detail: fmt.Sprintf("tg_user=%d via=web", removed.TGUserID),
			})
			s.notifyUnpaired(r, removed, "")
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, DELETE")
		auth.WriteError(w, settingsErr(http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"))
	}
}

func (s *telegramAPI) handlePairCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodPost:
		acct, ok := s.authedWrite(w, r, true)
		if !ok {
			return
		}
		code, expires, err := s.alerts.StartPairing(r.Context(), acct.Username, acct.ID)
		if err != nil {
			auth.WriteError(w, s.pairErr(err))
			return
		}
		s.audit.Record(audit.Event{
			Time: s.now(), User: acct.Username, SourceIP: s.svc.ClientIP(r),
			Action: audit.TelegramPair, Resource: "telegram", Outcome: audit.Success,
			Detail: "step=code",
		})
		writeSettingsJSON(w, http.StatusOK, map[string]string{
			"code":      code,
			"expiresAt": expires.Format(time.RFC3339),
		})
	case http.MethodDelete:
		acct, ok := s.authedWrite(w, r, false)
		if !ok {
			return
		}
		if err := s.alerts.CancelPairing(r.Context(), acct.Username); err != nil {
			auth.WriteError(w, s.pairErr(err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "POST, DELETE")
		auth.WriteError(w, settingsErr(http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"))
	}
}

func (s *telegramAPI) handleConfirm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		auth.WriteError(w, settingsErr(http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"))
		return
	}
	acct, ok := s.authedWrite(w, r, true)
	if !ok {
		return
	}
	var in struct {
		TGUserID int64  `json:"tgUserId"`
		MMUserID string `json:"mmUserId"`
	}
	if !s.decodeJSON(w, r, &in) {
		return
	}
	in.MMUserID = strings.TrimSpace(in.MMUserID)
	if in.TGUserID > 0 && in.MMUserID != "" {
		auth.WriteError(w, settingsErr(http.StatusBadRequest, "bad_request", "provide either tgUserId or mmUserId, not both"))
		return
	}
	if in.MMUserID != "" {
		p, err := s.alerts.ConfirmMMPairing(r.Context(), acct.Username, acct.ID, in.MMUserID)
		if err != nil {
			auth.WriteError(w, s.pairErr(err))
			return
		}
		s.audit.Record(audit.Event{
			Time: s.now(), User: acct.Username, SourceIP: s.svc.ClientIP(r),
			Action: audit.TelegramPair, Resource: "mattermost", Outcome: audit.Success,
			Detail: fmt.Sprintf("channel=mattermost mm_user=%s step=confirmed", p.MMUserID),
			Agent:  auth.AgentName(r.UserAgent()),
		})
		writeSettingsJSON(w, http.StatusOK, map[string]any{"pairing": p})
		return
	}
	if in.TGUserID <= 0 {
		auth.WriteError(w, settingsErr(http.StatusBadRequest, "bad_request", "tgUserId is required"))
		return
	}
	p, err := s.alerts.ConfirmPairing(r.Context(), acct.Username, acct.ID, in.TGUserID)
	if err != nil {
		auth.WriteError(w, s.pairErr(err))
		return
	}
	s.audit.Record(audit.Event{
		Time: s.now(), User: acct.Username, SourceIP: s.svc.ClientIP(r),
		Action: audit.TelegramPair, Resource: "telegram", Outcome: audit.Success,
		Detail: fmt.Sprintf("tg_user=%d step=confirmed", p.TGUserID),
		Agent:  auth.AgentName(r.UserAgent()),
	})
	writeSettingsJSON(w, http.StatusOK, map[string]any{"pairing": p})
}

func (s *telegramAPI) adminListPairings(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	list, err := s.alerts.ListPairings(r.Context())
	if err != nil {
		return s.pairErr(err)
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{"pairings": list})
	return nil
}

func (s *telegramAPI) adminUnpairTelegram(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	name := r.PathValue("name")
	removed, existed, err := s.alerts.UnpairTelegram(r.Context(), name)
	if err != nil {
		return s.pairErr(err)
	}
	if existed {
		detail := fmt.Sprintf("tg_user=%d via=admin", removed.TGUserID)
		s.audit.Record(audit.Event{
			Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r),
			Action: audit.TelegramUnpair, Resource: "users", Name: name, Outcome: audit.Success,
			Detail: detail,
		})
		s.notifyUnpairedKind(r, removed, sess.Username, alerts.NoticeTelegramUnpaired)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *telegramAPI) adminUnpairMattermost(w http.ResponseWriter, r *http.Request, sess auth.Session) error {
	name := r.PathValue("name")
	removed, existed, err := s.alerts.UnpairMattermost(r.Context(), name)
	if err != nil {
		return s.pairErr(err)
	}
	if existed {
		detail := fmt.Sprintf("channel=mattermost mm_user=%s via=admin", removed.MMUserID)
		s.audit.Record(audit.Event{
			Time: s.now(), User: sess.Username, SourceIP: s.svc.ClientIP(r),
			Action: audit.TelegramUnpair, Resource: "users", Name: name, Outcome: audit.Success,
			Detail: detail,
		})
		s.notifyUnpairedKind(r, removed, sess.Username, alerts.NoticeMattermostUnpaired)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleRedeemSecret serves the public POST /api/auth/telegram-secret endpoint
// (ADR 0021 items 5 & 6). No session is required or created.
func (s *telegramAPI) handleRedeemSecret(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		auth.WriteError(w, settingsErr(http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"))
		return
	}
	if err := s.svc.CheckRequestOrigin(r); err != nil {
		auth.WriteError(w, err)
		return
	}
	ip := s.svc.ClientIP(r)
	ipKey := "unknown"
	if ip.IsValid() {
		ipKey = ip.String()
	}
	if wait, ok := s.redeemLimit.allow(ipKey, s.now()); !ok {
		secs := max(int64((wait+time.Second-1)/time.Second), 1)
		w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
		auth.WriteError(w, settingsErr(http.StatusTooManyRequests, "rate_limited", "too many attempts from your address, try again later"))
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if !s.decodeJSON(w, r, &in) {
		return
	}
	// Always consume the one-time token first, before reading any Secret, whatever
	// the outcome of the downstream gates (ADR 0021 item 6).
	ticket, err := s.alerts.ConsumeSecretTicket(r.Context(), in.Token)
	if err != nil {
		if errors.Is(err, alerts.ErrInvalidTicket) {
			auth.WriteError(w, errInvalidSecretLink)
			return
		}
		auth.WriteError(w, s.pairErr(err))
		return
	}
	// Gate 1: account, pairing and 30-minute window still valid.
	var (
		acct   alerts.AccountInfo
		valid  bool
		via    string
		winMsg string
	)
	if ticket.MMUserID != "" {
		via = fmt.Sprintf("via=mattermost mm_user=%s", ticket.MMUserID)
		winMsg = "your private session is no longer valid; verify in chat and request a new link"
		acct, valid, err = s.alerts.ValidateMMWindow(r.Context(), ticket.Username, ticket.MMUserID, ticket.UserID, ticket.Epoch, ticket.TOTPHash)
	} else {
		via = fmt.Sprintf("via=telegram tg_user=%d", ticket.TGUserID)
		winMsg = "your private Telegram session is no longer valid; verify in Telegram and request a new link"
		acct, valid, err = s.alerts.ValidateWindow(r.Context(), ticket.Username, ticket.TGUserID, ticket.UserID, ticket.Epoch, ticket.TOTPHash)
	}
	if err != nil {
		s.audit.Record(audit.Event{
			Time: s.now(), User: ticket.Username, SourceIP: ip, Action: audit.SecretReveal,
			Resource: "v1/secrets", Namespace: ticket.Namespace, Name: ticket.Name, Outcome: audit.Failure,
			Detail: fmt.Sprintf("%s cluster=%s", via, ticket.Cluster),
		})
		auth.WriteError(w, s.pairErr(err))
		return
	}
	if !valid {
		s.audit.Record(audit.Event{
			Time: s.now(), User: ticket.Username, SourceIP: ip, Action: audit.SecretReveal,
			Resource: "v1/secrets", Namespace: ticket.Namespace, Name: ticket.Name, Outcome: audit.Denied,
			Detail: fmt.Sprintf("%s cluster=%s reason=window_invalid", via, ticket.Cluster),
		})
		auth.WriteError(w, settingsErr(http.StatusForbidden, "window_invalid", winMsg))
		return
	}
	// Gates 2-6 run through server.Server's gate() in exact order:
	// cluster access -> protect -> features.secretReveal -> per-cluster privateSecrets -> RBAC -> audit.
	s.srv.RevealSecretFor(w, r, server.SecretRedeem{
		Identity:  acct.Identity(),
		Cluster:   ticket.Cluster,
		Namespace: ticket.Namespace,
		Name:      ticket.Name,
		Detail:    via,
		ExtraGate: func(ctx context.Context) error {
			st, serr := s.alerts.Settings(ctx, ticket.Cluster)
			if serr != nil || !st.PrivateSecrets {
				return errors.New("private Secret viewing is disabled for this cluster")
			}
			return nil
		},
	})
}

// chatResponse keeps what the server answers, for a caller that is not HTTP.
type chatResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *chatResponse) Header() http.Header { return r.header }
func (r *chatResponse) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

func (r *chatResponse) Write(b []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return r.body.Write(b)
}

// revealForChat reads a Secret that is shown in a private Telegram chat. It
// passes the same gates as a redeemed link, and the switch that allows values
// in the chat, and is audited as secret_reveal with via=telegram-chat.
func (s *telegramAPI) revealForChat(ctx context.Context, t alerts.SecretTicket) (map[string][]byte, error) {
	detail := fmt.Sprintf("via=telegram-chat tg_user=%d", t.TGUserID)
	mm := t.MMUserID != ""
	var acct alerts.AccountInfo
	var valid bool
	var err error
	if mm {
		detail = "via=mattermost-chat mm_user=" + t.MMUserID
		acct, valid, err = s.alerts.ValidateMMWindow(ctx, t.Username, t.MMUserID, t.UserID, t.Epoch, t.TOTPHash)
	} else {
		acct, valid, err = s.alerts.ValidateWindow(ctx, t.Username, t.TGUserID, t.UserID, t.Epoch, t.TOTPHash)
	}
	if err != nil || !valid {
		ev := audit.Event{
			Time: s.now(), User: t.Username, Action: audit.SecretReveal, Resource: "v1/secrets",
			Namespace: t.Namespace, Name: t.Name, Outcome: audit.Failure, Detail: detail + " cluster=" + t.Cluster,
		}
		if err == nil {
			ev.Outcome, ev.Detail = audit.Denied, ev.Detail+" reason=window_invalid"
			err = &alerts.RevealRefused{Reason: "your private session is no longer valid; send a new code"}
		}
		s.audit.Record(ev)
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", http.NoBody)
	if err != nil {
		return nil, err
	}
	w := &chatResponse{header: http.Header{}}
	s.srv.RevealSecretFor(w, r, server.SecretRedeem{
		Identity: acct.Identity(), Cluster: t.Cluster, Namespace: t.Namespace, Name: t.Name, Detail: detail,
		ExtraGate: func(ctx context.Context) error {
			st, serr := s.alerts.Settings(ctx, t.Cluster)
			if serr != nil || !st.PrivateSecrets || (!mm && !st.SecretsInChat) || (mm && !st.MMSecretsInChat) {
				return errors.New("showing Secrets in the private chat is disabled for this cluster")
			}
			return nil
		},
	})
	if w.status != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(w.body.Bytes(), &e) != nil || e.Error.Message == "" {
			return nil, fmt.Errorf("reveal answered %d", w.status)
		}
		return nil, &alerts.RevealRefused{Reason: e.Error.Message}
	}
	var out struct {
		Data map[string][]byte `json:"data"`
	}
	if err := json.Unmarshal(w.body.Bytes(), &out); err != nil {
		return nil, errors.New("the Secret could not be decoded")
	}
	return out.Data, nil
}
