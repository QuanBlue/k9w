# Plan: debug containers (ephemeral, copy pod, node)

Status: approved by the owner 2026-12-12. Decision record: [ADR 0027](../decisions/0027-debug-containers.md).
Branch: `feat/debug-containers` (from `master` a0852422). Release: merge to `master` for the owner to test; no tag in this work.

## 1. Goal

Many images (distroless, scratch, minimal) have no shell, so `s` (shell) fails. k9w gets the
three modes of `kubectl debug`:

| Mode | kubectl equivalent | Who | Flag (default) |
|---|---|---|---|
| Ephemeral | `kubectl debug -it pod/x -n ns --image busybox:1.36 --profile=general --target=app -- sh` | editor+ (whoever may open a shell), RBAC decides | `debug.enabled` (off) |
| Copy pod | `kubectl debug pod/x -it --copy-to=x-debug --image ... --share-processes` | editor+, RBAC decides | `debug.enabled` (off) |
| Node | `kubectl debug node/n -it --image ...` | admin, or cluster-admin of that cluster | `debug.node.enabled` (off) |

## 2. Owner decisions (2026-12-12)

1. Ephemeral and copy: editor+ with their own flag, off by default. Debug also needs the shell
   feature (`features.exec`) on: a debug session is a shell.
2. Images: admin-managed allowlist. Defaults: `busybox:1.36`, `nicolaka/netshoot:v0.13`, `alpine:3.21`.
   Admin can edit it (e.g. point to an internal registry). `debug.customImages` (off) lets users type any image.
3. Profiles: `general`, `baseline`, `restricted`, `netadmin` always; `sysadmin` only when
   `debug.sysadminProfile` is on.
4. Copy pod options: add debug container + share processes; replace a container's command
   (CrashLoop pods); strip labels and probes (detach from Services/ReplicaSets); set a container's image.
5. Node debug: admin / cluster-admin only, own flag off.
6. Copy and node pods are deleted when the session ends, and have a TTL as a safety net.
7. AI assistant, Telegram and the Mattermost-compatible channel never create debug containers or pods.

## 3. Settings (Admin > Settings, section "Debug")

Runtime settings, same mechanism as the other admin settings (`internal/settings`), with CLI flag,
env and Helm value equivalents (follow how `exec` / `rightsizing` are wired: `internal/config/config.go`
`Features`, `internal/server/rightsizing.go` `features()`/`featuresFor()`).

| Setting key (group `debug`) | Helm value | Type | Default | Meaning |
|---|---|---|---|---|
| `feature-debug` | `features.debug` | bool | false | ephemeral + copy pod modes |
| `debug-images` | `debug.images` | list of string | the 3 defaults | images offered in the dialog |
| `debug-custom-images` | `debug.customImages` | bool | false | allow a typed image not in the list |
| `debug-sysadmin-profile` | `debug.sysadminProfile` | bool | false | offer `sysadmin` (privileged) |
| `debug-node-enabled` | `debug.node.enabled` | bool | false | node debug (admin / cluster-admin only) |
| `debug-node-namespace` | `debug.node.namespace` | string | `default` | namespace where node debug pods are created |
| `debug-pod-ttl` | `debug.podTTL` | duration | `1h` (`5m`–`24h`) | `activeDeadlineSeconds` of copy/node pods |

UI rules: SettingsView + Save/Discard, no "? keys" on admin cards, no duplicate key-hint strings,
no ⓘ in menus. Image validation: a reference parseable as an OCI image reference (no spaces,
≤ 255 chars); compare after normalising (`busybox:1.36` == `docker.io/library/busybox:1.36`).

## 4. Backend

### 4.1 Kubernetes operations (`internal/kube`, new file `debug.go`)

All calls use the **user's impersonated client** (as exec does), never k9w's own identity.

- `AddEphemeralContainer(ctx, ns, pod string, spec EphemeralSpec) (name string, err error)`:
  GET pod, append an `EphemeralContainer` (`name: debugger-<5 lowercase alnum>`, image, `stdin: true`,
  `tty: true`, `targetContainerName` if set, command if set, security context from the profile),
  `UpdateEphemeralContainers` with retry on conflict (3 tries).
- `WaitContainerRunning(ctx, ns, pod, container string, kind) error`: watch the pod (timeout 2 min);
  return early with a clear error on `ErrImagePull`, `ImagePullBackOff`, `CreateContainerError`,
  terminated. Report progress through a callback (`"pulling image busybox:1.36"`, `"starting"`).
- `Attach(ctx, ns, pod, container string, o ExecOptions) (int, error)`: `pods/attach` with
  stdin/stdout/tty and resize, built like `Client.Exec` in `internal/kube/stream.go` (reuse its
  transport incl. `execdial.go`). After attach, send a `\n` so the shell prints its prompt.
- `CreateDebugCopy(ctx, ns, src string, o CopyOptions) (podName, container string, err error)`:
  build the copy with a pure function `BuildDebugCopy(src *corev1.Pod, o CopyOptions) *corev1.Pod`:
  - name `<src>-debug-<5 alnum>` (truncate to 63);
  - drop `status`, `ownerReferences`, `resourceVersion`, `uid`, `nodeName` (unless same-node), `generateName`;
  - `shareProcessNamespace: true` when chosen; `restartPolicy: Never`; `activeDeadlineSeconds = podTTL`;
  - strip labels (default ON: otherwise a ReplicaSet adopts the copy and scales the real pod down)
    and probes (liveness/readiness/startup) when chosen;
  - set image of named containers; replace command of one container (`command`, `args`) e.g. `sleep infinity`;
  - add the debug container (regular container, stdin/tty, profile security context) unless
    the user only replaces a command and attaches to that container;
  - add labels `app.kubernetes.io/managed-by: k9w`, `k9w.io/debug: copy`, annotations
    `k9w.io/debug-user: <username>`, `k9w.io/debug-source: <src>`.
- `CreateNodeDebugPod(ctx, ns, node string, o NodeOptions) (podName, container string, err error)`:
  pure builder `BuildNodeDebugPod`: `nodeName`, `hostPID/hostNetwork/hostIPC: true`, hostPath `/`
  mounted at `/host`, toleration `operator: Exists`, `restartPolicy: Never`, `activeDeadlineSeconds`,
  labels `k9w.io/debug: node`, name `node-debugger-<node>-<5 alnum>` (truncate to 63).
- `DeleteDebugPod(ctx, ns, name)`: delete with grace 0; only pods carrying `k9w.io/debug`.

### 4.2 Profiles (`internal/kube/debugprofile.go`)

Mirror kubectl's `pkg/cmd/debug/profiles.go` (cite the kubectl version in a comment) as a table,
applied per mode (ephemeral / copy / node):

- `general`: kubectl's general (node: host namespaces + `/host`; copy: share processes, no probes).
- `baseline`: no privileged, no added capabilities (node: no host namespaces).
- `restricted`: `runAsNonRoot: true`, `allowPrivilegeEscalation: false`, drop `ALL`,
  `seccompProfile: RuntimeDefault`.
- `netadmin`: add `NET_ADMIN`, `NET_RAW` (node: host network).
- `sysadmin`: `privileged: true` (only if `debug.sysadminProfile`).

Unit tests for every (profile × mode) pair.

### 4.3 WebSocket message (`internal/ws`)

New client message type `debug` (contract in ADR 0027 §Protocol). Flow in a new `debug.go` next
to `streams.go`, reusing `ioStream`, `takeShell`, `maxExec`, idle timeout, `watchShell`,
`hangUp`, terminal frames — a debug session **is** a shell session for limits and lifecycle.

Gate order (each refusal audited like `exec`):
1. `features.exec` on and `debug.enabled` (node: `debug.node.enabled`) → else `feature_disabled`
2. step-up (outside dev) → `stepup_required`
3. session re-check → `session_invalid`
4. message validation (id, ns/pod or node, image, profile, command, size, copy options)
5. image allowed (allowlist or `customImages`) → `image_not_allowed`
6. profile allowed → `profile_not_allowed`
7. node mode: user is admin, or cluster-admin of this cluster → `role_required`
8. protected namespace (`c.protected`, action `"debug"`; for node mode check `debug.node.namespace`)
9. RBAC: whatever the API server returns to the impersonated user → `denied: rbac`

Then: create (ephemeral / copy / node) → send progress frames (`{"id":..,"t":"debugStatus","text":..}`)
→ wait running → attach → stream. On end: copy/node pod deleted (user identity; failure logged
and audited, TTL still stops it). Ephemeral containers cannot be removed (Kubernetes); the end
frame tells the user it stays until the pod is replaced.

### 4.4 Cleanup

- `activeDeadlineSeconds = podTTL` on copy/node pods: kubelet stops them even if k9w dies.
- Delete on session end (user identity), also on disconnect / server shutdown (bounded, 5 s).
- Sweeper (optional, Helm `debug.sweeper.enabled`, default false): every 10 min k9w's own SA
  deletes pods with `k9w.io/debug` whose phase is `Succeeded`/`Failed` or older than 2×TTL.
  Helm grants `list,delete` on pods to the SA only when that value is on.

### 4.5 Audit and stats

New actions `debug_start` / `debug_end` (`internal/audit/audit.go`, `internal/app/audit.go`,
`internal/ws/audit.go`, `web/src/activity.ts`), fields: mode, image, profile, target, created
pod/container, node, outcome, reason, duration, exit code, session id. `debug.cleanup` failures
audited as `debug_end` with reason. Counted wherever exec sessions are counted (stats, security events).

### 4.6 RBAC

- Helm `deploy/helm/k9w/templates/rbac-bindings.yaml` editor rules: add `pods/ephemeralcontainers`
  (`get, patch, update`) when `features.debug` (new value) is true; editors already have pod create/delete? — verify; add if missing under the same condition.
- Shared-identity generator `internal/clusters/rbac.go` (+ its YAML sample and tests): same.
- `values.schema.json` for every new value. `helm lint` (`hack/helm-lint.sh`).

### 4.7 AI and chat channels

`internal/ai/policy.go`: assistant proposals that patch `pods/ephemeralcontainers` or create pods
carrying `k9w.io/debug`, privileged/hostPID pods, are refused (add tests). Telegram /
Mattermost-compatible commands: no debug command.

## 5. Web

- Keys (`web/src/keys.ts`): `D` → `debug` in ctx `pod` (pods and containers views); `D` →
  `nodeDebug` in ctx node. Hidden when the flag is off or the role is too low (`access.ts`,
  `cani.ts`). Check the keybinding audit tests for conflicts; update `docs/keybindings.md`.
- `DebugDialog.tsx`: k9s style (title in border, dimmed shared overlay, Esc/outside click closes,
  OK/Cancel). Fields: Mode (Ephemeral | Copy pod; node view has Node only), Image (list +
  free text only when allowed), Profile, Target container (default: first running container;
  "(none)"), Command (default `sh`). Copy options: share processes ✓, strip labels ✓, strip probes ✓,
  set image per container, replace command of one container (default `sleep infinity`).
- Session opens in `ShellView` (reuse), title `debug <pod>/<debugger-xxxxx>`; show status lines
  before the terminal starts; end screen says what happened to the container/pod.
- Containers view (`web/src/containers.ts`): add ephemeral containers (`spec.ephemeralContainers`,
  `status.ephemeralContainerStatuses`), uid prefix `eph:`, a TYPE-like marker (keep columns
  consistent: add column `EPHEMERAL` or reuse INIT → decide in code, document). `containerRefs`
  includes them for logs/shell pickers.
- Admin > Settings: "Debug" section (§3).
- Guide (`web/src/guide/en.ts`): debug section, hidden by role and disabled features.
- Error messages for each refusal reason (`web/src/ws/errors.ts`).

## 6. Docs

ADR 0027, `docs/features.md`, `docs/keybindings.md`, `docs/security.md` (threat notes: arbitrary
image, privileged, node root), `docs/configuration.md`, `docs/api.md` (WS message), Helm README /
values, `CHANGELOG.md` (Unreleased).

### 6.1 README, wiki, landing page (owner request 2026-12-12: SEO as strong as possible)

Follow the approach of commit `aed2b238` (SEO pass for landing page, repo, wiki, Artifact Hub)
and `a0852422` (meta descriptions ≤ 155 chars, image alt text).

- **README.md**: feature bullet in "Features", a row in "How k9w compares" (kubectl debug /
  ephemeral containers in the browser), key `D` in "Keys", a short "Debug pods without a shell"
  subsection with a screenshot (alt text with keywords). Natural keywords: kubectl debug,
  ephemeral containers, debug distroless pod, netshoot, busybox, debug node.
- **Wiki** (`docs/wiki`): new `Debug-Containers.md` (what / when / three modes / settings /
  permissions / security / FAQ), linked from `_Sidebar.md`, `Home.md`, `Features.md`,
  `Keybindings.md`, `Security.md`, `Configuration.md`, `Comparison.md`.
- **Landing page** (`site/`): new keyword page `site/kubectl-debug-in-browser/index.html` in the
  style of the existing `k9s-in-browser/` page: unique `<title>` (≤ 60 chars) and meta description
  (≤ 155), canonical, Open Graph/Twitter card with image + alt, JSON-LD (`SoftwareApplication` +
  `FAQPage` + `BreadcrumbList`), one H1, H2s per mode, FAQ ("How do I debug a distroless pod?",
  "What is an ephemeral container?", "Can I remove an ephemeral container?", "Is node debug safe?").
  Add a feature card on `site/index.html` linking to it, cross-links from the other keyword pages,
  entries in `sitemap.xml` (lastmod) and `llms.txt`. No new external requests; keep page weight low.
- Screenshots: capture the debug dialog and a session with `hack/capture-shots.sh` (or the
  existing shots flow), compressed like the other images in `site/img` / `docs/wiki/images`.

## 7. Tests and gates

- Go unit: profiles table, `BuildDebugCopy`, `BuildNodeDebugPod`, image normalise/allow, gate
  order (each refusal audited, nothing created), ws debug flow with a fake streamer, cleanup on
  end/disconnect, AI policy refusals, RBAC generator.
- Web (vitest): dialog (fields shown per settings/role), keys hidden/shown, containers rows with ephemeral.
- e2e (kind, `hack/e2e`): fixture pod with a distroless/no-shell image; `kind load` busybox so no
  internet is needed. Cases: editor ephemeral debug runs `echo ok`; copy pod created and deleted on
  exit; admin node debug sees `/host/etc/os-release`; viewer refused; flag off hides `D`;
  custom image refused when not allowed; sysadmin hidden unless enabled.
- Gates: `make lint test size`, `hack/helm-lint.sh`, e2e suite green.

## 8. Work packages (built by Gemini, reviewed by Claude)

- **A — backend**: §4 (kube, profiles, ws, settings/config/flags, audit, cleanup, RBAC/Helm, AI policy) + Go tests + `docs/api.md`.
- **B — web**: §5 against the ADR contract + vitest, with a fake server message flow for tests.
- **C — integration**: merge A+B, reconcile, e2e on kind, docs §6 incl. README, wiki and landing page SEO (§6.1), CHANGELOG, all gates.

A and B run in parallel on `feat/dbg-backend` / `feat/dbg-web`, merged into `feat/debug-containers`.
