// Tests for :security (SecurityView, SecurityDetail, SecurityAcceptDialog):
// acceptance-case fixtures, hostile strings, CVE link validation, rights (canScan),
// step-up scan/accept/end, assistant {findingId}, tabs, severity filter, empty coverage notice.

import { ExportJobHost } from "../securityExportJob";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, type Me } from "../api";
import type { Binding } from "../keys";
import { Registry } from "../resources";
import type { SecurityReport } from "../security";
import { createComponent, createNode, findAll, insert, render, textOf } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import SecurityView from "./SecurityView";

const h = vi.hoisted(() => ({
  report: null as SecurityReport | null,
  reportErr: null as Error | null,
  scanResult: null as SecurityReport | null,
  scanErr: null as Error | null,
  acceptErr: null as Error | null,
  endErr: null as Error | null,
  selected: undefined as { uid: string } | undefined,
  frame: null as any,
  viewHandle: null as ViewHandle | null,
  tableKeys: vi.fn(() => false),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
  getSecurityReport: vi.fn(),
  triggerSecurityScan: vi.fn(),
  acceptSecurityFinding: vi.fn(),
  endSecurityAcceptance: vi.fn(),
  askFinding: vi.fn(),
  getAiInfo: vi.fn(),
  analyze: vi.fn(),
  download: vi.fn(),
  clipboardWrite: vi.fn(async () => {}),
}));

vi.mock("../security", async (orig) => {
  const real = await orig<typeof import("../security")>();
  return {
    ...real,
    getSecurityReport: (...a: unknown[]) => h.getSecurityReport(...a),
    triggerSecurityScan: (...a: unknown[]) => h.triggerSecurityScan(...a),
    acceptSecurityFinding: (...a: unknown[]) => h.acceptSecurityFinding(...a),
    endSecurityAcceptance: (...a: unknown[]) => h.endSecurityAcceptance(...a),
  };
});

vi.mock("../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

vi.mock("../download", () => ({
  downloadBytes: (name: string, mime: string, bytes: Uint8Array) => h.download(name, mime, bytes),
}));

vi.mock("../ai/api", () => ({ getAiInfo: (...args: unknown[]) => h.getAiInfo(...args) }));
vi.mock("../securityReportAnalysis", () => ({ analyzeSecurityReport: (...args: unknown[]) => h.analyze(...args) }));

vi.mock("../table/model", async (orig) => {
  const real = await orig<typeof import("../table/model")>();
  return {
    createTableModel: () => Object.assign(real.createTableModel(), { selectedRow: () => h.selected }),
  };
});

vi.mock("./TableView", () => ({
  focusGrid: () => {},
  tableKeys: (...a: unknown[]) => (h.tableKeys as any)(...a),
  TableFrame: (props: any) => {
    h.frame = props;
    const el = createNode("table-frame");
    insert(el, () => props.bar);
    const em = createNode("div");
    insert(em, () => {
      const e = props.empty;
      return e ? `${e.text} | ${e.hint}` : "";
    });
    em.props["data-empty-wrap"] = true;
    em.parent = el;
    el.kids.push(em);
    return el;
  },
}));

const REG = new Registry([
  { group: "", version: "v1", resource: "services", kind: "Service", shortNames: ["svc"], namespaced: true },
  { group: "", version: "v1", resource: "secrets", kind: "Secret", shortNames: ["sec"], namespaced: true },
  { group: "", version: "v1", resource: "configmaps", kind: "ConfigMap", shortNames: ["cm"], namespaced: true },
  { group: "apps", version: "v1", resource: "deployments", kind: "Deployment", shortNames: ["deploy"], namespaced: true },
  { group: "networking.k8s.io", version: "v1", resource: "ingresses", kind: "Ingress", shortNames: ["ing"], namespaced: true },
  { group: "rbac.authorization.k8s.io", version: "v1", resource: "clusterrolebindings", kind: "ClusterRoleBinding", shortNames: ["crb"], namespaced: false },
]);

const FIXTURE_REPORT: SecurityReport = {
  state: "ok",
  started: "2026-12-26T02:00:00Z",
  finished: "2026-12-26T02:01:00Z",
  next: "2026-12-27T02:00:00Z",
  canScan: true,
  truncated: 2,
  checked: { workloads: 12, services: 8, routes: 4, probes: 24, images: 5 },
  gaps: [
    { category: "image", code: "trivy_missing", text: "Images without Trivy report were not scanned", count: 2 },
    { category: "endpoint", code: "gateway_expr", text: "Gateway route predicate not understood", object: { kind: "ConfigMap", namespace: "shop", name: "gateway-routes" } },
  ],
  findings: [
    {
      id: "f-actuator",
      rule: "endpoint.actuator.env",
      category: "endpoint",
      severity: "critical",
      exposure: "public",
      confirmed: true,
      object: { group: "apps", kind: "Deployment", namespace: "shop", name: "auth" },
      container: "auth",
      title: "Spring Boot Actuator /env open without login",
      evidence: ["GET /uaa/actuator/env returned 200 (spring-actuator-env)"],
      endpoint: {
        service: "auth",
        port: 8080,
        path: "/uaa/actuator/env",
        publicPath: "/uaa/actuator/env",
        status: 200,
        fingerprint: "spring-actuator-env",
        via: [
          { kind: "Service", namespace: "shop", name: "gateway-nodeport" },
          { group: "apps", kind: "Deployment", namespace: "shop", name: "gateway" },
          { kind: "Service", namespace: "shop", name: "auth" },
        ],
      },
      rotate: [
        { kind: "Secret", namespace: "shop", name: "auth-db-creds" },
        { kind: "ConfigMap", namespace: "shop", name: "auth-config" },
      ],
      firstSeen: "2026-12-25T10:00:00Z",
      lastSeen: "2026-12-26T02:01:00Z",
    },
    {
      id: "f-image",
      rule: "image.cve",
      category: "image",
      severity: "high",
      exposure: "public",
      confirmed: true,
      object: { group: "apps", kind: "Deployment", namespace: "shop", name: "gateway" },
      title: "Known exploited CVE in gateway image",
      image: {
        ref: "ghcr.io/example/gateway:1.2.0",
        digest: "sha256:abcdef",
        source: "trivy-operator",
        scanned: "2026-12-26T01:30:00Z",
        counts: { critical: 1, high: 1 },
        fixable: 1,
        cves: [
          { id: "CVE-2025-12345", package: "openssl", installed: "3.0.1", fixed: "3.0.15", severity: "critical", cvss: 9.8, epss: 0.873, kev: true },
          { id: "javascript:alert(1)", package: "evilpkg", installed: "1.0", severity: "high", epss: null, kev: false },
        ],
        usedBy: [{ group: "apps", kind: "Deployment", namespace: "shop", name: "gateway" }],
      },
      firstSeen: "2026-12-24T10:00:00Z",
      lastSeen: "2026-12-26T02:01:00Z",
    },
    {
      id: "f-accepted",
      rule: "config.root",
      category: "config",
      severity: "medium",
      exposure: "cluster",
      confirmed: false,
      object: { group: "apps", kind: "Deployment", namespace: "shop", name: "legacy" },
      title: "Container runs as root",
      firstSeen: "2026-12-20T10:00:00Z",
      lastSeen: "2026-12-26T02:01:00Z",
      accepted: { by: "alice", at: "2026-12-21T00:00:00Z", until: "2027-01-20T00:00:00Z", reason: "Legacy base image" },
    },
  ],
  resolved: [
    {
      id: "f-resolved",
      rule: "endpoint.swagger",
      category: "endpoint",
      severity: "medium",
      exposure: "public",
      confirmed: true,
      object: { group: "apps", kind: "Deployment", namespace: "shop", name: "shop-api" },
      title: "Swagger UI open",
      firstSeen: "2026-12-20T10:00:00Z",
      lastSeen: "2026-12-25T02:00:00Z",
    },
  ],
  advice: {
    "endpoint.actuator.env": {
      rule: "endpoint.actuator.env",
      risk: "Exposes environment properties and system configuration to anyone reaching the path.",
      fix: "Disable the env actuator endpoint or restrict management port to localhost.",
      sample: "management:\n  endpoints:\n    web:\n      exposure:\n        include: health",
      verify: "Re-run :security and confirm /uaa/actuator/env returns 404.",
    },
  },
};

function makeEnv(over: Partial<Me> = {}): { env: Env; flashes: [string, string | undefined][]; navs: unknown[] } {
  const flashes: [string, string | undefined][] = [];
  const navs: unknown[] = [];
  const me: Me = {
    username: "alice",
    groups: ["k9w:super-admin"],
    features: { readOnly: false, exec: false, secretReveal: false, portForward: false, security: true, ai: true },
    ai: { enabled: true, configured: true },
    csrfToken: "tok",
    mode: "local",
    superAdmin: true,
    clusterId: "prod",
    ...over,
  };
  const env = {
    reg: REG,
    me,
    router: {
      navigate: (r: unknown, opts: unknown) => navs.push([r, opts]),
      route: () => ({ ns: "_", resource: "security" }),
    },
    flash: (t: string, level?: string) => flashes.push([t, level]),
    back: vi.fn(),
    askFinding: h.askFinding,
    setView: (v: ViewHandle | null) => {
      h.viewHandle = v;
    },
  } as unknown as Env;
  return { env, flashes, navs };
}

async function flush() {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

function mount(meOver: Partial<Me> = {}) {
  const ctx = makeEnv(meOver);
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: ctx.env,
        get children() {
          return [createComponent(SecurityView as any, {}), createComponent(ExportJobHost as any, {})];
        },
      }),
    root,
  );
  return { root, dispose, ...ctx };
}

beforeEach(() => {
  h.report = structuredClone(FIXTURE_REPORT);
  h.reportErr = null;
  h.scanResult = null;
  h.scanErr = null;
  h.acceptErr = null;
  h.endErr = null;
  h.selected = undefined;
  h.frame = null;
  h.viewHandle = null;
  h.tableKeys.mockReset().mockReturnValue(false);
  h.withStepUp.mockReset().mockImplementation((fn: () => Promise<unknown>) => fn());
  h.askFinding.mockReset();
  h.download.mockReset();
  h.getAiInfo.mockReset().mockResolvedValue({ models: [{ ref: "example/model" }] });
  h.analyze.mockReset();
  h.clipboardWrite.mockReset().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText: h.clipboardWrite } });
  vi.stubGlobal("document", {
    activeElement: null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    getElementById: vi.fn(() => null),
    querySelector: vi.fn(() => null),
  });

  h.getSecurityReport.mockReset().mockImplementation(async () => {
    if (h.reportErr) throw h.reportErr;
    return structuredClone(h.report);
  });
  h.triggerSecurityScan.mockReset().mockImplementation(async () => {
    if (h.scanErr) throw h.scanErr;
    return h.scanResult ?? { ...structuredClone(h.report!), state: "running" };
  });
  h.acceptSecurityFinding.mockReset().mockImplementation(async () => {
    if (h.acceptErr) throw h.acceptErr;
    return { ok: true };
  });
  h.endSecurityAcceptance.mockReset().mockImplementation(async () => {
    if (h.endErr) throw h.endErr;
    return { ok: true };
  });
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("SecurityView", () => {
  it("disables export before the first scan", async () => {
    h.report = { ...FIXTURE_REPORT, state: "never" };
    const m = mount();
    const button = findAll(m.root, "button").find((b) => textOf(b).includes("Export"))!;
    expect(button.props.disabled).toBe(true);
    await flush();
    expect(button.props.disabled).toBe(true);
    expect(h.viewHandle?.hidden).toContain("secExport");
    m.dispose();
  });

  it("exports the loaded snapshot from a filtered tab and closes the picker on Escape or backdrop click", async () => {
    const m = mount({ cluster: "Test lab" });
    await flush();
    const button = findAll(m.root, "button").find((b) => textOf(b).includes("Export"))!;
    expect(button.props.disabled).toBe(false);
    const key = (action: string, value = "") => h.viewHandle?.act({ action } as Binding, { key: value } as KeyboardEvent);
    key("secTab", "]");
    key("secSeverity");
    key("secExport");
    expect(textOf(m.root)).toContain("Export security report");
    const onKey = vi.mocked(document.addEventListener).mock.calls.findLast(([event]) => event === "keydown")![1] as EventListener;
    onKey({ key: "Escape", preventDefault: vi.fn() } as unknown as KeyboardEvent);
    expect(textOf(m.root)).not.toContain("Export security report");

    button.props.onClick();
    const backdrop = findAll(m.root, "div").find((d) => "data-menu" in d.props)!;
    backdrop.props.onMouseDown({ target: backdrop, currentTarget: backdrop, preventDefault: vi.fn() });
    expect(textOf(m.root)).not.toContain("Export security report");

    button.props.onClick();
    const html = findAll(m.root, "div").find((d) => d.props.role === "option" && textOf(d).includes("HTML"))!;
    html.props.onClick();
    await vi.dynamicImportSettled();
    expect(h.getSecurityReport).toHaveBeenCalledTimes(1);
    expect(h.download).toHaveBeenCalledExactlyOnceWith(expect.stringMatching(/^k9w-security-Test-lab-.*\.html$/), "text/html;charset=utf-8", expect.any(Uint8Array));
    const content = new TextDecoder().decode(h.download.mock.calls[0]![2]);
    for (const finding of [...FIXTURE_REPORT.findings, ...FIXTURE_REPORT.resolved!]) {
      expect(content).toContain(finding.title);
    }
    expect(content).toContain("Test lab");
    expect(content).toContain("alice");
    expect(content).not.toContain("AI-generated");
    expect(h.analyze).not.toHaveBeenCalled();
    expect(m.flashes).toContainEqual([expect.stringMatching(/^Exported .*\.html$/), "ok"]);
    m.dispose();
  });

  it("disables the analysis option with a reason when there is no usable model", async () => {
    h.getAiInfo.mockResolvedValue({ models: [{ unavailable: true }] });
    const m = mount();
    await flush();
    findAll(m.root, "button").find((b) => textOf(b).includes("Export"))!.props.onClick();
    await flush();
    expect(findAll(m.root, "input").find((field) => field.props.type === "checkbox")?.props.disabled).toBe(true);
    expect(textOf(m.root)).toContain("No assistant model is available on this cluster.");
    m.dispose();
  });

  it("shows live progress and cancels analysis before downloading", async () => {
    h.analyze.mockImplementation((_report: SecurityReport, signal: AbortSignal, progress: (done: number, total: number) => void) => {
      progress(1, 3);
      return new Promise((_resolve, reject) => {
        signal.addEventListener("abort", () => reject(signal.reason), { once: true });
      });
    });
    const m = mount();
    await flush();
    findAll(m.root, "button").find((b) => textOf(b).includes("Export"))!.props.onClick();
    await flush();
    const option = findAll(m.root, "input").find((field) => field.props.type === "checkbox")!;
    expect(option.props.disabled).toBe(false);
    option.props.onChange({ currentTarget: { checked: true } });
    findAll(m.root, "div").find((d) => d.props.role === "option" && textOf(d).includes("Word"))!.props.onClick();
    await vi.waitFor(() => expect(textOf(m.root)).toContain("1 of 3 problems processed"));
    const press = async (name: string) => {
      findAll(m.root, "button").find((b) => textOf(b) === name)!.props.onClick();
      await flush();
    };
    // In the background it keeps running behind a chip, which opens it again.
    await press("Run in background");
    expect(textOf(m.root)).not.toContain("Analyzing the security report");
    findAll(m.root, "button").find((b) => textOf(b).includes("AI report 1/3"))!.props.onClick();
    await flush();
    // Cancel asks first; only Stop ends the analysis.
    await press("Cancel");
    expect(textOf(m.root)).toContain("Stop the analysis?");
    expect(h.analyze.mock.calls[0]![1].aborted).toBe(false);
    await press("Keep waiting");
    await press("Cancel");
    await press("Stop analysis");
    expect(h.analyze.mock.calls[0]![1].aborted).toBe(true);
    expect(textOf(m.root)).not.toContain("Analyzing the security report");
    expect(h.download).not.toHaveBeenCalled();
    expect(m.flashes).toContainEqual(["Security report export canceled", "info"]);
    m.dispose();
  });

  it("renders header scan state, severity counts, gaps notice, tabs, and triggers scan with step-up when canScan", async () => {
    const m = mount();
    await flush();

    const txt = textOf(m.root);
    expect(txt).toContain("Last scan");
    expect(txt).toContain("Next scan");
    expect(txt).toContain("Checked: 12 workloads, 8 services, 4 routes, 24 probes, 5 images");
    expect(txt).toContain("[!] CRIT");
    expect(txt).toContain("[^] HIGH");
    expect(txt).toContain("Not checked (2 gaps)");
    expect(findAll(m.root, "li")).toHaveLength(0); // folded to one line
    expect(txt).toContain("Truncated: 2");
    expect(txt).toContain("All (2)");
    expect(txt).toContain("Endpoints (1)");
    expect(txt).toContain("Images (1)");
    expect(txt).toContain("Accepted (1)");
    expect(txt).toContain("Resolved (1)");

    // Click Scan button
    const scanBtn = findAll(m.root, "button").find((b) => "data-sec-scan" in b.props)!;
    expect(scanBtn).toBeDefined();
    scanBtn.props.onClick();
    await flush();
    expect(h.withStepUp).toHaveBeenCalledTimes(1);
    expect(h.triggerSecurityScan).toHaveBeenCalledTimes(1);
    expect(m.flashes.some(([t]) => t.includes("security scan started"))).toBe(true);

    m.dispose();
  });

  it("hides scan and accept controls when canScan is false (cluster admin rights)", async () => {
    h.report!.canScan = false;
    const m = mount({ superAdmin: false, groups: [], adminClusters: ["prod"] });
    await flush();

    const scanBtn = findAll(m.root, "button").find((b) => "data-sec-scan" in b.props);
    expect(scanBtn).toBeUndefined();
    expect(h.viewHandle?.hidden).toContain("secScan");
    expect(h.viewHandle?.hidden).toContain("secAccept");

    // Keyboard s and x are refused
    h.selected = { uid: "f-actuator" };
    h.viewHandle?.act({ action: "secScan" } as Binding, {} as KeyboardEvent);
    h.viewHandle?.act({ action: "secAccept" } as Binding, {} as KeyboardEvent);
    expect(h.triggerSecurityScan).not.toHaveBeenCalled();
    expect(m.flashes.some(([t]) => t.includes("only a super-admin"))).toBe(true);

    // Detail modal hides Accept risk and End acceptance buttons
    h.viewHandle?.act({ action: "select" } as Binding, {} as KeyboardEvent);
    await flush();
    const detailBtns = findAll(m.root, "button").map((b) => textOf(b));
    expect(detailBtns.join(" ")).not.toContain("Accept risk");
    expect(detailBtns.join(" ")).not.toContain("End acceptance");

    m.dispose();
  });

  it("updates the next scan on refresh and keeps manual Scan when automatic scans are off", async () => {
    const m = mount();
    await flush();
    const next = () => findAll(m.root, "span").find((s) => "data-sec-next" in s.props);
    const refresh = findAll(m.root, "button").find((b) => textOf(b).includes("Refresh"))!;
    const first = textOf(next()!);
    h.report = { ...h.report!, next: "2026-12-31T02:00:00Z" };
    refresh.props.onClick();
    await flush();
    expect(textOf(next()!)).not.toBe(first);
    h.report = { ...h.report, next: undefined };
    refresh.props.onClick();
    await flush();
    expect(next()).toBeUndefined();
    expect(findAll(m.root, "button").find((b) => "data-sec-scan" in b.props)?.props.disabled).toBe(false);
    m.dispose();
  });

  it("opens detail panel with risk, evidence, Via chain, paths, Rotate these, copyable sample, open/edit, and assistant", async () => {
    const m = mount();
    await flush();

    h.selected = { uid: "f-actuator" };
    h.viewHandle?.act({ action: "describe" } as Binding, {} as KeyboardEvent);
    await flush();

    const txt = textOf(m.root);
    expect(txt).toContain("Public by configuration, not tested from outside");
    expect(txt).toContain("Exposes environment properties");
    expect(txt).toContain("GET /uaa/actuator/env returned 200");
    expect(txt).toContain("Service shop/gateway-nodeport");
    expect(txt).toContain("Deployment shop/gateway");
    expect(txt).toContain("Service shop/auth");
    expect(txt).toContain("/uaa/actuator/env");
    expect(txt).toContain("Rotate these");
    expect(txt).toContain("Secret shop/auth-db-creds");
    expect(txt).toContain("ConfigMap shop/auth-config");
    expect(txt).toContain("Re-run :security");

    // Copy sample
    const copyBtn = findAll(m.root, "button").find((b) => textOf(b).includes("Copy"))!;
    copyBtn.props.onClick();
    await flush();
    expect(h.clipboardWrite).toHaveBeenCalledWith(FIXTURE_REPORT.advice["endpoint.actuator.env"]!.sample);

    // Ask assistant hands over ONLY the finding id and makes room for the assistant's panel
    const askBtn = findAll(m.root, "button").find((b) => textOf(b).includes("Ask assistant"))!;
    askBtn.props.onClick();
    expect(h.askFinding.mock.calls).toEqual([["f-actuator", expect.stringContaining("#f-actuat")]]);
    expect(textOf(m.root)).not.toContain("Ask assistant");
    h.viewHandle?.act({ action: "describe" } as Binding, {} as KeyboardEvent);
    await flush();

    // Open and Edit object actions
    const openBtn = findAll(m.root, "button").find((b) => textOf(b).includes("Open object"))!;
    openBtn.props.onClick();
    expect(m.navs.at(-1)).toEqual([{ ns: "shop", resource: "deployments", name: "auth", view: "describe" }, { child: true }]);

    h.viewHandle?.act({ action: "describe" } as Binding, {} as KeyboardEvent);
    await flush();
    const editBtn = findAll(m.root, "button").find((b) => textOf(b).includes("Edit"))!;
    editBtn.props.onClick();
    expect(m.navs.at(-1)).toEqual([{ ns: "shop", resource: "deployments", name: "auth", view: "edit" }, { child: true }]);

    m.dispose();
  });

  it("covers gaps expand/collapse, severity chips, tabs, scan/accept/end/assistant/copy errors, and read-only edit", async () => {
    h.report!.gaps = Array.from({ length: 7 }, (_, i) => ({
      category: "endpoint",
      code: `g${i}`,
      text: `Gap item ${i}`,
    }));
    const m = mount({ features: { readOnly: true, exec: false, secretReveal: false, portForward: false, security: true, ai: true } });
    await flush();

    // Gaps expand/collapse
    expect(findAll(m.root, "li").filter((n) => textOf(n).includes("Gap item"))).toHaveLength(0);
    const toggleGaps = findAll(m.root, "button").find((b) => textOf(b).includes("Show what"))!;
    toggleGaps.props.onClick();
    await flush();
    expect(textOf(m.root)).toContain("Gap item 6");
    expect(textOf(m.root)).toContain("Hide");

    // Click severity count filter button and tab button
    const critBtn = findAll(m.root, "button").find((b) => b.props["data-sec-sev"] === "critical")!;
    critBtn.props.onClick();
    await flush();
    critBtn.props.onClick();
    await flush();
    const imgTab = findAll(m.root, "button").find((b) => b.props["data-sec-tab"] === "image")!;
    imgTab.props.onClick();
    await flush();

    // Read-only edit refusal via key
    h.selected = { uid: "f-actuator" };
    h.viewHandle?.act({ action: "secEdit" } as Binding, {} as KeyboardEvent);
    expect(m.flashes.some(([t]) => t.includes("read-only"))).toBe(true);

    // Scan error, accept error, end acceptance error, assistant error, copy failure
    h.scanErr = new ApiError(500, "scan_fail", "scan boom");
    h.viewHandle?.act({ action: "secScan" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(m.flashes.some(([t, l]) => l === "err" && t.includes("scan boom"))).toBe(true);

    h.viewHandle?.act({ action: "describe" } as Binding, {} as KeyboardEvent);
    await flush();

    // Close detail, test clipboard failure
    h.clipboardWrite.mockRejectedValueOnce(new Error("denied"));
    const copyBtn = findAll(m.root, "button").find((b) => textOf(b).includes("Copy"))!;
    copyBtn.props.onClick();
    await flush();
    expect(m.flashes.some(([t]) => t.includes("could not copy"))).toBe(true);
    const closeBtn = findAll(m.root, "button").find((b) => textOf(b).includes("Close"))!;
    closeBtn.props.onClick();
    await flush();

    // End acceptance error
    h.endErr = new ApiError(500, "err", "end failed");
    h.selected = { uid: "f-accepted" };
    h.viewHandle?.act({ action: "secAccept" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(m.flashes.some(([t]) => t.includes("end failed"))).toBe(true);

    // Accept submit error + cancel
    h.acceptErr = new ApiError(500, "err", "accept failed");
    h.selected = { uid: "f-actuator" };
    h.viewHandle?.act({ action: "secAccept" } as Binding, {} as KeyboardEvent);
    await flush();
    findAll(m.root, "textarea")[0]!.props.onInput({ currentTarget: { value: "temporary" } });
    findAll(m.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(m.root)).toContain("accept failed");
    const cancelBtn = findAll(m.root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancelBtn.props.onClick();
    await flush();

    // Failed and running states
    h.report = { ...structuredClone(FIXTURE_REPORT), state: "failed", error: "cluster unreachable" };
    h.viewHandle?.act({ action: "secRefresh" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(textOf(m.root)).toContain("Last scan failed: cluster unreachable");

    h.report = { ...structuredClone(FIXTURE_REPORT), state: "running" };
    h.viewHandle?.act({ action: "secRefresh" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(textOf(m.root)).toContain("Scanning…");
    h.viewHandle?.act({ action: "secScan" } as Binding, {} as KeyboardEvent);
    expect(m.flashes.some(([t]) => t.includes("already running"))).toBe(true);

    // Cell class & rowState callbacks
    expect(h.frame.cellClass("SEVERITY", "[!] CRIT", "f-actuator")).toBe("sec-sev-critical");
    expect(h.frame.cellClass("TITLE", "x", "f-actuator")).toBe("sec-single");
    expect(h.frame.rowState("f-actuator")).toBe("st-err");
    expect(h.frame.rowState("f-resolved")).toBeUndefined();

    // Open accepted finding detail (shows Accepted risk box and End acceptance button)
    h.report = structuredClone(FIXTURE_REPORT);
    h.viewHandle?.act({ action: "secRefresh" } as Binding, {} as KeyboardEvent);
    await flush();
    h.selected = { uid: "f-accepted" };
    h.viewHandle?.act({ action: "describe" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(textOf(m.root)).toContain("Accepted risk");
    expect(textOf(m.root)).toContain("Legacy base image");
    h.endErr = null;
    const endBtn = findAll(m.root, "button").find((b) => textOf(b).includes("End acceptance"))!;
    endBtn.props.onClick();
    await flush();
    expect(h.endSecurityAcceptance).toHaveBeenCalledWith("f-accepted");
    const closeAcc = findAll(m.root, "button").find((b) => textOf(b).includes("Close"))!;
    closeAcc.props.onClick();
    await flush();

    // Open actuator detail and click Accept risk from detail modal
    h.selected = { uid: "f-actuator" };
    h.viewHandle?.act({ action: "describe" } as Binding, {} as KeyboardEvent);
    await flush();
    const accBtn = findAll(m.root, "button").find((b) => textOf(b).includes("Accept risk"))!;
    accBtn.props.onClick();
    await flush();
    const cancel2 = findAll(m.root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancel2.props.onClick();
    await flush();
    const close2 = findAll(m.root, "button").find((b) => textOf(b).includes("Close"))!;
    close2.props.onClick();
    await flush();

    // Refresh button click & unknown object open/edit warning
    const refreshBtn = findAll(m.root, "button").find((b) => textOf(b).includes("Refresh"))!;
    refreshBtn.props.onClick();
    await flush();
    h.report!.findings[0]!.object = { kind: "UnknownWidget", name: "w1" };
    h.viewHandle?.act({ action: "secRefresh" } as Binding, {} as KeyboardEvent);
    await flush();
    h.viewHandle?.act({ action: "secOpen" } as Binding, {} as KeyboardEvent);
    expect(m.flashes.some(([t]) => t.includes("cannot open"))).toBe(true);

    m.dispose();
  });

  it("renders image CVEs with KEV, EPSS, valid NVD link only, usedBy links, and safely renders hostile cluster strings", async () => {
    h.report!.findings[1]!.title = `<script>alert("xss")</script>\u202e`;
    h.report!.findings[1]!.image!.cves![1]!.package = `<img src=x onerror=alert(1)>`;
    h.report!.gaps[0]!.text = `<svg onload=alert(1)> gap`;

    const m = mount();
    await flush();

    // No raw script/img/svg elements injected anywhere in the tree
    expect(findAll(m.root, "script")).toHaveLength(0);
    expect(findAll(m.root, "img")).toHaveLength(0);
    expect(findAll(m.root, "svg")).toHaveLength(0);

    h.selected = { uid: "f-image" };
    h.viewHandle?.act({ action: "select" } as Binding, {} as KeyboardEvent);
    await flush();

    const txt = textOf(m.root);
    expect(txt).toContain(`<script>alert("xss")</script>‹U+202E›`);
    expect(txt).toContain(`<img src=x onerror=alert(1)>`);
    expect(txt).toContain("KEV");
    expect(txt).toContain("87.3%");
    expect(txt).toContain("3.0.15");
    expect(txt).toContain("Deployment shop/gateway");

    // Only the valid CVE ID becomes an <a> link with NVD URL and noopener noreferrer
    const links = findAll(m.root, "a");
    expect(links).toHaveLength(1);
    expect(links[0]!.props.href).toBe("https://nvd.nist.gov/vuln/detail/CVE-2025-12345");
    expect(links[0]!.props.rel).toBe("noopener noreferrer");
    expect(textOf(links[0]!)).toBe("CVE-2025-12345");

    // Hostile CVE ID stays plain text (not linked)
    expect(txt).toContain("javascript:alert(1)");

    m.dispose();
  });

  it("opens Accept risk dialog, validates, submits with step-up, and ends acceptance on accepted findings", async () => {
    const m = mount();
    await flush();

    h.selected = { uid: "f-actuator" };
    h.viewHandle?.act({ action: "secAccept" } as Binding, {} as KeyboardEvent);
    await flush();

    const reasonInput = findAll(m.root, "textarea")[0]!;
    const daysInput = findAll(m.root, "input")[0]!;
    const form = findAll(m.root, "form")[0]!;

    // Invalid days (>180) blocked
    reasonInput.props.onInput({ currentTarget: { value: "External WAF blocks path" } });
    daysInput.props.onInput({ currentTarget: { value: "365" } });
    form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(h.acceptSecurityFinding).not.toHaveBeenCalled();
    expect(textOf(m.root)).toContain("180");

    // Valid days submits with step-up
    daysInput.props.onInput({ currentTarget: { value: "90" } });
    form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(h.withStepUp).toHaveBeenCalled();
    expect(h.acceptSecurityFinding).toHaveBeenCalledWith("f-actuator", { reason: "External WAF blocks path", days: 90 });

    // End acceptance on an accepted finding
    h.selected = { uid: "f-accepted" };
    h.viewHandle?.act({ action: "secAccept" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(h.endSecurityAcceptance).toHaveBeenCalledWith("f-accepted");

    // Resolved finding cannot be accepted
    h.selected = { uid: "f-resolved" };
    h.viewHandle?.act({ action: "secAccept" } as Binding, {} as KeyboardEvent);
    expect(m.flashes.some(([t]) => t.includes("resolved findings cannot be accepted"))).toBe(true);

    m.dispose();
  });

  it("lists one row per problem, and its findings once opened", async () => {
    const root = h.report!.findings[0]!;
    h.report!.findings = ["web", "cart"].map((name) => ({ ...root, id: `root-${name}`, severity: "medium" as const, title: "Container can run as root", object: { ...root.object, name } }));
    const m = mount();
    await flush();

    const group = "g:medium:Container can run as root";
    h.selected = { uid: group };
    expect(h.frame.cellClass("SEVERITY", "[-] MED", group)).toBe("sec-sev-medium");
    expect(h.frame.rowState(group)).toBeUndefined();
    h.viewHandle?.act({ action: "secOpen" } as Binding, {} as KeyboardEvent);
    expect(m.flashes.some(([t]) => t.includes("expand the problem first"))).toBe(true);
    h.viewHandle?.act({ action: "select" } as Binding, {} as KeyboardEvent);
    await flush();
    // The findings are under their problem, in the same table.
    expect(h.frame.cellClass("SEVERITY", "", "root-web")).toBe("sec-sev-medium");
    expect(h.frame.rowState("root-web")).toBeUndefined();
    h.viewHandle?.act({ action: "collapse" } as Binding, {} as KeyboardEvent);
    h.viewHandle?.act({ action: "expand" } as Binding, {} as KeyboardEvent);
    h.frame.onRowClick(group, { detail: 1 });
    h.frame.onRowClick("root-web", { detail: 1 });
    h.frame.onActivate();
    await flush();
    m.dispose();
  });

  it("keeps the open detail box in place when the report is read again", async () => {
    h.report!.state = "running";
    const m = mount();
    await flush();
    h.selected = { uid: "f-actuator" };
    h.viewHandle?.act({ action: "describe" } as Binding, {} as KeyboardEvent);
    await flush();
    const box = () => findAll(m.root, "div").find((d) => "data-sec-detail" in d.props);
    const first = box();
    expect(first).toBeDefined();

    // The same report again, as every poll during a scan: nothing is built anew.
    h.frame.onRetry();
    await flush();
    expect(box()).toBe(first);

    // A changed finding shows in the box that is already open.
    h.report!.findings![0]!.title = "Changed title";
    h.frame.onRetry();
    await flush();
    expect(textOf(m.root)).toContain("Changed title");

    m.dispose();
  });

  it("handles empty report without claiming secure, tabs/severity cycling, read-only edit guard, and API errors", async () => {
    h.report = {
      state: "ok",
      finished: "2026-12-26T02:01:00Z",
      findings: [],
      resolved: [],
      gaps: [],
      checked: { workloads: 3, services: 2, routes: 1, probes: 6, images: 0 },
      advice: {},
      canScan: true,
    };
    const m = mount({ features: { readOnly: true, exec: false, secretReveal: false, portForward: false, security: true, ai: false } });
    await flush();

    const emptyNode = findAll(m.root, "div").find((d) => "data-empty-wrap" in d.props)!;
    const emptyStr = textOf(emptyNode);
    expect(emptyStr).toContain("does not mean the cluster is secure");
    expect(emptyStr).toContain("3 workloads");
    expect(emptyStr).toContain("does not test from outside");

    // Tab cycling and severity cycling via keyboard
    h.viewHandle?.act({ action: "secTab" } as Binding, { key: "]" } as KeyboardEvent);
    h.viewHandle?.act({ action: "secTab" } as Binding, { key: "[" } as KeyboardEvent);
    h.viewHandle?.act({ action: "secSeverity" } as Binding, {} as KeyboardEvent);
    expect(m.flashes.some(([t]) => t === "severity: critical")).toBe(true);

    // API failure sets problem and allows retry
    h.reportErr = new ApiError(500, "internal", "boom");
    h.viewHandle?.act({ action: "secRefresh" } as Binding, {} as KeyboardEvent);
    await flush();
    expect(h.frame.problem).toBeTruthy();

    m.dispose();
  });
});
