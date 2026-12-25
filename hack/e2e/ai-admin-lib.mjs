// What the specs of the AI section of the admin console share: accounts, sign-in, the section
// and the assistant (local-ai-admin.spec.mjs, local-ai-console.spec.mjs).
import { execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { expect } from "@playwright/test";
import { acceptNotice, ask, fake, gotoList, idle } from "./ai-lib.mjs";
import { api, BASE, choose, enroll, nextTotp, NS, serverLog, signIn, title, trackCsp, watch } from "./lib.mjs";

export const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
export const USERS = env("E2E_USERS_FILE");
export const FAKE = env("E2E_FAKE_LLM");
export const KEY = "sk-e2e-shared-KEY-8f3a91c27b"; // the shared key of provider web1
export const UKEY = "sk-e2e-personal-KEY-5d20e7aa41"; // the personal key of the first editor
export const SECRETS = [KEY, UKEY];

// The accounts are made in beforeAll (this file is also loaded to list its tests).
export function addUser(u, groups) {
  u.pw = `e2e-${randomBytes(12).toString("hex")}`;
  u.secret = "";
  u.recovery = [];
  execFileSync(env("E2E_BIN"), ["user", "add", u.name, ...groups.flatMap((g) => ["--group", g]), "--password", "--users-file", USERS], { input: u.pw + String.fromCharCode(10), stdio: ["pipe", "pipe", "pipe"] });
}
export const delUser = (name) => execFileSync(env("E2E_BIN"), ["user", "delete", name, "--password", "--users-file", USERS], { stdio: ["ignore", "pipe", "pipe"] });

export const adm = { u: { name: "e2e-ai-adm" }, groups: ["k9w:super-admin"] };
export const ed1 = { u: { name: "e2e-ai-ed1" }, groups: ["k9w:editor", "k9w:viewer"] };
export const ed2 = { u: { name: "e2e-ai-ed2" }, groups: ["k9w:editor", "k9w:viewer"] };
export const lim = { u: { name: "e2e-ai-lim" }, groups: ["k9w:editor", "k9w:viewer"] };
export const view = { u: { name: "e2e-ai-view" }, groups: ["k9w:viewer"] };
// An editor in no group that the cluster gives rights to (the fixtures bind only k9w:viewer and k9w:admin): the
// assistant may be used, but nothing in the cluster may be read.
export const norbac = { u: { name: "e2e-ai-norbac" }, groups: ["k9w:editor"] };
export const all = [adm, ed1, ed2, lim, view, norbac];

// The server lets one administrator start 20 connection checks (model lists, model checks, metrics
// tests) a minute. This file makes more than that, so on a fast run a later test would get 429:
// each test starts only when the last minute left room for its own checks.
export const PROBE_LIMIT = 20; // aiProbeLimitPerMinute in internal/app/aiapi.go
export const PROBE_WINDOW = 62_000; // the minute, and a margin for the server seeing a request later
export const PROBES_PER_TEST = 8; // more than any one test makes
export const PROBE_ROUTE = /\/api\/admin\/ai\/(models|check-draft|metrics\/check|providers\/[^/]+\/check)$/;
export const probes = []; // when the admin's page asked, oldest first

export async function probeRoom() {
  const over = probes.length - (PROBE_LIMIT - PROBES_PER_TEST);
  if (over <= 0) return;
  const wait = probes[over - 1] + PROBE_WINDOW - Date.now();
  if (wait > 0) await new Promise((r) => setTimeout(r, wait));
}
/** The accounts and the pages of a spec file; call it once, at the top. */
export function hooks(test) {
  test.beforeEach(probeRoom);

  test.beforeAll(async ({ browser }) => {
    await fake.reset();
    for (const s of all) {
      try {
        delUser(s.u.name);
      } catch {
        // not there yet
      }
      addUser(s.u, s.groups);
      const ctx = await browser.newContext({ viewport: { width: 1400, height: 820 } });
      s.page = await ctx.newPage();
      s.w = watch(s.page);
      await trackCsp(s.page);
    }
    adm.page.on("request", (r) => {
      if (r.method() === "POST" && PROBE_ROUTE.test(new URL(r.url()).pathname)) probes.push(Date.now());
    });
  });
  test.afterAll(async () => {
    // The server limits sign-in attempts per address (20 at once, one more every 3 s). This file used
    // most of them, and local-ai.spec.mjs signs in next: let the allowance come back.
    await new Promise((r) => setTimeout(r, 40_000));
    for (const s of all) await s.page?.context().close();
    for (const s of all) {
      try {
        delUser(s.u.name);
      } catch {
        // already gone
      }
    }
  });
}

/** First sign-in enrols the account (the session stays); later ones use a recovery code. */
export async function login(s) {
  const { page, u } = s;
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await signIn(page, u);
  if (!u.secret) await enroll(page, u);
  else {
    await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
    await page.getByRole("button", { name: "Use a recovery code" }).click();
    await page.fill("#totp-recovery", u.recovery.shift());
    await page.press("#totp-recovery", "Enter");
  }
  await expect(title(page)).toContainText("(");
}

/** Waits for `done`; answers the step-up dialog if the server asks for a code first. */
export async function settle(s, done) {
  const code = s.page.locator("#stepup-code");
  await code.or(done).first().waitFor({ timeout: 20_000 });
  if (await code.isVisible()) {
    await code.fill(await nextTotp(s.u.secret));
    await expect(code).toHaveCount(0);
  }
  await expect(done).toBeVisible();
}

// ---- the AI section ----

export const aiPage = async (s) => {
  await s.page.goto(`${BASE}/ns/_/admin/ai`);
  await expect(s.page.locator("#aiadmin-list")).toBeVisible();
  await expect(s.page.locator(".aia-status .set-src")).toBeVisible();
};
export const prov = (s, id) => s.page.locator(`.aia-prov[data-provider="${id}"]`);
export const provIds = (s) => s.page.locator(".aia-prov .aia-id").evaluateAll((els) => els.map((e) => e.value));
export const savedState = (s) => s.page.locator('.aia-save-state[data-state="saved"]');
export const apiView = async (s) => (await api(s.page, "GET", "/api/admin/ai")).body;

export async function addProvider(s, p) {
  const n = await s.page.locator(".aia-prov").count();
  await s.page.locator(".aia-add-provider").click();
  const el = s.page.locator(".aia-prov").nth(n);
  await el.locator(".aia-id").fill(p.id);
  await el.locator(".aia-label").fill(p.label);
  await choose(el.locator(".aia-type"), p.addType ?? p.type);
  if (p.baseURL) await el.locator(".aia-url").fill(p.baseURL);
  if (p.http) await el.locator("label.aia-flag", { hasText: "allow http" }).locator("input").check();
  // The model goes in through the add row: it is checked against the provider, then added.
  await addModel(el, p.model, p.modelLabel);
  if (p.addType) await choose(el.locator(".aia-type"), p.type);
}

/** Types a model in the add row of provider `el` and presses "check & add"; waits for its row. */
export async function addModel(el, id, label) {
  const showBtn = el.locator(".aia-show-add-model");
  if (await showBtn.isVisible()) await showBtn.click();
  const add = el.locator(".aia-addmrow");
  await add.locator(".aia-mid").fill(id);
  if (label !== undefined) await add.locator(".aia-mlabel").fill(label);
  await add.locator(".aia-add-model").click();
  await expect(el.locator(`.aia-mrow[data-model="${id}"]`)).toBeVisible();
}

export async function save(s) {
  await s.page.locator(".aia-save").click();
  await settle(s, savedState(s));
}

export async function setSharedKey(s, id, key) {
  const card = prov(s, id);
  const editBtn = card.locator(".aia-key-edit");
  const replacing = await editBtn.isVisible();
  if (replacing) await editBtn.click();
  const input = card.locator(".aia-key-input");
  await input.fill(key);
  if (replacing) {
    await expect(card.locator(".aia-key-set")).toBeDisabled();
    await card.locator(".aia-key-test").click();
    await expect(card.locator('.aia-key-test-state[data-state="ok"]')).toBeVisible();
    await expect(card.locator(".aia-key-set")).toBeEnabled();
  }
  await card.locator(".aia-key-set").click();
  // The result is a toast (the flash box in the status line), not a line in the card.
  await settle(s, s.page.locator(".flash-ok", { hasText: `key of ${id} saved` }));
  await expect(card.locator(".aia-key-masked")).toBeVisible();
  await expect(card.locator(".aia-key-input")).toHaveCount(0);
}

export const mrow = (s, id, model) => prov(s, id).locator(`.aia-mrow[data-model="${model}"]`);
export const checkLine = (s, id, model) => mrow(s, id, model).locator(".aia-check");
export async function checkModel(s, id, model) {
  await mrow(s, id, model).locator(".aia-check-btn").click();
  await expect(checkLine(s, id, model)).not.toHaveText(/^$|checking/);
  return checkLine(s, id, model).innerText();
}

// ---- the assistant ----

export async function openAssistant(s) {
  await gotoList(s.page, "pods");
  await s.page.keyboard.press("a");
  await acceptNotice(s.page);
}
export const modelItem = (s, label) => s.page.locator(".ai-model-item", { hasText: label });
export async function pickModel(s, label) {
  await s.page.locator(".ai-model").click();
  await expect(modelItem(s, label)).toBeVisible();
  await modelItem(s, label).click();
  await expect(s.page.locator(".ai-models")).toHaveCount(0);
  await expect(s.page.locator(".ai-status")).toContainText(label);
}
/** Sends a plain question and waits for the answer. */
export async function say(s, text = "who are you") {
  await ask(s.page, `[scenario:plain:${text}]`);
  await idle(s.page);
}

/** Nothing the page, the answers, the server log or the stored file shows may contain a key. */
export async function noLeak(s, secrets = SECRETS) {
  const dom = await s.page.content();
  const fields = await s.page.evaluate(() => [...document.querySelectorAll("input")].map((i) => i.value).join("\n"));
  const stored = await s.page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }));
  const aiFile = readFileSync(join(dirname(USERS), "ai.json"), "utf8");
  const log = serverLog();
  for (const k of secrets) {
    expect(dom, "page DOM").not.toContain(k);
    expect(fields, "input values").not.toContain(k);
    expect(stored, "browser storage").not.toContain(k);
    expect(s.w.received.join("\n"), "network answers").not.toContain(k);
    expect(s.w.requests.join("\n"), "request lines").not.toContain(k);
    expect(aiFile, "ai.json").not.toContain(k);
    expect(log, "server output").not.toContain(k);
  }
}
