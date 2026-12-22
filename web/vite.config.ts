import { defineConfig } from "vitest/config";
import solid from "vite-plugin-solid";

// Dev proxy target: the Go server (`make dev`) or the mock (`npm run mock`).
const backend = process.env.K9W_BACKEND ?? "http://127.0.0.1:8080";
const wsBackend = backend.replace(/^http/, "ws");

// No changeOrigin: the backend checks Origin (and Host) against --external-url
// http://localhost:5173, so the browser's headers must pass through untouched.
// The entry script blocks rendering (where supported) so an explicit theme choice,
// applied by theme.ts on <html>, is in place before the first paint. Vite rewrites
// the tag, so the attribute is added to the built HTML.
const renderBlocking = {
  name: "k9w-render-blocking",
  transformIndexHtml: {
    order: "post" as const,
    handler: (html: string) => html.replace(/<script type="module"(?![^>]*blocking)/, '<script type="module" blocking="render"'),
  },
};

// Under Vitest, .tsx compiles against a renderer without a DOM, so that tests
// can mount views in node; solid-js must then be its reactive (browser) build.
const underTest = !!process.env.VITEST;
const file = (path: string) => decodeURIComponent(new URL(path, import.meta.url).pathname);
const testSolid = { hot: false, ssr: false, solid: { generate: "universal" as const, moduleName: file("./src/test/renderer.ts") } };

export default defineConfig({
  // The build's version, for the "k9w was updated" notice (src/version.ts); `make web` passes it.
  define: { __K9W_VERSION__: JSON.stringify(process.env.K9W_VERSION ?? "dev") },
  plugins: [solid(underTest ? testSolid : {}), renderBlocking],
  resolve: underTest ? { alias: [{ find: /^solid-js$/, replacement: file("./node_modules/solid-js/dist/solid.js") }] } : {},
  // Relative asset URLs: the server sets <base href> in index.html, so one
  // build serves any base path (docs/api.md D.1). The dev server uses "/".
  base: "./",
  server: {
    host: "localhost",
    port: 5173,
    strictPort: true,
    // The UI is same-origin with the proxy. Vite's default would let every
    // localhost origin read the proxied API, which in dev mode needs no login.
    cors: false,
    proxy: {
      "/api": { target: backend },
      "/healthz": { target: backend },
      "/readyz": { target: backend },
      "/ws": { target: wsBackend, ws: true },
      // Port forward links.
      "/_pf": { target: backend, ws: true },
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
    // Not the 5 s default: a loaded machine takes longer to load a big view module the first time.
    testTimeout: 20_000,
    server: { deps: { inline: [/solid-js/] } },
    // `npm run coverage`: every source file counts, tested or not.
    coverage: {
      provider: "v8",
      include: ["src/**/*.{ts,tsx}"],
      exclude: ["src/**/*.test.ts", "src/test/**", "src/**/*.d.ts"],
      reporter: ["text-summary", "json-summary", "html"],
      reportsDirectory: "coverage",
    },
  },
});
