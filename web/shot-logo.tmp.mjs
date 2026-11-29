import { chromium } from "playwright";
const b = await chromium.launch();
const p = await b.newPage({ viewport: { width: 1920, height: 1080 } });
for (const theme of ["k9s", "k9w-light"]) {
  await p.goto("http://127.0.0.1:18094/");
  await p.evaluate((t) => localStorage.setItem("k9w.theme", t), theme);
  await p.reload();
  await p.waitForSelector(".logo");
  await p.waitForTimeout(800);
  await p.screenshot({ path: `/tmp/logo-${theme}.png`, clip: { x: 0, y: 0, width: 1920, height: 160 } });
}
await b.close();
