import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRoot } from "solid-js";
import type { DiagReport } from "../diag";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { RowActions, ToolbarActions } from "./AdminBar";
import { ChangePasswordDialog } from "./ChangePasswordDialog";
import { ChunkFailedDialog, chunkText, orElse, reloadPage } from "./ChunkFailed";
import { ClusterMark } from "./ClusterMark";
import { DiagLineView, useNow } from "./Diag";
import { EdgeCues } from "./EdgeCues";
import { Banner, Frame, titleText } from "./Frame";
import { EnvCtx } from "../views/env";

vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; onCancel: () => void; children: unknown }) => {
    const m = createNode("modal");
    m.props = { title: p.title, onCancel: p.onCancel };
    return [m, p.children];
  },
}));

function mount(view: unknown, props: object): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(view as any, props as any) as any, root);
  return { root, dispose };
}

describe("AdminBar", () => {
  it("renders RowActions, omits hidden items, formats titles, and handles mouse events", () => {
    const onEdit = vi.fn();
    const onDelete = vi.fn();
    const { root, dispose } = mount(RowActions, {
      label: "Row actions",
      items: [
        { key: "e", label: "edit", onClick: onEdit, active: true },
        { label: "delete", onClick: onDelete, danger: true, disabled: false },
        { label: "custom", onClick: vi.fn(), title: "Custom tip" },
        { label: "hidden", onClick: vi.fn(), hidden: true },
      ],
    });
    const btns = findAll(root, "button");
    expect(btns).toHaveLength(3);
    expect(btns[0]!.props.title).toBe("edit (e)");
    expect(btns[0]!.props.classList).toEqual({ "adm-danger": false, "adm-on": true });
    expect(btns[0]!.props["aria-pressed"]).toBe(true);
    expect(btns[1]!.props.title).toBe("delete");
    expect(btns[1]!.props.classList).toEqual({ "adm-danger": true, "adm-on": false });
    expect(btns[2]!.props.title).toBe("Custom tip");

    const prevent = vi.fn();
    const stop = vi.fn();
    btns[0]!.props.onMouseDown({ preventDefault: prevent });
    expect(prevent).toHaveBeenCalledTimes(1);
    btns[0]!.props.onClick({ stopPropagation: stop });
    expect(stop).toHaveBeenCalledTimes(1);
    expect(onEdit).toHaveBeenCalledTimes(1);
    btns[0]!.props.onDblClick({ stopPropagation: stop });
    expect(stop).toHaveBeenCalledTimes(2);
    dispose();
  });

  it("renders ToolbarActions with key hints appended to labels", () => {
    const { root, dispose } = mount(ToolbarActions, {
      label: "Toolbar",
      items: [
        { key: "a", label: "add cluster", onClick: vi.fn() },
        { label: "refresh", onClick: vi.fn(), title: "Reload list" },
        { label: "skip", onClick: vi.fn(), hidden: true },
      ],
    });
    const btns = findAll(root, "button");
    expect(btns).toHaveLength(2);
    expect(textOf(btns[0]!)).toBe("add cluster (a)");
    expect(textOf(btns[1]!)).toBe("refresh");
    expect(btns[1]!.props.title).toBe("Reload list");
    dispose();
  });
});

describe("ChangePasswordDialog", () => {
  it("validates fields, handles busy guard, errors, success, and cancel", async () => {
    let resolveSubmit!: (v: string | null) => void;
    const onSubmit = vi.fn(
      () =>
        new Promise<string | null>((r) => {
          resolveSubmit = r;
        }),
    );
    const onCancel = vi.fn();
    const { root, dispose } = mount(ChangePasswordDialog, { onSubmit, onCancel });
    const [cur, next, again] = findAll(root, "input");
    const form = findAll(root, "form")[0]!;
    const setVals = (c: string, n: string, a: string) => {
      (cur as any).value = c;
      (next as any).value = n;
      (again as any).value = a;
    };
    const submit = () => form.props.onSubmit({ preventDefault: vi.fn() });

    // Empty current password
    setVals("", "long-passphrase", "long-passphrase");
    await submit();
    expect(textOf(root)).toContain("enter your current password");

    // Too short new password
    setVals("old-password-1", "short", "short");
    await submit();
    expect(textOf(root)).toContain("at least");

    // Mismatch
    setVals("old-password-1", "a-valid-new-passphrase", "different-passphrase");
    await submit();
    expect(textOf(root)).toContain("differ");
    expect((again as any).value).toBe("");

    // Same as current
    setVals("same-valid-passphrase", "same-valid-passphrase", "same-valid-passphrase");
    await submit();
    expect(textOf(root)).toContain("must differ from the current one");

    // Valid submit returning an error + busy guard during flight
    setVals("old-passphrase-1", "new-passphrase-2", "new-passphrase-2");
    const p1 = submit();
    expect(textOf(root)).toContain("Changing…");
    // Second submit while busy is ignored
    await submit();
    expect(onSubmit).toHaveBeenCalledTimes(1);
    resolveSubmit("wrong current password");
    await p1;
    expect(textOf(root)).toContain("wrong current password");
    expect((cur as any).value).toBe("");

    // Valid submit returning null (success)
    setVals("old-passphrase-1", "new-passphrase-2", "new-passphrase-2");
    const p2 = submit();
    resolveSubmit(null);
    await p2;
    expect(onSubmit).toHaveBeenCalledTimes(2);

    // Cancel button
    const cancelBtn = findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancelBtn.props.onClick();
    expect(onCancel).toHaveBeenCalledTimes(1);
    dispose();
  });
});

describe("ChunkFailed", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("orElse returns loaded component on success and fallback on rejection", async () => {
    const Real = () => null;
    const Fallback = () => null;
    expect(await orElse(async () => ({ default: Real }), Fallback)()).toEqual({ default: Real });
    expect(await orElse(async () => Promise.reject(new Error("404")) as Promise<{ default: typeof Real }>, Fallback)()).toEqual({ default: Fallback });
  });

  it("renders ChunkFailedDialog, reloads page, and closes", () => {
    const reload = vi.fn();
    vi.stubGlobal("location", { reload });
    const onClose = vi.fn();
    const { root, dispose } = mount(ChunkFailedDialog, { what: "the editor", onClose });
    expect(textOf(root)).toContain(chunkText("the editor"));

    const [reloadBtn, closeBtn] = findAll(root, "button");
    reloadBtn!.props.onClick();
    expect(reload).toHaveBeenCalledTimes(1);
    reloadPage();
    expect(reload).toHaveBeenCalledTimes(2);
    closeBtn!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);
    dispose();
  });
});

describe("ClusterMark", () => {
  it("renders nothing when cluster has no label or color, and renders mark otherwise", () => {
    expect(textOf(mount(ClusterMark, { cluster: undefined }).root)).toBe("");
    expect(textOf(mount(ClusterMark, { cluster: { label: "", color: "" } }).root)).toBe("");

    const labelOnly = mount(ClusterMark, { cluster: { label: "PROD" } });
    expect(textOf(labelOnly.root)).toBe("PROD");
    labelOnly.dispose();

    const colorOnly = mount(ClusterMark, { cluster: { color: "red" } });
    expect(textOf(colorOnly.root)).toBe("red");
    expect(findAll(colorOnly.root, "span")[0]!.props.class).toContain("look-red");
    colorOnly.dispose();
  });
});

describe("EdgeCues", () => {
  it("renders left and right cues with computed positions", () => {
    const { root, dispose } = mount(EdgeCues, {
      width: 400,
      cues: [
        { y: 10, height: 20, left: true, right: false },
        { y: 30, height: 20, left: false, right: true },
        { y: 50, height: 20, left: true, right: true },
      ],
    });
    const divs = findAll(root, "div");
    expect(divs).toHaveLength(4);
    expect(divs.filter((d) => d.props.class === "edge edge-left")).toHaveLength(2);
    const rights = divs.filter((d) => d.props.class === "edge edge-right");
    expect(rights).toHaveLength(2);
    expect(rights[0]!.props.style).toEqual({ top: "30px", height: "20px", left: "calc(400px - 3ch)" });
    dispose();
  });
});

describe("Frame and Banner", () => {
  it("formats titleText and renders all Frame parts and Banner roles", () => {
    expect(titleText({ name: "Pods" })).toBe("Pods");
    expect(titleText({ name: "Logs", scope: "default/web-0", strong: "app", count: "tail", extra: "app=web", filter: "err", hint: "esc" })).toBe(
      "Logs(default/web-0:app)[tail] app=web </err> esc",
    );
    expect(titleText({ name: "Pods", scope: "default" })).toBe("Pods(default)");

    const gotRef = vi.fn();
    const { root, dispose } = mount(Frame, {
      title: { name: "Logs", scope: "default/web-0", strong: "app", count: "tail", extra: "sel", filter: "err", hint: "q" },
      class: "extra-cls",
      ref: gotRef,
      children: "body",
    });
    expect(gotRef).toHaveBeenCalledTimes(1);
    const main = findAll(root, "main")[0]!;
    expect(main.props.class).toBe("frame extra-cls");
    expect(textOf(root)).toContain("Logs");
    expect(textOf(root)).toContain(":app");
    expect(textOf(root)).toContain("tail");
    expect(textOf(root)).toContain("&lt;/err&gt;");
    dispose();

    const minimal = mount(Frame, { title: { name: "Nodes" }, children: null });
    expect(findAll(minimal.root, "h1")[0]!.kids.map(textOf).join("")).toBe("Nodes");
    minimal.dispose();

    const scoped = mount(Frame, { title: { name: "Pods", scope: "default" }, children: null });
    expect(findAll(scoped.root, "span").some((s) => s.props.class === "t-ns")).toBe(true);
    scoped.dispose();

    const openNsPicker = vi.fn();
    const pickRoot = createNode("root");
    const stopPick = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: { openNsPicker } as any,
          get children() {
            return createComponent(Frame as any, { title: { name: "Pods", scope: "default", namespaced: true }, children: null });
          },
        }) as any,
      pickRoot,
    );
    const scopeBtn = findAll(pickRoot, "button").find((b) => b.props.class === "frame-scope-btn")!;
    expect(scopeBtn).toBeDefined();
    expect(scopeBtn.props["aria-label"]).toBe("Switch namespace (default)");
    // Interactive button must never sit inside an aria-hidden ancestor (A-27)
    let p = scopeBtn.parent;
    while (p) {
      expect(p.props["aria-hidden"]).not.toBe("true");
      p = p.parent;
    }
    const scopePrevent = vi.fn();
    scopeBtn.props.onMouseDown({ preventDefault: scopePrevent });
    expect(scopePrevent).toHaveBeenCalledTimes(1);
    scopeBtn.props.onClick();
    expect(openNsPicker).toHaveBeenCalledTimes(1);
    stopPick();

    const errBanner = mount(Banner, { level: "err", children: "failed" });
    expect(findAll(errBanner.root, "div")[0]!.props.role).toBe("alert");
    errBanner.dispose();

    const infoBanner = mount(Banner, { level: "info", children: "ok" });
    expect(findAll(infoBanner.root, "div")[0]!.props.role).toBe("status");
    infoBanner.dispose();
  });
});

describe("Diag and useNow", () => {
  let resizeCb: (() => void) | null = null;
  let disconnectSpy: ReturnType<typeof vi.fn<() => void>>;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-01-01T00:00:10Z"));
    resizeCb = null;
    disconnectSpy = vi.fn<() => void>();
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(cb: () => void) {
          resizeCb = cb;
        }
        observe() {}
        disconnect() {
          disconnectSpy();
        }
      },
    );
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("useNow ticks on interval and clears on cleanup", () => {
    let val!: () => number;
    const dispose = createRoot((d) => {
      val = useNow(1000);
      return d;
    });
    const t0 = val();
    vi.advanceTimersByTime(1000);
    expect(val()).toBe(t0 + 1000);
    dispose();
    vi.advanceTimersByTime(2000);
    expect(val()).toBe(t0 + 1000);
  });

  it("DiagLineView responds to width, failed, healthy with/without notes, and problem reports", () => {
    const onOpen = vi.fn();
    const okSec = () => ({ status: "ok" as const, severity: "ok" as const, findings: [] });
    const makeReport = (over: Partial<DiagReport> = {}): DiagReport => ({
      at: new Date(Date.now() - 5000).toISOString(),
      namespace: "",
      severity: "ok",
      nodes: okSec(),
      pods: okSec(),
      api: okSec(),
      events: okSec(),
      latency: { requests: 10, p50Ms: 5, p95Ms: 12, errorPct: 0 },
      ...over,
    });
    const okReport = makeReport({ nodes: { status: "no_access", severity: "ok", findings: [] } });
    const { root, dispose } = mount(DiagLineView, { report: okReport, failed: false, onOpen });
    const box = findAll(root, "div")[0]!;
    // Narrow: hidden
    (box as any).clientWidth = 50;
    resizeCb!();
    expect(findAll(root, "button")).toHaveLength(0);

    // Wide: shown with ok + notes
    (box as any).clientWidth = 400;
    resizeCb!();
    const btn = findAll(root, "button")[0]!;
    expect(btn.props["data-diag"]).toBe("ok");
    expect(textOf(btn)).toContain("Healthy");
    expect(textOf(btn)).toContain("checked");
    expect(btn.props.title).toContain("nodes: no access");
    const pd = vi.fn();
    btn.props.onMouseDown({ preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(1);
    btn.props.onClick();
    expect(onOpen).toHaveBeenCalledTimes(1);
    dispose();
    expect(disconnectSpy).toHaveBeenCalledTimes(1);

    // Healthy without notes
    const clean = mount(DiagLineView, { report: makeReport(), failed: false, onOpen });
    (findAll(clean.root, "div")[0] as any).clientWidth = 400;
    resizeCb!();
    expect(textOf(clean.root)).not.toContain("·");
    clean.dispose();

    // Failed state
    const failed = mount(DiagLineView, { report: null, failed: true, onOpen });
    (findAll(failed.root, "div")[0] as any).clientWidth = 400;
    resizeCb!();
    expect(textOf(failed.root)).toContain("Diagnostic n/a");
    expect(findAll(failed.root, "button")[0]!.props["aria-label"]).toBe("Cluster diagnostic: not available");
    failed.dispose();

    // Critical/warn report (no diag-dim span)
    const badReport = makeReport({
      severity: "crit",
      pods: {
        status: "ok",
        severity: "crit",
        counts: { CrashLoopBackOff: 1 },
        findings: [{ severity: "crit", kind: "CrashLoopBackOff", message: "boom", object: { kind: "Pod", namespace: "default", name: "web" } }],
      },
    });
    const bad = mount(DiagLineView, { report: badReport, failed: false, onOpen });
    (findAll(bad.root, "div")[0] as any).clientWidth = 400;
    resizeCb!();
    expect(findAll(bad.root, "button")[0]!.props["data-diag"]).toBe("crit");
    expect(textOf(bad.root)).not.toContain("checked");
    bad.dispose();
  });
});
