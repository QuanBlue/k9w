import { describe, expect, it } from "vitest";
import { inline, parseBlocks } from "./render";

describe("answer renderer", () => {
  it("makes paragraphs, keeping line breaks inside one", () => {
    expect(parseBlocks("one\ntwo\n\nthree")).toEqual([
      { t: "p", inl: [{ t: "text", s: "one\ntwo" }] },
      { t: "p", inl: [{ t: "text", s: "three" }] },
    ]);
  });

  it("reads fenced code blocks and keeps their text exactly", () => {
    const b = parseBlocks("before\n```yaml\na: 1\n\n  b: <x>\n```\nafter");
    expect(b).toEqual([
      { t: "p", inl: [{ t: "text", s: "before" }] },
      { t: "code", lang: "yaml", text: "a: 1\n\n  b: <x>" },
      { t: "p", inl: [{ t: "text", s: "after" }] },
    ]);
  });

  it("a fence that is not closed yet runs to the end (the answer is still streaming)", () => {
    expect(parseBlocks("```\nkubectl get pods")).toEqual([{ t: "code", lang: "", text: "kubectl get pods" }]);
  });

  it("reads - lists and 1. lists", () => {
    expect(parseBlocks("- a\n- b `c`\n\n1. x\n2. y")).toEqual([
      {
        t: "ul",
        items: [[{ t: "text", s: "a" }], [{ t: "text", s: "b " }, { t: "code", s: "c" }]],
      },
      { t: "ol", start: 1, items: [[{ t: "text", s: "x" }], [{ t: "text", s: "y" }]] },
    ]);
    expect(parseBlocks("3. three\n4. four")[0]).toMatchObject({ t: "ol", start: 3 });
  });

  it("indented lines continue a list item", () => {
    expect(parseBlocks("- a\n  more\n- b")).toEqual([{ t: "ul", items: [[{ t: "text", s: "a\nmore" }], [{ t: "text", s: "b" }]] }]);
  });

  it("inline code, and a lone backtick stays a backtick", () => {
    expect(inline("run `kubectl get` now")).toEqual([
      { t: "text", s: "run " },
      { t: "code", s: "kubectl get" },
      { t: "text", s: " now" },
    ]);
    expect(inline("a ` b")).toEqual([{ t: "text", s: "a ` b" }]);
    expect(inline("``")).toEqual([{ t: "text", s: "``" }]);
  });

  it("HTML stays text: no tags are produced, only strings", () => {
    const src = '<script>alert(1)</script> <img src=x onerror=alert(1)> `<b>`';
    const b = parseBlocks(src);
    expect(b).toEqual([
      {
        t: "p",
        inl: [
          { t: "text", s: '<script>alert(1)</script> <img src=x onerror=alert(1)> ' },
          { t: "code", s: "<b>" },
        ],
      },
    ]);
    // the tree only knows four block types and two inline types
    const json = JSON.stringify(b);
    expect(json).not.toMatch(/"t":"(a|img|html|link)"/);
  });

  it("markdown links, images, headings and emphasis are not interpreted", () => {
    const src = "# Title\n_it_ [x](http://evil.test/a) ![i](http://evil.test/p.png)";
    const b = parseBlocks(src);
    expect(b).toEqual([{ t: "p", inl: [{ t: "text", s: src }] }]);
  });

  it("**bold** becomes a bold span of plain text; odd markers stay as typed", () => {
    expect(inline("a **big <b>x</b>** deal")).toEqual([
      { t: "text", s: "a " },
      { t: "b", s: "big <b>x</b>" },
      { t: "text", s: " deal" },
    ]);
    expect(inline("**one** and **two**")).toEqual([
      { t: "b", s: "one" },
      { t: "text", s: " and " },
      { t: "b", s: "two" },
    ]);
    for (const s of ["2 ** 3", "**open", "** x **", "****", "**a\nb**", "**`c`**"]) {
      expect(inline(s).some((x) => x.t === "b")).toBe(false);
    }
  });

  it("a URL is plain text, not a link", () => {
    const b = parseBlocks("see https://example.com/x?token=abc for more");
    expect(b).toEqual([{ t: "p", inl: [{ t: "text", s: "see https://example.com/x?token=abc for more" }] }]);
  });

  it("handles CRLF and empty input", () => {
    expect(parseBlocks("a\r\nb")).toEqual([{ t: "p", inl: [{ t: "text", s: "a\nb" }] }]);
    expect(parseBlocks("")).toEqual([]);
  });
});
