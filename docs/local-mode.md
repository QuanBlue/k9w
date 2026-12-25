# Local mode

Local mode runs k9w on your workstation with a real login: local accounts with two-factor sign-in (TOTP or a passkey), and every Kubernetes request made as the logged-in user through impersonation. It is the way to try the login, the impersonation rules, the shell, writes and the admin console against a cluster such as kind.

**This mode is meant for development, testing and your own machine.** For a shared deployment inside a cluster, with accounts in Secrets, use the Helm chart ([deploy.md](deploy.md)). k9w itself serves plain HTTP: do not put local mode on a shared host or a network you do not control.

## Dev mode and local mode

| | Dev mode | Local mode |
|---|---|---|
| Start with | `serve --dev-kubeconfig` | `serve --kubeconfig=PATH --users-file=PATH --external-url URL` |
| Login | None | Password, then a TOTP code or a passkey |
| Who talks to the cluster | The kubeconfig identity, for everyone | The user `k9w:install:local`, by impersonation, with the groups of each account |
| Listens on | `127.0.0.1` only; other addresses are refused | Any address you give (`--listen`); default `127.0.0.1:8080` |
| External URL | Optional; defaults to the listen address, must be loopback | Required |
| Shell | `--feature-exec` is enough | `--feature-exec` and a two-factor step-up in the last 15 minutes |
| Accounts | None | A JSON file, plus a keys file next to it |
| `/api/me` reports | `mode: "dev"`, user `dev` | `mode: "local"`, the account name and groups |

Dev mode acts with your own kubeconfig credentials, often a cluster admin. Anyone who can reach its port is you. Local mode exists so you can see what a restricted user sees.

## Requirements

- A built binary: `make build` produces `bin/k9w`. The examples below assume it is on your `PATH` as `k9w`.
- A cluster you can reach with a kubeconfig, and RBAC that lets that kubeconfig's identity impersonate (see [RBAC](#rbac-the-kubeconfig-identity-needs)).

## Create a user

```sh
mkdir -p ~/.config/k9w
k9w user add alice --group k9w:super-admin --users-file ~/.config/k9w/users.json
```

This prints a one-time enrollment link for `http://localhost:8080` (change it with `--url` or `K9W_EXTERNAL_URL`). Open it once the server runs: you choose the password there, then set up the second factor. The link works once, for 72 hours; `k9w user link alice` makes a new one. Without `--password`, a password piped to `add` is refused (pass `--password`), but `add` never waits on its input: stdin is read only when it is a file, or a pipe that has data within 200 ms; a terminal, `/dev/null` or a pipe nobody writes to (an ssh session, a CI step) is not read.

For scripts, `--password` reads the password from standard input instead; it is never taken from a flag value or an environment variable. On a terminal you are asked twice without echo. When stdin is a pipe, the first line is the password:

```sh
read -rs PW && printf '%s\n' "$PW" | k9w user add alice --group k9w:super-admin --password --users-file ~/.config/k9w/users.json
```

Rules:

- Usernames are 1 to 64 characters of `a-z`, `0-9`, `-`, `_` and `.`, starting and ending with a letter or digit. Upper case is not accepted; login lower-cases what you type.
- Passwords need at least 12 characters, at most 256 bytes, valid UTF-8, no control characters. Common or very simple passwords, and passwords containing the username, are refused.
- `--group` is required and may be repeated. Each group must be in the allowlist, which is `k9w:viewer`, `k9w:editor` and `k9w:super-admin` (`k9w:admin` before; the old name is still accepted and stored as the new one, with a note, and `k9w:app-admin` is dropped) unless you changed it with `--groups` (or `K9W_GROUPS`) on `serve`. If you change the allowlist, set the same `K9W_GROUPS` when you run `k9w user`, so both check the same list. Any group starting with `system:` is refused.
- The directory of the users file must exist.

`K9W_USERS_FILE` can stand in for `--users-file` in `k9w user` commands.

### Where the files are

| File | Content |
|---|---|
| The path you give as `--users-file`, for example `users.json` | One record per account: argon2id password hash, groups, encrypted TOTP secret, encrypted passkeys, hashed recovery codes, session epoch, disabled flag |
| `users.keys.json` (the users file name without `.json`, plus `.keys.json`) | The application keys, 32 random bytes each: TOTP and passkey encryption, session sealing, CSRF, record integrity, stored assistant API keys (`ai-key`) and stored conversations (`conv-key`). Also the installation ID, the list of signed-out sessions and, while a restore writes, its lock. Created on the first `serve` |
| `users.json.lock` | A lock file; the CLI and the server take it when writing, so neither loses the other's changes |
| `settings.json.lock` | The lock file of `settings.json` (created at its first write); the server's writes and a restore take it, so a restore is not overwritten by a restart in progress |

The same directory later gets `audit.jsonl` (a copy of the audit log, rotated to `audit.jsonl.1` above 10 MiB) and, when you use the features, `ai.json`, `clusters.json` (the remote clusters an admin adds), `settings.json` (settings saved in the console), `stats.json` (the counts and durations behind the Statistics section, written every 30 seconds and at shutdown, 90 days, no text) and `ai-usage.json` (the assistant's tokens per user and day, so a daily limit holds over a restart), `prefs.json` (each account's UI preferences: theme, line wrap, panel sizes), `conversations/` (the assistant's conversations, see below) and `backup-schedule.json` (the state of [scheduled backups](#scheduled-backups-to-object-storage), when they are on). `k9w restore` also leaves `k9w-safety-<time>.k9wb` there.

Everything else a cluster keeps in Secrets is in memory in local mode and starts over when the server restarts: failed sign-ins and lockouts, session activity, port forwards and passkey challenges. There is one process, so no [replicas](deploy.md#replicas).

The users and keys files are written with mode `0600` through a temporary file and a rename. k9w refuses to read a file that is accessible to group or others and tells you to `chmod 600`. Treat the users file as a credential store and the keys file as a secret: whoever holds both can read TOTP secrets and forge session cookies for existing accounts.

Do not delete or replace the keys file while accounts have TOTP or passkeys enrolled. Neither can be decrypted without the old key; every such user would then need `k9w user reset-2fa`. The session key can be rotated without logging everyone out by renaming `session-key` to `session-key-previous` in the keys file and removing `session-key`; a new one is generated on the next start. This is the behaviour of the code; it has no CLI command.

## Start the server

```sh
k9w serve \
  --kubeconfig ~/.kube/config --context kind-k9w \
  --users-file ~/.config/k9w/users.json \
  --external-url http://localhost:8080
```

Then open `http://localhost:8080`.

- `--external-url` is required. It must be `https`, or `http` for a loopback host (`localhost`, `127.0.0.1`, `::1`). The session cookie is always `Secure` and `__Host-` prefixed (`__Secure-` under a base path); Chromium and Firefox accept that over plain HTTP only for loopback; **WebKit (Safari) does not accept it over `http://` at all**, not even for `localhost`, so signing in there needs `https` (a TLS proxy, below); k9w says so on the sign-in screen and does not drop `Secure`. k9w itself serves plain HTTP, so any non-loopback use needs a TLS-terminating proxy in front and `--trusted-proxies`. That setup is outside what this mode is for.
- `--external-url` may carry a base path: `--external-url http://localhost:8080/a/k9w` serves the app at `http://localhost:8080/a/k9w/` and nothing else (outside it every path is `404`, except `/healthz` and `/readyz`). The cookie is then `__Secure-k9w` with `Path=/a/k9w`. Dev mode accepts a base path too, with the same loopback rules. See [api.md](api.md) D.1 and, before sharing a host with other applications, [security.md](security.md#sub-path-and-a-shared-origin).
- Open k9w with exactly the host in `--external-url`. A request whose `Host` differs (for example `127.0.0.1` when the URL says `localhost`) is answered `421 invalid_host`. The login and WebSocket also require an `Origin` equal to the external URL.
- `--context` picks a kubeconfig context; without it the current context is used. If the kubeconfig already impersonates someone (`as:`), k9w refuses to start.
- A second factor is mandatory: TOTP or a passkey. `--require-2fa=false` (or `K9W_REQUIRE_2FA=false`) is refused at start. `--totp-issuer` (default `k9w`) is the name an authenticator shows.
- **Passkeys need a host name.** Use `--external-url http://localhost:8080` (or an HTTPS host name) and open exactly that. With an IP address, such as the default `http://127.0.0.1:8080`, passkeys are off and the sign-in screen and `:passkeys` say why. A passkey belongs to the host name it was made for: after a change of host name it is listed as not usable and no longer counts; k9w warns at start and in the Users section.
- Session timeouts: `--session-idle-timeout` (default 30 minutes, never above the absolute one) and `--session-absolute-timeout` (default and maximum 12 hours). `:sessions` lists where you are signed in.
- At start, k9w reads the users file. If it holds no accounts it logs a warning telling you to create one.
- Audit lines are written to standard output as JSON, and also to `audit.jsonl` next to the users file, which the admin console shows. Operational logs go to standard error.

Every flag has a `K9W_*` environment variable; run `k9w serve -h` for the list. Flags win over the environment.

k9w starts read-only: edit, delete, scale, restart and Helm rollback and uninstall need `--read-only=false`, and revealing Secret values needs `--feature-secret-reveal`. Port forwarding needs `--feature-port-forward`: `shift-f` on a pod or Service then makes an HTTP link under your external URL, such as `http://localhost:8080/_pf/<token>/` (read [what the link gives away](security.md#port-forwarding)).

## First login

0. A new account: open its enrollment link and choose a password. Then go on at step 3.
1. Enter the username and password.
2. If the password is a temporary one (`k9w user add --password --temporary` or `passwd --temporary`), k9w asks for a new password first ("Choose a new password").
3. If the account has no second factor yet, k9w shows a QR code and the secret. Add it to an authenticator app (6 digits, 30-second step, SHA-1), then enter the current code. The QR code is generated in the browser; the secret is also printed so you can type it. Where passkeys work, "Use a passkey instead" offers one: name it, press `<Create passkey>` and follow the browser.
4. k9w shows 10 recovery codes once, in the form `xxxxx-xxxxx-xxxxx-xxxxx`. Copy them somewhere safe, tick "I saved my recovery codes" and continue. They are stored only as hashes and cannot be shown again.
5. You are in. Completing enrollment counts as a step-up.

If you were already signed in without a second factor (an account that predates the requirement), the enrollment screen also asks for your password, and confirming it ends your other sessions.

Later logins ask for the password and then the second factor: your passkey if you have one that works here, with a link to the authenticator code when you also have TOTP. A code that has been used, or any older one, is refused. If the authenticator or the passkey is lost, a recovery code works once. A recovery-code login does not count as a step-up, so the shell will ask for a code or a passkey.

Signed-in users manage passkeys with `:passkeys`: add, rename, delete (each needs a verification from the last 5 minutes), at most 10. An account that started with a passkey cannot add TOTP later.

If every second factor is lost, an operator runs `k9w user reset-2fa <name>`; the user enrolls again at the next login and gets new recovery codes. A recovery code alone signs in but cannot add a new factor, because it is not a step-up.

Wrong passwords and codes make the next attempts from that address wait (1, 5, then 30 minutes from the third failure), and a browser that signed in with a second factor is remembered for 90 days and keeps signing in while someone else guesses. The counts are kept in `logins.json` next to the users file; see [security.md](security.md#rate-limiting-and-lockout).

## Other `k9w user` commands

All take `--users-file` (or `K9W_USERS_FILE`). A running server notices changes within about 5 seconds, or at once for changes made through the server itself.

| Command | Effect |
|---|---|
| `k9w user list` | Name, groups, TOTP yes/no, number of passkeys, number of recovery codes left, status |
| `k9w user link <name> [--url URL]` | Replaces the password with a new one-time enrollment link; ends the user's sessions and clears the sign-in waits |
| `k9w user passwd <name> [--temporary]` | New password from stdin; ends the user's sessions and clears the sign-in waits. `--temporary` (also with `add --password`) makes the user choose a new password at the next login |
| `k9w user disable <name>` | Blocks login and ends existing sessions |
| `k9w user enable <name>` | Allows login again |
| `k9w user unlock <name>` | Clears the sign-in waits of the name, from every address and device (also the `u` key in the admin console's Users section) |
| `k9w user reset-2fa <name>` | Removes TOTP, passkeys and recovery codes; ends existing sessions; clears the sign-in waits |
| `k9w user delete <name>` | Deletes the account, its stored conversations and its rows in the access tables of the clusters (`clusters.json`), so that an account created later under the same name does not inherit them. A running server keeps the tables it loaded until it restarts; delete accounts in the console to avoid that. If the tables cannot be written, the command says so and what to do |

Each command writes one audit line (to standard error for the CLI). Passwords and hashes are never printed.

## RBAC the kubeconfig identity needs

In local mode the kubeconfig's own identity makes the requests that impersonate your users. It needs the `impersonate` verb on the user `k9w:install:local` (another `--install-name` changes the name), on the user extra `k9w.io/user`, and on the groups the access tables give. If you use a cluster-admin kubeconfig, as on a kind cluster, it can already do this. For a narrower identity:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: k9w-impersonator
rules:
- apiGroups: [""]
  resources: ["users"]
  verbs: ["impersonate"]
  resourceNames: ["k9w:install:local"]
- apiGroups: ["authentication.k8s.io"]
  resources: ["userextras/k9w.io/user"]
  verbs: ["impersonate"]
- apiGroups: [""]
  resources: ["groups"]
  verbs: ["impersonate"]
  resourceNames: ["k9w:viewer", "k9w:editor", "k9w:admin", "k9w:cluster-admin"]
```

With [access tables](#who-may-use-a-cluster) that name namespaces, the role groups `k9w:ns:<namespace>:<role>` must be in `resourceNames` too. The manifest the console generates for the primary cluster (`y` on the `default` row in Admin > Clusters) lists them; a cluster-admin kubeconfig needs nothing.

Bind it to the user or ServiceAccount in your kubeconfig with a ClusterRoleBinding.

The account's own name travels only in the extra, so the API server's audit log shows it as `user.extra["k9w.io/user"]`. See [security.md](security.md#impersonation).

With its own credentials, not impersonating anyone, k9w uses the kubeconfig identity for `/readyz` and `/version`, and for the role bindings behind [group management](#managing-groups-from-the-console).

### Permissions for your users

What a user may do comes only from RBAC bound to the groups the [access table](#who-may-use-a-cluster) gives the account; a binding whose subject is a `User` `k9w:<name>` has no effect. Example bindings that map the three default groups to the built-in roles:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: k9w-viewer
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: view
subjects:
- apiGroup: rbac.authorization.k8s.io
  kind: Group
  name: k9w:viewer
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: k9w-editor
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: edit
subjects:
- apiGroup: rbac.authorization.k8s.io
  kind: Group
  name: k9w:editor
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: k9w-admin
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: cluster-admin
subjects:
- apiGroup: rbac.authorization.k8s.io
  kind: Group
  name: k9w:admin
```

The `cluster-admin` binding is for a throwaway test cluster. Pick roles that fit your own cluster.

Notes from the end-to-end tests, which bind `k9w:viewer` to `view`:

- A viewer sees `403` inside the list frame for Secrets, because `view` does not include them. The error is the API server's, passed through.
- The e2e fixtures add a separate ClusterRole so the viewer can list nodes; `view` alone did not do that there.
- A viewer's shell is refused with `403` for `pods/exec`, shown in the shell view. Opening a shell needs `create` on `pods/exec`.

A group that is not in the allowlist is refused even if RBAC would allow it. An account whose record holds such a group gets "Access denied" after login.

## Enable the shell

Add `--feature-exec` (or `K9W_FEATURE_EXEC=true`):

```sh
k9w serve --kubeconfig ... --users-file ... --external-url http://localhost:8080 --feature-exec
```

The step-up rule:

- The shell needs a TOTP code or a passkey within the last 15 minutes.
- One given at login or at enrollment counts. A recovery code does not.
- If the last verification is older, k9w opens a "Verify it's you" dialog. After a valid code or passkey, k9w renews the session, reconnects and opens the shell. Shells open in other tabs of the same browser session end.
- The check runs on the server when the shell is requested. The page cannot skip it.

Other limits: 8 terminals (shells and debug sessions) at once per user (`--terminal-max-sessions`); a shell with no input for 15 minutes is closed (`--exec-idle-timeout`), and every shell after 4 hours (`--exec-max-lifetime`). What the shell may do in the container depends on RBAC for `pods/exec`, and the container's own user. Shell start and end and log reads are written to the audit log; what is typed or printed is not.

Run with `--feature-exec` only on clusters you are willing to give that power.

### Managing groups from the console

The admin console can create and delete groups (`:users`, then `g`): k9w creates the `ClusterRoleBinding` or `RoleBinding`s of the group with the kubeconfig identity, and the allowlist changes without a restart (API: B.9 in [api.md](api.md)). So that identity also needs to create, delete and list `clusterrolebindings` and `rolebindings`, and `bind` on the `ClusterRole`s it hands out (`view`, `k9w-edit`, `admin`, `cluster-admin`). The role "edit" of the form is the Secret-free `k9w-edit` (the one of the generated manifest), which k9w creates when it is missing, so that identity also needs `create` on `clusterroles` the first time (assess-1 authz-10). The usual kubeconfig (cluster-admin) has this. For a narrower one add:

```yaml
- apiGroups: ["rbac.authorization.k8s.io"]
  resources: ["clusterrolebindings", "rolebindings"]
  verbs: ["get", "list", "create", "delete"]
- apiGroups: ["rbac.authorization.k8s.io"]
  resources: ["clusterroles"]
  verbs: ["bind"]
  resourceNames: ["view", "k9w-edit", "admin", "cluster-admin"]
- apiGroups: ["rbac.authorization.k8s.io"]
  resources: ["clusterroles"]
  verbs: ["get", "create"]
```

and `impersonate` on the new groups (the `groups` rule above lists only the default three). Without these rights the group list still works, and shows the reason as `rbacError`. Group management is not available in the Helm (in-cluster) mode, where the allowlist is a chart value.

The admin who creates a group is checked first: k9w asks the API server, as that admin (the install user with the groups the primary cluster's access table gives them, the account in the extra `k9w.io/user`), whether they may `bind` the chosen ClusterRole, and refuses with `403 bind_forbidden` if not. k9w's own credential is usually broader than a k9w admin, and this keeps a group from being a way to grant more than the admin holds. A `k9w:super-admin` group bound to `cluster-admin` passes; a custom admin role needs the `bind` verb on the roles it may hand out (the rule above, for the identity of the admin group). The error text of Kubernetes is written to the server log, not returned.

Settings: a `kubeconfig` or `context` set from the admin console (Clusters section, edit the primary cluster `default`) is refused (`400 kubeconfig_refused`) if the context it selects signs in with an `exec` plugin or an auth provider, because k9w would run that command to check the cluster before you confirm the change. Start k9w with `--kubeconfig` and `--context` for such a kubeconfig (EKS, GKE and similar), or give the page a kubeconfig that uses a certificate or token. The check runs again at every restart: if the file changes later to use an `exec` plugin or an auth provider, the restart refuses it, logs the reason and goes back to the previous settings.

## Enable the AI assistant

Add `--feature-ai` (or `K9W_FEATURE_AI=true`, or turn `feature-ai` on in the admin console, Server section). With accounts the configuration can come from a file, `--ai-config PATH` (or `K9W_AI_CONFIG`), or from the admin console, section AI; both are optional, and without either the assistant is on but has no provider. The file names the model providers and their models. It holds no API key; it names an environment variable (`apiKeyEnv`) or a file (`apiKeyFile`) that does. Anthropic:

```yaml
providers:
  - id: claude
    type: anthropic
    apiKeyEnv: ANTHROPIC_API_KEY
    models:
      - {id: claude-opus-5-5, label: Claude Opus 5.5}
      - {id: claude-haiku-5-5, label: Claude Haiku 5.5}
allowedGroups: [k9w:editor, k9w:super-admin]   # the default
```

A self-hosted or other OpenAI-compatible endpoint (Ollama, vLLM, LM Studio, OpenRouter, LiteLLM, Groq, ...). Use the type `openai-compatible`: `baseURL` is required and the key is optional. In the admin console (AI section), the models are loaded from the server as soon as the base URL (and key) are entered:

```yaml
providers:
  - id: local
    type: openai-compatible
    baseURL: http://ollama.ai.svc:11434/v1
    allowInsecure: true      # http:// needs this
    redact: false            # your own model; the secret filter is optional
    models:
      - {id: qwen3-coder, label: Qwen (self-hosted)}
```

```sh
k9w ai check --ai-config ai.yaml   # one tiny request per model; exit 0 when all answer
k9w serve --kubeconfig ... --users-file ... --external-url http://localhost:8080 --feature-ai --ai-config ai.yaml
```

Dev mode takes the same two flags (`k9w serve --dev-kubeconfig --feature-ai --ai-config ai.yaml`). Limits that are not set default to 20 requests per minute and 2,000,000 tokens per day per user; an explicit `0` is unlimited. Change them with `limits`, and per group, per user and for personal keys with `groupLimits`, `userLimits` and `ownKeyLimits`; set a spending cap at the provider too.

Where a provider may be is checked on every connection: link-local and cloud metadata addresses are always refused; loopback (a local Ollama) and private addresses are allowed in local mode. `--ai-deny-cidrs` (`K9W_AI_DENY_CIDRS`) refuses more ranges, `--ai-allow-cidrs` (`K9W_AI_ALLOW_CIDRS`) lifts a default refusal. A proxy from the environment is used and checked. A bad `--ai-config` file stops startup. In local mode only users whose groups are in `allowedGroups` (default `k9w:editor` and `k9w:super-admin`) may use the assistant; a `k9w:viewer` sees no assistant. Cluster data the user can read goes to the provider in the file. The assistant cannot write; a proposal can be confirmed only with `--read-only=false`, after a two-factor step-up. See [security.md](security.md#ai-assistant).

### Settings and API keys on the web

An admin opens the admin console, section AI (`:aiadmin`, or `:admin ai`, or key `5`), to edit providers, models, allowed groups and limits and to set the shared API key of each provider, with a two-factor verification from the last 5 minutes for every save. A configuration saved there **replaces the file completely**; `r` resets to the file. Changes apply at once. They are stored in `ai.json` next to the users file (mode `0600`, created at the first save; a copy of the file is a copy of the settings) with the keys encrypted under `ai-key` in the keys file. `ai.json` must not be group or world readable (k9w refuses to read it otherwise and the console says so), and the users file must not itself be named `ai.json`.

A provider with `allowUserKeys: true` lets each user add a key of their own (`:aikeys`, or `a` in the model list of the assistant): it is used before the shared key and counts against `ownKeyLimits`. Setting or deleting one needs a two-factor verification from the last 15 minutes, so an account without a second factor cannot. If an account is deleted with `k9w user delete` while the server runs, its keys are removed at the next start; delete accounts in the console to have them removed at once.

### Metrics from a Prometheus

With a Prometheus (or Thanos, VictoriaMetrics, Mimir) the assistant can read metrics history with the tool `query_metrics`: CPU, memory, restarts, throttling, OOM kills, network, disk. It needs cAdvisor, kube-state-metrics and node-exporter to be scraped there; without them the answer is "no data". Add it to the `--ai-config` file, or in the admin console (section AI, "Metrics (Prometheus)", with a "Test connection" button):

```yaml
metrics:
  prometheus:
    url: http://localhost:9090        # http or https; checked like a provider (loopback is allowed in local mode)
    auth: {type: bearer, secretFile: /path/to/token}   # or secretEnv: PROM_TOKEN; basic needs username
    # caFile: /path/to/ca.pem          # for an https url with a private CA
    # timeout: 10s                     # 1s to 60s
    # allowRawPromQL: false            # members of k9w:super-admin only, audited; Kubernetes permissions do not apply
```

PromQL does not know Kubernetes permissions: k9w builds each query from a fixed template and first checks that the person may list the pods (or nodes) it names. Node metrics show the load of every namespace. See [security.md](security.md#metrics-from-a-prometheus). A secret typed in the console is stored sealed with the other AI keys and is write-only.

## Who may use a cluster

Every cluster, `default` (your own kubeconfig) included, has an access table: which user or group may use it, with which role, in which namespaces. Open it in Admin > Clusters with `x` on a row (or its `access` button). Each entry is a user or a group, a role (`viewer`: read, not Secrets; `editor`: read and change workloads and config, not Secrets; `admin`: everything in those namespaces; `cluster-admin`: the [k9w cluster admin](security.md#k9w-cluster-admin), given by a super-admin, on all namespaces) and either all namespaces or a list. The first row is `k9w:super-admin`, admin on all namespaces unless a super-admin lowers its role or namespaces on that cluster. An account that no entry names does not see the cluster; asking for it is refused with `403`.

k9w impersonates what the table gives (`k9w:viewer`, `k9w:editor`, `k9w:admin` for an admin row, `k9w:cluster-admin` for a k9w cluster admin, or `k9w:ns:<namespace>:<role>` for a namespace), and the cluster's RBAC enforces it. So the cluster needs the matching bindings: the console generates them (`y`, or `GET /api/admin/clusters/<id>/rbac.yaml`), and when a change to the table makes the manifest differ from the one applied it shows **RBAC manifest out of date**. Apply it (`kubectl apply -f`) and press Applied. A removed entry stops at once, a new or raised role works once its binding is applied. `kubectl apply` leaves the bindings of removed entries; they carry `app.kubernetes.io/managed-by: k9w-access` so you can delete them.

A row for a user replaces what the user's groups give on that cluster (but for `k9w:super-admin` and `cluster-admin` rows of a group, which always count).

A user whose roles are all in namespaces sees only those namespaces on the Namespaces page, in the picker and the favourites, starts in the first of them, and the header shows the role (`alice (editor in team-a)`). That is only a convenience: the cluster refuses everything else.

A cluster with no stored table gets one from the old lists: the `--groups` allowlist seeds the table of `default` and each remote cluster's old `allowedGroups` seeds its own. `k9w:viewer` and `k9w:editor` become rows **without namespaces** (they see nothing until you assign some), and other groups become `custom` rows, impersonated as they are. In Admin > Users, selecting a user or a group shows which clusters it reaches and with what.

## More clusters

An admin can add remote Kubernetes clusters in the admin console and users switch between them. k9w connects to each directly with a kubeconfig the admin pastes (the chosen context only; `exec` and `auth-provider` plugins and file paths are refused) or a token, or a client certificate, plus the API server URL and CA. On every cluster k9w impersonates its install user and the account's groups as it does on your own, so each cluster's RBAC decides; the credentials you give need the `impersonate` verb on that user, the `k9w.io/user` extra and the groups there (the connection test tells you). Credentials without it still work, with a **shared identity**: every user calls that cluster as the kubeconfig, k9w enforces the roles itself and offers only those the kubeconfig can back (greyed out in the access dialog otherwise), and the cluster's own audit log no longer tells users apart ([security.md](security.md#shared-identity)). Who may use each cluster is set per cluster in its access table (next section).

The clusters are in `clusters.json` next to the users file (mode `0600`, created at the first save). The credentials in it are encrypted with the same key as the TOTP secrets (`totp-key` in the keys file), so do not replace the keys file, and a copy of `clusters.json` alone is not enough to use them. The users file must not itself be named `clusters.json`. Your own kubeconfig cluster stays the primary one, `default`; its kubeconfig and context are edited in the same section (`e` on its row), and the `add cluster (a)` button above the table adds a remote one.

k9w refuses to dial some addresses (SSRF protection): always the link-local ones (`169.254.169.254`) and the unspecified ones, and by default loopback. To add a cluster on `127.0.0.1` (a kind cluster on the same machine), start k9w with `--cluster-allow-cidrs 127.0.0.0/8` (or `K9W_CLUSTER_ALLOW_CIDRS`); `--cluster-deny-cidrs` refuses more ranges. Adding, editing and testing are limited to 5 a minute per administrator. k9w checks each cluster every minute; the Clusters section shows nodes, CPU, memory, latency and the last error.

From a shell, without the browser: `k9w cluster list`, `k9w cluster add --id prod --kubeconfig prod.yaml [--context C] [--groups a,b]`, `k9w cluster test <id>` (or `test --kubeconfig FILE`), `k9w cluster delete <id>` and `k9w cluster look <id> [--label PROD] [--color red]` (the label and colour that tell a cluster apart; without flags it shows them, and `add` takes the same flags). Give `--users-file` to name the same files the server uses; it applies the same checks and writes the same audit lines. A running k9w reads the clusters at start, so restart it after a change made this way.

From a shell, `--groups a,b` fills the access table with those groups: `k9w:viewer` and `k9w:editor` as rows without namespaces, others as custom entries. Assign namespaces in the console, or with `k9w cluster access <id> --set FILE`; `k9w cluster rbac <id>` prints the RBAC manifest to apply.

In the browser an admin adds, tests, edits and deletes clusters in the admin console (`:admin clusters`, section 2). Everyone switches with `:ctx` (a picker with each cluster's status and version) or `:ctx <id>`; the address then starts with `/c/<id>/` (the primary cluster has no prefix), so several tabs can show different clusters. See [keybindings.md](keybindings.md#clusters-admin-clusters-section-2). API: [api.md](api.md#appendix-g-several-clusters).

## Settings saved in the admin console

An admin can change some `serve` flags in the browser (`:admin`, sections Security and Server): the feature flags, the session timeouts, the group allowlist, and `listen`, `external-url`, `trusted-proxies` and `log-level` (Server section), and the primary cluster's `kubeconfig` and `context` (Clusters section: `e` on the `default` row, or its `edit` button). They are saved in `settings.json` next to the users file (mode 0600, written atomically). At start k9w appends them to the command line as `--key=value`, so they win over the flags and the environment you gave. Removing a value in the UI brings the flag, the environment or the default back. After a save, k9w restarts inside the process; sessions survive.

The network keys (`listen`, `external-url`, `trusted-proxies`, `kubeconfig`, `context`; the last two are edited in Admin > Clusters) can cut you off, so they are confirmed: after the restart you have 60 seconds to confirm in the UI. If you cannot reach the new address, or do nothing, k9w puts the previous values back and restarts. It also goes back by itself if it cannot start with the new values. An allowlist without `k9w:super-admin`, or without a group a user still has, is refused.

If a saved setting still locks you out (for example a wrong `external-url` that you confirmed), use the escape hatch on the machine:

```sh
k9w settings show  --users-file ~/.config/k9w/users.json   # print settings.json
k9w settings reset --users-file ~/.config/k9w/users.json   # remove it, then restart k9w
k9w serve ... --ignore-settings                             # start once without it
```

`--ignore-settings` also turns off editing settings in the UI (the routes answer 501). Settings changes are in the audit log as `settings_change`, `settings_confirm` and `settings_rollback`.

## Stored assistant conversations

Conversations of the assistant are stored, so a restart keeps them: in `conversations/conv-0.json` … `conv-15.json` next to the users file (directory `0700`, files `0600`), sealed with `conv-key` of the keys file, the same way as the Secrets `k9w-conv-*` of a cluster ([ADR 0014](decisions/0014-central-conversations.md)). A conversation unused for 7 days is deleted, and an account keeps its 10 latest. Only the owner reads one; an admin sees the number and size per account and can delete them. A plain sign-out keeps them; sign-out everywhere, deleting or disabling the account, resetting its second factors and ending its sessions delete them (also with `k9w user`). Dev mode keeps conversations in memory only.

## Backup and restore

`k9w backup --users-file users.json` writes everything in the directory that matters (keys,
accounts, `ai.json`, `clusters.json`, `stats.json`, `ai-usage.json`, `prefs.json` and `settings.json`, and
the conversations only with `--include-conversations`; not the audit log) into one encrypted file, `k9w-backup-<UTC time>.k9wb`, mode
`0600`; the passphrase (at least 16 characters) is asked twice (`--passphrase-file` reads it).
A backup without the conversations deletes the stored ones when it is restored. `k9w restore --users-file
users.json --in FILE` checks it, shows what changes (`--dry-run` stops there), asks you to type
`restore`, saves the current state as `k9w-safety-<time>.k9wb` next to the users file, and
replaces everything; a running server pauses for a few seconds and reloads by itself, and
everyone signs in again. The admin console's Backup section (`:backup`) does the same from the
browser; there the safety backup downloads and is also kept next to the users file. Delete it
once the result is checked.

A backup of a cluster restores here and the other way round. Settings saved in this console
(`settings.json`) are in a local backup and are not used in a cluster; Helm values are only
shown. If the external URL differs, passkeys stop working (TOTP and recovery codes still do).
The steps and what happens to sessions are in the
[runbook](deploy.md#backup-and-restore) ([ADR 0016](decisions/0016-backup-restore.md)).

### Scheduled backups to object storage

Local mode can also upload a backup on a schedule to S3-compatible storage, encrypted to age
public keys, with the same flags as the chart's values (`k9w serve --backup-s3-bucket ...
--backup-s3-endpoint ... --backup-recipients age1... --backup-s3-credentials-dir DIR`; `k9w serve
-h` lists them, each has a `K9W_BACKUP_*` variable). The credentials are the files
`access-key-id` and `secret-access-key` in that directory. Their state (the claimed slot, the
last runs) is `backup-schedule.json`; the schedule, retention and the console's Object storage panel
work as in a cluster ([deploy.md](deploy.md#scheduled-backups-to-object-storage)), except that
IRSA needs a projected token file you provide (`--backup-s3-role-arn` and
`--backup-s3-web-identity-token-file`) and there is no NetworkPolicy. Dev mode refuses
`--backup-s3-bucket`: it has no state to back up. The CLI works without a server:
`k9w backup --users-file users.json --to s3://BUCKET/PREFIX/ --recipient age1...` and
`k9w restore --users-file users.json --from s3://BUCKET/KEY --identity FILE` take the endpoint
and region from the `K9W_BACKUP_S3_*` variables and the credentials from `--s3-credentials-dir` or
`AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` (`k9w backup -h` lists them).

A member of `k9w:super-admin` can also set all of it in the admin console: **Backup**, `c` (storage
settings). The values are web values in `settings.json` like those of Security and Server: they
override the flags and environment, `r` removes one, and a save restarts k9w in-process. The
access key typed there is stored in `backup-s3-credentials.json` next to the users file, the
secret sealed with AES-256-GCM under the assistant's key (`ai-key` of `keys.json`, the key that
seals the assistant's API keys); it wins over `--backup-s3-credentials-dir` and is never shown or
logged again. Deleting `keys.json` makes it unreadable: the runs then fail with that reason until
it is set again. `t` tests the values before you save them (a probe object written, listed and
deleted under the prefix), and the endpoint must pass the same address policy as a remote cluster
(`--cluster-allow-cidrs`, `--cluster-deny-cidrs`; loopback is allowed in local mode; link-local and
cloud metadata addresses never are). `--backup-enabled=false` (`K9W_BACKUP_ENABLED`) pauses the
scheduled backups and keeps the rest. A backup of the installation does not carry
`backup-s3-credentials.json`: after a restore on another machine, set the access key again.

## Reset and clean up

To start over, stop the server and delete the users file, the keys file, the lock files, and `settings.json`, `ai.json`, `ai-usage.json`, `prefs.json`, `clusters.json`, `stats.json`, `backup-schedule.json`, the `conversations/` directory and `audit.jsonl` where present (keep the audit log, and a backup, if you need them). Sessions held by browsers stop working, because their key is gone. Delete the `k9w-safety-*.k9wb` files a restore left too: each holds every key.

## Not covered

This page is about local mode. In-cluster mode and the Helm chart are described in [deploy.md](deploy.md); they are tested on kind and not tried on a managed Kubernetes service. See the status list in [security.md](security.md#not-implemented-or-not-verified-yet).

## Volume statistics

`--volume-stats` adds `USED` and `%USED` to the PersistentVolumeClaims and PersistentVolumes tables, read from the kubelets (`https://<node IP>:10250/stats/summary`). Without `--volume-stats-token-file` the kubeconfig credentials are sent to the kubelets, over verified TLS only (the CA of the kubeconfig, or `--volume-stats-ca-file`); that user then needs `get` and `list` on `nodes` and `get` on `nodes/stats`. A kubelet with a self-signed certificate (kind) does not verify: create a token of a minimal account and pass it, and then `--volume-stats-insecure-skip-tls-verify` is allowed:

```sh
kubectl create clusterrole k9w-volstats --verb=get,list --resource=nodes
kubectl patch clusterrole k9w-volstats --type=json \
  -p '[{"op":"add","path":"/rules/-","value":{"apiGroups":[""],"resources":["nodes/stats"],"verbs":["get"]}}]'
kubectl -n kube-system create serviceaccount k9w-volstats
kubectl create clusterrolebinding k9w-volstats --clusterrole=k9w-volstats --serviceaccount=kube-system:k9w-volstats
kubectl -n kube-system create token k9w-volstats --duration=24h > ~/.k9w/volstats.token
k9w serve --kubeconfig=... --users-file=... --volume-stats \
  --volume-stats-token-file=$HOME/.k9w/volstats.token --volume-stats-insecure-skip-tls-verify
```

The token file is read again on every poll, so a renewed token is picked up without a restart. See [security.md](security.md#volume-statistics) for why this is `nodes/stats` and not `nodes/proxy`.
