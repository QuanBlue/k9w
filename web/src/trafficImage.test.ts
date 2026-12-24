// The traffic map drawn on a canvas, shape by shape, over a fake document.
import { afterEach, describe, expect, it, vi } from "vitest";
import { imageScale, trafficPng } from "./trafficImage";

class FakeElement {
  constructor(public tagName: string, public attrs: Record<string, string> = {}, public style: Record<string, string> = {}, public children: FakeElement[] = [], public childNodes: unknown[] = [], public textContent = "") {}
  getAttribute(n: string) {
    return this.attrs[n] ?? null;
  }
  matches(sel: string) {
    return sel.split(", ").some((s) => (s.startsWith(".") ? (this.attrs.class ?? "").includes(s.slice(1)) : this.tagName === s));
  }
}
const el = (tag: string, attrs: Record<string, string> = {}, style: Record<string, string> = {}, children: FakeElement[] = []) => new FakeElement(tag, attrs, style, children);

const STYLE = { display: "inline", opacity: "1", fill: "none", stroke: "none", strokeWidth: "", strokeDasharray: "none", rx: "", dominantBaseline: "auto", textAnchor: "start", fontWeight: "400", fontSize: "12px", fontFamily: "mono", letterSpacing: "normal" };

function setup(o: { context?: boolean; blob?: boolean; letterSpacing?: boolean; marker?: boolean } = {}) {
  const log: string[] = [];
  const texts: { text: string; x: number; y: number }[] = [];
  const state: Record<string, unknown> = o.letterSpacing === false ? {} : { letterSpacing: "0px" };
  const c = new Proxy(state, {
    get(t, p: string) {
      if (p in t) return t[p];
      if (p === "measureText") return () => ({ width: 10 });
      if (p === "fillText") return (text: string, x: number, y: number) => void texts.push({ text, x, y });
      return (...a: unknown[]) => void log.push(`${p}(${a.map((v) => (typeof v === "number" ? Math.round(v * 100) / 100 : Array.isArray(v) ? v.join(" ") : typeof v)).join(",")})`);
    },
    set(t, p: string, v) {
      t[p] = v;
      log.push(`${p}=${v}`);
      return true;
    },
    has: (t, p) => p in t,
  });
  const canvas = {
    width: 0,
    height: 0,
    getContext: () => (o.context === false ? null : c),
    toBlob: (cb: (b: Blob | null) => void, type: string) => cb(o.blob === false ? null : new Blob(["png"], { type })),
  };
  vi.stubGlobal("Element", FakeElement);
  vi.stubGlobal("Path2D", class {
    constructor(public d?: string) {
      log.push(`path(${d ?? ""})`);
    }
    arc(...a: number[]) {
      log.push(`arc(${a.join()})`);
    }
    roundRect(...a: number[]) {
      log.push(`roundRect(${a.join()})`);
    }
  });
  vi.stubGlobal("document", {
    createElement: () => canvas,
    getElementById: (id: string) => (o.marker === false || id !== "tip" ? null : { firstElementChild: el("path", {}, { fill: "red" }) }),
  });
  vi.stubGlobal("getComputedStyle", (e: FakeElement) => ({ backgroundColor: "black", color: "white", ...STYLE, ...e.style }));
  return { log, texts, canvas };
}

const svgOf = (children: FakeElement[]) => Object.assign(el("svg", {}, {}, children), { parentElement: el("div") }) as unknown as SVGSVGElement;
const bounds = { x: 0, y: 0, width: 100, height: 50 };

afterEach(() => void vi.unstubAllGlobals());

describe("imageScale", () => {
  it("doubles small maps and shrinks large ones under the canvas limits", () => {
    expect(imageScale(100, 100)).toBe(2);
    expect(imageScale(10000, 100)).toBeCloseTo(0.8192);
    expect(imageScale(100, 10000)).toBeCloseTo(0.8192);
    expect(imageScale(8000, 8000)).toBeCloseTo(Math.sqrt(40_000_000 / 64_000_000));
  });
});

describe("trafficPng", () => {
  it("sizes the canvas, writes the title and note, and draws the shapes of the map", async () => {
    const t = setup();
    const line = el("path", { d: "M 0 0 C 1 1 5 5 9 5", "marker-end": "url(#tip)" }, { stroke: "blue", strokeWidth: "2px", strokeDasharray: "4px, 2px" });
    const svg = svgOf([
      el("defs"),
      el("title"),
      el("path", { class: "tm-edge-hit" }),
      el("g", { class: "tm-zone-btn" }),
      el("g", {}, { display: "none" }, [el("rect")]),
      el("g", {}, { opacity: "0.5" }, [el("rect", { x: "1", y: "2", width: "3", height: "4" }, { fill: "green", rx: "5px" }), el("circle", { cx: "7", cy: "8", r: "9" }, { fill: "yellow", stroke: "black" })]),
      el("rect", {}, { fill: "green" }),
      line,
      el("path", {}, {}),
    ]);
    const blob = await trafficPng(svg, bounds, "Title", "Note");
    expect(blob.type).toBe("image/png");
    expect([t.canvas.width, t.canvas.height]).toEqual([1344, 224]);
    expect(t.texts.slice(0, 2)).toEqual([{ text: "Title", x: 16, y: 18 }, { text: "Note", x: 16, y: 36 }]);
    expect(t.log).toContain("roundRect(1,2,3,4,5)");
    expect(t.log).toContain("arc(7,8,9,0,7)");
    expect(t.log).toContain("roundRect(0,0,0,0,0)");
    expect(t.log).toContain("globalAlpha=0.5");
    expect(t.log).toContain("lineWidth=2");
    expect(t.log).toContain("setLineDash(4 2)");
    expect(t.log).toContain("lineWidth=1");
    // The arrow head sits at the end of the line, turned along it.
    expect(t.log).toContain("translate(9,5)");
    expect(t.log).toContain("rotate(0)");
    expect(t.log).toContain("path(M -8 -2.8 L 1 0 L -8 2.8 Z)");
  });

  it("draws no arrow head without a marker shape or with too few coordinates", async () => {
    for (const marker of [true, false]) {
      const t = setup({ marker });
      await trafficPng(svgOf([el("path", { d: "M 1 1", "marker-end": "url(#tip)" }), el("path", { d: "M 0 0 1 1", "marker-end": "none" }), el("path", { "marker-end": "url(#tip)" })]), bounds, "t", "n");
      expect(t.log.some((l) => l.startsWith("rotate"))).toBe(false);
    }
  });

  it("writes text with its spans, anchors and letter spacing", async () => {
    const t = setup();
    const span = new FakeElement("tspan", { dx: "8" }, { letterSpacing: "1px", fill: "red" }, [], [], " 3 ");
    const text = el("text", { x: "10", y: "20" }, { dominantBaseline: "central", textAnchor: "middle" });
    text.childNodes = [{ textContent: "ns" }, span, { textContent: "  " }, { textContent: null }];
    await trafficPng(svgOf([text]), bounds, "t", "n");
    expect(t.texts.slice(2)).toEqual([{ text: "ns", x: 10, y: 20 }, { text: "3", x: 28, y: 20 }]);
    expect(t.log).toContain("textAlign=center");
    expect(t.log).toContain("letterSpacing=1px");
    expect(t.log).toContain("letterSpacing=0px");

    const plain = setup({ letterSpacing: false });
    const other = el("text", { x: "1", y: "2" }, { dominantBaseline: "middle" });
    other.childNodes = [{ textContent: "a" }];
    const low = el("text", { x: "3", y: "4" });
    low.childNodes = [{ textContent: "b" }];
    await trafficPng(svgOf([other, low]), bounds, "t", "n");
    expect(plain.log).toContain("textBaseline=alphabetic");
    expect(plain.log.some((l) => l.startsWith("letterSpacing"))).toBe(false);
  });

  it("fails when the browser cannot draw or encode", async () => {
    setup({ context: false });
    await expect(trafficPng(svgOf([]), bounds, "t", "n")).rejects.toThrow("cannot draw");
    setup({ blob: false });
    await expect(trafficPng(svgOf([]), bounds, "t", "n")).rejects.toThrow("could not be made");
  });
});
