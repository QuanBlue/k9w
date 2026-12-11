# 0021 — Seeing a Secret asked for in Telegram

Status: accepted (owner, 2026-12-11), amended the same day (below)

## Context

The Telegram group has one shared, read-only identity, so the bot cannot tell an administrator from anyone else, and it never reads Secrets. People still ask it for Secrets. They need a way to prove who they are and then see the value, without the value staying in a chat.

## Decision

**The value never goes through Telegram or the assistant.** The bot only sends a one-time link to a k9w page. The rule that the group reads no Secrets stays.

1. **Pairing, once per account.** A signed-in person makes a one-time code in k9w (step-up) and sends `/pair <code>` in the *private* chat with any k9w bot. k9w then shows the name and ID of that Telegram account, and the person confirms it there (step-up). Only then is it paired: a code read by someone holding a leaked bot token pairs nothing. The Telegram user ID is the same for all bots, so one pairing serves every bot and cluster. One Telegram account pairs with one k9w account, and the reverse. Pairing grants no rights.
2. **The request.** When the assistant is refused a named Secret in the group, or someone sends `/secret [cluster] <namespace>/<name>`, k9w stores a request (asker's Telegram ID, bot, cluster, namespace, name; 15 minutes) and answers with a button to the private chat with the same bot (`t.me/<bot>?start=v_<id>`). Nobody else can use it. When a bot serves several clusters and `/secret` names none, it asks which one. The answer says nothing about whether the Secret exists.
3. **OTP, 30 minutes.** In the private chat the bot asks for a TOTP code. A right one opens a 30-minute window for that person, on every bot. It is fixed, not extended by use. It ends early with `/lock`, when pairing is removed, when the account is disabled, and when its session epoch, ID or TOTP changes. Someone not paired gets the steps to pair; an account without TOTP is told to add it (a passkey cannot be used in a chat).
4. **The private chat.** Within the window the person may also ask questions. The assistant then reads as *that person* on that cluster (their own rights, not the group's), still read-only and still without Secrets. It needs the same right to the assistant as the web UI (`allowedGroups`), and the chat switch of the cluster must be on.
5. **The link.** `<k9w>/#tgsecret=<token>`: 32 random bytes, stored only as SHA-256, 60 seconds, one use. The token is in the fragment, so it is in no request line, proxy log or Referer. The page removes it from the address bar at once and redeems it with a POST only when the person presses **Show Secret**, so a link preview cannot use it up. The values disappear after 60 seconds, on Hide, and when the page is hidden. No session is created.
6. **Every gate runs again when the link is redeemed**, in the order of `gate()`: account, pairing and window still valid → cluster access → `protect` → `features.secretReveal` → the per-cluster switch → Kubernetes RBAC as the person. The OTP takes the place of the step-up. The token is used up before the Secret is read, whatever the outcome.
7. **Off by default, per cluster.** `privateSecrets` in the alert settings of the cluster; only a super-admin may change it. With it off, the bot says to open k9w.

## Limits and storage

- Wrong OTPs: 5 per person in 15 minutes, then refused for 15 minutes, counted in the store so that it holds on every replica. They never count towards the account's sign-in lock: a chat must not be able to lock someone out. TOTP replay protection is the shared one (`LastStep`).
- Private messages and `/secret`: 20 per Telegram account a minute; more are dropped without an answer, because anyone can write to a bot.
- Pair codes: at least 50 random bits, 10 minutes, SHA-256 only, 5 wrong tries per Telegram ID in 15 minutes. Only the private chat accepts them.
- Pairings, windows, requests and tickets live in the alerts store, bounded and pruned, in one record sealed with the token key under its own AAD. Writing that Secret is therefore not enough to add a pairing. If the record cannot be opened, the feature is refused; it never starts over silently.
- The bot deletes the OTP and `/pair` messages after reading them (best effort). Deleting is tidying, not protection: both are single-use.

## Audit

Pair, unpair, OTP accepted/refused, request and redeem are audited under the k9w username with the Telegram ID and cluster; redeem is `secret_reveal` with `via=telegram`. No code, token or value is ever logged.

## Consequences

The device that opens the link must reach k9w. Whoever opens the link first within 60 seconds sees that one Secret. Someone with an unlocked phone inside the window can open Secrets the person can read; `/lock` and the per-cluster switch limit this.

## Amendment (owner, 2026-12-11): values in the private chat

With a second switch, `secretsInChat` (off by default, per cluster, super-admin only, needs `privateSecrets`), the bot answers a verified person with the values themselves and deletes the message after one minute. Points 3, 4, 6 and the limits above stay: the same OTP window, and every gate of a redeemed link runs, audited the same way.

What it gives up: the values pass through Telegram's servers, the bot token can read them, and a phone may show them in a notification or keep a screenshot. Deleting is best effort; k9w notes the message in the sealed record, so a restart or a new leader still deletes it. The message forbids forwarding and saving. A Secret that is too long for one message is sent as a link. Values still never reach the assistant, the log or the audit log.
