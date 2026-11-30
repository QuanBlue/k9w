// Dev mode with --feature-ai but without --read-only=false: the assistant works, but a
// proposal is advice only. The card says it is blocked and has nothing to confirm, and
// nothing reaches the cluster.
import { expect, test } from "@playwright/test";
import { acceptNotice, ask, fake, getJson, gotoList, idle, ui } from "./ai-lib.mjs";
import { api, BASE, expectClean, kubectl, NS, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

/** @type {import("@playwright/test").Page} */
let page;
let w;
let U;

test.beforeAll(async ({ browser }) => {
  kubectl("-n", NS, "scale", "deploy/scaler", "--replicas=1");
  await fake.reset();
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
  U = ui(page);
});
test.afterAll(async () => page?.close());

const replicas = () => getJson("-n", NS, "get", "deploy", "scaler").spec.replicas;

test("the server says it is read-only; a scale proposal is shown as advice with no way to confirm", async () => {
  await gotoList(page, "deployments", "scaler");
  await expect(page.locator(".info")).toContainText(/\[RO\]/);
  await page.keyboard.press("a");
  await acceptNotice(page);
  expect((await api(page, "GET", "/api/ai/config")).body.readOnly).toBe(true);
  // A small badge on the welcome model line (the status line once there is a message); the sentence is its tooltip.
  const ro = page.locator(".ai-welcome-meta .ai-ro");
  await expect(ro).toHaveText("read-only");
  await expect(ro).toHaveAttribute("title", "server is read-only: proposals are advice only");
  await expect(page.locator(".ai-foot")).not.toContainText("read-only");

  await ask(page, "scale it [scenario:scale:3]");
  const card = page.locator(".ai-card");
  await expect(card).toBeVisible();
  await expect(card.locator(".ai-card-kind")).toHaveText("Scale");
  // What the server read from the cluster is still shown.
  await expect(card.locator(".ai-fact").filter({ has: page.locator('.ai-fk:text-is("replicas")') })).toContainText("1 → 3");
  await expect(card.locator(".ai-blocked")).toContainText("blocked");
  await expect(card.locator(".ai-blocked")).toContainText("this server is read-only");
  await expect(card.locator(".ai-blocked")).toContainText("Do it by hand");
  await expect(card.getByRole("button", { name: /Confirm/ })).toHaveCount(0);
  await expect(card.getByRole("button", { name: /Force/ })).toHaveCount(0);
  await expect(card.getByRole("button", { name: /Dismiss/ })).toBeVisible();
  await xshot(page, "ai-card-readonly");

  // y does nothing: no write request leaves the page.
  const before = w.requests.length;
  await page.keyboard.press("y");
  await page.waitForTimeout(400);
  expect(w.requests.slice(before).filter((r) => /^(POST|PUT|DELETE) \/api\/(scale|object|restart)/.test(r))).toEqual([]);
  expect(replicas()).toBe(1);
  await expect(card.locator(".ai-card-state")).not.toHaveText("done");
});

test("the person can dismiss the advice; the model is told it was declined and the cluster is untouched", async () => {
  await page.keyboard.press("n");
  await expect(page.locator(".ai-card .ai-card-state")).toHaveText("rejected");
  await idle(page);
  await expect(U.md.last()).toContainText("The result I was given: The person declined this proposal.");
  expect(replicas()).toBe(1);
  // The model was never told that anything was carried out.
  const reqs = await fake.requests();
  expect(reqs.some((r) => r.body.messages.some((m) => m.role === "tool" && /carried out successfully/.test(String(m.content))))).toBe(false);
});

test("a delete and a restart are advice too, with the same blocked text", async () => {
  for (const kind of ["delete:k9w-edit-none", "restart"]) {
    await ask(page, `[scenario:${kind}] go`);
    const card = page.locator(".ai-card").last();
    await expect(card).toBeVisible();
    await expect(card.locator(".ai-blocked")).toContainText(/read-only|does not exist/);
    await expect(card.getByRole("button", { name: /Confirm/ })).toHaveCount(0);
    await expect(card.locator(".ai-name")).toHaveCount(0);
    await page.keyboard.press("n");
    await idle(page);
  }
});

test("no console errors and no CSP violations", async () => {
  await expectClean(page, w);
});
