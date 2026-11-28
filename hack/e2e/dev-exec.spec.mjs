// Dev mode with --feature-exec: browsing, views, logs, shell, live updates.
import { expect, test } from "@playwright/test";
import {
  BASE,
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
  await ctx.grantPermissions(["clipboard-read", "clipboard-write"], { origin: BASE });
  page = await ctx.newPage();
  w = watch(page);
  await trackCsp(page);
});
test.afterAll(async () => page?.context().close());

/** busybox sh prompt ("/ # "). */
const PROMPT = /[#$]\s*$/m;

async function openPods(ns = NS) {
  await page.goto(`${BASE}/ns/${ns}/pods`);
  await expect(title(page)).toContainText(`Pods(${ns})`);
  await loaded(page);
}

test("default view is pods; header shows the kubeconfig context", async () => {
  const resp = await page.goto(BASE + "/");
  expect(resp.headers()["content-security-policy"]).toContain("default-src 'self'");
  await expect(page).toHaveURL(/\/ns\/[^/]+\/pods$/);
  await expect(title(page)).toContainText("Pods(");
  const ctxName = kubectl("config", "current-context").trim();
  const info = await page.locator(".info").innerText();
  expect(info).toMatch(new RegExp(`Context:\\s*${ctxName}`));
  expect(info).toMatch(/W9s URL:\s*127\.0\.0\.1:\d+/);
  expect(info).toMatch(/User:\s*dev/);
  expect(info).toMatch(/K8s Rev:\s*v\d+\.\d+/);
});

test("pods of the fixture namespace: columns and row states", async () => {
  await openPods();
  expect(await headers(page)).toEqual(["NAME", "READY", "STATUS", "RESTARTS", "AGE"]);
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
  expect(await headers(page)).toEqual(expect.arrayContaining(["NAME", "STATUS", "ROLES", "AGE", "VERSION"]));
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
    ["cm", `/ns/${NS}/configmaps`, "Configmaps", "text-check"],
    ["sec", `/ns/${NS}/secrets`, "Secrets", "db"],
    ["ct", `/ns/${NS}/crontabs`, "Crontabs", "nightly"],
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
  await expect(page.locator(".ghost-rest")).toHaveText("loyments");
  await shot(page, "prompt");
  await page.keyboard.press("Tab");
  await expect(page.locator(".prompt input")).toHaveValue("deployments");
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
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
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

test("Enter drills deployment -> pods -> containers; service and node drill down", async () => {
  await page.goto(`${BASE}/ns/${NS}/deployments`);
  await loaded(page);
  await selectRow(page, "web");
  await page.keyboard.press("Escape"); // clear the filter, keep the cursor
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
  await expect(picker).toHaveText([/app/, /sidecar/]);
  await page.keyboard.press("j");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/pods\/multi\/logs\?c=sidecar$/);
  const lines = page.locator(".log-view .ll:not(.ll-info)");
  await expect(lines.first()).toHaveText(/^sidecar line \d+$/, { timeout: 20_000 });
  const n1 = Number((await lines.last().innerText()).match(/\d+$/)[0]);
  await expect.poll(async () => Number((await lines.last().innerText()).match(/\d+$/)?.[0] ?? 0), { timeout: 10_000 }).toBeGreaterThan(n1);
  await page.keyboard.press("t");
  await expect(page.locator(".log-view .ll-ts").first()).toHaveText(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z\s*$/);
  await shot(page, "logs");
  await page.keyboard.press("Escape");

  await openPods();
  await selectRow(page, "restarted");
  await page.keyboard.press("p");
  await expect(page).toHaveURL(/\/pods\/restarted\/logs\?prev=1$/);
  await expect(page.locator(".log-view")).toContainText("first run: exiting");
  await expect(page.locator(".log-view")).toContainText("end of previous logs");
  await expect(page.locator(".log-view")).not.toContainText("second run");
});

test("s opens a shell: output, colours, line editing, Ctrl-c, paste, resize, exit", async () => {
  await openPods();
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await selectRow(page, pod);
  await page.keyboard.press("s");
  await expect(page).toHaveURL(new RegExp(`/pods/${pod}/shell$`));
  await waitTerm(page, PROMPT);
  expect(w.sent.some((s) => s.includes('"op":"exec"'))).toBe(true);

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

  await page.keyboard.type("exit");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await expect(page.locator(".flash")).toContainText("session ended (exit 0)");
});

test("a container without a shell ends with a clear error", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods/noshell/shell`);
  await expect(page.locator(".banner.err")).toContainText("no shell in this container: /bin/sh was not found", { timeout: 20_000 });
});

test("an idle shell is closed by the server with the idle_timeout reason", async () => {
  test.skip(!process.env.E2E_EXEC_IDLE, "server not started with a short --exec-idle-timeout");
  await openPods();
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await page.goto(`${BASE}/ns/${NS}/pods/${pod}/shell`);
  await waitTerm(page, PROMPT);
  await expect(page.locator(".banner.err")).toContainText("idle timeout", { timeout: Number(process.env.E2E_EXEC_IDLE) * 1000 + 20_000 });
});

test("live add, update and delete of a pod; its AGE ticks", async () => {
  await openPods();
  const name = "e2e-live";
  kubectl("delete", "pod", name, "-n", NS, "--ignore-not-found", "--wait=true");
  kubectl("run", name, "-n", NS, "--image=busybox:1.36", "--restart=Never", "--overrides", '{"spec":{"terminationGracePeriodSeconds":0}}', "--", "sleep", "3600");
  await expect(row(page, name)).toHaveCount(1, { timeout: 20_000 });
  await expect(row(page, name).locator("[role=gridcell]").nth(2)).toHaveText("Running", { timeout: 60_000 });
  // No server update arrives while it just runs; the age still moves.
  const age = row(page, name).locator("[role=gridcell]").nth(4);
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
  await loaded(page);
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
  await expect(page).toHaveURL(/\/ns\/_\/namespaces$/);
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
    await expect(page, `after a click on ${sel}`).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  }
});

test("prompts: Esc closes; clicking away closes the command bar and keeps a filter; keys keep working", async () => {
  await openPods();
  await page.keyboard.press(":");
  await page.keyboard.type("dep");
  await expect(page.locator(".ghost-rest")).toHaveText("loyments");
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
  await expect(page.locator("[role=listbox] [role=option]")).toHaveCount(2);
  await page.locator(".header").click({ position: { x: 2, y: 2 } });
  await page.keyboard.press("j");
  await expect(page.locator("[role=option][aria-selected=true]")).toContainText("sidecar");
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));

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

test("running shell: Esc reaches the program, Ctrl-Shift-X closes it; an ended shell goes back on Esc", async () => {
  await openPods();
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await page.goto(`${BASE}/ns/${NS}/pods/${pod}/shell`);
  await waitTerm(page, PROMPT);
  await expect(title(page)).toContainText("<ctrl-shift-x> close");
  await expect(page.locator(".menu")).toContainText("Close shell");
  // cat -v prints Esc as ^[ : the key went to the container and the view stayed.
  await page.keyboard.type("cat -v");
  await page.keyboard.press("Enter");
  await page.keyboard.press("Escape");
  await page.keyboard.press("Enter");
  await waitTerm(page, /\^\[/);
  await expect(page).toHaveURL(new RegExp(`/pods/${pod}/shell$`));
  await page.keyboard.press("Control+c");
  // Focus outside the terminal (a click): Esc brings it back instead of leaving.
  await page.locator(".header").click({ position: { x: 2, y: 2 } });
  await page.keyboard.press("Escape");
  await expect(page.locator(".xterm-helper-textarea")).toBeFocused();
  await expect(page).toHaveURL(new RegExp(`/pods/${pod}/shell$`));
  await page.keyboard.press("Control+Shift+X");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await expect(page.locator(".xterm")).toHaveCount(0);

  await page.goto(`${BASE}/ns/${NS}/pods/${pod}/shell`);
  await waitTerm(page, PROMPT);
  await page.keyboard.type("exit 3");
  await page.keyboard.press("Enter");
  await expect(page.locator(".banner.err")).toContainText("exit 3");
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
});

test(":theme switches and persists the theme, including an open terminal", async () => {
  const bg = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor);
  await openPods();
  await command(page, "theme light");
  await expect(flash()).toContainText("theme: light");
  expect(await page.evaluate(() => [document.documentElement.dataset.theme, localStorage.getItem("w9s.theme")])).toEqual(["light", "light"]);
  expect(await bg()).toBe("rgb(251, 251, 249)");
  await page.reload();
  expect(await page.evaluate(() => document.documentElement.dataset.theme)).toBe("light");
  await loaded(page);
  await shot(page, "pods-light");
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await page.goto(`${BASE}/ns/${NS}/pods/${pod}/shell`);
  await waitTerm(page, PROMPT);
  const termBg = () => page.evaluate(() => getComputedStyle(document.querySelector(".xterm-viewport")).backgroundColor);
  expect(await termBg()).toBe("rgb(251, 251, 249)");
  await page.locator(".header").click({ position: { x: 2, y: 2 } });
  await command(page, "theme dark");
  await expect.poll(termBg).toBe("rgb(0, 0, 0)");
  await page.keyboard.press("Control+Shift+X");
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods$`));
  await command(page, "theme auto");
  expect(await page.evaluate(() => [document.documentElement.dataset.theme ?? null, localStorage.getItem("w9s.theme")])).toEqual([null, null]);
  await command(page, "theme purple");
  await expect(flash()).toContainText("usage: :theme [light|dark|auto]");
});

test("no console errors and no CSP violations", async () => {
  await expectClean(page, w);
});
