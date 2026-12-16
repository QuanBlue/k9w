import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Bookmark } from "../bookmarks";
import type { Binding } from "../keys";
import type { Route } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import BookmarksView, { BookmarkDialog } from "./BookmarksView";
import { EnvCtx, type Env, type ViewHandle } from "./env";

const h = vi.hoisted(() => ({
  bookmarks: [] as Bookmark[],
  saveOk: true,
  focusGrid: vi.fn(),
  tableKeys: vi.fn(),
  frameProps: null as any,
  confirmProps: null as any,
  modalCancel: null as (() => void) | null,
  discardDirty: null as (() => boolean) | null,
  discardCancel: null as (() => void) | null,
  storageListeners: new Set<(e: StorageEvent) => void>(),
}));

vi.mock("../test/renderer", async (orig) => {
  const real = await orig<typeof import("../test/renderer")>();
  return {
    ...real,
    createElement: (tag: string) => {
      const n = real.createElement(tag) as any;
      n.select = () => {};
      return n;
    },
  };
});

vi.mock("../bookmarks", async (orig) => {
  const real = await orig<typeof import("../bookmarks")>();
  return {
    ...real,
    loadBookmarks: () => h.bookmarks,
    saveBookmarks: (next: Bookmark[]) => {
      if (!h.saveOk) return false;
      h.bookmarks = next;
      return true;
    },
    storageKey: () => "k9w.bookmarks.test",
  };
});

vi.mock("../components/Dialogs", () => ({
  ConfirmDialog: (props: any) => {
    h.confirmProps = props;
    return [createNode("confirm", props.title), props.message];
  },
  Modal: (props: any) => {
    h.modalCancel = props.onCancel;
    return [createNode("modal", props.title), props.children, props.foot];
  },
  useDiscardGuard: (dirty: () => boolean, onDiscard: () => void) => {
    h.discardDirty = dirty;
    h.discardCancel = onDiscard;
    return {
      request: () => {
        if (!dirty()) onDiscard();
      },
      dialog: () => createNode("discard-dialog"),
    };
  },
}));

vi.mock("../components/Frame", () => ({
  Banner: (props: any) => [createNode("banner", props.level), props.children],
}));

vi.mock("../components/MenuBox", () => ({
  Hints: () => createNode("hints"),
}));

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...args: unknown[]) => h.tableKeys(...args),
  TableFrame: (props: any) => {
    h.frameProps = props;
    return [
      () => createNode("table-frame", `${props.title} ${props.extra ?? props.scope ?? ""}`),
      props.bar,
      () => (props.m?.total() === 0 && props.empty ? createNode("empty", `${props.empty.text} ${props.empty.hint ?? ""}`) : null),
    ];
  },
}));

function setupView(opts: { recalled?: { ns: string; name: string } } = {}) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const navigate = vi.fn();
  const rememberCursor = vi.fn();
  const recallCursor = vi.fn(() => opts.recalled);
  const env = {
    router: { navigate },
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash,
    back: vi.fn(),
    rememberCursor,
    recallCursor,
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(BookmarksView as any, {});
        },
      }) as any,
    root,
  );
  return { root, env, flash, navigate, rememberCursor, view: () => view!, dispose };
}

beforeEach(() => {
  h.bookmarks = [];
  h.saveOk = true;
  h.focusGrid.mockReset();
  h.tableKeys.mockReset();
  h.tableKeys.mockReturnValue(false);
  h.frameProps = null;
  h.confirmProps = null;
  h.modalCancel = null;
  h.storageListeners.clear();
  vi.stubGlobal("window", {
    addEventListener: (t: string, fn: (e: StorageEvent) => void) => t === "storage" && h.storageListeners.add(fn),
    removeEventListener: (t: string, fn: (e: StorageEvent) => void) => t === "storage" && h.storageListeners.delete(fn),
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("BookmarkDialog", () => {
  it("creates, validates, handles storage failure, cancels, and renames bookmarks", () => {
    const onDone = vi.fn();
    const route: Route = { ns: "prod", resource: "pods", filter: "api", sort: "NAME:asc" };
    const root = createNode("root");
    // Patch createNode? No, input.select() is called on mount; add select() to Node prototype via ref or stub?
    // Wait: renderer createNode has focus() but not select(). Let's check if mount calls input.select().
    const origDispose = render(() => createComponent(BookmarkDialog as any, { route, onDone }) as any, root);
    expect(textOf(root)).toContain("Bookmark");
    expect(textOf(root)).toContain("filter /api");
    expect(textOf(root)).toContain("sort NAME:asc");

    const input = findAll(root, "input")[0]!;
    const form = findAll(root, "form")[0]!;

    // Cancel when clean calls onDone()
    expect(h.discardDirty!()).toBe(false);
    h.modalCancel!();
    expect(onDone).toHaveBeenCalledWith();

    // Blank name does not submit
    input.props.onInput({ currentTarget: { value: "   " } });
    expect(h.discardDirty!()).toBe(true);
    form.props.onSubmit({ preventDefault() {} });
    expect(onDone).toHaveBeenCalledTimes(1);

    // Storage failure shows alert
    h.saveOk = false;
    input.props.onInput({ currentTarget: { value: "Prod Pods" } });
    form.props.onSubmit({ preventDefault() {} });
    expect(textOf(root)).toContain("does not let k9w keep bookmarks");

    // Too-long name error from addBookmark
    h.saveOk = true;
    input.props.onInput({ currentTarget: { value: "x".repeat(100) } });
    form.props.onSubmit({ preventDefault() {} });
    expect(textOf(root)).toContain("at most");

    // Valid creation
    input.props.onInput({ currentTarget: { value: "Prod Pods" } });
    form.props.onSubmit({ preventDefault() {} });
    expect(onDone).toHaveBeenLastCalledWith("bookmarked: Prod Pods (:bm lists them)");
    origDispose();

    // Re-opening on an already-bookmarked route offers rename
    const root2 = createNode("root");
    const dispose2 = render(() => createComponent(BookmarkDialog as any, { route, onDone }) as any, root2);
    expect(textOf(root2)).toContain("Rename bookmark");
    expect(textOf(root2)).toContain("This view is bookmarked already.");
    const input2 = findAll(root2, "input")[0]!;
    const form2 = findAll(root2, "form")[0]!;
    input2.props.onInput({ currentTarget: { value: "Prod Pods v2" } });
    form2.props.onSubmit({ preventDefault() {} });
    expect(onDone).toHaveBeenLastCalledWith("bookmark renamed: Prod Pods v2 (:bm lists them)");
    dispose2();
  });
});

describe("BookmarksView", () => {
  it("shows empty state via extra (not scope), responds to storage events, opens, renames, and deletes bookmarks", () => {
    const t = setupView();
    expect(h.frameProps.scope).toBeUndefined();
    expect(h.frameProps.extra).toContain("0/100 in this browser");
    expect(textOf(t.root)).toContain("No bookmarks yet");
    expect(h.focusGrid).toHaveBeenCalled();

    // Empty selection -> open/rename/delete do nothing
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "bookmarkRename" } as Binding, {} as KeyboardEvent);
    t.view().act({ action: "bookmarkDelete" } as Binding, {} as KeyboardEvent);
    expect(t.navigate).not.toHaveBeenCalled();

    // Unrelated storage key ignored
    for (const fn of h.storageListeners) fn({ key: "other" } as StorageEvent);
    expect(textOf(t.root)).toContain("No bookmarks yet");

    // Matching storage key loads bookmarks (diff path)
    h.bookmarks = [
      { id: "b1", name: "Web Pods", path: "/ns/default/pods" },
      { id: "b2", name: "Staging Deploys", path: "/c/stage/ns/app/deployments" },
    ];
    for (const fn of h.storageListeners) fn({ key: "k9w.bookmarks.test" } as StorageEvent);
    expect(textOf(t.root)).not.toContain("No bookmarks yet");

    // tableKeys handled -> short-circuit
    h.tableKeys.mockReturnValueOnce(true);
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(t.navigate).not.toHaveBeenCalled();

    // Open bookmark with explicit cluster prefix ("Staging Deploys" sorts first)
    h.frameProps.onActivate();
    expect(t.rememberCursor).toHaveBeenCalledWith("bookmarks", "", "b2");
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ cluster: "stage", ns: "app", resource: "deployments" }), { child: true });

    // Open bookmark without cluster prefix -> defaults to cluster: "default"
    h.frameProps.m.selectKeyWhere((r: any) => r.uid === "b1");
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ cluster: "default", ns: "default", resource: "pods" }), { child: true });

    // Rename dialog on b1 ("Web Pods"): too-long name error, storage failure, then success
    t.view().act({ action: "bookmarkRename" } as Binding, {} as KeyboardEvent);
    const input = findAll(t.root, "input")[0]!;
    const form = findAll(t.root, "form")[0]!;
    input.props.onInput({ currentTarget: { value: "x".repeat(100) } });
    form.props.onSubmit({ preventDefault() {} });
    expect(textOf(t.root)).toContain("at most");

    h.saveOk = false;
    input.props.onInput({ currentTarget: { value: "Web Renamed" } });
    form.props.onSubmit({ preventDefault() {} });
    expect(textOf(t.root)).toContain("does not let k9w keep bookmarks");

    h.saveOk = true;
    form.props.onSubmit({ preventDefault() {} });
    expect(t.flash).toHaveBeenLastCalledWith("bookmark renamed");

    // Delete dialog: cancel, storage failure, then success
    t.view().act({ action: "bookmarkDelete" } as Binding, {} as KeyboardEvent);
    expect(h.confirmProps?.title).toBe("Delete bookmark");
    h.confirmProps.onCancel();
    expect(h.bookmarks).toHaveLength(2);

    h.saveOk = false;
    t.view().act({ action: "bookmarkDelete" } as Binding, {} as KeyboardEvent);
    h.confirmProps.onConfirm();
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("does not let k9w keep bookmarks"), "err");

    h.saveOk = true;
    t.view().act({ action: "bookmarkDelete" } as Binding, {} as KeyboardEvent);
    h.confirmProps.onConfirm();
    expect(t.flash).toHaveBeenLastCalledWith("bookmark deleted");
    expect(h.bookmarks).toHaveLength(1);

    // Storage event with key === null reloads
    for (const fn of h.storageListeners) fn({ key: null } as StorageEvent);

    t.dispose();
    expect(h.storageListeners.size).toBe(0);
  });

  it("recalls cursor on initial mount", () => {
    h.bookmarks = [
      { id: "b1", name: "First", path: "/ns/default/pods" },
      { id: "b2", name: "Second", path: "/ns/default/services" },
    ];
    const t = setupView({ recalled: { ns: "", name: "b2" } });
    expect(h.frameProps.m.selectedKey()).toBe("b2");
    t.dispose();
  });
});
