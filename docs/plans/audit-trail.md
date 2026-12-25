# Plan: a complete audit trail (reads, refused reads, interrupted writes)

Status: approved and built 2026-12-25; all five recommendations of section 7 accepted. The owner added a Loki format for
the webhook. Decision: [ADR 0032](../decisions/0032-read-audit-and-write-start.md).

## 1. Goal

After an incident, even one in which the browser tab or the k9w pod died, the exported audit log answers:

1. What did this person look at, in which order? (opt-in)
2. Which reads were refused, and on which object?
3. Was a write in progress when the pod died, and on what?

Not a goal: a tamper-proof store. k9w emits the lines; the log collector or the webhook receiver keeps them.

## 2. What exists today (v0.19.5)

| Event | Audit log | Where |
|---|---|---|
| Write, reveal | One line, **after** the answer | `gate`, `internal/server/write.go` |
| Opening a container log | Yes, at most once a minute per container | `auditLogs`, `internal/ws/streams.go` |
| Describe, YAML, lists | Nothing | `handleObject`, `handleDescribe`; WebSocket `sub` |
| Read refused by k9w (role, cluster access) | `security_event` with `kind=forbidden`, **no object** | `securityLine`, `internal/stats/security.go` |
| HTTP read refused by the cluster's RBAC | **Nothing**: `watchRefusals` returns early on purpose | `internal/server/security.go` |
| Read in a protected namespace | `protected_namespace_denied`, with the object | `auditProtected`, `internal/server/protect.go` |

The early return has a reason that stays valid: browsing past one's rights is not an attack. Such a read may enter
the audit log, but must not count toward `suspected_attack`.

## 3. Item 1: read audit

Setting `audit.reads` (`--audit-reads`, `K9W_AUDIT_READS`), a startup setting shown read-only in Admin:

| Value | Records |
|---|---|
| `off` (default) | As today, plus refused reads (section 4) |
| `objects` | Describe, YAML, history, rollout, Helm history, manifest and notes |
| `all` | The above, plus each list, xray, overview, traffic and right-sizing view opened |

New action `object_read`, with the existing fields. An example:

```json
{"time":"...","user":"alice","sourceIP":"10.0.0.7","action":"object_read","resource":"apps/v1/deployments","namespace":"shop","name":"api","outcome":"success","detail":"cluster=prod view=describe"}
```

- **A list** has an empty name; an empty namespace means all. The line says that the list was opened, not which rows were on screen or later updates.
- **Assistant and chat reads** are recorded too, with `via=ai` or `via=telegram`; otherwise asking the assistant would bypass the trail.
- **Never recorded:** object content, and the text of filters and label selectors.
- **Repeats:** once a minute per user, address, cluster, view, object and outcome, with the bounded map `auditedLog` uses. When the map is full, everything is recorded.
- **Background refreshes** are marked `background=true`, not skipped: the header comes from the client, so skipping would let a user hide reads.

**Reads must not push out writes.** The console keeps 5000 events in memory, or two files of 10 MiB. Read lines
therefore go to stdout and the webhook only, not to the ring or the file. In the webhook queue (10,000), reads are
dropped first once it is half full, and the drops are counted separately. The Audit page says where reads are.

**Statistics:** `object_read` is ignored before any counting in `Collector.Record`. Today a `denied` event is counted
as a refusal before the `quiet` list is looked at, so adding it to `quiet` is not enough.

## 4. Item 2: the object of a refused read

- **Refused by k9w:** `security_event` also gets the resource, namespace and name. `refusedTarget` already extracts and validates them for the event log; `SecurityIn` has to carry them. `resource` changes from `security` to the object's type when one is known, which a SIEM rule may match on: release note.
- **Refused by the cluster (HTTP):** a new `object_read` line with outcome `denied`, at every value of `audit.reads`.
- **Refused by the cluster (list over WebSocket):** the same line, written where the 403 of the first list reaches the subscriber.
- Neither cluster case calls `SecurityIn`, so thresholds and Statistics do not change.

## 5. Item 3: a line before the write

New action `write_start`, new outcome `started`, always on:

```json
{"action":"write_start","resource":"v1/pods","namespace":"shop","name":"api-0","outcome":"started","detail":"op=9f2c41d07ab3 action=delete cluster=prod"}
{"action":"delete","resource":"v1/pods","namespace":"shop","name":"api-0","outcome":"success","detail":"op=9f2c41d07ab3 cluster=prod"}
```

- **Where:** in `mutationContext`, which the object, action and Helm writes call after their checks and just before the API call. `gate` puts the hook in the request context. It fires once per request (a drain calls it more than once).
- **A write k9w refuses** has no start line: nothing was sent. One the cluster refuses has both, the second with `denied`.
- **Reading it:** a `write_start` without a line of the same `op` means the outcome is unknown; check the object.
- **A separate action**, not a second `delete` line, so that existing counts and alert rules do not double.
- **Detail is limited to 160 characters**, and a longer one is replaced as a whole by `<invalid>`. `op` goes first and long notes (drain pod lists, proposals) are shortened to fit.
- **Limit:** the line is handed to stdout (and the file) before the API call. A pod kill does not lose it there. A node loss before the collector reads it can, and so can a kill before the webhook sends its batch. There is no `fsync` and no waiting for the webhook: a slow receiver must not block a write in an incident.

Shells and debug sessions already have start and end lines. Port forwards are not covered in this version.

## 6. Work packages

Each one can be merged alone. All go into one release.

| WP | Content | Size | Depends on |
|---|---|---|---|
| 1 | `write_start`, `op`, detail budget, statistics and activity ignore it | S | none |
| 2 | Refused reads: target in `security_event`, `object_read` denied over HTTP and WebSocket | M | none |
| 3 | `audit.reads`: flag, Helm value and schema, HTTP reads, lists, assistant and chat, repeats | L | 2 |
| 4 | Sinks: route reads past the ring and file, webhook priority and counters | M | 2 |
| 5 | Audit page labels, filter and note; ADR 0032; `security.md`, `api.md`, wiki, site, changelog | M | 1 to 4 |

WP 2 must not be released without WP 4: refused reads would otherwise fill the ring.

**Tests that decide whether it is done**

1. Kill the process with SIGKILL while a fake API server holds a delete: stdout has the `write_start`, and no `delete` line.
2. Every write route gives exactly one start and one end line with the same `op`; every write k9w itself refuses gives no start line.
3. A route table test: each GET under `/api/` is either classified as a read view or listed as exempt, so that a new route cannot be forgotten.
4. A viewer refused on a Secret, over HTTP and as a list: one `denied` line with the object, and unchanged security counters.
5. 20,000 reads do not remove an earlier write from the ring, the file or a stalled webhook queue.
6. No Secret value, selector or filter text appears in any line.
7. Benchmark of the read path with `all`, before and after.

Then the usual gate: lint, race tests, Helm audit, `make size`, both e2e lanes.

## 7. Decisions of the owner (all accepted)

| | Question | Recommendation |
|---|---|---|
| D1 | Default of `audit.reads`? | `off`: volume and privacy of the users |
| D2 | Record cluster-refused reads even when `off`? | Yes: few lines, and security teams ask for them |
| D3 | Can `audit.reads` be changed in the console? | No: whoever is audited should not switch it off there |
| D4 | Keep reads out of the console's own log? | Yes, stdout and webhook only; a separate file can come later |
| D5 | Tell users when reads are recorded? | Yes, one line in Profile, as for the question log (ADR 0031) |
