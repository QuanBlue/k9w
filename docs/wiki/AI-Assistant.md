# AI Assistant

> Off by default. It investigates the cluster **with your own permissions**, **cannot write**, and proposes fixes that you confirm or reject.

**On this page:** [Turn it on](#turn-it-on) · [Providers](#providers) · [Keys](#keys) · [Limits](#limits) · [What it can do](#what-it-can-do) · [What it cannot do](#what-it-cannot-do) · [Security policy](#security-policy) · [Proposals](#proposals) · [Telegram group assistant](#telegram-group-assistant) · [Mattermost-compatible channel assistant](#mattermost-compatible-channel-assistant) · [Using it](#using-it)

k9w includes an optional, read-only Kubernetes AI assistant (`:ai`) that connects to Anthropic, OpenAI or OpenAI-compatible local model servers (Ollama, vLLM, LM Studio, LiteLLM). It inspects clusters strictly under the signed-in user's own Kubernetes RBAC permissions and can only propose changes for explicit human confirmation. Manage providers and per-cluster policies in [Admin Console](Admin-Console), and review [Security](Security) and [Users, Roles and Access](Users-Roles-and-Access) before enabling it.

> [!WARNING]
> **When it is on, cluster data you can read is sent to the model provider.** It has been tested only against scripted model servers.

<p align="center">
<img src="images/ai-proposal.png" alt="Assistant panel with a proposal to scale a deployment" width="800"><br>
<em>The panel beside a view, with a proposal waiting for <code>y</code> or <code>n</code> (scripted model server).</em>
</p>

## Turn it on

- **Helm:** `--set ai.enabled=true`, then configure it in Admin console > AI. Or put providers in `ai.config`.
- **Per-cluster policy:** super-admins can allow all models, restrict to selected models, or disable the assistant per cluster in Admin > Clusters > **General** (fails closed if the clusters store cannot be read).
- **Local mode:** `--feature-ai`, optionally `--ai-config ai.yaml`.
- **Dev mode:** both `--feature-ai` and `--ai-config` are required.

## Providers

| Type | Examples |
|---|---|
| `anthropic` | Claude |
| `openai` | OpenAI |
| `openai-compatible` | Ollama, vLLM, LM Studio, OpenRouter, LiteLLM (`baseURL` required, key optional) |

```yaml
providers:
  - id: claude
    type: anthropic
    apiKeyEnv: ANTHROPIC_API_KEY
    models:
      - {id: claude-opus-5-5, label: Claude Opus 5.5}
  - id: local
    type: openai-compatible
    baseURL: http://ollama.ai.svc:11434/v1
    allowInsecure: true          # needed for http://
    models:
      - {id: qwen3-coder}
allowedGroups: [k9w:editor, k9w:super-admin]   # the default
```

Check the keys with `k9w ai check`.

<p align="center">
<img src="images/ai-providers.png" alt="AI providers and models in the admin console" width="800"><br>
<em>Providers and models in Admin &gt; AI (test provider).</em>
</p>

## Keys

- **Shared key:** set by an admin per provider (file, environment, Secret or console).
- **Personal key:** with `allowUserKeys: true`, a user adds one with `:aikeys` (or from **Profile > AI**, where the **API keys** block appears whenever at least one provider allows personal keys). It is used before the shared key.
- Keys typed on the web are encrypted and **write-only**. Whoever can read both `k9w-ai` and `k9w-keys` can decrypt them.
- A stored key is bound to the endpoint it was entered for; changing the endpoint deletes it.

## Limits

- `requestsPerMinute` and `tokensPerDay`: global, per group, per user and for personal keys. `0` means unlimited.
- When unset, the defaults are 20 requests per minute and 2,000,000 tokens per day per user. Set a spending cap at your provider too.
- One running turn per user, at most 25 tool calls per turn by default.

<p align="center">
<img src="images/ai-usage.png" alt="AI usage and stored conversations per user" width="800"><br>
<em>Per-user limits, usage and stored conversations in Admin &gt; AI.</em>
</p>

## What it can do

- Read objects, events, logs, usage and Helm history that you may read.
- **Right-sizing tool (`rightsizing`):** when right-sizing is enabled, inspect CPU and memory requests, limits, p95 and peak usage, `over`/`under`/`ok` status and suggested values for one Deployment, StatefulSet or DaemonSet you may read. It is read-only and cannot apply suggestions; you apply them in `:rightsizing`.
- Query metrics history from each cluster's Prometheus-compatible metrics source configured in Admin > Clusters (`p`) or declaratively in `metrics.clusters`. The model fills fixed query templates (with any cluster label filter applied) and k9w checks your permissions first.
- Take `@` mentions of resources and quotes of selected text.

## What it cannot do

- No writes and no exec. Its Kubernetes client refuses every request that is not a `GET`.
- No fetching of URLs; answers render no HTML, images or links.
- Secret values stay masked. Text that looks like a credential is redacted (**best effort**; do not paste secrets).

## Security policy

It never helps to **escalate privileges** or to **find and exploit vulnerabilities**, for anyone, administrators included. This is enforced on the server in layers: the system prompt, an input guard, a guard on reads and a policy on proposals. It refuses for example:

- RBAC objects and bindings, tokens, certificates, admission webhooks;
- privileged or host-level pods, `hostPath`, new Secret references, cloud identity annotations;
- cluster-wide reads meant for hunting, such as listing all Secrets.

You see `blocked by policy`. Diagnostic and defensive questions are allowed. The guards are heuristics, not a replacement for RBAC ([known gaps](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#privilege-escalation-and-vulnerability-hunting)).

## Proposals

1. The assistant proposes a change.
2. The server builds a card from the live object: target, diff, impact. The assistant's own words are marked as not checked.
3. You confirm (`y`) or reject (`n`). A delete, a Helm rollback or a risky target asks you to type the name.
4. Confirming is a normal write: CSRF, step-up, RBAC and audit apply.

A card expires after 10 minutes. On a read-only server (the default) a proposal is advice only.

## Telegram group assistant

When per-cluster Telegram alerts are enabled and a Telegram group is linked in Admin > Clusters (`n`), group members can ask the assistant about that cluster directly in Telegram:

- **How to ask:** send `/ask <question>` (or `/ask <cluster> <question>` when one group is linked to several clusters), reply to an alert or a bot answer to continue the conversation, `@mention` the bot (requires BotFather privacy mode off or making the bot a group admin), or tap **Ask AI** under an alert. While the assistant investigates, the bot posts a placeholder (`Thinking…`) and edits it in place (throttled to respect Telegram rate limits) with the same read steps shown in the web UI (such as listing pods, describing objects, or reading logs). When finished, the placeholder is replaced in place with a scannable formatted answer (or replaced by multi-message chunks and deleted if long), keeping the cluster footer (`k9w AI · <cluster>`) and action buttons. Every question has an overall bounded timeout (6 minutes by default) and always ends with either the answer or a concise error message (falling back to plain text and then an error note if Telegram rejects formatting) — never silent.
- **Read-only and scoped:** each cluster uses its own group identity (`_telegram` on the primary cluster, `_telegram-<cluster>` on remote clusters) with a role set by a `k9w:super-admin` (`viewer` by default, `editor` or `admin` — never `cluster-admin` or `super-admin`) and an optional namespace allowlist. Whatever the role, k9w blocks Secrets and Helm values/manifests, restricts reads to listed namespaces (and blocks cluster-scoped objects when namespaces are listed), disables all writes and proposals, enforces the assistant's security policy, and forces secret redaction. With a metrics source on the cluster, it also answers CPU, memory and disk questions from Prometheus or VictoriaMetrics; node figures too, when the identity is not limited to namespaces.
- **Rate limited:** capped per group per hour (`alerts.rateLimit.questionsPerHour`, default `20`) and per Telegram user per minute (`alerts.rateLimit.questionsPerUserPerMinute`, default `5`).
- **Audited:** every question writes a `telegram_question` audit event recording the cluster id, Telegram user id and display name, group id, question length, tools used and outcome (including timeouts, refusals, interruptions or delivery failures) — never the question or answer text.
- **Private chat, security notices & Secrets:** group chat never reads Secrets, whoever asks. Users who pair their personal Telegram account in k9w (`:telegram`) receive account security notices in private chat by default (independent of cluster alert switches and TOTP; turning them off requires a step-up and sends one last notice; CLI `k9w user …` commands run in another process and send no notice). Paired users with TOTP can also send a 6-digit code in private chat with the bot to open a 30-minute window: free-text questions inside that window run as their own k9w identity (still never reading Secrets; the account must be allowed to use the assistant, and the chat switch of the cluster must be on), follow their **Profile > AI** answer language preference (default English), and when both `feature-secret-reveal` and per-cluster **Private Secret links** (`privateSecrets`) are enabled, `/secret [cluster] <ns>/<name>` or the button added after a named Secret refusal sends a one-time 60-second `#tgsecret=` browser link that reveals values only in the browser after pressing **Show Secret**. With **Secrets in private chat** (`secretsInChat`, off by default) the bot sends the values instead and deletes the message after one minute; they then pass through Telegram. Asked for a change, the assistant sends what would change and a **Review in k9w** button: it is applied only after you approve it in k9w. Use `/lock` to end the window early or `/unpair` to disconnect.
- **Answer language:** group chats serve the whole team rather than a single user, so group answers always follow the language of the question (keeping Kubernetes terms, object names, commands and code in English). Private chat answers follow the paired account's synced **Answer language** setting in **Profile > AI**.

> [!WARNING]
> Everyone in a linked Telegram group can ask questions and read answers, with or without a k9w account, and answers leave your network to Telegram. Restrict who can join the group and scope the group identity's namespaces accordingly.

## Mattermost-compatible channel assistant

When a cluster's **Mattermost-compatible** channel is configured in Admin > Clusters (`n`) (for Mattermost or a chat platform built on the Mattermost API v4), the same read-only assistant and private DM workflows are available there:

- **How to ask in a configured channel:** `@mention` the bot (`@botname <question>`, `@botname ask [cluster] <question>`, `@botname help`, `@botname new [cluster]`) or reply directly in a bot thread (`root_id`). Plain channel chatter is ignored, and in any unconfigured channel the bot is completely silent (no replies, no deletes, even when `@mentioned`).
- **Reply threads & Markdown, no buttons:** alerts and answers use Markdown and Mattermost reply threads; instead of interactive buttons, k9w includes links (`Open in k9w`, `Review in k9w`) and plain reply commands. Progress edits are throttled conservatively (`alerts.mattermost.editInterval`, default `10s`) to avoid bot-gateway rate-limit suspensions.
- **Private DM, pairing & Secrets:** users pair in **Profile > Chat apps** (`:telegram`) by sending `pair <CODE>` in a DM to the bot and confirming in k9w (note: on platforms with private vs public bots, only the bot's owner can DM a private bot, and public bots may have a platform recipient list). Sending a 6-digit TOTP code in a DM unlocks a 30-minute private window for questions with your own permissions, change proposals reviewed in k9w, and `secret [cluster] <ns>/<name>`. **Secret values are never sent in a Mattermost-compatible channel or DM** — `secret` always returns a one-time 60-second `#tgsecret=` browser link only. Use `lock` or `unpair` in DM.
- **Same scoping and audit:** channel questions run under the cluster's read-only group identity with the same namespace limits, redaction, security policy, and `telegram_question` (`channel=mattermost`) audit logging.

## Using it

| Key / command | Action |
|---|---|
| <kbd>a</kbd> | Panel beside the view |
| `:ai` | Full screen |
| <kbd>m</kbd> | Choose the model |
| <kbd>Ctrl-c</kbd> | Stop the answer |
| <kbd>Ctrl-l</kbd> | New conversation |
| `/help`, `/history`, `/compact`, `/ns`, `/export` | Slash commands |

Conversations are stored encrypted: only their owner reads them, 10 per user, deleted after 7 days without use or on sign out everywhere (dev mode keeps them in memory).

In **Profile > AI** (`:profile ai`), you can choose your default model (`k9w.ai.model`), your **Answer language** (`k9w.ai.language` — **Same as the question**, **English** (the default), **Vietnamese** or about 90 other common languages, filtered by typing; Kubernetes terms, object names, commands and code always stay in English; applied on the server for the web assistant and private Telegram chats while Telegram group chats follow the question's language), manage personal API keys (`:aikeys`, shown only when at least one provider enables `allowUserKeys`), and delete all saved conversations.

---

<div align="center">

[← Keybindings](Keybindings) &nbsp;|&nbsp; [Admin Console →](Admin-Console)

</div>
