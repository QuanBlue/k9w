import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { createComponent, createNode, findAll, render, textOf } from "../../test/renderer";
import TelegramPanel from "./TelegramPanel";

const h = vi.hoisted(() => ({
  getTelegramPairing: vi.fn(),
  createTelegramPairCode: vi.fn(),
  cancelTelegramPairCode: vi.fn(),
  confirmTelegramPairing: vi.fn(),
  confirmMattermostPairing: vi.fn(),
  unpairTelegram: vi.fn(),
  unpairMattermost: vi.fn(),
  setTelegramNotices: vi.fn(),
  testTelegramNotice: vi.fn(),
  beginTotpChange: vi.fn(),
  finishTotpChange: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
}));

vi.mock("../../api", async (orig) => ({
  ...(await orig<typeof import("../../api")>()),
  getTelegramPairing: (...a: unknown[]) => h.getTelegramPairing(...a),
  createTelegramPairCode: (...a: unknown[]) => h.createTelegramPairCode(...a),
  cancelTelegramPairCode: (...a: unknown[]) => h.cancelTelegramPairCode(...a),
  confirmTelegramPairing: (...a: unknown[]) => h.confirmTelegramPairing(...a),
  confirmMattermostPairing: (...a: unknown[]) => h.confirmMattermostPairing(...a),
  unpairTelegram: (...a: unknown[]) => h.unpairTelegram(...a),
  unpairMattermost: (...a: unknown[]) => h.unpairMattermost(...a),
  setTelegramNotices: (...a: unknown[]) => h.setTelegramNotices(...a),
  testTelegramNotice: (...a: unknown[]) => h.testTelegramNotice(...a),
  beginTotpChange: (...a: unknown[]) => h.beginTotpChange(...a),
  finishTotpChange: (...a: unknown[]) => h.finishTotpChange(...a),
}));

beforeAll(async () => {
  await Promise.all([import("../totp/TotpSetupDialog"), import("../qr")]);
}, 30_000);

vi.mock("../stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

const flush = () => new Promise<void>((r) => setImmediate(r));

describe("TelegramPanel", () => {
  let clipboardWrite: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    h.getTelegramPairing.mockReset();
    h.createTelegramPairCode.mockReset();
    h.cancelTelegramPairCode.mockReset();
    h.confirmTelegramPairing.mockReset();
    h.confirmMattermostPairing.mockReset();
    h.unpairTelegram.mockReset();
    h.unpairMattermost.mockReset();
    h.setTelegramNotices.mockReset();
    h.testTelegramNotice.mockReset();
    h.beginTotpChange.mockReset();
    h.finishTotpChange.mockReset();
    h.withStepUp.mockReset().mockImplementation((fn: () => Promise<unknown>) => fn());
    clipboardWrite = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText: clipboardWrite } });
    vi.stubGlobal("document", {
      activeElement: null,
      querySelector: () => null,
      querySelectorAll: () => [],
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  function mount(opts: { autoFocus?: boolean } = {}) {
    const root = createNode("root");
    const onFlash = vi.fn();
    const dispose = render(() => createComponent(TelegramPanel as any, { onFlash, autoFocus: opts.autoFocus ?? true }) as any, root);
    const btn = (label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;
    return { root, onFlash, dispose, btn };
  }

  const pairedWith = (notices: object) => ({
    available: true,
    paired: true,
    totpEnabled: true,
    bots: ["k9w_bot"],
    pairing: { username: "alice", tgUserId: 700, tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
    notices,
  });

  it("switches security messages off with a step-up, on again, and sends a test message", async () => {
    h.getTelegramPairing.mockResolvedValueOnce(pairedWith({ security: true, available: true })).mockResolvedValue(pairedWith({ security: false, available: true }));
    const t = mount();
    await flush();
    expect(textOf(t.root)).toContain("Security messages: on");
    h.setTelegramNotices.mockResolvedValueOnce({ security: false, available: true });
    t.btn("Turn off").props.onClick();
    await flush();
    expect(h.withStepUp).toHaveBeenCalledOnce();
    expect(h.setTelegramNotices).toHaveBeenLastCalledWith(false);
    expect(textOf(t.root)).toContain("Security messages: off");

    h.testTelegramNotice.mockResolvedValueOnce(undefined);
    t.btn("Send a test message").props.onClick();
    await flush();
    expect(t.onFlash).toHaveBeenLastCalledWith("Test message sent: look at your private chat with the bot", "ok");
    expect(textOf(t.root)).not.toContain("Test message sent");
    h.testTelegramNotice.mockRejectedValueOnce(new ApiError(429, "rate_limited", "too many test messages; wait a minute"));
    t.btn("Send a test message").props.onClick();
    await flush();
    expect(t.onFlash).toHaveBeenLastCalledWith("too many test messages: wait a minute, then try again", "err");

    h.getTelegramPairing.mockResolvedValue(pairedWith({ security: true, available: true }));
    h.setTelegramNotices.mockResolvedValueOnce({ security: true, available: true });
    t.btn("Turn on").props.onClick();
    await flush();
    expect(h.setTelegramNotices).toHaveBeenLastCalledWith(true);
    expect(textOf(t.root)).toContain("Security messages: on");
    t.dispose();
  });

  it("keeps the switch on when the step-up is cancelled, and says why nothing can be sent", async () => {
    h.getTelegramPairing.mockResolvedValue(pairedWith({ security: true, available: false, reason: "no Telegram bot is configured on this server" }));
    const t = mount();
    await flush();
    expect(textOf(t.root)).toContain("no Telegram bot is configured on this server");
    expect(t.btn("Send a test message").props.disabled).toBe(true);
    h.withStepUp.mockRejectedValueOnce(new ApiError(401, "stepup_required", "verify again"));
    t.btn("Turn off").props.onClick();
    await flush();
    expect(textOf(t.root)).toContain("Security messages: on");
    expect(textOf(t.root)).not.toContain("verify again");
    t.dispose();
  });

  it("walks through unavailable, TOTP notice, code generation, copy, polling, claim confirm, paired, and unpair", async () => {
    // 1. Unavailable state + initial loading (no Modal / Close button)
    let resolveInit!: (v: any) => void;
    h.getTelegramPairing.mockReturnValueOnce(new Promise((r) => (resolveInit = r)));
    const t0 = mount();
    expect(textOf(t0.root)).toContain("Loading");
    expect(findAll(t0.root, "button").some((b) => textOf(b).includes("Close"))).toBe(false);
    resolveInit({ available: false, paired: false, totpEnabled: false, bots: [] });
    await flush();
    expect(textOf(t0.root)).toContain("not available on this server");
    t0.dispose();

    // 2. Full lifecycle: unpaired (no TOTP, no bots) -> Set up authenticator button works -> generate -> copy -> poll -> claimed -> confirm -> paired -> unpair
    h.getTelegramPairing.mockResolvedValueOnce({ available: true, paired: false, totpEnabled: false, bots: [] });
    const t = mount();
    await flush();
    expect(textOf(t.root)).toContain("Set up authenticator");
    expect(textOf(t.root)).not.toContain("Enroll TOTP");
    expect(textOf(t.root)).toContain("the k9w Telegram bot");

    // Clicking Set up authenticator opens the TOTP setup dialog and reloads Telegram status on completion
    h.beginTotpChange.mockResolvedValueOnce({
      secret: "JBSWY3DPEHPK3PXP",
      otpauthUrl: "otpauth://totp/k9w:alice?secret=JBSWY3DPEHPK3PXP&issuer=k9w",
      pending: "v1:tg-totp",
    });
    h.finishTotpChange.mockResolvedValueOnce(undefined);
    h.getTelegramPairing.mockResolvedValueOnce({ available: true, paired: false, totpEnabled: true, bots: [] });
    t.btn("Set up authenticator").props.onClick();
    await vi.waitFor(() => expect(textOf(t.root)).toContain("JBSW Y3DP EHPK 3PXP"));
    findAll(t.root, "input")
      .find((i) => i.props.id === "totp-change-code")!
      .props.onInput({ currentTarget: { value: "123456" } });
    await vi.waitFor(() => expect(h.finishTotpChange).toHaveBeenCalledWith("v1:tg-totp", "123456", false));
    await flush();
    expect(t.onFlash).toHaveBeenCalledWith("Authenticator app set up", "ok");
    expect(textOf(t.root)).not.toContain("Set up authenticator");

    h.createTelegramPairCode.mockResolvedValueOnce({ code: "ABCD-1234", expiresAt: "2030-01-01T00:10:00Z" });
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: ["k9w_bot"],
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: false },
    });
    const genBtn = t.btn("Generate pairing code");
    const pGen = genBtn.props.onClick();
    // Second click while busy ignored
    genBtn.props.onClick();
    await pGen;
    await flush();

    expect(textOf(t.root)).toContain("/pair ABCD-1234");
    expect(textOf(t.root)).toContain("@k9w_bot");
    expect(textOf(t.root)).toContain("Waiting for Telegram confirmation");

    // Copy success then copy failure
    await t.btn("Copy").props.onClick();
    expect(clipboardWrite).toHaveBeenCalledWith("/pair ABCD-1234");
    expect(textOf(t.root)).toContain("<Copied>");
    clipboardWrite.mockRejectedValueOnce(new Error("no clipboard"));
    await t.btn("Copied").props.onClick();
    expect(textOf(t.root)).toContain("<Copy>");

    // Background poll fails quietly, then next poll sees claimed by Telegram user
    h.getTelegramPairing.mockRejectedValueOnce(new Error("transient"));
    await vi.advanceTimersByTimeAsync(2000);
    expect(textOf(t.root)).not.toContain("transient");

    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: ["k9w_bot"],
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: true, tgUserId: 700, tgUsername: "alice_tg", tgName: "Alice" },
    });
    await vi.advanceTimersByTimeAsync(2000);
    await flush();
    expect(textOf(t.root)).toContain("Alice");
    expect(textOf(t.root)).toContain("@alice_tg");
    expect(textOf(t.root)).toContain("700");

    // Confirm claim -> paired
    h.confirmTelegramPairing.mockResolvedValueOnce({
      pairing: { username: "alice", tgUserId: 700, tgUsername: "alice_tg", tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
    });
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: ["k9w_bot"],
      pairing: { username: "alice", tgUserId: 700, tgUsername: "alice_tg", tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
    });
    await t.btn("Confirm pairing").props.onClick();
    await flush();
    expect(h.confirmTelegramPairing).toHaveBeenCalledWith(700);
    expect(t.onFlash).toHaveBeenCalledWith("Telegram account paired", "ok");
    expect(textOf(t.root)).toContain("700");

    // Unpair: open confirm, cancel, open again, confirm
    t.btn("Unpair").props.onClick();
    expect(textOf(t.root)).toContain("Unpair Telegram");
    findAll(t.root, "button")
      .find((b) => textOf(b).includes("Cancel"))!
      .props.onClick();
    t.btn("Unpair").props.onClick();
    h.unpairTelegram.mockResolvedValueOnce(undefined);
    h.getTelegramPairing.mockResolvedValueOnce({ available: true, paired: false, totpEnabled: true, bots: ["k9w_bot"] });
    await findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(h.unpairTelegram).toHaveBeenCalledTimes(1);
    expect(t.onFlash).toHaveBeenCalledWith("Telegram account unpaired", "ok");
    t.dispose();
  });

  it("stops the 2 s poll as soon as the panel unmounts", async () => {
    h.getTelegramPairing.mockResolvedValue({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: ["k9w_bot"],
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: false },
    });
    const t = mount();
    await flush();
    expect(h.getTelegramPairing).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(2000);
    expect(h.getTelegramPairing).toHaveBeenCalledTimes(2);
    t.dispose();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(h.getTelegramPairing).toHaveBeenCalledTimes(2);
  });

  it("handles active code without local text, cancel pending, step-up cancellations, and errors", async () => {
    // Active pending code from an earlier session (no local code) + cancel + regenerate
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: [],
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: false },
    });
    const t = mount();
    await flush();
    expect(textOf(t.root)).toContain("A pairing code is active");

    // Click New code button in waiting state
    h.createTelegramPairCode.mockResolvedValueOnce({ code: "NEW-9999", expiresAt: "2030-01-01T00:20:00Z" });
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: [],
      pending: { expiresAt: "2030-01-01T00:20:00Z", claimed: false },
    });
    await t.btn("New code").props.onClick();
    await flush();
    expect(textOf(t.root)).toContain("/pair NEW-9999");

    // Cancel pending error, then cancel pending success
    h.cancelTelegramPairCode.mockRejectedValueOnce(new Error("cancel failed"));
    await t.btn("Cancel").props.onClick();
    await flush();
    expect(t.onFlash).toHaveBeenLastCalledWith("cancel failed", "err");

    h.cancelTelegramPairCode.mockResolvedValueOnce(undefined);
    h.getTelegramPairing.mockResolvedValueOnce({ available: true, paired: false, totpEnabled: true, bots: [] });
    await t.btn("Cancel").props.onClick();
    await flush();
    expect(t.onFlash).toHaveBeenLastCalledWith("Pairing cancelled", "info");

    // Step-up cancelled silently on generateCode, then real error shown
    h.withStepUp.mockRejectedValueOnce(new ApiError(401, "stepup_required", "cancelled"));
    await t.btn("Generate pairing code").props.onClick();
    await flush();
    expect(textOf(t.root)).not.toContain("cancelled");

    h.withStepUp.mockRejectedValueOnce(new Error("store full"));
    await t.btn("Generate pairing code").props.onClick();
    await flush();
    expect(t.onFlash).toHaveBeenLastCalledWith("store full", "err");
    t.dispose();

    // Claimed without tgName/tgUsername -> confirm step-up cancel & error, plus cancel button on claimed
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: [],
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: true, tgUserId: 800 },
    });
    const t2 = mount();
    await flush();
    expect(textOf(t2.root)).toContain("800");
    h.withStepUp.mockRejectedValueOnce(new ApiError(401, "stepup_required", "cancelled"));
    await t2.btn("Confirm pairing").props.onClick();
    await flush();
    h.withStepUp.mockRejectedValueOnce(new Error("mismatch"));
    await t2.btn("Confirm pairing").props.onClick();
    await flush();
    expect(t2.onFlash).toHaveBeenLastCalledWith("mismatch", "err");
    h.cancelTelegramPairCode.mockResolvedValueOnce(undefined);
    h.getTelegramPairing.mockResolvedValueOnce({ available: true, paired: false, totpEnabled: true, bots: [] });
    await t2.btn("Cancel").props.onClick();
    await flush();
    t2.dispose();

    // Paired without tgName/tgUsername -> unpair error
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: [],
      pairing: { username: "bob", tgUserId: 900, pairedAt: "2030-01-01T00:00:00Z" },
    });
    const t3 = mount();
    await flush();
    t3.btn("Unpair").props.onClick();
    h.unpairTelegram.mockRejectedValueOnce(new Error("unpair boom"));
    await findAll(t3.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(t3.onFlash).toHaveBeenLastCalledWith("unpair boom", "err");
    t3.dispose();

    // Initial load failure & unmount during pending async calls
    h.getTelegramPairing.mockRejectedValueOnce(new Error("load boom"));
    const t4 = mount();
    await flush();
    expect(textOf(t4.root)).toContain("load boom");
    t4.dispose();

    // Unmount while initial load is in flight (alive=false branches)
    let holdLoad!: (v: any) => void;
    let rejectLoad!: (e: any) => void;
    h.getTelegramPairing.mockReturnValueOnce(new Promise((r) => (holdLoad = r)));
    const t5 = mount();
    t5.dispose();
    holdLoad({ available: true, paired: false, totpEnabled: true, bots: [] });
    await flush();

    h.getTelegramPairing.mockReturnValueOnce(new Promise((_r, j) => (rejectLoad = j)));
    const t6 = mount();
    t6.dispose();
    rejectLoad(new Error("late err"));
    await flush();

    // Unmount during each mutating action (alive=false branches)
    h.getTelegramPairing.mockResolvedValue({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: [],
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: true, tgUserId: 700 },
    });
    const t7 = mount();
    await flush();
    let resAction!: (v: any) => void;
    h.confirmTelegramPairing.mockReturnValueOnce(new Promise((r) => (resAction = r)));
    const p1 = t7.btn("Confirm pairing").props.onClick();
    t7.dispose();
    resAction({});
    await p1;

    const t8 = mount();
    await flush();
    h.cancelTelegramPairCode.mockReturnValueOnce(new Promise((r) => (resAction = r)));
    const p2 = t8.btn("Cancel").props.onClick();
    t8.dispose();
    resAction(undefined);
    await p2;

    h.getTelegramPairing.mockResolvedValue({ available: true, paired: false, totpEnabled: true, bots: [] });
    const t9 = mount();
    await flush();
    h.createTelegramPairCode.mockReturnValueOnce(new Promise((r) => (resAction = r)));
    const p3 = t9.btn("Generate pairing code").props.onClick();
    t9.dispose();
    resAction({ code: "X", expiresAt: "2030-01-01T00:00:00Z" });
    await p3;

    h.getTelegramPairing.mockResolvedValue({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: [],
      pairing: { username: "bob", tgUserId: 900, pairedAt: "2030-01-01T00:00:00Z" },
    });
    const t10 = mount();
    await flush();
    t10.btn("Unpair").props.onClick();
    h.unpairTelegram.mockReturnValueOnce(new Promise((r) => (resAction = r)));
    const p4 = findAll(t10.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    t10.dispose();
    resAction(undefined);
    await p4;
  });

  it("shows Mattermost-compatible pairing state, pair CODE DM instructions, copy DM, and unpair with step-up", async () => {
    // 1) Unpaired Telegram + unpaired Mattermost: shows pair CODE DM instructions and Copy DM works + handles clipboard error.
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: ["k9w_bot"],
      mattermost: { paired: false },
    });
    const t = mount();
    await flush();
    expect(textOf(t.root)).toContain("Mattermost-compatible");
    expect(textOf(t.root)).toContain("pair &lt;code&gt;");

    h.createTelegramPairCode.mockResolvedValueOnce({ code: "MMCD-5678", expiresAt: "2030-01-01T00:10:00Z" });
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: ["k9w_bot"],
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: false },
      mattermost: { paired: false },
    });
    await t.btn("Generate pairing code").props.onClick();
    await flush();
    expect(textOf(t.root)).toContain("pair MMCD-5678");
    const copyMmBtn = findAll(t.root, "button").find((b) => b.props["data-act"] === "copy-mm")!;
    await copyMmBtn.props.onClick();
    expect(clipboardWrite).toHaveBeenCalledWith("pair MMCD-5678");
    expect(textOf(t.root)).toContain("<Copied DM>");
    clipboardWrite.mockRejectedValueOnce(new Error("no clipboard"));
    await copyMmBtn.props.onClick();
    expect(textOf(t.root)).toContain("<Copy DM>");
    t.dispose();

    // 2) Telegram already paired, Mattermost unpaired -> generate code, poll until paired, then unpair Mattermost-compatible.
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: ["k9w_bot"],
      pairing: { username: "alice", tgUserId: 700, tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
      mattermost: { paired: false },
    });
    const t2 = mount();
    await flush();
    const genMm = findAll(t2.root, "button").find((b) => b.props["data-act"] === "gen-mm-code")!;
    h.createTelegramPairCode.mockResolvedValueOnce({ code: "PAIR-MM01", expiresAt: "2030-01-01T00:10:00Z" });
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: ["k9w_bot"],
      pairing: { username: "alice", tgUserId: 700, tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: false },
      mattermost: { paired: false },
    });
    await genMm.props.onClick();
    await flush();
    expect(textOf(t2.root)).toContain("pair PAIR-MM01");
    expect(textOf(t2.root)).toContain("Waiting for Mattermost-compatible pairing");

    // Next 2 s poll sees Mattermost paired -> stops polling and shows username + Unpair button.
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: ["k9w_bot"],
      pairing: { username: "alice", tgUserId: 700, tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
      mattermost: { paired: true, username: "alice_mm", pairedAt: "2030-01-01T00:05:00Z" },
    });
    await vi.advanceTimersByTimeAsync(2000);
    await flush();
    expect(textOf(t2.root)).toContain("@alice_mm");

    // Cancel unpair confirm, then step-up cancel quietly, then confirm unpair -> calls unpairMattermost via withStepUp.
    const unpairMmBtn = () => findAll(t2.root, "button").find((b) => b.props["data-act"] === "unpair-mm")!;
    unpairMmBtn().props.onClick();
    expect(textOf(t2.root)).toContain("Unpair Mattermost-compatible");
    findAll(t2.root, "button")
      .find((b) => textOf(b).includes("Cancel"))!
      .props.onClick();

    unpairMmBtn().props.onClick();
    h.withStepUp.mockRejectedValueOnce(new ApiError(401, "stepup_required", "verify"));
    await findAll(t2.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t2.root)).not.toContain("verify");

    unpairMmBtn().props.onClick();
    h.unpairMattermost.mockResolvedValueOnce(undefined);
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: ["k9w_bot"],
      pairing: { username: "alice", tgUserId: 700, tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
      mattermost: { paired: false },
    });
    await findAll(t2.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(h.unpairMattermost).toHaveBeenCalledTimes(1);
    expect(t2.onFlash).toHaveBeenCalledWith("Mattermost-compatible account unpaired", "ok");
    t2.dispose();

    // 3) Mattermost paired without username while Telegram unavailable + unmount during unpair
    h.getTelegramPairing.mockResolvedValueOnce({
      available: false,
      paired: false,
      totpEnabled: true,
      bots: [],
      mattermost: { paired: true },
    });
    const t3 = mount();
    await flush();
    expect(textOf(t3.root)).not.toContain("not available on this server");
    const u3 = findAll(t3.root, "button").find((b) => b.props["data-act"] === "unpair-mm")!;
    u3.props.onClick();
    let resMm!: (v: any) => void;
    h.unpairMattermost.mockReturnValueOnce(new Promise((r) => (resMm = r)));
    const pMm = findAll(t3.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    t3.dispose();
    resMm(undefined);
    await pMm;

    // 4) Mattermost-only bots (bots: [], mmBots: ["bot_k9w"]): generate code -> claimed in MM DM ->
    //    step-up cancel quietly -> confirm via POST /api/auth/telegram/confirm { mmUserId } -> paired + notices.
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: [],
      mmBots: ["bot_k9w"],
      mattermost: { paired: false },
    });
    const t4 = mount();
    await flush();
    expect(textOf(t4.root)).toContain("@bot_k9w");
    const genMmOnly = findAll(t4.root, "button").find((b) => b.props["data-act"] === "gen-mm-code")!;
    h.createTelegramPairCode.mockResolvedValueOnce({ code: "ONLY-MM01", expiresAt: "2030-01-01T00:10:00Z" });
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: [],
      mmBots: ["bot_k9w"],
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: false },
      mattermost: { paired: false },
    });
    await genMmOnly.props.onClick();
    await flush();
    expect(textOf(t4.root)).toContain("pair ONLY-MM01");
    expect(textOf(t4.root)).not.toContain("/pair ONLY-MM01");
    expect(textOf(t4.root)).toContain("Waiting for Mattermost-compatible pairing");

    // Poll sees Mattermost claim -> shows claimed account & Confirm button (not Telegram claim box).
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: [],
      mmBots: ["bot_k9w"],
      pending: {
        expiresAt: "2030-01-01T00:10:00Z",
        claimed: true,
        channel: "mattermost",
        mmUserId: "mmuser00000000000000000001",
        mmUsername: "alice_mm",
      },
      mattermost: { paired: false },
    });
    await vi.advanceTimersByTimeAsync(2000);
    await flush();
    expect(textOf(t4.root)).toContain("@alice_mm");
    expect(textOf(t4.root)).toContain("mmuser00000000000000000001");
    const confirmMmBtn = findAll(t4.root, "button").find((b) => b.props["data-act"] === "confirm-mm")!;

    // Step-up cancel quietly leaves pending claim in place
    h.withStepUp.mockRejectedValueOnce(new ApiError(401, "stepup_required", "cancelled"));
    await confirmMmBtn.props.onClick();
    await flush();
    expect(textOf(t4.root)).not.toContain("cancelled");

    // Confirm succeeds -> paired state shows username, userId, pairedAt, and security notices!
    h.confirmMattermostPairing.mockResolvedValueOnce({
      pairing: { username: "alice", tgUserId: 0, pairedAt: "", mmUserId: "mmuser00000000000000000001", mmUsername: "alice_mm", mmPairedAt: "2030-01-01T00:05:00Z" },
    });
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: [],
      mmBots: ["bot_k9w"],
      mattermost: { paired: true, userId: "mmuser00000000000000000001", username: "alice_mm", pairedAt: "2030-01-01T00:05:00Z" },
      notices: { security: true, available: true },
    });
    await confirmMmBtn.props.onClick();
    await flush();
    expect(h.confirmMattermostPairing).toHaveBeenCalledWith("mmuser00000000000000000001");
    expect(t4.onFlash).toHaveBeenCalledWith("Mattermost-compatible account paired", "ok");
    expect(textOf(t4.root)).toContain("mmuser00000000000000000001");
    expect(textOf(t4.root)).toContain("Security messages: on");
    t4.dispose();

    // 5) MM claim without username + Cancel + unmount during confirmMmClaim
    h.getTelegramPairing.mockResolvedValue({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: [],
      mmBots: ["bot_k9w"],
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: true, channel: "mattermost", mmUserId: "mmuser2" },
      mattermost: { paired: false },
    });
    const t5 = mount();
    await flush();
    expect(textOf(t5.root)).toContain("mmuser2");
    h.cancelTelegramPairCode.mockResolvedValueOnce(undefined);
    const cancelMmBtn = findAll(t5.root, "button").find((b) => b.props["data-act"] === "cancel-mm")!;
    await cancelMmBtn.props.onClick();
    await flush();
    let resConfirm!: (v: any) => void;
    h.confirmMattermostPairing.mockReturnValueOnce(new Promise((r) => (resConfirm = r)));
    const pC = findAll(t5.root, "button").find((b) => b.props["data-act"] === "confirm-mm")!.props.onClick();
    t5.dispose();
    resConfirm({});
    await pC;
  });
});
