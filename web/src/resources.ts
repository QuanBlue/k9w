// Resource registry built from GET /api/resources. Resolves k9s-style names:
// plural, singular kind, short names, a few k9s aliases the API does not
// advertise, "resource.group" and "group/version/resource".

import type { ApiResource } from "./api";

export interface ResourceInfo extends ApiResource {
  /** URL segment: plural for core and unambiguous resources, "resource.group" otherwise. */
  urlName: string;
  /** Wire gvr; the core group segment is omitted (docs/api.md A.2). */
  gvr: string;
  /** Frame title, e.g. "Pods". */
  title: string;
}

/** k9s aliases that Kubernetes discovery does not advertise. Target is "resource.group" or a core plural. */
export const BUILTIN_ALIASES: Readonly<Record<string, string>> = {
  dp: "deployments.apps",
  sec: "secrets",
  jo: "jobs.batch",
  cr: "clusterroles.rbac.authorization.k8s.io",
  crb: "clusterrolebindings.rbac.authorization.k8s.io",
  ro: "roles.rbac.authorization.k8s.io",
  rb: "rolebindings.rbac.authorization.k8s.io",
  np: "networkpolicies.networking.k8s.io",
};

/** Used before discovery answers, and in tests. */
export const FALLBACK: ApiResource[] = [
  { group: "", version: "v1", resource: "pods", kind: "Pod", shortNames: ["po"], namespaced: true },
  { group: "", version: "v1", resource: "namespaces", kind: "Namespace", shortNames: ["ns"], namespaced: false },
];

export type Resolution = { ok: ResourceInfo } | { ambiguous: ResourceInfo[] } | null;

/**
 * The frame title: the Kind in CamelCase, made plural the way the API names the resource
 * (k9s: "HorizontalPodAutoscalers", "NetworkPolicies", "Ingresses", "Endpoints"). The
 * plural is the resource name: its letters follow the Kind's case as far as the two agree.
 * A Kind whose plural does not grow from it (a CRD free to pick any) gives the capitalised
 * resource name.
 */
export function titleOf(r: Pick<ApiResource, "kind" | "resource">): string {
  const kind = r.kind ?? "";
  const res = r.resource;
  let n = 0;
  while (n < kind.length && n < res.length && kind[n]!.toLowerCase() === res[n]) n++;
  // Whole Kind, or all but its last letters (Policy -> policies, Leaf -> leaves).
  if (n > 0 && n >= kind.length - 2) return kind.slice(0, n) + res.slice(n);
  return res.charAt(0).toUpperCase() + res.slice(1);
}

export class Registry {
  readonly list: ResourceInfo[];
  private byUrl = new Map<string, ResourceInfo>();

  constructor(api: readonly ApiResource[]) {
    // Keep the first entry per group+resource (the server lists the preferred version first)
    // and drop subresources such as "pods/log".
    const seen = new Set<string>();
    const kept: ApiResource[] = [];
    for (const r of api) {
      if (!r.resource || r.resource.includes("/")) continue;
      const k = r.group + "/" + r.resource;
      if (seen.has(k)) continue;
      seen.add(k);
      kept.push(r);
    }
    const plurals = new Map<string, number>();
    for (const r of kept) plurals.set(r.resource, (plurals.get(r.resource) ?? 0) + 1);
    this.list = kept.map((r) => {
      const unique = (plurals.get(r.resource) ?? 0) === 1;
      const urlName = r.group === "" || unique ? r.resource : `${r.resource}.${r.group}`;
      const gvr = r.group === "" ? `${r.version}/${r.resource}` : `${r.group}/${r.version}/${r.resource}`;
      return { ...r, shortNames: r.shortNames ?? [], urlName, gvr, title: titleOf(r) };
    });
    for (const r of this.list) {
      this.byUrl.set(r.urlName, r);
      this.byUrl.set(r.group === "" ? r.resource : `${r.resource}.${r.group}`, r);
    }
  }

  /** Exact lookup by URL segment (also accepts "resource.group" for core-less forms). */
  byUrlName(name: string): ResourceInfo | undefined {
    return this.byUrl.get(name.toLowerCase());
  }

  byGroupResource(group: string, resource: string): ResourceInfo | undefined {
    return this.list.find((r) => r.group === group && r.resource === resource);
  }

  resolve(input: string): Resolution {
    const n = input.trim().toLowerCase();
    if (!n) return null;
    // group/version/resource (core: v1/pods or _/v1/pods)
    if (n.includes("/")) {
      const parts = n.split("/");
      let g: string, v: string, res: string;
      if (parts.length === 2) [g, v, res] = ["", parts[0]!, parts[1]!];
      else if (parts.length === 3) [g, v, res] = [parts[0] === "_" ? "" : parts[0]!, parts[1]!, parts[2]!];
      else return null;
      const hit = this.list.find((r) => r.group === g && r.resource === res && r.version === v) ?? this.byGroupResource(g, res);
      return hit ? { ok: hit } : null;
    }
    const pick = (cands: ResourceInfo[]): Resolution => {
      if (cands.length === 0) return null;
      if (cands.length === 1) return { ok: cands[0]! };
      // kubectl prefers the core group, then the first entry in discovery order.
      const core = cands.find((c) => c.group === "");
      if (core) return { ok: core };
      return { ambiguous: cands };
    };
    const tiers: ((r: ResourceInfo) => boolean)[] = [
      (r) => r.resource === n,
      (r) => r.kind.toLowerCase() === n,
      (r) => (r.shortNames ?? []).includes(n),
    ];
    for (const t of tiers) {
      const hit = pick(this.list.filter(t));
      if (hit) return hit;
    }
    // resource.group, kind.group or short.group
    const dot = n.indexOf(".");
    if (dot > 0) {
      const head = n.slice(0, dot);
      const group = n.slice(dot + 1);
      const hit = this.list.find(
        (r) => r.group === group && (r.resource === head || r.kind.toLowerCase() === head || (r.shortNames ?? []).includes(head)),
      );
      if (hit) return { ok: hit };
    }
    const alias = BUILTIN_ALIASES[n];
    if (alias) {
      const hit = this.byUrlName(alias) ?? this.list.find((r) => `${r.resource}.${r.group}` === alias);
      if (hit) return { ok: hit };
    }
    return null;
  }

  /** Every name the command bar accepts for resources, for autocomplete. */
  names(): string[] {
    const out = new Set<string>();
    for (const r of this.list) {
      out.add(r.urlName);
      out.add(r.kind.toLowerCase());
      for (const s of r.shortNames ?? []) out.add(s);
    }
    for (const [a, target] of Object.entries(BUILTIN_ALIASES)) if (this.resolve(target)) out.add(a);
    return [...out];
  }
}

export function isPods(r: ResourceInfo | undefined): boolean {
  return !!r && r.group === "" && r.resource === "pods";
}
