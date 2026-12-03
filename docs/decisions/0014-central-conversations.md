# 0014 — Assistant conversations stored centrally, encrypted

Status: accepted
Date: 2026-12-02
Supersedes in part: [0008](0008-ai-assistant.md) decision c ("Conversations live in memory only") and the consequence "No persistent history"; [0015](0015-central-state.md) consequence "Assistant conversations and proposals are still per replica".

## Context

[0008](0008-ai-assistant.md) kept conversations in the memory of one process. With several replicas a question that reached another pod found nothing ("that conversation does not exist"), so the assistant needed cookie affinity, and every restart or rollout lost every conversation. The owner's rule ([0015](0015-central-state.md)): a restart, a rollout or a new pod loses nothing, and any replica answers. Still no database, no new permission to create Secrets, and etcd must not carry much.

A conversation holds cluster data: YAML, logs and events the user read, after the credential filter. Keeping it means keeping that data, so it must be unreadable to whoever can only read Secrets.

## Decisions

### a. A fixed pool of 16 Secrets

The chart (and the kustomize install) creates `k9w-conv-0` … `k9w-conv-15` empty; the Role grants `get` and `update` on these names, like the other state Secrets. A conversation lives in shard `fnv32a(id) mod 16`. Each entry is a small plain header (owner, cluster, a hash of the identity key, last use, a write sequence, the revision, a hash of a waiting proposal's ID, the sealed title and model) and the conversation itself. A shard stays under 900 KiB: a write that would pass it drops the shard's least recently used conversations. Total: at most about 14 MiB.

Local mode keeps the same 16 shards as files `conversations/conv-N.json` (mode 0600, directory 0700) next to the users file. Dev mode keeps conversations in memory.

### b. Sealed with conv-key, bound to the conversation and its owner

`k9w-keys` gets a new key, `conv-key`, created at the first start after the upgrade like the others. Each conversation is gzip-compressed, then sealed with AES-256-GCM under it; the additional data is (conversation ID, owner, cluster), so a record moved to another ID, owner or cluster does not open. The title is sealed apart, with the same binding, so the list needs no full record. Without `conv-key` nobody reads a conversation, even with read access to the Secrets; whoever deletes `conv-key` makes all of them unreadable (they are dropped as they are met).

### c. Size and retention

A stored conversation is at most 256 KiB after compression. A bigger one is stored compacted, the way the assistant compacts: older tool results become stubs, then the oldest questions leave the history (the summary stays and says so), then the oldest items of the transcript. The copy in memory is not shortened.

A conversation unused for 7 days is deleted; an account keeps its 10 most recently used ones (a new one drops the oldest at once). Every replica runs the retention every 10 minutes; deletes are compare-and-swap writes that check the last use again, so a conversation used on another replica meanwhile stays.

A conversation that does not fit even compacted (a single huge message) is not stored: the replica that holds it keeps it, without reading the store for it, until it is idle for 30 minutes; the stored copy, if any, stays the last one that fitted.

### d. Writes, reads and two tabs

A finished turn is saved before its `done` event is sent (it waits at most 3 s for the store; a save that fails is tried again), so the next message may reach any replica and a pod killed right after an answer does not lose it. Other changes are saved after 2 s. A turn that is still running lives only in its pod: a pod that dies in it loses that turn and nothing before it. A graceful shutdown saves what is pending.

Before a conversation is used (a question, a snapshot, a proposal), the replica reads it from its shard unless it has unsaved changes of its own. So whichever replica gets the next question continues it: the assistant needs no affinity. WebSockets still do (a running turn streams over one).

Each write names the sequence it is based on; a stored conversation with another sequence refuses it (optimistic lock), and the replica drops its copy. Each turn gives the conversation a new revision, sent to the browser with the end of the turn and in the snapshot; the browser sends it with its next turn. A tab that shows an older revision is refused with code `conflict` ("This conversation was just updated in another tab or window. Reload it to continue."), and reloads the conversation. Two tabs that ask at the same moment on two replicas: the first save wins, the other turn is lost and its tab gets `conflict` at its next question.

### e. Proposals stay one-use across replicas

A card's ID is drawn so that it falls in its conversation's shard, and the header carries a hash of it. The replica that gets the write reads that one shard, finds the conversation, and stores the "used" state with a compare-and-swap **before** the write runs; the outcome is stored after it. No write runs unless "used" is stored: when a turn starts on the conversation in between, or the store cannot be written, the write is refused (`409 proposal_mismatch`, or `503 proposal_unavailable`, which says the proposal may count as used: a write that timed out may have landed). A proposal cannot be used twice, on the same pod or another one. The 10-minute expiry is unchanged.

### f. Who reads, who deletes

Only the owner reads a conversation (same username, groups and cluster, as before). An administrator does not: `GET /api/admin/ai/conversations` gives the number and size per account, and `DELETE /api/admin/ai/conversations/{user}` (admin, CSRF, step-up, audited as `ai_conversations_delete`) deletes them. The owner deletes their own from the history sidebar.

Deleting an account, disabling it, resetting its second factors, ending its sessions (an admin's `revoke-sessions`, the user's sign-out everywhere) delete its conversations, from the server and from `k9w user`, also when the assistant is off (deleting needs no key) and when the request that caused it is cancelled. A plain logout keeps them: what the next sign-in continues is what a restart must not lose. A shared computer should use sign-out everywhere, or delete the conversation.

A deletion that fails (the store cannot be reached) is logged and tried again in the background, one retry loop per account name, with a wait that doubles from 10 seconds to 10 minutes, until it succeeds, the process stops, or 7 days have passed (the retention removes what is left). The retry deletes what the account has stored when it succeeds, so an account of the same name created while the store was down loses its conversations too.

Another replica may hold a conversation of that account that was never stored yet (its first turn still running, or its first save failing). So a deletion also writes a **deletion marker** in every shard: a hash of the username and the time. The first write of a conversation started before the marker is refused in the same compare-and-swap, and that replica drops its copy; a conversation started after it (a new account with the same name, or the same person signing in again) is stored. Markers are kept 7 days (no conversation started before can still be waiting for its first write; the save of one is retried every 5 seconds while the store fails), at most 2000 per shard (about 70 KiB, which fits next to a full shard in one Secret). A replica that holds a copy the store does not have (unsaved, or too large to store) compares it with the marker whenever that conversation is used or the account's conversations are listed, and drops it when the marker is newer than the conversation's start; a marker that cannot be read leaves the copy until the next access. Replicas compare their clocks here: a skew of a few seconds can let a conversation started just before the deletion through, or refuse one started just after it.

## Consequences

- Restarts, rollouts and a different replica keep conversations; a pending proposal can be confirmed on any replica.
- Cluster data the user read (YAML with Secrets masked, logs, events, after the credential filter) now persists for up to 7 days in Secrets, sealed. Etcd encryption at rest still helps, but the content is not readable from etcd or from a Secret read alone.
- **Threat model.** Whoever reads both the `k9w-conv-*` Secrets and `k9w-keys` reads every conversation. `k9w-keys` was already the most important asset (session, TOTP and AI keys); it now also guards conversations. Whoever reads only the conversation Secrets learns usernames, clusters, how many conversations and how big, and when they were last used. Whoever can write them can delete conversations, or put back a copy taken earlier (a used proposal could become usable again until it expires, still only for its owner, through the write gates and their RBAC).
- More API requests: a turn costs about one read and one write of one shard; the history list reads all 16 shards; retention reads all 16 every 10 minutes per replica.
- Capacity: 16 shards × 900 KiB hold about **56 conversations of the maximum stored size** (256 KiB compressed) in all, many more small ones. A full shard evicts its least recently used conversation, whoever owns it, so a busy deployment keeps fewer than 10 per person; one account can push other accounts' older conversations out (by design: the alternative is refusing to save).
- A browser that loses a race between two tabs loses one turn, never the conversation.
