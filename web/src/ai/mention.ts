// @ mentions: typing "@" in the assistant input offers the kinds of the cluster, then the
// objects of a kind, and the choice stays in the text as a token like
// "@deployment/w9s-test/web". The tokens of a sent message go to the server as `mentions`
// (a hint for the model, which reads them with the person's own permissions). Pure
// functions only, so the popup, the parser and the transcript chips are testable.

import type { Registry, ResourceInfo } from "../resources";
import type { Mention } from "./wire";

/** The server takes at most this many (internal/ai MaxMentions). */
export const MAX_MENTIONS = 5;

/** How many entries the popup shows. */
export const MAX_ENTRIES = 60;

// "@kind/name" or "@kind/ns/name": an "@" at the start or after a space, then 2 or 3 segments.
const TOKEN = String.raw`@([A-Za-z0-9][A-Za-z0-9.-]*)/(?:([a-z0-9][a-z0-9-]*)/)?([A-Za-z0-9][A-Za-z0-9._:-]*)`;

type Resolver = Pick<Registry, "resolve">;

export interface Token {
  /** Index of the "@" and the end of the token, in the text. */
  start: number;
  end: number;
  kind: string;
  /** "" when the token has two segments. */
  ns: string;
  name: string;
}

/** The mention tokens of a text, in order. */
export function tokens(text: string): Token[] {
  const re = new RegExp(String.raw`(^|\s)` + TOKEN, "g");
  const out: Token[] = [];
  for (let m = re.exec(text); m; m = re.exec(text)) {
    const start = m.index + m[1]!.length;
    // A sentence's full stop or comma right after the name is not part of it.
    const name = m[4]!.replace(/[._:-]+$/, "");
    if (!name) continue;
    out.push({ start, end: m.index + m[0].length - (m[4]!.length - name.length), kind: m[2]!, ns: m[3] ?? "", name });
  }
  return out;
}

/** The kind's token name: its singular, lower-case Kind when that resolves to it ("deployment"), else the url name. */
export function kindToken(r: ResourceInfo, reg: Resolver): string {
  const k = r.kind.toLowerCase();
  const hit = reg.resolve(k);
  return hit && "ok" in hit && hit.ok.gvr === r.gvr ? k : r.urlName;
}

/** The resource a token points at, or null: the kind must resolve, and the segments must fit its scope. */
export function resolveToken(t: Token, reg: Resolver, defaultNs: string): Mention | null {
  const hit = reg.resolve(t.kind);
  if (!hit || !("ok" in hit)) return null;
  const r = hit.ok;
  if (r.namespaced) {
    const namespace = t.ns || defaultNs;
    return namespace ? { gvr: r.gvr, namespace, name: t.name } : null;
  }
  return t.ns ? null : { gvr: r.gvr, namespace: "", name: t.name };
}

/** The distinct resources a text mentions, in order (more than MAX_MENTIONS are all returned: the caller checks). */
export function findMentions(text: string, reg: Resolver, defaultNs: string): Mention[] {
  const seen = new Set<string>();
  const out: Mention[] = [];
  for (const t of tokens(text)) {
    const m = resolveToken(t, reg, defaultNs);
    if (!m) continue;
    const k = `${m.gvr} ${m.namespace}/${m.name}`;
    if (seen.has(k)) continue;
    seen.add(k);
    out.push(m);
  }
  return out;
}

/** A text cut into plain pieces and mention tokens (chips in the transcript and the input). Only tokens whose kind resolves are chips. */
export type Piece = { text: string; chip?: boolean };
export function pieces(text: string, reg: Resolver | null | undefined): Piece[] {
  if (!reg || !text.includes("@")) return [{ text }];
  const out: Piece[] = [];
  let at = 0;
  for (const t of tokens(text)) {
    const hit = reg.resolve(t.kind);
    if (!hit || !("ok" in hit)) continue;
    if (t.start > at) out.push({ text: text.slice(at, t.start) });
    out.push({ text: text.slice(t.start, t.end), chip: true });
    at = t.end;
  }
  if (at < text.length) out.push({ text: text.slice(at) });
  return out.length ? out : [{ text }];
}

/** The "@..." the caret is in (no space between the "@" and the caret), or null. */
export function activeToken(text: string, caret: number): { start: number; end: number; query: string } | null {
  const before = text.slice(0, caret);
  const m = /(^|\s)@([^\s@]*)$/.exec(before);
  if (!m) return null;
  // The rest of the word after the caret belongs to it.
  const tail = /^[^\s@]*/.exec(text.slice(caret))![0];
  return { start: caret - m[2]!.length - 1, end: caret + tail.length, query: m[2]! + tail };
}

/** Fuzzy match: -1 for none; lower is better (a prefix, a substring, then the letters in order). */
export function fuzzy(q: string, s: string): number {
  q = q.toLowerCase();
  s = s.toLowerCase();
  if (!q) return 0;
  if (s.startsWith(q)) return 0;
  const i = s.indexOf(q);
  if (i >= 0) return 1 + i / 1000;
  let j = 0;
  let gaps = 0;
  let last = -2;
  for (let k = 0; k < s.length && j < q.length; k++) {
    if (s[k] !== q[j]) continue;
    if (last >= 0 && k !== last + 1) gaps++;
    last = k;
    j++;
  }
  return j === q.length ? 2 + gaps / 1000 : -1;
}

function rank<T>(items: readonly T[], q: string, text: (t: T) => string[]): T[] {
  const scored: { it: T; score: number; at: number }[] = [];
  items.forEach((it, at) => {
    let best = -1;
    for (const s of text(it)) {
      const f = fuzzy(q, s);
      if (f >= 0 && (best < 0 || f < best)) best = f;
    }
    if (best >= 0) scored.push({ it, score: best, at });
  });
  scored.sort((a, b) => a.score - b.score || a.at - b.at);
  return scored.map((s) => s.it);
}

/** One row of the popup. `insert` replaces the typed "@..."; `final` closes the mention (a space follows), else the objects of the kind come next. */
export interface Entry {
  label: string;
  hint: string;
  desc: string;
  insert: string;
  final: boolean;
}

/** What the text after "@" asks for: the kinds, or the objects of one kind. */
export type Stage = { stage: "kind"; q: string } | { stage: "obj"; res: ResourceInfo; ns: string; q: string; nsTyped?: boolean } | null;

/** "*" in the namespace place of a token being typed: every namespace ("@pod/" then "*" then "/"). */
export const ALL_NS_MARK = "*";

/** "pod/", "deploy/ns/na" and "pod/<star>/na": the kind, the namespace to list ("" = all) and what is typed of the name. */
export function stageOf(query: string, reg: Resolver, defaultNs: string): Stage {
  if (!query.includes("/")) return { stage: "kind", q: query };
  const parts = query.split("/");
  const hit = reg.resolve(parts[0]!);
  if (!hit || !("ok" in hit)) return null;
  const res = hit.ok;
  if (res.namespaced) {
    if (parts.length === 2) return { stage: "obj", res, ns: defaultNs, q: parts[1]! };
    if (parts.length === 3 && parts[1] !== "") return { stage: "obj", res, ns: parts[1] === ALL_NS_MARK ? "" : parts[1]!, q: parts[2]!, nsTyped: true };
    return null;
  }
  return parts.length === 2 ? { stage: "obj", res, ns: "", q: parts[1]! } : null;
}

/** Common kinds first in the list of kinds. */
const COMMON = ["pods", "deployments", "services", "configmaps", "statefulsets", "daemonsets", "ingresses", "jobs", "cronjobs", "nodes", "persistentvolumeclaims", "namespaces", "secrets", "events"];
const COMMON_GROUPS = new Set(["", "apps", "batch", "networking.k8s.io"]);

/** The kinds that can be mentioned (they can be listed), the common ones first, fuzzy-filtered by what is typed. */
export function kindEntries(reg: Pick<Registry, "list" | "resolve">, q: string): Entry[] {
  const rows = reg.list.filter((r) => (!r.verbs || r.verbs.includes("list")) && r.group !== "helm.k9w.io");
  const rankOf = (r: ResourceInfo) => {
    const i = COMMON_GROUPS.has(r.group) ? COMMON.indexOf(r.resource) : -1;
    return i >= 0 ? i : COMMON_GROUPS.has(r.group) ? COMMON.length : COMMON.length + 1;
  };
  const sorted = rows
    .map((r, at) => ({ r, at }))
    .sort((a, b) => rankOf(a.r) - rankOf(b.r) || a.at - b.at)
    .map((x) => x.r);
  return rank(sorted, q, (r) => [r.kind, r.resource, ...(r.shortNames ?? [])])
    .slice(0, MAX_ENTRIES)
    .map((r) => {
      const k = kindToken(r, reg);
      return {
        label: k,
        hint: (r.shortNames ?? []).join(" "),
        desc: `${r.group || "core"}${r.namespaced ? "" : " · cluster-wide"}`,
        insert: `@${k}/`,
        final: false,
      };
    });
}

/** The objects of the stage's kind that match what is typed; across all namespaces ("" ns) "ns/name" matches too. */
export function objectEntries(st: { res: ResourceInfo; ns: string; q: string }, objs: readonly { ns: string; name: string }[], reg: Resolver): Entry[] {
  const k = kindToken(st.res, reg);
  const scoped = st.res.namespaced;
  return rank(objs, st.q, (o) => (scoped && !st.ns ? [o.name, `${o.ns}/${o.name}`] : [o.name]))
    .slice(0, MAX_ENTRIES)
    .map((o) => ({
      label: o.name,
      hint: scoped ? o.ns : "",
      desc: k,
      insert: scoped ? `@${k}/${o.ns}/${o.name}` : `@${k}/${o.name}`,
      final: true,
    }));
}

/**
 * Rows to go to another namespace, under the objects of a namespaced kind typed as "@kind/...": "all
 * namespaces" and the namespaces whose name matches what is typed (all of them when nothing is).
 * Accepting one rewrites the token to "@kind/<ns>/" (or "@kind/*\/") and lists that namespace.
 */
export function nsEntries(st: { res: ResourceInfo; ns: string; q: string; nsTyped?: boolean }, namespaces: readonly string[], reg: Resolver): Entry[] {
  if (!st.res.namespaced || st.nsTyped) return [];
  const k = kindToken(st.res, reg);
  const out: Entry[] = [];
  if (st.ns && fuzzy(st.q, "all namespaces") >= 0) out.push({ label: "all namespaces", hint: "*", desc: "namespace", insert: `@${k}/${ALL_NS_MARK}/`, final: false });
  for (const ns of rank(namespaces.filter((n) => n !== st.ns), st.q, (n) => [n])) {
    out.push({ label: `ns ${ns}`, hint: "→", desc: "namespace", insert: `@${k}/${ns}/`, final: false });
  }
  return out.slice(0, MAX_ENTRIES);
}

/** The text and caret after accepting an entry for the "@..." at tok. */
export function accept(text: string, tok: { start: number; end: number }, e: Entry): { text: string; caret: number } {
  const after = text.slice(tok.end);
  const tail = e.final && !after.startsWith(" ") ? " " : "";
  const next = text.slice(0, tok.start) + e.insert + tail + after;
  return { text: next, caret: tok.start + e.insert.length + (e.final ? 1 : 0) };
}
