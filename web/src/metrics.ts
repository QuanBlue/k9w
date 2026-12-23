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

/** Whether the server answered, which metrics it lacks, what that costs and how to fix it: one fact per line. */
export function metricsTestSummary(t: MetricsTest): string {
  if (!t.ok) return `failed: ${t.error || "no answer"}`;
  const all: [string, boolean | undefined, string][] = [
    ["containers (cAdvisor)", t.has.containers, "Right-sizing and pod CPU/memory stay empty"],
    ["pod state (kube-state-metrics)", t.has.kubeState, "no restarts or OOM kills"],
    ["nodes (node-exporter)", t.has.nodeExporter, "no node CPU, memory or disk"],
    ["volumes (kubelet)", t.has.volumes, "PVC usage stays empty"],
  ];
  // An older server does not report kube-state-metrics: leave it out.
  const checks = all.filter(([, has]) => has !== undefined);
  const about = `${t.version ? `version ${t.version}, ` : ""}${t.targets} targets, ${t.tookMs} ms`;
  const missing = checks.filter(([, has]) => !has);
  if (!missing.length) return `ok (${about}): everything k9w reads is there`;
  const found = checks.filter(([, has]) => has).map(([name]) => name);
  const kubelet = [t.has.volumes ? "" : "/metrics", t.has.containers ? "" : "/metrics/cadvisor"].filter(Boolean).join(" and ");
  const fixes = [
    kubelet ? `let it scrape ${kubelet} of the kubelet on every node (kube-prometheus-stack: kubelet.enabled=true)` : "",
    t.has.kubeState === false ? "scrape kube-state-metrics" : "",
    t.has.nodeExporter ? "" : "scrape node-exporter",
  ].filter(Boolean);
  return [
    `connected, but metrics are missing (${about})`,
    ...missing.map(([name, , cost]) => `Missing ${name}: ${cost}`),
    ...(found.length ? [`Found: ${found.join(", ")}`] : []),
    `To fix: ${fixes.join("; ")}`,
  ].join("\n");
}

/** The toast level of a test: "ok" with everything there, "warn" with something missing, "err" on a failure. */
export function metricsTestLevel(t: MetricsTest): "ok" | "warn" | "err" {
  if (!t.ok) return "err";
  return metricsTestSummary(t).startsWith("ok") ? "ok" : "warn";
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
