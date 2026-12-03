// The rows of the xray view: the server's tree, flattened with k9s tree lines.

import type { Col, Row } from "./ws/protocol";

export interface XNode {
  kind: string;
  group?: string;
  version?: string;
  resource?: string;
  ns?: string;
  name: string;
  status?: string;
  children?: XNode[];
}

export interface XTree {
  nodes: XNode[];
  truncated?: boolean;
}

export interface XEntry {
  node: XNode;
  /** The pod a container line hangs under. */
  pod?: XNode;
}

// Non-breaking spaces: a table cell collapses ordinary ones, and the indentation with them.
const GAP = "\u00a0\u00a0\u00a0";
const PIPE = "│\u00a0\u00a0";

export function xrayCols(withNs: boolean): Col[] {
  return ["NAME", "KIND", "STATUS", ...(withNs ? ["NAMESPACE"] : [])].map((name) => ({ name, priority: 0 }));
}

/**
 * Rows in tree order. A row's uid is its path in the tree, so the cursor stays on it when the
 * tree is read again; its name is its position, and every column sorts by it, so a click on a
 * header cannot break the tree apart.
 */
export function xrayRows(tree: XTree, withNs: boolean): { rows: Row[]; entries: Map<string, XEntry> } {
  const rows: Row[] = [];
  const entries = new Map<string, XEntry>();
  const cols = withNs ? 4 : 3;
  const walk = (nodes: XNode[], parent: string, lead: string, top: boolean, pod: XNode | undefined) => {
    nodes.forEach((n, i) => {
      const last = i === nodes.length - 1;
      const base = `${parent}/${n.kind}:${n.ns ?? ""}:${n.name}`;
      let uid = base;
      for (let k = 2; entries.has(uid); k++) uid = `${base}#${k}`;
      const seq = String(rows.length).padStart(5, "0");
      const text = lead + (top ? "" : last ? "└─ " : "├─ ") + (n.kind === "Note" ? `(${n.name})` : n.name);
      const cells = [text, n.kind === "Note" ? "" : n.kind, n.status ?? "", ...(withNs ? [n.ns ?? ""] : [])];
      const sortText: Record<number, string> = {};
      for (let c = 0; c < cols; c++) sortText[c] = seq;
      rows.push({ uid, ns: "", name: seq, cells, sortText });
      const isPod = n.kind === "Pod";
      entries.set(uid, { node: n, ...(pod && !n.resource ? { pod } : {}) });
      walk(n.children ?? [], uid, top ? "" : lead + (last ? GAP : PIPE), false, isPod ? n : undefined);
    });
  };
  walk(tree.nodes, "", "", true, undefined);
  return { rows, entries };
}
