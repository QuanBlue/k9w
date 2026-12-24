import { describe, expect, it } from "vitest";
import { buildExport, csvOf, csvZip, fileName, resolve, summary, tableOf, tables, xlsxOf, type ExportData, type Table } from "./sizingExport";
import { crc32, xlsx, xmlText, zip } from "./xlsx";
import type { ProjectionResult } from "./sizing";
import { formatYMDHMS } from "./timezone";

const GI = 2 ** 30;
const dec = new TextDecoder();

/** Reads back a stored zip: the entries by name. */
function unzip(b: Uint8Array): Record<string, string> {
  const v = new DataView(b.buffer, b.byteOffset, b.byteLength);
  const end = b.length - 22;
  expect(v.getUint32(end, true)).toBe(0x06054b50);
  const n = v.getUint16(end + 10, true);
  let at = v.getUint32(end + 16, true);
  const out: Record<string, string> = {};
  for (let i = 0; i < n; i++) {
    expect(v.getUint32(at, true)).toBe(0x02014b50);
    const crc = v.getUint32(at + 16, true);
    const size = v.getUint32(at + 24, true);
    const nameLen = v.getUint16(at + 28, true);
    const local = v.getUint32(at + 42, true);
    const name = dec.decode(b.subarray(at + 46, at + 46 + nameLen));
    expect(v.getUint32(local, true)).toBe(0x04034b50);
    const data = b.subarray(local + 30 + v.getUint16(local + 26, true), local + 30 + v.getUint16(local + 26, true) + size);
    expect(crc32(data)).toBe(crc);
    out[name] = new TextDecoder("utf-8", { ignoreBOM: true }).decode(data);
    at += 46 + nameLen;
  }
  return out;
}

const app = (ns: string, name: string, replicas = 2, status = "over") => ({
  namespace: ns,
  kind: "Deployment",
  name,
  container: "app",
  replicas,
  current: { cpuRequest: 500, cpuLimit: -1, memRequest: GI, memLimit: 2 * GI },
  usage: { cpuP95: 100, memP95: GI / 4, memMax: GI / 2, hours: 168 },
  status: status as "over",
  suggested: { cpuRequest: 120, cpuLimit: -1, memRequest: GI / 2, memLimit: 2 * GI },
  cpuSave: 380,
  memSave: GI / 2,
});

const pvc = (ns: string, name: string, cap: number, used: number, after: number, status: "over" | "under" | "ok" | "no-data" = "over") => ({
  namespace: ns,
  name,
  storageClass: "fast",
  phase: "Bound",
  volume: `pvc-${name}`,
  specBytes: cap * GI,
  statusBytes: cap * GI,
  capacityBytes: cap * GI,
  usage: { usedNow: used * GI, p95: used * GI, max: used * GI, atStart: used * GI, hasStart: true },
  status,
  growthPerDay: GI / 10,
  growthSource: "period" as const,
  suggestedBytes: after * GI,
});

const tot = { namespace: "", containers: 3, collecting: 0, cpuRequest: 3000, cpuLimit: 0, cpuP95: 300, cpuSuggested: 360, memRequest: 3 * GI, memLimit: 0, memP95: GI, memSuggested: 2 * GI };
const params = { headroomPercent: 20, horizonDays: 90, pvcStepGiB: 5, pvcStepLargeGiB: 10, pvcStepAboveGiB: 50, targetUtilisationPercent: 70 };
const need = (n: number) => ({ byCpu: n, byMem: n, nodes: n, limit: "cpu" });

function data(extra: Partial<ExportData> = {}): ExportData {
  return {
    cluster: "prod/eu",
    namespace: "",
    period: "30d",
    opts: { headroom: "", horizon: "", vcpu: "8", ramGiB: "32", target: "" },
    now: new Date(2026, 11, 8, 10, 30, 0),
    report: {
      period: "30d",
      source: "prometheus",
      params,
      generatedAt: "2026-12-08T10:00:00Z",
      errors: ["pods: forbidden in kube-system"],
      workloads: { available: true, minHours: 24, coveredHours: 720, rows: [app("shop", "web"), app("shop", "api", 1), app("blog", "cms", 3, "collecting")], byNamespace: [], total: tot },
      pvcs: {
        available: true,
        horizonDays: 90,
        rows: [pvc("shop", "data-db-0", 100, 20, 60), pvc("shop", "data-db-1", 100, 30, 70), pvc("blog", "media", 50, 5, 10)],
        byNamespace: [],
        byStorageClass: [{ key: "fast", count: 3, noData: 0, beforeBytes: 250 * GI, afterBytes: 140 * GI, usedBytes: 55 * GI }],
        total: { key: "", count: 3, noData: 0, beforeBytes: 250 * GI, afterBytes: 140 * GI, usedBytes: 55 * GI },
      },
      nodes: {
        available: true,
        usageAvailable: true,
        podsKnown: true,
        rows: [
          { name: "w1", roles: ["worker"], zone: "a", instanceType: "m5.xlarge", ready: true, capacity: { cpuMilli: 4000, memBytes: 16 * GI, diskBytes: 0 }, allocatable: { cpuMilli: 3900, memBytes: 15 * GI, diskBytes: 0 }, pods: 20, requests: { cpuMilli: 2000, memBytes: 6 * GI } },
          { name: "w2", roles: ["worker"], ready: false, capacity: { cpuMilli: 4000, memBytes: 16 * GI, diskBytes: 0 }, allocatable: { cpuMilli: 3900, memBytes: 15 * GI, diskBytes: 0 } },
        ],
        total: { count: 2, workers: 2, capacity: { cpuMilli: 8000, memBytes: 32 * GI }, allocatable: { cpuMilli: 7800, memBytes: 30 * GI }, requests: { cpuMilli: 2000, memBytes: 6 * GI }, limits: { cpuMilli: 0, memBytes: 0 }, usageP95: { cpuMilli: 0, memBytes: 0 }, usageMaxSum: { cpuMilli: 0, memBytes: 0 } },
      },
      workers: { vm: { vcpu: 8, ramGiB: 32 }, utilisation: 0.7, byCurrentRequests: need(2), bySuggestedRequests: need(1), byP95: need(1) },
    },
    ...extra,
  };
}

describe("zip and xlsx writer", () => {
  it("has the standard crc", () => {
    expect(crc32(new TextEncoder().encode("123456789"))).toBe(0xcbf43926);
  });

  it("writes a zip that reads back, with UTF-8 names", () => {
    const out = unzip(zip([{ name: "a/b.txt", data: "héllo" }, { name: "ü.csv", data: new Uint8Array([1, 2, 3, 255]) }]));
    expect(Object.keys(out)).toEqual(["a/b.txt", "ü.csv"]);
    expect(out["a/b.txt"]).toBe("héllo");
  });

  it("writes the parts, the strings escaped, numbers as numbers and formulas with their value", () => {
    const b = xlsx(
      [
        {
          name: "Data [1]: x/y",
          widths: [10, 12],
          freezeRows: 1,
          filter: [0, 3],
          rows: [
            [{ v: "A<&>", s: 1 }, { v: "N", s: 1 }],
            [{ v: "q\"uote\u0001" }, { v: 1.25, s: 3 }],
            [{ v: "b" }, { v: 2, s: 3 }],
            [{ v: "Total", s: 5 }, { v: 3.25, f: "SUM(B2:B3)", s: 7 }],
          ],
        },
        { name: "Second", rows: [[{ v: "x" }]] },
      ],
      new Date(2026, 11, 8),
    );
    const f = unzip(b);
    expect(Object.keys(f)).toEqual(["[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels", "xl/styles.xml", "xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml"]);
    expect(f["xl/workbook.xml"]).toContain('<sheet name="Data  1   x y" sheetId="1" r:id="rId1"/>');
    expect(f["xl/workbook.xml"]).toContain('<sheet name="Second" sheetId="2" r:id="rId2"/>');
    expect(f["[Content_Types].xml"]).toContain("/xl/worksheets/sheet2.xml");
    const s1 = f["xl/worksheets/sheet1.xml"]!;
    expect(s1).toContain('<pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/>');
    expect(s1).toContain('<autoFilter ref="A1:B4"/>');
    expect(s1).toContain('<c r="A1" s="1" t="inlineStr"><is><t xml:space="preserve">A&lt;&amp;&gt;</t></is></c>');
    expect(s1).toContain("q&quot;uote</t>"); // the control character is dropped
    expect(s1).toContain('<c r="B2" s="3"><v>1.25</v></c>');
    expect(s1).toContain('<c r="B4" s="7"><f>SUM(B2:B3)</f><v>3.25</v></c>');
    expect(s1).toContain('<col min="1" max="1" width="10" customWidth="1"/>');
    // every tag it opens, it closes: a cheap well-formedness check
    for (const xml of Object.values(f)) {
      const open = [...xml.matchAll(/<([A-Za-z][\w:]*)\b[^>]*?(\/)?>/g)].filter((m) => !m[2]);
      const close = [...xml.matchAll(/<\/([A-Za-z][\w:]*)>/g)];
      expect(open.length).toBe(close.length);
    }
    expect(f["xl/styles.xml"]).toContain('<b/>');
    expect(xmlText("<&>")).toBe("&lt;&amp;&gt;");
  });
});

describe("the odd cells of a sheet", () => {
  it("writes a formula without a style or a value, an empty cell with a style or none, and a number that is not one as 0", () => {
    const f = unzip(
      xlsx([
        {
          name: "///",
          rows: [
            [{ v: "x", f: "A1" }, { v: "", s: 2 }, { v: null }, { v: undefined }, { v: Number.NaN, s: 3 }, { v: Number.POSITIVE_INFINITY, f: "B1" }],
            [],
            [{ v: "after" }],
          ],
        },
      ]),
    );
    const s = f["xl/worksheets/sheet1.xml"]!;
    expect(f["xl/workbook.xml"]).toContain('<sheet name="Sheet" sheetId="1" r:id="rId1"/>');
    expect(s).toContain('<c r="A1"><f>A1</f></c>');
    expect(s).toContain('<c r="B1" s="2"/>');
    expect(s).toContain('<c r="E1" s="3"><v>0</v></c>');
    expect(s).toContain('<c r="F1"><f>B1</f><v>0</v></c>');
    expect(s).not.toContain('r="C1"');
    expect(s).not.toContain('<row r="2">'); // an empty row is left out
    expect(s).toContain('<row r="3">');
    expect(s).not.toContain("<pane"); // no frozen rows, no widths, no filter
    expect(s).not.toContain("<cols>");
    expect(s).not.toContain("<autoFilter");
  });
});

describe("the tables of the export", () => {
  it("lists workloads by namespace with a subtotal after each and a total of all", () => {
    const t = tableOf(data(), "workloads")!;
    expect(t.cols.map((c) => c.head).slice(0, 6)).toEqual(["NAMESPACE", "KIND", "NAME", "CONTAINER", "REPLICAS", "CPU REQUEST (cores)"]);
    const { values, formulas } = resolve(t);
    expect(values.map((r) => r[0] ?? r[2])).toEqual(["blog", "Total blog", "shop", "shop", "Total shop", "Total"]);
    // blog/cms: 3 replicas x 0.5 cores; a container still collecting counts its request as the suggestion
    expect(values[0]![5]).toBe(1.5);
    expect(values[0]![8]).toBe(1.5);
    expect(values[1]![5]).toBe(1.5);
    expect(formulas[1]![5]).toBe("SUM(F2:F2)");
    // shop: api (1 replica) and web (2): 0.5 + 1.0 cores, p95 0.1 + 0.2
    expect(values[4]![5]).toBe(1.5);
    expect(formulas[4]![5]).toBe("SUM(F4:F5)");
    expect(values[5]![5]).toBe(3);
    expect(formulas[5]![5]).toBe("SUM(F2:F2,F4:F5)");
    expect(values[5]![9]).toBe(6); // memory request GiB: 3 + 1 + 2
    // an unset limit is no figure and adds nothing
    expect(values[0]![6]).toBeNull();
  });

  it("gives volumes a row for each claim, the difference as a formula and totals per namespace", () => {
    const t = tableOf(data(), "volumes")!;
    expect(t.cols.map((c) => c.head)).toEqual(["STT", "NAMESPACE", "NAME", "VOLUME", "STORAGECLASS", "STATUS", "SIZE BEFORE (GiB)", "USED (GiB)", "P95 (GiB)", "MAX (GiB)", "GROWTH/DAY (GiB)", "SIZE AFTER (GiB)", "DIFF (GiB)", "VERDICT"]);
    const { values, formulas } = resolve(t);
    expect(values.map((r) => r[1])).toEqual(["blog", "Total blog", "shop", "shop", "Total shop", "Total"]);
    expect(values[0]![12]).toBe(-40);
    expect(formulas[0]![12]).toBe("L2-G2");
    expect(values[4]![6]).toBe(200);
    expect(values[4]![11]).toBe(130);
    expect(formulas[4]![6]).toBe("SUM(G4:G5)");
    expect(values[5]![6]).toBe(250);
    expect(values[5]![11]).toBe(140);
    expect(values[5]![12]).toBe(-110);
    expect(formulas[5]![12]).toBe("L7-G7");
    // STT counts the claims
    expect([0, 2, 3].map((i) => values[i]![0])).toEqual([1, 2, 3]);
  });

  it("makes the nodes, the classes and the projection, and the summary of the parameters", () => {
    const d = data({
      projection: {
        input: { current: "1000", targets: [], perNamespace: [] },
        result: {
          cluster: "default",
          total: { cpuRequest: 3000, cpuP95: 300, cpuSuggested: 360, memRequest: 3 * GI, memP95: GI, memSuggested: 2 * GI, pvcBefore: 250 * GI, pvcAfter: 140 * GI },
          params,
          rows: [{ label: "Q1", users: 2000, factor: 2, totals: { cpuRequest: 6000, cpuP95: 600, cpuSuggested: 720, memRequest: 6 * GI, memP95: 2 * GI, memSuggested: 4 * GI, pvcBefore: 500 * GI, pvcAfter: 280 * GI }, perUser: { cpuMilli: 0.36, memMiB: 2.048, pvcGiB: 0.14 }, workersSuggested: need(1), workersP95: need(1) }],
        } satisfies ProjectionResult,
      },
    });
    expect(tables(d).map((t) => t.name)).toEqual(["Workloads", "Volumes", "Volumes by class", "Nodes", "Projection"]);
    const nodes = resolve(tableOf(d, "nodes")!);
    expect(nodes.values.at(-1)![5]).toBe(8); // vCPU
    expect(nodes.values.at(-1)![6]).toBe(32);
    expect(nodes.values[1]![1]).toBe("NotReady");
    const cls = resolve(tables(d)[2]!);
    expect(cls.values.at(-1)![6]).toBe(-110);
    const proj = resolve(tableOf(d, "projection")!).values;
    expect(proj.map((r) => r[0])).toEqual(["Now", "Q1"]);
    expect(proj[1]!.slice(1, 3)).toEqual([2000, 2]);
    expect(proj[1]![13]).toBe(0.14);
    expect(proj[0]![11]).toBe(0.36); // CPU per user now: 360 m / 1000 users
    const lines = Object.fromEntries(summary(d));
    expect(lines["Period"]).toBe("30d");
    expect(lines["Machine size"]).toBe("8 vCPU / 32 GiB");
    expect(lines["Source of the numbers"]).toBe("prometheus");
    expect(lines["Workers needed: by suggested requests"]).toBe("1 (cpu)");
    expect(lines["Report generated"]).toBe(formatYMDHMS("2026-12-08T10:00:00Z"));
  });

  it("builds the workbook with a sheet for each section and the totals as SUM formulas", () => {
    const f = unzip(xlsxOf(data()));
    expect(f["xl/workbook.xml"]).toMatch(/Summary.*Workloads.*Volumes.*Volumes by class.*Nodes/s);
    const wl = f["xl/worksheets/sheet2.xml"]!;
    expect(wl).toContain('<c r="A1" s="1" t="inlineStr">');
    expect(wl).toContain("<f>SUM(F2:F2,F4:F5)</f><v>3</v>");
    expect(wl).toContain('<pane ySplit="1"');
    expect(wl).toContain("<autoFilter ref=");
    expect(wl).toMatch(/<c r="F2" s="4"><v>1.5<\/v><\/c>/);
    const vol = f["xl/worksheets/sheet3.xml"]!;
    expect(vol).toContain("<f>L2-G2</f><v>-40</v>");
    expect(f["xl/worksheets/sheet1.xml"]).toContain("Cluster");
  });

  it("writes CSV: quoted, CRLF, numbers in the units of the column, and a quote before a formula", () => {
    const d = data();
    d.report.workloads!.rows[0]!.name = "=cmd|' /C calc'!A0";
    d.report.workloads!.rows[1]!.container = 'a,"b"';
    const csv = csvOf(tableOf(d, "workloads")!);
    expect(csv.endsWith("\r\n")).toBe(true);
    const lines = csv.split("\r\n");
    expect(lines[0]).toBe("NAMESPACE,KIND,NAME,CONTAINER,REPLICAS,CPU REQUEST (cores),CPU LIMIT (cores),CPU P95 (cores),CPU SUGGESTED (cores),MEM REQUEST (GiB),MEM LIMIT (GiB),MEM P95 (GiB),MEM MAX (GiB),MEM SUGGESTED (GiB),STATUS");
    expect(csv).toContain("'=cmd|' /C calc'!A0");
    expect(csv).toContain('"a,""b"""');
    expect(lines.find((l) => l.startsWith("Total shop"))).toContain(",1.50,");
    const vol = csvOf(tableOf(d, "volumes")!);
    expect(vol.split("\r\n")[1]).toBe("1,blog,media,pvc-media,fast,Bound,50.0,5.0,5.0,5.0,0.1,10.0,-40.0,over");
  });

  it("zips the CSV of every section with the summary, and names the files", () => {
    const f = unzip(csvZip(data()));
    expect(Object.keys(f)).toEqual(["summary.csv", "workloads.csv", "volumes.csv", "volumes-by-storageclass.csv", "nodes.csv"]);
    expect(f["summary.csv"]!.startsWith("﻿ITEM,VALUE\r\n")).toBe(true);
    expect(fileName("prod/eu", "30d", "xlsx", new Date(2026, 11, 8))).toBe("k9w-sizing-prod-eu-30d-20261208.xlsx");
    expect(fileName("", "7d", "csv", new Date(2026, 0, 5))).toBe("k9w-sizing-default-7d-20260105.csv");
    const one = buildExport("csv-tab", data(), "nodes");
    expect("name" in one && one.name).toBe("k9w-sizing-prod-eu-30d-20261208.csv");
    expect(buildExport("csv-tab", data(), "projection")).toEqual({ error: "the projection has no numbers yet: type the users first" });
  });

  it("has no secret or address in anything it writes", () => {
    const d = data();
    const all = Object.values(unzip(xlsxOf(d))).join("\n") + Object.values(unzip(csvZip(d))).join("\n");
    expect(all.match(/secret|token|password|bearer|https?:\/\/(?!schemas\.openxmlformats)/i)?.[0]).toBeUndefined();
  });

  it("leaves out a section the source cannot answer and says why in the summary", () => {
    const d = data();
    d.report.nodes = { available: false, message: "needs Prometheus: node metrics", usageAvailable: false, podsKnown: false, rows: [], total: d.report.nodes!.total };
    expect(tables(d).map((t) => t.name)).not.toContain("Nodes");
    expect(summary(d)).toContainEqual(["Nodes: not available", "needs Prometheus: node metrics"]);
    expect(summary(d)).toContainEqual(["Not read", "pods: forbidden in kube-system"]);
  });
});

describe("the odd rows of a report", () => {
  it("leaves a formula it does not know as it is, and sums over a whole block past 250 groups", () => {
    const odd: Table = { name: "T", file: "t.csv", cols: [{ head: "A", type: "int", sum: true }, { head: "B", type: "int" }], rows: [{ cells: [1, 2], formula: { 1: "SUM(A{r})" } }], widths: [5, 5] };
    expect(resolve(odd).values[0]).toEqual([1, 2]);
    const rows: Table["rows"] = [];
    for (let i = 0; i < 251; i++) rows.push({ cells: [1] }, { kind: "sub", cells: ["sub"] });
    rows.push({ kind: "total", cells: ["Total"] });
    const big = resolve({ name: "T", file: "t.csv", cols: [{ head: "A", type: "int", sum: true }], rows, widths: [5] });
    expect(big.formulas.at(-1)![0]).toBe("SUBTOTAL(9,A2:A503)");
    expect(big.values.at(-1)![0]).toBe(251);
    // a total with nothing above it, and a column with no figure at all
    const none = resolve({ name: "T", file: "t.csv", cols: [{ head: "A", type: "int", sum: true }], rows: [{ kind: "total", cells: ["Total"] }, { cells: [null] }, { kind: "sub", cells: ["s"] }], widths: [5] });
    expect(none.values.map((r) => r[0])).toEqual(["Total", null, "s"]);
  });

  it("writes a workload without a request, a replica or a sample, an init container, a volume without a class", () => {
    const d = data();
    const w = d.report.workloads!;
    const lone = { ...app("zz", "lone", -1, "collecting"), init: true, current: { cpuRequest: -1, cpuLimit: 300, memRequest: -1, memLimit: GI }, usage: { cpuP95: 0, memP95: 0, memMax: 0, hours: 0 }, suggested: { cpuRequest: -1, cpuLimit: -1, memRequest: -1, memLimit: -1 } };
    const bare = { ...lone, name: "bare", init: false, replicas: 2, current: { cpuRequest: -1, cpuLimit: -1, memRequest: -1, memLimit: -1 } };
    w.rows = [{ ...lone, container: "zeta", init: false }, lone, bare, { ...app("zz", "idle", 2, "ok"), suggested: { cpuRequest: -1, cpuLimit: -1, memRequest: -1, memLimit: -1 } }];
    const wl = resolve(tableOf(d, "workloads")!).values;
    // sorted: bare, idle, lone
    expect(wl[0]!.slice(5, 9)).toEqual([null, null, null, 0]); // nothing set and nobody sampled: no suggestion to count
    expect(wl[1]!.slice(5, 9)).toEqual([1, null, 0.2, 0]); // a suggestion of -1 counts as none
    expect(wl[1]![14]).toBe("ok");
    expect(wl[2]![3]).toBe("app (init)");
    expect(wl[2]!.slice(5, 9)).toEqual([null, 0, null, 0]); // no replicas: nothing to add up
    expect(wl[3]![3]).toBe("zeta"); // the same workload: by container
    const v = d.report.pvcs!;
    v.rows = [{ ...pvc("a", "x", 0, 0, 0, "no-data"), volume: undefined, storageClass: "", phase: "", usage: undefined, growthSource: "none" }, { ...pvc("a", "y", 10, 5, 12, "ok"), growthSource: "none" }];
    v.byStorageClass = [{ key: "", count: 2, noData: 1, beforeBytes: 10 * GI, afterBytes: 12 * GI, usedBytes: 5 * GI }];
    const vol = resolve(tableOf(d, "volumes")!).values;
    expect(vol[0]!.slice(3, 13)).toEqual([null, null, null, null, null, null, null, null, 0, 0]);
    expect(vol[1]![10]).toBeNull(); // no growth source: no growth figure
    expect(resolve(tables(d).find((t) => t.name === "Volumes by class")!).values[0]![0]).toBe("(none)");
  });

  it("writes nodes that are drained or fully known, a report with no machine size, no workers and no projection", () => {
    const d = data({ namespace: "shop", opts: { headroom: "", horizon: "", vcpu: "", ramGiB: "", target: "" } });
    const res = { cpuMilli: 4000, memBytes: 16 * GI };
    d.report.nodes!.rows = [{ name: "n1", roles: [], ready: true, unschedulable: true, capacity: { ...res, diskBytes: 0 }, allocatable: { ...res, diskBytes: 0 }, pods: 0, requests: { cpuMilli: 1000, memBytes: GI }, limits: { cpuMilli: 2000, memBytes: 2 * GI }, usage: { source: "x", cpuP95: 500, cpuMax: 900, memP95: GI, memMax: 2 * GI } }];
    delete d.report.workers;
    delete d.report.errors;
    const n = resolve(tableOf(d, "nodes")!).values[0]!;
    expect(n.slice(0, 5)).toEqual(["n1", "Ready,SchedulingDisabled", null, null, null]);
    expect(n.slice(7, 16)).toEqual([1, 2, 1, 2, 0.5, 0.9, 1, 2, 0]);
    const lines = Object.fromEntries(summary(d));
    expect(lines["Namespace"]).toBe("shop");
    expect(lines["Machine size"]).toBe("not set");
    expect(lines["Workers needed: by p95"]).toBeUndefined();
    expect(lines["Not read"]).toBeUndefined();
    // Workers with no limit named
    d.report.workers = { vm: { vcpu: 8, ramGiB: 32 }, utilisation: 0.7, byCurrentRequests: { byCpu: 0, byMem: 0, nodes: 0, limit: "" }, bySuggestedRequests: need(1), byP95: need(1) };
    expect(Object.fromEntries(summary(d))["Workers needed: by requests"]).toBe("0");
    // the projection of nobody now, a row without workers
    const result: ProjectionResult = { cluster: "c", total: { cpuRequest: 0, cpuP95: 0, cpuSuggested: 0, memRequest: 0, memP95: 0, memSuggested: 0, pvcBefore: 0, pvcAfter: 0 }, params, rows: [{ label: "Q1", users: 5, factor: 1, totals: { cpuRequest: 0, cpuP95: 0, cpuSuggested: 0, memRequest: 0, memP95: 0, memSuggested: 0, pvcBefore: 0, pvcAfter: 0 }, perUser: { cpuMilli: 0, memMiB: 0, pvcGiB: 0 } }] };
    d.projection = { input: { current: "", targets: [], perNamespace: [] }, result };
    const proj = resolve(tableOf(d, "projection")!).values;
    expect(proj[0]!.slice(0, 2)).toEqual(["Now", 0]);
    expect(proj[0]![11]).toBe(0);
    expect(proj[1]!.slice(14)).toEqual([null, null]);
  });

  it("quotes a text that could run as a formula, and writes the cells of any type", () => {
    const t: Table = {
      name: "T",
      file: "t.csv",
      cols: [{ head: "-name", type: "text" }, { head: "N", type: "num" }, { head: "G", type: "gib" }, { head: "C", type: "cores" }],
      rows: [
        { cells: ["-x", 1.5, 1.25, 1.256] },
        { cells: ["-5", 2, null, ""] },
        { cells: ["@a", 3, 2, 3] },
        { cells: ["plain", null, 0, 0] },
      ],
      widths: [5, 5, 5, 5],
    };
    expect(csvOf(t).split("\r\n")).toEqual(["'-name,N,G,C", "'-x,1.5,1.3,1.26", "-5,2,,", "'@a,3,2.0,3.00", "plain,,0.0,0.00", ""]);
    // nothing to write for a tab the report lacks
    const d = data();
    d.report.nodes = { ...d.report.nodes!, available: false };
    expect(buildExport("csv-tab", d, "nodes")).toEqual({ error: "this tab has nothing to export" });
    expect(fileName("///", "7d", "csv", new Date(2026, 0, 5))).toBe("k9w-sizing-default-7d-20260105.csv");
    // each kind of export names its file and says its type; without a time it is now
    const x = buildExport("xlsx", d, "workloads") as { name: string; mime: string; bytes: Uint8Array };
    expect(x.name).toMatch(/^k9w-sizing-prod-eu-30d-\d{8}\.xlsx$/);
    expect(x.mime).toContain("spreadsheetml");
    expect(Object.keys(unzip(x.bytes))).toContain("xl/workbook.xml");
    const all = buildExport("csv-all", { ...d, now: undefined }, "workloads") as { name: string; mime: string; bytes: Uint8Array };
    expect(all.name).toMatch(/\.zip$/);
    expect(all.mime).toBe("application/zip");
    expect(Object.keys(unzip(all.bytes))[0]).toBe("summary.csv");
    // a sheet with no rows at all still has a header
    const none = data();
    none.report = { period: "7d", source: "none", params, generatedAt: "x", workloads: { available: true, minHours: 24, coveredHours: 0, rows: [], byNamespace: [], total: tot } };
    expect(resolve(tableOf(none, "workloads")!).values).toEqual([]);
    expect(unzip(xlsxOf(none))["xl/workbook.xml"]).toContain("Workloads");
  });
});

describe("export of a report with nothing in it", () => {
  it("has its columns and no total row", () => {
    const d = data();
    d.report.pvcs = { ...d.report.pvcs!, rows: [], byStorageClass: [] };
    d.report.nodes = { ...d.report.nodes!, rows: [] };
    const empty = tables(d).filter((t) => t.name === "Volumes" || t.name === "Volumes by class" || t.name === "Nodes");
    expect(empty.map((t) => [t.rows.length, t.cols.length > 0])).toEqual([[0, true], [0, true], [0, true]]);
  });

  it("leaves out the workloads the source could not give", () => {
    const d = data();
    d.report.workloads = { ...d.report.workloads!, available: false, message: "no metrics source" };
    expect(tables(d).map((t) => t.name)).not.toContain("Workloads");
    expect(summary(d)).toContainEqual(["Workloads: not available", "no metrics source"]);
    expect(summary(d).some(([k]) => k === "Workloads: containers")).toBe(false);
  });
});

describe("row formulas over cells without a number", () => {
  it("count them as zero", () => {
    const formula = { 2: "A{r}-B{r}" };
    const out = resolve({ name: "T", file: "t.csv", cols: [{ head: "A" }, { head: "B" }, { head: "D" }] as never, rows: [{ cells: ["-", 2], formula }, { cells: [5, null], formula }], widths: [5, 5, 5] });
    expect(out.values.map((r) => r[2])).toEqual([-2, 5]);
  });
});
