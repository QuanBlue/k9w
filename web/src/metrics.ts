// The metrics source form of Admin > Clusters, without the DOM: the form's state, its request body
// and the one-line summary of a test. The secret is only ever typed here; a stored one is "set".

import type { MetricsAuth, MetricsBody, MetricsKind, MetricsStored, MetricsTest, MetricsView } from "./api";

export const METRICS_KINDS: { value: MetricsKind; label: string }[] = [
  { value: "prometheus", label: "Prometheus" },
  { value: "victoriametrics-single", label: "VictoriaMetrics (single node)" },
  { value: "victoriametrics-cluster", label: "VictoriaMetrics (cluster, vmselect)" },
];

export const METRICS_AUTHS: { value: MetricsAuth; label: string }[] = [
  { value: "none", label: "none" },
  { value: "basic", label: "basic (user and password)" },
  { value: "bearer", label: "bearer token" },
];

export interface MetricsForm {
  kind: MetricsKind;
  url: string;
  tenant: string;
  authType: MetricsAuth;
  username: string;
  /** Typed here; empty keeps the stored one. */
  secret: string;
  caPEM: string;
  insecure: boolean;
  timeout: string;
}

export const emptyMetricsForm = (): MetricsForm => ({ kind: "prometheus", url: "", tenant: "", authType: "none", username: "", secret: "", caPEM: "", insecure: false, timeout: "" });

export function metricsForm(v: MetricsStored | undefined): MetricsForm {
  if (!v) return emptyMetricsForm();
  return {
    kind: v.kind,
    url: v.url,
    tenant: v.tenant ?? "",
    authType: v.authType,
    username: v.username ?? "",
    secret: "",
    caPEM: v.caPEM ?? "",
    insecure: v.insecureSkipTLSVerify,
    timeout: v.timeout ?? "",
  };
}

/** What the form can say is wrong before the server does; "" when nothing. */
export function metricsProblem(f: MetricsForm, stored: MetricsStored | undefined): string {
  const url = f.url.trim();
  if (url === "") return "the address is required";
  if (!/^https?:\/\//i.test(url)) return "the address starts with http:// or https://";
  try {
    const parsed = new URL(url);
    if (!parsed.hostname) return "the address is not a valid URL";
  } catch {
    return "the address is not a valid URL";
  }
  if (f.authType === "basic" && f.username.trim() === "") return "basic authentication needs a user name";
  if (f.authType !== "none" && f.secret.trim() === "" && !(stored && stored.authType === f.authType && stored.secret === "set" && stored.url === url)) {
    return "type the " + (f.authType === "basic" ? "password" : "token") + ": it is not shown again";
  }
  if (f.kind === "victoriametrics-cluster" && f.tenant.trim() !== "" && !/^\d+(:\d+)?$/.test(f.tenant.trim())) return "the tenant is an account id, or account:project, of digits";
  return "";
}

/** The request of a save or a test. A secret that was not typed is left out. */
export function metricsBody(f: MetricsForm): MetricsBody {
  const b: MetricsBody = {
    kind: f.kind,
    url: f.url.trim(),
    authType: f.authType,
    insecureSkipTLSVerify: f.insecure,
  };
  if (f.kind === "victoriametrics-cluster" && f.tenant.trim() !== "") b.tenant = f.tenant.trim();
  if (f.authType === "basic") b.username = f.username.trim();
  if (f.caPEM.trim() !== "") b.caPEM = f.caPEM.trim();
  if (f.timeout.trim() !== "") b.timeout = f.timeout.trim();
  if (f.authType !== "none" && f.secret.trim() !== "") b.secret = f.secret.trim();
  return b;
}

/** One line: whether the server answered and which metrics the sizing report finds. */
export function metricsTestSummary(t: MetricsTest): string {
  if (!t.ok) return `failed: ${t.error || "no answer"}`;
  const yes = (b: boolean) => (b ? "yes" : "no");
  const v = t.version ? ` ${t.version}` : "";
  return `ok${v} in ${t.tookMs} ms, ${t.targets} targets; volumes ${yes(t.has.volumes)}, nodes ${yes(t.has.nodeExporter)}, containers ${yes(t.has.containers)}`;
}

/** The one-line description of where the cluster's metrics come from. */
export function metricsSourceText(v: MetricsView | undefined): string {
  if (!v) return "";
  if (v.source === "override" && v.override) return `${v.override.kind} (set here)`;
  if (v.source === "default") return "the Prometheus of the deployment";
  return "none: right-sizing uses metrics-server, and the sections that need Prometheus say so";
}
