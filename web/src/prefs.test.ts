import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import { applyAll, collect, DEBOUNCE_MS, flushPrefs, PENDING_KEY, PENDING_MS, resetSyncedPrefs, startPrefsSync, stopPrefsSync, SYNCED_KEYS, type PrefMap, type PrefsTransport } from "./prefs";
import { onPrefsApplied, prefChanged } from "./prefsBus";

function memStore(init: Record<string, string> = {}) {
  const m = new Map(Object.entries(init));
  return {
    m,
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
  };
}

function fakeServer(doc: PrefMap | null, o: { fail?: ApiError; onGet?: () => void } = {}) {
  const puts: PrefMap[] = [];
  const t: PrefsTransport = {
    get: async () => {
      o.onGet?.();
      if (o.fail) throw o.fail;
      return doc ? { prefs: { ...doc }, saved: true } : { prefs: {}, saved: false };
    },
    put: async (p) => {
      puts.push({ ...p });
    },
  };
  return { t, puts };
}

beforeEach(() => vi.useFakeTimers());
afterEach(() => {
  stopPrefsSync();
  vi.useRealTimers();
});

describe("collect and applyAll", () => {
  it("keeps to the synced keys", () => {
    const s = memStore({ "k9w.theme": "nord", "k9w.bookmarks:/": "[]", "k9w.ai.conv": "x", "k9w.recentNamespaces": "[]" });
    expect(collect(s)).toEqual({ "k9w.theme": "nord" });
    applyAll({ "k9w.text.wrap": "1", "k9w.evil": "x" }, s);
    expect(s.m.get("k9w.theme")).toBeUndefined(); // absent on the server: the default
    expect(s.m.get("k9w.text.wrap")).toBe("1");
    expect(s.m.has("k9w.evil")).toBe(false);
    expect(s.m.get("k9w.bookmarks:/")).toBe("[]"); // not a preference: left alone
  });

  it("matches internal/prefs/prefs.go keys verbatim (including k9w.timezone and k9w.start)", () => {
    expect(SYNCED_KEYS).toContain("k9w.timezone");
    expect(SYNCED_KEYS).toContain("k9w.start");
    const here = dirname(fileURLToPath(import.meta.url));
    const goSrc = readFileSync(resolve(here, "../../internal/prefs/prefs.go"), "utf8");
    const block = goSrc.match(/var keys = map\[string\]func\(string\) bool\{([\s\S]*?)\n\}/)?.[1] ?? "";
    const goKeys = [...block.matchAll(/^\s*"([^"]+)":/gm)].map((m) => m[1]!).sort();
    expect([...SYNCED_KEYS].sort()).toEqual(goKeys);
  });

  it("resetSyncedPrefs clears all SYNCED_KEYS, leaves other storage alone, notifies listeners and syncs", async () => {
    const store = memStore({
      "k9w.theme": "dracula",
      "k9w.ai.language": "vi",
      "k9w.timezone": "Asia/Tokyo",
      "k9w.start": "/ns/_all/pulses",
      "k9w.text.wrap": "1",
      "k9w.guide.seen": "1",
      "k9w.bookmarks:/": "[]",
    });
    const { t, puts } = fakeServer(collect(store));
    await startPrefsSync({ transport: t, store });
    const seen = vi.fn();
    const off = onPrefsApplied(seen);
    resetSyncedPrefs(store);
    off();
    // The first-visit hint is not a preference: it does not come back.
    expect(collect(store)).toEqual({ "k9w.guide.seen": "1" });
    expect(store.m.get("k9w.bookmarks:/")).toBe("[]");
    expect(seen).toHaveBeenCalledOnce();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS);
    expect(puts).toEqual([{ "k9w.guide.seen": "1" }]);
  });
});

describe("sync after sign-in", () => {
  it("applies the server's document: it wins over this browser", async () => {
    const store = memStore({ "k9w.theme": "nord", "k9w.text.wrap": "1" });
    const { t, puts } = fakeServer({ "k9w.theme": "dracula", "k9w.aiDockWidth": "0.3" });
    const seen = vi.fn();
    const off = onPrefsApplied(seen);
    await startPrefsSync({ transport: t, store });
    off();
    expect(collect(store)).toEqual({ "k9w.theme": "dracula", "k9w.aiDockWidth": "0.3" });
    expect(seen).toHaveBeenCalledOnce();
    expect(puts).toEqual([]);
  });

  it("uploads this browser's values once when the server has none", async () => {
    const store = memStore({ "k9w.theme": "nord", "k9w.guide.seen": "1" });
    const { t, puts } = fakeServer(null);
    await startPrefsSync({ transport: t, store });
    expect(puts).toEqual([{ "k9w.theme": "nord", "k9w.guide.seen": "1" }]);
    expect(collect(store)).toEqual({ "k9w.theme": "nord", "k9w.guide.seen": "1" });
  });

  it("does not hand another account's choices on: a new account starts from the defaults", async () => {
    const store = memStore({ "k9w.theme": "nord" });
    const { t, puts } = fakeServer(null);
    await startPrefsSync({ transport: t, store, foreign: true });
    expect(collect(store)).toEqual({});
    expect(puts).toEqual([]);
  });

  it("keeps a change made while the server's answer was on its way, and sends it", async () => {
    const store = memStore({ "k9w.theme": "nord" });
    const { t, puts } = fakeServer({ "k9w.theme": "dracula", "k9w.text.wrap": "1" }, { onGet: () => store.setItem("k9w.theme", "github-light") });
    await startPrefsSync({ transport: t, store });
    expect(collect(store)).toEqual({ "k9w.theme": "github-light", "k9w.text.wrap": "1" });
    expect(puts).toEqual([{ "k9w.theme": "github-light", "k9w.text.wrap": "1" }]);
  });

  it("sends a change one second after the last one, the whole document, once", async () => {
    const store = memStore();
    const { t, puts } = fakeServer({ "k9w.theme": "nord" });
    await startPrefsSync({ transport: t, store });
    store.setItem("k9w.theme", "dracula");
    prefChanged();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS / 2);
    store.setItem("k9w.text.wrap", "1");
    prefChanged();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS - 10);
    expect(puts).toEqual([]);
    await vi.advanceTimersByTimeAsync(20);
    expect(puts).toEqual([{ "k9w.theme": "dracula", "k9w.text.wrap": "1" }]);
    // Nothing new: nothing sent.
    prefChanged();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS * 2);
    expect(puts).toHaveLength(1);
  });

  it("keeps to the browser without accounts (dev mode, 501) or an older server (404)", async () => {
    for (const fail of [new ApiError(501, "prefs_unavailable", "x"), new ApiError(404, "not_found", "x")]) {
      const store = memStore({ "k9w.theme": "nord" });
      const { t, puts } = fakeServer(null, { fail });
      await startPrefsSync({ transport: t, store });
      store.setItem("k9w.theme", "dracula");
      prefChanged();
      await vi.advanceTimersByTimeAsync(DEBOUNCE_MS * 2);
      expect(puts).toEqual([]);
      expect(store.m.get("k9w.theme")).toBe("dracula");
    }
  });

  it("does not upload over the server's document when it could not be read", async () => {
    const store = memStore({ "k9w.theme": "nord" });
    const { t, puts } = fakeServer(null, { fail: new ApiError(503, "unavailable", "x") });
    void startPrefsSync({ transport: t, store });
    await vi.advanceTimersByTimeAsync(0);
    prefChanged();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS * 2);
    expect(puts).toEqual([]);
  });

  it("sends nothing after sign-out", async () => {
    const store = memStore();
    const { t, puts } = fakeServer({});
    await startPrefsSync({ transport: t, store });
    store.setItem("k9w.theme", "dracula");
    prefChanged();
    stopPrefsSync();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS * 2);
    expect(puts).toEqual([]);
  });

  it("a second sign-in replaces the first: the first account's answer is not applied", async () => {
    const store = memStore();
    let release!: () => void;
    const slow: PrefsTransport = {
      get: () => new Promise((r) => (release = () => r({ prefs: { "k9w.theme": "nord" }, saved: true }))),
      put: async () => {},
    };
    const first = startPrefsSync({ transport: slow, store });
    const { t } = fakeServer({ "k9w.theme": "dracula" });
    await startPrefsSync({ transport: t, store });
    release();
    await first;
    expect(store.m.get("k9w.theme")).toBe("dracula");
  });

  it("a server document without prefs is an empty one", async () => {
    const store = memStore({ "k9w.theme": "nord" });
    const puts: PrefMap[] = [];
    await startPrefsSync({ transport: { get: async () => ({ prefs: null, saved: true }), put: async (p) => void puts.push(p) }, store });
    expect(collect(store)).toEqual({});
    expect(puts).toEqual([]);
  });

  it("a new account keeps what was changed here while the answer was on its way, set or removed", async () => {
    const store = memStore({ "k9w.theme": "nord", "k9w.text.wrap": "1", "k9w.guide.seen": "1" });
    const { t, puts } = fakeServer(null, {
      onGet: () => {
        store.setItem("k9w.theme", "dracula");
        store.removeItem("k9w.text.wrap");
      },
    });
    await startPrefsSync({ transport: t, store, foreign: true });
    expect(collect(store)).toEqual({ "k9w.theme": "dracula" });
    expect(puts).toEqual([{ "k9w.theme": "dracula" }]);
  });

  it("compares documents whatever the order of their keys", async () => {
    // the server holds the same keys in another order: nothing to send
    const store = memStore({ "k9w.theme": "nord", "k9w.text.wrap": "1", "k9w.ai.model": "m" });
    const puts: PrefMap[] = [];
    const t: PrefsTransport = {
      get: async () => ({ prefs: { "k9w.text.wrap": "1", "k9w.theme": "nord", "k9w.ai.model": "m" }, saved: true }),
      put: async (p) => void puts.push(p),
    };
    await startPrefsSync({ transport: t, store });
    expect(puts).toEqual([]);
  });

  it("tries three times when the server cannot be read, then gives up", async () => {
    const store = memStore({ "k9w.theme": "nord" });
    let gets = 0;
    const { t, puts } = fakeServer(null, { onGet: () => gets++, fail: new ApiError(503, "unavailable", "x") });
    const done = startPrefsSync({ transport: t, store });
    await vi.advanceTimersByTimeAsync(0);
    expect(gets).toBe(1);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(gets).toBe(2);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(gets).toBe(3);
    await done;
    await vi.advanceTimersByTimeAsync(120_000);
    expect(gets).toBe(3);
    expect(puts).toEqual([]);
  });

  it("a retry that succeeds syncs as the first answer would have", async () => {
    const store = memStore({ "k9w.theme": "nord" });
    let gets = 0;
    const puts: PrefMap[] = [];
    const t: PrefsTransport = {
      get: async () => {
        if (gets++ === 0) throw new Error("offline");
        return { prefs: { "k9w.theme": "dracula" }, saved: true };
      },
      put: async (p) => void puts.push(p),
    };
    const done = startPrefsSync({ transport: t, store });
    await vi.advanceTimersByTimeAsync(30_000);
    await done;
    expect(gets).toBe(2);
    expect(collect(store)).toEqual({ "k9w.theme": "dracula" });
  });

  it("stops retrying after sign-out, whether the answer or the wait was under way", async () => {
    const store = memStore();
    // signed out while the failing read was on its way
    let fail!: () => void;
    const slow: PrefsTransport = { get: () => new Promise((_, rej) => (fail = () => rej(new Error("offline")))), put: async () => {} };
    const first = startPrefsSync({ transport: slow, store });
    stopPrefsSync();
    fail();
    await first;
    // signed out during the wait before the next try
    let gets = 0;
    const { t } = fakeServer(null, { onGet: () => gets++, fail: new ApiError(500, "internal", "x") });
    const second = startPrefsSync({ transport: t, store });
    await vi.advanceTimersByTimeAsync(0);
    stopPrefsSync();
    await vi.advanceTimersByTimeAsync(30_000);
    await second;
    expect(gets).toBe(1);
  });

  it("a send that ends after sign-out changes nothing more", async () => {
    const store = memStore();
    let done!: () => void;
    const puts: PrefMap[] = [];
    const t: PrefsTransport = {
      get: async () => ({ prefs: {}, saved: true }),
      put: (p) => {
        puts.push(p);
        return new Promise((r) => (done = r));
      },
    };
    await startPrefsSync({ transport: t, store });
    store.setItem("k9w.theme", "dracula");
    prefChanged();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS);
    expect(puts).toHaveLength(1);
    stopPrefsSync();
    done();
    store.setItem("k9w.theme", "nord");
    prefChanged();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS * 2);
    expect(puts).toHaveLength(1);
  });

  it("talks to /api/me/prefs in the background by default", async () => {
    const store = memStore({ "k9w.theme": "nord" });
    const calls: [string, RequestInit][] = [];
    vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
      calls.push([path, init]);
      return init.method === "PUT" ? new Response("{}") : new Response(JSON.stringify({ prefs: {}, saved: false }));
    });
    try {
      await startPrefsSync({ store });
    } finally {
      vi.unstubAllGlobals();
    }
    expect(calls.map(([p, i]) => [p, i.method, (i.headers as Record<string, string>)["X-K9w-Background"]])).toEqual([
      ["/api/me/prefs", "GET", "1"],
      ["/api/me/prefs", "PUT", "1"],
    ]);
    expect(JSON.parse(String(calls[1]![1].body))).toEqual({ prefs: { "k9w.theme": "nord" } });
  });

  it("a failed send keeps the change for the next one", async () => {
    const store = memStore();
    const puts: PrefMap[] = [];
    let fail = true;
    const t: PrefsTransport = {
      get: async () => ({ prefs: {}, saved: true }),
      put: async (p) => {
        puts.push(p);
        if (fail) throw new Error("offline");
      },
    };
    await startPrefsSync({ transport: t, store });
    store.setItem("k9w.theme", "dracula");
    prefChanged();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS);
    fail = false;
    prefChanged();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS);
    expect(puts).toEqual([{ "k9w.theme": "dracula" }, { "k9w.theme": "dracula" }]);
  });
});

describe("flushPrefs and the page being hidden", () => {
  const listeners = new Map<string, () => void>();
  let visibility = "visible";
  beforeEach(() => {
    listeners.clear();
    visibility = "visible";
    vi.stubGlobal("document", {
      get visibilityState() {
        return visibility;
      },
      addEventListener: (t: string, f: () => void) => listeners.set(t, f),
      removeEventListener: (t: string, f: () => void) => listeners.get(t) === f && listeners.delete(t),
    });
  });
  afterEach(() => {
    stopPrefsSync();
    vi.unstubAllGlobals();
  });

  it("sends a pending change at once, with keepalive, when the page is hidden", async () => {
    const store = memStore();
    const sent: [PrefMap, unknown][] = [];
    const t: PrefsTransport = { get: async () => ({ prefs: {}, saved: true }), put: async (p, o) => void sent.push([p, o]) };
    await startPrefsSync({ transport: t, store });
    // nothing pending: hiding the page sends nothing
    visibility = "hidden";
    listeners.get("visibilitychange")!();
    await flushPrefs();
    expect(sent).toEqual([]);
    store.setItem("k9w.theme", "dracula");
    prefChanged();
    // shown again: nothing happens
    visibility = "visible";
    listeners.get("visibilitychange")!();
    expect(sent).toEqual([]);
    visibility = "hidden";
    listeners.get("visibilitychange")!();
    await vi.advanceTimersByTimeAsync(0);
    expect(sent).toEqual([[{ "k9w.theme": "dracula" }, { keepalive: true }]]);
    // the debounced send has nothing left to do
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS * 2);
    expect(sent).toHaveLength(1);
    // a flush without options
    store.setItem("k9w.theme", "nord");
    prefChanged();
    await flushPrefs();
    expect(sent[1]).toEqual([{ "k9w.theme": "nord" }, {}]);
    stopPrefsSync();
    expect(listeners.has("visibilitychange")).toBe(false);
  });

  it("has nothing to flush before any sign-in", async () => {
    await expect(flushPrefs({ keepalive: true })).resolves.toBeUndefined();
  });
});

describe("a reload right after a change", () => {
  const W = "k9w.adminSideWidth";
  /** A page changes the width and is gone before it saw the change saved. */
  async function leave(store: ReturnType<typeof memStore>) {
    await startPrefsSync({ transport: fakeServer({ [W]: "0.2", "k9w.theme": "nord" }).t, store });
    store.setItem(W, "0.4");
    prefChanged();
    stopPrefsSync();
  }

  it("keeps the change when the server still answers with the older value, and sends it", async () => {
    const store = memStore();
    await leave(store);
    const { t, puts } = fakeServer({ [W]: "0.2", "k9w.theme": "dracula" });
    await startPrefsSync({ transport: t, store });
    // Only the changed key: the rest is the server's.
    expect(collect(store)).toEqual({ [W]: "0.4", "k9w.theme": "dracula" });
    expect(puts).toEqual([{ [W]: "0.4", "k9w.theme": "dracula" }]);
    expect(store.m.has(PENDING_KEY)).toBe(false);
  });

  it("keeps a value set back to its default", async () => {
    const store = memStore();
    await startPrefsSync({ transport: fakeServer({ [W]: "0.2" }).t, store });
    store.removeItem(W);
    prefChanged();
    stopPrefsSync();
    const { t, puts } = fakeServer({ [W]: "0.2" });
    await startPrefsSync({ transport: t, store });
    expect(collect(store)).toEqual({});
    expect(puts).toEqual([{}]);
  });

  it("has nothing left to send when the old page's change arrived first", async () => {
    const store = memStore();
    await leave(store);
    const { t, puts } = fakeServer({ [W]: "0.4", "k9w.theme": "nord" });
    await startPrefsSync({ transport: t, store });
    expect(puts).toEqual([]);
    expect(store.m.has(PENDING_KEY)).toBe(false);
  });

  it("lets the server win once the moment has passed, and for another account", async () => {
    const store = memStore();
    await leave(store);
    vi.advanceTimersByTime(PENDING_MS + 1);
    await startPrefsSync({ transport: fakeServer({ [W]: "0.2" }).t, store });
    expect(store.m.get(W)).toBe("0.2");

    await leave(store);
    await startPrefsSync({ transport: fakeServer({ [W]: "0.3" }).t, store, foreign: true });
    expect(store.m.get(W)).toBe("0.3");
    expect(store.m.has(PENDING_KEY)).toBe(false);
  });

  it("forgets the note once the change is saved, and ignores a broken one", async () => {
    const store = memStore();
    const { t, puts } = fakeServer({ [W]: "0.2" });
    await startPrefsSync({ transport: t, store });
    store.setItem(W, "0.4");
    prefChanged();
    expect(JSON.parse(store.m.get(PENDING_KEY)!)).toMatchObject({ keys: [W] });
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS);
    expect(puts).toHaveLength(1);
    expect(store.m.has(PENDING_KEY)).toBe(false);

    for (const bad of ["{", "null", '{"at":"x","keys":[]}', `{"at":${Date.now()},"keys":"${W}"}`]) {
      store.setItem(PENDING_KEY, bad);
      store.setItem(W, "0.9");
      await startPrefsSync({ transport: fakeServer({ [W]: "0.2" }).t, store });
      expect(store.m.get(W)).toBe("0.2");
    }
  });
});

describe("the browser's storage", () => {
  afterEach(() => {
    stopPrefsSync();
    vi.unstubAllGlobals();
    delete (globalThis as { localStorage?: unknown }).localStorage;
  });

  it("uses localStorage when no store is given", async () => {
    const store = memStore({ "k9w.theme": "nord" });
    vi.stubGlobal("localStorage", store);
    const { t } = fakeServer({ "k9w.theme": "dracula" });
    await startPrefsSync({ transport: t });
    expect(store.m.get("k9w.theme")).toBe("dracula");
  });

  it("works without storage: none at all, or blocked", async () => {
    vi.stubGlobal("localStorage", undefined);
    delete (globalThis as { localStorage?: unknown }).localStorage;
    const a = fakeServer({ "k9w.theme": "dracula" });
    await startPrefsSync({ transport: a.t });
    expect(a.puts).toEqual([{}]); // nothing here: the empty document is what this browser has
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      get() {
        throw new Error("SecurityError");
      },
    });
    const b = fakeServer(null);
    await startPrefsSync({ transport: b.t });
    expect(b.puts).toEqual([{}]);
    expect(collect(undefined)).toEqual({});
    expect(() => applyAll({ "k9w.theme": "x" }, undefined)).not.toThrow();
  });

  it("skips flushing if sign-out happens while onPrefsApplied listeners run", async () => {
    const { onPrefsApplied } = await import("./prefsBus");
    const store = memStore({ "k9w.theme": "nord" });
    const a = fakeServer({ "k9w.theme": "dracula" });
    let off!: () => void;
    off = onPrefsApplied(() => {
      off();
      stopPrefsSync();
    });
    // Server has dracula, local changes while GET is in flight so startPrefsSync wants to flush
    let resolveGet!: () => void;
    const t: PrefsTransport = {
      get: async () => {
        await new Promise<void>((r) => (resolveGet = r));
        return { prefs: { "k9w.theme": "dracula" }, saved: true };
      },
      put: a.t.put,
    };
    const p = startPrefsSync({ transport: t, store });
    store.setItem("k9w.theme", "solarized-light");
    resolveGet();
    await p;
    expect(a.puts).toEqual([]);
  });
});

describe("a change made while a save is in flight", () => {
  it("stays pending until it is sent too", async () => {
    const store = memStore({ "k9w.theme": "a" });
    const puts: PrefMap[] = [];
    let release!: () => void;
    const t: PrefsTransport = {
      get: async () => ({ prefs: { "k9w.theme": "a" }, saved: true }),
      put: (p) => (puts.push({ ...p }), new Promise<void>((r) => (release = r))),
    };
    await startPrefsSync({ transport: t, store });
    store.setItem("k9w.theme", "b");
    prefChanged();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS);
    expect(puts).toHaveLength(1);
    store.setItem("k9w.theme", "c");
    prefChanged();
    release();
    await vi.advanceTimersByTimeAsync(0);
    expect(store.m.get(PENDING_KEY)).toContain("k9w.theme");
  });
});
