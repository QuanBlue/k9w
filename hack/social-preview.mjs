// Renders assets/social-preview.html to assets/social-preview.png (1280x640, GitHub's size for
// a repository's social preview and the og:image of the site), and the same page with a play
// button to video-thumb.jpg, the link to the intro video in the README and the wiki.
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
import { copyFileSync, rmSync } from "node:fs";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const pwDir = process.env.SHOTS_PLAYWRIGHT ?? join(root, "hack/e2e");
const { chromium } = createRequire(join(pwDir, "package.json"))("playwright");

const source = pathToFileURL(join(root, "assets/social-preview.html")).href;
const big = join(root, "assets/social-preview@2x.png");
const browser = await chromium.launch();

async function render(hash, out, ...options) {
  const page = await browser.newPage({ viewport: { width: 1280, height: 640 }, deviceScaleFactor: 2 });
  await page.goto(source + hash);
  await page.evaluate(() => document.fonts.ready);
  await page.waitForFunction(() => [...document.images].every((i) => i.complete));
  await page.screenshot({ path: big });
  await page.close();
  execFileSync("convert", [big, "-filter", "Lanczos", "-resize", "1280x640", "-strip", ...options, join(root, out)]);
  console.log(out);
}

await render("", "assets/social-preview.png");
await render("#video", "assets/video-thumb.jpg", "-quality", "88");
// The wiki only publishes its own images/ folder.
copyFileSync(join(root, "assets/video-thumb.jpg"), join(root, "docs/wiki/images/video-thumb.jpg"));
await browser.close();
rmSync(big);
