import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import { applyAll, collect, DEBOUNCE_MS, startPrefsSync, stopPrefsSync, type PrefMap, type PrefsTransport } from "./prefs";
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
});
