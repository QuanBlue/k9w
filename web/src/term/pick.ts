// What the "+" of the terminal tabs offers:
// - "shell": pods on every cluster, shown as a collapsible tree (cluster -> namespace -> pod -> container)
// - "debug-pod": pods on every cluster (cluster -> namespace -> pod) for ephemeral debug containers
// - "debug-node": nodes on every cluster (cluster -> node) for privileged host-level node debug

export type PickMode = "shell" | "debug-pod" | "debug-node";

export interface PickCandidate {
  cluster: string;
  kind: "pod" | "node";
  /** "" for a node. */
  ns: string;
  name: string;
  /** Set when a container was picked directly from the pod's tree in shell mode. */
  container?: string;
}

export type PodContainersState =
  | { state: "loading" }
  | { state: "err"; message: string }
  | { state: "ready"; items: readonly { name: string; ephemeral?: boolean }[] };

export type PickTreeRow =
  | { kind: "cluster"; key: string; depth: 0; cluster: string; count: number; expanded: boolean }
  | { kind: "ns"; key: string; depth: 1; cluster: string; ns: string; count: number; expanded: boolean; parentKey: string }
  | { kind: "pod"; key: string; depth: 2; candidate: PickCandidate; expandable: boolean; expanded: boolean; parentKey: string }
  | { kind: "container"; key: string; depth: 3; candidate: PickCandidate; container: string; ephemeral: boolean; parentKey: string }
  | { kind: "node"; key: string; depth: 1; candidate: PickCandidate; parentKey: string }
  | { kind: "note"; key: string; depth: 3; text: string; err?: boolean; parentKey: string };

/** Loose match: -1 for none; lower is better (a prefix, a substring, then the letters in order). */
export function fuzzyScore(q: string, s: string): number {
  q = q.toLowerCase();
  s = s.toLowerCase();
  if (!q) return 0;
  if (s.startsWith(q)) return 0;
  const i = s.indexOf(q);
  if (i >= 0) return 1 + i / 1000;
  let j = 0;
  let gaps = 0;
  let last = -2;
  for (let k = 0; k < s.length && j < q.length; k++) {
    if (s[k] !== q[j]) continue;
    if (last >= 0 && k !== last + 1) gaps++;
    last = k;
    j++;
  }
  return j === q.length ? 2 + gaps / 1000 : -1;
}

/** The words of a candidate one can type: its name, ns/name, the cluster and the kind. */
export const candidateText = (c: PickCandidate): string => `${c.kind === "node" ? "node/" : `${c.ns}/`}${c.name} ${c.cluster}`;

/**
 * The candidates of a mode that match q, best first: words split by spaces must each match (a
 * cluster and a name: "prod web"); the name counts more than the rest.
 */
export function rankCandidates(list: readonly PickCandidate[], q: string, mode: PickMode, limit = 2000): PickCandidate[] {
  const words = q.trim().split(/\s+/).filter(Boolean);
  const wantKind = mode === "debug-node" ? "node" : "pod";
  const scored: { c: PickCandidate; s: number }[] = [];
  for (const c of list) {
    if (c.kind !== wantKind) continue;
    let total = 0;
    let ok = true;
    for (const w of words) {
      const byName = fuzzyScore(w, c.name);
      const byAll = fuzzyScore(w, candidateText(c));
      const s = byName >= 0 ? byName : byAll >= 0 ? 3 + byAll : -1;
      if (s < 0) {
        ok = false;
        break;
      }
      total += s;
    }
    if (ok) scored.push({ c, s: total });
  }
  scored.sort((a, b) => a.s - b.s || a.c.cluster.localeCompare(b.c.cluster) || a.c.kind.localeCompare(b.c.kind) || a.c.ns.localeCompare(b.c.ns) || a.c.name.localeCompare(b.c.name));
  return scored.slice(0, limit).map((x) => x.c);
}

export const candidateKey = (c: PickCandidate): string => `${c.cluster}\u0000${c.kind}\u0000${c.ns}\u0000${c.name}`;

export const clusterNodeKey = (cluster: string): string => `c:${cluster}`;
export const nsNodeKey = (cluster: string, ns: string): string => `n:${cluster}/${ns}`;
export const podNodeKey = (cluster: string, ns: string, name: string): string => `p:${cluster}/${ns}/${name}`;

/**
 * Flattens filtered candidates into a collapsible tree:
 * - shell:      Cluster -> Namespace -> Pod (expandable) -> Container
 * - debug-pod:  Cluster -> Namespace -> Pod (leaf)
 * - debug-node: Cluster -> Node (leaf)
 *
 * When autoExpand is true (active search query), cluster and namespace branches open automatically
 * while pods stay collapsed until clicked.
 */
export function buildPickTree(
  candidates: readonly PickCandidate[],
  mode: PickMode,
  expanded: ReadonlySet<string>,
  autoExpand: boolean,
  containers: ReadonlyMap<string, PodContainersState>,
): PickTreeRow[] {
  const byCluster = new Map<string, PickCandidate[]>();
  for (const c of candidates) {
    let arr = byCluster.get(c.cluster);
    if (!arr) {
      arr = [];
      byCluster.set(c.cluster, arr);
    }
    arr.push(c);
  }
  const clusters = [...byCluster.keys()].sort((a, b) => a.localeCompare(b));
  const out: PickTreeRow[] = [];

  for (const cluster of clusters) {
    const items = byCluster.get(cluster)!;
    const cKey = clusterNodeKey(cluster);
    const cOpen = autoExpand || expanded.has(cKey);
    out.push({ kind: "cluster", key: cKey, depth: 0, cluster, count: items.length, expanded: cOpen });
    if (!cOpen) continue;

    if (mode === "debug-node") {
      const nodes = [...items].sort((a, b) => a.name.localeCompare(b.name));
      for (const n of nodes) {
        out.push({ kind: "node", key: `d:${cluster}/${n.name}`, depth: 1, candidate: n, parentKey: cKey });
      }
      continue;
    }

    const byNs = new Map<string, PickCandidate[]>();
    for (const p of items) {
      let arr = byNs.get(p.ns);
      if (!arr) {
        arr = [];
        byNs.set(p.ns, arr);
      }
      arr.push(p);
    }
    const namespaces = [...byNs.keys()].sort((a, b) => a.localeCompare(b));
    for (const ns of namespaces) {
      const pods = byNs.get(ns)!.sort((a, b) => a.name.localeCompare(b.name));
      const nKey = nsNodeKey(cluster, ns);
      const nOpen = autoExpand || expanded.has(nKey);
      out.push({ kind: "ns", key: nKey, depth: 1, cluster, ns, count: pods.length, expanded: nOpen, parentKey: cKey });
      if (!nOpen) continue;

      for (const p of pods) {
        const pKey = podNodeKey(cluster, ns, p.name);
        const expandable = mode === "shell";
        const pOpen = expandable && expanded.has(pKey);
        out.push({ kind: "pod", key: pKey, depth: 2, candidate: p, expandable, expanded: pOpen, parentKey: nKey });
        if (!pOpen) continue;

        const st = containers.get(pKey);
        if (!st || st.state === "loading") {
          out.push({ kind: "note", key: `${pKey}:loading`, depth: 3, text: "loading containers…", parentKey: pKey });
        } else if (st.state === "err") {
          out.push({ kind: "note", key: `${pKey}:err`, depth: 3, text: st.message, err: true, parentKey: pKey });
        } else if (st.items.length === 0) {
          out.push({ kind: "note", key: `${pKey}:empty`, depth: 3, text: "no containers", parentKey: pKey });
        } else {
          for (const ct of st.items) {
            out.push({
              kind: "container",
              key: `k:${cluster}/${ns}/${p.name}/${ct.name}`,
              depth: 3,
              candidate: { ...p, container: ct.name },
              container: ct.name,
              ephemeral: !!ct.ephemeral,
              parentKey: pKey,
            });
          }
        }
      }
    }
  }

  return out;
}
