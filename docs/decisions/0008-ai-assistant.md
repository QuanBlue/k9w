# 0008 — AI assistant

Status: accepted
Date: 2026-11-29

## Context

An operator who opens a broken pod in k9w reads status, events, logs and the owner chain by hand. A language model can do that reading, and explain what it found. It is also the first feature of k9w that sends cluster data out of the cluster, and the first one where text written by someone else (a log line, an annotation) is read by a program that can be talked into things. So the design starts from what the assistant must not be able to do.

Requirements settled before the design (the full list is in `docs/plans/ai-assistant.md`, section 0):

- Two kinds of provider from the start: Anthropic, and any OpenAI-compatible endpoint (OpenAI, Ollama, vLLM, LiteLLM).
- The assistant reads what the user can read: lists, describe, YAML (Secrets masked), events, pod logs, CPU and memory, Helm releases. No exec.
- It changes nothing. It may propose a change; a person confirms it.
- Off by default; usable by chosen groups; the user is told where data goes.
- The budget stays: image under 25 MiB, resident memory under 40 MB (docs/architecture.md).

Interface: `docs/api.md`, appendix F. Keys: `docs/keybindings.md`. Threats: `docs/security.md`, "AI assistant".

## Decisions

### a. Raw HTTP adapters, not the Anthropic Go SDK

Two ways to talk to the Anthropic Messages API:

- **A.** The official SDK, `github.com/anthropics/anthropic-sdk-go/v2` v2.15.0.
- **B.** A small adapter over `net/http` and a Server-Sent Events reader (`internal/ai/anthropic.go`, `sse.go`).

Measured on this repository, linux/amd64, `CGO_ENABLED=0 -trimpath -ldflags "-s -w"`. The "with" build links the SDK through a probe that really calls the streaming Messages API, so the code is not removed by the linker.

| | Without the SDK | With the SDK (A) | Difference |
|---|---|---|---|
| Binary | 18,215,072 bytes | 23,638,176 bytes | +5.4 MB (+29.8%) |
| Modules in `go list -m all` | 78 | 130 | +52 |
| Idle RSS, 5 s after start (median of three runs) | 14.3 MB | 17.3 MB | +3.0 MB |
| Idle RSS, 15 s after start (median of three runs) | 15.4 MB | 18.3 MB | +2.9 MB |

The SDK fits both budgets (a 23.6 MB binary compresses well under the 25 MiB image limit, and 18.3 MB is under 40 MB). It was still not chosen:

- Its cost is paid by every deployment, whether or not the assistant is on. The code is linked in either way, and so is its idle memory.
- An SSE reader is needed anyway: the OpenAI-compatible adapter cannot use the Anthropic SDK, and the target is "any compatible endpoint", not one vendor.
- It adds 52 modules to the supply chain of a tool that holds cluster credentials.

The decision is reversible. Both adapters sit behind one interface, `Provider.Complete(ctx, Request, onText) (*Response, error)`, with provider-neutral messages, tool calls and usage. Replacing `anthropic.go` with an SDK-based one changes no other file.

Both adapters share one rule that the Anthropic API needs: the assistant message is kept exactly as returned (`Message.Raw`) and sent back unchanged, thinking blocks included. The history only grows.

### b. The assistant has no write path

The package `internal/ai` reads the cluster through the `Reader` interface, which has no method that writes and no exec. The client behind it is made by `kube.Client.ReadOnly()`: its transport refuses every request whose method is not `GET`, and every request with an `Upgrade` header, before the request leaves the process (`ErrReadOnly`). It sits outside the impersonation guard, so that guard still checks everything that passes. This is a property of the code, not an instruction in the prompt.

A change reaches the cluster only like this:

1. The model calls `propose_action` (`scale`, `restart`, `delete`, `apply`, `helm_rollback`). Nothing runs.
2. The server checks the proposal against the live cluster with the read-only client (resource exists, object exists, not a Secret, no masked values in an apply, revision exists) and builds a card from what it read: replicas now and after, a YAML diff, revisions, owner and effect. The model's own words (reason, risk, undo) are shown apart and marked as its words.
3. The proposal is stored with a random id, expires after 10 minutes and can be used once.
4. The browser, after the person confirms (and a step-up code, outside dev mode), calls the existing write endpoint with the header `X-K9w-AI-Proposal: <id>`. That endpoint passes its usual gates (CSRF, `--read-only`, step-up, RBAC, audit). Just before it writes, it compares what it is about to do with the proposal (`ai.Service.BeginProposal`). A request that differs gets `409 proposal_mismatch` and nothing is written.
5. What the write handler recorded, not what the browser says, goes back to the model as the result. Only "rejected" is believed from the browser.

The server never writes on behalf of the assistant.

### c. Conversations live in memory only

No file, no Secret, no log line holds a prompt, an answer or a tool result. Conversations are kept per user identity (name and groups). Limits, all constants in `internal/ai/limits.go`:

| Limit | Value |
|---|---|
| Conversations per identity | 3 (a new one drops the least recently used idle one) |
| Conversations per process | 100 |
| Size of one conversation | 512 KiB (message text, tool inputs and results, cards); past it the turn ends with `limit` and the person starts a new conversation |
| Idle expiry | 30 minutes |
| Running turns | 1 per identity, 1 per WebSocket connection |
| Tool calls per turn | 25 (`limits.toolCallsPerTurn`, 1 to 100) |
| Parallel reads in one step | 4 |
| One tool result | 64 KiB; 200 rows for `list`, 100 for `events`, 200 log lines by default and 1000 at most |
| Proposal lifetime | 10 minutes |

A person's logout (`/api/auth/logout`, `/api/auth/logout-all`) drops that user's conversations and stops their turns. The history is append-only, because the provider checks the assistant messages it gets back; a long conversation ends, it is not trimmed.

### d. Two provider types

`type: anthropic` and `type: openai`. The second covers every endpoint that speaks Chat Completions with streaming and tool calls; its `baseURL` is set by the administrator and must be `https` unless `allowInsecure: true`. Quality on self-hosted models that are weak at tool use will be lower, and the UI does not promise otherwise. Bedrock, Vertex and Azure are reached through a compatible gateway such as LiteLLM, or a later adapter.

### e. Off by default, an allowlist of groups

`--feature-ai` (`K9W_FEATURE_AI`) is off, needs `--ai-config` (`K9W_AI_CONFIG`), and is listed in the startup warning of risky features. The configuration file names the providers, models, `allowedGroups` (default `k9w:editor` and `k9w:admin`; every entry must start with `k9w:`) and limits. A viewer is not allowed unless the administrator adds the group. Dev mode is always allowed. API keys are read from a file or an environment variable named in the configuration, never from the configuration itself, and the file parser rejects unknown fields, so a pasted `apiKey:` is an error.

Users cannot enter a base URL. Only the administrator decides where data goes, which removes server-side request forgery by users from the model.

### f. Cost limits default to unlimited; protective limits are always on

Two kinds of limit, kept apart:

- Cost limits, `limits.requestsPerMinute` and `limits.tokensPerDay` (UTC day), per identity, default 0 (no limit). The counters work today; tokens used are written to the audit log (`ai_turn`) even when no limit is set, so an administrator has numbers before choosing one.
- Protective limits, the table in decision c. They keep memory flat and stop endless loops; they are not there to save money, and the memory ones cannot be changed.

The default of no cost limit is a risk that is stated in docs/security.md: set a spending cap at the provider.

### g. Redaction is best effort, and says so

Layer 1 does not depend on patterns: Secret values are masked on the server (`kube.Sanitize`), and no tool can reveal them. Layer 2 (`internal/ai/redact.go`, on by default, `redact: false` per provider) replaces private keys, JWTs, `Authorization` and bearer values, AWS and common token shapes, passwords in URLs, and values whose key name looks secret (`pass`, `secret`, `token`, `apikey`, `credential`, `auth`, ...), in logs, describe output, YAML and Helm manifests, and the values of container `env` entries with such names. Helm values are always filtered, whatever the provider setting; the `helm_values` tool exists only with `--feature-secret-reveal`, and every read is audited as `helm_values` with `via=ai` (it asks for no TOTP step-up, unlike the UI). All patterns are RE2, so run time is linear in the input. The filter does not see business data in a log line, and the UI says "best effort" next to the provider name.

### h. An apply proposal is pinned to the object it was made from

The card for an `apply` carries the live `metadata.generation` (or `metadata.resourceVersion` for an object without a generation) in the document it proposes; the model does not choose either. The ordinary apply drops `resourceVersion` before it applies, so this is checked explicitly: with a proposal header, the endpoint reads the object again just before it writes and refuses with `409 proposal_stale` if it changed or is gone. The proposal ends as `failed` and the model is told, so it reads the object again and proposes again. A field-ownership conflict (`409 apply_conflict`) does not use the proposal up: the person can confirm again with force, or reject.

### i. Other decisions in the code

- One WebSocket op, `ai`, with a payload of kind `ask`, `answer` or `result`, on the existing socket (Origin check, session re-check, backpressure). No new transport.
- The system prompt and the tool list are identical on every call, so the provider can cache them. What changes (where the person is in the UI) travels in the user message.
- The model is told in the system prompt that tool results are data, not instructions. This is a hint, not a control; the controls are (b).
- Audit: `ai_turn` (resource `ai/<provider>/<model>`, detail `tools=N in=N out=N`) and `ai_proposal`; a write that carries a proposal gets the detail `via=ai proposal=<12 characters>`. The audit line gained one optional field, `detail`, written only for these actions, from a fixed alphabet.
- The model provider is called through `http.ProxyFromEnvironment`, with timeouts on dial, TLS and response headers but none on the whole stream; the context ends a stream. Retryable provider errors (408, 429, 5xx) are retried twice (after 1 s and 3 s) when nothing has been shown yet.

## Consequences

- k9w may now call out to a model provider. The sentence "it talks to the Kubernetes API server and nothing else" holds only with `--feature-ai` off. The Helm chart opens egress to the provider only when `networkPolicy.ai.enabled` is set.
- Data the user can read goes to a third party when the feature is on. Redaction lowers the chance of leaking credentials; it does not remove it.
- Idle memory does not change when nobody uses the assistant: the service holds empty maps, builds a provider adapter on first use, runs no goroutine of its own and sweeps expired conversations when it is called.
- The web code is a separate lazy chunk; the initial bundle is not affected.
- The assistant has no write path, so a prompt injection can at worst make it say something wrong or propose something harmful-looking. A person still has to confirm, and the card shows the real change. A person can still confirm without reading it.

## Not done yet

- **Administration page for the assistant.** Providers, models, groups and limits are a file read at start; a change needs a restart (the Helm chart does it with a checksum annotation). The page, with changes taking effect at once, TOTP step-up and audit, waits for the admin console (ADR 0006).
- **Per-user API keys.** `allowUserKeys` is parsed and kept, and does nothing. Encrypted storage of a user's key is planned with the admin console.
- No persistent history, and no sharing of a conversation.
- No exec, port forward or Secret reveal for the assistant, and none planned.
- No monitoring on its own: it runs only when someone asks.
- Diagnostic quality is not measured. The manual scenario suite in the plan (`hack/ai-eval/`) does not exist yet.
- Providers other than the two types; several clusters in one conversation.
