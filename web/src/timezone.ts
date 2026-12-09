// Display timezone state and date/time formatting shared across Admin > Server,
// Statistics charts, Audit log, Alerts, Backup, Change history, Helm history, and Logs.
// When the server configures an IANA timezone (via --timezone / K9W_TIMEZONE / Admin > Server),
// all UI timestamps render in that zone; when empty, they use the browser's local timezone
// (and Statistics charts default to UTC unless overridden).

import { createSignal } from "solid-js";

const [serverTimezone, setServerTimezone] = createSignal("");
const [utcOverride, setUtcOverride] = createSignal(false);

/** Stores the cluster/server display timezone received from /api/me. */
export function noteServerTimezone(tz?: string): void {
  setServerTimezone((tz ?? "").trim());
}

/** Current server-configured IANA timezone, or "" when browser-local/default applies. */
export const currentTimezone = (): string => serverTimezone();

/** Whether the temporary UTC comparison toggle is active. */
export const isUtcOverride = (): boolean => utcOverride();

/** Sets or clears the temporary UTC comparison toggle. */
export function setUtcOverrideMode(on: boolean): void {
  setUtcOverride(on);
}

/** Toggles temporary UTC comparison mode without changing server settings. */
export function toggleUtcOverride(): boolean {
  const next = !utcOverride();
  setUtcOverride(next);
  return next;
}

const FALLBACK_TIMEZONES: readonly string[] = [
  "UTC",
  "Asia/Ho_Chi_Minh",
  "Asia/Bangkok",
  "Asia/Singapore",
  "Asia/Jakarta",
  "Asia/Tokyo",
  "Asia/Seoul",
  "Asia/Shanghai",
  "Asia/Hong_Kong",
  "Asia/Taipei",
  "Asia/Kolkata",
  "Asia/Dubai",
  "Europe/London",
  "Europe/Paris",
  "Europe/Berlin",
  "Europe/Amsterdam",
  "Europe/Zurich",
  "Europe/Moscow",
  "America/New_York",
  "America/Chicago",
  "America/Denver",
  "America/Los_Angeles",
  "America/Toronto",
  "America/Sao_Paulo",
  "Australia/Sydney",
  "Pacific/Auckland",
];

/** The browser's own IANA timezone name when available (e.g. "Asia/Ho_Chi_Minh"). */
export function browserTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "";
  } catch {
    return "";
  }
}

/** Curated / supported IANA timezone names for datalist completion in Admin > Server. */
export function commonTimezones(): string[] {
  const local = browserTimezone();
  let list: string[];
  try {
    const fn = (Intl as { supportedValuesOf?: (key: string) => string[] }).supportedValuesOf;
    list = typeof fn === "function" ? fn("timeZone") : [...FALLBACK_TIMEZONES];
  } catch {
    list = [...FALLBACK_TIMEZONES];
  }
  const seen = new Set<string>(["UTC"]);
  const out = ["UTC"];
  if (local && !seen.has(local)) {
    seen.add(local);
    out.push(local);
  }
  for (const z of list) {
    if (!seen.has(z)) {
      seen.add(z);
      out.push(z);
    }
  }
  return out;
}

/** True when `tz` is empty (browser local) or a valid IANA timezone name ("Local" is rejected). */
export function isValidTimezone(tz: string): boolean {
  const t = tz.trim();
  if (!t) return true;
  if (t.toLowerCase() === "local") return false;
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: t });
    return true;
  } catch {
    return false;
  }
}

const two = (n: number) => String(n).padStart(2, "0");

interface DateParts {
  y: string;
  m: string;
  d: string;
  H: string;
  M: string;
  S: string;
}

const partFormatters = new Map<string, Intl.DateTimeFormat>();

function getPartFormatter(tz: string): Intl.DateTimeFormat {
  let fmt = partFormatters.get(tz);
  if (!fmt) {
    fmt = new Intl.DateTimeFormat("en-US", {
      timeZone: tz,
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hourCycle: "h23",
    });
    partFormatters.set(tz, fmt);
  }
  return fmt;
}

function effectiveZone(tz?: string): string {
  if (tz !== undefined) return tz.trim();
  return utcOverride() ? "UTC" : currentTimezone();
}

function partsOf(date: Date, tz?: string): DateParts {
  const zone = effectiveZone(tz);
  if (!zone) {
    return {
      y: String(date.getFullYear()).padStart(4, "0"),
      m: two(date.getMonth() + 1),
      d: two(date.getDate()),
      H: two(date.getHours()),
      M: two(date.getMinutes()),
      S: two(date.getSeconds()),
    };
  }
  try {
    const out: Partial<DateParts> = {};
    for (const p of getPartFormatter(zone).formatToParts(date)) {
      if (p.type === "year") out.y = p.value;
      else if (p.type === "month") out.m = p.value;
      else if (p.type === "day") out.d = p.value;
      else if (p.type === "hour") out.H = p.value === "24" ? "00" : p.value;
      else if (p.type === "minute") out.M = p.value;
      else if (p.type === "second") out.S = p.value;
    }
    return {
      y: out.y ?? String(date.getFullYear()).padStart(4, "0"),
      m: out.m ?? two(date.getMonth() + 1),
      d: out.d ?? two(date.getDate()),
      H: out.H ?? two(date.getHours()),
      M: out.M ?? two(date.getMinutes()),
      S: out.S ?? two(date.getSeconds()),
    };
  } catch {
    return partsOf(date, "");
  }
}

function asDate(v: Date | string | number): Date | null {
  const d = v instanceof Date ? v : new Date(v);
  return Number.isNaN(d.getTime()) ? null : d;
}

/** Short offset label like "GMT+7" or "UTC" for an IANA timezone at `date`. */
export function timezoneOffsetLabel(tz: string, date = new Date()): string {
  const zone = tz.trim();
  if (!zone) return "";
  if (zone === "UTC" || zone === "Etc/UTC") return "UTC";
  try {
    const parts = new Intl.DateTimeFormat("en-US", { timeZone: zone, timeZoneName: "shortOffset" }).formatToParts(date);
    return parts.find((p) => p.type === "timeZoneName")?.value ?? zone;
  } catch {
    return zone;
  }
}

/** Compact label for the active display timezone badge. */
export function timezoneBadgeLabel(date = new Date()): string {
  if (utcOverride()) return "UTC (override)";
  const z = currentTimezone();
  if (z) return `${z} (${timezoneOffsetLabel(z, date)})`;
  const local = browserTimezone();
  const off = local ? timezoneOffsetLabel(local, date) : "";
  return off ? `Local (${off})` : "Local";
}

/** "YYYY-MM-DD" in the configured or browser-local timezone. */
export function formatYMD(v: Date | string | number, tz?: string, fallback?: string): string {
  const d = asDate(v);
  if (!d) return fallback ?? (typeof v === "string" ? v : "");
  const p = partsOf(d, tz);
  return `${p.y}-${p.m}-${p.d}`;
}

/** Compact "YYYYMMDD" date stamp in the configured or browser-local timezone. */
export function formatCompactYMD(v: Date | string | number, tz?: string): string {
  const d = asDate(v) ?? new Date();
  const p = partsOf(d, tz);
  return `${p.y}${p.m}${p.d}`;
}

/** Formats an RFC3339 log timestamp as "YYYY-MM-DD HH:MM:SS(.mmm)" in the effective timezone. */
export function formatLogTimestamp(raw: string, tz?: string): string {
  if (!raw) return "";
  const d = asDate(raw);
  if (!d) return raw;
  const p = partsOf(d, tz);
  const frac = /\.(\d+)(?:Z|[+-]\d\d:\d\d)$/.exec(raw)?.[1];
  const ms = frac ? `.${frac.slice(0, 3)}` : "";
  return `${p.y}-${p.m}-${p.d} ${p.H}:${p.M}:${p.S}${ms}`;
}

/** "YYYY-MM-DD HH:MM:SS" in the configured or browser-local timezone; fallback if invalid. */
export function formatYMDHMS(v: Date | string | number, tz?: string, fallback?: string): string {
  const d = asDate(v);
  if (!d) return fallback ?? (typeof v === "string" ? v : "");
  const p = partsOf(d, tz);
  return `${p.y}-${p.m}-${p.d} ${p.H}:${p.M}:${p.S}`;
}

/** "YYYY-MM-DD HH:MM" in the configured or browser-local timezone. */
export function formatYMDHM(v: Date | string | number, tz?: string, fallback?: string): string {
  const d = asDate(v);
  if (!d) return fallback ?? (typeof v === "string" ? v : "");
  const p = partsOf(d, tz);
  return `${p.y}-${p.m}-${p.d} ${p.H}:${p.M}`;
}

/** "MM-DD HH:MM:SS" in the configured or browser-local timezone (Audit log). */
export function formatMDHMS(v: Date | string | number, tz?: string, fallback?: string): string {
  const d = asDate(v);
  if (!d) return fallback ?? (typeof v === "string" ? v : "");
  const p = partsOf(d, tz);
  return `${p.m}-${p.d} ${p.H}:${p.M}:${p.S}`;
}

/** "HH:MM" in the configured or browser-local timezone. */
export function formatHM(v: Date | string | number, tz?: string): string {
  const d = asDate(v);
  if (!d) return "";
  const p = partsOf(d, tz);
  return `${p.H}:${p.M}`;
}

/** "HH:MM:SS" in the configured or browser-local timezone. */
export function formatHMS(v: Date | string | number, tz?: string): string {
  const d = asDate(v);
  if (!d) return "";
  const p = partsOf(d, tz);
  return `${p.H}:${p.M}:${p.S}`;
}

/** Compact stamp "YYYYMMDD-HHMMSS" for log downloads. */
export function formatFileStamp(v: Date | string | number, tz?: string): string {
  const d = asDate(v) ?? new Date();
  const p = partsOf(d, tz);
  return `${p.y}${p.m}${p.d}-${p.H}${p.M}${p.S}`;
}

/** Locale date+time respecting the configured server timezone when set. */
export function formatLocaleDateTime(v: Date | string | number, tz?: string): string {
  const d = asDate(v);
  if (!d) return typeof v === "string" ? v : "";
  const zone = effectiveZone(tz);
  try {
    return zone ? d.toLocaleString(undefined, { timeZone: zone }) : d.toLocaleString();
  } catch {
    return d.toLocaleString();
  }
}

/** Locale time respecting the configured server timezone when set. */
export function formatLocaleTime(v: Date | string | number, tz?: string): string {
  const d = asDate(v);
  if (!d) return typeof v === "string" ? v : "";
  const zone = effectiveZone(tz);
  try {
    return zone ? d.toLocaleTimeString(undefined, { timeZone: zone }) : d.toLocaleTimeString();
  } catch {
    return d.toLocaleTimeString();
  }
}
