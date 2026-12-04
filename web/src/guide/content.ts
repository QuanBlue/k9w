// The in-app user guide (":guide"), in English and Vietnamese. Plain data so that
// tests can check both languages cover the same sections. Text between backticks
// renders as a key or command. Keep it in step with docs/keybindings.md.

export type Lang = "en" | "vi";

export type Block =
  /** A paragraph. */
  | { p: string }
  /** A bullet list. */
  | { list: string[] }
  /** A two-column table: key or command, what it does. */
  | { keys: [string, string][] }
  /** A highlighted tip. */
  | { tip: string };

export interface Section {
  id: string;
  title: string;
  blocks: Block[];
  /** Subsections: shown under the section in the body and indented in the contents. */
  children?: Section[];
}

export const LANGS: { id: Lang; name: string }[] = [
  { id: "en", name: "English" },
  { id: "vi", name: "Tiếng Việt" },
];

const en: Section[] = [
  {
    id: "start",
    title: "Getting started",
    blocks: [
      { p: "k9w is k9s for the web: the k9s keyboard workflow in a browser tab, a keyboard-first view of your Kubernetes clusters. Everything works without a mouse, and the keys are the k9s keys wherever a browser allows it." },
      { p: "The screen, from top to bottom:" },
      {
        list: [
          "Header: cluster, user and version on the left, then the keys of the current view, the cluster CPU and memory charts, and the logo.",
          "Frame: the current view, its title shows the resource, the namespace and the row count, e.g. `Pods(default)[12]`.",
          "Breadcrumbs: where you are, e.g. `<deployments> <pods>`. Click one to jump back.",
          "Status line: messages, errors and the connection state.",
        ],
      },
      { p: "Your first minute:" },
      {
        keys: [
          [":pods", "Open the pod list (type `:` then `pods`, then `Enter`)"],
          ["j k", "Move the cursor down and up"],
          ["Enter", "Open the row under the cursor"],
          ["Esc", "Go back one level"],
          ["?", "The keys of the view you are in"],
          [":guide", "This guide"],
        ],
      },
      { tip: "Lost? Press `?`. The help always matches the view you are in, because it is generated from the same key table the app uses." },
    ],
    children: [
      {
        id: "account",
        title: "Signing in",
        blocks: [
          { p: "When the server has accounts (local mode or in a cluster), you sign in with a user name, a password and a second factor: a six-digit code from an authenticator app, or a passkey (your fingerprint, face, screen lock or a security key). The first sign-in sets up one of them and gives you recovery codes: keep them, each signs you in once if you lose the phone or the key." },
          { p: "k9w acts as you towards Kubernetes, so you see and change only what your RBAC allows. A 403 in the status line means Kubernetes refused." },
          {
            keys: [
              [":logout", "Sign out of this session (also the `logout` button next to your name in the header)"],
              [":logout-all", "Sign out of every session of your account; your stored assistant conversations are deleted too (`:logout` keeps them)"],
              [":passwd", "Change your password; every session ends and you sign in again"],
              [":passkeys", "My passkeys: add, rename, delete (also the `passkeys` button next to your name)"],
              [":sessions", "My sessions: where you are signed in; `d` ends one"],
            ],
          },
          { p: "In `:passkeys`, `a` adds a passkey (name it after the device), `r` renames and `d` or `Ctrl-d` deletes. Each of these needs a two-factor verification from the last 5 minutes. Deleting a passkey signs your other sessions out. An account can have 10, and the server does not let you delete your only second factor." },
          { p: "A passkey must verify you (PIN, fingerprint or face) to be added or to confirm an action. It works only at the host name it was made for. If its use counter ever goes backwards, it may have been copied: it is disabled for good and your sessions end; delete it and add a new one." },
          { p: "A session ends after 30 minutes without activity (your administrator can change this) and after 12 hours at most. `:sessions` shows where you are signed in and ends the other sessions." },
          { p: "Passkeys work when you open k9w over HTTPS at a host name, or at `localhost`. They do not work at an IP address such as `127.0.0.1`: use the authenticator app there. A passkey belongs to the host name it was made for. An account that started with a passkey cannot add an authenticator app later." },
          { tip: "A recovery code signs you in but does not count as a verification for changes. So add a second passkey (or keep the authenticator app) before you lose the first. If you have lost them all, an admin resets your two-factor sign-in and you set it up again." },
          { tip: "Wrong passwords or codes make you wait before the next try: the third failure 1 minute, the fourth 5 minutes, from the fifth 30 minutes (never for good), and a successful sign-in ends the wait. The wait is per account and address, so someone guessing your password from elsewhere does not lock you out. A browser where you signed in with both steps is remembered for 90 days and still signs in while your account is under attack; signing out everywhere, a new password or a 2FA reset makes it sign in again first. After you sign in, k9w tells you how many failed sign-ins there were since the last one. An administrator clears the waits with `u` in the Users section or `k9w user unlock`." },
          { p: "In dev mode there is no login: k9w uses the identity of the server's kubeconfig." },
        ],
      },
    ],
  },
  {
    id: "move",
    title: "Moving around",
    blocks: [
      {
        keys: [
          ["j ↓ / k ↑", "Down / up"],
          ["g Home / G End", "Top / bottom"],
          ["ctrl-f pgdn / ctrl-b pgup", "Page down / up"],
          ["Enter", "Drill down or open"],
          ["Esc", "Close what is on top, else go back one level"],
          [":", "Command bar"],
          ["/", "Filter or search"],
          ["?", "Help for this view"],
        ],
      },
      { p: "`Esc` closes the topmost thing first: the help, a dialog, the command bar or the filter box; then an active filter or search; then one level of the breadcrumbs." },
      { p: "A view opened with a `:` command, a `0`-`9` namespace key or a typed URL starts a new stack, as in k9s, so `Esc` has nothing to go back to there. The browser's Back button still works." },
      { p: "The mouse works too: click a row to select it, double-click to open it, the wheel moves the cursor one row per notch." },
      { tip: "Keys do not fire while you type in a text field, the terminal or the YAML editor. `Esc` leaves the field." },
    ],
    children: [
      {
        id: "commands",
        title: "The command bar",
        blocks: [
          { p: "Press `:`, type, press `Enter`. A grey suggestion appears as you type: `Tab` or `→` accepts it, `↑` `↓` cycle through the others." },
          {
            keys: [
              [":<resource>", "Open a list: `:pods`, `:svc`, `:deploy`, `:no`, `:cm`, any custom resource"],
              [":<resource> <ns>", "In namespace `<ns>`; `all` or `-A` for all namespaces"],
              [":ns", "The namespaces list"],
              [":ns <name>", "Switch namespace, staying on the same resource"],
              [":ctx", "Cluster picker: the clusters with their status and version (also `:context`, `:cluster`)"],
              [":ctx <id>", "Switch to that cluster"],
              [":helm", "Helm releases"],
              [":pf", "Your port forwards (also `:portforwards`; when the server allows them)"],
              [":pulses [ns|all]", "Pulses: a dashboard of the cluster's state, one tile per kind (also `:pulse`, `:pu`)"],
              [":bm", "The bookmarks of this browser (also `:bookmarks`)"],
              [":rbac", "ClusterRoles; `:rbac <clusterrole>` or `:rbac <ns>/<role>` shows the rules of that role"],
              [":xray <res> [ns|all]", "XRay tree of pods, workloads, jobs, cronjobs or services"],
              [":can-i [ns]", "What you may do in a namespace (also `:cani`); `:can-i <verb> <resource>` checks one action. Administrators add `--as <user>` for another account"],
              [":theme", "Theme picker"],
              [":help", "Help overlay"],
              [":guide", "This guide"],
              [":logout", "Sign out (when you signed in)"],
              [":passwd", "Change your password (when you signed in)"],
              [":passkeys", "My passkeys (when you signed in)"],
              [":admin", "Admin console: users, audit log, settings, AI, clusters (members of k9w:admin or k9w:app-admin)"],
              [":users", "Admin console, Users section"],
              [":audit", "Admin console, Audit log section"],
              [":settings", "Admin console, Security section"],
              [":aiadmin", "Admin console, AI section: providers, keys, limits, usage"],
              [":aikeys", "My API keys for the assistant"],
            ],
          },
          { p: "Names come from the cluster, so custom resources work. A name can be the plural (`deployments`), the kind (`deployment`), a short name (`deploy`) or `resource.group` (`events.events.k8s.io`) when two groups use the same name." },
          { p: "`:ctx` is the k9s contexts view for clusters: it lists the clusters you may use (the one k9w runs with, `default`, and the ones an admin added), each with its status (ok, unreachable, unknown) and version. `j` `k` or the arrows move, `/` filters, `Enter` or a click on a row switches, `Esc` closes; `:ctx prod` switches straight away. The cluster is part of the address, `/c/<id>/ns/...` (the default one has no prefix), so every tab can show its own cluster and a bookmark keeps it. The header shows the cluster's name and status; a click on the name opens the picker. Switching closes the live connection and opens another one for the new cluster, and the lists, namespaces and resource names are read again from it." },
          { p: "`:pulses` (or `:pulse`, `:pu`) opens a dashboard of the cluster's state: one tile per kind of object (Deployments, ReplicaSets, StatefulSets, DaemonSets, Pods, Events, Jobs, PersistentVolumes) with its \"healthy/unhealthy\" counts and a bar chart of both, sampled every 15 seconds and kept in memory for the session; the CPU and Memory tiles show the usage of the whole cluster. The counts follow the namespace shown in the title and in the `ns:` chip at the top right; `n` (or a click on the chip) opens a picker with `all` first and then the namespaces you can see (`/` filters, `j`/`k` move, `Enter` picks, `Esc` closes), and `:pulses <namespace>` or `:pulses all` goes straight there. The choice is an ordinary route, so Back returns to the previous one; the cluster-wide tiles (PersistentVolumes, CPU, Memory) do not change. `0`-`9` or `Enter` open the tile's list; `Tab` / `Shift-Tab` or the arrow keys move between tiles; a click selects a tile, a double click opens it; `Esc` goes back. A kind you are not allowed to read says \"no access\"." },
          { p: "The header ends with a one-line **cluster diagnostic** under the CPU and Memory charts: green `● Healthy`, or orange (warning) or red (critical) `▲ 2 nodes NotReady · 5 pods CrashLoop · 12 warnings/15m · API 850ms`. It looks at the nodes (NotReady, disk, memory or PID pressure, cordoned), the failing pods (CrashLoopBackOff, ImagePullBackOff, Pending for more than 5 minutes, recently OOMKilled, Evicted), the API server (its health, and the latency and errors of k9w's own requests) and metrics-server, and the Warning events of the last 15 minutes. Pods and events follow the namespace of the view (all namespaces in a cluster-wide list). It is read with your own permissions: a part you may not read says \"no access\", and protected namespaces stay hidden. Click the line, or press `!`, for the details: a summary table with a row per check (Nodes, Pods, Events, Control plane & API; its `open` goes to the list), and under it a table of all the findings (SEV, CHECK, REASON, NAMESPACE, NAME, COUNT, MESSAGE), worst first. `j`/`k` or the arrows move the selected finding, whose full message shows under the table; `Enter` (or a double click, or a click on the name) opens the object; `Tab` switches between the two tables; `r` reads again, `a` asks the assistant about the findings (when it is on for you), `Esc` closes. The line goes away on narrow windows, where the charts do." },
          { tip: "The address bar follows the view (`[/c/<cluster>]/ns/<namespace>/<resource>/<name>/<view>`): bookmark it or send it to a colleague." },
        ],
      },
    ],
  },
  {
    id: "lists",
    title: "Resource lists",
    blocks: [
      {
        keys: [
          ["/", "Filter rows (substring, case-insensitive; start with `!` to invert)"],
          ["/^(web|db)", "A regular expression: used when the text has `^ $ * + ? | ( ) [ ] { }` or `\\`; `/-r web.1` forces one"],
          ["/-l app=web,tier!=db", "Filter by labels, on the server (also `in (..)`, `notin (..)`, `k`, `!k`)"],
          ["/-f wb7", "Fuzzy match on the name; the matched characters are marked"],
          ["Esc", "Clear the filter"],
          ["shift-b", "Bookmark this list"],
          ["shift-n shift-a shift-s shift-r shift-t", "Sort by Name, Age, Status, Ready, Restarts; again to reverse"],
          ["shift-c shift-m", "Pods and nodes: sort by CPU or memory, biggest first (needs metrics-server)"],
          ["w", "Wide columns"],
          ["d / y", "Describe / YAML"],
          ["shift-j", "Jump to the owner of the row (pod, ReplicaSet, Deployment...)"],
          ["shift-x", "XRay of a pod, workload or service"],
          ["0-9", "Namespace shortcuts"],
        ],
      },
      { p: "A label filter (`/-l`) reads the list again with your Kubernetes label selector; a wrong one says what is wrong and keeps the rows. In the pods of a deployment, a pod must match both. The filter and the sort order are part of the address, so a link, a reload and `Esc` back from an object keep them." },
      { p: "Characters that hide text or change its direction (bidi overrides, zero-width characters) are drawn as a mark such as `‹U+202E›` in tables, describe, YAML and logs; what you copy reads the same, and a log saved with `ctrl-s` keeps the raw lines. Decoded Secrets and Helm values are hidden again after 60 seconds without input, or when you switch to another tab: `Enter` shows them again." },
      { p: "**Bookmarks**: `shift-b` names the list you are on (cluster, resource, namespace, filter, order). `:bm` shows them: `Enter` opens, `r` renames, `ctrl-d` deletes, `/` filters. They stay in this browser, one list per account (at most 100 each), and opening one is checked like any link." },
      { p: "Events are newest first and show COUNT. On a narrow screen a list keeps NAME, STATUS, READY and what else fits; `w` shows every column. A list marked `[stale 12s]` is not being updated because the cluster does not answer: it keeps trying and refreshes by itself. Rows kept while the list cannot be updated are dimmed, and a request that cannot reach the cluster has its status checked at once. With the viewer role the header says `[RO]` and write and shell keys are not hinted." },
      { p: "What `Enter` opens:" },
      {
        keys: [
          ["Pods", "The containers of the pod"],
          ["Containers", "The logs of that container"],
          ["Namespaces", "The pods of that namespace"],
          ["Services", "The pods the service selects"],
          ["Nodes", "The pods scheduled on the node"],
          ["Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs", "Their pods"],
          ["CronJobs", "The Jobs it controls"],
          ["CustomResourceDefinitions", "The objects it defines"],
          ["Roles, ClusterRoles", "Their rules (`d` and `y` still describe and show the YAML)"],
          ["Anything else", "Describe"],
        ],
      },
      { p: "**Related objects**: `shift-j` opens the list of the row's owner with the cursor on it. `shift-x`, or `:xray <resource> [namespace|all]` such as `:xray deploy`, shows the k9s XRay tree: workload, ReplicaSets or Jobs, pods, containers, and under each pod the ServiceAccount, ConfigMaps, Secrets and claims it names. In it `Enter` opens a pod's containers, a container's logs or a describe; `d` `y` `l` `p` `s` work on the line, `/` filters, `Esc` goes back. It is read-only and read with your own permissions: a list you may not read says \"no access\", protected namespaces are left out, and referenced objects are names only." },
      { p: "The rules view (`:rbac`, `Enter` on a role, or `r` on a RoleBinding or ClusterRoleBinding to open the role it points to) is a table of resources and verbs: a green ✓ means the role allows the verb, a red × that it does not. `EXTRAS` lists other verbs (`bind`, `impersonate`, `*`...) and `RESOURCE-NAMES` the names a rule is limited to. `/` filters, `Esc` goes back." },
      { p: "Namespace shortcuts: `0` is all namespaces, `1` is `default`, `2`-`9` are the namespaces you visited most recently in this browser. The header shows the current list." },
      { p: "PersistentVolumeClaims and PersistentVolumes show `USED` (space in use) and `%USED` (turns orange from 75 and red from 90) when your administrator turned on volume statistics (`--volume-stats`, Helm `volumeStats.enabled`). k9w reads them from the kubelets of the nodes with a token that can only read node statistics. `n/a` means the volume is not mounted by a running pod, its storage type reports nothing (for example a hostPath or a local-path volume), the kubelet could not be reached, or the claim is in a namespace you may not see. Volumes of other clusters (`:ctx`) always show `n/a`." },
    ],
  },
  {
    id: "text",
    title: "Describe and YAML",
    blocks: [
      { p: "`d` describes the object with its events; `y` shows its YAML. Secret values show as `********`." },
      {
        keys: [
          ["/", "Search; matches highlight as you type"],
          ["n / shift-n", "Next / previous match"],
          ["w", "Toggle line wrap"],
          ["h ← / l →", "Scroll sideways"],
          ["e", "Edit the object (when writes are on)"],
          ["Esc", "Clear the search, else go back"],
        ],
      },
    ],
  },
  {
    id: "logsshell",
    title: "Logs and shell",
    blocks: [
    ],
    children: [
      {
        id: "logs",
        title: "Logs",
        blocks: [
          { p: "On a pod or a container, `l` follows the logs and `p` shows the previous container instance. A pod with several containers asks which one first; the last choice is all of them." },
          { p: "`shift-l` on a pod (or in its container list) follows **all its containers** at once, init containers included, each line behind a coloured container prefix. The keys and the 20-stream limit are those of the logs of all pods." },
          { p: "On a Deployment, StatefulSet, DaemonSet, ReplicaSet, Job or Service, `l` shows the logs of **all its pods** in one view, each line behind a coloured `pod/container` prefix (`p` hides it; with it shown, `/` can pick or hide a pod). New pods are picked up and removed ones end with a marker. At most 20 containers are followed; a notice says when there are more." },
          {
            keys: [
              ["0", "Last 200 lines, then follow (the default)"],
              ["1", "From the start of the log"],
              ["2 3 4 5 6", "The last 1m, 5m, 15m, 30m, 1h"],
              ["s", "Autoscroll on / off"],
              ["t", "Timestamps"],
              ["w", "Line wrap"],
              ["f", "Full screen"],
              ["shift-l", "Column lock (keep the sideways position)"],
              ["p", "Logs of all pods: show or hide the `pod/container` prefix"],
              ["/", "Filter lines: text or a regular expression, as in lists (`!` inverts)"],
              ["m", "Insert a mark line with the time"],
              ["c", "Copy the lines in view"],
              ["ctrl-s", "Save the lines in view as a .log file"],
              ["shift-c", "Clear the view"],
            ],
          },
          { tip: "Scroll up to read: autoscroll stops. Press `G` to jump to the end and follow again." },
        ],
      },
      {
        id: "shell",
        title: "Shell",
        blocks: [
          { p: "`s` on a pod or a container opens a terminal in it (bash if the image has it, else sh). The server must be started with `--feature-exec`; otherwise `s` only says so." },
          { p: "While the terminal runs, every key goes to the container, `Esc` and `:` included, so vim and less work." },
          {
            keys: [
              ["ctrl-shift-x", "Close the shell and go back"],
              ["exit / ctrl-d", "End the shell from inside; the view closes"],
            ],
          },
          { p: "A shell opened from a link or a reload asks first. The server closes a shell with no input for 15 minutes (the default, `--exec-idle-timeout`) and any shell after 4 hours (`--exec-max-lifetime`); when your access in the cluster is removed, open shells and log views close within about a minute." },
        ],
      },
      {
        id: "portforward",
        title: "Port forwarding",
        blocks: [
          { p: "`shift-f` on a pod, a container or a Service makes a link to one of its ports. A browser cannot listen on a port of your computer, so k9w serves the pod's pages itself, under a long random address. The server must be started with `--feature-port-forward`, you need `create` on `pods/portforward` in the namespace, and when you signed in it asks for a two-factor code, as a change does." },
          { p: "The dialog lists the declared ports (or the Service's), and you can type another. For a Service, k9w picks a ready pod behind it. `<Open>` opens the link in a new tab and `<Copy>` copies it. The server shows the link only this once." },
          {
            keys: [
              ["shift-f", "Port forward a pod, a container or a Service"],
              [":pf", "Your active forwards: pod, port, idle time, bytes and age"],
              ["enter", "In `:pf`: show the link again (only in the tab that made it)"],
              ["ctrl-d / Delete", "In `:pf`: stop the forward"],
            ],
          },
          { p: "Databases and other TCP protocols: choose `Type: TCP` in the dialog. Run the command it shows (`k9w port-forward --local-port 5432`) on your computer, paste the link when asked, and point your client at `127.0.0.1`. Every program on that computer can use the port." },
          { p: "A forward ends when you stop it, after 15 minutes without traffic, after 12 hours at most, when you sign out or your session ends, when you verify a new two-factor code, and when the pod or your access to it is gone. In a cluster, restarting or upgrading k9w does not end it; in local and dev mode it does. You can have 5 at a time." },
          { tip: "Anyone who has the link can use the forward while it lasts: treat it like a password. The page runs in a sandbox without cookies or local storage, so an application with its own login usually does not work. In the browser only HTTP and WebSocket are forwarded; use `Type: TCP` for the rest. A page that loads files from absolute paths such as `/static/app.js` does not load them." },
        ],
      },
    ],
  },
  {
    id: "writes",
    title: "Changing things",
    blocks: [
      { p: "k9w is read-only by default. These keys work when the server allows writes (`--read-only=false`); otherwise they explain why they are off. Kubernetes RBAC still decides what you may do." },
      {
        keys: [
          ["e", "Edit the YAML in a vim editor (starts in normal mode, `i` to type); `:w` or `ctrl-s` applies, `:wq` applies and leaves, only `:q` leaves (asks when changed); `Esc` is vim's and never leaves. Applying replaces the object (a removed line is removed); if it changed meanwhile, nothing is written and you choose to reload or compare"],
          ["ctrl-d", "Delete; type the object name to confirm. `Propagation` picks what happens to the objects it owns: Background, Foreground or Orphan"],
          ["space", "Mark rows (`ctrl-space` a range, `ctrl-a` all shown, `ctrl-\\` clear); then `ctrl-d`, `ctrl-k`, `s`, `r` (nodes: `c` `u`) act on every marked row"],
          ["ctrl-k", "Kill a pod (force delete)"],
          ["s", "Scale (deployments, statefulsets, replicasets); on pods `s` stays the shell"],
          ["r", "Rollout restart (deployments, statefulsets, daemonsets)"],
          ["x", "Decode a Secret (needs `--feature-secret-reveal`)"],
        ],
      },
      { p: "When you signed in, each change needs a two-factor verification (a code or a passkey) from the last 15 minutes. If there is none, a \"Verify it's you\" dialog asks for it, then the action runs." },
      { p: "Unsaved changes are not lost by accident. Leaving the editor, or the admin console's Security, Server or AI section, with edits you have not saved asks first, whichever way you leave (`Esc`, a command, a breadcrumb, the browser's Back button, switching cluster, signing out). `<Save>` (`<Apply>` in the editor) saves and goes on, `<Discard>` drops the edits and goes, `<Cancel>` or `Esc` stays. If saving fails you stay. Closing or reloading the tab shows the browser's own prompt." },
      { p: "**Several objects at once**: mark rows with `space`, as in k9s; the title counts them. With marks on, the write keys act on all of them. The dialog gives the count and the namespaces; delete and kill ask you to type the number, the others do for more than 5 objects or for a system or protected namespace. Each object is written and audited by itself, and the dialog shows how each went; `<Stop>` or `Esc` stops before the next one. Drain, set image, trigger and suspend act on one object only." },
      { tip: "In a dialog `Enter` confirms and `Esc` cancels. Delete and kill stay disabled until the typed name matches." },
    ],
    children: [
      {
        id: "operate",
        title: "Nodes, rollouts and CronJobs",
        blocks: [
          { p: "These keys appear only in the list they act on." },
          {
            keys: [
              ["c", "Cordon a node: no new pods are scheduled on it"],
              ["u", "Uncordon a node"],
              ["r", "Drain a node (on the node list)"],
              ["i", "Set the images of a pod, workload or CronJob"],
              ["h", "Rollout history of a deployment, statefulset or daemonset (a read)"],
              ["r", "Roll back to the selected revision (in the rollout history)"],
              ["t", "Trigger a CronJob: run a Job from it now"],
              ["s", "Suspend or resume a CronJob"],
            ],
          },
          { p: "Drain asks for its options (grace period, timeout, DaemonSets, emptyDir data, pods without a controller), then shows what will happen before anything changes: the pods to evict, those left in place and those that stop it. `<Drain>` cordons the node and evicts the pods one by one; a PodDisruptionBudget can hold a pod back, and k9w tries again until the timeout, and the row shows the attempt number and the reason. `<Stop>` or `Esc` stops it. The node stays cordoned until you uncordon it; uncordoning it during a drain also stops the drain, and a node is drained by one drain at a time. Only `k9w:admin` may drain a node that runs pods of a protected namespace." },
          { p: "The rollout history lists the revisions, newest first, with their images and change cause. The cursor starts on the previous one; `r` shows the image changes and, once confirmed, puts that pod template back, as `kubectl rollout undo` does." },
        ],
      },
      {
        id: "helm",
        title: "Helm releases",
        blocks: [
          { p: "`:helm` lists the releases of the namespace, latest revision of each." },
          {
            keys: [
              ["r", "History of the release"],
              ["d", "Release notes"],
              ["y", "Manifest (Secrets masked)"],
              ["v", "Values (needs `--feature-secret-reveal`)"],
              ["ctrl-d", "Uninstall (type the name)"],
            ],
          },
          { p: "In the history, `Enter` shows the values of a revision and `r` rolls back to it after a confirmation. In the values view `v` toggles between your values and all values." },
        ],
      },
      {
        id: "assistant",
        title: "The AI assistant",
        blocks: [
          { p: "If your administrator turned it on, `a` opens the assistant next to the current view, and `:ai` opens it full screen. Ask what is wrong: it reads the cluster with your own permissions (YAML, events, logs, metrics) and asks you only what the cluster cannot tell. It never changes anything by itself." },
          { p: "The line at the top says which provider receives the data and whether the secret filter is on. The filter is best effort. The context chip above the input says what is sent with your question (namespace, resource, the row under the cursor); `x` or a click drops it." },
          {
            keys: [
              ["enter", "Send (`shift-enter` is a new line)"],
              ["1-4", "Answer a question with an option (input empty)"],
              ["y n", "Confirm or reject a proposal (input not focused)"],
              ["f", "Force apply after a field conflict (input not focused)"],
              ["ctrl-c", "Stop the answer; with nothing running, empty the input, then close the assistant (Esc never closes it)"],
              ["m", "Choose the model"],
              ["z", "Panel or full screen"],
              ["ctrl-l", "New conversation"],
              ["esc", "Leave the input"],
              ["t", "Open or close the details of every read (input not focused)"],
              ["q", "Quote the text you selected in the transcript (input not focused); the button `Ask about this` next to the selection does the same"],
              ["tab", "Next pane: with the assistant beside a view that has its own areas (the admin console), Tab goes sidebar, content, assistant and round again"],
              ["shift-tab", "In the assistant: switch to the next model"],
              ["/", "Slash commands (below)"],
            ],
          },
          { p: "Each read the assistant makes is a line (`● read pods in default  10 rows`, with a spinner while it runs). Click it, or press `t` outside the input to open them all, to see whether it really ran, its tool and target, the result and how long it took; the data it read is never shown. A closing question of the assistant is set apart in a box: with a choice you press `1`-`4` or type your own answer; a plain closing question is highlighted so you can see it is waiting for you. A read-only server shows a small `read-only` note by the model name (hover for the sentence)." },
          { p: "Answers are formatted: headings, **bold**, *italic*, ~~strike~~, `<u>underline</u>`, `code`, quotes, rules, nested and task lists (`- [x]`), tables (a real table with a header, column alignment and status words like Running or CrashLoopBackOff coloured; a wide one scrolls inside its own box), and fenced code with its language in the corner (yaml, json, sh and go are coloured). A link shows its text and address but is never clickable, images are never loaded, and any other HTML stays plain text." },
          { p: "Citing: select text with the mouse in an answer, in one of your messages or in the details of a read, and a button `Ask about this` appears next to it (`q` does the same). The quote becomes a chip above the input (a click drops it; at most 3), and is sent with your next question as a quotation at the top of the message, so you can ask about exactly that passage. The transcript shows it dimmed above your question." },
          { p: "Memory: the assistant sees the whole conversation on every question, so a follow-up can build on what it already found. To stay inside the model's context window, old tool results are left out of the requests (the latest 6 stay; the assistant can read again) and, when the window is about 75% full, the older turns are replaced by a summary the model writes. `context 9% · 11.7k / 128k` under the transcript is the size of the next request against the model's window and the percent of it (yellow above 75%), and `used 86.9k in / 13k out` is a different number, the tokens billed over the whole session (each call resends the history, so it can pass the window); `/compact` summarises now and leaves the line `context compacted: ~X to ~Y tokens`. The transcript on screen is never shortened. An administrator sets the window per model, the percent and the number of results kept in the admin console. Conversations are stored encrypted on the server, so a restart or another replica continues them; they are deleted after 7 days without use, and you keep your 10 latest. Only you can read yours: an administrator sees how many and how big, and can delete them. A plain sign-out keeps them; sign out everywhere deletes them. If the same conversation changed in another tab, your question is refused and the conversation reloads; if it is gone, what you read stays on screen and your next question starts a new one." },
          { p: "Mentions: type `@` in the input and pick a kind (`pod`, `deploy`, `svc`... fuzzy), then an object of it: `@deployment/w9s-test/web` becomes a chip, and the resource goes with your question so the assistant looks at it first. `@pod/` lists the pods of the current namespace, `@deploy/other/` those of another one. At most 5 per question; the assistant reads them with your own permissions and Secret values stay hidden. In full screen the conversations are listed on the left (`Tab` moves there, `j` `k` move, `Enter` opens, `/` filters, the top entry starts a new one)." },
          { p: "Slash commands: type `/` at the start of the input and a list of commands opens above it (`up` `down` or `ctrl-p` `ctrl-n` move, `Tab` completes, `Enter` runs, `Esc` closes the list). They never go to the model; `//text` sends a message that starts with a slash. `/help` lists them. `/model [name]` picks a model (no name opens the list), `/new` starts a new conversation (the old one stays for `/history`, which reopens it with `Enter` or deletes it with `d`), `/stop` stops the answer, `/compact` summarises the older turns now (see Memory above), `/full` and `/panel` change the size, `/keys` opens My API keys, `/context [on|off]` shows, drops or restores the context chip, `/ns <namespace|all>` scopes the conversation to one namespace (a badge `ns:` in the top line; the model is told to stay there, your permissions are unchanged), `/goal <text|clear>` pins a goal that is shown in a line at the top and sent with every question, `/copy` copies the last answer, `/export` downloads the conversation as Markdown, `/quit` (`/close`, `/q`) closes the assistant." },
          { p: "Width: drag the thin divider between the view and the panel to make the panel wider or narrower; a double click restores the default. The width is kept in this browser. The admin console's sidebar has the same divider." },
          { p: "When the assistant wants a change it shows a proposal card: the facts and the diff come from the cluster; the reason, risk and undo sit apart under \"the assistant's own words, not checked by k9w\" (when k9w found a risk itself, the assistant's risk is labelled \"its guess\"). A \"caution\" line is k9w's own: a change in a kube-* system namespace or a very large scale-up, and such a card asks for the name. Confirming runs the normal write (after a two-factor verification if needed); deleting or rolling back asks for the name too. A card for a change your Kubernetes permissions do not allow says \"not allowed\" and cannot be confirmed. A card expires after ten minutes." },
          { p: "What the assistant will not do, for anyone (administrators included): it refuses to escalate privileges or broaden access (roles and bindings, new users or groups, tokens, certificate requests, credentials or one-time codes of anyone, admission webhooks, privileged or host-level pods, pinning a pod to a node, new Secret references, cloud identities, changing the code of a workload whose ServiceAccount has RBAC rights) and to look for or exploit vulnerabilities, and k9w itself blocks such proposals before a card appears (\"blocked by policy\"). k9w also refuses cluster-wide reads meant for hunting (all Secrets of the cluster, every binding when you ask for escalation paths). It will still explain what you may do and read RBAC objects of a namespace to diagnose a problem; to change access, ask your k9w administrator or do it by hand." },
          { p: "`:aikeys` opens \"My API keys\" (also `a` in the model list `m`) when your administrator lets people use their own key: type the key in the masked field and press `Enter`; k9w stores it encrypted, never shows it again, and uses it for your questions with that provider, against your own limits. The model list says per model whether the `own` or the `shared` key is used; a greyed-out model has no key yet: add yours, or ask an admin." },
        ],
      },
    ],
  },
  {
    id: "admin",
    title: "Admin console",
    blocks: [
      { p: "Admins (groups k9w:admin and k9w:app-admin) have the admin console: `:admin` or the Admin button. A sidebar lists eight sections, `1` Users, `2` Audit log, `3` Security, `4` Server, `5` AI, `6` Clusters, `7` Statistics, `8` Backup; `Tab` moves between the sidebar and the content, `j` `k` pick a section in the sidebar and `Enter` opens it. `:users`, `:audit`, `:settings`, `:aiadmin`, `:stats` and `:backup` open a section directly, `:admin clusters` the Clusters one. Only `k9w:admin` may change an account or a group with cluster-admin rights, grant them in an access table (`admin` or `editor` on all namespaces or `kube-system`, or a custom group), create a group, change the group allowlist, or export and restore a backup: for `k9w:app-admin` alone these are read-only. The console is the same in every cluster: its address keeps the `/c/<id>` of the cluster you came from." },
      { p: "When k9w runs inside a cluster, Users, Audit log, AI, Clusters, Statistics and Backup work. Security and Server are read-only and the group tools need local mode: settings are Helm chart values, and groups are set in `auth.groups` and Kubernetes RBAC." },
    ],
    children: [
      {
        id: "users",
        title: "Users",
        blocks: [
          { p: "`a` adds a user and shows a one-time enrollment link once (the user chooses their own password with it; it works for 72 hours), `e` edits the groups, `s` disables or enables, `p` makes a new link for a new password, `t` resets two-factor: the app, the passkeys and the recovery codes (a lost phone or security key), `x` signs the user out everywhere, `Ctrl-d` deletes. Each change asks for a recent two-factor verification, and an admin cannot change their own account there." },
          { p: "There is no toolbar: press `?` for the keys (`a` new user, `n` new group, `m` add member, `v` tree or flat, `/` filter). The mouse has small buttons on the selected or hovered row (for a user: groups, passwd, 2fa, signout, enable or disable, remove from the group, delete; for a group: add member, delete; fold with `h` `l`). Click selects a row, double click does what `Enter` does; the confirm dialogs stay, and you have no buttons on your own account.", },
          { p: "In local mode, Users is a tree: each group is a row with its member count and what it grants (role · cluster, or role · ns a,b); its users are listed under it, and a user in several groups shows under each. `h` `l` fold and unfold, `v` switches to the flat list, and `a` preselects the group under the cursor." },
          { p: "`n` adds a group: a name like team-a:dev, a role (view, edit, admin, cluster-admin) and a scope (the whole cluster or some namespaces); k9w creates the Kubernetes RBAC binding for it. `m` adds users to the group under the cursor, `-` removes the user under the cursor from it, `D` deletes an empty custom group (type its name). The built-in groups k9w:viewer, k9w:editor and k9w:admin cannot be deleted, and a user always keeps at least one group." },
        ],
      },
      {
        id: "audit",
        title: "Audit log",
        blocks: [
          { p: "Who did what, newest first, read from the audit file. `/` searches, `u` `c` `o` cycle the user, action and outcome filters (the bar above the table has the same pickers), `x` clears them, `Enter` shows an event in full, `m` loads older events. The first page refreshes every 5 seconds while the list is at the top." },
          { p: "In a cluster the note above the table says what you see. With one replica and a volume (chart value `audit.persistence.enabled` or `persistence.enabled`) it is the audit file. Without one it is the latest 5000 events the pod kept since it started. With several replicas there is no audit file: the list holds the recent events of the replica that answered, and the note names it. The full log is the pods' standard output; the chart value `audit.webhook.url` also sends every event to your log store, and the note names its host." },
        ],
      },
      {
        id: "server",
        title: "Security and Server",
        blocks: [
          { p: "The `serve` flags an admin can change from the web. Each row shows the value, where it comes from (default, env, flag or web) and its help text; `j` `k` pick a row, `Enter` or `Space` edits (a switch toggles), `r` removes the web value, `u` undoes the edit of a row, `s` saves, `d` discards. Only Save and Discard have buttons, in the bar at the bottom right (as on the AI page); `?` lists the other keys. Leaving with unsaved edits asks first. Saving shows a summary, asks for a two-factor verification and restarts k9w. Network settings (listen, external-url, trusted-proxies) must be confirmed within 60 seconds with the Confirm button or `Shift-c`, or k9w rolls back to the previous values by itself; after changing external-url you sign in again at the new address and confirm there." },
        ],
      },
      {
        id: "ai",
        title: "AI",
        blocks: [
          { p: "AI (`:aiadmin`, `5`): the assistant's providers and models, shared API keys, who may use it and the limits, with today's usage: one count for all replicas, which in a cluster and in local mode survives restarts. If it says the assistant is off, turn on `feature-ai` in the Server section (in a cluster, set the Helm value `ai.enabled`); until then the page is read-only. `j` `k` move over the rows (provider, model, groups, limits), `Enter` edits the row and `Esc` comes back, `a` adds a provider, `m` a model, `Ctrl-d` deletes the provider, model or limit row (deleting a provider deletes its shared and personal keys when you save), `L` loads the provider's model list and `A` adds every listed model that is not there yet, `c` checks a model with a tiny request, `l` and `u` add a group or user limit row, `s` saves, `d` discards, `r` drops the web configuration and goes back to the file. The edits are local until you save: one save sends the whole configuration, asks for a two-factor verification and applies at once, with no restart. A shared key is typed with `w`, goes to the server at once and is never shown again; `W` deletes it. A saved configuration replaces the `--ai-config` file completely. 0 or an empty limit is unlimited. Leaving with unsaved edits asks first." },
        ],
      },
      {
        id: "clusters",
        title: "Clusters",
        blocks: [
          { p: "Clusters (`:admin clusters`, `6`): the cluster k9w runs with (`default`, marked primary, listed first) and the remote clusters you add. The kubeconfig and context k9w runs with are edited on the `default` row (`e`): saving restarts k9w and must be confirmed within 60 seconds, like the network settings, or k9w rolls back; in a cluster the row only says that k9w uses its service account. k9w connects to each directly and, as on its own cluster, acts as the signed-in user (it impersonates k9w's own user `k9w:install:<name>` with the groups the access table gives, and names the account in the extra `k9w.io/user`), so each cluster's own RBAC decides; the credentials you give need the `impersonate` verb on that user, on `userextras/k9w.io/user` and on the groups there, and the test says whether they have it and warns when they may impersonate any user. The table shows ID, NAME, SERVER, AUTH, STATUS, VERSION, NODES (ready/total), CPU, MEM, LATENCY, ACCESS (the entries of the access table; `admins only` when it is empty), RBAC (`out of date` when the manifest changed since it was applied), UPDATED and LAST ERROR. k9w checks every cluster once a minute (it waits longer while one is down) and the table follows; select a row to read its full last error above the table. A cluster going down or coming back is written to the audit log (`cluster_down`, `cluster_up`). The `add cluster (a)` button above the table, or `a`, adds a cluster (it is disabled, with the reason, when k9w has nowhere to store clusters); `e` edits, `x` opens the access table, `t` tests the connection (the primary one too), `m` gives it a short label and a colour that the header shows while it is open (so that production does not look like a lab), `y` shows the RBAC YAML, `Ctrl-d` deletes (type the id), `Enter` opens it, `r` reads the list again, and `?` shows all the keys." },
          { p: "The form takes an id (it becomes `/c/<id>/` in the address), a name, and the credentials in one of three ways: a pasted kubeconfig, whose context you choose from a list (only that context's cluster and user are used; `exec` and `auth-provider` plugins, file paths and `proxy-url` are refused), a token with the server URL and CA, or a client certificate and key with the server URL and CA. On an edit the credential fields are empty and mean keep the stored ones; a credential is never shown again. `Test` checks the connection without saving. `Save` tests first: if the cluster does not answer, you see why and can `Save anyway`. `insecure` accepts an http:// server or skips TLS verification: only for a throwaway cluster. A change needs a two-factor verification. If the page says it is read-only, k9w has nowhere to store the clusters (the reason is shown)." },
          { p: "Who may use a cluster is its access table (`x` on the row; the primary cluster has one too): each entry is a user or a group, a role (`viewer`, `editor` or `admin`) and either all namespaces or a list of them, so a team can be an editor in `team-a` and a viewer elsewhere. `k9w:admin` is admin on all namespaces unless its row (the first one) is changed on that cluster, for example to `viewer` on production; `k9w:app-admin` runs the admin console with no Kubernetes rights of its own. A new row has no namespace (`none`) until you type some or click `none` to make it `all`, and the dialog warns about a row on all namespaces, since that includes `kube-system`. Someone the table does not name does not see the cluster, and its API answers 403. Saving needs a two-factor verification. k9w sends the cluster only the groups the table gives (`k9w:viewer`, `k9w:editor`, `k9w:admin`, or `k9w:ns:<namespace>:<role>`), and the cluster's RBAC enforces them, so its bindings must exist: when a change makes the RBAC manifest differ from the one applied, the row says `out of date`, and `y` shows the manifest with the `kubectl apply -f` command and an `Applied` button. A user limited to some namespaces sees only those in the pickers, and the header shows their role. In Users, the line under the table shows which clusters the selected user or group reaches. `y` (or `RBAC YAML` in the Add dialog) opens the manifest to apply on a cluster as its administrator: a ServiceAccount, a ClusterRole that lets it impersonate k9w's one user (`k9w:install:<name>`, the account goes in the extra `k9w.io/user`) and the groups of the table and read nodes and node metrics for the monitor, and the bindings of the table. Copy it or download it. Each cluster's own RBAC still decides what users may do. k9w refuses to connect to addresses that would expose its own network (the cloud metadata address 169.254.169.254, loopback, k9w's own API server): the message says `SSRF protection`, and your operator can allow ranges with `--cluster-allow-cidrs` (or refuse every private range with `--cluster-deny-cidrs private`). The server URL is only `https://host:port`, without a path. k9w also refuses the cluster it runs in under another name, which it recognises by the API server's certificate; if it cannot tell, the cluster is refused. Testing, adding and editing need a two-factor verification and are limited to 5 a minute per admin. When you delete a cluster, whoever has it open sees `Unknown cluster`. `k9w cluster list|add|delete|test|access` does the same from a shell." },
        ],
      },
      {
        id: "stats",
        title: "Statistics",
        blocks: [
          { p: "Statistics (`:stats`, `7`): charts of what people did with k9w over the last 24 hours (`d`), 7 days (`w`) or 30 days (`m`), in UTC. The tiles at the top give the questions asked to the assistant, tokens in and out, the estimated cost, the p95 turn time, the error rate (failed turns), the logins and the sessions active now. Below, charts for the assistant (tokens and questions over time, top users and models, turn time p50 and p95, how the turns ended, tool calls, proposals confirmed, rejected, expired or failed) and for the system (logins, active sessions, audited actions such as edit, delete, scale, restart, exec, secret reveal and rollback, and refused requests). Hover a bar to read its exact numbers." },
          { p: "The cost is an estimate: set the price in USD per 1M input tokens and per 1M output tokens on each model in the AI section (`5`); a model without a price adds nothing, and the tile says so. Only counts, durations, user names, model names, tool names and action kinds are kept, never a message, an object name or a secret. They are kept for 90 days and survive restarts: in a cluster in the Secret `k9w-stats`, as one set of totals for all replicas (what a replica counted shows up within about 30 seconds), and in local mode in `stats.json` next to the audit file. Without either they live in memory and the page says they are lost when k9w restarts." },
          { keys: [["d w m", "24 hours, 7 days, 30 days"], ["r", "Read the numbers again"], ["j k", "Scroll"], ["Esc", "Back"]] },
        ],
      },
      {
        id: "backup",
        title: "Backup",
        blocks: [
          { p: "Backup (`:backup`, `8`) saves the whole state of k9w (accounts, keys, assistant settings, remote clusters, statistics) in one file encrypted with a passphrase, and restores it. Both ask for a two-factor verification. Export (`e`): type a passphrase of at least 16 characters (6 of them different) twice and keep it somewhere safe, apart from the file; k9w never stores it, and without it the file cannot be opened. The stored AI conversations go in only when you check \"Include stored AI conversations\": whoever holds the file and its passphrase then reads every user's conversations. A backup without them deletes the conversations stored here when it is restored, and its preview says so. Import (`i`): pick the file and type its passphrase; the preview shows what would change, and nothing is written yet. A red warning says when the backup was not made by this installation: restore only a file you trust." },
          { p: "A restore replaces everything and signs everyone out, you too. Type the namespace (`restore` in local mode) and verify again; the current state downloads first as a safety backup (same passphrase), then the servers pause a few seconds and the page leads you to the sign-in. Statistics go back to the backup's; AI tokens already used today stay used. Keep the safety backup until you have checked the result. A file over 64 MiB, or a damaged safety backup, needs the command line (`k9w restore`)." },
          { p: "Conversations are kept 7 days without use, 10 per account, and only their owner reads them, so a backup that includes them holds what people asked and the cluster data the assistant read for them. A backup restores into another installation too, in a cluster or in local mode. If its external URL is not the same, passkeys do not work there (people sign in with a TOTP code or a recovery code and add a passkey again); the preview also tests the backup's remote clusters. Helm values and the settings of a local console are shown, never applied." },
          { p: "What a restore does to sessions: everyone is signed out, you included, even when the keys are the same. For about 15 seconds the servers answer `restore in progress`, and shells, log streams, port forwards and assistant answers that are still running end. Accounts, clusters and conversations are the backup's: an account made after it is gone, and one deleted after it is back, so change the credentials that were revoked since." },
          { p: "Below them, **Object storage** shows the scheduled backups to S3-compatible storage (when they are on; otherwise it says how to turn them on). It lists where the backups go, the schedule and next run, the age public keys they are encrypted to, the last run and any warning, and the backups in the bucket. `n` makes a backup now (a two-factor verification may be asked); `j` `k` move along the list and `r` reads it again. `Enter` restores from the backup under the cursor: paste its age secret key (the server decrypts with it, shows the same preview as an import, and never stores it), type the namespace and, if asked, verify again. The safety backup of the current state goes to the bucket (encrypted to that key and the configured recipients), not to your browser. Then everyone is signed out, as with an import. To turn them on, an admin sets the Helm values `backup.objectStorage.*` (docs/deploy.md): the bucket, its credentials and the age public keys (`age1…`). The matching secret keys (`AGE-SECRET-KEY-1…`) stay with you, outside the cluster: k9w cannot read its own backups, and without a secret key none of them opens. Keep two, in two places." },
          { keys: [["e", "Export a backup"], ["i", "Import a backup and restore it"], ["n", "Run a backup to object storage now"], ["j k", "Move along the bucket's backups"], ["Enter", "Restore from the backup under the cursor"], ["r", "Read the bucket again"], ["Esc", "Close the dialog, back"]] },
        ],
      },
    ],
  },
  {
    id: "themes",
    title: "Themes",
    blocks: [
      { p: "`:theme` opens the picker: `j` `k` preview a theme on the whole page, `/` filters the list by name, `Enter` keeps it, `Esc` goes back. `a` makes the theme under the cursor the one Auto uses for its light or dark side." },
      { p: "`:theme dracula` sets a theme directly (names autocomplete). `:theme auto` follows the operating system's light or dark setting; it is the default." },
    ],
  },
  {
    id: "faq",
    title: "Questions",
    blocks: [
      { p: "Why does `Esc` say there is nothing to go back to? The view was opened with `:`, a namespace key or a URL, which starts a new stack. Use the browser's Back button, or open another view with `:`." },
      { p: "How do I quit? Close the browser tab; `:q` only reminds you. To end your session use `:logout`." },
      { p: "Does it matter that k9w runs several replicas? Mostly not: signing in and out, lockouts, passkeys, port forwards, statistics and the assistant's daily token limit hold on all of them, within seconds. Assistant conversations are stored, so any replica continues them; only an answer that is still being written is lost if its replica stops." },
      { p: "Can I switch cluster with `:ctx`? Yes, among the clusters an admin added (Admin console, Clusters) that your groups may use; `:ctx` lists them, `:ctx <id>` switches. Each browser tab can show a different cluster." },
      { p: "Why is a key missing from the header? The server turned the feature off (read-only, no shell, no reveal), or the resource does not support it. `?` lists it as disabled on this server." },
      { p: "Why `w` and not `ctrl-w` for wide? Browsers use `ctrl-w` to close the tab." },
      { p: "Which version is this, and where is the code? `:about` shows the version, license and repository (https://github.com/QuanBlue/k9w); `s` there opens it so you can star it." },
      { p: "The CPU and MEM charts say `n/a`? The cluster has no metrics-server, or you may not read node metrics." },
    ],
  },
];

const vi: Section[] = [
  {
    id: "start",
    title: "Bắt đầu",
    blocks: [
      { p: "k9w là k9s cho web: quy trình bàn phím của k9s trong một tab trình duyệt, xem và thao tác các cụm Kubernetes của bạn hoàn toàn bằng bàn phím. Mọi việc đều làm được không cần chuột, và phím tắt giống k9s ở mọi chỗ trình duyệt cho phép." },
      { p: "Màn hình, từ trên xuống:" },
      {
        list: [
          "Header: bên trái là cụm, người dùng và phiên bản; tiếp theo là phím tắt của màn hình hiện tại, biểu đồ CPU và bộ nhớ của cụm, và logo.",
          "Khung chính: màn hình hiện tại; tiêu đề ghi tài nguyên, namespace và số dòng, ví dụ `Pods(default)[12]`.",
          "Breadcrumb: vị trí hiện tại, ví dụ `<deployments> <pods>`. Bấm vào một mục để quay lại.",
          "Dòng trạng thái: thông báo, lỗi và trạng thái kết nối.",
        ],
      },
      { p: "Phút đầu tiên:" },
      {
        keys: [
          [":pods", "Mở danh sách pod (gõ `:` rồi `pods`, rồi `Enter`)"],
          ["j k", "Di chuyển con trỏ xuống, lên"],
          ["Enter", "Mở dòng đang chọn"],
          ["Esc", "Quay lại một cấp"],
          ["?", "Phím tắt của màn hình hiện tại"],
          [":guide", "Hướng dẫn này"],
        ],
      },
      { tip: "Không biết làm gì tiếp? Nhấn `?`. Bảng trợ giúp luôn đúng với màn hình đang mở, vì nó được sinh từ chính bảng phím mà ứng dụng dùng." },
    ],
    children: [
      {
        id: "account",
        title: "Đăng nhập",
        blocks: [
          { p: "Khi máy chủ dùng tài khoản (chế độ local hoặc chạy trong cụm), bạn đăng nhập bằng tên người dùng, mật khẩu và yếu tố thứ hai: mã 6 số từ ứng dụng xác thực, hoặc passkey (vân tay, khuôn mặt, khoá màn hình hoặc khoá bảo mật). Lần đăng nhập đầu tiên sẽ thiết lập một trong hai và cấp mã khôi phục: hãy cất giữ, mỗi mã đăng nhập được một lần nếu mất điện thoại hoặc khoá." },
          { p: "k9w thao tác với Kubernetes dưới danh nghĩa của bạn, nên bạn chỉ thấy và thay đổi được những gì RBAC cho phép. Lỗi 403 ở dòng trạng thái nghĩa là Kubernetes từ chối." },
          {
            keys: [
              [":logout", "Đăng xuất phiên này (hoặc nút `logout` cạnh tên bạn trên header)"],
              [":logout-all", "Đăng xuất mọi phiên của tài khoản; hội thoại trợ lý đã lưu của bạn cũng bị xoá (`:logout` thì giữ lại)"],
              [":passwd", "Đổi mật khẩu; mọi phiên kết thúc và bạn đăng nhập lại"],
              [":passkeys", "Passkey của tôi: thêm, đổi tên, xoá (cũng là nút `passkeys` cạnh tên bạn)"],
              [":sessions", "Phiên của tôi: bạn đang đăng nhập ở đâu; `d` kết thúc một phiên"],
            ],
          },
          { p: "Trong `:passkeys`, `a` thêm passkey (đặt tên theo thiết bị), `r` đổi tên, `d` hoặc `Ctrl-d` xoá. Mỗi thao tác này cần xác minh hai lớp trong 5 phút gần nhất. Xoá một passkey sẽ đăng xuất các phiên khác của bạn. Mỗi tài khoản có tối đa 10 passkey, và máy chủ không cho xoá yếu tố thứ hai duy nhất." },
          { p: "Passkey phải xác minh bạn (PIN, vân tay hoặc khuôn mặt) thì mới thêm được hoặc dùng để xác nhận thao tác. Nó chỉ dùng được ở đúng tên máy chủ lúc tạo. Nếu bộ đếm của nó đi lùi, nó có thể đã bị sao chép: passkey bị khoá hẳn và các phiên của bạn kết thúc; hãy xoá và thêm passkey mới." },
          { p: "Phiên đăng nhập kết thúc sau 30 phút không hoạt động (quản trị viên có thể đổi) và tối đa 12 giờ. `:sessions` cho biết bạn đang đăng nhập ở đâu và kết thúc các phiên khác." },
          { p: "Passkey hoạt động khi bạn mở k9w qua HTTPS bằng tên máy chủ, hoặc ở `localhost`. Nó không hoạt động với địa chỉ IP như `127.0.0.1`: ở đó hãy dùng ứng dụng xác thực. Passkey gắn với tên máy chủ nơi nó được tạo. Tài khoản bắt đầu bằng passkey không thêm được ứng dụng xác thực về sau." },
          { tip: "Mã khôi phục dùng để đăng nhập nhưng không được tính là xác minh cho các thay đổi. Vì vậy hãy thêm passkey thứ hai (hoặc giữ ứng dụng xác thực) trước khi mất cái đầu tiên. Nếu mất hết, quản trị viên đặt lại xác thực hai lớp và bạn thiết lập lại." },
          { tip: "Nhập sai mật khẩu hoặc mã nhiều lần thì phải chờ trước khi thử lại: lần sai thứ ba chờ 1 phút, lần thứ tư 5 phút, từ lần thứ năm 30 phút (không bao giờ khoá vĩnh viễn), và lần đăng nhập thành công xoá thời gian chờ. Thời gian chờ tính theo tài khoản và địa chỉ, nên người khác đoán mật khẩu từ nơi khác không làm bạn bị khoá. Trình duyệt bạn đã đăng nhập đủ hai bước được ghi nhớ 90 ngày và vẫn đăng nhập được kể cả khi tài khoản đang bị dò mật khẩu; đăng xuất mọi nơi, đổi mật khẩu hoặc đặt lại 2FA thì phải ghi nhớ lại. Sau khi đăng nhập, k9w báo số lần đăng nhập sai kể từ lần trước. Quản trị viên xoá thời gian chờ bằng `u` trong mục Users hoặc `k9w user unlock`." },
          { p: "Ở chế độ dev không có đăng nhập: k9w dùng danh tính trong kubeconfig của server." },
        ],
      },
    ],
  },
  {
    id: "move",
    title: "Di chuyển",
    blocks: [
      {
        keys: [
          ["j ↓ / k ↑", "Xuống / lên"],
          ["g Home / G End", "Đầu / cuối"],
          ["ctrl-f pgdn / ctrl-b pgup", "Trang sau / trang trước"],
          ["Enter", "Đi sâu vào hoặc mở"],
          ["Esc", "Đóng thứ đang ở trên cùng, nếu không thì quay lại một cấp"],
          [":", "Thanh lệnh"],
          ["/", "Lọc hoặc tìm kiếm"],
          ["?", "Trợ giúp cho màn hình này"],
        ],
      },
      { p: "`Esc` đóng thứ ở trên cùng trước: bảng trợ giúp, hộp thoại, thanh lệnh hoặc ô lọc; sau đó là bộ lọc hoặc tìm kiếm đang bật; cuối cùng là lùi một cấp breadcrumb." },
      { p: "Màn hình mở bằng lệnh `:`, phím namespace `0`-`9` hoặc gõ URL sẽ bắt đầu một chồng mới (giống k9s), nên ở đó `Esc` không có gì để quay lại. Nút Back của trình duyệt vẫn dùng được." },
      { p: "Chuột cũng dùng được: bấm một dòng để chọn, bấm đúp để mở, cuộn chuột di chuyển con trỏ từng dòng." },
      { tip: "Phím tắt không hoạt động khi bạn đang gõ trong ô nhập, terminal hoặc trình sửa YAML. Nhấn `Esc` để rời ô nhập." },
    ],
    children: [
      {
        id: "commands",
        title: "Thanh lệnh",
        blocks: [
          { p: "Nhấn `:`, gõ lệnh, nhấn `Enter`. Gợi ý màu xám hiện ra khi gõ: `Tab` hoặc `→` để chấp nhận, `↑` `↓` để xem gợi ý khác." },
          {
            keys: [
              [":<resource>", "Mở danh sách: `:pods`, `:svc`, `:deploy`, `:no`, `:cm`, mọi custom resource"],
              [":<resource> <ns>", "Trong namespace `<ns>`; `all` hoặc `-A` cho mọi namespace"],
              [":ns", "Danh sách namespace"],
              [":ns <name>", "Đổi namespace, giữ nguyên loại tài nguyên"],
              [":ctx", "Bộ chọn cluster: các cluster kèm trạng thái và phiên bản (cũng là `:context`, `:cluster`)"],
              [":ctx <id>", "Chuyển sang cluster đó"],
              [":helm", "Các Helm release"],
              [":pf", "Các port forward của bạn (hoặc `:portforwards`; khi server cho phép)"],
              [":pulses [ns|all]", "Pulses: bảng tổng quan tình trạng cụm, mỗi loại một ô (cũng là `:pulse`, `:pu`)"],
              [":bm", "Các dấu trang của trình duyệt này (cũng là `:bookmarks`)"],
              [":rbac", "Các ClusterRole; `:rbac <clusterrole>` hoặc `:rbac <ns>/<role>` hiện các quy tắc của role đó"],
              [":xray <res> [ns|all]", "Cây XRay của pod, workload, job, cronjob hoặc service"],
              [":can-i [ns]", "Bạn được làm gì trong namespace (hoặc `:cani`); `:can-i <verb> <resource>` kiểm tra một thao tác. Quản trị viên thêm `--as <user>` để xem tài khoản khác"],
              [":theme", "Chọn giao diện"],
              [":help", "Bảng trợ giúp"],
              [":guide", "Hướng dẫn này"],
              [":logout", "Đăng xuất (khi bạn đã đăng nhập)"],
              [":passwd", "Đổi mật khẩu (khi bạn đã đăng nhập)"],
              [":passkeys", "Passkey của tôi (khi bạn đã đăng nhập)"],
              [":admin", "Bảng quản trị: tài khoản, nhật ký kiểm toán, cài đặt, AI, cluster (thành viên k9w:admin hoặc k9w:app-admin)"],
              [":users", "Bảng quản trị, mục Users"],
              [":audit", "Bảng quản trị, mục Audit log"],
              [":settings", "Bảng quản trị, mục Security"],
              [":aiadmin", "Bảng quản trị, mục AI: nhà cung cấp, khoá, giới hạn, mức dùng"],
              [":aikeys", "Khoá API của tôi cho trợ lý"],
            ],
          },
          { p: "Tên tài nguyên lấy từ chính cụm, nên custom resource dùng được. Có thể gõ số nhiều (`deployments`), kind (`deployment`), tên ngắn (`deploy`) hoặc `resource.group` (`events.events.k8s.io`) khi hai group trùng tên." },
          { p: "`:ctx` giống màn hình contexts của k9s nhưng cho các cluster: liệt kê những cluster bạn được dùng (cluster k9w đang chạy, `default`, và các cluster admin đã thêm), mỗi cái kèm trạng thái (ok, unreachable, unknown) và phiên bản. `j` `k` hoặc phím mũi tên di chuyển, `/` lọc, `Enter` hoặc nhấp vào một dòng để chuyển, `Esc` đóng; `:ctx prod` chuyển ngay. Cluster nằm trong địa chỉ, `/c/<id>/ns/...` (cluster mặc định không có tiền tố), nên mỗi tab có thể xem một cluster riêng và dấu trang giữ nguyên cluster. Phần đầu trang hiện tên và trạng thái của cluster; nhấp vào tên để mở bộ chọn. Khi chuyển, k9w đóng kết nối trực tiếp và mở kết nối khác cho cluster mới, danh sách, namespace và tên tài nguyên được đọc lại từ cluster đó." },
          { p: "`:pulses` (hoặc `:pulse`, `:pu`) mở bảng tổng quan: mỗi ô là một loại đối tượng (Deployments, ReplicaSets, StatefulSets, DaemonSets, Pods, Events, Jobs, PersistentVolumes) kèm số lượng \"tốt/xấu\" và biểu đồ cột của hai số này, lấy mẫu 15 giây một lần và giữ trong bộ nhớ suốt phiên; ô CPU và Memory cho thấy mức dùng của cả cụm. Số lượng theo namespace trên tiêu đề và ở nhãn `ns:` góc trên bên phải; phím `n` (hoặc nhấp vào nhãn) mở hộp chọn với `all` đứng đầu rồi đến các namespace bạn xem được (`/` lọc, `j`/`k` di chuyển, `Enter` chọn, `Esc` đóng), còn `:pulses <namespace>` hoặc `:pulses all` đi thẳng tới đó. Lựa chọn là một đường dẫn bình thường nên Back quay về lựa chọn trước; các ô toàn cụm (PersistentVolumes, CPU, Memory) không đổi. `0`-`9` hoặc `Enter` mở danh sách của ô; `Tab` / `Shift-Tab` hoặc phím mũi tên chuyển ô; nhấp chuột chọn ô, nhấp đúp để mở; `Esc` quay lại. Loại nào bạn không có quyền đọc thì ô ghi \"no access\"." },
          { p: "Phần đầu trang có một dòng **chẩn đoán cụm** ngay dưới biểu đồ CPU và Memory: `● Healthy` màu xanh, hoặc `▲ 2 nodes NotReady · 5 pods CrashLoop · 12 warnings/15m · API 850ms` màu cam (cảnh báo) hay đỏ (nghiêm trọng). Nó xét các node (NotReady, thiếu đĩa, bộ nhớ hoặc PID, cordoned), các pod lỗi (CrashLoopBackOff, ImagePullBackOff, Pending quá 5 phút, vừa bị OOMKilled, Evicted), API server (tình trạng, độ trễ và lỗi của chính các yêu cầu k9w) cùng metrics-server, và các sự kiện Warning trong 15 phút qua. Pod và sự kiện theo namespace của màn hình (mọi namespace khi đang xem danh sách toàn cụm). Dữ liệu đọc bằng quyền của chính bạn: phần nào bạn không được đọc sẽ ghi \"no access\", namespace được bảo vệ vẫn bị ẩn. Nhấp vào dòng hoặc nhấn `!` để xem chi tiết: một bảng tóm tắt mỗi mục kiểm tra một dòng (Nodes, Pods, Events, Control plane & API; `open` mở danh sách tương ứng), bên dưới là bảng mọi phát hiện (SEV, CHECK, REASON, NAMESPACE, NAME, COUNT, MESSAGE), nặng nhất lên đầu. `j`/`k` hoặc phím mũi tên chuyển phát hiện đang chọn, nội dung đầy đủ hiện dưới bảng; `Enter` (hoặc nhấp đúp, hoặc nhấp vào tên) mở đối tượng; `Tab` chuyển giữa hai bảng; `r` đọc lại, `a` hỏi trợ lý về các phát hiện (khi trợ lý bật cho bạn), `Esc` đóng. Cửa sổ hẹp thì dòng này ẩn cùng các biểu đồ." },
          { tip: "Thanh địa chỉ đi theo màn hình (`[/c/<cluster>]/ns/<namespace>/<resource>/<name>/<view>`): có thể đánh dấu trang hoặc gửi cho đồng nghiệp." },
        ],
      },
    ],
  },
  {
    id: "lists",
    title: "Danh sách tài nguyên",
    blocks: [
      {
        keys: [
          ["/", "Lọc dòng (chuỗi con, không phân biệt hoa thường; bắt đầu bằng `!` để đảo ngược)"],
          ["/^(web|db)", "Biểu thức chính quy: được dùng khi chuỗi có `^ $ * + ? | ( ) [ ] { }` hoặc `\\`; `/-r web.1` để ép dùng"],
          ["/-l app=web,tier!=db", "Lọc theo label, ở phía server (có cả `in (..)`, `notin (..)`, `k`, `!k`)"],
          ["/-f wb7", "So khớp mờ theo tên; các ký tự khớp được đánh dấu"],
          ["Esc", "Xoá bộ lọc"],
          ["shift-b", "Đánh dấu trang danh sách này"],
          ["shift-n shift-a shift-s shift-r shift-t", "Sắp xếp theo Name, Age, Status, Ready, Restarts; nhấn lại để đảo chiều"],
          ["shift-c shift-m", "Pod và node: sắp xếp theo CPU hoặc bộ nhớ, lớn nhất trước (cần metrics-server)"],
          ["w", "Hiện thêm cột (wide)"],
          ["d / y", "Describe / YAML"],
          ["shift-j", "Nhảy tới owner của dòng (pod, ReplicaSet, Deployment...)"],
          ["shift-x", "XRay của pod, workload hoặc service"],
          ["0-9", "Phím tắt namespace"],
        ],
      },
      { p: "Bộ lọc label (`/-l`) đọc lại danh sách với label selector Kubernetes của bạn; selector sai thì báo lỗi ở đâu và giữ nguyên các dòng. Trong danh sách pod của một deployment, pod phải khớp cả hai. Bộ lọc và thứ tự sắp xếp nằm trong địa chỉ, nên liên kết, tải lại trang và `Esc` quay về từ một đối tượng đều giữ chúng." },
      { p: "Ký tự làm ẩn chữ hoặc đổi chiều chữ (bidi override, ký tự rộng bằng không) được vẽ thành dấu như `‹U+202E›` trong bảng, describe, YAML và log; phần bạn sao chép cũng giống như vậy, còn log lưu bằng `ctrl-s` giữ nguyên dòng gốc. Secret đã giải mã và values của Helm bị ẩn lại sau 60 giây không thao tác, hoặc khi bạn chuyển sang tab khác: nhấn `Enter` để hiện lại." },
      { p: "**Dấu trang**: `shift-b` đặt tên cho danh sách đang xem (cụm, tài nguyên, namespace, bộ lọc, thứ tự). `:bm` liệt kê chúng: `Enter` mở, `r` đổi tên, `ctrl-d` xoá, `/` lọc. Chúng chỉ nằm trong trình duyệt này, mỗi tài khoản một danh sách (tối đa 100), và mở một dấu trang được kiểm tra quyền như mọi liên kết." },
      { p: "Events được sắp xếp mới nhất trước và có cột COUNT. Trên màn hình hẹp, danh sách giữ NAME, STATUS, READY và những cột còn vừa; `w` hiện mọi cột. Danh sách ghi `[stale 12s]` là đang không được cập nhật vì cụm không trả lời: nó vẫn thử lại và tự làm mới. Các dòng còn giữ lại khi không cập nhật được sẽ bị làm mờ, và khi một yêu cầu không tới được cụm thì trạng thái của cụm được kiểm tra ngay. Với vai trò viewer, header ghi `[RO]` và không gợi ý các phím ghi và shell." },
      { p: "`Enter` mở gì:" },
      {
        keys: [
          ["Pods", "Các container của pod"],
          ["Containers", "Log của container đó"],
          ["Namespaces", "Các pod trong namespace đó"],
          ["Services", "Các pod mà service chọn"],
          ["Nodes", "Các pod chạy trên node"],
          ["Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs", "Các pod của chúng"],
          ["CronJobs", "Các Job mà nó quản lý"],
          ["CustomResourceDefinitions", "Các đối tượng mà nó định nghĩa"],
          ["Role, ClusterRole", "Các quy tắc của role (`d` và `y` vẫn mở describe và YAML)"],
          ["Loại khác", "Describe"],
        ],
      },
      { p: "**Đối tượng liên quan**: `shift-j` mở danh sách của owner của dòng, con trỏ đặt sẵn ở đó. `shift-x`, hoặc `:xray <resource> [namespace|all]` như `:xray deploy`, hiện cây XRay như k9s: workload, ReplicaSet hoặc Job, pod, container, và dưới mỗi pod là ServiceAccount, ConfigMap, Secret và claim mà nó nhắc tới. Trong cây, `Enter` mở container của pod, log của container hoặc describe; `d` `y` `l` `p` `s` dùng cho dòng đang chọn, `/` lọc, `Esc` quay lại. Cây chỉ đọc và đọc bằng quyền của chính bạn: danh sách không được đọc hiện \"no access\", namespace được bảo vệ bị bỏ ra, còn đối tượng được tham chiếu chỉ hiện tên." },
      { p: "Màn hình quy tắc (`:rbac`, `Enter` trên một role, hoặc `r` trên RoleBinding/ClusterRoleBinding để mở role mà nó trỏ tới) là bảng tài nguyên và động từ: dấu ✓ xanh nghĩa là role cho phép động từ đó, dấu × đỏ là không. Cột `EXTRAS` liệt kê các động từ khác (`bind`, `impersonate`, `*`...) và `RESOURCE-NAMES` là các tên mà quy tắc bị giới hạn. `/` lọc, `Esc` quay lại." },
      { p: "Phím tắt namespace: `0` là mọi namespace, `1` là `default`, `2`-`9` là các namespace bạn mở gần đây nhất trên trình duyệt này. Header hiển thị danh sách hiện tại." },
      { p: "PersistentVolumeClaim và PersistentVolume có thêm cột `USED` (dung lượng đã dùng) và `%USED` (chuyển cam từ 75, đỏ từ 90) khi quản trị viên đã bật thống kê volume (`--volume-stats`, Helm `volumeStats.enabled`). k9w đọc số liệu từ kubelet của các node bằng một token chỉ có quyền đọc thống kê node. `n/a` nghĩa là volume không được pod đang chạy gắn vào, loại lưu trữ không báo số liệu (ví dụ hostPath hoặc local-path), không kết nối được kubelet, hoặc claim nằm trong namespace bạn không được xem. Volume của cluster khác (`:ctx`) luôn hiện `n/a`." },
    ],
  },
  {
    id: "text",
    title: "Describe và YAML",
    blocks: [
      { p: "`d` mô tả đối tượng kèm các event; `y` hiện YAML. Giá trị Secret hiện dưới dạng `********`." },
      {
        keys: [
          ["/", "Tìm kiếm; kết quả được tô sáng ngay khi gõ"],
          ["n / shift-n", "Kết quả tiếp theo / trước đó"],
          ["w", "Bật/tắt xuống dòng"],
          ["h ← / l →", "Cuộn ngang"],
          ["e", "Sửa đối tượng (khi cho phép ghi)"],
          ["Esc", "Xoá tìm kiếm, nếu không thì quay lại"],
        ],
      },
    ],
  },
  {
    id: "logsshell",
    title: "Log và shell",
    blocks: [
    ],
    children: [
      {
        id: "logs",
        title: "Log",
        blocks: [
          { p: "Trên một pod hoặc container, `l` theo dõi log và `p` xem log của lần chạy trước. Pod có nhiều container sẽ hỏi chọn container trước; lựa chọn cuối là tất cả." },
          { p: "`shift-l` trên một pod (hoặc trong danh sách container của nó) theo dõi **tất cả container** cùng lúc, gồm cả init container, mỗi dòng có tiền tố tên container kèm màu. Phím và giới hạn 20 luồng giống như log của nhiều pod." },
          { p: "Trên Deployment, StatefulSet, DaemonSet, ReplicaSet, Job hoặc Service, `l` hiện log của **tất cả pod** trong một màn hình, mỗi dòng có tiền tố `pod/container` kèm màu (`p` ẩn đi; khi đang hiện, `/` có thể chọn hoặc ẩn một pod). Pod mới được tự thêm vào, pod bị xoá kết thúc bằng một dòng đánh dấu. Theo dõi tối đa 20 container; có thông báo khi còn nhiều hơn." },
          {
            keys: [
              ["0", "200 dòng cuối rồi theo dõi tiếp (mặc định)"],
              ["1", "Từ đầu log"],
              ["2 3 4 5 6", "1 phút, 5 phút, 15 phút, 30 phút, 1 giờ gần nhất"],
              ["s", "Bật/tắt tự cuộn"],
              ["t", "Hiện thời gian"],
              ["w", "Xuống dòng"],
              ["f", "Toàn màn hình"],
              ["shift-l", "Khoá cột (giữ vị trí cuộn ngang)"],
              ["p", "Log của nhiều pod: hiện hoặc ẩn tiền tố `pod/container`"],
              ["/", "Lọc dòng: chuỗi thường hoặc biểu thức chính quy, như trong danh sách (`!` để đảo ngược)"],
              ["m", "Chèn một dòng đánh dấu kèm thời gian"],
              ["c", "Sao chép các dòng đang hiển thị"],
              ["ctrl-s", "Lưu các dòng đang hiển thị thành file .log"],
              ["shift-c", "Xoá màn hình"],
            ],
          },
          { tip: "Cuộn lên để đọc thì tự cuộn sẽ dừng. Nhấn `G` để về cuối và theo dõi tiếp." },
        ],
      },
      {
        id: "shell",
        title: "Shell",
        blocks: [
          { p: "`s` trên một pod hoặc container mở terminal bên trong (bash nếu image có, không thì sh). Server phải chạy với `--feature-exec`; nếu không, `s` chỉ báo là tính năng đang tắt." },
          { p: "Khi terminal đang chạy, mọi phím đều gửi vào container, kể cả `Esc` và `:`, nên vim và less dùng bình thường." },
          {
            keys: [
              ["ctrl-shift-x", "Đóng shell và quay lại"],
              ["exit / ctrl-d", "Thoát shell từ bên trong; màn hình tự đóng"],
            ],
          },
          { p: "Shell mở từ một liên kết hoặc khi tải lại trang sẽ hỏi xác nhận trước. Server đóng shell không có thao tác nhập trong 15 phút (mặc định, `--exec-idle-timeout`) và mọi shell sau 4 giờ (`--exec-max-lifetime`); khi quyền của bạn trong cluster bị gỡ, shell và khung log đang mở sẽ đóng trong khoảng một phút." },
        ],
      },
      {
        id: "portforward",
        title: "Port forward",
        blocks: [
          { p: "`shift-f` trên một pod, container hoặc Service tạo liên kết đến một cổng của nó. Trình duyệt không thể lắng nghe một cổng trên máy của bạn, nên chính k9w phục vụ các trang của pod, dưới một địa chỉ ngẫu nhiên dài. Server phải chạy với `--feature-port-forward`, bạn cần quyền `create` trên `pods/portforward` trong namespace, và khi bạn đăng nhập bằng tài khoản thì nó hỏi mã xác thực hai bước như một thay đổi." },
          { p: "Hộp thoại liệt kê các cổng đã khai báo (hoặc cổng của Service), và bạn có thể gõ cổng khác. Với Service, k9w chọn một pod đang sẵn sàng phía sau nó. `<Open>` mở liên kết trong tab mới, `<Copy>` sao chép liên kết. Server chỉ hiện liên kết đúng một lần này." },
          {
            keys: [
              ["shift-f", "Port forward một pod, container hoặc Service"],
              [":pf", "Các forward đang hoạt động: pod, cổng, thời gian rảnh, số byte và tuổi"],
              ["enter", "Trong `:pf`: hiện lại liên kết (chỉ ở tab đã tạo nó)"],
              ["ctrl-d / Delete", "Trong `:pf`: dừng forward"],
            ],
          },
          { p: "Cơ sở dữ liệu và các giao thức TCP khác: chọn `Type: TCP` trong hộp thoại. Chạy lệnh được hiện ra (`k9w port-forward --local-port 5432`) trên máy của bạn, dán liên kết khi được hỏi, rồi cho client kết nối tới `127.0.0.1`. Mọi chương trình trên máy đó đều dùng được cổng này." },
          { p: "Forward kết thúc khi bạn dừng nó, sau 15 phút không có lưu lượng, tối đa sau 12 giờ, khi bạn đăng xuất hoặc phiên đăng nhập hết hạn, khi bạn xác thực một mã hai bước mới, và khi pod hoặc quyền truy cập của bạn không còn. Trong cụm, khởi động lại hoặc nâng cấp k9w không làm forward kết thúc; ở chế độ local và dev thì có. Mỗi người có tối đa 5 forward cùng lúc." },
          { tip: "Ai có liên kết đều dùng được forward khi nó còn hiệu lực: hãy giữ như mật khẩu. Trang chạy trong sandbox, không có cookie hay local storage, nên ứng dụng có đăng nhập riêng thường không hoạt động. Trong trình duyệt chỉ HTTP và WebSocket được chuyển tiếp; các giao thức khác dùng `Type: TCP`. Trang tải tệp theo đường dẫn tuyệt đối như `/static/app.js` sẽ không tải được." },
        ],
      },
    ],
  },
  {
    id: "writes",
    title: "Thay đổi tài nguyên",
    blocks: [
      { p: "Mặc định k9w chỉ đọc. Các phím dưới đây hoạt động khi server cho phép ghi (`--read-only=false`); nếu không, chúng giải thích vì sao đang tắt. RBAC của Kubernetes vẫn quyết định bạn được làm gì." },
      {
        keys: [
          ["e", "Sửa YAML trong trình soạn thảo vim (mở ở chế độ normal, nhấn `i` để gõ); `:w` hoặc `ctrl-s` để áp dụng, `:wq` áp dụng rồi rời, chỉ `:q` mới rời (sẽ hỏi nếu có thay đổi); `Esc` thuộc về vim và không bao giờ rời. Áp dụng sẽ thay thế object (dòng bị xóa thì bị xóa); nếu object đã thay đổi trong lúc đó thì không ghi gì và bạn chọn tải lại hoặc so sánh"],
          ["ctrl-d", "Xoá; gõ đúng tên đối tượng để xác nhận. `Propagation` chọn số phận các đối tượng con: Background, Foreground hoặc Orphan"],
          ["space", "Đánh dấu dòng (`ctrl-space` cả đoạn, `ctrl-a` mọi dòng đang hiện, `ctrl-\\` bỏ hết); sau đó `ctrl-d`, `ctrl-k`, `s`, `r` (node: `c` `u`) tác động lên mọi dòng đã đánh dấu"],
          ["ctrl-k", "Kill pod (xoá cưỡng bức)"],
          ["s", "Scale (deployment, statefulset, replicaset); trên pod `s` vẫn là shell"],
          ["r", "Rollout restart (deployment, statefulset, daemonset)"],
          ["x", "Giải mã Secret (cần `--feature-secret-reveal`)"],
        ],
      },
      { p: "Khi bạn đã đăng nhập, mỗi thay đổi cần xác minh hai lớp (mã hoặc passkey) trong 15 phút gần nhất. Nếu chưa có, hộp thoại \"Verify it's you\" sẽ yêu cầu, rồi thao tác được thực hiện." },
      { p: "Thay đổi chưa lưu không bị mất do lỡ tay. Khi bạn rời trình sửa, hoặc mục Security, Server hay AI của bảng quản trị, mà còn sửa đổi chưa lưu, k9w sẽ hỏi trước, dù bạn rời bằng cách nào (`Esc`, một lệnh, breadcrumb, nút Back của trình duyệt, đổi cluster, đăng xuất). `<Save>` (trong trình sửa là `<Apply>`) lưu rồi đi tiếp, `<Discard>` bỏ các sửa đổi rồi đi, `<Cancel>` hoặc `Esc` ở lại. Nếu lưu không thành công, bạn vẫn ở lại. Đóng hoặc tải lại tab sẽ hiện hộp hỏi của chính trình duyệt." },
      { p: "**Nhiều đối tượng cùng lúc**: đánh dấu dòng bằng `space` như trong k9s; tiêu đề đếm số dòng. Khi đang có dấu, các phím ghi tác động lên tất cả dòng đã đánh dấu. Hộp thoại ghi số lượng và các namespace; xoá và kill bắt gõ đúng số lượng, các thao tác khác cũng vậy khi hơn 5 đối tượng hoặc có namespace hệ thống hay được bảo vệ. Mỗi đối tượng được ghi và ghi audit riêng, hộp thoại cho biết kết quả từng cái; `<Stop>` hoặc `Esc` dừng trước đối tượng tiếp theo. Drain, set image, trigger và suspend chỉ làm trên một đối tượng." },
      { tip: "Trong hộp thoại, `Enter` để xác nhận, `Esc` để huỷ. Xoá và kill chỉ bật khi tên gõ vào khớp." },
    ],
    children: [
      {
        id: "operate",
        title: "Node, rollout và CronJob",
        blocks: [
          { p: "Các phím này chỉ xuất hiện trong danh sách mà chúng tác động." },
          {
            keys: [
              ["c", "Cordon node: không lập lịch thêm pod nào lên node"],
              ["u", "Uncordon node"],
              ["r", "Drain node (trong danh sách node)"],
              ["i", "Đổi image của pod, workload hoặc CronJob"],
              ["h", "Lịch sử rollout của deployment, statefulset hoặc daemonset (chỉ đọc)"],
              ["r", "Rollback về revision đang chọn (trong lịch sử rollout)"],
              ["t", "Trigger CronJob: chạy ngay một Job từ nó"],
              ["s", "Tạm dừng (suspend) hoặc chạy lại (resume) CronJob"],
            ],
          },
          { p: "Drain hỏi các tuỳ chọn (grace period, timeout, DaemonSet, dữ liệu emptyDir, pod không có controller), rồi cho xem điều sẽ xảy ra trước khi thay đổi gì: các pod sẽ bị evict, các pod được giữ lại và các pod khiến drain dừng. `<Drain>` cordon node rồi evict từng pod; PodDisruptionBudget có thể giữ một pod lại, k9w thử lại cho đến khi hết timeout, dòng của pod cho biết lần thử thứ mấy và lý do. `<Stop>` hoặc `Esc` dừng lại. Node vẫn bị cordon cho đến khi bạn uncordon; uncordon trong lúc drain cũng dừng drain, và mỗi node chỉ có một drain chạy tại một thời điểm. Chỉ `k9w:admin` được drain node đang chạy pod thuộc namespace được bảo vệ." },
          { p: "Lịch sử rollout liệt kê các revision, mới nhất trước, kèm image và change cause. Con trỏ bắt đầu ở revision liền trước; `r` hiện các image sẽ đổi và, sau khi xác nhận, đưa pod template đó trở lại, như `kubectl rollout undo`." },
        ],
      },
      {
        id: "helm",
        title: "Helm release",
        blocks: [
          { p: "`:helm` liệt kê các release trong namespace, mỗi release ở revision mới nhất." },
          {
            keys: [
              ["r", "Lịch sử của release"],
              ["d", "Release notes"],
              ["y", "Manifest (Secret đã che)"],
              ["v", "Values (cần `--feature-secret-reveal`)"],
              ["ctrl-d", "Gỡ cài đặt (gõ tên để xác nhận)"],
            ],
          },
          { p: "Trong lịch sử, `Enter` xem values của một revision và `r` rollback về revision đó sau khi xác nhận. Trong màn hình values, `v` chuyển giữa values bạn đặt và toàn bộ values." },
        ],
      },
      {
        id: "assistant",
        title: "Trợ lý AI",
        blocks: [
          { p: "Nếu quản trị viên đã bật, `a` mở trợ lý cạnh màn hình hiện tại, và `:ai` mở toàn màn hình. Hãy hỏi chuyện gì đang sai: trợ lý đọc cụm bằng chính quyền của bạn (YAML, events, log, metrics) và chỉ hỏi lại điều cụm không trả lời được. Nó không tự thay đổi gì." },
          { p: "Dòng trên cùng cho biết nhà cung cấp nào nhận dữ liệu và bộ lọc bí mật đang bật hay tắt. Bộ lọc chỉ là cố gắng tối đa. Chip ngữ cảnh phía trên ô nhập cho biết điều gì được gửi kèm câu hỏi (namespace, resource, dòng đang chọn); `x` hoặc một cú nhấp sẽ bỏ nó." },
          {
            keys: [
              ["enter", "Gửi (`shift-enter` xuống dòng)"],
              ["1-4", "Trả lời câu hỏi bằng một lựa chọn (ô nhập trống)"],
              ["y n", "Xác nhận hoặc từ chối đề xuất (khi ô nhập không có focus)"],
              ["f", "Buộc áp dụng (force apply) sau khi xung đột field (khi ô nhập không có focus)"],
              ["ctrl-c", "Dừng câu trả lời; khi không có gì chạy thì xoá ô nhập, rồi đóng trợ lý (Esc không bao giờ đóng)"],
              ["m", "Chọn model"],
              ["z", "Panel hoặc toàn màn hình"],
              ["ctrl-l", "Hội thoại mới"],
              ["esc", "Rời ô nhập"],
              ["t", "Mở hoặc đóng chi tiết của mọi lần đọc (khi ô nhập không có focus)"],
              ["q", "Trích đoạn văn bản bạn đã bôi đen trong hội thoại (khi ô nhập không có focus); nút `Ask about this` cạnh đoạn bôi đen cũng làm việc đó"],
              ["tab", "Ô tiếp theo: khi trợ lý đứng cạnh một màn hình có các vùng riêng (bảng quản trị), Tab đi qua thanh bên, nội dung, trợ lý rồi quay vòng"],
              ["shift-tab", "Trong trợ lý: chuyển sang model tiếp theo"],
              ["/", "Lệnh gạch chéo (bên dưới)"],
            ],
          },
          { p: "Mỗi lần đọc của trợ lý là một dòng (`● read pods in default  10 rows`, có vòng xoay khi đang chạy). Nhấp vào dòng, hoặc nhấn `t` ngoài ô nhập để mở tất cả, để xem nó có thật sự chạy không, công cụ và đối tượng, kết quả và thời gian chạy; dữ liệu đã đọc không bao giờ được hiện. Câu hỏi cuối của trợ lý nằm trong một khung riêng: nếu có lựa chọn thì nhấn `1`-`4` hoặc tự gõ câu trả lời; câu hỏi thường ở cuối được làm nổi để bạn thấy trợ lý đang chờ. Máy chủ chỉ-đọc hiện một ghi chú nhỏ `read-only` cạnh tên model (rê chuột để xem cả câu)." },
          { p: "Câu trả lời được định dạng: tiêu đề, **đậm**, *nghiêng*, ~~gạch ngang~~, `<u>gạch chân</u>`, `code`, trích dẫn, đường kẻ, danh sách lồng nhau và danh sách việc (`- [x]`), bảng (bảng thật có dòng tiêu đề, căn cột và các từ trạng thái như Running hay CrashLoopBackOff có màu; bảng rộng cuộn ngay trong khung của nó) và khối code có tên ngôn ngữ ở góc (yaml, json, sh và go được tô màu). Liên kết hiện chữ và địa chỉ nhưng không bấm được, ảnh không bao giờ được tải, mọi HTML khác vẫn là chữ thường." },
          { p: "Trích dẫn: bôi đen văn bản bằng chuột trong một câu trả lời, trong tin của bạn hoặc trong chi tiết của một lần đọc, nút `Ask about this` sẽ hiện cạnh đó (`q` cũng làm được). Đoạn trích thành một chip phía trên ô nhập (nhấp để bỏ; tối đa 3) và được gửi kèm câu hỏi tiếp theo dưới dạng trích dẫn ở đầu tin, để bạn hỏi đúng về đoạn đó. Hội thoại hiện đoạn trích mờ phía trên câu hỏi." },
          { p: "Bộ nhớ: trợ lý thấy toàn bộ hội thoại ở mỗi câu hỏi, nên câu hỏi nối tiếp có thể dựa vào những gì nó đã tìm ra. Để vừa cửa sổ ngữ cảnh của model, kết quả công cụ cũ được bỏ khỏi các yêu cầu (6 kết quả mới nhất giữ nguyên; trợ lý có thể đọc lại) và khi cửa sổ đầy khoảng 75%, các lượt cũ được thay bằng một bản tóm tắt do model viết. `context 9% · 11.7k / 128k` dưới hội thoại là kích thước của yêu cầu kế tiếp so với cửa sổ của model và phần trăm tương ứng (màu vàng khi trên 75%), còn `used 86.9k in / 13k out` là một con số khác: số token đã tính trong cả phiên (mỗi lần gọi gửi lại lịch sử nên có thể vượt cửa sổ); `/compact` tóm tắt ngay và để lại dòng `context compacted: ~X to ~Y tokens`. Hội thoại hiển thị không bao giờ bị rút ngắn. Quản trị viên đặt cửa sổ theo từng model, tỷ lệ phần trăm và số kết quả giữ lại trong bảng quản trị. Hội thoại được lưu mã hoá trên server, nên sau khi khởi động lại hoặc ở một replica khác vẫn tiếp tục được; hội thoại không dùng trong 7 ngày sẽ bị xoá, và bạn giữ 10 hội thoại gần nhất. Chỉ bạn đọc được hội thoại của mình: quản trị viên chỉ thấy số lượng và dung lượng, và có thể xoá. Đăng xuất thường vẫn giữ chúng; đăng xuất khỏi mọi nơi sẽ xoá chúng. Nếu cùng hội thoại vừa thay đổi ở một tab khác, câu hỏi của bạn bị từ chối và hội thoại được tải lại; nếu hội thoại không còn, những gì bạn đã đọc vẫn ở trên màn hình và câu hỏi tiếp theo mở một hội thoại mới." },
          { p: "Nhắc tới tài nguyên: gõ `@` trong ô nhập rồi chọn loại (`pod`, `deploy`, `svc`... tìm gần đúng), sau đó chọn một đối tượng: `@deployment/w9s-test/web` thành một chip và tài nguyên đó được gửi kèm câu hỏi để trợ lý xem trước. `@pod/` liệt kê pod của namespace hiện tại, `@deploy/other/` của namespace khác. Tối đa 5 mỗi câu hỏi; trợ lý đọc bằng quyền của chính bạn và giá trị Secret vẫn bị ẩn. Ở chế độ toàn màn hình, danh sách hội thoại nằm bên trái (`Tab` chuyển sang đó, `j` `k` di chuyển, `Enter` mở, `/` lọc, mục trên cùng bắt đầu hội thoại mới)." },
          { p: "Lệnh gạch chéo: gõ `/` ở đầu ô nhập, danh sách lệnh sẽ mở phía trên (`lên` `xuống` hoặc `ctrl-p` `ctrl-n` di chuyển, `Tab` hoàn tất, `Enter` chạy, `Esc` đóng danh sách). Chúng không bao giờ được gửi cho model; `//chữ` gửi một tin bắt đầu bằng dấu gạch chéo. `/help` liệt kê các lệnh. `/model [tên]` chọn model (không có tên thì mở danh sách), `/new` bắt đầu hội thoại mới (hội thoại cũ vẫn còn cho `/history`: `Enter` mở lại, `d` xoá), `/stop` dừng câu trả lời, `/compact` tóm tắt các lượt cũ ngay (xem Bộ nhớ ở trên), `/full` và `/panel` đổi kích thước, `/keys` mở My API keys, `/context [on|off]` xem, bỏ hoặc khôi phục chip ngữ cảnh, `/ns <namespace|all>` giới hạn hội thoại trong một namespace (huy hiệu `ns:` ở dòng trên cùng; model được dặn ở yên trong đó, quyền của bạn không đổi), `/goal <chữ|clear>` ghim một mục tiêu, hiện ở một dòng trên cùng và gửi kèm mọi câu hỏi, `/copy` chép câu trả lời cuối, `/export` tải hội thoại về dạng Markdown, `/quit` (`/close`, `/q`) đóng trợ lý." },
          { p: "Độ rộng: kéo đường chia mỏng giữa màn hình và bảng trợ lý để mở rộng hoặc thu hẹp bảng; nhấp đúp để về mặc định. Độ rộng được nhớ trong trình duyệt này. Thanh bên của bảng quản trị có đường chia tương tự." },
          { p: "Khi trợ lý muốn thay đổi gì đó, nó hiện một thẻ đề xuất: dữ kiện và diff lấy từ cụm; lý do, rủi ro và cách hoàn tác nằm riêng dưới dòng \"the assistant's own words, not checked by k9w\" (lời của trợ lý, k9w không kiểm tra; khi chính k9w thấy rủi ro, rủi ro của trợ lý được ghi là \"its guess\", tức chỉ là phỏng đoán). Dòng \"caution\" là cảnh báo của k9w: thay đổi trong namespace hệ thống kube-* hoặc tăng số bản sao quá lớn, và thẻ đó phải gõ tên. Xác nhận sẽ chạy thao tác ghi bình thường (sau khi xác minh hai lớp nếu cần); xoá hoặc rollback cũng phải gõ tên. Thẻ cho thay đổi mà quyền Kubernetes của bạn không cho phép ghi \"not allowed\" và không xác nhận được. Thẻ hết hạn sau mười phút." },
          { p: "Những việc trợ lý sẽ không làm, với bất kỳ ai (kể cả quản trị viên): nó từ chối nâng quyền hay mở rộng quyền truy cập (role và binding, người dùng hoặc nhóm mới, token, yêu cầu chứng chỉ, thông tin xác thực hay mã dùng một lần của bất kỳ ai, admission webhook, pod đặc quyền hoặc truy cập máy chủ, ghim pod vào một node, tham chiếu Secret mới, danh tính đám mây, đổi mã của workload có ServiceAccount mang quyền RBAC) và từ chối tìm hay khai thác lỗ hổng; chính k9w cũng chặn các đề xuất đó trước khi thẻ xuất hiện (\"blocked by policy\"). k9w cũng từ chối các lần đọc toàn cụm nhằm dò tìm (mọi Secret của cụm, mọi binding khi bạn hỏi đường nâng quyền). Nó vẫn giải thích quyền hiện có của bạn và đọc các đối tượng RBAC của một namespace để chẩn đoán; muốn đổi quyền, hãy nhờ quản trị viên k9w hoặc tự làm bằng tay." },
          { p: "`:aikeys` mở \"Khoá API của tôi\" (cũng bằng `a` trong danh sách model `m`) khi quản trị viên cho phép dùng khoá riêng: gõ khoá vào ô ẩn rồi nhấn `Enter`; k9w lưu khoá đã mã hoá, không bao giờ hiện lại, và dùng nó cho câu hỏi của bạn với nhà cung cấp đó, tính vào giới hạn riêng của bạn. Danh sách model cho biết từng model dùng khoá `own` (của bạn) hay `shared` (dùng chung); model bị làm mờ chưa có khoá: hãy thêm khoá của bạn hoặc nhờ admin." },
        ],
      },
    ],
  },
  {
    id: "admin",
    title: "Bảng quản trị",
    blocks: [
      { p: "Admin (nhóm k9w:admin và k9w:app-admin) có bảng quản trị: `:admin` hoặc nút Admin. Thanh bên có tám mục, `1` Users, `2` Audit log, `3` Security, `4` Server, `5` AI, `6` Clusters, `7` Statistics, `8` Backup; `Tab` chuyển giữa thanh bên và nội dung, `j` `k` chọn mục trong thanh bên và `Enter` mở. `:users`, `:audit`, `:settings`, `:aiadmin`, `:stats` và `:backup` mở thẳng một mục, `:admin clusters` mở mục Clusters. Chỉ `k9w:admin` được thay đổi tài khoản hoặc nhóm có quyền cluster-admin, cấp quyền đó trong bảng quyền truy cập (`admin` hoặc `editor` trên mọi namespace hay `kube-system`, hoặc nhóm custom), tạo nhóm, đổi danh sách nhóm được phép, hoặc xuất và khôi phục bản sao lưu: với người chỉ có `k9w:app-admin`, các mục đó là chỉ đọc. Bảng quản trị giống nhau ở mọi cluster: địa chỉ của nó giữ `/c/<id>` của cluster bạn vừa rời." },
      { p: "Khi k9w chạy bên trong cụm, các mục Users, Audit log, AI, Clusters, Statistics và Backup hoạt động. Security và Server chỉ để xem, còn các công cụ quản lý nhóm cần chế độ local: cài đặt là giá trị của Helm chart, còn nhóm được khai báo ở `auth.groups` và RBAC của Kubernetes." },
    ],
    children: [
      {
        id: "users",
        title: "Users",
        blocks: [
          { p: "`a` thêm người dùng và hiện liên kết thiết lập dùng một lần (người đó tự chọn mật khẩu; hiệu lực 72 giờ), `e` sửa nhóm, `s` khoá hoặc mở khoá, `p` tạo liên kết mới để đặt mật khẩu mới, `t` đặt lại xác thực hai lớp: ứng dụng, passkey và mã khôi phục (khi mất điện thoại hoặc khoá bảo mật), `x` đăng xuất người đó khỏi mọi nơi, `Ctrl-d` xoá. Mỗi thay đổi cần xác minh hai lớp, và admin không tự sửa tài khoản của chính mình ở đây." },
          { p: "Không có thanh công cụ: bấm `?` để xem các phím (`a` thêm người dùng, `n` thêm nhóm, `m` thêm thành viên, `v` cây hoặc danh sách phẳng, `/` lọc). Chuột có các nút nhỏ trên dòng đang chọn hoặc đang trỏ chuột (với người dùng: groups, passwd, 2fa, signout, enable hoặc disable, gỡ khỏi nhóm, xoá; với nhóm: thêm thành viên, xoá; thu gọn bằng `h` `l`). Nhấp chọn dòng, nhấp đúp làm như `Enter`; hộp thoại xác nhận vẫn giữ nguyên, và dòng tài khoản của chính bạn không có nút.", },
          { p: "Ở chế độ local, mục Users là một cây: mỗi nhóm là một dòng, kèm số thành viên và quyền nhóm đó có (vai trò · cluster, hoặc vai trò · ns a,b); người dùng nằm bên dưới nhóm, ai thuộc nhiều nhóm thì hiện ở từng nhóm. `h` `l` thu gọn và mở rộng, `v` chuyển sang danh sách phẳng, `a` chọn sẵn nhóm đang trỏ tới." },
          { p: "`n` thêm nhóm: tên như team-a:dev, vai trò (view, edit, admin, cluster-admin) và phạm vi (toàn cluster hoặc một số namespace); k9w tạo sẵn RBAC binding trong Kubernetes cho nhóm. `m` thêm người dùng vào nhóm đang chọn, `-` gỡ người dùng đang chọn khỏi nhóm, `D` xoá nhóm tự tạo còn trống (gõ tên nhóm để xác nhận). Ba nhóm có sẵn k9w:viewer, k9w:editor và k9w:admin không xoá được, và mỗi người dùng luôn còn ít nhất một nhóm." },
        ],
      },
      {
        id: "audit",
        title: "Audit log",
        blocks: [
          { p: "Ai làm gì, mới nhất trước, đọc từ tệp audit. `/` tìm kiếm, `u` `c` `o` xoay vòng bộ lọc người dùng, hành động và kết quả (thanh phía trên bảng có cùng các ô chọn), `x` xoá bộ lọc, `Enter` xem đầy đủ một sự kiện, `m` tải các sự kiện cũ hơn. Trang đầu tự làm mới mỗi 5 giây khi danh sách đang ở đầu." },
          { p: "Trong cụm, dòng ghi chú phía trên bảng cho biết bạn đang xem gì. Khi chỉ có một replica và có volume (giá trị chart `audit.persistence.enabled` hoặc `persistence.enabled`) đó là tệp audit. Không có volume thì đó là 5000 sự kiện mới nhất pod giữ từ lúc khởi động. Khi có nhiều replica thì không có tệp audit: danh sách là các sự kiện gần đây của replica đã trả lời, và dòng ghi chú nêu tên replica đó. Log đầy đủ nằm ở đầu ra chuẩn của các pod; giá trị chart `audit.webhook.url` còn gửi mọi sự kiện đến kho log của bạn, và dòng ghi chú nêu tên máy chủ nhận." },
        ],
      },
      {
        id: "server",
        title: "Security và Server",
        blocks: [
          { p: "Các cờ `serve` mà admin đổi được ngay trên web. Mỗi dòng cho thấy giá trị, nguồn của nó (default, env, flag hoặc web) và dòng trợ giúp; `j` `k` chọn dòng, `Enter` hoặc `Space` sửa (công tắc thì bật tắt), `r` bỏ giá trị đặt từ web, `u` hoàn tác sửa đổi của một dòng, `s` lưu, `d` bỏ các sửa đổi. Chỉ Save và Discard có nút, ở thanh dưới cùng bên phải (như trang AI); `?` liệt kê các phím còn lại. Rời đi khi còn sửa đổi chưa lưu sẽ được hỏi trước. Khi lưu, k9w hiện bản tóm tắt, yêu cầu xác minh hai lớp rồi khởi động lại. Cài đặt mạng (listen, external-url, trusted-proxies) phải được xác nhận trong 60 giây bằng nút Confirm hoặc `Shift-c`, nếu không k9w tự quay về giá trị trước; sau khi đổi external-url, bạn đăng nhập lại ở địa chỉ mới và xác nhận ở đó." },
        ],
      },
      {
        id: "ai",
        title: "AI",
        blocks: [
          { p: "AI (`:aiadmin`, `5`): nhà cung cấp và model của trợ lý, khoá API dùng chung, ai được dùng và các giới hạn, kèm mức dùng hôm nay: một số đếm chung cho mọi replica, và trong cụm cũng như ở chế độ local thì giữ nguyên qua các lần khởi động lại. Nếu trang báo trợ lý đang tắt, hãy bật `feature-ai` ở mục Server (trong cụm, đặt giá trị Helm `ai.enabled`); trước đó trang chỉ để xem. `j` `k` di chuyển giữa các dòng (nhà cung cấp, model, nhóm, giới hạn), `Enter` sửa dòng và `Esc` quay lại, `a` thêm nhà cung cấp, `m` thêm model, `Ctrl-d` xoá nhà cung cấp, model hoặc dòng giới hạn (xoá nhà cung cấp sẽ xoá khoá dùng chung và khoá cá nhân của nó khi bạn lưu), `L` tải danh sách model của nhà cung cấp và `A` thêm mọi model trong danh sách mà chưa có, `c` kiểm tra model bằng một yêu cầu rất nhỏ, `l` và `u` thêm dòng giới hạn theo nhóm hoặc người dùng, `s` lưu, `d` bỏ các sửa đổi, `r` bỏ cấu hình trên web và quay về tệp. Các sửa đổi chỉ nằm trên trang cho đến khi bạn lưu: một lần lưu gửi toàn bộ cấu hình, yêu cầu xác minh hai lớp và có hiệu lực ngay, không khởi động lại. Khoá dùng chung được gõ bằng `w`, gửi lên máy chủ ngay và không bao giờ hiện lại; `W` xoá nó. Cấu hình đã lưu thay hoàn toàn tệp `--ai-config`. Giới hạn 0 hoặc để trống nghĩa là không giới hạn. Rời đi khi còn sửa đổi chưa lưu sẽ được hỏi trước." },
        ],
      },
      {
        id: "clusters",
        title: "Clusters",
        blocks: [
          { p: "Clusters (`:admin clusters`, `6`): cluster k9w đang chạy (`default`, đánh dấu primary, ở đầu danh sách) và các cluster từ xa bạn thêm vào. Kubeconfig và context mà k9w đang dùng được sửa ở dòng `default` (`e`): lưu sẽ khởi động lại k9w và phải được xác nhận trong 60 giây, như cài đặt mạng, nếu không k9w quay về giá trị cũ; trong cụm, dòng này chỉ cho biết k9w dùng service account của nó. k9w kết nối thẳng tới từng cluster và, như với cluster của chính nó, hành động nhân danh người dùng đang đăng nhập (impersonate người dùng riêng của k9w `k9w:install:<name>` với các nhóm mà bảng quyền truy cập cho, và ghi tên tài khoản trong extra `k9w.io/user`), nên RBAC của từng cluster quyết định; thông tin xác thực bạn đưa cần quyền `impersonate` trên người dùng đó, trên `userextras/k9w.io/user` và trên các nhóm ở đó, và bước kiểm tra cho biết có hay không, đồng thời cảnh báo khi chúng impersonate được bất kỳ người dùng nào. Bảng có ID, NAME, SERVER, AUTH, STATUS, VERSION, NODES (sẵn sàng/tổng), CPU, MEM, LATENCY, ACCESS (các mục của bảng quyền truy cập; `admins only` khi bảng trống), RBAC (`out of date` khi manifest đã đổi sau lần áp dụng gần nhất), UPDATED và LAST ERROR. k9w kiểm tra từng cluster mỗi phút một lần (chờ lâu hơn khi cluster đang hỏng) và bảng tự cập nhật theo; chọn một dòng để đọc đầy đủ lỗi gần nhất phía trên bảng. Cluster ngừng hoặc hoạt động lại được ghi vào nhật ký kiểm toán (`cluster_down`, `cluster_up`). Nút `add cluster (a)` phía trên bảng, hoặc phím `a`, thêm cluster (nút bị tắt kèm lý do khi k9w không có nơi lưu cluster); `e` sửa, `x` mở bảng quyền truy cập, `t` kiểm tra kết nối (cả cluster primary), `m` đặt cho cluster một nhãn ngắn và một màu, hiện trên tiêu đề khi đang mở cluster đó (để production không giống cluster thử nghiệm), `y` hiện RBAC YAML, `Ctrl-d` xoá (gõ id), `Enter` mở, `r` đọc lại danh sách, và `?` hiện mọi phím." },
          { p: "Biểu mẫu gồm id (thành `/c/<id>/` trong địa chỉ), tên, và thông tin xác thực theo một trong ba cách: dán kubeconfig rồi chọn context từ danh sách (chỉ cluster và user của context đó được dùng; plugin `exec` và `auth-provider`, đường dẫn tệp và `proxy-url` bị từ chối), token kèm URL máy chủ và CA, hoặc chứng chỉ khách và khoá kèm URL máy chủ và CA. Khi sửa, các ô thông tin xác thực để trống nghĩa là giữ nguyên giá trị đã lưu; thông tin xác thực không bao giờ hiện lại. `Test` kiểm tra kết nối mà không lưu. `Save` kiểm tra trước: nếu cluster không trả lời, bạn thấy lý do và có thể `Save anyway`. `insecure` chấp nhận máy chủ http:// hoặc bỏ qua kiểm tra TLS: chỉ dùng cho cluster thử nghiệm. Mỗi thay đổi cần xác minh hai lớp. Nếu trang báo chỉ đọc, k9w không có nơi lưu các cluster (lý do được hiện ra)." },
          { p: "Ai được dùng một cluster do bảng quyền truy cập của nó quyết định (`x` trên dòng; cluster primary cũng có): mỗi mục là một người dùng hoặc một nhóm, một vai trò (`viewer`, `editor` hoặc `admin`) và hoặc mọi namespace hoặc một danh sách namespace, nên một nhóm có thể là editor ở `team-a` và viewer ở nơi khác. `k9w:admin` là admin trên mọi namespace trừ khi dòng của nó (dòng đầu tiên) được đổi ở cluster đó, ví dụ thành `viewer` trên production; `k9w:app-admin` dùng được bảng quản trị nhưng tự nó không có quyền Kubernetes nào. Dòng mới chưa có namespace nào (`none`) cho tới khi bạn gõ namespace hoặc bấm `none` để đổi thành `all`, và hộp thoại cảnh báo dòng áp dụng cho mọi namespace, vì như vậy gồm cả `kube-system`. Ai không có tên trong bảng thì không thấy cluster, và API của cluster trả 403. Lưu cần xác minh hai lớp. k9w chỉ gửi cho cluster các nhóm mà bảng cho (`k9w:viewer`, `k9w:editor`, `k9w:admin`, hoặc `k9w:ns:<namespace>:<role>`), và RBAC của cluster thực thi chúng, nên các binding phải tồn tại: khi một thay đổi làm manifest RBAC khác với bản đã áp dụng, dòng hiện `out of date`, và `y` hiện manifest cùng lệnh `kubectl apply -f` và nút `Applied`. Người dùng bị giới hạn trong vài namespace chỉ thấy các namespace đó trong bộ chọn, và tiêu đề hiện vai trò của họ. Trong Users, dòng dưới bảng cho biết người dùng hoặc nhóm đang chọn dùng được những cluster nào. `y` (hoặc `RBAC YAML` trong hộp thoại Add) mở manifest cần áp dụng lên cluster bằng quyền quản trị của nó: một ServiceAccount, một ClusterRole cho phép impersonate người dùng duy nhất của k9w (`k9w:install:<name>`, tài khoản nằm trong extra `k9w.io/user`) và các nhóm của bảng và đọc node cùng số liệu node cho bộ giám sát, kèm các binding của bảng. Sao chép hoặc tải về. RBAC của từng cluster vẫn quyết định người dùng được làm gì. k9w từ chối kết nối tới các địa chỉ làm lộ mạng nội bộ của nó (địa chỉ metadata đám mây 169.254.169.254, loopback, API server của chính k9w): thông báo ghi `SSRF protection`, và người vận hành có thể cho phép dải địa chỉ bằng `--cluster-allow-cidrs` (hoặc chặn mọi dải private bằng `--cluster-deny-cidrs private`). URL server chỉ gồm `https://host:port`, không có path. k9w cũng từ chối chính cluster nó đang chạy khi được thêm dưới tên khác, nhận ra qua chứng chỉ của API server; nếu không phân biệt được thì cluster bị từ chối. Kiểm tra, thêm và sửa cần xác minh hai lớp và bị giới hạn 5 lần mỗi phút cho mỗi admin. Khi bạn xoá một cluster, ai đang mở nó sẽ thấy `Unknown cluster`. `k9w cluster list|add|delete|test|access` làm điều tương tự từ dòng lệnh." },
        ],
      },
      {
        id: "stats",
        title: "Statistics",
        blocks: [
          { p: "Statistics (`:stats`, `7`): biểu đồ về những gì mọi người đã làm với k9w trong 24 giờ (`d`), 7 ngày (`w`) hoặc 30 ngày (`m`) gần nhất, theo giờ UTC. Các ô ở trên cho biết số câu hỏi gửi trợ lý, token vào và ra, chi phí ước tính, thời gian một lượt p95, tỉ lệ lỗi (lượt thất bại), số lần đăng nhập và số phiên đang hoạt động. Bên dưới là biểu đồ của trợ lý (token và câu hỏi theo thời gian, người dùng và model nhiều nhất, thời gian một lượt p50 và p95, các lượt kết thúc ra sao, lời gọi công cụ, đề xuất được xác nhận, từ chối, hết hạn hoặc thất bại) và của hệ thống (đăng nhập, phiên hoạt động, hành động được kiểm toán như sửa, xoá, scale, restart, exec, xem secret và rollback, cùng các yêu cầu bị từ chối). Rê chuột lên một cột để đọc số chính xác." },
          { p: "Chi phí chỉ là ước tính: nhập giá bằng USD cho 1 triệu token vào và 1 triệu token ra trên từng model trong mục AI (`5`); model chưa có giá không được tính và ô chi phí sẽ nói rõ. k9w chỉ giữ số đếm, thời lượng, tên người dùng, tên model, tên công cụ và loại hành động, không bao giờ giữ nội dung tin nhắn, tên đối tượng hay secret. Dữ liệu được giữ 90 ngày và không mất khi khởi động lại: trong cụm nằm ở Secret `k9w-stats`, là một bộ số liệu tổng chung cho mọi replica (số một replica đã đếm sẽ hiện ra sau khoảng 30 giây), còn ở chế độ local nằm trong `stats.json` cạnh tệp audit. Không có cả hai thì chúng nằm trong bộ nhớ và trang sẽ báo là mất khi k9w khởi động lại." },
          { keys: [["d w m", "24 giờ, 7 ngày, 30 ngày"], ["r", "Đọc lại số liệu"], ["j k", "Cuộn"], ["Esc", "Quay lại"]] },
        ],
      },
      {
        id: "backup",
        title: "Backup",
        blocks: [
          { p: "Backup (`:backup`, `8`) lưu toàn bộ trạng thái của k9w (tài khoản, khoá, cài đặt của trợ lý, các cluster từ xa, thống kê) vào một tệp được mã hoá bằng passphrase, và khôi phục lại từ tệp đó. Cả hai đều yêu cầu xác minh hai lớp. Xuất (`e`): nhập hai lần một passphrase dài ít nhất 16 ký tự (trong đó 6 ký tự khác nhau) và cất nó ở nơi an toàn, tách khỏi tệp; k9w không bao giờ lưu passphrase, và thiếu nó thì không mở được tệp. Hội thoại AI đã lưu chỉ được đưa vào khi bạn đánh dấu \"Include stored AI conversations\": khi đó ai giữ tệp và passphrase sẽ đọc được hội thoại của mọi người dùng. Khôi phục một bản sao lưu không có hội thoại sẽ xoá các hội thoại đang lưu ở đây, và bản xem trước sẽ nói rõ điều đó. Nhập (`i`): chọn tệp và nhập passphrase của nó; bản xem trước cho biết những gì sẽ thay đổi, lúc này chưa có gì được ghi. Một cảnh báo màu đỏ cho biết khi bản sao lưu không do chính bản cài đặt này tạo ra: chỉ khôi phục tệp bạn tin cậy." },
          { p: "Khôi phục sẽ thay thế mọi thứ và đăng xuất tất cả mọi người, kể cả bạn. Gõ tên namespace (`restore` ở chế độ local) và xác minh lại; trạng thái hiện tại được tải về trước dưới dạng bản sao lưu an toàn (cùng passphrase), sau đó các máy chủ tạm dừng vài giây và trang đưa bạn tới màn hình đăng nhập. Hãy giữ bản sao lưu an toàn cho tới khi đã kiểm tra kết quả. Tệp lớn hơn 64 MiB, hoặc bản sao lưu an toàn bị hỏng, cần dùng dòng lệnh (`k9w restore`). Thống kê quay về theo bản sao lưu; số token AI đã dùng hôm nay vẫn được tính." },
          { p: "Hội thoại được giữ 7 ngày không dùng, mỗi tài khoản 10 hội thoại, và chỉ chủ của chúng đọc được; vì vậy bản sao lưu có kèm chúng chứa cả những gì mọi người đã hỏi lẫn dữ liệu cluster mà trợ lý đã đọc cho họ. Bản sao lưu cũng khôi phục được sang một bản cài đặt khác, trong cụm hoặc ở chế độ local. Nếu external URL khác, passkey không dùng được ở đó (mọi người đăng nhập bằng mã TOTP hoặc mã khôi phục rồi thêm lại passkey); bản xem trước cũng thử kết nối tới các cluster từ xa của bản sao lưu. Giá trị Helm và cài đặt của console local chỉ được hiển thị, không bao giờ được áp dụng." },
          { p: "Khôi phục tác động đến phiên như sau: mọi người bị đăng xuất, kể cả bạn, dù khoá không đổi. Trong khoảng 15 giây các máy chủ trả lời `restore in progress`, còn shell, luồng log, port forward và câu trả lời của trợ lý đang chạy đều bị ngắt. Tài khoản, cluster và hội thoại là của bản sao lưu: tài khoản tạo sau đó sẽ mất, tài khoản đã xoá sau đó sẽ quay lại, nên hãy đổi các thông tin xác thực đã bị thu hồi từ lúc đó." },
          { p: "Bên dưới là mục **Object storage**: các bản sao lưu theo lịch lên kho lưu trữ tương thích S3 (khi đã bật; nếu chưa, mục này chỉ cách bật). Mục cho biết nơi lưu, lịch và lần chạy kế tiếp, các khoá công khai age dùng để mã hoá, lần chạy gần nhất cùng cảnh báo nếu có, và danh sách bản sao lưu trong bucket. `n` tạo ngay một bản sao lưu (có thể cần xác minh hai lớp); `j` `k` di chuyển trong danh sách và `r` đọc lại. `Enter` khôi phục từ bản dưới con trỏ: dán khoá bí mật age của bản đó (máy chủ giải mã bằng khoá này, hiện cùng bản xem trước như khi nhập, và không bao giờ lưu khoá), gõ tên namespace và, nếu được hỏi, xác minh lại. Bản sao lưu an toàn của trạng thái hiện tại được ghi lên bucket (mã hoá cho khoá đó và các người nhận đã cấu hình), không tải về trình duyệt. Sau đó mọi người bị đăng xuất, như khi nhập tệp. Để bật tính năng này, quản trị viên đặt các giá trị Helm `backup.objectStorage.*` (docs/deploy.md): bucket, thông tin xác thực và các khoá công khai age (`age1…`). Khoá bí mật tương ứng (`AGE-SECRET-KEY-1…`) ở lại với bạn, bên ngoài cụm: k9w không đọc được chính các bản sao lưu của mình, và thiếu khoá bí mật thì không mở được bản nào. Hãy giữ hai khoá, ở hai nơi." },
          { keys: [["e", "Xuất bản sao lưu"], ["i", "Nhập bản sao lưu và khôi phục"], ["n", "Tạo ngay một bản sao lưu lên object storage"], ["j k", "Di chuyển trong các bản sao lưu của bucket"], ["Enter", "Khôi phục từ bản dưới con trỏ"], ["r", "Đọc lại bucket"], ["Esc", "Đóng hộp thoại, quay lại"]] },
        ],
      },
    ],
  },
  {
    id: "themes",
    title: "Giao diện",
    blocks: [
      { p: "`:theme` mở bộ chọn: `j` `k` xem trước giao diện trên toàn trang, `/` lọc danh sách theo tên, `Enter` để giữ, `Esc` để quay lại. `a` đặt giao diện đang chọn làm giao diện mà chế độ Auto dùng cho nền sáng hoặc tối." },
      { p: "`:theme dracula` đặt giao diện trực tiếp (tên tự gợi ý). `:theme auto` theo chế độ sáng/tối của hệ điều hành; đây là mặc định." },
    ],
  },
  {
    id: "faq",
    title: "Câu hỏi thường gặp",
    blocks: [
      { p: "Vì sao `Esc` báo không có gì để quay lại? Màn hình được mở bằng `:`, phím namespace hoặc URL, nên bắt đầu một chồng mới. Dùng nút Back của trình duyệt, hoặc mở màn hình khác bằng `:`." },
      { p: "Thoát thế nào? Đóng tab trình duyệt; `:q` chỉ nhắc điều đó. Để kết thúc phiên, dùng `:logout`." },
      { p: "k9w chạy nhiều replica thì có khác gì không? Hầu như không: đăng nhập, đăng xuất, khoá tài khoản, passkey, port forward, thống kê và hạn mức token mỗi ngày của trợ lý đều có tác dụng trên mọi replica, trong vòng vài giây. Hội thoại với trợ lý được lưu lại, nên replica nào cũng tiếp tục được; chỉ câu trả lời đang được viết dở mới mất nếu replica của nó dừng." },
      { p: "Có đổi cụm bằng `:ctx` được không? Được, giữa các cụm admin đã thêm (bảng quản trị, Clusters) mà nhóm của bạn được dùng; `:ctx` liệt kê, `:ctx <id>` chuyển. Mỗi tab trình duyệt có thể xem một cụm khác nhau." },
      { p: "Vì sao header thiếu một phím? Server đã tắt tính năng đó (chỉ đọc, không shell, không reveal), hoặc tài nguyên không hỗ trợ. `?` vẫn liệt kê phím đó kèm ghi chú bị tắt trên server này." },
      { p: "Vì sao dùng `w` thay vì `ctrl-w` cho wide? Trình duyệt dùng `ctrl-w` để đóng tab." },
      { p: "Đây là phiên bản nào, mã nguồn ở đâu? `:about` hiện phiên bản, giấy phép và kho mã (https://github.com/QuanBlue/k9w); nhấn `s` ở đó để mở và gắn sao." },
      { p: "Biểu đồ CPU và MEM hiện `n/a`? Cụm chưa cài metrics-server, hoặc bạn không có quyền đọc số liệu của node." },
    ],
  },
];

/** The section ids of the subsections of a list of sections, parents first (depth-first). */
export function flatten(secs: Section[]): Section[] {
  return secs.flatMap((s) => [s, ...(s.children ?? [])]);
}

export const GUIDE: Record<Lang, Section[]> = { en, vi };

/** Splits text on backticks: odd parts are keys or commands. */
export function inline(text: string): { code: boolean; text: string }[] {
  return text
    .split("`")
    .map((t, i) => ({ code: i % 2 === 1, text: t }))
    .filter((p) => p.text !== "");
}

const LANG_KEY = "k9w.guide.lang";

/** The saved language, else the browser's (Vietnamese when it prefers it), else English. */
export function guideLang(store: Pick<Storage, "getItem"> | null = safeStorage(), langs: readonly string[] = browserLangs()): Lang {
  const saved = store?.getItem(LANG_KEY);
  if (saved === "en" || saved === "vi") return saved;
  return langs.some((l) => l.toLowerCase().startsWith("vi")) ? "vi" : "en";
}

export function saveGuideLang(l: Lang, store: Pick<Storage, "setItem"> | null = safeStorage()): void {
  try {
    store?.setItem(LANG_KEY, l);
  } catch {
    // private mode or storage full: the choice lasts for this page only
  }
}

function safeStorage(): Storage | null {
  try {
    return typeof localStorage === "undefined" ? null : localStorage;
  } catch {
    return null;
  }
}

function browserLangs(): readonly string[] {
  if (typeof navigator === "undefined") return [];
  return navigator.languages?.length ? navigator.languages : [navigator.language ?? ""];
}
