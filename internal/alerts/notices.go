package alerts

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
)

// Account security notices sent to a user's paired private Telegram chat
// (ADR 0025). Each replica delivers notices for the events it records through
// a bounded queue and a single worker, independent of leader election and
// cluster alert switches.

// Errors returned by account security notice APIs.
var (
	ErrNotPaired       = errors.New("alerts: account is not paired with Telegram")
	ErrNoBotConfigured = errors.New("alerts: no Telegram bot is configured on this server")
)

// AccountIDLookup is optionally implemented by PrivateAuth so security notices
// can verify matchesUserID even while an account is disabled or awaiting a
// password reset (when Account returns ErrAccountInactive).
type AccountIDLookup interface {
	AccountID(ctx context.Context, username string) (id string, exists bool, err error)
}

// NoticeKind classifies an account security notice sent to private Telegram chat.
type NoticeKind string

// Supported account security notice kinds.
const (
	NoticeNewBrowserSignIn         NoticeKind = "new_browser_signin"
	NoticeNewBrowserRecoverySignIn NoticeKind = "new_browser_recovery_signin"
	NoticePasswordChanged          NoticeKind = "password_changed"
	NoticeTOTPAdded                NoticeKind = "totp_added"
	NoticeTOTPReplaced             NoticeKind = "totp_replaced"
	NoticeTOTPRemoved              NoticeKind = "totp_removed"
	NoticePasskeyAdded             NoticeKind = "passkey_added"
	NoticePasskeyRenamed           NoticeKind = "passkey_renamed"
	NoticePasskeyRemoved           NoticeKind = "passkey_removed"
	NoticeRecoveryCodesRenewed     NoticeKind = "recovery_codes_renewed"
	NoticeLockout                  NoticeKind = "lockout"
	NoticeTelegramPaired           NoticeKind = "telegram_paired"
	NoticeTelegramUnpaired         NoticeKind = "telegram_unpaired"
	NoticeMattermostPaired         NoticeKind = "mattermost_paired"
	NoticeMattermostUnpaired       NoticeKind = "mattermost_unpaired"
	NoticeNoticesOff               NoticeKind = "notices_off"
	NoticeAdminReset2FA            NoticeKind = "admin_reset_2fa"
	NoticeAdminResetPassword       NoticeKind = "admin_reset_password"
	NoticeAdminDisabled            NoticeKind = "admin_disabled"
	NoticeAdminEnabled             NoticeKind = "admin_enabled"
	NoticeAdminGroupsChanged       NoticeKind = "admin_groups_changed"
)

// AccountNotice describes one security event about User's k9w account.
type AccountNotice struct {
	User    string
	Kind    NoticeKind
	At      time.Time
	IP      string
	Browser string
	// Actor is the administrator username when another account acted on User.
	// When Actor is set and differs from User, IP and Browser are never shown (D5).
	Actor string
}

// NoticeStatus reports whether account security notices are on for the account
// and whether the server has a bot configured to deliver them.
type NoticeStatus struct {
	Security  bool   `json:"security"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

const (
	noticeQueueSize     = 128
	noticeQueuePerUser  = 8 // of the queue, so that one account cannot push out the notices of others
	noticeMaxOffPerHour = 3 // "turned off" notices, which the hourly cap does not stop
	noticeSendTimeout   = 15 * time.Second
	noticeLockoutWindow = 15 * time.Minute
	noticeHourlyWindow  = time.Hour
	noticeMaxPerHour    = 20
	maxNoticeLimitUsers = 2000
	noticeTimeLayout    = "2 Jan 2006, 15:04"
	noticeFooterText    = "Not you? Open k9w > Profile > Security"
)

type noticeJob struct {
	notice      AccountNotice
	pairing     *Pairing // set for unpair (already removed) and notices-off (just updated)
	bypassMute  bool
	bypassLimit bool
	drain       chan struct{}
}

type noticeRunner struct {
	ch  chan noticeJob
	lim *noticeLimiter

	mu     sync.Mutex
	queued map[string]int // per account, the jobs in ch
}

func newNoticeRunner() *noticeRunner {
	return &noticeRunner{
		ch:     make(chan noticeJob, noticeQueueSize),
		lim:    newNoticeLimiter(),
		queued: map[string]int{},
	}
}

// put queues job without blocking; false when the queue, or the share of the
// account in it, is full.
func (r *noticeRunner) put(job noticeJob) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.queued[job.notice.User] >= noticeQueuePerUser {
		return false
	}
	select {
	case r.ch <- job:
		r.queued[job.notice.User]++
		return true
	default:
		return false
	}
}

// took notes that a job of user left the queue.
func (r *noticeRunner) took(user string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.queued[user]--; r.queued[user] <= 0 {
		delete(r.queued, user)
	}
}

type noticeDecision uint8

const (
	noticeAllowSend noticeDecision = iota
	noticeAllowSummary
	noticeAllowDrop
)

type userNoticeRate struct {
	sent        []time.Time
	off         []time.Time
	lastLockout time.Time
	lastSummary time.Time
}

type noticeLimiter struct {
	mu    sync.Mutex
	users map[string]*userNoticeRate
}

func newNoticeLimiter() *noticeLimiter {
	return &noticeLimiter{users: map[string]*userNoticeRate{}}
}

func (l *noticeLimiter) allow(user string, kind NoticeKind, now time.Time, bypass bool) noticeDecision {
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.users[user]
	if u == nil {
		if len(l.users) >= maxNoticeLimitUsers {
			l.pruneLocked(now)
		}
		if len(l.users) >= maxNoticeLimitUsers {
			// Still full: evict the entry with the oldest activity.
			var oldKey string
			var oldAt time.Time
			first := true
			for k, v := range l.users {
				at := v.latest()
				if first || at.Before(oldAt) {
					oldKey, oldAt, first = k, at, false
				}
			}
			if oldKey != "" {
				delete(l.users, oldKey)
			}
		}
		u = &userNoticeRate{}
		l.users[user] = u
	}
	u.expire(now)
	if bypass {
		if len(u.off) >= noticeMaxOffPerHour {
			return noticeAllowDrop
		}
		u.off = append(u.off, now)
		return noticeAllowSend
	}
	if kind == NoticeLockout {
		if !u.lastLockout.IsZero() && now.Sub(u.lastLockout) < noticeLockoutWindow {
			return noticeAllowDrop
		}
	}
	if len(u.sent) >= noticeMaxPerHour {
		if u.lastSummary.IsZero() || now.Sub(u.lastSummary) >= noticeHourlyWindow {
			u.lastSummary = now
			return noticeAllowSummary
		}
		return noticeAllowDrop
	}
	u.sent = append(u.sent, now)
	if kind == NoticeLockout {
		u.lastLockout = now
	}
	return noticeAllowSend
}

func (u *userNoticeRate) expire(now time.Time) {
	old := func(t time.Time) bool { return now.Sub(t) >= noticeHourlyWindow }
	u.sent = slices.DeleteFunc(u.sent, old)
	u.off = slices.DeleteFunc(u.off, old)
}

func (u *userNoticeRate) latest() time.Time {
	t := u.lastLockout
	if u.lastSummary.After(t) {
		t = u.lastSummary
	}
	if n := len(u.sent); n > 0 && u.sent[n-1].After(t) {
		t = u.sent[n-1]
	}
	if n := len(u.off); n > 0 && u.off[n-1].After(t) {
		t = u.off[n-1]
	}
	return t
}

func (l *noticeLimiter) pruneLocked(now time.Time) {
	for k, u := range l.users {
		u.expire(now)
		lockExpired := u.lastLockout.IsZero() || now.Sub(u.lastLockout) >= noticeLockoutWindow
		sumExpired := u.lastSummary.IsZero() || now.Sub(u.lastSummary) >= noticeHourlyWindow
		if len(u.sent) == 0 && len(u.off) == 0 && lockExpired && sumExpired {
			delete(l.users, k)
		}
	}
}

// ClaimPairCodeWithBot claims an active pair code from a private Telegram chat
// and records the bot's token hash so account security notices use the same bot.
func (s *Service) ClaimPairCodeWithBot(ctx context.Context, code string, tgUserID int64, tgUsername, tgName, botHash string) (string, time.Duration, error) {
	return s.claimPairCode(ctx, code, tgUserID, tgUsername, tgName, botHash)
}

// NotifyAccount queues an account security notice for user's paired private
// Telegram chat. It never blocks or fails the caller: when the queue is full
// the notice is dropped and logged.
func (s *Service) NotifyAccount(user string, n AccountNotice) {
	if s == nil || s.notices == nil || user == "" {
		return
	}
	n.User = user
	if n.At.IsZero() {
		n.At = s.now()
	}
	s.enqueueNotice(noticeJob{notice: n})
}

// NotifyUnpaired queues an unpair notice using the Pairing that Unpair just
// removed from the store. It respects MuteSecurity and checks matchesUserID.
func (s *Service) NotifyUnpaired(p Pairing, n AccountNotice) {
	if s == nil || s.notices == nil || p.Username == "" || (p.TGUserID <= 0 && p.MMUserID == "") || p.MuteSecurity {
		return
	}
	n.User = p.Username
	if n.Kind == "" {
		n.Kind = NoticeTelegramUnpaired
	}
	if n.At.IsZero() {
		n.At = s.now()
	}
	pc := p
	s.enqueueNotice(noticeJob{notice: n, pairing: &pc})
}

// NotifyNoticesOff queues the final confirmation notice sent when a user turns
// off account security notices (D4). It bypasses MuteSecurity and the hourly
// cap because the user just switched notices off after step-up.
func (s *Service) NotifyNoticesOff(p Pairing, n AccountNotice) {
	if s == nil || s.notices == nil || p.Username == "" || (p.TGUserID <= 0 && p.MMUserID == "") {
		return
	}
	n.User = p.Username
	n.Kind = NoticeNoticesOff
	if n.At.IsZero() {
		n.At = s.now()
	}
	pc := p
	s.enqueueNotice(noticeJob{notice: n, pairing: &pc, bypassMute: true, bypassLimit: true})
}

func (s *Service) enqueueNotice(job noticeJob) {
	if !s.notices.put(job) {
		s.log.Warn("alerts: account security notice queue full; notice dropped",
			"user", job.notice.User, "kind", string(job.notice.Kind))
	}
}

// SetSecurityNotices turns account security notices on or off for username's
// active pairing (verified by userID). changed reports whether the switch moved.
func (s *Service) SetSecurityNotices(ctx context.Context, username, userID string, enabled bool) (Pairing, bool, error) {
	var out Pairing
	var changed bool
	err := s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		out, changed = Pairing{}, false
		p, ok := st.Pairings[username]
		if !ok || !matchesUserID(p.UserID, userID) {
			return ErrNotPaired
		}
		wantMute := !enabled
		if p.MuteSecurity == wantMute {
			out = p
			return errKeep
		}
		p.MuteSecurity = wantMute
		st.Pairings[username] = p
		out, changed = p, true
		return nil
	})
	return out, changed, err
}

// NoticesStatus reports whether account security notices are enabled for the
// given pairing status and whether any Telegram bot token is configured on this
// server (independent of cluster alert switches).
func (s *Service) NoticesStatus(ctx context.Context, paired bool, pairing *Pairing) NoticeStatus {
	out := NoticeStatus{
		Security: paired && pairing != nil && !pairing.MuteSecurity,
	}
	if !s.privateAvailable() {
		out.Reason = "Telegram pairing is not available on this server"
		return out
	}
	bots, err := s.configuredNoticeBots(ctx)
	mmBots, mmErr := s.configuredMMNoticeBots(ctx)
	if err != nil && mmErr != nil {
		out.Reason = "Telegram bot configuration could not be read"
		return out
	}
	if len(bots) == 0 && len(mmBots) == 0 {
		out.Reason = "no Telegram bot is configured on this server"
		return out
	}
	out.Available = true
	return out
}

// SendTestNotice sends a fixed test account security notice to username's
// paired private chat(s). No free text is accepted.
func (s *Service) SendTestNotice(ctx context.Context, username, userID string) (Pairing, error) {
	if !s.privateAvailable() {
		return Pairing{}, ErrNoTokenKey
	}
	st, err := s.readPrivate(ctx)
	if err != nil {
		return Pairing{}, err
	}
	p, ok := st.Pairings[username]
	if !ok || !matchesUserID(p.UserID, userID) || (p.TGUserID <= 0 && p.MMUserID == "") {
		return Pairing{}, ErrNotPaired
	}
	bots, err := s.configuredNoticeBots(ctx)
	if err != nil {
		return Pairing{}, err
	}
	mmBots, _ := s.configuredMMNoticeBots(ctx)
	canTG := p.TGUserID > 0 && len(bots) > 0
	canMM := p.MMUserID != "" && len(mmBots) > 0
	if !canTG && !canMM {
		return Pairing{}, ErrNoBotConfigured
	}
	html := formatTestNotice(username, s.now(), s.noticeLocation(ctx, username))
	var firstErr error
	if canTG {
		if derr := s.deliverNotice(ctx, p, html, bots, true); derr != nil {
			firstErr = derr
		}
	}
	if canMM {
		if derr := s.deliverMMNotice(ctx, p, html, mmBots, true); derr != nil && firstErr == nil {
			firstErr = derr
		}
	}
	if firstErr != nil {
		return p, fmt.Errorf("alerts: %w", firstErr)
	}
	return p, nil
}

// DrainNotices waits until all account security notices queued before this
// call have been processed by the background worker, or ctx is cancelled.
func (s *Service) DrainNotices(ctx context.Context) {
	if s == nil || s.notices == nil {
		return
	}
	done := make(chan struct{})
	select {
	case s.notices.ch <- noticeJob{drain: done}:
	case <-ctx.Done():
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// runNotices is the single background worker that drains the bounded account
// security notice queue until ctx is cancelled on shutdown.
func (s *Service) runNotices(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-s.notices.ch:
			if job.drain != nil {
				close(job.drain)
				continue
			}
			s.notices.took(job.notice.User)
			s.processNotice(ctx, job)
		}
	}
}

func (s *Service) lookupAccountID(ctx context.Context, username string) (string, bool, error) {
	if s.o.Auth == nil {
		return "", false, nil
	}
	if l, ok := s.o.Auth.(AccountIDLookup); ok {
		return l.AccountID(ctx, username)
	}
	acct, err := s.o.Auth.Account(ctx, username)
	if err != nil {
		if errors.Is(err, ErrAccountInactive) {
			return "", false, nil
		}
		return "", false, err
	}
	return acct.ID, true, nil
}

func (s *Service) processNotice(ctx context.Context, job noticeJob) {
	if ctx.Err() != nil || s.paused() || !s.privateAvailable() {
		return
	}
	user := job.notice.User
	if user == "" {
		return
	}
	currentID, exists, err := s.lookupAccountID(ctx, user)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("alerts: cannot verify account for security notice", "user", user, "kind", string(job.notice.Kind), "err", err)
		}
		return
	}
	if !exists {
		return
	}

	var p Pairing
	if job.pairing != nil {
		p = *job.pairing
	} else {
		st, perr := s.readPrivate(ctx)
		if perr != nil {
			if ctx.Err() == nil {
				s.log.Warn("alerts: cannot read pairings for security notice", "user", user, "kind", string(job.notice.Kind), "err", perr)
			}
			return
		}
		var ok bool
		p, ok = st.Pairings[user]
		if !ok {
			return
		}
	}
	// Security invariant: private chat only (TGUserID > 0 or MMUserID != ""),
	// exact account match, and matching account ID so a recreated account never
	// notifies its predecessor.
	if p.Username != user || (p.TGUserID <= 0 && p.MMUserID == "") || !matchesUserID(p.UserID, currentID) {
		return
	}
	if p.MuteSecurity && !job.bypassMute {
		return
	}

	bots, err := s.configuredNoticeBots(ctx)
	mmBots, mmErr := s.configuredMMNoticeBots(ctx)
	if err != nil && mmErr != nil {
		if ctx.Err() == nil {
			s.log.Warn("alerts: cannot read bot tokens for security notice", "user", user, "kind", string(job.notice.Kind), "err", err)
		}
		return
	}
	wantTG := p.TGUserID > 0 && len(bots) > 0
	wantMM := p.MMUserID != "" && len(mmBots) > 0
	if !wantTG && !wantMM {
		return
	}

	decision := s.notices.lim.allow(user, job.notice.Kind, s.now(), job.bypassLimit)
	var html string
	switch decision {
	case noticeAllowDrop:
		return
	case noticeAllowSummary:
		securityURL, _ := s.appPageURL(pathProfileSecurity)
		html = formatSummaryNotice(user, job.notice.At, s.noticeLocation(ctx, user), securityURL)
	default:
		securityURL, _ := s.appPageURL(pathProfileSecurity)
		telegramURL, _ := s.appPageURL(pathProfileTelegram)
		html = formatAccountNotice(job.notice, s.noticeLocation(ctx, user), securityURL, telegramURL)
	}

	persistTG := job.notice.Kind != NoticeTelegramUnpaired
	persistMM := job.notice.Kind != NoticeMattermostUnpaired
	if wantTG {
		if derr := s.deliverNotice(ctx, p, html, bots, persistTG); derr != nil && ctx.Err() == nil {
			s.log.Warn("alerts: cannot send account security notice", "channel", ChannelTelegram, "user", user, "kind", string(job.notice.Kind), "err", derr)
		}
	}
	if wantMM {
		if derr := s.deliverMMNotice(ctx, p, html, mmBots, persistMM); derr != nil && ctx.Err() == nil {
			s.log.Warn("alerts: cannot send account security notice", "channel", ChannelMattermost, "user", user, "kind", string(job.notice.Kind), "err", derr)
		}
	}
}

type noticeBot struct {
	hash string
	m    messenger
}

// configuredNoticeBots returns every valid configured Telegram bot across all
// known clusters, independent of each cluster's alerts switch, deduplicated by
// token hash in deterministic cluster order (primary first).
func (s *Service) configuredNoticeBots(ctx context.Context) ([]noticeBot, error) {
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return nil, err
	}
	cs := s.clusters()
	ids := make([]string, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	sortClusterIDs(ids)

	seen := map[string]struct{}{}
	var out []noticeBot
	for _, cid := range ids {
		chs, cerr := s.channelsFromData(snap.Data, cid)
		if cerr != nil {
			continue
		}
		for _, ch := range chs {
			if ch.rec.Type != ChannelTelegram || ch.tokErr != nil || ch.tok == "" {
				continue
			}
			h := tokenHash(ch.tok)
			if _, dup := seen[h]; dup {
				continue
			}
			c, cerr := newClient(s.o.APIBase, ch.tok, s.o.HTTPClient)
			if cerr != nil {
				continue
			}
			seen[h] = struct{}{}
			out = append(out, noticeBot{hash: h, m: s.tgMessenger(c)})
		}
	}
	return out, nil
}

// deliverNotice sends html to p's private chat (never a group, never with
// buttons). When p.Bot matches a configured bot, only that bot is tried. When
// p.Bot is empty (an older pairing record) or its token is no longer configured,
// configured bots are tried in order and the delivering bot's hash is saved.
func (s *Service) deliverNotice(ctx context.Context, p Pairing, html string, bots []noticeBot, persistBot bool) error {
	if p.TGUserID <= 0 {
		return errors.New("invalid private Telegram chat ID")
	}
	chatID := formatTGID(p.TGUserID)
	if p.Bot != "" {
		for _, b := range bots {
			if b.hash == p.Bot {
				callCtx, cancel := context.WithTimeout(ctx, noticeSendTimeout)
				defer cancel()
				_, err := b.m.Send(callCtx, chatID, b.m.FromHTML(html), "", nil)
				return err
			}
		}
	}
	var lastErr error
	for _, b := range bots {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		callCtx, cancel := context.WithTimeout(ctx, noticeSendTimeout)
		_, err := b.m.Send(callCtx, chatID, b.m.FromHTML(html), "", nil)
		cancel()
		if err == nil {
			if persistBot {
				s.savePairingBot(ctx, p.Username, p.UserID, p.TGUserID, b.hash)
			}
			return nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return lastErr
	}
	return ErrNoBotConfigured
}

type mmNoticeBot struct {
	hash  string
	botID string
	c     *mmClient
	m     messenger
}

func (s *Service) configuredMMNoticeBots(ctx context.Context) ([]mmNoticeBot, error) {
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return nil, err
	}
	cs := s.clusters()
	ids := make([]string, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	sortClusterIDs(ids)

	seen := map[string]struct{}{}
	var out []mmNoticeBot
	for _, cid := range ids {
		chs, cerr := s.channelsFromData(snap.Data, cid)
		if cerr != nil {
			continue
		}
		for _, ch := range chs {
			if ch.rec.Type != ChannelMattermost || !ch.mmBotReady() {
				continue
			}
			c, h, botID, cerr := s.mmClientForChannel(snap.Data, ch)
			if cerr != nil {
				continue
			}
			if _, dup := seen[h]; dup {
				continue
			}
			seen[h] = struct{}{}
			out = append(out, mmNoticeBot{
				hash:  h,
				botID: botID,
				c:     c,
				m:     &mmMessenger{c: c, botUserID: botID, editInterval: s.mmEditInterval()},
			})
		}
	}
	return out, nil
}

func (s *Service) sendMMDirectNotice(ctx context.Context, b mmNoticeBot, mmUserID, html string) error {
	callCtx, cancel := context.WithTimeout(ctx, noticeSendTimeout)
	defer cancel()
	botID := b.botID
	if botID == "" {
		me, err := b.c.getMe(callCtx)
		if err != nil {
			return err
		}
		botID = me.ID
	}
	dm, err := b.c.directChannel(callCtx, botID, mmUserID)
	if err != nil {
		return err
	}
	_, err = b.m.Send(callCtx, dm.ID, b.m.FromHTML(html), "", nil)
	return err
}

func (s *Service) deliverMMNotice(ctx context.Context, p Pairing, html string, bots []mmNoticeBot, persistBot bool) error {
	if p.MMUserID == "" {
		return errors.New("invalid private Mattermost-compatible user ID")
	}
	if p.MMBot != "" {
		for _, b := range bots {
			if b.hash == p.MMBot {
				return s.sendMMDirectNotice(ctx, b, p.MMUserID, html)
			}
		}
	}
	var lastErr error
	server := s.mmServerOf(ctx, p)
	for _, b := range bots {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if b.c == nil || b.c.apiURL != server {
			continue // the ID is another person's there
		}
		if err := s.sendMMDirectNotice(ctx, b, p.MMUserID, html); err == nil {
			if persistBot {
				s.savePairingMMBot(ctx, p.Username, p.UserID, p.MMUserID, b.hash)
			}
			return nil
		} else {
			lastErr = err
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return ErrNoBotConfigured
}

func (s *Service) savePairingMMBot(ctx context.Context, username, userID, mmUserID, botHash string) {
	if botHash == "" {
		return
	}
	_ = s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		p, ok := st.Pairings[username]
		if !ok || !matchesUserID(p.UserID, userID) || p.MMUserID != mmUserID || p.MMBot == botHash {
			return errKeep
		}
		p.MMBot = botHash
		st.Pairings[username] = p
		return nil
	})
}

func (s *Service) savePairingBot(ctx context.Context, username, userID string, tgUserID int64, botHash string) {
	if botHash == "" {
		return
	}
	_ = s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		p, ok := st.Pairings[username]
		if !ok || !matchesUserID(p.UserID, userID) || p.TGUserID != tgUserID || p.Bot == botHash {
			return errKeep
		}
		p.Bot = botHash
		st.Pairings[username] = p
		return nil
	})
}

func cleanNoticeValue(s string, maxRunes int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	return clipRunes(s, maxRunes)
}

func noticeHeading(kind NoticeKind) (emoji, title string) {
	switch kind {
	case NoticeNewBrowserSignIn:
		return "🔐", "Sign-in from a new browser"
	case NoticeNewBrowserRecoverySignIn:
		return "🔐", "Sign-in from a new browser (recovery code)"
	case NoticePasswordChanged:
		return "🔑", "Password changed"
	case NoticeTOTPAdded:
		return "🛡️", "Authenticator app added"
	case NoticeTOTPReplaced:
		return "🛡️", "Authenticator app replaced"
	case NoticeTOTPRemoved:
		return "⚠️", "Authenticator app removed"
	case NoticePasskeyAdded:
		return "🛡️", "Passkey added"
	case NoticePasskeyRenamed:
		return "🛡️", "Passkey renamed"
	case NoticePasskeyRemoved:
		return "⚠️", "Passkey removed"
	case NoticeRecoveryCodesRenewed:
		return "🔑", "Recovery codes renewed"
	case NoticeLockout:
		return "⚠️", "Account sign-in temporarily locked"
	case NoticeTelegramPaired:
		return "🔗", "Telegram account paired"
	case NoticeTelegramUnpaired:
		return "🔓", "Telegram account unpaired"
	case NoticeMattermostPaired:
		return "🔗", "Mattermost-compatible account paired"
	case NoticeMattermostUnpaired:
		return "🔓", "Mattermost-compatible account unpaired"
	case NoticeNoticesOff:
		return "🔕", "Account security notices turned off"
	case NoticeAdminReset2FA:
		return "🛡️", "Two-factor authentication reset by administrator"
	case NoticeAdminResetPassword:
		return "🛡️", "Password reset by administrator"
	case NoticeAdminDisabled:
		return "⛔", "Account disabled by administrator"
	case NoticeAdminEnabled:
		return "✅", "Account enabled by administrator"
	case NoticeAdminGroupsChanged:
		return "🛡️", "Account groups changed by administrator"
	default:
		return "🔔", "Account security event"
	}
}

func (s *Service) noticeLocation(ctx context.Context, user string) *time.Location {
	if s.o.UserTimezone == nil {
		return time.UTC
	}
	tz := strings.TrimSpace(s.o.UserTimezone(ctx, user))
	if tz == "" || tz == "browser" || strings.EqualFold(tz, "local") {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

func formatNoticeTime(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	lt := t.In(loc)
	zone, _ := lt.Zone()
	if strings.HasPrefix(zone, "+") || strings.HasPrefix(zone, "-") {
		zone = "UTC" + zone
	}
	return lt.Format(noticeTimeLayout) + " " + zone
}

func formatNoticeFooter(securityURL string) string {
	if securityURL != "" {
		return `Not you? <a href="` + escape(securityURL) + `">Open k9w &gt; Profile &gt; Security</a>`
	}
	return escape(noticeFooterText)
}

// formatAccountNotice renders a security notice in Telegram HTML parse mode.
// Every dynamic field is sanitized and HTML-escaped. Only copyable identifiers
// (account name, actor, IP) use <code>; timestamps use the account's timezone
// when known (else UTC). Never contains codes, sign-in links or buttons. When
// Actor is set and differs from User (an administrator action), IP and Browser
// are omitted (D5).
func formatAccountNotice(n AccountNotice, loc *time.Location, securityURL, telegramURL string) string {
	emoji, title := noticeHeading(n.Kind)
	var b strings.Builder
	b.WriteString(emoji + " <b>" + escape(title) + "</b>\n\n")
	if user := cleanNoticeValue(n.User, 64); user != "" {
		b.WriteString("<b>Account:</b> <code>" + escape(user) + "</code>\n")
	}
	adminAction := n.Actor != "" && n.Actor != n.User
	if adminAction {
		if actor := cleanNoticeValue(n.Actor, 64); actor != "" {
			b.WriteString("<b>By:</b> <code>" + escape(actor) + "</code>\n")
		}
	}
	if !n.At.IsZero() {
		b.WriteString("<b>When:</b> " + escape(formatNoticeTime(n.At, loc)) + "\n")
	}
	if !adminAction {
		if ip := cleanNoticeValue(n.IP, 64); ip != "" {
			b.WriteString("<b>IP:</b> <code>" + escape(ip) + "</code>\n")
		}
		if br := cleanNoticeValue(n.Browser, 64); br != "" {
			b.WriteString("<b>Browser:</b> " + escape(br) + "\n")
		}
	}
	b.WriteByte('\n')
	if n.Kind == NoticeNoticesOff {
		if telegramURL != "" {
			b.WriteString(`Account security notices are now off for this chat. You can turn them back on in <a href="` + escape(telegramURL) + `">k9w &gt; Profile &gt; Telegram</a>.` + "\n")
		} else {
			b.WriteString("Account security notices are now off for this chat. You can turn them back on in k9w &gt; Profile &gt; Telegram.\n")
		}
	}
	b.WriteString(formatNoticeFooter(securityURL))
	return b.String()
}

func formatSummaryNotice(user string, at time.Time, loc *time.Location, securityURL string) string {
	var b strings.Builder
	b.WriteString("⚠️ <b>Multiple security events on your account</b>\n\n")
	if u := cleanNoticeValue(user, 64); u != "" {
		b.WriteString("<b>Account:</b> <code>" + escape(u) + "</code>\n")
	}
	if !at.IsZero() {
		b.WriteString("<b>When:</b> " + escape(formatNoticeTime(at, loc)) + "\n")
	}
	b.WriteString(fmt.Sprintf("\nMore than %d security notices were sent in the last hour. Further notices are paused briefly to avoid flooding this chat.\n", noticeMaxPerHour))
	b.WriteString(formatNoticeFooter(securityURL))
	return b.String()
}

func formatTestNotice(user string, at time.Time, loc *time.Location) string {
	var b strings.Builder
	b.WriteString("🔔 <b>k9w account security notices — test message</b>\n\n")
	if u := cleanNoticeValue(user, 64); u != "" {
		b.WriteString("<b>Account:</b> <code>" + escape(u) + "</code>\n")
	}
	if !at.IsZero() {
		b.WriteString("<b>When:</b> " + escape(formatNoticeTime(at, loc)) + "\n")
	}
	b.WriteString("\nAccount security notices for this k9w account will arrive in this private chat.")
	return b.String()
}
