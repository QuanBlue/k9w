import { describe, expect, it } from "vitest";
import { bindingsFor, type KeyCtx } from "../keys";
import { ctxKey, keepsNative, placeInfoTip, placeMenu, rowMenuItems } from "./ctxmenu";

const POD: KeyCtx[] = ["global", "nav", "table", "res", "nsKeys", "pod", "alllogs", "usage", "marks", "owner", "delete", "edit", "kill", "scale"];

describe("rowMenuItems", () => {
  const items = rowMenuItems(bindingsFor(POD));
  const acts = items.map((i) => i.action);

  it("lists Enter first, then the row actions of the hints", () => {
    expect(acts[0]).toBe("select");
    expect(items[0]).toMatchObject({ key: "enter", press: "Enter" });
    expect(acts).toEqual(expect.arrayContaining(["describe", "yaml", "logs", "shell", "edit", "delete", "kill", "scale"]));
  });

  it("shows the key as the hints do and presses the first key of the binding", () => {
    const del = items.find((i) => i.action === "delete")!;
    expect(del).toMatchObject({ key: "ctrl-d", press: "C-d", label: "Delete" });
    expect(items.find((i) => i.action === "shell")).toMatchObject({ key: "s", press: "s" });
  });

  it("leaves out what is not about the row", () => {
    for (const a of ["help", "down", "up", "filter", "escape", "ai", "nsFav", "sortName", "command", "wide"]) expect(acts).not.toContain(a);
  });

  it("leaves out the hidden actions (disabled on the server or denied to the role)", () => {
    const some = rowMenuItems(bindingsFor(POD), {}, ["delete", "kill", "shell"]).map((i) => i.action);
    expect(some).not.toContain("delete");
    expect(some).not.toContain("kill");
    expect(some).not.toContain("shell");
    expect(some).toContain("edit");
  });

  it("uses the label the view gives (Enter on a Deployment says Pods)", () => {
    expect(rowMenuItems(bindingsFor(POD), { select: "Containers" })[0]).toMatchObject({ action: "select", label: "Containers" });
  });

  it("lists a repeated action once", () => {
    expect(acts.length).toBe(new Set(acts).size);
  });

  it("offers nothing for a view without row actions", () => {
    expect(rowMenuItems(bindingsFor(["global", "nav"]))).toEqual([]);
  });

  it("lists an action once when two bindings have it", () => {
    const twice = rowMenuItems([
      { keys: ["d"], action: "describe", help: "Describe", hint: true, ctx: "table", group: "resource" },
      { keys: ["D"], action: "describe", help: "Describe again", hint: true, ctx: "pod", group: "resource" },
    ] as never);
    expect(twice).toEqual([{ action: "describe", label: "Describe", key: "d", press: "d" }]);
  });

  it("shows two actions with the same label as one row with both keys, running the first", () => {
    const containers = rowMenuItems(bindingsFor(["global", "nav", "table", "pod"]), { select: "Logs" });
    const logs = containers.filter((i) => i.label === "Logs");
    expect(logs).toEqual([{ action: "select", label: "Logs", key: "enter", press: "Enter", alsoKeys: ["l"] }]);
    expect(containers.map((i) => i.label)).not.toContain("Logs (all containers)");
    // The same key twice is shown once.
    const twice = rowMenuItems([
      { keys: ["l"], action: "logs", help: "Logs", hint: true, ctx: "pod", group: "resource" },
      { keys: ["l"], action: "wlogs", help: "Logs", hint: true, ctx: "wlogs", group: "resource" },
    ] as never);
    expect(twice).toEqual([{ action: "logs", label: "Logs", key: "l", press: "l" }]);
  });

  it("carries binding info and view info overrides, and keeps only top-level cluster actions in the row menu", () => {
    const clusterBindings = bindingsFor(["global", "nav", "table", "clusters"]);
    const clusters = rowMenuItems(
      clusterBindings,
      { select: "Open" },
      [],
      { select: "Switch to this cluster and browse its resources." },
    );
    expect(clusters.map((i) => [i.label, i.key])).toEqual([
      ["Open", "enter"],
      ["Edit", "e"],
      ["Test connection", "t"],
      ["Delete", "ctrl-d"],
    ]);
    for (const item of clusters) {
      expect(item.info, item.action).toBeTruthy();
      expect(item.label.split(/\s+/).length, item.label).toBeLessThanOrEqual(3);
    }
    expect(clusters[0]!.info).toBe("Switch to this cluster and browse its resources.");
    // Edit info lists the tabs it opens
    const editInfo = clusters.find((i) => i.action === "clusterEdit")!.info!;
    for (const tab of ["General", "Access", "Label & colour", "Metrics source", "Right-sizing", "RBAC YAML"]) {
      expect(editInfo).toContain(tab);
    }
    // Shortcuts (x, m, p, shift-r, y, i) stay bound for keyboard and ? help, but stay out of the row menu.
    for (const shortcut of ["clusterAccess", "clusterLook", "clusterMetrics", "clusterSizing", "clusterRbac", "clusterInfo"]) {
      expect(clusterBindings.some((b) => b.action === shortcut)).toBe(true);
      expect(clusters.some((i) => i.action === shortcut)).toBe(false);
    }
    // Override wins over Binding.info
    const custom = rowMenuItems(clusterBindings, {}, [], { clusterEdit: "Custom edit info" });
    expect(custom.find((i) => i.action === "clusterEdit")!.info).toBe("Custom edit info");
  });
});

describe("placeInfoTip", () => {
  const view = { w: 1000, h: 600 };
  const tip = { w: 260, h: 70 };

  it("places to the right of the menu aligned with the row when it fits", () => {
    expect(placeInfoTip({ left: 200, top: 100, width: 220, height: 240 }, { top: 180, height: 20 }, tip, view)).toEqual({
      left: 428,
      top: 176,
      side: "right",
    });
  });

  it("flips to the left when it would overflow the right edge of the viewport", () => {
    expect(placeInfoTip({ left: 720, top: 100, width: 220, height: 240 }, { top: 180, height: 20 }, tip, view)).toEqual({
      left: 452,
      top: 176,
      side: "left",
    });
  });

  it("clamps inside the viewport when neither side has enough room, picking the wider side", () => {
    const narrow = { w: 400, h: 300 };
    // More room on the right
    const r = placeInfoTip({ left: 40, top: 20, width: 150, height: 180 }, { top: 10, height: 20 }, { w: 250, h: 80 }, narrow, 8, 8);
    expect(r).toEqual({ left: 142, top: 8, side: "right" });
    // More room on the left
    const l = placeInfoTip({ left: 210, top: 20, width: 150, height: 180 }, { top: 260, height: 20 }, { w: 250, h: 80 }, narrow, 8, 8);
    expect(l).toEqual({ left: 8, top: 212, side: "left" });
  });
});

describe("placeMenu", () => {
  const view = { w: 1000, h: 600 };
  const size = { w: 200, h: 150 };

  it("opens at the pointer when it fits", () => {
    expect(placeMenu({ x: 100, y: 80 }, size, view)).toMatchObject({ left: 100, top: 80 });
  });
  it("moves back from the right and bottom edges", () => {
    const p = placeMenu({ x: 990, y: 590 }, size, view, 8);
    expect(p.left).toBe(1000 - 8 - 200);
    expect(p.top).toBe(600 - 8 - 150);
  });
  it("keeps clear of the top and left edges", () => {
    expect(placeMenu({ x: -5, y: 0 }, size, view, 8)).toMatchObject({ left: 8, top: 8 });
  });
  it("a menu taller than the window scrolls inside it", () => {
    const p = placeMenu({ x: 10, y: 300 }, { w: 200, h: 900 }, view, 8);
    expect(p.maxH).toBe(584);
    expect(p.top).toBe(8);
  });
});

describe("ctxKey", () => {
  const k = (key: string, extra = {}) => ctxKey({ key, ...extra }, 3, 1);
  it("moves with the arrows and j/k, wrapping at the ends", () => {
    expect(k("ArrowDown").act).toEqual({ kind: "move", to: 2 });
    expect(k("j").act).toEqual({ kind: "move", to: 2 });
    expect(k("k").act).toEqual({ kind: "move", to: 0 });
    expect(ctxKey({ key: "ArrowDown" }, 3, 2).act).toEqual({ kind: "move", to: 0 });
    expect(ctxKey({ key: "ArrowUp" }, 3, 0).act).toEqual({ kind: "move", to: 2 });
  });
  it("Enter runs the item under the cursor, Esc closes", () => {
    expect(k("Enter").act).toEqual({ kind: "choose", at: 1 });
    expect(k("Escape").act).toEqual({ kind: "close" });
  });
  it("Home/g and End/G go to the ends; Space runs, Tab closes", () => {
    expect(k("Home").act).toEqual({ kind: "move", to: 0 });
    expect(k("g").act).toEqual({ kind: "move", to: 0 });
    expect(k("End").act).toEqual({ kind: "move", to: 2 });
    expect(k("G").act).toEqual({ kind: "move", to: 2 });
    expect(k(" ").act).toEqual({ kind: "choose", at: 1 });
    expect(k("Tab").act).toEqual({ kind: "close" });
  });
  it("an empty menu holds nothing", () => {
    expect(ctxKey({ key: "j" }, 0, 0)).toEqual({ act: { kind: "none" }, held: false });
  });
  it("holds every other key, so the keys of the app do not act under the dim", () => {
    expect(k("d")).toEqual({ act: { kind: "none" }, held: true });
  });
  it("leaves ctrl combinations to the browser", () => {
    expect(k("r", { ctrlKey: true }).held).toBe(false);
  });
});

describe("keepsNative", () => {
  const el = (matches: boolean) => ({ closest: () => (matches ? {} : null) });
  it("keeps the browser's menu on a field, an editor or the terminal", () => {
    expect(keepsNative(el(true), false)).toBe(true);
  });
  it("keeps it on selected text", () => {
    expect(keepsNative(el(false), true)).toBe(true);
  });
  it("drops it elsewhere", () => {
    expect(keepsNative(el(false), false)).toBe(false);
    expect(keepsNative(null, false)).toBe(false);
  });
});
