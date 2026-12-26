// One project per server mode. run.sh starts the matching server before each
// project; running a project alone needs that server up (see README.md).
import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: ".",
  timeout: 180_000,
  expect: { timeout: 15_000 },
  workers: 1,
  fullyParallel: false,
  forbidOnly: true,
  retries: 0,
  reporter: [["list"]],
  outputDir: process.env.E2E_OUT ?? "test-results",
  use: {
    // E2E_BROWSER=firefox|webkit runs any mode in another engine (npx playwright install <name>).
    ...(process.env.E2E_BROWSER ? { browserName: process.env.E2E_BROWSER } : {}),
    viewport: { width: 1400, height: 820 },
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [
    { name: "dev-exec", testMatch: "dev-exec.spec.mjs" },
    { name: "dev-noexec", testMatch: ["dev-noexec.spec.mjs", "dev-diag.spec.mjs", "dev-chunks.spec.mjs", "dev-browse.spec.mjs", "dev-filter.spec.mjs", "dev-nav.spec.mjs"] },
    { name: "dev-write", testMatch: ["dev-write.spec.mjs", "dev-helm.spec.mjs", "dev-bulk.spec.mjs", "dev-rightsizing.spec.mjs", "dev-keys.spec.mjs"] },
    { name: "local", testMatch: ["local.spec.mjs", "local-diag.spec.mjs", "local-keys.spec.mjs"] },
    { name: "local-write", testMatch: "local-write.spec.mjs" },
    { name: "dev-pf", testMatch: "dev-pf.spec.mjs" },
    { name: "local-pf", testMatch: "local-pf.spec.mjs" },
    { name: "local-debug", testMatch: ["local-debug.spec.mjs", "local-terminals.spec.mjs"] },
    { name: "local-passkey", testMatch: "local-passkey.spec.mjs" },
    // Sign-in only, in WebKit (npx playwright install webkit).
    { name: "local-webkit", testMatch: "local-webkit.spec.mjs", use: { browserName: "webkit" } },
    { name: "local-backup", testMatch: "local-backup.spec.mjs" },
    { name: "dev-ai", testMatch: ["dev-ai.spec.mjs", "dev-ai-diag.spec.mjs"] },
    { name: "dev-ai-readonly", testMatch: "dev-ai-readonly.spec.mjs" },
    { name: "local-ai-console", testMatch: "local-ai-console.spec.mjs" },
    { name: "local-ai", testMatch: ["local-ai-admin.spec.mjs", "local-ai.spec.mjs", "local-ai-stats.spec.mjs"] },
    { name: "local-mm", testMatch: "local-mm.spec.mjs" },
    { name: "local-traffic", testMatch: "local-traffic.spec.mjs" },
    { name: "local-security", testMatch: "local-security.spec.mjs" },
    // k9w as an Alertmanager against Prometheus, vmalert, amtool, Grafana and Karma (opt-in: run.sh alertmanager).
    { name: "alertmanager", testMatch: "local-alertmanager.spec.mjs" },
    // Several clusters, kubeconfigs and users: needs E2E_SECOND_KUBECONFIG.
    { name: "local-authz", testMatch: "local-authz.spec.mjs" },
  ],
});
