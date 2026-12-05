import { describe, expect, it } from "vitest";
import { addQuote, capQuotes, chipText, cleanQuote, formatQuotes, MAX_QUOTE_CHARS, MAX_QUOTES, pickSelection, splitCite, truncate } from "./cite";
import { ctxLabel, ctxPercent, ctxTitle, ctxWarn } from "./context";

describe("cleanQuote", () => {
  it("drops control characters, trailing blanks and long blank runs", () => {
    expect(cleanQuote("  a \u0007b  \r\n\r\n\r\n\r\nc\t \n")).toBe("a b\n\nc");
    expect(cleanQuote("   \n ")).toBe("");
  });
});

describe("truncate", () => {
  it("cuts by code point and marks the cut", () => {
    expect(truncate("abcdef", 4)).toBe("abc…");
    expect(truncate("abc", 4)).toBe("abc");
    expect(truncate("😀😀😀😀", 3)).toBe("😀😀…");
  });
});

describe("addQuote", () => {
  it("adds, dedupes, ignores empty and stops at the cap", () => {
    let l: string[] = [];
    let r = addQuote(l, "one");
    expect(r).toMatchObject({ added: true, list: ["one"] });
    r = addQuote(r.list, " one ");
    expect(r.added).toBe(false);
    expect(addQuote(r.list, "   ").added).toBe(false);
    l = r.list;
    for (const t of ["two", "three"]) l = addQuote(l, t).list;
    expect(l).toHaveLength(MAX_QUOTES);
    const full = addQuote(l, "four");
    expect(full).toMatchObject({ added: false, full: true });
    expect(full.list).toEqual(["one", "two", "three"]);
  });
});

describe("chipText", () => {
  it("is one line of at most 60 characters", () => {
    expect(chipText("a\n  b")).toBe("a b");
    const t = chipText("x".repeat(100));
    expect([...t]).toHaveLength(60);
    expect(t.endsWith("…")).toBe(true);
  });
});

describe("formatQuotes", () => {
  it("returns the question alone without quotes", () => {
    expect(formatQuotes([], "why?")).toBe("why?");
  });
  it("prefixes every line with > and puts a blank line before the question", () => {
    expect(formatQuotes(["line one\nline two"], "why?")).toBe("> line one\n> line two\n\nwhy?");
  });
  it("keeps blank lines inside a quote quoted", () => {
    expect(formatQuotes(["a\n\nb"], "q")).toBe("> a\n>\n> b\n\nq");
  });
  it("separates several quotes", () => {
    expect(formatQuotes(["a", "b"], "q")).toBe("> a\n\n> b\n\nq");
  });
  it("caps the total", () => {
    const out = capQuotes(["x".repeat(5000)]);
    expect([...out[0]!]).toHaveLength(MAX_QUOTE_CHARS);
    const three = capQuotes(["a".repeat(3000), "b".repeat(3000), "c"]);
    expect(three.reduce((n, q) => n + [...q].length, 0)).toBeLessThanOrEqual(MAX_QUOTE_CHARS);
    expect(three[2]).toBe("c");
    expect(capQuotes(["1", "2", "3", "4"])).toHaveLength(MAX_QUOTES);
  });
});

describe("splitCite", () => {
  it("splits what formatQuotes made", () => {
    const text = formatQuotes(["a\n\nb", "c"], "why?\nreally");
    expect(splitCite(text)).toEqual({ quote: "a\n\nb\n\nc", rest: "why?\nreally" });
  });
  it("leaves plain messages and quote-only messages whole", () => {
    expect(splitCite("hello")).toEqual({ quote: "", rest: "hello" });
    expect(splitCite("> only")).toEqual({ quote: "", rest: "> only" });
  });
});

describe("pickSelection", () => {
  const node = (inside: boolean) => ({ contains: () => inside }) as unknown as Element;
  const sel = (text: string, collapsed = false) =>
    ({
      rangeCount: 1,
      isCollapsed: collapsed,
      anchorNode: {},
      focusNode: {},
      toString: () => text,
      getRangeAt: () => ({ getClientRects: () => [{ right: 10, bottom: 20 }], getBoundingClientRect: () => ({ right: 1, bottom: 2 }) }),
    }) as unknown as Selection;
  it("gives the text and the end of the selection when it is inside the root", () => {
    expect(pickSelection(node(true), sel("  hi  "))).toEqual({ text: "hi", x: 10, y: 20 });
  });
  it("is null outside the root, collapsed or blank", () => {
    expect(pickSelection(node(false), sel("hi"))).toBeNull();
    expect(pickSelection(node(true), sel("hi", true))).toBeNull();
    expect(pickSelection(node(true), sel("   "))).toBeNull();
    expect(pickSelection(null, sel("hi"))).toBeNull();
  });
});

describe("context meter", () => {
  it("is a rounded percent, capped at 100", () => {
    expect(ctxPercent({ used: 23000, max: 100000 })).toBe(23);
    expect(ctxPercent({ used: 300000, max: 100000 })).toBe(100);
    expect(ctxPercent(undefined)).toBeNull();
    expect(ctxPercent({ used: 1, max: 0 })).toBeNull();
  });
  it("warns above 75%", () => {
    expect(ctxLabel({ used: 23, max: 100 })).toBe("context 23% · 23 / 100");
    expect(ctxWarn({ used: 75, max: 100 })).toBe(false);
    expect(ctxWarn({ used: 76, max: 100 })).toBe(true);
    expect(ctxLabel(null)).toBe("");
    expect(ctxTitle({ used: 1500, max: 8000 })).toContain("1,500 of 8,000");
  });
});

describe("pickSelection fallbacks", () => {
  it("uses default getSelection when omitted and falls back to getBoundingClientRect when rects are empty", () => {
    const node = {};
    const root = { contains: (n: unknown) => n === node } as unknown as Element;
    expect(pickSelection(root)).toBeNull();

    const sel = {
      rangeCount: 1,
      isCollapsed: false,
      anchorNode: node,
      focusNode: node,
      toString: () => "› quoted line",
      getRangeAt: () => ({
        getClientRects: () => [],
        getBoundingClientRect: () => ({ right: 42, bottom: 84 }),
      }),
    } as unknown as Selection;
    expect(pickSelection(root, sel)).toEqual({ text: "quoted line", x: 42, y: 84 });
  });
});
