import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Binding } from "../keys";
import type { Route } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { setUtcOverrideMode } from "../timezone";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { HelmHistory } from "./HelmHistory";

const h = vi.hoisted(() => ({
  getHelmHistory: vi.fn(),
  rollbackHelm: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
  focusGrid: vi.fn(),
  tableKeys: vi.fn(),
  frameProps: null as any,
  confirmProps: null as any,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getHelmHistory: (...args: unknown[]) => h.getHelmHistory(...args),
  rollbackHelm: (...args: unknown[]) => h.rollbackHelm(...args),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

vi.mock("../components/Dialogs", () => ({
  ConfirmDialog: (props: any) => {
    h.confirmProps = props;
    return createNode("confirm", textOf(createNode("wrap")));
  },
}));

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...args: unknown[]) => h.tableKeys(...args),
  TableFrame: (props: any) => {
    h.frameProps = props;
    return [createNode("table-frame", `${props.title} ${props.scope} ${props.label} ${props.error ?? ""}`), props.bar];
  },
}));

const revisions = [
  { revision: 1, updated: "2026-01-01T00:00:00Z", status: "superseded", chart: "app-1.0.0", appVersion: "1.0.0", description: "Install" },
  { revision: 2, updated: "2026-01-02T00:00:00Z", status: "deployed", chart: "app-1.1.0", appVersion: "1.1.0", description: "Upgrade" },
];

function setup(opts: { features?: Record<string, boolean>; cursor?: { ns: string; name: string } } = {}) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const navigate = vi.fn();
  const rememberCursor = vi.fn();
  const recallCursor = vi.fn(() => opts.cursor);
  const env = {
    router: { navigate },
    me: { features: opts.features ?? { write: true, helmWrite: true } },
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash,
    back: vi.fn(),
    rememberCursor,
    recallCursor,
  } as unknown as Env;
  const route: Route = { ns: "default", resource: "helm", name: "my-rel", view: "history" };
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(HelmHistory as any, { route });
        },
      }) as any,
    root,
  );
  return { root, env, flash, navigate, rememberCursor, recallCursor, view: () => view!, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getHelmHistory.mockReset();
  h.rollbackHelm.mockReset();
  h.withStepUp.mockClear();
  h.focusGrid.mockReset();
  h.tableKeys.mockReset();
  h.tableKeys.mockReturnValue(false);
  h.frameProps = null;
  h.confirmProps = null;
});

afterEach(() => {
  setUtcOverrideMode(false);
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("HelmHistory", () => {
  it("loads history, recalls cursor, sorts, navigates to values, and rolls back", async () => {
    h.getHelmHistory.mockResolvedValue({ revisions });
    const t = setup({ cursor: { ns: "default", name: "1" } });
    await vi.advanceTimersByTimeAsync(10);

    expect(h.getHelmHistory).toHaveBeenCalledWith("default", "my-rel", { background: false, signal: expect.any(AbortSignal) });
    expect(h.frameProps.m.selectedRow()?.name).toBe("1");
    expect(h.focusGrid).toHaveBeenCalled();

    // Refresh preserves selection
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.getHelmHistory).toHaveBeenCalledTimes(2);
    expect(h.frameProps.m.selectedRow()?.name).toBe("1");

    // Timezone toggle in toolbar re-renders rows and keeps selection
    const tzBtn = findAll(t.root, "button").find((b) => textOf(b).startsWith("tz:"))!;
    const pd = vi.fn();
    tzBtn.props.onMouseDown({ preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(1);
    tzBtn.props.onClick();
    expect(h.frameProps.m.selectedRow()?.name).toBe("1");
    tzBtn.props.onClick();

    // sortName toggles asc and desc
    t.view().act({ action: "sortName" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("sorted by REVISION ascending");
    t.view().act({ action: "sortName" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("sorted by REVISION descending");

    // tableKeys handled -> short-circuit
    h.tableKeys.mockReturnValueOnce(true);
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(t.navigate).not.toHaveBeenCalled();

    // select opens values view and remembers cursor
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(t.rememberCursor).toHaveBeenCalledWith("/ns/default/helm/my-rel/history", "default", "1");
    expect(t.navigate).toHaveBeenCalledWith({ ns: "default", resource: "helm", name: "my-rel", view: "values", revision: 1 }, { child: true });

    // rollback opens confirm dialog with danger styling/safe focus; cancel closes it
    t.view().act({ action: "rollback" } as Binding, {} as KeyboardEvent);
    expect(h.confirmProps?.title).toBe("Rollback");
    expect(h.confirmProps?.danger).toBe(true);
    const msgRoot = createNode("msg");
    const msgDispose = render(() => h.confirmProps.message, msgRoot);
    expect(textOf(msgRoot)).toContain("Roll my-rel back to revision 1?");
    msgDispose();
    h.confirmProps.onCancel();
    expect(h.rollbackHelm).not.toHaveBeenCalled();

    // rollback confirm success
    h.rollbackHelm.mockResolvedValueOnce({ revision: 3 });
    t.view().act({ action: "rollback" } as Binding, {} as KeyboardEvent);
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.rollbackHelm).toHaveBeenCalledWith("default", "my-rel", 1);
    expect(t.flash).toHaveBeenCalledWith("rolled my-rel back to revision 1 (new revision 3)");

    // rollback confirm error
    h.rollbackHelm.mockRejectedValueOnce(new Error("denied"));
    t.view().act({ action: "rollback" } as Binding, {} as KeyboardEvent);
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("denied"), "err");

    // rolling back to the currently deployed (latest) revision is blocked with a warning
    h.confirmProps = null;
    h.frameProps.m.selectKeyWhere((row: any) => row.name === "2");
    t.view().act({ action: "rollback" } as Binding, {} as KeyboardEvent);
    expect(h.confirmProps).toBeNull();
    expect(t.flash).toHaveBeenLastCalledWith("revision 2 is already the deployed revision: choose another to roll back to", "warn");

    // unknown action does nothing
    t.view().act({ action: "other" as any } as Binding, {} as KeyboardEvent);

    t.dispose();

    // rolling back to an older deployed revision is allowed when a newer failed revision exists
    const failedLatest = [
      ...revisions,
      { revision: 3, updated: "2026-01-03T00:00:00Z", status: "failed", chart: "app-1.2.0", appVersion: "1.2.0", description: "Failed upgrade" },
    ];
    h.getHelmHistory.mockResolvedValueOnce({ revisions: failedLatest });
    const tFail = setup({ cursor: { ns: "default", name: "2" } });
    await vi.advanceTimersByTimeAsync(10);
    h.confirmProps = null;
    tFail.view().act({ action: "rollback" } as Binding, {} as KeyboardEvent);
    expect(h.confirmProps?.title).toBe("Rollback");
    expect(h.confirmProps?.danger).toBe(true);
    tFail.dispose();
  });

  it("handles disabled rollback, empty selection, inflight guard, errors, and stale responses", async () => {
    // Initial load with no recalled cursor
    h.getHelmHistory.mockResolvedValueOnce({ revisions });
    const t0 = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.selectedRow()?.name).toBe("2");
    t0.dispose();

    // Initial error -> sets empty rows
    h.getHelmHistory.mockRejectedValueOnce(new Error("unavailable"));
    const t = setup({ features: { readOnly: true } });
    // Toggling tz before revs load returns early cleanly
    const tzBefore = findAll(t.root, "button").find((b) => textOf(b).startsWith("tz:"))!;
    tzBefore.props.onClick();
    tzBefore.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the history of my-rel: unavailable");

    // select with no row does nothing
    h.frameProps.onActivate();
    expect(t.navigate).not.toHaveBeenCalled();

    // rollback when disabled flashes error
    t.view().act({ action: "rollback" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenCalledWith(expect.any(String), "err");

    // subsequent refresh error while first=false
    h.getHelmHistory.mockRejectedValueOnce(new Error("still down"));
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.frameProps.error).toContain("still down");

    t.dispose();

    // Enabled rollback with no selected row does nothing + inflight guard skips overlapping interval
    let resolvePending!: (v: { revisions: typeof revisions }) => void;
    h.getHelmHistory.mockImplementationOnce(() => new Promise((r) => (resolvePending = r)));
    const t2 = setup({ features: { write: true, helmWrite: true } });
    // Interval fires while first request is still inflight -> should not call getHelmHistory again
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.getHelmHistory).toHaveBeenCalledTimes(4);
    t2.view().act({ action: "rollback" } as Binding, {} as KeyboardEvent);
    expect(h.confirmProps).toBeNull();
    // Dispose before resolve -> stale resolve ignored
    t2.dispose();
    resolvePending({ revisions });
    await vi.advanceTimersByTimeAsync(10);

    // Stale reject ignored after dispose
    let rejectPending!: (e: unknown) => void;
    h.getHelmHistory.mockImplementationOnce(() => new Promise((_, rej) => (rejectPending = rej)));
    const t3 = setup();
    t3.dispose();
    rejectPending(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toBeNull();
  });
});

describe("HelmHistory: retry and hidden page", () => {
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
    const read = h.getHelmHistory;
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

describe("HelmHistory: a retry while a read is out", () => {
  it("drops the answer of the read it replaced", async () => {
    vi.stubGlobal("document", { activeElement: null, hidden: false, visibilityState: "visible", getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
    const answers: ((v: unknown) => void)[] = [];
    h.getHelmHistory.mockReset().mockImplementation(() => new Promise((r) => answers.push(r)));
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

describe("HelmHistory: a timezone change with nothing to select", () => {
  it("redraws the empty table without picking a row", async () => {
    vi.stubGlobal("document", { activeElement: null, hidden: false, visibilityState: "visible", getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
    h.getHelmHistory.mockReset().mockResolvedValue({ revisions: [] });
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
