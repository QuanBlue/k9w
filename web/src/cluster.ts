// The cluster a tab looks at. The URL is the source of truth (/c/<id>/ns/..., none: the
// primary cluster, "default"); the router copies it here on every move, so the API client
// and the socket read it without importing the router. Pure apart from that one variable.

import { createSignal } from "solid-js";

/** The primary cluster: the kubeconfig or ServiceAccount k9w was started with. */
export const DEFAULT_CLUSTER = "default";

/** A cluster id: a DNS label (a-z, 0-9, '-'), at most 40 characters. */
const CLUSTER_ID = /^[a-z0-9]([-a-z0-9]{0,38}[a-z0-9])?$/;

export const isClusterId = (s: string): boolean => CLUSTER_ID.test(s);

/** The id a route carries: undefined for the primary cluster, so its URLs stay as they were. */
export const clusterOfRoute = (id: string | undefined): string | undefined => (id === undefined || id === DEFAULT_CLUSTER ? undefined : id);

const sig = createSignal(DEFAULT_CLUSTER);

/** The cluster of the current URL ("default" for the primary one); reactive. */
export const currentCluster = sig[0];

/** Called by the router when the location changes. */
export function setCurrentCluster(id: string | undefined): void {
  sig[1](id ?? DEFAULT_CLUSTER);
}

/** Request paths that do not name a cluster (docs/api.md G.1). Conversations and /api/ai/config are scoped to a cluster; personal API keys are not. */
export function isClusterScoped(path: string): boolean {
  if (path === "/api/ai/config" || path.startsWith("/api/ai/conversations")) return true;
  return !(path.startsWith("/api/me/prefs") || path.startsWith("/api/clusters") || path.startsWith("/api/auth/") || path.startsWith("/api/admin/") || path.startsWith("/api/ai/") || path.startsWith("/alertmanager/"));
}
