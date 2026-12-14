import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { setCsrfToken, setSessionLostHandler, setSessionRotatedHandler } from "../../api";
import { createComponent, createNode, findAll, render, textOf } from "../../test/renderer";
import { finishStepUp, stepUpPending } from "../stepup";
import TotpPanel from "./TotpPanel";

const flush = () => new Promise<void>((r) => setImmediate(r));

function jsonRes(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}
function errRes(code: string, message: string, status: number) {
  return jsonRes({ error: { code, message } }, status);
}

const listPayload = (over: Record<string, unknown> = {}) => ({
  available: true,
  reason: "",
  rpId: "k9w.local",
  max: 10,
  totp: false,
  recoveryCodes: 7,
  credentials: [{ id: "k1", label: "Laptop", usable: true }],
  ...over,
});

beforeAll(async () => {
  await import("../qr");
}, 30_000);

describe("TotpPanel and self-service factor flows", () => {
  let localMap: Map<string, string>;
  let sessionMap: Map<string, string>;

  beforeEach(() => {
    localMap = new Map();
    sessionMap = new Map();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => localMap.get(k) ?? null,
      setItem: (k: string, v: string) => localMap.set(k, v),
      removeItem: (k: string) => localMap.delete(k),
    });
    vi.stubGlobal("sessionStorage", {
      getItem: (k: string) => sessionMap.get(k) ?? null,
      setItem: (k: string, v: string) => sessionMap.set(k, v),
      removeItem: (k: string) => sessionMap.delete(k),
    });
    vi.stubGlobal("navigator", { clipboard: { writeText: vi.fn().mockResolvedValue(undefined) } });
    vi.stubGlobal("document", {
      activeElement: null,
      getElementById: () => null,
      querySelector: () => null,
      querySelectorAll: () => [],
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
    setCsrfToken("csrf-initial");
  });

  afterEach(() => {
    setSessionRotatedHandler(undefined);
    setSessionLostHandler(undefined);
    setCsrfToken("");
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("sets up authenticator on a passkey-only account without rotating session, handling wrong code and pending_expired", async () => {
    const rotated = vi.fn();
    setSessionRotatedHandler(rotated);
    let beginN = 0;
    let finishN = 0;
    let meCalls = 0;
    const secret1 = "JBSWY3DPEHPK3PXP";
    const secret2 = "MFRGGZDFMZTWQ2LK";
    const pending1 = "v1:pending-token-1";
    const pending2 = "v1:pending-token-2";

    const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
      const u = String(url);
      if (u.endsWith("/api/me")) {
        meCalls++;
        return jsonRes({ username: "alice", csrfToken: "csrf-2" });
      }
      if (u.endsWith("/api/auth/webauthn/credentials")) {
        return jsonRes(listPayload({ totp: finishN >= 3 }));
      }
      if (u.endsWith("/api/auth/totp/change/begin")) {
        beginN++;
        return jsonRes({
          secret: beginN === 1 ? secret1 : secret2,
          otpauthUrl: `otpauth://totp/k9w:alice?secret=${beginN === 1 ? secret1 : secret2}&issuer=k9w`,
          pending: beginN === 1 ? pending1 : pending2,
        });
      }
      if (u.endsWith("/api/auth/totp/change/finish")) {
        finishN++;
        const body = JSON.parse(String(init?.body));
        if (finishN === 1) {
          expect(body).toEqual({ pending: pending1, code: "111111" });
          return errRes("invalid_credentials", "wrong code", 401);
        }
        if (finishN === 2) {
          expect(body).toEqual({ pending: pending1, code: "222222" });
          return errRes("pending_expired", "expired", 401);
        }
        expect(body).toEqual({ pending: pending2, code: "333333" });
        return jsonRes({});
      }
      return jsonRes({});
    });
    vi.stubGlobal("fetch", fetchMock);

    const onChanged = vi.fn();
    const onFlash = vi.fn();
    const root = createNode("root");
    const dispose = render(() => createComponent(TotpPanel as any, { onChanged, onFlash }) as any, root);
    await flush();

    expect(textOf(root)).toContain("Not set up");
    expect(textOf(root)).toContain("7 of 10 left");
    expect(textOf(root)).toContain("ask an administrator to reset your two-factor sign-in");

    // Click Set up -> fetches begin -> displays QR & grouped secret
    findAll(root, "button")
      .find((b) => textOf(b).includes("Set up"))!
      .props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain("JBSW Y3DP EHPK 3PXP"));
    expect(findAll(root, "svg").length).toBe(1);

    // Wrong code -> keeps QR & secret on screen
    const codeInput = () => findAll(root, "input").find((i) => i.props.id === "totp-change-code")!;
    codeInput().props.onInput({ currentTarget: { value: "111111" } });
    await vi.waitFor(() => expect(textOf(root)).toContain("That code is not valid"));
    expect(textOf(root)).toContain("JBSW Y3DP EHPK 3PXP");
    expect(findAll(root, "svg").length).toBe(1);

    // pending_expired -> clears QR & secret and shows Start again
    codeInput().props.onInput({ currentTarget: { value: "222222" } });
    await vi.waitFor(() => expect(textOf(root)).toContain("Start again"));
    expect(textOf(root)).not.toContain("JBSW Y3DP EHPK 3PXP");

    // Start again -> gets fresh secret & pending -> confirms successfully without rotating session
    findAll(root, "button")
      .find((b) => textOf(b).includes("Start again"))!
      .props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain("MFRG GZDF MZTW Q2LK"));

    codeInput().props.onInput({ currentTarget: { value: "333333" } });
    await vi.waitFor(() => expect(onChanged).toHaveBeenCalledWith({ sessionsEnded: false }));
    expect(rotated).not.toHaveBeenCalled();
    expect(meCalls).toBe(0);
    expect(onFlash).toHaveBeenCalledWith("Authenticator app set up", "ok");
    // Secrets/pending dropped from DOM and never written to storage
    expect(textOf(root)).not.toContain("MFRG GZDF MZTW Q2LK");
    expect(localMap.size).toBe(0);
    expect(sessionMap.size).toBe(0);

    dispose();
  });

  it("rotates session on replace (Move to a new device) and remove, and handles last_factor", async () => {
    const rotated = vi.fn();
    setSessionRotatedHandler(rotated);
    let removeCalls = 0;
    let meCalls = 0;

    // Prime username in api.ts via /api/me so refreshSession() runs inside rotateSession
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        const u = String(url);
        if (u.endsWith("/api/me")) {
          meCalls++;
          return jsonRes({ username: "alice", csrfToken: `csrf-${meCalls}` });
        }
        if (u.endsWith("/api/auth/webauthn/credentials")) {
          return jsonRes(listPayload({ totp: removeCalls < 2 }));
        }
        if (u.endsWith("/api/auth/totp/change/begin")) {
          return jsonRes({
            secret: "NB2W45DFOIZA",
            otpauthUrl: "otpauth://totp/k9w:alice?secret=NB2W45DFOIZA&issuer=k9w",
            pending: "v1:replace-pending",
          });
        }
        if (u.endsWith("/api/auth/totp/change/finish")) return jsonRes({});
        if (u.endsWith("/api/auth/totp/remove")) {
          removeCalls++;
          if (removeCalls === 1) return errRes("last_factor", "add another second factor first", 409);
          return jsonRes({});
        }
        return jsonRes({});
      }),
    );

    const { getMe } = await import("../../api");
    await getMe();
    meCalls = 0;

    const onChanged = vi.fn();
    const root = createNode("root");
    const dispose = render(() => createComponent(TotpPanel as any, { onChanged }) as any, root);
    await flush();

    // Move to a new device -> rotates session (/api/me + onSessionRotated)
    findAll(root, "button")
      .find((b) => textOf(b).includes("Move to a new device"))!
      .props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain("NB2W 45DF OIZA"));
    findAll(root, "input")
      .find((i) => i.props.id === "totp-change-code")!
      .props.onInput({ currentTarget: { value: "654321" } });
    await vi.waitFor(() => expect(onChanged).toHaveBeenCalledWith({ sessionsEnded: true }));
    expect(rotated).toHaveBeenCalledTimes(1);
    expect(meCalls).toBe(1);

    // Remove -> 409 last_factor shows error without rotating
    findAll(root, "button")
      .find((b) => textOf(b).includes("Remove"))!
      .props.onClick();
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(root)).toContain("add another second factor first");
    expect(rotated).toHaveBeenCalledTimes(1);

    // Remove -> succeeds and rotates session
    findAll(root, "button")
      .find((b) => textOf(b).includes("Remove"))!
      .props.onClick();
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(rotated).toHaveBeenCalledTimes(2);
    expect(meCalls).toBe(2);
    expect(onChanged).toHaveBeenLastCalledWith({ sessionsEnded: true });

    dispose();
  });

  it("ends the session and drops secrets on 5 failures (401 unauthenticated)", async () => {
    const lost = vi.fn();
    setSessionLostHandler(lost);
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        const u = String(url);
        if (u.endsWith("/api/me")) return errRes("unauthenticated", "ended", 401);
        if (u.endsWith("/api/auth/webauthn/credentials")) return jsonRes(listPayload({ totp: true }));
        if (u.endsWith("/api/auth/totp/change/begin")) {
          return jsonRes({
            secret: "KRSXG5CTMVRXEZLU",
            otpauthUrl: "otpauth://totp/k9w:alice?secret=KRSXG5CTMVRXEZLU&issuer=k9w",
            pending: "v1:p",
          });
        }
        if (u.endsWith("/api/auth/totp/change/finish")) return errRes("unauthenticated", "session ended", 401);
        return jsonRes({});
      }),
    );

    const root = createNode("root");
    const dispose = render(() => createComponent(TotpPanel as any, {}) as any, root);
    await flush();

    findAll(root, "button")
      .find((b) => textOf(b).includes("Move to a new device"))!
      .props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain("KRSX G5CT MVRX EZLU"));
    findAll(root, "input")
      .find((i) => i.props.id === "totp-change-code")!
      .props.onInput({ currentTarget: { value: "000000" } });
    await vi.waitFor(() => expect(lost).toHaveBeenCalledWith("unauthenticated"));
    // Dialog closed and secret cleared from DOM
    expect(textOf(root)).not.toContain("KRSX G5CT MVRX EZLU");
    dispose();
  });

  it("renews recovery codes without rotating session, protects against silent close, and handles step-up", async () => {
    const rotated = vi.fn();
    setSessionRotatedHandler(rotated);
    let renewCalls = 0;
    const freshCodes = ["AAAA-1111", "BBBB-2222"];

    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        const u = String(url);
        if (u.endsWith("/api/auth/webauthn/credentials")) return jsonRes(listPayload({ totp: true, recoveryCodes: renewCalls > 1 ? 10 : 2 }));
        if (u.endsWith("/api/auth/recovery-codes")) {
          renewCalls++;
          if (renewCalls === 1) return errRes("stepup_required", "verify", 401);
          return jsonRes({ recoveryCodes: freshCodes });
        }
        return jsonRes({});
      }),
    );

    const onChanged = vi.fn();
    const onFlash = vi.fn();
    const root = createNode("root");
    const dispose = render(() => createComponent(TotpPanel as any, { onChanged, onFlash }) as any, root);
    await flush();

    expect(textOf(root)).toContain("2 of 10 left");
    findAll(root, "button")
      .find((b) => textOf(b).includes("Make new codes"))!
      .props.onClick();
    expect(textOf(root)).toContain("Generate 10 fresh recovery codes?");
    const p = findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(stepUpPending()).toBe(true);
    finishStepUp(true);
    await p;
    await flush();

    expect(rotated).not.toHaveBeenCalled();
    expect(onChanged).toHaveBeenCalledWith({ sessionsEnded: false });
    expect(textOf(root)).toContain("AAAA-1111");
    expect(textOf(root)).toContain("BBBB-2222");
    // The codes dialog shows; the toast warns that the old codes no longer work.
    expect(onFlash).toHaveBeenCalledWith("Generated 10 new recovery codes. Previous recovery codes no longer work.", "warn");

    // Trying to close via backdrop before checking "saved" asks for confirmation (does not lose codes silently)
    const backdrops = () => findAll(root, "div").filter((d) => String(d.props.class).includes("menu-backdrop"));
    const firstBackdrop = backdrops()[0]!;
    firstBackdrop.props.onMouseDown({ target: firstBackdrop, currentTarget: firstBackdrop, preventDefault: vi.fn() });
    expect(textOf(root)).toContain("Close without saving?");
    // Cancel keeps the codes open
    findAll(root, "button")
      .find((b) => textOf(b).includes("Cancel"))!
      .props.onClick();
    expect(textOf(root)).toContain("AAAA-1111");

    // Tick saved -> Done enabled -> closes and drops codes from DOM/storage
    const doneBtn = () => findAll(root, "button").find((b) => textOf(b).includes("Done"))!;
    expect(doneBtn().props.disabled).toBe(true);
    findAll(root, "input")
      .find((i) => i.props.type === "checkbox")!
      .props.onChange({ currentTarget: { checked: true } });
    expect(doneBtn().props.disabled).toBe(false);
    doneBtn().props.onClick();
    await flush();
    expect(textOf(root)).not.toContain("AAAA-1111");
    expect(localMap.size).toBe(0);
    expect(sessionMap.size).toBe(0);
    dispose();
  });
});
