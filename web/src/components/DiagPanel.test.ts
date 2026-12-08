import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DiagReport } from "../diag";
import { Registry } from "../resources";
import { DISCOVERY } from "../test/fixtures";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { DiagPanel, type DiagPanelProps } from "./DiagPanel";

vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; onCancel: () => void; foot?: unknown; children: unknown }) => {
    const m = createNode("modal");
    m.props = { title: p.title, onCancel: p.onCancel };
    return [m, p.foot, p.children];
  },
}));

vi.mock("./MenuBox", () => ({
  Hint: (p: { k: string; children: unknown }) => {
    const h = createNode("hint");
    h.props = { k: p.k };
    return [h, p.children];
  },
}));

let rafQueue: Array<() => void>;

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-01-01T00:00:10Z"));
  rafQueue = [];
  vi.stubGlobal("requestAnimationFrame", (cb: () => void) => {
    rafQueue.push(cb);
    return rafQueue.length;
  });
  vi.stubGlobal("cancelAnimationFrame", vi.fn());
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const reg = new Registry(DISCOVERY);
const okSec = () => ({ status: "ok" as const, severity: "ok" as const, findings: [] });

function makeReport(over: Partial<DiagReport> = {}): DiagReport {
  return {
    at: new Date(Date.now() - 3000).toISOString(),
    namespace: "",
    severity: "ok",
    nodes: okSec(),
    pods: okSec(),
    api: okSec(),
    events: okSec(),
    latency: { requests: 10, p50Ms: 5, p95Ms: 12, errorPct: 0 },
    ...over,
  };
}

function mount(props: DiagPanelProps): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(DiagPanel as any, props as any) as any, root);
  // The panel scrolls its selected row into view on the next microtask: a body node has no DOM to search.
  const give = (n: Node) => {
    (n as any).querySelector ??= () => null;
    n.kids.forEach(give);
  };
  give(root);
  return { root, dispose };
}

describe("DiagPanel", () => {
  it("renders loading and failed states when report is null", () => {
    const onClose = vi.fn();
    const onRefresh = vi.fn();
    const onAsk = vi.fn();
    const loading = mount({
      report: null,
      failed: false,
      reg,
      aiOn: true,
      onClose,
      onOpenRoute: vi.fn(),
      onRefresh,
      onAsk,
    });
    expect(textOf(loading.root)).toContain("Reading the cluster");
    const diagDiv = findAll(loading.root, "div").find((d) => d.props.class === "diag")!;
    // Move & ask on null report are safe no-ops
    diagDiv.props.onKeyDown({ key: "j", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    diagDiv.props.onKeyDown({ key: "a", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(onAsk).not.toHaveBeenCalled();
    loading.dispose();

    const failed = mount({
      report: null,
      failed: true,
      reg,
      aiOn: false,
      onClose,
      onOpenRoute: vi.fn(),
      onRefresh,
      onAsk,
    });
    expect(textOf(failed.root)).toContain("not available for this view");
    failed.dispose();
  });

  it("renders healthy report with namespace scope, last read failed note, and handles summary navigation", () => {
    const onOpenRoute = vi.fn();
    const onClose = vi.fn();
    const onRefresh = vi.fn();
    const report = makeReport({ namespace: "dev" });
    const { root, dispose } = mount({
      report,
      failed: true,
      reg,
      aiOn: false,
      onClose,
      onOpenRoute,
      onRefresh,
      onAsk: vi.fn(),
    });
    const text = textOf(root);
    expect(text).toContain("namespace dev");
    expect(text).toContain("the last read failed");
    expect(text).toContain("nothing to report");

    // Summary row click, dblclick, and open button
    const sumTable = findAll(root, "div").find((d) => d.props["data-diag-table"] === "summary")!;
    const sumRows = findAll(sumTable, "div").filter((d) => d.props["data-cat"]);
    sumRows[0]!.props.onClick();
    sumRows[0]!.props.onDblClick();
    expect(onOpenRoute).toHaveBeenCalled();

    const openBtn = findAll(sumTable, "button").find((b) => b.props.class === "dg-obj diag-open")!;
    const pd = vi.fn();
    const sp = vi.fn();
    openBtn.props.onMouseDown({ preventDefault: pd });
    openBtn.props.onClick({ stopPropagation: sp });
    expect(pd).toHaveBeenCalledTimes(1);
    expect(sp).toHaveBeenCalledTimes(1);

    // Tab stays in sum when there are no findings; j/k/g/G/Enter navigate summary
    const diagDiv = findAll(root, "div").find((d) => d.props.class === "diag")!;
    const key = (k: string, extra: Record<string, unknown> = {}) =>
      diagDiv.props.onKeyDown({ key: k, ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...extra });
    key("Tab");
    key("j");
    key("G");
    key("g");
    key("k");
    key("Enter");
    key("!");
    expect(onClose).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("renders findings, supports keyboard/mouse navigation, object links, Ask AI, and footer actions", async () => {
    const onClose = vi.fn();
    const onOpenRoute = vi.fn();
    const onRefresh = vi.fn();
    const onAsk = vi.fn();
    const report = makeReport({
      severity: "crit",
      nodes: {
        status: "ok",
        severity: "crit",
        counts: { notReady: 1 },
        findings: [{ severity: "crit", kind: "NotReady", message: "node down", object: { kind: "Node", name: "node-1" } }],
      },
      pods: {
        status: "ok",
        severity: "warn",
        counts: { CrashLoopBackOff: 1 },
        findings: [{ severity: "warn", kind: "CrashLoopBackOff", message: "restarting", count: 4, object: { kind: "Pod", namespace: "default", name: "web-0" } }],
      },
      api: {
        status: "ok",
        severity: "warn",
        findings: [{ severity: "warn", kind: "SlowAPI", message: "p95 high" }],
      },
    });

    const { root, dispose } = mount({
      report,
      failed: false,
      reg,
      aiOn: true,
      onClose,
      onOpenRoute,
      onRefresh,
      onAsk,
    });

    const diagDiv = findAll(root, "div").find((d) => d.props.class === "diag")!;
    const focusSpy = vi.spyOn(diagDiv, "focus");
    (diagDiv as any).isConnected = true;
    rafQueue[0]!();
    expect(focusSpy).toHaveBeenCalledTimes(1);
    (diagDiv as any).isConnected = false;
    rafQueue[0]!();
    expect(focusSpy).toHaveBeenCalledTimes(1);

    const bodyDiv = findAll(root, "div").find((d) => d.props.class === "dg-body")!;
    const scrollIntoView = vi.fn();
    (bodyDiv as any).querySelector = () => ({ scrollIntoView });

    // Footer buttons: Ask, Refresh, Close
    const askBtn = findAll(root, "button").find((b) => b.props.class === "link diag-ask")!;
    const pd = vi.fn();
    askBtn.props.onMouseDown({ preventDefault: pd });
    askBtn.props.onClick();
    expect(onAsk).toHaveBeenCalledTimes(1);

    const footLinks = findAll(root, "button").filter((b) => b.props.class === "link");
    footLinks[0]!.props.onMouseDown({ preventDefault: pd });
    footLinks[0]!.props.onClick();
    expect(onRefresh).toHaveBeenCalledTimes(1);
    footLinks[1]!.props.onMouseDown({ preventDefault: pd });
    footLinks[1]!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);

    // Findings rows: click, dblclick, object button click
    const findRows = findAll(bodyDiv, "div").filter((d) => d.props["data-sev"]);
    expect(findRows).toHaveLength(3);
    findRows[1]!.props.onClick();
    findRows[1]!.props.onDblClick();
    expect(onOpenRoute).toHaveBeenCalled();

    const objBtn = findAll(bodyDiv, "button").find((b) => b.props.class === "dg-obj")!;
    const sp = vi.fn();
    objBtn.props.onMouseDown({ preventDefault: pd });
    objBtn.props.onClick({ stopPropagation: sp });
    expect(sp).toHaveBeenCalledTimes(1);

    // Keyboard navigation across findings and Tab to summary and back
    const key = (k: string, extra: Record<string, unknown> = {}) =>
      diagDiv.props.onKeyDown({ key: k, ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...extra });

    key("j", { ctrlKey: true }); // ignored
    key("a");
    expect(onAsk).toHaveBeenCalledTimes(2);
    key("r");
    expect(onRefresh).toHaveBeenCalledTimes(2);
    key("ArrowDown");
    key("ArrowUp");
    key("End");
    await Promise.resolve();
    expect(scrollIntoView).toHaveBeenCalled();
    // Detail shows finding without object (SlowAPI)
    expect(textOf(findAll(root, "div").find((d) => d.props["data-diag-detail"] === "")!)).toContain("p95 high");
    key("Home");
    key("Enter");
    key("Tab"); // to sum
    key("Tab"); // back to find
    key("q");
    expect(onClose).toHaveBeenCalledTimes(2);

    dispose();
    expect(cancelAnimationFrame).toHaveBeenCalled();
  });
});

describe("DiagPanel: rows that open nothing", () => {
  it("Enter on a check the registry cannot list, on the API check, and on a finding without an object opens nothing; other keys do nothing", () => {
    const onOpenRoute = vi.fn();
    const onClose = vi.fn();
    const props = { reg: new Registry([]), aiOn: false, onClose, onOpenRoute, onRefresh: vi.fn(), onAsk: vi.fn() };
    const a = mount({ ...props, report: makeReport() } as unknown as DiagPanelProps);
    const diag = (root: Node) => findAll(root, "div").find((d) => d.props.class === "diag")!;
    const key = (root: Node, k: string) => diag(root).props.onKeyDown({ key: k, ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    key(a.root, "Enter"); // nodes: no nodes resource in this registry
    key(a.root, "j");
    key(a.root, "j"); // the API check cannot open
    key(a.root, "Enter");
    key(a.root, "x");
    expect(onOpenRoute).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    a.dispose();

    const b = mount({ ...props, report: makeReport({ severity: "warn", pods: { status: "ok", severity: "warn", findings: [{ kind: "restarts", message: "a pod restarts", severity: "warn" }] } } as any) } as unknown as DiagPanelProps);
    expect(textOf(b.root)).toContain("a pod restarts");
    key(b.root, "Enter");
    expect(onOpenRoute).not.toHaveBeenCalled();
    b.dispose();

    // Null report renders loading/empty state cleanly without throwing on Enter
    const c = mount({ ...props, report: null } as unknown as DiagPanelProps);
    key(c.root, "Enter");
    expect(onOpenRoute).not.toHaveBeenCalled();
    c.dispose();
  });
});
