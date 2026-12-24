import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { finishStepUp, stepUpPending } from "../stepup";

vi.mock("../../test/renderer", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../test/renderer")>();
  return {
    ...actual,
    createElement: (tag: string) => {
      const n = actual.createElement(tag) as any;
      n.select = vi.fn();
      return n;
    },
  };
});

import { createComponent, createNode, findAll, render, textOf } from "../../test/renderer";
import PasskeysPanel from "./PasskeysPanel";

const flush = () => new Promise<void>((r) => setImmediate(r));

function jsonRes(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}
function errRes(code: string, message: string, status: number) {
  return jsonRes({ error: { code, message } }, status);
}

const bytes = (...b: number[]) => new Uint8Array(b).buffer;
const made = {
  id: "AQI",
  rawId: bytes(1, 2),
  type: "public-key",
  response: { clientDataJSON: bytes(3), attestationObject: bytes(4), getTransports: () => ["internal"] },
} as unknown as PublicKeyCredential;

const listPayload = (over: Record<string, unknown> = {}) => ({
  available: true,
  reason: "",
  rpId: "k9w.local",
  max: 5,
  totp: true,
  recoveryCodes: 8,
  credentials: [
    { id: "k1", label: "Laptop", createdAt: "2026-03-04T10:00:00Z", lastUsedAt: "2026-03-04T11:00:00Z", usable: true },
  ],
  ...over,
});

const beginPayload = (extra: Record<string, unknown> = {}) => ({
  publicKey: {
    rp: { id: "k9w.local", name: "k9w" },
    challenge: "AQ",
    user: { id: "Ag", name: "alice", displayName: "alice" },
    pubKeyCredParams: [{ type: "public-key", alg: -7 }],
  },
  ...extra,
});

class FakeInput {}

describe("PasskeysPanel", () => {
  beforeEach(() => {
    vi.stubGlobal("HTMLInputElement", FakeInput);
    vi.stubGlobal("PublicKeyCredential", function () {});
    vi.stubGlobal("navigator", { credentials: { create: vi.fn(async () => made) } });
    vi.stubGlobal("document", {
      activeElement: null,
      querySelector: () => null,
      querySelectorAll: () => [],
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
  });
  afterEach(() => vi.unstubAllGlobals());

  function mount(opts: { onFlash?: (m: string) => void; onChanged?: () => void; autoFocus?: boolean } = {}) {
    const root = createNode("root");
    let focusPanel: (() => void) | undefined;
    let reloadPanel: (() => void) | undefined;
    const dispose = render(
      () =>
        createComponent(PasskeysPanel as any, {
          onFlash: opts.onFlash,
          onChanged: opts.onChanged,
          autoFocus: opts.autoFocus ?? true,
          focusRef: (fn: () => void) => (focusPanel = fn),
          reloadRef: (fn: () => void) => (reloadPanel = fn),
        }) as any,
      root,
    );
    const body = findAll(root, "div").find((d) => String(d.props.class) === "passkeys auth-form acct-form")!;
    const scrollIntoView = vi.fn();
    (body as any).scrollIntoView = scrollIntoView;
    (body as any).closest = () => null;
    (body as any).querySelector = (sel: string) => {
      if (sel === ".passkeys-list") return findAll(root, "div").find((d) => d.props.class === "passkeys-list") ?? null;
      if (sel === ".passkeys-add:not([disabled])") {
        return findAll(root, "button").find((b) => String(b.props.class).includes("passkeys-add") && !b.props.disabled) ?? null;
      }
      const m = sel.match(/\[data-row="(\d+)"\]/);
      if (m) {
        const row = findAll(root, "div").find((d) => d.props["data-row"] === Number(m[1]));
        if (row) (row as any).scrollIntoView = scrollIntoView;
        return row ?? null;
      }
      return null;
    };
    const key = (k: string, extra: Record<string, unknown> = {}) => {
      const e = {
        key: k,
        ctrlKey: false,
        metaKey: false,
        altKey: false,
        target: body,
        preventDefault: vi.fn(),
        stopPropagation: vi.fn(),
        ...extra,
      };
      body.props["on:keydown"](e);
      return e;
    };
    return { root, body, key, scrollIntoView, focusPanel: () => focusPanel?.(), reloadPanel: () => reloadPanel?.(), dispose };
  }

  it("renders loading, unavailable, unsupported, empty, max, tags, and keyboard/mouse navigation", async () => {
    let resolveFirst!: (r: Response) => void;
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((r) => {
            resolveFirst = r;
          }),
      ),
    );
    const t = mount();
    expect(textOf(t.root)).toContain("Loading");
    // No outer Modal wrapper or Close button in panel form
    expect(findAll(t.root, "button").some((b) => textOf(b).includes("Close"))).toBe(false);
    // Pressing 'a' while loading shows "loading" note; 'r' does nothing
    t.key("a");
    expect(textOf(t.root)).toContain("loading");
    t.key("r");

    resolveFirst(
      jsonRes(
        listPayload({
          totp: false,
          recoveryCodes: 3,
          max: 3,
          credentials: [
            { id: "k1", label: "Key1", usable: false, suspect: true },
            { id: "k2", label: "Key2", usable: false, suspect: false },
            { id: "k3", label: "Key3", usable: true, unverified: true },
          ],
        }),
      ),
    );
    await flush();

    const txt = textOf(t.root);
    expect(txt).toContain("It works at k9w.local only");
    expect(txt).toContain("(disabled: may be copied, delete it)");
    expect(txt).toContain("(not usable here)");
    expect(txt).toContain("(no PIN: cannot confirm actions)");

    // At max: 'a' sets note
    t.key("a");
    expect(textOf(t.root)).toContain("at most 3 passkeys");

    // Keyboard guards: input target, unknown key, move outside list
    expect(t.key("j", { target: new FakeInput() }).preventDefault).not.toHaveBeenCalled();
    expect(t.key("z").preventDefault).not.toHaveBeenCalled();
    expect(t.key("j", { target: { closest: () => null } }).preventDefault).not.toHaveBeenCalled();

    // Move selection with j, click, dblclick
    t.key("j");
    expect(t.scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
    const rows = findAll(t.root, "div").filter((d) => d.props.role === "option");
    rows[0]!.props.onClick();
    expect(rows[0]!.props["aria-selected"]).toBe(true);
    rows[0]!.props.onDblClick();
    expect(textOf(t.root)).toContain("Rename passkey");

    // Cancel rename (unchanged) closes immediately
    const cancelRename = findAll(t.root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancelRename.props.onClick();
    await flush();
    expect(textOf(t.root)).not.toContain("Rename passkey");

    // focusRef scrolls and focuses the list
    const list = findAll(t.root, "div").find((d) => d.props.class === "passkeys-list")!;
    const listFocus = vi.spyOn(list, "focus");
    t.focusPanel();
    expect(t.scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
    expect(listFocus).toHaveBeenCalled();
    t.reloadPanel();
    await flush();
    expect(vi.mocked(fetch).mock.calls.filter((c) => String(c[0]).endsWith("/credentials")).length).toBeGreaterThan(1);
    t.dispose();
    // A focus request that arrives after the panel left does nothing.
    listFocus.mockClear();
    t.focusPanel();
    expect(listFocus).not.toHaveBeenCalled();
  });

  it("does not steal focus on load when autoFocus is false and focus is elsewhere", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes(listPayload())));
    const other = { tagName: "DIV", closest: (s: string): object | null => (s === ".sessions" ? {} : null) };
    (document as any).activeElement = other;
    const t = mount({ autoFocus: false });
    const bodyFocus = vi.spyOn(t.body, "focus");
    await flush();
    const list = findAll(t.root, "div").find((d) => d.props.class === "passkeys-list")!;
    const listFocus = vi.spyOn(list, "focus");
    await flush();
    expect(bodyFocus).not.toHaveBeenCalled();
    expect(listFocus).not.toHaveBeenCalled();
    t.dispose();
  });

  it("handles unavailable server, unsupported browser, empty list, single non-totp factor, load error, and unmount", async () => {
    // Unavailable with reason and without reason
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes(listPayload({ available: false, reason: "no HTTPS", credentials: [] }))));
    const t1 = mount();
    await flush();
    expect(textOf(t1.root)).toContain("Passkeys cannot be used here: no HTTPS");
    expect(textOf(t1.root)).toContain("No passkeys yet");
    t1.dispose();

    vi.stubGlobal("fetch", vi.fn(async () => jsonRes(listPayload({ available: false, reason: "", credentials: [] }))));
    const t1b = mount();
    await flush();
    t1b.key("a");
    expect(textOf(t1b.root)).toContain("passkeys are not available on this server");
    t1b.dispose();

    // Unsupported browser
    vi.stubGlobal("PublicKeyCredential", undefined);
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes(listPayload({ totp: false, recoveryCodes: 4 }))));
    const t2 = mount();
    await flush();
    expect(textOf(t2.root)).toContain("only second factor besides the recovery codes (4 left)");
    t2.key("a");
    expect(textOf(t2.root)).toContain("this browser cannot use passkeys here");
    t2.dispose();

    // Load error
    vi.stubGlobal("fetch", vi.fn(async () => errRes("internal", "fail", 500)));
    const t3 = mount();
    await flush();
    expect(textOf(t3.root)).toContain("500 fail");
    t3.dispose();

    // Unmount before load resolves
    let resolveLate!: (r: Response) => void;
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((r) => (resolveLate = r))));
    const t4 = mount();
    t4.dispose();
    resolveLate(jsonRes(listPayload()));
    await flush();
  });

  it("adds a passkey (validation, passwordRequired, step-up cancel, error, recovery codes, and no codes)", async () => {
    let beginCall = 0;
    let finishCall = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url.endsWith("/credentials")) return jsonRes(listPayload({ credentials: [] }));
        if (url.endsWith("register/begin")) {
          beginCall++;
          if (beginCall === 1) return errRes("stepup_required", "verify", 401);
          if (beginCall === 2) return errRes("internal", "boom", 500);
          if (beginCall === 3 || beginCall === 4) return jsonRes(beginPayload({ passwordRequired: true }));
          return jsonRes(beginPayload());
        }
        finishCall++;
        if (finishCall === 1 || finishCall === 2) return jsonRes({ id: "k-new", recoveryCodes: ["r1", "r2"] });
        return jsonRes({ id: "k-new2" });
      }),
    );

    const onFlash = vi.fn();
    const t = mount({ onFlash });
    await flush();

    // Click Add button
    const addBtn = () => findAll(t.root, "button").find((b) => String(b.props.class).includes("passkeys-add"))!;
    addBtn().props.onClick();
    expect(textOf(t.root)).toContain("Add a passkey");

    const addForm = () => findAll(t.root, "form").find((f) => String(f.props.class).includes("passkey-add"))!;
    const nameInput = () => findAll(t.root, "input").find((i) => i.props.id === "passkey-name")!;

    // Invalid empty name
    nameInput().props.onInput({ currentTarget: { value: "   " } });
    await addForm().props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(t.root)).toContain("give the passkey a name");

    // Valid name, beginCall 1 -> stepup_required -> cancel stepup
    nameInput().props.onInput({ currentTarget: { value: "Work key" } });
    const p1 = addForm().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(stepUpPending()).toBe(true);
    finishStepUp(false);
    await p1;
    await flush();
    expect(textOf(t.root)).toContain("adding a passkey needs a recent two-factor verification");

    // beginCall 2 -> generic 500 error
    await addForm().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).toContain("500 boom");

    // beginCall 3 -> passwordRequired reveals password input
    await addForm().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    const passInput = () => findAll(t.root, "input").find((i) => i.props.id === "passkey-password")!;
    expect(passInput()).toBeDefined();
    expect(textOf(t.root)).toContain("enter your password, then press OK again");

    // Empty password rejected
    (passInput() as any).value = "";
    await addForm().props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(t.root)).toContain("enter your password");

    // Valid password -> finishCall 1 returns recovery codes -> opens CodesDialog
    (passInput() as any).value = "my-password";
    await addForm().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(onFlash).toHaveBeenCalledWith('passkey "Work key" added', "ok");
    expect(textOf(t.root)).toContain("Save your recovery codes");
    expect(textOf(t.root)).toContain("r1");
    expect(textOf(t.root)).toContain("r2");

    // Copy codes failure leaves label unchanged
    const writeText = vi.fn().mockRejectedValueOnce(new Error("denied")).mockResolvedValueOnce(undefined);
    vi.stubGlobal("navigator", { credentials: { create: vi.fn(async () => made) }, clipboard: { writeText } });
    const copyBtn = () => findAll(t.root, "button").find((b) => textOf(b).includes("Copy codes") || textOf(b).includes("Copied"))!;
    copyBtn().props.onClick();
    await flush();
    expect(writeText).toHaveBeenCalledWith("r1\nr2");
    expect(textOf(copyBtn())).toContain("Copy codes");

    // Closing CodesDialog via backdrop before checking "saved" asks before losing codes silently
    const backdrops = () => findAll(t.root, "div").filter((d) => String(d.props.class).includes("menu-backdrop"));
    const lastBackdrop = () => backdrops()[backdrops().length - 1]!;
    lastBackdrop().props.onMouseDown({ target: lastBackdrop(), currentTarget: lastBackdrop(), preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).toContain("Close without saving?");
    expect(textOf(t.root)).toContain("r1");
    await findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).not.toContain("Save your recovery codes");

    // Second add with recovery codes -> Done starts disabled until saved checkbox checked; Copy codes works
    addBtn().props.onClick();
    await addForm().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    copyBtn().props.onClick();
    await flush();
    expect(textOf(copyBtn())).toContain("Copied");
    const doneBtn = findAll(t.root, "button").find((b) => textOf(b).includes("Done"))!;
    expect(doneBtn.props.disabled).toBe(true);
    const savedCb = findAll(t.root, "input").find((i) => i.props.type === "checkbox")!;
    savedCb.props.onChange({ currentTarget: { checked: true } });
    expect(doneBtn.props.disabled).toBe(false);
    doneBtn.props.onClick();
    await flush();
    expect(textOf(t.root)).not.toContain("Save your recovery codes");

    // Reopen AddDialog, cancel via backdrop, then reopen and succeed without recovery codes
    addBtn().props.onClick();
    lastBackdrop().props.onMouseDown({ target: lastBackdrop(), currentTarget: lastBackdrop(), preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).not.toContain("Add a passkey");

    addBtn().props.onClick();
    await addForm().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).not.toContain("Add a passkey");
    t.dispose();
  });

  it("handles AddDialog busy guard, cancel discard guard, and abort during begin/ceremony", async () => {
    let resolveBegin!: (r: Response) => void;
    let rejectCreate!: (e: unknown) => void;
    let step = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url.endsWith("/credentials")) return jsonRes(listPayload({ credentials: [] }));
        step++;
        if (step === 1) return new Promise<Response>((r) => (resolveBegin = r));
        return jsonRes(beginPayload());
      }),
    );

    const t = mount();
    await flush();
    t.key("a");
    const addForm = () => findAll(t.root, "form").find((f) => String(f.props.class).includes("passkey-add"))!;

    // Busy guard + abort after beginRegistration resolves
    const sub1 = addForm().props.onSubmit({ preventDefault: vi.fn() });
    await addForm().props.onSubmit({ preventDefault: vi.fn() }); // busy guard
    const cancelBtn = findAll(t.root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancelBtn.props.onClick(); // unchanged name -> closes immediately & aborts ceremony
    resolveBegin(jsonRes(beginPayload()));
    await sub1;
    await flush();

    // Abort in catch during createCredential
    vi.stubGlobal("navigator", {
      credentials: {
        create: vi.fn(
          () =>
            new Promise((_res, rej) => {
              rejectCreate = rej;
            }),
        ),
      },
    });
    t.key("a");
    const sub2 = addForm().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).toContain("Waiting for the passkey");
    t.dispose(); // aborts ceremony
    rejectCreate(new DOMException("aborted", "AbortError"));
    await sub2;
    await flush();
  });

  it("renames and deletes passkeys including errors, cancelled step-up, busy guard, and onChanged notification", async () => {
    let renameCall = 0;
    let deleteCall = 0;
    let holdDelete: ((r: Response) => void) | undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url.endsWith("/credentials")) return jsonRes(listPayload());
        if (url.endsWith("/api/me")) return jsonRes({ username: "alice", csrfToken: "t2" });
        if (url.endsWith("credentials/rename")) {
          renameCall++;
          if (renameCall === 1) return errRes("stepup_required", "verify", 401);
          if (renameCall === 2) return errRes("invalid_label", "bad label", 400);
          return jsonRes({});
        }
        if (url.endsWith("credentials/delete")) {
          deleteCall++;
          if (deleteCall === 1) return errRes("stepup_required", "verify", 401);
          if (deleteCall === 2) return errRes("last_factor", "keep one", 409);
          return new Promise<Response>((r) => (holdDelete = r));
        }
        return jsonRes({});
      }),
    );

    const onChanged = vi.fn();
    const t = mount({ onChanged });
    await flush();

    // Open AddDialog when credentials is non-empty to cover nextName(keys().map(...))
    t.key("a");
    expect(textOf(t.root)).toContain("Add a passkey");
    const backdrops = () => findAll(t.root, "div").filter((d) => String(d.props.class).includes("menu-backdrop"));
    const lastBackdrop = () => backdrops()[backdrops().length - 1]!;
    lastBackdrop().props.onMouseDown({ target: lastBackdrop(), currentTarget: lastBackdrop(), preventDefault: vi.fn() });
    await flush();

    // Click Rename button, close via backdrop, then reopen
    const renameBtn = () => findAll(t.root, "button").find((b) => textOf(b).includes("Rename"))!;
    renameBtn().props.onClick();
    lastBackdrop().props.onMouseDown({ target: lastBackdrop(), currentTarget: lastBackdrop(), preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).not.toContain("Rename passkey");

    renameBtn().props.onClick();
    const renameForm = () => findAll(t.root, "form").find((f) => String(f.props.class).includes("passkey-rename"))!;
    const renameInput = () => findAll(t.root, "input").find((i) => i.props.id === "passkey-newname")!;

    // Same name closes without API call
    await renameForm().props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(t.root)).not.toContain("Rename passkey");

    // Reopen, test invalid name, cancelled step-up, error, and success
    renameBtn().props.onClick();
    renameInput().props.onInput({ currentTarget: { value: "  " } });
    await renameForm().props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(t.root)).toContain("give the passkey a name");

    renameInput().props.onInput({ currentTarget: { value: "Desktop" } });
    const r1 = renameForm().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(stepUpPending()).toBe(true);
    // Busy guard while rename is in flight
    await renameForm().props.onSubmit({ preventDefault: vi.fn() });
    finishStepUp(false);
    await r1;
    await flush();
    expect(textOf(t.root)).toContain("Rename passkey");

    // Error on rename
    await renameForm().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).toContain("bad label");

    // Success on rename
    await renameForm().props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(t.root)).toContain('renamed to "Desktop"');

    // Delete flow: open via Delete button, confirm -> cancelled step-up
    const delBtn = () => findAll(t.root, "button").find((b) => textOf(b).includes("Delete"))!;
    const submitConfirm = () => findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });

    delBtn().props.onClick();
    expect(textOf(t.root)).toContain("Delete passkey");
    submitConfirm();
    await flush();
    expect(stepUpPending()).toBe(true);
    // act() while busy is ignored
    t.key("a");
    finishStepUp(false);
    await flush();

    // Delete -> last_factor error
    delBtn().props.onClick();
    submitConfirm();
    await flush();
    expect(textOf(t.root)).toContain("keep one");
    expect(onChanged).not.toHaveBeenCalled();

    // Delete -> success
    delBtn().props.onClick();
    submitConfirm();
    await flush();
    holdDelete!(jsonRes({}));
    await flush();
    expect(textOf(t.root)).toContain('passkey "Laptop" deleted');
    expect(onChanged).toHaveBeenCalledTimes(1);
    t.dispose();
  });
  it.each([
    ["the admin side menu", { tagName: "DIV", closest: (s: string): object | null => (s === ".admin-side" ? {} : null) }, false],
    ["the other profile panel", { tagName: "DIV", closest: (s: string): object | null => (s === ".passkeys" ? {} : null) }, false],
    ["a button elsewhere", { tagName: "BUTTON", closest: (): object | null => null }, false],
    ["a field elsewhere", { tagName: "INPUT", closest: (): object | null => null }, false],
    ["nothing in particular", { tagName: "DIV", closest: (): object | null => null }, true],
    ["a button of its own", { tagName: "BUTTON", inside: true, closest: (): object | null => null }, true],
  ] as const)("on load with the focus on %s, takes the focus: %#", async (_where, active, takes) => {
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes(listPayload())));
    (document as any).activeElement = active;
    const t = mount();
    const focus = vi.fn();
    (t.body as any).contains = (el: { inside?: boolean }) => !!el.inside;
    (t.body as any).querySelector = () => ({ focus });
    await flush();
    await flush();
    expect(focus.mock.calls.length > 0).toBe(takes);
    t.dispose();
  });

});
