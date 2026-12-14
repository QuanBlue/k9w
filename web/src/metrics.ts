// The metrics source form of Admin > Clusters, without the DOM: the form's state, its request body
// and the one-line summary of a test. The secret is only ever typed here; a stored one is "set".

import type { MetricsAuth, MetricsBody, MetricsStored, MetricsTest, MetricsView } from "./api";

export const METRICS_AUTHS: { value: MetricsAuth; label: string }[] = [
  { value: "none", label: "none" },
  { value: "basic", label: "basic (user and password)" },
  { value: "bearer", label: "bearer token" },
];

export interface MetricsForm {
  url: string;
  direct: boolean;
  filter: string;
  authType: MetricsAuth;
  username: string;
  /** Typed here; empty keeps the stored one. */
  secret: string;
  caPEM: string;
  insecure: boolean;
  timeout: string;
}

export const emptyMetricsForm = (): MetricsForm => ({
  url: "",
  direct: false,
  filter: "",
  authType: "none",
  username: "",
  secret: "",
  caPEM: "",
  insecure: false,
  timeout: "",
});

/** Reports whether url uses an in-cluster Kubernetes service DNS name (*.svc or *.svc.<domain>). */
export function isInClusterSvcUrl(rawUrl: string): boolean {
  try {
    const u = new URL(rawUrl.trim());
    if (u.protocol !== "http:" && u.protocol !== "https:") return false;
    const host = u.hostname.toLowerCase().replace(/\.$/, "");
    return host.endsWith(".svc") || host.includes(".svc.");
  } catch {
    return false;
  }
}

export function metricsForm(v: MetricsStored | undefined): MetricsForm {
  if (!v) return emptyMetricsForm();
  let url = v.url;
  // Migrate legacy victoriametrics-cluster records into the Grafana-style URL when opened.
  if (v.kind === "victoriametrics-cluster" && url && !url.includes("/select/")) {
    url = `${url.replace(/\/+$/, "")}/select/${v.tenant || "0"}/prometheus`;
  }
  return {
    url,
    direct: !!v.direct,
    filter: v.filter ?? "",
    authType: v.authType,
    username: v.username ?? "",
    secret: "",
    caPEM: v.caPEM ?? "",
    insecure: v.insecureSkipTLSVerify,
    timeout: v.timeout ?? "",
  };
}

/** The form of a cluster: the source set here, else the deployment's values, so that the form shows what is in use. */
export function metricsViewForm(v: MetricsView | undefined): MetricsForm {
  const d = v?.default;
  if (!v || v.override || !d?.url) return metricsForm(v?.override);
  return metricsForm({ ...d, authType: (d.authType || "none") as MetricsAuth, insecureSkipTLSVerify: !!d.insecureSkipTLSVerify });
}

/** What the form can say is wrong before the server does; "" when nothing. */
export function metricsProblem(f: MetricsForm, stored: MetricsStored | undefined, clusterId?: string): string {
  const url = f.url.trim();
  if (url === "") return "the address is required";
  if (!/^https?:\/\//i.test(url)) return "the address starts with http:// or https://";
  let parsed: URL;
  try {
    parsed = new URL(url);
  } catch {
    return "the address is not a valid URL";
  }
  if (parsed.username || parsed.password || parsed.search || parsed.hash) {
    return "the address cannot hold credentials, query parameters or a fragment";
  }
  if (isInClusterSvcUrl(url)) {
    const parts = parsed.hostname.toLowerCase().replace(/\.$/, "").split(".");
    if (parts.length < 3 || parts[2] !== "svc") {
      return "in-cluster service hostnames must have the form <service>.<namespace>.svc[.cluster.local]";
    }
    const rawRest = url.slice(url.indexOf("://") + 3);
    const slash = rawRest.indexOf("/");
    const rawPath = slash >= 0 ? rawRest.slice(slash) : "";
    if (/[\\?%#]/.test(rawPath) || /(?:^|\/)\.{1,2}(?:\/|$)/.test(rawPath) || rawPath.includes("//")) {
      return "in-cluster service path cannot contain dot segments, percent-encoding, backslashes, or empty segments";
    }
    if (clusterId && clusterId !== "default" && !f.direct && f.authType !== "none") {
      return 'in-cluster .svc URLs on remote clusters proxy through the Kubernetes API server, which requires authentication "none" (or enable direct connection)';
    }
  }
  if (f.authType === "basic" && f.username.trim() === "") return "basic authentication needs a user name";
  const sameTarget =
    !!stored &&
    stored.authType === f.authType &&
    stored.secret === "set" &&
    stored.url === url &&
    !!stored.direct === f.direct;
  if (f.authType !== "none" && f.secret.trim() === "" && !sameTarget) {
    return "type the " + (f.authType === "basic" ? "password" : "token") + ": it is not shown again";
  }
  return "";
}

/** The request of a save or a test. A secret that was not typed is left out. */
export function metricsBody(f: MetricsForm): MetricsBody {
  const b: MetricsBody = {
    url: f.url.trim(),
    authType: f.authType,
    insecureSkipTLSVerify: f.insecure,
  };
  if (f.direct) b.direct = true;
  if (f.filter.trim() !== "") b.filter = f.filter.trim();
  if (f.authType === "basic") b.username = f.username.trim();
  if (f.caPEM.trim() !== "") b.caPEM = f.caPEM.trim();
  if (f.timeout.trim() !== "") b.timeout = f.timeout.trim();
  if (f.authType !== "none" && f.secret.trim() !== "") b.secret = f.secret.trim();
  return b;
}

/** One line: whether the server answered, which exporters' metrics it holds, and what the missing ones cost. */
export function metricsTestSummary(t: MetricsTest): string {
  if (!t.ok) return `failed: ${t.error || "no answer"}`;
  const yes = (b: boolean) => (b ? "yes" : "no");
  const v = t.version ? ` ${t.version}` : "";
  const checks: [string, boolean | undefined, string][] = [
    ["containers (cAdvisor)", t.has.containers, "pod CPU/memory"],
    ["pod state (kube-state-metrics)", t.has.kubeState, "restarts, OOM kills"],
    ["nodes (node-exporter)", t.has.nodeExporter, "node CPU/memory/disk"],
    ["volumes (kubelet)", t.has.volumes, "PVC usage"],
  ];
  // An older server does not report kube-state-metrics: leave it out.
  const shown = checks.filter(([, has]) => has !== undefined);
  const missing = shown.filter(([, has]) => !has).map(([name, , needs]) => `${name.replace(/ \(.*/, "")}: ${needs}`);
  const tail = missing.length > 0 ? `. Missing, so no ${missing.join("; ")}` : ". Everything k9w reads is there";
  return `ok${v} in ${t.tookMs} ms, ${t.targets} targets; ${shown.map(([name, has]) => `${name} ${yes(!!has)}`).join(", ")}${tail}`;
}

/** The toast level of a test: "ok" with everything there, "warn" with something missing, "err" on a failure. */
export function metricsTestLevel(t: MetricsTest): "ok" | "warn" | "err" {
  if (!t.ok) return "err";
  return metricsTestSummary(t).includes(". Missing, so no") ? "warn" : "ok";
}

/** The one-line description of where the cluster's metrics come from. */
export function metricsSourceText(v: MetricsView | undefined): string {
  if (!v) return "";
  if (v.source === "override" && v.override) {
    return v.override.filter ? `Prometheus-compatible (set here, filter ${v.override.filter})` : "Prometheus-compatible (set here)";
  }
  if (v.source === "default") {
    return v.default?.filter ? `from deployment (filter ${v.default.filter})` : "Prometheus-compatible (of the deployment)";
  }
  return "none: right-sizing uses metrics-server on primary cluster, and AI metrics queries are off";
}
