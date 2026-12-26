# Decisions

Architecture decision records (ADRs) capture choices that other people, or agents, need to be able to find later. Each one is a short file named `NNNN-title.md`, numbered in order, with three parts: status (proposed, accepted or superseded), context, and decision. Keep them to about a page. Do not edit an accepted record to change the decision; write a new one that supersedes it.

## Index

| ADR | Title | Status |
|---|---|---|
| [0001](0001-contract-clarifications.md) | Contract clarifications for M0 | Accepted |
| [0002](0002-m1-m3-contract.md) | Contract extensions for M1–M3 | Accepted |
| [0003](0003-metrics.md) | Resource usage columns and header figures | Accepted |
| [0004](0004-base-path.md) | Serving k9w under a sub path | Accepted |
| [0005](0005-write-actions.md) | Write actions (M3) | Accepted |
| [0006](0006-k9w-authz-multicluster.md) | k9w authorization, admin accounts and multiple clusters | Proposed |
| [0007](0007-helm-releases.md) | Helm releases (native, no Helm SDK) | Accepted |
| [0008](0008-ai-assistant.md) | AI assistant (read-only, proposals confirmed by a person, raw HTTP providers) | Accepted |
| [0009](0009-more-write-actions.md) | More write actions: nodes, rollouts, images, CronJobs | Accepted |
| [0010](0010-port-forward.md) | Port forwarding as a sandboxed HTTP proxy (supersedes item 6 of 0005) | Accepted |
| [0011](0011-aggregated-logs.md) | Logs of all pods of a workload, and room for their streams | Accepted |
| [0012](0012-replicas-and-audit-sink.md) | Several replicas and a persistent audit log | Accepted |
| [0013](0013-webauthn.md) | Passkeys (WebAuthn) as a second factor | Accepted |
| [0014](0014-central-conversations.md) | Assistant conversations stored centrally, encrypted (supersedes part of 0008) | Accepted |
| [0015](0015-central-state.md) | One central state for all replicas (supersedes parts of 0010, 0012, 0013) | Accepted |
| [0016](0016-backup-restore.md) | Encrypted backup and restore of the whole state | Accepted |
| [0017](0017-object-storage-backups.md) | Scheduled backups to object storage, encrypted to age keys | Accepted |
| [0018](0018-assistant-policy-access-objects.md) | Assistant policy: objects that grant access or set admission (extends 0008) | Accepted |
| [0019](0019-backup-conversations-opt-in.md) | Stored AI conversations in a backup only when the admin includes them (supersedes part of 0016, 0017) | Accepted |
| [0020](0020-backup-leftovers.md) | CLI uploads are tagged and pruned; the STS exchange trusts its own roots (supersedes part of 0017) | Accepted |
| [0021](0021-telegram-secret-view.md) | Seeing a Secret asked for in Telegram | Accepted |
| [0022](0022-metrics-sources-and-cluster-ai.md) | Per-cluster metrics sources, service proxy, label filter and assistant policy | Accepted |
| [0023](0023-changes-from-telegram.md) | Changing a resource asked for in Telegram (extends 0021) | Accepted |
| [0024](0024-self-service-factors.md) | Self-service authenticator and recovery-code management (supersedes part of 0013) | Accepted |
| [0025](0025-account-security-notices.md) | Account security notices in private Telegram chat | Accepted |
| [0026](0026-mattermost-channel.md) | Mattermost-compatible chat channel for alerts and the assistant | Accepted |
| [0027](0027-debug-containers.md) | Debug containers: ephemeral, copy pod, node | Accepted |
| [0028](0028-apiserver-isolation-and-error-contract.md) | API server fault isolation and timeout/unavailability error contract | Accepted |
| [0029](0029-alertmanager.md) | k9w as an Alertmanager for Prometheus and VictoriaMetrics | Accepted |
| [0030](0030-traffic-map.md) | Traffic map from existing metrics | Accepted |
| [0031](0031-user-statistics-and-event-log.md) | Statistics per user and an event log with refused questions (extends 0008, 0014) | Accepted |
| [0032](0032-read-audit-and-write-start.md) | Reads in the audit log, a line before each write, Loki (extends 0031) | Accepted |
| [0033](0033-security-check.md) | Security check: endpoints, images, settings and rights; the probe is fixed and keeps no answer (extends 0018, 0022) | Accepted |
