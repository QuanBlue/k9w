import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import type { Binding } from "../keys";
import type { ResourceInfo } from "../resources";
import type { Route } from "../router";
import { notifyPrefsApplied } from "../prefsBus";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EditView } from "./EditView";
import { EnvCtx, type Env, type ViewHandle } from "./env";

const h = vi.hoisted(() => ({
  getObjectYaml: vi.fn(),
  revealSecret: vi.fn(),
  applyYaml: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
  takeReveal: vi.fn(() => false),
  rebase: vi.fn(),
  withVersionOf: vi.fn(),
  goneVal: null as any,
  editorText: "",
  editorCallbacks: null as any,
  editorFocus: vi.fn(),
  editorDestroy: vi.fn(),
  editorSetVim: vi.fn(),
  editorSetValue: vi.fn((v: string) => {
    h.editorText = v;
  }),
  conflictProps: null as any,
  leaveProps: null as any,
  routerGuard: null as ((to: unknown, go: () => void) => boolean) | null,
  routerGuardOff: vi.fn(),
  beforeUnloadListeners: new Set<(e: BeforeUnloadEvent) => void>(),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectYaml: (...args: unknown[]) => h.getObjectYaml(...args),
  revealSecret: (...args: unknown[]) => h.revealSecret(...args),
  applyYaml: (...args: unknown[]) => h.applyYaml(...args),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

vi.mock("../writes", async (orig) => ({
  ...(await orig<typeof import("../writes")>()),
  takeReveal: () => h.takeReveal(),
}));

vi.mock("../editor/cm", () => ({
  createEditor: (_host: unknown, initial: string, cbs: any) => {
    h.editorText = initial;
    h.editorCallbacks = cbs;
    return {
      value: () => h.editorText,
      setValue: (v: string) => h.editorSetValue(v),
      setVim: (on: boolean) => h.editorSetVim(on),
      focus: () => h.editorFocus(),
      destroy: () => h.editorDestroy(),
    };
  },
}));

vi.mock("../editor/conflict", () => ({
  rebase: (...args: unknown[]) => h.rebase(...args),
  withVersionOf: (...args: unknown[]) => h.withVersionOf(...args),
}));

vi.mock("../editor/ConflictDialog", () => ({
  default: (props: any) => {
    h.conflictProps = props;
    return createNode("conflict-dialog", `${props.title} ${props.message} ${props.theirs} ${props.mine}`);
  },
}));

vi.mock("../components/Dialogs", () => ({
  LeaveDialog: (props: any) => {
    h.leaveProps = props;
    return createNode("leave-dialog", `${props.title} ${props.message}`);
  },
}));

vi.mock("../components/Frame", () => ({
  Frame: (p: any) => [createNode("frame"), () => JSON.stringify(p.title), p.children],
  Banner: (p: any) => [createNode("banner", p.level), p.children],
}));

vi.mock("./gone", async (orig) => ({
  ...(await orig<typeof import("./gone")>()),
  useGone: () => h.goneVal,
}));

const podRes = { group: "", version: "v1", resource: "pods", kind: "Pod", urlName: "pods", namespaced: true } as ResourceInfo;
const nodeRes = { group: "", version: "v1", resource: "nodes", kind: "Node", urlName: "nodes", namespaced: false } as ResourceInfo;
const secretRes = { group: "", version: "v1", resource: "secrets", kind: "Secret", urlName: "secrets", namespaced: true } as ResourceInfo;

const flush = async () => {
  for (let i = 0; i < 4; i++) await new Promise((r) => setTimeout(r, 0));
};

function setup(opts: { res?: ResourceInfo; route?: Route; features?: Record<string, boolean> } = {}) {
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const back = vi.fn();
  const env = {
    me: { features: opts.features ?? { readOnly: false, secretReveal: true } },
    router: {
      setGuard: (fn: (to: unknown, go: () => void) => boolean) => {
        h.routerGuard = fn;
        return h.routerGuardOff;
      },
    },
    setView: (v: ViewHandle | null) => {
      view = v;
    },
    flash,
    back,
  } as unknown as Env;
  const res = opts.res ?? podRes;
  const route = opts.route ?? { ns: res.namespaced ? "default" : "_", resource: res.urlName, name: "web-0", view: "edit" };
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(EditView as any, { route, res });
        },
      }) as any,
    root,
  );
  return { root, env, flash, back, view: () => view!, dispose };
}

beforeEach(() => {
  const [gone, setGone] = createSignal<any>(null);
  h.goneVal = gone;
  (h as any).setGone = setGone;
  h.getObjectYaml.mockReset();
  h.revealSecret.mockReset();
  h.applyYaml.mockReset();
  h.withStepUp.mockClear();
  h.takeReveal.mockReset().mockReturnValue(false);
  h.rebase.mockReset();
  h.withVersionOf.mockReset();
  h.editorText = "";
  h.editorCallbacks = null;
  h.editorFocus.mockReset();
  h.editorDestroy.mockReset();
  h.editorSetVim.mockReset();
  h.editorSetValue.mockClear();
  h.conflictProps = null;
  h.leaveProps = null;
  h.routerGuard = null;
  h.routerGuardOff.mockReset();
  h.beforeUnloadListeners.clear();
  vi.stubGlobal("window", {
    addEventListener: (t: string, fn: any) => t === "beforeunload" && h.beforeUnloadListeners.add(fn),
    removeEventListener: (t: string, fn: any) => t === "beforeunload" && h.beforeUnloadListeners.delete(fn),
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("EditView", () => {
  it("handles disabled mode, cluster-scoped resources, and secret reveal confirmation", async () => {
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("storage blocked");
      },
      setItem: () => {
        throw new Error("storage blocked");
      },
    });
    const tDis = setup({ features: { readOnly: true } });
    expect(textOf(tDis.root)).toContain("read-only");
    tDis.view().act({ action: "apply" } as Binding, {} as KeyboardEvent);
    tDis.view().act({ action: "reveal" } as Binding, {} as KeyboardEvent);
    tDis.view().act({ action: "other" as any } as Binding, {} as KeyboardEvent);
    tDis.view().act({ action: "exQuit" } as Binding, {} as KeyboardEvent);
    expect(tDis.back).toHaveBeenCalledTimes(1);
    tDis.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(tDis.back).toHaveBeenCalledTimes(2);
    tDis.dispose();

    // Secret confirm phase -> reveal -> ready -> secret banner -> save (:w) re-fetches unmasked
    h.revealSecret.mockResolvedValueOnce({ yaml: "apiVersion: v1\nkind: Secret\n" });
    const tSec = setup({ res: secretRes });
    expect(textOf(tSec.root)).toContain("Press <enter> to reveal them and edit");
    expect(tSec.view().ctxs).toContain("reveal");
    tSec.view().act({ action: "reveal" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(textOf(tSec.root)).toContain("Secret values are shown in clear");

    // :w on secret re-fetches via revealSecret; test fetchYaml error during adopt
    h.editorText = "apiVersion: v1\nkind: Secret\ndata:\n  k: MQ==\n";
    h.applyYaml.mockResolvedValueOnce({ yaml: "masked", masked: true });
    h.revealSecret.mockRejectedValueOnce(new Error("refetch fail"));
    h.editorCallbacks.onWrite();
    await flush();
    expect(textOf(tSec.root)).toContain("applied, but the object could not be read again");

    // :w on secret succeeding re-fetch while user typed concurrently
    h.editorText = "user-edited";
    h.applyYaml.mockResolvedValueOnce({ yaml: "masked", masked: true });
    h.revealSecret.mockResolvedValueOnce({ yaml: "stored-v2" });
    h.withVersionOf.mockReturnValueOnce("user-edited-v2");
    h.editorCallbacks.onWrite();
    await flush();
    // Same text path:
    h.editorText = "same";
    h.applyYaml.mockResolvedValueOnce({ yaml: "stored-v3", masked: false });
    h.revealSecret.mockResolvedValueOnce({ yaml: "stored-v3" });
    h.editorCallbacks.onWrite();
    await flush();
    expect(h.editorSetValue).toHaveBeenCalledWith("stored-v3");
    tSec.dispose();

    // Cluster-scoped resource + takeReveal true skips confirm
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "kind: Node\n" });
    const tNode = setup({ res: nodeRes });
    await flush();
    expect(textOf(tNode.root)).toContain('"scope":"web-0"');
    tNode.dispose();

    h.takeReveal.mockReturnValueOnce(true);
    h.revealSecret.mockRejectedValueOnce(new Error("reveal denied"));
    const tSecErr = setup({ res: secretRes });
    await flush();
    expect(textOf(tSecErr.root)).toContain("reveal denied");
    tSecErr.dispose();
  });

  it("handles editing, dirty guards, LeaveDialog, beforeunload, :w, :wq, Ctrl-s, and gone banner", async () => {
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "v1" });
    const t = setup();
    await flush();

    // Mode change & gone banner
    h.editorCallbacks.onMode("-- INSERT --");
    expect(textOf(t.root)).toContain("-- INSERT --");
    (h as any).setGone("deleted");
    expect(textOf(t.root)).toContain("[deleted]");

    // Escape in ready phase does NOT call env.back() while Vim is On, but calls env.back() when Vim is Off
    t.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(t.back).not.toHaveBeenCalled();
    findAll(t.root, "button").find((b) => textOf(b).includes("Vim:"))!.props.onClick();
    expect(h.editorSetVim).toHaveBeenLastCalledWith(false);
    expect(textOf(t.root)).toContain("-- STANDARD --");
    t.view().act({ action: "escape" } as Binding, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(1);
    findAll(t.root, "button").find((b) => textOf(b).includes("Vim:"))!.props.onClick();
    expect(h.editorSetVim).toHaveBeenLastCalledWith(true);
    t.back.mockClear();

    // Clean buffer: <Apply> and <Apply & Back> are both disabled, and :w / :wq / Ctrl-s flash "no changes to apply" without calling applyYaml
    const applyBtn0 = findAll(t.root, "button").find((b) => String(b.props.class ?? "").split(/\s+/).includes("editor-apply"))!;
    const applyBackBtn = findAll(t.root, "button").find((b) => String(b.props.class ?? "").includes("editor-apply-back"))!;
    expect(applyBtn0.props.disabled).toBe(true);
    expect(applyBackBtn.props.disabled).toBe(true);
    t.view().act({ action: "exWrite" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(h.applyYaml).not.toHaveBeenCalled();
    expect(t.flash).toHaveBeenLastCalledWith("no changes to apply");
    t.view().act({ action: "exWriteQuit" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(h.applyYaml).not.toHaveBeenCalled();
    expect(t.flash).toHaveBeenLastCalledWith("no changes to apply");
    expect(t.back).toHaveBeenCalledTimes(1);
    t.back.mockClear();

    // Dirty buffer enables <Apply> and <Apply & Back>, and exWrite / exWriteQuit / Apply & Back send applyYaml
    h.editorText = "v1-edit";
    h.editorCallbacks.onChange();
    expect(applyBtn0.props.disabled).toBe(false);
    expect(applyBackBtn.props.disabled).toBe(false);
    h.applyYaml.mockResolvedValue({ yaml: "v1-edit" });
    t.view().act({ action: "exWrite" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(h.applyYaml).toHaveBeenCalled();

    h.editorText = "v1-edit2";
    h.editorCallbacks.onChange();
    t.view().act({ action: "exWriteQuit" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(t.back).toHaveBeenCalledTimes(1);
    t.view().act({ action: "exQuit" } as Binding, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(2);
    t.back.mockClear();

    h.editorText = "v1-edit3";
    h.editorCallbacks.onChange();
    applyBackBtn.props.onClick();
    await flush();
    expect(t.back).toHaveBeenCalledTimes(1);
    t.back.mockClear();

    // Clean guard & beforeunload
    expect(h.routerGuard!({}, vi.fn())).toBe(true);
    const unloadClean = { preventDefault: vi.fn(), returnValue: "x" } as unknown as BeforeUnloadEvent;
    for (const fn of h.beforeUnloadListeners) fn(unloadClean);
    expect(unloadClean.preventDefault).not.toHaveBeenCalled();

    // Make dirty
    h.editorText = "v2";
    h.editorCallbacks.onChange();
    expect(textOf(t.root)).toContain("modified");
    const applyBtn = findAll(t.root, "button").find((b) => String(b.props.class ?? "").split(/\s+/).includes("editor-apply"))!;
    h.applyYaml.mockResolvedValueOnce({ yaml: "v2" });
    applyBtn.props.onClick();
    await flush();
    h.editorText = "v2b";
    h.editorCallbacks.onChange();

    // Dirty beforeunload prevents default
    const unloadDirty = { preventDefault: vi.fn(), returnValue: "x" } as unknown as BeforeUnloadEvent;
    for (const fn of h.beforeUnloadListeners) fn(unloadDirty);
    expect(unloadDirty.preventDefault).toHaveBeenCalledTimes(1);

    // Dirty router guard opens LeaveDialog; leave() while dialog open is a no-op
    const go = vi.fn();
    expect(h.routerGuard!({}, go)).toBe(false);
    expect(h.leaveProps?.title).toContain("Unsaved changes");
    h.editorCallbacks.onQuit();
    expect(t.back).not.toHaveBeenCalled();

    // LeaveDialog cancel closes dialog
    h.leaveProps.onCancel();
    await flush();
    expect(h.editorFocus).toHaveBeenCalled();

    // onQuit when no dialog calls env.back()
    h.editorCallbacks.onQuit();
    expect(t.back).toHaveBeenCalledTimes(1);

    // LeaveDialog discard clears dirty and calls go()
    h.routerGuard!({}, go);
    h.leaveProps.onDiscard();
    expect(go).toHaveBeenCalledTimes(1);

    // LeaveDialog save applies and calls go()
    h.editorText = "v3";
    h.editorCallbacks.onChange();
    h.routerGuard!({}, go);
    h.applyYaml.mockResolvedValueOnce({ yaml: "v3" });
    h.leaveProps.onSave();
    await flush();
    expect(go).toHaveBeenCalledTimes(2);

    // onWrite with concurrent edit where withVersionOf returns null
    h.editorText = "v4";
    h.applyYaml.mockImplementationOnce(async () => {
      h.editorText = "v4-typed";
      return { yaml: "v4-stored" };
    });
    h.withVersionOf.mockReturnValueOnce(null);
    h.editorCallbacks.onWrite();
    await flush();

    // onWrite with concurrent edit where withVersionOf returns updated text
    h.editorText = "v5";
    h.applyYaml.mockImplementationOnce(async () => {
      h.editorText = "v5-typed";
      return { yaml: "v5-stored" };
    });
    h.withVersionOf.mockReturnValueOnce("v5-merged");
    h.editorCallbacks.onWrite();
    await flush();
    expect(h.editorSetValue).toHaveBeenLastCalledWith("v5-merged");

    // onSave, onWriteQuit, and apply action
    h.applyYaml.mockResolvedValue({ yaml: "ok" });
    h.editorText = "v6";
    h.editorCallbacks.onSave();
    await flush();
    h.editorText = "v7";
    h.editorCallbacks.onWriteQuit();
    await flush();
    h.editorText = "v8";
    t.view().act({ action: "apply" } as Binding, {} as KeyboardEvent);
    await flush();

    t.dispose();
    expect(h.editorDestroy).toHaveBeenCalledTimes(1);
    expect(h.routerGuardOff).toHaveBeenCalledTimes(1);
    expect(h.beforeUnloadListeners.size).toBe(0);
  });

  it("handles edit conflicts (rebase retry, conflict dialog reload/close), save errors, masked load, and unmount races", async () => {
    // Masked YAML on load throws
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "x", masked: true });
    const tMask = setup();
    await flush();
    expect(textOf(tMask.root)).toContain("masked some values");
    tMask.dispose();

    // Load normally
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "orig" });
    const t = setup();
    await flush();

    // Rebase succeeds on first conflict, then apply succeeds
    h.editorText = "edited";
    h.applyYaml.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "conflict")).mockResolvedValueOnce({ yaml: "rebased" });
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "theirs-1" });
    h.rebase.mockReturnValueOnce("rebased");
    h.editorCallbacks.onSave();
    await flush();
    expect(h.editorSetValue).toHaveBeenCalledWith("rebased");
    expect(t.flash).toHaveBeenCalledWith("applied Pod default/web-0", "ok");

    // Conflict after 3 rebase attempts -> opens ConflictDialog
    h.editorText = "edited-2";
    h.applyYaml.mockRejectedValue(new ApiError(409, "edit_conflict", "still conflicting"));
    h.getObjectYaml.mockResolvedValue({ yaml: "theirs-2" });
    h.rebase.mockReturnValue("rebased-again");
    h.editorCallbacks.onWrite();
    await flush();
    expect(h.conflictProps?.message).toBe("still conflicting");

    // ConflictDialog onClose, onCopyMine (success & failure), then onOverwrite (missing RV, error, busy guard, success)
    h.conflictProps.onClose();
    await flush();
    h.editorText = "edited-3";
    h.applyYaml.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "still conflicting"));
    h.rebase.mockReturnValueOnce(null);
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "theirs-2" });
    h.editorCallbacks.onWrite();
    await flush();

    // onCopyMine success & failure
    const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("denied"));
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    h.conflictProps.onCopyMine();
    await flush();
    expect(t.flash).toHaveBeenLastCalledWith("copied your YAML");
    h.conflictProps.onCopyMine();
    await flush();
    expect(t.flash).toHaveBeenLastCalledWith("could not copy YAML", "warn");

    // onOverwrite when withVersionOf returns null -> sets error and closes dialog
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "theirs-null" });
    h.withVersionOf.mockReturnValueOnce(null);
    await h.conflictProps.onOverwrite();
    await flush();
    expect(textOf(t.root)).toContain("cannot overwrite automatically");

    // Re-open conflict dialog, then onOverwrite when fetchYaml rejects
    h.editorText = "edited-4";
    h.applyYaml.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "still conflicting"));
    h.rebase.mockReturnValueOnce(null);
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "theirs-2" });
    h.editorCallbacks.onWrite();
    await flush();
    h.getObjectYaml.mockRejectedValueOnce(new Error("fetch failed"));
    await h.conflictProps.onOverwrite();
    await flush();
    expect(textOf(t.root)).toContain("fetch failed");

    // Re-open conflict dialog, test double-click busy guard and successful overwrite
    h.editorText = "edited-5";
    h.applyYaml.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "still conflicting")).mockResolvedValueOnce({ yaml: "overwritten" });
    h.rebase.mockReturnValueOnce(null);
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "theirs-2" });
    h.editorCallbacks.onWrite();
    await flush();
    let resolveOw!: (v: any) => void;
    h.getObjectYaml.mockImplementationOnce(() => new Promise((r) => (resolveOw = r)));
    h.withVersionOf.mockReturnValueOnce("mine-v3");
    const ow1 = h.conflictProps.onOverwrite();
    void h.conflictProps.onOverwrite(); // busy() guard
    resolveOw({ yaml: "theirs-3" });
    await ow1;
    await flush();
    expect(h.withVersionOf).toHaveBeenCalledWith(expect.any(String), "theirs-3");
    expect(h.editorSetValue).toHaveBeenCalledWith("mine-v3");

    // Re-trigger conflict with rebase returning null -> onReload
    h.editorText = "edited-6";
    h.applyYaml.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "still conflicting"));
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "theirs-4" });
    h.rebase.mockReturnValueOnce(null);
    h.editorCallbacks.onWrite();
    await flush();
    h.conflictProps.onReload();
    expect(t.flash).toHaveBeenLastCalledWith("reloaded Pod default/web-0: your edits were dropped", "warn");

    // Save error codes: masked_values, object_deleted, missing_resource_version, generic
    h.editorText = "edited-err1";
    h.applyYaml.mockRejectedValueOnce(new ApiError(400, "masked_values", "masked"));
    h.editorCallbacks.onWrite();
    await flush();
    expect(textOf(t.root)).toContain("Masked values cannot be applied");

    h.editorText = "edited-err2";
    h.applyYaml.mockRejectedValueOnce(new ApiError(404, "object_deleted", "gone"));
    h.editorCallbacks.onWrite();
    await flush();
    expect(textOf(t.root)).toContain("apply failed: gone");

    h.editorText = "edited-err3";
    h.applyYaml.mockRejectedValueOnce(new ApiError(400, "missing_resource_version", "no rv"));
    h.editorCallbacks.onWrite();
    await flush();
    expect(textOf(t.root)).toContain("apply failed: no rv");

    h.editorText = "edited-err4";
    h.applyYaml.mockRejectedValueOnce(new Error("network"));
    h.editorCallbacks.onWrite();
    await flush();
    expect(textOf(t.root)).toContain("network");

    // Busy guard skips overlapping save
    let resolveApply!: (v: any) => void;
    h.editorText = "edited-busy";
    h.applyYaml.mockImplementationOnce(() => new Promise((r) => (resolveApply = r)));
    h.editorCallbacks.onWrite();
    const callsDuringBusy = h.applyYaml.mock.calls.length;
    h.editorCallbacks.onWrite();
    expect(h.applyYaml).toHaveBeenCalledTimes(callsDuringBusy);
    // Dispose while apply pending -> !alive on resolve
    t.dispose();
    resolveApply({ yaml: "late" });
    await flush();

    // Unmount during initial load resolve & reject
    let resolveLoad!: (v: any) => void;
    h.getObjectYaml.mockImplementationOnce(() => new Promise((r) => (resolveLoad = r)));
    const tU1 = setup();
    tU1.dispose();
    resolveLoad({ yaml: "late" });
    await flush();

    let rejectLoad!: (e: unknown) => void;
    h.getObjectYaml.mockImplementationOnce(() => new Promise((_, rej) => (rejectLoad = rej)));
    const tU2 = setup();
    tU2.dispose();
    rejectLoad(new Error("late err"));
    await flush();

    // Unmount during apply reject
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "init" });
    const tU3 = setup();
    await flush();
    let rejectApply!: (e: unknown) => void;
    h.editorText = "init-mod";
    h.applyYaml.mockImplementationOnce(() => new Promise((_, rej) => (rejectApply = rej)));
    h.editorCallbacks.onWrite();
    tU3.dispose();
    rejectApply(new Error("late apply err"));
    await flush();

    // Unmount during conflict fetchYaml
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "init" });
    const tU4 = setup();
    await flush();
    let resolveTheirs!: (v: any) => void;
    h.editorText = "init-mod";
    h.applyYaml.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "c"));
    h.getObjectYaml.mockImplementationOnce(() => new Promise((r) => (resolveTheirs = r)));
    h.editorCallbacks.onWrite();
    await flush();
    tU4.dispose();
    resolveTheirs({ yaml: "theirs" });
    await flush();

    // Unmount during conflict fetchYaml rejection (outer catch with !alive)
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "init" });
    const tU4b = setup();
    await flush();
    let rejectTheirs!: (e: unknown) => void;
    h.editorText = "init-mod";
    h.applyYaml.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "c"));
    h.getObjectYaml.mockImplementationOnce(() => new Promise((_, rej) => (rejectTheirs = rej)));
    h.editorCallbacks.onWrite();
    await flush();
    tU4b.dispose();
    rejectTheirs(new Error("theirs failed"));
    await flush();

    // Unmount right after conflict fetchYaml resolves (during ConflictDialog dynamic import)
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "init" });
    const tU4c = setup();
    await flush();
    let resolveTheirs2!: (v: any) => void;
    h.editorText = "init-mod";
    h.applyYaml.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "c"));
    h.getObjectYaml.mockImplementationOnce(() => new Promise((r) => (resolveTheirs2 = r)));
    h.conflictProps = null;
    h.rebase.mockImplementationOnce(() => {
      tU4c.dispose();
      return null;
    });
    h.editorCallbacks.onWrite();
    await flush();
    resolveTheirs2({ yaml: "theirs" });
    await flush();
    expect(h.conflictProps).toBeNull();

    // Unmount during adopt fetchYaml resolve & reject
    h.takeReveal.mockReturnValueOnce(true);
    h.revealSecret.mockResolvedValueOnce({ yaml: "s1" });
    const tU5 = setup({ res: secretRes });
    await flush();
    let resolveAdopt!: (v: any) => void;
    h.editorText = "s1-mod";
    h.applyYaml.mockResolvedValueOnce({ yaml: "masked", masked: true });
    h.revealSecret.mockImplementationOnce(() => new Promise((r) => (resolveAdopt = r)));
    h.editorCallbacks.onWrite();
    await flush();
    tU5.dispose();
    resolveAdopt({ yaml: "s2" });
    await flush();

    h.takeReveal.mockReturnValueOnce(true);
    h.revealSecret.mockResolvedValueOnce({ yaml: "s1" });
    const tU6 = setup({ res: secretRes });
    await flush();
    let rejectAdopt!: (e: unknown) => void;
    h.editorText = "s1-mod";
    h.applyYaml.mockResolvedValueOnce({ yaml: "masked", masked: true });
    h.revealSecret.mockImplementationOnce(() => new Promise((_, rej) => (rejectAdopt = rej)));
    h.editorCallbacks.onWrite();
    await flush();
    tU6.dispose();
    rejectAdopt(new Error("late adopt err"));
    await flush();

    // Unmount during ConflictDialog onOverwrite fetchYaml
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "init" });
    const tU7 = setup();
    await flush();
    h.editorText = "init-mod";
    h.applyYaml.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "c"));
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "theirs" });
    h.rebase.mockReturnValueOnce(null);
    h.editorCallbacks.onWrite();
    await flush();
    let resolveOwUnmount!: (v: any) => void;
    h.getObjectYaml.mockImplementationOnce(() => new Promise((r) => (resolveOwUnmount = r)));
    const pOwUnmount = h.conflictProps.onOverwrite();
    tU7.dispose();
    resolveOwUnmount({ yaml: "theirs-late" });
    await pOwUnmount;
    await flush();
  });
});

describe("EditView: retry and account preferences", () => {
  it("reads the object again from the key and from the error panel, and follows a synced Vim choice", async () => {
    const store = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => void store.set(k, v),
      removeItem: (k: string) => void store.delete(k),
    });
    h.getObjectYaml.mockRejectedValueOnce(new Error("boom")).mockRejectedValueOnce(new Error("still boom")).mockResolvedValue({ yaml: "kind: Pod\n" });
    const t = setup();
    await flush();
    expect(textOf(t.root)).toContain("boom");

    t.view().act({ action: "retry" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(textOf(t.root)).toContain("still boom");
    const retry = findAll(t.root, "button").find((b) => /retry/i.test(textOf(b)))!;
    retry.props.onClick({ preventDefault() {}, stopPropagation() {} });
    await flush();
    expect(h.getObjectYaml).toHaveBeenCalledTimes(3);

    // Vim switched off on another device: the open editor follows.
    store.set("k9w.vim", "0");
    notifyPrefsApplied();
    expect(h.editorSetVim).toHaveBeenLastCalledWith(false);
    expect(textOf(t.root)).toContain("-- STANDARD --");
    store.set("k9w.vim", "1");
    notifyPrefsApplied();
    expect(h.editorSetVim).toHaveBeenLastCalledWith(true);
    t.dispose();
  });
});

describe("EditView: a slow read", () => {
  afterEach(() => vi.useRealTimers());

  it("says how long it has been waiting", async () => {
    vi.useFakeTimers();
    h.getObjectYaml.mockReturnValueOnce(new Promise(() => {}));
    const t = setup();
    const before = textOf(t.root);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(textOf(t.root)).not.toBe(before);
    expect(textOf(t.root)).toMatch(/\d+ ?s/);
    t.dispose();
  });
});

describe("EditView: Vim off, keys before the object is read, and leaving mid-overwrite", () => {
  const storeWith = (vim: string) => vi.stubGlobal("localStorage", { getItem: (k: string) => (k === "k9w.vim" ? vim : null), setItem() {}, removeItem() {} });
  const act = (t: ReturnType<typeof setup>, action: string) => t.view().act({ action } as Binding, {} as KeyboardEvent);

  it("starts with no Vim mode line and ignores save and retry until there is something to save", async () => {
    storeWith("0");
    h.getObjectYaml.mockReturnValueOnce(new Promise(() => {}));
    const t = setup();
    expect(textOf(t.root)).not.toContain("-- NORMAL --");
    act(t, "exWrite");
    act(t, "exWriteQuit");
    act(t, "retry");
    await flush();
    expect(h.applyYaml).not.toHaveBeenCalled();
    expect(h.getObjectYaml).toHaveBeenCalledTimes(1);
    expect(t.back).not.toHaveBeenCalled();
    t.dispose();
  });

  it("says nothing when the view closed while the overwrite read failed", async () => {
    storeWith("1");
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "orig" });
    const t = setup();
    await flush();
    h.editorText = "mine";
    h.applyYaml.mockRejectedValueOnce(new ApiError(409, "edit_conflict", "changed"));
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "theirs" });
    h.rebase.mockReturnValueOnce(null);
    h.editorCallbacks.onWrite();
    await flush();
    let fail!: (e: unknown) => void;
    h.getObjectYaml.mockReturnValueOnce(new Promise((_, r) => (fail = r)));
    const done = h.conflictProps.onOverwrite();
    await flush();
    t.dispose();
    fail(new Error("late"));
    await done;
    await flush();
    expect(t.flash).not.toHaveBeenCalled();
    expect(textOf(t.root)).not.toContain("late");
  });
});
