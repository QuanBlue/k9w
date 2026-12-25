# Users, Roles and Access

> Local accounts, mandatory two-factor, groups and per-cluster roles.

**On this page:** [Accounts](#accounts) · [Recovering an admin account](#recovering-an-admin-account) · [Two-factor and passkeys](#two-factor-and-passkeys) · [Built-in groups](#built-in-groups) · [Per-cluster access table](#per-cluster-access-table) · [k9w cluster admin](#k9w-cluster-admin) · [Console capabilities](#console-capabilities) · [Editors and Secrets](#editors-and-secrets) · [Shared identity](#shared-identity) · [Checking rights](#checking-rights)

k9w uses local accounts (no OIDC yet) with argon2id passwords, mandatory two-factor authentication (TOTP or WebAuthn passkeys) and step-up verification for sensitive actions. Every request to the Kubernetes API server is made by impersonation, so Kubernetes RBAC decides per cluster and namespace — the only exception is a remote cluster in [shared identity](#shared-identity) mode. Manage accounts and access in [Admin Console](Admin-Console), and review the threat model in [Security](Security).

## Accounts

<p align="center">
<img src="images/admin-users.png" alt="Users list in the Admin console" width="960"><br>
<em>Select the account in Admin → Users to inspect its status and groups.</em>
</p>

```sh
kubectl -n k9w exec deploy/k9w -- k9w user add alice --group k9w:super-admin
```

- `add` prints a one-time enrollment link (72 hours, once). The user chooses a password and sets up a second factor.
- Passwords need at least 12 characters; common ones are refused.
- Other commands: `link`, `list`, `passwd`, `disable`, `enable`, `reset-2fa`, `unlock`, `delete`.
- Super-admins can do the same in [Admin console > Users](Admin-Console).

## Recovering an admin account

When nobody can sign in as an administrator, run the `k9w user` commands inside the pod. They
need access to the pod with `kubectl exec`, not a k9w sign-in. The same box is printed by
`helm install` and `helm upgrade` (the chart's notes).

Replace `k9w` with the namespace of the release, `deploy/k9w` with its Deployment, and `admin` with
the account name. `link`, `passwd` and `reset-2fa` end the account's sessions.

| Problem | Command |
|---|---|
| Forgot the password: print a new one-time link (72 hours) to choose one | `kubectl -n k9w exec deploy/k9w -- k9w user link admin` |
| Set a password now (asked twice, no echo) | `kubectl -n k9w exec -it deploy/k9w -- k9w user passwd admin` |
| Lost the authenticator app (TOTP) or passkey | `kubectl -n k9w exec deploy/k9w -- k9w user reset-2fa admin`, then `kubectl -n k9w exec deploy/k9w -- k9w user link admin` |
| Too many failed sign-ins | `kubectl -n k9w exec deploy/k9w -- k9w user unlock admin` |
| The account is disabled | `kubectl -n k9w exec deploy/k9w -- k9w user enable admin` |
| Which accounts exist, their groups and second factors | `kubectl -n k9w exec deploy/k9w -- k9w user list` |

- **Lost second factor:** a recovery code still signs in once. If none is left, `reset-2fa` removes
  TOTP, passkeys and recovery codes; the new link from `link` sets the password and the second
  factor again, and shows new recovery codes.
- **Host name changed:** passkeys belong to the old host name and stop working. Sign in with TOTP
  or a recovery code, or use `reset-2fa` as above.
- **No administrator left:** create a new super-admin and open the link it prints:
  `kubectl -n k9w exec deploy/k9w -- k9w user add rescue --group k9w:super-admin`.
- **Local mode:** run the same commands on the machine, with `--users-file` (or
  `K9W_USERS_FILE`), for example `k9w user link admin --users-file users.json`. A running server
  sees the change within about 5 seconds.
- Each command writes an audit line to the container log (`kubectl -n k9w logs deploy/k9w`).

> [!WARNING]
> Anyone who may `exec` into the k9w pod can take over any k9w account this way. Keep that right
> (`pods/exec` in the k9w namespace) for the people who run k9w.

## Two-factor and passkeys

- A second factor is **mandatory**: an authenticator app (TOTP) or a passkey (WebAuthn).
- Passkeys need HTTPS at a host name, or `localhost`. They do not work with an IP address.
- A passkey belongs to its host name. **Changing the host name makes every passkey unusable.**
- 10 recovery codes are shown once. A recovery code signs in but does not count as a step-up.
- Manage passkeys with `:passkeys`, sessions with `:sessions`, password with `:passwd`.

> [!IMPORTANT]
> **Step-up:** writes, shells, Secret reveals and new port forwards need a verification from the last **15 minutes**; admin changes from the last **5 minutes**.

Failed sign-ins make the next attempts wait (1, 5, then 30 minutes from the third failure per name and address). Nothing locks an account for good.

<p align="center">
<img src="images/totp.png" alt="Two-factor prompt with six code boxes" width="700"><br>
<em>The second factor at sign-in (here with an incomplete code).</em>
</p>

## Built-in groups

| Group | In short |
|---|---|
| `k9w:viewer` | Read most objects, no Secrets, no changes |
| `k9w:editor` | Read, plus change workloads and config where allowed. No Secrets by default, no RBAC |
| `k9w:super-admin` | Administers k9w and, by default, has admin on every cluster |

`k9w:admin` is the old name of `k9w:super-admin` for accounts. In RBAC bindings, `k9w:admin` is still the group impersonated for an admin access row on all namespaces. `system:*` and `kubeadm:*` groups are refused. Adding an account to a built-in group (`k9w:viewer`, `k9w:editor`, `k9w:super-admin`) replaces any other built-in group on that account while keeping custom groups (super-admin only; the last enabled `k9w:super-admin` cannot be demoted, and the user's sessions end).

<p align="center">
<img src="images/admin-groups.png" alt="Users grouped by group with their access" width="800"><br>
<em>Admin &gt; Users: groups, their members and what each group is bound to.</em>
</p>

## Per-cluster access table

<p align="center">
<img src="images/access.webp" alt="Access tab with roles and namespaces" width="960"><br>
<em>Check both the role and the namespace scope for each subject.</em>
</p>

Each cluster has a table (Admin > Clusters, `x`): a user or group, a role, and all or listed namespaces. **An account that no row names has no access to that cluster.**

A row for a user replaces what the user's groups give on that cluster, less or more; a user row with no namespaces (`none`) shuts the user out. Rows of a group for `k9w:super-admin` or with the role `cluster-admin` always count.

| Role | What it can do |
|---|---|
| `viewer` | get, list, watch most objects. No Secrets |
| `editor` | viewer plus writes on workloads, pods, services, config maps, claims. No Secrets or RBAC by default |
| `admin` | Everything in those namespaces (all namespaces: cluster-admin) |
| `custom` | Whatever the cluster's bindings for that group allow |
| `cluster-admin` | The **k9w cluster admin** of this cluster (not the Kubernetes ClusterRole) |

> [!NOTE]
> A new or migrated viewer or editor row has **no namespace** until you assign some, so those users see nothing yet.

### Applying RBAC

k9w impersonates groups such as `k9w:viewer` or `k9w:ns:<namespace>:<role>`; the cluster needs bindings for them.

1. Press `y` on the cluster row to open Edit cluster on the **RBAC YAML** tab (with `<Copy>`, `<Download>` and `<Applied>` in the save bar).
2. Apply the manifest with `kubectl apply -f`.
3. Press **Applied**. Until then the console says "RBAC manifest out of date" and new roles do not work.

For namespace rows on the primary cluster of a Helm install, also set `rbac.accessNamespaces`.

## k9w cluster admin

Given by a super-admin, on all namespaces of one cluster. On that cluster only, it:

- has the ClusterRole `admin` except in `kube-system` and protected namespaces, and reads nodes, namespaces and volumes (apply the manifest first);
- adds `viewer` and `editor` rows for single users in listed namespaces;
- creates and manages accounts whose rights are all within its reach;
- renames, labels and tests the cluster;
- toggles its alert switch, edits its alert rules, routing and limits, and sends test messages (bot tokens, delivery choice, Telegram group link, Mattermost-compatible channel config and group assistant settings stay super-admin only);
- sees the Alerts overview, alert history, Audit log and Statistics of its clusters.

It cannot change settings, AI (global or per-cluster), alert bot tokens, delivery targets or channel links, backups, groups, metrics sources, per-cluster right-sizing switches, or add or delete clusters.

## Console capabilities

| Capability | super-admin | k9w cluster admin | editor / viewer |
|---|---|---|---|
| Open the admin console | yes | yes (5 sections) | no |
| Change any account or group | yes | no | no |
| Add or delete clusters | yes | no | no |
| Security, Server, AI, Backup | yes | no | no |
| Use the assistant (default groups) | yes | no | editor only |

<table>
<tr>
<td width="50%" align="center" valign="top">
<img src="images/roles-compare-dark.png" alt="Role comparison table, dark theme"><br>
<em>Compare roles (<code>i</code> in Users), dark</em>
</td>
<td width="50%" align="center" valign="top">
<img src="images/roles-compare-light.png" alt="Role comparison table, light theme"><br>
<em>The same table, light</em>
</td>
</tr>
</table>

## Editors and Secrets

By default editors cannot read Secrets. The chart value `rbac.editorSecrets` changes it:

| Value | Effect |
|---|---|
| `none` (default) | No |
| `namespaces` | `k9w:editor` reads Secrets in `rbac.namespaces` |
| `all` | Reads Secrets in every namespace |

- Read only (`get`, `list`, `watch`); never a write.
- Values stay masked; `x` reveals them only with `features.secretReveal` and a second factor.
- It does not apply to namespace rows of the access table or to remote clusters.
- An editor who can create pods and exec in a namespace can already reach that namespace's Secrets through a pod.

> [!WARNING]
> k9w hides its own Secrets. With `all`, **that is k9w's check, not Kubernetes'**: use it only when people reach the cluster through k9w alone.

More: [security.md](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#editors-and-secrets).

## Alerts: silences and tokens

- **Viewers** see the alerts of the namespaces they may read in `:alerts`.
- **Editors** may silence an alert when exactly one matcher on `namespace` pins it by equality to a namespace they may edit. They can also match other labels.
- **k9w cluster admins** may create silences on their cluster, including ones that do not pin a namespace. A silence that pins a namespace must pass the protected-namespace write check.
- **Super-admins** make, rotate and revoke the ingest, read and silence tokens (with a step-up). A `silence` token acts as a cluster admin; keep it secret.

See [Alertmanager](Alertmanager#silences).

## Shared identity

A remote cluster whose credentials cannot impersonate is still usable: everyone calls it with the kubeconfig, k9w enforces the roles itself, and roles are capped to what the kubeconfig can do. The cluster's own audit log then cannot tell users apart ([details](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#shared-identity)).

## Checking rights

`:can-i` shows what you may do in a namespace. Super-admins can ask about another account with `--as <user>`.

---

<div align="center">

[← Troubleshooting and FAQ](Troubleshooting-and-FAQ) &nbsp;|&nbsp; [Security →](Security)

</div>
