import { defineConfig } from "vitest/config";
import solid from "vite-plugin-solid";

// Dev proxy target: the Go server (`make dev`) or the mock (`npm run mock`).
const backend = process.env.W9S_BACKEND ?? "http://127.0.0.1:8080";
const wsBackend = backend.replace(/^http/, "ws");

// No changeOrigin: the backend checks Origin (and Host) against --external-url
// http://localhost:5173, so the browser's headers must pass through untouched.
// The entry script blocks rendering (where supported) so an explicit theme choice,
// applied by theme.ts on <html>, is in place before the first paint. Vite rewrites
// the tag, so the attribute is added to the built HTML.
const renderBlocking = {
  name: "w9s-render-blocking",
  transformIndexHtml: {
    order: "post" as const,
    handler: (html: string) => html.replace(/<script type="module"(?![^>]*blocking)/, '<script type="module" blocking="render"'),
  },
};

export default defineConfig({
  plugins: [solid(), renderBlocking],
  // Relative asset URLs: the server sets <base href> in index.html, so one
  // build serves any base path (docs/api.md D.1). The dev server uses "/".
  base: "./",
  server: {
    host: "localhost",
    port: 5173,
    strictPort: true,
    proxy: {
      "/api": { target: backend },
      "/healthz": { target: backend },
      "/readyz": { target: backend },
      "/ws": { target: wsBackend, ws: true },
    },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    target: "es2022",
    modulePreload: { polyfill: false },
    sourcemap: false,
  },
  test: {
    include: ["src/**/*.test.ts"],
    environment: "node",
  },
});
