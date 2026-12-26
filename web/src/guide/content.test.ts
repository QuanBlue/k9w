import { describe, expect, it } from "vitest";
import { flatten, GUIDE, inline, placeOf, type Block } from "./content";
import { glossaryText } from "../glossary";
import { commandRows } from "../helpCommands";

/** The texts of a block, without its tags. */
const texts = (b: Block): string[] => {
  if ("keys" in b) return b.keys.flatMap((r) => [r[0], r[1]]);
  if ("table" in b) return b.table.flatMap((r) => [r[0], r[1]]);
  if ("glossary" in b) return b.glossary.map(glossaryText);
  return Object.entries(b).flatMap(([k, v]) => (k === "need" ? [] : [v].flat()));
};
const all = () => flatten(GUIDE).flatMap((s) => [s.title, s.summary, ...s.blocks.flatMap(texts)].map((t) => [s.id, t] as const));
const refs = (t: string) => inline(t).flatMap((p) => (p.ref ? [p.ref] : []));

describe("guide content", () => {
  it("has nine top-level sections, so each has a number key, and one level of nesting", () => {
    expect(GUIDE).toHaveLength(9);
    for (const s of GUIDE) for (const c of s.children ?? []) expect(c.children).toBeUndefined();
  });

  it("keeps section names short enough for one line of the contents, with a match count beside them", () => {
    for (const s of flatten(GUIDE)) expect(s.title.length, s.title).toBeLessThanOrEqual(20);
  });

  it("links to sections that exist", () => {
    for (const [id, t] of all()) for (const r of refs(t)) expect(placeOf(GUIDE, r), `${id}: ${r}`).not.toBeNull();
  });

  it("keeps summaries, tips and warnings short, in NFC for the search", () => {
    for (const s of flatten(GUIDE)) {
      expect(s.summary.length, s.id).toBeLessThan(140);
      for (const b of s.blocks) if ("tip" in b || "warn" in b) expect(texts(b)[0]!.length, texts(b)[0]).toBeLessThan(220);
    }
    for (const [, t] of all()) expect(t).toBe(t.normalize("NFC"));
  });

  it("has unique section ids and balanced backticks, and no markdown emphasis", () => {
    const secs = flatten(GUIDE);
    expect(new Set(secs.map((s) => s.id)).size).toBe(secs.length);
    for (const [, t] of all()) {
      expect((t.match(/`/g) ?? []).length % 2, t).toBe(0);
      expect(t.replace(/`[^`]*`/g, ""), t).not.toContain("**");
    }
  });

  it("names the commands the parser knows", () => {
    for (const cmd of [":guide", ":help", ":theme", ":helm", ":ns", ":logout", ":xray", ":rbac", ":can-i", ":pf", ":bm", ":pulses", ":overview", ":ctx", ":profile", ":me", ":activity", ":sessions", ":passkeys", ":admin", ":stats", ":backup", ":ai", ":aikeys", ":about"]) {
      expect(JSON.stringify(GUIDE)).toContain(cmd);
    }
  });

  // The help lists every command of the parser (helpCommands.test.ts), so a new feature with a
  // command cannot be left out of the guide.
  it("explains every command of the help", () => {
    const text = JSON.stringify(GUIDE);
    const rows = commandRows({ ai: true, portForward: true, rightSizing: true, trafficMap: true, security: true, admin: true });
    const missing = rows.map(([c]) => c.split(" ")[0]!).filter((c) => !c.includes("<") && !new RegExp(`${c}(?![a-z-])`).test(text));
    expect(missing).toEqual([]);
  });
});

describe("inline", () => {
  it("splits text into plain, code and reference parts", () => {
    expect(inline("press `?` or `:help` now")).toEqual([
      { code: false, text: "press " },
      { code: true, text: "?" },
      { code: false, text: " or " },
      { code: true, text: ":help" },
      { code: false, text: " now" },
    ]);
    expect(inline("`Esc`")).toEqual([{ code: true, text: "Esc" }]);
    expect(inline("see [[logs]] and `[ns|all]`")).toEqual([
      { code: false, text: "see " },
      { code: false, text: "", ref: "logs" },
      { code: false, text: " and " },
      { code: true, text: "[ns|all]" },
    ]);
  });

  it("numbers sections and subsections", () => {
    expect(placeOf(GUIDE, "logsshell")).toMatchObject({ sec: 4, sub: "", num: "5" });
    expect(placeOf(GUIDE, "portforward")).toMatchObject({ sec: 4, sub: "portforward", num: "5.3", title: "Port forwarding" });
    expect(placeOf(GUIDE, "nope")).toBeNull();
  });
});
