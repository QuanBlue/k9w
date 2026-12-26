# Plan: security check (`:security`)

Status: accepted (2026-12-26). Decision record: [0033](../decisions/0033-security-check.md).
Go contract: `internal/secscan/model.go`.

## Goal

Show an administrator what an attacker could use, before the attacker does, ordered by what to fix first:
exposed endpoints, risky images, unsafe configuration and too wide rights, each with evidence and a fix.

**Acceptance case.** An auth service with the context path `/uaa` runs behind Spring Cloud Gateway, which is reached
through a NodePort. Its Spring Boot Actuator answers without a login. The first scan must report one critical finding
that names the public path (`/uaa/actuator/env`), the route that leads to it, how to close it, and the names of the
Secrets to rotate. After the fix, the next scan must show it as resolved.

## Decided

| Topic | Decision |
|---|---|
| Image CVEs | Trivy Operator reports when the cluster has them; else an optional scanner CronJob of the chart, pinned by digest, off by default |
| Endpoint probe | From inside the cluster only. Never through public host names |
| Edge | Ingress NGINX, NodePort/LoadBalancer (also behind a proxy k9w cannot see), Spring Cloud Gateway with routes in a ConfigMap or env. HTTPRoute as well, k9w can read it already |
| Who | `k9w:super-admin` and the cluster admins of that cluster read. Only a super-admin switches it on, scans, or accepts a risk (2FA step-up). Reads are audited |
| Assistant | Explains one finding that exists. Hunting, exploits and escalation stay refused |
| Schedule | Nightly and on demand. A chat message only for a new critical finding |
| Default | Off, switched per cluster (Admin > Clusters) or by Helm (`security.enabled`) |

## What is checked

### 1. Endpoints

1. **Inventory:** Services, EndpointSlices, Ingresses, HTTPRoutes, workloads and the ConfigMaps a gateway workload uses.
2. **Routes:** Spring Cloud Gateway routes from `application*.yml|yaml|properties` in those ConfigMaps and from env
   (`SPRING_CLOUD_GATEWAY_ROUTES_0_URI`, `SPRING_APPLICATION_JSON`), old prefix `spring.cloud.gateway.routes` and new
   `spring.cloud.gateway.server.webflux.routes`; `Path` predicates; `StripPrefix`, `RewritePath`, `PrefixPath`, `SetPath`;
   `lb://name` and `http://svc[.ns[.svc...]]`. What is not understood is reported in the coverage, not guessed.
3. **Exposure:** `public` (a chain Ingress/HTTPRoute/NodePort/LoadBalancer, through a gateway if any, leads to the path),
   `possible` (reachable service behind a gateway whose route is not understood, or an Ingress snippet that mentions the
   path and may block it), `cluster` (only from inside). It is always worded as derived from configuration: k9w does not
   test from outside.
4. **Prefix:** from the route, probes, `SERVER_SERVLET_CONTEXT_PATH`, `SPRING_WEBFLUX_BASE_PATH`,
   `MANAGEMENT_ENDPOINTS_WEB_BASE_PATH`, `MANAGEMENT_SERVER_PORT`.
5. **Probe:** a fixed list compiled into k9w: actuator index, `env`, `configprops`, `mappings`, `gateway/routes`;
   OpenAPI/Swagger; `/.git/HEAD`, `/.env`; Go pprof index; Prometheus `/metrics`; Jolokia; common consoles.

Rules of the probe (a test covers each one):

- `GET` only, no body, no credentials, no redirect followed, 3 s timeout, at most 4 at a time and 5 per second for one workload.
- **Never requested:** `heapdump` (stops the application and holds every password in memory), `threaddump`, `logfile`,
  `shutdown`, `restart`, `refresh`. They are reported from the links in the actuator index only.
- At most 8 KiB of an answer is read, matched against fixed fingerprints in memory and dropped. Stored: path, status,
  fingerprint name. Never the body, never a header value.
- A control request to a random path comes first. An application that answers 200 to everything gives no finding
  without a fingerprint.
- Targets are only addresses that the API server just listed as endpoints of a Service. Link-local, metadata, loopback,
  the API server and `hostNetwork` pods are never dialed (`internal/netguard`).
- Remote clusters: through the API server's `services/proxy`, only when the cluster's credential has that right; else the
  coverage says "not probed".

### 2. Images

- Source A: `VulnerabilityReport` (`aquasecurity.github.io/v1alpha1`), read by page. Source B: the scanner CronJob.
- The scanner runs `k9w security-scan` with the Trivy binary copied from its image by an init container. It reads the list
  of images that k9w wrote, scans, and writes a compact result. It has no Kubernetes right except `get`/`update` on
  one Secret by name. Registry credentials are the pull secrets named in the values, mounted, never looked up.
- It also downloads CISA KEV and FIRST EPSS, so the k9w pod needs no new egress.
- Without a source, images are "not scanned", never "no vulnerabilities".
- Trivy was compromised in March 2026 (GHSA-69fq-xp46-6x23: 0.69.4, and the Docker Hub images 0.69.5 and 0.69.6). Pin by
  digest, take the image from `ghcr.io`, refuse those versions in the chart.
- Without a scanner: mutable tag, no digest, image built long ago (when a source says so).

### 3. Configuration and rights

Privileged, `hostPID/IPC/Network`, dangerous capabilities, `hostPath`, root, privilege escalation allowed; ServiceAccount
token mounted while the account has strong rights; subjects bound to `cluster-admin` or to wildcard rights; anonymous or
`system:authenticated` bound to anything beyond discovery; a public workload in a namespace without a NetworkPolicy; a credential
written in env or a ConfigMap instead of a Secret (the key and the place, never the value). k9w lists no Secrets.

### Priority

| Case | Severity |
|---|---|
| Sensitive endpoint confirmed open, `public` | critical |
| Same, `possible` / `cluster` | high / high for env, heapdump, gateway routes; medium for others |
| CVE in KEV or EPSS >= 0.5, workload `public` | critical |
| CVE in KEV, not public | high |
| Other CVE | the source's severity; one step lower when not public. One finding per image, not per CVE |
| Configuration | per rule; one step higher when the workload is `public`, never above high |

A finding that is not confirmed by a probe is never critical.

## Suggestions

Every rule has a text written by us: what an attacker does with it, the fix (with a YAML or properties sample), how to
check it is closed, and after an exposed endpoint **what to rotate**: the names of the Secrets the workload mounts or reads.
A button opens the normal editor of the object; k9w changes nothing by itself. A risk can be accepted with a reason and an
end date (at most 180 days); it then leaves the counts and stays in its own list.

## Work packages

| WP | Owner | Files |
|---|---|---|
| 1 Engine | GPT | `internal/secscan`: `inventory`, `routes`, `exposure`, `probe`, `checks`, `score`, `advice` |
| 2 Images and chart | GPT | `internal/secscan/images*`, `internal/secscan/scanner`, `cmd/k9w` subcommand, `deploy/helm` |
| 3 Wiring | GPT | store, scheduler, API, switch, audit, alert rule, assistant, backup |
| 4 Web | Gemini | `:security` page, switch in Admin > Clusters, guide, wiki, `docs/features.md`, site |
| 5 Check | Claude | review of every diff, security review of the probe and the rights filter, e2e `local-security`, gate |

WP1 to WP4 start together from the contract. Claude merges in the order 1, 2, 3, 4.

## API

`GET /api/security`, `POST /api/security/scan`, `PUT|DELETE /api/security/accepted/{id}`, all per cluster like the other
routes. JSON is the types of the contract. `404 feature_disabled` when it is off. The assistant gets a finding by its id; the
server loads it, the browser never sends its text.

## Storage

Secret `k9w-security` (findings, first seen, accepted risks; sealed like the history) and `k9w-security-images` (list of images
in, compact results and feeds out; not sealed, because the scanner has no key and it holds public CVE data and image
names). Both created by the chart. Local mode: files in the data directory; dev mode: memory.

## Not in this version

A test from outside the cluster, detection of past calls in ingress logs, automatic fixes, changes of the scan on every
deployment, `kube-bench` checks of the nodes. The logs are the next step to consider: they answer "was it already used?".

## Gate

`make lint test`, `make size`, Helm checks, the e2e modes, and a new mode `local-security` that builds the acceptance
case on kind, finds it, closes it and sees it resolved.
