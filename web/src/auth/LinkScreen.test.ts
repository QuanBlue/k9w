import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import LinkScreen from "./LinkScreen";

const flush = () => new Promise<void>((r) => setImmediate(r));

function jsonRes(body: unknown, status = 200, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });
}

function errRes(code: string, message: string, status: number, headers: Record<string, string> = {}) {
  return jsonRes({ error: { code, message } }, status, headers);
}

describe("LinkScreen", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.stubGlobal("location", { host: "k9w.local" });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  function mount(token = "tok-1") {
    const root = createNode("root");
    const dispatch = vi.fn();
    const dispose = render(() => createComponent(LinkScreen as any, { token, dispatch }) as any, root);
    return { root, dispatch, dispose };
  }

  it("shows checking status, then handles dead/invalid links and retry button", async () => {
    let resolveInfo!: (r: Response) => void;
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((r) => {
            resolveInfo = r;
          }),
      ),
    );
    const t = mount("bad-tok");
    expect(textOf(t.root)).toContain("Checking the link");

    resolveInfo(errRes("invalid_link", "gone", 404));
    await flush();
    expect(textOf(t.root)).toContain("This link was already used");

    const btn = findAll(t.root, "button").find((b) => textOf(b).includes("Go to sign-in"))!;
    btn.props.onClick();
    expect(t.dispatch).toHaveBeenCalledWith({ e: "retry" });
    t.dispose();
  });

  it("retries check on transient failure and honors rate limit", async () => {
    let calls = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        calls++;
        if (calls === 1) return errRes("rate_limited", "slow down", 429, { "Retry-After": "2" });
        return jsonRes({ username: "alice" }, 200);
      }),
    );
    const t = mount();
    await flush();
    expect(textOf(t.root)).toContain("Too many attempts");
    const retryBtn = findAll(t.root, "button").find((b) => textOf(b).includes("Try again"))!;
    expect(retryBtn.props.disabled).toBe(true);

    vi.advanceTimersByTime(2000);
    expect(retryBtn.props.disabled).toBe(false);
    retryBtn.props.onClick();
    await flush();
    expect(textOf(t.root)).toContain("alice");
    t.dispose();
  });

  it("validates password length/match, handles errors, and redeems successfully", async () => {
    let redeemCall = 0;
    let holdRedeem: ((r: Response) => void) | undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, init?: RequestInit) => {
        const body = init?.body ? JSON.parse(init.body as string) : {};
        if (!body.password) return jsonRes({ username: "bob" });
        redeemCall++;
        if (redeemCall === 1) return errRes("weak_password", "too common", 400);
        if (redeemCall === 2) return errRes("internal", "oops", 500);
        if (redeemCall === 3) {
          return new Promise<Response>((r) => {
            holdRedeem = r;
          });
        }
        return errRes("invalid_link", "expired", 400);
      }),
    );

    const t = mount("tok-ok");
    await flush();
    const form = findAll(t.root, "form")[0]!;
    const inputs = findAll(t.root, "input");
    const pwInput = inputs.find((i) => i.props.id === "link-new")!;
    const againInput = inputs.find((i) => i.props.id === "link-again")!;
    const submitBtn = () => findAll(t.root, "button").find((b) => b.props.type === "submit")!;

    // Too short
    (pwInput as any).value = "short";
    (againInput as any).value = "short";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(t.root)).toContain("at least 12 characters");

    // Mismatch
    (pwInput as any).value = "correct-horse-battery";
    (againInput as any).value = "different-password-1";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(t.root)).toContain("the two passwords differ");

    // weak_password error
    (againInput as any).value = "correct-horse-battery";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).toContain("too common");

    // generic error
    await form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).toContain("500 oops");

    // Busy guard + success
    const sub = form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(submitBtn())).toBe("<Saving…>");
    // Second submit while busy is ignored
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(redeemCall).toBe(3);

    holdRedeem!(jsonRes({ next: "enroll_totp", methods: { totp: false, passkey: false, recovery: false, enrolled: false, webauthn: { available: true } } }));
    await sub;
    await flush();
    expect((pwInput as any).value).toBe("");
    expect((againInput as any).value).toBe("");
    expect(t.dispatch).toHaveBeenCalledWith({
      e: "login",
      next: "enroll_totp",
      user: "bob",
      methods: { totp: false, passkey: false, recovery: false, enrolled: false, webauthn: { available: true } },
    });

    // invalid_link during redeem flips to DEAD screen
    (pwInput as any).value = "correct-horse-battery";
    (againInput as any).value = "correct-horse-battery";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).toContain("This link was already used");
    t.dispose();
  });
});
