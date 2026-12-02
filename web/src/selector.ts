// Kubernetes label selector syntax ("app=web,tier!=db,env in (a,b),!legacy"), as the API server
// parses it (apimachinery labels.Parse). Checked in the page so that a typo is an inline message
// and not a watch the server refuses; the API server stays the authority.

/** The server's limit on a selector (internal/ws, maxSelectorLen). */
export const MAX_SELECTOR = 1024;

export type SelectorResult = { ok: string } | { error: string };

const NAME = /^[A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?$/;
const SUBDOMAIN = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$/;

function keyError(key: string): string | null {
  if (key === "") return "a label key is missing";
  const parts = key.split("/");
  const name = parts.pop()!;
  const prefix = parts.length === 1 ? parts[0]! : undefined;
  if (parts.length > 1 || (prefix !== undefined && (prefix.length > 253 || !SUBDOMAIN.test(prefix)))) return `invalid label key "${key}"`;
  if (name.length > 63 || !NAME.test(name)) return `invalid label key "${key}"`;
  return null;
}

function valueError(v: string): string | null {
  return v === "" || (v.length <= 63 && NAME.test(v)) ? null : `invalid label value "${v}"`;
}

/** Splits at the commas that are not inside "( )". null: unbalanced parentheses. */
function requirements(s: string): string[] | null {
  const out: string[] = [];
  let depth = 0;
  let from = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (c === "(") depth++;
    else if (c === ")") depth--;
    else if (c === "," && depth === 0) {
      out.push(s.slice(from, i));
      from = i + 1;
    }
    if (depth < 0 || depth > 1) return null;
  }
  if (depth !== 0) return null;
  out.push(s.slice(from));
  return out.map((r) => r.trim());
}

/** One requirement in its normal form. */
function requirement(r: string): SelectorResult {
  if (r === "") return { error: "empty requirement (a stray comma?)" };
  if (r.startsWith("!")) {
    const key = r.slice(1).trim();
    const e = keyError(key);
    return e ? { error: e } : { ok: `!${key}` };
  }
  const m = /^([^\s=!<>(),]*)\s*(.*)$/s.exec(r)!;
  const key = m[1]!;
  const rest = m[2]!;
  const bad = keyError(key);
  if (bad) return { error: bad };
  if (rest === "") return { ok: key };
  const eq = /^(==|!=|=)\s*(.*)$/s.exec(rest);
  if (eq) {
    const value = eq[2]!;
    const e = valueError(value);
    return e ? { error: e } : { ok: `${key}${eq[1] === "!=" ? "!=" : "="}${value}` };
  }
  const cmp = /^([<>])\s*(.*)$/s.exec(rest);
  if (cmp) {
    return /^-?\d{1,18}$/.test(cmp[2]!) ? { ok: `${key}${cmp[1]}${cmp[2]}` } : { error: `"${cmp[1]}" needs a whole number` };
  }
  const set = /^(in|notin)\s*\((.*)\)$/s.exec(rest);
  if (set) {
    const values = set[2]!.split(",").map((v) => v.trim());
    for (const v of values) {
      const e = valueError(v);
      if (e) return { error: e };
    }
    return { ok: `${key} ${set[1]} (${values.join(",")})` };
  }
  if (/^(in|notin)\b/.test(rest)) return { error: `"${rest.split(/[\s(]/)[0]}" needs a list in parentheses, e.g. ${key} in (a,b)` };
  return { error: `unexpected "${rest}" after "${key}" (use =, !=, in, notin, or !key)` };
}

/** Parses a selector; ok is its normal form. */
export function parseSelector(input: string): SelectorResult {
  const s = input.trim();
  if (s === "") return { error: "the selector is empty" };
  const parts = requirements(s);
  if (!parts) return { error: "unbalanced parentheses" };
  const out: string[] = [];
  for (const p of parts) {
    const r = requirement(p);
    if ("error" in r) return r;
    out.push(r.ok);
  }
  const joined = out.join(",");
  return joined.length > MAX_SELECTOR ? { error: `the selector is longer than ${MAX_SELECTOR} characters` } : { ok: joined };
}

/** Both selectors at once (a comma is "and"): the drill-down's and the filter's. */
export function joinSelectors(...parts: (string | undefined)[]): SelectorResult {
  const s = parts.filter(Boolean).join(",");
  return s.length > MAX_SELECTOR ? { error: `the selector is longer than ${MAX_SELECTOR} characters` } : { ok: s };
}

/**
 * The value of a field selector, escaped as Kubernetes does (apimachinery fields.EscapeValue):
 * a backslash, a comma and an equals sign get a backslash, so a name taken from the route cannot
 * add a term or end its own.
 */
export function escapeFieldValue(v: string): string {
  return v.replace(/[\\,=]/g, (c) => "\\" + c);
}

/** `field=value` with the value escaped. */
export function fieldEquals(field: string, value: string): string {
  return `${field}=${escapeFieldValue(value)}`;
}
