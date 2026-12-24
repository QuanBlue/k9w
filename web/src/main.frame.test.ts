// The session notice in the main frame (main.tsx insideFrame): placed inside the frame's
// bottom-right corner, again when the window or the frame changes size, and back to the CSS
// position without a frame. Also: dev mode has no account preferences to sync.
import { afterEach, beforeAll, expect, it, vi } from "vitest";
import type { Node as BaseNode } from "./test/renderer";

type Styled = BaseNode & { style: Record<string, string> & { removeProperty(k: string): void } };

vi.mock("./test/renderer", async (orig) => {
  const mod = await orig<typeof import("./test/renderer")>();
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = mod.createElement(tag) as Styled;
      const style: Record<string, string> = {};
      Object.defineProperty(style, "removeProperty", { value: (k: string) => delete style[k], enumerable: false });
      n.style = style as Styled["style"];
      return n;
    },
  };
});
const mod = vi.hoisted(() => ({ dispose: undefined as (() => void) | undefined }));
vi.mock("solid-js/web", async () => {
  const r = await import("./test/renderer");
  return { render: (code: () => any) => (mod.dispose = r.render(code, r.createNode("root"))) };
});
vi.mock("./theme", () => ({}));
vi.mock("./ClusterHost", async () => {
  const r = await import("./test/renderer");
  return { ClusterHost: () => r.createNode("div") };
});
vi.mock("./ws/client", () => ({
  wsURL: () => "ws://localhost/ws",
  WsClient: class {
    stop = vi.fn();
    retryNow = vi.fn();
    sessionReplaced = vi.fn();
  },
}));
const prefs = vi.hoisted(() => ({ start: vi.fn(async () => {}), stop: vi.fn() }));
vi.mock("./prefs", () => ({ startPrefsSync: prefs.start, stopPrefsSync: prefs.stop }));

import { createComponent, createNode, findAll, render } from "./test/renderer";

beforeAll(async () => {
  // Loaded before the tests' clock starts (see main.test.ts).
  await Promise.all([import("./api"), import("./router"), import("./auth/machine"), import("./components/ChunkFailed"), new Response("{}").json()]);
}, 120_000);

const win = new Map<string, Set<() => void>>();
let frame: { getBoundingClientRect: () => { bottom: number; right: number; width: number } } | null = null;
let observed: unknown[] = [];
let roCallback: (() => void) | undefined;
let roDisconnects = 0;
let moCallback: (() => void) | undefined;
let moObserved: unknown[] = [];
let moDisconnects = 0;
let rafs: (() => void)[] = [];

function stub(o: { querySelector?: boolean; resizeObserver?: boolean; getElementById?: boolean } = {}) {
  win.clear();
  observed = [];
  roCallback = undefined;
  roDisconnects = 0;
  moCallback = undefined;
  moObserved = [];
  moDisconnects = 0;
  rafs = [];
  const listen = (t: string, f: () => void) => {
    if (!win.has(t)) win.set(t, new Set());
    win.get(t)!.add(f);
  };
  vi.stubGlobal("BroadcastChannel", undefined);
  vi.stubGlobal("window", {
    innerWidth: 1000,
    innerHeight: 800,
    history: { state: null, replaceState: vi.fn(), pushState: vi.fn() },
    location: { protocol: "https:", host: "localhost", origin: "https://localhost", pathname: "/", search: "", hash: "", reload: vi.fn() },
    addEventListener: listen,
    removeEventListener: (t: string, f: () => void) => win.get(t)?.delete(f),
  });
  const doc: Record<string, unknown> = {
    getElementById: o.getElementById === false ? undefined : () => createNode("div"),
    addEventListener: () => {},
    removeEventListener: () => {},
  };
  if (o.querySelector !== false) doc.querySelector = (sel: string) => (sel === ".frame" ? frame : null);
  vi.stubGlobal("document", doc);
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => (rafs.push(f), rafs.length));
  if (o.resizeObserver !== false) {
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(cb: () => void) {
          roCallback = cb;
        }
        observe(el: unknown) {
          observed.push(el);
        }
        disconnect() {
          roDisconnects++;
        }
      },
    );
  } else vi.stubGlobal("ResizeObserver", undefined);
  if (o.resizeObserver !== false) {
    vi.stubGlobal(
      "MutationObserver",
      class {
        constructor(cb: () => void) {
          moCallback = cb;
        }
        observe(el: unknown) {
          moObserved.push(el);
        }
        disconnect() {
          moDisconnects++;
        }
      },
    );
  } else vi.stubGlobal("MutationObserver", undefined);
  const mem = () => {
    const m = new Map<string, string>();
    return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), removeItem: (k: string) => void m.delete(k) };
  };
  vi.stubGlobal("sessionStorage", mem());
  vi.stubGlobal("localStorage", mem());
  const soon = new Date(Date.now() + 4 * 60_000).toISOString(); // within the warning
  vi.stubGlobal("fetch", async (path: string) =>
    String(path).endsWith("/api/session")
      ? new Response(JSON.stringify({ authenticated: true }))
      : new Response(JSON.stringify({ username: "dev", csrfToken: "t", mode: "dev", expiresAt: soon })),
  );
}

let dispose: (() => void) | undefined;
afterEach(() => {
  dispose?.();
  dispose = undefined;
  frame = null;
  vi.unstubAllGlobals();
});

async function mountWarning() {
  const { Root } = await import("./main");
  // The Root main renders on import (once per file): not the one under test.
  mod.dispose?.();
  mod.dispose = undefined;
  const root = createNode("root");
  dispose = render(() => createComponent(Root as any, {}) as any, root);
  const warn = () => findAll(root, "div").find((d) => d.props["data-session-warning"] !== undefined) as Styled | undefined;
  await vi.waitFor(() => expect(warn()).toBeDefined());
  return warn()!;
}

it("places the warning inside the frame, again on resize, and lets go on cleanup", async () => {
  stub();
  frame = { getBoundingClientRect: () => ({ bottom: 700, right: 900, width: 600 }) };
  const el = await mountWarning();
  // dev mode: no preferences of an account to sync
  expect(prefs.start).not.toHaveBeenCalled();
  expect(el.style.bottom).toBeUndefined(); // on the next frame
  rafs.forEach((f) => f());
  // 800 - 700 + 8 = 108; 1000 - 900 + 8 = 108; 600 - 16 = 584
  expect({ ...el.style }).toEqual({ bottom: "108px", right: "108px", maxWidth: "584px" });
  expect(observed).toEqual([frame]);
  // a frame against the window's corner, and narrow: the minimums
  frame = { getBoundingClientRect: () => ({ bottom: 800, right: 1000, width: 100 }) };
  roCallback!();
  expect({ ...el.style }).toEqual({ bottom: "8px", right: "8px", maxWidth: "200px" });
  frame = { getBoundingClientRect: () => ({ bottom: 900, right: 1100, width: 300 }) };
  win.get("resize")!.forEach((f) => f());
  expect({ ...el.style }).toEqual({ bottom: "4px", right: "4px", maxWidth: "284px" });
  expect(moObserved).toHaveLength(1);
  frame = { getBoundingClientRect: () => ({ bottom: 850, right: 1050, width: 320 }) };
  moCallback!();
  expect({ ...el.style }).toEqual({ bottom: "4px", right: "4px", maxWidth: "304px" });
  // the frame is gone (the sign-in screens): the CSS position again
  frame = null;
  win.get("resize")!.forEach((f) => f());
  expect(el.style.bottom).toBeUndefined();
  expect(el.style.right).toBeUndefined();
  dispose!();
  dispose = undefined;
  expect(win.get("resize")!.size).toBe(0);
  expect(roDisconnects).toBe(1);
  expect(moDisconnects).toBe(1);
});

it("works without ResizeObserver, and does nothing in a page that cannot be queried", async () => {
  stub({ resizeObserver: false });
  frame = { getBoundingClientRect: () => ({ bottom: 700, right: 900, width: 600 }) };
  const el = await mountWarning();
  rafs.forEach((f) => f());
  expect(el.style.bottom).toBe("108px");
  expect(observed).toEqual([]);
  dispose!();
  dispose = undefined;
  expect(win.get("resize")!.size).toBe(0);
  vi.unstubAllGlobals();

  stub({ querySelector: false });
  const el2 = await mountWarning();
  expect(rafs).toEqual([]);
  expect(win.get("resize")).toBeUndefined();
  expect(el2.style.bottom).toBeUndefined();
});

it("leaves the CSS position when no frame was ever there, watches one frame once, and needs no #root", async () => {
  stub({ getElementById: false });
  const el = await mountWarning();
  rafs.forEach((f) => f());
  expect(el.style.bottom).toBeUndefined();
  expect(moObserved).toEqual([]);
  frame = { getBoundingClientRect: () => ({ bottom: 700, right: 900, width: 600 }) };
  win.get("resize")!.forEach((f) => f());
  win.get("resize")!.forEach((f) => f());
  expect(observed).toEqual([frame]);
  expect(el.style.bottom).toBe("108px");
});
