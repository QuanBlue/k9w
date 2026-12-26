# Keybindings

k9w follows k9s conventions where a browser allows it. This page lists every key that works today, per view, the command bar, the write actions, and where k9w deliberately differs from k9s.

Inside the app, `?` opens a help overlay generated from the same key table the code uses, so it always matches the current view.

`:guide` (or `g` in the help overlay, which opens it at the section of the view you are in) opens the user guide: a task-oriented manual in English (`web/src/guide/en.ts`). It has nine sections; the contents on the left show the subsections of the current one. Each section and subsection is a page of its own; a line at the top says where you are and how much of the page you have read. On a narrow screen the contents are behind `Tab` or the `☰` button. The guide is a separate chunk loaded on first use; the first visit points at it once in the status line (`k9w.guide.seen`).

The guide shows only what the reader can do. Sections, paragraphs and single key rows that need a higher role, or a feature the server has off (writes, shell, port forwarding, Secret reveal, the assistant, passkeys at this address, sign-in in dev mode), are left out of the contents, the text and the search. A dim line under the contents then says that some parts are hidden, naming the reader's role or "off on this server". The role is the highest the account has anywhere, on any cluster or namespace, so the guide does not change on a cluster switch: viewer, editor, admin, k9w cluster admin (who sees the four admin sections of that role), `k9w:super-admin`. Dev mode counts as the server kubeconfig's role (usually admin), with no sign-in and no admin console. The sections are numbered in the order shown, so `1`-`9` always match the contents. A link to a hidden section is shown as its title, without a link, and `g` from the key help of a view whose section is hidden opens the nearest shown one. This is help text, not a security boundary: the server checks every request.

| Key | In the guide |
|---|---|
| `j` `k` `↓` `↑` `g` `G` `Ctrl-f` `Ctrl-b` | Scroll; in the contents, move |
| `h` `l` `[` `]` | Previous, next section (in the contents: to the section, open the row) |
| `Tab` | Contents ⇄ text |
| `1`-`9` | Jump to a section |
| `/` | Search titles and text (accents and case are ignored); `Enter` goes to the first match |
| `n` `N` | Next, previous match |
| `f` `Shift-f` | Focus the next, previous link in view; `Enter` follows it |
| `Backspace` | Back to where the link was followed from |
| `?` | Key help instead |
| `Esc` | Clear the search, else close (`q` closes; so does a click outside) |

## Focus rule

Keys do not fire while focus is in a text input, a `select`, the terminal or the YAML editor (which keeps only `Ctrl-s`, and is vim, see [Editor](#editor)). Typing `j` in the filter box inserts the letter. `Esc` leaves the box. Combinations with Alt or Meta, and Ctrl combined with anything other than a single letter, are left to the browser. Ctrl plus a letter that has a binding (`Ctrl-f`, `Ctrl-b`) is taken by k9w while a view has focus, which hides the browser's own shortcut for that key.

A dialog (or the assistant) that is still being loaded holds the keys: the list behind it does not act on them, text, `Backspace` and the first `Enter` are typed into its field once it is there (only into an empty or selected field), and `Esc` cancels the opening.

Keys are read on the whole page, so a mouse click (on a row, the header, the breadcrumbs or empty space) never leaves them dead. Clicking away from the command bar closes it; clicking away from the filter box closes it and keeps the filter.

## What `Esc` does

`Esc` closes the topmost thing first, then goes back one level:

1. The help overlay, the step-up dialog, the command bar or the filter box, if one is open (`Esc` in the filter box also clears the filter).
2. An active filter or search in the current view. (A list keeps its filter when you open one of its objects, and has it again when you come back.)
   In a list with [marked rows](#marking-rows-and-bulk-actions), after the filter: the marks.
3. Otherwise one level of the navigation stack shown in the breadcrumbs: containers to pods, pods of a deployment to deployments, logs or describe to the list, a namespace's pods to the namespaces list.

A view opened with a `:` command, a `0`-`9` namespace key or a typed URL starts a new stack, as in k9s. There `Esc` has nothing to go back to: the view stays and the status line says so. The browser's Back button still returns to the previous view.

In a running shell `Esc` leaves the terminal's input, except in a full-screen program (vim, less), which gets it; see [Shell](#shell).

## When the cluster stops answering

A list that stops updating is marked `[stale 12s]` in its title with the reason, keeps its rows and asks again every few seconds. It refreshes by itself when the API server answers.

## Columns

`w` shows every column of a list. Events are newest first (LAST SEEN) unless you sort by another column, and show COUNT. A frame narrower than 90 characters keeps NAME, STATUS and READY and the other columns that fit, instead of scrolling sideways.

## What your role shows

With the viewer role (in the cluster's access table, or in the namespace you are in) the hints leave out every write, shell, port-forward and Secret key, the header shows `[RO]`, and `?` marks those keys "not allowed for your role". Pressing one still asks the server, which answers with its refusal. A status line message is dropped when you move to another view.

## Unsaved changes

The YAML editor, the Security and Server sections of the admin console and its AI section hold your edits until you save them. Leaving one of them with unsaved edits, by any route (`Esc`, a command, another section, a breadcrumb, the browser's back and forward, switching cluster, signing out), opens an "Unsaved changes" dialog:

| Button | Effect |
|---|---|
| `<Save>`, in the editor `<Apply>` | Save the edits, then go where you were heading. It has the focus |
| `<Discard>` | Drop the edits and go |
| `<Cancel>` or `Esc` | Stay |

- **Editor.** `<Apply>` can open the dialog for an object that changed meanwhile (below). If the apply fails, you stay.
- **Security and Server.** `<Save>` opens the usual summary, asks for a code if needed and restarts k9w; you move on when k9w is back. If you cancel, the save is refused, or k9w moves to another address, you do not. The two sections share their edits, so moving between them asks too.
- **AI.** If the save fails, you stay and the form shows why.
- Closing or reloading the tab shows the browser's own prompt.

## Cluster overview (`:overview`)

k9w opens on the cluster overview, and so does a cluster switch (`:ctx`). A deep link, a bookmark or a sign-in link still opens its own page. `:overview` (`:ov`, `:home`) or a click on the cluster name in the header comes back to it; the `⇄` button next to the name opens the [cluster picker](#cluster-picker-ctx). The overview is read again every 10 seconds while the tab is visible.

It opens on a summary that fits one screen: a strip of tiles (nodes ready, pods running, failing pods, Warning events of the last hour, CPU and memory) above up to four cards, each with its chart and the rows that fit. A tile is coloured only when it needs a look; a click on it opens the card's detail that says more ("Failing pods" opens Needs attention filtered to them).

1. **Needs attention**: pods in CrashLoopBackOff, ImagePullBackOff or ErrImagePull, CreateContainerConfigError, OOMKilled in the last hour, Pending for over a minute (with the scheduler's reason), Failed or Evicted, or restarted 5 times or more with a restart in the last day; Deployments, StatefulSets and DaemonSets with fewer ready than desired; nodes NotReady or cordoned; PVCs Pending; failed Jobs. Chips count the rows by reason; the worst come first and restarts last.
2. **Namespaces**: pods, failing pods, workloads, CPU and memory per namespace, failing ones first, with bars for CPU and memory (the columns are left out without metrics).
3. **Cluster & nodes**: version, nodes ready/total, CPU and memory used against allocatable with a mark at the requests (or why they are not available), the pods by phase, and the health of the [diagnostic](#cluster-diagnostic) (`!`) as badges. Hidden for an account that may not read the nodes.
4. **Warning events & changes**: warnings and changes per 5 minutes of the last hour, then Warning events grouped by reason, with the count and the newest object, and rollouts, scales and spec changes.

A card opens its detail, the full list, at its own address (`/ns/_/overview/<block>`), so Back and Forward work. An account limited to some namespaces sees only those: the server counts nothing else, and the title says "your namespaces".

| Key | In the summary |
|---|---|
| `1`-`4`, or a click on a card | Open that card's detail |
| `Tab` `Shift-Tab` `j` `k` `↓` `↑` | Next, previous card |
| `Enter` | Open the focused card |
| `c` | Open Needs attention with one reason only |
| `r` | Read the overview again now |
| `Esc` | Back |

| Key | In a detail |
|---|---|
| `j` `k` `↓` `↑` `g` `G` | Move |
| `Enter` or a double click | Open: the object in its list (filtered to it, the cursor on it), a namespace's pods, the nodes, the diagnostic |
| `d` | Describe the object of the row |
| `/` | Filter the rows (regex; `!` inverts) |
| `c` | Needs attention: the next reason, then all again |
| `1`-`4` `Tab` `Shift-Tab` | Switch to another detail |
| `r` | Read the overview again now |
| `Esc` | Clear the filter, else back to the summary, the card still focused |

`Esc` from a list opened here comes back to the detail, the cursor on the same row.

## Lists

Applies to every resource list (`:pods`, `:svc`, a custom resource), to drill-down lists such as "pods of a deployment", and to the containers list of a pod. Rows marked "not in containers" are absent from the containers list.

| Key | Action |
|---|---|
| `j` `↓` | Move down |
| `k` `↑` | Move up |
| `g` `Home` | Top |
| `G` `End` | Bottom |
| Mouse wheel | Move the selection one row per notch, like k9s; with `Shift`, `Ctrl` or `Cmd` the browser keeps its own wheel behaviour |
| `Ctrl-f` `PageDown` | Page down |
| `Ctrl-b` `PageUp` | Page up |
| `:` | Open the command bar |
| `?` | Help overlay |
| `!` | Cluster diagnostic: the details behind the status line in the header (see [Cluster diagnostic](#cluster-diagnostic)) |
| `/` | Filter rows: case-insensitive substring or regular expression; a leading `!` inverts the match; `-l` filters by labels, `-f` fuzzy by name (see [Filters](#filters)) |
| `Esc` | Clear the filter if one is set, otherwise go back one level (see [What `Esc` does](#what-esc-does)) |
| `Enter` | Drill down (see below) |
| `w` | Toggle wide columns |
| `N` `A` `S` `R` `T` | Sort by Name, Age, Status, Ready, Restarts. The same key again reverses the order. If the list has no such column, a message says so |
| `Shift-c` `Shift-m` | Pods and nodes: sort by CPU or memory, biggest first; again reverses. Rows without a figure (`n/a`) stay last. Without metrics-server a message says there is nothing to sort by |
| `d` | Describe (not in containers) |
| `y` | YAML (not in containers) |
| `0`-`9` | Namespace shortcuts (see below; top-level namespaced lists only) |
| `l` | Logs (pods and containers); on Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs and Services the [logs of all pods](#logs-of-all-pods) |
| `p` | Previous container logs (pods and containers) |
| `Shift-l` | [Logs of all containers](#logs-of-all-containers) of a pod (pod lists) |
| `s` | Shell (pods and containers); needs the server flag, see below |
| `Shift-d` | Debug containers (pods, containers and nodes); needs `--feature-exec` and debug enabled, see [Debug containers](#debug-containers) |
| `Shift-b` | Bookmark this list (see [Bookmarks](#bookmarks-bm); not in containers) |
| `Shift-f` | Port forward (pods, containers and services); needs the server flag, see [Port forwarding](#port-forwarding) |
| `Shift-j` | Jump to the owner of the row (see [Related objects](#related-objects); not in containers or Helm releases) |
| `Shift-x` | XRay of a pod, workload, Job, CronJob or Service (see [Related objects](#related-objects)) |
| `Space` `Ctrl-Space` `Ctrl-a` `Ctrl-\` | [Mark rows](#marking-rows-and-bulk-actions) (resource lists; not containers or Helm releases) |
| `a` | Assistant panel, when the server has it on (see [Assistant](#assistant-a-ai)) |

### Marking rows and bulk actions

| Key | Action |
|---|---|
| `Space` | Mark or unmark the row under the cursor |
| `Ctrl-Space` | Mark every row from the last marked one to the cursor |
| `Ctrl-a` | Mark every row shown (with a filter on, those that match). k9s uses `Ctrl-a` for aliases |
| `Ctrl-\` | Clear the marks (`Esc` does too, once no filter is set) |
| `Ctrl-click` `Shift-click` | The mouse: mark a row, or a range |

The title says how many rows are marked. A mark stays while you filter or sort, and goes when the object is gone or you leave the list. With marks on, these keys act on **all marked rows**, not on the cursor row: `Ctrl-d` delete, `Ctrl-k` kill (pods), `s` scale (one count for all), `r` restart, and on nodes `c` cordon and `u` uncordon. `e`, `d`, `y`, `l` still open the cursor row. Drain, set image, CronJob trigger and suspend act on one object only: they say so while rows are marked.

The dialog gives the number of objects and the namespaces with their counts, lists them, and says how many of them the filter hides. Delete and kill always ask you to type the number of objects; the others do for more than 5 objects, or when one is in a `kube-*` or `openshift-*` namespace or in a protected namespace. Each object is then written by itself, one after the other, with the same checks and its own audit line as a single action; the dialog shows how each went. A refused row does not stop the others; a refused two-factor verification or an ended session does. `<Stop>`, `Esc` or a click outside stops before the next object. Rows that succeeded are unmarked; the others stay marked.

### Filters

| Typed after `/` | Rows shown |
|---|---|
| `web` | Rows whose text holds `web`, case ignored |
| `!web` | Rows whose text does not hold `web` |
| `^(web\|db)`, `-[0-9]+$` | Rows with a cell that matches the regular expression. `!` inverts it too |
| `-r web.1` | The same, for an expression with no regex characters of its own (`.` alone does not count) |
| `-l app=web,tier!=db` | Objects with these labels. The Kubernetes selector syntax: `k`, `!k`, `k=v`, `k==v`, `k!=v`, `k in (a,b)`, `k notin (a,b)`, `k>1`, `k<1`; a comma means "and" |
| `-f wb7` | Names that hold these characters in this order (`web-5c8-7xk`); the matched characters are marked. Spaces are ignored |

- A filter is a regular expression when it has one of `^ $ * + ? | ( ) [ ] { }` or `\`; otherwise it is plain text (so `10.0.1` and `v1.2` are literal). Write `\[error\]` to find brackets. `^` and `$` mean the start and end of a cell, and a match may span cells (`web.*Running`). Case is ignored.
- Supported: `.`, classes, `\d \w \s \b`, groups, `|`, `* + ? {n,m}`. Not supported: back-references and lookaround. The expression is run by an engine that never backtracks, and is at most 200 characters. A wrong or unsupported one is explained above the table and matched as plain text.
- `/-l` is applied by the cluster: the list is read again with the selector, so objects that do not match are never sent. It is applied when you finish the filter (`Enter`, or a click outside the box), not at every keystroke; a wrong selector shows what is wrong above the table and the rows are then not filtered by labels. In a drill-down (the pods of a deployment) a row must match the object's selector and yours. It works on lists of Kubernetes resources; Helm releases, containers, users and the other tables say so.
- The filter stays in the title (`Pods(default)[3] </-l app=web>`) until `Esc` clears it.
- The filter and the sort order are part of the address (`?filter=...&sort=-AGE`): a link, a reload, [a bookmark](#bookmarks-bm) and `Esc` back from an object bring them back.

### Bookmarks (`:bm`)

`Shift-b` on a list asks for a name and keeps the view: cluster, resource, namespace, filter and sort order. A view that is bookmarked already is renamed. `:bm` (also `:bookmarks`) shows them with the columns `NAME`, `CLUSTER`, `NAMESPACE`, `RESOURCE`, `FILTER` and `SORT`.

| Key | Action |
|---|---|
| `Enter`, double click | Open the view; `Esc` comes back to the bookmarks |
| `r` | Rename |
| `Ctrl-d` | Delete (asks first) |
| `/` | Filter the bookmarks |
| `N` | Sort by name |
| `Esc` | Clear the filter, then go back |

Bookmarks are kept in this browser only (local storage, one list per k9w address, base path and account), at most 100 each. The list an older release kept for the whole browser goes to the first account that opens it. The server never sees the list. Opening one is opening its link: what you may not read stays refused.

### What `Enter` does

| In this list | `Enter` opens |
|---|---|
| Pods | The containers of the pod |
| Containers | Logs of that container |
| Namespaces | The pod list of that namespace; `Esc` returns to the namespaces |
| Services | Pods selected by the service |
| Nodes | Pods scheduled on the node |
| Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs | Pods selected by the object's selector |
| CronJobs | The Jobs it controls (then `Enter` for a Job's pods) |
| CustomResourceDefinitions | The objects it defines, in the namespace you last used (`Esc` returns; `d` and `y` describe the definition) |
| Roles, ClusterRoles | The rules of the role (`d` and `y` still describe it and show its YAML) |
| Anything else | Describe |

### RBAC rules

The rules view (`:rbac`, `Enter` on a Role or ClusterRole, `r` on a RoleBinding or ClusterRoleBinding, which opens the role its `roleRef` names) is the k9s Rbac table: one row per resource and API group with the columns `NAME`, `APIGROUP`, `GET`, `LIST`, `WATCH`, `CREATE`, `PATCH`, `UPDATE`, `DELETE`, `DEL-LIST` (the `deletecollection` verb), `EXTRAS` and `RESOURCE-NAMES`. A green `✓` means the role allows the verb, a red `×` that it does not. The verb `*` marks every column and is listed in `EXTRAS`; other verbs (`bind`, `escalate`, `impersonate`, `use`, `approve`, `sign`...) appear in `EXTRAS`. A subresource such as `pods/exec` shows as `exec`; non-resource URLs (`/healthz`) come last. Rules with the same resource and group merge; a rule limited by `resourceNames` stays on its own row, with the names in `RESOURCE-NAMES`. Rows are sorted by group (core first), then resource. The role is read with your own identity, so a protected namespace or a role you may not read shows the usual error. The table follows changes to the role. `/` filters, `d` and `y` describe the role, `Esc` goes back.

A service without a selector, or a workload with an empty selector, shows a message instead of a list. `Esc` returns to where you came from, with the cursor on the row you left.

### Related objects

`Shift-j` goes from a row to its controlling owner (without a controller, its first owner): the owner's list opens with the cursor on it, so pod, ReplicaSet, Deployment are two presses, and `Esc` walks back. A row without an owner says so. The owner is read from the object's `ownerReferences`; what you may not list shows the usual refusal.

`Shift-x` on a pod, Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, CronJob or Service opens its XRay, the k9s `:xray` tree. Rooted at a workload it walks top-down (Deployment → ReplicaSets → Pods; CronJob → Jobs → Pods; StatefulSet, DaemonSet, Job or Service → Pods). Rooted at a pod it places the controller owner chain above the pod (`Deployment ← ReplicaSet ← Pod`, `StatefulSet ← Pod`, `DaemonSet ← Pod`, `CronJob ← Job ← Pod`) with the cursor focused on the pod. Every pod shows its init, regular and ephemeral containers (`STATUS` with waiting/terminated reason and exit code, `RESTARTS`, and `IMAGE`), the `Node` it runs on, any `Service` in the same namespace whose selector matches its labels, and the ServiceAccount, ConfigMaps, Secrets and PersistentVolumeClaims its spec names. A workload without pods shows what its template names; old ReplicaSets without pods are counted on one line. `:xray <resource> [namespace|all]` (for example `:xray deploy`) shows every object of a resource.

| Key | Action |
|---|---|
| `Enter` | A pod: its containers. A container: its logs. Anything else (owners, Node, Services, refs): describe |
| `d` `y` | Describe, YAML of the object on the line |
| `l` `p` | Logs, previous logs of the pod or container |
| `s` | Shell (needs the server flag) |
| `0`-`9` | Namespace shortcuts (whole-resource `:xray <resource>` only; `0` = all) |
| `/` | Filter lines (substring, `!` inverts; matching lines only, without their parents) |
| `Esc` | Back |

The XRay is read-only and is read again every few seconds. It is read with your own identity: a list you may not read is a line saying "no access" (and a `Node` you may not read stays visible by name from the pod spec as a non-openable line without failing the tree), protected namespaces are left out, and the ConfigMaps, Secrets, claims and accounts are shown by name only and never read. Healthy workloads, nodes, services and running pods/containers use normal text; passive references, completed items and notes are dim; warning or error colours appear only when something is degraded, pending or failing. The tree keeps its order (no sorting), and is cut at 200 roots or 3000 lines with a notice.

### Traffic map (`:traffic`, `:tm`, `Shift-v`)

Available per cluster when enabled in **Admin > Clusters > Edit > General > Traffic map** (`features.trafficmap`). `:traffic [ns|all]` (alias `:tm`) opens the traffic map of all namespaces, or of the named one; `Shift-v` on a Service, Deployment, StatefulSet or DaemonSet row (also in its context menu) opens the focus map around that object.

| Key | Action |
|---|---|
| `v` | Switch between graph and table; the choice is remembered (table only above 150 nodes or 400 edges) |
| `t` | Cycle time window (`15m`, `1h`, `24h`, `7d`) |
| `e` | Toggle failing edges only |
| `Enter` | Table: open the detail (share of failed calls, `p50`, `p95`, and a trend with the failed calls as the red part: point at it, or `←` `→` on it, for the time and values). Graph: open the details of the selected card beside the graph |
| `f` | Open the map around the selected object (graph: also a double click) |
| `h` | Focus mode: toggle 1 hop / 2 hops |
| `n` | Show or hide namespaces: `space` toggles one, `o` keeps only that one, `a` shows all (not in the focus map) |
| `o` | One namespace open: show or leave out its calls with other namespaces (left out at first; not in the focus map) |
| `b` | Graph: group by namespace or by role |
| `i` `c` | Graph: save the whole graph as a PNG, or copy it (https or localhost) |
| `u` | Graph: put moved panels and cards back |
| `Shift` + arrows | Graph by namespace: move the selected card; on a focused panel title the arrows alone move the panel |
| `d` | Describe the Kubernetes object, in the graph inside the details panel (not offered for `Other namespaces`, `External`, `Untraced caller`, or `Unresolved service`) |
| `0`-`9` | Namespace shortcuts in `:traffic` (`0` = all) |
| `/` | Filter rows |
| `r` | Read again |
| `Esc` | Close edge detail or the details panel, clear filter, or go back |

In the graph view, `←`/`→` go to the nearest card in the neighbouring column, `j`/`k`/`↑`/`↓` step through the cards, `+`/`-`/`z` zoom and reset view, dragging pans, and clicking an edge opens its detail modal. Pointing at a card or clicking it dims what it has no arrow with (`Esc` or a click beside the cards ends it); its arrows light up and their lines move from caller to callee. A click (or `Enter`) also opens its details on the right: failed calls, callers, callees, a button to its map, and, where the assistant is on, questions about it. A question is filled into the assistant with the panel's figures; `Enter` there sends it. **Describe**, **Pods** and **Logs** open inside the panel with the keys they have as pages; `Esc` steps back to the details, a click on the graph gives it the keys again, the edge of the panel can be dragged, and **Full page** opens the view as a page. With more than 14 arrows, only failing ones and those of the current card show figures.

The buttons for namespaces, grouping, undo, save and copy are in the bottom right corner of the graph, next to the zoom. The cards are in one panel per namespace, system and monitoring namespaces underneath. Panels are dragged by their title, cards inside their panel (it opens to any side, and its neighbours make room), and the `✕` of a panel hides its namespace. Hidden namespaces are named above the map; a click shows one again. `:traffic <ns>` shows only the calls inside that namespace and to hosts outside the cluster; `o` or the `other namespaces` button adds the rest. Positions, hidden namespaces, that choice, the grouping and graph or table are kept in this browser per account and cluster.

Grouped by role (`b`), the cards are in zones: `Callers`, `Entry` (ingress, gateways), `Services` (callers left, callees right), `Data` and `Dependencies`, with `Platform` (system and monitoring namespaces) underneath. The zone is a guess, from the calls first and usual names second. A card has a dot for pod readiness, the count (`2/2 ready`), and a diamond when callers see failures.

Workloads with no edge in the window are folded under the table and the graph. The table opens with failing calls first, then calls by rate, then network links by bytes. Untraced workloads have a dotted line under their name in the table and a dashed border in the graph (`not traced`); undirected links show `<->` in the table and have no arrow head in the graph. Absent figures are `-`, never `0`. When deleting or scaling a Service, Deployment, StatefulSet or DaemonSet to `0`, k9w shows callers seen in the last 24 h without blocking the dialog. No arrow means not seen, not unused.

### Security check (`:security`)

Available per cluster when enabled in **Admin > Clusters > Edit > General > Security check** (`features.security`), for `k9w:super-admin` and the k9w cluster admins of that cluster. Findings are ordered worst first, with severity counts, a notice of what was not checked (gaps), and tabs (`All`, `Endpoints`, `Images`, `Settings`, `Access`, `Accepted`, `Resolved`). k9w does not test from outside the cluster, does not see rules at a proxy outside, and no finding does not mean secure.

| Key | Action |
|---|---|
| `Enter` `d` | Details of the finding: risk, evidence, `Via` chain, inside and public paths, image CVEs (KEV, EPSS), copyable fix sample, verification steps and Secrets/ConfigMaps to rotate |
| `o` | Open the object of the finding (Describe) |
| `e` | Edit the object with the normal YAML editor (when writes are enabled) |
| `s` | Start a security scan now (super-admin only, with two-factor step-up) |
| `x` | Accept the risk with a reason and end date up to 180 days, or end an acceptance (super-admin only, with two-factor step-up) |
| `a` | Ask the assistant to explain this finding (sends only the finding ID; when the assistant is on) |
| `[` `]` | Previous / next category tab |
| `v` | Cycle severity filter |
| `/` | Filter findings |
| `r` | Read the report again |
| `E` | Export the security report as HTML or Word |
| `Esc` | Close the detail panel or dialog, clear filter, or go back |

### Alerts view (`:alerts`)

The alerts of the cluster, from k9w's own rules and from Prometheus or vmalert, limited to the namespaces you may read. Absent in dev mode.

| Key | Action |
|---|---|
| `Enter` `d` | Details: labels, annotations, receivers, what silences or inhibits the alert |
| `s` | Silence the alert: a new silence with its labels |
| `a` | Ask the assistant about it |
| `o` | Describe the object of the alert |
| `m` | Alerts, or alert groups |
| `v` | Filter by severity (cycles) |
| `t` | Filter by state: active, silenced, inhibited (cycles) |
| `/` | Filter rows |
| `r` | Read again |

### Namespace shortcuts

`0` shows all namespaces. `1` is `default`. `2` to `9` are the namespaces you visited most recently on the current cluster in this browser, newest first (each cluster keeps its own). The header shows the current assignment. Only namespace names are stored, in the browser's local storage. The shortcuts work on top-level lists of namespaced resources, `:rightsizing`, `:traffic`, `:can-i` (`1`-`9`), and whole-resource `:xray <resource>` (not in drill-down lists or the containers list).

## Describe and YAML

| Key | Action |
|---|---|
| `j` `k` `↓` `↑` `g` `G` `Ctrl-f` `Ctrl-b` and the page and home keys | Scroll, as in lists |
| `/` | Search; matches highlight as you type |
| `n` | Next match |
| `N` | Previous match |
| `w` | Toggle line wrap |
| `h` `l` `←` `→` | Scroll sideways |
| `Esc` | Clear the search if one is active, otherwise go back |
| `:` `?` | Command bar and help |
| `e` | Edit this object (when writes are on) |
| `a` | Assistant panel, when the server has it on |
| `x` | Decode, on a Secret (when reveal is on) |

Characters that hide text or change its direction (bidi overrides, zero-width characters, soft hyphens) are drawn as marks such as `‹U+202E›` in tables, describe, YAML, decode and logs, and a copy reads as what is shown; a log saved with `Ctrl-s` keeps the raw lines. Decoded Secrets and Helm values are hidden again after 60 seconds without input or when the tab is hidden; `Enter` shows them again.

Secret values show as `********`; see [security.md](security.md). Describe output is generated by k9w from the object and its events. It does not match `kubectl describe` line for line.

## Logs

Opened with `l` (follow) or `p` (previous container instance, not followed). If the pod has several containers and none was chosen, a picker opens first; init containers are listed and marked.

| Key | Action |
|---|---|
| `j` `k` `↓` `↑` `Ctrl-f` `Ctrl-b` and the page keys | Scroll. Scrolling up turns autoscroll off |
| `g` `Home` | Top; autoscroll off |
| `G` `End` | Bottom; autoscroll on |
| `0` | Range `tail`: restart the stream with the last 200 lines (the default) |
| `1` | Range `head`: restart from the start of the log; the stream stops once 5,000 lines are shown and a marker says the rest was cut |
| `2` `3` `4` `5` `6` | Range `1m` `5m` `15m` `30m` `1h`: restart with the lines of the last minute, 5, 15, 30 minutes, hour |
| `Shift-c` | Clear the view |
| `c` | Copy the lines in view (as filtered, with timestamps if shown) to the clipboard |
| `m` | Insert a mark line with the time |
| `Ctrl-s` | Save the lines in view as `<pod>-<container>-<time>.log` (a download; the browser's "save page" is not triggered) |
| `s` | Toggle autoscroll |
| `Shift-l` | Toggle column lock: keep the sideways scroll position while lines arrive (off: following snaps back to column 0) |
| `f` | Toggle full screen: hide the header and the breadcrumbs |
| `t` | Toggle timestamps |
| `w` | Toggle line wrap (off by default; long lines scroll sideways) |
| `h` `l` `←` `→` | Scroll sideways |
| `/` | Filter lines (substring or [regular expression](#filters); `!` inverts). `^` is the start of the line, the time or the prefix |
| `Esc` | Leave full screen, else clear the filter if set, otherwise go back |
| `a` | Assistant panel, when the server has it on |
| `:` `?` | Command bar and help |

As in k9s, the header shows the range presets where the namespace shortcuts usually are, the frame title shows the range (`Logs(ns/pod:container)[tail]`), and a status line under it shows the five toggles. The toggles are kept when the range changes. The view keeps the newest 5,000 lines. If the connection drops, the stream resumes with the lines written since the last one received and prints a marker that some lines may be repeated or missing. A previous-instance view does not resume.

### Logs of all pods

`l` on a Deployment, StatefulSet, DaemonSet, ReplicaSet, Job or Service opens one log view of all the pods its selector matches: every app container and sidecar, each line behind a coloured `pod/container` prefix. The title reads `Logs(ns/name:deployment)[tail] <2 pods, 4 containers>`. All keys and ranges above work, and:

| Key | Action |
|---|---|
| `p` | Show or hide the prefix. Hidden, it is also left out of `c` and `Ctrl-s`, and `/` no longer matches it |
| `/` | Filter lines; with the prefix shown, `/pod-name` keeps one pod and `/!pod-name` hides it |
| `Ctrl-s` | Save as `<kind>-<name>-<time>.log` |

- At most 20 containers are followed at once (pods in name order); a notice says how many pods are left out. A slot that becomes free is filled.
- Pods that appear (a rollout, a scale up) are picked up. A pod that goes ends with `── pod <name> is gone ──`. A container that is not ready yet is tried again, and a restarted one is read on.
- Lines appear in the order they arrive; with timestamps on (`t`) they can be a little out of time order right after the view opens. Range `1` (head) shares the 5,000 lines between all containers.
- Each container is a log stream of its own, with the same permission checks as the logs of one pod.

### Logs of all containers

`Shift-l` on a pod in a pod list, or the last entry of the logs container picker, follows every container of the pod in one view, init containers included, each line behind a coloured container prefix. The title reads `Logs(ns/name:all containers)[tail] <3 containers>`. The keys, ranges, the 5,000-line buffer, `p` (prefix) and the limit of 20 streams are those of the [logs of all pods](#logs-of-all-pods). Each container is a log stream of its own: the same permission checks, limits and audit line as the logs of one container. There are no previous-instance logs of all containers; use `p` on the pod and pick a container.

## Container picker

Shown for logs and shell when a pod has more than one container. The shell picker lists app containers only, not init containers. The logs picker (not the previous-logs one) ends with `all containers`.

| Key | Action |
|---|---|
| `j` `↓` / `k` `↑` | Move |
| `g` `Home` / `G` `End` | First / last |
| `1`-`9` | Choose that entry |
| `Enter` | Choose the highlighted entry |
| `Esc` | Cancel and go back |

## Shell

Needs `--feature-exec` on the server. Without it, pressing `s` shows a message and sends nothing; a direct link to a shell view shows a banner.

`s` and the container picker start the shell at once, in a new tab of the terminal area (see [Terminal tabs](#terminal-tabs)). A shell link reached any other way (a link, a reload, browser back or forward, a breadcrumb) first asks, naming the namespace, pod and container. `<Cancel>` has the focus: `Tab` or `Shift-Tab` to `<Open shell>` and press `Enter`; `Esc` goes back.

While the terminal runs, every key goes to the container, including `:`. `Esc` at the prompt hands the keyboard to the page instead, so `:pods` or `:nodes` works as in any view; the shell keeps running, and `Esc` again or a click goes back into it. A full-screen program (vim, less, htop, tmux) gets `Esc` as usual. To send `Esc` to a shell in vi mode, or to a program that is not full screen, press `Ctrl-[`. The shell is `bash` if the image has it, otherwise `sh`. Interactive pod, debug and node shells start with an Ubuntu-style colored `user@host:path$` prompt (`#` for root) that stays active in any `bash` started later (such as after `chroot /host` in node debug), and add `ls` colors and `ll` when missing.

As you type on a normal prompt line, dim ghost command suggestions appear from commands typed earlier in this session plus built-in suggestions (`Tab` or `→` accepts the suggestion; `Esc` dismisses it). When no suggestion is shown, `Tab` and `→` go straight to the shell. Switch off input methods that compose characters while typing in the terminal (composed keystrokes arrive as backspace plus replacement and can garble the line).

| Key | Action |
|---|---|
| `Tab` or `→` | Accept the shown ghost command suggestion (otherwise sent to the shell) |
| `Esc` | Dismiss the shown ghost command suggestion ; without one, leave the terminal's input (`:` works then), or go back into it. Full-screen programs such as vim get it |
| `Ctrl-Shift-X` | Go back to the previous view; the terminal keeps running in its tab. Shown in the frame title and the header. Terminal programs see the same code as `Ctrl-x` (with or without Shift), so k9w takes only the Shift form. Browsers do not reserve it (Firefox uses it to flip text direction in text fields; k9w blocks that in the terminal) |
| `:` `?` with focus outside the terminal | Command bar and help |

| Event | Result |
|---|---|
| The session ends (`exit`, `Ctrl-d`, an error, idle timeout, lost connection) | The tab closes and a notification says why |
| `Ctrl-Shift-X` | You return to the previous view; the shell keeps running |
| The server needs a recent two-factor verification | A "Verify it's you" dialog opens; see below |

A shell that gets no input for the idle timeout (default 15 minutes, `--exec-idle-timeout`) is closed by the server, and every shell after the maximum lifetime (default 4 hours, `--exec-max-lifetime`).

## Debug containers

Needs `--feature-exec` (`feature-exec`), global `--feature-debug` (`feature-debug` in **Admin > Server > Debug**), and the cluster's Debug switch in **Admin > Clusters > Edit > Debug** (nodes also require the cluster's Node debug switch and an admin / cluster-admin role). Without them, `Shift-d` is hidden from hints and refused with a reason.

`Shift-d` on a pod, a container in the Containers view, or a node opens the Debug dialog. The **Mode**, **Profile**, **Target container**, **Replace command**, and **Attach to** dropdowns explain each choice inside the open list; other fields and checkboxes carry an `ⓘ` tip (hover, focus, or tap):

- **Mode**: **Ephemeral container** or **Copy pod** on pods and containers; **Node** only on nodes.
- **Image**: chosen strictly from the administrator's allowlist (`debug-images`).
- **Profile**: `general`, `baseline`, `restricted`, `netadmin`, plus `sysadmin` (privileged) only when `debug-sysadmin-profile` is enabled.
- **Target container** (ephemeral): defaults to the first running container (or the selected container from Containers), or `(none)`.
- **Command**: defaults to `sh` (split into arguments, supporting single and double quotes).
- **Copy options**: share processes (on), strip labels (on), strip probes (on), set image per container, replace the command of one container (default `sleep infinity`), and choose whether to attach to the debug container or that container.
- **Node debug**: the shell runs in the debug image with the node's `/` mounted at `/host`. Run `chroot /host` to use the node's own tools (`systemctl`, `journalctl`, `crictl`); on a control-plane node `kubectl` needs `--kubeconfig /etc/kubernetes/admin.conf`. `chroot /host bash --norc` skips the node's bashrc when its prompt script prints errors.

| Key | In the debug dialog / session |
|---|---|
| `Tab` `Shift-Tab` | Next or previous field or button |
| `Enter` | `<OK>` (start the debug session) |
| `Esc`, click outside | Cancel the dialog |
| `Esc` `Ctrl-c` while it starts | Cancel the debug session |
| `Ctrl-Shift-X` | Go back; the debug session keeps running in its tab |
| `alt-w` | Close the tab (asks first while the session runs; ends it and deletes a copy or node debug pod) |
| `Esc` `Enter` | Go back after the session finished |

Each debug session opens in a new tab of the terminal area (see [Terminal tabs](#terminal-tabs)). While the container starts, progress lines (`debugStatus`) appear above the terminal; once attached, the title shows `debug <pod>/<container>`. When the session ends, the tab closes and a flash says what happened to the pod or container: copy and node debug pods are deleted (or kept/failed, with their TTL as a safety net), while an ephemeral container stays in the pod until the pod is replaced and is visible in the Containers view (`EPHEMERAL` column) and the logs/shell pickers.

## Terminal tabs

Every shell and debug session (pod, copy pod, node) is a tab of the terminal area, like the terminals of Teleport. `s` and `Shift-d` open a new tab and switch to the area; the other tabs keep running. The area is `:term` (also `:terms`, `:terminals`); leaving it (`Ctrl-Shift-X` or switching views) keeps every tab running, and the header shows `N terminals` (only while there are tabs), which leads back.

The tab bar shows each tab's number, its target (`pod/container`, `node/<name>`, `debug <pod>`), the cluster in the cluster's label and colour, and its state: `●` live, a spinner while it starts. `×` closes a tab. When a session ends, its tab closes automatically.

| Key | Action |
|---|---|
| `alt-1`-`alt-9`, click | Switch to tab 1-9 |
| `alt-←` `alt-→` | Previous or next tab |
| `alt-t`, `+` | New terminal: a picker over the pods and nodes of every cluster you can see; type to find, `Tab` toggles between **Shell in a pod** and **Debug a pod or node**, `Enter` opens (then the container picker or the Debug dialog) |
| `alt-w` | Close the tab (asks first while it runs) |
| `alt-\` | Split view: two panes side by side, each fitted to its half |
| `alt-Tab` or `alt-o`, click | Move the focus to the other pane (in split view) |

The `alt` keys work while the terminal has the focus; the terminal does not see them. Many systems take `alt-Tab` for the window switcher, hence `alt-o`. At most 8 terminals run at once (the server's limit, `terminal.maxSessions` in `/api/me`); `+` and `alt-t` are disabled at the limit, and a refusal by the server leaves no tab behind.

**Files.** `⬆` uploads a file of your computer into the active tab's container: pick it or drop it on the terminal, choose the directory (default `/tmp`), and a progress bar follows the upload. `⬇` asks for an absolute path in the container and saves the file through the browser, with progress when its size is known. Files above the server's limit (`terminal.fileMaxBytes`, default 20 MiB) are refused before anything is sent, and so are file names with `..`, `/` or longer than 255 bytes. At most 3 transfers per user run at once. The container needs `sh` and `cat` for this (and `stat` or `wc` to download); a distroless image is refused with that reason.

Reloading the page or signing out clears the terminal tabs. Use `alt-t` or `+` to start a new session.

## Port forwarding

Needs `--feature-port-forward` on the server. Without it `Shift-f` does nothing, `:pf` is an unknown command, and neither is listed in the header or in `?`. A browser cannot listen on a port of your computer, so the result is a link served by k9w; [security.md](security.md#port-forwarding) says what that link gives away.

`Shift-f` on a pod, a container or a service opens a dialog like the one of k9s: choose a declared port, or type another (for a service, one of its ports; k9w picks a ready pod behind it). With login on it needs a TOTP code from the last 15 minutes. The result shows the link, with `<Open>` (a new tab), `<Copy>` and `<Close>`.

The dialog's `Type` field chooses between `HTTP` (that link) and `TCP`, for databases and other protocols a browser cannot speak. A TCP forward shows a command and the link; run the command on your own computer and paste the link at its prompt:

```
k9w port-forward --local-port 5432
```

It listens on `127.0.0.1` only (`--address ::1` for IPv6), carries every local connection to the pod port through k9w, and exits when the forward ends. `K9W_PF_LINK` or `--link-file` give the link without a prompt, `--ca-file` trusts a private certificate authority. The link is never taken as an argument, which other users of the machine could read.

The command is the `k9w` program itself, on your computer: [download it](../README.md#download-the-k9w-program) from the [releases page](https://github.com/QuanBlue/k9w/releases) (the dialog links to it) and [verify it](security.md#verify-the-program). Take the version of your server. Releases up to 0.1.0 have no program: build it from a checkout of the repository (`go build ./cmd/k9w`).

| Key | In the dialog |
|---|---|
| `Tab` `Shift-Tab` | Next or previous field or button |
| `Enter` | `<OK>`, or the focused button |
| `←` `→` | Move between the buttons of the result |
| `Esc`, a click outside | Close |

`:pf` lists your active forwards of every cluster with pod, port, service, type (`http` or `tcp`), idle time, bytes in and out, and age.

| Key | In `:pf` |
|---|---|
| `Ctrl-d` `Delete` | Stop the selected forward, after a confirmation |
| `Enter` | Show its link again, only in the tab that started it |
| `j` `k` `g` `G` `/`, sort keys, `Esc` | As in lists |

## Sign-in screens and dialogs

These are ordinary forms. `Tab` and `Enter` behave as in any web form. There are no single-letter shortcuts.

| Screen | Controls |
|---|---|
| Sign in | Username, password, `<Sign in>` |
| Two-factor verification | `<Use passkey>` when you have one that works here, or the 6-digit code; links switch between passkey, code and recovery code |
| Set up two-factor | QR code and secret, code field, `<Confirm>`; or, by link, a passkey name and `<Create passkey>` |
| Recovery codes | `<Copy codes>`, a checkbox "I saved my recovery codes", `<Continue>` (enabled after the checkbox) |
| Verify it's you (step-up) | Code field and `<Verify>`, or `<Use passkey>`; `<Cancel>`; `Esc` cancels |
| Cannot reach the API / Access denied | `<Retry>`; the first screen also retries by itself after 5 seconds |

### Dropdowns in forms

Every choice in a form (the access table's subject and role, a cluster's colour and context, the
delete dialog's propagation, the port forward's port and type, the audit log's filters, the AI
page's provider type, effort and metrics authentication) is k9w's own dropdown, drawn in the
theme. Text fields with suggestions (the access table's name and namespaces) open the same list
under the field as you type; free text stays allowed.

| Key | Action |
|---|---|
| `Enter` `Space` `↓` `↑` | Open the list (on a text field: `↓`) |
| `j` `k` `↑` `↓` | Move (on a text field or in the filter, the arrows only: letters are text) |
| `PgUp` `PgDn` `Home` `End` | A page, first, last (`Home`/`End` stay with the text in a text field) |
| `Enter` `Space` | Pick (`Space` not on a text field) |
| a letter | Jump to the next option starting with it |
| `/` | Filter the list (shown from the start on a long one) |
| `Esc` | Close the list; the dialog stays. A second `Esc` closes the dialog |
| `Tab` | Close the list and move on |

A click outside closes the list. Options that cannot be chosen are shown dim, with the reason.

### My passkeys

Opened with `:passkeys` or the `passkeys` button next to your name.

| Key | Action |
|---|---|
| `j` `k` `↑` `↓` | Select |
| `g` `G` `Home` `End` | First, last |
| `a` | Add a passkey: a name (and your password, for an account without a second factor), then the browser's prompt |
| `r` | Rename |
| `d` `Ctrl-d` | Delete (asks first; your other sessions end) |
| `Esc` | Close |

Adding, renaming and deleting need a two-factor verification from the last 5 minutes.

## Command bar

Press `:`. `Enter` runs the command, `Esc` closes the bar. A grey suggestion appears as you type: `Tab` or `→` (at the end of the text) accepts it, `↑` and `↓` cycle through alternatives.

| Command | Result |
|---|---|
| `:<resource>` | Open that resource list in the current namespace (cluster-scoped resources have none) |
| `:<resource> <ns>` | Open it in namespace `<ns>`. `all`, `_all`, `-a` or `--all-namespaces` mean all namespaces. Refused for cluster-scoped resources |
| `:ns` | Open the namespaces list. `:namespace` and `:namespaces` are the same |
| `:ns <name>` | Switch namespace, staying on the current resource list (or pods when not on one). `:ns all` selects all namespaces |
| `:overview` `:ov` `:home` | The [cluster overview](#cluster-overview-overview), the page k9w opens on |
| `:pulses [namespace\|all]` `:pulse` `:pu` | The Pulses dashboard (see below): a tile per kind of object with healthy/unhealthy counts and their history |
| `:bm` `:bookmarks` | The [bookmarks](#bookmarks-bm) of this browser |
| `:alerts` `:alert` | The [alerts](#alerts-view-alerts) of this cluster |
| `:term` `:terms` `:terminals` | The [terminal tabs](#terminal-tabs) |
| `:help` `:h` `:?` | Help overlay |
| `:guide` `:manual` `:tutorial` `:docs` | User guide (see below) |
| `:about` `:version` | About k9w: version, license, repository and author. `s` opens the repository on GitHub to star it, `c` copies its URL, `Esc` closes |
| `:rbac` | Open the ClusterRoles list (`Enter` on a row shows its rules, see [RBAC rules](#rbac-rules)) |
| `:rbac <clusterrole>` | The rules of that ClusterRole, e.g. `:rbac view`; `Esc` returns to the ClusterRoles list |
| `:rbac <namespace>/<role>` | The rules of a namespaced Role |
| `:can-i` `[namespace]` (`:cani`) | What you may do in a namespace: the resource and verb table of [RBAC rules](#rbac-rules), cluster-wide grants included. `:ns` and the number keys of namespaces switch it |
| `:can-i <verb> <resource> [name]` | One check, answered `yes` or `no` in the status line, e.g. `:can-i delete deploy -n team`; `-n all` asks about all namespaces |
| `:can-i ... --as <user>` | The same about another k9w account (members of `k9w:super-admin`) |
| `:ctx` `:context` `:cluster` | Cluster picker (see Clusters below): the clusters you may use, with status and version |
| `:ctx <id>` | Switch to cluster `<id>` (ids autocomplete; a display name that is unique works too). `:ctx default` is the primary cluster |
| `:theme` | Theme picker (see below) |
| `:theme <name>` | Choose a theme by name, e.g. `:theme dracula`; names autocomplete. `light` and `dark` still mean `k9w-light` and `k9s` |
| `:theme auto [dark] [light]` | Follow the operating system's light or dark setting, optionally choosing the theme for each, e.g. `:theme auto nord github-light` |
| `:profile [section]` `:me` | Your [personal profile page](#personal-profile-profile): `overview`, `security`, `telegram` (Chat apps), `preferences`, `ai`, `activity`, `stats` (also click your username in the header) |
| `:activity` | Your recent sign-ins, security events and changes (Profile › Activity; with login) |
| `:logout` | Sign out of this session (with login: local or in-cluster mode) |
| `:sessions` `:session` | Profile › Security, focused on Sessions (with login): `j`/`k` select, `d` or `ctrl-d` ends the selected one (not the current one) |
| `:logout-all` | Sign out of every session of this account (with login) |
| `:passwd` `:password` | Change your password (with login); every session of the account ends |
| `:passkeys` `:passkey` | Profile › Security, focused on Passkeys (with login): `a` add, `r` rename, `d`/`ctrl-d` delete |
| `:telegram` `:tg` | Profile › Chat apps (with login): generate a pairing code, confirm a Telegram or Mattermost-compatible claim, set up an authenticator app if needed, switch security messages or send a test one, or unpair a personal chat account |
| `:admin` `[section]` | The admin console (local and in-cluster mode, members of `k9w:super-admin`, and k9w cluster admins for `users`, `audit`, `clusters` and `stats` of their clusters); also the Admin toolbar button. Sections: `users`, `audit`, `security`, `server`, `ai`, `clusters`, `stats`, `backup` |
| `:users` `:accounts` | Admin console, Users section |
| `:audit` | Admin console, Audit log section |
| `:settings` | Admin console, Security section |
| `:aiadmin` | Admin console, AI section (same as `:admin ai`) |
| `:backup` `:backups` | Admin console, Backup section (same as `:admin backup`) |
| `:aikeys` | "My API keys": your own key per provider (only when the assistant is on for your account) |
| `:ai` `:assistant` | The assistant, in the panel beside the view (only when the server has `--feature-ai` on for your account; otherwise it is an unknown command) |
| `:pf` `:portforwards` `:portforward` | Your port forwards (only when the server has `--feature-port-forward`; otherwise it is an unknown command), see [Port forwarding](#port-forwarding) |
| `:rightsizing [ns\|all]` `:rsz` | Requests and limits against real use: `[` `]` switch tabs (Workloads, Volumes, Nodes, Projection), `0`-`9` switch namespaces, `u` or `Enter` shows and applies a suggestion, `d` describes the workload, `p` cycles the period, `v` groups, `o` options, `x` exports, `r` reads again (only when the server has right-sizing on) |
| `:traffic [ns\|all]` `:tm` | Service traffic map: graph first, `v` graph/table, `t` window (`15m`, `1h`, `24h`, `7d`), `e` only failing, `Enter` edge detail or workload details, `f` focus object, `h` 1/2 hops in focus mode, `n` hide namespaces, `o` calls with other namespaces, `b` group by namespace / role, `i` save image, `d` describe, `0`-`9` namespaces, `/` filter, `r` read again (only when enabled for this cluster) |
| `:security` | Security check of this cluster: exposed endpoints, image CVEs, unsafe settings and wide rights; `Enter`/`d` details, `o` open object, `e` edit, `s` scan, `x` accept/end acceptance, `a` ask assistant, `[`/`]` tabs, `v` severity, `/` filter, `r` read again, `E` export (only when enabled for this cluster and for super-admins or cluster admins) |
| `:q` `:quit` `:q!` `:exit` | Only show a message: close the browser tab to quit |

In dev mode there is no login, so `:logout` only says there is nothing to sign out of. With login on, a `[logout]` link in the header does the same as `:logout`.

### Personal profile (`:profile`, `:me`)

The personal profile page is available to every role (`viewer` included) at `/ns/_/k9w-profile/<section>`. In local and in-cluster mode the sidebar lists up to seven sections: `1 Overview`, `2 Security`, `3 Chat apps`, `4 Preferences`, `5 AI` (only when the assistant is enabled for your account), `6 Activity` and `7 Statistics`. Dev mode shows `Preferences` only.

| Key | Action |
|---|---|
| `1`–`7` | Jump to a section (numbered in the order shown) |
| `Tab` `Shift-Tab` | Move focus between the sidebar and the blocks/controls of the section |
| `j` `k` `↓` `↑` `g` `G` | In the sidebar: switch section; in Passkeys, Sessions and Activity lists: move the cursor (`Enter` in Activity opens event details) |
| `d` `w` `m` `r` | In Statistics: switch period (`24h`, `7d`, `30d`) and refresh |
| `Enter` | In the sidebar: open the section (focus moves to content) |
| `Esc` | Back to where Profile was opened from |

- **Overview:** username, groups, active session count, your role on each cluster, and a security checklist (at least two usable factors, at least 3 recovery codes left, passkey health at this address, Telegram pairing suggestion when available, and multiple-session info) where every item jumps straight to its section.
- **Security:** change password, self-service Authenticator app (`Set up`, `Move to a new device`, `Remove` while another usable factor remains), Recovery codes (`N of 10 left`, `Make new codes`), Passkeys (`a` add, `r` rename, `d`/`Ctrl-d` delete) and Sessions (`d`/`Ctrl-d` end another session). Moving or removing an authenticator app, or deleting a passkey, rotates your session and ends your other sessions; adding an authenticator or making new recovery codes keeps sessions open.
- **Chat apps:** pair or unpair your personal Telegram and/or Mattermost-compatible account, switch account security messages or send a test notice, or set up an authenticator app directly if your account does not have one yet.
- **Preferences:** theme (`:theme`), personal display timezone (`personal > server > browser`; selecting Browser local overrides a server timezone), start page at `/` (Overview, Pulses, a bookmark, or the last page you viewed; deep links are never overridden), line wrap, and `Reset to defaults` (clears synced preferences after confirmation). Every other change applies immediately and syncs with your account.
- **AI** (when enabled): default model (`k9w.ai.model`), answer language (`k9w.ai.language`: Same as the question by default, or English, Vietnamese and about 90 other common languages; type to filter the list. The web assistant uses your preference, and chat apps use it when the asker has a paired account), personal API keys (`:aikeys`, shown only when at least one provider sets `allowUserKeys: true`), saved conversation count, and `Delete all my conversations` with confirmation.
- **Activity** (`:activity`): your own recent sign-ins, security events and changes (`TIME`, `WHAT`, `OBJECT`, `FROM WHERE`, `OUTCOME`), client-side filter (`All`, `Sign-in & security`, `Changes`) and `Load more`. Events by another user show their name and never their IP address; for 2FA accounts the password step is never labelled as a completed sign-in.
- **Statistics** (`:profile stats`): your own activity counts over `24h` (`d`), `7d` (`w`) or `30d` (`m`), with `r` to refresh: sign-ins (ok/failed), writes/changes by kind (`apply`, `delete`, `scale`, `restart`, ...), Secret reveals, shells/exec, port forwards, AI questions, and per-hour/per-day charts.

### Admin console (`:admin`)

The console is one view with a sidebar (`Admin`: `1 Users`, `2 Clusters`, `3 Security`, `4 Server`, `5 AI`, `6 Backup`, `7 Statistics`, `8 Audit log`) and the section on its right. Its address is `/ns/_/admin/<section>`, with the `/c/<id>` prefix of the cluster you came from when you were not on the default one (the console is the same in every cluster; the prefix only keeps Esc and the crumbs in place); the old `/ns/_/users` leads to the Users section. The header's number column lists the sections.

In a cluster **Users**, **Audit log**, **AI**, **Clusters**, **Statistics** and **Backup** work. The Security and Server sections are read-only there, and the group keys of Users exist in local mode only ([deploy.md](deploy.md#admin-console-in-a-cluster)).

| Key | Action |
|---|---|
| `1` `2` `3` `4` `5` `6` `7` `8` | Jump to a section |
| `Tab` `Shift-Tab` | Move the focus between the sidebar and the content |
| `j` `k` `↓` `↑` `g` `G` | In the sidebar: previous or next section, first, last |
| `Enter` | In the sidebar: open the section (the focus goes to the content) |
| `Esc` | Back to where the console was opened from |
| `Shift-c` | Confirm pending network settings (see Security and Server) |

### Users (`:users`, section 1)

Above the table are `create user (a)`, `create group (n)`, the view switch `view: tree (v)` / `view: flat (v)` and `ⓘ Roles (i)`; press `?` to see all keys, and `/` filters the table. A right click on a row opens its menu: a user row has `Edit` (the Edit user modal), `End sessions` and `Delete`, a group row the actions on the group. The selected or hovered row shows small buttons: a user has one `edit` button, which opens the Edit user modal (its groups, 2FA and status, then edit groups, reset password, reset 2FA, end sessions, clear sign-in waits while it has some, enable or disable, remove from the group in the tree, and delete, each with its key; the keys work in the modal too, Tab moves between the buttons, Esc or a click outside closes it); a group has info, add member and delete (fold with `h` `l`). In the tree, members hang under their group with `├─`, the last one with `└─`. The table fits the pane: long ACCESS text ends in an ellipsis (the full text is the tooltip). A column header click or `N` `S` sorts the tree: groups among themselves and the users inside each group, so a user always stays under its group. A click selects a row, a double click does what `Enter` does, and the confirm dialogs stay. Your own account has no buttons (you cannot change it here). The buttons never take the keyboard focus.

| Key | Action |
|---|---|
| `a` | Add a user: name and groups; k9w shows a one-time enrollment link once |
| `Enter` | Open the Edit user modal (its facts, and every action with its key) |
| `e` | Edit the groups (the user's sessions end) |
| `s` | Disable (asks first; sessions end) or enable |
| `p` | New enrollment link for a new password (asks first; sessions end, two-factor stays) |
| `t` | Reset two-factor: the authenticator, the passkeys and the recovery codes go, the user sets up a new factor at the next sign-in |
| `x` | End the user's sessions |
| `u` | Clear sign-in waits |
| `Ctrl-d` | Delete (type the name to confirm) |
| `v` | Groups tree / flat list (also the `view:` button above the table) |
| `h` `l` `←` `→` | Fold / unfold a group |
| `n` | New group |
| `i` | What a group can do: the group under the cursor (a user: their first group), with its limits, its rows per cluster and what the STATUS and ACCESS warnings mean; pages `2` `3` `4` add the access-table roles, a comparison of the built-in groups and the table's columns. Also `ⓘ Roles` above the table, `info` on a group row, `ⓘ` or `i` beside a group in the user dialogs and in the add-members dialog. `Esc` or a click outside closes |
| `m` | Add members to the group (on a group row). The dialog also has `<New user>` (`a` outside the filter field): the add-user dialog opens over it with the group ticked, shows the enrollment link once, and returns with the new user listed as added. `Esc` closes the topmost dialog |
| `-` | Remove the user from the group |
| `D` | Delete the group (on a group row) |

Every change needs a two-factor verification from the last 5 minutes; k9w asks for it when it is older. Your own account, marked `(*)`, cannot be changed here.

**A k9w cluster admin** (a `cluster-admin` row in a cluster's access table; not the Kubernetes ClusterRole) sees only the Users, Clusters, Statistics and Audit log sections (numbered 1-4), for its own clusters; the other sections are not shown. In Users it sees the accounts with rights on its clusters; one it may not manage (rights elsewhere, or more than viewer or editor in listed namespaces) is read-only: its row buttons are off (the tooltip says why) and its keys answer with the reason. `a` opens a dialog for a new account with a cluster it administers, a role (`viewer` or `editor`) and namespaces; groups cannot be changed. In Clusters, `a` (add), `Ctrl-d` (delete), `Shift-r` (right-sizing) and `y` (manifest) are off; `e` opens the Edit cluster modal with only its permitted tabs (`General` — name editable on remote clusters, connection read-only; `Access` — only `viewer` and `editor` rows of users in listed namespaces, never `kube-system` or a protected namespace, with other rows read-only; `Label & colour`; and `Metrics source` read-only showing only the kind). Audit log and Statistics show its clusters' events only. The rules are in [security.md](security.md#who-may-change-a-cluster-administrator).

**New links after a change that gives rights.** When a change of groups or of an access table gives an account a new cluster, more than a viewer's rights on a cluster, the cluster admin role or a right only a super-admin gives (or `k9w:super-admin`), or takes it out of the reach of a cluster admin who could manage it, its sessions end. If it had not finished enrolling, or had a link or temporary password pending, the old one stops working and k9w shows a new link, once, to hand over (one dialog per account; a cluster admin who may no longer manage the account is told a link was made but not shown it, and a super-admin resets the account).

### Clusters (`:admin clusters`, section 2)

The primary cluster (k9w's own kubeconfig, id `default`, marked primary, listed first) and the remote clusters an admin added. Columns ID, NAME, MARK (the label and colour set with `m`), SERVER, STATUS (`ok`, `unreachable`, `unknown`, from the server's monitor), VERSION, NODES (ready/total), CPU and MEM (percent of allocatable, `-` without metrics-server), LATENCY (of the last probe) and LAST ERROR; `w` adds AUTH, MODE (`impersonation`, or `shared identity` in the warning colour for a cluster whose credentials cannot impersonate; a banner then says that its Kubernetes audit log shows only the kubeconfig's name), ACCESS (the number of entries of the access table, `admins only` when it is empty) and RBAC (`ok`, or `out of date` when the manifest changed since it was applied) and UPDATED. LAST ERROR is shortened; the selected row's full error and its age show on a line under the table. The monitor checks every 60 s, backing off while a cluster is down, and the table reads it again every 60 s; `r` reads now. The toolbar above the table has an `add cluster (a)` button (disabled, with the reason as its tooltip, when the clusters cannot be stored); press `?` to see all keys. Right-clicking a row opens the cluster action menu (`Open`, `Edit`, `Test connection`, `Delete`) with an info tooltip for each option (shown on hover or when moving with `j`/`k`/arrows). Each row also has an `edit` button, which opens the tabbed **Edit cluster** modal (`General`, `Access`, `Label & colour`, `Metrics source`, `Right-sizing`, `RBAC YAML`, `Alerts` for super-admins; the permitted tabs for cluster admins). Inside the modal, number keys `1`–`n`, `[`/`]`, or clicks switch tabs, `*` marks tabs with unsaved changes; the long tabs (**General**, **Alerts**) have a section sidebar on the left (`j`/`k`/`↑`/`↓` move, `g`/`G` first/last, `Enter`/`→`/`Tab` into the section; `*` unsaved, `!` error) (a **Metrics source**, **Debug**, **Right-sizing** or **Traffic map** field that Helm sets is disabled; see [Set by Helm, set in the console](wiki/Configuration-Sources.md#set-by-helm-set-in-the-console)), and the footer has `<s> Save` (applies every changed tab in a safe order) and `<d> Discard` (`Esc` or clicking outside asks before discarding unsaved edits). Short lines lead with the clusters concerned (`RBAC manifest out of date`, `shared identity`); a click on an id moves the cursor to its row, and `(i) more` opens the glossary (`i`, or the `ⓘ Columns (i)` button). A double click opens the cluster. When the clusters cannot be stored, the page shows why and store-backed edits are read-only.

| Key | Action |
|---|---|
| `a` | **Add**: add a remote cluster using the form below (`k9w:super-admin` only) |
| `e` | **Edit**: open the tabbed **Edit cluster** modal on the **General** tab (name, credentials, and Test connection; on the primary cluster, kubeconfig path and context saved as settings with a 60 s confirm/rollback, or read-only in-cluster info when managed by Helm) |
| `x` | **Access** (shortcut, not in the row menu): open Edit cluster on the **Access** tab — who may use the cluster, with which role and in which namespaces. The primary cluster has one too |
| `m` | **Label & colour** (shortcut, not in the row menu): open Edit cluster on the **General** tab — short label (at most 16 of `A-Z a-z 0-9 . _ -` and space) and colour (red, orange, yellow, lime, green, teal, cyan, blue, indigo, purple, magenta, pink, brown, gray) shown in the header, `:ctx`, `:about`, overview and MARK column. A step-up; audit `cluster_update` |
| `p` | **Metrics source** (shortcut, not in the row menu): open Edit cluster on the **Metrics source** tab — Prometheus or VictoriaMetrics URL used for right-sizing and AI metrics (`k9w:super-admin` edits, tests or removes it; a cluster admin sees only its kind) |
| `n` | **Alerts** (shortcut, not in the row menu): open Edit cluster on the **Alerts** tab — per-cluster Telegram and Mattermost-compatible alerts, rules, limits, delivery target, bot tokens and linked channels (`k9w:super-admin` configures all fields; a cluster admin edits switch, rules, limits and sends test messages) |
| `Shift-r` | **Right-sizing** (shortcut, not in the row menu): open Edit cluster on the **General** tab — the switch that turns right-sizing on or off for this cluster without a restart (`k9w:super-admin` only) |
| `t` | **Test connection**: probe the cluster (the primary included) for version, whether the credentials can impersonate, and warnings (also available on the General tab). A cluster whose credentials cannot impersonate shows `shared identity` and what the kubeconfig can back (its ceiling) |
| `y` | **RBAC YAML** (shortcut, not in the row menu): open Edit cluster on the **Access** tab, at the read-only RBAC YAML — highlighted, wrapping manifest built from the cluster's access table, with `Copy`, `Download`, and `Applied` when out of date (`k9w:super-admin` only; `Add` also has an `RBAC YAML` button for the generic manifest) |
| `Ctrl-d` | **Delete**: remove a remote cluster (type the id to confirm); users with the cluster open get `Unknown cluster` (`k9w:super-admin` only; the primary cluster cannot be deleted) |
| `r` | Read the clusters and their status again |
| `i` | **Legend**: what the columns and terms mean — a glossary of every column and its values (also the `ⓘ Columns (i)` button): number keys turn the pages, `/` filters across them, and `i` with the mouse over a column opens its page |
| `/` | Filter the table |
| `Enter` | **Open**: switch to the cluster (pods of `default`) |

The Add form (`a`) and the **General** tab of Edit cluster (`e`) hold the id (add only), the display name, the credentials as `kubeconfig` (a paste; its context is chosen from a list read out of it, or typed when the paste cannot be read), `token` (server, CA, token) or `client certificate` (server, CA, certificate, key), and an `insecure` box with a warning. `<Test connection>` (or `<Test>` in Add) probes without saving and shows ok, version, canImpersonate and any warnings. Saving tests first: errors name the field; a cluster that does not answer shows the test and offers `<Save anyway>`. A change needs a two-factor verification from the last 5 minutes. Credentials are never shown again; on an edit the fields are empty and empty means keep.

The **Access** tab (`x`) is a table of entries: a subject (user or group), its name (completed from the known users and groups, other names can be typed), a role (`viewer`, `editor`, `admin`, or `cluster-admin`, shown as k9w cluster admin: super-admins only, on all namespaces) and the namespaces (`all`, or chips: type a namespace, `Enter` or a comma adds it, `Backspace` on an empty box removes the last one; names are completed from the namespaces you can list). The first row is `k9w:super-admin`: it cannot be removed, but its role and namespaces can be changed. On a shared-identity cluster, roles above what the kubeconfig can back are greyed out with the reason. `<Add entry>` adds a row, `<x>` removes one, and `<s> Save` stores the table (a step-up; audit `cluster_access_update`). A saved change that makes the RBAC manifest differ switches straight to the **RBAC YAML** tab (after any new enrollment link dialogs). In Users, the line under the table says which clusters the selected user or group reaches, with the role and the namespaces.


### Alerts (`n` in Admin › Clusters)

Per-cluster Telegram and Mattermost-compatible alerts live on the **Alerts** tab of the Edit cluster modal (`n` in Admin › Clusters). Inside the **Alerts** tab (`SWITCH & BOT`, `TELEGRAM GROUP`, `MATTERMOST-COMPATIBLE`, `DELIVERY`, `RULES`, `LIMITS`, `ASSISTANT IN THE GROUP`, `DELIVERY LOG`): `j`/`k`/`g`/`G` move between rows, `Enter`/`Space` edits or toggles the selected row, `U` undoes the row, `R` resets the row to default, `s` saves (with step-up; write-only bot token changes are applied on Save), `d` discards all edits, `l` makes a Telegram group link code (`k9w:super-admin`), `u` unlinks the Telegram group (`k9w:super-admin`) — Mattermost-compatible channel link (`#`) and unlink (`×`) use the row buttons on the **Alert channel** row — `x` clears the Telegram bot token (`k9w:super-admin`), `t` sends a test message, `r` refreshes, `?` toggles the shortcuts panel, and `Esc` closes (asking first with unsaved changes).

### AI admin section (`:aiadmin`, section 5)

There is no toolbar: press `?` to see the keys. The rows have their own add, check and remove buttons.

The assistant's providers, models, shared API keys, allowed groups, limits and usage. The first line says whether the assistant is on (when it is off, the page is read-only and says how to turn it on), where the configuration comes from (`web`, `file` or `none`) and whether it can be saved. Edits are local until saved; one save sends the whole configuration. Keys are sent at once and never shown again. `j` `k` move over the rows (providers, models, groups, limits); the keys below act on the row under the cursor.

| Key | Action |
|---|---|
| `Enter` | Edit the row |
| `a` | Add a provider |
| `m` | Go to the add row: a model is checked, then added |
| `Ctrl-d` | Delete the provider, model or limit row |
| `w` `W` | Set or replace the shared key of the provider; delete it (`W`). Typed in a password field |
| `L` | Ask the provider for its model list |
| `A` | Add every listed model that is not configured yet |
| `c` | Check the model: one small request, shows ok and the time, or the error |
| `l` `u` | Add a limit row for a group (`l`) or for a user (`u`) |
| `s` `d` | Save (a two-factor verification from the last 5 minutes); discard the edits |
| `r` | Reset to the file: drops the web configuration |
| `Esc` | Back to the list (in a field: back to the rows); again, leave the section (asks first with [unsaved changes](#unsaved-changes)) |

Limits: `0` is unlimited. A turn on a shared key uses the user's row, else the most permissive of the user's group rows, else the global limits; a turn on a personal key uses the own-key limits. The usage table shows today's tokens and the requests of the last minute, one count for all replicas; in a cluster and in local mode it survives a restart.

### Statistics (`:admin stats`, `:stats`, section 7)

Charts of what the assistant, the logins and the audited actions did, for the last 24 hours, 7 or 30 days (UTC; use the `24h (d)`, `7d (w)`, `30d (m)` and `refresh (r)` buttons or keys). KPI tiles: questions, tokens in and out, estimated cost, turn time p95, error rate (failed turns), logins, active sessions now. Panels: tokens and questions over time, top users and models, estimated cost (set a USD price per 1M input and output tokens on each model in the AI section; it is an estimate), turn time p50 and p95, the outcomes of the turns, tool calls, proposals (confirmed, rejected, expired, failed), logins, active sessions, audited actions and refused requests. Hover a bar (or focus a chart and use Left and Right) for the exact numbers. Only counts and durations are kept, never text. The numbers are one set of totals, kept in the Secret `k9w-stats` in a cluster and in `stats.json` in local mode, so they survive restarts; in dev mode without a data directory they are in memory and the page says they are lost at a restart. Details: [api.md](api.md#b8a-statistics).

| Key | Action |
|---|---|
| `d` `w` `m` | Last 24 hours, 7 days, 30 days |
| `r` | Read the numbers again (they also refresh every 30 s) |
| `j` `k` `Ctrl-f` `Ctrl-b` `g` `G` | Scroll |
| `Esc` | Back |

### Backup (`:backup`, section 6)

Export the whole state of k9w into one encrypted file, and import such a file to restore it; the same as `k9w backup` and `k9w restore` ([deploy.md](deploy.md#backup-and-restore), [api.md](api.md#b8b-backup)). Both need a two-factor verification.

- **Export** (`e`): type a passphrase of at least 16 characters twice (a hint rates it; it is never stored), keep or untick the assistant conversations, `Enter`. The browser downloads `k9w-backup-<YYYYMMDD-HHMMSS>.k9wb`; the dialog shows its SHA-256.
- **Import** (`i`): pick the file (at most 64 MiB; larger: the CLI) and type its passphrase. The server checks it and shows a **preview**; nothing is written yet. The preview says first whether the backup was made **by this installation**; for another installation, a backup that names this one but does not prove it (an older k9w did not sign its backups; the installation ID alone is public), or one that does not say (an older k9w), a red warning: a restore installs every key in the file. Then backup and installation side by side, what each part does, warnings (a different external URL makes passkeys useless), the reference values that differ and whether the backup's remote clusters answer. The check waits 10 minutes, for you only.
- **Restore** (`<Restore…>` in the preview): type the namespace (`restore` in local mode) and verify again. Before anything is written the current state downloads as a **safety backup** (same passphrase; in local mode also kept in the data directory). Then everyone is signed out: the dialog shows what was written and `<Sign in>`. If it fails part way, it names the parts written and the way back (`k9w restore --in <safety backup>`). A damaged safety backup is restored only with the CLI (`k9w restore --force`).

**Object storage.** Built on the same `SettingsView` layout as Security and Server: uppercase section headings (`BACKUP`, `RESTORE`, `SCHEDULED BACKUPS`, `BUCKET BACKUPS`, `OBJECT STORAGE`), one `j`/`k` cursor across every row, small row-level action icons (`↓` export, `↑` import/restore, `▶` run now, `↻` refresh, `✓` test, `⧉` copy Helm values), and a single footer (`<s> Save`, `<d> Discard`) with no top button bar ([deploy.md](deploy.md#scheduled-backups-to-object-storage), [api.md](api.md#appendix-j-backups-to-object-storage)). When scheduled backups are not configured it says how to turn them on: in local mode with the inline `OBJECT STORAGE` rows below (or `--backup-s3-bucket`), in a cluster with `backup.objectStorage` in the Helm values.

- **Object storage settings** (inline `OBJECT STORAGE` section; `c` jumps the cursor to its first row; members of `k9w:super-admin` only): in local mode the same rows as Security and Server — on/off (`backup-enabled`), endpoint, bucket, region, prefix, path style, http, schedule, keep, catch-up, the age public keys, the conversations, and the access key (`backup-s3-access-key-id` and the write-only `backup-s3-secret-access-key`, which shows only `set` or `not set`). `Enter` edits, `x` removes the web value (the flag, environment or default applies again; the key id and its secret go together), `u` undoes the row, `d` discards, `s` saves after a summary and a two-factor verification, and k9w restarts in-process for a moment. `t` (or the `✓` icon on the `Test object storage` row) tests the values on screen, nothing saved, after a two-factor verification: the server checks the schedule and keys, then writes a small object under the prefix, lists it and deletes it, and shows each step (five tests a minute). Leaving with unsaved edits asks first. In a cluster the rows are read-only: every value has the source `helm`, no secret, and the `Helm values` row has a `⧉` copy icon.

- **Status** (`SCHEDULED BACKUPS`): the endpoint, bucket and prefix (never a credential), where the credentials come from, the schedule (UTC) with the next run, how many backups are kept, the age public keys the backups are encrypted to, the last run and the last success, and a warning when the last upload failed (the same one the header's diagnostic shows to admins).
- **Run now** (`n`, or the `▶` row icon): makes a backup and uploads it. A two-factor verification may be asked. A banner shows it queued, running and then done, or the storage's error, and reads the status every 2 seconds meanwhile. While a run (on any replica) or a restore is going on it is refused with the server's message.
- **Bucket backups** (`BUCKET BACKUPS`; `j` `k` `g` `G` move the cursor across rows, `r` or `↻` reads the status and the list again, a click picks a row): the bucket's backups, newest first, with the name, kind badge, k9w version, time, age, size, and an `↑` restore row icon. The kind is `scheduled`, `safety` (the safety backups of restores from the bucket, never deleted) or `other`.
- **Restore from a backup** (`Enter` or double click on a bucket backup row, or its `↑` icon): paste the **age secret key** of the backup (the `AGE-SECRET-KEY-1…` line, or the whole identity file; the field hides it). The server downloads the object (at most 64 MiB; larger: `k9w restore --from s3://…`), decrypts it with the key and shows the same **preview** as an import, with the bucket it came from and its hash; nothing is written yet. Then `<Restore…>`, the typed namespace (`restore` in local mode), a new two-factor verification (the restore is bound to its preview for 10 minutes), and the restore: the server downloads the object again and refuses it if it is not the file you saw (`backup_changed`). The **safety backup** of the current state goes to the bucket under `<prefix>safety/`, encrypted to the key that opened the backup and the configured recipients (the dialog shows a note when a file's limit of 16 keys left some out); nothing comes down to the browser. Then everyone is signed out and the page leads to the sign-in, as after an import. This page keeps the key in memory only until the dialogs close; the server never stores or logs it.
- **Busy and limits**: one backup step runs at a time on a server (an upload, an export, a check or a restore). A check or restore that meets another answers with the server's words and `try again`; a field with the key keeps it for the next try. Five checks and restores a minute per admin.

| Key | Action |
|---|---|
| `e` | Export a backup |
| `i` | Import a backup (preview, then restore) |
| `n` | Run a backup to object storage now |
| `r` | Read the bucket's status and list again |
| `c` | Move the cursor to the first Object storage setting row (`k9w:super-admin`) |
| `t` | Test the object storage values on screen (local mode, nothing saved) |
| `j` `k` `g` `G` | Move the cursor across the rows |
| `Enter` `Space` | Edit the setting or run the row's action (restore on a bucket backup row) |
| `x` | Remove the web value of the selected setting (back to flag, environment or default) |
| `u` | Undo this row's edit |
| `s` | Save object storage changes (summary, step-up, restart) |
| `d` | Discard all edits |
| `Tab` `Shift-Tab` `Enter` | Move between the fields and buttons of a dialog, choose |
| `Esc` | Close the dialog (a click outside too); in the section: back (asks first with unsaved edits) |

### Audit log (`:audit`, section 8)

There is no toolbar: press `?` to see the keys; the pickers in the bar are clickable, and a double click on an event opens its details.

Columns TIME (local), USER, ACTION, RESOURCE, NAMESPACE, NAME, OUTCOME (`w` adds the source IP); success is green, denied and failure red, anything else amber. Newest first, read from the server's `audit.jsonl` (in a cluster from the audit files of a volume, else from the pod's memory; the note above the table says which, see [deploy.md](deploy.md#audit-log)). The first page (200 events) is re-read every 5 seconds while the list is scrolled to the top.

| Key | Action |
|---|---|
| `/` | Search: the server matches user, action, resource, namespace, name or source IP (case-insensitive) |
| `u` `c` `o` | Cycle the user, action and outcome filters through all values; the same pickers sit in the bar above the table |
| `x` | Clear all filters |
| `Enter` | The event in full |
| `m` | Load older events (moving the cursor to the last row does it too) |
| `Esc` | Clear the search, then go back |

### Security and Server (`:settings`, sections 3 and 4)

One row per setting: name, value, source badge (`default`, `env`, `flag`, `web`), a `reset` control when the value comes from the web, and the flag's help text. Security holds the session timeouts and the `groups` allowlist; Server holds the feature switches and the network settings (`listen`, `external-url`, `trusted-proxies`, `log-level`). The `kubeconfig` and `context` settings are the primary cluster's connection and are edited in Admin > Clusters (`e` on the `default` row). A setting with a fixed set of values (`log-level`: debug, info, warn, error) is a dropdown: `Enter` or `Space` opens a pop-up menu (the same look as the other menus), `j`/`k` or the arrows move, `Enter` or `Space` picks, `Esc` or a click outside closes. Edited rows are highlighted. The bar at the bottom shows the settings file and the number of edits, with `<s> Save` and `<d> Discard` buttons on the right (the same bar as on the AI page); a dim `? keys` at the top right lists the other keys (Edit, Undo, Remove web value), which have no buttons.

| Key | Action |
|---|---|
| `j` `k` `↓` `↑` `g` `G` | Pick a row |
| `Enter` `Space` | Edit the value (a switch toggles); `Enter` or `Esc` in the field returns to the list |
| `r` | Remove the web value (back to flag, environment or default); again undoes |
| `u` | Undo this row's edit |
| `s` | Save: a summary of old and new values, a two-factor verification if needed, then k9w restarts |
| `d` | Discard all edits |
| `Esc` | Back (asks first with [unsaved changes](#unsaved-changes)) |

**Record Secret history** (Security, under the settings; off by default) decides whether the [object change history](security.md#object-change-history) includes Secrets. It is not one of the settings above: `h` or a click on its switch changes it at once, without `<Save>` or a restart, after a two-factor verification (turning it on asks first). It works in a cluster too, and warns when k9w may not watch Secrets.

| Key | Action |
|---|---|
| `h` | Security: record Secret history on/off |

Network settings (`listen`, `external-url`, `trusted-proxies`, and the primary cluster's `kubeconfig` and `context`) need a confirmation: after the restart a banner counts down 60 seconds with `<Confirm>` (or `Shift-c`); without it k9w rolls back to the previous values and restarts again. Changing `external-url` means signing in again at the new address, and confirming there.

### Cluster picker (`:ctx`)

`:ctx` lists the clusters you may use, like the contexts view of k9s: `*` marks the one you are on, then ID, NAME, STATUS (`ok` green, `unreachable` red, `unknown` dim: the server's cached health check, at most 30 seconds old), VERSION and SERVER. The header's Context and Cluster lines show the name and status of the current cluster; a click on the name opens the [overview](#cluster-overview-overview), the `⇄` button next to it opens the picker.

| Key | Action |
|---|---|
| `j` `k` `↓` `↑` `g` `G` | Move the cursor |
| `/` | Filter by id, name or server (`Enter` returns to the list, `Esc` clears it) |
| `Enter` or a click on a row | Switch to the cluster: its overview opens, at `/c/<id>/ns/_/overview` (`/ns/_/overview` for `default`) |
| `Esc` `q` | Close |

The cluster is part of the address, so a tab keeps its cluster across reloads and several tabs may show different clusters. Switching rebuilds the page for the new cluster: the live connection is closed and opened again for it (a connection belongs to one cluster), and the namespaces, resource list, header information and lists are read again. A cluster that is gone, or that your groups may not use, shows `Unknown cluster` with a button back to the default cluster. The admin console and its address keep the prefix of the cluster you came from, but manage the clusters of the whole k9w.

### Themes

Dark: `k9s` (the k9s default skin), `dracula`, `nord`, `gruvbox-dark`, `solarized-dark`, `catppuccin-mocha`, `catppuccin-macchiato`, `catppuccin-frappe`, `one-dark`, `tokyo-night`, `tokyo-night-storm`, `monokai-pro`, `monokai-pro-octagon`, `monokai-pro-machine`, `monokai-pro-ristretto`, `monokai-pro-spectrum`, `rose-pine`, `rose-pine-moon`, `everforest-dark`, `kanagawa`, `ayu-dark`, `ayu-mirage`, `night-owl`, `material-palenight`, `github-dark`, `horizon`, `oxocarbon`, `iceberg`, `cobalt2`, `teleport`. Light: `k9w-light`, `solarized-light`, `gruvbox-light`, `catppuccin-latte`, `github-light`, `rose-pine-dawn`, `everforest-light`, `ayu-light`, `one-light`, `tokyo-night-day`, `monokai-pro-light`, `papercolor-light`, `alabaster`, `kanagawa-lotus`, `teleport-light`. `k9s` is the default. `auto` follows the operating system: unless you choose otherwise, k9s on a dark one and k9w Light on a light one.

The picker (`:theme`) lists them grouped Dark, Light, Auto, each with a strip of its colours. `j` `k` `↓` `↑` `g` `G` move and preview the theme on the whole page at once, an open shell included (the list scrolls); `/` filters the list by name (`Enter` returns to the list, `Esc` clears the filter, then closes); `Enter` keeps it; `a` makes the theme under the cursor the one Auto uses for its scheme (kept with `Enter`); `Esc` or `q` goes back to the previous theme.

### Resource names

The list of resources comes from the cluster's API discovery, so custom resources work. A name resolves, in this order, by:

1. Plural (`pods`, `deployments`)
2. Singular kind, lower case (`pod`, `deployment`)
3. Short name advertised by the cluster (`po`, `svc`, `no`, `deploy`, `cm`, `ing`)
4. `resource.group`, `kind.group` or `short.group` (`deployments.apps`, `events.events.k8s.io`)
5. `group/version/resource`, or `v1/pods` for the core group

When several groups define the same name, the core group wins. If none is core, k9w refuses and lists the `resource.group` forms to use.

A few k9s aliases that Kubernetes does not advertise are built in:

| Alias | Resource |
|---|---|
| `dp` | `deployments.apps` |
| `sec` | `secrets` |
| `jo` | `jobs.batch` |
| `cr` | `clusterroles.rbac.authorization.k8s.io` |
| `crb` | `clusterrolebindings.rbac.authorization.k8s.io` |
| `ro` | `roles.rbac.authorization.k8s.io` |
| `rb` | `rolebindings.rbac.authorization.k8s.io` |
| `np` | `networkpolicies.networking.k8s.io` |

Examples: `:svc`, `:no`, `:deploy kube-system`, `:dp all`, `:events.events.k8s.io`, `:crontabs.stable.example.com`.

The address bar mirrors the view as `[/c/<cluster>]/ns/<namespace>/<resource>[/<name>[/<view>]]` (`/c/<cluster>` only for a cluster other than the default; a list adds `?filter=` and `&sort=`), so views can be bookmarked and the back button works. `_all` stands for all namespaces and `_` for cluster-scoped resources.

## Write actions

These keys work only when the server allows them: `--read-only=false` for edit, delete, kill, scale, restart and the [node, image, CronJob and rollback keys](#nodes-images-cronjobs-and-rollouts); `--feature-secret-reveal` for decode and for editing a Secret. When a feature is off, the key shows a message in the status line and sends nothing, and its hint is not in the header. With login on, each write needs a two-factor verification (a code or a passkey) from the last 15 minutes; if there is none, the step-up dialog opens and the action is retried once after it. Kubernetes RBAC still decides: a refusal is shown with its 403 message.

| Key | Where | Action |
|---|---|---|
| `e` | Any list, describe, YAML | Edit the object's YAML (see [Editor](#editor)) |
| `Ctrl-d` | Any list | Delete. The dialog asks you to type the object name; `<Delete>` stays disabled until it matches. `Propagation` chooses what happens to the objects it owns: Background (default), Foreground or Orphan. With [marked rows](#marking-rows-and-bulk-actions) it deletes them all |
| `Ctrl-k` | Pods | Kill: force delete with grace period 0. Stronger warning, typed name |
| `s` | Lists of resources with a scale subresource (deployments, statefulsets, replicasets, custom resources that declare one) | Scale. The dialog shows the current replica count |
| `r` | Deployments, statefulsets, daemonsets | Rollout restart, after a confirmation |
| `x` | Secrets (list, describe, YAML) | Decode: show the values in clear, as k9s does |

On pods `s` stays the shell, as in k9s. After a write the status line says what was done and the list updates through its watch.

Dialogs take the keyboard while open: `Enter` confirms (when allowed), `Esc` or a click outside cancels. Delete and kill focus the name field; restart focuses `<Cancel>`.

`Ctrl-d` and `Ctrl-k` are browser shortcuts (bookmark, search bar). k9w takes them while a view has focus; this is verified in Chromium by the e2e suite. Other browsers are not tested; one that keeps the shortcut for itself leaves the action without a key.

### Nodes, images, CronJobs and rollouts

The k9s keys, each only in its resource list. All but `h` need `--read-only=false`.

| Key | Where | Action |
|---|---|---|
| `c` | Nodes | Cordon, after a confirmation |
| `u` | Nodes | Uncordon, after a confirmation |
| `Shift-r` | Nodes | Drain (below) |
| `Shift-d` | Nodes | Debug node (admin / cluster-admin only; needs node debug enabled, see [Debug containers](#debug-containers)) |
| `i` | Pods, deployments, statefulsets, daemonsets, replicasets, cronjobs | Set image: one field per container and init container. `<OK>` once an image changed; leaving with changes asks Save, Discard or Cancel |
| `t` | CronJobs | Trigger: create a Job from the job template now, after a confirmation |
| `s` | CronJobs | Suspend, or resume a suspended one, after a confirmation |
| `h` | Deployments, statefulsets, daemonsets | Rollout history (also on a read-only server) |
| `r` | Rollout history | Roll back to the selected revision. The cursor starts on the previous one; the dialog lists the image changes |
| `Enter` | Rollout history | Show the revision's images and change cause in the status line |
| `N` | Rollout history | Sort by revision (the table is newest first) |
| `H` | Workloads, jobs, configmaps, secrets, services, ingresses, HPAs, PVCs, network policies, service accounts, roles and bindings | Change history of the object (`shift-h`): time, author, change, and the diff against the version before |
| `r` | Change history | Restore the version under the cursor, after the diff from the object as it is (not for Secrets) |
| `Enter` | Change history | Move to the diff, to scroll it |

**Drain** opens a dialog: grace period (empty: each pod's own), timeout (120 s, at most 600), ignore DaemonSets (on), delete emptyDir data (off), force pods without a controller (off). `<OK>` shows what will happen and changes nothing: the pods to evict, those left in place and those that stop the drain. `<Drain>` is there only when nothing stops it; the focus is on `<Cancel>`. While it runs each pod shows its state; `<Stop>`, `Esc` or a click outside stops it and leaves the node cordoned.

### Editor

The editor is vim, always on (there is no switch). It opens in **normal mode**: press `i` (or `a`, `o`...) to type, `Esc` to go back to normal mode. The mode shows under the text as `-- NORMAL --`, `-- INSERT --` or `-- VISUAL --`. Long lines wrap; there is no horizontal scrollbar.

| Key | Action |
|---|---|
| `:w` | Apply (replace the object, as `kubectl edit` does) and stay in the editor |
| `:wq`, `:x` | Apply, then go back when it worked |
| `:q` | Back; with changes that were not applied it asks first (see [Unsaved changes](#unsaved-changes)) |
| `Ctrl-s` (`Cmd-s` on macOS) | Apply, then go back (in any mode) |
| `Esc` | Vim's alone: from insert, visual or replace mode back to normal mode, or cancels a half-typed command (`d`, `3`...). In plain normal mode it does nothing, once or twice: only `:q` leaves |
| Everything else | vim's normal, insert and visual keys, `/` search, `u` undo, `Ctrl-r` redo, `.` repeat. `q` records a macro (it does not leave) |

The editor loads on first use. The title reads `Edit(<ns>/<name>)` and adds `[modified]` after a change. Apply replaces the whole object with what you see: a line you remove is removed (`status` and `managedFields` are not sent where the server owns them). If someone else changed the object since you opened it, nothing is written and a dialog offers `<Reload>` (drops your edits), `<Diff>` (the object now against your text) and `<Keep editing>` (also `Esc` or a click outside; saving stays refused until you reload). A change of only `status` or bookkeeping, such as a controller makes all the time, is taken over and your text is saved on top of it. There is no force. When the object is deleted, the editor, describe and YAML views show `[deleted]` and say so. YAML that still holds masked values (`********`) is refused: open a Secret with `e`, which reveals the real values first (and asks for `Enter` when you arrive by a link).

### Decode

`x` on a Secret shows its data decoded, one key per line, in a read-only view with the same scroll and search keys as describe. Binary values show as `<binary, N bytes>`. A link straight to `/decode` asks for `Enter` before it fetches anything; leaving the view drops the values from the page.

## Pulses (`:pulses`)

`:pulses` (also `:pulse` and `:pu`) is a dashboard of the cluster's state, after the k9s view of the same name. The route is `/ns/<namespace>/pulses`; the namespaced kinds are counted in that namespace (or in all of them), and the title reads `Pulses(<scope>)[<range>]`. One tile per kind: Deployments, ReplicaSets, StatefulSets, DaemonSets, Pods, Events, Jobs, PersistentVolumes, CPU and Memory. A tile's title reads `Kind - ok/bad` (the bad count in the error colour when it is above 0) with a range summary on the right (such as `last 20m: peak 2 bad` or `last 20m: low 14%, high 34%`), and its chart shows ok in green with the bad part stacked on top in red.

k9w samples the resource counts and cluster CPU/memory in the background for every cluster (kept in memory for 24 hours, so the charts start full when you open the view and reset on restart). `GET /api/pulses/history` filters the stored series by your own RBAC (`list` per kind and per namespace, excluding protected namespaces and PVs bound to them). Live counts still come from your own live table subscriptions (one per kind, dropped when you leave); any kind without server history falls back to in-browser 15-second samples, and a kind you may not read says `no access`.

| Kind | Bad when |
|---|---|
| Deployments, StatefulSets, DaemonSets, ReplicaSets | fewer ready than wanted (`READY` x/y, or `READY` below `DESIRED`) |
| Pods | the row is coloured red or yellow in the list: an error status, Pending, or not all containers ready |
| Jobs | the job has failed |
| PersistentVolumes | the phase is not `Bound` or `Available` |
| Events | the type is `Warning` (Normal is ok) |
| CPU, Memory | not counted: the tile shows the cluster's CPU and memory usage in percent and its stored history (green under 70 %, yellow under 90 %, red above); `n/a` without metrics-server |

| Key | Action |
|---|---|
| `0`-`9` | Switch namespace favourite (`0` = all namespaces, `1` = `default`, `2`-`9` = recent namespaces), as in every namespaced list |
| `n`, click on the `ns:` chip | Choose the namespace: a picker with `all` first, then the namespaces you may list (or your recent ones and a typed name when listing is forbidden); `/` filters, `j` `k` move, `Enter` picks, `Esc` or a click outside closes. Picking navigates to `/ns/<namespace>/pulses` (Back returns); `:pulses <namespace>` and `:pulses all` do the same |
| `t`, click on `20m` / `1h` / `6h` / `24h` | Cycle or choose the time range shown by the charts and tile summaries (`20m` 30 s/bar, `1h` 1 m/bar, `6h` 10 m/bar, `24h` 30 m/bar) |
| `Tab` `Shift-Tab` | Next / previous tile |
| `h` `j` `k` `l`, arrows | Move between tiles |
| `g` `G` | First / last tile |
| `Enter` | Open the selected tile's list (CPU and Memory open the nodes) |
| click, double click | Select a tile, open it |
| `Esc` | Back (from an opened list, back to the dashboard) |

The grid has 2, 3 or 4 columns by the width of the frame and fills it without scrolling.

## Cluster diagnostic

The header shows a line under the CPU and memory charts: green `● Healthy` (with `checked 12s ago`), or orange / red `▲ 2 nodes NotReady · 5 pods CrashLoop · 12 warnings/15m · API 850ms`. It follows the cluster being viewed and the namespace of the view (all namespaces in an all-namespaces or cluster-wide list), is read as you (a category you may not read says `no access`) and disappears where the charts do (narrow windows). Click it, or press `!` in any view, to open the panel.

| Key | Action |
|---|---|
| `!` | Open the panel (from any view except a running shell) |
| `j` `k` `↓` `↑` | Move the selected row of the table that has the cursor (`g` `G` first / last) |
| `Tab` | Switch the cursor between the summary table and the findings table |
| `Enter` | On a finding, open its object (a pod, a node...); on a summary row, open the list of the check |
| `a` | Ask the assistant: puts a question summarising the findings in its input (only when the assistant is on for you) |
| `r` | Read the diagnostic again |
| `Esc` `q` `!` | Close |
| click, double click | Select a row; a double click (or a click on a name or on `open`) opens it |

The panel is wide and has two tables. The summary has a row per check: STATUS (`●` ok, `▲` warning, `✖` critical, `○` not read), CHECK (Nodes, Pods, Events (15m), Control plane & API), RESULT (`41 read, 2 failing`, `35/35 checks pass`...) and `open`, which goes to the pods, nodes or events list. Under it the findings table lists every finding of every check, worst first: SEV, CHECK, REASON, NAMESPACE, NAME, COUNT (`×2`) and MESSAGE (one line; the full text is in a tooltip and under the table for the selected row). With nothing to report the table gives way to a quiet `nothing to report`. Nodes, pods, warning events of the last 15 minutes, and the API server (latency and errors of k9w's own requests, component health, metrics-server) are covered. See [the API](api.md#appendix-h-cluster-diagnostic) for what counts as a problem.

## Helm releases

`:helm` (also `:chart` and `:charts`) lists the releases of the namespace, latest revision of each, with `NAME`, `REVISION`, `STATUS`, `CHART`, `APP VERSION` and `AGE` (and `NAMESPACE` in all namespaces). The list follows changes made with the helm CLI. Design: [ADR 0007](decisions/0007-helm-releases.md); security: [docs/security.md](security.md#helm-releases).

| Key | Where | Action |
|---|---|---|
| `r` | Release list | History of the release (k9s: the same key) |
| `y` | Release list | Manifest, with Secret objects masked (k9s: the same key) |
| `d` | Release list | Notes (k9s: describe shows the notes) |
| `v` | Release list | Values: shown at once. Needs `--feature-secret-reveal`; this key press is the confirmation |
| `Enter` | Release list | Values, but after a prompt: `Enter` again reveals them, `Esc` goes back |
| `Ctrl-d` | Release list | Uninstall. The dialog asks you to type the release name. Needs `--read-only=false` |
| `Enter` | History | Values of that revision (with the same prompt) |
| `r` | History | Roll back to the selected revision, after a confirmation. Needs `--read-only=false` |
| `N` | History | Sort by revision (the table is newest first) |
| `v` | Values | Toggle between the values you supplied and all values (chart defaults merged with yours) |

The values and rollback rules are those of [Write actions](#write-actions): the feature flag, a two-factor verification within 15 minutes when login is on, and RBAC; a refusal shows its message in the status line. The history is read again every five seconds.

Deviations from k9s, besides the general ones below:

| Difference | Reason |
|---|---|
| `Enter` on a release shows the values only after a second `Enter`; `v` does not ask | Values are treated like Secrets, and `Enter` is the key people press without thinking. The deliberate `v` is the confirmation |
| `r` on the list is History, not Rollback | As in k9s, a rollback is chosen from the history, on a revision; `r` there rolls back |
| No `VALID` column | k9w does not run the chart linter |
| Uninstall is `Ctrl-d` with a typed name | The same as every delete in k9w; k9s asks for a plain confirmation |
| The manifest and notes are plain text views | They use the describe and YAML views of k9w |

## Assistant (`a`, `:ai`)

Exists only when the server reports `features.ai` for your account (`--feature-ai`, and your group allowed). Otherwise there is no key, no command and no hint. The code is a separate chunk, fetched the first time the assistant opens.

`a` in a list, a describe or YAML view, or a log view opens the panel: docked to the right of the view (about 40% of the width, at least 44 columns; under 900 px wide it takes the whole page). With the panel already open and the keyboard in the view, `a` moves the keyboard into the panel; inside the panel (input not focused) `a` closes it. `:ai` does the same as `a` from anywhere. `z` switches between the panel and full screen. The conversation lives outside both, so switching or closing loses nothing; it is gone with the session (and a reload takes it back from the server while the session lasts). `a` is not bound in the Users view, where it adds a user.

The assistant reads its keys itself, because most of them mean something else while the input has focus. Letters work only when the input is not focused (`Esc` leaves it); the chords work everywhere.

| Key | Action |
|---|---|
| `Enter` | Send. `Shift-Enter` inserts a new line. While an answer is coming, `Enter` does nothing |
| `Esc` | Leave the input. It never closes the assistant |
| `Ctrl-c` | Stop the running answer; with nothing running, empty the input, then close the assistant (with text selected in the input it copies instead) |
| `1`-`4` | Answer a question with that option, when the input is empty. Typing and `Enter` gives a free answer |
| `y` `n` | Confirm or reject the pending proposal (input not focused). Text typed in the input and sent with `Enter` rejects with that text as the reason |
| `f` | Force apply, after a proposal hit a field conflict (input not focused) |
| `Ctrl-l` | New conversation (the old one is deleted on the server) |
| `m` `Ctrl-o` | Model list: `j` `k` or `1`-`9`, `Enter` selects, `Esc` closes. The choice is kept in the browser (`k9w.ai.model`) |
| `Shift-Tab` | Next model |
| `z` `Ctrl-e` | Panel / full screen |
| `x` | Drop the context chip (the chip is also a button) |
| `q` | Quote the text selected in the transcript (input not focused); see Citing below |
| `@` (in the input) | Mention a resource: a list of kinds opens, then the objects of the kind (`Up` `Down` or `Ctrl-p` `Ctrl-n` move, `Tab` or `Enter` accept, `Esc` closes); see Mentions below |
| `Tab` (full screen) | Input, then the history on the left, then the input again; in the history `j` `k` or the arrows move, `Enter` opens, `/` filters, `Esc` or `Tab` goes back to the input |
| `i` `Enter` | Focus the input |
| `Tab` | Give the keyboard back to the view; the panel stays open |
| `j` `k` `g` `G` `Ctrl-f` `Ctrl-b` | Scroll the transcript (input not focused) |
| `:` `?` | Command bar and help, as everywhere |

- Model list: each model shows which key it will use (`own key` or `shared key`); a model whose provider needs a key and has none is greyed out with the reason. `a` there opens "My API keys" (`:aikeys`) when a provider takes personal keys; Esc closes that dialog.
- The line under the title always says where the data goes: `data goes to: <provider> · secret filter: on|off · <model>`. Hovering `data goes to` explains that cluster data you can read (YAML, events, logs, metrics) is sent to that provider and that the filter is best effort. There is no notice to accept: the input is ready as soon as the panel opens.
- The context chip shows what goes with the next question: namespace, resource, the row under the cursor, and the view. It is sent with questions only, never with answers or decisions.
- Mentions: type `@` in the input and a list of the kinds of the cluster opens (common ones first; `pod`, `deploy`, `svc`, `cm` and the short names all match, fuzzily). Accepting a kind goes on to its objects in the namespace of the page (or the one set with `/ns`); type `@pod/` or `@deploy/other-ns/` to look elsewhere, and `@deploy/ns/na` to filter by name. Accepting an object leaves a token like `@deployment/w9s-test/web`, drawn as a chip in the input and in your message in the transcript. The mentioned resources (at most 5) go with the question as `mentions`: the server tells the model which they are and the model reads them with its tools, with your own permissions; nothing is fetched on the server's own authority and Secret values stay masked. The objects come from the same list your views use, so you only see what you may list.
- Files: drop text files (a log, a configuration, a manifest) anywhere on the assistant, paste them in the input, or type `/file` to pick them. Each becomes a chip above the input (a click drops it) and goes with the next question. At most 3 files and 32 KiB together; of a longer file the start and the end are sent, with a line that says how much is left out. Private keys, kubeconfigs, key stores and Kubernetes Secrets are refused in the browser, before anything is sent. In the others the server hides what looks secret, whatever the provider's filter setting is, and a line in the transcript says how many values that were. The content is not kept as a file and cannot be opened again from the transcript.
- History (full screen): the conversations of the cluster on the left, newest first, the current one marked, with a `+ New conversation` entry at the top. `Tab` moves between the input and the list; `j` `k` or the arrows move, `Enter` or a click opens, `/` filters by title. The panel has no sidebar: use `/history` or the welcome screen.
- Layout: in full screen the conversation is a centred column of about three quarters of the width left by the history; the panel keeps a small padding.
- Citing: select text with the mouse in an answer, in one of your messages or in the details of a read, and a button `Ask about this` appears next to the selection (`q` does the same from the keyboard). The quote becomes a chip above the input (its first 60 characters; a click drops it) and the input gets the focus. At most 3 quotes are held, 2000 characters together. On send, each quote goes at the top of the message as a Markdown blockquote (`> quoted line`), then a blank line and the question, and the transcript shows the quote dimmed above the question.
- Memory: the assistant sees the whole conversation on every question, so a follow-up can say "and the other pod?". To keep it within the model's context window, old tool results are left out of the requests (the latest 6 stay) and, when the window is about 75% full, the older turns are summarised by the model. `context 9% · 11.7k / 128k` in the line under the transcript is how full the window is: the size of the next request (instructions, history, tool results) against the model's window, and the percent of it (yellow above 75%; hover for the exact numbers). Next to it, `used 86.9k in / 13k out` is a different number: the tokens billed over the whole session, added up over every model call (each call resends the history), so it grows past the window; it is what limits and costs count. `/compact` summarises now and leaves a dim line `context compacted: ~X to ~Y tokens`. The transcript always shows everything; only what the model carries changes. The window, the percent and the number of results kept are set in the admin console (AI).
- Answers are drawn as paragraphs, `-` and `1.` lists, fenced code and `inline code`. Nothing else is interpreted: no HTML, no images, no links (a URL stays text).
- Width: drag the thin divider between the view and the panel with the mouse or a finger (there are no keys for it, and it never takes the keyboard focus); a double click restores the default (40%). Both sides keep at least 30 columns. The width is kept per browser (`k9w.aiDockWidth`). The admin console's sidebar has the same divider (`k9w.adminSideWidth`). `Tab` does not stop on it.
- Tool lines (`● read logs api-7d9/app  200 lines`) show what the assistant read, never the data. A pod, object or release name on them, and the title of a proposal card, is a button that opens that object.
- A proposal card shows the facts the server read from the cluster (replicas, a diff of the YAML, revisions, impact) apart from the assistant's own words (reason, risk, undo). Confirming calls the normal write endpoint with the header `X-K9w-AI-Proposal`; a step-up code is asked for as for any write. Delete and Helm rollback need the name typed. A card the server cannot carry out (read-only server, Secret...) says `blocked` and has no confirm. A card expires after the countdown shown on it.

## Deliberate differences from k9s

| Difference | Reason |
|---|---|
| `w` toggles wide columns | k9s uses `Ctrl-w`, which browsers reserve for closing the tab |
| `:q` does not quit | A web page cannot close its own tab; k9w says so and points at `:logout` |
| `Ctrl-a` marks every row shown | k9s opens the aliases view; k9w has no aliases view, and `:` suggests resource names |
| `:ctx` switches among the clusters an admin added in the console | k9s switches among the contexts of a kubeconfig on your machine; k9w serves the clusters its admins configured, and each browser tab can show another (`/c/<id>/...`) |
| Keys `2`-`9` are your recently visited namespaces | There is no configuration file for favourites; the list is kept in the browser |
| Logs and describe are plain scrolling views, not a pager or terminal | They are virtualized lists, which keeps the page light. xterm.js is loaded only for the shell |
| Describe is generic | k9w does not depend on `kubectl` code; see [ADR 0002](decisions/0002-m1-m3-contract.md) |
| `Ctrl-f` and `Ctrl-b` page, and replace the browser's find shortcut while a view has focus | They are the k9s paging keys; `PageDown` and `PageUp` also work |
| `Ctrl-Shift-X` closes a running shell | k9s suspends itself for a shell; a browser tab cannot, and `Esc` must reach full-screen programs in the terminal. `exit` and `Ctrl-d` also work |
| `Shift-f` makes a link, not a local port | A browser cannot listen on a port: in the browser only HTTP and WebSocket work, and a TCP forward needs the `k9w port-forward` command, see [Port forwarding](#port-forwarding) |
| `Esc` at the top of the stack says so instead of doing nothing silently | A view opened with `:` starts a new stack in both; k9w explains why it stays |
| Themes are picked in the page (`:theme`) | k9s reads skins from files; k9w ships 45 themes, starts in the k9s skin, follows the OS with `:theme auto`, and previews before you keep one |

## Notes

- The theme choice is kept in the browser's local storage as `k9w.theme` (a theme name or `auto`; absent means `k9s`) and the Auto pair as `k9w.theme.auto`, and with the account on the server (`/api/me/prefs`), so it follows you to another browser. Old values `light` and `dark` are read as `k9w-light` and `k9s`.
- Feature flags decide what the server does, not what the page shows. A disabled feature is refused by the backend.
- Step-up (a TOTP code or a passkey from the last 15 minutes) is required for the shell and every write when login is on. A login with a recovery code does not count. In dev mode there is no login and no step-up.
