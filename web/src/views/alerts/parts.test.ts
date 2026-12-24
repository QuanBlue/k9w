// The smaller sections and controls of the Alerts panel: namespace picker, matcher and chip
// editors, copy box, silences, history, muted alerts, delivery log and receiver sources.
import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api";
import { createComponent, createNode, render, textOf, type Node } from "../../test/renderer";
import type { HistoryPage, ReceiverStatus, V2Silence } from "./amApi";
import { ChipsInput, CheckList, CopyBox, MatchersEditor } from "./amParts";
import { DeliveriesSection } from "./DeliveriesSection";
import { HistorySection } from "./HistorySection";
import { MutedSection } from "./MutedSection";
import { NsMultiSelect } from "./NsMultiSelect";
import { SilenceDialog } from "./SilenceDialog";
import { SilencesSection } from "./SilencesSection";
import { externalAddress, SourcesSection } from "./SourcesSection";

const h = vi.hoisted(() => ({
  silences: [] as V2Silence[] | Error,
  posted: [] as unknown[],
  postError: null as Error | null,
  postGate: null as Promise<void> | null,
  expired: [] as string[],
  expireError: null as Error | null,
  expireGate: null as Promise<void> | null,
  history: null as HistoryPage | Error | null,
  historyCalls: [] as Record<string, unknown>[],
  historyGate: null as Promise<void> | null,
  status: null as ReceiverStatus | Error | null,
  statusReads: 0,
  tokenCalls: [] as string[],
  tokenError: null as Error | null,
  tokenGate: null as Promise<void> | null,
  muteCalls: [] as unknown[],
  muteError: null as Error | null,
  muteGate: null as Promise<void> | null,
}));

vi.mock("../../components/Select", async (orig) => {
  const real = await orig<typeof import("../../components/Select")>();
  const r = await import("../../test/renderer");
  return {
    ...real,
    Select: (p: Record<string, unknown>) => {
      const el = r.createElement("select");
      r.spread(el, p, true);
      return el;
    },
  };
});
vi.mock("../../auth/stepup", () => ({ withStepUp: (f: () => unknown) => f() }));
vi.mock("./amApi", async (orig) => {
  const real = await orig<typeof import("./amApi")>();
  const made = (id: string) => ({ cluster: "default", token: { id, kind: "read" as const, name: "graf", prefix: "k9wa_n", createdBy: "root", createdAt: "2026-12-18T00:00:00Z" }, secret: "k9wa_NEW_SECRET" });
  return {
    ...real,
    listV2Silences: async () => {
      if (h.silences instanceof Error) throw h.silences;
      return structuredClone(h.silences);
    },
    postV2Silence: async (_c: string, body: unknown) => {
      if (h.postGate) await h.postGate;
      if (h.postError) throw h.postError;
      h.posted.push(body);
      return { silenceID: "new-1" };
    },
    expireV2Silence: async (_c: string, id: string) => {
      if (h.expireGate) await h.expireGate;
      if (h.expireError) throw h.expireError;
      h.expired.push(id);
    },
    getAmHistory: async (_c: string, o: Record<string, unknown>) => {
      h.historyCalls.push(o);
      if (h.historyGate) await h.historyGate;
      if (h.history instanceof Error) throw h.history;
      return structuredClone(h.history!);
    },
    getReceiverStatus: async () => {
      h.statusReads++;
      if (h.status instanceof Error) throw h.status;
      return structuredClone(h.status!);
    },
    createAmToken: async (_c: string, kind: string, name: string) => {
      if (h.tokenGate) await h.tokenGate;
      if (h.tokenError) throw h.tokenError;
      h.tokenCalls.push(`create ${kind} ${name}`);
      return made("n1");
    },
    rotateAmToken: async (_c: string, id: string) => {
      if (h.tokenGate) await h.tokenGate;
      if (h.tokenError) throw h.tokenError;
      h.tokenCalls.push(`rotate ${id}`);
      return made(id);
    },
    revokeAmToken: async (_c: string, id: string) => {
      if (h.tokenGate) await h.tokenGate;
      if (h.tokenError) throw h.tokenError;
      h.tokenCalls.push(`revoke ${id}`);
    },
  };
});
vi.mock("./api", async (orig) => {
  const real = await orig<typeof import("./api")>();
  const call = async (what: string, body: unknown) => {
    if (h.muteGate) await h.muteGate;
    if (h.muteError) throw h.muteError;
    h.muteCalls.push([what, body]);
  };
  return { ...real, muteClusterAlert: (_c: string, b: unknown) => call("mute", b), unmuteClusterAlert: (_c: string, b: unknown) => call("unmute", b) };
});

let dispose = () => {};
const tick = async () => {
  for (let i = 0; i < 15; i++) await Promise.resolve();
};
const gate = () => {
  let open!: () => void;
  const p = new Promise<void>((r) => (open = r));
  return { p, open };
};
const walk = (n: Node, pred: (x: Node) => boolean): Node[] => [...(pred(n) ? [n] : []), ...n.kids.flatMap((k) => walk(k, pred))];
const byProp = (root: Node, key: string, val?: unknown) => walk(root, (n) => (val === undefined ? key in n.props : n.props[key] === val));
const one = (root: Node, key: string, val?: unknown) => {
  const got = byProp(root, key, val);
  expect(got.length, `${key}=${String(val)}`).toBeGreaterThan(0);
  return got[0]!;
};
const plain = (n: Node) => textOf(n).replace(/&amp;/g, "&").replace(/&lt;/g, "<").replace(/&gt;/g, ">");
const button = (root: Node, text: string) => {
  const b = walk(root, (n) => n.tag === "button" && plain(n).trim() === text)[0];
  expect(b, `button ${text}`).toBeTruthy();
  return b!;
};
const ev = (over: Record<string, unknown> = {}) => ({ preventDefault: vi.fn(), stopPropagation: vi.fn(), currentTarget: { blur: vi.fn(), value: "" }, target: null, ...over });
const fire = (n: Node, name: string, e: Record<string, unknown> = ev()) => {
  (n.props[name] as (x: unknown) => unknown)(e);
  return e;
};
const key = (n: Node, k: string, over: Record<string, unknown> = {}) => fire(n, "onKeyDown", ev({ key: k, ...over })) as ReturnType<typeof ev>;
const type = (n: Node, value: string) => fire(n, "onInput", ev({ currentTarget: { value } }));
const change = (n: Node, value: string) => (n.props.onChange as (v: string) => void)(value);
const mount = (component: unknown, props: Record<string, unknown>) => {
  const root = createNode("root");
  dispose = render(() => createComponent(component as never, props as never), root);
  return root;
};

const writeText = vi.fn(async (_t: string) => {});

beforeEach(() => {
  h.silences = [];
  h.posted.length = 0;
  h.postError = null;
  h.postGate = null;
  h.expired.length = 0;
  h.expireError = null;
  h.expireGate = null;
  h.history = { records: [], more: false };
  h.historyCalls.length = 0;
  h.historyGate = null;
  h.status = null;
  h.statusReads = 0;
  h.tokenCalls.length = 0;
  h.tokenError = null;
  h.tokenGate = null;
  h.muteCalls.length = 0;
  h.muteError = null;
  h.muteGate = null;
  writeText.mockReset();
  vi.stubGlobal("window", { addEventListener: vi.fn(), removeEventListener: vi.fn(), innerHeight: 800, innerWidth: 1200, location: { origin: "https://ui.example.com" } });
  vi.stubGlobal("document", { activeElement: null, querySelector: () => null, querySelectorAll: () => [], getElementById: () => null, addEventListener: vi.fn(), removeEventListener: vi.fn() });
  vi.stubGlobal("navigator", { clipboard: { writeText } });
});
afterEach(() => {
  dispose();
  dispose = () => {};
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("namespace picker", () => {
  const open = (selected: string[] = [], options = ["web", "api", "web"], extra: Record<string, unknown> = {}) => {
    const [sel, setSel] = createSignal(selected);
    const onFocus = vi.fn();
    const root = mount(NsMultiSelect, {
      id: "ns",
      label: "Namespaces",
      placeholder: "all",
      get selected() {
        return sel();
      },
      options,
      onChange: (v: string[]) => setSel(v),
      onFocus,
      ...extra,
    });
    const btn = one(root, "id", "ns");
    const opts = () => walk(root, (n) => n.props.role === "option").map((n) => plain(n).trim());
    const filter = () => one(root, "aria-label", "Filter Namespaces");
    return { root, btn, sel, opts, filter, onFocus };
  };

  it("offers each known and selected namespace once, sorted", () => {
    const p = open(["zed"]);
    fire(p.btn, "onClick");
    expect(p.opts()).toEqual(["api", "web", "✓zed"]);
    expect(p.onFocus).toHaveBeenCalled();
    fire(p.btn, "onClick");
    expect(p.opts()).toEqual([]);
  });

  it("opens from the keyboard and closes with Escape", () => {
    const p = open();
    expect(key(p.btn, "a").preventDefault).not.toHaveBeenCalled();
    expect(byProp(p.root, "role", "listbox")).toHaveLength(0);
    for (const k of ["Enter", " ", "ArrowDown"]) {
      expect(key(p.btn, k).preventDefault).toHaveBeenCalled();
      expect(byProp(p.root, "role", "listbox")).toHaveLength(1);
      expect(key(p.btn, "x").preventDefault).not.toHaveBeenCalled();
      key(p.btn, "Escape");
      expect(byProp(p.root, "role", "listbox")).toHaveLength(0);
    }
    fire(p.btn, "onFocus");
    expect(p.onFocus).toHaveBeenCalled();
  });

  it("moves the highlight with the arrows and picks with Enter or a click", () => {
    const p = open();
    fire(p.btn, "onClick");
    const active = () => walk(p.root, (n) => n.props.role === "option").findIndex((n) => (n.props.classList as Record<string, boolean>)["k-opt-hi"]);
    key(p.filter(), "ArrowDown");
    key(p.filter(), "ArrowDown");
    expect(active()).toBe(1);
    key(p.filter(), "ArrowUp");
    key(p.filter(), "ArrowUp");
    expect(active()).toBe(0);
    key(p.filter(), "Enter");
    expect(p.sel()).toEqual(["api"]);
    const rows = walk(p.root, (n) => n.props.role === "option");
    fire(rows[1]!, "onMouseMove");
    expect(active()).toBe(1);
    fire(rows[1]!, "onClick");
    expect(p.sel()).toEqual(["api", "web"]);
    fire(rows[1]!, "onClick");
    expect(p.sel()).toEqual(["api"]);
    fire(rows[0]!, "onMouseDown");
  });

  it("toggles a typed namespace, adds several typed ones, and keeps the list unchanged when there is nothing", () => {
    const p = open(["web"]);
    fire(p.btn, "onClick");
    type(p.filter(), "api");
    key(p.filter(), "Enter");
    expect(p.sel()).toEqual(["web", "api"]);
    type(p.filter(), "custom-ns, api other");
    expect(p.opts()).toEqual([]);
    expect(plain(p.root)).toContain("press Enter to add");
    // arrows do nothing on an empty list
    expect(key(p.filter(), "ArrowDown").preventDefault).not.toHaveBeenCalled();
    expect(key(p.filter(), "ArrowUp").preventDefault).not.toHaveBeenCalled();
    key(p.filter(), "Enter");
    expect(p.sel()).toEqual(["web", "api", "custom-ns", "other"]);
    key(p.filter(), "Home");
    expect(key(p.filter(), "Escape").preventDefault).toHaveBeenCalled();
    expect(byProp(p.root, "role", "listbox")).toHaveLength(0);
  });

  it("says when no namespaces are loaded, and Enter then picks nothing", () => {
    const p = open([], []);
    fire(p.btn, "onClick");
    expect(plain(p.root)).toContain("no namespaces loaded");
    key(p.filter(), "Enter");
    expect(p.sel()).toEqual([]);
  });

  it("removes a namespace from its chip without opening, and closes when the focus leaves", () => {
    const p = open(["web", "api"]);
    const x = one(p.root, "aria-label", "Remove web");
    fire(x, "onMouseDown");
    const e = fire(x, "onClick") as ReturnType<typeof ev>;
    expect(e.stopPropagation).toHaveBeenCalled();
    expect(p.sel()).toEqual(["api"]);
    const wrap = one(p.root, "class", "set-multi al-ns-multi");
    fire(wrap, "onFocusOut", ev({ relatedTarget: null }));
    fire(p.btn, "onClick");
    fire(wrap, "onFocusOut", ev({ relatedTarget: {} }));
    expect(byProp(p.root, "role", "listbox")).toHaveLength(0);
    fire(p.btn, "onClick");
    // focus moving inside the picker keeps it open
    (wrap as unknown as { contains: () => boolean }).contains = () => true;
    fire(wrap, "onFocusOut", ev({ relatedTarget: {} }));
    expect(byProp(p.root, "role", "listbox")).toHaveLength(1);
    fire(p.btn, "onMouseDown");
  });
});

describe("shared controls", () => {
  it("copies the text and says so, or says the text must be copied by hand", async () => {
    const onCopied = vi.fn();
    const root = mount(CopyBox, { text: "a: 1\n- b", label: "Config", yaml: true, onCopied });
    expect(plain(root)).toContain("a: 1\n- b");
    fire(button(root, "<Copy>"), "onClick");
    await tick();
    expect(writeText).toHaveBeenCalledWith("a: 1\n- b");
    expect(onCopied).toHaveBeenLastCalledWith("Config copied");
    writeText.mockRejectedValueOnce(new Error("denied"));
    fire(button(root, "<Copy>"), "onClick");
    await tick();
    expect(onCopied).toHaveBeenLastCalledWith("cannot copy: select the text and copy it");
  });

  it("copies without a listener, plain text included", async () => {
    const root = mount(CopyBox, { text: "secret", label: "Token", secret: true });
    fire(button(root, "<Copy>"), "onClick");
    writeText.mockRejectedValueOnce(new Error("denied"));
    fire(button(root, "<Copy>"), "onClick");
    await tick();
    expect(writeText).toHaveBeenCalledTimes(2);
    expect(one(root, "data-secret").props["data-secret"]).toBe("");
  });

  it("adds chips on Enter, comma and blur, without repeats, and removes them", () => {
    const [v, setV] = createSignal(["a"]);
    const root = mount(ChipsInput, {
      label: "Labels",
      get value() {
        return v();
      },
      onChange: setV,
    });
    const input = one(root, "aria-label", "Add to Labels");
    expect(input.props.placeholder).toBe("add…");
    key(input, "Enter");
    expect(v()).toEqual(["a"]);
    type(input, "b, a c");
    key(input, ",");
    expect(v()).toEqual(["a", "b", "c"]);
    type(input, "d");
    fire(input, "onBlur");
    expect(v()).toEqual(["a", "b", "c", "d"]);
    key(input, "Backspace");
    expect(v()).toEqual(["a", "b", "c"]);
    fire(one(root, "aria-label", "Remove b"), "onClick");
    expect(v()).toEqual(["a", "c"]);
    const esc = key(input, "Escape") as ReturnType<typeof ev>;
    expect(esc.currentTarget.blur).toHaveBeenCalled();
    type(input, "half");
    key(input, "Backspace");
    expect(v()).toEqual(["a", "c"]);
  });

  it("checks and unchecks options, and says when there are none", () => {
    const onChange = vi.fn();
    const root = mount(CheckList, { label: "Channels", options: [{ value: "a", label: "A" }, { value: "b", label: "B" }], selected: ["a"], onChange });
    const boxes = byProp(root, "type", "checkbox");
    fire(boxes[1]!, "onChange", ev({ currentTarget: { checked: true } }));
    expect(onChange).toHaveBeenLastCalledWith(["a", "b"]);
    fire(boxes[0]!, "onChange", ev({ currentTarget: { checked: false } }));
    expect(onChange).toHaveBeenLastCalledWith([]);
    dispose();
    expect(plain(mount(CheckList, { label: "Channels", options: [], selected: [], onChange }))).toContain("none available");
  });

  it("edits, adds and removes matcher rows", () => {
    const [v, setV] = createSignal([{ name: "a", op: "=" as "=" | "=~", value: "1" }]);
    const root = mount(MatchersEditor, {
      label: "M",
      get value() {
        return v();
      },
      onChange: setV,
    });
    type(one(root, "aria-label", "M: label name 1"), "sev");
    change(one(root, "aria-label", "M: operator 1"), "=~");
    type(one(root, "aria-label", "M: value 1"), "(");
    expect(v()).toEqual([{ name: "sev", op: "=~", value: "(" }]);
    const value = one(root, "aria-label", "M: value 1");
    expect(value.props["aria-invalid"]).toBe(true);
    expect(value.props.placeholder).toBe("regular expression");
    fire(button(root, "<Add matcher>"), "onClick");
    expect(v()).toHaveLength(2);
    expect(one(root, "aria-label", "M: value 2").props.placeholder).toBe("value");
    fire(one(root, "aria-label", "Remove matcher 1 of M"), "onClick");
    expect(v()).toEqual([{ name: "", op: "=", value: "" }]);
  });
});

describe("new silence", () => {
  const dialog = (extra: Record<string, unknown> = {}) => {
    const flash = vi.fn();
    const onClose = vi.fn();
    const onCreated = vi.fn();
    const root = mount(SilenceDialog, { cluster: "default", flash, onClose, onCreated, ...extra });
    const comment = () => one(root, "id", "am-sil-comment");
    return { root, flash, onClose, onCreated, comment, create: () => fire(button(root, "<Create>"), "onClick") };
  };

  it("shows why a silence cannot be made, then creates it", async () => {
    const d = dialog({ matchers: [{ name: "alertname", op: "=", value: "X" }] });
    d.create();
    await tick();
    expect(plain(d.root)).toContain("needs a comment");
    expect(h.posted).toEqual([]);
    type(d.comment(), "maintenance");
    key(d.comment(), "a");
    expect(h.posted).toEqual([]);
    key(d.comment(), "Enter");
    await tick();
    expect(h.posted).toHaveLength(1);
    expect(d.onCreated).toHaveBeenCalledWith("new-1");
    expect(d.flash).toHaveBeenCalledWith("silence created", "ok");
    expect(byProp(d.root, "role", "alert")).toHaveLength(0);
  });

  it("asks for the custom end, keeps a pinned namespace, and shows the server's refusal", async () => {
    const d = dialog({ matchers: [{ name: "namespace", op: "=~", value: ".*" }, { name: "pod", op: "=", value: "p" }], pinNamespace: "web", comment: "c", by: "ann" });
    expect(plain(one(d.root, "data-pinned", "namespace"))).toContain('namespace="web"');
    change(one(d.root, "id", "am-sil-dur"), "custom");
    type(one(d.root, "aria-label", "Silence ends at"), "2999-01-01T00:00");
    h.postError = new ApiError(403, "forbidden", "not your namespace");
    d.create();
    await tick();
    expect(plain(d.root)).toContain("not your namespace");
    expect(d.onCreated).not.toHaveBeenCalled();
    h.postError = null;
    d.create();
    await tick();
    const body = h.posted[0] as { createdBy: string; matchers: { name: string; value: string }[] };
    expect(body.createdBy).toBe("ann");
    expect(body.matchers.map((m) => `${m.name}=${m.value}`)).toEqual(["namespace=web", "pod=p"]);
    fire(button(d.root, "<Cancel>"), "onClick");
    expect(d.onClose).toHaveBeenCalled();
  });

  it("sends one request while one is in flight", async () => {
    const d = dialog({ matchers: [{ name: "a", op: "=", value: "b" }], comment: "c" });
    const g = gate();
    h.postGate = g.p;
    d.create();
    d.create();
    g.open();
    await tick();
    expect(h.posted).toHaveLength(1);
  });
});

const silence = (id: string, state: V2Silence["status"]["state"], endsAt: string, over: Partial<V2Silence> = {}): V2Silence => ({
  id,
  status: { state },
  matchers: [{ name: "alertname", value: id, isRegex: false, isEqual: true }],
  startsAt: "2026-12-18T00:00:00Z",
  endsAt,
  createdBy: "ann",
  comment: `why ${id}`,
  ...over,
});

describe("silences section", () => {
  const show = () => {
    const flash = vi.fn();
    const root = mount(SilencesSection, { cluster: "default", store: { flash } });
    const ids = () => byProp(root, "data-silence").map((n) => n.props["data-silence"]);
    return { root, flash, ids };
  };

  it("lists active then pending by end time, and expired ones only on request", async () => {
    h.silences = [silence("old", "expired", "2026-12-17T00:00:00Z"), silence("later", "pending", "2026-12-20T00:00:00Z"), silence("b", "active", "2026-12-21T00:00:00Z"), silence("a", "active", "2026-12-19T00:00:00Z")];
    const s = show();
    expect(plain(s.root)).toContain("Loading silences…");
    await tick();
    expect(s.ids()).toEqual(["a", "b", "later"]);
    expect(plain(s.root)).toContain("SILENCES (3)");
    change(one(s.root, "aria-label", "Silences shown"), "all");
    expect(s.ids()).toEqual(["a", "b", "later", "old"]);
    expect(walk(one(s.root, "data-silence", "old"), (n) => n.tag === "button")).toHaveLength(0);
  });

  it("expires a silence once and reports the result", async () => {
    h.silences = [silence("a", "active", "2026-12-19T00:00:00Z"), silence("b", "active", "2026-12-20T00:00:00Z", { matchers: [] })];
    const s = show();
    await tick();
    const expire = (id: string) => fire(button(one(s.root, "data-silence", id), "<Expire>"), "onClick");
    const g = gate();
    h.expireGate = g.p;
    expire("a");
    expire("a");
    g.open();
    await tick();
    expect(h.expired).toEqual(["a"]);
    expect(s.flash).toHaveBeenLastCalledWith('expired the silence of alertname="a"', "ok");
    h.expireGate = null;
    expire("b");
    await tick();
    expect(s.flash).toHaveBeenLastCalledWith("expired the silence of b", "ok");
    h.expireError = new ApiError(500, "500", "boom");
    expire("a");
    await tick();
    expect(s.flash).toHaveBeenLastCalledWith(expect.stringContaining("boom"), "err");
  });

  it("says when there are none, shows a failing read, and refreshes", async () => {
    vi.useFakeTimers();
    h.silences = new ApiError(500, "500", "store down");
    const s = show();
    await tick();
    expect(plain(s.root)).toContain("store down");
    h.silences = [];
    await vi.advanceTimersByTimeAsync(15_000);
    expect(plain(s.root)).toContain("No silences.");
    expect(plain(s.root)).not.toContain("store down");
  });

  it("says when the server has no silences", async () => {
    h.silences = new ApiError(404, "404", "x");
    const s = show();
    await tick();
    expect(plain(s.root)).toContain("Silences are not available on this server.");
  });

  it("ignores an answer that arrives after it is gone", async () => {
    for (const answer of [[silence("a", "active", "2026-12-19T00:00:00Z")], new ApiError(500, "500", "late")]) {
      h.silences = answer;
      const s = show();
      dispose();
      await tick();
      expect(plain(s.root)).not.toContain("late");
      expect(s.ids()).toEqual([]);
    }
  });

  it("opens the new silence dialog, and reads the list again after one is created", async () => {
    const s = show();
    await tick();
    fire(button(s.root, "<New silence>"), "onClick");
    fire(button(s.root, "<Cancel>"), "onClick");
    expect(plain(s.root)).not.toContain("New silenceMatchers");
    fire(button(s.root, "<New silence>"), "onClick");
    fire(button(s.root, "<Add matcher>"), "onClick");
    type(one(s.root, "aria-label", "Silence matchers: label name 1"), "a");
    type(one(s.root, "aria-label", "Silence matchers: value 1"), "b");
    type(one(s.root, "id", "am-sil-comment"), "c");
    h.silences = [silence("fresh", "active", "2026-12-19T00:00:00Z")];
    fire(button(s.root, "<Create>"), "onClick");
    await tick();
    expect(s.ids()).toEqual(["fresh"]);
    expect(byProp(s.root, "id", "am-sil-comment")).toHaveLength(0);
  });
});

describe("history section", () => {
  const rec = (at: string, event: "fired" | "failed" | "sent", alertname = "K9wCrashLoop", over: Record<string, unknown> = {}) => ({ at, fingerprint: at, alertname, event, ...over });
  const show = () => {
    const flash = vi.fn();
    const root = mount(HistorySection, { cluster: "default", store: { flash } });
    const events = () => byProp(root, "data-event").map((n) => n.props["data-event"]);
    return { root, flash, events };
  };

  it("lists the events with receiver and channel, filtered by name and event", async () => {
    h.history = { records: [rec("2026-12-18T02:00:00Z", "failed", "K9wCrashLoop", { receiver: "team", channel: "tg", detail: "chat gone" }), rec("2026-12-18T01:00:00Z", "fired", "Other")], more: false };
    const s = show();
    expect(plain(s.root)).toContain("Loading the history…");
    await tick();
    expect(s.events()).toEqual(["failed", "fired"]);
    expect(plain(s.root)).toContain("team / tg");
    expect(plain(s.root)).toContain("chat gone");
    type(one(s.root, "aria-label", "Filter by alert name"), "crash");
    expect(s.events()).toEqual(["failed"]);
    change(one(s.root, "aria-label", "Filter by event"), "sent");
    expect(plain(s.root)).toContain("No events match.");
    type(one(s.root, "aria-label", "Filter by alert name"), "");
    expect(plain(s.root)).toContain("No events match.");
    const esc = key(one(s.root, "aria-label", "Filter by alert name"), "Escape") as ReturnType<typeof ev>;
    expect(esc.currentTarget.blur).toHaveBeenCalled();
    key(one(s.root, "aria-label", "Filter by alert name"), "a");
  });

  it("loads older pages from the server's cursor and reports a failure", async () => {
    h.history = { records: [rec("2026-12-18T02:00:00Z", "fired")], more: true };
    const s = show();
    await tick();
    expect(plain(s.root)).toContain("HISTORY (1+)");
    const older = () => fire(button(s.root, "<Older>"), "onClick");
    const g = gate();
    h.historyGate = g.p;
    h.history = { records: [rec("2026-12-18T01:00:00Z", "sent")], more: true, nextBefore: "cursor-1" };
    older();
    older();
    g.open();
    await tick();
    expect(h.historyCalls.map((c) => c.before)).toEqual([undefined, "2026-12-18T02:00:00Z"]);
    expect(s.events()).toEqual(["fired", "sent"]);
    h.historyGate = null;
    h.history = new ApiError(500, "500", "boom");
    older();
    await tick();
    expect(h.historyCalls.at(-1)?.before).toBe("cursor-1");
    expect(s.flash).toHaveBeenCalledWith(expect.stringContaining("boom"), "err");
    h.history = { records: undefined as never, more: false };
    older();
    await tick();
    expect(s.events()).toEqual(["fired", "sent"]);
  });

  it("does nothing when there is no older record to start from", async () => {
    h.history = { records: undefined as never, more: true };
    const s = show();
    await tick();
    fire(button(s.root, "<Older>"), "onClick");
    await tick();
    expect(h.historyCalls).toHaveLength(1);
    expect(plain(s.root)).toContain("No events.");
  });

  it("refreshes in the background, shows errors, and pauses while older pages load", async () => {
    vi.useFakeTimers();
    h.history = new ApiError(500, "500", "down");
    const s = show();
    await tick();
    expect(plain(s.root)).toContain("down");
    h.history = { records: [rec("2026-12-18T02:00:00Z", "fired")], more: true };
    await vi.advanceTimersByTimeAsync(30_000);
    expect(h.historyCalls.at(-1)).toMatchObject({ background: true });
    const g = gate();
    h.historyGate = g.p;
    fire(button(s.root, "<Older>"), "onClick");
    const calls = h.historyCalls.length;
    await vi.advanceTimersByTimeAsync(30_000);
    expect(h.historyCalls).toHaveLength(calls);
    g.open();
  });

  it("says when the server has no history, and ignores late answers", async () => {
    h.history = new ApiError(404, "404", "x");
    const s = show();
    await tick();
    expect(plain(s.root)).toContain("The history is not available on this server.");
    dispose();
    for (const answer of [{ records: [rec("1", "fired")], more: false }, new ApiError(500, "500", "late")] as const) {
      h.history = answer as unknown as HistoryPage;
      const late = show();
      dispose();
      await tick();
      expect(late.events()).toEqual([]);
      expect(plain(late.root)).not.toContain("late");
    }
  });
});

describe("muted alerts", () => {
  const obj = { kind: "crashloop" as const, namespace: "web", name: "api-1" };
  const sec = { kind: "security" as const, namespace: "", name: "cluster-thing" };
  const show = (view: Record<string, unknown>) => {
    const flash = vi.fn();
    const load = vi.fn(async () => {});
    const root = mount(MutedSection, { cluster: "default", store: { view: () => view, flash, load } });
    return { root, flash, load };
  };

  it("mutes the chosen open alert for the chosen time", async () => {
    const s = show({ enabled: true, openObjects: [obj, sec], muted: [] });
    const what = () => one(s.root, "aria-label", "Alert to mute");
    const how = () => one(s.root, "aria-label", "Mute duration");
    const labels = (n: Node) => (n.props.options as { label: string }[]).map((o) => o.label);
    expect(labels(what())[1]).toContain("web/api-1 ·");
    expect(plain(s.root)).toContain("No muted alerts.");
    expect(button(s.root, "<Mute>").props.disabled).toBe(true);
    fire(button(s.root, "<Mute>"), "onClick");
    change(what(), "security|cluster-thing");
    expect(labels(how())).toEqual(["1 hour", "1 day"]);
    change(what(), "crashloop|web/api-1");
    expect(labels(how())).toEqual(["1 hour", "1 day", "Until resolved"]);
    change(how(), "resolved");
    const g = gate();
    h.muteGate = g.p;
    fire(button(s.root, "<Mute>"), "onClick");
    fire(button(s.root, "<Mute>"), "onClick");
    g.open();
    await tick();
    expect(h.muteCalls).toEqual([["mute", { ...obj, duration: "resolved" }]]);
    expect(s.load).toHaveBeenCalled();
    expect(s.flash).toHaveBeenCalledWith("Muted web/api-1", "ok");
    expect(what().props.value).toBe("");
    expect(how().props.value).toBe("1h");
  });

  it("unmutes, and shows the server's refusal", async () => {
    const s = show({ enabled: false, muted: [{ ...sec, by: "ann" }, { ...obj, by: "bo", until: "2026-12-19T00:00:00Z" }] });
    expect(plain(s.root)).toContain("MUTED (2)");
    expect(plain(s.root)).toContain("Until resolved");
    expect(byProp(s.root, "aria-label", "Alert to mute")).toHaveLength(0);
    const unmute = () => fire(walk(s.root, (n) => n.tag === "button" && plain(n).trim() === "Unmute")[0]!, "onClick");
    unmute();
    await tick();
    expect(h.muteCalls).toEqual([["unmute", sec]]);
    expect(s.flash).toHaveBeenCalledWith("Unmuted cluster-thing", "ok");
    h.muteError = new ApiError(403, "forbidden", "no");
    unmute();
    await tick();
    expect(s.flash).toHaveBeenLastCalledWith(expect.stringContaining("no"), "err");
  });
});

describe("delivery log", () => {
  const base = { count: 1, state: "firing" as const, at: "2026-12-07T09:00:00Z", kind: "test" as const, result: "sent" as const };
  it("names the channel, the state and the first item of each delivery", () => {
    const deliveries = [
      { ...base, id: "1", channelName: "Ops", items: ["a", "b", "c"], count: 3, state: "repeat" },
      { ...base, id: "2", channelType: "mattermost", state: "resolved" },
      { ...base, id: "3", channelType: "telegram", items: [] },
      { ...base, id: "4", result: "failed", error: "gone", channelId: "x" },
    ];
    const root = mount(DeliveriesSection, { store: { view: () => ({ deliveries }) } });
    const rows = byProp(root, "data-delivery").map(plain);
    expect(rows[0]).toContain("Ops");
    expect(rows[0]).toContain("(still open)");
    expect(rows[0]).toContain("a and 2 more");
    expect(rows[1]).toContain("Mattermost-compatible");
    expect(rows[1]).toContain("(resolved)");
    expect(rows[2]).toContain("Telegram");
    expect(rows[3]).toContain("—");
    expect(rows[3]).toContain("failed: gone");
    dispose();
    expect(plain(mount(DeliveriesSection, { store: { view: () => ({ deliveries: [] }) } }))).toContain("Nothing sent yet.");
  });
});

describe("sources section", () => {
  const token = { id: "t1", kind: "ingest" as const, name: "prom", prefix: "k9wa_zz", createdBy: "root", createdAt: "2026-12-17T00:00:00Z", lastUsed: "2026-12-18T00:00:00Z" };
  const status = (over: Partial<ReceiverStatus> = {}) => ({ enabled: false, receivedPerMinute: 0, active: 0, resolved: 0, maxActive: 5, ...over }) as ReceiverStatus;
  const show = (publicURL: string | undefined = "https://k9w.example.com/") => {
    const flash = vi.fn();
    const root = mount(SourcesSection, { cluster: "default", store: { canManageBot: () => true, view: () => ({ publicURL }), flash } });
    const nameBox = () => one(root, "aria-label", "Token name");
    return { root, flash, nameBox };
  };

  it("uses the configured address, else the page's own", () => {
    expect(externalAddress(" https://a.example ")).toBe("https://a.example");
    expect(externalAddress(undefined)).toContain("https://ui.example.com");
    vi.stubGlobal("window", undefined);
    expect(externalAddress("")).toBe("");
  });

  it("shows an off receiver without lists, and asks for an address when there is none", async () => {
    h.status = status({ lastError: "bad", lastErrorAt: "2026-12-18T00:00:00Z" });
    vi.stubGlobal("window", undefined);
    const s = show("");
    expect(plain(s.root)).toContain("Loading the receiver status…");
    await tick();
    const txt = plain(s.root);
    expect(txt).toContain("off");
    expect(txt).toContain("none per minute");
    expect(txt).toContain("Set the external address of k9w");
    expect(txt).toContain("Tokens (0 of 10)");
    expect(txt).toContain("bad (");
  });

  it("refreshes the status and reports a failing read", async () => {
    vi.useFakeTimers();
    h.status = new ApiError(500, "500", "no status");
    const s = show();
    await tick();
    expect(plain(s.root)).toContain("no status");
    h.status = status();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(plain(s.root)).not.toContain("no status");
    change(one(s.root, "aria-label", "Configuration for"), "amtool");
    expect(plain(s.root)).toContain("--alertmanager.url=");
    change(one(s.root, "aria-label", "Token kind"), "silence");
    expect(one(s.root, "aria-label", "Token kind").props.value).toBe("silence");
  });

  it("ignores a status that arrives after it is gone", async () => {
    for (const answer of [status(), new ApiError(500, "500", "late")]) {
      h.status = answer;
      const s = show();
      dispose();
      await tick();
      expect(plain(s.root)).not.toContain("late");
      expect(plain(s.root)).toContain("Loading");
    }
  });

  it("creates a token from the name box with Enter, only with a usable name and one at a time", async () => {
    h.status = status();
    const s = show();
    await tick();
    key(s.nameBox(), "Enter");
    type(s.nameBox(), "x".repeat(65));
    key(s.nameBox(), "Enter");
    expect(h.tokenCalls).toEqual([]);
    type(s.nameBox(), "  graf ");
    const g = gate();
    h.tokenGate = g.p;
    key(s.nameBox(), "Enter");
    key(s.nameBox(), "Enter");
    expect(s.nameBox().props.disabled).toBe(true);
    g.open();
    await tick();
    expect(h.tokenCalls).toEqual(["create ingest graf"]);
    expect(plain(s.root)).toContain("Token created");
  });

  it("copies the secret and the configuration with a notice", async () => {
    h.status = status();
    const s = show();
    await tick();
    fire(button(s.root, "<Copy>"), "onClick");
    await tick();
    expect(s.flash).toHaveBeenLastCalledWith("Prometheus configuration copied", "ok");
    type(s.nameBox(), "graf");
    fire(button(s.root, "<Create>"), "onClick");
    await tick();
    const copies = walk(s.root, (n) => n.tag === "button" && plain(n).trim() === "<Copy>");
    fire(copies.at(-1)!, "onClick");
    await tick();
    expect(writeText).toHaveBeenLastCalledWith("k9wa_NEW_SECRET");
    expect(s.flash).toHaveBeenLastCalledWith("Token secret copied", "ok");
  });

  it("rotates and revokes only after a confirmation, and reports refusals", async () => {
    h.status = status({ tokens: [token] });
    const s = show();
    await tick();
    const row = () => one(s.root, "data-token", "t1");
    const confirm = () => fire(walk(s.root, (n) => n.tag === "form")[0]!, "onSubmit");
    const cancel = () => fire(walk(walk(s.root, (n) => n.tag === "form")[0]!, (n) => n.tag === "button" && plain(n).trim() === "<Cancel>")[0]!, "onClick");

    fire(button(row(), "<Rotate>"), "onClick");
    cancel();
    fire(button(row(), "<Revoke>"), "onClick");
    cancel();
    expect(h.tokenCalls).toEqual([]);

    fire(button(row(), "<Rotate>"), "onClick");
    confirm();
    await tick();
    expect(plain(s.root)).toContain("Token rotated");
    expect(plain(s.root)).toContain("old secret has stopped working");
    fire(button(s.root, "<Done>"), "onClick");
    fire(button(row(), "<Revoke>"), "onClick");
    confirm();
    await tick();
    expect(h.tokenCalls).toEqual(["rotate t1", "revoke t1"]);
    expect(s.flash).toHaveBeenLastCalledWith("revoked the token prom", "ok");

    h.tokenError = new ApiError(403, "forbidden", "refused");
    for (const act of ["<Rotate>", "<Revoke>"]) {
      fire(button(row(), act), "onClick");
      confirm();
      await tick();
      expect(s.flash).toHaveBeenLastCalledWith(expect.stringContaining("refused"), "err");
    }
    type(s.nameBox(), "a");
    fire(button(s.root, "<Create>"), "onClick");
    await tick();
    expect(s.flash).toHaveBeenLastCalledWith(expect.stringContaining("refused"), "err");
    fire(button(row(), "<Rotate>"), "onClick");
    const esc = key(s.nameBox(), "Escape") as ReturnType<typeof ev>;
    expect(esc.currentTarget.blur).toHaveBeenCalled();
    fire(walk(s.root, (n) => n.props["data-modal"] !== undefined)[0]!, "onKeyDown", ev({ key: "Escape" }));
    fire(button(row(), "<Revoke>"), "onClick");
    fire(walk(s.root, (n) => n.props["data-modal"] !== undefined)[0]!, "onKeyDown", ev({ key: "Escape" }));
    expect(walk(s.root, (n) => n.tag === "form")).toHaveLength(0);
  });

  it("refuses an eleventh token and ignores a second action while one runs", async () => {
    h.status = status({ tokens: Array.from({ length: 10 }, (_, i) => ({ ...token, id: `t${i}`, lastUsed: undefined })) });
    const s = show();
    await tick();
    expect(plain(s.root)).toContain("at most 10 tokens");
    expect(s.nameBox().props.disabled).toBe(true);
    const confirm = () => fire(walk(s.root, (n) => n.tag === "form")[0]!, "onSubmit");
    const g = gate();
    h.tokenGate = g.p;
    fire(button(one(s.root, "data-token", "t0"), "<Revoke>"), "onClick");
    confirm();
    // the buttons are disabled now; a dialog that is still asked for does nothing
    fire(button(one(s.root, "data-token", "t1"), "<Revoke>"), "onClick");
    confirm();
    fire(button(one(s.root, "data-token", "t1"), "<Rotate>"), "onClick");
    confirm();
    g.open();
    await tick();
    expect(h.tokenCalls).toEqual(["revoke t0"]);
  });

  it("creating while a rotation runs does nothing", async () => {
    h.status = status({ tokens: [token] });
    const s = show();
    await tick();
    type(s.nameBox(), "n");
    const g = gate();
    h.tokenGate = g.p;
    fire(button(one(s.root, "data-token", "t1"), "<Rotate>"), "onClick");
    fire(walk(s.root, (n) => n.tag === "form")[0]!, "onSubmit");
    fire(button(s.root, "<Create>"), "onClick");
    g.open();
    await tick();
    expect(h.tokenCalls).toEqual(["rotate t1"]);
  });
});

describe("overlays and empty states of the smaller parts", () => {
  const esc = (root: Node) => fire(walk(root, (n) => n.props["data-modal"] !== undefined)[0]!, "onKeyDown", ev({ key: "Escape" }));

  it("closes the namespace list on a press outside it", () => {
    const listeners: Record<string, (e: unknown) => void> = {};
    vi.stubGlobal("window", { addEventListener: (t: string, f: (e: unknown) => void) => (listeners[t] = f), removeEventListener: vi.fn() });
    const root = mount(NsMultiSelect, { id: "ns", label: "N", placeholder: "all", selected: [], options: ["a"], onChange: vi.fn() });
    const btn = one(root, "id", "ns");
    Object.assign(btn, { contains: () => false });
    fire(btn, "onClick");
    Object.assign(walk(root, (n) => n.props["data-popup"] !== undefined)[0]!, { contains: () => false, isConnected: false });
    listeners.mousedown!({ target: {} });
    expect(byProp(root, "role", "listbox")).toHaveLength(0);
  });

  it("changes only the edited matcher row", () => {
    const onChange = vi.fn();
    const root = mount(MatchersEditor, { label: "M", value: [{ name: "a", op: "=", value: "1" }, { name: "b", op: "=", value: "2" }], onChange, addLabel: "<More>" });
    type(one(root, "aria-label", "M: value 2"), "3");
    expect(onChange).toHaveBeenCalledWith([{ name: "a", op: "=", value: "1" }, { name: "b", op: "=", value: "3" }]);
    expect(button(root, "<More>")).toBeTruthy();
  });

  it("closes the silence dialog and the token dialog with Escape", async () => {
    const onClose = vi.fn();
    const d = mount(SilenceDialog, { cluster: "default", flash: vi.fn(), onClose, onCreated: vi.fn() });
    esc(d);
    expect(onClose).toHaveBeenCalled();
    dispose();
    h.status = { enabled: true, tokens: [] } as unknown as ReceiverStatus;
    const root = mount(SourcesSection, { cluster: "default", store: { canManageBot: () => true, view: () => ({ publicURL: "https://k.example.com" }), flash: vi.fn() } });
    await tick();
    const name = one(root, "aria-label", "Token name");
    type(name, "g");
    key(name, "a");
    fire(button(root, "<Create>"), "onClick");
    await tick();
    expect(plain(root)).toContain("k9wa_NEW_SECRET");
    esc(root);
    expect(plain(root)).not.toContain("k9wa_NEW_SECRET");
  });

  it("reads nothing for someone who is not a super-admin", async () => {
    const root = mount(SourcesSection, { cluster: "default", store: { canManageBot: () => false, view: () => null, flash: vi.fn() } });
    await tick();
    expect(h.statusReads).toBe(0);
    expect(plain(root)).toContain("Only members of k9w:super-admin");
  });

  it("shows no muted alerts before the settings are read", () => {
    const root = mount(MutedSection, { cluster: "default", store: { view: () => null, flash: vi.fn(), load: vi.fn() } });
    expect(plain(root)).toContain("MUTED (0)");
    expect(plain(root)).toContain("No muted alerts.");
  });
});
