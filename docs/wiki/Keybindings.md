# Keybindings

> The keys and commands of k9w, in the k9s style. In the app, `?` shows the keys of the current view.

**On this page:** [Move and navigate](#move-and-navigate) · [Resource lists](#resource-lists) · [Filters](#filters) · [Write actions](#write-actions) · [Logs](#logs) · [Shell](#shell) · [Helm releases (:helm)](#helm-releases-helm) · [Command bar](#command-bar) · [Differences from k9s](#differences-from-k9s)

A summary. The full reference is [docs/keybindings.md](https://github.com/QuanBlue/k9w/blob/master/docs/keybindings.md).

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
| <kbd>Shift-f</kbd> | Port forward |
| <kbd>Shift-j</kbd> | Jump to the owner |
| <kbd>Shift-x</kbd> | XRay of a workload |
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
| <kbd>c</kbd> / <kbd>u</kbd> / <kbd>r</kbd> | Nodes | Cordon / uncordon / drain |
| <kbd>i</kbd> | Pods and workloads | Set image |
| <kbd>t</kbd> / <kbd>s</kbd> | CronJobs | Trigger / suspend or resume |
| <kbd>h</kbd> | Workloads | Rollout history (a read); `r` there rolls back |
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

## Logs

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

All keys go to the container.

| Key | Action |
|---|---|
| <kbd>Ctrl-Shift-X</kbd> | Close the shell |

## Helm releases (`:helm`)

| Key | Action |
|---|---|
| <kbd>r</kbd> | History (there, `r` rolls back) |
| <kbd>y</kbd> / <kbd>d</kbd> | Manifest / notes |
| <kbd>v</kbd> | Values (needs Secret reveal) |
| <kbd>Ctrl-d</kbd> | Uninstall |

## Command bar

| Command | Opens |
|---|---|
| `:<resource> [ns]` | Any resource, CRDs included (`:pods`, `:deploy kube-system`) |
| `:ns` `:ctx` | Namespaces, clusters |
| `:overview` `:pulses` | Overview, Pulses dashboard |
| `:helm` `:xray <resource>` `:rbac` `:can-i` | Helm, XRay, RBAC rules, your rights |
| `:pf` `:bm` | Port forwards, bookmarks |
| `:ai` `:aikeys` | Assistant, your API keys |
| `:admin` `:users` `:audit` `:backup` | Admin console |
| `:theme [name]` | 43 themes (default: k9s dark; `:theme auto` follows the OS) |
| `:passwd` `:passkeys` `:sessions` `:logout` | Your account |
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
