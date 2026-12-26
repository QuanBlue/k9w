// Kubernetes name validation shared by the router and the command parser.

const DNS_LABEL = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const RESOURCE = /^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/;

/** Namespace names are RFC 1123 labels. */
export function isNamespace(s: string): boolean {
  return s.length <= 63 && DNS_LABEL.test(s);
}

export function isResourceName(s: string): boolean {
  return s.length <= 253 && RESOURCE.test(s);
}

/** The route resource of the Pulses dashboard: /ns/<namespace>/pulses (not a Kubernetes resource). */
export const PULSES_RES = "pulses";

/** The route resource of the xray of every object of a resource: /ns/<namespace>/k9w-xray/<resource>. */
export const XRAY_RES = "k9w-xray";

/** The route resource of the terminal area (/ns/_/k9w-terminals): every shell and debug session as a tab. */
export const TERMINALS_RES = "k9w-terminals";

/** The route resource of the alerts of the cluster (:alerts): /ns/_/k9w-alerts (not a Kubernetes resource). */
export const ALERTS_RES = "k9w-alerts";

/** The route resource of the cluster overview, the page k9w opens on: /ns/_/overview (not a Kubernetes resource). */
export const OVERVIEW_RES = "overview";
/** The blocks of the overview, each a detail of its own: /ns/_/overview/<block> (BLOCKS of overview.ts). */
export const OVERVIEW_BLOCKS: readonly string[] = ["attention", "namespaces", "cluster", "events"];

/** The route resource of the service traffic map (:traffic / :tm): /ns/<namespace>/traffic. */
export const TRAFFIC_RES = "traffic";

/** The route resource of the security check (:security): /ns/_/security (not a Kubernetes resource). */
export const SECURITY_RES = "security";
