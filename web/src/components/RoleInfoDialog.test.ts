import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AdminCluster, AdminGroup } from "../api";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { groupRows, RoleInfoDialog } from "./RoleInfoDialog";

const cluster = (id: string, access: AdminCluster["access"] = []): AdminCluster =>
  ({
    id,
    name: id,
    status: "ok",
    access,
  }) as unknown as AdminCluster;

const groupDetail = (name: string, overrides: Partial<AdminGroup> = {}): AdminGroup =>
  ({
    name,
    bindings: [],
    members: 1,
    ...overrides,
  }) as unknown as AdminGroup;

beforeEach(() => {
  vi.stubGlobal("document", {
    activeElement: null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    getElementById: vi.fn(() => null),
  });
  vi.stubGlobal("window", {
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    innerHeight: 800,
    innerWidth: 1200,
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("groupRows", () => {
  it("summarizes cluster access per cluster and falls back to 'no access'", () => {
    const clusters = [
      cluster("prod", [{ subject: "group", name: "dev", role: "viewer", namespaces: ["app"] }]),
      cluster("staging", []),
    ];
    expect(groupRows(clusters, "dev")).toEqual([
      { id: "prod", text: "viewer in app" },
      { id: "staging", text: "no access" },
    ]);
  });
});

describe("RoleInfoDialog", () => {
  it("renders built-in and custom group pages, cluster rows, warnings, and switches pages via keys and buttons", () => {
    const root = createNode("root");
    const onClose = vi.fn();
    const clusters = [
      cluster("prod", []),
      cluster("dev", []),
    ];
    const details = [groupDetail("k9w:viewer")];

    const dispose = render(
      () =>
        createComponent(RoleInfoDialog as any, {
          group: "k9w:viewer",
          groups: ["k9w:viewer", "team-alpha"],
          details,
          clusters,
          onClose,
        }) as any,
      root,
    );

    // Page 0: This group (built-in, with detail and "no cluster" warning active)
    const p0 = textOf(root);
    expect(p0).toContain("k9w:viewer");
    expect(p0).toContain("(built-in)");
    expect(p0).toContain("ACCESS (primary cluster's RBAC):");
    expect(p0).toContain("prod: no access");
    expect(p0).toContain("(this group, now)");

    // Switch group via Select to a custom group with no detail entry
    const selectTrigger = findAll(root, "button").find((n) => n.props["aria-label"] === "Group")!;
    selectTrigger.props.onClick?.({ detail: 1 });
    const opts = findAll(root, "li").filter((d) => d.props.role === "option");
    const customOpt = opts.find((o) => textOf(o).includes("team-alpha"));
    expect(customOpt).toBeDefined();
    customOpt!.props.onMouseDown?.({ preventDefault: vi.fn() });
    customOpt!.props.onClick?.({ preventDefault: vi.fn() });

    expect(textOf(root)).toContain("team-alpha");
    expect(textOf(root)).toContain("(custom)");
    expect(textOf(root)).not.toContain("ACCESS (primary cluster's RBAC):");

    // Keyboard page switching on .role-form
    const form = findAll(root, "div").find((n) => String(n.props.class ?? "").includes("role-form"))!;
    const pd = vi.fn();
    const sp = vi.fn();
    // Ignored keys: non-1..4 and modifier keys
    form.props.onKeyDown({ key: "5", ctrlKey: false, metaKey: false, altKey: false, preventDefault: pd, stopPropagation: sp });
    form.props.onKeyDown({ key: "2", ctrlKey: true, metaKey: false, altKey: false, preventDefault: pd, stopPropagation: sp });
    expect(pd).not.toHaveBeenCalled();

    // Key "2" switches to Access roles page
    form.props.onKeyDown({ key: "2", ctrlKey: false, metaKey: false, altKey: false, preventDefault: pd, stopPropagation: sp });
    expect(pd).toHaveBeenCalledTimes(1);
    expect(sp).toHaveBeenCalledTimes(1);
    const p1 = textOf(root);
    expect(p1).toContain("cluster-admin (k9w cluster admin)");
    expect(p1).toContain("The k9w cluster admin");

    // Key "3" switches to Compare page
    form.props.onKeyDown({ key: "3", ctrlKey: false, metaKey: false, altKey: false, preventDefault: pd, stopPropagation: sp });
    const p2 = textOf(root);
    expect(p2).toContain("Capability");
    expect(p2).toContain("✓");
    expect(p2).toContain("×");

    // Key "4" switches to the Columns glossary page of the Users table
    form.props.onKeyDown({ key: "4", ctrlKey: false, metaKey: false, altKey: false, preventDefault: pd, stopPropagation: sp });
    expect(textOf(root)).toContain("What the columns of the Users table show");
    expect(textOf(root)).not.toContain("Capability");

    // Click page tab buttons to switch back to page 0
    const tabBtns = findAll(root, "button").filter((b) => textOf(b).startsWith("1 ") || textOf(b).startsWith("2 "));
    tabBtns[0]!.props.onClick();
    expect(textOf(root)).toContain("Warnings in the Users table");

    // Pressing '?' opens ShortcutsModal and closing it dismisses it
    const qPd = vi.fn();
    const qSp = vi.fn();
    form.props.onKeyDown({ key: "?", ctrlKey: false, metaKey: false, altKey: false, preventDefault: qPd, stopPropagation: qSp });
    expect(qPd).toHaveBeenCalledTimes(1);
    expect(qSp).toHaveBeenCalledTimes(1);
    expect(textOf(root)).toContain("KEYBOARD SHORTCUTS");
    expect(textOf(root)).toContain("Roles dialog shortcuts");
    const closeKeys = findAll(root, "button").find((b) => b.props["aria-label"] === "Close keyboard shortcuts")!;
    closeKeys.props.onClick();
    expect(textOf(root)).not.toContain("KEYBOARD SHORTCUTS");

    // Close button and Modal backdrop click call onClose
    const closeBtn = findAll(root, "button").find((b) => textOf(b).includes("Close"))!;
    closeBtn.props.onClick();
    const overlay = findAll(root, "div").find((d) => String(d.props.class ?? "").includes("overlay"))!;
    overlay.props.onMouseDown({ target: overlay, currentTarget: overlay, preventDefault: vi.fn() });
    expect(onClose).toHaveBeenCalledTimes(2);

    dispose();
  });

  it("shows fallback message when clusters list is empty", () => {
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(RoleInfoDialog as any, {
          group: "k9w:admin",
          groups: ["k9w:admin"],
          details: [],
          clusters: [],
          onClose: vi.fn(),
        }) as any,
      root,
    );

    expect(textOf(root)).toContain("The access tables could not be read.");
    dispose();
  });
});
