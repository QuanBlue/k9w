import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../../test/renderer";
import SessionsPanel from "./SessionsPanel";

const flush = () => new Promise<void>((r) => setImmediate(r));

function jsonRes(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}
function errRes(code: string, message: string, status: number) {
  return jsonRes({ error: { code, message } }, status);
}

const session = (over: Record<string, unknown> = {}) => ({
  id: "s1",
  current: false,
  createdAt: "2026-03-04T10:00:00Z",
  lastSeenAt: "2026-03-04T10:05:00Z",
  address: "10.0.0.1",
  agent: "Firefox",
  ...over,
});

class FakeInput {}

describe("SessionsPanel", () => {
  beforeEach(() => {
    vi.stubGlobal("HTMLInputElement", FakeInput);
    vi.stubGlobal("document", {
      activeElement: null,
      querySelector: () => null,
      querySelectorAll: () => [],
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
  });
  afterEach(() => vi.unstubAllGlobals());

  function mount(opts: { autoFocus?: boolean; onFlash?: (m: string, l?: string) => void } = {}) {
    const root = createNode("root");
    let focusPanel: (() => void) | undefined;
    let reloadPanel: (() => void) | undefined;
    const dispose = render(
      () =>
        createComponent(SessionsPanel as any, {
          autoFocus: opts.autoFocus ?? true,
          focusRef: (fn: () => void) => (focusPanel = fn),
          reloadRef: (fn: () => void) => (reloadPanel = fn),
          onFlash: opts.onFlash,
        }) as any,
      root,
    );
    const body = findAll(root, "div").find((d) => String(d.props.class).includes("sessions"))!;
    const scrollIntoView = vi.fn();
    (body as any).scrollIntoView = scrollIntoView;
    (body as any).closest = () => null;
    (body as any).querySelector = (sel: string) => {
      if (sel === ".passkeys-list") return findAll(root, "div").find((d) => d.props.class === "passkeys-list") ?? null;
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

  it("shows loading, renders sessions with fallbacks, handles keyboard/click navigation and focus/reload handles", async () => {
    let resolveList!: (r: Response) => void;
    const fetchMock = vi.fn(
      () =>
        new Promise<Response>((r) => {
          resolveList = r;
        }),
    );
    vi.stubGlobal("fetch", fetchMock);
    const t = mount();
    expect(textOf(t.root)).toContain("Loading");
    expect(findAll(t.root, "button").some((b) => textOf(b).includes("Close"))).toBe(false);

    resolveList(
      jsonRes({
        idleSeconds: 1800,
        sessions: [session({ id: "cur", current: true }), session({ id: "other", address: "", agent: "" })],
      }),
    );
    await flush();

    expect(textOf(t.root)).toContain("30 min without activity");
    expect(textOf(t.root)).toContain("10.0.0.1 · Firefox (this session)");
    expect(textOf(t.root)).toContain("unknown address · unknown browser");

    // Ignored keys (input, add/rename/unrelated) and move outside list
    expect(t.key("d", { target: new FakeInput() }).preventDefault).not.toHaveBeenCalled();
    expect(t.key("a").preventDefault).not.toHaveBeenCalled();
    expect(t.key("r").preventDefault).not.toHaveBeenCalled();
    expect(t.key("x").preventDefault).not.toHaveBeenCalled();
    expect(t.key("j", { target: { tagName: "DIV", closest: () => null } }).preventDefault).not.toHaveBeenCalled();

    // Trying to end the current session via 'd' shows note
    const dCur = t.key("d");
    expect(dCur.preventDefault).toHaveBeenCalled();
    expect(textOf(t.root)).toContain("this is the session you are using");

    // Move down with 'j' selects second row and scrolls it into view
    const jEv = t.key("j");
    expect(jEv.preventDefault).toHaveBeenCalled();
    expect(t.scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });

    // Click first row selects it back, then click second row
    const rows = findAll(t.root, "div").filter((d) => d.props.role === "option");
    rows[0]!.props.onClick();
    expect(rows[0]!.props["aria-selected"]).toBe(true);
    rows[1]!.props.onClick();
    expect(rows[1]!.props["aria-selected"]).toBe(true);

    // Pressing 'd' on other session opens ConfirmDialog with fallback text, Cancel closes it
    t.key("d");
    expect(textOf(t.root)).toContain("End session");
    expect(textOf(t.root)).toContain("unknown browser");
    expect(textOf(t.root)).toContain("an unknown address");
    const cancelBtn = findAll(t.root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancelBtn.props.onClick();
    await flush();
    expect(textOf(t.root)).not.toContain("Sign out");

    // focusRef focuses the list and reloadRef fetches again
    const list = findAll(t.root, "div").find((d) => d.props.class === "passkeys-list")!;
    const listFocus = vi.spyOn(list, "focus");
    t.focusPanel();
    expect(listFocus).toHaveBeenCalled();
    fetchMock.mockResolvedValueOnce(jsonRes({ idleSeconds: 1800, sessions: [session({ id: "cur", current: true })] }));
    t.reloadPanel();
    await flush();
    expect(findAll(t.root, "div").filter((d) => d.props.role === "option")).toHaveLength(1);
    t.dispose();
    // A focus request that arrives after the panel left does nothing.
    listFocus.mockClear();
    t.focusPanel();
    expect(listFocus).not.toHaveBeenCalled();

    // Missing idleSeconds falls back to 0 min
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ sessions: [] })));
    const tEmpty = mount();
    await flush();
    expect(textOf(tEmpty.root)).toContain("0 min without activity");
    tEmpty.dispose();
  });

  it("does not steal focus on load when autoFocus is false and focus is elsewhere", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ idleSeconds: 600, sessions: [session()] })));
    (document as any).activeElement = { tagName: "DIV", closest: (s: string): object | null => (s === ".passkeys" ? {} : null) };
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

  it("ends a session, handles session_not_found, generic end error, and busy guard", async () => {
    let deleteCall = 0;
    let holdDelete: ((r: Response) => void) | undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        if (url === "/api/auth/sessions" && (!init?.method || init.method === "GET")) {
          return jsonRes({ idleSeconds: 600, sessions: [session({ id: "s2", address: "1.2.3.4", agent: "Chrome" })] });
        }
        deleteCall++;
        if (deleteCall === 1) {
          return new Promise<Response>((r) => {
            holdDelete = r;
          });
        }
        if (deleteCall === 2) return errRes("session_not_found", "gone", 404);
        return errRes("internal", "boom", 500);
      }),
    );

    const t = mount();
    await flush();

    // Open confirm via End session button and confirm
    const endBtn = () => findAll(t.root, "button").find((b) => textOf(b).includes("End session"))!;
    endBtn().props.onClick();
    expect(textOf(t.root)).toContain("Chrome");
    expect(textOf(t.root)).toContain("1.2.3.4");
    const submitConfirm = () => findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    submitConfirm();

    // While busy, pressing 'd' is ignored
    t.key("d");
    expect(textOf(t.root)).not.toContain("Sign out");

    holdDelete!(jsonRes({}));
    await flush();
    expect(textOf(t.root)).toContain("session ended");

    // Second delete -> session_not_found
    endBtn().props.onClick();
    submitConfirm();
    await flush();
    expect(textOf(t.root)).toContain("that session had ended already");

    // Third delete -> 500 error
    endBtn().props.onClick();
    submitConfirm();
    await flush();
    expect(textOf(t.root)).toContain("500 boom");
    t.dispose();

    // End all other sessions when >1 non-current sessions exist
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        if (url === "/api/auth/sessions" && (!init?.method || init.method === "GET")) {
          return jsonRes({
            idleSeconds: 600,
            sessions: [
              session({ id: "cur", current: true }),
              session({ id: "o1" }),
              session({ id: "o2" }),
            ],
          });
        }
        calls.push(`${init?.method}:${url}:${String(init?.body ?? "")}`);
        return jsonRes({});
      }),
    );
    const tAll = mount();
    await flush();
    const endAllBtn = findAll(tAll.root, "button").find((b) => textOf(b).includes("End other sessions"))!;
    expect(endAllBtn).toBeDefined();
    endAllBtn.props.onClick();
    expect(textOf(tAll.root)).toContain("Sign out all 2 other sessions");
    findAll(tAll.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(calls).toEqual([
      'POST:/api/auth/sessions/revoke:{"id":"o1"}',
      'POST:/api/auth/sessions/revoke:{"id":"o2"}',
    ]);
    tAll.dispose();

    // End all other sessions ignores session_not_found and reports non-not-found errors after reload
    let revokeMode: "not_found" | "fail" = "not_found";
    let holdReload: ((r: Response) => void) | undefined;
    let listCalls = 0;
    const listPayload = () => ({
      idleSeconds: 600,
      sessions: [session({ id: "cur", current: true }), session({ id: "o1" }), session({ id: "o2" })],
    });
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        if (url === "/api/auth/sessions" && (!init?.method || init.method === "GET")) {
          listCalls++;
          if (revokeMode === "fail" && listCalls >= 3) {
            return new Promise<Response>((r) => {
              holdReload = r;
            });
          }
          return jsonRes(listPayload());
        }
        if (revokeMode === "not_found") return errRes("session_not_found", "gone", 404);
        return errRes("internal", "revoke failed", 500);
      }),
    );
    const tAllErr = mount();
    await flush();
    findAll(tAllErr.root, "button").find((b) => textOf(b).includes("End other sessions"))!.props.onClick();
    findAll(tAllErr.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(textOf(tAllErr.root)).toContain("ended 2 other sessions");

    revokeMode = "fail";
    const beforeFailLoads = listCalls;
    findAll(tAllErr.root, "button").find((b) => textOf(b).includes("End other sessions"))!.props.onClick();
    findAll(tAllErr.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await vi.waitFor(() => expect(textOf(tAllErr.root)).toContain("500 revoke failed"));
    expect(listCalls).toBe(beforeFailLoads + 1);
    holdReload!(jsonRes(listPayload()));
    await flush();
    tAllErr.dispose();
  });

  it("sends the results to the toast when it has one", async () => {
    let deleteCall = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init?: RequestInit) => {
        if (url === "/api/auth/sessions" && (!init?.method || init.method === "GET")) {
          return jsonRes({ idleSeconds: 600, sessions: [session({ id: "cur", current: true }), session({ id: "s2", agent: "Chrome" })] });
        }
        deleteCall++;
        if (deleteCall === 1) return jsonRes({});
        if (deleteCall === 2) return errRes("session_not_found", "gone", 404);
        return errRes("internal", "boom", 500);
      }),
    );
    const onFlash = vi.fn();
    const t = mount({ onFlash });
    await flush();

    t.key("d");
    expect(onFlash).toHaveBeenLastCalledWith("this is the session you are using: sign out instead (:logout)", "warn");
    expect(textOf(t.root)).not.toContain("this is the session you are using");

    t.key("j");
    const endBtn = () => findAll(t.root, "button").find((b) => textOf(b).includes("End session"))!;
    const submitConfirm = () => findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    endBtn().props.onClick();
    submitConfirm();
    await flush();
    expect(onFlash).toHaveBeenLastCalledWith("session ended", "ok");
    endBtn().props.onClick();
    submitConfirm();
    await flush();
    expect(onFlash).toHaveBeenLastCalledWith("that session had ended already", "warn");
    endBtn().props.onClick();
    submitConfirm();
    await flush();
    expect(onFlash).toHaveBeenLastCalledWith("500 boom", "err");
    expect(textOf(t.root)).not.toContain("boom");
    t.dispose();
  });

  it("handles initial load failure, empty list focus fallback, and unmount while loading", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => errRes("internal", "down", 500)));
    const t1 = mount();
    await flush();
    expect(textOf(t1.root)).toContain("500 down");
    expect(textOf(t1.root)).not.toContain("Loading");
    t1.dispose();

    // Unmount before initial fetch resolves hits !alive guard
    let resolveLate!: (r: Response) => void;
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((r) => {
            resolveLate = r;
          }),
      ),
    );
    const t2 = mount();
    t2.dispose();
    resolveLate(jsonRes({ idleSeconds: 60, sessions: [] }));
    await flush();
  });
  it.each([
    ["the admin side menu", { tagName: "DIV", closest: (s: string): object | null => (s === ".admin-side" ? {} : null) }, false],
    ["the other profile panel", { tagName: "DIV", closest: (s: string): object | null => (s === ".passkeys" ? {} : null) }, false],
    ["a button elsewhere", { tagName: "BUTTON", closest: (): object | null => null }, false],
    ["a field elsewhere", { tagName: "INPUT", closest: (): object | null => null }, false],
    ["nothing in particular", { tagName: "DIV", closest: (): object | null => null }, true],
    ["a button of its own", { tagName: "BUTTON", inside: true, closest: (): object | null => null }, true],
  ] as const)("on load with the focus on %s, takes the focus: %#", async (_where, active, takes) => {
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ idleSeconds: 600, sessions: [session()] })));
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

  it("counts a single other session in the singular when the others ended while the dialog was open", async () => {
    let others = ["s2", "s3"];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, init?: RequestInit) =>
        !init?.method || init.method === "GET"
          ? jsonRes({ idleSeconds: 600, sessions: [session({ id: "cur", current: true }), ...others.map((id) => session({ id }))] })
          : jsonRes({}),
      ),
    );
    const onFlash = vi.fn();
    const t = mount({ onFlash });
    await flush();
    findAll(t.root, "button").find((b) => textOf(b).includes("End other sessions"))!.props.onClick();
    others = ["s2"];
    t.reloadPanel();
    await flush();
    findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    await flush();
    expect(onFlash).toHaveBeenCalledWith("ended 1 other session", "ok");
    t.dispose();
  });

});
