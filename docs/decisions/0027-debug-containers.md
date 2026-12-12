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
   (`features.debug`, default off) is the master switch for all debug modes and requires
   `feature-exec` (`features.exec`) as well. Ephemeral + copy need editor+ (RBAC decides).
   Node additionally needs `debug-node-enabled` (`debug.node.enabled`, default off) and the
   user being admin or cluster-admin of the cluster.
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
  "enabled": true,            // feature-exec && feature-debug (ephemeral + copy; RBAC still applies)
  "node": false,              // feature-exec && feature-debug && debug-node-enabled && admin/cluster-admin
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
  `too_many_shells`, `pull_failed`, `start_timeout`, `rbac`.

### Audit

Actions `debug_start`, `debug_end` with `mode`, `image`, `profile`, `target`, `pod`, `container`,
`node`, `cleanup`, plus the usual exec fields.

## Consequences

- Admins must turn the feature on; the defaults change nothing for existing installs.
- Helm editor role gains `pods/ephemeralcontainers` only when `features.debug` is true.
- Ephemeral containers accumulate in long-lived pods; they are visible in the Containers view.
