# 0011 — Logs of all pods of a workload, and room for their streams

Status: accepted
Date: 2026-12-01

## Context

`l` on a Deployment, StatefulSet, DaemonSet, ReplicaSet, Job or Service shows the logs of all its pods in one view. A connection to `/ws` could hold 12 table subscriptions and log streams in total, which leaves room for about ten containers beside the header and the view's own pod watch.

Two ways to do it:

- **A.** A new server operation that takes a workload, finds its pods and merges their logs.
- **B.** The browser watches the pods with the object's selector and opens one ordinary `logs` operation per container.

## Decision

**B.** No new operation and no protocol change. Every stream is the same `logs` operation as for one pod, so the checks do not change: the session re-check, protected namespaces, the rate limit per identity, and Kubernetes RBAC by impersonation, each per pod. The browser follows at most 20 containers and says so when there are more.

To make room, **log streams may go 20 past the subscription limit** (`ws.DefaultLogHeadroom`): by default a connection holds at most 12 table subscriptions, as before, and at most 32 subscriptions and log streams together. Table subscriptions do not get the extra slots, because a watch costs the API server and the server far more than a log stream.

Log and shell output of one connection is now queued by **one stream at a time**. The send queue has a soft mark (1 MiB) where streams wait and a hard cap (4 MiB) where the client is dropped. Many streams passing the mark in the same moment could each add a batch (64 KiB of text, more once escaped as JSON) and reach the cap although the client is only slow. Now the queue exceeds the mark by one frame at most.

## Consequences

- A user can hold more follow requests open against the API server: at most 32 per connection instead of 12, and with 16 connections per user 512 instead of 192. They are still opened at 10 per second after a burst of 50. The same user could do this with `kubectl logs -f`.
- Each log stream holds under 200 KiB of buffers in the server, so the worst case of one connection grows by about 4 MiB.
- Opening 20 containers uses 20 tokens of the rate limit at once. A stream refused with `rate_limited` is retried after a short wait.
- Lines are shown in the order they arrive, not merged by timestamp: after the first batches of the chosen range, that is close to time order.
- The step-up and write gates are not involved: logs are a read.
