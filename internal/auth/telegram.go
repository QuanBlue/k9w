package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// AccountState is the current state of an active local account, used by
// out-of-band flows (such as Telegram private chat) that verify a person
// without an HTTP session.
type AccountState struct {
	Username        string
	ID              string
	Groups          []string
	SessionEpoch    uint64
	TOTPEnabled     bool
	TOTPFingerprint string
}

// Identity returns the Kubernetes impersonation identity of the account.
func (a AccountState) Identity() kube.Identity {
	return kube.Identity{Username: a.Username, Groups: slices.Clone(a.Groups)}
}

func totpFingerprint(u store.User) string {
	if !u.TOTP.Enabled || u.TOTP.SecretEnc == "" {
		return ""
	}
	h := sha256.Sum256([]byte("k9w/totp-fp/v1\x00" + u.TOTP.SecretEnc))
	return hex.EncodeToString(h[:])
}

func accountStateOf(u store.User) AccountState {
	return AccountState{
		Username:        u.Username,
		ID:              u.ID,
		Groups:          append([]string{}, u.Groups...),
		SessionEpoch:    u.SessionEpoch,
		TOTPEnabled:     u.TOTP.Enabled,
		TOTPFingerprint: totpFingerprint(u),
	}
}

// checkActiveAccount enforces the same active-account rules as authenticate():
// the account must not be disabled, must have a usable password (not waiting on
// an enrollment or password-change step), and must hold only groups in the
// allowlist.
func (s *Service) checkActiveAccount(u store.User) error {
	if u.Disabled || u.MustChangePassword || u.PasswordHash == "" {
		return ErrUnauthenticated
	}
	if err := s.groups.Validate(u.Groups); err != nil {
		s.log.Warn("auth: user has groups outside the allowlist", "user", u.Username, "err", err)
		return ErrGroupNotAllowed
	}
	return nil
}

// Account reads the current account directly from the store (bypassing the
// short-lived session cache) and validates that it is active and allowed.
func (s *Service) Account(ctx context.Context, username string) (AccountState, error) {
	u, err := s.users.Get(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		return AccountState{}, ErrUnauthenticated
	}
	if err != nil {
		s.log.Error("auth: reading user record", "err", err)
		return AccountState{}, ErrUnavailable
	}
	if err := s.checkActiveAccount(u); err != nil {
		return AccountState{}, err
	}
	return accountStateOf(u), nil
}

// AccountID returns the stored account ID of username without checking whether
// the account is currently active (disabled or awaiting a password reset still
// resolves its ID so security notices can verify pairing ownership).
// Returns ErrUnauthenticated when no account with that name exists.
func (s *Service) AccountID(ctx context.Context, username string) (string, error) {
	u, err := s.users.Get(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		return "", ErrUnauthenticated
	}
	if err != nil {
		s.log.Error("auth: reading user record", "err", err)
		return "", ErrUnavailable
	}
	return u.ID, nil
}

// AccountCreated is when the account was made, as far as the store knows
// (store.User.CreatedAbout); the zero time when it does not.
func (s *Service) AccountCreated(ctx context.Context, username string) (time.Time, error) {
	u, err := s.cachedUser(ctx, username, s.now())
	if errors.Is(err, store.ErrNotFound) {
		return time.Time{}, ErrUnauthenticated
	}
	if err != nil {
		return time.Time{}, storeError(err)
	}
	return u.CreatedAbout(), nil
}

// VerifyTOTPForUser verifies a TOTP code for username without an HTTP session.
// It shares the LastStep compare-and-swap with web login and step-up so a code
// cannot be replayed across either path, enforces the active-account checks of
// authenticate(), and never touches the sign-in rate limiters.
func (s *Service) VerifyTOTPForUser(ctx context.Context, username, code string) (AccountState, error) {
	now := s.now()
	u, err := s.users.Update(ctx, username, func(u *store.User) error {
		if err := s.checkActiveAccount(*u); err != nil {
			return err
		}
		if !u.TOTP.Enabled {
			return ErrTOTPNotEnrolled
		}
		secret, err := openTOTPSecret(s.keys.TOTP, u.Username, u.TOTP.SecretEnc)
		if err != nil {
			s.log.Error("auth: cannot decrypt TOTP secret; was totp-key replaced?", "user", u.Username)
			return ErrInvalidCredentials
		}
		step, ok := matchTOTP(secret, code, now, u.TOTP.LastStep)
		if !ok {
			return ErrInvalidCredentials
		}
		u.TOTP.LastStep = step
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return AccountState{}, ErrUnauthenticated
	}
	if err != nil {
		var ae *Error
		if errors.As(err, &ae) {
			return AccountState{}, err
		}
		s.log.Error("auth: updating user record", "err", err)
		return AccountState{}, storeError(err)
	}
	s.invalidate(u.Username)
	return accountStateOf(u), nil
}

// CheckRequestOrigin verifies that r carries the configured external Origin,
// using the same rule as pre-session auth POSTs (/api/auth/login, /api/auth/enroll-link).
func (s *Service) CheckRequestOrigin(r *http.Request) error {
	return s.checkOrigin(r, true)
}
