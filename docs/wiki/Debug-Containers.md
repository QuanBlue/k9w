# Debug Containers

> Run `kubectl debug` workflows directly in k9w: attach ephemeral containers to distroless pods without a shell, debug CrashLoop pods with a copy pod, or inspect a node as an administrator.

**On this page:** [Why debug containers](#why-debug-containers) · [Three modes](#three-modes) · [Security profiles](#security-profiles) · [Settings and configuration](#settings-and-configuration) · [Permissions and RBAC](#permissions-and-rbac) · [Security and threat notes](#security-and-threat-notes) · [FAQ](#faq)

Pods built from distroless, scratch, or minimal images have no `/bin/sh`, so a regular shell (`s`) cannot attach to them. k9w brings all three modes of `kubectl debug` into its keyboard-first Kubernetes web UI behind explicit opt-in flags, an admin-managed image allowlist, two-factor step-up, and full Kubernetes RBAC impersonation.

> [!NOTE]
> Debug containers are **off by default** and require the shell feature (`--feature-exec` / `features.exec: true`) to be enabled as well. See [kubectl debug in the browser](https://k9w.dev/kubectl-debug-in-browser/) for an overview and [ADR 0027](https://github.com/QuanBlue/k9w/blob/master/docs/decisions/0027-debug-containers.md) for the design contract.

## Why debug containers

- **Debug a distroless pod without rebuilding:** attach a `busybox`, `netshoot`, or `alpine` ephemeral container directly to a running pod's network and process namespaces (`Shift-d`).
- **Triage CrashLoopBackOff pods safely:** clone a failing pod into a copy pod with labels and probes stripped, replace the crashing container's command with `sleep infinity`, and let k9w delete the copy automatically when you exit.
- **Inspect nodes without SSH:** cluster-wide admins and k9w cluster admins can run `kubectl debug node` from the browser with `/` mounted at `/host`, automatic cleanup on exit, and a TTL safety net.

<p align="center">
<img src="images/debug-dialog.png" alt="k9w debug containers dialog configuring an ephemeral busybox container for a pod without a shell" width="800"><br>
<em>Press <kbd>Shift-d</kbd> on a pod, container, or node to open the debug dialog.</em>
</p>

## Three modes

| Mode | `kubectl` equivalent | Who can run it | Cleanup |
|---|---|---|---|
| **Ephemeral container** | `kubectl debug -it pod/x -n ns --image busybox:1.36 --profile=general --target=app -- sh` | Editor+ (Kubernetes RBAC decides) | Stays in the pod spec until the pod is replaced (Kubernetes API limitation) |
| **Copy pod** | `kubectl debug pod/x -it --copy-to=x-debug --image ... --share-processes` | Editor+ (Kubernetes RBAC decides) | Deleted on exit/disconnect (grace 0, 5 s bound) + `activeDeadlineSeconds` TTL |
| **Node debug** | `kubectl debug node/n -it --image ...` | Cluster-wide `k9w:admin` or `k9w:cluster-admin` of that cluster | Deleted on exit/disconnect (grace 0, 5 s bound) + `activeDeadlineSeconds` TTL |

### 1. Ephemeral container

Press <kbd>Shift-d</kbd> on a pod (or inside the Containers view) and keep **Mode: Ephemeral container**. Pick an allowlisted image (`busybox:1.36 — basic shell tools`, `nicolaka/netshoot:v0.13 — network troubleshooting`, `alpine:3.21 — apk package manager`), a security profile, the target container whose process namespace to share (defaults to the first running container), and a command (default `sh`).

While Kubernetes pulls and starts the container, live progress lines appear above the terminal (`adding ephemeral container`, `pulling image ...`). Once attached, the frame title shows `debug <pod>/<debugger-xxxxx>` and the shell opens inside the pod's namespaces. Ephemeral containers also appear in the pod's Containers view (`EPHEMERAL` column) and in logs/shell container pickers.

<p align="center">
<img src="images/debug-session.png" alt="Running ephemeral debug container session running ps, nslookup, and localhost health checks inside a Kubernetes pod" width="800"><br>
<em>Live ephemeral debug session sharing the target container's process and network namespaces.</em>
</p>

### 2. Copy pod

Switch **Mode** to **Copy pod** when a pod is in `CrashLoopBackOff`, when you need to change a container's command or image, or when you cannot modify the live pod spec. Copy options include:

- **Share processes** (on by default): sets `shareProcessNamespace: true`.
- **Strip labels** (on by default): detaches the copy from Services and ReplicaSets. Unchecking it shows a warning that a ReplicaSet or Service may adopt the copy pod and scale down a real pod.
- **Strip probes** (on by default): removes liveness, readiness, and startup probes so kubelet does not kill the pod while you inspect it.
- **Replace command**: overrides one container's `command` (default `sleep infinity`) and lets you attach either to the added debug container or directly to that container.
- **Set image per container**: overrides any container's image (every override is checked against the same image allowlist).

Copy pods keep the source pod's `imagePullSecrets`, are labelled `k9w.io/debug: copy` and `app.kubernetes.io/managed-by: k9w`, carry `activeDeadlineSeconds = debug-pod-ttl`, and are deleted automatically when the session ends.

### 3. Node debug

When enabled (`feature-debug` and `debug-node-enabled`), cluster-wide admins and per-cluster `k9w:cluster-admin` users can press <kbd>Shift-d</kbd> on a node in `:nodes`. k9w creates a pod in `debug-node-namespace` (default `default`) scheduled on that node with toleration `operator: Exists`. Under the `general` (or `sysadmin`) profile, the pod uses `hostPID`, `hostNetwork`, `hostIPC` and mounts the node root filesystem `/` at `/host`.

Node pods are labelled `k9w.io/debug: node` and `app.kubernetes.io/managed-by: k9w`, carry `activeDeadlineSeconds = debug-pod-ttl`, and are deleted automatically when you exit or disconnect.

## Security profiles

Profiles mirror `kubectl` v1.32:

| Profile | Ephemeral / Copy pod | Node debug | Available by default |
|---|---|---|---|
| `general` | Default container security context | `hostPID`, `hostNetwork`, `hostIPC`, host `/` at `/host` | Yes |
| `baseline` | No privileged, no added capabilities | No host namespaces, no `/host` mount | Yes |
| `restricted` | `runAsNonRoot: true`, `allowPrivilegeEscalation: false`, drop `ALL`, `seccompProfile: RuntimeDefault` | Same restricted security context; no host namespaces | Yes |
| `netadmin` | Adds `NET_ADMIN`, `NET_RAW` | `hostNetwork: true` + `NET_ADMIN`, `NET_RAW` | Yes |
| `sysadmin` | `privileged: true` | `privileged: true` + host namespaces + `/host` | **No** (needs `debug-sysadmin-profile=true`) |

## Settings and configuration

Six settings live under **Admin > Server** (section **Debug**, group `debug`) and can be edited live (stored in Secret `k9w-settings` in-cluster or `settings.json` in local mode). `feature-debug` is the master switch; its child settings appear while `feature-debug` is on (and `debug-node-namespace` appears while `debug-node-enabled` is also on). The optional sweeper is deployment-only.

| Setting key | Flag | Env var | Helm value | Default |
|---|---|---|---|---|
| `feature-debug` | `--feature-debug` | `K9W_FEATURE_DEBUG` | `features.debug` | `false` |
| `debug-images` | `--debug-images` | `K9W_DEBUG_IMAGES` | `debug.images` | `busybox:1.36` ("basic shell tools"), `nicolaka/netshoot:v0.13` ("network troubleshooting"), `alpine:3.21` ("apk package manager") |
| `debug-sysadmin-profile` | `--debug-sysadmin-profile` | `K9W_DEBUG_SYSADMIN_PROFILE` | `debug.sysadminProfile` | `false` |
| `debug-node-enabled` | `--debug-node-enabled` | `K9W_DEBUG_NODE_ENABLED` | `debug.node.enabled` | `false` |
| `debug-node-namespace` | `--debug-node-namespace` | `K9W_DEBUG_NODE_NAMESPACE` | `debug.node.namespace` | `default` |
| `debug-pod-ttl` | `--debug-pod-ttl` | `K9W_DEBUG_POD_TTL` | `debug.podTTL` | `1h` (`5m`–`24h`) |
| *(deployment only)* | `--debug-sweeper` | `K9W_DEBUG_SWEEPER` | `debug.sweeper.enabled` | `false` |

In **Admin > Server**, `debug-images` is edited as an ordered list of `{image, description}` rows (add, remove, reorder; at most 32 entries, no duplicates after `docker.io/library/` normalisation, optional description up to 80 printable characters). The first row is the default image in the debug dialog. `--debug-images` and `K9W_DEBUG_IMAGES` accept either the JSON list or a legacy comma-separated list of image references (empty descriptions); Helm `debug.images` accepts `{image, description}` objects or plain strings.

> [!TIP]
> **Private registries and air-gapped clusters:** debug containers do not configure a separate `imagePullSecret`. Ephemeral containers and copy pods use the target pod's own `imagePullSecrets`, while node debug pods have none. In air-gapped clusters, mirror the debug images into your internal registry, list those internal references in `debug-images`, and rely on the pod's `imagePullSecrets` or the node's container-runtime registry configuration.

See [Configuration](Configuration#debug-containers-debug) for examples.

## Permissions and RBAC

- **Impersonation:** every Kubernetes API call (`pods/ephemeralcontainers`, pod create, watch, `pods/attach`, pod delete) runs with the user's impersonated client, never k9w's own ServiceAccount.
- **Editors:** when `features.debug: true` in the Helm chart, `<release>-edit` adds `get, patch, update` on `pods/ephemeralcontainers` (editors already have pod `create`, `delete`, and `pods/attach`). Shared-identity `k9w-edit` includes the same rule.
- **Viewers:** `Shift-d` is hidden in hints, and direct requests are refused by Kubernetes RBAC (`403 rbac`) for pods and by k9w (`403 role_required`) for nodes.
- **Node debug:** restricted to cluster-wide `k9w:admin` or per-cluster `k9w:cluster-admin`; editors, viewers, and namespace-scoped admins are refused with `403 role_required`.
- **Sweeper (off by default):** only when `debug.sweeper.enabled: true` does the chart grant k9w's ServiceAccount `list, delete` on `pods`, strictly filtering by both `k9w.io/debug` and `app.kubernetes.io/managed-by=k9w`.

## Security and threat notes

- **Arbitrary image execution:** users may pick only from the admin-managed `debug-images` allowlist (checked server-side, normalising `docker.io/library/` shorthands, including `copy.setImage` overrides). Point `debug-images` at an internal, pinned registry in production.
- **Privileged containers:** keep `debug-sysadmin-profile` off unless explicitly required, and enforce Pod Security Admission on workloads.
- **Node root access:** a node debug pod with `general` or `sysadmin` profile has host root access through `/host` and host namespaces. Node debug requires both `feature-debug` and `debug-node-enabled` (keep `debug-node-enabled` off unless cluster-wide admins need it).
- **Ephemeral containers persist:** Kubernetes does not allow deleting ephemeral containers; they remain in `spec.ephemeralContainers` until the pod is replaced.
- **Step-up, limits, audit, and AI exclusion:** debug sessions share shell limits (`maxShellsPerUser`), idle and max lifetime timeouts, two-factor step-up, protected namespace checks, and audit logging (`debug_start` / `debug_end`). The AI assistant and Telegram/chat channels can never create debug containers or debug pods.

Full threat model: [Security](Security) and [docs/security.md](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#debug-containers).

## FAQ

**How do I debug a distroless pod without a shell?**  
Enable `--feature-exec` and `--feature-debug`, open the pod list in k9w, select the pod, and press <kbd>Shift-d</kbd>. Choose **Ephemeral container** with `busybox:1.36` or `nicolaka/netshoot:v0.13` and target the running container.

**What is the difference between ephemeral container and copy pod mode?**  
Ephemeral mode attaches a new container to the live pod (same IP, volumes, and PID namespace) without restarting it. Copy pod mode creates a separate pod copy with labels and probes stripped, which is better for `CrashLoopBackOff` pods or when you need to override a command or image.

**Can I remove an ephemeral container after debugging?**  
No. Kubernetes does not support removing entries from `spec.ephemeralContainers`. The container stops when you exit, and its entry disappears only when the pod is recreated.

**What happens if I lose my browser connection during a copy or node debug session?**  
k9w deletes copy and node debug pods on normal exit, disconnect, or server shutdown (bounded 5 s). As a safety net, every copy and node pod also sets `activeDeadlineSeconds` (`debug-pod-ttl`, default `1h`) so kubelet stops it even if k9w crashes.

---

<div align="center">

[← Keybindings](Keybindings) &nbsp;|&nbsp; [AI Assistant →](AI-Assistant)

</div>
