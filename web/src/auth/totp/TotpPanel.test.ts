import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { setCsrfToken, setSessionLostHandler, setSessionRotatedHandler } from "../../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../../test/renderer";
import { finishStepUp, stepUpPending } from "../stepup";
import TotpPanel from "./TotpPanel";
import TotpSetupDialog from "./TotpSetupDialog";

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

/** Fetch fake: the credential list, plus one handler per other endpoint (by path ending). */
function serve(list: () => Response, routes: Record<string, () => Response | Promise<Response>> = {}) {
  const fetchMock = vi.fn(async (url: string) => {
    const u = String(url);
    if (u.endsWith("/api/auth/webauthn/credentials")) return list();
    const hit = Object.entries(routes).find(([path]) => u.endsWith(path));
    return hit ? hit[1]() : jsonRes({});
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

const begun = () => jsonRes({ secret: "KRSXG5CTMVRXEZLU", otpauthUrl: "otpauth://totp/k9w:alice?secret=KRSXG5CTMVRXEZLU", pending: "v1:p" });

function stubPage(modal: () => unknown = () => null) {
  vi.stubGlobal("document", {
    activeElement: null,
    getElementById: () => null,
    querySelector: () => modal(),
    querySelectorAll: () => [],
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  });
}

function mountAny(comp: any, props: any) {
  const root = createNode("root");
  const dispose = render(() => createComponent(comp, props) as any, root);
  const button = (label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;
  const submitConfirm = () => findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
  return { root, dispose, button, submitConfirm };
}

function errorsOf(root: Node): string {
  return findAll(root, "div")
    .filter((d) => d.props.class === "auth-err")
    .map(textOf)
    .join("|");
}

describe("TotpPanel: loading, focus and failures", () => {
  beforeEach(() => {
    vi.stubGlobal("sessionStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
    vi.stubGlobal("localStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
    stubPage();
    setCsrfToken("csrf");
  });

  afterEach(() => {
    setCsrfToken("");
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("shows why its own list did not load and keeps the actions off", async () => {
    serve(() => errRes("internal", "list is down", 500));
    const m = mountAny(TotpPanel, {});
    await vi.waitFor(() => expect(errorsOf(m.root)).toContain("list is down"));
    expect(m.button("Set up").props.disabled).toBe(true);
    expect(m.button("Make new codes").props.disabled).toBe(true);
    expect(textOf(m.root)).not.toContain("Loading…");
    m.dispose();
  });

  it("ignores a list that arrives, or fails, after the panel is gone", async () => {
    for (const reply of [() => jsonRes(listPayload()), () => errRes("internal", "late", 500)]) {
      let release!: (r: Response) => void;
      vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((r) => (release = r))));
      const m = mountAny(TotpPanel, {});
      await flush();
      m.dispose();
      release(reply());
      await flush();
      expect(textOf(m.root)).not.toContain("late");
    }
  });

  it("uses the shared list, and words the number of recovery codes left", async () => {
    const fetchMock = serve(() => jsonRes(listPayload()));
    const none = mountAny(TotpPanel, { data: () => listPayload({ totp: true, recoveryCodes: 0, credentials: [] }) });
    expect(textOf(none.root)).toContain("0 of 10 left — make new codes so you have a backup");
    expect(textOf(none.root)).toContain("Add a passkey that works at this address");
    none.dispose();
    const low = mountAny(TotpPanel, { data: () => listPayload({ recoveryCodes: 2, credentials: undefined }) });
    expect(textOf(low.root)).toContain("2 of 10 left — consider making new codes");
    low.dispose();
    const loading = mountAny(TotpPanel, { data: () => undefined, error: () => "" });
    expect(textOf(loading.root)).toContain("Loading…");
    loading.dispose();
    const failed = mountAny(TotpPanel, { data: () => undefined, error: () => "shared boom" });
    expect(textOf(failed.root)).not.toContain("Loading…");
    failed.dispose();
    await flush();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("hands the parent focus handles that stay away while a dialog is open", async () => {
    let modal: unknown = null;
    stubPage(() => modal);
    serve(() => jsonRes(listPayload()));
    let focusAuth!: () => void;
    let focusRec!: () => void;
    const onFocusBlock = vi.fn();
    const m = mountAny(TotpPanel, {
      onFocusBlock,
      focusAuthRef: (f: () => void) => (focusAuth = f),
      focusRecoveryRef: (f: () => void) => (focusRec = f),
    });
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Not set up"));
    const setUp = m.button("Set up") as any;
    const codes = m.button("Make new codes") as any;
    for (const b of [setUp, codes]) {
      b.focus = vi.fn();
      b.scrollIntoView = vi.fn();
    }
    focusAuth();
    focusRec();
    expect(setUp.focus).toHaveBeenCalledWith({ preventScroll: true });
    expect(codes.scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
    modal = {};
    focusAuth();
    focusRec();
    expect(setUp.focus).toHaveBeenCalledTimes(1);
    expect(codes.focus).toHaveBeenCalledTimes(1);

    const groups = findAll(m.root, "section").concat(findAll(m.root, "div")).filter((n) => n.props.onFocusIn || n.props["on:focusin"]);
    for (const g of groups) (g.props.onFocusIn ?? g.props["on:focusin"])();
    expect(onFocusBlock.mock.calls.map((c) => c[0])).toEqual(["authenticator", "recovery"]);
    m.dispose();
  });

  it("closing a dialog without confirming changes nothing and gives the focus back", async () => {
    const fetchMock = serve(() => jsonRes(listPayload({ totp: true })), { "/api/auth/totp/change/begin": begun });
    const m = mountAny(TotpPanel, {});
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Move to a new device"));
    for (const [open, title] of [
      ["Remove", "Remove authenticator app"],
      ["Make new codes", "Generate 10 fresh recovery codes?"],
    ] as const) {
      m.button(open).props.onClick();
      expect(textOf(m.root)).toContain(title);
      m.button("Cancel").props.onClick();
      expect(findAll(m.root, "form")).toHaveLength(0);
    }
    const move = m.button("Move to a new device") as any;
    move.focus = vi.fn();
    move.props.onClick();
    await vi.waitFor(() => expect(textOf(m.root)).toContain("KRSX G5CT"));
    m.button("Cancel").props.onClick();
    await flush();
    expect(textOf(m.root)).not.toContain("KRSX G5CT");
    expect(move.focus).toHaveBeenCalled();
    expect(fetchMock.mock.calls.some((c) => String(c[0]).endsWith("/remove"))).toBe(false);
    m.dispose();
  });

  it.each([
    ["removed already", errRes.bind(null, "totp_not_enrolled", "gone", 409), "Authenticator app is already removed"],
    ["server error", errRes.bind(null, "internal", "remove broke", 500), "remove broke"],
    ["session ended", errRes.bind(null, "unauthenticated", "ended", 401), ""],
  ])("says what a failed removal means: %s", async (_name, reply, shown) => {
    setSessionLostHandler(vi.fn());
    const list = serve(() => jsonRes(listPayload({ totp: true })), { "/api/auth/totp/remove": reply });
    const m = mountAny(TotpPanel, {});
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Move to a new device"));
    m.button("Remove").props.onClick();
    m.submitConfirm();
    await vi.waitFor(() => expect(m.button("Remove").props.disabled).toBe(false));
    const said = findAll(m.root, "div")
      .filter((d) => d.props.class === "auth-err" || d.props.class === "auth-notice")
      .map(textOf)
      .join("|");
    if (shown) expect(said).toContain(shown);
    else expect(said).toBe("");
    // Only "already removed" reads the list again.
    expect(list.mock.calls.filter((c) => String(c[0]).endsWith("/credentials"))).toHaveLength(_name === "removed already" ? 2 : 1);
    setSessionLostHandler(undefined);
    m.dispose();
  });

  it("says nothing when the step-up is cancelled", async () => {
    serve(() => jsonRes(listPayload({ totp: true })), {
      "/api/auth/totp/remove": () => errRes("stepup_required", "verify", 401),
      "/api/auth/recovery-codes": () => errRes("stepup_required", "verify", 401),
    });
    const m = mountAny(TotpPanel, {});
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Move to a new device"));
    for (const open of ["Remove", "Make new codes"]) {
      m.button(open).props.onClick();
      m.submitConfirm();
      await vi.waitFor(() => expect(stepUpPending()).toBe(true));
      finishStepUp(false);
      await vi.waitFor(() => expect(m.button(open).props.disabled).toBe(false));
      expect(errorsOf(m.root)).toBe("");
    }
    m.dispose();
  });

  it.each([
    ["a server error", () => errRes("internal", "codes broke", 500), "500 codes broke"],
    ["an ended session", () => errRes("unauthenticated", "ended", 401), ""],
  ])("shows %s from new recovery codes only when there is something to say", async (_name, reply, shown) => {
    setSessionLostHandler(vi.fn());
    serve(() => jsonRes(listPayload()), { "/api/auth/recovery-codes": reply });
    const m = mountAny(TotpPanel, {});
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Not set up"));
    m.button("Make new codes").props.onClick();
    m.submitConfirm();
    await vi.waitFor(() => expect(m.button("Make new codes").props.disabled).toBe(false));
    expect(errorsOf(m.root)).toBe(shown);
    setSessionLostHandler(undefined);
    m.dispose();
  });

  it("leaves the reload of a shared list to the parent after a change", async () => {
    const fetchMock = serve(() => jsonRes(listPayload()), { "/api/auth/totp/remove": () => jsonRes({}) });
    const onChanged = vi.fn();
    const m = mountAny(TotpPanel, { data: () => listPayload({ totp: true }), onChanged, onFlash: vi.fn() });
    m.button("Remove").props.onClick();
    m.submitConfirm();
    await vi.waitFor(() => expect(onChanged).toHaveBeenCalledWith({ sessionsEnded: true }));
    expect(fetchMock.mock.calls.some((c) => String(c[0]).endsWith("/credentials"))).toBe(false);
    m.dispose();
  });

  it("writes results in the block without a toast, and sends one request for a double confirm", async () => {
    const fetchMock = serve(() => jsonRes(listPayload({ totp: true })), {
      "/api/auth/recovery-codes": () => jsonRes({}),
      "/api/auth/totp/remove": () => jsonRes({}),
    });
    const count = (path: string) => fetchMock.mock.calls.filter((c) => String(c[0]).endsWith(path)).length;
    const onChanged = vi.fn();
    const m = mountAny(TotpPanel, { onChanged });
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Move to a new device"));

    for (const [open, path] of [
      ["Make new codes", "/recovery-codes"],
      ["Remove", "/totp/remove"],
    ] as const) {
      m.button(open).props.onClick();
      const form = findAll(m.root, "form")[0]!;
      form.props.onSubmit({ preventDefault: vi.fn() });
      form.props.onSubmit({ preventDefault: vi.fn() });
      await vi.waitFor(() => expect(m.button(open).props.disabled).toBe(false));
      expect(count(path)).toBe(1);
    }
    const notes = findAll(m.root, "div")
      .filter((d) => d.props.class === "auth-notice")
      .map(textOf)
      .join("|");
    expect(notes).toContain("Previous recovery codes no longer work");
    expect(notes).toContain("Authenticator app removed");
    expect(onChanged.mock.calls).toEqual([[{ sessionsEnded: false }], [{ sessionsEnded: true }]]);
    m.dispose();
  });

  it.each([
    ["Remove", "/api/auth/totp/remove", true],
    ["Remove", "/api/auth/totp/remove", false],
    ["Make new codes", "/api/auth/recovery-codes", true],
    ["Make new codes", "/api/auth/recovery-codes", false],
  ])("drops the answer to %s once the panel is gone (ok=%#)", async (open, path, ok) => {
    let release!: (r: Response) => void;
    serve(() => jsonRes(listPayload({ totp: true })), { [path]: () => new Promise<Response>((r) => (release = r)) });
    const onChanged = vi.fn();
    const onFlash = vi.fn();
    const m = mountAny(TotpPanel, { onChanged, onFlash });
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Move to a new device"));
    m.button(open).props.onClick();
    m.submitConfirm();
    await vi.waitFor(() => expect(release).toBeDefined());
    m.dispose();
    release(ok ? jsonRes({ recoveryCodes: ["X"] }) : errRes("internal", "late", 500));
    await flush();
    await flush();
    expect(onFlash).not.toHaveBeenCalled();
    expect(onChanged).not.toHaveBeenCalled();
  });
});

describe("TotpSetupDialog", () => {
  beforeEach(() => {
    stubPage();
    vi.stubGlobal("sessionStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
    vi.stubGlobal("localStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
    setCsrfToken("csrf");
  });

  afterEach(() => {
    setSessionLostHandler(undefined);
    setCsrfToken("");
    vi.useRealTimers();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  function open(routes: Record<string, () => Response | Promise<Response>>) {
    const fetchMock = serve(() => jsonRes(listPayload()), { "/totp/change/begin": begun, ...routes });
    const onDone = vi.fn();
    const onCancel = vi.fn();
    const m = mountAny(TotpSetupDialog, { replacing: false, onDone, onCancel });
    const code = () => findAll(m.root, "input").find((i) => i.props.id === "totp-change-code")!;
    const submit = () => findAll(m.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    const ready = () => vi.waitFor(() => expect(textOf(m.root)).toContain("KRSX G5CT"));
    return { ...m, fetchMock, onDone, onCancel, code, submit, ready };
  }

  it("offers another try when the setup cannot start", async () => {
    let n = 0;
    const m = open({ "/totp/change/begin": () => (++n === 1 ? errRes("internal", "no secret today", 500) : begun()) });
    await vi.waitFor(() => expect(errorsOf(m.root)).toContain("no secret today"));
    m.button("Try again").props.onClick();
    await m.ready();
    expect(n).toBe(2);
    m.dispose();
  });

  it("cancels from the failed-start state", async () => {
    const m = open({ "/totp/change/begin": () => errRes("internal", "nope", 500) });
    await vi.waitFor(() => expect(errorsOf(m.root)).toContain("nope"));
    m.button("Cancel").props.onClick();
    expect(m.onCancel).toHaveBeenCalledTimes(1);
    m.dispose();
  });

  it("closes itself when the step-up is cancelled or the session has ended before it starts", async () => {
    setSessionLostHandler(vi.fn());
    const stepped = open({ "/totp/change/begin": () => errRes("stepup_required", "verify", 401) });
    await vi.waitFor(() => expect(stepUpPending()).toBe(true));
    finishStepUp(false);
    await vi.waitFor(() => expect(stepped.onCancel).toHaveBeenCalledTimes(1));
    stepped.dispose();

    const ended = open({ "/totp/change/begin": () => errRes("unauthenticated", "ended", 401) });
    await vi.waitFor(() => expect(ended.onCancel).toHaveBeenCalledTimes(1));
    ended.dispose();
  });

  it("ignores a start that finishes or fails after it is gone", async () => {
    for (const reply of [begun, () => errRes("internal", "late", 500)]) {
      let release!: (r: Response) => void;
      const m = open({ "/totp/change/begin": () => new Promise<Response>((r) => (release = r)) });
      await vi.waitFor(() => expect(release).toBeDefined());
      m.dispose();
      release(reply());
      await flush();
      expect(textOf(m.root)).not.toContain("KRSX");
      expect(m.onCancel).not.toHaveBeenCalled();
    }
  });

  it("copies and sends nothing while there is no secret", async () => {
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const m = open({ "/totp/change/begin": () => errRes("internal", "nope", 500) });
    const submit = findAll(m.root, "form")[0]!.props.onSubmit;
    const copy = findAll(m.root, "button").find((b) => textOf(b).includes("Copy"))!.props.onClick;
    await vi.waitFor(() => expect(errorsOf(m.root)).toContain("nope"));
    copy();
    await flush();
    expect(writeText).not.toHaveBeenCalled();
    submit({ preventDefault: vi.fn() }); // the form as it was while loading
    await flush();
    expect(m.fetchMock.mock.calls.some((c) => String(c[0]).endsWith("/finish"))).toBe(false);
    m.dispose();
  });

  it("asks for six digits and clears the complaint on typing", async () => {
    const m = open({});
    m.submit();
    await m.ready();
    m.submit();
    expect(errorsOf(m.root)).toContain("Enter the 6-digit code shown by your authenticator app.");
    m.code().props.onInput({ currentTarget: { value: "12" } });
    expect(errorsOf(m.root)).toBe("");
    const input = m.code();
    (input.props.onKeyDown ?? input.props["on:keydown"])({ key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn(), currentTarget: input.props });
    expect(errorsOf(m.root)).toContain("Enter the 6-digit code.");
    expect(m.fetchMock.mock.calls.some((c) => String(c[0]).endsWith("/finish"))).toBe(false);
    m.dispose();
  });

  it.each([
    ["a server error", () => errRes("internal", "finish broke", 500), "finish broke"],
    ["a cancelled step-up", () => errRes("stepup_required", "verify", 401), "requires a recent two-factor verification"],
  ])("keeps the QR code after %s", async (name, reply, shown) => {
    const m = open({ "/totp/change/finish": reply });
    await m.ready();
    m.code().props.onInput({ currentTarget: { value: "123456" } });
    if (name === "a cancelled step-up") {
      await vi.waitFor(() => expect(stepUpPending()).toBe(true));
      finishStepUp(false);
    }
    await vi.waitFor(() => expect(errorsOf(m.root)).toContain(shown));
    expect(textOf(m.root)).toContain("KRSX G5CT");
    expect(m.onDone).not.toHaveBeenCalled();
    m.dispose();
  });

  it.each([
    ["success", () => jsonRes({})],
    ["failure", () => errRes("internal", "late", 500)],
  ])("drops a late %s of the confirmation, and sends it once", async (_name, reply) => {
    let release!: (r: Response) => void;
    const m = open({ "/totp/change/finish": () => new Promise<Response>((r) => (release = r)) });
    await m.ready();
    m.code().props.onInput({ currentTarget: { value: "123456" } });
    m.submit();
    await vi.waitFor(() => expect(release).toBeDefined());
    expect(textOf(m.root)).toContain("<Confirming…>");
    m.dispose();
    release(reply());
    await flush();
    await flush();
    expect(m.onDone).not.toHaveBeenCalled();
    expect(m.fetchMock.mock.calls.filter((c) => String(c[0]).endsWith("/finish"))).toHaveLength(1);
  });

  it("copies the secret, or says to copy it by hand, then clears the line", async () => {
    const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("denied"));
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const m = open({});
    await m.ready();
    const status = () => textOf(findAll(m.root, "span").find((s) => s.props.role === "status")!);
    vi.useFakeTimers();
    m.button("Copy secret").props.onClick();
    await vi.advanceTimersByTimeAsync(0);
    expect(writeText).toHaveBeenCalledWith("KRSXG5CTMVRXEZLU");
    expect(status()).toBe("Copied.");
    m.button("Copy secret").props.onClick();
    await vi.advanceTimersByTimeAsync(0);
    expect(status()).toBe("Select the secret and press Ctrl-c.");
    await vi.advanceTimersByTimeAsync(4000);
    expect(status()).toBe("");
    m.dispose();
  });

  it("says nothing about a copy that ends after it is gone", async () => {
    for (const ok of [true, false]) {
      let settle!: () => void;
      vi.stubGlobal("navigator", { clipboard: { writeText: () => new Promise<void>((res, rej) => (settle = () => (ok ? res() : rej(new Error("no"))))) } });
      const m = open({});
      await m.ready();
      const span = findAll(m.root, "span").find((s) => s.props.role === "status")!;
      m.button("Copy secret").props.onClick();
      m.dispose();
      settle();
      await flush();
      expect(textOf(span)).toBe("");
    }
  });

});
