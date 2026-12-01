// Local mode (accounts, TOTP) with --feature-ai --read-only=false: the viewer does not get
// the assistant (the default allowed groups are k9w:editor and k9w:admin); the admin does,
// confirms a proposal with the step-up dialog; a conversation survives a restart of the server
// and a plain logout, and sign out everywhere deletes it.
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { expect, test } from "@playwright/test";
import { acceptNotice, ask, confirmKey, convId, fake, getJson, gotoList, idle, snapshot, ui } from "./ai-lib.mjs";
import { api, BASE, command, enroll, expectClean, kubectl, loaded, nextTotp, NS, restartServer, serverLog, signIn, signOut, title, trackCsp, watch, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const viewer = { name: env("E2E_VIEWER"), pw: env("E2E_VIEWER_PW"), secret: "", recovery: [] };
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "", recovery: [] };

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
test.afterAll(async () => {
  kubectl("-n", NS, "scale", "deploy/scaler", "--replicas=1");
  await page?.close();
});

const replicas = () => getJson("-n", NS, "get", "deploy", "scaler").spec.replicas;

/** Signs in with a TOTP code (the account is enrolled already). */
async function signInTotp(u) {
  await signIn(page, u);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.fill("#totp-code", await nextTotp(u.secret));
  await expect(title(page)).toContainText("(");
}

test("viewer: no assistant (not in the allowed groups): no hint, no key, no :ai, 403 from the endpoints and the socket", async () => {
  test.setTimeout(120_000);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await signIn(page, viewer);
  await enroll(page, viewer);
  await expect(title(page)).toContainText(`(${NS})`);
  await gotoList(page, "pods");
  // /api/me offers the feature only to accounts allowed to use it: no hint, and the key does nothing.
  expect((await api(page, "GET", "/api/me")).body.features.ai).toBeFalsy();
  await page.keyboard.press("a");
  await expect(page.locator(".flash")).toHaveText("");
  await expect(U.dock).toHaveCount(0);
  expect(await ui(page).hints()).not.toContain("Assistant");
  await expect(page.locator(".toolbar")).not.toContainText("Assistant");
  await command(page, "ai");
  await expect(page.locator(".flash")).toContainText("unknown command: ai");
  const cfg = await api(page, "GET", "/api/ai/config");
  expect(cfg.status).toBe(403);
  expect(cfg.body.error.code).toBe("feature_disabled");
  // The socket: the server has the assistant, this account may not use it.
  const frames = await page.evaluate(
    () =>
      new Promise((resolve, reject) => {
        const ws = new WebSocket(`ws://${location.host}/ws`);
        const got = [];
        ws.onopen = () => ws.send(JSON.stringify({ op: "ai", id: "9", ai: { conv: "", model: "fake/fake-small", kind: "ask", text: "[scenario:plain] hi" } }));
        ws.onmessage = (m) => {
          const f = JSON.parse(m.data);
          if (f.id !== "9") return;
          got.push(f);
          if (f.t === "err" || f.ev === "done") (ws.close(), resolve(got));
        };
        ws.onerror = () => reject(new Error("socket error"));
      }),
  );
  expect(frames.at(-1)).toMatchObject({ t: "ai", ev: "done", end: "error", code: "forbidden" });
  expect((await fake.requests()).length).toBe(0); // nothing went to the provider
  expect(serverLog()).toMatch(new RegExp(`"user":"${viewer.name}"[^\\n]*"action":"feature_denied"[^\\n]*"outcome":"denied"`));
  await signOut(page);
});

test("admin: after a recovery-code login a confirmed proposal asks for the step-up, then scales the deployment", async () => {
  test.setTimeout(120_000);
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(title(page)).not.toHaveText("k9w");
  await signOut(page);
  await signIn(page, admin);
  await expect(page.locator(".auth-title")).toHaveText("Two-factor verification");
  await page.getByRole("button", { name: "Use a recovery code" }).click();
  await page.fill("#totp-recovery", admin.recovery[0]);
  await page.press("#totp-recovery", "Enter");
  await expect(title(page)).toContainText("(");

  await gotoList(page, "deployments", "scaler");
  expect((await api(page, "GET", "/api/me")).body.features.ai).toBe(true);
  expect(await ui(page).hints()).toContain("Assistant");
  await page.keyboard.press("a");
  await acceptNotice(page);
  await ask(page, "[scenario:scale:2] scale it");
  const card = page.locator(".ai-card");
  await expect(card).toBeVisible();
  await expect(page.locator(".ai-root")).toBeFocused();
  await xshot(page, "ai-local-card");
  await confirmKey(page);
  // No step-up in this session yet: the dialog of the existing flow asks for a code.
  const su = page.getByRole("dialog").filter({ hasText: "Verify it's you" });
  await expect(su).toBeVisible();
  expect(replicas()).toBe(1);
  await xshot(page, "ai-local-stepup");
  // Keys typed into the dialog are its own: they do not reach the assistant. Six digits submit by themselves.
  await page.fill("#stepup-code", await nextTotp(admin.secret));
  await expect(card.locator(".ai-card-state")).toHaveText("done");
  await idle(page);
  expect(replicas()).toBe(2);
  await expect(U.md.last()).toContainText("The result I was given: The person confirmed. The action was carried out");
  const log = serverLog();
  expect(log).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"scale"[^\\n]*"name":"scaler","outcome":"denied"`)); // stepup_required, before the code
  expect(log).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"scale"[^\\n]*"name":"scaler","outcome":"success","detail":"via=ai proposal=[0-9a-f]{12}"`));
  expect(log).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"ai_proposal"[^\\n]*"outcome":"success"`));
  expect(log).toMatch(new RegExp(`"user":"${admin.name}"[^\\n]*"action":"ai_turn"`));
  kubectl("-n", NS, "scale", "deploy/scaler", "--replicas=1");
});

test("a restart between two questions: the new process continues the conversation, stored encrypted", async () => {
  test.setTimeout(120_000);
  await gotoList(page, "pods", "crashy");
  await page.keyboard.press("a");
  await expect(U.input).toBeFocused();
  await ask(page, "[scenario:plain:before the restart] first question");
  await idle(page);
  await expect(U.md.last()).toContainText("Plain answer: before the restart.");
  const id = await convId(page);
  expect(id).toMatch(/^[0-9a-f]{32}$/);
  const rev = (await snapshot(page)).rev;
  expect(rev).toBeTruthy();

  restartServer(); // SIGTERM, as in a rollout, then a new process on the same data
  expect(serverLog()).toContain("restart.sh: server restarted");
  // The conversation is in conversations/ next to the users file, sealed: no word of it in clear.
  const dir = join(dirname(env("E2E_USERS_FILE")), "conversations");
  const shards = readdirSync(dir).filter((f) => /^conv-\d+\.json$/.test(f));
  expect(shards.length).toBeGreaterThan(0);
  const stored = shards.map((f) => readFileSync(join(dir, f), "utf8")).join("\n");
  expect(stored).toContain(id);
  for (const clear of ["before the restart", "first question", "Plain answer"]) expect(stored).not.toContain(clear);

  // A new page load (a new socket to the new process) restores the conversation.
  await page.reload();
  await loaded(page);
  await page.keyboard.press("a");
  await expect(U.dock).toBeVisible();
  await expect(page.locator(".ai-user").first()).toContainText("first question");
  await expect(U.md.last()).toContainText("Plain answer: before the restart.");
  // The next question continues it: same id, and the model gets the turn from before the restart.
  await fake.reset();
  await ask(page, "[scenario:plain:after the restart] second question");
  await idle(page);
  await expect(U.md.last()).toContainText("Plain answer: after the restart.");
  expect(await convId(page)).toBe(id);
  const s = await snapshot(page);
  expect(s.rev).toBeTruthy();
  expect(s.rev).not.toBe(rev);
  const users = s.items.filter((i) => i.kind === "user").map((i) => i.text);
  expect(users).toHaveLength(2);
  expect(users[0]).toContain("first question");
  expect(users[1]).toContain("second question");
  const sent = JSON.stringify((await fake.requests()).at(-1).body.messages);
  expect(sent).toContain("first question");
  expect(sent).toContain("Plain answer: before the restart.");
  await page.keyboard.press("Escape");
  await page.keyboard.press("Control+c");
  await expect(U.dock).toHaveCount(0);
});

test("a plain logout keeps the conversations; sign out everywhere deletes them", async () => {
  test.setTimeout(120_000);
  const old = await convId(page);
  expect(old).toMatch(/^[0-9a-f]{32}$/);
  await signOut(page);
  expect(await convId(page)).toBeNull(); // the browser forgot it with the session
  await signInTotp(admin);
  await gotoList(page, "pods", "crashy");
  // Kept on the server: the next sign-in finds it in the history.
  expect((await api(page, "GET", `/api/ai/conversations/${old}`)).status).toBe(200);
  expect((await api(page, "GET", "/api/ai/conversations")).body.conversations.map((c) => c.id)).toContain(old);
  await command(page, "logout-all");
  await expect(page.locator("#login-user")).toBeVisible();
  await signInTotp(admin);
  await gotoList(page, "pods", "crashy");
  expect((await api(page, "GET", `/api/ai/conversations/${old}`)).status).toBe(404);
  expect((await api(page, "GET", "/api/ai/conversations")).body.conversations).toEqual([]);
  await page.keyboard.press("a");
  await expect(U.input).toBeFocused(); // the input takes the focus at once
  await expect(page.locator(".ai-user")).toHaveCount(0);
  // One conversation of one account is not readable with another account's session.
  await ask(page, "[scenario:plain] mine");
  await idle(page);
  const mine = await convId(page);
  await page.keyboard.press("Escape"); // out of the input
  await page.keyboard.press("Control+c"); // closes the panel; : is the app's key again
  await expect(U.dock).toHaveCount(0);
  await signOut(page);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await signInTotp(viewer);
  // An account that may not use the assistant gets 403 from every conversation route, so it
  // cannot even learn whether another account's conversation exists.
  for (const path of [`/api/ai/conversations/${mine}`, "/api/ai/conversations", "/api/ai/config"]) {
    const r = await api(page, "GET", path);
    expect(r.status, path).toBe(403);
    expect(r.body.error.code, path).toBe("feature_disabled");
  }
  await signOut(page);
});

test("no console errors and no CSP violations", async () => {
  // The restart test stops the server on purpose: the page's reconnect meanwhile is refused.
  await expectClean(page, w, [/Failed to load resource: the server responded with a status of (401|403|404)/, /Failed to load resource: net::ERR_CONNECTION_REFUSED/]);
});
