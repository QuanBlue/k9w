// Renders assets/social-preview.html to assets/social-preview.png (1280x640, GitHub's size for
// a repository's social preview and the og:image of the site).
//
//   node hack/social-preview.mjs
//
// Needs Playwright (npm ci in hack/e2e, or SHOTS_PLAYWRIGHT=<dir that has node_modules/playwright>)
// and ImageMagick "convert". The page is drawn at twice the size and scaled down, so the text is
// sharp. Chromium may need extra shared libraries: point LD_LIBRARY_PATH at them.
import { createRequire } from "node:module";
import { execFileSync } from "node:child_process";
import { dirname, join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { rmSync } from "node:fs";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const pwDir = process.env.SHOTS_PLAYWRIGHT ?? join(root, "hack/e2e");
const { chromium } = createRequire(join(pwDir, "package.json"))("playwright");

const big = join(root, "assets/social-preview@2x.png");
const out = join(root, "assets/social-preview.png");
const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1280, height: 640 }, deviceScaleFactor: 2 });
await page.goto(pathToFileURL(join(root, "assets/social-preview.html")).href);
await page.evaluate(() => document.fonts.ready);
await page.waitForFunction(() => [...document.images].every((i) => i.complete));
await page.screenshot({ path: big });
await browser.close();
execFileSync("convert", [big, "-filter", "Lanczos", "-resize", "1280x640", "-strip", out]);
rmSync(big);
console.log("assets/social-preview.png");
