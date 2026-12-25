import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { presetAuditFilter } from "../adminAudit";
import type { AuditEvent } from "../api";
import type { Binding } from "../keys";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { noteServerTimezone, setUtcOverrideMode } from "../timezone";
import { AuditView } from "./AuditView";
import { EnvCtx, type Env, type ViewHandle } from "./env";

const h = vi.hoisted(() => ({
  listAudit: vi.fn(),
  auditActions: vi.fn(),
  listUsers: vi.fn(),
  focusGrid: vi.fn(),
  tableKeys: vi.fn(),
  frameProps: null as any,
  selectProps: [] as any[],
  modalCancel: null as (() => void) | null,
  scrollTop: 0 as number | null,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  listAudit: (...args: unknown[]) => h.listAudit(...args),
  auditActions: (...args: unknown[]) => h.auditActions(...args),
  listUsers: (...args: unknown[]) => h.listUsers(...args),
}));

vi.mock("../components/Dialogs", () => ({
  Modal: (props: any) => {
    h.modalCancel = props.onCancel;
    return [createNode("modal", props.title), props.children];
  },
}));

vi.mock("../components/Select", () => ({
  Select: (props: any) => {
    h.selectProps.push(props);
    return createNode("select", `${props["aria-label"]}:${props.value}:${props.options.length}`);
  },
}));

vi.mock("./TableView", () => ({
  focusGrid: () => h.focusGrid(),
  tableKeys: (...args: unknown[]) => h.tableKeys(...args),
  TableFrame: (props: any) => {
    h.frameProps = props;
    return [createNode("table-frame", `${props.title} ${props.extra ?? ""} ${props.error ?? ""}`), props.bar];
  },
}));

const ev1: AuditEvent = {
  time: "2026-01-02T12:00:00Z",
  user: "alice",
  sourceIP: "10.0.0.1",
  action: "delete",
  resource: "pods",
  namespace: "default",
  name: "web-0",
  outcome: "success",
  detail: "deleted gracefully",
};

const ev2: AuditEvent = {
  time: "2026-01-02T11:00:00Z",
  user: "bob",
  action: "login",
  resource: "session",
  outcome: "denied",
};

function setup() {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const back = vi.fn();
  const env = {
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash,
    me: { username: "root" },
    back,
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(AuditView as any, {});
        },
      }) as any,
    root,
  );
  return { root, env, flash, back, view: () => view!, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.listAudit.mockReset();
  h.auditActions.mockReset();
  h.listUsers.mockReset().mockResolvedValue({ users: [] });
  h.focusGrid.mockReset();
  h.tableKeys.mockReset();
  h.frameProps = null;
  h.selectProps = [];
  h.scrollTop = 0;
  vi.stubGlobal("document", {
    getElementById: () => (h.scrollTop === null ? null : { get scrollTop() { return h.scrollTop; } }),
  });
  vi.stubGlobal(
    "KeyboardEvent",
    class {
      key = "";
      shiftKey = false;
      constructor(public type: string) {}
    },
  );
});

afterEach(() => {
  setUtcOverrideMode(false);
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("AuditView", () => {
  it("loads events, refreshes at top, paginates, filters, cycles pickers, and opens detail dialog", async () => {
    h.auditActions.mockResolvedValueOnce({ actions: ["delete", "login"], outcomes: ["success", "denied"] });
    h.listUsers.mockResolvedValueOnce({ users: [{ username: "dave" }] });
    h.listAudit.mockResolvedValueOnce({ events: [ev1, ev2], more: true, source: "memory", since: "2026-01-02T00:00:00Z" });

    const t = setup();
    await vi.advanceTimersByTimeAsync(10);

    expect(h.focusGrid).toHaveBeenCalled();
    expect(h.selectProps[0].options).toContain("dave");
    expect(textOf(t.root)).toContain("2 loaded, older events available");
    expect(textOf(t.root)).toContain("ⓘ");
    expect(h.frameProps.cellClass("OUTCOME", "denied")).toBeTruthy();
    expect(h.frameProps.cellClass("USER", "alice")).toBeUndefined();

    // Background refresh at top merges head and keeps selection
    h.listAudit.mockResolvedValueOnce({ events: [ev1, ev2], more: true });
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.listAudit).toHaveBeenLastCalledWith(expect.objectContaining({ limit: 200 }), { background: true });

    // When scrolled down (!atTop), periodic refresh is skipped
    h.scrollTop = 50;
    const callsBeforeScroll = h.listAudit.mock.calls.length;
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.listAudit).toHaveBeenCalledTimes(callsBeforeScroll);
    h.scrollTop = 0;

    // Open detail dialog via onActivate (ev1 has all fields)
    h.frameProps.onActivate();
    expect(textOf(t.root)).toContain("Audit event");
    expect(textOf(t.root)).toContain("10.0.0.1");
    expect(textOf(t.root)).toContain("deleted gracefully");
    // While detail is open, periodic refresh is skipped
    const callsDuringDetail = h.listAudit.mock.calls.length;
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.listAudit).toHaveBeenCalledTimes(callsDuringDetail);

    // Close detail dialog via button click
    const closeBtn = findAll(t.root, "button").find((b) => textOf(b).includes("Close"))!;
    closeBtn.props.onClick();
    expect(textOf(t.root)).not.toContain("Audit event");

    // Move to last row -> auto-triggers loadMore
    const ev3: AuditEvent = { time: "2026-01-02T10:00:00Z", user: "carol", action: "get", resource: "pods", outcome: "success" };
    h.listAudit.mockResolvedValueOnce({ events: [ev3], more: false });
    h.frameProps.m.selectKeyWhere((r: any) => r.name === "1");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.listAudit).toHaveBeenLastCalledWith(expect.objectContaining({ before: ev2.time }));
    expect(textOf(t.root)).toContain("3 loaded");

    // Open detail dialog on ev2 (missing optional fields render "-"), close via Modal onCancel
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(textOf(t.root)).toContain("-");
    h.modalCancel!();
    expect(textOf(t.root)).not.toContain("Audit event");

    // auditMore when more() is false flashes warn
    t.view().act({ action: "auditMore" } as Binding, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("no older events", "warn");

    // Cycle pickers via keyboard (forward, reverse, and wrap back to "" -> "all")
    h.listAudit.mockResolvedValue({ events: [ev1], more: true });
    t.view().act({ action: "auditUser" } as Binding, { shiftKey: false } as KeyboardEvent);
    t.view().act({ action: "auditUser" } as Binding, { shiftKey: true } as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("user: all");
    t.view().act({ action: "auditAction" } as Binding, { shiftKey: true } as KeyboardEvent);
    t.view().act({ action: "auditOutcome" } as Binding, { shiftKey: false } as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);

    // Manual auditMore when more() is true
    h.listAudit.mockResolvedValueOnce({ events: [ev2], more: false });
    t.view().act({ action: "auditMore" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);

    // Picker onChange and onKeyDown (Escape & non-Escape)
    h.selectProps[0].onChange("alice");
    h.selectProps[1].onChange("delete");
    h.selectProps[2].onChange("success");
    const stopPropagation = vi.fn();
    h.selectProps[0].onKeyDown({ key: "Escape", stopPropagation });
    expect(stopPropagation).toHaveBeenCalledTimes(1);
    h.selectProps[0].onKeyDown({ key: "Enter", stopPropagation });
    expect(stopPropagation).toHaveBeenCalledTimes(1);

    // Search filter debounce + Escape clears search first, then calls back()
    t.view().filter!.set("web");
    expect(h.frameProps.extra).toBeUndefined();
    expect(textOf(t.root)).toContain("search: web");
    await vi.advanceTimersByTimeAsync(300);
    // Click search chip (.audit-q) and clear-all button (.audit-clear)
    const qChip = findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("audit-q"))!;
    qChip.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.view().filter!.value()).toBe("");
    t.view().filter!.set("web");
    const clearChip = findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("audit-clear"))!;
    clearChip.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(t.view().filter!.value()).toBe("");
    // Timezone toggle button (onMouseDown + onClick re-formats loaded events)
    const tzBtn = findAll(t.root, "button").find((b) => textOf(b).startsWith("tz:"))!;
    const tzPd = vi.fn();
    tzBtn.props.onMouseDown({ preventDefault: tzPd });
    expect(tzPd).toHaveBeenCalledTimes(1);
    tzBtn.props.onClick();
    tzBtn.props.onClick();
    t.view().filter!.set("web");
    t.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(t.view().filter!.value()).toBe("");
    expect(t.back).not.toHaveBeenCalled();
    t.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(1);

    // auditClear + tableKeys fallback
    t.view().act({ action: "auditClear" } as Binding, {} as KeyboardEvent);
    const bDown = { action: "down" } as Binding;
    t.view().act(bDown, {} as KeyboardEvent);
    expect(h.tableKeys).toHaveBeenCalledWith(t.env, h.frameProps.m, bDown);

    t.dispose();
  });

  it("handles errors, inflight guards, empty selection, and stale/unmounted responses", async () => {
    // auditActions rejects (swallowed) + initial listAudit fails
    h.auditActions.mockRejectedValueOnce(new Error("no actions"));
    h.listUsers.mockRejectedValueOnce(new Error("no users"));
    h.listAudit.mockRejectedValueOnce(new Error("read failed"));
    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("cannot read the audit log: read failed");
    // Toggling tz with 0 loaded events leaves the table empty cleanly
    const tzEmpty = findAll(t.root, "button").find((b) => textOf(b).startsWith("tz:"))!;
    tzEmpty.props.onClick();
    tzEmpty.props.onClick();

    // select with no row does nothing
    t.view().act({ action: "select" } as Binding, {} as KeyboardEvent);
    expect(textOf(t.root)).not.toContain("Audit event");

    // Non-reset refresh error keeps existing state
    h.listAudit.mockRejectedValueOnce(new Error("refresh failed"));
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.frameProps.error).toContain("refresh failed");

    // Load data with more: true, then fail loadMore + test loadingMore guard
    h.listAudit.mockResolvedValueOnce({ events: [ev1], more: true });
    t.view().act({ action: "auditClear" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);

    let rejectMore!: (e: unknown) => void;
    h.listAudit.mockImplementationOnce(() => new Promise((_, rej) => (rejectMore = rej)));
    t.view().act({ action: "auditMore" } as Binding, {} as KeyboardEvent);
    // Second auditMore while loadingMore=true is ignored
    const callsWhileMore = h.listAudit.mock.calls.length;
    t.view().act({ action: "auditMore" } as Binding, {} as KeyboardEvent);
    expect(h.listAudit).toHaveBeenCalledTimes(callsWhileMore);
    rejectMore(new Error("page fail"));
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("cannot read older events: page fail", "err");

    // loadMore stale epoch ignored when refilter happens mid-flight
    let resolveMore!: (v: any) => void;
    h.listAudit.mockImplementationOnce(() => new Promise((r) => (resolveMore = r)));
    t.view().act({ action: "auditMore" } as Binding, {} as KeyboardEvent);
    h.listAudit.mockResolvedValueOnce({ events: [ev2], more: false });
    t.view().act({ action: "auditClear" } as Binding, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    resolveMore({ events: [ev1], more: true });
    await vi.advanceTimersByTimeAsync(10);

    // inflight guard skips background refresh
    let resolveInflight!: (v: any) => void;
    h.listAudit.mockImplementationOnce(() => new Promise((r) => (resolveInflight = r)));
    t.view().act({ action: "auditClear" } as Binding, {} as KeyboardEvent);
    const callsInflight = h.listAudit.mock.calls.length;
    await vi.advanceTimersByTimeAsync(5_000);
    expect(h.listAudit).toHaveBeenCalledTimes(callsInflight);

    // Dispose while inflight -> stale resolve ignored
    t.dispose();
    resolveInflight({ events: [ev1], more: false });
    await vi.advanceTimersByTimeAsync(10);

    // auditActions empty outcomes + stale after dispose + stale listAudit reject
    let resolveActions!: (v: any) => void;
    let rejectFirst!: (e: unknown) => void;
    h.auditActions.mockImplementationOnce(() => new Promise((r) => (resolveActions = r)));
    h.listAudit.mockImplementationOnce(() => new Promise((_, rej) => (rejectFirst = rej)));
    const t2 = setup();
    t2.dispose();
    resolveActions({ actions: [], outcomes: [] });
    rejectFirst(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);

    // auditActions with empty outcomes while alive + getElementById returning null on refresh + loadMore reject after dispose
    h.scrollTop = null;
    h.auditActions.mockResolvedValueOnce({ actions: ["x"], outcomes: [] });
    h.listAudit.mockResolvedValueOnce({ events: [ev1], more: true });
    const t3 = setup();
    await vi.advanceTimersByTimeAsync(10);
    h.listAudit.mockResolvedValueOnce({ events: [ev1], more: true });
    await vi.advanceTimersByTimeAsync(5_000);
    let rejectMoreAfterDispose!: (e: unknown) => void;
    h.listAudit.mockImplementationOnce(() => new Promise((_, rej) => (rejectMoreAfterDispose = rej)));
    t3.view().act({ action: "auditMore" } as Binding, {} as KeyboardEvent);
    t3.dispose();
    rejectMoreAfterDispose(new Error("late more fail"));
    await vi.advanceTimersByTimeAsync(10);
  });

  it("applies preset user and ip filters and clears the ip chip on click", async () => {
    presetAuditFilter({ user: "alice", ip: "10.0.0.1" });
    h.auditActions.mockResolvedValueOnce({ actions: ["delete"], outcomes: ["success"] });
    h.listAudit.mockResolvedValueOnce({ events: [ev1], more: false });

    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.listAudit).toHaveBeenCalledWith(expect.objectContaining({ user: "alice", ip: "10.0.0.1" }), { background: false });
    expect(h.selectProps[0].value).toBe("alice");
    expect(h.selectProps[0].options).toContain("alice");

    const ipChip = findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("audit-ip"))!;
    expect(textOf(ipChip)).toContain("ip: 10.0.0.1");

    h.listAudit.mockResolvedValueOnce({ events: [ev1, ev2], more: false });
    h.focusGrid.mockClear();
    ipChip.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.listAudit).toHaveBeenLastCalledWith(expect.objectContaining({ user: "alice", ip: "" }), { background: false });
    expect(h.focusGrid).toHaveBeenCalled();
    expect(findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("audit-ip"))).toBeUndefined();

    t.dispose();
  });

  it("opens on the window Statistics counted and pages inside it", async () => {
    const after = "2026-12-10T17:00:00.000Z";
    const before = "2026-12-17T17:00:00.000Z";
    presetAuditFilter({ user: "tuannv112", after, before });
    h.auditActions.mockResolvedValueOnce({ actions: [], outcomes: [] });
    h.listAudit.mockResolvedValueOnce({ events: [ev1], more: true });

    const t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.listAudit).toHaveBeenCalledWith(expect.objectContaining({ user: "tuannv112", after, before }), { background: false });
    const chip = findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("audit-window"))!;
    expect(textOf(chip)).toContain("from ");
    expect(textOf(chip)).toContain("to ");

    h.listAudit.mockResolvedValueOnce({ events: [ev1], more: false });
    chip.props.onClick();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.listAudit).toHaveBeenLastCalledWith(expect.objectContaining({ user: "tuannv112", after: "", before: undefined }), { background: false });
    expect(findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("audit-window"))).toBeUndefined();
    t.dispose();
  });
});

describe("AuditView: one-sided window and the server's zone", () => {
  const chip = (root: any) => findAll(root, "button").find((b) => String(b.props.class ?? "").includes("audit-window"))!;

  it("names only the side of the window it has", async () => {
    h.auditActions.mockResolvedValue({ actions: [], outcomes: [] });
    h.listAudit.mockResolvedValue({ events: [ev1], more: false });
    presetAuditFilter({ after: "2026-12-10T17:00:00.000Z" });
    let t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(chip(t.root))).toContain("from ");
    expect(textOf(chip(t.root))).not.toContain("to ");
    t.dispose();

    presetAuditFilter({ before: "2026-12-17T17:00:00.000Z" });
    t = setup();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(chip(t.root))).toContain("to ");
    expect(textOf(chip(t.root))).not.toContain("from ");
    t.dispose();
  });

  it("names the configured zone next to the exact time of an event", async () => {
    noteServerTimezone("Asia/Tokyo");
    try {
      h.auditActions.mockResolvedValue({ actions: [], outcomes: [] });
      h.listAudit.mockResolvedValue({ events: [ev1], more: false });
      const t = setup();
      await vi.advanceTimersByTimeAsync(10);
      h.frameProps.onActivate();
      expect(textOf(t.root)).toContain(`Asia/Tokyo · ${ev1.time}`);
      t.dispose();
    } finally {
      noteServerTimezone("");
    }
  });
});
