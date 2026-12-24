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
    expect(textOf(t.root)).toContain("Security messages");
    expect(textOf(t.root)).toContain("Status: on");
    h.setTelegramNotices.mockResolvedValueOnce({ security: false, available: true });
    t.btn("Turn off").props.onClick();
    await flush();
    expect(h.withStepUp).toHaveBeenCalledOnce();
    expect(h.setTelegramNotices).toHaveBeenLastCalledWith(false);
    expect(textOf(t.root)).toContain("Status: off");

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
    expect(textOf(t.root)).toContain("Status: on");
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
    expect(textOf(t.root)).toContain("Status: on");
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

    expect(textOf(t.root)).toContain("ABCD-1234");
    expect(textOf(t.root)).toContain("@k9w_bot");
    expect(textOf(t.root)).toContain("Waiting for pairing confirmation");

    // Copy bare code from Pairing code block, then copy failure
    const copyCodeBtn = () => findAll(t.root, "button").find((b) => b.props["data-act"] === "copy-code")!;
    await copyCodeBtn().props.onClick();
    expect(clipboardWrite).toHaveBeenCalledWith("ABCD-1234");
    expect(textOf(copyCodeBtn())).toContain("<Copied>");
    clipboardWrite.mockRejectedValueOnce(new Error("no clipboard"));
    await copyCodeBtn().props.onClick();
    expect(textOf(copyCodeBtn())).toContain("<Copy>");

    // Copy Telegram /pair command from Telegram card, then copy failure
    const copyTgBtn = () => findAll(t.root, "button").find((b) => b.props["data-act"] === "copy-tg")!;
    await copyTgBtn().props.onClick();
    expect(clipboardWrite).toHaveBeenCalledWith("/pair ABCD-1234");
    expect(textOf(copyTgBtn())).toContain("<Copied command>");
    clipboardWrite.mockRejectedValueOnce(new Error("no clipboard"));
    await copyTgBtn().props.onClick();
    expect(textOf(copyTgBtn())).toContain("<Copy /pair command>");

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
    expect(textOf(t.root)).toContain("NEW-9999");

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
    expect(textOf(t.root)).toContain("MMCD-5678");
    const copyMmBtn = () => findAll(t.root, "button").find((b) => b.props["data-act"] === "copy-mm")!;
    await copyMmBtn().props.onClick();
    expect(clipboardWrite).toHaveBeenCalledWith("pair MMCD-5678");
    expect(textOf(copyMmBtn())).toContain("<Copied command>");
    clipboardWrite.mockRejectedValueOnce(new Error("no clipboard"));
    await copyMmBtn().props.onClick();
    expect(textOf(copyMmBtn())).toContain("<Copy pair command>");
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
    expect(textOf(t2.root)).toContain("PAIR-MM01");
    expect(textOf(t2.root)).toContain("Waiting for pairing confirmation");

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
    expect(textOf(t4.root)).toContain("ONLY-MM01");
    expect(textOf(t4.root)).not.toContain("/pair ONLY-MM01");
    expect(textOf(t4.root)).toContain("Waiting for pairing confirmation");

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
    expect(textOf(t4.root)).toContain("Security messages");
    expect(textOf(t4.root)).toContain("Status: on");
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

  it("orders Pairing code -> Telegram -> Mattermost-compatible -> Security messages, shows the code once, and highlights bot names", async () => {
    // 1) Active pairing code with Telegram paired and Mattermost-compatible unpaired:
    //    section order is Pairing code -> Apps (Telegram, then Mattermost-compatible) -> Security messages.
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: ["tg_ops_bot"],
      mmBots: ["mm_ops_bot"],
      pairing: { username: "alice", tgUserId: 700, tgUsername: "alice_tg", tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
      mattermost: { paired: false },
      notices: { security: true, available: true },
    });
    const t = mount();
    await flush();

    // Generate a pairing code while Telegram is paired and Mattermost-compatible is unpaired.
    h.createTelegramPairCode.mockResolvedValueOnce({ code: "ONCE-4242", expiresAt: "2030-01-01T00:10:00Z" });
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: ["tg_ops_bot"],
      mmBots: ["mm_ops_bot"],
      pairing: { username: "alice", tgUserId: 700, tgUsername: "alice_tg", tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: false },
      mattermost: { paired: false },
      notices: { security: true, available: true },
    });
    await findAll(t.root, "button")
      .find((b) => b.props["data-act"] === "gen-mm-code")!
      .props.onClick();
    await flush();

    // Intro sits at the top, followed by Pairing code -> Apps (Telegram, then Mattermost-compatible) -> Security messages
    const intro = findAll(t.root, "p").find((p) => String(p.props.class ?? "").includes("tgpair-intro"))!;
    expect(textOf(intro)).toContain("Telegram");
    const sections = findAll(t.root, "section").map((s) => s.props.id);
    expect(sections).toEqual(["profile-chat-code", "profile-chat-apps", "profile-chat-security"]);

    // Inside Apps: Telegram card comes before Mattermost-compatible card
    const cards = findAll(t.root, "div").filter((d) => d.props["data-channel"]);
    expect(cards.map((c) => c.props["data-channel"])).toEqual(["telegram", "mattermost"]);
    expect(findAll(t.root, "h3").map((h3) => textOf(h3))).toEqual(["Telegram", "Mattermost-compatible"]);

    // In document order after the intro line: code -> Telegram card -> Mattermost-compatible card -> Security messages
    const fullText = textOf(t.root);
    const afterIntro = fullText.slice(textOf(intro).length);
    const codePos = afterIntro.indexOf("ONCE-4242");
    const tgPos = afterIntro.indexOf("Telegram");
    const mmPos = afterIntro.indexOf("Mattermost-compatible");
    const secPos = afterIntro.indexOf("Security messages");
    expect(codePos).toBeGreaterThan(-1);
    expect(codePos).toBeLessThan(tgPos);
    expect(tgPos).toBeLessThan(mmPos);
    expect(mmPos).toBeLessThan(secPos);

    // Code appears ONCE in the entire panel (only in [data-pair-code]), and no cross-references like "code above"
    expect(fullText.split("ONCE-4242").length - 1).toBe(1);
    expect(fullText.toLowerCase()).not.toContain("code above");
    const pairCodes = findAll(t.root, "code").filter((c) => c.props["data-pair-code"] !== undefined);
    expect(pairCodes).toHaveLength(1);
    expect(textOf(pairCodes[0]!)).toBe("ONCE-4242");

    // Both cards use the shared .tgpair-dl label column layout
    const tgCard = cards[0]!;
    const mmCard = cards[1]!;
    expect(findAll(tgCard, "dl").some((d) => d.props.class === "tgpair-dl")).toBe(true);
    expect(findAll(mmCard, "dl").some((d) => d.props.class === "tgpair-dl")).toBe(true);
    expect(textOf(tgCard)).toContain("Status:");
    expect(textOf(tgCard)).toContain("Linked:");
    expect(findAll(tgCard, "button").some((b) => b.props["data-act"] === "unpair-tg")).toBe(true);
    expect(textOf(mmCard)).toContain("Status:");
    expect(textOf(mmCard)).toContain("Not paired");
    expect(textOf(mmCard)).toContain("direct message");
    expect(textOf(mmCard)).not.toContain("/pair");

    // Security messages says which bot it uses (Telegram only here) with .bot-name
    const secSection = findAll(t.root, "section").find((s) => s.props.id === "profile-chat-security")!;
    expect(textOf(secSection)).toContain("Sent via @tg_ops_bot (Telegram)");
    expect(textOf(secSection)).not.toContain("@mm_ops_bot");

    // Every bot handle uses .bot-name; user handles (@alice_tg) do NOT
    const botSpans = findAll(t.root, "span").filter((s) => s.props.class === "bot-name");
    expect(botSpans.length).toBeGreaterThanOrEqual(3);
    expect(botSpans.map((s) => textOf(s))).toContain("@tg_ops_bot");
    expect(botSpans.map((s) => textOf(s))).toContain("@mm_ops_bot");
    expect(botSpans.map((s) => textOf(s))).not.toContain("@alice_tg");
    t.dispose();

    // 2) Both apps unpaired with an active pairing code:
    //    code appears once above both cards, each card shows only its own step.
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: ["tg_a", "@tg_b"],
      mmBots: ["mm_a"],
      mattermost: { paired: false },
    });
    const t2 = mount();
    await flush();
    h.createTelegramPairCode.mockResolvedValueOnce({ code: "BOTH-7777", expiresAt: "2030-01-01T00:10:00Z" });
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: false,
      totpEnabled: true,
      bots: ["tg_a", "@tg_b"],
      mmBots: ["mm_a"],
      pending: { expiresAt: "2030-01-01T00:10:00Z", claimed: false },
      mattermost: { paired: false },
    });
    await findAll(t2.root, "button")
      .find((b) => b.props["data-act"] === "gen-tg-code")!
      .props.onClick();
    await flush();

    const bothText = textOf(t2.root);
    expect(bothText.split("BOTH-7777").length - 1).toBe(1);
    expect(bothText.toLowerCase()).not.toContain("code above");
    const cards2 = findAll(t2.root, "div").filter((d) => d.props["data-channel"]);
    expect(textOf(cards2[0]!)).toContain("/pair &lt;code&gt;");
    expect(textOf(cards2[0]!)).toContain("@tg_a");
    expect(textOf(cards2[0]!)).toContain("@tg_b");
    expect(textOf(cards2[0]!)).not.toContain("@mm_a");
    expect(textOf(cards2[1]!)).toContain("pair &lt;code&gt;");
    expect(textOf(cards2[1]!)).toContain("@mm_a");
    expect(textOf(cards2[1]!)).not.toContain("@tg_a");
    t2.dispose();

    // 3) Both apps paired: Security messages lists both bots with .bot-name, and both cards have their own Unpair button.
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: ["tg_bot"],
      mmBots: ["mm_bot"],
      pairing: { username: "alice", tgUserId: 700, tgUsername: "alice_tg", tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
      mattermost: { paired: true, userId: "mm1", username: "alice_mm", pairedAt: "2030-01-01T00:02:00Z" },
      notices: { security: true, available: true },
    });
    const t3 = mount();
    await flush();
    expect(findAll(t3.root, "section").map((s) => s.props.id)).toEqual(["profile-chat-apps", "profile-chat-security"]);
    const sec3 = findAll(t3.root, "section").find((s) => s.props.id === "profile-chat-security")!;
    expect(textOf(sec3)).toContain("Sent via @tg_bot (Telegram) and @mm_bot (Mattermost-compatible)");
    const secBotSpans = findAll(sec3, "span").filter((s) => s.props.class === "bot-name");
    expect(secBotSpans.map((s) => textOf(s))).toEqual(["@tg_bot", "@mm_bot"]);
    const cards3 = findAll(t3.root, "div").filter((d) => d.props["data-channel"]);
    expect(findAll(cards3[0]!, "button").some((b) => b.props["data-act"] === "unpair-tg")).toBe(true);
    expect(findAll(cards3[1]!, "button").some((b) => b.props["data-act"] === "unpair-mm")).toBe(true);
    t3.dispose();

    // 4) Paired without configured bot names: Security messages uses clean fallback wording without repeating the app name.
    h.getTelegramPairing.mockResolvedValueOnce({
      available: true,
      paired: true,
      totpEnabled: true,
      bots: [],
      mmBots: [],
      pairing: { username: "alice", tgUserId: 700, tgName: "Alice", pairedAt: "2030-01-01T00:01:00Z" },
      mattermost: { paired: true, userId: "mm1", username: "alice_mm", pairedAt: "2030-01-01T00:02:00Z" },
      notices: { security: true, available: false, reason: "no bot is configured" },
    });
    const t4 = mount();
    await flush();
    const sec4 = findAll(t4.root, "section").find((s) => s.props.id === "profile-chat-security")!;
    expect(textOf(sec4)).toContain("Sent via the Telegram bot and the Mattermost-compatible bot");
    expect(textOf(sec4)).not.toContain("(Telegram)");
    expect(textOf(sec4)).not.toContain("(Mattermost-compatible)");
    t4.dispose();
  });

  const withNotices = () => pairedWith({ security: true, available: false });

  it("writes results and failures in the panel when there is no toast", async () => {
    h.getTelegramPairing.mockResolvedValue(pairedWith({ security: true, available: true }));
    const root = createNode("root");
    const dispose = render(() => createComponent(TelegramPanel as any, {}) as any, root);
    await flush();
    const btn = () => findAll(root, "button").find((b) => textOf(b).includes("Send a test message"))!;
    const line = (cls: string) => findAll(root, "div").filter((d) => d.props.class === cls).map(textOf).join();
    h.testTelegramNotice.mockResolvedValueOnce(undefined);
    btn().props.onClick();
    await flush();
    expect(line("auth-notice")).toContain("Test message sent");
    h.testTelegramNotice.mockRejectedValueOnce(new ApiError(500, "internal", "bot is down"));
    btn().props.onClick();
    await flush();
    expect(line("auth-err")).toContain("bot is down");
    dispose();
  });

  it("gives no reason of its own when nothing can be sent", async () => {
    h.getTelegramPairing.mockResolvedValue(withNotices());
    const t = mount();
    await flush();
    expect(textOf(t.root)).toContain("Nothing can be sent now: no chat bot is available.");
    t.dispose();
  });

  it.each([
    ["switching the messages off", () => h.setTelegramNotices, "Turn off"],
    ["a test message", () => h.testTelegramNotice, "Send a test message"],
  ])("says nothing about %s once the panel is gone", async (_name, call, label) => {
    h.getTelegramPairing.mockResolvedValue(pairedWith({ security: true, available: true }));
    const t = mount();
    await flush();
    let done!: (v: unknown) => void;
    call().mockReturnValueOnce(new Promise((r) => (done = r)));
    t.btn(label).props.onClick();
    t.dispose();
    done({ security: false, available: true });
    await flush();
    expect(t.onFlash).not.toHaveBeenCalled();
  });

  it("goes back to the panel when the authenticator setup is cancelled", async () => {
    h.getTelegramPairing.mockResolvedValue({ available: true, paired: false, totpEnabled: false, bots: ["k9w_bot"] });
    h.beginTotpChange.mockReturnValue(new Promise(() => {}));
    const t = mount();
    await flush();
    t.btn("Set up authenticator").props.onClick();
    await vi.waitFor(() => expect(textOf(t.root)).toContain("Generating…"));
    const overlay = findAll(t.root, "div").find((d) => d.props["data-modal"] === "")!;
    (overlay.props.onMouseDown ?? overlay.props["on:mousedown"])({ target: overlay, preventDefault() {} });
    expect(textOf(t.root)).not.toContain("Generating…");
    t.dispose();
  });
  it("shows a dash when the server gives no time of pairing", async () => {
    h.getTelegramPairing.mockResolvedValue({ ...pairedWith({ security: true, available: true }), pairing: { username: "alice", tgUserId: 700, tgName: "Alice" } });
    const t = mount();
    await flush();
    const dts = findAll(t.root, "dt").map((n) => textOf(n));
    expect(textOf(findAll(t.root, "dd")[dts.indexOf("Linked:")]!)).toBe("—");
    t.dispose();
  });

  it.each([
    ["takes the focus back", false],
    ["leaves the focus to a dialog that is open", true],
  ])("after the authenticator setup %s", async (_name, dialog) => {
    h.getTelegramPairing.mockResolvedValue({ available: true, paired: false, totpEnabled: false, bots: ["k9w_bot"] });
    h.beginTotpChange.mockResolvedValue({ secret: "KRSXG5CTMVRXEZLU", otpauthUrl: "otpauth://totp/k9w:alice?secret=KRSXG5CTMVRXEZLU", pending: "v1:p" });
    h.finishTotpChange.mockResolvedValue({});
    const t = mount();
    await flush();
    const body = findAll(t.root, "div").find((d) => d.props.id === "profile-telegram")!;
    const focus = vi.spyOn(body, "focus");
    t.btn("Set up authenticator").props.onClick();
    await vi.waitFor(() => expect(textOf(t.root)).not.toContain("Generating…"));
    if (dialog) (document as unknown as { querySelector: () => unknown }).querySelector = () => ({});
    const code = findAll(t.root, "input").find((i) => i.props.autocomplete === "one-time-code")!;
    (code.props.onInput as (e: unknown) => void)({ currentTarget: { value: "654321" } });
    await vi.waitFor(() => expect(t.onFlash).toHaveBeenCalledWith("Authenticator app set up", "ok"));
    await flush();
    expect(focus.mock.calls.length > 0).toBe(!dialog);
    t.dispose();
  });

});
