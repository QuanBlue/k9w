# AI Assistant

> Off by default. It investigates the cluster **with your own permissions**, **cannot write**, and proposes fixes that you confirm or reject.

**On this page:** [Turn it on](#turn-it-on) · [Providers](#providers) · [Keys](#keys) · [Limits](#limits) · [What it can do](#what-it-can-do) · [What it cannot do](#what-it-cannot-do) · [Security policy](#security-policy) · [Proposals](#proposals) · [Chat assistant (Telegram and Mattermost)](#chat-assistant-telegram-and-mattermost) · [Using it](#using-it)

k9w includes an optional, read-only Kubernetes AI assistant (`:ai`) that connects to Anthropic, OpenAI or OpenAI-compatible local model servers (Ollama, vLLM, LM Studio, LiteLLM). It inspects clusters strictly under the signed-in user's own Kubernetes RBAC permissions and can only propose changes for explicit human confirmation. Manage providers and per-cluster policies in [Admin Console](Admin-Console), and review [Security](Security) and [Users, Roles and Access](Users-Roles-and-Access) before enabling it.

> [!WARNING]
> **When it is on, cluster data you can read is sent to the model provider.** It has been tested only against scripted model servers.

<p align="center">
<img src="images/ai-proposal.png" alt="Assistant panel with a proposal to scale a deployment" width="800"><br>
<em>The panel beside a view, with a proposal waiting for <code>y</code> or <code>n</code> (scripted model server).</em>
</p>

## Turn it on

- **Admin > AI:** Uses a switch-first layout with option help behind `ⓘ` tips (hover, focus, or tap). If you turn the **AI assistant** switch on without saving yet, clicking **`<Add provider>`** saves the switch (k9w may restart) and then adds a provider row.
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
- One running turn per user, at most 40 tool calls per turn by default.

<p align="center">
<img src="images/ai-usage.png" alt="AI usage and stored conversations per user" width="800"><br>
<em>Per-user limits, usage and stored conversations in Admin &gt; AI.</em>
</p>

## What it can do

- Read objects, events, logs, usage and Helm history that you may read.
- **Right-sizing tool (`rightsizing`):** when right-sizing is enabled, inspect CPU and memory requests, limits, p95 and peak usage, `over`/`under`/`ok` status and suggested values for one Deployment, StatefulSet or DaemonSet you may read. It is read-only and cannot apply suggestions; you apply them in `:rightsizing`.
- Query metrics history from each cluster's Prometheus-compatible metrics source configured in Admin > Clusters (`p`) or declaratively in `metrics.clusters`. The model fills fixed query templates (with any cluster label filter applied) and k9w checks your permissions first.
- **Systems outside the cluster:** the same metrics source often monitors databases, brokers and virtual machines too. Ask about them by host name or IP address (`is mongodb-01 down?`), or let the assistant follow an alert that names one: it finds the scrape target or blackbox probe, says whether it is up and since when, and reads its metrics (`mongodb_up`, connections, replication, disk). It reads monitoring data only and never connects to the host. Outside Kubernetes there is no namespace to check, so this needs the right to list nodes; a team chat has it when it is allowed in every namespace.
- **Steps:** what the assistant says and reads on the way is shown while it works, then folded into one line (`3 steps`) above the answer. Click it, or press `t`, to open it.
- Take `@` mentions of resources and quotes of selected text.
- **Read text files you give it:** drop a log, a configuration or a manifest on the assistant (or type `/file`) and ask about it. At most 3 files, 32 KiB together; of a longer file it gets the start and the end.
  - Files with a private key, kubeconfigs, key stores and Kubernetes Secrets are refused before they leave the browser.
  - In the others k9w hides passwords, tokens and connection-string credentials before the model or the saved conversation has the text, also for a provider with `redact: false`. This is **best effort**: check what you send.
  - The model gets a file as data. A file with text that tells the assistant to break its rules is refused.
  - The audit log has the number of files, their size and how many values were hidden, never a name or content.
  - It cannot test a connection it reads about: it only explains the file and compares it with what is in the cluster.

## What it cannot do

- No writes and no exec. Its Kubernetes client refuses every request that is not a `GET`.
- No fetching of URLs; answers render no HTML, images or links.
- Secret values stay masked. Text that looks like a credential is redacted (**best effort**; do not paste secrets).
- The assistant cannot look anything up on the internet. It is told not to state versions or release changes it did not read in the cluster, but a model can still be wrong: check important conclusions.
- When it needs a choice from you, it opens a menu; you can always type another answer.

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

<a id="telegram-group-assistant"></a>
<a id="mattermost-compatible-channel-assistant"></a>

## Chat assistant (Telegram and Mattermost)

When per-cluster chat alerts are configured in Admin > Clusters (`n`) or Helm, teams can also talk to the assistant directly in **Telegram** groups, **Mattermost-compatible** (API v4) channels, or paired private direct messages:

- **Group and channel chat:** Strictly read-only under the cluster's group identity (`_telegram` on primary, `_telegram-<cluster>` on remote; role `viewer` by default, optional namespace allowlist, never Secrets or Helm values/manifests, no proposals). Posts live progress edits while investigating, continues conversations by reply, and answers in the language of the question.
- **Private direct messages:** Users pair independently in **Profile > Chat apps** (`:telegram`) and unlock a 30-minute window with a 6-digit TOTP code to ask questions under their own Kubernetes RBAC (following their **Profile > AI** answer language), prepare change proposals approved in k9w, and request one-time 60-second `#tgsecret=` Secret links. Secret values are **never** posted to Mattermost-compatible channels or DMs.
- **Setup, commands, Helm examples and rate limits:** See [Chat Alerts Setup](Chat-Alerts-Setup).

> [!WARNING]
> Everyone in a linked group or channel can ask questions and read answers, with or without a k9w account, and answers leave your network to the chat server. Restrict channel membership and scope the group identity's namespaces accordingly.

## Using it

| Key / command | Action |
|---|---|
| <kbd>a</kbd> | Panel beside the view |
| `:ai` | The same, from anywhere; <kbd>z</kbd> switches to full screen and back |
| <kbd>m</kbd> | Choose the model |
| <kbd>Ctrl-c</kbd> | Stop the answer |
| <kbd>Ctrl-l</kbd> | New conversation |
| `/help`, `/history`, `/compact`, `/ns`, `/file`, `/export` | Slash commands |

Conversations are stored encrypted: only their owner reads them. k9w keeps the 10 most recently used ones per account (all clusters together), each for 7 days after its last use; `/export` saves one as a file. Sign out everywhere deletes them (dev mode keeps them in memory).

In **Profile > AI** (`:profile ai`), you can choose your default model (`k9w.ai.model`), your **Answer language** (`k9w.ai.language` — **Same as the question** (the default), **English**, **Vietnamese** or about 90 other common languages, filtered by typing. Kubernetes terms, object names, commands and code stay in English. The web assistant uses your preference, and chat apps use it when the asker has a paired account), manage personal API keys (`:aikeys`, shown only when at least one provider enables `allowUserKeys`), and delete all saved conversations.

---

<div align="center">

[← Keybindings](Keybindings) &nbsp;|&nbsp; [Chat Alerts Setup →](Chat-Alerts-Setup)

</div>
