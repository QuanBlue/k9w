import { createServer, type ViteDevServer } from "vite";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

const file = (path: string) => decodeURIComponent(new URL(path, import.meta.url).pathname);

// The dev server proxies a w9s without login, so it must grant no CORS access.
describe("dev server", () => {
  let server: ViteDevServer;
  let url: string;
  beforeAll(async () => {
    server = await createServer({
      configFile: file("../vite.config.ts"),
      root: file(".."),
      logLevel: "silent",
      cacheDir: file("../node_modules/.vite/devserver-test"), // not a running dev server's
      optimizeDeps: { noDiscovery: true, include: [] },
      server: { host: "127.0.0.1", port: 0, strictPort: false, watch: null, ws: false },
    });
    await server.listen();
    url = server.resolvedUrls!.local[0]!;
  }, 30_000);
  afterAll(() => server?.close());

  it("grants another localhost origin nothing, preflight included", async () => {
    for (const method of ["GET", "OPTIONS"]) {
      const res = await fetch(url + "api/me", {
        method,
        headers: { Origin: "http://localhost:3000", "Access-Control-Request-Method": "DELETE" },
      });
      expect(res.headers.get("access-control-allow-origin")).toBeNull();
      expect(res.headers.get("access-control-allow-methods")).toBeNull();
    }
  });
});
