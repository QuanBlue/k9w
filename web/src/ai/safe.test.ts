import { describe, expect, it } from "vitest";
import { parseBlocks } from "./render";
import { visible } from "./safe";
import { unifiedDiff } from "./diff";

describe("invisible characters", () => {
  it("marks bidirectional controls and zero-width characters", () => {
    expect(visible("a‮b")).toBe("a‹U+202E›b");
    expect(visible("‪‫‬‭‮")).toBe("‹U+202A›‹U+202B›‹U+202C›‹U+202D›‹U+202E›");
    expect(visible("⁦⁧⁨⁩")).toBe("‹U+2066›‹U+2067›‹U+2068›‹U+2069›");
    expect(visible("​‌‍‎‏﻿")).toBe("‹U+200B›‹U+200C›‹U+200D›‹U+200E›‹U+200F›‹U+FEFF›");
  });

  it("leaves ordinary text alone, including other scripts and emoji", () => {
    const s = "web-0 é 中文 ال 😀\ttab\nline";
    expect(visible(s)).toBe(s);
    expect(visible("")).toBe("");
  });

  it("the mini renderer shows no invisible character, in text, lists, code spans and fences", () => {
    const md = "hello ‮evil\n\n- item ​1\n\n`co⁦de`\n\n```\nfen﻿ce\n```";
    const out = JSON.stringify(parseBlocks(md));
    for (const c of ["‮", "​", "⁦", "﻿"]) expect(out).not.toContain(c);
    expect(out).toContain("‹U+202E›evil");
    expect(out).toContain("item ‹U+200B›1");
    expect(out).toContain("co‹U+2066›de");
    expect(out).toContain("fen‹U+FEFF›ce");
  });

  it("diff lines are marked, and a change that is only an invisible character is still a change", () => {
    const d = unifiedDiff("name: a\n", "name: a‮\n");
    expect(d.map((l) => l.kind)).toEqual(["@", "-", "+"]);
    expect(d[2]!.text).toBe("name: a‹U+202E›");
    expect(d.some((l) => /[‪-‮]/.test(l.text))).toBe(false);
  });
});
