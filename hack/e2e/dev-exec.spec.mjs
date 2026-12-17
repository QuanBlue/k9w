// Dev mode with --feature-exec: browsing, views, logs, shell, live updates.
import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import {
  atList,
  BASE,
  ORIGIN,
  PREFIX,
  command,
  expectClean,
  filter,
  grid,
  headers,
  kubectl,
  loaded,
  names,
  natural,
  NS,
  row,
  rows,
  SECRET_VALUE,
  selectRow,
  shot,
  termText,
  title,
  trackCsp,
  waitTerm,
  watch,
} from "./lib.mjs";

// Tests share one page and run in order; each one starts from a URL, so a
// failure does not cascade (the worker restarts with a fresh page).

/** @type {import("@playwright/test").Page} */
let page;
let w;

test.beforeAll(async ({ browser }) => {
  const ctx = await browser.newContext({ viewport: { width: 1400, height: 820 } });
  await ctx.grantPermissions(["clipboard-read", "clipboard-write"], { origin: ORIGIN });
  page = await ctx.newPage();
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.context().close());

/** busybox sh prompt ("/ # "). */
const PROMPT = /[#$]\s*$/m;
// Every shell is a tab of the terminal area.
const TERMS = /\/ns\/_\/k9w-terminals$/;

async function openPods(ns = NS) {
  await page.goto(`${BASE}/ns/${ns}/pods`);
  await expect(title(page)).toContainText(`Pods(${ns})`);
  await loaded(page);
}

test("the app opens on the cluster overview; header shows the kubeconfig context", async () => {
  const resp = await page.goto(BASE + "/");
  expect(resp.headers()["content-security-policy"]).toContain("default-src 'self'");
  // Served under E2E_PATH: <base href> and /api/me agree with it.
  expect(await page.evaluate(() => document.baseURI)).toBe(BASE + "/");
  expect(await page.evaluate(async () => (await (await fetch("api/me")).json()).basePath)).toBe(PREFIX);
  await expect(page).toHaveURL(/\/ns\/_\/overview$/);
  await expect(title(page)).toContainText("Overview");
  const ctxName = kubectl("config", "current-context").trim();
  const info = await page.locator(".info").innerText();
  expect(info).toMatch(new RegExp(`Context:\\s*${ctxName} \\[RO\\+shell\\]`));
  expect(info).toMatch(new RegExp(`Cluster:\\s*${ctxName}`));
  expect(info).toMatch(/CPU:\s*(\[\s*\d+%\s*\]|n\/a)/);
  expect(info).toMatch(/MEM:\s*(\[\s*\d+%\s*\]|n\/a)/);
  // Header: columns of at most six rows, prioritized key hints, seven rows tall.
  const hints = await page.locator(".menu-col:not(:first-child) .ml").allInnerTexts();
  expect(hints).toEqual(["Describe", "Help", "Cycle reason", "Filter", "Next block", "Open"]);
  const heights = await page.locator(".menu-col").evaluateAll((cs) => cs.map((c) => c.querySelectorAll("li").length));
  expect(Math.max(...heights)).toBeLessThanOrEqual(6);
  expect(await page.locator(".header").evaluate((h) => h.getBoundingClientRect().height)).toBe(18 * 7);
  expect(info).toMatch(/User:\s*dev/);
  expect(info).toMatch(/K8s Rev:\s*v\d+\.\d+/);
});

test("pods of the fixture namespace: columns and row states", async () => {
  await openPods();
  expect(await headers(page)).toEqual(["NAME", "READY", "STATUS", "RESTARTS", "CPU", "%CPU/R", "%CPU/L", "MEM", "%MEM/R", "%MEM/L", "IP", "NODE", "AGE"]);
  const ns = await names(page);
  for (const n of ["crashy", "multi", "noshell", "restarted"]) expect(ns).toContain(n);
  expect(ns.filter((n) => n.startsWith("web-"))).toHaveLength(2);
  await expect(row(page, "multi")).toHaveClass(/st-ok/);
  // crashy cycles between Running, Error and CrashLoopBackOff.
  await expect(row(page, "crashy")).toHaveClass(/st-err/, { timeout: 30_000 });
  await shot(page, "pods");
});

test(":no and :nodes show the node", async () => {
  const node = kubectl("get", "nodes", "-o", "jsonpath={.items[0].metadata.name}").trim();
  await openPods();
  await command(page, "no");
  await expect(page).toHaveURL(/\/ns\/_\/nodes$/);
  await expect(title(page)).toContainText("Nodes[");
  await loaded(page);
  expect(await names(page)).toContain(node);
  expect(await headers(page)).toEqual(expect.arrayContaining(["NAME", "STATUS", "ROLE", "TAINTS", "VERSION", "PODS", "CPU", "%CPU", "MEM", "%MEM", "AGE"]));
  await expect(row(page, node)).toHaveClass(/st-ok/);
  await shot(page, "nodes");
  await command(page, "nodes");
  await expect(title(page)).toContainText("Nodes[");
});

test("resource commands: svc, deploy, cm, sec, ns, CRD short name, svc in another namespace", async () => {
  await openPods();
  const cases = [
    ["svc", `/ns/${NS}/services`, "Services", "web"],
    ["deploy", `/ns/${NS}/deployments`, "Deployments", "web"],
    ["cm", `/ns/${NS}/configmaps`, "ConfigMaps", "text-check"],
    ["sec", `/ns/${NS}/secrets`, "Secrets", "db"],
    ["ct", `/ns/${NS}/crontabs`, "CronTabs", "nightly"],
    ["ns", "/ns/_/namespaces", "Namespaces", NS],
    ["svc kube-system", "/ns/kube-system/services", "Services(kube-system)", "kube-dns"],
  ];
  for (const [cmd, path, t, want] of cases) {
    await command(page, cmd);
    await expect(page, `:${cmd}`).toHaveURL(new RegExp(path.replace(/[/.]/g, "\\$&") + "$"));
    await expect(title(page)).toContainText(t);
    await loaded(page);
    expect(await names(page), `:${cmd}`).toContain(want);
    if (cmd === "svc") await shot(page, "services");
  }
});

test("command prompt autocompletes kinds and namespaces", async () => {
  await openPods();
  await page.keyboard.press(":");
  await page.keyboard.type("dep");
  await expect(page.locator(".ghost-rest")).toHaveText("loyment");
  await shot(page, "prompt");
  await page.keyboard.press("Tab");
  await expect(page.locator(".prompt input")).toHaveValue("deployment");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/deployments$`));
  await page.keyboard.press(":");
  await page.keyboard.type("svc kube-sy");
  await expect(page.locator(".ghost-rest")).toHaveText("stem");
  await page.keyboard.press("Escape");
  await expect(page.locator(".prompt")).toHaveCount(0);
});

test("0 switches to all namespaces with a NAMESPACE column", async () => {
  await openPods();
  await page.keyboard.press("0");
  await expect(page).toHaveURL(/\/ns\/_all\/pods$/);
  await expect(title(page)).toContainText("Pods(all)");
  await loaded(page, 5);
  expect((await headers(page))[0]).toBe("NAMESPACE");
  const cells = await page.locator("#main-grid .tbody [role=row] [role=gridcell]:first-child").allInnerTexts();
  expect(cells).toEqual(expect.arrayContaining(["kube-system", NS]));
});

test("filter narrows the table and Esc clears it", async () => {
  await openPods();
  await filter(page, "multi");
  await expect(rows(page)).toHaveCount(1);
  await expect(title(page)).toContainText("</multi>");
  await filter(page, "!web");
  expect((await names(page)).some((n) => n.startsWith("web-"))).toBe(false);
  await page.keyboard.press("Escape");
  await expect.poll(() => rows(page).count()).toBeGreaterThan(4);
});

test("sorting: name (natural), age, status, ready, restarts", async () => {
  await openPods("kube-system");
  await grid(page).focus();
  await page.keyboard.press("Shift+N");
  await expect(page.locator("#main-grid [role=columnheader]").first()).toHaveText("NAME↑");
  const ns = await names(page);
  expect(ns).toEqual([...ns].sort(natural));
  await page.keyboard.press("Shift+N");
  await expect(page.locator("#main-grid [role=columnheader]").first()).toHaveText("NAME↓");
  for (const [key, col] of [
    ["Shift+A", "AGE"],
    ["Shift+S", "STATUS"],
    ["Shift+R", "READY"],
    ["Shift+T", "RESTARTS"],
  ]) {
    await page.keyboard.press(key);
    expect(await headers(page)).toContain(`${col}↑`);
  }
  // Ages ascend after Shift-A.
  await page.keyboard.press("Shift+A");
  const ages = await page.locator("#main-grid .tbody [role=row] [role=gridcell]:nth-child(5)").allInnerTexts();
  const sec = (s) => [...s.matchAll(/(\d+)([ydhms])/g)].reduce((t, m) => t + Number(m[1]) * { y: 31536000, d: 86400, h: 3600, m: 60, s: 1 }[m[2]], 0);
  expect(ages.map(sec)).toEqual([...ages.map(sec)].sort((a, b) => a - b));
});

test("d describes a pod", async () => {
  await openPods();
  await selectRow(page, "multi");
  await page.keyboard.press("d");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods/multi/describe$`));
  await expect(title(page)).toContainText(`Describe(${NS}/multi)`);
  const text = page.locator(".text-view");
  await expect(text).toContainText("Name:");
  await expect(text).toContainText("Containers:");
  await expect(text).toContainText("sidecar:");
  await expect(text).toContainText("Service Account:");
  await shot(page, "describe");
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(atList(`/ns/${NS}/pods`));
});

test("y on the Secret shows masked values and the note; the value never reaches the browser", async () => {
  await page.goto(`${BASE}/ns/${NS}/secrets`);
  await loaded(page);
  await selectRow(page, "db");
  await page.keyboard.press("y");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/secrets/db/yaml$`));
  const text = page.locator(".text-view");
  await expect(text).toContainText("password: '********'");
  await expect(page.locator(".banner")).toContainText("Secret values are hidden");
  await shot(page, "secret-yaml");
  await page.keyboard.press("Escape");
  await loaded(page); // the list is back before "d"
  await page.keyboard.press("d");
  await expect(page.locator(".text-view")).toContainText("Name:");
  const b64 = Buffer.from(SECRET_VALUE).toString("base64");
  const html = await page.content();
  expect(html.includes(SECRET_VALUE) || html.includes(b64)).toBe(false);
  const leaks = w.received.filter((s) => s.includes(SECRET_VALUE) || s.includes(b64));
  expect(leaks, "server responses carrying the Secret value").toEqual([]);
});

test("YAML with tabs, wide characters and long lines renders", async () => {
  await page.goto(`${BASE}/ns/${NS}/configmaps/text-check/yaml`);
  const text = page.locator(".text-view");
  await expect(text).toContainText("日本語テキスト");
  await expect(text).toContainText("-end");
  await expect(text).toContainText("col1\\tcol2");
  await shot(page, "configmap-yaml");
});

test("text view: w wraps and is remembered; h/l scroll sideways with « » markers; a drag past the text copies clean lines", async () => {
  await page.goto(`${BASE}/ns/${NS}/configmaps/text-check/yaml`);
  const view = page.locator(".text-view");
  await expect(view).toContainText("-end");
  await expect(page.locator(".header")).toContainText("Toggle Wrap");
  // Wrap off: the last-applied annotation is cut on the right and marked.
  await expect(page.locator(".edge-right").first()).toBeVisible();
  await expect(page.locator(".edge-left")).toHaveCount(0);
  await page.keyboard.press("l");
  await expect.poll(() => view.evaluate((e) => e.scrollLeft)).toBeGreaterThan(0);
  await expect(page.locator(".edge-left").first()).toBeVisible();
  await page.keyboard.press("h");
  await expect.poll(() => view.evaluate((e) => e.scrollLeft)).toBe(0);
  // Wrap on: nothing is cut, and the choice outlives a reload.
  await page.keyboard.press("w");
  await expect(view).toHaveClass(/wrap/);
  await expect(page.locator(".edge")).toHaveCount(0);
  expect(await view.evaluate((e) => e.scrollWidth <= e.clientWidth)).toBe(true);
  await expect(view).toContainText("-end");
  expect(await page.evaluate(() => localStorage.getItem("k9w.text.wrap"))).toBe("1");
  await page.reload();
  await expect(page.locator(".text-view")).toHaveClass(/wrap/);
  await shot(page, "yaml-wrap");
  await page.keyboard.press("w");
  await expect(page.locator(".text-view")).not.toHaveClass(/wrap/);
  expect(await page.evaluate(() => localStorage.getItem("k9w.text.wrap"))).toBeNull();

  // Drag from the first line into the blank space right of the short second line. After the reload
  // the wrap class comes from localStorage at once, the text only when it is loaded: wait for it.
  await expect(page.locator(".text-view")).toContainText("-end");
  await expect.poll(async () => (await page.locator(".tl").allInnerTexts()).slice(0, 2)).toEqual(["apiVersion: v1", "data:"]);
  const lines = await page.locator(".tl").allInnerTexts();
  const l0 = await page.locator(".tl[data-i='0']").boundingBox();
  const l1 = await page.locator(".tl[data-i='1']").boundingBox();
  const copyDrag = async (x, y) => {
    // A press inside an old selection would drag it instead of starting a new one.
    await page.evaluate(() => (getSelection()?.removeAllRanges(), navigator.clipboard.writeText("")));
    await page.mouse.move(Math.round(l0.x + 1), Math.round(l0.y + l0.height / 2));
    await page.mouse.down();
    await page.mouse.move(Math.round(x), Math.round(y), { steps: 8 });
    await page.mouse.up();
    await page.keyboard.press("Control+c");
    return page.evaluate(() => navigator.clipboard.readText());
  };
  expect(await copyDrag(l1.x + 600, l1.y + l1.height / 2)).toBe("apiVersion: v1\ndata:");
  // Below the last line: everything to the end, one newline per line, no blank extras.
  const box = await view.boundingBox();
  const all = await copyDrag(box.x + 300, box.y + box.height - 10);
  expect(all).toBe(lines.join("\n"));
  await page.mouse.click(box.x + 5, box.y + 5); // drop the selection
});

test("an empty list keeps its headers and says why; a filter that hides every row says so", async () => {
  await page.goto(`${BASE}/ns/${NS}/horizontalpodautoscalers`);
  await expect(title(page)).toContainText(`HorizontalPodAutoscalers(${NS})[0]`);
  await expect(page.locator("#main-grid .empty")).toHaveText(`No HorizontalPodAutoscalers in namespace ${NS}`);
  expect(await headers(page)).toContain("NAME");
  await shot(page, "empty");
  await openPods();
  await filter(page, "zzz-nothing");
  await expect(rows(page)).toHaveCount(0);
  await expect(page.locator("#main-grid .empty")).toContainText("No match for /zzz-nothing");
  await expect(page.locator("#main-grid .empty")).toContainText("<esc> clears the filter");
  await page.keyboard.press("Escape");
  await expect(page.locator("#main-grid .empty")).toHaveCount(0);
});

test("Enter drills deployment -> pods -> containers; service and node drill down", async () => {
  await page.goto(`${BASE}/ns/${NS}/deployments`);
  await loaded(page);
  await selectRow(page, "web");
  await page.keyboard.press("Escape"); // clear the filter
  await page.keyboard.press("G"); // web sorts after scaler (dev-write fixture)
  await expect(selected()).toHaveText("web");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/deployments/web/pods$`));
  await expect(title(page)).toContainText("<deployment:web>");
  await loaded(page, 2);
  const pods = await names(page);
  expect(pods).toHaveLength(2);
  expect(pods.every((n) => n.startsWith("web-"))).toBe(true);
  await grid(page).focus();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/containers$/);
  await loaded(page);
  expect(await names(page)).toEqual(["web"]);
  await page.goBack();
  await page.goBack();
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/deployments$`));

  await page.goto(`${BASE}/ns/${NS}/services/web/pods`);
  await loaded(page, 2);
  expect((await names(page)).every((n) => n.startsWith("web-"))).toBe(true);

  const node = kubectl("get", "nodes", "-o", "jsonpath={.items[0].metadata.name}").trim();
  await page.goto(`${BASE}/ns/_/nodes/${node}/pods`);
  await loaded(page, 5);
  expect((await headers(page))[0]).toBe("NAMESPACE");
  expect(await names(page)).toEqual(expect.arrayContaining(["kube-system", NS]));

  await openPods();
  await selectRow(page, "multi");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods/multi/containers$`));
  await loaded(page, 2);
  expect(await names(page)).toEqual(["app", "sidecar"]);
  await shot(page, "containers");
});

test("l streams live logs with a container picker; t shows timestamps; p shows previous logs", async () => {
  await openPods();
  await selectRow(page, "multi");
  await page.keyboard.press("l");
  const picker = page.locator("[role=listbox] [role=option]");
  await expect(picker).toHaveText([/app/, /sidecar/, /all containers/]);
  await page.keyboard.press("j");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/pods\/multi\/logs\?c=sidecar$/);
  const lines = page.locator(".log-view .ll:not(.ll-info)");
  await expect(lines.first()).toHaveText(/^sidecar line \d+$/, { timeout: 20_000 });
  const n1 = Number((await lines.last().innerText()).match(/\d+$/)[0]);
  await expect.poll(async () => Number((await lines.last().innerText()).match(/\d+$/)?.[0] ?? 0), { timeout: 10_000 }).toBeGreaterThan(n1);
  await page.keyboard.press("t");
  await expect(page.locator(".log-view .ll-ts").first()).toHaveAttribute("title", /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z$/);
  await expect(page.locator(".log-view .ll-ts").first()).toHaveText(/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(\.\d+)?\s*$/);
  await shot(page, "logs");
  await page.keyboard.press("t");

  // The header shows the range presets where the namespace keys were; the title shows the range.
  await expect(page.locator(".menu-col").first()).toContainText("<0>tail");
  await expect(title(page)).toContainText("Logs(k9w-e2e/multi:sidecar)[tail]");
  const status = page.locator(".log-indicator");
  await expect(status).toHaveText(/Autoscroll:On\s*ColumnLock:Off\s*FullScreen:Off\s*Timestamps:Off\s*Wrap:Off/);

  // 1: head, from the start of the log (line 1 comes back); 2: since 1m; 0: tail again.
  await page.keyboard.press("1");
  await expect(title(page)).toContainText("[head");
  await expect(page.locator(".flash")).toContainText("logs: from the start");
  await page.keyboard.press("g");
  await expect(lines.first()).toHaveText(/^sidecar line [01]$/, { timeout: 20_000 });
  await page.keyboard.press("2");
  await expect(title(page)).toContainText("[1m]");
  await page.keyboard.press("0");
  await expect(title(page)).toContainText("[tail]");

  // w: wrap; L: column lock; f: full screen hides the header and the crumbs, Esc restores.
  await page.keyboard.press("w");
  await expect(page.locator(".log-view")).toHaveClass(/\bwrap\b/);
  await expect(status).toContainText("Wrap:On");
  await page.keyboard.press("w");
  await page.keyboard.press("L");
  await expect(status).toContainText("ColumnLock:On");
  await page.keyboard.press("L");
  await page.keyboard.press("f");
  await expect(status).toContainText("FullScreen:On");
  await expect(page.locator(".header")).toBeHidden();
  await expect(page.locator(".crumbs")).toBeHidden();
  await page.keyboard.press("Escape");
  await expect(page.locator(".header")).toBeVisible();
  await expect(page).toHaveURL(/\/pods\/multi\/logs\?c=sidecar$/);

  // m: a mark line; c: copy; Ctrl-s: a file download instead of the browser's "save page".
  await page.keyboard.press("G"); // back to following: the mark is the newest line
  // "0" above opened a new stream with an empty view: copy needs its lines, not the mark alone.
  await expect(lines.first()).toHaveText(/^sidecar line \d+$/);
  await page.keyboard.press("m");
  // A full-width rule with the label centred; the line itself (copy, save) is "── mark hh:mm:ss ──".
  await expect(page.locator(".log-view .ll-rule").last()).toHaveText(/^mark \d\d:\d\d:\d\d$/);
  await expect(page.locator(".log-view .ll-rule").last()).toHaveAttribute("title", /^── mark \d\d:\d\d:\d\d ──$/);
  await page.keyboard.press("c");
  await expect(page.locator(".flash")).toContainText(/copied \d+ lines to the clipboard/);
  expect(await page.evaluate(() => navigator.clipboard.readText())).toMatch(/sidecar line \d+\n/);
  const [dl] = await Promise.all([page.waitForEvent("download"), page.keyboard.press("Control+s")]);
  expect(dl.suggestedFilename()).toMatch(/^multi-sidecar-\d{8}-\d{6}\.log$/);
  expect(readFileSync(await dl.path(), "utf8")).toMatch(/sidecar line \d+\n/);
  // shift-c: clear
  await page.keyboard.press("Shift+C");
  await expect.poll(() => lines.count()).toBeLessThan(5);
  await page.keyboard.press("Escape");

  await openPods();
  await selectRow(page, "restarted");
  await page.keyboard.press("p");
  await expect(page).toHaveURL(/\/pods\/restarted\/logs\?prev=1$/);
  await expect(page.locator(".log-view")).toContainText("first run: exiting");
  await expect(page.locator(".log-view")).toContainText("end of previous logs");
  await expect(page.locator(".log-view")).not.toContainText("second run");
});

// A shell opened by URL asks first, naming the target.
async function gotoShell(pod) {
  await page.goto(`${BASE}/ns/${NS}/pods/${pod}/shell`);
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText(pod);
  await dialog.getByRole("button", { name: "<Open shell>" }).click();
}

test("s opens a shell: output, colours, line editing, Ctrl-c, paste, resize, exit", async () => {
  await openPods();
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await selectRow(page, pod);
  await page.keyboard.press("s");
  await expect(page).toHaveURL(TERMS);
  await waitTerm(page, new RegExp(`@${pod}:.*#\\s*$`, "m"));
  expect(w.sent.some((s) => s.includes('"op":"exec"'))).toBe(true);

  await page.keyboard.type("ls -");
  await expect(page.locator(".term-ghost")).toHaveText("la");
  await page.keyboard.press("Tab");
  await expect(page.locator(".term-ghost")).toBeHidden();
  await expect(page.locator(".xterm-helper-textarea")).toBeFocused();
  await page.keyboard.press("Enter");
  await waitTerm(page, /total\s+\d+/);

  await page.keyboard.type("echo hello-$((6*7))");
  await page.keyboard.press("Enter");
  await waitTerm(page, /hello-42/);

  await page.keyboard.type("printf '\\033[31mred-text\\033[0m\\n'");
  await page.keyboard.press("Enter");
  // The output line, not the echoed command (which also contains the text).
  await waitTerm(page, /^red-text\s*$/m);
  const red = () => page.evaluate(() => [...document.querySelectorAll(".xterm-rows span")].some((s) => s.textContent === "red-text" && /xterm-fg-1\b/.test(s.className)));
  await expect.poll(red, { message: "ANSI red rendered" }).toBe(true);

  // Arrow keys: edit the line before running it.
  await page.keyboard.type("echo abc");
  await page.keyboard.press("ArrowLeft");
  await page.keyboard.press("ArrowLeft");
  await page.keyboard.type("X");
  await page.keyboard.press("Enter");
  await waitTerm(page, /aXbc/);

  // Ctrl-c interrupts; ":" typed in the terminal never opens the prompt.
  await page.keyboard.type("sleep 30");
  await page.keyboard.press("Enter");
  await page.waitForTimeout(500);
  await page.keyboard.press("Control+c");
  await page.keyboard.type("echo after-ctrl-c :");
  await page.keyboard.press("Enter");
  await waitTerm(page, /^after-ctrl-c :\s*$/m, 5_000);
  await expect(page.locator(".prompt")).toHaveCount(0);

  // Paste through the clipboard event xterm listens to.
  await page.evaluate(() => {
    const ta = document.querySelector(".xterm-helper-textarea");
    const dt = new DataTransfer();
    dt.setData("text/plain", "echo pasted-$((1+1))");
    ta.dispatchEvent(new ClipboardEvent("paste", { clipboardData: dt, bubbles: true, cancelable: true }));
  });
  await page.keyboard.press("Enter");
  await waitTerm(page, /pasted-2/);

  const size = async () => (await termText(page)).match(/^\d+ \d+$/gm)?.at(-1);
  await page.keyboard.type("clear; stty size");
  await page.keyboard.press("Enter");
  await waitTerm(page, /^\d+ \d+$/m);
  const before = await size();
  const resizes = w.sent.filter((s) => s.includes('"op":"resize"')).length;
  await page.setViewportSize({ width: 1000, height: 640 });
  await expect.poll(() => w.sent.filter((s) => s.includes('"op":"resize"')).length).toBeGreaterThan(resizes);
  await page.waitForTimeout(300);
  await page.keyboard.type("clear; stty size");
  await page.keyboard.press("Enter");
  await expect.poll(size).not.toBe(before);
  await page.setViewportSize({ width: 1400, height: 820 });
  await page.waitForTimeout(300);
  await page.keyboard.type("clear");
  await page.keyboard.press("Enter");
  await page.keyboard.type("echo shell-ok; uname -s; ls /");
  await page.keyboard.press("Enter");
  await waitTerm(page, /^shell-ok$/m);
  await page.waitForTimeout(300);
  await shot(page, "shell");

  // exit ends the shell: the tab stays, marked ended, with its scrollback; Esc goes back.
  await page.keyboard.type("exit");
  await page.keyboard.press("Enter");
  await expect(page.locator(".term-tab-active")).toHaveClass(/term-tab-ended/);
  await expect(page.locator(".flash").first()).toContainText("shell ended (exit 0)");
  expect(await termText(page)).toMatch(/shell-ok/);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(atList(`/ns/${NS}/pods`));
  await expect(page.locator(".term-slot .xterm")).toHaveCount(0);
});

test("a shell address never starts a shell by itself: reload, Back, Forward", async () => {
  await openPods();
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  const execs = () => w.sent.filter((s) => s.includes('"op":"exec"')).length;
  const pressS = async () => {
    await selectRow(page, pod);
    await page.keyboard.press("s");
    await waitTerm(page, PROMPT);
    return execs();
  };
  // The shell address of a pod still resolves: it asks first and starts nothing.
  const asks = async (started, how) => {
    await expect(page, how).toHaveURL(new RegExp(`/pods/${pod}/shell$`));
    await expect(page.getByRole("dialog"), how).toContainText("opened by a link, a reload or the browser history");
    await page.waitForTimeout(500);
    expect(execs(), how).toBe(started);
  };
  // A reload of the terminal area brings the tabs back closed: nothing starts until Enter.
  const closed = async (started, how) => {
    await expect(page, how).toHaveURL(TERMS);
    await expect(page.locator(".term-tab-active"), how).toHaveClass(/term-tab-closed/);
    await expect(page.locator("[data-term-closed]"), how).toBeVisible();
    await page.waitForTimeout(500);
    expect(execs(), how).toBe(started);
  };
  const backToPods = async () => {
    await page.goBack();
    await expect(page).toHaveURL(atList(`/ns/${NS}/pods`));
    await loaded(page);
  };

  let started = await pressS();
  await expect(page).toHaveURL(TERMS);
  await page.reload();
  await closed(started, "reload");
  await backToPods();
  await page.goForward();
  await closed(started, "forward after a reload");
  // Enter reopens the closed tab: a new shell.
  await page.keyboard.press("Enter");
  await waitTerm(page, PROMPT);
  expect(execs()).toBe(started + 1);
  started = execs();
  await backToPods();

  // Back and Forward in the app show the running tab again; no second shell starts.
  started = await pressS();
  await backToPods();
  await page.goForward();
  await expect(page).toHaveURL(TERMS);
  await expect(page.locator(".term-tab-active")).toHaveClass(/term-tab-live/);
  await page.waitForTimeout(500);
  expect(execs()).toBe(started);

  // The old shell address, typed or from the history.
  await page.goto(`${BASE}/ns/${NS}/pods/${pod}/shell`);
  await asks(execs(), "address");
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(atList(`/ns/${NS}/pods`));
});

// Cutting the connection alone leaves the shell running in the container: the
// server hangs it up first.
test("closing a shell ends its processes in the container", async () => {
  await openPods();
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  const script = 'for p in /proc/[0-9]*; do tr "\\0" " " <$p/cmdline; echo; done 2>/dev/null';
  const processes = () =>
    kubectl("exec", "-n", NS, pod, "--", "sh", "-c", script)
      .split("\n")
      .map((l) => l.trim())
      .filter((l) => l === "sh" || l.endsWith("sleep 987"))
      .sort();
  const before = processes();
  await selectRow(page, pod);
  await page.keyboard.press("s");
  await waitTerm(page, PROMPT);
  // A nested shell with a program in the foreground.
  await page.keyboard.type("sh");
  await page.keyboard.press("Enter");
  await page.keyboard.type("/bin/sleep 987");
  await page.keyboard.press("Enter");
  await expect.poll(processes).toContain("/bin/sleep 987");
  // alt-w closes the tab (Ctrl-Shift-X would only go back and leave it running); it asks first.
  const id = await page.locator(".term-tab-active").getAttribute("data-term-tab");
  await page.keyboard.press("Alt+KeyW");
  const confirm = page.locator(".dialog-confirm").filter({ hasText: "Close terminal" });
  await expect(confirm).toContainText("Closing the tab ends the shell.");
  await confirm.getByRole("button", { name: "<Close>" }).click();
  await expect(page.locator(`[data-term-tab="${id}"]`)).toHaveCount(0);
  await expect.poll(processes, { timeout: 15_000 }).toEqual(before);
});

test("a container without a shell goes back with the error in the status line", async () => {
  await gotoShell("noshell");
  await expect(page.locator(".flash-err")).toContainText("no shell in this container: /bin/sh was not found", { timeout: 20_000 });
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  // No broken tab stays behind.
  await expect(page.locator(".xterm")).toHaveCount(0);
  await expect(page.locator(".term-tab-starting, .term-tab-loading")).toHaveCount(0);
});

test("an idle shell is closed by the server with the idle_timeout reason", async () => {
  test.skip(!process.env.E2E_EXEC_IDLE, "server not started with a short --exec-idle-timeout");
  await openPods();
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await gotoShell(pod);
  await waitTerm(page, PROMPT);
  await expect(page.locator(".flash-err")).toContainText("idle timeout", { timeout: Number(process.env.E2E_EXEC_IDLE) * 1000 + 20_000 });
  // The shell was live: its tab stays, marked ended, until closed; Esc goes back.
  await expect(page).toHaveURL(TERMS);
  await expect(page.locator(".term-tab-active")).toHaveClass(/term-tab-ended/);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
});

test("live add, update and delete of a pod; its AGE ticks", async () => {
  await openPods();
  const name = "e2e-live";
  kubectl("delete", "pod", name, "-n", NS, "--ignore-not-found", "--wait=true");
  kubectl("run", name, "-n", NS, "--image=busybox:1.36", "--restart=Never", "--overrides", '{"spec":{"terminationGracePeriodSeconds":0}}', "--", "sleep", "3600");
  await expect(row(page, name)).toHaveCount(1, { timeout: 20_000 });
  await expect(row(page, name).locator("[role=gridcell]").nth(2)).toHaveText("Running", { timeout: 60_000 });
  // No server update arrives while it just runs; the age still moves.
  const age = row(page, name).locator("[role=gridcell]").nth((await headers(page)).indexOf("AGE"));
  const a1 = await age.innerText();
  await expect.poll(() => age.innerText(), { timeout: 5_000 }).not.toBe(a1);
  kubectl("label", "pod", name, "-n", NS, "e2e=updated");
  await expect(row(page, name)).toHaveClass(/hl-mod/, { timeout: 10_000 });
  kubectl("delete", "pod", name, "-n", NS, "--wait=false", "--grace-period=0", "--force");
  await expect(row(page, name)).toHaveCount(0, { timeout: 30_000 });
});

test("back, forward and deep links", async () => {
  await openPods();
  await command(page, "svc");
  await expect(page).toHaveURL(/\/services$/);
  await command(page, "deploy");
  await expect(page).toHaveURL(/\/deployments$/);
  await page.goBack();
  await expect(page).toHaveURL(/\/services$/);
  await expect(title(page)).toContainText("Services");
  await page.goForward();
  await expect(page).toHaveURL(/\/deployments$/);
  await expect(title(page)).toContainText("Deployments");

  await page.goto(`${BASE}/ns/${NS}/pods/multi/describe`);
  await expect(page.locator(".text-view")).toContainText("Name:");
  await page.goto(`${BASE}/ns/${NS}/configmaps`);
  await loaded(page);
  expect(await names(page)).toContain("text-check");
});

// ---- Esc, focus, the shell exit chord, themes ----

const flash = () => page.locator(".flash");
const selected = () => page.locator("#main-grid .tbody [role=row][aria-selected=true] [role=gridcell]").first();

test("Esc pops one level at a time; at the top it stays and says so", async () => {
  await page.goto(`${BASE}/ns/${NS}/deployments`);
  await loaded(page, 2);
  await page.keyboard.press("G");
  await expect(selected()).toHaveText("web");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/deployments\/web\/pods$/);
  await loaded(page, 2);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/containers$/);
  await loaded(page);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(/\/deployments\/web\/pods$/);
  await loaded(page, 2);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/deployments$`));
  await loaded(page);
  await page.keyboard.press("Escape");
  await expect(flash()).toContainText("top level");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/deployments$`));
  // A ":" command starts a new stack (as in k9s): Esc stays there too.
  await command(page, "svc");
  await loaded(page);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/services$`));
  await expect(flash()).toContainText("top level");
});

test("Enter on a namespace opens its pods as a child: Esc returns to the namespaces", async () => {
  await page.goto(`${BASE}/ns/_/namespaces`);
  await loaded(page);
  await selectRow(page, NS);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await expect(page.locator(".crumb")).toHaveText(["<namespaces>", "<pods>"]);
  await loaded(page);
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(atList(`/ns/_/namespaces`));
});

test("Esc still goes back after a mouse click anywhere", async () => {
  for (const sel of ["#main-grid .tbody [role=row]", ".header", ".frame-title", ".status-line", "body"]) {
    await page.goto(`${BASE}/ns/${NS}/pods`);
    await loaded(page);
    await selectRow(page, "multi");
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(/\/pods\/multi\/containers$/);
    await loaded(page);
    await page.locator(sel).first().click({ position: { x: 2, y: 2 }, force: true });
    await page.keyboard.press("Escape");
    await expect(page, `after a click on ${sel}`).toHaveURL(atList(`/ns/${NS}/pods`));
  }
});

test("prompts: Esc closes; clicking away closes the command bar and keeps a filter; keys keep working", async () => {
  await openPods();
  await page.keyboard.press(":");
  await page.keyboard.type("dep");
  await expect(page.locator(".ghost-rest")).toHaveText("loyment");
  await page.keyboard.press("Escape");
  await expect(page.locator(".prompt")).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));

  await page.keyboard.press(":");
  await expect(page.locator(".prompt input")).toBeFocused();
  await row(page, "multi").click();
  await expect(page.locator(".prompt")).toHaveCount(0);
  await expect(selected()).toHaveText("multi");
  await page.keyboard.press("j");
  await expect(selected()).not.toHaveText("multi");

  await page.keyboard.press("/");
  await page.keyboard.type("web");
  await expect(rows(page)).toHaveCount(2);
  await rows(page).first().click();
  await expect(page.locator(".prompt")).toHaveCount(0);
  await expect(title(page)).toContainText("</web>");
  await page.keyboard.press("Escape"); // clears the filter
  await expect(title(page)).not.toContainText("</web>");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
});

test("container picker and help overlay: keys work even after a click elsewhere", async () => {
  await openPods();
  await selectRow(page, "multi");
  await page.keyboard.press("l");
  await expect(page.locator("[role=listbox] [role=option]")).toHaveCount(3); // app, sidecar, all containers
  // The keys work after a click inside the picker (on its title), and a click outside it closes it.
  await page.locator(".menu-title").click();
  await page.keyboard.press("j");
  await expect(page.locator("[role=option][aria-selected=true]")).toContainText("sidecar");
  await page.mouse.click(2, 2); // the backdrop
  await expect(page.locator("[role=listbox] [role=option]")).toHaveCount(0);
  await expect(page).toHaveURL(atList(`/ns/${NS}/pods`));

  await loaded(page);
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.locator(".dialog-help")).toHaveCount(0);
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help")).toBeVisible();
  await page.mouse.click(5, 5); // the backdrop
  await expect(page.locator(".dialog-help")).toHaveCount(0);
});

test("running shell: Esc reaches the program, Ctrl-Shift-X goes back and leaves it running, alt-w closes it; an ended tab goes back on Esc", async () => {
  await openPods();
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await gotoShell(pod);
  await waitTerm(page, PROMPT);
  await expect(page).toHaveURL(TERMS);
  await expect(title(page)).toContainText("Terminals(");
  await expect(title(page)).toContainText("<ctrl-shift-x> back");
  await expect(page.locator(".menu")).toContainText("Close tab");
  // cat -v prints Esc as ^[ : the key went to the container and the view stayed.
  await page.keyboard.type("cat -v");
  await page.keyboard.press("Enter");
  await page.keyboard.press("Escape");
  await page.keyboard.press("Enter");
  await waitTerm(page, /\^\[/);
  await expect(page).toHaveURL(TERMS);
  await page.keyboard.press("Control+c");
  // Focus outside the terminal (a click): Esc brings it back instead of leaving.
  await page.locator(".header").click({ position: { x: 2, y: 2 } });
  await page.keyboard.press("Escape");
  await expect(page.locator(".term-slot .xterm-helper-textarea")).toBeFocused();
  await expect(page).toHaveURL(TERMS);

  // Ctrl-Shift-X goes back; the shell keeps running and the header leads back to it.
  const id = await page.locator(".term-tab-active").getAttribute("data-term-tab");
  await page.keyboard.press("Control+Shift+X");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await expect(page.locator(".term-slot .xterm")).toHaveCount(0);
  await page.locator("[data-hdr-terms]").click();
  await expect(page).toHaveURL(TERMS);
  await expect(page.locator(`[data-term-tab="${id}"]`)).toHaveClass(/term-tab-live/);
  await page.locator(".term-slot .term-host").click();
  await page.keyboard.type("echo still-$((1+2))");
  await page.keyboard.press("Enter");
  await waitTerm(page, /^still-3\s*$/m);

  // alt-w asks first while it runs; Cancel keeps it, Close ends it.
  await page.keyboard.press("Alt+KeyW");
  const confirm = page.locator(".dialog-confirm").filter({ hasText: "Close terminal" });
  await expect(confirm).toBeVisible();
  await confirm.getByRole("button", { name: "<Cancel>" }).click();
  await expect(page.locator(`[data-term-tab="${id}"]`)).toHaveClass(/term-tab-live/);
  await page.keyboard.press("Alt+KeyW");
  await confirm.getByRole("button", { name: "<Close>" }).click();
  await expect(page.locator(`[data-term-tab="${id}"]`)).toHaveCount(0);

  // A non-zero status (here after Ctrl-c, then exit) ends the tab without an error; Esc goes back.
  await gotoShell(pod);
  await waitTerm(page, PROMPT);
  await page.keyboard.type("sleep 30");
  await page.keyboard.press("Enter");
  await page.keyboard.press("Control+c");
  await page.keyboard.type("exit");
  await page.keyboard.press("Enter");
  await expect(page.locator(".term-tab-active")).toHaveClass(/term-tab-ended/);
  await expect(page.locator(".flash").first()).toContainText("shell ended (exit");
  await expect(page.locator(".flash-err, .banner.err, .view-problem.vp-err")).toHaveCount(0);
  await expect(title(page)).toContainText("<esc>/<enter> back");
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));

  // Ctrl-d on an empty prompt ends it too; Enter goes back.
  await gotoShell(pod);
  await waitTerm(page, PROMPT);
  await page.keyboard.press("Control+d");
  await expect(page.locator(".term-tab-active")).toHaveClass(/term-tab-ended/);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
});

test(":theme <name> switches and persists the theme, including an open terminal", async () => {
  const bg = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor);
  await openPods();
  await command(page, "theme k9w-light");
  await expect(flash()).toContainText("theme: k9w Light");
  expect(await page.evaluate(() => [document.documentElement.dataset.theme, localStorage.getItem("k9w.theme")])).toEqual(["k9w-light", "k9w-light"]);
  expect(await bg()).toBe("rgb(244, 241, 234)");
  await page.reload();
  expect(await page.evaluate(() => document.documentElement.dataset.theme)).toBe("k9w-light");
  await loaded(page);
  await shot(page, "pods-light");
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await gotoShell(pod);
  await waitTerm(page, PROMPT);
  const termBg = () => page.evaluate(() => getComputedStyle(document.querySelector(".xterm-viewport")).backgroundColor);
  expect(await termBg()).toBe("rgb(244, 241, 234)");
  await page.locator(".header").click({ position: { x: 2, y: 2 } });
  await command(page, "theme dracula");
  await expect.poll(termBg).toBe("rgb(40, 42, 54)");
  await page.locator(".header").click({ position: { x: 2, y: 2 } });
  await command(page, "theme k9s");
  await expect.poll(termBg).toBe("rgb(10, 14, 20)");
  await page.keyboard.press("Control+Shift+X");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  // The old stored values migrate: "light" is k9w Light.
  await page.evaluate(() => localStorage.setItem("k9w.theme", "light"));
  await page.reload();
  expect(await page.evaluate(() => [document.documentElement.dataset.theme, localStorage.getItem("k9w.theme")])).toEqual(["k9w-light", "k9w-light"]);
  await loaded(page);
  await command(page, "theme auto nord github-light");
  expect(await page.evaluate(() => [localStorage.getItem("k9w.theme"), JSON.parse(localStorage.getItem("k9w.theme.auto"))])).toEqual(["auto", { dark: "nord", light: "github-light" }]);
  const want = await page.evaluate(() => (matchMedia("(prefers-color-scheme: dark)").matches ? "nord" : "github-light"));
  expect(await page.evaluate(() => document.documentElement.dataset.theme)).toBe(want);
  await command(page, "theme auto k9s k9w-light");
  expect(await page.evaluate(() => [localStorage.getItem("k9w.theme"), localStorage.getItem("k9w.theme.auto")])).toEqual(["auto", null]);
  await command(page, "theme purple");
  await expect(flash()).toContainText('unknown theme "purple"');
});

test(":theme picker: moving previews, Esc reverts, Enter keeps, reload keeps; it is in the help", async () => {
  const bg = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor);
  await openPods();
  await command(page, "theme k9s");
  expect(await bg()).toBe("rgb(10, 14, 20)");
  await command(page, "theme");
  const picker = page.locator(".theme-picker");
  await expect(picker).toBeVisible();
  await expect(picker.locator(".picker-group")).toHaveText(["Dark", "Light", "Auto (follows the OS)"]);
  await expect(picker.locator(".swatch").first()).toBeVisible();
  await expect(picker.locator("[role=option].sel")).toContainText("k9s");
  await page.keyboard.press("j"); // Dracula, previewed at once
  await expect(picker.locator("[role=option].sel")).toContainText("Dracula");
  await expect.poll(bg).toBe("rgb(40, 42, 54)");
  // k9s is the default: nothing stored, and the preview stores nothing either.
  expect(await page.evaluate(() => localStorage.getItem("k9w.theme"))).toBe(null);
  // Keys stay in the picker: ":" opens no prompt.
  await page.keyboard.press(":");
  await expect(page.locator(".prompt")).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(picker).toHaveCount(0);
  await expect.poll(bg).toBe("rgb(10, 14, 20)");
  expect(await page.evaluate(() => document.documentElement.dataset.theme)).toBe("k9s");

  // Short and centred both ways; a click outside cancels, like Esc.
  await command(page, "theme");
  const vh = page.viewportSize().height;
  const pb = await picker.boundingBox();
  expect(Math.abs(pb.y + pb.height / 2 - vh / 2)).toBeLessThan(vh * 0.05);
  expect(pb.height).toBeLessThan(vh * 0.8);
  await page.keyboard.press("j");
  await expect.poll(bg).toBe("rgb(40, 42, 54)");
  await page.mouse.click(5, vh - 5);
  await expect(picker).toHaveCount(0);
  await expect.poll(bg).toBe("rgb(10, 14, 20)");

  await command(page, "theme");
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("ArrowDown"); // Nord
  await page.keyboard.press("Enter");
  await expect(picker).toHaveCount(0);
  await expect(flash()).toContainText("theme: Nord");
  await expect.poll(bg).toBe("rgb(46, 52, 64)");
  await page.reload();
  await loaded(page);
  expect(await bg()).toBe("rgb(46, 52, 64)");
  expect(await page.evaluate(() => localStorage.getItem("k9w.theme"))).toBe("nord");
  await page.keyboard.press("?");
  await expect(page.locator(".dialog-help")).toContainText("Theme picker");
  await page.keyboard.press("Escape");
  await command(page, "theme auto");
});

test("table: columns fill the frame, numbers are right-aligned, the header lines up", async () => {
  await page.goto(`${BASE}/ns/_/namespaces`);
  await loaded(page);
  const box = await page.evaluate(() => {
    const g = document.querySelector("#main-grid").getBoundingClientRect();
    const h = [...document.querySelectorAll("#main-grid [role=columnheader]")].map((c) => Math.round(c.getBoundingClientRect().left - g.left));
    const c = [...document.querySelectorAll("#main-grid .tbody [role=row]:first-child [role=gridcell]")].map((c) => Math.round(c.getBoundingClientRect().left - g.left));
    return { w: g.width, h, c };
  });
  expect(box.h).toEqual(box.c);
  expect(box.h[1] / box.w).toBeGreaterThan(0.25); // STATUS about a third across, as in k9s
  expect(box.h[2] / box.w).toBeGreaterThan(0.55);
  await openPods();
  const align = await page.evaluate(() =>
    [...document.querySelectorAll("#main-grid [role=columnheader]")].map((c) => [c.textContent.replace(/[↑↓]/, ""), getComputedStyle(c).textAlign]),
  );
  expect(Object.fromEntries(align)).toMatchObject({ NAME: "start", READY: "start", STATUS: "start", RESTARTS: "right", AGE: "start" });
});

test("mouse wheel moves the selection a row per notch and keeps it visible", async () => {
  await page.goto(`${BASE}/ns/_all/pods`);
  await loaded(page, 15);
  await page.keyboard.press("g");
  const sel = () =>
    page.evaluate(() => {
      const r = document.querySelector("#main-grid .tbody [role=row][aria-selected=true]");
      return r ? Number(r.getAttribute("aria-rowindex")) - 2 : -1;
    });
  expect(await sel()).toBe(0);
  const g = await grid(page).boundingBox();
  await page.mouse.move(g.x + g.width / 2, g.y + 60);
  // One notch (100 px in Chrome on Windows) is one row, not 100 px worth of rows.
  await page.mouse.wheel(0, 100);
  await expect.poll(sel).toBe(1);
  await page.mouse.wheel(0, 100);
  await expect.poll(sel).toBe(2);
  await page.mouse.wheel(0, -100);
  await expect.poll(sel).toBe(1);
  // Further down in a short window: the selected row stays inside the grid.
  await page.setViewportSize({ width: 1400, height: 400 });
  for (let i = 0; i < 16; i++) await page.mouse.wheel(0, 100);
  await expect.poll(sel).toBe(17);
  const inView = await page.evaluate(() => {
    const g = document.querySelector("#main-grid").getBoundingClientRect();
    const r = document.querySelector("#main-grid .tbody [role=row][aria-selected=true]").getBoundingClientRect();
    return r.top >= g.top && r.bottom <= g.bottom + 1;
  });
  expect(inView).toBe(true);
  await page.setViewportSize({ width: 1400, height: 820 });
});

test("no console errors and no CSP violations", async () => {
  await expectClean(page, w);
});
