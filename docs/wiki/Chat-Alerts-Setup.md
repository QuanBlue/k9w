# Chat alerts and assistant setup (Telegram and Mattermost-compatible)

> Send per-cluster Kubernetes alerts and run k9w's read-only AI assistant in Telegram or a Mattermost-compatible chat platform.

> [!NOTE]
> Alerts now go through the Alertmanager engine of each cluster: routing tree, silences, inhibition and history, and alerts from Prometheus and vmalert next to the built-in rules. Bind the channels below to receivers in **Routing**. See [Alerts from Prometheus and VictoriaMetrics](Alertmanager).

**On this page:** [Overview](#overview) · [Concepts](#concepts) · [Telegram, step by step](#telegram-step-by-step) · [Mattermost-compatible, step by step](#mattermost-compatible-step-by-step) · [Helm examples](#helm-examples) · [Using it](#using-it) · [Limits and safety](#limits-and-safety) · [Troubleshooting](#troubleshooting)

## Overview

<p align="center">
<img src="images/alerts-channels.png" alt="Empty Channels list with Add channel" width="960"><br>
<em>Go to Admin → Clusters → Edit → Alerts → Channels. Select Add channel to choose a chat service.</em>
</p>

k9w sends per-cluster Kubernetes alerts and runs an optional read-only Kubernetes AI assistant directly in chat. The [alert rules](#alert-rules) have separate switches and thresholds for each cluster.
Use **Sources** for incoming [Prometheus-compatible alerts](Alertmanager). Use **Channels** for outgoing notifications. The overview lists each destination and its enabled state. Select **Open** to change one channel. **Test all** sends test notifications, so use it when recipients expect them. Check **Delivery log** for the result per destination.

Each cluster can have **many alert channels** (up to 16 per cluster): **Telegram**, **Mattermost-compatible**, or several channels of the same type side by side.
The default receiver sends to every enabled channel on the cluster. Custom routing sends to the channels bound to its receivers. A failure on one channel leaves the other channels eligible to send.
All connections are outbound from k9w (HTTPS plus Telegram long polling or a Mattermost-compatible WebSocket) — nothing has to reach k9w from the chat server.
Configure channels live in **Admin > Clusters > Edit > Alerts** (`n`), declaratively in Helm (`alerts.telegram.clusters` / `alerts.mattermostCompatible.clusters`), or mix both (for example primary channel URLs and tokens in Helm, extra channels added in Admin).
Read [Security](Security) and [docs/security.md](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#mattermost-compatible-alerts) before enabling alerts: alert summaries and assistant answers leave your cluster to the chat server.

### Which setup do I need?

| Channel | Where to configure | Alert target | Best for |
|---|---|---|---|
| **Telegram** | Admin console (`Admin > Clusters > Edit > Alerts`, `n`) | **Add to Telegram group** (one tap) or a one-time `/link` code, or a numeric Chat ID picked from **Groups this bot sees** | Quickest start; token sealed in `k9w-alerts` (or `alerts.json`), no Helm edits after enabling `alerts.enabled: true` |
| **Telegram** | Helm (`alerts.telegram.clusters`) | Group linked by `/link`, or declarative `chatId` | GitOps / existing Kubernetes Secrets (`existingSecret` or `existingSecrets`) for the cluster's primary Telegram channel |
| **Mattermost-compatible** | Admin console (`Admin > Clusters > Edit > Alerts`, `n`) | Channel linked by `@<bot> link <code>`, or manual 26-char Channel ID | Fast setup on a Mattermost-compatible platform without editing Helm values (open `networkPolicy.mattermostCompatible.enabled: true` in cluster) |
| **Mattermost-compatible** | Helm (`alerts.mattermostCompatible.clusters`) | Channel linked later by `@<bot> link <code>` (omit `channelId`), or declarative `channelId` | Declarative URLs/tokens in GitOps for the cluster's primary Mattermost-compatible channel; omitting `channelId` keeps link-code linking editable in Admin |
| **Telegram or Mattermost-compatible** | Admin console or Helm | **None (DM-only mode)** — omit group / `channelId` | Personal pairing (`Profile > Chat apps`), account security notices, private TOTP-unlocked assistant DMs and one-time Secret links without noisy channel alerts |
| **Multiple channels** | Admin console, Helm, or mixed | Any mix of enabled Telegram and/or Mattermost-compatible channels (including multiple of the same type) | Sending alerts to several teams/rooms, migrating between chat platforms, or keeping a backup channel while one fails |

## Concepts

- **Per-cluster configuration (`default` = primary cluster):** Every cluster known to k9w — `default` for the cluster k9w runs in, plus each remote cluster's ID (such as `prod` or `staging`) — has its own **Alerts** enable switch, **Channels** list, rules, repeat/hourly limits, assistant settings, and **Delivery log**. `alerts.enabled` (`--alerts`) sets only the **default** of the primary cluster's switch (remote clusters default to off); toggling a cluster's switch in Admin overrides it live across all replicas without a restart. Several clusters or channels can share a bot token and/or group/channel: k9w runs one poller or WebSocket per unique bot token and tags alerts `[<cluster-id>]`.
- **Channels list (`Admin > Clusters > Edit > Alerts`):** Starts with the cluster's **Alerts** enable switch. When on, the **CHANNELS** list appears with **`<Add channel>`** (up to 16 channels per cluster; several channels of the same type are allowed). Each row has an optional **Name**, a **Type** (`Telegram` | `Mattermost-compatible`) showing only that type's fields, a per-channel on/off switch, a per-channel test button (`▶`), and a remove button (`×`, disabled on deployment-file channels). Option help sits behind `ⓘ` tips (hover, focus, or tap).
- **Fan-out, failure isolation, and delivery log:** The default receiver and **`Test all`** / <kbd>t</kbd> use every enabled, linked channel on the cluster. Custom routing uses the bindings of the matching receivers. One failing channel does not block delivery to the other channels, and **DELIVERY LOG** shows each attempt (`sent`, `failed`, or `held`) with its target channel.
- **Automatic migration:** Existing single-channel configurations (Telegram and/or Mattermost-compatible, including the legacy `"both"` delivery setting) migrate automatically on read/write into 1 or 2 channels in the **Channels** list without manual steps.
- **How Helm / deployment config maps:** Deployment values (`--alerts-config`, `--alerts-telegram-token-file`, `--alerts-telegram-tokens-dir`, `--alerts-mattermost-tokens-dir`, or Helm `alerts.telegram.clusters.<id>`, `alerts.mattermostCompatible.clusters.<id>`, and `existingSecrets`) populate the cluster's primary `telegram` and/or `mattermost` channel (marked `deployment`). File-owned fields (tokens, `chatId`, `apiUrl`/`wsUrl`, and `channelId` when set) appear read-only and that deployment channel cannot be removed or have its type changed in the console, while you can still toggle its per-channel switch, edit its name, link `channelId` by code if omitted in Helm, and add extra console-managed channels alongside it. Legacy `delivery` (`alerts.mattermostCompatible.clusters.<id>.delivery`) still restricts unmigrated/default settings until channels are saved in the console.
- **Bot token:** Authenticates k9w to Telegram or the Mattermost-compatible API. Console tokens are write-only, sealed per channel with AES-256-GCM bound to the cluster and channel IDs in Secret `k9w-alerts` (or `alerts.json` in local mode), and never returned by any API route or written to logs. Deployment tokens supplied through Helm (`token`, per-cluster `existingSecret`, or top-level `existingSecrets`) **win** over console tokens on the primary channel (`409 token_from_file`).
- **Alert target:** The Telegram chat (a negative integer `chatId` for a group/supergroup, or positive for a private chat with the bot) or Mattermost-compatible channel (26-character lowercase alphanumeric `channelId`) that receives cluster alerts and hosts group/channel assistant questions.
- **Link code:** A one-time 8-character code displayed without hyphens, generated per channel via **`Link code`** in **Admin > Clusters > Edit > Alerts** (valid 10 minutes, locked out after 10 wrong attempts, shown once). On Telegram, open **Add to Telegram group** next to the code, or send `/link <CODE>` in the group; in a Mattermost-compatible channel send `@<bot> link <CODE>` (optional hyphens are tolerated only on Mattermost-compatible channels). Claiming a code binds only that matching channel without touching any other channel.
- **Direct-message-only (DM-only) mode:** Configure a Mattermost-compatible API URL and bot token without a `channelId` (or unlink an existing channel with `×`), or configure a Telegram bot token without linking a group. Cluster alerts are not posted to any channel and the Mattermost-compatible bot stays silent in channels (except for `@<bot> link <CODE>`), while personal pairing, account security notices, private TOTP-unlocked assistant DMs, change proposals and one-time Secret links all work.
- **Personal pairing (`Profile > Chat apps`, `:telegram`):** Each k9w user can independently pair one Telegram account and/or one Mattermost-compatible account. Generate a 10-minute code in **Profile > Chat apps**, send `/pair <CODE>` (Telegram) or `pair <CODE>` (Mattermost-compatible) in a **direct message** to the bot, then confirm the displayed chat identity in k9w (step-up 2FA). Once paired on either channel, **Security messages** (new browser sign-in, password/2FA/passkey/recovery-code changes, lockouts, admin account changes) go to every paired private chat by default — independent of cluster alert switches and TOTP.
- **What the assistant can and cannot do:**
  - Requires `ai.enabled: true` (`--feature-ai`), a model with a shared key, the cluster's AI policy not `off`, and **Group questions** (`chat`) turned on for the cluster.
  - **In a group or channel:** Runs under the cluster's group identity (`_telegram` on primary, `_telegram-<cluster>` on remote) with a super-admin-chosen role (`viewer` default, `editor`, or `admin` — never `cluster-admin` or `super-admin`) and an optional namespace allowlist. Strictly **read-only** (`GET` only): no writes, no shell, no proposals, no Secrets, no Helm values/manifests, and protected namespaces plus k9w's own objects are hidden. Answers follow the language of the question.
  - **In a private DM:** After pairing and sending a **6-digit authenticator code (TOTP)** (opening a fixed 30-minute window; passkeys cannot be used in chat), the assistant runs under **your own k9w Kubernetes identity** (following your **Profile > AI** answer language preference). It still cannot write or read Secrets, but it can prepare **change proposals** (scale, restart, delete, YAML edit, Helm rollback) that you inspect and approve or reject in k9w — never applied directly in chat.
- **Secrets only via one-time link (and why):**
  - Group and channel chats **never** reveal Secret values, whoever asks.
  - In a TOTP-unlocked private DM — when both `features.secretReveal` (`--feature-secret-reveal`) and per-cluster **Private Secret links** (`privateSecrets`, off by default) are enabled — requesting a Secret returns a **one-time 60-second `#tgsecret=<token>` browser link**. Opening it and pressing **Show Secret** re-checks your pairing, open 30-minute window, cluster access, Kubernetes RBAC and live switches before showing the values in your browser.
  - **Why Mattermost-compatible channels send a link by default:** On Mattermost-compatible platforms, the platform account that owns the bot can read a log of every message the bot ever sent, deleted posts included. k9w therefore posts no Secret values, OTP seeds or bot tokens to a Mattermost-compatible channel or DM by default — it ignores the Telegram-only **Secrets in private chat** (`secretsInChat`) switch and sends a one-time k9w link. A super-admin can turn on `mmSecretsInChat` per cluster to send the values in a DM post deleted after a minute, accepting that the bot owner can still read it and that a proxy or web firewall may refuse it.

Telegram’s mute buttons and the `mute` reply command in Mattermost-compatible channels create object silences for built-in alerts. Active mutes from before the upgrade are moved to silences. See [Silences](Alertmanager#silences).

## Alert rules

<p align="center">
<img src="images/alerts-rules.png" alt="Rules list with severity and namespace controls" width="960"><br>
<em>Check which rules are enabled and which namespaces they cover before testing delivery.</em>
</p>

| Rule | Default | When it fires |
|---|---|---|
| Crash loop | On | A container keeps restarting. |
| OOM killed | On | A container ran out of memory in the last hour. |
| Pod failed | On, 10 minutes | A pod stays in phase Failed. |
| Image pull failing | On, 5 minutes | A container keeps waiting with an image pull error. |
| Pod pending | On, 15 minutes | A pod stays Pending without an image pull error. |
| Workload unavailable | On, 10 minutes | A Deployment, StatefulSet or DaemonSet stays short of ready or available replicas. Paused Deployments are skipped. |
| Autoscaler at maximum | Off, 30 minutes | A HorizontalPodAutoscaler stays at or above its maximum replica count. |
| Job failed | On | A Job finished with a Failed condition in the last 24 hours. |
| CronJob not running | Off, 30 minutes of extra grace | An active CronJob misses two scheduled starts plus its starting deadline and the configured grace. |
| Node not ready | On, 5 minutes | A node stays NotReady. |
| Node under pressure | On | A node reports memory, disk or PID pressure. |
| Volume almost full | Off, 90% | A volume reaches the usage threshold. Requires `volumeStats.enabled` on the primary cluster. |
| Volume claim pending | On, 10 minutes | A persistent volume claim stays Pending. |
| Certificate expiring | Off, 14 days | A TLS certificate is about to expire or has expired. Requires permission to list Secrets. |
| Suspected attack | On | k9w flags suspicious activity in the cluster. |
| Rollout stuck | On | A Deployment reports that its rollout exceeded its progress deadline. |
| Service has no endpoints | On, 5 minutes | A Service with a pod selector has no ready endpoints. ExternalName Services and Services without selectors are skipped. |
| Volume filling up | On with a metrics source, 24 hours | A six-hour trend predicts a volume claim or node filesystem will fill within the configured window. If Volume almost full is enabled, a claim already at that rule's usage threshold is skipped. For nodes, the alert shows the soonest-filling filesystem. |
| Cluster unreachable | On, 5 minutes | A managed cluster stops answering k9w's health check. Configure this rule on the primary cluster. k9w sends it through the primary cluster's channels and the unreachable cluster's own enabled channels. |
| k9w backup failed | On with object storage backups, 26 hours | The last scheduled k9w state backup to object storage failed, or the newest successful backup is older than the threshold when a schedule is set. Configured on the primary cluster and sent through the primary cluster's channels only. |
| Alert source silent | Off, 15 minutes | External alerts stopped arriving after k9w saw them within the last day. An always-firing alert such as Watchdog makes this check useful. |

Set each rule’s **Severity** to `critical`, `warning` or `info`. The default is `critical` for Node not ready, Suspected attack, Cluster unreachable and k9w backup failed, and `warning` for the other rules.

Namespace include and exclude filters apply to namespaced rules. For time thresholds, k9w uses the Kubernetes timestamp when available and otherwise measures from the first check that saw the condition.

## Telegram, step by step

### 1. Create the bot in Telegram

1. Open a chat with `@BotFather` in Telegram and run `/newbot`.
2. Pick a display name and username (ending in `bot`), and copy the bot token (`123456:ABC...`).
3. **Optional — plain `@botname` mentions:** By default, BotFather's **Privacy mode** is on, so a bot in a group receives only slash commands (`/ask`, `/link`, `/new`, `/help`) and replies to its own messages. To answer plain `@botname` mentions too, disable privacy mode with `/setprivacy` (or make the bot a group admin), then remove and re-add the bot to the group.
4. **Optional — delete leaked codes:** If someone accidentally pastes `/pair <code>` or a 6-digit TOTP code in a group, k9w immediately voids the pair code and tries to delete the message. Give the bot group admin permission to **delete messages** if you want automatic cleanup.

### 2. Configure in the Admin console

<p align="center">
<img src="images/alerts-telegram.png" alt="Telegram channel form with bot token and group fields" width="960"><br>
<em>Choose Telegram. Test the bot token before linking the group. Keep the token out of screenshots and chat.</em>
</p>

> [!NOTE]
> Inside a Kubernetes cluster, set `alerts.enabled: true` in Helm (even if you store the bot token in the console) so the chart creates the primary cluster's read-only ClusterRole for alert checks and opens `networkPolicy.telegram` egress on port `443`.

1. Sign in as a `k9w:super-admin` and open **Admin > Clusters** (`:admin clusters`).
2. Select a cluster and press <kbd>n</kbd> (or click **edit** → **Alerts** tab).
3. Under **ALERTS**, turn **Alerts** on (`[x] on`).
4. Under **CHANNELS**, click **`<Add channel>`** (or edit an existing Telegram channel row):
   - Give it an optional **Name** (shown in the console and **DELIVERY LOG**), keep **Type** set to **Telegram**, and keep the channel's on/off switch on (`[x] on`).
   - Paste the token into **Bot token** and click **`Test`** to verify it via Telegram `getMe` without saving yet.
5. Link the chat in **Group / chat** using one of these methods (console linking is recommended: unlike a Helm `chatId`, it follows the group when Telegram turns it into a supergroup):
   - **Option A — Add to Telegram group (one tap, recommended):** leave **Group / chat** empty, press <kbd>s</kbd> (**Save**) and complete 2FA step-up (sealing the token per channel in `k9w-alerts`), then click **`Link code`** on that channel row (or press <kbd>l</kbd> when focused on the row). Click **Add to Telegram group ↗** in the box that appears: Telegram asks which group to add the bot to, adds it as a group admin, and the bot links that group by itself (it receives `/start@<bot> <CODE>` there, handled exactly like `/link <CODE>`). The link asks Telegram for one admin right, **Delete messages**: any admin right lifts privacy mode in the group (so `/ask @<bot> …` reaches the bot when several bots share it), and k9w uses this one to delete a sign-in code posted in the group by mistake. You can untick it in Telegram's dialog; the bot then joins without that clean-up.
   - **Option B — One-time link code:** as in Option A, but add the bot to the group yourself and send the code in it:

     ```text
     /link <CODE>
     ```

     The bot replies with a confirmation showing the cluster ID and available commands.
   - **Option C — Paste the Chat ID (no command needed):** add the bot to the group, send any message there, then pick the group under **Groups this bot sees** (below **Group / chat**; super-admins only) and click **Use**, or type the numeric **Chat ID** (e.g. `-1001234567890`; negative for a group/supergroup, positive for a private chat with the bot). Press <kbd>s</kbd> (**Save**) and complete 2FA step-up.
     - **Why not copy it from Telegram Web:** a supergroup's chat ID starts with `-100`, but [web.telegram.org](https://web.telegram.org) addresses leave that out (`#-1234567890` for chat `-1001234567890`), so a copied ID is easily wrong. **Groups this bot sees** lists the real IDs. The bot must already be a member of that chat.
     - Clearing the Chat ID input of a web-linked channel and saving unlinks it.

   Under **Group / chat**, a linked channel shows a status line for its chat: `✓`/`✗` token valid · bot is in the group · bot is admin (or privacy mode off) · chat ID seen · last message received. `?` means k9w cannot tell yet (for example a group that has not written since k9w started), not a failure.
6. If the bot answers **Chat not linked** in a group, the answer names the chat (title and ID) and links to k9w Admin: link it there with one of the options above.
7. Back in k9w, click **`▶`** on that channel row (or **`Test all`** / press <kbd>t</kbd>) to send a test message. Repeat steps 4–7 if you want additional Telegram channels on the same cluster.

> [!TIP]
> A `k9w:cluster-admin` cannot set or clear bot tokens, link/unlink groups or change assistant settings, but can view alert status, toggle the cluster's switch, edit rules and limits, and press <kbd>t</kbd> to send a test message.

### 3. Configure in Helm

Put per-cluster tokens and optional declarative group `chatId`s under `alerts.telegram.clusters.<id>` (or mount one shared Secret with `alerts.telegram.existingSecrets`):

- `alerts.telegram.clusters.<id>.token` — inline bot token, moved by the chart into Secret `<fullname>-alerts-tokens` (never in a ConfigMap). Keep values files with tokens out of git, or pass `--set alerts.telegram.clusters.default.token="$TOKEN"`.
- `alerts.telegram.clusters.<id>.existingSecret` + optional `secretKey` (default `token`) — per-cluster existing Secret in the release namespace (excludes inline `token`).
- `alerts.telegram.clusters.<id>.chatId` — optional negative integer group chat ID (for example `-1001234567890`). Rendered into ConfigMap `<fullname>-alerts-config`, wins over `/link`, appears read-only as `Set in the deployment (Helm)` in Admin, and resolves the group title lazily via `getChat`. Prefer linking from the console: a Helm `chatId` does not follow a group migration (see [When a group becomes a supergroup](#when-a-group-becomes-a-supergroup)).
- `alerts.telegram.clusters.<id>.receive` — optional, default `true`. `false` makes the channel send-only (see [One bot for several k9w installs](#one-bot-for-several-k9w-installs)); it needs `chatId`.
- `alerts.telegram.clusters.<id>.sendResolved` — optional. `true` or `false` decides whether this channel gets a message when an alert resolves; unset follows `alerts.sendResolved` and the cluster's **Resolved messages** switch (off by default).
- `alerts.telegram.existingSecrets` — one existing Secret in the release namespace whose keys are cluster IDs (`default`, `prod`, ...). Excludes inline `clusters.<id>.token` (and legacy `token`/`tokens`). Setting `existingSecrets` also creates the primary cluster's alert ClusterRole because the Secret may hold a `default` key (keep `alerts.enabled: true` if you want the primary cluster's switch on by default).

See [Helm examples](#helm-examples) below for complete verified manifests.

### When a group becomes a supergroup

Telegram turns a basic group into a supergroup, with a new chat ID starting with `-100`, when it needs supergroup features, for example when you make a bot a group admin with some rights or enable the chat history for new members. The old chat ID stops working.

- **Linked from the console** (**Add to Telegram group**, `/link`, or a Chat ID saved in the console): k9w moves the channel to the new chat ID by itself.
- **`chatId` from Helm:** k9w cannot change a Helm value. It logs a warning with both IDs, shows a warning on the channel in **Admin > Clusters > Edit > Alerts** with the new chat ID and a copyable line, and answers a message in the new supergroup with the same explanation (at most once a day) instead of **Chat not linked**:

  ```sh
  helm upgrade <release> <chart> -n <namespace> --reuse-values --set alerts.telegram.clusters.<id>.chatId=<new chat ID>
  ```

  Until Helm is updated, alerts still go to the old chat ID and fail.

### One bot for several k9w installs

Telegram lets only one program read a bot's messages (`getUpdates`). If two programs read the same bot (two k9w installs, or k9w and another project), the channel shows `Another program reads this bot's messages (Telegram allows only one) … (telegram: 409 Conflict)`. Sending messages has no such limit.

To reuse one bot, keep **Receive messages** on in only one place and turn it off on every other channel that uses the bot:

- **Admin console:** on the Telegram channel row, set **Receive messages** to off, enter the **Chat ID** of the group, and save. A send-only channel without a Chat ID is refused.
- **Helm:** set `alerts.telegram.clusters.<id>.receive: false` together with `chatId`.

A send-only channel only sends alerts (and the `▶` / **Test** buttons still work). k9w never reads the bot for it, so these need incoming messages and are off for that channel: the **Link code** (`/link`), bot commands, the assistant in Telegram (including the **Ask AI** button on alerts), and private pairing or Secret view through that bot. If another channel in the same k9w uses the same bot with **Receive messages** on, k9w reads that bot once for that channel only. Mattermost-compatible channels are not affected. The other way out is to give each k9w its own bot.

### Several bots in one group

One Telegram alert group can hold several k9w bots — for example, one bot per cluster or per k9w install.

**How Telegram delivers messages:** Telegram bots start in **privacy mode** by default (`getMe` returns `can_read_all_group_messages: false`). In privacy mode, a bot in a group only receives `/cmd@thisbot`, replies to its own messages, and a general `/cmd` (such as `/ask question` or `/ask @otherbot question` with a space) only when it was the last bot to post in the group. A bot that is a group admin, or has privacy mode disabled in `@BotFather`, receives every user message. k9w bots never see each other's messages, so when every k9w bot sees the same user messages, k9w tracks which bot users addressed most recently in that group and routes unnamed `/ask` commands to that one bot.

**Recommended setup: make every k9w bot a group admin** (no admin rights needed; turn on **Delete messages** only for automatic cleanup of leaked `/pair` or TOTP codes; **Add to Telegram group** in the console adds the bot as an admin with just that right), or disable privacy mode in `@BotFather` (`/setprivacy` → **Disable**, then remove the bot from the group and add it back). Then:

| You write | Who answers |
|---|---|
| `/ask@<bot> <question>`, `/ask @<bot> <question>` (any spaces), `/ask <question> @<bot>`, or `@<bot> <question>` | The named bot, always (other bots stay quiet). |
| A reply to a k9w bot's alert or answer | That bot. |
| A reply to another k9w bot's alert or answer that names a different k9w bot (`/ask`, `/new <question>`, or `@<bot> <question>`) | The named bot does not call the AI; it replies with a short redirect pointing you to `/ask@<owner> …` for that cluster. |
| A reply to a non-k9w bot's message (for example Alertmanager or Grafana) with `/ask …` or `@<bot> …` | The named k9w bot — or, for an unnamed `/ask`, the last-addressed k9w bot (falling back to the lowest-ID k9w bot admin, excluding seen non-k9w bots) — answers using the replied message as context. |
| `/ask <question>` (unnamed, or bare `/ask`) | Only the k9w bot users addressed most recently in this group (remembered for 24 hours across restarts). In a fresh group, only one bot answers (the k9w bot administrator with the lowest Telegram user ID; bots seen authoring non-k9w replied messages are excluded for 24 hours). |

**Alternative: privacy mode only (bots not group admins, the default):** keep the k9w bots out of the group admins with privacy mode on. Then `/ask@<bot> <question>` (no space, or pick `/ask` from Telegram's command list) always reaches the named bot, a reply to a bot reaches that bot, and an unnamed `/ask <question>` goes only to the bot that posted last in the group. Writing `/ask @<bot> <question>` with a space only reaches `@<bot>` if it posted last; otherwise the bot that posted last replies (at most once a minute per group) advising either making each k9w bot a group admin or writing `/ask@<bot> …` with no space.

**Accepted forms for naming a bot** (case-insensitive; trailing `,.:;!?` is stripped): `/ask@<bot> …`, `/ask@<bot>, …`, `/ask@<bot>: …`, `/ask @<bot> …`, `/ask   @<bot> …` (any number of spaces), `/ask @<bot>, …`, `/ask … @<bot>`, and `@<bot> …`. A bot username (`@…bot`) anywhere in the message counts as naming that bot: only the named bot(s) answer, each for its own cluster, and the other bots stay quiet.

**Admin > Clusters > Edit > Alerts** shows on each Telegram channel whether privacy mode is on for its bot.

### 4. Legacy Telegram keys and how to migrate

The flat v0.4 keys (`token`, `tokens`, `existingSecret`/`tokenKey`, `existingTokensSecret`) still work for upgrades, print a deprecation warning in `NOTES.txt`, and are overridden per cluster by `alerts.telegram.clusters.<id>`. Migrate them as follows:

**Before (legacy v0.4 keys):**

```yaml
alerts:
  enabled: true
  telegram:
    token: "<primary-bot-token>"                 # or tokens: {default: ..., prod: ...}
    # existingSecret: my-primary-tg-secret       # primary cluster only
    # tokenKey: bot-token
    # existingTokensSecret: k9w-telegram-tokens  # shared Secret keyed by cluster id
```

**After (canonical `clusters` map + `existingSecrets`):**

```yaml
alerts:
  enabled: true
  telegram:
    clusters:
      default:
        token: "<primary-bot-token>"
        # Or per-cluster existing Secret (replaces existingSecret + tokenKey):
        # existingSecret: my-primary-tg-secret
        # secretKey: bot-token
      prod:
        token: "<prod-bot-token>"
    # Or one shared Secret keyed by cluster id (replaces existingTokensSecret; excludes inline token):
    # existingSecrets: k9w-telegram-tokens
```

| Legacy key (deprecated) | Canonical replacement |
|---|---|
| `alerts.telegram.token` | `alerts.telegram.clusters.default.token` |
| `alerts.telegram.tokens.<id>` | `alerts.telegram.clusters.<id>.token` |
| `alerts.telegram.existingSecret` + `tokenKey` | `alerts.telegram.clusters.default.existingSecret` + `secretKey` |
| `alerts.telegram.existingTokensSecret` | `alerts.telegram.existingSecrets` |

## Mattermost-compatible, step by step

### 1. Create a bot account and token on the platform

1. Create a bot account on your Mattermost-compatible chat server, and copy its bearer token.
2. **Private vs Public bots:** Some Mattermost-API platforms provide their own bot management page with **Private** and **Public** bot types:
   - A **private bot** can only exchange direct messages (DMs) with its owner. Channel alerts and channel assistant questions still work for everyone in a linked channel, but personal pairing (`pair <code>`), account security notices and private DM commands work only for the bot's owner.
   - A **public bot** can be messaged by other users so the whole team can pair their k9w accounts, receive security notices and use private DMs. Some platforms also maintain a **recipient list** on public bots — add users there if DMs or security notices return HTTP `403`.
3. **Endpoints k9w calls:** `GET /api/v4/users/me`, `GET /api/v4/users/{id}`, `GET /api/v4/channels/{id}`, `POST /api/v4/posts?set_online=true`, `PUT /api/v4/posts/{id}`, `DELETE /api/v4/posts/{id}`, `POST /api/v4/channels/direct`, `POST /api/v4/users/{bot}/typing`, and WebSocket `wss://…/api/v4/websocket`. k9w does not call `/users/me/teams` or `/posts/ephemeral`.

### 2. Add the bot to the alert channel

Invite or add the bot account to each channel where it should post cluster alerts and answer channel questions. Skip this step if you want **direct-message-only mode**.

### 3. Understand the two URLs (`apiUrl` and optional `wsUrl`)

**Most deployments set only `apiUrl`.** When the chat server serves both REST and WebSocket on the same host, leaving `wsUrl` empty automatically derives `wss://<api-host><base-path>/api/v4/websocket`.

Some Mattermost-compatible platforms route bot REST calls through a separate **bot gateway** while keeping the real-time **WebSocket** on the **chat server**. In that case, set both `apiUrl` (the bot gateway) and `wsUrl` (the chat server WebSocket):

```text
Same host for REST and WebSocket (set `apiUrl` only):
  k9w ── HTTPS REST (/api/v4/...) ───────────────► https://chat.example.com
      ── WSS WebSocket (derived automatically) ──► wss://chat.example.com/api/v4/websocket

Platform with a separate bot gateway (set apiUrl + wsUrl):
  k9w ── HTTPS REST (/api/v4/...) ───────────────► https://bot-gateway.example.com          (apiUrl)
      ── WSS WebSocket (Authorization: Bearer) ──► wss://chat.example.com/api/v4/websocket  (wsUrl)
```

> [!NOTE]
> Production and Helm deployments require `https://` for `apiUrl` and `wss://` for `wsUrl` (the backend only permits `http://` / `ws://` on loopback hosts for local testing).

### 4. Configure in the Admin console

<p align="center">
<img src="images/alerts-mattermost.png" alt="Mattermost-compatible channel form with API URL, WebSocket URL and channel ID" width="960"><br>
<em>Check the API URL and optional WebSocket URL separately. Use the channel ID for group delivery.</em>
</p>

> [!NOTE]
> Inside a Kubernetes cluster, if you configure Mattermost-compatible only in the console (no `alerts.mattermostCompatible.*` values in Helm), set `networkPolicy.mattermostCompatible.enabled: true` so the pod can reach your chat server (and set `alerts.enabled: true` if you want primary-cluster pod/node RBAC created).

1. Sign in as a `k9w:super-admin`, open **Admin > Clusters** (`:admin clusters`), select a cluster, and press <kbd>n</kbd> (or click **edit** → **Alerts** tab).
2. Under **ALERTS**, turn **Alerts** on (`[x] on`).
3. Under **CHANNELS**, click **`<Add channel>`** (or edit an existing Mattermost-compatible channel row), set an optional **Name**, choose **Type: Mattermost-compatible**, and fill only its fields:
   - **API URL:** `https://chat.example.com` (or `https://bot-gateway.example.com`).
   - **Bot token:** paste the bearer token (write-only; sealed per channel in `k9w-alerts` or `alerts.json`).
   - **Channel ID (optional):** leave empty to link by code after saving (or to run in DM-only mode), or paste the 26-character lowercase alphanumeric **Channel ID** from the channel menu > **View Info**.
   - **WebSocket URL (optional):** leave empty unless your WebSocket runs on a separate host (for example `wss://chat.example.com/api/v4/websocket`). The placeholder shows the derived URL when empty.
4. Click **`Test`** next to **Bot token**. k9w checks `GET /api/v4/users/me` (and `GET /api/v4/channels/{id}` if a Channel ID is filled) without posting anything.
5. Press <kbd>s</kbd> (**Save**) and complete 2FA step-up.
6. **Link the channel by code (default when no Channel ID was pasted):**
   - Click **`Link code`** on that channel's **Channel ID** row to generate a one-time 10-minute code. (Keyboard shortcuts <kbd>l</kbd> and <kbd>u</kbd> act on the focused channel row; **`Link code`** and **`Unlink`** work for both channel types.)
   - Inside the channel, send:

     ```text
     @<botname> link <CODE>
     ```

     (Send the 8-character code as displayed without hyphens; optional hyphens are also tolerated on Mattermost-compatible channels.) The bot links the channel, stores its display name, and replies once.
   - To switch that channel back to DM-only mode later, click **`Unlink`** on its **Channel ID** row.
7. Click **`▶`** on that channel row to test it, or click **`Test all`** (press <kbd>t</kbd>) to send a test alert to every enabled channel. Repeat step 3–7 to add more Mattermost-compatible channels on the same cluster.

### 5. Configure in Helm

Use `alerts.mattermostCompatible.clusters.<id>` (and optionally `alerts.mattermostCompatible.existingSecrets`; the v0.5.0/v0.6.0 aliases `alerts.mattermost.*` and `networkPolicy.mattermost.*` still work with a deprecation warning in `NOTES.txt`, and setting both old and new fails):

- `apiUrl` (required when setting any target field) — `https://…` REST base URL.
- `wsUrl` (optional) — `wss://…` WebSocket URL; empty derives from `apiUrl`.
- `channelId` (optional) — 26 lowercase letters and digits. Omit it for DM-only mode **or** to keep **`Link code`** (`@<bot> link <code>`) and **`Unlink`** editable in Admin while URLs stay locked in Helm.
- `delivery` (optional) — `""` (default: all configured channels), `telegram`, `mattermost`, or `both`. Applies only as a deployment default until channels are saved in the console (where per-channel on/off switches control delivery).
- `sendResolved` (optional) — `true` or `false` decides whether this channel gets a message when an alert resolves; unset follows `alerts.sendResolved` and the cluster's **Resolved messages** switch (off by default).
- `token` (moved into Secret `<fullname>-alerts-mm-tokens`, never in the ConfigMap or `NOTES.txt`), OR per-cluster `existingSecret` + optional `secretKey` (default `token`), OR top-level `alerts.mattermostCompatible.existingSecrets` (shared Secret keyed by cluster ID; excludes inline `token`).

Non-secret fields render into ConfigMap `<fullname>-alerts-config` (`--alerts-config` / `K9W_ALERTS_CONFIG`) and populate the cluster's primary `telegram` and/or `mattermost` channel in the **Channels** list, with deployment-owned fields shown read-only (`deployment`, `409 config_from_file`). Extra console-managed channels can still be added alongside them with **`<Add channel>`**. Setting any `alerts.mattermostCompatible.clusters` or `alerts.mattermostCompatible.existingSecrets` entry opens `networkPolicy.mattermostCompatible` egress automatically (with `networkPolicy.strict: true`, also set `networkPolicy.mattermostCompatible.to`).

## Helm examples

Every example below is complete and validated against `deploy/helm/k9w/values.schema.json` and `helm template`. Replace `k9w.example.com`, `chat.example.com`, `bot-gateway.example.com`, fake IDs and `<...>` token placeholders with your own values. Never commit real tokens to git — prefer `existingSecret` / `existingSecrets` or pass inline tokens with `--set`.

### a) Telegram only, primary cluster

```yaml
externalURL: https://k9w.example.com   # or set ingress.host (+ ingress.path: /k9w) / httpRoute.hostname (+ httpRoute.path)

alerts:
  enabled: true                        # default switch for primary cluster and read-only alert RBAC
  telegram:
    clusters:
      default:
        token: "<telegram-bot-token>"  # moved to Secret <fullname>-alerts-tokens
        # Optional: lock the group ID declaratively (omit to link via /link <code> in Admin):
        # chatId: -1001234567890
```

### b) Mattermost-compatible with one host and a fixed `channelId`

```yaml
externalURL: https://k9w.example.com

alerts:
  enabled: true
  mattermostCompatible:
    clusters:
      default:
        apiUrl: https://chat.example.com       # wsUrl derived: wss://chat.example.com/api/v4/websocket
        channelId: chan000000000000000alerts0  # 26 lowercase letters/digits (View Info)
        token: "<mattermost-bot-token>"        # moved to Secret <fullname>-alerts-mm-tokens
```

### c) Platform with a separate bot gateway + WebSocket on the chat server

```yaml
externalURL: https://k9w.example.com

alerts:
  enabled: true
  mattermostCompatible:
    clusters:
      default:
        apiUrl: https://bot-gateway.example.com          # REST calls go to the bot gateway
        wsUrl: wss://chat.example.com/api/v4/websocket   # WebSocket stays on the chat server
        channelId: chan000000000000000alerts0
        token: "<mattermost-bot-token>"
```

### d) Direct-message-only mode (no `channelId`)

No cluster alerts are posted to any channel; users still pair in **Profile > Chat apps**, receive account security notices, unlock private assistant DMs with TOTP, and request one-time Secret links. Because `channelId` is omitted, a super-admin can still link a channel later with **`Link code`** (`@<bot> link <code>`) in Admin.

```yaml
externalURL: https://k9w.example.com

alerts:
  enabled: true
  mattermostCompatible:
    clusters:
      default:
        apiUrl: https://chat.example.com
        token: "<mattermost-bot-token>"
        # channelId omitted -> direct-message-only mode (or link later via code)
```

### e) Both channels on two clusters with `existingSecrets`

First create one Secret per channel in k9w's namespace with keys named after each cluster ID (`default` for primary, `prod` for a remote cluster):

```sh
kubectl -n k9w create secret generic k9w-telegram-tokens \
  --from-file=default=./tg-primary.token \
  --from-file=prod=./tg-prod.token

kubectl -n k9w create secret generic k9w-mattermost-tokens \
  --from-file=default=./mm-primary.token \
  --from-file=prod=./mm-prod.token
```

Then reference both Secrets in Helm values (leaving `delivery` empty sends alerts to both channels):

```yaml
externalURL: https://k9w.example.com

alerts:
  enabled: true
  telegram:
    existingSecrets: k9w-telegram-tokens         # keys: default, prod (excludes inline token)
    clusters:
      default:
        chatId: -1001234567890                   # optional; omit to link via /link <code>
      prod:
        chatId: -1009876543210
  mattermostCompatible:
    existingSecrets: k9w-mattermost-tokens       # keys: default, prod (excludes inline token)
    clusters:
      default:
        apiUrl: https://chat.example.com
        channelId: chan000000000000000alerts0
      prod:
        apiUrl: https://bot-gateway.example.com
        wsUrl: wss://chat.example.com/api/v4/websocket
        channelId: chan000000000000000000prod
```

### f) Per-cluster `existingSecret` / `secretKey`

Use separate Secrets per cluster (for example when each cluster's bot token is synced into its own Kubernetes Secret):

```yaml
externalURL: https://k9w.example.com

alerts:
  enabled: true
  telegram:
    clusters:
      default:
        existingSecret: tg-primary-bot
        secretKey: bot-token                     # default: token
      prod:
        existingSecret: tg-prod-bot              # reads key "token"
  mattermostCompatible:
    clusters:
      default:
        apiUrl: https://chat.example.com
        channelId: chan000000000000000alerts0
        existingSecret: mm-primary-bot
        secretKey: access-token                  # default: token
      prod:
        apiUrl: https://chat.example.com
        existingSecret: mm-prod-bot              # reads key "token"; DM-only until linked
```

### g) Legacy `delivery` restriction (Helm default)

Both channels are configured on `default` (so users can still DM either bot), while cluster alerts and test messages are sent only to Mattermost-compatible (`delivery: mattermost`). Leave `delivery` empty (`""`) to deliver to every enabled channel automatically; once channels are edited and saved in the console, per-channel on/off switches take over and clear legacy `delivery`.

```yaml
externalURL: https://k9w.example.com

alerts:
  enabled: true
  telegram:
    clusters:
      default:
        token: "<telegram-bot-token>"
        chatId: -1001234567890
  mattermostCompatible:
    clusters:
      default:
        apiUrl: https://chat.example.com
        channelId: chan000000000000000alerts0
        delivery: mattermost                     # "" (auto/all), telegram, mattermost, or both
        token: "<mattermost-bot-token>"
```

### h) Strict NetworkPolicy (`networkPolicy.telegram.to` and `networkPolicy.mattermostCompatible.to`)

When `networkPolicy.strict: true`, every enabled egress path must list explicit destinations (`to` / `cidrs`):

```yaml
externalURL: https://k9w.example.com

alerts:
  enabled: true
  telegram:
    clusters:
      default:
        existingSecret: tg-primary-bot
  mattermostCompatible:
    clusters:
      default:
        apiUrl: https://bot-gateway.example.com
        wsUrl: wss://chat.example.com/api/v4/websocket
        existingSecret: mm-primary-bot

networkPolicy:
  enabled: true
  strict: true
  ingressFrom:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: ingress-system
  apiServer:
    cidrs: [10.96.0.1/32]
    ports: [443, 6443]
  telegram:
    enabled: true
    ports: [443]
    to:
      - ipBlock: {cidr: 149.154.160.0/20}        # Telegram API ranges (verify current ranges)
      - ipBlock: {cidr: 91.108.4.0/22}
  mattermostCompatible:
    enabled: true
    ports: [443]
    to:
      - ipBlock: {cidr: 198.51.100.0/24}         # chat server and bot gateway address range(s)
      - ipBlock: {cidr: 203.0.113.0/24}
```

> [!IMPORTANT]
> **Mattermost-only install with `networkPolicy.strict: true`:** Because `alerts.enabled: true` turns on Telegram egress by default, set `networkPolicy.telegram.enabled: false` if you do not use Telegram — otherwise Helm refuses to render until `networkPolicy.telegram.to` is set.

## Using it

### Commands in a group or channel

- **How to trigger the bot:**
  - **Telegram:** Send `/ask <question>`, reply to a k9w alert or answer, tap **Ask AI** under an alert, or `@mention` the bot (with privacy mode off or bot as group admin). Reply to any message in the group with `/ask …` to ask about it. With **Reply in another chat**, select the text to quote first because Telegram only sends k9w the quoted part.
  - **Mattermost-compatible:** `@<botname> <question>` or reply directly to a bot post or alert. To ask about another post, reply in its thread with `@<botname> ask …`. Plain channel messages without a mention or reply are ignored. In any unconfigured channel, `@<botname> link <CODE>` is the only message handled; everything else stays completely silent.
- **Multiple clusters in one group/channel:** Replying to an alert or answer routes automatically to that cluster. For a new question, put the cluster ID first: `/ask prod why is api crashing?` or `@<botname> prod why is api crashing?`.

| Action | Telegram group | Mattermost-compatible channel |
|---|---|---|
| Link group/channel | `/link <CODE>` | `@<bot> link <CODE>` |
| Show commands & clusters | `/help` | `@<bot> help` (or reply `help`) |
| Ask the assistant | `/ask [cluster] <question>` or `@<bot> [cluster] <question>` or reply | `@<bot> [cluster] <question>`, `@<bot> ask [cluster] <question>`, or reply |
| Analyse an alert | Tap **Ask AI** button or reply to the alert | Reply `ask` to the alert, or `@<bot> ask <alert-id>` |
| Start a fresh conversation | `/new [cluster]` (or `/reset`) or tap **New chat** | `@<bot> new [cluster]` (or `reset`) or reply `new` |
| Request a Secret | `/secret [cluster] <ns>/<name>` (sends a personal button to private chat) | Send `secret [cluster] <ns>/<name>` in a **DM** (channel reminds you to use DM) |

### Commands in direct messages (private chat)

1. Open **Profile > Chat apps** (`:telegram`) in k9w and click **`<Generate pairing code>`** (valid 10 minutes; requires 2FA step-up).
2. Send `/pair <CODE>` (Telegram) or `pair <CODE>` (Mattermost-compatible) in a **direct message** to the bot. Never send it in a group or channel — k9w cancels the code immediately.
3. Return to **Profile > Chat apps**, verify the displayed chat identity, and click **`<Confirm pairing>`**.
4. To unlock the private assistant and Secret commands, send your **6-digit k9w authenticator code (TOTP)** in the DM (spaces or hyphens like `123 456` are accepted). This opens a **fixed 30-minute window** (not extended by use). Passkeys cannot unlock chat.

| Action | Telegram private chat | Mattermost-compatible DM |
|---|---|---|
| Pair your k9w account | `/pair <CODE>` | `pair <CODE>` |
| Unlock 30-min private window | Send `123456` (6-digit TOTP) | Send `123456` (6-digit TOTP) |
| Ask a question (your RBAC) | `<question>` (or `<cluster> <question>`) | `<question>` (or `<cluster> <question>`) |
| Prepare a change proposal | `scale deployment api to 3` | `scale deployment api to 3` |
| Get a one-time Secret link | `/secret [cluster] <ns>/<name>` | `secret [cluster] <ns>/<name>` |
| Start a fresh conversation | `/new` (or `/reset`) | `new` (or `reset`) |
| Lock private window early | `/lock` | `lock` |
| Unpair this chat account | `/unpair` | `unpair` |
| Show status & commands | `/help` | `help` |

> [!TIP]
> **Account security notices** are enabled automatically as soon as you pair on either channel and are delivered to every paired private chat — even when cluster alerts are off or TOTP is not enrolled. Toggle or test them in **Profile > Chat apps** (turning them off requires a step-up and sends one final notice).

### Conversations by reply, progress updates and AI proposals

- **Conversations by reply:** Replying to an alert or bot answer continues that conversation (`root_id` creates a thread on servers that support threads and a quoted reply on Mattermost-compatible platforms that use `reply_to_id` / `props.reply_post`; k9w tracks all three). New top-level questions without a reply continue the group/channel's latest active conversation for 2 hours unless you send `new` / `/new`.
- **Progress updates:** While investigating (6-minute overall timeout), the bot posts `Thinking…` and edits it in place with live tool steps (pods listed, objects described, logs read, metrics queried). Progress edits are throttled to `1.5s` on Telegram and `alerts.mattermostCompatible.editInterval` (`10s` default) on Mattermost-compatible channels. When done, the placeholder is replaced with the answer (split into up to 4 chunks if long: 4,096 UTF-16 units on Telegram, 16,383 characters on Mattermost-compatible with Markdown tables kept).
- **AI change proposals:** In an unlocked private DM, asking for a cluster change produces a summary (target, diff, warnings) and a **Review in k9w** link (inline button on Telegram, Markdown link on Mattermost-compatible). k9w never applies changes from chat: open the link within 10 minutes to approve or reject through normal write gates (writes enabled, CSRF, 2FA step-up, Kubernetes RBAC and audit).

## Limits and safety

### Mattermost-compatible rate limits

Bot gateways in front of Mattermost-API platforms often soft-suspend bots after repeated rate-limit hits (for example 10 violations in 5 minutes → 15-minute soft suspension, and repeated soft suspensions → hard administrator lock). To protect your bot token, k9w enforces conservative **per-bot-token** client-side limits shared across all clusters using the same token:

| Helm value | Default | Allowed range | Flag / Environment variable | Purpose |
|---|---|---|---|---|
| `alerts.mattermostCompatible.requestsPerMinute` | `60` | `1`–`600` | `--alerts-mattermost-requests-per-minute` / `K9W_ALERTS_MATTERMOST_REQUESTS_PER_MINUTE` | Sustained REST requests per minute per bot token |
| `alerts.mattermostCompatible.burst` | `10` | `1`–`100` | `--alerts-mattermost-burst` / `K9W_ALERTS_MATTERMOST_BURST` | Short REST burst size per bot token |
| `alerts.mattermostCompatible.postsPerMinute` | `20` | `1`–`300` | `--alerts-mattermost-posts-per-minute` / `K9W_ALERTS_MATTERMOST_POSTS_PER_MINUTE` | Maximum new posts created per minute per bot token |
| `alerts.mattermostCompatible.editInterval` | `10s` | `1s`–`5m` | `--alerts-mattermost-edit-interval` / `K9W_ALERTS_MATTERMOST_EDIT_INTERVAL` | Minimum interval between live progress edits per message |
| `alerts.mattermostCompatible.suspendDuration` | `15m` | `1m`–`24h` | `--alerts-mattermost-suspend-duration` / `K9W_ALERTS_MATTERMOST_SUSPEND_DURATION` | Pause duration after 3× HTTP `429` in 5 minutes or a gateway suspension response |

On REST HTTP `429` responses, k9w waits for `Retry-After` or `X-Ratelimit-Reset` (default `1s`, capped at `15m`); only WebSocket reconnects use jittered exponential backoff (`1s` to `2m`).

Other built-in limits:

- **Group/channel assistant questions:** `alerts.rateLimit.questionsPerHour` (`20`, `1`–`1000`) per cluster and `alerts.rateLimit.questionsPerUserPerMinute` (`5`, `1`–`100`) per chat user.
- **Direct messages:** `20` messages per minute per chat user (first excess message gets one notice).
- **Cluster alert messages:** The cluster’s **Repeat interval** (`4` hours, `1`–`168`) sets the generated route’s `repeat_interval`. The **Max messages per hour** (`20`, `1`–`600`) still applies to chat delivery with custom routes. Both are in **Admin > Clusters > Edit > Alerts > Limits**.
- **Wrong OTP / pair codes:** 5 wrong attempts within 15 minutes lock chat verification for 15 minutes (separate from web sign-in lockouts).

### What Admin shows for Mattermost-compatible status

The status strip at the top of each **Mattermost-compatible** channel card in **Admin > Clusters > Edit > Alerts** shows one of six states:

| Status badge | Meaning |
|---|---|
| `ok` | `Connected · @<bot> · last connect <time>` — WebSocket connected and `/users/me` succeeded. |
| `suspended` | `Suspended until <time>` — Three HTTP `429` responses arrived within 5 minutes, or the server/gateway returned a suspension error. k9w persists `suspendedUntil` in `k9w-alerts` and stops **all** REST and WebSocket calls for that bot token until the pause ends, avoiding a hard gateway ban. |
| `unauthorized` | `Unauthorized: token rejected or bot disabled` — HTTP `401`. k9w parks the WebSocket and stops retrying until a super-admin updates the token. |
| `forbidden` | `Forbidden: missing capability` — HTTP `403`. k9w stops retrying WebSocket on `403` until permissions/capabilities are fixed. |
| `error` | `Error: <lastError>` — Network, DNS, TLS, config or WebSocket drop. WebSocket reconnects with jittered exponential backoff (`1s` to `2m`) and sends pings every `20s`. |
| `off` | `Off` or `Not configured` — Cluster alerts are switched off or no Mattermost-compatible target is configured. |

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| HTTP `401` / badge `unauthorized` | Bot token is invalid, expired, revoked, or the bot account is disabled on the platform. k9w stops retrying in a loop. | Verify or regenerate the token on the chat platform, then replace it in **Admin > Clusters > Alerts** (`<Replace>` → `<Test>` → Save) or update your Helm Secret / `alerts.mattermostCompatible.*`. |
| HTTP `403` / `api.bot.endpoint_not_allowed` / badge `forbidden` | Bot is not a member of the channel, lacks posting/DM capability on a gateway, or (for DMs) the user is not in the public bot's recipient list (or the bot is private). | Add the bot to the channel; check its capability scopes (`messaging:read\|write\|dm`, `channels:read\|write`, `users:read`); for DMs from other users, make the bot public and add users to its recipient list. |
| HTTP `429` / badge `suspended` | Chat server or bot gateway rate limit hit. On REST `429`, k9w waits for `Retry-After` / `X-Ratelimit-Reset` (default `1s`, capped at `15m`; only WebSocket reconnects use jittered exponential backoff); 3× `429` in 5 minutes (or a suspension error) pauses the token for `suspendDuration` (`15m`). | Wait until `Suspended until` passes; if it recurs, reduce traffic (share fewer noisy clusters on one token, tune rules/hourly cap) or lower `alerts.mattermostCompatible.requestsPerMinute` / `postsPerMinute` / raise `editInterval`. |
| Bot is silent in a group or channel | The group/channel is not linked (the Mattermost-compatible bot stays silent in unconfigured channels), the post did not `@mention` the bot or reply to its message, or (Telegram) BotFather privacy mode is still on. | Check **Linked group** / **Alert channel** in Admin > Clusters > Alerts; `@mention` the bot or reply to its post; on Telegram use `/ask@<bot> …`, make the bot a group admin, or turn off `/setprivacy` (and re-add the bot). See [Several bots in one group](#several-bots-in-one-group). |
| Bot answers **Chat not linked** in a group that was linked | Telegram turned the group into a supergroup (new chat ID) and the old ID comes from Helm `chatId`, or the channel is linked to another chat. | The answer names the chat ID it came from. With a Helm `chatId`, follow [When a group becomes a supergroup](#when-a-group-becomes-a-supergroup); otherwise relink with **Add to Telegram group** or pick the group under **Groups this bot sees**. |
| Link code is ignored | Code expired (10 min) or locked out (10 wrong tries), message lacked `@<bot>` in the Mattermost-compatible channel (must be `@<bot> link <CODE>`), code was sent in a DM instead of a channel, cluster **Alerts** switch is off, or target is already locked in Helm. | Ensure the cluster's **Alerts** switch is on and saved, check that the channel is not `deployment`-locked, generate a fresh code (**`Link code`**), and send `/link <CODE>` (Telegram) or `@<bot> link <CODE>` (Mattermost) inside the channel. |
| Fields show `deployment` and are read-only (`409 config_from_file` / `409 token_from_file`) | A deployment ConfigMap (`<fullname>-alerts-config`) or mounted token Secret (`alerts.telegram.*` / `alerts.mattermostCompatible.*`) owns that cluster's primary channel target or token. | Edit the values or Secret in Helm and run `helm upgrade` (k9w re-reads mounted files automatically), or add extra console-managed channels with **`<Add channel>`**. Note: omitting `channelId` in Helm keeps **`Link code`** editable in Admin while locking URLs. |
| WebSocket keeps reconnecting (`error` badge) | Missing or wrong `wsUrl` on a bot-gateway platform (derived URL pointed at the REST gateway instead of the chat server), reverse proxy dropping WebSocket upgrades or idle connections, or `networkPolicy.mattermostCompatible` blocking the chat server host. | Set **WebSocket URL** explicitly to `wss://chat.example.com/api/v4/websocket`, verify your proxy allows WebSocket upgrades and 20 s pings, and include both gateway and chat server ranges in `networkPolicy.mattermostCompatible.to`. |
| Telegram channel shows `Another program reads this bot's messages … (telegram: 409 Conflict)` | Another program (another k9w install or another project) reads the same bot's updates; Telegram allows one reader per bot. | Turn off **Receive messages** on this channel and set its **Chat ID** (Helm: `receive: false` + `chatId`) to only send alerts, or give each k9w its own bot. See [One bot for several k9w installs](#one-bot-for-several-k9w-installs). |
| Pairing code not accepted | Code expired (10 min), pasted in a group/channel instead of a DM (cancelled automatically), chat account already paired, 5 wrong attempts triggered a 15-min lockout, private bot rejecting non-owner DMs, or no bot token is configured on k9w. | Generate a new code in **Profile > Chat apps**, send `/pair <CODE>` or `pair <CODE>` in a **DM**, confirm in k9w. If already paired, send `unpair` first. Check private/public bot settings on Mattermost-API platforms. |
| No alerts arrive (even though bot is `ok`) | Cluster **Alerts** switch is off; per-channel switch is off (`[ ] off`); DM-only mode (no group/channel linked); specific rule is off or namespace-excluded; `Max messages per hour` reached (`held` in delivery log); missing primary RBAC (`alerts.enabled: false` with no primary token/config or `existingSecrets` in Helm); or `NetworkPolicy` blocking egress. | Check the cluster's **Alerts** switch, each channel's on/off switch, linked target, rules and **DELIVERY LOG** (which shows per-channel results) in Admin > Clusters > Edit > Alerts (`r` to refresh). Verify `alerts.enabled: true` and `networkPolicy.telegram` / `networkPolicy.mattermostCompatible` in Helm. |

---

<div align="center">

[← AI Assistant](AI-Assistant) &nbsp;|&nbsp; [Admin Console →](Admin-Console)

</div>
