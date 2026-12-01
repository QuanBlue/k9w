# 0012 — Several replicas and a persistent audit log

Status: accepted
Date: 2026-12-01

## Context

Rate limits, lockouts, logged-out sessions and session activity lived in the memory of one process, so the chart ran one pod with strategy `Recreate`: every upgrade and every node drain was an outage. In a cluster the audit log was standard output plus the latest 5000 events in memory. k9w promises that it needs no database, and this change keeps that promise. OIDC is out of scope.

Guarantees and limits as an operator sees them: [security.md](../security.md#replicas). Setup: [deploy.md](../deploy.md#replicas).

## Decisions

### a. Shared state in the Secrets of k9w's namespace

Replicas share state through the same Secret store as accounts and keys: read, change, write with the `resourceVersion` as the precondition, try again on `409`. No database, no new kind of object, no new verb: `get` and `update` on Secrets named in the Role. The chart creates `k9w-logins` and `k9w-activity` only for more than one replica.

Not chosen: Redis or SQL (a component to run and protect), ConfigMaps (same cost, less protected), watches (a `list`/`watch` permission and a cache to keep correct; polling on demand costs little and says exactly how old a copy may be).

### b. Each kind of state has its own consistency

| State | Kept in | Other replicas see a change | When it cannot be read or written |
|---|---|---|---|
| Logged-out and replaced session IDs | `k9w-keys` (as before) | within 2 s: read again when a request finds the copy older | the last copy serves 10 s, then signed-in requests get `503` |
| Logout-all, disabled, deleted, regrouped, new password | user record | within 4 s (the cache is 5 s with one replica) | `503` once the cache expires |
| Step-up | the sealed cookie; the replaced ID is claimed in `k9w-keys` | at once; one replica wins the claim | the account's other sessions are ended instead (as before); if that fails too, the step-up fails |
| Per-username limit and lockout | `k9w-logins`, written before the password check and after it | at once | sign-in refused (`503`) |
| Limit per client address | memory, divided by the number of replicas | approximate | – |
| Session activity (idle timeout) | `k9w-activity`, written rarely | up to 90 s late | a session may end early, never late |
| Clusters and access tables | `k9w-clusters`, read every 4 s | about 4 s | after 15 s only `k9w:admin` gets in |
| Assistant settings and keys | `k9w-ai`, read every 4 s | about 4 s | the last configuration stays |

An open WebSocket is re-checked every 60 seconds, as with one replica. Its checks before a new log stream or shell count a passed check for 1 s instead of 5 s, so that the two delays together stay within 5 s.

A login attempt is a reservation first: attempts spread over replicas count against one limit, and an attempt whose outcome never arrives counts as a failure after a minute. Names are stored as HMACs. Attempts that arrive together share one write.

### c. No leader

The cluster health monitor and the volume statistics poller run in every replica. They only read, and the replica that answers a request uses its own result. A leader would need a Lease permission and a way to hand results around. The cost: that much more load on the API servers, and one `cluster_down` or `cluster_up` audit line per replica.

### d. What stays in one replica

Assistant conversations, proposals, token budgets and the pause after blocked messages; the WebSocket hub and its limits; the password hashing slot. The Service gets `sessionAffinity: ClientIP`; proxies that pick pods themselves need cookie affinity. A request about something another replica holds fails closed (`proposal_mismatch`, `not_found`), and the page says the conversation is gone. Sharing conversations would put cluster data into the shared store.

### e. The chart says how many

`replicaCount` (1 to 10) is passed to the pods as `K9W_REPLICAS`; pods do not discover each other. With 1 the manifests are as before. Above 1: `RollingUpdate`, a PodDisruptionBudget, preferred anti-affinity, and volumes must be `ReadWriteMany`. Dev and local mode refuse more than one replica.

### f. Audit sinks

Standard output always. Optionally:

- **A file** on a volume (`--audit-file`, chart `audit.persistence`). Each replica writes its own `audit-<pod>.jsonl`: appends of several writers to one file are not safe on network volumes. The console merges the newest 32 files by time. Files of old pods are removed beyond 30, once silent for a day.
- **A webhook** (`--audit-webhook-url`): JSON lines over HTTPS (plain HTTP to loopback only), a queue of 10 000 events, retries with backoff. It never delays a request: what does not fit is dropped and counted. No redirects. The address policy refuses link-local, metadata and k9w's own API server; private and loopback addresses are allowed, because only the operator sets the URL. Syslog or object storage can be fed by a collector behind it.

Statistics follow the same pattern: `stats-<pod>.json` per replica, the 32 written last summed when read.

## Consequences

- Upgrades and drains keep the service up. A lost pod loses its conversations and open streams.
- More API requests. With 3 replicas and 200 active users, at most about: 30 revocation reads a minute per replica (more, up to 120, while many requests run longer than a second), 30 reads a minute per replica for clusters and assistant settings, 2 activity writes a minute per replica (none with the default timeouts), 2 writes per login attempt, and the account reads there were before. Idle replicas together make about 3 requests a second.
- Some limits are weaker than with one replica: the burst per client address is up to 40 with 10 replicas, and assistant budgets apply per replica.
- Expiry times written by one pod are read by another: node clocks must be synchronised.
- While a release grows from 1 replica to more, the old pod runs beside the new ones for a moment and does not see their sign-outs or lockouts.
