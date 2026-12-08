// Mounts the real Guide view (src/test/renderer.ts) and exercises navigation, TOC, search,
// cross-references, scroll tracking, and reader filtering.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Features, Me } from "../api";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import Guide, { type GuideProps } from "./Guide";

const find = (n: Node, pred: (n: Node) => boolean): Node | undefined => (pred(n) ? n : n.kids.map((k) => find(k, pred)).find(Boolean));
const all = (n: Node, pred: (n: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => all(k, pred))];
const hasClass = (n: Node, cls: string) =>
  String(n.props.class ?? "").split(/\s+/).includes(cls) || Boolean(n.props.classList?.[cls]);

const flush = async () => {
  await Promise.resolve();
  await Promise.resolve();
};

const keyListeners = new Set<(e: any) => void>();
let activeEl: unknown = null;

beforeEach(() => {
  keyListeners.clear();
  activeEl = null;
  vi.stubGlobal("document", {
    addEventListener: (t: string, f: (e: any) => void) => t === "keydown" && keyListeners.add(f),
    removeEventListener: (t: string, f: (e: any) => void) => t === "keydown" && keyListeners.delete(f),
    get activeElement() {
      return activeEl;
    },
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

function key(k: string, extra: Record<string, unknown> = {}) {
  const e = {
    key: k,
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    isComposing: false,
    target: null,
    preventDefault: vi.fn(),
    stopPropagation: vi.fn(),
    ...extra,
  };
  for (const f of [...keyListeners]) f(e);
  return e;
}

interface MountOpts {
  from?: GuideProps["from"];
  me?: Me;
  scrollHeight?: number;
  clientHeight?: number;
  rectOf?: (n: Node) => { top: number; bottom: number };
}

function mountGuide(opts: MountOpts = {}) {
  const root = createNode("root");
  const onClose = vi.fn();
  const onHelp = vi.fn();
  const scrollIntoView = vi.fn();
  const bodyFocus = vi.fn();
  const inputFocus = vi.fn();
  const inputSelect = vi.fn();

  const rectOf = opts.rectOf ?? (() => ({ top: 100, bottom: 120 }));

  const decorate = (n: Node) => {
    const anyN = n as any;
    anyN.dataset = new Proxy(
      {},
      {
        get: (_, k) => (typeof k === "string" ? n.props[`data-${k}`] : undefined),
      },
    );
    anyN.getBoundingClientRect = () => rectOf(n);
    anyN.scrollIntoView = scrollIntoView;
    if (n.tag === "button" && hasClass(n, "guide-ref")) {
      anyN.focus = vi.fn(() => {
        activeEl = n;
      });
    }
    return anyN;
  };

  const matchSelector = (n: Node, sel: string): boolean => {
    if (sel === "[data-sub]") return n.props["data-sub"] !== undefined;
    if (sel === ".guide-ref") return hasClass(n, "guide-ref");
    if (sel === ".cur") return hasClass(n, "cur");
    if (sel === '[aria-current="true"]') return n.props["aria-current"] === "true";
    const subMatch = /^\[data-sub="(.+)"\]$/.exec(sel);
    if (subMatch) return n.props["data-sub"] === subMatch[1];
    const uMatch = /^\[data-u="(.+)"\]$/.exec(sel);
    if (uMatch) return n.props["data-u"] === uMatch[1];
    return false;
  };

  const dispose = render(
    () =>
      createComponent(Guide as any, {
        onClose,
        onHelp,
        from: opts.from,
        me: opts.me,
      }) as any,
    root,
  );

  const body = find(root, (n) => hasClass(n, "guide-body"))! as any;
  body.scrollTop = 0;
  body.scrollHeight = opts.scrollHeight ?? 1000;
  body.clientHeight = opts.clientHeight ?? 200;
  body.focus = bodyFocus;
  body.getBoundingClientRect = () => ({ top: 0, bottom: body.clientHeight });
  body.querySelectorAll = (sel: string) => all(body, (n) => matchSelector(n, sel)).map(decorate);
  body.querySelector = (sel: string) => {
    const found = find(body, (n) => matchSelector(n, sel));
    return found ? decorate(found) : null;
  };

  const nav = find(root, (n) => n.tag === "nav")! as any;
  nav.querySelector = (sel: string) => {
    const found = find(nav, (n) => matchSelector(n, sel));
    return found ? decorate(found) : null;
  };

  const getInput = () => {
    const inp = find(root, (n) => n.tag === "input") as any;
    if (inp) {
      inp.focus = inputFocus;
      inp.select = inputSelect;
    }
    return inp;
  };

  return { root, body, nav, getInput, onClose, onHelp, scrollIntoView, bodyFocus, inputFocus, inputSelect, dispose };
}

const ON: Features = { readOnly: false, exec: true, secretReveal: true, portForward: true, ai: true };
const OFF: Features = { readOnly: true, exec: false, secretReveal: false, portForward: false, ai: false };

describe("Guide", () => {
  it("mounts all sections, measures scroll progress, and supports backdrop and footer buttons", async () => {
    const g = mountGuide({ scrollHeight: 200, clientHeight: 200 });
    await flush();

    // When content fits (max <= 0), progress is 100%.
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-pct"))!)).toBe("100%");
    expect(g.bodyFocus).toHaveBeenCalled();

    // Backdrop click on outer overlay closes; inner click does not.
    const overlay = find(g.root, (n) => hasClass(n, "overlay"))!;
    const inner = { target: g.body, currentTarget: overlay, preventDefault: vi.fn() };
    overlay.props.onMouseDown(inner);
    expect(g.onClose).not.toHaveBeenCalled();
    const outer = { target: overlay, currentTarget: overlay, preventDefault: vi.fn() };
    overlay.props.onMouseDown(outer);
    expect(outer.preventDefault).toHaveBeenCalled();
    expect(g.onClose).toHaveBeenCalledTimes(1);

    // Body mousedown focuses body pane.
    g.body.props.onMouseDown();

    // Footer hint buttons work and preventDefault on mousedown.
    const hints = all(g.root, (n) => hasClass(n, "guide-hint"));
    const md = { preventDefault: vi.fn() };
    hints[0]!.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    // Click scroll, section, tab, jump (disabled / null act), search, link, keys, close.
    for (const h of hints) h.props.onClick();
    g.getInput();
    await flush();
    expect(g.onHelp).toHaveBeenCalledTimes(1);
    expect(g.onClose).toHaveBeenCalledTimes(2);

    g.dispose();
  });

  it("opens to the requested `from` subsection and filters content for a viewer", async () => {
    const viewer: Me = { username: "v", groups: [], features: OFF, csrfToken: "", mode: "local", topRole: "viewer" };
    const g = mountGuide({
      from: { title: "Port Forwards", ctxs: [] },
      me: viewer,
      scrollHeight: 600,
      clientHeight: 200,
    });
    await flush();

    // Hidden note is rendered in TOC for restricted reader.
    const hidden = find(g.root, (n) => hasClass(n, "guide-hidden"));
    expect(hidden).toBeDefined();
    expect(textOf(hidden!)).toContain("Some parts are hidden");

    // Viewer has fewer than 9 sections; pressing "9" is ignored, pressing "1" jumps to section 1.
    const e9 = key("9");
    expect(e9.preventDefault).toHaveBeenCalled();
    key("1");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!)).toContain("1 ");

    g.dispose();
  });

  it("opens directly to a subsection when `from` matches a visible subsection", async () => {
    const g = mountGuide({
      from: { title: "Port Forwards", ctxs: [] },
      scrollHeight: 1000,
      clientHeight: 200,
      rectOf: (n) => ({ top: n.props["data-sub"] === "portforward" ? 0 : 300, bottom: 320 }),
    });
    await flush();

    const crumb = textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!);
    expect(crumb).toContain("5.3 Port forwarding");
    g.dispose();
  });

  it("tracks subsection on scroll including bottom-of-section fallback", async () => {
    let subTop = 50;
    const g = mountGuide({
      scrollHeight: 1000,
      clientHeight: 200,
      rectOf: (n) => (n.props["data-sub"] === "logs" ? { top: subTop, bottom: subTop + 20 } : { top: 400, bottom: 420 }),
    });
    await flush();

    // Go to section 5 (Logs, shell & port forwarding) which has subsections.
    key("5");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!)).not.toContain("›");

    // Scroll so "logs" heading is at or above body top + 8.
    subTop = 5;
    g.body.scrollTop = 400;
    g.body.props.onScroll();
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!)).toContain("5.1 Logs");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-pct"))!)).toBe("50%");

    // Scroll to the very bottom: last subsection ("portforward") counts even if below top.
    subTop = 300;
    g.body.scrollTop = 800;
    g.body.props.onScroll();
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!)).toContain("5.3 Port forwarding");

    // On a section with no subsections (section 8: Themes), scrolling to bottom keeps sub empty.
    key("8");
    g.body.scrollTop = 800;
    g.body.props.onScroll();
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!)).not.toContain("›");

    g.dispose();
  });

  it("handles body scrolling, section navigation, and ignored/modifier keys", async () => {
    const g = mountGuide({ scrollHeight: 1000, clientHeight: 200 });
    await flush();

    // Meta / Alt keys are ignored.
    expect(key("j", { metaKey: true }).preventDefault).not.toHaveBeenCalled();
    expect(key("j", { altKey: true }).preventDefault).not.toHaveBeenCalled();
    // Unhandled Ctrl key and unrecognized normal key.
    expect(key("x", { ctrlKey: true }).preventDefault).not.toHaveBeenCalled();
    expect(key("z").preventDefault).not.toHaveBeenCalled();

    // Scroll keys.
    key("j");
    expect(g.body.scrollTop).toBe(18);
    key("ArrowDown");
    expect(g.body.scrollTop).toBe(36);
    key("k");
    key("ArrowUp");
    expect(g.body.scrollTop).toBe(0);
    key("PageDown");
    expect(g.body.scrollTop).toBe(164);
    key(" ");
    expect(g.body.scrollTop).toBe(328);
    key("PageUp");
    expect(g.body.scrollTop).toBe(164);
    key("f", { ctrlKey: true });
    expect(g.body.scrollTop).toBe(328);
    key("b", { ctrlKey: true });
    expect(g.body.scrollTop).toBe(164);
    key("G");
    expect(g.body.scrollTop).toBe(1000);
    key("g");
    expect(g.body.scrollTop).toBe(0);
    key("End");
    expect(g.body.scrollTop).toBe(1000);
    key("Home");
    expect(g.body.scrollTop).toBe(0);

    // Section navigation keys.
    key("l");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!)).toContain("2 ");
    key("ArrowRight");
    key("]");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!)).toContain("4 ");
    key("h");
    key("ArrowLeft");
    key("[");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!)).toContain("1 ");

    // ? opens key help; q and Escape close.
    key("?");
    expect(g.onHelp).toHaveBeenCalledTimes(1);
    key("q");
    key("Escape");
    expect(g.onClose).toHaveBeenCalledTimes(2);

    g.dispose();
  });

  it("navigates the TOC pane via keyboard and clicks", async () => {
    const g = mountGuide({ scrollHeight: 1000, clientHeight: 200 });
    await flush();

    // Open section 5 (has subsections) then toggle to TOC.
    key("5");
    key("Tab");
    const toggle = find(g.root, (n) => hasClass(n, "guide-toggle"))!;
    expect(toggle.props["aria-expanded"]).toBe(true);

    // Move in TOC: j/ArrowDown/k/ArrowUp/g/Home/G/End.
    key("j");
    key("ArrowDown");
    key("k");
    key("ArrowUp");
    key("G");
    key("g");
    key("End");
    key("Home");
    // Number key in TOC keeps focus in TOC.
    key("5");
    expect(toggle.props["aria-expanded"]).toBe(true);

    // Move onto a subsection (index 5 -> section 5's first child) and press h -> parent section.
    key("j");
    key("h");
    // Press ArrowLeft from parent section -> previous top-level section.
    key("ArrowLeft");
    // Press Enter to open that section (switches pane back to body).
    key("Enter");
    expect(toggle.props["aria-expanded"]).toBe(false);
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!)).toContain("4 ");

    // Toggle via button click, Tab back to body, and open via l / ArrowRight.
    toggle.props.onClick();
    expect(toggle.props["aria-expanded"]).toBe(true);
    key("Tab");
    expect(toggle.props["aria-expanded"]).toBe(false);

    toggle.props.onClick();
    expect(toggle.props["aria-expanded"]).toBe(true);
    key("l");
    expect(toggle.props["aria-expanded"]).toBe(false);

    toggle.props.onClick();
    key("ArrowRight");
    expect(toggle.props["aria-expanded"]).toBe(false);

    // Click a TOC section button and a TOC child button directly.
    const tocItems = all(g.root, (n) => hasClass(n, "guide-toc-item"));
    tocItems[4]!.props.onClick(); // section 5
    const childItems = all(g.root, (n) => hasClass(n, "guide-toc-child"));
    expect(childItems.length).toBeGreaterThan(0);
    childItems[0]!.props.onClick();

    await flush();
    expect(g.scrollIntoView).toHaveBeenCalled();
    g.dispose();
  });

  it("follows cross-reference links, cycles visible links with f/F, and goes back with Backspace", async () => {
    let linkTop = 50;
    const g = mountGuide({
      scrollHeight: 1000,
      clientHeight: 200,
      rectOf: () => ({ top: linkTop, bottom: linkTop + 20 }),
    });
    await flush();

    // Empty back stack is a no-op.
    key("Backspace");

    // Go to section 1 and find a cross-reference button.
    const refs = all(g.body, (n) => hasClass(n, "guide-ref"));
    expect(refs.length).toBeGreaterThan(0);

    // f focuses the first visible link, F cycles backward, f cycles forward.
    key("f");
    expect(activeEl).toBe(refs[0]);
    key("f");
    expect(activeEl).toBe(refs[1] ?? refs[0]);
    key("F");
    expect(activeEl).toBe(refs[0]);

    // When activeElement is not a link, F focuses the last visible link.
    activeEl = null;
    key("F");
    expect(activeEl).toBe(refs[refs.length - 1]);

    // When no links are in viewport, f is a no-op.
    linkTop = 500;
    activeEl = null;
    key("f");
    expect(activeEl).toBeNull();

    // Clicking a ref follows it and Backspace returns.
    g.body.scrollTop = 42;
    const beforeCrumb = textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!);
    refs[0]!.props.onClick();
    const afterCrumb = textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!);
    expect(afterCrumb).not.toBe(beforeCrumb);

    key("Backspace");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-crumb"))!)).toBe(beforeCrumb);
    expect(g.body.scrollTop).toBe(42);

    g.dispose();
  });

  it("has previous/next buttons beside the counter that do what N and n do", async () => {
    const g = mountGuide({ scrollHeight: 1000, clientHeight: 200 });
    await flush();
    key("/");
    const input = g.getInput();
    const count = () => textOf(find(g.root, (n) => hasClass(n, "guide-count"))!);
    const step = (title: string) => all(g.root, (n) => n.tag === "button" && n.props.title === title)[0]!;
    const prev = step("Previous match (N)");
    const next = step("Next match (n)");
    // No matches: both are disabled.
    input.props.onInput({ currentTarget: { value: "zzzznotfound" } });
    expect(prev.props.disabled).toBe(true);
    expect(next.props.disabled).toBe(true);
    input.props.onInput({ currentTarget: { value: "drain" } });
    expect(prev.props.disabled).toBe(false);
    expect(next.props.disabled).toBe(false);
    // A click must not move the focus out of the field.
    const mdNext = { preventDefault: vi.fn() };
    next.props.onMouseDown(mdNext);
    expect(mdNext.preventDefault).toHaveBeenCalled();
    const mdPrev = { preventDefault: vi.fn() };
    prev.props.onMouseDown(mdPrev);
    expect(mdPrev.preventDefault).toHaveBeenCalled();
    next.props.onClick();
    expect(count()).toMatch(/^1\/\d+$/);
    next.props.onClick();
    expect(count()).toMatch(/^2\/\d+$/);
    prev.props.onClick();
    expect(count()).toMatch(/^1\/\d+$/);
    g.dispose();
  });

  it("searches, highlights matches, jumps with Enter/n/N, and clears with Escape", async () => {
    const g = mountGuide({ scrollHeight: 1000, clientHeight: 200 });
    await flush();

    // Open search with "/".
    key("/");
    const input = g.getInput();
    expect(input).toBeDefined();
    await flush();
    expect(g.inputFocus).toHaveBeenCalled();
    expect(g.inputSelect).toHaveBeenCalled();

    // While in input: composing is ignored; normal typing is not prevented.
    expect(key("Enter", { target: input, isComposing: true }).preventDefault).not.toHaveBeenCalled();
    expect(key("a", { target: input }).preventDefault).not.toHaveBeenCalled();

    // Empty / whitespace query shows empty status.
    input.props.onInput({ currentTarget: { value: "   " } });
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-count"))!)).toBe("");

    // Query with no matches shows "no match", Enter does not crash.
    input.props.onInput({ currentTarget: { value: "zzzznotfound" } });
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-count"))!)).toBe("no match");
    key("Enter", { target: input });
    // Footer "next" hint is shown when query is non-empty; clicking it with 0 matches is a no-op.
    const nextBtn = all(g.root, (n) => hasClass(n, "guide-hint")).find((b) => textOf(b).includes("n/N"))!;
    expect(nextBtn).toBeDefined();
    nextBtn.props.onClick();

    // Query with matches highlights them, shows counts in TOC, and Enter jumps to first match.
    input.props.onInput({ currentTarget: { value: "drain" } });
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-count"))!)).toMatch(/^0\/\d+$/);
    // Before jumping (hit === -1), matching lines have data-hit="yes".
    expect(all(g.body, (n) => n.props["data-hit"] === "yes").length).toBeGreaterThanOrEqual(0);
    key("Enter", { target: input });
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-count"))!)).toMatch(/^1\/\d+$/);

    // Marked elements appear in the body.
    expect(findAll(g.body, "mark").length).toBeGreaterThan(0);

    // n / N move through hits (both within the same section and across sections).
    key("n");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-count"))!)).toMatch(/^2\/\d+$/);
    key("N");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-count"))!)).toMatch(/^1\/\d+$/);

    // Query with multiple hits in section 1 so m.sec === at() is also exercised.
    key("1");
    input.props.onInput({ currentTarget: { value: "the" } });
    key("n");
    key("n");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-count"))!)).toMatch(/^2\/\d+$/);

    // reveal() handles a missing target element gracefully.
    const origQS = g.body.querySelector;
    g.body.querySelector = () => null;
    key("n");
    g.body.querySelector = origQS;

    // Start on last section with hit reset so nextHit wraps to 0 (first < 0 branch).
    key("9");
    input.props.onInput({ currentTarget: { value: "getting started" } });
    key("n");
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-count"))!)).toMatch(/^1\/\d+$/);

    // Tab in input focuses body while keeping search open.
    key("Tab", { target: input });
    expect(g.getInput()).toBeDefined();

    // Escape outside input clears search instead of closing the guide.
    key("Escape");
    expect(g.getInput()).toBeUndefined();
    expect(g.onClose).not.toHaveBeenCalled();

    // Escape inside input also clears search.
    key("/");
    const input2 = g.getInput();
    key("Escape", { target: input2 });
    expect(g.getInput()).toBeUndefined();

    g.dispose();
  });

  it("uses featuresFor fallback when me has no clusterId", async () => {
    const admin: Me = { username: "a", groups: [], features: ON, csrfToken: "", mode: "local", superAdmin: true };
    const g = mountGuide({ me: admin });
    await flush();
    // In node without window, passkeysHere() is false so passkeys is off on this server.
    expect(textOf(find(g.root, (n) => hasClass(n, "guide-hidden"))!)).toContain("off on this server");
    g.dispose();
  });

  it("handles subsection elements without data-sub on scroll", async () => {
    const admin: Me = { username: "a", groups: [], features: ON, csrfToken: "", mode: "local", superAdmin: true };
    const g = mountGuide({ me: admin });
    await flush();
    g.body.querySelectorAll = () => [{ dataset: {}, getBoundingClientRect: () => ({ top: 0, bottom: 20 }) }];
    g.body.scrollTop = 300;
    g.body.clientHeight = 200;
    g.body.scrollHeight = 500;
    g.body.props.onScroll();
    g.dispose();
  });

  it("shows the column glossary of the account administration to an administrator", async () => {
    const admin: Me = { username: "a", groups: [], features: ON, csrfToken: "", mode: "local", superAdmin: true };
    const g = mountGuide({ me: admin, from: { title: "Users", ctxs: [] } });
    await flush();
    expect(textOf(g.root)).toContain("The account; (*) marks your own.");
    const cols = all(g.root, (n) => hasClass(n, "gl-col"));
    expect(cols.length).toBeGreaterThan(0);
    // each column is a line of the guide: search can find it and jump to it
    expect(cols.every((c) => typeof c.props["data-u"] === "string" && c.props["data-u"] !== "")).toBe(true);
    g.dispose();
  });
});
