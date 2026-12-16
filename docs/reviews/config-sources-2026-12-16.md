# Configuration Sources Audit — Silent Drop, Override, and Resurrection Risks

- **Date:** 2026-12-16
- **Scope:** Exhaustive code audit of every setting shared or interacting between the Helm chart (`deploy/helm/k9w/`), CLI flags/env (`cmd/k9w/`, `internal/config/`), and Admin Console runtime stores (`internal/app/`, `internal/clusters/`, `internal/alerts/`, `internal/ai/`, `internal/metricsrc/`, `internal/history/`, `internal/backup/`, `web/src/`).
- **Companion reference:** [`docs/wiki/Configuration-Sources.md`](../wiki/Configuration-Sources.md)
- **Status:** Research & findings only (no Go, web, or chart changes implemented in this branch).

## Summary

| # | Severity | Area | Summary |
|---|---|---|---|
| 1 | **High** | AI (`k9w-ai`) | Saving any change in **Admin > AI** permanently shadows all future Helm `ai.config` upgrades (whole-document replace); clicking **Reset** silently deletes console shared & personal API keys for non-matching providers. |
| 2 | **High** | Clusters & Alerts (`k9w-clusters`, `k9w-alerts`) | Removing a Helm-locked entry (`clusters.remote[]`, or `alerts.*.clusters.<id>` token / `chatId` / `apiUrl` / `channelId` / `receive`) silently resurrects previously shadowed console state. |
| 3 | **High** | Runtime settings (`k9w-settings`) | `runtimesettings.Update` silently drops non-live overrides, cross-validated timeout pairs, and (on decode error) the entire Secret on unrelated console saves. |
| 4 | **Medium** | Access & AI (`auth.groups`) | Removing a group from Helm `auth.groups` silently strips custom access rows on the next cluster save and can silently invalidate the entire console AI config, falling back to `ai.config`. |
| 5 | **Medium** | Per-cluster Debug (`k9w-clusters`) | Saving **Admin > Clusters > Edit > Debug** unconditionally writes an override with no Reset mechanism, permanently shadowing future Helm `debug.clusters.<id>` / `debug.node.*` upgrades. |
| 6 | **Medium** | Metrics (`k9w-clusters`) | Any console metrics override silently disables Helm's `allowRawPromQL`, and a broken console override silently falls back to the Helm metrics source. |
| 7 | **Medium** | Helm RBAC & NetworkPolicy gates | Turning `features.debug`, `rightsizing.enabled`, or `alerts.enabled` ON in the console when `false` in Helm succeeds in the UI/API but lacks the Helm-gated ClusterRole and/or NetworkPolicy egress. |
| 8 | **Medium** | Alerts (`k9w-alerts`) | Removing a Helm-only alert channel leaves a broken ghost stub in `k9w-alerts` if channels were ever saved; Mattermost `apiUrl` (Helm) + `channelId` (console) split-source can silently cross-wire a new server with a stale channel ID. |
| 9 | **Low** | Right-sizing & Legacy Alerts | Legacy `PUT /api/admin/rightsizing/enabled` never clears its override when set equal to Helm; `alerts.mattermostCompatible.clusters.<id>.delivery` silently stops taking effect after any console channel save. |
| 10 | **Low** | Backup & Uninstall | `k9w-history-*` (including the **Record Secret history** console toggle) and `k9w-rightsizing` are omitted from backups; `helm uninstall` defaults to `uninstall.keepData: false`, deleting all 38 state Secrets. |

---

## Detailed Findings

### 1. [High] Saving anything in Admin > AI permanently shadows all Helm `ai.config` upgrades, and Reset wipes console API keys

- **Files:**
  - `internal/ai/state.go:75-87` (`buildState`: `webCfg != nil` replaces entire `file` config)
  - `internal/ai/admin.go:249-275` (`PutConfig`)
  - `internal/ai/store.go:354-400` (`putDoc` and `deleteDoc`)
- **Mechanism:**
  - While `k9w-ai` has no stored `config` entry (`source: "file"`), k9w uses Helm's `ai.config` (`--ai-config`).
  - The moment a super-admin saves any edit in **Admin > AI** (even a single token limit or instruction tweak), `putDoc` writes the entire `ConfigDoc` to `k9w-ai` (`source: "web"`). From that point onward, `buildState` ignores **every** non-key change in Helm's `ai.config` on subsequent `helm upgrade`s — with no startup warning or UI drift indicator when Helm's `ai.config` changes.
  - Conversely, clicking **Reset** (`DELETE /api/admin/ai/config` → `store.deleteDoc` at `internal/ai/store.go:382-400`) deletes `entryConfig` and calls `rebindKeys(data, old, file)`, which **permanently deletes** every console-stored shared API key (`key.<id>`) and every user's personal API key (`ukey.<user>.<id>`) for any provider not present in `ai.config` or having a different `type`/`baseURL`/`allowInsecure`.
- **Suggested fix:**
  - Log a warning at startup (and show a banner in **Admin > AI**) whenever both `ai.config` and a `k9w-ai` web override exist, especially when the file config's hash has changed since the web config was saved.
  - Before executing **Reset** in **Admin > AI**, surface the exact list of shared and personal API keys that will be deleted (and consider an explicit confirmation or per-section overrides instead of whole-document replacement).

---

### 2. [High] Removing a Helm-locked value silently resurrects hidden stale console state

- **Files:**
  - Clusters: `internal/clusters/registry.go:511-515`, `internal/clusters/reload.go:123-127`
  - Alerts: `internal/alerts/channels.go:1034-1042` (`recName = prev.Name`), `internal/alerts/channels.go:1052-1097` (Telegram `prev.Token`, `prev.Link`, `prev.SendOnly`), `internal/alerts/channels.go:1141-1198` (Mattermost `prev.MMToken`, `prev.MM`)
- **Mechanism:**
  - **Clusters:** When an operator migrates a console-added cluster `id=prod` into Helm `clusters.remote[]`, the stored entry in `k9w-clusters` is shadowed in memory (`static` wins in `registry.go:511-515`) but never purged. If the operator later removes `prod` from `clusters.remote[]` intending to decommission it, the old console entry from `k9w-clusters` silently comes back online with stale credentials and an outdated access table.
  - **Alerts:** When `SetChannels` runs while a primary channel field is locked by Helm, it deliberately copies `prev.Token`, `prev.Link`, `prev.SendOnly`, `prev.MMToken`, and `prev.MM` back into `k9w-alerts` unchanged. If a cluster previously had a console-configured Telegram group or Mattermost server/channel before Helm locked it, later removing `chatId`, `token`, `apiUrl`, or `channelId` from Helm values silently re-activates the stale console bot/target and starts sending alerts (or accepting chat commands) there.
- **Suggested fix:**
  - Warn at startup (and in **Admin > Clusters** / **Edit > Alerts**) when a Helm-managed cluster ID or alert field is shadowing a non-empty stored record in `k9w-clusters` / `k9w-alerts`, and offer a one-click "Clear shadowed console data" action (or clear shadowed console fields explicitly during migration).

---

### 3. [High] `runtimesettings.Update()` silently drops non-live overrides, cross-validated timeout pairs, and (on decode error) all overrides in `k9w-settings`

- **Files:**
  - `internal/app/runtimesettings.go:302-310` (non-live keys skipped when `strict == false`)
  - `internal/app/runtimesettings.go:422-462` (cross-validation drops both keys in a failing pair)
  - `internal/app/runtimesettings.go:558-615` (`Update`: rebuilds `cleanNext` from `cleanCur`, resets `curVals` on decode error)
- **Mechanism:**
  - **Non-live key drop:** In `Update()` (`runtimesettings.go:566-573`), `applyOverrides(s.base, curVals, false)` produces `cleanCur`, which omits any key currently considered non-live (e.g., `feature-ai` after a temporary `helm upgrade --set ai.enabled=false`, `feature-port-forward` if `k9w-portforwards` is missing on multi-replica, or a newer setting key during a rollback). Because `next` is seeded from `cleanCur` rather than `curVals`, saving any unrelated setting (such as `log-level` or `timezone`) permanently deletes those keys from `k9w-settings`.
  - **Cross-validated timeout pair drop:** If an admin overrode `session-idle-timeout` (say `2h`) in the console while `auth.sessionAbsoluteTimeout` was `12h`, and a later `helm upgrade` lowers `auth.sessionAbsoluteTimeout` to `1h`, `applyOverrides` (`runtimesettings.go:422-442`) sees `idle > abs` and drops **both** `session-idle-timeout` and `session-absolute-timeout` from `clean` (same for `state-read-timeout` vs `state-unreadable-after` at `444-462`). On the next unrelated console Save, both overrides are permanently erased.
  - **Decode failure wipe:** If `decodeRuntimeDoc` returns an error (`runtimesettings.go:561-564`), `Update` resets `curVals = map[string]string{}` and proceeds to overwrite `k9w-settings` with only the current patch, silently wiping all other stored overrides.
- **Suggested fix:**
  - Fail closed on `decodeRuntimeDoc` error in `Update()` (return an error instead of resetting `curVals`).
  - Preserve untouched unknown/non-live keys in `curVals` when saving unrelated keys (only prune keys explicitly reset or invalidated by the user's edit).
  - When a Helm upgrade causes a cross-validation conflict (e.g., `session-idle-timeout > auth.sessionAbsoluteTimeout`), clamp or reject with a visible admin diagnostic warning rather than silently discarding both overrides.

---

### 4. [Medium] Shrinking Helm `auth.groups` silently strips custom access rows on next save and can invalidate the entire console AI config

- **Files:**
  - Clusters: `internal/clusters/registry.go:521-522, 1117-1118`, `internal/clusters/reload.go:101-107`
  - AI: `internal/ai/admin.go:129-145`
- **Mechanism:**
  - **Access table:** When a group is removed from `auth.groups`, `clusters/reload.go:103-107` strips access rows referencing that group from the in-memory cluster record. Those rows remain in `k9w-clusters` until any unrelated edit is saved for that cluster (for example changing the cluster's label or another access row), at which point the stripped rows are permanently omitted from the written Secret.
  - **AI config:** `internal/ai/admin.go:133-145` calls `d.prune(allowlist)` to strip removed groups from `allowedGroups` and `groupLimits`, and then calls `d.Config(allowlist)`. If pruning causes `d.Config(allowlist)` to fail validation (for example, `allowedGroups` becomes empty because the only allowed group was removed), `webCfg` remains `nil` and k9w **silently falls back to Helm's `ai.config`** (potentially exposing different providers, models, or allowed groups than the admin configured).
- **Suggested fix:**
  - Surface a persistent admin diagnostic warning when stored access rows or AI rules reference groups absent from `auth.groups`, instead of silently falling back from web AI config to `ai.config` or silently dropping rows on unrelated cluster saves.
  - If pruning makes the stored web AI config empty/invalid, disable AI access safely (fail closed) rather than falling back to a potentially wider Helm `ai.config`.

---

### 5. [Medium] Per-cluster Debug override (`Admin > Clusters > Edit > Debug`) permanently shadows Helm with no Reset mechanism

- **Files:**
  - `internal/clusters/debug.go:186-207` (`effectiveDebug`), `internal/clusters/debug.go:256-285` (`SetDebug`)
  - `internal/app/debugapi.go:157-194` (`putClusterDebug`)
- **Mechanism:**
  - Unlike `k9w-settings` (`runtimesettings.go:589-596`), `alerts.enabled` (`alerts/token.go:409-429`), and `rightsizing.enabled` (`metricsrc/sources.go:844-862`), `SetDebug` unconditionally writes `debug.<id>` into `k9w-clusters` even when the submitted values exactly match Helm's `debug.clusters.<id>` / `debug.node.*` defaults.
  - There is no `DELETE` endpoint or UI Reset button to remove `debug.<id>`. Once an admin clicks Save on **Edit > Debug** for a cluster (including declarative `clusters.remote[]` clusters), future `helm upgrade` changes to `debug.clusters.<id>`, `debug.node.enabled`, or `debug.node.namespace` are permanently shadowed for that cluster.
- **Suggested fix:**
  - Delete `debug.<id>` from `k9w-clusters` when the saved values match the deployment default, and expose a Reset-to-deployment action (matching **Metrics source** and **Admin > Server**).

---

### 6. [Medium] Console metrics override silently forces `allowRawPromQL=false`, and broken overrides silently fall back to Helm

- **Files:**
  - `internal/metricsrc/sources.go:503-511` (`allowRawPromQL` zeroed whenever console override is active)
  - `internal/metricsrc/sources.go:422-440, 455-465` (silent fallback to deployment source when stored override fails to load)
- **Mechanism:**
  - If an operator enables `metrics.clusters.<id>.allowRawPromQL: true` in Helm, saving **any** console override in **Admin > Clusters > Edit > Metrics source** (even just rotating a bearer token or adjusting a label filter) silently forces `allowRawPromQL` to `false` for that cluster because `sources.go:503-511` only honors `allowRawPromQL` when the active source comes directly from the file.
  - Additionally, if a stored console metrics record in `k9w-clusters` fails to unmarshal/decrypt, `sources.go:426-438` logs a warning and silently falls back to the Helm deployment source instead of failing closed or alerting the admin.
- **Suggested fix:**
  - Display clearly in **Edit > Metrics source** when `allowRawPromQL` is enabled by Helm and warn before Save that overriding in the console disables it (or expose `allowRawPromQL` as a read-only Helm-gated indicator).
  - Surface a cluster/header diagnostic when a stored metrics override cannot be decoded rather than silently querying the deployment source.

---

### 7. [Medium] Enabling `features.debug`, `rightsizing.enabled`, or `alerts.enabled` in the console without Helm flags leaves RBAC and NetworkPolicy missing

- **Files:**
  - `deploy/helm/k9w/templates/rbac-bindings.yaml:60-64` (`pods/ephemeralcontainers` only added when `features.debug: true`)
  - `deploy/helm/k9w/templates/rbac.yaml:126, 159-163` (`<cluster>-alerts` ClusterRole only rendered when `alerts.enabled` / primary deployment alert config / `alerts.certificateExpiry`)
  - `deploy/helm/k9w/templates/rbac.yaml:344` (`<cluster>-rightsizing` metrics-server ClusterRole only rendered when `rightsizing.enabled: true`)
  - `deploy/helm/k9w/templates/networkpolicy.yaml:7-16` (Telegram / Mattermost egress gated on Helm alert values)
- **Mechanism:**
  - All three switches are live-editable in the console (`Category D`), and saving them ON succeeds with `200 OK`.
  - However, if the corresponding Helm values were left `false` (or later flipped to `false` during a `helm upgrade` while console overrides keep them ON), Helm does not render (or deletes) the required ClusterRoles and NetworkPolicy egress rules. Users then hit Kubernetes `403 Forbidden` or egress timeouts despite the feature showing as enabled in the Admin Console.
- **Suggested fix:**
  - Check or probe the required RBAC/capability when toggling these switches ON in-cluster and display a clear inline warning in the console naming the Helm value needed (`features.debug=true`, `rightsizing.enabled=true`, `alerts.enabled=true`, `alerts.certificateExpiry=true`, `networkPolicy.*`).

---

### 8. [Medium] Ghost stub alert channel left after Helm removal, and Mattermost `apiUrl`/`channelId` split-source cross-wiring

- **Files:**
  - Ghost stub: `internal/alerts/channels.go:623-653`, `internal/alerts/channels.go:1044-1198` (`SetChannels` writes a `ChannelRecord` for `id: "telegram"` / `"mattermost"` even when all config comes from file)
  - Split-source Mattermost: `internal/alerts/channels.go:547-555`, `internal/alerts/channels.go:1173-1182`
- **Mechanism:**
  - **Ghost stub:** If a cluster's primary Telegram or Mattermost channel is configured solely in Helm and an admin ever saves **Edit > Alerts > Channels** (e.g., to add a second channel or toggle `enabled`), `SetChannels` persists a stub `ChannelRecord` (`id: "telegram"` or `"mattermost"`, with nil token and nil link/config) into `k9w-alerts`. If the operator later removes that channel from Helm values, the empty stub stays behind in `k9w-alerts` and appears as a broken unconfigured channel in the console until manually deleted.
  - **Split-source Mattermost:** If a console Mattermost channel was previously configured with `(apiUrl: A, channelId: C1)` and Helm later sets `apiUrl: B` without `channelId`, `channels.go:547-555` combines Helm's `apiUrl: B` with stored console `channelId: C1`, sending alerts to the wrong server/channel combination. The reverse happens if an admin links `channelId: C2` against Helm's `apiUrl: B` and Helm later removes `apiUrl: B`: the stored `prevMM.APIURL` (`A`) resurfaces paired with `C2`.
- **Suggested fix:**
  - When a primary channel has no console-owned fields (only file-owned fields + default `enabled: true`), avoid persisting an empty stub — or prune empty primary stubs on load when no matching file config exists.
  - Bind stored Mattermost `channelId` to the `apiUrl` it was linked against (similar to `providerFP` binding for AI keys in `internal/ai/state.go:95-103`) so changing `apiUrl` invalidates a mismatched `channelId` instead of cross-wiring them.

---

### 9. [Low] Legacy `PUT /api/admin/rightsizing/enabled` never clears its override, and legacy Mattermost `delivery` silently stops applying

- **Files:**
  - Right-sizing legacy endpoint: `internal/metricsrc/sources.go:771-780` (`SetRightSizingEnabled` always writes `metrics.rightsizing` even when equal to Helm default) vs per-cluster `SetClusterRightSizing` at `internal/metricsrc/sources.go:844-862` (deletes override when equal to Helm default).
  - Mattermost `delivery`: `internal/alerts/channels.go:234-242`, `internal/alerts/channels.go:1247-1254`, `internal/alerts/mm_config.go:501-506`.
- **Mechanism:**
  - Callers using the legacy global right-sizing toggle endpoint (`SetRightSizingEnabled`) leave a permanent override even when toggling back to Helm's value, shadowing future `rightsizing.enabled` Helm upgrades.
  - Once any channel list is saved in **Edit > Alerts**, `c.initialized` becomes `true`, and `isEnabledForDelivery` ignores `st.Delivery`. Subsequent Helm upgrades changing `alerts.mattermostCompatible.clusters.<id>.delivery` silently have no effect.
- **Suggested fix:**
  - Have `SetRightSizingEnabled` clear the override when matching the Helm default (mirroring `SetClusterRightSizing`), or deprecate/remove the legacy endpoint.
  - Emit a Helm `NOTES.txt` / startup warning if `alerts.mattermostCompatible.clusters.<id>.delivery` is set while `cluster.<id>.channels` is already initialized in `k9w-alerts`.

---

### 10. [Low] `k9w-history-*` (including **Record Secret history**) and `k9w-rightsizing` are omitted from backups, and `helm uninstall` defaults to deleting all state

- **Files:**
  - Backup inventory: `internal/backup/env.go:63-79`
  - Secret history switch storage: `internal/history/secrets.go:26, 68-96` (stored in `k9w-history-0`, not `k9w-settings`)
  - Uninstall hook: `deploy/helm/k9w/values.yaml:392` (`uninstall.keepData: false`), `deploy/helm/k9w/templates/uninstall.yaml:13-187`
- **Mechanism:**
  - Because the **Record Secret history** toggle (`Admin > Security > Object Change History`) is stored inside `k9w-history-0` rather than `k9w-settings`, and `k9w-history-*` is intentionally excluded from backups (`backup/env.go:63-79`), restoring a backup silently resets **Record Secret history** back to `false` (and loses right-sizing samples in `k9w-rightsizing`).
  - Operators accustomed to `helm.sh/resource-policy: keep` on state Secrets can be caught off guard by `helm uninstall` running the `pre-delete` cleanup Job by default (`uninstall.keepData: false`) and wiping all 38 state Secrets.
- **Suggested fix:**
  - Move the **Record Secret history** boolean setting into `k9w-settings` (which is backed up in `PartRuntime`) while keeping the bulk history payloads in `k9w-history-0..7`.
  - Document the `uninstall.keepData: false` behavior prominently in `NOTES.txt` on install/upgrade (and consider whether `keepData: true` is a safer default for operators).
