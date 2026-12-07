# AI Assistant

> Off by default. It investigates the cluster **with your own permissions**, **cannot write**, and proposes fixes that you confirm or reject.

**On this page:** [Turn it on](#turn-it-on) · [Providers](#providers) · [Keys](#keys) · [Limits](#limits) · [What it can do](#what-it-can-do) · [What it cannot do](#what-it-cannot-do) · [Security policy](#security-policy) · [Proposals](#proposals) · [Using it](#using-it)

> [!WARNING]
> **When it is on, cluster data you can read is sent to the model provider.** It has been tested only against scripted model servers.

<p align="center">
<img src="images/ai-proposal.png" alt="Assistant panel with a proposal to scale a deployment" width="800"><br>
<em>The panel beside a view, with a proposal waiting for <code>y</code> or <code>n</code> (scripted model server).</em>
</p>

## Turn it on

- **Helm:** `--set ai.enabled=true`, then configure it in Admin console > AI. Or put providers in `ai.config`.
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
- **Personal key:** with `allowUserKeys: true`, a user adds one with `:aikeys`. It is used before the shared key.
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
- Query metrics history from a Prometheus, if an admin connected one. The model fills fixed query templates and k9w checks your permissions first.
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

---

<div align="center">

[← Keybindings](Keybindings) &nbsp;|&nbsp; [Admin Console →](Admin-Console)

</div>
