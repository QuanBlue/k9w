// Helpers shared by the assistant specs (dev-ai, dev-ai-readonly, local-ai). The scripted
// model provider is hack/e2e/fake-llm.mjs; run.sh starts it and sets E2E_FAKE_LLM.
import { execFileSync } from "node:child_process";
import { expect } from "@playwright/test";
import { api, BASE, kubectl, loaded, NS, selectRow, title } from "./lib.mjs";

const FAKE = process.env.E2E_FAKE_LLM;
if (!FAKE) throw new Error("E2E_FAKE_LLM is not set; run hack/e2e/run.sh dev-ai");

/** The fake model provider: what it received, and a reset. */
export const fake = {
  requests: async () => (await fetch(`${FAKE}/_requests`)).json(),
  /** The model-list requests (GET .../models): [{ path, authorization }]. */
  models: async () => (await fetch(`${FAKE}/_models`)).json(),
  /** The newest request: { authorization, model, scenario }, or {}. */
  last: async () => (await fetch(`${FAKE}/_last`)).json(),
  reset: async () => void (await fetch(`${FAKE}/_reset`, { method: "POST" })),
};

/** The fake Prometheus (fake-prom.mjs): the API requests it received, and a reset. */
export const prom = {
  url: process.env.E2E_FAKE_PROM ?? "",
  /** [{ path, query, start, end, step, authorization }], oldest first. */
  requests: async () => (await fetch(`${process.env.E2E_FAKE_PROM}/_requests`)).json(),
  reset: async () => void (await fetch(`${process.env.E2E_FAKE_PROM}/_reset`, { method: "POST" })),
};

/** Server-side apply as the field manager k9w, so a later k9w apply does not conflict. */
export const kubectlApplySSA = (yaml) =>
  execFileSync("kubectl", ["apply", "--server-side", "--field-manager=k9w", "-f", "-"], {
    input: yaml,
    encoding: "utf8",
    stdio: ["pipe", "pipe", "pipe"],
    env: { ...process.env, KUBECONFIG: process.env.E2E_KUBECONFIG },
  });

export const getJson = (...args) => JSON.parse(kubectl(...args, "-o", "json"));

export const CONV_KEY = "k9w.ai.conv";

/** The pieces of the assistant UI. */
export const ui = (page) => ({
  dock: page.locator(".ai-dock"),
  input: page.locator(".ai-input"),
  log: page.locator(".ai-log"),
  tools: page.locator(".ai-tool"),
  cards: page.locator(".ai-card"),
  notes: page.locator(".ai-note"),
  /** A polite refusal of the input guard (done.code "blocked"). */
  sysnotes: page.locator(".ai-sysnote"),
  md: page.locator(".ai-md"),
  hints: () => page.locator(".menu .ml").allInnerTexts(),
});

/** Opens a list with the cursor on `pick` (or none) and no conversation restored. */
export async function gotoList(page, resource, pick) {
  await page.goto(`${BASE}/ns/${NS}/${resource}`);
  await expect(title(page)).toContainText("(" + NS + ")");
  await loaded(page);
  // A page load restores the conversation named here; tests that want a fresh one clear it.
  await page.evaluate((k) => sessionStorage.removeItem(k), CONV_KEY);
  if (pick) await selectRow(page, pick);
}

/** Types a message in the input and sends it. */
export async function ask(page, text) {
  const input = page.locator(".ai-input");
  await input.fill(text);
  await page.keyboard.press("Enter");
}

/**
 * Confirms the newest card with the key (y, or f to force an apply over a field conflict). The
 * keys wait a moment after a card appears (the UI ignores them for 700 ms), so this waits for
 * the button to be enabled, which turns on at the same moment, instead of sleeping.
 */
export async function confirmKey(page, key = "y") {
  const name = key === "f" ? /<f> Force apply/ : /<y> Confirm/;
  await expect(page.locator(".ai-card").last().getByRole("button", { name })).toBeEnabled();
  await page.keyboard.press(key);
}

/** The turn is over: the input no longer says it is working. */
export async function idle(page) {
  await expect(page.locator(".ai-input")).not.toHaveAttribute("placeholder", /working/);
}

/** Opens the folded steps of every turn: a finished turn shows its reads as one line ("3 steps"). */
export async function openSteps(page) {
  const folded = page.locator('.ai-steps-head[aria-expanded="false"]');
  await expect(page.locator(".ai-steps-head").first()).toBeVisible();
  while ((await folded.count()) > 0) await folded.first().click();
}

/** Accepts the one-time notice if it is showing. */
/** Waits for the panel's input (there is no notice to accept any more). */
export async function acceptNotice(page) {
  await expect(page.locator(".ai-input")).toBeVisible();
}

/** The conversation id the page holds (kept in sessionStorage). */
export const convId = (page) => page.evaluate((k) => sessionStorage.getItem(k), CONV_KEY);

/** The snapshot the server holds for the page's conversation. */
export async function snapshot(page) {
  const id = await convId(page);
  const r = await api(page, "GET", `/api/ai/conversations/${id}`);
  expect(r.status).toBe(200);
  return r.body;
}

/** The newest proposal of the conversation, as the server holds it. */
export async function lastProposal(page) {
  const s = await snapshot(page);
  const it = s.items.findLast((i) => i.kind === "proposal");
  expect(it, "a proposal in the conversation").toBeTruthy();
  return it;
}

/** A same-origin API call with extra headers (the proposal header) and the session's CSRF token. */
export async function apiWith(page, method, path, body, headers = {}) {
  return page.evaluate(
    async ([method, path, body, headers]) => {
      const me = await (await fetch("api/me")).json();
      const r = await fetch(path.replace(/^\//, ""), {
        method,
        headers: { "Content-Type": "application/json", "X-CSRF-Token": me.csrfToken ?? "", ...headers },
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      let j = null;
      try {
        j = await r.json();
      } catch {
        // no JSON body
      }
      return { status: r.status, body: j };
    },
    [method, path, body, headers],
  );
}

/**
 * The text of the transcript as drawn, without the transient status line and the per-turn
 * summary lines (they carry times and do not survive a reload), and without the time a read took.
 */
export const logText = (page) =>
  page.locator(".ai-log").evaluate((el) => {
    const hide = [...el.querySelectorAll(".ai-live, .ai-sum")];
    const was = hide.map((h) => h.style.display);
    hide.forEach((h) => (h.style.display = "none"));
    const t = el.innerText;
    hide.forEach((h, i) => (h.style.display = was[i]));
    return t.replace(/ {2}(\d+(\.\d)? (ms|s)|under 1 ms|\d+m \d\ds)$/gm, "").trim();
  });
