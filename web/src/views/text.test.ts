import { createEffect } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { notifyPrefsApplied } from "../prefsBus";
import { ApiError, objectPath } from "../api";
import { HELM_GROUP } from "../helm";
import { Registry } from "../resources";
import { createRouter, type Route } from "../router";
import { DISCOVERY } from "../test/fixtures";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { armReveal } from "../writes";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { TextView, type TextKind } from "./TextView";
import type { ResourceInfo } from "../resources";

const h = vi.hoisted(() => ({
  getDescribe: vi.fn(),
  getObjectYaml: vi.fn(),
  revealSecretJson: vi.fn(),
  getHelmNotes: vi.fn(),
  getHelmManifest: vi.fn(),
  getHelmValues: vi.fn(),
  withStepUp: vi.fn((fn: () => Promise<unknown>) => fn()),
  hideCb: undefined as (() => void) | undefined,
  posOf: vi.fn(),
  sliceLines: vi.fn(),
  wrapPref: false,
}));

vi.mock("../test/renderer", async (orig) => {
  const m = await orig<typeof import("../test/renderer")>();
  return {
    ...m,
    createElement: (tag: string) => {
      const n = m.createElement(tag) as any;
      n.clientWidth = 400;
      n.clientHeight = 200;
      n.scrollTop = 0;
      n.scrollLeft = 0;
      n.scrollHeight = 1000;
      n.getBoundingClientRect = () => ({ width: 380 });
      return n;
    },
  };
});

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getDescribe: (...a: unknown[]) => h.getDescribe(...a),
  getObjectYaml: (...a: unknown[]) => h.getObjectYaml(...a),
  revealSecretJson: (...a: unknown[]) => h.revealSecretJson(...a),
  getHelmNotes: (...a: unknown[]) => h.getHelmNotes(...a),
  getHelmManifest: (...a: unknown[]) => h.getHelmManifest(...a),
  getHelmValues: (...a: unknown[]) => h.getHelmValues(...a),
}));

vi.mock("../auth/stepup", () => ({
  withStepUp: (fn: () => Promise<unknown>) => h.withStepUp(fn),
}));

vi.mock("../text/autohide", () => ({
  REVEAL_SECONDS: 60,
  hideWhenIdle: (cb: () => void) => {
    h.hideCb = cb;
    return () => {};
  },
}));

vi.mock("../text/select", () => ({
  posOf: (...a: unknown[]) => h.posOf(...a),
  sliceLines: (...a: unknown[]) => h.sliceLines(...a),
}));

vi.mock("../text/wrap", async (orig) => ({
  ...(await orig<typeof import("../text/wrap")>()),
  readWrap: () => h.wrapPref,
  writeWrap: vi.fn(),
}));

vi.mock("../components/Frame", () => ({
  Frame: (p: { title?: any; children: unknown }) => {
    createEffect(() => {
      void p.title?.name;
      void p.title?.scope;
      void p.title?.filter;
      void p.title?.count;
      void p.title?.extra;
    });
    return p.children;
  },
  Banner: (p: { children: unknown }) => p.children,
}));

vi.mock("../components/EdgeCues", () => ({
  EdgeCues: (p: any) => {
    void p.cues;
    void p.width;
    return null;
  },
}));

const reg = new Registry(DISCOVERY);
const podRes = reg.byGroupResource("", "pods")!;
const secretRes = reg.byGroupResource("", "secrets")!;
const helmRes: ResourceInfo = {
  group: HELM_GROUP,
  version: "v1",
  resource: "helmreleases",
  kind: "HelmRelease",
  title: "Helm Releases",
  urlName: "helm",
  gvr: "k9w.io/v1/helmreleases",
  namespaced: true,
  shortNames: [],
  verbs: ["get", "list"],
};

function setup(route: Route, res: ResourceInfo, kind: TextKind, features: Record<string, boolean> = { edit: true, secretReveal: true, helm: true, helmValues: true }) {
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, "/ns/default/pods");
  const navigate = vi.spyOn(router, "navigate");
  const flash = vi.fn();
  const back = vi.fn();
  let view: ViewHandle | null = null;
  let goneCb: ((f: any) => void) | undefined;
  const env = {
    router,
    reg,
    me: { username: "admin", groups: ["k9w:super-admin"], features, access: {} },
    ws: {
      subscribe: vi.fn((_g: string, _n: string, cb: (f: any) => void) => {
        goneCb = cb;
        return () => {};
      }),
    },
    flash,
    back,
    setView: (v: ViewHandle | null) => (view = v),
  } as unknown as Env;

  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(TextView as any, { route, res, kind });
        },
      }) as any,
    root,
  );

  // Patch DOM-like metrics on the text-view element and probe span
  const el = findAll(root, "div").find((d) => d.props.role === "document") as any;
  const probe = findAll(root, "span").find((s) => s.props.class === "probe") as any;
  el.clientWidth = 400;
  el.clientHeight = 200;
  el.scrollTop = 0;
  el.scrollLeft = 0;
  el.scrollHeight = 1000;
  probe.getBoundingClientRect = () => ({ width: 380 });

  return { env, root, el, navigate, flash, back, dispose, view: () => view!, goneCb: () => goneCb };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getDescribe.mockReset();
  h.getObjectYaml.mockReset();
  h.revealSecretJson.mockReset();
  h.getHelmNotes.mockReset();
  h.getHelmManifest.mockReset();
  h.getHelmValues.mockReset();
  h.hideCb = undefined;
  h.posOf.mockReset();
  h.sliceLines.mockReset();
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.stubGlobal("KeyboardEvent", class { constructor(public type: string, public init?: any) {} });
  vi.stubGlobal("document", {
    getSelection: vi.fn(() => null),
    dispatchEvent: vi.fn(),
  });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("TextView", () => {
  it("loads describe, supports search/jump, scrolling, wrap, wheel, copy, Key button, gone banner, and edit nav", async () => {
    const longLine = "metadata: " + "x".repeat(120) + " needle";
    h.getDescribe.mockResolvedValueOnce({ text: `apiVersion: v1\nkind: Pod\n${longLine}\nstatus: needle\n` });

    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "describe" }, podRes, "describe");
    await vi.advanceTimersByTimeAsync(10);

    // Measure with real metrics
    t.el.props.onScroll();
    expect(textOf(t.root)).toContain("apiVersion");

    // Search + jump forward/backward + no match
    t.view().filter!.set("needle");
    expect(t.view().filter!.value()).toBe("needle");
    const act = (action: string) => t.view().act({ action, key: "", desc: "", ctx: "text" } as any, {} as KeyboardEvent);
    act("searchNext");
    act("searchPrev");
    // Escape clears search first, second escape calls back
    act("escape");
    expect(t.view().filter!.value()).toBe("");
    act("escape");
    expect(t.back).toHaveBeenCalledTimes(1);

    // Search with no matches
    t.view().filter!.set("zzzzzz");
    act("searchNext");
    expect(t.flash).toHaveBeenCalledWith('no match for "zzzzzz"', "warn");

    // Scroll keys
    act("down");
    act("up");
    act("bottom");
    act("top");
    act("pageDown");
    act("pageUp");
    act("right");
    act("left");

    // Wheel horizontal and shift+vertical, plus ignored vertical
    const pd = vi.fn();
    t.el.props.onWheel({ shiftKey: false, deltaX: 0, deltaY: 20, preventDefault: pd }); // vertical ignored
    expect(pd).not.toHaveBeenCalled();
    t.el.props.onWheel({ shiftKey: false, deltaX: 30, deltaY: 5, preventDefault: pd }); // horizontal
    expect(pd).toHaveBeenCalledTimes(1);
    t.el.props.onWheel({ shiftKey: true, deltaX: 0, deltaY: 40, preventDefault: pd }); // shift+vertical
    expect(pd).toHaveBeenCalledTimes(2);

    // Toggle wrap on -> wheel ignored, then toggle wrap off
    act("wrap");
    expect(t.flash).toHaveBeenLastCalledWith("Wrap on");
    t.el.props.onWheel({ shiftKey: false, deltaX: 30, deltaY: 0, preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(2);
    act("wrap");
    expect(t.flash).toHaveBeenLastCalledWith("Wrap off");

    // onCopy: null selection -> no-op; valid selection -> sets clipboardData
    const setData = vi.fn();
    const copyPd = vi.fn();
    t.el.props.onCopy({ clipboardData: { setData }, preventDefault: copyPd });
    expect(setData).not.toHaveBeenCalled();

    (document.getSelection as any).mockReturnValueOnce({
      isCollapsed: false,
      rangeCount: 1,
      getRangeAt: () => ({ startContainer: "a", startOffset: 0, endContainer: "b", endOffset: 5 }),
    });
    h.posOf.mockReturnValueOnce({ line: 0, col: 0 }).mockReturnValueOnce({ line: 0, col: 5 });
    h.sliceLines.mockReturnValueOnce("apiVe");
    t.el.props.onCopy({ clipboardData: { setData }, preventDefault: copyPd });
    expect(setData).toHaveBeenCalledWith("text/plain", "apiVe");
    expect(copyPd).toHaveBeenCalled();

    // Key indicator button dispatches KeyboardEvent
    const keyBtns = findAll(t.root, "button").filter((b) => b.props.class === "ind-key");
    keyBtns[0]!.props.onMouseDown({ preventDefault: vi.fn() });
    keyBtns[0]!.props.onClick();
    expect(document.dispatchEvent).toHaveBeenCalled();

    // Edit action navigates
    act("edit");
    expect(t.navigate).toHaveBeenCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "edit" }, { child: true });

    // Gone banner appears when watch deletes object
    t.goneCb()?.({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "default", name: "web-0", cells: [] }] });
    t.goneCb()?.({ id: "1", t: "diff", del: ["u1"] });
    expect(textOf(t.root)).toContain("default/web-0 was deleted");

    t.dispose();
  });

  it("handles YAML on Secret (masked banner with reveal on/off) and Decode (ask, reveal, idle auto-hide, disabled)", async () => {
    // Secret YAML masked with secretReveal=true and readOnly=true
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "data:\n  k: ********\n", masked: true });
    const t1 = setup({ ns: "default", resource: "secrets", name: "s1", view: "yaml" }, secretRes, "yaml", { readOnly: true, secretReveal: true });
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t1.root)).toContain("Press x to decode them");
    // Edit disabled flashes error
    t1.view().act({ action: "edit", key: "e", desc: "", ctx: "edit" } as any, {} as KeyboardEvent);
    expect(t1.flash).toHaveBeenCalledWith(expect.any(String), "err");
    // Decode enabled navigates and arms reveal
    t1.view().act({ action: "decode", key: "x", desc: "", ctx: "secret" } as any, {} as KeyboardEvent);
    expect(t1.navigate).toHaveBeenCalledWith({ ns: "default", resource: "secrets", name: "s1", view: "decode" }, { child: true });
    t1.dispose();

    // Secret YAML with secretReveal=false
    h.getObjectYaml.mockResolvedValueOnce({ yaml: "data: {}\n", masked: true });
    const t2 = setup({ ns: "default", resource: "secrets", name: "s1", view: "yaml" }, secretRes, "yaml", { secretReveal: false });
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t2.root)).toContain("Revealing them is disabled");
    t2.dispose();

    // Decode on non-Secret -> error "decode applies to Secrets only"
    const t3 = setup({ ns: "default", resource: "pods", name: "p1", view: "decode" }, podRes, "decode");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t3.root)).toContain("decode applies to Secrets only");
    t3.dispose();

    // Decode on Secret without armed reveal -> asks, then reveal loads, then idle hides
    h.revealSecretJson.mockResolvedValueOnce({ object: { data: { foo: btoa("bar") } } });
    const t4 = setup({ ns: "default", resource: "secrets", name: "s2", view: "decode" }, secretRes, "decode");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t4.root)).toContain("Decoding shows the values of Secret");
    t4.view().act({ action: "reveal", key: "Enter", desc: "", ctx: "reveal" } as any, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t4.root)).toContain("foo");
    // Trigger idle auto-hide
    h.hideCb?.();
    expect(textOf(t4.root)).toContain("The values were hidden after 60 seconds");
    t4.dispose();

    // Decode with armed reveal loads immediately; test error path
    armReveal(objectPath(secretRes, "default", "s3"));
    h.revealSecretJson.mockRejectedValueOnce(new Error("denied"));
    const t5 = setup({ ns: "default", resource: "secrets", name: "s3", view: "decode" }, secretRes, "decode");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t5.root)).toContain("denied");
    t5.dispose();

    // Step-up required (401 stepup_required) on sensitive reveal returns to ask banner and flashes warn
    armReveal(objectPath(secretRes, "default", "s4"));
    h.revealSecretJson.mockRejectedValueOnce(new ApiError(401, "stepup_required", "step-up required"));
    const tStep = setup({ ns: "default", resource: "secrets", name: "s4", view: "decode" }, secretRes, "decode");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(tStep.root)).toContain("Decoding shows the values of Secret");
    expect(tStep.flash).toHaveBeenLastCalledWith(expect.any(String), "warn");
    tStep.dispose();
  });

  it("handles Helm notes, manifest, and values (ask, reveal, toggle all values, disabled)", async () => {
    // Notes (empty text fallback)
    h.getHelmNotes.mockResolvedValueOnce({ text: "", revision: 3 });
    const t1 = setup({ ns: "default", resource: "helm", name: "rel", revision: 3 }, helmRes, "notes");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t1.root)).toContain("This release has no notes.");
    t1.dispose();

    // Manifest (masked)
    h.getHelmManifest.mockResolvedValueOnce({ yaml: "kind: Secret\n", masked: true, revision: 2 });
    const t2 = setup({ ns: "default", resource: "helm", name: "rel" }, helmRes, "manifest");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t2.root)).toContain("Secret values in this manifest are hidden");
    t2.dispose();

    // Values: ask -> reveal -> toggle all values -> toggle back
    h.getHelmValues
      .mockResolvedValueOnce({ yaml: "replicaCount: 2\n", revision: 2 })
      .mockResolvedValueOnce({ yaml: "replicaCount: 2\nimage: nginx\n", revision: 2 })
      .mockResolvedValueOnce({ yaml: "replicaCount: 2\n", revision: 2 });
    const t3 = setup({ ns: "default", resource: "helm", name: "rel", view: "values" }, helmRes, "values");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t3.root)).toContain("The values of release default/rel are shown in clear");
    // Pressing values while asking is a no-op
    t3.view().act({ action: "values", key: "v", desc: "", ctx: "hvalues" } as any, {} as KeyboardEvent);
    // Reveal
    t3.view().act({ action: "reveal", key: "Enter", desc: "", ctx: "reveal" } as any, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t3.root)).toContain("Values in clear");
    // Toggle all on, then off
    t3.view().act({ action: "values", key: "v", desc: "", ctx: "hvalues" } as any, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(t3.flash).toHaveBeenLastCalledWith("all values (chart defaults and your values)");
    t3.view().act({ action: "values", key: "v", desc: "", ctx: "hvalues" } as any, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(t3.flash).toHaveBeenLastCalledWith("user-supplied values");
    t3.dispose();

    // Values disabled (secretReveal: false)
    const t4 = setup({ ns: "_", resource: "helm", name: "rel", view: "values" }, helmRes, "values", { secretReveal: false });
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t4.root)).toContain("disabled");
    t4.dispose();

    // Describe error
    h.getDescribe.mockRejectedValueOnce(new Error("boom"));
    const t5 = setup({ ns: "_", resource: "pods", name: "p1", view: "describe" }, podRes, "describe");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t5.root)).toContain("boom");
    t5.dispose();

    // Stale resolve and reject after cleanup + copy with missing posOf + showLine scrolling
    let resLate!: (v: unknown) => void;
    h.getDescribe.mockImplementationOnce(() => new Promise((r) => (resLate = r)));
    const t6 = setup({ ns: "default", resource: "pods", name: "p1", view: "describe" }, podRes, "describe");
    t6.dispose();
    resLate({ text: "late" });
    await vi.advanceTimersByTimeAsync(10);

    let rejLate!: (e: unknown) => void;
    h.getDescribe.mockImplementationOnce(() => new Promise((_, rej) => (rejLate = rej)));
    const t7 = setup({ ns: "default", resource: "pods", name: "p1", view: "describe" }, podRes, "describe");
    t7.dispose();
    rejLate(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);

    // Copy when posOf returns null + search scrolling to far-down line
    const big = Array.from({ length: 80 }, (_, i) => `line ${i} ${i === 60 ? "NEEDLE" : ""}`).join("\n");
    h.getDescribe.mockResolvedValueOnce({ text: big });
    const t8 = setup({ ns: "default", resource: "pods", name: "p1", view: "describe" }, podRes, "describe");
    await vi.advanceTimersByTimeAsync(10);
    t8.view().filter!.set("NEEDLE");
    t8.view().filter!.set("NO_MATCH_AT_ALL");
    h.posOf.mockReturnValueOnce(null);
    (document.getSelection as any).mockReturnValueOnce({
      isCollapsed: false,
      rangeCount: 1,
      getRangeAt: () => ({ startContainer: {}, startOffset: 0, endContainer: {}, endOffset: 1 }),
    });
    const setData = vi.fn();
    t8.el.props.onCopy({ clipboardData: { setData }, preventDefault: vi.fn() });
    expect(setData).not.toHaveBeenCalled();
    t8.dispose();
  });
});

describe("TextView: the last paths", () => {
  const act = (t: { view: () => ViewHandle }, action: string) => t.view().act({ action, key: "", desc: "", ctx: "text" } as any, {} as KeyboardEvent);

  it("an answer without text shows one empty line; n with no search says nothing; reveal when nothing asks does nothing", async () => {
    h.getDescribe.mockResolvedValueOnce({});
    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "describe" }, podRes, "describe");
    await vi.advanceTimersByTimeAsync(10);
    expect(findAll(t.root, "div").filter((d) => d.props.class === "tl")).toHaveLength(1);
    act(t, "searchNext");
    expect(t.flash).not.toHaveBeenCalled();
    act(t, "reveal");
    expect(h.getDescribe).toHaveBeenCalledTimes(1);
    t.dispose();
  });

  it("two hits on a line, a search from below every hit starts at the first, wrapped lines scroll only vertically, no probe width", async () => {
    const text = ["a b a", ...Array.from({ length: 60 }, (_, i) => `line ${i}`)].join("\n");
    h.getDescribe.mockResolvedValueOnce({ text });
    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "describe" }, podRes, "describe");
    await vi.advanceTimersByTimeAsync(10);
    const probe = findAll(t.root, "span").find((s) => s.props.class === "probe") as any;
    probe.getBoundingClientRect = () => ({ width: 0 });
    t.el.props.onScroll();

    t.el.scrollTop = 900;
    t.view().filter!.set("a b");
    expect(t.el.scrollTop).toBeLessThan(900);
    t.view().filter!.set("a");
    const marks = () => findAll(t.root, "span").filter((s) => /m-(hit|cur)/.test(String(s.props.class))).length;
    expect(marks()).toBeGreaterThanOrEqual(2);

    act(t, "wrap");
    t.el.scrollTop = 0;
    t.el.scrollLeft = 0;
    act(t, "searchNext");
    expect(t.el.scrollLeft).toBe(0);

    // Synced account preferences update the wrap state live.
    h.wrapPref = false;
    notifyPrefsApplied();
    expect(t.el.props.classList.wrap).toBe(false);
    h.wrapPref = true;
    notifyPrefsApplied();
    expect(t.el.props.classList.wrap).toBe(true);
    h.wrapPref = false;
    t.dispose();
  });

  it("supports Copy and Save on non-sensitive views and disables them on revealed Secret/Values views", async () => {
    const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("blocked"));
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const createObjectURL = vi.fn(() => "blob:yaml");
    const revokeObjectURL = vi.fn();
    vi.stubGlobal("URL", { createObjectURL, revokeObjectURL });
    const click = vi.fn();
    const anchor = { href: "", download: "", click };
    vi.stubGlobal("document", {
      createElement: () => anchor,
      dispatchEvent: vi.fn(),
    });

    h.getObjectYaml.mockResolvedValueOnce({ yaml: "apiVersion: v1\nkind: Pod\nmetadata:\n  name: web-0\n" });
    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "yaml" }, podRes, "yaml");
    await vi.advanceTimersByTimeAsync(10);

    // Indicator bar renders Copy and Save buttons
    const btns = findAll(t.root, "button").map((b) => textOf(b));
    expect(btns.some((s) => s.includes("Copy"))).toBe(true);
    expect(btns.some((s) => s.includes("Save"))).toBe(true);
    expect(t.view().hidden).not.toContain("copy");
    expect(t.view().hidden).not.toContain("save");

    // Copy full text (regardless of virtualization)
    act(t, "copy");
    await vi.advanceTimersByTimeAsync(10);
    expect(writeText).toHaveBeenCalledWith("apiVersion: v1\nkind: Pod\nmetadata:\n  name: web-0");
    expect(t.flash).toHaveBeenLastCalledWith("copied 4 lines to the clipboard");

    // Copy failure flashes error
    act(t, "copy");
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenLastCalledWith("copy failed: blocked", "err");

    // Save downloads .yaml
    act(t, "save");
    expect(createObjectURL).toHaveBeenCalledTimes(1);
    expect(anchor.download).toBe("default-web-0-yaml.yaml");
    expect(click).toHaveBeenCalledTimes(1);
    expect(t.flash).toHaveBeenLastCalledWith("saved 4 lines as default-web-0-yaml.yaml");
    await vi.advanceTimersByTimeAsync(10_000);
    expect(revokeObjectURL).toHaveBeenCalledWith("blob:yaml");
    t.dispose();

    // Sensitive decode view hides and blocks Copy and Save
    armReveal(objectPath(secretRes, "default", "my-sec"));
    h.revealSecretJson.mockResolvedValueOnce({ object: { data: { k: btoa("secret") } } });
    const tSec = setup({ ns: "default", resource: "secrets", name: "my-sec", view: "decode" }, secretRes, "decode");
    await vi.advanceTimersByTimeAsync(10);
    expect(tSec.view().hidden).toContain("copy");
    expect(tSec.view().hidden).toContain("save");
    expect(findAll(tSec.root, "button").some((b) => textOf(b).includes("Copy"))).toBe(false);
    act(tSec, "copy");
    expect(tSec.flash).toHaveBeenLastCalledWith("copy is disabled on revealed values", "warn");
    act(tSec, "save");
    expect(tSec.flash).toHaveBeenLastCalledWith("save is disabled on revealed values", "warn");
    tSec.dispose();
  });
});

describe("TextView: copy without text and retry buttons", () => {
  const act = (t: { view: () => ViewHandle }, action: string) => t.view().act({ action, key: "", desc: "", ctx: "text" } as any, {} as KeyboardEvent);
  const retryButton = (root: ReturnType<typeof createNode>) => findAll(root, "button").find((b) => /retry/i.test(textOf(b)))!;

  it("does not copy or save before any text is there", async () => {
    const writeText = vi.fn();
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    h.getDescribe.mockReturnValueOnce(new Promise(() => {}));
    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "describe" }, podRes, "describe");
    act(t, "copy");
    act(t, "save");
    expect(writeText).not.toHaveBeenCalled();
    expect(t.flash).not.toHaveBeenCalled();
    // A read that takes long says so.
    await vi.advanceTimersByTimeAsync(30_000);
    expect(textOf(t.root)).toMatch(/\d+ ?s|still|slow/i);
    t.dispose();
  });

  it("reads again from the error panel, and from the banner over text that went stale", async () => {
    h.getDescribe.mockRejectedValueOnce(new Error("boom"));
    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "describe" }, podRes, "describe");
    await vi.advanceTimersByTimeAsync(10);
    h.getDescribe.mockResolvedValueOnce({ text: "Name: web-0" });
    retryButton(t.root).props.onClick({ preventDefault() {}, stopPropagation() {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getDescribe).toHaveBeenCalledTimes(2);
    expect(textOf(t.root)).toContain("Name: web-0");

    // A reload that fails keeps the text and says it is stale.
    h.getDescribe.mockRejectedValueOnce(new Error("gone away"));
    act(t, "retry");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t.root)).toContain("Name: web-0");
    expect(textOf(t.root)).toContain("gone away");
    h.getDescribe.mockResolvedValueOnce({ text: "Name: web-1" });
    retryButton(t.root).props.onClick({ preventDefault() {}, stopPropagation() {} });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getDescribe).toHaveBeenCalledTimes(4);
    expect(textOf(t.root)).toContain("Name: web-1");
    t.dispose();
  });
});

describe("TextView: file names, a retry that must not reveal, and the server's words", () => {
  const act = (t: { view: () => ViewHandle }, action: string) => t.view().act({ action, key: "", desc: "", ctx: "text" } as any, {} as KeyboardEvent);
  const stubSave = () => {
    const anchor = { href: "", download: "", click: vi.fn() };
    vi.stubGlobal("URL", { createObjectURL: () => "blob:x", revokeObjectURL: () => {} });
    vi.stubGlobal("document", { createElement: () => anchor, dispatchEvent: vi.fn(), getSelection: () => null });
    return anchor;
  };

  it("saves a manifest as yaml and a describe as txt", async () => {
    const anchor = stubSave();
    h.getHelmManifest.mockResolvedValueOnce({ yaml: "kind: Pod\n", revision: 1 });
    const m = setup({ ns: "default", resource: "helm", name: "rel" }, helmRes, "manifest");
    await vi.advanceTimersByTimeAsync(10);
    act(m, "save");
    expect(anchor.download).toBe("default-rel-manifest.yaml");
    m.dispose();
    h.getDescribe.mockResolvedValueOnce({ text: "Name: web-0" });
    const d = setup({ ns: "default", resource: "pods", name: "web-0", view: "describe" }, podRes, "describe");
    await vi.advanceTimersByTimeAsync(10);
    act(d, "save");
    expect(anchor.download).toBe("default-web-0-describe.txt");
    d.dispose();
  });

  it("does not read a Secret on retry before the person agreed to reveal it", async () => {
    const t = setup({ ns: "default", resource: "secrets", name: "other-sec", view: "decode" }, secretRes, "decode");
    await vi.advanceTimersByTimeAsync(10);
    act(t, "retry");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.revealSecretJson).not.toHaveBeenCalled();
    t.dispose();
  });

  it("keeps the old text and names what the server said when a reload times out", async () => {
    h.getDescribe.mockResolvedValueOnce({ text: "Name: web-0" });
    const t = setup({ ns: "default", resource: "pods", name: "web-0", view: "describe" }, podRes, "describe");
    await vi.advanceTimersByTimeAsync(10);
    h.getDescribe.mockRejectedValueOnce(new ApiError(504, "apiserver_timeout", "504", undefined, { error: { message: "etcd is slow" } }));
    act(t, "retry");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t.root)).toContain("(etcd is slow)");
    expect(textOf(t.root)).toContain("Name: web-0");
    t.dispose();
  });
});
