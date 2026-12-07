import { describe, expect, it } from "vitest";
import { inline, parseBlocks, splitQuestion } from "./render";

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
    // no element for tags, images or html; the model's text stays strings
    const json = JSON.stringify(b);
    expect(json).not.toMatch(/"t":"(a|img|html|link)"/);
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

  describe("fences inside lists", () => {
    const code = (lang: string, text: string) => ({ t: "code", lang, text });
    const txt = (s: string) => [{ t: "text", s }];

    it("nests fences, with and without a language, under their list item", () => {
      const src = [
        "- Spec của container `main` chạy:",
        "  ```sh",
        "  sh -c 'echo \"run started $(date +%s)\"; sleep 3; exit 1'",
        "  ```",
        "- Log:",
        "  ```",
        "  run started 1796024190",
        "  ```",
      ].join("\n");
      expect(parseBlocks(src)).toEqual([
        {
          t: "ul",
          items: [[{ t: "text", s: "Spec của container " }, { t: "code", s: "main" }, { t: "text", s: " chạy:" }], txt("Log:")],
          subs: [[code("sh", "sh -c 'echo \"run started $(date +%s)\"; sleep 3; exit 1'")], [code("", "run started 1796024190")]],
        },
      ]);
      expect(JSON.stringify(parseBlocks(src))).not.toContain("```");
    });

    it("~~~ fences work, the other marker does not close them, and the indent is stripped", () => {
      const b = parseBlocks("1. run\n   ~~~yaml\n   a: 1\n   ```\n     b: 2\n   ~~~\n2. next");
      expect(b).toEqual([
        { t: "ol", start: 1, items: [txt("run"), txt("next")], subs: [[code("yaml", "a: 1\n```\n  b: 2")], []] },
      ]);
    });

    it("a blank line before an indented fence, and text after it, stay in the item", () => {
      const b = parseBlocks("- Log:\n\n  ```\n  x\n  ```\n  that was it\n- b");
      expect(b).toEqual([{ t: "ul", items: [txt("Log:"), txt("b")], subs: [[code("", "x"), { t: "p", inl: txt("that was it") }], []] }]);
    });

    it("an unclosed fence in a list item runs to the end (streaming)", () => {
      expect(parseBlocks("- Log:\n  ```\n  run sta")).toEqual([{ t: "ul", items: [txt("Log:")], subs: [[code("", "run sta")]] }]);
    });

    it("lists without fences have no subs", () => {
      expect(parseBlocks("- a\n- b")[0]).not.toHaveProperty("subs");
    });

    it("a top-level ~~~ fence is a code block too", () => {
      expect(parseBlocks("~~~\nls\n~~~\nok")).toEqual([code("", "ls"), { t: "p", inl: txt("ok") }]);
    });
  });

  describe("a question at the end", () => {
    it("takes the last paragraph when it ends with ?", () => {
      const b = parseBlocks("The pod crashes.\n\nWant me to restart the deployment?");
      const { rest, ask } = splitQuestion(b);
      expect(rest).toHaveLength(1);
      expect(ask).toEqual([{ t: "text", s: "Want me to restart the deployment?" }]);
    });

    it("also with trailing markup, and a full-width mark", () => {
      expect(splitQuestion(parseBlocks("**Restart it?**")).ask).not.toBeNull();
      expect(splitQuestion(parseBlocks("Bạn muốn tiếp tục không？")).ask).not.toBeNull();
      expect(splitQuestion(parseBlocks("(should I look at the logs?)")).ask).not.toBeNull();
    });

    it("is not a question when the answer does not end with one", () => {
      expect(splitQuestion(parseBlocks("Why? Because the image is missing.")).ask).toBeNull();
      expect(splitQuestion(parseBlocks("Is it ok?\n\nYes.")).ask).toBeNull();
      expect(splitQuestion(parseBlocks("Done.\n\n```\nwhat?\n```")).ask).toBeNull();
      expect(splitQuestion(parseBlocks("- really?")).ask).toBeNull();
      expect(splitQuestion([]).ask).toBeNull();
    });
  });
});

describe("render remaining edge cases", () => {
  it("handles escaped delimiters in bold, unclosed backticks in table cells, partial table delimiters, and tight list termination", () => {
    expect(inline("**bold \\* still bold**")).toEqual([{ t: "b", s: "bold \\* still bold" }]);

    const tbl = parseBlocks("| A | B |\n| - | - |\n| `unclosed | ok |");
    expect(tbl[0]).toMatchObject({ t: "table" });

    const streaming = parseBlocks("| A | B |\n| -");
    expect(streaming[0]).toMatchObject({ t: "table", partial: true });

    const listThenPara = parseBlocks("- item\nnot indented");
    expect(listThenPara).toEqual([
      { t: "ul", items: [[{ t: "text", s: "item" }]] },
      { t: "p", inl: [{ t: "text", s: "not indented" }] },
    ]);

    // inline code/underline before newline, underscore followed by word char, tab-indented fence, streaming table delim, empty task item, trailing blank line in list
    expect(inline("*a `x`\nb*")).toEqual([{ t: "text", s: "*a " }, { t: "code", s: "x" }, { t: "text", s: "\nb*" }]);
    expect(inline("_foo_bar_")).toEqual([{ t: "i", c: [{ t: "text", s: "foo_bar" }] }]);
    expect(inline("`c`\nnext")).toEqual([{ t: "code", s: "c" }, { t: "text", s: "\nnext" }]);
    expect(inline("<u>u</u>\nnext")).toEqual([{ t: "u", c: [{ t: "text", s: "u" }] }, { t: "text", s: "\nnext" }]);
    expect(parseBlocks("  ```\n\tx\n  ```")).toEqual([{ t: "code", lang: "", text: "x" }]);
    expect(parseBlocks("| A | B |\n|---")[0]).toMatchObject({ t: "table", partial: true, rows: [] });
    expect(parseBlocks("| A | B |\n| :")[0]).toMatchObject({ t: "table", partial: true, rows: [] });
    expect(parseBlocks("- [ ]\n\n")).toEqual([{ t: "ul", items: [[]], checks: [false] }]);
    // unclosed backtick inside emphasis + nesting depth limit (>= 4)
    expect(inline("*a `unclosed*")).toEqual([{ t: "i", c: [{ t: "text", s: "a `unclosed" }] }]);
    expect(inline("**~~*<u>__deep__</u>*~~**")).toEqual([
      { t: "strong", c: [{ t: "del", c: [{ t: "i", c: [{ t: "u", c: [{ t: "text", s: "__deep__" }] }] }] }] },
    ]);
  });
});
