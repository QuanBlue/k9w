import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRoot, createSignal } from "solid-js";
import type { Node as BaseNode } from "../test/renderer";
import { setRowMenuSource } from "../components/ContextMenu";

interface DomNode extends BaseNode {
  clientWidth: number;
  clientHeight: number;
  scrollWidth: number;
  scrollLeft: number;
  scrollTop: number;
  offsetWidth: number;
  style: { setProperty: ReturnType<typeof vi.fn>; props: Record<string, string> };
  listeners: Map<string, Set<(e: unknown) => void>>;
  addEventListener: (type: string, fn: (e: unknown) => void) => void;
  removeEventListener: (type: string, fn: (e: unknown) => void) => void;
  getBoundingClientRect: () => { width: number; height: number };
  querySelectorAll: (sel: string) => DomNode[];
}

const domState = vi.hoisted(() => ({
  clientWidth: 1000,
  clientHeight: 380,
  scrollWidth: 1200,
  scrollLeft: 50,
  probeWidth: 400, // 400 / 50 = 8px per char
  actWidths: [] as number[],
  roCallbacks: [] as (() => void)[],
  roDisconnect: vi.fn(),
  fontListeners: new Set<() => void>(),
}));

vi.mock("../test/renderer", async (orig) => {
  const mod = await orig<typeof import("../test/renderer")>();
  const enhance = (n: BaseNode): DomNode => {
    const propsMap: Record<string, string> = {};
    const listeners = new Map<string, Set<(e: unknown) => void>>();
    const dn = n as DomNode;
    Object.defineProperties(dn, {
      clientWidth: { get: () => domState.clientWidth, configurable: true },
      clientHeight: { get: () => domState.clientHeight, configurable: true },
      scrollWidth: { get: () => domState.scrollWidth, configurable: true },
      scrollLeft: { get: () => domState.scrollLeft, configurable: true },
    });
    dn.scrollTop = 0;
    dn.offsetWidth = 0;
    dn.style = {
      props: propsMap,
      setProperty: vi.fn((k: string, v: string) => {
        propsMap[k] = v;
      }),
    };
    dn.listeners = listeners;
    dn.addEventListener = (type, fn) => {
      let s = listeners.get(type);
      if (!s) listeners.set(type, (s = new Set()));
      s.add(fn);
    };
    dn.removeEventListener = (type, fn) => listeners.get(type)?.delete(fn);
    dn.getBoundingClientRect = () => ({ width: domState.probeWidth, height: 18 });
    dn.querySelectorAll = () =>
      domState.actWidths.map((w) => ({ offsetWidth: w }) as unknown as DomNode);
    return dn;
  };
  return {
    ...mod,
    createElement: (tag: string) => enhance(mod.createElement(tag)),
  };
});

import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { createTableModel, ROW_H } from "./model";
import { VirtualTable } from "./VirtualTable";

const allNodes = (n: BaseNode, pred: (x: BaseNode) => boolean): BaseNode[] => [
  ...(pred(n) ? [n] : []),
  ...n.kids.flatMap((k) => allNodes(k, pred)),
];

beforeEach(() => {
  vi.useFakeTimers();
  domState.clientWidth = 1000;
  domState.clientHeight = 380;
  domState.scrollWidth = 1200;
  domState.scrollLeft = 50;
  domState.probeWidth = 400;
  domState.actWidths = [];
  domState.roCallbacks = [];
  domState.roDisconnect = vi.fn();
  domState.fontListeners = new Set();
  vi.stubGlobal("document", {
    fonts: {
      addEventListener: (_: string, fn: () => void) => domState.fontListeners.add(fn),
      removeEventListener: (_: string, fn: () => void) => domState.fontListeners.delete(fn),
    },
  });
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(cb: () => void) {
        domState.roCallbacks.push(cb);
      }
      observe() {}
      disconnect() {
        domState.roDisconnect();
      }
    },
  );
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function feedSample(m: ReturnType<typeof createTableModel>) {
  m.apply({
    id: "1",
    t: "cols",
    cols: [
      { name: "NAME", priority: 0 },
      { name: "READY", priority: 0 },
      { name: "STATUS", priority: 0 },
      { name: "RESTARTS", priority: 0 },
      { name: "AGE", priority: 0 },
    ],
  });
  m.apply({
    id: "1",
    t: "rows",
    rows: [
      { uid: "u1", ns: "default", name: "alpha-long-pod-name", cells: ["alpha-long-pod-name", "1/1", "Running", 0, "5m"] },
      { uid: "u2", ns: "default", name: "beta-pod", cells: ["beta-pod", "0/1", "CrashLoopBackOff", 4, "10s"] },
    ],
  });
}

describe("VirtualTable", () => {
  it("reads the visible edge again when a web font arrives", () => {
    let m!: ReturnType<typeof createTableModel>;
    const root = createNode("root");
    const dispose = createRoot((d) => {
      m = createTableModel();
      feedSample(m);
      const rDispose = render(() => createComponent(VirtualTable as any, { model: m, id: "t", label: "Pods" }) as any, root);
      return () => {
        rDispose();
        m.dispose();
        d();
      };
    });
    const grid = allNodes(root, (n) => n.props.role === "grid")[0] as DomNode;
    domState.scrollLeft = 0;
    domState.roCallbacks.forEach((cb) => cb());
    expect(grid.style.props["--vis-right"]).toBe("200px");
    // The bold font of the selected row came: the row is narrower now and fits.
    domState.scrollWidth = 1000;
    domState.fontListeners.forEach((fn) => fn());
    expect(grid.style.props["--vis-right"]).toBe("0px");
    dispose();
    expect(domState.fontListeners.size).toBe(0);
  });

  it("renders headers, rows, live AGE ticking, sorting, selection, marking, activation, wheel, and scroll", async () => {
    let m!: ReturnType<typeof createTableModel>;
    const onActivate = vi.fn();
    const cellClass = vi.fn((col: string) => (col === "STATUS" ? "custom-st" : undefined));
    const root = createNode("root");

    const dispose = createRoot((d) => {
      m = createTableModel();
      feedSample(m);
      const rDispose = render(
        () =>
          createComponent(VirtualTable as any, {
            model: m,
            id: "pods",
            label: "Pods",
            markable: true,
            onActivate,
            cellClass,
          }) as any,
        root,
      );
      return () => {
        rDispose();
        m.dispose();
        d();
      };
    });

    const grid = allNodes(root, (n) => n.props.role === "grid")[0] as DomNode;
    expect(grid.props["aria-label"]).toBe("Pods");
    expect(grid.props["aria-multiselectable"]).toBe(true);
    expect(grid.style.props["--vis-right"]).toBe("150px");

    // Headers: click sorts ascending then descending
    const headers = allNodes(root, (n) => n.props.role === "columnheader");
    expect(headers.map(textOf)).toEqual(["NAME", "READY", "STATUS", "RESTARTS", "AGE"]);
    headers[0]!.props.onClick();
    expect(headers[0]!.props["aria-sort"]).toBe("ascending");
    expect(textOf(headers[0]!)).toBe("NAME↑");
    headers[0]!.props.onClick();
    expect(headers[0]!.props["aria-sort"]).toBe("descending");
    expect(textOf(headers[0]!)).toBe("NAME↓");

    // Live AGE ticks once a second
    vi.advanceTimersByTime(2000);
    const rows = () => [...new Set(allNodes(root, (n) => n.props.role === "row" && n.props["data-key"] !== undefined))];
    const rowByKey = (k: string) => rows().find((r) => r.props["data-key"] === k)!;
    expect(rows()).toHaveLength(2);
    expect(textOf(rowByKey("u2"))).toContain("12s");

    // Row mouseDown prevents default on shift/ctrl/meta when markable
    const prevent = vi.fn();
    rowByKey("u1").props.onMouseDown({ shiftKey: true, ctrlKey: false, metaKey: false, preventDefault: prevent });
    expect(prevent).toHaveBeenCalledTimes(1);

    // Click selects, ctrl+click toggles mark, shift+click marks range, dblclick activates
    rowByKey("u1").props.onClick({ shiftKey: false, ctrlKey: true, metaKey: false });
    expect(m.isMarked("u1")).toBe(true);
    expect(rowByKey("u1").props["data-marked"]).toBe("");
    expect(rowByKey("u1").props["aria-description"]).toBe("marked");

    rowByKey("u2").props.onClick({ shiftKey: true, ctrlKey: false, metaKey: false });
    expect(m.isMarked("u2")).toBe(true);

    rowByKey("u2").props.onDblClick();
    expect(onActivate).toHaveBeenCalledWith("u2");

    // Ctrl and Cmd presses keep the browser from selecting text too; Cmd+click toggles a mark like Ctrl
    const prevent2 = vi.fn();
    rowByKey("u1").props.onMouseDown({ shiftKey: false, ctrlKey: true, metaKey: false, preventDefault: prevent2 });
    rowByKey("u1").props.onMouseDown({ shiftKey: false, ctrlKey: false, metaKey: true, preventDefault: prevent2 });
    rowByKey("u1").props.onMouseDown({ shiftKey: false, ctrlKey: false, metaKey: false, preventDefault: prevent2 });
    expect(prevent2).toHaveBeenCalledTimes(2);
    rowByKey("u1").props.onClick({ shiftKey: false, ctrlKey: false, metaKey: true });
    expect(m.isMarked("u1")).toBe(false);
    rowByKey("u1").props.onClick({ shiftKey: false, ctrlKey: false, metaKey: false });
    expect(m.isMarked("u1")).toBe(false);
    expect(m.selectedKey()).toBe("u1");

    // Context menu selects the row, prevents default, and opens the row menu at the pointer
    const opened: { x: number; y: number }[] = [];
    setRowMenuSource((at) => opened.push(at));
    const ctxPrevent = vi.fn();
    rowByKey("u2").props.onContextMenu({ preventDefault: ctxPrevent, clientX: 42, clientY: 99 });
    expect(ctxPrevent).toHaveBeenCalledTimes(1);
    expect(m.selectedKey()).toBe("u2");
    expect(opened).toEqual([{ x: 42, y: 99 }]);
    setRowMenuSource(undefined);

    // Fuzzy filter marks matching characters in NAME (and handles a row whose cell text differs from row.name)
    m.apply({ id: "1", t: "diff", upd: [{ uid: "u2", ns: "default", name: "alpha-alias", cells: ["zzz-pod", "0/1", "Pending", 0, "1m"] }] });
    m.setFilter("-f al");
    expect(findAll(root, "mark").length).toBeGreaterThan(0);
    expect(textOf(rowByKey("u2"))).toContain("zzz-pod");
    m.setFilter("");

    // Wheel moves selection; modified or zero wheel events are ignored
    const wheelListeners = [...(grid.listeners.get("wheel") ?? [])];
    expect(wheelListeners).toHaveLength(1);
    const wheel = wheelListeners[0]!;
    const p1 = vi.fn();
    wheel({ shiftKey: true, ctrlKey: false, metaKey: false, deltaY: 100, deltaMode: 0, timeStamp: 10, preventDefault: p1 });
    expect(p1).not.toHaveBeenCalled();

    m.select(0);
    const p2 = vi.fn();
    wheel({ shiftKey: false, ctrlKey: false, metaKey: false, deltaY: 100, deltaMode: 0, timeStamp: 20, preventDefault: p2 });
    expect(p2).toHaveBeenCalledTimes(1);
    expect(m.selectedIndex()).toBe(1);
    // a small trackpad step is taken from the page but moves nothing until it adds up to a row
    const p3 = vi.fn();
    wheel({ shiftKey: false, ctrlKey: false, metaKey: false, deltaY: -10, deltaMode: 0, timeStamp: 30, preventDefault: p3 });
    expect(p3).toHaveBeenCalledTimes(1);
    expect(m.selectedIndex()).toBe(1);

    // Highlight class via diff update
    m.apply({ id: "1", t: "diff", upd: [{ uid: "u1", ns: "default", name: "alpha-long-pod-name", cells: ["alpha-long-pod-name", "1/1", "Running", 1, "5m"] }] });
    expect(rowByKey("u1").props.class).toContain("hl-mod");

    // onScrollRequest updates scrollTop and re-measures
    m.onScrollRequest?.(ROW_H * 2);
    expect(grid.scrollTop).toBe(ROW_H * 2);

    // Narrow viewport switches to narrowCols
    domState.clientWidth = 300;
    domState.roCallbacks.forEach((cb) => cb());
    expect(allNodes(root, (n) => n.props.role === "columnheader").length).toBeLessThanOrEqual(5);

    dispose();
    expect(domState.roDisconnect).toHaveBeenCalled();
    expect(m.onScrollRequest).toBeUndefined();
  });

  it("supports rowActions width measurement, non-markable clicks, and empty state", async () => {
    let m!: ReturnType<typeof createTableModel>;
    const root = createNode("root");
    domState.actWidths = [120];
    let setShowActs!: (b: boolean) => void;

    const dispose = createRoot((d) => {
      m = createTableModel();
      m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
      m.apply({ id: "1", t: "rows", rows: [] });
      const [showActs, setS] = createSignal(true);
      setShowActs = setS;
      const rDispose = render(
        () =>
          createComponent(VirtualTable as any, {
            model: m,
            id: "adm",
            label: "Admin",
            empty: "Nothing here",
            get rowActions() {
              return showActs() ? (k: string) => `act-${k}` : undefined;
            },
          }) as any,
        root,
      );
      return () => {
        rDispose();
        m.dispose();
        d();
      };
    });

    expect(textOf(root)).toContain("Nothing here");

    // Add a row with 9-12 char value (A-12) and long name (>12 chars) to exercise title tooltip and rowActions
    m.apply({ id: "1", t: "rows", rows: [{ uid: "a1", ns: "", name: "very-long-account-name", cells: ["very-long-account-name"] }] });
    await Promise.resolve();

    const row = allNodes(root, (n) => n.props.role === "row" && n.props["data-key"] === "a1")[0]!;
    row.props.onClick({ shiftKey: false, ctrlKey: true, metaKey: false });
    expect(m.isMarked("a1")).toBe(false);
    expect(textOf(row)).toContain("act-a1");
    const cell = allNodes(row, (n) => n.props.role === "gridcell")[0]!;
    expect(cell.props.title).toBe("very-long-account-name");

    setShowActs(false);
    expect(textOf(row)).not.toContain("act-a1");
    setShowActs(true);

    // 10-char cell (> MIN_FIT_CH = 8) also gets title tooltip
    m.apply({ id: "1", t: "rows", rows: [{ uid: "a2", ns: "", name: "3 (3h ago)", cells: ["3 (3h ago)"] }] });
    const cell2 = allNodes(root, (n) => n.props.role === "gridcell")[0]!;
    expect(cell2.props.title).toBe("3 (3h ago)");

    // Wide mode skips fitWidths even when rowActions is present
    m.apply({
      id: "1",
      t: "cols",
      cols: [
        { name: "NAMESPACE", priority: 0 },
        { name: "NAME", priority: 0 },
        { name: "IP", priority: 1 },
        { name: "NODE", priority: 1 },
      ],
    });
    m.apply({
      id: "1",
      t: "rows",
      rows: [{ uid: "w1", ns: "default", name: "a-very-long-pod-name-for-wide-mode", cells: ["long-namespace-name", "a-very-long-pod-name-for-wide-mode", "10.244.0.123", "worker-node-01.cluster.local"] }],
    });
    domState.clientWidth = 500;
    domState.roCallbacks.forEach((cb) => cb());
    m.setWide(true);
    const grid = findAll(root, "div").find((d) => d.props.role === "grid")!;
    // Natural NAME width (34 + 3 = 37ch) is preserved in wide mode instead of being squeezed by fitWidths
    expect(String(grid.props.style?.["--cols"] ?? "")).toContain("37ch");

    dispose();
  });

  it("sets hover title tooltips on long cells even without rowActions, and says No resources when empty", () => {
    const root = createNode("root");
    const dispose = createRoot((d) => {
      const m = createTableModel();
      m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
      m.apply({ id: "1", t: "rows", rows: [] });
      const rDispose = render(() => createComponent(VirtualTable as any, { model: m, id: "x", label: "X" }) as any, root);
      return () => {
        expect(textOf(root)).toContain("No resources");
        m.apply({ id: "1", t: "rows", rows: [{ uid: "p1", ns: "default", name: "very-long-pod-name", cells: ["very-long-pod-name"] }] });
        const cell = allNodes(root, (n) => n.props.role === "gridcell")[0]!;
        expect(cell.props.title).toBe("very-long-pod-name");
        rDispose();
        m.dispose();
        d();
      };
    });
    dispose();
  });

  it("uses rowState callback when provided and falls back to default state otherwise", () => {
    const root = createNode("root");
    const dispose = createRoot((d) => {
      const m = createTableModel();
      m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }, { name: "STATUS", priority: 0 }] });
      m.apply({
        id: "1",
        t: "rows",
        rows: [
          { uid: "r1", ns: "", name: "a", cells: ["a", ""] },
          { uid: "r2", ns: "", name: "b", cells: ["b", "Running"] },
        ],
      });
      const rDispose = render(
        () =>
          createComponent(VirtualTable as any, {
            model: m,
            id: "rs",
            label: "RS",
            rowState: (k: string) => (k === "r1" ? "st-done" : undefined),
          }) as any,
        root,
      );
      return () => {
        rDispose();
        m.dispose();
        d();
      };
    });
    const r1 = allNodes(root, (n) => n.props.role === "row" && n.props["data-key"] === "r1")[0]!;
    const r2 = allNodes(root, (n) => n.props.role === "row" && n.props["data-key"] === "r2")[0]!;
    expect(r1.props.class).toContain("st-done");
    expect(r2.props.class).toContain("st-ok");
    dispose();
  });

  it("disables column header sorting, title, and aria-sort when sortable is false", () => {
    const root = createNode("root");
    let m!: ReturnType<typeof createTableModel>;
    const dispose = createRoot((d) => {
      m = createTableModel();
      m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }, { name: "KIND", priority: 0 }] });
      m.apply({
        id: "1",
        t: "rows",
        rows: [
          { uid: "r1", ns: "", name: "parent", cells: ["parent", "Deployment"] },
          { uid: "r2", ns: "", name: "child", cells: ["child", "Pod"] },
        ],
      });
      const rDispose = render(
        () =>
          createComponent(VirtualTable as any, {
            model: m,
            id: "nsort",
            label: "XRay",
            sortable: false,
          }) as any,
        root,
      );
      return () => {
        rDispose();
        m.dispose();
        d();
      };
    });
    const headers = allNodes(root, (n) => n.props.role === "columnheader");
    expect(headers).toHaveLength(2);
    for (const h of headers) {
      expect(h.props.title).toBeUndefined();
      expect(h.props["aria-sort"]).toBeUndefined();
      expect(h.props.classList?.nosort).toBe(true);
    }
    const before = [...m.keys()];
    headers[1]!.props.onClick();
    headers[1]!.props.onClick();
    expect(m.sort().col).toBe("");
    expect(m.sort().desc).toBe(false);
    expect(m.keys()).toEqual(before);
    dispose();
  });

  it("renders aged snapshot and usage-diff rows immediately with server ageMs and keeps ticking", () => {
    let m!: ReturnType<typeof createTableModel>;
    const root = createNode("root");
    const dispose = createRoot((d) => {
      m = createTableModel();
      m.apply({
        id: "1",
        t: "cols",
        cols: [
          { name: "NAME", priority: 0 },
          { name: "CPU", priority: 0 },
          { name: "AGE", priority: 0 },
        ],
      });
      const rDispose = render(() => createComponent(VirtualTable as any, { model: m, id: "age-test", label: "Pods" }) as any, root);
      return () => {
        rDispose();
        m.dispose();
        d();
      };
    });

    // Arrive mid-second (before the 1 s interval ticks) with a cached 5 m snapshot row and a 13 m row.
    vi.advanceTimersByTime(500);
    m.apply({
      id: "1",
      t: "rows",
      rows: [
        { uid: "p1", ns: "ingress-nginx", name: "ctrl-a", cells: ["ctrl-a", "10m", "30s"], ageMs: 5 * 60_000 },
        { uid: "p2", ns: "ingress-nginx", name: "ctrl-b", cells: ["ctrl-b", "10m", "30s"], ageMs: 13 * 60_000 },
      ],
    });
    const ageCell = (k: string) => {
      const row = allNodes(root, (n) => n.props.role === "row" && n.props["data-key"] === k)[0]!;
      return textOf(allNodes(row, (n) => n.props.role === "gridcell")[2]!);
    };
    expect(ageCell("p1")).toBe("5m30s");
    expect(ageCell("p2")).toBe("13m");

    // 15 s later, a metrics diff arrives carrying the same "30s" cell plus ageMs = 5m15s:
    // AGE keeps advancing to 5m45s instead of snapping back to 30s.
    vi.advanceTimersByTime(15_000);
    m.apply({
      id: "1",
      t: "diff",
      upd: [{ uid: "p1", ns: "ingress-nginx", name: "ctrl-a", cells: ["ctrl-a", "25m", "30s"], ageMs: 5 * 60_000 + 15_000 }],
    });
    expect(ageCell("p1")).toBe("5m45s");

    // Next 1 s interval tick past the 1 s boundary (t = 17000 ms) ticks to 5m46s.
    vi.advanceTimersByTime(1_500);
    expect(ageCell("p1")).toBe("5m46s");
    dispose();
  });
});

describe("VirtualTable: a cell cut by its column", () => {
  it("shows the whole text on hover, also when it is short", () => {
    const root = createNode("root");
    const dispose = createRoot((d) => {
      const m = createTableModel();
      m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
      m.apply({ id: "1", t: "rows", rows: [{ uid: "p1", ns: "default", name: "web", cells: ["web"] }] });
      const rDispose = render(() => createComponent(VirtualTable as any, { model: m, id: "x", label: "X" }) as any, root);
      return () => {
        rDispose();
        m.dispose();
        d();
      };
    });
    const cell = allNodes(root, (n) => n.props.role === "gridcell")[0]!;
    const hover = cell.props.onMouseEnter as (e: unknown) => void;
    const fits = { scrollWidth: 30, clientWidth: 30, title: "" };
    hover({ currentTarget: fits });
    expect(fits.title).toBe("");
    const cut = { scrollWidth: 60, clientWidth: 30, title: "" };
    hover({ currentTarget: cut });
    expect(cut.title).toBe("web");
    dispose();
  });
});
