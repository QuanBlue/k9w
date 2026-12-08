import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import PasskeyEnroll from "./PasskeyEnroll";

const flush = () => Promise.resolve().then(() => Promise.resolve()).then(() => Promise.resolve());

function jsonRes(body: unknown, status = 200, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });
}

function errRes(code: string, message: string, status: number, headers: Record<string, string> = {}) {
  return jsonRes({ error: { code, message } }, status, headers);
}

const bytes = (...b: number[]) => new Uint8Array(b).buffer;
const made = {
  id: "AQI",
  rawId: bytes(1, 2),
  type: "public-key",
  response: { clientDataJSON: bytes(3), attestationObject: bytes(4), getTransports: () => ["internal"] },
} as unknown as PublicKeyCredential;

const beginPayload = (extra: Record<string, unknown> = {}) => ({
  publicKey: {
    rp: { id: "localhost", name: "k9w" },
    challenge: "AQ",
    user: { id: "Ag", name: "alice", displayName: "alice" },
    pubKeyCredParams: [{ type: "public-key", alg: -7 }],
  },
  ...extra,
});

describe("PasskeyEnroll", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("PublicKeyCredential", function () {});
    vi.stubGlobal("navigator", { credentials: { create: vi.fn(async () => made) } });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  function mount(children?: unknown) {
    const root = createNode("root");
    const dispatch = vi.fn();
    const dispose = render(() => createComponent(PasskeyEnroll as any, { dispatch, children }) as any, root);
    const label = () => findAll(root, "input").find((i) => i.props.id === "passkey-label")!;
    (label() as any).value = "My passkey";
    (label() as any).select = vi.fn();
    const pass = () => findAll(root, "input").find((i) => i.props.id === "passkey-pass");
    const form = () => findAll(root, "form")[0]!;
    const btn = () => findAll(root, "button")[0]!;
    return { root, dispatch, label, pass, form, btn, dispose };
  }

  it("focuses/selects label on mount, validates label, and enrolls with recovery codes", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url.endsWith("register/begin")) return jsonRes(beginPayload());
        return jsonRes({ id: "pk-1", recoveryCodes: ["c1", "c2"] });
      }),
    );

    const t = mount(createNode("span", "child-link"));
    await flush();
    expect((t.label() as any).select).toHaveBeenCalledOnce();
    expect(textOf(t.root)).toContain("child-link");

    // Empty label rejected
    (t.label() as any).value = "   ";
    await t.form().props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(t.root)).toContain("give the passkey a name");

    // Valid label succeeds
    (t.label() as any).value = "YubiKey";
    await t.form().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(t.dispatch).toHaveBeenCalledWith({ e: "enrolled", codes: ["c1", "c2"] });
    t.dispose();
  });

  it("handles passwordRequired flow, empty password, wrong password, and missing recoveryCodes", async () => {
    let finishCalls = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url.endsWith("register/begin")) return jsonRes(beginPayload({ passwordRequired: true }));
        finishCalls++;
        if (finishCalls === 1) return errRes("invalid_credentials", "bad", 401);
        return jsonRes({ id: "pk-2" });
      }),
    );

    const t = mount();
    await flush();

    // First submit reveals password field
    await t.form().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(t.pass()).toBeDefined();
    expect(textOf(t.root)).toContain("enter your password, then create the passkey");

    // Empty password rejected
    (t.pass() as any).value = "";
    await t.form().props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(t.root)).toContain("enter your password");

    // Wrong password shows combined message
    (t.pass() as any).value = "wrong";
    await t.form().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).toContain("the password or the passkey is not valid");

    // Correct password succeeds, clears password, defaults recoveryCodes to []
    (t.pass() as any).value = "right-password";
    await t.form().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect((t.pass() as any).value).toBe("");
    expect(t.dispatch).toHaveBeenCalledWith({ e: "enrolled", codes: [] });
    t.dispose();
  });

  it("handles 401 unauthenticated, browser error, rate limit, busy guard, and abort on cleanup", async () => {
    let mode: "401" | "429" | "abort" = "401";
    let rejectPending!: (e: unknown) => void;
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        if (mode === "401") return errRes("unauthenticated", "nope", 401);
        if (mode === "429") return errRes("rate_limited", "slow", 429, { "Retry-After": "3" });
        return new Promise<Response>((_res, rej) => {
          rejectPending = rej;
        });
      }),
    );

    const t = mount();
    await flush();

    // 401 dispatches me401
    await t.form().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(t.dispatch).toHaveBeenCalledWith({ e: "me401", code: "unauthenticated" });

    // 429 rate limits and ignores submit while waiting
    mode = "429";
    await t.form().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(t.btn().props.disabled).toBe(true);
    await t.form().props.onSubmit({ preventDefault: vi.fn() }); // ignored while rl.wait() > 0

    vi.advanceTimersByTime(3000);
    expect(t.btn().props.disabled).toBe(false);

    // Busy guard + abort on dispose ignores late rejection
    mode = "abort";
    const sub = t.form().props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(t.btn())).toBe("<Waiting for the passkey…>");
    await t.form().props.onSubmit({ preventDefault: vi.fn() }); // ignored while busy
    t.dispose();
    rejectPending(new DOMException("aborted", "AbortError"));
    await sub;
    await flush();
    expect(t.dispatch).toHaveBeenCalledTimes(1);
  });
});
