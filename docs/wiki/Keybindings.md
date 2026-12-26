# Keybindings

> The keys and commands of k9w, in the k9s style. In the app, `?` shows the keys of the current view.

**On this page:** [Move and navigate](#move-and-navigate) · [Resource lists](#resource-lists) · [Filters](#filters) · [Write actions](#write-actions) · [Right-sizing (:rightsizing, :rsz)](#right-sizing-rightsizing-rsz) · [Logs](#logs) · [Shell](#shell) · [Helm releases (:helm)](#helm-releases-helm) · [Traffic map (:traffic, :tm)](#traffic-map-traffic-tm) · [Admin console (:admin)](#admin-console-admin) · [Command bar](#command-bar) · [Differences from k9s](#differences-from-k9s)

k9w brings the keyboard-first k9s navigation model (`j`/`k`, `/`, `:`, `Enter`, `?`) to a Kubernetes web UI, covering resource lists, filters, logs, exec shells, Helm releases, right-sizing and the admin console. This page is a summary; the full reference is [docs/keybindings.md](https://github.com/QuanBlue/k9w/blob/master/docs/keybindings.md). See [Features](Features) for an overview and [Comparison](Comparison) for how k9w compares with k9s and other Kubernetes UIs.

> [!NOTE]
> Keys do not fire while the focus is in a text field, the terminal or the YAML editor.

## Move and navigate

| Key | Action |
|---|---|
| <kbd>j</kbd> <kbd>k</kbd> <kbd>↓</kbd> <kbd>↑</kbd> | Down / up |
| <kbd>g</kbd> / <kbd>G</kbd> | Top / bottom |
| <kbd>Ctrl-f</kbd> / <kbd>Ctrl-b</kbd> | Page down / up |
| <kbd>Enter</kbd> / <kbd>Esc</kbd> | Drill down / go back |
| <kbd>:</kbd> | Command bar |
| <kbd>/</kbd> | Filter |
| <kbd>?</kbd> | Help |
| <kbd>!</kbd> | Cluster diagnostic |

<p align="center">
<img src="images/command-prompt.png" alt="Command bar completing deployments" width="800"><br>
<em>The command bar (<code>:</code>) completes as you type.</em>
</p>

## Resource lists

| Key | Action |
|---|---|
| <kbd>d</kbd> <kbd>y</kbd> | Describe / YAML |
| <kbd>l</kbd> <kbd>p</kbd> | Logs / previous logs |
| <kbd>Shift-l</kbd> | Logs of all containers of a pod |
| <kbd>s</kbd> | Shell (pods, containers) |
| <kbd>Shift-d</kbd> | Debug containers — ephemeral container, copy pod, or node debug ([Debug Containers](Debug-Containers)) |
| <kbd>Shift-f</kbd> | Port forward |
| <kbd>Shift-j</kbd> | Jump to the owner |
| <kbd>Shift-x</kbd> | XRay of a pod, workload, Job, CronJob or Service |
| <kbd>Shift-h</kbd> | Object change history (tracked kinds; `r` there restores a version) |
| <kbd>Shift-b</kbd> | Bookmark the list (`:bm`) |
| <kbd>w</kbd> | Wide columns |
| <kbd>N</kbd> <kbd>A</kbd> <kbd>S</kbd> <kbd>R</kbd> <kbd>T</kbd> | Sort by Name, Age, Status, Ready, Restarts |
| <kbd>Shift-c</kbd> <kbd>Shift-m</kbd> | Sort by CPU / memory |
| <kbd>0</kbd>-<kbd>9</kbd> | Namespace shortcuts (`0` is all) |
| <kbd>Space</kbd> <kbd>Ctrl-a</kbd> <kbd>Ctrl-&#92;</kbd> | Mark a row / all shown / clear |
| <kbd>a</kbd> | Assistant (when on) |

## Filters

| After `/` | Shows |
|---|---|
| `web` | Rows holding `web` (case ignored) |
| `!web` | Rows without it |
| `^(web\|db)` | Regular expression |
| `-l app=web,tier!=db` | Label selector, applied by the cluster |
| `-f wb7` | Fuzzy name match |

## Write actions

> [!IMPORTANT]
> These need `--read-only=false` (Secret keys need `--feature-secret-reveal`), your RBAC, and with login a recent second factor.

| Key | Where | Action |
|---|---|---|
| <kbd>e</kbd> | List, describe, YAML | Edit the YAML |
| <kbd>Ctrl-d</kbd> | Lists | Delete (type the name) |
| <kbd>Ctrl-k</kbd> | Pods | Kill (force delete) |
| <kbd>s</kbd> | Deployments and other scalables | Scale |
| <kbd>r</kbd> | Deployments, StatefulSets, DaemonSets | Rollout restart |
| <kbd>c</kbd> / <kbd>u</kbd> / <kbd>Shift-r</kbd> | Nodes | Cordon / uncordon / drain |
| <kbd>Shift-d</kbd> | Nodes | Node debug pod (admin / cluster-admin only; [Debug Containers](Debug-Containers)) |
| <kbd>i</kbd> | Pods and workloads | Set image |
| <kbd>t</kbd> / <kbd>s</kbd> | CronJobs | Trigger / suspend or resume |
| <kbd>h</kbd> | Workloads | Rollout history (a read); `r` there rolls back |
| <kbd>Shift-h</kbd> | Tracked kinds (primary cluster) | Change history (a read); `r` there restores a version (except Secrets) |
| <kbd>x</kbd> | Secrets | Decode |

The editor is vim: it opens in normal mode; `:w` applies, `:wq` applies and leaves, `:q` leaves, `Ctrl-s` applies and goes back.

<table>
<tr>
<td width="50%" align="center" valign="top">
<img src="images/editor-dark.png" alt="YAML editor in vim normal mode, dark theme"><br>
<em>The vim editor, dark</em>
</td>
<td width="50%" align="center" valign="top">
<img src="images/editor-light.png" alt="YAML editor in vim normal mode, light theme"><br>
<em>The vim editor, light</em>
</td>
</tr>
</table>

## Right-sizing (`:rightsizing`, `:rsz`)

Available when right-sizing is enabled (`rightsizing.enabled` or toggled in Admin > Clusters with <kbd>Shift-r</kbd>).

| Key | Action |
|---|---|
| <kbd>1</kbd>-<kbd>4</kbd> | Switch tab: `1` Workloads, `2` Volumes, `3` Nodes, `4` Projection |
| <kbd>v</kbd> | Group rows: all, by namespace, or by StorageClass (Volumes) |
| <kbd>o</kbd> | Options: headroom, volume horizon, machine size, target utilisation |
| <kbd>p</kbd> | Cycle period (`1d`, `7d`, `30d`; `90d` and `180d` with Prometheus/VictoriaMetrics) |
| <kbd>x</kbd> | Export report (XLSX workbook, CSV of this tab, or zip of all CSVs) |
| <kbd>u</kbd> / <kbd>Enter</kbd> | Workloads: review and apply suggested resources (needs writes on) |
| <kbd>d</kbd> | Workloads: describe the workload |
| <kbd>r</kbd> | Read again / refresh |
| <kbd>/</kbd> | Filter rows (Workloads, Volumes, Nodes) |

## Logs

<p align="center">
<img src="images/logs.png" alt="Pod log viewer" width="960"><br>
<em>Select a pod and press <kbd>l</kbd> to read its logs.</em>
</p>

| Key | Action |
|---|---|
| <kbd>0</kbd> | Last 200 lines |
| <kbd>1</kbd> | From the start |
| <kbd>2</kbd>-<kbd>6</kbd> | Last 1m, 5m, 15m, 30m, 1h |
| <kbd>s</kbd> <kbd>t</kbd> <kbd>w</kbd> | Autoscroll, timestamps, wrap |
| <kbd>f</kbd> | Full screen |
| <kbd>c</kbd> / <kbd>Ctrl-s</kbd> | Copy / save |
| <kbd>Shift-c</kbd> / <kbd>m</kbd> | Clear / mark |

## Shell

All keys go to the container except the shortcuts below. Pod, debug and node shells start with an Ubuntu-style colored `user@host:path$` prompt (`#` for root) kept in any `bash` started later (such as `chroot /host`), plus `ls` colors and `ll` when missing. Turn off input methods that compose characters while typing in the terminal (composed keystrokes arrive as backspace plus replacement and can garble the line).

| Key | Action |
|---|---|
| <kbd>Tab</kbd> or <kbd>→</kbd> | Accept the shown ghost command suggestion (from session history or built-ins) |
| <kbd>Esc</kbd> | Dismiss the shown ghost command suggestion. Without one, leave the terminal's input, so that <kbd>:</kbd> opens a command; <kbd>Esc</kbd> again goes back in. Full-screen programs (vim, less) get it as usual |
| <kbd>Ctrl-Shift-X</kbd> | Go back; the shell keeps running in its tab |

## Terminal tabs (`:term`)

Every shell and debug session (pod, copy pod, node) opens as a tab of the terminal area; <kbd>s</kbd> and <kbd>Shift-d</kbd> add a new tab. Tabs keep running when you leave; the header shows `N terminals` and leads back. A tab shows its target, the cluster's label and colour, and `●` live, a spinner while starting. When a session ends, its tab closes and a notification says why.

| Key | Action |
|---|---|
| <kbd>alt-1</kbd>-<kbd>alt-9</kbd>, click | Switch to tab 1-9 |
| <kbd>alt-←</kbd> <kbd>alt-→</kbd> | Previous or next tab |
| <kbd>alt-t</kbd>, `+` | New terminal: find a pod or node on any cluster you can see; <kbd>Tab</kbd> toggles shell / debug |
| <kbd>alt-w</kbd>, `×` | Close the tab (asks first while it runs) |
| <kbd>alt-\\</kbd> | Split view: two panes |
| <kbd>alt-Tab</kbd> or <kbd>alt-o</kbd>, click | Focus the other pane |
| `⬆` `⬇` | Upload files into the container (they start as soon as you drop or choose them; destination `/tmp` by default) or download a file by its absolute path, with a progress bar |

Drag the divider to resize the panes. Double-click it or turn split off and on again to return to equal widths. The focused tab has a bold title. A tinted tab identifies the other visible session.

Moving to another k9w view keeps sessions running. Reloading or signing out clears the tabs. The default limits are eight running sessions and 20 MiB per file. See [Terminal limits](Configuration#terminal-limits).

Upload and Download open below their toolbar buttons. Click back into the shell to run `pwd` or `ls` while keeping the form open. For a node file, prefix its host path with `/host` even after `chroot /host`.

## Helm releases (`:helm`)

<p align="center">
<img src="images/helm-list.png" alt="Helm releases table" width="960"><br>
<em>Open <code>:helm</code> and select a release to inspect its revisions.</em>
</p>

| Key | Action |
|---|---|
| <kbd>r</kbd> | History (there, `r` rolls back) |
| <kbd>y</kbd> / <kbd>d</kbd> | Manifest / notes |
| <kbd>v</kbd> | Values (needs Secret reveal) |
| <kbd>Ctrl-d</kbd> | Uninstall |

## Alerts (`:alerts`)

<p align="center">
<img src="images/alerts-groups.png" alt="Alert groups with the number of alerts per group" width="960"><br>
<em>Press <kbd>m</kbd> to switch between groups and individual alerts.</em>
</p>

| Key | Action |
|---|---|
| <kbd>Enter</kbd> / <kbd>d</kbd> | Details: labels, annotations, receivers, what silences or inhibits it |
| <kbd>s</kbd> | Open a new silence with the alert’s labels |
| <kbd>a</kbd> | Ask the assistant about the alert |
| <kbd>o</kbd> | Open the object of the alert |
| <kbd>m</kbd> | Alerts or alert groups |
| <kbd>v</kbd> | Filter by severity (cycle) |
| <kbd>t</kbd> | Filter by state: active, silenced, inhibited (cycle) |
| <kbd>r</kbd> | Read again |

See [Alertmanager](Alertmanager).

## Traffic map (`:traffic`, `:tm`)

| Key | Action |
|---|---|
| <kbd>Shift</kbd>+<kbd>v</kbd> | On a Service, Deployment, StatefulSet or DaemonSet in its list: the map around it |
| <kbd>v</kbd> | Graph or table |
| <kbd>d</kbd> | Describe the selected object, in the graph inside its details |
| <kbd>t</kbd> | Time window: 15m, 1h, 24h, 7d |
| <kbd>e</kbd> | Only failing calls, or all |
| <kbd>Enter</kbd> | Details of the arrow or the card |
| <kbd>f</kbd> / <kbd>h</kbd> | Map around the selected object / 1 or 2 hops |
| <kbd>n</kbd> | Show or hide namespaces |
| <kbd>b</kbd> | Graph by namespace or by role |
| <kbd>i</kbd> / <kbd>c</kbd> | Save the graph as a PNG / copy it |
| <kbd>u</kbd> | Put moved panels and cards back |

See [Traffic Map](Traffic-Map).

## Admin console (`:admin`)

| Key | Where | Action |
|---|---|---|
| <kbd>1</kbd>-<kbd>8</kbd> | Console | Jump to section: `1` Users, `2` Clusters, `3` Security, `4` Server, `5` AI, `6` Backup, `7` Statistics, `8` Audit log (k9w cluster admins: `1`-`4`) |
| <kbd>Tab</kbd> | Console | Move focus between sidebar and content |
| <kbd>a</kbd> / <kbd>e</kbd> / <kbd>Ctrl-d</kbd> | Clusters | Add remote cluster / Edit cluster modal (General) / Delete remote cluster |
| <kbd>m</kbd> / <kbd>x</kbd> / <kbd>y</kbd> | Clusters | Open Edit cluster on Label & colour / Access / RBAC YAML |
| <kbd>p</kbd> / <kbd>Shift-r</kbd> / <kbd>n</kbd> | Clusters | Open Edit cluster on Metrics source / General (per-cluster Right-sizing) / Alerts |
| <kbd>t</kbd> / <kbd>r</kbd> / <kbd>i</kbd> | Clusters | Test connection / Refresh / Columns legend |
| <kbd>1</kbd>-<kbd>7</kbd>, <kbd>[</kbd> <kbd>]</kbd>, <kbd>s</kbd>, <kbd>d</kbd> | Edit cluster modal | Switch tabs / Save all changed tabs / Discard all changes |
| <kbd>h</kbd> | Security | Toggle Record Secret history (super-admin) |
| <kbd>l</kbd> / <kbd>u</kbd> / <kbd>t</kbd> / <kbd>x</kbd> / <kbd>s</kbd> / <kbd>d</kbd> | Alerts tab | Link code / Unlink channel / Send test (focused channel) / Clear Telegram token / Save / Discard |
| <kbd>e</kbd> / <kbd>i</kbd> / <kbd>n</kbd> / <kbd>r</kbd> / <kbd>c</kbd> / <kbd>t</kbd> | Backup | Export / Import & restore / Run backup now / Refresh bucket / Object storage settings / Test storage |
| <kbd>d</kbd> / <kbd>w</kbd> / <kbd>m</kbd> / <kbd>r</kbd> | Statistics | 24 hours / 7 days / 30 days / Refresh |

## Command bar

| Command | Opens |
|---|---|
| `:<resource> [ns]` | Any resource, CRDs included (`:pods`, `:deploy kube-system`) |
| `:ns` `:ctx` | Namespaces, clusters |
| `:overview` `:pulses` | Overview, Pulses dashboard |
| `:rightsizing [ns\|all]` `:rsz` | Right-sizing and sizing report (when on) |
| `:helm` `:xray <resource>` `:rbac` `:can-i` | Helm, XRay, RBAC rules, your rights |
| `:alerts` | Alerts of the cluster (Alertmanager API v2) |
| `:traffic`, `:tm` | Traffic map of all namespaces; `:traffic <namespace>` for one |
| `:pf` `:bm` | Port forwards, bookmarks |
| `:ai` `:aikeys` | Assistant, your API keys |
| `:admin [section]` `:users` `:stats` `:audit` `:backup` | Admin console (e.g. `:admin alerts`, `:admin clusters`) |
| `:theme [name]` | 45 themes (default: k9s dark; includes Teleport and Teleport Light; `:theme auto` follows the OS) |
| `:profile [section]` `:activity` `:passwd` `:passkeys` `:sessions` `:telegram` `:logout` | Your account (e.g. `:profile stats`, `1`–`7` switch sections; section `3` is **Chat apps** for Telegram and Mattermost-compatible pairing) |
| `:guide` `:about` | User guide, version |

## Differences from k9s

<details>
<summary>Where k9w deliberately differs, and why</summary>

| k9w | Reason |
|---|---|
| `w` for wide columns | Browsers use `Ctrl-w` to close the tab |
| `:q` does not quit | A page cannot close its own tab |
| `Ctrl-a` marks all rows | There is no aliases view |
| `Shift-f` makes a link | A browser cannot listen on a port; for TCP run `k9w port-forward` |
| `:ctx` lists clusters added by an admin | Not your local kubeconfig contexts |

</details>

---

<div align="center">

[← Configuration](Configuration) &nbsp;|&nbsp; [AI Assistant →](AI-Assistant)

</div>
