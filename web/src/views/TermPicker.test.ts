// The "+" picker: its own socket source, the tree of clusters, namespaces, pods and containers,
// and its keys.
import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ClusterInfo } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { TermPicker, wsPickSource, type PickSourceEvents } from "./TermPicker";

const h = vi.hoisted(() => ({ getObjectJson: vi.fn(), sockets: [] as any[] }));
vi.mock("../api", async (orig) => ({ ...(await orig<typeof import("../api")>()), getObjectJson: (...a: unknown[]) => h.getObjectJson(...a) }));
vi.mock("../ws/client", () => ({
  wsURL: (_l: unknown, _b: string, cluster: string) => `ws://k9w/${cluster}`,
  WsClient: class {
    subs: { res: string; fn: (f: any) => void; off: ReturnType<typeof vi.fn> }[] = [];
    start = vi.fn();
    stop = vi.fn();
    constructor(readonly url: string) {
      h.sockets.push(this);
    }
    subscribe(res: string, _ns: string, fn: (f: any) => void) {
      const off = vi.fn();
      this.subs.push({ res, fn, off });
      return off;
    }
  },
}));

const walk = (n: Node): Node[] => [n, ...n.kids.flatMap(walk)];
const flush = () => new Promise<void>((r) => setTimeout(r, 0));
const cluster = (id: string, o: Partial<ClusterInfo> = {}) => ({ id, displayName: id, server: "", primary: false, status: "ok", ...o }) as ClusterInfo;

let keydown: ((e: any) => void) | undefined;
beforeEach(() => {
  h.sockets.length = 0;
  h.getObjectJson.mockReset();
  keydown = undefined;
  vi.stubGlobal("window", { location: {} });
  vi.stubGlobal("document", { addEventListener: (_t: string, fn: any) => (keydown = fn), removeEventListener: () => (keydown = undefined) });
});
afterEach(() => void vi.unstubAllGlobals());

interface Fake {
  events: Map<string, PickSourceEvents>;
  stopped: string[];
}

function mount(o: { clusters?: ClusterInfo[] | null; initialMode?: "shell" | "debug-pod" | "debug-node"; loader?: ReturnType<typeof vi.fn> | undefined; useDefaultSource?: boolean } = {}) {
  const fake: Fake = { events: new Map(), stopped: [] };
  const [clusters, setClusters] = createSignal<readonly ClusterInfo[] | null>(o.clusters === undefined ? [cluster("main", { label: "prod", color: "red" }), cluster("lab")] : o.clusters);
  const onPick = vi.fn();
  const onClose = vi.fn();
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(TermPicker as any, {
        get clusters() {
          return clusters();
        },
        source: o.useDefaultSource
          ? undefined
          : (id: any, ev: any) => {
              fake.events.set(id, ev);
              return () => fake.stopped.push(id);
            },
        loadContainers: o.loader as never,
        initialMode: o.initialMode,
        onPick,
        onClose,
      }),
    root,
  );
  const items = () => walk(root).filter((n) => n.props.role === "treeitem");
  const labels = () => items().map((n) => textOf(n).replace(/\s+/g, " ").trim());
  const input = () => findAll(root, "input")[0]!;
  const type = (v: string) => input().props.onInput({ currentTarget: { value: v } });
  const press = (key: string, o2: Record<string, unknown> = {}) => {
    const e = { key, preventDefault: vi.fn(), stopPropagation: vi.fn(), target: null, ...o2 };
    keydown!(e);
    return e;
  };
  const sel = () => items().findIndex((n) => n.props["aria-selected"]);
  const rows = (id: string, kind: "pod" | "node", list: { ns: string; name: string }[]) => fake.events.get(id)!.rows(id, kind, list);
  const modeButton = (text: string) => findAll(root, "button").find((b) => textOf(b).includes(text))!;
  return { root, dispose, fake, setClusters, onPick, onClose, items, labels, input, type, press, sel, rows, modeButton };
}

describe("term picker", () => {
  it("watches every cluster once and stops watching when closed", () => {
    const t = mount({ clusters: null });
    expect(textOf(t.root)).toContain("reading the pods and nodes…");
    expect(t.fake.events.size).toBe(0);
    t.setClusters([cluster("a")]);
    const first = t.fake.events.get("a");
    t.setClusters([cluster("a"), cluster("b")]);
    expect(t.fake.events.get("a")).toBe(first);
    t.dispose();
    expect(t.fake.stopped).toEqual(["a", "b"]);
    expect(keydown).toBeUndefined();
  });

  it("opens a cluster, a namespace and a pod to pick a container", async () => {
    const loader = vi.fn(async () => [{ name: "app" }, { name: "dbg", ephemeral: true }]);
    const t = mount({ loader });
    t.rows("main", "pod", [{ ns: "shop", name: "web" }]);
    t.rows("lab", "pod", [{ ns: "a", name: "x" }, { ns: "a", name: "y" }]);
    t.rows("main", "node", [{ ns: "ignored", name: "n1" }]);
    expect(t.labels()).toEqual(["▸lab2 pods", "▸prod1 pod"]);
    expect(t.items()[1]!.props["data-term-pick"]).toBe("c:main");
    t.items()[1]!.props.onClick();
    expect(t.labels()).toEqual(["▸lab2 pods", "▾prod1 pod", "▸shop1"]);
    t.items()[2]!.props.onClick();
    expect(t.items()[3]!.props["data-term-pick"]).toBe("main/pod/shop/web");
    t.items()[3]!.props.onClick();
    expect(textOf(t.root)).toContain("loading containers…");
    // A second open while loading asks again only after it failed.
    t.items()[3]!.props.onClick();
    t.items()[3]!.props.onClick();
    expect(loader).toHaveBeenCalledTimes(1);
    t.items()[4]!.props.onClick();
    expect(t.onPick).not.toHaveBeenCalled();
    await flush();
    expect(t.labels().slice(3)).toEqual(["▾podweb", "└ctrapp", "└ctrdbgephemeral"]);
    expect(t.items()[5]!.props["data-term-pick"]).toBe("main/container/shop/web/dbg");
    t.items()[5]!.props.onClick();
    expect(t.onPick).toHaveBeenCalledWith({ cluster: "main", kind: "pod", ns: "shop", name: "web", container: "dbg" }, "shell");
    // Folded and opened again: the list is kept.
    t.items()[3]!.props.onClick();
    t.items()[3]!.props.onClick();
    expect(loader).toHaveBeenCalledTimes(1);
    expect(t.items()).toHaveLength(6);
    // A press on the backdrop closes the picker.
    const back = walk(t.root).find((n) => n.props["data-menu"] !== undefined)!;
    back.props.onMouseDown({ target: back, currentTarget: back, preventDefault() {} });
    expect(t.onClose).toHaveBeenCalled();
    t.dispose();
  });

  it("shows why the containers of a pod cannot be read, and ignores answers after closing", async () => {
    const loader = vi.fn().mockRejectedValueOnce(new Error("forbidden"));
    const t = mount({ loader, clusters: [cluster("main")] });
    t.rows("main", "pod", [{ ns: "shop", name: "web" }]);
    t.type("web");
    expect(t.items()).toHaveLength(3);
    t.items()[2]!.props.onClick();
    await flush();
    expect(t.labels()[3]).toBe("└forbidden");
    expect(t.items()[3]!.props.classList["term-pick-err"]).toBe(true);

    for (const settle of ["resolve", "reject"]) {
      let ok!: (v: unknown) => void;
      let fail!: (e: unknown) => void;
      loader.mockReturnValueOnce(new Promise((r, j) => ((ok = r), (fail = j))));
      const u = mount({ loader, clusters: [cluster("main")] });
      u.rows("main", "pod", [{ ns: "s", name: "p" }]);
      u.type("p");
      u.items()[2]!.props.onClick();
      u.dispose();
      if (settle === "resolve") ok([]);
      else fail(new Error("x"));
      await flush();
    }
    t.dispose();
  });

  it("switches between shell, pod debug and node debug", () => {
    const t = mount();
    t.rows("main", "pod", [{ ns: "shop", name: "web" }]);
    t.rows("main", "node", [{ ns: "", name: "n1" }]);
    t.rows("lab", "node", [{ ns: "", name: "n2" }, { ns: "", name: "n3" }]);
    const buttons = findAll(t.root, "button");
    const down = { preventDefault: vi.fn() };
    buttons.forEach((b) => b.props.onMouseDown(down));
    expect(down.preventDefault).toHaveBeenCalledTimes(3);
    t.modeButton("Debug a node").props.onClick();
    expect(t.labels()).toEqual(["▸lab2 nodes", "▸prod1 node"]);
    expect(textOf(t.root)).toContain("requires 2FA/OTP verification");
    expect(t.input().props.placeholder).toBe("node name or cluster");
    expect(t.input().props["aria-label"]).toBe("Find a node");
    t.items()[1]!.props.onClick();
    expect(t.items()[2]!.props["data-term-pick"]).toBe("main/node//n1");
    t.items()[2]!.props.onClick();
    expect(t.onPick).toHaveBeenLastCalledWith({ cluster: "main", kind: "node", ns: "", name: "n1" }, "debug-node");
    // The same mode again keeps what is open.
    t.modeButton("Debug a node").props.onClick();
    expect(t.items()).toHaveLength(3);
    t.modeButton("Debug a pod").props.onClick();
    // Only the cluster with pods stays, folded again.
    expect(t.items()).toHaveLength(1);
    expect(t.input().props.placeholder).toBe("pod name, ns/name or cluster");
    t.items()[0]!.props.onClick();
    t.items()[1]!.props.onClick();
    expect(t.labels()[2]).toBe("•podweb");
    t.items()[2]!.props.onClick();
    expect(t.onPick).toHaveBeenLastCalledWith(expect.objectContaining({ name: "web" }), "debug-pod");
    t.modeButton("Shell in a pod").props.onClick();
    expect(t.modeButton("Shell in a pod").props["aria-checked"]).toBe(true);
    t.press("Tab");
    expect(t.modeButton("Debug a pod").props["aria-checked"]).toBe(true);
    t.press("Tab", { shiftKey: true });
    t.press("Tab", { shiftKey: true });
    expect(t.modeButton("Debug a node").props["aria-checked"]).toBe(true);
    t.dispose();
  });

  it("moves, unfolds and folds with the keys, and closes with Esc", async () => {
    const loader = vi.fn(async () => [{ name: "app" }]);
    const t = mount({ loader, clusters: [cluster("main")] });
    t.rows("main", "pod", Array.from({ length: 15 }, (_, i) => ({ ns: "shop", name: `web-${String(i).padStart(2, "0")}` })));
    // The only cluster starts open.
    expect(t.items()).toHaveLength(2);
    t.press("ArrowLeft");
    expect(t.items()).toHaveLength(1);
    t.press("ArrowDown");
    expect(t.sel()).toBe(0);
    t.press("ArrowRight");
    expect(t.items()).toHaveLength(2);
    t.press("ArrowRight");
    expect(t.sel()).toBe(1);
    t.press("ArrowRight");
    t.press("PageDown");
    expect(t.sel()).toBe(11);
    t.press("PageDown");
    expect(t.sel()).toBe(16);
    t.press("PageUp");
    expect(t.sel()).toBe(6);
    t.press("ArrowUp");
    t.press("ArrowUp");
    t.press("ArrowUp");
    t.press("ArrowUp");
    expect(t.sel()).toBe(2);
    t.press("ArrowRight");
    await flush();
    expect(t.labels()[3]).toBe("└ctrapp");
    t.press("ArrowRight");
    expect(t.sel()).toBe(3);
    // From a container, left goes to its pod; then folds it; then up to the namespace.
    t.press("ArrowRight");
    expect(t.sel()).toBe(3);
    t.press("ArrowLeft");
    expect(t.sel()).toBe(2);
    t.press("ArrowLeft");
    expect(t.items()).toHaveLength(17);
    t.press("ArrowLeft");
    expect(t.sel()).toBe(1);
    t.press("ArrowLeft");
    t.press("ArrowLeft");
    expect(t.sel()).toBe(0);
    t.press("ArrowLeft");
    expect(t.items()).toHaveLength(1);
    t.press("ArrowLeft");
    expect(t.items()).toHaveLength(1);
    t.press("PageUp");
    t.press("Enter");
    expect(t.items()).toHaveLength(2);
    t.press("Enter");
    expect(t.items()).toHaveLength(1);
    t.press("Escape");
    expect(t.onClose).toHaveBeenCalled();
    t.dispose();
  });

  it("does not take keys with a modifier, and keeps typing from the app", () => {
    const t = mount({ clusters: [cluster("main")] });
    t.press("Enter");
    for (const k of ["ctrlKey", "altKey", "metaKey"]) expect(t.press("ArrowDown", { [k]: true }).preventDefault).not.toHaveBeenCalled();
    const typed = t.press("a", { target: null });
    expect(typed.stopPropagation).not.toHaveBeenCalled();
    t.dispose();
  });

  it("focuses the filter, says when nothing matches and lists errors", async () => {
    const t = mount({ clusters: [cluster("main")] });
    const focus = vi.fn();
    t.input().focus = focus;
    await flush();
    expect(focus).toHaveBeenCalledWith({ preventScroll: true });
    expect(t.press("a", { target: t.input() }).stopPropagation).toHaveBeenCalled();
    t.fake.events.get("main")!.error("main", "pod", "no access");
    expect(textOf(t.root)).toContain("main pods: no access");
    expect(textOf(t.root)).toContain("no pods");
    t.type("zzz");
    expect(textOf(t.root)).toContain('nothing matches "zzz"');
    t.type("");
    t.modeButton("Debug a node").props.onClick();
    expect(textOf(t.root)).toContain("no nodes");
    t.dispose();
    const none = mount({ clusters: [] });
    expect(textOf(none.root)).toContain("no pods");
    none.dispose();
  });

  it("starts in the mode asked for, naming a cluster without details by its id", () => {
    const t = mount({ initialMode: "debug-node", clusters: [cluster("main")] });
    t.rows("main", "node", [{ ns: "", name: "n1" }]);
    t.setClusters([cluster("other")]);
    expect(t.labels()).toEqual(["▸main1 node"]);
    t.dispose();
  });

  it("reads the containers of a pod from the API, without init containers", async () => {
    h.getObjectJson.mockResolvedValue({ object: { spec: { initContainers: [{ name: "init" }], containers: [{ name: "app" }] } } });
    const t = mount({ clusters: [cluster("main")] });
    t.rows("main", "pod", [{ ns: "shop", name: "web" }]);
    t.type("web");
    t.items()[2]!.props.onClick();
    await flush();
    expect(h.getObjectJson).toHaveBeenCalledWith(expect.stringContaining("pods/shop/web"), { cluster: "main" });
    expect(t.labels().slice(3)).toEqual(["└ctrapp"]);
    t.dispose();
  });
});

describe("the picker's socket source", () => {
  it("follows pods and nodes of the cluster and closes its socket", () => {
    const ev = { rows: vi.fn(), error: vi.fn() };
    const stop = wsPickSource("lab", ev);
    const s = h.sockets[0]!;
    expect(s.url).toBe("ws://k9w/lab");
    expect(s.start).toHaveBeenCalled();
    expect(s.subs.map((x: { res: string }) => x.res)).toEqual(["v1/pods", "v1/nodes"]);
    const pods = s.subs[0]!.fn;
    const row = (uid: string, name: string) => ({ uid, ns: "n", name });
    // New columns start the list over.
    pods({ t: "cols", cols: [] });
    expect(ev.rows).toHaveBeenLastCalledWith("lab", "pod", []);
    pods({ t: "rows", rows: [row("1", "a"), row("2", "b")] });
    expect(ev.rows).toHaveBeenLastCalledWith("lab", "pod", [{ ns: "n", name: "a" }, { ns: "n", name: "b" }]);
    pods({ t: "diff", add: [row("3", "c")], upd: [row("1", "a2")], del: ["2"] });
    expect(ev.rows).toHaveBeenLastCalledWith("lab", "pod", [{ ns: "n", name: "a2" }, { ns: "n", name: "c" }]);
    pods({ t: "diff" });
    pods({ t: "other" });
    expect(ev.rows).toHaveBeenCalledTimes(4);
    s.subs[1]!.fn({ t: "err", message: "nodes are forbidden" });
    expect(ev.error).toHaveBeenCalledWith("lab", "node", "nodes are forbidden");
    stop();
    expect(s.subs.every((x: { off: ReturnType<typeof vi.fn> }) => x.off.mock.calls.length === 1)).toBe(true);
    expect(s.stop).toHaveBeenCalled();
  });

  it("is what the picker uses unless told otherwise", () => {
    const t = mount({ useDefaultSource: true, clusters: [cluster("main")] });
    expect(h.sockets).toHaveLength(1);
    t.dispose();
    expect(h.sockets[0]!.stop).toHaveBeenCalled();
  });
});
