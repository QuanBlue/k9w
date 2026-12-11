# 0025 — Account security notices in private Telegram chat

Status: accepted
Date: 2026-12-11

## Context

Users who pair their personal Telegram account with k9w ([ADR 0021](0021-telegram-secret-view.md)) have a private channel with a k9w bot, yet previously learned of sign-ins from unfamiliar browsers or changes to their own account only by opening Profile > Activity. They need timely security notices delivered directly to their private chat without weakening authentication, leaking administrator metadata, or coupling sign-in availability to Telegram.

## Decision

Send account security notices to a paired account's private Telegram chat, enabled by default for every paired account, with explicit opt-out and strict isolation from cluster alert groups.

1. **Bot binding and legacy pairings.** `Pairing` records `Bot` (the truncated SHA-256 hash of the bot token that claimed the `/pair` code) and `MuteSecurity` (both `omitempty`, so existing pairings default to notices on). When an older pairing has no `Bot` (or its recorded bot token is no longer configured, e.g. after token rotation), k9w tries the configured bot tokens in deterministic cluster order (primary first) and persists the delivering bot's hash on the pairing.
2. **New-browser detection.** At completed sign-in (`signedIn`, before `rememberDevice` renews `__Host-k9w-device`), k9w checks whether the browser already holds an unexpired known-device cookie for the account's username, ID and session epoch. If not, the final successful sign-in audit event (`totp_verify`, `recovery_code`, or `webauthn_login`) carries `device=new` in `Detail`. Initial factor enrollment (`totp_enroll`, first `webauthn_register`) never adds `device=new`.
3. **Notified events.** `alertTee` forwards only successful account-security changes (plus lockouts) to `alerts.Service.NotifyAccount`: new-browser sign-in (`device=new`), password change, authenticator or passkey added/changed/removed, recovery codes renewed, account lockout (`lockout` / `login_cap`), Telegram paired (`step=confirmed`), and administrator 2FA reset, password reset, disable, enable or group change. Unpairing from the web UI or admin console sends using the `Pairing` that `Unpair` just removed. An administrator acting on their own account produces one notice, not two. Failed or denied changes send nothing.
4. **Delivery model and failure isolation.** Each replica delivers notices for the events it records via a bounded in-memory queue (128 items) and one worker goroutine started unconditionally with the alerts service. `sendMessage` does not touch `getUpdates`, so leader election is not needed, and delivery does not depend on any cluster's alerts switch. Recording an audit event or signing in never waits on or fails because of Telegram (including HTTP 403 when a user blocks the bot); when the queue is full, notices are dropped and logged. Shutdown cancels in-flight sends cleanly.
5. **Rate limits and summary.** Per account: at most one lockout notice per 15 minutes, and at most 20 notices per hour across all kinds, followed by one summarising message per hour until the sliding window reopens.
6. **Message content and D5 privacy.** Messages use HTML parse mode with every dynamic value sanitized and escaped. They include the event, UTC timestamp, IP address and short browser name (when known), and `Not you? Open k9w > Profile > Security`. They never include codes, sign-in links or inline buttons. For an action performed by an administrator on another account, only the administrator's username and action are shown — never the administrator's IP address, browser or audit detail.
7. **Self-service switch and test message.**
   - `GET /api/auth/telegram` reports `notices: {security, available, reason?}`, indicating whether the switch is on and whether at least one bot token is configured to deliver notices.
   - `PUT /api/auth/telegram/notices` (`{"security": bool}`) requires a full session, matching `Origin` and `X-CSRF-Token` for the caller's own account only. Turning notices off requires a recent step-up and queues one last notice to the private chat; turning them back on does not require a step-up. Audited as `telegram_notices`.
   - `POST /api/auth/telegram/notices/test` requires a full session, matching `Origin` and `X-CSRF-Token`, accepts no free text (`{}` or empty body only), is rate limited to 3 per minute per account, and sends a fixed test message. Audited as `telegram_notice_test`.
8. **Security invariants.** Notices go strictly to the private chat of the paired Telegram user (`chat_id > 0`), never to a cluster alert group, only when the pairing's `UserID` matches the current stored account ID (`matchesUserID`, so a deleted and recreated account never notifies its predecessor's Telegram). Removing TOTP (when a passkey remains) does not stop notices. Bot tokens and pairing codes are never logged.

## Consequences

- Paired users receive near-real-time security visibility even when cluster alert switches are off or after removing TOTP in favour of passkeys.
- A known-device cookie belongs to one session epoch. After a password change, "sign out everywhere" or the removal or replacement of a factor, the next sign-in on each browser is therefore announced once as a new browser, even a familiar one. This is on purpose: after such a change every sign-in is worth a look.
- `k9w user ...` CLI commands run in a separate process from the server and do not send Telegram notices.
- Per-replica delivery keeps sign-ins fast and avoids store writes on every login; the hourly cap is per replica rather than globally coordinated across replicas.
- `Pairing.Bot` and `Pairing.MuteSecurity` live inside the existing sealed `private` record in `k9w-alerts` (`Schema` unchanged) and are preserved across backup and restore.

### Limits against one account's flood

Every notice goes through one queue and one sender, so an account that makes many must not cost the
others theirs. One account holds at most 8 of the 128 places in the queue, and the switch takes 6
changes a minute. The last "turned off" notice is not counted in the 20 an hour (it must arrive even
when they are used up), but has a cap of its own: 3 an hour per account.
