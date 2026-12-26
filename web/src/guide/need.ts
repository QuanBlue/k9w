// What a reader of the guide can do, and the guide cut down to it. The guide shows only what the
// reader can use: a section, a block or a key/table row with `need` is left out unless every
// atom of it holds. This is help text, not a security boundary (the server checks every request).
//
// The role is the reader's HIGHEST right anywhere (any cluster, any namespace), so the guide does
// not change on a cluster switch: viewer < editor < admin (of a namespace or a cluster) <
// k9w cluster admin (the access-table role "cluster-admin": part of the admin console) <
// k9w:super-admin (everything). Features are those of the server (and the assistant, of the account).

import type { Features, Me } from "../api";
import { flatten, inline, type Block, type Row, type Section } from "./content";

export const LEVELS = ["viewer", "editor", "admin", "cluster-admin", "super-admin"] as const;
export type Level = (typeof LEVELS)[number];

/**
 * The atoms of a `need`:
 * - a level (at least that role somewhere): editor, admin, cluster-admin (opens the admin console), super-admin;
 * - write: writes are on (`--read-only=false`) and the reader is at least an editor somewhere;
 * - exec, pf: the shell or port forwarding is on and the reader is at least an editor (pods/exec, pods/portforward);
 * - debug: pod debug containers (ephemeral / copy pod) are on (`feature-exec` + `feature-debug` + per-cluster Debug) and editor+;
 * - nodeDebug: node debug is on (`feature-exec` + `feature-debug` + per-cluster Debug + per-cluster Node debug) and admin+;
 * - anyDebug: either pod debug or node debug is usable by this reader;
 * - reveal: Secret reveal is on and the reader is at least an editor (a viewer never reads Secrets; an editor does only where
 *   the install lets the group k9w:editor read them, rbac.editorSecrets, which the page cannot tell: the server answers 403 otherwise);
 * - ai: the assistant is on for this account;
 * - rightsizing: the server has right-sizing suggestions on;
 * - trafficmap: the cluster has the service traffic map on;
 * - security: the cluster has the security check on and the reader is a cluster admin or super-admin;
 * - login: there is a sign-in (not dev mode);
 * - passkeys: signed in, and passkeys work at this address (HTTPS or localhost, a host name);
 * - local: k9w runs outside a cluster (local mode), where groups and settings are edited from the web;
 * - "!super-admin": below k9w:super-admin. For the cluster admin's own variant of a text that a
 *   super-admin reads in a wider form: hiding it is no loss, so it adds nothing to the note.
 */
export type Atom = Exclude<Level, "viewer"> | "write" | "exec" | "debug" | "nodeDebug" | "anyDebug" | "pf" | "reveal" | "ai" | "rightsizing" | "trafficmap" | "security" | "login" | "passkeys" | "local" | "!super-admin";
export const ATOMS: readonly Atom[] = ["editor", "admin", "cluster-admin", "super-admin", "write", "exec", "debug", "nodeDebug", "anyDebug", "pf", "reveal", "ai", "rightsizing", "trafficmap", "security", "login", "passkeys", "local", "!super-admin"];

/** Every atom must hold. */
export type Need = Atom | readonly Atom[];

/** Why an atom does not hold: the reader's role, the server (a feature that is off), or "alt": a wider variant is shown instead. */
export type Cause = "role" | "feature" | "alt";

export interface Reader {
  level: Level;
  /** The role as the note names it. */
  role: string;
  /** For each atom: null when it holds, else why not. */
  miss: Record<Atom, Cause | null>;
}

const ROLE_NAMES: Record<Level, string> = {
  viewer: "viewer",
  editor: "editor",
  admin: "admin",
  "cluster-admin": "k9w cluster admin",
  "super-admin": "k9w:super-admin",
};

const rank = (l: Level) => LEVELS.indexOf(l);

/** A reader who sees everything: the whole guide, for an unknown account. */
export const EVERYONE: Reader = {
  level: "super-admin",
  role: ROLE_NAMES["super-admin"],
  miss: Object.fromEntries(ATOMS.map((a) => [a, a === "!super-admin" ? "alt" : null])) as Record<Atom, Cause | null>,
};

/** The highest level of an account: super-admin, k9w cluster admin, else the best role of any access table. */
export function levelOf(me: Me): Level {
  if (me.mode === "local" && (me.superAdmin ?? me.groups.includes("k9w:super-admin"))) return "super-admin";
  if (me.mode === "local" && (me.adminClusters?.length ?? 0) > 0) return "cluster-admin";
  // topRole covers every cluster; an older server tells the selected cluster only. Dev mode has
  // no access tables: its role is that of the server's kubeconfig ("admin"), without a console.
  const role = me.mode === "dev" ? me.access?.role : me.topRole || me.access?.role;
  switch (role) {
    case "cluster-admin":
      return me.mode === "dev" ? "admin" : "cluster-admin";
    case "admin":
      return "admin";
    case "editor":
    case "custom":
      return "editor";
    default:
      return "viewer";
  }
}

export interface Where {
  /** Passkeys can be used here: a secure context at a host name. */
  passkeys: boolean;
}

/** Whether this page can use passkeys: a secure context (HTTPS or localhost) at a host name, not an IP address. */
export function passkeysHere(): boolean {
  if (typeof window === "undefined" || typeof PublicKeyCredential !== "function" || !window.isSecureContext) return false;
  const h = window.location.hostname;
  return h === "localhost" || !(/^[\d.]+$/.test(h) || h.includes(":") || h.startsWith("["));
}

/** What the account behind /api/me can do; EVERYONE when it is not known. */
export function readerOf(me: Me | undefined, where: Where = { passkeys: passkeysHere() }, features: Features | undefined = me?.features): Reader {
  if (!me || !features) return EVERYONE;
  const level = levelOf(me);
  const at = (l: Level): Cause | null => (rank(level) >= rank(l) ? null : "role");
  // A feature the server has off counts first: no role would make it appear.
  const both = (on: boolean, l: Level): Cause | null => (!on ? "feature" : at(l));
  const dev = me.mode === "dev";
  const debugOn = !!features.exec && !!features.debug?.enabled;
  const nodeDebugOn = debugOn && !!features.debug?.node;
  const debugCause = both(debugOn, "editor");
  const nodeDebugCause = both(nodeDebugOn, "admin");
  const miss: Record<Atom, Cause | null> = {
    editor: at("editor"),
    admin: at("admin"),
    "cluster-admin": at("cluster-admin"),
    "super-admin": at("super-admin"),
    write: both(!features.readOnly, "editor"),
    exec: both(features.exec, "editor"),
    debug: debugCause,
    nodeDebug: nodeDebugCause,
    anyDebug: debugCause === null || nodeDebugCause === null ? null : debugOn || nodeDebugOn ? "role" : "feature",
    pf: both(features.portForward, "editor"),
    reveal: both(features.secretReveal, "editor"),
    // Off on the server, or not allowed to this account (its group): the role then.
    ai: features.ai ? null : me.ai?.enabled && me.ai.configured ? "role" : "feature",
    rightsizing: features.rightsizing ? null : "feature",
    trafficmap: features.trafficmap ? null : "feature",
    security: !features.security ? "feature" : dev ? null : at("cluster-admin"),
    login: dev ? "feature" : null,
    passkeys: dev || !where.passkeys ? "feature" : null,
    local: me.inCluster ? "feature" : null,
    "!super-admin": level === "super-admin" ? "alt" : null,
  };
  return { level, role: ROLE_NAMES[level], miss };
}

const atoms = (n: Need | undefined): readonly Atom[] => (n === undefined ? [] : typeof n === "string" ? [n] : n);

/** Why the reader cannot use something that needs n, or null when it can. A role counts before a feature. */
export function blocked(r: Reader, n: Need | undefined): Cause[] {
  const out = new Set<Cause>();
  for (const a of atoms(n)) {
    const c = r.miss[a];
    if (c) out.add(c);
  }
  return [...out];
}

/** The guide as one reader sees it, and whether something was left out for its role or for the server. */
export interface View {
  secs: Section[];
  hidden: { role: boolean; feature: boolean };
}

/** The guide cut down to what r can do. References to a section that is gone become its title, as plain text. */
export function guideFor(all: Section[], r: Reader): View {
  const hidden = { role: false, feature: false };
  const keep = (n: Need | undefined): boolean => {
    const why = blocked(r, n);
    for (const c of why) if (c !== "alt") hidden[c] = true;
    return why.length === 0;
  };
  const rows = (list: readonly Row[]): Row[] => list.filter((row) => keep(row[2])).map(([k, d]) => [k, d]);
  const block = (b: Block): Block | null => {
    if (!keep(b.need)) return null;
    if ("keys" in b) {
      const keys = rows(b.keys);
      return keys.length ? { keys } : null;
    }
    if ("table" in b) {
      const table = rows(b.table);
      return table.length ? { table } : null;
    }
    const { need: _, ...rest } = b;
    return rest as Block;
  };
  const section = (s: Section): Section | null => {
    if (!keep(s.need)) return null;
    const blocks: Block[] = [];
    for (const b of s.blocks.map(block)) {
      if (!b) continue;
      // Lists split only to tag a part read as one again.
      const last = blocks[blocks.length - 1];
      if (last && "list" in last && "list" in b) blocks[blocks.length - 1] = { list: [...last.list, ...b.list] };
      else blocks.push(b);
    }
    // A heading whose blocks are all gone goes with them.
    const tidy = blocks.filter((b, i) => !("h" in b) || (i + 1 < blocks.length && !("h" in blocks[i + 1]!)));
    const children = (s.children ?? []).map(section).filter((c): c is Section => c !== null);
    const out: Section = { id: s.id, title: s.title, summary: s.summary, blocks: tidy };
    if (children.length) out.children = children;
    return out;
  };
  const secs = all.map(section).filter((s): s is Section => s !== null);

  // [[id]] of a section the reader does not have: its title, not a dead link.
  const shown = new Set(flatten(secs).map((s) => s.id));
  const titles = new Map(flatten(all).map((s) => [s.id, s.title]));
  const fix = (t: string) =>
    t.includes("[[")
      ? inline(t)
          .map((p) => (p.ref ? (shown.has(p.ref) ? `[[${p.ref}]]` : (titles.get(p.ref) ?? p.ref)) : p.code ? `\`${p.text}\`` : p.text))
          .join("")
      : t;
  const fixBlock = (b: Block): Block => {
    if ("text" in b) return { text: fix(b.text) };
    if ("h" in b) return { h: fix(b.h) };
    if ("tip" in b) return { tip: fix(b.tip) };
    if ("warn" in b) return { warn: fix(b.warn) };
    if ("steps" in b) return { steps: b.steps.map(fix) };
    if ("list" in b) return { list: b.list.map(fix) };
    if ("keys" in b) return { keys: b.keys.map(([k, d]) => [k, fix(d)]) };
    if ("glossary" in b) return { glossary: b.glossary };
    return { table: b.table.map(([k, d]) => [fix(k), fix(d)]) };
  };
  const fixSection = (s: Section): Section => ({ ...s, summary: fix(s.summary), blocks: s.blocks.map(fixBlock), ...(s.children ? { children: s.children.map(fixSection) } : {}) });
  return { secs: secs.map(fixSection), hidden };
}

/**
 * The id to open for a wanted section: itself when shown, else the nearest one that is: its
 * section, else the closest top-level section, the one before first.
 */
export function nearest(all: Section[], shown: Section[], id: string): string {
  const ids = new Set(flatten(shown).map((s) => s.id));
  if (ids.has(id)) return id;
  // A subsection falls back to its section; a section to the closest shown one, earlier first.
  const top = all.findIndex((s) => s.id === id || (s.children ?? []).some((c) => c.id === id));
  if (top < 0) return shown[0]?.id ?? id;
  if (ids.has(all[top]!.id)) return all[top]!.id;
  for (let d = 1; d < all.length; d++) {
    for (const i of [top - d, top + d]) if (all[i] && ids.has(all[i]!.id)) return all[i]!.id;
  }
  return shown[0]?.id ?? id;
}

/** The dim line at the end of the contents, or "" when nothing was left out. */
export function hiddenNote(v: View, r: Reader): string {
  const { role, feature } = v.hidden;
  if (role && feature) return `Some parts are hidden: they need more than your role (${r.role}), or are off on this server.`;
  if (role) return `Some parts are hidden: they need more than your role (${r.role}).`;
  if (feature) return "Some parts are hidden: they are off on this server.";
  return "";
}
