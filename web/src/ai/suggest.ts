// Starter questions for the welcome screen, from what the person is looking at (the context chip).
// Clicking one fills the input; it is never sent by itself.

import type { ViewContext } from "./wire";

const MAX_NAME = 48;

/** The last segment of a group/version/resource path: "apps/v1/deployments" -> "deployments". */
function plural(gvr: string): string {
  return (gvr.split("/").pop() ?? "").toLowerCase();
}

function short(s: string): string {
  return s.length > MAX_NAME ? s.slice(0, MAX_NAME - 1) + "…" : s;
}

const WORKLOADS = new Set(["deployments", "statefulsets", "daemonsets", "replicasets", "jobs", "cronjobs"]);

function forObject(res: string, name: string, ns: string): string[] {
  const n = short(name);
  const where = ns ? ` in ${short(ns)}` : "";
  if (res === "pods")
    return [`Why is ${n} restarting or not ready?`, `Show the last error in the logs of ${n}`, `What does ${n} depend on: config, secrets, volumes?`, `Does ${n} use more CPU or memory than it asks for?`];
  if (WORKLOADS.has(res))
    return [`Is ${n} healthy? Compare the desired and the ready replicas`, `What changed in ${n} recently?`, `Why are the pods of ${n} not ready?`, `Does ${n} have enough CPU and memory?`];
  if (res === "nodes") return [`Is node ${n} under pressure?`, `Which pods run on ${n}, and which use the most?`, `Why would a pod not schedule on ${n}?`];
  if (res === "services") return [`Does ${n} have healthy endpoints?`, `Which pods does ${n} select?`, `Why can nothing reach ${n}?`];
  if (res === "namespaces") return forNamespace(name);
  const kind = res.replace(/s$/, "");
  return [`Explain ${kind} ${n}`, `What changed in ${kind} ${n} recently?`, `What depends on ${kind} ${n}${where}?`];
}

function forNamespace(ns: string): string[] {
  const n = short(ns);
  return [`Summarise the health of namespace ${n}`, `What changed in ${n} in the last hour?`, `Which pods in ${n} are failing?`, `Which pods in ${n} use the most memory?`];
}

const GENERIC = ["Which pods are failing?", "Find resource bottlenecks in the cluster", "Which nodes are under pressure?", "What changed in the cluster in the last hour?", "Review RBAC: who can read secrets?", "Which workloads have no resource limits?"];

/**
 * Up to `max` questions: the ones about the object or namespace in the context first, then general
 * ones to fill the rest. No two are alike.
 */
export function starters(ctx: ViewContext | null | undefined, max: number): string[] {
  const out: string[] = [];
  const add = (l: string[]) => {
    for (const q of l) if (out.length < max && !out.includes(q)) out.push(q);
  };
  if (max <= 0) return out;
  if (ctx?.name) add(forObject(plural(ctx.gvr), ctx.name, ctx.namespace));
  else if (ctx?.namespace) add(forNamespace(ctx.namespace));
  // Specific ones share the grid with general ones: keep at most four of the specific.
  if (out.length > 4) out.length = 4;
  add(GENERIC);
  return out;
}

/** Tips for the welcome screen: `n` of them, starting at a given index so the list rotates. */
export function rotate<T>(all: readonly T[], from: number, n: number): T[] {
  if (all.length === 0) return [];
  const out: T[] = [];
  for (let i = 0; i < Math.min(n, all.length); i++) out.push(all[(((from + i) % all.length) + all.length) % all.length]!);
  return out;
}
