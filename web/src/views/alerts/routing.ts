// The routing configuration as a form model, and the conversion to and from the Alertmanager
// YAML (route tree, receivers, inhibit rules, time intervals). Parts of the YAML that the form
// does not edit are kept in `extra` / `rest` so that Form <-> YAML keeps them.

import { parse, stringify } from "yaml";
import type { Bindings } from "./amApi";
import { formatMatcher, matchersError, parseMatcher, type Matcher } from "./matchers";

export interface RouteForm {
  receiver: string;
  groupBy: string[];
  groupWait: string;
  groupInterval: string;
  repeatInterval: string;
  continue: boolean;
  matchers: Matcher[];
  muteTimeIntervals: string[];
  activeTimeIntervals: string[];
  routes: RouteForm[];
  extra?: Record<string, unknown>;
}

export interface WebhookForm {
  url: string;
  extra?: Record<string, unknown>;
}

export interface ReceiverForm {
  name: string;
  /** k9w channel ids (from the bindings, not the YAML). */
  channels: string[];
  webhooks: WebhookForm[];
  /** send_resolved of the webhook URLs. */
  sendResolved: boolean;
  /** Custom message template of the k9w channels (bindings). */
  title: string;
  text: string;
  extra?: Record<string, unknown>;
}

export interface InhibitForm {
  sourceMatchers: Matcher[];
  targetMatchers: Matcher[];
  equal: string[];
  extra?: Record<string, unknown>;
}

export interface TimeEntryForm {
  /** "09:00-17:00, 22:00-23:30" */
  times: string;
  weekdays: string;
  daysOfMonth: string;
  months: string;
  years: string;
  location: string;
}

export interface TimeIntervalForm {
  name: string;
  entries: TimeEntryForm[];
}

export interface ConfigForm {
  route: RouteForm;
  receivers: ReceiverForm[];
  inhibit: InhibitForm[];
  timeIntervals: TimeIntervalForm[];
  /** Other top-level keys, kept as they are. */
  rest: Record<string, unknown>;
}

export type ParseResult = { ok: true; form: ConfigForm } | { ok: false; error: string; line?: number };

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);
const strs = (v: unknown): string[] => (Array.isArray(v) ? v.map((x) => String(x)) : []);
const str = (v: unknown): string => (v === undefined || v === null ? "" : String(v));

export function emptyRoute(): RouteForm {
  return { receiver: "", groupBy: [], groupWait: "", groupInterval: "", repeatInterval: "", continue: false, matchers: [], muteTimeIntervals: [], activeTimeIntervals: [], routes: [] };
}

export const emptyReceiver = (name = ""): ReceiverForm => ({ name, channels: [], webhooks: [], sendResolved: true, title: "", text: "" });
export const emptyInhibit = (): InhibitForm => ({ sourceMatchers: [], targetMatchers: [], equal: [] });
export const emptyTimeEntry = (): TimeEntryForm => ({ times: "", weekdays: "", daysOfMonth: "", months: "", years: "", location: "" });

export function emptyForm(): ConfigForm {
  return { route: emptyRoute(), receivers: [], inhibit: [], timeIntervals: [], rest: {} };
}

// ---- YAML -> form ----

function matchersOf(o: Record<string, unknown>, key: string, legacy: string, legacyRe: string): Matcher[] {
  const out: Matcher[] = [];
  for (const s of strs(o[key])) {
    const m = parseMatcher(s);
    if (m) out.push(m);
    else out.push({ name: s, op: "=", value: "" });
  }
  if (isObj(o[legacy])) for (const [k, v] of Object.entries(o[legacy])) out.push({ name: k, op: "=", value: str(v) });
  if (isObj(o[legacyRe])) for (const [k, v] of Object.entries(o[legacyRe])) out.push({ name: k, op: "=~", value: str(v) });
  return out;
}

const ROUTE_KEYS = new Set(["receiver", "group_by", "group_wait", "group_interval", "repeat_interval", "continue", "matchers", "match", "match_re", "mute_time_intervals", "active_time_intervals", "routes"]);

function routeOf(v: unknown): RouteForm {
  const o = isObj(v) ? v : {};
  const extra: Record<string, unknown> = {};
  for (const [k, val] of Object.entries(o)) if (!ROUTE_KEYS.has(k)) extra[k] = val;
  return {
    receiver: str(o.receiver),
    groupBy: strs(o.group_by),
    groupWait: str(o.group_wait),
    groupInterval: str(o.group_interval),
    repeatInterval: str(o.repeat_interval),
    continue: o.continue === true,
    matchers: matchersOf(o, "matchers", "match", "match_re"),
    muteTimeIntervals: strs(o.mute_time_intervals),
    activeTimeIntervals: strs(o.active_time_intervals),
    routes: Array.isArray(o.routes) ? o.routes.map(routeOf) : [],
    ...(Object.keys(extra).length ? { extra } : {}),
  };
}

function receiverOf(v: unknown, bindings: Bindings): ReceiverForm {
  const o = isObj(v) ? v : {};
  const extra: Record<string, unknown> = {};
  for (const [k, val] of Object.entries(o)) if (k !== "name" && k !== "webhook_configs") extra[k] = val;
  const hooks = Array.isArray(o.webhook_configs) ? o.webhook_configs : [];
  const webhooks: WebhookForm[] = hooks.map((h) => {
    const ho = isObj(h) ? h : {};
    const rest: Record<string, unknown> = {};
    for (const [k, val] of Object.entries(ho)) if (k !== "url" && k !== "send_resolved") rest[k] = val;
    return { url: str(ho.url), ...(Object.keys(rest).length ? { extra: rest } : {}) };
  });
  const name = str(o.name);
  const b = bindings[name];
  return {
    name,
    channels: b?.channels ? [...b.channels] : [],
    webhooks,
    // Alertmanager's default for send_resolved of a webhook is true.
    sendResolved: hooks.every((h) => !isObj(h) || h.send_resolved !== false),
    title: b?.template?.title ?? "",
    text: b?.template?.text ?? "",
    ...(Object.keys(extra).length ? { extra } : {}),
  };
}

function inhibitOf(v: unknown): InhibitForm {
  const o = isObj(v) ? v : {};
  const extra: Record<string, unknown> = {};
  const known = new Set(["source_matchers", "source_match", "source_match_re", "target_matchers", "target_match", "target_match_re", "equal"]);
  for (const [k, val] of Object.entries(o)) if (!known.has(k)) extra[k] = val;
  return {
    sourceMatchers: matchersOf(o, "source_matchers", "source_match", "source_match_re"),
    targetMatchers: matchersOf(o, "target_matchers", "target_match", "target_match_re"),
    equal: strs(o.equal),
    ...(Object.keys(extra).length ? { extra } : {}),
  };
}

function timeIntervalOf(v: unknown): TimeIntervalForm {
  const o = isObj(v) ? v : {};
  const entries = Array.isArray(o.time_intervals) ? o.time_intervals : [];
  return {
    name: str(o.name),
    entries: entries.map((e): TimeEntryForm => {
      const eo = isObj(e) ? e : {};
      const times = Array.isArray(eo.times) ? eo.times.map((t) => (isObj(t) ? `${str(t.start_time)}-${str(t.end_time)}` : str(t))) : [];
      return { times: times.join(", "), weekdays: strs(eo.weekdays).join(", "), daysOfMonth: strs(eo.days_of_month).join(", "), months: strs(eo.months).join(", "), years: strs(eo.years).join(", "), location: str(eo.location) };
    }),
  };
}

/** The form of a YAML text (and the receiver bindings); an empty text is an empty configuration. */
export function parseConfig(text: string, bindings: Bindings = {}): ParseResult {
  let doc: unknown;
  try {
    doc = text.trim() === "" ? {} : parse(text);
  } catch (e) {
    const err = e as { message?: string; linePos?: { line: number }[] };
    const line = err.linePos?.[0]?.line;
    const msg = (err.message ?? String(e)).split("\n")[0]!;
    return { ok: false, error: msg, ...(line ? { line } : {}) };
  }
  if (doc === null || doc === undefined) doc = {};
  if (!isObj(doc)) return { ok: false, error: "The configuration must be a YAML mapping (route, receivers, …)." };
  const rest: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(doc)) if (!["route", "receivers", "inhibit_rules", "time_intervals", "mute_time_intervals"].includes(k)) rest[k] = v;
  // Old name of time_intervals: kept in the same list.
  const tis = [...(Array.isArray(doc.time_intervals) ? doc.time_intervals : []), ...(Array.isArray(doc.mute_time_intervals) ? doc.mute_time_intervals : [])];
  return {
    ok: true,
    form: {
      route: routeOf(doc.route),
      receivers: (Array.isArray(doc.receivers) ? doc.receivers : []).map((r) => receiverOf(r, bindings)),
      inhibit: (Array.isArray(doc.inhibit_rules) ? doc.inhibit_rules : []).map(inhibitOf),
      timeIntervals: tis.map(timeIntervalOf),
      rest,
    },
  };
}

// ---- form -> YAML ----

const list = (v: string): string[] => v.split(",").map((s) => s.trim()).filter(Boolean);

/** Matchers as text; one that still has no label name (half typed) is left out. */
const matcherTexts = (l: readonly Matcher[]): string[] => l.filter((m) => m.name.trim() !== "").map(formatMatcher);

function routeDoc(r: RouteForm, root: boolean): Record<string, unknown> {
  const o: Record<string, unknown> = {};
  if (r.receiver) o.receiver = r.receiver;
  if (matcherTexts(r.matchers).length) o.matchers = matcherTexts(r.matchers);
  if (r.groupBy.length) o.group_by = r.groupBy;
  if (r.groupWait) o.group_wait = r.groupWait;
  if (r.groupInterval) o.group_interval = r.groupInterval;
  if (r.repeatInterval) o.repeat_interval = r.repeatInterval;
  if (r.continue && !root) o.continue = true;
  if (r.muteTimeIntervals.length) o.mute_time_intervals = r.muteTimeIntervals;
  if (r.activeTimeIntervals.length) o.active_time_intervals = r.activeTimeIntervals;
  if (r.routes.length) o.routes = r.routes.map((c) => routeDoc(c, false));
  return { ...o, ...(r.extra ?? {}) };
}

function receiverDoc(r: ReceiverForm): Record<string, unknown> {
  const o: Record<string, unknown> = { name: r.name };
  if (r.webhooks.length) {
    o.webhook_configs = r.webhooks.map((w) => ({ url: w.url, ...(r.sendResolved ? {} : { send_resolved: false }), ...(w.extra ?? {}) }));
  }
  return { ...o, ...(r.extra ?? {}) };
}

function inhibitDoc(r: InhibitForm): Record<string, unknown> {
  const o: Record<string, unknown> = {};
  if (matcherTexts(r.sourceMatchers).length) o.source_matchers = matcherTexts(r.sourceMatchers);
  if (matcherTexts(r.targetMatchers).length) o.target_matchers = matcherTexts(r.targetMatchers);
  if (r.equal.length) o.equal = r.equal;
  return { ...o, ...(r.extra ?? {}) };
}

function timeIntervalDoc(t: TimeIntervalForm): Record<string, unknown> {
  return {
    name: t.name,
    time_intervals: t.entries.map((e) => {
      const o: Record<string, unknown> = {};
      const times = list(e.times).map((x) => {
        const [s = "", en = ""] = x.split("-").map((p) => p.trim());
        return { start_time: s, end_time: en };
      });
      if (times.length) o.times = times;
      if (list(e.weekdays).length) o.weekdays = list(e.weekdays);
      if (list(e.daysOfMonth).length) o.days_of_month = list(e.daysOfMonth);
      if (list(e.months).length) o.months = list(e.months);
      if (list(e.years).length) o.years = list(e.years);
      if (e.location.trim()) o.location = e.location.trim();
      return o;
    }),
  };
}

/** The Alertmanager YAML of a form. */
export function formToYaml(f: ConfigForm): string {
  const doc: Record<string, unknown> = { ...f.rest };
  doc.route = routeDoc(f.route, true);
  doc.receivers = f.receivers.map(receiverDoc);
  if (f.inhibit.length) doc.inhibit_rules = f.inhibit.map(inhibitDoc);
  if (f.timeIntervals.length) doc.time_intervals = f.timeIntervals.map(timeIntervalDoc);
  return stringify(doc, { lineWidth: 0 });
}

/** The receiver bindings of a form: only receivers with channels or a custom template have one. */
export function formToBindings(f: ConfigForm): Bindings {
  const out: Bindings = {};
  for (const r of f.receivers) {
    if (!r.name) continue;
    const title = r.title.trim();
    const text = r.text.trim();
    if (!r.channels.length && !title && !text) continue;
    out[r.name] = { channels: [...r.channels], ...(title || text ? { template: { ...(title ? { title: r.title } : {}), ...(text ? { text: r.text } : {}) } } : {}) };
  }
  return out;
}

/** Bindings of the receivers that still exist in a YAML text (a removed receiver drops its binding). */
export function pruneBindings(yamlText: string, bindings: Bindings): Bindings {
  const p = parseConfig(yamlText, bindings);
  if (!p.ok) return bindings;
  const names = new Set(p.form.receivers.map((r) => r.name));
  return Object.fromEntries(Object.entries(bindings).filter(([k]) => names.has(k)));
}

// ---- checks ----

const DURATION_RE = /^(\d+(ms|s|m|h|d|w|y))+$/;
const LABEL_RE = /^[a-zA-Z_][a-zA-Z0-9_]*$/;

export const durationError = (v: string, what: string): string => (v === "" || DURATION_RE.test(v) ? "" : `${what} "${v}" is not a duration like 30s, 5m or 4h.`);

/** Problems that the form can see before the server does (the server stays the judge). */
export function formProblems(f: ConfigForm): string[] {
  const out: string[] = [];
  const names = f.receivers.map((r) => r.name);
  const dup = names.find((n, i) => names.indexOf(n) !== i);
  if (names.some((n) => !n.trim())) out.push("A receiver has no name.");
  if (dup) out.push(`Receiver "${dup}" appears twice.`);
  const tis = new Set(f.timeIntervals.map((t) => t.name));
  const walk = (r: RouteForm, path: string, root: boolean) => {
    if (root && !r.receiver) out.push("The root route needs a receiver.");
    if (r.receiver && !names.includes(r.receiver)) out.push(`${path}: receiver "${r.receiver}" does not exist.`);
    const me = matchersError(r.matchers);
    if (me) out.push(`${path}: ${me}`);
    for (const [v, w] of [[r.groupWait, "group_wait"], [r.groupInterval, "group_interval"], [r.repeatInterval, "repeat_interval"]] as const) {
      const e = durationError(v, w);
      if (e) out.push(`${path}: ${e}`);
    }
    for (const g of r.groupBy) if (g !== "..." && !LABEL_RE.test(g)) out.push(`${path}: group_by "${g}" is not a label name.`);
    for (const t of [...r.muteTimeIntervals, ...r.activeTimeIntervals]) if (!tis.has(t)) out.push(`${path}: time interval "${t}" does not exist.`);
    r.routes.forEach((c, i) => walk(c, `${path}.${i + 1}`, false));
  };
  walk(f.route, "route", true);
  f.inhibit.forEach((r, i) => {
    const e = matchersError([...r.sourceMatchers, ...r.targetMatchers]);
    if (e) out.push(`inhibit rule ${i + 1}: ${e}`);
  });
  for (const t of f.timeIntervals) if (!t.name.trim()) out.push("A time interval has no name.");
  return out;
}

/** Collects the receiver names of a form (for selects). */
export const receiverNames = (f: ConfigForm): string[] => f.receivers.map((r) => r.name).filter(Boolean);
