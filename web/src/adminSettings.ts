// The Security and Server sections: which settings each shows, what an edit changes,
// what to send, and what the server's refusals mean. Pure.

import { ApiError, type DebugImage, type SettingGroup, type SettingInfo, type SettingKind } from "./api";
import { nsProblem } from "./access";
import { debugImageDescriptionProblem, debugImageProblem, MAX_DEBUG_IMAGES, normalizeImageRef } from "./imageRef";
import { describeScanSchedule } from "./securitySchedule";

export type SettingsSection = "security" | "server" | "backup";

export const SECTION_GROUPS: Record<SettingsSection, readonly SettingGroup[]> = {
  security: ["sessions", "access", "security"],
  server: ["features", "debug", "state", "network"],
  backup: ["backup"],
};

export const GROUP_TITLES: Record<SettingGroup, string> = {
  sessions: "Sessions",
  access: "Access",
  security: "Security scans",
  features: "Features",
  debug: "Debug",
  state: "State",
  network: "Network",
  backup: "Object storage",
};

/** Edits by key: a new value, or null to remove the web override. A key with no edit is unchanged. */
export type Edits = Readonly<Record<string, string | null>>;

/** The form of a value that is compared and sent: lists without blanks, bools as true/false, json-list canonical JSON. */
export function normalize(kind: SettingKind, v: string): string {
  const t = v.trim();
  switch (kind) {
    case "list":
      return t
        .split(",")
        .map((x) => x.trim())
        .filter(Boolean)
        .join(",");
    case "json-list": {
      const parsed = tryParseDebugImages(t);
      if (!parsed.ok) return t;
      return JSON.stringify(
        parsed.rows.map((r) => ({ image: r.image.trim(), description: r.description.trim() })),
      );
    }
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

/** Whether two values are the same setting: durations by length of time ("90s" is "1m30s"), lists without regard to order, the rest by their normal form. */
export function sameValue(kind: SettingKind, a: string, b: string): boolean {
  if (kind === "duration") {
    const x = parseDuration(a);
    const y = parseDuration(b);
    if (x !== null && y !== null) return x === y;
  }
  if (kind === "list") return [...parseList(a)].sort().join(",") === [...parseList(b)].sort().join(",");
  return normalize(kind, a) === normalize(kind, b);
}

/** The edits that change something, in the order of the settings. Keys the server no longer lists are dropped. */
export function changes(settings: readonly SettingInfo[], edits: Edits): Change[] {
  const out: Change[] = [];
  for (const s of settings) {
    if (!(s.key in edits)) continue;
    const to = edits[s.key]!;
    if (to !== null && sameValue(s.kind, to, s.value)) continue;
    if (to === null && s.source !== "web") continue;
    // A secret's value never comes from the server: "from" says only whether one is stored.
    const from = s.kind === "secret" ? (s.set ? "set" : "") : s.value;
    out.push({ key: s.key, kind: s.kind, from, to: to === null ? null : normalize(s.kind, to), confirm: s.confirm });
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
  if (kind === "secret") return v === "" ? "(not set)" : "••••••••";
  if (kind === "bool") return normalize(kind, v) === "true" ? "on" : "off";
  if (kind === "cron") return describeScanSchedule(v);
  if (kind === "json-list") {
    const rows = parseDebugImages(v);
    if (rows.length === 0) return "(empty)";
    return rows
      .map((r) => {
        const img = r.image.trim();
        const desc = r.description.trim();
        return desc ? `${img} (${desc})` : img;
      })
      .join(", ");
  }
  if (kind === "duration") {
    const t = parseDuration(v);
    if (t !== null && Number.isInteger(t)) return humanDuration(t);
  }
  return v === "" ? "(empty)" : v;
}

/** Settings set and removed together: the object storage's access key id and its secret. */
export const PAIRED_KEYS: Readonly<Record<string, string>> = {
  "backup-s3-access-key-id": "backup-s3-secret-access-key",
  "backup-s3-secret-access-key": "backup-s3-access-key-id",
};

/** The primary cluster's connection: still settings keys, but edited in Admin > Clusters, not in a section. */
export const PRIMARY_KEYS: readonly string[] = ["kubeconfig", "context"];

/** Parent switch key that must be on ("true") for a child setting to be shown in Admin > Server. */
export const SETTING_PARENT: Readonly<Record<string, string>> = {
  "debug-images": "feature-debug",
  "debug-sysadmin-profile": "feature-debug",
  "debug-node-role": "feature-debug",
  "debug-pod-ttl": "feature-debug",
};

/** Nesting depth of a setting under its parent switch (0 = top-level, 1 = child, 2 = grandchild). */
export function settingDepth(key: string): number {
  let depth = 0;
  let cur: string | undefined = SETTING_PARENT[key];
  while (cur) {
    depth++;
    cur = SETTING_PARENT[cur];
  }
  return depth;
}

/** Whether a setting should be visible given the current (including unsaved) values of its parent switches. */
export function isSettingVisible(key: string, settings: readonly SettingInfo[], edits: Edits): boolean {
  let parentKey: string | undefined = SETTING_PARENT[key];
  if (!parentKey) return true;
  const byKey = new Map(settings.map((s) => [s.key, s] as const));
  while (parentKey) {
    const p = byKey.get(parentKey);
    if (p) {
      const e = edits[p.key];
      const v = e === undefined || e === null ? p.value : e;
      if (normalize("bool", v) !== "true") return false;
    }
    parentKey = SETTING_PARENT[parentKey];
  }
  return true;
}

/** Nearest visible setting key for jumping/focusing: `key` when visible, else its closest visible parent switch. */
export function visibleAncestor(key: string, settings: readonly SettingInfo[], edits: Edits): string {
  let cur = key;
  while (!isSettingVisible(cur, settings, edits)) {
    const p = SETTING_PARENT[cur];
    if (!p) break;
    cur = p;
  }
  return cur;
}

/** The settings of a section, grouped in the section's order; groups with nothing are left out. */
export function groupsOf(section: SettingsSection, settings: readonly SettingInfo[]): { group: SettingGroup; items: SettingInfo[] }[] {
  return SECTION_GROUPS[section]
    .map((group) => ({ group, items: settings.filter((s) => s.group === group && !PRIMARY_KEYS.includes(s.key)) }))
    .filter((g) => g.items.length > 0);
}

const DURATION = /^(0|([0-9]+(\.[0-9]+)?(ns|us|µs|μs|ms|s|m|h))+)$/;

/** A hint about a value that the server would refuse; "" when it looks fine. The server decides. */
export function valueProblem(s: SettingInfo, v: string): string {
  if (s.kind === "duration" && !DURATION.test(v.trim())) return "a duration such as 30m or 1h30m";
  if (s.options?.length && !s.options.includes(v.trim())) return `one of ${s.options.join(", ")}`;
  return "";
}

/** Seconds until a deadline, never negative. */
export const secondsUntil = (deadlineMs: number, nowMs: number): number => Math.max(0, Math.ceil((deadlineMs - nowMs) / 1000));

/** Whether a URL is served from another origin or base path than the page: the admin has to go there. */
export function movedTo(url: string | undefined, here: string, base = ""): boolean {
  if (!url) return false;
  try {
    const u = new URL(url);
    return u.origin !== here || u.pathname.replace(/\/+$/, "") !== base.replace(/\/+$/, "");
  } catch {
    return false;
  }
}

/** In a cluster the settings are the Helm chart's: the console shows them and does not edit. */
export const MANAGED_SETTINGS_TEXT = "In a cluster the settings come from the Helm chart values and cannot be changed here: run helm upgrade <release> <chart> --reuse-values --set <value> and the pod restarts.";
export const MANAGED_GROUPS_TEXT = "In a cluster the groups come from the Helm chart (auth.groups): add or delete one with helm upgrade. Members are added here as usual.";

/** The keys of the Users view that create or delete groups: in a cluster they explain instead of failing (members are changed on the users). */
const GROUP_ACTIONS: readonly string[] = ["groupAdd", "groupDelete"];
export const isGroupAction = (action: string): boolean => GROUP_ACTIONS.includes(action);

/** Whether the server reports its settings as read-only (a cluster). */
export const isReadOnly = (s: { readOnly?: boolean } | null | undefined): boolean => s?.readOnly === true;

/** What the server's refusals mean for an admin, in words (the server's own text when it says it well). */
export function settingsErrorText(e: unknown): string {
  if (!(e instanceof ApiError)) return e instanceof Error ? e.message : String(e);
  switch (e.code) {
    case "stepup_required":
      return "cancelled: a change needs a two-factor verification";
    case "admin_required":
      return "only members of k9w:super-admin can change the settings";
    case "nothing_to_change":
      return "nothing to change: these are the values in use";
    case "groups_admin":
      return `the group allowlist must keep k9w:super-admin: ${e.message}`;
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
    case "confirm_expired":
      return "the time to confirm has passed: the previous settings come back";
    case "settings_managed":
      return e.message.includes("backup.objectStorage") ? e.message : MANAGED_SETTINGS_TEXT;
    case "endpoint_refused":
      return `the endpoint is refused (nothing was changed): ${e.message}`;
    case "backup_credentials":
      return `no access key: ${e.message}`;
    case "cluster_admin_required":
      return e.message;
    case "groups_managed":
      return MANAGED_GROUPS_TEXT;
    default:
      return e.status ? `${e.status} ${e.message}` : e.message;
  }
}

// ---- durations: days, hours, minutes and seconds fields <-> a Go duration string ----

const UNIT_SECONDS: Record<string, number> = { ns: 1e-9, us: 1e-6, "µs": 1e-6, "μs": 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600 };

/** A Go duration ("1h30m", "90s", "0s", "1.5s") in seconds; null when it is not one. */
export function parseDuration(v: string): number | null {
  const t = v.trim();
  if (t === "0") return 0;
  if (!DURATION.test(t)) return null;
  let total = 0;
  for (const m of t.matchAll(/([0-9]+(?:\.[0-9]+)?)(ns|us|µs|μs|ms|s|m|h)/g)) total += Number(m[1]) * UNIT_SECONDS[m[2]!]!;
  return Math.round(total * 1e9) / 1e9;
}

export interface DurationParts {
  d: number;
  h: number;
  m: number;
  s: number;
}

export const DURATION_UNITS = ["d", "h", "m", "s"] as const;
export type DurationUnit = (typeof DURATION_UNITS)[number];

/** Whole seconds as days (24 h), hours, minutes and seconds; null for a fraction of a second. */
export function durationParts(total: number): DurationParts | null {
  if (!Number.isInteger(total) || total < 0) return null;
  return { d: Math.floor(total / 86400), h: Math.floor((total % 86400) / 3600), m: Math.floor((total % 3600) / 60), s: total % 60 };
}

export const partsSeconds = (p: DurationParts): number => ((p.d * 24 + p.h) * 60 + p.m) * 60 + p.s;

/** Go's own form of a duration (time.Duration.String): 131400 -> "36h30m0s". Go has no day unit, so days are hours. */
export function formatDuration(total: number): string {
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (h > 0) return `${h}h${m}m${s}s`;
  if (m > 0) return `${m}m${s}s`;
  return `${s}s`;
}

/** "1 day 12 h 30 min", "45 s", "0 s". */
export function humanDuration(total: number): string {
  const p = durationParts(total);
  if (!p) return `${total} s`;
  const out: string[] = [];
  if (p.d) out.push(`${p.d} ${p.d === 1 ? "day" : "days"}`);
  if (p.h) out.push(`${p.h} h`);
  if (p.m) out.push(`${p.m} min`);
  if (p.s || out.length === 0) out.push(`${p.s} s`);
  return out.join(" ");
}

/** The text of the four fields as numbers (a blank field is 0); null when one is not a whole number of 0 or more. */
export function parseParts(t: Record<DurationUnit, string>): DurationParts | null {
  const n = (x: string) => (x.trim() === "" ? 0 : /^[0-9]{1,9}$/.test(x.trim()) ? Number(x.trim()) : NaN);
  const p = { d: n(t.d), h: n(t.h), m: n(t.m), s: n(t.s) };
  return Object.values(p).some(Number.isNaN) ? null : p;
}

/** The server's limits of the duration settings (config.Load), as a friendly message; "" when the value fits. `other` reads another duration setting's seconds. */
export function durationProblem(key: string, secs: number, other: (key: string) => number | null = () => null): string {
  switch (key) {
    case "session-idle-timeout": {
      if (secs < 60) return "at least 1 min";
      const max = other("session-absolute-timeout");
      return max !== null && secs > max ? `not longer than the absolute timeout (${humanDuration(max)})` : "";
    }
    case "session-absolute-timeout": {
      if (secs < 60) return "at least 1 min";
      if (secs > 12 * 3600) return "at most 12 h (a login never lasts longer)";
      const min = other("session-idle-timeout");
      return min !== null && secs < min ? `not shorter than the idle timeout (${humanDuration(min)})` : "";
    }
    case "state-read-timeout": {
      if (secs < 5 || secs > 120) return "between 5 s and 2 min";
      const max = other("state-unreadable-after");
      return max !== null && secs > max ? `at most the unreadable window (${humanDuration(max)})` : "";
    }
    case "state-unreadable-after": {
      if (secs < 30 || secs > 900) return "between 30 s and 15 min";
      const min = other("state-read-timeout");
      return min !== null && secs < min ? `at least the read timeout (${humanDuration(min)})` : "";
    }
    case "exec-idle-timeout":
      return secs < 1 || secs > 86400 ? "between 1 s and 24 h" : "";
    case "debug-pod-ttl":
      return secs < 300 || secs > 86400 ? "between 5 min and 24 h" : "";
    default:
      return "";
  }
}

/** Inline problems of the edited durations, by key (advisory: the server decides on save). */
export function durationProblems(settings: readonly SettingInfo[], edits: Edits): Record<string, string> {
  const byKey = new Map(settings.filter((s) => s.kind === "duration").map((s) => [s.key, s] as const));
  const secsOf = (s: SettingInfo): number | null => {
    const e = edits[s.key];
    return parseDuration(e === null ? s.default : e ?? s.value);
  };
  const other = (k: string) => {
    const s = byKey.get(k);
    if (!s) return null;
    // An idle timeout nobody set follows the absolute one on the server, so it cannot be in the way.
    if (k === "session-idle-timeout" && edits[k] === undefined && s.source === "default") return null;
    return secsOf(s);
  };
  const out: Record<string, string> = {};
  for (const s of byKey.values()) {
    const e = edits[s.key];
    if (e === undefined || e === null) continue;
    const secs = secsOf(s);
    const p = secs === null ? "" : durationProblem(s.key, secs, other);
    if (p) out[s.key] = p;
  }
  return out;
}

// ---- lists ----

export function parseList(v: string): string[] {
  return normalize("list", v).split(",").filter(Boolean);
}

/** The groups a person can pick: the allowlist, the defaults and the groups users have, once each, alphabetical. */
export function groupOptions(...sources: readonly (readonly string[])[]): string[] {
  return [...new Set(sources.flat())].sort();
}

/** The selection with one option toggled; required ones stay in. The result follows the order of the options. */
export function toggleOption(options: readonly string[], selected: readonly string[], item: string, required: readonly string[] = []): string[] {
  const on = new Set(selected);
  if (!required.includes(item)) {
    if (on.has(item)) on.delete(item);
    else on.add(item);
  }
  for (const r of required) on.add(r);
  return options.filter((o) => on.has(o));
}

const IPV4 = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/;

function ipv6Ok(a: string): boolean {
  if (!/^[0-9a-fA-F:.]+$/.test(a) || !a.includes(":") || a.split("::").length > 2) return false;
  let groups = a.split(":");
  let need = 8;
  const last = groups[groups.length - 1]!;
  if (last.includes(".")) {
    if (!IPV4.test(last)) return false;
    groups = groups.slice(0, -1);
    need = 6;
  }
  const parts = groups.filter((g) => g !== "");
  if (!parts.every((g) => /^[0-9a-fA-F]{1,4}$/.test(g))) return false;
  return a.includes("::") ? parts.length < need : parts.length === need;
}

/** Why one entry is not an IP address or CIDR (as config.ParseCIDRs reads it); "" when it is. */
export function cidrProblem(entry: string): string {
  const [addr, bits, ...rest] = entry.split("/");
  if (rest.length > 0 || !addr) return "not an IP address or CIDR";
  const v4 = IPV4.test(addr);
  if (!v4 && !ipv6Ok(addr)) return "not an IP address or CIDR";
  if (bits === undefined) return "";
  if (!/^[0-9]{1,3}$/.test(bits) || Number(bits) > (v4 ? 32 : 128)) return `the prefix length must be 0-${v4 ? 32 : 128}`;
  if (Number(bits) === 0) return "trusting every address defeats the purpose";
  return "";
}

/** The first bad entry of a comma-separated list of IPs and CIDRs, as a sentence; "" when all are fine. */
export function cidrListProblem(v: string): string {
  for (const e of parseList(v)) {
    const p = cidrProblem(e);
    if (p) return `"${e}": ${p}`;
  }
  return "";
}

export interface DebugImageRowProblem {
  image: string;
  description: string;
}

function tryParseDebugImages(raw: string): { ok: true; rows: DebugImage[] } | { ok: false; error: string } {
  const t = raw.trim();
  if (t === "") return { ok: true, rows: [] };
  if (t.startsWith("[") && (t.endsWith("]") || /[{}\"]/.test(t))) {
    try {
      const parsed: unknown = JSON.parse(t);
      if (!Array.isArray(parsed)) return { ok: false, error: "expected a JSON list of images" };
      const rows: DebugImage[] = [];
      for (const item of parsed) {
        if (typeof item === "string") {
          rows.push({ image: item, description: "" });
        } else if (item && typeof item === "object" && !Array.isArray(item)) {
          const obj = item as Record<string, unknown>;
          rows.push({
            image: typeof obj.image === "string" ? obj.image : "",
            description: typeof obj.description === "string" ? obj.description : "",
          });
        } else {
          return { ok: false, error: "each image entry must be an object or string" };
        }
      }
      return { ok: true, rows };
    } catch {
      return { ok: false, error: "invalid debug images JSON list" };
    }
  }
  // Legacy comma-separated list of OCI image references (empty descriptions).
  const rows = t
    .split(",")
    .map((x) => x.trim())
    .filter(Boolean)
    .map((image) => ({ image, description: "" }));
  return { ok: true, rows };
}

/** Parses a debug-images setting value (JSON array or legacy comma list) into structured rows. */
export function parseDebugImages(raw: string): DebugImage[] {
  const r = tryParseDebugImages(raw);
  return r.ok ? r.rows : [];
}

/** Encodes draft debug image rows without trimming so inputs do not shift under the cursor while typing. */
export function serializeDebugImages(rows: readonly DebugImage[]): string {
  return JSON.stringify(rows.map((r) => ({ image: r.image, description: r.description })));
}

/** Per-row and list-level validation for debug-images (max 32 rows, valid OCI refs, no duplicates after docker.io/library/ normalisation, printable <= 80 char descriptions). */
export function debugImageRowsProblems(rows: readonly DebugImage[]): { list: string; rows: DebugImageRowProblem[] } {
  const list = rows.length > MAX_DEBUG_IMAGES ? `at most ${MAX_DEBUG_IMAGES} images are allowed` : "";
  const seen = new Set<string>();
  const rowProbs: DebugImageRowProblem[] = rows.map((r) => {
    let image = debugImageProblem(r.image);
    if (!image) {
      const norm = normalizeImageRef(r.image);
      if (norm && seen.has(norm)) image = "duplicate image";
      else if (norm) seen.add(norm);
    }
    const description = debugImageDescriptionProblem(r.description);
    return { image, description };
  });
  return { list, rows: rowProbs };
}

/** First validation problem of a debug-images setting value (JSON list or legacy comma list), or "". */
export function debugImageListProblem(v: string): string {
  const parsed = tryParseDebugImages(v);
  if (!parsed.ok) return parsed.error;
  const { list, rows } = debugImageRowsProblems(parsed.rows);
  if (list) return list;
  for (let i = 0; i < rows.length; i++) {
    const p = rows[i]!;
    if (p.image) return `row ${i + 1}: ${p.image}`;
    if (p.description) return `row ${i + 1} description: ${p.description}`;
  }
  return "";
}

/** Validation for debug-node-namespace (non-empty DNS-1123 label). */
export function debugNamespaceProblem(v: string): string {
  const t = v.trim();
  if (t === "") return "a namespace name is required";
  return nsProblem(t);
}

// ---- the dialog that guards leaving with unsaved edits ----

/** "Unsaved changes in Security: 3 changes". */
export function unsavedTitle(section: string, n: number): string {
  return `Unsaved changes in ${section}: ${n} ${n === 1 ? "change" : "changes"}`;
}

let pendingSettingFocus: string | null = null;

/** Queues a setting key so Admin > Security/Server focuses and scrolls to it on open. */
export function presetSettingFocus(key: string): void {
  pendingSettingFocus = key;
}

/** Returns and clears the queued setting key, if any. */
export function takeSettingFocus(): string | null {
  const k = pendingSettingFocus;
  pendingSettingFocus = null;
  return k;
}
