// Display timezone state and date/time formatting shared across Profile > Preferences,
// Admin > Server, Statistics charts, Audit log, Alerts, Backup, Change history, Helm history,
// and Logs. Precedence: personal (k9w.timezone) > server (/api/me) > browser local.
// A personal value of "browser" forces the browser's local timezone even if the server sets one.

import { createSignal } from "solid-js";
import type { Opt } from "./listbox";
import { onPrefsApplied, prefChanged } from "./prefsBus";

export const TIMEZONE_KEY = "k9w.timezone";
export const BROWSER_TIMEZONE = "browser";

function readPersonalTimezone(): string {
  try {
    const raw = typeof localStorage === "undefined" ? null : localStorage.getItem(TIMEZONE_KEY);
    if (!raw) return "";
    if (raw === BROWSER_TIMEZONE) return BROWSER_TIMEZONE;
    const t = raw.trim();
    if (!t || t !== raw || !isValidTimezone(t)) return "";
    return t;
  } catch {
    return "";
  }
}

const [serverTz, setServerTz] = createSignal("");
const [personalTz, setPersonalTz] = createSignal(readPersonalTimezone());
const [utcOverride, setUtcOverride] = createSignal(false);

/** Stores the cluster/server display timezone received from /api/me. */
export function noteServerTimezone(tz?: string): void {
  setServerTz((tz ?? "").trim());
}

/** The server-configured IANA timezone, or "" when none is set. */
export const serverTimezone = (): string => serverTz();

/**
 * The user's personal timezone preference:
 * - "" (absent): follow the server default
 * - "browser": always use the browser's local timezone
 * - an IANA timezone name (e.g. "Asia/Tokyo")
 */
export const personalTimezone = (): string => personalTz();

/** Sets the personal display timezone preference and syncs it with the account. */
export function setPersonalTimezone(tz: string): boolean {
  const v = tz.trim();
  if (v !== "" && v !== BROWSER_TIMEZONE && !isValidTimezone(v)) return false;
  setPersonalTz(v);
  try {
    if (typeof localStorage !== "undefined") {
      if (v === "") localStorage.removeItem(TIMEZONE_KEY);
      else localStorage.setItem(TIMEZONE_KEY, v);
    }
  } catch {
    // storage disabled: keep in memory for this tab
  }
  prefChanged();
  return true;
}

/** Re-reads the personal timezone from localStorage (called when account prefs are applied). */
export function reloadPersonalTimezone(): void {
  setPersonalTz(readPersonalTimezone());
}

onPrefsApplied(reloadPersonalTimezone);

/**
 * Active display IANA timezone, or "" when browser-local applies.
 * Precedence: personal > server > browser ("browser" forces browser local even if server sets one).
 */
export const currentTimezone = (): string => {
  const p = personalTz();
  if (p === BROWSER_TIMEZONE) return "";
  if (p !== "") return p;
  return serverTz();
};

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

/** Maps legacy ICU/V8 timezone names to modern canonical IANA TZDB names. */
const LEGACY_TO_CANONICAL: Record<string, string> = {
  "Africa/Asmera": "Africa/Asmara",
  "America/Buenos_Aires": "America/Argentina/Buenos_Aires",
  "America/Catamarca": "America/Argentina/Catamarca",
  "America/Coral_Harbour": "America/Atikokan",
  "America/Cordoba": "America/Argentina/Cordoba",
  "America/Godthab": "America/Nuuk",
  "America/Indianapolis": "America/Indiana/Indianapolis",
  "America/Jujuy": "America/Argentina/Jujuy",
  "America/Louisville": "America/Kentucky/Louisville",
  "America/Mendoza": "America/Argentina/Mendoza",
  "America/Santa_Isabel": "America/Tijuana",
  "Asia/Calcutta": "Asia/Kolkata",
  "Asia/Dacca": "Asia/Dhaka",
  "Asia/Katmandu": "Asia/Kathmandu",
  "Asia/Macao": "Asia/Macau",
  "Asia/Rangoon": "Asia/Yangon",
  "Asia/Saigon": "Asia/Ho_Chi_Minh",
  "Asia/Thimbu": "Asia/Thimphu",
  "Asia/Ulan_Bator": "Asia/Ulaanbaatar",
  "Atlantic/Faeroe": "Atlantic/Faroe",
  "Etc/GMT": "UTC",
  "Etc/UTC": "UTC",
  "Europe/Kiev": "Europe/Kyiv",
  "Pacific/Enderbury": "Pacific/Kanton",
  "Pacific/Ponape": "Pacific/Pohnpei",
  "Pacific/Truk": "Pacific/Chuuk",
};

const CANONICAL_ALIASES: Record<string, string[]> = {};
for (const [legacy, canon] of Object.entries(LEGACY_TO_CANONICAL)) {
  (CANONICAL_ALIASES[canon] ??= []).push(legacy);
}

/** Normalizes legacy ICU/V8 aliases (e.g. "Asia/Saigon") to canonical IANA names ("Asia/Ho_Chi_Minh"). */
export function canonicalTimezone(tz: string): string {
  const t = tz.trim();
  return LEGACY_TO_CANONICAL[t] ?? t;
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
  "Europe/Kyiv",
  "Europe/Moscow",
  "America/New_York",
  "America/Chicago",
  "America/Denver",
  "America/Los_Angeles",
  "America/Toronto",
  "America/Sao_Paulo",
  "America/Argentina/Buenos_Aires",
  "Australia/Sydney",
  "Pacific/Auckland",
];

/** The browser's own canonical IANA timezone name when available (e.g. "Asia/Ho_Chi_Minh"). */
export function browserTimezone(): string {
  try {
    return canonicalTimezone(Intl.DateTimeFormat().resolvedOptions().timeZone || "");
  } catch {
    return "";
  }
}

/** Canonical IANA world timezone names (UTC first, then sorted A-Z). */
export function commonTimezones(): string[] {
  let list: string[] = [];
  try {
    const fn = (Intl as { supportedValuesOf?: (key: string) => string[] }).supportedValuesOf;
    if (typeof fn === "function") list = fn("timeZone");
  } catch {
    // ignore; fall back to bundled list below
  }
  const seen = new Set<string>(["UTC"]);
  const rest: string[] = [];
  for (const raw of [...list, ...FALLBACK_TIMEZONES]) {
    const z = canonicalTimezone(raw);
    if (!z || seen.has(z)) continue;
    seen.add(z);
    rest.push(z);
  }
  rest.sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return ["UTC", ...rest];
}

let cachedWorld: { key: string; opts: Opt[] } | undefined;

function worldTimezoneOpts(): Opt[] {
  const zones = commonTimezones();
  const key = zones.join("\n");
  if (cachedWorld?.key === key) return cachedWorld.opts;
  const now = new Date();
  const opts: Opt[] = zones.map((z) => {
    const off = timezoneOffsetLabel(z, now);
    const utcAlias = off.startsWith("GMT") ? `UTC${off.slice(3)}` : "";
    const aliases = CANONICAL_ALIASES[z] ?? [];
    const keywords = [utcAlias, ...aliases].filter(Boolean).join(" ") || undefined;
    return { value: z, label: z, note: off && off !== z ? off : undefined, keywords };
  });
  cachedWorld = { key, opts };
  return opts;
}

/** Dropdown options for Admin > Server timezone: Browser local (""), canonical world IANA zones, plus current if non-canonical. */
export function timezoneOptions(current?: string): Opt[] {
  const local = browserTimezone();
  const localOff = local ? timezoneOffsetLabel(local) : "";
  const localKeywords = local
    ? [localOff.startsWith("GMT") ? `UTC${localOff.slice(3)}` : "", ...(CANONICAL_ALIASES[local] ?? [])].filter(Boolean).join(" ") || undefined
    : undefined;
  const out: Opt[] = [
    {
      value: "",
      label: local ? `Browser local (${local})` : "Browser local",
      note: localOff || undefined,
      keywords: localKeywords,
    },
  ];
  const world = worldTimezoneOpts();
  const cur = (current ?? "").trim();
  if (cur && !world.some((o) => o.value === cur)) {
    const off = timezoneOffsetLabel(cur);
    out.push({ value: cur, label: cur, note: off && off !== cur ? off : undefined });
  }
  out.push(...world);
  return out;
}

/** Dropdown options for Profile > Preferences timezone: Server default (""), Browser local ("browser"), and IANA zones. */
export function profileTimezoneOptions(current?: string): Opt[] {
  const srv = serverTz();
  const local = browserTimezone();
  const localOff = local ? timezoneOffsetLabel(local) : "";
  const srvOff = srv ? timezoneOffsetLabel(srv) : localOff;
  const localKeywords = local
    ? [localOff.startsWith("GMT") ? `UTC${localOff.slice(3)}` : "", ...(CANONICAL_ALIASES[local] ?? [])].filter(Boolean).join(" ") || undefined
    : undefined;
  const out: Opt[] = [
    {
      value: "",
      label: srv ? `Server default (${srv})` : local ? `Auto (${local})` : "Auto (browser local)",
      note: srvOff || undefined,
      keywords: srv ? [srvOff.startsWith("GMT") ? `UTC${srvOff.slice(3)}` : "", ...(CANONICAL_ALIASES[srv] ?? [])].filter(Boolean).join(" ") || undefined : localKeywords,
    },
    {
      value: BROWSER_TIMEZONE,
      label: local ? `Browser local (${local})` : "Browser local",
      note: localOff || undefined,
      keywords: localKeywords,
    },
  ];
  const world = worldTimezoneOpts();
  const cur = (current ?? "").trim();
  if (cur && cur !== BROWSER_TIMEZONE && !world.some((o) => o.value === cur)) {
    const off = timezoneOffsetLabel(cur);
    out.push({ value: cur, label: cur, note: off && off !== cur ? off : undefined });
  }
  out.push(...world);
  return out;
}

/** True when `tz` is empty (browser local) or a valid IANA timezone name ("Local" is rejected). */
export function isValidTimezone(tz: string): boolean {
  const t = tz.trim();
  if (!t) return true;
  if (t.length > 64 || t.toLowerCase() === "local" || t.startsWith("/") || t.includes("..") || t.includes("\\") || /[\u0000-\u001f\u007f]/.test(t)) return false;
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

/** The instant of a "YYYY-MM-DDTHH:MM(:SS)" wall time read in the effective display zone, or
    NaN. The reverse of formatYMDHMS, for date and time inputs. */
export function parseZonedInput(value: string, tz?: string): number {
  const m = /^(\d{4})-(\d\d)-(\d\d)T(\d\d):(\d\d)(?::(\d\d))?/.exec(value);
  if (!m) return NaN;
  const wall = Date.UTC(+m[1]!, +m[2]! - 1, +m[3]!, +m[4]!, +m[5]!, +(m[6] ?? 0));
  const offset = (at: number) => Date.parse(formatYMDHMS(at, tz).replace(" ", "T") + "Z") - at;
  // Twice: the first guess may sit on the other side of a daylight saving change.
  return wall - offset(wall - offset(wall));
}
