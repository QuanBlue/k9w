import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { clearMetricsSource, getMetricsSource, getSizingSwitch, putMetricsSource, putSizingSwitch, setCsrfToken, testMetricsSource } from "./api";
import { downloadBytes } from "./download";
import {
  EMPTY_OPTS,
  emptyProjection,
  getProjection,
  getSizingReport,
  gibText,
  groupsOf,
  groupText,
  groupTitle,
  loadOpts,
  loadProjection,
  nextGroup,
  nodeRows,
  nodesFoot,
  nsRows,
  optsProblem,
  plain,
  projectionBody,
  projectionCells,
  projectionProblem,
  reportPath,
  saveOpts,
  saveProjection,
  titleText,
  toGiB,
  verdictText,
  vmOf,
  volumeGroupRows,
  volumeRows,
  volumesFoot,
  workersLine,
  workloadsFoot,
  type NodeRow,
  type NsTotals,
  type ProjectionResult,
  type ProjInput,
  type PvcRow,
  type ReportParams,
} from "./sizing";

const GI = 2 ** 30;
const store = new Map<string, string>();
const OPTS = "k9w.sizing.opts";
const PROJ = "k9w.sizing.projection";

beforeEach(() => {
  store.clear();
  vi.stubGlobal("localStorage", { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) });
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
  setCsrfToken("");
});

describe("the options kept in the browser", () => {
  it("start empty, come back as saved, and fall back to the defaults on anything odd", () => {
    expect(loadOpts()).toEqual(EMPTY_OPTS);
    const o = { headroom: "30", horizon: "180", vcpu: "8", ramGiB: "32", target: "75" };
    saveOpts(o);
    expect(loadOpts()).toEqual(o);
    store.set(OPTS, JSON.stringify({ headroom: 30, horizon: "180" })); // a number where text belongs is left out
    expect(loadOpts()).toEqual({ ...EMPTY_OPTS, horizon: "180" });
    store.set(OPTS, JSON.stringify({ headroom: "abc" })); // a value the form would refuse
    expect(loadOpts()).toEqual(EMPTY_OPTS);
    store.set(OPTS, "null");
    expect(loadOpts()).toEqual(EMPTY_OPTS);
    store.set(OPTS, "{not json");
    expect(loadOpts()).toEqual(EMPTY_OPTS);
  });

  it("last for the page only when the storage is full, blocked or missing", () => {
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("blocked");
      },
      setItem: () => {
        throw new Error("full");
      },
    });
    expect(() => saveOpts(EMPTY_OPTS)).not.toThrow();
    expect(loadOpts()).toEqual(EMPTY_OPTS);
    expect(() => saveProjection("c", emptyProjection())).not.toThrow();
    expect(loadProjection("c")).toEqual(emptyProjection());
    vi.unstubAllGlobals();
    vi.stubGlobal("localStorage", undefined);
    expect(loadOpts()).toEqual(EMPTY_OPTS);
    expect(() => saveOpts(EMPTY_OPTS)).not.toThrow();
    expect(loadProjection("c")).toEqual(emptyProjection());
    // a storage that cannot even be reached
    vi.unstubAllGlobals();
    const was = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      get() {
        throw new Error("denied");
      },
    });
    try {
      expect(loadOpts()).toEqual(EMPTY_OPTS);
      expect(() => saveOpts(EMPTY_OPTS)).not.toThrow();
    } finally {
      if (was) Object.defineProperty(globalThis, "localStorage", was);
      else delete (globalThis as any).localStorage;
    }
  });

  it("are checked field by field, and the machine size needs both numbers", () => {
    const o = (x: Partial<typeof EMPTY_OPTS>) => ({ ...EMPTY_OPTS, ...x });
    expect(optsProblem(EMPTY_OPTS)).toBeNull();
    expect(optsProblem(o({ headroom: "20.5" }))).toBeNull();
    expect(optsProblem(o({ headroom: "201" }))).toBe("headroom: from 0 to 200");
    expect(optsProblem(o({ headroom: "-1" }))).toBe("headroom: a number");
    expect(optsProblem(o({ horizon: "1.5" }))).toBe("horizon: a whole number");
    expect(optsProblem(o({ horizon: "0" }))).toBe("horizon: from 1 to 1095");
    expect(optsProblem(o({ target: "101" }))).toBe("target utilisation: from 1 to 100");
    expect(optsProblem(o({ vcpu: "x", ramGiB: "1" }))).toBe("machine vCPU: a number");
    expect(optsProblem(o({ vcpu: "1", ramGiB: "70000" }))).toBe("machine RAM: from 0.001 to 65536");
    expect(optsProblem(o({ vcpu: "8" }))).toBe("machine size: give both the vCPU and the RAM (GiB), or neither");
    expect(optsProblem(o({ ramGiB: "8" }))).toBe("machine size: give both the vCPU and the RAM (GiB), or neither");
    expect(optsProblem(o({ vcpu: "8", ramGiB: "32" }))).toBeNull();
    expect(vmOf(o({ vcpu: "8", ramGiB: "32" }))).toEqual({ vcpu: 8, ramGiB: 32 });
    expect(vmOf(o({ vcpu: "8" }))).toBeNull();
  });
});

describe("the report call", () => {
  const sent: { url: string; method: string; body?: string }[] = [];
  beforeEach(() => {
    sent.length = 0;
    setCsrfToken("tok");
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      sent.push({ url: String(url), method: init?.method ?? "GET", body: typeof init?.body === "string" ? init.body : undefined });
      return new Response(JSON.stringify({ enabled: true }), { status: 200 });
    });
  });

  it("asks only for what was set", async () => {
    expect(reportPath("", "7d", EMPTY_OPTS, ["workloads"])).toBe("/api/rightsizing/report?namespace=&period=7d&sections=workloads");
    const o = { headroom: " 25 ", horizon: "180", target: "80", vcpu: "8", ramGiB: "32" };
    expect(reportPath("shop", "30d", o, ["pvcs", "nodes"])).toBe("/api/rightsizing/report?namespace=shop&period=30d&sections=pvcs%2Cnodes&headroom=25&horizon=180&target=80&vcpu=8&ramGiB=32");
    await getSizingReport("shop", "7d", EMPTY_OPTS, ["workloads"]);
    expect(sent[0]).toMatchObject({ url: "/api/rightsizing/report?namespace=shop&period=7d&sections=workloads", method: "GET" });
  });

  it("posts the projection", async () => {
    const body = projectionBody({ ...emptyProjection(), current: "100", targets: [{ label: "Q1", users: "200" }] }, "shop", "7d", EMPTY_OPTS);
    await getProjection(body);
    expect(sent[0]).toMatchObject({ url: "/api/rightsizing/projection", method: "POST" });
    expect(JSON.parse(sent[0]!.body!)).toEqual({ namespace: "shop", period: "7d", users: { current: 100, targets: [{ label: "Q1", users: 200 }] } });
  });

  it("reads and writes the metrics source and the on/off switch of a cluster", async () => {
    await getMetricsSource("prod");
    await putMetricsSource("prod", { config: { kind: "prometheus", url: "http://prom:9090" } } as any);
    await clearMetricsSource("prod");
    await testMetricsSource("prod");
    await testMetricsSource("prod", { config: { kind: "prometheus", url: "http://prom:9090" } } as any);
    await getSizingSwitch();
    await putSizingSwitch(true);
    expect(sent.map((s) => `${s.method} ${s.url}`)).toEqual([
      expect.stringMatching(/^GET \/api\/admin\/clusters\/prod\/metrics$/),
      expect.stringMatching(/^PUT \/api\/admin\/clusters\/prod\/metrics$/),
      expect.stringMatching(/^DELETE \/api\/admin\/clusters\/prod\/metrics$/),
      expect.stringMatching(/^POST \/api\/admin\/clusters\/prod\/metrics\/test$/),
      expect.stringMatching(/^POST \/api\/admin\/clusters\/prod\/metrics\/test$/),
      "GET /api/admin/rightsizing/settings",
      "PUT /api/admin/rightsizing/enabled",
    ]);
    expect(JSON.parse(sent[3]!.body!)).toEqual({}); // the source in use: no body
    expect(JSON.parse(sent[4]!.body!)).toEqual({ config: { kind: "prometheus", url: "http://prom:9090" } });
    expect(JSON.parse(sent[6]!.body!)).toEqual({ enabled: true });
  });
});

describe("titleText", () => {
  const r = { period: "7d" as const, source: "prometheus", params: { headroomPercent: 20 } as ReportParams };
  it("joins the period, the headroom, what is added and the source", () => {
    expect(titleText(null)).toBe("");
    expect(titleText(r)).toBe("7d · headroom 20% · from prometheus");
    expect(titleText({ ...r, source: "none" }, ["saving 1"])).toBe("7d · headroom 20% · saving 1");
    expect(titleText({ ...r, source: "" })).toBe("7d · headroom 20%");
  });
});

describe("the projection kept in the browser", () => {
  it("comes back per cluster, and an odd file gives a fresh one", () => {
    const p: ProjInput = { current: "100", targets: [{ label: "Q1", users: "200" }], perNamespace: [{ namespace: "shop", current: "10", users: ["20"] }] };
    expect(loadProjection("c1")).toEqual(emptyProjection());
    saveProjection("c1", p);
    saveProjection("", { ...p, current: "1" });
    expect(loadProjection("c1")).toEqual(p);
    expect(loadProjection("").current).toBe("1");
    expect(loadProjection("default").current).toBe("1"); // the primary cluster has no id
    expect(loadProjection("other")).toEqual(emptyProjection());
    store.set(PROJ, "{not json");
    expect(loadProjection("c1")).toEqual(emptyProjection());
    expect(() => saveProjection("c1", p)).not.toThrow(); // a file that cannot be read is left alone
    expect(loadProjection("c1")).toEqual(emptyProjection());
    store.set(PROJ, JSON.stringify({ c1: { current: "5", targets: "no" } }));
    expect(loadProjection("c1")).toEqual(emptyProjection());
  });

  it("keeps text only, at most 24 rows and 200 namespaces, one number of users for each row", () => {
    store.set(
      PROJ,
      JSON.stringify({
        c1: {
          current: 5,
          targets: [{ label: "A", users: 3 }, null, ...Array.from({ length: 30 }, (_, i) => ({ label: `T${i}`, users: "1" }))],
          perNamespace: [{ namespace: "shop", current: "1", users: ["9"] }, null, ...Array.from({ length: 250 }, () => ({ namespace: "x", current: "1" }))],
        },
      }),
    );
    const p = loadProjection("c1");
    expect(p.current).toBe("");
    expect(p.targets).toHaveLength(24);
    expect(p.targets.slice(0, 2)).toEqual([{ label: "A", users: "" }, { label: "", users: "" }]);
    expect(p.perNamespace).toHaveLength(200);
    expect(p.perNamespace[0]!.users).toHaveLength(24);
    expect(p.perNamespace[0]!.users.slice(0, 2)).toEqual(["9", ""]);
    expect(p.perNamespace[1]).toMatchObject({ namespace: "", current: "" });
    store.set(PROJ, JSON.stringify({ c1: { targets: [], perNamespace: "no" } }));
    expect(loadProjection("c1")).toEqual({ current: "", targets: [], perNamespace: [] });
  });

  it("is checked before it is sent", () => {
    const ok: ProjInput = { current: "100", targets: [{ label: "Q1", users: "200" }, { label: "Q2", users: "" }], perNamespace: [] };
    expect(projectionProblem(ok)).toBeNull();
    expect(projectionProblem({ ...ok, current: "" })).toBe("current users: a whole number above 0");
    expect(projectionProblem({ ...ok, current: "0" })).toBe("current users: a whole number above 0");
    expect(projectionProblem({ ...ok, current: "1.5" })).toBe("current users: a whole number above 0");
    expect(projectionProblem({ ...ok, targets: Array.from({ length: 25 }, () => ({ label: "x", users: "1" })) })).toBe("at most 24 rows");
    expect(projectionProblem({ ...ok, targets: [{ label: "Q1", users: "1e3" }] })).toBe("Q1: users must be a whole number");
    expect(projectionProblem({ ...ok, targets: [{ label: "", users: "x" }] })).toBe("row: users must be a whole number");
    const ns = (n: Partial<ProjInput["perNamespace"][number]>) => ({ ...ok, perNamespace: [{ namespace: "shop", current: "10", users: ["", ""], ...n }] });
    expect(projectionProblem(ns({}))).toBeNull();
    expect(projectionProblem(ns({ namespace: " " }))).toBe("a namespace row needs the namespace");
    expect(projectionProblem(ns({ current: "" }))).toBe("shop: current users must be a whole number above 0");
    expect(projectionProblem(ns({ current: "0" }))).toBe("shop: current users must be a whole number above 0");
    expect(projectionProblem(ns({ users: ["", "x"] }))).toBe("shop: users must be whole numbers");
  });

  it("leaves out the rows without users, names the rows without a label and sends the options set", () => {
    const p: ProjInput = {
      current: "100",
      targets: [{ label: "Q1", users: "200" }, { label: " ", users: "" }, { label: "", users: "300" }],
      perNamespace: [{ namespace: " shop ", current: "10", users: ["20", "", "  "] }, { namespace: "short", current: "1", users: [] }],
    };
    expect(projectionBody(p, "", "7d", EMPTY_OPTS)).toEqual({
      period: "7d",
      users: { current: 100, targets: [{ label: "Q1", users: 200 }, { label: "Row 2", users: 300 }] },
      perNamespace: [{ namespace: "shop", current: 10, targets: [{ label: "Q1", users: 20 }] }, { namespace: "short", current: 1, targets: [] }],
    });
    const o = { headroom: " 25 ", horizon: "180", target: "80", vcpu: "8", ramGiB: "32" };
    expect(projectionBody({ ...p, perNamespace: [] }, "shop", "30d", o)).toEqual({
      namespace: "shop",
      period: "30d",
      headroom: 25,
      horizon: 180,
      targetUtilisation: 80,
      users: { current: 100, targets: [{ label: "Q1", users: 200 }, { label: "Row 2", users: 300 }] },
      vm: { vcpu: 8, ramGiB: 32 },
    });
  });
});

describe("the figures", () => {
  it("print as GiB with one decimal, signed when asked, and as cores with two", () => {
    expect(toGiB(2 * GI)).toBe(2);
    expect(gibText(1.25 * GI)).toBe("1.3");
    expect(gibText(GI, true)).toBe("+1.0");
    expect(gibText(-GI, true)).toBe("-1.0");
    expect(gibText(0, true)).toBe("0.0");
    expect(gibText(-1000, true)).toBe("0.0"); // rounds to zero, with no sign
    expect(plain(8.0004)).toBe("8");
    expect(plain(8.5)).toBe("8.5");
  });

  it("go through the groups of a tab in turn", () => {
    expect(groupsOf("workloads")).toEqual(["rows", "namespace"]);
    expect(groupsOf("volumes")).toEqual(["rows", "namespace", "class"]);
    expect(groupsOf("nodes")).toEqual(["rows"]);
    expect(groupsOf("projection")).toEqual(["rows"]);
    expect(nextGroup("volumes", "rows")).toBe("namespace");
    expect(nextGroup("volumes", "class")).toBe("rows");
    expect(nextGroup("workloads", "namespace")).toBe("rows");
    expect(groupText("rows")).toBe("");
    expect([groupTitle("workloads", "rows"), groupTitle("volumes", "rows"), groupTitle("nodes", "rows"), groupTitle("workloads", "namespace"), groupTitle("volumes", "class")]).toEqual(["workload", "PVC", "node", "namespace", "StorageClass"]);
    expect(groupText("namespace")).toBe("by namespace");
    expect(groupText("class")).toBe("by StorageClass");
    expect(verdictText("no-data")).toBe("no data");
    expect(verdictText("over")).toBe("over");
  });
});

describe("the rows of the tabs", () => {
  const pvc = (over: Partial<PvcRow>): PvcRow => ({
    namespace: "shop",
    name: "data",
    storageClass: "fast",
    phase: "Bound",
    specBytes: 100 * GI,
    statusBytes: 100 * GI,
    capacityBytes: 100 * GI,
    usage: { usedNow: 20 * GI, p95: 19 * GI, max: 20 * GI, atStart: 15 * GI, hasStart: true },
    status: "over",
    growthPerDay: GI / 6,
    growthSource: "period",
    suggestedBytes: 60 * GI,
    ...over,
  });

  it("show a volume with its figures, or with dashes where there is nothing to say", () => {
    const [a, b, c, d] = volumeRows([
      pvc({}),
      pvc({ name: "new", storageClass: "", phase: "", capacityBytes: 0, suggestedBytes: 0, usage: undefined, status: "no-data" }),
      pvc({ name: "flat", status: "ok", growthSource: "none", capacityBytes: 10 * GI, suggestedBytes: 15 * GI }),
      pvc({ name: "gone", status: "no-data", capacityBytes: 10 * GI, suggestedBytes: 0 }),
    ]);
    expect(a).toMatchObject({ uid: "shop/data", ns: "shop", name: "data" });
    expect(a!.cells).toEqual(["data", "fast", "Bound", "100.0", "20.0", "19.0", "20.0", "0.17", "60.0", "-40.0", "over"]);
    expect(b!.cells).toEqual(["new", "-", "-", "-", "-", "-", "-", "-", "-", "-", "no data"]);
    expect(c!.cells.slice(7)).toEqual(["-", "15.0", "+5.0", "ok"]);
    expect(d!.cells.slice(3)).toEqual(["10.0", "-", "-", "-", "-", "0.0", "-", "no data"]);
  });

  it("add up by namespace or StorageClass, with a name for the key that is empty", () => {
    const t = { key: "fast", count: 2, noData: 1, beforeBytes: 100 * GI, afterBytes: 60 * GI, usedBytes: 20 * GI };
    const [a, b] = volumeGroupRows([t, { ...t, key: "" }]);
    expect(a).toMatchObject({ uid: "fast", name: "fast" });
    expect(a!.cells).toEqual(["fast", "2", "1", "100.0", "20.0", "60.0", "-40.0"]);
    expect(b).toMatchObject({ uid: "", name: "-" });
    expect(b!.cells[0]).toBe("-");
    const ns: NsTotals = { namespace: "shop", containers: 3, collecting: 1, cpuRequest: 3000, cpuLimit: 0, cpuP95: 300, cpuSuggested: 1000, memRequest: 3 * GI, memLimit: 0, memP95: GI, memSuggested: 2 * GI };
    expect(nsRows([ns])[0]).toMatchObject({ uid: "shop", name: "shop" });
    expect(nsRows([ns])[0]!.cells.slice(0, 4)).toEqual(["shop", "3", "1", "3000m"]);
  });

  it("show a node ready or not, with what is known of its use", () => {
    const res = { cpuMilli: 4000, memBytes: 16 * GI };
    const full: NodeRow = {
      name: "worker-1",
      roles: ["control-plane", "worker"],
      zone: "a",
      instanceType: "m5.xlarge",
      ready: true,
      capacity: { ...res, diskBytes: 0 },
      allocatable: { ...res, diskBytes: 0 },
      pods: 23,
      requests: { cpuMilli: 2000, memBytes: 6 * GI },
      limits: { cpuMilli: 4000, memBytes: 8 * GI },
      usage: { source: "node-exporter", cpuP95: 1200, cpuMax: 2500, memP95: 8 * GI, memMax: 9 * GI },
    };
    const bare: NodeRow = { name: "n2", roles: [], ready: false, capacity: { cpuMilli: 500, memBytes: GI / 2, diskBytes: 0 }, allocatable: { cpuMilli: 500, memBytes: GI / 2, diskBytes: 0 } };
    const [a, b, c] = nodeRows([full, bare, { ...bare, name: "n3", ready: true, unschedulable: true }]);
    expect(a).toMatchObject({ uid: "worker-1", ns: "", name: "worker-1" });
    expect(a!.cells).toEqual(["worker-1", "Ready", "control-plane,worker", "a", "m5.xlarge", "4", "16.0", "2.00", "4.00", "6.0", "8.0", "1.20", "2.50", "8.0", "9.0", "23"]);
    expect(b!.cells).toEqual(["n2", "NotReady", "-", "-", "-", "0.5", "0.5", "-", "-", "-", "-", "-", "-", "-", "-", "-"]);
    expect(c!.cells[1]).toBe("Ready,SchedulingDisabled");
  });
});

describe("the lines under the tables", () => {
  const total: NsTotals = { namespace: "", containers: 3, collecting: 1, cpuRequest: 3000, cpuLimit: 0, cpuP95: 300, cpuSuggested: 1000, memRequest: 3 * GI, memLimit: 0, memP95: GI, memSuggested: 2 * GI };

  it("add up the workloads and the volumes", () => {
    expect(workloadsFoot(total, true)).toBe("Total 3 containers (no usage data) · CPU request 3.00 cores · MEM request 3.0 GiB (all replicas)");
    expect(workloadsFoot(total)).toBe("Total 3 containers (1 collecting) · CPU request 3.00 · p95 0.30 · suggested 1.00 cores · MEM request 3.0 · p95 1.0 · suggested 2.0 GiB (all replicas)");
    expect(workloadsFoot({ ...total, cpuRequest: -1, memRequest: -1 })).toContain("CPU request - ·");
    const v = { key: "", count: 2, noData: 1, beforeBytes: 100 * GI, afterBytes: 60 * GI, usedBytes: 20 * GI };
    expect(volumesFoot(v)).toBe("Total 2 volumes (1 without data) · size 100.0 GiB · used 20.0 · after 60.0 · difference -40.0 GiB");
    expect(volumesFoot({ ...v, noData: 0 })).toContain("Total 2 volumes · size");
  });

  it("say what the nodes hold, and the workers needed or how to ask for them", () => {
    const t = { count: 2, workers: 1, capacity: { cpuMilli: 8000, memBytes: 32 * GI }, allocatable: { cpuMilli: 7800, memBytes: 30 * GI }, requests: { cpuMilli: 4000, memBytes: 12 * GI }, limits: { cpuMilli: 0, memBytes: 0 }, usageP95: { cpuMilli: 0, memBytes: 0 }, usageMaxSum: { cpuMilli: 0, memBytes: 0 } };
    const s = { available: true, usageAvailable: true, podsKnown: true, rows: [], total: t };
    expect(nodesFoot(s)).toBe("Total 2 nodes (1 workers) · allocatable 7.8 vCPU, 30.0 GiB · requests 4.00 vCPU, 12.0 GiB");
    expect(nodesFoot({ ...s, podsKnown: false })).toBe("Total 2 nodes (1 workers) · allocatable 7.8 vCPU, 30.0 GiB");

    expect(workersLine(undefined, null)).toContain("Press o to give a machine size");
    const w = { vm: { vcpu: 8, ramGiB: 32 }, utilisation: 0.7, byCurrentRequests: { byCpu: 2, byMem: 3, nodes: 3, limit: "mem" }, bySuggestedRequests: { byCpu: 0, byMem: 0, nodes: 0, limit: "" }, byP95: { byCpu: 1, byMem: 1, nodes: 1, limit: "cpu" } };
    expect(workersLine(w, null)).toContain("Press o");
    expect(workersLine(undefined, { vcpu: 8, ramGiB: 32 })).toBe("");
    expect(workersLine(w, { vcpu: 8, ramGiB: 32 })).toBe("Workers needed for VM 8/32 at 70%: by requests 3 (mem), by suggested 0, by p95 1 (cpu)");
  });
});

describe("the projection table", () => {
  const m = (k: number) => ({ cpuRequest: 4000 * k, cpuP95: 1000 * k, cpuSuggested: 2000 * k, memRequest: 8 * GI * k, memP95: 2 * GI * k, memSuggested: 4 * GI * k, pvcBefore: 100 * GI * k, pvcAfter: 60 * GI * k });
  const need = { byCpu: 2, byMem: 3, nodes: 3, limit: "mem" };
  const result: ProjectionResult = {
    cluster: "c1",
    total: m(1),
    params: {} as ReportParams,
    rows: [
      { label: "Q1", users: 200, factor: 2, totals: m(2), perUser: { cpuMilli: 20, memMiB: 41, pvcGiB: 0.6 }, workersSuggested: need, workersP95: { ...need, nodes: 2 } },
      { label: "Q2", users: 0, factor: 1.23456, totals: m(1), perUser: { cpuMilli: 0, memMiB: 0, pvcGiB: 0 } },
    ],
  };

  it("has a row for now, with what one user costs now, and one for each target", () => {
    const [now, q1, q2] = projectionCells(100, result);
    expect(now).toEqual(["Now", "100", "1", "4.00", "1.00", "2.00", "8.0", "2.0", "4.0", "100.0", "60.0", "20.00", "40.96", "0.600", "-", "-"]);
    expect(q1).toEqual(["Q1", "200", "2", "8.00", "2.00", "4.00", "16.0", "4.0", "8.0", "200.0", "120.0", "20.00", "41.00", "0.600", "3 (mem)", "2 (mem)"]);
    expect(q2!.slice(2, 3)).toEqual(["1.235"]);
    expect(q2!.slice(11)).toEqual(["0", "0", "0", "-", "-"]);
    // nobody now: no figure per user
    expect(projectionCells(0, result)[0]!.slice(11, 14)).toEqual(["0", "0", "0"]);
  });
});

describe("downloadBytes", () => {
  it("offers the bytes as a file and lets the address go a moment later", () => {
    vi.useFakeTimers();
    const a = { href: "", download: "", rel: "", click: vi.fn(), remove: vi.fn() };
    const append = vi.fn();
    vi.stubGlobal("document", { createElement: vi.fn(() => a), body: { append } });
    const create = vi.fn(() => "blob:x");
    const revoke = vi.fn();
    vi.stubGlobal("URL", { createObjectURL: create, revokeObjectURL: revoke });
    downloadBytes("k9w.csv", "text/csv", new Uint8Array([97, 98]));
    expect(create).toHaveBeenCalledTimes(1);
    expect((create.mock.calls[0] as unknown as [Blob])[0].type).toBe("text/csv");
    expect(a).toMatchObject({ href: "blob:x", download: "k9w.csv", rel: "noopener" });
    expect(append).toHaveBeenCalledWith(a);
    expect(a.click).toHaveBeenCalledTimes(1);
    expect(a.remove).toHaveBeenCalledTimes(1);
    expect(revoke).not.toHaveBeenCalled();
    vi.advanceTimersByTime(10_000);
    expect(revoke).toHaveBeenCalledWith("blob:x");
  });
});

describe("projection rows without labels", () => {
  it("numbers unnamed per-namespace targets and skips the empty ones", () => {
    const p = { ...emptyProjection(), current: "10", targets: [{ label: " ", users: "20" }], perNamespace: [{ namespace: "a", current: "1", users: ["2"] }] };
    const body = projectionBody(p, "", "7d", EMPTY_OPTS);
    expect(body.perNamespace![0]!.targets).toEqual([{ label: "Row 1", users: 2 }]);
  });
});
