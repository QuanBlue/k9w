import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ClusterInfo, Me } from "../api";
import { noteSession } from "../auth/sessionEnd";
import type { Binding } from "../keys";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { columns, Header, hintsFrom, pwaTitle, ROWS, tabTitle } from "./Header";

vi.mock("./Pulse", () => ({
  Meter: (p: { name: string; samples: unknown; now: number | null }) => {
    const el = createNode("meter");
    el.props = { name: p.name, samples: p.samples, now: p.now };
    return el;
  },
  Pulse: (p: { history: unknown }) => {
    const el = createNode("pulse");
    el.props = { history: p.history };
    return el;
  },
}));

vi.mock("./Diag", () => ({
  DiagLineView: (p: { report: unknown; failed: boolean; onOpen: () => void }) => {
    const el = createNode("diagline");
    el.props = { report: p.report, failed: p.failed, onOpen: p.onOpen };
    return el;
  },
}));

vi.mock("./Logo", () => ({
  Logo: (p: { class?: string }) => {
    const el = createNode("logo");
    el.props = { class: p.class };
    return el;
  },
}));

function mount(props: Parameters<typeof Header>[0]): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(Header as any, props as any) as any, root);
  return { root, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-01-01T10:00:00Z"));
  noteSession(undefined);
});

afterEach(() => {
  noteSession(undefined);
  vi.useRealTimers();
});

describe("hintsFrom and columns", () => {
  it("filters, uses short hintLabel, overrides labels, and prioritizes core actions", () => {
    const bindings: Binding[] = [
      { keys: ["d"], action: "describe", help: "Describe", hint: true, ctx: "table", group: "resource" },
      { keys: ["C-d"], action: "delete", help: "Delete", hint: true, ctx: "table", group: "resource" },
      { keys: ["l"], action: "logs", help: "Logs", hint: true, ctx: "pod", group: "resource" },
      { keys: ["s"], action: "shell", help: "Shell", hint: true, ctx: "table", group: "resource" },
      { keys: ["c"], action: "ovReason", help: "Needs attention: show one reason (cycle)", hintLabel: "Cycle reason", hint: true, ctx: "overview", group: "resource" },
      { keys: ["j"], action: "down", help: "Down", hint: false, ctx: "table", group: "navigation" },
    ];
    const hs = hintsFrom(bindings, { describe: "Inspect" }, ["shell"]);
    expect(hs.map((h) => [h.label, h.press])).toEqual([
      ["Logs", "l"],
      ["Inspect", "d"],
      ["Delete", "C-d"],
      ["Cycle reason", "c"],
    ]);
    expect(hs[3]?.title).toBe("Needs attention: show one reason (cycle)");
  });

  it("chunks items into columns of ROWS", () => {
    expect(ROWS).toBe(6);
    expect(columns([1, 2, 3, 4, 5, 6, 7])).toEqual([[1, 2, 3, 4, 5, 6], [7]]);
    expect(columns([1, 2, 3], 2)).toEqual([[1, 2], [3]]);
  });
});

describe("Header", () => {
  const baseMe: Me = {
    username: "alice",
    groups: [],
    csrfToken: "tok",
    mode: "local",
    cluster: "prod",
    clusterId: "prod-1",
    version: "v1.0.0",
    k8sVersion: "v1.31.0",
    features: { readOnly: false, exec: true, secretReveal: false, portForward: false },
    access: { role: "editor", namespaces: ["dev"], all: false },
  };

  const cluster: ClusterInfo = {
    id: "prod-1",
    displayName: "Production",
    server: "https://prod:6443",
    primary: true,
    status: "ok",
    version: "v1.31.0",
    label: "PROD",
    color: "red",
  };

  it("renders full header, access modes, buttons, hints, usage meters, diag, and session countdown", () => {
    noteSession({ expiresAt: new Date(Date.now() + 3600_000).toISOString() });
    const onOverview = vi.fn();
    const onCluster = vi.fn();
    const onProfile = vi.fn();
    const onLogout = vi.fn();
    const onPress = vi.fn();
    const onDiag = vi.fn();

    const { root, dispose } = mount({
      me: baseMe,
      cluster,
      onOverview,
      onCluster,
      onProfile,
      onLogout,
      onPress,
      onDiag,
      usage: { cpu: 42, mem: null },
      usageHistory: [{ cpu: 40, mem: 60 }],
      nsHints: [{ key: "0", label: "all", press: "0", num: true, active: true }],
      hints: [
        { key: "d", label: "Describe", press: "d" },
        { key: "?", label: "Help" },
      ],
    });

    const text = textOf(root);
    expect(text).toContain("Production");
    expect(text).toContain("[RW+shell]");
    expect(text).toContain("PROD");
    expect(text).toContain("[ok]");
    expect(text).toContain("alice");
    expect(text).toContain("editor");
    expect(text).toContain("session ends in");

    // Overview, switch cluster, passkeys, logout buttons
    const overviewBtn = findAll(root, "button").find((b) => b.props.class === "link hdr-cluster")!;
    const pd = vi.fn();
    overviewBtn.props.onMouseDown({ preventDefault: pd });
    overviewBtn.props.onClick();
    expect(onOverview).toHaveBeenCalledTimes(1);

    const switchBtn = findAll(root, "button").find((b) => b.props.class === "link hdr-switch")!;
    switchBtn.props.onMouseDown({ preventDefault: pd });
    switchBtn.props.onClick();
    expect(onCluster).toHaveBeenCalledTimes(1);

    const userBtn = findAll(root, "button").find((b) => b.props.class === "link hdr-user")!;
    userBtn.props.onMouseDown({ preventDefault: pd });
    userBtn.props.onClick();
    expect(onProfile).toHaveBeenCalledTimes(1);
    expect(findAll(root, "button").some((b) => String(b.props.class).includes("hdr-passkeys") || String(b.props.class).includes("hdr-telegram"))).toBe(false);

    const logoutBtn = findAll(root, "button").find((b) => b.props.class === "link logout")!;
    expect(logoutBtn.props.tabindex).toBe("-1");
    logoutBtn.props.onClick();
    expect(onLogout).toHaveBeenCalledTimes(1);

    // Hint buttons
    const menuBtns = findAll(root, "button").filter((b) => b.props.class === "menu-btn");
    expect(menuBtns).toHaveLength(3);
    menuBtns[0]!.props.onMouseDown({ preventDefault: pd });
    menuBtns[0]!.props.onClick();
    expect(onPress).toHaveBeenCalledWith("0");
    expect(menuBtns[2]!.props.disabled).toBe(true);
    menuBtns[2]!.props.onClick();
    expect(onPress).toHaveBeenCalledTimes(1);

    // Diag callback
    findAll(root, "diagline")[0]!.props.onOpen();
    expect(onDiag).toHaveBeenCalledTimes(1);

    // Usage meters rendered for both CPU (now=42) and MEM (history has 60)
    expect(findAll(root, "meter")).toHaveLength(2);

    // Timer tick updates countdown
    vi.advanceTimersByTime(1000);
    dispose();
  });

  it("handles null me, read-only/viewer access, unreachable/other cluster status, and n/a usage", () => {
    const empty = mount({ me: null, nsHints: [], hints: [] });
    expect(textOf(empty.root)).toContain("n/a");
    expect(textOf(empty.root)).toContain("…");
    expect(findAll(empty.root, "meter")).toHaveLength(0);
    empty.dispose();

    const roViewer = mount({
      me: { ...baseMe, features: { readOnly: false, exec: true, secretReveal: false, portForward: false }, access: { role: "viewer", namespaces: [], all: true } },
      cluster: { ...cluster, status: "unreachable", version: undefined },
      nsHints: [],
      hints: [],
    });
    expect(textOf(roViewer.root)).toContain("[RO]");
    expect(textOf(roViewer.root)).not.toContain("+shell");
    expect(findAll(roViewer.root, "span").some((s) => s.props.class === "cl-status cl-bad")).toBe(true);
    roViewer.dispose();

    const roFeat = mount({
      me: { ...baseMe, clusterId: undefined, features: { readOnly: true, exec: false, secretReveal: false, portForward: false }, access: undefined },
      cluster: { ...cluster, status: "unknown" as any },
      onCluster: vi.fn(),
      nsHints: [],
      hints: [],
    });
    expect(textOf(roFeat.root)).toContain("[RO]");
    expect(findAll(roFeat.root, "span").some((s) => s.props.class === "cl-status cl-dim")).toBe(true);
    roFeat.dispose();
  });

  it("shows NoMetrics notice with interactive popover and warns/criticals on high usage", () => {
    const docListeners = new Map<string, Set<(e: any) => void>>();
    vi.stubGlobal("document", {
      addEventListener: (t: string, f: (e: any) => void) => {
        if (!docListeners.has(t)) docListeners.set(t, new Set());
        docListeners.get(t)!.add(f);
      },
      removeEventListener: (t: string, f: (e: any) => void) => {
        docListeners.get(t)?.delete(f);
      },
    });
    try {
      const m = mount({
        me: baseMe,
        cluster,
        usage: { cpu: null, mem: null },
        usageHistory: [{ cpu: null, mem: null }],
        nsHints: [],
        hints: [],
      });
      const wrap = findAll(m.root, "span").find((s) => s.props.class === "pulse-nometrics")! as any;
      expect(wrap).toBeDefined();
      const dd = findAll(m.root, "dd").find((d) => d.props["data-usage"] === "cpu")!;
      expect(dd.props.title).toContain("metrics-server");

      const whyBtn = findAll(m.root, "button").find((b) => b.props.class === "link pulse-why")!;
      wrap.contains = (target: unknown) => target === wrap || target === whyBtn;
      const pd = vi.fn();
      whyBtn.props.onMouseDown({ preventDefault: pd });
      expect(pd).toHaveBeenCalledTimes(1);

      // Open popover
      whyBtn.props.onClick();
      expect(findAll(m.root, "span").some((s) => s.props.class === "pulse-why-text")).toBe(true);
      // Pointer down inside keeps it open; outside closes it
      docListeners.get("pointerdown")?.forEach((f) => f({ target: whyBtn }));
      expect(findAll(m.root, "span").some((s) => s.props.class === "pulse-why-text")).toBe(true);
      docListeners.get("pointerdown")?.forEach((f) => f({ target: {} }));
      expect(findAll(m.root, "span").some((s) => s.props.class === "pulse-why-text")).toBe(false);

      // Reopen, non-Escape key keeps open, Escape closes
      whyBtn.props.onClick();
      docListeners.get("keydown")?.forEach((f) => f({ key: "a" }));
      expect(findAll(m.root, "span").some((s) => s.props.class === "pulse-why-text")).toBe(true);
      docListeners.get("keydown")?.forEach((f) => f({ key: "Escape" }));
      expect(findAll(m.root, "span").some((s) => s.props.class === "pulse-why-text")).toBe(false);

      // Reopen and click note text to close
      whyBtn.props.onClick();
      const note = findAll(m.root, "span").find((s) => s.props.class === "pulse-why-text")!;
      note.props.onClick();
      expect(findAll(m.root, "span").some((s) => s.props.class === "pulse-why-text")).toBe(false);
      m.dispose();

      // Warning (>=70%) and Critical (>=90%) usage alerts tint logo and render status badge
      const warn = mount({ me: baseMe, cluster, usage: { cpu: 75, mem: 30 }, usageHistory: [{ cpu: 75, mem: 30 }], nsHints: [], hints: [] });
      expect(findAll(warn.root, "logo")[0]!.props.class).toBe("logo-warn");
      expect(textOf(warn.root)).toContain("Warning CPU level!");
      warn.dispose();

      const crit = mount({ me: baseMe, cluster, usage: { cpu: 40, mem: 95 }, usageHistory: [{ cpu: 40, mem: 95 }], nsHints: [], hints: [] });
      expect(findAll(crit.root, "logo")[0]!.props.class).toBe("logo-crit");
      expect(textOf(crit.root)).toContain("Critical Memory level!");
      crit.dispose();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

describe("tabTitle", () => {
  it("adds the cluster label, else plain k9w", () => {
    expect(tabTitle("Staging")).toBe("Staging · k9w");
    expect(tabTitle("  ")).toBe("k9w");
    expect(tabTitle(undefined)).toBe("k9w");
  });
});

describe("pwaTitle", () => {
  it("formats k9w - <label> when labeled, else plain k9w", () => {
    expect(pwaTitle("VietNam")).toBe("k9w - VietNam");
    expect(pwaTitle("  ")).toBe("k9w");
    expect(pwaTitle(undefined)).toBe("k9w");
  });
});

describe("Header: page metadata, terminals and keys that do not fit", () => {
  const me: Me = { username: "alice", groups: [], csrfToken: "t", mode: "dev", cluster: "lab", clusterId: "c1", features: { readOnly: false, exec: true, secretReveal: false, portForward: false } };
  const info = (id: string, label: string | undefined): ClusterInfo => ({ id, displayName: "Lab", server: "https://lab", primary: true, status: "ok", label });

  afterEach(() => vi.unstubAllGlobals());

  it("names the tab and the installed app after the cluster label, and restores both when it goes", () => {
    const meta = { content: "" };
    let href = "/site.webmanifest";
    const setAttribute = vi.fn((_: string, v: string) => (href = v));
    const link = { getAttribute: () => href, setAttribute };
    const doc = { title: "", querySelector: (q: string) => (q.startsWith("meta") ? meta : link) };
    vi.stubGlobal("document", doc);

    const other = mount({ me, cluster: info("c-2", "Prod"), nsHints: [], hints: [] });
    expect(doc.title).toBe("Prod · k9w");
    expect(meta.content).toBe("k9w - Prod");
    expect(href).toBe("/api/manifest.webmanifest?cluster=c-2&l=Prod");
    other.dispose();
    expect([doc.title, meta.content, href]).toEqual(["k9w", "k9w", "/site.webmanifest"]);

    const unlabelledOther = mount({ me, cluster: info("c-3", undefined), nsHints: [], hints: [] });
    expect(href).toBe("/api/manifest.webmanifest?cluster=c-3");
    unlabelledOther.dispose();

    const primary = mount({ me, cluster: info("default", "My lab"), nsHints: [], hints: [] });
    expect(href).toBe("/site.webmanifest?l=My%20lab");
    primary.dispose();

    // Already pointing there: the link is left alone.
    setAttribute.mockClear();
    mount({ me, cluster: info("default", undefined), nsHints: [], hints: [] }).dispose();
    expect(setAttribute).not.toHaveBeenCalled();
  });

  it("counts the running terminals and opens them", () => {
    const onTerminals = vi.fn();
    const many = mount({ me, terminals: 2, onTerminals, nsHints: [], hints: [] });
    const btn = findAll(many.root, "button").find((b) => b.props.class === "link hdr-terms")!;
    expect(textOf(btn)).toContain("2 terminals");
    const preventDefault = vi.fn();
    btn.props.onMouseDown({ preventDefault });
    btn.props.onClick();
    expect(preventDefault).toHaveBeenCalled();
    expect(onTerminals).toHaveBeenCalledTimes(1);
    many.dispose();

    const one = mount({ me, terminals: 1, onTerminals, nsHints: [], hints: [] });
    expect(textOf(findAll(one.root, "button").find((b) => b.props.class === "link hdr-terms")!)).toMatch(/1 terminal$/);
    one.dispose();
  });

  it("says how many keys are cut off and opens the help for them", async () => {
    let resized = () => {};
    const disconnect = vi.fn();
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(f: () => void) {
          resized = f;
        }
        observe() {}
        disconnect = disconnect;
      },
    );
    const onPress = vi.fn();
    const m = mount({ me, onPress, nsHints: [], hints: [{ key: "d", label: "Describe", press: "d" }] });
    const menu = findAll(m.root, "div").find((d) => d.props.class === "menu") as any;
    const col = (offsetTop: number, offsetLeft: number, keys: number) => ({ offsetTop, offsetLeft, querySelectorAll: () => ({ length: keys }) });
    Object.assign(menu, { clientHeight: 100, clientWidth: 300, querySelectorAll: () => [col(0, 0, 6), col(100, 0, 2), col(0, 300, 3)] });
    await Promise.resolve();
    const more = () => findAll(m.root, "button").find((b) => b.props.class === "menu-more");
    expect(textOf(more()!)).toContain("+5 more");
    const preventDefault = vi.fn();
    more()!.props.onMouseDown({ preventDefault });
    more()!.props.onClick();
    expect(preventDefault).toHaveBeenCalled();
    expect(onPress).toHaveBeenCalledWith("?");

    // A hidden header has no height: nothing is counted as cut off.
    menu.clientHeight = 0;
    resized();
    expect(more()).toBeUndefined();
    m.dispose();
    expect(disconnect).toHaveBeenCalled();
  });

  it("opens the diagnostic from the compact line too", () => {
    const onDiag = vi.fn();
    const m = mount({ me, onDiag, nsHints: [], hints: [] });
    const lines = findAll(m.root, "diagline");
    expect(lines).toHaveLength(2);
    lines[1]!.props.onOpen();
    expect(onDiag).toHaveBeenCalledTimes(1);
    m.dispose();
  });
});

describe("Header: slow API server", () => {
  const me: Me = { username: "alice", groups: [], csrfToken: "t", mode: "local", cluster: "lab", clusterId: "c1", features: { readOnly: false, exec: true, secretReveal: false, portForward: false } };

  afterEach(() => vi.unstubAllGlobals());

  it("says so, keeps the focus on logout clicks, and copes with a page without a manifest link", () => {
    vi.stubGlobal("document", { title: "", querySelector: () => null });
    const m = mount({ me, apiSlow: true, onLogout: vi.fn(), nsHints: [], hints: [] });
    expect(findAll(m.root, "span").some((s) => s.props["data-api-slow"] === "")).toBe(true);
    expect(textOf(m.root)).toContain("API server slow");
    const preventDefault = vi.fn();
    findAll(m.root, "button").find((b) => b.props.class === "link logout")!.props.onMouseDown({ preventDefault });
    expect(preventDefault).toHaveBeenCalled();
    m.dispose();
  });
});
