// Builds the two client-side downloads from the same report snapshot.

import type { SecurityReport } from "./security";
import { documentOf, exportText, REPORT_TITLE, SEVERITY_INK, type Block, type Cell, type ReportDocument, type ReportMeta } from "./securityReport";
import { reportDocx } from "./securityReportDocx";

const HTML_STYLE = `
:root { color-scheme: light; font: 15px/1.52 system-ui, sans-serif; color: #192b43; background: #eef2f7; }
* { box-sizing: border-box; }
body { margin: 0; }
main { max-width: 62rem; margin: 2rem auto; padding: 2.6rem 3.3rem; background: #fff; border: 1px solid #d7e0eb; border-radius: .65rem; }
header { border-top: 5px solid #235b91; padding-top: 1.1rem; }
h1, h2, h3, h4 { line-height: 1.2; break-after: avoid; }
h1 { margin: 0 0 1.15rem; font-size: 2.55rem; letter-spacing: -.045em; }
h2 { margin: 1.75rem 0 .6rem; padding-bottom: .36rem; border-bottom: 1px solid #cdd9e7; font-size: 1.5rem; color: #214f7c; }
h3 { margin: 1.55rem 0 .35rem; font-size: 1.23rem; }
h4 { margin: .82rem 0 .18rem; font-size: 1rem; color: #214f7c; }
p, ul, pre, table { margin: .35rem 0 .72rem; }
p, li, dd, th, td, h3 { overflow-wrap: anywhere; white-space: pre-wrap; }
dl { display: grid; grid-template-columns: repeat(4, minmax(0,1fr)); margin: 0 0 1rem; background: #eff4fa; border-radius: .35rem; }
dl > div { padding: .65rem .8rem; }
dt { font-size: .79rem; font-weight: 700; color: #425973; }
dd { margin: .16rem 0 0; }
.metrics { margin-bottom: .4rem; }
.metrics dd { font-size: 1.18rem; font-weight: 700; line-height: 1.2; }
table { width: 100%; table-layout: fixed; border-collapse: collapse; text-align: left; font-size: .87rem; }
thead { display: table-header-group; break-after: avoid; }
tr { break-inside: avoid; }
th, td { vertical-align: top; padding: .46rem .55rem; border-bottom: 1px solid #d7e0eb; }
th { background: #e5edf7; color: #274562; }
tbody tr:nth-child(even) { background: #f6f8fc; }
.note { padding: .5rem .72rem; border-left: 3px solid #b37a20; background: #fff5df; color: #574119; }
.chip { display: inline-block; padding: .04rem .34rem; border-radius: .3rem; font-weight: 700; }
.problem-meta { color: #425973; break-after: avoid; }
.lead { break-after: avoid; }
ul { padding-left: 1.35rem; }
li + li { margin-top: .2rem; }
pre { padding: .65rem .8rem; border: 1px solid #d7e0eb; border-radius: .28rem; background: #f5f7fb; font: .87rem/1.5 ui-monospace, Consolas, monospace; white-space: pre-wrap; overflow-wrap: anywhere; break-inside: avoid; }
a { color: #14598d; text-underline-offset: .14em; }
@media (max-width: 44rem) {
  main { margin: 0; padding: 1.25rem; border: 0; border-radius: 0; }
  header dl { grid-template-columns: repeat(2, minmax(0,1fr)); }
  th, td { padding: .3rem; }
}
@page { size: A4; margin: 15mm; }
@media print {
  :root { font-size: 10pt; line-height: 1.4; background: #fff; print-color-adjust: exact; -webkit-print-color-adjust: exact; }
  main { margin: 0; max-width: none; padding: 0; border: 0; }
  header dd { font-size: .86rem; }
  dl > div { padding-block: .45rem; }
  h2 { margin-top: 1.2rem; }
  h3 { margin-top: 1rem; }
  h4 { margin-top: .52rem; }
  p, ul, pre, table { margin-bottom: .45rem; }
  th, td { padding-block: .32rem; }
  pre { padding-block: .5rem; }
  .new-page { break-before: page; }
  p, li { widows: 2; orphans: 2; }
  header, dl { break-inside: avoid; }
}`;

function htmlCell(cell: Cell | string): string {
  if (typeof cell === "string") return exportText(cell);
  const text = exportText(cell.text);
  if (cell.url) return `<a href="${exportText(cell.url)}" rel="noreferrer">${text}</a>`;
  if (!cell.severity) return text;
  const [ink, fill] = SEVERITY_INK[cell.severity];
  return `<span class="chip" style="color:#${ink};background:#${fill}">${text}</span>`;
}

function htmlMetrics(entries: ReportDocument["meta"], className?: string): string {
  return `<dl${className ? ` class="${className}"` : ""}>${entries.map(([key, value]) =>
    `<div><dt>${exportText(key)}</dt><dd>${exportText(value)}</dd></div>`,
  ).join("")}</dl>`;
}

function htmlBlock(block: Block): string {
  switch (block.kind) {
    case "heading": {
      const tag = block.level === 1 ? "h2" : "h3";
      return `<${tag}${block.newPage ? ' class="new-page"' : ""}>${exportText(block.text)}</${tag}>`;
    }
    case "label": return `<h4>${exportText(block.text)}</h4>`;
    case "paragraph": return `<p>${exportText(block.text)}</p>`;
    case "lead": return `<p class="lead">${exportText(block.text)}</p>`;
    case "note": return `<p class="note">${exportText(block.text)}</p>`;
    case "code": return `<pre><code>${exportText(block.text)}</code></pre>`;
    case "list": {
      const items = block.items.map((item) => `<li>${exportText(item)}</li>`).join("");
      return block.start === undefined ? `<ul>${items}</ul>` : `<ol start="${block.start}" style="padding-left:1.35rem">${items}</ol>`;
    }
    case "severity": return `<p class="problem-meta">${block.cells.map(htmlCell).join(" · ")}</p>`;
    case "metrics": return htmlMetrics(block.entries, "metrics");
    case "table": {
      const cols = block.widths.map((width) => `<col style="width:${width}%">`).join("");
      const head = block.headers.map((name) => `<th scope="col">${exportText(name)}</th>`).join("");
      const rows = block.rows.map((r) => `<tr>${r.map((c) => `<td>${htmlCell(c)}</td>`).join("")}</tr>`).join("\n");
      return `<table><colgroup>${cols}</colgroup><thead><tr>${head}</tr></thead><tbody>\n${rows}\n</tbody></table>`;
    }
  }
}

export function buildSecurityHtml(report: SecurityReport, meta: ReportMeta): string {
  const doc = documentOf(report, meta, meta.now ?? new Date());
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${REPORT_TITLE}</title>
<style>${HTML_STYLE}</style>
</head>
<body><main>
<header><h1>${REPORT_TITLE}</h1>${htmlMetrics(doc.meta)}</header>
${doc.blocks.map(htmlBlock).join("\n")}
</main></body>
</html>
`;
}

export function buildSecurityDocx(report: SecurityReport, meta: ReportMeta): Uint8Array {
  const now = meta.now ?? new Date();
  return reportDocx(documentOf(report, meta, now), now);
}

export type SecurityExportKind = "html" | "docx";

export function buildSecurityExport(kind: SecurityExportKind, report: SecurityReport, meta: ReportMeta) {
  const now = meta.now ?? new Date();
  const cluster = meta.cluster.replace(/[^A-Za-z0-9_-]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 64) || "cluster";
  const name = `k9w-security-${cluster}-${now.toISOString().slice(0, 10)}.${kind}`;
  const input = { ...meta, now };
  return kind === "html"
    ? { name, mime: "text/html;charset=utf-8", bytes: new TextEncoder().encode(buildSecurityHtml(report, input)) }
    : { name, mime: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", bytes: buildSecurityDocx(report, input) };
}
