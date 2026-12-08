// The rows of the xray view: the server's tree, flattened with k9s tree lines.

import { statusClass, type RowState } from "./table/status";
import type { Col, Row } from "./ws/protocol";

export interface XNode {
  kind: string;
  group?: string;
  version?: string;
  resource?: string;
  ns?: string;
  name: string;
  status?: string;
  image?: string;
  restarts?: number;
  focus?: boolean;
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
  /** Whole-row state class for the k9s skin. */
  state: RowState;
}

// Non-breaking spaces: a table cell collapses ordinary ones, and the indentation with them.
const GAP = "\u00a0\u00a0\u00a0";
const PIPE = "│\u00a0\u00a0";

const CONTAINER_KINDS = new Set(["Container", "InitContainer", "EphemeralContainer"]);
const REF_KINDS = new Set(["ServiceAccount", "ConfigMap", "Secret", "PersistentVolumeClaim"]);
const READY_RE = /^(\d+)\/(\d+)\s+ready$/i;
const JOB_RE = /(\d+)\s+succeeded,\s*(\d+)\s+active,\s*(\d+)\s+failed/i;
const CONTAINER_ERR_RE = /err|backoff|fail|killed|unknown|invalid|exit\s+[1-9]/i;

/**
 * Whole-row state colour for an xray line, consistent with the k9s skin:
 * passive references, notes and idle/completed lines are dim (st-done);
 * healthy workloads, services, nodes and running pods/containers are normal (st-ok);
 * warn/err/term appear only when something is actually pending, degraded, failing or terminating.
 */
export function xrayRowState(n: XNode): RowState {
  const st = n.status ?? "";
  if (n.kind === "Note" || REF_KINDS.has(n.kind)) return "st-done";
  if (n.kind === "Service") return "st-ok";
  if (n.kind === "CronJob") return st.includes("(suspended)") ? "st-done" : "st-ok";
  if (CONTAINER_KINDS.has(n.kind)) {
    if (!st) return "st-done";
    if (st === "running") return "st-ok";
    if (st.startsWith("terminated")) return CONTAINER_ERR_RE.test(st) ? "st-err" : "st-done";
    if (st.startsWith("waiting")) return CONTAINER_ERR_RE.test(st) ? "st-err" : "st-warn";
    return "st-warn";
  }
  const r = READY_RE.exec(st);
  if (r) {
    const desired = Number(r[2]);
    if (desired === 0) return "st-done";
    return Number(r[1]) < desired ? "st-warn" : "st-ok";
  }
  const j = JOB_RE.exec(st);
  if (j) {
    if (Number(j[3]) > 0) return "st-err";
    return Number(j[2]) > 0 ? "st-ok" : "st-done";
  }
  if (!st) return n.resource ? "st-ok" : "st-done";
  return statusClass(st);
}

export function xrayCols(withNs: boolean): Col[] {
  return ["NAME", ...(withNs ? ["NAMESPACE"] : []), "KIND", "STATUS", "RESTARTS", "IMAGE"].map((name) => ({ name, priority: 0 }));
}

/**
 * Rows in tree order. A row's uid is its path in the tree, so the cursor stays on it when the
 * tree is read again; its name is its position, and every column sorts by it, so a click on a
 * header cannot break the tree apart.
 */
export function xrayRows(tree: XTree, withNs: boolean): { rows: Row[]; entries: Map<string, XEntry>; focusKey?: string } {
  const rows: Row[] = [];
  const entries = new Map<string, XEntry>();
  let focusKey: string | undefined;
  const cols = withNs ? 6 : 5;
  const walk = (nodes: XNode[], parent: string, lead: string, top: boolean, pod: XNode | undefined) => {
    nodes.forEach((n, i) => {
      const last = i === nodes.length - 1;
      const base = `${parent}/${n.kind}:${n.ns ?? ""}:${n.name}`;
      let uid = base;
      for (let k = 2; entries.has(uid); k++) uid = `${base}#${k}`;
      const seq = String(rows.length).padStart(5, "0");
      const text = lead + (top ? "" : last ? "└─ " : "├─ ") + (n.kind === "Note" ? `(${n.name})` : n.name);
      const cells = [
        text,
        ...(withNs ? [n.ns ?? ""] : []),
        n.kind === "Note" ? "" : n.kind,
        n.status ?? "",
        n.restarts !== undefined ? String(n.restarts) : "",
        n.image ?? "",
      ];
      const sortText: Record<number, string> = {};
      for (let c = 0; c < cols; c++) sortText[c] = seq;
      rows.push({ uid, ns: "", name: seq, cells, sortText });
      if (n.focus && !focusKey) focusKey = uid;
      const isPod = n.kind === "Pod";
      entries.set(uid, { node: n, state: xrayRowState(n), ...(pod && CONTAINER_KINDS.has(n.kind) ? { pod } : {}) });
      walk(n.children ?? [], uid, top ? "" : lead + (last ? GAP : PIPE), false, isPod ? n : undefined);
    });
  };
  walk(tree.nodes, "", "", true, undefined);
  return { rows, entries, ...(focusKey ? { focusKey } : {}) };
}
