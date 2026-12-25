package alerts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Sealed store record for ADR 0021 (private Secret viewing via Telegram):
// pairings, pending pair codes, 30-minute OTP windows, 15-minute Secret
// requests, 60-second one-time link tickets, per-person OTP and per-Telegram-ID
// pair-code failure counters, and private-chat conversation pointers.
//
// Everything lives in one record under keyPrivate, sealed with Options.TokenKey
// under privateAAD, updated via compare-and-swap. Writing the underlying Secret
// without TokenKey cannot add a pairing or ticket, and a record that cannot be
// opened refuses the feature instead of starting over silently.

const (
	privateRecordVersion = 1

	pairCodeBytes     = 7 // 56 random bits (>= 50 required by ADR 0021)
	pairCodeTTL       = 10 * time.Minute
	secretRequestTTL  = 15 * time.Minute
	authWindowTTL     = 30 * time.Minute
	secretTicketBytes = 32 // 256 random bits
	secretTicketTTL   = 60 * time.Second
	failWindow        = 15 * time.Minute
	failLimit         = 5
	failLockDuration  = 15 * time.Minute

	maxPairings       = 1000
	maxPendingPairs   = 200
	maxWindows        = 500
	maxSecretRequests = 500
	maxSecretTickets  = 200
	maxFailCounters   = 1000
	maxPrivateConvs   = 500
)

var privateAAD = []byte("k9w/alerts-private/v1")

// Errors of the private Telegram pairing and one-time Secret link store.
var (
	ErrPrivateCorrupt   = errors.New("alerts: private pairing store cannot be opened")
	ErrPrivateFull      = errors.New("alerts: private store capacity reached")
	ErrAlreadyPaired    = errors.New("alerts: already paired")
	ErrNoPendingPair    = errors.New("alerts: no pending Telegram pairing")
	ErrPairNotClaimed   = errors.New("alerts: pairing code has not been sent to the bot yet")
	ErrPairMismatch     = errors.New("alerts: Telegram account does not match the pending pairing")
	ErrInvalidTicket    = errors.New("alerts: invalid or expired secret link")
	ErrPrivateRateLimit = errors.New("alerts: too many wrong attempts; try again later")
)

type sealedRecord struct {
	V      int    `json:"v,omitempty"`
	Sealed []byte `json:"sealed,omitempty"`
}

// Pairing binds one k9w account to up to one Telegram user ID and one
// Mattermost-compatible user ID (each 1:1, independently paired).
type Pairing struct {
	Username   string    `json:"username"`
	UserID     string    `json:"userId,omitempty"`
	TGUserID   int64     `json:"tgUserId,omitempty"`
	TGUsername string    `json:"tgUsername,omitempty"`
	TGName     string    `json:"tgName,omitempty"`
	PairedAt   time.Time `json:"pairedAt,omitzero"`
	Bot        string    `json:"bot,omitempty"`
	MMUserID   string    `json:"mmUserId,omitempty"`
	MMUsername string    `json:"mmUsername,omitempty"`
	MMBot      string    `json:"mmBot,omitempty"`
	// MMServer is the API address of the chat server that vouched for MMUserID.
	MMServer     string    `json:"mmServer,omitempty"`
	MMPairedAt   time.Time `json:"mmPairedAt,omitzero"`
	MuteSecurity bool      `json:"muteSecurity,omitempty"`
}

// PendingPair is a pairing code waiting to be claimed in chat and confirmed in k9w.
type PendingPair struct {
	Username      string    `json:"u"`
	UserID        string    `json:"uid,omitempty"`
	CodeHash      string    `json:"h,omitempty"` // SHA-256 hex; cleared once claimed
	ExpiresAt     time.Time `json:"exp"`
	ClaimedTG     int64     `json:"tg,omitempty"`
	ClaimedTGUser string    `json:"tgUser,omitempty"`
	ClaimedTGName string    `json:"tgName,omitempty"`
	ClaimedBot    string    `json:"bot,omitempty"`
	ClaimedMM     string    `json:"mm,omitempty"`
	ClaimedMMUser string    `json:"mmUser,omitempty"`
	ClaimedMMBot  string    `json:"mmBot,omitempty"`
	ClaimedMMSrv  string    `json:"mmServer,omitempty"`
	ClaimedAt     time.Time `json:"cat,omitzero"`
}

// AuthWindow is a fixed 30-minute OTP window for one paired person on one channel.
type AuthWindow struct {
	Username  string    `json:"u"`
	TGUserID  int64     `json:"tg,omitempty"`
	MMUserID  string    `json:"mm,omitempty"`
	UserID    string    `json:"uid,omitempty"`
	Epoch     uint64    `json:"ep"`
	TOTPHash  string    `json:"th"`
	OpenedAt  time.Time `json:"at"`
	ExpiresAt time.Time `json:"exp"`
}

// SecretRequest is a 15-minute request to view one named Secret privately.
type SecretRequest struct {
	ID        string    `json:"id"`
	TGUserID  int64     `json:"tg,omitempty"`
	MMUserID  string    `json:"mm,omitempty"`
	BotHash   string    `json:"bot"`
	Cluster   string    `json:"cl,omitempty"`
	Choices   []string  `json:"ch,omitempty"`
	Namespace string    `json:"ns"`
	Name      string    `json:"name"`
	ExpiresAt time.Time `json:"exp"`
}

// SecretTicket is a one-time, 60-second Secret link (stored as SHA-256 only).
type SecretTicket struct {
	TokenHash string    `json:"h"`
	Username  string    `json:"u"`
	TGUserID  int64     `json:"tg,omitempty"`
	MMUserID  string    `json:"mm,omitempty"`
	UserID    string    `json:"uid,omitempty"`
	Epoch     uint64    `json:"ep"`
	TOTPHash  string    `json:"th"`
	Cluster   string    `json:"cl"`
	Namespace string    `json:"ns"`
	Name      string    `json:"name"`
	ExpiresAt time.Time `json:"exp"`
}

type failCounter struct {
	Fails       []time.Time `json:"f,omitempty"`
	LockedUntil time.Time   `json:"l,omitzero"`
}

// PrivateConv tracks the active private-chat conversation of one user on one bot.
type PrivateConv struct {
	Cluster  string    `json:"cl"`
	Conv     string    `json:"c"`
	ActiveAt time.Time `json:"at"`
}

type privateState struct {
	Pairings     map[string]Pairing       `json:"pairings,omitempty"`
	PendingPairs map[string]PendingPair   `json:"pendingPairs,omitempty"`
	Windows      map[string]AuthWindow    `json:"windows,omitempty"`
	Requests     map[string]SecretRequest `json:"requests,omitempty"`
	Tickets      map[string]SecretTicket  `json:"tickets,omitempty"`
	OTPFails     map[string]failCounter   `json:"otpFails,omitempty"`
	PairFails    map[string]failCounter   `json:"pairFails,omitempty"`
	PendingReqs  map[string]string        `json:"pendingReqs,omitempty"`
	PrivateConvs map[string]PrivateConv   `json:"privateConvs,omitempty"`
	// Shown are the messages with Secret values still to be deleted.
	Shown []shownMessage `json:"shown,omitempty"`
}

// MMPairingView is the Mattermost-compatible pairing summary in Profile.
type MMPairingView struct {
	Paired   bool      `json:"paired"`
	UserID   string    `json:"userId,omitempty"`
	Username string    `json:"username,omitempty"`
	PairedAt time.Time `json:"pairedAt,omitzero"`
}

// PairingStatus is what the signed-in account's pairing UI reads (never carries a code).
type PairingStatus struct {
	Available  bool          `json:"available"`
	Paired     bool          `json:"paired"`
	Pairing    *Pairing      `json:"pairing,omitempty"`
	Mattermost MMPairingView `json:"mattermost"`
	Pending    *PendingView  `json:"pending,omitempty"`
	rawPairing *Pairing
}

// AnyPairing returns the full Pairing record if either Telegram or
// Mattermost-compatible is paired (for security notice status checks).
func (ps PairingStatus) AnyPairing() *Pairing {
	if ps.rawPairing != nil {
		return ps.rawPairing
	}
	return ps.Pairing
}

// PendingView describes a pending pairing code and, once claimed, which chat account sent it.
type PendingView struct {
	ExpiresAt     time.Time `json:"expiresAt"`
	Claimed       bool      `json:"claimed"`
	Channel       string    `json:"channel,omitempty"`
	ClaimedTG     int64     `json:"tgUserId,omitempty"`
	ClaimedTGUser string    `json:"tgUsername,omitempty"`
	ClaimedTGName string    `json:"tgName,omitempty"`
	ClaimedMM     string    `json:"mmUserId,omitempty"`
	ClaimedMMUser string    `json:"mmUsername,omitempty"`
}

func formatPairCode(raw string) string {
	return raw[:4] + "-" + raw[4:8] + "-" + raw[8:]
}

func newPairCode() string {
	b := make([]byte, pairCodeBytes)
	_, _ = rand.Read(b)
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	return formatPairCode(s)
}

func normalizePairCode(code string) string {
	s := strings.ToUpper(strings.TrimSpace(code))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

func hashPairCode(code string) string {
	h := sha256.Sum256([]byte("k9w/tg-pair/v1\x00" + normalizePairCode(code)))
	return hex.EncodeToString(h[:])
}

func newSecretTicketToken() string {
	b := make([]byte, secretTicketBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashSecretTicket(tok string) string {
	h := sha256.Sum256([]byte("k9w/tg-secret/v1\x00" + tok))
	return hex.EncodeToString(h[:])
}

func tgBotKey(tgUserID int64, botHash string) string {
	return strconv.FormatInt(tgUserID, 10) + ":" + botHash
}

func mmBotUserKey(mmUserID, botHash string) string {
	return "mm:" + mmUserID + ":" + botHash
}

func mmWindowKey(username string) string {
	return "mm:" + username
}

func pruneFailMap(m map[string]failCounter, now time.Time) {
	for k, fc := range m {
		fc.Fails = slices.DeleteFunc(fc.Fails, func(t time.Time) bool { return now.Sub(t) >= failWindow })
		if !fc.LockedUntil.IsZero() && !now.Before(fc.LockedUntil) {
			fc.LockedUntil = time.Time{}
		}
		if len(fc.Fails) == 0 && fc.LockedUntil.IsZero() {
			delete(m, k)
		} else {
			m[k] = fc
		}
	}
}

func (st *privateState) prune(now time.Time) {
	for k, p := range st.PendingPairs {
		if !now.Before(p.ExpiresAt) {
			delete(st.PendingPairs, k)
		}
	}
	for k, w := range st.Windows {
		if !now.Before(w.ExpiresAt) {
			delete(st.Windows, k)
		}
	}
	for k, r := range st.Requests {
		if !now.Before(r.ExpiresAt) {
			delete(st.Requests, k)
		}
	}
	for k, t := range st.Tickets {
		if !now.Before(t.ExpiresAt) {
			delete(st.Tickets, k)
		}
	}
	pruneFailMap(st.OTPFails, now)
	pruneFailMap(st.PairFails, now)
	for k, reqID := range st.PendingReqs {
		if _, ok := st.Requests[reqID]; !ok {
			delete(st.PendingReqs, k)
		}
	}
	st.Shown = slices.DeleteFunc(st.Shown, func(m shownMessage) bool { return now.Sub(m.DeleteAt) >= shownKeep })
	for k, c := range st.PrivateConvs {
		if now.Sub(c.ActiveAt) >= activeConvTTL {
			delete(st.PrivateConvs, k)
		}
	}
}

func evictOldest[V any](m map[string]V, limit int, at func(V) time.Time) {
	for len(m) >= limit {
		var oldKey string
		var oldAt time.Time
		first := true
		for k, v := range m {
			t := at(v)
			if first || t.Before(oldAt) {
				oldKey, oldAt, first = k, t, false
			}
		}
		delete(m, oldKey)
	}
}

func (s *Service) openPrivateData(data map[string][]byte) (privateState, error) {
	if len(s.o.TokenKey) == 0 {
		return privateState{}, ErrNoTokenKey
	}
	raw := data[keyPrivate]
	if len(raw) == 0 {
		return privateState{}, nil
	}
	var rec sealedRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.V != privateRecordVersion || len(rec.Sealed) == 0 {
		return privateState{}, ErrPrivateCorrupt
	}
	plain, err := store.Open(s.o.TokenKey, privateAAD, rec.Sealed)
	if err != nil {
		return privateState{}, ErrPrivateCorrupt
	}
	var st privateState
	if err := json.Unmarshal(plain, &st); err != nil {
		return privateState{}, ErrPrivateCorrupt
	}
	return st, nil
}

func (s *Service) readPrivate(ctx context.Context) (privateState, error) {
	if len(s.o.TokenKey) == 0 {
		return privateState{}, ErrNoTokenKey
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return privateState{}, err
	}
	st, err := s.openPrivateData(snap.Data)
	if err != nil {
		return privateState{}, err
	}
	st.prune(s.now().UTC())
	return st, nil
}

func (s *Service) mutatePrivate(ctx context.Context, fn func(*privateState, time.Time) error) error {
	return s.mutatePrivateWithData(ctx, func(st *privateState, now time.Time, _ map[string][]byte) error {
		return fn(st, now)
	})
}

func (s *Service) mutatePrivateWithData(ctx context.Context, fn func(*privateState, time.Time, map[string][]byte) error) error {
	if len(s.o.TokenKey) == 0 {
		return ErrNoTokenKey
	}
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := s.o.Backend.Load(ctx)
		if err != nil {
			return err
		}
		st, err := s.openPrivateData(snap.Data)
		if err != nil {
			return err
		}
		now := s.now().UTC()
		st.prune(now)
		if err := fn(&st, now, snap.Data); err != nil {
			if errors.Is(err, errKeep) {
				return nil
			}
			return err
		}
		st.prune(now)
		plain, _ := json.Marshal(st)
		sealed, err := store.Seal(s.o.TokenKey, privateAAD, plain)
		if err != nil {
			return ErrNoTokenKey
		}
		raw, _ := json.Marshal(sealedRecord{V: privateRecordVersion, Sealed: sealed})
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[keyPrivate] = raw
		data[keySchema] = []byte(strconv.Itoa(Schema))
		err = s.o.Backend.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// matchesUserID reports whether a stored user ID is the current account's. An
// account keeps its ID (or, made before IDs existed, its lack of one) for life, so
// a difference means another account of the same name.
func matchesUserID(stored, current string) bool { return stored == current }

// GetPairingStatus returns the Telegram and Mattermost-compatible pairing state of username.
func (s *Service) GetPairingStatus(ctx context.Context, username, userID string) (PairingStatus, error) {
	if len(s.o.TokenKey) == 0 {
		return PairingStatus{Available: false}, nil
	}
	st, err := s.readPrivate(ctx)
	if err != nil {
		return PairingStatus{}, err
	}
	out := PairingStatus{Available: true}
	if p, ok := st.Pairings[username]; ok && matchesUserID(p.UserID, userID) {
		pc := p
		out.rawPairing = &pc
		if p.TGUserID > 0 {
			out.Paired = true
			out.Pairing = &pc
		}
		if p.MMUserID != "" {
			out.Mattermost = MMPairingView{
				Paired:   true,
				UserID:   p.MMUserID,
				Username: p.MMUsername,
				PairedAt: p.MMPairedAt,
			}
		}
	}
	if pend, ok := st.PendingPairs[username]; ok && matchesUserID(pend.UserID, userID) {
		ch := ""
		if pend.ClaimedTG != 0 {
			ch = ChannelTelegram
		} else if pend.ClaimedMM != "" {
			ch = ChannelMattermost
		}
		out.Pending = &PendingView{
			ExpiresAt:     pend.ExpiresAt,
			Claimed:       pend.ClaimedTG != 0 || pend.ClaimedMM != "",
			Channel:       ch,
			ClaimedTG:     pend.ClaimedTG,
			ClaimedTGUser: pend.ClaimedTGUser,
			ClaimedTGName: pend.ClaimedTGName,
			ClaimedMM:     pend.ClaimedMM,
			ClaimedMMUser: pend.ClaimedMMUser,
		}
	}
	return out, nil
}

// ListPairings returns all confirmed pairings keyed by k9w username.
// When no TokenKey is configured it returns an empty map and nil error.
func (s *Service) ListPairings(ctx context.Context) (map[string]Pairing, error) {
	if len(s.o.TokenKey) == 0 {
		return map[string]Pairing{}, nil
	}
	st, err := s.readPrivate(ctx)
	if err != nil {
		return nil, err
	}
	if st.Pairings == nil {
		return map[string]Pairing{}, nil
	}
	return maps.Clone(st.Pairings), nil
}

// StartPairing creates a one-time pairing code (56 random bits, 10 minutes) for username.
func (s *Service) StartPairing(ctx context.Context, username, userID string) (code string, expires time.Time, err error) {
	code = newPairCode()
	hash := hashPairCode(code)
	err = s.mutatePrivateWithData(ctx, func(st *privateState, now time.Time, data map[string][]byte) error {
		if p, ok := st.Pairings[username]; ok && matchesUserID(p.UserID, userID) {
			canAddMM := p.MMUserID == "" && s.hasMMConfiguredData(data)
			canAddTG := p.TGUserID == 0 && s.hasTGConfiguredData(data)
			if !canAddMM && !canAddTG {
				return ErrAlreadyPaired
			}
		}
		if st.PendingPairs == nil {
			st.PendingPairs = map[string]PendingPair{}
		}
		if _, exists := st.PendingPairs[username]; !exists && len(st.PendingPairs) >= maxPendingPairs {
			return ErrPrivateFull
		}
		expires = now.Add(pairCodeTTL)
		st.PendingPairs[username] = PendingPair{
			Username:  username,
			UserID:    userID,
			CodeHash:  hash,
			ExpiresAt: expires,
		}
		return nil
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return code, expires, nil
}

// CancelPairing drops a pending pairing code for username.
func (s *Service) CancelPairing(ctx context.Context, username string) error {
	return s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		if _, ok := st.PendingPairs[username]; !ok {
			return errKeep
		}
		delete(st.PendingPairs, username)
		return nil
	})
}

// voidPairCode drops the pending pairing whose unclaimed code was shown to
// others (sent to a group), so that nobody who read it can claim it. It reports
// whether there was one.
func (s *Service) voidPairCode(ctx context.Context, code string) (bool, error) {
	want := []byte(hashPairCode(code))
	voided := false
	err := s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		voided = false
		for k, p := range st.PendingPairs {
			if p.CodeHash != "" && subtle.ConstantTimeCompare([]byte(p.CodeHash), want) == 1 {
				delete(st.PendingPairs, k)
				voided = true
			}
		}
		if !voided {
			return errKeep
		}
		return nil
	})
	return voided && err == nil, err
}

func recordFail(m *map[string]failCounter, key string, now time.Time) (lockedNow bool, retryAfter time.Duration, ok bool) {
	if *m == nil {
		*m = map[string]failCounter{}
	}
	fc, exists := (*m)[key]
	if !exists && len(*m) >= maxFailCounters {
		return false, 0, false
	}
	fc.Fails = append(fc.Fails, now)
	if len(fc.Fails) >= failLimit {
		fc.LockedUntil = now.Add(failLockDuration)
		fc.Fails = nil
		(*m)[key] = fc
		return true, failLockDuration, true
	}
	(*m)[key] = fc
	return false, 0, true
}

// ClaimPairCode claims an active pair code from a private Telegram chat.
// It enforces 5 wrong tries per Telegram ID in 15 minutes and never confirms
// the pairing: the user must still confirm in k9w.
func (s *Service) ClaimPairCode(ctx context.Context, code string, tgUserID int64, tgUsername, tgName string) (username string, retryAfter time.Duration, err error) {
	return s.claimPairCode(ctx, code, tgUserID, tgUsername, tgName, "")
}

func (s *Service) claimPairCode(ctx context.Context, code string, tgUserID int64, tgUsername, tgName, botHash string) (username string, retryAfter time.Duration, err error) {
	want := []byte(hashPairCode(code))
	tgKey := strconv.FormatInt(tgUserID, 10)
	var outErr error
	var outUser string
	var outRetry time.Duration
	err = s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		outErr, outUser, outRetry = nil, "", 0
		if fc, ok := st.PairFails[tgKey]; ok && now.Before(fc.LockedUntil) {
			outErr = ErrPrivateRateLimit
			outRetry = fc.LockedUntil.Sub(now)
			return errKeep
		}
		for _, p := range st.Pairings {
			if p.TGUserID == tgUserID {
				outErr = ErrAlreadyPaired
				return errKeep
			}
		}
		matchedKey := ""
		for k, p := range st.PendingPairs {
			if p.CodeHash != "" && subtle.ConstantTimeCompare([]byte(p.CodeHash), want) == 1 {
				matchedKey = k
			}
		}
		if matchedKey == "" {
			locked, retry, stored := recordFail(&st.PairFails, tgKey, now)
			if !stored {
				outErr = ErrPrivateRateLimit
				return errKeep
			}
			if locked {
				outErr = ErrPrivateRateLimit
				outRetry = retry
			} else {
				outErr = ErrNoPendingPair
			}
			return nil
		}
		p := st.PendingPairs[matchedKey]
		if cur, exists := st.Pairings[matchedKey]; exists && matchesUserID(cur.UserID, p.UserID) && cur.TGUserID != 0 {
			outErr = ErrAlreadyPaired
			return errKeep
		}
		p.CodeHash = "" // single-use
		p.ClaimedTG = tgUserID
		p.ClaimedTGUser = clipRunes(tgUsername, 64)
		p.ClaimedTGName = clipRunes(tgName, 64)
		p.ClaimedBot = botHash
		p.ClaimedAt = now
		p.ExpiresAt = now.Add(pairCodeTTL)
		st.PendingPairs[matchedKey] = p
		delete(st.PairFails, tgKey)
		outUser = p.Username
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	return outUser, outRetry, outErr
}

// ClaimMMPairCode claims an active pair code from a Mattermost-compatible DM.
// Enforces 5 wrong tries per MM user ID in 15 minutes and one MM user per k9w account.
func (s *Service) ClaimMMPairCode(ctx context.Context, code, mmUserID, mmUsername, botHash string) (username string, retryAfter time.Duration, err error) {
	return s.claimMMPairCode(ctx, code, mmUserID, mmUsername, botHash, "")
}

func (s *Service) claimMMPairCode(ctx context.Context, code, mmUserID, mmUsername, botHash, server string) (username string, retryAfter time.Duration, err error) {
	want := []byte(hashPairCode(code))
	mmKey := "mm:" + mmUserID
	var outErr error
	var outUser string
	var outRetry time.Duration
	err = s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		outErr, outUser, outRetry = nil, "", 0
		if fc, ok := st.PairFails[mmKey]; ok && now.Before(fc.LockedUntil) {
			outErr = ErrPrivateRateLimit
			outRetry = fc.LockedUntil.Sub(now)
			return errKeep
		}
		for _, p := range st.Pairings {
			if p.MMUserID != "" && p.MMUserID == mmUserID {
				outErr = ErrAlreadyPaired
				return errKeep
			}
		}
		matchedKey := ""
		for k, p := range st.PendingPairs {
			if p.CodeHash != "" && subtle.ConstantTimeCompare([]byte(p.CodeHash), want) == 1 {
				matchedKey = k
			}
		}
		if matchedKey == "" {
			locked, retry, stored := recordFail(&st.PairFails, mmKey, now)
			if !stored {
				outErr = ErrPrivateRateLimit
				return errKeep
			}
			if locked {
				outErr = ErrPrivateRateLimit
				outRetry = retry
			} else {
				outErr = ErrNoPendingPair
			}
			return nil
		}
		p := st.PendingPairs[matchedKey]
		if cur, exists := st.Pairings[matchedKey]; exists && matchesUserID(cur.UserID, p.UserID) && cur.MMUserID != "" {
			outErr = ErrAlreadyPaired
			return errKeep
		}
		p.CodeHash = "" // single-use
		p.ClaimedMM = mmUserID
		p.ClaimedMMUser = clipRunes(mmUsername, 64)
		p.ClaimedMMBot = botHash
		p.ClaimedMMSrv = server
		p.ClaimedAt = now
		p.ExpiresAt = now.Add(pairCodeTTL)
		st.PendingPairs[matchedKey] = p
		delete(st.PairFails, mmKey)
		outUser = p.Username
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	return outUser, outRetry, outErr
}

// ConfirmPairing completes a claimed pairing for username after step-up in k9w.
// It confirms whichever channel claimed the pending code. expectedTGUserID, if
// non-zero, requires a Telegram claim matching that user ID.
func (s *Service) ConfirmPairing(ctx context.Context, username, userID string, expectedTGUserID int64) (Pairing, error) {
	return s.confirmPairing(ctx, username, userID, expectedTGUserID, "")
}

// ConfirmMMPairing completes a claimed Mattermost-compatible pairing for username.
func (s *Service) ConfirmMMPairing(ctx context.Context, username, userID, expectedMMUserID string) (Pairing, error) {
	return s.confirmPairing(ctx, username, userID, 0, expectedMMUserID)
}

func (s *Service) confirmPairing(ctx context.Context, username, userID string, expectedTGUserID int64, expectedMMUserID string) (Pairing, error) {
	var res Pairing
	err := s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		res = Pairing{}
		cur, hasCur := st.Pairings[username]
		sameAcct := hasCur && matchesUserID(cur.UserID, userID)
		pend, ok := st.PendingPairs[username]
		if !ok || !matchesUserID(pend.UserID, userID) {
			if sameAcct && ((expectedTGUserID != 0 && cur.TGUserID != 0) ||
				(expectedMMUserID != "" && cur.MMUserID != "") ||
				(expectedTGUserID == 0 && expectedMMUserID == "" && cur.TGUserID != 0 && cur.MMUserID != "")) {
				return ErrAlreadyPaired
			}
			return ErrNoPendingPair
		}
		switch {
		case pend.ClaimedTG != 0:
			if expectedMMUserID != "" || (expectedTGUserID != 0 && pend.ClaimedTG != expectedTGUserID) {
				return ErrPairMismatch
			}
			if sameAcct && cur.TGUserID != 0 {
				return ErrAlreadyPaired
			}
			for other, p := range st.Pairings {
				if p.TGUserID == pend.ClaimedTG && other != username {
					return ErrAlreadyPaired
				}
			}
			if st.Pairings == nil {
				st.Pairings = map[string]Pairing{}
			}
			if !hasCur && len(st.Pairings) >= maxPairings {
				return ErrPrivateFull
			}
			base := Pairing{Username: username, UserID: userID}
			if sameAcct {
				base = cur
			}
			base.TGUserID = pend.ClaimedTG
			base.TGUsername = pend.ClaimedTGUser
			base.TGName = pend.ClaimedTGName
			base.PairedAt = now
			base.Bot = pend.ClaimedBot
			res = base
		case pend.ClaimedMM != "":
			if expectedTGUserID != 0 || (expectedMMUserID != "" && pend.ClaimedMM != expectedMMUserID) {
				return ErrPairMismatch
			}
			if sameAcct && cur.MMUserID != "" {
				return ErrAlreadyPaired
			}
			for other, p := range st.Pairings {
				if p.MMUserID != "" && p.MMUserID == pend.ClaimedMM && other != username {
					return ErrAlreadyPaired
				}
			}
			if st.Pairings == nil {
				st.Pairings = map[string]Pairing{}
			}
			if !hasCur && len(st.Pairings) >= maxPairings {
				return ErrPrivateFull
			}
			base := Pairing{Username: username, UserID: userID}
			if sameAcct {
				base = cur
			}
			base.MMUserID = pend.ClaimedMM
			base.MMUsername = pend.ClaimedMMUser
			base.MMBot = pend.ClaimedMMBot
			base.MMServer = pend.ClaimedMMSrv
			base.MMPairedAt = now
			res = base
		default:
			return ErrPairNotClaimed
		}
		st.Pairings[username] = res
		delete(st.PendingPairs, username)
		return nil
	})
	return res, err
}

func dropTGState(st *privateState, tgUserID int64) {
	if tgUserID == 0 {
		return
	}
	prefix := strconv.FormatInt(tgUserID, 10) + ":"
	for k, r := range st.Requests {
		if r.TGUserID == tgUserID {
			delete(st.Requests, k)
		}
	}
	for k := range st.PendingReqs {
		if strings.HasPrefix(k, prefix) {
			delete(st.PendingReqs, k)
		}
	}
	for k := range st.PrivateConvs {
		if strings.HasPrefix(k, prefix) {
			delete(st.PrivateConvs, k)
		}
	}
}

func dropMMState(st *privateState, mmUserID string) {
	if mmUserID == "" {
		return
	}
	prefix := "mm:" + mmUserID + ":"
	for k, r := range st.Requests {
		if r.MMUserID == mmUserID {
			delete(st.Requests, k)
		}
	}
	for k := range st.PendingReqs {
		if strings.HasPrefix(k, prefix) {
			delete(st.PendingReqs, k)
		}
	}
	for k := range st.PrivateConvs {
		if strings.HasPrefix(k, prefix) {
			delete(st.PrivateConvs, k)
		}
	}
}

// Unpair removes username's Telegram and Mattermost-compatible pairings,
// pending codes, active OTP windows, tickets, requests, and private convs.
func (s *Service) Unpair(ctx context.Context, username string) (removed Pairing, existed bool, err error) {
	err = s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		removed, existed = Pairing{}, false
		p, hadPairing := st.Pairings[username]
		_, hadPending := st.PendingPairs[username]
		_, hadWindow := st.Windows[username]
		_, hadMMWindow := st.Windows[mmWindowKey(username)]
		if !hadPairing && !hadPending && !hadWindow && !hadMMWindow {
			return errKeep
		}
		if hadPairing {
			removed = p
			existed = true
			delete(st.Pairings, username)
			dropTGState(st, p.TGUserID)
			dropMMState(st, p.MMUserID)
		}
		delete(st.PendingPairs, username)
		delete(st.Windows, username)
		delete(st.Windows, mmWindowKey(username))
		for k, t := range st.Tickets {
			if t.Username == username {
				delete(st.Tickets, k)
			}
		}
		return nil
	})
	return removed, existed, err
}

// UnpairTelegram removes only username's Telegram pairing and Telegram private
// state, preserving any independent Mattermost-compatible pairing.
func (s *Service) UnpairTelegram(ctx context.Context, username string) (removed Pairing, existed bool, err error) {
	err = s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		removed, existed = Pairing{}, false
		p, hadPairing := st.Pairings[username]
		pend, hadPending := st.PendingPairs[username]
		_, hadWindow := st.Windows[username]
		hasTG := hadPairing && p.TGUserID > 0
		dropPend := hadPending && pend.ClaimedMM == ""
		if !hasTG && !dropPend && !hadWindow {
			return errKeep
		}
		if hasTG {
			removed = p
			existed = true
			dropTGState(st, p.TGUserID)
			p.TGUserID, p.TGUsername, p.TGName, p.Bot, p.PairedAt = 0, "", "", "", time.Time{}
			if p.MMUserID == "" {
				delete(st.Pairings, username)
			} else {
				st.Pairings[username] = p
			}
		}
		if dropPend {
			delete(st.PendingPairs, username)
		}
		delete(st.Windows, username)
		for k, t := range st.Tickets {
			if t.Username == username && t.MMUserID == "" {
				delete(st.Tickets, k)
			}
		}
		return nil
	})
	return removed, existed, err
}

// UnpairMattermost removes only username's Mattermost-compatible pairing and
// private state, preserving any independent Telegram pairing.
func (s *Service) UnpairMattermost(ctx context.Context, username string) (removed Pairing, existed bool, err error) {
	err = s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		removed, existed = Pairing{}, false
		p, hadPairing := st.Pairings[username]
		pend, hadPending := st.PendingPairs[username]
		_, hadWindow := st.Windows[mmWindowKey(username)]
		hasMM := hadPairing && p.MMUserID != ""
		dropPend := hadPending && pend.ClaimedTG == 0
		if !hasMM && !dropPend && !hadWindow {
			return errKeep
		}
		if hasMM {
			removed = p
			existed = true
			dropMMState(st, p.MMUserID)
			p.MMUserID, p.MMUsername, p.MMBot, p.MMServer, p.MMPairedAt = "", "", "", "", time.Time{}
			if p.TGUserID == 0 {
				delete(st.Pairings, username)
			} else {
				st.Pairings[username] = p
			}
		}
		if dropPend {
			delete(st.PendingPairs, username)
		}
		delete(st.Windows, mmWindowKey(username))
		for k, t := range st.Tickets {
			if t.Username == username && t.MMUserID != "" {
				delete(st.Tickets, k)
			}
		}
		return nil
	})
	return removed, existed, err
}

// PairingByTG returns the confirmed pairing for tgUserID.
func (s *Service) PairingByTG(ctx context.Context, tgUserID int64) (Pairing, bool, error) {
	if tgUserID <= 0 {
		return Pairing{}, false, nil
	}
	st, err := s.readPrivate(ctx)
	if err != nil {
		return Pairing{}, false, err
	}
	for _, p := range st.Pairings {
		if p.TGUserID == tgUserID {
			return p, true, nil
		}
	}
	return Pairing{}, false, nil
}

// PairingByMM returns the confirmed pairing for mmUserID.
func (s *Service) PairingByMM(ctx context.Context, mmUserID string) (Pairing, bool, error) {
	if mmUserID == "" {
		return Pairing{}, false, nil
	}
	st, err := s.readPrivate(ctx)
	if err != nil {
		return Pairing{}, false, err
	}
	for _, p := range st.Pairings {
		if p.MMUserID == mmUserID {
			return p, true, nil
		}
	}
	return Pairing{}, false, nil
}

// mmServerOf is the chat server that vouched for the user of p. An older
// pairing did not store it: then it is the server of its bot, or the only
// one there is; "" when neither says.
func (s *Service) mmServerOf(ctx context.Context, p Pairing) string {
	if p.MMServer != "" {
		return p.MMServer
	}
	snap, err := s.loadSnap(ctx)
	if err != nil {
		return ""
	}
	only, several := "", false
	for _, c := range s.clusters() {
		chs, err := s.channelsFromData(snap.Data, c.ID)
		if err != nil {
			continue
		}
		for _, ch := range chs {
			if ch.rec.Type != ChannelMattermost || ch.mmCfg.APIURL == "" {
				continue
			}
			u, err := validateMMAPIURL(ch.mmCfg.APIURL)
			if err != nil {
				continue
			}
			if ch.tok != "" && tokenHash(ch.tok) == p.MMBot {
				return u
			}
			several = several || (only != "" && only != u)
			only = u
		}
	}
	if several {
		return ""
	}
	return only
}

// mmImpostor says whether mmUserID, as server names it, is paired through
// another server. Each server hands out its own IDs, so whoever runs a second
// one could write under the ID of somebody on the first.
func (s *Service) mmImpostor(ctx context.Context, mmUserID, server string) bool {
	p, ok, err := s.PairingByMM(ctx, mmUserID)
	return err == nil && ok && s.mmServerOf(ctx, p) != server
}

// CheckOTPLock reports whether username is temporarily locked from Telegram OTP attempts.
func (s *Service) CheckOTPLock(ctx context.Context, username string) (locked bool, retryAfter time.Duration, err error) {
	st, err := s.readPrivate(ctx)
	if err != nil {
		return false, 0, err
	}
	now := s.now().UTC()
	if fc, ok := st.OTPFails[username]; ok && now.Before(fc.LockedUntil) {
		return true, fc.LockedUntil.Sub(now), nil
	}
	return false, 0, nil
}

// RecordOTPFail records one wrong OTP attempt for username in the shared store.
func (s *Service) RecordOTPFail(ctx context.Context, username string) (lockedNow bool, retryAfter time.Duration, err error) {
	var outLocked bool
	var outRetry time.Duration
	err = s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		outLocked, outRetry = false, 0
		if fc, ok := st.OTPFails[username]; ok && now.Before(fc.LockedUntil) {
			outLocked, outRetry = true, fc.LockedUntil.Sub(now)
			return errKeep
		}
		locked, retry, stored := recordFail(&st.OTPFails, username, now)
		if !stored {
			outLocked = true
			outRetry = failLockDuration
			return errKeep
		}
		outLocked, outRetry = locked, retry
		return nil
	})
	return outLocked, outRetry, err
}

// OpenAuthWindow opens a fixed 30-minute window for w.Username and clears OTP failure counters.
func (s *Service) OpenAuthWindow(ctx context.Context, w AuthWindow) (AuthWindow, error) {
	var out AuthWindow
	err := s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		if st.Windows == nil {
			st.Windows = map[string]AuthWindow{}
		}
		if _, exists := st.Windows[w.Username]; !exists {
			evictOldest(st.Windows, maxWindows, func(v AuthWindow) time.Time { return v.ExpiresAt })
		}
		out = w
		out.OpenedAt = now
		out.ExpiresAt = now.Add(authWindowTTL)
		st.Windows[w.Username] = out
		delete(st.OTPFails, w.Username)
		return nil
	})
	return out, err
}

// GetAuthWindow returns the unexpired OTP window of username, if any.
func (s *Service) GetAuthWindow(ctx context.Context, username string) (AuthWindow, bool, error) {
	st, err := s.readPrivate(ctx)
	if err != nil {
		return AuthWindow{}, false, err
	}
	w, ok := st.Windows[username]
	return w, ok, nil
}

// LockWindow ends username's active OTP window, tickets, pending requests, and private convs (/lock).
func (s *Service) LockWindow(ctx context.Context, username string, tgUserID int64) (hadWindow bool, err error) {
	err = s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		hadWindow = false
		_, hadWindow = st.Windows[username]
		changed := hadWindow
		delete(st.Windows, username)
		for k, t := range st.Tickets {
			if t.Username == username {
				delete(st.Tickets, k)
				changed = true
			}
		}
		prefix := strconv.FormatInt(tgUserID, 10) + ":"
		for k := range st.PendingReqs {
			if strings.HasPrefix(k, prefix) {
				delete(st.PendingReqs, k)
				changed = true
			}
		}
		for k := range st.PrivateConvs {
			if strings.HasPrefix(k, prefix) {
				delete(st.PrivateConvs, k)
				changed = true
			}
		}
		if !changed {
			return errKeep
		}
		return nil
	})
	return hadWindow, err
}

// CreateSecretRequest stores a 15-minute Secret request bound to asker and bot.
func (s *Service) CreateSecretRequest(ctx context.Context, req SecretRequest) (SecretRequest, error) {
	req.ID = randomText(10)
	var out SecretRequest
	err := s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		if st.Requests == nil {
			st.Requests = map[string]SecretRequest{}
		}
		evictOldest(st.Requests, maxSecretRequests, func(v SecretRequest) time.Time { return v.ExpiresAt })
		out = req
		out.Choices = slices.Clone(req.Choices)
		out.ExpiresAt = now.Add(secretRequestTTL)
		st.Requests[out.ID] = out
		return nil
	})
	return out, err
}

// GetSecretRequest looks up an unexpired Secret request by ID.
func (s *Service) GetSecretRequest(ctx context.Context, id string) (SecretRequest, bool, error) {
	st, err := s.readPrivate(ctx)
	if err != nil {
		return SecretRequest{}, false, err
	}
	r, ok := st.Requests[id]
	return r, ok, nil
}

// PickSecretRequestCluster selects one of req.Choices for a multi-cluster /secret request.
func (s *Service) PickSecretRequestCluster(ctx context.Context, id string, tgUserID int64, botHash string, choiceIdx int) (SecretRequest, bool, error) {
	var out SecretRequest
	var matched bool
	err := s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		out, matched = SecretRequest{}, false
		r, ok := st.Requests[id]
		if !ok || r.TGUserID != tgUserID || r.BotHash != botHash || r.Cluster != "" || choiceIdx < 0 || choiceIdx >= len(r.Choices) {
			return errKeep
		}
		r.Cluster = r.Choices[choiceIdx]
		r.Choices = nil
		st.Requests[id] = r
		out, matched = r, true
		return nil
	})
	return out, matched, err
}

// SetPendingRequest remembers which Secret request a user opened in private chat while waiting for OTP.
func (s *Service) SetPendingRequest(ctx context.Context, tgUserID int64, botHash, reqID string) error {
	return s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		if _, ok := st.Requests[reqID]; !ok {
			return errKeep
		}
		if st.PendingReqs == nil {
			st.PendingReqs = map[string]string{}
		}
		st.PendingReqs[tgBotKey(tgUserID, botHash)] = reqID
		return nil
	})
}

// TakePendingRequest returns and clears the pending Secret request waiting for OTP on (tgUserID, botHash).
func (s *Service) TakePendingRequest(ctx context.Context, tgUserID int64, botHash string) (SecretRequest, bool, error) {
	key := tgBotKey(tgUserID, botHash)
	var out SecretRequest
	var found bool
	err := s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		out, found = SecretRequest{}, false
		reqID, ok := st.PendingReqs[key]
		if !ok {
			return errKeep
		}
		delete(st.PendingReqs, key)
		r, rok := st.Requests[reqID]
		if rok && r.TGUserID == tgUserID && r.BotHash == botHash {
			out, found = r, true
		}
		return nil
	})
	return out, found, err
}

// CreateSecretTicket mints a 32-byte random token (60s, one use), storing only its SHA-256.
func (s *Service) CreateSecretTicket(ctx context.Context, t SecretTicket) (token string, expires time.Time, err error) {
	token = newSecretTicketToken()
	h := hashSecretTicket(token)
	err = s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		if st.Tickets == nil {
			st.Tickets = map[string]SecretTicket{}
		}
		evictOldest(st.Tickets, maxSecretTickets, func(v SecretTicket) time.Time { return v.ExpiresAt })
		expires = now.Add(secretTicketTTL)
		t.TokenHash = h
		t.ExpiresAt = expires
		st.Tickets[h] = t
		return nil
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expires, nil
}

// ConsumeSecretTicket consumes a one-time link token via compare-and-swap before
// any Secret is read. Under concurrent calls, at most one succeeds.
func (s *Service) ConsumeSecretTicket(ctx context.Context, token string) (SecretTicket, error) {
	if token == "" {
		return SecretTicket{}, ErrInvalidTicket
	}
	want := []byte(hashSecretTicket(token))
	var out SecretTicket
	var found bool
	err := s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		out, found = SecretTicket{}, false
		matchedKey := ""
		for k := range st.Tickets {
			if subtle.ConstantTimeCompare([]byte(k), want) == 1 {
				matchedKey = k
			}
		}
		if matchedKey == "" {
			return errKeep
		}
		out = st.Tickets[matchedKey]
		delete(st.Tickets, matchedKey)
		found = true
		return nil
	})
	if err != nil {
		return SecretTicket{}, err
	}
	if !found {
		return SecretTicket{}, ErrInvalidTicket
	}
	return out, nil
}

// GetPrivateConv returns the active private-chat conversation of (tgUserID, botHash).
func (s *Service) GetPrivateConv(ctx context.Context, tgUserID int64, botHash string) (PrivateConv, bool, error) {
	st, err := s.readPrivate(ctx)
	if err != nil {
		return PrivateConv{}, false, err
	}
	c, ok := st.PrivateConvs[tgBotKey(tgUserID, botHash)]
	return c, ok, nil
}

// SetPrivateConv records the active private-chat conversation of (tgUserID, botHash).
func (s *Service) SetPrivateConv(ctx context.Context, tgUserID int64, botHash, cluster, conv string) error {
	key := tgBotKey(tgUserID, botHash)
	return s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		if st.PrivateConvs == nil {
			st.PrivateConvs = map[string]PrivateConv{}
		}
		if _, exists := st.PrivateConvs[key]; !exists {
			evictOldest(st.PrivateConvs, maxPrivateConvs, func(v PrivateConv) time.Time { return v.ActiveAt })
		}
		st.PrivateConvs[key] = PrivateConv{Cluster: cluster, Conv: conv, ActiveAt: now}
		return nil
	})
}

// ClearPrivateConv forgets the active private-chat conversation of (tgUserID, botHash).
func (s *Service) ClearPrivateConv(ctx context.Context, tgUserID int64, botHash string) error {
	key := tgBotKey(tgUserID, botHash)
	return s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		if _, ok := st.PrivateConvs[key]; !ok {
			return errKeep
		}
		delete(st.PrivateConvs, key)
		return nil
	})
}

// OpenMMAuthWindow opens a fixed 30-minute OTP window for a Mattermost-compatible DM user.
func (s *Service) OpenMMAuthWindow(ctx context.Context, w AuthWindow) (AuthWindow, error) {
	key := mmWindowKey(w.Username)
	var out AuthWindow
	err := s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		if st.Windows == nil {
			st.Windows = map[string]AuthWindow{}
		}
		if _, exists := st.Windows[key]; !exists {
			evictOldest(st.Windows, maxWindows, func(v AuthWindow) time.Time { return v.ExpiresAt })
		}
		out = w
		out.OpenedAt = now
		out.ExpiresAt = now.Add(authWindowTTL)
		st.Windows[key] = out
		delete(st.OTPFails, w.Username)
		return nil
	})
	return out, err
}

// GetMMAuthWindow returns the unexpired Mattermost-compatible OTP window of username.
func (s *Service) GetMMAuthWindow(ctx context.Context, username string) (AuthWindow, bool, error) {
	st, err := s.readPrivate(ctx)
	if err != nil {
		return AuthWindow{}, false, err
	}
	w, ok := st.Windows[mmWindowKey(username)]
	return w, ok, nil
}

// LockMMWindow ends username's active Mattermost-compatible OTP window, tickets, pending requests, and convs.
func (s *Service) LockMMWindow(ctx context.Context, username, mmUserID string) (hadWindow bool, err error) {
	key := mmWindowKey(username)
	err = s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		hadWindow = false
		_, hadWindow = st.Windows[key]
		changed := hadWindow
		delete(st.Windows, key)
		for k, t := range st.Tickets {
			if t.Username == username && t.MMUserID != "" {
				delete(st.Tickets, k)
				changed = true
			}
		}
		prefix := "mm:" + mmUserID + ":"
		for k := range st.PendingReqs {
			if strings.HasPrefix(k, prefix) {
				delete(st.PendingReqs, k)
				changed = true
			}
		}
		for k := range st.PrivateConvs {
			if strings.HasPrefix(k, prefix) {
				delete(st.PrivateConvs, k)
				changed = true
			}
		}
		if !changed {
			return errKeep
		}
		return nil
	})
	return hadWindow, err
}

// SetMMPendingRequest remembers a Mattermost-compatible Secret request waiting for OTP.
func (s *Service) SetMMPendingRequest(ctx context.Context, mmUserID, botHash, reqID string) error {
	return s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		if _, ok := st.Requests[reqID]; !ok {
			return errKeep
		}
		if st.PendingReqs == nil {
			st.PendingReqs = map[string]string{}
		}
		st.PendingReqs[mmBotUserKey(mmUserID, botHash)] = reqID
		return nil
	})
}

// TakeMMPendingRequest returns and clears the pending Secret request waiting for OTP.
func (s *Service) TakeMMPendingRequest(ctx context.Context, mmUserID, botHash string) (SecretRequest, bool, error) {
	key := mmBotUserKey(mmUserID, botHash)
	var out SecretRequest
	var found bool
	err := s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		out, found = SecretRequest{}, false
		reqID, ok := st.PendingReqs[key]
		if !ok {
			return errKeep
		}
		delete(st.PendingReqs, key)
		r, rok := st.Requests[reqID]
		if rok && r.MMUserID == mmUserID && r.BotHash == botHash {
			out, found = r, true
		}
		return nil
	})
	return out, found, err
}

// GetMMPrivateConv returns the active Mattermost-compatible DM conversation.
func (s *Service) GetMMPrivateConv(ctx context.Context, mmUserID, botHash string) (PrivateConv, bool, error) {
	st, err := s.readPrivate(ctx)
	if err != nil {
		return PrivateConv{}, false, err
	}
	c, ok := st.PrivateConvs[mmBotUserKey(mmUserID, botHash)]
	return c, ok, nil
}

// SetMMPrivateConv records the active Mattermost-compatible DM conversation.
func (s *Service) SetMMPrivateConv(ctx context.Context, mmUserID, botHash, cluster, conv string) error {
	key := mmBotUserKey(mmUserID, botHash)
	return s.mutatePrivate(ctx, func(st *privateState, now time.Time) error {
		if st.PrivateConvs == nil {
			st.PrivateConvs = map[string]PrivateConv{}
		}
		if _, exists := st.PrivateConvs[key]; !exists {
			evictOldest(st.PrivateConvs, maxPrivateConvs, func(v PrivateConv) time.Time { return v.ActiveAt })
		}
		st.PrivateConvs[key] = PrivateConv{Cluster: cluster, Conv: conv, ActiveAt: now}
		return nil
	})
}

// ClearMMPrivateConv forgets the active Mattermost-compatible DM conversation.
func (s *Service) ClearMMPrivateConv(ctx context.Context, mmUserID, botHash string) error {
	key := mmBotUserKey(mmUserID, botHash)
	return s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		if _, ok := st.PrivateConvs[key]; !ok {
			return errKeep
		}
		delete(st.PrivateConvs, key)
		return nil
	})
}
