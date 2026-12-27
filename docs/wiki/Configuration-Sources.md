# Where each setting lives (Helm vs Admin Console)

> Which settings come from Helm values, which live in the k9w Admin Console, what wins, and what `helm upgrade` actually changes.

**On this page:** [Mental model](#mental-model) · [Categories (A–E)](#categories-ae) · [Access & RBAC](#access--rbac) · [Features](#features) · [Clusters](#clusters) · [Alerts and chat](#alerts-and-chat) · [AI](#ai) · [Backup](#backup) · [Right-sizing](#right-sizing) · [Statistics](#statistics) · [Debug](#debug) · [Server and Admin settings](#server-and-admin-settings) · [Set by Helm, set in the console](#set-by-helm-set-in-the-console) · [What happens when you shrink or remove a Helm value](#what-happens-when-you-shrink-or-remove-a-helm-value) · [Upgrades vs uninstalls](#upgrades-vs-uninstalls)

When you deploy k9w with Helm, configuration comes from two places: **Helm values** (flags, environment variables, ConfigMaps, Secrets, RBAC, and NetworkPolicies rendered by the chart) and **the k9w Admin Console** (`:admin`, stored in k9w's fixed-name state Secrets such as `k9w-users`, `k9w-clusters`, `k9w-settings`, `k9w-ai`, and `k9w-alerts`). This page maps every setting across both so you know before running `helm upgrade` or clicking **Save** whether anything can be overwritten, locked, or dropped.

> [!NOTE]
> This page describes **in-cluster (Helm)** deployments. In **local mode** (`k9w serve --users-file ...`), settings that are deployment-only in a cluster (such as `groups`, `listen`, `external-url`, `trusted-proxies`, and `backup.objectStorage.*`) are editable in the Admin Console and saved to `settings.json`.

## Mental model

1. **`helm upgrade` never wipes k9w's state Secrets.** Accounts, access tables, alert rules, console-added clusters, extra alert channels, console overrides, and statistics live in fixed-name Secrets (`k9w-users`, `k9w-clusters`, `k9w-settings`, `k9w-ai`, `k9w-alerts`, `k9w-stats`, …) created once with `helm.sh/resource-policy: keep` and never rendered again on upgrade. Only `helm uninstall` with the default `uninstall.keepData=false` deletes them.
2. **Infrastructure gates stay in Helm (A & C).** Kubernetes RBAC (`rbac.*`, `alerts.certificateExpiry`, `history.secrets`, `rightsizing.enabled` metrics role, `features.debug` ephemeral-containers role), NetworkPolicy egress, SSRF CIDR rules, protected namespaces, and `auth.groups` live only in Helm. Even when a console switch can be turned on live, the cluster will still return `403` or block traffic if Helm did not grant the underlying RBAC or NetworkPolicy — k9w surfaces a non-blocking warning in the API and Admin Console when `features.debug`, `rightsizing.enabled`, or `alerts.enabled` is enabled in the console without its Helm RBAC/NetworkPolicy.
3. **Declarative Helm objects lock the matching console fields (B).** Setting `clusters.remote[]` locks those clusters in **Admin > Clusters** (`409 cluster_managed`). Setting `alerts.telegram.clusters.<id>` or `alerts.mattermostCompatible.clusters.<id>` locks those specific fields on that cluster's primary channel (`deployment` badge; `409 config_from_file` / `409 token_from_file`). Locked fields always follow Helm on `helm upgrade`.
4. **Runtime defaults can be overridden in the console — and console overrides win over later `helm upgrade`s until reset (D).** Runtime switches (`k9w-settings`), primary cluster `alerts.enabled`, per-cluster `rightsizing.enabled`, per-cluster metrics (`metrics.clusters`), per-cluster debug (`debug.clusters`), and the AI config (`ai.config`) start from Helm. Once saved with a different value in the console, that override stays active across `helm upgrade`s until you reset it (or, for `k9w-settings`, `alerts.enabled`, `rightsizing.enabled`, and per-cluster `debug.clusters`, save the same value as Helm again). In **Admin > AI**, only the fields you actually changed are stored as per-field overrides so untouched `ai.config` fields continue to follow `helm upgrade`. Since 0.15 a field the Helm values **set** is disabled in the console instead (see [Set by Helm, set in the console](#set-by-helm-set-in-the-console)); a console value saved on such a field before still applies until you reset it.
5. **Removing a Helm value does not auto-delete previously shadowed console data, and shadowed state is flagged.** If a console cluster or alert token/target existed in state Secrets before Helm took over, Helm shadows it without deleting it. k9w flags shadowed state in the API (`shadowedConsoleState` on clusters, `shadowedFields` on alert channels) and shows a warning with a **Clear** button in the Admin Console so you can explicitly clear stale console data before removing a declarative Helm entry.

## Categories (A–E)

| Category | Meaning |
|---|---|
| **A** | **Helm-only.** Flag, env var, ConfigMap, RBAC, or NetworkPolicy only. Either not shown in the console or shown read-only (`409 settings_managed` / `409 groups_managed`). |
| **B** | **Helm locks the console field.** When set in Helm, the matching console resource or field becomes read-only (`deployment` badge; `409 cluster_managed`, `409 config_from_file`, or `409 token_from_file`). When unset in Helm, the console manages it in state Secrets. |
| **C** | **Helm is an upper bound or gate.** Helm sets the ceiling (RBAC, NetworkPolicy, SSRF CIDRs, startup initialization, protected namespaces); the console can only work within or narrow what Helm allows. |
| **D** | **Helm gives a default; console overrides at runtime.** While no console override is stored, `helm upgrade` updates the active value. Once overridden in the console, the console value wins across `helm upgrade`s until reset (or matched back to Helm, where supported). |
| **E** | **Console-only state.** Stored in k9w's state Secrets (or per-user preferences). `helm upgrade` never touches it (only `helm uninstall` with `uninstall.keepData=false` deletes it). |

---

## Access & RBAC

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Group allowlist | `auth.groups` | **Admin > Security** (`groups`, read-only) & **Admin > Users** (read-only group list) | **A / C** | Updates `K9W_GROUPS` and `<release>-impersonate` ClusterRole. | Console cannot create/delete groups (`409 groups_managed`). Removing a group blocks sign-in for accounts carrying it. Existing cluster access rows for removed groups are **preserved across saves** and marked stale (`staleGroups` / `!` delete-only rows in **Admin > Clusters > Edit > Access**); AI config surfaces `staleGroups` and fails closed if the stored override is invalid instead of silently falling back to Helm `ai.config`. |
| Per-namespace impersonation & bindings | `rbac.accessNamespaces`, `rbac.accessBindings` | **Admin > Clusters > Edit > Access** (restricted namespace picker + live `✓`/`⚠`/`?` check) | **C** | Updates `k9w:ns:<ns>:{viewer,editor,admin}` in `<release>-impersonate` ClusterRole (and, with `rbac.accessBindings: true`, creates viewer/editor RoleBindings per namespace). | Accepts a list of namespace names or the string `"all-existing"` (alone or inside the list), which uses Helm `lookup` at install/upgrade time to include every existing namespace except `kube-system`, `kube-public`, `kube-node-lease` and the release namespace (never a wildcard; new namespaces require `helm upgrade`, and `lookup` returns nothing in `helm template` or client-side `--dry-run`). On the in-cluster primary with a known list, the namespace picker offers only `rbac.accessNamespaces` (marking listed-but-missing ones `does not exist`), disables namespace-scoped additions when empty (all-namespaces rows stay available), shows a copyable `helm upgrade` snippet + `rbac.accessBindings: true` note, and the server rejects new rows outside the list (`400 namespace_not_in_helm`). Each saved namespace-scoped row is also checked live (`<Recheck>` / `r`, 2 min cache) so stale rows or missing RoleBindings show `⚠` with fix guidance. Shrinking `rbac.accessNamespaces` keeps existing console rows intact (marked `⚠`, never dropped on save) while Kubernetes immediately returns `403` for removed namespaces. Remote clusters, shared-identity clusters, and unknown lists stay unrestricted. |
| Default ClusterRoleBindings & editor scope | `rbac.createDefaultBindings`, `rbac.defaultBindings`, `rbac.namespaces`, `rbac.editorClusterWide`, `rbac.editorSecrets`, `rbac.viewNodes`, `rbac.nodeHealth` | Not in console (primary RBAC YAML viewer `y` reflects access table) | **A / C** | Updates chart ClusterRoles/RoleBindings immediately. | Caps what `k9w:viewer`, `k9w:editor`, `k9w:admin`, and k9w's ServiceAccount may do on the primary cluster regardless of console access rows. |
| Protected namespaces | `protectedNamespaces`, `protect.releaseNamespace`, `protect.systemNamespaces` | Not in console | **A / C** | Updates flags on pod restart. | Hard server-side gate for every non-`k9w:super-admin` account (including alert chat and AI), regardless of access table or Kubernetes RBAC. |
| Per-cluster access table (primary & console-added clusters) | None (default rows seeded from `auth.groups` only when no table is stored) | **Admin > Clusters > Edit > Access** (`x`) | **E** | Untouched in `k9w-clusters` (rows for a group removed from `auth.groups` are kept and marked stale `!`, never stripped on save). | Apply the generated RBAC YAML (`y`) on the target cluster after edits. |
| Declarative remote cluster access table | `clusters.remote[].access` | **Admin > Clusters > Edit > Access** (read-only) | **B** | Replaces the remote cluster's access table in ConfigMap `<fullname>-clusters`. | Console edits return `409 cluster_managed`. |
| Users, passwords, TOTP, passkeys, group assignments | None | **Admin > Users** (and `k9w user` CLI) | **E** | Untouched in `k9w-users` and `k9w-keys`. | Removing a group from `auth.groups` does not delete users, but affected users cannot sign in until an admin edits their groups. Changing `externalURL` host breaks existing passkeys. |
| Session & exec idle timeouts | `auth.sessionIdleTimeout`, `auth.sessionAbsoluteTimeout`, `execIdleTimeout` | **Admin > Security > Sessions** | **D** | Applied only if no console override exists in `k9w-settings`. | Saving a value equal to Helm (or resetting with `r`) removes the override so future upgrades take effect. If a Helm upgrade lowers `auth.sessionAbsoluteTimeout` below a console-overridden `session-idle-timeout`, the active pair falls back to Helm with a diagnostic warning in **Admin > Security** while untouched stored keys stay preserved in `k9w-settings`. |
| Security scan schedule | `security.schedule` | **Admin > Security > Security scans** | **D** | Applied when there is no console override in `k9w-settings`. | The chart default of 02:00 UTC is editable live. A different Helm value locks the row and permits removing an existing override. Off allows manual scans. |
| TOTP issuer name | `auth.totpIssuer` | **Admin > Security** (read-only) | **A** | Updates flag on pod restart; affects new TOTP enrollments only. | Existing authenticator entries are unaffected. |

---

## Features

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Read-only mode | `features.readOnly` | **Admin > Server > Features** (`read-only`) | **D** | Applied only if no console override exists in `k9w-settings`. | Live-editable across replicas without restart. Can be widened (`false`) or narrowed (`true`) at runtime. Saving the Helm value or pressing `r` clears the override. |
| Container exec (shell) | `features.exec` | **Admin > Server > Features** (`feature-exec`) | **D** | Applied only if no console override exists in `k9w-settings`. | Live-editable. Required by both container shell and debug containers. |
| Secret & Helm value reveal | `features.secretReveal` | **Admin > Server > Features** (`feature-secret-reveal`) | **D** | Applied only if no console override exists in `k9w-settings`. | Live-editable. Also required to redeem alert **Private Secret links** (`privateSecrets`). |
| Port forwarding | `features.portForward` | **Admin > Server > Features** (`feature-port-forward`) | **D** (with **C** replica check) | Applied only if no console override exists in `k9w-settings`. | Live-editable unless running `replicaCount > 1` without `k9w-portforwards` Secret. Port-forward origin (`portForwardOrigin`) is Helm-only (**A**). |
| Debug containers master switch | `features.debug` | **Admin > Server > Debug** (`feature-debug`) | **D** (with **C** RBAC gate) | Applied only if no console override exists in `k9w-settings`; also controls `pods/ephemeralcontainers` in `<release>-edit` ClusterRole. | Toggling ON in the console while `features.debug: false` in Helm works for UI/API routing, **but** Helm only adds `pods/ephemeralcontainers` to the primary cluster's `<release>-edit` role when `features.debug: true` — k9w shows a warning in the API and Admin Console when that RBAC is missing. |
| AI assistant master switch | `ai.enabled` | **Admin > Server > Features** (`feature-ai`) & **Admin > AI** switch | **C + D** | If `ai.enabled: false`, AI service does not initialize and the console switch is locked (`deployment`, `409 settings_managed`). If `ai.enabled: true`, console can toggle OFF/ON live in `k9w-settings`. | Flipping `ai.enabled: false` in Helm locks `feature-ai` without deleting any stored `feature-ai` override when other settings are saved in **Admin > Server / Security**. |
| Object change history | `history.enabled`, `history.retentionDays`, `history.maxVersions` | Not in console (viewable via `:history`) | **A / C** | Updates flags and `<release>-history` ClusterRole on upgrade. | Stored in `k9w-history-0..7` (included in backups and restore). |
| Secret change history | `history.secrets` | **Admin > Security > Object Change History** (`Record Secret history`, `h`) | **C** (Helm) + **E** (console switch) | Updates `secrets` `list`/`watch` rule in `<release>-history` ClusterRole. | Both must be on: Helm `history.secrets: true` grants RBAC, and the console switch (stored in `k9w-history-0`) starts recording key-name diffs (never values). Setting `history.secrets: false` in Helm disables watching Secrets even if the console switch stays on. |
| Pulses 24h history | `pulses.history` | Not in console | **A** | Updates flag and `<release>-pulses` ClusterRole. | When `false`, Pulses samples only while the view is open. |
| Volume usage (`USED`, `%USED`) | `volumeStats.enabled`, `port`, `interval`, `insecureSkipTLSVerify`, `caConfigMap` | Not in console | **A** | Updates flags and dedicated kubelet-stats ServiceAccount/ClusterRole. | Purely deployment-managed. |

---

## Clusters

<p align="center">
<img src="images/metrics-source.png" alt="Cluster metrics source settings" width="960"><br>
<em>The metrics source belongs to the selected cluster. Use Test to check the connection.</em>
</p>

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Declarative remote clusters (URL, auth, CA, display name, label, color, access) | `clusters.remote[]` | **Admin > Clusters** (row shows `deployment` / read-only) | **B** | Updates ConfigMap `<fullname>-clusters` and credential Secret (reloaded live without pod restart). | Console edits/delete return `409 cluster_managed`. **Important:** per-cluster **Debug**, **Metrics**, **Right-sizing**, **AI models**, and **Alerts** are still configurable on declarative clusters. If a console-added cluster with the same `id` existed in `k9w-clusters`, Helm shadows it without deleting it; the API flags `shadowedConsoleState: true` and **Admin > Clusters > Edit > General** shows a warning with `<Clear shadowed data>` (`DELETE /api/admin/clusters/{id}/shadowed`) so you can clean it up before removing the Helm entry. |
| Remote cluster SSRF policy | `clusters.allowCidrs`, `clusters.denyCidrs` | Not in console | **A / C** | Updates `K9W_CLUSTER_ALLOW_CIDRS` / `K9W_CLUSTER_DENY_CIDRS` on pod restart. | Applies to every remote cluster (both `clusters.remote[]` and console-added). Narrowing CIDRs on upgrade can block existing console-added clusters until adjusted. |
| Egress to remote clusters | `networkPolicy.egressToClusters` | Not in console | **A / C** | Updates NetworkPolicy immediately. | Required when `networkPolicy.enabled: true` for both declarative and console-added remote clusters. |
| Console-added remote clusters | None | **Admin > Clusters** (`a`, `e`, `Ctrl-d`) | **E** | Untouched in `k9w-clusters` (unless a new `clusters.remote[]` entry uses the same `id`, which shadows it and flags `shadowedConsoleState: true`). | Credentials are sealed in `k9w-clusters`. |
| Primary & stored cluster label / color | None (declarative clusters use `clusters.remote[].label` / `color`) | **Admin > Clusters > Edit > General** (`m`) | **E** (primary & stored) / **B** (declarative) | Untouched for primary and console-added clusters; updated from Helm for `clusters.remote[]`. | Used as the cluster display name in alert messages. |
| Per-cluster metrics source (Prometheus / VictoriaMetrics) | `metrics.clusters.<id>` (and legacy `ai.metrics.prometheus`), `metrics.secrets`, `metrics.existingSecrets` | **Admin > Clusters > Edit > Metrics source** (`p`) | **D** | Applied only if no console override exists in `k9w-clusters` (`metrics.cluster.<id>`). | Console Save overrides the Helm metrics source for that cluster. Clicking **Reset / Clear** (`DELETE /api/admin/clusters/{id}/metrics`) removes the override and falls back to Helm. `allowRawPromQL` stays Helm-only (**A**) and is preserved alongside console overrides. If a stored console override is broken/unreadable, k9w fails closed and surfaces the error in the API and **Metrics source** tab instead of silently falling back to Helm. |
| Egress to metrics sources | `networkPolicy.metrics` (legacy `networkPolicy.prometheus`) | Not in console | **A / C** | Updates NetworkPolicy immediately. | Required for console-configured metrics sources (and for `metrics.clusters` under `networkPolicy.strict: true`). |
| Per-cluster AI model access (`all` / `selected` / `off`) | None | **Admin > Clusters > Edit > General** (`Shift-r`) | **E** | Untouched in `k9w-clusters` (`ai.cluster.<id>`). | Narrows which configured AI models users may use on that cluster. |

---

## Alerts and chat

<p align="center">
<img src="images/alerts-rules.png" alt="Alert rule configuration in the cluster editor" width="960"><br>
<em>Review the rule defaults and the current settings for this cluster.</em>
</p>

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Primary cluster alerts enable switch | `alerts.enabled` | **Admin > Clusters > Edit > Alerts** (`n`) on `default` | **D** (with **C** RBAC & NetworkPolicy gate) | Applied to `default` only if no console override is stored in `k9w-alerts`. Also gates `<release>-alerts` ClusterRole and default Telegram egress. | Remote clusters always default to `false`. Saving the same value as Helm clears the console override so future upgrades apply again. If `alerts.enabled: false` and no primary alert token/config is set in Helm, `<release>-alerts` ClusterRole is not rendered and k9w surfaces a warning in the API and **Alerts** panel when enabled in the console. |
| Remote cluster alerts enable switch | None | **Admin > Clusters > Edit > Alerts** (`n`) on remote cluster | **E** | Untouched in `k9w-alerts`. | Uses the remote cluster's own credentials/RBAC. |
| Resolved messages of every cluster | `alerts.sendResolved` | **Admin > Clusters > Edit > Alerts > Limits** (`Resolved messages`) | **D** | `true` turns them on for every cluster and locks the switch. | `false` is the chart default: each cluster's own switch decides, off by default. |
| Resolved messages of one channel | `alerts.telegram.clusters.<id>.sendResolved`, `alerts.mattermostCompatible.clusters.<id>.sendResolved` | None (shown read-only on the channel) | **B** | Updates `<fullname>-alerts-config`. `true` or `false` wins over `alerts.sendResolved` and the cluster's switch for that channel. | Unset: the channel follows them. Applies to the primary channel of each type, not to channels added in the console. |
| TLS certificate expiry RBAC gate | `alerts.certificateExpiry` | **Admin > Clusters > Edit > Alerts** (`certexpiry` rule) | **A / C** | Updates `secrets` `list` permission in `<release>-alerts` ClusterRole. | Console rule can be enabled anytime, but checks return `403` on the primary cluster unless `alerts.certificateExpiry: true`. |
| Primary Telegram channel token | `alerts.telegram.clusters.<id>.token` / `existingSecret`, `alerts.telegram.existingSecrets`, legacy `token`/`tokens`/`existingSecret`/`existingTokensSecret` | **Admin > Clusters > Edit > Alerts** (primary `telegram` channel row, token field) | **B** | Updates mounted token file/Secret (reloaded live on pod). Locks token field (`deployment` badge; `409 token_from_file`). | Other fields on the same channel remain console-editable unless also set in Helm. If an older console token is stored in `k9w-alerts`, the API lists `"token"` in `shadowedFields` and **Channels** shows a warning with `<Clear>` (`DELETE /api/admin/clusters/{id}/alerts/channels/{cid}/shadowed`). |
| Primary Telegram channel `chatId`, `name`, `receive` | `alerts.telegram.clusters.<id>.{chatId, name, receive}` | **Admin > Clusters > Edit > Alerts** (primary `telegram` channel row) | **B** | Updates `<fullname>-alerts-config`. Locks each configured field (`deployment` badge; `409 config_from_file`) and blocks removing that channel or using `/link` / Unlink when `chatId` is set. | Per-field locking: setting `chatId` locks the target while `name` stays editable unless set in Helm. Any shadowed console values are flagged in `shadowedFields` with a `<Clear>` button in **Channels**. Removing all Helm Telegram config prunes empty primary stub records on reload instead of leaving a ghost channel row. |
| Primary Mattermost-compatible channel token | `alerts.mattermostCompatible.clusters.<id>.token` / `existingSecret`, `alerts.mattermostCompatible.existingSecrets` (alias `alerts.mattermost.*`) | **Admin > Clusters > Edit > Alerts** (primary `mattermost` channel row, token field) | **B** | Updates mounted token file/Secret. Locks token field (`deployment` badge; `409 token_from_file`). | Same `shadowedFields` warning and `<Clear>` flow as Telegram tokens. |
| Primary Mattermost-compatible `apiUrl`, `wsUrl`, `channelId`, `name` | `alerts.mattermostCompatible.clusters.<id>.{apiUrl, wsUrl, channelId, name}` (alias `alerts.mattermost.*`) | **Admin > Clusters > Edit > Alerts** (primary `mattermost` channel row) | **B** | Updates `<fullname>-alerts-config`. Locks each configured field (`deployment` badge; `409 config_from_file`) and blocks removing the channel. | If `apiUrl` is set in Helm without `channelId`, `apiUrl`/`wsUrl` are locked (`configSource: "file"`) while `channelId` stays console-linkable (`channelSource: "web"`). Console-linked `channelId` is bound to the `apiUrl` it was linked against (`channelBoundUrl`), so changing `apiUrl` in Helm stops using the old console `channelId` (avoiding cross-server posting) until re-linked. Any shadowed console fields are surfaced in `shadowedFields` with `<Clear>`. |
| Legacy Mattermost-compatible `delivery` mode | `alerts.mattermostCompatible.clusters.<id>.delivery` | Superseded by per-channel on/off switches in **Edit > Alerts** | **D** (legacy fallback) | Only used before a cluster's channel list has been saved in the console. | Once you save channels in the console, per-channel `enabled` switches in `k9w-alerts` replace `delivery`; Helm NOTES and `GET /api/admin/clusters/{id}/alerts` warn when `delivery` is set but ignored. |
| Extra alert channels (`ch-…`), per-channel on/off switches | None | **Admin > Clusters > Edit > Alerts > Channels** (`<Add channel>`) | **E** | Untouched in `k9w-alerts`. | You can add multiple Telegram and Mattermost-compatible channels per cluster alongside the Helm-managed primary channel. |
| Alert rules, thresholds, namespace filters, severity, repeat/max-per-hour, group assistant (`chat`, `identity`, `model`, `privateSecrets`, `secretsInChat`, `mmSecretsInChat`) | None | **Admin > Clusters > Edit > Alerts** | **E** | Untouched in `k9w-alerts`. | `privateSecrets` links also require `features.secretReveal` (**D**) to redeem. |
| User chat pairings & account security notices | None | **Profile** (user) & **Admin > Users** (super-admin unpair) | **E** | Untouched in `k9w-alerts`. | Surviving across upgrades. |
| Alert poller, rate limits, public URL, chat egress | `alerts.telegram.pollTimeout`, `alerts.mattermostCompatible.{requestsPerMinute, burst, postsPerMinute, editInterval, suspendDuration}`, `alerts.rateLimit.*`, `alerts.publicURL`, `networkPolicy.telegram`, `networkPolicy.mattermostCompatible` | Not in console | **A / C** | Updates flags and NetworkPolicy on upgrade. | Purely deployment-managed. |

---

## Alertmanager (alerts from Prometheus and vmalert)

| Setting | Where |
|---|---|
| Receiver on, port, allowed senders (`alerts.receiver.*`, `--alerts-listen`) | Helm / flags only |
| Ingest on the web port (`ingress.alertsReceiver.enabled`, `--alerts-ingest-on-main`) | Helm / flags only |
| Webhook egress (`networkPolicy.alertWebhooks`) | Helm only |
| Tokens (ingest, read, silence) | Admin console, per cluster (super-admin); hashes in Secret `k9w-alertmanager` |
| Alerts pull switch | Scoped admins read status. Super-admins change the switch via `PUT /api/admin/clusters/{id}/alerts/pull` with step-up. The switch is in `k9w-clusters` and each snapshot and status are in `k9w-alertmanager`. |
| Routing, receivers, inhibit rules, time intervals | Admin console (form or YAML). `alerts.clusters.<id>.config` locks the top-level sections it sets. Saving a different locked section returns `409 helm_managed`. |
| Receiver bindings (channel IDs and message templates) | Admin console. `alerts.clusters.<id>.bindings` locks the bindings. Saving different locked bindings returns `409 helm_managed`. |
| Silences | Admin console, `:alerts`, API v2 and chat mutes. The shared copy is in `k9w-alertmanager`. |
| History | Admin console and scoped admin API. Events are kept in `k9w-alertmanager`. |

See [Alertmanager](Alertmanager).

## AI

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| AI assistant enable switch | `ai.enabled` | **Admin > AI** switch & **Admin > Server > Features** (`feature-ai`) | **C + D** | Must be `true` in Helm to initialize the AI service. Once `true`, console OFF/ON override in `k9w-settings` wins across upgrades until reset. | Setting `ai.enabled: false` in Helm disables AI completely and locks the console switch (`deployment`). |
| Providers, models, allowed groups, limits, timeouts, instructions | `ai.config` (`--ai-config` / ConfigMap `<fullname>-ai`) | **Admin > AI** | **D (per-field override)** | Untouched fields continue to flow through from `ai.config` on `helm upgrade`; only fields actually changed in **Admin > AI** are stored as overrides in `k9w-ai`. | File-based provider API keys still pass through when `id`, `type`, `baseURL`, and `allowInsecure` match. Clicking **Reset** (`DELETE /api/admin/ai/config`) clears console config overrides back to `ai.config` **without deleting** console shared or personal API keys unless you explicitly opt in (`?resetKeys=true`). Corrupt/invalid stored overrides fail closed instead of silently falling back to `ai.config`, and removed `auth.groups` are flagged in `staleGroups`. |
| Provider API keys from Helm / Secret | `ai.config.providers[].apiKey`, `ai.existingSecret`, `ai.env` | **Admin > AI** (shown as deployment key when matching) | **B / D** | Updates Secret/env on upgrade. | Console shared keys (`key.<id>` in `k9w-ai`) override or fill in keys when saved in the console. |
| Console shared & personal API keys | None | **Admin > AI** (shared keys) & **Profile** (personal keys) | **E** | Untouched in `k9w-ai` on upgrade. | Preserved by **Admin > AI > Reset** by default; pass `?resetKeys=true` (or tick the explicit key-reset option) to also clear keys. |
| AI SSRF CIDRs & egress | `ai.allowCidrs`, `ai.denyCidrs`, `networkPolicy.ai` | Not in console | **A / C** | Updates env vars and NetworkPolicy on upgrade. | Caps every AI provider, including those configured in **Admin > AI**. |
| Conversations & usage counters | None | Assistant panel & **Admin > AI / Statistics** | **E** | Untouched in `k9w-conv-0..15` and `k9w-ai-usage`. | Conversations are kept 7 days; usage 2 days. |

---

## Backup

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Scheduled object-storage backup config (`enabled`, `endpoint`, `region`, `bucket`, `prefix`, `pathStyle`, `schedule`, `keep`, `includeConversations`, `recipients`, `caConfigMap`, `insecureSkipTLSVerify`, `credentials.*`, `webIdentity.*`) | `backup.objectStorage.*` | **Admin > Backup > OBJECT STORAGE** (read-only + Helm snippet) | **A** | Updates flags, env vars, and Secrets on upgrade. | Read-only in-cluster (`409 settings_managed`); editable only in local mode. |
| Manual export, restore, and Run now | None | **Admin > Backup** (`e`, `i`, `n`, `r`) | **E** (actions) | State Secrets are untouched by `helm upgrade`. | Includes `k9w-history-0..7` (including the **Record Secret history** switch) and `k9w-rightsizing` alongside core state Secrets; `k9w-conv-0..15` are included only when `includeConversations` is checked. |
| Backup egress | `networkPolicy.backup` | Not in console | **A / C** | Updates NetworkPolicy on upgrade. | Needed when `networkPolicy.strict: true`. |

---

## Right-sizing

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Per-cluster right-sizing switch | `rightsizing.enabled` | **Admin > Clusters > Edit > General** (`Shift-r`) | **D** (with **C** RBAC gate) | Applied to clusters that have **no** console override in `k9w-clusters` (`metrics.rightsizing.<id>`). Also controls whether Helm renders `<release>-rightsizing` ClusterRole (metrics-server sampling). | Saving the same value as Helm (including via the legacy `PUT /api/admin/rightsizing/enabled` endpoint) deletes the override so the cluster follows Helm again. If `rightsizing.enabled: false` in Helm and the cluster has no Prometheus/VictoriaMetrics source, k9w surfaces a warning in the API and **General** tab that `<release>-rightsizing` RBAC is missing. |
| Sampling interval & retention | `rightsizing.sampleInterval`, `rightsizing.retentionDays` | Not in console | **A** | Updates flags on pod restart. | Applies to built-in metrics-server sampling (`k9w-rightsizing`, included in backups and restore). |
| Sizing report parameters (`headroom`, `horizon`, `pvcStep`, `targetUtil`) | None | Right-sizing report UI | **E** | Untouched in `k9w-clusters` (`metrics.settings`). | Global console settings for right-sizing recommendations. |

---

## Traffic map

| Setting | Where it lives |
|---|---|
| `trafficMap.enabled`, `trafficMap.source` | Helm sets the default; a super-admin changes it per cluster in **Admin > Clusters > Edit > General** (kept in `k9w-clusters`). `enabled: true` or a source other than `auto` in Helm locks that field |
| `trafficMap.obi.*` | Helm only |
| Layout and hidden namespaces of the graph | The browser |

See [Traffic Map](Traffic-Map).

---

## Statistics

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Usage & security statistics data | None | **Admin > Statistics** (`7`) | **E** | Untouched in `k9w-stats` (90-day daily / 48-hour hourly retention hardcoded). | Flushed every 30 s and on graceful shutdown; shared across replicas. |
| Display timezone | `timezone` | **Admin > Server > Network** (`timezone`) & user **Profile** | **D** (server) / **E** (user pref) | Applied only if no console override in `k9w-settings`. | Also affects Audit log, Alerts, History, Backup, and Logs. |

---

## Debug

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Global debug master switch | `features.debug` | **Admin > Server > Debug** (`feature-debug`) | **D** (with **C** RBAC gate) | Applied only if no console override in `k9w-settings`. Also controls `pods/ephemeralcontainers` in `<release>-edit` ClusterRole. | Requires `features.exec` as well. |
| Debug image allowlist, `sysadmin` profile, node role, pod TTL | `debug.images`, `debug.sysadminProfile`, `debug.nodeRole`, `debug.podTTL` | **Admin > Server > Debug** (`debug-images`, `debug-sysadmin-profile`, `debug-node-role`, `debug-pod-ttl`) | **D** | Applied only if no console override exists in `k9w-settings`. | Saving the Helm value or pressing `r` clears the override. |
| Per-cluster debug (`enabled`, `node.enabled`, `node.namespace`) | `debug.clusters.<id>` (and primary fallbacks `debug.node.enabled`, `debug.node.namespace`) | **Admin > Clusters > Edit > Debug** | **D** | Applied only if no console override exists in `k9w-clusters` (`debug.<id>`). | Works on declarative `clusters.remote[]` clusters too. Saving values equal to the Helm deployment default automatically removes the override, and **Reset to deployment** (`DELETE /api/admin/clusters/{id}/debug`) explicitly clears it so future Helm `debug.clusters.<id>` / `debug.node.*` changes flow through again. |
| Debug pod sweeper | `debug.sweeper.enabled` | **Admin > Server > Debug** (read-only Sweeper status block) | **A** | Updates `--debug-sweeper` flag on pod restart. | Deployment-only. |

---

## Server and Admin settings

<p align="center">
<img src="images/admin-server.png" alt="Server configuration in the Admin console" width="960"><br>
<em>Check the source shown next to a setting before changing its deployment value.</em>
</p>

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Log level & display timezone | `logLevel`, `timezone` | **Admin > Server > Network** (`log-level`, `timezone`) | **D** | Applied only if no console override exists in `k9w-settings`. | Both apply live across replicas without restart. Reset (`r`) returns to Helm. |
| State read timeout & unreadable-after threshold | `state.readTimeout`, `state.unreadableAfter` | **Admin > Server > State** (`state-read-timeout`, `state-unreadable-after`) | **D** | Applied only if no console override exists in `k9w-settings`. | Live-editable. If a Helm upgrade lowers `state.unreadableAfter` below a console-overridden `state-read-timeout`, the active pair falls back to Helm with a diagnostic warning in **Admin > Server** while untouched stored keys stay preserved in `k9w-settings`. Decode errors in `k9w-settings` fail loudly (`settings_corrupt`) and never wipe the Secret. |
| External URL, listen address, trusted proxies | `externalURL` (or `ingress.*` / `httpRoute.*`), `trustedProxies` (`listen` fixed to `:8080`) | **Admin > Server > Network** (read-only) | **A** | Updates flags/Ingress/HTTPRoute on upgrade (`409 settings_managed` in console). | Changing the host of `externalURL` invalidates existing passkeys. |
| Exec hard limits & stream recheck | `execMaxLifetime`, `maxShellsPerUser`, `streamRecheckInterval` | Not in console | **A** | Updates flags on pod restart. | Purely deployment-managed. |
| Audit log persistence, webhook & reads | `audit.persistence.*`, `audit.webhook.*`, `audit.reads`, `networkPolicy.audit` | **Admin > Audit log** (`8`, read-only viewer) | **A** | Updates PVC/flags/NetworkPolicy on upgrade. | Without `audit.persistence`, pods keep the latest 5,000 events in memory (cleared on pod restart). |
| Replicas, image, resources, Ingress, Gateway, Pod security, NetworkPolicy, state guard, uninstall policy | `replicaCount`, `image.*`, `resources`, `ingress.*`, `httpRoute.*`, `podSecurityContext`, `securityContext`, `networkPolicy.*`, `stateGuard.enabled`, `uninstall.keepData`, `extraEnv` | Not in console | **A** | Updates Kubernetes manifests directly. | `extraEnv` refuses `K9W_*` variables; use the chart values. |
| User UI preferences (theme, wrap, panel sizes, guide hint, chosen model) | None | User **Profile** / UI controls | **E** | Untouched in `k9w-prefs`. | Per-account state. |

---

## Set by Helm, set in the console

The rule is per **field**, not per block, and there is no unlock step:

- A field the deployment **sets** (in a cluster: a Helm value; outside one: a flag, the environment or the `--ai-config` / `--metrics-config` file) is **disabled** in the Admin Console. Its `Helm` badge (`file`, `flag`, `env` outside a cluster) has a tooltip with the `helm upgrade --set` key to change it. The server refuses a console write that changes it (HTTP 409, code `helm_managed`).
- A field the deployment **does not set** edits directly in the console and is saved as a console value. For documents (Admin > AI, a cluster's metrics source and debug settings) only the fields you change are stored; the others keep following Helm.
- A Helm value equal to k9w's built-in default counts as not set: the chart passes its defaults (which are k9w's) to every install, so those runtime settings (`k9w-settings`) stay editable.
- Feature switches follow the same rule: `feature-ai` (from `ai.enabled`), `alerts.enabled`, `rightsizing.enabled`, `debug.clusters.<id>.*` and the Admin > Server switches are disabled when Helm sets them.
- A console value saved on a Helm-set field by an earlier release still applies (badge `override`) and can be removed with **Reset to Helm** (outside a cluster **Reset to file** / remove the web value); the console offers no way to create new ones.

| Screen | Granularity |
|---|---|
| **Admin > Server / Security / Backup** | Each row (`deploymentSet` in `GET /api/admin/settings`) |
| **Admin > AI** | Each field of the configuration: `providers`, `allowedGroups`, each `limits.*` and `ownKeyLimits.*`, `groupLimits`, `userLimits`, `guard`, `questionLog`, `metrics` (`fileFields` in `GET /api/admin/ai`); the `feature-ai` switch. Shared API keys are separate and unchanged. |
| **Admin > Clusters > Edit** (Metrics source, Debug, General > Right-sizing, Alerts switch) | Each field / switch the deployment sets for the cluster |

Locked values (`🔒 Helm`, e.g. Helm-set alert channel fields or `clusters.remote[]`) were never editable in the console and stay so.

---|---|---|
| **Admin > Clusters > Edit > Metrics source** | The whole source (address, routing, filter, authentication, CA, timeout, TLS) while it is the deployment's (`metrics.clusters.<id>` / `--metrics-config`). **Test** still works. | Tab |
| **Admin > Clusters > Edit > Debug** | The debug switches and namespace while they come from `debug.clusters.<id>` (`--debug-clusters`). Built-in defaults (no Helm value) stay editable. | Tab |
| **Admin > Clusters > Edit > General > Right-sizing** | The switch while Helm turns right-sizing on (`rightsizing.enabled: true`). Off from Helm is the chart default and shows `default`. | Switch |
| **Admin > Clusters > Edit > Alerts** (primary) | The Alerts switch while Helm turns alerts on (`alerts.enabled: true`). Off from Helm is the chart default and shows `default`. | Switch |
| **Admin > Clusters > Edit > Alerts > Limits** | The Resolved messages switch while Helm turns it on (`alerts.sendResolved: true`). | Switch |
| **Admin > Server / Security** | Each row whose source is Helm (a flag, the environment or the file). | Row |
| **Admin > AI** | The `feature-ai` switch (Helm `ai.enabled`), and the whole configuration while it is `ai.config` (`--ai-config`) with no console override. Saving stores only the fields you changed (`_partial`); the others keep following `helm upgrade`, so after the first save the page is editable and shows `override`. Shared API keys are separate (`<Edit>` per provider). | Switch; configuration document |

Locked values (`🔒 Helm`, e.g. Helm-set alert channel fields or `clusters.remote[]`) are different: they cannot be changed in the console at all, only with `helm upgrade`.

---

## What happens when you shrink or remove a Helm value

| Action in `helm upgrade` | Exact effect |
|---|---|
| **Change a Category D default when no console override exists** | New Helm value takes effect immediately after pod rollout. |
| **Change a Category D default when a console override exists** | Console override **wins**; the new Helm value is shadowed until you reset the setting in the console (or set it equal to the new Helm value for `k9w-settings`, `alerts.enabled`, `rightsizing.enabled`, and per-cluster `debug.clusters`). In **Admin > AI**, only overridden fields stay shadowed; untouched `ai.config` fields pick up the new Helm value. |
| **Shrink `auth.sessionAbsoluteTimeout` below a console-overridden `session-idle-timeout`** (or `state.unreadableAfter` below `state-read-timeout`) | The pair fails cross-validation on load, falls back to the Helm values, and surfaces a diagnostic warning in `GET /api/admin/settings` and **Admin > Server / Security** — while untouched overrides stay preserved in `k9w-settings` instead of being silently dropped on save. |
| **Set `ai.enabled: false` after previously toggling `feature-ai` in the console** | AI turns off and the switch locks (`deployment`). Unrelated saves in **Admin > Server / Security** preserve the stored `feature-ai` override in `k9w-settings`. |
| **Remove a group from `auth.groups`** | Users with that group cannot sign in. Existing cluster access rows for that group are **preserved in `k9w-clusters`** and marked stale (`staleGroups` / `!` delete-only rows in **Admin > Clusters > Edit > Access**). AI config surfaces `staleGroups` and fails closed if the stored override becomes invalid instead of silently falling back to Helm `ai.config`. |
| **Remove a namespace from `rbac.accessNamespaces`** | Existing console access rows stay in `k9w-clusters` (shown with `⚠` and preserved on save), new rows for that namespace are rejected (`400 namespace_not_in_helm`) until re-added to `rbac.accessNamespaces`, and Kubernetes immediately returns `403` for that namespace until re-added (or manually granted in the impersonator ClusterRole). With `rbac.accessNamespaces: all-existing`, run `helm upgrade` after creating new namespaces so Helm `lookup` adds them. |
| **Remove a cluster from `clusters.remote[]`** | The declarative cluster disappears. If a console-added cluster with the **same `id`** was previously stored in `k9w-clusters`, it is not auto-deleted — while Helm manages it, k9w flags `shadowedConsoleState: true` and shows a warning with `<Clear shadowed data>` in **Admin > Clusters > Edit > General** so you can clear it before removing the Helm entry. |
| **Remove a Helm alert token, `chatId`, `apiUrl`, or `channelId`** | The field unlocks in **Admin > Clusters > Edit > Alerts**. While Helm locks a field that has an older console value in `k9w-alerts`, k9w flags `shadowedFields` and shows a warning with `<Clear>` in **Channels**. Removing all Helm config for a Helm-only primary channel prunes empty stub records on reload (no ghost channel row). Changing `apiUrl` in Helm stops using a console-linked `channelId` bound to the old server URL until re-linked. |
| **Disable `features.debug`, `rightsizing.enabled`, or `alerts.enabled` in Helm while a console override keeps it ON** | The console override keeps the feature ON in k9w, **but** Helm removes the corresponding ClusterRole (`pods/ephemeralcontainers`, `<release>-rightsizing`, `<release>-alerts`) and/or NetworkPolicy egress — k9w surfaces an inline warning in the API and Admin Console so the missing RBAC/NetworkPolicy is immediately visible. |

## Upgrades vs uninstalls

- **`helm upgrade`**: Safe for all console state. Existing state Secrets are never overwritten, and Kubernetes 1.30+ clusters with `stateGuard.enabled: true` (default) also block accidental external deletion or data-wiping updates. Always keep `values.yaml` in source control rather than relying on `--reuse-values` alone.
- **`helm uninstall`**: By default (`uninstall.keepData: false`), the chart runs a `pre-delete` cleanup Job that **deletes all 38 state Secrets and any chart-created PVCs**. Set `--set uninstall.keepData=true` (or take an encrypted backup in **Admin > Backup** first) if you want to preserve console state across a reinstall.

---

<div align="center">

[← Configuration](Configuration) &nbsp;|&nbsp; [Admin Console →](Admin-Console)

</div>
