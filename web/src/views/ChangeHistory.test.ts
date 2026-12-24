import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { adminRoute } from "../admin";
import { takeSettingFocus } from "../adminSettings";
import { ApiError } from "../api";
import type { ObjectHistory } from "../changes";
import type { Binding } from "../keys";
import type { ResourceInfo } from "../resources";
import type { Route } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { setUtcOverrideMode } from "../timezone";
import ChangeHistory from "./ChangeHistory";
import { EnvCtx, type Env, type ViewHandle } from "./env";

const h = vi.hoisted(() => ({
  getHistory: vi.fn(),
  restoreVersion: vi.fn(),
  tableKeys: vi.fn(() => false),
  frameProps: null as any,
  confirmProps: null as any,
}));

vi.mock("../changes", async (orig) => ({
  ...(await orig<typeof import("../changes")>()),
  getHistory: (...a: unknown[]) => h.getHistory(...a),
  restoreVersion: (...a: unknown[]) => h.restoreVersion(...a),
}));
vi.mock("../auth/stepup", () => ({ withStepUp: (fn: () => Promise<unknown>) => fn() }));
vi.mock("../components/Dialogs", () => ({
  ConfirmDialog: (props: any) => {
    h.confirmProps = props;
    return createNode("confirm");
  },
}));
vi.mock("./TableView", () => ({
  focusGrid: () => {},
  tableKeys: () => h.tableKeys(),
  TableFrame: (props: any) => {
    h.frameProps = props;
    const el = createNode("table-frame");
    return el;
  },
}));

const cm = { group: "", version: "v1", resource: "configmaps", kind: "ConfigMap", urlName: "configmaps", namespaced: true } as ResourceInfo;

const history: ObjectHistory = {
  recording: true,
  watch: "ok",
  restorable: true,
  current: { hash: "h2", yaml: "data:\n  mode: blue\n" },
  versions: [
    { id: "new", time: "2026-01-02T00:00:00Z", user: "", manager: "helm", changes: ["data.mode green→blue"], hash: "h2", yaml: "data:\n  mode: blue\n" },
    { id: "old", time: "2026-01-01T00:00:00Z", user: "", baseline: true, changes: [], hash: "h1", yaml: "data:\n  mode: green\n" },
  ],
};

function setup(features: Record<string, boolean> = { readOnly: false }) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const env = { me: { features }, setView: (v: ViewHandle) => (view = v), flash } as unknown as Env;
  const route: Route = { ns: "default", resource: "configmaps", name: "cm", view: "changes" };
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(ChangeHistory as any, { route, res: cm });
        },
      }) as any,
    createNode("root"),
  );
  const press = (action: string) => view!.act({ action } as Binding, {} as KeyboardEvent);
  return { flash, press, view: () => view!, dispose };
}

/** The text of a piece of JSX handed to a mocked component. */
function text(read: () => unknown): string {
  const root = createNode("msg");
  const dispose = render(read as () => any, root);
  const out = textOf(root);
  dispose();
  return out;
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getHistory.mockReset().mockResolvedValue(history);
  h.restoreVersion.mockReset().mockResolvedValue({});
  h.frameProps = null;
  h.confirmProps = null;
});
afterEach(() => {
  setUtcOverrideMode(false);
  vi.useRealTimers();
});

describe("ChangeHistory", () => {
  it("lists the versions and diffs the one under the cursor", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getHistory).toHaveBeenCalledWith("_/v1/configmaps/default/cm", { background: false, signal: expect.any(AbortSignal) });
    const m = h.frameProps.m;
    expect(m.selectedRow()?.name).toBe("new");
    expect(m.selectedRow()?.cells[1]).toBe("outside k9w (helm)");
    const diff = text(() => h.frameProps.foot);
    expect(diff).toContain("-  mode: green");
    expect(diff).toContain("+  mode: blue");
    // Refreshes in the background and keeps the cursor.
    m.selectKeyWhere((r: { name: string }) => r.name === "old");
    await vi.advanceTimersByTimeAsync(15_000);
    expect(h.getHistory).toHaveBeenLastCalledWith("_/v1/configmaps/default/cm", { background: true, signal: expect.any(AbortSignal) });
    expect(m.selectedRow()?.name).toBe("old");
    expect(text(() => h.frameProps.foot)).toContain("the object at");
    t.press("select");
    t.press("sortName");
    expect(t.flash).toHaveBeenLastCalledWith("sorted by TIME ascending");
    t.dispose();
  });

  it("restores after showing what changes", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    // The newest is what the object is.
    t.press("restore");
    expect(h.confirmProps).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith("the object already is as in this version", "warn");

    h.frameProps.m.selectKeyWhere((r: { name: string }) => r.name === "old");
    t.press("restore");
    expect(h.confirmProps.title).toBe("Restore");
    const msg = text(() => h.confirmProps.message);
    expect(msg).toContain("ConfigMap default/cm");
    expect(msg).toContain("-  mode: blue");
    expect(msg).toContain("+  mode: green");
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.restoreVersion).toHaveBeenCalledWith("_/v1/configmaps/default/cm", "old", "h2");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("restored ConfigMap default/cm"), "ok");

    h.restoreVersion.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "ConfigMap cm changed since you looked; nothing was written, try again"));
    t.press("restore");
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("try again"), "err");
    t.dispose();
  });

  it("offers no restore when it cannot, and says why nothing is recorded", async () => {
    const ro = setup({ readOnly: true });
    await vi.advanceTimersByTimeAsync(10);
    ro.press("restore");
    expect(ro.flash).toHaveBeenLastCalledWith(expect.stringContaining("read-only"), "err");
    ro.dispose();

    h.getHistory.mockResolvedValue({ ...history, restorable: false });
    const no = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(no.view().hidden).toContain("restore");
    no.press("restore");
    expect(no.flash).toHaveBeenLastCalledWith(expect.stringContaining("cannot be restored"), "warn");
    no.dispose();

    h.getHistory.mockResolvedValue({ recording: false, reason: "remote", restorable: false, versions: [] });
    const remote = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(text(() => h.frameProps.bar)).toContain("k9w runs in");
    remote.dispose();

    h.getHistory.mockRejectedValue(new ApiError(403, "forbidden", "forbidden"));
    const denied = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the history of cm");
    denied.dispose();
  });
});

describe("ChangeHistory: the rest", () => {
  const ns = { ...cm, resource: "namespaces", kind: "Namespace", urlName: "namespaces", namespaced: false } as ResourceInfo;
  function mount(res: ResourceInfo, route: Route) {
    let view: ViewHandle | null = null;
    const flash = vi.fn();
    const env = { me: { features: { readOnly: false } }, setView: (v: ViewHandle) => (view = v), flash } as unknown as Env;
    const [r, setRoute] = createSignal(route);
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(ChangeHistory as any, {
              get route() {
                return r();
              },
              res,
            });
          },
        }) as any,
      createNode("root"),
    );
    const press = (action: string) => view!.act({ action } as Binding, {} as KeyboardEvent);
    return { flash, press, view: () => view!, dispose, setRoute };
  }

  it("a cluster-scoped object: no namespace in its path, scope and label; no note before the first read", async () => {
    h.getHistory.mockReturnValueOnce(new Promise(() => {}));
    const before = setup();
    expect(text(() => h.frameProps.bar)).toBe("");
    before.dispose();
    const t = mount(ns, { ns: "_", resource: "namespaces", name: "shop", view: "changes" });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getHistory).toHaveBeenCalledWith("_/v1/namespaces/_/shop", { background: false, signal: expect.any(AbortSignal) });
    expect(h.frameProps.scope).toBe("shop");
    expect(h.frameProps.label).toBe("Change history of shop");
    t.dispose();
  });

  it("a version too large to keep: said under the table, and r cannot restore it", async () => {
    h.getHistory.mockResolvedValue({ ...history, versions: [history.versions[0], { ...history.versions[1]!, yaml: undefined }] });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    h.frameProps.m.selectKeyWhere((r: { name: string }) => r.name === "old");
    expect(text(() => h.frameProps.foot)).toBe("this version was too large to keep");
    t.press("restore");
    expect(t.flash).toHaveBeenLastCalledWith("this version was too large to keep and cannot be restored", "warn");
    expect(h.confirmProps).toBeNull();
    t.dispose();
  });

  it("no versions: nothing under the table, r does nothing; the table's keys go first; sort both ways", async () => {
    h.getHistory.mockResolvedValue({ ...history, versions: [] });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(text(() => h.frameProps.foot)).toBe("");
    t.press("restore");
    expect(t.flash).not.toHaveBeenCalled();
    h.tableKeys.mockReturnValueOnce(true);
    t.press("restore");
    t.press("sortName");
    t.press("sortName");
    expect(t.flash.mock.calls.map((c) => c[0])).toEqual(["sorted by TIME ascending", "sorted by TIME descending"]);
    t.dispose();
  });

  it("a later read that fails keeps the table and says why; a read in flight is not started twice", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    // No row shown (a filter hides them all): the refresh does not pick one.
    h.frameProps.m.setFilter("nothing matches");
    expect(h.frameProps.m.selectedRow()).toBeUndefined();
    let resolve!: (v: unknown) => void;
    h.getHistory.mockReturnValueOnce(new Promise((r) => (resolve = r)));
    await vi.advanceTimersByTimeAsync(15_000);
    await vi.advanceTimersByTimeAsync(15_000); // still reading: skipped
    expect(h.getHistory).toHaveBeenCalledTimes(2);
    resolve(history);
    await vi.advanceTimersByTimeAsync(10);
    h.getHistory.mockRejectedValueOnce(new Error("offline"));
    await vi.advanceTimersByTimeAsync(15_000);
    expect(h.frameProps.error).toBe("cannot read the history of cm: offline");
    h.frameProps.m.setFilter("");
    expect(h.frameProps.m.total()).toBe(2);
    t.dispose();
  });

  it("drops the answer of a read for an object it no longer shows", async () => {
    let resolve!: (v: unknown) => void;
    let reject!: (e: unknown) => void;
    h.getHistory.mockReturnValueOnce(new Promise((r) => (resolve = r))).mockReturnValueOnce(new Promise((_, r) => (reject = r)));
    const t = mount(cm, { ns: "default", resource: "configmaps", name: "a", view: "changes" });
    t.setRoute({ ns: "default", resource: "configmaps", name: "b", view: "changes" });
    h.getHistory.mockResolvedValue({ ...history, versions: [history.versions[1]] });
    t.setRoute({ ns: "default", resource: "configmaps", name: "c", view: "changes" });
    await vi.advanceTimersByTimeAsync(10);
    resolve(history);
    reject(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.total()).toBe(1);
    expect(h.frameProps.m.selectedRow()?.name).toBe("old");
    expect(h.frameProps.error).toBeNull();
    t.dispose();
  });

  it("scrolls the diff on keys, toggles timezone, and offers the Security jump link to super-admins", async () => {
    const t = setup();
    // Toggling tz before data loads returns early cleanly
    setUtcOverrideMode(true);
    setUtcOverrideMode(false);
    await vi.advanceTimersByTimeAsync(10);

    // Mount bar and foot so interactive handlers run
    const barRoot = createNode("bar");
    const footRoot = createNode("foot");
    const dBar = render(() => h.frameProps.bar, barRoot);
    const dFoot = render(() => h.frameProps.foot, footRoot);

    const tzBtn = findAll(barRoot, "button").find((b) => String(b.props.class ?? "").includes("chg-tz"))!;
    const tzPd = vi.fn();
    tzBtn.props.onMouseDown({ preventDefault: tzPd });
    expect(tzPd).toHaveBeenCalledTimes(1);
    tzBtn.props.onClick();
    expect(h.frameProps.m.selectedRow()?.name).toBe("new");
    tzBtn.props.onClick();

    // Diff keyboard navigation (j/ArrowDown, k/ArrowUp, PageDown, PageUp, g/Home, G/End, Escape, other)
    const pre = findAll(footRoot, "pre")[0]!;
    const targetEl = { clientHeight: 100, scrollTop: 0, scrollHeight: 500 };
    const send = (key: string) => {
      const preventDefault = vi.fn();
      const stopPropagation = vi.fn();
      pre.props.onKeyDown({ key, currentTarget: targetEl, preventDefault, stopPropagation });
      return { preventDefault, stopPropagation };
    };
    expect(send("j").preventDefault).toHaveBeenCalled();
    send("k");
    expect(targetEl.scrollTop).toBe(0);
    send("j");
    expect(targetEl.scrollTop).toBe(36);
    send("ArrowUp");
    expect(targetEl.scrollTop).toBe(0);
    send("PageDown");
    expect(targetEl.scrollTop).toBe(85);
    send("PageUp");
    expect(targetEl.scrollTop).toBe(0);
    send("End");
    expect(targetEl.scrollTop).toBe(500);
    send("Home");
    expect(targetEl.scrollTop).toBe(0);
    expect(send("Escape").preventDefault).toHaveBeenCalled();
    expect(send("x").preventDefault).not.toHaveBeenCalled();

    dBar();
    dFoot();
    t.dispose();

    // Super-admin sees "Open Security ->" when reason is secrets_off (or disabled)
    h.getHistory.mockResolvedValueOnce({ recording: false, reason: "disabled", restorable: false, versions: [] });
    const navigate = vi.fn();
    let view: ViewHandle | null = null;
    const env = {
      me: { mode: "local", groups: ["k9w:super-admin"], features: { readOnly: false } },
      router: { navigate },
      setView: (v: ViewHandle) => (view = v),
      flash: vi.fn(),
    } as unknown as Env;
    const dAdmin = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(ChangeHistory as any, { route: { ns: "default", resource: "secrets", name: "sec", view: "changes" }, res: cm });
          },
        }) as any,
      createNode("root"),
    );
    await vi.advanceTimersByTimeAsync(10);
    void view;
    const adminBar = createNode("admin-bar");
    const dAdminBar = render(() => h.frameProps.bar, adminBar);
    const jump = findAll(adminBar, "button").find((b) => String(b.props.class ?? "").includes("banner-jump"))!;
    jump.props.onClick();
    expect(takeSettingFocus()).toMatch(/history/);
    expect(navigate).toHaveBeenCalledWith(adminRoute("security"));
    dAdminBar();
    dAdmin();
  });
});

describe("ChangeHistory: retry and hidden page", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("starts over on retry, skips the timer while a read runs, and pauses while the page is hidden", async () => {
    let hidden = false;
    const listeners: (() => void)[] = [];
    vi.stubGlobal("document", {
      get hidden() {
        return hidden;
      },
      visibilityState: "visible",
      activeElement: null,
      getElementById: () => null,
      querySelector: () => null,
      querySelectorAll: () => [],
      addEventListener: (type: string, f: () => void) => type === "visibilitychange" && listeners.push(f),
      removeEventListener: () => {},
    });
    const show = (v: boolean) => {
      hidden = !v;
      for (const f of listeners) f();
    };
    const read = h.getHistory;
    const signal = (i: number) => (read.mock.calls[i]!.at(-1) as { signal: AbortSignal }).signal;
    read.mockReturnValue(new Promise(() => {}));
    const t = setup();
    expect(read).toHaveBeenCalledTimes(1);
    // The refresh timer leaves a running read alone; retry replaces it.
    await vi.advanceTimersByTimeAsync(15_000);
    expect(read).toHaveBeenCalledTimes(1);
    read.mockReset().mockRejectedValueOnce(new Error("boom"));
    read.mockReturnValue(new Promise(() => {}));
    t.view().act({ action: "retry" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.problem.title).toContain("boom");
    expect(h.frameProps.retryKey).toBe(true);

    h.frameProps.onRetry();
    expect(h.frameProps.problem).toBeNull();
    expect(read).toHaveBeenCalledTimes(2);
    show(false);
    expect(signal(1).aborted).toBe(true);
    await vi.advanceTimersByTimeAsync(15_000);
    expect(read).toHaveBeenCalledTimes(2);
    t.dispose();

    read.mockReset().mockResolvedValue(history);
    hidden = false;
    listeners.length = 0;
    const u = setup();
    await vi.advanceTimersByTimeAsync(10);
    show(true);
    expect(read).toHaveBeenCalledTimes(2);
    u.dispose();
  });
});

describe("ChangeHistory: a retry while a read is out", () => {
  it("drops the answer of the read it replaced", async () => {
    vi.stubGlobal("document", { activeElement: null, hidden: false, visibilityState: "visible", getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
    const answers: ((v: unknown) => void)[] = [];
    h.getHistory.mockReset().mockImplementation(() => new Promise((r) => answers.push(r)));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    h.frameProps.onRetry();
    await vi.advanceTimersByTimeAsync(10);
    expect(answers).toHaveLength(2);
    answers[0]!({ recording: true, restorable: false, versions: [] });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.loading()).toBe(true);
    answers[1]!({ recording: true, restorable: false, versions: [] });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.loading()).toBe(false);
    t.dispose();
    vi.unstubAllGlobals();
  });
});

describe("ChangeHistory: a timezone change with nothing to select", () => {
  it("redraws the empty table without picking a row", async () => {
    vi.stubGlobal("document", { activeElement: null, hidden: false, visibilityState: "visible", getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
    h.getHistory.mockReset().mockResolvedValue({ recording: true, restorable: false, versions: [] });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    setUtcOverrideMode(true);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.total()).toBe(0);
    expect(h.frameProps.m.selectedRow()).toBeUndefined();
    t.dispose();
    setUtcOverrideMode(false);
    vi.unstubAllGlobals();
  });
});
