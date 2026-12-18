// Mattermost-compatible alert & assistant channel e2e (ADR 0026):
// configures the channel in Admin > Clusters > Alerts against hack/e2e/fake-mm.mjs,
// via the Channels list (<Add channel> -> Mattermost-compatible),
// verifies Test (bot + channel name), saves, turns alerts on, sends a Markdown test message
// (no HTML tags), exercises channel @bot_k9w help and an AI answer via fake-llm.mjs,
// verifies complete silence in an unconfigured channel, pairs an account via Profile > Chat apps
// (pair CODE in DM + Confirm) and verifies DM help, and asserts the bot token never leaks into
// page responses, fake posts or server logs.
import { expect, test } from "@playwright/test";
import { api, BASE, choose, command, enroll, expectClean, nextTotp, NS, serverLog, signIn, title, trackCsp, watch } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh local-mm`);
  return v;
};

const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "", recovery: [] };
const MM_URL = env("E2E_FAKE_MM");
const MM_WS = env("E2E_MM_WS");
const MM_TOKEN = env("E2E_MM_TOKEN");
const MM_CHAN = env("E2E_MM_CHANNEL_ID");
const UNCONFIGURED_CHAN = "chan000000000000000other00";
const BOT_ID = "bot0000000000000000000k9w0";
const ALICE_ID = "user00000000000000000alice";
const ALICE_DM_CHAN = "dmch00000000000000000alice";

/** @type {import("@playwright/test").Page} */
let page;
let w;

async function mmPosts() {
  const r = await fetch(`${MM_URL}/_fake/posts`);
  if (!r.ok) throw new Error(`/_fake/posts: ${r.status}`);
  return r.json();
}

async function mmSay(body) {
  const r = await fetch(`${MM_URL}/_fake/say`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!r.ok) throw new Error(`/_fake/say: ${r.status} ${await r.text()}`);
  return r.json();
}

async function mmReset() {
  const r = await fetch(`${MM_URL}/_fake/reset`, { method: "POST" });
  if (!r.ok) throw new Error(`/_fake/reset: ${r.status}`);
}

const HTML_TAG_RE = /<\/(b|i|code|pre|a|u|s|tg-spoiler)>|<(b|i|pre|u|s|tg-spoiler)>|<a\s+href=/i;

const botPostsIn = async (channelId) => (await mmPosts()).filter((p) => p.user_id === BOT_ID && p.channel_id === channelId && !p.delete_at);

/** Complete the step-up dialog if it opens (enrollment gives a fresh 5-minute window). */
async function handleStepUpIfShown(u) {
  const input = page.locator("#stepup-code");
  if (await input.isVisible({ timeout: 500 }).catch(() => false)) {
    await input.fill(await nextTotp(u.secret));
  }
}

test.beforeAll(async ({ browser }) => {
  await mmReset();
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
});

test.afterAll(async () => {
  await page?.close();
});

test("admin configures Mattermost-compatible channel, tests it, saves, and sends Markdown test alert", async () => {
  test.setTimeout(120_000);
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await signIn(page, admin);
  await enroll(page, admin);
  await expect(title(page)).toContainText(`(${NS})`);

  // Open Admin > Clusters and open the primary cluster's Alerts tab.
  await page.goto(`${BASE}/ns/_/admin/clusters`);
  const defaultRow = page.getByRole("grid", { name: "Clusters" }).getByRole("row").filter({ has: page.getByRole("gridcell", { name: /^default\b/ }) });
  await expect(defaultRow).toBeVisible();
  await defaultRow.click();
  await page.keyboard.press("n");

  const modal = page.locator("[data-modal]").last();
  await expect(modal.locator("#al-in-enabled")).toBeVisible();
  await expect(modal.locator('[data-act="add-channel"]')).toHaveCount(0);

  // Enable cluster alerts, click <Add channel>, and choose Mattermost-compatible (hides Telegram fields).
  const sw = modal.locator("#al-in-enabled");
  if ((await sw.getAttribute("aria-checked")) !== "true") {
    await sw.click();
    await expect(sw).toHaveAttribute("aria-checked", "true");
  }
  // The Alerts tab shows one section at a time (its sidebar): channels are added under Channels.
  const pick = (m, name) => m.getByRole("listbox", { name: "Alerts sections" }).getByRole("option", { name }).click();
  await pick(modal, /^Channels/);
  await modal.locator('[data-act="add-channel"]').click();
  const card = modal.locator(".al-chan").last();
  await card.locator('[aria-label="Channel name"]').fill("Primary MM");
  await choose(card.locator('[aria-label="Channel type"]'), "mattermost");
  await expect(card.locator('[aria-label="Telegram bot token"]')).toHaveCount(0);
  await expect(card.locator('[aria-label="Mattermost-compatible API URL"]')).toBeVisible();

  // Fill API URL, WebSocket URL, Channel ID, and write-only bot token.
  await card.locator('[aria-label="Mattermost-compatible API URL"]').fill(MM_URL);
  await card.locator('[aria-label="Mattermost-compatible WebSocket URL"]').fill(MM_WS);
  await card.locator('[aria-label="Mattermost-compatible channel ID"]').fill(MM_CHAN);
  await card.locator('[aria-label="Mattermost-compatible bot token"]').fill(MM_TOKEN);

  // Test connection before saving: shows bot username and channel name.
  await card.locator('[data-act="mm-test"]').click();
  const testState = card.locator("[data-mm-test-state]");
  await expect(testState).toContainText("bot_k9w");
  await expect(testState).toContainText("Alerts");

  // Save changes (saving the Edit cluster modal closes it).
  await modal.locator(".btn-save").click();
  await handleStepUpIfShown(admin);
  await expect(page.locator("[data-modal]")).toHaveCount(0, { timeout: 15_000 });

  // Wait for the WebSocket poller to connect and report ok / @bot_k9w in channels[] and compat view.
  await expect
    .poll(
      async () => {
        const res = await api(page, "GET", "/api/admin/clusters/default/alerts");
        const ch = res.body?.channels?.[0];
        return `${ch?.state ?? res.body?.mattermost?.state ?? ""}:${ch?.botName ?? res.body?.mattermost?.botName ?? ""}`;
      },
      { timeout: 20_000, intervals: [300, 500, 1000] },
    )
    .toBe("ok:bot_k9w");

  // Refresh the Clusters table and verify the ALERTS column shows only the cluster switch.
  await page.keyboard.press("r");
  await expect(defaultRow.getByRole("gridcell", { name: "on", exact: true })).toBeVisible();

  // Re-open the Alerts tab to verify masked token, connected status line, and send a test alert.
  await defaultRow.click();
  await page.keyboard.press("n");
  const modal2 = page.locator("[data-modal]").last();
  await pick(modal2, /^Primary MM/);
  const card2 = modal2.locator(".al-chan").first();
  await expect(card2.locator(".al-token-masked")).toBeVisible();
  await expect(card2.locator('[aria-label="Mattermost-compatible bot token"]')).toHaveCount(0);
  await expect(card2.locator('[data-mm-state="ok"]')).toHaveText("ok");
  await expect(card2).toContainText("@bot_k9w");

  // Send a test alert message from the channel card and verify it arrives in /_fake/posts as Markdown without HTML tags.
  const beforeTest = (await botPostsIn(MM_CHAN)).length;
  await card2.locator('[data-act="test-channel"]').click();
  await expect.poll(async () => (await botPostsIn(MM_CHAN)).length, { timeout: 15_000 }).toBeGreaterThan(beforeTest);
  const testPost = (await botPostsIn(MM_CHAN)).at(-1);
  expect(testPost.message).toMatch(/test/i);
  expect(testPost.message).not.toMatch(HTML_TAG_RE);
  expect(testPost.message).not.toContain(MM_TOKEN);

  // Verify Delivery log shows the channel label and sent result.
  await pick(modal2, /^Delivery log/);
  await expect(modal2.locator("table.al-log")).toContainText("Primary MM");

  // Close the Edit cluster modal.
  await page.keyboard.press("Escape");
  await expect(page.locator("[data-modal]")).toHaveCount(0);
});

test("channel commands: @bot_k9w help replies, AI @bot_k9w question answers, unconfigured channel stays silent", async () => {
  test.setTimeout(120_000);
  const beforeCount = (await botPostsIn(MM_CHAN)).length;

  // 1. Inject help (and @bot_k9w help) in an UNCONFIGURED channel first.
  await mmSay({ channel_id: UNCONFIGURED_CHAN, channel_type: "O", user_id: ALICE_ID, username: "alice", message: "help" });
  await mmSay({ channel_id: UNCONFIGURED_CHAN, channel_type: "O", user_id: ALICE_ID, username: "alice", message: "@bot_k9w help" });

  // 2. Inject @bot_k9w help in the configured alert channel (also acts as a sync barrier).
  await mmSay({ channel_id: MM_CHAN, channel_type: "O", user_id: ALICE_ID, username: "alice", message: "@bot_k9w help" });

  await expect.poll(async () => (await botPostsIn(MM_CHAN)).length, { timeout: 15_000 }).toBeGreaterThan(beforeCount);
  const helpPost = (await botPostsIn(MM_CHAN)).at(-1);
  expect(helpPost.message).toMatch(/help|ask|Commands/i);
  expect(helpPost.message).not.toMatch(HTML_TAG_RE);

  // Unconfigured channel must have ZERO bot posts.
  expect(await botPostsIn(UNCONFIGURED_CHAN)).toEqual([]);

  // 3. Channel AI question via fake-llm.mjs: @bot_k9w [scenario:plain:mm-ai-verified] check pods.
  const beforeAi = (await botPostsIn(MM_CHAN)).length;
  await mmSay({
    channel_id: MM_CHAN,
    channel_type: "O",
    user_id: ALICE_ID,
    username: "alice",
    message: "@bot_k9w [scenario:plain:mm-ai-verified] check pods",
  });
  await expect
    .poll(
      async () => {
        const list = (await botPostsIn(MM_CHAN)).slice(beforeAi);
        return list.some((p) => p.message.includes("Plain answer: mm-ai-verified."));
      },
      { timeout: 30_000, intervals: [300, 500, 1000] },
    )
    .toBe(true);
});

test("personal DM pairing via Profile > Chat apps, DM help reply, and zero token leaks", async () => {
  test.setTimeout(120_000);
  await command(page, "telegram");
  await expect(page.locator("#profile-telegram")).toBeVisible();

  // Generate a pairing code in Chat apps (only Mattermost-compatible bot is configured).
  const genBtn = page.locator('[data-act="gen-mm-code"]');
  await expect(genBtn).toBeVisible();
  await genBtn.click();
  await handleStepUpIfShown(admin);

  const codeEl = page.locator("[data-pair-code]");
  await expect(codeEl).toBeVisible();
  const pairCode = (await codeEl.innerText()).trim();
  expect(pairCode, `unexpected pairing code text: ${pairCode}`).toMatch(/^\S+$/);

  // Inject DM `pair CODE` from alice.
  await mmSay({
    channel_id: ALICE_DM_CHAN,
    channel_type: "D",
    user_id: ALICE_ID,
    username: "alice",
    message: `pair ${pairCode}`,
  });

  // Profile panel polls and transitions to the Mattermost-compatible claimed state.
  const claimedBox = page.locator('[data-state="mm-claimed"]');
  await expect(claimedBox).toBeVisible({ timeout: 15_000 });
  await expect(claimedBox).toContainText("@alice");
  await expect(claimedBox).toContainText(ALICE_ID);

  // Confirm pairing in Profile.
  await page.locator('[data-act="confirm-mm"]').click();
  await handleStepUpIfShown(admin);

  const pairedBox = page.locator('[data-state="mm-paired"]');
  await expect(pairedBox).toBeVisible({ timeout: 15_000 });
  await expect(pairedBox).toContainText("@alice");
  await expect(pairedBox).toContainText(ALICE_ID);

  // Inject DM `help` and verify reply arrives in the DM channel.
  const beforeDm = (await botPostsIn(ALICE_DM_CHAN)).length;
  await mmSay({
    channel_id: ALICE_DM_CHAN,
    channel_type: "D",
    user_id: ALICE_ID,
    username: "alice",
    message: "help",
  });
  await expect.poll(async () => (await botPostsIn(ALICE_DM_CHAN)).length, { timeout: 15_000 }).toBeGreaterThan(beforeDm);
  const dmHelp = (await botPostsIn(ALICE_DM_CHAN)).at(-1);
  expect(dmHelp.message).toMatch(/help|secret|lock|unpair|Commands/i);
  expect(dmHelp.message).not.toMatch(HTML_TAG_RE);

  // Token must never appear in any API response, WS frame, page text, fake post, or server log.
  const allPosts = await mmPosts();
  expect(JSON.stringify(allPosts)).not.toContain(MM_TOKEN);
  expect(w.received.join("\n")).not.toContain(MM_TOKEN);
  expect(await page.evaluate(() => document.body.innerText)).not.toContain(MM_TOKEN);
  expect(serverLog()).not.toContain(MM_TOKEN);

  await expectClean(page, w);
});
