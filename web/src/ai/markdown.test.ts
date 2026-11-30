import { describe, expect, it } from "vitest";
import { highlight } from "./highlight";
import { inline, parseBlocks, plain, splitRow, type Block, type Inline } from "./render";

const txt = (s: string): Inline[] => [{ t: "text", s }];
type Table = Extract<Block, { t: "table" }>;
const table = (src: string): Table => {
  const b = parseBlocks(src);
  expect(b).toHaveLength(1);
  expect(b[0]!.t).toBe("table");
  return b[0] as Table;
};
const cells = (r: { inl: Inline[] }[]) => r.map((c) => plain(c.inl));

describe("tables", () => {
  const src = "| Pod | CPU | RAM |\n|---|:---:|--:|\n| web-0 | 120m | 256Mi |\n| db-0 | 40m | 1Gi |";

  it("reads a header, alignment from the delimiter row, and body rows", () => {
    const t = table(src);
    expect(cells(t.head)).toEqual(["Pod", "CPU", "RAM"]);
    expect(t.align).toEqual([null, "c", "r"]);
    expect(t.rows.map(cells)).toEqual([
      ["web-0", "120m", "256Mi"],
      ["db-0", "40m", "1Gi"],
    ]);
    expect(t.partial).toBeUndefined();
  });

  it("works without outer pipes and with left alignment", () => {
    const t = table("a | b\n:--- | ---\n1 | x");
    expect(t.align).toEqual(["l", null]);
    expect(cells(t.head)).toEqual(["a", "b"]);
    expect(t.rows.map(cells)).toEqual([["1", "x"]]);
  });

  it("a column of numbers with no colon is right-aligned; mixed text is not", () => {
    const t = table("| n | s |\n|---|---|\n| 1 | a |\n| 22% | 3 |\n| 4.5 | b |");
    expect(t.align).toEqual(["r", null]);
  });

  it("escaped pipes and pipes in code spans do not split cells", () => {
    expect(splitRow("| a \\| b | `x | y` | c |")).toEqual(["a | b", "`x | y`", "c"]);
    const t = table("| cmd | note |\n|---|---|\n| `a | b` | x \\| y |");
    expect(t.rows[0]![0]!.inl).toEqual([{ t: "code", s: "a | b" }]);
    expect(plain(t.rows[0]![1]!.inl)).toBe("x | y");
  });

  it("pads ragged rows and drops extra cells", () => {
    const t = table("| a | b | c |\n|---|---|---|\n| 1 |\n| 1 | 2 | 3 | 4 |");
    expect(t.rows.map(cells)).toEqual([
      ["1", "", ""],
      ["1", "2", "3"],
    ]);
  });

  it("cells carry inline formatting", () => {
    const t = table("| a | b |\n|---|---|\n| **bold** `code` | [docs](https://k8s.io) |");
    expect(t.rows[0]![0]!.inl).toEqual([{ t: "b", s: "bold" }, { t: "text", s: " " }, { t: "code", s: "code" }]);
    expect(t.rows[0]![1]!.inl[0]).toMatchObject({ t: "link", url: "https://k8s.io" });
  });

  it("a status word cell gets a tone, prose and the header do not", () => {
    const t = table("| Ready | note |\n|---|---|\n| Running | is Running ok |\n| CrashLoopBackOff | x |\n| Pending | y |");
    expect(t.rows.map((r) => r[0]!.tone)).toEqual(["ok", "err", "warn"]);
    expect(t.rows[0]![1]!.tone).toBeUndefined();
    expect(t.head[0]!.tone).toBeUndefined();
  });

  it("ends at a blank line; text around it stays paragraphs", () => {
    const b = parseBlocks("before\n" + src + "\n\nafter");
    expect(b.map((x) => x.t)).toEqual(["p", "table", "p"]);
  });

  it("streaming: a header alone, a half delimiter row, and a delimiter without rows", () => {
    const h = table("| Pod | CPU |");
    expect(h.partial).toBe(true);
    expect(h.rows).toEqual([]);
    expect(cells(h.head)).toEqual(["Pod", "CPU"]);
    expect(table("| Pod | CPU |\n").partial).toBe(true);
    expect(table("| Pod | CPU | RAM |\n|---|--").partial).toBe(true);
    const d = table("| Pod | CPU |\n|---|---|");
    expect(d.partial).toBeUndefined();
    expect(d.rows).toEqual([]);
    expect(table(src + "\n| web-1 |").rows).toHaveLength(3);
  });

  it("not a table: no delimiter row, a count mismatch, or a lone pipe line in the middle of text", () => {
    expect(parseBlocks("a | b\nc | d")[0]!.t).toBe("p");
    expect(parseBlocks("| a | b |\n|---|\n| 1 | 2 |")[0]!.t).toBe("p");
    expect(parseBlocks("x\n| a |")[0]!.t).toBe("p");
  });

  it("simple tables work inside list items", () => {
    const b = parseBlocks("- Pods:\n  | a | b |\n  |---|---|\n  | 1 | 2 |\n- next");
    const ul = b[0] as Extract<Block, { t: "ul" }>;
    expect(ul.items).toHaveLength(2);
    expect(ul.subs![0]![0]!.t).toBe("table");
    expect(ul.subs![1]).toEqual([]);
  });
});

describe("headings, rules, quotes", () => {
  it("# to #### are headings, deeper levels clamp to 4, no space is no heading", () => {
    const lv = (s: string) => (parseBlocks(s)[0] as { level?: number }).level;
    expect([lv("# a"), lv("## a"), lv("### a"), lv("#### a"), lv("###### a")]).toEqual([1, 2, 3, 4, 4]);
    expect(parseBlocks("#nospace")[0]!.t).toBe("p");
    expect(parseBlocks("## Tên **pod** ##")[0]).toEqual({ t: "h", level: 2, inl: [{ t: "text", s: "Tên " }, { t: "b", s: "pod" }] });
  });

  it("a heading interrupts a paragraph", () => {
    expect(parseBlocks("text\n## h\nmore").map((b) => b.t)).toEqual(["p", "h", "p"]);
  });

  it("--- *** ___ are rules; - - - too; a dash list is not", () => {
    for (const s of ["---", "***", "___", "- - -", "-----"]) expect(parseBlocks(s)).toEqual([{ t: "hr" }]);
    expect(parseBlocks("- a")[0]!.t).toBe("ul");
  });

  it("> makes a quote of blocks, joining its lines", () => {
    expect(parseBlocks("> **Note** one\n> two\n\nafter")).toEqual([
      { t: "quote", blocks: [{ t: "p", inl: [{ t: "b", s: "Note" }, { t: "text", s: " one\ntwo" }] }] },
      { t: "p", inl: txt("after") },
    ]);
    const q = parseBlocks("> - a\n> - b")[0] as Extract<Block, { t: "quote" }>;
    expect(q.blocks[0]!.t).toBe("ul");
  });
});

describe("emphasis", () => {
  it("*italic* and _italic_, but not snake_case or spaced stars", () => {
    expect(inline("a *b* c")).toEqual([{ t: "text", s: "a " }, { t: "i", c: txt("b") }, { t: "text", s: " c" }]);
    expect(inline("_x_")).toEqual([{ t: "i", c: txt("x") }]);
    for (const s of ["my_pod_name", "2 * 3 * 4", "a_b_", "*open", "_open"]) expect(inline(s)).toEqual(txt(s));
  });

  it("***both***, **bold with *italic* inside**, __bold__", () => {
    expect(inline("***x***")).toEqual([{ t: "i", c: [{ t: "b", s: "x" }] }]);
    expect(inline("**a *b* c**")).toEqual([{ t: "strong", c: [{ t: "text", s: "a " }, { t: "i", c: txt("b") }, { t: "text", s: " c" }] }]);
    expect(inline("__x__")).toEqual([{ t: "b", s: "x" }]);
    expect(inline("**`c`**")).toEqual([{ t: "strong", c: [{ t: "code", s: "c" }] }]);
  });

  it("~~strike~~", () => {
    expect(inline("~~old~~ new")).toEqual([{ t: "del", c: txt("old") }, { t: "text", s: " new" }]);
    expect(inline("~/a ~/b")).toEqual(txt("~/a ~/b"));
  });

  it("underline is only the literal <u>...</u>; every other tag stays text", () => {
    expect(inline("a <u>b</u> c")).toEqual([{ t: "text", s: "a " }, { t: "u", c: txt("b") }, { t: "text", s: " c" }]);
    expect(inline("<u>open")).toEqual(txt("<u>open"));
    expect(inline("<U>x</U> <u onclick=1>x</u> <b>x</b>")).toEqual(txt("<U>x</U> <u onclick=1>x</u> <b>x</b>"));
  });

  it("markers inside code spans are code, and a backslash escapes a marker", () => {
    expect(inline("`*a*` and \\*b\\*")).toEqual([{ t: "code", s: "*a*" }, { t: "text", s: " and *b*" }]);
  });

  it("only http(s) links; images, javascript: and other schemes stay text", () => {
    expect(inline("[k8s](https://k8s.io/x)")).toEqual([{ t: "link", c: txt("k8s"), url: "https://k8s.io/x" }]);
    for (const s of ["![i](http://x.test/p.png)", "[a](javascript:alert(1))", "[a](ftp://x)", "[a](/rel)", "[a]( http://x)"]) {
      expect(JSON.stringify(inline(s))).not.toContain('"link"');
    }
  });
});

describe("lists", () => {
  it("task items carry their state", () => {
    expect(parseBlocks("- [ ] one\n- [x] two\n- plain")).toEqual([
      { t: "ul", items: [txt("one"), txt("two"), txt("plain")], checks: [false, true, null] },
    ]);
  });

  it("nested lists, and * and + bullets", () => {
    const b = parseBlocks("* a\n  * b\n    1. c\n* d");
    const ul = b[0] as Extract<Block, { t: "ul" }>;
    expect(ul.items).toEqual([txt("a"), txt("d")]);
    const inner = ul.subs![0]![0] as Extract<Block, { t: "ul" }>;
    expect(inner.t).toBe("ul");
    expect(inner.items).toEqual([txt("b")]);
    expect(inner.subs![0]![0]!.t).toBe("ol");
  });

  it("a blank line between items keeps one list", () => {
    expect(parseBlocks("1. a\n\n2. b")).toEqual([{ t: "ol", start: 1, items: [txt("a"), txt("b")] }]);
  });
});

describe("code language", () => {
  it("keeps the language for the label", () => {
    expect(parseBlocks("```yaml\na: 1\n```")[0]).toEqual({ t: "code", lang: "yaml", text: "a: 1" });
  });

  it("colours yaml, json, sh and go; unknown languages stay plain; text is never altered", () => {
    const join = (t: { s: string }[]) => t.map((x) => x.s).join("");
    const y = "# c\nname: web\nport: 80\nimg: \"nginx\"";
    const ty = highlight("yaml", y);
    expect(join(ty)).toBe(y);
    expect(ty).toContainEqual({ k: "key", s: "name" });
    expect(ty).toContainEqual({ k: "n", s: "80" });
    expect(ty).toContainEqual({ k: "s", s: '"nginx"' });
    expect(ty[0]).toEqual({ k: "c", s: "# c" });
    const j = '{"a": [1, true], "b": "x"}';
    expect(highlight("json", j)).toContainEqual({ k: "key", s: '"a"' });
    expect(join(highlight("json", j))).toBe(j);
    const sh = "kubectl get pods -n kube-system | grep $NAME # all";
    const ts = highlight("bash", sh);
    expect(ts).toContainEqual({ k: "cmd", s: "kubectl" });
    expect(ts).toContainEqual({ k: "flag", s: "-n" });
    expect(ts).toContainEqual({ k: "v", s: "$NAME" });
    expect(join(ts)).toBe(sh);
    const go = 'func main() { fmt.Println("hi") // x\n}';
    expect(highlight("go", go)).toContainEqual({ k: "k", s: "func" });
    expect(join(highlight("go", go))).toBe(go);
    expect(highlight("brainfuck", "+++")).toEqual([{ s: "+++" }]);
    expect(highlight("", "x")).toEqual([{ s: "x" }]);
  });
});
