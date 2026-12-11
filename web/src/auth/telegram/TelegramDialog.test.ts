import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { createComponent, createNode, findAll, render, textOf } from "../../test/renderer";
import TelegramDialog from "./TelegramDialog";

const h = vi.hoisted(() => ({
  getTelegramPairing: vi.fn(),
  createTelegramPairCode: vi.fn(),
  cancelTelegramPairCode: vi.fn(),
  confirmTelegramPairing: vi.fn(),
  unpairTelegram: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
}));

vi.mock("../../api", async (orig) => ({
  ...(await orig<typeof import("../../api")>()),
  getTelegramPairing: (...a: unknown[]) => h.getTelegramPairing(...a),
  createTelegramPairCode: (...a: unknown[]) => h.createTelegramPairCode(...a),
  cancelTelegramPairCode: (...a: unknown[]) => h.cancelTelegramPairCode(...a),
  confirmTelegramPairing: (...a: unknown[]) => h.confirmTelegramPairing(...a),
  unpairTelegram: (...a: unknown[]) => h.unpairTelegram(...a),
}));

vi.mock("../stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

const flush = () => new Promise<void>((r) => setImmediate(r));

describe("TelegramDialog", () => {
  let clipboardWrite: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    h.getTelegramPairing.mockReset();
    h.createTelegramPairCode.mockReset();
    h.cancelTelegramPairCode.mockReset();
    h.confirmTelegramPairing.mockReset();
    h.unpairTelegram.mockReset();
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

  function mount() {
    const root = createNode("root");
    const onClose = vi.fn();
    const onFlash = vi.fn();
    const dispose = render(() => createComponent(TelegramDialog as any, { onClose, onFlash }) as any, root);
    const btn = (label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;
    return { root, onClose, onFlash, dispose, btn };
  }

  it("walks through unavailable, TOTP notice, code generation, copy, polling, claim confirm, paired, and unpair", async () => {
    // 1. Unavailable state + initial loading
    let resolveInit!: (v: any) => void;
    h.getTelegramPairing.mockReturnValueOnce(new Promise((r) => (resolveInit = r)));
    const t0 = mount();
    expect(textOf(t0.root)).toContain("Loading");
    resolveInit({ available: false, paired: false, totpEnabled: false, bots: [] });
    await flush();
    expect(textOf(t0.root)).toContain("not available on this server");
    t0.btn("Close").props.onClick();
    expect(t0.onClose).toHaveBeenCalledTimes(1);
    // Pressing Escape on modal closes via onCancel
    const modal = findAll(t0.root, "div").find((d) => d.props.role === "dialog")!;
    modal.props.onKeyDown({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn(), target: modal });
    expect(t0.onClose).toHaveBeenCalledTimes(2);
    t0.dispose();

    // 2. Full lifecycle: unpaired (no TOTP, no bots) -> generate -> copy -> poll -> claimed -> confirm -> paired -> unpair
    h.getTelegramPairing.mockResolvedValueOnce({ available: true, paired: false, totpEnabled: false, bots: [] });
    const t = mount();
    await flush();
    expect(textOf(t.root)).toContain("authenticator app (TOTP)");
    expect(textOf(t.root)).toContain("the k9w Telegram bot");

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
    expect(t.onFlash).toHaveBeenCalledWith("Telegram account paired");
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
    expect(t.onFlash).toHaveBeenCalledWith("Telegram account unpaired");
    t.dispose();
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
    expect(textOf(t.root)).toContain("cancel failed");

    h.cancelTelegramPairCode.mockResolvedValueOnce(undefined);
    h.getTelegramPairing.mockResolvedValueOnce({ available: true, paired: false, totpEnabled: true, bots: [] });
    await t.btn("Cancel").props.onClick();
    await flush();
    expect(textOf(t.root)).toContain("Pairing cancelled");

    // Step-up cancelled silently on generateCode, then real error shown
    h.withStepUp.mockRejectedValueOnce(new ApiError(401, "stepup_required", "cancelled"));
    await t.btn("Generate pairing code").props.onClick();
    await flush();
    expect(textOf(t.root)).not.toContain("cancelled");

    h.withStepUp.mockRejectedValueOnce(new Error("store full"));
    await t.btn("Generate pairing code").props.onClick();
    await flush();
    expect(textOf(t.root)).toContain("store full");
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
    expect(textOf(t2.root)).toContain("mismatch");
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
    expect(textOf(t3.root)).toContain("unpair boom");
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
});
