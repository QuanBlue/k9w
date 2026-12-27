// Builds the two client-side downloads from the same report snapshot.

import type { SecurityReport } from "./security";
import { SEVERITIES } from "./security";
import { documentOf, exportText, REPORT_LIGHT, REPORT_TAGLINE, REPORT_TITLE, SEVERITY_INK, SEVERITY_SOLID, type Block, type Cell, type ReportDocument, type ReportMeta, type ReportText } from "./securityReport";
import { CODE_COLORS, reportCodeTokens } from "./securityReportCode";
import { reportDocx } from "./securityReportDocx";

/** The k9w mark, the same drawing as the favicon. */
const LOGO = `<svg class="logo" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512" role="img" aria-label="k9w"><rect width="512" height="512" rx="120" fill="#ffa500"/><path d="M168 120 L168 392 M352 120 L168 268 L352 392" fill="none" stroke="#000" stroke-width="76" stroke-linecap="round" stroke-linejoin="round"/></svg>`;

const SEVERITY_HEADERS = SEVERITIES.map((s, at) => {
  const [ink, fill] = SEVERITY_SOLID[s];
  return `.problem[data-sev="${SEVERITIES.length - at}"] { border-color: #${fill}; }
.problem[data-sev="${SEVERITIES.length - at}"] > summary { background: #${fill}; color: #${ink}; }`;
}).join("\n");

const LIGHT_VARS = Object.entries(REPORT_LIGHT)
  .map(([key, value]) => `  --${key}: #${value};`).join("\n");

const HTML_STYLE = `
:root {
${LIGHT_VARS}
  --mono: Consolas, "Noto Sans Mono", "Liberation Mono", ui-monospace, monospace;
  --surface: var(--input-bg);
  color-scheme: light;
  font: 15px/1.55 system-ui, "Segoe UI", sans-serif;
  color: var(--text);
  background: var(--bg);
}
* { box-sizing: border-box; }
body { margin: 0; }
.sheet { max-width: 68rem; margin: 2rem auto; padding: 2rem 2.5rem; background: var(--surface); border: 1px solid var(--border); }
header { padding-top: 2rem; }
.brand { display: flex; flex-direction: column; align-items: center; text-align: center; margin: 0 0 2rem; }
.logo { width: 7rem; height: 7rem; flex: none; margin-bottom: .9rem; }
.tagline { margin: 0 0 1.1rem; font-size: 1.05rem; color: var(--dim); }
.name { margin: 0 0 .25rem; font-size: 2.3rem; font-weight: 800; line-height: 1.1; letter-spacing: -.03em; color: var(--logo); }
h1, h2, h3, h4 { line-height: 1.2; break-after: avoid; }
.app { margin: 0; font-size: .87rem; font-weight: 700; color: var(--info-label); letter-spacing: .02em; }
h1 { margin: 2.4rem 0 0; font-size: 2.55rem; letter-spacing: -.045em; color: var(--title); }
.report-section { border: 1px solid var(--border); margin: 2rem 0 1rem; padding: 0 1rem .5rem; }
h2 { width: fit-content; max-width: 100%; margin: -.6em 0 .65rem; padding: 0 .4rem; background: var(--surface); font-size: 1.3rem; color: var(--title); overflow-wrap: anywhere; }
h3 { margin: 1.55rem 0 .35rem; font-size: 1.23rem; }
h4 { margin: .82rem 0 .18rem; font-size: 1rem; color: var(--title); }
p, ul, pre, table { margin: .35rem 0 .72rem; }
p, li, dd, th, td, h3 { overflow-wrap: anywhere; white-space: pre-wrap; }
dl { display: grid; grid-template-columns: repeat(4, minmax(0,1fr)); margin: 0 0 1rem; background: var(--bg); border: 1px solid var(--sep); }
dl > div { padding: .65rem .8rem; }
dl > div + div { border-left: 1px solid var(--sep); }
dt { font-size: .79rem; font-weight: 700; color: var(--dim); }
dd { margin: .16rem 0 0; }
.severity-tiles { gap: 12px; background: none; border: 0; margin: .65rem 0 .9rem; }
.severity-tiles > div { display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 5.4rem; text-align: center; padding: .65rem .5rem; border: 1px solid transparent; }
.severity-tiles > div + div { border-left-color: transparent; }
.severity-tiles > .zero { border-color: var(--input-border); }
.severity-tiles dt { color: inherit; }
.severity-tiles dd { order: -1; margin: 0 0 .15rem; font-size: 2.13rem; font-weight: 800; line-height: 1.1; }
.summary-counts { display: grid; gap: .2rem; margin: 0 0 .72rem; color: var(--dim); break-inside: avoid; }
.summary-counts p { margin: 0; white-space: normal; }
.summary-counts span { display: inline-block; max-width: 100%; }
.summary-counts strong { color: var(--text); }
table { width: 100%; table-layout: fixed; border-collapse: collapse; border: 1px solid var(--border); text-align: left; font-size: .87rem; }
thead { display: table-header-group; break-after: avoid; }
tr { break-inside: avoid; }
th, td { vertical-align: top; padding: .46rem .55rem; border-bottom: 1px solid var(--sep); }
th { background: var(--title); color: var(--cursor-fg); }
tbody tr:nth-child(even) { background: var(--bg); }
.note { padding: .5rem .72rem; border-left: 3px solid var(--logo); background: var(--hit-bg); color: var(--hit-fg); }
.chip { display: inline-block; padding: .04rem .34rem; font-weight: 700; }
.problem-meta { color: var(--dim); break-after: avoid; }
.lead { break-after: avoid; }
ul { padding-left: 1.35rem; }
li + li { margin-top: .2rem; }
code { font-family: var(--mono); }
.code-block { margin: .35rem 0 .72rem; border: 1px solid #${CODE_COLORS.background}; background: #${CODE_COLORS.background}; color: #${CODE_COLORS.text}; break-inside: avoid; print-color-adjust: exact; -webkit-print-color-adjust: exact; }
.code-block pre { margin: 0; padding: .65rem .8rem; font: .87rem/1.5 var(--mono); white-space: pre-wrap; overflow-wrap: anywhere; }
.code-key { color: #${CODE_COLORS.key}; }
.code-string { color: #${CODE_COLORS.string}; }
.code-literal { color: #${CODE_COLORS.literal}; }
.code-comment { color: #${CODE_COLORS.comment}; font-style: italic; }
.code-indent { background: repeating-linear-gradient(to right, #ffffff29 0 1px, #ffffff0a 1px 2ch); }
.code-copy { display: block; margin: .45rem .45rem 0 auto; padding: .18rem .5rem; border: 1px solid #${CODE_COLORS.comment}; border-radius: .2rem; background: #44475A; color: inherit; font: inherit; font-size: .8rem; cursor: pointer; }
.code-copy[hidden] { display: none; }
.code-copy:hover, .code-copy:focus-visible { background: #${CODE_COLORS.text}; color: #${CODE_COLORS.background}; }
a { color: var(--menu-key); text-underline-offset: .14em; }
.toolbar { display: flex; flex-wrap: wrap; gap: .5rem; justify-content: flex-end; margin: .5rem 0 .8rem; position: sticky; top: 0; padding: .4rem 0; background: var(--surface); }
.toolbar[hidden] { display: none; }
.toolbar button { font: inherit; font-size: .87rem; padding: .28rem .7rem; color: var(--title); background: var(--bg); border: 1px solid var(--border); cursor: pointer; }
.toolbar button:hover, .top:hover { background: var(--title); color: var(--cursor-fg); }
.problem { border: 1px solid var(--sep); padding: 0 1rem; margin: 0 0 .75rem; scroll-margin-top: 3.5rem; }
.problem[open] { padding-bottom: .5rem; }
.top { position: fixed; right: 1.2rem; bottom: 1.2rem; padding: .4rem .8rem; font-size: .87rem; font-weight: 700; text-decoration: none; color: var(--title); background: var(--bg); border: 1px solid var(--border); }
html { scroll-behavior: smooth; }
.problem > summary { cursor: pointer; margin: 0 -1rem; padding: .65rem 1rem; break-after: avoid; }
.problem > summary h3 { display: inline; margin: 0 0 0 .35rem; }
.problem > summary .problem-meta { display: inline; margin-left: .8rem; font-size: .87rem; color: inherit; }
.analysis { margin: 1rem 0 .5rem; border: 1px solid var(--border); }
.analysis > summary { cursor: pointer; padding: .55rem .75rem; color: var(--title); background: var(--bg); font-weight: 700; overflow-wrap: anywhere; break-after: avoid; }
.analysis-content { padding: .35rem .75rem .5rem; }
${SEVERITY_HEADERS}
@media screen and (max-width: 44rem) {
  .sheet { margin: 0; padding: 1.25rem; border: 0; }
  .sheet + .sheet { border-top: 1px solid var(--border); }
  .report-section { padding-inline: .65rem; }
  header dl, .severity-tiles { grid-template-columns: repeat(2, minmax(0,1fr)); }
  th, td { padding: .3rem; }
}
@page { size: A4; margin: 15mm; }
@media print {
  :root {
    --surface: #fff;
    background: var(--surface);
    font-size: 10pt;
    line-height: 1.4;
    print-color-adjust: exact;
    -webkit-print-color-adjust: exact;
  }
  .sheet { margin: 0; max-width: none; padding: 0; border: 0; }
  .sheet + .sheet { border: 0; break-before: page; }
  header dd { font-size: .86rem; }
  dl > div { padding-block: .45rem; }
  .report-section { margin-top: 1rem; }
  .report-section.new-page { padding-top: .7rem; }
  .report-section.new-page > h2 { margin-top: 0; }
  h3 { margin-top: 1rem; }
  h4 { margin-top: .52rem; }
  p, ul, table, .code-block { margin-bottom: .45rem; }
  th, td { padding-block: .32rem; }
  .code-block pre { padding-block: .5rem; }
  .new-page { break-before: page; }
  .toolbar, .top, .code-copy { display: none; }
  .problem { border: 0; padding: 0; }
  .problem > summary { margin: 0; padding-inline: .6rem; }
  p, li { widows: 2; orphans: 2; }
  header, dl { break-inside: avoid; }
}`;

function htmlText(text: ReportText): string {
  if (typeof text === "string") return exportText(text);
  return text.map((span) => typeof span === "string"
    ? exportText(span)
    : `<code>${exportText(span.code)}</code>`).join("");
}

function htmlCell(cell: Cell | string): string {
  if (typeof cell === "string") return exportText(cell);
  const text = htmlText(cell.text);
  if (cell.url) return `<a href="${exportText(cell.url)}" rel="noreferrer">${text}</a>`;
  if (cell.anchor) return `<a href="#${cell.anchor}">${text}</a>`;
  if (!cell.severity) return text;
  const [ink, fill] = SEVERITY_INK[cell.severity];
  return `<span class="chip" style="color:#${ink};background:#${fill}">${text}</span>`;
}

function htmlMetadata(entries: ReportDocument["meta"]): string {
  return `<dl>${entries.map(([key, value]) =>
    `<div><dt>${exportText(key)}</dt><dd>${exportText(value)}</dd></div>`,
  ).join("")}</dl>`;
}

function htmlCode(source: string, language: string): string {
  const highlighted = reportCodeTokens(source, language).map(({ text, tone }) => {
    const escaped = exportText(text);
    return tone ? `<span class="code-${tone}">${escaped}</span>` : escaped;
  }).join("");
  // Paint the existing whitespace and keep carriage returns through HTML parsing.
  return highlighted.replace(/(^|[\r\n])([ \t]+)/g, '$1<span class="code-indent">$2</span>').replaceAll("\r", "&#13;");
}

function htmlBlock(block: Block): string {
  switch (block.kind) {
    case "heading": {
      const tag = block.level === 1 ? "h2" : "h3";
      return `<${tag}>${exportText(block.text)}</${tag}>`;
    }
    case "analysis":
      return `<details class="analysis"><summary>${exportText(block.text)}</summary><div class="analysis-content">\n${block.blocks.map(htmlBlock).join("\n")}\n</div></details>`;
    case "label": return `<h4>${htmlText(block.text)}</h4>`;
    case "paragraph": return `<p>${htmlText(block.text)}</p>`;
    case "lead": return `<p class="lead">${htmlText(block.text)}</p>`;
    case "note": return `<p class="note">${htmlText(block.text)}</p>`;
    case "code":
      return `<div class="code-block"><button class="code-copy" type="button" aria-label="Copy code" hidden>Copy</button><pre><code>${htmlCode(block.text, block.language)}</code></pre></div>`;
    case "list": {
      const items = block.items.map((item) => `<li>${htmlText(item)}</li>`).join("");
      return block.start === undefined ? `<ul>${items}</ul>` : `<ol start="${block.start}" style="padding-left:1.35rem">${items}</ol>`;
    }
    case "severity": return `<p class="problem-meta">${block.cells.map(htmlCell).join(" · ")}</p>`;
    case "severity-tiles":
      return `<dl class="severity-tiles">${block.tiles.map(({ label, count, colors: [ink, fill] }) =>
        `<div${count ? "" : ' class="zero"'} style="background:#${fill};color:#${ink}"><dt>${exportText(label)}</dt><dd>${count}</dd></div>`,
      ).join("")}</dl>`;
    case "summary-counts":
      return `<div class="summary-counts">${block.rows.map(([heading, entries]) =>
        `<p>${exportText(heading)}: ${entries.map(([label, count], at) =>
          `<span>${at ? "· " : ""}${exportText(label)} <strong>${count}</strong></span>`,
        ).join(" ") || "nothing checked yet"}</p>`,
      ).join("")}</div>`;
    case "table": {
      const cols = block.widths.map((width) => `<col style="width:${width}%">`).join("");
      const head = block.headers.map((name) => `<th scope="col">${exportText(name)}</th>`).join("");
      const rows = block.rows.map((r) => `<tr>${r.map((c) => `<td>${htmlCell(c)}</td>`).join("")}</tr>`).join("\n");
      // The problem index follows the severity sort: its rows carry the rank.
      if (block.headers[1] === "Problem" && block.headers[2] === "Affected objects") {
        const ranked = block.rows.map((r) => `<tr data-sev="${severityRankOf(r[0])}">${r.map((c) => `<td>${htmlCell(c)}</td>`).join("")}</tr>`).join("\n");
        return `<table class="index"><colgroup>${cols}</colgroup><thead><tr>${head}</tr></thead><tbody>\n${ranked}\n</tbody></table>`;
      }
      return `<table><colgroup>${cols}</colgroup><thead><tr>${head}</tr></thead><tbody>\n${rows}\n</tbody></table>`;
    }
  }
}

/** The only script in a report: fixed text, nothing from the cluster goes into it. */
export const HTML_SCRIPT = `
(() => {
  // A link into a folded problem opens it.
  addEventListener("click", (event) => {
    const link = event.target.closest && event.target.closest('a[href^="#problem_"]');
    const target = link && document.getElementById(link.hash.slice(1));
    if (target) target.open = true;
  });
  for (const button of document.querySelectorAll(".code-copy")) {
    button.hidden = false;
    button.addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText(button.nextElementSibling.firstElementChild.textContent);
        button.textContent = "Copied";
      } catch {
        button.textContent = "Select and copy";
      }
    });
  }
  const bar = document.querySelector(".toolbar");
  if (!bar) return;
  const list = document.querySelector(".problems");
  const problems = [...list.querySelectorAll(":scope > details.problem")];
  const tables = [...document.querySelectorAll("table.index tbody")].map((body) => [body, [...body.rows]]);
  const rank = (el) => Number(el.dataset.sev || 0);
  const open = (value) => problems.forEach((p) => { p.open = value; });
  let worstFirst = true;
  const sort = bar.querySelector("[data-act=sort]");
  bar.addEventListener("click", (event) => {
    const act = event.target.dataset.act;
    if (act === "expand") open(true);
    if (act === "collapse") open(false);
    if (act !== "sort") return;
    worstFirst = !worstFirst;
    sort.textContent = worstFirst ? "Severity: high to low" : "Severity: low to high";
    const by = (a, b) => (worstFirst ? rank(b) - rank(a) : rank(a) - rank(b));
    list.append(...[...problems].sort(by));
    for (const [body, rows] of tables) body.append(...[...rows].sort(by));
  });
  const printable = [...problems, ...list.querySelectorAll("details.analysis")];
  let folded;
  addEventListener("beforeprint", () => {
    if (folded) return;
    folded = printable.filter((section) => !section.open);
    folded.forEach((section) => { section.open = true; });
  });
  addEventListener("afterprint", () => {
    folded?.forEach((section) => { section.open = false; });
    folded = undefined;
  });
  bar.hidden = false;
})();
`;

const TOOLBAR = `<div class="toolbar" hidden><button type="button" data-act="expand">Expand all</button><button type="button" data-act="collapse">Collapse all</button><button type="button" data-act="sort">Severity: high to low</button></div>`;

const severityRankOf = (cell: Cell | string | undefined) =>
  typeof cell === "object" && cell.severity ? 4 - SEVERITIES.indexOf(cell.severity) : 0;

/** Each problem (a level 2 heading and what follows it) folds on its own; all start open. */
function htmlBody(blocks: Block[]): string {
  const out: string[] = [];
  let inside = false;
  let listed = false;
  let section = false;
  const close = () => {
    if (inside) out.push("</details>");
    inside = false;
  };
  blocks.forEach((block, i) => {
    // The severity line is part of its problem's title, so it shows while folded.
    if (block.kind === "severity" && inside && blocks[i - 1]?.kind === "heading") return;
    if (block.kind === "heading" && block.level === 2) {
      close();
      if (!listed) out.push(TOOLBAR, '<div class="problems">');
      listed = inside = true;
      const next = blocks[i + 1];
      const sev = severityRankOf(next?.kind === "severity" ? next.cells[0] : undefined);
      out.push(`<details class="problem"${block.anchor ? ` id="${block.anchor}"` : ""} data-sev="${sev}" open><summary>${htmlBlock(block)}${next?.kind === "severity" ? htmlBlock(next) : ""}</summary>`);
      return;
    }
    if (block.kind === "heading") {
      close();
      if (listed) out.push("</div>");
      if (section) out.push("</section>");
      out.push(`<section class="report-section${block.newPage ? " new-page" : ""}">`);
      listed = false;
      section = true;
    }
    out.push(htmlBlock(block));
  });
  close();
  if (listed) out.push("</div>");
  if (section) out.push("</section>");
  return out.join("\n");
}

export function buildSecurityHtml(report: SecurityReport, meta: ReportMeta): string {
  const doc = documentOf(report, meta, meta.now ?? new Date());
  const rest = doc.blocks.findIndex((b) => b.kind === "heading" && b.newPage);
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${REPORT_TITLE}</title>
<link rel="icon" type="image/svg+xml" href="data:image/svg+xml,${encodeURIComponent(LOGO)}">
<style>${HTML_STYLE}</style>
</head>
<body><main>
<section class="sheet cover">
<header><div class="brand">${LOGO}<p class="name">k9w</p><p class="tagline">${REPORT_TAGLINE}</p><p class="app">${exportText(doc.app)}</p><h1>${REPORT_TITLE}</h1></div>${htmlMetadata(doc.meta)}</header>
${htmlBody(doc.blocks.slice(0, rest))}
</section>
<section class="sheet">
${htmlBody(doc.blocks.slice(rest))}
</section>
<a class="top" href="#top" title="Back to the top">↑ Top</a>
</main><script>${HTML_SCRIPT}</script></body>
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
