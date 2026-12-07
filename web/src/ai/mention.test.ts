import { describe, expect, it } from "vitest";
import { Registry } from "../resources";
import { accept, activeToken, findMentions, fuzzy, kindEntries, kindToken, nsEntries, objectEntries, pieces, stageOf, tokens } from "./mention";

const reg = new Registry([
  { group: "", version: "v1", resource: "pods", kind: "Pod", shortNames: ["po"], namespaced: true, verbs: ["get", "list"] },
  { group: "", version: "v1", resource: "nodes", kind: "Node", shortNames: ["no"], namespaced: false, verbs: ["get", "list"] },
  { group: "", version: "v1", resource: "services", kind: "Service", shortNames: ["svc"], namespaced: true, verbs: ["get", "list"] },
  { group: "apps", version: "v1", resource: "deployments", kind: "Deployment", shortNames: ["deploy"], namespaced: true, verbs: ["get", "list"] },
  { group: "example.io", version: "v1", resource: "widgets", kind: "Widget", namespaced: true, verbs: ["get", "list"] },
  { group: "example.io", version: "v1", resource: "bindings", kind: "Binding", namespaced: true, verbs: ["create"] },
  { group: "helm.k9w.io", version: "v1", resource: "helm", kind: "Helm", namespaced: true, verbs: ["list"] },
]);

describe("tokens", () => {
  it("finds @kind/name and @kind/ns/name after a space or at the start", () => {
    const t = tokens("why is @deployment/w9s-test/web down? and @node/n1, mail a@b/c/d");
    expect(t.map((x) => [x.kind, x.ns, x.name])).toEqual([
      ["deployment", "w9s-test", "web"],
      ["node", "", "n1"],
    ]);
  });
  it("leaves out a trailing full stop", () => {
    const text = "see @pod/a/b.";
    const t = tokens(text)[0]!;
    expect(text.slice(t.start, t.end)).toBe("@pod/a/b");
  });
});

describe("findMentions", () => {
  it("resolves the kinds and keeps each resource once", () => {
    const m = findMentions("@deploy/a/web @deployment/a/web @po/a/p1 @node/n1 @pod/p2", reg, "dflt");
    expect(m).toEqual([
      { gvr: "apps/v1/deployments", namespace: "a", name: "web" },
      { gvr: "v1/pods", namespace: "a", name: "p1" },
      { gvr: "v1/nodes", namespace: "", name: "n1" },
      { gvr: "v1/pods", namespace: "dflt", name: "p2" },
    ]);
  });
  it("drops what does not fit: unknown kind, namespace on a cluster-scoped kind, no namespace known", () => {
    expect(findMentions("@nope/a/b @node/x/n1 @pod/p2", reg, "")).toEqual([]);
  });
});

describe("pieces", () => {
  it("marks the tokens whose kind resolves", () => {
    expect(pieces("look at @deployment/a/web and @nope/x/y now", reg)).toEqual([
      { text: "look at " },
      { text: "@deployment/a/web", chip: true },
      { text: " and @nope/x/y now" },
    ]);
    expect(pieces("plain", reg)).toEqual([{ text: "plain" }]);
    expect(pieces("@pod/a/b", null)).toEqual([{ text: "@pod/a/b" }]);
  });
});

describe("activeToken", () => {
  it("is the @ word the caret is in", () => {
    expect(activeToken("hi @de", 6)).toEqual({ start: 3, end: 6, query: "de" });
    expect(activeToken("@", 1)).toEqual({ start: 0, end: 1, query: "" });
    expect(activeToken("hi @pod/a/b rest", 8)).toEqual({ start: 3, end: 11, query: "pod/a/b" });
  });
  it("is null away from an @, after a space, or inside an email", () => {
    expect(activeToken("hi @de ", 7)).toBeNull();
    expect(activeToken("hi there", 8)).toBeNull();
    expect(activeToken("me@host", 7)).toBeNull();
  });
});

describe("fuzzy", () => {
  it("ranks prefix, substring, then letters in order; -1 for no match", () => {
    expect(fuzzy("dep", "deployment")).toBe(0);
    expect(fuzzy("ploy", "deployment")).toBeGreaterThan(0);
    expect(fuzzy("ploy", "deployment")).toBeLessThan(2);
    expect(fuzzy("dpl", "deployment")).toBeGreaterThanOrEqual(2);
    expect(fuzzy("xyz", "deployment")).toBe(-1);
    expect(fuzzy("", "x")).toBe(0);
  });
});

describe("stageOf", () => {
  it("is the kinds before a slash", () => {
    expect(stageOf("dep", reg, "ns1")).toEqual({ stage: "kind", q: "dep" });
  });
  it("lists the current namespace for kind/, another one for kind/ns/", () => {
    const a = stageOf("pod/we", reg, "ns1");
    expect(a).toMatchObject({ stage: "obj", ns: "ns1", q: "we" });
    const b = stageOf("deploy/other/", reg, "ns1");
    expect(b).toMatchObject({ stage: "obj", ns: "other", q: "" });
    expect(stageOf("pod/", reg, "")).toMatchObject({ stage: "obj", ns: "", q: "" });
  });
  it("cluster-scoped kinds have no namespace; nonsense is nothing", () => {
    expect(stageOf("node/k", reg, "ns1")).toMatchObject({ stage: "obj", ns: "", q: "k" });
    expect(stageOf("node/a/b", reg, "")).toBeNull();
    expect(stageOf("nope/x", reg, "")).toBeNull();
    expect(stageOf("pod/a/b/c", reg, "")).toBeNull();
    expect(stageOf("pod//b", reg, "")).toBeNull();
  });
});

describe("entries", () => {
  it("offers the common kinds first, without what cannot be listed or the helm releases", () => {
    const l = kindEntries(reg, "").map((e) => e.label);
    expect(l.slice(0, 3)).toEqual(["pod", "deployment", "service"]);
    expect(l).not.toContain("binding");
    expect(l).not.toContain("helm");
  });
  it("filters by kind, resource or short name, fuzzily", () => {
    expect(kindEntries(reg, "deploy")[0]).toMatchObject({ label: "deployment", insert: "@deployment/", final: false, hint: "deploy" });
    expect(kindEntries(reg, "svc")[0]!.label).toBe("service");
    expect(kindEntries(reg, "dpl")[0]!.label).toBe("deployment");
  });
  it("lists objects with the namespace in the token", () => {
    const st = { res: reg.byUrlName("deployments")!, ns: "a", q: "we" };
    const e = objectEntries(st, [{ ns: "a", name: "web" }, { ns: "a", name: "db" }, { ns: "a", name: "worker" }], reg);
    expect(e.map((x) => x.insert)).toEqual(["@deployment/a/web", "@deployment/a/worker"]); // worker: w..e in order
    expect(e[0]!.final).toBe(true);
  });
  it("matches ns/name across namespaces and omits the namespace for cluster-scoped kinds", () => {
    const st = { res: reg.byUrlName("pods")!, ns: "", q: "shop/p" };
    expect(objectEntries(st, [{ ns: "shop", name: "p1" }, { ns: "other", name: "p1" }], reg).map((x) => x.insert)).toEqual(["@pod/shop/p1"]);
    const nodes = { res: reg.byUrlName("nodes")!, ns: "", q: "" };
    expect(objectEntries(nodes, [{ ns: "", name: "n1" }], reg)[0]!.insert).toBe("@node/n1");
  });
});

describe("accept", () => {
  it("completes a kind and keeps going", () => {
    const tok = activeToken("why @dep", 8)!;
    const e = kindEntries(reg, "dep")[0]!;
    expect(accept("why @dep", tok, e)).toEqual({ text: "why @deployment/", caret: 16 });
  });
  it("completes an object with a space after", () => {
    const text = "why @deployment/a/we";
    const tok = activeToken(text, text.length)!;
    const r = accept(text, tok, { label: "web", hint: "a", desc: "", insert: "@deployment/a/web", final: true });
    expect(r).toEqual({ text: "why @deployment/a/web ", caret: 22 });
  });
});

describe("other namespaces", () => {
  it("* in the namespace place lists every namespace", () => {
    expect(stageOf("pod/*/we", reg, "ns1")).toMatchObject({ stage: "obj", ns: "", q: "we", nsTyped: true });
  });
  it("under @kind/: all namespaces, then the other namespaces that match", () => {
    const st = stageOf("pod/ku", reg, "ns1");
    if (!st || st.stage !== "obj") throw new Error("stage");
    const rows = nsEntries(st, ["ns1", "kube-system", "kube-public", "default"], reg);
    expect(rows.map((r) => r.insert)).toEqual(["@pod/kube-system/", "@pod/kube-public/"]);
    expect(rows.every((r) => !r.final)).toBe(true);
    const all = stageOf("pod/", reg, "ns1");
    if (!all || all.stage !== "obj") throw new Error("stage");
    const r2 = nsEntries(all, ["ns1", "default"], reg);
    expect(r2.map((r) => r.insert)).toEqual(["@pod/*/", "@pod/default/"]);
  });
  it("none once a namespace is typed, and none for a cluster-wide kind", () => {
    const st = stageOf("pod/default/", reg, "ns1");
    if (!st || st.stage !== "obj") throw new Error("stage");
    expect(nsEntries(st, ["default", "x"], reg)).toEqual([]);
    const n = stageOf("node/", reg, "ns1");
    if (!n || n.stage !== "obj") throw new Error("stage");
    expect(nsEntries(n, ["default"], reg)).toEqual([]);
  });
  it("accepting a namespace row keeps the token open for the objects", () => {
    const text = "why @pod/ku";
    const tok = activeToken(text, text.length)!;
    const next = accept(text, tok, { label: "ns kube-system", hint: "", desc: "", insert: "@pod/kube-system/", final: false });
    expect(next.text).toBe("why @pod/kube-system/");
  });
});

describe("mention remaining edge cases", () => {
  it("skips punctuation-only names, falls back to urlName in kindToken, and splits pieces with chips", () => {
    expect(tokens("check @pod/... please")).toEqual([]);

    const reg = {
      list: [
        { group: "", version: "v1", resource: "endpoints", kind: "Endpoints", urlName: "endpoints", gvr: "v1/endpoints", namespaced: true },
        { group: "custom.io", version: "v1", resource: "widgets", kind: "Widget", urlName: "widgets.custom.io", gvr: "custom.io/v1/widgets", namespaced: false },
      ],
      resolve: (k: string) =>
        k === "pod"
          ? { ok: { group: "", version: "v1", resource: "pods", kind: "Pod", urlName: "pods", gvr: "v1/pods", namespaced: true } }
          : k === "endpoints"
            ? { ok: { group: "", version: "v1", resource: "endpoints", kind: "Endpoints", urlName: "endpoints", gvr: "v1/endpoints", namespaced: true } }
            : undefined,
    } as any;

    expect(kindToken(reg.list[1], reg)).toBe("widgets.custom.io");
    expect(pieces("see @pod/web and @nope/x!", reg)).toEqual([
      { text: "see " },
      { text: "@pod/web", chip: true },
      { text: " and @nope/x!" },
    ]);
    expect(pieces("@nope/x", reg)).toEqual([{ text: "@nope/x" }]);
    expect(pieces("", reg)).toEqual([{ text: "" }]);
    expect(pieces("@pod/web", reg)).toEqual([{ text: "@pod/web", chip: true }]);

    const entries = kindEntries(reg, "");
    expect(entries.map((e) => e.label)).toEqual(["endpoints", "widgets.custom.io"]);
    expect(entries[1]!.desc).toContain("cluster-wide");
  });
});
