# 0015 — One central state for all replicas

Status: accepted
Date: 2026-12-01
Supersedes in part: [0012](0012-replicas-and-audit-sink.md) (statistics, assistant budgets, audit files, which Secrets the chart creates), [0010](0010-port-forward.md) (forwards end at a restart), [0013](0013-webauthn.md) (challenges in memory).

The stored assistant conversations are [0014](0014-central-conversations.md).

## Context

[0012](0012-replicas-and-audit-sink.md) shared what signing in needs. Statistics, assistant budgets, port forwards and passkey challenges still lived in one pod. With several replicas an admin saw the numbers of some pods only, a token budget counted once per replica, and a request that reached another pod failed. With one replica a restart set the numbers to zero.

The owner's rule: the admin sees **one set of totals**, never numbers per pod, and a restart, a rollout or a new pod name loses nothing, except at most about 30 seconds of the counts of a pod that dies suddenly. Still no database.

## Decisions

### a. Four more Secrets, in a cluster at any number of replicas

| Secret | Holds | Written |
|---|---|---|
| `k9w-stats` | the statistics, gzip, at most 900 KiB | every 30 s and at shutdown |
| `k9w-ai-usage` | tokens per user and UTC day (2 days), recent request times, cooldowns | every 10 s, sooner after more than 10% of a daily limit |
| `k9w-portforwards` | one record per port forward | when made or ended; activity at most every 15 s |
| `k9w-challenges` | passkey challenges, 2 minutes each | per passkey request |

The Helm chart creates all of k9w's Secrets empty and the Role grants `get` and `update` on their names. k9w has no `create` or `delete`. One replica uses the same Secrets as several: one code path, and nothing is lost at a restart.

### b. Counters: delta, compare-and-swap, applied once

A process counts in memory and adds that to the central document: read, add, write with the `resourceVersion` as the precondition, try again on `409`. The counts leave memory only after a confirmed write. The document remembers the last batch of each process, so a write whose answer got lost is not added again. A view is the central document plus what this process has not written yet.

- **Statistics.** A read is at most 2 s old; if it fails the answer says `stale`. Above 900 KiB the oldest detail is merged. Active sessions come from `k9w-activity`: a new one is published within about 1 s, the end of an idle one may show up to about 90 s late. A `stats.json` found on a data volume is added once and renamed to `stats.json.imported`. Local mode keeps `stats.json`, through the same code.
- **Daily token limit.** A turn is checked against the central count (at most 2 s old) plus the unwritten one. Another replica's tokens are seen about 10 s late, so turns running at the same time can pass the limit by what they use in that window. When the counts could not be read for 1 minute, turns with a daily limit are refused (`busy`).
- **Requests per minute** are not written per request: each replica counts them against the whole limit. A browser tab sends its turns over one WebSocket, so they reach one replica; a limit divided between replicas refused users long before it. A user with tabs on several replicas can make up to the limit on each; the daily token limit stays one central count.
- **Cooldown** after blocked messages is central.

### c. Port forwards work on any replica, and survive restarts

A record holds the SHA-256 of the token, never the token. What is needed to serve it is sealed with a key derived from the session key and bound to the record's ID and token hash. The replica that gets a request checks session, revocation, cluster, credentials, pod UID and RBAC again, then opens its own stream to the pod. Stop, logout or lost access on one replica cuts the streams elsewhere within a few seconds (records are compared every 2 s). Limits per user and in total count all replicas; the bounds on requests and connections of one forward are per process.

A shutdown keeps the records: the link keeps working on the next pod. This replaces "ends at a restart" of 0010. Expiry, the idle time and every access check apply as before. When the list cannot be reached, forwards are refused with `503` (a held one serves 10 s on the last copy).

### d. Passkey challenges

Records are named by a hash of the session and purpose, and sealed. Taking one removes it with a compare-and-swap before it is checked, so it is answered once, on any replica. At most 8 per account, 1024 and 512 KiB in all. When the store fails, the passkey step answers `503 auth_unavailable`; TOTP is not affected. A TOTP code was already accepted once across replicas (the last used time step is written with the user record's compare-and-swap).

### e. Audit stays outside

k9w keeps no central audit log: standard output and the webhook of 0012 are the full log. With several replicas there are no audit files (`--audit-file` and `audit.persistence` are refused). The console shows the recent events of the replica that answered, and says so, with the webhook's host. One replica may keep `audit.persistence`.

A data volume (`persistence`) is refused above one replica too: nothing shared is kept on it.

## Consequences

- Restarts and rollouts keep statistics, budgets, forwards, lockouts and sessions.
- A pod that dies without a shutdown loses up to 30 s of its statistics and 10 s of its token counts. Challenges and forwards are written before they are used.
- More API requests: a pod with something to count writes at most 2 statistics and 6 usage updates a minute, more only near a daily limit. A passkey step costs one read and one write.
- Whoever can write these Secrets can change the numbers, delete records, or put back a record they copied before it was removed. Without `k9w-keys` they cannot make a forward or a challenge, or read the sealed part.
- Assistant conversations and proposals are still per replica, so cookie affinity is still useful for the assistant (and for WebSockets). (Superseded by [0014](0014-central-conversations.md).)
- Etcd holds more, partly in plain text: user names, the namespace and pod of each forward, usage counts. Encryption at rest is recommended as before.
