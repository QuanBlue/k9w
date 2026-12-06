import { describe, expect, it } from "vitest";
import { filterError, filterKeys, matches, parseFilter } from "./filter";
import { compileRegex, FIELD_SEP, MAX_PATTERN } from "./regex";

const run = (pattern: string, text: string) => {
  const r = compileRegex(pattern);
  if ("error" in r) throw new Error(`${pattern}: ${r.error}`);
  return r.test(text);
};

describe("regex engine", () => {
  const patterns = [
    "^web", "web$", "^(web|db)", "crash|imgbad", "-[0-9]+$", "a.c", "a.*c", "ab+c", "ab?c", "(ab)+$", "x{2}", "x{2,}", "x{1,3}y",
    "[^a-z]+$", "\\d+m", "\\w+\\s\\w+", "\\bweb\\b", "\\Bweb", "(?:a|b)*c", "(a*)*b", "()|z", "a{,2}", "[-a]b", "[a-]b", "[\\w.-]+@", "\\.", "^$", "web-(\\d|[a-f]){5,}",
  ];
  const texts = ["", "web", "web-1", "db-0", "myweb x", "crashloop", "imgbad", "abc", "ac", "abbbc", "abab", "xx", "xxxy", "y", "web-7d9f8b", "12m", "a b", "a{,2}", "-b", "me@host", "a.b", "123", "zzz", "aaab", "c"];

  it("agrees with RegExp", () => {
    for (const p of patterns) for (const t of texts) expect([p, t, run(p, t)]).toEqual([p, t, new RegExp(p, "i").test(t)]);
  });

  it("ignores case in the pattern against lower-cased text", () => {
    expect(run("^WEB", "web-1")).toBe(true);
    expect(run("[A-Z]{3}", "web")).toBe(true);
    expect(run("[^A-Z]", "web")).toBe(false);
    expect(run("\\D", "123")).toBe(false);
  });

  it("anchors at the ends of every field", () => {
    const row = ["default", "web-1", "1/1", "running"].join(FIELD_SEP);
    for (const p of ["^web", "-1$", "^running$", "web.*running", "web-1\\s+1/1"]) expect([p, run(p, row)]).toEqual([p, true]);
    expect(run("^1$", row)).toBe(false);
  });

  it("does not backtrack: the classic traps finish at once", () => {
    const text = "a".repeat(8192);
    const start = performance.now();
    for (const p of ["(a+)+b", "(a|a)*b", "(.*a){12}b", "a*a*a*a*a*a*b", "(a?){50}b"]) expect(run(p, text)).toBe(false);
    expect(performance.now() - start).toBeLessThan(5000);
  });

  it.each(["(", "a)", "[a", "*a", "a{2,1}", "a{101}", "\\", "(?=a)", "(a)\\1", "[z-a]", "\\p", "(a{100}){100}", "(".repeat(30) + ")".repeat(30), "x".repeat(MAX_PATTERN + 1)])(
    "refuses %s",
    (p) => expect(compileRegex(p)).toHaveProperty("error"),
  );
});

describe("regex filters", () => {
  const keys = ["a", "b", "c"];
  const rows: Record<string, string[]> = { a: ["web-1", "running"], b: ["db-0", "crashloopbackoff"], c: ["my.web", "running"] };
  const text = new Map(keys.map((k) => [k, rows[k]!.join(" ")]));
  const filtered = (raw: string) => filterKeys(keys, text, raw, undefined, (k) => rows[k]!.join(FIELD_SEP));

  it("plain text stays a substring, a dot included", () => {
    expect(parseFilter("my.web")!.test).toBeUndefined();
    expect(filtered("my.web")).toEqual(["c"]);
    expect(filtered("web")).toEqual(["a", "c"]);
  });

  it("uses an expression when the text looks like one, or after -r", () => {
    expect(filtered("^web")).toEqual(["a"]);
    expect(filtered("^(web|db)")).toEqual(["a", "b"]);
    expect(filtered("-[0-9]+$")).toEqual(["a", "b"]);
    expect(filtered("!^web")).toEqual(["b", "c"]);
    expect(filtered("-r y.web")).toEqual(["c"]);
    expect(filtered("!-r b.0")).toEqual(["a", "c"]);
    expect(filtered("-r")).toEqual(keys);
    expect(parseFilter("-redis")).toEqual({ needle: "-redis", invert: false });
  });

  it("says why an expression is refused, and matches it as plain text", () => {
    expect(filterError("(web")).toMatch(/Invalid regular expression: missing \)/);
    expect(filterError("^web")).toBeNull();
    expect(filterError("-l app=(")).toBeNull();
    expect(filterError("")).toBeNull();
    expect(matches("a (web) b", parseFilter("(web"))).toBe(true);
  });

  it("covers repeat-on-assert, lazy quantifier, escapes, class edge cases, empty match after char, and gen wrap", () => {
    expect(compileRegex("^*")).toHaveProperty("error");
    const lazy = compileRegex("a+?");
    expect("test" in lazy && lazy.test("aaa")).toBe(true);
    const esc = compileRegex("\\n");
    expect("test" in esc && esc.test("a\nb")).toBe(true);
    const bs = compileRegex("[\\b]");
    expect("test" in bs && bs.test("a\bb")).toBe(true);
    const clsDash1 = compileRegex("[\\d-a]");
    expect("test" in clsDash1 && clsDash1.test("-") && clsDash1.test("5") && clsDash1.test("a")).toBe(true);
    const clsDash2 = compileRegex("[a-\\d]");
    expect("test" in clsDash2 && clsDash2.test("-") && clsDash2.test("5") && clsDash2.test("a")).toBe(true);
    // '$' matches empty at end of string (reach(0, text, at + 1, next) === true)
    const end = compileRegex("$");
    expect("test" in end && end.test("abc")).toBe(true);
  });

  it("stays correct when the visit counter wraps around", () => {
    // A tiny limit makes the counter wrap many times within one text and across calls.
    const r = compileRegex("a(b|c)*d", 3);
    const plain = compileRegex("a(b|c)*d");
    if (!("test" in r) || !("test" in plain)) throw new Error("bad pattern");
    for (const t of ["abd", "acbcd", "xxabcbcbd", "abce", "ad", "a", "bcd", "zzzzzzzzzzzzzzzzzzzad"]) expect(r.test(t)).toBe(plain.test(t));
    expect(r.test("xxabcbcbd")).toBe(true);
    expect(r.test("abce")).toBe(false);
  });
});
