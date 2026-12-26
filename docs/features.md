# Features

Everything k9w does today, on `master` and the `edge` image. The [README](../README.md) has the short version.


**Browse**

- Opens on a cluster overview (`:overview`): summary tiles and four cards with charts (what needs attention, the namespaces, the cluster and its nodes, warning events and changes of the last hour). A card opens its full table; it is read with your own rights, so you see only what they allow.
- Any resource, custom resources included, through API discovery and the Table API, with live watches and a virtualised table.
- Sort, filter (`/`: text or regular expression, a `!` prefix inverts), command bar (`:`) with completion, namespace favourites on `0`-`9`.
- Label selectors (`/-l app=web,tier!=db`, applied by the cluster) and fuzzy name match (`/-f`); filter and order are part of the address.
- Drill down (deployment, pods, containers, logs) with breadcrumbs and deep-linkable URLs; jump to a row's owner (`shift-j`) or open the XRay tree (`shift-x`, showing owner chains above pods, each pod's Node, matching Services, container status/image/restarts, and spec references).
- Service traffic map (`:traffic [ns|all]`, `:tm`, and `shift-v` on a Service, Deployment, StatefulSet or DaemonSet; off by default, enabled per cluster in **Admin > Clusters > Edit > General > Traffic map**): reads OpenTelemetry Collector `service_graph` metrics and optional OBI network flow metrics from the cluster's Metrics source. An SVG graph of cards in one panel per namespace (drag panels and cards, hide namespaces with `n`, add the calls of one namespace with the others with `o`, save the graph as a PNG with `i`) or in zones by role (`b`: callers, entry, services by call depth, data, dependencies, and platform underneath) with pod readiness and failure marks, a details panel that opens describe, pods and logs beside the graph, a table (`v`: `FROM`, `TO`, `KIND`, `RPS`, `FAILED`, `BYTES/S`), edge latency/sparkline detail (`Enter`), failure filter (`e`), quiet workloads list, per-user namespace authorization (other namespaces collapsed to `Other namespaces`), and non-blocking 24 h caller notices on Delete and Scale-to-0 dialogs ([ADR 0030](decisions/0030-traffic-map.md)).
- Logs of all pods of a Deployment, StatefulSet, DaemonSet, ReplicaSet, Job or Service (`l`): one view with a `pod/container` prefix that follows rollouts (up to 20 containers).
- Bookmarks: keep a list view under a name (`Shift-b`), open it again from `:bm`; stored in the browser only.
- Describe and YAML; logs with range presets, previous container, wrap, timestamps and autoscroll.
- CPU and memory columns and header charts (needs metrics-server).
- Cluster diagnostic in the header: one line that says whether the cluster is healthy (nodes, failing pods, API server, recent warnings), with a detail panel on `!`; read with your own permissions.
- Used space of PVCs and PVs (`USED`, `%USED`) from the kubelets, off by default (`--volume-stats`; needs only `nodes/stats`, never `nodes/proxy`).
- 45 themes, an in-app user guide (`:guide`, in English, showing only what your role and the server's features allow), and a `?` help generated from the key table.

**Operate**

- Interactive shell in a container (`--feature-exec`).
- Debug containers (`Shift-d`, off by default; needs `--feature-exec`, global `--feature-debug`, and per-cluster enablement in **Admin > Clusters > Edit > Debug** — plus per-cluster Node debug for nodes): `kubectl debug` workflows in the browser — attach an ephemeral container to a distroless or minimal pod without a shell, create a debug copy of a CrashLoop pod (share processes, strip labels/probes, override container images or commands), or launch an admin-only node debug pod with `/host` mounted. Admin-managed image allowlist (`busybox:1.36`, `nicolaka/netshoot:v0.13`, `alpine:3.21`), kubectl security profiles (`general`, `baseline`, `restricted`, `netadmin`, opt-in `sysadmin`), per-cluster readiness Test (namespace, k9w protection, Pod Security Admission, editor RBAC), automatic pod cleanup on exit + TTL safety net, read-only sweeper status, and full Kubernetes RBAC impersonation ([ADR 0027](decisions/0027-debug-containers.md)).
- Mark rows (`space`) to delete, kill, scale, restart, cordon or uncordon them together.
- Edit (as `kubectl edit`: removed lines are removed, a concurrent change is never overwritten), delete and kill (type the name), scale, rollout restart (`--read-only=false`).
- Nodes: cordon, uncordon and drain (Eviction API, PodDisruptionBudgets respected, live progress). Workloads: set image, rollout history and undo. CronJobs: trigger, suspend and resume. The history is a read; the rest need `--read-only=false`.
- Change history of an object (`shift-h`): who changed what and when, also changes made outside k9w, with a diff and restore ([docs](security.md#object-change-history)).
- Secret decode, and editing Secrets together with writes (`--feature-secret-reveal`). When per-cluster alerts also enable **Private Secret links**, paired users can request a one-time 60-second `#tgsecret=` link from Telegram or a Mattermost-compatible DM after TOTP verification; Secret values open in the browser only and never go to Mattermost-compatible channels or the assistant.
- Helm releases (`:helm`) without the Helm SDK: list, history, notes and manifest; values need the reveal flag, rollback and uninstall need writes.
- `:can-i`: what you, or for super-admins another account, may do in a namespace.
- Port forwarding to a pod or Service over HTTP and WebSocket (`shift-f`, `:pf`; `--feature-port-forward`): a random link that ends with your session, with the pod's page in a sandbox; for databases and other protocols, a raw TCP forward through `k9w port-forward` ([details](security.md#port-forwarding)).
- The YAML editor is vim (always on, starts in normal mode; `:w`, `:wq`, `:q`, `Ctrl-s`), and long lines wrap.
- Leaving the YAML editor or an admin form with unsaved changes asks: save (or apply), discard or cancel.

**Accounts and administration**

- Local users with a password and a second factor, TOTP or a passkey (WebAuthn: fingerprint, face, screen lock or security key; `:passkeys`), recovery codes, idle and absolute session timeouts, `:passwd`, and optional 1-to-1 personal Telegram and Mattermost-compatible pairing (`:telegram` / **Profile > Chat apps**, with super-admin unpair in Users). Passkeys need HTTPS at a host name, or `localhost`.
- Personal profile page (`:profile`, `:me`, available to every role): Overview with cluster roles and security checklist; self-service Security (password, add/move/remove authenticator app, regenerate recovery codes, passkeys, active sessions); Chat apps (Telegram and Mattermost-compatible pairing and security messages about your own account); Preferences (theme, personal display timezone, start page at `/`, line wrap, reset to defaults, synced per account); AI preferences (default model, delete all conversations); personal Activity log (`:activity`, with client-side filters and `Load more`); and personal Statistics (`:profile stats`, with 24 h / 7 d / 30 d counts and charts of your own activity).
- Built-in groups `k9w:viewer`, `k9w:editor` and `k9w:super-admin`, per-cluster access tables, and k9w cluster admins who manage the accounts of their own clusters.
- Admin console (`:admin`): Users, Clusters, Security, Server, AI, Backup, Statistics and Audit log (export and restore the whole state as one encrypted file). In a cluster, the audit log view holds recent events only, Security and Server are read-only, and creating groups works in [local mode](local-mode.md) only.
- Several clusters: super-admins add remote clusters, users switch with `:ctx`, and each tab keeps its cluster in the URL. A kubeconfig that cannot impersonate works too, with a [shared identity](security.md#shared-identity) and a role ceiling per namespace.
- In a cluster: statistics, assistant token budgets and conversations (encrypted), lockouts and port forwards are [kept in Secrets](deploy.md#where-k9w-keeps-its-data), so they survive restarts and show one total; [several replicas](deploy.md#replicas) without a database; and an [audit log](deploy.md#audit-log) sent to a webhook or, with one replica, kept on a volume. In local mode the same state is files next to the users file ([local mode](local-mode.md)).
- [Backup and restore](deploy.md#backup-and-restore) of the whole state as one encrypted file (`k9w backup`, `k9w restore`, or the admin console), across clusters and local mode, with a safety backup before a restore; optional [scheduled backups to S3-compatible storage](deploy.md#scheduled-backups-to-object-storage), encrypted to age public keys that never enter the cluster. Their settings are edited in the admin console in local mode and come from Helm values in a cluster.

**AI assistant** (off by default)

- Investigates a workload with your own permissions: objects, events, logs, usage and Helm history.
- Cannot write. A fix is a proposal card with the real change, which you confirm or reject.
- Anthropic, OpenAI and OpenAI-compatible endpoints (Ollama, vLLM, LM Studio, OpenRouter, LiteLLM, ...).
- Optional metrics history from a Prometheus (or Thanos, VictoriaMetrics, Mimir): CPU, memory, restarts, throttling, OOM kills, network, disk. The model fills fixed query templates and k9w checks your permissions first; it needs cAdvisor, kube-state-metrics and node-exporter. See [security.md](security.md#metrics-from-a-prometheus).
- Per-cluster alerts and read-only channel assistant on **Telegram** and **Mattermost-compatible** (API v4) chat channels, with optional paired private DMs for TOTP-verified queries, change proposals reviewed in k9w, account security notices, and one-time browser Secret links.
