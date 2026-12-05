import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Me } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { About, aboutRows, AUTHOR_URL, REPO_URL } from "./About";

vi.mock("./Dialogs", () => ({
  Modal: (p: { title: string; onCancel: () => void; foot?: unknown; children: unknown }) => {
    const box = createNode("modal");
    box.props = { title: p.title, onCancel: p.onCancel };
    return [box, p.foot, p.children];
  },
}));
vi.mock("./MenuBox", () => ({
  Hint: (p: { k: string; children: unknown }) => {
    const el = createNode("hint");
    el.props = { k: p.k };
    return [el, p.children];
  },
}));

let docListeners: Map<string, Set<(e: any) => void>>;
let rafQueue: Array<() => void>;

beforeEach(() => {
  docListeners = new Map();
  rafQueue = [];
  vi.stubGlobal("document", {
    addEventListener: (type: string, fn: (e: any) => void) => {
      if (!docListeners.has(type)) docListeners.set(type, new Set());
      docListeners.get(type)!.add(fn);
    },
    removeEventListener: (type: string, fn: (e: any) => void) => {
      docListeners.get(type)?.delete(fn);
    },
  });
  vi.stubGlobal("requestAnimationFrame", (cb: () => void) => {
    rafQueue.push(cb);
    return rafQueue.length;
  });
  vi.stubGlobal("cancelAnimationFrame", vi.fn());
  vi.stubGlobal("window", { open: vi.fn() });
  vi.stubGlobal("navigator", { clipboard: { writeText: vi.fn(() => Promise.resolve()) } });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

const fullMe: Me = {
  username: "alice",
  groups: [],
  csrfToken: "tok",
  mode: "local",
  cluster: "prod",
  clusterId: "prod-1",
  version: "v1.2.3",
  k8sVersion: "v1.31.0",
  features: { readOnly: false, exec: true, secretReveal: false, portForward: false },
};

function mount(props: Parameters<typeof About>[0]): { root: Node; dispose: () => void } {
  const root = createNode("root");
  const dispose = render(() => createComponent(About as any, props as any) as any, root);
  return { root, dispose };
}

describe("aboutRows", () => {
  it("includes version, k8sVersion, cluster, mode and links when present", () => {
    const rows = aboutRows(fullMe);
    expect(rows.find((r) => r.key === "version")?.value).toBe("v1.2.3");
    expect(rows.find((r) => r.key === "kubernetes")?.value).toBe("v1.31.0");
    expect(rows.find((r) => r.key === "cluster")?.value).toBe("prod");
    expect(rows.find((r) => r.key === "mode")?.value).toBe("local");
    expect(rows.find((r) => r.key === "repository")?.href).toBe(REPO_URL);
    expect(rows.find((r) => r.key === "author")?.href).toBe(AUTHOR_URL);
  });

  it("falls back to unknown version and omits optional fields", () => {
    const rows = aboutRows({ version: "", k8sVersion: "", cluster: "", mode: "" as any });
    expect(rows.find((r) => r.key === "version")?.value).toBe("unknown");
    expect(rows.find((r) => r.key === "kubernetes")).toBeUndefined();
    expect(rows.find((r) => r.key === "cluster")).toBeUndefined();
    expect(rows.find((r) => r.key === "mode")).toBeUndefined();
  });
});

describe("About", () => {
  it("renders metadata, links, cluster mark, and focuses on mount and rAF", () => {
    const onClose = vi.fn();
    const { root, dispose } = mount({
      me: fullMe,
      cluster: { id: "prod-1", displayName: "Prod", server: "https://p", primary: true, status: "ok", label: "PROD", color: "red" },
      onClose,
    });
    const text = textOf(root);
    expect(text).toContain("$ k9w --about");
    expect(text).toContain("v1.2.3");
    expect(text).toContain("PROD");
    expect(findAll(root, "a").some((a) => a.props.href === REPO_URL)).toBe(true);

    const aboutDiv = findAll(root, "div").find((d) => d.props.class === "about")!;
    const focusSpy = vi.spyOn(aboutDiv, "focus");
    (aboutDiv as any).isConnected = true;
    rafQueue[0]!();
    expect(focusSpy).toHaveBeenCalledTimes(1);

    (aboutDiv as any).isConnected = false;
    rafQueue[0]!();
    expect(focusSpy).toHaveBeenCalledTimes(1);

    dispose();
    expect(cancelAnimationFrame).toHaveBeenCalled();
    expect(docListeners.get("keydown")?.size ?? 0).toBe(0);
  });

  it("handles keyboard shortcuts s, c, q and ignores modified or unknown keys", async () => {
    const onClose = vi.fn();
    const onFlash = vi.fn();
    const { root, dispose } = mount({ me: fullMe, onClose, onFlash });
    const aboutDiv = findAll(root, "div").find((d) => d.props.class === "about")!;

    const press = (key: string, extra: Record<string, unknown> = {}) => {
      const preventDefault = vi.fn();
      aboutDiv.props.onKeyDown({ key, ctrlKey: false, metaKey: false, altKey: false, preventDefault, ...extra });
      return preventDefault;
    };

    expect(press("s", { ctrlKey: true })).not.toHaveBeenCalled();
    expect(press("x")).not.toHaveBeenCalled();

    expect(press("s")).toHaveBeenCalledTimes(1);
    expect(window.open).toHaveBeenCalledWith(REPO_URL, "_blank", "noopener,noreferrer");

    expect(press("c")).toHaveBeenCalledTimes(1);
    await Promise.resolve();
    expect(onFlash).toHaveBeenCalledWith("copied the repository URL");

    vi.mocked(navigator.clipboard.writeText).mockRejectedValueOnce(new Error("denied"));
    press("c");
    await Promise.resolve();
    await Promise.resolve();
    expect(onFlash).toHaveBeenCalledWith("could not copy: select the URL and copy it by hand");

    expect(press("q")).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
    dispose();
  });

  it("handles document Escape listener and footer buttons", async () => {
    const onClose = vi.fn();
    const { root, dispose } = mount({ me: fullMe, onClose });
    const aboutDiv = findAll(root, "div").find((d) => d.props.class === "about")!;
    (aboutDiv as any).contains = (t: unknown) => t === "inside";

    const docHandler = [...docListeners.get("keydown")!][0]!;
    const prevent = vi.fn();
    const stop = vi.fn();
    // Non-escape ignored
    docHandler({ key: "a", defaultPrevented: false, target: "outside", preventDefault: prevent, stopPropagation: stop });
    // Default prevented ignored
    docHandler({ key: "Escape", defaultPrevented: true, target: "outside", preventDefault: prevent, stopPropagation: stop });
    // Target inside el ignored (Modal handles it)
    docHandler({ key: "Escape", defaultPrevented: false, target: "inside", preventDefault: prevent, stopPropagation: stop });
    expect(onClose).not.toHaveBeenCalled();

    // Target outside el closes
    docHandler({ key: "Escape", defaultPrevented: false, target: "outside", preventDefault: prevent, stopPropagation: stop });
    expect(prevent).toHaveBeenCalledTimes(1);
    expect(stop).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);

    // Footer buttons: star, copy (without onFlash), close
    const buttons = findAll(root, "button");
    expect(buttons).toHaveLength(3);
    for (const b of buttons) {
      const pd = vi.fn();
      b.props.onMouseDown({ preventDefault: pd });
      expect(pd).toHaveBeenCalledTimes(1);
    }
    buttons[0]!.props.onClick();
    expect(window.open).toHaveBeenCalledTimes(1);
    buttons[1]!.props.onClick();
    await Promise.resolve();
    buttons[2]!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(2);
    dispose();
  });
});
