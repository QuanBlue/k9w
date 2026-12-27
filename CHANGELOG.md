# Changelog

All notable changes to k9w are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html). What stays the same within 1.x is in
[docs/compatibility.md](docs/compatibility.md).

## [Unreleased]

## [1.6.1] - 2026-12-27

### Changed

- The exported security report has the terminal style of k9w on a light background, with framed sections, a readable font for text, a code font for names and paths, and the k9w logo as the tab icon.
- AI analysis in the report is folded until opened, and opens for print.
- Code blocks in the HTML and Word report are dark with syntax colours; the HTML report adds indent guides and a **Copy** button.
- Low severity is gray instead of blue, and the severity counts and summary lines on the cover page are tidier.

### Fixed

- A problem header in the Word report is one solid block.
- The scan schedule form in Admin > Security starts from your display timezone instead of UTC.

## [1.6.0] - 2026-12-27

### Added

- Admin > Security lets super-admins set a daily, weekly, or custom security scan schedule, or run scans manually. Changes apply live across replicas on Helm deployments with the default schedule.
- The HTML security report folds each problem, with **Expand all**, **Collapse all** and sorting by severity, links from the problem index to the details, and a back-to-top button.
- A security report export with AI analysis can run in the background; a progress chip reopens it.

### Changed

- The security report has a cover page with the k9w logo, the scanner version and the summary, and shows Critical in red, High in orange, Medium in yellow and Low in blue.
- Leaving a running AI analysis asks first; only **Stop analysis** ends it.
- The security check's scan steps show which parts are done, running or waiting, and the findings tree is easier to read.

### Fixed

- AI analysis in the security report no longer drops an answer that reached the length limit.

## [1.5.3] - 2026-12-27

### Added

- Security check: export the full report as a printable HTML file or a Word document.
- Security check: optionally add an AI action plan and problem analysis to HTML and Word exports.

### Changed

- The assistant panel's full screen button is now the same icon as the full page button of the traffic map details.

### Fixed

- Security check: the finding detail box no longer flashes every few seconds while a scan runs.

## [1.5.2] - 2026-12-26

### Changed

- Security check: each kind of open endpoint has its own title and says what it is and what
  someone can do with it.
- Assistant: a question about a security finding names it (severity, title, object and short ID),
  in the chat and as the conversation's name in History.
- Security check: a problem with several findings now expands in place as a tree (click, `Enter`
  or the arrow keys) instead of replacing the table.

### Fixed

- Security check: the sample that blocks an endpoint names the path of the finding, not the
  Go profiler's.
- Security check: the title column stays on a narrow window, and rows on screen follow a new
  scan instead of keeping what they showed before.

## [1.5.1] - 2026-12-26

### Added

- Security check: a running scan shows a progress bar, its step, the endpoints checked and the
  time it has taken. The empty table says that it is scanning.

### Changed

- Security check: findings of the same problem are one row; `Enter` lists them. Only a critical
  row is coloured as a whole, and the list of parts not checked is folded to one line.
- Traffic map: the legend says that a line without an arrowhead has an unknown direction.
- AI assistant: an attached file has an icon for its kind (table, config, script, log, text).
- Traffic map: **Full page** is an icon next to the close button of the panel.

### Fixed

- AI assistant: sending the question about a security finding again, after a lost connection for
  one, explains that finding instead of answering that none was attached.
- AI assistant: the suggested questions are in Vietnamese when that is the answer language.
- Traffic map: the details panel keeps one width when you switch between Details, Describe, Pods
  and Logs. Drag its edge to change it.

## [1.5.0] - 2026-12-26

### Added

- **Traffic map, details panel:** **Describe**, **Pods** and **Logs** open inside the panel, beside the graph, instead of leaving the map. From the pods you can go on to containers and their logs there; `Esc` steps back. Drag the edge of the panel for its width, or press **Full page** to open the view as a page. `d` on a card does the same as **Describe**.

### Changed

- **Traffic map:** it opens on the graph. `v` switches to the table, and this browser remembers the choice. Going back from a page finds the graph with the same details open, not the table.
- **Traffic map, details panel:** more room between and inside the sections.

## [1.4.0] - 2026-12-26

The security check is off until a super-admin turns it on for a cluster, or `security.enabled` is set. The image scanner is a second, separate switch (`security.scanner.enabled`).

### Added

- **Security check, images:** Read Trivy Operator reports or run the optional, digest-pinned Helm scanner to check workload images and add CISA KEV and FIRST EPSS data.
- **Security check:** per-cluster reports for endpoint exposure, vulnerable images, unsafe settings and excessive rights, with nightly scans, expiring risk acceptance and alerts for new critical findings.
- **Security check (`:security`), web UI and docs:** lazy-loaded `:security` view (shown only when `features.security` is enabled for the cluster and the user is a super-admin or cluster admin of that cluster) with last/next scan status, on-demand Scan button with 2FA step-up, active severity counts, an explicit **Not checked** gaps notice, category tabs (`All`, `Endpoints`, `Images`, `Settings`, `Access`, `Accepted`, `Resolved`), worst-first sortable/filterable table, and finding detail panel (risk, evidence, `Via` route chain, inside and public paths, image CVE table with KEV, EPSS and validated NVD links, copyable fix sample, verification steps, **Rotate these** Secrets/ConfigMaps links, object open/edit, bounded risk acceptance up to 180 days, and finding-ID assistant button). Added the **Security check** switch in **Admin > Clusters > Edit > General** (`GET`/`PUT /api/admin/clusters/{id}/security`), the `security-finding` alert rule ("New critical security finding"), user guide section, wiki page and website feature page.
## [1.3.1] - 2026-12-26

### Changed

- **Traffic map, details panel:** each section is a block with its title in a bar, the pods and calls stand side by side at the top, and long names come first with their namespace under them. The panel and the map now start on the same line.
- **Traffic map, graph:** the lines of a lit arrow run slower.
- **Assistant, files:** an attached file has its own colour, apart from the context. Where it goes and what is hidden is behind the ⓘ next to it.

### Fixed

- **Traffic map, graph:** the moving lines no longer stutter on a large map. Each step made the browser draw the whole map again; now it draws only those lines.
- **Traffic map, graph:** where two arrows run close together, a click on a lit one opens that one.
- **Assistant, files:** on the welcome screen, the reason a file was refused shows right under the input instead of at the end of the page.
- **Clusters, access check:** a check that ran out of time could say that the API server is unreachable; it now says that it timed out.

## [1.3.0] - 2026-12-25

### Changed

- **Traffic map, one namespace:** `:traffic <ns>` now shows only the calls inside that namespace and to hosts outside the cluster. Press `o` or the **other namespaces** button to add its calls with other namespaces, which were always shown before.
- **Traffic map, graph:** the line of a lit arrow moves as a whole from the caller to the callee, instead of dots running on it.
- **Traffic map, details panel:** new layout in the style of the other k9w panels, with the facts of the workload in one list.
- **Assistant, files:** while you drag a file, only a small strip on the input shows where to drop it, and the conversation stays readable. Attached files have a file icon.
- **Assistant, files:** the note about hidden values lists the line and the reason for each one.

### Fixed

- **Traffic map, graph:** a large graph no longer stutters while you pan, zoom or drag.
- **Traffic map, graph:** a panel now opens to the left and right, not only downwards, when you drag a card to its side; the panels next to it make room.
- **Mattermost-compatible chat:** when the bot needed more than 10 seconds for one message, k9w took the connection for dead and closed it. That message was cut off and later ones could be lost. It now stays connected.
- **Assistant, files:** a question about a connection in an attached file now leads to a connection check with the host and port of that file. The assistant could search ConfigMaps for them instead.

## [1.2.0] - 2026-12-25

### Fixed

- **Namespaces page for an account limited to namespaces:** it showed `403: namespaces is forbidden`. It now lists the namespaces the account has a role in, read one by one as that user and refreshed every 10 seconds. No new RBAC is needed, and other namespaces stay hidden.

### Changed

- **Access table, a user's row wins over its groups:** on a cluster where a row names a user, the rows of the user's groups no longer count; up to 1.1 both added up. Before you upgrade, look for users who have a row of their own and relied on a group for the rest: give their row everything they need. `k9w:super-admin` and `cluster-admin` rows of a group still count, and a user row without namespaces now shuts that user out.
- **Admin > Clusters > Edit:** the tabs are on one line.

## [1.1.0] - 2026-12-25

### Added

- **Assistant, connection test:** the assistant can now propose a read-only connectivity check (`connect`) from a running pod container to a target host and TCP port, with an optional TLS handshake check (for example, to verify a database or service address from an attached configuration file). After you confirm the proposal card (with your normal 2FA step-up and `pods/exec` RBAC, when `--feature-exec` is enabled), k9w runs a fixed probe inside the container without logging in or sending credentials, parses only fixed status keywords (DNS, TCP, TLS, latency — never raw container output), records a `pod_connect` audit line, and returns the summary to the card and the assistant. Link-local, unspecified and multicast addresses are refused.
- **API:** `POST /api/connect/{ns}/{pod}` runs the same fixed DNS/TCP/TLS connectivity probe, gated by `--feature-exec`, protected namespaces, 2FA step-up, Kubernetes `pods/exec` RBAC, and optional `X-K9w-AI-Proposal` matching.

## [1.0.0] - 2026-12-25

The first stable version: within 1.x, Helm values, flags, stored data and audit fields keep working
([docs/compatibility.md](https://github.com/QuanBlue/k9w/blob/master/docs/compatibility.md)). Upgrading from 0.19 needs no change to your values.

### Added

- **Assistant, systems outside the cluster:** with a metrics source connected, the assistant (web, Telegram, Mattermost-compatible chat) looks up what that Prometheus monitors besides the cluster's workloads: databases, brokers, virtual machines, blackbox probes. It finds the target by host name, IP address or product, says whether it is up and since when, and reads its metrics. It needs the right to list nodes, or the right to list the pods of the namespace that a target's `namespace` label names; a team chat allowed in every namespace has it.
- **Audit log, reads:** `audit.reads` in Helm (`--audit-reads`) records who listed or opened what: `objects` or `all`, off by default. The assistant's reads count too. The lines (`object_read`) go to standard output and the webhook, never hold content or filters, and users are told in Profile > Activity.
- **Audit log, refused reads:** a read that the cluster refuses now has a line, with the object, whatever `audit.reads` says.
- **Audit log, interrupted writes:** a `write_start` line is written before each change is sent, and the line of its outcome has the same `op`. If the pod dies in between, the log still shows what was being changed.
- **Audit webhook to Loki:** `audit.webhook.format: loki` sends to the push API of Grafana Loki, with `lokiTenant`, and `allowHTTP` for a Loki inside the cluster.
- **Assistant, files:** drop a log, a configuration or a manifest on the assistant (or `/file`) and ask about it: at most 3 text files, 32 KiB together, start and end of a longer one. Private keys, kubeconfigs, key stores and Secrets are refused before they leave the browser; in the rest the server hides what looks secret, also for providers with `redact: false`. The audit log has counts only.

### Changed

- **Assistant:** `:ai` opens the panel beside the view, as `a` does, instead of full screen. `z` switches.
- **Assistant:** the steps before an answer (what it says and reads on the way) are quieter than the answer and form one block per turn: open while it works, folded into one line such as `3 steps` when it is done. Click the line, or press `t` for all, to see them.
- `security_event` lines name the refused object in `resource`, `namespace` and `name` when it is known. `resource` was always `security` before: a rule that matches it should match the action instead.
- **Libraries:** golang.org/x/crypto 0.62, prometheus/common 0.74, strfmt 0.28.1 and Vite 8.4.5.

### Fixed

- **Assistant:** a proposal could refuse `y` although its button was enabled, when the computer's clock was set back just after the card appeared.
- **Audit log:** the detail of a right-sizing change of several containers was written as `<invalid>`.
- **Debug:** closing a session while its copy or node debug pod was being created could leave that pod running until its TTL, and the audit log did not name it. k9w now waits a moment for the answer and deletes the pod, and the log has its name.

## [0.19.6] - 2026-12-25

### Security

- **Alert routing could read files of the k9w pod (high; 0.16.0 to 0.19.5):** the admin of a cluster, without being a super-admin, could save an Alertmanager configuration that sent the content of a file of the pod, such as its ServiceAccount token, to a webhook. k9w now refuses this however the YAML is written, also for the configurations that are stored already: one that names a file is no longer in force, and the console says why. If people who are not super-admins administer clusters in your k9w, look at the stored configurations and at the `alertmanager_config` lines of the audit log, and renew the credentials that k9w holds if you find one that you cannot explain.
- **Message templates:** a small template of a receiver, or of a webhook `payload`, could use up the memory of k9w. What the functions of a template may build is now bounded.
- **Inhibition:** an alert from outside that was named like one of k9w's own could silence every other alert of its cluster. Such rules now take only alerts that k9w raised, and `k9w_` labels from outside are dropped.
- **Silences:** the size of a silence, of the silences of one person and of a cluster is bounded, so that nobody can fill the store that all clusters share. The annotations `k9w.io/…` of a silence sent to the API are dropped.
- **Mattermost-compatible chat:** a pairing belongs to the chat server through which it was made. A second server connected to k9w can no longer speak for a person paired through the first. If k9w reaches one server at two addresses, unpair and pair again.
- **Webhooks:** the delivery log shows the status code of a failed webhook, not what it answered.

## [0.19.5] - 2026-12-24

### Added

- **Traffic map:** `trafficMap.obi.serviceMonitor.enabled` in Helm creates a ServiceMonitor for OBI, so a Prometheus Operator scrapes it without a change to Prometheus. Set `labels` to what your Prometheus selects.

### Changed

- **Terminal:** `Esc` at the prompt leaves the terminal's input, so `:pods` or `:nodes` works from there; `Esc` again or a click goes back in. Full-screen programs such as vim and less still get `Esc`; for any other program, `Ctrl-[` sends it.
- **User guide:** each section and subsection is a page of its own instead of one long scroll, `h` / `l` turn the pages, and the section names are short enough for one line.
- **New terminal:** namespaces, pods, containers and nodes are indented as a tree with guide lines, in all three modes, and the cluster starts open when there is only one.
- **Terminal upload and download:** narrower forms, with the Download and Close buttons on the right.

### Fixed

- **Debug:** a session that the server ends while its pod is being created now tells you why, instead of waiting.
- **Confirm it is you:** the dialog puts the focus on Cancel when the account has neither an authenticator app nor a passkey.
- **Theme picker:** `a` does nothing when the filter matches no theme; it changed the automatic theme before.
- **Terminal upload:** the message for a file just over the limit no longer shows the limit as the file's size.
- **Backup:** the object storage prefix `/` counts as no prefix.

## [0.19.4] - 2026-12-24

### Changed

- **Terminal upload:** files upload as soon as you drop or choose them, one after another, each with its progress, a check mark or the reason it failed, and Retry. Set the destination first. Closing the form does not stop an upload. Files dropped on the terminal go to the destination set last in that tab (`/tmp` at first). A file over the limit is refused with its size, the limit and what to do.

### Fixed

- Help tips of a field no longer open by themselves when you come back to the browser window or drag a file into it.
- **Terminal upload:** a file over about 32 KiB could arrive cut off while k9w reported success (for example a zip that `unzip` refuses with "End-of-central-directory signature not found"). k9w now keeps the stream open until the container has written every byte, and reports success only when the file there has its full size. Upload again any file sent with an earlier version, or compare its checksum.

## [0.19.3] - 2026-12-23

### Changed

- **Right-sizing:** when the Prometheus answers but holds no container metrics, or none with the labels k9w needs, the page says so, with the way to fix it, instead of "collecting data (0h of 24h)" and "0h of 30d". The Volumes tab does the same for volume statistics, and the assistant's right-sizing tool reports it.
- **Metrics source test:** the result names each missing kind of metrics, what stays empty without it and what to scrape, one per line.

### Fixed

- **Backup:** a request to the object storage is sent again when the storage closed the idle connection just as it went out. A restore could stop with "failed writing safety backup" (nothing was written).

## [0.19.2] - 2026-12-23

### Changed

- **Terminal upload:** the directory comes first, above the file, and is ready to type in when the form opens.
- **Assistant:** when an answer ends with a question, the choices open as a menu to pick from instead of plain text (one more, short model call).
- **Assistant:** stricter rules on facts: it must not state versions, release changes or Helm keys it did not read in the cluster, and must call a cause it did not verify a possible cause.

### Fixed

- **Traffic map (OBI):** the OBI pods crashed on kernels such as 6.8 (Ubuntu 24.04) with "unknown func bpf_trace_printk#6". The chart now grants `CAP_PERFMON`. This lets the pod load eBPF programs that read kernel memory; see the security notes.
- **Assistant:** the text of a read starts in the same column as the "└" line below it, and that line no longer repeats a word ("events events in ...").

## [0.19.1] - 2026-12-23

### Changed

- **Assistant:** the conversation lists say how long conversations are kept: the 10 most recently used ones per account (all clusters together), each for 7 days after its last use. The limits themselves did not change. `/export` saves a conversation as a file.
- **Documentation:** the wiki and k9w.dev have a page for the traffic map (setup, keys, who sees what, troubleshooting).

### Fixed

- **Assistant:** a conversation not used for 30 minutes could not be opened or continued ("That conversation no longer exists") although it is kept for 7 days. When the stored conversations cannot be read for a moment, the assistant now says so instead of taking the conversation off the list.

## [0.19.0] - 2026-12-23

### Added

- **Statistics per user.** Admin > Statistics has two more tabs. Users lists what each account used and was refused, with a page per user (charts and a timeline). Refused lists every refusal with its filters; a super-admin reads the refused question and can delete a user's records. Each tab and user has its own address.
- **Traffic map.** `:traffic` (`:tm`) shows which workloads of all namespaces, or of one, call which, as a table or a graph, with requests per second, failures and latency per arrow, a trend you can point at for the time and values, and the callers and callees around one workload. The graph has one panel per namespace: drag panels and the cards in them, hide namespaces and show them again with one click, and save the graph as an image. Click a card for its details beside the graph (failed calls, callers, callees, links to its pods and logs) and to ask the assistant about it. It can also group by role (callers, entry, services, data, dependencies, platform). It shows which have pods that are not ready and which fail their callers, and lights up the arrows of the card you point at. k9w reads it from metrics your Prometheus or VictoriaMetrics already holds: the OpenTelemetry Collector service graph, OBI network flows, or both. Off by default; a super-admin turns it on per cluster in Admin > Clusters > Edit > General, or for every cluster with `--traffic-map` / `trafficMap.enabled`. Everyone sees only the namespaces they can list; other peers appear as "other namespaces" without a name.
- **Callers in Delete and Scale to 0.** With the traffic map on, both dialogs list the workloads that called the target in the last 24 hours.
- **Helm: optional OBI.** `trafficMap.obi.enabled` installs OpenTelemetry eBPF Instrumentation, which serves the bytes between workloads to Prometheus. Off by default, not privileged.
- **API:** `GET /api/admin/stats/users`, `/users/{user}` and `/events`, `DELETE /api/admin/stats/events/{user}`; audit actions `ai_questions_read` and `ai_questions_delete`. A cluster admin sees its own clusters, never a question.
- Collector set-up for the traffic map in `docs/deploy.md`; audit action `traffic_map_switch`.
- **Question log.** Admin > AI > Guardrails has a **Question log** setting (`questionLog` in `ai.config`): keep the questions the assistant refused (the default), all questions, or none. While it is on, the assistant and Profile > AI tell people that administrators can read them. A message from a chat is recorded with the paired k9w account and the chat user, also in groups.
- **New state Secrets** `k9w-user-stats` and `k9w-events-0` … `7`: upgrade the chart with the image. Backups always hold the statistics per user; the event log only with the stored AI conversations.

### Changed

- The `?` help is loaded when it is first opened, so the first page load is smaller.
- **User guide:** new pages for alerts (`:alerts`, silences), the chat bot, and the alert settings of a cluster; the settings of Admin > Server and the per-cluster feature switches are explained; terminal tabs, file limits, the graph keys of the traffic map and installing k9w as an app are covered.

### Fixed

- **Shell:** a command typed right after a step-up opened the shell could be lost in BusyBox containers.

## [0.18.0] - 2026-12-22

### Added

- **Alerts: resolved messages are optional.** Admin > Clusters > Edit > Alerts > Limits has a **Resolved messages** switch per cluster, and Helm has `alerts.sendResolved` (`--alerts-send-resolved`) to turn them on for every cluster. `sendResolved` in `alerts.telegram.clusters.<id>` or `alerts.mattermostCompatible.clusters.<id>` sets it for that channel alone.

### Changed

- **Alerts: Telegram and Mattermost-compatible channels no longer get a message when an alert resolves**, unless you turn **Resolved messages** on. This also applies to existing installs. Webhooks keep their own `send_resolved`.
- **Phone layout:** the logo stays to the right of the cluster details, with the cluster label, the session countdown and `logout` under it. The diagnostic line is hidden.

### Fixed

- While a view loads, its title and placeholder no longer show through the previous screen.
- **Shell:** the first command typed right after a shell opened could vanish without output in containers with BusyBox `ash`, such as Alpine. The terminal changed height when the shell became ready, and `ash` drops the line being typed when that happens. The wait now shows in the shell's title bar, so the height stays the same.

## [0.17.0] - 2026-12-21

### Added

- **Log export:** a download button in the logs view saves the shown lines or the whole log of a container (up to 100 MB). Change **From** / **To** to save only that window of time, checked against what the cluster still keeps. `S` downloads the whole log.
- **AI assistant:** every code block has a `copy` button.
- **Admin > AI:** an info tip on **Per group** and **Per user** explains which limit applies.

### Changed

- **Phone layout:** the logo, the session countdown and `logout` stay in view, and the bottom button row scrolls sideways.

### Fixed

- Scrollbars are square again in Chrome instead of the system ones.
- Admin > Clusters: on the selected row, the mark colour covers only its label, not the whole column.
- The logo shows again on screens 701 to 1000 pixels wide.

## [0.16.6] - 2026-12-20

### Changed

- **Edit cluster tabs:** the tabs of Admin > Clusters > Edit are now two rows of equal cells.

## [0.16.5] - 2026-12-19

### Added

- **Cluster-labeled PWA install name:** `/site.webmanifest` and the authenticated `/api/manifest.webmanifest?cluster=<id>` endpoint now format `name` and `short_name` as `k9w - <label>` (or `k9w` when no cluster label is set), while the header dynamically updates `<link rel="manifest">` and `<meta name="apple-mobile-web-app-title">` when switching clusters or editing labels.

## [0.16.4] - 2026-12-19

### Added

- **Browser PWA installability:** added a lightweight, zero-cache service worker (`sw.js`, showing an offline retry page on failed navigations without caching API responses, WebSockets, or Secrets), `crossorigin="use-credentials"` on the Web App Manifest, mobile standalone meta tags, and explicit `worker-src 'self'` / `manifest-src 'self'` CSP directives so browsers on mobile and desktop offer native app installation over HTTPS.

## [0.16.3] - 2026-12-19

### Changed

- Terminal tabs are more compact and show only open sessions. Reloading clears the tab bar. Reopening split view resets the panes to equal widths.
- Success and information messages now appear alongside warnings and errors as floating notifications above the footer.
- The cluster list keeps the selected mark in its configured colour and shows the Alerts switch as `on` or `off`.

## [0.16.2] - 2026-12-18

### Changed

- **Terminal tabs & file transfer:** restyled the terminal tab bar to match Teleport's seamless top-tab look; switched Upload and Download from centered modals to non-blocking popovers anchored under the toolbar buttons (staying open on unfocus until closed, with a drag-and-drop dropzone and pulse highlight for Upload and a `/host` path hint for node debug); raised the configurable `terminal-file-max-bytes` (`terminal.fileMaxBytes`) ceiling from 100 MiB to 1 GiB (default stays 20 MiB); shortened the node debug tip to a single line; auto-close ended terminal tabs with a single bottom toast notification.
- **Loading states & header status:** centered `Reading the cluster…` and table/view waiting states in the middle of the frame with 6 larger animated skeleton bars; moved `API server slow` under the `k9w` logo in a distinct purple badge alongside CPU/memory alerts.
- **Edit cluster modal & settings:** removed `not-allowed` cursors on disabled controls across the app; added tree branch connectors (`└─`) for nested settings such as Debug; added theme-aware YAML syntax highlighting to Alerts > Sources configuration snippets; turned Alerts > Channels into a summary overview table linking to each channel; fixed scrolling inside the Alerts split pane so `<Add channel>` is never clipped.

### Fixed

- **Split terminal resize prompt spam:** skipped live `fit()` while dragging a split divider and debounced window resizes so shells no longer reprint prompts on every drag frame.

## [0.16.1] - 2026-12-18

### Changed

- **New terminal picker (`+` / `Alt-t`):** now displays clusters, namespaces, pods and nodes as a collapsible tree (collapsed by default) and separates `<Shell in a pod>`, `<Debug a pod>`, and `<Debug a node>` (marked OTP) into three distinct modes. Clicking a pod in Shell mode expands and lists its containers directly inside the tree; searching auto-expands matching clusters and namespaces.
- **Terminal tabs and split view:** refreshed tab bar styling with softer active tab highlights and crisp SVG icons for Upload, Download, and Split; added a draggable divider (`Splitter`) between split panes (double-click resets to 50/50); added a live braille spinner and elapsed timer to the `Starting shell…` banner.
- **Edit cluster modal:** widened modal (`min(1180px, 96vw)`), increased top-tab and sub-sidebar spacing, and framed the split tabs (General, Alerts) into two bordered panes matching the Admin console.

## [0.16.0] - 2026-12-18

### Added

- **Alertmanager API v2:** `GET /alertmanager/<cluster>/api/v2/status|receivers|alerts|alerts/groups|silences|silence/<id>`, `POST …/silences` and `DELETE …/silence/<id>` on the web port, with Alertmanager's bodies, query parameters and errors, so `amtool`, Grafana's Alertmanager data source and Karma work against k9w. Callers are a signed-in user (the alerts and silences of the namespaces they may read; alerts without a `namespace` label, `status` and `receivers` for cluster admins and up) or a `read` or `silence` token of the cluster. An editor may silence only with an equality on a `namespace` they may edit; other silences need a cluster admin or a `silence` token, which acts as one. `createdBy` is forced to the account or `token:<name>`, and every change is audited as `alert_silence`. `ingress.alertsReceiver` no longer makes a second Ingress: `ingress.alertsReceiver.enabled` (`--alerts-ingest-on-main`) serves the two ingest routes on the web port too, so one Ingress carries the receiver and the API v2. See [deploy.md](docs/deploy.md#alertmanager-api-v2-amtool-grafana-karma).
- **Alerts pull:** for a cluster whose Prometheus cannot reach k9w, a super-admin switches on `PUT /api/admin/clusters/<id>/alerts/pull` and k9w reads `/api/v1/alerts` of the cluster's metrics source every 30 seconds (Prometheus, or vmalert behind VictoriaMetrics), with the same URL, authentication, service proxy and label filter as the other metrics reads. Only firing alerts are taken; an alert missing from two reads resolves. `GET` of the same route shows the last success and error. See `docs/deploy.md`.
- **Alertmanager in the cluster settings (Admin > Clusters > Edit > Alerts):** new sections **Sources** (receiver status, copyable snippets with the real URL for Prometheus, kube-prometheus-stack, vmalert, a VMAlert resource and `amtool`, and the tokens table with Create, Rotate and Revoke; the secret is shown once; super-admin with a step-up), **Routing** (the Alertmanager route tree, receivers, inhibit rules and time intervals as a form or as YAML, with Import, Export, one Save and Discard with the other settings, the line of a server error, fields locked by Helm shown disabled, and a **Test labels** probe), **Silences** (list, New, Expire, through the API v2) and **History** (the last 7 days with filters). Each rule has a **Severity** select. Parts need the config and history routes of the server and say so when it has none.
- **`:alerts` view:** the alerts of the cluster from the Alertmanager API v2, as alerts or groups (`m`), with state, severity, name, namespace, object, summary, age and source; `/` filters text, `v` and `t` cycle severity and state; Enter or `d` shows the details, `s` silences with the namespace matcher pinned, `a` asks the assistant, `o` opens the object, and `r` reads again (it also refreshes every 20 s).
- **Alerts from Prometheus and vmalert (receiver):** k9w accepts `POST /alertmanager/<cluster>/api/v2/alerts` (what Prometheus 2.x and 3.x and vmalert send) and `POST /alertmanager/<cluster>/webhook` (an Alertmanager `webhook_config` body) on its own listener (`--alerts-listen`, `alerts.receiver.enabled`, port `9094`, no session or UI), answering like Alertmanager. Each cluster has up to 10 tokens of kind `ingest` (bearer or basic auth, shown once, only the SHA-256 kept, rotated and revoked by a super-admin with a step-up, audited as `alertmanager_token`), managed with `GET/POST /api/admin/clusters/{id}/alerts/tokens`, `DELETE …/tokens/{tokenId}` and `GET …/alerts/receiver` (status: received and dropped per minute by reason, active alerts, last error, last use of each token). Limits: 1 MiB per body, 1000 alerts per request, 40 labels, clipped values, 20 requests a second per token, 2000 active external alerts per cluster; a missing `endsAt` is now plus 5 minutes, one in the past resolves the alert. Any replica accepts; the alerts and the hashed tokens are written every 5 seconds and only on change to the new Secret `k9w-alertmanager`. The chart adds the container and Service port, a NetworkPolicy rule from the namespaces labelled `k9w.io/alerts-sender=true` (or `alerts.receiver.from`) and an optional `ingress.alertsReceiver`. The alerts received go through the same routing, silences and channels as k9w's own alerts. See [deploy.md](docs/deploy.md#alerts-from-prometheus-and-vmalert).
- **Alert routing per cluster:** a cluster admin or super-admin can give a cluster an Alertmanager configuration (`route` with nested routes, `continue`, `group_by`, `group_wait`, `group_interval`, `repeat_interval`, active and mute time intervals; `receivers` with `webhook_configs`; `inhibit_rules`; `time_intervals`; `global.resolve_timeout`; at most 64 KiB) and bind each receiver to k9w channels, with an optional message template (title and text, Alertmanager template data and functions; cut at 4096 characters for Telegram and 16 000 for Mattermost-compatible, 2 seconds at most, the default message and an error in the status when it fails). Routes: `GET/PUT/DELETE /api/admin/clusters/{id}/alerts/config` (errors give the YAML line), `POST …/alerts/config/test` (where labels go, and whether they are silenced or inhibited now) and `GET …/alerts/history` (7 days, at most 2000 events per cluster). Webhook URLs are checked like the other outbound addresses when saved and when called; the chart egress is `networkPolicy.alertWebhooks`. In Helm, `alerts.clusters.<id>.config` sets some top-level sections and `alerts.clusters.<id>.bindings` the channels of the receivers; what it sets is locked in the console, the rest stays editable. Saving is audited as `alertmanager_config` with the receivers, webhook hosts and channels. Without one, k9w generates the configuration from the settings, with default inhibit rules (an unreachable cluster mutes its other alerts, a node that is not ready mutes its pods' alerts, critical mutes warning of the same alert, kube-prometheus alerts mute k9w's alert on the same object). Backups include each cluster's configuration and silences.
- **Rule "Alert source silent"** (`alert-source-silent`, off by default): fires when a cluster received external alerts in the last day and then nothing for 15 minutes (5 to 1440).
- **Alertmanager end-to-end tests** run on request with `hack/e2e/run.sh alertmanager`. They cover Prometheus, vmalert, VictoriaMetrics, amtool, Grafana, Karma, webhook delivery, inhibition and namespace permissions.

### Changed

- **Alerts run on the Alertmanager engine:** routing, silences, the notification log, inhibition and time intervals use upstream Alertmanager packages. Delivery follows Alertmanager grouping and timing. Mutes are stored as silences and move over by themselves on upgrade; nothing already sent is sent again. A rule can set an optional `severity` (`critical`, `warning` or `info`). A replica of an older release refuses the newer alerts store, so upgrade every replica together.
- **Alert timing follows Alertmanager:** a new group of alerts is sent after `group_wait` (30 seconds by default, was 2 minutes), or at once when its alerts started longer ago; an alert that joins a group already sent, and a resolution, wait for the group's next flush (`group_interval`, 5 minutes); a reminder repeats the whole group `repeat_interval` after the group's last message, not each alert on its own. Pod alerts carry a `node` label and Job alerts a `job_name` label (was `job`). Silences and the notification log move from the Secret `k9w-alerts` to `k9w-alertmanager` on the first start.

- **Containers: wider IMAGE column:** image columns (IMAGE, IMAGES) now grow to 96 characters instead of 48, so a long registry path keeps the image name and tag in view; a longer reference still ends in an ellipsis and shows in full on hover.
- **Containers: shorter row menu:** `Enter` and `l` (both open the container's logs) share one **Logs** row showing `<enter> <l>`, and the list no longer offers **Logs (all containers)** / `Shift-l`: the logs of all containers stay on the pod, in pod lists and in the logs container picker. Any row menu now shows two actions with the same label as one row with both keys.

### Fixed

- **Pulled alerts across replicas:** every replica serves the leader’s pulled alerts in Alertmanager API v2 and `:alerts`, and can read the pull status.
- **Alert history paging:** older pages include events with the same timestamp as the previous page’s last event.
- **Webhook-only receivers** now deliver alerts and security events without a linked chat channel. Built-in alerts send resolutions when configured, and can fire again after resolving.
- **Routing audit entries** now list multiple receivers correctly. A semicolon between receivers previously caused the audit log to replace the detail with `<invalid>`.
- **Stale `AGE` and `LAST SEEN` on shared watches and metrics updates:** cached table snapshots (second tab, drill-down views sharing a watch, reconnects within the linger window, paced replay) and periodic CPU/memory/volume column updates no longer reset live row ages back to the text from when the hub first received the row. The server now sends each aged row's elapsed time (`ageMs`, plus frame backlog wait on held frames), and the client shifts live age ticking and sorting by it.

## [0.15.0] - 2026-12-17

### Added

- **Terminal tabs:** every shell and debug session (pod, copy pod, node) is now a tab of a terminal area (`:term`) that keeps running when you leave it, on any cluster. `s` and `Shift-d` open a new tab; `alt-1`-`alt-9`, `alt-←`/`alt-→` or a click switch, `alt-t` (or `+`) picks a pod or node on any cluster you can see, `alt-w` closes (asking first while the session runs), and `alt-\` splits two tabs side by side (`alt-Tab` or `alt-o` moves between them). A tab shows its target, the cluster's label and colour, and whether it is live, starting or ended; an ended tab keeps its scrollback, and why it ended shows in the flash. The header shows `⌨ N terminals` and leads back. `⬆`/`⬇` upload a file into the container (file picker or drag and drop, `/tmp` by default) and download one by path, with progress, up to `terminal.fileMaxBytes` (default 20 MiB). At most `terminal.maxSessions` (default 8) run at once. After a reload the tabs come back closed and open only on request; the browser keeps only the list of targets per user, never a token or output.

### Changed

- **Cluster colours:** the label colour no longer follows the theme's ANSI palette (some themes painted `blue` orange); each colour is a fixed hue on every theme, and there are more: red, orange, yellow, lime, green, teal, cyan, blue, indigo, purple, magenta, pink, brown, gray.
- **Browser tab title:** now `<label> · k9w`, label first so it shows in a narrow tab.
- **Chat assistant and Secrets:** when asked for a Secret, the answer gives ready `/secret <namespace>/<name>` commands with the real names read from the workload, never a placeholder.
- **Telegram: edited `/secret`:** editing a `/secret` command in the private chat (to fix a typo) runs it again.
- **Telegram chat ID is tested before Save:** a typed chat ID gets a **Test** button that asks Telegram whether the bot is in that chat and shows the checklist for it, and Save refuses a chat ID the bot is not in (left, removed or not found) instead of saving it as linked.
- **AI tool calls per turn:** the default rises from 25 to 40, so a chat question about several workloads is investigated to the end.
- **Clusters: past errors fade out:** once a cluster answers again, its last error (LAST ERROR column and the detail line) is hidden 10 minutes after it happened; a cluster still failing keeps showing it.
- **No more `<Override in console>`: the lock is per field.** The unlock button (key `o`) and the block-level lock of v0.14.0 are gone. A field the deployment sets (Helm values; outside a cluster a flag, the environment or the `--ai-config` / `--metrics-config` file) is disabled, with its `Helm` badge and the `helm upgrade --set` hint, and the server refuses to change it (`409 helm_managed`); a field it does not set edits directly and is saved as a console value. In **Admin > AI** this is per configuration field (`fileFields` in `GET /api/admin/ai`), so the limits, own-key limits, per-group and per-user limits and guardrails edit when `ai.config` only sets providers and models; Admin > Server / Security / Backup rows carry `deploymentSet` in `GET /api/admin/settings`. A Helm value equal to k9w's default counts as not set. Helm-set switches (`feature-ai` from `ai.enabled`, `features.*`, the Alerts and Right-sizing switches, per-cluster debug) are disabled too, so they can no longer be switched live from the console. Console values saved on such fields by an earlier release keep applying (badge `override`) and can still be reset.
- **Edit cluster: section sidebar in long tabs:** the **General** and **Alerts** tabs of **Admin > Clusters > Edit** get a sidebar on the left with one entry per section (on Alerts one per channel); the tab shows the selected section only. Save, Discard and the change count stay global; an entry marks unsaved changes (`*`) or an error (`!`), and a failed Save jumps to the first section with an error. In the sidebar `j`/`k`/`↑`/`↓` move, `g`/`G` go to the first/last entry and `Enter`/`→`/`Tab` go into the section; `1`–`n` and `[`/`]` still switch tabs, `m` opens General on **Label & colour**, and each tab remembers its last section while the modal is open.

### Fixed

- **Link code for a Helm Telegram channel:** a channel whose token comes from Helm (no chat ID) failed with `400 unknown channel` once another channel had been saved in the console.
- **Several bots in one group:** a bot no longer answers "Invalid link code" to a live code meant for another bot of the same k9w.

## [0.14.1] - 2026-12-16

### Added

- **Helm `hostAliases`:** extra `/etc/hosts` entries in the k9w pod (`hostAliases: [{ip: 10.0.6.54, hostnames: [vm.internal]}]`), for a remote cluster's API server, a metrics source, S3 or a chat API reached by a name without DNS. Validated by the chart schema (`ip` and at least one hostname).

## [0.14.0] - 2026-12-16

### Added

- **Telegram: Add to Telegram group (one-tap linking):** after **Link code** in **Admin > Clusters > Edit > Alerts**, a Telegram channel offers **Add to Telegram group ↗** (`https://t.me/<bot>?startgroup=<code>&admin=delete_messages`). Telegram lets you pick a group and adds the bot as a group admin (so privacy mode no longer hides `/ask @<bot> …`; *Delete messages* is the one right k9w uses, to remove a sign-in code posted in the group), and the bot links the group from the `/start@<bot> <code>` it receives there, exactly like `/link <code>` (same code, expiry, tries, audit with `via=startgroup`, and reply). `/link <code>` stays as the fallback. Hidden when the chat ID comes from Helm.
- **Telegram: Groups this bot sees:** k9w remembers the latest 20 groups each bot token got any update from (title, type, last message, group migrations) with the bot's polling state, and **Admin > Clusters > Edit > Alerts** lists them under **Group / chat** with the bot's status in each (admin / member / not in group, from `getChatMember`, cached a minute) and a **Use** button that fills the chat ID (still needs Save). Super-admin only (`GET /api/admin/clusters/{id}/alerts/channels/{cid}/telegram-chats`).
- **Telegram: chat status checklist** under **Group / chat**: token valid · bot is in the group · bot is admin or privacy mode off · chat ID seen · last message received, with `?` (never `✗`) for anything k9w cannot tell yet.

### Changed

- **Telegram: Helm `chatId` after a group became a supergroup:** a console-linked channel still follows the group to its new chat ID; when the chat ID comes from Helm, k9w now logs a warning with both IDs, shows the new ID and a copyable `helm upgrade <release> <chart> -n <namespace> --reuse-values --set alerts.telegram.clusters.<id>.chatId=<new>` line on the channel (`migratedTo` in the view), and answers a message in the new supergroup with that explanation (rate-limited like "Chat not linked") instead of "Chat not linked". Both of Telegram's service messages (`migrate_to_chat_id` and `migrate_from_chat_id`) are handled.
- **Telegram: clearer "Chat not linked":** the answer names the chat (`This chat <title> (<id>) is not linked to k9w.`) and has the **Open k9w Admin** button.
- **Telegram privacy hint says why:** the hint in a multi-bot group explains why Telegram sent the message to this bot (it was the last bot to speak there, or the message replies to it) instead of to the bot named.
- **Clearer proxy errors in the web console:** a 502, 503 or 504 without k9w's JSON error body now reads "k9w server not reachable through the proxy (HTTP 502)" instead of a bare "HTTP 502".
- **Docs and chart:** the Chat alerts setup page covers Add to Telegram group, Groups this bot sees, and group migrations; the `chatId` comment in `values.yaml` recommends console linking because a Helm `chatId` does not follow a group migration.

- **Explicit `<Override in console>` for Helm defaults:** a value the console may override but that currently comes from Helm (badge `Helm`; outside a cluster `file`, `flag` or `env`) is now read-only until you press `<Override in console>` (key `o`) next to its badge. The fields keep showing the value (text stays selectable); the button unlocks them and shows a warning that, after Save, future `helm upgrade` changes to the named Helm key no longer apply until **Reset to Helm** (outside a cluster **Reset to file** or removing the web value). Discard (`d`), the warning's `<Cancel>` or closing without saving locks them again; a saved override keeps the `override` badge and Reset button and edits as before. Covers **Admin > Clusters > Edit** (**Metrics source**, **Debug**, **General > Right-sizing**, the primary cluster's **Alerts** switch), every **Admin > Server / Security** row from Helm, and **Admin > AI** (the `feature-ai` switch, and the whole configuration while it is `ai.config` without console overrides; saving still stores only the changed fields). Locked `🔒 Helm` values are unchanged. The Alerts switch now shows `default` (not `Helm`) when the deployment leaves alerts off, like Right-sizing.
- **Browser tab title:** the tab reads `k9w · <label>` when the selected cluster has a label, so a production tab is told apart from the lab.
- **Delete key deletes too:** wherever `ctrl-d` deletes (resources, bookmarks, users, clusters, Admin > AI rows), the `Delete` key opens the same confirmation, because a browser or an extension can take `ctrl-d` before the page sees it.

## [0.13.0] - 2026-12-16

### Added

- **Helm `rbac.accessNamespaces: all-existing`:** `rbac.accessNamespaces` now accepts the string `"all-existing"` (alone or inside the list) to use Helm `lookup` at install/upgrade time and grant `k9w:ns:<ns>:<viewer|editor|admin>` impersonation for every existing namespace except `kube-system`, `kube-public`, `kube-node-lease`, and the release namespace (never a wildcard; new namespaces require `helm upgrade`, and `lookup` returns nothing in `helm template` / client-side `--dry-run`).
- **Config-source hardening (Helm vs Admin Console):**
  - **AI per-field overrides & key-preserving Reset:** saving in **Admin > AI** now stores only fields changed from Helm `ai.config` (`_partial: true`) so untouched Helm fields keep flowing through on `helm upgrade`; Reset (`DELETE /api/admin/ai/config`) preserves console shared and personal API keys unless `?resetKeys=true` is explicitly requested.
  - **Shadowed console state warnings & Clear:** declarative clusters (`shadowedConsoleState`) and Helm-locked alert channel fields (`shadowedFields`) flag stale console data instead of silently letting it resurface or auto-deleting it, with explicit Clear actions (`DELETE /api/admin/clusters/{id}/shadowed`, `DELETE /api/admin/clusters/{id}/alerts/channels/{cid}/shadowed`).
  - **Per-cluster Debug Reset:** `DELETE /api/admin/clusters/{id}/debug` and **Reset to deployment** in **Admin > Clusters > Edit > Debug** clear per-cluster debug overrides back to Helm defaults; saving values equal to deployment defaults also auto-clears the override.
  - **Missing Helm RBAC/NetworkPolicy warnings:** API and UI warn when console overrides enable `features.debug`, `rightsizing.enabled` (without Prometheus), or `alerts.enabled` without the corresponding Helm RBAC/NetworkPolicy.
  - **Backups include history & right-sizing:** `k9w-history-0..7` (including the **Record Secret history** switch) and `k9w-rightsizing` are now verified, exported, and restored with backups.
- **Unified configuration-source visual language (`<SourceBadge />`) across Admin screens:** introduced one shared five-state `<SourceBadge />` component (`🔒 Helm` / `Helm` / `override` / `console` / `default`, with local-mode equivalents `🔒 flag` / `file` / `web`) with an `ⓘ` hover tip across **Admin > Server**, **Admin > AI**, and **Admin > Clusters > Edit** (**General**, **Metrics source**, **Debug**, and **Alerts** including Helm-locked Mattermost fields). `GET /api/admin/settings` now emits `source: "helm"` for Helm-configured settings in-cluster.
- **Per-channel admin unpair (`DELETE /api/admin/users/{name}/mattermost`):** **Admin > Users** now shows Telegram and Mattermost pairings separately under **Chat apps** with dedicated `unpair Telegram` (`c`) and `unpair Mattermost` (`m`) actions, and `DELETE /api/admin/users/{name}/telegram` only unpairs Telegram without disconnecting Mattermost.
- **`:chat` command alias** alongside `:telegram` and `:tg` for opening **Profile > Chat apps**.
- **Staged `<Reset to Helm>` in Admin > Clusters > Edit > Debug** (and unified neutral `<Reset to Helm>` / `<Reset to file>` styling, pending chips, and pre-save Helm-override notices across **AI**, **Metrics**, **Debug**, and **Right-sizing**).
- **Live per-namespace access check in Admin > Clusters > Edit > Access:** new admin-only `GET /api/admin/clusters/<id>/access/check` endpoint (cached 2 minutes per cluster, `?refresh=1` bypass, bounded to 5 s per check, 8 concurrent checks, 15 s total) impersonates each saved namespace-scoped `k9w:ns:<ns>:<role>` group and runs baseline `SelfSubjectAccessReview` probes (`viewer`: list pods; `editor`: also patch deployments; `admin`: also create rolebindings) without needing extra ServiceAccount RBAC. In **Admin > Clusters > Edit > Access**, namespace chips render non-blockingly and fill in `✓` ready, `⚠` not allowed by Helm `rbac.accessNamespaces` (with snippet on in-cluster primary) or missing RoleBinding (with `rbac.accessBindings: true` / `y` guidance), or `?` unknown with message, running on tab open, after Save, and via `<Recheck>` (`r`) on both primary and remote clusters.
- **Per-namespace impersonation hints & `rbac.accessBindings`:** the Helm chart now passes `rbac.accessNamespaces` to k9w as `K9W_ACCESS_NAMESPACES` (`--access-namespaces`). When the API server refuses impersonating a `k9w:ns:<ns>:<role>` group with `403`, REST and WebSocket error responses return `impersonation_not_allowed` (with `group`, `namespace`, and `role`), and the inline view problem panel explains the failure in plain text — showing a copyable `rbac.accessNamespaces` Helm snippet and RoleBindings reminder for users who can administer the cluster, or directing other users to ask a k9w admin. In **Admin > Clusters > Access**, namespace-scoped rows on an in-cluster primary cluster now show a non-blocking warning with the combined Helm snippet for any missing namespaces (never warning for remote clusters or when the list is unknown). Optional Helm value `rbac.accessBindings` (default `false`) creates viewer (`<cluster>-view`) and editor (`<cluster>-view` + `<cluster>-edit`) RoleBindings in each `rbac.accessNamespaces` namespace (refusing the release namespace; `k9w:ns:<ns>:admin` stays out of chart bindings).
- **Telegram multi-bot groups:** recognise bot mentions in any form (`/ask@<bot> …`, `/ask @<bot> …` with any spaces, `/ask … @<bot>`, `@<bot> …`, case-insensitive, trailing `,.:;!?` stripped) so only named bots answer while others stay quiet. When bots can read all group messages (group admin or privacy mode off — the recommended setup), k9w tracks the last bot users addressed per chat (persisted for 24 h across restarts) so an unnamed `/ask` (with or without a question) is answered only by that bot (fresh group: the bot administrator with the lowest Telegram user ID). When a privacy-mode non-admin bot receives a message naming only another bot, it replies (at most once a minute per group) advising either making each k9w bot a group admin or writing `/ask@<bot> …` with no space. `/help` shows `/ask@<bot>` examples (and a group-admin / no-space tip when privacy mode is on), and **Admin > Clusters > Edit > Alerts** exposes `can_read_all_group_messages` with an `ⓘ` tip and a visible non-error info hint when privacy mode is on.
- **Telegram multi-bot k9w redirect and safer routing:** replying to another k9w bot's message while naming a different k9w bot (`/ask`, `/new` with a question, or plain `@mention`) now replies with a short redirect to `/ask@<owner> …` instead of calling the AI on the wrong cluster. Replies to non-k9w bots (such as Alertmanager or Grafana) continue to use the replied message as context, do not hijack last-addressed routing, and exclude those non-k9w bots from the lowest-ID bot-admin fallback (persisted for 24 h).

### Changed

- **Helm-restricted namespace picker in Admin > Clusters > Edit > Access (and AccessDialog):** on an in-cluster primary cluster with a known `rbac.accessNamespaces` list (`K9W_ACCESS_NAMESPACES`), the namespace picker for namespace-scoped rows now offers only namespaces in `rbac.accessNamespaces` (intersected with live namespaces, showing listed-but-missing ones greyed with `does not exist`). Typing an unlisted namespace shows an inline note with a copyable `helm upgrade` YAML snippet (merging the current list and typed namespace) and `rbac.accessBindings: true` guidance instead of adding it; when the list is empty, namespace-scoped rows cannot be added (disabled with that note) while all-namespaces rows stay available. Existing rows whose namespace was later removed from Helm stay intact with `⚠` and are preserved on save; the server rejects saving new namespace-scoped rows outside the known list with `400 namespace_not_in_helm` (naming `rbac.accessNamespaces`). Remote clusters, shared-identity clusters, and installs with an unknown list remain unrestricted.

### Fixed

- **Config-source safety fixes:**
  - `runtimesettings.Update` preserves untouched non-live, unknown, and cross-validation-conflicted keys in `k9w-settings` (surfacing conflicts as diagnostic `warnings`), and fails loudly (`settings_corrupt`) on decode errors without wiping `k9w-settings`.
  - Shrinking Helm `auth.groups` keeps existing cluster access rows intact in `k9w-clusters` (never stripped on save, marked stale `!` / `staleGroups` in **Admin > Clusters > Edit > Access**); AI config surfaces `staleGroups` and fails closed on invalid/unreadable overrides instead of silently falling back to Helm `ai.config`.
  - Per-cluster console metrics overrides no longer force Helm `allowRawPromQL` to `false`, and unreadable console metrics overrides fail closed and surface their error instead of silently falling back to the Helm source.
  - Removing Helm alert config prunes empty primary channel stubs on reload (no ghost channel row); console-linked Mattermost `channelId` is bound to `apiUrl` (`channelBoundUrl`) so changing `apiUrl` in Helm does not cross-wire into an old channel; legacy `PUT /api/admin/rightsizing/enabled` clears its override when matching the Helm default, and legacy Mattermost `delivery` warns when ignored after console channels are initialized.
- **Mattermost channel link command:** **Admin > Clusters > Edit > Alerts** now instructs sending `@<botname> link <CODE>` (with a Copy button and channel-membership note) instead of bare `link <CODE>` which the bot drops.
- **Chat wording & bot parity:** made `TgSecretScreen` and `privateUnavailableHTML` provider-neutral; updated Mattermost pairing hints to cite `:chat` instead of `:telegram`; split `chatOffHTML` to distinguish global `feature-ai` off, cluster AI off, Mattermost channel off, and Telegram group off; added `mute` to Mattermost channel help, passkey explanation to `mmNoTOTPText`, and manual-delete warnings when Mattermost `deletePost` fails on leaked `pair`/TOTP messages; scoped Telegram `setMyCommands` separately for `all_group_chats` (excluding `/pair`, `/lock`, `/unpair`, `/secret`) and `all_private_chats` (excluding `/link`); and passed `botSelf` to Telegram's post-link confirmation reply.
- **Admin console UX & keyboard parity:** fixed **Admin > AI** Save/Discard remaining disabled when only a shared API key is typed, stopped expanding a disabled AI form before `feature-ai` is saved, added `changedItems` jump pills and concrete deleted-key counts in AI Reset confirmation; fixed **Admin > Server** `LeaveDialog` Save bypassing validation, collapsed redundant `↺`/`×` row icons in-cluster, and added Helm RBAC/NetworkPolicy warnings when toggling default-off `feature-debug`, Right-sizing, or Alerts live; replaced `(y on the cluster row)` in **Clusters > Edit > Access** with an inline `<Open RBAC YAML>` button and stopped recommending `rbac.accessBindings: true` for `admin`-only bindings; prevented `<form onSubmit>` from committing all dirty tabs on Enter in **ClusterEditModal**, added active-tab Alerts/Debug shortcuts to `?` help, added `j`/`k` navigation to **DebugTab**, removed `tabindex="-1"` from `SaveBar` buttons, aligned Alerts Undo (`u`) vs Unlink (`U`), swapped `MutedSection` to themed `<Select>`, disabled child Secret-in-chat toggles when `Private Secret links` is off, fixed Mattermost Bot token `label[for]`/`input[id]`, updated **Backup** preview/export/docs copy, updated **Users** / **Statistics** Helm banners and jump links, and improved light/dark readability (`.set-bool-off`/`.al-badge-off` muted instead of error red, `.set-src-helm`/`.set-src-console`, `.al-code code` chip).
- **Helm install & upgrade UX:** moved `uninstall.keepData=false` into `⚠ WARNINGS` in `NOTES.txt`, added `kubectl port-forward` for localhost trials, differentiated install vs upgrade (`UPGRADE NOTES` via `.Release.IsInstall`), fixed stale Mattermost/navigation lines, added a Quick Start header and RBAC/NetworkPolicy caveats to `values.yaml`, and restructured `docs/deploy.md` into side-by-side Local trial vs Production Ingress install paths.
- Telegram `/ask@<bot>, <question>` (punctuation directly after `@<bot>`) is now recognised instead of ignored.
- A slow or unreachable Kubernetes API server no longer freezes k9w: removed locks held across network and state-store I/O, bounded all API server calls with timeouts (default `20s`) and request-cancellation propagation, kept `/api/me`, static assets, and session checks off blocking API calls, and eliminated WebSocket subscription head-of-line blocking on discovery. REST requests now return `504 apiserver_timeout` on timeouts and `503 apiserver_unavailable` when the API server is unreachable; WebSocket table subscriptions emit per-subscription `stale` frames with the same codes/reasons and keep retrying with backoff until recovery (ADR 0028).
- Web: a slow or hanging Kubernetes API server no longer freezes the UI. Every resource read now carries an `AbortController` (cancelled on navigation, cluster/namespace change, or unmount) and a 25 s client timeout, duplicate concurrent resource reads coalesce, background polls pause while the tab is hidden, and global commands (`:`, `:ctx`, `:admin`, `:profile`, `:overview`) stay responsive even while API discovery is pending.
- Web: per-view loading, slow-wait (`Waiting for the API server… (Ns)` after 3 s, with a non-blocking `API server slow` header hint), inline problem panels (`The API server did not answer in time.` / `The API server is unreachable.`) with `<Retry>` (and `r` where it does not clash), and a `stale · retrying` badge that keeps existing rows on screen and clears automatically when data recovers (supporting REST 504 `apiserver_timeout`, 503 `apiserver_unavailable`, and WebSocket per-subscription error frames without dropping subscriptions).
- Telegram `/ask` uses the text you quote, including with **Reply in another chat**, and explains how to share the text if the quote is missing.
- Web (detail, inspection, live ops & specialized views):
  - Helm release rollback confirmation now uses danger styling with initial focus on `<Cancel>`, and rolling back to the currently deployed (latest) revision is blocked with a warning.
  - Overview summary cards now lay out in `1, 2 / 3, 4` reading order with tighter `Namespaces` columns so `CPU` and `MEM` headers and values fit on 1024px–1280px screens without clipping.
  - Previous container logs hide dead `0`–`6` range hints and `Autoscroll`, and `LogsView` allows `Esc` to abort and go back while resolving a pod.
  - `Describe` and `YAML` views add `<c> Copy` and `<ctrl-s> Save` actions (disabled on revealed Secret/Helm values) to copy/save full virtualized documents; `Logs` now reads and persists the shared `Wrap` preference.
  - YAML editor (`Edit`) disables `<Apply & Back>` when there are no edits (skipping no-op writes on `Ctrl+S`/`:w`/`:wq`), and syncs Vim keybindings (`k9w.vim`) with the account under **Profile > Preferences**.
  - `XRay` disables column header click-sorting so clicking a header no longer inverts the tree hierarchy.
  - `Pulses` honours `restrictedNamespaces` in its namespace picker and exposes a clickable namespace scope in its frame title; `Can I` exposes a clickable namespace scope and omits `<0> all` from its header hints.
  - `Rollout history` wires double-click (`onActivate`) and displays the selected revision's full container images and change-cause in a persistent detail pane below the table.
- Web (AI assistant):
  - `Ctrl+C` now checks `window.getSelection()` in addition to textarea selection so copying selected text in an AI answer never closes the panel, stops streaming, or clears the draft.
  - Fixed the close button tooltip (replacing the invalid `(ctrl-q)` hint with `(a, or ctrl-c when idle)`) and added a clickable `<Send>` / `<Stop>` button in the input row.
  - History shows a loading state while fetching instead of flashing `"no conversations"`, full-screen sidebar surfaces load failures with a `retry` link, rows past 9 omit non-working `<10>`+ hotkey badges, `+ New` is disabled while a turn is streaming, namespace scope and pinned goal show dismissible `×` affordances, and full-screen/panel footer & welcome hints no longer clip at `1280×800`.
- Web: shell, table, and accessibility polish — unified picker `Enter` selection (preserving `ArrowDown`/`ArrowUp` highlights while filtering in namespace, cluster, and theme pickers, plus `[auto-dark]`/`[auto-light]` tags and `auto` buttons in ThemePicker), concise prioritized header hints with a `+N more (<?>)` overflow button, persistent cluster diagnostics on 1001–1279 px and narrower viewports, `<Sign out>` on the 403 denied screen, inline error feedback when `<Extend session>` fails, preserved password input when submitting login with an empty username, command prompt completion hints with valid `aria-describedby`, cleaner `:bm` empty state and `★ Bookmarks` footer button, elided duplicate object names and overflow `…` button in breadcrumbs, inline `info`/`ok` status flashes with `×` dismiss on floating `warn`/`err` alerts, protected `NAME` widths in `all`-namespace tables, horizontal-scrolling Wide mode (`w`), 1024 px low-priority column collapsing, seamless selected-row highlight on `⋯`, row context menu target titles with destructive dividers and marked bulk-action scope (`Clear marks`, dimmed single-row items), hover tooltips on 9–12 char truncated cells, deduplicated initial loading spinner and overlapping stale banners, non-clickable namespace scope on drill-down views, shared `Tab` focus traps across modals/Help/step-up/pickers with unique modal title IDs, accessible `Frame` namespace button outside `aria-hidden`, consistent header `tabindex`, lowercase `<tab>` key hints, normalized `Port forwards` and `Rules` titles, neutral `off` checkbox color, concise `Auto (<tz>)` timezone default, and visible subtle scrollbars in scrollable dialogs.

## [0.12.0] - 2026-12-15

### Added

- Tune restore checks for slow API servers with `--state-read-timeout` (default `20s`) and `--state-unreadable-after` (default `2m`). Set them in Helm with `state.readTimeout` and `state.unreadableAfter` or change them live in **Admin > Server > State**.
- Helm NOTES list the commands to reset an admin's password or two-factor (OTP, passkeys) and to clear sign-in waits.
- Ask about another user's message or a monitoring bot's alert by replying with `/ask …` in Telegram or `@<botname> ask …` in a Mattermost-compatible thread.

### Fixed

- The restore watcher no longer disconnects shells and port forwards or shows a false restore notice when it cannot read k9w's keys. After the configured window of failed reads, the page shows a retry notice and recovers without reloading.
- Web: selected text in the AI input stays readable (the selection is drawn under the text, not over it).
- Web: a label, colour or name saved in Admin > Clusters shows in the header and the cluster picker at once, not after the next 30 s refresh.
- Telegram and Mattermost alert and test message footers now link to the full k9w address, including the configured base path (for example, `monitoring.example.com/k9w`).
- Sub-path installs: the sign-in window bar shows `<host><basePath>`, `k9w port-forward` prints `<host><basePath>`, and changing `external-url` to another sub path on the same host prompts to open the new address instead of polling the old path.

## [0.11.0] - 2026-12-15

### Added

- Per-cluster alerts for stuck Deployment rollouts, Services without ready endpoints, and volumes or node filesystems forecast to fill soon.
- **k9w self-monitoring alert rules (primary cluster):** two new rules in the primary cluster's Alerts panel — **Cluster unreachable** (`cluster-unreachable`, default on, 5 minutes) alerts when a managed cluster stops answering k9w's health check (sent through both the primary cluster's channels and the unreachable cluster's own channels if it has any, resolving when it answers again) and links to **Admin > Clusters**; **k9w backup failed** (`backup-failed`, default on, 26 hours) alerts on the primary cluster's channels when the last scheduled object-storage backup fails or the newest successful backup is older than the threshold (and notes when backups are not configured) and links to **Admin > Backup**.

### Fixed

- **AI answer language:** the assistant now follows the question's language by default in k9w and chat apps. A saved language choice still takes priority.
- **Telegram: `/ask: question`** (a colon after the command) got no answer; only `/ask question` worked. The colon is now read as punctuation.
- **MiniMax tool calls:** the OpenAI-compatible provider now turns inline calls into tool calls when the tool is available and keeps raw tool markup out of answers. Chat prompts ask for a plain-text follow-up when question cards are unavailable.

## [0.10.1] - 2026-12-15

### Fixed

- **Alerts: the primary cluster could not get rid of the "default display name" warning:** its name comes from the install and cannot be edited. Alert messages now use the cluster's label (General tab) when it has one, and the warning goes away once a label is set.

## [0.10.0] - 2026-12-14

### Added

- **Per-cluster alerts:** workload unavailability, failed Jobs, missed CronJob starts, image pull failures, Pending pods, node pressure, autoscalers at maximum and Pending volume claims. Missed CronJobs and autoscalers at maximum are off by default.
- **Mute individual alerts:** silence an object for an hour, a day, or until it resolves from Telegram, a Mattermost-compatible alert thread, or Admin > Alerts. Admins can review and remove mutes per cluster.
- **Assistant answers edited questions:** edit a Telegram message or Mattermost-compatible post within 15 minutes and the assistant updates its answer in the same chat.
- **Alert messages name which k9w sent them:** alert and test footers in Telegram and Mattermost-compatible channels now append the host of k9w's external URL (for example `in-cluster (default) · k9w.example.com`) when one is configured, so two k9w installs sharing a chat are easy to tell apart. When alerts are on and a cluster still has its default display name (empty, `in-cluster` or equal to its ID), the per-cluster Alerts panel warns to set a display name on the General tab.

### Changed

- **Profile > Chat apps:** Telegram and Mattermost-compatible now appear as uniform app cards with matching label columns, an active pairing code is shown once above both cards with each app's own step inside its card, Security messages is its own section after both cards listing which bot(s) it uses, and bot names are highlighted.

## [0.9.0] - 2026-12-14

### Changed

- **Admin > Clusters:** the last error of a cluster that answers again is shown dim, as "reachable again; the last error was (18m ago): …", instead of a red error line.
- **Scrollbars look like the terminal's everywhere:** thin, no track, and shown only while the pointer is over the area that scrolls.
- **Command bar suggestions use k9s names:** `:ing` suggests `ingress`, `:dep` suggests `deployment` (the kind, as k9s names it); plurals still work.
- **Status messages look the same at every level:** an info message ("user x deleted") is now a box with an ℹ icon inside the frame, like a warning or an error, instead of plain text in the status line.
- **Results of actions show in the toast:** "saved", "deleted", "paired", "session ended", a metrics source test and the like (and an action's failure) now show in the message box at the bottom right instead of a line inside the form, panel or dialog. A success message is green with a ✓.
- **Dropdowns with explanations are as wide as their longest choice:** a long image name (with its registry) in the Debug dialog stays on one line; only the explanation under it wraps.
- **Node debug tip:** the note above a node debug shell puts each step on its own line.

### Added

- **One Telegram bot for several k9w installs:** a Telegram channel has a "Receive messages" switch (Helm: `alerts.telegram.clusters.<id>.receive`). Off makes the channel send-only: k9w sends alerts to its Chat ID (now required) and never reads the bot, so another k9w or program can read it without the "409 Conflict" error. Link code, bot commands, the assistant and pairing are off for that channel. The 409 error now says this in plain English.

### Fixed

- **Alerts: a rule switched off** could still send a repeat or a resolved message until the next check removed its open alerts. Nothing is sent for a rule that is off.
- **Alerts: the RULES heading** said "(0 OPEN)", which read like no rule was on. It now says how many rules are on and how many alerts are open: "RULES (4 ON · 0 ALERTS OPEN)".
- **Telegram: a bare `/ask`** (picked from Telegram's command list, which sends it at once) showed the help. The bot now asks "Your question?" with the reply field open for you; your reply is the question.
- **Telegram: `/ask @bot question` with a space** reached every bot in the group, so another k9w's bot answered. The named bot now answers and the others stay quiet, as with `/ask@bot`.
- **Helm 4 upgrade failed on the view ClusterRole:** `<release>-view` aggregates the built-in view role, but the chart also set `rules: []`; Helm 4's server-side apply refused the upgrade ("conflict with clusterrole-aggregation-controller: .rules"). The chart no longer sets that field.
- **Two settings saves within one second:** the restart time the settings page waits on had whole seconds, so a second restart in the same second looked like no restart and the page waited until it gave up. It now has sub-second precision.

## [0.8.0] - 2026-12-14

### Security

- **Kubernetes' own namespaces are for super-admins only (`protect.systemNamespaces`, default on).** An editor could read ConfigMaps, logs and events of `kube-system` on every cluster, where cluster tokens and connection strings often sit. k9w now refuses `kube-system`, `kube-public` and `kube-node-lease` to everyone but `k9w:super-admin` (`403 namespace_protected`, hidden from lists), whatever Kubernetes RBAC allows. Cordoning a node and a drain that leaves their DaemonSet and static pods still work; evicting one of their pods is refused. `--protect-system-namespaces=false` (`K9W_PROTECT_SYSTEM_NAMESPACES`, Helm `protect.systemNamespaces: false`) restores the old behaviour.
- **A refusal of the API server no longer names the identity k9w uses.** `403` messages showed `User "k9w:install:<name>"` (or k9w's own credential) to any signed-in person; that part is removed, the rest of the message and the stale-manifest note stay.

### Added

- **Helm display name for alert channels (`alerts.telegram.clusters.<id>.name`, `alerts.mattermostCompatible.clusters.<id>.name`):** deployments can set an optional display name (trimmed, max 64 characters, no control characters; also accepted under the deprecated `alerts.mattermost` alias) for per-cluster Telegram and Mattermost-compatible alert channels instead of the default `"Telegram"` / `"Mattermost-compatible"` labels. Deployment names win over console names (`nameSource: "file"`), show as read-only with the `deployment` badge in **Admin > Clusters > Edit > Alerts > Channels**, and refuse console renames (`409 config_from_file`).
- **Debug containers keep the image:** ephemeral, copy and node debug containers use `imagePullPolicy: IfNotPresent`, so a `:latest` debug image is pulled once per node instead of every session.
- **Cancel a starting debug session:** Esc or Ctrl+C while the image is pulling closes the session (the server deletes what it created); Esc and Enter on the end card work again after switching apps.
- **Image pull failures name their cause:** registry login required (401), access denied (403), image not found (404) or registry unreachable, above the kubelet's own message.
- **Helm `values.yaml` how-to comments** for `ai`, `metrics` and `alerts`, with examples.
- **Secrets in Mattermost DMs (`mmSecretsInChat`):** a per-cluster switch (off by default, super-admin only, needs Private Secret links) in **Admin > Clusters > Edit > Alerts > Assistant** sends the Secret values in a Mattermost-compatible direct message after TOTP verification and deletes the post after a minute, like Telegram's **Secrets in private chat**. It is separate from the Telegram switch because the bot owner can still read deleted posts in the server's message log; a proxy refusing the post is reported in the DM.
- **Who may run node debug (`debug-node-role`):** node debug runs a privileged hostPID pod with the node's filesystem, so a new setting in **Admin > Server > Debug** (Helm `debug.nodeRole`, `--debug-node-role`, `K9W_DEBUG_NODE_ROLE`) narrows it: `admin` (default, as before: cluster-wide admins and cluster admins), `cluster-admin` (only the cluster admins of that cluster) or `super-admin` (only super-admins). Admin rights on the cluster are always needed too, and a refused request names the setting.

### Changed

- **Debug dialog:** the image list shows each image's description under it, like the profile list.
- **Settings:** a setting that cannot be changed is greyed out instead of struck through; chip lists (Allowed namespaces) grow with their rows; pick lists show the hand cursor until focused.
- **Profile:** passkey and session lists use short AGE columns (the full time on hover); Statistics no longer has the UTC toggle (the timezone is set in Preferences).
- **Header:** the logo tightens when the usage alert shows, so the session line is not cut.
- **Dependencies:** Kubernetes client libraries 0.37.4 (k8s.io/streaming 0.37.4), e2e cluster v1.37.4, node 22 alpine digest, @codemirror/view 6.44.3, ws 8.23.2, @types/node 26.6.12.

### Fixed

- **Node debug from a private registry:** a node debug pod named no image pull secret, so a private registry image pulled only on nodes that already had it or had node-level credentials (control-plane nodes failed with `no basic auth credentials`), even with a registry Secret in the node debug namespace. The pod now uses the registry Secrets of the node debug namespace (`kubernetes.io/dockerconfigjson`, `kubernetes.io/dockercfg`) and those its `default` ServiceAccount lists.
- **Mattermost-compatible direct messages offer the Secret link right away:** when a plain-language question in a paired direct message (such as "show me the dms-service Secret") gets an answer that refuses a named Secret, the bot now starts the one-time k9w link flow itself, like Telegram's "View Secret privately" button, instead of asking the person to retype `secret <cluster> <namespace>/<name>`. The link is also sent when the answer itself could not be delivered. Secret values still never go through this channel.
- **Mattermost-compatible answers blocked by a proxy:** when a proxy or web firewall in front of the chat server refused an answer with a bare HTTP 403 (often for Secret or credential-like text), the bot only said "Could not deliver the answer" and logs said "missing capability: forbidden". The chat note and log now say a proxy or web firewall refused the message and suggest opening it in k9w or asking the chat server admin to allow the bot's posts.
- **Helm debug images:** `debug.images` in `values.yaml` again matches the built-in defaults (`busybox:1.36`, `nicolaka/netshoot:v0.13`, `alpine:3.21`); Renovate no longer bumps them on its own.
- **Mattermost-compatible answers over 4000 characters:** a server or gateway that keeps the old 4000-character post size refused long answers (such as a list of Secrets) and the bot only said "Could not deliver the answer". k9w now posts such an answer in 4000-character parts and keeps that size for the server.
- **Metrics source Test (Admin > Clusters > Edit > Metrics source):** also checks kube-state-metrics (restarts, OOM kills for the assistant) and names each exporter with what is lost when it is missing.
- **AI assistant Prometheus metrics (`query_metrics`):** chat investigation rules and alert analysis prompts (Telegram and Mattermost-compatible) now steer the model to `query_metrics` for OOMKilled, CrashLoop, NodeNotReady, and PVC usage alerts when offered; series for k9w's own pods and PVCs in a shared release namespace (`protect.releaseNamespace=objects`) are dropped for non-super-admins; `query_metrics` tool deadlines now honor configured Prometheus timeouts across multi-query templates (capped at 3 minutes); and a configured metrics source that cannot be built adds a scrubbed system note so the assistant can explain why metrics are unavailable.

## [0.7.0] - 2026-12-13

### Added

- **Many alert channels per cluster (`PUT /api/admin/clusters/{id}/alerts/channels`):** a cluster can send its alerts to several channels at once, each Telegram or Mattermost-compatible, with its own name, on/off switch, bot token, link code and test button (Admin > Clusters > Edit > Alerts > Channels, `<Add channel>`). Alerts fan out to every enabled, linked channel with per-channel retry; link codes are scoped to the bot that issued them; a disabled channel never answers. Existing single-channel settings migrate on first use (alerts store schema 3, see docs/deploy.md "Rolling back").
- **Manual Telegram Chat ID in console (`PUT /api/admin/clusters/{id}/alerts/channels` `chatId`):** Telegram channels in Admin > Clusters > Edit > Alerts > Channels accept an optional numeric Chat ID (for example `-1001234567890` copied from Telegram Web, or a positive ID for a private chat with the bot) next to `<Link code>`. Saving links the channel directly (clearing any pending link code and auditing `telegram_link`), clearing a web-linked channel's Chat ID unlinks it on Save, and deployment-file links remain read-only (`409 config_from_file`).
- **Admin > AI on/off switch:** the assistant can be turned on and off from Admin > AI; `<Add provider>` saves the switch first when it is still pending.
- **Shell suggestions:** pod, debug and node shells show a faint fish-style suggestion from the commands typed in that shell and a built-in list (kubectl with the admin kubeconfig, crictl, systemctl, journalctl and the static manifests on a node; kubectl, DNS and network checks in a container); Tab or Right takes it. Shells get a colored Ubuntu-style prompt, kept after `chroot /host`.
- **Debug dialog:** fixed height, namespace picker, help text inside each dropdown choice, keyboard hints, and an end card when the session closes; the node debug tip explains `chroot /host` and the admin kubeconfig for kubectl on a control-plane node.
- **InfoTip (ⓘ):** option help in Admin, Cluster Edit, Alerts, Debug dialog and Profile moved behind one shared hover/focus tip; a tip opened by focus never costs an extra Esc, and fields focused by a button (Add channel, Replace token) keep it closed.
- **Site:** 12 feature guide pages; feature and comparison pages share a side menu, pager, nav dropdowns and breadcrumb lists; comparison tables read top to bottom with the k9w column highlighted; colored command blocks with comments; slim scrollbar; mobile menu. `hack/site-check.py` runs before the site is published.
- **E2E:** `E2E_BROWSER` runs any mode in Firefox or WebKit.

### Changed

- **Helm Mattermost-compatible keys renamed (`alerts.mattermostCompatible`, `networkPolicy.mattermostCompatible`):** renamed `alerts.mattermost` to `alerts.mattermostCompatible` and `networkPolicy.mattermost` to `networkPolicy.mattermostCompatible` so the Helm values clearly describe Mattermost API v4–compatible chat servers and bot gateways. The v0.5.0/v0.6.0 keys `alerts.mattermost` and `networkPolicy.mattermost` remain supported as deprecated aliases with identical rendered manifests and a deprecation hint in `NOTES.txt`; setting both the old and new key for the same setting fails with a clear error naming both keys.
- **Helm `values.yaml` comments:** shortened guidance comments so `values.yaml` is faster to scan while keeping every key, default, range, and security/restart caveat, with full explanations and examples in `docs/deploy.md`.
- **Cluster Alerts tab:** one ALERTS switch first; channels, rules, limits, the group assistant and the delivery log appear only when alerts are on.
- **Cluster Edit > Debug tab:** switch first, like Alerts.
- **Terminal colors:** brighter blue on dark themes, checked by a contrast test.

### Fixed

- **Alerts:** a disabled channel no longer answers; `forget` and thread cleanup are scoped to the channel; Mattermost-compatible workers are keyed by API URL, WebSocket URL and token.
- **Admin:** duplicate key hints, self-referential messages and an early error in admin pages; the provider id shows its rule only when the input is invalid; the Anthropic base URL placeholder shows the URL.
- **Shell:** the ghost suggestion no longer flickers while the typed text matches it.

## [0.6.0] - 2026-12-12

### Added

- **Debug containers (`Shift-d`, ADR 0027):** `kubectl debug` workflows directly in the browser, all off by default and governed by global defaults (`--feature-exec` and master switch `--feature-debug` / `feature-debug`) plus per-cluster switches in **Admin > Clusters > Edit > Debug** (and `--debug-clusters` / Helm `debug.clusters.<id>`):
  - **Ephemeral containers:** attach a debug container (`pods/ephemeralcontainers`) to running pods built from distroless or minimal images without a shell, targeting a container's process namespace (effective when `feature-exec`, global `feature-debug`, and the cluster's Debug switch are all on); ephemeral containers also appear in the Containers view (`EPHEMERAL` column) and logs/shell pickers.
  - **Copy pod:** create a debug copy of a pod (useful for `CrashLoopBackOff` pods) with options to share processes, strip labels (with a warning when unchecked so ReplicaSets/Services do not adopt the copy), strip probes, override container images, replace a container's command (default `sleep infinity`), and attach to the debug container or the modified container.
  - **Node debug:** admin and per-cluster `cluster-admin` only (requires the cluster's Debug and Node debug switches on); launches a pod scheduled on the target node with host namespaces and `/` mounted at `/host` in that cluster's configured node debug namespace (default `default`; `--debug-node-enabled` / `--debug-node-namespace` and Helm `debug.node.*` serve as primary cluster defaults). Pod Security Admission and missing-namespace refusals show a clear message naming the namespace and fix.
  - **Per-cluster Debug tab & read-only Test (`GET`/`PUT /api/admin/clusters/{id}/debug`, `POST /api/admin/clusters/{id}/debug/test`):** per-cluster pod/node debug switches and node debug namespace sealed in the cluster store (the primary cluster's pod debug follows the global switch, added clusters start off; the pre-release global keys `debug-node-enabled` / `debug-node-namespace` are retired and, if saved, copied once; deployment values are never copied into the console), live session teardown when a cluster or global switch is turned off, and a read-only **Test** button (for `k9w:super-admin` and `cluster-admin` of that cluster) checking namespace existence, k9w protection, Pod Security Admission labels (`pod-security.kubernetes.io/enforce`), and editor RBAC (`pods/ephemeralcontainers`, with YAML snippet and link to **Access > RBAC YAML**).
  - **Dialog guidance & startup progress:** every option in the Debug dialog shows a short dim help line updating with the current selection; while a debug session starts, completed steps show `✓`, the active step shows an animated braille spinner (respecting `prefers-reduced-motion`) and elapsed seconds with a waiting hint, and timers stop on ready or error.
  - **Global controls, profiles & read-only sweeper status:** admin-managed ordered OCI image allowlist (`--debug-images` / Helm `debug.images`, `{image, description}` entries with defaults `busybox:1.36` "basic shell tools", `nicolaka/netshoot:v0.13` "network troubleshooting", and `alpine:3.21` "apk package manager"; first row is the dialog default, max 32 entries, no duplicates after `docker.io/library/` normalisation; users pick strictly from the allowlist; legacy comma lists and plain Helm strings remain accepted; edited as a reorderable row list under **Admin > Server > Debug**), `kubectl` v1.32 security profiles (`general`, `baseline`, `restricted`, `netadmin`, plus opt-in privileged `sysadmin` via `--debug-sysadmin-profile`), safety-net `activeDeadlineSeconds` TTL (`--debug-pod-ttl`, `5m`–`24h`, default `1h`), and a read-only **Sweeper** status block (`debugSweeper` on `GET /api/admin/settings` showing on/off, last run time, pods removed in last run, total since start, and last error; controlled only by `--debug-sweeper` / Helm `debug.sweeper.enabled`). Debug containers inherit the target pod's `imagePullSecrets` (node debug pods have none).
  - **Cleanup, RBAC, audit & safety:** copy and node debug pods carry `k9w.io/debug` and `app.kubernetes.io/managed-by=k9w` and are deleted on exit, disconnect, or shutdown via the user's impersonated client; optional deployment-only sweeper (`--debug-sweeper` / `debug.sweeper.enabled`, off by default) cleans up finished or expired (`> 2×TTL`) k9w debug pods; Helm `<release>-edit` and shared-identity `k9w-edit` grant `pods/ephemeralcontainers` (`get, patch, update`); sessions and per-cluster admin actions are audited as `debug_start`, `debug_end`, `cluster_debug_settings`, and `cluster_debug_test`; the AI assistant policy refuses ephemeral container or privileged/debug-pod proposals.

### Changed

- **Helm chart audit (`hack/helm-audit.py`, run by `hack/helm-lint.sh` in CI):** checks every value against the templates, `values.schema.json`, the chart README, `docs/deploy.md` and the `k9w serve` flags. Stricter schema: `imagePullSecrets` items must be `{name}`, `timezone` must be an IANA name or empty, `ai.env` may not set `K9W_*` / `POD_*`, `podSecurityContext.runAsGroup` must be >= 1 and `seccompProfile.type` `RuntimeDefault` or `Localhost`. The group pattern no longer uses a regex flag that some validators reject.

### Fixed

- **Helm:** `rbac.viewNodes` no longer binds `k9w:editor` when that group is not in `auth.groups`; registry pull Secrets (`imagePullSecrets`) are protected in a shared namespace; the NetworkPolicy opens ports of remote metrics URLs outside the cluster; metrics sources that fail at startup (remote `*.svc` with `auth` but no `direct`, `secretKey` without `existingSecret`) and `audit.webhook` token or CA without a URL are refused at install time; `replicaCount: null` with a custom strategy no longer renders 0 replicas.
- **Admin > Server:** the source of `release-fullname` (`K9W_FULLNAME`) and `ignore-settings` is reported correctly.
- **UI:** footer notices sit 1ch inside the frame's bottom and right borders; buttons and icons in banners and notices line up with their text.

## [0.5.0] - 2026-12-12

### Added

- **Mattermost-compatible alerts and assistant channel (ADR 0026):** a second per-cluster chat channel for Mattermost and chat platforms built on the Mattermost API v4, configurable alongside or instead of Telegram in **Admin > Clusters (`n`)**, declaratively via Helm (`alerts.mattermost.clusters.<id>` / `alerts.mattermost.existingSecrets`, `networkPolicy.mattermost.*`), or via CLI/env (`--alerts-config` / `K9W_ALERTS_CONFIG`, `--alerts-mattermost-*` / `K9W_ALERTS_MATTERMOST_*`). Supports separate REST gateway and optional WebSocket URLs (empty derives WS from API URL), optional `channelId` (direct-message-only mode when omitted), one-time channel link codes (`@<bot> link <code>`, sharing the per-cluster link-code flow while keeping unconfigured channels completely silent on all other messages and wrong/expired codes; `DELETE .../alerts/link?channel=mattermost` unlinks back to DM-only), automatic default `delivery` (empty sends alerts to every configured channel; explicit `telegram`, `mattermost` or `both` restricts or fixes it, super-admin only), write-only AES-256-GCM cluster-bound bot tokens, per-bot-token rate limits and 429 suspension backoff, `@mention`/reply-threaded channel assistant and commands (`link`, `help`, `ask`, `new`, `pair`, `secret`, 6-digit TOTP), dual personal pairing and account security notices, and one-time browser Secret links only (Secret values are never sent to this channel).
- **Declarative Telegram group IDs in Helm (`alerts.telegram.clusters.<id>.chatId`):** optionally declare a negative Telegram group `chatId` in Helm (rendered alongside Mattermost-compatible targets into ConfigMap `<fullname>-alerts-config` / `--alerts-config`, never holding tokens). Deployment targets win over console links, resolve the group title lazily via `getChat`, and appear read-only (`Set in the deployment (Helm)`) in Admin > Clusters > Alerts.

### Changed

- **Helm `alerts.telegram` configuration shape:** unified `alerts.telegram` with `metrics:` and `alerts.mattermost` on a per-cluster `clusters:` map (`default` for primary, or remote cluster id, each holding `token` or per-cluster `existingSecret`/`secretKey` plus optional `chatId`) and top-level `existingSecrets`. Legacy keys (`alerts.telegram.token`, `tokens`, `existingSecret`/`tokenKey`, `existingTokensSecret`) remain supported for upgrades with a deprecation notice in `NOTES.txt`; `clusters.<id>` wins over legacy keys for the same cluster.
- **Profile > Chat apps:** section 3 of `:profile` is renamed from **Telegram** to **Chat apps** (`:telegram` still opens it) and manages both personal Telegram and Mattermost-compatible account pairing, claims/confirmation, and shared account security notices.

## [0.4.2] - 2026-12-12

### Changed

- **Profile > Preferences & AI:** added a bottom `SaveBar` (`<s> Save`, `<d> Discard`, and changed-item jump pills) plus an unsaved-changes `LeaveDialog` (and browser unload prompt), matching the Admin console settings pages. Edits to Display timezone, Start page, Wrap long lines, Default model, and Answer language are now staged until saved or discarded.

## [0.4.1] - 2026-12-12

### Added

- **Pulses (`:pulses`) server-stored history & time ranges (`GET /api/pulses/history`):** k9w now samples resource health counts (all namespaces and per namespace from the same Table list, plus cluster CPU/memory) in the background for every cluster and keeps 24 hours in memory (`internal/pulses`), so Pulses charts open full instead of empty. Choose `20m`, `1h`, `6h` or `24h` with `t` or the range buttons next to `ns:`; the active range is shown in the frame title and each tile's header summary (like the header CPU/memory charts). History is filtered per user by RBAC (`SelfSubjectAccessReview` per kind/namespace, excluding protected namespaces and PVs bound to them) and falls back to live per-user subscriptions when server history is unavailable.
- Helm `pulses.history` (default `true`): a read-only ClusterRole that lets k9w's account list the kinds the Pulses view counts, so the server keeps their history in a cluster too. `false` leaves the permission out; the view then samples only while it is open.

### Changed

- **Pulses (`:pulses`):** digits `0`-`9` now switch namespace favourites (`0` = all namespaces, `1` = `default`, `2`-`9` = recent namespaces) and show namespace hotkeys in the header, matching every namespaced resource list. Removed tile digit shortcuts and tile numbers; tiles stay reachable by `Tab`/`Shift-Tab`, arrows, `h`/`j`/`k`/`l`, `Enter`, and mouse click/double-click.
- **Right-sizing (`:rightsizing` / `:rsz`):** tabs (Workloads, Volumes, Nodes, Projection) now switch with `]` / `[` (instead of `1`-`4`), and digits `0`-`9` switch namespace favourites (`0` = all) as in other namespace-scoped views.
- **Telegram messages:**
  - Live assistant progress placeholder now shows a bold header with step count and elapsed time (`Investigating… · N steps · Xs`), distinct running (`▸`) / done (`✓`) / failed (`✗`) markers, shortened object names in `<code>` (long pod hashes stripped, length capped with `…`), grouped consecutive completed steps of the same kind (e.g. `logs ×3`), and counts in italics while keeping the last 8 rows (`… N earlier`).
  - Unpaired private-chat `/start` and pairing prompts now include a direct link to k9w **Profile > Telegram** (`/ns/_/k9w-profile/telegram`) as an inline keyboard URL button (`Open k9w Telegram settings`), falling back to a plain `<a href>` link in text when Telegram would reject the host (such as `localhost` or bare IPs); other bot prompts pointing into k9w (Security, Admin) link straight to the matching page the same way.
  - Account security notices now use bold labels, put only copyable identifiers (account, actor, IP) in `<code>`, format timestamps in a friendlier form using the account's timezone preference (falling back to server default or UTC), and link the `Not you?` line straight to **Profile > Security** (and `Profile > Telegram` when notices are turned off).
- **Profile > AI — Answer language:** about 90 common languages to choose from (English names, so Vietnamese instead of Tiếng Việt), with `Same as the question` first and a filter row: type part of a name to find it. The server keeps the same allow-list (`internal/langs`), and only the fixed English name of the chosen language reaches the prompt.
- Telegram groups: a person who paired their Telegram account with k9w gets answers in their own answer language (Profile > AI), the `Ask AI` button of an alert included; people who did not pair, or chose no language, still get answers in the language of the question.
- **Personal profile:** a setting row keeps its control right after its text instead of at the far edge of a wide screen; tables and charts still use the whole width.
- On/off states are coloured everywhere (green on, red off), Profile > Telegram security messages and the editor's Vim switch included.
- The `logout` button sits on the right of the session countdown, on the same line.
- A warning or an error message pops up over the bottom right corner of the content frame.

### Fixed

- Keyboard shortcuts: `Ctrl` chords (such as `Ctrl-d` Delete) now fall back to physical `KeyboardEvent.code` when `e.key` is non-ASCII or `"Process"` (non-Latin keyboard layouts and IMEs), while keeping layout-aware `e.key` for Latin layouts.
- Namespace shortcuts (`0`-`9`): enabled on `:can-i` (`1`-`9`, with `0` explaining rules are per-namespace) and whole-resource `:xray <resource>`.
- Overview summary: pressing `/` now flashes a prompt to open a card first instead of doing nothing.
- Profile › Statistics: removed duplicate `<esc> Back` hint and `?` help entry caused by both `stats` and `profile` binding `Escape`.
- Profile › Preferences / AI: pressing `Esc` on a closed dropdown (`Select`) now returns focus to the page so `Esc` can leave the view.
- Admin › Users: updated `Enter` label in `?` help from `Edit groups` to `Edit user`.
- Admin › AI: pressing `Enter`, `m`, or `A` when the AI section is read-only now flashes the reason instead of failing silently.
- Header key hints: clicking a hint while the `/` filter or `:` command bar is open now closes the prompt and executes the action instead of being dropped.
- `docs/keybindings.md` and the in-app guide: fixed Node Drain key (`Shift-r`, not `r`), Users `u` key, Right-sizing tabs (`[` / `]`) and `0`-`9` namespace keys, and updated Clusters/Alerts documentation.

## [0.4.0] - 2026-12-12

### Added

- Telegram assistant: live progress updates while thinking — the bot posts a `Thinking…` placeholder right away and edits it in place (throttled for Telegram rate limits and 429 `retry_after`) with the same read-step labels as the web AI Assistant, then replaces it with the final answer (or sends multi-message chunks and deletes the placeholder when long).
- **Profile > Statistics** (`:profile stats`, section 7, `GET /api/auth/stats?range=24h|7d|30d`): every signed-in role (including viewers) can view their own activity counts over 24 h (`d`), 7 d (`w`) or 30 d (`m`) — sign-ins (ok/failed), writes/changes by kind, Secret reveals, shells/exec, port forwards and AI questions — alongside per-hour/per-day activity and sign-in charts reusing Admin > Statistics components.
- **Profile > AI — Answer language (`k9w.ai.language`):** choose **English** (default), **Tiếng Việt**, or **Same as the question**, synced with the account through `/api/me/prefs` and enforced server-side via fixed allow-listed prompt instructions (Kubernetes terms, object names, commands and code stay in English). Applied to the web assistant and paired private Telegram chats; Telegram group chats keep answering in the question's language since they serve the whole group.

### Changed

- Admin > Users: the right-click menu of a user has only `Edit` (Enter opens the user's edit modal), `End sessions`
  and `Delete`; the other actions are in the edit modal, and their keys still work. In the modal, `sign out` is now
  `end sessions`.
- The `logout` button is under the k9w logo, next to the session countdown.
- The one-time Secret page from Telegram is wider and shows one line a key (key, value, `<Copy>`); long values wrap.
- Telegram assistant & bot messages: scannable formatting with a bold one-line conclusion, bold labels, short bullet and numbered lists, copyable `code` spans for object names and `/secret` commands, and concise bold-header layouts for fixed bot prompts (pairing, OTP, `/secret`, `/help`, errors).
- **Personal profile (`:profile`):** sections now span the full width of the content panel like Admin console settings, while keeping a readable line length on long descriptions.
- **Profile > AI:** the **API keys** block (`<Manage API keys>`, opening `:aikeys`) is shown only when at least one configured provider enables `allowUserKeys: true` for the caller (and stays hidden otherwise or if key status cannot be fetched).

### Fixed

- Telegram assistant: questions can no longer end in silence after typing — every error path, overall timeout, provider failure, recovered panic, leader handoff/shutdown (including queued questions), and Telegram send failure (HTML → plain text → minimal error note fallback) now replies with a clear error message without leaking secrets or internal details, logs the real error server-side, and records the true outcome in the `telegram_question` audit event.
- Telegram assistant & redaction: fixed stray trailing backticks caused by redaction eating code-span backticks (such as `imagePullSecrets: /secret …`) and stripped leftover unbalanced backticks in Telegram HTML rendering.

## [0.3.0] - 2026-12-11

### Added

- Telegram, private chat: ask for a change and the assistant prepares it with your own rights. The bot shows what
  would change and a `Review in k9w` button; nothing is applied before you approve it in k9w (ADR 0023).
- Telegram, private chat: with the new switch `Secrets in private chat` (per cluster, off by default, super-admins
  only) `/secret` answers with the values and deletes the message after one minute. They pass through Telegram;
  with the switch off, the one-time link is sent as before.
- Telegram: the assistant reads CPU, memory and disk figures, nodes included, from the cluster's Prometheus or
  VictoriaMetrics, so a question about nodes is answered also when the Kubernetes API refuses nodes.
- Helm: `rbac.viewNodes` (off by default) lets viewers, editors and the Telegram group read nodes.
- **Personal profile page (`:profile`, `:me`)** for every role (including viewers):
  - **Overview** with account summary, active session count, per-cluster roles and a security checklist linking straight to each section.
  - **Security** with self-service authenticator app management (set up on passkey-only accounts, move to a new device, remove when another usable factor remains), recovery code regeneration, passkeys (`:passkeys`) and sessions (`:sessions`), alongside password change.
  - **Telegram** pairing (`:telegram`), now with a working "Set up authenticator" flow for passkey-only accounts. Paired accounts get **security messages** in their private chat (new browser, changed password or second factor, locked sign-in, changes by an administrator), on by default; turning them off needs a step-up (ADR 0025).
  - **Preferences** with personal display timezone (`k9w.timezone`, personal > server > browser), start page at `/` (`k9w.start`), theme, line wrap and reset to defaults, synced across browsers.
  - **AI** preferences (when enabled) with default model, personal API keys and bulk deletion of saved conversations.
  - **Activity** (`:activity`) showing your own recent sign-ins, security events and changes from `GET /api/auth/activity`, with client-side filters and `Load more`.

### Changed

- Warnings and errors are easier to read: an icon and a colour for the level (warnings are now yellower than
  errors), the subject in bold, one sentence a line, and a box instead of a cut line at the bottom. They stay
  10 seconds instead of 5.
- The CPU and memory graphs of the header start with the last hour. k9w records it for every cluster while nobody
  has the page open; it is kept in memory, so it starts again when the pod restarts.
- Telegram: `/help` is grouped and shorter, and answers show only the lines that change. The assistant keeps
  Kubernetes terms in English.
- Helm: the NetworkPolicy opens the ports of the sources in `metrics.clusters` and of the providers in `ai.config`
  by itself, except with `networkPolicy.strict`. Before, `networkPolicy.metrics.enabled` was also needed.
- Admin > AI and Edit cluster > Metrics say when something saved in the console hides the Helm values, with a
  `<Reset to Helm values>` button.
- Admin > Users: the right-click menu now depends on the row. A user row has only the actions on the user,
  a group row only those on the group; `m` and `D` work on a group row only. Tree / flat moved out of the
  menu to a `view: tree (v)` button above the table, and "What a group can do" is only under `ⓘ Roles (i)`.
- Telegram: a `/pair` code sent to a group by mistake is cancelled, and the bot answers with an
  `Open private chat` button. It deletes the message when it is a group admin that may delete messages, else it
  says that it could not. A 6-digit code addressed to the bot in a group is handled the same way and never reaches the AI.
- The `create group` button above the users table shows its real key, `n`.
- Edit cluster > General: `Selected models only` scrolls to the list of models. Each model is a card with its
  name, provider and id, the chosen ones are highlighted, and a line counts them.

### Fixed

- **Helm values that had no effect:**
  - `alerts.publicURL`, `alerts.rateLimit` and `alerts.telegram.pollTimeout` were dropped while `alerts.enabled` was
    false, so alerts turned on in the console ran without them.
  - `alerts.enabled`, `rightsizing.enabled` and the live settings were hidden for ever once changed in the console,
    even after a reset. A value set back to the Helm value now follows Helm again.
  - The defaults in Admin > Server and Security are now the Helm values, not the ones built into k9w.
  - The rights for the alert rules are now also given with only the primary cluster's bot token or
    `alerts.certificateExpiry`.
  - `backup.objectStorage.prefix: ""` became `k9w/`. **It now means the root of the bucket**: if you have it empty
    and want to keep the old place, set `k9w/`.
  - `ai.config.guard` and timeouts like `1m0s` were refused.
- Admin > AI showed "on" after `feature-ai` was switched off.
- Telegram: asked for the values of a Secret, the assistant now names the Secrets the workload uses and the
  `/secret <namespace>/<name>` command that shows them privately, instead of sending the person to an admin.
- Edit cluster > Metrics source: the form was empty when the source came from the Helm values
  (`metrics.clusters`), as if they had not been read. It now shows the address, filter, sign-in, timeout and TLS
  check in use, and `<Test>` tests that source. The secret and the CA are still never shown.
- A panel width, theme or other setting changed less than about a second before a page reload could
  jump back to the value from before the change. It is now kept.

## [0.2.0] - 2026-12-11

### Security

- Built with Go 1.27.5 and `golang.org/x/net` v0.65.0: fixes 6 vulnerabilities of the Go standard
  library that k9w's code reaches (mostly excessive CPU or memory use).
- **Switching a feature off at runtime now really stops it.** In 0.1.5, `feature-ai` off only hid the
  assistant in the page: the API, the WebSocket and Telegram group questions still reached the model
  provider. Port forwards and shells opened before the switch also went on. They are now refused and
  ended on every replica. Telegram alerts themselves are not affected.
- **Saved live settings are no longer dropped without a word.** When `k9w-settings` could not be read at
  start, 0.1.5 ran with the Helm values until the next restart, even if an admin had saved
  `read-only=true`. The pod now does not start until it can read them.
- **Per-cluster AI policy fails closed.** Only a missing policy record defaults to allowing all
  configured models; an unreadable store, corrupt record or unknown mode refuses the assistant across
  web chat, open conversations, pending proposals, model lists, cluster switches and Telegram group
  questions. Saving a stricter policy stops running turns on that cluster immediately.
- **Hardened remote metrics service proxy and PromQL label filter.** Remote `*.svc` URLs routed
  through `services/proxy` reject dot segments, percent-encoding, backslashes, empty segments,
  queries, fragments, bad ports and non-`http`/`https` schemes both on save and when building proxy
  URLs; only `k9w:super-admin` with a 2FA step-up may set, clear or test any metrics source. PromQL
  label filters use a fail-closed parser covering subqueries, `offset`, `@`, binary operations,
  `__name__`, quoted UTF-8 names and raw PromQL, refusing unparseable expressions and user matchers
  that would widen or contradict the filter. Direct URLs continue through `netguard`, credentials
  (bearer and basic) are scrubbed from responses, logs, audit and errors, and mounted deployment
  metrics files are bounded regular files re-read safely after rotation.
- **Built-in role replacement guards.** Replacing a user's previous built-in role when adding them to
  another built-in role group (`k9w:viewer`, `k9w:editor`, `k9w:super-admin`) requires
  `k9w:super-admin`, cannot remove the last enabled super-admin (`409 last_admin`), leaves custom
  groups untouched, is audited and ends the user's sessions.

### Added

- Backups hold the live settings of a cluster (`k9w-settings`). Restoring an older backup, which has
  none, keeps the settings that are there. A backup made by this version cannot be restored by an older
  k9w.
- Rotated credentials of `clusters.remote` (`existingSecret`) apply without restarting the pod.
- **Telegram pairing, private-chat assistant and one-time Secret links** (ADR 0021):
  - Pair one k9w account with one personal Telegram account from `:telegram` (or the `telegram` button in the header) using a 10-minute one-time code with step-up and confirmation showing the Telegram name, handle and numeric ID. Super-admins can view and unpair accounts from **Admin > Users**, and deleting or recreating an account clears its pairing.
  - Private chats with a cluster's bot (`chat.type == "private"` and `chat.id == from.id`; bots and `GroupAnonymousBot` ignored) support `/pair`, `/start`, `/secret [cluster] <ns>/<name>`, `/lock`, `/unpair`, `/new` and `/help`, plus a 6-digit TOTP code that opens a 30-minute window (shared single-use `LastStep` with web login/step-up, separate 5-try/15-min lockout that never locks web sign-in, and immediate invalidation on `/lock`, unpair, password change, disable or TOTP reset).
  - Free-text questions in private chat inside the window run read-only as the paired user's own k9w identity and Kubernetes RBAC, still never reading Secrets. They need the same right to the assistant as the web UI (`allowedGroups`) and the cluster's chat switch on. Private messages and `/secret` are limited to 20 a minute per Telegram account.
  - Per-cluster **Private Secret links** (`privateSecrets`, off by default, `k9w:super-admin` only) adds `/secret` and a private-view button after a group assistant refusal for a named Secret. After private TOTP verification, the bot sends a 60-second single-use `#tgsecret=<token>` link that opens without creating a session, reveals values only after pressing **Show Secret** (`POST /api/auth/telegram-secret`, enforcing Origin, per-IP rate limit, live `feature-secret-reveal`, live `privateSecrets`, namespace/object protection, cluster access, RBAC and `secret_reveal` audit), and clears values from state and the DOM after 60 seconds, on **Hide** / `Esc`, or when the tab is hidden. Secret values never go to Telegram, the bot token or the AI assistant.
- **Declarative per-cluster metrics sources (`metrics.clusters`, `metrics.secrets`, `metrics.existingSecrets`)**
  rendered to a ConfigMap and Secret and read through `--metrics-config` / `K9W_METRICS_CONFIG` (re-read
  on rotation). One Prometheus-compatible source per cluster now serves both Right-sizing and the AI
  assistant; a console override in Admin > Clusters (`p`) wins per cluster.
- **Remote `*.svc` API-server proxy and PromQL label filter.** On remote clusters, in-cluster `*.svc`
  URLs automatically route through the target cluster's Kubernetes API server (`services/proxy`)
  unless `direct: true` is set, with a least-privilege `k9w-metrics-proxy` Role/RoleBinding appended
  to `rbac.yaml`. Sources on shared monitoring servers can set a PromQL label `filter` (for example
  `cluster="prod"`) injected into every query.
- **Per-cluster AI assistant policy and per-cluster right-sizing switch** in Admin > Clusters >
  **General** (`GET/PUT /api/admin/clusters/{id}/ai` with modes `all`, `selected`, `off`, and
  `GET/PUT /api/admin/clusters/{id}/rightsizing`), stored in `k9w-clusters` and included in backups.

### Fixed

- A changed `exec-idle-timeout` also applies to shells that are already open.
- The Telegram group assistant's Secret refusal no longer tells users their account lacks rights: group guard refusals are relayed verbatim explaining that the group never reads Secrets regardless of who asks and without suggesting `kubectl`.

### Changed

- **Telegram assistant answers**: one `/ask` now investigates to the end instead of asking whether
  to look further (up to 6 minutes per question), and answers start with the conclusion, followed by
  short sections separated by a line, one fact per bullet and at most one icon per heading.
- **Open in k9w on Telegram alerts** opens the pod, node, volume claim or certificate Secret of the
  alert (or the list filtered to them when a message groups several, each name being a link too)
  instead of the start page. The answer to **Ask AI** under an alert opens the same page.
- **Telegram `/help` and the "group linked" message** are split into sections (ask, follow up,
  commands) with an example question, and `/new` and `/help` in them can be tapped.
- **Built-in role groups are mutually exclusive on add.** Adding a member to `k9w:viewer`,
  `k9w:editor` or `k9w:super-admin` (in Admin > Users or `POST /api/admin/groups/{name}/members`)
  replaces any other built-in role on that account while keeping custom groups.
- **Upgrade notes from 0.1.5:**
  - Move keys out of `ai.apiKeys` before `helm upgrade` (see Removed).
  - The pod does not start when Secret `k9w-settings` cannot be read.
  - For a remote cluster with a `*.svc` metrics address, apply its RBAC YAML again: it now has the
    `k9w-metrics-proxy` Role.
  - `ai.metrics.prometheus` in Helm values is deprecated in favour of `metrics.clusters.default`, but
    is still read as the primary cluster's metrics source (with a deprecation note in `NOTES.txt`)
    until you migrate. If you used `ai.metrics.prometheus` with `auth.type: bearer` or `basic` and
    stored the secret on the web (no `existingSecret`), keep `ai.enabled: true` and `ai.config` set
    until you move it to `metrics.clusters.default` or Admin > Clusters.
  - A Prometheus source saved earlier in Admin > AI (`k9w-ai`) continues working for both Right-sizing
    and the AI assistant on the primary cluster and survives unrelated Admin > AI saves until you set
    an override in Admin > Clusters or `metrics.clusters.default`.
  - `networkPolicy.prometheus` is deprecated in favour of `networkPolicy.metrics`, and still renders
    egress rules with a deprecation note until removed.
  - Backups made by 0.1.5 restore cleanly; backups made by this version include per-cluster metrics
    sources, per-cluster right-sizing switches and per-cluster AI policies, and cannot be restored
    by an older k9w.

### Removed

- Chart: `ai.apiKeys`. Set `apiKey` on the provider in `ai.config.providers[]`, use
  `ai.existingSecret`, or configure keys in Admin > AI. A values file that still has `ai.apiKeys`
  is refused by `helm upgrade`: move the keys first.

## [0.1.5] - 2026-12-10

### Added

- **Per-cluster Telegram bot tokens in Helm values**: `alerts.telegram.token` (shorthand for
  `default`), `alerts.telegram.tokens` (`{<cluster id>: <bot token>}`), and
  `alerts.telegram.existingTokensSecret` (an existing Secret keyed by cluster id) supply Telegram
  bot tokens from the deployment alongside the existing `alerts.telegram.existingSecret`. Values
  tokens are stored in `<fullname>-alerts-tokens` (protected from non-super-admins along with
  `existingTokensSecret`) and mounted read-only at `/etc/k9w/alerts/tokens/` without requiring
  `alerts.enabled`. Added `--alerts-telegram-tokens-dir` (`K9W_ALERTS_TELEGRAM_TOKENS_DIR`) on the
  server; deployment tokens take precedence over console tokens per cluster (with legacy
  `--alerts-telegram-token-file` winning over the directory for `default`) and mark the console
  token field read-only for those clusters.
- **Declarative multi-cluster config (`--clusters-config`, `clusters.remote`)**: declare static
  remote clusters via Helm (`clusters.remote`, inline credentials stored in `<fullname>-clusters-creds`
  or `existingSecret` for kubeconfig/CA/token/client cert & key) and the server flag
  `--clusters-config`. Static clusters are marked read-only in Admin > Clusters (`managed: true`)
  and coexist cleanly alongside clusters added through the UI or CLI.
- **Live in-cluster runtime settings (`k9w-settings`)**: `k9w:super-admin` can now update
  runtime-safe **Admin > Security** and **Admin > Server** settings (`read-only`, `feature-exec`,
  `feature-secret-reveal`, `feature-port-forward`, `feature-ai`, session timeouts,
  `exec-idle-timeout`, `log-level`, `timezone`) directly in the console inside a cluster without
  restarting pods; overrides persist in Secret `k9w-settings` and synchronise across replicas while
  deployment/Helm-only keys remain clearly marked read-only.
- **Display timezone setting (`--timezone` / `K9W_TIMEZONE`)**: added server/admin timezone
  selection using canonical world IANA timezones in a searchable `<Select>` dropdown, with legacy
  ICU alias normalisation (`Asia/Saigon` → `Asia/Ho_Chi_Minh`, `Europe/Kiev` → `Europe/Kyiv`,
  etc.) and a UTC/local toggle across Statistics, Audit log, Alerts, History, Backup, and Logs.
- **Telegram bot conversation memory and command menu**: added a 2-hour shared group+cluster active
  conversation window so follow-up `/ask` questions keep context, `/new` and `/reset` commands plus
  an inline **New chat** callback button to start fresh, and automatic BotFather command menu
  registration (`setMyCommands`).
- **Session-expiry warning banner & accessible shortcuts modal**: replaced the low-contrast
  near-expiry text with a prominent session-expiry banner containing an `<Extend session>`
  action, and moved keyboard shortcuts help (`?`) into a viewport-centred modal usable regardless
  of scroll position across admin and dialog views.

### Changed

- **Admin console and Edit cluster consolidation**:
  - Removed the standalone **Admin > Alerts** section (8 sections `1`–`8` for super-admins; `4`
    for k9w cluster admins) and moved the `ALERTS` status column (with green/red indicators) directly
    into **Admin > Clusters**.
  - Folded **Label & colour** into the **General** tab and **RBAC YAML** into the **Access** tab of
    the unified **Edit cluster** modal, added a dirty-tab pill bar in `<SaveBar>` so edited tabs are
    immediately identifiable, and aligned header/row action buttons and multi-line callout banners
    with direct jump links across admin views.
  - Masked stored AI provider keys and Telegram bot tokens with an explicit Edit → Test → Save flow
    (keeping the existing key/token unchanged on failed tests), required connection testing before
    saving changes to cluster **Metrics source** and **Alerts**, and removed `<Reset to file>` from
    **Admin > AI** to prevent accidental resets.
  - Replaced free-text/inconsistent selects with unified filterable `<Select>`/`<Combobox>`
    dropdowns, added multi-select namespace picking in alert rules, added consistent green/red
    on/off styling and hover states across checkboxes, and added visible scrollbars to scrollable
    panels.
- **Charts, logs, row styling, and logo**:
  - Replaced overlapping static SVG `<title>` browser tooltips with cursor-following chart tooltips
    across Overview, Pulses, Pulse header graphs, and Statistics; fixed wide `Axes` reactivity and
    integer Y ticks on `Security events over time`.
  - Adopted k9s-style marked-row colours (`--filter` highlight) and matching cursor bar (`--rc`) on
    both plain and coloured rows; updated the `k9w` ASCII wordmark and header line spacing.
- **Helm `values.yaml` cleanup & dependencies**: consolidated `audit.persistence` as the canonical
  audit volume key (deprecating top-level `persistence.*` with a `NOTES.txt` upgrade notice),
  documented the three built-in `auth.groups`, and updated `golang.org/x/crypto` (`v0.60.0`),
  `victoriametrics/victoria-metrics` (`v1.157.0`), and the Node 22 alpine build base.

### Fixed

- **`Autoscroll:Off` viewport hold in Logs view**: pausing logs on chatty streams now queues
  incoming lines into a bounded pending ring buffer (`Paused:+N new` indicator to jump/resume)
  instead of shifting visible lines as old buffer entries drop.
- **Unit test coverage**: reached 100.0% statement coverage across all Go packages and 100%
  Statements/Functions/Lines coverage across the Web frontend.

## [0.1.4] - 2026-12-09

### Changed

- **Per-cluster Telegram alerts**: Telegram alerts are now configured independently per cluster
  (bot token, linked Telegram group, on/off switch, rules and thresholds, namespace filters,
  repeat/hourly limits, and group assistant identity/model). Built as a self-contained
  `ClusterAlertsPanel` component mounted as the **Alerts** tab of the unified **Admin > Clusters**
  Edit modal (opened directly with the `n` shortcut key, not added to the row menu) and wrapped in
  `ClusterAlertsDialog` from the redesigned **Admin > Alerts** overview (one row per cluster;
  `Enter` opens the same per-cluster settings). Both the overview and panel follow the Security
  settings-page pattern (`j`/`k` cursor, uppercase section headings, row-level
  action icons, write-only bot token applied on Save, and a single `<s> Save` / `<d> Discard`
  footer).
  - **Engine & polling**: runs one watcher per cluster with alerts enabled (nothing runs for
    clusters with alerts off), one Telegram poller per unique bot token so clusters can share a
    bot or group explicitly, tags messages with the cluster name, routes `suspected_attack`
    security alerts per cluster, and propagates runtime switch changes across all replicas.
  - **Permissions**: `k9w:super-admin` and a cluster's own `k9w:cluster-admin` can view that
    cluster's alerts, toggle its switch, edit its rules and limits, and send test messages; setting
    or clearing the bot token, linking or unlinking the Telegram group, and editing group assistant
    settings remain `k9w:super-admin` only with CSRF and step-up.
  - **Migration**: `alerts.enabled` and `alerts.telegram.existingSecret` (`--alerts`,
    `--alerts-telegram-token-file`) remain the defaults for the primary cluster (`default`). On
    first start against a v1 store, legacy global settings, sealed bot token (re-sealed with
    cluster-bound AAD), linked group, switch and runtime state migrate automatically to `default`
    (keeping a `0600` backup `alerts.json.v1.bak` in local mode).
- **Admin > Clusters unified Edit modal**: folded Label & colour, Access, RBAC YAML, Metrics
  source and Right-sizing into one tabbed `Edit cluster <id>` modal opened by `e`, `Edit` in
  the row menu, or each row's `edit` button (with an extensible tab registry ready for per-cluster
  Alerts). Tabs switch with `1`–`n`, `[`/`]`, arrow keys on the tab bar, or mouse clicks; dirty
  tabs show `*`, and a single pinned footer (`<s> Save`, `<d> Discard`, plus `Esc` with discard
  confirmation) validates and persists every changed tab in a safe order with per-tab error and
  partial-save reporting. Right-sizing is clearly labelled as a global switch (applies to every
  cluster, every replica, super-admin only); Test connection stays in the row menu and also appears
  on the General tab; RBAC YAML reuses the highlighted, wrapping, no-scrollbar manifest viewer as a
  read-only tab in smaller type, its `<Copy>`, `<Download>` and `<Applied>` in the save bar. The tabs
  run General, Label & colour, Access, RBAC YAML, Metrics source, Right-sizing, Alerts. The row
  action menu is shortened to `Open`, `Edit`, `Test connection` and `Delete` (the `add cluster (a)`
  button above the table adds one; the separate `access` button is gone), while `x`, `m`, `p`,
  `Shift-r`, and `y` remain keyboard shortcuts (in `?` help) that
  open the modal directly on their tab.
- **Web UI consistency pass (Admin > Backup and across views)**:
  - Rebuilt **Admin > Backup** on the `SettingsView` layout (matching Admin > Security): uppercase
    orange section headings (`BACKUP`, `RESTORE`, `SCHEDULED BACKUPS`, `BUCKET BACKUPS`,
    `OBJECT STORAGE`), inline object-storage setting rows (with write-only secret row, `c` jump,
    `t` / `✓` test row, and read-only `Helm values` row), small row-level action icons (`↓`, `↑`,
    `▶`, `↻`, `✓`, `⧉`), unified `j`/`k` cursor, and a single `SaveBar` footer (`<s> Save` and
    `<d> Discard` only). Removed the separate storage settings sub-page, ad-hoc top button bars,
    and long inline key-hint strings.
  - Extended `SettingsView` generically (`beforeSections`, `afterSections`, `settingsAfterRows`,
    row action icons, `SettingsViewApi`), fixed `.set-list` scroll containment (`position: relative`),
    moved **Admin > Security**'s `OBJECT CHANGE HISTORY` row into `#settings-list` under the same
    `j`/`k` cursor, and added `Esc`, backdrop click, arrow navigation, and footer hints to
    dismissible `RestartOverlay`.
  - Removed the redundant `? keys` hint (`.set-keyhint`) from every admin section (the bottom bar
    already has `? Help`) and applied the no-duplicate-key-hints rule app-wide: **Admin > Statistics**
    now shows keys directly on its buttons (`24h (d)`, `7d (w)`, `30d (m)`, `refresh (r)`) with a
    short `times are UTC` note and uppercase orange headings (dropping the repeated `d 24h · …`
    hint string); **Overview** drops footer key hints that repeated header hints; **Assistant**
    full-screen welcome omits `<ctrl-o>`/`<ctrl-e>` already in the header.
  - Unified boolean checkboxes across the app onto one shared `Check` component (`[x]` / `[ ]`
    k9s style in `--on` / `--off` theme colours, backed by a native `<input type="checkbox">` with
    Space/Enter toggling) in **SettingsView** (Security, Server, Backup), **Admin > Security**
    (Record Secret history), **Admin > AI** (provider flags, group allowlist, Prometheus metrics
    flags), **Backup** (export conversations option), **Auth** (recovery codes), **Account/Group**
    dialogs, and **Drain** dialog — plus a global `input[type="checkbox"]` fallback in `styles.css`
    and matching `[x]`/`[ ]` colours in `MultiSelect` so every checkbox across the app (including
    Alerts, Clusters dialogs, and Markdown task lists) draws consistently.
  - Standardized **Admin > AI** (`STATUS` heading, uppercase table headers, theme-aware dropdown
    shadow, unified `.btn` / `.btn-danger` `<...>` action buttons for `<Reset to file>`, `<Set>` /
    `<Replace>`, `<Delete key>`, `<Delete secret>`, `<Load models>`, `<Add all>`, `<Check & add>`,
    `<Add provider>`, `<Add group limit>`, `<Add user limit>`, `<Test connection>`, `<Reload>`,
    and `SettingsView`-style `.tool.set-ico` / `.set-ico-danger` row action icons `✓` / `×` on
    provider, model, limit, and stored-conversation rows; `<Delete>` danger style in `:aikeys`),
    `<key>` hint formatting in **Admin > Audit**, **Admin sidebar**, **Port forwards**, and
    **Assistant**, dialog buttons (`<...>` brackets on `ScaleDialog`, `ConflictDialog`,
    `OptionsDialog`, `ProjectionPage`, `About`, and busy auth/form buttons), `StepUpDialog` `Esc`
    and `←/→` backdrop handling, `:rightsizing` Projection inputs and `.pf-bar` styling, `:pulses`
    namespace chip hover/focus contrast, and theme variables replacing undefined CSS variables
    (`--ok`, `--err`, `--warn`) and dark-only shadows.
- **XRay (`:xray`, `shift-x`)**: enriched the tree and fixed row colours. Rooted at a pod, the
  controller owner chain (`Deployment ← ReplicaSet ← Pod`, `StatefulSet`, `DaemonSet`,
  `CronJob ← Job ← Pod`) now sits above it with the cursor focused on the pod. Every pod line now
  shows its `Node` (openable when cluster node reads are permitted, otherwise shown by name only
  without failing the tree), matching `Service` objects in the same namespace, and per-container
  `RESTARTS`, `IMAGE`, failure/termination reasons with exit codes (including last terminated
  reason during `CrashLoopBackOff`), and `EphemeralContainer` lines and spec references. Fixed
  false-positive warning/error row colours: healthy workloads (`1/1 ready`), Services, active
  CronJobs and ready Nodes use normal text, passive references (ServiceAccount, ConfigMap, Secret,
  PVC), suspended CronJobs and succeeded Jobs/containers are dim, and amber/red only appear when
  something is actually degraded, pending or failing.
- Right-sizing (`:rsz`): moved the report metadata (`period`, `headroom`, `group`, `horizon`,
  `source`, `saving`) out of the frame title border and into a compact meta line inside the card
  above the table and on the Projection tab, alongside the tab description (wrapping when narrow),
  and added an `export (x)` toolbar button on every tab (including Projection) that opens the
  XLSX/CSV export picker and returns focus to `#main-grid`. The frame title names what one row stands
  for (`workload`, `namespace`, `PVC`, `StorageClass`, `node`, after the namespace when one is
  chosen) instead of `all`, with the count, filter, and marked/stale tags.
- RBAC YAML dialog (`Admin > Clusters`, `y`, and `Add cluster > RBAC YAML`): syntax-highlighted
  manifests using the YAML tokenizer (comments in one colour, keys, values, `---` separators,
  and list dashes in theme variables), wrapped long lines with hanging
  indents so there is no horizontal overflow, sized the dialog to the viewport so buttons stay
  visible without outer scrolling, hid scrollbars on the manifest box, and added keyboard scrolling
  (`j`/`k`, arrows, `PgUp`/`PgDn`, `g`/`G`, `Home`/`End`, `Ctrl-f`/`Ctrl-b`, `Space`).
- **Admin > Clusters action menu**: shortened every menu label to 1–3 k9s-style words and added
  an optional per-option `info` tooltip in the shared
  context menu (no marker on the rows; a themed popover next to the menu on mouse hover or
  `j`/`k`/arrow selection, flipping left near the viewport edge and linked via
  `aria-describedby`).
- Admin > Clusters: the notices (RBAC manifest out of date, shared identity) moved under the
  table, after the last error of the selected row, so the clusters come first; a rule sets the
  foot of every table off from its rows.
- Admin > Users: the clusters line and `ⓘ Roles (i)` share one line above the table.
- Admin settings pages (Security, Server, AI, Alerts, Backup) start their headings and rows at
  the same left edge.
- Telegram messages read better on a phone: a bold title with a severity emoji, one bold line per
  object with its reason in italics and counts as code, long lists in an expandable quote, a footer
  naming the cluster; assistant answers get headings, bullets and blank lines between sections, and
  the link, help, busy and rate-limit replies are formatted the same way.
- Default dark theme (`k9s`): tuned the palette to sit halfway between the original high-glare
  black/white skin and a softer blue-black pass (deep blue-black background `#0a0e14`, crisp
  cool off-white text `#e6eaef` at ~16:1 contrast, balanced accents, statuses and borders, and a
  cyan-aqua cursor bar `#39c6d3`, all at WCAG AA contrast). `k9w Light` is unchanged.
- **Right-sizing is off by default** (`rightsizing.enabled: false`, `--rightsizing` default false; it was
  on). A super-admin switches it in Admin > Clusters (`R`) at runtime, without a restart and on
  every replica; that switch wins over the chart. Off, there is no sampling, no query and no
  memory held, the view, its hints, guide entries and the assistant tool are gone, and the API
  answers `403 feature_disabled`. The chart renders the pod-metrics ClusterRole only when
  `rightsizing.enabled=true`.

### Added

- Right-sizing as the tool for a sizing document. A **metrics source per cluster** in Admin >
  Clusters (`p`): Prometheus, VictoriaMetrics single node or cluster (tenant), none, basic or
  bearer authentication, an optional CA; the secret is sealed, write-only and bound to the
  server, changes need a super-admin plus a step-up (a cluster admin sees the kind, not the address) and are
  audited (`metrics_source`, `metrics_source_test`) without secrets, with a *Test* action. One
  client serves right-sizing and the assistant's metrics. The suggestion is now
  `p95 x (1 + headroom)` with a 20% default (it was 15% CPU, 20% memory), set by `headroom=0..200`
  or by an admin default. New `GET /api/rightsizing/report` (workloads and totals per namespace;
  volumes with growth, a suggested size rounded up to a step, totals per namespace and
  StorageClass; nodes with capacity, use, requests, role, zone, instance type and the workers a
  machine size needs) and `POST /api/rightsizing/projection` (linear scaling to user targets).
  Sections that need Prometheus say so when there is none.
- The right-sizing view (`:rsz`) is a sizing report with **tabs** (`1` Workloads, `2` Volumes, `3`
  Nodes, `4` Projection), each a table with sorting, `/` filter and totals; `v` groups by namespace
  or StorageClass, `o` sets headroom, horizon, machine size and target use (kept in the browser),
  `x` exports an **XLSX** workbook (a sheet per section, subtotals, SUM formulas, frozen header,
  filters; written in the browser, no dependency), the **CSV** of the tab, or a zip with one CSV per
  section. The Projection tab scales the totals to the users per quarter (and per namespace) you
  type, with the figures per user and the workers needed. Files are named
  `k9w-sizing-<cluster>-<period>-<date>`; they hold no Secret or token.
- Chart: `networkPolicy.metrics` (egress to the metrics source of the right-sizing report, with
  `rightsizing.enabled`). `hack/metrics/vm.sh` installs a small VictoriaMetrics on a kind cluster
  to try the report.
- Themes: **Teleport** (`teleport`, dark — modelled after k9s in Teleport's web SSH terminal:
  pure-black background `#000000`, thin light borders, Teleport's xterm.js dark ANSI palette,
  light-grey rows and cursor bar `#c9cbd4`, orange labels and active crumb `#ffab00`, all at
  WCAG AA contrast) and **Teleport Light** (`teleport-light`, light), bringing the built-in set
  to 45 themes.
- Statistics: **Security events**, likely attacks and deliberate sabotage: failed sign-ins and
  2FA, lockouts, requests refused by protection, roles or the cluster, forged or dead sessions,
  CSRF and origin failures, refused WebSockets, malformed bodies, bursts of deletes and refused
  assistant requests, by kind, client address and user. An address or user past a threshold is
  red and gets one `suspected_attack` line in the audit log; nothing is blocked (the Telegram
  alerts below can tell a group about it). A cluster refusal of a read is not counted. A click
  on a row opens the audit log filtered by it (`GET /api/admin/audit` takes `ip`).
  `GET /api/admin/stats` returns it as `security`.
- Object change history: `shift-h` on a deployment, statefulset, daemonset, cronjob, job,
  configmap, secret, service, ingress, HPA, PVC, network policy, service account, role or
  binding lists how it changed, by whom (the k9w account, or "outside k9w" with the field
  manager), with a YAML diff, and `r` restores a version (an update through the write gate;
  not for Secrets, whose values are never stored: only key names and a keyed hash per key).
  **Secrets are not recorded by default:** it needs the chart value `history.secrets=true`
  and the switch **Record Secret history** in Admin > Security (`GET`/`PUT
  /api/admin/history`, applies without a restart).
  Changes made outside k9w come from watches of k9w's own cluster; remote clusters have no
  history. Kept 30 days, 50 versions per object, sealed in the new Secrets
  `k9w-history-0` … `7`. Chart: `history.enabled` (default **on**), `history.secrets`,
  `history.retentionDays`, `history.maxVersions`; flags `--history`,
  `--history-retention-days`, `--history-max-versions`. New API: `GET /api/history/{t}` and
  `POST /api/restore/{t}`.
  **On upgrade** k9w's ServiceAccount gains `list` and `watch` on those kinds cluster-wide,
  without Secrets (`history.secrets=true` adds them, and k9w's token can then read every
  Secret; `history.enabled=false` grants nothing).
- Right-sizing (`:rightsizing`, `:rsz`): the CPU and memory requests and limits of Deployments,
  StatefulSets and DaemonSets against their real use, with suggested values, over/under flags
  (OOM and throttling risk) and the estimated saving. Usage comes from the connected Prometheus
  (p95 over the period you pick with `p`: 1d, 7d (default), 30d, and 90d or 180d with a Prometheus only),
  else from metrics-server samples k9w keeps itself for 30 days (Secret `k9w-rightsizing`: hourly for
  48 hours, then 6-hour buckets, so a long p95 is approximate); a suggestion needs 24 hours of data
  and the title says `3d of 30d` while there is less. `u` shows the change and patches the
  workload through the usual write checks, with an audit line `set_resources`. The assistant has a
  read-only tool for the suggestions of one workload. Chart: `rightsizing.enabled` (on),
  `rightsizing.sampleInterval`, `rightsizing.retentionDays` (30), and a ClusterRole that lets k9w list
  pods and pod metrics.
- Alerts in a Telegram group (`alerts.enabled` or `--alerts` is the default of the switch, off unless
  set; a super-admin turns them on and off in Admin > Alerts, without a restart): crash loops, OOM kills, pods
  Failed, nodes not ready, volumes almost full, TLS certificates about to expire and suspected
  attacks. Grouped, repeated while open, and followed by a "resolved" message. Set up in the new
  Admin > Alerts section: link one group with a one-time code (`/link`), set the rules, send a
  test message, read the status and the last 50 messages.
- The linked group can ask the AI assistant (`/ask`, a reply or a mention, or "Ask AI" under an
  alert). It reads as one role and namespace scope that the admin chooses (default `viewer`),
  never reads Secrets, cannot change or propose anything, is rate limited, and every question is
  audited without its text.
- The bot token is set in Admin > Alerts (write-only: stored sealed, never returned, a second factor
  asked, every change audited without it) or comes from a Secret (`alerts.telegram.existingSecret`),
  which wins over the console's and disables its field. The bot makes outbound HTTPS requests only
  (long polling); with several replicas one of them does it, with the token and the switch read from
  the shared state.
- Chart: values `alerts.*`, `networkPolicy.telegram`, a read-only ClusterRole `<cluster>-alerts`
  when alerts are on (with `list` on Secrets only if `alerts.certificateExpiry`), and the new
  state Secret `k9w-alerts`.
- Admin sections are in a logical order, and the number keys follow it: Users, Clusters, Security,
  Server, AI, Alerts (`6`), Backup (`7`), Statistics (`8`), Audit log (`9`).
- Fixed: the "Alerts are off" banner (and any info banner holding `<code>`) was laid out as a grid
  with each `<code>` in its own column; it reads as one paragraph.

### Removed

- The Kustomize install (`deploy/kustomize`, `make kustomize`): Helm is the only in-cluster install.
  To keep plain manifests, render the chart with `helm template`.

### Fixed

- Admin > Clusters: `shift-r` (Right-sizing on or off) said "no READY column in this view",
  because the generic table key *Sort Ready* took it first. A view's own key now wins over a
  table key on the same chord, in the dispatcher, the hints and the menus.
- Tables with a bar above them (Admin > Clusters notices, Users, Audit filters, Port forwards,
  Right-sizing...): a rule now separates the bar from the column headers.

## [0.1.3] - 2026-12-07

### Added

- Chart: `rbac.editorSecrets` (`none`, `namespaces`, `all`; default `none`). Lets the group
  `k9w:editor` read Secrets (get, list, watch, never a write) through the ClusterRole
  `<cluster>-secrets-read`: in `rbac.namespaces` (`namespaces`; fails with
  `rbac.editorClusterWide`) or everywhere (`all`). k9w's own Secrets stay hidden from editors
  in both `protect.releaseNamespace` modes; `all` rests on that hiding, which only holds while
  people reach the cluster through k9w (docs/security.md "Editors and Secrets"). In `objects`
  mode the Secrets the pod mounts (existing AI, Prometheus, backup and audit webhook Secrets,
  the Ingress TLS Secret) are now hidden with k9w's own. Values are masked as for admins.
  Namespace-scoped editors of the access table and remote clusters are unchanged. The guide
  shows editors the Secret key.

- Statistics: the average time of use of each user. A tile "Avg use / user" (with the average
  per active day) and a card "Time of use by user" (per active day, with the total and the
  sessions). Use is counted per user from the requests that slide the idle timeout: stretches
  of activity with at most 5 minutes between two requests, merged across replicas so that no
  minute is counted twice. `GET /api/admin/stats` returns it as `use`.

- Chart: `protect.releaseNamespace` (`auto`, `namespace`, `objects`; env
  `K9W_PROTECT_RELEASE_NAMESPACE`). When k9w is installed in a namespace shared with other
  software (`monitoring`), `auto` now picks `objects`: the namespace is listed and readable, and
  only k9w's own objects (by name: the chart's fullname, `k9w-...`, the Helm release Secrets
  and the existing ServiceAccount and claims) are hidden from everyone but `k9w:super-admin`.
  In a namespace made for k9w (named like the release, or `k9w`) nothing changes: the whole
  namespace stays hidden.

### Security

- In `objects` mode the release namespace is read-only for everyone but `k9w:super-admin`:
  no create, update, delete, scale, restart, rollback, eviction, shell or port forward there,
  whatever the roles, because a pod created next to k9w can mount its Secrets or run as its
  ServiceAccount. The refusal says so (`namespace <ns> is read-only because k9w runs there`).

### Changed

- The describe of a PersistentVolume shows `<hidden>` instead of `<in a protected namespace>`
  for a claim k9w hides.

- The right-click menu has no title and no opening animation, and a soft shadow. Rows of the
  tables and lists and the items of pickers and menus get a faint wash under the pointer, as
  on the Overview.

### Fixed

- Crash loops are found again on newer Kubernetes (1.37 in CI). Its kubelet keeps a container
  that waits for its next start in the terminated state (reason `Error`) instead of waiting
  with `CrashLoopBackOff`, so the diagnostics and the Overview missed it. A container that has
  restarted and is terminated, in a pod that will start it again (`restartPolicy` `Always`, or
  `OnFailure` with a failed exit), now counts as a crash loop; an init container only while it
  fails.

## [0.1.2] - 2026-12-07

### Added

- Settings follow the account: theme, line wrap, pane and card sizes, the guide seen flag and
  the chosen AI model are kept on the server per user (`GET`/`PUT /api/me/prefs`, Secret
  `k9w-prefs`, `prefs.json` in local mode), so another browser or computer gets them. Deleting
  a user deletes them; backups include them.
- The header warns like k9s when the cluster's CPU or memory passes 70% ("Warning Memory
  level!") or 90% ("Critical ... level!"), and the logo turns yellow or red.
- Overview, Cluster & nodes: one row per node (status, CPU and memory bars, pods, roles,
  version, age), NotReady and cordoned first; the overview API adds `cluster.nodeRows` (at most 50).
- Overview: the mouse wheel moves the cursor of a card or a detail, as in the resource tables.
- Chart: `ingress.host` / `ingress.path` and `httpRoute.hostname` / `httpRoute.path` set the
  address; `externalURL` is derived from them (a sub path shares a domain).
- Chart: an AI provider's key can be written in the provider (`ai.config.providers[].apiKey`),
  or by provider id in `ai.apiKeys` (e.g. for `--set`); the chart moves it into the
  `<fullname>-ai-apikeys` Secret and leaves only `apiKeyFile` in the ConfigMap. No external
  Secret is needed; a key without a matching provider, or set twice, is refused.
- Chart: `rbac.nodeHealth` (default on): k9w's own account may list nodes and node metrics, so
  Admin > Clusters shows NODES, CPU and MEM of the primary cluster.

### Changed

- The default theme is k9s dark (was: follow the OS).
- Kubernetes 1.28 is supported (was 1.29); the state guard policy still needs 1.30.
- The access dialog's name field is a dropdown of the known users and groups.
- In-cluster, Users shows the groups tree (read-only, from the chart's groups).
- Overview: wider spacing and name columns in Needs attention and events; the namespaces'
  CPU and MEM bars are aligned in a fixed track.
- Chart: shorter values comments and post-install NOTES with boxed next steps and warnings.

### Fixed

- Admin > AI: Save also saves a shared key typed but not yet submitted, instead of leaving the
  provider without a key (HTTP 401).

## [0.1.1] - 2026-12-06

### Changed: the overview stays where you are, and its cards resize

- A click on the overview only focuses: the card, and the row clicked gets the cursor. A tile, a
  reason chip or a column of the timeline filters its card in place. Enter, `1`-`4` or a double
  click open a card in full, with its filter; `Esc` comes back to the same card.
- The borders between the cards drag, as in k9s (also the arrows on a focused border); a double
  click resets one. The sizes are kept per layout in the browser, and the lists show the rows
  that fit.
- Hovering a 5-minute column of Warning events & changes (or `←` `→` on the focused chart) shows
  its time window, the counts, the main reasons and objects and the changed workloads. The
  overview API adds `warningTop`, the top 3 reasons and objects per slot.
- Without metrics the header keeps its CPU and Memory charts, empty and marked n/a; why (no
  metrics-server, or no RBAC to read node metrics) is in their tooltips and in a short dim line
  under them.

### Changed: less memory

- Idle: the assistant's guard patterns and prompt index are built the first time they are used,
  not at start (about 1.8 MiB of heap, also when the assistant is off).
- Large tables: the metrics of pods and nodes are read item by item instead of as one list; a
  change is sent to every viewer of a table from one shared copy; a table's snapshot is encoded
  frame by frame as a viewer has room. The overview decodes each list page as it arrives.
  Benchmark at 20,000 pods with 50 viewers: peak 291 MiB instead of 406 MiB (196 instead of 216
  with `GOMEMLIMIT=172MiB`).
### Fixed: a sign-in right after signing out is no longer undone

- Signing out ends the session on the server before it answers, so the page could show the
  sign-in form while the sign-out was still on its way. A sign-in made in that moment was then
  thrown away: the late answer cleared its cookie and reset the form to "Signed out.". The form
  now shows once the sign-out has been answered.

### Fixed: object storage retries a dropped request

- A backup upload, a safety backup, a download, a listing or a check that meets a connection
  reset, a cut answer, a timeout, HTTP 429 or a 5xx is sent again, up to 3 attempts with a short
  wait (about 0.2 s, then 0.6 s). A refusal (403, 404, other 4xx) is not, nor a cancelled request.
  Each retry logs one warning without credentials. The upload is still all or nothing: every
  attempt sends the whole signed body, and when all fail nothing is written.

### Fixed: the overview layout

- The summary fills the frame: its cards share the full height, each list shows as many rows as fit,
  and "+N more" appears only when rows are really cut. The warnings chart grows with its card.
- A card you may not read leaves no hole: with three cards, Needs attention takes the left at full
  height and the other two stack on the right; two cards sit side by side.
- A column that is n/a on every row (CPU and memory without metrics) is hidden, with one dim note;
  KIND gets the width of its longest value, or is dropped (and named in the header) when every row
  is of one kind.
- The look follows the rest of the app: thin frames with centred titles like the other panes,
  tiles and chips as plain text with a coloured number, and orange or red only where something
  needs a look.

### Fixed: small web details

- `:ctx` picker: wider, with a MODE column, so names and marks are no longer cut.
- Marked rows (space) look like k9s: the text in the mark colour on a faint tint, no frame.
- Every modal dims the page behind it more, in every theme.
- Roles dialog: one fixed height for every page, the open page highlighted, readable tables.
- Opening the admin console on a dev-mode server says why it is not there (no sign-in, no accounts) and how to start a server that has it.
- Clusters `ⓘ Columns (i)`: pages (Overview, Connection, Capacity, Access, Terms) with number keys and one fixed height. Each column has one short line, then its values as chips in the table's colours with what they mean and what to do. `i` with the mouse over a column opens that column's page. `/` filters across the pages.
- Users roles dialog, Columns page: the same layout, with STATUS values split into user rows and group rows. The stray comma before "sign-in wait" is gone. The guide shows both glossaries the same way.
- Roles dialog tables in the k9s table style: no cell borders or coloured columns, a bold head over a thin rule, ✓ green and × dim. The viewed group's column is tinted and the open tab is a calmer colour.
- The row edit modal (Users, Clusters) is a k9s menu: `<e> Edit connection` rows with a cursor bar (j/k, arrows, Tab, mouse), Enter or the key runs, and delete comes last in red. The facts read like the header (`Name:`), coloured as the table colours them.
- The delete dialog says "Dependents are deleted in the background." once, under the Propagation choice, not again in the question.
- Clusters access dialog: the Role column is wide enough for "k9w cluster admin", which was cut to "k9w cluster …".
- Users, group rows: ACCESS and STATUS show what k9w impersonates for the group on the primary cluster (the role groups of its access-table rows, such as k9w:admin or k9w:ns:<ns>:<role>, plus bindings of the group's own name). k9w:super-admin is no longer flagged "⚠ no RBAC binding" when the cluster binds only k9w:admin.

### Changed: the cluster overview reads at a glance

- **Summary first.** The overview opens on a summary that fits one screen: the tiles and four
  cards, each with its chart and the rows that fit. Opening a card (a click, `Enter` on the focused card, or `1`-`4`)
  shows its full list at its own address, `/ns/_/overview/<block>`; a tile or a chip opens it
  already filtered (`?only=failing`, `?only=<reason>`). `Esc`, Back and Forward work as for any
  view, and `Esc` returns to the summary with the card still focused.
- **A strip of tiles** above the cards: nodes ready, pods running, failing pods, Warning events in
  the last hour, CPU and memory with a small gauge. A tile is coloured only when it needs a look;
  a click opens the detail that says more ("Failing pods": Needs attention, failing pods only).
- **Needs attention** counts its rows by reason in chips above the list (click, or `c` to cycle);
  the worst reasons come first and restarts last, and a restart over an hour old is faded.
- **Namespaces**: CPU and memory have inline bars scaled to the largest namespace, the number
  beside; sorted by failing pods, then pods; namespaces without pods are dim.
- **Cluster & nodes**: CPU and memory as gauges of used against allocatable with a tick at the
  requests, a bar of the pods by phase, and the health as badges.
- **Warning events & changes**: columns per 5 minutes over the last hour above the lists.
- `GET /api/overview` adds `pods` (by phase), `warningTimeline` (12 slots of 5 minutes) and
  `cluster.allocatable` and `cluster.requests` (whole-cluster reports only), from the lists it
  already reads. `Restarts` rows now sort after every other warning, so the cap cuts them first.

### Changed: the admin console's Users and Clusters

- **One `edit` button per row.** In Admin > Users a user row had up to eight small buttons, and
  in Admin > Clusters a row had five. Each row now has one `edit` button. It opens an "Edit user"
  or "Edit cluster" modal with a short header (groups, 2FA and status; or name, server, mode,
  status, RBAC and mark) and every action of the row as a button with its key. A button, or its
  key pressed in the modal, runs what the table key runs: the same step-up, confirmations and
  errors. The modal dims the page and closes on Esc or a click outside, and Tab moves between its
  buttons. Group rows keep their buttons. The table keys are unchanged.
- **The groups tree is drawn as a tree.** Members show `├─`, and the last member of each group
  shows `└─`, as in XRay. Before, every member showed `└`. The glyph is still left out of the text
  that the filter and sort read.
- **Admin sections are reordered.** The order is now 1 Users, 2 Clusters, 3 Security, 4 Server,
  5 AI, 6 Backup, 7 Statistics, 8 Audit log: access first, then settings, then monitoring. A k9w
  cluster admin sees Users, Clusters, Statistics, Audit log. `/admin` still opens Users.
- **The cluster mark shows in more places.** The label and colour set with `m` now also show on
  the overview's cluster block and in a new MARK column of Admin > Clusters. Before, they showed
  only in the header, the picker and `:about`.
- **The Clusters notices are short.** There is one line per issue, and it starts with the cluster
  ids, for example `⚠ lab · RBAC manifest out of date — y view · apply with kubectl · mark
  applied`. A click on an id moves the cursor to that row.
- **`ⓘ Columns (i)` in Admin > Clusters.** It opens a glossary of every column and its values,
  and of the terms (primary cluster, access table, RBAC manifest, ceiling, Save anyway). The
  guide shows the same text. The Users role dialog (`i`) has a new Columns page.

### Fixed: follow-ups of the multi-cluster authorization test

- **A shared-identity cluster was refused for a while after every restart.** Its mode is kept in
  memory only, so until the monitor's first round it was served by impersonation, which its
  kubeconfig may not do (`403 … cannot impersonate resource "users"`). k9w now reads the mode of
  every remote cluster before it listens, in parallel, at most about 5 seconds each. A cluster
  still not known answers `503 cluster_checking` ("checking this cluster's credentials, try again
  in a moment") to the users it grants, on the API and the WebSocket, and sends nothing; the
  monitor reads it again every round. The mode is still not written to disk.
- **A refused credential left the old ceiling on show.** When a connection test of the stored
  credential, or the monitor's check, is refused by the API server with 401 or 403, a
  shared-identity cluster's ceiling is now marked unknown at once (nobody has access, as before)
  and Admin > Clusters says the credential was refused, instead of the ceiling read before.
- **`k9w user add` without `--password` could hang** when stdin was open but not a terminal (an
  ssh session, a CI step, a supervisor): it read stdin to its end to refuse a piped password. It
  now reads it only when it is a regular file, or a pipe or socket with data within 200 ms; a
  terminal or a character device such as `/dev/null` is not read.
- **A k9w cluster admin could add a row naming an administrator** (a viewer row for a super-admin,
  say). It gave nothing new, but the users list already hides administrators from cluster admins.
  A new or changed row that names a super-admin or a k9w cluster admin of any cluster is now
  refused with `403 access_names_administrator`, shown in the access dialog. Such rows a
  super-admin saved stay when a cluster admin saves the table with them unchanged.
- **The xray of all namespaces was refused for a user limited to namespaces** (`403`, a list across
  all namespaces its roles do not give), while the lists fan out per namespace. It now reads each
  of the user's namespaces the same way and shows nothing of the others.
- **A refusal caused by an out-of-date RBAC manifest now says so.** After a row changes on an
  impersonation cluster, its new role group is not bound until an administrator applies the
  manifest (k9w still does not apply it). While k9w knows the manifest is out of date, a `403` from
  the API server on that cluster keeps its status and adds "this cluster's RBAC manifest is out of
  date … a k9w administrator must apply it" to the message, on the REST API and the WebSocket.

### Fixed: `k9w cluster` and the install name

- **`k9w cluster add` and `test` asked about the wrong user.** The CLI always tested whether a
  credential may impersonate `k9w:install:local`, whatever the server's `--install-name`
  (`K9W_INSTALL_NAME`, or k9w's namespace in a pod), so a credential pinned to the real install
  user was reported as unable to impersonate (shared identity). It now reads `K9W_INSTALL_NAME`,
  then the pod's namespace, as the server does.
- **`k9w cluster rbac <id>`** prints the RBAC manifest of a cluster's access table from a shell, as
  Admin > Clusters > `y` does.
- **`k9w cluster access --set` saved rows above a shared-identity ceiling.** The CLI did not read
  the cluster's mode before saving, so it stored rows the web refuses (`access_above_ceiling`);
  the server still capped them. It now reads the mode and ceiling first and refuses them too.
- **A cluster named twice in one request is refused.** `?cluster=a&cluster=b` (or two
  `X-K9w-Cluster` headers) answered for the first value; it now answers 400 `bad_request`, as a
  query and a header that differ already did. The WebSocket upgrade ignored that conflict and
  opened on the primary cluster; it now refuses it the same way.
- **Editors could not open a shell on a cluster bound by k9w's manifest.** `k9w-edit` (the
  manifest of Admin > Clusters > `y`, the groups API and the Helm chart) left out the `get` on
  `pods/exec`, `pods/attach`, `pods/portforward` and `pods/proxy` that the built-in `edit` grants
  in the rule it shares with Secrets. A shell is a WebSocket upgrade, a GET, so Kubernetes refused
  it (`cannot get resource "pods/exec"`). The role now has that `get`, still with no Secrets.
  Apply the manifest (or upgrade the chart) again.

### Added: shared identity for kubeconfigs that cannot impersonate

- **A remote cluster whose credentials may not impersonate now works.** k9w tells it apart
  automatically (on add, test, edit, every 5 minutes and after a refused write) and serves it in
  shared-identity mode: every user calls it as the kubeconfig, and k9w enforces each user's role
  itself, in the client transport under every path (REST, writes, watches, logs, shells, port
  forwards, the assistant's tools, the overview, `:can-i`). The cluster list, `k9w cluster list`
  (new MODE column), the connection test, the picker and the access dialog say "shared identity"
  and warn that the cluster's Kubernetes audit log shows only the kubeconfig's name.
- **A ceiling per namespace.** What the kubeconfig can do is read with SelfSubjectRulesReview per
  namespace and cluster-wide; a role can only be given where the kubeconfig has all it needs. The
  access dialog greys out the others with the reason, and the API refuses them with
  `400 access_above_ceiling`, for super-admins and cluster admins alike. Rows saved before the
  ceiling dropped are kept, marked (`accessExceeds`) and capped. An unknown ceiling gives nobody
  access. Namespaces the kubeconfig cannot read are hidden.
- **The RBAC manifest** of such a cluster has no impersonation bindings; it says what the
  kubeconfig would need for the rows above its ceiling.

### Changed: `k9w:super-admin` and per-cluster k9w cluster admins

- **`k9w:admin` is renamed `k9w:super-admin`.** The upgrade migrates the name everywhere it is
  stored: the users file or Secret (rewritten once at start, logged as `upgrade: members of
  k9w:admin are now members of k9w:super-admin`), the group allowlist (`--groups`, `K9W_GROUPS`,
  `auth.groups`), the access tables, the AI configuration (file, Helm values and the stored
  document), and backups made by an older release. The old name is still accepted on read, and
  `k9w user add --group k9w:admin` stores `k9w:super-admin` with a note on standard error.
  The group impersonated for an admin row on all namespaces keeps the name `k9w:admin`, so the
  bindings already applied (`rbac.defaultBindings`, generated manifests) keep working.
- **`k9w:app-admin` is removed.** Its members keep their accounts and access rows but lose the
  group; the upgrade logs a warning naming them (`upgrade: k9w:app-admin no longer exists`) and
  records a `user_groups` audit line. Settings, AI, backups, adding clusters, cluster
  credentials, the primary kubeconfig and the group allowlist are now for `k9w:super-admin`
  only. To keep someone administering a cluster, give them the new `cluster-admin` row there.
  `k9w user add` with `k9w:app-admin` as the only group fails; with other groups it is dropped.
  An AI `allowedGroups` list that held nothing but the old names becomes `[k9w:super-admin]`,
  never the wider defaults.
- **New access role `cluster-admin`: the k9w cluster admin** (not the Kubernetes ClusterRole
  `cluster-admin`). Only a super-admin gives it (a user or group row, all namespaces). On that
  cluster only, the account:
  - has the ClusterRole `admin` and `k9w-cluster-read` (nodes, namespaces, volumes read) through
    the impersonated group `k9w:cluster-admin`; k9w refuses it `kube-system`, the protected
    namespaces and every RBAC, admission or cluster-scoped write;
  - creates accounts and gives `viewer` or `editor` rows in listed namespaces, and resets, locks,
    signs out or deletes accounts whose every right is on its clusters;
  - renames, labels, colours and tests the cluster, and sees its audit events and statistics,
    filtered on the server. Other admin sections are hidden and refused.
- Every Kubernetes action's audit line now notes `cluster=<id>`, the primary cluster too.
- `/api/me` has `superAdmin` and `adminClusters`; `POST /api/admin/users` takes `access`.
- **Upgrade note:** nothing to do for super-admins. Before upgrading, list the members of
  `k9w:app-admin` (`k9w user list`) and decide which clusters each should administer. After the
  upgrade, give them `cluster-admin` rows (Admin > Clusters, `x`) and apply the cluster's RBAC
  manifest (`y`, the primary cluster too: the chart does not bind `k9w:cluster-admin`). Scripts
  that check for the group name `k9w:admin` in `k9w user list` or `/api/me` must look for
  `k9w:super-admin`. A downgrade to an older release does not know `k9w:super-admin`: restore a
  backup made before the upgrade instead.

### Changed: the user guide is English only and shows what you can do

- The in-app guide (`:guide`) no longer has a Vietnamese version: the `L` key, the language
  hint and the saved choice are gone (a stored `k9w.guide.lang` is removed on the next load).
  The assistant still answers in the language you write in.
- The guide shows only what you can do: sections, paragraphs and key rows that need a higher role
  than your highest one on any cluster, or a feature the server has off (writes, shell, port
  forwarding, Secret reveal, the assistant, passkeys, sign-in in dev mode), are left out of the
  contents, the text and the search, with one dim line under the contents saying why. A viewer
  no longer sees `ctrl-d` or `s` (scale) in Lists; a k9w cluster admin sees its four admin
  sections and not the super-admin keys. Sections are numbered as shown; a link to a hidden
  section is plain text. `/api/me` has `topRole`, the highest access-table role on any cluster.
- The guide is up to date with this release: the cluster overview (its four blocks, what needs
  attention, `r`), `k9w:super-admin` and the k9w cluster admin (the `cluster-admin` row, the
  sections each sees, adding scoped accounts, the upgrade from `k9w:admin`/`k9w:app-admin`), the
  backup storage settings keys, recent namespaces per cluster, the cluster label in its colour,
  and two-factor set-up started again in a second tab.

### Changed: dropdowns in k9w's own look

- Every dropdown of the web UI was the browser's own `<select>` or `<datalist>` pop-up (white,
  rounded, the system font). They are now k9w's: monospace, square, framed in the theme's
  colours, the highlighted row in the table cursor colours, in every theme. This covers the
  access table (subject, role, and the name and namespace suggestions), the cluster forms'
  colour and context, the delete dialog's propagation, the port forward dialog, the audit log's
  filters, the role info dialog and the AI page (provider type, effort, metrics authentication,
  group to add). Keys: `Enter`/`Space`/`↓` open, `j`/`k` or the arrows move, `Enter` picks, a
  letter jumps, `/` filters a long list, `Esc` closes the list without closing the dialog. The
  list opens above the dialog, stays inside the window and scrolls when long.

### Added

- Admin > Backup: `c` opens the object storage settings, for members of `k9w:super-admin`. In local
  mode every setting of the scheduled backups is editable there like Security and Server (web
  values override the flags; `r`, `u`, `s`, `d`), including the access key: the secret is stored
  sealed next to the users file (`backup-s3-credentials.json`, under the assistant's key) and never
  shown again. `t` tests the values on screen by writing, listing and deleting a probe object
  under the prefix. A save restarts k9w in-process. In a cluster the page is read-only, with the
  source `helm` and the Helm values to copy. New flag `--backup-enabled` (`K9W_BACKUP_ENABLED`)
  pauses the scheduled backups without dropping their configuration. Audit actions
  `backup_settings` and `backup_storage_test`.
- k9w opens on a **cluster overview** (`:overview`, `:ov`, `:home`, or a click on the cluster
  name in the header), also after a cluster switch; deep links and bookmarks still open their own
  page. Four blocks: what needs attention (crash loops, image pull errors, OOM kills, long
  Pending pods, frequent restarts, workloads short of ready replicas, NotReady or cordoned nodes,
  Pending PVCs, failed Jobs), one row per namespace (pods, failing, workloads, CPU, memory), the
  cluster and its nodes with the diagnostic's health line, and the Warning events and changes of the
  last hour. `1`-`4`, `Tab`, `j`/`k`, `/` and `Enter` (the object in its list, the cursor on it) or
  `d`; read again every 10 s while visible. It is `GET /api/overview`, read as the user; an account
  limited to some namespaces is counted over those only. See
  [keybindings](docs/keybindings.md#cluster-overview-overview) and [API](docs/api.md#appendix-l-cluster-overview).

- `k9w cluster look <id> [--label L] [--color C]` shows or sets the label and colour of a cluster
  from a shell (`default` is k9w's own; `""` removes one), and `k9w cluster add` takes the same
  flags.
- The console's add and edit forms of a cluster have the label and colour, and both now show
  wherever the cluster is named: the header, the `:ctx` picker (whose filter finds a label) and
  `:about`.

### Changed: the cluster name in the header opens the overview

- A click on the cluster name in the header opens the cluster overview; the cluster picker is the
  `⇄` button next to it (and `:ctx`, as before).

### Changed: `helm uninstall` now deletes k9w's data

- `helm uninstall` removes everything k9w stored in the cluster: the state Secrets (`k9w-users`,
  `k9w-keys`, `k9w-ai`, `k9w-clusters`, `k9w-logins`, `k9w-activity`, `k9w-stats`, `k9w-ai-usage`,
  `k9w-portforwards`, `k9w-challenges`, `k9w-conv-0` … `15`) and the volumes the chart created. A
  `pre-delete` hook Job does it with a Role limited to those names. Upgrades and rollbacks still
  delete nothing. New value `uninstall.keepData` (default `false`).
- **Upgrade note:** until now `helm uninstall` kept all of this. After upgrading to this chart it
  does not. To keep the data across an uninstall, upgrade with `--set uninstall.keepData=true`
  (or uninstall with `--no-hooks`). Set it too if you install over kept data with
  `helm install --atomic` or a Flux install remediation, which uninstall on failure. Back up
  first (`k9w backup`). Releases not yet upgraded behave as before.
- What no uninstall can remove (backups in object storage, RBAC applied by hand on this or added
  clusters, your own Secrets and claims) is listed in docs/deploy.md "Uninstall", with the
  commands for installs without Helm. `hack/uninstall-e2e.sh` tests it on kind.

### Security: the web identity token is never one the API server accepts

- k9w now checks the audience of the web identity token itself (at start and before each
  exchange with STS), not only the chart: it refuses no audience, the default API audiences, the
  token's issuer and the audiences of the pod's own ServiceAccount token. New: `--api-audiences` /
  `K9W_API_AUDIENCES` (CLI `--s3-api-audiences`) and `backup.objectStorage.webIdentity.apiAudiences`
  to name your API server's `--api-audiences`.
- **Upgrade note:** hand-written manifests or a Kustomize patch that project the token with an
  API server audience now stop k9w at start. Project it with the audience of your identity
  provider (`sts.amazonaws.com`).

### Changed: minimum memory limit

- The chart refuses `resources.limits.memory` below `128Mi` (the default stays `192Mi`; no limit
  is still allowed), and k9w logs a warning when its cgroup limit is below that.
- **Upgrade note:** an upgrade with a lower limit now fails; raise it, or remove it.
- Admin > Users: `i` (or `ⓘ Roles`) shows what a group can and cannot do, its access per cluster,
  what the STATUS and ACCESS warnings mean, the access-table roles and a comparison of the four
  built-in groups. The user and add-members dialogs offer it beside each group.
- Admin > Users: the "Add members" dialog of a group can make a new user (`<New user>`, or `a`).
  The add-user dialog opens with the group ticked, the enrollment link is shown once, and the
  members dialog then lists the new account as added.

### Fixed

- The namespace hotkeys `<2>`-`<9>` remember recent namespaces per cluster: another cluster no longer offers the primary cluster's namespaces. The colour stripe over the header is gone; the label in the header carries the colour.

- Setting up an authenticator app no longer refuses every code when k9w is open in another tab of the same browser (for example an admin tab and a new user's enrollment link): starting again shows the secret already pending instead of making a new one.

- Keys typed while a view was being loaded for the first time (rollout history, logs of all
  pods, bookmarks, port forwards, the AI section of the admin console) acted on the view that
  had been there: `d`, `ctrl-d` or `Enter` could hit the row under its old cursor. They are now
  dropped; `Esc` goes back. While any view loads, `Enter` no longer goes back.
- Releases attach the `k9w` program for Linux, macOS and Windows (amd64 and arm64), so that
  `k9w port-forward` can be used without building from source: archives, `SHA256SUMS` with a
  cosign signature (keyless), an SPDX SBOM per platform and build provenance
  ([download and verify](README.md#download-the-k9w-program)). The TCP port forward dialog
  links to the releases page. `make dist` builds the archives locally.

### Fixed

- The divider next to the assistant could report the wrong width to screen readers
  (`aria-valuenow`) when it appeared before the panel had loaded.
- The `in=` count of a port forward (its audit line and `:pf`) could miss the last bytes sent to
  the pod, even read `0`, when the pod answered and the forward ended right away.
- Keys typed right after opening a dialog for the first time (bulk delete, set image, drain, port
  forward and others, which are loaded on first use) acted on the list behind it: `3` Enter could
  switch namespace and open a row, and the dialog then came up empty. They are now held and typed
  into the dialog once it is there, and `Esc` cancels the opening.
- The assistant's lists of conversations (welcome screen, `/history`, the full-screen sidebar)
  could show two conversations of the same second in the wrong order, so the one just left was
  not first.
- A cluster health check that ended after a newer one could put its old result back: a cluster
  that was just found down could read as reachable again until the next check, and the other
  way round.

### Changed

- The user guide (`:guide`, English and Vietnamese) covers the current features by task, with new
  subsections for common tasks, clusters and health, filters, bulk actions, related objects and
  rights, and the YAML editor. The guide window is redesigned for reading and finding: a contents tree
  that opens the current section only, summaries with how-to steps and key tables, search (`/`, `n`,
  `N`), links between sections (`f`, `Enter`, `Backspace`), a position line and progress bar, a narrow
  layout, and `?` then `g` opens the section of the view you are in.
### Security: only k9w:admin gives cluster rights

- **Access tables:** a `k9w:app-admin` may now add, change or remove only `viewer` rows and rows
  with no namespace. Every `editor`, `admin` or `custom` row, in any namespace, needs `k9w:admin`.
  The same line decides which accounts and groups an app admin may no longer change.
- **Cluster connections:** adding a cluster, changing its kubeconfig, server, credential or TLS
  settings, and changing or confirming the primary cluster's `kubeconfig` and `context` settings
  need `k9w:admin`. App admins keep display names, header labels and colours, and the tests.
- **Enrollment links no longer survive a promotion:** when an account gains `editor`, `admin`,
  `custom` or `k9w:admin` rights in the console, its pending link and temporary password stop
  working and its sessions end. If it had not finished enrolling (or had one of those pending),
  the administrator making the change gets a new link, shown once (`promoted` in the API).
- The assistant's proposal card cannot be confirmed when its permission check fails ("could not
  check permission, try again"). A Helm rollback card now checks every write the rollback makes,
  not only the release Secret.
- **Upgrade notes:** existing tables, accounts and settings keep working; nobody loses access.
  App admins who added clusters or gave editor or admin rows in team namespaces need a member of
  `k9w:admin` for that now (add one in Admin > Users, or on the host with `k9w user`). People are
  signed out once when they are given such rights. An account that had already enrolled keeps its
  password and second factor: if an app admin may have enrolled it for someone else, reset both
  (Admin > Users, `p` and `t`) before giving it rights. `k9w cluster access --set` and a backup
  restore do not replace links; use `k9w user link <name>`.

### Security: k9w:app-admin cannot take over a cluster administrator


- A `k9w:app-admin` who is not in `k9w:admin` could make a user in `k9w:admin` and keep its
  enrollment link, add the group to a user, or reset the password and second factor of an
  administrator. Now only `k9w:admin` may create, change, delete, reset, sign out or unlock an
  account with cluster-admin rights (`k9w:admin`, or through an access table: `admin` or
  `editor` on all namespaces or in `kube-system`, or a custom group). Others get
  `403 cluster_admin_required` and the console shows those accounts read-only.
- **Backup export, check and restore (file and bucket) now need `k9w:admin`:** a backup holds
  every account and the signing keys. `k9w:app-admin` keeps the status and "run now". If only
  app admins did backups, add one of them to `k9w:admin` (`k9w user` on the host has no limit).
- **Access tables:** a `k9w:app-admin` could give itself `admin` in a cluster's table. Only
  `k9w:admin` may now add, change or remove a row that grants cluster-admin rights, delete a
  cluster whose table has edited rows of that kind, create a group, delete a group with such a
  row, or change the group allowlist. (The entry above narrows what app admins keep to viewer roles.) `k9w cluster access` on the host is not limited.
- Fixed a data race in the `exec.start` audit record of a shell that ends as it opens.
### Advanced tools (assess-1 WP12)

- TCP port forwarding: the port-forward dialog has a `Type` field, and a TCP forward is used with
  the new `k9w port-forward` command, which listens on a loopback port of your computer and tunnels
  every connection through k9w. Same gates, limits, audit (`proto=tcp`) and ends as an HTTP
  forward. `:pf` has a new `TYPE` column. A proxy in front of k9w must pass WebSockets and the
  `Authorization` header on `/_pf/_tcp`.
- `:can-i` (`:cani`): what you may do in a namespace, or one check
  (`:can-i delete pods`). Administrators can add `--as <user>` for another k9w account
  (`GET /api/cani`, new audit action `access_check`).
### Assistant over the socket

- A question sent right after the answer's end no longer fails with "an assistant turn is
  already running on this connection".

### Sign-in

- Over plain `http://`, WebKit browsers (Safari) refuse the session cookie. The sign-in screen
  now says so instead of coming back empty; use `https`, Chrome or Firefox.

### Clusters

- An administrator can give each cluster, the primary one included, a short label and a colour
  (Admin > Clusters, `m`): the header shows them, so that production does not look like a lab
  cluster.

### Assistant

- A proposal card for a change your Kubernetes permissions do not allow says **not allowed** and
  cannot be confirmed (it used to ask for a step-up and then answer `403`).

### Backups

- The default STS endpoint of a web identity is `sts.<region>.amazonaws.com.cn` in the AWS China
  regions (it was the global domain, which does not exist there).

### Helm chart

- New values `execMaxLifetime`, `maxShellsPerUser`, `streamRecheckInterval` (the flags of the
  stream limits), `extraEnv`, `extraVolumes`, `extraVolumeMounts`,
  `serviceAccount.name` (run as an existing account) and `terminationGracePeriodSeconds`.
  `resources` is checked for typos; requests and limits can still be changed or removed.
- **Upgrade note:** the chart now refuses a `backup.objectStorage.webIdentity.audience` that an
  API server accepts (`https://kubernetes.default.svc…`, `api`, `k3s`, `rke2`, GKE's, or empty).
  Use the audience of your cloud's identity provider (`sts.amazonaws.com`).
- The docs and install notes said the AI provider is unreachable without
  `networkPolicy.ai.enabled`. On the default values it is reachable on 443: the API server rule
  allows any address until `networkPolicy.apiServer.cidrs` is set.

### Security: passwords, sessions and passkeys

- **No more initial passwords.** `k9w user add` and the console's add and reset-password now
  give a one-time enrollment link (72 hours); its owner chooses the password and sets up the
  second factor. New: `k9w user link <name>`.
  **Scripts that pipe a password to `k9w user add` must add `--password`** (without it the
  command fails and says so). **API:** `POST /api/admin/users` and `.../reset-password` answer
  `{user, enroll}` and refuse a `password` field. Existing accounts and temporary passwords keep
  working as before.
- Common or very simple passwords, and passwords containing the username, are refused when a
  password is set. Stored passwords are not affected.
- **The idle timeout is now 30 minutes by default** (was 12 hours); the absolute limit stays 12
  hours. To keep the old behaviour set `session-idle-timeout` (console, flag, or chart
  `auth.sessionIdleTimeout`) to `12h`. A value you set before is kept, and so is the old
  chart value with `helm upgrade --reuse-values`.
- New `:sessions`: see where you are signed in and end the other sessions.
- **Passkeys:** user verification (PIN, fingerprint, face) is required to register one and to
  step up with one. A passkey added earlier without it still signs in after the password but
  cannot confirm actions. A passkey whose counter goes backwards is now disabled for every
  holder and the account's sessions end (before, only the lagging device was refused).
- k9w warns, at start and in the Users section, when a change of host name left passkeys
  unusable, and before `external-url` is changed in the console. Passkeys work for the whole
  host: give k9w a host name of its own.
- **Downgrade limit:** an older k9w disables accounts with a passkey or a pending enrollment
  link, and cannot restore backups made by this one
  ([docs](docs/deploy.md#rolling-back-to-an-older-release)).
### Multi-cluster and network policy (assessment 1, WP6)

- **The cluster k9w runs in is recognised by its certificate** (authz-2). Adding it again under
  another id escaped the protected namespaces when the credential could not read
  `kube-system` (the one the RBAC manifest makes cannot). k9w now compares the certificate the
  remote API server presents with the primary's CA and serving key; readable `kube-system` UIDs
  still decide. **Upgrade note:** a cluster that answers but cannot be told apart (plain `http`,
  or the primary's identity unknown) is refused when added or edited, with "k9w cannot tell
  whether this is the cluster it runs in"; a stored cluster is checked by the monitor, and until
  its first check the protected namespaces apply to it as on the primary. A stored record found
  to be the home cluster is refused and the console says to remove it.
- **Testing a new cluster needs the two-factor step-up**, like adding one (authz-8). The console
  asks for it.
- **One message for every connection failure before a TLS server answered** in the cluster test
  and in the AI model-list and check probes (authz-8, ai-9): refused, no answer, an unresolvable
  name and a non-TLS server no longer tell a port scan apart.
- **Network policy:** the IPv4-compatible IPv6 range `::/96` is unwrapped and judged as the IPv4
  address it carries, `0.0.0.0/8` is refused, and a host spelled as a legacy number
  (`2130706433`, `0x7f000001`, `0177.0.0.1`, `127.1`) is judged as the address it spells
  (r2web-5). The deny lists (`--cluster-deny-cidrs`, `--ai-deny-cidrs`, Helm `clusters.denyCidrs`,
  `ai.denyCidrs`) accept the word `private` for 10/8, 172.16/12, 192.168/16, 100.64/10 and
  fc00::/7.
- **A cluster's server URL may not have a path** (`https://host:6443` only). Stored clusters
  with a path keep working; editing one asks for a URL without it.
- **`k9w user delete` (CLI) while a single server runs:** the server reads the clusters store
  again within seconds and before each change of its own, so a deleted account's access rows
  neither keep applying nor come back (authz-5).
- **PersistentVolumes bound to a claim in a protected namespace are hidden** from people who may
  not reach that namespace: left out of the table, and their YAML and describe answer 404
  (authz-7).
- **`--protected-namespaces` adds to k9w's own namespace** in a cluster instead of replacing it
  (authz-9). **Upgrade note:** an install that set a list without its own namespace now protects
  that one as well; `-` alone still turns protection off. The effective list is logged at start.
- **Opening k9w at its `--listen` address** redirects a page load to the external URL instead of
  showing a sign-in that always answered "403 cross-origin request refused" (r2web-1).
- **Sign-in rate limit per IPv6 /48:** next to the bucket per /64, every /48 has a bucket 8 times
  larger that its /64s share, so rotating /64s no longer escapes the per-address limit (r2web-4).
### Filter, sort and logs

- `/` takes regular expressions in lists and logs (`/^(web|db)`, `/-[0-9]+$`, `/-r web.1`). Plain
  text stays a substring match. A filter with `^ $ * + ? | ( ) [ ] { }` or `\` is now read as an
  expression: escape them (`\(`) to search for the character. The engine never backtracks.
- `Shift-c` and `Shift-m` sort pods and nodes by CPU and memory.
- `Shift-l` on a pod follows the logs of all its containers, each line prefixed with the container
  name. The logs container picker offers it too.
### Bulk actions

- Resource lists mark rows with `Space` (`Ctrl-Space` a range, `Ctrl-a` all shown, `Ctrl-\`
  clears; also `Ctrl-click` and `Shift-click`). `Ctrl-d`, `Ctrl-k`, `s`, `r` and, on nodes,
  `c` `u` then act on every marked row. The confirm dialog names the count and the namespaces
  and asks for the typed count; each object is one ordinary write with the usual checks and its
  own audit line, and the dialog shows how each went.
- Delete offers the propagation choice: Background (default), Foreground or Orphan. The API
  takes `propagationPolicy` on `DELETE /api/object/...`.
- `/api/me` names the protected namespaces to administrators.
### Navigation between related objects (assessment 1, k9s-ux-5, k9s-ux-6)

- `Shift-x` on a pod, Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, CronJob or Service,
  or `:xray <resource> [namespace|all]`, shows the k9s XRay tree down to the containers, with
  the ServiceAccount, ConfigMaps, Secrets and claims each pod names. It is read-only, read with
  your own permissions, leaves protected namespaces out, and never reads the referenced objects.
  New read endpoint: `GET /api/xray/...`.
- `Shift-j` jumps from a row to its controlling owner.
- `Enter` on a CustomResourceDefinition lists its objects, and on a CronJob the Jobs it
  controls (both opened Describe before; `d` still describes).

### Security and UX (web)

- Bidi and zero-width characters in cluster text are drawn as marks (`‹U+202E›`) in tables,
  describe, YAML, decode, logs, drain and diagnostic texts and the editor. A copy reads as what
  is shown; a saved log (`Ctrl-s`) keeps the raw lines.
- Decoded Secrets and Helm values are hidden after 60 seconds without input, or when the tab is
  hidden.
- Signing out, or signing in as another account, drops the recent namespaces, the last
  conversation id and the usage history from the browser. Bookmarks are now kept per account;
  the old browser-wide list goes to the first account that signs in after the upgrade.
- A namespace that does not exist says so and is not added to the quick keys. An address k9w
  has no page for answers `404` (it was `200`) and the app says where it went.
- Static files are compressed (brotli, gzip); `Permissions-Policy` is sent; the web manifest
  has its own content type; `/healthz` and unknown API paths are `no-store`.
- The first page load asks `GET /api/session`, so the sign-in screen logs no `401`.
- Cluster display names may not hold invisible or text-direction characters, or repeat
  another cluster's name. Stored names stay until they are changed. The cluster picker shows
  whole ids, and the header follows a rename.
- Pages have a heading for screen readers, a "Skip to the view" link, and a layout that fits a
  phone.
### State, backup and administration

- A state Secret that reaches its 1 MiB limit now answers `507 state_full` instead of a generic
  error, administrators are warned at 80%, and the credential fields of a cluster have size
  limits (CA 64 KiB, client certificate 32 KiB, key and token 16 KiB; checked when sent).
- An assistant turn is saved before the answer is reported done, connecting to a provider gives
  up after 10 s, and a turn stopped before the model said anything is audited as a failure.
- Restoring a backup keeps today's assistant usage, so it no longer refunds daily limits.
- **New exports need a passphrase with at least 6 different characters.** Opening existing
  backups is unchanged. A checked backup waiting for its restore belongs to the account that
  uploaded it. The audit line of a restore is no longer `<invalid>`, and a failing prune of old
  backups shows in the header diagnostic and the backup status.
- The listen host can be changed on the same port. Settings changes and rollbacks are audited
  with old and new values.
- Settings this release does not know are kept and ignored instead of dropping every saved
  setting; the admin console lists them, and says when a settings file was set aside. Releases
  before this one do not do this: see "Rolling back to an older release" in docs/deploy.md.
- `k9w user` commands that change something, and `k9w backup`, refuse while a restore holds the
  lock. `k9w restore` says so when the data directory is missing, and "not known" when it cannot
  tell this installation's address.
- Drain: each retry against a disruption budget is shown with its reason and attempt number; one
  drain of a node at a time (`409 drain_running`); uncordoning the node stops the drain; the
  audit has a start line, the reason of an incomplete drain and the pods left or blocking.
- A request that cannot reach a cluster has it checked at once, and rows that stopped updating
  are dimmed.
- Cluster add, update and test calls refused by validation no longer count against the limit of
  5 a minute.
### Release and supply chain

- Images and releases are published only after CI (tests, govulncheck, npm audit, chart
  checks) and every e2e mode pass on the same commit. The release page appears after the
  tag's image is pushed and signed. `edge` moves only if the commit is still the branch tip.
- The Helm chart attached to a release is signed with cosign (keyless), and each platform
  image now has its SLSA v1 build provenance attested. How to check both:
  [docs/security.md](docs/security.md#verify-the-chart).
- govulncheck and npm audit also run weekly. Renovate can update the Dockerfile base images
  (now `tag@sha256`) and the tool versions pinned in the Makefile, workflows and scripts, and
  waits 3 days after a release.

### Fixed (chart)

- **`helm upgrade --force` and `helm rollback --force` no longer wipe k9w's state.** The chart
  listed the 26 `k9w-*` Secrets, empty, in every release, so a forced operation replaced them:
  every account, TOTP enrolment, key and cluster was gone. It now leaves existing Secrets out
  of the release and creates missing ones in a hook, and an admission policy
  (`stateGuard.enabled`, Kubernetes 1.30) refuses any other request that would empty or delete
  one. Upgrading is safe: existing Secrets keep their data. Two things change: `helm rollback`
  to an earlier chart version fails once with `no Secret with the name ... found` (run it again,
  without `--force`), and deleting a state Secret by hand needs the annotation
  `k9w.io/allow-wipe=true` or an uninstall first. Whoever deploys needs the right to create
  the cluster-scoped `ValidatingAdmissionPolicy` and its binding (or set
  `stateGuard.enabled=false`), and a Kustomize overlay for Kubernetes 1.29 must remove them
  from the base (docs/deploy.md "What protects the state").
- Re-installing under another release name in the same namespace after `helm uninstall` works.
  A second release beside a running one is still refused.

### Changed (chart)

- The memory request is 96Mi instead of 32Mi (the limit stays 192Mi). If you lowered
  `resources.limits.memory` below 96Mi, set `resources.requests.memory` too; with
  `--reuse-values` the old request stays.
- The install notes and docs now say plainly that the default NetworkPolicy does not restrict
  egress, and give a strict example. They warn when an Ingress or HTTPRoute is used with an
  empty `trustedProxies` (all users then share one sign-in limit), and about a plain-HTTP
  `NodePort` or `LoadBalancer` Service and the memory limit on large clusters.
- New values: `networkPolicy.dns.ports`, `podDisruptionBudget`, `strategy`,
  `topologySpreadConstraints`, `startupProbe` (on by default) and `stateGuard`.
- `securityContext.runAsUser: 0` is refused, and so is an age recipient with a bad checksum
  (`backup.objectStorage.recipients`), which before passed the schema and crashed the rollout.

### Changed

- The YAML editor now replaces the object (an update with its `resourceVersion`, as
  `kubectl edit` and k9s do) instead of server-side apply. A line you remove is removed, the first
  edit of an object made with `kubectl apply` no longer conflicts, and there is no "Force" any
  more: when someone else changed the object, nothing is written and you choose to reload or
  compare. Unknown or duplicate fields are refused. Saving needs the `update` RBAC verb (the
  `k9w-edit` role has it; add it to custom roles that only grant `patch`). Assistant proposals
  are still server-side applied.
- Schema and validation errors of the API server are shown as one readable line.
- Describe, YAML and the editor show `[deleted]` when the object they show is deleted.
- An account with the viewer role sees no write, shell or port-forward hints, and `[RO]` in the
  header; `?` marks those keys. The keys still reach the server, which refuses them.
- `?` lists every command, as far as the server and the account have it.
- A status line message no longer follows you into another view.
- Shell and log errors are plain words ("the container is not running"), without status numbers.
- When the Kubernetes API stops answering, lists say `[stale 12s]` and keep trying, a new view
  says it is still waiting, and the header recovers within seconds of the cluster. New `/ws`
  frame `stale`.
- Events are newest first by default and show a COUNT column.
- On a narrow screen lists drop the less useful columns and keep NAME, STATUS and READY; `w`
  shows all of them.
### Streams: shells, logs and watches

- Open shells, log follows and watches are checked against the cluster's RBAC again
  (`--stream-recheck-interval`, 60 s); what is no longer allowed is closed.
- A logout, a password or passkey change and a user or group change end the open sockets
  concerned at once (on the replica that handled it; others within 60 s).
- A step-up no longer ends the shells and log follows of other tabs. Nothing new can start
  on the replaced session; port forwards still end.
- Closing a shell now ends its processes in the container (Ctrl-C and end of input), instead
  of leaving them running.
- New limits: every shell ends after `--exec-max-lifetime` (4 h), and one user has at most
  `--max-shells-per-user` (8) open. **Upgrade note:** long-running shells are now cut at 4 h;
  raise the flag (up to 24 h) if you need longer. The Helm chart has no values for these three
  flags yet, so a chart install runs with the defaults.
- Resizing the window no longer restarts a shell's idle timeout; only input does.
- A large paste into a shell is split into small frames instead of closing the socket. The
  server refuses a stdin frame over 32 KiB.
- Audit: shell records carry a session id, the end reason, the duration and the exit code
  (never what was typed or printed); reading a log is recorded as `logs`. A shell the cluster
  refused is now one `exec_start` record, without an `exec_end`.
- The process row budget for cached tables is 200,000 rows (was 250,000): the old one did not
  fit the chart's 192Mi. With many users on very large tables, `too_many_watches` comes sooner.

### Added

- Unlock: `k9w user unlock <name>`, the `u` key and an `unlock` button in the admin console's
  Users section (with a line naming the accounts that wait), and `GET /api/admin/signin`.
  `passwd` and `reset-2fa` clear the waits too. After signing in, the page says how many failed
  sign-ins the account had since the last one.
- A warning (log, admin console, `:diag`) when a peer sends `X-Forwarded-For` or `Forwarded`
  without being in `--trusted-proxies`; its limit per address is relaxed meanwhile.
- Node actions: cordon (`c`), uncordon (`u`) and drain (`r`) with a dry-run plan and live
  progress; a node that runs pods of a protected namespace is drained by `k9w:admin` only.
- Rollout history (`h`) and undo for Deployments, StatefulSets and DaemonSets; set image (`i`);
  CronJob trigger (`t`) and suspend/resume (`s`). All behind `--read-only=false` and step-up.
- Port forwarding (`--feature-port-forward`, `Shift-f`, `:pf`): an HTTP and WebSocket proxy to a
  pod or Service port, served in a sandboxed opaque origin, optionally on its own host
  (`--port-forward-origin`).
- Passkeys (WebAuthn) as a second factor equal to TOTP, for sign-in and step-up (`:passkeys`).
- Label (`/-l app=web`) and fuzzy (`/-f`) filters; logs of all pods of a workload or Service
  (`l`); bookmarks of views (`Shift-b`, `:bm`).
- Several replicas in a cluster (Helm `replicaCount`, up to 10), without a database. What must
  hold on every replica is kept in Secrets of the release namespace, with one replica too (see
  Changed): sign-outs, lockouts, settings, statistics, the assistant's token limits and
  conversations, port forwards and passkey challenges. A restart, a rollout or a new pod loses
  nothing but a running assistant turn and at most about 30 seconds of counts, and the admin
  console shows one set of totals.
- Audit sinks: a webhook (`--audit-webhook-url`) and, with one replica, a file on a volume
  (`--audit-file`, Helm `audit.persistence`). With several replicas the chart refuses the data
  and audit volumes, and the Audit page shows the recent events of one replica and where the
  full log goes.
- Backup and restore of the whole state, in one passphrase-encrypted file
  ([ADR 0016](docs/decisions/0016-backup-restore.md)):
  - `k9w backup` and `k9w restore`: the keys, accounts, assistant settings and API keys, remote
    clusters, statistics, usage counts, in local mode `settings.json`, and the stored AI conversations
    only when the admin includes them (`--include-conversations`, the export dialog's
    checkbox, Helm `backup.objectStorage.includeConversations`;
    [ADR 0019](docs/decisions/0019-backup-conversations-opt-in.md)), with a manifest and reference Helm values. Argon2id with a
    passphrase of at least 16 characters, XChaCha20-Poly1305 in 1 MiB chunks. A restore checks
    the file (format, SHA-256 of every part, complete set, integrity with its own keys, k9w
    version), shows what changes (`--dry-run` stops there), asks for the namespace, saves a
    safety backup, then replaces everything and signs everyone out. Running pods answer
    `503 restore_in_progress` meanwhile, cut live streams and port forwards, refuse writes of
    the replaced state, and reload by themselves (or exit to be restarted if they cannot). A
    damaged safety backup restores with `--force`. The preview names the installation a backup
    comes from. It works in local mode, in the pod and from a kubeconfig, and across
    environments (local and cluster, another namespace or cluster). Audit actions
    `backup_export` and `backup_restore`.
  - Admin console **Backup** section (`8`, `:backup`): export (`e`) downloads a backup; import
    (`i`) uploads one (at most 64 MiB, held in memory only), shows the preview with a warning
    when the backup comes from another installation, and restores after the typed namespace and
    a new step-up; the safety backup downloads before anything is written, then everyone is
    signed out. Needs `k9w:admin`, CSRF and a step-up; the check is single-use, bound to the
    sign-in and expires after 10 minutes. Audit action `backup_preview`.
  - Scheduled backups to S3-compatible object storage
    ([ADR 0017](docs/decisions/0017-object-storage-backups.md), Helm `backup.objectStorage`,
    `--backup-s3-*`; off by default; AWS S3, MinIO, Ceph, R2, and GCS with HMAC keys). The
    backups are encrypted to age public keys (`age1…`), so the server cannot read its own
    backups; `.k9wb` files take X25519 recipients besides the passphrase. An in-process cron
    (default daily 02:00 UTC) with exactly one replica per slot; a slot missed while k9w was
    down runs after a restart if it is less than 6 h late. The newest 14 backups of the
    installation are kept (`keep`); older ones are deleted only after a successful upload, and
    never those of another installation sharing the bucket. Credentials come from a Secret, or
    from IRSA (STS web identity); a Secret wins over a role the EKS webhook injects. The
    server reads at most 64 MiB of a backup from the bucket, streamed into the decryption, one
    backup step at a time per server. The chart opens NetworkPolicy egress to the storage.
  - `k9w backup --to s3://…`, `k9w restore --from s3://… --identity FILE`, `k9w backup list`
    and `k9w backup keygen`. The admin API under `/api/admin/backup/bucket` gives the status,
    the objects, run now, and a preview and restore from the bucket (the identity is sent per
    request and never stored). The server reads at most 64 MiB of a backup from the bucket,
    streamed into the decryption, one backup step at a time, shared with the Backup section.
    A `k9w backup --to` upload carries the same origin tag as a scheduled one, so one with the
    default name under the scheduler's prefix counts toward `keep`
    ([ADR 0020](docs/decisions/0020-backup-leftovers.md)). The STS exchange of a web identity
    trusts the system roots (and `stsCaConfigMap` / `--s3-sts-ca-file`), not the storage's CA, and
    refuses an http endpoint. A preview tests at most 20 remote clusters of a backup, 4 at a time,
    within 20 s.
  - The Backup section's **Object storage** panel shows the storage, schedule, next run, keys,
    last run and warning, runs one now (`n`), lists the backups in the bucket (`j` `k`, `r`)
    and restores from one (`Enter`): the age key, a preview that writes nothing, the typed
    confirmation, then the same sign-out handling as a restore from a file. The safety backup
    goes to the bucket. When the feature is off, the panel says how to turn it on.
  - A failed upload is audited (`backup_upload`) and shown as a warning in the header
    diagnostic for admins. A preview is audited as `backup_bucket_preview`, and a restore from
    the bucket as `backup_restore` with `source=s3`.

- `k9w:app-admin`: administers k9w (admin console, accounts, settings, access tables) with no
  Kubernetes rights of its own, which come from each cluster's access table. `k9w cluster access
  <id> [--set FILE|-]` shows and replaces an access table from a shell, checked and audited as in
  the admin console.

### Changed

- Sign-in limits (assessment 1, D2): failures make the next attempts from the same address
  wait (none for the first two, then 1 minute, 5 minutes, and 30 minutes from the fifth), and a
  sign-in from there ends the wait. An account is no longer locked for everyone: a cap of 30
  failures an hour per name over all addresses makes only new devices wait, and a browser that
  signed in with a second factor is remembered for 90 days and keeps signing in. Five failed
  step-ups or password checks end that session instead of locking the account. Refusals answer
  `429 locked`, `429 rate_limited` or `503 busy` with `Retry-After`, the same for names that
  are not accounts, and each is audited (`login_refused`). Several replicas write the counts at
  most once a second each, not once per attempt. **Upgrade:** lockouts recorded by an earlier
  release are not read, so waits running at the upgrade end; the old record is removed at the
  first write. Local mode now keeps the counts in `logins.json` next to the users file.
- In a cluster the statistics, assistant usage counters, lockouts, session activity, port
  forwards and passkey challenges are kept in Secrets, with one replica too: they survive
  restarts and upgrades, and the admin console shows one set of totals. A port forward now goes
  on working after a restart.
- The chart creates six more Secrets (`k9w-logins`, `k9w-activity`, `k9w-stats`,
  `k9w-ai-usage`, `k9w-portforwards`, `k9w-challenges`) and sixteen for conversations
  (`k9w-conv-0` … `k9w-conv-15`), and its Role grants `get` and `update` on them. A `stats.json`
  on a data volume is added to `k9w-stats` once. With the Kustomize base or your own manifests,
  create them before the new version starts (docs/deploy.md, "Upgrade and uninstall").
- Local mode keeps the assistant's usage counters in `ai-usage.json`, so a daily token limit
  holds over a restart.
- Assistant conversations are stored encrypted ([ADR 0014](docs/decisions/0014-central-conversations.md)),
  where they were memory only: in the 16 Secrets above, sealed with a new `conv-key` in
  `k9w-keys`; in local mode in a `conversations/` directory. Any replica continues a
  conversation and confirms its proposal, and a restart keeps it. Kept 7 days without use, 10
  per account, 256 KiB each compressed. Two tabs that change one conversation: the older one
  gets `conflict` and reloads. A plain logout keeps them; sign-out everywhere, deleting or
  disabling an account, a second-factor reset and revoke-sessions delete them. Admins see the
  count and size per account and can delete them (`ai_conversations_delete`), never the
  content.
- The write gates answer in this order: protected namespace, feature flag, step-up, Kubernetes
  (the documents said otherwise; the behaviour did not change).
- Every backup route answers "try again later" with 429 and `Retry-After`: an export that found
  the state changing (`backup_busy`) and a run now during a run (`backup_running`) answered 409.
- `k9w-activity` and the revoked-sessions list in `k9w-keys` hold a one-way hash of a session
  ID, never the ID. Old keys are still read and are not written again; while old and new pods
  run side by side, an old pod does not see a logout recorded by a new one.

### Security

Upgrade notes for this section are in docs/deploy.md "Upgrading to the install user".

- k9w impersonates one user per install, `k9w:install:<name>` (the release namespace in a cluster,
  `local` otherwise, `--install-name`), and sends the account in the user extra `k9w.io/user`, which
  the API server's audit log shows (assess-1 authz-1, platform-1). The chart's ClusterRole and the
  generated manifest allow only that user, so k9w's credential can no longer impersonate
  `system:kube-controller-manager` or any other user. **Apply the new manifest to each remote
  cluster** (Admin > Clusters, `y`, `kubectl apply -f`): until then its requests are refused. A
  binding to a `User` named `k9w:<account>` no longer applies; move it to the access table. The
  connection test warns when credentials may impersonate any user (`impersonatesAnyUser`).
- `k9w:admin` is no longer cluster admin by a fixed rule: a table without a `k9w:admin` row gives it
  admin on all namespaces (so administrators keep what they had), and a `k9w:admin` row lowers it on
  one cluster (assess-1 authz-4, D4). To make one administrator a viewer on a production cluster, move
  the account to `k9w:app-admin` and give it the rows it should have, or add a `k9w:admin` viewer row
  there. Protected namespaces, diagnostics, raw PromQL and the admin API accept both groups.
- Viewer and editor rows that the migration makes from `auth.groups` or `allowedGroups` have no
  namespace until an administrator assigns some (assess-1 D3). **On a cluster whose table was never
  saved, viewers and editors see nothing after the upgrade**: open Admin > Clusters, `x`, and give
  each row its namespaces or all of them (the dialog warns that "all" includes `kube-system`), or
  use `k9w cluster access default --set -`. Saved tables keep their rows; with no clusters store at
  all the old roles stay.
- `kubeadm:` groups are refused like `system:` ones in `--groups`, `auth.groups` and accounts
  (kubeadm binds `kubeadm:cluster-admins` to `cluster-admin`). The groups API binds the role "edit"
  to the Secret-free `k9w-edit` (created when missing) instead of the built-in `edit`, and checks the
  administrator's right to bind it as the groups the access table gives them (assess-1 authz-10).
- docs/security.md: the release namespace is a cluster-admin boundary (platform-14), and role group
  names are shared between installs (authz-3).

### Fixed

- Logging out ends a sign-in that is still at its second step: a copy of that cookie no longer
  finishes it.
- An idle timeout of 1 or 2 minutes works: the session cookie is refreshed every half idle
  timeout when that is shorter than a minute, and the server accepts what the settings accept.
- `--trusted-proxies` (Helm `trustedProxies`) refuses lists that trust a large part of the
  internet, such as `0.0.0.0/1,128.0.0.0/1`: no prefix wider than an IPv4 /8 or an IPv6 /7, and
  no more than two IPv4 /8s in all. A chart that set such a list fails to start with a message;
  list the ingress's addresses instead.
- Password checks no longer queue behind an anonymous flood: known devices, signed-in users and
  administrators go first, the others take turns per client, the number of hashes at once
  follows the memory limit, and a full queue answers `503 busy` with a log line.

- A table page whose rows are larger in all than the WebSocket send queue (4 MiB) no longer
  ends the connection as too slow: pages and cached tables are split into frames of about
  512 KiB and paced, as changes already were.
- A stored cluster the account may not use answers `404 unknown_cluster`, like a missing one,
  instead of `403 cluster_forbidden`, so its id cannot be found by guessing. The primary cluster
  still answers `403`.
- A write whose target the protected-namespace check cannot read is refused (`400`) instead
  of skipping the check.
- A Helm rollback or uninstall is no longer stopped half-way when the browser disconnects, and
  an uninstall with a deletion that got no clear answer is audited as `unknown`, not `failure`.
- Restoring a backup no longer brings back a session of an account that was deleted after the
  backup.
- k9w no longer follows a redirect from an API server, which sent the cluster's token and the
  `Impersonate-*` headers to the new address; the redirect is an error.
- An open WebSocket ends when the access table gives its account another role or other
  namespaces on that cluster, instead of keeping the old groups until it closes.
- A table or Pulses tile refused by the subscription rate limit (many view or namespace
  switches in a few seconds) is asked for again by itself instead of staying in error.
- `k9w user delete` removes the account's rows from the access tables of the clusters, as the
  console does.
- A login whose lockout write cannot be confirmed is no longer counted as a failed attempt.
- Accounts that fill their share of the revocation list no longer take the others' reserve.
- A passkey that does not fit in the account records is refused with a clear message
  (`passkey_storage_full`) instead of a failed save.
- A stored remote cluster that turns out to be the cluster k9w runs in (from a restored backup,
  say) is refused once the monitor checks it, and the admin view says why: Add and Update
  already refused it.
- The backup reader refuses unknown manifest fields, keeps the characters of a mistyped age key
  out of the error, and reuses one buffer for its chunks; a bucket listing skips keys the client
  cannot use, and a run claim lasts at most twice the claim time.
- In local mode, a restore that lands while a settings restart is being built (the rollback of
  an unconfirmed change, or a restart that starts nothing) is no longer overwritten by the old
  settings: the supervisor writes `settings.json` only if it still is the file it read, so the
  reload after the restore starts from the restored settings. The check and the write, and a
  restore's write, hold the lock file `settings.json.lock`, so neither lands in between.
- A kubeconfig or context set in the admin console is checked again each time k9w starts from
  it, not only when it is saved: if the file now signs in with an `exec` plugin or an auth
  provider, the restart refuses it, logs why and goes back to the previous settings.
- Confirming a settings change after its 60 s window is refused (`409 confirm_expired`): the
  change is rolled back as announced, also when the server was busy with another restart and
  the confirm arrived before it could act.
- After a restore, the server answers `503` from the moment it asks for the reload until the new
  generation serves, also while the reload is being retried (up to about 15 s), not only when
  the reload waits for the restore's own request.
- Stored clusters in the first, unbound record format (version 1, written only by builds before
  0.1.0, whose group list and name were not bound to the credentials) are never read: before,
  deleting the migration marker `meta.integrity` and every current record while k9w was stopped
  made the store accept them again. Such a cluster is skipped with a warning and added again.
- The containers view of a pod escapes the pod name in the field selector of its live watch
  (`\`, `,` and `=`, as Kubernetes does), so a name from the address bar stays one value.
- The permission to open a shell without asking again, given by a key press or a pick, now
  lasts 60 s: one that no shell view used no longer skips the question for a later visit to the
  same route.
- `ai_policy_refused` audit lines carry a short reason code instead of `<invalid>`.
- The assistant's token limits count a model call whose provider reports no usage, by an
  estimate of its size.
- Stored conversations created within the same second are evicted oldest first (millisecond
  timestamps; conversations stored by an older version keep working).

### Security

- The assistant's proposal policy compares values instead of counting fields: re-pointing a
  `hostPath` (for example to `/`), switching to another privileged container, adding
  `nodeName`, a projected ServiceAccount token, `seLinuxOptions`, group 0, a control-plane
  toleration, a cloud identity annotation or a Secret reference (`secretKeyRef`, `secretRef`, a
  secret volume) is refused. A change of the image, command, env or mounts of a workload whose
  ServiceAccount is named by a binding is refused too.
- A server-side read guard for the assistant (owner decision D11): listing the Secrets of every
  namespace is always refused, and cluster-wide reads of roles, bindings, ServiceAccounts or pods
  are refused when the request reads as hunting for weaknesses; refused reads show "blocked by
  policy" and are audited as `ai_policy_refused` with `action=read`.
- The input guard refuses more escalation and vulnerability-hunting requests, in English and
  Vietnamese, also when spelled letter by letter.
- The assistant never sees the `last-applied-configuration` annotation of any kind, and more
  secret-looking names are masked (pwd, dsn, connection strings, salts, signing and encryption
  keys, names ending in `key`, JSON `name`/`value` env pairs).
- The check that stops the assistant from quoting its instructions ignores case, spacing and
  punctuation, finds the marker reversed, any long passage of the instructions, and base64.
- Proposal cards are checked against protected namespaces and objects, so a card the write would
  refuse says so at once. A card in a `kube-*` namespace or for a very large scale-up shows a
  "caution" from k9w and needs the name typed; the assistant's reason, risk and undo are set
  apart as its own words.

## [0.1.0] - 2026-12-01

The first tagged release. Early development: no independent security review, and in-cluster
mode has been tested on kind only. See [docs/security.md](docs/security.md) for what is not
implemented or not verified.

### Added

**Browse**

- Every resource the cluster serves, custom resources included, through API discovery and the
  Table API, with live watches and a virtualised table.
- The k9s keys: sort, filter (`!` inverts), a command bar with completion, namespace
  favourites, drill-down with breadcrumbs, deep-linkable URLs and a `?` help generated from
  the key table.
- Describe and YAML; logs with range presets, previous container, wrap, timestamps and
  autoscroll.
- CPU and memory columns and header charts (needs metrics-server).
- A cluster diagnostic in the header (nodes, failing pods, API server, recent warnings) with a
  detail panel on `!`.
- A Pulses dashboard (`:pulses`) and an RBAC rules view (`:rbac`).
- Used space of PVCs and PVs, read from the kubelets (`--volume-stats`, off by default).
- 43 themes, and a user guide in English and Vietnamese (`:guide`).

**Operate**

- A shell in a container (`--feature-exec`).
- Edit with server-side apply in a vim editor, delete and kill with a typed name, scale and
  rollout restart (`--read-only=false`).
- Secret decode, and editing Secrets together with writes (`--feature-secret-reveal`).
- Helm releases without the Helm SDK: list, history, notes, manifest and values; rollback and
  uninstall with writes.

**Accounts and administration**

- Local accounts with passwords, two-factor sign-in (TOTP), recovery codes, temporary
  passwords, session timeouts and `:passwd`.
- The groups `k9w:viewer`, `k9w:editor` and `k9w:admin`, bound to Kubernetes RBAC.
- An admin console: users and groups, audit log, security and server settings with rollback,
  AI, clusters and statistics.
- Several clusters, switched with `:ctx`, with an access table per cluster (user or group,
  role, namespaces) enforced through the cluster's RBAC.

**AI assistant** (`--feature-ai`, off by default)

- Investigates with the user's own permissions (objects, events, logs, usage, Helm history and,
  optionally, a Prometheus) and proposes fixes that the user confirms or rejects.
- Anthropic, OpenAI and OpenAI-compatible providers, shared and personal API keys, limits,
  usage statistics and cost estimates.
- `@` mentions, citing a selection, slash commands, conversation history and export.

**Packaging**

- One static binary with the web UI embedded, a distroless non-root image for linux/amd64 and
  linux/arm64, a Helm chart (attached to the release) and a generated Kustomize base.
- Serving under a sub path of a shared host.

### Security

- Secure by default: read-only, shell off, Secret values masked on the server, AI off,
  two-factor required with login on.
- Every request is impersonated as the signed-in user, so Kubernetes RBAC decides; writes,
  shells and Secret reveals also need a recent TOTP code.
- Protected namespaces, least-privilege RBAC in the chart, integrity MACs on stored records,
  CSRF and exact `Origin` checks, a strict Content Security Policy, rate limits and lockouts.
- Remote cluster and AI endpoints are protected against server-side request forgery; stored
  API keys are encrypted, write-only and bound to the endpoint they were entered for.
- The assistant cannot write, and the server refuses proposals that would escalate privileges.
- An audit log of logins, writes, Secret reveals, shells and administration changes.
- Images are published with an SBOM and provenance, signed with cosign (keyless), and the SBOM
  is attested. How to verify them: [docs/security.md](docs/security.md#verify-the-image).

[Unreleased]: https://github.com/QuanBlue/k9w/compare/v1.2.0...HEAD
[1.2.0]: https://github.com/QuanBlue/k9w/compare/v1.1.0...v1.2.0
[1.1.0]: https://github.com/QuanBlue/k9w/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/QuanBlue/k9w/compare/v0.19.6...v1.0.0
[0.19.6]: https://github.com/QuanBlue/k9w/compare/v0.19.5...v0.19.6
[0.19.5]: https://github.com/QuanBlue/k9w/compare/v0.19.4...v0.19.5
[0.19.4]: https://github.com/QuanBlue/k9w/compare/v0.19.3...v0.19.4
[0.19.3]: https://github.com/QuanBlue/k9w/compare/v0.19.2...v0.19.3
[0.19.2]: https://github.com/QuanBlue/k9w/compare/v0.19.1...v0.19.2
[0.19.1]: https://github.com/QuanBlue/k9w/compare/v0.19.0...v0.19.1
[0.19.0]: https://github.com/QuanBlue/k9w/compare/v0.18.0...v0.19.0
[0.18.0]: https://github.com/QuanBlue/k9w/compare/v0.17.0...v0.18.0
[0.17.0]: https://github.com/QuanBlue/k9w/compare/v0.16.6...v0.17.0
[0.16.6]: https://github.com/QuanBlue/k9w/compare/v0.16.5...v0.16.6
[0.16.5]: https://github.com/QuanBlue/k9w/compare/v0.16.4...v0.16.5
[0.16.4]: https://github.com/QuanBlue/k9w/compare/v0.16.3...v0.16.4
[0.16.3]: https://github.com/QuanBlue/k9w/compare/v0.16.2...v0.16.3
[0.16.2]: https://github.com/QuanBlue/k9w/compare/v0.16.1...v0.16.2
[0.16.1]: https://github.com/QuanBlue/k9w/compare/v0.16.0...v0.16.1
[0.16.0]: https://github.com/QuanBlue/k9w/compare/v0.15.0...v0.16.0
[0.15.0]: https://github.com/QuanBlue/k9w/compare/v0.14.1...v0.15.0
[0.14.1]: https://github.com/QuanBlue/k9w/compare/v0.14.0...v0.14.1
[0.14.0]: https://github.com/QuanBlue/k9w/compare/v0.13.0...v0.14.0
[0.13.0]: https://github.com/QuanBlue/k9w/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/QuanBlue/k9w/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/QuanBlue/k9w/compare/v0.10.1...v0.11.0
[0.10.1]: https://github.com/QuanBlue/k9w/compare/v0.10.0...v0.10.1
[0.10.0]: https://github.com/QuanBlue/k9w/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/QuanBlue/k9w/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/QuanBlue/k9w/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/QuanBlue/k9w/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/QuanBlue/k9w/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/QuanBlue/k9w/compare/v0.4.2...v0.5.0
[0.4.2]: https://github.com/QuanBlue/k9w/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/QuanBlue/k9w/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/QuanBlue/k9w/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/QuanBlue/k9w/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/QuanBlue/k9w/compare/v0.1.5...v0.2.0
[0.1.5]: https://github.com/QuanBlue/k9w/compare/v0.1.4...v0.1.5
[0.1.4]: https://github.com/QuanBlue/k9w/compare/v0.1.3...v0.1.4
[0.1.3]: https://github.com/QuanBlue/k9w/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/QuanBlue/k9w/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/QuanBlue/k9w/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/QuanBlue/k9w/releases/tag/v0.1.0
