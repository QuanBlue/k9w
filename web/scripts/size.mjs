// Fails when the initial JS (everything index.html loads before any lazy
// chunk) exceeds the budget. Follows static imports; ignores import().
import { readFileSync } from "node:fs";
import { dirname, join, normalize, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const BUDGET = 150 * 1024;
const dist = join(dirname(fileURLToPath(import.meta.url)), "..", "dist");

let html;
try {
  html = readFileSync(join(dist, "index.html"), "utf8");
} catch {
  console.error("size: dist/index.html not found; run `npm run build` first");
  process.exit(1);
}

const entries = new Set();
for (const m of html.matchAll(/<script\b[^>]*\bsrc="([^"]+)"/g)) entries.add(m[1]);
for (const m of html.matchAll(/<link\b[^>]*\brel="modulepreload"[^>]*\bhref="([^"]+)"/g)) entries.add(m[1]);
if (entries.size === 0) {
  console.error("size: no module script found in dist/index.html");
  process.exit(1);
}
if (/<script\b(?![^>]*\bsrc=)[^>]*>\s*\S/.test(html)) {
  console.error("size: index.html contains an inline <script>, which the CSP forbids");
  process.exit(1);
}

const toFile = (url) => normalize(join(dist, url.replace(/^\//, "")));
const staticImport = /(?:^|[;}\s])(?:import|export)\s*(?:[\w$*{}\s,]+?\s*from\s*)?["']([^"']+\.js)["']/g;

const seen = new Map();
const queue = [...entries].map(toFile);
while (queue.length > 0) {
  const file = queue.pop();
  if (seen.has(file)) continue;
  const src = readFileSync(file);
  seen.set(file, gzipSync(src, { level: 9 }).length);
  for (const m of src.toString("utf8").matchAll(staticImport)) {
    const spec = m[1];
    queue.push(spec.startsWith("/") ? toFile(spec) : normalize(join(dirname(file), spec)));
  }
}

let total = 0;
for (const [file, gz] of seen) {
  total += gz;
  console.log(`  ${relative(dist, file).padEnd(40)} ${(gz / 1024).toFixed(1)} KB gz`);
}
const verdict = total <= BUDGET ? "OK" : "OVER BUDGET";
console.log(`initial JS: ${(total / 1024).toFixed(1)} KB gzipped (budget ${BUDGET / 1024} KB) ${verdict}`);
process.exit(total <= BUDGET ? 0 : 1);
