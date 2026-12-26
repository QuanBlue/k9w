import { describe, expect, it } from "vitest";
import { actionFor, BINDINGS, bindingFor, bindingsFor, displayKey, isTypingTarget, keyName, type KeyCtx, type KeyEventLike } from "./keys";

const div = { tagName: "DIV" } as unknown as EventTarget;
const ev = (key: string, target: EventTarget | null = div, mods: Partial<KeyEventLike> = {}): KeyEventLike => ({
  key,
  target,
  ctrlKey: false,
  metaKey: false,
  altKey: false,
  ...mods,
});
const el = (o: object) => o as unknown as EventTarget;

/** The context sets the views register (App / views). */
const VIEWS: Record<string, KeyCtx[]> = {
  list: ["global", "nav", "table", "res", "nsKeys"],
  pods: ["global", "nav", "table", "res", "nsKeys", "pod", "alllogs", "usage"],
  drillPods: ["global", "nav", "table", "res", "pod"],
  containers: ["global", "nav", "table", "pod"],
  nodes: ["global", "nav", "table", "res", "usage", "node", "edit", "assist"],
  text: ["global", "nav", "text"],
  logs: ["global", "nav", "logs"],
  shellEnded: ["global", "ended"],
  forwardPods: ["global", "nav", "table", "res", "nsKeys", "pod", "edit", "delete", "kill", "pf", "assist"],
  forwardServices: ["global", "nav", "table", "res", "nsKeys", "edit", "delete", "pf", "assist"],
  forwardContainers: ["global", "nav", "table", "pod", "pf", "assist"],
  forwards: ["global", "nav", "table", "pfview"],
  clusters: ["global", "nav", "table", "clusters"],
  users: ["global", "nav", "table", "users"],
  bookmarks: ["global", "nav", "table", "bookmarks"],
  audit: ["global", "nav", "table", "audit"],
  rightsizing: ["global", "nav", "table", "nsKeys", "rightsizing"],
  traffic: ["global", "nav", "table", "nsKeys", "trafficview"],
  securityCheck: ["global", "nav", "table", "securityview"],
  trafficServices: ["global", "nav", "table", "res", "nsKeys", "edit", "delete", "pf", "xray", "traffic", "assist"],
  rolloutHistory: ["global", "nav", "table", "rollouthist"],
  helmHistory: ["global", "nav", "table", "helmhist"],
  changesHistory: ["global", "nav", "table", "changeshist"],
  canI: ["global", "nav", "table", "nsKeys"],
  xrayAll: ["global", "nav", "table", "res", "nsKeys", "pod"],
  xrayOne: ["global", "nav", "table", "res", "pod"],
  overview: ["global", "nav", "overview"],
  security: ["global", "nav", "settings", "secretHistory", "admin"],
  server: ["global", "nav", "settings", "admin"],
  backup: ["global", "nav", "backup", "admin"],
  stats: ["global", "nav", "stats", "admin"],
  aiadmin: ["global", "nav", "aiadmin", "admin"],
  adminSide: ["global", "nav", "admin", "adminSide"],
  profile: ["global", "nav", "profile"],
  profileSide: ["global", "nav", "profile", "profileSide"],
  profileStats: ["global", "nav", "stats", "profile"],
  pulses: ["global", "nav", "nsKeys", "pulses"],
};

describe("keyboard dispatcher", () => {
  it.each([
    ["j", "down"],
    ["ArrowDown", "down"],
    ["k", "up"],
    ["ArrowUp", "up"],
    ["g", "top"],
    ["G", "bottom"],
    ["/", "filter"],
    [":", "command"],
    ["Escape", "escape"],
    ["?", "help"],
    ["d", "describe"],
    ["y", "yaml"],
    ["N", "sortName"],
    ["A", "sortAge"],
    ["S", "sortStatus"],
    ["0", "nsFav"],
    ["9", "nsFav"],
  ])("list: %s -> %s", (key, action) => {
    expect(actionFor(ev(key), VIEWS.list)).toBe(action);
  });

  it("pod keys only in pod views", () => {
    expect(actionFor(ev("l"), VIEWS.list)).toBeNull();
    expect(actionFor(ev("l"), VIEWS.pods)).toBe("logs");
    expect(actionFor(ev("p"), VIEWS.containers)).toBe("prevLogs");
    expect(actionFor(ev("s"), VIEWS.containers)).toBe("shell");
    expect(actionFor(ev("1"), VIEWS.containers)).toBeNull();
    expect(actionFor(ev("d"), VIEWS.containers)).toBeNull();
  });

  it("port forward keys only where the view enables them", () => {
    expect(actionFor(ev("F"), VIEWS.pods)).toBeNull();
    for (const v of [VIEWS.forwardPods, VIEWS.forwardServices, VIEWS.forwardContainers]) expect(actionFor(ev("F"), v)).toBe("portForward");
    expect(actionFor(ev("f"), VIEWS.logs)).toBe("fullScreen");
    expect(actionFor(ev("d", div, { ctrlKey: true }), VIEWS.forwards)).toBe("delete");
    expect(actionFor(ev("Delete"), VIEWS.forwards)).toBe("delete");
    expect(actionFor(ev("Delete"), VIEWS.forwardPods)).toBe("delete"); // Delete is ctrl-d's twin: a browser or extension may take ctrl-d
    expect(actionFor(ev("Enter"), VIEWS.forwards)).toBe("select");
  });

  it("logs and text keys", () => {
    expect(actionFor(ev("s"), VIEWS.logs)).toBe("autoscroll");
    expect(actionFor(ev("t"), VIEWS.logs)).toBe("timestamps");
    expect(actionFor(ev("w"), VIEWS.logs)).toBe("wrap");
    expect(actionFor(ev("C"), VIEWS.logs)).toBe("clear");
    expect(actionFor(ev("c"), VIEWS.logs)).toBe("copy");
    expect(actionFor(ev("m"), VIEWS.logs)).toBe("mark");
    expect(actionFor(ev("s", div, { ctrlKey: true }), VIEWS.logs)).toBe("save");
    expect(actionFor(ev("L"), VIEWS.logs)).toBe("columnLock");
    expect(actionFor(ev("f"), VIEWS.logs)).toBe("fullScreen");
    expect(actionFor(ev("3"), VIEWS.logs)).toBe("tail");
    expect(actionFor(ev("6"), VIEWS.logs)).toBe("tail");
    expect(actionFor(ev("7"), VIEWS.logs)).toBeNull();
    expect(actionFor(ev("n"), VIEWS.text)).toBe("searchNext");
    expect(actionFor(ev("N"), VIEWS.text)).toBe("searchPrev");
    expect(actionFor(ev("w"), VIEWS.text)).toBe("wrap");
    expect(actionFor(ev("c"), VIEWS.text)).toBe("copy");
    expect(actionFor(ev("s", div, { ctrlKey: true }), VIEWS.text)).toBe("save");
    for (const v of [VIEWS.text, VIEWS.logs]) {
      expect(actionFor(ev("h"), v)).toBe("left");
      expect(actionFor(ev("ArrowLeft"), v)).toBe("left");
      expect(actionFor(ev("l"), v)).toBe("right");
      expect(actionFor(ev("ArrowRight"), v)).toBe("right");
    }
    expect(actionFor(ev("Escape"), VIEWS.shellEnded)).toBe("escape");
    expect(actionFor(ev("Enter"), VIEWS.shellEnded)).toBe("escape");
  });

  it("pulses binds digits to nsFav and t to pulseRange", () => {
    expect(actionFor(ev("0"), VIEWS.pulses)).toBe("nsFav");
    expect(actionFor(ev("9"), VIEWS.pulses)).toBe("nsFav");
    expect(actionFor(ev("t"), VIEWS.pulses)).toBe("pulseRange");
    expect(actionFor(ev("n"), VIEWS.pulses)).toBe("pulseNs");
    expect(actionFor(ev("Tab"), VIEWS.pulses)).toBe("pulseNext");
    expect(actionFor(ev("Enter"), VIEWS.pulses)).toBe("select");
  });

  it("maps Ctrl-f / Ctrl-b to page moves and falls back to event.code for IME / non-Latin Ctrl chords", () => {
    expect(actionFor(ev("f", div, { ctrlKey: true }))).toBe("pageDown");
    expect(actionFor(ev("b", div, { ctrlKey: true }))).toBe("pageUp");
    expect(actionFor(ev("F", div, { ctrlKey: true }))).toBe("pageDown");
    // Non-Latin keyboard layout (e.g. Cyrillic) and Windows IME ("Process") fall back to physical code.
    expect(actionFor(ev("в", div, { ctrlKey: true, code: "KeyD" }), VIEWS.forwardPods)).toBe("delete");
    expect(actionFor(ev("Process", div, { ctrlKey: true, code: "KeyD" }), VIEWS.forwardPods)).toBe("delete");
    expect(actionFor(ev("Process", div, { ctrlKey: true, shiftKey: true, code: "KeyX" }), ["global", "shell"])).toBe("leave");
    // Latin layouts keep layout-aware e.key (e.g. Dvorak physical KeyH -> "d").
    expect(actionFor(ev("d", div, { ctrlKey: true, code: "KeyH" }), VIEWS.forwardPods)).toBe("delete");
  });

  it("right-sizing uses ] / [ for tabs and 0-9 for namespace favourites; Profile > Statistics does not duplicate Esc", () => {
    expect(actionFor(ev("]"), VIEWS.rightsizing)).toBe("rsTab");
    expect(actionFor(ev("["), VIEWS.rightsizing)).toBe("rsTab");
    expect(actionFor(ev("0"), VIEWS.rightsizing)).toBe("nsFav");
    expect(actionFor(ev("1"), VIEWS.rightsizing)).toBe("nsFav");
    const esc = bindingsFor(VIEWS.profileStats!).filter((b) => b.keys.includes("Escape"));
    expect(esc).toHaveLength(1);
    expect(esc[0]!.action).toBe("escape");
  });

  it("leaves Meta/Alt combos, browser-reserved Ctrl keys and unbound keys to the browser", () => {
    expect(actionFor(ev("j", div, { metaKey: true }))).toBeNull();
    expect(actionFor(ev("j", div, { altKey: true }))).toBeNull();
    expect(actionFor(ev("x"))).toBeNull();
    expect(keyName(ev("ArrowLeft", div, { ctrlKey: true }))).toBeNull();
    const all = BINDINGS.flatMap((b) => b.keys);
    // Ctrl-d and Ctrl-k are k9s delete and kill: a page may take them (bookmark, search bar).
    for (const k of ["C-w", "C-t", "C-n"]) expect(all).not.toContain(k);
  });

  it.each([
    [{ tagName: "INPUT", type: "text" }],
    [{ tagName: "INPUT" }],
    [{ tagName: "input", type: "search" }],
    [{ tagName: "INPUT", type: "password" }],
    [{ tagName: "TEXTAREA" }],
    [{ tagName: "SELECT" }],
    [{ tagName: "DIV", isContentEditable: true }],
    [{ tagName: "DIV", closest: (s: string) => (s === ".xterm" ? {} : null) }],
  ])("ignores every key while typing in %j", (target) => {
    const ctxs = Object.values(VIEWS).flat();
    for (const b of BINDINGS) {
      for (const k of b.keys) {
        const [key, ctrl] = k.startsWith("C-") ? [k.slice(2), true] : [k, false];
        expect(bindingFor(ev(key, el(target), { ctrlKey: ctrl }), ctxs)).toBeNull();
      }
    }
  });

  it("still handles keys on non-text controls", () => {
    expect(isTypingTarget(el({ tagName: "INPUT", type: "checkbox" }))).toBe(false);
    expect(isTypingTarget(el({ tagName: "BUTTON" }))).toBe(false);
    expect(isTypingTarget(el({ tagName: "BUTTON", getAttribute: (n: string) => (n === "role" ? "combobox" : null) }))).toBe(true);
    expect(isTypingTarget(null)).toBe(false);
    expect(actionFor(ev("j", el({ tagName: "INPUT", type: "checkbox" })))).toBe("down");
  });

  it.each(Object.entries(VIEWS))("binds each key at most once in the %s view", (_name, ctxs) => {
    const all = bindingsFor(ctxs).flatMap((b) => b.keys);
    expect(new Set(all).size).toBe(all.length);
  });

  it("a view's own key wins over the generic table key (shift-r in Clusters is Right-sizing)", () => {
    expect(actionFor(ev("R"), VIEWS.clusters)).toBe("clusterSizing");
    expect(bindingsFor(VIEWS.clusters!).some((b) => b.action === "sortReady")).toBe(false);
    // Elsewhere shift-r still sorts by READY, except on nodes where it drains.
    expect(actionFor(ev("R"), VIEWS.list)).toBe("sortReady");
    expect(actionFor(ev("R"), ["global", "nav", "table"])).toBe("sortReady");
    expect(actionFor(ev("R"), VIEWS.nodes)).toBe("drain");
    expect(actionFor(ev("r"), VIEWS.nodes)).toBeNull();
  });

  it("maps Shift-d to debug on pods/containers and nodeDebug on nodes without conflicts", () => {
    expect(actionFor(ev("D"), VIEWS.pods)).toBe("debug");
    expect(actionFor(ev("D"), VIEWS.drillPods)).toBe("debug");
    expect(actionFor(ev("D"), VIEWS.containers)).toBe("debug");
    expect(actionFor(ev("D"), VIEWS.nodes)).toBe("nodeDebug");
    expect(actionFor(ev("D"), VIEWS.list)).toBeNull();
    expect(displayKey("D")).toBe("shift-d");
  });

  it("maps Shift-v to traffic map on services/workloads and trafficview keys without conflicts", () => {
    expect(actionFor(ev("V"), VIEWS.trafficServices)).toBe("traffic");
    expect(actionFor(ev("V"), VIEWS.list)).toBeNull();
    expect(displayKey("V")).toBe("shift-v");
    expect(actionFor(ev("v"), VIEWS.traffic)).toBe("tmView");
    expect(actionFor(ev("t"), VIEWS.traffic)).toBe("tmWindow");
    expect(actionFor(ev("e"), VIEWS.traffic)).toBe("tmFailing");
    expect(actionFor(ev("f"), VIEWS.traffic)).toBe("tmFocus");
    expect(actionFor(ev("h"), VIEWS.traffic)).toBe("tmHops");
    expect(["n", "o", "b", "i", "c", "u"].map((k) => actionFor(ev(k), VIEWS.traffic))).toEqual(["tmNs", "tmOthers", "tmGroup", "tmImage", "tmCopy", "tmReset"]);
    expect(actionFor(ev("d"), VIEWS.traffic)).toBe("describe");
    expect(actionFor(ev("r"), VIEWS.traffic)).toBe("tmRefresh");
  });

  it("displays keys the k9s way", () => {
    expect(displayKey("C-f")).toBe("ctrl-f");
    expect(displayKey("N")).toBe("shift-n");
    expect(displayKey("Enter")).toBe("enter");
    expect(displayKey("Tab")).toBe("tab");
    expect(displayKey("Escape")).toBe("esc");
    expect(displayKey("d")).toBe("d");
    expect(displayKey("Delete")).toBe("del");
  });
});

describe("shell keys", () => {
  const shell: KeyCtx[] = ["global", "shell"];
  it("Ctrl-Shift-X closes the shell; Ctrl-x alone is not taken", () => {
    expect(keyName(ev("X", div, { ctrlKey: true, shiftKey: true }))).toBe("C-S-x");
    expect(actionFor(ev("X", div, { ctrlKey: true, shiftKey: true }), shell)).toBe("leave");
    expect(actionFor(ev("x", div, { ctrlKey: true }), shell)).toBeNull();
    expect(displayKey("C-S-x")).toBe("ctrl-shift-x");
  });
  it("Ctrl-Shift-letter does not trigger the plain Ctrl binding", () => {
    expect(actionFor(ev("F", div, { ctrlKey: true, shiftKey: true }), VIEWS.list)).toBeNull();
    expect(actionFor(ev("f", div, { ctrlKey: true }), VIEWS.list)).toBe("pageDown");
  });
  it("Esc outside the terminal is a shell key; inside the terminal it belongs to the program", () => {
    expect(actionFor(ev("Escape"), shell)).toBe("escape");
    const xtermTextarea = el({ tagName: "TEXTAREA", closest: () => ({}) });
    expect(actionFor(ev("Escape", xtermTextarea), shell)).toBeNull();
  });
  it("the shell exit chord is shown in the header hints", () => {
    expect(bindingsFor(shell).some((b) => b.action === "leave" && b.hint)).toBe(true);
  });
  it("displayKey formats space and ctrl-space", async () => {
    const { displayKey } = await import("./keys");
    expect(displayKey(" ")).toBe("space");
    expect(displayKey("C- ")).toBe("ctrl-space");
  });
});
