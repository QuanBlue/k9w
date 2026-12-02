# 0018 — Assistant policy: objects that grant access or set admission

Status: accepted
Date: 2026-12-02
Extends: [0008](0008-ai-assistant.md) "Policy in the server" (its list of refused kinds and shapes was called a floor)

## Context

The server-side policy of the assistant (`internal/ai/policy.go`) refused by API group, by a list of group-less kinds and by workload fields. A security audit (run 3, finding F3) showed that a grant or a relaxation written in an ordinary core object got past it: an apply on the ConfigMap `kube-system/aws-auth` that maps an IAM role to `system:masters` (cluster-admin on an EKS cluster that still reads it), and an apply that changes the Namespace label `pod-security.kubernetes.io/enforce` from `restricted` to `privileged`. Both produced an executable card. The product rule is that the assistant never proposes a change that gives access or changes what the cluster accepts, for every person, and that this is enforced on the server.

## Decision

The policy also refuses, on every apply and delete and on a Helm rollback (against the current revision):

- **Any change to the `aws-auth` ConfigMap of `kube-system`:** apply, delete, and a rollback that adds, changes or removes it. A rollback that keeps it unchanged is allowed. A manifest that omits the namespace is read as `kube-system`.
- **Any added, changed or removed admission label of a Namespace** (or an OpenShift Project): the labels `pod-security.kubernetes.io/*` (enforce, audit, warn and their `-version`), and the well-known exemptions `admission.gatekeeper.sh/ignore`, `openpolicyagent.org/webhook`, `openshift.io/run-level` and `security.openshift.io/scc.podSecurityLabelSync`. Other labels of the namespace stay changeable. An apply is compared with the live namespace; one that cannot read it counts any such label as added.

The list is a floor, like the others: RBAC and the API server's admission remain the final word. It only tightens the policy.

## Consequences

- An administrator makes these changes by hand in the UI or with kubectl, as for every other refused object.
- A rollback to a revision whose Namespace carries other admission labels, or lacks a Namespace that has them, is refused. This is stricter than needed in some cases and was chosen over guessing.
- A new object that grants access or sets admission needs a new entry here and in `policyObjectChange`.
