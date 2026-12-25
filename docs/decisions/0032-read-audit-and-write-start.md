# 0032. Reads in the audit log, and a line before each write

Status: accepted (2026-12-25). Extends [0031](0031-user-statistics-and-event-log.md).
Plan: [docs/plans/audit-trail.md](../plans/audit-trail.md).

## Context

The audit log had a line for each write, sign-in, shell and log read, written after the answer. After an incident
it could not say what somebody looked at, which object a refused read was about (a read refused by the cluster had
no line at all), or whether a write was on its way when the pod died.

## Decision

1. **Reads are opt-in.** `audit.reads` is `off` (default), `objects` or `all`. A read is an `object_read` line that
   names the object and the view, never content, a filter or a selector. The assistant's and the chats' reads count
   too (`via=`). The same read is written at most once a minute.
2. **A read the cluster refuses is recorded at every level.** It does not count as a security event: browsing past
   one's rights is not an attack.
3. **`write_start` is written before a change is sent**, always, with an `op` that the line of the outcome repeats.
   One without the other means the outcome is unknown. A debug session has one too, with the name of the container
   or pod it is about to make.
4. **Reads go to standard output and the webhook only.** The console's log is bounded (5000 events, or two files of
   10 MiB), and reads would push the writes out. In the webhook's queue reads are dropped first.
5. **A startup setting, not one of the console**: whoever is audited should not switch it off there. Users are told
   in Profile > Activity while reads are recorded.
6. **The webhook also speaks Loki's push API** (`audit.webhook.format: loki`), with the fixed labels `app="k9w"` and
   `log="audit"` or `"reads"`, so that each can have its own retention. Plain HTTP to a receiver inside the cluster
   needs `allowHTTP`, and is refused together with a token.

## Consequences

- k9w emits the trail; a log system keeps it. Without a collector or a webhook, reads are gone with the pod's log.
- `security_event` lines name the type of the refused object in `resource` where it is known, instead of `security`.
  A rule that matches `resource="security"` has to match the action.
- A pod kill does not lose a line that is on standard output. The loss of the node before it was collected can, and
  so can a kill before the webhook sent its batch. k9w does not wait for the receiver: a slow one must not block a
  change during an incident.
- Not covered: a `write_start` for port forwards and for changes in the admin console.
