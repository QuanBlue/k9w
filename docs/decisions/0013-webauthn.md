# 0013 — Passkeys (WebAuthn) as a second factor

Status: accepted
Date: 2026-12-01

## Context

Local accounts sign in with a password and a TOTP code, and writes, shells, Secret reveals and administration ask for a code again (step-up). A TOTP code can be typed into a look-alike site and used there. A passkey cannot: the browser signs for the site's own address only. We add passkeys without changing what a sign-in is.

Interface: `docs/api.md`, appendix B.10. Threats: `docs/security.md`, "Passkeys".

## Decisions

### a. A second factor, equal to TOTP; not passwordless

The password stays the first factor. The second is a TOTP code, a passkey or a recovery code. A passkey satisfies `--require-2fa`, signs in, and is a step-up. A first sign-in may enroll either. `k9w user reset-2fa` (and the admin console) removes the authenticator, every passkey and the recovery codes.

### b. `github.com/go-webauthn/webauthn` v0.18.2

It parses CBOR and COSE and verifies challenge, origin, RP ID hash, user presence and signature. Writing that ourselves is the larger risk. Cost on linux/amd64: the binary grows by about 1.9 MB (5.5%, the UI chunks included); new modules are `go-webauthn/x`, `golang-jwt/jwt/v5`, `google/go-tpm`, `go-viper/mapstructure/v2`, `tinylib/msgp` and `philhofer/fwd`.

### c. The relying party is the host of `--external-url`

RP ID = its host name, RP origin = its origin. Passkeys are **off**, with a reason shown in the UI and the startup log, when that URL is an IP address (browsers refuse it as an RP ID), plain HTTP other than localhost (not a secure context), or a one-word host name. So the default local address `http://127.0.0.1:8080` has no passkeys; `http://localhost:8080` has.

The RP ID has no path. Under `--external-url https://host/a/k9w` every page of `https://host` can ask the browser for a k9w passkey; the person still has to approve, and such pages can already act as k9w's page (ADR 0004). Give k9w its own host name when the others are not trusted. Pages of other origins that may use the same RP ID (other ports, subdomains) can ask for an assertion too, but k9w refuses its origin.

Changing the host name orphans the passkeys. They are listed as "not usable here" and do not count as a second factor.

### d. Registration options

ES256, EdDSA or RS256. Attestation `none`: k9w does not decide which vendors to trust and learns nothing about the device. Resident key `discouraged`: the username is known from the password step. User presence is required; user verification is `preferred`, not required, because the password is the other factor and requiring it would shut out security keys without a PIN. Synced passkeys are allowed. At most 10 per account, with a credential ID of at most 1023 bytes and a public key of at most 2 KiB, because both are stored.

### e. Storage and migration

The user record gets `passkeys: [{id, data}]`. `data` (label, credential ID, public key, sign counter, AAGUID, transports, flags, RP ID, times) is sealed with AES-256-GCM under the key that seals TOTP secrets, bound to the username, account ID and credential, so someone who can write the users store but not read the keys cannot add or move a passkey. The record's MAC covers the list.

A record carries `schema: 2` only while it has a passkey. Records without one keep the old format, so no migration step runs and nothing changes for them. An older k9w does not know the fields, so its integrity check fails and the account is disabled there, instead of the passkeys being dropped silently. This build refuses a schema newer than it knows. **Before a downgrade**, remove the passkeys (`k9w user reset-2fa`).

### f. Challenges

Random, kept in memory, single use, 2 minutes, at most 4096. Each is bound to the session ID, the purpose (sign-in, step-up, registration) and the account (name, ID, session epoch). A new one for the same session and purpose replaces the old. Answering an unknown or expired one counts as a failed attempt. k9w runs one replica, as the rate limits already require.

### g. Sign counter

An assertion whose counter does not increase is refused and audited as `possible_clone`, unless both values are 0 (many passkeys do not count). The passkey stays in the record; the owner or an admin removes it.

### h. Who may add or remove a factor

- A session that has only passed the password may enroll the **first** factor, never add one to an account that has one.
- A signed-in user with a factor needs a step-up no older than 5 minutes to start (and 15 to finish, so the browser prompt has time). A signed-in user without one (2FA not required) gives the password.
- Renaming and deleting need a step-up no older than 5 minutes. Deleting ends the account's other sessions. When 2FA is required, the last factor that works at this address cannot be deleted.

### i. Limits and audit

Passkey attempts use the same per-address and per-account limits and the same lockout as TOTP; one attempt is two requests (begin, finish). Actions: `webauthn_register`, `webauthn_login`, `webauthn_rename`, `webauthn_delete`, and `stepup` with `method=passkey`; failures carry a reason. A credential appears only as the first 8 characters of a hash of its ID.

## Consequences and known gaps

- An account that enrolled a passkey first cannot add TOTP later; an admin resets two-factor and the person enrolls again.
- A recovery code signs in but is not a step-up (as before), so it cannot add a new passkey. A person who lost every factor needs an admin reset.
- With user verification `preferred`, a security key without a PIN proves possession only.
- The check that a credential is not registered to another account is not atomic with the write.
- In a cluster all accounts share one Secret (1 MiB). A usual passkey takes under 1 KiB of it, the largest accepted about 6 KiB, and there is no check on the total.
- The initial web bundle grows by under 2 KB gzipped; the passkey code and dialog are separate chunks.
- Not done: passwordless sign-in, attestation or AAGUID rules, an admin view of one user's passkeys.
