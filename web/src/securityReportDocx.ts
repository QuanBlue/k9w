// The small set of Office Open XML parts used by a Word security report.
import { exportText, REPORT_LIGHT, REPORT_TAGLINE, REPORT_TITLE, SEVERITY_INK, SEVERITY_SOLID, type Block, type Cell, type ReportDocument, type ReportText, type SeverityPalette, type Table } from "./securityReport";
import { SEVERITIES } from "./security";
import { zip } from "./zip";
import logoUrl from "./assets/report-logo.png?inline";

const XML = '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>';
const WORD = "http://schemas.openxmlformats.org/wordprocessingml/2006/main";
const OFFICE_REL = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";
const PACKAGE_REL = "http://schemas.openxmlformats.org/package/2006/relationships";
const A4_WIDTH = 11906;
const A4_HEIGHT = 16838;
const SIDE_MARGIN = 850;
const TEXT_WIDTH = A4_WIDTH - 2 * SIDE_MARGIN;

const border = (edge: string, color: string, size = 4) =>
  `<w:${edge} w:val="single" w:sz="${size}" w:color="${color}"/>`;

function run(value: string, properties = ""): string {
  // Word needs explicit line breaks and tabs to preserve the shape of YAML and evidence.
  const tokens = value.split(/(\r\n|[\n\r\t])/);
  const text = tokens.map((token, at) => at % 2
    ? token === "\t" ? "<w:tab/>" : "<w:br/>"
    : `<w:t xml:space="preserve">${exportText(token)}</w:t>`,
  ).join("");
  return `<w:r>${properties ? `<w:rPr>${properties}</w:rPr>` : ""}${text}</w:r>`;
}

const p = (content: string, style = "Normal", properties = "") =>
  `<w:p><w:pPr><w:pStyle w:val="${style}"/>${properties}</w:pPr>${content}</w:p>`;

function paraStyle(id: string, name: string, pPr: string, rPr: string, defaultStyle = false): string {
  return `<w:style w:type="paragraph" w:styleId="${id}"${defaultStyle ? ' w:default="1"' : ""}><w:name w:val="${name}"/>` +
    (defaultStyle ? "" : '<w:basedOn w:val="Normal"/><w:next w:val="Normal"/>') +
    `<w:qFormat/><w:pPr>${pPr}</w:pPr><w:rPr>${rPr}</w:rPr></w:style>`;
}

const spacing = (before: number, after: number) => `<w:spacing w:before="${before}" w:after="${after}"/>`;
const font = (color: string, halfPoints: number, bold = false) =>
  `${bold ? "<w:b/>" : ""}<w:color w:val="${color}"/><w:sz w:val="${halfPoints}"/>`;
const shade = (fill: string) => `<w:shd w:val="clear" w:color="auto" w:fill="${fill}"/>`;
const MONO = '<w:rFonts w:ascii="Consolas" w:hAnsi="Consolas" w:cs="Consolas"/>';
const keep = "<w:keepNext/><w:keepLines/>";
const CENTRED = '<w:jc w:val="center"/>';
const ink = (color: string) => `<w:color w:val="${color}"/>`;
const LINK_STYLE = ink(REPORT_LIGHT["menu-key"]) + '<w:u w:val="single"/>';

const STYLES = `${XML}<w:styles xmlns:w="${WORD}">
${paraStyle("Normal", "Normal", '<w:widowControl/><w:spacing w:after="92" w:line="252" w:lineRule="auto"/>',
    '<w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:cs="Calibri"/>' + font(REPORT_LIGHT.text, 21), true)}
${paraStyle("Title", "Title", keep + spacing(480, 480), font(REPORT_LIGHT.title, 55, true))}
${paraStyle("Heading1", "heading 1", keep + "<w:pBdr>" + border("bottom", REPORT_LIGHT.border) + "</w:pBdr>" + spacing(230, 115) + '<w:outlineLvl w:val="0"/>', font(REPORT_LIGHT.title, 31, true))}
${paraStyle("Heading2", "heading 2", keep + spacing(220, 80) + '<w:outlineLvl w:val="1"/>', font(REPORT_LIGHT.text, 26, true))}
${paraStyle("ReportLabel", "Report label", keep + spacing(95, 38), font(REPORT_LIGHT.title, 21, true))}
${paraStyle("ReportMeta", "Report metadata", keep + spacing(0, 110), font(REPORT_LIGHT.dim, 20))}
${paraStyle("ReportNote", "Report note", "<w:pBdr>" + border("left", REPORT_LIGHT.logo, 16) + "</w:pBdr>" + shade(REPORT_LIGHT["hit-bg"]) + spacing(55, 120) + '<w:ind w:left="108" w:right="108"/>', font(REPORT_LIGHT["hit-fg"], 21))}
${paraStyle("ReportHead", "Report table header", keep + spacing(0, 0), font(REPORT_LIGHT["cursor-fg"], 18, true))}
${paraStyle("ReportCell", "Report table cell", spacing(0, 0), font(REPORT_LIGHT.text, 18))}
${paraStyle("ReportMetric", "Report metric", spacing(0, 0), font(REPORT_LIGHT.text, 28, true))}
${paraStyle("ReportCode", "Report code", "<w:keepLines/>" + shade(REPORT_LIGHT.bg) + spacing(35, 110) + '<w:ind w:left="100" w:right="100"/>',
    MONO + font(REPORT_LIGHT.text, 19))}
${paraStyle("ReportList", "Report list item", spacing(0, 75) + '<w:ind w:left="245" w:hanging="245"/>', font(REPORT_LIGHT.text, 21))}
${paraStyle("Footer", "footer", "<w:pBdr>" + border("top", REPORT_LIGHT.border) + "</w:pBdr>" + spacing(95, 0) + '<w:jc w:val="right"/>', font(REPORT_LIGHT.dim, 18))}
</w:styles>`;

function textRuns(text: ReportText, properties = ""): string {
  if (typeof text === "string") return run(text, properties);
  return text.map((span) => typeof span === "string"
    ? run(span, properties)
    : run(span.code, MONO + properties)).join("");
}

interface Hyperlinks {
  id(url: string): string;
}

function cellRun(cell: Cell | string, links: Hyperlinks): string {
  if (typeof cell === "string") return run(cell);
  if (cell.url) {
    return `<w:hyperlink r:id="${links.id(cell.url)}">${textRuns(cell.text, LINK_STYLE)}</w:hyperlink>`;
  }
  if (cell.anchor) return `<w:hyperlink w:anchor="${cell.anchor}">${textRuns(cell.text, LINK_STYLE)}</w:hyperlink>`;
  if (!cell.severity) return textRuns(cell.text);
  const [ink, fill] = SEVERITY_INK[cell.severity];
  return textRuns(cell.text, `<w:b/><w:color w:val="${ink}"/>${shade(fill)}`);
}

function wordTable(table: Table, links: Hyperlinks, variant?: "metadata" | "metrics"): string {
  const widths = table.widths.map((pct) => Math.round(TEXT_WIDTH * pct / 100));
  widths[widths.length - 1]! += TEXT_WIDTH - widths.reduce((a, b) => a + b, 0);
  const grid = widths.map((width) => `<w:gridCol w:w="${width}"/>`).join("");
  const metrics = variant === "metrics"
    ? table.headers.map((label) => SEVERITIES.find((s) => s === label.toLowerCase()))
    : [];
  function row(cells: Table["rows"][number], fill: string, style: string, header = false) {
    const columns = cells.map((cell, at) => {
      const severity = metrics[at];
      const palette = severity && SEVERITY_INK[severity];
      const top = severity && header ? `<w:tcBorders>${border("top", SEVERITY_SOLID[severity][1], 12)}</w:tcBorders>` : "";
      const content = palette && typeof cell === "string" ? run(cell, ink(palette[0])) : cellRun(cell, links);
      return `<w:tc><w:tcPr><w:tcW w:w="${widths[at]}" w:type="dxa"/>${top}${shade(palette?.[1] ?? fill)}</w:tcPr>${p(content, style)}</w:tc>`;
    }).join("");
    return `<w:tr><w:trPr><w:cantSplit/>${header ? "<w:tblHeader/>" : ""}</w:trPr>${columns}</w:tr>`;
  }
  const margin = (edge: string, n: number) => `<w:${edge} w:w="${n}" w:type="dxa"/>`;
  const columns = `<w:tblW w:w="${TEXT_WIDTH}" w:type="dxa"/><w:tblBorders>${["top", "left", "bottom", "right"].map((edge) => border(edge, REPORT_LIGHT.border)).join("")}${border("insideH", REPORT_LIGHT.sep)}</w:tblBorders>` +
    `<w:tblLayout w:type="fixed"/><w:tblCellMar>${margin("top", 74)}${margin("left", 112)}${margin("bottom", 74)}${margin("right", 112)}</w:tblCellMar>`;
  const head = row(table.headers, REPORT_LIGHT.title, "ReportHead", true);
  const body = table.rows.map((r, at) => row(r, variant || at % 2 ? REPORT_LIGHT["input-bg"] : "FFFFFF", variant === "metrics" ? "ReportMetric" : "ReportCell")).join("");
  return `<w:tbl><w:tblPr>${columns}</w:tblPr><w:tblGrid>${grid}</w:tblGrid>${head}${body}</w:tbl>`;
}

function wordMetrics(entries: ReportDocument["meta"], links: Hyperlinks, variant: "metadata" | "metrics") {
  return wordTable({
    kind: "table",
    headers: entries.map(([label]) => label),
    widths: [25, 25, 25, 25],
    rows: [entries.map(([, value]) => value)],
  }, links, variant);
}

const DRAWING = "http://schemas.openxmlformats.org/drawingml/2006";
/** The k9w mark, 1.2 inch square, centred. */
function logo(): string {
  const size = 'cx="1097280" cy="1097280"';
  return p(`<w:r><w:drawing><wp:inline xmlns:wp="${DRAWING}/wordprocessingDrawing"><wp:extent ${size}/><wp:docPr id="1" name="k9w logo" descr="k9w"/>` +
    `<a:graphic xmlns:a="${DRAWING}/main"><a:graphicData uri="${DRAWING}/picture"><pic:pic xmlns:pic="${DRAWING}/picture">` +
    '<pic:nvPicPr><pic:cNvPr id="1" name="logo.png"/><pic:cNvPicPr/></pic:nvPicPr>' +
    '<pic:blipFill><a:blip r:embed="rIdLogo"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>' +
    `<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext ${size}/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr>` +
    "</pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r>", "Normal", spacing(360, 120) + CENTRED);
}

const logoBytes = () => Uint8Array.from(atob(logoUrl.slice(logoUrl.indexOf(",") + 1)), (c) => c.charCodeAt(0));

function wordBlock(block: Block, links: Hyperlinks, palette?: SeverityPalette): string {
  const [textColor, fill] = palette ?? [];
  const textStyle = textColor ? ink(textColor) : undefined;
  switch (block.kind) {
    case "heading": {
      const xml = p(run(block.text, textStyle), `Heading${block.level}`, (block.newPage ? "<w:pageBreakBefore/>" : "") + (fill ? shade(fill) : ""));
      if (!block.anchor) return xml;
      // A bookmark around the heading's paragraph: where the index links lead.
      const id = block.anchor.split("_")[1];
      return `<w:bookmarkStart w:id="${id}" w:name="${block.anchor}"/>${xml}<w:bookmarkEnd w:id="${id}"/>`;
    }
    case "analysis":
      return p(run(block.text), "ReportLabel") + block.blocks.map((child) => wordBlock(child, links)).join("\n");
    case "label": return p(textRuns(block.text), "ReportLabel");
    case "paragraph": return p(textRuns(block.text));
    case "lead": return p(textRuns(block.text), "Normal", "<w:keepNext/>");
    case "note": return p(textRuns(block.text), "ReportNote");
    case "code": return p(run(block.text), "ReportCode");
    case "list": return block.items.map((item, i) => {
      const marker = block.start === undefined ? "•" : `${block.start + i}.`;
      const prefix = `${marker}\t`;
      return p(textRuns(typeof item === "string" ? prefix + item : [prefix, ...item]), "ReportList");
    }).join("");
    case "severity": {
      const cells = block.cells.map((cell) => palette && !cell.severity ? textRuns(cell.text, textStyle) : cellRun(cell, links));
      return p(cells.join(run("  ·  ", textStyle)), "ReportMeta", fill ? shade(fill) : "");
    }
    case "area-counts":
      return p(run("By area: ", ink(REPORT_LIGHT.dim)) + block.entries.map(([label, count], at) =>
        run(`${at ? " ·\u00a0" : ""}${label}\u00a0`, ink(REPORT_LIGHT.dim)) + run(count, "<w:b/>"),
      ).join(""));
    case "metrics": return wordMetrics(block.entries, links, "metrics");
    case "table": return wordTable(block, links);
  }
}

const relation = (id: string, type: string, target: string, external = false) =>
  `<Relationship Id="${id}" Type="${OFFICE_REL}/${type}" Target="${exportText(target)}"${external ? ' TargetMode="External"' : ""}/>`;
const relations = (body: string) => `${XML}<Relationships xmlns="${PACKAGE_REL}">${body}</Relationships>`;
const override = (part: string, type: string) =>
  `<Override PartName="/word/${part}.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.${type}+xml"/>`;
const TYPES = `${XML}<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Default Extension="png" ContentType="image/png"/>
${override("document", "document.main")}${override("styles", "styles")}${override("footer1", "footer")}
</Types>`;

export function reportDocx(doc: ReportDocument, now: Date): Uint8Array {
  const ids = new Map<string, string>();
  const links: Hyperlinks = {
    id(url) {
      const prev = ids.get(url);
      if (prev) return prev;
      const id = `rId${ids.size + 3}`;
      ids.set(url, id);
      return id;
    },
  };
  let palette: SeverityPalette | undefined;
  const blocks = doc.blocks.map((block, at) => {
    const next = doc.blocks[at + 1];
    if (block.kind === "heading") {
      const severity = block.level === 2 && next?.kind === "severity" ? next.cells[0]?.severity : undefined;
      palette = severity && SEVERITY_SOLID[severity];
    } else if (block.kind !== "severity") {
      palette = undefined;
    }
    return wordBlock(block, links, palette);
  });
  const body = logo() + p(run("k9w", font(REPORT_LIGHT.logo, 44, true)), "Normal", spacing(0, 40) + CENTRED) +
    p(run(REPORT_TAGLINE, font(REPORT_LIGHT.dim, 22)), "Normal", spacing(0, 160) + CENTRED) +
    p(run(doc.app, ink(REPORT_LIGHT["info-label"])), "ReportLabel", CENTRED) + p(run(REPORT_TITLE), "Title", CENTRED) +
    wordMetrics(doc.meta, links, "metadata") + blocks.join("\n");
  const section = `<w:sectPr><w:footerReference w:type="default" r:id="rId2"/><w:pgSz w:w="${A4_WIDTH}" w:h="${A4_HEIGHT}"/>` +
    `<w:pgMar w:top="850" w:right="${SIDE_MARGIN}" w:bottom="950" w:left="${SIDE_MARGIN}" w:header="400" w:footer="430" w:gutter="0"/></w:sectPr>`;
  const pageNumber = `<w:fldSimple w:instr=" PAGE ">${run("1")}</w:fldSimple>`;
  return zip([
    { name: "[Content_Types].xml", data: TYPES },
    { name: "_rels/.rels", data: relations(relation("rId1", "officeDocument", "word/document.xml")) },
    { name: "word/_rels/document.xml.rels", data: relations(
      relation("rId1", "styles", "styles.xml") + relation("rId2", "footer", "footer1.xml") +
      relation("rIdLogo", "image", "media/logo.png") +
      [...ids].map(([url, id]) => relation(id, "hyperlink", url, true)).join(""),
    ) },
    { name: "word/document.xml", data: `${XML}<w:document xmlns:w="${WORD}" xmlns:r="${OFFICE_REL}"><w:body>${body}${section}</w:body></w:document>` },
    { name: "word/styles.xml", data: STYLES },
    { name: "word/media/logo.png", data: logoBytes() },
    { name: "word/footer1.xml", data: `${XML}<w:ftr xmlns:w="${WORD}">${p(run("Security check report  ·  Page ") + pageNumber, "Footer")}</w:ftr>` },
  ], now);
}
