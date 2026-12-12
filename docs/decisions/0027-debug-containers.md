# 0027. Debug containers: ephemeral, copy pod, node

Status: accepted (2026-12-12). Plan: [docs/plans/debug-containers.md](../plans/debug-containers.md).

## Context

Pods built from distroless or scratch images have no shell, so k9w's shell (`s`) cannot help.
`kubectl debug` solves this with an ephemeral container (shares the pod's namespaces), a debug
copy of the pod, or a privileged pod on a node. A debug container runs an image of the user's
choice inside a production namespace; a node debug pod is root on the node. Both need tighter
gates than a shell.

## Decision

1. Three modes: ephemeral (`pods/ephemeralcontainers`), copy pod, node. `feature-debug`
   (`features.debug`, default off) is the global master switch for all debug modes and requires
   `feature-exec` (`features.exec`) as well. Each cluster additionally has its own per-cluster
   switches (`enabled`, `nodeEnabled`, `nodeNamespace`, all managed in **Admin > Clusters > Edit >
   Debug** or seeded from deployment defaults). Ephemeral + copy need editor+ (RBAC decides).
   Node additionally needs per-cluster node debug on and the user being admin or cluster-admin of
   that cluster.
2. Images come strictly from an admin allowlist (`debug-images` / `debug.images`, an ordered list
   of `{image, description}` entries — at most 32, no duplicates after `docker.io/library/`
   normalisation; the first entry is the dialog default). Free-text / custom images are not
   allowed; server-side check accepts only listed image references (including `copy.setImage`
   entries), while descriptions are a UI convenience. Debug
   containers have no separate `imagePullSecret` field: ephemeral containers and copy pods use the
   target pod's own `imagePullSecrets`, and node debug pods have none (in air-gapped clusters, mirror
   the images into an internal registry and list the internal references; pull credentials come from
   the pod or node registry configuration).
3. Profiles follow kubectl (`general`, `baseline`, `restricted`, `netadmin`, `sysadmin`);
   `sysadmin` (privileged) only with `debug-sysadmin-profile` (`debug.sysadminProfile`, default off).
4. Every Kubernetes call uses the user's impersonated identity. Copy/node pods carry
   `k9w.io/debug`, `activeDeadlineSeconds = debug.podTTL` (default 1h), and are deleted when the
   session ends. An optional sweeper (Helm `debug.sweeper.enabled`, off) uses k9w's own SA.
5. A debug session is a shell session for limits, idle timeout, step-up and lifecycle; audited as
   `debug_start` / `debug_end`. Protected namespaces refuse it.
6. The assistant and chat channels can never create debug containers or debug pods.
7. Ephemeral containers cannot be removed (Kubernetes API); the UI says so.

## Protocol (contract shared by backend and web)

### Feature info

`GET /api/me` (whatever returns `Features` today, `web/src/api.ts` `Features`) adds:

```jsonc
"debug": {
  "enabled": true,            // feature-exec && feature-debug && cluster X debug on (ephemeral + copy; RBAC still applies)
  "node": false,              // that && cluster X node debug on && admin or cluster-admin of X
  "nodeNamespace": "default", // per-cluster namespace for node debug pods (omitted when node is false)
  "images": [
    {"image": "busybox:1.36", "description": "basic shell tools"},
    {"image": "nicolaka/netshoot:v0.13", "description": "network troubleshooting"},
    {"image": "alpine:3.21", "description": "apk package manager"}
  ],
  "profiles": ["general", "baseline", "restricted", "netadmin"]  // + "sysadmin" when allowed
}
```

Absent (older server) = all off.

### Client → server (WebSocket)

```ts
interface DebugMsg {
  op: "debug";
  id: string;                     // stream id, same rules as exec
  mode: "ephemeral" | "copy" | "node";
  ns?: string;                    // ephemeral, copy
  pod?: string;                   // ephemeral, copy
  node?: string;                  // node
  image: string;
  profile: "general" | "baseline" | "restricted" | "netadmin" | "sysadmin";
  target?: string;                // ephemeral: targetContainerName
  command?: string[];             // default ["sh"]
  cols: number; rows: number;
  copy?: {
    shareProcesses: boolean;      // default true
    stripLabels: boolean;         // default true
    stripProbes: boolean;         // default true
    setImage?: Record<string, string>;            // container -> image (each checked like `image`)
    replaceCommand?: { container: string; command: string[] }; // e.g. ["sleep","infinity"]
    attachTo?: "debug" | string;  // default "debug" (the added debug container)
  };
}
```

Resize, stdin and close use the existing exec messages with the same `id`.

### Server → client

- `{ "id", "t": "debugStatus", "text": "pulling image busybox:1.36" }` — progress before the terminal starts.
- `{ "id", "t": "debugReady", "pod": "...", "container": "debugger-ab12c", "ns": "..." }` — attached; terminal data follows as for exec.
- End: the existing exit / error frames, plus `"cleanup": "deleted" | "kept" | "failed" | "ephemeral"` on the final frame.
- Refusals: existing error frames with reasons `feature_disabled`, `stepup_required`,
  `image_not_allowed`, `profile_not_allowed`, `role_required`, `namespace_protected`,
  `pod_security`, `namespace_not_found`, `too_many_shells`, `pull_failed`, `start_timeout`, `rbac`.

### Audit

Actions `debug_start`, `debug_end` with `mode`, `image`, `profile`, `target`, `pod`, `container`,
`node`, `cleanup`, plus the usual exec fields; plus `cluster_debug_settings` and `cluster_debug_test`
for per-cluster configuration changes and readiness tests.

## Multi-cluster controls, migration, readiness test, and sweeper status

### Global defaults vs. per-cluster overrides

- **Global (`Admin > Server > Debug`):** `feature-debug` (master switch: when off, debug is off on
  every cluster), `debug-images`, `debug-sysadmin-profile`, `debug-pod-ttl`, plus a read-only
  **Sweeper** status block (`GET /api/admin/settings` `debugSweeper`: `enabled`, `lastRun`,
  `lastRemoved`, `totalRemoved`, `lastError`; not editable on the web, controlled only by
  `--debug-sweeper` / Helm `debug.sweeper.enabled`).
- **Per cluster (`Admin > Clusters > Edit > Debug`):**
  - Debug containers (ephemeral + copy) on/off (`enabled`)
  - Node debug on/off (`nodeEnabled`)
  - Node debug namespace (`nodeNamespace`, DNS-1123 label, default `default`)
  - Read-only **Test** button (`POST /api/admin/clusters/{id}/debug/test`)
- **Effective rules for cluster X:**

| Capability | Effective condition |
|---|---|
| Pod debug (ephemeral + copy) on X | `feature-exec && feature-debug && cluster[X].enabled` (plus Kubernetes RBAC) |
| Node debug on X | `feature-exec && feature-debug && cluster[X].enabled && cluster[X].nodeEnabled && admin/cluster-admin of X` |
| Node debug namespace on X | `cluster[X].nodeNamespace` (default `default`), checked against protected namespaces of X |

Turning off global `feature-exec` / `feature-debug` tears down active debug sessions across all
clusters; turning off `cluster[X].enabled` tears down active debug sessions on X; turning off
`cluster[X].nodeEnabled` tears down active node debug sessions on X.

### Storage and migration

- Per-cluster web overrides are stored in `clusters.Store` under `debug.<cluster-id>`, AES-256-GCM
  sealed with AAD `"k9w/cluster-debug/v1\x00<cluster-id>"` (deleted when the cluster is removed,
  preserved on cluster credential/access updates, synced across replicas on reload).
- Resolution order for cluster X: web override in `clusters.Store` (`source: "web"`) → deployment
  defaults from `--debug-clusters` / `K9W_DEBUG_CLUSTERS` / Helm `debug.clusters.<id>` (and for
  `"default"`, legacy `--debug-node-enabled` / `--debug-node-namespace` / Helm `debug.node.*`;
  `source: "deployment"`) → built-in defaults (`nodeEnabled: false`, `nodeNamespace: "default"`,
  `source: "default"`; `enabled` is `true` for the primary cluster `default`, so pod debug there
  follows the global `feature-debug` switch, and `false` for added clusters). Added clusters
  default to both switches off and namespace `default`.
- The old global `debug-node-enabled` and `debug-node-namespace` settings keys are retired in
  `settings.Retired` and removed from Admin > Server. On first start (guarded once by
  `meta.debug_migrated` in `clusters.Store`), when a pre-release build had saved those keys,
  existing clusters without an explicit web override or explicit `debug.clusters.<id>` entry are
  seeded from them (`cluster.enabled = old feature-debug`, `cluster.nodeEnabled = old
  debug-node-enabled`, `cluster.nodeNamespace = old debug-node-namespace`). Deployment flags
  (`--feature-debug`, `--debug-node-*`, Helm `features.debug` / `debug.node.*`) are never seeded
  into web records, so later changes to them keep taking effect.

### Read-only readiness test

`POST /api/admin/clusters/{id}/debug/test` (accessible to `k9w:super-admin` and `cluster-admin` of
cluster `{id}`; `PUT /api/admin/clusters/{id}/debug` is `k9w:super-admin` only) runs four
read-only checks using that cluster's identity without creating or modifying any object:

1. `namespace_exists` — verifies the node debug namespace exists (skipped with a fail/note for
   non-super-admins when the namespace is protected in k9w so protected namespaces cannot be probed).
2. `namespace_protected` — verifies the namespace is not protected in k9w.
3. `pod_security` — inspects `pod-security.kubernetes.io/enforce` on the namespace (`privileged`
   or absent allows privileged/hostPID node debug pods; `baseline` or `restricted` fails with the
   `kubectl label` fix).
4. `editor_rbac` — checks via `SelfSubjectAccessReview` (with `SubjectAccessReview` fallback for
   impersonation clusters) whether the cluster's editor role can create/patch `pods/ephemeralcontainers`;
   on failure, returns the YAML rule snippet and points to **Admin > Clusters > Edit > Access > RBAC YAML**.

## Consequences

- Admins must turn the feature on globally and per cluster; defaults change nothing for existing
  or newly added clusters.
- Helm editor role gains `pods/ephemeralcontainers` on the primary cluster only when
  `features.debug` is true; remote clusters added by kubeconfig need the generated RBAC manifest
  applied (verified by the Debug tab's Test button).
- Ephemeral containers accumulate in long-lived pods; they are visible in the Containers view.
