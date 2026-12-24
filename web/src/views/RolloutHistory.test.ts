import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Binding } from "../keys";
import type { ResourceInfo } from "../resources";
import type { Route } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import type { Revision } from "../workload";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import RolloutHistory from "./RolloutHistory";

const h = vi.hoisted(() => ({
  getRollout: vi.fn(),
  undoRollout: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
  focusGrid: vi.fn(),
  tableKeys: vi.fn(),
  frameProps: null as any,
  confirmProps: null as any,
}));

vi.mock("../workload", async (orig) => ({
  ...(await orig<typeof import("../workload")>()),
  getRollout: (...args: unknown[]) => h.getRollout(...args),
  undoRollout: (...args: unknown[]) => h.undoRollout(...args),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

vi.mock("../components/Dialogs", () => ({
  ConfirmDialog: (props: any) => {
    h.confirmProps = props;
    return createNode("confirm");
  },
}));

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...args: unknown[]) => h.tableKeys(...args),
  TableFrame: (props: any) => {
    h.frameProps = props;
    return [createNode("table-frame", `${props.title} ${props.scope} ${props.label} ${props.error ?? ""}`), props.foot];
  },
}));

const deployRes = { group: "apps", version: "v1", resource: "deployments", kind: "Deployment", urlName: "deployments", namespaced: true } as ResourceInfo;

const revisions: Revision[] = [
  { revision: 3, name: "web-rev3", current: true, created: "2026-01-03T00:00:00Z", images: [{ name: "app", image: "nginx:1.25" }], changeCause: "bump nginx" },
  { revision: 2, name: "web-rev2", current: false, created: "2026-01-02T00:00:00Z", images: [{ name: "app", image: "nginx:1.24" }], changeCause: "" },
];

function setup(opts: { features?: Record<string, boolean> } = {}) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const env = {
    me: { features: opts.features ?? { write: true } },
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash,
    back: vi.fn(),
  } as unknown as Env;
  const route: Route = { ns: "default", resource: "deployments", name: "web", view: "history" };
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(RolloutHistory as any, { route, res: deployRes });
        },
      }) as any,
    root,
  );
  return { root, env, flash, view: () => view!, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getRollout.mockReset();
  h.undoRollout.mockReset();
  h.withStepUp.mockClear();
  h.focusGrid.mockReset();
  h.tableKeys.mockReset();
  h.tableKeys.mockReturnValue(false);
  h.frameProps = null;
  h.confirmProps = null;
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("RolloutHistory", () => {
  it("loads revisions, selects previous revision, shows details, sorts, and undoes", async () => {
    h.getRollout.mockResolvedValue({ revisions });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);

    expect(h.getRollout).toHaveBeenCalledWith("apps/v1/deployments/default/web", { background: false, signal: expect.any(AbortSignal) });
    // Default selection is newest non-current revision (2)
    expect(h.frameProps.m.selectedRow()?.name).toBe("2");
    expect(h.focusGrid).toHaveBeenCalled();

    // Refresh preserves selection
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.getRollout).toHaveBeenCalledTimes(2);
    expect(h.frameProps.m.selectedRow()?.name).toBe("2");

    // sortName flashes ascending and descending
    t.view().act({ action: "sortName" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("sorted by REVISION ascending");
    t.view().act({ action: "sortName" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("sorted by REVISION descending");

    // tableKeys handled -> short-circuit
    h.tableKeys.mockReturnValueOnce(true);
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenCalledTimes(2);

    // Persistent foot panel shows selected revision's full images, and both Enter and onActivate focus it
    expect(textOf(t.root)).toContain("revision 2 (web-rev2)");
    expect(textOf(t.root)).toContain("app: nginx:1.24");
    expect(typeof h.frameProps.onActivate).toBe("function");
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    h.frameProps.onActivate();
    // Detail pane supports j/k scrolling and Escape back to grid
    const detailPre = findAll(t.root, "pre")[0] as any;
    expect(detailPre).toBeDefined();
    detailPre.scrollTop = 0;
    detailPre.clientHeight = 100;
    detailPre.scrollHeight = 500;
    const mkEv = (key: string) => ({ key, currentTarget: detailPre, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    detailPre.props.onKeyDown(mkEv("j"));
    expect(detailPre.scrollTop).toBe(36);
    detailPre.props.onKeyDown(mkEv("k"));
    expect(detailPre.scrollTop).toBe(0);
    detailPre.props.onKeyDown(mkEv("PageDown"));
    expect(detailPre.scrollTop).toBeGreaterThan(0);
    detailPre.props.onKeyDown(mkEv("Home"));
    expect(detailPre.scrollTop).toBe(0);
    detailPre.props.onKeyDown(mkEv("End"));
    expect(detailPre.scrollTop).toBe(500);
    detailPre.props.onKeyDown(mkEv("PageUp"));
    expect(detailPre.scrollTop).toBeLessThan(500);
    h.focusGrid.mockClear();
    detailPre.props.onKeyDown(mkEv("Escape"));
    expect(h.focusGrid).toHaveBeenCalledTimes(1);

    // undo opens ConfirmDialog with from & to
    t.view().act({ action: "undo" } as Binding, {} as KeyboardEvent);
    expect(h.confirmProps?.title).toBe("Rollback");
    const msgRoot = createNode("msg");
    const msgDispose = render(() => h.confirmProps.message, msgRoot);
    expect(textOf(msgRoot)).toContain("from revision 3 to revision 2?");
    expect(textOf(msgRoot)).toContain("nginx:1.24");
    msgDispose();
    h.confirmProps.onCancel();
    expect(h.undoRollout).not.toHaveBeenCalled();

    // undo confirm success
    h.undoRollout.mockResolvedValueOnce(undefined);
    t.view().act({ action: "undo" } as Binding, {} as KeyboardEvent);
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.undoRollout).toHaveBeenCalledWith("apps/v1/deployments/default/web", 2);
    expect(t.flash).toHaveBeenCalledWith("rolled Deployment default/web back to revision 2");

    // undo confirm error
    h.undoRollout.mockRejectedValueOnce(new Error("forbidden"));
    t.view().act({ action: "undo" } as Binding, {} as KeyboardEvent);
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("forbidden"), "err");

    // Select revision 3 (current, with changeCause) updates persistent foot panel
    h.frameProps.m.selectKeyWhere((row: any) => row.name === "3");
    expect(textOf(t.root)).toContain("revision 3 (web-rev3) · current");
    expect(textOf(t.root)).toContain("app: nginx:1.25");
    expect(textOf(t.root)).toContain("change-cause: bump nginx");

    // undo on current revision warns
    t.view().act({ action: "undo" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("revision 3 is the current one: choose another to roll back to", "warn");

    // unknown action does nothing
    t.view().act({ action: "other" as any } as Binding, {} as KeyboardEvent);

    t.dispose();
  });

  it("handles missing current revision, disabled undo, empty selection, errors, inflight, and stale responses", async () => {
    // Only non-current revision (no `from`)
    const noCurrent: Revision[] = [{ revision: 1, name: "web-rev1", current: false, created: "2026-01-01T00:00:00Z", images: [{ name: "app", image: "nginx:1.23" }], changeCause: "" }];
    h.getRollout.mockResolvedValueOnce({ revisions: noCurrent });
    const t0 = setup();
    await vi.advanceTimersByTimeAsync(10);
    t0.view().act({ action: "undo" } as Binding, {} as KeyboardEvent);
    const msgRoot = createNode("msg");
    const msgDispose = render(() => h.confirmProps.message, msgRoot);
    expect(textOf(msgRoot)).toContain("Roll Deployment default/web back to revision 1?");
    expect(textOf(msgRoot)).not.toContain("from revision");
    msgDispose();
    t0.dispose();

    // Only current revision (no non-current default)
    h.getRollout.mockResolvedValueOnce({ revisions: [revisions[0]!] });
    const t1 = setup();
    await vi.advanceTimersByTimeAsync(10);
    t1.dispose();

    // First load empty, second load populated (first=false, sel=undefined)
    h.getRollout.mockResolvedValueOnce({ revisions: [] }).mockResolvedValueOnce({ revisions });
    const tEmpty = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.selectedRow()).toBeUndefined();
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.frameProps.m.selectedRow()?.name).toBe("3");
    tEmpty.dispose();

    // Initial error & subsequent error & disabled undo & empty selection
    h.getRollout.mockRejectedValueOnce(new Error("down"));
    const t2 = setup({ features: { readOnly: true } });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the rollout history of web: down");
    t2.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    t2.view().act({ action: "undo" } as Binding, {} as KeyboardEvent);
    expect(t2.flash).toHaveBeenCalledWith(expect.any(String), "err");

    h.getRollout.mockRejectedValueOnce(new Error("still down"));
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.frameProps.error).toContain("still down");
    t2.dispose();

    // Enabled undo with no row + inflight guard + stale resolve
    let resolvePending!: (v: { revisions: Revision[] }) => void;
    h.getRollout.mockImplementationOnce(() => new Promise((r) => (resolvePending = r)));
    const t3 = setup({ features: { write: true } });
    const callsBefore = h.getRollout.mock.calls.length;
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.getRollout).toHaveBeenCalledTimes(callsBefore);
    h.confirmProps = null;
    t3.view().act({ action: "undo" } as Binding, {} as KeyboardEvent);
    expect(h.confirmProps).toBeNull();
    t3.dispose();
    resolvePending({ revisions });
    await vi.advanceTimersByTimeAsync(10);

    // Stale reject
    let rejectPending!: (e: unknown) => void;
    h.getRollout.mockImplementationOnce(() => new Promise((_, rej) => (rejectPending = rej)));
    const t4 = setup();
    t4.dispose();
    rejectPending(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toBeNull();
  });
});

describe("RolloutHistory: retry and hidden page", () => {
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
    const read = h.getRollout;
    const signal = (i: number) => (read.mock.calls[i]!.at(-1) as { signal: AbortSignal }).signal;
    read.mockReturnValue(new Promise(() => {}));
    const t = setup();
    expect(read).toHaveBeenCalledTimes(1);
    // The refresh timer leaves a running read alone; retry replaces it.
    await vi.advanceTimersByTimeAsync(5000);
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
    await vi.advanceTimersByTimeAsync(5000);
    expect(read).toHaveBeenCalledTimes(2);
    t.dispose();

    read.mockReset().mockResolvedValue({ revisions });
    hidden = false;
    listeners.length = 0;
    const u = setup();
    await vi.advanceTimersByTimeAsync(10);
    show(true);
    expect(read).toHaveBeenCalledTimes(2);
    u.dispose();
  });
});

describe("RolloutHistory: a retry while a read is out", () => {
  it("drops the answer of the read it replaced", async () => {
    vi.stubGlobal("document", { activeElement: null, hidden: false, visibilityState: "visible", getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
    const answers: ((v: unknown) => void)[] = [];
    h.getRollout.mockReset().mockImplementation(() => new Promise((r) => answers.push(r)));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    h.frameProps.onRetry();
    await vi.advanceTimersByTimeAsync(10);
    expect(answers).toHaveLength(2);
    answers[0]!({ revisions });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.total()).toBe(0);
    answers[1]!({ revisions });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.total()).toBeGreaterThan(0);
    t.dispose();
    vi.unstubAllGlobals();
  });
});
