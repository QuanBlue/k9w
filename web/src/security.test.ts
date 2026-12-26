// Unit tests for security check domain logic, API routes, rights gating, CVE URL validation,
// hostile string handling, worst-first sorting, and command/help integration.

import { afterEach, describe, expect, it, vi } from "vitest";
import { canReadSecurity, isSecurityAdmin, type Me } from "./api";
import { completions, parseCommand } from "./command";
import { commandRows } from "./helpCommands";
import { Registry } from "./resources";
import {
  acceptProblem,
  acceptSecurityFinding,
  buildSecurityRows,
  categoryLabel,
  compareFindings,
  cveUrl,
  emptySecurityText,
  buildGroupedRows,
  findingRef,
  sampleFor,
  scanProgress,
  endSecurityAcceptance,
  EXPOSURE_PUBLIC_TEXT,
  exposureDetail,
  exposureShort,
  findingRowState,
  findingsForTab,
  formatCheckedSummary,
  formatEpss,
  formatGapsBrief,
  formatObjectCell,
  formatObjectRef,
  formatRelativeAge,
  formatTimestamp,
  getClusterSecurity,
  getSecurityReport,
  MAX_ACCEPT_DAYS,
  nextSeverityFilter,
  putClusterSecurity,
  resolveObjectResource,
  routeForObjectRef,
  safeText,
  severityBadge,
  severityClass,
  severityCounts,
  severityShort,
  tabCounts,
  triggerSecurityScan,
  validCveId,
  type Finding,
  type SecurityReport,
} from "./security";

const REG = new Registry([
  { group: "", version: "v1", resource: "pods", kind: "Pod", shortNames: ["po"], namespaced: true },
  { group: "", version: "v1", resource: "services", kind: "Service", shortNames: ["svc"], namespaced: true },
  { group: "", version: "v1", resource: "secrets", kind: "Secret", shortNames: ["sec"], namespaced: true },
  { group: "", version: "v1", resource: "configmaps", kind: "ConfigMap", shortNames: ["cm"], namespaced: true },
  { group: "apps", version: "v1", resource: "deployments", kind: "Deployment", shortNames: ["deploy"], namespaced: true },
  { group: "networking.k8s.io", version: "v1", resource: "ingresses", kind: "Ingress", shortNames: ["ing"], namespaced: true },
  { group: "rbac.authorization.k8s.io", version: "v1", resource: "clusterrolebindings", kind: "ClusterRoleBinding", shortNames: ["crb"], namespaced: false },
]);

function makeFinding(over: Partial<Finding> = {}): Finding {
  return {
    id: over.id ?? "f-1",
    rule: over.rule ?? "endpoint.actuator.env",
    category: over.category ?? "endpoint",
    severity: over.severity ?? "critical",
    exposure: over.exposure ?? "public",
    confirmed: over.confirmed ?? true,
    object: over.object ?? { group: "apps", kind: "Deployment", namespace: "shop", name: "auth" },
    title: over.title ?? "Actuator /env open without login",
    firstSeen: over.firstSeen ?? "2026-12-26T00:00:00Z",
    lastSeen: over.lastSeen ?? "2026-12-26T01:00:00Z",
    ...over,
  };
}

function makeReport(over: Partial<SecurityReport> = {}): SecurityReport {
  return {
    state: "ok",
    started: "2026-12-26T01:00:00Z",
    finished: "2026-12-26T01:01:00Z",
    next: "2026-12-27T01:00:00Z",
    findings: [],
    resolved: [],
    gaps: [],
    checked: { workloads: 10, services: 6, routes: 4, probes: 20, images: 5 },
    advice: {},
    canScan: true,
    ...over,
  };
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe("rights and command gating", () => {
  const baseMe = (over: Partial<Me> = {}): Me => ({
    username: "user1",
    groups: [],
    features: { readOnly: true, exec: false, secretReveal: false, portForward: false, security: true },
    csrfToken: "tok",
    mode: "local",
    clusterId: "prod",
    ...over,
  });

  it("allows super-admin and cluster admin of the selected cluster when features.security is true", () => {
    expect(canReadSecurity(baseMe({ superAdmin: true, groups: ["k9w:super-admin"] }))).toBe(true);
    expect(canReadSecurity(baseMe({ adminClusters: ["prod"] }))).toBe(true);
    expect(canReadSecurity(baseMe({ access: { role: "cluster-admin", all: true, namespaces: [] } }))).toBe(true);
    expect(canReadSecurity(baseMe({ mode: "dev" }))).toBe(true);
  });

  it("denies viewers, editors, namespace admins, cluster admins of other clusters, and disabled feature", () => {
    expect(canReadSecurity(baseMe({ access: { role: "viewer", all: true, namespaces: [] } }))).toBe(false);
    expect(canReadSecurity(baseMe({ access: { role: "editor", all: true, namespaces: [] } }))).toBe(false);
    expect(canReadSecurity(baseMe({ access: { role: "admin", all: false, namespaces: ["shop"] } }))).toBe(false);
    expect(canReadSecurity(baseMe({ adminClusters: ["staging"], clusterId: "prod" }))).toBe(false);
    expect(canReadSecurity(baseMe({ superAdmin: true, features: { readOnly: true, exec: false, secretReveal: false, portForward: false, security: false } }))).toBe(false);
    expect(isSecurityAdmin(baseMe({ adminClusters: ["staging"], clusterId: "prod" }))).toBe(false);
  });

  it("parses and completes :security only when enabled, and keeps :sec mapped to Secrets", () => {
    expect(parseCommand("sec", REG, { security: true })).toMatchObject({ kind: "resource", res: { resource: "secrets" } });
    expect(parseCommand("security", REG, { security: true })).toEqual({ kind: "security" });
    expect(parseCommand("security extra", REG, { security: true })).toEqual({ kind: "error", message: "usage: :security" });
    expect(parseCommand("security", REG, { security: false })).toMatchObject({ kind: "error" });
    expect(completions("secur", REG, [], { security: true })).toContain("security");
    expect(completions("secur", REG, [], { security: false })).not.toContain("security");
    expect(commandRows({ security: true }).flat().join(" ")).toContain(":security");
    expect(commandRows({ security: false }).flat().join(" ")).not.toContain(":security");
  });
});

describe("CVE link validation and safe text", () => {
  it("validates strict CVE ID format and rejects hostile values", () => {
    expect(validCveId("CVE-2025-1234")).toBe(true);
    expect(validCveId("CVE-2026-123456")).toBe(true);
    expect(cveUrl("CVE-2025-12345")).toBe("https://nvd.nist.gov/vuln/detail/CVE-2025-12345");

    for (const bad of [
      "CVE-2025-123",
      "GHSA-69fq-xp46-6x23",
      "javascript:alert(1)",
      "CVE-2025-1234/../../evil",
      "CVE-2025-1234?x=1",
      "CVE-2025-1234#frag",
      "<script>alert(1)</script>",
      "CVE-2025-1234 ",
      "cve-2025-1234",
      "",
    ]) {
      expect(validCveId(bad), bad).toBe(false);
      expect(cveUrl(bad), bad).toBeNull();
    }
  });

  it("exposes bidi and invisible characters without interpreting HTML", () => {
    const hostile = "<img src=x onerror=alert(1)>\u202e\u200b";
    const out = safeText(hostile);
    expect(out).toContain("<img src=x onerror=alert(1)>");
    expect(out).toContain("‹U+202E›");
    expect(out).toContain("‹U+200B›");
    expect(safeText(null)).toBe("");
    expect(safeText(undefined)).toBe("");
  });
});

describe("formatting, sorting, counts, tabs, and empty wording", () => {
  it("gives non-colour symbols for every severity and accurate exposure wording", () => {
    expect(severityBadge("critical")).toBe("[!] CRIT");
    expect(severityBadge("high")).toBe("[^] HIGH");
    expect(severityBadge("medium")).toBe("[-] MED");
    expect(severityBadge("low")).toBe("[.] LOW");
    expect(severityBadge("other")).toBe("OTHER");
    expect(severityShort("critical")).toBe("CRIT");
    expect(severityShort("high")).toBe("HIGH");
    expect(severityShort("medium")).toBe("MED");
    expect(severityShort("low")).toBe("LOW");
    expect(severityShort("")).toBe("-");
    expect(severityClass("critical")).toBe("sec-sev-critical");
    expect(severityClass("high")).toBe("sec-sev-high");
    expect(severityClass("medium")).toBe("sec-sev-medium");
    expect(severityClass("low")).toBe("sec-sev-low");
    expect(severityClass("unknown")).toBe("sec-sev-low");

    expect(exposureDetail("public")).toBe(EXPOSURE_PUBLIC_TEXT);
    expect(exposureDetail("public")).toBe("Public by configuration, not tested from outside");
    expect(exposureDetail("possible")).toContain("not tested from outside");
    expect(exposureDetail("cluster")).toContain("not tested from outside");
    expect(exposureDetail("")).toBe("No network exposure");
    expect(exposureShort("public")).toBe("Public (config)");
    expect(exposureShort("possible")).toBe("Possible (config)");
    expect(exposureShort("cluster")).toBe("Cluster");
    expect(exposureShort("")).toBe("-");
    expect(categoryLabel("endpoint")).toBe("Endpoints");
    expect(categoryLabel("image")).toBe("Images");
    expect(categoryLabel("config")).toBe("Settings");
    expect(categoryLabel("access")).toBe("Access");
    expect(categoryLabel("custom")).toBe("custom");
  });

  it("sorts findings worst first and excludes accepted findings from active counts", () => {
    const crit = makeFinding({ id: "a", severity: "critical", confirmed: true, exposure: "public" });
    const highUnconf = makeFinding({ id: "b", severity: "high", confirmed: false, exposure: "public" });
    const highConf = makeFinding({ id: "c", severity: "high", confirmed: true, exposure: "cluster" });
    const med = makeFinding({ id: "d", severity: "medium", category: "config", exposure: "" });
    const accepted = makeFinding({
      id: "e",
      severity: "critical",
      category: "endpoint",
      accepted: { by: "admin", at: "2026-12-26T00:00:00Z", until: "2027-01-25T00:00:00Z", reason: "behind external proxy" },
    });
    const resolved = makeFinding({ id: "r1", severity: "critical", category: "endpoint" });

    const report = makeReport({ findings: [med, highUnconf, accepted, highConf, crit], resolved: [resolved] });
    expect(severityCounts(report.findings)).toEqual({ critical: 1, high: 2, medium: 1, low: 0 });
    expect(tabCounts(report)).toEqual({ all: 4, endpoint: 3, image: 0, config: 1, access: 0, accepted: 1, resolved: 1 });

    const all = findingsForTab(report, "all");
    expect(all.map((f) => f.id)).toEqual(["a", "c", "b", "d"]);
    expect(findingsForTab(report, "all", "high").map((f) => f.id)).toEqual(["c", "b"]);
    expect(findingsForTab(report, "accepted").map((f) => f.id)).toEqual(["e"]);
    expect(findingsForTab(report, "resolved").map((f) => f.id)).toEqual(["r1"]);
    expect(findingsForTab(report, "config").map((f) => f.id)).toEqual(["d"]);
    expect(findingsForTab(null, "all")).toEqual([]);

    const rows = buildSecurityRows(all, Date.parse("2026-12-26T02:00:00Z"));
    expect(rows[0]!.cells[0]).toBe("[!] CRIT");
    expect(rows[0]!.cells[3]).toBe("Public (config)");
    expect(rows[0]!.cells[4]).toBe("2h");
    expect(findingRowState(crit)).toBe("st-err");
    expect(findingRowState(highConf)).toBeUndefined(); // only a critical row is coloured
    expect(findingRowState(accepted)).toBeUndefined();
    expect(findingRowState(makeFinding({ severity: "low" }))).toBeUndefined();

    // Tie-breaking in compareFindings
    expect(compareFindings(makeFinding({ id: "x", firstSeen: "2026-12-26T02:00:00Z" }), makeFinding({ id: "y", firstSeen: "2026-12-26T01:00:00Z" }))).toBeLessThan(0);
    expect(compareFindings(makeFinding({ id: "x", title: "A" }), makeFinding({ id: "y", title: "B" }))).toBeLessThan(0);
    expect(compareFindings(makeFinding({ id: "a", title: "Same" }), makeFinding({ id: "b", title: "Same" }))).toBeLessThan(0);
  });

  it("never claims an empty result is secure and states what was checked and not checked", () => {
    const rep = makeReport({
      gaps: [{ category: "image", code: "no_scanner", text: "No image scanner configured" }],
      checked: { workloads: 8, services: 4, routes: 2, probes: 12, images: 0 },
    });
    const empty = emptySecurityText(rep, "all", "");
    expect(empty.text).toContain("does not mean the cluster is secure");
    expect(empty.hint).toContain("8 workloads");
    expect(empty.hint).toContain("No image scanner configured");

    const never = emptySecurityText(makeReport({ state: "never", canScan: true }), "all", "");
    expect(never.text).toContain("No security scan has run yet");
    expect(never.hint).toContain("Scan");

    const neverRo = emptySecurityText(makeReport({ state: "never", canScan: false }), "all", "");
    expect(neverRo.hint).toContain("super-admin");

    expect(emptySecurityText(rep, "accepted", "").text).toBe("No accepted risks");
    expect(emptySecurityText(rep, "resolved", "").text).toContain("No findings resolved");
    expect(emptySecurityText(rep, "all", "critical").text).toContain("No critical findings");

    expect(formatCheckedSummary(undefined)).toBe("nothing checked yet");
    expect(formatCheckedSummary({})).toBe("nothing checked yet");
    expect(formatGapsBrief([])).toContain("does not test from outside");
    expect(formatGapsBrief([
      { category: "image", code: "a", text: "gap1" },
      { category: "endpoint", code: "b", text: "gap2" },
      { category: "config", code: "c", text: "gap3" },
      { category: "access", code: "d", text: "gap4" },
    ])).toContain("+1 more");
  });

  it("formats EPSS, timestamps, ages, object refs, and resolves routes", () => {
    expect(formatEpss(0.724)).toBe("72.4%");
    expect(formatEpss(null)).toBe("-");
    expect(formatEpss(undefined)).toBe("-");
    expect(formatTimestamp(undefined)).toBe("-");
    expect(formatTimestamp("not-a-date")).toBe("not-a-date");
    expect(formatTimestamp("2026-12-26T01:02:00Z")).toMatch(/2026/);
    expect(formatRelativeAge(undefined)).toBe("-");
    expect(formatRelativeAge("bad")).toBe("bad");
    const base = Date.parse("2026-12-26T10:00:00Z");
    expect(formatRelativeAge("2026-12-26T09:59:30Z", base)).toBe("30s");
    expect(formatRelativeAge("2026-12-26T09:50:00Z", base)).toBe("10m");
    expect(formatRelativeAge("2026-12-26T05:00:00Z", base)).toBe("5h");
    expect(formatRelativeAge("2026-12-20T10:00:00Z", base)).toBe("6d");

    expect(formatObjectRef({ kind: "Deployment", namespace: "shop", name: "auth" })).toBe("Deployment shop/auth");
    expect(formatObjectRef({ kind: "ClusterRoleBinding", name: "admin-bind" })).toBe("ClusterRoleBinding admin-bind");
    expect(formatObjectCell({ kind: "Deployment", namespace: "shop", name: "auth" }, "app")).toBe("Deployment shop/auth (app)");

    expect(resolveObjectResource({ group: "apps", kind: "Deployment", namespace: "shop", name: "auth" }, REG)?.urlName).toBe("deployments");
    expect(resolveObjectResource({ kind: "Secret", namespace: "shop", name: "auth-env" }, REG)?.urlName).toBe("secrets");
    expect(resolveObjectResource({ kind: "", name: "x" }, REG)).toBeUndefined();

    expect(routeForObjectRef({ group: "apps", kind: "Deployment", namespace: "shop", name: "auth" }, REG, "edit")).toEqual({
      ns: "shop",
      resource: "deployments",
      name: "auth",
      view: "edit",
    });
    expect(routeForObjectRef({ group: "rbac.authorization.k8s.io", kind: "ClusterRoleBinding", name: "crb1" }, REG, "describe")).toEqual({
      ns: "_",
      resource: "clusterrolebindings",
      name: "crb1",
      view: "describe",
    });
    expect(routeForObjectRef({ kind: "UnknownKind", name: "x" }, REG)).toBeNull();
    expect(routeForObjectRef({ kind: "Pod", name: "" }, REG)).toBeNull();

    expect(nextSeverityFilter("")).toBe("critical");
    expect(nextSeverityFilter("critical")).toBe("high");
    expect(nextSeverityFilter("low")).toBe("");
  });

  it("validates acceptance dialog inputs (reason and 1..180 days)", () => {
    expect(acceptProblem("", "30")).toContain("reason");
    expect(acceptProblem("x".repeat(501), "30")).toContain("500");
    expect(acceptProblem("ok", "0")).toContain("1");
    expect(acceptProblem("ok", String(MAX_ACCEPT_DAYS + 1))).toContain("180");
    expect(acceptProblem("ok", "12.5")).toContain("whole number");
    expect(acceptProblem("blocked externally", "180")).toBe("");
    expect(acceptProblem("temporary", "1")).toBe("");
  });
});

describe("API functions", () => {
  it("calls the contract routes", async () => {
    const calls: { url: string; method: string; body?: unknown }[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        calls.push({
          url: String(url),
          method: init?.method ?? "GET",
          body: init?.body ? JSON.parse(String(init.body)) : undefined,
        });
        return new Response(JSON.stringify({ ok: true, enabled: true, state: "ok", findings: [], gaps: [], checked: {}, advice: {}, canScan: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }),
    );

    await getSecurityReport();
    await triggerSecurityScan();
    await acceptSecurityFinding("id/1", { reason: "behind proxy", days: 30 });
    await endSecurityAcceptance("id/1");
    await getClusterSecurity("prod");
    await putClusterSecurity("prod", { enabled: true });

    expect(calls[0]).toEqual({ url: "/api/security", method: "GET", body: undefined });
    expect(calls[1]).toEqual({ url: "/api/security/scan", method: "POST", body: undefined });
    expect(calls[2]).toEqual({ url: "/api/security/accepted/id%2F1", method: "PUT", body: { reason: "behind proxy", days: 30 } });
    expect(calls[3]).toEqual({ url: "/api/security/accepted/id%2F1", method: "DELETE", body: undefined });
    expect(calls[4]).toEqual({ url: "/api/admin/clusters/prod/security", method: "GET", body: undefined });
    expect(calls[5]).toEqual({ url: "/api/admin/clusters/prod/security", method: "PUT", body: { enabled: true } });
  });
});

describe("scanProgress", () => {
  const at = Date.parse("2026-12-26T09:00:00Z");
  const running = (o: object) => ({ state: "running", started: "2026-12-26T09:00:00Z", findings: [], gaps: [], checked: {}, advice: {}, canScan: false, ...o });

  it("places the phase and the endpoints of it on the bar", () => {
    expect(scanProgress(running({}), at)).toEqual({ percent: 1, step: -1, label: "Starting…", time: "0s elapsed" });
    expect(scanProgress(running({ progress: { phase: "settings" }, took: 80 }), at + 65_000)).toEqual({ percent: 20, step: 1, label: "Step 2/4 · Settings and rights", time: "1m 05s elapsed · last scan took 1m 20s" });
    expect(scanProgress(running({ progress: { phase: "endpoints", done: 5, total: 10 } }), at)).toMatchObject({ percent: 61, label: "Step 3/4 · Endpoints 5/10" });
  });

  it("is what the empty table says while the scan runs", () => {
    expect(emptySecurityText(running({}), "all", "").text).toBe("Scanning the cluster…");
  });
});

describe("buildGroupedRows", () => {
  const f = (id: string, name: string, o: object = {}) => ({ id, rule: "r", category: "config" as const, severity: "medium" as const, title: "Runs as root", confirmed: true, object: { kind: "Deployment", namespace: "shop", name }, firstSeen: "2026-12-26T00:00:00Z", lastSeen: "2026-12-26T00:00:00Z", ...o });

  it("makes one row of the same problem, with the worst exposure, and leaves a single one alone", () => {
    const rows = buildGroupedRows([f("a", "web"), f("b", "cart", { exposure: "public" }), f("c", "db"), f("d", "mq"), f("e", "x", { title: "Other" })]);
    expect(rows.map((r) => r.uid)).toEqual(["g:medium:Runs as root", "e"]);
    expect(rows[0]!.cells[2]).toBe("4 findings · shop/web, shop/cart, shop/db, …");
    expect(rows[0]!.cells[3]).toBe("Public (config)");
    expect(rows[0]!.cells[1]).toBe("▸ Runs as root");
    expect(rows[1]!.cells[1]).toBe("  Other");

    const open = buildGroupedRows([f("a", "web"), f("b", "cart", { container: "app" })], new Set(["g:medium:Runs as root"]));
    expect(open.map((r) => [r.uid, r.parent, r.cells[1]])).toEqual([
      ["g:medium:Runs as root", undefined, "▾ Runs as root"],
      ["a", "g:medium:Runs as root", "    ├─ web"],
      ["b", "g:medium:Runs as root", "    └─ cart (app)"],
    ]);
  });
});

describe("a finding outside its row", () => {
  const f = (publicPath: string) => ({ id: "0123456789ab", rule: "openapi", category: "endpoint" as const, severity: "critical" as const, title: "API documentation", confirmed: true, object: { kind: "Deployment", namespace: "shop", name: "cms" }, endpoint: { service: "cms", port: 80, path: "/v3/api-docs", publicPath, status: 200, fingerprint: "openapi" }, firstSeen: "", lastSeen: "" });

  it("names it in a question, and puts its own path in the sample when that is safe", () => {
    expect(findingRef(f("/cms/v3/api-docs"))).toBe("CRIT API documentation · Deployment shop/cms · #01234567");
    expect(sampleFor("location ^~ <public path> {}", f("/cms/v3/api-docs"))).toBe("location ^~ /cms/v3/api-docs {}");
    expect(sampleFor("location ^~ <public path> {}", f("/a { return 200; }"))).toBe("location ^~ <public path> {}");
  });
});
