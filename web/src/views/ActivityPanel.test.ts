import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { noteServerTimezone, setPersonalTimezone } from "../timezone";
import ActivityPanel from "./ActivityPanel";

const flush = () => new Promise<void>((r) => setImmediate(r));

function jsonRes(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

describe("ActivityPanel", () => {
  beforeEach(() => {
    const store = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => store.set(k, v),
      removeItem: (k: string) => store.delete(k),
    });
    vi.stubGlobal("document", {
      activeElement: null,
      getElementById: () => null,
      querySelector: () => null,
      querySelectorAll: () => [],
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
    noteServerTimezone("UTC");
    setPersonalTimezone("");
  });

  afterEach(() => {
    noteServerTimezone("");
    setPersonalTimezone("");
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("renders events, pod memory note, 2FA login label, admin actor without IP, filters, Load more and timezone updates", async () => {
    const calls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        const u = String(url);
        calls.push(u);
        if (u.includes("/api/auth/webauthn/credentials")) {
          return jsonRes({ available: true, reason: "", rpId: "k9w.local", max: 10, totp: true, recoveryCodes: 8, credentials: [] });
        }
        if (u.includes("before=")) {
          return jsonRes({
            source: "memory",
            since: "2026-06-15T08:00:00Z",
            more: false,
            events: [
              {
                time: "2026-06-15T09:00:00Z",
                user: "alice",
                sourceIP: "203.0.113.10",
                action: "apply",
                resource: "deployments",
                namespace: "prod",
                name: "api",
                outcome: "success",
              },
            ],
          });
        }
        return jsonRes({
          source: "memory",
          since: "2026-06-15T08:00:00Z",
          more: true,
          events: [
            {
              time: "2026-06-15T12:00:00Z",
              user: "alice",
              sourceIP: "203.0.113.10",
              action: "totp_verify",
              resource: "auth",
              outcome: "success",
            },
            {
              time: "2026-06-15T11:59:55Z",
              user: "alice",
              sourceIP: "203.0.113.10",
              action: "login",
              resource: "auth",
              outcome: "success",
            },
            {
              time: "2026-06-15T11:00:00Z",
              user: "superadmin",
              sourceIP: "198.51.100.99",
              action: "user_reset_2fa",
              resource: "users",
              name: "alice",
              outcome: "success",
              detail: "secret-admin-detail",
            },
          ],
        });
      }),
    );

    const root = createNode("root");
    const dispose = render(() => createComponent(ActivityPanel as any, { username: "alice", reads: "all" }) as any, root);
    await vi.waitFor(() => expect(textOf(root)).toContain("Signed in (authenticator)"));

    // Only limit param on first call
    const firstActCall = calls.find((u) => u.includes("/api/auth/activity"))!;
    expect(firstActCall).toBe("/api/auth/activity?limit=200");

    // Memory note, 2FA password step not called "Signed in", admin actor shows name and NO IP/detail
    const txt = textOf(root);
    expect(txt).toContain("Administrators can see which lists and objects you open.");
    expect(txt).toContain("Showing only what this k9w pod has kept since 2026-06-15 08:00:00.");
    expect(txt).toContain("Password check (2FA required)");
    expect(txt).toContain("by superadmin");
    expect(txt).not.toContain("198.51.100.99");
    expect(txt).not.toContain("secret-admin-detail");
    expect(txt).toContain("2026-06-15 12:00:00");

    // Timezone change re-renders times immediately in the open view
    setPersonalTimezone("Asia/Tokyo");
    expect(textOf(root)).toContain("2026-06-15 21:00:00");
    expect(textOf(root)).toContain("kept since 2026-06-15 17:00:00.");

    // Keyboard navigation + Enter opens detail modal on admin row without leaking IP or detail
    const listBox = findAll(root, "div").find((d) => d.props.class === "prof-act-list")!;
    const key = (k: string) =>
      listBox.props["on:keydown"]({ key: k, ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    key("j");
    key("j");
    key("Enter");
    expect(textOf(root)).toContain("Activity details");
    expect(textOf(root)).toContain("by superadmin");
    expect(textOf(root)).not.toContain("198.51.100.99");
    expect(textOf(root)).not.toContain("secret-admin-detail");
    findAll(root, "button")
      .find((b) => textOf(b).includes("Close"))!
      .props.onClick();
    await flush();

    // Filter to Changes: hides all 3 loaded security events and honestly explains older events exist
    findAll(root, "button")
      .find((b) => textOf(b) === "Changes")!
      .props.onClick();
    expect(textOf(root)).toContain("No matching events in the 3 loaded so far. Older events exist");

    // Clicking Load more requests before=<oldest loaded time> and reveals the older change event
    findAll(root, "button")
      .find((b) => textOf(b).includes("Load more"))!
      .props.onClick();
    await vi.waitFor(() => expect(textOf(root)).toContain("Applied manifest"));
    const secondActCall = calls.filter((u) => u.includes("/api/auth/activity"))[1]!;
    expect(secondActCall).toBe("/api/auth/activity?limit=200&before=2026-06-15T11%3A00%3A00Z");
    expect(textOf(root)).toContain("deployments prod/api");

    dispose();
  });

  it("shows a clean notice on 501 audit_unavailable", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (String(url).includes("/api/auth/activity")) {
          return jsonRes({ error: { code: "audit_unavailable", message: "activity log is not kept on this server" } }, 501);
        }
        return jsonRes({ available: true, reason: "", rpId: "k9w.local", max: 10, totp: true, recoveryCodes: 10, credentials: [] });
      }),
    );

    const root = createNode("root");
    const dispose = render(() => createComponent(ActivityPanel as any, { username: "alice" }) as any, root);
    await vi.waitFor(() => expect(textOf(root)).toContain("not kept on this server"));
    expect(findAll(root, "table")).toHaveLength(0);
    dispose();
  });
});

describe("ActivityPanel panes, keys and failures", () => {
  const ev = (i: number, over: object = {}) => ({ time: `2026-06-15T10:00:${String(10 - i).padStart(2, "0")}Z`, user: "alice", sourceIP: "10.0.0.1", action: "apply", resource: "deployments", namespace: "n", name: `d${i}`, outcome: "success", ...over });
  let dialog = false;

  beforeEach(() => {
    dialog = false;
    vi.stubGlobal("localStorage", { getItem: () => null, setItem() {}, removeItem() {} });
    vi.stubGlobal("document", { activeElement: null, querySelector: () => (dialog ? {} : null), querySelectorAll: () => [], getElementById: () => null, addEventListener() {}, removeEventListener() {} });
  });
  afterEach(() => vi.unstubAllGlobals());

  function mount(activity: (url: string) => Response | Promise<Response>, passkeys: () => Response = () => jsonRes({ totp: false, credentials: [] })) {
    vi.stubGlobal("fetch", vi.fn(async (u: string) => (String(u).includes("/api/auth/activity") ? activity(String(u)) : passkeys())));
    const flash = vi.fn();
    const onIndex = vi.fn();
    const onCount = vi.fn();
    let focus!: (i: number) => void;
    const root = createNode("root");
    const dispose = render(() => createComponent(ActivityPanel as any, { username: "alice", onFlash: flash, onFocusIndex: onIndex, onPaneCount: onCount, focusRef: (f: (i: number) => void) => (focus = f) }) as any, root);
    const button = (label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;
    const list = () => findAll(root, "div").find((d) => d.props.class === "prof-act-list")!;
    const rows = () => findAll(findAll(root, "tbody")[0]!, "tr");
    const key = (k: string, mods: object = {}) => {
      const e = { key: k, ctrlKey: false, metaKey: false, altKey: false, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...mods };
      list().props["on:keydown"](e);
      return e;
    };
    const selected = () => rows().findIndex((r) => r.props["aria-selected"]);
    return { root, flash, onIndex, onCount, focus: (i: number) => focus(i), button, list, rows, key, selected, dispose };
  }

  const rowsReady = (t: ReturnType<typeof mount>) => vi.waitFor(() => expect(findAll(t.root, "tbody").length).toBe(1));

  it("tells the profile page how many panes there are and focuses the one asked for", async () => {
    const t = mount(() => jsonRes({ events: [ev(1), ev(2)], more: true }));
    await rowsReady(t);
    expect(t.onCount).toHaveBeenLastCalledWith(6);
    const filters = ["All", "Sign-in", "Changes"].map(t.button);
    filters.forEach((b, i) => {
      b.props.onFocus();
      expect(t.onIndex).toHaveBeenLastCalledWith(i);
    });
    t.list().props.onFocus();
    expect(t.onIndex).toHaveBeenLastCalledWith(3);
    t.button("Load more").props.onFocus();
    expect(t.onIndex).toHaveBeenLastCalledWith(4);
    t.button("Refresh").props.onFocus();
    expect(t.onIndex).toHaveBeenLastCalledWith(5);
    const spies = [...filters, t.list(), t.button("Load more"), t.button("Refresh")].map((n) => vi.spyOn(n, "focus"));
    for (let i = 0; i < 6; i++) t.focus(i);
    for (const s of spies) expect(s).toHaveBeenCalledTimes(1);
    t.focus(99);
    expect(spies[3]).toHaveBeenCalledTimes(2);
    dialog = true;
    t.focus(0);
    expect(spies[0]).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("moves through the rows with the keys, opens one and closes it", async () => {
    const t = mount(() => jsonRes({ events: [ev(1), ev(2), ev(3, { detail: "why" })], more: false }));
    await rowsReady(t);
    const scroll = vi.fn();
    (t.list() as any).querySelector = () => ({ scrollIntoView: scroll });
    for (const [k, at] of [["j", 1], ["ArrowDown", 2], ["j", 2], ["k", 1], ["ArrowUp", 0], ["End", 2], ["Home", 0], ["G", 2], ["g", 0]] as const) {
      expect(t.key(k).preventDefault).toHaveBeenCalled();
      expect(t.selected()).toBe(at);
    }
    expect(scroll).toHaveBeenCalledWith({ block: "nearest" });
    expect(t.key("j", { ctrlKey: true }).preventDefault).not.toHaveBeenCalled();
    expect(t.key("x").preventDefault).not.toHaveBeenCalled();
    t.rows()[2]!.props.onClick();
    expect(t.selected()).toBe(2);
    t.rows()[2]!.props.onDblClick();
    expect(textOf(t.root)).toContain("Detail:why");
    expect(t.key("k").preventDefault).not.toHaveBeenCalled();
    const focus = vi.spyOn(t.list(), "focus");
    t.button("Close").props.onClick();
    await flush();
    expect(focus).toHaveBeenCalled();
    expect(textOf(t.root)).not.toContain("Activity details");
    t.dispose();
  });

  it("says why the log or older events cannot be read, and reads again with Refresh", async () => {
    let fail = true;
    const t = mount((u) => (u.includes("before=") || fail ? jsonRes({ error: { code: "internal", message: "disk" } }, 500) : jsonRes({ events: [ev(1)], more: true })));
    await vi.waitFor(() => expect(textOf(t.root)).toContain("500 disk"));
    fail = false;
    t.button("Refresh").props.onClick();
    await rowsReady(t);
    expect(textOf(t.root)).toContain("1 event loaded (more available)");
    t.button("Load more").props.onClick();
    await vi.waitFor(() => expect(t.flash).toHaveBeenCalledWith("Cannot load older events: 500 disk", "err"));
    t.button("Changes").props.onClick();
    expect(textOf(t.root)).toContain("Showing 1 of 1 loaded (older events exist)");
    const list = t.list();
    t.button("Sign-in").props.onClick();
    const e = { key: "j", preventDefault: vi.fn() };
    list.props["on:keydown"](e);
    expect(e.preventDefault).not.toHaveBeenCalled();
    t.dispose();
  });

  it("ignores keys on an empty filtered list and answers that come after it closed", async () => {
    const pending: ((r: Response) => void)[] = [];
    const t = mount(() => new Promise<Response>((r) => pending.push(r)), () => jsonRes({ error: { code: "x", message: "no" } }, 500));
    await vi.waitFor(() => expect(pending).toHaveLength(1));
    expect(t.onCount).toHaveBeenLastCalledWith(4);
    t.dispose();
    pending[0]!(jsonRes({ events: [ev(1)], more: false }));
    await flush();

    const closedOnError = mount(() => new Promise<Response>((r) => pending.push(r)));
    await vi.waitFor(() => expect(pending).toHaveLength(2));
    closedOnError.dispose();
    pending[1]!(jsonRes({ error: { code: "x", message: "late" } }, 500));
    await flush();
    expect(textOf(closedOnError.root)).not.toContain("late");

    for (const [status, body] of [[200, { events: [ev(2)], more: false }], [500, { error: { code: "x", message: "late older" } }]] as const) {
      const later: ((r: Response) => void)[] = [];
      const u = mount((url) => (url.includes("before=") ? new Promise<Response>((r) => later.push(r)) : jsonRes({ events: [ev(1)], more: true })));
      await rowsReady(u);
      const more = u.button("Load more");
      more.props.onClick();
      more.props.onClick();
      await vi.waitFor(() => expect(later).toHaveLength(1));
      expect(textOf(u.root)).toContain("<Loading…>");
      u.dispose();
      later[0]!(jsonRes(body, status));
      await flush();
      expect(u.flash).not.toHaveBeenCalled();
    }
  });
});

describe("ActivityPanel with nothing to list", () => {
  beforeEach(() => {
    vi.stubGlobal("localStorage", { getItem: () => null, setItem() {}, removeItem() {} });
    vi.stubGlobal("document", { activeElement: null, querySelector: () => null, querySelectorAll: () => [], getElementById: () => null, addEventListener() {}, removeEventListener() {} });
  });
  afterEach(() => vi.unstubAllGlobals());

  it("numbers the panes without a list and takes answers that carry no events", async () => {
    const pending: ((r: Response) => void)[] = [];
    const later: ((r: Response) => void)[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn((u: string) => {
        const url = String(u);
        if (!url.includes("/api/auth/activity")) return Promise.resolve(jsonRes({ totp: false, credentials: [] }));
        return new Promise<Response>((r) => (url.includes("before=") ? later : pending).push(r));
      }),
    );
    const onIndex = vi.fn();
    let focus!: (i: number) => void;
    const root = createNode("root");
    const dispose = render(() => createComponent(ActivityPanel as any, { username: "alice", onFocusIndex: onIndex, focusRef: (f: (i: number) => void) => (focus = f) }) as any, root);
    const button = (label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;
    // still loading: there is no list yet, so an unknown pane falls back to the first filter
    await vi.waitFor(() => expect(pending).toHaveLength(1));
    const first = vi.spyOn(button("All"), "focus");
    focus(99);
    expect(first).toHaveBeenCalledTimes(1);

    pending[0]!(jsonRes({ more: false }));
    for (let i = 0; i < 5; i++) await flush();
    expect(textOf(root)).toContain("No activity");
    button("Refresh").props.onFocus();
    expect(onIndex).toHaveBeenLastCalledWith(3);
    dispose();
  });

  it("puts Load more and Refresh right after the filters while no row passes the filter", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (u: string) => {
        const url = String(u);
        if (!url.includes("/api/auth/activity")) return jsonRes({ totp: false, credentials: [] });
        if (url.includes("before=")) return jsonRes({ more: false });
        return jsonRes({ more: true, events: [{ time: "2026-06-15T10:00:00Z", user: "alice", action: "apply", resource: "pods", outcome: "success" }] });
      }),
    );
    const onIndex = vi.fn();
    const root = createNode("root");
    const dispose = render(() => createComponent(ActivityPanel as any, { username: "alice", onFocusIndex: onIndex }) as any, root);
    const button = (label: string) => findAll(root, "button").find((b) => textOf(b).includes(label))!;
    await vi.waitFor(() => expect(findAll(root, "tbody")).toHaveLength(1));
    button("Sign-in").props.onClick();
    button("Load more").props.onFocus();
    expect(onIndex).toHaveBeenLastCalledWith(3);
    button("Refresh").props.onFocus();
    expect(onIndex).toHaveBeenLastCalledWith(4);
    const list = findAll(root, "div").find((d) => d.props.class === "prof-act-list");
    list?.props.onFocus?.();
    if (list) expect(onIndex).toHaveBeenLastCalledWith(0);
    button("All").props.onClick();
    button("Load more").props.onClick();
    for (let i = 0; i < 5; i++) await flush();
    expect(button("Load more")).toBeUndefined();
    expect(textOf(root)).toContain("1 event loaded");
    dispose();
  });
});
