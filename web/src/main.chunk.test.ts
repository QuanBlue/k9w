// The app root in a browser without BroadcastChannel, and with the account setup chunk failing to load.
import { afterEach, expect, it, vi } from "vitest";
import { createComponent, createNode, render as renderNode, textOf, type Node } from "./test/renderer";

vi.mock("solid-js/web", async () => {
  const r = await import("./test/renderer");
  return { render: (code: () => any) => r.render(code, r.createNode("root")) };
});
vi.mock("./theme", () => ({}));
vi.mock("./ClusterHost", () => ({ ClusterHost: () => createNode("div") }));
vi.mock("./auth/LinkScreen", () => {
  throw new Error("chunk gone");
});
vi.mock("./auth/TgSecretScreen", () => {
  throw new Error("tg chunk gone");
});
vi.mock("./ws/client", () => ({
  wsURL: () => "ws://localhost/ws",
  WsClient: class {
    stop = vi.fn();
    retryNow = vi.fn();
    sessionReplaced = vi.fn();
  },
}));

afterEach(() => vi.unstubAllGlobals());

it("without BroadcastChannel a rotation is local only, and a link whose setup cannot load says so", async () => {
  const listen = () => {};
  vi.stubGlobal("BroadcastChannel", undefined);
  vi.stubGlobal("window", {
    history: { state: null, replaceState: vi.fn(), pushState: vi.fn() },
    location: { protocol: "https:", host: "localhost", origin: "https://localhost", pathname: "/", search: "", hash: "", reload: vi.fn() },
    addEventListener: listen,
    removeEventListener: listen,
  });
  vi.stubGlobal("document", { getElementById: () => createNode("div"), querySelector: () => null, addEventListener: listen, removeEventListener: listen });
  vi.stubGlobal("sessionStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
  vi.stubGlobal("localStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
  vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ authenticated: false })));

  const { Root } = await import("./main");
  const { chunkText } = await import("./components/ChunkFailed");
  const api = await import("./api");
  // a step-up replaces the session: nothing to tell other tabs, and nothing throws
  vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ csrfToken: "t2" })));
  await expect(api.rotateSession("/api/auth/stepup", { code: "123456" })).resolves.toBeUndefined();

  const root: Node = createNode("root");
  const dispose = renderNode(() => createComponent(Root as any, { enroll: "tok-1" }) as any, root);
  await vi.waitFor(() => expect(textOf(root)).toContain(chunkText("the account setup")));
  dispose();

  const root2: Node = createNode("root");
  const dispose2 = renderNode(() => createComponent(Root as any, { tgSecret: "sec-1" }) as any, root2);
  await vi.waitFor(() => expect(textOf(root2)).toContain(chunkText("the Secret viewer")));
  dispose2();
});
