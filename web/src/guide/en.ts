// The user guide (English only). content.test.ts checks its shape, links and tags.
// `x` renders as a key or command, [[id]] as a link to that section. `need` (need.ts) hides a
// section, block or row from a reader who lacks the role or whose server has the feature off.
import { CLUSTER_COLUMNS, CLUSTER_TERMS, USER_COLUMNS } from "../glossary";
import type { Section } from "./content";

export const en: Section[] = [
  {
    id: "start",
    title: "Getting started",
    summary: "k9w is k9s in a browser tab: your clusters, driven by the keyboard.",
    blocks: [
      { h: "The screen, from top to bottom" },
      {
        table: [
          ["Header", "Cluster, user, version, the keys of this view, CPU and memory, cluster health"],
          ["Frame", "The current view; its title gives resource, namespace and row count: `Pods(default)[12]`"],
          ["Breadcrumbs", "Where you are, e.g. `<deployments> <pods>`; click one to go back"],
          ["Status line", "Messages, errors and the connection state"],
        ],
      },
      { h: "Your first minute" },
      { text: "k9w opens on the cluster overview ([[health]]): what needs attention, your namespaces, the nodes and the recent warnings. Start there." },
      {
        keys: [
          ["1-4 Tab", "Open a card of the overview in full (attention, namespaces, cluster, events); Tab focuses the next. A click only focuses a card; a double click opens it"],
          ["j k", "Move the cursor down and up"],
          ["Enter", "Open the focused card; in a card's detail, the row under the cursor: the failing pod in its list, a namespace's pods"],
          [":pods", "Open the pod list (type `:` then `pods`, then `Enter`)"],
          ["Esc", "Go back one level"],
          ["?", "The keys of the view you are in"],
          [":guide", "This guide"],
        ],
      },
      { tip: "Lost? Press `?`: it always matches the view you are in. In this guide, `/` searches every section you can read; `n` / `N` or the arrows beside the counter go to the next / previous match." },
    ],
    children: [
      {
        id: "tasks",
        title: "Common tasks",
        summary: "A view is a list of one kind of object: open it with `:`, move to a row, press one letter.",
        blocks: [
          {
            keys: [
              [":pods all", "Every pod you may see, in all namespaces"],
              ["/ crash", "Keep the rows that mention `crash`"],
              ["d", "Why is it failing? Describe the row, with its events"],
              ["l p", "Its logs, or the logs of the instance that crashed"],
              ["s", "A shell in the pod", "exec"],
              ["shift-d", "Debug a distroless or crashing pod ([[debug]])", "debug"],
              ["shift-x", "What belongs to it ([[related]])"],
              ["shift-j", "Who owns it: pod, ReplicaSet, Deployment"],
              ["!", "Is the cluster healthy? ([[health]])"],
              [":can-i", "What am I allowed to do here?"],
              ["shift-b", "Keep this view as a bookmark"],
              ["a", "Ask the assistant ([[assistant]])", "ai"],
            ],
          },
          { h: "Coming from k9s?" },
          {
            list: [
              "`w` shows wide columns, not `ctrl-w` (browsers close the tab with it).",
              "`:q` does not quit: close the tab.",
              "`:ctx` switches between the clusters your administrator added.",
            ],
          },
          { list: ["`ctrl-a` marks every row shown."], need: "write" },
          { list: ["`ctrl-shift-x` leaves a shell running in its tab; `alt-w` closes it."], need: "exec" },
          { list: ["`shift-f` makes a link, not a local port."], need: "pf" },
        ],
      },
      {
        id: "account",
        title: "Signing in",
        summary: "A user name, a password and a second factor: an authenticator code or a passkey.",
        need: "login",
        blocks: [
          { h: "How to set up a new account" },
          {
            steps: [
              "Open the enrollment link your administrator sent you. It works once, for 72 hours.",
              "Choose your password: at least 12 characters, not common or simple, without your user name.",
              "Set up the second factor: an authenticator app, or a passkey (fingerprint, face, screen lock, security key).",
              "Save the recovery codes: each signs you in once if you lose the phone or the key.",
            ],
          },
          { tip: "Started the set-up again, in a second tab or after a reload? The authenticator secret stays the same until you finish, so a code your app already shows works." },
          { warn: "A link that says it was already used, though you did not use it: tell your administrator." },
          {
            keys: [
              [":profile [section]", "Your profile page: overview, security, chat apps, preferences and activity (also `:me`; [[profile]])"],
              [":activity", "Your recent sign-ins, security events and changes (Profile › Activity)"],
              [":logout", "Sign out of this session (also the `logout` button in the header)"],
              [":logout-all", "Sign out everywhere; also deletes your stored assistant conversations"],
              [":passwd", "Change your password; every session ends"],
              [":passkeys", "My passkeys ([[security]])", "passkeys"],
              [":sessions", "Where you are signed in"],
              [":telegram", "Pair or unpair your personal Telegram or Mattermost-compatible account (also `:tg`, `:chat`)"],
            ],
          },
          { text: "k9w acts as you towards Kubernetes: you see and change only what your RBAC allows. A 403 means Kubernetes refused. A password reset sends you a new link." },
        ],
      },
      {
        id: "profile",
        title: "Your profile",
        summary: "Account overview, security factors, chat app pairing, personal preferences, AI settings, activity and statistics.",
        blocks: [
          {
            text: "Open your profile with `:profile` (`:me`) or by clicking your username in the header. Every role can use it; dev mode shows Preferences only.",
          },
          {
            keys: [
              ["1-7", "Jump to a section: 1 Overview, 2 Security, 3 Chat apps, 4 Preferences, 5 AI, 6 Activity, 7 Statistics", "login"],
              ["Tab", "Move between the sidebar and the blocks of the section (`shift-Tab` goes back)"],
              ["j k", "In the sidebar: previous or next section; in lists: move selection"],
              ["Esc", "Leave the profile page and go back"],
            ],
          },
          { h: "Overview and security checklist", need: "login" },
          {
            need: "login",
            list: [
              "Shows your username, groups, active session count and your role on every cluster you can reach.",
              "The security checklist highlights whether you have at least two usable factors, at least 3 recovery codes left, healthy passkeys, Telegram paired (a suggestion when available) and more than one active session (information).",
              "Each checklist item links straight to the section or block where you can act on it.",
            ],
          },
          { h: "Security", need: "login" },
          {
            need: "login",
            list: [
              "Change your password, add, move to a new device or remove your authenticator app, make fresh recovery codes, manage passkeys and end other sessions.",
              "Moving or removing an authenticator app, or deleting a passkey, ends your other sessions and refreshes this one. Adding an authenticator app or making new recovery codes keeps your sessions open.",
              "You cannot remove your last usable second factor. If you lose every factor and recovery code, ask an administrator to reset two-factor sign-in.",
            ],
          },
          { h: "Chat apps", need: "login" },
          {
            need: "login",
            list: [
              "Pair your own Telegram account (`/pair <code>` to the bot) and/or Mattermost-compatible account (`pair <code>` in a direct message to the bot) with a one-time code from this page.",
              "Once paired, the bot writes to your paired private chats when someone signs in from a new browser, when your password or second factors change, when sign-in is locked, and when an administrator changes your account. After you change your password or a factor, the next sign-in on each browser counts as new once.",
              "These messages are on by default. Turning them off asks for your second factor, and the bot sends one last message. `<Send a test message>` checks that they arrive.",
            ],
          },
          { h: "Preferences" },
          {
            list: [
              "Changes apply immediately (no Save button) and sync with your account across browsers when signed in.",
              "Display timezone: personal choice wins over the server default, which wins over the browser. Picking Browser local follows this device even when the server sets a timezone.",
              "Start page: choose Overview, Pulses, a bookmark or the last page you viewed. Applied only at `/`; deep links and bookmarks are never overridden.",
              "Reset to defaults clears your synced preferences (theme, timezone, start page, line wrap, Vim keybindings, panel widths, default AI model and answer language) after confirmation.",
            ],
          },
          { h: "AI preferences", need: ["login", "ai"] },
          {
            need: ["login", "ai"],
            list: [
              "Choose your default model (`k9w.ai.model`) and answer language (`k9w.ai.language`). The web assistant and chat apps default to Same as the question. You can choose English, Vietnamese or about 90 other common languages by typing to filter the list. Kubernetes terms stay in English.",
              "When at least one provider accepts personal API keys (`allowUserKeys`), `<Manage API keys>` opens `:aikeys`.",
              "See how many saved conversations you have and delete all of them with confirmation.",
            ],
          },
          { h: "Activity", need: "login" },
          {
            need: "login",
            list: [
              "Open with `:activity` or section 6 to review your recent sign-ins, security events and changes, filter them client-side (All, Sign-in & security, Changes) and load older pages.",
              "Events performed on your account by another user (such as an administrator) show their name without their IP address.",
              "For accounts with two-factor sign-in, passing the password step is shown separately from a completed sign-in.",
            ],
          },
          { h: "Statistics", need: "login" },
          {
            need: "login",
            list: [
              "Open with `:profile stats` or section 7 to see your own counts over 24 hours (`d`), 7 days (`w`) or 30 days (`m`), with `r` to refresh.",
              "Shows your own sign-ins (ok and failed), writes and changes by kind, Secret reveals, shells/exec, port forwards, AI questions and activity charts. Counts never include other users.",
            ],
          },
        ],
      },
      {
        id: "security",
        title: "Passkeys, sessions and lockout",
        summary: "How long you stay signed in, when k9w asks again, and what to do when it makes you wait.",
        need: "login",
        blocks: [
          { h: "Sessions" },
          {
            list: [
              "A session ends after 30 minutes without activity and after 12 hours at most (an administrator can change the idle time).",
              "The header counts down and warns 10 minutes before; after signing in you return to the same page.",
              "In `:sessions` (Profile › Security), `j` `k` choose a session and `d` or `ctrl-d` ends it.",
            ],
          },
          { h: "Authenticator app and recovery codes" },
          {
            list: [
              "In Profile › Security (`:profile security`) you can set up an authenticator app on a passkey-only account, move it to a new device or remove it while another usable factor remains.",
              "Each change needs a recent two-factor verification (within 5 minutes). Moving or removing the authenticator app ends your other sessions.",
              "Make new recovery codes generates 10 fresh codes immediately, invalidating any unused older ones while keeping your sessions open.",
            ],
          },
          { h: "Two-factor again (step-up)" },
          { text: "A change, a shell, a Secret reveal or a port forward needs a code or passkey from the last 15 minutes; account and administration changes, 5 minutes. A \"Verify it's you\" dialog asks, then runs the action." },
          { h: "Passkeys", need: "passkeys" },
          {
            keys: [
              ["a", "In `:passkeys`: add one (name it after the device); at most 10"],
              ["r", "Rename"],
              ["d ctrl-d", "Delete; your other sessions end"],
            ],
            need: "passkeys",
          },
          {
            need: "passkeys",
            list: [
              "A passkey must verify you (PIN, fingerprint or face) to be added or to confirm an action.",
              "It needs HTTPS at a host name, or `localhost`, and works only at the name it was made for. At an IP address use the authenticator app.",
              "A passkey whose use counter goes backwards may be copied: it is disabled and your sessions end.",
              "You can add, move or remove an authenticator app, manage passkeys and make new recovery codes in Profile › Security (`:profile security`). You cannot remove your last usable second factor.",
            ],
          },
          { tip: "Add a second passkey or keep the app: a recovery code signs you in but cannot confirm changes.", need: "passkeys" },
          { h: "Locked out" },
          {
            list: [
              "Wrong passwords or codes make you wait: 1 minute after the third, 5 after the fourth, then 30. Signing in ends the wait.",
              "The wait is per account and address, so guessing from elsewhere does not lock you out.",
              "A browser you signed in with both steps is remembered for 90 days, also while your account is under attack.",
              "After signing in you are told how many attempts failed. An administrator clears waits with `u` ([[users]]).",
            ],
          },
          { tip: "Lost the second factor and the recovery codes? Ask for a two-factor reset." },
        ],
      },
    ],
  },
  {
    id: "move",
    title: "Moving around",
    summary: "The keys that work in every view.",
    blocks: [
      {
        keys: [
          ["j ↓ / k ↑", "Down / up"],
          ["g Home / G End", "Top / bottom"],
          ["ctrl-f pgdn / ctrl-b pgup", "Page down / up"],
          ["Enter", "Drill down or open"],
          ["Esc", "Close what is on top, else go back one level"],
          [":", "Command bar ([[commands]])"],
          ["/", "Filter or search"],
          ["?", "Help for this view"],
        ],
      },
      { h: "What Esc closes, in order" },
      {
        steps: [
          "The help, a dialog, the command bar or the filter box.",
          "An active filter or search, then the marked rows.",
          "One level of the breadcrumbs.",
        ],
      },
      { text: "A view opened with `:`, a namespace key `0`-`9` or a typed URL starts a new stack, as in k9s: `Esc` has nowhere to go, but the browser's Back button works. The mouse works too: click selects, double-click opens, the wheel moves the cursor." },
      { tip: "Keys do not fire while you type in a field, the terminal or the YAML editor. `Esc` leaves the field." },
      { tip: "Keys typed while a dialog is still loading are kept for it: text and the first `Enter` go into its field, `Esc` cancels." },
      { tip: "A dropdown in a form opens with `Enter`, `Space` or `↓`: `j`/`k` or the arrows move, `Enter` picks, a letter jumps, `/` filters a long list. `Esc` closes the list first, then the dialog." },
    ],
    children: [
      {
        id: "commands",
        title: "The command bar",
        summary: "Press `:`, type, press `Enter`. `Tab` or `→` accepts the grey suggestion, `↑` `↓` cycle.",
        blocks: [
          { h: "Resources and views" },
          {
            keys: [
              [":<resource>", "Open a list: `:pods`, `:svc`, `:deploy`, `:no`, `:cm`, any custom resource"],
              [":<resource> <ns>", "In namespace `<ns>`; `all` or `-A` for every namespace"],
              [":ns", "The namespaces list"],
              [":ns <name>", "Switch namespace, same resource"],
              [":ctx", "Cluster picker ([[multicluster]])"],
              [":ctx <id>", "Switch to that cluster"],
              [":helm", "Helm releases ([[helm]])", "admin"],
              [":pf", "Your port forwards ([[portforward]])", "pf"],
              [":rightsizing [ns|all]", "Requests and limits against real use, also `:rsz` ([[rightsizing]])", "rightsizing"],
              [":traffic [ns|all]", "Service traffic map: callers, callees, failure rates and graph, also `:tm` ([[traffic]])", "trafficmap"],
              [":pulses [ns|all]", "Dashboard of the cluster ([[health]])"],
              [":bm", "Your bookmarks ([[filters]])"],
              [":rbac", "ClusterRoles; `:rbac <clusterrole>` or `:rbac <ns>/<role>` shows its rules"],
              [":xray <res> [ns|all]", "XRay tree of pods, workloads, jobs, cronjobs or services"],
              [":can-i [ns]", "What you may do ([[related]])"],
            ],
          },
          { h: "App and account" },
          {
            keys: [
              [":profile [section]", "Your profile page (also `:me`; [[profile]])"],
              [":activity", "Your recent account activity (Profile › Activity)", "login"],
              [":theme", "Theme picker ([[themes]])"],
              [":help", "Help overlay"],
              [":guide", "This guide"],
              [":about", "Version, license and repository"],
              [":logout", "Sign out; `:logout-all` signs out everywhere", "login"],
              [":sessions", "Where you are signed in", "login"],
              [":passwd", "Change your password", "login"],
              [":passkeys", "My passkeys", "passkeys"],
              [":telegram", "Chat app pairing (Telegram and Mattermost-compatible; also `:tg`, `:chat`)", "login"],
              [":ai", "The assistant, full screen", "ai"],
              [":aikeys", "My API keys for the assistant", "ai"],
              [":q", "Only says to close the tab"],
            ],
          },
          { h: "Administration", need: "cluster-admin" },
          {
            need: "cluster-admin",
            keys: [
              [":admin", "Admin console ([[admin]]); `:admin <section>` opens one section"],
              [":users", "Users"],
              [":audit", "Audit log"],
              [":settings", "Security", "super-admin"],
              [":aiadmin", "AI", "super-admin"],
              [":stats", "Statistics"],
              [":backup", "Backup", "super-admin"],
            ],
          },
          { text: "A resource can be typed as its plural (`deployments`), kind (`deployment`), short name (`deploy`) or `resource.group` when two groups share a name." },
          { tip: "The address bar follows the view, so you can bookmark it or send it to a colleague." },
        ],
      },
      {
        id: "multicluster",
        title: "Several clusters",
        summary: "`:ctx` is the k9s contexts view, for the clusters your administrator added.",
        blocks: [
          { h: "How to switch" },
          {
            steps: [
              "Press `:` and type `ctx`, or click the `⇄` button next to the cluster name in the header.",
              "Move with `j` `k`; `/` filters. Each row shows status and version.",
              "Press `Enter` to switch, `Esc` to close. `:ctx prod` switches straight away. The new cluster opens on its overview.",
            ],
          },
          {
            list: [
              "The cluster is part of the address (`/c/<id>/...`): each tab can show another, and bookmarks keep it.",
              "A short label in a colour, if your administrator set one, tells production from a lab: in the header, the picker and `:about`. `/` in the picker also matches the label.",
              "Your role can differ between clusters and namespaces; a cluster you are not given is not listed.",
              "The namespace keys `2`-`9` are kept per cluster: each cluster has its own recent namespaces.",
            ],
          },
        ],
      },
      {
        id: "health",
        title: "Overview, Pulses and cluster health",
        summary: "The page k9w opens on, a dashboard of every kind, and a one-line diagnostic in the header.",
        blocks: [
          { h: "Cluster overview" },
          { text: "k9w opens on it, every time and after a cluster switch (`:ctx`); a deep link or a bookmark still opens its own page. `:overview` or a click on the cluster name in the header comes back. It is read again every 10 seconds while the tab is visible, with your permissions." },
          { text: "It opens as a summary that fits one screen: a strip of tiles (nodes ready, pods running, failing pods, Warning events in the last hour, CPU and memory with a small gauge), then the cards, which fill the screen. A tile is coloured only when it needs a look (orange, red). Every chart has its numbers beside it." },
          { text: "Each card lists as many rows as fit its height, and says \"+N more\" only when some are cut. A card you may not read is left out and the others take its place: with three, Needs attention takes the left at full height. A column that is n/a on every row (CPU and memory without metrics) is hidden, with one dim note below the list; the KIND column is dropped when every row is of one kind, and the header names it." },
          { text: "A click never leaves the summary: it focuses the card, and a row clicked gets the cursor. A tile, a reason chip or a column of the chart filters its card in place: \"Failing pods\" shows Needs attention with the failing pods only, a chip that reason only (`c` cycles them), a column the events and changes of those 5 minutes; click it again, or press `Esc`, for every row." },
          { text: "Open a card to see it in full: press `Enter` on the focused card (`Tab` moves the focus), its number `1`-`4`, or double-click it (a row: the detail with the cursor on it). The detail keeps the card's filter and has its own address (`/ns/_/overview/attention?only=failing`), so `Esc`, Back and Forward work as anywhere else; `Esc` comes back to the summary with the same card focused." },
          { text: "The borders between the cards are splitters, as in k9s: drag one to give a card more room (each card keeps its title and a few rows), and the lists show as many rows as now fit. Double-click a border for its default size. The mouse wheel moves the row cursor of the card under the pointer (and of a detail), as in the lists. The sizes are kept in this browser, per layout (four, three or two cards)." },
          { text: "Hover a column of the Warning events & changes chart (or focus the chart and use `←` `→`) to see its 5 minutes: the clock time and how long ago, the number of warnings with their main reasons and objects, and the changes with the workloads changed." },
          {
            table: [
              ["1 Needs attention", "Card: chips with the counts by reason (and the failing pods) and the worst rows that fit. In full: pods in CrashLoopBackOff, ImagePullBackOff, ErrImagePull or CreateContainerConfigError, OOMKilled in the last hour, Pending over a minute (with the reason), Failed or Evicted, or restarted 5 times or more with one in the last day; workloads with fewer ready than desired; nodes NotReady or cordoned; Pending claims; failed Jobs. The worst first, restarts last; a restart over an hour old is faded. Chips above the list count the rows by reason: click one, or press `c`, to show that reason only"],
              ["2 Namespaces", "Card: the first ones that fit. In full: pods, failing pods, workloads, CPU and memory per namespace, the failing first, then the busiest; CPU and memory have a bar scaled to the largest namespace, and namespaces without pods are dim. The bars have a fixed width, the value sits at their right. A pod that only restarts counts as failing while its last restart is under 15 minutes old"],
              ["3 Cluster & nodes", "Version, nodes ready, CPU and memory as gauges of used against allocatable (a tick marks the requests of the scheduled pods), a bar of the pods by phase (Running, Pending, CrashLoop, Failed, Succeeded) and the health of the diagnostic (`!`) as badges. Below them a row per node (up to 50, the NotReady and cordoned first): status, CPU and memory as small bars when metrics-server answers, the pods, roles, version and age; the card shows as many as fit and `Enter` opens the node. Hidden if you may not read nodes"],
              ["4 Warning events & changes", "Card: columns of the Warning events and the changes per 5 minutes over the last hour, the newest on the right, the totals and the newest rows that fit. In full, below the columns: the Warning events by reason, with the count and the newest object, and the rollouts, scales and spec changes"],
            ],
          },
          { text: "If you are limited to some namespaces you see only those: nothing else is counted, and the title says \"your namespaces\"." },
          {
            keys: [
              [":overview", "Open it (also `:ov`, `:home`)"],
              ["1-4", "Open that card in full (in a detail: switch to another)"],
              ["Tab", "Focus the next card (`shift-Tab` the previous; `j k` too); in a detail, the next detail"],
              ["Enter", "Open the focused card"],
              ["j k", "In a detail: move in the list"],
              ["Enter", "In a detail: open the row, the object in its list with the cursor on it, a namespace's pods, the nodes"],
              ["d", "Describe the object of the row"],
              ["/", "Filter the block (regular expression, `!` inverts)"],
              ["c", "Needs attention in full: show the next reason only, then all again"],
              ["r", "Read it again now"],
              ["Esc", "In a detail: clear the filter, else back to the summary; from a list opened here, back to the same row"],
            ],
          },
          { h: "Pulses" },
          {
            keys: [
              [":pulses", "One tile per kind with healthy and unhealthy counts, server-stored history, and CPU / memory"],
              ["0-9", "Switch namespace favourite (`0` = all namespaces), as in namespaced lists"],
              ["n", "Choose the namespace (`:pulses <ns>` also works)"],
              ["t", "Cycle the time range (`20m`, `1h`, `6h`, `24h`; or click a range chip)"],
              ["Tab", "Next tile (`Shift-Tab` previous); arrows and `h j k l` move too"],
              ["Enter", "Open the selected tile (double-click also opens)"],
              ["Esc", "Back"],
            ],
          },
          { h: "Cluster diagnostic" },
          { text: "The header shows `● Healthy`, or `▲` with what is wrong: nodes, failing pods, warning events of the last 15 minutes, the API server and metrics-server. It reads with your permissions, so a part you may not read says \"no access\"." },
          {
            keys: [
              ["!", "Open the details (or click the line)"],
              ["j k", "Move through the findings, worst first"],
              ["Tab", "Switch between the summary and the findings"],
              ["Enter", "Open the object"],
              ["a", "Ask the assistant about the findings", "ai"],
              ["r", "Read again"],
              ["Esc", "Close"],
            ],
          },
          { tip: "On a narrow window the diagnostic line hides with the charts; `!` still works." },
        ],
      },
      {
        id: "rightsizing",
        title: "Right-sizing",
        summary: "Requests and limits of your workloads against what they really use, with suggested values.",
        need: "rightsizing",
        blocks: [
          { text: "`:rightsizing` (or `:rsz`) lists, across all namespaces unless you name one, every container of the Deployments, StatefulSets and DaemonSets you may read: current requests and limits (`/R`, `/L`), the p95 of use (`/P`), the memory peak (`MEM/X`), the suggested request (`/S`), the status and what all replicas would free (`/W`). The title shows the period, the total saving and where the numbers come from." },
          { text: "With a Prometheus connected (the assistant's metrics setting) the numbers are the p95 and peak from it. Without one, k9w samples metrics-server every minute and keeps a p95 and a peak per container and hour for 2 days, then per 6 hours, for 30 days. `p` cycles the period the numbers cover: 1d, 7d (the first one), 30d, and 90d and 180d with a Prometheus only; the title shows it, as `3d of 30d` while there is less data than the period (the numbers then cover what exists). Over 7 or 30 days from k9w's own samples the p95 is an approximation, the peak is exact. A container gets a suggestion once there are 24 hours of data; before that it says `collecting data (Xh of 24h)`. Suggestions are made for the cluster k9w runs in only." },
          { h: "Tabs, options and export" },
          {
            table: [
              ["[ / ]", "Switch between the Workloads, Volumes, Nodes and Projection tabs. Each table supports sorting (click a column or shift-n) and filtering (`/`), with totals underneath. Volumes needs a Prometheus or VictoriaMetrics with the kubelet volume statistics; Nodes needs one for use (the capacity and the pods come from the cluster); a section without a source says what it needs."],
              ["0-9", "Switch namespace (0 = all namespaces), as in resource lists"],
              ["v", "Group the rows: Workloads by namespace, Volumes by namespace or by StorageClass (the totals of the report)"],
              ["o", "Options: headroom, the days a volume grows are projected, the target utilisation of a machine, and a machine size (vCPU and RAM) that adds the workers needed (by requests, by suggested, by p95) under Nodes. Empty fields use the default of the administrator. They are kept in this browser."],
              ["x", "Export: an XLSX workbook (a sheet per section with subtotals per namespace, SUM formulas, a frozen header and filters), the CSV of the tab, or a zip with the CSV of every section. Files are named k9w-sizing-<cluster>-<period>-<date>. Nothing leaves your browser."],
              ["p, r", "The period (1d to 180d), read again"],
            ],
          },
          { text: "Projection scales the totals linearly to the users you type: the users now, then a row per target (Q1 to Q4 or your own labels), and optionally namespaces with their own users. Per row it shows the factor, CPU, memory and volume totals, the figures per user (for example GiB per account) and the workers needed. What you type is kept in this browser." },
          { text: "Right-sizing is off unless the deployment turns it on or a super-admin switches it on in Admin > Clusters (Edit > General tab, or `R`); off, this page, its command and the assistant tool are not there." },
          { h: "The rule" },
          {
            table: [
              ["CPU request", "p95 x (1 + headroom, 20% unless an admin or a request says otherwise), rounded up to 5m, at least 10m; never above a CPU limit that is high enough"],
              ["Memory request", "the larger of p95 x (1 + headroom) and peak x 1.05, rounded up to 1Mi, at least 16Mi"],
              ["Memory limit", "only if there is one: raised to the suggested request x 1.5 when lower, never lowered"],
              ["CPU limit", "left alone, unless it is below the p95 (throttling risk): then the suggested request"],
              ["over", "a request is more than 1.5 times the suggestion and wastes more than 50m CPU or 64Mi"],
              ["under", "a request is below the p95, the peak is above 90% of the memory limit (OOM risk), or the CPU limit throttles"],
              ["saving", "(request - suggestion) x replicas, summed over what is flagged over"],
            ],
          },
          {
            keys: [
              ["] [", "Next / previous tab (Workloads, Volumes, Nodes, Projection)"],
              ["0-9", "Switch namespace (0 = all)"],
              ["u Enter", "Show the change to every flagged container of the workload, then apply it", "write"],
              ["d", "Describe the workload"],
              ["p", "Cycle the period: 1d, 7d, 30d (90d, 180d with a Prometheus)"],
              ["r", "Read again"],
              ["/", "Filter, as in every list"],
            ],
          },
          { warn: "Applying changes the pod template, so the workload rolls out new pods. It can change the pods' QoS class. Kubernetes RBAC, protected namespaces and the audit log apply as to any edit.", need: "write" },
        ],
      },
      {
        id: "traffic",
        title: "Traffic map",
        summary: "Which workloads and Services call which, with call rates, failure shares and a focus graph.",
        need: "trafficmap",
        blocks: [
          { text: "`:traffic [ns|all]` (or `:tm`) shows service-to-service traffic built from the cluster's Prometheus or VictoriaMetrics metrics (OpenTelemetry Collector `service_graph` metrics, and optionally OBI network flow metrics). Press `shift-v` on a Service, Deployment, StatefulSet or DaemonSet row (or choose Traffic map from its right-click menu) to open the focus map around that object." },
          { text: "The view opens as a table (`FROM`, `TO`, `KIND`, and whichever of `RPS`, `FAILED`, and `BYTES/S` the source measures). An absent figure is `-`, never `0`. Undirected network links appear as `<->` in the table and without an arrow head in the graph. Press `v` to switch between the table and the left-to-right graph (callers left, dependencies right); above 150 nodes or 400 edges only the table is offered." },
          { h: "Special labels and permissions" },
          {
            table: [
              ["not traced", "A workload or Service that does not send traces itself, resolved from the caller's target address; shown dimmed"],
              ["Other namespaces", "A caller or target in a namespace you cannot list (no name or peer count is revealed)"],
              ["External", "A database, cache or host outside the cluster, without its address"],
              ["Untraced caller", "An incoming call without a parent trace span (another untraced service or external traffic)"],
              ["Unresolved service", "A peer address that could not be matched to a Kubernetes object in your visible namespaces"],
              ["Quiet workloads", "Visible workloads with no recorded edge in the chosen window, listed under the graph"],
            ],
          },
          { h: "Keys" },
          {
            keys: [
              ["v", "Switch between table and graph (hidden above 150 nodes or 400 edges)"],
              ["t", "Cycle the time window: 15m, 1h, 24h, 7d"],
              ["e", "Show only failing edges (or all edges again)"],
              ["Enter", "In table: edge detail (p50, p95, sparkline). In graph: focus on the selected object"],
              ["f", "Focus on the selected row's Kubernetes object"],
              ["h", "In focus mode: switch between 1 hop and 2 hops"],
              ["d", "Describe the object (not available for synthetic labels)"],
              ["0-9", "Switch namespace (0 = all) in `:traffic`"],
              ["/", "Filter the table"],
              ["r", "Read again"],
              ["Esc", "Close edge detail, clear filter, or go back"],
            ],
          },
          { text: "When deleting or scaling a Service, Deployment, StatefulSet or DaemonSet to 0, k9w checks `/api/traffic/callers` in the background and displays who called it in the last 24 h. The check never blocks the dialog." },
          { text: "Traffic map is off by default and enabled per cluster by a super-admin in Admin > Clusters > Edit > General > Traffic map (or via Helm `trafficMap.enabled`). For OpenTelemetry Collector 0.128.0 the connector is named `servicegraph` and the exporter `loadbalancing` (`service_graph` and `load_balancing` in newer versions)." },
          { warn: "No arrow means not seen, not unused. Untraced callers or services without tracing or OBI are not visible." },
        ],
      },
    ],
  },
  {
    id: "lists",
    title: "Resource lists",
    summary: "Sort, inspect and act on rows.",
    blocks: [
      {
        keys: [
          ["/", "Filter rows ([[filters]])"],
          ["shift-n shift-a shift-s shift-r shift-t", "Sort by Name, Age, Status, Ready, Restarts; again reverses"],
          ["shift-c shift-m", "Pods and nodes: sort by CPU or memory (needs metrics-server)"],
          ["w", "Wide columns"],
          ["d / y", "Describe / YAML ([[text]])"],
          ["l p", "Logs, previous logs (pods and containers)"],
          ["shift-l", "Logs of all containers of a pod"],
          ["s", "Shell into a pod or container", "exec"],
          ["shift-d", "Debug a pod, container or node ([[debug]])", "anyDebug"],
          ["shift-f", "Port forward a pod, container or Service", "pf"],
          ["shift-j", "Jump to the owner of the row"],
          ["shift-x", "XRay of a pod, workload or service"],
          ["shift-b", "Bookmark this list"],
          ["space", "Mark the row ([[bulk]])", "write"],
          ["e ctrl-d", "Edit, delete ([[writes]])", "write"],
          ["s", "Workloads: scale", "write"],
          ["0-9", "Namespace shortcuts"],
          ["!", "Cluster diagnostic"],
          ["a", "The assistant", "ai"],
        ],
      },
      { h: "Namespace shortcuts" },
      { text: "`0` is all namespaces, `1` is `default`, `2`-`9` are the ones you visited most recently on this cluster, in this browser. The header lists them." },
      { h: "What you see" },
      {
        list: [
          "Events are newest first, with a COUNT column.",
          "A narrow screen keeps NAME, STATUS, READY and what fits; `w` shows every column.",
          "If the Kubernetes API server is slow, only the waiting view shows `Waiting for the API server…` (with elapsed seconds) and the header hints `API server slow`; the rest of k9w (header, command bar `:`, cluster switch `:ctx`, menus, assistant) stays responsive. On a timeout or error, an inline panel offers `<Retry>` (or `r` where it does not clash). If rows were already shown, they stay on screen with a `stale · retrying` badge until fresh data arrives.",
          "`[RO]` in the header means your role only reads; write and shell keys are not hinted.",
          "Hidden or direction-changing characters are drawn as a mark such as `‹U+202E›`.",
          "Volumes show `USED` and `%USED` when your administrator turned on volume statistics; `n/a` when nothing reports them (other clusters always).",
        ],
      },
    ],
    children: [
      {
        id: "filters",
        title: "Filter, sort and bookmark",
        summary: "Press `/` and type; the filter and the sort order stay in the address.",
        blocks: [
          {
            keys: [
              ["/web", "Rows that contain `web` (case ignored)"],
              ["/!web", "Rows that do not"],
              ["/^(web|db)", "Regular expression: used when the text has `^ $ * + ? | ( ) [ ] { }` or `\\`"],
              ["/-r web.1", "Force a regular expression"],
              ["/-l app=web,tier!=db", "Labels, filtered by the server (also `in (..)`, `notin (..)`, `k`, `!k`)"],
              ["/-f wb7", "Fuzzy match on the name; matched letters are marked"],
              ["Esc", "Clear the filter"],
            ],
          },
          {
            list: [
              "A label filter applies when you finish typing (`Enter` or click outside); it works on Kubernetes resources only.",
              "A wrong or unsupported expression (back-references, lookaround, over 200 characters) is explained and matched as plain text.",
              "Rows without a CPU or memory figure sort last.",
            ],
          },
          { h: "Bookmarks" },
          {
            keys: [
              ["shift-b", "Name and keep this view: cluster, resource, namespace, filter, order"],
              [":bm", "List the bookmarks (or click `★ Bookmarks` in the footer)"],
              ["Enter", "Open one"],
              ["r", "Rename"],
              ["ctrl-d / Delete", "Delete"],
            ],
          },
          { tip: "Bookmarks stay in this browser, one list per account, at most 100." },
        ],
      },
      {
        id: "bulk",
        title: "Mark rows and act on many",
        summary: "Mark rows as in k9s, then one write key acts on all of them.",
        need: "write",
        blocks: [
          {
            keys: [
              ["space", "Mark or unmark the row"],
              ["ctrl-space", "Mark from the last marked row to the cursor"],
              ["ctrl-a", "Mark every row shown (with a filter, those that match)"],
              ["ctrl-\\", "Clear the marks (`Esc` too, once no filter is set)"],
              ["ctrl-click shift-click", "Mouse: a row, or a range"],
              ["ctrl-d", "Delete all marked"],
              ["ctrl-k s r", "Kill pods, scale, restart all marked"],
              ["c u", "Nodes: cordon, uncordon all marked", "admin"],
            ],
          },
          { h: "How to delete many objects" },
          {
            steps: [
              "Filter the list, then mark with `space` or `ctrl-a`; the title counts the marks.",
              "Press `ctrl-d`. The dialog lists the objects and namespaces, and how many the filter hides.",
              "Choose the propagation and type the number of objects.",
              "Watch each result; `<Stop>`, `Esc` or a click outside stops before the next one.",
            ],
          },
          { h: "Delete propagation" },
          {
            table: [
              ["Background", "Default: the object goes at once, its dependents after it"],
              ["Foreground", "Dependents first, the object last"],
              ["Orphan", "The dependents keep running"],
            ],
          },
          {
            list: [
              "Delete and kill ask for the typed number; others ask for more than 5 objects, or a system or protected namespace.",
              "Each object is checked and audited by itself. A refusal does not stop the rest; a refused two-factor check or an ended session does.",
              "`e` `d` `y` `l` still act on the cursor row. Drain, set image, trigger and suspend take one object only.",
            ],
          },
        ],
      },
      {
        id: "related",
        title: "Related objects and rights",
        summary: "Drill down, go to the owner, see the tree, and check what you may do.",
        blocks: [
          { h: "What Enter opens" },
          {
            table: [
              ["Pods", "The containers of the pod"],
              ["Containers", "The logs of that container"],
              ["Namespaces", "The pods of that namespace"],
              ["Services", "The pods the service selects"],
              ["Nodes", "The pods on the node"],
              ["Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs", "Their pods"],
              ["CronJobs", "The Jobs it controls"],
              ["CustomResourceDefinitions", "The objects it defines"],
              ["Roles, ClusterRoles", "Their rules (`d` and `y` still work)"],
              ["Anything else", "Describe"],
            ],
          },
          { h: "Owner and XRay" },
          {
            keys: [
              ["shift-j", "The owner's list, cursor on the owner"],
              ["shift-x", "XRay tree; or `:xray <resource> [namespace|all]`, e.g. `:xray deploy`"],
              ["Enter", "In XRay: containers, logs or describe"],
              ["d y l p", "Act on the line: describe, YAML, logs"],
              ["s", "A shell in the pod of the line", "exec"],
              ["/", "Filter the tree"],
            ],
          },
          { text: "The tree goes from a workload to ReplicaSets or Jobs, pods and containers (init, regular and ephemeral, with image, restarts and failure reasons), and shows each pod's Node, matching Services, and the ServiceAccount, ConfigMaps, Secrets and claims its spec names. On a pod, its owner chain sits above it with the cursor on the pod. It is read-only, with your permissions (a Node you may not read still shows by name); protected namespaces are left out." },
          { h: "Rules and can-i" },
          {
            keys: [
              [":rbac", "Roles and their rules: ✓ allowed, × not"],
              ["r", "On a RoleBinding or ClusterRoleBinding: the role it points to"],
              [":can-i [ns]", "Your rights in a namespace, as the same table (also `:cani`)"],
              [":can-i <verb> <resource>", "One check, answered yes or no, e.g. `:can-i delete deploy -n team`"],
            ],
          },
          { tip: "Members of `k9w:super-admin` add `--as <user>` to check another account; the check is audited.", need: "super-admin" },
        ],
      },
    ],
  },
  {
    id: "text",
    title: "Describe and YAML",
    summary: "Read one object: its description with events, or its YAML.",
    blocks: [
      {
        keys: [
          ["d / y", "Describe / YAML, from a list"],
          ["/", "Search; matches highlight as you type"],
          ["n / shift-n", "Next / previous match"],
          ["w", "Toggle line wrap (persisted across Describe, YAML and Logs)"],
          ["c", "Copy the full text to the clipboard (disabled on revealed Secrets/values)"],
          ["ctrl-s", "Save the full text to a file (disabled on revealed Secrets/values)"],
          ["h ← / l →", "Scroll sideways"],
          ["e", "Edit the object ([[editor]])", "write"],
          ["x", "Decode a Secret", "reveal"],
          ["a", "Ask the assistant about it", "ai"],
          ["Esc", "Clear the search, else go back"],
        ],
      },
      {
        list: [
          "Secret values show as `********`. Decoded values hide again after 60 seconds without input or when you switch tabs.",
          "Who can read Secrets is Kubernetes' decision: an admin can, an editor only where the install gives the group `k9w:editor` that read (`rbac.editorSecrets`), a viewer never. k9w's own Secrets stay hidden from everyone but `k9w:super-admin`.",
          "Describe is made by k9w, so it differs from `kubectl describe` here and there.",
          "An object deleted while you read it is marked `[deleted]`.",
        ],
      },
    ],
  },
  {
    id: "logsshell",
    title: "Logs and shell",
    summary: "Read what containers print, open a terminal in one, or reach its ports.",
    blocks: [
      { text: "Each acts as you, so your RBAC decides, and each is audited: [[logs]]." },
      { text: "A shell ([[shell]]) needs the shell feature of the server.", need: "exec" },
      { text: "Port forwarding ([[portforward]]) needs that feature of the server.", need: "pf" },
      { text: "Debug containers ([[debug]]) attach a debugger to a pod or node when no shell is installed.", need: "anyDebug" },
    ],
    children: [
      {
        id: "logs",
        title: "Logs",
        summary: "`l` follows the logs of a pod, a container or a whole workload.",
        blocks: [
          {
            keys: [
              ["l", "Follow the logs (pod, container, workload, Service)"],
              ["p", "Previous instance of a container"],
              ["shift-l", "All containers of a pod, init containers included"],
              ["1-9", "In the container picker: choose; the last entry is all"],
            ],
          },
          { h: "Inside the log view" },
          {
            keys: [
              ["0", "Last 200 lines, then follow (default)"],
              ["1", "From the start"],
              ["2 3 4 5 6", "The last 1m, 5m, 15m, 30m, 1h"],
              ["s", "Autoscroll on / off"],
              ["t", "Timestamps"],
              ["w", "Line wrap"],
              ["f", "Full screen"],
              ["shift-l", "Column lock: keep the sideways position"],
              ["p", "Many pods: show or hide the `pod/container` prefix"],
              ["/", "Filter lines: text or regular expression, `!` inverts"],
              ["m", "Insert a mark line with the time"],
              ["c", "Copy the lines in view"],
              ["ctrl-s", "Save them as a .log file"],
              ["S", "Download the whole log of the container, unfiltered (one container; up to 100 MB)"],
              ["download button", "Choose the shown lines or the full log (the default), see the time each one covers, then export; change From / To to save only that time, checked against what the log still holds"],
              ["shift-c", "Clear the view"],
              ["esc", "Leave full screen, clear the filter, or go back"],
            ],
          },
          { text: "On a Deployment, StatefulSet, DaemonSet, ReplicaSet, Job or Service, `l` merges all its pods, each line with a coloured prefix. At most 20 containers are followed; new pods join and gone pods are marked." },
          { tip: "Scroll up to read and autoscroll stops; `G` jumps to the end and follows again." },
          { warn: "The view keeps 5,000 lines. After a lost connection, lines may repeat or be missing, and a mark says so." },
        ],
      },
      {
        id: "shell",
        title: "Shell",
        summary: "`s` on a pod or container opens a terminal (bash, else sh).",
        need: "exec",
        blocks: [
          {
            keys: [
              ["s", "Open the shell"],
              ["ctrl-shift-x", "Go back; it keeps running in its tab"],
              ["exit / ctrl-d", "End the session and close its tab"],
            ],
          },
          { h: "Terminal tabs" },
          {
            keys: [
              [":term", "The terminal area; the header shows `N terminals`"],
              ["alt-1 … alt-9", "Switch to a tab (or click it)"],
              ["alt-← / alt-→", "Previous or next tab"],
              ["alt-t", "New terminal: find a pod or node on any cluster"],
              ["alt-w", "Close the tab (asks while it runs)"],
              ["alt-\\", "Two panes side by side; alt-o moves between them"],
            ],
          },
          {
            list: [
              "`⬆` and `⬇` in the tab bar upload a file (default `/tmp`, or drop it on the terminal) and download one by its path.",
              "Reloading the page clears the terminal tabs.",
            ],
          },
          {
            list: [
              "Every key goes to the container, `Esc` and `:` included, so vim and less work.",
              "A shell opened from a link or reload asks first.",
              "It closes after 15 minutes without input, after 4 hours at most, and soon after your access is removed.",
              "At most 8 terminals at once by default.",
            ],
          },
          { warn: "The server needs `--feature-exec`. Closing sends Ctrl-C and end of input; a full-screen program may keep running." },
        ],
      },
      {
        id: "portforward",
        title: "Port forwarding",
        summary: "Reach a port of a pod through a link made by k9w (a browser cannot open a local port).",
        need: "pf",
        blocks: [
          { h: "How to open a web page of a pod" },
          {
            steps: [
              "Press `shift-f` on a pod, container or Service.",
              "Pick a port (or type one) and confirm with your second factor.",
              "Use `<Open>` for a new tab or `<Copy>`. The link is shown only now.",
            ],
          },
          { h: "How to reach a database (TCP)" },
          {
            steps: [
              "Choose `Type: TCP` in the dialog.",
              "On your computer run the command shown: `k9w port-forward --local-port 5432`.",
              "Paste the link at the prompt (or `K9W_PF_LINK`, or `--link-file`; `--ca-file` trusts a private CA).",
              "Point your client at `127.0.0.1`.",
            ],
          },
          {
            keys: [
              ["shift-f", "New forward"],
              [":pf", "Your forwards: pod, port, type, idle time, bytes, age"],
              ["enter", "In `:pf`: show the link again (same tab only)"],
              ["ctrl-d / Delete", "In `:pf`: stop it"],
            ],
          },
          { h: "Limits" },
          {
            list: [
              "Needs `--feature-port-forward` and `create` on `pods/portforward`.",
              "5 forwards at a time; it ends after 15 idle minutes, 12 hours, sign-out, a new two-factor check, or lost access.",
              "The link is HTTP and WebSocket only, sandboxed without cookies: apps with their own sign-in, or absolute paths such as `/static/app.js`, usually fail.",
              "TCP: download the `k9w` program from the project's releases page on GitHub (the dialog links to it; releases after 0.1.0), or build it with `go build ./cmd/k9w`; 16 connections per forward; a proxy with its own login blocks it.",
            ],
          },
          { warn: "Treat the link like a password. With TCP, every program and user on your computer can use the local port." },
        ],
      },
      {
        id: "debug",
        title: "Debug containers",
        summary: "`shift-d` on a pod, container or node starts an ephemeral, copy-pod or node debug session.",
        need: "anyDebug",
        blocks: [
          {
            keys: [
              ["shift-d", "Open the debug dialog on a pod or container", "debug"],
              ["shift-d", "Open the node debug dialog on a node (admin / cluster-admin)", "nodeDebug"],
              ["ctrl-shift-x", "Go back; the session keeps running in its tab"],
              ["alt-w", "Close the tab: ends the session and deletes a copy or node pod"],
              ["exit / ctrl-d", "End the session; the flash shows the cleanup status"],
            ],
          },
          { h: "Pod modes", need: "debug" },
          {
            need: "debug",
            list: [
              "Ephemeral container: adds a container to the running pod (`pods/ephemeralcontainers`), targeting the first running container by default.",
              "Copy pod: clones the pod with a debug container, optional process sharing, stripped labels and probes, per-container image overrides, or a replaced command (such as `sleep infinity`) for CrashLoop pods.",
            ],
          },
          { h: "Node debug", need: "nodeDebug" },
          {
            need: "nodeDebug",
            text: "Creates a debug pod scheduled on the node with host namespaces and `/` mounted at `/host`. Available only to cluster-wide admins or k9w cluster admins when node debug is enabled.",
          },
          { h: "Images, profiles and cleanup" },
          {
            list: [
              "Images are chosen from the administrator's allowlist (`debug-images` in Admin > Server > Debug).",
              "Profiles (`general`, `baseline`, `restricted`, `netadmin`, and `sysadmin` when allowed) set the container's security context.",
              "Copy and node debug pods are deleted when the session ends and carry a TTL (`activeDeadlineSeconds`) as a safety net.",
            ],
          },
          { warn: "Kubernetes cannot remove an ephemeral container: it stays in the pod until the pod is replaced, and appears in the Containers view." },
        ],
      },
    ],
  },
  {
    id: "writes",
    title: "Changing things",
    summary: "Edit, delete, scale and restart, when the server allows writes.",
    blocks: [
      {
        need: "write",
        keys: [
          ["e", "Edit the YAML ([[editor]])"],
          ["ctrl-d / Delete", "Delete; type the name, choose the propagation ([[bulk]])"],
          ["ctrl-k", "Kill a pod (force delete)"],
          ["s", "Scale (deployments, statefulsets, replicasets); on pods `s` is the shell"],
          ["r", "Rollout restart (deployments, statefulsets, daemonsets)"],
          ["space", "Mark rows to act on many ([[bulk]])"],
        ],
      },
      { keys: [["x", "Decode a Secret (needs `--feature-secret-reveal`)"]], need: "reveal" },
      {
        need: "write",
        list: [
          "k9w is read-only by default (`--read-only=false` turns writes on); Kubernetes RBAC still decides.",
          "With the viewer role the header says `[RO]` and `?` marks the keys as not allowed.",
          "Protected namespaces can be changed by `k9w:super-admin` only.",
        ],
      },
      { list: ["A change needs a two-factor check from the last 15 minutes ([[security]])."], need: ["write", "login"] },
      { tip: "In a dialog `Enter` confirms and `Esc` cancels. Delete stays disabled until the typed name matches.", need: "write" },
    ],
    children: [
      {
        id: "editor",
        title: "The YAML editor",
        summary: "A vim editor on the object: `i` to type, `Esc` back to normal mode.",
        need: "write",
        blocks: [
          {
            keys: [
              [":w", "Apply and stay"],
              [":wq", "Apply, then go back"],
              [":q", "Go back; asks if there are unapplied changes"],
              ["ctrl-s", "Apply, then go back (any mode)"],
              ["u ctrl-r", "Undo, redo"],
            ],
          },
          { warn: "Applying replaces the whole object, as `kubectl edit` does: a line you remove is removed. Saving with no edits skips writing to the cluster." },
          { text: "Toggle Vim mode in the editor bar or Profile > Preferences (synced with your account): with Vim on, `Esc` stays in Vim; with Vim off, `Esc` goes back." },
          { h: "When the object changed meanwhile" },
          {
            table: [
              ["<Reload>", "Take the new object and drop your edits"],
              ["<Diff>", "Compare the object now with your text"],
              ["<Keep editing>", "Stay; saving is refused until you reload"],
            ],
          },
          { text: "Changes to status or bookkeeping alone do not count as a conflict, and there is no force." },
          { h: "Unsaved changes" },
          { text: "Leaving the editor with unsaved edits asks first, whichever way you leave: `<Save>` (`<Apply>`), `<Discard>` or `<Cancel>`. If saving fails you stay. Closing the tab shows the browser's own prompt." },
          { text: "The Security, Server, AI and backup storage pages of the admin console ask the same.", need: "super-admin" },
          { tip: "A Secret opens with its real values and needs the reveal feature.", need: "reveal" },
        ],
      },
      {
        id: "history",
        title: "Change history",
        summary: "Who changed an object, when and what, and how to go back.",
        blocks: [
          {
            keys: [
              ["shift-h", "On a workload, job, configmap, secret, service, ingress, HPA, PVC, network policy, service account, role or binding: its change history"],
              ["enter", "In the history: move to the diff, to scroll it"],
              ["r", "In the history: restore that version", "write"],
            ],
          },
          {
            list: [
              "Each line is one change: time, author and what changed. Under the table is the diff against the version before.",
              "A change made through k9w names the account. One made with `kubectl`, CI or Helm reads `outside k9w`, with the field manager when Kubernetes noted one.",
              "Only what you may read now is shown. For a Secret you see which keys changed, never their values.",
              "Secrets are recorded only when an administrator turns on Record Secret history (Admin > Server); it is off by default.",
              "Kept for 30 days and 50 versions per object by default, for the cluster k9w runs in only.",
            ],
          },
          {
            need: "write",
            list: [
              "Restoring shows the diff from the object as it is, then updates it: labels, annotations and spec or data. Secrets cannot be restored.",
              "If the object changed meanwhile nothing is written: look again and retry.",
            ],
          },
        ],
      },
      {
        id: "operate",
        title: "Nodes, rollouts and CronJobs",
        summary: "Extra keys that appear only in the list they act on.",
        blocks: [
          {
            keys: [
              ["c", "Node: cordon (no new pods)", ["write", "admin"]],
              ["u", "Node: uncordon", ["write", "admin"]],
              ["shift-r", "Node: drain", ["write", "admin"]],
              ["shift-d", "Node: debug pod on the node ([[debug]])", "nodeDebug"],
              ["i", "Set images of a pod, workload or CronJob", "write"],
              ["h", "Rollout history (read only)"],
              ["r", "In the history: roll back to that revision", "write"],
              ["t", "CronJob: run a Job now", "write"],
              ["s", "CronJob: suspend or resume", "write"],
            ],
          },
          { h: "How to drain a node", need: ["write", "admin"] },
          {
            need: ["write", "admin"],
            steps: [
              "Press `shift-r` on the node and set grace period, timeout, DaemonSets, emptyDir data, unmanaged pods.",
              "Read the plan: pods to evict, pods that stay, pods that block.",
              "Press `<Drain>`. The node is cordoned and pods are evicted one by one.",
              "Uncordon with `u` when the work is done.",
            ],
          },
          {
            need: ["write", "admin"],
            list: [
              "A PodDisruptionBudget can hold a pod: k9w retries until the timeout and shows attempt and reason.",
              "`<Stop>`, `Esc` or an uncordon stops the drain. One drain per node at a time.",
              "Only `k9w:super-admin` may drain a node with pods of a protected namespace.",
            ],
          },
          {
            need: "write",
            list: [
              "Rolling back shows the image changes first, as `kubectl rollout undo` would apply them; `Enter` shows a revision.",
              "Set image has one field per container and init container.",
            ],
          },
        ],
      },
      {
        id: "helm",
        title: "Helm releases",
        summary: "`:helm` lists the latest revision of each release.",
        // A release is stored in Secrets: viewers cannot read them, and editors only where the install allows it (rbac.editorSecrets); the section stays for admins.
        need: "admin",
        blocks: [
          {
            keys: [
              ["r", "History of the release"],
              ["d", "Release notes"],
              ["y", "Manifest (Secrets masked)"],
              ["v", "Values; in values: yours or all (needs `--feature-secret-reveal`)", "reveal"],
              ["Enter", "Values, after a second `Enter`; in the history: that revision"],
              ["ctrl-d", "Uninstall (type the name)", "write"],
            ],
          },
          { h: "How to roll back", need: "write" },
          { steps: ["Press `r` on the release.", "Move to the revision you want.", "Press `r` again and confirm."], need: "write" },
          { warn: "Values often hold passwords. Uninstall and rollback need writes turned on." },
        ],
      },
      {
        id: "assistant",
        title: "The AI assistant",
        summary: "Ask what is wrong: it reads the cluster as you, and never changes anything by itself.",
        need: "ai",
        blocks: [
          { h: "How to ask" },
          {
            steps: [
              "Press `a` for a panel beside the view, or type `:ai` for full screen (when your administrator turned it on).",
              "Check the top line: which provider gets the data, and whether the secret filter is on.",
              "Check the context chip above the input: it is sent with your question; `x` drops it.",
              "Ask, e.g. why a pod keeps restarting. On a new conversation `alt-1` to `alt-6` fill a suggestion.",
            ],
          },
          { warn: "The secret filter is best effort. Do not paste secrets into a question." },
          {
            keys: [
              ["enter", "Send (`shift-enter`: new line; or click `<Send>`)"],
              ["1-4", "Answer a question with an option (input empty)"],
              ["y n", "Confirm or reject a proposal (input not focused)", "write"],
              ["f", "Force apply after a field conflict", "write"],
              ["ctrl-c", "Copy when text is selected; else stop the answer, empty the input, or close"],
              ["m ctrl-o", "Choose the model"],
              ["shift-tab", "Next model"],
              ["z ctrl-e", "Panel or full screen"],
              ["ctrl-l", "New conversation"],
              ["esc", "Leave the input (never closes)"],
              ["i", "Back to the input"],
              ["tab", "Next pane: view, assistant"],
              ["t", "Details of every read"],
              ["q", "Quote the selected text"],
              ["/", "Slash commands ([[aimore]])"],
            ],
          },
          { h: "Proposals", need: "write" },
          {
            need: "write",
            list: [
              "The card shows facts and a diff from the cluster; the assistant's own words are marked as not checked by k9w.",
              "A \"caution\" line (system namespace, very large scale-up), a delete or a rollback make you type the name.",
              "Confirming is a normal write. \"not allowed\" or \"blocked\" cards cannot be confirmed, nor a card whose permission check failed (\"could not check permission\": try again); a card expires after ten minutes.",
            ],
          },
          { h: "What it refuses, for everyone" },
          {
            list: [
              "Escalating privileges or widening access: roles, bindings, users, tokens, certificates, credentials, webhooks, privileged or host pods, node pinning, new Secret references, cloud identities, code of a workload with RBAC rights.",
              "Looking for or exploiting vulnerabilities, and cluster-wide reads meant for it (all Secrets, every binding).",
              "k9w blocks such proposals itself (\"blocked by policy\"). It still explains your own rights; ask your administrator to change access.",
            ],
          },
        ],
      },
      {
        id: "aimore",
        title: "Assistant: commands and history",
        summary: "Slash commands, mentions, quotes, memory and your own API key.",
        need: "ai",
        blocks: [
          {
            keys: [
              ["/help", "List the commands"],
              ["/new", "New conversation"],
              ["/history", "Reopen (`Enter`), rename (`r`) or delete (`d`, asks first) one"],
              ["/stop", "Stop the answer"],
              ["/compact", "Summarise older turns now"],
              ["/model [name]", "Choose the model"],
              ["/ns <namespace|all>", "Keep the conversation to one namespace"],
              ["/goal <text|clear>", "Pin a goal, sent with every question"],
              ["/context [on|off]", "Show, drop or restore the context chip"],
              ["/full /panel", "Change the size"],
              ["/copy /export", "Copy the last answer, download as Markdown"],
              ["/keys", "My API keys"],
              ["/quit", "Close (also `/close`, `/q`)"],
            ],
          },
          {
            list: [
              "Type `@` to mention up to 5 resources, e.g. `@deployment/w9s-test/web`; it reads them first.",
              "Select text and press `Ask about this` (or `q`) to quote it, up to 3 quotes.",
              "Click a read line to see tool, target, result and time; the data itself is not shown.",
              "`context 9%` is how full the model's window is; `used` counts billed tokens. Near 75% older turns are summarised.",
              "Conversations are stored encrypted, only you read them: 10 are kept, 7 days without use. Sign out everywhere deletes them.",
              "In full screen the history is on the left (`Tab`, `j` `k`, `Enter`, `/`, `r` rename, `d` delete); the ✎ and ✕ buttons of a row do the same. Rename: `Enter` saves, `Esc` cancels (1 to 80 characters).",
            ],
          },
          { h: "How to use your own key" },
          { steps: ["Type `:aikeys` (when your administrator allows it).", "Paste the key in the masked field and press `Enter`.", "Pick a model marked `own`. The key is stored encrypted and never shown again."] },
          { tip: "Drag the divider to resize the panel; double-click restores it." },
        ],
      },
    ],
  },
  {
    id: "admin",
    title: "Admin console",
    summary: "For members of `k9w:super-admin`, and k9w cluster admins for their clusters: `:admin` or the Admin button.",
    need: "cluster-admin",
    blocks: [
      {
        keys: [
          ["1", "Users ([[users]])", "super-admin"],
          ["2", "Clusters ([[clusters]])", "super-admin"],
          ["3", "Security ([[server]])", "super-admin"],
          ["4", "Server", "super-admin"],
          ["5", "AI ([[ai]])", "super-admin"],
          ["6", "Backup ([[backup]])", "super-admin"],
          ["7", "Statistics ([[stats]])", "super-admin"],
          ["8", "Audit log ([[audit]])", "super-admin"],
          ["1", "Users ([[users]])", "!super-admin"],
          ["2", "Clusters ([[clusters]])", "!super-admin"],
          ["3", "Statistics ([[stats]])", "!super-admin"],
          ["4", "Audit log ([[audit]])", "!super-admin"],
          ["Tab", "Sidebar or content"],
          ["j k", "In the sidebar: pick; `Enter` opens"],
          ["?", "Every key of the section"],
        ],
      },
      { h: "Super-admins and k9w cluster admins" },
      { text: "`k9w:super-admin` (called `k9w:admin` before) administers all of k9w and sees all eight sections. A k9w cluster admin is an account with the `cluster-admin` role in one cluster's access table; it is not the Kubernetes ClusterRole `cluster-admin`. It sees four sections: Users, Clusters, Statistics and Audit log, numbered `1`-`4`." },
      { text: "On its cluster a k9w cluster admin has the ClusterRole `admin` everywhere but `kube-system` and the protected namespaces, and reads nodes, namespaces and volumes; no RBAC or other cluster-wide changes. In the console it may:" },
      {
        list: [
          "Create accounts with `viewer` or `editor` in listed namespaces of its cluster.",
          "Reset, lock, sign out or delete accounts whose every right is on its clusters.",
          "Add, change or remove `viewer` and `editor` rows of users in listed namespaces.",
          "Rename, label, colour and test its clusters; manage their alert switch, rules and limits; see their audit events and statistics.",
          "Everything else (settings, AI, alert bot tokens and group links, backups, groups, credentials, other rows) is for `k9w:super-admin` only.",
        ],
      },
      { h: "Coming from k9w:admin and k9w:app-admin", need: "super-admin" },
      {
        need: "super-admin",
        list: [
          "The upgrade renames `k9w:admin` to `k9w:super-admin` everywhere it is stored; the old name is still read.",
          "`k9w:app-admin` is gone: its members kept their accounts and rows but lost the group (a warning in the log names them).",
          "To let one of them run a cluster again, give a `cluster-admin` row in that cluster's access table (`x` in [[clusters]]), then apply its RBAC YAML (`y`), the primary cluster's too.",
        ],
      },
      { tip: "Inside a cluster, k9w:super-admin can edit runtime Security and Server settings live (stored in `k9w-settings`); deployment and Helm settings stay read-only and group tools need local mode.", need: "super-admin" },
    ],
    children: [
      {
        id: "users",
        title: "Users",
        summary: "Accounts and groups; every change needs a two-factor check from the last 5 minutes.",
        blocks: [
          {
            keys: [
              ["a", "Add a user; shows an enrollment link once"],
              ["e", "Edit groups", "super-admin"],
              ["s", "Disable or enable"],
              ["p", "New link for a new password"],
              ["t", "Reset two-factor: app, passkeys, recovery codes"],
              ["u", "Clear the sign-in waits (also `k9w user unlock`)"],
              ["x", "Sign the user out everywhere"],
              ["Ctrl-d", "Delete"],
              ["v", "Tree or flat list", "super-admin"],
              ["h l", "Fold, unfold a group", "super-admin"],
              ["n", "New group", "super-admin"],
              ["m", "Add members to the group; `a` there creates a new user", "super-admin"],
              ["i", "What each group and role can do, what its warnings mean, and what the columns show"],
              ["-", "Remove from the group", "super-admin"],
              ["D", "Delete an empty custom group", "super-admin"],
              ["/", "Filter"],
            ],
          },
          { text: "With the mouse: a user row has one `edit` button. It opens Edit user, with the account's groups, 2FA and status and these actions as a menu: `j` `k` move, `Enter` runs, a key works there too. A group row keeps `info`, `add member` and `delete`." },
          { h: "Columns" },
          { glossary: USER_COLUMNS },
          { text: "A k9w cluster admin sees only the accounts with rights on its clusters, and changes only those whose every right is one it could give.", need: "!super-admin" },
          { h: "How to add a person" },
          {
            need: "super-admin",
            steps: [
              "Press `a`, type the name and tick the groups.",
              "Send the link over a safe channel: it works once, for 72 hours, and you never learn the password.",
              "Check that the right person used it.",
            ],
          },
          {
            need: "!super-admin",
            steps: [
              "Press `a` and type the name.",
              "Pick one of your clusters, `viewer` or `editor`, and the namespaces (not `kube-system` or a protected one).",
              "Send the link over a safe channel: it works once, for 72 hours, and you never learn the password. The account has no group, only that row.",
            ],
          },
          { h: "How to add a group (local mode)", need: ["super-admin", "local"] },
          { steps: ["Press `n`.", "Name it (e.g. `team-a:dev`), pick view, edit, admin or cluster-admin, and the scope.", "k9w creates the RBAC binding; add people with `m`."], need: ["super-admin", "local"] },
          {
            need: "super-admin",
            list: [
              "The built-in groups (`k9w:viewer`, `k9w:editor`, `k9w:super-admin`) cannot be deleted, a user keeps at least one group, and you cannot change your own account here.",
              "`k9w user` on the server's host does the same from a shell.",
            ],
          },
          {
            list: [
              "A warning after a host name change: those users sign in with a code and add a passkey again.",
              "Given more rights, an account is signed out; if it had not finished enrolling, a new link is made to send again.",
            ],
          },
        ],
      },
      {
        id: "clusters",
        title: "Clusters",
        summary: "`:admin clusters`: add clusters and decide who may use them.",
        blocks: [
          {
            keys: [
              ["a", "Add: add a remote cluster", "super-admin"],
              ["e", "Edit: open the tabbed Edit cluster modal (General, Access, Metrics source, Alerts)", "super-admin"],
              ["e", "Edit: open the tabbed Edit cluster modal (General, Label & colour, Access, Metrics source read-only, Alerts)", "!super-admin"],
              ["x", "Access: open Edit cluster on the Access tab (who may use the cluster)"],
              ["m", "Label & colour: open Edit cluster on the General tab's Label & colour section (`k9w cluster look <id> --label PROD --color red` from a shell)"],
              ["p", "Metrics source: open Edit cluster on the Metrics source tab (Prometheus or VictoriaMetrics URL for right-sizing and AI metrics)", "super-admin"],
              ["p", "Metrics source: open Edit cluster on the Metrics source tab (see whether a source is set and its kind)", "!super-admin"],
              ["n", "Alerts: open Edit cluster on the Alerts tab (Telegram and Mattermost-compatible channels, bot tokens, delivery choice, rules and limits)", "super-admin"],
              ["n", "Alerts: open Edit cluster on the Alerts tab (switch, rules, limits and test message)", "!super-admin"],
              ["Shift-r", "Right-sizing: open Edit cluster on the General tab (the switch of this cluster, without a restart)", "super-admin"],
              ["t", "Test connection: probe the cluster for version, impersonation and warnings (also on the General tab)"],
              ["y", "RBAC YAML: open Edit cluster on the Access tab's RBAC YAML section (manifest to apply on the cluster)", "super-admin"],
              ["Ctrl-d", "Delete: remove a remote cluster (type the id)", "super-admin"],
              ["r", "Read again"],
              ["i", "Legend: what the columns and terms mean, on the page of the column under the mouse"],
              ["Enter", "Open: switch to the cluster"],
            ],
          },
          {
            need: "super-admin",
            text: "With the mouse: right-click a row for the action menu (`Open`, `Add`, `Edit`, `Test connection`, `Delete`). Each row also has an `edit` button opening the tabbed Edit cluster modal (`1`–`5` or `[` `]` switch tabs, `*` marks tabs with unsaved edits, clickable changed-tab pills jump to edits, `s` saves every changed tab at once, `d` discards, `Esc` closes). The notices above the table lead with the clusters they are about: a click on one moves the cursor to it.",
          },
          {
            need: "!super-admin",
            text: "With the mouse: right-click a row for the action menu (`Open`, `Edit`, `Test connection`). Each row also has an `edit` button opening the tabbed Edit cluster modal (`1`–`4` or `[` `]` switch tabs, `*` marks tabs with unsaved edits, clickable changed-tab pills jump to edits, `s` saves every changed tab at once, `d` discards, `Esc` closes). The notices above the table lead with the clusters they are about: a click on one moves the cursor to it.",
          },
          { h: "Columns" },
          { glossary: CLUSTER_COLUMNS },
          { h: "Terms" },
          { table: CLUSTER_TERMS },
          { h: "How to add a cluster", need: "super-admin" },
          {
            need: "super-admin",
            steps: [
              "Press `a`; give an id (it becomes `/c/<id>/`) and a name.",
              "Paste a kubeconfig and pick a context, or give a token or client certificate with server URL and CA.",
              "Press `Test`, then `Save`.",
              "Apply the RBAC YAML (`y`) on that cluster as its administrator.",
              "Open the access table (`x`) and give users or groups a role and namespaces.",
            ],
          },
          { h: "Access table" },
          {
            list: [
              "Roles: `viewer`, `editor`, `admin`, `cluster-admin`, on all namespaces or a list. A new row has `none` until you choose. A k9w cluster admin gives only `viewer` and `editor` in listed namespaces.",
              "Each saved namespace-scoped chip is checked live when the Access tab opens, after Save, and via `<Recheck>` (`r`, bypassing the 2-minute cache): `✓` ready, `⚠` impersonation not allowed or missing RoleBinding (with fix guidance), or `?` unknown.",
              "People not named do not see the cluster.",
              "`shared identity` (MODE column): the cluster's credentials cannot impersonate. Everyone uses the kubeconfig, k9w enforces the roles, and roles above what the kubeconfig can do are greyed out with the reason. A row marked `exceeds the kubeconfig's rights` is kept but capped.",
            ],
          },
          {
            need: "super-admin",
            list: [
              "`k9w:super-admin` is admin everywhere unless its row is changed.",
              "`cluster-admin` (a user or group, all namespaces) makes a k9w cluster admin of that cluster. Apply the RBAC YAML (`y`) afterwards, the primary cluster's too: the chart does not bind `k9w:cluster-admin`.",
              "In a Helm install, per-namespace rows impersonate `k9w:ns:<ns>:<role>`: on an in-cluster primary cluster with a known `rbac.accessNamespaces` list, the namespace picker only offers namespaces in `rbac.accessNamespaces` (marking missing ones `does not exist`, disabling namespace-scoped additions when empty while keeping all-namespaces rows available, and rejecting new rows outside the list with `400 namespace_not_in_helm`; existing rows whose namespace was later removed stay marked `⚠` and are preserved on Save). Add namespaces to `rbac.accessNamespaces` (`helm upgrade`) — or set `rbac.accessNamespaces: all-existing` (alone or in the list) to include existing namespaces at install/upgrade time via Helm `lookup`, excluding `kube-system`, `kube-public`, `kube-node-lease`, and the release namespace (never a wildcard; new namespaces require `helm upgrade`, and `lookup` returns nothing in `helm template`/dry-run) — and apply the RoleBindings from `y` (or set `rbac.accessBindings: true` for viewer and editor rows; never the release namespace). `rbac.accessNamespaces` only adds impersonation of namespace-scoped groups — it never limits `k9w:super-admin`, admin rows on all namespaces (`k9w:admin`), cluster admins (`k9w:cluster-admin`), or global viewer/editor rows.",
              "`out of date` means: apply the manifest again, then `Applied`.",
            ],
          },
          { warn: "A row on all namespaces includes `kube-system`. `insecure` is for throwaway clusters only.", need: "super-admin" },
          {
            need: "super-admin",
            list: [
              "Credentials that may `impersonate` k9w's user and the groups let the cluster's RBAC enforce each role; others give a shared identity, where the cluster's audit log shows only the kubeconfig's name. Credentials are never shown again.",
              "`exec` and `auth-provider` plugins, file paths, `proxy-url`, URL paths, internal addresses (`SSRF protection`) and the cluster k9w runs in are refused.",
              "The `default` row (k9w's own) edits its kubeconfig with a 60-second confirm. `k9w cluster` does the same from a shell.",
            ],
          },
          {
            list: [
              "Adding, editing and testing need two-factor; 5 tries a minute. A cluster going down or back is audited.",
              "Adding a cluster or changing its connection needs `k9w:super-admin`; a k9w cluster admin may rename, label and test its own.",
              "The label is shown in its colour in the header, the picker, `:about`, the overview's cluster block and the MARK column; there is no colour stripe.",
            ],
          },
          { h: "Alerts and channels" },
          {
            list: [
              "Each cluster can deliver alerts to Telegram, a Mattermost-compatible channel, or both, with per-kind rules and hourly limits.",
              "In a linked Telegram group, reply to any message with `/ask …` to ask about it. When several k9w bots share a group, name the bot (`/ask@<bot> …`, `/ask @<bot> …`, `/ask … @<bot>`, or `@<bot> …`) so only that bot answers. In a Mattermost-compatible channel, reply in the thread with `@<botname> ask …`.",
            ],
          },
          {
            need: "super-admin",
            list: [
              "Configure Telegram (bot token and group link) or a Mattermost-compatible channel: API URL (or bot gateway URL such as `https://bot-gateway.example.com`), optional WebSocket URL, 26-character Channel ID (channel menu > View Info, or link with `@<botname> link <code>`), and a write-only bot token.",
              "When several k9w Telegram bots share one group, make every k9w bot a group admin (no rights needed) or disable privacy mode in `@BotFather`: every form (`/ask@<bot>`, `/ask @<bot>`, `/ask … @<bot>`, `@<bot> …`) then reaches the named bot, and an unnamed `/ask …` is answered only by the bot users talked to last (in a fresh group, one bot only). Without group admin (privacy mode on), `/ask …` goes only to the bot that posted last and `/ask@<bot> …` with no space reaches a named bot.",
              "By default, Secret values are never sent in chat — paired users open one-time links in k9w instead. Super-admins can optionally enable auto-deleted inline Secret delivery in Telegram private chats or Mattermost DMs in Admin > Clusters > Edit > Alerts.",
            ],
          },
        ],
      },
      {
        id: "server",
        title: "Security and Server",
        summary: "The server settings you can change from the web.",
        need: "super-admin",
        blocks: [
          {
            keys: [
              ["j k", "Pick a setting"],
              ["Enter Space", "Edit or toggle"],
              ["r", "Remove the web value"],
              ["u", "Undo this row"],
              ["s", "Save (k9w restarts)"],
              ["d", "Discard"],
              ["Shift-c", "Confirm network settings"],
            ],
          },
          { warn: "After changing listen, external-url or trusted-proxies, press Confirm within 60 seconds or k9w rolls back. After external-url, sign in at the new address and confirm there." },
          { text: "Each row shows its value and source (default, env, flag, web). Saving shows a summary and asks for two-factor." },
        ],
      },
      {
        id: "ai",
        title: "AI",
        summary: "`:aiadmin`: providers, models, shared keys, who may use the assistant, and limits.",
        need: "super-admin",
        blocks: [
          {
            keys: [
              ["a", "Add a provider"],
              ["m", "Add a model"],
              ["L A", "Load the provider's models, add all"],
              ["c", "Check a model"],
              ["Enter", "Edit the row"],
              ["l u", "Limit for a group or a user (0 or empty: unlimited)"],
              ["w W", "Set or delete a shared key (applied at once)"],
              ["Ctrl-d", "Delete the row"],
              ["s d", "Save, discard"],
              ["r", "Back to the `--ai-config` file"],
            ],
          },
          {
            need: "super-admin",
            list: [
              "Edits apply on save, without a restart; only the fields you changed are stored as console overrides so untouched Helm `ai.config` fields continue to flow through on `helm upgrade`.",
              "Reset (`r`) returns configuration fields to Helm `ai.config` while keeping console API keys unless you explicitly choose to reset keys.",
              "Usage today is one count for all replicas. Set prices per model for cost estimates.",
              "If it says the assistant is off, turn on `feature-ai` (Helm `ai.enabled`).",
            ],
          },
          { warn: "Deleting a provider deletes its shared and personal keys when you save." },
        ],
      },
      {
        id: "backup",
        title: "Backup",
        summary: "`:backup`: the whole state in one encrypted file. `k9w:super-admin` only.",
        need: "super-admin",
        blocks: [
          {
            keys: [
              ["e", "Export a backup"],
              ["i", "Import and restore"],
              ["n", "Back up to object storage now"],
              ["j k", "Move across the rows and bucket backups"],
              ["Enter", "Edit a setting or run the row action (restore on a bucket backup)"],
              ["r", "Read the bucket again"],
              ["c", "Jump to the Object storage settings"],
              ["t", "Test the object storage values on screen", "local"],
              ["x", "Remove the web value (back to the flag or default)", "local"],
              ["u", "Undo this row", "local"],
              ["s", "Save object storage edits (k9w restarts for a moment)", "local"],
              ["d", "Discard the edits", "local"],
              ["Esc", "Close, back"],
            ],
          },
          { h: "How to export" },
          {
            steps: [
              "Press `e` and verify.",
              "Type a passphrase twice: at least 16 characters, 6 of them different.",
              "Choose whether to include AI conversations, and keep file and passphrase apart.",
            ],
          },
          { h: "How to restore" },
          {
            steps: [
              "Press `i`, pick the file, type its passphrase and read the preview (nothing is written yet).",
              "Type the namespace (`restore` in local mode) and verify again.",
              "Keep the safety backup that downloads first, until you checked the result.",
              "Everyone is signed out; sign in again.",
            ],
          },
          { warn: "A restore replaces everything and ends shells, logs and forwards. Restore only a file you trust. Without the passphrase a file cannot be opened." },
          {
            list: [
              "Accounts and credentials come back as they were: revoke again what you had revoked since.",
              "With another external URL, passkeys do not work: sign in with a code and add them again.",
              "Backups include object change history (`k9w-history-0..7`, including the Record Secret history switch) and right-sizing samples (`k9w-rightsizing`). Conversations are restored only if included; otherwise the stored ones are deleted. Helm values are shown, not applied.",
              "Files over 64 MiB need `k9w restore`.",
            ],
          },
          { h: "Scheduled backups" },
          { text: "With `backup.objectStorage.*` set, backups go to S3-compatible storage, encrypted to age public keys. To restore one you paste its secret key (`AGE-SECRET-KEY-1…`); it is not stored." },
          { h: "Object storage" },
          {
            need: "local",
            steps: [
              "Press `c` to jump to the Object storage rows on this page: endpoint, bucket, prefix, schedule, keep, age public keys, access key.",
              "Edit like Security and Server: Enter edits, `x` removes the web value, `u` undoes, `d` discards.",
              "Press `t` (or the ✓ row icon) to test the values on screen: a small object is written, listed and deleted.",
              "Press `s` (or `<s> Save`) to save; k9w restarts for a moment. The secret key is stored encrypted and never shown again.",
            ],
          },
          { text: "In a cluster the Object storage rows are read-only: the values come from the Helm chart, and the Helm values row lets you copy the snippet." },
          { warn: "Keep the age secret keys outside the cluster, two in two places: without one no backup opens." },
          { warn: "`helm uninstall` deletes everything k9w stored in the cluster (accounts, keys, clusters, conversations, statistics, its volumes). Back up first, or set `uninstall.keepData=true` with `helm upgrade` before you uninstall." },
        ],
      },
      {
        id: "stats",
        title: "Statistics",
        summary: "`:stats`: charts of use: assistant, sign-ins, audited actions and security events (UTC).",
        blocks: [
          {
            keys: [
              ["d w m", "24 hours, 7 days, 30 days"],
              ["r", "Read again"],
              ["j k", "Scroll"],
              ["Esc", "Back"],
            ],
          },
          { text: "Hover a bar for exact numbers. Cost is an estimate from the prices set on each model ([[ai]]). `Avg use / user` and `Time of use by user` count the time people are active in k9w: requests at most 5 minutes apart are one stretch, background refreshes do not count. Only counts and names are kept, never messages or secrets, for 90 days; without a volume or cluster they are lost at restart." },
          { text: "`Security events` counts likely attacks and sabotage: failed sign-ins and 2FA, requests refused by protection or roles, changes, shells and log reads the cluster refused (not reads of lists and objects), forged or dead sessions and other abnormal requests, bursts of deletes and refused assistant requests. An address or user is red when it crossed a threshold in 10 minutes (or deleted 10 things in 5); k9w then writes one `suspected_attack` line to the audit log. Click a row to see its events there. Nothing is blocked because of a mark; with Telegram alerts on (Admin > Clusters, `n`), the linked group is told.", need: "super-admin" },
          { text: "A k9w cluster admin sees the statistics of its clusters only.", need: "!super-admin" },
        ],
      },
      {
        id: "audit",
        title: "Audit log",
        summary: "Who did what, newest first.",
        blocks: [
          {
            keys: [
              ["/", "Search"],
              ["u c o", "Filter by user, action, outcome"],
              ["x", "Clear the filters"],
              ["Enter", "The whole event"],
              ["m", "Older events"],
            ],
          },
          {
            list: [
              "The first page refreshes every 5 seconds while at the top; the note above the table says what you see.",
              "In a cluster with one replica and a volume it is the audit file; without, the last 5000 events in memory.",
              "With several replicas it lists one replica's recent events. The full log is the pods' output or your `audit.webhook.url`.",
            ],
          },
          { text: "A k9w cluster admin sees the events of its clusters only.", need: "!super-admin" },
        ],
      },
    ],
  },
  {
    id: "themes",
    title: "Themes",
    summary: "Dark and light themes, kept with your account.",
    blocks: [
      {
        keys: [
          [":theme", "Picker: `j` `k` preview, `/` filter, `Enter` keep, `Esc` back"],
          ["a", "In the picker: use it for Auto (dark or light), or click `auto` on the row"],
          [":theme dracula", "Set one directly"],
          [":theme auto", "Follow the system setting (the default is k9s)"],
          [":theme auto dracula solarized-light", "Auto with your dark and light themes"],
        ],
      },
      { text: "For display timezone, start page, line wrap and resetting your preferences to defaults, open Profile › Preferences (`:profile prefs`, [[profile]])." },
    ],
  },
  {
    id: "faq",
    title: "Questions",
    summary: "Short answers to what people ask first.",
    blocks: [
      { h: "I am new, where do I start?" },
      { text: "[[tasks]], then press `?` on every screen." },
      { h: "Why can't I sign in?", need: "login" },
      { text: "Wait as the screen says, or ask an administrator to clear it. Over plain `http://` Safari does not keep the sign-in: use HTTPS, Chrome or Firefox.", need: "login" },
      { h: "Why does the guide not show everything?" },
      { text: "It shows what you can do: parts that need a higher role, anywhere you have one, or a feature that is off on this server are left out. The line under the contents says so." },
      { h: "Why can't I see a cluster or namespace?" },
      { text: "The access table does not give it to you. Check with `:can-i` and ask your administrator." },
      { h: "Why is a key missing from the header?" },
      { text: "The server turned it off, your role is `[RO]`, or the resource does not support it. `?` says which." },
      { h: "Why does Esc say there is nothing to go back to?" },
      { text: "The view started a new stack. Use the browser's Back button or `:`." },
      { h: "How do I quit?" },
      { text: "Close the tab. `:logout` ends your session." },
      { h: "Does it matter that k9w runs several replicas?" },
      { text: "Hardly: sign-ins, lockouts, forwards, statistics, limits and conversations are shared. Only an answer being written is lost if its replica stops." },
      { h: "Why w and not ctrl-w?" },
      { text: "Browsers use `ctrl-w` to close the tab." },
      { h: "CPU and MEM say n/a?" },
      { text: "No metrics-server (or it is not ready), or the identity k9w uses for the cluster may not read node metrics (RBAC on `metrics.k8s.io`). The header keeps the CPU and Memory charts, empty and marked n/a, with a dim \"no metrics\" line under them: hover it, or click its `(?)`, for the reason." },
      { h: "Which version is this?" },
      { text: "`:about` shows version, license and repository; `s` there opens it." },
    ],
  },
];
