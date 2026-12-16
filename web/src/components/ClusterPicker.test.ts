import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ClusterInfo } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { ClusterPicker } from "./ClusterPicker";

vi.mock("./MenuBox", () => ({
  MenuBox: (p: { title: string; count?: number; onClose: () => void; foot?: unknown; children: unknown }) => {
    const box = createNode("menubox");
    box.props = { title: p.title, count: p.count, onClose: p.onClose };
    return [box, p.foot, p.children];
  },
  Hints: () => null,
}));

let docListeners: Map<string, Set<(e: any) => void>>;
let scrollIntoViewSpy: ReturnType<typeof vi.fn>;

beforeEach(() => {
  docListeners = new Map();
  scrollIntoViewSpy = vi.fn();
  vi.stubGlobal("document", {
    addEventListener: (type: string, fn: (e: any) => void) => {
      if (!docListeners.has(type)) docListeners.set(type, new Set());
      docListeners.get(type)!.add(fn);
    },
    removeEventListener: (type: string, fn: (e: any) => void) => {
      docListeners.get(type)?.delete(fn);
    },
    getElementById: () => ({ scrollIntoView: scrollIntoViewSpy }),
  });
});

afterEach(() => vi.unstubAllGlobals());

const clusters: ClusterInfo[] = [
  { id: "prod", displayName: "Production", server: "https://prod:6443", primary: true, status: "ok", version: "v1.31.0", label: "PROD", color: "red" },
  { id: "dev", displayName: "Development", server: "https://dev:6443", primary: false, status: "unreachable", sharedIdentity: true },
  { id: "lab", displayName: "Lab", server: "https://lab:6443", primary: false, status: "unknown" as any, version: "v1.30.0" },
];

function mount(props: Parameters<typeof ClusterPicker>[0]): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(ClusterPicker as any, props as any) as any, root);
  return { root, dispose };
}

describe("ClusterPicker", () => {
  it("shows loading, error, and empty states", () => {
    const loading = mount({ clusters: null, current: "", onPick: vi.fn(), onClose: vi.fn() });
    expect(textOf(loading.root)).toContain("reading the clusters");
    loading.dispose();

    const errored = mount({ clusters: null, error: "503 down", current: "", onPick: vi.fn(), onClose: vi.fn() });
    expect(textOf(errored.root)).toContain("cannot read the clusters: 503 down");
    errored.dispose();

    const empty = mount({ clusters: [], current: "", onPick: vi.fn(), onClose: vi.fn() });
    expect(textOf(empty.root)).toContain('no cluster matches ""');
    // Move and Enter on empty list do nothing
    const key = [...docListeners.get("keydown")!][0]!;
    key({ key: "j", target: null, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    key({ key: "Enter", target: null, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    empty.dispose();
  });

  it("renders cluster rows with status classes, shared identity badge, and handles click", async () => {
    const onPick = vi.fn();
    const onClose = vi.fn();
    const { root, dispose } = mount({ clusters, current: "prod", onPick, onClose });
    await Promise.resolve();
    expect(scrollIntoViewSpy).toHaveBeenCalled();

    const options = findAll(root, "div").filter((d) => d.props.role === "option");
    expect(options).toHaveLength(3);
    expect(textOf(options[0]!)).toContain("*");
    expect(textOf(options[0]!)).toContain("PROD");
    expect(textOf(options[1]!)).toContain("shared identity");
    expect(findAll(options[1]!, "span").find((s) => s.props.class === "cl-warnc cp-shared")?.props.title).toMatch(/^Shared identity: /);
    expect(textOf(options[1]!)).toContain("-");

    const statuses = findAll(root, "span").filter((s) => String(s.props.class ?? "").startsWith("cp-status"));
    expect(statuses.map((s) => s.props.class)).toEqual(["cp-status cl-ok", "cp-status cl-bad", "cp-status cl-dim"]);

    options[1]!.props.onClick();
    expect(onPick).toHaveBeenCalledWith("dev");
    dispose();
  });

  it("supports keyboard navigation, filtering, and escape semantics", () => {
    const onPick = vi.fn();
    const onClose = vi.fn();
    const { root, dispose } = mount({ clusters, current: "prod", onPick, onClose });
    const input = findAll(root, "input")[0]!;
    const list = findAll(root, "div").find((d) => d.props.role === "listbox")!;
    (input as any).blur = vi.fn();
    const inputFocus = vi.spyOn(input, "focus");
    const listFocus = vi.spyOn(list, "focus");
    const key = [...docListeners.get("keydown")!][0]!;

    const fire = (k: string, extra: Record<string, unknown> = {}) => {
      const preventDefault = vi.fn();
      const stopPropagation = vi.fn();
      key({ key: k, ctrlKey: false, metaKey: false, altKey: false, target: list, preventDefault, stopPropagation, ...extra });
      return { preventDefault, stopPropagation };
    };

    // Modifier key ignored
    expect(fire("j", { ctrlKey: true }).preventDefault).not.toHaveBeenCalled();
    // Unknown key ignored
    expect(fire("x").preventDefault).not.toHaveBeenCalled();

    // Navigation: j -> dev, G -> lab, k -> dev, g -> prod, End -> lab, Home -> prod, ArrowDown -> dev, ArrowUp -> prod
    fire("j");
    fire("Enter");
    expect(onPick).toHaveBeenLastCalledWith("dev");

    fire("G");
    fire("Enter");
    expect(onPick).toHaveBeenLastCalledWith("lab");

    fire("k");
    fire("Enter");
    expect(onPick).toHaveBeenLastCalledWith("dev");

    fire("g");
    fire("Enter");
    expect(onPick).toHaveBeenLastCalledWith("prod");

    fire("End");
    fire("ArrowUp");
    fire("Enter");
    expect(onPick).toHaveBeenLastCalledWith("dev");

    fire("Home");
    fire("ArrowDown");
    fire("Enter");
    expect(onPick).toHaveBeenLastCalledWith("dev");

    // "/" focuses filter input
    fire("/");
    expect(inputFocus).toHaveBeenCalledTimes(1);

    // Typing a letter into filter input stops propagation without preventDefault
    const typed = fire("d", { target: input });
    expect(typed.stopPropagation).toHaveBeenCalledTimes(1);
    expect(typed.preventDefault).not.toHaveBeenCalled();

    // Filter via onInput: Enter while typing immediately picks the matched/arrow-selected cluster
    input.props.onInput({ currentTarget: { value: "lab" } });
    expect(findAll(root, "div").filter((d) => d.props.role === "option")).toHaveLength(1);
    fire("Enter", { target: input });
    expect(onPick).toHaveBeenLastCalledWith("lab");

    // ArrowDown while typing selects the second match and Enter picks it
    input.props.onInput({ currentTarget: { value: "e" } }); // Development, Lab (or prod/dev/lab)
    const filtered = findAll(root, "div").filter((d) => d.props.role === "option");
    if (filtered.length >= 2) {
      fire("ArrowDown", { target: input });
      fire("Enter", { target: input });
      expect(onPick).toHaveBeenLastCalledWith(filtered[1]!.props.id.replace("cluster-opt-", ""));
    }
    void listFocus;

    // Escape with filter active clears filter instead of closing
    fire("Escape", { target: input });
    expect(onClose).not.toHaveBeenCalled();
    expect((input as any).blur).toHaveBeenCalledTimes(1);
    expect(findAll(root, "div").filter((d) => d.props.role === "option")).toHaveLength(3);

    // Escape / q with empty filter closes
    fire("q");
    expect(onClose).toHaveBeenCalledTimes(1);
    fire("Escape");
    expect(onClose).toHaveBeenCalledTimes(2);

    dispose();
    expect(docListeners.get("keydown")?.size ?? 0).toBe(0);
  });
});
