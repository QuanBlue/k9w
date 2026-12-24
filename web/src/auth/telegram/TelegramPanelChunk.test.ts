import { afterEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../../test/renderer";
import TelegramPanel from "./TelegramPanel";

vi.mock("../../api", async (orig) => ({
  ...(await orig<typeof import("../../api")>()),
  getTelegramPairing: async () => ({ available: true, paired: false, totpEnabled: false, bots: ["k9w_bot"] }),
}));
vi.mock("../totp/TotpSetupDialog", () => {
  throw new Error("chunk is gone");
});

afterEach(() => vi.unstubAllGlobals());

describe("TelegramPanel: the setup dialog cannot be loaded", () => {
  it("says so instead of the dialog", async () => {
    vi.stubGlobal("document", { activeElement: null, querySelector: () => null, querySelectorAll: () => [], addEventListener: vi.fn(), removeEventListener: vi.fn() });
    const root = createNode("root");
    const dispose = render(() => createComponent(TelegramPanel as any, {}) as any, root);
    const setUp = () => findAll(root, "button").find((b) => textOf(b).includes("Set up"));
    await vi.waitFor(() => expect(setUp()).toBeDefined());
    setUp()!.props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain("authenticator setup dialog"));
    dispose();
  });
});
