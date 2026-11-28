# Security

This page describes what w9s protects, who it protects it from, and how each control works, as the code does it today. A list of what is not implemented or not verified is at the end. To report a vulnerability, see [SECURITY.md](../SECURITY.md).

w9s can read Secrets and open shells in a cluster. The design rules are: safe defaults, Kubernetes RBAC as the only authorization layer, and no cluster data served without either dev mode or a login.

## Status

| Mode | State |
|---|---|
| Dev mode (`--dev-kubeconfig`) | Works. No login. Loopback only. For building and trying the UI |
| Local mode (`--kubeconfig`, `--users-file`) | Works. Login, TOTP, impersonation, shell. For development and testing. See [local-mode.md](local-mode.md) |
| In-cluster mode (ServiceAccount, accounts in Secrets) | Installed with the Helm chart (`deploy/helm/w9s`) on kind behind Envoy Gateway over HTTPS by `hack/kind-install-e2e.sh`: login, TOTP enrolment, `w9s user` in the pod, sub paths, uninstall and reinstall keeping accounts. Not run on a production cluster |

Verified so far: unit tests, an end-to-end run in Chromium against a kind cluster in dev and local mode (`hack/e2e`), and a kind-tagged impersonation test. Nothing here has had an independent security review.

## Threat model

### Assets

- Access to the cluster as each user, including Secret contents and shells in containers.
- Account credentials: password hashes, TOTP secrets, recovery codes.
- The three application keys: TOTP encryption, session sealing, CSRF.
- Session cookies.
- The kubeconfig or ServiceAccount credential that w9s uses to impersonate.
- The audit log.

### Actors

| Actor | Can |
|---|---|
| Unauthenticated network client | Reach the login endpoints and the static files |
| Authenticated user | Do what the RBAC of `w9s:<name>` and their groups allows, within the features the server enables |
| Malicious web page in a user's browser | Make the browser send requests, open WebSockets, try DNS rebinding |
| Another application on the same host, when w9s runs under a sub path | Run script in w9s's origin, if that application has an XSS bug or is hostile; see [Sub path and a shared origin](#sub-path-and-a-shared-origin) |
| Operator with `kubectl exec` into the w9s pod | Run `w9s user ...` and read the pod's Secrets, if RBAC allows |
| Someone who can read the w9s namespace's Secrets | Read the user records and the keys |
| Someone who gets code execution inside w9s | Use the impersonation permission |
| A user inside a container they opened a shell in | Do what that container allows |

### Trust boundaries

1. Browser to w9s: plain HTTP from w9s's point of view. TLS is expected to end in front of it, at an ingress or proxy. The `Origin` and `Host` headers and the cookie are the checks.
2. w9s to the API server: authenticated with the kubeconfig or ServiceAccount credential, then each request impersonates a user. The API server's RBAC decides.
3. w9s to its user store: a file (local mode) or two Secrets (in-cluster).
4. w9s to containers: shells go through the API server's exec endpoint, as the impersonated user.

### Threats and mitigations

| Threat | Mitigation | Remaining risk |
|---|---|---|
| Password guessing | argon2id (64 MiB, 3 passes, 2 lanes), 12-character minimum, per-address and per-username rate limits, progressive lockout | Lockout is keyed by the typed username, so someone who knows a name can keep that account locked (denial of service) |
| Username enumeration | Same `401 invalid_credentials` for unknown and wrong; an argon2 verification runs for unknown names too | Response timing under load is not measured |
| Stolen password | TOTP is required by default; recovery codes are single use | A user who loses authenticator and recovery codes needs an operator |
| TOTP replay | The accepted time step is stored with the account; the same or an earlier step is refused | None known |
| Stolen session cookie | `HttpOnly`, `Secure`, `SameSite=Strict`, `__Host-` prefix (`__Secure-` with `Path=<base>` under a sub path); idle and absolute timeouts; logout-all; sessions end when the account is disabled, deleted or regrouped | A copied cookie works from another machine until it ends |
| CSRF | `SameSite=Strict`, a per-session token in `X-CSRF-Token` on every non-GET request, and an exact `Origin` check before a session exists | None known |
| Cross-site WebSocket hijacking | The `/ws` upgrade needs the session cookie and an `Origin` that exactly equals the external URL | None known |
| DNS rebinding | `Host` must be the listen address or the external host; otherwise `421 invalid_host`. Dev mode also demands a loopback external URL | `/healthz` and `/readyz` skip the check, and reveal nothing beyond up or down |
| Privilege escalation through impersonation | `w9s:` prefix, colon-free names, group allowlist, `system:` groups refused, fail-closed transport guard. See [Impersonation](#impersonation) | RBAC cannot restrict user names; see below |
| Reading Secrets in the UI | Secret values are masked on the server in YAML, JSON and describe; lists do not request object bodies. RBAC still decides whether a user can read a Secret at all | Only core `v1` Secrets are masked; see [Secret masking](#secret-masking) |
| Shell abuse | Off by default; needs a TOTP step-up; the page asks before running a shell opened by a link, reload or history step; per-connection limit; idle timeout; audit entries; RBAC for `pods/exec` | A user who may open a shell can run anything the container allows |
| XSS | `script-src 'self'`, no inline script, no `eval`, no CDN; frame and object embedding denied | `style-src` allows inline styles, which xterm.js needs |
| Clickjacking | `frame-ancestors 'none'`, `X-Frame-Options: DENY` | None known |
| Slow or oversized requests | Header, read and write timeouts; 1 MiB body limit (4 KiB for auth); WebSocket frame limit; bounded send queue | No global connection limit |
| Slow WebSocket client | The send queue is capped; a client that falls behind is disconnected. Log and shell streams pause instead | None known |
| Memory exhaustion by logins | One password hash at a time, a short queue, then `429` | Peak memory during a login rises by the 64 MiB hash |
| Audit tampering or loss | Lines go to standard output only; w9s cannot rewrite them | A failing sink is ignored by design; ship stdout to a store the w9s operator cannot edit |
| Theft of user data from the store | Passwords hashed, TOTP secrets encrypted, recovery codes hashed | Whoever reads both the users and the keys can decrypt TOTP secrets |
| Script from another application on a shared host (sub path) | None in w9s: the browser treats all paths of one origin as one site. Use a dedicated host | Full: such script uses the w9s API with the user's session; see below |
| Path confusion under a sub path (`..`, `//`, encoded `/` or `.`, prefix without a segment boundary) | Non-canonical paths under the base path and anything outside it are `404` before routing; the base path itself is validated at start | None known |

### Sub path and a shared origin

w9s can be served under a path of a host that other applications also use
(`https://admin.example.com/w9s`, [ADR 0004](decisions/0004-base-path.md)). The browser's
security boundary is the **origin** (scheme, host, port), not the path. Every application on
`admin.example.com` is the same origin as w9s, so script running in any of them (an XSS bug
there, a compromised or hostile application) can:

- call the w9s API with the user's session and read every answer, including the CSRF token
  from `GET <base>/api/me`, and then send writes, step-ups and logouts;
- open `<base>/ws`, which passes the `Origin` check because the origin is the same, and read
  streams or drive a shell after a step-up.

`HttpOnly`, the cookie `Path`, `SameSite=Strict`, the CSRF token and the `Origin` check do
not stop same-origin script. The cookie path keeps two w9s instances on one host from
sharing a session, and that is all it does. The e2e check for two instances on one host
confirms both halves: separate sessions, and a page of one instance reading the other's
`/api/me` with the other's cookie.

Use a dedicated host (`https://w9s.example.com`) when shells, Secret reveal or write actions
are enabled, or when the other applications on the shared host are not trusted as much as
w9s itself.

### Out of scope

- A compromised browser, or malware on the user's machine.
- A malicious cluster administrator, or anyone who can already act as `w9s:<name>` through other means.
- A compromised API server, or etcd read without encryption at rest.
- Denial of service by a client that holds many connections.
- Supply-chain attacks on dependencies beyond what CI checks today.
- Confidentiality of what containers write to their logs and environment. w9s shows it as the cluster returns it.
- Multi-tenant isolation between w9s users beyond what RBAC gives them.
- Logging in with something other than a local account (no OIDC, no WebAuthn).

## Authentication

Accounts are local. Each has a username, a random id, an argon2id password hash, groups, an optional TOTP secret, recovery code hashes, a session epoch and a disabled flag.

- **Passwords.** At least 12 characters, at most 256 bytes, valid UTF-8, no control characters. argon2id with 64 MiB memory, 3 passes and 2 threads; the salt is random. Parameters are read from the stored hash with upper limits, so a damaged record cannot exhaust memory. If the configured parameters change, a hash is rewritten at the next successful login.
- **Timing.** An unknown, disabled or malformed account still costs one verification against a dummy hash.
- **Login.** `POST /api/auth/login` with username and password. The answer says what comes next: `totp`, `enroll_totp` or `done`.
- **TOTP.** 6 digits, 30-second step, SHA-1, one step of drift in either direction. The time step of an accepted code is stored in the account in the same atomic update that accepts it, so two parallel requests cannot both succeed with one code. The secret is encrypted with AES-256-GCM, with the username as additional data, so a ciphertext copied into another account does not decrypt.
- **Enrollment.** The server makes a 160-bit secret and returns it with an `otpauth://` URL, which the browser turns into a QR code. The secret travels in the sealed session cookie until confirmed. Confirmation stores it and returns 10 recovery codes of 100 bits each. Someone who already has a full session (possible when the account has no TOTP) must also give the current password, under the same rate limit and lockout as a login, and confirming ends the account's other sessions.
- **Recovery codes.** Shown once. Stored as SHA-256 over the username and the code. A code is removed in an atomic update when used. A recovery-code login is not a step-up.
- **Require 2FA.** On by default. With `--require-2fa=false`, accounts without TOTP sign in with the password only.
- **Account store.** Updates are compare-and-swap on a version (the file's counter, or the Secret's `resourceVersion`), so the server and the CLI do not overwrite each other. Group names are checked when an account is created and again at every login and request.
- **User CLI.** `w9s user add|list|passwd|disable|enable|reset-2fa|delete`. Passwords come from stdin only. `passwd`, `disable` and `reset-2fa` raise the session epoch, which ends the user's sessions.

## Sessions

The session is a cookie named `__Host-w9s`: `HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/`, no `Domain`. Under a base path (`--external-url https://admin.example.com/a/w9s`) it is `__Secure-w9s` with `Path=/a/w9s` and the same flags, because a `__Host-` cookie must have `Path=/`; logout clears the same name and path. Its content is sealed with XChaCha20-Poly1305, so the browser can neither read nor change it. Under a base path the sealing also binds the cookie name and path, so a cookie of one instance does not open in another that shares the keys. It holds the session id, username, account id, session epoch, issue time, last-seen time, last step-up time and, during enrollment, the pending TOTP secret.

- **Stages.** A cookie issued after the password step authenticates only the next step (TOTP or enrollment) and expires after 10 minutes. Only a cookie from a completed login authenticates API requests. A new session id is created at each stage and at each step-up.
- **Timeouts.** Idle 30 minutes and absolute 12 hours by default, both configurable (absolute at most 30 days, idle at least 1 minute and not above the absolute value). The cookie is re-issued with a fresh last-seen time at most once a minute.
- **Account id.** Every account gets a random id when it is created, and a cookie matches only the account with that id. A cookie of a deleted account therefore stays useless after the name is created again. Accounts created by earlier versions have no id until they are re-created; if you add an account to the store by hand, give it a unique random `id`.
- **Cacheable responses.** The cookie is set or cleared only on `/api/` responses (always `Cache-Control: no-store`) and the WebSocket upgrade, never on static files, so a shared cache cannot store a session. Loading static files therefore does not move the cookie's last-seen time.
- **Epoch.** Every request compares the cookie's epoch with the account's. Disabling, deleting or changing the password, `reset-2fa` and logout-all end all sessions of the account. The account record is cached for 5 seconds, so a change made by the CLI takes effect within that window and at once when made through the server.
- **CSRF token.** An HMAC of the session id under the CSRF key, so nothing is stored per session. `GET /api/me` returns it.
- **WebSocket.** The upgrade needs the session. The server re-checks the session every 60 seconds and closes the socket with status 1008 ("session ended") after logout, logout-all, a disabled, deleted or regrouped account, or either timeout. A session can therefore keep a socket for up to a minute after it ends.
- **Activity.** Only HTTP requests that carry the cookie count as activity for the idle timeout. Requests the page sends by itself (marked `X-W9s-Background`: the session check before a reconnect, the containers view's live re-reads) and the `/ws` upgrade do not. WebSocket traffic does not, so a tab that only streams logs and sends nothing else ends at the idle timeout. While the user is active (keys, pointer, terminal typing), the page sends `GET /api/me` at most once a minute, and nothing while idle.
- **Single-session logout is in memory.** Logging out one session adds its id to a table in memory until the cookie would have expired. That table does not survive a restart, so a logged-out cookie works again after the process restarts until it expires on its own. The same holds for a session that a step-up replaced: after a restart its old cookie works again until it expires, without the later step-up. Logout-all raises the stored epoch, survives restarts, and has no such gap. If the table fills with revoked ids, logout falls back to raising the epoch.
- **Key rotation.** A second sealing key, `session-key-previous`, lets old cookies be opened while new ones use the new key.

## CSRF and the Origin check

- Every `/api` request, reads included, is refused with `403 invalid_origin` if its `Origin` header differs from the external origin or its `Sec-Fetch-Site` header is neither `same-origin` nor `none`. Both headers are optional here. The Vite dev server also grants no CORS access (`cors: false`).
- Every non-GET `/api/*` request outside `/api/auth/` needs a valid `X-CSRF-Token`, or the answer is `403 csrf_failed`.
- `login`, `totp` and `totp/enroll` run before a session exists, so they cannot carry a token. They need an `Origin` header exactly equal to the external URL, or the answer is `403 invalid_origin`. A missing header is refused on these three.
- `stepup`, `logout` and `logout-all` need the CSRF token. If an `Origin` header is present it must also match.
- Auth POSTs must be `application/json`, at most 4 KiB, with no unknown fields.
- The `/ws` upgrade is rejected unless `Origin` exactly matches the external URL. This is not optional. Under `make dev` the server is started with `--external-url http://localhost:5173`, so the socket opened through the Vite proxy passes the same check.
- The `Host` header must be the listen address or the external URL's host.

## Rate limiting and lockout

All of this state is in memory.

| Control | Default |
|---|---|
| Per client address | 20 attempts at once, then one more every 3 seconds. IPv6 addresses share a bucket per /64 |
| Per username | 10 attempts at once, then one more every 30 seconds |
| Lockout | After 5 failures a name is locked for 1 minute; each further failure doubles it, up to 15 minutes |
| Forgetting failures | After 24 hours without a failure |
| Reset | A complete login (password and second factor) clears the name's failures. A password alone does not, so a stolen password does not give unlimited TOTP guesses |
| Table size | 10,000 client addresses, and 10,000 names that are not accounts. A full table never refuses a new name: it drops the unlocked entry with the fewest failures (least recently used first), or the lockout ending soonest |
| Existing accounts | Their failures and lockouts are kept apart (one entry per account), so attempts on other names cannot remove them |
| Parallel attempts | Attempts still being checked count toward the lockout: no more are admitted than the failures left before it, and one at a time after it |

Wrong passwords, wrong TOTP codes, wrong recovery codes and wrong step-up codes all count. Throttled requests get `429 rate_limited` with `Retry-After`. The same answer is used when too many logins wait for the hashing slot (one hash at a time, up to four waiting, five seconds).

The client address is the socket peer, unless the peer is inside `--trusted-proxies`, in which case `X-Forwarded-For` is read from the right and the first untrusted address is used. Entries to the left of it are written by the client and ignored. A trusted range of `/0` is refused.

Names that are not accounts are limited in the same way, so the answers do not say which names exist. The one limit of this: someone who can push 10,000 other names, each with at least as many failures, through the table could then see whether a name's failure count survived. At the per-address rate that takes many addresses.

## Step-up

The shell, every write and every Secret reveal require a TOTP verification within the last 15 minutes. A code entered at login or at enrollment counts; `POST /api/auth/stepup` renews it; a recovery code does not. Without it the answer is `401 stepup_required`, and the page opens a dialog, opens a new WebSocket and retries.

Only the cookie of the request proves a step-up. A successful one replaces the session: a new id, cookie and CSRF token, with the old id revoked and the absolute timeout unchanged. Another copy of the old cookie gains nothing and stops working. A WebSocket opened earlier cannot be told apart from one opened with such a copy, so it never gains the step-up and is closed at its next re-check; shells running in other tabs end with it. The check runs on the server for every `exec` request, so an expired step-up does not apply. Dev mode has no step-up; the feature flag alone decides.

For writes and reveal the check runs on every HTTP request, after the feature flag and before any Kubernetes call. The page opens the same dialog and retries the request once.

## Write actions

Endpoints (docs/api.md D.2): `PUT /api/object/...` (server-side apply, field manager `w9s`), `DELETE /api/object/...`, `POST /api/scale/...`, `POST /api/restart/...`, and `GET /api/object/...?reveal=true` for Secrets. Every one passes the same gates, in this order, and stops at the first refusal:

1. Method and CSRF token (`403 csrf_failed`), and the Origin check.
2. Feature flag: `--read-only=false` for writes, `--feature-secret-reveal` for reveal (`403 feature_disabled`).
3. Step-up outside dev mode (`401 stepup_required`).
4. Kubernetes RBAC, through impersonation. A 403 from the API server is passed through as it is.

Each attempt writes one audit line, refusals included. Request checks:

- Apply: at most 1 MiB of YAML, one document, a mapping. `apiVersion`, `kind`, `metadata.name` and `metadata.namespace` must match the URL (`400 mismatch`). `metadata.managedFields` and `metadata.resourceVersion` are dropped before the apply; field ownership still detects concurrent changes, and a conflict is `409 apply_conflict` unless the user confirms `?force=true`. YAML of a Secret that still contains `********` is refused (`400 masked_values`) so a masked copy cannot overwrite the real data. The response is masked like any other read.
- Delete uses background propagation. Kill is `?force=true`, which requires a grace period of 0.
- Scale goes through the `scale` subresource only, so only resources that advertise one can be scaled (`400 not_scalable`). Replicas are 0 to 2^31-1.
- Restart is a patch of `kubectl.kubernetes.io/restartedAt` on deployments, statefulsets and daemonsets only (`400 not_restartable`).

The page asks before every write: delete and kill need the object name typed, restart needs a confirmation, a force apply needs its own confirmation. These are for the user's benefit; the server does not rely on them.

### Helm releases

A Helm release lives in Secrets (`sh.helm.release.v1.*`), so everything about it follows Secret rules (docs/api.md appendix E, ADR 0007):

- **Values are secrets.** A release's values often hold passwords and tokens. `GET /api/helm/.../values` passes the reveal gates: `--feature-secret-reveal`, step-up outside dev mode, RBAC. It answers with `Cache-Control: no-store`, is audited as `helm_values` with the release name only, and is never logged. The page needs a key press for each view (`v` on the list; `Enter` or a link shows a prompt first) and drops the values when you leave.
- **Manifests are masked.** Objects of kind Secret in a release manifest have their values replaced by `********` on the server. Everything else in a manifest is shown as stored, and notes are shown as rendered; a chart that prints a password in its notes or puts one in a ConfigMap shows it.
- **No payload leaves the server unrendered.** The Secret payload is decoded on the server; the list, history, manifest and notes endpoints never return Secret data or values.
- **Rollback and uninstall** need `--read-only=false`, step-up outside dev mode, and RBAC through impersonation (`update`/`patch` on the release's resources and `create`, `update`, `delete` on Secrets). Each attempt writes one audit line (`helm_rollback`, `helm_uninstall`), refusals included. Uninstall needs the release name typed. Hooks are not run.
- **Users need access to Secrets.** w9s reads releases with the user's identity. A user who cannot `list` and `get` Secrets in a namespace sees an error naming the Secrets there, not an empty list. The `view` ClusterRole does not include Secrets. The Helm chart's ClusterRole for w9s itself is unchanged.

## Impersonation

For every request made for a user, w9s impersonates `w9s:<username>` and one group header per group of the account. Authorization is Kubernetes RBAC.

Rules, in code:

- The `w9s:` prefix is a constant. Usernames are 1 to 64 characters of `a-z`, `0-9`, `-`, `_`, `.`, so they contain no colon and cannot collide with `system:...` or a ServiceAccount name.
- Groups must be in the allowlist (default `w9s:viewer`, `w9s:editor`, `w9s:admin`, changed with `--groups`). The allowlist is checked when the account is created, at login, on every request in the auth layer, and again when the Kubernetes client is built. A configured allowlist containing a `system:` name is refused at startup, and a stored record with one is refused at request time. The `system:` check ignores case.
- Impersonating `system:masters`, any `system:*` group or a ServiceAccount is therefore not possible through w9s. Unit tests cover these cases.
- A transport guard checks every outgoing request of a user client: exactly one `Impersonate-User` equal to the expected value, the expected `Impersonate-Group` headers, and no `Impersonate-Uid` or `Impersonate-Extra-*`. Otherwise the request is not sent and fails with an error, so a bug cannot send a request with w9s's own credentials. This includes the exec transport.
- A dev-mode factory refuses user identities and an impersonating factory refuses the dev identity. A kubeconfig that already impersonates someone is refused.
- Watches and clients are keyed by identity. A watch opened for one user never feeds another.
- The server's own credentials are used only for `/readyz` and `/version`.

### What Kubernetes does not do

**Kubernetes cannot restrict impersonated usernames by prefix.** RBAC can name allowed users with `resourceNames`, but the set of w9s users is open-ended, so a ClusterRole cannot say "only names starting with `w9s:`". The `w9s:` prefix that w9s adds in code, and which cannot be configured away, is therefore the real control for users. Groups are different: they can be pinned with `resourceNames`, and are limited that way as well as in code.

**The API server adds `system:authenticated` to every impersonated user.** This was checked against a kind cluster:

```
kubectl auth whoami --as w9s:alice --as-group w9s:viewer
```

reports the groups `[w9s:viewer system:authenticated]`. Anything bound to `system:authenticated`, by Kubernetes defaults, by add-ons or by you, applies to every w9s user whatever their `w9s:` group. Do not bind permissions to `system:authenticated` that you would not give every w9s user.

Consequence of the first point: if someone gets code execution in w9s, the credential it holds can impersonate any user name, including names that RBAC binds directly as `User` subjects. Groups stay limited to the allowlist. Do not grant significant rights to user subjects whose names someone could impersonate, and keep the w9s credential well protected.

## Secret masking

For `v1` Secrets, the object endpoint and the describe endpoint replace every value in `data` and `stringData` with `********` and remove the `kubectl.kubernetes.io/last-applied-configuration` annotation. This happens on the server, so the values are never sent to the browser. `metadata.managedFields` is removed from every object. Lists use the API server's table columns and ask for object metadata only, so list rows carry no Secret data. w9s keeps no copy of any object.

Not covered:

- Only core `v1` Secrets are masked. ConfigMaps, and literal values in a pod's `env`, are shown as they are.
- Container logs and shells show whatever the container prints or holds.
- The mask hides values from the page. Whether a user may read Secrets is decided by RBAC, and a user who can `get` them can read them in other ways, for instance with a shell.

### Reveal

With `--feature-secret-reveal`, `GET /api/object/_/v1/secrets/<ns>/<name>?reveal=true` returns the Secret with its real `data` (base64, as stored), without `managedFields` and without the last-applied annotation. It passes the write gates above (CSRF token, flag, step-up, RBAC `get`), answers with `Cache-Control: no-store`, and is audited as `secret_reveal` with the Secret's name only. The page asks for an explicit key press for each Secret (`x` to decode, `e` to edit, `Enter` when arriving by a link), keeps the values only while the view is open, and never stores them. Values are not written to any log; the e2e suite greps the server output for the test values.

## Feature flags

Defaults are the safe values. A disabled feature is refused by the backend.

| Flag | Default | Behavior today |
|---|---|---|
| `readOnly` | `true` | On: every write is `403 feature_disabled`, audited as `feature_denied`. `--read-only=false` enables edit, delete, kill, scale and restart, each behind step-up and RBAC |
| `exec` (`--feature-exec`) | `false` | Off: `err` frame with code 403 and reason `feature_disabled`, and an audit entry. On: needs step-up outside dev mode |
| `secretReveal` | `false` | Off: `?reveal=true` is `403 feature_disabled` and Secrets stay masked everywhere. On: reveal and editing Secrets, behind step-up and RBAC |
| `portForward` | `false` | `--feature-port-forward` stops startup; not implemented |

The startup log names every risky feature that is on (`risky features enabled: ...`), and the dev banner lists them. The exec and write gates run before any other work on the request. The page also avoids sending a request it knows will be refused, but the page is not what enforces it.

## Audit log

One JSON object per line on standard output, with exactly these fields: `time`, `user`, `sourceIP`, `action`, `resource`, `namespace`, `name`, `outcome`. Outcomes are `success`, `failure`, `denied` and `unknown` (a write was sent and may or may not have been applied). Operational logs are separate, on standard error.

The writer has no free-text field. Actions and outcomes are fixed values, the address is a parsed IP, and the text fields accept only characters found in usernames and Kubernetes names; anything else is written as `<invalid>`. The object name is the exception: RBAC names are free in form, so every name a request can act on is kept (any UTF-8 up to 253 bytes without spaces, ASCII controls, `/`, `%` or `\`), and characters that do not print, such as C1 controls and bidirectional formatting, are written as `\u` escapes. A password, code, cookie, token or Secret value has no place to go. For a failed login the user is recorded only if the account exists, so a password typed into the username box is not logged.

Written today:

| Action | When |
|---|---|
| `login`, `totp_verify`, `totp_enroll`, `recovery_code`, `stepup` | Each attempt, with outcome |
| `lockout` | A lockout starts |
| `logout`, `logout_all` | Successful logout |
| `exec_start`, `exec_end` | A shell opens and closes, with outcomes such as `started`, `exited`, `idle_timeout`, `disconnected` |
| `feature_denied` | A shell, a write or a reveal was requested while disabled; the resource field is `<group/version/resource>/<verb>` |
| `helm_values`, `helm_rollback`, `helm_uninstall` | Same outcomes as the write actions, for Helm releases: resource `helm.w9s.io/v1/helm`, name the release |
| `apply`, `delete`, `scale`, `restart`, `secret_reveal` | Each attempt: `success`; `denied` for a CSRF, step-up or RBAC refusal; `unknown` when a sent write got no clear answer; `failure` for anything else (bad request, conflict, not found). Kill is recorded as `delete` |
| `user_add`, `user_list`, `user_passwd`, `user_disable`, `user_enable`, `user_reset_2fa`, `user_delete` | CLI actions; the user field is empty because the actor is whoever ran the command |

Defined for later and not emitted yet: `port_forward`. The YAML of an edit and the values of a Secret are never logged.

Not recorded: reads (listing, describe, YAML, logs), what is typed in a shell, the container name and the exit code of a shell. The API server's own audit log, if enabled, records requests under the impersonated identity.

On SIGTERM or interrupt w9s refuses new WebSocket connections, closes the open ones and waits up to 35 s for shells to end and for writes already sent to be answered, so that their audit lines are written. The Deployment allows 45 s (`terminationGracePeriodSeconds`). A second signal, or a killed process, can still lose lines.

Writes to the audit sink are not retried and their errors are ignored, so a broken sink does not stop w9s. Collect standard output somewhere the w9s operator cannot edit.

## HTTP hardening

- Response headers on every response: `Content-Security-Policy` (`default-src 'self'`, `script-src 'self'`, `style-src 'self' 'unsafe-inline'`, `connect-src` the origin and its WebSocket form, `object-src 'none'`, `base-uri` exactly `<origin><base>/` (the `<base href>` the server puts in `index.html`), `form-action 'self'`, `frame-ancestors 'none'`), `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`, `Cross-Origin-Opener-Policy: same-origin`, `Cross-Origin-Resource-Policy: same-origin`. `Strict-Transport-Security` is added when the external URL is `https`.
- API and auth responses are `Cache-Control: no-store`.
- Only resources discovery lists are read or written; the API server path verbs `watch` and `proxy` are refused as resource names, and a read must return the requested object, so Secret masking cannot be bypassed through another API path.
- Timeouts: 10 s for headers, 30 s to read a request, 60 s to write a response, 120 s idle; 30 s for an API call. Header size limit 32 KiB.
- Request bodies: 1 MiB, and 4 KiB on auth endpoints.
- WebSocket: one frame at most 64 KiB; the send queue is capped at 512 frames or 4 MiB, after which the client is dropped; 8 subscriptions (logs count) and 2 shells per connection; 16 connections per user and 256 per process; 64 watches per user and 512 per process, lingering ones included; `sub` messages limited to a burst of 50, then 10 per second per connection; a ping every 30 s. The watch budgets count watches, not bytes.
- Outside dev mode `--external-url` is required, and in-cluster mode refuses to start without it.
- Base path (docs/api.md D.1): the path of `--external-url`, segments of `[A-Za-z0-9._~-]`, no `.` or `..`, no `//`, no percent-encoding, query or fragment, at most 128 characters. Every route is under it; `GET <base>` redirects to `<base>/`; anything else outside it is `404`, except `/healthz` and `/readyz`. Under the base path a request whose path has an empty, `.` or `..` segment, or whose raw path does not start with the base path (an encoded `/` or letter), is `404`. The proxy must forward the full path; a proxy that strips the prefix gets `404 ... w9s is served under <base>/` on every request.

## Deployment constraints

**One replica.** Rate limits, lockouts, the table of logged-out and replaced sessions and per-session activity are in the memory of one process. Several replicas would each hold part of that state: a lockout would apply on one pod only, a logout on another pod would not be seen. The Deployment is meant to be one replica with the `Recreate` strategy.

**Memory.** Idle RSS is about 14 to 15 MB. During a login it peaks around 82 to 86 MB because argon2id uses 64 MiB, which is why only one hash runs at a time; `w9s user` in the pod hashes too, so the chart's memory limit is 192Mi (128Mi was OOM-killed when the two overlapped). The initial JavaScript is 44.9 KB gzipped and the binary 16.7 MB.

**TLS.** w9s serves plain HTTP. Put it behind TLS and set `--trusted-proxies` to the proxy's addresses, or the client address used for rate limiting is the proxy's.

**etcd encryption at rest.** In-cluster, the user store is the Secret `w9s-users` and the keys are in `w9s-keys`. The users Secret holds password hashes, encrypted TOTP secrets and recovery code hashes. The keys Secret holds the TOTP key, session key and CSRF key in plain form. Anyone who can read both can decrypt TOTP secrets and forge session cookies for existing accounts. Enable [encryption at rest](https://kubernetes.io/docs/tasks/administer-cluster/encrypt-data/) for Secrets in etcd, and restrict `get` on these two Secrets to the w9s ServiceAccount. In local mode the same data is in two files with mode `0600`.

## Not implemented or not verified yet

Not implemented:

- Port forward.
- WebAuthn.
- OIDC. The authentication code sits behind an interface so it can be added, but nothing implements it.
- Image signing, SBOM, and publishing (milestone M4).

Not verified:

- In-cluster mode has run in a real pod on kind only (see the table at the top), not on a production cluster or a managed Kubernetes service.
- Behavior behind proxies other than Envoy Gateway, and `X-Forwarded-For` handling with several proxy hops.
- Write actions are tested in Chromium only.
- Resource use of w9s with a large cluster; the figures above are from small runs.
- No independent review or penetration test.
