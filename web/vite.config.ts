import { defineConfig } from "vitest/config";
import solid from "vite-plugin-solid";

// Dev proxy target: the Go server (`make dev`) or the mock (`npm run mock`).
const backend = process.env.W9S_BACKEND ?? "http://127.0.0.1:8080";
const wsBackend = backend.replace(/^http/, "ws");

// No changeOrigin: the backend checks Origin (and Host) against --external-url
// http://localhost:5173, so the browser's headers must pass through untouched.
export default defineConfig({
  plugins: [solid()],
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
