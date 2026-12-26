// Single source of truth for key bindings. The header hints and the "?"
// overlay are generated from this table, per view.

export type Action =
  | "down"
  | "up"
  | "top"
  | "bottom"
  | "pageDown"
  | "pageUp"
  | "left"
  | "right"
  | "filter"
  | "command"
  | "select"
  | "escape"
  | "wide"
  | "help"
  | "diag"
  | "describe"
  | "yaml"
  | "bookmark"
  | "bookmarkRename"
  | "bookmarkDelete"
  | "logs"
  | "prefix"
  | "prevLogs"
  | "shell"
  | "debug"
  | "nodeDebug"
  | "portForward"
  | "sortName"
  | "sortAge"
  | "sortStatus"
  | "sortReady"
  | "sortRestarts"
  | "sortCpu"
  | "sortMem"
  | "allLogs"
  | "nsFav"
  | "searchNext"
  | "searchPrev"
  | "autoscroll"
  | "timestamps"
  | "wrap"
  | "clear"
  | "copy"
  | "mark"
  | "save"
  | "columnLock"
  | "saveAll"
  | "fullScreen"
  | "tail"
  | "leave"
  | "edit"
  | "delete"
  | "kill"
  | "scale"
  | "restart"
  | "decode"
  | "apply"
  | "exWrite"
  | "exWriteQuit"
  | "exQuit"
  | "reveal"
  | "values"
  | "history"
  | "changes"
  | "restore"
  | "rollback"
  | "cordon"
  | "uncordon"
  | "drain"
  | "setImage"
  | "trigger"
  | "suspend"
  | "undo"
  | "rightsize"
  | "rsRefresh"
  | "rsPeriod"
  | "rsTab"
  | "rsGroup"
  | "rsOptions"
  | "rsExport"
  | "rules"
  | "jumpOwner"
  | "xray"
  | "traffic"
  | "tmView"
  | "tmWindow"
  | "tmFailing"
  | "tmFocus"
  | "tmHops"
  | "tmGroup"
  | "tmNs"
  | "tmOthers"
  | "tmImage"
  | "tmCopy"
  | "tmReset"
  | "tmRefresh"
  | "userAdd"
  | "roleInfo"
  | "clusterAdd"
  | "clusterEdit"
  | "clusterAccess"
  | "clusterLook"
  | "clusterMetrics"
  | "clusterAlerts"
  | "clusterSizing"
  | "clusterTest"
  | "clusterRbac"
  | "clusterRefresh"
  | "clusterInfo"
  | "clusterDelete"
  | "userGroups"
  | "userToggle"
  | "userPassword"
  | "userReset2fa"
  | "userRevoke"
  | "userUnlock"
  | "userDelete"
  | "ai"
  | "aiSend"
  | "aiStop"
  | "aiPick"
  | "aiYes"
  | "aiNo"
  | "aiForce"
  | "aiNew"
  | "aiModel"
  | "aiSize"
  | "aiChip"
  | "aiCite"
  | "aiTools"
  | "aiInput"
  | "aiView"
  | "groupAdd"
  | "groupMembers"
  | "memberRemove"
  | "groupDelete"
  | "treeToggle"
  | "collapse"
  | "expand"
  | "pulseNext"
  | "pulseNs"
  | "pulseRange"
  | "ovBlock"
  | "ovNext"
  | "ovRefresh"
  | "ovReason"
  | "adminSection"
  | "adminFocus"
  | "adminConfirm"
  | "profileSection"
  | "profileFocus"
  | "auditUser"
  | "auditAction"
  | "auditOutcome"
  | "auditClear"
  | "auditMore"
  | "secretHistory"
  | "settingEdit"
  | "settingReset"
  | "settingUndo"
  | "settingSave"
  | "settingDiscard"
  | "statsDay"
  | "statsWeek"
  | "statsMonth"
  | "statsRefresh"
  | "statsTab"
  | "statsSort"
  | "statsOlder"
  | "statsDelete"
  | "backupExport"
  | "backupImport"
  | "backupRun"
  | "backupRefresh"
  | "backupConfigure"
  | "backupTest"
  | "aiaEdit"
  | "aiaAdd"
  | "aiaModel"
  | "aiaDelete"
  | "aiaKey"
  | "aiaKeyDelete"
  | "aiaCheck"
  | "aiaGroupRow"
  | "aiaUserRow"
  | "aiaSave"
  | "aiaDiscard"
  | "aiaLoad"
  | "aiaAddAll"
  | "aiaReset"
  | "markRow"
  | "markRange"
  | "markAll"
  | "markClear"
  | "termTab"
  | "termStep"
  | "termClose"
  | "termSplit"
  | "termPane"
  | "termNew"
  | "alSilence"
  | "alAsk"
  | "alOpen"
  | "alMode"
  | "alSeverity"
  | "alState"
  | "alRefresh"
  | "secScan"
  | "secOpen"
  | "secEdit"
  | "secAccept"
  | "secAsk"
  | "secTab"
  | "secSeverity"
  | "secRefresh"
  | "secExport"
  | "retry";

/**
 * Key contexts. A view enables a set of them:
 * - global: ":" and "?" (every view except a running shell)
 * - nav: cursor/scroll movement
 * - table: filter, select, back, wide, sort
 * - res: describe / YAML and bookmark (resource lists)
 * - bookmarks: the bookmarks list (:bm)
 * - nsKeys: 0-9 namespace favourites (top-level namespaced lists)
 * - marks: marking rows for a bulk action (resource lists, not Helm releases): space, ctrl-space, ctrl-a, ctrl-\
 * - pod: logs / previous logs / shell / debug (pods and containers)
 * - alllogs: logs of all containers of a pod (pod and container lists)
 * - usage: sort by CPU and MEM (pod and node lists)
 * - wlogs: logs of all the pods (workload and service lists)
 * - mlogs: the extra keys of that aggregated log view
 * - text: search, wrap and sideways scroll in describe/YAML
 * - logs: log view toggles
 * - ended: a finished shell session
 * - shell: a shell view that is starting or running (keys outside the terminal)
 * - term: the terminal area (:term), its tabs and panes. Alt chords, read even while the terminal
 *   has the keyboard (the area's own listener; keyName() leaves Alt to the browser)
 * - edit, delete, kill, scale, restart, secret: write actions for the resource (D.2);
 *   bound even when the server disables them, so the key can say so
 * - editor: the YAML editor, with focus outside CodeMirror (inside, CodeMirror maps the same keys)
 * - reveal: a Secret view waiting for the user to ask for the values
 * - node, image, cronjob: the D.3 write actions of nodes (cordon, uncordon, drain), of the
 *   workloads and pods whose images can be changed, and of CronJobs (trigger, suspend)
 * - rollout: a workload list with a rollout history (a read); rollouthist: that history (roll back)
 * - helm: the Helm release list (values, history); helmhist: a release's history;
 *   hvalues: the values view (toggle all values)
 * - owner: shift-j jumps to the controlling owner of the row; xray: shift-x opens the tree of
 *   the workload, pod or service under the cursor (k9s :xray)
 * - users: account and group administration (:users, members of k9w:super-admin or k9w cluster admins); u clears sign-in waits; the groups tree keys n m - D v h l
 * - clusters: the Clusters section of the admin console (add, edit, test, delete; Enter opens the cluster)
 * - pulses: the Pulses dashboard (:pulses): Tab / Shift-Tab and the arrows move, n picks the namespace (0-9 via nsKeys), t cycles the time range, Enter opens
 * - overview: the cluster overview (:overview, the page k9w opens on): a summary of cards; 1-4 or Enter on the focused card (Tab / Shift-Tab) open one in full (a click only focuses); there Enter opens the row, d describes, / filters, c cycles the reason, r reads again
 * - assist: "a" opens the assistant; added by the app to table, describe/YAML and logs views
 *   when the server has the assistant on
 * - ai: inside the assistant (panel or :ai view); its keys are handled by the assistant itself,
 *   because most of them mean something else while the input has focus
 * - admin: the admin console (:admin): section keys, Tab between sidebar and content;
 *   adminSide: the sidebar has the focus; audit: the audit log; settings: the Security and Server forms;
 *   aiadmin: the AI section (providers, keys, limits); stats: the Statistics section (range d w m, refresh r);
 *   statsTabs: its tabs in the admin console ([ / ]); statsList: the Users and Refused lists (/ filter);
 *   statsUsers: s / shift-s sort; statsEvents: o loads older records; statsUser: ctrl-d deletes a user's records (super-admin);
 *   backup: the Backup section (e export, i import / restore, n run a backup to object storage now, Enter edit / activate / restore from bucket, r refresh, c jump to object storage, t test storage, s save, d discard, u undo, x remove web value)
 * - profile: the personal profile page (:profile): section keys, Tab between sidebar and content, Esc back;
 *   profileSide: the sidebar has the focus (Enter opens the section)
 * - pf: port forward (shift-f) on pods, containers and services, when the server has it on;
 *   pfview: the list of the person's own forwards (:pf)
 * - alertsview: the alerts of the cluster (:alerts): d details, s silence, a ask the assistant, o open the object, m alerts or groups, v severity, t state, r read again
 * - rightsizing: the right-sizing view ([ / ] the tabs Workloads, Volumes, Nodes, Projection; 0-9 namespaces; u applies a suggestion, d describes the workload, p cycles the period, v groups, o options, x exports, r reads again)
 */
export type KeyCtx =
  | "global"
  | "nav"
  | "table"
  | "res"
  | "bookmarks"
  | "nsKeys"
  | "marks"
  | "pod"
  | "alllogs"
  | "usage"
  | "wlogs"
  | "mlogs"
  | "text"
  | "logs"
  | "ended"
  | "shell"
  | "term"
  | "edit"
  | "delete"
  | "kill"
  | "scale"
  | "restart"
  | "secret"
  | "editor"
  | "reveal"
  | "node"
  | "image"
  | "cronjob"
  | "rollout"
  | "rollouthist"
  | "changes"
  | "changeshist"
  | "helm"
  | "helmhist"
  | "hvalues"
  | "rbac"
  | "owner"
  | "xray"
  | "users"
  | "clusters"
  | "pulses"
  | "overview"
  | "assist"
  | "ai"
  | "admin"
  | "adminSide"
  | "profile"
  | "profileSide"
  | "profilePrefs"
  | "audit"
  | "settings"
  | "secretHistory"
  | "aiadmin"
  | "stats"
  | "statsTabs"
  | "statsList"
  | "statsUsers"
  | "statsEvents"
  | "statsUser"
  | "backup"
  | "pf"
  | "pfview"
  | "alertsview"
  | "rightsizing"
  | "traffic"
  | "trafficview"
  | "securityview"
  | "retry";

export type HelpGroup = "resource" | "general" | "navigation";

export interface Binding {
  /** Normalized key names, see keyName(). The first one is shown in hints. */
  keys: string[];
  action: Action;
  help: string;
  /** Short 1-3 word label for header hint columns when help is longer. */
  hintLabel?: string;
  /** Optional longer explanation shown in a menu info popover on hover or selection. */
  info?: string;
  ctx: KeyCtx;
  group: HelpGroup;
  /** Shown in the header hint columns. */
  hint?: boolean;
}

/** Closes a running shell. Ctrl-Shift-X: terminal programs cannot tell it from Ctrl-x, browsers do not reserve it. */
export const SHELL_EXIT = "C-S-x";

const digits = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => String(from + i));
const digitsAlt = (from: number, to: number) => digits(from, to).map((d) => `A-${d}`);

export const BINDINGS: readonly Binding[] = [
  // navigation
  { keys: ["j", "ArrowDown"], action: "down", help: "Down", ctx: "nav", group: "navigation" },
  { keys: ["k", "ArrowUp"], action: "up", help: "Up", ctx: "nav", group: "navigation" },
  { keys: ["g", "Home"], action: "top", help: "Top", ctx: "nav", group: "navigation" },
  { keys: ["G", "End"], action: "bottom", help: "Bottom", ctx: "nav", group: "navigation" },
  { keys: ["C-f", "PageDown"], action: "pageDown", help: "Page down", ctx: "nav", group: "navigation" },
  { keys: ["C-b", "PageUp"], action: "pageUp", help: "Page up", ctx: "nav", group: "navigation" },
  // global
  { keys: [":"], action: "command", help: "Command", ctx: "global", group: "general" },
  { keys: ["?"], action: "help", help: "Help", ctx: "global", group: "general", hint: true },
  { keys: ["!"], action: "diag", help: "Cluster diagnostic", ctx: "global", group: "general" },
  // tables
  { keys: ["/"], action: "filter", help: "Filter (regex; ! inverts, -r, -l labels, -f fuzzy)", ctx: "table", group: "general" },
  { keys: ["Enter"], action: "select", help: "View", ctx: "table", group: "resource" },
  { keys: ["Escape"], action: "escape", help: "Back / clear filter", ctx: "table", group: "general" },
  // k9s uses Ctrl-w, which browsers reserve for closing the tab.
  { keys: ["w"], action: "wide", help: "Toggle wide", ctx: "table", group: "general" },
  { keys: ["N"], action: "sortName", help: "Sort Name", ctx: "table", group: "resource" },
  { keys: ["A"], action: "sortAge", help: "Sort Age", ctx: "table", group: "resource" },
  { keys: ["S"], action: "sortStatus", help: "Sort Status", ctx: "table", group: "resource" },
  { keys: ["R"], action: "sortReady", help: "Sort Ready", ctx: "table", group: "resource" },
  { keys: ["T"], action: "sortRestarts", help: "Sort Restarts", ctx: "table", group: "resource" },
  { keys: ["C"], action: "sortCpu", help: "Sort CPU", ctx: "usage", group: "resource" },
  { keys: ["M"], action: "sortMem", help: "Sort Memory", ctx: "usage", group: "resource" },
  // marked rows (k9s: space, ctrl-space, ctrl-\); ctrl-a marks all the rows shown. The write keys then act on the marks.
  { keys: [" "], action: "markRow", help: "Mark / unmark", hintLabel: "Mark", ctx: "marks", group: "general", hint: true },
  { keys: ["C- "], action: "markRange", help: "Mark from the last mark to here", ctx: "marks", group: "general" },
  { keys: ["C-a"], action: "markAll", help: "Mark all rows shown", ctx: "marks", group: "general" },
  { keys: ["C-\\"], action: "markClear", help: "Clear the marks", ctx: "marks", group: "general" },
  { keys: ["d"], action: "describe", help: "Describe", ctx: "res", group: "resource", hint: true },
  { keys: ["y"], action: "yaml", help: "YAML", ctx: "res", group: "resource", hint: true },
  { keys: ["B"], action: "bookmark", help: "Bookmark this view", ctx: "res", group: "general" },
  { keys: ["r"], action: "bookmarkRename", help: "Rename", ctx: "bookmarks", group: "resource", hint: true },
  { keys: ["C-d", "Delete"], action: "bookmarkDelete", help: "Delete", ctx: "bookmarks", group: "resource", hint: true },
  { keys: digits(0, 9), action: "nsFav", help: "Namespace favourite (0 = all)", ctx: "nsKeys", group: "general" },
  { keys: ["l"], action: "logs", help: "Logs", ctx: "pod", group: "resource", hint: true },
  { keys: ["p"], action: "prevLogs", help: "Logs Previous", hintLabel: "Logs prev", ctx: "pod", group: "resource", hint: true },
  { keys: ["s"], action: "shell", help: "Shell", ctx: "pod", group: "resource", hint: true },
  { keys: ["D"], action: "debug", help: "Debug", ctx: "pod", group: "resource", hint: true },
  // k9s has no key for this (its logs view switches containers); shift-l is free in lists.
  { keys: ["L"], action: "allLogs", help: "Logs (all containers)", hintLabel: "Logs (all)", ctx: "alllogs", group: "resource", hint: true },
  { keys: ["l"], action: "logs", help: "Logs (all pods)", hintLabel: "Logs (pods)", ctx: "wlogs", group: "resource", hint: true },
  // port forward (k9s shift-f), and its list (:pf, where ctrl-d stops one)
  { keys: ["F"], action: "portForward", help: "Port-Forward", ctx: "pf", group: "resource", hint: true },
  { keys: ["C-d", "Delete"], action: "delete", help: "Stop", ctx: "pfview", group: "resource", hint: true },
  // the alerts of the cluster (:alerts): groups or alerts from Alertmanager API v2
  { keys: ["d"], action: "describe", help: "Details: labels, annotations, receivers, what silences or inhibits it", hintLabel: "Details", ctx: "alertsview", group: "resource", hint: true },
  { keys: ["s"], action: "alSilence", help: "Silence the alert (a new silence with its labels)", hintLabel: "Silence", ctx: "alertsview", group: "resource", hint: true },
  { keys: ["a"], action: "alAsk", help: "Ask the assistant about the alert", hintLabel: "Ask AI", ctx: "alertsview", group: "resource", hint: true },
  { keys: ["o"], action: "alOpen", help: "Open the object of the alert", hintLabel: "Object", ctx: "alertsview", group: "resource", hint: true },
  { keys: ["m"], action: "alMode", help: "Show alerts or alert groups", hintLabel: "Groups", ctx: "alertsview", group: "resource", hint: true },
  { keys: ["v"], action: "alSeverity", help: "Filter by severity (cycle)", hintLabel: "Severity", ctx: "alertsview", group: "general", hint: true },
  { keys: ["t"], action: "alState", help: "Filter by state: active, silenced, inhibited (cycle)", hintLabel: "State", ctx: "alertsview", group: "general", hint: true },
  { keys: ["r"], action: "alRefresh", help: "Read the alerts again", ctx: "alertsview", group: "general" },
  // security check (:security): d/Enter details, s scan, o open, e edit, x accept/end, a ask AI, [ / ] tabs, v severity, r refresh, E export
  { keys: ["d"], action: "describe", help: "Details of the finding: risk, evidence, chain, fix and verification", hintLabel: "Details", ctx: "securityview", group: "resource", hint: true },
  { keys: ["o"], action: "secOpen", help: "Open the object of the finding", hintLabel: "Object", ctx: "securityview", group: "resource", hint: true },
  { keys: ["e"], action: "secEdit", help: "Edit the object with the YAML editor", hintLabel: "Edit", ctx: "securityview", group: "resource", hint: true },
  { keys: ["x"], action: "secAccept", help: "Accept the risk or end an acceptance", hintLabel: "Accept", ctx: "securityview", group: "resource", hint: true },
  { keys: ["a"], action: "secAsk", help: "Ask the assistant about the finding", hintLabel: "Ask AI", ctx: "securityview", group: "resource", hint: true },
  { keys: ["s"], action: "secScan", help: "Start a security scan now", hintLabel: "Scan", ctx: "securityview", group: "general", hint: true },
  { keys: ["]", "["], action: "secTab", help: "Next / previous tab", hintLabel: "Next/prev tab", ctx: "securityview", group: "navigation", hint: true },
  { keys: ["v"], action: "secSeverity", help: "Filter by severity (cycle)", hintLabel: "Severity", ctx: "securityview", group: "general", hint: true },
  { keys: ["r"], action: "secRefresh", help: "Read the report again", ctx: "securityview", group: "general" },
  { keys: ["E"], action: "secExport", help: "Export the security report as HTML or Word", ctx: "securityview", group: "general" },
  { keys: ["h", "ArrowLeft"], action: "collapse", help: "Collapse the problem", ctx: "securityview", group: "navigation" },
  { keys: ["l", "ArrowRight"], action: "expand", help: "Expand the problem", ctx: "securityview", group: "navigation" },
  // write actions (k9s keys). Browsers let a page take Ctrl-d (bookmark) and Ctrl-k (search).
  { keys: ["u"], action: "rightsize", help: "Apply", ctx: "rightsizing", group: "resource", hint: true },
  { keys: ["d"], action: "describe", help: "Describe", ctx: "rightsizing", group: "resource", hint: true },
  { keys: ["p"], action: "rsPeriod", help: "Period", ctx: "rightsizing", group: "resource", hint: true },
  { keys: ["r"], action: "rsRefresh", help: "Read again", ctx: "rightsizing", group: "resource", hint: true },
  { keys: ["]", "["], action: "rsTab", help: "Next / previous tab", hintLabel: "Next/prev tab", ctx: "rightsizing", group: "navigation", hint: true },
  { keys: ["v"], action: "rsGroup", help: "Group the rows: all, by namespace, by StorageClass (volumes)", hintLabel: "Group rows", ctx: "rightsizing", group: "resource", hint: true },
  { keys: ["o"], action: "rsOptions", help: "Options: headroom, horizon, machine size, target utilisation", hintLabel: "Options", ctx: "rightsizing", group: "resource", hint: true },
  { keys: ["x"], action: "rsExport", help: "Export the report: XLSX or CSV", hintLabel: "Export", ctx: "rightsizing", group: "resource", hint: true },

  { keys: ["e"], action: "edit", help: "Edit", ctx: "edit", group: "resource", hint: true },
  { keys: ["C-d", "Delete"], action: "delete", help: "Delete", ctx: "delete", group: "resource", hint: true },
  { keys: ["C-k"], action: "kill", help: "Kill", ctx: "kill", group: "resource", hint: true },
  { keys: ["s"], action: "scale", help: "Scale", ctx: "scale", group: "resource", hint: true },
  { keys: ["r"], action: "restart", help: "Restart", ctx: "restart", group: "resource", hint: true },
  { keys: ["x"], action: "decode", help: "Decode", ctx: "secret", group: "resource", hint: true },
  { keys: ["Enter", "x"], action: "reveal", help: "Reveal the values", hintLabel: "Reveal", ctx: "reveal", group: "resource", hint: true },
  // nodes, images, rollouts and CronJobs (c u shift-r on nodes, i set image,
  // t trigger, s suspend or resume). k9s has no rollout history key; h is free in lists.
  { keys: ["c"], action: "cordon", help: "Cordon", ctx: "node", group: "resource", hint: true },
  { keys: ["u"], action: "uncordon", help: "Uncordon", ctx: "node", group: "resource", hint: true },
  { keys: ["R"], action: "drain", help: "Drain", ctx: "node", group: "resource", hint: true },
  { keys: ["D"], action: "nodeDebug", help: "Debug node", ctx: "node", group: "resource", hint: true },
  { keys: ["i"], action: "setImage", help: "Set image", ctx: "image", group: "resource", hint: true },
  { keys: ["t"], action: "trigger", help: "Trigger", ctx: "cronjob", group: "resource", hint: true },
  { keys: ["s"], action: "suspend", help: "Suspend / Resume", ctx: "cronjob", group: "resource", hint: true },
  { keys: ["h"], action: "history", help: "Rollout history", ctx: "rollout", group: "resource", hint: true },
  { keys: ["r"], action: "undo", help: "Roll back to...", ctx: "rollouthist", group: "resource", hint: true },
  // the change history of an object (shift-h), and in it the restore of a version
  { keys: ["H"], action: "changes", help: "Change history", ctx: "changes", group: "resource", hint: true },
  { keys: ["r"], action: "restore", help: "Restore...", ctx: "changeshist", group: "resource", hint: true },
  // Helm (the k9s keys: v values, r history, Enter values; d notes, y manifest, ctrl-d uninstall)
  { keys: ["v"], action: "values", help: "Values", ctx: "helm", group: "resource", hint: true },
  { keys: ["r"], action: "history", help: "History", ctx: "helm", group: "resource", hint: true },
  { keys: ["r"], action: "rollback", help: "Rollback to...", ctx: "helmhist", group: "resource", hint: true },
  { keys: ["v"], action: "values", help: "Toggle All Values", hintLabel: "All values", ctx: "hvalues", group: "resource", hint: true },
  // RBAC: (Cluster)RoleBindings open the rules of their role (Enter on a role does it too)
  { keys: ["r"], action: "rules", help: "Rules of the role", hintLabel: "Rules", ctx: "rbac", group: "resource", hint: true },
  // related objects (shift-j, and k9s :xray as a key)
  { keys: ["J"], action: "jumpOwner", help: "Jump to owner", ctx: "owner", group: "resource" },
  { keys: ["X"], action: "xray", help: "XRay (related resources)", hintLabel: "XRay", ctx: "xray", group: "resource", hint: true },
  { keys: ["V"], action: "traffic", help: "Traffic map", ctx: "traffic", group: "resource", hint: true },
  // traffic map (:traffic / :tm)
  { keys: ["v"], action: "tmView", help: "Table / graph", hintLabel: "Graph", ctx: "trafficview", group: "resource", hint: true },
  { keys: ["t"], action: "tmWindow", help: "Window (15m, 1h, 24h, 7d)", hintLabel: "Window", ctx: "trafficview", group: "resource", hint: true },
  { keys: ["e"], action: "tmFailing", help: "Only failing", hintLabel: "Failing", ctx: "trafficview", group: "resource", hint: true },
  { keys: ["f"], action: "tmFocus", help: "Focus object", hintLabel: "Focus", ctx: "trafficview", group: "resource", hint: true },
  { keys: ["h"], action: "tmHops", help: "Hops (1 / 2)", hintLabel: "Hops", ctx: "trafficview", group: "resource", hint: true },
  { keys: ["n"], action: "tmNs", help: "Show / hide namespaces", hintLabel: "Namespaces", ctx: "trafficview", group: "resource", hint: true },
  { keys: ["o"], action: "tmOthers", help: "Calls with other namespaces on / off", hintLabel: "Other ns", ctx: "trafficview", group: "resource", hint: true },
  { keys: ["b"], action: "tmGroup", help: "Graph by namespace / by role", hintLabel: "Group by", ctx: "trafficview", group: "resource", hint: true },
  { keys: ["i"], action: "tmImage", help: "Save the graph as an image", hintLabel: "Image", ctx: "trafficview", group: "resource", hint: true },
  { keys: ["c"], action: "tmCopy", help: "Copy the graph as an image", hintLabel: "Copy image", ctx: "trafficview", group: "resource" },
  { keys: ["u"], action: "tmReset", help: "Undo moved panels and cards", hintLabel: "Reset layout", ctx: "trafficview", group: "resource" },
  { keys: ["d"], action: "describe", help: "Describe", ctx: "trafficview", group: "resource", hint: true },
  { keys: ["r"], action: "tmRefresh", help: "Read again", ctx: "trafficview", group: "general", hint: true },
  // account administration
  { keys: ["a"], action: "userAdd", help: "Add user", ctx: "users", group: "resource", hint: true },
  { keys: ["e"], action: "userGroups", help: "Edit groups", ctx: "users", group: "resource", hint: true },
  { keys: ["s"], action: "userToggle", help: "Disable / Enable", ctx: "users", group: "resource", hint: true },
  { keys: ["p"], action: "userPassword", help: "Reset password", ctx: "users", group: "resource", hint: true },
  { keys: ["t"], action: "userReset2fa", help: "Reset 2FA", ctx: "users", group: "resource", hint: true },
  { keys: ["x"], action: "userRevoke", help: "End sessions", ctx: "users", group: "resource", hint: true },
  { keys: ["u"], action: "userUnlock", help: "Clear sign-in waits", ctx: "users", group: "resource", hint: true },
  { keys: ["C-d", "Delete"], action: "userDelete", help: "Delete", ctx: "users", group: "resource", hint: true },
  // assistant: "a" in a view opens (or focuses) the panel; inside it the keys below
  { keys: ["a"], action: "ai", help: "Assistant", ctx: "assist", group: "general", hint: true },
  { keys: ["Enter"], action: "aiSend", help: "Send (shift-enter: new line)", hintLabel: "Send", ctx: "ai", group: "general", hint: true },
  { keys: ["Escape"], action: "escape", help: "Leave the input", hintLabel: "Leave input", ctx: "ai", group: "general", hint: true },
  { keys: ["C-c"], action: "aiStop", help: "Stop, clear the input, or close", hintLabel: "Stop / close", ctx: "ai", group: "general", hint: true },
  { keys: digits(1, 4), action: "aiPick", help: "Answer with option 1-4 (empty input)", ctx: "ai", group: "resource" },
  { keys: ["y"], action: "aiYes", help: "Confirm the proposal (input not focused)", hintLabel: "Confirm", ctx: "ai", group: "resource", hint: true },
  { keys: ["n"], action: "aiNo", help: "Reject the proposal (input not focused)", hintLabel: "Reject", ctx: "ai", group: "resource", hint: true },
  { keys: ["f"], action: "aiForce", help: "Force apply after a field conflict (proposal)", ctx: "ai", group: "resource" },
  { keys: ["C-l"], action: "aiNew", help: "New conversation", hintLabel: "New chat", ctx: "ai", group: "general", hint: true },
  // The ctrl form first: hints show it, and it also works while the input has the focus.
  { keys: ["C-o", "m"], action: "aiModel", help: "Choose the model", hintLabel: "Model", ctx: "ai", group: "general", hint: true },
  { keys: ["C-e", "z"], action: "aiSize", help: "Panel / full screen", hintLabel: "Panel / full", ctx: "ai", group: "general", hint: true },
  { keys: ["x"], action: "aiChip", help: "Drop the context chip", ctx: "ai", group: "general" },
  { keys: ["q"], action: "aiCite", help: "Ask about the selected text of the transcript (input not focused)", ctx: "ai", group: "general" },
  { keys: ["t"], action: "aiTools", help: "Show or hide the steps of the answers", ctx: "ai", group: "general" },
  { keys: ["i"], action: "aiInput", help: "Type a message", ctx: "ai", group: "general" },
  { keys: ["Tab"], action: "aiView", help: "Next pane: the view, then back here (Shift-Tab: next model)", ctx: "ai", group: "general" },
  { keys: ["a"], action: "ai", help: "Close the panel", ctx: "ai", group: "general" },
  // "n" (new group), not "g": "g" is "top" in the nav context and a key may be bound once per view.
  { keys: ["n"], action: "groupAdd", help: "Add group", ctx: "users", group: "resource", hint: true },
  { keys: ["m"], action: "groupMembers", help: "Add members to group", ctx: "users", group: "resource", hint: true },
  { keys: ["-"], action: "memberRemove", help: "Remove from group", ctx: "users", group: "resource", hint: true },
  { keys: ["D"], action: "groupDelete", help: "Delete group", ctx: "users", group: "resource", hint: true },
  // No hint for these two: they are about the whole table and have their button above it.
  { keys: ["v"], action: "treeToggle", help: "Tree / flat", ctx: "users", group: "resource" },
  { keys: ["i"], action: "roleInfo", help: "What a group can do", ctx: "users", group: "resource" },
  { keys: ["h", "ArrowLeft"], action: "collapse", help: "Collapse group", ctx: "users", group: "navigation" },
  { keys: ["l", "ArrowRight"], action: "expand", help: "Expand group", ctx: "users", group: "navigation" },
  // Pulses dashboard (:pulses); 0-9 come from nsKeys, arrows and j k from nav
  { keys: ["n"], action: "pulseNs", help: "Choose the namespace (all, or one)", hintLabel: "Namespace", ctx: "pulses", group: "navigation", hint: true },
  { keys: ["t"], action: "pulseRange", help: "Time range (20m, 1h, 6h, 24h)", hintLabel: "Time range", ctx: "pulses", group: "general", hint: true },
  { keys: ["Tab"], action: "pulseNext", help: "Next tile (Shift-Tab: previous)", hintLabel: "Next tile", ctx: "pulses", group: "navigation", hint: true },
  { keys: ["h", "ArrowLeft"], action: "left", help: "Tile to the left", ctx: "pulses", group: "navigation" },
  { keys: ["l", "ArrowRight"], action: "right", help: "Tile to the right", ctx: "pulses", group: "navigation" },
  { keys: ["Enter"], action: "select", help: "Open the tile's resource", hintLabel: "Open", ctx: "pulses", group: "resource", hint: true },
  { keys: ["Escape"], action: "escape", help: "Back", ctx: "pulses", group: "general", hint: true },
  // cluster overview (:overview, the landing page); j k g G and the page keys come from the nav context
  { keys: digits(1, 4), action: "ovBlock", help: "Open in full: 1 Needs attention, 2 Namespaces, 3 Cluster & nodes, 4 Events & changes", ctx: "overview", group: "navigation" },
  { keys: ["Tab"], action: "ovNext", help: "Next block: the next card, in a detail the next detail (Shift-Tab: previous)", hintLabel: "Next block", ctx: "overview", group: "navigation", hint: true },
  { keys: ["Enter"], action: "select", help: "Open: the focused card in full; in a detail the object in its list, a namespace's pods, the nodes", hintLabel: "Open", ctx: "overview", group: "resource", hint: true },
  { keys: ["d"], action: "describe", help: "Describe the object of the row", hintLabel: "Describe", ctx: "overview", group: "resource", hint: true },
  { keys: ["/"], action: "filter", help: "Filter the block (regex; ! inverts)", hintLabel: "Filter", ctx: "overview", group: "general", hint: true },
  { keys: ["c"], action: "ovReason", help: "Needs attention: show one reason (cycle), in place on the summary", hintLabel: "Cycle reason", ctx: "overview", group: "resource", hint: true },
  { keys: ["r"], action: "ovRefresh", help: "Read the overview again", ctx: "overview", group: "general" },
  { keys: ["Escape"], action: "escape", help: "Clear the block's filter / back", ctx: "overview", group: "general" },
  // admin console, Clusters section (Enter opens the cluster: the "select" action)
  {
    keys: ["a"],
    action: "clusterAdd",
    help: "Add",
    info: "Add a remote cluster using a kubeconfig, token, or client certificate. Super-admin only.",
    ctx: "clusters",
    group: "resource",
    // Not in the menu: the "add cluster (a)" button above the table does it.
  },
  {
    keys: ["e"],
    action: "clusterEdit",
    help: "Edit",
    info: "Open the Edit cluster modal with tabs for General (name, connection, Label & colour, Right-sizing, AI models), Access (and RBAC YAML), Metrics source, and Alerts. Super-admins see all tabs; cluster admins see their permitted tabs.",
    ctx: "clusters",
    group: "resource",
    hint: true,
  },
  {
    keys: ["x"],
    action: "clusterAccess",
    help: "Access (Edit > Access tab)",
    info: "Choose who may use the cluster, with which role and namespaces. Super-admins manage all roles; cluster admins manage viewer and editor entries.",
    ctx: "clusters",
    group: "resource",
  },
  {
    keys: ["m"],
    action: "clusterLook",
    help: "Label & colour (Edit > General tab)",
    info: "Set the header badge label and colour shown in the header, picker, and overview. Super-admins and cluster admins may change it.",
    ctx: "clusters",
    group: "resource",
  },
  {
    keys: ["p"],
    action: "clusterMetrics",
    help: "Metrics source (Edit > Metrics source tab)",
    info: "Set the Prometheus or VictoriaMetrics URL for right-sizing and AI metrics. Super-admins may edit it; cluster admins see only its kind.",
    ctx: "clusters",
    group: "resource",
  },
  {
    keys: ["n"],
    action: "clusterAlerts",
    help: "Alerts (Edit > Alerts tab)",
    info: "Configure Telegram and Mattermost-compatible alerts, rules, limits, and channels for this cluster. Super-admins set bot tokens, delivery, and channel links; cluster admins may edit switch, rules, and limits.",
    ctx: "clusters",
    group: "resource",
  },
  {
    keys: ["R"],
    action: "clusterSizing",
    help: "Right-sizing (Edit > General tab)",
    info: "Turn right-sizing on or off for this cluster without a restart. Super-admin only.",
    ctx: "clusters",
    group: "resource",
  },
  {
    keys: ["t"],
    action: "clusterTest",
    help: "Test connection",
    info: "Probe the cluster API server and check version, impersonation, and warnings. Super-admins and cluster admins may run it.",
    ctx: "clusters",
    group: "resource",
    hint: true,
  },
  {
    keys: ["y"],
    action: "clusterRbac",
    help: "RBAC YAML (Edit > Access tab)",
    info: "View, copy, or download the Kubernetes RBAC manifest to apply on the cluster. Super-admin only.",
    ctx: "clusters",
    group: "resource",
  },
  {
    keys: ["C-d", "Delete"],
    action: "clusterDelete",
    help: "Delete",
    info: "Remove a remote cluster and forget its credentials (the primary cluster cannot be deleted). Super-admin only.",
    ctx: "clusters",
    group: "resource",
    hint: true,
  },
  { keys: ["r"], action: "clusterRefresh", help: "Read the clusters and their status again", ctx: "clusters", group: "resource" },
  {
    keys: ["i"],
    action: "clusterInfo",
    help: "Legend",
    info: "Explain what every column and status term in the Clusters table means. Available to any admin.",
    ctx: "clusters",
    group: "resource",
    // Not in the menu nor the header hints: the ⓘ Columns (i) button above the table opens it.
  },
  // admin console
  { keys: digits(1, 8), action: "adminSection", help: "Section 1 Users, 2 Clusters, 3 Security, 4 Server, 5 AI, 6 Backup, 7 Statistics, 8 Audit", ctx: "admin", group: "navigation" },
  { keys: ["Tab"], action: "adminFocus", help: "Next pane (Shift-Tab: back)", hintLabel: "Next pane", ctx: "admin", group: "navigation", hint: true },
  { keys: ["C"], action: "adminConfirm", help: "Confirm the pending settings", ctx: "admin", group: "general" },
  { keys: ["Enter"], action: "select", help: "Open the section", hintLabel: "Open", ctx: "adminSide", group: "navigation", hint: true },
  { keys: ["Escape"], action: "escape", help: "Back", ctx: "adminSide", group: "general", hint: true },
  // personal profile (:profile)
  { keys: digits(1, 7), action: "profileSection", help: "Section 1 Overview, 2 Security, 3 Chat apps, 4 Preferences, 5 AI, 6 Activity, 7 Statistics", ctx: "profile", group: "navigation" },
  { keys: ["Tab"], action: "profileFocus", help: "Next pane (Shift-Tab: back)", hintLabel: "Next pane", ctx: "profile", group: "navigation", hint: true },
  { keys: ["Escape"], action: "escape", help: "Back", ctx: "profile", group: "general", hint: true },
  { keys: ["Enter"], action: "select", help: "Open the section", hintLabel: "Open", ctx: "profileSide", group: "navigation", hint: true },
  { keys: ["s"], action: "settingSave", help: "Save", ctx: "profilePrefs", group: "resource", hint: true },
  { keys: ["d"], action: "settingDiscard", help: "Discard the edits", hintLabel: "Discard", ctx: "profilePrefs", group: "resource", hint: true },
  { keys: ["u"], action: "auditUser", help: "Filter by user (cycle)", hintLabel: "User", ctx: "audit", group: "resource", hint: true },
  { keys: ["c"], action: "auditAction", help: "Filter by action (cycle)", hintLabel: "Action", ctx: "audit", group: "resource", hint: true },
  { keys: ["o"], action: "auditOutcome", help: "Filter by outcome (cycle)", hintLabel: "Outcome", ctx: "audit", group: "resource", hint: true },
  { keys: ["x"], action: "auditClear", help: "Clear the filters", hintLabel: "Clear filters", ctx: "audit", group: "resource", hint: true },
  { keys: ["m"], action: "auditMore", help: "Load older events", hintLabel: "Load older", ctx: "audit", group: "resource", hint: true },
  { keys: ["Enter", " "], action: "settingEdit", help: "Edit / toggle", ctx: "settings", group: "resource", hint: true },
  { keys: ["r"], action: "settingReset", help: "Remove the web value (flag, environment or default applies again)", hintLabel: "Reset", ctx: "settings", group: "resource", hint: true },
  { keys: ["u"], action: "settingUndo", help: "Undo this row's edit", hintLabel: "Undo row", ctx: "settings", group: "resource", hint: true },
  { keys: ["s"], action: "settingSave", help: "Save", ctx: "settings", group: "resource", hint: true },
  { keys: ["d"], action: "settingDiscard", help: "Discard the edits", hintLabel: "Discard", ctx: "settings", group: "resource", hint: true },
  { keys: ["Escape"], action: "escape", help: "Back", ctx: "settings", group: "general", hint: true },
  { keys: ["h"], action: "secretHistory", help: "Record Secret history on/off", hintLabel: "Secret history", ctx: "secretHistory", group: "resource", hint: true },
  // admin console, AI section: the cursor is a provider, a model, the groups or a limit row
  { keys: ["Enter"], action: "aiaEdit", help: "Edit the row", hintLabel: "Edit", ctx: "aiadmin", group: "resource", hint: true },
  { keys: ["a"], action: "aiaAdd", help: "Add a provider", hintLabel: "Add provider", ctx: "aiadmin", group: "resource", hint: true },
  { keys: ["m"], action: "aiaModel", help: "Go to the add row: a model is checked, then added", hintLabel: "Add model", ctx: "aiadmin", group: "resource", hint: true },
  { keys: ["C-d", "Delete"], action: "aiaDelete", help: "Delete the provider, model or limit row", ctx: "aiadmin", group: "resource" },
  { keys: ["w"], action: "aiaKey", help: "Set or replace the shared key", hintLabel: "Shared key", ctx: "aiadmin", group: "resource", hint: true },
  { keys: ["W"], action: "aiaKeyDelete", help: "Delete the shared key", ctx: "aiadmin", group: "resource" },
  { keys: ["c"], action: "aiaCheck", help: "Check the model", hintLabel: "Check model", ctx: "aiadmin", group: "resource", hint: true },
  { keys: ["l"], action: "aiaGroupRow", help: "Add a group limit", ctx: "aiadmin", group: "resource" },
  { keys: ["u"], action: "aiaUserRow", help: "Add a user limit", ctx: "aiadmin", group: "resource" },
  { keys: ["s"], action: "aiaSave", help: "Save", ctx: "aiadmin", group: "resource", hint: true },
  { keys: ["d"], action: "aiaDiscard", help: "Discard the edits", hintLabel: "Discard", ctx: "aiadmin", group: "resource", hint: true },
  { keys: ["L"], action: "aiaLoad", help: "Load the provider's model list", ctx: "aiadmin", group: "resource" },
  { keys: ["A"], action: "aiaAddAll", help: "Add every listed model", ctx: "aiadmin", group: "resource" },
  { keys: ["r"], action: "aiaReset", help: "Reset to the file (drop the web configuration)", ctx: "aiadmin", group: "resource" },
  { keys: ["Escape"], action: "escape", help: "Back", ctx: "aiadmin", group: "general", hint: true },
  { keys: ["d"], action: "statsDay", help: "Last 24 hours", ctx: "stats", group: "resource", hint: true },
  { keys: ["w"], action: "statsWeek", help: "Last 7 days", ctx: "stats", group: "resource", hint: true },
  { keys: ["m"], action: "statsMonth", help: "Last 30 days", ctx: "stats", group: "resource", hint: true },
  { keys: ["r"], action: "statsRefresh", help: "Read the numbers again", hintLabel: "Refresh", ctx: "stats", group: "resource", hint: true },
  { keys: ["]", "["], action: "statsTab", help: "Next / previous tab", ctx: "statsTabs", group: "navigation", hint: true },
  { keys: ["/"], action: "filter", help: "Filter", ctx: "statsList", group: "general", hint: true },
  { keys: ["Enter"], action: "select", help: "Open", ctx: "statsUsers", group: "resource", hint: true },
  { keys: ["Enter"], action: "select", help: "Open", ctx: "statsEvents", group: "resource", hint: true },
  { keys: ["s", "S"], action: "statsSort", help: "Sort (shift: reverse)", ctx: "statsUsers", group: "resource", hint: true },
  { keys: ["o"], action: "statsOlder", help: "Load older", ctx: "statsEvents", group: "resource", hint: true },
  { keys: ["C-d", "Delete"], action: "statsDelete", help: "Delete records", ctx: "statsUser", group: "resource", hint: true },
  { keys: ["Escape"], action: "escape", help: "Back", ctx: "stats", group: "general", hint: true },
  { keys: ["e"], action: "backupExport", help: "Export backup", ctx: "backup", group: "resource", hint: true },
  { keys: ["i"], action: "backupImport", help: "Import & restore", ctx: "backup", group: "resource", hint: true },
  { keys: ["n"], action: "backupRun", help: "Run backup now", ctx: "backup", group: "resource", hint: true },
  { keys: ["r"], action: "backupRefresh", help: "Refresh bucket", ctx: "backup", group: "resource", hint: true },
  { keys: ["c"], action: "backupConfigure", help: "Object storage settings", ctx: "backup", group: "resource", hint: true },
  { keys: ["t"], action: "backupTest", help: "Test object storage", ctx: "backup", group: "resource", hint: true },
  { keys: ["Enter", " "], action: "settingEdit", help: "Edit / toggle / run row", ctx: "backup", group: "resource", hint: true },
  { keys: ["x"], action: "settingReset", help: "Remove the web value (flag, environment or default applies again)", ctx: "backup", group: "resource" },
  { keys: ["u"], action: "settingUndo", help: "Undo this row's edit", ctx: "backup", group: "resource" },
  { keys: ["s"], action: "settingSave", help: "Save", ctx: "backup", group: "resource", hint: true },
  { keys: ["d"], action: "settingDiscard", help: "Discard the edits", ctx: "backup", group: "resource", hint: true },
  { keys: ["Escape"], action: "escape", help: "Back", ctx: "backup", group: "general", hint: true },
  // describe / YAML
  { keys: ["/"], action: "filter", help: "Search", ctx: "text", group: "general", hint: true },
  { keys: ["n"], action: "searchNext", help: "Next match", ctx: "text", group: "navigation", hint: true },
  { keys: ["N"], action: "searchPrev", help: "Previous match", ctx: "text", group: "navigation", hint: true },
  { keys: ["Escape"], action: "escape", help: "Back", ctx: "text", group: "general", hint: true },
  { keys: ["w"], action: "wrap", help: "Toggle Wrap", ctx: "text", group: "general", hint: true },
  { keys: ["c"], action: "copy", help: "Copy", ctx: "text", group: "resource", hint: true },
  { keys: ["C-s"], action: "save", help: "Save", ctx: "text", group: "resource", hint: true },
  { keys: ["h", "ArrowLeft"], action: "left", help: "Scroll left", ctx: "text", group: "navigation" },
  { keys: ["l", "ArrowRight"], action: "right", help: "Scroll right", ctx: "text", group: "navigation" },
  // logs (the k9s log view keys; the range presets 0-6 have their own header column)
  { keys: ["C"], action: "clear", help: "Clear", ctx: "logs", group: "resource", hint: true },
  { keys: ["c"], action: "copy", help: "Copy", ctx: "logs", group: "resource", hint: true },
  { keys: ["m"], action: "mark", help: "Mark", ctx: "logs", group: "resource", hint: true },
  { keys: ["C-s"], action: "save", help: "Save", ctx: "logs", group: "resource", hint: true },
  { keys: ["S"], action: "saveAll", help: "Save the whole log", hintLabel: "Save all", ctx: "logs", group: "resource", hint: true },
  { keys: ["s"], action: "autoscroll", help: "Toggle AutoScroll", hintLabel: "AutoScroll", ctx: "logs", group: "resource", hint: true },
  { keys: ["L"], action: "columnLock", help: "Toggle ColumnLock", hintLabel: "ColumnLock", ctx: "logs", group: "resource", hint: true },
  { keys: ["f"], action: "fullScreen", help: "Toggle FullScreen", hintLabel: "FullScreen", ctx: "logs", group: "resource", hint: true },
  { keys: ["t"], action: "timestamps", help: "Toggle Timestamp", ctx: "logs", group: "resource", hint: true },
  { keys: ["w"], action: "wrap", help: "Toggle Wrap", ctx: "logs", group: "resource", hint: true },
  { keys: ["p"], action: "prefix", help: "Toggle Prefix", ctx: "mlogs", group: "resource", hint: true },
  { keys: ["h", "ArrowLeft"], action: "left", help: "Scroll left", ctx: "logs", group: "navigation" },
  { keys: ["l", "ArrowRight"], action: "right", help: "Scroll right", ctx: "logs", group: "navigation" },
  { keys: digits(0, 6), action: "tail", help: "Range: tail, head, 1m, 5m, 15m, 30m, 1h", ctx: "logs", group: "resource" },
  { keys: ["/"], action: "filter", help: "Filter", ctx: "logs", group: "general" },
  { keys: ["Escape"], action: "escape", help: "Back / leave full screen", ctx: "logs", group: "general" },
  // shell: Esc at the prompt only hands the keyboard to the page, and a full-screen program keeps it
  // (term/sessions.ts), so leaving needs a chord that terminal programs do not use and browsers do not reserve.
  { keys: [SHELL_EXIT], action: "leave", help: "Back to the view (the terminals keep running)", hintLabel: "Back", ctx: "shell", group: "general", hint: true },
  { keys: ["Escape"], action: "escape", help: "Leave the terminal's input (':' works then), or go back into it", ctx: "shell", group: "general" },
  // YAML editor, focus outside CodeMirror (inside it is vim: :w applies and stays, :wq / :x apply and go back,
  // :q goes back, Ctrl-s applies and goes back; Esc is vim's alone and never leaves the editor. The ":" entries
  // only show the ex commands in the hints and help (no single key matches them).)
  { keys: ["C-s"], action: "apply", help: "Apply", ctx: "editor", group: "resource", hint: true },
  { keys: [":w"], action: "exWrite", help: "Apply (vim)", ctx: "editor", group: "resource", hint: true },
  { keys: [":wq"], action: "exWriteQuit", help: "Apply and back (vim)", ctx: "editor", group: "resource", hint: true },
  { keys: [":q"], action: "exQuit", help: "Back (vim; asks first when changed)", ctx: "editor", group: "general", hint: true },
  // Before the editor is open (reveal, loading, error) there is no vim: Esc goes back.
  { keys: ["Escape"], action: "escape", help: "Back, before the editor opens", ctx: "editor", group: "general" },
  // the terminal area (:term): tabs and panes. Alt chords, so that they work inside the terminal too.
  { keys: digitsAlt(1, 9), action: "termTab", help: "Terminal tab 1-9", ctx: "term", group: "navigation" },
  { keys: ["A-ArrowRight", "A-ArrowLeft"], action: "termStep", help: "Next / previous terminal tab", hintLabel: "Next/prev tab", ctx: "term", group: "navigation", hint: true },
  { keys: ["A-t"], action: "termNew", help: "New terminal: pick a node or pod (any cluster)", hintLabel: "New terminal", ctx: "term", group: "resource", hint: true },
  { keys: ["A-w"], action: "termClose", help: "Close the terminal tab (asks first while it runs)", hintLabel: "Close tab", ctx: "term", group: "resource", hint: true },
  { keys: ["A-\\"], action: "termSplit", help: "Split view: two panes side by side, or one", hintLabel: "Split", ctx: "term", group: "general", hint: true },
  { keys: ["A-Tab", "A-o"], action: "termPane", help: "Other pane (split view)", hintLabel: "Other pane", ctx: "term", group: "navigation" },
  // finished shell
  { keys: ["Escape", "Enter"], action: "escape", help: "Back", ctx: "ended", group: "general", hint: true },
  // inline problem panel retry (enabled only when "r" does not clash with the view's own keys)
  { keys: ["r"], action: "retry", help: "Retry", ctx: "retry", group: "general", hint: true },
];

export interface KeyEventLike {
  key: string;
  code?: string;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
  shiftKey?: boolean;
  target: EventTarget | null;
}

/** Physical key fallback for Ctrl chords under non-Latin layouts or IMEs (e.g. e.key === "Process" or Cyrillic). */
function ctrlCodeKey(code: string | undefined): string | null {
  if (!code) return null;
  if (/^Key[A-Z]$/.test(code)) return code.slice(3).toLowerCase();
  if (code === "Space") return " ";
  if (code === "Backslash") return "\\";
  return null;
}

/** "j", "G", "C-f", "C-S-x", "ArrowDown"... null for combos we leave to the browser. */
export function keyName(e: KeyEventLike): string | null {
  if (e.metaKey || e.altKey) return null;
  if (e.ctrlKey) {
    const ch = e.key.length === 1 && /^[\x20-\x7e]$/.test(e.key) ? e.key : ctrlCodeKey(e.code);
    if (!ch) return null;
    return (e.shiftKey && /^[a-z]$/i.test(ch) ? "C-S-" : "C-") + ch.toLowerCase();
  }
  return e.key;
}

/** Alt chords by physical key (macOS gives Option+1 as "¡"): "A-1", "A-w", "A-\\", "A-ArrowLeft", "A-Tab". */
const ALT_CODES: Record<string, string> = { Backslash: "\\", ArrowLeft: "ArrowLeft", ArrowRight: "ArrowRight", Tab: "Tab" };

/** The name of an Alt chord ("A-1"), or null for anything else (Ctrl or Meta held too). Only the terminal area reads these. */
export function altKeyName(e: Pick<KeyEventLike, "key" | "code" | "ctrlKey" | "metaKey" | "altKey">): string | null {
  if (!e.altKey || e.ctrlKey || e.metaKey) return null;
  const c = e.code ?? "";
  let k: string | undefined;
  if (/^Digit\d$/.test(c)) k = c.slice(5);
  else if (/^Key[A-Z]$/.test(c)) k = c.slice(3).toLowerCase();
  else if (ALT_CODES[c]) k = ALT_CODES[c];
  else if (e.key.length === 1) k = e.key.toLowerCase();
  else if (["ArrowLeft", "ArrowRight", "Tab"].includes(e.key)) k = e.key;
  return k ? `A-${k}` : null;
}

interface ElementLike {
  tagName?: string;
  type?: string;
  isContentEditable?: boolean;
  closest?: (sel: string) => unknown;
  getAttribute?: (name: string) => string | null;
}

const NON_TEXT_INPUTS = new Set(["button", "checkbox", "radio", "submit", "reset", "range", "color", "file", "image"]);

/** True when keystrokes belong to a text field or the terminal rather than to the app. */
export function isTypingTarget(t: EventTarget | null): boolean {
  const el = t as ElementLike | null;
  if (!el || typeof el.tagName !== "string") return false;
  if (el.isContentEditable) return true;
  const tag = el.tagName.toUpperCase();
  if (tag === "TEXTAREA" || tag === "SELECT") return true;
  // k9w's own dropdown (components/Select.tsx) stands in for a <select>: its keys are its own.
  if (tag === "BUTTON" && el.getAttribute?.("role") === "combobox") return true;
  if (tag === "INPUT") return !NON_TEXT_INPUTS.has((el.type ?? "text").toLowerCase());
  // xterm.js keeps focus on a hidden textarea, but guard the whole terminal too.
  if (typeof el.closest === "function" && el.closest(".xterm")) return true;
  return false;
}

/** Contexts shared by many views; a view's own context wins over "table" and "profile" on the same key. */
const SHARED_CTX: ReadonlySet<KeyCtx> = new Set<KeyCtx>(["global", "nav", "table", "profile"]);

/**
 * True when a generic table or profile shell binding is shadowed by the view's own binding for the
 * same key (e.g. shift-r is Right-sizing in Clusters, not Sort Ready; Esc in Profile › Statistics
 * comes from "stats" once, not duplicated from "profile").
 */
function shadowed(b: Binding, ctxs: readonly KeyCtx[], keys: readonly string[] = b.keys): boolean {
  if (b.ctx !== "table" && b.ctx !== "profile") return false;
  const own = (k: string) => BINDINGS.some((o) => !SHARED_CTX.has(o.ctx) && ctxs.includes(o.ctx) && o.keys.includes(k));
  return keys.every(own);
}

/** Bindings active for a set of contexts, in table order. */
export function bindingsFor(ctxs: readonly KeyCtx[]): Binding[] {
  return BINDINGS.filter((b) => ctxs.includes(b.ctx) && !shadowed(b, ctxs));
}

/** True when "r" is free in `ctxs` and can be bound to inline retry without clashing. */
export function canBindRetry(ctxs: readonly KeyCtx[]): boolean {
  return !bindingsFor(ctxs).some((b) => b.ctx !== "retry" && b.keys.includes("r"));
}

/** Adds the "retry" context when `active` and "r" does not clash with existing bindings in `ctxs`. */
export function withRetryCtx(ctxs: readonly KeyCtx[], active: boolean): KeyCtx[] {
  if (!active || ctxs.includes("retry") || !canBindRetry(ctxs)) return [...ctxs];
  return [...ctxs, "retry"];
}

/** Maps an event to a binding, or null if the app must not handle it. */
export function bindingFor(e: KeyEventLike, ctxs: readonly KeyCtx[]): Binding | null {
  if (isTypingTarget(e.target)) return null;
  const name = keyName(e);
  if (name === null) return null;
  for (const b of BINDINGS) if (ctxs.includes(b.ctx) && b.keys.includes(name) && !shadowed(b, ctxs, [name])) return b;
  return null;
}

/** All contexts except "ended": what M0 tests exercise. */
export const LIST_CTX: readonly KeyCtx[] = ["global", "nav", "table", "res", "nsKeys"];

/** Compat helper: the action for a resource-list view. */
export function actionFor(e: KeyEventLike, ctxs: readonly KeyCtx[] = LIST_CTX): Action | null {
  return bindingFor(e, ctxs)?.action ?? null;
}

/** k9s display form: "C-f" -> "ctrl-f", "N" -> "shift-n", "Enter" -> "enter". */
export function displayKey(k: string): string {
  const special: Record<string, string> = {
    ArrowDown: "↓",
    ArrowUp: "↑",
    Escape: "esc",
    Enter: "enter",
    Tab: "tab",
    Home: "home",
    End: "end",
    PageDown: "pgdn",
    Delete: "del",
    PageUp: "pgup",
  };
  if (k.startsWith("A-")) {
    const rest = k.slice(2);
    return "alt-" + (rest === "ArrowLeft" ? "←" : rest === "ArrowRight" ? "→" : rest === "Tab" ? "tab" : rest);
  }
  if (k === " ") return "space";
  if (k === "C- ") return "ctrl-space";
  if (k.startsWith("C-S-")) return "ctrl-shift-" + k.slice(4);
  if (k.startsWith("C-")) return "ctrl-" + k.slice(2);
  if (special[k]) return special[k];
  if (/^[A-Z]$/.test(k)) return "shift-" + k.toLowerCase();
  return k;
}
