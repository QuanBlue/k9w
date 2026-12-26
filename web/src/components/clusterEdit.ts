// Pure logic and tab registry for Admin > Clusters' unified Edit modal (ClusterEditModal.tsx).
// Extensible tab list: to mount an additional tab (such as a per-cluster "Alerts" tab), add its
// definition to CLUSTER_EDIT_TABS below or pass it in props.extraTabs (ClusterEditExtraTab).

import type { JSX } from "solid-js";
import type { AdminCluster, ClusterBody } from "../api";
import { clusterBody, formOf, formProblems, type ClusterForm, type FormField } from "../clusters";

export type BuiltinClusterEditTabId = "general" | "access" | "look" | "metrics" | "debug" | "rightsizing" | "traffic" | "security" | "ai" | "rbac";
export type ClusterEditTabId = BuiltinClusterEditTabId | "alerts";

export interface ClusterEditTabCtx {
  cluster: AdminCluster;
  /** The caller is a k9w cluster admin, not in k9w:super-admin. */
  restricted: boolean;
}

export interface ClusterEditTab {
  id: ClusterEditTabId;
  label: string;
  /** Shortcut key in Admin > Clusters that opens the Edit modal directly on this tab. */
  shortcut?: string;
}

export interface ClusterEditTabDef extends ClusterEditTab {
  /** Whether the tab is shown for this cluster and role. */
  visible: (ctx: ClusterEditTabCtx) => boolean;
}

/**
 * Self-contained pluggable tab (e.g. per-cluster Telegram alerts) that participates in tab
 * navigation, dirty tracking, unified Save/Discard, and partial-failure reporting.
 */
export interface ClusterEditExtraTab {
  id: ClusterEditTabId;
  label: string;
  shortcut?: string;
  visible?: (ctx: ClusterEditTabCtx) => boolean;
  dirty: () => boolean;
  /** Client-side check before any API call; return an error string or null. */
  validate?: () => string | null;
  /** Persist changes for this tab; return an error string on failure or null on success. */
  save?: () => Promise<string | null>;
  discard?: () => void;
  /** Current error message on this tab, if managed inside the tab. */
  error?: () => string;
  /** Optional tab-specific keyboard shortcuts shown in ClusterEditModal's ? help. */
  shortcuts?: readonly (readonly [string, string])[];
  render: () => JSX.Element;
}

/**
 * Built-in tabs of "Edit cluster <id>", in display order.
 * To mount a new tab (for instance a per-cluster Alerts component), add an entry here or pass a
 * ClusterEditExtraTab via ClusterEditModal's `extraTabs` prop.
 */
export const CLUSTER_EDIT_TABS: readonly ClusterEditTabDef[] = [
  { id: "general", label: "General", shortcut: "e", visible: () => true },
  { id: "access", label: "Access", shortcut: "x", visible: () => true },
  { id: "metrics", label: "Metrics source", shortcut: "p", visible: () => true },
  { id: "debug", label: "Debug", visible: () => true },
];

/** Ordered tabs visible for a cluster and caller role, including any visible extra tabs. */
export function visibleTabsFor(
  cluster: AdminCluster,
  restricted: boolean,
  extraTabs: readonly ClusterEditExtraTab[] = [],
): ClusterEditTab[] {
  const ctx: ClusterEditTabCtx = { cluster, restricted };
  const base: ClusterEditTab[] = CLUSTER_EDIT_TABS.filter((t) => t.visible(ctx)).map(({ id, label, shortcut }) => ({ id, label, shortcut }));
  const extra: ClusterEditTab[] = extraTabs
    .filter((t) => (t.visible ? t.visible(ctx) : true))
    .map(({ id, label, shortcut }) => ({ id, label, shortcut }));
  return [...base, ...extra];
}

/** Maps folded section aliases ("look", "rightsizing", "ai", "rbac") to their parent tab and checks visibility. */
export function resolveTabId(tabs: readonly ClusterEditTab[], requested?: ClusterEditTabId, restricted?: boolean): ClusterEditTabId {
  const isRestricted = restricted ?? false;
  if (requested === "look" || requested === "rightsizing" || requested === "traffic" || requested === "security" || requested === "ai") {
    return tabs.some((t) => t.id === "general") ? "general" : (tabs[0]?.id ?? "general");
  }
  if (requested === "rbac") {
    if (tabs.some((t) => t.id === "rbac")) return "rbac";
    if (!isRestricted && tabs.some((t) => t.id === "access")) return "access";
    return tabs[0]?.id ?? "general";
  }
  if (requested && tabs.some((t) => t.id === requested)) return requested;
  return tabs[0]?.id ?? "general";
}

/** Picks the requested tab when visible, otherwise the first visible tab. */
export function initialTabFor(tabs: readonly ClusterEditTab[], requested?: ClusterEditTabId, restricted?: boolean): ClusterEditTabId {
  return resolveTabId(tabs, requested, restricted);
}

/** Steps to the next (+1) or previous (-1) visible tab, wrapping at the ends. */
export function stepTab(tabs: readonly ClusterEditTab[], current: ClusterEditTabId, delta: 1 | -1): ClusterEditTabId {
  if (tabs.length === 0) return current;
  const i = Math.max(0, tabs.findIndex((t) => t.id === current));
  return tabs[(i + delta + tabs.length) % tabs.length]!.id;
}

/** Maps a digit key ("1".."9") to a 0-based tab index, or -1 when out of range. */
export function tabIndexFromKey(key: string, count: number): number {
  if (!/^[1-9]$/.test(key)) return -1;
  const n = Number(key) - 1;
  return n < count ? n : -1;
}

/** General tab form state for a remote cluster: excludes label & colour (owned by their own tab). */
export function generalFormOf(c: AdminCluster): ClusterForm {
  return { ...formOf(c), label: "", color: "" };
}

/** Client-side problems for the remote General tab (label/color validated on the Label & colour tab). */
export function generalProblems(f: ClusterForm, cluster: AdminCluster): Partial<Record<FormField, string>> {
  return formProblems({ ...f, label: "", color: "" }, true, cluster);
}

/** Request body for saving the remote General tab alone (never overwrites label/colour). */
export function generalBody(f: ClusterForm, restricted: boolean, force = false): ClusterBody {
  if (restricted) return { displayName: f.displayName.trim() || undefined };
  return clusterBody({ ...f, label: "", color: "" }, true, force, { label: "", color: "" });
}

const REMOTE_ORDER: readonly ClusterEditTabId[] = ["general", "look", "rightsizing", "traffic", "security", "ai", "access", "metrics", "debug", "alerts"];
const PRIMARY_ORDER: readonly ClusterEditTabId[] = ["look", "rightsizing", "traffic", "security", "ai", "access", "metrics", "debug", "alerts", "general"];

/**
 * Safe API save order for dirty tabs:
 * - Remote cluster: General (connection/name) first, then Label & colour, Access, Metrics source, Right-sizing, Alerts.
 * - Primary cluster: every non-restarting tab first, then General (kubeconfig/context, which restarts k9w) LAST.
 */
export function saveOrderFor(dirty: readonly ClusterEditTabId[], primary: boolean): ClusterEditTabId[] {
  const set = new Set(dirty);
  const order = primary ? PRIMARY_ORDER : REMOTE_ORDER;
  const out = order.filter((id) => set.has(id));
  for (const id of dirty) if (!out.includes(id)) out.push(id);
  return out;
}

/** Status text on the left side of the modal footer bar. */
export function dirtyStatusText(dirtyCount: number, busy: boolean): string {
  if (busy) return "saving…";
  if (dirtyCount === 0) return "no changes";
  return `${dirtyCount} ${dirtyCount === 1 ? "tab" : "tabs"} changed`;
}

/** Partial-failure / save summary text displayed in the modal when saving stops with errors. */
export function partialSaveSummary(savedLabels: readonly string[], failedLabels: readonly string[]): string {
  if (savedLabels.length > 0 && failedLabels.length > 0) {
    return `Saved: ${savedLabels.join(", ")}. Failed: ${failedLabels.join(", ")} — fix the error and save again.`;
  }
  if (failedLabels.length > 0) return `Could not save ${failedLabels.join(", ")}.`;
  return savedLabels.length > 0 ? `Saved: ${savedLabels.join(", ")}.` : "";
}

/** Flash text after all dirty tabs save cleanly; keeps familiar messages for single-tab edits. */
export function saveFlashText(
  clusterId: string,
  savedIds: readonly ClusterEditTabId[],
  tabLabels: Partial<Record<ClusterEditTabId, string>>,
  opts: { rbacStale?: boolean; sizingEnabled?: boolean; trafficEnabled?: boolean; securityEnabled?: boolean; metricsCleared?: boolean } = {},
): { text: string; kind: "ok" | "warn" } {
  if (savedIds.length === 1) {
    switch (savedIds[0]) {
      case "general":
        return { text: `cluster ${clusterId} saved`, kind: "ok" };
      case "access":
        return opts.rbacStale
          ? { text: `access to ${clusterId} saved; its RBAC manifest is out of date: apply it on the cluster`, kind: "warn" }
          : { text: `access to ${clusterId} saved`, kind: "ok" };
      case "look":
        return { text: `header label of ${clusterId} saved: it shows in the header within a minute`, kind: "ok" };
      case "metrics":
        return { text: opts.metricsCleared ? `metrics source of ${clusterId} removed` : `metrics source of ${clusterId} saved`, kind: "ok" };
      case "rightsizing":
        return {
          text: `right-sizing for ${clusterId} is ${opts.sizingEnabled ? "on" : "off"}; reload the page if this is the active cluster`,
          kind: "ok",
        };
      case "traffic":
        return {
          text: `traffic map for ${clusterId} is ${opts.trafficEnabled ? "on" : "off"}`,
          kind: "ok",
        };
      case "security":
        return {
          text: `security check for ${clusterId} is ${opts.securityEnabled ? "on" : "off"}`,
          kind: "ok",
        };
      case "ai":
        return {
          text: `AI assistant models of ${clusterId} saved`,
          kind: "ok",
        };
      case "debug":
        return {
          text: `debug settings of ${clusterId} saved`,
          kind: "ok",
        };
    }
  }
  const names = savedIds.map((id) => tabLabels[id] ?? id);
  const parts = [`cluster ${clusterId} saved (${names.join(", ")})`];
  if (opts.rbacStale) parts.push("its RBAC manifest is out of date: apply it on the cluster");
  if (savedIds.includes("rightsizing")) parts.push(`right-sizing is ${opts.sizingEnabled ? "on" : "off"}`);
  if (savedIds.includes("traffic")) parts.push(`traffic map is ${opts.trafficEnabled ? "on" : "off"}`);
  if (savedIds.includes("security")) parts.push(`security check is ${opts.securityEnabled ? "on" : "off"}`);
  return { text: parts.join("; "), kind: opts.rbacStale ? "warn" : "ok" };
}
