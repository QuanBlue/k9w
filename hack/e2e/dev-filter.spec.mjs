// Regular expression filters, CPU and memory sort, and the logs of all containers of a pod
// (dev mode, read-only). Uses the "multi" pod (two containers) and "chatter" of fixtures.yaml.
// The sort needs metrics-server; without it the spec checks the message instead.
import { expect, test } from "@playwright/test";
import { BASE, command, expectClean, filter, grid, headers, kubectl, loaded, names, NS, rows, selectRow, title, trackCsp, watch, xshot } from "./lib.mjs";

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  kubectl("-n", NS, "wait", "--for=condition=Ready", "pod/multi", "--timeout=180s");
  page = await browser.newPage({ viewport: { width: 1600, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

async function openPods() {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(title(page)).toContainText(`Pods(${NS})`);
  await loaded(page, 4);
}

const every = async (re) => {
  const n = await names(page);
  return n.length > 0 && n.every((x) => re.test(x));
};

test("/ takes a regular expression, inverts it, and plain text stays a substring", async () => {
  await openPods();
  await filter(page, "^(multi|chatter-)");
  await expect.poll(() => every(/^(multi|chatter-)/)).toBe(true);
  expect(await rows(page).count()).toBe(3);
  await filter(page, "!^chatter");
  await expect.poll(async () => (await names(page)).some((n) => n.startsWith("chatter"))).toBe(false);
  await filter(page, "-r mult.$");
  await expect.poll(() => names(page)).toEqual(["multi"]);
  await filter(page, "ulti");
  await expect.poll(() => names(page)).toEqual(["multi"]);
  await page.keyboard.press("Escape");
  // Other suites roll pods in this namespace, so compare with the pods that are there now,
  // not with a count taken earlier: Esc must bring back every row, not just the filtered one.
  await expect(title(page)).not.toContainText("</");
  await expect.poll(async () => (await names(page)).filter((n) => /^(multi|noshell|crashy|restarted)$/.test(n)).length).toBe(4);
});

test("a wrong expression says why and is matched as plain text; a trap does not hang the page", async () => {
  await openPods();
  await filter(page, "(multi");
  await expect(page.locator(".frame .banner.err, .frame .view-problem.vp-err")).toContainText("Invalid regular expression: missing )");
  await expect(rows(page)).toHaveCount(0);
  await filter(page, "(a+)+(a|a)*(.*){20}!");
  await expect(rows(page)).toHaveCount(0);
  await expect(page.locator(".frame .banner.err, .frame .view-problem.vp-err")).toHaveCount(0);
  await page.keyboard.press("Escape");
  await loaded(page, 4);
});

test("shift-c and shift-m sort the pods by CPU and memory, biggest first", async () => {
  await openPods();
  await grid(page).focus();
  const column = async (name) => {
    const at = (await headers(page)).findIndex((h) => h.replace(/[↑↓]/, "") === name);
    return page.locator(`#main-grid .tbody [role=row] [role=gridcell]:nth-child(${at + 1})`).allInnerTexts();
  };
  const metrics = await expect
    .poll(async () => (await column("CPU")).some((c) => c !== "n/a"), { timeout: 40_000 })
    .toBe(true)
    .then(
      () => true,
      () => false,
    );
  for (const [key, col] of [
    ["Shift+C", "CPU"],
    ["Shift+M", "MEM"],
  ]) {
    await page.keyboard.press(key);
    await expect.poll(() => headers(page)).toContain(`${col}↓`);
    await expect(page).toHaveURL(new RegExp(`sort=-${col}`));
    if (!metrics) {
      await expect(page.locator("body")).toContainText("is metrics-server installed?");
      continue;
    }
    await expect
      .poll(async () => {
        const v = (await column(col)).map((c) => (c === "n/a" ? -1 : Number(c)));
        return v.join() === [...v].sort((a, b) => b - a).join();
      })
      .toBe(true);
    await page.keyboard.press(key);
    await expect.poll(() => headers(page)).toContain(`${col}↑`);
  }
  await xshot(page, "sort-mem");
  await command(page, "no");
  await loaded(page);
  await grid(page).focus();
  await page.keyboard.press("Shift+C");
  await expect.poll(() => headers(page)).toContain("CPU↓");
});

test("shift-l follows every container of a pod, each line behind its container name", async () => {
  await openPods();
  await selectRow(page, "multi");
  const before = w.sent.length;
  await page.keyboard.press("Shift+L");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods/multi/logs\\?c=\\*$`));
  const log = page.locator(".log-view");
  await expect(log).toContainText(/app app line \d+/, { timeout: 30_000 });
  await expect(log).toContainText(/sidecar sidecar line \d+/, { timeout: 30_000 });
  await expect(title(page)).toContainText("<2 containers>");
  const opened = w.sent.slice(before).filter((s) => s.includes('"op":"logs"'));
  expect(opened.map((s) => JSON.parse(s).container).sort()).toEqual(["app", "sidecar"]);
  // "^" is the start of the prefix or of the line.
  await filter(page, "^sidecar$");
  await expect(log).not.toContainText("app line");
  await expect(log).toContainText("sidecar line");
  await filter(page, "line [0-9]*7$");
  await expect(log.locator(".ll").first()).toContainText(/line \d*7$/);
  await xshot(page, "all-containers");
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText(`Pods(${NS})`);
});

test("the container picker of l offers all containers, and ? lists the new keys", async () => {
  await openPods();
  await grid(page).focus();
  await page.keyboard.press("?");
  const help = page.locator(".dialog-help");
  await expect(help).toContainText("Logs (all containers)");
  await expect(help).toContainText("Sort CPU");
  await expect(help).toContainText("Sort Memory");
  await page.keyboard.press("Escape");
  await selectRow(page, "multi");
  await page.keyboard.press("l");
  await page.locator(".picker-item", { hasText: "all containers" }).click();
  await expect(page.locator(".log-view")).toContainText(/sidecar sidecar line \d+/, { timeout: 30_000 });
});

test("no console errors and no CSP violations", async () => {
  await expectClean(page, w);
});
