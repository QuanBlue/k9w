// The service worker registration that importing main starts (its own file: it needs a navigator
// that has one before the module runs).
import { afterEach, expect, it, vi } from "vitest";

vi.mock("solid-js/web", () => ({ render: () => () => {} }));
vi.mock("./theme", () => ({}));

afterEach(() => vi.unstubAllGlobals());

it("registers the service worker once the page has loaded, and lives with a refusal", async () => {
  const load: (() => void)[] = [];
  const register = vi.fn().mockRejectedValue(new Error("insecure"));
  vi.stubGlobal("navigator", { serviceWorker: { register } });
  const loc = { protocol: "https:", host: "localhost", origin: "https://localhost", pathname: "/", search: "", hash: "", reload: vi.fn() };
  vi.stubGlobal("window", {
    history: { state: null, pushState() {}, replaceState() {} },
    location: loc,
    addEventListener: (t: string, f: () => void) => t === "load" && load.push(f),
    removeEventListener: () => {},
  });
  vi.stubGlobal("document", { getElementById: () => null, querySelector: () => null, addEventListener: () => {}, removeEventListener: () => {} });
  await import("./main");
  expect(register).not.toHaveBeenCalled();
  for (const f of load) f();
  await Promise.resolve();
  expect(register).toHaveBeenCalledWith("/sw.js", { scope: "/" });
}, 120_000);
