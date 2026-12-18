// The "+" picker's matching and collapsible tree:
// - "shell": pods only, cluster -> ns -> pod (expandable) -> container
// - "debug-pod": pods only, cluster -> ns -> pod (leaf)
// - "debug-node": nodes only, cluster -> node (leaf)
import { describe, expect, it } from "vitest";
import {
  buildPickTree,
  candidateKey,
  clusterNodeKey,
  fuzzyScore,
  nsNodeKey,
  podNodeKey,
  rankCandidates,
  type PickCandidate,
  type PodContainersState,
} from "./pick";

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

  it("ranks by name first, needs every word, and separates pods from nodes by mode", () => {
    const list = [pod("prod", "team", "web-0"), pod("lab", "team", "api-web"), node("prod", "worker-web"), pod("lab", "x", "db-0")];
    expect(rankCandidates(list, "web", "shell").map((c) => c.name)).toEqual(["web-0", "api-web"]);
    expect(rankCandidates(list, "web", "debug-pod").map((c) => c.name)).toEqual(["web-0", "api-web"]);
    expect(rankCandidates(list, "web", "debug-node").map((c) => c.name)).toEqual(["worker-web"]);
    expect(rankCandidates(list, "lab web", "shell").map((c) => c.name)).toEqual(["api-web"]);
    expect(rankCandidates(list, "node/", "debug-node").map((c) => c.name)).toEqual(["worker-web"]);
    expect(rankCandidates(list, "", "shell", 2)).toHaveLength(2);
  });

  it("keys a candidate by cluster, kind, namespace and name", () => {
    expect(candidateKey(pod("a", "b", "c"))).not.toBe(candidateKey(pod("a", "", "bc")));
  });

  it("builds a tree collapsed by default, expands cluster -> ns -> pod -> containers in shell mode", () => {
    const list = [pod("staging", "dms4", "api-0"), pod("staging", "cert-manager", "cm-0")];
    const empty = new Set<string>();
    const ctrs = new Map<string, PodContainersState>();

    // Default: everything collapsed, only clusters shown.
    const collapsed = buildPickTree(list, "shell", empty, false, ctrs);
    expect(collapsed.map((r) => [r.kind, r.key])).toEqual([["cluster", "c:staging"]]);

    // Expand cluster -> namespaces shown, still collapsed.
    const openCluster = new Set([clusterNodeKey("staging")]);
    const withNs = buildPickTree(list, "shell", openCluster, false, ctrs);
    expect(withNs.map((r) => [r.kind, r.key])).toEqual([
      ["cluster", "c:staging"],
      ["ns", "n:staging/cert-manager"],
      ["ns", "n:staging/dms4"],
    ]);

    // Expand namespace and pod -> shows loading first, then containers once ready.
    const openPod = new Set([clusterNodeKey("staging"), nsNodeKey("staging", "dms4"), podNodeKey("staging", "dms4", "api-0")]);
    const loading = buildPickTree(list, "shell", openPod, false, ctrs);
    expect(loading.map((r) => r.kind)).toEqual(["cluster", "ns", "ns", "pod", "note"]);

    ctrs.set(podNodeKey("staging", "dms4", "api-0"), { state: "ready", items: [{ name: "app" }, { name: "sidecar", ephemeral: true }] });
    const ready = buildPickTree(list, "shell", openPod, false, ctrs);
    expect(ready.map((r) => [r.kind, r.kind === "container" ? r.container : r.key])).toEqual([
      ["cluster", "c:staging"],
      ["ns", "n:staging/cert-manager"],
      ["ns", "n:staging/dms4"],
      ["pod", "p:staging/dms4/api-0"],
      ["container", "app"],
      ["container", "sidecar"],
    ]);
  });

  it("auto-expands clusters and namespaces on search while keeping pods collapsed, and lists nodes directly under clusters", () => {
    const pods = [pod("staging", "dms4", "api-0")];
    const autoShell = buildPickTree(pods, "shell", new Set(), true, new Map());
    expect(autoShell.map((r) => r.kind)).toEqual(["cluster", "ns", "pod"]);

    const nodes = [node("staging", "worker-01"), node("staging", "master-01")];
    const collapsedNodes = buildPickTree(nodes, "debug-node", new Set(), false, new Map());
    expect(collapsedNodes.map((r) => r.kind)).toEqual(["cluster"]);
    const openNodes = buildPickTree(nodes, "debug-node", new Set([clusterNodeKey("staging")]), false, new Map());
    expect(openNodes.map((r) => [r.kind, r.kind === "node" ? r.candidate.name : r.key])).toEqual([
      ["cluster", "c:staging"],
      ["node", "master-01"],
      ["node", "worker-01"],
    ]);
  });
});
