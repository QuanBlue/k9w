import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { finishStepUp, requestStepUp, stepUpPending } from "./stepup";

const autofill = vi.hoisted(() => ({ value: "" }));

vi.mock("../test/renderer", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../test/renderer")>();
  return {
    ...actual,
    createElement: (tag: string) => {
      const n = actual.createElement(tag) as any;
      n.select = vi.fn();
      // A browser that filled the saved sign-in in before the screen got the focus.
      if (autofill.value && tag === "input") {
        n.value = autofill.value;
        n.focus = vi.fn();
      }
      return n;
    },
  };
});

import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import {
  AuthBox,
  ChangePasswordScreen,
  DeniedScreen,
  EnrollScreen,
  ErrLine,
  ErrorScreen,
  groupSecret,
  limitText,
  LoginScreen,
  RecoveryScreen,
  StepUpDialog,
  TotpScreen,
  useRateLimit,
} from "./AuthScreens";

const flush = async () => {
  for (let i = 0; i < 4; i++) await new Promise<void>((r) => setImmediate(r));
};

beforeAll(async () => {
  await Promise.all([import("./webauthn"), import("./qr"), import("./PasskeyEnroll")]);
});

function jsonRes(body: unknown, status = 200, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });
}
function errRes(code: string, message: string, status: number, headers: Record<string, string> = {}) {
  return jsonRes({ error: { code, message } }, status, headers);
}

const bytes = (...b: number[]) => new Uint8Array(b).buffer;
const signed = {
  id: "AQI",
  rawId: bytes(1, 2),
  type: "public-key",
  response: { clientDataJSON: bytes(3), authenticatorData: bytes(5), signature: bytes(6), userHandle: null },
} as unknown as PublicKeyCredential;

describe("AuthScreens helpers", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.stubGlobal("location", { host: "k9w.local" });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("formats limitText, groupSecret, AuthBox, ErrLine, and useRateLimit", () => {
    expect(limitText("locked", 5)).toContain("Too many failed sign-ins");
    expect(limitText("busy", 2)).toContain("The server is busy checking passwords");
    expect(limitText("rate_limited", 10)).toContain("Too many attempts from your address");
    expect(groupSecret("abcd efghij")).toBe("abcd efgh ij");

    const root = createNode("root");
    let rl!: ReturnType<typeof useRateLimit>;
    const dispose = render(() => {
      rl = useRateLimit();
      return createComponent(AuthBox as any, {
        title: "T",
        wide: true,
        children: createComponent(ErrLine as any, { text: "oops", limit: null }),
      }) as any;
    }, root);
    expect(textOf(root)).toContain("oops");
    expect(textOf(root)).toContain("k9w.local");
    expect(textOf(root)).not.toContain("k9w --help");

    rl.note(new ApiError(429, "busy", "b"));
    expect(rl.wait()).toBe(2);
    expect(rl.text()).toContain("busy checking passwords");
    vi.advanceTimersByTime(2500);
    expect(rl.wait()).toBe(0);
    expect(rl.text()).toBeNull();

    rl.note(new ApiError(429, "locked", "l"));
    expect(rl.wait()).toBe(30);
    dispose();
  });

  it("shows the configured sub path in the AuthBox host bar", () => {
    vi.stubGlobal("location", { host: "monitoring.example.com" });
    vi.stubGlobal("document", {
      baseURI: "https://monitoring.example.com/k9w/",
      querySelector: (s: string) => (s === "base[href]" ? {} : null),
    });
    const root = createNode("root");
    const dispose = render(() => createComponent(AuthBox as any, { title: "Sign in", children: null }) as any, root);
    expect(textOf(root)).toContain("monitoring.example.com/k9w");
    dispose();
  });
});

describe("LoginScreen", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.stubGlobal("location", { host: "k9w.local" });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("validates fields, handles errors/rate limits/busy, and dispatches login", async () => {
    let call = 0;
    let hold!: (r: Response) => void;
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        call++;
        if (call === 1) return errRes("rate_limited", "slow", 429, { "Retry-After": "2" });
        return new Promise<Response>((r) => (hold = r));
      }),
    );

    const root = createNode("root");
    const dispatch = vi.fn();
    const dispose = render(() => createComponent(LoginScreen as any, { dispatch, notice: "Signed out." }) as any, root);
    expect(textOf(root)).toContain("Signed out.");
    const form = findAll(root, "form")[0]!;
    const user = findAll(root, "input").find((i) => i.props.id === "login-user")!;
    const pass = findAll(root, "input").find((i) => i.props.id === "login-pass")!;
    const btn = () => findAll(root, "button").find((b) => b.props.type === "submit")!; // [0] is the password eye

    // Missing username & password
    (user as any).value = "";
    (pass as any).value = "";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("enter a username and a password");

    // Missing username keeps typed password intact
    (user as any).value = "";
    (pass as any).value = "keep-me";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("enter a username and a password");
    expect((pass as any).value).toBe("keep-me");

    // Username present, password missing
    (user as any).value = "alice";
    (pass as any).value = "";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("enter a username and a password");

    // 429 error
    (pass as any).value = "secret";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect((pass as any).value).toBe("");
    expect(btn().props.disabled).toBe(true);
    // Ignored while rate limited
    await form.props.onSubmit({ preventDefault: vi.fn() });

    vi.advanceTimersByTime(2500);
    (pass as any).value = "secret";
    const sub = form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(btn())).toBe("<Signing in…>");
    // Busy guard
    await form.props.onSubmit({ preventDefault: vi.fn() });

    hold(jsonRes({ next: "totp", methods: { totp: true, passkey: false, recovery: true, enrolled: true, webauthn: { available: false } } }));
    await sub;
    await flush();
    expect(dispatch).toHaveBeenCalledWith({
      e: "login",
      next: "totp",
      user: "alice",
      methods: { totp: true, passkey: false, recovery: true, enrolled: true, webauthn: { available: false } },
    });
    dispose();
  });

  it("puts the caret in the password when the browser filled the name in", () => {
    autofill.value = "alice";
    try {
      const root = createNode("root");
      const dispose = render(() => createComponent(LoginScreen as any, { dispatch: vi.fn() }) as any, root);
      const input = (id: string) => findAll(root, "input").find((i) => i.props.id === id)! as any;
      expect(input("login-pass").focus).toHaveBeenCalledOnce();
      expect(input("login-user").focus).not.toHaveBeenCalled();
      dispose();
    } finally {
      autofill.value = "";
    }
  });
});

describe("TotpScreen", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.stubGlobal("location", { host: "k9w.local" });
    vi.stubGlobal("PublicKeyCredential", function () {});
    vi.stubGlobal("HTMLButtonElement", class {});
    vi.stubGlobal("navigator", { credentials: { get: vi.fn(async () => signed) } });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("loads methods on reload, handles passkey login/errors/abort, code, recovery, and SwitchAccount", async () => {
    let loginBeginCall = 0;
    let totpCall = 0;
    let logoutCall = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        if (url === "/api/auth/methods") {
          return jsonRes({ totp: true, passkey: true, recovery: true, enrolled: true, webauthn: { available: true } });
        }
        if (url.endsWith("login/begin")) {
          loginBeginCall++;
          if (loginBeginCall === 1) return errRes("unauthenticated", "expired", 401);
          if (loginBeginCall === 2) return errRes("rate_limited", "slow", 429, { "Retry-After": "1" });
          return jsonRes({ publicKey: { challenge: "AQ" } });
        }
        if (url.endsWith("login/finish")) return jsonRes({});
        if (url === "/api/auth/totp") {
          const body = init?.body ? JSON.parse(init.body as string) : {};
          if (body.recoveryCode) return jsonRes({});
          totpCall++;
          if (totpCall === 1) return errRes("invalid_credentials", "bad", 401);
          if (totpCall === 2) return errRes("unauthenticated", "expired", 401);
          if (totpCall === 3) return errRes("internal", "boom", 500);
          return jsonRes({});
        }
        if (url === "/api/auth/logout") {
          logoutCall++;
          if (logoutCall === 1) return errRes("internal", "cannot logout", 500);
          return jsonRes({});
        }
        return jsonRes({});
      }),
    );

    const root = createNode("root");
    const dispatch = vi.fn();
    const dispose = render(() => createComponent(TotpScreen as any, { dispatch, user: "alice" }) as any, root);
    await flush();

    // Switched to passkey mode automatically from getAuthMethods()
    expect(textOf(root)).toContain("<Use passkey>");
    const passBtn = () => findAll(root, "button").find((b) => textOf(b).includes("passkey") && b.props.class === "btn btn-primary")!;

    // Passkey login -> 401 unauthenticated dispatches me401
    passBtn().props.onClick();
    await flush();
    expect(dispatch).toHaveBeenCalledWith({ e: "me401", code: "unauthenticated" });

    // Passkey login -> 429 sets rate limit and error
    passBtn().props.onClick();
    await flush();
    expect(textOf(root)).toContain("Too many attempts");
    // Ignored while rate limited
    passBtn().props.onClick();

    vi.advanceTimersByTime(1500);
    // Submitting form in passkey mode calls usePasskey -> succeeds
    findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(dispatch).toHaveBeenCalledWith({ e: "totpOk" });

    // Switch to code mode
    const codeLink = findAll(root, "button").find((b) => textOf(b).includes("authenticator code"))!;
    codeLink.props.onClick();
    await flush();

    const codeInput = () => findAll(root, "input").find((i) => i.props.id === "totp-code")!;
    // Short code Enter triggers onShort
    codeInput().props.onKeyDown({ key: "Enter", ctrlKey: false, metaKey: false, altKey: false, isComposing: false, currentTarget: codeInput(), preventDefault: vi.fn() });
    expect(textOf(root)).toContain("enter the 6-digit code");
    // Form submit with < 6 digits
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("from your authenticator app");

    // Enter partial (< 6) digits does not auto-submit; 6 digits auto-submits
    const enterCode = (v: string) => {
      (codeInput() as any).value = v;
      codeInput().props.onInput({ currentTarget: codeInput() });
    };
    enterCode("123");
    expect(totpCall).toBe(0);

    enterCode("123456");
    // Busy guard ignores duplicate submit while verifyTotp is in flight
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(root)).toContain("that code is not valid");

    enterCode("123456");
    await flush();
    expect(dispatch).toHaveBeenCalledWith({ e: "me401", code: "unauthenticated" });

    enterCode("123456");
    await flush();
    expect(textOf(root)).toContain("500 boom");

    enterCode("123456");
    await flush();
    expect(dispatch).toHaveBeenLastCalledWith({ e: "totpOk" });

    // Switch to recovery mode
    findAll(root, "button").find((b) => textOf(b).includes("Use a recovery code"))!.props.onClick();
    await flush();
    const recInput = findAll(root, "input").find((i) => i.props.id === "totp-recovery")!;
    (recInput as any).value = "   ";
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("enter one of your recovery codes");

    (recInput as any).value = "ABCD-1234";
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect((recInput as any).value).toBe("");
    expect(dispatch).toHaveBeenLastCalledWith({ e: "totpOk" });

    // Switch back to passkey link
    findAll(root, "button").find((b) => textOf(b).includes("Use a passkey instead"))!.props.onClick();
    await flush();
    expect(textOf(root)).toContain("<Use passkey>");

    // SwitchAccount error then success (including busy guard on double click)
    const swBtn = () => findAll(root, "button").find((b) => textOf(b) === "Switch account")!;
    swBtn().props.onClick();
    swBtn().props.onClick(); // busy guard
    await flush();
    expect(textOf(root)).toContain("500 cannot logout");
    swBtn().props.onClick();
    await flush();
    expect(dispatch).toHaveBeenLastCalledWith({ e: "switchAccount" });

    dispose();
  });

  it("handles stranded state (with/without reason), failed getAuthMethods, and cancelled passkey request", async () => {
    // Stranded with reason
    const root1 = createNode("root");
    const d1 = render(
      () =>
        createComponent(TotpScreen as any, {
          dispatch: vi.fn(),
          methods: { totp: false, passkey: false, recovery: true, enrolled: true, webauthn: { available: false, reason: "wrong host" } },
        }) as any,
      root1,
    );
    expect(textOf(root1)).toContain("wrong host");
    d1();

    // Stranded without reason
    const root2 = createNode("root");
    const d2 = render(
      () =>
        createComponent(TotpScreen as any, {
          dispatch: vi.fn(),
          methods: { totp: false, passkey: false, recovery: true, enrolled: true, webauthn: { available: false } },
        }) as any,
      root2,
    );
    expect(textOf(root2)).toContain("cannot be used at this address.");
    d2();

    // getAuthMethods fails + aborting in-flight passkey request via choose()
    let rejectGet!: (e: unknown) => void;
    vi.stubGlobal("navigator", { credentials: { get: vi.fn(() => new Promise((_r, rej) => (rejectGet = rej))) } });
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url === "/api/auth/methods") return errRes("internal", "down", 500);
        return jsonRes({ publicKey: { challenge: "AQ" } });
      }),
    );
    const root3 = createNode("root");
    const d3 = render(
      () =>
        createComponent(TotpScreen as any, {
          dispatch: vi.fn(),
          methods: { totp: true, passkey: true, recovery: true, enrolled: true, webauthn: { available: true } },
        }) as any,
      root3,
    );
    findAll(root3, "button").find((b) => textOf(b).includes("<Use passkey>"))!.props.onClick();
    await flush();
    expect(textOf(root3)).toContain("Waiting for the passkey");
    // Cancel by switching to code
    findAll(root3, "button").find((b) => textOf(b).includes("authenticator code"))!.props.onClick();
    rejectGet(new DOMException("aborted", "AbortError"));
    await flush();
    d3();

    // Unmount before getAuthMethods resolves + chosen before getAuthMethods resolves + failed getAuthMethods
    let resolveMethods!: (r: Response) => void;
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((r) => (resolveMethods = r))));
    const root4 = createNode("root");
    const d4 = render(() => createComponent(TotpScreen as any, { dispatch: vi.fn() }) as any, root4);
    d4();
    resolveMethods(jsonRes({ totp: false, passkey: true, recovery: true, enrolled: true, webauthn: { available: true } }));
    await flush();

    const root5 = createNode("root");
    const d5 = render(() => createComponent(TotpScreen as any, { dispatch: vi.fn() }) as any, root5);
    findAll(root5, "button").find((b) => textOf(b).includes("Use a recovery code"))!.props.onClick();
    resolveMethods(jsonRes({ totp: false, passkey: true, recovery: true, enrolled: true, webauthn: { available: true } }));
    await flush();
    expect(textOf(root5)).toContain("Recovery code");
    d5();

    vi.stubGlobal("fetch", vi.fn(async () => errRes("internal", "down", 500)));
    const root6 = createNode("root");
    const d6 = render(() => createComponent(TotpScreen as any, { dispatch: vi.fn() }) as any, root6);
    await flush();
    d6();
  });
});

describe("ChangePasswordScreen", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.stubGlobal("location", { host: "k9w.local" });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("validates all rules, handles errors, and submits new password", async () => {
    let call = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        call++;
        if (call === 1) return errRes("invalid_credentials", "bad", 401);
        if (call === 2) return errRes("unauthenticated", "gone", 401);
        if (call === 3) return errRes("internal", "boom", 500);
        return jsonRes({ next: "enroll_totp" });
      }),
    );

    const root = createNode("root");
    const dispatch = vi.fn();
    const dispose = render(() => createComponent(ChangePasswordScreen as any, { dispatch, user: "bob" }) as any, root);
    expect(textOf(root)).toContain("bob signed in with a temporary password");

    const form = findAll(root, "form")[0]!;
    const cur = findAll(root, "input").find((i) => i.props.id === "newpw-cur")!;
    const next = findAll(root, "input").find((i) => i.props.id === "newpw-new")!;
    const again = findAll(root, "input").find((i) => i.props.id === "newpw-again")!;

    // Empty temporary
    (cur as any).value = "";
    (next as any).value = "long-new-password";
    (again as any).value = "long-new-password";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("enter the temporary password");

    // Too short
    (cur as any).value = "temp-password-1";
    (next as any).value = "short";
    (again as any).value = "short";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("at least 12 characters");

    // Mismatch
    (next as any).value = "long-new-password-1";
    (again as any).value = "long-new-password-2";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("the two new passwords differ");

    // Same as temporary
    (next as any).value = "temp-password-1";
    (again as any).value = "temp-password-1";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("must differ from the temporary one");

    // API errors then success
    (next as any).value = "brand-new-password";
    (again as any).value = "brand-new-password";
    await form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(root)).toContain("the temporary password is not right");

    await form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(dispatch).toHaveBeenCalledWith({ e: "me401", code: "unauthenticated" });

    await form.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(root)).toContain("500 boom");

    const subOk = form.props.onSubmit({ preventDefault: vi.fn() });
    await form.props.onSubmit({ preventDefault: vi.fn() }); // busy guard
    await subOk;
    await flush();
    expect(dispatch).toHaveBeenLastCalledWith({ e: "login", next: "enroll_totp", user: "bob", methods: undefined });
    // Click Switch account in ChangePasswordScreen
    findAll(root, "button").find((b) => textOf(b) === "Switch account")!.props.onClick();
    await flush();
    dispose();

    // Without user prop
    const root2 = createNode("root");
    const d2 = render(() => createComponent(ChangePasswordScreen as any, { dispatch: vi.fn() }) as any, root2);
    expect(textOf(root2)).toContain("This account signed in with a temporary password");
    d2();
  });
});

describe("EnrollScreen", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.stubGlobal("location", { host: "k9w.local" });
    vi.stubGlobal("PublicKeyCredential", function () {});
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("handles startEnroll errors/retry, QR generation, copySecret, confirm with/without password, and passkey toggle", async () => {
    let startCall = 0;
    let confirmCall = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        if (url === "/api/auth/methods") return jsonRes({ totp: false, passkey: false, recovery: false, enrolled: false, webauthn: { available: true } });
        if (url === "/api/auth/totp/enroll") {
          const body = init?.body ? JSON.parse(init.body as string) : {};
          if (!body.code) {
            startCall++;
            if (startCall === 1) return errRes("internal", "start err", 500);
            if (startCall === 2) return jsonRes({ secret: "JBSWY3DPEHPK3PXP", otpauthUrl: "otpauth://totp/k9w:alice?secret=JBSWY3DPEHPK3PXP", passwordRequired: false });
            if (startCall === 3) return jsonRes({ secret: "JBSWY3DPEHPK3PXP", otpauthUrl: "otpauth://totp/k9w:alice?secret=JBSWY3DPEHPK3PXP", passwordRequired: true });
            return errRes("unauthenticated", "gone", 401);
          }
          confirmCall++;
          if (confirmCall === 1) return errRes("invalid_credentials", "bad", 401);
          if (confirmCall === 2) return errRes("unauthenticated", "gone", 401);
          if (confirmCall === 3) return errRes("internal", "boom", 500);
          return jsonRes({ recoveryCodes: ["rc1"] });
        }
        return jsonRes({});
      }),
    );

    const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("denied"));
    vi.stubGlobal("navigator", { clipboard: { writeText } });

    const root = createNode("root");
    const dispatch = vi.fn();
    const dispose = render(() => createComponent(EnrollScreen as any, { dispatch, user: "alice" }) as any, root);
    expect(textOf(root)).toContain("Generating");
    await flush();

    // startCall 1 failed -> Copy secret while !secret() is no-op -> Try again -> startCall 2 succeeds
    expect(textOf(root)).toContain("500 start err");
    findAll(root, "button").find((b) => textOf(b) === "Copy secret")!.props.onClick();
    findAll(root, "button").find((b) => textOf(b) === "Try again")!.props.onClick();
    await flush();
    expect(textOf(root)).toContain("JBSW Y3DP EHPK 3PXP");
    expect(findAll(root, "svg")).toHaveLength(1);

    // Copy secret success then failure
    const copyBtn = findAll(root, "button").find((b) => textOf(b) === "Copy secret")!;
    copyBtn.props.onClick();
    await flush();
    expect(textOf(root)).toContain("Copied.");
    vi.advanceTimersByTime(4000);
    expect(textOf(root)).not.toContain("Copied.");

    copyBtn.props.onClick();
    await flush();
    expect(textOf(root)).toContain("Select the secret and press Ctrl-c.");

    // Short code & onShort
    const codeInput = () => findAll(root, "input").find((i) => i.props.id === "enroll-code")!;
    codeInput().props.onKeyDown({ key: "Enter", ctrlKey: false, metaKey: false, altKey: false, isComposing: false, currentTarget: codeInput(), preventDefault: vi.fn() });
    expect(textOf(root)).toContain("enter the 6-digit code");
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("your app shows for k9w");

    // 6 digits -> confirmCall 1 (invalid_credentials), 2 (unauthenticated), 3 (500), 4 (success)
    const enterCode = (v: string) => {
      (codeInput() as any).value = v;
      codeInput().props.onInput({ currentTarget: codeInput() });
    };
    enterCode("123456");
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() }); // busy guard
    await flush();
    expect(textOf(root)).toContain("check the time on your device");

    enterCode("123456");
    await flush();
    expect(dispatch).toHaveBeenCalledWith({ e: "me401", code: "unauthenticated" });

    enterCode("123456");
    await flush();
    expect(textOf(root)).toContain("500 boom");

    enterCode("123456");
    await flush();
    expect(dispatch).toHaveBeenLastCalledWith({ e: "enrolled", codes: ["rc1"] });

    // SwitchAccount in EnrollScreen
    findAll(root, "button").find((b) => textOf(b) === "Switch account")!.props.onClick();
    await flush();

    // Switch to passkey, click SwitchAccount inside PasskeyEnroll, and back to app
    findAll(root, "button").find((b) => textOf(b) === "Use a passkey instead")!.props.onClick();
    await flush();
    findAll(root, "button").find((b) => textOf(b) === "Switch account")!.props.onClick();
    await flush();
    const backBtn = findAll(root, "button").find((b) => textOf(b) === "Use an authenticator app instead")!;
    backBtn.props.onClick();
    await flush();
    expect(textOf(root)).toContain("Code from your app");

    dispose();

    // Unmount EnrollScreen before enrollStart resolves + failed getAuthMethods
    let resolveStart!: (r: Response) => void;
    vi.stubGlobal(
      "fetch",
      vi.fn((url: string) => {
        if (url === "/api/auth/methods") return Promise.resolve(errRes("internal", "down", 500));
        return new Promise<Response>((r) => (resolveStart = r));
      }),
    );
    const rootLate = createNode("root");
    const dLate = render(() => createComponent(EnrollScreen as any, { dispatch }) as any, rootLate);
    dLate();
    resolveStart(jsonRes({ secret: "JBSWY3DPEHPK3PXP", otpauthUrl: "otpauth://totp/k9w:alice?secret=JBSWY3DPEHPK3PXP" }));
    await flush();

    // Password-required enroll flow + missing recoveryCodes fallback
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, init?: RequestInit) => {
        const body = init?.body ? JSON.parse(init.body as string) : {};
        if (!body.code) {
          startCall++;
          if (startCall === 3) return jsonRes({ secret: "JBSWY3DPEHPK3PXP", otpauthUrl: "otpauth://totp/k9w:alice?secret=JBSWY3DPEHPK3PXP", passwordRequired: true });
          return errRes("unauthenticated", "gone", 401);
        }
        confirmCall++;
        if (confirmCall === 1) return errRes("invalid_credentials", "bad", 401);
        return jsonRes({});
      }),
    );
    confirmCall = 0;
    const root2 = createNode("root");
    const d2 = render(
      () =>
        createComponent(EnrollScreen as any, {
          dispatch,
          methods: { totp: false, passkey: false, recovery: false, enrolled: false, webauthn: { available: false } },
        }) as any,
      root2,
    );
    await flush();
    const c2 = findAll(root2, "input").find((i) => i.props.id === "enroll-code")!;
    const p2 = findAll(root2, "input").find((i) => i.props.id === "enroll-pass")!;
    (c2 as any).value = "654321";
    c2.props.onInput({ currentTarget: c2 });
    // Empty password rejected
    (p2 as any).value = "";
    await findAll(root2, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root2)).toContain("enter your password");
    // Wrong password shows combined message
    (p2 as any).value = "wrong";
    await findAll(root2, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(root2)).toContain("the password or the code is not valid");
    // Succeeds with undefined recoveryCodes -> []
    (c2 as any).value = "654321";
    c2.props.onInput({ currentTarget: c2 });
    (p2 as any).value = "right";
    await findAll(root2, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(dispatch).toHaveBeenLastCalledWith({ e: "enrolled", codes: [] });
    d2();

    // startEnroll 401 unauthenticated dispatches me401
    const dispatch3 = vi.fn();
    const root3 = createNode("root");
    const d3 = render(
      () =>
        createComponent(EnrollScreen as any, {
          dispatch: dispatch3,
          methods: { totp: false, passkey: false, recovery: false, enrolled: false, webauthn: { available: false } },
        }) as any,
      root3,
    );
    await flush();
    expect(dispatch3).toHaveBeenCalledWith({ e: "me401", code: "unauthenticated" });
    d3();
  });

  it("enrolls a passkey from the enrollment screen and goes on with its recovery codes", async () => {
    const made = {
      id: "AQI",
      rawId: bytes(1, 2),
      type: "public-key",
      response: { clientDataJSON: bytes(3), attestationObject: bytes(4), getTransports: () => ["internal"] },
    } as unknown as PublicKeyCredential;
    vi.stubGlobal("navigator", { credentials: { create: vi.fn(async () => made) } });
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url === "/api/auth/methods") return jsonRes({ totp: false, passkey: false, recovery: false, enrolled: false, webauthn: { available: true } });
        if (url.endsWith("register/begin"))
          return jsonRes({ publicKey: { rp: { id: "localhost", name: "k9w" }, challenge: "AQ", user: { id: "Ag", name: "alice", displayName: "alice" }, pubKeyCredParams: [{ type: "public-key", alg: -7 }] } });
        if (url.endsWith("register/finish")) return jsonRes({ id: "pk-1", recoveryCodes: ["r1"] });
        return jsonRes({ secret: "JBSWY3DPEHPK3PXP", otpauthUrl: "otpauth://totp/k9w:alice?secret=JBSWY3DPEHPK3PXP" });
      }),
    );
    const root = createNode("root");
    const dispatch = vi.fn();
    const dispose = render(() => createComponent(EnrollScreen as any, { dispatch }) as any, root);
    await flush();
    findAll(root, "button").find((b) => textOf(b) === "Use a passkey instead")!.props.onClick();
    await flush();
    const label = findAll(root, "input").find((i) => i.props.id === "passkey-label")! as any;
    label.value = "Laptop";
    await findAll(root, "form").at(-1)!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(dispatch).toHaveBeenCalledWith({ e: "enrolled", codes: ["r1"] });
    dispose();
  });
});

describe("RecoveryScreen, ErrorScreen, DeniedScreen", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.stubGlobal("location", { host: "k9w.local" });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("RecoveryScreen copies via clipboard or selection fallback and requires checkbox", async () => {
    const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("no"));
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const range = { selectNodeContents: vi.fn() };
    const sel = { removeAllRanges: vi.fn(), addRange: vi.fn() };
    vi.stubGlobal("document", { createRange: () => range });
    vi.stubGlobal("getSelection", () => sel);

    const root = createNode("root");
    const dispatch = vi.fn();
    const dispose = render(() => createComponent(RecoveryScreen as any, { codes: ["c1", "c2"], dispatch }) as any, root);
    const copyBtn = findAll(root, "button").find((b) => textOf(b).includes("Copy codes"))!;
    const contBtn = findAll(root, "button").find((b) => textOf(b).includes("Continue"))!;
    const cb = findAll(root, "input")[0]!;

    expect(contBtn.props.disabled).toBe(true);
    copyBtn.props.onClick();
    await flush();
    expect(textOf(root)).toContain("Copied to the clipboard.");

    copyBtn.props.onClick();
    await flush();
    expect(range.selectNodeContents).toHaveBeenCalledOnce();
    expect(sel.addRange).toHaveBeenCalledWith(range);
    expect(textOf(root)).toContain("Selected: press Ctrl-c to copy.");

    cb.props.onChange({ currentTarget: { checked: true } });
    expect(contBtn.props.disabled).toBe(false);
    contBtn.props.onClick();
    expect(dispatch).toHaveBeenCalledWith({ e: "codesSaved" });
    dispose();
  });

  it("ErrorScreen retries on click and after 5s; DeniedScreen retries on click only and can sign out", async () => {
    const onRetry = vi.fn();
    const root1 = createNode("root");
    const d1 = render(() => createComponent(ErrorScreen as any, { message: "offline", onRetry }) as any, root1);
    expect(textOf(root1)).toContain("offline");
    findAll(root1, "button")[0]!.props.onClick();
    expect(onRetry).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(5000);
    expect(onRetry).toHaveBeenCalledTimes(2);
    d1();

    const fetchMock = vi.fn(async () => new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);
    const onRetry2 = vi.fn();
    const onSignOut = vi.fn();
    const root2 = createNode("root");
    const d2 = render(() => createComponent(DeniedScreen as any, { message: "forbidden", onRetry: onRetry2, onSignOut }) as any, root2);
    expect(textOf(root2)).toContain("forbidden");
    vi.advanceTimersByTime(10_000);
    expect(onRetry2).not.toHaveBeenCalled();
    findAll(root2, "button")[0]!.props.onClick();
    expect(onRetry2).toHaveBeenCalledTimes(1);
    const signOutBtn = findAll(root2, "button").find((b) => textOf(b).includes("Sign out"))!;
    expect(signOutBtn).toBeDefined();
    signOutBtn.props.onClick();
    signOutBtn.props.onClick(); // a second press while it runs is ignored
    await flush();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith("/api/auth/logout", expect.objectContaining({ method: "POST" }));
    expect(onSignOut).toHaveBeenCalledTimes(1);
    d2();
  });
});

describe("StepUpDialog", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.stubGlobal("PublicKeyCredential", function () {});
    vi.stubGlobal("HTMLButtonElement", class {});
    vi.stubGlobal("navigator", { credentials: { get: vi.fn(async () => signed) } });
    vi.stubGlobal("document", { activeElement: { focus: vi.fn() } });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("supports code and passkey step-up, keyboard shortcuts, backdrop cancel, and errors", async () => {
    let stepupCall = 0;
    let pkBeginCall = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url === "/api/auth/methods") return jsonRes({ totp: true, passkey: true, recovery: true, enrolled: true, webauthn: { available: true } });
        if (url === "/api/auth/stepup") {
          stepupCall++;
          if (stepupCall === 1) return errRes("invalid_credentials", "bad", 401);
          if (stepupCall === 2) return errRes("internal", "boom", 500);
          return jsonRes({});
        }
        if (url === "/api/me") return jsonRes({ username: "alice", csrfToken: "t2" });
        if (url.endsWith("stepup/begin")) {
          pkBeginCall++;
          if (pkBeginCall === 1) return errRes("challenge_expired", "expired", 401);
          return jsonRes({ publicKey: { challenge: "AQ" } });
        }
        return jsonRes({});
      }),
    );

    const p = requestStepUp();
    const root = createNode("root");
    const dispose = render(() => createComponent(StepUpDialog as any, {}) as any, root);
    await flush();

    expect(textOf(root)).toContain("Use your passkey, or enter the code");
    const form = findAll(root, "form")[0]!;
    const codeInput = findAll(root, "input").find((i) => i.props.id === "stepup-code")!;
    const pkBtn = findAll(root, "button").find((b) => String(b.props.class).includes("stepup-passkey"))!;

    // Digit key on passkeyButton focuses code input; non-digit does not
    const focusSpy = vi.spyOn(codeInput, "focus");
    form.props.onKeyDown({ key: "a", target: pkBtn, ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(focusSpy).not.toHaveBeenCalled();
    form.props.onKeyDown({ key: "5", target: pkBtn, ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(focusSpy).toHaveBeenCalled();

    // Tab stays inside the dialog.
    const tab = { key: "Tab", target: pkBtn, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() };
    findAll(root, "div").find((d) => d.props.onKeyDown)!.props.onKeyDown(tab);
    expect(tab.preventDefault).toHaveBeenCalled();
    expect(tab.stopPropagation).toHaveBeenCalled();

    // Partial (< 6) digits does not auto-submit
    const enterCode = (v: string) => {
      (codeInput as any).value = v;
      codeInput.props.onInput({ currentTarget: codeInput });
    };
    enterCode("12");
    expect(stepupCall).toBe(0);

    // Short code validation & onShort
    codeInput.props.onKeyDown({ key: "Enter", ctrlKey: false, metaKey: false, altKey: false, isComposing: false, currentTarget: codeInput, preventDefault: vi.fn() });
    expect(textOf(root)).toContain("enter the 6-digit code");
    await form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(root)).toContain("from your authenticator app");

    // Code errors then success
    enterCode("111111");
    await flush();
    expect(textOf(root)).toContain("that code is not valid");

    enterCode("222222");
    await flush();
    expect(textOf(root)).toContain("500 boom");

    enterCode("333333");
    await flush();
    expect(await p).toBe(true);

    // Passkey error then success
    const p2 = requestStepUp();
    pkBtn.props.onClick();
    await flush();
    expect(textOf(root)).toContain("expired");

    pkBtn.props.onClick();
    await flush();
    expect(await p2).toBe(true);

    // Escape, backdrop, and Cancel button cancel step-up
    const overlay = findAll(root, "div")[0]!;
    const p3 = requestStepUp();
    overlay.props.onKeyDown({ key: "Escape", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    expect(await p3).toBe(false);
    // Arrow keys delegate to moveBetweenButtons (no error on non-button targets)
    overlay.props.onKeyDown({ key: "ArrowRight", target: {}, preventDefault: vi.fn(), stopPropagation: vi.fn() });

    const p4 = requestStepUp();
    overlay.props.onMouseDown({ target: {}, currentTarget: overlay, preventDefault: vi.fn() }); // inside: no cancel
    expect(stepUpPending()).toBe(true);
    overlay.props.onMouseDown({ target: overlay, currentTarget: overlay, preventDefault: vi.fn() }); // backdrop: cancels
    expect(await p4).toBe(false);

    const p5 = requestStepUp();
    findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(await p5).toBe(false);

    dispose();

    // Action label renders when provided, and passkey failure with empty code refocuses passkey button
    pkBeginCall = 0;
    const pAction = requestStepUp("save AI settings");
    const rootAction = createNode("root");
    const dAction = render(() => createComponent(StepUpDialog as any, {}) as any, rootAction);
    await flush();
    expect(textOf(rootAction)).toContain("Confirming: save AI settings");
    const pkActionBtn = findAll(rootAction, "button").find((b) => String(b.props.class).includes("stepup-passkey"))!;
    const pkFocus = vi.spyOn(pkActionBtn, "focus");
    pkActionBtn.props.onClick();
    await flush();
    expect(pkFocus).toHaveBeenCalled();
    dAction();
    (await import("./stepup")).finishStepUp(false);
    await pAction;
  });

  it("renders passkey-only and no-factor help messages", async () => {
    // Passkey only
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ totp: false, passkey: true, recovery: true, enrolled: true, webauthn: { available: true } })));
    const r1 = createNode("root");
    const d1 = render(() => createComponent(StepUpDialog as any, {}) as any, r1);
    await flush();
    expect(textOf(r1)).toContain("Use your passkey.");
    // Submitting form when !hasCode() is a no-op
    await findAll(r1, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    d1();

    // Neither passkey nor totp (with reason)
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => jsonRes({ totp: false, passkey: false, recovery: true, enrolled: true, webauthn: { available: false, reason: "no HTTPS" } })),
    );
    const r2 = createNode("root");
    const d2 = render(() => createComponent(StepUpDialog as any, {}) as any, r2);
    await flush();
    expect(textOf(r2)).toContain("No second factor of this account works at this address (no HTTPS)");
    d2();

    // Neither passkey nor totp (without reason)
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ totp: false, passkey: false, recovery: true, enrolled: true, webauthn: { available: false } })));
    const r3 = createNode("root");
    const d3 = render(() => createComponent(StepUpDialog as any, {}) as any, r3);
    await flush();
    expect(textOf(r3)).toContain("No second factor of this account works at this address.");
    d3();

    // TOTP only, code typed before getAuthMethods resolves, failed getAuthMethods, unmount before methods, and passkey waiting/abort
    let resolveM!: (r: Response) => void;
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((r) => (resolveM = r))));
    const r4 = createNode("root");
    const d4 = render(() => createComponent(StepUpDialog as any, {}) as any, r4);
    d4();
    resolveM(jsonRes({ totp: true, passkey: false, recovery: true, enrolled: true, webauthn: { available: false } }));
    await flush();

    const r5 = createNode("root");
    const d5 = render(() => createComponent(StepUpDialog as any, {}) as any, r5);
    const c5 = findAll(r5, "input").find((i) => i.props.id === "stepup-code")!;
    (c5 as any).value = "12";
    c5.props.onInput({ currentTarget: c5 });
    resolveM(jsonRes({ totp: true, passkey: false, recovery: true, enrolled: true, webauthn: { available: false } }));
    await flush();
    d5();

    vi.stubGlobal("fetch", vi.fn(async () => errRes("internal", "down", 500)));
    const r6 = createNode("root");
    const d6 = render(() => createComponent(StepUpDialog as any, {}) as any, r6);
    await flush();
    d6();

    // Passkey waiting guard + abort on unmount
    let rejectPk!: (e: unknown) => void;
    vi.stubGlobal("navigator", { credentials: { get: vi.fn(() => new Promise((_r, rej) => (rejectPk = rej))) } });
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url === "/api/auth/methods") return jsonRes({ totp: true, passkey: true, recovery: true, enrolled: true, webauthn: { available: true } });
        return jsonRes({ publicKey: { challenge: "AQ" } });
      }),
    );
    const r7 = createNode("root");
    const d7 = render(() => createComponent(StepUpDialog as any, {}) as any, r7);
    await flush();
    const pk7 = findAll(r7, "button").find((b) => String(b.props.class).includes("stepup-passkey"))!;
    pk7.props.onClick();
    await flush();
    pk7.props.onClick(); // waiting guard
    d7(); // aborts ceremony
    rejectPk(new DOMException("aborted", "AbortError"));
    await flush();
  });
  it("puts the focus in the code box when a code is the only factor", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ totp: true, passkey: false, recovery: false, enrolled: true, webauthn: { available: false, reason: "not this address" } })));
    void requestStepUp();
    const root = createNode("root");
    const dispose = render(() => createComponent(StepUpDialog as any, {}) as any, root);
    const focus = vi.spyOn(findAll(root, "input")[0]!, "focus");
    await flush();
    await flush();
    // Once the server has said which factors there are, the box keeps the focus.
    expect(focus).toHaveBeenCalled();
    finishStepUp(false);
    dispose();
  });

  it("puts the focus on Cancel when the account has no factor the dialog can take", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ totp: false, passkey: false, recovery: false, enrolled: false, webauthn: { available: false, reason: "not this address" } })));
    void requestStepUp();
    const root = createNode("root");
    const dispose = render(() => createComponent(StepUpDialog as any, {}) as any, root);
    const cancel = findAll(root, "button").find((b) => textOf(b).includes("Cancel"))!;
    const focus = vi.spyOn(cancel, "focus");
    await flush();
    await flush();
    expect(focus).toHaveBeenCalled();
    finishStepUp(false);
    dispose();
  });

});
