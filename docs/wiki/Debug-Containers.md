# Debug Containers

> Run `kubectl debug` workflows directly in k9w: attach ephemeral containers to distroless pods without a shell, debug CrashLoop pods with a copy pod, or inspect a node as an administrator.

**On this page:** [Why debug containers](#why-debug-containers) · [Three modes](#three-modes) · [Security profiles](#security-profiles) · [Multiple clusters](#multiple-clusters) · [Settings and configuration](#settings-and-configuration) · [Permissions, RBAC, and Pod Security](#permissions-rbac-and-pod-security) · [Security and threat notes](#security-and-threat-notes) · [FAQ](#faq)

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

Press <kbd>Shift-d</kbd> on a pod (or inside the Containers view) and keep **Mode: Ephemeral container**. In the Debug dialog, the **Mode**, **Profile**, **Target container**, **Replace command**, and **Attach to** dropdowns explain each choice inside the open list; other fields and checkboxes carry an `ⓘ` tip (hover, focus, or tap). Pick an allowlisted image (`busybox:1.36 — basic shell tools`, `nicolaka/netshoot:v0.13 — network troubleshooting`, `alpine:3.21 — apk package manager`), a security profile, the target container whose process namespace to share (defaults to the first running container), and a command (default `sh`).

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

When enabled globally (`feature-exec` and `feature-debug`) and on the selected cluster (both **Debug containers** and **Node debug** on in **Admin > Clusters > Edit > Debug**), cluster-wide admins and per-cluster `k9w:cluster-admin` users can press <kbd>Shift-d</kbd> on a node in `:nodes`. k9w creates a pod in that cluster's **Node debug namespace** (default `default`) scheduled on that node with toleration `operator: Exists`. Under the `general` (or `sysadmin`) profile, the pod uses `hostPID`, `hostNetwork`, `hostIPC` and mounts the node root filesystem `/` at `/host`.

Node pods are labelled `k9w.io/debug: node` and `app.kubernetes.io/managed-by: k9w`, carry `activeDeadlineSeconds = debug-pod-ttl`, and are deleted automatically when you exit or disconnect. If Kubernetes refuses the pod due to Pod Security Admission or a missing namespace, k9w names the namespace and the exact `kubectl` fix.

Inside a node debug session, the shell runs in the debug image rather than directly on the host. Run `chroot /host` to use the node's own tools (`systemctl`, `journalctl`, `crictl`); on a control-plane node, `kubectl` needs `--kubeconfig /etc/kubernetes/admin.conf` (for example `kubectl --kubeconfig /etc/kubernetes/admin.conf get nodes`). `exit` leaves the chroot. If the node's own shell setup prints errors at each prompt (such as `grep: tty: No such file or directory`: a prompt script that runs `tty`, which has no terminal inside the chroot), use `chroot /host bash --norc` to skip the node's bashrc.

#### `chroot /host` is not the same as SSH

After `chroot /host` the prompt, the files, and the root user look like an SSH (or Teleport) login on the node, and edits are saved to the node's real disk. The process still runs inside the debug pod, though, so the container's limits apply. `chroot` changes only the root directory. `kubectl debug node` behaves the same way.

The most visible limit is device access. Under every profile except `sysadmin` the container runtime blocks host devices such as `/dev/fuse`, even for root and even when `ls -l` shows `crw-rw-rw-`. Programs packaged as an AppImage (often Neovim installed as `vi` or `nvim`) need that device and fail:

```text
fuse: failed to open /dev/fuse: Operation not permitted
Cannot mount AppImage, please check your FUSE setup.
```

The same command works over SSH, and nothing is wrong with the node or the file. Use one of these instead:

- Another editor on the node: `vim.basic`, `vim.tiny`, or `nano`.
- The AppImage without FUSE: `APPIMAGE_EXTRACT_AND_RUN=1 vi file.yaml`.
- SSH to the node.

The `sysadmin` profile lifts the device limit because its pod is privileged. It is off by default and applies to every cluster once allowed, so do not turn it on just to run an editor.

Pod, debug, and node shells use an Ubuntu-style colored `user@host:path$` prompt (`#` for root) that stays active in any `bash` started later (including after `chroot /host`), add `ls` colors and `ll` when missing, and show ghost command suggestions from commands typed in the session plus built-ins (`Tab` or `→` accepts, `Esc` dismisses). Switch off input methods that compose characters while typing in the terminal, since composed keystrokes arrive as backspace plus replacement and can garble the line.

## Several sessions at once: terminal tabs

Each debug session opens in a new tab of the terminal area (`:term`), next to pod shells, so you can keep a node debug shell on two nodes, or a node and a pod, and switch with <kbd>alt-1</kbd>-<kbd>alt-9</kbd> or <kbd>alt-←</kbd>/<kbd>alt-→</kbd>. <kbd>alt-t</kbd> (or `+` in the tab bar) finds a pod or node on any cluster you can see and opens the Debug dialog for it. <kbd>alt-\\</kbd> shows two tabs side by side. Leaving the area keeps the sessions running; <kbd>alt-w</kbd> closes a tab, after asking, and deletes its copy or node debug pod. When a session ends, its tab closes with a flash saying what happened to the pod. `⬆` and `⬇` in the tab bar move a file (up to 20 MiB by default) into or out of the debug container, for example a capture written to `/tmp`. Reloading clears the tabs. Start a new debug session to reconnect. See [Keybindings](Keybindings#terminal-tabs-term).

### Transfer files while debugging

Select the target tab before opening **Upload** or **Download**. Set the upload destination first (`/tmp` by default), then drop files into the upload area or browse for them: they upload at once, and each shows its progress, a check mark or the reason it failed, with **Retry**. Files dropped on the terminal go to the same destination. Closing the form does not stop an upload. For downloads, enter the absolute path in the container. In node debug, a host file at `/var/log/example.log` is available as `/host/var/log/example.log`, even if the interactive shell has entered a chroot. The file transfer runs separately from the shell.

The menu stays open while you inspect the terminal. A toast reports the result. See [transfer limits](Configuration#terminal-limits).

## Security profiles

Profiles mirror `kubectl` v1.32:

| Profile | Ephemeral / Copy pod | Node debug | Available by default |
|---|---|---|---|
| `general` | Default container security context | `hostPID`, `hostNetwork`, `hostIPC`, host `/` at `/host` | Yes |
| `baseline` | No privileged, no added capabilities | No host namespaces, no `/host` mount | Yes |
| `restricted` | `runAsNonRoot: true`, `allowPrivilegeEscalation: false`, drop `ALL`, `seccompProfile: RuntimeDefault` | Same restricted security context; no host namespaces | Yes |
| `netadmin` | Adds `NET_ADMIN`, `NET_RAW` | `hostNetwork: true` + `NET_ADMIN`, `NET_RAW` | Yes |
| `sysadmin` | `privileged: true` | `privileged: true` + host namespaces + `/host` | **No** (needs `debug-sysadmin-profile=true`) |

## Multiple clusters

Debug containers use a two-level model so you can keep one global image allowlist and master kill switch while enabling pod or node debugging only on specific clusters:

1. **Global (`Admin > Server > Debug`):**
   - `feature-debug` is the global master switch — when off, debug is off on every cluster.
   - `debug-images`, `debug-sysadmin-profile`, `debug-node-role`, and `debug-pod-ttl` apply across all clusters.
   - **Sweeper** is shown read-only (`on`/`off`, set by Helm `debug.sweeper.enabled`, plus last run time, pods removed in the last run, total since start, and last error when on).
2. **Per cluster (`Admin > Clusters > Edit > Debug`):**
   - Switch-first layout with `ⓘ` option tips (hover, focus, or tap): **Debug containers** (ephemeral + copy pod) on/off first; turning it on reveals **Node debug** on/off, and turning **Node debug** on reveals **Node debug namespace**.
   - **Node debug namespace** for that cluster (default `default`) is a dropdown populated with the cluster's namespaces (typing a custom name is still allowed).
   - **Test** button (available to `k9w:super-admin` and `cluster-admin` of that cluster): runs read-only readiness checks using that cluster's identity without creating or modifying anything in Kubernetes.

Effective rules for cluster **X**:

| Feature | Required switches and role |
|---|---|
| Ephemeral + Copy pod on **X** | `feature-exec` ∧ `feature-debug` ∧ cluster **X** Debug containers on (plus Kubernetes RBAC) |
| Node debug on **X** | Pod debug on **X** ∧ cluster **X** Node debug on ∧ `k9w:admin` or `cluster-admin` of **X** |

On the primary cluster (`default`) Debug containers is on by default, so turning on `feature-debug` (Helm `features.debug: true`) is enough there; Node debug stays off until you enable it. Newly added clusters default to both switches off and namespace `default`. Turning off global `feature-debug` or a cluster's switch immediately tears down active debug sessions on the affected cluster(s).

### Readiness test checks

Click **Test** on **Admin > Clusters > Edit > Debug** to verify four things before enabling debug on a cluster:

1. **Namespace exists** — confirms the configured node debug namespace exists on that cluster.
2. **Not protected in k9w** — confirms the namespace is not in k9w's protected namespaces list (non-super-admins never probe protected namespaces in Kubernetes).
3. **Pod Security Admission** — inspects the namespace's `pod-security.kubernetes.io/enforce` label. Only `privileged` or an absent label permits privileged/`hostPID` node debug pods; `baseline` and `restricted` refuse them, and Test prints the exact `kubectl label namespace <ns> pod-security.kubernetes.io/enforce=privileged` fix (or pick a dedicated privileged namespace).
4. **Editor RBAC (`pods/ephemeralcontainers`)** — verifies via `SelfSubjectAccessReview` whether the cluster's editor role can create/patch `pods/ephemeralcontainers`. For remote clusters added by kubeconfig (which the Helm chart did not touch), Test shows the required RBAC YAML rule snippet and links straight to **Admin > Clusters > Edit > Access > RBAC YAML**.

## Settings and configuration

Four global settings live under **Admin > Server** (section **Debug**, group `debug`) and can be edited live (stored in Secret `k9w-settings` in-cluster or `settings.json` in local mode). `feature-debug` is the master switch; its child settings appear while `feature-debug` is on. Per-cluster switches (`enabled`, `nodeEnabled`, `nodeNamespace`) live in **Admin > Clusters > Edit > Debug** (sealed per cluster in k9w's cluster store) and can be seeded declaratively via `--debug-clusters` / Helm `debug.clusters`. The optional sweeper is deployment-only and shown read-only under **Admin > Server > Debug**.

| Scope | Setting / UI | Flag / Env | Helm value | Default |
|---|---|---|---|---|
| Global | `feature-debug` (Admin > Server > Debug) | `--feature-debug` / `K9W_FEATURE_DEBUG` | `features.debug` | `false` |
| Global | `debug-images` | `--debug-images` / `K9W_DEBUG_IMAGES` | `debug.images` | `busybox:1.36` ("basic shell tools"), `nicolaka/netshoot:v0.13` ("network troubleshooting"), `alpine:3.21` ("apk package manager") |
| Global | `debug-sysadmin-profile` | `--debug-sysadmin-profile` / `K9W_DEBUG_SYSADMIN_PROFILE` | `debug.sysadminProfile` | `false` |
| Global | `debug-node-role` | `--debug-node-role` / `K9W_DEBUG_NODE_ROLE` | `debug.nodeRole` | `admin` |
| Global | `debug-pod-ttl` | `--debug-pod-ttl` / `K9W_DEBUG_POD_TTL` | `debug.podTTL` | `1h` (`5m`–`24h`) |
| Global (read-only) | Sweeper block in Admin > Server > Debug | `--debug-sweeper` / `K9W_DEBUG_SWEEPER` | `debug.sweeper.enabled` | `false` |
| Per cluster | Admin > Clusters > Edit > Debug | `--debug-clusters` / `K9W_DEBUG_CLUSTERS` | `debug.clusters.<id>` | `{enabled: true, node: {enabled: false, namespace: "default"}}` for the primary cluster, `{enabled: false, node: {enabled: false, namespace: "default"}}` for added clusters |
| Primary default | Admin > Clusters > Edit > Debug (cluster `default`) | `--debug-node-enabled` / `K9W_DEBUG_NODE_ENABLED` | `debug.node.enabled` | `false` (primary cluster `default`) |
| Primary default | Admin > Clusters > Edit > Debug (cluster `default`) | `--debug-node-namespace` / `K9W_DEBUG_NODE_NAMESPACE` | `debug.node.namespace` | `default` (primary cluster `default`) |

A switch saved in **Admin > Clusters > Edit > Debug** wins over the deployment value for that cluster. Deployment values are never copied into the console, so changing `debug.clusters` or `debug.node.*` in Helm takes effect on the next rollout for every cluster that has no saved console value.

In **Admin > Server**, `debug-images` is edited as an ordered list of `{image, description}` rows (add, remove, reorder; at most 32 entries, no duplicates after `docker.io/library/` normalisation, optional description up to 80 printable characters). The first row is the default image in the debug dialog. `--debug-images` and `K9W_DEBUG_IMAGES` accept either the JSON list or a legacy comma-separated list of image references (empty descriptions); Helm `debug.images` accepts `{image, description}` objects or plain strings.

> [!TIP]
> **Private registries and air-gapped clusters:** debug containers do not configure a separate `imagePullSecret`. Ephemeral containers and copy pods use the target pod's own `imagePullSecrets`, while node debug pods have none. In air-gapped clusters, mirror the debug images into your internal registry, list those internal references in `debug-images`, and rely on the pod's `imagePullSecrets` or the node's container-runtime registry configuration.

See [Configuration](Configuration#debug-containers-debug) for examples.

## Permissions, RBAC, and Pod Security

- **Impersonation:** every Kubernetes API call (`pods/ephemeralcontainers`, pod create, watch, `pods/attach`, pod delete) runs with the user's impersonated client, never k9w's own ServiceAccount.
- **Primary cluster editors:** when `features.debug: true` in the Helm chart, `<release>-edit` adds `get, patch, update` on `pods/ephemeralcontainers` (editors already have pod `create`, `delete`, and `pods/attach`).
- **Remote clusters added by kubeconfig:** the Helm chart only manages RBAC on k9w's primary cluster. Apply the generated manifest from **Admin > Clusters > Edit > Access > RBAC YAML** (which includes `pods/ephemeralcontainers` on `k9w-edit`) on each remote cluster, and use the **Test** button on the Debug tab to verify it.
- **Pod Security Admission (PSA):** node debug pods with `general` or `sysadmin` profiles need `hostPID`/`hostNetwork`/`hostIPC` and hostPath `/`. If your node debug namespace enforces `baseline` or `restricted` (`pod-security.kubernetes.io/enforce`), Kubernetes refuses the pod; either pick a dedicated namespace labelled `pod-security.kubernetes.io/enforce=privileged` (or unlabelled) in **Admin > Clusters > Edit > Debug**, or run `kubectl label namespace <ns> pod-security.kubernetes.io/enforce=privileged --overwrite`.
- **Viewers:** `Shift-d` is hidden in hints, and direct requests are refused by Kubernetes RBAC (`403 rbac`) for pods and by k9w (`403 role_required`) for nodes.
- **Private registries:** ephemeral and copy debug use the target pod's image pull secrets; a node debug pod uses the registry Secrets (`kubernetes.io/dockerconfigjson`, `kubernetes.io/dockercfg`) in the node debug namespace and those its `default` ServiceAccount lists, so create the pull Secret in that namespace.
- **Node debug:** restricted by `debug-node-role` (Admin > Server > Debug, Helm `debug.nodeRole`): `admin` (default: cluster-wide `k9w:admin` and per-cluster `k9w:cluster-admin`), `cluster-admin` (only the cluster admins of that cluster, and super-admins with admin rights there) or `super-admin` (only super-admins with admin rights on that cluster). Node debug runs a privileged hostPID pod with the node's filesystem, so narrow it where few people should have that. Editors, viewers, and namespace-scoped admins are always refused with `403 role_required`. Only `k9w:super-admin` can change per-cluster debug switches.
- **Sweeper (off by default):** only when `debug.sweeper.enabled: true` does the chart grant k9w's ServiceAccount `list, delete` on `pods`, strictly filtering by both `k9w.io/debug` and `app.kubernetes.io/managed-by=k9w`. Status is shown read-only in **Admin > Server > Debug**.

## Security and threat notes

- **Arbitrary image execution:** users may pick only from the admin-managed `debug-images` allowlist (checked server-side, normalising `docker.io/library/` shorthands, including `copy.setImage` overrides). Point `debug-images` at an internal, pinned registry in production.
- **Privileged containers:** keep `debug-sysadmin-profile` off unless explicitly required, and enforce Pod Security Admission on workloads.
- **Node root access:** a node debug pod with `general` or `sysadmin` profile has host root access through `/host` and host namespaces. Node debug requires global `feature-debug` plus per-cluster **Debug containers** and **Node debug** on (keep node debug off on production clusters unless cluster-wide admins need it).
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
