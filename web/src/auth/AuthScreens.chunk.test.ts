// The passkey chunks of the auth screens failing to load (an update after the page was opened).
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("./webauthn", () => {
  throw new Error("chunk gone");
});
vi.mock("./PasskeyEnroll", () => {
  throw new Error("chunk gone");
});

import { chunkText } from "../components/ChunkFailed";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnrollScreen, TotpScreen } from "./AuthScreens";

const flush = async () => {
  for (let i = 0; i < 4; i++) await new Promise<void>((r) => setImmediate(r));
};
const jsonRes = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });

describe("auth screens without their passkey chunks", () => {
  beforeEach(() => {
    vi.stubGlobal("location", { host: "k9w.local" });
    vi.stubGlobal("PublicKeyCredential", function () {});
  });
  afterEach(() => vi.unstubAllGlobals());

  it("a passkey sign-in says the code cannot be loaded", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) => (url === "/api/auth/methods" ? jsonRes({ totp: true, passkey: true, recovery: true, enrolled: true, webauthn: { available: true } }) : jsonRes({}))));
    const root = createNode("root");
    const dispatch = vi.fn();
    const dispose = render(() => createComponent(TotpScreen as any, { dispatch, user: "alice" }) as any, root);
    await flush();
    findAll(root, "button").find((b) => textOf(b).includes("passkey") && b.props.class === "btn btn-primary")!.props.onClick();
    await flush();
    expect(textOf(root)).toContain(chunkText("the passkey code"));
    expect(dispatch).not.toHaveBeenCalled();
    dispose();
  });

  it("the passkey form of the enrollment says it cannot be loaded", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) =>
        url === "/api/auth/methods"
          ? jsonRes({ totp: false, passkey: false, recovery: false, enrolled: false, webauthn: { available: true } })
          : jsonRes({ secret: "JBSWY3DPEHPK3PXP", otpauthUrl: "otpauth://totp/k9w:alice?secret=JBSWY3DPEHPK3PXP" }),
      ),
    );
    const root = createNode("root");
    const dispose = render(() => createComponent(EnrollScreen as any, { dispatch: vi.fn() }) as any, root);
    await flush();
    findAll(root, "button").find((b) => textOf(b) === "Use a passkey instead")!.props.onClick();
    await flush();
    expect(textOf(root)).toContain(chunkText("the passkey form"));
    dispose();
  });
});
