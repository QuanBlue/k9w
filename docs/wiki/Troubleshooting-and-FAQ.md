# Troubleshooting and FAQ

> Common errors by area, and short answers to common questions.

**On this page:** [Address and sign-in](#address-and-sign-in) · [Certificate not trusted](#certificate-not-trusted) · [Metrics show n/a](#metrics-show-na) · [Permissions](#permissions) · [Pod and install](#pod-and-install) · [AI assistant](#ai-assistant) · [Mattermost-compatible alerts](#mattermost-compatible-alerts) · [FAQ](#faq)

Use this guide to diagnose common k9w issues across sign-in, TLS certificates, `metrics-server`, Kubernetes RBAC permissions, Helm deployment and the AI assistant. For setup details see [Installation](Installation), [Configuration](Configuration) and [Security](Security).

> [!TIP]
> Start with the pod log and the header diagnostic (<kbd>!</kbd>).

```sh
kubectl -n k9w logs deploy/k9w
```

## Address and sign-in

| Symptom | Cause and fix |
|---|---|
| `421 invalid_host` | The host you opened differs from `externalURL` (for example `127.0.0.1` vs `localhost`). Open exactly the configured address |
| `404` on every page under a sub path | The proxy strips or rewrites the path. Forward it unchanged |
| `403 invalid_origin` | `Origin` does not match the external URL |
| Sign-in does not stick in Safari over `http://` | WebKit does not keep the `Secure` cookie over plain HTTP. Use HTTPS, Chrome or Firefox |
| `429 locked` | Wait as the screen says, or `k9w user unlock <name>` |
| Everyone hits the sign-in limit together | Set `trustedProxies` to your proxy's addresses |
| Passkeys are not offered | They need a host name with HTTPS, or `localhost`, not an IP address |
| Lost second factor | Use a recovery code, or an admin runs `k9w user reset-2fa <name>` |

<p align="center">
<img src="images/access-denied.png" alt="Access denied screen" width="700"><br>
<em>Access denied: the account has a group that is not in the allowlist.</em>
</p>

## Certificate not trusted

| Where | Fix |
|---|---|
| The browser, on k9w's address | Check the certificate in your Ingress TLS Secret or Gateway listener |
| A remote cluster | Give the cluster's CA when you add it (`insecure` turns verification off; avoid it) |
| Corporate CA (API servers, proxy) | Mount it with `extraVolumes` and set `SSL_CERT_DIR` ([example](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#extra-volumes)) |
| Volume usage shows `n/a`, log says `x509: certificate signed by unknown authority` | `volumeStats.caConfigMap`, or `volumeStats.insecureSkipTLSVerify` for self-signed kubelets |
| Prometheus, audit webhook, object storage | Use that feature's `caConfigMap` |
| `k9w port-forward` | `--ca-file` |

## Metrics show n/a

CPU and memory need metrics-server to be installed and ready, and the identity k9w uses must be allowed to read node metrics (`metrics.k8s.io`). Hover the `(?)` in the header for the reason.

## Permissions

| Symptom | Cause and fix |
|---|---|
| "⚠ no RBAC binding" on a group in Users | No binding gives that group anything. Create one, or apply the cluster's manifest (`y`) |
| A cluster or namespace is missing | No access-table row gives it to you. Check with `:can-i` |
| Viewers or editors see nothing | Their rows have no namespace yet: assign them (Admin > Clusters, `x`) |
| `403` that mentions an out-of-date RBAC manifest | Apply the manifest, then press **Applied** |
| `403` impersonating `k9w:ns:...` | Add the namespace to `rbac.accessNamespaces` |
| `namespace_protected` | Only `k9w:super-admin` may act there. In a shared release namespace it is read-only |
| Editors cannot read Secrets | That is the default; see [`rbac.editorSecrets`](Users-Roles-and-Access#editors-and-secrets) |
| `503 cluster_checking` | k9w is still checking that cluster's credentials. Try again |
| `feature_disabled` | The feature is off; see [Configuration](Configuration) |

<p align="center">
<img src="images/empty-list.png" alt="Empty resource list with a message" width="800"><br>
<em>An empty list says so; it is not an error.</em>
</p>

## Pod and install

| Symptom | Cause and fix |
|---|---|
| Rendering fails for an Ingress | `ingress.tls.secretName` is required |
| Pod does not start | It cannot read a Secret it needs, or the AI configuration is bad. The log names it. Do not install with `--no-hooks` |
| `OOMKilled` | Raise `resources.limits.memory`; run `k9w user` commands one at a time |
| `507 state_full` | A state Secret is full (1 MiB). Delete unused accounts, passkeys or clusters |
| Remote cluster unreachable | Allow egress with `networkPolicy.egressToClusters`; loopback addresses need `--cluster-allow-cidrs` |
| `helm rollback` says `no Secret with the name "k9w-users" found` | Run the same command again, without `--force` |

<p align="center">
<img src="images/invalid-setting.png" alt="Rejected session timeout in the admin console" width="800"><br>
<em>An invalid setting is refused, with the reason (here: a 5 second idle timeout).</em>
</p>

## AI assistant

- Not visible: it is off, or your group is not in `allowedGroups`.
- Provider errors: run `kubectl -n k9w exec deploy/k9w -- k9w ai check` (file configuration), or use the check button in Admin > AI.
- Cannot connect: check `networkPolicy.ai`, `ai.denyCidrs` and your proxy settings.

## Mattermost-compatible alerts

| Symptom / Status | Cause and fix |
|---|---|
| HTTP `401` / status `unauthorized` | The bot token is invalid, expired, or revoked. k9w stops retrying until a `k9w:super-admin` saves a new token in Admin > Clusters (`n`) or updates `alerts.mattermost.*` |
| HTTP `403` | The bot is not a member of the configured Channel ID, lacks permission to post, or on a platform with bot capabilities/recipient lists is not allowed to message that channel or DM user |
| HTTP `429` | Rate limit reached on the chat server or bot gateway. k9w backs off using `Retry-After`; lower traffic or adjust `alerts.mattermost.requestsPerMinute` / `postsPerMinute` / `editInterval` |
| Status `suspended` | Three HTTP `429` responses within 5 minutes (or a gateway suspension response) paused this bot token for `alerts.mattermost.suspendDuration` (default `15m`) to avoid a hard gateway ban |
| Test succeeds, but channel mentions or DMs do nothing | On platforms with a separate bot gateway (for REST) and chat server (for WebSocket), set **WebSocket URL** explicitly to `wss://chat.example.com/api/v4/websocket` instead of leaving it empty. Also check `networkPolicy.mattermost` egress and ensure you `@mention` the bot or reply to its post inside a configured channel (the bot is intentionally silent in unconfigured channels) |
| Other users cannot DM the bot | Check whether the platform bot is **private** (owner-only DMs) or **public** with a recipient allowlist |

## FAQ

**Is it production-ready?** It does not claim to be. It is early development, tested in-cluster on kind only, with no independent security review.

**Does it need a database?** No.

**Does it send telemetry?** No.

**OIDC or SSO?** Not implemented.

**Why is a key missing from the header?** The feature is off, your role is read-only, or the resource does not support it. `?` says which.

**How do I quit?** Close the tab. `:logout` ends your session.

**Which version is this?** `:about`.

Still stuck? Open an [issue](https://github.com/QuanBlue/k9w/issues). For security problems, do not open a public issue: see [Security](Security#reporting-a-vulnerability).

---

<div align="center">

[← Backup and Restore](Backup-and-Restore) &nbsp;|&nbsp; [Users, Roles and Access →](Users-Roles-and-Access)

</div>
