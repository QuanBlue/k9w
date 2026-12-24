// Dev mode without --feature-exec: the shell key explains itself and sends nothing.
import { expect, test } from "@playwright/test";
import { api, BASE, command, expectClean, filter, headers, kubectl, loaded, names, NS, PREFIX, row, rows, selectRow, SHOTS, title, trackCsp, watch, xshot } from "./lib.mjs";

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.close());

// The page k9w opens on: the cluster overview. The fixtures have a crash-looping pod.
const OV_SHOTS = process.env.E2E_OVERVIEW_SHOTS ?? "/tmp/overview-shots";
const ovBlock = (id) => page.locator(`[data-block="${id}"]`);

test("the app opens on the overview's summary; a tile or a chip filters in place, Enter or a double click opens the detail", async () => {
  test.setTimeout(180_000);
  await page.goto(`${BASE}/`);
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(title(page)).toContainText("Overview");
  await expect(page.locator("#main-grid.ov-grid.ov-summary")).toBeFocused();
  for (const id of ["attention", "namespaces", "cluster", "events"]) await expect(ovBlock(id)).toBeVisible();
  // The summary: the tiles, and each card's chart with its numbers beside it; no long list.
  await expect(page.locator(".ov-kpis [data-kpi=failing]")).toContainText(/Failing pods:?\s*[1-9]/, { timeout: 90_000 });
  await expect(page.locator(".ov-kpis [data-kpi=failing]")).toHaveClass(/lv-crit/);
  await expect(page.locator(".ov-kpis [data-kpi=nodes]")).toContainText(/Nodes ready:?\s*\d+\/\d+/);
  await expect(page.locator(".ov-kpis [data-kpi=pods]")).toContainText(/Pods running:?\s*\d+\/\d+/);
  await expect(ovBlock("cluster")).toContainText(/\d+\/\d+ ready/);
  await expect(ovBlock("cluster")).toContainText("Version");
  await expect(ovBlock("cluster").getByRole("img", { name: /^CPU: .* of .* cores/ })).toBeVisible();
  await expect(ovBlock("cluster").getByRole("img", { name: /^Pods by phase, \d+ in all: Running \d+/ })).toBeVisible();
  await expect(ovBlock("cluster").locator(".ov-badge").first()).toBeVisible();
  await expect(ovBlock("events").getByRole("img", { name: /^Warnings per 5 minutes over the last hour/ })).toBeVisible();
  await expect(ovBlock("events").getByRole("img", { name: /^Changes per 5 minutes over the last hour/ })).toBeVisible();
  await expect(ovBlock("events")).toContainText(/\d+ Warning events? in \d+ reasons?, \d+ changed workloads?/);
  // The cards fill the frame and no card's rows spill out of it.
  for (const id of ["attention", "namespaces", "events"]) {
    const spill = await ovBlock(id).evaluate((card) => {
      const bottom = card.getBoundingClientRect().bottom;
      return [...card.querySelectorAll(".ov-tr")].some((r) => r.getBoundingClientRect().bottom > bottom + 1);
    });
    expect(spill, `${id} rows spill`).toBe(false);
  }
  await expect(ovBlock("namespaces").locator(".ov-tr:not(.ov-th)").first().locator(".ov-minibar")).toHaveCount(2);
  // It fits a laptop screen (1400 x 820 here): no scrolling.
  expect(await page.evaluate(() => document.scrollingElement.scrollHeight <= innerHeight + 1)).toBe(true);
  await page.screenshot({ path: `${OV_SHOTS}/overview-summary-dark-wide.png` });

  // The "Failing pods" tile filters Needs attention in place (the address stays) and focuses it;
  // a double click opens the detail with the failing pods only; Esc comes back, the card focused.
  await page.keyboard.press("Tab"); // another card first
  await page.locator(".ov-kpis [data-kpi=failing]").click();
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(page.locator('.ov-card.ov-active[data-block="attention"]')).toBeVisible();
  await expect(ovBlock("attention").locator('.ov-chip[data-reason="failing"]')).toHaveAttribute("aria-pressed", "true");
  await expect(ovBlock("attention").locator(".ov-title")).toContainText("</failing pods>");
  await page.locator(".ov-kpis [data-kpi=failing]").dblclick();
  await expect(page).toHaveURL(/\/ns\/_\/overview\/attention\?only=failing$/);
  await expect(page.locator("#main-grid.ov-detail")).toBeVisible();
  await expect(ovBlock("attention").locator('.ov-chip[data-reason="failing"]')).toHaveAttribute("aria-pressed", "true");
  await expect(ovBlock("attention").locator(".ov-title")).toContainText("</failing pods>");
  for (const r of await ovBlock("attention").locator(".ov-tr:not(.ov-th)").allInnerTexts()) expect(r).toMatch(/\S+\/\S+/); // namespace/name (KIND is dropped when every row is a Pod)
  // Back and Forward as for any view.
  await page.goBack();
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await page.goForward();
  await expect(page).toHaveURL(/\/ns\/_\/overview\/attention\?only=failing$/);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(page.locator('.ov-card.ov-active[data-block="attention"]')).toBeVisible();

  // A reason chip filters the card in place; Enter opens the detail with that reason; c moves to the next one.
  const chip = ovBlock("attention").locator(".ov-chip[data-reason]:not([data-reason=failing])").first();
  const reason = await chip.getAttribute("data-reason");
  await chip.click();
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(chip).toHaveAttribute("aria-pressed", "true");
  for (const r of await ovBlock("attention").locator(".ov-tr:not(.ov-th)").allInnerTexts()) expect(r).toContain(reason);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/_/overview/attention\\?only=${reason}$`));
  for (const r of await ovBlock("attention").locator(".ov-tr:not(.ov-th)").allInnerTexts()) expect(r).toContain(reason);
  await page.keyboard.press("c");
  await expect(page).not.toHaveURL(new RegExp(`only=${reason}$`));
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  // "All" shows every reason again, in place.
  await ovBlock("attention").locator(".ov-chip:not([data-reason])").click();
  await expect(ovBlock("attention").locator(".ov-chip:not([data-reason])")).toHaveAttribute("aria-pressed", "true");
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);

  // Tab moves the focus between the cards, Enter opens the focused one: the full list.
  await page.keyboard.press("Tab");
  await expect(page.locator('.ov-card.ov-active[data-block="namespaces"]')).toBeVisible();
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/ns\/_\/overview\/attention$/);
  const crashy = ovBlock("attention").locator(".ov-tr", { hasText: `${NS}/crashy` });
  await expect(crashy).toBeVisible({ timeout: 90_000 });
  await expect(crashy).toContainText(/CrashLoopBackOff|Restarts|Error/);
  await page.screenshot({ path: `${OV_SHOTS}/overview-detail-attention-dark-wide.png` });
  // The keys of the view are in the help.
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help")).toContainText("Next block");
  await page.keyboard.press("Escape");
  // / filters the detail; Enter opens the pod in its list, filtered to it, the cursor on it.
  await filter(page, `${NS}/crashy`); // the namespace too: other runs on the cluster have a crashy of their own
  await expect(ovBlock("attention").locator(".ov-tr.sel")).toContainText(`${NS}/crashy`);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods\\?filter=crashy$`));
  await expect(title(page)).toContainText(`Pods(${NS})`);
  await expect(row(page, "crashy")).toHaveAttribute("aria-selected", "true");
  // Esc: back to the detail, the cursor where it was.
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(/\/ns\/_\/overview\/attention$/);
  await expect(ovBlock("attention").locator(".ov-tr.sel")).toContainText(`${NS}/crashy`);
  // d describes it.
  await page.keyboard.press("d");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods/crashy/describe$`));
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(/\/ns\/_\/overview\/attention$/);
  // 2 switches to the namespaces in full; Enter opens the pods of the one under the cursor.
  await page.keyboard.press("2");
  await expect(page).toHaveURL(/\/ns\/_\/overview\/namespaces$/);
  await expect(ovBlock("namespaces")).toContainText(NS);
  await filter(page, `^${NS}\\s`); // the filter matches the row's cells joined by spaces
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await loaded(page);
  // :ov and a click on the cluster name go back to the summary.
  await command(page, "ov");
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await command(page, "pods");
  await page.locator("header .hdr-cluster").click();
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(page.locator("header .hdr-switch")).toBeVisible();
  // Narrow: the cards stack. A light theme too.
  await page.setViewportSize({ width: 760, height: 1000 });
  await page.screenshot({ path: `${OV_SHOTS}/overview-summary-dark-narrow.png`, fullPage: true });
  const [a, n] = [await ovBlock("attention").boundingBox(), await ovBlock("namespaces").boundingBox()];
  expect(n.y).toBeGreaterThan(a.y + a.height - 1);
  await page.evaluate(() => localStorage.setItem("k9w.theme", "solarized-light"));
  await page.reload();
  await expect(ovBlock("cluster").getByRole("img", { name: /^Pods by phase/ })).toBeVisible({ timeout: 30_000 });
  await page.screenshot({ path: `${OV_SHOTS}/overview-summary-light-narrow.png`, fullPage: true });
  await page.setViewportSize({ width: 1400, height: 820 });
  await page.screenshot({ path: `${OV_SHOTS}/overview-summary-light-wide.png` });
  await page.keyboard.press("3");
  await expect(page).toHaveURL(/\/ns\/_\/overview\/cluster$/);
  await page.screenshot({ path: `${OV_SHOTS}/overview-detail-cluster-light-wide.png` });
  await page.evaluate(() => localStorage.removeItem("k9w.theme"));
  await page.goto(`${BASE}/`);
  await expect(title(page)).toContainText("Overview");
});

test("s shows the disabled message and sends no exec", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await expect(title(page)).toContainText(`Pods(${NS})`);
  await loaded(page);
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await selectRow(page, pod);
  await page.keyboard.press("s");
  await expect(page.locator(".flash")).toContainText("shell is disabled");
  // Still the list (selectRow left its filter, which the address keeps).
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods\\?filter=${pod}$`));

  // A deep link to the shell view says the same and sends nothing either.
  await page.goto(`${BASE}/ns/${NS}/pods/${pod}/shell`);
  await expect(page.locator(".flash-err")).toContainText("shell is disabled");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await page.waitForTimeout(500);
  expect(w.sent.filter((s) => s.includes('"op":"exec"'))).toEqual([]);
});

test("the assistant is off without --feature-ai: no hint, no key, no :ai, and the endpoints refuse", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  expect(await page.locator(".menu .ml").allInnerTexts()).not.toContain("Assistant");
  await expect(page.locator(".toolbar")).not.toContainText("Assistant");
  await page.keyboard.press("a");
  await page.waitForTimeout(300);
  await expect(page.locator(".ai-dock")).toHaveCount(0);
  await expect(page.locator("#main-grid")).toBeVisible();
  await command(page, "ai");
  await expect(page.locator(".flash")).toContainText("unknown command: ai");
  await expect(page.locator(".ai-dock")).toHaveCount(0);
  expect((await api(page, "GET", "/api/me")).body.features.ai).toBeFalsy();
  const cfg = await api(page, "GET", "/api/ai/config");
  expect(cfg.status).toBe(403);
  expect(cfg.body.error.code).toBe("feature_disabled");
  expect((await api(page, "GET", "/api/ai/conversations")).status).toBe(403);
  // The socket op is refused too, and no assistant code was fetched.
  const frame = await page.evaluate(
    (path) =>
      new Promise((resolve, reject) => {
        const ws = new WebSocket(`ws://${location.host}${path}/ws`);
        ws.onopen = () => ws.send(JSON.stringify({ op: "ai", id: "9", ai: { conv: "", model: "x/y", kind: "ask", text: "hi" } }));
        ws.onmessage = (m) => {
          const f = JSON.parse(m.data);
          if (f.id === "9") (ws.close(), resolve(f));
        };
        ws.onerror = () => reject(new Error("socket error"));
      }),
    PREFIX,
  );
  expect(frame).toMatchObject({ t: "err", code: 403, reason: "feature_disabled" });
  expect(w.requests.some((r) => /assets\/Host-/.test(r))).toBe(false);
});

test("port forwarding is off without --feature-port-forward: no hint, no key, no :pf, and the endpoints refuse", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await expect(page.locator(".menu")).not.toContainText("Port-Forward");
  await page.keyboard.press("Shift+F");
  await page.waitForTimeout(300);
  await expect(page.locator("[data-modal]")).toHaveCount(0);
  await command(page, "pf");
  await expect(page.locator(".flash")).toContainText("port forwarding is disabled");
  expect((await api(page, "GET", "/api/me")).body.features.portForward).toBeFalsy();
  for (const [method, path, body] of [
    ["GET", "/api/portforward"],
    ["POST", "/api/portforward", { namespace: NS, pod: "multi", port: 80 }],
  ]) {
    const r = await api(page, method, path, body);
    expect(r.status, method).toBe(403);
    expect(r.body.error.code).toBe("feature_disabled");
  }
  const proxied = await page.request.get(`${BASE}/_pf/${"a".repeat(43)}/`);
  expect(proxied.status()).toBe(404);
  expect(w.requests.some((r) => /assets\/PortForward/.test(r))).toBe(false);
});

test("user guide: :guide, sections, and back and forth with the key help", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  const guide = page.locator(".dialog-guide");
  const heading = guide.locator("#guide-h");

  await command(page, "guide");
  await expect(guide).toBeVisible();
  await expect(heading).toHaveText("1. Getting started");
  await page.keyboard.press("l");
  await expect(heading).toHaveText("1.1 Common tasks"); // one page at a time
  await expect(guide.locator(".guide-h")).toHaveCount(1);
  await page.keyboard.press("4");
  await expect(heading).toHaveText("4. Describe and YAML");
  await page.keyboard.press("j"); // scrolls the guide, does not move the table cursor
  // Tab moves the focus to CONTENTS: j then walks its rows, Enter opens one and returns to the text.
  await page.keyboard.press("Tab");
  await expect(guide.locator(".guide-toc.focus")).toHaveCount(1);
  await page.keyboard.press("j");
  await page.keyboard.press("Enter");
  await expect(heading).toHaveText("5. Logs and shell");
  await expect(guide.locator(".guide-body.focus")).toHaveCount(1);
  await page.keyboard.press("4");
  await expect(heading).toHaveText("4. Describe and YAML");
  // English only: L no longer switches the language.
  await page.keyboard.press("Shift+L");
  await expect(heading).toHaveText("4. Describe and YAML");

  // ? swaps to the key help, g back to the guide, Esc closes it.
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help").first()).toContainText("NAVIGATION");
  await expect(guide).toHaveCount(0);
  await page.keyboard.press("g");
  await expect(guide).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator(".overlay")).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await expect(page.locator("#main-grid")).toBeFocused();
});

test("user guide contents: only the current section is expanded; jump, links and the way back", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  const guide = page.locator(".dialog-guide");
  const heading = guide.locator("#guide-h");
  const children = guide.locator(".guide-toc-child");
  const crumb = guide.locator(".guide-crumb");
  await command(page, "guide");
  await expect(heading).toHaveText("1. Getting started");
  // Dev mode has no sign-in, and this server no shell nor port forwarding: those subsections are left out.
  await expect(children).toHaveText([/Common tasks/, /Your profile/]); // the profile page keeps its Preferences
  await page.keyboard.press("5");
  await expect(children).toHaveText([/Logs/]);
  await expect(guide.locator(".guide-hidden")).toHaveText(/hidden: .*off on this server/);
  await expect(guide.locator('.guide-toc-item[aria-expanded="true"]')).toHaveText(/Logs and shell/);
  // The contents never scroll sideways, and every title fits on its line.
  expect(await guide.locator(".guide-toc-title").evaluateAll((els) => els.every((el) => el.scrollWidth <= el.clientWidth))).toBe(true);
  expect(await guide.locator(".guide-toc-scroll").evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  await children.filter({ hasText: "Logs" }).click();
  await expect(crumb).toContainText("5 Logs and shell");
  await expect(crumb).toContainText("5.1 Logs");
  // f focuses a link in view, Enter follows it, Backspace comes back.
  await page.keyboard.press("1");
  await expect(heading).toHaveText("1. Getting started");
  await page.keyboard.press("2");
  await page.keyboard.press("f");
  await expect(guide.locator(".guide-ref:focus")).toHaveText("2.1 The command bar");
  await page.keyboard.press("Enter");
  await expect(crumb).toContainText("2.1 The command bar");
  await page.screenshot({ path: `${SHOTS}/x-k9w-guide-page.png` });
  await page.keyboard.press("Backspace");
  await expect(crumb).not.toContainText("2.1");
  await page.keyboard.press("Escape");
  await expect(guide).toHaveCount(0);

  // "?" then "g" opens the section of the view; a narrow window hides the contents behind a toggle.
  await page.keyboard.press("?");
  await page.keyboard.press("g");
  await expect(heading).toHaveText("3. Resource lists");
  const size = page.viewportSize();
  await page.setViewportSize({ width: 600, height: 800 });
  await expect(guide.locator(".guide-toc")).toBeHidden();
  await guide.locator(".guide-toggle").click();
  await expect(guide.locator(".guide-toc")).toBeVisible();
  await guide.locator(".guide-toc-item", { hasText: "Themes" }).click();
  await expect(guide.locator(".guide-toc")).toBeHidden();
  await expect(heading).toHaveText("7. Themes"); // numbered as shown: no admin console in dev mode
  await page.setViewportSize(size);
  await page.keyboard.press("Escape");
});

test("user guide search: /, Enter, n and N, marks, Esc clears first", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  const guide = page.locator(".dialog-guide");
  const input = guide.locator(".guide-search input");
  const count = guide.locator(".guide-count");
  await command(page, "guide");
  await expect(guide).toBeVisible();
  await page.keyboard.press("/");
  await expect(input).toBeFocused();
  await page.keyboard.type("logs");
  await expect(count).toHaveText(/^0\/\d+$/);
  await page.keyboard.press("Enter");
  await expect(count).toHaveText(/^1\/\d+$/);
  await expect(guide.locator('[data-hit="current"]')).toBeInViewport();
  await expect(guide.locator(".guide-mark").first()).toHaveText(/logs/i);
  await page.keyboard.press("n");
  await expect(count).toHaveText(/^2\/\d+$/);
  await page.keyboard.press("N");
  await expect(count).toHaveText(/^1\/\d+$/);
  await page.keyboard.press("Escape"); // the search first
  await expect(input).toHaveCount(0);
  await expect(guide.locator(".guide-mark")).toHaveCount(0);
  await expect(guide).toBeVisible();
  await page.keyboard.press("/");
  await page.keyboard.type("qqqqq");
  await expect(count).toHaveText("no match");
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape"); // then the guide
  await expect(guide).toHaveCount(0);
});

test(":about opens, shows the repo link, Esc closes", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await command(page, "about");
  const about = page.locator(".about");
  await expect(about).toBeVisible();
  await expect(about.locator('a[href="https://github.com/QuanBlue/k9w"]').first()).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator(".overlay")).toHaveCount(0);
});

test(":pulses: a tile per kind with counts, keys and mouse select, Enter opens the list, Esc comes back", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await command(page, "pulses");
  await expect(title(page)).toContainText(`Pulses(${NS})`);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pulses$`));
  await expect(page.locator(".crumb-active")).toHaveText("<pulses>");
  const tiles = page.locator(".pt");
  await expect(tiles).toHaveCount(10);
  await expect(page.locator("#main-grid")).toBeFocused();

  // Counts follow the fixtures: pods and a deployment exist in the namespace.
  const pods = page.locator('.pt[data-tile="pods"]');
  await expect(pods.locator(".pt-title")).toContainText("Pods - ");
  await expect(page.locator(".pt-num")).toHaveCount(0);
  await expect(page.locator(".menu .mk-num").first()).toContainText("<0>");
  await expect.poll(async () => Number(await pods.locator(".pt-ok").innerText()), { timeout: 20_000 }).toBeGreaterThan(0);
  await expect(pods.locator(".pt-bad")).toHaveText(/^\d+$/);
  const dep = page.locator('.pt[data-tile="deployments"]');
  await expect.poll(async () => Number(await dep.locator(".pt-ok").innerText().catch(() => "0")) + Number(await dep.locator(".pt-bad").innerText().catch(() => "0")), { timeout: 20_000 }).toBeGreaterThan(0);
  // History: server history (or first live answer) is drawn as a bar with a range summary.
  await expect(pods.locator(".pt-bar").first()).toBeVisible();
  await expect(pods.locator(".pt-span")).toContainText("last ");
  // Time range: default 20m in frame title; t cycles ranges and clicking a range button selects it.
  await expect(title(page)).toContainText("[20m]");
  await page.keyboard.press("t");
  await expect(title(page)).toContainText("[1h]");
  await expect(page.locator('.pulses-range[data-range="1h"]')).toHaveClass(/active/);
  await page.locator('.pulses-range[data-range="20m"]').click();
  await expect(title(page)).toContainText("[20m]");
  // CPU and memory: a percentage, or n/a without metrics.
  await expect(page.locator('.pt[data-tile="cpu"] .pt-counts')).toHaveText(/^(n\/a|\d+%)$/);
  // Every kind answered: none is in error (eight subscriptions plus the header's fit the connection limit).
  await expect(page.locator(".pt-note-err")).toHaveCount(0);
  await expect(page.locator('.pt[data-tile="persistentvolumes"] .pt-ok')).toBeVisible();
  await page.screenshot({ path: `${SHOTS}/pulses.png` });

  // Tab and Shift-Tab move the selection; a click selects too.
  await expect(tiles.nth(0)).toHaveClass(/pt-sel/);
  await page.keyboard.press("Tab");
  await expect(tiles.nth(1)).toHaveClass(/pt-sel/);
  await page.keyboard.press("Shift+Tab");
  await expect(tiles.nth(0)).toHaveClass(/pt-sel/);
  await pods.click();
  await expect(pods).toHaveClass(/pt-sel/);

  // Enter opens the selected tile's list; Esc returns to the dashboard.
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await loaded(page);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pulses$`));
  await expect(page.locator('.pt[data-tile="pods"]')).toHaveClass(/pt-sel/); // the selection is remembered

  // Double click opens a tile (including CPU -> nodes); digits switch namespace favourites (0 = all).
  await page.locator('.pt[data-tile="events"]').dblclick();
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/events$`));
  await page.keyboard.press("Escape");
  await page.locator('.pt[data-tile="cpu"]').dblclick();
  await expect(page).toHaveURL(/\/ns\/_\/nodes$/);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pulses$`));
  await page.keyboard.press("0");
  await expect(page).toHaveURL(/\/ns\/_all\/pulses$/);
  await expect(title(page)).toContainText("Pulses(all)");
  await page.keyboard.press("1");
  await expect(page).toHaveURL(/\/ns\/default\/pulses$/);
  await command(page, `pulses ${NS}`);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pulses$`));

  // The subscriptions end with the view.
  await expect(tiles).toHaveCount(10);
  w.sent.length = 0;
  await command(page, "pods");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  expect(w.sent.filter((s) => s.includes('"op":"unsub"')).length).toBeGreaterThanOrEqual(8);
});

/** The objects a Pulses tile counts, and the pods the cluster has in a namespace. */
const total = (tile) => page.locator(`.pt[data-tile="${tile}"]`).evaluate((el) => Array.from(el.querySelectorAll(".pt-ok, .pt-bad")).slice(0, 2).reduce((a, n) => a + Number(n.textContent), 0));
const podCount = (ns) => kubectl("get", "pods", "-n", ns, "-o", "name").split("\n").filter(Boolean).length;

test("Pulses namespace picker: n or the chip opens it, a pick navigates, all and :pulses <ns> work, Esc closes", async () => {
  await page.goto(`${BASE}/ns/${NS}/pulses`);
  await expect(title(page)).toContainText(`Pulses(${NS})`);
  await expect(page.locator("#pulses-ns")).toContainText(NS);

  // n opens the picker over a dimmed page; Esc closes it and nothing changes.
  await page.locator("#main-grid").focus();
  await page.keyboard.press("n");
  const picker = page.locator(".ns-picker");
  await expect(picker).toBeVisible();
  await expect(page.locator(".menu-backdrop")).toBeVisible();
  await expect(picker.locator("[role=option]").first()).toContainText("all");
  await expect(page.locator(`#nspick-opt-${NS}`)).toHaveCount(1);
  await xshot(page, "pulses-picker");
  await page.keyboard.press("Escape");
  await expect(picker).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pulses$`));
  // A click outside closes it too.
  await page.locator("#pulses-ns").click();
  await expect(picker).toBeVisible();
  await page.mouse.click(5, 5);
  await expect(picker).toHaveCount(0);

  // Pick all with the keys: g goes to the first row once the names are in, Enter picks it.
  await page.locator("#main-grid").focus();
  await page.keyboard.press("n");
  await expect(page.locator(`#nspick-opt-${NS}`)).toBeVisible();
  await page.keyboard.press("g");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/ns\/_all\/pulses$/);
  await expect(title(page)).toContainText("Pulses(all)");
  await expect(page.locator("#pulses-ns")).toContainText("all");
  await expect.poll(async () => (await total("pods")) - podCount(NS), { timeout: 20_000 }).toBeGreaterThan(0);

  // Pick the namespace by filtering: /, type, Enter. The tile counts follow it.
  await page.locator("#main-grid").focus();
  await page.keyboard.press("n");
  await expect(picker).toBeVisible();
  await expect(page.locator(`#nspick-opt-${NS}`)).toBeVisible();
  await page.keyboard.press("/");
  await page.keyboard.type(NS);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pulses$`));
  await expect(title(page)).toContainText(`Pulses(${NS})`);
  await expect.poll(async () => (await total("pods")) - podCount(NS), { timeout: 20_000 }).toBe(0);
  await xshot(page, "pulses-ns-picked");

  // Back returns to all; the chip picks too. (Each switch opens eight subscriptions, and the server's bucket refills at 10 a second.)
  await page.waitForTimeout(3000);
  await page.goBack();
  await expect(page).toHaveURL(/\/ns\/_all\/pulses$/);
  await page.locator("#pulses-ns").click();
  await page.locator(`#nspick-opt-${NS}`).click();
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pulses$`));

  // The command prompt: :pulses all, :pulses <ns>.
  await page.waitForTimeout(3000);
  await command(page, "pulses all");
  await expect(page).toHaveURL(/\/ns\/_all\/pulses$/);
  await command(page, `pulses ${NS}`);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pulses$`));
  await expect(title(page)).toContainText(`Pulses(${NS})`);
  await expect.poll(async () => (await total("pods")) - podCount(NS), { timeout: 20_000 }).toBe(0);
  // The choice is the app's current namespace: a list opened next follows it.
  await command(page, "pods");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
});

test("Pulses: switching faster than the subscription limit allows leaves no tile in error", async () => {
  await page.goto(`${BASE}/ns/${NS}/pulses`);
  await expect(page.locator(".pt")).toHaveCount(10);
  const from = w.received.length;
  // Eight subscriptions a switch against a burst of 50 (10 a second after it): some are refused.
  for (let i = 0; i < 6; i++) {
    await command(page, "pulses all");
    await command(page, `pulses ${NS}`);
  }
  await expect.poll(() => w.received.slice(from).some((f) => f.includes('"rate_limited"'))).toBe(true);
  // The refused tiles are asked for again and fill in.
  await expect.poll(async () => (await total("pods")) - podCount(NS), { timeout: 20_000 }).toBe(0);
  await expect(page.locator('.pt[data-tile="persistentvolumes"] .pt-ok')).toBeVisible({ timeout: 20_000 });
  await expect(page.locator(".pt-note", { hasText: "loading" })).toHaveCount(0, { timeout: 20_000 });
  await expect(page.locator(".pt-note-err")).toHaveCount(0);
});

test(":rbac opens the ClusterRoles, :rbac view its rules, Enter opens the rules of a row, Esc returns", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  await command(page, "rbac");
  await expect(title(page)).toContainText("ClusterRoles");
  await expect(page).toHaveURL(new RegExp("/ns/_/clusterroles$"));
  await loaded(page, 3);

  // The built-in view role: pods can be read, not created.
  await command(page, "rbac view");
  await expect(title(page)).toContainText("Rules(view)");
  await expect(page).toHaveURL(new RegExp("/ns/_/clusterroles/view/rules$"));
  await loaded(page);
  expect(await headers(page)).toEqual(expect.arrayContaining(["NAME", "APIGROUP", "GET", "LIST", "WATCH", "CREATE", "PATCH", "UPDATE", "DELETE", "DEL-LIST", "EXTRAS"]));
  const pods = row(page, "pods");
  await expect(pods).toHaveCount(1);
  const cell = (i) => pods.locator("[role=gridcell]").nth(i);
  for (const i of [2, 3, 4]) await expect(cell(i)).toHaveText("✓"); // GET LIST WATCH
  for (const i of [5, 6, 7, 8, 9]) await expect(cell(i)).toHaveText("×"); // CREATE PATCH UPDATE DELETE DEL-LIST
  await expect(cell(2)).toHaveClass(/rb-yes/);
  await expect(cell(5)).toHaveClass(/rb-no/);
  await xshot(page, "rbac");
  await page.screenshot({ path: "/tmp/rbac.png" });

  // / filters on the rows; Esc clears it, then goes back to the list.
  await filter(page, "deployments");
  await expect.poll(() => rows(page).count()).toBeLessThan(5);
  expect(await names(page)).toContain("deployments");
  await page.keyboard.press("Escape");
  await expect(title(page)).not.toContainText("</");
  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText("ClusterRoles");

  // Enter on a ClusterRole row opens its rules; d still describes it.
  await selectRow(page, "edit");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp("/ns/_/clusterroles/edit/rules$"));
  await expect(title(page)).toContainText("Rules(edit)");
  await loaded(page);
  await page.keyboard.press("Escape");
  await expect(title(page)).toContainText("ClusterRoles");
  await expect(row(page, "edit")).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("d");
  await expect(page).toHaveURL(new RegExp("/ns/_/clusterroles/edit/describe$"));

  // A role that does not exist shows the normal error; the namespaced form parses.
  await command(page, "rbac nope-not-a-role");
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText("cannot read ClusterRole nope-not-a-role");
  await command(page, "rbac default/nope");
  await expect(page).toHaveURL(new RegExp("/ns/default/roles/nope/rules$"));
  await expect(page.locator(".banner.err, .view-problem.vp-err")).toContainText("cannot read Role default/nope");
});

test("no console errors and no CSP violations", async () => {
  // The browser logs the refused assistant endpoints (403) by itself.
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of (403|404)/]);
});

// Volume statistics (this mode runs with --volume-stats, a dedicated stats-only token and
// --volume-stats-insecure-skip-tls-verify; fixtures-volumes.yaml).
const VOL_NS = "k9w-e2e-vol";
const SIZE = /^(\d+|\d+(\.\d)?(Ki|Mi|Gi|Ti))$/;

/** The cells of a row by column header. */
async function cellsOf(name) {
  const hs = await headers(page);
  const cells = await row(page, name).locator("[role=gridcell]").allInnerTexts();
  return Object.fromEntries(hs.map((h, i) => [h.replace(/[↑↓]/g, "").trim(), cells[i]]));
}

test("PVC and PV tables: USED and %USED from the kubelet; a hostPath volume shows n/a", async () => {
  await page.goto(`${BASE}/ns/${VOL_NS}/persistentvolumeclaims`);
  await expect(title(page)).toContainText(`PersistentVolumeClaims(${VOL_NS})`);
  await loaded(page, 2);
  const hs = await headers(page);
  // The two columns come right after CAPACITY.
  expect(hs.map((h) => h.replace(/[↑↓]/g, "").trim()).slice(0, 8)).toEqual(expect.arrayContaining(["CAPACITY", "USED", "%USED"]));
  const hn = hs.map((h) => h.replace(/[↑↓]/g, "").trim());
  expect(hn.indexOf("USED")).toBe(hn.indexOf("CAPACITY") + 1);
  expect(hn.indexOf("%USED")).toBe(hn.indexOf("CAPACITY") + 2);

  // The local volume reports its statfs: a size and a whole percentage (the first poll is at once, then every 10 s).
  await expect.poll(async () => (await cellsOf("local-claim")).USED, { timeout: 40_000 }).toMatch(SIZE);
  const local = await cellsOf("local-claim");
  expect(local["%USED"]).toMatch(/^\d+$/);
  expect(local.USED).not.toBe("0");
  // Right-aligned like the other numbers.
  await expect(row(page, "local-claim").locator("[role=gridcell]", { hasText: local.USED }).first()).toHaveClass(/\bnum\b/);
  // A hostPath volume reports nothing.
  const hp = await cellsOf("hostpath-claim");
  expect(hp.USED).toBe("n/a");
  expect(hp["%USED"]).toBe("n/a");
  await xshot(page, "volstats-pvc");

  // Persistent volumes: the same figures through the claim; a free volume has none.
  await page.goto(`${BASE}/ns/_/persistentvolumes`);
  await loaded(page, 3);
  await expect.poll(async () => (await cellsOf("k9w-e2e-local")).USED, { timeout: 40_000 }).toMatch(SIZE);
  expect((await cellsOf("k9w-e2e-local"))["%USED"]).toMatch(/^\d+$/);
  expect((await cellsOf("k9w-e2e-hostpath")).USED).toBe("n/a");
  const free = await cellsOf("k9w-e2e-free");
  expect(free.STATUS).toBe("Available");
  expect([free.USED, free["%USED"]]).toEqual(["n/a", "n/a"]);
  // Any other volume of the cluster without a claim has none either.
  for (const pv of await names(page)) {
    if (!pv.startsWith("k9w-e2e-")) {
      const c = await cellsOf(pv);
      if (c.CLAIM === "<none>" || c.CLAIM === "") expect(c.USED).toBe("n/a");
    }
  }
  // Sorting by USED works on the number, not on the text.
  await page.locator("#main-grid [role=columnheader]", { hasText: /^USED/ }).click();
  await expect(page.locator("#main-grid [role=columnheader][aria-sort]")).toContainText("USED");
});

test("volume statistics: the columns follow the feature in every namespace, other tables are unchanged", async () => {
  await page.goto(`${BASE}/ns/${NS}/persistentvolumeclaims`);
  await expect(title(page)).toContainText(`PersistentVolumeClaims(${NS})`);
  await page.waitForTimeout(500);
  // k9w-e2e has no claims; the columns are the same whatever the namespace.
  expect((await headers(page)).map((h) => h.replace(/[↑↓]/g, "").trim())).toEqual(expect.arrayContaining(["USED", "%USED"]));
  await page.goto(`${BASE}/ns/${NS}/configmaps`);
  await loaded(page);
  expect(await headers(page)).not.toContain("USED");
});
