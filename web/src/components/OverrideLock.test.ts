import { createRoot, createSignal } from "solid-js";
import { describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import {
  createOverrideLock,
  createOverrideLocks,
  OverrideButton,
  overrideButtonTip,
  overrideLockedHint,
  OverrideNotice,
  overrideWarnText,
} from "./OverrideLock";

describe("createOverrideLock", () => {
  it("is locked while the value comes from the baseline, unlocks, relocks, and resets when the source changes", async () => {
    await createRoot(async (dispose) => {
      const [fromHelm, setFromHelm] = createSignal(false);
      const lock = createOverrideLock(fromHelm);
      // Not from Helm (console value, built-in default): nothing to lock.
      expect(lock.locked()).toBe(false);
      expect(lock.unlocked()).toBe(false);
      setFromHelm(true);
      expect(lock.locked()).toBe(true);
      expect(lock.unlocked()).toBe(false);
      lock.unlock();
      expect(lock.locked()).toBe(false);
      expect(lock.unlocked()).toBe(true);
      lock.relock();
      expect(lock.locked()).toBe(true);
      // A saved override (source no longer Helm) forgets the unlock: a later Reset to Helm starts locked.
      lock.unlock();
      setFromHelm(false);
      await Promise.resolve();
      expect(lock.unlocked()).toBe(false);
      setFromHelm(true);
      expect(lock.locked()).toBe(true);
      dispose();
    });
  });

  it("keeps one lock per key for lists of rows", () => {
    createRoot((dispose) => {
      const locks = createOverrideLocks();
      expect(locks.locked("a", true)).toBe(true);
      expect(locks.locked("a", false)).toBe(false);
      locks.unlock("a");
      expect(locks.isOpen("a")).toBe(true);
      expect(locks.locked("a", true)).toBe(false);
      expect(locks.locked("b", true)).toBe(true);
      locks.unlock("b");
      locks.relock("a");
      locks.relock("a"); // twice: no-op
      expect(locks.isOpen("a")).toBe(false);
      expect(locks.isOpen("b")).toBe(true);
      locks.relockAll();
      expect(locks.isOpen("b")).toBe(false);
      dispose();
    });
  });
});

describe("override wording", () => {
  it("names the Helm key in a cluster and the file, flag or environment outside one", () => {
    expect(overrideWarnText({ inCluster: true, helmKey: "metrics.clusters.prod", secretName: "k9w-clusters", scope: "this cluster" })).toBe(
      "Console override (stored in Secret k9w-clusters): after Save, future helm upgrade changes to metrics.clusters.prod will not apply to this cluster until you Reset to Helm.",
    );
    expect(overrideWarnText({ inCluster: true, subject: "feature-debug" })).toBe(
      "Console override: after Save, future helm upgrade changes to the Helm value of feature-debug will not apply until you Reset to Helm.",
    );
    expect(overrideWarnText({ inCluster: true })).toContain("changes to these Helm values");
    expect(overrideWarnText({ inCluster: false, localSource: "--metrics-config", scope: "this cluster" })).toBe(
      "Web override: after Save, future changes to --metrics-config will not apply to this cluster until you Reset to file.",
    );
    expect(overrideWarnText({ localReset: "Reset to default" })).toBe("Web override: after Save, future changes to the config file will not apply until you Reset to default.");
    expect(overrideButtonTip({ inCluster: true, helmKey: "ai.config", keyHint: "o" })).toBe(
      "The value comes from Helm (ai.config). Unlock the fields to edit here: Save then creates a console override (o)",
    );
    expect(overrideButtonTip({ localSource: "--ai-config" })).toBe("The value comes from --ai-config. Unlock the fields to edit here: Save then creates a console override");
    expect(overrideLockedHint({ inCluster: true, helmKey: "debug.clusters.prod", subject: "Debug", keyHint: "o" })).toBe(
      "Debug comes from Helm (debug.clusters.prod): press o or <Override in console> to edit it here",
    );
    expect(overrideLockedHint({})).toBe("this value comes from the config file: press <Override in console> to edit it here");
  });
});

describe("OverrideButton and OverrideNotice", () => {
  it("renders the button with its title and data, keeps the focus when asked, and unlocks on click", () => {
    const root = createNode("root");
    const onUnlock = vi.fn();
    const dispose = render(
      () => createComponent(OverrideButton as any, { inCluster: true, helmKey: "rightsizing.enabled", keyHint: "o", id: "rs-override", tabIndex: -1, keepFocus: true, data: { "data-x": "1" }, onUnlock }),
      root,
    );
    const btn = findAll(root, "button")[0]!;
    expect(textOf(btn)).toContain("Override in console");
    expect(btn.props.id).toBe("rs-override");
    expect(btn.props.class).toBe("btn btn-dim ovr-unlock");
    expect(btn.props["data-override-unlock"]).toBe("");
    expect(btn.props["data-x"]).toBe("1");
    expect(btn.props.tabindex).toBe(-1);
    expect(btn.props.title).toContain("Helm (rightsizing.enabled)");
    const md = { preventDefault: vi.fn() };
    btn.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    const click = { stopPropagation: vi.fn() };
    btn.props.onClick(click);
    expect(click.stopPropagation).toHaveBeenCalled();
    expect(onUnlock).toHaveBeenCalledTimes(1);
    dispose();

    const root2 = createNode("root");
    const dispose2 = render(() => createComponent(OverrideButton as any, { class: "x", onUnlock }), root2);
    const b2 = findAll(root2, "button")[0]!;
    expect(b2.props.class).toBe("btn btn-dim ovr-unlock x");
    const md2 = { preventDefault: vi.fn() };
    b2.props.onMouseDown(md2);
    expect(md2.preventDefault).not.toHaveBeenCalled();
    dispose2();
  });

  it("renders the Helm and the local warning, the extra note, and Cancel", () => {
    const root = createNode("root");
    const onCancel = vi.fn();
    const dispose = render(
      () =>
        createComponent(OverrideNotice as any, {
          inCluster: true,
          helmKey: "ai.config",
          secretName: "k9w-ai",
          note: "Only the fields you change are stored.",
          keepFocus: true,
          data: { "data-ai-override-warn": "" },
          onCancel,
        }),
      root,
    );
    const box = findAll(root, "div")[0]!;
    expect(box.props.class).toBe("cl-warn");
    expect(box.props.role).toBe("note");
    expect(box.props["data-ai-override-warn"]).toBe("");
    expect(textOf(box)).toContain(
      "Console override (stored in Secret k9w-ai): after Save, future helm upgrade changes to ai.config will not apply until you Reset to Helm. Only the fields you change are stored.",
    );
    expect(findAll(box, "code").map(textOf)).toEqual(["helm upgrade", "ai.config"]);
    const cancel = findAll(box, "button")[0]!;
    expect(cancel.props.title).toContain("Keep the Helm value");
    const md = { preventDefault: vi.fn() };
    cancel.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    cancel.props.onClick({ stopPropagation: vi.fn() });
    expect(onCancel).toHaveBeenCalledTimes(1);
    dispose();

    const root2 = createNode("root");
    const dispose2 = render(() => createComponent(OverrideNotice as any, { localSource: "--debug-clusters", scope: "this cluster", class: "set-help set-note-warn" }), root2);
    const box2 = findAll(root2, "div")[0]!;
    expect(box2.props.class).toBe("set-help set-note-warn");
    expect(textOf(box2)).toContain("Web override: after Save, future changes to --debug-clusters will not apply to this cluster until you Reset to file.");
    expect(findAll(box2, "button")).toHaveLength(0);
    dispose2();

    const root3 = createNode("root");
    const dispose3 = render(() => createComponent(OverrideNotice as any, { onCancel }), root3);
    const c3 = findAll(root3, "button")[0]!;
    expect(c3.props.title).toContain("Keep the current value");
    const md3 = { preventDefault: vi.fn() };
    c3.props.onMouseDown(md3);
    expect(md3.preventDefault).not.toHaveBeenCalled();
    dispose3();
  });
});
