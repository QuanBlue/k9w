# 0024 — Self-service authenticator and recovery-code management

Status: accepted (supersedes item 1 of Consequences in 0013)
Date: 2026-12-11

## Context

Under [ADR 0013](0013-webauthn.md), an account that enrolled a passkey first could not add a TOTP authenticator later without an administrator running `reset-2fa`, leaving passkey-only accounts unable to use private Telegram chat ([ADR 0021](0021-telegram-secret-view.md)). Nor was there any self-service route to move an authenticator app to a new device, remove TOTP when a passkey already covers the account, or replace spent recovery codes.

## Decision

Add four self-service `POST` routes under `/api/auth/` (`docs/api.md`, appendix B.2), keeping `POST /api/auth/totp/enroll` strictly for accounts without a second factor yet.

1. **Routes and guards.** Every route takes JSON (at most 4 KiB, no unknown fields), returns `Cache-Control: no-store`, and enforces checks in the same order as passkey management: same-origin check (when `Origin` is present), JSON decode, full authenticated session and `X-CSRF-Token`, per-address rate limit, and a step-up within 5 minutes (`AdminStepUpWindow`). A recovery-code sign-in is never a step-up, so a user who lost every factor still needs an administrator to reset two-factor.

   - `POST /api/auth/totp/change/begin` (`{}` → `{secret, otpauthUrl, pending}`) generates a 160-bit secret and returns it with an `otpauth://` URI and a sealed `pending` token.
   - `POST /api/auth/totp/change/finish` (`{pending, code}` → `{}`) verifies `pending` and the 6-digit code under the session's failure budget (`sessionAttempt`, 5 failures end the session without locking the account) and stores the encrypted secret and `LastStep` in one atomic `users.Update`. Recovery codes stay untouched.
   - `POST /api/auth/totp/remove` (`{}` → `{}`) clears TOTP if and only if at least one passkey usable on this host remains (`usablePasskeys`, excluding suspect, unreadable or other-host passkeys); otherwise `409 last_factor`. If TOTP is not enabled, `403 totp_not_enrolled`. Recovery codes stay untouched.
   - `POST /api/auth/recovery-codes` (`{}` → `{recoveryCodes}`) requires an existing second factor, replaces all recovery code hashes with 10 fresh ones (old codes stop working immediately) and returns the new codes once.

2. **Sealed `pending` token instead of the session cookie.** Unlike initial enrollment (`handleEnroll`), the pending TOTP secret does not travel in the session cookie: in a signed-in app, a concurrent background request refreshing the cookie's `lastSeen` timestamp could overwrite a pending secret mid-setup. Instead, `pending` is sealed with AES-256-GCM under the TOTP key with its own AAD (`k9w/totp-pending/v1`, distinct from `totpAAD` and `passkeyAAD`) and carries the secret, username, account ID, session epoch, `loginRef`, the account's TOTP fingerprint at `begin` (`prevFp`), and a 10-minute expiry. Binding to `loginRef` rather than `SID` allows the user to complete a fresh step-up between `begin` and `finish` (which rotates `SID`) without losing the QR code already scanned. Checking `prevFp` and `SessionEpoch` inside `users.Update` guarantees single use across both adding (epoch unchanged) and replacing (epoch incremented), including across replicas and concurrent requests, with no server-side pending table.

3. **Session lifetime and rotation.** Adding TOTP and renewing recovery codes keep other sessions open. Replacing or removing TOTP increments `SessionEpoch`, ends every other session of the account, and issues a new cookie to the caller in the exact order of passkey deletion: `table.rotate` marks the old `SID` rotated before the new epoch is stored (so an in-flight request with the old cookie never clears the new one), and if the store write fails, a usable cookie with the new `SID` and old epoch is issued so the caller is not logged out by a transient store error. When a newer-epoch cookie reaches another replica whose short-lived user cache still holds the older epoch for the same account ID, that replica refreshes the account record once.

4. **Telegram invalidation.** Replacing or removing TOTP changes both `TOTPFingerprint` and `SessionEpoch`, which immediately invalidates any open 30-minute Telegram OTP window and any unredeemed Secret link ([ADR 0021](0021-telegram-secret-view.md)).

5. **Audit.** `totp_enroll` carries `Detail` `step=added`, `step=replaced`, or `step=removed` (with `reason=...` on refusals and failures). Recovery-code regeneration records `recovery_codes_renew`. No secret, code, `pending` token, or recovery code is ever logged.

## Consequences

- Passkey-first accounts can add an authenticator app and pair Telegram without administrator intervention; replacing a phone or rotating recovery codes is self-service.
- The user record format does not change (`Schema` is unchanged) and `GET /api/auth/webauthn/credentials` already reports `totp` and `recoveryCodes`.
- Losing every factor still requires an administrator to run `reset-2fa`; recovery codes sign in only and never authorise factor changes.

### What counts as the remaining factor

The authenticator app can be removed only while a passkey that works at this address, is not flagged
as copied, and verifies its user remains. A passkey registered without user verification signs in as
a second factor but gives no step-up, so an account left with only that could not manage its factors.

### Whose activity

The audit log goes by account name. The account page shows nothing from before the account was made:
the time comes from the version counter of the signed record, which starts at the creation time in
milliseconds, so no new field is needed that an older release would drop. For accounts older than
that counter the latest `user_add` in the log decides.
