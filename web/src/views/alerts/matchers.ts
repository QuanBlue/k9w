// Alertmanager matchers: name, operator (=, !=, =~, !~) and a value. Text form as in
// Alertmanager's configuration (`severity="critical"`, `alertname=~"Kube.*"`), and the
// isRegex / isEqual form of its API v2.

import type { V2Matcher } from "./amApi";

export type MatchOp = "=" | "!=" | "=~" | "!~";
export const MATCH_OPS: readonly MatchOp[] = ["=", "!=", "=~", "!~"];

export interface Matcher {
  name: string;
  op: MatchOp;
  value: string;
}

const NAME_RE = /^[a-zA-Z_][a-zA-Z0-9_]*$/;

/** Why a matcher cannot be used, or "" when it is fine. */
export function matcherError(m: Matcher): string {
  const name = m.name.trim();
  if (!name) return "A matcher needs a label name.";
  if (!NAME_RE.test(name)) return `"${name}" is not a label name (letters, digits and _, not starting with a digit).`;
  if (m.op === "=~" || m.op === "!~") {
    try {
      new RegExp(`^(?:${m.value})$`);
    } catch {
      return `"${m.value}" is not a valid regular expression.`;
    }
  }
  return "";
}

/** The first problem of a list of matchers, or "". */
export const matchersError = (list: readonly Matcher[]): string => {
  for (const m of list) {
    const e = matcherError(m);
    if (e) return e;
  }
  return "";
};

function quote(v: string): string {
  return `"${v.replace(/\\/g, "\\\\").replace(/"/g, '\\"').replace(/\n/g, "\\n")}"`;
}

/** `name="value"` as Alertmanager writes a matcher. */
export const formatMatcher = (m: Matcher): string => `${m.name}${m.op}${quote(m.value)}`;

/** One matcher from its text; null when it is not `name op value`. A value may be quoted. */
export function parseMatcher(text: string): Matcher | null {
  const s = text.trim();
  const mt = /^([^\s=!~"]+)\s*(=~|!~|!=|=)\s*([\s\S]*)$/.exec(s);
  if (!mt) return null;
  let value = mt[3]!.trim();
  if (value.length >= 2 && value.startsWith('"') && value.endsWith('"')) {
    value = value
      .slice(1, -1)
      .replace(/\\(["\\n])/g, (_, c: string) => (c === "n" ? "\n" : c));
  }
  return { name: mt[1]!, op: mt[2] as MatchOp, value };
}

/** Matchers from a line like `{a="b", c=~"d.*"}` or several lines; null when one part is not a matcher. */
export function parseMatchers(text: string): Matcher[] | null {
  let s = text.trim();
  if (s.startsWith("{") && s.endsWith("}")) s = s.slice(1, -1);
  const parts: string[] = [];
  let cur = "";
  let inQ = false;
  for (let i = 0; i < s.length; i++) {
    const c = s[i]!;
    if (c === "\\" && inQ) {
      cur += c + (s[++i] ?? "");
      continue;
    }
    if (c === '"') inQ = !inQ;
    if ((c === "," || c === "\n") && !inQ) {
      parts.push(cur);
      cur = "";
      continue;
    }
    cur += c;
  }
  parts.push(cur);
  const out: Matcher[] = [];
  for (const p of parts) {
    if (!p.trim()) continue;
    const m = parseMatcher(p);
    if (!m) return null;
    out.push(m);
  }
  return out;
}

/** The API v2 form of a matcher. */
export const toV2Matcher = (m: Matcher): V2Matcher => ({ name: m.name.trim(), value: m.value, isRegex: m.op === "=~" || m.op === "!~", isEqual: m.op === "=" || m.op === "=~" });

export function fromV2Matcher(m: V2Matcher): Matcher {
  const eq = m.isEqual !== false;
  return { name: m.name, value: m.value, op: m.isRegex ? (eq ? "=~" : "!~") : eq ? "=" : "!=" };
}

/** Whether the matcher accepts the labels (a missing label counts as the empty string). */
export function matcherMatches(m: Matcher, labels: Record<string, string>): boolean {
  const v = labels[m.name] ?? "";
  switch (m.op) {
    case "=":
      return v === m.value;
    case "!=":
      return v !== m.value;
    case "=~":
      return safeRegex(m.value)?.test(v) ?? false;
    case "!~":
      return !(safeRegex(m.value)?.test(v) ?? false);
  }
}

function safeRegex(src: string): RegExp | null {
  try {
    return new RegExp(`^(?:${src})$`);
  } catch {
    return null;
  }
}
