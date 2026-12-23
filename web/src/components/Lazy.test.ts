// Mounts the lazy wrappers (src/test/renderer.ts): while a chunk is on its way and when it
// cannot be fetched, the keys keep working and nothing is left empty.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ErrorBoundary } from "solid-js";
import { createComponent, createElement, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "../views/env";
import { chunkText } from "./ChunkFailed";
import { lazyDialog, lazyOverlay, lazyView } from "./Lazy";

vi.mock("./Frame", () => ({
  Frame: (p: { title: unknown; children: unknown }) => (void p.title, p.children),
  Banner: (p: { level: unknown; children: unknown }) => (void p.level, p.children),
}));

type Props = { name: string; onClose: () => void };
const Part = (p: Props) => `content of ${p.name}`;

const keys = new Set<(e: unknown) => void>();
/** The window listeners: the key hold of a loading dialog. */
const held = new Set<(e: unknown) => void>();
const press = (key: string) => {
  const e = { key, defaultPrevented: false, preventDefault: vi.fn(), stopImmediatePropagation: vi.fn() };
  [...held, ...keys].forEach((f) => f(e));
  return e;
};
const find = (n: Node, pred: (n: Node) => boolean): Node | undefined => (pred(n) ? n : n.kids.map((k) => find(k, pred)).find(Boolean));
const flush = () => new Promise((r) => setTimeout(r, 0));

beforeEach(() => {
  keys.clear();
  held.clear();
  vi.stubGlobal("document", {
    activeElement: null,
    querySelector: () => null,
    querySelectorAll: () => [],
    addEventListener: (t: string, f: (e: unknown) => void) => t === "keydown" && keys.add(f),
    removeEventListener: (t: string, f: (e: unknown) => void) => t === "keydown" && keys.delete(f),
  });
  // The key hold of a loading dialog listens on the window.
  vi.stubGlobal("window", {
    addEventListener: (t: string, f: (e: unknown) => void) => t === "keydown" && held.add(f),
    removeEventListener: (t: string, f: (e: unknown) => void) => t === "keydown" && held.delete(f),
  });
});
afterEach(() => vi.unstubAllGlobals());

/** A loader the test resolves or rejects. */
function deferred() {
  let resolve!: () => void;
  let reject!: () => void;
  const load = vi.fn(
    () =>
      new Promise<{ default: typeof Part }>((ok, fail) => {
        resolve = () => ok({ default: Part });
        reject = () => fail(new TypeError("Failed to fetch dynamically imported module"));
      }),
  );
  return { load, resolve: () => resolve(), reject: () => reject() };
}

function mount(view: (p: Props) => unknown, props: Props) {
  let handle: ViewHandle | null = null;
  const back = vi.fn();
  const env = { setView: (v: ViewHandle | null) => (handle = v), back } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(view as any, props);
        },
      }) as any,
    root,
  );
  const escape = () => handle!.act({ action: "escape" } as never, {} as KeyboardEvent);
  return { root, back, dispose, escape, handle: () => handle };
}

describe("lazyView", () => {
  it("lets Esc go back while loading, then shows the view", async () => {
    const d = deferred();
    const onClose = vi.fn();
    const t = mount(lazyView(d.load, "Admin", "the admin console"), { name: "admin", onClose });
    expect(textOf(t.root)).toContain("Loading…");
    expect(t.handle()?.ctxs).toEqual(["global", "ended"]);
    t.escape();
    expect(t.back).toHaveBeenCalledTimes(1);
    d.resolve();
    await flush();
    expect(textOf(t.root)).toBe("content of admin");
    t.dispose();
  });

  it("takes the place of the previous view's keys while loading, and drops all but Esc", () => {
    const d = deferred();
    const t = mount(lazyView(d.load, "Bookmarks", "the bookmarks"), { name: "bm", onClose() {} });
    // Whatever was registered before is replaced: no table context is left to act on a row.
    expect(t.handle()?.ctxs).toEqual(["global", "ended"]);
    for (const action of ["down", "select", "delete"]) t.handle()!.act({ action } as never, {} as KeyboardEvent);
    // Enter is bound to "escape" in this context: it must not leave the view.
    t.handle()!.act({ action: "escape" } as never, { key: "Enter" } as KeyboardEvent);
    expect(t.back).not.toHaveBeenCalled();
    t.handle()!.act({ action: "escape" } as never, { key: "Escape" } as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("fetches the chunk once, and shows it at once the next time", async () => {
    const d = deferred();
    const View = lazyView(d.load, "Admin", "the admin console");
    const first = mount(View, { name: "one", onClose() {} });
    d.resolve();
    await flush();
    first.dispose();
    const second = mount(View, { name: "two", onClose() {} });
    expect(textOf(second.root)).toBe("content of two");
    expect(d.load).toHaveBeenCalledTimes(1);
    second.dispose();
  });

  it("says that the chunk cannot be loaded, offers a reload, and Esc leaves", async () => {
    const d = deferred();
    const t = mount(lazyView(d.load, "Admin", "the admin console"), { name: "admin", onClose() {} });
    d.reject();
    await flush();
    expect(textOf(t.root)).toContain(chunkText("the admin console"));
    expect(findAll(t.root, "button").map(textOf)).toEqual(["reload"]);
    t.escape();
    expect(t.back).toHaveBeenCalled();
    t.dispose();
  });
});

describe("lazyDialog", () => {
  const dialog = (d: ReturnType<typeof deferred>) => lazyDialog(d.load, "the theme picker", (p) => p.onClose());

  it("dims the page, takes the app's keys and closes on Esc while loading", () => {
    const d = deferred();
    const onClose = vi.fn();
    const t = mount(dialog(d), { name: "themes", onClose });
    const backdrop = find(t.root, (n) => n.props["data-modal"] !== undefined)!;
    expect(backdrop.props.class).toContain("menu-backdrop");
    press("j");
    expect(onClose).not.toHaveBeenCalled();
    expect(press("Escape").preventDefault).toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledTimes(1);
    t.dispose();
    expect(held.size).toBe(0);
  });

  it("closes on a click outside while loading", () => {
    const onClose = vi.fn();
    const t = mount(dialog(deferred()), { name: "themes", onClose });
    const backdrop = find(t.root, (n) => n.props["data-modal"] !== undefined)!;
    backdrop.props.onMouseDown({ target: {}, currentTarget: backdrop, preventDefault() {} });
    expect(onClose).not.toHaveBeenCalled();
    backdrop.props.onMouseDown({ target: backdrop, currentTarget: backdrop, preventDefault() {} });
    expect(onClose).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("leaves the keys to the app when the app handles the dialog's keys, and shows the dialog", async () => {
    const d = deferred();
    const onClose = vi.fn();
    const t = mount(lazyDialog(d.load, "the help", (p: Props) => p.onClose(), true), { name: "help", onClose });
    const backdrop = find(t.root, (n) => String(n.props.class).includes("menu-backdrop"))!;
    // Not held, and no [data-modal]: App.tsx would leave the keys of a modal alone.
    expect(held.size).toBe(0);
    expect(backdrop.props["data-modal"]).toBeUndefined();
    expect(backdrop.props.tabindex).toBe("-1");
    backdrop.props.onMouseDown({ target: backdrop, currentTarget: backdrop, preventDefault() {} });
    expect(onClose).toHaveBeenCalledTimes(1);
    d.resolve();
    await flush();
    expect(textOf(t.root)).toBe("content of help");
    t.dispose();
  });

  it("replaces the backdrop with the dialog and drops its key listener", async () => {
    const d = deferred();
    const onClose = vi.fn();
    const t = mount(dialog(d), { name: "themes", onClose });
    expect(held.size).toBe(1);
    d.resolve();
    // The keys stay held until the dialog has the focus (here it never takes it).
    await vi.waitFor(() => expect(held.size).toBe(0), { timeout: 3000 });
    expect(textOf(t.root)).toBe("content of themes");
    expect(find(t.root, (n) => n.props["data-modal"] !== undefined)).toBeUndefined();
    t.dispose();
  });

  it("shows the reload dialog when the chunk cannot be loaded, and closes it", async () => {
    const d = deferred();
    const onClose = vi.fn();
    const t = mount(dialog(d), { name: "themes", onClose });
    d.reject();
    await flush();
    expect(held.size).toBe(0);
    expect(textOf(t.root)).toContain(chunkText("the theme picker"));
    const close = findAll(t.root, "button").find((b) => textOf(b).includes("Close"))!;
    close.props.onClick();
    expect(onClose).toHaveBeenCalled();
    t.dispose();
  });

  it("lazyOverlay rethrows when no failed fallback is supplied", async () => {
    const d = deferred();
    const Overlay = lazyOverlay(
      d.load,
      (p) => p.onClose(),
      () => createElement("span") as unknown as import("solid-js").JSX.Element,
    );
    const root = createNode("root");
    let caught: unknown;
    const dispose = render(
      () =>
        createComponent(ErrorBoundary as any, {
          fallback: (err: unknown) => {
            caught = err;
            return createElement("div");
          },
          get children() {
            return createComponent(Overlay as any, { name: "x", onClose() {} });
          },
        }) as any,
      root,
    );
    d.reject();
    await flush();
    expect(caught).toBeInstanceOf(Error);
    expect(held.size).toBe(0);
    dispose();
  });
});
