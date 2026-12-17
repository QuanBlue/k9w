// The "+" picker's matching: prefix before substring before letters in order; shell lists pods only.
import { describe, expect, it } from "vitest";
import { candidateKey, fuzzyScore, rankCandidates, type PickCandidate } from "./pick";

const pod = (cluster: string, ns: string, name: string): PickCandidate => ({ cluster, kind: "pod", ns, name });
const node = (cluster: string, name: string): PickCandidate => ({ cluster, kind: "node", ns: "", name });

describe("terminal picker matching", () => {
  it("scores a prefix, then a substring, then letters in order", () => {
    expect(fuzzyScore("", "web")).toBe(0);
    expect(fuzzyScore("we", "web-0")).toBe(0);
    expect(fuzzyScore("b-0", "web-0")).toBeGreaterThan(1);
    expect(fuzzyScore("wb0", "web-0")).toBeGreaterThan(2);
    expect(fuzzyScore("zz", "web-0")).toBe(-1);
  });

  it("ranks by name first, needs every word, and leaves nodes out of shell", () => {
    const list = [pod("prod", "team", "web-0"), pod("lab", "team", "api-web"), node("prod", "worker-web"), pod("lab", "x", "db-0")];
    expect(rankCandidates(list, "web", "debug").map((c) => c.name)).toEqual(["web-0", "api-web", "worker-web"]);
    expect(rankCandidates(list, "web", "shell").map((c) => c.name)).toEqual(["web-0", "api-web"]);
    expect(rankCandidates(list, "lab web", "shell").map((c) => c.name)).toEqual(["api-web"]);
    expect(rankCandidates(list, "node/", "debug").map((c) => c.name)).toEqual(["worker-web"]);
    expect(rankCandidates(list, "", "debug", 2)).toHaveLength(2);
  });

  it("keys a candidate by cluster, kind, namespace and name", () => {
    expect(candidateKey(pod("a", "b", "c"))).not.toBe(candidateKey(pod("a", "", "bc")));
  });
});

