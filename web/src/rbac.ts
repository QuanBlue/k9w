// The RBAC rules view (k9s :rbac): the rules of a Role or ClusterRole as a matrix of
// resource x verb, built from the object the API returns. Pure functions only.

import type { Col, Row } from "./ws/protocol";

export const RBAC_GROUP = "rbac.authorization.k8s.io";

/** The verb columns, in k9s order; DEL-LIST is the "deletecollection" verb. */
export const VERB_COLS = ["GET", "LIST", "WATCH", "CREATE", "PATCH", "UPDATE", "DELETE", "DEL-LIST"] as const;
const VERB_OF: Record<string, number> = { get: 0, list: 1, watch: 2, create: 3, patch: 4, update: 5, delete: 6, deletecollection: 7 };

export const YES = "✓";
export const NO = "×";

export const RBAC_COLS: Col[] = ["NAME", "APIGROUP", ...VERB_COLS, "EXTRAS", "RESOURCE-NAMES"].map((name) => ({ name, priority: 0 }));

export interface PolicyRule {
  apiGroups?: string[];
  resources?: string[];
  resourceNames?: string[];
  nonResourceURLs?: string[];
  verbs?: string[];
}

export interface RuleRow {
  /** Unique and in display order: core group first, then by group, resource; URLs last. */
  key: string;
  /** What the NAME column shows: the resource, its subresource ("pods/exec" -> "exec") or the URL. */
  name: string;
  group: string;
  /** Full resource ("pods/exec"), or the URL of a non-resource rule. */
  resource: string;
  nonResource: boolean;
  /** One flag per VERB_COLS entry. */
  verbs: boolean[];
  /** Verbs outside the eight columns ("bind", "impersonate", "*"...), sorted. */
  extras: string[];
  resourceNames: string[];
}

// "pods/exec" -> "exec"; a wildcard parent keeps its prefix ("star/scale"), since a bare "scale" would hide it.
export function shortName(resource: string): string {
  const i = resource.indexOf("/");
  if (i < 0 || resource.slice(0, i) === "*") return resource;
  return resource.slice(i + 1);
}

const uniq = (a: readonly string[]) => [...new Set(a)];

/**
 * Rows for a list of rules. A rule with several groups and resources gives one row per pair;
 * rows of the same (resource, group) and the same resourceNames merge (verbs are united). Rules
 * with resourceNames stay apart from the unrestricted ones: "get pods" and "get pod x" differ.
 */
export function ruleRows(rules: readonly PolicyRule[] | null | undefined): RuleRow[] {
  const rows = new Map<string, RuleRow>();
  for (const rule of rules ?? []) {
    const verbs = (rule.verbs ?? []).map((v) => v.toLowerCase());
    const names = uniq(rule.resourceNames ?? []).sort();
    const add = (key: string, name: string, group: string, resource: string, nonResource: boolean, rn: string[]) => {
      let r = rows.get(key);
      if (!r) {
        r = { key, name, group, resource, nonResource, verbs: VERB_COLS.map(() => false), extras: [], resourceNames: rn };
        rows.set(key, r);
      }
      const extra = new Set(r.extras);
      for (const v of verbs) {
        if (v === "*") {
          r.verbs.fill(true);
          extra.add("*");
        } else if (v in VERB_OF) r.verbs[VERB_OF[v]!] = true;
        else extra.add(v);
      }
      r.extras = [...extra].sort();
    };
    const resources = uniq(rule.resources ?? []);
    if (resources.length > 0) {
      for (const g of uniq(rule.apiGroups?.length ? rule.apiGroups : [""])) {
        for (const res of resources) add(`${g}\u0000${res}\u0000${names.join(",")}`, shortName(res), g, res, false, names);
      }
    }
    for (const url of uniq(rule.nonResourceURLs ?? [])) add(`￿${url}`, url, "", url, true, []);
  }
  return [...rows.values()].sort((a, b) => (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));
}

/** Table rows of the rules view: the row name is the sort key, so the default order is the one above. */
export function rbacRows(rules: readonly PolicyRule[] | null | undefined): Row[] {
  return ruleRows(rules).map((r) => ({
    uid: r.key,
    ns: "",
    name: r.key,
    cells: [r.name, r.group, ...r.verbs.map((v) => (v ? YES : NO)), r.extras.join(","), r.resourceNames.join(",")],
  }));
}

/** CSS class of a verb cell: green tick, red cross. */
export function verbClass(col: string, text: string): string | undefined {
  if (!(VERB_COLS as readonly string[]).includes(col)) return undefined;
  return text === YES ? "rb-yes" : "rb-no";
}

/** Where a (Cluster)RoleBinding points: the view of its role, or null when roleRef is unusable. */
export function roleRefTarget(binding: unknown): { clusterScoped: boolean; ns: string; name: string } | null {
  const b = binding as { metadata?: { namespace?: string }; roleRef?: { kind?: string; name?: string } } | null;
  const ref = b?.roleRef;
  if (!ref?.name) return null;
  if (ref.kind === "ClusterRole") return { clusterScoped: true, ns: "", name: ref.name };
  if (ref.kind === "Role" && b?.metadata?.namespace) return { clusterScoped: false, ns: b.metadata.namespace, name: ref.name };
  return null;
}

export const isRoleRes = (r: { group: string; resource: string }) => r.group === RBAC_GROUP && (r.resource === "roles" || r.resource === "clusterroles");
export const isBindingRes = (r: { group: string; resource: string }) => r.group === RBAC_GROUP && (r.resource === "rolebindings" || r.resource === "clusterrolebindings");
