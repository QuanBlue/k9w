// Mounts the real app root: which /api/me calls count as user activity.
import { afterEach, expect, it, vi } from "vitest";
import type { WsClient } from "./ws/client";

const h = vi.hoisted(() => ({ ws: undefined as unknown, activity: undefined as (() => void) | undefined }));
vi.mock("solid-js/web", async () => {
  const r = await import("./test/renderer");
  return { render: (code: () => any) => r.render(code, r.createNode("root")) };
});
vi.mock("./theme", () => ({}));
vi.mock("./App", () => ({ App: () => null }));
vi.mock("./auth/AuthScreens", () => ({
  ChangePasswordScreen: () => null,
  DeniedScreen: () => null,
  EnrollScreen: () => null,
  ErrorScreen: () => null,
  LoginScreen: () => null,
  RecoveryScreen: () => null,
  StepUpDialog: () => null,
  TotpScreen: () => null,
}));
vi.mock("./auth/keepalive", () => ({
  createKeepAlive: (o: { ping: () => Promise<unknown> }) => () => void o.ping(),
  installKeepAlive: (f: () => void) => ((h.activity = f), () => {}),
}));
vi.mock("./ws/client", () => ({
  wsURL: () => "ws://localhost/ws",
  WsClient: class {
    constructor() {
      h.ws = this;
    }
    stop() {}
    rebind() {}
  },
}));

afterEach(() => vi.unstubAllGlobals());

it("marks the reconnect check as background, and the keep-alive not", async () => {
  const marks: (string | undefined)[] = [];
  vi.stubGlobal("window", { history: { state: null, replaceState() {} }, location: { pathname: "/", search: "" }, addEventListener() {} });
  vi.stubGlobal("document", { getElementById: () => null, querySelector: () => null, addEventListener() {}, removeEventListener() {} });
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    // The session probe of the page load comes before the first /api/me.
    if (path.endsWith("/api/session")) return new Response(JSON.stringify({ authenticated: true }));
    // The account's preferences, read after sign-in (prefs.ts), are not session checks.
    if (path.endsWith("/api/me/prefs")) return new Response(JSON.stringify({ prefs: {}, saved: true }));
    marks.push((init.headers as Record<string, string>)["X-K9w-Background"]);
    return new Response(JSON.stringify({ username: "alice", csrfToken: "t", mode: "local" }));
  });
  await import("./main");
  await vi.waitFor(() => expect(h.activity).toBeDefined());
  await (h.ws as WsClient).gate!();
  h.activity!();
  await vi.waitFor(() => expect(marks).toHaveLength(3));
  expect(marks).toEqual([undefined, "1", undefined]);
});
