// Enter behaviour per resource and the pod selectors for drill-down.

import type { ResourceInfo } from "./resources";

export type EnterAction = "containers" | "pods" | "switchNs" | "logs" | "describe" | "rules" | "jobs" | "instances";

const WORKLOADS = new Set(["apps/deployments", "apps/statefulsets", "apps/daemonsets", "apps/replicasets", "batch/jobs"]);

export function enterAction(r: Pick<ResourceInfo, "group" | "resource">): EnterAction {
  const k = `${r.group}/${r.resource}`;
  if (k === "/pods") return "containers";
  if (k === "/namespaces") return "switchNs";
  if (k === "/services" || k === "/nodes" || WORKLOADS.has(k)) return "pods";
  // Roles open their rules (k9s); d and y still describe and show the YAML.
  if (k === "rbac.authorization.k8s.io/roles" || k === "rbac.authorization.k8s.io/clusterroles") return "rules";
  if (k === "batch/cronjobs") return "jobs";
  // A CustomResourceDefinition opens the objects it defines.
  if (k === "apiextensions.k8s.io/customresourcedefinitions") return "instances";
  return "describe";
}

/** Objects whose pods' logs open as one view: the workloads and services (by their selector). */
export function aggregatesLogs(r: Pick<ResourceInfo, "group" | "resource">): boolean {
  const k = `${r.group}/${r.resource}`;
  return k === "/services" || WORKLOADS.has(k);
}

export function drillsToPods(r: Pick<ResourceInfo, "group" | "resource">): boolean {
  return enterAction(r) === "pods";
}

interface LabelSelectorRequirement {
  key: string;
  operator: string;
  values?: string[];
}

interface LabelSelector {
  matchLabels?: Record<string, string>;
  matchExpressions?: LabelSelectorRequirement[];
}

/** Kubernetes LabelSelector -> selector string ("a=b,c in (x,y),!d"). */
export function labelSelectorString(sel: LabelSelector | undefined | null): string {
  if (!sel) return "";
  const parts: string[] = [];
  for (const [k, v] of Object.entries(sel.matchLabels ?? {}).sort(([a], [b]) => (a < b ? -1 : 1))) parts.push(`${k}=${v}`);
  for (const e of sel.matchExpressions ?? []) {
    const vals = [...(e.values ?? [])].sort().join(",");
    switch (e.operator) {
      case "In":
        parts.push(`${e.key} in (${vals})`);
        break;
      case "NotIn":
        parts.push(`${e.key} notin (${vals})`);
        break;
      case "Exists":
        parts.push(e.key);
        break;
      case "DoesNotExist":
        parts.push(`!${e.key}`);
        break;
    }
  }
  return parts.join(",");
}

export interface PodQuery {
  /** Namespace for the pods sub; "" = all namespaces. */
  ns: string;
  labelSelector?: string;
  fieldSelector?: string;
  /** Short text for the frame title. */
  label: string;
}

interface ObjLike {
  metadata?: { name?: string; namespace?: string };
  spec?: { selector?: unknown; nodeName?: string };
}

/** Builds the pods sub for a drill-down, or an error message when the object selects nothing. */
export function podQueryFor(r: Pick<ResourceInfo, "group" | "resource">, obj: ObjLike): PodQuery | { error: string } {
  const k = `${r.group}/${r.resource}`;
  const name = obj.metadata?.name ?? "";
  const ns = obj.metadata?.namespace ?? "";
  if (k === "/nodes") {
    return { ns: "", fieldSelector: `spec.nodeName=${name}`, label: `node=${name}` };
  }
  if (k === "/services") {
    const sel = obj.spec?.selector as Record<string, string> | undefined;
    const s = labelSelectorString({ matchLabels: sel ?? {} });
    if (!s) return { error: `service ${name} has no selector, so it selects no pods` };
    return { ns, labelSelector: s, label: s };
  }
  if (WORKLOADS.has(k)) {
    const s = labelSelectorString(obj.spec?.selector as LabelSelector | undefined);
    if (!s) return { error: `${r.resource} ${name} has an empty selector` };
    return { ns, labelSelector: s, label: s };
  }
  return { error: `${r.resource} do not drill down to pods` };
}
