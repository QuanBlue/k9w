import { describe, expect, it } from "vitest";
import { flatten, GUIDE, guideLang, inline, LANGS, saveGuideLang, type Block } from "./content";

const shape = (b: Block) => ("keys" in b ? `keys:${b.keys.length}` : "list" in b ? `list:${b.list.length}` : "tip" in b ? "tip" : "p");
const texts = (b: Block): string[] => ("keys" in b ? b.keys.flat() : "list" in b ? b.list : "tip" in b ? [b.tip] : [b.p]);

describe("guide content", () => {
  it("has every language of the switcher", () => {
    expect(Object.keys(GUIDE).sort()).toEqual(LANGS.map((l) => l.id).sort());
  });

  it("covers the same sections, in the same order and shape, in every language", () => {
    const outline = (l: keyof typeof GUIDE) =>
      flatten(GUIDE[l]).map((s) => `${s.id}(${s.blocks.map(shape).join(",")})`);
    expect(outline("vi")).toEqual(outline("en"));
    // Same nesting: the same children under the same parents.
    const tree = (l: keyof typeof GUIDE) => GUIDE[l].map((s) => `${s.id}[${(s.children ?? []).map((c) => c.id).join(",")}]`);
    expect(tree("vi")).toEqual(tree("en"));
  });

  it("has at most nine top-level sections, so each has a number key, and one level of nesting", () => {
    for (const secs of Object.values(GUIDE)) {
      expect(secs.length).toBeLessThanOrEqual(9);
      for (const s of secs) for (const c of s.children ?? []) expect(c.children).toBeUndefined();
    }
  });

  it("keeps commands and keys identical across languages", () => {
    const viAll = flatten(GUIDE.vi);
    for (const [i, s] of flatten(GUIDE.en).entries()) {
      for (const [j, b] of s.blocks.entries()) {
        if (!("keys" in b)) continue;
        const vi = viAll[i]!.blocks[j] as typeof b;
        // The first column is a key or a command, except in the "what Enter opens" table.
        if (b.keys[0]![0] === "Pods") continue;
        expect(vi.keys.map((k) => k[0]), `${s.id} block ${j}`).toEqual(b.keys.map((k) => k[0]));
      }
    }
  });

  it("has unique section ids and balanced backticks", () => {
    for (const top of Object.values(GUIDE)) {
      const secs = flatten(top);
      expect(new Set(secs.map((s) => s.id)).size).toBe(secs.length);
      for (const s of secs) for (const b of s.blocks) for (const t of texts(b)) expect((t.match(/`/g) ?? []).length % 2, t).toBe(0);
    }
  });

  it("uses no markdown emphasis, which the guide would show as asterisks", () => {
    for (const top of Object.values(GUIDE)) {
      for (const s of flatten(top)) {
        // The assistant section names the formats it draws.
        for (const b of s.blocks) for (const t of texts(b)) expect(t.replace(/`[^`]*`|\*\*(bold|đậm)\*\*/g, ""), s.id).not.toContain("**");
      }
    }
  });

  it("names the commands the parser knows", () => {
    for (const cmd of [":guide", ":help", ":theme", ":helm", ":ns", ":logout", ":xray", ":rbac", ":can-i", ":pf", ":bm", ":pulses", ":ctx", ":sessions", ":passkeys", ":admin", ":stats", ":backup", ":ai", ":aikeys", ":about"]) {
      expect(JSON.stringify(GUIDE.en)).toContain(cmd);
      expect(JSON.stringify(GUIDE.vi)).toContain(cmd);
    }
  });
});

describe("inline", () => {
  it("splits text into plain and code parts", () => {
    expect(inline("press `?` or `:help` now")).toEqual([
      { code: false, text: "press " },
      { code: true, text: "?" },
      { code: false, text: " or " },
      { code: true, text: ":help" },
      { code: false, text: " now" },
    ]);
    expect(inline("`Esc`")).toEqual([{ code: true, text: "Esc" }]);
  });
});

describe("guideLang", () => {
  const store = (v: string | null) => ({ getItem: () => v });
  it("prefers the saved choice", () => {
    expect(guideLang(store("vi"), ["en-US"])).toBe("vi");
    expect(guideLang(store("en"), ["vi-VN"])).toBe("en");
  });
  it("falls back to the browser languages, then English", () => {
    expect(guideLang(store(null), ["fr", "vi-VN"])).toBe("vi");
    expect(guideLang(store("xx"), ["en-GB"])).toBe("en");
    expect(guideLang(null, [])).toBe("en");
  });
  it("saves without throwing when storage fails", () => {
    const saved: string[] = [];
    saveGuideLang("vi", { setItem: (_k, v) => void saved.push(v) });
    expect(saved).toEqual(["vi"]);
    expect(() =>
      saveGuideLang("en", {
        setItem: () => {
          throw new Error("quota");
        },
      }),
    ).not.toThrow();
  });
});
