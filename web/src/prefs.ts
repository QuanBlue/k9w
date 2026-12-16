// UI preferences that follow the account (docs/api.md B.1, /api/me/prefs): the theme, line wrap,
// panel sizes, the guide hint and the assistant model. localStorage stays the place each module
// reads and writes (and the cache that paints the theme before sign-in); this module copies it
// to the server and back.
//
// After sign-in the server's document wins: its keys are written, the others removed (absent is
// the default). When the server has none yet, this browser's values are uploaded once, so an
// existing user keeps the setup they had; unless another account used this browser last, whose
// choices are not handed on: the new account starts from the defaults. A change is sent one
// second after the last one, the whole document each time; a page reloaded before that keeps
// the change (PENDING_KEY). Dev mode (no accounts) keeps the
// browser's only (501).

import { ApiError, request } from "./api";
import { notifyPrefsApplied, prefChanged, setPrefChangedHandler } from "./prefsBus";

/** The localStorage keys that are kept with the account (the server takes these only). */
export const SYNCED_KEYS = [
  "k9w.theme",
  "k9w.theme.auto",
  "k9w.text.wrap",
  "k9w.vim",
  "k9w.guide.seen",
  "k9w.aiDockWidth",
  "k9w.adminSideWidth",
  "k9w.overview.sizes",
  "k9w.ai.model",
  "k9w.ai.language",
  "k9w.timezone",
  "k9w.start",
] as const;

export type PrefMap = Record<string, string>;
type Store = Pick<Storage, "getItem" | "setItem" | "removeItem">;

/** How the document travels; replaced in tests. */
export interface PrefsTransport {
  get(): Promise<{ prefs?: PrefMap | null; saved?: boolean }>;
  put(prefs: PrefMap, o?: { keepalive?: boolean }): Promise<void>;
}

const httpTransport: PrefsTransport = {
  get: () => request<{ prefs?: PrefMap; saved?: boolean }>("/api/me/prefs", { background: true }),
  put: async (prefs, o) => {
    await request<object>("/api/me/prefs", { method: "PUT", body: { prefs }, background: true, keepalive: o?.keepalive });
  },
};

export const DEBOUNCE_MS = 1000;

/**
 * Where a page leaves the keys it changed and has not seen saved: {"at": ms, "keys": [...]}. On a
 * reload the old page sends its change while it closes, and the new page's GET can overtake that:
 * the server's older value must not win then. Only for a moment: later the server's document wins.
 */
export const PENDING_KEY = "k9w.prefs.pending";
export const PENDING_MS = 30_000;
const RETRY_MS = 30_000;
const RETRIES = 3;

function browserStore(): Store | undefined {
  try {
    return typeof localStorage === "undefined" ? undefined : localStorage;
  } catch {
    return undefined;
  }
}

/** The synced keys this browser has. */
export function collect(store: Store | undefined): PrefMap {
  const out: PrefMap = {};
  if (!store) return out;
  for (const k of SYNCED_KEYS) {
    try {
      const v = store.getItem(k);
      if (v !== null) out[k] = v;
    } catch {
      // storage blocked
    }
  }
  return out;
}

/** Writes the document: its keys set, every other synced key removed. Unknown keys are ignored. */
export function applyAll(prefs: PrefMap, store: Store | undefined): void {
  if (!store) return;
  for (const k of SYNCED_KEYS) {
    try {
      const v = prefs[k];
      if (typeof v === "string") store.setItem(k, v);
      else store.removeItem(k);
    } catch {
      // storage full or blocked: this tab shows them anyway through the listeners' state
    }
  }
}

function writePending(store: Store | undefined, keys: readonly string[]): void {
  try {
    if (keys.length > 0) store?.setItem(PENDING_KEY, JSON.stringify({ at: Date.now(), keys }));
    else store?.removeItem(PENDING_KEY);
  } catch {
    // storage full or blocked
  }
}

/** The keys the page before this one changed a moment ago and had not seen saved. */
function readPending(store: Store | undefined): string[] {
  try {
    const v = JSON.parse(store?.getItem(PENDING_KEY) ?? "null") as { at?: unknown; keys?: unknown } | null;
    if (typeof v?.at !== "number" || !Array.isArray(v.keys) || Math.abs(Date.now() - v.at) > PENDING_MS) return [];
    const keys: unknown[] = v.keys;
    return SYNCED_KEYS.filter((k) => keys.includes(k));
  } catch {
    return [];
  }
}

const same = (a: PrefMap, b: PrefMap) => JSON.stringify(sorted(a)) === JSON.stringify(sorted(b));
const sorted = (m: PrefMap) => Object.fromEntries(Object.entries(m).sort(([x], [y]) => (x < y ? -1 : x > y ? 1 : 0)));

interface Sync {
  gen: number;
  transport: PrefsTransport;
  store: Store | undefined;
  /** The server holds this (after the first GET or the last PUT). */
  sent?: PrefMap;
  timer?: ReturnType<typeof setTimeout>;
  active: boolean;
}

let gen = 0;
let cur: Sync | undefined;

function onHide() {
  if (document.visibilityState === "hidden") void flushPrefs({ keepalive: true });
}

/**
 * Starts the sync for the account that just signed in. `foreign`: another account used this
 * browser last (userState.claimUser), so its values are not uploaded for this one.
 */
export async function startPrefsSync(o: { foreign?: boolean; transport?: PrefsTransport; store?: Store } = {}): Promise<void> {
  stopPrefsSync();
  const s: Sync = { gen: ++gen, transport: o.transport ?? httpTransport, store: o.store ?? browserStore(), active: false };
  cur = s;
  setPrefChangedHandler(() => schedule(s));
  if (typeof document !== "undefined") document.addEventListener("visibilitychange", onHide);
  const pending = o.foreign ? [] : readPending(s.store);
  if (o.foreign) writePending(s.store, []);
  for (let attempt = 0; ; attempt++) {
    const before = collect(s.store);
    try {
      const r = await s.transport.get();
      if (cur !== s) return;
      // What was changed here while the answer was on its way is newer than the server's.
      const now = collect(s.store);
      const changed = new Set<string>([...pending, ...SYNCED_KEYS.filter((k) => before[k] !== now[k])]);
      if (r.saved) {
        const server = r.prefs ?? {};
        s.sent = { ...server };
        const next: PrefMap = {};
        for (const k of SYNCED_KEYS) {
          const v = changed.has(k) ? now[k] : server[k];
          if (v !== undefined) next[k] = v;
        }
        applyAll(next, s.store);
        notifyPrefsApplied();
      } else if (o.foreign) {
        // The previous account's choices stay its own; this one starts from the defaults.
        const next: PrefMap = {};
        for (const k of changed) if (now[k] !== undefined) next[k] = now[k]!;
        applyAll(next, s.store);
        notifyPrefsApplied();
        s.sent = {};
      } else {
        s.sent = undefined; // nothing on the server: upload what this browser has
      }
      s.active = true;
      if (!s.sent || !same(s.sent, collect(s.store))) await flush(s);
      else writePending(s.store, []);
      return;
    } catch (e) {
      if (cur !== s) return;
      // No accounts here (dev), or no store on this server: the browser keeps its own.
      if (e instanceof ApiError && (e.status === 501 || e.status === 401 || e.status === 403 || e.status === 404)) {
        stopPrefsSync();
        return;
      }
      if (attempt + 1 >= RETRIES) return;
      await new Promise((r) => setTimeout(r, RETRY_MS));
      if (cur !== s) return;
    }
  }
}

function schedule(s: Sync) {
  if (cur !== s || !s.active) return;
  clearTimeout(s.timer);
  const now = collect(s.store);
  writePending(s.store, SYNCED_KEYS.filter((k) => now[k] !== s.sent?.[k]));
  s.timer = setTimeout(() => void flush(s), DEBOUNCE_MS);
}

async function flush(s: Sync, o: { keepalive?: boolean } = {}): Promise<void> {
  clearTimeout(s.timer);
  s.timer = undefined;
  if (cur !== s || !s.active) return;
  const doc = collect(s.store);
  if (s.sent && same(s.sent, doc)) return;
  try {
    await s.transport.put(doc, o);
    if (cur !== s) return;
    s.sent = doc;
    if (!s.timer) writePending(s.store, []); // else changed again meanwhile
  } catch {
    // Kept locally; the next change, or the next sign-in, sends it again.
  }
}

/** Sends a pending change now (the page is being hidden or closed). */
export function flushPrefs(o: { keepalive?: boolean } = {}): Promise<void> {
  const s = cur;
  if (!s?.timer) return Promise.resolve();
  return flush(s, o);
}

/** Sign-out: nothing more is sent for this account. */
export function stopPrefsSync(): void {
  if (cur) clearTimeout(cur.timer);
  cur = undefined;
  setPrefChangedHandler(undefined);
  if (typeof document !== "undefined") document.removeEventListener("visibilitychange", onHide);
}

/** Not a choice of the user: a reset must not show the first-visit hint again. */
const GUIDE_SEEN_KEY = "k9w.guide.seen";

/** Clears every synced preference back to its default, notifies listeners and syncs the reset. */
export function resetSyncedPrefs(store: Store | undefined = browserStore()): void {
  const seen = collect(store)[GUIDE_SEEN_KEY];
  applyAll(seen ? { [GUIDE_SEEN_KEY]: seen } : {}, store);
  notifyPrefsApplied();
  prefChanged();
}
