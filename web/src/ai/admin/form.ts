// The AI section of the admin console, as plain data: the wire types of /api/admin/ai, the
// form (the document with numbers as the text typed), its edits, the same checks the server
// makes, the view model of the status and usage, and the words for the server's refusals.
// No DOM and no signals, so every rule is tested without a browser.

import { ApiError } from "../../api";
import { usernameProblem } from "../../components/AccountDialogs";
import { formatYMDHM } from "../../timezone";

// ---- wire (docs: phase 6 contract) ----

export interface AiModelDoc {
  id: string;
  label: string;
  /** "" or low, medium, high, xhigh, max. */
  effort: string;
  /** 0 or 256..128000. */
  maxTokens: number;
  /** 0 (absent) or 8000..2000000: the context window the conversation is kept within. */
  contextTokens?: number;
  /** USD per million input and output tokens, for the cost estimate of Statistics; 0 or absent is unset. */
  priceIn?: number;
  priceOut?: number;
}

export interface AiProviderDoc {
  id: string;
  label: string;
  type: string;
  baseURL: string;
  allowInsecure: boolean;
  redact: boolean;
  allowUserKeys: boolean;
  models: AiModelDoc[];
}

export interface RateLimits {
  requestsPerMinute: number;
  tokensPerDay: number;
}

export interface AIConfigDoc {
  providers: AiProviderDoc[];
  allowedGroups: string[];
  limits: RateLimits & { toolCallsPerTurn: number; compactAt?: number; keepToolResults?: number };
  ownKeyLimits: RateLimits;
  groupLimits: Record<string, RateLimits>;
  userLimits: Record<string, RateLimits>;
  /** The input guard: "standard" (also when missing), "strict" or "off". */
  guard: string;
  /** Which questions admins can read: "refused" (also when missing), "all" or "off". */
  questionLog?: string;
  /** The metrics source; prometheus is null when none is connected. */
  metrics?: { prometheus: PromDoc | null };
}

/** The Prometheus the assistant may query. The bearer token or password is never part of it (see putMetricsSecret). */
export interface PromDoc {
  url: string;
  /** "none", "bearer" or "basic". */
  authType: string;
  username: string;
  /** Extra root certificates (PEM) for an https URL. */
  caPEM: string;
  insecureSkipTLSVerify: boolean;
  /** "10s": 1s to 60s. */
  timeout: string;
  allowRawPromQL: boolean;
}

/** "stale": a key is stored but was entered for another endpoint; it is not used until entered again. */
export type KeySource = "web" | "file" | "none" | "stale";
/** Where the secret of the Prometheus comes from; "" when there is none or it needs none. */
export type MetricsSecretSource = KeySource | "";
export type ConfigSource = "web" | "file" | "none";

export interface UsageRow {
  user: string;
  requestsLastMinute: number;
  tokensToday: number;
  ownKeyTokensToday: number;
}

export interface AdminAIView {
  enabled: boolean;
  source: ConfigSource;
  config: AIConfigDoc;
  keys: Record<string, KeySource>;
  metricsSecret?: MetricsSecretSource;
  userKeys: Record<string, number>;
  groups: string[];
  usage: UsageRow[];
  usageSince: string;
  /** Where the usage is counted: for the whole deployment, in a file or in memory. */
  usageStore?: "secret" | "file" | "memory";
  file: string;
  /** False when changes cannot be stored (see storeProblem): the page is read-only. */
  writable: boolean;
  /** Why nothing can be saved; only present when writable is false. */
  storeProblem: string;
  /** Which fields of ai.config are overridden in k9w-ai. */
  overriddenFields?: string[];
  /**
   * The fields the file configuration (Helm ai.config, --ai-config) sets, named like overriddenFields
   * ("providers", "limits.requestsPerMinute", ...): shown disabled, the server refuses to change them.
   */
  fileFields?: string[];
  /** Groups referenced in stored AI config that are no longer in auth.groups. */
  staleGroups?: string[];
  /** Set when stored web AI config could not be loaded/validated (fail-closed). */
  configWarning?: string;
}

export type CheckResult = { ok: true; ms: number } | { ok: false; error: string };
/** The answer of POST /api/admin/ai/metrics/check. */
export type MetricsCheckResult = { ok: true; ms: number; version?: string } | { ok: false; error: string };
/** The answer of POST /api/admin/ai/check-draft. */
export type DraftCheckResult = { ok: true; latencyMs: number } | { ok: false; error: string };

// ---- limits of the document ----

export const PROVIDER_ID = /^[a-z0-9][a-z0-9-]{0,31}$/;
/** The problem of an empty provider id: shown under the field only once a save was tried. */
export const ID_REQUIRED = "required: a short name such as claude";
export const TYPES = ["anthropic", "openai", "openai-compatible"] as const;
/** How a provider type is named on the page. */
export const TYPE_LABEL: Record<string, string> = { anthropic: "anthropic", openai: "openai", "openai-compatible": "OpenAI compatible" };
export const typeLabel = (t: string): string => TYPE_LABEL[t] ?? t;
export const COMPAT = "openai-compatible";

export const GUARDS = ["standard", "strict", "off"] as const;
export type Guard = (typeof GUARDS)[number];
export const GUARD_TEXT: Record<Guard, { label: string; text: string }> = {
  standard: { label: "standard", text: "Blocks attempts to override the assistant's instructions, to get around k9w's controls, and clearly harmful requests, before they reach the model." },
  strict: { label: "strict", text: "Standard, and also blocks messages that are plainly off topic (poems, jokes, homework) and say nothing about Kubernetes." },
  off: { label: "off", text: "No check of what people type. The instructions to the model and the check of its answers stay." },
};
export const guardOf = (s: string | undefined | null): Guard => (GUARDS.includes(s as Guard) ? (s as Guard) : "standard");

export const QUESTION_LOGS = ["refused", "all", "off"] as const;
export type QuestionLog = (typeof QUESTION_LOGS)[number];
export const QUESTION_LOG_LABEL: Record<QuestionLog, string> = { refused: "Refused only", all: "All questions", off: "Off" };
export const questionLogOf = (s: string | undefined | null): QuestionLog => (QUESTION_LOGS.includes(s as QuestionLog) ? (s as QuestionLog) : "refused");

export const EFFORTS = ["", "low", "medium", "high", "xhigh", "max"] as const;
export const MAX_PROVIDERS = 16;
export const MAX_MODELS = 32;
export const MAX_MODEL_ID = 128;
export const MAX_LABEL = 80;
export const DEFAULT_TOOL_CALLS = 25;
export const DEFAULT_CONTEXT_TOKENS = 128000;
export const MIN_CONTEXT_TOKENS = 8000;
export const MAX_CONTEXT_TOKENS = 2000000;
export const DEFAULT_COMPACT_AT = 75;
export const DEFAULT_KEEP_RESULTS = 6;
export const MIN_MAX_TOKENS = 256;
export const MAX_MAX_TOKENS = 128000;
/** Not more than 1..512 printable ASCII characters, after trimming. */
export const MAX_KEY_LEN = 512;

// ---- the form ----

export interface FModel {
  id: string;
  label: string;
  effort: string;
  /** "" is 0, the adapter default. */
  maxTokens: string;
  /** "" is 0, the default (128000). */
  contextTokens?: string;
  /** USD per million tokens, "" is unset. */
  priceIn?: string;
  priceOut?: string;
}
export interface FProvider {
  id: string;
  label: string;
  type: string;
  baseURL: string;
  allowInsecure: boolean;
  redact: boolean;
  allowUserKeys: boolean;
  models: FModel[];
}
/** "" is 0: unlimited. */
export interface FLimits {
  requestsPerMinute: string;
  tokensPerDay: string;
}
export interface FRow {
  name: string;
  limits: FLimits;
}
export interface FForm {
  providers: FProvider[];
  allowedGroups: string[];
  /** toolCallsPerTurn "" is 0: the default. */
  limits: FLimits & { toolCallsPerTurn: string; compactAt?: string; keepToolResults?: string };
  ownKeyLimits: FLimits;
  groupLimits: FRow[];
  userLimits: FRow[];
  guard: Guard;
  questionLog: QuestionLog;
  /** null: no Prometheus connected. */
  metrics: PromDoc | null;
}

export const PROM_AUTH = ["none", "bearer", "basic"] as const;
export const PROM_AUTH_LABEL: Record<string, string> = { none: "none", bearer: "bearer token", basic: "basic (user and password)" };
export const emptyProm = (): PromDoc => ({ url: "", authType: "none", username: "", caPEM: "", insecureSkipTLSVerify: false, timeout: "", allowRawPromQL: false });

const num = (n: number | undefined | null): string => (n ? String(n) : "");

const fLimits = (l: Partial<RateLimits> | undefined): FLimits => ({ requestsPerMinute: num(l?.requestsPerMinute), tokensPerDay: num(l?.tokensPerDay) });

const fRows = (m: Record<string, RateLimits> | null | undefined): FRow[] =>
  Object.entries(m ?? {})
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([name, l]) => ({ name, limits: fLimits(l) }));

/** The form of a document from the server; missing parts (an empty configuration) become empty. */
export function fromDoc(doc: Partial<AIConfigDoc> | null | undefined): FForm {
  const d = doc ?? {};
  return {
    providers: (d.providers ?? []).map((p) => ({
      id: p.id ?? "",
      label: p.label ?? "",
      type: p.type ?? "anthropic",
      baseURL: p.baseURL ?? "",
      allowInsecure: !!p.allowInsecure,
      redact: p.redact !== false,
      allowUserKeys: !!p.allowUserKeys,
      models: (p.models ?? []).map((m) => ({ id: m.id ?? "", label: m.label ?? "", effort: m.effort ?? "", maxTokens: num(m.maxTokens), ...(m.contextTokens ? { contextTokens: num(m.contextTokens) } : {}), ...(m.priceIn ? { priceIn: num(m.priceIn) } : {}), ...(m.priceOut ? { priceOut: num(m.priceOut) } : {}) })),
    })),
    allowedGroups: [...(d.allowedGroups ?? [])],
    limits: { ...fLimits(d.limits), toolCallsPerTurn: num(d.limits?.toolCallsPerTurn), ...(d.limits?.compactAt ? { compactAt: num(d.limits.compactAt) } : {}), ...(d.limits?.keepToolResults ? { keepToolResults: num(d.limits.keepToolResults) } : {}) },
    ownKeyLimits: fLimits(d.ownKeyLimits),
    groupLimits: fRows(d.groupLimits),
    userLimits: fRows(d.userLimits),
    guard: guardOf(d.guard),
    questionLog: questionLogOf(d.questionLog),
    metrics: d.metrics?.prometheus ? { ...emptyProm(), ...d.metrics.prometheus, timeout: d.metrics.prometheus.timeout === "10s" ? "" : (d.metrics.prometheus.timeout ?? "") } : null,
  };
}

const COUNT = /^\d{1,15}$/;

/** A non-negative integer from typed text; "" is 0; null when it is not one. */
export function parseCount(s: string): number | null {
  const t = s.trim();
  if (t === "") return 0;
  return COUNT.test(t) ? Number(t) : null;
}

const count = (s: string): number => parseCount(s) ?? -1;

export const MAX_PRICE = 100000;
/** A price in USD per million tokens: "" is 0 (unset), else a plain decimal up to MAX_PRICE; null when it is not. */
export function parsePrice(s: string | undefined): number | null {
  const t = (s ?? "").trim();
  if (t === "") return 0;
  if (!/^\d{1,6}(\.\d{1,6})?$/.test(t)) return null;
  const n = Number(t);
  return n <= MAX_PRICE ? n : null;
}
const price = (s: string | undefined): number => parsePrice(s) ?? -1;
/** The price fields of a model for the document: left out when unset. */
const priced = (m: FModel) => {
  const pi = price(m.priceIn);
  const po = price(m.priceOut);
  return { ...(pi !== 0 ? { priceIn: pi } : {}), ...(po !== 0 ? { priceOut: po } : {}) };
};
const rate = (l: FLimits): RateLimits => ({ requestsPerMinute: count(l.requestsPerMinute), tokensPerDay: count(l.tokensPerDay) });
const rowsToMap = (rows: FRow[]): Record<string, RateLimits> => Object.fromEntries(rows.map((r) => [r.name.trim(), rate(r.limits)]));

/**
 * The document to send. Text that is not a number becomes -1, which validate() refuses first:
 * call this on a form without problems. Ids and labels are trimmed; a blank label stays blank
 * (the server uses the id).
 */
export function toDoc(f: FForm): AIConfigDoc {
  return {
    providers: f.providers.map((p) => ({
      id: p.id.trim(),
      label: p.label.trim(),
      type: p.type,
      baseURL: p.baseURL.trim(),
      allowInsecure: p.allowInsecure,
      redact: p.redact,
      allowUserKeys: p.allowUserKeys,
      models: p.models.map((m) => ({ id: m.id.trim(), label: m.label.trim(), effort: m.effort, maxTokens: count(m.maxTokens), ...(count(m.contextTokens ?? "") ? { contextTokens: count(m.contextTokens ?? "") } : {}), ...priced(m) })),
    })),
    allowedGroups: [...f.allowedGroups],
    limits: { ...rate(f.limits), toolCallsPerTurn: count(f.limits.toolCallsPerTurn), ...(count(f.limits.compactAt ?? "") ? { compactAt: count(f.limits.compactAt ?? "") } : {}), ...(count(f.limits.keepToolResults ?? "") ? { keepToolResults: count(f.limits.keepToolResults ?? "") } : {}) },
    ownKeyLimits: rate(f.ownKeyLimits),
    groupLimits: rowsToMap(f.groupLimits),
    userLimits: rowsToMap(f.userLimits),
    guard: f.guard,
    questionLog: f.questionLog,
    metrics: {
      prometheus: f.metrics
        ? {
            ...f.metrics,
            url: f.metrics.url.trim(),
            username: f.metrics.authType === "basic" ? f.metrics.username.trim() : "",
            timeout: f.metrics.timeout.trim() === "" ? "10s" : f.metrics.timeout.trim(),
            caPEM: f.metrics.caPEM.trim(),
          }
        : null,
    },
  };
}

/** A string that is equal for equal documents whatever the order of the maps. */
function canon(v: unknown): string {
  if (Array.isArray(v)) return `[${v.map(canon).join(",")}]`;
  if (v && typeof v === "object") {
    return `{${Object.keys(v)
      .sort()
      .map((k) => `${JSON.stringify(k)}:${canon((v as Record<string, unknown>)[k])}`)
      .join(",")}}`;
  }
  return JSON.stringify(v);
}

/** Whether two forms mean the same document. */
export const sameForm = (a: FForm, b: FForm): boolean => canon(toDoc(a)) === canon(toDoc(b));

// ---- edits (immutable: the screen keeps its rows by position) ----

export const emptyModel = (): FModel => ({ id: "", label: "", effort: "", maxTokens: "" });
/** A new provider has no model: the add row under it checks a model and adds it. */
export const emptyProvider = (): FProvider => ({ id: "", label: "", type: "anthropic", baseURL: "", allowInsecure: false, redact: true, allowUserKeys: false, models: [] });

const at = <T>(a: readonly T[], i: number, f: (x: T) => T): T[] => a.map((x, j) => (j === i ? f(x) : x));
const without = <T>(a: readonly T[], i: number): T[] => a.filter((_, j) => j !== i);

export const addProvider = (f: FForm): FForm => (f.providers.length >= MAX_PROVIDERS ? f : { ...f, providers: [...f.providers, emptyProvider()] });
export const removeProvider = (f: FForm, i: number): FForm => ({ ...f, providers: without(f.providers, i) });
export const editProvider = (f: FForm, i: number, patch: Partial<Omit<FProvider, "models">>): FForm => ({ ...f, providers: at(f.providers, i, (p) => ({ ...p, ...patch })) });
/** Why the add row of provider i cannot take `d` as a new model, or "" (the live check comes after this). */
export function addModelProblem(f: FForm, i: number, d: FModel): string {
  const p = f.providers[i];
  if (!p) return "this provider is gone";
  const id = d.id.trim();
  if (id === "") return "enter the model id";
  if (id.length > MAX_MODEL_ID) return `the model id has at most ${MAX_MODEL_ID} characters`;
  if (/[ -]/.test(id)) return "the model id must not contain control characters";
  if (p.models.some((m) => m.id.trim() === id)) return `${id} is in the list already`;
  if (p.models.length >= MAX_MODELS) return `at most ${MAX_MODELS} models per provider`;
  if (d.label.trim().length > MAX_LABEL) return `the label has at most ${MAX_LABEL} characters`;
  if (!EFFORTS.includes(d.effort as (typeof EFFORTS)[number])) return "effort: low, medium, high, xhigh, max or none";
  const t = parseCount(d.maxTokens);
  if (t === null) return "max tokens: a whole number, or empty for the default";
  if (t !== 0 && (t < MIN_MAX_TOKENS || t > MAX_MAX_TOKENS)) return `max tokens: empty, or between ${MIN_MAX_TOKENS} and ${MAX_MAX_TOKENS}`;
  const c = parseCount(d.contextTokens ?? "");
  if (c === null) return "context tokens: a whole number, or empty for the default";
  if (c !== 0 && (c < MIN_CONTEXT_TOKENS || c > MAX_CONTEXT_TOKENS)) return `context tokens: empty, or between ${MIN_CONTEXT_TOKENS} and ${MAX_CONTEXT_TOKENS}`;
  return "";
}

/** Provider i with the model of the add row appended (trimmed); unchanged when the row is not valid. */
export function appendModel(f: FForm, i: number, d: FModel): FForm {
  if (addModelProblem(f, i, d) !== "") return f;
  const m: FModel = { id: d.id.trim(), label: d.label.trim(), effort: d.effort, maxTokens: d.maxTokens.trim(), ...(d.contextTokens?.trim() ? { contextTokens: d.contextTokens.trim() } : {}), ...(d.priceIn?.trim() ? { priceIn: d.priceIn.trim() } : {}), ...(d.priceOut?.trim() ? { priceOut: d.priceOut.trim() } : {}) };
  return { ...f, providers: at(f.providers, i, (p) => ({ ...p, models: [...p.models, m] })) };
}
export const removeModel = (f: FForm, i: number, j: number): FForm => ({ ...f, providers: at(f.providers, i, (p) => ({ ...p, models: without(p.models, j) })) });
export const editModel = (f: FForm, i: number, j: number, patch: Partial<FModel>): FForm =>
  ({ ...f, providers: at(f.providers, i, (p) => ({ ...p, models: at(p.models, j, (m) => ({ ...m, ...patch })) })) });

export const editGuard = (f: FForm, guard: Guard): FForm => ({ ...f, guard });
export const editQuestionLog = (f: FForm, questionLog: QuestionLog): FForm => ({ ...f, questionLog });

/** Connects (a blank) or disconnects the Prometheus. */
export const setMetricsOn = (f: FForm, on: boolean): FForm => ({ ...f, metrics: on ? (f.metrics ?? emptyProm()) : null });
export const editMetrics = (f: FForm, patch: Partial<PromDoc>): FForm => (f.metrics ? { ...f, metrics: { ...f.metrics, ...patch } } : f);

/** The URL rule of the server for the Prometheus: http or https, a host, no credentials, query or fragment. */
export function promURLProblem(s: string): string {
  const t = s.trim();
  if (t === "") return "required: the address of the Prometheus, such as http://prometheus.monitoring:9090";
  if (t.length > 512) return "at most 512 characters";
  if (/[?#]/.test(t)) return "must not have a query or fragment";
  let u: URL;
  try {
    u = new URL(t);
  } catch {
    return "not a valid URL";
  }
  if (u.hostname === "") return "missing host";
  if (u.username || u.password) return "must not contain credentials: use the authentication below";
  if (u.protocol !== "http:" && u.protocol !== "https:") return "scheme must be http or https";
  return "";
}

/** The timeout of the server: a duration from 1s to 60s ("" is the default, 10s). */
export function promTimeoutProblem(s: string): string {
  const t = s.trim();
  if (t === "") return "";
  const parts = [...t.matchAll(/(\d+(?:\.\d+)?)(ms|s|m)/g)];
  if (parts.length === 0 || parts.map((m) => m[0]).join("") !== t) return "a duration such as 10s, from 1s to 60s";
  const secs = parts.reduce((n, m) => n + Number(m[1]) * (m[2] === "ms" ? 0.001 : m[2] === "s" ? 1 : 60), 0);
  return secs < 1 || secs > 60 ? "from 1s to 60s" : "";
}

/** The saved Prometheus moves to another server (URL or authentication type): its stored secret is deleted on save. */
export function promMoved(form: PromDoc | null, saved: PromDoc | null | undefined): boolean {
  if (!form || !saved) return false;
  const norm = (u: string) => u.trim().replace(/\/+$/, "").toLowerCase();
  return norm(form.url) !== norm(saved.url) || form.authType !== saved.authType;
}

/**
 * Adds listed models to provider i: the ones it has already are skipped, a blank row is
 * replaced, and the 32-model limit is kept. `added` is how many came in.
 */
export function addListedModels(f: FForm, i: number, list: readonly { id: string; label?: string }[]): { form: FForm; added: number } {
  const p = f.providers[i];
  if (!p) return { form: f, added: 0 };
  const kept = p.models.filter((m) => m.id.trim() !== "" || m.label.trim() !== "" || m.effort !== "" || m.maxTokens.trim() !== "" || (m.contextTokens ?? "").trim() !== "" || (m.priceIn ?? "").trim() !== "" || (m.priceOut ?? "").trim() !== "");
  const have = new Set(kept.map((m) => m.id.trim()));
  const fresh: FModel[] = [];
  for (const m of list) {
    if (have.has(m.id) || kept.length + fresh.length >= MAX_MODELS) continue;
    have.add(m.id);
    fresh.push({ ...emptyModel(), id: m.id, label: m.label ?? "" });
  }
  if (fresh.length === 0) return { form: f, added: 0 };
  return { form: { ...f, providers: at(f.providers, i, (q) => ({ ...q, models: [...kept, ...fresh] })) }, added: fresh.length };
}

export const toggleGroup = (f: FForm, g: string, on: boolean): FForm => ({
  ...f,
  allowedGroups: on ? (f.allowedGroups.includes(g) ? f.allowedGroups : [...f.allowedGroups, g]) : f.allowedGroups.filter((x) => x !== g),
});

export const editLimits = (f: FForm, patch: Partial<FForm["limits"]>): FForm => ({ ...f, limits: { ...f.limits, ...patch } });
export const editOwnKeyLimits = (f: FForm, patch: Partial<FLimits>): FForm => ({ ...f, ownKeyLimits: { ...f.ownKeyLimits, ...patch } });

export type RowsKind = "groupLimits" | "userLimits";
export const addRow = (f: FForm, kind: RowsKind, name: string): FForm => ({ ...f, [kind]: [...f[kind], { name, limits: fLimits(undefined) }] });
export const removeRow = (f: FForm, kind: RowsKind, i: number): FForm => ({ ...f, [kind]: without(f[kind], i) });
export const editRow = (f: FForm, kind: RowsKind, i: number, patch: Partial<FLimits>): FForm =>
  ({ ...f, [kind]: at(f[kind], i, (r) => ({ ...r, limits: { ...r.limits, ...patch } })) });

/** Why a name cannot become a new limit row, or "". */
export function rowNameProblem(f: FForm, kind: RowsKind, name: string, groups: readonly string[]): string {
  const n = name.trim();
  if (n === "") return "enter a name";
  if (f[kind].some((r) => r.name === n)) return `${n} has a row already`;
  if (kind === "groupLimits") return groups.includes(n) ? "" : `${n} is not in the group allowlist of this server`;
  return usernameProblem(n);
}

/** Groups that can still get a row. */
export const freeGroups = (f: FForm, groups: readonly string[]): string[] => groups.filter((g) => !f.groupLimits.some((r) => r.name === g));

// ---- cursor rows (j/k) ----

export type Cursor =
  | { kind: "enabled"; id: string }
  | { kind: "provider"; p: number; id: string }
  | { kind: "model"; p: number; m: number; id: string }
  | { kind: "groups"; id: string }
  | { kind: "guard"; id: string }
  | { kind: "questionLog"; id: string }
  | { kind: "metrics"; id: string }
  | { kind: "limit"; which: "global" | "own"; id: string }
  | { kind: "row"; rows: RowsKind; i: number; id: string };

/** The rows j/k move over, top to bottom, with the DOM id of each. */
export function cursorRows(f: FForm, enabled = true): Cursor[] {
  const out: Cursor[] = [{ kind: "enabled", id: "aia-row-enabled" }];
  if (!enabled) return out;
  f.providers.forEach((p, i) => {
    out.push({ kind: "provider", p: i, id: `aia-row-p${i}` });
    p.models.forEach((_, j) => out.push({ kind: "model", p: i, m: j, id: `aia-row-p${i}m${j}` }));
  });
  out.push({ kind: "groups", id: "aia-row-groups" });
  out.push({ kind: "guard", id: "aia-row-guard" });
  out.push({ kind: "questionLog", id: "aia-row-qlog" });
  out.push({ kind: "metrics", id: "aia-row-metrics" });
  out.push({ kind: "limit", which: "global", id: "aia-row-lim-global" });
  out.push({ kind: "limit", which: "own", id: "aia-row-lim-own" });
  f.groupLimits.forEach((_, i) => out.push({ kind: "row", rows: "groupLimits", i, id: `aia-row-lg${i}` }));
  f.userLimits.forEach((_, i) => out.push({ kind: "row", rows: "userLimits", i, id: `aia-row-lu${i}` }));
  return out;
}

// ---- validation: what the server checks (internal/ai/config.go), so a mistake shows at once ----

export interface Problem {
  /** providers.0.id, providers.1.models.0.maxTokens, limits.tokensPerDay, groupLimits.2... */
  path: string;
  message: string;
}

/** The base URL rule of the server: https (http only with allowInsecure), a host, no credentials, query or fragment. */
export function baseURLProblem(s: string, insecure: boolean): string {
  if (s === "") return "";
  if (/[?#]/.test(s)) return "must not have a query or fragment";
  let u: URL;
  try {
    u = new URL(s);
  } catch {
    return "not a valid URL";
  }
  if (u.hostname === "") return "missing host";
  if (u.username || u.password) return "must not contain credentials";
  if (u.protocol === "https:") return "";
  if (u.protocol === "http:") return insecure ? "" : "http needs the insecure switch: use https";
  return "scheme must be https (or http with the insecure switch)";
}

/** Checks the form; `groups` is the server's group allowlist (empty: not checked). */
export function validate(f: FForm, groups: readonly string[] = []): Problem[] {
  const out: Problem[] = [];
  const bad = (path: string, message: string) => out.push({ path, message });
  if (f.providers.length > MAX_PROVIDERS) bad("providers", `at most ${MAX_PROVIDERS} providers`);
  const ids = new Set<string>();
  f.providers.forEach((p, i) => {
    const at = `providers.${i}`;
    const id = p.id.trim();
    if (id === "") bad(`${at}.id`, ID_REQUIRED);
    else if (!PROVIDER_ID.test(id)) bad(`${at}.id`, "use lowercase letters, digits and '-' (starting with a letter or digit, at most 32)");
    else if (ids.has(id)) bad(`${at}.id`, "this id is used twice");
    ids.add(id);
    if (!TYPES.includes(p.type as (typeof TYPES)[number])) bad(`${at}.type`, "anthropic, openai or OpenAI compatible");
    const url = baseURLProblem(p.baseURL.trim(), p.allowInsecure);
    if (url) bad(`${at}.baseURL`, url);
    else if (p.type === COMPAT && p.baseURL.trim() === "") bad(`${at}.baseURL`, "required: the address of the server, usually ending in /v1");
    if (p.models.length === 0) bad(`${at}.models`, "at least one model is required: add one below, it is checked first");
    if (p.models.length > MAX_MODELS) bad(`${at}.models`, `at most ${MAX_MODELS} models`);
    const mids = new Set<string>();
    p.models.forEach((m, j) => {
      const mat = `${at}.models.${j}`;
      const mid = m.id.trim();
      if (mid === "") bad(`${mat}.id`, "the model id must not be empty");
      else if (mids.has(mid)) bad(`${mat}.id`, "this model id is used twice");
      mids.add(mid);
      if (!EFFORTS.includes(m.effort as (typeof EFFORTS)[number])) bad(`${mat}.effort`, "low, medium, high, xhigh, max or none");
      const t = parseCount(m.maxTokens);
      if (t === null) bad(`${mat}.maxTokens`, "a whole number, or empty for the default");
      else if (t !== 0 && (t < MIN_MAX_TOKENS || t > MAX_MAX_TOKENS)) bad(`${mat}.maxTokens`, `empty, or between ${MIN_MAX_TOKENS} and ${MAX_MAX_TOKENS}`);
      const ct = parseCount(m.contextTokens ?? "");
      if (ct === null) bad(`${mat}.contextTokens`, `a whole number, or empty for the default (${DEFAULT_CONTEXT_TOKENS})`);
      else if (ct !== 0 && (ct < MIN_CONTEXT_TOKENS || ct > MAX_CONTEXT_TOKENS)) bad(`${mat}.contextTokens`, `empty (default ${DEFAULT_CONTEXT_TOKENS}), or between ${MIN_CONTEXT_TOKENS} and ${MAX_CONTEXT_TOKENS}`);
      for (const k of ["priceIn", "priceOut"] as const) if (parsePrice(m[k]) === null) bad(`${mat}.${k}`, `USD per 1M tokens: a number from 0 to ${MAX_PRICE}, or empty`);
    });
  });
  if (f.metrics) {
    const m = f.metrics;
    const url = promURLProblem(m.url);
    if (url) bad("metrics.url", url);
    if (!PROM_AUTH.includes(m.authType as (typeof PROM_AUTH)[number])) bad("metrics.authType", "none, bearer or basic");
    if (m.authType === "basic" && (m.username.trim() === "" || m.username.includes(":") || m.username.length > 128)) bad("metrics.username", "required for basic authentication: at most 128 characters, no ':'");
    const to = promTimeoutProblem(m.timeout);
    if (to) bad("metrics.timeout", to);
    if (m.caPEM.trim() !== "" && !/-----BEGIN CERTIFICATE-----[\s\S]*-----END CERTIFICATE-----/.test(m.caPEM)) bad("metrics.caPEM", "paste one or more PEM certificates (-----BEGIN CERTIFICATE-----)");
    if (m.caPEM.length > 65536) bad("metrics.caPEM", "at most 64 KiB");
  }
  if (groups.length > 0) for (const g of f.allowedGroups) if (!groups.includes(g)) bad("allowedGroups", `${g} is not in the group allowlist of this server`);
  const lim = (path: string, l: FLimits) => {
    if (parseCount(l.requestsPerMinute) === null) bad(`${path}.requestsPerMinute`, "a whole number, 0 or empty is unlimited");
    if (parseCount(l.tokensPerDay) === null) bad(`${path}.tokensPerDay`, "a whole number, 0 or empty is unlimited");
  };
  lim("limits", f.limits);
  const tc = parseCount(f.limits.toolCallsPerTurn);
  if (tc === null || tc > 100) bad("limits.toolCallsPerTurn", `empty (default ${DEFAULT_TOOL_CALLS}) or 1 to 100`);
  const ca = parseCount(f.limits.compactAt ?? "");
  if (ca === null || (ca !== 0 && (ca < 50 || ca > 95))) bad("limits.compactAt", `empty (default ${DEFAULT_COMPACT_AT}) or 50 to 95`);
  const kr = parseCount(f.limits.keepToolResults ?? "");
  if (kr === null || kr > 50) bad("limits.keepToolResults", `empty (default ${DEFAULT_KEEP_RESULTS}) or 1 to 50`);
  lim("ownKeyLimits", f.ownKeyLimits);
  for (const kind of ["groupLimits", "userLimits"] as const) {
    const seen = new Set<string>();
    f[kind].forEach((r, i) => {
      const at = `${kind}.${i}`;
      const n = r.name.trim();
      if (n === "") bad(`${at}.name`, "enter a name");
      else if (seen.has(n)) bad(`${at}.name`, "this name has two rows");
      else if (kind === "groupLimits" && groups.length > 0 && !groups.includes(n)) bad(`${at}.name`, `${n} is not in the group allowlist of this server`);
      else if (kind === "userLimits" && usernameProblem(n)) bad(`${at}.name`, usernameProblem(n));
      seen.add(n);
      lim(at, r.limits);
    });
  }
  return out;
}

/** The first message at a path (or under it). */
export const problemAt = (ps: readonly Problem[], path: string): string => ps.find((p) => p.path === path)?.message ?? "";
export const hasProblemUnder = (ps: readonly Problem[], prefix: string): boolean => ps.some((p) => p.path === prefix || p.path.startsWith(`${prefix}.`));

// ---- what changed, in words (for the count and the tooltip of the save bar) ----

/** One line per part of the document that differs; empty when nothing does. */
export function changeSummary(before: FForm, after: FForm): string[] {
  const out: string[] = [];
  const b = toDoc(before);
  const a = toDoc(after);
  const bp = new Map(b.providers.map((p) => [p.id, p]));
  const ap = new Map(a.providers.map((p) => [p.id, p]));
  for (const id of ap.keys()) if (!bp.has(id)) out.push(`add provider ${id || "(new)"}`);
  for (const id of bp.keys()) if (!ap.has(id)) out.push(`delete provider ${id}`);
  for (const [id, p] of ap) if (bp.has(id) && canon(p) !== canon(bp.get(id))) out.push(`change provider ${id}`);
  if (canon(b.allowedGroups) !== canon(a.allowedGroups)) out.push("change the allowed groups");
  if (canon(b.limits) !== canon(a.limits)) out.push("change the global limits");
  if (canon(b.ownKeyLimits) !== canon(a.ownKeyLimits)) out.push("change the own-key limits");
  if (canon(b.groupLimits) !== canon(a.groupLimits)) out.push("change the group limits");
  if (canon(b.userLimits) !== canon(a.userLimits)) out.push("change the user limits");
  if (b.guard !== a.guard) out.push(`set the guardrails to ${a.guard}`);
  if (questionLogOf(b.questionLog) !== questionLogOf(a.questionLog)) out.push(`set the question log to ${questionLogOf(a.questionLog)}`);
  if (canon(b.metrics) !== canon(a.metrics)) out.push(a.metrics?.prometheus ? (b.metrics?.prometheus ? "change the metrics source" : "connect a Prometheus") : "disconnect the Prometheus");
  return out;
}

// ---- view model ----

/** 0 (or empty) is "unlimited"; the default is named for fields where 0 means that. */
export function limitText(v: string | number | undefined, zero = "unlimited"): string {
  const n = typeof v === "number" ? v : parseCount(v ?? "");
  if (n === null) return "";
  return n === 0 ? zero : n.toLocaleString("en-US");
}

export interface StatusLine {
  enabled: boolean;
  /** One sentence for the top of the section. */
  text: string;
  /** What the source means, in words. */
  sourceText: string;
  source: ConfigSource;
  file: string;
  /** Resetting to the file or to nothing is possible: the configuration came from the web. */
  canReset: boolean;
}

export function statusLine(v: AdminAIView): StatusLine {
  const sourceText =
    v.source === "web"
      ? v.file ? "the configuration saved on this page (changed fields override the file; the rest follows it)" : "the configuration saved on this page"
      : v.source === "file"
        ? `the configuration file${v.file ? ` ${v.file}` : ""}`
        : "none yet: add a provider below";
  return {
    enabled: v.enabled,
    text: v.enabled
      ? "The assistant is on."
      : 'The assistant is off. Turn on the switch above and save (or start k9w with --feature-ai); providers can be added after that.',
    sourceText,
    source: v.source,
    file: v.file,
    canReset: v.enabled && v.source === "web",
  };
}

/** What a reset goes back to, for its confirmation. */
export const resetTarget = (v: AdminAIView): string => (v.file ? `the file ${v.file}` : "an empty configuration (no provider)");

export interface UsageLine {
  user: string;
  requests: string;
  tokens: string;
  ownTokens: string;
}

export const usageLines = (v: AdminAIView): UsageLine[] =>
  (v.usage ?? []).map((u) => ({ user: u.user, requests: String(u.requestsLastMinute), tokens: limitText(u.tokensToday, "0"), ownTokens: limitText(u.ownKeyTokensToday, "0") }));

/** "since 2026-11-29 05:00, kept in memory, reset at restart" (local time of the browser). */
export function usageNote(since: string, store?: AdminAIView["usageStore"]): string {
  const t = Date.parse(since);
  const when = Number.isNaN(t) ? since : formatYMDHM(t);
  const kept =
    store === "secret"
      ? "one count for all of k9w (Secret k9w-ai-usage), tokens kept for two days"
      : store === "file"
        ? "kept in ai-usage.json, tokens for two days"
        : "kept in memory, reset at restart";
  return `since ${when || "the start"}, ${kept}`;
}

/**
 * The fields of the configuration the console edits one by one, named as the server names them
 * (fileFields, overriddenFields): what a field set by the file disables.
 */
export type ConfigField =
  | "providers"
  | "allowedGroups"
  | "limits.requestsPerMinute"
  | "limits.tokensPerDay"
  | "limits.toolCallsPerTurn"
  | "limits.compactAt"
  | "limits.keepToolResults"
  | "ownKeyLimits.requestsPerMinute"
  | "ownKeyLimits.tokensPerDay"
  | "groupLimits"
  | "userLimits"
  | "guard"
  | "questionLog"
  | "metrics";

/** The file configuration (Helm ai.config, --ai-config) sets field: the console cannot change it. */
export function fileSets(v: Pick<AdminAIView, "fileFields"> | null | undefined, field: ConfigField): boolean {
  return !!v?.fileFields?.includes(field);
}

/** The configuration field a cursor row edits; undefined for the switch, the limit rows (several fields) and metrics. */
export function cursorField(c: Cursor | undefined): ConfigField | undefined {
  switch (c?.kind) {
    case "provider":
    case "model":
      return "providers";
    case "groups":
      return "allowedGroups";
    case "guard":
      return "guard";
    case "questionLog":
      return "questionLog";
    case "row":
      return c.rows;
  }
  return undefined;
}

/** The shared key of a provider as the row says it. */
export function keyStateText(s: KeySource | undefined): string {
  return s === "web" ? "web" : s === "file" ? "file" : s === "stale" ? "needs re-entry (the endpoint changed)" : "none";
}

/** The view as the server may send it, with missing parts filled in (an empty configuration has no maps). */
export function normalizeView(v: Partial<AdminAIView>): AdminAIView {
  return {
    enabled: !!v.enabled,
    source: v.source ?? "none",
    config: v.config ?? ({} as AIConfigDoc),
    keys: v.keys ?? {},
    metricsSecret: v.metricsSecret ?? "",
    userKeys: v.userKeys ?? {},
    groups: v.groups ?? [],
    usage: v.usage ?? [],
    usageSince: v.usageSince ?? "",
    usageStore: v.usageStore ?? "memory",
    file: v.file ?? "",
    writable: v.writable !== false,
    storeProblem: v.storeProblem ?? "",
    ...(v.overriddenFields ? { overriddenFields: v.overriddenFields } : {}),
    ...(v.fileFields ? { fileFields: v.fileFields } : {}),
    ...(v.staleGroups ? { staleGroups: v.staleGroups } : {}),
    ...(v.configWarning ? { configWarning: v.configWarning } : {}),
  };
}

// ---- keys ----

/** Why a typed key would be refused (1..512 printable ASCII after trimming), or "". The server decides too. */
export function keyProblem(raw: string): string {
  const k = raw.trim();
  if (k === "") return "enter the key";
  if (k.length > MAX_KEY_LEN) return `at most ${MAX_KEY_LEN} characters`;
  if (!/^[\x20-\x7e]+$/.test(k)) return "only printable ASCII characters";
  return "";
}

// ---- the server's refusals, in words ----

export function aiErrorText(e: unknown): string {
  if (!(e instanceof ApiError)) return e instanceof Error ? e.message : String(e);
  switch (e.code) {
    case "stepup_required":
      return "cancelled: a change needs a two-factor verification";
    case "admin_required":
      return "only members of k9w:super-admin can change the AI settings";
    case "ai_disabled":
      return 'the assistant is off: turn on the switch above and save (or start k9w with --feature-ai)';
    case "ai_unavailable":
      return e.message || "the assistant is not available on this server (dev mode, or no place to store its settings)";
    case "invalid_config":
      return `invalid configuration: ${e.message}`;
    case "unknown_provider":
      return "this provider is not in the saved configuration: save the configuration first";
    case "models_failed":
    case "bad_request":
      return e.message;
    case "invalid_key":
      return `the key was refused: ${e.message}`;
    case "user_keys_disabled":
      return "this provider does not let people use their own key";
    case "store_conflict":
      return "the configuration was changed meanwhile (another admin, or another tab): reload to see it";
    case "rate_limited":
      return `too many attempts, try again in ${e.retryAfter ?? "a few"} s`;
    default:
      return e.status ? `${e.status} ${e.message}` : e.message;
  }
}
