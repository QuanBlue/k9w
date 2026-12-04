import { describe, expect, it } from "vitest";
import { flatten, GUIDE, guideLang, inline, LANGS, placeOf, saveGuideLang, type Block } from "./content";

const texts = (b: Block): string[] => Object.values(b).flat(2) as string[];
const shape = (b: Block) => {
  const [kind, v] = Object.entries(b)[0]!;
  return Array.isArray(v) ? `${kind}:${v.length}` : kind;
};
const all = (l: keyof typeof GUIDE) => flatten(GUIDE[l]).flatMap((s) => [s.title, s.summary, ...s.blocks.flatMap(texts)].map((t) => [s.id, t] as const));
const refs = (t: string) => inline(t).flatMap((p) => (p.ref ? [p.ref] : []));

describe("guide content", () => {
  it("has every language of the switcher", () => {
    expect(Object.keys(GUIDE).sort()).toEqual(LANGS.map((l) => l.id).sort());
  });

  it("covers the same sections, in the same order and shape, in every language", () => {
    const outline = (l: keyof typeof GUIDE) => flatten(GUIDE[l]).map((s) => `${s.id}(${s.blocks.map(shape).join(",")})`);
    expect(outline("vi")).toEqual(outline("en"));
    // Same nesting: the same children under the same parents.
    const tree = (l: keyof typeof GUIDE) => GUIDE[l].map((s) => `${s.id}[${(s.children ?? []).map((c) => c.id).join(",")}]`);
    expect(tree("vi")).toEqual(tree("en"));
  });

  it("has nine top-level sections, so each has a number key, and one level of nesting", () => {
    for (const secs of Object.values(GUIDE)) {
      expect(secs).toHaveLength(9);
      for (const s of secs) for (const c of s.children ?? []) expect(c.children).toBeUndefined();
    }
  });

  it("keeps commands and keys identical across languages", () => {
    const viAll = flatten(GUIDE.vi);
    for (const [i, s] of flatten(GUIDE.en).entries()) {
      for (const [j, b] of s.blocks.entries()) {
        if (!("keys" in b)) continue;
        const vi = viAll[i]!.blocks[j] as typeof b;
        expect(vi.keys.map((k) => k[0]), `${s.id} block ${j}`).toEqual(b.keys.map((k) => k[0]));
      }
    }
  });

  it("links to sections that exist, the same ones in every language", () => {
    for (const l of ["en", "vi"] as const) {
      for (const [id, t] of all(l)) for (const r of refs(t)) expect(placeOf(GUIDE[l], r), `${l} ${id}: ${r}`).not.toBeNull();
    }
    const list = (l: "en" | "vi") => all(l).flatMap(([id, t]) => refs(t).map((r) => `${id}>${r}`)).sort();
    expect(list("vi")).toEqual(list("en"));
  });

  it("keeps summaries, tips and warnings short, in NFC for the search", () => {
    for (const l of ["en", "vi"] as const) {
      for (const s of flatten(GUIDE[l])) {
        expect(s.summary.length, `${l} ${s.id}`).toBeLessThan(140);
        for (const b of s.blocks) if ("tip" in b || "warn" in b) expect(texts(b)[0]!.length, texts(b)[0]).toBeLessThan(220);
      }
      for (const [, t] of all(l)) expect(t).toBe(t.normalize("NFC"));
    }
  });

  it("has unique section ids and balanced backticks, and no markdown emphasis", () => {
    for (const l of ["en", "vi"] as const) {
      const secs = flatten(GUIDE[l]);
      expect(new Set(secs.map((s) => s.id)).size).toBe(secs.length);
      for (const [, t] of all(l)) {
        expect((t.match(/`/g) ?? []).length % 2, t).toBe(0);
        expect(t.replace(/`[^`]*`/g, ""), t).not.toContain("**");
      }
    }
  });

  it("names the commands the parser knows", () => {
    for (const cmd of [":guide", ":help", ":theme", ":helm", ":ns", ":logout", ":xray", ":rbac", ":can-i", ":pf", ":bm", ":pulses", ":overview", ":ctx", ":sessions", ":passkeys", ":admin", ":stats", ":backup", ":ai", ":aikeys", ":about"]) {
      expect(JSON.stringify(GUIDE.en)).toContain(cmd);
      expect(JSON.stringify(GUIDE.vi)).toContain(cmd);
    }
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
    expect(placeOf(GUIDE.en, "logsshell")).toMatchObject({ sec: 4, sub: "", num: "5" });
    expect(placeOf(GUIDE.en, "portforward")).toMatchObject({ sec: 4, sub: "portforward", num: "5.3", title: "Port forwarding" });
    expect(placeOf(GUIDE.en, "nope")).toBeNull();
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
