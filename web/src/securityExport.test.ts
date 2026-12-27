import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { buildSecurityDocx, buildSecurityExport, buildSecurityHtml, HTML_SCRIPT } from "./securityExport";
import { REPORT_LIGHT } from "./securityReport";
import { reportCodeTokens } from "./securityReportCode";
import type { ReportAnalysis } from "./securityReportAnalysis";
import { FAKE_EXPORT_META, FAKE_REPORT } from "./test/securityReport";
import { unzip } from "./test/zip";

const HOSTILE = '<script>alert("x")</script> & \u202e\u0001\uD800\uFFFE';
const ESCAPED = "&lt;script&gt;alert(&quot;x&quot;)&lt;/script&gt; &amp; ‹U+202E›";
const SEVERITY_COLOURS = [
  { label: "Critical", header: "DC2626", text: "FFFFFF", ink: "B91C1C", pale: "FEE2E2", category: "Endpoints" },
  { label: "High", header: "F97316", text: "FFFFFF", ink: "C2410C", pale: "FFEDD5", category: "Images" },
  { label: "Medium", header: "EAB308", text: "FFFFFF", ink: "854D0E", pale: "FEF9C3", category: "Access" },
  { label: "Low", header: "666666", text: "FFFFFF", ink: "444444", pale: "EEEEEE", category: "Settings" },
];

function hostileReport() {
  const report = structuredClone(FAKE_REPORT);
  report.state = "running";
  report.truncated = 13;
  report.gaps[0]!.text = HOSTILE;
  report.findings[2]!.title = HOSTILE;
  report.findings[2]!.container = HOSTILE;
  report.findings[2]!.evidence = [HOSTILE];
  report.advice[report.findings[2]!.rule]!.sample = `value: ${HOSTILE}\n  nested: true`;
  report.findings[1]!.image!.cves!.push({ id: 'javascript:alert(1)"', package: HOSTILE, severity: "high" });
  return report;
}

function expectReportOrder(content: string) {
  const headings = ["Security check report", "Cluster", "Scan finished", "Exported at", "Exported by",
    "Summary", "Not checked", "Problem index", "Problem details", "Accepted risks", "Resolved findings"];
  let after = 0;
  for (const heading of headings) {
    const index = content.indexOf(heading, after);
    expect(index, heading).toBeGreaterThanOrEqual(after);
    after = index + heading.length;
  }
  expect(content).toContain("5 active · 1 accepted · 1 resolved");
  expect(content).toContain("Unchecked parts are not safe");
  expect(content).toContain("Workloads");
  expect(content).toContain("checkout-api");
  expect(content).toContain("catalog-api");
  expect(content).toContain("returns-worker");
  expect(content).toContain("checkout-database");
  expect(content).toContain("Sample YAML");
  expect(content).toContain("How to verify");
  expect(content).toContain("CVE-2026-900103");
  expect(content).toContain("47.2%");
  expect(content).toContain("3.0.15-r1");
  expect(content).toContain("sam.ops@example.test");
  expect(content).toContain("Until (UTC)");
  expect(content).toContain("2027-01-20 00:00:00");
  expect(content).toContain("A non-root build is scheduled for January");
  expect(content).toContain("Namespace has no network policy");
}

describe("HTML security export", () => {
  it("has printable tables, groups problems worst first and keeps the full snapshot", () => {
    const html = buildSecurityHtml(FAKE_REPORT, FAKE_EXPORT_META);
    expectReportOrder(html);
    expect(html).toMatch(/<h3>Management endpoint exposed<\/h3>[\s\S]+<h3>Container image has vulnerable packages<\/h3>/);
    expect(html).toMatch(/<a href="#problem_1">Management endpoint exposed<\/a><\/td><td>2<\/td><td>Public \(config\)/);
    expect(html).toContain('id="problem_1"');
    expect(html).toContain('href="#top"');
    expect(html).toMatch(/Container image has vulnerable packages<\/a><\/td><td>2<\/td><td>Cluster/);
    expect(html).toContain('href="#problem_5">Container runs as root (accepted risk)</a>');
    expect(html).toContain("<h3>Container runs as root (accepted risk)</h3>");
    expect(html.match(/<h3>Management endpoint exposed<\/h3>/g)).toHaveLength(1);
    expect(html.match(/<h4>Image vulnerabilities<\/h4>/g)).toHaveLength(1);
    expect(html).toContain('class="chip"');
    expect(html).toContain("<thead>");
    expect(html).toContain("table-header-group");
    expect(html).toContain("break-before: page");
    expect(html).toContain("overflow-wrap: anywhere");
    expect(html).toContain('href="https://nvd.nist.gov/vuln/detail/CVE-2026-900101"');
    const icon = html.match(/<link rel="icon" type="image\/svg\+xml" href="data:image\/svg\+xml,([^"]+)">/);
    expect(icon).not.toBeNull();
    const svg = decodeURIComponent(icon![1]!);
    expect(svg).toContain('xmlns="http://www.w3.org/2000/svg"');
    expect(html).toContain(svg);
    // All assets are inline, with one fixed script for the report controls.
    expect(html.replace(`<script>${HTML_SCRIPT}</script>`, "").replace(icon![0], "")).not.toMatch(/<script|<link|@import|<img|src=/i);
    expect(html).toContain('<details class="problem" id="problem_1" data-sev="4" open>');
    expect(html).toContain("Expand all");
    // The cover (logo, k9w, scan and summary) is a page of its own.
    const [cover] = html.split('<section class="sheet">');
    expect(cover).toContain('<svg class="logo"');
    expect(cover).toContain('<p class="name">k9w</p>');
    expect(cover).toContain("Summary</h2>");
    expect(cover).toContain('<div class="summary-counts"><p>By area: <span>Endpoints <strong>2</strong></span> <span>· Images <strong>1</strong></span> <span>· Settings <strong>1</strong></span> <span>· Access <strong>1</strong></span></p>');
    expect(cover).toContain('<p>Checked: <span>Workloads <strong>37</strong></span> <span>· Services <strong>19</strong></span> <span>· Routes <strong>8</strong></span> <span>· Probes <strong>64</strong></span> <span>· Images <strong>21</strong></span></p></div>');
    expect(cover?.match(/<dl class="severity-tiles">/g)).toHaveLength(1);
    expect(cover).toContain("header { padding-top: 2rem; }");
    expect(html).toContain("<code>Deployment / checkout-api</code>");
    expect(html).toContain("<code>shop/checkout:8080/actuator/env</code> · HTTP 200");
    expect(html).toContain("Configured public path <code>/checkout/actuator/env</code>");
    expect(html).toContain("<code>Secret shop/checkout-database</code>");
    expect(html).toContain("<code>3.0.15-r1</code>");
    expect(cover).not.toContain("Not checked</h2>");
    for (const [at, { label, header, text, ink, pale }] of SEVERITY_COLOURS.entries()) {
      expect(html).toContain(`.problem[data-sev="${4 - at}"] > summary { background: #${header}; color: #${text}; }`);
      const tileStyle = label === "Low" ? ' class="zero" style="background:#FCFBF8;color:#60666F"' : ` style="background:#${header};color:#${text}"`;
      expect(cover).toContain(`<div${tileStyle}><dt>${label}</dt>`);
      expect(html).toContain(`<span class="chip" style="color:#${ink};background:#${pale}">${label}</span>`);
    }
    expect(html).toContain('<table class="index">');
  });

  it("uses the app's k9w-light tokens for the terminal layout on screen and in print", () => {
    const appStyles = readFileSync(new URL("./styles.css", import.meta.url), "utf8");
    const [screen, print] = buildSecurityHtml(FAKE_REPORT, FAKE_EXPORT_META).split("@media print");
    expect(screen).toContain("color-scheme: light");
    expect(screen).toContain("font: 15px/1.55 system-ui, \"Segoe UI\", sans-serif");
    expect(screen).toContain("th { background: var(--title); color: var(--cursor-fg); }");
    expect(screen).toMatch(/\.code-block \{[^}]*background: #282A36; color: #F8F8F2;[^}]*print-color-adjust: exact/);
    expect(print).toContain(".toolbar, .top, .code-copy { display: none; }");
    expect(print).toContain("--surface: #fff");
    expect(print).not.toContain("color-scheme: dark");
    for (const [token, light] of Object.entries(REPORT_LIGHT)) {
      expect(appStyles.toLowerCase()).toContain(`--${token}: light-dark(#${light.toLowerCase()},`);
      expect(screen).toContain(`--${token}: #${light};`);
    }
  });

  it("fills a nonzero Low cover tile with neutral gray in both formats", () => {
    const report = structuredClone(FAKE_REPORT);
    report.findings.find((finding) => finding.severity === "low")!.accepted = undefined;
    const html = buildSecurityHtml(report, FAKE_EXPORT_META);
    expect(html).toContain('<div style="background:#666666;color:#FFFFFF"><dt>Low</dt><dd>1</dd></div>');
    const doc = unzip(buildSecurityDocx(report, FAKE_EXPORT_META))["word/document.xml"]!;
    const tile = doc.split("</w:tc>").find((cell) => cell.includes('w:fill="666666"') && cell.includes(">Low</w:t>"));
    expect(tile).toContain('<w:color w:val="FFFFFF"/><w:sz w:val="48"/></w:rPr><w:t xml:space="preserve">1</w:t>');
  });

  it("escapes hostile cluster strings and only links validated CVE IDs", () => {
    const html = buildSecurityHtml(hostileReport(), { ...FAKE_EXPORT_META, cluster: HOSTILE });
    expect(html).toContain(ESCAPED);
    expect(html).toContain('javascript:alert(1)&quot;');
    expect(html.replace(`<script>${HTML_SCRIPT}</script>`, "")).not.toMatch(/<script|href="javascript:|[\u0001\uD800\uFFFE]/u);
    expect(html).toContain("A scan is still running");
    expect(html).toContain("omitted 13 lower-priority findings");
  });

  it("explains limited coverage even when a scan returns empty lists", () => {
    const html = buildSecurityHtml({ ...FAKE_REPORT, state: "running", finished: undefined, findings: [], gaps: [], resolved: [] }, FAKE_EXPORT_META);
    expect(html).toContain("The first scan is still running");
    expect(html).toContain("Unchecked parts are not safe");
    expect(html).toContain("The scan recorded no specific gaps");
    expect(html).toContain("There are no current findings");
    expect(html).not.toContain(">Problem details</h2>");
  });
});

describe("optional report analysis", () => {
  it("escapes AI text, formats its headings, lists and code, and reports missing sections", () => {
    const analysis: ReportAnalysis = {
      model: "Example model",
      summary: { text: "## Hành động ưu tiên\n\n1. Review the route\n2. Limit management access\n\nCheck `/actuator/env` now.\n\n[Reference](https://example.test/track)" },
      problems: new Map([
        ["checkout-endpoint", { text: `## Kiểm tra\n\n- Review access\n\n${HOSTILE}\n\n~~~yaml\nmanagement: disabled\n~~~\n\n![image](https://example.test/image)`, samples: 1, total: 2, note: "Review the remaining records." }],
        ["cart-image", { note: "The model was unavailable." }],
      ]),
    };
    const meta = { ...FAKE_EXPORT_META, analysis };
    const html = buildSecurityHtml(FAKE_REPORT, meta);
    const parts = unzip(buildSecurityDocx(FAKE_REPORT, meta));
    const doc = parts["word/document.xml"]!;
    for (const content of [html, doc]) {
      expect(content).toContain("AI-generated. Review the analysis before acting. It may be wrong. Model: Example model.");
      expect(content).toContain("5 active · 1 accepted · 1 resolved");
      expect(content).toContain("1 of 5 current problems");
      expect(content).toContain("Hành động ưu tiên");
      expect(content).toContain("Analysis unavailable. The model was unavailable.");
      expect(content).toContain("1 of 2 finding records");
      expect(content).toContain(ESCAPED);
      expect(content.replace(`<script>${HTML_SCRIPT}</script>`, "")).not.toMatch(/<script|<img|[\u0001\uD800\uFFFE]/u);
    }
    expect(html).toContain("<h4>Kiểm tra</h4>");
    expect(html).toContain('<ol start="1"');
    expect(html).toContain("<ul><li>Review access</li></ul>");
    expect(html).toContain('<pre><code><span class="code-key">management</span>: <span class="code-string">disabled</span></code></pre>');
    expect(html).toContain("<p>Check <code>/actuator/env</code> now.</p>");
    const problemAnalysis = [...html.matchAll(/<details class="analysis"><summary>AI-generated analysis<\/summary>([\s\S]*?)<\/details>/g)];
    expect(problemAnalysis).toHaveLength(5);
    expect(problemAnalysis[0]?.[1]).toContain("1 of 2 finding records");
    expect(problemAnalysis[0]?.[1]).toContain("<h4>Kiểm tra</h4>");
    expect(problemAnalysis[0]?.[1]).toContain("Review the remaining records.");
    expect(problemAnalysis[1]?.[1]).toContain("Analysis unavailable. The model was unavailable.");
    expect(html).toMatch(/<section class="report-section new-page">\s*<h2>AI summary and action plan<\/h2>\s*<p class="note">/);
    expect(html).not.toContain('href="https://example.test/');
    expect(doc).toMatch(/ReportLabel[^\n]+Kiểm tra/);
    expect(doc).toMatch(/>1\.<\/w:t><w:tab\/>[^\n]*>Review the route<\/w:t>/);
    expect(doc).toMatch(/Check <\/w:t><\/w:r><w:r><w:rPr><w:rFonts [^\n]+>\/actuator\/env<\/w:t><\/w:r><w:r><w:t xml:space="preserve"> now\./);
    expect(doc).toMatch(/ReportCode[^\n]+w:color w:val="FF5F87"[^\n]+>management<\/w:t>[^\n]+w:color w:val="F1FA8C"[^\n]+>disabled/);
    expect(parts["word/_rels/document.xml.rels"]).not.toContain("example.test");
  });

  it("highlights code without losing whitespace or letting tokens inject markup", () => {
    const yaml = 'settings:\n  message: "<script>alert(1)</script> & text"\n  count: 37 # sample\n  enabled: false';
    const shell = 'DIR="foo # bar" # comment\r\nprintf %s "$DIR"';
    const json = '{"count": 37, "enabled": false, "message": "<script>"}';
    for (const [lang, source] of [["yaml", yaml], ["bash", shell], ["json", json]] as const) {
      expect(reportCodeTokens(source, lang).map((token) => token.text).join("")).toBe(source);
    }
    expect(reportCodeTokens(json, "json").filter((token) => token.tone === "literal").map((token) => token.text)).toEqual(["37", "false"]);
    expect(reportCodeTokens(shell, "bash")).toContainEqual({ text: "# comment", tone: "comment" });
    expect(reportCodeTokens(json, "unknown")).toEqual([{ text: json }]);
    const meta = {
      ...FAKE_EXPORT_META,
      analysis: {
        summary: { text: `~~~yaml\n${yaml}\n~~~\n\n> ~~~bash\n> ${shell.replace("\r\n", "\r\n> ")}\n> ~~~\n\n- Example\n  ~~~json\n  ${json.replace(", ", ",\r\n   \r\n    ")}\n  ~~~` },
        problems: new Map(),
      },
    };
    const report = hostileReport();
    report.advice[report.findings[2]!.rule]!.sample = "settings:\r\n\tname: test\r  enabled: false  \n";
    const html = buildSecurityHtml(report, meta);
    const codes = [...html.matchAll(/<pre><code>([\s\S]*?)<\/code><\/pre>/g)].map((match) => match[1]);
    const plain = codes.map((code) => code?.replace(/<\/?span[^>]*>/g, ""));
    expect(plain).toContain("settings:&#13;\n\tname: test&#13;  enabled: false  \n");
    expect(plain).toContain(yaml.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;").replaceAll('"', "&quot;"));
    expect(codes).toContain('<span class="code-key">DIR</span>=<span class="code-string">&quot;foo # bar&quot;</span> <span class="code-comment"># comment</span>&#13;\nprintf %s <span class="code-string">&quot;$DIR&quot;</span>');
    expect(codes.find((code) => code?.startsWith("{"))).toContain('&#13;\n<span class="code-indent"> </span>&#13;\n<span class="code-indent">  </span><span class="code-key">&quot;enabled&quot;</span>: <span class="code-literal">false</span>');
    expect(html).toContain('<span class="code-indent">  </span><span class="code-key">count</span>: <span class="code-literal">37</span> <span class="code-comment"># sample</span>');
    expect(html).toContain('.code-comment { color: #929FCC; font-style: italic; }');
    expect(html.match(/aria-label="Copy code"/g)).toHaveLength(codes.length);
    const doc = unzip(buildSecurityDocx(FAKE_REPORT, meta))["word/document.xml"]!;
    expect(doc).toContain("&lt;script&gt;alert(1)&lt;/script&gt; &amp; text");
    expect(doc).toContain('w:color w:val="BD93F9"/></w:rPr><w:t xml:space="preserve">37</w:t>');
    expect(doc).toContain('<w:i/><w:color w:val="929FCC"/></w:rPr><w:t xml:space="preserve"># sample</w:t>');
  });

  it("keeps the ordinary reports free of analysis sections when the option is off", () => {
    const meta = { ...FAKE_EXPORT_META, analysis: undefined };
    const html = buildSecurityHtml(FAKE_REPORT, meta);
    const docx = buildSecurityDocx(FAKE_REPORT, meta);
    expect(html).toEqual(buildSecurityHtml(FAKE_REPORT, FAKE_EXPORT_META));
    expect(docx).toEqual(buildSecurityDocx(FAKE_REPORT, FAKE_EXPORT_META));
    expect(html).not.toContain("AI-generated");
    expect(html).not.toContain('<details class="analysis"');
    expect(unzip(docx)["word/document.xml"]).not.toContain("AI-generated");
  });
});

describe("Word security export", () => {
  it("packages Word parts, styled headings, a repeating table header and an A4 page footer", () => {
    const parts = unzip(buildSecurityDocx(FAKE_REPORT, FAKE_EXPORT_META));
    expect(Object.keys(parts).sort()).toEqual([
      "[Content_Types].xml", "_rels/.rels", "word/_rels/document.xml.rels", "word/document.xml", "word/footer1.xml", "word/media/logo.png", "word/styles.xml",
    ]);
    const doc = parts["word/document.xml"]!;
    expectReportOrder(doc);
    expect(doc).toContain('<w:pStyle w:val="Heading1"/>');
    expect(doc).toContain('<w:pStyle w:val="Heading2"/>');
    expect(doc).toMatch(/Heading2[^\n]*>Container runs as root \(accepted risk\)<\/w:t>/);
    expect(doc).toContain("<w:tblHeader/>");
    expect(doc).toMatch(/<w:spacing w:before="115" w:after="45"\/><\/w:pPr><w:r><w:rPr><w:color w:val="60666F"\/><\/w:rPr><w:t xml:space="preserve">By area: /);
    expect(doc).toMatch(/<w:spacing w:before="0" w:after="45"\/><\/w:pPr><w:r><w:rPr><w:color w:val="60666F"\/><\/w:rPr><w:t xml:space="preserve">Checked: /);
    expect(doc).toContain('<w:t xml:space="preserve">Workloads </w:t></w:r><w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">37</w:t>');
    expect(doc).toContain('<w:t xml:space="preserve">Endpoints </w:t></w:r><w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">2</w:t>');
    expect(doc).toMatch(/<w:rFonts w:ascii="Consolas"[^>]+\/><\/w:rPr><w:t xml:space="preserve">Deployment \/ checkout-api/);
    expect(doc).toContain('<a:blip r:embed="rIdLogo"/>');
    expect(doc).toMatch(/w:color w:val="BB480C"[^\n]+>k9w<\/w:t>/);
    expect(parts["word/styles.xml"]).toMatch(/w:styleId="ReportCode"[^\n]+w:fill="282A36"[^\n]+w:color w:val="F8F8F2"/);
    expect(doc).toMatch(/w:fill="08737A"[^\n]+w:pStyle w:val="ReportHead"/);
    expect(doc).toMatch(/<w:tblBorders><w:top [^\n]+<w:right /);
    expect(parts["word/styles.xml"]).toMatch(/w:styleId="Heading1"[^\n]+w:color w:val="08737A"/);
    expect(parts["word/styles.xml"]).toMatch(/w:styleId="ReportHead"[^\n]+w:color w:val="FFFFFF"/);
    for (const { label, header, text, ink, pale, category } of SEVERITY_COLOURS) {
      const shading = `<w:shd w:val="clear" w:color="auto" w:fill="${header}"/>`;
      const palette = `<w:shd w:val="clear" w:color="auto" w:fill="${pale}"/>`;
      const textStyle = `<w:color w:val="${text}"/>`;
      const title = doc.split("\n").find((line) => line.includes('<w:pStyle w:val="Heading2"/>') && line.includes(shading));
      expect(title).toContain(`${textStyle}</w:rPr><w:t xml:space="preserve">`);
      expect(title).toContain(`<w:r><w:br/></w:r>`);
      expect(title).toContain(`<w:t xml:space="preserve">${category}</w:t></w:r></w:p>`);
      expect(title).toContain(`<w:t xml:space="preserve">${label}</w:t>`);
      const tileFill = label === "Low" ? "FCFBF8" : header;
      const tileInk = label === "Low" ? "60666F" : text;
      expect(doc).toMatch(new RegExp(`w:fill="${tileFill}"[^\n]+w:color w:val="${tileInk}"/><w:sz w:val="48"[^\n]+>${label}</w:t>`));
      expect(doc).toContain(`<w:b/><w:color w:val="${ink}"/>${palette}</w:rPr><w:t xml:space="preserve">${label}</w:t>`);
    }
    expect(doc).toMatch(/<w:pageBreakBefore\/><\/w:pPr><w:r><w:t xml:space="preserve">Not checked/);
    expect(doc).toContain('<w:shd w:val="clear"');
    expect(doc).toContain('<w:pStyle w:val="ReportCode"/>');
    expect(doc).toContain('w:pgSz w:w="11906" w:h="16838"');
    expect(doc).toContain('w:footerReference w:type="default" r:id="rId2"');
    expect(parts["word/footer1.xml"]).toContain('w:instr=" PAGE "');
    expect(parts["word/styles.xml"]).toContain('w:outlineLvl w:val="0"');
    expect(parts["word/styles.xml"]).toContain('w:outlineLvl w:val="1"');
    expect(parts["word/styles.xml"]).toContain('w:ascii="Consolas"');

    const types = parts["[Content_Types].xml"]!;
    expect(types).toContain('Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"');
    for (const [part, mime] of [["document", "document.main"], ["styles", "styles"], ["footer1", "footer"]]) {
      expect(types).toContain(`PartName="/word/${part}.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.${mime}+xml"`);
    }
    expect(parts["_rels/.rels"]).toContain('/officeDocument" Target="word/document.xml"');
    const rels = parts["word/_rels/document.xml.rels"]!;
    expect(rels).toContain('/styles" Target="styles.xml"');
    expect(rels).toContain('/footer" Target="footer1.xml"');
    expect(rels).toContain('/hyperlink" Target="https://nvd.nist.gov/vuln/detail/CVE-2026-900101" TargetMode="External"');
    expect(doc).toContain('<w:hyperlink r:id="rId3">');
  });

  it("renders hostile data as escaped text, strips illegal XML characters and rejects malformed links", () => {
    const parts = unzip(buildSecurityDocx(hostileReport(), { ...FAKE_EXPORT_META, exportedBy: HOSTILE }));
    const doc = parts["word/document.xml"]!;
    expect(doc).toContain(ESCAPED);
    expect(doc).toContain('javascript:alert(1)&quot;');
    expect(doc).toContain("<w:br/>");
    expect(doc).toContain("A scan is still running");
    expect(doc).toContain("omitted 13 lower-priority findings");
    for (const [name, xml] of Object.entries(parts)) if (!name.endsWith(".png")) expect(xml).not.toMatch(/<script|[\u0001\uD800\uFFFE]/u);
    expect(parts["word/_rels/document.xml.rels"]).not.toContain("javascript:");
  });

  it("provides safe download names and the expected MIME types", () => {
    const meta = { ...FAKE_EXPORT_META, cluster: "../shop/cluster" };
    expect(buildSecurityExport("html", FAKE_REPORT, meta)).toMatchObject({
      name: "k9w-security-shop-cluster-2026-12-26.html", mime: "text/html;charset=utf-8",
    });
    expect(buildSecurityExport("docx", FAKE_REPORT, meta)).toMatchObject({
      name: "k9w-security-shop-cluster-2026-12-26.docx",
      mime: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    });
  });
});
