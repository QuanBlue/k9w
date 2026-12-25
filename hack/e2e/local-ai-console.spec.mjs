// Local mode with --feature-ai and no --ai-config: an administrator sets the assistant up in the
// console. Providers, models, the shared and the personal keys, limits, and what people see while
// there is no provider, against the real server and the scripted model provider (fake-llm.mjs).
// The tests build on each other, so this file runs serially.
import { expect, test } from "@playwright/test";
import { FAKE, KEY, SECRETS, UKEY, addModel, addProvider, adm, aiPage, apiView, checkLine, checkModel, ed1, ed2, hooks, lim, login, modelItem, noLeak, openAssistant, pickModel, prov, provIds, save, say, setSharedKey, settle } from "./ai-admin-lib.mjs";
import { acceptNotice, ask, fake, gotoList, idle, ui } from "./ai-lib.mjs";
import { api, choose, command, expectClean, serverLog, xshot } from "./lib.mjs";

test.describe.configure({ mode: "serial" });
hooks(test);

test("a: with no provider the page is empty and editable; the admin adds two, and a model works without a restart", async () => {
  test.setTimeout(240_000);
  const { page } = adm;
  await login(adm);
  await aiPage(adm);
  expect(await provIds(adm)).toEqual([]);
  expect((await apiView(adm)).config.providers).toEqual([]);
  await expect(page.locator(".aia-add-provider")).toBeEnabled();
  await addProvider(adm, { id: "fake", label: "Fake", type: "openai", baseURL: `${FAKE}/v1`, http: true, model: "fake-small", modelLabel: "Fake Small" });
  await addProvider(adm, { id: "web1", label: "Web One", type: "openai", baseURL: `${FAKE}/v1`, http: true, model: "web-model", modelLabel: "Web Model" });
  await expect(page.locator(".aia-save-state")).toContainText("change");
  await save(adm);
  await expect(page.locator(".aia-status .set-src")).toHaveText("console");
  await expect(page.locator(".aia-reset")).toHaveCount(0);
  expect(await provIds(adm)).toEqual(["fake", "web1"]);
  await expect(prov(adm, "web1").locator(".aia-keystate")).toContainText("none");
  // The layout: labelled fields, a problem on its own line under its field; the toolbar is gone, a dim hint points at ?.
  await expect(page.getByRole("toolbar", { name: "AI actions" })).toHaveCount(0);
  await expect(page.getByRole("toolbar", { name: "Save actions" }).getByRole("button")).toHaveText(["<s> Save", "<d> Discard"]);
  await expect(page.locator(".set-keyhint")).toHaveCount(0);
  const p1 = page.locator(".aia-prov").nth(1);
  await p1.locator(".aia-id").fill("Bad Id");
  await expect(p1.locator(".aia-f-id .aia-prob")).toBeVisible();
  await page.screenshot({ path: `${process.env.E2E_SHOTS ?? "/tmp"}/i-k9w-admin-ai.png` });
  await p1.locator(".aia-id").fill("web1");
  await expect(page.locator(".aia-save-state")).toHaveText("no changes");
  // A click on a button in the page does not take the focus from the list: its keys keep working.
  await page.locator("#aiadmin-list").focus();
  await page.locator(".aia-prov").nth(0).locator(".aia-check-btn").first().click();
  await expect(page.locator("#aiadmin-list")).toBeFocused();
  const v1 = await apiView(adm);
  expect(v1.source).toBe("web");
  expect(v1.config.providers.map((p) => p.id)).toEqual(["fake", "web1"]);
  expect(v1.config.providers[1]).toMatchObject({ type: "openai", allowInsecure: true, redact: true, allowUserKeys: false });
  expect(serverLog()).toMatch(/"user":"e2e-ai-adm"[^\n]*"action":"ai_config_change"[^\n]*"outcome":"success"/);

  // The assistant (no restart in between): the new model is in the picker and answers.
  await openAssistant(adm);
  await pickModel(adm, "Web Model");
  await say(adm, "first question");
  await expect(ui(page).md.last()).toContainText("Plain answer: first question");
  const last = await fake.last();
  expect(last.model).toBe("web-model");
  expect(last.authorization).toBe(""); // no key set yet: an openai provider may go without
});

test("b: the shared key is set and never shown again; check says ok, and a rejected key fails test and keeps the old key", async () => {
  test.setTimeout(240_000);
  const { page } = adm;
  await aiPage(adm);
  await setSharedKey(adm, "web1", KEY);
  await expect(prov(adm, "web1").locator(".aia-keystate")).toContainText("web");
  await expect(prov(adm, "web1").locator(".aia-key-masked")).toBeVisible();
  await expect(prov(adm, "web1").locator(".aia-key-edit")).toBeVisible();
  await expect(prov(adm, "web1").locator(".aia-key-input")).toHaveCount(0);
  expect((await apiView(adm)).keys.web1).toBe("web");
  await noLeak(adm);
  expect(serverLog()).toMatch(/"user":"e2e-ai-adm"[^\n]*"action":"ai_key_set"[^\n]*"name":"web1"[^\n]*scope=shared/);

  // The key goes to the provider, as the bearer token.
  expect(await checkModel(adm, "web1", "web-model")).toMatch(/^ok, \d+ ms$/);
  expect((await fake.last()).authorization).toBe(`Bearer ${KEY}`);
  await expect(checkLine(adm, "web1", "web-model")).toHaveClass(/aia-check-ok/);

  // Editing and testing a rejected key refuses to save and preserves the old key.
  const card = prov(adm, "web1");
  await card.locator(".aia-key-edit").click();
  await card.locator(".aia-key-input").fill("sk-rejected");
  await expect(card.locator(".aia-key-set")).toBeDisabled();
  await card.locator(".aia-key-test").click();
  const testState = card.locator('.aia-key-test-state[data-state="err"]');
  await expect(testState).toBeVisible();
  await expect(testState).not.toContainText("sk-rejected");
  await expect(card.locator(".aia-key-set")).toBeDisabled();
  await xshot(page, "ai-admin-check-failed");
  await card.locator(".aia-key-cancel").click();
  await expect(card.locator(".aia-key-masked")).toBeVisible();
  expect(await checkModel(adm, "web1", "web-model")).toMatch(/^ok, \d+ ms$/);
  expect((await fake.last()).authorization).toBe(`Bearer ${KEY}`);
  await noLeak(adm, [...SECRETS, "sk-rejected"]);
  // No page shows it either: a fresh load of the section.
  await aiPage(adm);
  await noLeak(adm);
});

test("c: personal keys: an editor sets one in :aikeys and the model says own key; the provider gets that key for that person only; deleting it goes back to shared", async () => {
  test.setTimeout(300_000);
  const { page } = adm;
  await aiPage(adm);
  await prov(adm, "web1").locator("label.aia-flag", { hasText: "personal keys" }).locator("input").check();
  await save(adm);
  expect((await apiView(adm)).config.providers[1].allowUserKeys).toBe(true);

  await login(ed1);
  const p1 = ed1.page;
  await command(p1, "aikeys");
  const dlg = p1.getByRole("dialog");
  await expect(dlg).toContainText("My API keys");
  const row = dlg.locator('.aikeys-row[data-provider="web1"]');
  await expect(row).toContainText("no key of yours: the shared key is used");
  await expect(dlg.locator('.aikeys-row[data-provider="fake"] .aikeys-input')).toHaveCount(0); // that provider takes no personal key
  await row.locator(".aikeys-input").fill(UKEY);
  await p1.keyboard.press("Enter");
  await settle(ed1, row.locator(".aikeys-state", { hasText: "your key is set and used" }));
  await expect(row.locator(".aikeys-masked")).toBeVisible();
  await expect(row.locator(".aikeys-edit")).toBeVisible();
  await expect(row.locator(".aikeys-input")).toHaveCount(0);
  await expect(p1.locator(".flash-ok")).toContainText("key saved");
  await xshot(p1, "ai-keys-dialog");
  await noLeak(ed1, [UKEY]);
  await p1.keyboard.press("Escape");
  await expect(p1.getByRole("dialog")).toHaveCount(0);

  // The model list says which key is used; the provider receives it for this person.
  await openAssistant(ed1);
  await p1.locator(".ai-model").click();
  await expect(modelItem(ed1, "Web Model")).toContainText("own key");
  await expect(modelItem(ed1, "Fake Small")).not.toContainText("own key");
  await expect(p1.locator(".ai-models .dialog-foot")).toContainText("my API keys");
  await xshot(p1, "ai-model-picker-own");
  await modelItem(ed1, "Web Model").click();
  await say(ed1, "mine");
  expect((await fake.last()).authorization).toBe(`Bearer ${UKEY}`);
  await noLeak(ed1, [UKEY]);

  // Another person's turn on the same model uses the shared key.
  await login(ed2);
  await openAssistant(ed2);
  await ed2.page.locator(".ai-model").click();
  await expect(modelItem(ed2, "Web Model")).toContainText("shared key");
  await modelItem(ed2, "Web Model").click();
  await say(ed2, "theirs");
  expect((await fake.last()).authorization).toBe(`Bearer ${KEY}`);

  // The admin sees how many personal keys there are, and nothing of them.
  await aiPage(adm);
  await expect(prov(adm, "web1").locator(".aia-keyline")).toContainText("1 personal key");
  expect((await apiView(adm)).userKeys).toEqual({ web1: 1 });
  await noLeak(adm);

  // Delete it: the model is shared again, and so is the next turn.
  await p1.keyboard.press("Escape"); // out of the input
  await p1.keyboard.press("Control+c"); // closes the panel; : is the app's key again
  await expect(ui(p1).dock).toHaveCount(0);
  await command(p1, "aikeys");
  const row1 = p1.getByRole("dialog").locator('.aikeys-row[data-provider="web1"]');
  await expect(row1).toContainText("your key is set and used");
  await row1.locator(".aikeys-delete").click();
  await settle(ed1, row1.locator(".aikeys-state", { hasText: "the shared key is used" }));
  await p1.keyboard.press("Escape");
  await expect(p1.getByRole("dialog")).toHaveCount(0);
  await openAssistant(ed1);
  await p1.locator(".ai-model").click();
  await expect(modelItem(ed1, "Web Model")).toContainText("shared key");
  await modelItem(ed1, "Web Model").click();
  await say(ed1, "again");
  expect((await fake.last()).authorization).toBe(`Bearer ${KEY}`);
  expect((await apiView(adm)).userKeys).toEqual({});
  expect(serverLog()).toMatch(/"user":"e2e-ai-ed1"[^\n]*"action":"ai_key_set"[^\n]*scope=user/);
  expect(serverLog()).toMatch(/"user":"e2e-ai-ed1"[^\n]*"action":"ai_key_delete"[^\n]*scope=user/);
  await noLeak(ed1);
});

test("d: limits: a per-user limit of one request per minute refuses the second turn; the usage table shows the tokens", async () => {
  test.setTimeout(300_000);
  const { page } = adm;
  await aiPage(adm);
  // A user row and a group row.
  await page.locator("#aia-add-user").fill(lim.u.name);
  await page.getByRole("button", { name: "<Add user limit>" }).click();
  const urow = page.locator(`.aia-lrow[data-name="${lim.u.name}"]`);
  await expect(urow).toBeVisible();
  await urow.locator(".aia-num").first().fill("1");
  await choose(page.locator("#aia-add-group"), "k9w:viewer");
  await page.getByRole("button", { name: "<Add group limit>" }).click();
  const grow = page.locator('.aia-lrow[data-name="k9w:viewer"]');
  await grow.locator(".aia-num").nth(1).fill("200000");
  await expect(urow.locator(".aia-lim-text").first()).toHaveText("1");
  await save(adm);
  const v = await apiView(adm);
  expect(v.config.userLimits[lim.u.name]).toEqual({ requestsPerMinute: 1, tokensPerDay: 0 });
  expect(v.config.groupLimits["k9w:viewer"]).toEqual({ requestsPerMinute: 0, tokensPerDay: 200000 });

  await login(lim);
  await openAssistant(lim);
  await pickModel(lim, "Web Model");
  await say(lim, "one");
  await expect(ui(lim.page).md.last()).toContainText("Plain answer: one");
  const before = (await fake.requests()).length;
  await ask(lim.page, "[scenario:plain:two]");
  await expect(lim.page.locator(".ai-note").last()).toContainText("The limit of 1 requests per minute is reached");
  await idle(lim.page);
  expect((await fake.requests()).length).toBe(before); // refused before it reached the provider
  await xshot(lim.page, "ai-limit-refused");

  // The usage table: tokens of the one turn that ran (1000 in, 50 out).
  await aiPage(adm);
  const urowU = page.locator(".aia-usage tbody tr", { hasText: lim.u.name });
  await expect(urowU.locator("td").nth(1)).toHaveText("1");
  await expect(urowU.locator("td").nth(2)).toHaveText("1,050");
  await expect(urowU.locator("td").nth(3)).toHaveText("0");
  const ed1row = page.locator(".aia-usage tbody tr", { hasText: ed1.u.name });
  await expect(ed1row.locator("td").nth(3)).toHaveText("1,050"); // the turn made with the personal key
  await expect(page.locator(".aia-usage-note")).toContainText("kept in ai-usage.json"); // local mode
  // Screenshots of the page as the admin sees it: providers, limits, usage.
  await page.locator(".aia-prov").first().scrollIntoViewIfNeeded();
  await xshot(page, "ai-admin-providers");
  await page.locator(".aia-limits").scrollIntoViewIfNeeded();
  await xshot(page, "ai-admin-limits");
  await page.locator(".aia-usage-sec").scrollIntoViewIfNeeded();
  await xshot(page, "ai-admin-usage");
});

test("f: a provider of type anthropic without a key: its models are greyed out with the reason, a turn is refused (no_key), and check says to set a key", async () => {
  test.setTimeout(240_000);
  const { page } = adm;
  await aiPage(adm);
  // An anthropic model cannot be checked here (the fake speaks Chat Completions): it is added while the type is
  // OpenAI compatible, then the type is switched.
  await addProvider(adm, { id: "claude", label: "Claude", type: "anthropic", addType: "openai-compatible", baseURL: `${FAKE}/v1`, http: true, model: "claude-x", modelLabel: "Claude X" });
  await save(adm);
  await expect(prov(adm, "claude").locator(".aia-keystate")).toContainText("none");
  expect(await checkModel(adm, "claude", "claude-x")).toBe("failed: no shared key: set one first");
  await xshot(page, "ai-admin-nokey");

  await openAssistant(ed2);
  await ed2.page.locator(".ai-model").click();
  const item = modelItem(ed2, "Claude X");
  await expect(item).toHaveClass(/ai-model-off/);
  await expect(item).toHaveAttribute("aria-disabled", "true");
  await expect(item).toContainText("no API key");
  await xshot(ed2.page, "ai-model-picker-nokey");
  await item.click({ force: true }); // cannot be picked: the list stays open
  await expect(ed2.page.locator(".ai-models")).toBeVisible();
  const info = (await api(ed2.page, "GET", "/api/ai/config")).body;
  expect(info.models.find((m) => m.ref === "claude/claude-x")).toMatchObject({ unavailable: true });
  expect(info.models.find((m) => m.ref === "web1/web-model")).toMatchObject({ key: "shared" });
  // Straight to the server: the turn ends with no_key and nothing reaches a provider.
  const before = (await fake.requests()).length;
  const frames = await ed2.page.evaluate(
    () =>
      new Promise((resolve, reject) => {
        const ws = new WebSocket(`ws://${location.host}/ws`);
        const got = [];
        ws.onopen = () => ws.send(JSON.stringify({ op: "ai", id: "7", ai: { conv: "", model: "claude/claude-x", kind: "ask", text: "[scenario:plain] hi" } }));
        ws.onmessage = (m) => {
          const f = JSON.parse(m.data);
          if (f.id !== "7") return;
          got.push(f);
          if (f.t === "err" || f.ev === "done") (ws.close(), resolve(got));
        };
        ws.onerror = () => reject(new Error("socket error"));
      }),
  );
  expect(frames.at(-1)).toMatchObject({ t: "ai", ev: "done", end: "error", code: "no_key" });
  expect(frames.at(-1).note).toMatch(/needs an API key/);
  expect((await fake.requests()).length).toBe(before);
});

test("g: an OpenAI compatible provider: the models load by themselves from the base URL (no key), a combobox picks one, the key is typed for the listing only, and the model answers", async () => {
  test.setTimeout(240_000);
  const { page } = adm;
  const LIST_KEY = "sk-e2e-list-key";
  await aiPage(adm);
  await fake.reset();

  // 1. No key: the list is asked for 600 ms after the base URL stops changing.
  const n = await page.locator(".aia-prov").count();
  await page.locator(".aia-add-provider").click();
  const el = page.locator(".aia-prov").nth(n);
  await el.locator(".aia-id").fill("compat1");
  await el.locator(".aia-label").fill("Compat One");
  await choose(el.locator(".aia-type"), "openai-compatible");
  await expect(el.locator(".aia-models-state")).toContainText("enter the base URL");
  await el.locator("label.aia-flag", { hasText: "allow http" }).locator("input").check();
  await el.locator(".aia-url").fill(`${FAKE}/v1`);
  await expect(el.locator(".aia-models-state")).toHaveText("3 models", { timeout: 10_000 });
  const asked = await fake.models();
  expect(asked).toEqual([{ path: "/v1/models", authorization: "" }]); // once, with no key

  // 2. The model id of the add row is a combobox: it lists, filters, and takes free text.
  const add = el.locator(".aia-addmrow");
  const mid = add.locator(".aia-mid");
  await mid.click();
  const opts = el.locator(".aia-combo-opt");
  await expect(opts).toHaveText(["fake-alpha", "fake-beta", "fake-gamma"]);
  await page.screenshot({ path: "/tmp/ai-compat.png" });
  await mid.fill("bet");
  await expect(opts).toHaveText(["fake-beta"]);
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter");
  await expect(mid).toHaveValue("fake-beta");
  await expect(el.locator(".aia-combo-list")).toHaveCount(0);
  await expect(page.locator("#aiadmin-list")).not.toBeFocused(); // Enter picked; it did not leave the field
  await mid.fill("a-model-the-server-does-not-list");
  await expect(el.locator(".aia-combo-opt")).toHaveCount(0);
  await mid.fill("fake-beta");
  await add.locator(".aia-add-model").click();
  await expect(el.locator('.aia-mrow[data-model="fake-beta"]')).toBeVisible();
  await expect(add).toHaveCount(0);
  await expect(el.locator(".aia-show-add-model")).toBeVisible();
  await save(adm);
  const v = await apiView(adm);
  expect(v.config.providers.find((p) => p.id === "compat1")).toMatchObject({ type: "openai-compatible", baseURL: `${FAKE}/v1`, allowInsecure: true, models: [{ id: "fake-beta" }] });

  // 3. The button asks again.
  await el.locator(".aia-load-models").click();
  await expect(el.locator(".aia-models-state")).toHaveText("3 models");
  expect((await fake.models()).length).toBe(2);

  // 4. The model answers: the request is the plain Chat Completions one.
  await openAssistant(adm);
  await pickModel(adm, "fake-beta");
  await say(adm, "compat question");
  await expect(ui(page).md.last()).toContainText("Plain answer: compat question");
  expect((await fake.last()).model).toBe("fake-beta");
  const body = (await fake.requests()).at(-1).body;
  expect(body).not.toHaveProperty("max_completion_tokens");
  expect(body).not.toHaveProperty("reasoning_effort");

  // 5. A server that wants a key: refused until the key is typed (not saved), then it loads.
  await aiPage(adm);
  const m = await page.locator(".aia-prov").count();
  await page.locator(".aia-add-provider").click();
  const el2 = page.locator(".aia-prov").nth(m);
  await el2.locator(".aia-id").fill("compat2");
  await choose(el2.locator(".aia-type"), "openai-compatible");
  await el2.locator("label.aia-flag", { hasText: "allow http" }).locator("input").check();
  await el2.locator(".aia-url").fill(`${FAKE}/locked/v1`);
  await expect(el2.locator(".aia-models-state")).toContainText("the key was refused", { timeout: 10_000 });
  await el2.locator(".aia-key-input").fill(LIST_KEY);
  await expect(el2.locator(".aia-models-state")).toHaveText("3 models", { timeout: 10_000 });
  expect((await fake.models()).at(-1)).toEqual({ path: "/locked/v1/models", authorization: `Bearer ${LIST_KEY}` });
  await el2.locator(".aia-add-all").click();
  await expect(el2.locator(".aia-mrow .aia-mid")).toHaveCount(3);
  expect(await el2.locator(".aia-mrow .aia-mid").evaluateAll((els) => els.map((e) => e.value))).toEqual(["fake-alpha", "fake-beta", "fake-gamma"]);
  // The typed key was for the listing only: nothing was saved, and it is gone from the page after a discard.
  expect((await apiView(adm)).config.providers.map((p) => p.id)).not.toContain("compat2");
  await page.locator(".aia-discard").click();
  await expect(page.locator(".aia-prov")).toHaveCount(m);
  await noLeak(adm, [LIST_KEY]);
});

test("g2: the add row: an unsaved provider loads its models; check & add adds a model only when the provider says ok, and refuses an empty, an invalid, a duplicate and a rejected one", async () => {
  test.setTimeout(240_000);
  const { page } = adm;
  await aiPage(adm);
  await fake.reset();
  const n = await page.locator(".aia-prov").count();
  await page.locator(".aia-add-provider").click();
  const el = page.locator(".aia-prov").nth(n);
  await el.locator(".aia-id").fill("compat3");
  await el.locator(".aia-label").fill("Compat Three");
  await choose(el.locator(".aia-type"), "openai-compatible");
  await el.locator("label.aia-flag", { hasText: "allow http" }).locator("input").check();
  await el.locator(".aia-url").fill(`${FAKE}/v1/`); // a trailing slash works like none
  await expect(el.locator(".aia-models-state")).toHaveText("3 models", { timeout: 10_000 });

  // A new provider has no blank row: only the add row, with the loaded list as a dropdown.
  const add = el.locator(".aia-addmrow");
  const mid = add.locator(".aia-mid");
  await expect(el.locator(".aia-mrow")).toHaveCount(0);
  await expect(add).toBeVisible();
  await expect(add.locator(".aia-add-model")).toHaveText("<Check & add>");
  await expect(add.locator(".aia-combo-caret")).toBeVisible();
  // Focusing the field opens the list by itself.
  await mid.focus();
  await expect(el.locator(".aia-combo-opt")).toHaveText(["fake-alpha", "fake-beta", "fake-gamma"]);

  // 1. Nothing typed: refused with a line under the add row, no request, nothing added.
  const reqs = async () => (await fake.requests()).length;
  await add.locator(".aia-add-model").click();
  await expect(add.locator(".aia-addmsg")).toContainText("enter the model id");
  await expect(el.locator(".aia-mrow")).toHaveCount(0);
  expect(await reqs()).toBe(0);
  // 2. An invalid id.
  await mid.fill("x".repeat(129));
  await add.locator(".aia-add-model").click();
  await expect(add.locator(".aia-addmsg")).toContainText("at most 128");
  expect(await reqs()).toBe(0);
  // 3. A model the provider rejects (404): the line says so, nothing is added.
  await mid.fill("bad-model");
  await expect(add.locator(".aia-addmsg")).toHaveCount(0); // typing clears the message
  await add.locator(".aia-add-model").click();
  await expect(add.locator(".aia-addmsg")).toContainText("check failed: not_found");
  await expect(el.locator(".aia-mrow")).toHaveCount(0);
  expect(await reqs()).toBe(1);
  expect((await fake.last()).model).toBe("bad-model");
  // 4. A model the provider accepts, with Enter in the row: added, and the add row collapses.
  await mid.fill("fake-alpha");
  await add.locator(".aia-mlabel").fill("Alpha");
  await mid.press("Enter");
  await expect(el.locator('.aia-mrow[data-model="fake-alpha"]')).toBeVisible();
  await expect(add).toHaveCount(0);
  await expect(el.locator(".aia-show-add-model")).toBeVisible();
  await expect(el.locator('.aia-mrow[data-model="fake-alpha"] .aia-mlabel')).toHaveValue("Alpha");
  expect((await fake.last()).model).toBe("fake-alpha");
  expect(await reqs()).toBe(2);
  // 5. The same id again: open the add row, refused before any request.
  await el.locator(".aia-show-add-model").click();
  await mid.fill("fake-alpha");
  await add.locator(".aia-add-model").click();
  await expect(add.locator(".aia-addmsg")).toContainText("in the list already");
  expect(await reqs()).toBe(2);
  await expect(el.locator(".aia-mrow")).toHaveCount(1);
  // 6. The check button of a model of an unsaved provider asks live (no "save first").
  await el.locator('.aia-mrow[data-model="fake-alpha"] .aia-check-btn').click();
  await expect(el.locator('.aia-mrow[data-model="fake-alpha"] .aia-check')).toHaveText(/^ok, \d+ ms$/);
  // 7. Cancel closes the add row; the m key opens it and goes to its id field.
  await add.locator(".aia-add-cancel").click();
  await expect(add).toHaveCount(0);
  await page.locator("#aiadmin-list").focus();
  await el.locator(".aia-prow").click();
  await page.locator("#aiadmin-list").focus();
  await page.keyboard.press("m");
  await expect(add).toBeVisible();
  await expect(mid).toBeFocused();
  // The picture: unsaved provider, the dropdown open in the add row, one model added.
  await mid.fill("");
  await el.scrollIntoViewIfNeeded();
  await expect(el.locator(".aia-combo-opt")).toHaveCount(3);
  await page.screenshot({ path: "/tmp/ai-addrow.png" });
  // Outside click closes the list.
  await page.locator(".aia-status").click();
  await expect(el.locator(".aia-combo-list")).toHaveCount(0);
  // Saved: one model, not a blank one.
  await save(adm);
  const v = await apiView(adm);
  expect(v.config.providers.find((p) => p.id === "compat3").models.map((m) => m.id)).toEqual(["fake-alpha"]);
  // Delete it again so the next tests start from what they expect.
  await prov(adm, "compat3").locator(".aia-del").click();
  await page.getByRole("dialog").getByRole("button", { name: "<Delete>" }).click();
  await save(adm);
  expect((await apiView(adm)).config.providers.map((p) => p.id)).not.toContain("compat3");
});

test("j: with no provider the Assistant is not offered (no button, no hint, no :ai); a panel that is open anyway says why; the first provider with a model brings the button back without a reload", async () => {
  test.setTimeout(300_000);
  const { page } = adm;
  const dock = (s) => s.page.locator(".ai-dock");
  const offered = async (s) => (await s.page.locator(".toolbar").innerText()).includes("Assistant");

  // ed2 has the panel open while a provider is there.
  await openAssistant(ed2);
  await expect(dock(ed2)).toBeVisible();
  expect(await offered(ed2)).toBe(true);

  // The admin removes every provider and saves.
  await aiPage(adm);
  while ((await page.locator(".aia-prov").count()) > 0) {
    await page.locator(".aia-prov").first().locator(".aia-del").click();
    await page.getByRole("dialog").getByRole("button", { name: "<Delete>" }).click();
  }
  await save(adm);
  expect((await apiView(adm)).config.providers).toEqual([]);
  // The server says it plainly: on, and not configured.
  const me = (await api(page, "GET", "/api/me")).body;
  expect(me.ai).toEqual({ enabled: true, configured: false });
  expect(me.features.ai).toBe(false);
  // The admin's own page followed the save with no reload: no button, no hint.
  await expect(page.locator(".toolbar")).not.toContainText("Assistant");
  expect(await offered(adm)).toBe(false);

  // A page load: no button, no hint, the key and :ai do nothing.
  await gotoList(page, "pods");
  await expect(page.locator(".toolbar")).not.toContainText("Assistant");
  expect(await offered(adm)).toBe(false);
  await page.keyboard.press("a");
  await expect(ui(page).dock).toHaveCount(0);
  await command(page, "ai");
  await expect(page.locator(".flash")).toContainText("unknown command: ai");

  // The first provider with a model: the button is there again, with no reload of the page.
  await aiPage(adm);
  await expect(page.locator(".aia-prov")).toHaveCount(0);
  await page.locator(".aia-add-provider").click();
  const el = page.locator(".aia-prov").first();
  await el.locator(".aia-id").fill("back1");
  await choose(el.locator(".aia-type"), "openai-compatible");
  await el.locator("label.aia-flag", { hasText: "allow http" }).locator("input").check();
  await el.locator(".aia-url").fill(`${FAKE}/v1`);
  await addModel(el, "fake-alpha");
  await save(adm);
  await expect(page.locator(".toolbar")).toContainText("Assistant");
  expect(await offered(adm)).toBe(true);
  expect((await api(page, "GET", "/api/me")).body.ai).toEqual({ enabled: true, configured: true });
  // The button opens it and a question is answered.
  await page.locator(".toolbar").getByRole("button", { name: /Assistant/ }).click();
  await acceptNotice(page);
  await expect(dock(adm)).toBeVisible();
  await expect(page.locator(".ai-status")).toContainText("fake-alpha");
  await say(adm, "back again");
  await expect(ui(page).md.last()).toContainText("Plain answer: back again");

  // Another account loads the page afterwards and has it.
  await gotoList(ed2.page, "pods");
  expect(await offered(ed2)).toBe(true);
});

test("k: a panel opened with no provider (a stale page) says so, with no endless loading", async () => {
  test.setTimeout(240_000);
  const { page } = adm;
  // ed2's page was loaded while the provider existed; the admin removes it; ed2 opens the panel anyway.
  await gotoList(ed2.page, "pods");
  expect(await (await ui(ed2.page).hints()).includes("Assistant")).toBe(true);
  await aiPage(adm);
  await page.locator(".aia-prov").first().locator(".aia-del").click();
  await page.getByRole("dialog").getByRole("button", { name: "<Delete>" }).click();
  await save(adm);
  await expect(page.locator(".toolbar")).not.toContainText("Assistant");
  // ed2's page was not told: the key still opens the panel.
  await ed2.page.keyboard.press("a");
  await expect(ed2.page.locator(".ai-dock")).toBeVisible();
  await expect(ed2.page.locator(".ai-dock")).toContainText("No AI provider is set up yet. An admin adds one in Admin → AI.");
  await expect(ed2.page.locator(".ai-dock")).not.toContainText("Loading");
  await xshot(ed2.page, "ai-no-provider");
  // Put one back for the tests that follow.
  await aiPage(adm);
  await page.locator(".aia-add-provider").click();
  const el = page.locator(".aia-prov").first();
  await el.locator(".aia-id").fill("back2");
  await choose(el.locator(".aia-type"), "openai-compatible");
  await el.locator("label.aia-flag", { hasText: "allow http" }).locator("input").check();
  await el.locator(".aia-url").fill(`${FAKE}/v1`);
  await addModel(el, "fake-alpha");
  await save(adm);
  await expect(page.locator(".toolbar")).toContainText("Assistant");
});

test("no console errors and no CSP violations", async () => {
  // 502: the model list of the server that wanted a key (test g) was refused, as it should be.
  // No 429: the tests wait for room under the limit of connection checks (probeRoom).
  await expectClean(adm.page, adm.w, [/Failed to load resource: the server responded with a status of (401|403|404|502)/]);
  for (const s of [ed1, ed2, lim]) await expectClean(s.page, s.w, [/Failed to load resource: the server responded with a status of (401|403|404)/]);
});
