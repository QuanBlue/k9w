package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Error is an authentication error with its HTTP mapping. Compare with
// errors.Is against the Err* values; two Errors match when their codes match.
type Error struct {
	Status  int
	Code    string
	Message string
	// RetryAfter is set on rate_limited errors.
	RetryAfter time.Duration
}

func (e *Error) Error() string { return "auth: " + e.Code + ": " + e.Message }

// Is matches on the error code.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// Errors returned by Service methods. The status and code are what the HTTP
// API sends (docs/api.md, appendix B).
var (
	// 401: no session, or the session ended (expired, logged out, user
	// disabled or deleted, epoch bumped). The UI shows the login page.
	ErrUnauthenticated = &Error{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "authentication required"}
	// 401: password accepted, the second factor (TOTP code, passkey or
	// recovery code) still needed. The code keeps its older name.
	ErrTOTPRequired = &Error{Status: http.StatusUnauthorized, Code: "totp_required", Message: "two-factor verification required"}
	// 401: password accepted, a second factor must be enrolled before
	// anything else.
	ErrEnrollRequired = &Error{Status: http.StatusUnauthorized, Code: "enroll_required", Message: "two-factor enrollment required"}
	// 401: the password is a temporary one; the user must choose a new one
	// before anything else.
	ErrPasswordChangeRequired = &Error{Status: http.StatusUnauthorized, Code: "password_change_required", Message: "a new password must be chosen"}
	// 401: the action needs a TOTP or passkey verification within the step-up
	// window.
	ErrStepUpRequired = &Error{Status: http.StatusUnauthorized, Code: "stepup_required", Message: "recent two-factor verification required"}
	// 401: wrong username, password or code. Same body whatever was wrong.
	ErrInvalidCredentials = &Error{Status: http.StatusUnauthorized, Code: "invalid_credentials", Message: "invalid credentials"}
	// 403: X-CSRF-Token missing or wrong.
	ErrCSRF = &Error{Status: http.StatusForbidden, Code: "csrf_failed", Message: "missing or invalid CSRF token"}
	// 403: Origin header missing or not the external origin.
	ErrOrigin = &Error{Status: http.StatusForbidden, Code: "invalid_origin", Message: "missing or invalid Origin header"}
	// 403: the account has a group outside the allowlist.
	ErrGroupNotAllowed = &Error{Status: http.StatusForbidden, Code: "forbidden", Message: "account has groups that are not allowed"}
	// 403: a TOTP code given for a user without TOTP.
	ErrTOTPNotEnrolled = &Error{Status: http.StatusForbidden, Code: "totp_not_enrolled", Message: "TOTP is not enrolled for this account"}
	// 409: enrollment for an account that already has a second factor.
	ErrAlreadyEnrolled = &Error{Status: http.StatusConflict, Code: "already_enrolled", Message: "a second factor is already enrolled"}
	// 403: passkeys cannot work at this external URL (the message says why).
	ErrWebAuthnUnavailable = &Error{Status: http.StatusForbidden, Code: "webauthn_unavailable", Message: "passkeys cannot be used on this server"}
	// 401: the passkey request is unknown, too old or already answered.
	ErrChallengeExpired = &Error{Status: http.StatusUnauthorized, Code: "challenge_expired", Message: "the passkey request expired or was already used; try again"}
	// 401: the pending authenticator setup token is invalid, expired, for another session/account, or already used.
	ErrPendingExpired = &Error{Status: http.StatusUnauthorized, Code: "pending_expired", Message: "the authenticator setup expired or was already used; start again"}
	// 401: the signature counter did not move forward, so the passkey may be a copy.
	ErrPasskeyCloned = &Error{Status: http.StatusUnauthorized, Code: "passkey_cloned", Message: "passkey refused: its signature counter went backwards, which can mean it was copied; use another method and delete it, or ask an administrator to reset your two-factor"}
	// 401: the authenticator did not verify its user (PIN, fingerprint, face).
	ErrPasskeyUnverified = &Error{Status: http.StatusUnauthorized, Code: "passkey_unverified", Message: "the security key did not verify you: set a PIN or fingerprint on it and try again, or use another method"}
	// 409: removing this factor would leave no usable second factor.
	ErrLastFactor = &Error{Status: http.StatusConflict, Code: "last_factor", Message: "this is the only second factor that works here, and this server requires one; add another second factor first"}

	errNoPasskey       = &Error{Status: http.StatusConflict, Code: "no_passkey", Message: "no passkey of this account works on this server"}
	errPasskeyExists   = &Error{Status: http.StatusConflict, Code: "passkey_exists", Message: "this passkey is already registered"}
	errTooManyPasskeys = &Error{Status: http.StatusConflict, Code: "too_many_passkeys", Message: "the account has " + strconv.Itoa(MaxPasskeys) + " passkeys, the most it may have; delete one first"}
	// 409: the account records are near what the store holds (store.UsersBudget).
	errPasskeyRoom     = &Error{Status: http.StatusConflict, Code: "passkey_storage_full", Message: "the accounts of this installation take almost all the room the store has; no more passkeys can be added until accounts or passkeys are deleted"}
	errPasskeyNotFound = &Error{Status: http.StatusNotFound, Code: "passkey_not_found", Message: "no such passkey"}
	errInvalidLabel    = &Error{Status: http.StatusBadRequest, Code: "invalid_label", Message: "give the passkey a name of 1 to " + strconv.Itoa(maxPasskeyLabel) + " characters"}
	// 429 with Retry-After: the limit per client address.
	ErrRateLimited = &Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "too many attempts from your address, try again later"}
	// 429 with Retry-After: failed sign-ins on this name from this device or
	// address, or on this name overall, make the next attempt wait. Names that
	// are not accounts get the same answer.
	ErrLocked = &Error{Status: http.StatusTooManyRequests, Code: "locked", Message: "too many failed sign-ins for this account; try again later, or ask an administrator to unlock it"}
	// 503 with Retry-After: the password checks are at capacity.
	ErrBusy = &Error{Status: http.StatusServiceUnavailable, Code: "busy", Message: "the server is busy checking other sign-ins; try again in a moment"}
	// 503: the user store cannot be read; requests fail closed.
	ErrUnavailable = &Error{Status: http.StatusServiceUnavailable, Code: "auth_unavailable", Message: "authentication backend unavailable"}
	// 507: the Secret holding the account records is at the size Kubernetes
	// allows, so no record in it can grow.
	ErrStateFull = &Error{Status: http.StatusInsufficientStorage, Code: "state_full", Message: "the account records are full (Secret k9w-users holds 1 MiB): nothing that grows a record can be saved; an administrator must delete unused accounts or passkeys"}

	errBadRequest    = &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "invalid request body"}
	errBodyTooBig    = &Error{Status: http.StatusRequestEntityTooLarge, Code: "body_too_large", Message: "request body too large"}
	errContentType   = &Error{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type", Message: "Content-Type must be application/json"}
	errMultipartType = &Error{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type", Message: "Content-Type must be multipart/form-data"}
	errMethod        = &Error{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "method not allowed"}
	errNotFound      = &Error{Status: http.StatusNotFound, Code: "not_found", Message: "not found"}
	errInternal      = &Error{Status: http.StatusInternalServerError, Code: "internal", Message: "internal error"}
)

func rateLimited(after time.Duration) *Error { return withRetry(ErrRateLimited, after) }

func locked(after time.Duration) *Error { return withRetry(ErrLocked, after) }

// busy is ErrBusy with a short Retry-After.
func busy() *Error { return withRetry(ErrBusy, 2*time.Second) }

func withRetry(base *Error, after time.Duration) *Error {
	e := *base
	e.RetryAfter = after
	return &e
}

// HTTPStatus returns the status and error code for err. Errors that are not
// *Error map to 500 "internal".
func HTTPStatus(err error) (int, string) {
	var e *Error
	if errors.As(err, &e) {
		return e.Status, e.Code
	}
	return errInternal.Status, errInternal.Code
}

// WriteError writes err in the API error shape, with Retry-After for
// rate_limited, locked and busy. Messages of non-*Error errors are not sent to the client.
func WriteError(w http.ResponseWriter, err error) {
	var e *Error
	if !errors.As(err, &e) {
		e = errInternal
	}
	if e.RetryAfter > 0 {
		secs := int64((e.RetryAfter + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
	}
	writeJSON(w, e.Status, map[string]any{"error": map[string]string{"code": e.Code, "message": e.Message}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// storeError is the answer to a failed write of the account records.
func storeError(err error) error {
	if errors.Is(err, store.ErrFull) {
		return ErrStateFull
	}
	return ErrUnavailable
}
