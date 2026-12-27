# Releases

> What changed in each version, what a release publishes and how it is cut.

**On this page:** [v1.6.1 (2026-12-27)](#v161-2026-12-27) · [v1.6.0 (2026-12-27)](#v160-2026-12-27) · [v1.5.3 (2026-12-27)](#v153-2026-12-27) · [v1.5.2 (2026-12-26)](#v152-2026-12-26) · [v1.5.1 (2026-12-26)](#v151-2026-12-26) · [v1.5.0 (2026-12-26)](#v150-2026-12-26) · [v1.4.0 (2026-12-26)](#v140-2026-12-26) · [v1.3.1 (2026-12-26)](#v131-2026-12-26) · [v1.3.0 (2026-12-25)](#v130-2026-12-25) · [v1.2.0 (2026-12-25)](#v120-2026-12-25) · [v1.1.0 (2026-12-25)](#v110-2026-12-25) · [v1.0.0 (2026-12-25)](#v100-2026-12-25) · [v0.19.6 (2026-12-25)](#v0196-2026-12-25) · [v0.19.5 (2026-12-24)](#v0195-2026-12-24) · [v0.19.4 (2026-12-24)](#v0194-2026-12-24) · [v0.19.3 (2026-12-23)](#v0193-2026-12-23) · [v0.19.2 (2026-12-23)](#v0192-2026-12-23) · [v0.19.1 (2026-12-23)](#v0191-2026-12-23) · [v0.19.0 (2026-12-23)](#v0190-2026-12-23) · [v0.18.0 (2026-12-22)](#v0180-2026-12-22) · [v0.17.0 (2026-12-21)](#v0170-2026-12-21) · [v0.16.6 (2026-12-20)](#v0166-2026-12-20) · [v0.16.5 (2026-12-19)](#v0165-2026-12-19) · [v0.16.4 (2026-12-19)](#v0164-2026-12-19) · [v0.16.3 (2026-12-19)](#v0163-2026-12-19) · [v0.16.2 (2026-12-18)](#v0162-2026-12-18) · [v0.16.0 (2026-12-18)](#v0160-2026-12-18) · [v0.15.0 (2026-12-17)](#v0150-2026-12-17) · [v0.14.1 (2026-12-16)](#v0141-2026-12-16) · [v0.14.0 (2026-12-16)](#v0140-2026-12-16) · [v0.13.0 (2026-12-16)](#v0130-2026-12-16) · [v0.12.0 (2026-12-15)](#v0120-2026-12-15) · [v0.11.0 (2026-12-15)](#v0110-2026-12-15) · [v0.10.1 (2026-12-15)](#v0101-2026-12-15) · [v0.10.0 (2026-12-14)](#v0100-2026-12-14) · [v0.9.0 (2026-12-14)](#v090-2026-12-14) · [v0.8.0 (2026-12-14)](#v080-2026-12-14) · [v0.7.0 (2026-12-13)](#v070-2026-12-13) · [v0.6.0 (2026-12-12)](#v060-20261212) · [v0.5.0 (2026-12-12)](#v050-2026-12-12) · [v0.4.2 (2026-12-12)](#v042-2026-12-12) · [v0.4.1 (2026-12-12)](#v041-2026-12-12) · [v0.4.0 (2026-12-12)](#v040-2026-12-12) · [v0.3.0 (2026-12-11)](#v030-2026-12-11) · [v0.2.0 (2026-12-11)](#v020-2026-12-11) · [v0.1.5 (2026-12-10)](#v015-2026-12-10) · [v0.1.4 (2026-12-09)](#v014-2026-12-09) · [v0.1.3 (2026-12-07)](#v013-2026-12-07) · [Earlier versions](#earlier-versions) · [What a release publishes](#what-a-release-publishes) · [How a release is cut](#how-a-release-is-cut)

All changes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md). Downloads: [GitHub Releases](https://github.com/QuanBlue/k9w/releases).

Versions follow Semantic Versioning. Within 1.x, Helm values, flags, stored data and audit fields keep working: [compatibility](https://github.com/QuanBlue/k9w/blob/master/docs/compatibility.md).

<p align="center">
<img src="images/social-preview.png" alt="k9w: the k9s workflow in your browser" width="800"><br>
<em>k9w, the k9s workflow in your browser.</em>
</p>

## v1.6.1 (2026-12-27)

- **[Security check](Security-Check):** the exported report has a light terminal style, dark code blocks with syntax colours and folded AI analysis. Low is now gray.
- **Fixed:** the scan schedule form uses your display timezone instead of UTC.

## v1.6.0 (2026-12-27)

- **[Security check](Security-Check):** super-admins set the scan schedule (off, daily, weekly or a cron expression) in Admin > Security, with no restart.
- **Report:** a cover page, severity colours, foldable and sortable problems, and AI analysis that can run in the background.
- **Interface:** the scan steps show what is done, running or waiting.
- **Fixed:** AI analysis no longer drops an answer that reached the length limit.

## v1.5.3 (2026-12-27)

- **[Security check](Security-Check):** `Shift+E` exports the whole report as a printable HTML file or a Word document, with an optional AI action plan and problem analysis.
- **Fixed:** the finding detail box no longer flashes while a scan runs.
- **Interface:** the assistant's full screen button is the same icon as on the traffic map.

## v1.5.2 (2026-12-26)

- **[Security check](Security-Check):** a problem with several findings opens in place as a tree. Each kind of open endpoint has its own title and says what it is and what someone can do with it.
- **AI assistant:** a question about a security finding names it (severity, title, object and short ID), in the chat and in History.

## v1.5.1 (2026-12-26)

- **[Security check](Security-Check):** a running scan shows a progress bar with its step and time. Findings of the same problem are one row (<kbd>Enter</kbd> lists them), and less of the table is coloured.
- **[Traffic map](Traffic-Map):** the details panel keeps one width when you switch views, **Full page** is an icon beside the close button, and the legend explains a line without an arrowhead.
- **AI assistant:** suggested questions are in Vietnamese when that is the answer language, asking again about a security finding keeps the finding, and attached files have an icon for their kind.

## v1.5.0 (2026-12-26)

- **[Traffic map](Traffic-Map), details panel:** **Describe**, **Pods** and **Logs** open in the panel, beside the graph. From the pods you can go on to containers and their logs; <kbd>Esc</kbd> steps back. Drag the edge of the panel for its width, or press **Full page**.
- **Traffic map:** it opens on the graph, and Back returns to it with the same details open. <kbd>v</kbd> switches to the table, and this browser remembers the choice.
- **Traffic map, details panel:** more room between and inside the sections.

## v1.4.0 (2026-12-26)

- **[Security check](Security-Check), `:security`:** finds exposed endpoints (such as an open `/actuator/env` behind a gateway), vulnerable images, unsafe workload settings and overly wide rights, worst first, with a fix and the secrets to rotate. Endpoints are probed from inside the cluster only.
- **Images:** reads Trivy Operator reports, or runs an optional scanner CronJob from the chart.
- **Nightly scan and alert:** a chat alert for new critical findings only. The check is off until you turn it on.

## v1.3.1 (2026-12-26)

- **[Traffic map](Traffic-Map), graph:** the moving lines no longer stutter on a large map, and they run slower. Where two arrows run close together, a click on a lit one opens that one.
- **Traffic map, details panel:** clearer sections, with the pods and calls side by side at the top.
- **[Assistant](AI-Assistant), files:** an attached file has its own colour, with where it goes behind the ⓘ next to it. On the welcome screen, the reason a file was refused shows right under the input.

## v1.3.0 (2026-12-25)

- **[Traffic map](Traffic-Map), one namespace:** `:traffic <ns>` shows only the calls inside that namespace and to hosts outside the cluster. <kbd>o</kbd> or the **other namespaces** button adds its calls with other namespaces, which were always shown before.
- **Traffic map, graph:** large graphs pan, zoom and drag smoothly, a panel opens to any side as you drag a card, and lit arrows move as whole lines. The details panel has a new layout.
- **[Assistant](AI-Assistant), files:** only a small strip shows where to drop a file, the note about hidden values lists each line and reason, and a question about a connection uses the host and port of the attached file.
- **Mattermost-compatible chat:** a message that takes the bot more than 10 seconds no longer ends the connection.

## v1.2.0 (2026-12-25)

- **Access table, a user's row wins over its groups:** where a row names a user, the rows of the user's groups on that cluster no longer count (up to 1.1 both added up). Before you upgrade, check users who have a row of their own and rely on a group for the rest. `k9w:super-admin` and `cluster-admin` rows of a group still count.
- **Namespaces page:** an account limited to namespaces sees its own namespaces there instead of a 403.
- **Admin > Clusters > Edit:** the tabs are on one line.

## v1.1.0 (2026-12-25)

- **Assistant, connection test:** the assistant can propose a read-only DNS, TCP and optional TLS connectivity check from a running pod container to a target host and port. You confirm the card (gated by `--feature-exec`, 2FA step-up and your `pods/exec` RBAC); k9w runs a fixed probe with no login or credentials, parses only fixed status keywords (never raw container output), and audits `pod_connect`. [AI assistant](AI-Assistant).

## v1.0.0 (2026-12-25)

The first stable version. Within 1.x, Helm values, flags, stored data and audit fields keep working ([compatibility](https://github.com/QuanBlue/k9w/blob/master/docs/compatibility.md)). Upgrading from 0.19 needs no change to your values.

- **Audit trail:** a line is written before each change is sent, so a pod that dies in between still leaves a record; refused reads are always recorded; `audit.reads` records who listed or opened what (off by default); the webhook can send to Grafana Loki.
- **Assistant, files:** drop a log, a configuration or a manifest on it, or type `/file`, and ask. Keys, kubeconfigs and Secrets are refused before they leave the browser, and values that look secret are hidden (best effort). [AI assistant](AI-Assistant).
- **Assistant, systems outside the cluster:** ask about databases, virtual machines and probes that the connected Prometheus monitors.
- **Assistant:** `:ai` opens the panel beside the view, and `z` makes it full screen. The steps before an answer fold into one line.
- **If you match audit lines:** `security_event` lines now name the refused object in `resource`, which was always `security` before. Match the action instead.
- Fixes: a debug session closed while its pod is being created no longer leaves that pod running; the audit detail of a right-sizing change of several containers is readable; `y` on a proposal works when the computer's clock was set back.

## v0.19.6 (2026-12-25)

A security release: upgrade from 0.16.0 to 0.19.5.

- **Alert routing, high:** the admin of a cluster, without being a super-admin, could make k9w send the content of a file of its pod, such as its ServiceAccount token, to a webhook. A stored configuration that names a file is no longer in force after the upgrade, and the console says why. If people who are not super-admins administer clusters in your k9w, look at the stored configurations and at the `alertmanager_config` lines of the audit log.
- Message templates and webhook payloads can no longer use up the memory of k9w.
- An alert from outside with the name of one of k9w's own no longer silences the other alerts of its cluster. Labels that start with `k9w_` are dropped from alerts from outside.
- Silences have a size limit, per silence, person and cluster.
- Mattermost-compatible chat: a pairing belongs to the server through which it was made. If k9w reaches one server at two addresses, unpair and pair again.
- The delivery log shows the status code of a failed webhook, not its answer.

## v0.19.5 (2026-12-24)

- **Traffic map:** `trafficMap.obi.serviceMonitor.enabled` in Helm creates a ServiceMonitor for OBI, so a Prometheus Operator scrapes it without a change to Prometheus. Off by default. [Traffic map](Traffic-Map).
- **Terminal:** `Esc` at the prompt leaves the terminal's input, so `:pods` or `:nodes` works from there; `Esc` again or a click goes back in. Full-screen programs such as vim and less still get `Esc`; for any other program, `Ctrl-[` sends it.
- New terminal: namespaces, pods, containers and nodes are indented as a tree, and the cluster starts open when there is only one. The upload and download forms are narrower.
- User guide: each section is a page of its own, and `h` / `l` turn the pages.
- Fixes: a debug session that the server ends while its pod is being created says why; the backup prefix `/` counts as no prefix; small fixes in the theme picker, the identity check and the upload size message.

## v0.19.4 (2026-12-24)

- **Terminal upload, important:** files over about 32 KiB could arrive cut off while k9w reported success, for example a zip that `unzip` refuses. k9w now checks the size of the file in the container before it reports success. Upload again any file sent with an earlier version, or compare its checksum.
- Terminal upload: files upload as soon as you drop or choose them, each with its progress, a check mark or the reason it failed, and Retry. Set the destination first. Closing the form does not stop an upload.
- Docs: OBI needs Linux 5.8 or later on the node; how to keep it off older nodes. [Traffic map](Traffic-Map).

## v0.19.3 (2026-12-23)

- **Right-sizing:** when the Prometheus answers but holds no container metrics, the page says so and how to fix it, instead of "collecting data (0h of 24h)" for ever. Let the Prometheus scrape `/metrics/cadvisor` of the kubelet on every node. Suggestions need 24 hours of data after that. [Troubleshooting](Troubleshooting-and-FAQ).
- **Metrics source test:** the result names each missing kind of metrics, what stays empty without it and what to scrape.
- Backup: a restore no longer stops with "failed writing safety backup" when the object storage closed an idle connection just as k9w used it.

## v0.19.2 (2026-12-23)

- **Traffic map (OBI):** the OBI pods no longer crash on kernels such as 6.8 (Ubuntu 24.04) with `unknown func bpf_trace_printk#6`. The chart now grants `CAP_PERFMON`, so upgrade the Helm chart, not only the image. [What this right allows](https://github.com/QuanBlue/k9w/blob/master/docs/security.md#traffic-map).
- Assistant: a question at the end of an answer opens as a menu to pick from. This takes one more, short model call.
- Assistant: stricter rules on facts. It must not state versions, release changes or Helm keys it did not read in the cluster, and calls an unverified cause a possible cause. Check important conclusions all the same.
- Assistant: the text of a read lines up with the line below it.
- Terminal upload: the directory comes first, above the file.

## v0.19.1 (2026-12-23)

- Assistant: a conversation not used for 30 minutes opens and continues again, instead of "That conversation no longer exists". Conversations hidden by this error were not deleted and are back in the list if they are within the limits below.
- **How long conversations are kept** (unchanged, now shown under the lists): the 10 most recently used ones per account, all clusters together, each for 7 days after its last use. Use `/export` to keep one longer.
- When the stored conversations cannot be read for a moment, the assistant says so and keeps the list.

## v0.19.0 (2026-12-23)

- **Upgrade the Helm chart together with the image:** statistics per user need new Secrets that the chart creates.
- Traffic map (`:traffic`): which workloads call which, with rates, failures and latency, from OpenTelemetry Collector or OBI metrics in your Prometheus or VictoriaMetrics. Table or graph; panels per namespace that you can move and hide; details of a workload beside the graph, with questions for the assistant; image export. Off by default, per cluster.
- Delete and Scale to 0 list the workloads that called the target in the last 24 hours, where the traffic map is on.
- Statistics per user: Admin > Statistics shows what each account used and what it was refused. The questions the assistant refused are kept for 30 days by default, and people are told so; Admin > AI > Guardrails > Question log changes that.
- Shell: a command typed right after a step-up opened the shell is no longer lost in BusyBox containers.

## v0.18.0 (2026-12-22)

- **Changed default:** Telegram and Mattermost-compatible channels no longer get a message when an alert resolves. Turn it on per cluster in Admin > Clusters > Edit > Alerts > Limits, for every cluster with Helm `alerts.sendResolved`, or for one channel with `sendResolved` in its Helm entry.
- Phone layout: the logo stays to the right of the cluster details, with the cluster label, the session countdown and logout under it.
- A loading view no longer shows through the previous screen.
- Shell: the first command typed right after a shell opens no longer vanishes in BusyBox containers.

## v0.17.0 (2026-12-21)

- Log export: a download button saves the shown lines, the whole log, or only a window of time.
- AI assistant: a copy button on every code block; Admin > AI explains the Per group and Per user limits.
- Phone layout: the logo, session countdown and logout stay in view, and the bottom buttons scroll sideways.
- Square scrollbars in Chrome again, and a tidier mark colour in Admin > Clusters.

## v0.16.6 (2026-12-20)

- Edit cluster tabs: two rows of equal cells.

## v0.16.5 (2026-12-19)

- Cluster-labeled PWA install name: installing k9w as a browser app now displays `k9w - <label>` (e.g. `k9w - VietNam`) via dynamic `/site.webmanifest` and `/api/manifest.webmanifest` responses and live header metadata updates when switching clusters.

## v0.16.4 (2026-12-19)

- Browser PWA installability: added a lightweight zero-cache service worker (`sw.js`), `crossorigin="use-credentials"` manifest link, mobile standalone meta tags, and explicit `worker-src 'self'` / `manifest-src 'self'` CSP directives so mobile and desktop browsers offer native app installation over HTTPS.

## v0.16.3 (2026-12-19)

[Download sizes and performance measurements](Performance) · [Multi-terminal controls](Keybindings#terminal-tabs-term) · [Multi-channel alerts](Chat-Alerts-Setup) · [Prometheus-compatible alert ingestion](Alertmanager)

- Terminal tabs are more compact and show only open sessions. Reloading clears the tab bar. Reopening split view resets the panes to equal widths.
- Success and information messages now appear alongside warnings and errors as floating notifications above the footer.
- The cluster list keeps the selected mark in its configured colour and shows the Alerts switch as `on` or `off`.

## v0.16.2 (2026-12-18)

- Terminal area: Teleport-style seamless tab bar, non-blocking Upload/Download popovers under the toolbar with a drag-and-drop dropzone and `/host` hint for node debug, configurable file transfer ceiling raised to 1 GiB (`terminal-file-max-bytes`), auto-closing ended tabs with a single toast, concise 1-line node debug tip, and debounced split-pane resize without prompt spam.
- Loading & header: centered loading view with 6 larger animated skeleton bars; `API server slow` badge moved under the `k9w` logo in a distinct purple colour.
- Edit cluster & settings: tree connectors for nested Debug settings, theme-coloured YAML snippets in Alerts > Sources, Channels overview table, fixed scrolling in Alerts split pane, and cleaner disabled cursors across the UI.

## v0.16.1 (2026-12-18)

- New terminal picker (`+` / `Alt-t`): collapsible tree view (collapsed by default) with three separate modes — **Shell in a pod** (click a pod to expand and pick its container inline), **Debug a pod**, and **Debug a node (OTP)**.
- Terminal area: cleaner tab styling, SVG upload/download/split icons, animated spinner + elapsed timer on `Starting shell…`, and a draggable splitter to resize split panes.
- Edit cluster modal: wider layout with two framed panes for General and Alerts, matching the Admin console.

## v0.16.0 (2026-12-18)

- [Alertmanager](Alertmanager) receives alerts from Prometheus or vmalert and can pull alerts from remote clusters. Route external alerts and built-in rules to chat or webhooks, configure inhibition and silences, and inspect delivery history.
- Open `:alerts` to see alerts and groups, inspect affected objects or silence alerts within your permissions. The API v2 works with amtool, Grafana and Karma.
- Pod age stays current across cached watches and metrics refreshes. Container image names have more room and duplicate menu actions share one entry.

## v0.15.0 (2026-12-17)

- Terminal tabs: every shell and debug session (pod, copy pod, node) is a tab of a terminal area (`:term`) that keeps running when you leave it. `alt-1`-`alt-9` switch, `alt-t` picks a pod or node on any cluster, `alt-w` closes, `alt-\` splits the view, and tabs come back (closed) after a reload. Up to 8 terminals per user (`terminal.maxSessions`).
- Upload and download files through an open terminal (default up to 20 MiB, `terminal.fileMaxBytes`), with the shell's rights, step-up and an audit line.
- The Helm lock is per field: a value the deployment sets is disabled with its `Helm` badge, everything else is edited directly; `<Override in console>` is gone. Long Edit cluster tabs (General, Alerts) get a section sidebar.
- Telegram: a typed chat ID is tested before Save, link codes work for Helm channels, only the right bot answers a link code, and an edited `/secret` runs again; chat answers give exact `/secret <namespace>/<name>` commands.
- Fixed cluster label colours on every theme (14 colours), browser tab title `<label> · k9w`, a cluster's past error hides 10 minutes after it recovers, debug end notices in the bottom-right flash, Security stats in your time zone with working audit click-through.

## v0.14.1 (2026-12-16)

- Helm `hostAliases`: extra `/etc/hosts` entries in the k9w pod for a remote cluster, metrics source, S3 or chat API without DNS.

## v0.14.0 (2026-12-16)

- Telegram linking in one tap: **Add to Telegram group** picks the group, adds the bot as admin and links it; Admin > Clusters > Edit > Alerts lists the groups each bot sees with a **Use** button and a status checklist (token, in group, admin, chat seen, last message).
- A group that became a supergroup is no longer a silent "Chat not linked": with a Helm `chatId`, k9w shows the new chat ID and a ready `helm upgrade` line, and says so in the group.
- Helm defaults are read-only in the console until you press `<Override in console>` (`o`), with a warning that `helm upgrade` stops applying until Reset; covers Metrics source, Debug, Right-sizing, the Alerts switch, Admin > Server / Security rows and Admin > AI.
- The browser tab reads `k9w · <label>` for a labelled cluster; the `Delete` key works wherever `ctrl-d` deletes; proxy 502/503/504 errors say the k9w server was not reachable.

## v0.13.0 (2026-12-16)

- Telegram groups with several k9w bots: `/ask @bot`, `/ask@bot`, `/ask … @bot` and `@bot …` all reach the named bot only; a bare `/ask` goes to the bot that answered last; replying to another k9w bot's message while naming a different bot points you back to the right bot.
- A slow or hanging API server no longer freezes k9w: calls have timeouts, views show waiting or problem panels for only the affected resources, and the server reports `apiserver_timeout` / `apiserver_unavailable`.
- Per-namespace access: the access table lists only namespaces in Helm `rbac.accessNamespaces` (or `all-existing`), marks rows outside it with `!`, checks RoleBindings live, and `rbac.accessBindings: true` creates the viewer/editor RoleBindings.
- Helm vs console settings: one source badge everywhere; AI console saves keep only the changed fields and Reset keeps API keys; Debug and Metrics overrides can be reset; stale overrides are shown with a Clear button; backups include object history and right-sizing samples. See the Configuration Sources wiki page.
- Many UX fixes: AI panel copy/Send button, safer Helm rollback, namespace picker Enter, Sign out on the 403 screen, wider NAME column, context menu shows its target, dialogs keep focus, Mattermost link and unpair per chat app, clearer Helm NOTES.

## v0.12.0 (2026-12-15)

- Reply to any chat message (another user's, or a monitoring bot's alert) with `/ask …` and the assistant reads it as untrusted context; Mattermost-compatible threads too.
- A slow API server no longer looks like a restore: short failures to read k9w's keys keep shells and port forwards open and only refuse writes. The read timeout (`state.readTimeout`, default 20s) and the outage window (`state.unreadableAfter`, default 2m) are tunable, also live in Admin > Server > State.
- Sub-path installs: alert footers, the sign-in window bar and `k9w port-forward` show and link the full address, `host/path`.
- A cluster's new label shows in the header and picker at once; selected text in the AI input stays readable; Helm NOTES list how to reset an admin's password or two-factor.

## v0.11.0 (2026-12-15)

- Five more alert rules: rollout stuck (ProgressDeadlineExceeded), Service without ready endpoints, volume filling up (forecast from the cluster's metrics source), and, on the primary cluster, cluster unreachable and k9w backup failed.
- "Cluster unreachable" is also sent to the unreachable cluster's own alert channels; error texts are stripped of credentials and k9w's identity.
- The chart grants the alerts identity read access to Services and EndpointSlices.
- The assistant answers in the language of the question unless a language is chosen in Profile (English when it cannot tell), and MiniMax models no longer leave raw tool-call markup in answers.

## v0.10.1 (2026-12-15)

- Alert messages name a cluster by its label (General tab) when it has one; a label also clears the "default display name" warning. The primary cluster's name comes from the install and cannot be edited, so its warning never went away before.

## v0.10.0 (2026-12-14)

- Eight more alert rules: workload unavailable, job failed, CronJob not running, image pull failing, pod pending, node under pressure, autoscaler at maximum, volume claim pending (the chart grants the read-only access they need).
- Mute one alerting object for 1 hour, 1 day or until resolved: Telegram buttons, a `mute` reply on Mattermost-compatible channels, or Admin > Alerts (MUTED list with Unmute). Only paired users who may edit that namespace can mute; every mute is audited.
- Edit a question you asked the assistant within 15 minutes and it answers again, editing its previous answer.
- Alert messages name the k9w install that sent them (its address in the footer); Admin warns when a cluster with alerts on still has the default display name.
- Profile > Chat apps: the pairing code is shown once, one card per app, Security messages in their own section, bot names highlighted.
- CI installs and upgrades the chart with Helm 3 and Helm 4.

## v0.9.0 (2026-12-14)

- One Telegram bot can serve several k9w installs: a channel's "Receive messages" switch makes it send-only, which avoids Telegram's "409 Conflict".
- Telegram: `/ask @bot question` with a space reaches only the named bot; a bare `/ask` asks for the question.
- Alerts: a rule switched off sends nothing more; the RULES heading shows how many rules are on and how many alerts are open.
- Helm 4 upgrades no longer fail on the aggregated view ClusterRole.
- UI: results of actions show in the toast (success in green), info messages are a box, scrollbars show on hover like the terminal's, the command bar suggests k9s names (`ingress`, `ingressclass`), and a recovered cluster's last error is shown dim.

## v0.8.0 (2026-12-14)

- Debug containers keep the pulled image on the node, can be cancelled with Esc or Ctrl+C while the image is pulling, and name the cause of an image pull failure (401, 403, 404, unreachable).
- Helm can name alert channels (`alerts.telegram.clusters.<id>.name`, `alerts.mattermostCompatible.clusters.<id>.name`); `values.yaml` has how-to comments for AI, metrics and alerts.
- The assistant uses Prometheus history for alert analysis, hides k9w's own series in a shared namespace, waits for slow metrics sources, and says when a configured source is unavailable.
- The metrics source Test checks kube-state-metrics too and names what is missing.
- Security: `kube-system`, `kube-public` and `kube-node-lease` are for super-admins only by default (`protect.systemNamespaces`); API server refusals no longer name the identity k9w uses.
- Node debug: choose who may run it (`debug-node-role`: admin, cluster-admin or super-admin); node debug pods use the image pull secrets of their namespace, so private registries work on control-plane nodes too.
- Mattermost-compatible: optional Secret values in direct messages (`mmSecretsInChat`, off by default); a plain-language Secret question in a DM gets the one-time link at once; a proxy that blocks an answer is named; long answers are posted in parts a 4000-character server accepts.
- UI: disabled settings are greyed out instead of struck through, chip lists grow, shorter Profile passkey and session lists, the Statistics UTC toggle is gone.
- Dependencies: Kubernetes client libraries 0.37.4, CodeMirror, ws, Node types.

## v0.7.0 (2026-12-13)

- **Many alert channels per cluster**: each cluster can alert several Telegram and Mattermost-compatible channels at once, each with its own name, switch, bot token, link code (or optional Telegram Chat ID / Mattermost Channel ID) and test (Admin > Clusters > Edit > Alerts > Channels). See [Chat Alerts Setup](Chat-Alerts-Setup).
- **Shells**: faint command suggestions you take with Tab (your history plus kubectl, crictl, systemctl and journalctl on nodes), a colored prompt kept after `chroot /host`, and a node tip for kubectl with the admin kubeconfig.
- **Debug dialog and admin UI**: help inside dropdown choices, one shared ⓘ tip for option help, an on/off switch in Admin > AI.
- **Helm**: shorter `values.yaml`; `alerts.mattermostCompatible` and `networkPolicy.mattermostCompatible` replace the old `mattermost` keys, which still work as deprecated aliases.
- **Site**: feature guide pages, comparison pages with the same navigation, top-to-bottom comparison tables and colored command blocks.

Upgrading: see [Installation](Installation) (alerts store schema 3: back up before upgrading).

Full release notes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md).

## v0.6.0 (2026-12-12)

- **Debug containers (`Shift-d`)**: `kubectl debug` in the browser for pods without a shell. Attach an ephemeral container (busybox, netshoot, alpine or your own allowlisted images) to a running distroless pod, debug a `CrashLoopBackOff` pod through a copy, or (admins and cluster admins only) open a node debug pod with `/host`. Off by default; admin-managed image allowlist, kubectl security profiles, 2FA step-up, automatic cleanup with a TTL safety net, and per-cluster switches with a read-only readiness Test in Admin > Clusters > Edit > Debug. See [Debug Containers](Debug-Containers) and [ADR 0027](https://github.com/QuanBlue/k9w/blob/master/docs/decisions/0027-debug-containers.md).
- **Helm chart audit**: every value is checked against the templates, the schema, the docs and the server's flags in CI (`hack/helm-audit.py`); several values that were silently ignored or failed only at startup are now applied or refused at install time.
- **UI polish**: notices sit inside the frame, and banner buttons and icons line up with their text.

Full release notes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md).

## v0.5.0 (2026-12-12)

- **Mattermost-compatible chat channel**: alerts and the read-only assistant can now also go to Mattermost or a chat platform built on the Mattermost API v4, per cluster, instead of or next to Telegram (Admin > Clusters > Alerts). Separate REST (bot gateway) and WebSocket URLs, an encrypted write-only bot token, strict rate limits with suspension handling, conversations by reply, personal pairing in a direct message, and Secret values only through the one-time k9w link. Profile > Telegram is now Profile > Chat apps. See [ADR 0026](https://github.com/QuanBlue/k9w/blob/master/docs/decisions/0026-mattermost-channel.md).

Full release notes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md).

## v0.4.2 (2026-12-12)

- **Profile Save & Discard bar**: Profile > Preferences and Profile > AI now have the same `SaveBar` (`<s> Save`, `<d> Discard`, changed-item jump pills) and unsaved-changes leave dialog as the Admin console.

Full release notes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md).

## v0.4.1 (2026-12-12)

- **Pulses history & namespace keys**: `:pulses` now stores 24 hours of history on the server (with `20m`, `1h`, `6h`, `24h` time ranges via `t`), `0`–`9` switch namespace favourites, and Helm adds `pulses.history` (enabled by default).
- **Keyboard shortcuts audit & `Ctrl+d` fix**: `Ctrl` chords now fall back to physical key codes for IMEs and non-Latin keyboard layouts, header hint clicks work while `/` or `:` is open, `:rsz` tabs moved to `[` / `]` with `0`–`9` for namespaces, and `0`–`9` work on `:can-i` and whole-resource `:xray`.
- **AI answer languages (~90) & Telegram polish**: pick from ~90 languages with a live filter (English names, `Same as the question` first); paired users in Telegram groups also get their chosen language; cleaner Telegram progress, direct links to k9w settings, and scannable security notices.
- **UI polish**: compact Profile setting rows, coloured on/off states everywhere, `logout` next to the session countdown, and bottom-right error/warning notices.

Full release notes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md).

## v0.4.0 (2026-12-12)

- **Your statistics (`:profile stats`)**: your own sign-ins, changes by kind, Secret reveals, shells, port forwards and assistant questions over 24 h, 7 days or 30 days, with a chart per day.
- **Answer language**: pick English (the default), Tiếng Việt or the question's language in Profile > AI; the web assistant and your private Telegram chat follow it.
- **Telegram never goes silent**: the bot shows `Thinking…` and the steps while it works, and every question ends with the answer or a short error. Answers and the bot's own messages are easier to scan.
- **Simpler screens**: the profile uses the whole width, the users menu has Edit, End sessions and Delete, `logout` is under the logo, and the one-time Secret page shows one line a key.

Full release notes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md).

## v0.3.0 (2026-12-11)

- **Your profile (`:profile`)**: one page for every role with your roles, a security checklist, password, authenticator app, recovery codes, passkeys, sessions, Telegram pairing, preferences (time zone, start page, theme), AI settings and your own recent activity.
- **Account security messages**: paired accounts get a private Telegram message about a sign-in from a new browser, a changed password or second factor, a locked sign-in or a change by an administrator. On by default for paired accounts.
- **Changes and Secrets in the private Telegram chat**: ask for a change and approve it in k9w; nothing is applied before that. With **Secrets in private chat** (per cluster, off by default, super-admins only) `/secret` answers with the values and deletes the message after one minute. Those values pass through Telegram.
- **Helm values that apply**: alert limits, live settings and defaults from Helm are no longer ignored or hidden, and the console says when a saved setting hides them, with a `<Reset to Helm values>` button.
- **Interface**: clearer warnings and errors, CPU and memory graphs that start with the last hour, and a users table whose menu depends on the row.
- **Nodes**: the assistant reads node figures from Prometheus or VictoriaMetrics; `rbac.viewNodes` (off by default) lets viewers and editors read nodes.

Read the [upgrade notes](Installation#upgrade) first. Full release notes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md).

## v0.2.0 (2026-12-11)

- **See a Secret asked for in Telegram (`:telegram`)**: pair your k9w account with your Telegram account once, then send a TOTP code in the private chat with the bot. It opens a 30-minute window to ask the assistant with your own rights, and to get one-time links that show a Secret in the browser for 60 seconds. Secret values never go through Telegram or the AI. Off by default per cluster (**Private Secret links**, super-admin only).
- **One metrics source per cluster**: right-sizing and the assistant share one Prometheus-compatible server per cluster, set in Helm (`metrics.clusters`) or in Admin > Clusters. `*.svc` addresses of remote clusters go through that cluster's API server, and a label `filter` limits every query on a shared server to the cluster.
- **Assistant and right-sizing per cluster**: allow all models, selected models or none on each cluster, and switch right-sizing per cluster, in Admin > Clusters > General.
- **Switches really stop what is open**: turning off the assistant, shells or port forwards ends those already open, on every replica. Saved live settings are never dropped silently.
- **Security updates**: Go 1.27.5 and `golang.org/x/net` v0.65.0.
- **Removed:** `ai.apiKeys` in the chart. Read the [upgrade notes](Installation#upgrade) first.

Full release notes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md).

## v0.1.5 (2026-12-10)

- **Helm multi-cluster, Telegram tokens & chart cleanup (`clusters.remote`, `alerts.telegram.tokens`)**: declarative static remote clusters with Secret-backed credentials (`<fullname>-clusters-creds` or `existingSecret`) via `--clusters-config`, per-cluster Telegram bot tokens (`alerts.telegram.token`, `alerts.telegram.tokens`, `alerts.telegram.existingTokensSecret`), consolidated `audit.persistence`, documented `auth.groups`, and dependency updates.
- **Live in-cluster runtime settings (`k9w-settings`) & display timezone (`--timezone`)**: `k9w:super-admin` can edit runtime-safe Security and Server settings in-cluster without pod restarts, and configure canonical world IANA timezones with UTC/local toggles across logs, audit, statistics, alerts, history, and backup views.
- **Telegram bot memory & command menu**: added a 2-hour shared group+cluster conversation window, `/new` and `/reset` commands plus inline **New chat** button, and automatic BotFather command menu registration (`setMyCommands`).
- **Admin console & UI/UX consolidation**: folded **Alerts** status into **Admin > Clusters** (`8` sections for super-admins), merged **Label & colour** and **RBAC YAML** into **General** / **Access** tabs, added Edit → Test → Save masked credentials and connection testing before saving Metrics source / Alerts, unified searchable dropdowns and green/red toggles, added cursor-following chart tooltips, `<Extend session>` expiry banner, viewport-centred `?` help modal, paused log ring buffer, k9s-style marked-row colours, and updated `k9w` ASCII wordmark.
- **Unit test coverage**: `100.0%` statement coverage across Go packages and `100%` Statements/Functions/Lines coverage across Web unit tests.

Full release notes: [CHANGELOG.md](https://github.com/QuanBlue/k9w/blob/master/CHANGELOG.md).

## v0.1.4 (2026-12-09)

- **Right-sizing and sizing report (`:rightsizing`, `:rsz`)**: off by default (`rightsizing.enabled: false`; super-admins switch it globally at runtime in Admin > Clusters with `Shift-r`), with four tabs (Workloads, Volumes, Nodes, Projection), grouping (`v`), browser-saved options (`o`), XLSX/CSV export (`x`), workload apply (`u`), per-cluster Prometheus/VictoriaMetrics metrics sources (`p`), and a read-only `rightsizing` tool for the AI assistant.
- **Object change history (`Shift-h`)**: records changes on k9w's own cluster (k9w account or `outside k9w` with field manager) with YAML diffs and restore (`r`). Secret history is off by default (`history.secrets=true` plus Admin > Security switch; values are never stored). On upgrade, k9w's ServiceAccount gains `list`/`watch` on tracked non-Secret kinds (`history.enabled=false` grants nothing).
- **Per-cluster Telegram alerts and group assistant**: configured independently per cluster in Admin > Alerts (`6`) or Admin > Clusters (`n`) with write-only sealed bot tokens, alert rules (crash loops, OOM, pod Failed, node NotReady, volume usage, certificate expiry, suspected attacks), cluster-only footers, and a read-only, rate-limited, audited group assistant (`/ask`, replies, mentions, **Ask AI**).
- **Statistics: Security events**: tracks likely attacks and deliberate sabotage by kind, IP and user, flagging threshold crossings in red with `suspected_attack` audit entries and click-through to the filtered Audit log.
- **Admin console and Clusters overhaul**: nine sections in order (`1` Users to `9` Audit log, with Alerts on `6` and Backup rebuilt on the Settings layout on `7`), unified tabbed **Edit cluster** modal (General, Label & colour, Access, RBAC YAML, Metrics source, Right-sizing, Alerts), streamlined Clusters toolbar (`add cluster (a)`) and row menu (`Open`, `Edit`, `Test connection`, `Delete`), and unified controls without duplicate `? keys` hints.
- **XRay enrichments and themes**: pod controller owner chains, Nodes, matching Services, container restarts/images/exit reasons and cleaner severity colours in XRay; **Teleport** and **Teleport Light** themes (45 built-in) and a midpoint-contrast update to the default `k9s` dark theme.
- **Removed:** the Kustomize install (`deploy/kustomize`, `make kustomize`). Helm is the only in-cluster install; use `helm template` for plain manifests.

## v0.1.3 (2026-12-07)

- `rbac.editorSecrets`: editors may read Secrets, if you allow it.
- `protect.releaseNamespace`: k9w can share a namespace with other software; there it is read-only for everyone but super-admins.
- Statistics show time of use per user.
- Fix: crash loops are detected again on newer Kubernetes versions.
- Menu and hover polish.

<p align="center">
<img src="images/stats-activity.png" alt="Statistics with logins, sessions and time of use per user" width="800"><br>
<em>New in 0.1.3: time of use per user in Admin &gt; Statistics.</em>
</p>

## Earlier versions

> [!IMPORTANT]
> Upgrading from 0.1.0? Read [Upgrading to the install user](https://github.com/QuanBlue/k9w/blob/master/docs/deploy.md#upgrading-to-the-install-user).

<details>
<summary>v0.1.2, v0.1.1 and v0.1.0</summary>

### v0.1.2 (2026-12-07)

- UI preferences follow the account.
- CPU and memory warnings in the header; node rows on the Overview.
- Chart: `ingress.host`/`path` derive the external URL; AI keys can be given in values; `rbac.nodeHealth`.
- Default theme is k9s dark. Kubernetes 1.28 is supported.

### v0.1.1 (2026-12-06)

A large release. Highlights:

- Cluster overview.
- Passkeys, per-cluster k9w cluster admins and `k9w:super-admin`, shared-identity clusters.
- Node drain, rollout undo, set image, CronJob actions, port forwarding.
- Label and fuzzy filters, workload logs, bookmarks.
- Several replicas without a database, audit webhook, encrypted backup and restore with scheduled S3 backups.
- **Behaviour changes:** `helm uninstall` deletes k9w's data; viewer and editor rows migrate without namespaces; k9w impersonates a single install user.

### v0.1.0 (2026-12-01)

The first tagged release: browsing and operating resources with k9s keys, local accounts with TOTP, the admin console, several clusters, the AI assistant, a Helm chart and a Kustomize base.

</details>

## What a release publishes

- A multi-arch image `ghcr.io/quanblue/k9w:<version>`.
- The Helm chart, attached to the release and pushed to `oci://ghcr.io/quanblue/charts/k9w`.
- The `k9w` program for Linux, macOS and Windows (amd64, arm64), with SBOMs and signed checksums (releases after 0.1.0).
- Cosign signatures for them.

## How a release is cut

1. Set `version` and `appVersion` in `deploy/helm/k9w/Chart.yaml`.
2. Date the version's section in `CHANGELOG.md`.
3. Run `make release-check VERSION=vX.Y.Z` to verify the release notes, site, frontend bundle size, lint, tests and Helm chart locally.
4. Push to `master` and wait until the image workflow passes for that commit.
5. Push the tag on the same commit: `git tag vX.Y.Z && git push origin vX.Y.Z`.

The tag run publishes nothing unless the chart and CHANGELOG match the tag and CI and every e2e mode passed on that commit. It uses the result of the `master` run (and waits for it if it is still going) instead of testing the same commit twice; a tag on a commit without a passed `master` run gets the full checks. A failed e2e mode or Go package runs once more by itself, with a warning on the run: read those warnings and fix the cause. A failure after that needs a fix and a new tag.

---

<div align="center">

[← Development](Development)

</div>
