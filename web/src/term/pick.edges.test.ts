// The picker tree: ordering across clusters and names, and the states of a pod's containers.
import { describe, expect, it } from "vitest";
import { buildPickTree, podNodeKey, rankCandidates, type PickCandidate, type PodContainersState } from "./pick";

const pod = (cluster: string, ns: string, name: string): PickCandidate => ({ cluster, kind: "pod", ns, name });
const list = [pod("b", "z", "two"), pod("b", "z", "one"), pod("a", "y", "x"), pod("b", "y", "x")];
const open = (...keys: string[]) => new Set(keys);

describe("pick tree edges", () => {
  it("sorts clusters, namespaces and pods", () => {
    const rows = buildPickTree(list, "shell", new Set(), true, new Map());
    expect(rows.map((r) => r.key)).toEqual(["c:a", "n:a/y", "p:a/y/x", "c:b", "n:b/y", "p:b/y/x", "n:b/z", "p:b/z/one", "p:b/z/two"]);
  });

  it("says why a pod's containers cannot be shown", () => {
    const key = podNodeKey("a", "y", "x");
    const note = (st: PodContainersState) => buildPickTree(list, "shell", open(key), true, new Map([[key, st]])).find((r) => r.kind === "note");
    expect(note({ state: "err", message: "forbidden" })).toMatchObject({ text: "forbidden", err: true });
    expect(note({ state: "ready", items: [] })).toMatchObject({ text: "no containers" });
  });

  it("ranks equal matches by cluster, kind, namespace and name", () => {
    const got = rankCandidates(list, "", "shell");
    expect(got.map((c) => `${c.cluster}/${c.ns}/${c.name}`)).toEqual(["a/y/x", "b/y/x", "b/z/one", "b/z/two"]);
  });
});
