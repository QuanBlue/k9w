# Where each setting lives (Helm vs Admin Console)

> Which settings come from Helm values, which live in the k9w Admin Console, what wins, and what `helm upgrade` actually changes.

**On this page:** [Mental model](#mental-model) · [Categories (A–E)](#categories-ae) · [Access & RBAC](#access--rbac) · [Features](#features) · [Clusters](#clusters) · [Alerts and chat](#alerts-and-chat) · [AI](#ai) · [Backup](#backup) · [Right-sizing](#right-sizing) · [Statistics](#statistics) · [Debug](#debug) · [Server and Admin settings](#server-and-admin-settings) · [What happens when you shrink or remove a Helm value](#what-happens-when-you-shrink-or-remove-a-helm-value) · [Upgrades vs uninstalls](#upgrades-vs-uninstalls)

When you deploy k9w with Helm, configuration comes from two places: **Helm values** (flags, environment variables, ConfigMaps, Secrets, RBAC, and NetworkPolicies rendered by the chart) and **the k9w Admin Console** (`:admin`, stored in k9w's fixed-name state Secrets such as `k9w-users`, `k9w-clusters`, `k9w-settings`, `k9w-ai`, and `k9w-alerts`). This page maps every setting across both so you know before running `helm upgrade` or clicking **Save** whether anything can be overwritten, locked, or dropped.

> [!NOTE]
> This page describes **in-cluster (Helm)** deployments. In **local mode** (`k9w serve --users-file ...`), settings that are deployment-only in a cluster (such as `groups`, `listen`, `external-url`, `trusted-proxies`, and `backup.objectStorage.*`) are editable in the Admin Console and saved to `settings.json`.

## Mental model

1. **`helm upgrade` never wipes k9w's state Secrets.** Accounts, access tables, alert rules, console-added clusters, extra alert channels, console overrides, and statistics live in fixed-name Secrets (`k9w-users`, `k9w-clusters`, `k9w-settings`, `k9w-ai`, `k9w-alerts`, `k9w-stats`, …) created once with `helm.sh/resource-policy: keep` and never rendered again on upgrade. Only `helm uninstall` with the default `uninstall.keepData=false` deletes them.
2. **Infrastructure gates stay in Helm (A & C).** Kubernetes RBAC (`rbac.*`, `alerts.certificateExpiry`, `history.secrets`, `rightsizing.enabled` metrics role, `features.debug` ephemeral-containers role), NetworkPolicy egress, SSRF CIDR rules, protected namespaces, and `auth.groups` live only in Helm. Even when a console switch can be turned on live, the cluster will still return `403` or block traffic if Helm did not grant the underlying RBAC or NetworkPolicy.
3. **Declarative Helm objects lock the matching console fields (B).** Setting `clusters.remote[]` locks those clusters in **Admin > Clusters** (`409 cluster_managed`). Setting `alerts.telegram.clusters.<id>` or `alerts.mattermostCompatible.clusters.<id>` locks those specific fields on that cluster's primary channel (`deployment` badge; `409 config_from_file` / `409 token_from_file`). Locked fields always follow Helm on `helm upgrade`.
4. **Runtime defaults can be overridden in the console — and console overrides win over later `helm upgrade`s until reset (D).** Runtime switches (`k9w-settings`), primary cluster `alerts.enabled`, per-cluster `rightsizing.enabled`, per-cluster metrics (`metrics.clusters`), per-cluster debug (`debug.clusters`), and the AI config (`ai.config`) start from Helm. Once saved with a different value in the console, that override stays active across `helm upgrade`s until you reset it (or, for `k9w-settings`, `alerts.enabled`, and `rightsizing.enabled`, save the same value as Helm again).
5. **Removing a Helm value does not erase previously shadowed console data.** If a console cluster, alert token/target, or AI config existed in state Secrets before Helm took over, Helm shadows it without deleting it. Removing the Helm value later can make the old console state active again — check the console before removing a declarative Helm entry.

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
| Group allowlist | `auth.groups` | **Admin > Security** (`groups`, read-only) & **Admin > Users** (read-only group list) | **A / C** | Updates `K9W_GROUPS` and `<release>-impersonate` ClusterRole. | Console cannot create/delete groups (`409 groups_managed`). Removing a group blocks sign-in for accounts carrying it and strips that group's custom access rows in memory (permanently dropped on next cluster save) and from AI `allowedGroups`/`groupLimits`. |
| Per-namespace impersonation & bindings | `rbac.accessNamespaces`, `rbac.accessBindings` | **Admin > Clusters > Edit > Access** (restricted namespace picker + live `✓`/`⚠`/`?` check) | **C** | Updates `k9w:ns:<ns>:{viewer,editor,admin}` in `<release>-impersonate` ClusterRole (and, with `rbac.accessBindings: true`, creates viewer/editor RoleBindings per namespace). | On the in-cluster primary with a known list, the namespace picker offers only `rbac.accessNamespaces` (marking listed-but-missing ones `does not exist`), disables namespace-scoped additions when empty (all-namespaces rows stay available), shows a copyable `helm upgrade` snippet + `rbac.accessBindings: true` note, and the server rejects new rows outside the list (`400 namespace_not_in_helm`). Each saved namespace-scoped row is also checked live (`<Recheck>` / `r`, 2 min cache) so stale rows or missing RoleBindings show `⚠` with fix guidance. Shrinking `rbac.accessNamespaces` keeps existing console rows intact (marked `⚠`, never dropped on save) while Kubernetes immediately returns `403` for removed namespaces. Remote clusters, shared-identity clusters, and unknown lists stay unrestricted. |
| Default ClusterRoleBindings & editor scope | `rbac.createDefaultBindings`, `rbac.defaultBindings`, `rbac.namespaces`, `rbac.editorClusterWide`, `rbac.editorSecrets`, `rbac.viewNodes`, `rbac.nodeHealth` | Not in console (primary RBAC YAML viewer `y` reflects access table) | **A / C** | Updates chart ClusterRoles/RoleBindings immediately. | Caps what `k9w:viewer`, `k9w:editor`, `k9w:admin`, and k9w's ServiceAccount may do on the primary cluster regardless of console access rows. |
| Protected namespaces | `protectedNamespaces`, `protect.releaseNamespace`, `protect.systemNamespaces` | Not in console | **A / C** | Updates flags on pod restart. | Hard server-side gate for every non-`k9w:super-admin` account (including alert chat and AI), regardless of access table or Kubernetes RBAC. |
| Per-cluster access table (primary & console-added clusters) | None (default rows seeded from `auth.groups` only when no table is stored) | **Admin > Clusters > Edit > Access** (`x`) | **E** | Untouched in `k9w-clusters` (except custom rows for a group removed from `auth.groups` are ignored and stripped on next save). | Apply the generated RBAC YAML (`y`) on the target cluster after edits. |
| Declarative remote cluster access table | `clusters.remote[].access` | **Admin > Clusters > Edit > Access** (read-only) | **B** | Replaces the remote cluster's access table in ConfigMap `<fullname>-clusters`. | Console edits return `409 cluster_managed`. |
| Users, passwords, TOTP, passkeys, group assignments | None | **Admin > Users** (and `k9w user` CLI) | **E** | Untouched in `k9w-users` and `k9w-keys`. | Removing a group from `auth.groups` does not delete users, but affected users cannot sign in until an admin edits their groups. Changing `externalURL` host breaks existing passkeys. |
| Session & exec idle timeouts | `auth.sessionIdleTimeout`, `auth.sessionAbsoluteTimeout`, `execIdleTimeout` | **Admin > Security > Sessions** | **D** | Applied only if no console override exists in `k9w-settings`. | Saving a value equal to Helm (or resetting with `r`) removes the override so future upgrades take effect. **Watch out:** lowering `auth.sessionAbsoluteTimeout` below a console-overridden `session-idle-timeout` invalidates and drops both overrides on startup/next save. |
| TOTP issuer name | `auth.totpIssuer` | **Admin > Security** (read-only) | **A** | Updates flag on pod restart; affects new TOTP enrollments only. | Existing authenticator entries are unaffected. |

---

## Features

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Read-only mode | `features.readOnly` | **Admin > Server > Features** (`read-only`) | **D** | Applied only if no console override exists in `k9w-settings`. | Live-editable across replicas without restart. Can be widened (`false`) or narrowed (`true`) at runtime. Saving the Helm value or pressing `r` clears the override. |
| Container exec (shell) | `features.exec` | **Admin > Server > Features** (`feature-exec`) | **D** | Applied only if no console override exists in `k9w-settings`. | Live-editable. Required by both container shell and debug containers. |
| Secret & Helm value reveal | `features.secretReveal` | **Admin > Server > Features** (`feature-secret-reveal`) | **D** | Applied only if no console override exists in `k9w-settings`. | Live-editable. Also required to redeem alert **Private Secret links** (`privateSecrets`). |
| Port forwarding | `features.portForward` | **Admin > Server > Features** (`feature-port-forward`) | **D** (with **C** replica check) | Applied only if no console override exists in `k9w-settings`. | Live-editable unless running `replicaCount > 1` without `k9w-portforwards` Secret. Port-forward origin (`portForwardOrigin`) is Helm-only (**A**). |
| Debug containers master switch | `features.debug` | **Admin > Server > Debug** (`feature-debug`) | **D** (with **C** RBAC gate) | Applied only if no console override exists in `k9w-settings`; also controls `pods/ephemeralcontainers` in `<release>-edit` ClusterRole. | Toggling ON in the console while `features.debug: false` in Helm works for UI/API routing, **but** Helm only adds `pods/ephemeralcontainers` to the primary cluster's `<release>-edit` role when `features.debug: true`. |
| AI assistant master switch | `ai.enabled` | **Admin > Server > Features** (`feature-ai`) & **Admin > AI** switch | **C + D** | If `ai.enabled: false`, AI service does not initialize and the console switch is locked (`deployment`, `409 settings_managed`). If `ai.enabled: true`, console can toggle OFF/ON live in `k9w-settings`. | **Watch out:** flipping `ai.enabled` from `true` to `false` in Helm makes `feature-ai` non-live; saving any other setting in Admin > Server/Security then drops any stored `feature-ai` override from `k9w-settings`. |
| Object change history | `history.enabled`, `history.retentionDays`, `history.maxVersions` | Not in console (viewable via `:history`) | **A / C** | Updates flags and `<release>-history` ClusterRole on upgrade. | Stored in `k9w-history-0..7` (not included in backups). |
| Secret change history | `history.secrets` | **Admin > Security > Object Change History** (`Record Secret history`, `h`) | **C** (Helm) + **E** (console switch) | Updates `secrets` `list`/`watch` rule in `<release>-history` ClusterRole. | Both must be on: Helm `history.secrets: true` grants RBAC, and the console switch (stored in `k9w-history-0`) starts recording key-name diffs (never values). Setting `history.secrets: false` in Helm disables watching Secrets even if the console switch stays on. |
| Pulses 24h history | `pulses.history` | Not in console | **A** | Updates flag and `<release>-pulses` ClusterRole. | When `false`, Pulses samples only while the view is open. |
| Volume usage (`USED`, `%USED`) | `volumeStats.enabled`, `port`, `interval`, `insecureSkipTLSVerify`, `caConfigMap` | Not in console | **A** | Updates flags and dedicated kubelet-stats ServiceAccount/ClusterRole. | Purely deployment-managed. |

---

## Clusters

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Declarative remote clusters (URL, auth, CA, display name, label, color, access) | `clusters.remote[]` | **Admin > Clusters** (row shows `deployment` / read-only) | **B** | Updates ConfigMap `<fullname>-clusters` and credential Secret (reloaded live without pod restart). | Console edits/delete return `409 cluster_managed`. **Important:** per-cluster **Debug**, **Metrics**, **Right-sizing**, **AI models**, and **Alerts** are still configurable on declarative clusters. If a console-added cluster with the same `id` existed in `k9w-clusters`, Helm shadows it without deleting it; removing the entry from `clusters.remote[]` brings the old stored cluster back. |
| Remote cluster SSRF policy | `clusters.allowCidrs`, `clusters.denyCidrs` | Not in console | **A / C** | Updates `K9W_CLUSTER_ALLOW_CIDRS` / `K9W_CLUSTER_DENY_CIDRS` on pod restart. | Applies to every remote cluster (both `clusters.remote[]` and console-added). Narrowing CIDRs on upgrade can block existing console-added clusters until adjusted. |
| Egress to remote clusters | `networkPolicy.egressToClusters` | Not in console | **A / C** | Updates NetworkPolicy immediately. | Required when `networkPolicy.enabled: true` for both declarative and console-added remote clusters. |
| Console-added remote clusters | None | **Admin > Clusters** (`a`, `e`, `Ctrl-d`) | **E** | Untouched in `k9w-clusters` (unless a new `clusters.remote[]` entry uses the same `id`, which shadows it). | Credentials are sealed in `k9w-clusters`. |
| Primary & stored cluster label / color | None (declarative clusters use `clusters.remote[].label` / `color`) | **Admin > Clusters > Edit > General** (`m`) | **E** (primary & stored) / **B** (declarative) | Untouched for primary and console-added clusters; updated from Helm for `clusters.remote[]`. | Used as the cluster display name in alert messages. |
| Per-cluster metrics source (Prometheus / VictoriaMetrics) | `metrics.clusters.<id>` (and legacy `ai.metrics.prometheus`), `metrics.secrets`, `metrics.existingSecrets` | **Admin > Clusters > Edit > Metrics source** (`p`) | **D** | Applied only if no console override exists in `k9w-clusters` (`metrics.cluster.<id>`). | Console Save overrides the Helm metrics source for that cluster. Clicking **Reset / Clear** (`DELETE /api/admin/clusters/{id}/metrics`) removes the override and falls back to Helm. **Watch out:** `allowRawPromQL` is Helm-only (**A**) and is silently forced to `false` whenever any console metrics override exists for that cluster. |
| Egress to metrics sources | `networkPolicy.metrics` (legacy `networkPolicy.prometheus`) | Not in console | **A / C** | Updates NetworkPolicy immediately. | Required for console-configured metrics sources (and for `metrics.clusters` under `networkPolicy.strict: true`). |
| Per-cluster AI model access (`all` / `selected` / `off`) | None | **Admin > Clusters > Edit > General** (`Shift-r`) | **E** | Untouched in `k9w-clusters` (`ai.cluster.<id>`). | Narrows which configured AI models users may use on that cluster. |

---

## Alerts and chat

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Primary cluster alerts enable switch | `alerts.enabled` | **Admin > Clusters > Edit > Alerts** (`n`) on `default` | **D** (with **C** RBAC & NetworkPolicy gate) | Applied to `default` only if no console override is stored in `k9w-alerts`. Also gates `<release>-alerts` ClusterRole and default Telegram egress. | Remote clusters always default to `false`. Saving the same value as Helm clears the console override so future upgrades apply again. **Watch out:** if `alerts.enabled: false` and no primary alert token/config is set in Helm, `<release>-alerts` ClusterRole is not rendered, so turning alerts ON in the console fails with `403`. |
| Remote cluster alerts enable switch | None | **Admin > Clusters > Edit > Alerts** (`n`) on remote cluster | **E** | Untouched in `k9w-alerts`. | Uses the remote cluster's own credentials/RBAC. |
| TLS certificate expiry RBAC gate | `alerts.certificateExpiry` | **Admin > Clusters > Edit > Alerts** (`certexpiry` rule) | **A / C** | Updates `secrets` `list` permission in `<release>-alerts` ClusterRole. | Console rule can be enabled anytime, but checks return `403` on the primary cluster unless `alerts.certificateExpiry: true`. |
| Primary Telegram channel token | `alerts.telegram.clusters.<id>.token` / `existingSecret`, `alerts.telegram.existingSecrets`, legacy `token`/`tokens`/`existingSecret`/`existingTokensSecret` | **Admin > Clusters > Edit > Alerts** (primary `telegram` channel row, token field) | **B** | Updates mounted token file/Secret (reloaded live on pod). Locks token field (`deployment` badge; `409 token_from_file`). | Other fields on the same channel remain console-editable unless also set in Helm. Removing the Helm token later silently re-exposes any older console-saved token stored in `k9w-alerts`. |
| Primary Telegram channel `chatId`, `name`, `receive` | `alerts.telegram.clusters.<id>.{chatId, name, receive}` | **Admin > Clusters > Edit > Alerts** (primary `telegram` channel row) | **B** | Updates `<fullname>-alerts-config`. Locks each configured field (`deployment` badge; `409 config_from_file`) and blocks removing that channel or using `/link` / Unlink when `chatId` is set. | Per-field locking: setting `chatId` locks the target while `name` stays editable unless set in Helm. Removing a Helm `chatId` later silently re-activates any previously linked console `chatId` stored in `k9w-alerts`. |
| Primary Mattermost-compatible channel token | `alerts.mattermostCompatible.clusters.<id>.token` / `existingSecret`, `alerts.mattermostCompatible.existingSecrets` (alias `alerts.mattermost.*`) | **Admin > Clusters > Edit > Alerts** (primary `mattermost` channel row, token field) | **B** | Updates mounted token file/Secret. Locks token field (`deployment` badge; `409 token_from_file`). | Same shadow/resurface behavior on removal as Telegram tokens. |
| Primary Mattermost-compatible `apiUrl`, `wsUrl`, `channelId`, `name` | `alerts.mattermostCompatible.clusters.<id>.{apiUrl, wsUrl, channelId, name}` (alias `alerts.mattermost.*`) | **Admin > Clusters > Edit > Alerts** (primary `mattermost` channel row) | **B** | Updates `<fullname>-alerts-config`. Locks each configured field (`deployment` badge; `409 config_from_file`) and blocks removing the channel. | If `apiUrl` is set in Helm without `channelId`, `apiUrl`/`wsUrl` are locked (`configSource: "file"`) while `channelId` stays console-linkable (`channelSource: "web"`). **Watch out:** changing `apiUrl` in Helm while a console `channelId` is stored pairs the new server URL with the old console channel ID. |
| Legacy Mattermost `delivery` mode | `alerts.mattermostCompatible.clusters.<id>.delivery` | Superseded by per-channel on/off switches in **Edit > Alerts** | **D** (legacy fallback) | Only used before a cluster's channel list has been saved in the console. | Once you save channels in the console, per-channel `enabled` switches in `k9w-alerts` replace `delivery` and Helm changes to `delivery` have no effect. |
| Extra alert channels (`ch-…`), per-channel on/off switches | None | **Admin > Clusters > Edit > Alerts > Channels** (`<Add channel>`) | **E** | Untouched in `k9w-alerts`. | You can add multiple Telegram and Mattermost-compatible channels per cluster alongside the Helm-managed primary channel. |
| Alert rules, thresholds, namespace filters, repeat/max-per-hour, mutes, group assistant (`chat`, `identity`, `model`, `privateSecrets`, `secretsInChat`, `mmSecretsInChat`) | None | **Admin > Clusters > Edit > Alerts** | **E** | Untouched in `k9w-alerts`. | `privateSecrets` links also require `features.secretReveal` (**D**) to redeem. |
| User chat pairings & account security notices | None | **Profile** (user) & **Admin > Users** (super-admin unpair) | **E** | Untouched in `k9w-alerts`. | Surviving across upgrades. |
| Alert poller, rate limits, public URL, chat egress | `alerts.telegram.pollTimeout`, `alerts.mattermostCompatible.{requestsPerMinute, burst, postsPerMinute, editInterval, suspendDuration}`, `alerts.rateLimit.*`, `alerts.publicURL`, `networkPolicy.telegram`, `networkPolicy.mattermostCompatible` | Not in console | **A / C** | Updates flags and NetworkPolicy on upgrade. | Purely deployment-managed. |

---

## AI

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| AI assistant enable switch | `ai.enabled` | **Admin > AI** switch & **Admin > Server > Features** (`feature-ai`) | **C + D** | Must be `true` in Helm to initialize the AI service. Once `true`, console OFF/ON override in `k9w-settings` wins across upgrades until reset. | Setting `ai.enabled: false` in Helm disables AI completely and locks the console switch (`deployment`). |
| Providers, models, allowed groups, limits, timeouts, instructions | `ai.config` (`--ai-config` / ConfigMap `<fullname>-ai`) | **Admin > AI** | **D (whole-document replace)** | Applied **only** while no web config is saved in `k9w-ai` (`source: "file"`). Once an admin saves anything in **Admin > AI**, `k9w-ai` (`source: "web"`) replaces **all** of `ai.config`, and later `helm upgrade` edits to `ai.config` are ignored until Reset. | File-based provider API keys still pass through when `id`, `type`, `baseURL`, and `allowInsecure` match. **Watch out:** clicking **Reset** (`DELETE /api/admin/ai/config`) returns to `ai.config` and **permanently deletes** console shared and personal API keys for any provider missing from (or having a different endpoint in) `ai.config`. |
| Provider API keys from Helm / Secret | `ai.config.providers[].apiKey`, `ai.existingSecret`, `ai.env` | **Admin > AI** (shown as deployment key when matching) | **B / D** | Updates Secret/env on upgrade. | Console shared keys (`key.<id>` in `k9w-ai`) override or fill in keys when saved in the console. |
| Console shared & personal API keys | None | **Admin > AI** (shared keys) & **Profile** (personal keys) | **E** | Untouched in `k9w-ai` on upgrade. | Deleted on **Admin > AI > Reset** for providers not matching `ai.config`. |
| AI SSRF CIDRs & egress | `ai.allowCidrs`, `ai.denyCidrs`, `networkPolicy.ai` | Not in console | **A / C** | Updates env vars and NetworkPolicy on upgrade. | Caps every AI provider, including those configured in **Admin > AI**. |
| Conversations & usage counters | None | Assistant panel & **Admin > AI / Statistics** | **E** | Untouched in `k9w-conv-0..15` and `k9w-ai-usage`. | Conversations are kept 7 days; usage 2 days. |

---

## Backup

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Scheduled object-storage backup config (`enabled`, `endpoint`, `region`, `bucket`, `prefix`, `pathStyle`, `schedule`, `keep`, `includeConversations`, `recipients`, `caConfigMap`, `insecureSkipTLSVerify`, `credentials.*`, `webIdentity.*`) | `backup.objectStorage.*` | **Admin > Backup > OBJECT STORAGE** (read-only + Helm snippet) | **A** | Updates flags, env vars, and Secrets on upgrade. | Read-only in-cluster (`409 settings_managed`); editable only in local mode. |
| Manual export, restore, and Run now | None | **Admin > Backup** (`e`, `i`, `n`, `r`) | **E** (actions) | State Secrets are untouched by `helm upgrade`. | **Note:** `k9w-history-0..7` (including the **Record Secret history** switch) and `k9w-rightsizing` are not included in backups; `k9w-conv-0..15` are included only when `includeConversations` is checked. |
| Backup egress | `networkPolicy.backup` | Not in console | **A / C** | Updates NetworkPolicy on upgrade. | Needed when `networkPolicy.strict: true`. |

---

## Right-sizing

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Per-cluster right-sizing switch | `rightsizing.enabled` | **Admin > Clusters > Edit > General** (`Shift-r`) | **D** (with **C** RBAC gate) | Applied to clusters that have **no** console override in `k9w-clusters` (`metrics.rightsizing.<id>`). Also controls whether Helm renders `<release>-rightsizing` ClusterRole (metrics-server sampling). | Saving the same value as Helm deletes the override so the cluster follows Helm again. **Watch out:** if `rightsizing.enabled: false` in Helm and the cluster has no Prometheus/VictoriaMetrics source, enabling it in the console lacks the `<release>-rightsizing` metrics-server RBAC. |
| Sampling interval & retention | `rightsizing.sampleInterval`, `rightsizing.retentionDays` | Not in console | **A** | Updates flags on pod restart. | Applies to built-in metrics-server sampling (`k9w-rightsizing`, not included in backups). |
| Sizing report parameters (`headroom`, `horizon`, `pvcStep`, `targetUtil`) | None | Right-sizing report UI | **E** | Untouched in `k9w-clusters` (`metrics.settings`). | Global console settings for right-sizing recommendations. |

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
| Per-cluster debug (`enabled`, `node.enabled`, `node.namespace`) | `debug.clusters.<id>` (and primary fallbacks `debug.node.enabled`, `debug.node.namespace`) | **Admin > Clusters > Edit > Debug** | **D** | Applied only if no console override exists in `k9w-clusters` (`debug.<id>`). | Works on declarative `clusters.remote[]` clusters too. **Watch out:** clicking Save writes `debug.<id>` unconditionally (even if values match Helm) and there is currently no Reset button in the UI/API, so once saved for a cluster, future Helm `debug.clusters.<id>` / `debug.node.*` changes are shadowed. |
| Debug pod sweeper | `debug.sweeper.enabled` | **Admin > Server > Debug** (read-only Sweeper status block) | **A** | Updates `--debug-sweeper` flag on pod restart. | Deployment-only. |

---

## Server and Admin settings

| Setting | Helm value | Console place | Category (A–E) | On helm upgrade | Notes |
|---|---|---|---|---|---|
| Log level & display timezone | `logLevel`, `timezone` | **Admin > Server > Network** (`log-level`, `timezone`) | **D** | Applied only if no console override exists in `k9w-settings`. | Both apply live across replicas without restart. Reset (`r`) returns to Helm. |
| State read timeout & unreadable-after threshold | `state.readTimeout`, `state.unreadableAfter` | **Admin > Server > State** (`state-read-timeout`, `state-unreadable-after`) | **D** | Applied only if no console override exists in `k9w-settings`. | Live-editable. **Watch out:** lowering `state.unreadableAfter` in Helm below a console-overridden `state-read-timeout` invalidates and drops both overrides on startup/next save. |
| External URL, listen address, trusted proxies | `externalURL` (or `ingress.*` / `httpRoute.*`), `trustedProxies` (`listen` fixed to `:8080`) | **Admin > Server > Network** (read-only) | **A** | Updates flags/Ingress/HTTPRoute on upgrade (`409 settings_managed` in console). | Changing the host of `externalURL` invalidates existing passkeys. |
| Exec hard limits & stream recheck | `execMaxLifetime`, `maxShellsPerUser`, `streamRecheckInterval` | Not in console | **A** | Updates flags on pod restart. | Purely deployment-managed. |
| Audit log persistence & webhook | `audit.persistence.*`, `audit.webhook.*`, `networkPolicy.audit` | **Admin > Audit log** (`8`, read-only viewer) | **A** | Updates PVC/flags/NetworkPolicy on upgrade. | Without `audit.persistence`, pods keep the latest 5,000 events in memory (cleared on pod restart). |
| Replicas, image, resources, Ingress, Gateway, Pod security, NetworkPolicy, state guard, uninstall policy | `replicaCount`, `image.*`, `resources`, `ingress.*`, `httpRoute.*`, `podSecurityContext`, `securityContext`, `networkPolicy.*`, `stateGuard.enabled`, `uninstall.keepData`, `extraEnv` | Not in console | **A** | Updates Kubernetes manifests directly. | `extraEnv` refuses `K9W_*` variables; use the chart values. |
| User UI preferences (theme, wrap, panel sizes, guide hint, chosen model) | None | User **Profile** / UI controls | **E** | Untouched in `k9w-prefs`. | Per-account state. |

---

## What happens when you shrink or remove a Helm value

| Action in `helm upgrade` | Exact effect |
|---|---|
| **Change a Category D default when no console override exists** | New Helm value takes effect immediately after pod rollout. |
| **Change a Category D default when a console override exists** | Console override **wins**; the new Helm value is shadowed until you reset the setting in the console (or set it equal to the new Helm value for `k9w-settings`, `alerts.enabled`, and `rightsizing.enabled`). |
| **Shrink `auth.sessionAbsoluteTimeout` below a console-overridden `session-idle-timeout`** (or `state.unreadableAfter` below `state-read-timeout`) | The pair fails cross-validation on load; **both** keys revert to the Helm values and are dropped from `k9w-settings` on the next console Save. |
| **Set `ai.enabled: false` after previously toggling `feature-ai` in the console** | AI turns off and the switch locks (`deployment`). The next unrelated Save in **Admin > Server/Security** drops the stored `feature-ai` key from `k9w-settings`. |
| **Remove a group from `auth.groups`** | Users with that group cannot sign in. Custom access rows for that group are ignored at load and permanently dropped from `k9w-clusters` the next time that cluster is saved. AI `allowedGroups`/`groupLimits` drop that group; if that makes the console AI config invalid (for example, `allowedGroups` becomes empty), k9w falls back to Helm `ai.config`. |
| **Remove a namespace from `rbac.accessNamespaces`** | Existing console access rows stay in `k9w-clusters` (shown with `⚠` and preserved on save), new rows for that namespace are rejected (`400 namespace_not_in_helm`) until re-added to `rbac.accessNamespaces`, and Kubernetes immediately returns `403` for that namespace until re-added (or manually granted in the impersonator ClusterRole). |
| **Remove a cluster from `clusters.remote[]`** | The declarative cluster disappears. If a console-added cluster with the **same `id`** was previously stored in `k9w-clusters`, it **silently resurfaces** with its old credentials and access table. |
| **Remove a Helm alert token, `chatId`, `apiUrl`, or `channelId`** | The field unlocks in **Admin > Clusters > Edit > Alerts**. If an older console token, linked group, or Mattermost server/channel was previously stored in `k9w-alerts` before Helm locked it, that old value **silently becomes active again**. If the channel was created purely by Helm and channels were ever saved in the console, a blank stub channel row may remain until removed in the console. |
| **Disable `features.debug`, `rightsizing.enabled`, or `alerts.enabled` in Helm while a console override keeps it ON** | The console override keeps the feature ON in k9w, **but** Helm removes the corresponding ClusterRole (`pods/ephemeralcontainers`, `<release>-rightsizing`, `<release>-alerts`) and/or NetworkPolicy egress, causing `403` or connection timeouts at runtime. |

## Upgrades vs uninstalls

- **`helm upgrade`**: Safe for all console state. Existing state Secrets are never overwritten, and Kubernetes 1.30+ clusters with `stateGuard.enabled: true` (default) also block accidental external deletion or data-wiping updates. Always keep `values.yaml` in source control rather than relying on `--reuse-values` alone.
- **`helm uninstall`**: By default (`uninstall.keepData: false`), the chart runs a `pre-delete` cleanup Job that **deletes all 38 state Secrets and any chart-created PVCs**. Set `--set uninstall.keepData=true` (or take an encrypted backup in **Admin > Backup** first) if you want to preserve console state across a reinstall.

---

<div align="center">

[← Configuration](Configuration) &nbsp;|&nbsp; [Admin Console →](Admin-Console)

</div>
