// Object names on tool lines and cards that jump to the object's own view. Pure: the
// registry and the current namespace come in, a route (or nothing) comes out, and the
// caller navigates with the router it already has.

import { HELM_GROUP } from "../helm";
import type { Registry } from "../resources";
import { CLUSTER_NS, type Route } from "../router";
import { parseGvr } from "./propose";
import type { Card } from "./wire";

export interface Link {
  /** Text before the name, the name, text after: the target line split around the link. */
  before: string;
  label: string;
  after: string;
  route: Route;
}

const helmUrl = (reg: Registry) => reg.list.find((r) => r.group === HELM_GROUP)?.urlName;

/** "ns/name" or "name" (cluster-scoped). */
function splitObj(s: string): { ns: string; name: string } {
  const i = s.indexOf("/");
  return i < 0 ? { ns: "", name: s } : { ns: s.slice(0, i), name: s.slice(i + 1) };
}

/**
 * The link on a tool line. Targets are made by the server (internal/ai/tools.go target()):
 * "yaml pod default/web-0", "describe node n1", "logs web-0/app", "helm history ns/rel".
 * Anything else has no single object to jump to. A namespace is never guessed: a target that
 * does not carry one ("logs web-0/app" names no namespace) is not a link.
 */
export function toolLink(target: string, reg: Registry): Link | null {
  const m = /^(yaml|describe|logs|helm history|helm values|helm manifest) (\S+?)(?: (\S+))?$/.exec(target);
  if (!m) return null;
  const [, verb, a, b] = m as unknown as [string, string, string, string | undefined];
  const at = (label: string, route: Route): Link => {
    const i = target.lastIndexOf(label);
    return { before: target.slice(0, i), label, after: target.slice(i + label.length), route };
  };
  if (verb === "logs") return null;
  if (verb === "yaml" || verb === "describe") {
    if (b === undefined) return null;
    const res = reg.resolve(a);
    if (!res || !("ok" in res)) return null;
    const { ns, name } = splitObj(b);
    if (!name || (res.ok.namespaced && !ns)) return null;
    return at(b, { ns: res.ok.namespaced ? ns : CLUSTER_NS, resource: res.ok.urlName, name, view: verb });
  }
  // helm ...: the release is the one argument
  const helm = helmUrl(reg);
  const { ns, name } = splitObj(a);
  if (!helm || !ns || !name || b !== undefined) return null;
  return at(a, { ns, resource: helm, name, view: "history" });
}

/** Where a proposal's object lives, for the title of its card. */
export function cardRoute(c: Pick<Card, "kind" | "gvr" | "namespace" | "name">, reg: Registry): Route | null {
  if (c.kind === "helm_rollback") {
    const helm = helmUrl(reg);
    return helm && c.namespace && c.name ? { ns: c.namespace, resource: helm, name: c.name, view: "history" } : null;
  }
  const g = parseGvr(c.gvr);
  if (!g) return null;
  const res = reg.byGroupResource(g.group, g.resource);
  if (!res || !c.name) return null;
  if (res.namespaced && !c.namespace) return null;
  return { ns: res.namespaced ? c.namespace : CLUSTER_NS, resource: res.urlName, name: c.name, view: "describe" };
}
