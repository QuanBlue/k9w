import { afterEach, describe, expect, it, vi } from "vitest";
import { loadBookmarks, saveBookmarks, setBookmarkOwner, storageKey } from "./bookmarks";
import { START_KEY } from "./startPage";
import { TIMEZONE_KEY } from "./timezone";
import { claimUser, clearUserState } from "./userState";

afterEach(() => vi.unstubAllGlobals());

function mem() {
  const m = new Map<string, string>();
  return {
    m,
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
  };
}

const mark = { id: "a", name: "pods", path: "/ns/default/pods" };

describe("browser state of an account", () => {
  it("drops the tab state at sign-out", () => {
    const s = mem();
    s.setItem("k9w.ai.conv", "c1");
    s.setItem("k9w.pulse", "{}");
    clearUserState(s);
    expect([...s.m.keys()]).toEqual([]);
  });

  it("drops the tab state when another account signs in, not when the same one returns", () => {
    const local = mem();
    const session = mem();
    // The answer says whether another account used the browser last (prefs.ts).
    expect(claimUser("ann", local, session, "")).toBe(false);
    session.setItem("k9w.ai.conv", "c1");
    expect(claimUser("ann", local, session, "")).toBe(false);
    expect(session.getItem("k9w.ai.conv")).toBe("c1");
    expect(claimUser("bob", local, session, "")).toBe(true);
    expect(session.getItem("k9w.ai.conv")).toBeNull();
    setBookmarkOwner("");
  });

  it("drops the start page and time zone of the previous account, not one's own", () => {
    const local = mem();
    const session = mem();
    claimUser("ann", local, session, "");
    local.setItem(START_KEY, "last");
    local.setItem(TIMEZONE_KEY, "Asia/Tokyo");
    claimUser("ann", local, session, "");
    expect(local.getItem(START_KEY)).toBe("last");
    claimUser("bob", local, session, "");
    expect(local.getItem(START_KEY)).toBeNull();
    expect(local.getItem(TIMEZONE_KEY)).toBeNull();
    setBookmarkOwner("");
  });

  it("keeps bookmarks per account, and the first one to sign in takes over the old shared list", () => {
    const s = mem();
    saveBookmarks([mark], s, "");
    setBookmarkOwner("ann");
    expect(loadBookmarks(s, "")).toEqual([mark]);
    expect(s.getItem(storageKey("", ""))).toBeNull();
    setBookmarkOwner("bob");
    expect(loadBookmarks(s, "")).toEqual([]);
    setBookmarkOwner("ann");
    expect(loadBookmarks(s, "")).toEqual([mark]);
    setBookmarkOwner("");
  });

  it("reads browser storage when window exists and tolerates disabled storage", () => {
    // window is undefined in node by default
    expect(() => claimUser("ann")).not.toThrow();
    expect(() => clearUserState()).not.toThrow();

    const local = mem();
    const session = mem();
    vi.stubGlobal("window", { localStorage: local, sessionStorage: session });
    claimUser("ann");
    expect(local.getItem("k9w.owner:/")).toBe("ann");
    session.setItem("k9w.pulse", "1");
    clearUserState();
    expect(session.getItem("k9w.pulse")).toBeNull();

    vi.stubGlobal("window", {
      get localStorage() {
        throw new Error("blocked");
      },
      get sessionStorage() {
        throw new Error("blocked");
      },
    });
    expect(() => claimUser("bob")).not.toThrow();
    expect(() => clearUserState()).not.toThrow();
    setBookmarkOwner("");
  });
});
