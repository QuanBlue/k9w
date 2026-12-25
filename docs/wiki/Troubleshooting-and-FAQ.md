# Troubleshooting and FAQ

> Common errors by area, and short answers to common questions.

**On this page:** [Address and sign-in](#address-and-sign-in) · [Certificate not trusted](#certificate-not-trusted) · [Metrics show n/a](#metrics-show-na) · [Permissions](#permissions) · [Pod and install](#pod-and-install) · [Shell and debug](#shell-and-debug) · [AI assistant](#ai-assistant) · [Chat alerts (Telegram and Mattermost-compatible)](#chat-alerts-telegram-and-mattermost-compatible) · [Traffic map](#traffic-map) · [FAQ](#faq)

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
| Locked out of the admin account (password, second factor, disabled) | See [Recovering an admin account](Users-Roles-and-Access#recovering-an-admin-account) |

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

**Right-sizing says `no usage data`:** the Prometheus answers but holds no container metrics. Let it scrape `/metrics/cadvisor` (and `/metrics` for volumes) of the kubelet on every node; with kube-prometheus-stack set `kubelet.enabled=true`. Check with **Admin > Clusters > Edit > Metrics source > Test**.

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

## Shell and debug

| Symptom | Cause and fix |
|---|---|
| Tabs disappeared after a page reload | Only open sessions appear in `:term`. Start a new one with `Alt-T`. Moving between k9w views preserves live sessions. |
| Download cannot find a file visible inside a node chroot | Prefix the node path with `/host`. The transfer starts in the debug container. |
| Upload is rejected | Check [file limits](Configuration#terminal-limits), the destination directory and ingress request size. |
| Characters look garbled or duplicated when typing in a shell | An input method that composes characters sends composed keystrokes as backspace plus replacement. Switch off composing input methods while using the browser terminal |
| Node debug cannot find `systemctl`, `journalctl`, or `crictl` | The debug shell runs inside the debug container image, with the node's filesystem at `/host`. Run `chroot /host` to use the node's own tools (`exit` leaves the chroot) |
| `kubectl` inside a control-plane node debug session refuses to connect | Pass the admin kubeconfig: `kubectl --kubeconfig /etc/kubernetes/admin.conf get nodes` |
| `grep: a: No such file or directory` and `grep: tty: No such file or directory` at each prompt after `chroot /host` | A prompt script in the node's bashrc runs `tty`, which prints `not a tty` inside the chroot (the debug terminal is not in the node's `/dev/pts`). Harmless; use `chroot /host bash --norc` to skip the node's bashrc, or guard the script on the node with `tty -s &&` |
| `fuse: failed to open /dev/fuse: Operation not permitted` or `Cannot mount AppImage` after `chroot /host`, while the same command works over SSH | The program (often `vi` or `nvim`) is an AppImage, and the debug pod may not open host devices. Use `vim.basic`, `vim.tiny`, or `nano`, or run `APPIMAGE_EXTRACT_AND_RUN=1 vi file.yaml`. See [`chroot /host` is not the same as SSH](Debug-Containers#chroot-host-is-not-the-same-as-ssh) |

## AI assistant

- Not visible: it is off, or your group is not in `allowedGroups`.
- Provider errors: run `kubectl -n k9w exec deploy/k9w -- k9w ai check` (file configuration), or use the check button in Admin > AI.
- Cannot connect: check `networkPolicy.ai`, `ai.denyCidrs` and your proxy settings.

<a id="mattermost-compatible-alerts"></a>

## Chat alerts (Telegram and Mattermost-compatible)

Most alert and chat-bot issues come from an invalid or revoked token (`401` / `unauthorized`), missing channel membership or bot capability (`403` / `forbidden`), gateway rate limits (`429` / `suspended`), a missing explicit **WebSocket URL** on platforms with a separate bot gateway, a disabled per-channel switch in **Channels**, fields locked by Helm (`deployment`), or a `NetworkPolicy` blocking egress.

See the full symptom → cause → fix table in [Chat Alerts Setup — Troubleshooting](Chat-Alerts-Setup#troubleshooting).

## Alerts from Prometheus (Alertmanager)

<p align="center">
<img src="images/alerts-details.png" alt="Silenced alert with its matching silence ID" width="960"><br>
<em>Open the alert with Enter. A silence ID explains why this alert did not notify its receiver.</em>
</p>

| Symptom | Fix |
|---|---|
| `401` from the receiver | Wrong, revoked or other-cluster token, or wrong `path_prefix` (`/alertmanager/<cluster>`) |
| `403` | Token kind: `ingest` sends, `read` and `silence` cannot |
| `413` / `429` | Body over 1 MiB, or over 20 requests a second per token |
| Nothing arrives | Receiver off, NetworkPolicy (label the sender's namespace `k9w.io/alerts-sender=true`), wrong cluster in the path |
| Pull fails | Check the shared `lastError` in the cluster’s pull status. VictoriaMetrics needs a vmalert proxy or a direct vmalert endpoint. |
| Webhook fails | Check the outbound address rules and the chart’s `networkPolicy.alertWebhooks` egress. |

Full table: [Alertmanager — Troubleshooting](Alertmanager#troubleshooting).

## Traffic map

An empty map, a missing caller or "no traffic series" usually means that the metrics do not reach Prometheus. See [Traffic Map — Troubleshooting](Traffic-Map#troubleshooting).

## FAQ

**Is it production-ready?** It runs on a production cluster of the maintainer, and its interface is stable within 1.x ([compatibility](https://github.com/QuanBlue/k9w/blob/master/docs/compatibility.md)). It has had no independent security review, and nobody has tried it on a managed service such as EKS or GKE. Start read-only, which is the default.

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
