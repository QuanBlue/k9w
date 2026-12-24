import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, type PortForward } from "../api";
import type { Binding } from "../keys";
import { createComponent, createNode, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import PortForwardsView from "./PortForwardsView";

const h = vi.hoisted(() => ({
  listPortForwards: vi.fn(),
  stopPortForward: vi.fn(),
  linkOf: vi.fn(),
  focusGrid: vi.fn(),
  tableKeys: vi.fn(),
  frameProps: null as any,
  confirmProps: null as any,
  linkDialogProps: null as any,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  listPortForwards: (...args: unknown[]) => h.listPortForwards(...args),
  stopPortForward: (...args: unknown[]) => h.stopPortForward(...args),
}));

vi.mock("../portforward", async (orig) => ({
  ...(await orig<typeof import("../portforward")>()),
  linkOf: (...args: unknown[]) => h.linkOf(...args),
}));

vi.mock("../components/Dialogs", () => ({
  ConfirmDialog: (props: any) => {
    h.confirmProps = props;
    return createNode("confirm", textOf(createNode("wrap")));
  },
}));

vi.mock("../components/PortForwardDialog", () => ({
  LinkDialog: (props: any) => {
    h.linkDialogProps = props;
    return createNode("link-dialog", `${props.forward.pod}:${props.url}`);
  },
}));

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...args: unknown[]) => h.tableKeys(...args),
  TableFrame: (props: any) => {
    h.frameProps = props;
    return [createNode("table-frame"), props.bar];
  },
}));

const sampleForward: PortForward = {
  id: "pf-1",
  cluster: "default",
  namespace: "default",
  pod: "web-0",
  port: 8080,
  createdAt: "2026-01-01T00:00:00Z",
  expiresAt: "2026-01-01T00:15:00Z",
  lastActiveAt: "2026-01-01T00:01:00Z",
  bytesIn: 0,
  bytesOut: 0,
};

function setup() {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const env = {
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash,
    back: vi.fn(),
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(PortForwardsView as any, {});
        },
      }) as any,
    root,
  );
  return { root, env, flash, view: () => view!, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.listPortForwards.mockReset();
  h.stopPortForward.mockReset();
  h.linkOf.mockReset();
  h.focusGrid.mockReset();
  h.tableKeys.mockReset();
  h.tableKeys.mockReturnValue(false);
  h.frameProps = null;
  h.confirmProps = null;
  h.linkDialogProps = null;
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("PortForwardsView", () => {
  it("loads forwards, refreshes every 3s, and handles select/link and stop flows", async () => {
    h.listPortForwards.mockResolvedValue({ forwards: [sampleForward], limit: 10 });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);

    expect(h.listPortForwards).toHaveBeenCalledWith({ background: false, signal: expect.any(AbortSignal) });
    expect(h.focusGrid).toHaveBeenCalled();
    expect(h.frameProps.extra).toBe("<1 of 10>");
    expect(h.frameProps.error).toBeNull();
    expect(t.view().ctxs).toEqual(["global", "nav", "table", "pfview"]);
    expect(t.view().labels).toEqual({ select: "Link" });

    // Background refresh after 3s
    await vi.advanceTimersByTimeAsync(3_000);
    expect(h.listPortForwards).toHaveBeenLastCalledWith({ background: true, signal: expect.any(AbortSignal) });

    // tableKeys returning true short-circuits act
    h.tableKeys.mockReturnValueOnce(true);
    t.view().act({ action: "delete" } as Binding, {} as KeyboardEvent);
    expect(h.confirmProps).toBeNull();

    // select without link flashes warning
    h.linkOf.mockReturnValueOnce(undefined);
    h.frameProps.onActivate();
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("started it"), "warn");

    // select with link opens LinkDialog and closing focuses grid
    h.linkOf.mockReturnValueOnce("https://k9w.local/_pf/pf-1/");
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(h.linkDialogProps?.url).toBe("https://k9w.local/_pf/pf-1/");
    h.linkDialogProps.onClose();
    expect(h.focusGrid).toHaveBeenCalled();

    // delete opens ConfirmDialog; cancel closes without stopping
    t.view().act({ action: "delete" } as Binding, {} as KeyboardEvent);
    expect(h.confirmProps?.title).toBe("Stop port forward");
    expect(textOf(h.confirmProps.message)).toContain("default/web-0:8080");
    h.confirmProps.onCancel();
    expect(h.stopPortForward).not.toHaveBeenCalled();

    // delete + confirm success
    h.stopPortForward.mockResolvedValueOnce(undefined);
    t.view().act({ action: "delete" } as Binding, {} as KeyboardEvent);
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.stopPortForward).toHaveBeenCalledWith("pf-1");
    expect(t.flash).toHaveBeenCalledWith("stopped the port forward to default/web-0:8080");

    // delete + confirm 404 ApiError
    h.stopPortForward.mockRejectedValueOnce(new ApiError(404, "not_found", "not found"));
    t.view().act({ action: "delete" } as Binding, {} as KeyboardEvent);
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenCalledWith("the port forward to default/web-0:8080 had ended already", "warn");

    // delete + confirm generic error
    h.stopPortForward.mockRejectedValueOnce(new Error("boom"));
    t.view().act({ action: "delete" } as Binding, {} as KeyboardEvent);
    h.confirmProps.onConfirm();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenCalledWith("cannot stop the port forward to default/web-0:8080: boom", "err");

    t.dispose();
  });

  it("handles empty selection, load errors (initial and refresh), and stale cleanup", async () => {
    // Initial error while loading() is true
    h.listPortForwards.mockRejectedValueOnce(new Error("offline"));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot list the port forwards: offline");

    // No selected row -> act does nothing
    t.view().act({ action: "delete" } as Binding, {} as KeyboardEvent);
    expect(h.confirmProps).toBeNull();

    // Next refresh fails while loading() is false
    h.listPortForwards.mockRejectedValueOnce(new Error("still offline"));
    await vi.advanceTimersByTimeAsync(3_000);
    expect(h.frameProps.error).toContain("still offline");

    t.dispose();

    // Stale resolve and reject after dispose
    let resolveLate!: (v: { forwards: PortForward[]; limit: number }) => void;
    h.listPortForwards.mockImplementationOnce(() => new Promise((r) => (resolveLate = r)));
    const t2 = setup();
    t2.dispose();
    resolveLate({ forwards: [sampleForward], limit: 5 });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.extra).toBe("");

    let rejectLate!: (e: unknown) => void;
    h.listPortForwards.mockImplementationOnce(() => new Promise((_, rej) => (rejectLate = rej)));
    const t3 = setup();
    t3.dispose();
    rejectLate(new Error("late fail"));
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toBeNull();
  });
});

describe("PortForwardsView: retry and hidden page", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("re-reads on retry, and pauses while the page is hidden", async () => {
    let hidden = false;
    const listeners: (() => void)[] = [];
    vi.stubGlobal("document", {
      get hidden() {
        return hidden;
      },
      get visibilityState() {
        return hidden ? "hidden" : "visible";
      },
      addEventListener: (type: string, f: () => void) => type === "visibilitychange" && listeners.push(f),
      removeEventListener: () => {},
    });
    const show = (v: boolean) => {
      hidden = !v;
      for (const f of listeners) f();
    };
    h.listPortForwards.mockRejectedValueOnce(new Error("offline"));
    h.listPortForwards.mockResolvedValue({ forwards: [sampleForward], limit: 10 });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.view().ctxs.length).toBeGreaterThan(4);
    expect(h.frameProps.problem?.title).toContain("offline");
    expect(h.frameProps.retryKey).toBe(true);

    t.view().act({ action: "retry" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.listPortForwards).toHaveBeenCalledTimes(2);
    expect(h.frameProps.error).toBeNull();
    h.frameProps.onRetry();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.listPortForwards).toHaveBeenCalledTimes(3);

    show(false);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(h.listPortForwards).toHaveBeenCalledTimes(3);
    show(true);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.listPortForwards).toHaveBeenLastCalledWith({ background: true, signal: expect.any(AbortSignal) });
    expect(h.listPortForwards).toHaveBeenCalledTimes(4);
    t.dispose();
  });
});

describe("PortForwardsView: a retry while a read is out", () => {
  it("drops the answer of the read it replaced", async () => {
    vi.stubGlobal("document", { activeElement: null, hidden: false, visibilityState: "visible", getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
    const answers: ((v: unknown) => void)[] = [];
    h.listPortForwards.mockReset().mockImplementation(() => new Promise((r) => answers.push(r)));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    h.frameProps.onRetry();
    await vi.advanceTimersByTimeAsync(10);
    expect(answers).toHaveLength(2);
    answers[0]!({ forwards: [sampleForward], limit: 10 });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.total()).toBe(0);
    answers[1]!({ forwards: [sampleForward], limit: 10 });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.total()).toBeGreaterThan(0);
    t.dispose();
    vi.unstubAllGlobals();
  });
});

describe("PortForwardsView: a read that ends while the page is hidden", () => {
  it("does not schedule the next one", async () => {
    vi.stubGlobal("document", { hidden: true, visibilityState: "hidden", addEventListener() {}, removeEventListener() {} });
    h.listPortForwards.mockReset().mockResolvedValue({ forwards: [sampleForward], limit: 10 });
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    const reads = h.listPortForwards.mock.calls.length;
    await vi.advanceTimersByTimeAsync(30_000);
    expect(h.listPortForwards.mock.calls.length).toBe(reads);
    t.dispose();
    vi.unstubAllGlobals();
  });
});
