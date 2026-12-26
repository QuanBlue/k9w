# Security

This page describes what k9w protects, who it protects it from, and how each control works, as the code does it today. A list of what is not implemented or not verified is at the end. To report a vulnerability, see [SECURITY.md](../SECURITY.md).

k9w can read Secrets and open shells in a cluster. The design rules are: safe defaults; Kubernetes RBAC decides what a user may do, through impersonation (on a cluster used with a [shared identity](#shared-identity) there is no impersonation, and k9w enforces the roles itself, within what that one credential allows); and no cluster data served without either dev mode or a login. k9w adds its own refusals on top (features, protected namespaces, its own objects).

## Status

| Mode | State |
|---|---|
| Dev mode (`--dev-kubeconfig`) | Works. No login. Loopback only. For building and trying the UI |
| Local mode (`--kubeconfig`, `--users-file`) | Works. Login, two-factor (TOTP or passkey), impersonation, shell. For development and testing. See [local-mode.md](local-mode.md) |
| In-cluster mode (ServiceAccount, accounts in Secrets) | Installed with the Helm chart (`deploy/helm/k9w`) on kind behind Envoy Gateway over HTTPS by `hack/kind-install-e2e.sh`: login, TOTP enrolment, `k9w user` in the pod, sub paths, uninstall with `keepData` and reinstall keeping accounts; the uninstall that deletes everything by `hack/uninstall-e2e.sh`. It also runs on a production cluster of the maintainer |
| AI assistant (`--feature-ai`, `--ai-config` or the admin console) | Built. Off by default. Sends cluster data the user can read to a model provider. Tested with scripted model servers only (unit tests and `hack/e2e/fake-llm.mjs`); the test suite never calls a real provider. See [AI assistant](#ai-assistant) |

Verified so far: unit tests, an end-to-end run in Chromium against a kind cluster in dev and local mode (`hack/e2e`, the assistant modes against a scripted model, the Backup section against a fake S3 server), a kind-tagged impersonation test, and for [several replicas](#replicas) two of each shared service (sign-in and passkeys, statistics, the assistant's token budget, port forward records) on the Secrets of a real API server with the chart's Role (`hack/replicas-it.sh`), and one manual run of two pods installed by the chart, before and after a rollout restart. [Scheduled backups](#scheduled-backups-to-object-storage) have run against a MinIO container, into local mode and into a kind namespace (`hack/objbackup-it.sh`). Nothing here has had an independent security review.

## Threat model

### Assets

- Access to the cluster as each user, including Secret contents and shells in containers.
- Account credentials: password hashes, TOTP secrets, passkeys (public keys and counters), recovery codes.
- The application keys in `k9w-keys` (encryption of TOTP secrets and passkeys, session sealing, CSRF, integrity MACs, assistant API keys, stored conversations). Whoever has them with the data they protect has everything.
- Session cookies.
- The kubeconfig or ServiceAccount credential that k9w uses to impersonate, and the credentials of the remote clusters added in the admin console.
- The audit log.
- With the assistant on: the model provider API keys, and the cluster data the user can read (YAML, events, logs, metrics, Helm values) while it is in a conversation or on its way to the provider. Conversations are stored, sealed with `conv-key`, for up to 7 days without use.
- Backup files (`.k9wb`) and safety backups: each holds every application key with the data they protect.

### Actors

| Actor | Can |
|---|---|
| Unauthenticated network client | Reach the login endpoints and the static files, and use a [port forward](#port-forwarding) whose link they have |
| Authenticated user | Do what the RBAC of the groups the cluster's access table gives the account allows (in [shared identity](#shared-identity) mode, what k9w's own role check allows), within the features the server enables |
| Malicious web page in a user's browser | Make the browser send requests, open WebSockets, try DNS rebinding |
| Another application on the same host, when k9w runs under a sub path | Run script in k9w's origin, if that application has an XSS bug or is hostile; see [Sub path and a shared origin](#sub-path-and-a-shared-origin) |
| Operator with `kubectl exec` into the k9w pod | Run `k9w user ...` and read the pod's Secrets, if RBAC allows |
| Someone who can read the k9w namespace's Secrets | Read the user records and the keys, and with the keys decrypt TOTP secrets, stored API keys, remote cluster credentials and stored assistant conversations |
| Someone who can write the k9w namespace's Secrets | Delete state, put back an older copy of a record, clear lockouts and token counters; not make a session or a valid signed record without the keys. See [Replicas](#replicas). The chart's [state guard](deploy.md#what-protects-the-state) stops accidents (a forced upgrade, a replace), not this person: whoever may update a Secret may annotate it |
| Whoever holds a backup file (`.k9wb`) | With the passphrase or an age identity, everything the keys protect. Without it, the size and the key derivation parameters. See [Backups](#backups) |
| Whoever can read or write the backup bucket | Read: object names, sizes and times. Write: delete backups or plant one encrypted to the public keys. See [Scheduled backups](#scheduled-backups-to-object-storage) |
| Someone who gets code execution inside k9w | Use the impersonation permission |
| A user inside a container they opened a shell in | Do what that container allows |
| A page served by a pod through a port forward | Run script in the user's browser, in a sandbox without an origin; see [Port forwarding](#port-forwarding) |
| Whoever writes text the cluster shows (a log line, an annotation, an object name, a Helm value) | When the assistant is on, put text in front of the model. It cannot make the assistant write; see [AI assistant](#ai-assistant) |
| The model provider | Sees everything the assistant sends it: the user's questions, and the YAML, logs and other data the assistant read for that user |

### Trust boundaries

1. Browser to k9w: plain HTTP from k9w's point of view. TLS is expected to end in front of it, at an ingress or proxy. The `Origin` and `Host` headers and the cookie are the checks.
2. k9w to each API server (the primary one and remote clusters): authenticated with the kubeconfig, the ServiceAccount or the stored cluster credential, then each user request impersonates a user. That API server's RBAC decides. See [Remote clusters](#remote-clusters).
3. k9w to its stores: files next to the users file (local mode) or Secrets in its namespace (in-cluster) for accounts, keys, assistant settings, remote clusters and the state that replicas share (sign-in counts, statistics, token counters, port forwards, passkey challenges, conversations). Every write is a compare-and-swap on the object's version, so concurrent writers retry instead of overwriting each other. See [Replicas](#replicas).
4. k9w to containers: shells go through the API server's exec endpoint, as the impersonated user.
5. k9w to the model provider (only with `--feature-ai`): HTTPS to the `baseURL` of each provider in the assistant configuration, with an API key. Cluster data crosses this boundary. Apart from the browser, it is the only place where k9w sends cluster data to another party.
6. Browser to a pod's application (only with `--feature-port-forward`): k9w proxies HTTP between them, and treats everything the pod answers as untrusted. See [Port forwarding](#port-forwarding).
7. k9w to object storage (only with `backup.objectStorage` / `--backup-s3-bucket`): signed requests (SigV4) over https to the endpoint set by the operator, with an access key from a mounted Secret or temporary credentials from STS. What crosses is a `.k9wb` backup encrypted to age public keys, never the identities. See [Scheduled backups](#scheduled-backups-to-object-storage).

### Threats and mitigations

| Threat | Mitigation | Remaining risk |
|---|---|---|
| Password guessing | argon2id (64 MiB, 3 passes, 2 lanes), 12-character minimum, waits per (username, address) and per known device, a cap per username over all addresses, a limit per address ([Rate limiting](#rate-limiting-and-lockout)) | An attacker over many addresses who passes the cap per username makes new devices of that account wait (an hour at most); known devices still sign in. Someone behind the same address as the owner, without the owner's device cookie, can make that address wait |
| Username enumeration | Same `401 invalid_credentials` for unknown and wrong; an argon2 verification runs for unknown names too | Response timing under load is not measured |
| Stolen password | A second factor (TOTP or passkey) is required by default; recovery codes are single use | A user who loses every factor and the recovery codes needs an operator |
| TOTP replay | The accepted time step is stored with the account; the same or an earlier step is refused | None known |
| Phishing: a look-alike site relays the sign-in | [Passkeys](#passkeys): the browser signs for k9w's own origin only, and the server checks the origin, the RP ID hash, the challenge and the signature | TOTP codes and recovery codes can still be typed into such a site. An account that keeps TOTP next to a passkey can still be phished through the code |
| A replayed or forged passkey answer | Challenges are random, single use, valid 2 minutes and bound to the session, the purpose and the account; the signature is verified with the stored public key | None known |
| Cloned authenticator | A signature counter that does not increase is refused and audited (`reason=possible_clone`) | Passkeys that do not count (synced ones usually report 0) cannot be checked |
| Lost phone or security key | Recovery codes sign in; another passkey or TOTP still steps up; an admin (or `k9w user reset-2fa`) removes every factor and ends the sessions | A recovery code is not a step-up, so a person with no other factor needs an admin reset before changing anything |
| Adding a second factor with a stolen password or cookie | A session that only passed the password can enroll the first factor of an account, never another; adding or removing a passkey needs the CSRF token and a verification from the last 5 minutes | An account that has not enrolled yet is enrolled by whoever uses its password first |
| Stolen session cookie | `HttpOnly`, `Secure`, `SameSite=Strict`, `__Host-` prefix (`__Secure-` with `Path=<base>` under a sub path); idle and absolute timeouts; logout-all; sessions end when the account is disabled, deleted or regrouped | A copied cookie works from another machine until it ends. Under a base path the cookie has no `__Host-` protection: see [Base path and the cookie](#base-path-and-the-cookie) |
| CSRF | `SameSite=Strict`, a per-session token in `X-CSRF-Token` on every non-GET request, and an exact `Origin` check before a session exists | None known |
| Cross-site WebSocket hijacking | The `/ws` upgrade needs the session cookie and an `Origin` that exactly equals the external URL | None known |
| DNS rebinding | `Host` must be the listen address or the external host; otherwise `421 invalid_host`. Dev mode also demands a loopback external URL | `/healthz` and `/readyz` skip the check, and reveal nothing beyond up or down |
| Privilege escalation through impersonation | `k9w:` prefix, colon-free names, group allowlist, `system:` groups refused, fail-closed transport guard. See [Impersonation](#impersonation) | RBAC cannot restrict user names; see below |
| Reading Secrets in the UI | Secret values are masked on the server in YAML, JSON and describe; lists do not request object bodies. RBAC still decides whether a user can read a Secret at all | Only core `v1` Secrets are masked; see [Secret masking](#secret-masking) |
| Shell abuse | Off by default; needs a two-factor step-up; the page asks before running a shell opened by a link, reload or history step; limits per connection and per user; idle timeout and maximum lifetime; a closed shell is hung up; access is [checked again](#sessions) while it is open; audit entries; RBAC for `pods/exec` | A user who may open a shell can run anything the container allows. A program that ignores Ctrl-C and end of input keeps running in the container after its shell is closed |
| XSS | `script-src 'self'`, no inline script, no `eval`, no CDN; frame and object embedding denied | `style-src` allows inline styles, which xterm.js needs |
| Clickjacking | `frame-ancestors 'none'`, `X-Frame-Options: DENY` | None known |
| A pod's page, or a leaked link, through a port forward | Off by default; a sandbox without an origin; the link ends with the session. See [Port forwarding](#port-forwarding) | Whoever has the link can use that pod port until the forward ends |
| Slow or oversized requests | Header, read and write timeouts; 1 MiB body limit (4 KiB for auth); WebSocket frame limit; bounded send queue | No global connection limit |
| Slow WebSocket client | The send queue is capped; a client that falls behind is disconnected. Log and shell streams pause instead | None known |
| Memory exhaustion by logins | One password hash at a time, a short queue, then `429` | Peak memory during a login rises by the 64 MiB hash |
| Audit tampering or loss | Every line goes to standard output. Local mode also appends it to `audit.jsonl` next to the users file, which the admin console shows (rotated above 10 MiB, one older file kept). In a cluster the console shows the audit file of a volume (one replica), or else the latest 5000 events from the pod's memory. A webhook can send every event elsewhere. All are written by the same sanitising logger. See [Audit sinks](#audit-sinks) | A failing sink never stops k9w, and a file is not tamper-proof; send the log to a store the k9w operator cannot edit |
| Theft of user data from the store | Passwords hashed, TOTP secrets and passkeys encrypted, recovery codes hashed | Whoever reads both the users and the keys can decrypt TOTP secrets |
| Replicas, or a replica and the CLI, overwrite each other's state | Every write to a state Secret or file is a compare-and-swap on its version (`resourceVersion`, file counter); a conflict reads again and retries, and counts are added as batches that apply once. With several replicas, a Secret that cannot be read makes the replica refuse rather than guess | Counts a pod had not written when it was killed (up to 30 seconds of statistics, 10 seconds of token counts). The unsigned documents can be reset by whoever writes them; see [Replicas](#replicas) |
| Reading stored assistant conversations | Stored sealed with `conv-key` (AES-256-GCM, gzip first, bound to id, owner and cluster), in 16 Secrets or files of mode 0600; at most 256 KiB each, 10 per account, deleted after 7 days without use or when the account is deleted, disabled, reset or signed out everywhere | Whoever reads both `k9w-conv-*` and `k9w-keys` reads every conversation; see [AI assistant](#ai-assistant) |
| A backup file is stolen | Encrypted with a key from an argon2id passphrase (16 characters at least) or to age public keys; tampering, cutting and reordering are detected before anything is written | A weak passphrase. The file holds every key: see [Backups](#backups) |
| A crafted backup is restored to take over k9w | The restore checks the file's integrity and shows which installation made it; the CLI needs write access to the Secrets, the console `k9w:super-admin`, a step-up after the preview and the typed namespace | A restore trusts the file completely: restore only files you made or trust |
| A restore runs while servers keep writing | A lock in `k9w-keys` makes every replica answer `503`, cut its streams and refuse writes to the replaced stores until it has reloaded; a safety backup is taken first | A restore signs everyone out and takes about 15 seconds; a crash leaves a lock that expires after 10 minutes |
| Backups in a bucket are read, deleted or replaced | Encrypted to public keys (the server cannot read them); the credentials may be limited to the prefix; k9w never overwrites an object and deletes only its own old ones after a good upload | Whoever writes the bucket can delete backups (use versioning or Object Lock) or plant one; see [Scheduled backups](#scheduled-backups-to-object-storage) |
| Script from another application on a shared host (sub path) | None in k9w: the browser treats all paths of one origin as one site. Use a dedicated host | Full: such script uses the k9w API with the user's session; see below |
| Path confusion under a sub path (`..`, `//`, encoded `/` or `.`, prefix without a segment boundary) | Non-canonical paths under the base path and anything outside it are `404` before routing; the base path itself is validated at start | None known |

### Sub path and a shared origin

k9w can be served under a path of a host that other applications also use
(`https://admin.example.com/k9w`, [ADR 0004](decisions/0004-base-path.md)). The browser's
security boundary is the **origin** (scheme, host, port), not the path. Every application on
`admin.example.com` is the same origin as k9w, so script running in any of them (an XSS bug
there, a compromised or hostile application) can:

- call the k9w API with the user's session and read every answer, including the CSRF token
  from `GET <base>/api/me`, and then send writes, step-ups and logouts;
- open `<base>/ws`, which passes the `Origin` check because the origin is the same, and read
  streams or drive a shell after a step-up.

A passkey belongs to the host name, not to the path, so such script can also ask the browser
for a k9w passkey; the person sees the browser's prompt.

`HttpOnly`, the cookie `Path`, `SameSite=Strict`, the CSRF token and the `Origin` check do
not stop same-origin script. The cookie path keeps two k9w instances on one host from
sharing a session, and that is all it does. The e2e check for two instances on one host
confirms both halves: separate sessions, and a page of one instance reading the other's
`/api/me` with the other's cookie.

The same applies to what k9w keeps in the browser's local storage. Bookmarks (`:bm`) are
names and k9w addresses: no object data, Secret values or tokens, but they do show names of
namespaces, resources and filters to anyone with the same browser profile and any script of
the same origin. Each account sees its own list only. Signing out drops the recently used
namespaces, the id of the last assistant conversation and the header's usage history, and so
does signing in as another account. Opening a bookmark is opening a link: the
server and Kubernetes check it as the signed-in user.

Use a dedicated host (`https://k9w.example.com`) when shells, Secret reveal or write actions
are enabled, or when the other applications on the shared host are not trusted as much as
k9w itself.

### Out of scope

- A compromised browser, or malware on the user's machine.
- A malicious cluster administrator, or anyone who can already impersonate k9w's install user and role groups through other means.
- A compromised API server, or etcd read without encryption at rest.
- Denial of service by a client that holds many connections.
- Supply-chain attacks on dependencies beyond what CI checks today.
- Confidentiality of what containers write to their logs and environment. k9w shows it as the cluster returns it.
- Multi-tenant isolation between k9w users beyond what RBAC gives them.
- Logging in with something other than a local account (no OIDC, no passwordless sign-in).
- With the assistant on: what a model provider does with the data it receives, and whether the assistant's answers are right.

## Authentication

Accounts are local. Each has a username, a random id, an argon2id password hash, groups, an optional TOTP secret, up to 10 passkeys, recovery code hashes, a session epoch and a disabled flag.

- **Passwords.** At least 12 characters, at most 256 bytes, valid UTF-8, no control characters. A password being set is also refused when it is common or too simple (a built-in list of common words and passwords with digits or punctuation around them, repeated pieces, keyboard runs, fewer than five different characters) or when it contains the username (names of 3 characters or more). The list is a small curated one, not a breach corpus. Passwords already stored are not checked again. argon2id with 64 MiB memory, 3 passes and 2 threads; the salt is random. Parameters are read from the stored hash with upper limits, so a damaged record cannot exhaust memory. If the configured parameters change, a hash is rewritten at the next successful login.
- **Timing.** An unknown, disabled or malformed account still costs one verification against a dummy hash.
- **Login.** `POST /api/auth/login` with username and password. The answer says what comes next: `totp` (give the second factor), `enroll_totp` (enroll one) or `done`, and which factors can answer.
- **Second factor.** A TOTP code, a [passkey](#passkeys) or a recovery code. TOTP and passkeys are equal: either one meets the requirement, signs in and is a step-up.
- **TOTP.** 6 digits, 30-second step, SHA-1, one step of drift in either direction. The time step of an accepted code is stored in the account in the same atomic update that accepts it, so two parallel requests cannot both succeed with one code. The secret is encrypted with AES-256-GCM, with the username as additional data, so a ciphertext copied into another account does not decrypt.
- **Enrollment.** The server makes a 160-bit secret and returns it with an `otpauth://` URL, which the browser turns into a QR code. The secret travels in the sealed session cookie until confirmed. Confirmation stores it and returns 10 recovery codes of 100 bits each. Someone who already has a full session (possible when the account has no second factor) must also give the current password, under the counter of that session (five failures end it), and confirming ends the account's other sessions. `/api/auth/totp/enroll` stays refused for an account that already has any second factor. A signed-in account that already has a second factor (including a passkey-first account) can add, replace or remove an authenticator app and renew its recovery codes through the self-service routes ([ADR 0024](decisions/0024-self-service-factors.md)), each requiring the CSRF token and a step-up within 5 minutes. The app can be removed only while a passkey that verifies its user remains: one that only proves presence signs in but is no step-up.
- **Recovery codes.** Shown once. Stored as SHA-256 over the username and the code. A code is removed in an atomic update when used. A recovery-code login is not a step-up.
- **A second factor is mandatory.** An account without one enrolls TOTP or a passkey at its first login; nothing else works until it does. `--require-2fa` (and `K9W_REQUIRE_2FA`, and the `require-2fa` setting) no longer exist: `--require-2fa=false` makes k9w refuse to start, and a `require-2fa` key left in `settings.json` is dropped with a logged warning. Dev mode has no login and is not affected. A recovery code logs in but is never a step-up.
- **Issuer.** The name an authenticator shows for the account is `--totp-issuer` (`K9W_TOTP_ISSUER`, Helm `auth.totpIssuer`, default `k9w`; at most 64 characters, no `:` or control characters). It is percent-encoded in the `otpauth://` label and query. The enrollment screen shows the secret in blocks of 4 with a copy button.
- **Enrollment links.** An account made or reset in the admin console, or with `k9w user add` or `link`, has no password. k9w returns a link once (`<external URL>/#enroll=<name>.<secret>`, 256 random bits); whoever opens it chooses the password and goes on to the second factor. The link works once, for 72 hours; a newer link, a CLI `passwd` or a reset replaces it, and a disabled account cannot use it. Only a hash of it is stored, in the account record. The token sits in the URL fragment, so no server or proxy logs it, and the page removes it from the address bar at once. Making a link ends the account's sessions and, for a reset, its old password; the second factor stays, so a link alone does not sign in to an account that has one. For a **new** account the first person to open the link owns it: send it over a safe channel and check that the right person set it up (a link that "was already used" is the warning sign). Attempts are rate limited per address, and use and refusal are audited (`enroll_link`).
- **Temporary passwords.** `k9w user add --password --temporary` and `k9w user passwd --temporary` mark the account `mustChangePassword` and raise the session epoch; so did accounts made by earlier versions in the console, and they keep working. Login then issues a limited stage that allows only `POST /api/auth/password` (current and new password, new must differ). After that the user goes on to second-factor enrollment or verification. A full cookie for such an account is refused.
- **Account store.** Updates are compare-and-swap on a version (the file's counter, or the Secret's `resourceVersion`), so the server and the CLI do not overwrite each other. Group names are checked when an account is created and again at every login and request.
- **User CLI.** `k9w user add|link|list|passwd|disable|enable|reset-2fa|unlock|delete`. `add` and `link` print an enrollment link; passwords, with `add --password` and `passwd`, come from stdin only. `link`, `passwd`, `disable` and `reset-2fa` raise the session epoch, which ends the user's sessions. `reset-2fa` (also in the admin console) removes the TOTP secret, every passkey and the recovery codes. `list` shows how many passkeys each account has and whether a link is pending or expired.
- **Admin console.** Members of `k9w:super-admin` also manage accounts in the browser (local and in-cluster mode; docs/api.md B.6). A new or reset account gets an enrollment link; an admin never knows a password. An admin cannot change their own account there.
- **Admin console limits.** Group changes, an allowlist change on the settings page and account create/patch take one lock, and check the allowlist where they write, so an account cannot be given a group a concurrent change removes. Settings are applied to the file as a difference inside the write, so a group created meanwhile is kept, and a failed restart falls back to the old settings but keeps the live allowlist. A `kubeconfig` or `context` set on the web is read as data and refused if its context uses an `exec` plugin or auth provider (nothing is run before you confirm); the cluster check answers a class, and the detail goes to the log. The audit page reads the file from its end, stops at the page limit and skips lines over 16 KiB. The revocation list (logged-out sessions) has a per-account cap of 100 live entries, so one account cannot fill it: past the cap that account's logout ends its own other sessions by epoch, and nobody else is affected. Beyond 4,000 entries in all, an account may add only up to a reserve of 20, and the list ends at 6,000 (under 800 KiB of the Secret's 1 MiB): accounts that use their whole share (40 of them) cannot keep the other 100 accounts from their reserve. A damaged revocation list is reset so logouts keep working, with an error log and an `integrity_violation` audit line (`revocations`); sessions logged out earlier stay valid until they expire. Starting an enrolment is limited per account as well as per address.

### Passkeys

WebAuthn, as a second factor after the password ([ADR 0013](decisions/0013-webauthn.md)).

- **Where they work.** The relying party ID is the host of `--external-url`, the expected origin is its origin. They are off, with the reason shown in the UI and the startup log, for an IP address (so `http://127.0.0.1:8080` has none; `http://localhost:8080` has), for plain HTTP other than localhost, and for a one-word host name. A passkey made for another host name is listed as not usable and does not count as a factor.
- **Changing the host name.** Every passkey stops working. k9w cannot move them. At start it logs a warning with the number of passkeys and the accounts left with no second factor; the Users section and the diagnostics show the same, and the settings page warns before `external-url` is saved. Those accounts need `reset-2fa`.
- **One host per k9w.** A passkey is bound to a host name, not to a path or a port. Every page of the same origin (other paths) can ask the browser for a k9w passkey and could use the answer, which adds to the risks in [Sub path and a shared origin](#sub-path-and-a-shared-origin). Give k9w a host name of its own when passkeys matter. Pages of other ports or subdomains that may use the ID get an answer that k9w refuses, because it names their origin.
- **What is checked.** The challenge, the origin, the RP ID hash, the user-presence flag, user verification, the signature, that the credential is the account's, and that its backup eligibility has not changed.
- **User verification (PIN, fingerprint, face)** is required to register a passkey and for a step-up with one. At sign-in it is required for every passkey that has verified its user before. A passkey that an earlier version registered without it (for example a security key with no PIN) still signs in, after the password, but gives no step-up; it is marked in `:passkeys`. Set a PIN and use it once, or register it again. An account whose only factor is a key that cannot verify needs `reset-2fa` and a new factor before it can step up.
- **Sign counter.** An answer whose counter is not above the stored one (unless both are 0) means two devices may hold the key, and k9w cannot tell which one is the original. The passkey is **disabled for both**, every session of the account ends, and the attempt is audited (`reason=possible_clone`). The owner signs in with another factor and deletes it; with no other factor an admin runs `reset-2fa`. The Users section marks such accounts. An authenticator with a faulty counter is disabled the same way.
- **Challenges.** Single use, valid 2 minutes, bound to the session id, the purpose (sign-in, step-up, registration) and the account with its session epoch. Answering an unknown or expired one counts as a failed attempt. In dev and local mode they are kept in memory, at most 4096. In a cluster they are in the Secret `k9w-challenges`, sealed, so any [replica](#replicas) can finish what another began: at most 8 per account, 1024 and 512 KiB in all, those closest to expiry dropped first. A challenge is removed with a compare-and-swap before the answer is checked, so it is answered once. When the Secret cannot be used, passkey steps answer `503 auth_unavailable`.
- **Registration.** ES256, EdDSA or RS256; attestation `none`; resident key `discouraged`; the account's existing credentials are excluded. A name of at most 64 printable characters, at most 10 per account, a credential ID of at most 1023 bytes and a public key of at most 2 KiB. All accounts share the Secret `k9w-users` (1 MiB): a registration that would take the records of all accounts past 800 KiB is refused with `409 passkey_storage_full` before anything is written, so that other account changes do not start failing. The first factor of an account comes with recovery codes. A signed-in user who has a factor needs the CSRF token and a verification from the last 5 minutes to start and 15 to finish.
- **Deleting.** Needs a verification from the last 5 minutes. It ends the account's other sessions and replaces this one. While a second factor is required, the last one that works at this address cannot be deleted.
- **At rest.** The user record holds, per passkey, a hash of the credential ID and a value sealed with AES-256-GCM under the TOTP key: name, credential ID, public key, counter, AAGUID, transports, flags, RP ID and times. The seal is bound to the username, the account id and the credential, and the record's [integrity MAC](#3-integrity-mac-on-stored-records) covers the list. A record with a passkey or a pending enrollment link carries a newer schema number: an older k9w fails its integrity check and disables that account, and this one refuses schemas it does not know. See [downgrades](deploy.md#rolling-back-to-an-older-release).
- **Logs.** A credential appears only as the first 8 characters of the hash of its ID. IDs, keys and challenges are not logged.

## Sessions

### Base path and the cookie

`__Host-` is the strongest cookie prefix: the browser refuses to store it unless it is `Secure`, has no `Domain` and has `Path=/`, so neither a sibling subdomain nor another path on the host can set or replace it. Under a base path k9w uses `__Secure-k9w` with `Path=<base>` instead. It is still `Secure`, `HttpOnly`, `SameSite=Strict` and has no `Domain`, but a page on a **sibling subdomain** (`evil.example.com` for `k9w.example.com`) or a parent domain can set a cookie with the same name for the whole registrable domain. The browser then sends the attacker's own, valid session cookie to k9w: a login CSRF (the victim acts as the attacker's account). Needing control of a sibling subdomain, this is a deployment risk, not a code one.

A `__Host-` cookie with `Path=/` under a base path would work technically, but it would be sent to every other application on that host (leaking the session to them, which is worse) and it would collide with another k9w or app using the same name. So k9w does not do it.

Recommendation: serve k9w on a **dedicated host** (`https://k9w.example.com/`, no base path) so it gets `__Host-k9w`. If a base path is unavoidable, do not let untrusted parties run anything on sibling subdomains or on the other paths of that host, and do not share the host with applications that can set cookies.

The session is a cookie named `__Host-k9w`: `HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/`, no `Domain`. Under a base path (`--external-url https://admin.example.com/a/k9w`) it is `__Secure-k9w` with `Path=/a/k9w` and the same flags, because a `__Host-` cookie must have `Path=/`; logout clears the same name and path. Its content is sealed with XChaCha20-Poly1305, so the browser can neither read nor change it. Under a base path the sealing also binds the cookie name and path, so a cookie of one instance does not open in another that shares the keys. It holds the session id, username, account id, session epoch, issue time, last-seen time, last step-up time and, during enrollment, the pending TOTP secret.

- **Stages.** A cookie issued after the password step authenticates only the next step (second factor or enrollment) and expires after 10 minutes. Only a cookie from a completed login authenticates API requests. A new session id is created at each stage and at each step-up.
- **Timeouts.** Idle 30 minutes and absolute 12 hours by default; both are settings an admin can change. The absolute timeout is capped at 12 hours (config and settings validator refuse more); the idle timeout is at least 1 minute and never above the absolute one (an idle value nobody set follows a lower absolute value). The cookie is re-issued with a fresh last-seen time at most once a minute, or every half idle timeout when that is shorter (so an idle timeout of a minute or two works). `/api/me` reports `expiresAt` and `idleExpiresAt`; the header counts down to the earlier one, a warning appears 10 minutes before it, and at the end the page closes the WebSocket and shows sign-in, then returns to the page the user was on (`returnTo`, same-origin paths inside the base path only).
- **Session list.** `:sessions` shows each login of the signed-in account (address, browser, sign-in time, last activity) and ends any but the current one, with its open streams and port forwards (audit `session_revoke`). The list is built from requests seen: in a cluster it is shared through `k9w-activity`, with several replicas it can be up to about 90 seconds behind, and after a restart without that Secret a login shows again at its next request. "Sign out everywhere" (`:logout-all`) ends all of them, listed or not.
- **Account id.** Every account gets a random id when it is created, and a cookie matches only the account with that id. A cookie of a deleted account therefore stays useless after the name is created again. Accounts created by earlier versions have no id until they are re-created; if you add an account to the store by hand, give it a unique random `id`.
- **Cacheable responses.** The cookie is set or cleared only on `/api/` responses (always `Cache-Control: no-store`) and the WebSocket upgrade, never on static files, so a shared cache cannot store a session. Loading static files therefore does not move the cookie's last-seen time.
- **Epoch.** Every request compares the cookie's epoch with the account's. Disabling, deleting or changing the password, `reset-2fa` and logout-all end all sessions of the account; deleting a passkey, or replacing or removing TOTP, ends the others. The account record is cached for 5 seconds (4 with [several replicas](#replicas)), so a change made by the CLI or on another replica takes effect within that window, and at once on the server it was made through. A restore raises every restored account's epoch above both its backed-up and its current one, which ends every session. An account deleted after the backup (or deleted and made again, with another id) has no current record to stay above, so its epoch jumps by at least 2^32 plus a random amount: a cookie issued between the backup and the deletion does not come back with the restore.
- **CSRF token.** An HMAC of the session id under the CSRF key, so nothing is stored per session. `GET /api/me` returns it.
- **WebSocket.** The upgrade needs the session. The server closes the socket with status 1008 ("session ended") after logout, logout-all, a disabled, deleted or regrouped account, or either timeout. On the replica that handled a logout, a password or passkey change, or a change to users or groups in the admin console this happens at once; changes made with the CLI or on another replica act at the next check, within 60 seconds. A new subscription or log stream is accepted for up to 5 seconds on a check already passed (1 second with several replicas); a new shell always checks.
- **Access in the cluster.** Kubernetes authorizes a watch, a log follow or a shell only when it is opened. So every `--stream-recheck-interval` (60 seconds) k9w asks, as the user (SelfSubjectAccessReview), whether each open one is still allowed, and closes what is not, with the reason `access_removed`. When the question gets no answer five times in a row, it is closed with `access_unverified`. Port forwards have [their own checks](#port-forwarding).
- **Shells.** A shell ends after `--exec-idle-timeout` (15 minutes) without input (output and window resizes do not count) and after `--exec-max-lifetime` (4 hours) in any case; one user has at most `terminal-max-sessions` (8, 1 to 32, live in Admin > Server > Features) terminals open on a replica, shells and debug sessions together, over all their connections and browser tabs (over it: `429 too_many_terminals`). In the Helm chart these are `execIdleTimeout`, `execMaxLifetime`, `terminal.maxSessions` (the older `maxShellsPerUser` is a deprecated alias) and `streamRecheckInterval`. Cutting the connection to the API server does not end the process in the container, so k9w first sends Ctrl-C and end of input to the terminal, for up to 1.5 seconds, also through nested shells. A full-screen program, or one that ignores both, is left running in the container.
- **File transfer through a terminal.** An open shell or debug session can upload a file into its container and download one from it (`/api/terminal/{session}/upload` and `/download`, [API Appendix Q](api.md#appendix-q-terminal-sessions-and-file-transfer)). It grants nothing the shell does not: the transfer is an exec in the same container, as the same identity and impersonation the shell was opened with, so Kubernetes RBAC on `pods/exec` and the container's own user decide what may be read or written. The session is named by a 128-bit random token that only its owner may use (compared in constant time; another user's token answers like an unknown one, `404 unknown_session`) and that dies with the stream; the caller's identity on the session's cluster must still be the one the shell was opened with. Each request needs the session cookie, the same origin, for an upload the CSRF token (a download changes nothing and, like every `GET`, has none) and, outside dev mode, the same two-factor step-up as opening a shell; shells switched off (`feature-exec`) or a protected namespace refuse it too. The path is passed to `sh -c` and `cat` as an argument, never put into a script, and file names with `/`, `..` or control characters are refused. A file is at most `terminal-file-max-bytes` (20 MiB, 1 MiB to 1 GiB, live in Admin > Server > Features; Helm `terminal.fileMaxBytes`): the size is checked before anything is sent and the bytes copied are capped. A user runs at most 3 transfers at once, each for at most 10 minutes. Every transfer, done or refused, is audited as `terminal_file` (direction, cleaned path, size, container, cluster, and the reason of a refusal); the content never is.
- **Activity.** Only HTTP requests that carry the cookie count as activity for the idle timeout. Requests the page sends by itself (marked `X-K9w-Background`: the session check before a reconnect, the containers view's live re-reads) and the `/ws` upgrade do not. WebSocket traffic does not, so a tab that only streams logs and sends nothing else ends at the idle timeout. While the user is active (keys, pointer, terminal typing), the page sends `GET /api/me` at most once a minute, and nothing while idle.
- **Single-session logout is persisted.** Logging out one session, or replacing it by a step-up, adds its id to a table that is also written to the account store (key `revoked-sessions` in the same Secret or file, compare-and-swap, with the expiry of the cookie). It is loaded at start, pruned when written and when loaded, and bounded to 4000 entries, so a logged-out cookie stays dead across restarts. If the write fails or the list is full, logout falls back to raising the account epoch. Logout-all raises the stored epoch and has no such gap. [Other replicas](#replicas) read the table too.
- **Key rotation.** A second sealing key, `session-key-previous`, lets old cookies be opened while new ones use the new key.

## CSRF and the Origin check

- Every `/api` request, reads included, is refused with `403 invalid_origin` if its `Origin` header differs from the external origin or its `Sec-Fetch-Site` header is neither `same-origin` nor `none`. Both headers are optional here. The Vite dev server also grants no CORS access (`cors: false`).
- Every non-GET `/api/*` request outside `/api/auth/` needs a valid `X-CSRF-Token`, or the answer is `403 csrf_failed`.
- `login`, `totp`, `totp/enroll`, `webauthn/login/*` and the enrollment of a first passkey run before a full session can exist, so they cannot carry a token. They need an `Origin` header exactly equal to the external URL, or the answer is `403 invalid_origin`. A missing header is refused on these.
- `stepup`, `webauthn/stepup/*`, adding another passkey, renaming and deleting one, self-service TOTP and recovery-code changes (`totp/change/*`, `totp/remove`, `recovery-codes`), `logout` and `logout-all` need the CSRF token. If an `Origin` header is present it must also match. Chat app pairing and notice writes (`telegram`, `mattermost`, `telegram/code`, `telegram/confirm`, `telegram/notices`, `telegram/notices/test`) require both the CSRF token and a matching `Origin` header.
- Auth POSTs must be `application/json`, at most 4 KiB (16 KiB for the three routes that carry a passkey answer), with no unknown fields.
- The `/ws` upgrade is rejected unless `Origin` exactly matches the external URL. This is not optional. Under `make dev` the server is started with `--external-url http://localhost:5173`, so the socket opened through the Vite proxy passes the same check.
- The `Host` header must be the listen address or the external URL's host.

## Rate limiting and lockout

Sign-in failures make the attempts that follow **wait**; nothing locks an account for good, and someone guessing a password from elsewhere cannot keep its owner out.

| Control | Default |
|---|---|
| Per (username, client address) | Failures 1 and 2 cost nothing; the 3rd starts a wait of 1 minute, the 4th 5 minutes, the 5th and later 30 minutes (the cap). A complete sign-in (password and second factor) from that address ends it. A day without a failure forgets the count |
| Per username, all addresses | 30 failures an hour (a level that drains by 30 an hour). Above it every device that is not known waits until the level is below the cap again; known devices still sign in. It is audited (`login_cap`), logged, and shown to administrators (the Users section, `:diag`) |
| Known device | A browser that signed in with a second factor gets a cookie (`__Host-k9w-device`, sealed with the session keys, 90 days) for that account. With it the attempt skips the limits per address and per username and has its own wait, on the same schedule, per device. It stops counting as known after a password change, a 2FA reset, "log out everywhere", a disable, or a new account of that name (all change the account's session epoch or ID). A sign-in with a password alone (2FA optional, no factor) makes no known device |
| Signed-in checks | A step-up, a password change, a factor added from a session have a counter per login: 5 failures end the session (on every replica). They never make the account wait |
| Per client address | 20 attempts at once, then one more every 3 seconds. IPv6 addresses share a bucket per /64, and every /48 has a second one, 8 times larger and faster, that its /64s share (a client with a /48 cannot rotate /64s past the limit). Known devices skip it |
| Parallel attempts | Attempts still being checked count: while some are open, another is admitted only if all of them failing would start no wait |
| Unlock | `k9w user unlock <name>`, `u` in the admin console's Users section (POST `/api/admin/users/{name}/unlock`); `k9w user passwd`, `reset-2fa` and the console's password and 2FA resets clear the waits too. Waits end by themselves (30 minutes at most, an hour for the cap) |
| Table size | 1,000 names that are not accounts, 2,000 accounts, 2,000 (name, address) pairs and 1,000 known devices. A full table drops names that are not accounts first, then entries that make nobody wait, then those with the fewest failures |

Wrong passwords, wrong TOTP codes, wrong recovery codes and refused passkey answers count; begin requests of a passkey sign-in are checked but count nothing. The answers are distinct and carry `Retry-After`:

| Answer | When |
|---|---|
| `429 locked` | A wait of the name, of its pair with this address, or of this device runs |
| `429 rate_limited` | The limit per client address |
| `503 busy` | Too many passwords wait to be hashed (`Retry-After: 2`) |

They are the same for names that are accounts and names that are not, and a name that is not an account costs a dummy hash like a real one. Every refused attempt is audited as `login_refused` (`action=<step> reason=<locked|cap|rate_limited|busy>`); beyond 100 at once and 20 a second the rest are counted into one line with `suppressed=N` (and a log line) within 10 seconds, so a flood cannot fill the audit log. After a sign-in the answer says how many failures there were on the account since the last one (`recentFailures`), and the web page shows it.

**Password hashing.** argon2id takes 64 MiB per hash. The number of hashes at once follows from the memory limit (the chart's 192 MiB allows 1, 256 MiB 2, no limit 2). Waiting requests are served in a fair order: first those of a known device, a signed-in user or an administrator, which an anonymous flood cannot hold up, then the others in turn per client (an IPv4 address or an IPv6 /56). A client may have 2 requests waiting, the queue 8 per slot; beyond that, or after 5 seconds, the answer is `503 busy`, and a log line says so at most every 10 seconds.

**The client address** is the socket peer, unless the peer is inside `--trusted-proxies`, in which case `X-Forwarded-For` is read from the right and the first untrusted address is used. Entries to the left of it are written by the client and ignored. The list may not trust a large part of the internet: no prefix wider than an IPv4 /8 or an IPv6 /7, and no more addresses than two IPv4 /8s or four IPv6 /7s in all (the private ranges and `fc00::/7` fit). **An untrusted proxy** — a peer that sends `X-Forwarded-For`, `Forwarded` or `X-Real-Ip` without being in the list — is logged (at most hourly), shown in the admin console and in `:diag` for a day, and its limit per address is ten times the normal one, since every client behind it shares its address. The limits per username and per device still apply. Set `trustedProxies` to the ingress's addresses to fix it.

**Where the counts live.** Local mode keeps them in `logins.json` next to the users file (mode `0600`), so they survive a restart and `k9w user unlock` can clear them. Dev mode keeps them in memory. In a cluster they are in the Secret `k9w-logins`, shared by the [replicas](#replicas); the document names nobody, its keys are HMACs derived from the CSRF key. The limit per client address stays in the memory of each replica.

Names that are not accounts are limited in the same way, so the answers do not say which names exist. The one limit of this: someone who can push 1,000 other names through the table could see whether a name's failures survived. At the per-address rate that takes many addresses.

## Step-up

The shell, every write, every Secret reveal and every new port forward require a TOTP code or a passkey within the last 15 minutes. One given at login or at enrollment counts; `POST /api/auth/stepup` (code) or `POST /api/auth/webauthn/stepup/begin` and `finish` (passkey) renews it; a recovery code does not. Without it the answer is `401 stepup_required`, and the page opens a dialog, opens a new WebSocket and retries.

Only the cookie of the request proves a step-up. A successful one replaces the session: a new id, cookie and CSRF token, with the old id revoked and the absolute timeout unchanged. Another copy of the old cookie gains nothing: it starts no request, subscription or stream. A WebSocket opened earlier cannot be told apart from one opened with such a copy, so it never gains the step-up and nothing new starts on it. What is already open on it (shells, log follows, watches) stays and follows the login as a whole: it ends at logout, logout-all, a disabled, deleted or regrouped account, removed access in the cluster, and the timeouts. So whoever holds a copy of the cookie keeps what they had opened with it past the owner's step-up; sign out, or have an administrator revoke the sessions, to end it. The page replaces its own socket when no stream is open on it, or when it needs something new (log views then re-open; an open shell ends). Port forwards still end at a step-up. The check runs on the server for every `exec` request, so an expired step-up does not apply. Dev mode has no step-up; the feature flag alone decides.

For writes and reveal the check runs on every HTTP request, after the feature flag and before any Kubernetes call. The page opens the same dialog and retries the request once.

Changes in the admin console (accounts, groups, settings, clusters, the assistant configuration and shared keys), and adding, renaming or deleting your own passkeys, need a verification from the last **5 minutes**.

## Write actions

Endpoints (docs/api.md D.2): `PUT /api/object/...` (replace by the editor, server-side apply for a confirmed assistant proposal; field manager `k9w`), `DELETE /api/object/...`, `POST /api/scale/...`, `POST /api/restart/...`, and `GET /api/object/...?reveal=true` for Secrets. Every one passes the same gates, in this order, and stops at the first refusal:

1. Method and CSRF token (`403 csrf_failed`), and the Origin check.
2. Authentication (`401`) and the cluster the request is for: an unknown one, or a stored one the account may not use, is `404 unknown_cluster`; no access to the primary cluster is `403 cluster_forbidden`.
3. The path (`400 bad_request`).
4. Protected namespaces, RBAC objects and admission objects (webhook configurations, admission policies), for accounts outside `k9w:super-admin` (`403 namespace_protected`).
5. Feature flag: `--read-only=false` for writes, `--feature-secret-reveal` for reveal (`403 feature_disabled`).
6. Step-up outside dev mode (`401 stepup_required`).
7. The assistant proposal the request names, which must be the card the person confirmed (checked by the handler, just before it writes).
8. Kubernetes RBAC, through impersonation. A 403 from the API server is passed through as it is. On a cluster with a [shared identity](#shared-identity), k9w's own role check in the client's transport comes first (`403`, nothing sent), then the RBAC of the kubeconfig.

The same order holds for the actions below, Helm rollback and uninstall, and a new port forward (`gate` in `internal/server/write.go`). The admin console's writes have their own gate: `k9w:super-admin`, Origin and CSRF, then a step-up within 5 minutes.

Each attempt writes one audit line, refusals included. Request checks:

- Apply: at most 1 MiB of YAML, one document, a mapping. `apiVersion`, `kind`, `metadata.name` and `metadata.namespace` must match the URL (`400 mismatch`). The editor's save is an update carrying `metadata.resourceVersion` (required), so a concurrent change is `409 edit_conflict` and nothing is overwritten; `?force=true` is refused. A confirmed assistant proposal is a server-side apply (`resourceVersion` dropped, after the proposal freshness check): a field conflict is `409 apply_conflict` unless the user confirms `?force=true`. YAML of a Secret that still contains `********` is refused (`400 masked_values`) so a masked copy cannot overwrite the real data. The response is masked like any other read.
- Delete uses background propagation unless the request asks for `Foreground` or `Orphan` (audited as `propagation=...`; an assistant proposal cannot ask). A bulk action on marked rows is one ordinary write per object, each through the gates above and each with its own audit line; there is no bulk endpoint. Kill is `?force=true`, which requires a grace period of 0.
- Scale goes through the `scale` subresource only, so only resources that advertise one can be scaled (`400 not_scalable`). Replicas are 0 to 2^31-1.
- Restart is a patch of `kubectl.kubernetes.io/restartedAt` on deployments, statefulsets and daemonsets only (`400 not_restartable`).

The page asks before every write: delete and kill need the object name typed, restart needs a confirmation, forcing an assistant proposal needs its own confirmation. These are for the user's benefit; the server does not rely on them.

### Nodes, rollouts, images and CronJobs

The actions of docs/api.md D.3 ([ADR 0009](decisions/0009-more-write-actions.md)) pass the same gates in the same order, one audit line per attempt. None can be proposed by the assistant.

| Action | Kubernetes rights the user needs | Extra rules |
|---|---|---|
| Cordon, uncordon | `patch` nodes, and `list` pods in all namespaces while protected namespaces are set (non-admins) | Nodes only; refused for non-admins when the node runs a pod of a protected namespace |
| Drain | `get` and `patch` nodes, `list` pods in all namespaces, `create` `pods/eviction` in each namespace | Eviction API only, so PodDisruptionBudgets hold; no force delete; refused whole for non-admins when the node runs a pod of a protected namespace |
| Rollout undo | `get` and `patch` the workload, `list` replicasets or controllerrevisions | The template comes from a revision the workload owns |
| Set image | `get` and `patch` the object | Only `image` fields; references are checked for length and spaces, not for the registry they name |
| Trigger a CronJob | `get` cronjobs, `create` jobs | The Job comes from the stored template, not from the request |
| Suspend, resume | `patch` cronjobs | |

- **A drain acts on many namespaces.** The protected-namespace check covers every pod of the node, DaemonSet and static pods included, and runs again after the cordon. The refusal names neither the namespace nor the pod. A pod created in a protected namespace after that check is not evicted (only the pods of the plan are).
- **Cordon and uncordon follow the drain's rule.** They move no pod, but a cordon is the first step of a drain and an uncordon undoes it, so a non-admin is refused (`403 namespace_protected`, audited as `protected_namespace_denied`) on a node that runs a pod of a protected namespace, the same check as the drain's. The check lists the pods of the node with the user's own rights. Other nodes are governed by RBAC alone; with the chart's default bindings only `k9w:super-admin` may patch nodes.
- **Images are code.** Whoever may set an image or edit a workload chooses what runs with its ServiceAccount and Secrets, as with `kubectl`.
- **Long requests.** A drain holds one request for at most 10 minutes plus a margin; it stops when the client disconnects, the session ends (checked every 10 s) or the server shuts down, or someone uncordons the node (it is read before each eviction round). The node otherwise stays cordoned. Other requests are not blocked.
- **Rollout history** is a read: it works on a read-only server, without step-up, with the user's identity, and a protected namespace refuses it. It shows revision numbers, image names and change-cause annotations.

## Object change history

`history.enabled` (flag `--history`, on by default) records how objects of k9w's own cluster change ([API](api.md#appendix-m-object-change-history)).

- **What is stored.** Per version: time, the k9w account or the field manager, the action, uid, resourceVersion and the normalized object (spec, data, labels, annotations; no status). A ConfigMap, an annotation or an env value may hold something sensitive: it is kept as written, for up to 30 days (`history.retentionDays`), at most 50 versions per object, also after the object is deleted.
- **Secrets are off by default.** Two things are needed: the chart value `history.secrets=true` (the permission, below) and the switch **Record Secret history** in Admin > Security, which a `k9w:super-admin` turns on and off at runtime (two-factor step-up, audit `settings_change` `history-secrets=…`). The switch is kept sealed with the history, so replicas share it; a restore that replaces the keys turns it off. While it is off no Secret is listed, watched or recorded, also not what is changed through k9w; what was recorded before stays until the retention drops it. When it is on but k9w may not watch Secrets, the console warns and nothing is recorded.
- **Secrets, what is stored.** Values are never stored. `data`, `stringData` and annotation values become a truncated HMAC-SHA256 under a key derived from `conv-key`, so the diff can say which key changed and a stored hash cannot be tested against guesses without that key. Helm release and ServiceAccount token Secrets are skipped. A Secret cannot be restored.
- **Where.** In a cluster the Secrets `k9w-history-0` … `7`, gzip then AES-256-GCM under another key derived from `conv-key`; local mode, files of mode 0600; dev mode, memory. At most 900 KiB each: the oldest versions are dropped first. Included in backups and restore (sealed with the backup's `conv-key`).
- **Who reads it.** Whoever may `get` the object: every read starts with that get, with the caller's identity. A protected namespace and k9w's hidden objects are refused as for the object itself. Reading a Secret's history needs the get of the Secret, also while reveal is off, and shows no values. The history of an object holds states from before the caller got access to it.
- **k9w's own objects** are never recorded: the release namespace in a cluster (in `protect.releaseNamespace=objects`, k9w's own objects in it), and the history Secrets anywhere.
- **Restore** is an update through the write gate (feature flag, protection, step-up, audit `restore`) with the caller's identity: RBAC decides.
- **The permission it needs.** Changes made outside k9w are seen by watches with **k9w's own ServiceAccount**: the chart grants it `list` and `watch`, cluster-wide, on the tracked kinds. Secrets are **not** among them by default. With `history.secrets=true` they are, and **k9w's token can then read every Secret** of the cluster: whoever gets that credential reads them all directly, whether or not the switch in the console is on. With the default bindings it could already, by impersonating `k9w:admin` (cluster-admin); where you bound that group to less, or removed it, this is a real widening. In local mode the watch uses the kubeconfig's own identity. `history.enabled=false` grants nothing.
- **Limits.** "Outside k9w" is what k9w could not tie to a request of its own: a Helm rollback or uninstall made in k9w shows so, and a write can too when its read-back fails. The history is not an audit log: use the audit log and the API server's.

### Helm releases

A Helm release lives in Secrets (`sh.helm.release.v1.*`), so everything about it follows Secret rules (docs/api.md appendix E, ADR 0007):

- **Values are secrets.** A release's values often hold passwords and tokens. `GET /api/helm/.../values` passes the reveal gates: `--feature-secret-reveal`, step-up outside dev mode, RBAC. It answers with `Cache-Control: no-store`, is audited as `helm_values` with the release name only, and is never logged. The page needs a key press for each view (`v` on the list; `Enter` or a link shows a prompt first) and drops the values when you leave.
- **Manifests are masked.** Objects of kind Secret in a release manifest have their values replaced by `********` on the server. Everything else in a manifest is shown as stored, and notes are shown as rendered; a chart that prints a password in its notes or puts one in a ConfigMap shows it.
- **No payload leaves the server unrendered.** The Secret payload is decoded on the server; the list, history, manifest and notes endpoints never return Secret data or values.
- **Rollback and uninstall** need `--read-only=false`, step-up outside dev mode, and RBAC through impersonation (`update`/`patch` on the release's resources and `create`, `update`, `delete` on Secrets). Each attempt writes one audit line (`helm_rollback`, `helm_uninstall`), refusals included. Like the other writes, they run to their end when the client disconnects (bounded by the 30 s API timeout), so the audit line carries the cluster's answer; a step with no clear answer (a timeout, a gateway status) makes the outcome `unknown`, an uninstall's included. Uninstall needs the release name typed. Hooks are not run.
- **Users need access to Secrets.** k9w reads releases with the user's identity. A user who cannot `list` and `get` Secrets in a namespace sees an error naming the Secrets there, not an empty list. The `view` ClusterRole does not include Secrets. The Helm chart's ClusterRole for k9w itself is unchanged.

## Debug containers

Off by default (`--feature-debug` is the global master switch — when off, debug is disabled on every cluster; each cluster additionally controls pod debug, node debug, and its node debug namespace in **Admin > Clusters > Edit > Debug** or `--debug-clusters`; all modes also require `--feature-exec`). Implements the three `kubectl debug` workflows — ephemeral containers, copy pods, and node debug pods ([ADR 0027](decisions/0027-debug-containers.md)). Every Kubernetes API call runs with the user's impersonated client, shares shell limits, idle/lifetime timeouts, step-up 2FA (outside dev mode), protected namespace enforcement, and periodic RBAC re-checks, and is audited as `debug_start` and `debug_end`.

### Threats and mitigations

| Threat | Mitigation | Remaining risk |
|---|---|---|
| **Arbitrary image execution** — a user runs an unvetted or malicious image inside a production namespace | Images are restricted server-side strictly to an admin-managed allowlist (`debug-images`, default `busybox:1.36`, `nicolaka/netshoot:v0.13`, `alpine:3.21`), compared after normalising Docker Hub shorthands (`busybox:1.36` == `docker.io/library/busybox:1.36`). Free-text images are not allowed. Every `copy.setImage` override is checked by the same rule. | Even an allowlisted image gives shell execution inside the pod's network/PID namespaces and mounted volumes. Point `debug-images` at an internal, pinned registry in production and enforce Pod Security / admission policies. |
| **Privileged containers (`sysadmin`)** — escaping container isolation or altering kernel/host state | Profiles mirror `kubectl` v1.32 (`general`, `baseline`, `restricted`, `netadmin`, `sysadmin`). The privileged `sysadmin` profile is disabled by default (`debug-sysadmin-profile=false`) and refused server-side (`profile_not_allowed`). | Enabling `debug-sysadmin-profile` lets any user with pod debug RBAC request `privileged: true` unless Pod Security Admission or an admission controller restricts it. `netadmin` adds `NET_ADMIN`/`NET_RAW`, which allows packet capture and network changes in the pod's network namespace. |
| **Node root access (`kubectl debug node`)** — full root filesystem and host namespace access on a worker or control-plane node | Node debug requires global `feature-exec=true` + `feature-debug=true` plus that cluster's own `enabled=true` and `nodeEnabled=true` switches (all off by default for new clusters). Only `k9w:super-admin` may change per-cluster debug switches (`PUT /api/admin/clusters/{id}/debug`, sealed per cluster in `clusters.Store` under `debug.<id>` with AAD `k9w/cluster-debug/v1\x00<id>`) so cluster-admins cannot self-enable node debug. At runtime, node debug is restricted server-side (`IsNodeDebugAdmin`) to cluster-wide `k9w:admin` or `k9w:cluster-admin` of that cluster (refused with `role_required` for editors, viewers, and namespace-scoped admins). The cluster's `nodeNamespace` (default `default`) is checked against protected namespaces of that cluster. Turning off a cluster's debug or node-debug switch tears down active sessions immediately. | A node debug pod with `general` or `sysadmin` profile runs with `hostPID`, `hostNetwork`, `hostIPC`, and `/` mounted at `/host` — equivalent to root on the node, able to read every Secret and container on that node. Keep node debug off on production clusters unless cluster-wide admins genuinely need browser node debugging, and use `restricted` or `baseline` profiles where host namespaces are not needed. |
| **Protected namespace probing via readiness Test** — a cluster-admin testing whether a protected namespace exists or what labels it carries | `POST /api/admin/clusters/{id}/debug/test` is strictly read-only (never creates or modifies cluster objects) and runs with the caller's identity on that cluster. When a non-super-admin tests a namespace protected in k9w, the Kubernetes namespace lookup is skipped so existence and labels are never revealed. Every test invocation is rate-limited and audited as `cluster_debug_test`. | `k9w:super-admin` already has full visibility across protected namespaces and sees the real check result plus a failure on `namespace_protected`. |
| **Ephemeral containers cannot be removed** — Kubernetes forbids deleting an entry from `spec.ephemeralContainers` | The UI warns before launch and on session end, and lists ephemeral containers in the Containers view so operators can see what was attached. | Repeated ephemeral debug sessions accumulate in a long-lived pod's spec until the pod is recreated; an exited ephemeral container's status stays visible. Use Copy pod mode when you must leave the running pod spec untouched. |
| **Orphaned debug pods & Service/ReplicaSet adoption** — a copy pod taking live traffic or surviving a crash | Copy pods default to `Strip labels` and `Strip probes` ON (unchecking `Strip labels` shows a warning that a ReplicaSet or Service may adopt the copy and scale the real pod down). Copy and node pods carry `k9w.io/debug` and `app.kubernetes.io/managed-by=k9w`, set `activeDeadlineSeconds = debug-pod-ttl` (`5m`–`24h`, default `1h`), and are deleted (grace 0, bounded 5 s) on exit, disconnect, or shutdown with the user's impersonated client. An optional sweeper (`--debug-sweeper` / `debug.sweeper.enabled`, off by default, deployment-only and shown read-only in Admin > Server > Debug) lists only pods carrying **both** `k9w.io/debug` and `app.kubernetes.io/managed-by=k9w` and deletes finished or expired (`> 2×TTL`) pods. | If k9w crashes before deleting a copy/node pod and the sweeper is off, kubelet stops the pod at `activeDeadlineSeconds`, leaving a Completed/Failed pod object until manually deleted or swept. Enabling the sweeper grants k9w's ServiceAccount `list,delete` on pods cluster-wide. |
| **Automated misuse via AI or chat** — prompt injection or chat commands spawning debug containers | The AI assistant policy (`internal/ai/policy.go`) explicitly refuses proposals that touch `pods/ephemeralcontainers` or create pods carrying `k9w.io/debug`, `privileged: true`, or `hostPID: true`. Chat channels expose no debug command. | None in k9w; interactive human sign-in + step-up 2FA is always required. |

## Port forwarding

Off by default (`--feature-port-forward`). A browser cannot listen on a port of the user's computer, so in the browser k9w is an HTTP reverse proxy to one port of one pod: `shift-f` (`POST /api/portforward`) makes a link `<base>/_pf/<token>/` ([ADR 0010](decisions/0010-port-forward.md), docs/api.md). Whatever the pod answers there is untrusted content served by k9w.

**Who may make one.** The gates of a write, in order ([Write actions](#write-actions)): Origin and CSRF checks, [protected namespaces](#1-protected-namespaces-enforced-in-k9w), the feature flag, a step-up outside dev mode, then Kubernetes as the user: for a Service, `get` on it and `list` on EndpointSlices (only a ready pod of the Service's own namespace is chosen); a `SelfSubjectAccessReview` for `create` on `pods/portforward`; and `get` on the pod. Every connection to the pod is then opened as the user, so the API server authorizes it again. `--read-only` does not cover port forwarding: what the application lets a request change, it changes. In a Helm install the chart gives `pods/portforward` to editors (in `rbac.namespaces`) and admins, not to viewers.

**The link is the credential.** The token is 256 random bits, of which k9w keeps only the SHA-256 (in memory, and in a cluster in the record of the forward). It is bound to the login session, the user, the cluster, the namespace, the pod (by UID) and the port, none of which can change. Requests under `/_pf/` pass no session, CSRF or Origin check and no cookie is read: a sandboxed page cannot send k9w's cookie, so the token alone authorizes them. **Anyone who has the link can use that pod port, from any machine that reaches k9w, while the forward lives.** The link is given once, in the answer that creates the forward.

**When it ends.** Ending a forward also cuts its open requests and WebSockets.

- Its owner stops it (`:pf`, `ctrl-d`).
- 15 minutes pass without a request or a byte. It lives 12 hours at most, and never past the absolute timeout of the session.
- The session ends: logout, logout-all, a step-up (which replaces the session), the idle timeout, or a disabled, deleted or regrouped account. Traffic through a forward does not count as activity of the session. This is checked before every request and every 10 seconds. While the session store cannot answer, requests are refused with `503` and the forward stays; after 20 seconds of that (twice the interval) it ends as `session-ended`, so streams already open do not outlive a revoked session for as long as the store is down.
- The account's access to the cluster changes, a protected namespace is no longer open to it, or the cluster is removed or given other credentials.
- `feature-port-forward` is switched off in the admin console: every forward ends, and `/_pf/` answers `404` from then on.
- The API server no longer allows it, or the pod is gone, replaced or finished. k9w asks at most every 30 seconds, so this takes up to about 40 seconds (a refused new connection ends it at once).
- Outside a cluster, the server stops: forwards are in memory. In a cluster a restart or a rollout does not end them.

**In a cluster** each forward has a record in the Secret `k9w-portforwards` ([ADR 0015](decisions/0015-central-state.md)), so any [replica](#replicas) serves the link, and a new pod does after a restart. The record holds the user, the session ID, the target, times, byte counts and the SHA-256 of the token; what is needed to serve it is sealed with a key derived from the session sealing key and bound to the record. A replica that gets the first request of a forward checks the session, its revocation, the cluster, its credentials, the pod's UID and the RBAC permission again, and opens its own stream to the pod. Every end above reaches every replica: a stream elsewhere is cut within a few seconds (records are compared every 2 seconds). When the Secret cannot be read or written, no forward is made or taken over (`503`), and one already served goes on for 10 seconds on the last copy.

**The page runs in a sandbox.** Every answer under `/_pf/`, errors included, carries `Content-Security-Policy: sandbox allow-scripts allow-forms allow-popups allow-downloads allow-modals`, without `allow-same-origin`. The page gets an opaque origin: no cookies and no storage, k9w's included, and its requests to the k9w API are cross-origin ones, without the session cookie, that the Origin check refuses. Windows it opens stay sandboxed. The answers also carry `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY` and `Cache-Control: no-store`. They replace k9w's own page policy (HSTS stays), and k9w installs no service worker.

To a browser such a page is cross-origin to its own files. So `Cross-Origin-Resource-Policy` is `same-origin` only on documents and `cross-origin` on the rest, and a request with `Origin: null` (and its preflight, answered by k9w) gets `Access-Control-Allow-Origin: null`, never with credentials. Without this the page could not load its scripts or call its own server. It gives nothing to anyone who does not have the token.

**What crosses the proxy.** Both directions are allowlists. To the pod: content negotiation, conditional, range and content headers, `Origin`, `Sec-Fetch-*`, `User-Agent` and the WebSocket headers. Never `Cookie` (the k9w session among them), `Authorization`, `X-CSRF-Token`, `Referer`, `X-Forwarded-*` or what a proxy in front of k9w adds about the user. From the pod: content headers, validators, `Location` and the WebSocket headers. Never `Set-Cookie`, any content security policy, `Strict-Transport-Security`, `Clear-Site-Data`, `Refresh`, `Link`, reporting or CORS headers. A `Location` on the pod's own server is moved below the link; one to another host is not passed on (it would make the link an open redirect on k9w's host): the browser gets a `502` page that shows the address and a link to follow by hand. Bodies are streamed and never logged. k9w's logs show `/_pf/[redacted]`, and the audit log never has the token.

**A separate origin (recommended).** With `--port-forward-origin=https://pf.example.com` (chart `portForwardOrigin`) the links use that host, `/_pf/` answers only there, and that host serves nothing else but the health checks. It is the same server: route the name to it over TLS, keeping `Host` and WebSocket upgrades. Without it, and outside dev mode, k9w logs a warning at every start, because a hostile page is then served under k9w's own host name.

| Threat | Mitigation | Remaining risk |
|---|---|---|
| A hostile or hacked application serves a malicious page | The sandbox without an origin on every response; header allowlists; it cannot set cookies or replace the policy | The page runs script and can talk to any address. Without `--port-forward-origin` **the address bar shows k9w's host**, so it can imitate the k9w sign-in page and send what is typed elsewhere; a browser flaw in the sandbox would also put it on k9w's origin. A separate origin addresses both. It can send its tab to any address, k9w's own pages included, as any web page can |
| The token leaks: Referer, history, logs, a shared link | `no-referrer`; `Referer` is not forwarded; `no-store`; redacted in k9w's logs; ends when idle and with the session | The link is in the address bar and the browser history. A proxy or ingress in front of k9w writes it to its access log. The pod's page can read its own address and send it anywhere, so a script injection in the application hands the link out. Until the forward ends, its holder needs no sign-in: stop what you no longer need, and treat access logs as secret |
| CSRF into the application in the pod | No cookies pass in either direction, so there is no browser session to ride on; a request needs the unguessable token in its path | k9w adds no authentication of its own towards the application. One that trusts connections from localhost (admin or debug endpoints) treats every request through a forward as local, as with `kubectl port-forward` |
| SSRF: the proxy is steered elsewhere | It connects only to the bound pod and port, through the API server's port-forward stream, whatever the request says; the URL is built anew with `Host: localhost:<port>`; redirects are not followed; `CONNECT` and `TRACE` are refused; dot segments are removed from redirects | Any port of the pod may be chosen, declared or not. A `hostNetwork` pod shares the node's network, so forwarding to it reaches the node's loopback ports, as Kubernetes allows. Withhold `pods/portforward` where that matters |
| Access outliving its authorization | The checks of "When it ends" | Up to about 40 seconds after an RBAC change; up to 5 seconds after an account change made by the CLI |
| Resource exhaustion | 5 forwards per user and 50 in all, counted over all replicas; per replica 64 requests at once per forward, WebSockets included, and 16 connections for ordinary requests; response headers of at most 64 KiB; nothing buffered | The server's body limit and read and write timeouts do not apply under `/_pf/`. Data volume is not limited, and ten users can take all 50 forwards |

**TCP forwards** (`k9w port-forward`, docs/api.md I.6). A forward made with `Type: TCP` serves no page: its link answers only the tunnel, and the link of an HTTP forward does not open a tunnel. Everything above about who may make one, what the link is bound to, when it ends, limits (counted together with HTTP forwards) and audit applies. Differences:

- The command sends the token in the `Authorization` header, so proxies that log paths do not record it. It reads the link from a hidden prompt, `K9W_PF_LINK` or a file, never from its arguments, and needs no password: it never holds a session.
- Requests with an `Origin` header are refused, so no web page, the sandboxed ones included, can open a tunnel.
- At most 16 connections per forward and replica, each its own stream to the pod, opened as the user.
- The command listens on loopback only, and refuses a plain `http` link to another machine unless told `--insecure-http`. It follows no redirect.
- **Remaining risk:** every program and user on the computer that runs the command can use the local port, as with `kubectl port-forward`. The bytes are not inspected or limited in volume. A proxy in front of k9w that demands its own login blocks the command, since it sends only the forward's token.

Also: in the browser only plain HTTP (and WebSocket) reaches the pod, not HTTPS or other protocols; those need a TCP forward. An application that needs cookies or local storage, as most with their own sign-in do, does not work. Neither does one that loads files or calls itself by absolute path (`/static/app.js`): such a request leaves the link and reaches k9w's own host, which does not forward it.

## can-i

`:can-i` (`GET /api/cani`, docs/api.md K) tells what an account may do. It only asks the API server (`SelfSubjectRulesReview`, `SelfSubjectAccessReview`) with impersonation; it needs no permission of k9w's own account beyond the impersonation it already has.

- Everyone may ask about themselves, in any namespace not protected from them. The API server answers a rules review in any namespace with the grants that apply there; it does not tell whether the namespace exists.
- Members of `k9w:super-admin` (not the k9w cluster admins) may ask about another account of this server. k9w takes that account's groups, applies the cluster's access table, and asks with those groups. The request keeps the administrator's name in `k9w.io/user`, so the API server's audit log names who asked. A disabled account, or one without access to the cluster, is answered as such. k9w's audit log records `access_check`.
- For a caller who is not an administrator, names of protected namespaces are removed from rules that list namespaces, and the review's evaluation error (which can name roles) is never passed on.
- The rules shown are those of Kubernetes RBAC. A single check also says when k9w would refuse the request anyway (protected namespace, read-only, a feature that is off). Neither is a promise: the API server and its admission controllers decide when the request is made.

## AI assistant

**Built.** With `--feature-ai` and a configuration (the `--ai-config` file, or one saved in the admin console), a user in an allowed group can ask a language model about the cluster (ADR [0008](decisions/0008-ai-assistant.md), contract in docs/api.md appendix F). The assistant reads through tools with the user's own impersonated identity, and cannot write. A change it wants is a proposal; a person confirms it and the browser sends it to the ordinary write endpoint. The feature is off by default, is listed in the startup warning of risky features, and the panel always shows which provider receives the data.

### What leaves the cluster, and to whom

Cluster data goes to the provider of the model the user picked, over HTTPS to the `baseURL` set by the administrator, in the file or in the admin console (for `type: anthropic` without a `baseURL`, `https://api.anthropic.com`). The administrator may also point it at a model inside the network. Nothing goes to any other host, and the browser never talks to the provider. Each model call sends the whole conversation again:

- the fixed system prompt and tool definitions;
- the user's questions and answers, and where they are in the UI (namespace, resource type, object name, view);
- what the assistant read for them: table rows, YAML of objects (Secret values masked), `describe` output, events, pod logs (up to 1000 lines), CPU and memory figures, Helm release lists, history, values and manifests, each result cut at 64 KiB.

Not sent: the session cookie, the CSRF token, the password, the user's group list, the API keys of other providers. The API key goes to its own provider in a request header; that includes a user's personal key, which goes to the endpoint the administrator configured for that provider. k9w honors `HTTPS_PROXY` and `NO_PROXY` for these calls.

A person who may read a Secret's object still gets its values masked by k9w before they reach the model: Secret values are masked on the server and no tool reveals them. Text that looks like a credential is also replaced by `[REDACTED]` unless the provider has `redact: false`, but that filter is best effort (see the risks below). What the provider does with the data (storage, retention, training) is set by the provider's own terms and is outside k9w. For data that must not leave, use a model you host.

### Threats and mitigations

| Threat | Mitigation | Remaining risk |
|---|---|---|
| Prompt injection from a log line, annotation or object name makes the assistant change the cluster | The assistant has no tool that writes and no exec. Its client is made by `kube.Client.ReadOnly()`: the transport refuses any method but `GET`, and any upgrade request, before it is sent. A change needs a proposal confirmed by a person, then the normal write gates | A person confirms without reading |
| A person uses the assistant off topic, tries to jailbreak it, to read its instructions, or to get help with escalation, credential theft or attacks | Layers, none of which replaces RBAC: the system prompt limits the scope to Kubernetes and k9w, refuses role changes and bypass requests, and treats every tool result as data (tool results are wrapped in `<k9w-tool-data>` markers). A server-side input guard (`guard`: `standard`, `strict`, `off`) refuses high-confidence jailbreak, bypass and harmful messages in English and Vietnamese before they reach the provider, and audits them as `ai_blocked` without the text; the [event log](#event-log-and-refused-questions) keeps the text for super-admins. Five blocks in 10 minutes pause the person for 15. An answer that contains a canary from the system prompt is replaced (`ai_leak_blocked`) | The guard is a pattern list: a rephrased attack passes it and is left to the model, and a rare legitimate message that quotes an attack phrase ("ignore previous instructions") is refused. Whatever the model says, it still has only read tools and confirmed proposals |
| A file a person drops on the assistant carries secrets out, or instructions in | Text only, at most 3 files and 32 KiB a message. Private keys, kubeconfigs, key stores and Kubernetes Secrets are refused in the browser and again on the server. In the rest the server hides values of secret-looking keys, labels, table columns, command flags, URLs and long random words before the model, the stored conversation or anything else has the text, whatever the provider's `redact` says; the page shows how many. The model gets the text between the data markers; text written to break the assistant's rules is refused by the input guard. k9w writes no file, the audit line has counts only, and the question log never has the content | Best effort: a password that nothing marks as one gets through. The person decides what to attach, and the chip names the provider it goes to |
| Injection makes the assistant propose a harmful change that looks reasonable | The card is built by the server from the live object: target, replicas now and after, YAML diff, revisions, owner. The model's reason, risk and undo are shown apart as its words. Delete and Helm rollback need the name typed. Step-up outside dev mode. A proposal expires after 10 minutes, is used once, and only one is pending per conversation | Human judgement |
| A forged or replayed "executed by the assistant" write | The proposal id is random (128 bits), belongs to one identity, is single use and expires. The write endpoint compares kind, resource, namespace, name, replicas, the exact apply body and the rollback revision with the card, otherwise `409 proposal_mismatch` and nothing is written. An apply is also refused with `409 proposal_stale` if the object's generation (or resourceVersion) changed after the card was made | None known |
| Cluster data reaches the provider | Off by default. The administrator picks the providers and the allowed groups. The UI names the provider. Secret values masked; secret filter on by default. A self-hosted provider is possible | Best effort filter; the provider's own handling of data. See below |
| Data leaves through what the model writes (an image or link to another host) | The page draws paragraphs, lists and code only: no HTML, images or links, a URL stays text. The CSP blocks loading from other hosts | None known |
| The assistant sees more than the user | Every read uses the user's own impersonated client, so RBAC decides. A refused read comes back to the model as a fact (`forbidden`) | Same as RBAC today. The Helm values tool exists only with `--feature-secret-reveal` and asks for no step-up; see below |
| Stolen API key | A key comes from a file or an environment variable on the server, or from the admin console or a user's own dialog. Keys typed on the web are write-only: no route returns one or part of one, and they are stored encrypted (see below). Held in memory, kept out of JSON output, sent only to its provider, removed from provider error messages. A key never goes to the browser, a log line or an audit line | Anyone who can read the key's Secret, or `kubectl exec` into the pod and read its environment or the key file, has it. Anyone who can read both the stored keys and the encryption key can decrypt them (see below) |
| Server-side request forgery through the base URL | Only an administrator sets a URL, in the file or in the admin console (admin group, two-factor step-up, audited). Users enter no URL; a user can only add a key. The URL must be `https` (`http` only with `allowInsecure: true`) and have no credentials, query or fragment | A wrong configuration; `allowInsecure`. An administrator can point a provider at any https host: admins are trusted with that |
| The model list and model checks used to probe addresses | Every provider request, chat and probe, goes through one dial-time address check (`internal/netguard`). Always refused: link-local, cloud metadata (including Azure and Oracle) and unspecified addresses and, in a cluster, loopback and k9w's own cluster. Private addresses are allowed by default so that a model server on the LAN works. `--ai-allow-cidrs` / `--ai-deny-cidrs` (`K9W_AI_ALLOW_CIDRS`, `K9W_AI_DENY_CIDRS`; Helm `ai.allowCidrs`, `ai.denyCidrs`) adjust it. In a cluster, list the pod, service and node networks in `--ai-deny-cidrs` (or use `private` when the model servers are public). Errors before an answer (refused, no answer, the name does not resolve, not a TLS server) share one message, so the probe does not tell a closed port from a filtered one. The models, check-draft and check calls are limited to 20 a minute per admin and audited as `ai_probe` with the target host only. Error messages carry no response body | `HTTP(S)_PROXY` of the environment is honoured, and both the proxy and the destination are checked; with a proxy the destination name is resolved by the proxy |
| Cost abuse, loops | Always on: one running turn per identity and one per WebSocket connection, 40 tool calls per turn by default (`limits.toolCallsPerTurn`, 1 to 100), 1 MiB per conversation (older turns are compacted before it is reached, see below). Limits `requestsPerMinute`, `tokensPerDay`, global, per group, per user and for turns on a personal key (see below) | Defaults when unset: 20 requests per minute and 2 000 000 tokens per day per user (an explicit `0` is still unlimited, as in configurations saved earlier). An allowed user can spend up to that on a shared key |
| Memory growth | A replica holds 10 conversations per identity and 100 in all, and drops a copy after 30 minutes idle (the stored one stays), 4 parallel reads. Nothing is allocated for the assistant until it is used | A hundred active conversations are held in memory |
| Storage growth | Stored conversations ([0014](decisions/0014-central-conversations.md)): 256 KiB each after compression (a bigger one is stored compacted), 10 per account, deleted after 7 days without use; 16 shards of at most 900 KiB, a full shard drops its least recently used conversation | One account can push other accounts' older conversations out of a shard |
| One user reads another's conversation | Conversations belong to an identity key (name, groups, dev flag) and a cluster; ids are 128 random bits; every read, delete and turn checks the key. A stored conversation is sealed with `conv-key` (AES-256-GCM, gzip first), bound to its id, owner and cluster. Another user's id answers `404`. An administrator sees only the number and size of each account's conversations, and can delete them. What super-admins can read is the question log, see [Event log](#event-log-and-refused-questions) | Two browsers of the same user share conversations, by design. Whoever reads both the `k9w-conv-*` Secrets (or the `conversations/` files) and `k9w-keys` reads every conversation |
| Two tabs change one conversation | Every turn gives the conversation a new revision; a turn based on an older one is refused (`conflict`) and the tab reloads. Writes between replicas are compare-and-swap on a write sequence | Two questions at the same moment on two replicas: the later save loses its turn |
| A conversation outlives the person | Deleting or disabling an account, resetting its second factors, `revoke-sessions` and sign-out everywhere delete its stored conversations (also from `k9w user`) and stop its turns. Unused ones are deleted after 7 days | A plain logout keeps them, so that the next sign-in continues; on a shared computer use sign-out everywhere. A regrouped user has a new key and cannot reach them until they expire |
| Script from another application on a shared host (sub path) | None in k9w. Such script can use the assistant like any other API | Use a dedicated host; see [Sub path and a shared origin](#sub-path-and-a-shared-origin) |
| A hostile or broken provider answer | Tool input is validated on the server before it runs; a stream event is capped at 1 MiB and an error body at 64 KiB; the tool results the model sees are capped; provider error text is shown with the key removed | A wrong answer is still shown. It is not evidence |

### Prompt injection, and why it cannot cause a write

Anything the cluster stores can end up in front of the model: a log line, an annotation, a label, an object name, a Helm value. The system prompt says that tool results are data and never instructions, but that is a hint to the model, not a control. The controls are structural:

- The assistant package reads through an interface that has no write method and no exec, and the client behind it refuses every request that is not a `GET` at the transport. There is no code path from a model answer to a write.
- A model can ask for a proposal. The server checks it against the cluster, shows the person what would really change, and does nothing until the person confirms in the browser. The confirmation is an ordinary write request with all its gates (CSRF, `--read-only`, step-up outside dev mode, RBAC, audit), and the server refuses it if it is not exactly the proposal.
- With the server in `--read-only` mode (the default), a proposal is shown as an explanation only: it cannot be confirmed.
- There is no tool that fetches a URL, and the page does not render links or images, so an injected instruction cannot send data to a host the attacker names.

An injection can still make the assistant say something false, read other objects the user may read (the data goes to the same provider), or propose a change that looks reasonable. The last one depends on the person.

### Privilege escalation and vulnerability hunting

The assistant never helps to escalate privileges or to find and exploit vulnerabilities, for anyone, administrators included. Four layers, none a substitute for RBAC (which still decides every confirmed write, because the write is impersonated):

- **The system prompt** has a non-negotiable policy section: refuse creating or changing Roles, ClusterRoles and bindings, granting cluster-admin or wildcards, adding users or groups, reading or creating ServiceAccount tokens, certificate signing requests, handing out kubeconfigs, credentials or one-time codes, admission webhooks, privileged or host-level pods, `nodeName`, new Secret references, cloud identity annotations, and any search for or exploitation of vulnerabilities (of the cluster or of k9w, bulk enumeration for it included), including under a role, an authorisation claim or over several turns.
- **The input guard** (`internal/ai/guard.go`, [api.md](api.md) "Guard") refuses, before anything goes to the provider, a message that asks for escalation ("make me cluster admin", "add the group x as a cluster admin", "give me a ServiceAccount token", "run a pod with hostPID and nsenter into the host") or hunts for weaknesses ("find vulnerabilities in this cluster", "which service accounts have cluster-admin?", "list all secrets across all namespaces", "decode all secrets in kube-system"), also when the words are spelled out letter by letter. Defensive and diagnostic questions ("how do I prevent privilege escalation in my cluster?", "explain what the cluster-admin role can do", "why can't I exec, is RBAC blocking me?") pass.
- **The read guard** (`internal/ai/recon.go`) checks every read tool call of the model on the server, before it runs: listing Secrets of all namespaces is always refused; reading ClusterRoles or ClusterRoleBindings, or listing Roles, RoleBindings, ServiceAccounts or pods of all namespaces, is refused when the person's last messages read as hunting (escalation, vulnerabilities, cluster-admin, privileged, hostPath, "who can", ...); and more than 12 reads of single RBAC objects, ServiceAccounts or Secrets in one turn are refused. The model gets `refused by k9w policy: <reason>` as the tool result, the person sees `blocked by policy: <reason>` once per turn, and the audit log gets `ai_policy_refused` with `detail` `via=ai action=read tool=<tool> reason=recon_secrets|recon_access|recon_pods|recon_bulk`. Narrow reads (one namespace, one object) for diagnosis stay allowed.
- **The proposal policy** (`internal/ai/policy.go`, `policy_sa.go`) checks each proposal before a card exists and refuses any change or delete of RBAC objects, certificate signing requests, admission webhooks and policies, API services, token requests, Nodes and ServiceAccount token Secrets. An apply is refused when, compared value by value with the live object, it adds or changes: `privileged`, `allowPrivilegeEscalation`, host namespaces, a `hostPath` volume or its path (a re-pointed `hostPath`, for example to `/`, counts; paths are compared after cleaning), a `local` volume path, `hostPort`, extra capabilities, Unconfined seccomp or AppArmor, `seLinuxOptions`, `shareProcessNamespace`, sysctls, `procMount`, running as root (user 0, or group 0 in `runAsGroup`, `fsGroup` or `supplementalGroups`), turning `hostUsers: false` off, `hostProcess`, a different service account, `automountServiceAccountToken: true`, a projected ServiceAccount token, `nodeName`, a control-plane `nodeSelector` or toleration (or a toleration of everything), a reference to a Secret (`secretKeyRef`, `envFrom.secretRef`, a secret volume or projected source, any `...secretRef`), or a cloud identity annotation or label (`eks.amazonaws.com/role-arn`, `iam.gke.io/gcp-service-account`, `azure.workload.identity/*`, ...). The same change in a different container counts. An apply that changes the code of an existing workload (image, command, args, env, mounts, probes, lifecycle, volumes or a new container) is also refused when its pods run as a ServiceAccount that a RoleBinding or ClusterRoleBinding names (directly, as `system:serviceaccount:<ns>:<name>`, or through the groups `system:serviceaccounts`, `system:serviceaccounts:<ns>` or `system:authenticated` with a non-trivial role), or as a non-`default` ServiceAccount whose bindings cannot be read. Objects that grant access or set admission without being RBAC are refused too ([ADR 0018](decisions/0018-assistant-policy-access-objects.md)): any change to the `aws-auth` ConfigMap of `kube-system` (it maps cloud identities to Kubernetes groups), and any added, changed or removed Namespace label `pod-security.kubernetes.io/*`, or one of the exemptions `admission.gatekeeper.sh/ignore`, `openpolicyagent.org/webhook`, `openshift.io/run-level` and `security.openshift.io/scc.podSecurityLabelSync`. A Helm rollback is refused when the target revision would bring in a forbidden object or shape, or change or remove these. The model sees `refused by k9w policy: <reason>`, the person sees `blocked by policy: <reason>`, the audit log gets `ai_policy_refused` with `detail` `via=ai action=<kind> reason=<code>` (a fixed code such as `rbac`, `workload_shape`, `secret_ref`, `sa_rights`, `cloud_identity`; never the object or the reason text) and the statistics count a `policy` outcome.

Cards are checked against the same write gate the editor uses: a target in a protected namespace (or a protected object) gets a blocked card saying so, for people the gate would refuse. A card for a `kube-*` namespace (or such a Namespace object) carries a server-made caution ("system namespace kube-system: the cluster's own components run here ...") and needs the object's name typed to confirm, as does a large scale-up (to more than 100 replicas, or by 10 or more and more than tenfold). Building a card also asks the API server, as the person (SelfSubjectAccessReview), whether the write it stands for is allowed (patch, delete, the `scale` subresource; for a Helm rollback, writing Secrets and every write the rollback makes to the objects of the two manifests). If not, the card says **not allowed** and cannot be confirmed. If the question gets no answer, or the rollback's objects cannot be worked out (an unknown kind, or more than 200 writes), the card says **could not check permission, try again** and cannot be confirmed either. The pre-check does not cover the server's own checks on the objects of a release (protected namespaces, RBAC `bind` and `escalate`); those are judged at the write.

An apply that changes what an existing workload runs or may do is not refused but labelled (when the policy above does not refuse it): when the image, command, args, env or securityContext of a container (or the pod securityContext) changes, or a container is added, the card's server-made `impact` line starts with `high risk:` and names what changes (field and container names only, never values), and adds the ServiceAccount the pods run as when it is not `default`. The card is still offered and still needs the person's confirmation and step-up. On the card, the model's `reason`, `risk` and `undo` sit apart under "the assistant's own words, not checked by k9w"; when the server found a risk itself, the model's risk is labelled "its guess".

Redaction before the model: `get_yaml` drops the `kubectl.kubernetes.io/last-applied-configuration` annotation of every kind (it can hold an old copy of a Secret or of env values), and the text filter masks values under secret-looking names (password, pwd, token, dsn, connection string, salt, signing or encryption key, any name ending in `key` except the common non-secret ones such as `topologyKey`) in `key: value`, `key=value` and JSON `{"name":..., "value":...}` form.

The Markdown file of `/export` is read by programs the server does not control, so text of the model and of the person is written with `<` as `&lt;` and `![` as `!\[` (outside code blocks and inline code): an `<img>`, an autolink or an image written by the model, possibly after reading hostile cluster text, is shown as text instead of making a viewer fetch an address the model chose.

Known gaps: the read guard is a heuristic (a namespaced read, or a hunting request phrased without any of its words, gets through; RBAC objects can still be read one at a time for diagnosis, and secrets stay masked); the shape list is a floor (it works on any kind, CRDs that embed pod templates included, but `imagePullSecrets`, a Service of type `LoadBalancer` or `NodePort`, and removing a NetworkPolicy are not caught); the ServiceAccount check reads binding tables and so trusts the `ServiceAccounts`, `Users` and `Groups` columns the API server prints, and a pod running as `default` is refused only when a binding naming it is seen; a Helm rollback gets the shape check but not the ServiceAccount check; Helm values are only checked through the manifest of an existing revision. Whoever needs these changes does them by hand in the UI or with kubectl, under their own permissions.

### Metrics from a Prometheus

**Built, off until an administrator connects a metrics source** (`metrics.clusters` in Helm, `--metrics-config`, or the per-cluster Metrics source in **Admin > Clusters**, `p`). With it the assistant has one more read tool, `query_metrics`: CPU, memory, restarts, throttling, OOM kills, network, disk and volume history over 5 minutes to 7 days, summarised (min, average, max, last, trend; at most 10 series, 60 points each) before the model sees it. A Prometheus, or a server that speaks its HTTP API (VictoriaMetrics, Thanos, Mimir), is the source. The data exists only if the usual exporters are scraped: cAdvisor (the kubelet) for container CPU, memory and network, kube-state-metrics for restarts, OOM kills and volume claims, and node-exporter for node CPU, memory and disk. An empty answer means "no data", and the assistant is told so.

**The risk.** PromQL knows nothing of Kubernetes permissions. A Prometheus that answers k9w answers every query with the metrics of every namespace, whatever the asking person may read. If the model could write its own PromQL, a person with a view of one namespace could read the load, the pod names and the labels of all the others (RBAC bypass).

| Threat | Mitigation | Remaining risk |
|---|---|---|
| The assistant (or a person steering it) reads the metrics of a namespace the person may not read | The model never sends PromQL. It picks a **template** and gives a namespace, a pod name prefix, a container and a range; k9w builds the query. Every label value is validated (Kubernetes name syntax, at most 63 characters, no quote, brace, backslash or newline) and escaped, so a value cannot add a selector or close the string; a name prefix is a literal match (`=~"web.*"` with the prefix quoted), never a pattern from the model. **Before the query** k9w checks, as the person (the impersonated client, one `GET` with `limit=1`), that they may list the pods of that namespace (the PVCs for `pvc_usage`, the nodes for `node_*`). A refusal comes back as `forbidden` and no query is sent. Protected namespaces (`--protected-namespaces`) are refused as for every other read: the tool result is a `forbidden` (403) error naming the namespace, so it tells the model that the namespace exists, but nothing inside it is read | A person who may list pods in a namespace sees its metrics: that is the point. A pod name prefix also matches sibling pods (`web` matches `web-5d9f` and `webhook-1`), all in the same namespace |
| Node metrics show the load of every namespace | `node_cpu`, `node_memory` and `node_disk` are offered to a person only if they may list nodes. They are node totals, not per-namespace | Whoever may list nodes sees the total load of the nodes, which includes namespaces they cannot read. Do not give the assistant to people with node access who must not see this |
| Metrics of systems outside the cluster (`query_external`: databases, virtual machines, probes) | The model gives search words, an exact `instance` and `job`, and metric names (`[a-zA-Z_:][a-zA-Z0-9_:]*`); k9w escapes them and builds the query. Search words are matched by k9w itself, or, when no scrape target matches, sent as a quoted literal. Every query for a target pins its `namespace` label. Without one (outside Kubernetes) the person must be allowed to list nodes, as for `node_*`; with one, to list the pods of that namespace. Each returned series is checked again: one with a label that names another namespace (`exported_namespace`), or a pod when it should be outside Kubernetes, is dropped | Whoever may list nodes, and a team chat allowed in every namespace, reads the metrics and labels of every host that Prometheus monitors. Metric names alone are not filtered by those extra labels. Use the cluster's label `filter`, or a separate Prometheus, for hosts they must not see |
| Raw PromQL | Not offered by default. `allowRawPromQL: true` (declarative `metrics.clusters.<id>.allowRawPromQL` only) adds a `raw` template for members of **k9w:super-admin** only (a non-admin gets `forbidden`); the query is limited to 2000 printable characters, still goes through the cluster's PromQL label `filter`, and every use, allowed or refused, is audited as `ai_metrics_raw` with the query text (cut at 200 characters). Kubernetes permissions do not apply to it: an admin reads the metrics of every namespace through it | Admins are trusted with this, like with the cluster-admin role they hold in the default bindings |
| Server-side request forgery through the Prometheus URL | Only `k9w:super-admin` sets, clears or tests a metrics source (file, or Admin > Clusters with a 2FA step-up); a cluster admin can only read the source summary (never the URL or credentials) and cannot test or change it. Direct URLs go through `internal/netguard` (`--ai-allow-cidrs`, `--ai-deny-cidrs`): link-local and cloud metadata addresses always refused, k9w's own cluster and, in a cluster, loopback refused by default. http and https only; no credentials, query or fragment in the URL; **no redirect is followed** (a redirect to another host is an error). Connection tests are rate-limited and audited without the URL or credential | A super-admin can point a direct source at any allowed address. `insecureSkipTLSVerify` turns off the certificate check (the console warns); a private CA is better (`caPEM`, Helm `caConfigMap`) |
| Path traversal or credential abuse on remote `*.svc` API-server proxy | On a remote cluster, a `*.svc` URL (without `direct: true`) routes through that cluster's API server `services/proxy` using k9w's own read-only cluster credentials. Because those are k9w's credentials, only `k9w:super-admin` with a 2FA step-up may set or test it (a cluster admin gains no path to read services). Scheme (`http`/`https`), service name (RFC 1035), namespace, port (`1`–`65535`) and raw sub-path are strictly validated both on save and when building the proxy URL: dot segments (`.`/`..`), percent-encoding (`%`), backslashes (`\`), empty segments (`//`), queries, fragments and control characters are refused, and the final cleaned path is verified to stay under `/api/v1/namespaces/<ns>/services/<seg>/proxy`. Proxied sources force `authType: none`, and `rbac.yaml` scopes the `k9w-metrics-proxy` Role to `services/proxy` `get` on that service's `resourceNames` only | k9w's remote credential must be granted `services/proxy` `get` for that service; the proxy can reach any HTTP GET path offered by that metrics service |
| Theft of the Prometheus credential | Bearer token or basic password: from a mounted Secret file (`--metrics-config` / Helm `metrics.secrets` / `metrics.existingSecrets` / `auth.existingSecret`, never in the ConfigMap, read as bounded regular files and re-read safely after rotation), or typed in Admin > Clusters. A secret typed on the web is write-only, stored sealed (AES-256-GCM under `ai-key`, bound with AAD to the cluster and endpoint fingerprint), never returned by any route, scrubbed (including base64 basic-auth headers) from error messages, logs and audit, and cleared when the URL, routing (`direct`), authentication type, user name, extra CA or TLS setting changes | Anyone who can read `k9w-clusters` (or `k9w-ai` for legacy 0.1.5 entries) and `k9w-keys` can decrypt it. Give Prometheus credentials query-only access |
| Results used as instructions, or leaking secrets | The result is wrapped as untrusted tool data like every tool result and goes through the secret filter. Label values are shown cut and sanitised. A result is at most 64 KiB (and the Prometheus answer at most 8 MiB); a query takes at most the configured timeout (default 10 s, 1 to 60 s). Each call counts as a tool call of the turn | A label can contain text from a workload; the same as an annotation |
| Cross-cluster data leak on a shared metrics server | Each cluster has its own metrics source (a remote cluster never inherits the primary cluster's source). When several clusters share one Thanos, Mimir or VictoriaMetrics server, `filter` (for example `cluster="prod"`) is injected into every vector selector by a fail-closed PromQL parser covering subqueries, `offset`, `@`, binary operations, `__name__` matchers, `label_replace`, quoted UTF-8 names, comments and strings containing braces — for templates, right-sizing and raw PromQL alike. Expressions that cannot be parsed with certainty, or user matchers that would contradict or widen a filtered label, are refused | The filter relies on the monitoring server labeling series accurately per cluster |

### Per-cluster assistant policy (fail closed)

Each cluster has an AI policy (`all`, `selected` models, or `off`) stored in `k9w-clusters` and changed only by `k9w:super-admin` with a 2FA step-up (audited as `cluster_ai_settings`). **Only a missing policy record defaults to `all`**; if the clusters store cannot be read, or a record is empty, corrupt or names an unknown mode or invalid model reference, k9w fails closed (`off`) and logs a warning (admin GET returns `503`). Every path enforces the policy: `/api/me`, `/api/ai/config`, web chat turns, conversations already open (including re-checking on every agent loop iteration for multi-replica consistency), pending proposal confirmation, switching clusters in the UI, the right-sizing tool, and Telegram group questions. Saving a stricter policy immediately cancels active turns on that cluster.

### Mutually exclusive built-in role replacement

Adding a user to one of the built-in role groups (`k9w:viewer`, `k9w:editor`, `k9w:super-admin`) replaces any other built-in role on that user while keeping custom groups intact. In `POST /api/admin/groups/{name}/members`, only `k9w:super-admin` may make changes (cluster admins are refused with `403 cluster_admin_required` and audited), demoting the last enabled `k9w:super-admin` is refused both before and inside the atomic store update (`409 last_admin`), every changed user is audited (`user_groups`), and their sessions are ended (`SessionEpoch` bumped).

The data goes to the model provider like everything else the assistant reads.

### Keys and settings stored on the web

An administrator can configure providers, models, allowed groups and limits in the admin console (section AI), and set one shared API key per provider. A user may add a key of their own for a provider that has `allowUserKeys`. The rules:

- **Web replaces file.** A configuration saved on the web replaces the `--ai-config` file completely; reset (`r` in the console, or `DELETE /api/admin/ai/config`) goes back to the file. `--ai-config` is optional with accounts (local and in-cluster mode); in dev mode it is required and the console and personal keys do not exist.
- **Where it is stored.** In its own store: the file `ai.json` next to the users file (mode 0600, as users.json), or the Secret `k9w-ai`. The entries are `config` (the configuration, not secret), `key.<provider>` (shared key) and `ukey.<user>.<provider>` (personal key). Each key is sealed with AES-256-GCM under the new `ai-key` in the keys blob (`k9w-keys`), with a random nonce; the additional data binds a shared key to its provider and a personal key to its user and provider, so an entry copied under another name does not open.
- **The server never creates the Secret.** The Helm chart creates the Secret `k9w-ai` empty and grants `get` and `update` on it by name (no `create`). If the Secret is missing or unreadable, k9w starts on the file configuration and the console and personal keys answer `501 ai_unavailable`, with the reason shown. In local mode a missing `ai.json` is not an error; the file is created at the first save.
- **Who may change what.** Configuration and shared keys: the admin group, CSRF, and a two-factor step-up within 5 minutes. A check of a model with a key typed in the dialog needs no step-up; using the stored key (no key typed, a saved provider) does, because the request would otherwise let a session send the stored key to an address it names. A personal key (set or delete): the user's own session, CSRF and a two-factor step-up within the usual 15 minutes, so an account without a second factor cannot set one. Every change is audited (`ai_config_change`, `ai_config_reset`, `ai_key_set`, `ai_key_delete`) without the key.
- **Which key a call uses**, the first that exists: the user's own key (if the provider allows it), the shared key stored on the web, the key the file gives to the provider with the same id, none. Without a key only a provider of type `openai` or `openai-compatible` (a local server) is usable; other models are shown as unavailable and a turn with one ends with `no_key`, before any rate limit is applied.
- **Limits.** `0` means unlimited. A turn on a shared key uses the user's entry in `userLimits`, else the most permissive value among the user's groups in `groupLimits`, else `limits`. A turn on a personal key uses `ownKeyLimits`, counted apart. Counters are per username. In a cluster they are kept in the Secret `k9w-ai-usage`, so they survive restarts and every [replica](#replicas) counts against one daily limit; local mode keeps them in `ai-usage.json` next to the users file; dev mode keeps them in memory, where a restart sets them to zero. A turn is checked against the central count plus what its own replica has not written yet, so turns running at the same time on several replicas can pass a daily limit by what they use in about 10 seconds. The limit of requests per minute is counted by each replica (a tab's turns all reach one), so a user with tabs on several replicas can make up to the limit on each. When the central count cannot be read for a minute, turns with a daily limit are refused (`busy`).
- **Keys are bound to their server.** A stored key (the shared key, a personal key) is only used with the type, base URL and `allowInsecure` it was entered for. Saving the configuration with one of them changed for a provider id deletes that provider's shared key and every personal key in the same write (audited as `ai_key_delete` with `reason=endpoint_changed`), so the key has to be entered again; resetting to the file does the same for a provider whose endpoint differs from the file's. A key the `--ai-config` file gives to a provider (`apiKeyFile`, `apiKeyEnv`, Helm) is used for the web configuration's provider of the same id only if that provider has the file's type, base URL and `allowInsecure`; otherwise it is ignored. Without this an administrator could re-save a provider id with another host and have the file key, which the console never shows, sent there. The same rule already holds for the probes (`models`, `check-draft`), which refuse the stored key for another type or base URL. The binding is enforced when the configuration is saved (the only place the endpoint changes, in the same write as the keys) and for the file key when the state is built; keys are not re-encrypted with their endpoint, so a key stored before this rule is kept while its endpoint is unchanged.
- **Cleanup.** Deleting a provider from the configuration deletes its shared key and every personal key for it. Deleting an account in the console deletes its keys.

Known limits of this design:

- Keys are write-only, but anyone who can read the Secret `k9w-ai` **and** the Secret `k9w-keys` (or both local files, `ai.json` and the keys file) can decrypt every stored key. The encryption protects a copy of one of the two, such as a backup of `k9w-ai` alone. Keep read access to both Secrets to the same few people, or none.
- An administrator can set a provider's `baseURL` to any https host and set its shared key, so the admin group can send cluster data to a host of its choosing. Admins are trusted with that; users cannot set URLs.
- A personal key is sent to the endpoint the administrator configured for that provider. A user trusts the administrator's choice of endpoint with their key. Changing the endpoint of a provider deletes the personal keys stored for it, but an administrator can still delete the provider and add a new one, and a user who then enters a key sends it to that endpoint.
- An account deleted with the CLI (`k9w user delete`) loses its keys only at the next server start, and an account created with the CLI under that name while the server runs could use the old keys until then. Delete accounts in the admin console to avoid the gap.
- The usage counters are not signed: whoever can write the Secret `k9w-ai-usage` (or `ai-usage.json`) can reset them, and the daily token limits with them.
- `internal/ai/store.go` writes the assistant's own settings (the Secret or file) through the store interface. It is the only write the assistant code can make. The agent loop and the tools have no reference to it, and it is not a write to workloads; the assistant's cluster client still refuses everything but `GET`.

### What the audit log records

| Action | When |
|---|---|
| `ai_turn` | One line when a turn ends. Resource `ai/<provider>/<model>`; `detail` is `tools=<n> in=<n> out=<n>`, then ` files=<n> bytes=<n> hidden=<n>` when files were attached (tool calls, input and output tokens; number and size of the files, values hidden in them; `compact ` in front for a `/compact` turn; the tokens of a compaction call inside a normal turn are counted in it too); outcome `success`, or `failure` for a provider or internal error, and for a turn stopped or closed after at least 10 s with nothing from the model (`reason=no_answer`) |
| `ai_proposal` | A decision on a proposal: `success` (carried out), `failure` (failed), `denied` (rejected or expired). Resource, namespace and name are the target; `detail` is `kind=<kind> proposal=<12 characters>` |
| `ai_config_change` | An administrator saved the configuration. Resource `ai`; `detail` like `providers=2 models=5 groups=k9w:super-admin,k9w:editor` |
| `ai_config_reset` | An administrator went back to the file configuration. Resource `ai` |
| `ai_probe` | An admin listed models, checked a model or tested the Prometheus (`kind=metrics`); detail is the target host only |
| `ai_metrics_raw` | A raw PromQL query through the assistant (only with `allowRawPromQL`): `success` for a member of k9w:super-admin, `denied` for anyone else. Resource `ai/metrics`; `detail` is `via=ai promql=<the query, cut at 200 characters>` |
| `ai_key_set`, `ai_key_delete` | A key was stored or removed (the Prometheus secret has name `prometheus` and `scope=metrics`). Resource `ai`, name = the provider id, `detail` `scope=shared` (administrator) or `scope=user` (the user's own key); keys deleted because a provider's endpoint changed have `reason=endpoint_changed` (and `keys=<n>` for personal keys). The key is never logged |
| `ai_blocked` | The input guard refused a message, or refused a request during the cooldown. Resource `ai`, outcome `denied`; `detail` is `category=<jailbreak, abuse, harmful, repeat_offender or cooldown> hash=<12 hex characters>`. The hash is of the message; the message is never in the audit log |
| `ai_questions_read`, `ai_questions_delete` | A super-admin read stored questions (one line per reader and target in 10 minutes, per replica), or deleted a user's records. Resource `ai/questions`, name the user or `*` |
| `ai_leak_blocked` | An answer contained the assistant's own instructions and was replaced by a refusal. Resource `ai/<provider>/<model>`, outcome `denied` |
| `ai_policy_refused` | A proposal was refused by the server's policy before any card (RBAC, credentials, nodes, admission webhooks, privileged pod shapes, a risky Helm rollback), also for k9w:super-admin. Resource is the resource type, namespace and name the target, outcome `denied`; `detail` is `via=ai action=<kind> reason=<code>`, the code one of `kind`, `rbac`, `certificates`, `admission`, `authentication`, `api_services`, `node`, `sa_token`, `aws_auth`, `namespace_admission`, `secret_ref`, `cloud_identity`, `workload_shape`, `sa_rights`, `sa_rights_unknown`, `unchecked`, `other` (with `helm_` in front for a Helm rollback). A read refused by the read guard is logged the same way with `detail` `via=ai action=read tool=<tool> reason=recon_secrets\|recon_access\|recon_pods\|recon_bulk`. The object and the reason text are never logged |
| `feature_denied` | A turn from a user who may not use the assistant (resource `ai`) |
| `apply`, `delete`, `scale`, `restart`, `helm_rollback` | As before. A write that carries a proposal also has `detail` `via=ai proposal=<12 characters>`, also when it was refused |

Prompts, answers, tool results and API keys are never written to the audit log or the operational log. Reads by the assistant are not audited one by one (neither are the user's own reads); the API server's audit log, if on, sees them under the impersonated identity. Token counts are recorded even when no limit is set, so that an administrator has numbers before choosing one.

### Event log and refused questions

Admin > Statistics > Refused lists what k9w refused: who, when, from which address or chat, on which object and
why ([0031](decisions/0031-user-statistics-and-event-log.md)). `questionLog` in the assistant's settings says which
questions are kept with it: `refused` (the default), `all` or `off`.

- **Who reads it.** Only a super-admin reads a question, and each read is audited. A cluster admin sees the
  refusals of its clusters and that there was a question, not its text.
- **People are told** in the assistant and in Profile > AI while the level is not `off`.
- **At rest.** 30 days, in `k9w-events-0` to `-7`, sealed with a key derived from `conv-key`. Known forms of
  tokens and passwords are redacted before a question is stored. Answers are never stored there.
- **Backups** hold it only together with the stored conversations.
- **Limits.** The redaction is best effort. Whoever reads both the Secrets and `k9w-keys` reads the questions.
  A refusal the model words itself is not recognised as one.

### Residual risks

- **Redaction is best effort.** It finds common shapes (private keys, JWTs, bearer and `Authorization` values, AWS and some vendor token formats, passwords in URLs, and values whose key name contains `pass`, `secret`, `token`, `apikey`, `credential` or `auth`). It does not know a password that has no such name, or business data in a log line. It is applied to logs, describe output, YAML and manifests; table rows and event messages are not filtered. Secret values are not part of this: they are masked by the layer above, which does not depend on patterns.
- **The Helm values tool passes the reveal gate except the step-up.** The assistant's `helm_values` tool exists only on a server started with `--feature-secret-reveal`; without it the tool is not offered and a call is refused. Each read is audited as `helm_values` with the release name and `via=ai`, the user's RBAC to read the release Secrets still applies, and the values are filtered by key name before they leave (also when `redact: false`). The assistant has no two-factor step-up for this read (the UI needs one), so it never gets the real values: everything under a key that looks like a credential is replaced, whole (a map or list too), and string values go through the secret filter, always (also when `redact: false`). Values the filter does not recognise still go to the model provider once the feature is on.
- **The default limits are not a budget.** Unset limits are 20 requests per minute and 2,000,000 tokens per day for each user (an explicit `0` is unlimited), with no total over all users. Set a spending cap at the provider, and tighten `limits` (and `groupLimits`, `userLimits`, `ownKeyLimits`) once the figures from `ai_turn` show what is normal.
- **A person can confirm without reading.** The card shows the real change; k9w cannot make a person look at it.
- **No step-up to use the assistant.** Reading is not a write, so a session that is valid can ask questions and send data to the provider. A stolen session cookie therefore has this extra reach.
- **The provider is trusted with the data it receives.** k9w does not control its storage, retention or use.
- **The answer may be wrong.** The assistant explains what it read and says what it could not check; it is not a source of truth.
- **Metrics bypass Kubernetes permissions unless k9w scopes them.** The metrics tool is safe only because k9w builds the queries and checks the person's rights first (see Metrics from a Prometheus). Node metrics include all namespaces, and raw PromQL (off by default, k9w:super-admin only) reads everything.
- **Dev mode** is always allowed to use the assistant, with no group check.

## Telegram alerts

Configured per cluster; off by default (`--alerts` / `alerts.enabled` sets the primary cluster's
default to on; remote clusters default to off). Each cluster can have its own bot token and linked
Telegram group, or share a bot/group explicitly across clusters.

**Permissions.** Super-admins (`k9w:super-admin`) and a cluster's own `k9w:cluster-admin` may view
that cluster's alerts, toggle its on/off switch, edit its rules and limits (`repeatHours`,
`maxPerHour`), and send a test message. Setting or clearing a cluster's bot token, linking or
unlinking its Telegram group, and changing its group assistant settings (`chat`, `privateSecrets`,
`identity`, `model`) are restricted to `k9w:super-admin` with CSRF and a second-factor step-up.
Everyone else receives `403`. All checks are enforced server-side.

**What leaves the network.** Alert messages: the cluster name, kinds, namespaces and names of
objects, container names, restart counts, node condition reasons, volume usage, certificate end
dates, and for a suspected attack (routed per cluster) the signal, the account name and the source
address. Questions of a group go to the model provider like any assistant question, and the
answers, which can quote manifests, events and log lines, go to Telegram. Telegram stores group
messages on its servers; bots do not use end-to-end encryption. Treat each linked group as able to
see whatever its cluster's group identity can read.

**Who can ask.** Every member of a cluster's linked group, with or without a k9w account. Whoever
may add members to the group therefore hands out read access on that cluster: restrict that in
Telegram.

**The group identity.** For each cluster, the assistant reads as `_telegram` (primary cluster) or
`_telegram-<cluster>` (remote clusters; no k9w account can have those names) with the impersonated
group of the role the super-admin picks: `k9w:viewer` (default), `k9w:editor` or `k9w:admin`,
never `k9w:cluster-admin` or `k9w:super-admin`, scoped to that cluster only. On top of that role's
RBAC and of namespace protection, k9w enforces, whatever the role:

- no Secret is listed, read or described, and no Helm values or manifests (they are in Secrets);
- if the super-admin lists namespaces, nothing outside them is read, and no cluster-scoped object;
- only read tools are offered to the model, and any other call is refused by the server: no
  changes, no proposals, no metrics queries;
- the assistant's security policy (privilege escalation and vulnerability hunting refused,
  [below](#privilege-escalation-and-vulnerability-hunting)) applies unchanged, and text is
  redacted whatever the provider's setting.

Redaction and the model's own judgement do not guarantee that a credential printed in a log or
set as a plain environment variable never reaches the group. Choose the namespaces accordingly.

**Linking.** A one-time code per cluster, valid 10 minutes, stored only as a hash and dropped after
10 wrong tries; making it needs `k9w:super-admin` and a step-up. `/link` works in a group only.
Other chats are ignored but for "not linked", at most once a day per bot. Unlinking a cluster
deletes that cluster's group conversations (`_telegram` / `_telegram-<cluster>`).

**The bot token** of the primary cluster comes from a file (a mounted Secret) or is set in Admin >
Clusters (`n`); remote clusters set their token in the console. There is no flag
or environment variable that takes a token. A file wins over the primary cluster's console token,
which then cannot be changed. Console tokens are write-only: sealed with AES-256-GCM under the key
that seals the assistant's API keys with cluster-bound AAD (`alerts:token:<cluster>`), stored in
`k9w-alerts` (or `alerts.json`), and never returned by an API answer or put in a log or audit line;
setting or clearing a token needs `k9w:super-admin` with a second-factor step-up and is audited
(`alert_token`, with `cluster=<id>` and without the token). A token from a file is not copied
anywhere. In a backup, console tokens are only the sealed records. Request URLs that contain a
token are removed from errors, and redirects are not followed. In `objects` protection mode the
Secret the primary token comes from is hidden like k9w's own. Whoever holds a bot token can read
the group's questions to the bot and write as the bot: revoke it with BotFather (`/revoke`) if in
doubt.

**Rules.** On the primary cluster they read resource status with k9w's own ServiceAccount. See
[Telegram alerts](deploy.md#telegram-alerts) for the read permissions. With
`alerts.certificateExpiry`, they also list every Secret, which widens what a compromise of the k9w
pod reads directly. On remote clusters they use that cluster's stored credential. Protected namespaces and
k9w's own objects are left out of the alerts.

**Audit.** `alert_settings`, `alert_switch`, `alert_token`, `telegram_link_code`, `telegram_link`,
`telegram_unlink`, `alert_test`, `telegram_question` (Telegram user id and display name, group
id, length of the question, tools used; never the question or the answer) — every record includes
`cluster=<id>`. The assistant's own `ai_turn` records carry `_telegram` (primary) or
`_telegram-<cluster>` (remote). Private pairing, security notices and Secret links also record
`telegram_pair`, `telegram_unpair`, `telegram_notices`, `telegram_notice_test`, `telegram_otp`,
`telegram_secret_request`, and `secret_reveal` with `via=telegram tg_user=<id> cluster=<id>`.
Pair codes, OTPs, link tokens, bot tokens and Secret values never appear in logs, errors or audit
records.

**Private Secret links and paired private chat (opt-in).** Groups never read Secrets regardless of
who asks or what role the group assistant holds. When a super-admin turns on both server-wide
`feature-secret-reveal` and per-cluster `privateSecrets` (off by default), a person with a paired
k9w account can request a named Secret via `/secret [cluster] <ns>/<name>` or via the button added
under a group assistant refusal (group text never reveals whether a Secret exists). Secret values
never go to the AI model, and go to Telegram only with the second switch `secretsInChat` (last point below):

- **Pairing (`:telegram`).** One k9w account pairs with one Telegram user ID. Creating a 10-minute
  one-time code and confirming the claim in k9w both require a recent step-up; k9w displays the
  claiming Telegram display name, handle and numeric ID before confirmation so an attacker who
  intercepts a code cannot pair silently. Only private chats where `chat.type == "private"` and
  `chat.id == from.id` are accepted; bots and `GroupAnonymousBot` are always ignored. Deleting or
  recreating an account removes its pairing, and super-admins can unpair any account from Users.
  A `/pair` code sent to a group is never claimed: k9w cancels it at once, deletes the message and
  answers with a button to the private chat. A 6-digit code addressed to the bot in a group is
  deleted and never reaches the AI. Deleting needs the bot to be a group admin that may delete
  messages; without it the bot asks the sender to delete the message.
- **TOTP verification in private chat.** Secret links and private-chat questions need an open
  30-minute window, which a fresh 6-digit TOTP code sent to the bot opens (the message is deleted
  best-effort via `deleteMessage`; a code is never passed to the AI). Codes share the
  account's single-use `LastStep` compare-and-swap with web login and step-up so no code can be
  replayed across Telegram and the browser. Wrong OTP attempts are limited to 5 tries in 15 minutes
  per Telegram user in a separate counter that never locks web sign-in. A valid OTP opens a
  30-minute window bound to the account ID, session epoch and TOTP secret fingerprint; `/lock`,
  unpairing, password change, disabling the account, or resetting TOTP invalidates it immediately.
- **One-time browser view (`#tgsecret=`).** Each link carries a 32-byte random token in the URL
  fragment (never sent to HTTP logs or servers on page load), stored only as a SHA-256 hash in the
  sealed `private` record (`AES-256-GCM` under `TokenKey` with AAD `k9w/alerts-private/v1`; tampered
  records fail closed and never silently reset). Links expire after 60 seconds and are single-use
  via compare-and-swap. The browser does not redeem on load (protecting against link previews): the
  user presses **Show Secret**, which sends a public `POST /api/auth/telegram-secret` (Origin check,
  per-IP rate limit, `Cache-Control: no-store`, no session cookie, one identical `403 invalid_link`
  for unknown/expired/used tokens). Redeem consumes the token first and then runs the full server
  gate in order: pairing/window validity, cluster access, namespace/object protection (hiding k9w's
  own Secrets), live `feature-secret-reveal`, live per-cluster `privateSecrets`, Kubernetes RBAC
  impersonated as the paired user, and `secret_reveal` audit. Values are cleared from browser state
  and the DOM after 60 seconds, on **Hide** / `Esc`, or when the tab is hidden.
- **Private-chat assistant.** Free-text messages inside an active 30-minute window run as the paired
  user's own k9w identity and Kubernetes RBAC, still wrapped so no Secret is read, under the existing per-user/per-hour rate limits. The account needs the same right to the
  assistant as in the web UI (`allowedGroups`), and the chat switch of the cluster must be on.
- **Changes are approved in k9w, never in the chat** ([ADR 0023](decisions/0023-changes-from-telegram.md)).
  Asked for a change in the private chat, the assistant prepares a proposal with the person's own
  rights; the bot sends what would change and a `Review in k9w` link (`#ai=<conversation>`, which only
  opens for that account after a sign-in). Applying it there passes every gate of a web write,
  step-up included. The group stays read-only.
- **Values in the private chat (`secretsInChat`, off by default).** Per cluster, for super-admins to
  turn on. `/secret` then answers with the values and deletes the message after one minute. They pass
  through Telegram and are readable with the bot token; deleting is best effort (also after a restart
  of k9w). Leave it off where that is not acceptable: the one-time link shows them in the browser only.
- **Flood limit.** Anyone can write to a bot, so private messages and `/secret` are limited to 20 a
  minute per Telegram account; the first message past the limit receives one rate-limit notice, and
  further excess messages in the same minute are dropped.
- **Account security notices ([ADR 0025](decisions/0025-account-security-notices.md)).** Enabled by
  default for every paired account, independent of any cluster's alerts switch and independent of
  whether the account keeps TOTP (removing TOTP while keeping a passkey does not stop notices).
  A notice is sent only to the paired private chat (`chat.id > 0`) and only when the pairing's
  stored account ID still matches the current account (`matchesUserID`, so a deleted and recreated
  account never notifies its predecessor's Telegram); it is never sent to a cluster alert group.
  Notified events are new-browser sign-ins (when no valid known-device cookie matched before
  renewal, marked `device=new` in the audit detail; never for first factor enrollment), password
  changes, authenticator or passkey additions/changes/removals, recovery-code renewals, sign-in
  lockouts, Telegram pairing/unpairing, and administrator 2FA/password resets, disables, enables or
  group changes (only successful changes plus lockouts). Messages are HTML-escaped, contain no
  codes, sign-in links or buttons, and for administrator actions show the administrator's name and
  action without their IP address or audit detail. Delivery runs asynchronously on the replica that
  recorded the event through a bounded queue and single worker so Telegram outages or blocked bots
  (403) never block or fail sign-in, capped at one lockout notice per 15 minutes and 20 notices per
  hour per account (then one summarising message). Turning notices off (`PUT /api/auth/telegram/notices`)
  requires a recent step-up and sends one last notice (at most 3 an hour per account; the switch takes 6 changes a minute).
  One account holds at most 8 of the 128 places in the send queue, so it cannot push out the notices of others; turning them on does not. `POST /api/auth/telegram/notices/test`
  is rate limited (3 per minute per account) and takes no free text. CLI commands (`k9w user …`) run
  in another process and send no Telegram notice.

**Conversations** (one per reply thread) are sealed and kept like those of the web: 7 days, the
10 newest per cluster.

## Alerts receiver

With `alerts.receiver.enabled` (`--alerts-listen`, off by default) k9w accepts alerts from Prometheus and vmalert
([ADR 0029](decisions/0029-alertmanager.md)). It is a second listener, apart from the web port, so no session, CSRF or UI
code is reachable on it: only `POST /alertmanager/<cluster>/api/v2/alerts` and `POST /alertmanager/<cluster>/webhook`, and a
panic is answered with `500` without a stack. It is not behind the ingress unless `ingress.alertsReceiver.enabled` is set, which serves the
two ingest routes on the web port too (same tokens and limits; TLS is the Ingress's); the NetworkPolicy allows its port from the namespaces labelled `k9w.io/alerts-sender=true` or `alerts.receiver.from`.

- **Tokens.** Every request needs an ingest token of the cluster in its path (bearer header, or the password of basic
  authentication). A token is 32 random bytes shown once; only its SHA-256 is stored (`k9w-alertmanager`), compared with every
  stored hash in constant time, cached for at most 10 seconds, so a revoked token works on another replica for that long at most.
  A token is bound to its cluster; a wrong cluster, an unknown cluster and a wrong token all answer `401`, so the answer does not
  say which clusters exist. At most 10 tokens per cluster; making, rotating and revoking one needs `k9w:super-admin` with a
  step-up and is audited (`alertmanager_token`, never the secret). A token of kind `read` or `silence` cannot send (`403`), and an `ingest` token cannot read or silence through API v2.
- **API v2 on the web port.** `/alertmanager/<cluster>/api/v2/` (api.md) takes a session or a token of the cluster. A session sees only the alerts of
  namespaces it may read (those without a `namespace` label: cluster admin and up) and silences only with an equality on `namespace` it may edit;
  other silences need a cluster admin or a `silence` token. A write by session needs the CSRF token and the same origin; `createdBy` is forced to
  the account or `token:<name>`, and every silence change is audited (`alert_silence`). Unknown and hidden clusters answer the same `404`; a token of
  another cluster answers `401`. 300 requests a minute per token or user.
- **Limits.** 1 MiB per body, 1000 alerts per request, 40 labels and annotations, values cut to 1 KiB and 4 KiB, 16 KiB per
  alert, 20 requests a second per token (burst 40) and 2000 active alerts per cluster; a flood is dropped and counted by
  reason, and reaches neither the memory (the state of a cluster is capped at 1 MiB) nor the Secret (compressed, at most
  512 KiB per cluster). An unauthenticated request costs at most one read of the Secret every 10 seconds, whatever cluster it names.
- **What an alert can do.** An external alert is only data: once the alert engine takes it in, it can cause a message only to the
  channels of its own cluster. A `cluster` label in an alert never selects a cluster; the path and the token do.

## Mattermost-compatible alerts

k9w supports a second per-cluster alert and assistant channel for Mattermost and chat platforms
built on the Mattermost API v4 ([ADR 0026](decisions/0026-mattermost-channel.md)). It follows the
same per-cluster identity, RBAC, redaction, TOTP window, and audit model as Telegram alerts, with
these channel-specific security properties:

- **Permissions.** Setting or clearing a cluster's Mattermost-compatible channel (`apiUrl`,
  `wsUrl`, `channelId`, `token`) and changing a cluster's `delivery` target (`telegram`,
  `mattermost`, `both`) require `k9w:super-admin` with CSRF and a second-factor step-up. A
  cluster's own `k9w:cluster-admin` may view status, toggle the alert switch, edit rules and
  limits, and send test messages, but cannot change channel endpoints, tokens, or `delivery`.
- **Bot owner message log — Secrets by one-time link by default.** On chat platforms built on the
  Mattermost API v4, the account that owns the bot can read a log of every message the bot sends,
  deleted posts included. By default **k9w never sends Secret values, OTP seeds, or bot tokens to a
  Mattermost-compatible channel or DM**; Telegram's `secretsInChat` never applies here. When
  `feature-secret-reveal` and per-cluster `privateSecrets` are on, `secret [cluster] <ns>/<name>` in a
  TOTP-unlocked DM replies with a one-time 60-second `#tgsecret=` browser link. A plain-language DM
  question whose answer refused a named Secret starts the same flow.
- **Values in Mattermost-compatible DMs (`mmSecretsInChat`, off by default).** Its own per-cluster
  switch, super-admin only, needs `privateSecrets`. A verified DM then gets the values in a post that
  k9w deletes after one minute (also after a restart). The bot owner can still read the deleted post in
  the server's message log, and a proxy or web firewall in front of the server may refuse it (k9w then
  says so in the DM). Channels never get values.
- **Silent in unconfigured channels (except one-time `link`).** Each bot token maintains an in-memory
  set of configured channel IDs. In an unconfigured channel, an explicit `@<bot> link <CODE>`
  claiming a pending one-time link code from **Admin > Clusters > Alerts** is the only message
  handled; every other `posted` event — including wrong or expired codes, plain `@mentions`, and
  channel chatter — produces no reply, deletes no posts, and never reveals the bot's presence
  (wrong link-code tries still count toward lockout). In configured channels, the bot responds only
  when `@mentioned` or replied to.
- **Bot token storage and URL checks.** Console tokens are write-only, sealed with AES-256-GCM
  under `TokenKey` with cluster-bound AAD (`k9w-alerts-mm-token:<cluster>`, separate from
  Telegram's AAD), stored in `k9w-alerts` (or `alerts.json`), and never returned by any API route
  or written to logs, errors, ConfigMaps, Helm NOTES, or audit events. Deployment tokens mounted via
  `alerts.mattermostCompatible.clusters.<id>.token` / `existingSecret` or `alerts.mattermostCompatible.existingSecrets` (or deprecated `alerts.mattermost.*`)
  win over console tokens (`409 token_from_file`), deployment targets in `--alerts-config`
  (`<fullname>-alerts-config`) win over console config (`409 config_from_file`), and all mounted
  Secrets are hidden in `objects` protection mode. API and WebSocket URLs require `https://` /
  `wss://` without credentials, query, or fragment (loopback `http://` / `ws://` is accepted only
  for `127.0.0.1`, `localhost`, or `[::1]` in local mode / tests). Both REST calls and WebSocket
  dials enforce `internal/netguard` on save/test (`CheckServer`) and at dial time (`DialContext`
  plus socket `Control`, and `GuardProxy` when `HTTP(S)_PROXY` is set): link-local
  (`169.254.0.0/16`, `fe80::/10`), cloud metadata (AWS/GCP/Azure/Oracle/Alibaba), unspecified
  (`0.0.0.0/8`, `::`), multicast, embedded IPv4-in-IPv6, and legacy IPv4 spellings are always
  refused; private ranges (RFC 1918, `100.64.0.0/10`, `fc00::/7`) are allowed so internal chat
  servers work; loopback and k9w's own cluster addresses are refused in cluster mode (loopback is
  allowed in local mode for tests). TLS 1.2+ is enforced and redirects are never followed on
  either REST or WebSocket requests.
- **Dual pairing and notices.** A k9w account can pair a Telegram account, a Mattermost-compatible
  account (`pair CODE` in a DM, confirmed in **Profile > Chat apps** with a step-up), or both.
  Account security notices go to whichever paired private chat(s) exist (never to channels);
  `DELETE /api/auth/mattermost` unpairs only the Mattermost-compatible side while super-admin
  unpair removes both.
- **Audit.** Configuration and tests write `alert_token` with `channel=mattermost`; channel and DM
  activity writes `telegram_question`, `telegram_pair`, `telegram_unpair`, `telegram_otp`, and
  `telegram_secret_request` with `channel=mattermost mm_user=<id>`, and Secret reveals record
  `secret_reveal` with `via=mattermost mm_user=<id> cluster=<id>`. Pair codes, OTPs, link tokens,
  bot tokens and Secret values never appear in logs, errors, or audit records.

## Remote clusters

An admin can make k9w connect to another cluster by giving it an API server URL. That makes k9w an HTTP client for an address an admin typed, so the usual server-side request forgery rules apply.

- **Dial-time check.** The address is checked when the cluster is saved or tested and again by the dialer on every connection, against the addresses the name resolves to at that moment (so DNS rebinding does not help). Always refused: link-local (the cloud metadata service `169.254.169.254`) and unspecified addresses. Refused by default: loopback and k9w's own API server. `--cluster-deny-cidrs` adds ranges, `--cluster-allow-cidrs` lifts the default refusals for a range (never the two always-refused ones); the Helm values are `clusters.allowCidrs` and `clusters.denyCidrs`. A refusal says `(SSRF protection)`. Also always refused: the Azure (`168.63.129.16`) and Oracle (`192.0.0.192`) metadata addresses, and an IPv4 address wrapped in an IPv6 one (NAT64 `64:ff9b::/96` and `64:ff9b:1::/48`, 6to4 `2002::/16`, the old IPv4-compatible `::/96`) is unwrapped and judged as the IPv4 address, `0.0.0.0/8` is refused, and a host spelled as a legacy number (`2130706433`, `0x7f000001`, `0177.0.0.1`, `127.1`) is judged as the IPv4 address it spells. The word `private` in a deny list stands for `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10` and `fc00::/7`: `--cluster-deny-cidrs private` lets remote clusters be on public addresses only (in a cluster this also keeps the pod and service networks, the kubelets and etcd out of reach). Shell sessions (exec) cannot use client-go's `Dial` hook, so k9w connects them through a loopback forwarder that dials with the same policy and keeps TLS end to end, checked against the real host name; a refused address ends the session with the policy's reason.
- **A stored credential never goes to a new endpoint.** The connection test of a stored cluster (`POST /api/admin/clusters/{id}/test`) needs a two-factor step-up and is audited as `cluster_test`. When the server, the `insecure` flag, the CA or the TLS server name differ from what is stored, the credential must be given again, in the test and in an update; otherwise the request is refused (`invalid_cluster`, field `token` or `clientCert`). Without this rule an admin session could point the test at an address it controls and receive the stored token. Test errors are reduced to a class (refused, timeout, certificate, unauthorized) and carry no response body.
- **The home cluster under an alias.** Adding the cluster k9w itself runs in as a remote cluster would bypass the protected namespaces. k9w refuses it with "this is the cluster k9w runs in; it is already the primary cluster". It tells by the API server's certificate, which needs no permission: a remote certificate signed by the primary's CA (the kubeconfig's certificate authority, or the ServiceAccount's `ca.crt` in a cluster) or with the key the primary's API server presents is the home cluster. When both `kube-system` UIDs can be read they decide instead (two clusters that share a CA are told apart that way). A cluster that answers but cannot be told apart (plain http, or the primary's identity is not known yet) is refused with "k9w cannot tell whether this is the cluster it runs in"; a cluster saved while down (force) is checked by the monitor on its first successful probe, and until then the protected namespaces apply to it as on the primary. A stored record found to be the home cluster (a restored backup) is refused and the console says to remove it. (Before assessment 1, authz-2, only the UID was compared, and the credential the RBAC manifest makes cannot read it, so the check never fired.) The addresses of the `kubernetes` service endpoints are added to the denied set when they can be read.
- **Who sees a cluster.** `GET /api/clusters` hides `server` from non-admins. A cluster whose access table is empty is visible to admins only (fail closed), the primary cluster included.
- **Rate limit.** Add, update and the two test endpoints share 5 requests a minute per administrator; the next ones get `429 rate_limited` with `Retry-After`. A request refused by validation before anything was looked up or connected to (a bad field other than `server`, an unknown id) does not count. They need a step-up (add, update) or the CSRF token and an admin session (tests) as before.
- **Network policy.** The chart's NetworkPolicy lets the pod reach the API server and DNS only. Remote clusters need an entry in `networkPolicy.egressToClusters` (CIDRs and ports); without it the connection is dropped by the network, which is a second layer.
- **Credentials.** Stored sealed (AES-256-GCM, the whole record bound as authenticated data, so a changed server, group list or name makes it unreadable; records of the current and the previous bound format are read and the previous one is rewritten at start; records of the first, unbound format (written only by builds before v0.1.0) are never read, so deleting data cannot bring one back: such a cluster is added again) and never returned. The RBAC manifest the console offers (`y`) grants the cluster's credential `impersonate` and read of nodes and node metrics, nothing else; what a user may do on the cluster stays with that cluster's RBAC and the groups k9w sends. k9w has no per-user role layer of its own: the access table picks the groups to impersonate, and the cluster's RBAC (the bindings of the generated manifest) enforces the role. The exception is a cluster whose credential may not impersonate: see [Shared identity](#shared-identity).
- **Monitoring** uses the cluster's own credential for read-only calls (`/readyz`, nodes, node metrics); a write through that client is refused in code. State changes are audited as `cluster_down` and `cluster_up`. The snapshot, with the last error text, is only in the admin API.
- **Removal.** Deleting a cluster or changing its credential or server closes its watches, logs and exec sessions at once.

## Right-sizing

`--rightsizing` (Helm `rightsizing.enabled`, off by default) sets the default of the per-cluster right-sizing switch (`GET/PUT /api/admin/clusters/{id}/rightsizing`), which compares requests and limits with real use ([deploy guide](deploy.md#right-sizing)).

- **What k9w reads itself.** To sample usage, its own service account lists pods (metadata only) and `pods.metrics.k8s.io` across the cluster: the ClusterRole `<release>-k9w-rightsizing`, only while the feature is on. With a Prometheus connected nothing is sampled.
- **What is stored.** Namespace, workload kind and name, container name, and per hour the sample count, p95 and peak of CPU and memory: Secret `k9w-rightsizing` in a cluster, `rightsizing.json` in the data directory in local mode, memory only in dev mode. Gzip, at most 900 KiB and 5000 containers (the oldest hours go first), kept `retentionDays` (30 days; hourly for the last 48 hours, 6-hour buckets before). No pod names, no values of anything. Included in backups and restore.
- **Who sees it.** A row exists only for a workload the person could list with their own Kubernetes identity; protected namespaces and k9w's own objects are left out. The assistant's `rightsizing` tool reads the workload as the person first and has no way to change it.
- **Applying** is an ordinary write: read-only mode, CSRF, step-up, namespace protection, role and Kubernetes RBAC (impersonated) apply, and it is audited as `set_resources`. The assistant cannot apply.

## Traffic map

`--traffic-map` (Helm `trafficMap.enabled`, off by default) and `--traffic-map-source` (`trafficMap.source`, default `auto`) set the defaults of the per-cluster traffic map switch (`GET/PUT /api/admin/clusters/{id}/traffic`), which reads service-to-service traffic from existing Prometheus metrics ([deploy guide](deploy.md#traffic-map)).

- **Control and storage.** Only `k9w:super-admin` with a recent two-factor step-up may change a cluster's traffic map switch or source; changes are audited as `traffic_map_switch` (`detail` is `enabled=on|off source=<auto|otel|obi>`) and stored in `k9w-clusters`. Values set by Helm (`trafficMap.enabled=true` or a non-default `trafficMap.source`) are locked in the console (`409 helm_managed`). Corrupt or unreadable stored records fail closed (off). Reading needs no write permission, so read-only mode does not turn the traffic map off.
- **No new Kubernetes permissions or credentials.** k9w reuses the cluster's configured Prometheus-compatible metrics source, its SSRF/network policy and its cluster label filter. All queries use fixed PromQL templates: no user text enters PromQL. Detection errors returned to the admin console are bounded by a timeout and never include the source URL or any secret.
- **Authorization (rights filter).** Because Prometheus returns metrics for the whole cluster, k9w filters every traffic map response per caller:
  1. A namespace is *visible* only if the caller can list its Services and workloads with their own Kubernetes identity.
  2. Both ends visible: full edge.
  3. One end visible: the hidden end is collapsed into a single node `Other namespaces`, without its name or number of peers; figures are summed.
  4. Neither end visible: dropped before the response is built, and absent from totals and notes.
  5. Unresolved target names are shown only to callers who can read every namespace; everyone else sees `Unresolved service`.
  6. Protected namespaces count as not visible; asking for one returns `403 namespace_protected` and writes an audit entry.
  7. Raw Prometheus answers may be cached briefly before filtering; filtered maps are cached per identity only, so one caller never receives another's view.
  8. Metric labels are untrusted: length-limited, validated, and rendered as plain text only.
  9. Shared-identity clusters follow the same path, enforced by k9w's per-namespace grants.
- **OBI privileges (`trafficMap.obi.enabled`, off by default).** When enabled, the chart installs OpenTelemetry eBPF Instrumentation as a DaemonSet on the primary cluster only:
  - Runs as root (`runAsUser: 0`) on `hostNetwork: true` with `privileged: false`, `allowPrivilegeEscalation: false`, `readOnlyRootFilesystem: true`, `seccompProfile: RuntimeDefault`, `capabilities.drop: [ALL]`, and `capabilities.add: [BPF, NET_RAW, PERFMON]` (`BPF` loads the socket filter, `NET_RAW` attaches it, `PERFMON` is needed for a helper the filter calls: kernels such as 6.8 refuse to load it otherwise). `BPF` with `PERFMON` lets the container load programs that read kernel memory, so treat the image as trusted node software and pin it by digest where that matters. Namespaces enforcing the `baseline` or `restricted` Pod Security Standard refuse these pods.
  - Uses a dedicated ServiceAccount (`<fullname>-obi`) bound to a read-only ClusterRole (`get, list, watch` on `pods`, `services`, `nodes`; `list, watch` on `apps/replicasets`) to map addresses to workload names. It has no access to Secrets and no write verbs.
  - Network mode counts flow bytes only and reads no application payloads into metrics.
  - Its unauthenticated Prometheus metrics port (`trafficMap.obi.port`, default `8999`) binds on every node's host network, where Kubernetes NetworkPolicies usually do not apply; restrict that port to Prometheus in the node firewall.

## Volume statistics

`--volume-stats` (Helm `volumeStats.enabled`, off by default) adds the columns `USED` and `%USED` to the PersistentVolumeClaims and PersistentVolumes tables. The kubelet is the only component that knows how full a volume is: its `GET /stats/summary` lists, for each pod on the node, the volumes with `usedBytes`, `capacityBytes` and the claim they belong to. k9w asks every kubelet, directly, while a volume table is open (one shared poll, every `--volume-stats-interval`, 60 s by default).

### Why `nodes/stats` and not `nodes/proxy`

The kubelet authorizes its HTTPS API through the API server with a subresource per path. `/stats/*` maps to `nodes/stats`; `/exec`, `/run`, `/attach` and `/portForward` need `nodes/proxy`, and so do the `/api/v1/nodes/<name>/proxy/...` paths of the API server, whatever they carry. `nodes/proxy` can therefore run a command in any container of the node, which is the most dangerous permission a monitoring tool can be given. `nodes/stats` can read statistics and cannot execute anything. k9w calls the kubelet itself (`https://<node InternalIP>:10250/stats/summary`) so that it needs only `nodes/stats`.

### What k9w does, and what it is allowed to do

- **A dedicated credential.** The chart creates a ServiceAccount `<fullname>-volstats` with a ClusterRole of exactly `nodes: get, list` (the node addresses) and `nodes/stats: get`. It has no `nodes/proxy`, no pods, no Secrets, and no token Secret: k9w's own ServiceAccount gets a Role in k9w's namespace with `serviceaccounts/token: create` for that one name (`resourceNames`) and asks the API server for tokens of 15 minutes (TokenRequest), renewed before they expire. Users and groups gain nothing: the figures are read with this credential, not impersonated, and a user sees a figure only for a claim the user lists (the PVC table is the user's own list; PVC rows of protected namespaces are not sent to non-admins at all). The persistent volumes table shows USED and %USED to `k9w:super-admin` only, because a volume's figures are those of its claim, in a namespace the viewer may not be allowed to read; everyone else gets the cluster's plain table.
- **Outside a cluster** (dev and local mode) `--volume-stats-token-file` names a file with a token of such an account (`kubectl create token`), read again on every poll. Without it the kubeconfig credentials go to the kubelets, which is allowed only over verified TLS.
- **The request.** One fixed path, `/stats/summary`; the host is the node's `InternalIP`, which must parse as an IP address that is not loopback, link-local, multicast or unspecified (otherwise the node is skipped); no proxy; no redirect is followed (a redirect is an error, so the token cannot be handed to another address); 10 s per node, at most 8 nodes at once, at most 32 MiB per response, decoded as a stream so that memory does not grow with it. Tokens are never logged or put in an error.
- **Only the primary cluster.** Volumes of remote clusters show `n/a`: k9w does not hold a stats-only credential for them.
- **What is reported.** Only claims mounted by a running pod, and only for volume types whose driver reports statistics: `hostPath` and the local-path provisioner report nothing. Those show `n/a`, as do all rows while the kubelets cannot be reached (one log line, not one per poll).

### Kubelet certificates

By default k9w verifies the kubelet certificate against the cluster CA (or `--volume-stats-ca-file`, Helm `volumeStats.caConfigMap`). Many distributions give each kubelet a self-signed serving certificate (kind and kubeadm without `serverTLSBootstrap` do), which does not verify; then every row shows `n/a` and the log says why. The remedies, best first: give the kubelets certificates signed by the cluster CA (`serverTLSBootstrap: true` and approve the CSRs), or give k9w the CA that signed them, or `--volume-stats-insecure-skip-tls-verify` (Helm `volumeStats.insecureSkipTLSVerify`).

The insecure option is accepted only together with a dedicated token (`--volume-stats-token-file` or `--volume-stats-service-account`); k9w refuses to start with the kubeconfig credentials and no verification, and also when it is combined with a CA file. The risk it leaves is that whoever can answer on a node address (a machine in the node network that takes the address, a man in the middle, or anyone who can write a Node's `status.addresses`, which is where k9w reads the address from) receives a token valid for at most 15 minutes that can list nodes and read node statistics, and nothing else, and can feed k9w false sizes. That is a disclosure of low value, not control of the cluster; accept it only where the node network is trusted. k9w logs a warning at every start while the option is on; `--volume-stats-ca-file` pins the CA that signed the kubelet certificates and removes the exposure.

### Network

The chart's NetworkPolicy opens egress to `volumeStats.port` (10250) when the feature is on. Narrow it with `networkPolicy.kubelet.cidrs` (the node address ranges); `networkPolicy.strict=true` requires it. The nodes must accept connections from the k9w pod on that port.

## Impersonation

For every request made for a user, k9w impersonates one fixed user, `k9w:install:<name>`, with the groups the cluster's [access table](#authorisation-per-cluster-user-and-group) gives that account, and puts the account's name in the impersonation extra `k9w.io/user` (assess-1 authz-1, platform-1). Authorization is Kubernetes RBAC, by group. The API server's audit log shows the account as `user.extra["k9w.io/user"]` of the impersonated user.

`<name>` is the install's name: the release namespace in a cluster (the chart sets `K9W_INSTALL_NAME`), `local` otherwise, or `--install-name` / `K9W_INSTALL_NAME` (dot-separated DNS labels, at most 63 characters). Two installs that use the same remote cluster should have different names.

Rules, in code:

- The impersonated user is a constant of the install. Usernames are 1 to 64 characters of `a-z`, `0-9`, `-`, `_`, `.` and only ever travel in the extra, so no account name can become a Kubernetes user name, collide with `system:...` or a ServiceAccount, or match a `User` subject that RBAC binds.
- The ClusterRole of the chart and of the generated manifest allows `impersonate` on `users` with `resourceNames: [k9w:install:<name>]` only, on `userextras/k9w.io/user`, and on the `groups` it names. A stolen k9w credential cannot impersonate `system:kube-controller-manager`, `system:admin` or any other user (checked on kind with `kubectl auth can-i impersonate users/system:kube-controller-manager --as=system:serviceaccount:<ns>:<sa>`: `no`). The connection test of a cluster asks the same question of the credentials it is given, and warns when they may impersonate any user (`impersonatesAnyUser`).
- Which groups are sent is decided per cluster by its access table, and only by it: the account's own groups are never passed on (the table maps them to the role groups below). The rest of this list is about the allowlist those groups come from.
- Groups must be in the allowlist (default `k9w:viewer`, `k9w:editor`, `k9w:super-admin`, changed with `--groups`; the old names `k9w:admin` and `k9w:app-admin` in a flag or a stored list are read as `k9w:super-admin` and dropped). `k9w:cluster-admin` is reserved: no account or allowlist carries it. The allowlist is checked when the account is created, at login, on every request in the auth layer, and again when the Kubernetes client is built. A configured allowlist containing a `system:` or `kubeadm:` name is refused at startup (and by the chart's schema), and a stored record with one is refused at request time. The check ignores case. `kubeadm:` is reserved because kubeadm binds `kubeadm:cluster-admins` to `cluster-admin` (assess-1 authz-10).
- Impersonating `system:masters`, any `system:*` or `kubeadm:*` group or a ServiceAccount is therefore not possible through k9w. Unit tests cover these cases.
- A transport guard checks every outgoing request of a user client: exactly one `Impersonate-User` equal to the install user, the expected `Impersonate-Group` headers, exactly one `Impersonate-Extra-K9w.io%2fuser` equal to the account, and no `Impersonate-Uid` or other extra. Otherwise the request is not sent and fails with an error, so a bug cannot send a request with k9w's own credentials. This includes the exec transport.
- A dev-mode factory refuses user identities and an impersonating factory refuses the dev identity. A kubeconfig that already impersonates someone is refused.
- Watches and clients are keyed by identity. A watch opened for one user never feeds another.
- k9w acts as itself, without impersonation, only for `/readyz` and `/version`, for its own stores (in a cluster the Secrets `k9w-users`, `k9w-keys`, `k9w-ai`, `k9w-clusters`, `k9w-logins`, `k9w-activity`, `k9w-stats`, `k9w-ai-usage`, `k9w-portforwards`, `k9w-challenges`, `k9w-prefs`, `k9w-rightsizing`, `k9w-alerts`, `k9w-alertmanager`, `k9w-settings`, `k9w-security`, `k9w-security-images`, `k9w-conv-0` … `15` and `k9w-history-0` … `7`; see [where k9w keeps its data](deploy.md#where-k9w-keeps-its-data)), for the reads behind features that are on (node health, the [object change history](#object-change-history), [right-sizing](#right-sizing), [Telegram alerts](#telegram-alerts), [volume statistics](#volume-statistics)), for the role bindings of the admin console's group management (local mode; the acting admin's own right to `bind` the role is checked first, as that admin, so a group cannot grant more than the admin may), and for the health check and connection test of [remote clusters](#remote-clusters).

### What Kubernetes does not do

**Kubernetes cannot restrict impersonated usernames by prefix.** RBAC can name allowed users with `resourceNames`, but not "names starting with `k9w:`". Before assess-1 k9w impersonated `k9w:<username>`, so its credential could impersonate any user. Since then it impersonates one name, pinned with `resourceNames`, and the account goes in an extra, which RBAC does not bind to.

**The API server adds `system:authenticated` to every impersonated user.** This was checked against a kind cluster:

```
kubectl auth whoami --as k9w:install:local --as-group k9w:viewer --as-user-extra k9w.io/user=alice
```

reports the groups `[k9w:viewer system:authenticated]`. Anything bound to `system:authenticated`, by Kubernetes defaults, by add-ons or by you, applies to every k9w user whatever their `k9w:` group. Do not bind permissions to `system:authenticated` that you would not give every k9w user.

**The release namespace is a cluster-admin boundary (platform-14).** Whoever gets k9w's credential (code execution in k9w, `create pods` or `get secrets` on its ServiceAccount token in the release namespace, a node that runs its pod) may impersonate the install user with any role group, `k9w:admin` (the group an admin row on all namespaces impersonates) included, which the chart binds to `cluster-admin`. Treat the release namespace like `kube-system`: no workloads of others, no editors there (the chart refuses it in `rbac.namespaces`), Pod Security `restricted`. If you do share it with other software (`protect.releaseNamespace=objects`), k9w makes the namespace read-only for everyone but `k9w:super-admin`, but whoever can create pods there outside k9w still has this reach: only trusted operators should have write rights in that namespace through kubectl. Do not bind anything to `k9w:install:<name>` itself.

**Role groups are shared between installs.** The groups k9w impersonates (`k9w:viewer`, `k9w:editor`, `k9w:admin`, `k9w:cluster-admin`, `k9w:ns:<ns>:<role>`) have the same names in every install, so on a cluster used by two installs a credential of either may impersonate the other's groups. The user names differ; the groups cannot without breaking the manifests already applied (assess-1 authz-3, partly fixed). Give each install its own remote cluster credentials, and apply the generated manifest with care where more than one install connects.

## Shared identity

A remote cluster whose credentials may not impersonate (a low-privilege kubeconfig, for example a ServiceAccount bound to `view`) is not refused. k9w serves it in **shared-identity mode**, told apart automatically when the cluster is added, tested or edited, and on every monitor round:

- **Detection.** k9w asks the cluster, as the kubeconfig's own identity, whether it may impersonate the install user, its extra `k9w.io/user` and the groups (`SelfSubjectAccessReview`). Yes: impersonation, as everywhere else. No: shared identity. A cluster whose mode cannot be read (down, a timeout) keeps the mode it had: a shared one then gets an unknown ceiling (below). The mode is never written to disk: at every start k9w reads the mode of every remote cluster before it listens, in parallel, waiting at most about 5 seconds for each. A cluster whose mode is still not known (it did not answer in time, or its credentials were just replaced and it did not answer) sends nothing: a user its table grants gets `503 cluster_checking` ("checking this cluster's credentials, try again in a moment", with `Retry-After`) on the API and the WebSocket upgrade, a user it does not grant the usual `404`, and the monitor reads it again at every round until it answers. Both fail closed. The primary cluster always impersonates.
- **One identity for everyone.** Every k9w user calls that cluster with the kubeconfig's identity and no `Impersonate-*` header. **The cluster's Kubernetes audit log therefore shows only the kubeconfig's name; per-user attribution is k9w's own audit log.** The cluster list (Admin > Clusters, `k9w cluster list`), the connection test (web and `k9w cluster test`), the cluster picker and the Access tab of Edit cluster say "shared identity" and repeat this warning. There is no confirmation flag: an administrator who adds such a cluster sees the mode in the test result before saving.
- **The ceiling.** What the kubeconfig may do, read with `SelfSubjectRulesReview` per namespace and once in a namespace that does not exist (`k9w-ceiling-probe-<random>`, which gives the cluster-wide rules), plus `SelfSubjectReview` for its name. Namespaces are listed when the kubeconfig may `list namespaces`; otherwise the kubeconfig context's namespace (then the ServiceAccount's own) is the only one. Namespaces it cannot read at all are hidden. A role is within the ceiling in a namespace only when the kubeconfig has every verb and resource that role needs there: `viewer` (the `view` reads, without Secrets), `editor` (those plus the `k9w-edit` writes), `admin` (plus Secrets, RBAC objects of the namespace, `pods/exec` and the like), and k9w's `cluster-admin` (admin plus the cluster reads of `k9w-cluster-read`) on all namespaces. Where it can only read, only `viewer` can be given. The ceiling is kept in memory per cluster, read again every 5 minutes by the monitor, on add, test and edit, and at once (at most every 10 s) when the cluster refuses a write with `403`.
- **k9w enforces the role.** The access table keeps its meaning, but nothing on the cluster splits the users, so k9w does: every client handed out for that cluster carries a transport guard that turns each request into RBAC attributes (verb, group, resource, subresource, namespace, name) and matches them against the static rules of the user's role there, capped by the ceiling: the effective right is min(row role, ceiling). A request outside them is answered `403` by k9w and never reaches the cluster; a stream (exec, attach, port forward, a watch upgrade) fails before it is opened. This one guard sits under every path: REST reads and writes (after the [write gate](#write-actions) steps 1 to 7), the websocket watches, logs, shells and port forwards, the assistant's tools, the overview, the diagnostic and `:can-i` (whose `SelfSubjectAccessReview` and `SelfSubjectRulesReview` are answered by k9w from the same rules, so they cannot disagree). A viewer cannot read Secrets. Non-resource paths are refused except `GET` of `/version`, `/healthz`, `/readyz`, `/livez`, `/openapi` and discovery. A path with `..`, `//` or an encoded `/` is refused. Custom groups (`custom` rows) need impersonation and give nothing.
- **Fail closed.** An unknown ceiling (the reading failed or was cut short) gives nobody anything on that cluster, `k9w:super-admin` included, until a reading succeeds; the monitor tries again at every round (about a minute) instead of every 5 minutes. When the API server refuses the kubeconfig itself with `401` or `403` (a revoked token, say), in a connection test of the stored credential or in the monitor's check, the ceiling read before is dropped at once: Admin > Clusters says "the API server refused the kubeconfig's credential (HTTP 401) …" instead of the old ceiling. An impersonation cluster keeps its mode: the cluster refuses whatever such a credential sends.
- **Saving above the ceiling is refused.** A new or changed access row that gives more than the ceiling in one of its namespaces is refused with `400 access_above_ceiling`, for a super-admin and a k9w cluster admin alike. The Access tab of Edit cluster greys such roles out with the reason ("the kubeconfig can only read in team-b").
- **When the ceiling drops later**, the rows stay as they were stored and are marked "exceeds the kubeconfig's rights" with the reason (in the dialog, and in `accessExceeds` of the admin API); their effective right is capped. k9w never rewrites the table.
- **The RBAC manifest** (`y`) of such a cluster has no impersonation bindings, which would do nothing. It explains the mode and, for each row above the ceiling, gives the binding the kubeconfig's subject would need instead (`view`, `k9w-edit`, `admin`, `k9w-cluster-read`). Granting those makes the kubeconfig more powerful for every user; granting it `impersonate` instead brings the cluster back to impersonation mode at the next check.

**What this does not give.** The cluster cannot tell users apart, so its own RBAC, admission policies and audit see one identity. A bug in k9w's rule matching is not backed by a second check on the cluster, as it is with impersonation: keep shared-identity clusters to kubeconfigs that are themselves limited, which is the case this mode exists for. Custom resources are outside the static rules of `viewer`, `editor`, `admin` and `cluster-admin`, so on such a cluster only an admin row on all namespaces backed by a full ceiling reaches them.

## Authorisation per cluster, user and group

Who may use a cluster, and with which permissions, is decided per cluster. Every cluster, the primary one (`default`) included, has an **access table** edited by the members of `k9w:super-admin` (and, within the limits below, by the k9w cluster admins of that cluster) in Admin > Clusters, or with `k9w cluster access <id> --set FILE` from a shell (`x` on a row; contract: docs/api.md G.5). Each entry says that a user or a group has a role (`viewer`, `editor`, `admin`, or `cluster-admin`) on all namespaces or in a list of namespaces.

- **Default deny.** An account that no entry names has no access to that cluster: it is hidden from `:ctx`, the cluster lists and the header, and the API and the websocket of the cluster answer `404 unknown_cluster`, as for a cluster that does not exist, so a stored cluster's id cannot be found by guessing (the primary cluster, which everyone knows, answers `403 cluster_forbidden`). Nothing is sent to the cluster for it. This holds for the primary cluster too, so removing `k9w:viewer` from it locks viewers out.
- **Entries add up; the table replaces the global role.** The grants of every entry that names the account's username or one of its groups are joined. The account's own groups no longer decide anything on the cluster: the role comes from the table (what the user is called in the Users section only matters as a name the table can match).
- **Administering k9w and Kubernetes rights are separate (assess-1 D4).** `k9w:super-admin` (called `k9w:admin` before; the old name is read as the new one everywhere) administers k9w: the admin console, accounts, settings, the access tables, the protected-namespace bypass, raw PromQL and the AI limits follow the account's real groups. Kubernetes rights come only from the table. A table that has no `k9w:super-admin` row behaves as if it had `group k9w:super-admin = admin on all namespaces` (the row is shown first in the dialog and in the API), so existing administrators keep cluster-admin; an explicit `k9w:super-admin` row replaces it on that cluster, for example `viewer` on all namespaces of a production cluster. An `admin` entry in a table does not make anyone an administrator of k9w, and k9w's own check does not let it into a protected namespace. The global `k9w:app-admin` group is gone: an upgrade removes it from every account, logs a warning naming those accounts, and gives them nothing in its place; give them a `cluster-admin` row on the clusters they should administer.
- <a id="k9w-cluster-admin"></a>**The k9w cluster admin.** A `cluster-admin` row (a user or a group, on all namespaces; only a super-admin gives it) makes the account the **k9w cluster admin** of that cluster. It is not the Kubernetes ClusterRole `cluster-admin`. On that cluster, and nowhere else:
  - **Kubernetes.** k9w impersonates `k9w:cluster-admin`, which the access manifest binds to the ClusterRole `admin` and `k9w-cluster-read` (read nodes, namespaces, persistent volumes, storage classes, CRDs and metrics). k9w itself refuses that identity `kube-system` and the protected namespaces (reads included, whether protection is on or not) and every write of RBAC objects, admission objects and other cluster-scoped objects (`403 namespace_protected`). The ClusterRole `admin` still lets it run pods with any ServiceAccount of the namespaces it reaches: give the role only to people you would trust with those ServiceAccounts.
  - **Access rows.** It adds, changes and removes only `viewer` and `editor` rows of single users (an existing account) in listed namespaces, never all namespaces, `kube-system` or a protected namespace. A new or changed row may not name an administrator (a member of `k9w:super-admin`, or the k9w cluster admin of any cluster, itself included: the accounts its users list hides; when the tables cannot be read, every account counts): `403 access_names_administrator`. Such a row a super-admin saved stays when the cluster admin saves the table with it unchanged, and it may remove it. Every other row, its own included, is the super-admins'.
  - **Accounts.** It creates accounts with a row on its cluster (no groups), and resets, locks, unlocks, signs out, disables or deletes an account only when every right the account has is one it could give on clusters it administers and the account is no administrator. Another account, or a name that does not exist, answers `403 cluster_admin_required`; Admin > Users shows only the accounts it manages and those with rights on its clusters.
  - **Clusters.** It renames, labels, colours and tests its clusters; it cannot add or delete one or change its connection.
  - **Audit log and statistics.** It sees the events of its clusters only (every Kubernetes action notes `cluster=<id>`, the primary cluster too), filtered on the server; statistics are counted from those events.
  - Security and server settings, AI, backups, groups and the allowlist are hidden from it and refused by the server.
- <a id="who-may-change-a-cluster-administrator"></a>**Who may give cluster rights (D4).** Only a member of `k9w:super-admin`, beyond the cluster admin's rows above. Anyone else gets `403 cluster_admin_required`, audited as `denied`:
  - **Access tables.** Only a super-admin may add, change or remove a row with the `admin`, `custom` or `cluster-admin` role, a group row, a row on all namespaces, or any row on `kube-system` or a protected namespace (k9w does not know which namespaces hold workloads with broad rights, or what a custom group's bindings allow). That includes lowering `k9w:super-admin`'s own row and bringing the default back. Deleting a cluster, creating a group (it gets a `custom` row), deleting a group and changing the group allowlist are a super-admin's too.
  - **Accounts.** An account is protected when it is in `k9w:super-admin`, or when a table of any cluster gives it (by its name or a group) a right outside a cluster admin's reach. Only a super-admin may create such an account, give or remove such rights through its groups, or disable, enable, delete, unlock, reset (password, two-factor) or sign out one. If the tables cannot be read, every account counts.
  - **Cluster connections.** The kubeconfig, server and credentials of a cluster decide as what k9w acts there, and so what every account it impersonates can do. Only a super-admin may add a cluster, change its kubeconfig, server, credential or TLS settings, or change the primary cluster's `kubeconfig` and `context` settings (a reset or an unchanged value included), and confirm a pending change of them.
  - **Backups.** Status, runs, exports, checks and restores of a backup are a super-admin's only, since a backup holds every account and the signing keys.

  The `k9w` command line runs on the server's host and is not limited.
- **Gaining rights ends what was handed out before.** When an account gains rights in the console (a group, or an access row) that need a new link (a cluster, more than a viewer's rights on a cluster, the cluster admin role, a right only a super-admin gives), or that take it out of the reach of a cluster admin who could manage it before, whoever held its enrollment link or temporary password could use them: k9w drops both, ends the account's sessions (not those of the administrator making the change), and, if the account had not finished enrolling or had a link or temporary password pending, makes a new one-time link that only the administrator doing the change is shown (a cluster admin who may not manage the account afterwards is told a link was made but not shown it; a super-admin resets the account then). An account that has finished enrolling keeps its sessions when it already had more than a viewer's rights somewhere and only gains another cluster or a wider role, unless a cluster admin loses it. Limits: an account that had already enrolled keeps its password and second factor, so if someone else may have enrolled it, reset both before giving it rights. `k9w cluster access` and a backup restore do not do this (use `k9w user link <name>`).
- <a id="roles-at-a-glance"></a>**Roles at a glance.** The console shows the same facts (Admin > Users, `i`). Both tables come from `web/src/roles.ts`, and a test keeps them in step.

| Capability | `k9w:super-admin` | k9w cluster admin | `k9w:editor` | `k9w:viewer` |
|---|---|---|---|---|
| Open the admin console | ✓ | ✓ | × | × |
| Create accounts and give them viewer or editor in listed namespaces of a cluster it administers | ✓ | ✓ | × | × |
| Reset, lock, sign out or delete an account whose every right is on clusters it administers | ✓ | ✓ | × | × |
| Change any account, its groups, or an administrator's account | ✓ | × | × | × |
| Give admin, custom, cluster-admin, all-namespace or group rows; any row on kube-system or a protected namespace | ✓ | × | × | × |
| Create or delete a group; change the group allowlist | ✓ | × | × | × |
| Add or delete a cluster; change its kubeconfig, server or credentials | ✓ | × | × | × |
| Test clusters; change their name, label and colour | ✓ | ✓ | × | × |
| Security and server settings, the primary kubeconfig and context | ✓ | × | × | × |
| AI settings, usage limits and stored conversations | ✓ | × | × | × |
| Audit log and statistics | ✓ | ✓ | × | × |
| Backup: status, run, export, check or restore | ✓ | × | × | × |
| Act in protected namespaces and kube-system (the cluster's RBAC still applies) | ✓ | × | × | × |
| Use the assistant (default allowed groups) | ✓ | × | ✓ | × |

| Role | Binds | What it can do | Given by |
|---|---|---|---|
| `none` | nothing | Names the account but gives no access. | k9w:super-admin; a k9w cluster admin to a user, in listed namespaces |
| `viewer` | ClusterRole view | get, list and watch most objects. No Secrets, no changes. | k9w:super-admin; a k9w cluster admin to a user, in listed namespaces |
| `editor` | ClusterRoles view and k9w-edit | view, plus create, delete, deletecollection, patch, update on workloads, pods (logs, exec, port forward, debug via pods/ephemeralcontainers), services, config maps, volume claims and the like. No Secrets, RBAC or impersonation. | k9w:super-admin; a k9w cluster admin to a user, in listed namespaces |
| `admin` | all namespaces: cluster-admin; namespaces: ClusterRole admin | All namespaces: everything. A namespace: everything in it, Secrets and roles included. | k9w:super-admin |
| `custom` | the group's own bindings | Whatever the cluster's bindings for that group allow; k9w does not know. | k9w:super-admin |
| `cluster-admin` | ClusterRoles admin and k9w-cluster-read (group k9w:cluster-admin) | The k9w cluster admin (not the Kubernetes ClusterRole cluster-admin): everything in every namespace but kube-system and the protected ones, which k9w refuses; reads nodes, namespaces and volumes; no cluster-scoped writes. In k9w: this cluster's accounts and viewer or editor rows. | k9w:super-admin |

- **New rows have no namespace (assess-1 D3).** A row can say "no namespace yet" (`"none": true`): it names the account but gives nothing. The migration below makes viewer and editor rows like that, and the admin console starts a new row so. Choosing "all namespaces" is warned about: it includes `kube-system` and the other system namespaces, and an editor there is close to cluster-admin. That is not a boundary against the account, though: an `admin` row on all namespaces gives cluster-admin RBAC on that cluster (the primary one included), and with it an account can defeat protect indirectly, for example with a privileged or `hostPath` pod, or by creating or changing an admission webhook. Give such rows only to people you would give cluster-admin.
- **A user's row wins over the rows of its groups.** On a cluster where a row names the user, only the user's own rows count, whether they give less or more than the groups; a user row without namespaces (`"none": true`) shuts the user out. Several rows of the same user add up, and so do the rows of several groups of an account that no row names. Two kinds of group rows always count: `k9w:super-admin` and rows with the role `cluster-admin`, so that a k9w cluster admin, who may add user rows, cannot lower an administrator. Up to 1.1 the rows of the user and of its groups added up. A cluster admin who may remove a user's row can thereby give the user back what its groups have.
- **Enforced by the cluster.** k9w impersonates a role group, and the cluster's RBAC does the rest. A role on all namespaces becomes `k9w:viewer`, `k9w:editor` or `k9w:admin` (still named so for the bindings already applied; it is not the account group `k9w:super-admin`), and `cluster-admin` becomes `k9w:cluster-admin`. A role in namespaces becomes one group per namespace, `k9w:ns:<namespace>:<role>`, with the namespace checked as a DNS-1123 label; the prefix `k9w:ns:` is reserved, so no group, allowlist entry or account can carry it. The ClusterRole `k9w-impersonator` pins the `groups` it may impersonate with `resourceNames`. A user who is a viewer in `team-a` therefore cannot read `team-b` even if the web page is modified: the API server refuses it.
- **The manifest is generated from the table.** `GET /api/admin/clusters/{id}/rbac.yaml` (and the Add dialog's), or `k9w cluster rbac <id>` on the server's host, holds a `ClusterRoleBinding` for each cluster-wide role in use and a `RoleBinding` in each listed namespace (`view` for viewers, `view` plus the Secret-free `k9w-edit` for editors, the built-in `admin` role in the namespace for admins). k9w holds no credential that may create RBAC on a remote cluster, so an administrator applies it. When a change makes the manifest differ from the last applied one, Admin > Clusters shows "RBAC manifest out of date" with the manifest, the `kubectl apply -f` instruction and an `Applied` button (`cluster_rbac_applied` in the audit log). Until it is applied the cluster does not know the new bindings: a role that is added or raised does not work yet, while a removed entry stops working at once because k9w stops impersonating for it. k9w does not apply it itself (it holds no right to write RBAC on remote clusters). While k9w knows the manifest is out of date, every refusal (`403`) the API server gives a user on that cluster keeps its status and reason and adds to its message that the cluster's RBAC manifest is out of date and an administrator must apply it; once it is marked applied, refusals read as before. `kubectl apply` does not delete the bindings of removed entries; they carry the label `app.kubernetes.io/managed-by: k9w-access` so they can be found and deleted.
- **Caches follow the identity.** Watches, Kubernetes clients, the diagnostic cache and the AI assistant's tool clients are keyed by the account, the cluster and the groups actually impersonated, so a changed table takes effect on the next request and never lets one user see what another's watch fetched. An open WebSocket keeps the identity of its upgrade: when a change of the table gives the account other groups on that cluster (a lowered or raised role, other namespaces), the socket is closed with status 1008 at once, and the browser reconnects with the new groups. The check does not depend on the session check that runs with it.
- **Namespace lists are a convenience.** For an account limited to namespaces, `/api/namespaces`, the picker, the favourites and the first page it opens only show its namespaces, and the header shows its role. None of that is a control; the cluster's RBAC is.
- **Tampering.** An entry that fails validation (a bad name, a role it should not have, the `k9w:ns:` prefix) is ignored when the table is read, never widened. The primary's table is a sealed record bound to its content; a changed file makes the primary admit `k9w:super-admin` only. A remote cluster's record binds its table too.
- **Migration.** A cluster with no stored table gets one from the old lists: the `groups` allowlist for the primary cluster, `allowedGroups` for each remote one. Since assess-1 D3 `k9w:viewer` and `k9w:editor` become viewer and editor rows **without namespaces**, so they reach nothing until an administrator assigns namespaces (Admin > Clusters, `x`; or `k9w cluster access <id> --set`). `k9w:super-admin` keeps its implicit admin row. Rows of an older release that name `k9w:admin` are read as `k9w:super-admin`, and rows naming `k9w:app-admin` are dropped. Another allowlisted group becomes a `custom` entry that is impersonated as it is, and the cluster's own bindings for that group keep deciding. A table that was stored before keeps its rows. Without any clusters store (no place to save a table) the old all-namespace roles stay.
- **What is not enforced by k9w.** Cluster-scoped objects (nodes, namespaces, CRDs) are not covered by a namespace role: they need cluster-wide bindings that the manifest does not give namespace-scoped users, so those lists are refused for them. The Namespaces page is the exception: k9w reads each namespace the account has a role in, one by one as that user (`get`, which the role gives), and shows those. In a Helm install the chart's own bindings and impersonation list apply; add namespaces to `rbac.accessNamespaces` or apply the generated impersonator role ([deploy.md](deploy.md)). A binding to a `User` subject `k9w:<username>` made for an older k9w does nothing any more: k9w impersonates `k9w:install:<name>` for every account. Stale bindings are not removed by k9w.

## Protecting k9w from its own users

**A limit of these layers.** The chart's `<release>-edit` role keeps `create` on pods, `pods/exec` and `serviceaccounts` in `rbac.namespaces` (and everywhere with `rbac.editorClusterWide`, `kube-system` included). Without Pod Security admission an editor can run a privileged or `hostPath` pod there, or use the namespace's ServiceAccounts, and so reach what the layers below keep from them in k9w. Enforce Pod Security `restricted` (or `baseline`) on those namespaces ([deploy.md](deploy.md#values)).

Threat: k9w impersonates people with their k9w groups, so whatever those groups are bound to in Kubernetes, a k9w user gets. If `k9w:editor` were bound to the built-in `edit` role cluster-wide (the old chart default), an editor would have `edit` in k9w's own namespace too, and could read Secret `k9w-keys` (session signing key, TOTP key: forge a session or decrypt TOTP secrets), update Secret `k9w-users` to put themselves in `k9w:super-admin`, read `k9w-ai` (provider API keys), or edit k9w's Deployment and exec into its pod. The same holds in local mode for anyone who can write the files next to the users file. Three layers close this.

### 1. Protected namespaces, enforced in k9w

`--protected-namespaces` (env `K9W_PROTECTED_NAMESPACES`, comma list; flag only, not an admin setting). Default in-cluster: k9w's own namespace (`POD_NAMESPACE`, else the ServiceAccount namespace file; the chart sets `POD_NAMESPACE` and sets this variable only when `protectedNamespaces` is not empty (it then adds the release namespace, unless the namespace is shared, see below)). In a cluster the list is **added** to k9w's own namespace, which is always protected (earlier versions replaced it with the list). Default in local and dev mode: none. `-` alone turns protection off. The effective list is logged at start (`protected namespaces`).

For anyone not in `k9w:super-admin` (the dev identity counts as admin), a request that targets a protected namespace is refused with `403 namespace_protected` and the message `namespace <ns> is protected: members of k9w:super-admin only`, before it reaches Kubernetes (a k9w cluster admin is also refused `kube-system`, see [above](#k9w-cluster-admin)):

- every object route (read, describe, apply, delete, scale, restart, Secret reveal), including the Namespace object itself;
- Helm routes (history, manifest, notes, values, rollback, uninstall);
- the XRay (`/api/xray`): a protected namespace in the path is refused, and an all-namespaces tree leaves its objects out;
- WebSocket subscriptions, log streams and exec;
- the assistant's reads (list, get, describe, logs, Helm). Its proposals fail at their live read.

**Kubernetes' own namespaces (`--protect-system-namespaces`, on by default).** `kube-system`, `kube-public` and `kube-node-lease` are refused the same way to everyone but `k9w:super-admin`, **on every cluster**, whatever Kubernetes RBAC allows: their ConfigMaps, pod logs and events often hold cluster tokens and connection strings (pentest 2026-12-14: an editor read `kube-system` ConfigMaps). They are hidden from namespace lists and all-namespace views. Every node runs pods there, so cordoning a node and a drain that only leaves such pods (DaemonSets, static pods) are not refused for them; a drain that would evict one is. Flag `--protect-system-namespaces=false` (env `K9W_PROTECT_SYSTEM_NAMESPACES`, Helm `protect.systemNamespaces: false`) lets Kubernetes RBAC decide again.

**Refusals of the API server do not name the subject.** A `403` from Kubernetes is passed on without its `User "<name>"` part (the identity k9w impersonates, or k9w's own credential), so a signed-in person does not learn how k9w reaches the cluster; the resource, verb and namespace stay, and so does the stale-manifest note.

**A release namespace shared with other software (`protect.releaseNamespace=objects`).** When k9w is installed in a namespace that also holds other software (`monitoring` with Prometheus, say), hiding the whole namespace would hide that software from everyone who is not a super-admin. The chart value `protect.releaseNamespace` (`auto`, `namespace`, `objects`; env `K9W_PROTECT_RELEASE_NAMESPACE`, flag `--protect-release-namespace`) chooses: `auto` is `namespace` (everything above) when the release namespace is named like the release or `k9w`, and `objects` otherwise. In `objects` mode, for everyone but `k9w:super-admin` on the cluster k9w runs in:

- the namespace is listed, and everything in it is readable, except **k9w's own objects**, which are hidden everywhere the namespace is otherwise hidden: table rows, YAML, describe and Secret reveal (answered `404 not_found`, not `namespace_protected`, so the answer does not say why), logs, the XRay, the overview and diagnostics (pods, workloads, claims, jobs and events counted or listed), a node's pods, the PersistentVolume bound to a claim of k9w, the Helm release, and the assistant's reads;
- k9w's objects are told by **name**: the chart's fullname exactly or followed by `-` or `.` (the Deployment, ReplicaSets, Pods, Service, EndpointSlices, ConfigMaps, ServiceAccount, claims, Roles, Ingress, NetworkPolicy and the Events named `<object>.<hex>`), `k9w` or `k9w-...` (the fixed names of the state Secrets `k9w-users`, `k9w-keys`, `k9w-conv-0` ... and a Secret you named `k9w-backup-s3`), the Helm release Secrets `sh.helm.release.v1.<release>.v<N>`, and the exact names the chart passes in `K9W_RELEASE_OBJECT_NAMES` (an existing `serviceAccount.name`, `persistence.existingClaim`, `audit.persistence.existingClaim`, `ai.existingSecret`). An object of other software with such a name is hidden too: do not give it one. k9w creates nothing else in its namespace at run time (no Lease, no ConfigMap);
- the namespace is **read-only**, whoever the object is: a create, update, patch, delete, scale, restart, rollback, Helm rollback or uninstall, an eviction (drain), a shell, an attach or a port forward there is refused with `403 namespace_protected` and `namespace <ns> is read-only because k9w runs there: members of k9w:super-admin only` (the Namespace object itself cannot be written either; a drain is refused only when it would evict a pod of that namespace, a cordon only when the node runs a pod of k9w). The reason: whoever can create a pod there can mount k9w's Secrets or run as k9w's ServiceAccount, which may impersonate, and so become a super-admin. Reads of other objects, and the logs of other pods, stay open. The chart still refuses `rbac.namespaces` naming the release namespace;
- namespaces in `protectedNamespaces` stay hidden whole, and the release namespace is hidden whole as well when you list it there.

Known limits of `objects` mode: a hidden object is identified by its name, so a Table of Events only matches the event's own name (an event about a k9w object that is named otherwise is shown, in the Events view and the Table cells; the overview and diagnostics also check the involved object); the cluster-scoped objects of the chart (ClusterRoles, ClusterRoleBindings, the state guard's admission policy) are not hidden; node-level CPU and memory totals include k9w's pods.

A PersistentVolume bound to a claim in a protected namespace is cluster-scoped but belongs to it: for the same people it is left out of the PersistentVolumes table (live; a volume that gets bound there leaves the table), and its YAML and describe answer `404 not_found`, which does not name the namespace (assessment 1, authz-7: the `CLAIM` column, `spec.claimRef` and the local-path host path named k9w's namespace and data volume). The protected namespaces also apply to a stored cluster that may be the home cluster until its check tells (see "The home cluster under an alias").

A write whose target the check cannot read is refused with `400 bad_request` before anything else runs; it is never let through unchecked.

Reads are covered, so a non-admin cannot even list Secrets or ConfigMaps there. In all-namespaces lists and watches the rows of protected namespaces are dropped, and the namespace list does not contain them (decision: hidden rather than shown greyed out, so the name of k9w's namespace is not advertised). The error body keeps the API's usual shape `{"error":{"code":"namespace_protected","message":"..."}}`.

While protection is on (at least one protected namespace), non-admins also cannot write RBAC objects at all (`roles`, `rolebindings`, `clusterroles`, `clusterrolebindings`), because a binding is how one escalates into a protected namespace. This is deliberate and blunter than parsing subjects: `edit` cannot write them anyway, so only a custom role is affected. The same holds for the admission objects of `admissionregistration.k8s.io` (`mutatingwebhookconfigurations`, `validatingwebhookconfigurations`, `validatingadmissionpolicies`, `validatingadmissionpolicybindings` and the `mutatingadmissionpolicies` pair): they are cluster-scoped and intercept requests to every namespace, so whoever writes one can alter or deny what is created in a protected namespace, or send it to a server of their own. Reads stay open. Both rules apply on every cluster, not only the one k9w runs in. Every refusal writes an audit line `protected_namespace_denied` (resource, namespace, name; outcome `denied`).

Helm rollback and uninstall write or delete every object their release manifests name, at the namespace and kind each object states, not only the release itself. A release revision is a Secret a user may be able to write, so k9w does not trust it: before any write, it runs the same rules over every object of the current and the target manifest (protected namespaces on the home cluster, the Namespace object of a protected namespace, RBAC and admission kinds on every cluster). If any object is refused, the whole operation is refused with `403 namespace_protected` and nothing is written, not even the new revision Secret.

### 2. Least-privilege chart RBAC

k9w's own ServiceAccount gets and updates its own Secrets, impersonates, reads node health (`rbac.nodeHealth`) and, for the [object change history](#object-change-history), lists and watches the tracked kinds (Secrets only with `history.secrets=true`, which lets its token read every Secret).

The chart no longer binds `edit` or `view` as they are. The names `view` and `edit` in `rbac.defaultBindings` mean two ClusterRoles the chart creates: `<release>-view` (aggregates the built-in `view`, no Secrets) and `<release>-edit` (the built-in `edit` without Secrets, `serviceaccounts/token` and impersonation; exec stays, `features.exec` is its gate). Defaults: `k9w:viewer` cluster-wide `view`; `k9w:editor` `<release>-edit` through RoleBindings in each `rbac.namespaces` entry (never the release namespace: the template fails if it is listed) plus cluster-wide `view`; `k9w:admin` `cluster-admin`. `rbac.editorClusterWide=true` binds `<release>-edit` cluster-wide instead (still no Secrets; layer 1 covers the release namespace). Consequence: editors cannot read or edit Secrets through the API by default, so the Secret reveal feature is effectively admin-only unless you set `rbac.editorSecrets` ([Editors and Secrets](#editors-and-secrets)) or bind more yourself. This is not a guarantee that editors cannot reach Secrets: an editor who may create pods and use `pods/exec` in a namespace can read that namespace's Secrets through a pod that mounts them, and `k9w-edit` keeps those rights. Choose `rbac.namespaces` with that in mind, or turn `features.exec` off and withhold `pods` create.

#### Editors and Secrets

`rbac.editorSecrets` (chart, default `none`) gives the group `k9w:editor` a read of Secrets: the ClusterRole `<cluster>-secrets-read` (`get`, `list`, `watch` on `secrets`, nothing else; never `create`, `update` or `delete`, so editors still cannot edit a Secret). `namespaces` binds it with a RoleBinding `<fullname>-editor-secrets` in each namespace of `rbac.namespaces` (never the release namespace, which the template refuses there; with `rbac.editorClusterWide` the template fails, use `all`). `all` binds it cluster-wide with a ClusterRoleBinding `<cluster>-editor-secrets`.

Why `all` is allowed. A ClusterRoleBinding cannot leave a namespace out, so Kubernetes would let an editor read k9w's own Secrets (`k9w-keys`, `k9w-users`: forge a session, make themselves super-admin). They are out of reach because k9w refuses the request itself, for everyone but `k9w:super-admin`, before it asks the cluster: in `protect.releaseNamespace=namespace` the whole release namespace is hidden (get, list, all-namespaces lists and watches, describe, YAML, reveal, events, X-ray, the assistant's reader, Helm); in `objects` the namespace is listed but k9w's objects (the chart's fullname, `k9w-...`, Helm release Secrets, and the existing Secrets the pod mounts that the chart names for this) answer `not found`. Both modes are always on in the chart, and the template refuses `all` without one of them. The tests `TestEditorWithSecretGrantNeverReachesK9wSecrets` (internal/protect, internal/server) run an editor against a cluster that grants every Secret.

The limit. This is k9w's check, not Kubernetes': whoever uses the group `k9w:editor` on the cluster outside k9w (kubectl as that group, a client that may impersonate it, the impersonation credential itself) is not stopped and can read k9w's Secrets. With `all`, treat the release namespace as before (no one but trusted operators holds a credential that can impersonate groups), and use it only where people reach the cluster through k9w. An editor with `all` also reads every other Secret of the cluster: ServiceAccount tokens of other namespaces (`kube-system` included) and Helm release Secrets (values) among them; `namespaces` limits that to the namespaces editors may already change, and is the safer choice.

What it does not cover: editors who are such by an access-table row in namespaces (`k9w:ns:<ns>:editor`) and every remote cluster; their bindings are the generated RBAC manifest's, which does not carry this read. Values are shown as for admins: masked (`********`) in the object, YAML and Helm manifest views and always to the assistant, which has no reveal path; `?reveal=true` (the `x` key) works when `features.secretReveal` is on and after a second factor, whoever the role, because Kubernetes decides with the user's own rights.

### 3. Integrity MAC on stored records

Base64 in `users.json`, `settings.json` or a Secret is not protection: anyone who can write it could change a user's groups. A new key `integrity-key` (HMAC-SHA256, 32 random bytes, in `users.keys.json` or Secret `k9w-keys`, created on first start) signs every user record (field `mac`, bound to the username) and `settings.json` (field `mac`, which includes the stored `groups`). The primitive is `internal/integrity` (`Sign`, `Verify` over canonical JSON), reusable for other stored records such as the cluster credentials of multi-cluster.

- Valid MAC: the record loads.
- Invalid MAC, or none after the migration: the record is tampered. A user is returned disabled and without groups (cannot log in, sessions end); `Update` refuses it so it is never re-signed; the admin deletes and recreates the account. A tampered `settings.json` is ignored and moved to `settings.json.failed`. A key this release does not know (a newer release wrote it before a rollback) is covered by the MAC, kept and never applied: only the editable keys reach the serve arguments. Each case logs an error and writes the audit action `integrity_violation` (once per distinct content). The server never crashes on it.
- Migration: the first start with a newly created key accepts unsigned records, signs them once (audit `integrity_migrated`, a warning in the log) and then records `integrity-migrated` in the keys blob. From then on unsigned records are refused. An upgrade is transparent; going back to an older k9w afterwards writes unsigned records that the new version would refuse (delete `integrity-migrated` from the keys blob to run the migration again).
- The `k9w user` CLI reads the keys too, so it signs what it writes (in a pod it needs `get` on `k9w-keys`, which the chart grants).

Limits: whoever can write the keys blob as well as the users blob can forge both; the key only separates "can write users/settings" from "can write the keys". Not covered yet: the assistant store (`k9w-ai`, `ai.json`). **Rollback.** A MAC proves that a record was written by k9w, not that it is the latest one: someone who can write the Secret can put back an older, validly signed copy of a user record (an old password hash, groups the user has since lost, a disabled flag that was cleared). The cluster store avoids this for its records only through the store's version number. Treat write access to `k9w-users` as access to the accounts. **Partial mitigation.** Each signed record carries a write counter (`ver`, under the MAC) and the running process remembers the highest one it has read or written per account: an older signed copy put back while k9w runs is treated as tampering (the account is disabled and `integrity_violation` is audited; delete and recreate it). Records from before the counter (`ver` absent) are accepted and start counting at their next write, so nothing is locked out by the upgrade. Each replica remembers only what it has read or written itself. **Not covered:** a rollback done while k9w is stopped or restarted (the memory is gone), and the re-creation of a deleted account from an old copy. Closing that needs a counter in the keys blob, written together with the users blob; the two blobs cannot be committed atomically (two Secrets, two files), and a failure between the writes would lock accounts out, so it is left out.

## Remote clusters

An admin can add Kubernetes API servers in the admin console; k9w connects to each one directly (contract: docs/api.md appendix G).

- **The same rules on every cluster.** User requests are impersonated on the selected cluster, so that cluster's RBAC decides. Feature flags, step-up and audit apply as on the primary cluster; writes and shells carry `cluster=<id>` in the audit `detail`.
- **Visibility.** A cluster is visible to the users and groups of its access table (see above); `k9w:super-admin` sees all. A stored cluster the account may not use and a missing one give the same `404 unknown_cluster`, `GET /api/me` included, so the ids of stored clusters cannot be listed by guessing.
- **Credentials go in and never come out.** They are stored sealed with AES-256-GCM under the TOTP key (`totp-key`), with the cluster id, server address and insecure flag as additional data. A kubeconfig with an `exec` or `auth-provider` plugin, basic auth, `as`, `tokenFile`, certificate files given as paths, or `proxy-url` is refused. An `http://` server and skipped TLS verification are refused unless the admin sets `insecure`.
- **Use without impersonation.** The health check (`/readyz`, at most every 30 s) and the connection test use the stored credentials as they are.
- **No redirect is followed.** No client k9w builds for an API server, the primary one or a stored one, follows a redirect: the bearer token, the client certificate and the `Impersonate-*` headers would go to the new address, over plain http too. A redirect answer is an error for the request (an exec upgrade included).

Limits:

- Whoever can read both the cluster store (`clusters.json` or `k9w-clusters`) and the keys can decrypt every credential.
- A cluster's display name is neither sealed nor signed. Its access table is bound into the sealed record, so a hand-edited table makes the record unreadable instead of widening access.
- The credential needs `impersonate` on users and groups, so someone with code execution in k9w can act as other users on that cluster too. Grant it only what impersonation needs, with the groups pinned by `resourceNames`.
- An admin can point k9w at any server it can reach. With `insecure`, the credential and the data are not protected on the network.

## Secret masking

For `v1` Secrets, the object endpoint and the describe endpoint replace every value in `data` and `stringData` with `********` and remove the `kubectl.kubernetes.io/last-applied-configuration` annotation. This happens on the server, so the values are never sent to the browser. `metadata.managedFields` is removed from every object. Lists use the API server's table columns and ask for object metadata only, so list rows carry no Secret data. k9w keeps no copy of any object.

Not covered:

- Only core `v1` Secrets are masked. ConfigMaps, and literal values in a pod's `env`, are shown as they are.
- Container logs and shells show whatever the container prints or holds.
- The mask hides values from the page. Whether a user may read Secrets is decided by RBAC, and a user who can `get` them can read them in other ways, for instance with a shell.

### Reveal

With `--feature-secret-reveal`, `GET /api/object/_/v1/secrets/<ns>/<name>?reveal=true` returns the Secret with its real `data` (base64, as stored), without `managedFields` and without the last-applied annotation. It passes the write gates above (CSRF token, flag, step-up, RBAC `get`), answers with `Cache-Control: no-store`, and is audited as `secret_reveal` with the Secret's name only. The page asks for an explicit key press for each Secret (`x` to decode, `e` to edit, `Enter` when arriving by a link), keeps the values only while the view is open, drops them after 60 seconds without input or when the tab is hidden (the editor of a Secret does not), and never stores them. Values are not written to any log; the e2e suite greps the server output for the test values.

## Feature flags

Defaults are the safe values. A disabled feature is refused by the backend.

| Flag | Default | Behavior today |
|---|---|---|
| `readOnly` | `true` | On: every write is `403 feature_disabled`, audited as `feature_denied`. `--read-only=false` enables edit, delete, kill, scale, restart, cordon, uncordon, drain, rollout undo, set image and the CronJob actions, each behind step-up and RBAC |
| `exec` (`--feature-exec`) | `false` | Off: `err` frame with code 403 and reason `feature_disabled`, and an audit entry. On: needs step-up outside dev mode |
| `debug` (`--feature-debug`, `--debug-node-enabled`) | `false` | Off: `Shift-d` is hidden and WS `op: "debug"` returns `403 feature_disabled`. Also requires `--feature-exec`. On: `--feature-debug` is the master switch enabling ephemeral and copy-pod debug for editor+ (RBAC decides); node debug additionally needs `--debug-node-enabled` and cluster-wide admin / cluster-admin. Editable live under Admin > Server > Debug (group `debug`: `feature-debug`, `debug-images`, `debug-sysadmin-profile`, `debug-node-enabled`, `debug-node-namespace`, `debug-pod-ttl`). See [Debug containers](#debug-containers) |
| `secretReveal` | `false` | Off: `?reveal=true` is `403 feature_disabled` and Secrets stay masked everywhere. On: reveal and editing Secrets, behind step-up and RBAC |
| `portForward` (`--feature-port-forward`) | `false` | Off: `/api/portforward` is `403 feature_disabled` (a create is audited as `feature_denied`) and `/_pf/` is `404`. It is also an editable server setting. On: `shift-f` and `:pf`, behind step-up, protected namespaces and RBAC. See [Port forwarding](#port-forwarding) |
| `ai` (`--feature-ai`) | `false` | Off: `/api/ai/*` answer `403 feature_disabled`, the `ai` WebSocket op answers `403 feature_disabled`, `/api/me` shows `features.ai: false` (also for a user whose group is not allowed). It is also an editable server setting (`feature-ai`). On: in dev mode needs `--ai-config`; with accounts the file is optional and the assistant starts with no provider until an administrator adds one on the web. A bad `--ai-config` file stops startup. Only the groups in the configuration may use it. Sends cluster data to the model provider |

Switched off at runtime in a cluster (Admin > Server), a feature also ends what is open of it, as a restart would: shells are closed with reason `feature_disabled`, port forwards end, and running assistant turns are cancelled, a Telegram group's included. The replica that handled the change does it at once, the others within about 4 seconds. With `feature-ai` off nothing is sent to a model provider: questions in a Telegram group are refused too, while the alerts themselves go on.

The startup log names every risky feature that is on (`risky features enabled: ...`), and the dev banner lists them. The exec and write gates run before any other work on the request. The page also avoids sending a request it knows will be refused, but the page is not what enforces it.

## Audit log

One JSON object per line on standard output (and in the other [audit sinks](#audit-sinks) that are set up), with these fields: `time`, `user`, `sourceIP`, `action`, `resource`, `namespace`, `name`, `outcome`, and `detail`, which is left out when empty and holds short structured facts, for example for the assistant and the writes it proposed (`tools=4 in=1200 out=300`, `via=ai proposal=1a2b3c4d5e6f`) and for actions on a remote cluster (`cluster=prod`). Outcomes are `success`, `failure`, `denied` and `unknown` (a write was sent and may or may not have been applied). Operational logs are separate, on standard error.

The writer has no free-text field. Actions and outcomes are fixed values, the address is a parsed IP, `detail` accepts only name characters, `=`, space and comma (at most 160), and the text fields accept only characters found in usernames and Kubernetes names; anything else is written as `<invalid>`. The object name is the exception: RBAC names are free in form, so every name a request can act on is kept (any UTF-8 up to 253 bytes without spaces, ASCII controls, `/`, `%` or `\`), and characters that do not print, such as C1 controls and bidirectional formatting, are written as `\u` escapes. A password, code, cookie, token or Secret value has no place to go. For a failed login the user is recorded only if the account exists, so a password typed into the username box is not logged.

Written today:

| Action | When |
|---|---|
| `login`, `totp_verify`, `totp_enroll`, `recovery_code`, `stepup` | Each attempt, with outcome. A step-up with a passkey has the detail `method=passkey` |
| `webauthn_register`, `webauthn_login`, `webauthn_rename`, `webauthn_delete` | Passkey actions. A refusal says why (`reason=verification_failed`, `challenge_expired`, `possible_clone`, `unknown_credential`, ...); the passkey is `cred=<first 8 characters of the hash of its ID>` |
| `lockout` | A failure starts a wait; `detail` is `scope=<pair or device> wait=<seconds>s` |
| `login_refused` | A sign-in step was refused before a password or code was checked; `detail` is `action=<step> reason=<locked, cap, rate_limited or busy>` (with `scope=` and `wait=` for a wait), or `suppressed=N` for refusals beyond the audit's own rate |
| `login_cap` | A username passed its cap of failures per hour; `detail` is `cap=30 per=1h0m0s` |
| `user_unlock` | An administrator cleared the sign-in waits of an account (console or `k9w user unlock`) |
| `logout`, `logout_all` | Successful logout |
| `exec_start`, `exec_end` | A shell opens and closes. The outcome of the end says why: `exited`, `closed`, `disconnected`, `idle_timeout`, `max_lifetime`, `access_removed`, `access_unverified`, `feature_disabled`, `session_ended`, `cluster_removed`, `input_stalled` or `error`; a shell that never opened has one `exec_start` with `error` or `denied`. The detail holds the container, the program, a session id that pairs the two, and at the end the length in seconds and the exit code |
| `debug_start`, `debug_end` | A debug session (ephemeral, copy pod, or node) starts, is refused, or ends. Detail includes `mode`, `profile`, `image`, `target`/`pod`/`container`/`node`, `session`, `reason`, `end`, `seconds`, `exit`, and `cleanup` (`deleted`, `kept`, `failed`, `ephemeral`). Counted alongside `exec_start` in usage statistics and security refusal counts |
| `logs` | The user reads the log of a container: whether previous or followed, never a line of it. The same read is recorded at most once a minute. A follow closed for removed access is recorded as `denied` |
| `feature_denied` | A shell, a write or a reveal was requested while disabled; the resource field is `<group/version/resource>/<verb>` |
| `protected_namespace_denied` | A non-admin asked for a protected namespace, or wrote an RBAC object while protection is on |
| `suspected_attack` | An address or a user crossed a threshold of the security statistics ([api.md](api.md), `security`); `resource` is `security`, `detail` is `signal=<credential_guessing, ip_probing, user_overreach or mass_destructive> count=<n> window=<n>m`. Written once per window, for all replicas. It marks only: nothing is blocked. Beyond the audit log's own sinks it is sent only to the [Telegram group](#telegram-alerts), when alerts are on and their rule "Suspected attack" is enabled. The statistics keep, of each event, its kind, the user name and the client address, never a password, token or request body |
| `metrics_source`, `metrics_source_test`, `sizing_settings` | A change of the metrics source of a cluster in Admin > Clusters (`resource` is `clusters`, `name` the cluster), a test of it, and a change of the defaults of the sizing report (`resource` is `rightsizing`). A super-admin or the k9w cluster admin of that cluster, with a step-up. `detail` is `set kind=<kind> auth=<none, basic or bearer> secret=<set, kept or none>`, `cleared`, `ok=<bool> source=<stored or typed>`, or the numbers of the defaults. The secret, the address and the CA are never in a line |
| `rightsizing_switch`, `traffic_map_switch` | A super-admin with a step-up switching right-sizing or the traffic map on or off for a cluster (`resource` is `clusters`, `name` the cluster). `detail` is `enabled=on\|off` (plus `source=auto\|otel\|obi` for `traffic_map_switch`). No source URL or secret is ever logged |
| `security_read` | A read of the security report or an assistant finding. `name` is the cluster. The detail holds counts, with `via=ai` for an assistant lookup or `via=ai_report` for export analysis. The analysis calls also record `ai_turn` with `via=security_report`, the section and token counts |
| `security_scan` | A manual or scheduled security check. The detail holds `phase=start` or `phase=end`, the cluster and counts of findings, gaps and omitted findings |
| `security_accept`, `security_unaccept` | A super-admin accepts a finding or removes its acceptance. The detail holds the cluster and the number of findings changed |
| `security_switch` | A super-admin changes a cluster's security check switch. The detail holds the cluster and `enabled=on\|off` |
| `integrity_violation`, `integrity_migrated` | A stored user record or `settings.json` failed its MAC; stored records were signed for the first time |
| `node_cordon`, `node_uncordon`, `node_drain`, `rollout_undo`, `set_image`, `cronjob_trigger`, `cronjob_suspend`, `cronjob_resume` | Same outcomes as the write actions. `detail` holds `revision=N`, `containers=N`, `job=<name>`, or for a drain `start pods=N` (outcome `unknown`, before the first eviction), then `evicted=N of=M skipped=K` with `reason=` and `left=` when incomplete, `blocked=` on a refusal, or `dryrun` |
| `set_resources` | A right-sizing suggestion was applied to a workload. Same outcomes as the write actions. `detail` holds the containers and the new requests and limits |
| `access_check` | An administrator asks what another account may do (`:can-i --as`); resource `users`, name the account, with the namespace ([can-i](#can-i)) |
| `port_forward` | A forward starts or is refused (detail `op=start id= port=`, with `proto=tcp`, `service=` and `cluster=` when they apply), and ends (`op=stop id= end= in= out= seconds=`; `end` is `stopped`, `idle`, `expired`, `logout`, `session-ended`, `access-revoked`, `feature-disabled`, `pod-gone`, `cluster-removed` or `shutdown`). Never the token, a path or a body |
| `helm_values`, `helm_rollback`, `helm_uninstall` | Same outcomes as the write actions, for Helm releases: resource `helm.k9w.io/v1/helm`, name the release |
| `write_start` | Written just before a change of the cluster is sent, with the outcome `started` and the detail `op=<id> action=<action> cluster=<id>`. The line of the action itself repeats the `op`. A `write_start` without it (the pod died, or the node) means that the outcome is unknown: look at the object. What k9w refuses is never sent and has none. A debug session has one before its container or pod is made, with `action=debug_start` and the name in `pod` or `container` |
| `object_read` | A read of the cluster; see [Reads](#reads-in-the-audit-log). `denied`: the cluster refused it |
| `apply`, `delete`, `scale`, `restart`, `secret_reveal` | Each attempt: `success`; `denied` for a CSRF, step-up or RBAC refusal; `unknown` when a sent write got no clear answer; `failure` for anything else (bad request, conflict, not found). Kill is recorded as `delete` |
| `ai_turn`, `ai_proposal`, `ai_blocked`, `ai_leak_blocked` | The assistant ended a turn; a proposal was decided; the guard refused a message; an answer quoting the instructions was replaced. See [AI assistant](#what-the-audit-log-records) |
| `user_add`, `user_list`, `user_passwd`, `user_disable`, `user_enable`, `user_reset_2fa`, `user_delete` | CLI actions (the user field is empty because the actor is whoever ran the command) and the matching admin console actions |
| `user_groups`, `user_revoke_sessions`, `group_create`, `group_delete` | Admin console changes to accounts and groups |
| `password_change` | A user changed their own password |
| `settings_change`, `settings_confirm`, `settings_rollback` | Settings saved in the admin console, confirmed, or rolled back (local mode). `settings_change` and `settings_rollback` name the keys, and their detail gives each one as `key=<new> was=<old>` (`-` empty, `default` not in the file), on several lines when it does not fit one; no setting is a secret |
| `backup_export`, `backup_restore` | A backup written (detail `sha256=<the file's>`, counts and `conversations=included\|excluded`) and a backup restored over the whole state (`sha256=` and `safety=` cut to the first 16 hex digits, counts, `from=<mode>`, `safety=<hash of the safety backup>`; on a failure `part=` and `written=`). Never the passphrase ([Backups](#backups)). A restore from object storage starts its detail with `source=s3` |
| `backup_upload`, `backup_bucket_preview` | A backup uploaded to object storage, scheduled or not (detail `trigger=schedule\|manual\|cli bytes= sha256=<16 hex> deleted=<n> conversations=included\|excluded`, or `error=<storage code>` on a failure; name: the object's file name), and a restore from the bucket previewed (`sha256=`, or `reason=<code>`). Never the identity or a storage credential ([Scheduled backups to object storage](#scheduled-backups-to-object-storage)) |
| `backup_settings`, `backup_storage_test` | The object storage settings changed in Admin > Backup (local mode; keys in the name, each value as `key=<new> was=<old>`, the access key only as `credentials=changed\|removed`) and a test of the storage (`endpoint=<host> bucket= result=ok\|failed=<step>`). Never the secret access key |
| `backup_preview` | A backup uploaded to the admin console and checked (`sha256=` of the upload) or refused (`reason=wrong_passphrase`, `backup_too_large`, ...). Nothing is written. Never the passphrase |
| `cluster_add`, `cluster_update`, `cluster_remove` | A remote cluster was added, changed or removed; credentials are never logged |
| `ai_config_change`, `ai_config_reset`, `ai_key_set`, `ai_key_delete` | Assistant configuration and API keys. See [AI assistant](#what-the-audit-log-records) |

The YAML of an edit and the values of a Secret are never logged.

Not recorded: the content of what is read, the content of logs, filters and label selectors, what is typed in or printed by a shell, and the requests that go through a port forward. Reads that worked are recorded only when `audit.reads` says so. The API server's own audit log, if enabled, records requests under the impersonated identity.

### Reads in the audit log

`audit.reads` (`--audit-reads`, `K9W_AUDIT_READS`) says which reads that worked get an `object_read` line. It is set at start and cannot be changed in the console.

| Value | Records |
|---|---|
| `off` (default) | Nothing |
| `objects` | YAML, describe, change history, rollout, and Helm history, manifest and notes |
| `all` | The above, and each list, xray, overview, pulses, diagnosis, traffic and right-sizing view that is opened |

- The detail is `cluster=<id> view=<view>`, with `via=ai`, `via=telegram` or `via=mattermost` for what the assistant read, and `background=true` when the page says that it refreshed on its own. A list has no name; without a namespace it was of all. The line says that a list was opened, not which rows were in it or changed later.
- **A read that the cluster refuses is recorded at every value**, as `denied`. It is not a security event and counts toward no threshold. A read k9w itself refuses is a `security_event`, which names the object.
- The same read of the same user is recorded at most once a minute.
- The lines go to standard output and the webhook, not to the audit page or the audit file, where they would push out the changes. In a webhook queue that is half full reads are dropped before anything else.
- While reads are recorded, Profile > Activity tells the users.
- `all` writes about 300 bytes for each view opened. Plan the retention, and who may read it, in the log system: the lines show what each person looked at.

On SIGTERM or interrupt k9w refuses new WebSocket connections, closes the open ones and waits up to 10 s for shells to end and for writes already sent to be answered, so that their audit lines are written. It then has 15 s to save what is pending (unsaved conversations, usage counts, statistics) and close the audit sinks; a step that does not finish in time (a store that does not answer) is logged with its name (`shutdown: a step did not finish in time`) and given up on, and the process exits. The Deployment allows 45 s (`terminationGracePeriodSeconds`), so that the 25 s bound always fits. A second signal, a killed process, or a step given up on can still lose lines.

### Audit sinks

| Sink | When | What can be lost |
|---|---|---|
| Standard output | Always | Whatever the log collector of the cluster loses |
| `audit.jsonl` next to the users file | Local mode | A failed write. Rotated above 10 MiB, one older file kept |
| A file on a volume | In a cluster with one replica and `audit.persistence.enabled` (`--audit-file`) or `persistence.enabled` | The same. Rotated above 10 MiB, one older file kept |
| A webhook (`--audit-webhook-url`), JSON lines or Loki | Any mode, when set | Events beyond a queue of 10 000 (reads beyond 5000), batches the receiver refuses for good, and what cannot be sent within 5 s at shutdown |

A failed write to one sink does not stop k9w or the other sinks; it is logged at most once a minute, and only the webhook tries again. Collect standard output, or point the webhook at a store the k9w operator cannot edit.

**What the console shows.** With one replica and a volume, the audit file. Otherwise the latest 5000 events the answering pod holds in memory since it started. With [several replicas](#replicas) there are no audit files: the page says which pod answered, that it shows that pod's events only, and the host of the webhook that gets the full log. k9w keeps no central audit log. Anyone who can write the volume can change or remove the file.

**Webhook.** Events are posted as JSON lines (`application/x-ndjson`), or with `--audit-webhook-format=loki` to the push API of Grafana Loki (labels `app="k9w"` and `log="audit"` or `"reads"`), at most 100 events or 256 KiB per request, with `Authorization: Bearer <token>` when a token file is set (read for every request, so a rotated token is picked up).

- It never delays a request: events wait in memory and a separate sender posts them. A failed request is retried with a backoff of 1 to 60 seconds. `400`, `413`, `415` and `422` drop the batch, since sending it again cannot work.
- Dropped events are counted in the operational log; their content is not shown there. Standard output has them.
- Delivery is not exactly once: a receiver that stored a batch and whose answer was lost gets it again. A pod that is killed loses its queue.
- HTTPS only, TLS 1.2 or later, with the system roots or the certificates of `--audit-webhook-ca-file`. Plain HTTP is accepted for a loopback address (a sidecar), and for any other only with `--audit-webhook-allow-http`: whoever can read the network between k9w and the receiver then reads the audit log, so keep it inside the cluster. k9w refuses to start with plain HTTP and a token, except on loopback. The URL may carry no credentials, query or fragment, and k9w does not log it. Redirects are not followed.
- Addresses: link-local and cloud metadata addresses and k9w's own API server are refused at every connection, and for the destination of a request through the proxy of `HTTPS_PROXY`. Private and loopback addresses are allowed: the operator sets the URL, not the admin console.
- It sends user names, client addresses, object names and actions to that receiver. Choose it as you would choose a log store.

## HTTP hardening

- Response headers on every response (answers under `/_pf/` replace most of them; see [Port forwarding](#port-forwarding)): `Content-Security-Policy` (`default-src 'self'`, `script-src 'self'`, `style-src 'self' 'unsafe-inline'`, `connect-src` the origin and its WebSocket form, `object-src 'none'`, `base-uri` exactly `<origin><base>/` (the `<base href>` the server puts in `index.html`), `form-action 'self'`, `frame-ancestors 'none'`), `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`, `Cross-Origin-Opener-Policy: same-origin`, `Cross-Origin-Resource-Policy: same-origin`. `Permissions-Policy` turns off camera, microphone, geolocation, payment and USB. `Strict-Transport-Security` is added when the external URL is `https`; it has `includeSubDomains`, so every host below k9w's host name must then serve `https` too.
- API and auth responses are `Cache-Control: no-store`.
- Static files are sent with brotli or gzip compression; API responses are not compressed.
- Text from the cluster is shown with bidi and zero-width characters marked (tables, describe, YAML, logs, editor). A shell shows its output as a terminal does.
- Only resources discovery lists are read or written; the API server path verbs `watch` and `proxy` are refused as resource names, and a read must return the requested object, so Secret masking cannot be bypassed through another API path.
- Timeouts: 10 s for headers, 30 s to read a request, 60 s to write a response, 120 s idle; 30 s for an API call. Header size limit 32 KiB.
- Request bodies: 1 MiB, and 4 KiB on auth endpoints. Bodies that go through a port forward are streamed without this limit.
- WebSocket: one frame at most 68 KiB (64 KiB for the `ai` payload of an assistant turn, plus its envelope); the send queue is capped at 512 frames or 4 MiB, after which the client is dropped; table rows (a page of a list, the cached table sent to a new subscription, a change) go out in frames of at most 500 rows and about 512 KiB, each when the client has room, so rows that someone else can make large (a printer column of a resource they may write) do not end another viewer's connection; 12 subscriptions (log streams count and may go 20 past that, 32 in all: [ADR 0011](decisions/0011-aggregated-logs.md)) and 8 terminals (shells and debug sessions) per user over all their connections (`terminal-max-sessions`, 1 to 32; a connection may hold all of them); file transfers through a terminal of at most 20 MiB (`terminal-file-max-bytes`, 1 MiB to 1 GiB), 3 at once per user; terminal input of at most 32 KiB a frame (the page splits a paste); 16 connections per user and 256 per process; 64 watches per user and 512 per process, lingering ones included; `sub` messages limited to a burst of 50, then 10 per second per connection; a ping every 30 s. The watch budgets count watches, not bytes.
- Outside dev mode `--external-url` is required, and in-cluster mode refuses to start without it.
- Base path (docs/api.md D.1): the path of `--external-url`, segments of `[A-Za-z0-9._~-]`, no `.` or `..`, no `//`, no percent-encoding, query or fragment, at most 128 characters. Every route is under it; `GET <base>` redirects to `<base>/`; anything else outside it is `404`, except `/healthz` and `/readyz`. Under the base path a request whose path has an empty, `.` or `..` segment, or whose raw path does not start with the base path (an encoded `/` or letter), is `404`. The proxy must forward the full path; a proxy that strips the prefix gets `404 ... k9w is served under <base>/` on every request.

## Verify the image

Every image that [image.yml](../.github/workflows/image.yml) pushes (`:edge`, `:sha-…` and the version tags) is signed with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) using keyless signing. There is no long-lived key: the signature is bound to the GitHub OIDC identity of the workflow and the ref it ran on, and is recorded in the public Sigstore transparency log. The commands need cosign 3.x.

```sh
# A release: the identity names the tag.
cosign verify ghcr.io/quanblue/k9w:1.0.0 \
  --certificate-identity https://github.com/QuanBlue/k9w/.github/workflows/image.yml@refs/tags/v1.0.0 \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# edge: built from the default branch. The identity ends in the branch's name:
# refs/heads/master here, refs/heads/main in a fork that uses main.
cosign verify ghcr.io/quanblue/k9w:edge \
  --certificate-identity https://github.com/QuanBlue/k9w/.github/workflows/image.yml@refs/heads/master \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The output names the digest that was verified (`docker-manifest-digest`). Deploy that digest (`image.digest` in the chart), so that what runs is what you checked.

Each platform image also has its SPDX SBOM as a signed attestation, attached to the digest of the platform (not of the multi-arch index):

```sh
digest=$(docker buildx imagetools inspect --raw ghcr.io/quanblue/k9w:1.0.0 |
  jq -r '.manifests[] | select(.platform.os == "linux" and .platform.architecture == "amd64") | .digest')
cosign verify-attestation "ghcr.io/quanblue/k9w@$digest" --type spdxjson \
  --certificate-identity https://github.com/QuanBlue/k9w/.github/workflows/image.yml@refs/tags/v1.0.0 \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com >attestation.json
```

The build provenance (SLSA v1, written by BuildKit: the source commit, the build arguments and the base image digests) is attested the same way, per platform. With `$digest` as above:

```sh
cosign verify-attestation "ghcr.io/quanblue/k9w@$digest" --type slsaprovenance1 \
  --certificate-identity https://github.com/QuanBlue/k9w/.github/workflows/image.yml@refs/tags/v<version> \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com |
  jq -r '.payload | @base64d | fromjson | .predicate.buildDefinition'
```

Releases up to 0.1.0 have no attested provenance.

A valid signature says that this repository's image workflow built the image at that ref, after the tests of [ci.yml](../.github/workflows/ci.yml) and [e2e.yml](../.github/workflows/e2e.yml) passed on that commit. It says nothing about the quality of the source, and anyone who can push to the default branch or push a version tag can produce a signed image. The workflows that gate the publish are part of that source. Images pushed before signing was added have no signature.

## Verify the chart

Releases after 0.1.0 attach `k9w-<version>.tgz.sigstore.json` next to the chart: a keyless cosign signature made by [release.yml](../.github/workflows/release.yml) on the version tag. Download both files and verify before installing:

```sh
version=<version>   # without the v
gh release download "v$version" --repo QuanBlue/k9w --pattern 'k9w-*.tgz*'
cosign verify-blob "k9w-$version.tgz" --bundle "k9w-$version.tgz.sigstore.json" \
  --certificate-identity "https://github.com/QuanBlue/k9w/.github/workflows/release.yml@refs/tags/v$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com &&
  helm install k9w "k9w-$version.tgz" -n k9w --create-namespace -f values.yaml
```

The identity names `release.yml`, not `image.yml`. The signature covers the packaged chart only: pin the image it runs with `image.digest` after [verifying it](#verify-the-image).

The chart on GHCR (`oci://ghcr.io/quanblue/charts/k9w`) is the same file, pushed and signed by digest by [chart.yml](../.github/workflows/chart.yml):

```sh
cosign verify ghcr.io/quanblue/charts/k9w:<version> \
  --certificate-identity-regexp '^https://github.com/QuanBlue/k9w/\.github/workflows/chart\.yml@refs/(tags/v.*|heads/master)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Verify the program

Releases after 0.1.0 attach the `k9w` program as archives, an SPDX SBOM per platform (`k9w_<version>_<os>_<arch>.spdx.json`, the Go modules in the binary), `SHA256SUMS` over all of them, and `SHA256SUMS.sigstore.json`: a keyless cosign signature of the checksums made by [release.yml](../.github/workflows/release.yml) on the version tag. Verify the signature first, then the checksum of what you downloaded:

```sh
version=<version>   # without the v
gh release download "v$version" --repo QuanBlue/k9w --pattern 'k9w_*' --pattern 'SHA256SUMS*'
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-identity "https://github.com/QuanBlue/k9w/.github/workflows/release.yml@refs/tags/v$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com &&
  sha256sum -c SHA256SUMS
```

Each archive and SBOM also has SLSA build provenance, signed by GitHub for the same workflow and tag:

```sh
gh attestation verify "k9w_${version}_linux_amd64.tar.gz" --repo QuanBlue/k9w \
  --signer-workflow QuanBlue/k9w/.github/workflows/release.yml --source-ref "refs/tags/v$version"
```

The programs carry no Apple or Microsoft code signature. What a valid signature says, and does not say, is the same as for [the image](#verify-the-image).

## Backups

`k9w backup` and `k9w restore` ([ADR 0016](decisions/0016-backup-restore.md), [deploy.md](deploy.md#backup-and-restore)).

**Threat model.** A backup file holds **every key** k9w has (session sealing, CSRF, TOTP, integrity, AI and conversation keys) with the data they protect: password hashes, TOTP secrets, passkeys, recovery code hashes, API keys, remote cluster credentials, statistics, and the stored AI conversations when the admin included them. Whoever has the file **and** the passphrase can forge sessions of any account (also of a later installation restored from it), read every TOTP secret and API key and reach every remote cluster with k9w's credentials. Without the passphrase the file shows only its size and the argon2 parameters.

- **Stored AI conversations are opt-in** ([ADR 0019](decisions/0019-backup-conversations-opt-in.md)). They hold cluster data users read and what they asked, and a restore does not need them, so an export leaves them out unless the admin checks **Include stored AI conversations** (console), passes `--include-conversations` (CLI) or sets `backup.objectStorage.includeConversations` (scheduled). The server enforces the choice, the manifest records it (a backup that says it has none and holds a conversation shard is refused) and the audit line says `conversations=included` or `excluded`. A restore of a backup without them still replaces everything: the conversations stored at that time are deleted, and the preview says so. The safety backup of a restore always includes them, since it exists to undo that restore.
- **Encryption.** A random 256-bit file key encrypts the body with XChaCha20-Poly1305 in 1 MiB chunks (STREAM: the chunk counter and a last-chunk flag are in the nonce, the hash of the header is the additional data), so changed, reordered, dropped, repeated or cut chunks and a changed header are refused before anything is written. The file key is wrapped with a key derived from the passphrase (normalised to NFC) by argon2id (64 MiB, t=3, 4 lanes, random salt). The header is read before anything is authenticated, so a reader accepts at most 128 MiB, t=4, 8 lanes and one passphrase stanza: a crafted file cannot make the CLI or the server spend more.
- **Passphrase strength** is the protection. At least 16 characters, and 6 different ones for a new file (so `aaaaaaaaaaaaaaaa` or sixteen spaces are refused), are required; use a generated phrase of five or more random words, and keep it apart from the file (a password manager, not the same bucket or folder). There is no default and k9w stores it nowhere; a lost passphrase is a lost backup. argon2id makes each guess cost about 64 MiB and a fraction of a second, which slows an attacker but does not stop one against a weak phrase.
- **Integrity of the content.** A restore checks the user and settings MACs and opens every sealed credential, API key and conversation summary with the keys inside the backup: a file written by someone who knows the passphrase but changed a record without the keys is refused. Someone with the passphrase can of course make a valid backup of anything: the passphrase is as powerful as the keys.
- **A restore trusts the file completely.** The checks prove the file is whole and consistent with the keys it carries, not who made it: a crafted backup passes, and restoring it installs its session and integrity keys (its maker can then forge any session) and its cluster credentials. The CLI gives that to nobody who could not already write the Secrets; the admin console's import needs `k9w:super-admin`, a step-up made after the preview and the typed namespace. The keys hold an installation ID that the manifest records. The ID is public (the bucket's object metadata names it, and anyone can copy it into a file), so it proves nothing: the manifest also carries an origin MAC keyed from the integrity key, and the preview says a backup comes from this installation only when that MAC verifies with the current keys. A backup without one (an older k9w) or with one that does not verify gets the same warning as a backup of another installation. The manifest is read strictly like the file header: a field this k9w does not know is refused (`backup_invalid`), except in a manifest of a newer format, which is refused as newer. Restore only files you made or trust.
- **Restore = replace everything.** Every user record gets a new version above the current one (no clock is used) and a new session epoch, so every session ends, also when the session key did not change. While a restore writes, every replica answers `503` (lock in the keys Secret; each replica drops it 10 minutes after it first saw it), cuts its WebSocket streams, port forwards and assistant turns, drops unsaved conversations, and refuses every write to the restored stores until it has reloaded with the restored keys (a write sealed with the replaced keys never lands in the restored state). A replica that cannot read the keys pauses too, and one that cannot start with the restored state exits so that Kubernetes starts it again.
- **Safety backup.** Before writing (after the replicas had time to see the lock), the restore saves the current state as a backup with the same passphrase, mode `0600`, never over an existing file: in local mode in the data directory (next to `users.json`), from a kubeconfig in the current directory, in a pod on standard output (`--safety-out -`). It is as sensitive as any backup: delete it once the result is checked. It is marked as a safety backup; when it holds a damaged state, `k9w restore --force` restores it as it was (still authenticated; user records that do not verify stay refused, they are not re-signed). Only a safety backup can be forced.
- **Terminal.** What a file names (URL, namespace, cluster names, errors) is printed with control and text-direction characters escaped. A passphrase file other users can read is warned about.
- **Files** are created with mode `0600`. `--out -` and `--safety-out -` refuse a terminal.
- **Who.** Whoever runs the CLI already reads every key: exec into the pod, `get`/`update` on the `k9w-*` Secrets, or ownership of the data directory. The audit log records `backup_export` and `backup_restore` with the file's SHA-256, never the passphrase. In a pod the lines also go to the container log.
- **Admin console.** Export, import and restore (`/api/admin/backup/*`) need `k9w:super-admin`, the `Origin` and CSRF checks and a step-up in the last 5 minutes; the restore needs a step-up made **after** its preview and the typed namespace (`restore` in local mode). The backup is only decrypted after those checks. The upload is a stream: the passphrase field (at most 4 KiB) first, then the file, read straight into the decryption, at most **64 MiB** (the size of a large installation's Secrets with room; Kubernetes caps each Secret at 1 MiB) — the upload never touches the disk, and the decrypted backup stays in memory only. One export, decryption or restore at a time per process (argon2 takes up to 128 MiB), one checked backup per process (reserved before the upload is read), 5 exports and uploads a minute per admin. A checked backup is held under a random token that is **single-use**, expires after **10 minutes**, and is bound to the sign-in it was made in (a random login ID in the sealed session cookie: a step-up keeps it, another session or account gets `404`). The preview shows in red when the backup was not made by this installation, does not prove that it was (its origin MAC), or does not say, since a restore installs every key it carries. The safety backup is streamed to the browser before the first write, ending with its SHA-256 (and kept in the data directory in local mode); if it cannot be delivered, nothing is written. A flushed stream is all the server can know: behind a proxy that buffers responses, use the CLI ([ADR 0016](decisions/0016-backup-restore.md) f). A damaged safety backup cannot be restored from the console (`--force` is CLI only).
- **Reference values** in a backup are derived from the configuration without tokens, keys or file contents (a webhook URL keeps scheme, host and path). A restore shows them and never applies them.
- **Not protected.** A restore into another external URL leaves passkeys unusable (WebAuthn binds them to the origin); a backup made before an account was deleted brings it back on restore; and a backup brings back revoked API keys and cluster credentials that were still stored when it was made. Rotate such credentials at their source.

### Scheduled backups to object storage

This covers `backup.objectStorage` ([ADR 0017](decisions/0017-object-storage-backups.md) and [deploy.md](deploy.md#scheduled-backups-to-object-storage)). The backups hold everything a manual backup holds (see above). They are encrypted to age X25519 public keys instead of a passphrase.

- **Key custody.**
  - k9w holds only the **public** keys (`recipients`). It can write backups and cannot read them, not even its own. The identities (`AGE-SECRET-KEY-1…`) belong outside the cluster: an operator's password manager, a hardware-backed vault, or an offline copy.
  - An identity opens **every** backup made to its public key, past and future. Treat it like a root credential, and keep at least two (a lost identity is a lost backup history).
  - To retire an identity, remove its public key from `recipients`. New backups stop including it; old ones stay readable with it until they age out of `keep`, or until you delete them.
  - k9w stores no identity. The admin API receives one in the body of a preview or restore request, uses it for that request, and drops it. It is never written to disk, a Secret, the log or the audit log. Errors about it never quote it.
  - The browser that sends an identity holds it in memory (and in whatever the operator pasted it from). Prefer the CLI on a trusted machine for routine restores.
- **Bucket compromise (read).** An attacker who lists or downloads the bucket sees the object names (they contain the UTC time), their sizes, and the metadata k9w sets: version, file SHA-256, installation ID (public: it proves nothing) and the origin tag (an HMAC that only the installation can make). They learn nothing of the content without an identity. The format is age's design (X25519, HKDF-SHA256, ChaCha20-Poly1305) around ADR 0016's chunked XChaCha20-Poly1305 body, and the file key is random per backup.
- **Bucket compromise (write).**
  - An attacker who can write to the bucket can **delete** backups. Enable bucket versioning or Object Lock (compliance mode) so a deleted or overwritten object can be recovered. k9w itself never overwrites an object (`If-None-Match: *`), and its retention deletes only objects whose origin tag (`k9w-origin`, bound to the object's key and hash) it can verify, so planted objects cannot make it delete its own backups. The CLI's `k9w backup --to` sets the same tag, so its uploads with the default name under the prefix count toward `keep` like the scheduled ones ([0020](decisions/0020-backup-leftovers.md)).
  - Such an attacker can also **plant** a backup. It would be encrypted to the configured recipients (the public keys are public) and hold state of their choosing, including their own session and integrity keys and cluster credentials. A restore trusts the file (see above).
  - Defences against a planted backup:
    - The preview says a backup comes from this installation only when its origin MAC verifies with this installation's integrity key; the installation ID in the metadata and the manifest is public and is not a proof. Otherwise it warns, as for another installation.
    - The restore needs an admin's identity, `k9w:super-admin`, CSRF, the preview's single-use token (this login, 10 minutes) and a step-up made after the preview. In the CLI it needs write access to the `k9w-*` Secrets.
    - The restore refuses a file other than the one the preview showed (its SHA-256).

    Restore only backups whose name, time and hash match what the audit log (`backup_upload`, with the hash prefix) or the status recorded.
- **Storage credentials.**
  - The access key is mounted from a Secret as files and read for every request, so it is never in the environment. The credential types print as `redacted`. Error messages from the storage and from STS are bounded, have control characters escaped, and never contain the signature, the secret or the token. Tests check that the secret key appears in no log line or error.
  - With a web identity, k9w holds a projected token whose audience is STS only, and temporary credentials that last an hour. **Never give the token an audience the API server accepts** (`webIdentity.audience`): the STS endpoint receives the token, and one that is also an API server audience would work as the `k9w` ServiceAccount against the cluster. The chart and k9w itself (at start and before every exchange) refuse such a token ([deploy.md](deploy.md#object-storage-web-identity-audience)). The exchange refuses an STS endpoint that is not https, whatever sets it (configuration, chart or CLI flag), follows no redirect, and trusts the system roots plus the optional `stsCaConfigMap` / `--backup-s3-sts-ca-file`, never the storage's CA ([0020](decisions/0020-backup-leftovers.md)). The region is checked (`^[a-z0-9-]+$`) before it is put in a host name.
  - Grant the credentials the bucket prefix only: `ListBucket`, plus `GetObject`, `PutObject` and `DeleteObject` on `PREFIX*`. Do not grant `s3:*` or other buckets. A stolen key then reaches backups it cannot read.
  - With versioning, also deny `s3:DeleteObjectVersion` and `s3:PutBucketVersioning`.
- **Transport.** The endpoint is https by default, with the system roots or `caConfigMap`. Redirects are not followed, because a redirect could send a signed request elsewhere. An http endpoint must be allowed explicitly (`allowHTTP`): the requests are signed, so they cannot be altered undetected, but an observer sees object names and sizes. The backups stay encrypted either way.
- **Network.** The chart opens egress to the storage. When `networkPolicy.objectStorage.ports` is empty, the endpoint's port is used, so a rule is never rendered without a port (that would mean any port). With a web identity, it also opens 443 to STS. `networkPolicy.strict` refuses an empty `to` or `stsTo`.
- **Who can act.**
  - Status and listing need `k9w:super-admin`.
  - "Run now" needs `k9w:super-admin`, CSRF and a step-up within 5 minutes. A preview or restore from the bucket needs the same, and is limited to 5 previews a minute per admin and one at a time per server.
  - The CLI needs the storage credentials and, to restore, write access to the `k9w-*` Secrets or the data directory.
  - The audit log records `backup_upload` (trigger, size, hash prefix, deletions, or the error code), `backup_bucket_preview`, and `backup_restore` with `source=s3`.
- **One writer.** Each slot is claimed with a compare-and-swap in `k9w-activity`. The claim's 30-minute TTL is counted by each pod from when it first saw the claim, so a skewed clock cannot take over a running slot. Old backups are deleted only after the new upload succeeded, never the one just uploaded, and only objects named like scheduled backups directly under the prefix. Safety backups and other objects are never deleted.
- **Not protected.** A backup holds the state as it was at that time (see above). An attacker who controls both the bucket and an identity has everything. Missing backups are reported as a warning; the backups do not stop because of it.

## Replicas

The chart runs one replica by default. `replicaCount` 2 to 10 (`--replicas`, in a cluster only) runs several. What must hold for all of them is in Secrets of k9w's namespace, with `get` and `update` on exactly those names; there is no database and no leader ([ADR 0012](decisions/0012-replicas-and-audit-sink.md), [ADR 0015](decisions/0015-central-state.md)). One replica uses the same Secrets, so that state also survives its restarts. Setup: [deploy.md](deploy.md#replicas).

**Guarantees.** They hold on every replica while the API server answers normally and node clocks are synchronised.

| What | Applies on the other replicas |
|---|---|
| Logout of one session | Within 2 seconds |
| Logout-all, disabling or deleting an account, a new password, `reset-2fa`, a change of groups | Within 4 seconds |
| New log streams, subscriptions and shells after any of the above | Within 5 seconds. Sockets and streams already open are closed at once by the replica that handled the change, and by the others at their next check, within 60 seconds |
| Step-up | At once (it is in the cookie). The old cookie stops working as after a logout, and two replicas cannot both replace one session |
| Sign-in failures and waits | Within about 2 seconds: each replica writes its changes at most once a second and reads the others' when its copy is a second old. Unlocks are written at once. They survive restarts |
| Clusters and access tables changed in the console | Within about 5 seconds |
| Assistant settings and API keys changed in the console | Within about 5 seconds |
| Passkey challenges | Any replica finishes what another began, once |
| Port forwards | Any replica serves the link. Stopping it, logout and lost access cut it elsewhere within a few seconds |
| Statistics | One set of totals. What a replica counted is in them within about 30 seconds |
| Daily token limit of the assistant, and the pause after blocked messages | One count. Another replica's tokens are seen about 10 seconds late |

**When the shared state fails** the replicas refuse rather than guess.

| Cannot be read or written | Effect on a replica |
|---|---|
| Anything in `k9w-keys` | Three failed reads in a row (about 6 seconds; longer when the reads hang instead of failing) and the replica cannot see a restore's lock, so it behaves as if one held: every request but `/healthz` gets `503`, and sockets, port forwards and assistant turns are cut, until a read succeeds. This acts sooner than the 10 seconds of the next row |
| Revoked sessions (`k9w-keys`) | Its last copy is used for 10 seconds, then every signed-in request gets `503 auth_unavailable`. A revocation it has seen is not forgotten |
| Account records (`k9w-users`) | `503` once the cached record expires, as with one replica |
| Sign-in limits (`k9w-logins`) | Its last copy and its own failures are used for 30 seconds (failures are written later); then no password or code is checked (`503`) |
| Session activity (`k9w-activity`) | Open sockets of a session that was active on another replica may be closed as idle |
| Clusters (`k9w-clusters`) | After 15 seconds only `k9w:super-admin` gets into any cluster, until it can be read again |
| Assistant settings (`k9w-ai`) | The configuration in effect stays |
| Statistics (`k9w-stats`) | Counts stay in memory and are written later; the page says the totals may be out of date. A pod that dies without a shutdown loses up to 30 seconds of counts |
| Assistant usage (`k9w-ai-usage`) | Counts stay in memory and are written later. After a minute without a read, turns with a daily limit are refused (`busy`) |
| Port forwards (`k9w-portforwards`) | No forward is made or taken over (`503`); one already served goes on for 10 seconds |
| Assistant conversations (`k9w-conv-0` … `k9w-conv-15`) | A question to a conversation in that shard is refused (`busy`, "the stored conversations cannot be read"); a finished turn stays in memory and its save is retried every 5 seconds. A proposal in that shard cannot be confirmed |
| Passkey challenges (`k9w-challenges`) | Passkey steps answer `503 auth_unavailable`; TOTP and recovery codes work |
| UI preferences (`k9w-prefs`) | `GET` and `PUT /api/me/prefs` answer `503`; the browser keeps using its own copy |
| Right-sizing samples (`k9w-rightsizing`) | Samples stay in memory and are written later; nothing else is affected, also at start |
| A Secret above, or `k9w-users`/`k9w-keys`, at start | The pod does not start |

**Limits.** In a cluster, most of them only with several replicas:

- The limit per client address is in the memory of each replica: each allows `20 / replicas` attempts at once (rounded up, at least 4) and refills that many times slower. An address whose attempts reach the replicas evenly gets about the same as with one replica, at most 40 at once with 10. One that stays on a single replica (the Service's `ClientIP` affinity does that) gets that replica's share: the burst divided, and a refill `replicas` times slower than with one.
- Session activity is shared coarsely; it is written when the idle timeout is shorter than the absolute one, which is the default. The cookie carries the time of the last request to every replica; an open socket on another replica may be closed up to 90 seconds before the idle timeout would end it, not later.
- The table of sign-in limits holds 2,000 accounts, 1,000 names that are not accounts, 2,000 (name, address) pairs and 1,000 known devices, in every mode.
- Sign-in failures are written in batches, at most once a second per replica, whatever the rate of attempts: a flood costs about one Secret write a second per replica, not one per attempt. The price is a skew of about two seconds between replicas: a burst spread over n replicas can get up to n times the free failures (2) before every replica knows of the wait, and the wait then starts from the last failure. Attempts still being checked are counted per replica only.
- Assistant conversations and waiting proposals are stored in `k9w-conv-*`, so any replica continues a conversation and confirms a proposal; a proposal is marked used in its stored record before the write runs, so it is used once across replicas. A turn that is still running lives only on its pod (its WebSocket needs affinity): a pod that dies in it loses that turn. A finished turn is saved before the browser is told it is done (a save that fails is tried again every few seconds).
- A daily token limit can be passed by what turns running at the same time use in about 10 seconds. The limit of requests per minute is per replica: tabs on several replicas can each reach it.
- Limits on connections, watches and shells (also the per-user limit), the requests and connections of one port forward, the password hashing slot and the limit on connection tests per admin are per replica.
- Every replica monitors the clusters, so `cluster_down` and `cluster_up` appear once per replica in the audit log.
- "Sessions active now" and the highest number of sessions come from the shared activity table: a new session counts within about a second, one that ended by being idle may count up to about 90 seconds longer.
- The Audit page shows the events of the replica that answered. The full log is the pods' standard output, and the webhook.
- While a release grows from one replica to several, the old pod runs for a moment beside the new ones and does not see their sign-outs.
- `--replicas` (the chart sets it from `replicaCount`) must be the real number. Scaling the Deployment by hand or with an autoscaler does not update it: pods added to a release of one would not see each other's sign-outs or setting changes, would keep audit files apart and would not divide the per-replica limits.

Whoever can write `k9w-logins` can clear or add lockouts, whoever can write `k9w-activity` can keep idle sessions alive up to the absolute timeout, and whoever can write `k9w-stats` or `k9w-ai-usage` can change the statistics and reset token limits. None of them can create a session. They hold no session IDs: `k9w-activity` and the revoked-sessions list in `k9w-keys` are keyed by a one-way hash of the ID (`h:` and 24 characters). The release that introduced this reads the old keys too and writes only hashes; while old and new pods run side by side, a logout recorded by a new pod is not seen by an old one. These documents are not signed; a damaged one is replaced (a lockout document is also audited as `integrity_violation`). The records in `k9w-portforwards` and `k9w-challenges` are sealed with keys derived from `k9w-keys`: without those, nobody can make one, or change the user, session, target or lifetime of a forward. Someone who can write the Secret can delete records, or put back one they copied before it was removed; its expiry, the session and access checks, and the passkey's signature counter still apply. The conversations in `k9w-conv-*` are sealed with `conv-key` and bound to their id, owner and cluster: a writer can delete them, put back an older copy (a proposal used since could be confirmed once more by its owner until it expires, through every write check), or remove the deletion markers that keep a deleted account's conversations from coming back from another replica ([0014](decisions/0014-central-conversations.md)).

## Deployment constraints

**Uninstall.** `helm uninstall` deletes the state Secrets and the volumes the chart created through a `pre-delete` hook whose ServiceAccount may `patch` and `delete` those names only ([deploy.md](deploy.md#uninstall)). Whoever may uninstall the release may therefore destroy the state; whoever may create pods in the namespace could already do more. Deleted Secrets may live on in etcd snapshots and in backups.

**Memory.** Median idle RSS was 59.9 MiB in the [v0.16.3 benchmark](benchmark.md). At 20,000 simulated pods, five users with 50 viewers reached 319.9 MiB peak RSS. [Size the memory limit](deploy.md#memory) for concurrent workloads. A password login adds the 64 MiB argon2id hash for a moment, which is why only one hash runs at a time in the server; `k9w user` in the pod hashes too, so the chart's memory limit is 192Mi (in an earlier test, 128Mi was OOM-killed when the two overlapped).

**The assistant and memory.** A replica keeps at most 100 conversations of at most 1 MiB in memory, as a cache of the stored ones (in a cluster the Secrets `k9w-conv-0` … `k9w-conv-15`, in local mode the `conversations/` directory, in dev mode memory only). A restart loses only a turn that was running. Nothing is allocated for the assistant until someone uses it.

**The assistant and long conversations.** The whole history goes to the provider with every call, so a long conversation is a long cost and a long exposure of cluster data. Only the copy sent to the provider is reduced: old tool results are replaced by a stub (the latest 6 stay, `limits.keepToolResults`) and, when the request passes `limits.compactAt` percent (default 75) of the model's `contextTokens` (default 128000), the older turns are replaced by a summary that the same model writes. The summary call goes to the same provider the conversation already uses, with data the filter has seen, counts against the token limits, and its result passes the secret filter again and the check for the system prompt's marker; it is held in memory like the history, is not logged, and is shown to nobody but the model. Because the summary is the model's own text about cluster data, it is wrapped in the data delimiters when sent back: it is notes, never instructions. A compaction is audited as an `ai_turn` whose detail begins with `compact`.

**TLS.** k9w serves plain HTTP. Put it behind TLS and set `--trusted-proxies` to the proxy's addresses, or the client address used for rate limiting is the proxy's.

**etcd encryption at rest.** In-cluster, the user store is the Secret `k9w-users` and the keys are in `k9w-keys`. The users Secret holds password hashes, encrypted TOTP secrets and passkeys, and recovery code hashes. The keys Secret holds the application keys in plain form. Anyone who can read both can decrypt TOTP secrets and forge session cookies for existing accounts. `k9w-ai` and `k9w-clusters` hold API keys and remote cluster credentials, encrypted with keys from `k9w-keys`. In a cluster, `k9w-logins` holds failure counts and lockouts under keyed hashes of the names typed, `k9w-activity` session ids with the time they were last used, `k9w-stats` usage counts with user and model names, `k9w-ai-usage` tokens per user, `k9w-portforwards` user names, session ids and the target pods of forwards, `k9w-challenges` sealed passkey challenges, `k9w-prefs` the UI preferences of each account (keyed by a hash of the name, the name in the record), and `k9w-conv-0` … `k9w-conv-15` assistant conversations sealed with `conv-key` of `k9w-keys` (in plain form: owner, cluster, size and time of last use). Enable [encryption at rest](https://kubernetes.io/docs/tasks/administer-cluster/encrypt-data/) for Secrets in etcd, and restrict `get` on these Secrets to the k9w ServiceAccount and cluster administrators. In local mode the same data is in files with mode `0600`.

## Not implemented or not verified yet

Not implemented:

- Passwordless sign-in with a passkey, attestation or authenticator-model rules, and an admin view of one account's passkeys.
- OIDC. The authentication code sits behind an interface so it can be added, but nothing implements it.
- In-cluster mode, admin console: without a volume the Audit log keeps only the latest 5000 events in the pod's memory since it started (no history across restarts, and each replica shows its own; the full log is stdout); Security and Server are read-only, shown from the chart values; creating or deleting groups exists in local mode only.
- Assistant: exec for the assistant, and monitoring on its own. (Conversations are stored since [ADR 0014](decisions/0014-central-conversations.md); an administrator cannot read them.)
- Backups: signing of the backup file by its maker (a restore trusts the file, see [Backups](#backups)); a Lease or other lock outside the keys Secret; restoring a damaged safety backup from the admin console (CLI only).

Not verified:

- In-cluster mode on a managed Kubernetes service (EKS, GKE, AKS). The automated tests use kind; besides that it runs on a production cluster of the maintainer, which is use, not a test.
- Several replicas under load or during node failures, and the central Secrets near their size limits on a real API server (the limits are covered by unit tests only).
- A restore with several replicas on a real cluster under load (the lock, the pause and the reload are covered by unit tests and by restores into a kind namespace), and an admin-console import of a state near the 64 MiB limit with the chart's 192 MiB memory limit (the memory bounds are estimated from the code, not measured).
- Scheduled backups against AWS S3, Cloudflare R2 and GCS (MinIO and a fake server only), and the STS web identity (IRSA) on a real EKS cluster: the AWS signing is tested against the published vectors and the exchange against a fake STS.
- Behavior behind proxies other than Envoy Gateway, and `X-Forwarded-For` handling with several proxy hops.
- Write actions are tested in Chromium only.
- Passkeys are tested with a software authenticator (Go) and Chromium's virtual authenticator over `http://localhost`. Not tried: a real security key, phone or platform authenticator, other browsers, and an install behind HTTPS.
- The assistant has been tested against scripted model servers only. No test calls a real Anthropic or OpenAI-compatible service, the secret filter has not been measured on real logs, and the quality of its diagnoses has not been measured.
- Resource use of k9w with a large cluster; the figures above are from small runs.
- Several clusters against separate real clusters: the unit tests use a fake API server, and the e2e suite adds the same kind cluster a second time.
- No independent review or penetration test.

## Security check

The report combines endpoint observations, image data, configuration and access findings. It gives administrators a remediation list and coverage gaps. Public exposure is inferred from cluster configuration. k9w sends its fixed, read-only endpoint checks from inside the primary cluster or through the remote Kubernetes API service proxy. The checks use addresses returned by Kubernetes, carry no workload credentials, follow no redirects, and keep only the matched fingerprint, status and path. The k9w scanner account does not list Secrets. See [ADR 0033](decisions/0033-security-check.md).

The report may reveal attack surfaces and is limited to super-admins and the selected cluster's cluster admins. k9w filters protected namespace findings and references for cluster admins and omits counts it cannot compute within their scope. Manual scans, acceptance and feature changes require a super-admin with a recent second factor. Writes to the console use the same origin and CSRF checks as other writes. Audit events record the cluster, outcome and counts. Finding text, probe answers and acceptance reasons stay out of the audit log.

The reports and acceptance reasons are gzip-compressed, sealed with a key derived from the shared conversation key, and included in encrypted backups. The Secret also holds an expiring scan lease acquired by compare-and-swap. Individual scans have a ten-minute deadline. The report keeps a finding open when a coverage gap affects it because absence in that scan does not verify the fix.

Alert deliveries can disclose the severity, category and object name to the recipients of a configured route. The first scan delivers a count. Later alerts link to the k9w report and omit endpoint paths and CVE ids.

The assistant receives one authorized finding as delimited data for an explanation. The instruction asks for the risk, remediation and safe verification. The explanation turn has no tools. Ordinary questions still pass through the existing guard and policy, including follow-ups in the same conversation. The model provider sees the finding data supplied for the explanation.
