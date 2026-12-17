package alerts

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	privateUnavailableHTML = "⚠️ <b>Private chat unavailable</b>\nChat pairing and private Secret viewing are not available right now."
	accountInactiveHTML    = "⛔ <b>Account unavailable</b>\nYour k9w account is disabled, needs a password change, or has disallowed groups.\nSign in to k9w to check your account."
	privateChatOffHTML     = "ℹ️ <b>Assistant disabled</b>\nQuestions from Telegram are turned off for this cluster."
	noTOTPHTML             = "⚠️ <b>Authenticator app (TOTP) required</b>\nYour k9w account does not have TOTP enabled.\nAdd an authenticator app in k9w first — passkeys cannot be used in Telegram."
	privateLockedHTML      = "🔒 <b>Private session locked</b>\nSend your 6-digit k9w authenticator code (TOTP) to open a 30-min window."
)

type pairCheck uint8

const (
	pairOK pairCheck = iota
	pairNone
	pairInactive
	pairUnavailable
)

func (s *Service) privateAvailable() bool { return len(s.o.TokenKey) == store.KeySize }

// otpOf is the code in a message that holds nothing else: apps show it as
// "123 456", and such a message must never reach the assistant as a question.
func otpOf(s string) (string, bool) {
	code := strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' || r == '\u00a0' {
			return -1
		}
		return r
	}, s)
	return code, isSixDigits(code)
}

func isSixDigits(s string) bool {
	if len(s) != 6 {
		return false
	}
	for i := 0; i < 6; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func splitSecretRef(s string) (ns, name string, ok bool) {
	ns, name, cut := strings.Cut(s, "/")
	if !cut || strings.Contains(name, "/") || !kube.ValidNamespace(ns) || !kube.ValidName(name) {
		return "", "", false
	}
	return ns, name, true
}

func parseSecretArgs(rest string, allowed []string) (cluster, ns, name string, needCluster, ok bool) {
	fields := strings.Fields(rest)
	switch len(fields) {
	case 1:
		ns, name, ok = splitSecretRef(fields[0])
		if !ok || len(allowed) == 0 {
			return "", "", "", false, false
		}
		if len(allowed) == 1 {
			return allowed[0], ns, name, false, true
		}
		return "", ns, name, true, true
	case 2:
		if !slices.Contains(allowed, fields[0]) {
			return "", "", "", false, false
		}
		ns, name, ok = splitSecretRef(fields[1])
		if !ok {
			return "", "", "", false, false
		}
		return fields[0], ns, name, false, true
	default:
		return "", "", "", false, false
	}
}

func formatSecretUsage(clusters []string) string {
	if len(clusters) > 1 {
		return "ℹ️ <b>Usage</b>\n<code>/secret [cluster] &lt;namespace&gt;/&lt;name&gt;</code>"
	}
	return "ℹ️ <b>Usage</b>\n<code>/secret &lt;namespace&gt;/&lt;name&gt;</code>"
}

func waitMinutes(d time.Duration) int {
	return max(int((d+time.Minute-1)/time.Minute), 1)
}

func (s *Service) auditUserForTG(ctx context.Context, tgUserID int64) string {
	if p, ok, err := s.PairingByTG(ctx, tgUserID); err == nil && ok {
		return p.Username
	}
	return "telegram"
}

func (s *Service) checkPairedAccount(ctx context.Context, tgUserID int64) (Pairing, AccountInfo, pairCheck, error) {
	if s.o.Auth == nil || !s.privateAvailable() {
		return Pairing{}, AccountInfo{}, pairUnavailable, nil
	}
	p, found, err := s.PairingByTG(ctx, tgUserID)
	if err != nil {
		return Pairing{}, AccountInfo{}, pairUnavailable, err
	}
	if !found {
		return Pairing{}, AccountInfo{}, pairNone, nil
	}
	acct, err := s.o.Auth.Account(ctx, p.Username)
	if err != nil {
		if errors.Is(err, ErrAccountInactive) {
			return p, AccountInfo{}, pairInactive, nil
		}
		return p, AccountInfo{}, pairUnavailable, err
	}
	if !matchesUserID(p.UserID, acct.ID) {
		return p, AccountInfo{}, pairInactive, nil
	}
	return p, acct, pairOK, nil
}

func (s *Service) windowValid(ctx context.Context, p Pairing, acct AccountInfo) (AuthWindow, bool, error) {
	win, ok, err := s.GetAuthWindow(ctx, p.Username)
	if err != nil || !ok {
		return AuthWindow{}, false, err
	}
	if win.TGUserID != p.TGUserID || win.UserID != acct.ID || win.Epoch != acct.SessionEpoch ||
		!acct.TOTPEnabled || win.TOTPHash == "" || win.TOTPHash != acct.TOTPFingerprint {
		return AuthWindow{}, false, nil
	}
	return win, true, nil
}

// ValidateWindow checks that username is currently paired with tgUserID, has an
// active matching account, and has an open 30-minute window whose ID, epoch and
// TOTP fingerprint still match. Used when redeeming a Secret link (ADR item 6).
func (s *Service) ValidateWindow(ctx context.Context, username string, tgUserID int64, ticketUserID string, ticketEpoch uint64, ticketTOTPHash string) (AccountInfo, bool, error) {
	if s.o.Auth == nil || !s.privateAvailable() {
		return AccountInfo{}, false, nil
	}
	p, found, err := s.PairingByTG(ctx, tgUserID)
	if err != nil {
		return AccountInfo{}, false, err
	}
	if !found || p.Username != username {
		return AccountInfo{}, false, nil
	}
	acct, err := s.o.Auth.Account(ctx, username)
	if err != nil {
		if errors.Is(err, ErrAccountInactive) {
			return AccountInfo{}, false, nil
		}
		return AccountInfo{}, false, err
	}
	if !matchesUserID(p.UserID, acct.ID) ||
		acct.ID != ticketUserID || acct.SessionEpoch != ticketEpoch ||
		!acct.TOTPEnabled || acct.TOTPFingerprint == "" || acct.TOTPFingerprint != ticketTOTPHash {
		return AccountInfo{}, false, nil
	}
	if _, ok, err := s.windowValid(ctx, p, acct); err != nil || !ok {
		return AccountInfo{}, false, err
	}
	return acct, true, nil
}

// ---- codes sent to a group by mistake ----

// onGroupPair handles /pair in a group: it removes the message, voids the code
// and points to the private chat. linked: the group belongs to a cluster (an
// unknown group gets no answer).
func (s *Service) onGroupPair(ctx context.Context, c *client, self botSelf, m *tgMessage, code string, linked bool) {
	deleted := c.deleteMessage(ctx, m.Chat.ID, m.MessageID)
	voided := false
	if code != "" && s.privateAvailable() {
		var err error
		if voided, err = s.voidPairCode(ctx, code); err != nil {
			s.log.Warn("alerts: cannot void a pairing code sent to a group", "err", err)
		}
		if voided {
			s.o.Audit.Record(audit.Event{
				Time: s.now(), User: "telegram", Action: audit.TelegramPair, Resource: "telegram",
				Outcome: audit.Denied, Detail: fmt.Sprintf("tg_user=%d group=%d reason=code_in_group", m.From.ID, m.Chat.ID),
			})
		}
	}
	if !linked {
		return
	}
	html := "🔐 <b>Pair in a private chat, not in this group</b>\n"
	if voided {
		html += "Everyone here could read that code, so k9w has cancelled it.\nGenerate a new one in k9w and send it in the private chat."
	} else {
		html += "Generate a code in k9w and send it in the private chat."
	}
	s.sendToPrivate(ctx, c, self, m.Chat.ID, html, code != "" && !deleted)
}

// onGroupCode handles a 6-digit code addressed to the bot in a group.
func (s *Service) onGroupCode(ctx context.Context, c *client, self botSelf, m *tgMessage) {
	deleted := c.deleteMessage(ctx, m.Chat.ID, m.MessageID)
	s.sendToPrivate(ctx, c, self, m.Chat.ID, "🔐 <b>Send codes in a private chat, not in this group</b>\nWait for the next 6-digit authenticator code and send it in the private chat.", !deleted)
}

// sendHelp answers /help in a group, with a button to the private chat.
func (s *Service) sendHelp(ctx context.Context, c *client, self botSelf, m *tgMessage, clusters []string) {
	var buttons []button
	if self.name != "" && s.privateAvailable() {
		buttons = []button{{Text: "Open private chat", URL: "https://t.me/" + self.name + "?start=help"}}
	}
	if _, err := c.send(ctx, m.Chat.ID, formatHelp(clusters, self), m.MessageID, buttons); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot reply in Telegram", "err", err)
	}
}

// sendToPrivate answers in a group with a button that opens the private chat.
// undeleted: the message with the code is still there, and why.
func (s *Service) sendToPrivate(ctx context.Context, c *client, self botSelf, chat int64, html string, undeleted bool) {
	if undeleted {
		html += "\n\n⚠️ <b>Delete your message</b>\nI could not delete it. Make me a group admin with <b>delete messages</b> to do it automatically."
	}
	var buttons []button
	if self.name != "" {
		buttons = append(buttons, button{Text: "Open private chat", URL: "https://t.me/" + self.name + "?start=pair"})
	}
	if _, err := c.send(ctx, chat, html, 0, buttons); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot reply in Telegram", "err", err)
	}
}

// ---- group /secret & refusal button ----

func (s *Service) onGroupSecret(ctx context.Context, c *client, tokHash string, self botSelf, m *tgMessage, linkedClusters []string, rest string) {
	if m.From.IsBot {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, "⚠️ <b>Personal account required</b>\nAnonymous admins and bots cannot request Secrets.\nSend <code>/secret</code> from your personal Telegram account.")
		return
	}
	cluster, ns, name, needCluster, ok := parseSecretArgs(rest, linkedClusters)
	if !ok {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, formatSecretUsage(linkedClusters))
		return
	}
	if needCluster {
		s.sendClusterPick(ctx, c, tokHash, m.Chat.ID, m.MessageID, m.From.ID, ns, name, linkedClusters)
		return
	}
	req, ok := s.storeSecretRequest(ctx, c, m.Chat.ID, m.MessageID, m.From.ID, tokHash, cluster, ns, name)
	if !ok {
		return
	}
	s.sendGroupSecretButton(ctx, c, self, m.Chat.ID, m.MessageID, *m.From, req)
}

func (s *Service) sendClusterPick(ctx context.Context, c *client, tokHash string, chatID, replyTo, tgUserID int64, ns, name string, choices []string) {
	if !s.privateAvailable() {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return
	}
	req, err := s.CreateSecretRequest(ctx, SecretRequest{
		TGUserID:  tgUserID,
		BotHash:   tokHash,
		Namespace: ns,
		Name:      name,
		Choices:   choices,
	})
	if err != nil {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return
	}
	buttons := make([]button, 0, len(choices))
	for i, cid := range choices {
		buttons = append(buttons, button{Text: cid, Data: fmt.Sprintf("secpick:%s:%d", req.ID, i)})
	}
	html := "🔐 <b>Choose a cluster</b>\nSecret: <code>" + escape(ns+"/"+name) + "</code>"
	if _, err := c.send(ctx, chatID, html, replyTo, buttons); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot send cluster picker", "err", err)
	}
}

func (s *Service) storeSecretRequest(ctx context.Context, c *client, chatID, replyTo, tgUserID int64, tokHash, cluster, ns, name string) (SecretRequest, bool) {
	st, err := s.Settings(ctx, cluster)
	if err != nil {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return SecretRequest{}, false
	}
	auditUser := s.auditUserForTG(ctx, tgUserID)
	if !st.PrivateSecrets {
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: auditUser, Action: audit.TelegramSecretRequest, Resource: "v1/secrets",
			Namespace: ns, Name: name, Outcome: audit.Denied,
			Detail: fmt.Sprintf("tg_user=%d cluster=%s reason=disabled", tgUserID, cluster),
		})
		s.reply(ctx, c, chatID, replyTo, "ℹ️ <b>Private Secret viewing is off</b>\nCluster: <code>"+escape(cluster)+"</code>\nOpen k9w to view this Secret.")
		return SecretRequest{}, false
	}
	if !s.privateAvailable() {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return SecretRequest{}, false
	}
	req, err := s.CreateSecretRequest(ctx, SecretRequest{
		TGUserID:  tgUserID,
		BotHash:   tokHash,
		Cluster:   cluster,
		Namespace: ns,
		Name:      name,
	})
	if err != nil {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return SecretRequest{}, false
	}
	return req, true
}

func (s *Service) sendGroupSecretButton(ctx context.Context, c *client, self botSelf, chatID, replyTo int64, from tgUser, req SecretRequest) {
	st, err := s.Settings(ctx, req.Cluster)
	if err != nil {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return
	}
	auditUser := s.auditUserForTG(ctx, from.ID)
	if !st.PrivateSecrets {
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: auditUser, Action: audit.TelegramSecretRequest, Resource: "v1/secrets",
			Namespace: req.Namespace, Name: req.Name, Outcome: audit.Denied,
			Detail: fmt.Sprintf("tg_user=%d cluster=%s reason=disabled", from.ID, req.Cluster),
		})
		s.reply(ctx, c, chatID, replyTo, "ℹ️ <b>Private Secret viewing is off</b>\nCluster: <code>"+escape(req.Cluster)+"</code>\nOpen k9w to view this Secret.")
		return
	}
	if self.name == "" {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return
	}
	s.o.Audit.Record(audit.Event{
		Time: s.now(), User: auditUser, Action: audit.TelegramSecretRequest, Resource: "v1/secrets",
		Namespace: req.Namespace, Name: req.Name, Outcome: audit.Success,
		Detail: fmt.Sprintf("tg_user=%d cluster=%s", from.ID, req.Cluster),
	})
	// Neutral wording: never hints whether the Secret exists or what rights the person has.
	html := "🔐 <b>View Secret privately</b>\nSecret: <code>" + escape(req.Namespace+"/"+req.Name) + "</code> · cluster <code>" + escape(req.Cluster) + "</code>\nOnly you can use the button below (valid 15 min)."
	btn := []button{{Text: "View Secret privately", URL: "https://t.me/" + self.name + "?start=v_" + req.ID}}
	if _, err := c.send(ctx, chatID, html, replyTo, btn); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot send secret button", "cluster", req.Cluster, "err", err)
	}
}

func (s *Service) makeRefusalSecretButton(ctx context.Context, q ask, ref SecretRef) *button {
	if !kube.ValidNamespace(ref.Namespace) || !kube.ValidName(ref.Name) || !s.privateAvailable() {
		return nil
	}
	req, err := s.CreateSecretRequest(ctx, SecretRequest{
		TGUserID:  q.user.ID,
		BotHash:   q.botHash,
		Cluster:   q.cluster,
		Namespace: ref.Namespace,
		Name:      ref.Name,
	})
	if err != nil {
		return nil
	}
	auditUser := q.username
	if auditUser == "" {
		auditUser = s.auditUserForTG(ctx, q.user.ID)
	}
	s.o.Audit.Record(audit.Event{
		Time: s.now(), User: auditUser, Action: audit.TelegramSecretRequest, Resource: "v1/secrets",
		Namespace: ref.Namespace, Name: ref.Name, Outcome: audit.Success,
		Detail: fmt.Sprintf("tg_user=%d cluster=%s via=assistant", q.user.ID, q.cluster),
	})
	return &button{Text: "View Secret privately", URL: "https://t.me/" + q.botName + "?start=v_" + req.ID}
}

func (s *Service) onSecretPickCallback(ctx context.Context, c *client, tokHash string, self botSelf, cb *tgCallback, allowedClusters []string, isPrivate bool, answer func(string)) {
	if cb.From.IsBot {
		answer("Bots cannot request Secrets.")
		return
	}
	rest := strings.TrimPrefix(cb.Data, "secpick:")
	reqID, idxStr, ok := strings.Cut(rest, ":")
	idx, err := strconv.Atoi(idxStr)
	if !ok || err != nil || reqID == "" {
		answer("Invalid selection.")
		return
	}
	req, found, err := s.GetSecretRequest(ctx, reqID)
	if err != nil || !found {
		answer("This request has expired. Run /secret again.")
		return
	}
	if req.TGUserID != cb.From.ID {
		answer("This request belongs to someone else.")
		return
	}
	if req.BotHash != tokHash {
		answer("This request cannot be used with this bot.")
		return
	}
	if idx < 0 || idx >= len(req.Choices) {
		answer("Invalid cluster choice.")
		return
	}
	cluster := req.Choices[idx]
	if !slices.Contains(allowedClusters, cluster) {
		answer("That cluster is not served by this bot.")
		return
	}
	updated, picked, err := s.PickSecretRequestCluster(ctx, reqID, cb.From.ID, tokHash, idx)
	if err != nil || !picked {
		answer("This request has expired.")
		return
	}
	if !isPrivate {
		answer("Selected " + cluster)
		s.sendGroupSecretButton(ctx, c, self, cb.Message.Chat.ID, cb.Message.MessageID, cb.From, updated)
		return
	}
	answer("Selected " + cluster)
	p, acct, state, _ := s.checkPairedAccount(ctx, cb.From.ID)
	if !s.replyIfNotPaired(ctx, c, cb.Message.Chat.ID, cb.Message.MessageID, state) {
		return
	}
	s.handlePrivateSecretRequest(ctx, c, tokHash, cb.Message.Chat.ID, cb.Message.MessageID, p, acct, updated)
}

// ---- private chat ----

func (s *Service) replyPairSteps(ctx context.Context, c *client, chatID, replyTo int64) {
	s.replyPairStepsMsg(ctx, s.tgMessenger(c), formatTGID(chatID), formatTGID(replyTo))
}

func (s *Service) replyPairStepsMsg(ctx context.Context, m messenger, chatID, replyTo string) {
	href, buttonOK := s.appPageURL(pathProfileTelegram)
	var buttons []button
	fallback := ""
	if href != "" {
		if m.Kind() != ChannelMattermost && buttonOK {
			buttons = []button{{Text: "Open k9w Telegram settings", URL: href}}
		} else {
			fallback = href
		}
	}
	if _, err := m.Send(ctx, chatID, m.FromHTML(formatPairSteps(fallback)), replyTo, buttons); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot reply in chat", "channel", m.Kind(), "err", err)
	}
}

func (s *Service) replyIfNotPaired(ctx context.Context, c *client, chatID, replyTo int64, state pairCheck) bool {
	return s.replyIfNotPairedMsg(ctx, s.tgMessenger(c), formatTGID(chatID), formatTGID(replyTo), state)
}

func (s *Service) replyIfNotPairedMsg(ctx context.Context, m messenger, chatID, replyTo string, state pairCheck) bool {
	switch state {
	case pairOK:
		return true
	case pairNone:
		s.replyPairStepsMsg(ctx, m, chatID, replyTo)
	case pairInactive:
		s.replyWithLinkMsg(ctx, m, chatID, replyTo, accountInactiveHTML, "", "Open k9w")
	default:
		s.replyMsg(ctx, m, chatID, replyTo, privateUnavailableHTML)
	}
	return false
}

func (s *Service) onPrivateMessage(ctx context.Context, c *client, tokHash string, self botSelf, m *tgMessage, clusterIDs []string) {
	text := strings.TrimSpace(m.Text)
	cmd, rest, isCmd := command(text, self.name)
	otp, isOTP := otpOf(text)
	if m.edited && (isOTP || strings.HasPrefix(text, "/")) && !editedPrivateSecret(m, self.name) {
		return
	}
	if ok, first := s.direct.allow(m.From.ID, s.now()); !ok {
		if first {
			s.reply(ctx, c, m.Chat.ID, m.MessageID, formatRateLimited(fmt.Sprintf("You may send %d messages a minute. Try again shortly.", directPerMinute)))
		}
		return
	}
	switch {
	case isCmd && cmd == "/pair":
		s.onPrivatePair(ctx, c, tokHash, m, rest)
	case isOTP:
		s.onPrivateOTP(ctx, c, tokHash, m, otp, clusterIDs)
	case isCmd && cmd == "/lock":
		s.onPrivateLock(ctx, c, m)
	case isCmd && cmd == "/unpair":
		s.onPrivateUnpair(ctx, c, m)
	case isCmd && cmd == "/start":
		if reqID, ok := strings.CutPrefix(rest, "v_"); ok && reqID != "" {
			s.onPrivateStartSecret(ctx, c, tokHash, m, reqID, clusterIDs)
			return
		}
		s.onPrivateHelp(ctx, c, m, clusterIDs)
	case isCmd && cmd == "/help":
		s.onPrivateHelp(ctx, c, m, clusterIDs)
	case isCmd && cmd == "/secret":
		s.onPrivateSecret(ctx, c, tokHash, m, rest, clusterIDs)
	case isCmd && (cmd == "/new" || cmd == "/reset"):
		s.onPrivateNew(ctx, c, tokHash, m)
	case isCmd || strings.HasPrefix(text, "/"):
		s.onPrivateHelp(ctx, c, m, clusterIDs)
	default:
		s.onPrivateQuestion(ctx, c, tokHash, self, m, text, clusterIDs)
	}
}

func (s *Service) onPrivatePair(ctx context.Context, c *client, tokHash string, m *tgMessage, code string) {
	// Best-effort tidy of the pair code message.
	c.deleteMessage(ctx, m.Chat.ID, m.MessageID)
	if code == "" {
		s.replyPairSteps(ctx, c, m.Chat.ID, 0)
		return
	}
	if s.o.Auth == nil || !s.privateAvailable() {
		s.reply(ctx, c, m.Chat.ID, 0, privateUnavailableHTML)
		return
	}
	username, wait, err := s.claimPairCode(ctx, code, m.From.ID, m.From.Username, m.From.display(), tokHash)
	switch {
	case err == nil:
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: username, Action: audit.TelegramPair, Resource: "telegram",
			Outcome: audit.Success, Detail: fmt.Sprintf("tg_user=%d step=claimed", m.From.ID),
		})
		s.replyWithLink(ctx, c, m.Chat.ID, 0, "✅ <b>Code accepted</b>\n<b>Account:</b> <code>"+escape(username)+"</code> · <b>Telegram ID:</b> <code>"+strconv.FormatInt(m.From.ID, 10)+"</code>\nReturn to k9w, check your Telegram name and ID, and confirm.", pathProfileTelegram, "Open k9w Telegram settings")
	case errors.Is(err, ErrPrivateRateLimit):
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: "telegram", Action: audit.TelegramPair, Resource: "telegram",
			Outcome: audit.Denied, Detail: fmt.Sprintf("tg_user=%d reason=rate_limited", m.From.ID),
		})
		s.reply(ctx, c, m.Chat.ID, 0, fmt.Sprintf("⏳ <b>Too many wrong codes</b>\nTry again in %d min.", waitMinutes(wait)))
	case errors.Is(err, ErrAlreadyPaired):
		s.reply(ctx, c, m.Chat.ID, 0, "ℹ️ <b>Already paired</b>\nThis Telegram account is already paired with k9w.\nSend /unpair first to pair a different account.")
	case errors.Is(err, ErrNoPendingPair):
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: "telegram", Action: audit.TelegramPair, Resource: "telegram",
			Outcome: audit.Denied, Detail: fmt.Sprintf("tg_user=%d reason=invalid_code", m.From.ID),
		})
		s.replyWithLink(ctx, c, m.Chat.ID, 0, "⚠️ <b>Invalid pairing code</b>\nThat code is invalid or expired.\nGenerate a new code in k9w.", pathProfileTelegram, "Open k9w Telegram settings")
	default:
		s.reply(ctx, c, m.Chat.ID, 0, privateUnavailableHTML)
	}
}

func (s *Service) onPrivateHelp(ctx context.Context, c *client, m *tgMessage, clusterIDs []string) {
	p, acct, state, _ := s.checkPairedAccount(ctx, m.From.ID)
	if !s.replyIfNotPaired(ctx, c, m.Chat.ID, m.MessageID, state) {
		return
	}
	win, ok, _ := s.windowValid(ctx, p, acct)
	mins := 0
	if ok {
		mins = waitMinutes(win.ExpiresAt.Sub(s.now()))
	}
	s.reply(ctx, c, m.Chat.ID, m.MessageID, formatPrivateHelp(acct.Username, clusterIDs, ok, mins))
}

func (s *Service) onPrivateLock(ctx context.Context, c *client, m *tgMessage) {
	if !s.privateAvailable() {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, privateUnavailableHTML)
		return
	}
	p, found, err := s.PairingByTG(ctx, m.From.ID)
	if err != nil {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, privateUnavailableHTML)
		return
	}
	if !found {
		s.replyPairSteps(ctx, c, m.Chat.ID, m.MessageID)
		return
	}
	if _, err := s.LockWindow(ctx, p.Username, m.From.ID); err != nil {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, privateUnavailableHTML)
		return
	}
	s.reply(ctx, c, m.Chat.ID, m.MessageID, "🔒 <b>Private session locked</b>\nSend a new 6-digit authenticator code next time to unlock.")
}

func (s *Service) onPrivateUnpair(ctx context.Context, c *client, m *tgMessage) {
	if !s.privateAvailable() {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, privateUnavailableHTML)
		return
	}
	p, found, err := s.PairingByTG(ctx, m.From.ID)
	if err != nil {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, privateUnavailableHTML)
		return
	}
	if !found {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, "ℹ️ <b>Not paired</b>\nThis Telegram account is not paired with k9w.")
		return
	}
	if _, _, err := s.Unpair(ctx, p.Username); err != nil {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, privateUnavailableHTML)
		return
	}
	s.o.Audit.Record(audit.Event{
		Time: s.now(), User: p.Username, Action: audit.TelegramUnpair, Resource: "telegram",
		Outcome: audit.Success, Detail: fmt.Sprintf("tg_user=%d via=telegram", m.From.ID),
	})
	s.reply(ctx, c, m.Chat.ID, m.MessageID, "✅ <b>Unpaired</b>\nYour Telegram account is no longer paired with k9w.\nAny open private window has ended.")
}

func (s *Service) onPrivateNew(ctx context.Context, c *client, tokHash string, m *tgMessage) {
	_, _, state, _ := s.checkPairedAccount(ctx, m.From.ID)
	if !s.replyIfNotPaired(ctx, c, m.Chat.ID, m.MessageID, state) {
		return
	}
	_ = s.ClearPrivateConv(ctx, m.From.ID, tokHash)
	s.reply(ctx, c, m.Chat.ID, m.MessageID, "🔄 <b>Started a new private conversation</b>\nYour next question starts fresh.")
}

func (s *Service) onPrivateStartSecret(ctx context.Context, c *client, tokHash string, m *tgMessage, reqID string, clusterIDs []string) {
	p, acct, state, _ := s.checkPairedAccount(ctx, m.From.ID)
	if !s.replyIfNotPaired(ctx, c, m.Chat.ID, m.MessageID, state) {
		return
	}
	req, found, err := s.GetSecretRequest(ctx, reqID)
	if err != nil {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, privateUnavailableHTML)
		return
	}
	if !found || req.TGUserID != m.From.ID || req.BotHash != tokHash || req.Cluster == "" || !slices.Contains(clusterIDs, req.Cluster) {
		detail := fmt.Sprintf("tg_user=%d reason=invalid_request", m.From.ID)
		if req.Cluster != "" {
			detail = fmt.Sprintf("tg_user=%d cluster=%s reason=invalid_request", m.From.ID, req.Cluster)
		}
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: acct.Username, Action: audit.TelegramSecretRequest, Resource: "v1/secrets",
			Namespace: req.Namespace, Name: req.Name, Outcome: audit.Denied, Detail: detail,
		})
		s.reply(ctx, c, m.Chat.ID, m.MessageID, "⚠️ <b>Secret request invalid or expired</b>\nIt may have expired or belong to another person or bot.\nRun <code>/secret</code> again.")
		return
	}
	s.handlePrivateSecretRequest(ctx, c, tokHash, m.Chat.ID, m.MessageID, p, acct, req)
}

func (s *Service) onPrivateSecret(ctx context.Context, c *client, tokHash string, m *tgMessage, rest string, clusterIDs []string) {
	p, acct, state, _ := s.checkPairedAccount(ctx, m.From.ID)
	if !s.replyIfNotPaired(ctx, c, m.Chat.ID, m.MessageID, state) {
		return
	}
	cluster, ns, name, needCluster, ok := parseSecretArgs(rest, clusterIDs)
	if !ok {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, formatSecretUsage(clusterIDs))
		return
	}
	if needCluster {
		s.sendClusterPick(ctx, c, tokHash, m.Chat.ID, m.MessageID, m.From.ID, ns, name, clusterIDs)
		return
	}
	req, ok := s.storeSecretRequest(ctx, c, m.Chat.ID, m.MessageID, m.From.ID, tokHash, cluster, ns, name)
	if !ok {
		return
	}
	s.o.Audit.Record(audit.Event{
		Time: s.now(), User: acct.Username, Action: audit.TelegramSecretRequest, Resource: "v1/secrets",
		Namespace: ns, Name: name, Outcome: audit.Success,
		Detail: fmt.Sprintf("tg_user=%d cluster=%s", m.From.ID, cluster),
	})
	s.handlePrivateSecretRequest(ctx, c, tokHash, m.Chat.ID, m.MessageID, p, acct, req)
}

func (s *Service) handlePrivateSecretRequest(ctx context.Context, c *client, tokHash string, chatID, replyTo int64, p Pairing, acct AccountInfo, req SecretRequest) {
	st, err := s.Settings(ctx, req.Cluster)
	if err != nil {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return
	}
	if !st.PrivateSecrets {
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: acct.Username, Action: audit.TelegramSecretRequest, Resource: "v1/secrets",
			Namespace: req.Namespace, Name: req.Name, Outcome: audit.Denied,
			Detail: fmt.Sprintf("tg_user=%d cluster=%s reason=disabled", p.TGUserID, req.Cluster),
		})
		s.reply(ctx, c, chatID, replyTo, "ℹ️ <b>Private Secret viewing is off</b>\nCluster: <code>"+escape(req.Cluster)+"</code>\nOpen k9w to view this Secret.")
		return
	}
	if !acct.TOTPEnabled {
		s.replyWithLink(ctx, c, chatID, replyTo, noTOTPHTML, pathProfileSecurity, "Open k9w Security settings")
		return
	}
	if _, ok, err := s.windowValid(ctx, p, acct); err != nil {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return
	} else if ok {
		s.sendSecret(ctx, c, tokHash, chatID, replyTo, p, acct, req, "")
		return
	}
	if err := s.SetPendingRequest(ctx, p.TGUserID, tokHash, req.ID); err != nil {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return
	}
	s.reply(ctx, c, chatID, replyTo, "🔐 <b>Send your k9w authenticator code</b>\n6 digits (TOTP). It opens a private window for 30 min.\nSecret: <code>"+escape(req.Namespace+"/"+req.Name)+"</code> · cluster <code>"+escape(req.Cluster)+"</code>")
}

// sendSecret answers a verified request: the values, where the cluster allows
// them in the chat, else a one-time link.
func (s *Service) sendSecret(ctx context.Context, c *client, tokHash string, chatID, replyTo int64, p Pairing, acct AccountInfo, req SecretRequest, prefix string) {
	st, err := s.Settings(ctx, req.Cluster)
	if err != nil {
		s.reply(ctx, c, chatID, replyTo, privateUnavailableHTML)
		return
	}
	if !st.PrivateSecrets {
		s.reply(ctx, c, chatID, replyTo, prefix+"ℹ️ <b>Private Secret viewing is off</b>\nCluster: <code>"+escape(req.Cluster)+"</code>\nOpen k9w to view this Secret.")
		return
	}
	ticket := SecretTicket{
		Username:  acct.Username,
		UserID:    acct.ID,
		TGUserID:  p.TGUserID,
		Epoch:     acct.SessionEpoch,
		TOTPHash:  acct.TOTPFingerprint,
		Cluster:   req.Cluster,
		Namespace: req.Namespace,
		Name:      req.Name,
	}
	if st.SecretsInChat && s.sendSecretValues(ctx, c, tokHash, chatID, replyTo, ticket, prefix) {
		return
	}
	if s.secretURL("x") == "" {
		s.reply(ctx, c, chatID, replyTo, prefix+"⚠️ <b>Cannot create one-time link</b>\nk9w has no public URL configured.\nOpen k9w directly to view this Secret.")
		return
	}
	token, _, err := s.CreateSecretTicket(ctx, ticket)
	if err != nil {
		s.reply(ctx, c, chatID, replyTo, prefix+privateUnavailableHTML)
		return
	}
	link := s.secretURL(token)
	html := prefix +
		"🔑 <b>One-time Secret link</b>\n" +
		"Secret: <code>" + escape(req.Namespace+"/"+req.Name) + "</code> · cluster <code>" + escape(req.Cluster) + "</code>\n" +
		"Valid for <b>60 seconds</b>, single use. Open the link and press <b>Show Secret</b>.\n" +
		"<a href=\"" + escape(link) + "\">Open Secret in k9w</a>"
	var buttons []button
	if s.link() != "" {
		buttons = []button{{Text: "Open Secret in k9w", URL: link}}
	}
	if _, err := c.send(ctx, chatID, html, replyTo, buttons); err != nil && ctx.Err() == nil {
		s.log.Warn("alerts: cannot send secret link", "cluster", req.Cluster, "err", err)
	}
}

func (s *Service) onPrivateOTP(ctx context.Context, c *client, tokHash string, m *tgMessage, code string, clusterIDs []string) {
	// Best-effort tidy of the OTP message.
	c.deleteMessage(ctx, m.Chat.ID, m.MessageID)
	p, acct, state, _ := s.checkPairedAccount(ctx, m.From.ID)
	if !s.replyIfNotPaired(ctx, c, m.Chat.ID, 0, state) {
		return
	}
	if !acct.TOTPEnabled {
		s.replyWithLink(ctx, c, m.Chat.ID, 0, noTOTPHTML, pathProfileSecurity, "Open k9w Security settings")
		return
	}
	locked, wait, err := s.CheckOTPLock(ctx, acct.Username)
	if err != nil {
		s.reply(ctx, c, m.Chat.ID, 0, privateUnavailableHTML)
		return
	}
	if locked {
		s.o.Audit.Record(audit.Event{
			Time: s.now(), User: acct.Username, Action: audit.TelegramOTP, Resource: "telegram",
			Outcome: audit.Denied, Detail: fmt.Sprintf("tg_user=%d reason=locked", m.From.ID),
		})
		s.reply(ctx, c, m.Chat.ID, 0, fmt.Sprintf("⏳ <b>Too many wrong codes</b>\nTry again in %d min.", waitMinutes(wait)))
		return
	}
	verified, err := s.o.Auth.VerifyTOTP(ctx, acct.Username, code)
	if err != nil {
		switch {
		case errors.Is(err, ErrTOTPNotEnrolled):
			s.replyWithLink(ctx, c, m.Chat.ID, 0, noTOTPHTML, pathProfileSecurity, "Open k9w Security settings")
		case errors.Is(err, ErrInvalidOTP):
			nowLocked, lockWait, _ := s.RecordOTPFail(ctx, acct.Username)
			s.o.Audit.Record(audit.Event{
				Time: s.now(), User: acct.Username, Action: audit.TelegramOTP, Resource: "telegram",
				Outcome: audit.Denied, Detail: fmt.Sprintf("tg_user=%d reason=wrong_code", m.From.ID),
			})
			if nowLocked {
				s.reply(ctx, c, m.Chat.ID, 0, fmt.Sprintf("⏳ <b>Too many wrong codes</b>\nTry again in %d min.", waitMinutes(lockWait)))
				return
			}
			s.reply(ctx, c, m.Chat.ID, 0, "⚠️ <b>Wrong authenticator code</b>\nThat code is wrong or already used.\nTry the next 6-digit code from your authenticator app.")
		case errors.Is(err, ErrAccountInactive):
			s.o.Audit.Record(audit.Event{
				Time: s.now(), User: acct.Username, Action: audit.TelegramOTP, Resource: "telegram",
				Outcome: audit.Denied, Detail: fmt.Sprintf("tg_user=%d reason=inactive", m.From.ID),
			})
			s.replyWithLink(ctx, c, m.Chat.ID, 0, accountInactiveHTML, "", "Open k9w")
		default:
			s.o.Audit.Record(audit.Event{
				Time: s.now(), User: acct.Username, Action: audit.TelegramOTP, Resource: "telegram",
				Outcome: audit.Failure, Detail: fmt.Sprintf("tg_user=%d", m.From.ID),
			})
			s.reply(ctx, c, m.Chat.ID, 0, privateUnavailableHTML)
		}
		return
	}
	if _, err := s.OpenAuthWindow(ctx, AuthWindow{
		Username: verified.Username,
		UserID:   verified.ID,
		TGUserID: m.From.ID,
		Epoch:    verified.SessionEpoch,
		TOTPHash: verified.TOTPFingerprint,
	}); err != nil {
		s.reply(ctx, c, m.Chat.ID, 0, privateUnavailableHTML)
		return
	}
	s.o.Audit.Record(audit.Event{
		Time: s.now(), User: verified.Username, Action: audit.TelegramOTP, Resource: "telegram",
		Outcome: audit.Success, Detail: fmt.Sprintf("tg_user=%d", m.From.ID),
	})
	if req, hasPending, err := s.TakePendingRequest(ctx, m.From.ID, tokHash); err == nil && hasPending &&
		req.TGUserID == m.From.ID && req.BotHash == tokHash && req.Cluster != "" && slices.Contains(clusterIDs, req.Cluster) {
		s.sendSecret(ctx, c, tokHash, m.Chat.ID, 0, p, verified, req, "🔓 <b>Verified</b> — private window open for 30 min.\n\n")
		return
	}
	s.reply(ctx, c, m.Chat.ID, 0, "🔓 <b>Verified</b>\nPrivate window open for 30 min (fixed, not extended by use).\n\n• Ask a question or request a change\n• View a Secret with <code>/secret</code>\n• Send /lock to end early")
}

func (s *Service) onPrivateQuestion(ctx context.Context, c *client, tokHash string, self botSelf, m *tgMessage, text string, clusterIDs []string) {
	p, acct, state, _ := s.checkPairedAccount(ctx, m.From.ID)
	if !s.replyIfNotPaired(ctx, c, m.Chat.ID, m.MessageID, state) {
		return
	}
	if !acct.TOTPEnabled {
		s.replyWithLink(ctx, c, m.Chat.ID, m.MessageID, noTOTPHTML, pathProfileSecurity, "Open k9w Security settings")
		return
	}
	if _, ok, err := s.windowValid(ctx, p, acct); err != nil {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, privateUnavailableHTML)
		return
	} else if !ok {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, privateLockedHTML)
		return
	}
	if len(clusterIDs) == 0 {
		s.reply(ctx, c, m.Chat.ID, m.MessageID, "ℹ️ <b>No active cluster</b>\nNo cluster is active on this bot right now.")
		return
	}
	pc, hasConv, _ := s.GetPrivateConv(ctx, m.From.ID, tokHash)
	target := clusterIDs[0]
	question := text
	if len(clusterIDs) > 1 {
		if head, tail, ok := strings.Cut(text, " "); ok && strings.TrimSpace(tail) != "" && slices.Contains(clusterIDs, head) {
			target, question = head, strings.TrimSpace(tail)
		} else if hasConv && slices.Contains(clusterIDs, pc.Cluster) {
			target = pc.Cluster
		} else {
			escaped := make([]string, len(clusterIDs))
			for i, cid := range clusterIDs {
				escaped[i] = "<code>" + escape(cid) + "</code>"
			}
			s.reply(ctx, c, m.Chat.ID, m.MessageID, "ℹ️ <b>Name the cluster first</b>\nClusters: "+strings.Join(escaped, ", ")+"\nExample: <code>"+escape(clusterIDs[0])+" why is api crashing?</code>")
			return
		}
	}
	conv := ""
	if hasConv && pc.Cluster == target {
		conv = pc.Conv
	}
	s.enqueue(ctx, s.tgMessenger(c), ask{
		cluster: target, chat: formatTGID(m.Chat.ID), replyTo: formatTGID(m.MessageID), conv: conv, text: question,
		user: *m.From, botName: self.name, botHash: tokHash, private: true, username: acct.Username, source: m.questionSource(tokHash),
	})
}
