# 0009 — More write actions: nodes, rollouts, images, CronJobs

Status: accepted
Date: 2026-12-01

## Context

k9s has write actions that k9w lacked: cordon, uncordon and drain, rollout undo, set image, and triggering or suspending a CronJob. They must pass the gates of [0005](0005-write-actions.md) unchanged. A drain is different: it lasts minutes, touches many pods in many namespaces, and can stop half way.

## Decision

1. All of them need `readOnly=false`, the CSRF token, a step-up outside dev mode and Kubernetes RBAC by impersonation, and write one audit line per attempt, each with its own action name. There is no new flag. Reading the rollout history is a read and works on a read-only server.
2. **Drain is one streaming request.** The answer is JSON lines (`application/x-ndjson`) that report each pod while it happens. No job table and no polling endpoint: the request is the drain. Closing it, a server shutdown, the end of the session or the timeout (default 2 minutes, at most 10) stops new evictions; one already sent is waited for. The node stays cordoned. Only this route may outlive the server's write timeout.
3. **Nothing changes when a drain cannot be complete.** The pods are planned first (the filters of `kubectl drain`); if any pod needs an option that is off, the answer is `409 drain_blocked` before the cordon. `dryRun` returns the plan and changes nothing; the dialog shows it before it asks to drain. After the cordon the pods are planned once more.
4. Pods leave through the Eviction API only (`policy/v1`), with a UID precondition. A PodDisruptionBudget refusal (429) is retried until the timeout and reported. Grace period 0 is not accepted: a drain never force-deletes.
5. **Protected namespaces:** if the node runs any pod of a protected namespace, DaemonSet and static pods included, only `k9w:admin` may drain it (dry run too). Draining the other pods and leaving those would report a drained node that is not. The refusal names neither the namespace nor the pod. Cordon and uncordon touch no pod and are not restricted.
6. **Undo does what `kubectl rollout undo` does:** it copies the pod template of a revision (a ReplicaSet of a Deployment, a ControllerRevision of a StatefulSet or DaemonSet) into the workload. A Deployment patch also restores the revision's annotations (change cause) and tests the UID; a paused Deployment is refused.
7. Set image patches only the `image` of named containers, testing each container's name at its position, so a list that changed meanwhile is refused instead of changing another container. Jobs are not offered: their template is immutable.
8. A triggered Job copies `spec.jobTemplate`, with the `cronjob.kubernetes.io/instantiate: manual` annotation and an owner reference, as `kubectl create job --from` does.
9. The assistant cannot propose these actions: they refuse the proposal header.

## Consequences

- A proxy that buffers responses delays the progress (`X-Accel-Buffering: no` asks nginx not to), and one with a short total timeout cuts a long drain, which stops it.
- Drain needs `patch` on nodes, `list` on pods cluster-wide and `create` on `pods/eviction`. The chart gives only `cluster-admin` the node rights; the chart is unchanged.

Contract: `docs/api.md`, appendix D.3.
