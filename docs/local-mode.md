# Local mode

Local mode runs w9s on your workstation with a real login: local accounts, TOTP, and every Kubernetes request made as the logged-in user through impersonation. It exists to develop and test the login, the impersonation rules and the shell against a cluster such as kind.

**This mode is for development and testing.** In-cluster deployment, with the user store in Secrets and a Helm chart, is not built yet. The `deploy/` directories are empty. Do not put local mode on a shared host or a network you do not control.

## Dev mode and local mode

| | Dev mode | Local mode |
|---|---|---|
| Start with | `serve --dev-kubeconfig` | `serve --kubeconfig=PATH --users-file=PATH --external-url URL` |
| Login | None | Password, then TOTP |
| Who talks to the cluster | The kubeconfig identity, for everyone | Each user, by impersonation (`w9s:<name>`) |
| Listens on | `127.0.0.1` only; other addresses are refused | Any address you give (`--listen`); default `127.0.0.1:8080` |
| External URL | Optional; defaults to the listen address, must be loopback | Required |
| Shell | `--feature-exec` is enough | `--feature-exec` and a TOTP step-up in the last 15 minutes |
| Accounts | None | A JSON file, plus a keys file next to it |
| `/api/me` reports | `mode: "dev"`, user `dev` | `mode: "local"`, the account name and groups |

Dev mode acts with your own kubeconfig credentials, often a cluster admin. Anyone who can reach its port is you. Local mode exists so you can see what a restricted user sees.

## Requirements

- A built binary: `make build` produces `bin/w9s`. The examples below assume it is on your `PATH` as `w9s`.
- A cluster you can reach with a kubeconfig, and RBAC that lets that kubeconfig's identity impersonate (see [RBAC](#rbac-the-kubeconfig-identity-needs)).

## Create a user

```sh
mkdir -p ~/.config/w9s
w9s user add alice --group w9s:admin --users-file ~/.config/w9s/users.json
```

The password is read from standard input and is never taken from a flag or an environment variable. On a terminal you are asked twice without echo. When stdin is a pipe, the first line is the password:

```sh
read -rs PW && printf '%s\n' "$PW" | w9s user add alice --group w9s:admin --users-file ~/.config/w9s/users.json
```

Rules:

- Usernames are 1 to 64 characters of `a-z`, `0-9`, `-`, `_` and `.`, starting and ending with a letter or digit. Upper case is not accepted; login lower-cases what you type.
- Passwords need at least 12 characters, at most 256 bytes, valid UTF-8, no control characters.
- `--group` is required and may be repeated. Each group must be in the allowlist, which is `w9s:viewer`, `w9s:editor` and `w9s:admin` unless you changed it with `--groups` (or `W9S_GROUPS`) on `serve`. If you change the allowlist, set the same `W9S_GROUPS` when you run `w9s user`, so both check the same list. Any group starting with `system:` is refused.
- The directory of the users file must exist.

`W9S_USERS_FILE` can stand in for `--users-file` in `w9s user` commands.

### Where the files are

| File | Content |
|---|---|
| The path you give as `--users-file`, for example `users.json` | One record per account: argon2id password hash, groups, encrypted TOTP secret, hashed recovery codes, session epoch, disabled flag |
| `users.keys.json` (the users file name without `.json`, plus `.keys.json`) | The TOTP encryption key, the session sealing key and the CSRF key, 32 random bytes each. Created on the first `serve` |
| `users.json.lock` | A lock file; the CLI and the server take it when writing, so neither loses the other's changes |

Both JSON files are written with mode `0600` through a temporary file and a rename. w9s refuses to read a file that is accessible to group or others and tells you to `chmod 600`. Treat the users file as a credential store and the keys file as a secret: whoever holds both can read TOTP secrets and forge session cookies for existing accounts.

Do not delete or replace the keys file while accounts have TOTP enrolled. The TOTP secrets cannot be decrypted without the old key; every such user would then need `w9s user reset-2fa`. The session key can be rotated without logging everyone out by renaming `session-key` to `session-key-previous` in the keys file and removing `session-key`; a new one is generated on the next start. This is the behaviour of the code; it has no CLI command.

## Start the server

```sh
w9s serve \
  --kubeconfig ~/.kube/config --context kind-w9s \
  --users-file ~/.config/w9s/users.json \
  --external-url http://localhost:8080
```

Then open `http://localhost:8080`.

- `--external-url` is required. It must be `https`, or `http` for a loopback host (`localhost`, `127.0.0.1`, `::1`). The session cookie is always `Secure` and `__Host-` prefixed (`__Secure-` under a base path); browsers accept that over plain HTTP only for loopback. w9s itself serves plain HTTP, so any non-loopback use needs a TLS-terminating proxy in front and `--trusted-proxies`. That setup is outside what this mode is for.
- `--external-url` may carry a base path: `--external-url http://localhost:8080/a/w9s` serves the app at `http://localhost:8080/a/w9s/` and nothing else (outside it every path is `404`, except `/healthz` and `/readyz`). The cookie is then `__Secure-w9s` with `Path=/a/w9s`. Dev mode accepts a base path too, with the same loopback rules. See [api.md](api.md) D.1 and, before sharing a host with other applications, [security.md](security.md#sub-path-and-a-shared-origin).
- Open w9s with exactly the host in `--external-url`. A request whose `Host` differs (for example `127.0.0.1` when the URL says `localhost`) is answered `421 invalid_host`. The login and WebSocket also require an `Origin` equal to the external URL.
- `--context` picks a kubeconfig context; without it the current context is used. If the kubeconfig already impersonates someone (`as:`), w9s refuses to start.
- `--require-2fa` defaults to true. With `--require-2fa=false` a user without TOTP can sign in with the password alone, and cannot pass a step-up, so the shell stays out of reach for that user.
- Session timeouts: `--session-idle-timeout` (default 30 minutes) and `--session-absolute-timeout` (default 12 hours).
- At start, w9s reads the users file. If it holds no accounts it logs a warning telling you to create one.
- Audit lines are written to standard output as JSON. Operational logs go to standard error.

Every flag has a `W9S_*` environment variable; run `w9s serve -h` for the list. Flags win over the environment.

These are refused at startup because the build cannot provide them: `--read-only=false`, `--feature-secret-reveal` and `--feature-port-forward`.

## First login

1. Enter the username and password.
2. If the account has no TOTP yet and `--require-2fa` is on, w9s shows a QR code and the secret. Add it to an authenticator app (6 digits, 30-second step, SHA-1), then enter the current code. The QR code is generated in the browser; the secret is also printed so you can type it.
3. w9s shows 10 recovery codes once, in the form `xxxxx-xxxxx-xxxxx-xxxxx`. Copy them somewhere safe, tick "I saved my recovery codes" and continue. They are stored only as hashes and cannot be shown again.
4. You are in. Completing enrollment counts as a step-up.

If you were already signed in without TOTP (for example, `--require-2fa` was switched on during your session), the enrollment screen also asks for your password, and confirming it ends your other sessions.

Later logins ask for the password and then a TOTP code. A code that has been used, or any older one, is refused. If the authenticator is lost, a recovery code works once. A recovery-code login does not count as a step-up, so the shell will ask for a TOTP code.

If the authenticator is lost and the recovery codes are gone, an operator runs `w9s user reset-2fa <name>`; the user enrolls again at the next login and gets new recovery codes.

Wrong passwords and codes are rate limited, and repeated failures lock the account name for a growing time; see [security.md](security.md#rate-limiting-and-lockout).

## Other `w9s user` commands

All take `--users-file` (or `W9S_USERS_FILE`). A running server notices changes within about 5 seconds, or at once for changes made through the server itself.

| Command | Effect |
|---|---|
| `w9s user list` | Name, groups, TOTP yes/no, number of recovery codes left, status |
| `w9s user passwd <name>` | New password from stdin; ends the user's existing sessions |
| `w9s user disable <name>` | Blocks login and ends existing sessions |
| `w9s user enable <name>` | Allows login again |
| `w9s user reset-2fa <name>` | Removes TOTP and recovery codes; ends existing sessions |
| `w9s user delete <name>` | Deletes the account |

Each command writes one audit line (to standard error for the CLI). Passwords and hashes are never printed.

## RBAC the kubeconfig identity needs

In local mode the kubeconfig's own identity makes the requests that impersonate your users. It needs the `impersonate` verb on `users`, and on the groups you allow. If you use a cluster-admin kubeconfig, as on a kind cluster, it can already do this. For a narrower identity:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: w9s-impersonator
rules:
- apiGroups: [""]
  resources: ["users"]
  verbs: ["impersonate"]
- apiGroups: [""]
  resources: ["groups"]
  verbs: ["impersonate"]
  resourceNames: ["w9s:viewer", "w9s:editor", "w9s:admin"]
```

Bind it to the user or ServiceAccount in your kubeconfig with a ClusterRoleBinding.

Kubernetes cannot limit impersonated user names by prefix, so the `users` rule above allows any name. The `w9s:` prefix is enforced by w9s in code, not by RBAC. Read [security.md](security.md) for what that means.

The kubeconfig identity also reads `/readyz` and `/version` with its own credentials; nothing else is read as itself.

### Permissions for your users

What a user may do comes only from RBAC bound to `w9s:<name>` or to the groups. Example bindings that map the three default groups to the built-in roles:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: w9s-viewer
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: view
subjects:
- apiGroup: rbac.authorization.k8s.io
  kind: Group
  name: w9s:viewer
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: w9s-editor
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: edit
subjects:
- apiGroup: rbac.authorization.k8s.io
  kind: Group
  name: w9s:editor
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: w9s-admin
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: cluster-admin
subjects:
- apiGroup: rbac.authorization.k8s.io
  kind: Group
  name: w9s:admin
```

The `cluster-admin` binding is for a throwaway test cluster. Pick roles that fit your own cluster.

Notes from the end-to-end tests, which bind `w9s:viewer` to `view`:

- A viewer sees `403` inside the list frame for Secrets, because `view` does not include them. The error is the API server's, passed through.
- The e2e fixtures add a separate ClusterRole so the viewer can list nodes; `view` alone did not do that there.
- A viewer's shell is refused with `403` for `pods/exec`, shown in the shell view. Opening a shell needs `create` on `pods/exec`.

A group that is not in the allowlist is refused even if RBAC would allow it. An account whose record holds such a group gets "Access denied" after login.

## Enable the shell

Add `--feature-exec` (or `W9S_FEATURE_EXEC=true`):

```sh
w9s serve --kubeconfig ... --users-file ... --external-url http://localhost:8080 --feature-exec
```

The step-up rule:

- The shell needs a TOTP verification within the last 15 minutes.
- A TOTP code entered at login or at enrollment counts. A recovery code does not.
- If the last verification is older, w9s opens a "Verify it's you" dialog. After a valid code, w9s renews the session, reconnects and opens the shell. Shells open in other tabs of the same browser session end.
- An account without TOTP (possible only with `--require-2fa=false`) cannot pass the step-up.
- The check runs on the server when the shell is requested. The page cannot skip it.

Other limits: 2 shells at once per browser tab, and a shell with no input for 15 minutes is closed (`--exec-idle-timeout`). What the shell may do in the container depends on RBAC for `pods/exec`, and the container's own user. Shell start and end are written to the audit log; what is typed is not.

Run with `--feature-exec` only on clusters you are willing to give that power.

## Enable the AI assistant

Add `--feature-ai` (or `W9S_FEATURE_AI=true`) and `--ai-config PATH` (or `W9S_AI_CONFIG`). The file names the model providers, their models and keys; the README has an Anthropic example and a local OpenAI-compatible one:

```sh
w9s ai check --ai-config ai.yaml
w9s serve --kubeconfig ... --users-file ... --external-url http://localhost:8080 --feature-ai --ai-config ai.yaml
```

`--feature-ai` without `--ai-config`, or a bad file, stops startup. In local mode only users whose groups are in `allowedGroups` (default `w9s:editor` and `w9s:admin`) may use the assistant; a `w9s:viewer` sees no assistant. Cluster data the user can read goes to the provider in the file. The assistant cannot write; a proposal can be confirmed only with `--read-only=false`, after a TOTP step-up. See [security.md](security.md#ai-assistant).

## Reset and clean up

To start over, stop the server and delete the users file, the keys file and the lock file. Sessions held by browsers stop working, because their key is gone.

## Not covered

In-cluster mode, the Helm chart, and running `w9s user` inside a pod (where it reads the `w9s-users` Secret) have not been run in a real pod yet. See the status list in [security.md](security.md#not-implemented-or-not-verified-yet).
