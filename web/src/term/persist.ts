// The terminal tabs of a user survive a reload as a list of targets: what each tab was opened on,
// never a token, an id of the server or any output. After a reload they come back closed: each
// reopen starts a new session (a new debug pod), so nothing is opened without the user asking.
// localStorage is per origin; the key adds the base path and the user.

import { isClusterId } from "../cluster";
import type { DebugCopyOpts, DebugProfile } from "../ws/protocol";

export type TermMode = "shell" | "ephemeral" | "copy" | "node";

/** What a terminal tab is opened on: the persisted form of a tab. */
export interface TermTarget {
  cluster: string;
  mode: TermMode;
  ns?: string;
  pod?: string;
  /** shell: the container to exec in. */
  container?: string;
  node?: string;
  /** debug: the image and Pod Security profile of the debug container. */
  image?: string;
  profile?: DebugProfile;
  /** ephemeral: the container whose namespaces the debug container shares. */
  target?: string;
  command?: string[];
  copy?: DebugCopyOpts;
}

export const TERM_STORE_VERSION = 1;
const MODES: ReadonlySet<string> = new Set<TermMode>(["shell", "ephemeral", "copy", "node"]);
const PROFILES: ReadonlySet<string> = new Set<DebugProfile>(["general", "baseline", "restricted", "netadmin", "sysadmin"]);
const NAME = /^[^\s/\\\u0000-\u001f\u007f]{1,253}$/;

export function storeKey(username: string, base = ""): string {
  return `k9w.terminals${base}:${username}`;
}

const str = (v: unknown): v is string => typeof v === "string" && NAME.test(v);

/** A stored target, checked field by field; null for anything this page would not open. */
export function cleanTarget(v: unknown): TermTarget | null {
  if (typeof v !== "object" || v === null) return null;
  const o = v as Record<string, unknown>;
  if (typeof o.cluster !== "string" || !isClusterId(o.cluster) || typeof o.mode !== "string" || !MODES.has(o.mode)) return null;
  const t: TermTarget = { cluster: o.cluster, mode: o.mode as TermMode };
  if (t.mode === "node") {
    if (!str(o.node)) return null;
    t.node = o.node;
  } else {
    if (!str(o.ns) || !str(o.pod)) return null;
    t.ns = o.ns;
    t.pod = o.pod;
  }
  if (str(o.container)) t.container = o.container;
  if (str(o.target)) t.target = o.target;
  if (t.mode !== "shell") {
    if (typeof o.image !== "string" || o.image === "" || o.image.length > 512 || typeof o.profile !== "string" || !PROFILES.has(o.profile)) return null;
    t.image = o.image;
    t.profile = o.profile as DebugProfile;
    if (Array.isArray(o.command) && o.command.length <= 64 && o.command.every((c) => typeof c === "string" && c.length <= 4096)) t.command = o.command as string[];
    if (t.mode === "copy" && typeof o.copy === "object" && o.copy !== null) t.copy = o.copy as DebugCopyOpts;
  }
  return t;
}

/** The stored tabs of the user, at most `max` (the newest). */
export function loadTabs(store: Pick<Storage, "getItem"> | null | undefined, key: string, max: number): TermTarget[] {
  let raw: string | null = null;
  try {
    raw = store?.getItem(key) ?? null;
  } catch {
    return [];
  }
  if (!raw) return [];
  try {
    const v = JSON.parse(raw) as { v?: number; tabs?: unknown };
    if (v?.v !== TERM_STORE_VERSION || !Array.isArray(v.tabs)) return [];
    const out = v.tabs.map(cleanTarget).filter((t): t is TermTarget => t !== null);
    return max > 0 ? out.slice(-max) : [];
  } catch {
    return [];
  }
}

export function saveTabs(store: Pick<Storage, "setItem" | "removeItem"> | null | undefined, key: string, tabs: readonly TermTarget[]): void {
  try {
    if (tabs.length === 0) store?.removeItem(key);
    else store?.setItem(key, JSON.stringify({ v: TERM_STORE_VERSION, tabs }));
  } catch {
    // no storage (private mode, quota): the tabs just do not come back after a reload
  }
}
