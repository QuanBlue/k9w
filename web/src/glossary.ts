// What the columns of the admin tables mean, in plain words: one source for the ⓘ dialogs of
// Admin > Clusters and Admin > Users (GlossaryDialog.tsx) and for the guide (guide/en.ts), so the
// two stay the same. A column has one short line, then its values as the table shows them: each
// value is drawn as a chip in the table's colour (its tone), with what it means and what to do.

import type { Row } from "./guide/content";

/** The colour a value has in the table: ok green, warn orange, err red, dim grey, plain text. */
export type Tone = "ok" | "warn" | "err" | "dim" | "plain";

/** One value of a column: as the table shows it, what it means, and what to do about it. */
export interface GValue {
  v: string;
  tone: Tone;
  means: string;
  todo?: string;
}

/** The values of one kind of row ("User rows"); no label when every row is alike. */
export interface GGroup {
  label?: string;
  values: readonly GValue[];
}

/** A column: its header as the table shows it, one short line, and its values. */
export interface GColumn {
  name: string;
  line: string;
  values?: readonly GGroup[];
}

/** One page of a glossary dialog: a lead line, then columns or short definitions. */
export interface GPage {
  title: string;
  lead?: string;
  columns?: readonly GColumn[];
  /** Term, definition: one or two lines each. */
  terms?: readonly Row[];
}

const v = (value: string, tone: Tone, means: string, todo?: string): GValue => (todo ? { v: value, tone, means, todo } : { v: value, tone, means });
const one = (...values: GValue[]): GGroup[] => [{ values }];
const NOT_YET = v("-", "dim", "not checked yet");

/** Admin > Clusters: the connection columns. */
const CONNECTION: GColumn[] = [
  {
    name: "MODE",
    line: "How each user's requests reach the cluster.",
    values: one(
      v("impersonation", "plain", "the cluster's own RBAC checks each user", "nothing"),
      v("shared identity", "warn", "everyone calls as the kubeconfig; k9w enforces the roles", "roles above the ceiling are capped"),
      NOT_YET,
    ),
  },
  {
    name: "STATUS",
    line: "Did the last check reach the cluster?",
    values: one(
      v("ok", "ok", "the last check reached it", "nothing"),
      v("unreachable", "err", "the last check failed", "read LAST ERROR, press t to test again"),
      v("unknown", "dim", "the first check has not finished", "wait a moment"),
    ),
  },
  {
    name: "LATENCY",
    line: "How long the last check took to answer.",
    values: one(v("42ms", "plain", "milliseconds"), NOT_YET),
  },
  {
    name: "LAST ERROR",
    line: "The first line of the last failed check.",
    values: one(v("-", "dim", "the last check passed", "nothing"), v("dial tcp…", "plain", "the full text shows above the table", "fix the address or credentials")),
  },
  {
    name: "AUTH",
    line: "How k9w signs in to the cluster.",
    values: one(v("kubeconfig", "plain", "a kubeconfig and context"), v("token", "plain", "a bearer token"), v("client cert", "plain", "a client certificate and key")),
  },
  { name: "SERVER", line: "The address of the cluster's API server." },
];

/** Admin > Clusters: the capacity columns. */
const CAPACITY: GColumn[] = [
  {
    name: "VERSION",
    line: "The Kubernetes version the cluster reports.",
    values: one(v("v1.31.0", "plain", "server version"), NOT_YET),
  },
  {
    name: "NODES",
    line: "Ready nodes out of all nodes.",
    values: one(v("3/3", "plain", "ready / all"), v("-", "dim", "no check yet, or nodes cannot be listed", "a shared identity may lack the right")),
  },
  {
    name: "CPU, MEM",
    line: "Share of the nodes' CPU and memory in use.",
    values: one(v("37%", "plain", "in use now"), v("-", "dim", "no metrics server, or k9w may not read it", "install metrics-server")),
  },
];

/** Admin > Clusters: who may use a cluster, and what it is called. */
const ACCESS: GColumn[] = [
  {
    name: "ACCESS",
    line: "The rows of the access table: who may use it.",
    values: one(
      v("3 entries", "plain", "users or groups with a role", "press x to edit"),
      v("admins only", "dim", "only administrators may use it", "press x to add people"),
      v("…, 1 above the kubeconfig", "warn", "rows above the ceiling are capped", "give the kubeconfig more rights"),
    ),
  },
  {
    name: "RBAC",
    line: "Is the RBAC manifest on the cluster up to date?",
    values: one(
      v("ok", "ok", "matches the access table", "nothing"),
      v("out of date", "warn", "the table changed since it was applied", "y to view, apply with kubectl, mark applied"),
      v("n/a", "dim", "shared identity", "nothing to apply"),
    ),
  },
  {
    name: "ALERTS",
    line: "Telegram alerts switch and setup state for the cluster.",
    values: one(
      v("on", "ok", "enabled, bot token stored, group linked", "press n to view or edit"),
      v("on (no bot)", "warn", "enabled, but no Telegram bot token yet", "press n to set a token"),
      v("on (unlinked)", "warn", "enabled with token, no Telegram group linked", "press n to generate /link code"),
      v("on (2 open)", "warn", "enabled, 2 alerts currently open", "press n to see open alerts"),
      v("off", "err", "Telegram alerts are turned off", "press n to turn on"),
      v("err", "err", "polling Telegram failed", "press n to inspect the error"),
      NOT_YET,
    ),
  },
  {
    name: "MARK",
    line: "The label and colour an administrator gave the cluster.",
    values: one(v("PROD", "plain", "shown in the header, the picker and the overview", "m changes it"), v("(empty)", "dim", "no mark", "m sets one")),
  },
  {
    name: "ID",
    line: "The short name, used in /c/<id>/ and :ctx <id>.",
    values: one(v("default (primary)", "plain", "the cluster k9w runs with")),
  },
  {
    name: "NAME",
    line: "The name shown in the header and the cluster picker.",
  },
  {
    name: "UPDATED",
    line: "When its settings last changed in k9w.",
    values: one(v("3d", "plain", "time since the change"), v("-", "dim", "the primary cluster: its settings are the kubeconfig")),
  },
];

/** Admin > Clusters: the words the section uses. */
export const CLUSTER_TERMS: Row[] = [
  ["Primary cluster", "The cluster k9w runs with. Its connection is the kubeconfig and context settings; it cannot be deleted here."],
  ["Access table", "Who may use a cluster: users or groups, each with a role, on all namespaces or a list. Others do not see it."],
  ["RBAC manifest", "The Kubernetes roles and bindings that let k9w impersonate the users of the access table."],
  ["Ceiling", "With a shared identity: the highest role the kubeconfig can back, per namespace. Rows above it are capped."],
  ["Save anyway", "Saves a cluster whose connection test failed, for example one that is down for now."],
];

/** Admin > Clusters ⓘ Columns, page by page. Page 1 says what each later page is about. */
export const CLUSTER_PAGES: readonly GPage[] = [
  {
    title: "Overview",
    lead: "What each group of columns tells you. Press a number or click a tab to open it.",
    terms: [
      ["Connection", "Can k9w reach the cluster, and how does it sign in? MODE, STATUS, LATENCY, LAST ERROR, AUTH, SERVER."],
      ["Capacity", "What the cluster runs and how busy it is. VERSION, NODES, CPU, MEM."],
      ["Access", "Who may use it, whether its RBAC is applied, its alerts, and its names. ACCESS, RBAC, ALERTS, MARK, ID, NAME, UPDATED."],
      ["Terms", "The words this section uses: primary cluster, access table, RBAC manifest, ceiling."],
    ],
  },
  { title: "Connection", columns: CONNECTION },
  { title: "Capacity", columns: CAPACITY },
  { title: "Access", columns: ACCESS },
  { title: "Terms", terms: CLUSTER_TERMS },
];

/** Every column of the Clusters glossary, in page order. */
export const CLUSTER_COLUMNS: readonly GColumn[] = [...CONNECTION, ...CAPACITY, ...ACCESS];

/** Admin > Users: each column and the values it can show. */
export const USER_COLUMNS: readonly GColumn[] = [
  {
    name: "NAME",
    line: "The account; (*) marks your own.",
    values: [
      {
        label: "Groups tree",
        values: [v("▾ ops (3)", "plain", "a group and its member count; members hang under it")],
      },
    ],
  },
  { name: "GROUPS", line: "The account's groups, which give its rights." },
  {
    name: "ACCESS",
    line: "Groups tree: what its impersonated groups get on the primary cluster.",
    values: [
      {
        label: "Group rows",
        values: [
          v("edit · ns dev,qa", "plain", "a role, cluster-wide or in the listed namespaces"),
          v("⚠ no RBAC binding", "warn", "the group gives nothing yet", "apply the RBAC manifest (Clusters, y)"),
          v("RBAC unknown: …", "dim", "the bindings could not be read", "let k9w list RoleBindings"),
        ],
      },
    ],
  },
  {
    name: "2FA",
    line: "The account's second factor.",
    values: one(v("enrolled", "ok", "an authenticator app or passkey is set up", "nothing"), v("not set up", "warn", "set up at the next sign-in", "t resets it")),
  },
  {
    name: "RECOVERY CODES",
    line: "One-time recovery codes the account has left.",
  },
  {
    name: "STATUS",
    line: "Can the account sign in, and is the group bound?",
    values: [
      {
        label: "User rows",
        values: [
          v("Active", "ok", "can sign in", "nothing"),
          v("Pending 2FA", "warn", "no second factor yet", "the user signs in and sets one up"),
          v("Link pending", "warn", "the sign-up or password link is unused", "p for a new link if it was lost"),
          v("Link expired", "warn", "the link ran out", "p for a new link"),
          v("Disabled", "warn", "cannot sign in", "s enables it"),
          v("passkey disabled", "warn", "a passkey looked suspect and was turned off", "the user adds a new one"),
          v("sign-in wait", "warn", "failed sign-ins slow it down", "u clears it"),
        ],
      },
      {
        label: "Group rows",
        values: [
          v("Bound", "ok", "a binding names a group k9w impersonates for it", "nothing"),
          v("No binding", "warn", "nothing binds the groups k9w impersonates for it", "apply the RBAC manifest (Clusters, y)"),
          v("RBAC error", "err", "the bindings could not be read", "let k9w list RoleBindings"),
        ],
      },
    ],
  },
];

/** The page of a glossary that explains a column, or -1. "CPU" finds "CPU, MEM". */
export function pageOfColumn(pages: readonly GPage[], col: string): number {
  const c = col.trim().toUpperCase();
  if (!c) return -1;
  return pages.findIndex((p) => (p.columns ?? []).some((x) => x.name.split(", ").includes(c)));
}

/** Does a column or term match a filter (its name, line, values or definition)? */
export function columnMatches(c: GColumn, q: string): boolean {
  const n = q.trim().toLowerCase();
  if (!n) return true;
  const texts = [c.name, c.line, ...(c.values ?? []).flatMap((g) => [g.label ?? "", ...g.values.flatMap((x) => [x.v, x.means, x.todo ?? ""])])];
  return texts.some((t) => t.toLowerCase().includes(n));
}

export const termMatches = (r: Row, q: string): boolean => {
  const n = q.trim().toLowerCase();
  return !n || r[0].toLowerCase().includes(n) || r[1].toLowerCase().includes(n);
};

/** A column as one line of plain text, for the guide's search: name, line, then its values. */
export const glossaryText = (c: GColumn): string =>
  [c.name, c.line, ...(c.values ?? []).flatMap((g) => [g.label ?? "", ...g.values.map((x) => `${x.v} ${x.means}${x.todo ? ` ${x.todo}` : ""}`)])].filter((t) => t !== "").join(" ");
