// The report sections and labels shared by the HTML and Word exports.
import {
  categoryLabel,
  compareFindings,
  cveUrl,
  exposureRank,
  exposureShort,
  checkedCounts,
  formatEpss,
  formatObjectCell,
  formatObjectRef,
  reportProblems,
  safeText,
  sampleFor,
  SEVERITIES,
  severityCounts,
  type Finding,
  type ObjectRef,
  type SecurityReport,
  type Severity,
} from "./security";
import { parseBlocks, type Inline as MarkdownInline, type Block as MarkdownBlock } from "./ai/render";
import type { AnalysisResult, ReportAnalysis } from "./securityReportAnalysis";
import { xmlText } from "./xml";

export const REPORT_TITLE = "Security check report";
export const REPORT_TAGLINE = "Kubernetes web console";
export type SeverityPalette = readonly [text: string, fill: string];

export const SEVERITY_INK: Record<Severity, SeverityPalette> = {
  critical: ["B91C1C", "FEE2E2"],
  high: ["C2410C", "FFEDD5"],
  medium: ["854D0E", "FEF9C3"],
  low: ["444444", "EEEEEE"],
};

/** Text and fill for a problem header. */
export const SEVERITY_SOLID: Record<Severity, SeverityPalette> = {
  critical: ["FFFFFF", "DC2626"],
  high: ["FFFFFF", "F97316"],
  medium: ["FFFFFF", "EAB308"],
  low: ["FFFFFF", "666666"],
};

/** The k9w-light tokens from styles.css, shared by both report formats. */
export const REPORT_LIGHT = {
  bg: "F4F1EA",
  text: "262A30",
  title: "08737A",
  border: "728DAA",
  logo: "BB480C",
  dim: "60666F",
  sep: "DCD6C8",
  "input-bg": "FCFBF8",
  "input-border": "8B8F96",
  "menu-key": "2A62A8",
  "info-label": "8F5420",
  "hit-bg": "FBDF8A",
  "hit-fg": "262A30",
  "cursor-fg": "FFFFFF",
};

export interface ReportMeta {
  cluster: string;
  exportedBy: string;
  /** The k9w version that scanned, when the server tells it. */
  version?: string;
  now?: Date;
  analysis?: ReportAnalysis;
}

type TextSpan = string | { code: string };
export type ReportText = string | TextSpan[];

export interface Cell {
  text: ReportText;
  severity?: Severity;
  url?: string;
  /** The id of a heading in this report to go to. */
  anchor?: string;
}

type CountEntry = [label: string, count: number];
export interface SeverityTile {
  label: string;
  count: number;
  colors: SeverityPalette;
}

export interface Table {
  kind: "table";
  headers: string[];
  widths: number[];
  rows: (string | Cell)[][];
}

export type Block =
  | Table
  | { kind: "heading"; level: 1 | 2; text: string; newPage?: boolean; anchor?: string }
  | { kind: "label" | "paragraph" | "lead" | "note"; text: ReportText }
  | { kind: "code"; text: string; language: string }
  | { kind: "list"; items: ReportText[]; start?: number }
  | { kind: "severity"; cells: Cell[] }
  | { kind: "analysis"; text: string; blocks: Block[] }
  | { kind: "severity-tiles"; tiles: SeverityTile[] }
  | { kind: "summary-counts"; rows: [heading: string, entries: CountEntry[]][] };

export interface ReportDocument {
  app: string;
  meta: [label: string, value: string][];
  blocks: Block[];
}

function timestamp(value: string | undefined, includeZone = true): string {
  if (!value) return "Unknown";
  const time = new Date(value);
  if (Number.isNaN(time.getTime())) return value;
  return time.toISOString().slice(0, 19).replace("T", " ") + (includeZone ? " UTC" : "");
}

function severityCell(value: Severity) {
  const name = value ? value.charAt(0).toUpperCase() + value.slice(1) : "Unknown";
  return { text: name, severity: Object.hasOwn(SEVERITY_INK, value) ? value : undefined };
}

const exposure = (f: Finding) => f.exposure ? exposureShort(f.exposure) : "None";
const table = (headers: string[], widths: number[], rows: Table["rows"]): Table => ({ kind: "table", headers, widths, rows });
const heading = (text: string, level: 1 | 2 = 1): Block => ({ kind: "heading", level, text });
const paragraph = (text: ReportText): Block => ({ kind: "paragraph", text });
const lead = (text: string): Block => ({ kind: "lead", text });
const note = (text: string): Block => ({ kind: "note", text });
const label = (text: ReportText): Block => ({ kind: "label", text });

const codeSpan = (code: string): TextSpan => ({ code });
const codeCell = (code: string): Cell => ({ text: [codeSpan(code)] });

function markdownText(spans: MarkdownInline[]): TextSpan[] {
  return spans.flatMap((span): TextSpan[] => {
    switch (span.t) {
      case "code": return [codeSpan(span.s)];
      case "text":
      case "b": return [span.s];
      default: return markdownText(span.c);
    }
  });
}

function joinText(items: TextSpan[][], separator: string): TextSpan[] {
  return items.flatMap((item, at) => at ? [separator, ...item] : item);
}

function affectedObjects(finding: Finding): readonly ObjectRef[] {
  return finding.image?.usedBy?.length ? finding.image.usedBy : [finding.object];
}

/** The ordinary report renderers escape every block. Links and images in a
 * model answer have no active representation in either file format. */
function analysisBlocks(result: AnalysisResult | undefined): Block[] {
  if (!result?.text) return [note(`Analysis unavailable. ${result?.note || "The assistant did not return an answer."}`)];
  const blocks: Block[] = [];
  if (result.total && result.samples !== undefined && result.samples < result.total) {
    blocks.push(note(`The assistant received ${result.samples} of ${result.total} finding records for this problem.`));
  }
  function append(markdown: MarkdownBlock[]) {
    for (const b of markdown) {
      switch (b.t) {
        case "h": blocks.push(label(markdownText(b.inl))); break;
        case "p": blocks.push(paragraph(markdownText(b.inl))); break;
        case "code": blocks.push({ kind: "code", text: b.text, language: b.lang }); break;
        case "quote": append(b.blocks); break;
        case "table":
          blocks.push({ kind: "list", items: b.rows.map((row) => joinText(row.map((cell) => markdownText(cell.inl)), " · ")) });
          break;
        case "ol":
        case "ul":
          if (b.subs) {
            b.items.forEach((item, i) => {
              blocks.push({ kind: "list", items: [markdownText(item)], start: b.t === "ol" ? b.start + i : undefined });
              append(b.subs?.[i] ?? []);
            });
          } else {
            blocks.push({ kind: "list", items: b.items.map(markdownText), start: b.t === "ol" ? b.start : undefined });
          }
          break;
      }
    }
  }
  append(parseBlocks(result.text, { preserveFenceLineEndings: true }));
  if (result.note) blocks.push(note(result.note));
  return blocks;
}

function problemTitle(group: Finding[]): string {
  const title = group[0]!.title;
  // Accepted findings are excluded from the summary severity counts.
  return group.every((f) => f.accepted) ? `${title} (accepted risk)` : title;
}

function problemBlocks(group: Finding[], advice: SecurityReport["advice"]): Block[] {
  const first = group[0]!;
  const categories = [...new Set(group.map((f) => categoryLabel(f.category)))];
  const blocks: Block[] = [
    heading(problemTitle(group), 2),
    { kind: "severity", cells: [severityCell(first.severity), { text: categories.join(" / ") }] },
  ];
  const risks = new Set<string>();
  const fixes = new Set<string>();
  const samples = new Set<string>();
  const checks = new Set<string>();
  const rotate = new Set<string>();
  const evidence = new Map<string, ReportText>();
  const images = new Map<string, Finding[]>();
  for (const f of group) {
    const rule = advice && Object.hasOwn(advice, f.rule) ? advice[f.rule] : undefined;
    if (rule?.risk) risks.add(rule.risk);
    if (rule?.fix) fixes.add(rule.fix);
    if (rule?.sample) samples.add(sampleFor(rule.sample, f));
    if (rule?.verify) checks.add(rule.verify);
    for (const ref of f.rotate ?? []) rotate.add(formatObjectRef(ref));
    for (const line of f.evidence ?? []) {
      if (!evidence.has(line)) evidence.set(line, line);
    }
    if (f.endpoint) {
      const { service, port, path, publicPath, status, fingerprint, via } = f.endpoint;
      const endpoint: TextSpan[] = [codeSpan(`${service}:${port}${path}`)];
      if (status > 0) endpoint.push(` · HTTP ${status}`);
      if (fingerprint) endpoint.push(` · ${fingerprint}`);
      if (publicPath) {
        endpoint.push(" · Configured public path ", codeSpan(publicPath));
        if (via?.length) endpoint.push(" via ", ...joinText(via.map((ref) => [codeSpan(formatObjectRef(ref))]), " → "));
      }
      evidence.set(endpoint.map((span) => typeof span === "string" ? span : span.code).join(""), endpoint);
    }
    if (f.image) {
      const { ref, digest, source, scanned, cves } = f.image;
      // Workloads using the same image report share one CVE table.
      const key = JSON.stringify([ref, digest, source, scanned, cves]);
      const sameImage = images.get(key);
      if (sameImage) sameImage.push(f);
      else images.set(key, [f]);
    }
  }
  blocks.push(
    label("Risk"),
    ...[...(risks.size ? risks : ["No risk explanation was recorded."])].map(lead),
    label("Affected objects"),
    ...(group.some((f) => f.image?.usedBy?.length)
      ? [lead("For workloads using an image, exposure and first-seen time apply to the image finding.")]
      : []),
    table(["Namespace", "Kind / name", "Container", "Exposure", "First seen (UTC)"], [15, 33, 14, 15, 23], group.flatMap((f) => affectedObjects(f).map((object) => [
      object.namespace ? codeCell(object.namespace) : "Cluster-wide",
      { text: [codeSpan(`${object.kind} / ${object.name}`), ...(f.accepted ? ["\nAccepted risk"] : [])] },
      f.container ? codeCell(f.container) : "—",
      exposure(f),
      timestamp(f.firstSeen, false),
    ]))),
    label("Evidence"),
    evidence.size ? { kind: "list", items: [...evidence.values()] } : paragraph("No evidence details were recorded."),
    label("How to fix"),
    ...[...fixes].map(paragraph),
    ...(!fixes.size ? [paragraph("No fix guidance was recorded.")] : []),
  );
  if (samples.size) {
    blocks.push(label("Sample YAML"), ...[...samples].map((text): Block => ({ kind: "code", text, language: "yaml" })));
  }
  if (checks.size) blocks.push(label("How to verify"), ...[...checks].map(paragraph));
  if (rotate.size) blocks.push(label("Rotate these"), { kind: "list", items: [...rotate].map((ref) => [codeSpan(ref)]) });
  for (const matches of images.values()) {
    const { ref, digest, source, scanned, counts, cves } = matches[0]!.image!;
    const scan = source ? `${source} · Scanned ${timestamp(scanned)}` : "No image scan source was available.";
    blocks.push(
      label(cves?.length ? "Image vulnerabilities" : "Image report"),
      paragraph([codeSpan(ref)]),
      paragraph(digest ? [scan, "\n", codeSpan(digest)] : scan),
    );
    if (images.size > 1) {
      const workloads = new Set(matches.flatMap((f) => (f.image?.usedBy ?? []).map(formatObjectRef)));
      if (workloads.size) blocks.push(paragraph(["Used by: ", ...joinText([...workloads].map((ref) => [codeSpan(ref)]), ", ")]));
    }
    const total = Object.values(counts ?? {}).reduce((sum, count) => sum + count, 0);
    if (total > (cves?.length ?? 0)) blocks.push(note(`The image scan found ${total} CVEs. The report includes details for ${cves?.length ?? 0}.`));
    if (!cves?.length) {
      blocks.push(paragraph("No CVE details were included in this image report."));
      continue;
    }
    blocks.push(table(["CVE", "Severity", "Package", "Installed", "Fixed version", "KEV", "EPSS"], [24, 13, 16, 14, 15, 8, 10], cves.map((cve) => [
      { ...codeCell(cve.id), url: cveUrl(cve.id) ?? undefined },
      severityCell(cve.severity), codeCell(cve.package), cve.installed ? codeCell(cve.installed) : "—", cve.fixed ? codeCell(cve.fixed) : "—",
      cve.kev ? "Yes" : "—", formatEpss(cve.epss),
    ])));
  }
  return blocks;
}

const problemAnchor = (at: number) => `problem_${at + 1}`;

export function documentOf(report: SecurityReport, meta: ReportMeta, now: Date): ReportDocument {
  const current = [...(report.findings ?? [])].sort(compareFindings);
  const active = current.filter((f) => !f.accepted);
  const accepted = current.filter((f) => f.accepted);
  const resolved = [...(report.resolved ?? [])].sort(compareFindings);
  const groups = reportProblems(report);
  const severity = severityCounts(current);
  const truncated = report.truncated ?? 0;
  const blocks: Block[] = [
    heading("Summary"),
    paragraph(`${active.length} active · ${accepted.length} accepted · ${resolved.length} resolved`),
    {
      kind: "severity-tiles",
      tiles: SEVERITIES.map((level) => ({
        label: severityCell(level).text,
        count: severity[level],
        colors: severity[level] ? SEVERITY_SOLID[level] : [REPORT_LIGHT.dim, REPORT_LIGHT["input-bg"]],
      })),
    },
    {
      kind: "summary-counts",
      rows: [
        ["By area", (["endpoint", "image", "config", "access"] as const).map((c) =>
          [categoryLabel(c), active.filter((f) => f.category === c).length])],
        ["Checked", checkedCounts(report.checked).map(([label, count]) =>
          [label.charAt(0).toUpperCase() + label.slice(1), count])],
      ],
    },
    paragraph("Exposure is based on cluster configuration. k9w checks from inside the cluster. External reachability and rules at an external proxy are outside its coverage."),
  ];
  if (report.state === "running") blocks.push(note(
    report.finished ? "A scan is still running. This export shows the findings currently available from the previous scan." :
      "The first scan is still running. Coverage and findings are incomplete.",
  ));
  if (report.state === "failed") blocks.push(note(`The latest scan failed. The available findings may be out of date.${report.error ? ` Error: ${report.error}` : ""}`));
  if (truncated > 0) blocks.push(note(`This report is truncated. The scan omitted ${truncated} lower-priority ${truncated === 1 ? "finding" : "findings"}.`));
  blocks.push(
    // The cover ends here: the logo, k9w, the scan and the summary have a page of their own.
    { kind: "heading", level: 1, text: "Not checked", newPage: true },
    note("Unchecked parts are not safe. Review the gaps before drawing conclusions about the cluster."),
    report.gaps?.length
      ? table(["Area", "What was not checked", "Object", "Count"], [15, 48, 27, 10], report.gaps.map((g) => [
        categoryLabel(g.category), g.text, g.object ? codeCell(formatObjectRef(g.object)) : "—", g.count === undefined ? "—" : String(g.count),
      ]))
      : paragraph("The scan recorded no specific gaps. The coverage limits in the summary still apply."),
    heading("Problem index"),
    groups.length
      ? table(["Severity", "Problem", "Affected objects", "Exposure"], [16, 46, 19, 19], groups.map((group, at) => {
        const first = group[0]!;
        const objects = new Set(group.flatMap((f) => affectedObjects(f).map((o) =>
          JSON.stringify([o.group ?? "", o.kind, o.namespace ?? "", o.name]),
        )));
        const widest = group.reduce((a, b) => exposureRank(b.exposure) < exposureRank(a.exposure) ? b : a);
        return [severityCell(first.severity), { text: problemTitle(group), anchor: problemAnchor(at) }, String(objects.size), exposure(widest)];
      }))
      : paragraph("There are no current findings in this report."),
  );
  const analysis = meta.analysis;
  if (analysis) {
    const covered = groups.filter((g) => analysis.problems.get(g[0]!.id)?.text).length;
    blocks.push(
      { kind: "heading", level: 1, text: "AI summary and action plan", newPage: true },
      note(`AI-generated. Review the analysis before acting. It may be wrong.${analysis.model ? ` Model: ${analysis.model}.` : ""}`),
      paragraph(`The assistant returned analysis for ${covered} of ${groups.length} current problems. The scan findings and counts are shown as recorded.`),
      ...analysisBlocks(analysis.summary),
    );
  }
  if (groups.length) {
    blocks.push({ kind: "heading", level: 1, text: "Problem details", newPage: !analysis });
    for (const [at, group] of groups.entries()) {
      const [title, ...rest] = problemBlocks(group, report.advice);
      blocks.push({ ...title!, anchor: problemAnchor(at) } as Block, ...rest);
      if (analysis) blocks.push({
        kind: "analysis",
        text: "AI-generated analysis",
        blocks: analysisBlocks(analysis.problems.get(group[0]!.id)),
      });
    }
  }
  blocks.push(
    heading("Accepted risks"),
    accepted.length
      ? table(["Problem", "Object", "Accepted by", "Until (UTC)", "Reason"], [20, 20, 20, 18, 22], accepted.map((f) => [
        f.title, codeCell(formatObjectCell(f.object, f.container)), f.accepted!.by, timestamp(f.accepted!.until, false), f.accepted!.reason,
      ]))
      : paragraph("There are no accepted risks in this report."),
    heading("Resolved findings"),
    resolved.length
      ? table(["Severity", "Problem", "Object", "Last seen (UTC)"], [15, 32, 31, 22], resolved.map((f) => [
        severityCell(f.severity), f.title, codeCell(formatObjectCell(f.object, f.container)), timestamp(f.lastSeen, false),
      ]))
      : paragraph("There are no recently resolved findings in this report."),
  );
  return {
    app: `Scanned by k9w${meta.version ? ` ${meta.version}` : ""}`,
    meta: [
      ["Cluster", meta.cluster || "Unknown"],
      [report.finished ? "Scan finished" : "Scan started", timestamp(report.finished || report.started)],
      ["Exported at", timestamp(now.toISOString())],
      ["Exported by", meta.exportedBy || "Unknown"],
    ],
    blocks,
  };
}

export const exportText = (value: string) => xmlText(safeText(value));
