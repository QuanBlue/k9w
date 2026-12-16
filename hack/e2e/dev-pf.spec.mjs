// Port forwarding in dev mode with a separate origin
// (--port-forward-origin=http://localhost:<port>, the app on 127.0.0.1): a
// Service forward, the containers view, the two hosts kept apart, and :pf.
import { spawn } from "node:child_process";
import { connect } from "node:net";
import { fileURLToPath } from "node:url";
import { expect, test } from "@playwright/test";
import { BASE, choose, command, expectOptions, expectClean, loaded, ORIGIN, PREFIX, rows, selectRow, title, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const PFNS = "k9w-e2e-pf";
const SANDBOX = "sandbox allow-scripts allow-forms allow-popups allow-downloads allow-modals";
const PF_ORIGIN = process.env.E2E_PF_ORIGIN; // set by run.sh

/** @type {import("@playwright/test").Page} */
let page;
let w;
let link;

test.beforeAll(async ({ browser }) => {
  if (!PF_ORIGIN) throw new Error("E2E_PF_ORIGIN is not set; run hack/e2e/run.sh");
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.context().close());

const dialog = () => page.locator(".pf-dialog");

test("a Service forward is served on the separate origin", async () => {
  await page.goto(`${BASE}/ns/${PFNS}/services`);
  await loaded(page);
  await selectRow(page, "pf-web");
  await page.keyboard.press("Shift+F");
  await expectOptions(dialog().locator("#pf-choice"), ["http: 80 → http"]);
  await expect(dialog().locator("#pf-port")).toHaveValue("80");
  await dialog().locator("#pf-port").press("Enter");
  // The pod behind the Service, and the port the Service port leads to.
  await expect(dialog()).toContainText(`Forwarding to ${PFNS}/pf-web, port 8080.`);
  link = await dialog().locator(".pf-url").inputValue();
  expect(link.startsWith(`${PF_ORIGIN}${PREFIX}/_pf/`), link).toBe(true);

  const [tab] = await Promise.all([page.context().waitForEvent("page"), dialog().getByRole("link", { name: "<Open>" }).click()]);
  await tab.waitForLoadState("load");
  const res = await tab.reload();
  expect(res.status()).toBe(200);
  expect(res.headers()["content-security-policy"]).toBe(SANDBOX);
  await expect(tab.locator("#data")).toHaveText("fetched from the pod");
  await expect(tab.locator("#module")).toHaveText("module script ran");
  await tab.close();
  await page.keyboard.press("Escape");
});

test("the app's host serves no forward, and the forwards' host nothing else", async () => {
  const status = async (url) => (await fetch(url, { redirect: "manual" })).status;
  expect(await status(link)).toBe(200);
  expect(await status(link.replace(PF_ORIGIN, ORIGIN))).toBe(404);
  for (const path of ["/", "/api/me", `/ns/${PFNS}/pods`]) {
    expect(await status(`${PF_ORIGIN}${PREFIX}${path}`), path).toBe(404);
  }
  expect(await status(`${PF_ORIGIN}${PREFIX}/healthz`)).toBe(200);
});

test("the containers view offers that container's ports", async () => {
  await page.goto(`${BASE}/ns/${PFNS}/pods`);
  await loaded(page);
  await selectRow(page, "pf-web");
  await page.keyboard.press("Enter");
  await expect(title(page)).toContainText("Containers");
  await loaded(page, 2);
  await selectRow(page, "echo");
  await page.keyboard.press("Shift+F");
  await expectOptions(dialog().locator("#pf-choice"), ["echo: 8081 (echo)"]);
  await expect(dialog().locator("#pf-port")).toHaveValue("8081");
  // A port can be typed; one that is not a number cannot be sent.
  await dialog().locator("#pf-port").fill("x");
  await expect(dialog().getByRole("button", { name: "<OK>" })).toBeDisabled();
  await dialog().getByRole("button", { name: "<Cancel>" }).click();
  await expect(dialog()).toHaveCount(0);
});

test(":pf shows the Service of a forward and Delete stops it", async () => {
  await command(page, "portforwards");
  await expect(title(page)).toContainText("Port forwards");
  await expect(rows(page)).toHaveCount(1);
  await expect(rows(page).first()).toContainText("pf-web");
  await expect(rows(page).first()).toContainText("8080");
  await xshot(page, "pf-list-service");
  await rows(page).first().click();
  await page.keyboard.press("Delete");
  await expect(page.getByRole("dialog").filter({ hasText: "Stop port forward" })).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(rows(page)).toHaveCount(0);
  expect((await fetch(link)).status).toBe(404);
});

/** One connection to the local port of k9w port-forward: what comes back for text. */
const exchange = (port, text) =>
  new Promise((resolve, reject) => {
    let got = "";
    const c = connect(port, "127.0.0.1", () => c.write(text));
    c.setTimeout(20_000, () => c.destroy(new Error(`timed out after ${got}`)));
    c.on("data", (d) => (got += d));
    c.on("close", () => resolve(got));
    c.on("error", reject);
  });

test("a TCP forward is used with k9w port-forward and ends with :pf", async () => {
  await page.goto(`${BASE}/ns/${PFNS}/services`);
  await loaded(page);
  await selectRow(page, "pf-web");
  await page.keyboard.press("Shift+F");
  await expect(dialog().locator("#pf-port")).toHaveValue("80");
  await choose(dialog().locator("#pf-type"), "tcp");
  await dialog().getByRole("button", { name: "<OK>" }).click();
  await expect(dialog().getByLabel("Port forward command")).toHaveValue("k9w port-forward --local-port 8080");
  await expect(dialog().getByRole("link", { name: "download" })).toHaveAttribute("href", "https://github.com/QuanBlue/k9w/releases");
  const tcpLink = await dialog().getByLabel("Port forward link").inputValue();
  await expect(dialog().getByRole("link", { name: "<Open>" })).toHaveCount(0);
  await page.keyboard.press("Escape");
  // The link of a tunnel opens nothing in a browser.
  expect((await fetch(tcpLink)).status).toBe(404);

  const bin = process.env.E2E_BIN ?? fileURLToPath(new URL("../../bin/k9w", import.meta.url));
  const cli = spawn(bin, ["port-forward"], { env: { ...process.env, K9W_PF_LINK: tcpLink } });
  let out = "";
  let err = "";
  cli.stdout.on("data", (d) => (out += d));
  cli.stderr.on("data", (d) => (err += d));
  const exited = new Promise((r) => cli.on("exit", r));
  try {
    await expect.poll(() => /Forwarding from 127\.0\.0\.1:(\d+)/.exec(out)?.[1], { message: () => err }).toBeTruthy();
    const port = Number(/Forwarding from 127\.0\.0\.1:(\d+)/.exec(out)[1]);
    expect(await exchange(port, "GET / HTTP/1.0\r\n\r\n")).toContain("200 OK");

    await command(page, "pf");
    await expect(rows(page)).toHaveCount(1);
    await expect(rows(page).first()).toContainText("tcp");
    await rows(page).first().click();
    await page.keyboard.press("Delete");
    await expect(page.getByRole("dialog").filter({ hasText: "Stop port forward" })).toBeVisible();
    await page.keyboard.press("Enter");
    await expect(rows(page)).toHaveCount(0);
    // The next connection learns that the forward ended, and the command stops.
    await exchange(port, "GET / HTTP/1.0\r\n\r\n").catch(() => "");
    expect(await exited).toBe(1);
    expect(err).toContain("has ended");
    expect(out + err).not.toContain(tcpLink);
  } finally {
    cli.kill();
  }
});

test("no console errors and no CSP violations in k9w", async () => {
  await expectClean(page, w);
});
