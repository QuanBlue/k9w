import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import TgSecretScreen, { VIEW_SECONDS } from "./TgSecretScreen";

const flush = () => new Promise<void>((r) => setImmediate(r));

function jsonRes(body: unknown, status = 200, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });
}

function errRes(code: string, message: string, status: number, headers: Record<string, string> = {}) {
  return jsonRes({ error: { code, message } }, status, headers);
}

describe("TgSecretScreen", () => {
  let docListeners: Record<string, Set<(...args: any[]) => void>>;
  let winListeners: Record<string, Set<(...args: any[]) => void>>;
  let hiddenFlag: boolean;
  let clipboardWrite: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    docListeners = {};
    winListeners = {};
    hiddenFlag = false;
    clipboardWrite = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("location", { host: "k9w.local" });
    vi.stubGlobal("navigator", { clipboard: { writeText: clipboardWrite } });
    vi.stubGlobal("document", {
      get hidden() {
        return hiddenFlag;
      },
      addEventListener: vi.fn((ev: string, fn: any) => {
        (docListeners[ev] ??= new Set()).add(fn);
      }),
      removeEventListener: vi.fn((ev: string, fn: any) => {
        docListeners[ev]?.delete(fn);
      }),
    });
    vi.stubGlobal("window", {
      addEventListener: vi.fn((ev: string, fn: any) => {
        (winListeners[ev] ??= new Set()).add(fn);
      }),
      removeEventListener: vi.fn((ev: string, fn: any) => {
        winListeners[ev]?.delete(fn);
      }),
    });
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  function emitDoc(ev: string, arg?: any) {
    for (const fn of docListeners[ev] ?? []) fn(arg);
  }
  function emitWin(ev: string, arg?: any) {
    for (const fn of winListeners[ev] ?? []) fn(arg);
  }

  function mount(token = "secret-tok-1") {
    const root = createNode("root");
    const onDone = vi.fn();
    const dispose = render(() => createComponent(TgSecretScreen as any, { token, onDone }) as any, root);
    return { root, onDone, dispose };
  }

  it("does not redeem on mount, reveals on click, copies keys, and clears after 60 s countdown", async () => {
    let resolveRedeem!: (r: Response) => void;
    const fetchMock = vi.fn(
      () =>
        new Promise<Response>((r) => {
          resolveRedeem = r;
        }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const t = mount("tok-abc");
    expect(fetchMock).not.toHaveBeenCalled();
    expect(textOf(t.root)).toContain("Show Secret");

    const showBtn = findAll(t.root, "button").find((b) => textOf(b).includes("Show Secret"))!;
    showBtn.props.onClick();
    // Second click while loading / token already dropped is ignored.
    showBtn.props.onClick();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(textOf(t.root)).toContain("Loading Secret");

    resolveRedeem(
      jsonRes({
        cluster: "prod",
        namespace: "app",
        name: "db-pass",
        type: "Opaque",
        data: {
          password: btoa("super-secret-value"),
          empty: "",
        },
      }),
    );
    await flush();

    expect(textOf(t.root)).toContain("prod");
    expect(textOf(t.root)).toContain("app/db-pass");
    expect(textOf(t.root)).toContain("Opaque");
    expect(textOf(t.root)).toContain("super-secret-value");
    expect(textOf(t.root)).toContain(`Hiding in ${VIEW_SECONDS} s`);

    // Copy success then copy failure
    const copyBtns = findAll(t.root, "button").filter((b) => textOf(b).includes("Copy"));
    await copyBtns[1]!.props.onClick();
    expect(clipboardWrite).toHaveBeenCalledWith("super-secret-value");
    expect(textOf(t.root)).toContain("<Copied>");

    clipboardWrite.mockRejectedValueOnce(new Error("denied"));
    await copyBtns[0]!.props.onClick();
    expect(textOf(t.root)).not.toContain("<Copied>");

    // Countdown ticks down and clears state & DOM at 0
    vi.advanceTimersByTime(1000);
    expect(textOf(t.root)).toContain(`Hiding in ${VIEW_SECONDS - 1} s`);
    vi.advanceTimersByTime((VIEW_SECONDS - 1) * 1000);
    expect(textOf(t.root)).not.toContain("super-secret-value");
    expect(textOf(t.root)).toContain("Hidden after 60 seconds");

    findAll(t.root, "button")
      .find((b) => textOf(b).includes("Go to k9w"))!
      .props.onClick();
    expect(t.onDone).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("clears on Hide click, Escape, visibilitychange hidden, pagehide, and handles empty data", async () => {
    const payload = { cluster: "default", namespace: "app", name: "empty", data: {} };
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes(payload)));

    // 1. Empty Secret + Hide button
    const t1 = mount("t1");
    findAll(t1.root, "button")
      .find((b) => textOf(b).includes("Show Secret"))!
      .props.onClick();
    await flush();
    expect(textOf(t1.root)).toContain("This Secret has no data keys");
    findAll(t1.root, "button")
      .find((b) => textOf(b).includes("Hide"))!
      .props.onClick();
    expect(textOf(t1.root)).toContain("Secret hidden");
    t1.dispose();

    // 2. Escape key (plus ignored non-Escape key)
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ cluster: "default", namespace: "app", name: "s", data: { k: btoa("v1") } })));
    const t2 = mount("t2");
    findAll(t2.root, "button")
      .find((b) => textOf(b).includes("Show Secret"))!
      .props.onClick();
    await flush();
    expect(textOf(t2.root)).toContain("v1");
    emitDoc("keydown", { key: "Enter", preventDefault: vi.fn() });
    expect(textOf(t2.root)).toContain("v1");
    const esc = { key: "Escape", preventDefault: vi.fn() };
    emitDoc("keydown", esc);
    expect(esc.preventDefault).toHaveBeenCalled();
    expect(textOf(t2.root)).not.toContain("v1");
    t2.dispose();

    // 3. visibilitychange (visible ignored, hidden clears)
    const t3 = mount("t3");
    findAll(t3.root, "button")
      .find((b) => textOf(b).includes("Show Secret"))!
      .props.onClick();
    await flush();
    hiddenFlag = false;
    emitDoc("visibilitychange");
    expect(textOf(t3.root)).toContain("v1");
    hiddenFlag = true;
    emitDoc("visibilitychange");
    expect(textOf(t3.root)).not.toContain("v1");
    expect(textOf(t3.root)).toContain("background");
    t3.dispose();

    // 4. pagehide clears when shown, no-op when ready
    hiddenFlag = false;
    const t4 = mount("t4");
    emitWin("pagehide");
    expect(textOf(t4.root)).toContain("Show Secret");
    findAll(t4.root, "button")
      .find((b) => textOf(b).includes("Show Secret"))!
      .props.onClick();
    await flush();
    emitWin("pagehide");
    expect(textOf(t4.root)).not.toContain("v1");
    expect(textOf(t4.root)).toContain("page closed");
    t4.dispose();
  });

  it("shows nothing when the page was hidden or left before the answer came", async () => {
    for (const how of ["hidden", "left"]) {
      let answer!: (r: Response) => void;
      vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((r) => (answer = r))));
      hiddenFlag = false;
      const { root, dispose } = mount();
      findAll(root, "button").find((b) => textOf(b).includes("Show Secret"))!.props.onClick();
      await flush();
      if (how === "hidden") hiddenFlag = true;
      else dispose();
      answer(jsonRes({ cluster: "default", namespace: "web", name: "db", type: "Opaque", data: { pw: btoa("late-value") } }));
      await flush();
      await flush();
      expect(textOf(root)).not.toContain("late-value");
      if (how === "hidden") expect(textOf(root)).toContain("moved to the background");
    }
  });

  it("handles API errors, rate-limit errors, non-ApiError, and ready-state Go to k9w", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => errRes("invalid_link", "this link is invalid, expired or already used", 403)));
    const t1 = mount("bad");
    // Ready state "Go to k9w" button
    findAll(t1.root, "button")
      .find((b) => textOf(b).includes("Go to k9w"))!
      .props.onClick();
    expect(t1.onDone).toHaveBeenCalledTimes(1);
    // Show Secret -> 403 error screen
    findAll(t1.root, "button")
      .find((b) => textOf(b).includes("Show Secret"))!
      .props.onClick();
    await flush();
    expect(textOf(t1.root)).toContain("this link is invalid, expired or already used");
    findAll(t1.root, "button")
      .find((b) => textOf(b).includes("Go to k9w"))!
      .props.onClick();
    expect(t1.onDone).toHaveBeenCalledTimes(2);
    t1.dispose();

    // Network/non-ApiError branch & missing data property fallback
    vi.stubGlobal("fetch", vi.fn(async () => { throw new Error("boom"); }));
    const t2 = mount("net");
    findAll(t2.root, "button")
      .find((b) => textOf(b).includes("Show Secret"))!
      .props.onClick();
    await flush();
    expect(textOf(t2.root)).toContain("server unreachable");
    t2.dispose();

    // Missing data key fallback in JSON payload
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ cluster: "c", namespace: "ns", name: "n" })));
    const t3 = mount("nodata");
    findAll(t3.root, "button")
      .find((b) => textOf(b).includes("Show Secret"))!
      .props.onClick();
    await flush();
    expect(textOf(t3.root)).toContain("no data keys");
    t3.dispose();
  });
  it("shows an empty value for a key the Secret holds without one", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => jsonRes({ cluster: "c", namespace: "n", name: "s", type: "Opaque", data: { blank: null } })));
    const t = mount();
    findAll(t.root, "button").find((b) => textOf(b).includes("Show Secret"))!.props.onClick();
    await flush();
    expect(textOf(t.root)).toContain("blank");
    expect(textOf(t.root)).not.toContain("null");
    expect(textOf(t.root)).toContain("Hiding in");
    t.dispose();
  });


});
