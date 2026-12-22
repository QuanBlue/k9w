// Shared types, row definitions, formatting helpers, and row edit icons for ClusterAlertsPanel.

import type { JSX } from "solid-js";
import { formatLocaleDateTime } from "../../timezone";
import { defaultSeverity, KIND_INFO, KINDS, kindsForCluster, type Delivery, type Kind, type Rule } from "./api";

export const SUPER_ADMIN_ONLY = "Only members of k9w:super-admin can change this.";

export const DEFAULT_DISPLAY_NAME_WARN =
  "Give this cluster a name or label (General tab) so alert messages say which cluster they come from; the footer also shows this k9w's address.";

/** True when a cluster still has the default display name (empty, "in-cluster", or equal to its id). */
export function hasDefaultDisplayName(clusterId: string, displayName?: string): boolean {
  const dn = (displayName ?? "").trim();
  return dn === "" || dn === "in-cluster" || dn === clusterId;
}

export type RowId =
  | "enabled"
  | `channel:${string}`
  | `rule:${Kind}`
  | "repeatHours"
  | "maxPerHour"
  | "sendResolved"
  | "chat"
  | "privateSecrets"
  | "secretsInChat"
  | "mmSecretsInChat"
  | "role"
  | "namespaces"
  | "model";

export const ROWS: readonly RowId[] = [
  "enabled",
  ...KINDS.map((k): RowId => `rule:${k}`),
  "repeatHours",
  "maxPerHour",
  "sendResolved",
  "chat",
  "privateSecrets",
  "secretsInChat",
  "mmSecretsInChat",
  "role",
  "namespaces",
  "model",
];

/** Returns only the rows currently visible in the panel for keyboard cursor navigation. */
export function visibleRows(enabled: boolean, channelKeys: readonly string[] = [], primary = false): RowId[] {
  if (!enabled) return ["enabled"];
  const out: RowId[] = [
    "enabled",
    ...channelKeys.map((k): RowId => `channel:${k}`),
    ...kindsForCluster(primary).map((k): RowId => `rule:${k}`),
    "repeatHours",
    "maxPerHour",
    "sendResolved",
    "chat",
    "privateSecrets",
    "secretsInChat",
    "mmSecretsInChat",
    "role",
    "namespaces",
    "model",
  ];
  return out;
}

/** Filters/rewrites server tokenProblem for display inside the cluster Alerts editor. */
export function formatTokenProblem(problem?: string): string {
  const s = (problem ?? "").trim();
  if (!s) return "";
  // Backend errNoToken says "no bot token: set it in Admin > Clusters (Alerts), or in alerts.telegram.*".
  // Inside this editor that's just the unconfigured state, not a user error.
  if (/^no bot token\b/i.test(s)) return "";
  return s.replace(/\s*set it in Admin > Clusters \(Alerts\),?\s*(or\s+)?/i, " ").trim();
}

/** Rewrites backend token error text so it fits when shown inside the Alerts editor. */
export function fitTokenError(msg: string): string {
  return msg.replace(/set it in Admin > Clusters \(Alerts\),?\s*(or\s+)?/i, "paste one above, or set it in ");
}

export const DIALOG_KEYS: readonly (readonly [string, string])[] = [
  ["j / k / ↑ / ↓", "Move row cursor"],
  ["g / G", "First / last row"],
  ["Enter / Space", "Toggle or edit focused row"],
  ["s", "Save all changes"],
  ["d", "Discard all changes"],
  ["u", "Undo focused row's change"],
  ["R", "Reset focused row to default"],
  ["x", "Toggle clear bot token (applied on Save; super-admin)"],
  ["l", "Generate link code (super-admin)"],
  ["U", "Unlink focused channel (super-admin)"],
  ["t", "Send test alert to configured delivery channels"],
  ["r", "Refresh status and delivery log"],
  ["?", "Show or hide these keys"],
  ["Esc", "Close dialog (asks if unsaved)"],
];

export type TokenTestState =
  | { state: "running" }
  | { state: "ok"; text: string }
  | { state: "err"; error: string };

export interface ClusterAlertsPanelHandle {
  isDirty: () => boolean;
  save: () => Promise<string | null>;
  discard: () => void;
  focus: () => void;
}

export interface ClusterAlertsPanelProps {
  cluster: { id: string; displayName?: string; label?: string; primary?: boolean };
  /** True when mounted as a tab inside ClusterEditModal (uses the modal's shared Save/Discard bar). */
  embedded?: boolean;
  onChanged?: () => void;
  onFlash?: (msg: string, level?: "info" | "ok" | "warn" | "err") => void;
  onDirtyChange?: (dirty: boolean) => void;
  onDisplayName?: (name: string) => void;
  onOpenSetting?: (key: string) => void;
  ref?: (api: ClusterAlertsPanelHandle) => void;
}

export const idxOf = (id: RowId) => ROWS.indexOf(id);
export const when = (s?: string) => (s ? formatLocaleDateTime(s) : "never");
export const kindTitle = (k: Delivery["kind"]) => (k === "test" ? "Test message" : KIND_INFO[k].title);
export const noMouseFocus = (e: MouseEvent) => e.preventDefault();

export function ruleNsSummary(r: { include?: string[]; exclude?: string[] }): string {
  const inc = r.include ?? [];
  const exc = r.exclude ?? [];
  if (inc.length === 0 && exc.length === 0) return "all namespaces";
  return [inc.length ? `only: ${inc.join(", ")}` : "", exc.length ? `except: ${exc.join(", ")}` : ""].filter(Boolean).join(" · ");
}

export const sameList = (a?: readonly string[], b?: readonly string[]) => {
  const x = a ?? [];
  const y = b ?? [];
  return x.length === y.length && x.every((v, i) => v === y[i]);
};

export const sameRule = (a: Rule, b: Rule, k: Kind) =>
  a.enabled === b.enabled &&
  (a.severity || defaultSeverity(k)) === (b.severity || defaultSeverity(k)) &&
  (KIND_INFO[k].unit === undefined || (a.threshold ?? 0) === (b.threshold ?? 0)) &&
  (!KIND_INFO[k].scoped || (sameList(a.include, b.include) && sameList(a.exclude, b.exclude)));

export function tokenTestText(s: TokenTestState, replacing: boolean): string {
  if (s.state === "running") return "testing bot token…";
  if (s.state === "ok") return replacing ? `${s.text} — click Save token to replace` : s.text;
  return replacing ? `${s.error} (current token unchanged)` : s.error;
}

export function RowEditIcons(props: {
  resetDisabled: boolean;
  resetTitle: string;
  resetLabel: string;
  onReset: () => void;
  undoDisabled: boolean;
  undoLabel: string;
  onUndo: () => void;
}): JSX.Element {
  return (
    <span class="set-act">
      <button type="button" class="tool set-ico" tabindex="-1" disabled={props.resetDisabled} title={props.resetTitle} aria-label={props.resetLabel} onMouseDown={noMouseFocus} onClick={props.onReset}>
        ↺
      </button>
      <button type="button" class="tool set-ico" tabindex="-1" disabled={props.undoDisabled} title="Undo change (u)" aria-label={props.undoLabel} onMouseDown={noMouseFocus} onClick={props.onUndo}>
        ↶
      </button>
    </span>
  );
}
