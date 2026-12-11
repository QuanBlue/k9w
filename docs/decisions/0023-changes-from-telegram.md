# 0023 — Changing a resource asked for in Telegram

Status: accepted (owner, 2026-12-11)

## Context

People ask the bot to change things ("set the memory limit of api to 1Gi"). The bot only read, so the person had to open k9w and describe the change again. A chat is a bad place to approve a write: the screen is small, the account may be open on a stolen phone, and the bot token can leak.

## Decision

**Telegram asks, k9w approves.** The bot never writes to a cluster and no button in the chat applies anything.

1. Only in the private chat, with a paired account and an open 30-minute window (ADR 0021), only on a cluster where the person may use the assistant. The group stays read-only.
2. The assistant prepares a proposal exactly as in the web UI, in the person's own conversation and with the person's own rights: the same actions, checks and refusals, the same 10 minutes of life.
3. The bot sends what would change: kind, name, namespace and the changed lines (at most 30, values of Secrets never), with a `Review in k9w` button. The link is `<k9w>/#ai=<conversation>`. It carries no right: it opens the conversation only for the account it belongs to, after a sign-in.
4. The person approves in k9w. That goes through every gate of a write there: CSRF, `features.readOnly`, the per-cluster rules, the step-up and Kubernetes RBAC, and is audited as any other write.

## Consequences

Whoever holds an unlocked phone inside the window can cause a proposal, not a change. With `features.readOnly` on, or without a right to write, the assistant says so and proposes nothing. Without an external URL that a phone can open, the bot says where to find the proposal instead of sending a button.
