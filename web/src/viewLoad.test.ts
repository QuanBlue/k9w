import { createRoot, createSignal } from "solid-js";
import { describe, expect, it } from "vitest";
import { LoadCounter, restoreScrolls, retainable, snapshotScreen, spinnerAt, SPINNER, trackViewLoading, viewsLoading } from "./viewLoad";

describe("spinner", () => {
  it("turns through the frames and wraps", () => {
    expect(spinnerAt(0)).toBe(SPINNER[0]);
    expect(spinnerAt(80)).toBe(SPINNER[1]);
    expect(spinnerAt(80 * SPINNER.length)).toBe(SPINNER[0]);
    expect(spinnerAt(-5)).toBe(SPINNER[0]);
  });
});

describe("load counter", () => {
  it("counts each view once and reports changes", () => {
    const c = new LoadCounter();
    const a = Symbol("a");
    const b = Symbol("b");
    expect(c.set(a, true)).toBe(true);
    expect(c.set(a, true)).toBe(false);
    expect(c.set(b, true)).toBe(true);
    expect(c.count).toBe(2);
    expect(c.set(a, false)).toBe(true);
    expect(c.set(a, false)).toBe(false);
    expect(c.count).toBe(1);
  });
  it("keeps the old screen only for views that can be copied", () => {
    expect(retainable("list")).toBe(true);
    expect(retainable("text")).toBe(true);
    expect(retainable("shell")).toBe(false);
    expect(retainable("logs")).toBe(false);
    expect(retainable("loading")).toBe(false);
    expect(retainable(undefined)).toBe(false);
  });
  it("never keeps a screen that may show a Secret's values", () => {
    expect(retainable("text", "decode")).toBe(false);
    expect(retainable("edit", "edit")).toBe(false);
    expect(retainable("text", "values")).toBe(false);
    expect(retainable("text", "yaml")).toBe(true);
  });
});

describe("trackViewLoading", () => {
  it("counts the views loading, once each, and forgets a view that goes while loading", () => {
    const [a, setA] = createSignal(false);
    const [b, setB] = createSignal(true);
    let disposeA!: () => void;
    let disposeB!: () => void;
    createRoot((d) => {
      disposeA = d;
      trackViewLoading(a);
    });
    createRoot((d) => {
      disposeB = d;
      trackViewLoading(b);
    });
    expect(viewsLoading()).toBe(1);
    setA(true);
    expect(viewsLoading()).toBe(2);
    setB(false);
    expect(viewsLoading()).toBe(1);
    // gone while still loading: its load no longer counts
    disposeA();
    expect(viewsLoading()).toBe(0);
    // gone when not loading: nothing changes
    disposeB();
    expect(viewsLoading()).toBe(0);
  });
});

/** A small element tree: just what snapshotScreen and restoreScrolls use. */
class El {
  attrs = new Map<string, string>();
  scrollTop = 0;
  scrollLeft = 0;
  constructor(
    public tag: string,
    attrs: Record<string, string> = {},
    public kids: El[] = [],
  ) {
    for (const [k, v] of Object.entries(attrs)) this.attrs.set(k, v);
  }
  get children() {
    return this.kids;
  }
  cloneNode(): El {
    const c = new El(this.tag, Object.fromEntries(this.attrs), this.kids.map((k) => k.cloneNode()));
    return c;
  }
  removeAttribute(k: string) {
    this.attrs.delete(k);
  }
  setAttribute(k: string, v: string) {
    this.attrs.set(k, v);
  }
  all(): El[] {
    return this.kids.flatMap((k) => [k, ...k.all()]);
  }
  querySelectorAll(sel: string): El[] {
    if (sel === "*") return this.all();
    if (sel === "[id]") return this.all().filter((e) => e.attrs.has("id"));
    const tags = ["a", "button", "input", "textarea", "select"];
    return this.all().filter((e) => e.attrs.has("tabindex") || tags.includes(e.tag));
  }
}

describe("snapshotScreen", () => {
  it("copies the screen without ids, focus or clicks, skips what it is told, and keeps the scroll offsets", () => {
    const btn = new El("button", { autofocus: "" });
    const list = new El("div", { id: "list", tabindex: "0" }, [new El("span", { id: "row" }), btn]);
    list.scrollTop = 40;
    const pane = new El("section", { id: "pane" }, [list]);
    const skipMe = new El("aside", { "data-skip": "1" });
    const side = new El("nav", {}, [new El("p")]);
    side.scrollLeft = 7;
    const host = new El("main", {}, [pane, skipMe, side]);

    const snap = snapshotScreen(host as unknown as Element, (e) => (e as unknown as El).attrs.has("data-skip"))!;
    expect(snap).not.toBeNull();
    const [p, s] = snap.nodes as unknown as El[];
    expect(snap.nodes).toHaveLength(2);
    expect(p!.attrs.has("id")).toBe(false);
    const [l] = p!.kids;
    expect(l!.attrs.has("id")).toBe(false);
    expect(l!.attrs.get("tabindex")).toBe("-1");
    expect(l!.kids[0]!.attrs.has("id")).toBe(false);
    expect(l!.kids[1]!.attrs.get("tabindex")).toBe("-1");
    expect(l!.kids[1]!.attrs.has("autofocus")).toBe(false);
    // the live screen is untouched
    expect(list.attrs.get("id")).toBe("list");
    expect(btn.attrs.has("autofocus")).toBe(true);
    // pane = 0, list = 1, span = 2, button = 3; nav = 4, p = 5
    expect(snap.scrolls).toEqual([
      [1, 40, 0],
      [4, 0, 7],
    ]);
    expect(s!.tag).toBe("nav");

    restoreScrolls(snap.nodes, [...snap.scrolls, [99, 1, 1]]);
    expect(l!.scrollTop).toBe(40);
    expect(s!.scrollLeft).toBe(7);
  });

  it("has nothing to keep when every child is skipped or there is none", () => {
    expect(snapshotScreen(new El("main") as unknown as Element, () => false)).toBeNull();
    expect(snapshotScreen(new El("main", {}, [new El("div")]) as unknown as Element, () => true)).toBeNull();
  });
});
