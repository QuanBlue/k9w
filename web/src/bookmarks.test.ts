import { describe, expect, it, vi } from "vitest";
import {
  addBookmark,
  BOOKMARK_COLS,
  bookmarkRows,
  cleanName,
  defaultName,
  describeRoute,
  loadBookmarks,
  MAX_BOOKMARKS,
  parseStore,
  removeBookmark,
  renameBookmark,
  routeOf,
  rowChanges,
  saveBookmarks,
  storageKey,
  type Bookmark,
} from "./bookmarks";
import { parseCommand } from "./command";
import { crumbsFor } from "./crumbs";
import { bindingsFor } from "./keys";
import { FALLBACK, Registry } from "./resources";
import { formatRoute } from "./router";
import { createTableModel } from "./table/model";

function memory(initial: Record<string, string> = {}) {
  const data = new Map(Object.entries(initial));
  return { data, getItem: (k: string) => data.get(k) ?? null, setItem: (k: string, v: string) => void data.set(k, v) };
}
const path = formatRoute({ cluster: "lab", ns: "_all", resource: "pods", filter: "-l app=web,tier!=db", sort: "-AGE" });
const ok = (c: ReturnType<typeof addBookmark>): Bookmark[] => {
  if ("error" in c) throw new Error(c.error);
  return c.list;
};
let n = 0;
const id = () => `id${++n}`;

describe("bookmark store", () => {
  it("keeps one list per base path, and reads it back", () => {
    const store = memory();
    const list = ok(addBookmark([], " web pods ", path, id));
    expect(saveBookmarks(list, store, "/a/k9w")).toBe(true);
    expect([...store.data.keys()]).toEqual(["k9w.bookmarks:/a/k9w"]);
    expect(loadBookmarks(store, "/a/k9w")).toEqual([{ id: list[0]!.id, name: "web pods", path }]);
    expect(loadBookmarks(store, "")).toEqual([]);
    expect(storageKey("")).toBe("k9w.bookmarks:/");
  });

  it("says when the browser cannot keep them", () => {
    const full = { getItem: () => null, setItem: () => void (() => { throw new Error("quota"); })() };
    expect(saveBookmarks([], full, "")).toBe(false);
    expect(saveBookmarks([], null, "")).toBe(false);
    expect(
      loadBookmarks(
        {
          getItem: () => {
            throw new Error("denied");
          },
          setItem: () => {},
        },
        "",
      ),
    ).toEqual([]);
  });

  it.each([null, "", "x", "[]", "{}", '{"v":2,"items":[]}', '{"v":1,"items":5}'])("reads %j as no bookmarks", (raw) => {
    expect(parseStore(raw)).toEqual([]);
  });

  it("leaves out what is not a bookmark of a k9w view", () => {
    const good = { id: "1", name: "a", path: "/ns/default/pods" };
    const items = [
      good,
      null,
      { id: "2", name: "", path: "/ns/a/pods" },
      { id: "3", name: "x", path: "https://example.test/ns/a/pods" },
      { id: "4", name: "x", path: "//example.test/ns/a/pods?x" },
      { id: "5", name: "x", path: "/ns/a/pods?unknown=1" },
      { id: "6", name: "x", path: "javascript:alert(1)" },
      { id: "1", name: "same id", path: "/ns/a/pods" },
      { id: "7", name: "same path", path: "/ns/default/pods" },
      { id: "8", name: "x".repeat(81), path: "/ns/b/pods" },
      { id: "9", name: "b", path: "/ns/b/pods", extra: "dropped" },
    ];
    expect(parseStore(JSON.stringify({ v: 1, items }))).toEqual([good, { id: "9", name: "b", path: "/ns/b/pods" }]);
  });

  it("holds at most 100", () => {
    let list: Bookmark[] = [];
    for (let i = 0; i < MAX_BOOKMARKS; i++) list = ok(addBookmark(list, `b${i}`, `/ns/n${i}/pods`, id));
    expect(addBookmark(list, "more", "/ns/other/pods")).toEqual({ error: expect.stringContaining("100 bookmarks") });
    // One that is there already can still be renamed.
    expect(ok(addBookmark(list, "again", "/ns/n3/pods"))[3]!.name).toBe("again");
    const stored = [...list, { id: "z", name: "z", path: "/ns/z/pods" }];
    expect(parseStore(JSON.stringify({ v: 1, items: stored }))).toHaveLength(MAX_BOOKMARKS);
  });

  it("lists an address once, renames and removes", () => {
    let list = ok(addBookmark([], "one", path, id));
    list = ok(addBookmark(list, "two", path, id));
    expect(list).toHaveLength(1);
    expect(list[0]!.name).toBe("two");
    list = ok(renameBookmark(list, list[0]!.id, "three"));
    expect(list[0]!.name).toBe("three");
    expect(renameBookmark(list, "nope", "x")).toHaveProperty("error");
    expect(renameBookmark(list, list[0]!.id, "  ")).toHaveProperty("error");
    expect(removeBookmark(list, list[0]!.id)).toEqual([]);
    expect(addBookmark([], "x", "/nowhere")).toHaveProperty("error");
  });

  it("refuses names with control characters", () => {
    expect(cleanName("a\u0000b")).toBeNull();
    expect(cleanName("a\nb")).toBeNull();
    expect(cleanName(" it's /-l a=b ")).toBe("it's /-l a=b");
  });
});

describe("what a bookmark shows", () => {
  it("is a deep link the router reads", () => {
    expect(routeOf(path)).toEqual({ cluster: "lab", ns: "_all", resource: "pods", filter: "-l app=web,tier!=db", sort: "-AGE" });
    expect(bookmarkRows([{ id: "1", name: "w", path }])[0]!.cells).toEqual(["w", "lab", "all", "pods", "-l app=web,tier!=db", "AGE desc"]);
    expect(bookmarkRows([{ id: "2", name: "d", path: "/ns/a/deployments/web/pods" }])[0]!.cells).toEqual(["d", "default", "a", "deployments/web/pods", "", ""]);
  });

  it("gets a name to start from", () => {
    expect(defaultName(routeOf(path)!)).toBe("pods all /-l app=web,tier!=db @lab");
    expect(defaultName({ ns: "_", resource: "nodes" })).toBe("nodes");
    expect(defaultName({ ns: "a", resource: "pods", filter: "x".repeat(200) }).length).toBeLessThanOrEqual(80);
  });
});

describe("the list on screen", () => {
  const marks = [
    { id: "1", name: "b", path: "/ns/a/pods" },
    { id: "2", name: "c", path: "/ns/b/pods" },
  ];

  it("gets only what changed", () => {
    const before = bookmarkRows(marks);
    const after = bookmarkRows([{ ...marks[0]!, name: "z" }, { id: "3", name: "a", path: "/ns/c/pods" }]);
    const ch = rowChanges(before, after);
    expect(ch.add.map((r) => r.uid)).toEqual(["3"]);
    expect(ch.upd.map((r) => r.uid)).toEqual(["1"]);
    expect(ch.del).toEqual(["2"]);
    expect(rowChanges(before, bookmarkRows(marks))).toEqual({ add: [], upd: [], del: [] });
  });

  it("updates a row that is shown already when it is renamed", () => {
    const m = createTableModel();
    m.apply({ id: "", t: "cols", cols: BOOKMARK_COLS });
    const before = bookmarkRows(marks);
    m.apply({ id: "", t: "rows", rows: before });
    const row = m.row("1"); // what a row on screen holds on to
    expect(m.keys()).toEqual(["1", "2"]);
    m.apply({ id: "", t: "diff", ...rowChanges(before, bookmarkRows([{ ...marks[0]!, name: "z" }, marks[1]!])) });
    expect(row()!.cells[0]).toBe("z");
    expect(m.keys()).toEqual(["2", "1"]);
    m.dispose();
  });
});

describe("bookmarks in the app", () => {
  const reg = new Registry(FALLBACK);
  it("opens with :bm", () => {
    for (const w of ["bm", "bookmarks", "bookmark", "BM"]) expect(parseCommand(w, reg)).toEqual({ kind: "bookmarks" });
    expect(parseCommand("bm x", reg)).toMatchObject({ kind: "error" });
  });
  it("has shift-b on resource lists only, and its keys on the list", () => {
    expect(bindingsFor(["res"]).find((b) => b.action === "bookmark")!.keys).toEqual(["B"]);
    expect(bindingsFor(["text", "logs"]).some((b) => b.action === "bookmark")).toBe(false);
    expect(bindingsFor(["bookmarks"]).map((b) => b.action)).toEqual(["bookmarkRename", "bookmarkDelete"]);
  });
  it("reads as bookmarks in the breadcrumbs", () => {
    const crumbs = crumbsFor({ route: { ns: "a", resource: "pods" }, stack: ["/ns/_/k9w-bookmarks"] });
    expect(crumbs.map((c) => c.label)).toEqual(["bookmarks", "pods"]);
  });

  it("covers browserStore, default id, ascending sort, empty name, and invalid bookmark path", () => {
    // browserStore when localStorage is undefined (default in node)
    expect(loadBookmarks()).toEqual([]);
    expect(saveBookmarks([])).toBe(false);
    // browserStore when localStorage throws
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {
        throw new Error("denied");
      },
    });
    expect(loadBookmarks()).toEqual([]);
    expect(saveBookmarks([])).toBe(false);
    // browserStore getter throwing
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      get() {
        throw new Error("blocked");
      },
    });
    expect(loadBookmarks()).toEqual([]);
    vi.unstubAllGlobals();

    const added = addBookmark([], "My pods", "/ns/default/pods");
    expect("list" in added && added.list[0]!.id.length).toBeGreaterThan(0);
    expect(addBookmark([], "   ", "/ns/default/pods")).toHaveProperty("error");
    expect(describeRoute({ ns: "default", resource: "pods", sort: "NAME" }).sort).toBe("NAME");
    expect(bookmarkRows([{ id: "bad", name: "bad", path: "/not-a-route" }])).toEqual([]);
  });
});
