import { describe, expect, it } from "vitest";
import { cleanGoal, COMMANDS, findCmd, MAX_GOAL, matchModel, parseNs, parseSlash, suggest, type SlashCtx } from "./slash";

const ctx: SlashCtx = {
  models: [
    { ref: "fake/fake-small", label: "Fake Small" },
    { ref: "fake/fake-large", label: "Fake Large" },
  ],
  namespaces: ["default", "k9w-e2e", "kube-system"],
  keys: true,
};

describe("parseSlash", () => {
  it("leaves ordinary text alone", () => {
    expect(parseSlash("why is it failing?")).toEqual({ kind: "none" });
    expect(parseSlash("see /etc/hosts")).toEqual({ kind: "none" });
  });
  it("// sends a literal slash", () => {
    expect(parseSlash("//model is a word")).toEqual({ kind: "escape", text: "/model is a word" });
  });
  it("reads the command and its argument", () => {
    expect(parseSlash("/model Fake Large")).toMatchObject({ kind: "run", cmd: { name: "model" }, arg: "Fake Large" });
    expect(parseSlash("  /GOAL  keep it up  ")).toMatchObject({ kind: "run", cmd: { name: "goal" }, arg: "keep it up" });
    expect(parseSlash("/new")).toMatchObject({ kind: "run", cmd: { name: "new" }, arg: "" });
  });
  it("knows the aliases of /quit", () => {
    for (const a of ["/quit", "/close", "/q"]) expect(parseSlash(a)).toMatchObject({ kind: "run", cmd: { name: "quit" } });
  });
  it("an unknown command is reported with its name", () => {
    expect(parseSlash("/xyz now")).toEqual({ kind: "unknown", name: "xyz" });
    expect(parseSlash("/")).toEqual({ kind: "unknown", name: "" });
  });
  it("every command has a unique name and no alias clashes", () => {
    const all = COMMANDS.flatMap((c) => [c.name, ...(c.aliases ?? [])]);
    expect(new Set(all).size).toBe(all.length);
    expect(findCmd("q")?.name).toBe("quit");
  });
});

describe("/compact", () => {
  it("is a command without an argument", () => {
    expect(parseSlash("/compact")).toMatchObject({ kind: "run", cmd: { name: "compact" }, arg: "" });
    expect(findCmd("compact")?.required).toBeFalsy();
    expect(suggest("/comp", ctx)[0]).toMatchObject({ label: "/compact", run: true, insert: "/compact" });
  });
});

describe("suggest", () => {
  it("a lone slash lists every command in table order", () => {
    expect(suggest("/", ctx).map((s) => s.label)).toEqual(COMMANDS.map((c) => "/" + c.name));
  });
  it("prefix matches come before substring matches, shorter first", () => {
    const names = suggest("/n", ctx).map((s) => s.label);
    expect(names.slice(0, 2)).toEqual(["/ns", "/new"]);
    expect(names).toContain("/context"); // substring
    expect(names.indexOf("/context")).toBeGreaterThan(names.indexOf("/ns"));
  });
  it("/mo completes to /model", () => {
    const s = suggest("/mo", ctx);
    expect(s[0]).toMatchObject({ label: "/model", insert: "/model", run: true });
  });
  it("a command that needs an argument completes with a trailing space and waits", () => {
    expect(suggest("/go", ctx)[0]).toMatchObject({ label: "/goal", insert: "/goal ", run: false });
  });
  it("matches an alias", () => {
    expect(suggest("/clo", ctx)[0]?.label).toBe("/quit");
  });
  it("hides /keys when it is not offered", () => {
    expect(suggest("/ke", { ...ctx, keys: false }).map((s) => s.label)).not.toContain("/keys");
  });
  it("completes the model after /model", () => {
    expect(suggest("/model ", ctx).map((s) => s.label)).toEqual(["Fake Small", "Fake Large"]);
    expect(suggest("/model lar", ctx)).toEqual([expect.objectContaining({ label: "Fake Large", insert: "/model Fake Large", run: true })]);
  });
  it("completes namespaces after /ns, with all first", () => {
    expect(suggest("/ns ", ctx).map((s) => s.label)).toEqual(["all", "default", "k9w-e2e", "kube-system"]);
    expect(suggest("/ns k9", ctx).map((s) => s.label)).toEqual(["k9w-e2e"]);
    expect(suggest("/ns sys", ctx).map((s) => s.label)).toEqual(["kube-system"]);
  });
  it("completes on and off after /context, and clear after /goal", () => {
    expect(suggest("/context o", ctx).map((s) => s.label)).toEqual(["on", "off"]);
    expect(suggest("/goal c", ctx).map((s) => s.label)).toEqual(["clear"]);
    expect(suggest("/goal fix the leak", ctx)).toEqual([]);
  });
  it("offers nothing for plain text, //, or an unknown command with arguments", () => {
    expect(suggest("hello", ctx)).toEqual([]);
    expect(suggest("//x", ctx)).toEqual([]);
    expect(suggest("/xyz foo", ctx)).toEqual([]);
    expect(suggest("/zzz", ctx)).toEqual([]);
  });
});

describe("arguments", () => {
  it("matchModel prefers an exact label, then a prefix, then a substring", () => {
    expect(matchModel(ctx.models, "fake large")?.ref).toBe("fake/fake-large");
    expect(matchModel(ctx.models, "fake/fake-s")?.ref).toBe("fake/fake-small");
    expect(matchModel(ctx.models, "large")?.ref).toBe("fake/fake-large");
    expect(matchModel(ctx.models, "nope")).toBeUndefined();
    expect(matchModel(ctx.models, " ")).toBeUndefined();
  });
  it("parseNs: names, the all/off words, and junk", () => {
    expect(parseNs("Prod")).toBe("prod");
    expect(parseNs("all")).toBe("");
    expect(parseNs("off")).toBe("");
    expect(parseNs("not a ns")).toBeNull();
    expect(parseNs("-x")).toBeNull();
    expect(parseNs("a".repeat(64))).toBeNull();
  });
  it("cleanGoal makes one short line", () => {
    expect(cleanGoal("  find\nthe \t leak\u0007 ")).toBe("find the leak");
    expect([...cleanGoal("x".repeat(MAX_GOAL + 20))]).toHaveLength(MAX_GOAL);
  });
});

describe("slash argSuggestions fallback", () => {
  it("returns empty suggestions for commands without argument completions and preserves tie-break order", () => {
    expect(suggest("/help extra", { models: [], namespaces: [], keys: false })).toEqual([]);
    const ties = suggest("/ns a", { models: [], namespaces: ["aa", "ab"], keys: false });
    expect(ties.map((s) => s.label)).toEqual(["aa", "ab", "all"]);
  });
});
