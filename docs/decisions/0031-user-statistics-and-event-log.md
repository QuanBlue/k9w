# 0031. Statistics per user and an event log with refused questions

Status: accepted (2026-12-23). Extends [0008](0008-ai-assistant.md) and [0014](0014-central-conversations.md).
Plan: [docs/plans/user-statistics.md](../plans/user-statistics.md).

## Context

The statistics had totals only, and the audit log names a refused message by a hash. An administrator could
see that the assistant refused something, not who asked what. In a cluster the audit log k9w can show also
lives in the memory of one replica, so it cannot answer such a question later.

## Decision

1. **Counters per user** in one more central document (`k9w-user-stats`), with the buckets and the 90 days of
   the statistics. They hold counts and names only.
2. **An event log** of what k9w refused (`k9w-events-0` to `-7`): time, account, address or chat, object,
   reason. Sealed with a key derived from `conv-key`, kept 30 days, per user at most 1000 refusals of
   the assistant, 1000 other refusals, 300 sign-in failures and 1000 ordinary questions. The limits are apart,
   so a flood of cheap refusals, or of sign-ins in a user's name, does not push out a refused question.
3. **The text of a question is stored here, as far as the setting `questionLog` allows:** `refused` (the
   default), `all` or `off`. It holds what the model gets from the person: the question, the pinned goal, the
   reason of a rejection, a quoted chat message. It is redacted first, then cut to 2000 characters around what
   the guard matched, with a mark. The answer is never stored.
   A turn uses the lower of the level it began with and the one in effect, and what was
   typed at `off` is never stored later. A configuration saved without the field keeps the level. The file lock and the change audit
   of the assistant's settings apply.
4. **Only a super-admin reads the text.** A cluster admin sees that there was a question, for its clusters.
   Reading is audited (`ai_questions_read`, once per reader and target in 10 minutes per replica), and so is
   deleting (`ai_questions_delete`, with step-up). No second factor is asked for to read.
5. **People are told.** While the level is not `off`, the assistant and Profile > AI say that administrators
   can read these questions.
6. **The audit log stays free of text.** Its hash matches the record.
7. **A name typed at a failed sign-in that is no account is not recorded:** people type passwords there.

## Consequences

- The promise that an administrator never reads what a person asked no longer holds for refused questions, or
  for any question at `all`. Conversations and answers stay unreadable to administrators, as before.
- A refusal the model words itself is an ordinary answer to k9w. Only `all` shows such a question.
- Redaction is best effort: a secret in a form it does not know is stored as typed.
- Records survive the deletion of the account. Those of an earlier account with the same name are marked.
- With an older chart the Secrets are missing: k9w runs as before, without these two parts.
