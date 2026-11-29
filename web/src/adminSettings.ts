// The Security and Server sections: which settings each shows, what an edit changes,
// what to send, and what the server's refusals mean. Pure.

import { ApiError, type SettingGroup, type SettingInfo, type SettingKind } from "./api";

export type SettingsSection = "security" | "server";

/** Security = sessions + access; Server = features + network, in this order. */
export const SECTION_GROUPS: Record<SettingsSection, readonly SettingGroup[]> = {
  security: ["sessions", "access"],
  server: ["features", "network"],
};

export const GROUP_TITLES: Record<SettingGroup, string> = {
  sessions: "Sessions",
  access: "Access",
  features: "Features",
  network: "Network",
};

/** Edits by key: a new value, or null to remove the web override. A key with no edit is unchanged. */
export type Edits = Readonly<Record<string, string | null>>;

/** The form of a value that is compared and sent: lists without blanks, bools as true/false. */
export function normalize(kind: SettingKind, v: string): string {
  const t = v.trim();
  switch (kind) {
    case "list":
      return t
        .split(",")
        .map((x) => x.trim())
        .filter(Boolean)
        .join(",");
    case "bool":
      return /^(true|1|t|yes|on)$/i.test(t) ? "true" : "false";
    default:
      return t;
  }
}

/**
 * The edits with one key set. The text is kept as typed (a field must not change under the
 * cursor); changes() decides whether it differs. A reset needs a web value to remove.
 */
export function withEdit(edits: Edits, s: SettingInfo, v: string | null): Edits {
  const next = { ...edits };
  if (v === null && s.source !== "web") delete next[s.key];
  else next[s.key] = v;
  return next;
}

/** The edits without one key. */
export function withoutEdit(edits: Edits, key: string): Edits {
  const next = { ...edits };
  delete next[key];
  return next;
}

export interface Change {
  key: string;
  kind: SettingKind;
  from: string;
  /** null: back to the flag, environment or default. */
  to: string | null;
  confirm: boolean;
}

/** The edits that change something, in the order of the settings. Keys the server no longer lists are dropped. */
export function changes(settings: readonly SettingInfo[], edits: Edits): Change[] {
  const out: Change[] = [];
  for (const s of settings) {
    if (!(s.key in edits)) continue;
    const to = edits[s.key]!;
    if (to !== null && normalize(s.kind, to) === normalize(s.kind, s.value)) continue;
    if (to === null && s.source !== "web") continue;
    out.push({ key: s.key, kind: s.kind, from: s.value, to: to === null ? null : normalize(s.kind, to), confirm: s.confirm });
  }
  return out;
}

/** The body of PUT /api/admin/settings. */
export function putValues(cs: readonly Change[]): Record<string, string | null> {
  return Object.fromEntries(cs.map((c) => [c.key, c.to]));
}

/** Any change that needs the confirmation window (and so a rollback if it is missed). */
export const needsConfirm = (cs: readonly Change[]): boolean => cs.some((c) => c.confirm);

/** A value as people read it in a summary. */
export function showValue(kind: SettingKind, v: string): string {
  if (kind === "bool") return normalize(kind, v) === "true" ? "on" : "off";
  return v === "" ? "(empty)" : v;
}

/** The settings of a section, grouped in the section's order; groups with nothing are left out. */
export function groupsOf(section: SettingsSection, settings: readonly SettingInfo[]): { group: SettingGroup; items: SettingInfo[] }[] {
  return SECTION_GROUPS[section]
    .map((group) => ({ group, items: settings.filter((s) => s.group === group) }))
    .filter((g) => g.items.length > 0);
}

const DURATION = /^(0|([0-9]+(\.[0-9]+)?(ns|us|µs|μs|ms|s|m|h))+)$/;

/** A hint about a value that the server would refuse; "" when it looks fine. The server decides. */
export function valueProblem(s: SettingInfo, v: string): string {
  if (s.kind === "duration" && !DURATION.test(v.trim())) return "a duration such as 30m or 1h30m";
  return "";
}

/** Seconds until a deadline, never negative. */
export const secondsUntil = (deadlineMs: number, nowMs: number): number => Math.max(0, Math.ceil((deadlineMs - nowMs) / 1000));

/** Whether a URL is served from another origin than the page: the admin has to go there. */
export function movedTo(url: string | undefined, here: string): boolean {
  if (!url) return false;
  try {
    return new URL(url).origin !== here;
  } catch {
    return false;
  }
}

/** What the server's refusals mean for an admin, in words (the server's own text when it says it well). */
export function settingsErrorText(e: unknown): string {
  if (!(e instanceof ApiError)) return e instanceof Error ? e.message : String(e);
  switch (e.code) {
    case "stepup_required":
      return "cancelled: a change needs your authenticator code";
    case "admin_required":
      return "only members of k9w:admin can change the settings";
    case "nothing_to_change":
      return "nothing to change: these are the values in use";
    case "groups_admin":
      return `the group allowlist must keep k9w:admin: ${e.message}`;
    case "groups_in_use":
      return `a group is still in use, so it cannot leave the allowlist: ${e.message}`;
    case "cluster_unreachable":
      return `the cluster cannot be reached with these settings (nothing was changed): ${e.message}`;
    case "invalid_setting":
      return `invalid value: ${e.message}`;
    case "unknown_setting":
      return `this server does not know that setting: ${e.message}`;
    case "nothing_pending":
      return "there is nothing to confirm (it was confirmed or rolled back already)";
    default:
      return e.status ? `${e.status} ${e.message}` : e.message;
  }
}
