// The small set of Office Open XML parts used by a Word security report.
import { exportText, REPORT_LIGHT, REPORT_TAGLINE, REPORT_TITLE, SEVERITY_INK, SEVERITY_SOLID, type Block, type Cell, type ReportDocument, type ReportText, type SeverityTile, type Table } from "./securityReport";
import { CODE_COLORS, reportCodeTokens } from "./securityReportCode";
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
${paraStyle("ReportCode", "Report code", "<w:keepLines/>" + shade(CODE_COLORS.background) + spacing(35, 110) + '<w:ind w:left="100" w:right="100"/>',
    MONO + font(CODE_COLORS.text, 19))}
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

function wordTable(table: Table, links: Hyperlinks, metadata = false): string {
  const widths = table.widths.map((pct) => Math.round(TEXT_WIDTH * pct / 100));
  widths[widths.length - 1]! += TEXT_WIDTH - widths.reduce((a, b) => a + b, 0);
  const grid = widths.map((width) => `<w:gridCol w:w="${width}"/>`).join("");
  function row(cells: Table["rows"][number], fill: string, style: string, header = false) {
    const columns = cells.map((cell, at) => {
      return `<w:tc><w:tcPr><w:tcW w:w="${widths[at]}" w:type="dxa"/>${shade(fill)}</w:tcPr>${p(cellRun(cell, links), style)}</w:tc>`;
    }).join("");
    return `<w:tr><w:trPr><w:cantSplit/>${header ? "<w:tblHeader/>" : ""}</w:trPr>${columns}</w:tr>`;
  }
  const margin = (edge: string, n: number) => `<w:${edge} w:w="${n}" w:type="dxa"/>`;
  const columns = `<w:tblW w:w="${TEXT_WIDTH}" w:type="dxa"/><w:tblBorders>${["top", "left", "bottom", "right"].map((edge) => border(edge, REPORT_LIGHT.border)).join("")}${border("insideH", REPORT_LIGHT.sep)}</w:tblBorders>` +
    `<w:tblLayout w:type="fixed"/><w:tblCellMar>${margin("top", 74)}${margin("left", 112)}${margin("bottom", 74)}${margin("right", 112)}</w:tblCellMar>`;
  const head = row(table.headers, REPORT_LIGHT.title, "ReportHead", true);
  const body = table.rows.map((r, at) => row(r, metadata || at % 2 ? REPORT_LIGHT["input-bg"] : "FFFFFF", "ReportCell")).join("");
  return `<w:tbl><w:tblPr>${columns}</w:tblPr><w:tblGrid>${grid}</w:tblGrid>${head}${body}</w:tbl>`;
}

function wordMetadata(entries: ReportDocument["meta"], links: Hyperlinks) {
  return wordTable({
    kind: "table",
    headers: entries.map(([label]) => label),
    widths: [25, 25, 25, 25],
    rows: [entries.map(([, value]) => value)],
  }, links, true);
}

function wordSeverityTiles(tiles: SeverityTile[]): string {
  const gap = 180;
  const width = Math.floor((TEXT_WIDTH - (tiles.length - 1) * gap) / tiles.length);
  const grid = tiles.map((_, at) =>
    `${at ? `<w:gridCol w:w="${gap}"/>` : ""}<w:gridCol w:w="${width}"/>`,
  ).join("");
  const spacer = `<w:tc><w:tcPr><w:tcW w:w="${gap}" w:type="dxa"/></w:tcPr><w:p/></w:tc>`;
  const cells = tiles.map(({ label, count, colors: [color, fill] }) => {
    const frame = count ? "" : `<w:tcBorders>${["top", "left", "bottom", "right"].map((edge) =>
      border(edge, REPORT_LIGHT["input-border"]),
    ).join("")}</w:tcBorders>`;
    const value = p(run(String(count), font(color, 48, true)), "Normal", spacing(125, 15) + CENTRED);
    const caption = p(run(label, font(color, 19, true)), "Normal", spacing(0, 125) + CENTRED);
    return `<w:tc><w:tcPr><w:tcW w:w="${width}" w:type="dxa"/>${frame}${shade(fill)}</w:tcPr>${value}${caption}</w:tc>`;
  }).join(spacer);
  return `<w:tbl><w:tblPr><w:tblW w:w="${TEXT_WIDTH}" w:type="dxa"/><w:tblLayout w:type="fixed"/></w:tblPr><w:tblGrid>${grid}</w:tblGrid><w:tr><w:trPr><w:cantSplit/></w:trPr>${cells}</w:tr></w:tbl>`;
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

function wordBlock(block: Block, links: Hyperlinks, metadata?: Extract<Block, { kind: "severity" }>): string {
  switch (block.kind) {
    case "heading": {
      const severity = metadata?.cells[0]?.severity;
      const [color, fill] = severity ? SEVERITY_SOLID[severity] : [];
      let content = run(block.text, color ? ink(color) : "");
      let properties = block.newPage ? "<w:pageBreakBefore/>" : "";
      if (metadata && severity && color && fill) {
        const [chipInk, chipFill] = SEVERITY_INK[severity];
        const items = metadata.cells.map((cell) => cell.severity
          ? textRuns(cell.text, font(chipInk, 20, true) + shade(chipFill))
          : textRuns(cell.text, '<w:b w:val="0"/>' + font(color, 20)));
        content += '<w:r><w:br/></w:r>' + items.join(run("  ·  ", font(color, 20)));
        const frame = ["top", "left", "bottom", "right"].map((edge) =>
          `<w:${edge} w:val="single" w:sz="4" w:space="4" w:color="${fill}"/>`,
        ).join("");
        properties += `<w:pBdr>${frame}</w:pBdr>${shade(fill)}${spacing(140, 140)}<w:ind w:left="80" w:right="80"/>`;
      }
      const xml = p(content, `Heading${block.level}`, properties);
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
    case "code":
      return p(reportCodeTokens(block.text, block.language).map(({ text, tone }) =>
        run(text, (tone === "comment" ? "<w:i/>" : "") + (tone ? ink(CODE_COLORS[tone]) : "")),
      ).join(""), "ReportCode");
    case "list": return block.items.map((item, i) => {
      const marker = block.start === undefined ? "•" : `${block.start + i}.`;
      const prefix = `${marker}\t`;
      return p(textRuns(typeof item === "string" ? prefix + item : [prefix, ...item]), "ReportList");
    }).join("");
    case "severity":
      return p(block.cells.map((cell) => cellRun(cell, links)).join(run("  ·  ")), "ReportMeta");
    case "summary-counts":
      return block.rows.map(([heading, entries], at) => p(
        run(`${heading}: `, ink(REPORT_LIGHT.dim)) + (entries.map(([label, count], index) =>
          run(`${index ? " ·\u00a0" : ""}${label}\u00a0`, ink(REPORT_LIGHT.dim)) + run(String(count), "<w:b/>"),
        ).join("") || run("nothing checked yet", ink(REPORT_LIGHT.dim))),
        "Normal", (at < block.rows.length - 1 ? "<w:keepNext/>" : "") + spacing(at === 0 ? 115 : 0, 45),
      )).join("\n");
    case "severity-tiles": return wordSeverityTiles(block.tiles);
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
  const blocks = doc.blocks.map((block, at) => {
    const previous = doc.blocks[at - 1];
    const next = doc.blocks[at + 1];
    if (block.kind === "severity" && previous?.kind === "heading" && previous.level === 2 && block.cells[0]?.severity) return "";
    return wordBlock(block, links, block.kind === "heading" && block.level === 2 && next?.kind === "severity" ? next : undefined);
  });
  const body = logo() + p(run("k9w", font(REPORT_LIGHT.logo, 44, true)), "Normal", spacing(0, 40) + CENTRED) +
    p(run(REPORT_TAGLINE, font(REPORT_LIGHT.dim, 22)), "Normal", spacing(0, 160) + CENTRED) +
    p(run(doc.app, ink(REPORT_LIGHT["info-label"])), "ReportLabel", CENTRED) + p(run(REPORT_TITLE), "Title", CENTRED) +
    wordMetadata(doc.meta, links) + blocks.join("\n");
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
