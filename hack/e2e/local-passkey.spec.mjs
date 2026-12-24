// Passkeys, in local mode at http://localhost (a passkey needs a host name, not an IP
// address), with Chromium's virtual authenticator standing in for the person's device.
// The steps build on each other, so this file runs serially.
import { execFileSync } from "node:child_process";
import { expect, test } from "@playwright/test";
import { BASE, choose, command, enroll, expectClean, loaded, names, nextTotp, NS, selectRow, serverLog, shot, signIn, signOut, title, trackCsp, waitTerm, watch } from "./lib.mjs";

test.describe.configure({ mode: "serial" });

const env = (k) => {
  const v = process.env[k];
  if (!v) throw new Error(`${k} is not set; run hack/e2e/run.sh`);
  return v;
};
const admin = { name: env("E2E_ADMIN"), pw: env("E2E_ADMIN_PW"), secret: "", recovery: [] };
const viewer = { name: env("E2E_VIEWER"), pw: env("E2E_VIEWER_PW"), recovery: [] };

/** @type {import("@playwright/test").Page} */
let page;
let w;
let cdp;
let authenticatorId;
/** Credential IDs and private keys the authenticator made: none of them may reach the server log. */
const secrets = new Set();

async function addAuthenticator() {
  ({ authenticatorId } = await cdp.send("WebAuthn.addVirtualAuthenticator", {
    options: { protocol: "ctap2", transport: "internal", hasResidentKey: false, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  }));
}
/** The person touches the device (or does not). */
const presence = (enabled) => cdp.send("WebAuthn.setAutomaticPresenceSimulation", { authenticatorId, enabled });
async function credentials() {
  const { credentials } = await cdp.send("WebAuthn.getCredentials", { authenticatorId });
  for (const c of credentials) {
    const id = Buffer.from(c.credentialId, "base64");
    for (const s of [c.credentialId, id.toString("base64url"), id.toString("hex"), c.privateKey]) secrets.add(s);
  }
  return credentials;
}

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage({ viewport: { width: 1400, height: 820 } });
  w = watch(page);
  await trackCsp(page);
  cdp = await page.context().newCDPSession(page);
  await cdp.send("WebAuthn.enable");
  await addAuthenticator();
});
test.afterAll(async () => page?.close());

/**
 * The server lets one address make 20 sign-in requests at once, then one every 3 s (a passkey
 * takes two). Every step here comes from one address, much faster than a person would.
 */
const refill = (requests) => page.waitForTimeout(requests * 3_000);

const passkeys = () => page.locator("#profile-passkeys");
const keyRows = () => passkeys().locator("[role=option]");
const topModal = () => page.locator("[data-modal]").last();
const usePasskey = () => page.getByRole("button", { name: "<Use passkey>" });
const authTitle = () => page.locator(".auth-title");

/**
 * Presses <Use passkey> on the sign-in page until it gets past the address rate limit: the
 * suite makes many auth requests from one address, and how fast the bucket empties depends on
 * the machine. The page says how long to wait ("try again in N s"); wait that long and retry.
 */
async function passkeySignIn() {
  for (let i = 0; i < 4; i++) {
    await usePasskey().click();
    const limited = page.locator(".auth-err, [role=alert]").filter({ hasText: /try again in \d+ s/i });
    const outcome = await Promise.race([
      page.locator(".auth-title").waitFor({ state: "detached", timeout: 20_000 }).then(() => "in"),
      limited.first().waitFor({ timeout: 20_000 }).then(() => "limited"),
    ]);
    if (outcome === "in") return;
    const secs = Number((await limited.first().textContent()).match(/in (\d+) s/i)[1]);
    await page.waitForTimeout((secs + 1) * 1_000);
  }
  throw new Error("still rate limited after 4 tries");
}

async function openPasskeys() {
  await command(page, "passkeys");
  await expect(passkeys()).toBeVisible();
  await expect(passkeys().getByText("Loading…")).toHaveCount(0);
}

/** From the list: a, a name over the suggested one, Enter. */
async function addPasskey(name) {
  await page.keyboard.press("a");
  await expect(page.locator("#passkey-name")).toBeFocused();
  await page.keyboard.type(name);
  await page.keyboard.press("Enter");
  await expect(page.locator(".passkey-add")).toHaveCount(0);
  await expect(page.locator(".flash")).toContainText(`passkey "${name}" added`);
}

test("an account with an authenticator app adds a passkey from :passkeys and renames it", async () => {
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await signIn(page, admin);
  await expect(page.getByRole("button", { name: "Use a passkey instead" })).toBeVisible(); // enrollment offers both
  await enroll(page, admin);
  await loaded(page);

  await openPasskeys();
  await expect(passkeys()).toContainText("No passkeys yet");
  await expect(passkeys()).toContainText("It works at localhost only");
  await addPasskey("laptop");
  await expect(keyRows()).toHaveCount(1);
  await expect(keyRows().first()).toContainText("laptop");
  await expect(keyRows().first()).toContainText("never");
  const made = await credentials();
  expect(made).toHaveLength(1);
  expect(made[0].rpId).toBe("localhost");
  expect(made[0].isResidentCredential, "resident key discouraged").toBe(false);

  // The same device cannot hold a second passkey of the account.
  await expect(passkeys().locator(".passkeys-list")).toBeFocused();
  await page.keyboard.press("a");
  await expect(page.locator("#passkey-name")).toHaveValue("My passkey");
  await page.keyboard.press("Enter");
  await expect(page.locator(".passkey-add .auth-err")).toContainText("already has a passkey");
  await page.keyboard.press("Escape"); // nothing typed: closes at once
  await expect(page.locator(".passkey-add")).toHaveCount(0);

  // Rename with the keys; leaving with a change asks first.
  await expect(passkeys().locator(".passkeys-list")).toBeFocused();
  await page.keyboard.press("r");
  await expect(page.locator("#passkey-newname")).toBeFocused();
  await page.keyboard.type("work laptop");
  await page.keyboard.press("Escape");
  await expect(page.getByText("Discard the changes?")).toBeVisible();
  await page.getByRole("button", { name: "<Keep editing>" }).click();
  await expect(page.locator("#passkey-newname")).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(keyRows().first()).toContainText("work laptop");
  await shot(page, "passkeys");

  // Esc leaves the profile page; the user name button in the header opens it again.
  await page.keyboard.press("Escape");
  await expect(passkeys()).toHaveCount(0);
  await page.locator(".info").getByRole("button", { name: admin.name, exact: true }).click();
  await expect(page.locator("#profile-side")).toBeVisible();
  await page.locator("#side-security").click();
  await expect(keyRows()).toHaveCount(1);
  await page.keyboard.press("Escape");
  await expect(passkeys()).toHaveCount(0);
  await signOut(page);
});

test("after the password the passkey is the first choice, and it signs in", async () => {
  await signIn(page, admin);
  await expect(authTitle()).toHaveText("Two-factor verification");
  await expect(usePasskey()).toBeFocused();
  await expect(page.getByRole("button", { name: "Use an authenticator code instead" })).toBeVisible();
  await shot(page, "passkey-login");
  await page.keyboard.press("Enter");
  await expect(title(page)).toContainText("Pods(");
  await loaded(page);
  await expect(page.locator(".info")).toContainText(new RegExp(`User:\\s*${admin.name}`));
  // A passkey sign-in counts as a step-up: managing passkeys asks for nothing more.
  await openPasskeys();
  await expect(keyRows().first()).not.toContainText("never");
  await page.keyboard.press("Escape");
  await signOut(page);
});

test("a reload keeps the choice; cancel, giving up and a bad signature are explained", async () => {
  await refill(3);
  await signIn(page, admin);
  await expect(usePasskey()).toBeVisible();
  await page.reload();
  await expect(usePasskey()).toBeFocused();

  // What a browser answers when the person cancels or lets it time out.
  await page.evaluate(() => {
    const real = navigator.credentials.get.bind(navigator.credentials);
    navigator.credentials.get = () => {
      navigator.credentials.get = real;
      return Promise.reject(new DOMException("e2e", "NotAllowedError"));
    };
  });
  await usePasskey().click();
  await expect(page.locator(".auth-err")).toContainText("cancelled or timed out");
  await expect(usePasskey()).toBeFocused();

  // A request still waiting is given up when another way is chosen.
  await presence(false);
  await usePasskey().click();
  await expect(page.getByRole("button", { name: "Waiting for the passkey…" })).toBeVisible();
  await page.getByRole("button", { name: "Use an authenticator code instead" }).click();
  await expect(page.locator("#totp-code")).toBeFocused();
  await expect(page.locator(".auth-err")).toHaveText("");
  await page.getByRole("button", { name: "Use a passkey instead" }).click();
  await presence(true);

  // A signature the server cannot verify.
  await cdp.send("WebAuthn.setResponseOverrideBits", { authenticatorId, isBogusSignature: true });
  await usePasskey().click();
  await expect(page.locator(".auth-err")).toContainText("that passkey is not accepted");
  await cdp.send("WebAuthn.setResponseOverrideBits", { authenticatorId, isBogusSignature: false });
  await usePasskey().click();
  await expect(title(page)).toContainText("Pods(");
  await loaded(page);
  await signOut(page);
});

test("a recovery-code sign-in is no step-up: the shell asks, and a passkey answers", async () => {
  await signIn(page, admin);
  await page.getByRole("button", { name: "Use a recovery code" }).click();
  await page.fill("#totp-recovery", admin.recovery[0]);
  await page.press("#totp-recovery", "Enter");
  await expect(title(page)).toContainText("Pods(");
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
  const pod = (await names(page)).find((n) => n.startsWith("web-"));
  await selectRow(page, pod);
  await page.keyboard.press("s");
  const stepup = page.locator("[data-stepup] [role=dialog]");
  await expect(stepup).toContainText("Verify it's you");
  await expect(stepup).toContainText("Use your passkey, or enter the code");
  await expect(usePasskey()).toBeFocused();
  await shot(page, "passkey-stepup");
  // Typing a code instead needs no extra key.
  await page.keyboard.press("1");
  await expect(page.locator("#stepup-code")).toBeFocused();
  await expect(page.locator("#stepup-code")).toHaveValue("1");
  await page.keyboard.press("Backspace");
  await usePasskey().click();
  await expect(stepup).toHaveCount(0);
  await waitTerm(page, /[#$]\s*$/m);
  await page.locator(".term-slot .term-host").click();
  await page.keyboard.type("echo passkey-$((20+22))");
  await page.keyboard.press("Enter");
  await waitTerm(page, /^passkey-42$/m);
  await page.keyboard.type("exit");
  await page.keyboard.press("Enter");
  // The ended tab closes automatically and goes back to the list, which gets its filter back (feat/w24-browse).
  await expect(page).toHaveURL(new RegExp(`/ns/${NS}/pods(\\?filter=[^&]*)?$`));
  await signOut(page);
});

test("a signature counter that goes backwards disables the passkey as a possible copy", async () => {
  await refill(5);
  const [c] = await credentials();
  expect(c.signCount).toBeGreaterThan(1);
  // The same key with an older counter: what a copy of it would send.
  await cdp.send("WebAuthn.removeCredential", { authenticatorId, credentialId: c.credentialId });
  await cdp.send("WebAuthn.addCredential", { authenticatorId, credential: { ...c, signCount: 0 } });
  await signIn(page, admin);
  await usePasskey().click();
  await expect(page.locator(".auth-err")).toContainText("signature counter went backwards");
  await expect(authTitle()).toHaveText("Two-factor verification");
  expect(serverLog()).toContain("possible_clone");
  // The half sign-in ended with every other session of the account: the next step leads back to
  // the sign-in, where the passkey is offered no more.
  await page.getByRole("button", { name: "Use an authenticator code instead" }).click();
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await signIn(page, admin);
  await expect(page.locator("#totp-code")).toBeFocused();
  await expect(page.getByRole("button", { name: /passkey/i })).toHaveCount(0);
  await page.fill("#totp-code", await nextTotp(admin.secret));
  await expect(title(page)).toContainText("Pods(");
  await loaded(page);
});

test("deleting a passkey takes it off the sign-in; the session goes on", async () => {
  await openPasskeys();
  await expect(keyRows().first()).toContainText("disabled: may be copied");
  await page.keyboard.press("d");
  await expect(topModal()).toContainText("Delete the passkey work laptop?");
  await expect(topModal().getByRole("button", { name: "<Cancel>" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(keyRows()).toHaveCount(1);
  await page.keyboard.press("Control+d");
  await topModal().getByRole("button", { name: "<Delete>" }).click();
  await expect(page.locator(".flash")).toContainText("deleted; your other sessions have ended");
  await expect(keyRows()).toHaveCount(0);
  await page.keyboard.press("Escape");
  // The replaced session still works.
  await command(page, `cm ${NS}`);
  await expect(title(page)).toContainText(`ConfigMaps(${NS})`);
  await loaded(page);
  await signOut(page);
  await signIn(page, admin);
  await expect(page.locator("#totp-code")).toBeFocused();
  await expect(page.getByRole("button", { name: /passkey/i })).toHaveCount(0);
  await page.getByRole("button", { name: "Switch account" }).click();
  await expect(page.locator("#login-user")).toBeVisible();
});

test("a first sign-in can enroll a passkey instead of an app", async () => {
  await refill(5);
  await cdp.send("WebAuthn.clearCredentials", { authenticatorId });
  await signIn(page, viewer);
  await expect(authTitle()).toHaveText("Set up two-factor authentication");
  await page.getByRole("button", { name: "Use a passkey instead" }).click();
  await expect(page.locator("#passkey-label")).toBeFocused();
  await expect(page.locator("#passkey-label")).toHaveValue("My passkey");
  await shot(page, "passkey-enroll");
  await page.getByRole("button", { name: "Use an authenticator app instead" }).click();
  await expect(page.locator("#enroll-code")).toBeVisible();
  await page.getByRole("button", { name: "Use a passkey instead" }).click();
  await expect(page.locator("#passkey-label")).toBeFocused();
  await page.keyboard.type("phone");
  await page.keyboard.press("Enter");
  await expect(authTitle()).toHaveText("Recovery codes");
  viewer.recovery = await page.locator(".codes li").allInnerTexts();
  expect(viewer.recovery).toHaveLength(10);
  await page.check(".check input");
  await page.getByRole("button", { name: "<Continue>" }).click();
  await loaded(page);
  expect(await credentials()).toHaveLength(1);
  await signOut(page);

  await signIn(page, viewer);
  await expect(usePasskey()).toBeFocused();
  await expect(page.getByRole("button", { name: "Use an authenticator code instead" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Use a recovery code" })).toBeVisible();
  await page.keyboard.press("Enter");
  await loaded(page);
});

test("the last second factor stays; a new device is added, then the old passkey goes", async () => {
  await refill(5);
  await openPasskeys();
  await expect(passkeys()).toContainText("This is your only second factor");
  await page.keyboard.press("d");
  await topModal().getByRole("button", { name: "<Delete>" }).click();
  await expect(page.locator(".flash-err")).toContainText("only second factor");
  await expect(keyRows()).toHaveCount(1);

  // Another device.
  await cdp.send("WebAuthn.removeVirtualAuthenticator", { authenticatorId });
  await addAuthenticator();
  await addPasskey("security key");
  await expect(keyRows()).toHaveCount(2);
  await credentials();
  await page.keyboard.press("g");
  await expect(keyRows().first()).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("d");
  await expect(topModal()).toContainText("Delete the passkey phone?");
  await topModal().getByRole("button", { name: "<Delete>" }).click();
  await expect(keyRows()).toHaveCount(1);
  await expect(keyRows().first()).toContainText("security key");
  await page.keyboard.press("Escape");
  await signOut(page);
  await signIn(page, viewer);
  await passkeySignIn();
  await loaded(page);
});

test("passkey-only account adds an authenticator, moves it to a new device, and the old code is refused", async () => {
  await refill(5);
  const stepUpPasskeyIfAsked = async () => {
    const stepup = page.locator("[data-stepup]");
    if (await stepup.isVisible().catch(() => false)) {
      await usePasskey().click();
      await expect(stepup).toHaveCount(0);
    }
  };
  const completeTotpSetup = async () => {
    await stepUpPasskeyIfAsked();
    await expect(page.locator(".totp-setup svg.qr")).toBeVisible();
    await expect(page.locator(".totp-setup .secret")).not.toHaveText("…");
    const secret = (await page.locator(".totp-setup .secret").innerText()).replace(/\s/g, "");
    expect(secret).toMatch(/^[A-Z2-7]{16,}$/);
    secrets.add(secret);
    await page.fill("#totp-change-code", await nextTotp(secret));
    await expect(page.locator(".totp-setup")).toHaveCount(0);
    return secret;
  };

  // Passkey-only account adds an authenticator app from Profile > Security.
  await command(page, "profile security");
  const authGroup = page.locator("#profile-sec-authenticator");
  await expect(authGroup).toContainText("Not set up");
  await authGroup.getByRole("button", { name: "<Set up>" }).click();
  const secret1 = await completeTotpSetup();
  await expect(authGroup).toContainText("Set up");
  await expect(page.locator(".flash")).toContainText("Authenticator app set up");

  // Move authenticator to a new device (rotates session and replaces secret1).
  await authGroup.getByRole("button", { name: "<Move to a new device>" }).click();
  const secret2 = await completeTotpSetup();
  expect(secret2).not.toBe(secret1);
  await expect(page.locator(".flash")).toContainText("moved to a new device");

  // Sign out and verify the old device's code is refused while the new device's code signs in.
  await page.keyboard.press("Escape");
  await signOut(page);
  await refill(3);
  await signIn(page, viewer);
  await page.getByRole("button", { name: "Use an authenticator code instead" }).click();
  await page.fill("#totp-code", await nextTotp(secret1));
  await expect(page.locator(".auth-err")).toContainText(/invalid|not valid|wrong/i);
  await page.fill("#totp-code", await nextTotp(secret2));
  await loaded(page);

  // Remove the authenticator (passkey still remains) so the following passkey-only list check stays green.
  await command(page, "profile security");
  await authGroup.getByRole("button", { name: "<Remove>" }).click();
  await topModal().getByRole("button", { name: "<Remove>" }).click();
  await stepUpPasskeyIfAsked();
  await expect(authGroup).toContainText("Not set up");
  await page.keyboard.press("Escape");
});

test("a viewer looks after the own account from the profile page, and the choices outlive a new password", async () => {
  const content = page.locator("#profile-content");
  const check = (id) => page.locator(`[data-check-id="${id}"]`);
  const answerStepUp = async () => {
    const stepup = page.locator("[data-stepup]");
    if (await stepup.isVisible().catch(() => false)) {
      await usePasskey().click();
      await expect(stepup).toHaveCount(0);
    }
  };
  await refill(5);
  await signOut(page);
  await signIn(page, viewer);
  await passkeySignIn();
  await loaded(page);

  // From the header; the overview says what is missing and leads there.
  await page.locator(".info").getByRole("button", { name: viewer.name, exact: true }).click();
  await expect(content).toContainText("k9w:viewer");
  await expect(check("factors")).toHaveAttribute("data-check-status", "warn");
  await shot(page, "profile-overview");
  await check("factors").getByRole("button").click();
  await expect(page).toHaveURL(/k9w-profile\/security$/);

  const auth = page.locator("#profile-sec-authenticator");
  await auth.getByRole("button", { name: "<Set up>" }).click();
  await expect(page.locator(".totp-setup svg.qr")).toBeVisible();
  const secret = (await page.locator(".totp-setup .secret").innerText()).replace(/\s/g, "");
  secrets.add(secret);
  await page.fill("#totp-change-code", await nextTotp(secret));
  await expect(page.locator(".flash")).toContainText("Authenticator app set up");

  // New recovery codes are shown once; leaving without saving them asks first.
  await page.locator("#profile-sec-recovery").getByRole("button", { name: "<Make new codes>" }).click();
  await topModal().getByRole("button", { name: "<Make new codes>" }).click();
  await answerStepUp();
  await expect(page.locator(".codes li")).toHaveCount(10);
  for (const c of await page.locator(".codes li").allInnerTexts()) secrets.add(c);
  await page.keyboard.press("Escape");
  await expect(topModal()).toContainText("Close without saving?");
  await topModal().getByRole("button", { name: "<Cancel>" }).click();
  await topModal().getByRole("checkbox").check();
  await topModal().getByRole("button", { name: "<Done>" }).click();
  await expect(page.locator("#profile-sec-recovery")).toContainText("10 of 10 left");
  await shot(page, "profile-security");

  // The overview is content now, and the activity shows what was just done.
  await page.locator("#side-overview").click();
  await expect(check("factors")).toHaveAttribute("data-check-status", "ok");
  await page.locator("#side-activity").click();
  const activity = page.locator("#profile-activity");
  await expect(activity).toContainText("Authenticator app added");
  await expect(activity).toContainText("Recovery codes regenerated");
  await expect(activity).not.toContainText(admin.name);
  await shot(page, "profile-activity");

  // A time zone and a start page, then Save, then a new password: every session ends.
  await page.locator("#side-preferences").click();
  const saved = page.waitForResponse((r) => r.url().includes("/api/me/prefs") && r.request().method() === "PUT" && (r.request().postData() ?? "").includes("k9w.start"));
  await choose(page.locator("#profile-timezone"), "Asia/Tokyo");
  await choose(page.locator("#profile-start"), "/ns/_all/pulses");
  await page.locator(".savebar .btn-save").click();
  expect((await saved).ok()).toBe(true);
  await shot(page, "profile-preferences");
  await page.locator("#side-security").click();
  await content.getByRole("button", { name: "<Change password>" }).click();
  const next = `${viewer.pw}-renewed`;
  await page.fill("#pw-current", viewer.pw);
  await page.fill("#pw-new", next);
  await page.fill("#pw-again", next);
  await page.keyboard.press("Enter");
  await expect(page.locator("#login-user")).toBeVisible();
  viewer.pw = next;

  // The root address opens the chosen page, with the choices still there.
  await refill(4);
  await page.goto(`${BASE}/`);
  await signIn(page, viewer);
  await passkeySignIn();
  await expect(page).toHaveURL(/\/ns\/_all\/pulses$/);
  await command(page, "profile preferences");
  await expect(page.locator("#profile-timezone")).toHaveAttribute("data-value", "Asia/Tokyo");
  await page.locator("#profile-reset-btn").click();
  await topModal().getByRole("button", { name: "<Reset>" }).click();
  await expect(page.locator("#profile-timezone")).toHaveAttribute("data-value", "");
  await expect(page.locator("#profile-start")).toHaveAttribute("data-value", "");

  // Back to a passkey only, as the next test expects.
  await command(page, "profile security");
  await auth.getByRole("button", { name: "<Remove>" }).click();
  await topModal().getByRole("button", { name: "<Remove>" }).click();
  await answerStepUp();
  await expect(auth).toContainText("Not set up");
  await page.goto(`${BASE}/ns/${NS}/pods`);
  await loaded(page);
});

test("k9w user list counts passkeys; reset-2fa removes them and the next sign-in enrolls again", async () => {
  const cli = (...args) => execFileSync(env("E2E_BIN"), ["user", ...args, "--users-file", env("E2E_USERS_FILE")], { encoding: "utf8" });
  const list = cli("list");
  expect(list.split("\n")[0]).toMatch(/^NAME\s+GROUPS\s+TOTP\s+PASSKEYS\s+RECOVERY CODES\s+STATUS/);
  expect(list).toMatch(new RegExp(`${viewer.name}\\s+k9w:viewer\\s+no\\s+1\\s+10\\s+enabled`));
  expect(cli("reset-2fa", viewer.name)).toContain("passkeys");
  expect(cli("list")).toMatch(new RegExp(`${viewer.name}\\s+k9w:viewer\\s+no\\s+0\\s+0\\s+enabled`));
  // The session ended with the reset.
  await expect
    .poll(async () => {
      await page.reload();
      return page.locator("#login-user").count();
    }, { timeout: 30_000, intervals: [2_000] })
    .toBe(1);
  await signIn(page, viewer);
  await expect(authTitle()).toHaveText("Set up two-factor authentication");
});

// D2 of assessment 1. The server trusts 127.0.0.1 as a proxy in this mode (run.sh), so a request can
// say which address it comes from: an attacker guesses from many addresses, the account passes its
// cap of failures per hour, and a new device must wait; the browser that signed in with a second
// factor before is a known device and still signs in. `k9w user unlock` clears the wait.
test("an attacker from other addresses cannot lock out a user whose browser is a known device", async ({ browser }) => {
  const scoped = { name: env("E2E_SCOPED"), pw: env("E2E_SCOPED_PW"), secret: "", recovery: [] };
  const origin = new URL(BASE).origin;
  const loginURL = new URL("api/auth/login", BASE.endsWith("/") ? BASE : `${BASE}/`).href;
  const login = (ctx, pw, ip) =>
    ctx.request.post(loginURL, {
      headers: { Origin: origin, ...(ip ? { "X-Forwarded-For": ip } : {}) },
      data: { username: scoped.name, password: pw },
    });

  // The owner's browser: first sign-in, enrollment, so it becomes a known device.
  const own = await browser.newContext({ viewport: { width: 1400, height: 820 } });
  const op = await own.newPage();
  await op.goto(BASE);
  await signIn(op, scoped);
  await enroll(op, scoped);
  await expect(op.locator("#main-grid")).toBeVisible(); // the app, signed in (the default namespace may be empty)
  const device = (await own.cookies()).find((c) => /k9w-device$/.test(c.name));
  expect(device?.httpOnly).toBe(true);
  await signOut(op);

  // The attacker: one wrong password from each of many addresses.
  const evil = await browser.newContext();
  let failed = 0;
  let last;
  for (let i = 1; i <= 40; i++) {
    last = await login(evil, `wrong-${i}-${scoped.pw}`, `203.0.113.${i}`);
    if (last.status() !== 401) break;
    failed++;
  }
  expect(failed).toBeGreaterThanOrEqual(29);
  expect(last.status()).toBe(429);
  expect((await last.json()).error.code).toBe("locked");
  expect(Number(last.headers()["retry-after"])).toBeGreaterThan(0);

  // A new device of the owner waits too, even with the right password...
  const fresh = await browser.newContext();
  const r = await login(fresh, scoped.pw);
  expect(r.status()).toBe(429);
  expect((await r.json()).error.code).toBe("locked");

  // ...the known device signs in.
  await signIn(op, scoped);
  await expect(op.locator("#totp-code")).toBeVisible();
  await op.fill("#totp-code", await nextTotp(scoped.secret));
  await expect(op.locator("#main-grid")).toBeVisible(); // the app, signed in (the default namespace may be empty)
  await shot(op, "known-device-signs-in-under-attack");
  await signOut(op);

  // An administrator clears the wait; the server reads it within a second or two.
  const cli = (...args) => execFileSync(env("E2E_BIN"), ["user", ...args, "--users-file", env("E2E_USERS_FILE")], { encoding: "utf8" });
  expect(cli("unlock", scoped.name)).toContain("sign-in waits cleared");
  await expect.poll(async () => (await login(fresh, scoped.pw)).status(), { timeout: 10_000 }).toBe(200);
  const log = serverLog();
  for (const action of ["login_cap", "login_refused"]) expect(log).toContain(action);
  expect(log).not.toContain(scoped.pw);
  await Promise.all([own.close(), evil.close(), fresh.close()]);
});

test("the audit log names the actions and holds no credential ID or key", async () => {
  const log = serverLog();
  for (const action of ["webauthn_register", "webauthn_login", "webauthn_rename", "webauthn_delete", "stepup"]) expect(log).toContain(action);
  expect(log).toContain("method=passkey");
  expect(secrets.size).toBeGreaterThan(8);
  for (const s of secrets) expect(log.includes(s), "a credential ID or private key in the server log").toBe(false);
  for (const pw of [admin.pw, viewer.pw]) expect(log).not.toContain(pw);
  // 429: passkeySignIn() waits out the address rate limit when a fast machine reaches it.
  // The socket: a session that ends between the client's /api/me check and the upgrade is refused with 401.
  await expectClean(page, w, [
    /Failed to load resource: the server responded with a status of (400|401|403|404|409|429)/,
    /WebSocket connection to '[^']+\/ws' failed: HTTP Authentication failed/,
  ]);
});
