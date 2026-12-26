# 0033. Security check: read, probe from inside, never keep an answer

Status: accepted (2026-12-26). Plan: [docs/plans/security-check.md](../plans/security-check.md).

## Context

Administrators want to know which endpoints, images and settings of a cluster an attacker could use. A list of these is
also a map for an attacker, and a tool that sends requests to workloads can do harm itself.

## Decision

1. **Off by default**, switched per cluster by a super-admin or by Helm. Super-admins and the cluster admins of the cluster
   read it, each read is audited, and the findings are stored sealed.
2. **The probe is fixed.** `GET`, paths compiled into k9w, addresses only from the Service endpoints of the cluster, no
   credentials, no redirects. Dump, log and shutdown endpoints are never requested.
3. **Answers are not kept.** k9w stores the path, the status and which fingerprint matched.
4. **Not checked is not safe.** Every part that could not be read, understood or probed is listed in the coverage.
5. **"Public" is derived, not tested.** k9w does not send requests to the public host names.
6. **No scanner in the k9w image.** Trivy Operator reports, or a separate CronJob pinned by digest, without rights on
   the cluster.
7. **The assistant explains, it does not hunt.** Its policy (0018) stays; it may explain one finding, loaded by the server.

## Consequences

- k9w's own account gets read rights on workloads, routes, ConfigMaps, RBAC and Trivy reports while the feature is on. It
  still lists no Secrets.
- The NetworkPolicy of the chart must allow k9w to reach the workloads it probes.
- A rule at a proxy outside the cluster is invisible: a finding can be `public` although that proxy blocks the path.
