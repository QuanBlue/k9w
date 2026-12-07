import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import type { ObjectHistory } from "../changes";
import type { Binding } from "../keys";
import type { ResourceInfo } from "../resources";
import type { Route } from "../router";
import { createComponent, createNode, render, textOf } from "../test/renderer";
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
afterEach(() => vi.useRealTimers());

describe("ChangeHistory", () => {
  it("lists the versions and diffs the one under the cursor", async () => {
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getHistory).toHaveBeenCalledWith("_/v1/configmaps/default/cm", { background: false });
    const m = h.frameProps.m;
    expect(m.selectedRow()?.name).toBe("new");
    expect(m.selectedRow()?.cells[1]).toBe("outside k9w (helm)");
    const diff = text(() => h.frameProps.foot);
    expect(diff).toContain("-  mode: green");
    expect(diff).toContain("+  mode: blue");
    // Refreshes in the background and keeps the cursor.
    m.selectKeyWhere((r: { name: string }) => r.name === "old");
    await vi.advanceTimersByTimeAsync(15_000);
    expect(h.getHistory).toHaveBeenLastCalledWith("_/v1/configmaps/default/cm", { background: true });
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
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("restored ConfigMap default/cm"));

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
