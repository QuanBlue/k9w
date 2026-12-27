// Security check (:security): API client, contract types (internal/secscan/model.go),
// worst-first sorting, safe text formatting, CVE URL validation, and table rows.
// Kept out of the initial bundle (lazy chunk).

import { request } from "./api";
import type { Registry, ResourceInfo } from "./resources";
import { CLUSTER_NS, type Route } from "./router";
import type { RowState } from "./table/status";
import { visible } from "./text/visible";
import { formatYMDHM } from "./timezone";
import type { Col, Row } from "./ws/protocol";

export type Severity = "critical" | "high" | "medium" | "low";
export type Category = "endpoint" | "image" | "config" | "access";
export type Exposure = "public" | "possible" | "cluster" | "";

export const SEVERITIES: readonly Severity[] = ["critical", "high", "medium", "low"];
export const MAX_FINDINGS = 3000;
export const MAX_CVES = 50;
export const MAX_ACCEPT_DAYS = 180;

export interface ObjectRef {
  group?: string;
  kind: string;
  namespace?: string;
  name: string;
}

export interface Endpoint {
  service: string;
  port: number;
  path: string;
  publicPath?: string;
  status: number;
  fingerprint: string;
  via?: ObjectRef[];
}

export interface CVE {
  id: string;
  package: string;
  installed?: string;
  fixed?: string;
  severity: Severity;
  cvss?: number;
  epss?: number | null;
  kev?: boolean;
}

export interface SecImage {
  ref: string;
  digest?: string;
  source: string;
  scanned: string;
  counts?: Record<string, number>;
  fixable: number;
  cves?: CVE[];
  usedBy?: ObjectRef[];
}

export interface Acceptance {
  by: string;
  at: string;
  until: string;
  reason: string;
}

export interface Finding {
  id: string;
  rule: string;
  category: Category;
  severity: Severity;
  exposure?: Exposure;
  confirmed: boolean;
  object: ObjectRef;
  container?: string;
  title: string;
  evidence?: string[];
  endpoint?: Endpoint;
  image?: SecImage;
  rotate?: ObjectRef[];
  firstSeen: string;
  lastSeen: string;
  accepted?: Acceptance;
}

export interface Gap {
  category: Category;
  code: string;
  text: string;
  object?: ObjectRef;
  count?: number;
}

export interface Advice {
  rule: string;
  risk: string;
  fix: string;
  sample?: string;
  verify?: string;
}

export interface SecurityReport {
  state: "never" | "running" | "ok" | "failed" | string;
  error?: string;
  started?: string;
  finished?: string;
  next?: string;
  /** While a scan runs: the phase, and how many endpoints of it are checked. */
  progress?: { phase: string; done?: number; total?: number };
  /** Seconds the last finished scan needed. */
  took?: number;
  findings: Finding[];
  resolved?: Finding[];
  gaps: Gap[];
  checked: Record<string, number>;
  advice: Record<string, Advice>;
  truncated?: number;
  canScan: boolean;
}

export interface SecurityAdmin {
  cluster?: string;
  enabled: boolean;
  enabledSource?: "web" | "deployment" | "helm" | "default";
  deploymentEnabled?: boolean;
  writable?: boolean;
  helmWarning?: string;
}

export type SecurityTab = "all" | "endpoint" | "image" | "config" | "access" | "accepted" | "resolved";

export const SECURITY_TABS: readonly { id: SecurityTab; title: string }[] = [
  { id: "all", title: "All" },
  { id: "endpoint", title: "Endpoints" },
  { id: "image", title: "Images" },
  { id: "config", title: "Settings" },
  { id: "access", title: "Access" },
  { id: "accepted", title: "Accepted" },
  { id: "resolved", title: "Resolved" },
];

export const SECURITY_COLS: Col[] = [
  { name: "SEVERITY", priority: 0, fixed: true },
  { name: "TITLE", priority: 0 },
  { name: "OBJECT", priority: 0 },
  { name: "EXPOSURE", priority: 0 },
  { name: "FIRST SEEN", priority: 0 },
  { name: "CATEGORY", priority: 1 },
  { name: "RULE", priority: 1 },
];

export const EXPOSURE_PUBLIC_TEXT = "Public by configuration, not tested from outside";
export const EXPOSURE_POSSIBLE_TEXT = "Possible public exposure by configuration, not tested from outside";
export const EXPOSURE_CLUSTER_TEXT = "Cluster only by configuration, not tested from outside";
export const EXPOSURE_NONE_TEXT = "No network exposure";

// ---- API ----

export interface SecurityReqOpts {
  background?: boolean;
  signal?: AbortSignal;
}

export function getSecurityReport(o: SecurityReqOpts = {}): Promise<SecurityReport> {
  return request<SecurityReport>("/api/security", o);
}

export function triggerSecurityScan(): Promise<{ state: string }> {
  return request<{ state: string }>("/api/security/scan", { method: "POST" });
}

export function acceptSecurityFinding(id: string, body: { reason: string; days: number }): Promise<Acceptance> {
  return request<Acceptance>(`/api/security/accepted/${encodeURIComponent(id)}`, {
    method: "PUT",
    body,
  });
}

export function endSecurityAcceptance(id: string): Promise<void> {
  return request<void>(`/api/security/accepted/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
}

export const getClusterSecurity = (id: string) =>
  request<SecurityAdmin>(`/api/admin/clusters/${encodeURIComponent(id)}/security`);

export const putClusterSecurity = (id: string, body: { enabled: boolean }) =>
  request<SecurityAdmin>(`/api/admin/clusters/${encodeURIComponent(id)}/security`, { method: "PUT", body });

// ---- Safe text & CVE link validation ----

/** Untrusted cluster strings are rendered as plain text with invisible/bidi characters exposed. */
export function safeText(s: string | undefined | null): string {
  return visible(String(s ?? ""));
}

const CVE_ID_RE = /^CVE-\d{4}-\d{4,}$/;

/** Strict format check before linking to NVD; rejects everything else (scripts, paths, non-CVE ids). */
export function validCveId(id: string): boolean {
  return CVE_ID_RE.test(id);
}

/** Returns the NVD detail URL only when the CVE ID matches the strict format, otherwise null. */
export function cveUrl(id: string): string | null {
  return validCveId(id) ? `https://nvd.nist.gov/vuln/detail/${id}` : null;
}

// ---- Severity, exposure, category formatting ----

const SEV_RANK: Record<Severity, number> = { critical: 0, high: 1, medium: 2, low: 3 };
const EXP_RANK: Record<string, number> = { public: 0, possible: 1, cluster: 2, "": 3 };

export function severityRank(s: Severity | string): number {
  return Object.hasOwn(SEV_RANK, s) ? SEV_RANK[s as Severity] : 9;
}

export function exposureRank(e: Exposure | string | undefined): number {
  const exposure = e ?? "";
  return Object.hasOwn(EXP_RANK, exposure) ? EXP_RANK[exposure]! : 9;
}

/** Text label with distinct prefix symbol so colour is never the only sign of severity. */
export function severityBadge(s: Severity | string): string {
  switch (s) {
    case "critical":
      return "[!] CRIT";
    case "high":
      return "[^] HIGH";
    case "medium":
      return "[-] MED";
    case "low":
      return "[.] LOW";
    default:
      return safeText(s).toUpperCase() || "UNKNOWN";
  }
}

export function severityShort(s: Severity | string): string {
  switch (s) {
    case "critical":
      return "CRIT";
    case "high":
      return "HIGH";
    case "medium":
      return "MED";
    case "low":
      return "LOW";
    default:
      return safeText(s).toUpperCase() || "-";
  }
}

export function severityClass(s: Severity | string): string {
  switch (s) {
    case "critical":
      return "sec-sev-critical";
    case "high":
      return "sec-sev-high";
    case "medium":
      return "sec-sev-medium";
    case "low":
      return "sec-sev-low";
    default:
      return "sec-sev-low";
  }
}

export function findingRowState(f: Finding | undefined): RowState | undefined {
  if (!f || f.accepted) return undefined;
  if (f.severity === "critical") return "st-err";
  return undefined;
}

export function exposureShort(e: Exposure | undefined): string {
  switch (e) {
    case "public":
      return "Public (config)";
    case "possible":
      return "Possible (config)";
    case "cluster":
      return "Cluster";
    default:
      return "-";
  }
}

export function exposureDetail(e: Exposure | undefined): string {
  switch (e) {
    case "public":
      return EXPOSURE_PUBLIC_TEXT;
    case "possible":
      return EXPOSURE_POSSIBLE_TEXT;
    case "cluster":
      return EXPOSURE_CLUSTER_TEXT;
    default:
      return EXPOSURE_NONE_TEXT;
  }
}

export function categoryLabel(c: Category | string): string {
  switch (c) {
    case "endpoint":
      return "Endpoints";
    case "image":
      return "Images";
    case "config":
      return "Settings";
    case "access":
      return "Access";
    default:
      return safeText(c);
  }
}

export function formatObjectRef(ref: ObjectRef): string {
  const kind = safeText(ref.kind);
  const name = safeText(ref.name);
  const ns = ref.namespace ? safeText(ref.namespace) : "";
  return ns ? `${kind} ${ns}/${name}` : `${kind} ${name}`;
}

export function formatObjectCell(ref: ObjectRef, container?: string): string {
  const ns = ref.namespace ? `${safeText(ref.namespace)}/` : "";
  const base = `${safeText(ref.kind)} ${ns}${safeText(ref.name)}`;
  return container ? `${base} (${safeText(container)})` : base;
}

export function formatEpss(epss: number | null | undefined): string {
  if (epss === null || epss === undefined || !Number.isFinite(epss)) return "-";
  return `${(epss * 100).toFixed(1)}%`;
}

export function formatTimestamp(iso: string | undefined): string {
  if (!iso) return "-";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return safeText(iso);
  return formatYMDHM(d.getTime());
}

export function formatRelativeAge(iso: string | undefined, nowMs = Date.now()): string {
  if (!iso) return "-";
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return safeText(iso);
  const sec = Math.max(0, Math.floor((nowMs - t) / 1000));
  if (sec < 60) return `${sec}s`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m`;
  const hr = Math.floor(min / 60);
  if (hr < 48) return `${hr}h`;
  const days = Math.floor(hr / 24);
  return `${days}d`;
}

// ---- Sorting, filtering, counts & table rows ----

/** Worst first: severity, confirmed, widest exposure, oldest/newest first seen, then title and id. */
export function compareFindings(a: Finding, b: Finding): number {
  const s = severityRank(a.severity) - severityRank(b.severity);
  if (s !== 0) return s;
  if (a.confirmed !== b.confirmed) return a.confirmed ? -1 : 1;
  const e = exposureRank(a.exposure) - exposureRank(b.exposure);
  if (e !== 0) return e;
  const ta = Date.parse(a.firstSeen) || 0;
  const tb = Date.parse(b.firstSeen) || 0;
  if (ta !== tb) return tb - ta;
  if (a.title !== b.title) return a.title < b.title ? -1 : 1;
  return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
}

/** Counts of active (non-accepted) findings per severity. */
export function severityCounts(findings: readonly Finding[] | undefined): Record<Severity, number> {
  const counts: Record<Severity, number> = { critical: 0, high: 0, medium: 0, low: 0 };
  for (const f of findings ?? []) {
    if (f.accepted) continue;
    if (Object.hasOwn(counts, f.severity)) counts[f.severity]++;
  }
  return counts;
}

export function tabCounts(report: SecurityReport | null): Record<SecurityTab, number> {
  const out: Record<SecurityTab, number> = {
    all: 0,
    endpoint: 0,
    image: 0,
    config: 0,
    access: 0,
    accepted: 0,
    resolved: report?.resolved?.length ?? 0,
  };
  for (const f of report?.findings ?? []) {
    if (f.accepted) {
      out.accepted++;
      continue;
    }
    out.all++;
    if (f.category === "endpoint") out.endpoint++;
    else if (f.category === "image") out.image++;
    else if (f.category === "config") out.config++;
    else if (f.category === "access") out.access++;
  }
  return out;
}

export function findingsForTab(report: SecurityReport | null, tab: SecurityTab, sevFilter: Severity | "" = ""): Finding[] {
  if (!report) return [];
  let list: Finding[];
  if (tab === "resolved") {
    list = [...(report.resolved ?? [])];
  } else if (tab === "accepted") {
    list = (report.findings ?? []).filter((f) => !!f.accepted);
  } else if (tab === "all") {
    list = (report.findings ?? []).filter((f) => !f.accepted);
  } else {
    list = (report.findings ?? []).filter((f) => !f.accepted && f.category === tab);
  }
  if (sevFilter) list = list.filter((f) => f.severity === sevFilter);
  return list.sort(compareFindings);
}

export function buildSecurityRows(findings: readonly Finding[], nowMs = Date.now()): Row[] {
  return findings.map((f, i) => {
    const sevCell = severityBadge(f.severity);
    const titleCell = safeText(f.title);
    const objCell = formatObjectCell(f.object, f.container);
    const expCell = exposureShort(f.exposure);
    const seenCell = formatRelativeAge(f.firstSeen, nowMs);
    const catCell = categoryLabel(f.category);
    const ruleCell = safeText(f.rule);
    const epoch = Date.parse(f.firstSeen);
    const epochKey = Number.isNaN(epoch) ? "000000000000000" : String(epoch).padStart(15, "0");
    return {
      uid: f.id,
      ns: "",
      // Zero-padded worst-first rank keeps the default table order worst first while keeping title searchable.
      name: `${String(i).padStart(5, "0")}\u0000${titleCell}`,
      cells: [sevCell, titleCell, objCell, expCell, seenCell, catCell, ruleCell],
      sortText: {
        0: `${severityRank(f.severity)}:${f.confirmed ? "0" : "1"}:${exposureRank(f.exposure)}`,
        1: titleCell.toLowerCase(),
        2: objCell.toLowerCase(),
        3: `${exposureRank(f.exposure)}:${f.exposure ?? ""}`,
        4: epochKey,
        5: catCell.toLowerCase(),
        6: ruleCell.toLowerCase(),
      },
    };
  });
}

const REF_SEVERITY: Record<Severity, string> = { critical: "CRIT", high: "HIGH", medium: "MED", low: "LOW" };

/** Which finding a question to the assistant is about, as the server writes it in the history. */
export function findingRef(f: Finding): string {
  const object = f.object.namespace ? `${f.object.namespace}/${f.object.name}` : f.object.name;
  return safeText(`${REF_SEVERITY[f.severity] ?? ""} ${f.title} · ${f.object.kind} ${object} · #${f.id.slice(0, 8)}`);
}

/** A sample with the finding's public path in it; an unusual path stays a placeholder. */
export function sampleFor(sample: string, f: Finding): string {
  const path = f.endpoint?.publicPath || f.endpoint?.path || "";
  return /^\/[A-Za-z0-9_.~/-]*$/.test(path) ? sample.replaceAll("<public path>", path) : sample;
}

// ---- One row for one problem ----

export const GROUP_PREFIX = "g:";

/** Findings of one severity and title are one problem on several objects. */
export function groupKey(f: Finding): string {
  return `${GROUP_PREFIX}${f.severity}:${f.title}`;
}

/** The groups of an already sorted list, in the order of their first finding. */
export function groupFindings(findings: readonly Finding[]): Map<string, Finding[]> {
  const out = new Map<string, Finding[]>();
  for (const f of findings) {
    const key = groupKey(f);
    const group = out.get(key);
    if (group) group.push(f);
    else out.set(key, [f]);
  }
  return out;
}

/** The full set of current report problems, including accepted risks, worst first. */
export function reportProblems(report: SecurityReport): Finding[][] {
  return [...groupFindings([...(report.findings ?? [])].sort(compareFindings)).values()];
}

const NAMED_OBJECTS = 3;

function groupObjects(group: readonly Finding[]): string {
  const names = [...new Set(group.map((f) => safeText(f.object.namespace ? `${f.object.namespace}/${f.object.name}` : f.object.name)))];
  const more = names.length > NAMED_OBJECTS ? ", …" : "";
  return `${group.length} findings · ${names.slice(0, NAMED_OBJECTS).join(", ")}${more}`;
}

/**
 * A tree: a group of one stays the row of its finding; a larger one says how many and where, and
 * when expanded has a row for each of its findings under it.
 */
export function buildGroupedRows(findings: readonly Finding[], expanded: ReadonlySet<string> = new Set(), nowMs = Date.now()): Row[] {
  const groups = [...groupFindings(findings)];
  const rows = buildSecurityRows(
    groups.map(([, group]) => group[0]!),
    nowMs,
  );
  const children: Row[] = [];
  groups.forEach(([key, group], i) => {
    const row = rows[i]!;
    if (group.length < 2) {
      return;
    }
    const worst = group.reduce((a, b) => (exposureRank(b.exposure) < exposureRank(a.exposure) ? b : a));
    const newest = group.reduce((a, b) => ((Date.parse(b.firstSeen) || 0) > (Date.parse(a.firstSeen) || 0) ? b : a));
    const own = buildSecurityRows([newest], nowMs)[0]!;
    const objects = groupObjects(group);
    const open = expanded.has(key);
    row.uid = key;
    row.cells[1] = `${open ? "▾" : "▸"} ${row.cells[1] as string}`;
    row.cells[2] = objects;
    row.cells[3] = exposureShort(worst.exposure);
    row.cells[4] = own.cells[4]!;
    row.sortText = { ...row.sortText, 2: objects.toLowerCase(), 3: `${exposureRank(worst.exposure)}:${worst.exposure ?? ""}`, 4: own.sortText![4]! };
    if (!open) return;
    buildSecurityRows(group, nowMs).forEach((child, at) => {
      const finding = group[at]!;
      const name = safeText(finding.container ? `${finding.object.name} (${finding.container})` : finding.object.name);
      child.parent = key;
      child.cells[0] = "";
      // The tree lines are drawn by CSS, so they are not in the text the filter and sort read.
      child.cells[1] = name;
      children.push(child);
    });
  });
  return [...rows, ...children];
}

// ---- Checked / gaps / empty state wording (never claims "secure") ----

const CHECKED_ORDER = ["workloads", "services", "routes", "probes", "images"];

export function checkedCounts(checked: Record<string, number> | undefined): [key: string, count: number][] {
  if (!checked) return [];
  const keys = [
    ...CHECKED_ORDER.filter((k) => typeof checked[k] === "number"),
    ...Object.keys(checked)
      .filter((k) => !CHECKED_ORDER.includes(k) && typeof checked[k] === "number")
      .sort(),
  ];
  return keys.map((key) => [key, checked[key]!]);
}

export function formatCheckedSummary(checked: Record<string, number> | undefined): string {
  return checkedCounts(checked).map(([key, count]) => `${count} ${safeText(key)}`).join(", ") || "nothing checked yet";
}

export function formatGapsBrief(gaps: readonly Gap[] | undefined): string {
  if (!gaps || gaps.length === 0) {
    return "No scan gaps recorded; k9w does not test from outside the cluster and cannot see rules at an external proxy.";
  }
  const shown = gaps.slice(0, 3).map((g) => `${categoryLabel(g.category)}: ${safeText(g.text)}`);
  const extra = gaps.length > 3 ? ` (+${gaps.length - 3} more)` : "";
  return `Not checked (${gaps.length}): ${shown.join("; ")}${extra}`;
}

/** The phases of a scan, in the order the server runs them, with where each starts on the bar. */
export const SCAN_STEPS = [
  { phase: "inventory", title: "Workloads and services", from: 5 },
  { phase: "settings", title: "Settings and rights", from: 20 },
  { phase: "endpoints", title: "Endpoints", from: 30 },
  { phase: "images", title: "Image reports", from: 92 },
];

export function formatDuration(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, "0")}s`;
}

export interface ScanProgress {
  /** 0 to 99: only a finished scan is 100. */
  percent: number;
  /** Index in SCAN_STEPS, -1 before the first one is told. */
  step: number;
  label: string;
  time: string;
}

export function scanProgress(report: SecurityReport, now: number): ScanProgress {
  const p = report.progress;
  const step = SCAN_STEPS.findIndex((s) => s.phase === p?.phase);
  let percent = step < 0 ? 1 : SCAN_STEPS[step]!.from;
  let label = step < 0 ? "Starting…" : `Step ${step + 1}/${SCAN_STEPS.length} · ${SCAN_STEPS[step]!.title}`;
  if (p?.phase === "endpoints" && p.total) {
    const done = Math.min(p.done ?? 0, p.total);
    percent += Math.round(((SCAN_STEPS[3]!.from - percent) * done) / p.total);
    label += ` ${done}/${p.total}`;
  }
  const started = Date.parse(report.started ?? "");
  const parts: string[] = [];
  if (!Number.isNaN(started)) parts.push(`${formatDuration((now - started) / 1000)} elapsed`);
  if (report.took) parts.push(`last scan took ${formatDuration(report.took)}`);
  return { percent, step, label, time: parts.join(" · ") };
}

export function emptySecurityText(
  report: SecurityReport | null,
  tab: SecurityTab,
  sevFilter: Severity | "",
): { text: string; hint: string } {
  if (!report || report.state === "never") {
    return {
      text: "No security scan has run yet",
      hint: report?.canScan
        ? "Press s or click Scan to run the first check. Until a scan runs, nothing has been checked."
        : "Waiting for the scheduled scan or a super-admin to start one. Nothing has been checked yet.",
    };
  }
  if (tab === "accepted") {
    return {
      text: "No accepted risks",
      hint: "Findings accepted with a reason and end date appear here while active.",
    };
  }
  if (tab === "resolved") {
    return {
      text: "No findings resolved in the last 7 days",
      hint: "Findings that disappear in a later scan stay listed here for 7 days.",
    };
  }
  if (report.state === "running") {
    return {
      text: "Scanning the cluster…",
      hint: "Findings appear here when the scan finishes. You can leave this page; the scan goes on.",
    };
  }
  const checkedStr = formatCheckedSummary(report.checked);
  const gapsStr = formatGapsBrief(report.gaps);
  if (sevFilter) {
    return {
      text: `No ${sevFilter} findings in ${SECURITY_TABS.find((t) => t.id === tab)?.title ?? tab}`,
      hint: `Checked: ${checkedStr}. ${gapsStr} Clear the severity filter to see other findings.`,
    };
  }
  const scope = tab === "all" ? "this scan" : categoryLabel(tab);
  return {
    text: `No findings reported for ${scope} (this does not mean the cluster is secure)`,
    hint: `Checked: ${checkedStr}. ${gapsStr}`,
  };
}

// ---- Navigation to Kubernetes objects ----

/** Resolves an ObjectRef to a ResourceInfo in the cluster's API registry. */
export function resolveObjectResource(ref: ObjectRef, reg: Registry): ResourceInfo | undefined {
  const kind = ref.kind.trim().toLowerCase();
  const group = (ref.group ?? "").trim().toLowerCase();
  if (!kind) return undefined;
  const exact = reg.list.find((r) => r.kind.toLowerCase() === kind && r.group.toLowerCase() === group);
  if (exact) return exact;
  if (group === "") {
    const core = reg.list.find((r) => r.kind.toLowerCase() === kind && r.group === "");
    if (core) return core;
  }
  const byKind = reg.list.find((r) => r.kind.toLowerCase() === kind);
  if (byKind) return byKind;
  const hit = reg.resolve(group ? `${kind}.${group}` : kind);
  return hit && "ok" in hit ? hit.ok : undefined;
}

export function routeForObjectRef(ref: ObjectRef, reg: Registry, view: "describe" | "edit" = "describe"): Route | null {
  if (!ref.name) return null;
  const res = resolveObjectResource(ref, reg);
  if (!res) return null;
  const ns = res.namespaced ? ref.namespace || "default" : CLUSTER_NS;
  return { ns, resource: res.urlName, name: ref.name, view };
}

// ---- Acceptance dialog validation ----

export function acceptProblem(reason: string, daysStr: string): string {
  const r = reason.trim();
  if (!r) return "enter a reason for accepting this risk";
  if (r.length > 500) return "reason must be at most 500 characters";
  if (!/^\d+$/.test(daysStr.trim())) return `days must be a whole number from 1 to ${MAX_ACCEPT_DAYS}`;
  const d = Number(daysStr.trim());
  if (!Number.isInteger(d) || d < 1 || d > MAX_ACCEPT_DAYS) {
    return `days must be between 1 and ${MAX_ACCEPT_DAYS}`;
  }
  return "";
}

export function nextSeverityFilter(cur: Severity | ""): Severity | "" {
  if (cur === "") return "critical";
  const i = SEVERITIES.indexOf(cur);
  return i < 0 || i === SEVERITIES.length - 1 ? "" : SEVERITIES[i + 1]!;
}
