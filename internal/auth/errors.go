package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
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
	// 401: password accepted, TOTP code still needed.
	ErrTOTPRequired = &Error{Status: http.StatusUnauthorized, Code: "totp_required", Message: "TOTP verification required"}
	// 401: password accepted, TOTP enrollment required before anything else.
	ErrEnrollRequired = &Error{Status: http.StatusUnauthorized, Code: "enroll_required", Message: "TOTP enrollment required"}
	// 401: the password is a temporary one; the user must choose a new one
	// before anything else.
	ErrPasswordChangeRequired = &Error{Status: http.StatusUnauthorized, Code: "password_change_required", Message: "a new password must be chosen"}
	// 401: the action needs a TOTP verification within the step-up window.
	ErrStepUpRequired = &Error{Status: http.StatusUnauthorized, Code: "stepup_required", Message: "recent TOTP verification required"}
	// 401: wrong username, password or code. Same body whatever was wrong.
	ErrInvalidCredentials = &Error{Status: http.StatusUnauthorized, Code: "invalid_credentials", Message: "invalid credentials"}
	// 403: X-CSRF-Token missing or wrong.
	ErrCSRF = &Error{Status: http.StatusForbidden, Code: "csrf_failed", Message: "missing or invalid CSRF token"}
	// 403: Origin header missing or not the external origin.
	ErrOrigin = &Error{Status: http.StatusForbidden, Code: "invalid_origin", Message: "missing or invalid Origin header"}
	// 403: the account has a group outside the allowlist.
	ErrGroupNotAllowed = &Error{Status: http.StatusForbidden, Code: "forbidden", Message: "account has groups that are not allowed"}
	// 403: step-up asked for by a user without TOTP.
	ErrTOTPNotEnrolled = &Error{Status: http.StatusForbidden, Code: "totp_not_enrolled", Message: "TOTP is not enrolled for this account"}
	// 409: enrollment confirmed for an account that already has TOTP.
	ErrAlreadyEnrolled = &Error{Status: http.StatusConflict, Code: "already_enrolled", Message: "TOTP is already enrolled"}
	// 429 with Retry-After.
	ErrRateLimited = &Error{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "too many attempts, try again later"}
	// 503: the user store cannot be read; requests fail closed.
	ErrUnavailable = &Error{Status: http.StatusServiceUnavailable, Code: "auth_unavailable", Message: "authentication backend unavailable"}

	errBadRequest  = &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "invalid request body"}
	errBodyTooBig  = &Error{Status: http.StatusRequestEntityTooLarge, Code: "body_too_large", Message: "request body too large"}
	errContentType = &Error{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type", Message: "Content-Type must be application/json"}
	errMethod      = &Error{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "method not allowed"}
	errNotFound    = &Error{Status: http.StatusNotFound, Code: "not_found", Message: "not found"}
	errInternal    = &Error{Status: http.StatusInternalServerError, Code: "internal", Message: "internal error"}
)

func rateLimited(after time.Duration) *Error {
	e := *ErrRateLimited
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
// rate_limited. Messages of non-*Error errors are not sent to the client.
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
