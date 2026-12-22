// Label and fuzzy filters, logs of all pods of a workload, and bookmarks (dev mode, read-only).
// Uses the "chatter" deployment of fixtures.yaml: two pods that print a line every second.
import { expect, test } from "@playwright/test";
import { BASE, command, expectClean, filter, grid, kubectl, loaded, names, natural, NS, row, rows, selectRow, title, trackCsp, watch, xshot } from "./lib.mjs";

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  kubectl("-n", NS, "rollout", "status", "deploy/chatter", "--timeout=180s");
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

const url = () => new URL(page.url());
const query = (name) => url().searchParams.get(name);
const subs = () => w.sent.filter((s) => s.includes('"op":"sub"')).map((s) => JSON.parse(s));
const allNamed = async (re) => {
  const n = await names(page);
  return n.length > 0 && n.every((x) => re.test(x));
};

test("/-l filters on the server, stays in the address and the title, and Esc clears it", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page, 4);
  await filter(page, "-l app=chatter, tier!=frontend");
  await expect.poll(() => rows(page).count()).toBe(2);
  expect(await allNamed(/^chatter-/)).toBe(true);
  await expect(title(page)).toContainText("</-l app=chatter, tier!=frontend>");
  expect(query("filter")).toBe("-l app=chatter, tier!=frontend");
  expect(subs().at(-1).labelSelector).toBe("app=chatter,tier!=frontend");
  await xshot(page, "label-filter");

  // A reload and "back from an object" keep it.
  await page.reload();
  await loaded(page, 2);
  await expect.poll(() => rows(page).count()).toBe(2);
  await grid(page).focus();
  await page.keyboard.press("d");
  await expect(page).toHaveURL(/\/describe$/);
  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText("</-l app=chatter");
  await expect.poll(() => rows(page).count()).toBe(2);

  await grid(page).focus();
  await page.keyboard.press("Escape");
  await expect(title(page)).not.toContainText("</");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await expect.poll(() => rows(page).count()).toBeGreaterThan(3);
});

test("/-l set operators, an empty result, and a selector that is not valid", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page, 4);
  await filter(page, "-l app in (chatter,web),!nothing");
  await expect.poll(() => rows(page).count()).toBe(4);
  expect(await allNamed(/^(chatter|web)-/)).toBe(true);

  const before = subs().length;
  await filter(page, "-l app=(");
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText("label");
  await expect(grid(page)).toBeVisible();
  expect(subs().slice(before).filter((s) => s.labelSelector?.includes("("))).toEqual([]);

  await filter(page, "-l app=does-not-exist");
  await expect(page.locator(".empty-text")).toContainText("No Pods match /-l app=does-not-exist");
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect.poll(() => rows(page).count()).toBeGreaterThan(3);
});

test("/-l combines with the selector of a drill-down", async () => {
  await page.goto(`${BASE}/ns/${NS}/deployments/web/pods`);
  await loaded(page, 2);
  await filter(page, "-l tier=frontend");
  await expect.poll(() => rows(page).count()).toBe(2);
  expect(subs().at(-1).labelSelector).toContain("app=web");
  expect(subs().at(-1).labelSelector).toContain("tier=frontend");
  // The pods of the filter alone are not added to the deployment's.
  await filter(page, "-l app=chatter");
  await expect(page.locator(".empty-text")).toContainText("No Pods match");
  await page.keyboard.press("Escape");
  await expect.poll(() => rows(page).count()).toBe(2);
});

test("/-f matches names fuzzily and marks the characters; the order is in the address too", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page, 4);
  await filter(page, "-f chtr");
  await expect.poll(() => rows(page).count()).toBe(2);
  expect(await allNamed(/^chatter-/)).toBe(true);
  await expect(page.locator("#main-grid mark.fz").first()).toBeVisible();
  expect(query("filter")).toBe("-f chtr");
  await grid(page).focus();
  await page.keyboard.press("Shift+N");
  await page.keyboard.press("Shift+N");
  await expect.poll(() => query("sort")).toBe("-NAME");
  await page.reload();
  await loaded(page, 2);
  await expect(page.locator("#main-grid [role=columnheader]").first()).toHaveText("NAME↓");
  // The rows come in watch order and are sorted when the list settles: wait for that, not the first frame.
  await expect
    .poll(async () => {
      const n = await names(page);
      return n.length === 2 && n.join() === [...n].sort(natural).reverse().join();
    })
    .toBe(true);
});

test("l on a deployment shows the logs of all its pods, and follows them as they come and go", async () => {
  await page.goto(`${BASE}/ns/${NS}/deployments`);
  await loaded(page);
  await selectRow(page, "chatter");
  await page.keyboard.press("l");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/deployments/chatter/logs$`));
  await expect(title(page)).toContainText(`${NS}/chatter`);
  await expect(title(page)).toContainText("<2 pods, 2 containers>");
  const pods = kubectl("-n", NS, "get", "pods", "-l", "app=chatter", "-o", "jsonpath={.items[*].metadata.name}").trim().split(/\s+/);
  expect(pods).toHaveLength(2);
  const log = page.locator(".log-view");
  const tags = page.locator(".log-view .ll-tag");
  for (const p of pods) await expect(log).toContainText(`${p}/main chatter ${p} line`, { timeout: 30_000 });
  await expect.poll(async () => new Set(await tags.evaluateAll((els) => els.map((e) => e.className))).size).toBeGreaterThan(1);
  await xshot(page, "multi-logs");

  // The filter reads the prefix while it is shown; p hides it.
  await filter(page, pods[0]);
  await expect.poll(async () => (await tags.allInnerTexts()).every((t) => t.startsWith(pods[0]))).toBe(true);
  await page.keyboard.press("Escape");
  await page.keyboard.press("p");
  await expect(tags).toHaveCount(0);
  await page.keyboard.press("p");
  await expect(tags.first()).toBeVisible();

  // A range restarts every stream.
  await page.keyboard.press("2");
  await expect(title(page)).toContainText("[1m]");
  for (const p of pods) await expect(log).toContainText(`chatter ${p} line`);

  // A pod that is replaced: the old one ends with a marker, the new one is picked up.
  await page.keyboard.press("0");
  kubectl("-n", NS, "delete", "pod", pods[0], "--wait=false");
  await expect(log).toContainText(`pod ${pods[0]} is gone`, { timeout: 60_000 });
  let fresh = "";
  await expect
    .poll(
      () => {
        const now = kubectl("-n", NS, "get", "pods", "-l", "app=chatter", "-o", "jsonpath={.items[*].metadata.name}").trim().split(/\s+/);
        fresh = now.find((p) => !pods.includes(p)) ?? "";
        return fresh;
      },
      { timeout: 60_000 },
    )
    .not.toBe("");
  await expect(log).toContainText(`${fresh}/main chatter ${fresh} line`, { timeout: 60_000 });
  await expect(title(page)).toContainText("<2 pods, 2 containers>", { timeout: 60_000 });

  // Leaving closes the streams.
  const before = w.sent.filter((s) => s.includes('"op":"close"')).length;
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/deployments`));
  await expect.poll(() => w.sent.filter((s) => s.includes('"op":"close"')).length).toBeGreaterThanOrEqual(before + 2);
});

test("l on a service reads the pods of its selector", async () => {
  await page.goto(`${BASE}/ns/${NS}/services`);
  await loaded(page);
  await selectRow(page, "web");
  await page.keyboard.press("l");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/services/web/logs$`));
  await expect(title(page)).toContainText("<2 pods, 2 containers>");
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help").first()).toContainText("Toggle Prefix");
  await page.keyboard.press("Escape");
});

test("bookmarks: shift-b keeps a view, :bm opens, renames and deletes it", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page, 4);
  await page.evaluate(() => Object.keys(localStorage).filter((k) => k.startsWith("k9w.bookmarks:")).forEach((k) => localStorage.removeItem(k)));
  await filter(page, "-l app=chatter");
  await expect.poll(() => rows(page).count()).toBe(2);
  await grid(page).focus();
  await page.keyboard.press("Shift+B");
  const name = page.locator("#bookmark-name");
  await expect(name).toBeFocused();
  await expect(name).toHaveValue(`pods ${NS} /-l app=chatter`);
  await expect(page.locator(".overlay.menu-backdrop")).toHaveCount(1);
  // Esc on a changed name asks first.
  await page.keyboard.type("my chatter");
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: "<Keep editing>" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(name).toBeFocused();
  await xshot(page, "bookmark-dialog");
  await page.keyboard.press("Enter");
  await expect(page.locator(".flash")).toContainText("bookmarked: my chatter");
  await expect(page.locator(".overlay")).toHaveCount(0);

  await command(page, "bm");
  await expect(page).toHaveURL(/\/ns\/_\/k9w-bookmarks$/);
  await expect(title(page)).toContainText("Bookmarks");
  await expect(rows(page)).toHaveCount(1);
  await expect(row(page, "my chatter")).toContainText("-l app=chatter");
  await page.reload(); // kept in this browser
  await expect(rows(page)).toHaveCount(1);
  await grid(page).focus();
  await xshot(page, "bookmarks");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods\\?filter=-l%20app%3Dchatter$`));
  await expect.poll(() => rows(page).count()).toBe(2);
  await expect(title(page)).toContainText("</-l app=chatter>");
  await grid(page).focus();
  await page.keyboard.press("Escape"); // clears the filter
  await page.keyboard.press("Escape"); // back to the bookmarks
  await expect(page).toHaveURL(/\/ns\/_\/k9w-bookmarks$/);

  await expect(rows(page)).toHaveCount(1);
  await grid(page).focus();
  await page.keyboard.press("r");
  await expect(name).toHaveValue("my chatter");
  await page.keyboard.type("renamed");
  await page.keyboard.press("Enter");
  await expect(row(page, "renamed")).toHaveCount(1);
  await expect(grid(page)).toBeFocused();
  await page.keyboard.press("Control+d");
  await page.getByRole("button", { name: "<Delete>" }).click();
  await expect(rows(page)).toHaveCount(0);
  await expect(page.locator(".empty")).toContainText("No bookmarks yet");
});

test("nothing on the console and no CSP violation", async () => {
  await expectClean(page, w);
});
