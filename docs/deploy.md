# Deploying w9s in a cluster

w9s runs as one pod with a ServiceAccount that may only impersonate users and the
allowlisted groups, and read and update its own two Secrets. Every request a user makes
goes to the API server as `w9s:<username>` with the user's groups, so Kubernetes RBAC
decides what each user can do. See [security.md](security.md) for the threat model.

The Helm chart in `deploy/helm/w9s` is the source of truth. The Kustomize base in
`deploy/kustomize/base/install.yaml` is generated from it by `make kustomize`; CI fails
when the two disagree.

## Requirements

- Kubernetes 1.29 or later.
- TLS in front of w9s: an Ingress controller or a Gateway API implementation that ends
  TLS and forwards the request **path unchanged** (no prefix stripping, no rewrite).
- An external URL that browsers use, for example `https://w9s.example.com`. It is
  required: the `Origin` check, the cookie and the routes are derived from it.
- Optional: metrics-server, for the CPU and memory columns.

## Install with Helm

```sh
helm install w9s deploy/helm/w9s -n w9s --create-namespace \
  --set externalURL=https://w9s.example.com
```

With an Ingress (TLS is required; rendering fails without `ingress.tls.secretName`):

```sh
helm install w9s deploy/helm/w9s -n w9s --create-namespace \
  --set externalURL=https://w9s.example.com \
  --set ingress.enabled=true --set ingress.className=<class> \
  --set ingress.tls.secretName=w9s-tls
```

With Gateway API instead, see [Gateway API](#gateway-api).

Install one release per namespace: the Secret names `w9s-users` and `w9s-keys` are fixed
in the binary. Cluster-scoped objects carry the namespace and release name
(`<namespace>-<release>-impersonate`), so several releases in different namespaces do
not collide.

## Install with Kustomize

```sh
kubectl apply -k deploy/kustomize/overlays/gateway-api    # after editing the CHANGE lines
```

| Directory | What it is |
|---|---|
| `base` | Generated. Namespace `w9s`, everything the chart renders with `deploy/kustomize/values.yaml` (external URL `https://w9s.example.com`, no route). Do not edit; run `make kustomize` |
| `overlays/read-only` | Viewers only: allowlist `w9s:viewer`, impersonation of that one group, no editor or admin binding, every feature off |
| `overlays/gateway-api` | HTTPRoute for a Gateway (maintained option, e.g. Envoy Gateway); NetworkPolicy ingress from `envoy-gateway-system`. `gateway.example.yaml` shows a Gateway with an HTTPS listener |
| `overlays/ingress-nginx` | Ingress for the community ingress-nginx controller, which is **retired** (see below); NetworkPolicy ingress from namespace `ingress-nginx` |
| `overlays/example-prod` | On top of `gateway-api`: image pinned by digest (a **placeholder** digest until an image is published), trusted proxies, API server egress, resources |

Each overlay sets the external URL in two places, the `W9S_EXTERNAL_URL` variable and the
route host, marked `# CHANGE`. Keep them equal. For a different namespace or a sub path,
render your own manifests with Helm (`helm template ... > install.yaml`) instead of
patching the base.

`kubectl delete -k` deletes the two Secrets too, unlike `helm uninstall`. Back them up
first.

## Create the first user

There is no default account and no password in values or manifests. Create users with
the CLI inside the pod; the password is read from stdin (asked twice on a terminal):

```sh
kubectl -n w9s exec -it deploy/w9s -- w9s user add alice --group w9s:admin
# non-interactive: one line on stdin
printf '%s\n' "$PASSWORD" | kubectl -n w9s exec -i deploy/w9s -- w9s user add bob --group w9s:viewer
kubectl -n w9s exec deploy/w9s -- w9s user list
```

The groups must be in `auth.groups` (the CLI reads the same `W9S_GROUPS` as the server).
The first login asks for TOTP enrollment (`auth.require2FA=true`). Each CLI action
writes an audit line to the container log, visible with `kubectl -n w9s logs deploy/w9s`.

Other commands: `passwd`, `disable`, `enable`, `reset-2fa`, `delete`
(`w9s user -h`).

Running `w9s user add` or `passwd` hashes the password with argon2id (64 MiB) in a
second process in the pod. See [Memory](#memory).

## Values

| Value | Default | Meaning |
|---|---|---|
| `externalURL` | `""` (required) | URL browsers use. `https://`; `http://` only for a loopback host. May carry a base path |
| `image.repository` / `tag` / `digest` / `pullPolicy` | `ghcr.io/quanblue/w9s` / appVersion / `""` / `IfNotPresent` | A digest wins over the tag |
| `imagePullSecrets` | `[]` | |
| `auth.require2FA` | `true` | Force TOTP enrollment before anything else works |
| `auth.sessionIdleTimeout` | `30m` | Go duration |
| `auth.sessionAbsoluteTimeout` | `12h` | At most 30 days |
| `auth.groups` | `[w9s:viewer, w9s:editor, w9s:admin]` | Impersonation allowlist: `W9S_GROUPS` and the `resourceNames` of the impersonate ClusterRole. `system:*` is refused |
| `features.readOnly` | `true` | `false` enables edit, delete, scale, restart (needs a build with write actions) |
| `features.exec` | `false` | Shell into containers |
| `features.secretReveal` | `false` | Reveal Secret values (needs a build with reveal) |
| `features.portForward` | `false` | Not available |
| `execIdleTimeout` | `15m` | Close a shell without input |
| `ai.enabled` | `false` | The AI assistant (`W9S_FEATURE_AI`, `W9S_AI_CONFIG`). Sends cluster data to a model provider. See [AI assistant](#ai-assistant) |
| `ai.config` | `{}` | The assistant configuration as YAML (providers, models, `allowedGroups`, `limits`), stored in a ConfigMap and mounted at `/etc/w9s/ai/config.yaml`. No API keys. Needs at least one provider when `ai.enabled` |
| `ai.existingSecret` | `""` | A Secret in the release namespace; each key is mounted read-only as a file under `/etc/w9s/ai/keys/` |
| `ai.env` | `[]` | Extra container environment variables: a key for `apiKeyEnv`, or `HTTPS_PROXY` |
| `trustedProxies` | `[]` | CIDRs or IPs whose `X-Forwarded-For` is trusted. Set to the ingress or gateway pods, or rate limits key on the proxy address. `0.0.0.0/0` is refused |
| `logLevel` | `info` | `debug`, `info`, `warn`, `error` |
| `rbac.createDefaultBindings` | `true` | Create the ClusterRoleBindings below |
| `rbac.defaultBindings` | `w9s:viewer: view`, `w9s:editor: edit`, `w9s:admin: cluster-admin` | group to ClusterRole; only groups in `auth.groups` are bound |
| `serviceAccount.annotations` | `{}` | |
| `createNamespace` | `false` | Render a Namespace (used for the Kustomize base) |
| `service.type` / `port` / `annotations` | `ClusterIP` / `80` / `{}` | |
| `ingress.enabled` / `className` / `annotations` | `false` / `""` / `{}` | Host and path from `externalURL`, `pathType: Prefix` |
| `ingress.tls.secretName` | `""` | Required when the Ingress is enabled |
| `httpRoute.enabled` / `annotations` / `parentRefs` | `false` / `{}` / `[]` | Gateway API route; `parentRefs` required when enabled |
| `networkPolicy.enabled` | `true` | |
| `networkPolicy.ingressFrom` | `[]` | NetworkPolicy peers allowed to reach port 8080; empty allows any source |
| `networkPolicy.apiServer.cidrs` / `ports` | `[]` / `[443, 6443]` | Egress to the API server; empty `cidrs` limits by port only |
| `networkPolicy.dns.enabled` / `to` | `true` / kube-dns in kube-system | DNS egress |
| `networkPolicy.ai.enabled` / `to` / `ports` | `false` / `[]` / `[443]` | Egress to the model provider, used only with `ai.enabled`. Empty `to`: any address on `ports` |
| `networkPolicy.extraEgress` | `[]` | More egress rules |
| `resources` | requests `cpu: 20m, memory: 32Mi`, limit `memory: 192Mi` | See [Memory](#memory) |
| `podSecurityContext` | non-root UID/GID 65532, seccomp `RuntimeDefault` | `runAsNonRoot: false` is refused |
| `securityContext` | no privilege escalation, read-only root, drop `ALL` | Weakening any of these is refused by the schema |
| `podAnnotations`, `podLabels`, `priorityClassName`, `nodeSelector`, `tolerations`, `affinity` | empty | |

There is no `replicas` value; see [One replica](#one-replica). `values.schema.json`
rejects unknown keys, an empty or non-https `externalURL`, unknown feature flags,
`system:*` or comma-separated groups, malformed durations and CIDRs, and weakened
container settings.

Not set on purpose: `GOMEMLIMIT`. w9s sets its Go memory limit to 90% of the cgroup
memory limit by itself.

## Enabling features

```sh
helm upgrade w9s deploy/helm/w9s -n w9s --reuse-values --set features.exec=true
```

Each feature is also checked by the backend (`403 feature_disabled` when off), and
shell, delete, edit and reveal require a TOTP step-up within 15 minutes. Kubernetes RBAC
still decides: a `w9s:viewer` gets `403` from the API server for a delete even with
`readOnly=false`. A build that does not have a feature yet refuses to start when it is
enabled (`features not available in this build`).

Enable write actions, shell or Secret reveal only on a dedicated host, not under a
shared sub path (next section).

## AI assistant

The assistant reads the cluster with the user's identity, cannot write, and turns a fix into a proposal that a person confirms (ADR [0008](decisions/0008-ai-assistant.md), [security.md](security.md#ai-assistant)). **When it is on, cluster data a user can read is sent to the model provider.** It is off by default, and the chart renders nothing for it unless `ai.enabled=true`.

1. Put each API key in a Secret in the release namespace. Each key of the Secret becomes a file:

   ```sh
   kubectl -n w9s create secret generic w9s-ai-keys --from-file=anthropic=./anthropic.key
   ```

2. Describe the providers in `ai.config` and point `apiKeyFile` at the mounted file. A values file:

   ```yaml
   ai:
     enabled: true
     existingSecret: w9s-ai-keys
     config:
       providers:
         - id: claude
           type: anthropic
           apiKeyFile: /etc/w9s/ai/keys/anthropic
           models:
             - {id: claude-opus-5-5, label: Claude Opus 5.5}
             - {id: claude-haiku-5-5, label: Claude Haiku 5.5}
       allowedGroups: [w9s:editor, w9s:admin]
   networkPolicy:
     ai:
       enabled: true
   ```

   ```sh
   helm upgrade --install w9s deploy/helm/w9s -n w9s --reuse-values -f ai-values.yaml
   ```

3. Check the keys and the connection from inside the pod:

   ```sh
   kubectl -n w9s exec deploy/w9s -- w9s ai check
   ```

   It sends one tiny request to every model and prints `ok` or `FAIL` with a reason for each. It reads `W9S_AI_CONFIG`, which the chart sets.

What the chart does when `ai.enabled=true`:

- Creates the ConfigMap `<fullname>-ai` (`w9s-ai` for a release called `w9s`) with `ai.config`, mounted read-only at `/etc/w9s/ai/config.yaml`.
- Mounts `ai.existingSecret` read-only at `/etc/w9s/ai/keys/`, if set.
- Sets `W9S_FEATURE_AI=true` and `W9S_AI_CONFIG=/etc/w9s/ai/config.yaml`, then your `ai.env`.
- Adds a checksum of the ConfigMap to the pod annotations (`checksum/ai-config`), so a changed `ai.config` restarts the pod. A changed Secret value does not: run `kubectl -n w9s rollout restart deploy/w9s`.
- Refuses to render without `ai.config.providers`. The configuration file itself is checked by w9s at start; a bad file, a missing key file or an empty environment variable stops the pod with a message that names the provider and the field, never the key.

Notes:

- **Do not put API keys in `ai.config`.** It is a ConfigMap, readable by anyone who can read ConfigMaps in the namespace. The file format has no key field, and unknown fields are rejected. Use `apiKeyFile` (with `ai.existingSecret`) or `apiKeyEnv` (with `ai.env` and a `secretKeyRef`).
- **Egress.** The NetworkPolicy lets the pod reach the API server and DNS only. Set `networkPolicy.ai.enabled=true` to allow TCP on `networkPolicy.ai.ports` (default 443). With `networkPolicy.ai.to` empty that means any address, because a public provider has no stable address; narrow it with `networkPolicy.ai.to` (for example an `ipBlock` for a provider range, or a `namespaceSelector` and `podSelector` for a model inside the cluster, with the matching `ports`, such as 11434 for Ollama). Without this switch the assistant cannot reach its provider. If you reach the provider through a proxy, set `HTTPS_PROXY` and `NO_PROXY` in `ai.env`, and allow egress to the proxy instead.
- **Who may use it.** `allowedGroups` in the file (default `w9s:editor` and `w9s:admin`, every entry starting with `w9s:`). Groups should also be in `auth.groups`, or nobody has them.
- **Writes.** With `features.readOnly=true` (the default), a proposal is shown as an explanation and cannot be confirmed. With `readOnly=false` a person can confirm it, after a TOTP step-up.
- **Cost.** `limits.requestsPerMinute` and `limits.tokensPerDay` default to 0 (no limit). Set a spending cap at the provider too.
- **Memory.** The assistant adds nothing to idle memory. A conversation holds up to 512 KiB, and at most 100 exist; the `192Mi` limit needs no change.

## Sub paths

The path of `externalURL` is the base path. The chart derives the route from it; there
is no separate setting.

| `externalURL` | Route host | Route path | Cookie |
|---|---|---|---|
| `https://w9s.a.com` | `w9s.a.com` | `/` | `__Host-w9s; Path=/` |
| `https://admin.a.com/w9s` | `admin.a.com` | `/w9s` (Prefix) | `__Secure-w9s; Path=/w9s` |
| `https://admin.a.com/a/w9s` | `admin.a.com` | `/a/w9s` (Prefix) | `__Secure-w9s; Path=/a/w9s` |

```sh
helm install w9s deploy/helm/w9s -n w9s --create-namespace \
  --set externalURL=https://admin.a.com/a/w9s \
  --set ingress.enabled=true --set ingress.tls.secretName=admin-tls
```

The proxy must forward the full path, `/a/w9s/api/me` stays `/a/w9s/api/me`. Do not
add `rewrite-target`, `strip-prefix` or an HTTPRoute `URLRewrite` filter; w9s answers
404 outside its base path. `/healthz` and `/readyz` are also answered at the root for
the kubelet probes.

Two instances can share one host under different paths (for example `/a/w9s` and
`/m/w9s`, in two namespaces). Their cookies have different paths and are sealed with
different keys, so a session of one is not accepted by the other.

**Shared host warning.** A sub path shares the browser origin (`https://admin.a.com`)
with every other application on that host. The browser's security boundary is the
origin, not the path. If any other application on `admin.a.com` is compromised, for
example through an XSS bug, its script can call the w9s API with the signed-in user's
session and read the answers. `HttpOnly`, the cookie path and the CSRF token do not stop
script from the same origin. Use a dedicated host such as `w9s.a.com` when write
actions, the shell or Secret reveal are enabled, or when the other applications on the
host are not equally trusted. (ADR [0004](decisions/0004-base-path.md).)

## TLS

w9s serves plain HTTP on port 8080 and expects TLS to end at the ingress or gateway.
The session cookie is always `Secure`, so a plain `http://` URL works only for a
loopback host (port-forward for testing).

- **Ingress**: TLS is required. Set `ingress.tls.secretName` to a `kubernetes.io/tls`
  Secret in the release namespace. With cert-manager, add its annotation
  (`ingress.annotations."cert-manager.io/cluster-issuer"`) and it creates that Secret.
- **Gateway API**: the Gateway's HTTPS listener holds the certificate; the HTTPRoute
  carries no TLS settings.

Set `trustedProxies` to the addresses the proxy connects from (often the pod CIDR of
the controller), so per-address rate limits use the real client address.

## Gateway API

The HTTPRoute is the modern alternative to the Ingress. Example with Envoy Gateway:

```sh
helm install eg oci://docker.io/envoyproxy/gateway-helm --version v1.10.0 \
  -n envoy-gateway-system --create-namespace
kubectl apply -f deploy/kustomize/overlays/gateway-api/gateway.example.yaml   # edit host, create w9s-tls first
helm install w9s deploy/helm/w9s -n w9s --create-namespace \
  --set externalURL=https://w9s.example.com \
  --set httpRoute.enabled=true \
  --set 'httpRoute.parentRefs[0].name=public' \
  --set 'httpRoute.parentRefs[0].namespace=gateway-system' \
  --set 'httpRoute.parentRefs[0].sectionName=https' \
  --set 'networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=envoy-gateway-system'
```

The route matches `PathPrefix` on the base path and forwards it unchanged. w9s pings
every WebSocket every 30 seconds, so the default idle timeouts of common proxies do not
cut the connection.

## ingress-nginx status

The community **ingress-nginx controller is retired**. Kubernetes SIG Network and the
Security Response Committee announced in November 2025 that best-effort maintenance
would end in March 2026, with no releases, bug fixes or security updates afterwards; the
Steering and Security Response Committees repeated this in January 2026. The last
releases are from 19 March 2026 (chart 4.15.1) and the
[repository](https://github.com/kubernetes/ingress-nginx) is archived. Existing
installations keep working but get no security fixes.

Sources: [Ingress NGINX Retirement: What You Need to Know](https://kubernetes.io/blog/2025/11/11/ingress-nginx-retirement/),
[Statement from the Kubernetes Steering and Security Response Committees](https://kubernetes.io/blog/2026/01/29/ingress-nginx-statement/).

`overlays/ingress-nginx` is kept for clusters that still run it. It needs no annotation:
no rewrite, and the default 60 s proxy timeouts are longer than the WebSocket ping
interval. For new installs use Gateway API with a maintained implementation
(`overlays/gateway-api`), or the chart's Ingress with another maintained controller.

## NetworkPolicy

The chart renders one NetworkPolicy for the w9s pod:

- **Ingress**: TCP 8080 only, from `networkPolicy.ingressFrom`. Set it to the namespace
  (and pods) of your ingress controller or gateway data plane. Left empty, any pod can
  reach port 8080 (still behind the login).
- **Egress**: DNS to kube-dns, and the API server. A NetworkPolicy cannot select the API
  server by name. Most CNIs evaluate egress after the `kubernetes` Service is translated
  to the endpoint addresses, so the rule must name the endpoint IPs and their port
  (usually 6443, not 443):

  ```sh
  kubectl get endpointslices -n default -l kubernetes.io/service-name=kubernetes \
    -o jsonpath='{range .items[*].endpoints[*]}{.addresses[0]}{"\n"}{end}'
  helm upgrade w9s deploy/helm/w9s -n w9s --reuse-values \
    --set 'networkPolicy.apiServer.cidrs={172.18.0.2/32}'
  ```

  With `cidrs` empty, egress is allowed to any address on ports 443 and 6443 only. On a
  managed control plane whose address changes, use a CIDR that covers it, or a
  CNI-specific policy (Cilium `toEntities: [kube-apiserver]`).
- w9s needs nothing else: logs, exec and metrics go through the API server. The one
  exception is the AI assistant, which calls the model provider: see
  [AI assistant](#ai-assistant) for `networkPolicy.ai`.
- NetworkPolicy has effect only if the CNI enforces it. kind's default CNI (kindnet,
  kind v0.30) does: in `hack/kind-install-e2e.sh` a pod in `default` cannot reach w9s,
  a pod in `envoy-gateway-system` can, and the app works with egress locked to the API
  server endpoint (port 6443) and DNS.

## Upgrade and uninstall

```sh
helm upgrade w9s deploy/helm/w9s -n w9s --reuse-values
helm uninstall w9s -n w9s
```

The Deployment uses `strategy: Recreate`: the old pod stops before the new one starts,
so a short outage on every upgrade is expected. Sessions survive it (the cookie is
sealed with the key in `w9s-keys`); rate limits and lockouts start over.

The two Secrets have `helm.sh/resource-policy: keep`. `helm uninstall` leaves them, and
a new install in the same namespace (Helm or Kustomize) uses the same accounts and keys.
To remove everything:

```sh
kubectl -n w9s delete secret w9s-users w9s-keys
```

## Backup

All state is in the two Secrets. Back up both together; a users Secret without its keys
Secret has TOTP secrets nobody can decrypt.

```sh
kubectl -n w9s get secret w9s-users w9s-keys -o yaml > w9s-backup.yaml   # contains key material
```

Store the file encrypted (for example with `age` or `sops`) and with the same care as
cluster credentials. To restore into a fresh install, apply it before the pod starts or
restart the pod afterwards. Drop `resourceVersion`, `uid` and `creationTimestamp` first.

## etcd encryption at rest

`w9s-keys` holds the TOTP encryption key, the session sealing key and the CSRF key in
plain form; `w9s-users` holds password hashes and encrypted TOTP secrets. Someone with
both can forge sessions. Enable
[encryption at rest](https://kubernetes.io/docs/tasks/administer-cluster/encrypt-data/)
for Secrets, preferably with a KMS provider, and keep `get` on Secrets in the w9s
namespace limited to the w9s ServiceAccount and cluster administrators.

## One replica

Rate limits, lockouts, logged-out and replaced sessions and activity state live in the
memory of the process. Two replicas would each see part of it: a lockout on one pod
would not apply on the other, and a logout seen by one would not be seen by the other.
The chart therefore has no `replicas` value and uses `Recreate`, so two pods never run
at once. Availability comes from a quick restart (the binary starts in well under a
second).

## Memory

An argon2id hash uses 64 MiB. The server runs one at a time; idle it uses about 6 MiB
(`kubectl top`), and the container's memory peaks around 75 to 80 MB after a login.
`w9s user add` or `passwd` in `kubectl exec` is a second process in the same container
with its own 64 MiB hash.

Measured on kind (Kubernetes 1.34, cgroup v2), one `w9s user add` overlapping logins:

| Limit | Container peak | Result |
|---|---|---|
| 128Mi (spec 11.3) | 111 MB, then killed | `OOMKilled`, container restarted |
| 192Mi (chart default) | 146 MB | no restart |

On cgroup v2 the kubelet kills the whole container on an OOM, not just the CLI process,
so the server restarts and its in-memory lockouts and rate limits start over. That
reset is a security cost, so the chart sets the limit to **192Mi** and keeps the request
at 32Mi: the request drives scheduling, the limit only caps the burst. Two `w9s user`
commands at the same time as a login still exceed 192Mi; run CLI commands one at a time.

To run with 128Mi anyway, do not run `w9s user` while users log in, or run it from a
separate one-off pod with the same image, ServiceAccount and `W9S_GROUPS`, so its hash
is not charged to the server's container.

## Testing the deployment

- `hack/helm-lint.sh`: `helm lint`, renders with several value sets, input the schema
  and templates must refuse, `kubectl kustomize` of each overlay, and `kubeconform` on
  all of it, with the assistant on and off (the default render must not change when it is
  off). Runs in CI with `make kustomize` and a `git diff` check.
- `hack/kind-install-e2e.sh`: kind cluster `w9s-helm`, metrics-server, Envoy Gateway, a
  test CA and certificate generated at run time, `helm install`, `w9s user add` through
  `kubectl exec`, and a scripted client (`hack/kindclient`) that logs in through the
  gateway over HTTPS, enrolls TOTP, lists pods over the WebSocket as `w9s:viewer` and
  tries a delete. Also: upgrade, uninstall with the Secrets kept, the Kustomize overlay
  reusing them, two releases under `/a/w9s` and `/m/w9s` on one host, the runtime
  security settings, NetworkPolicy enforcement and memory.
