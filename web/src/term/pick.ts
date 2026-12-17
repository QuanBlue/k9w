// What the "+" of the terminal tabs offers: the pods (shell or debug) and nodes (debug) of every
// cluster the user can see, matched loosely against what is typed.

export type PickMode = "shell" | "debug";

export interface PickCandidate {
  cluster: string;
  kind: "pod" | "node";
  /** "" for a node. */
  ns: string;
  name: string;
}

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
export function rankCandidates(list: readonly PickCandidate[], q: string, mode: PickMode, limit = 200): PickCandidate[] {
  const words = q.trim().split(/\s+/).filter(Boolean);
  const scored: { c: PickCandidate; s: number }[] = [];
  for (const c of list) {
    if (mode === "shell" && c.kind !== "pod") continue;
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
