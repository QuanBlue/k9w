// Copyable configuration of the tools that send alerts to, or read alerts from, k9w
// (docs/deploy.md "Alerts from Prometheus and vmalert"), with the real address of this k9w.

export type SnippetId = "prometheus" | "kps" | "vmalert" | "vmalertcrd" | "amtool";

export const SNIPPETS: readonly { id: SnippetId; label: string }[] = [
  { id: "prometheus", label: "Prometheus" },
  { id: "kps", label: "kube-prometheus-stack" },
  { id: "vmalert", label: "vmalert (flags)" },
  { id: "vmalertcrd", label: "VMAlert (operator)" },
  { id: "amtool", label: "amtool" },
];

export interface SnippetTarget {
  /** scheme://host[:port] */
  origin: string;
  scheme: string;
  /** host[:port] */
  host: string;
  /** Path prefix of k9w (its base path), no trailing slash. */
  base: string;
  /** The URL of the Alertmanager API of the cluster: origin + base + /alertmanager/<cluster>. */
  url: string;
  /** base + /alertmanager/<cluster> */
  pathPrefix: string;
}

/** The target of a cluster at the external address of k9w; null when the address is not an http(s) URL. */
export function snippetTarget(externalURL: string, cluster: string): SnippetTarget | null {
  let u: URL;
  try {
    u = new URL(externalURL);
  } catch {
    return null;
  }
  if (u.protocol !== "http:" && u.protocol !== "https:") return null;
  const base = u.pathname.replace(/\/+$/, "");
  const pathPrefix = `${base}/alertmanager/${encodeURIComponent(cluster)}`;
  return { origin: u.origin, scheme: u.protocol.slice(0, -1), host: u.host, base, url: `${u.origin}${pathPrefix}`, pathPrefix };
}

/** The text of one snippet. The token is read from a file, never written into the configuration. */
export function snippetText(id: SnippetId, t: SnippetTarget): string {
  switch (id) {
    case "prometheus":
      return `alerting:
  alertmanagers:
    - scheme: ${t.scheme}
      path_prefix: ${t.pathPrefix}
      authorization:
        type: Bearer
        credentials_file: /etc/prometheus/secrets/k9w-alerts/token
      static_configs:
        - targets: ["${t.host}"]
`;
    case "kps":
      return `prometheus:
  prometheusSpec:
    secrets: [k9w-alerts]   # a Secret with the key "token" (the ingest token)
    additionalAlertManagerConfigs:
      - scheme: ${t.scheme}
        path_prefix: ${t.pathPrefix}
        authorization:
          type: Bearer
          credentials_file: /etc/prometheus/secrets/k9w-alerts/token
        static_configs:
          - targets: ["${t.host}"]
`;
    case "vmalert":
      return `-notifier.url=${t.url}
-notifier.bearerTokenFile=/etc/vmalert/k9w-alerts/token
`;
    case "vmalertcrd":
      return `spec:
  notifiers:
    - url: ${t.url}
      bearerTokenSecret:
        name: k9w-alerts
        key: token
`;
    case "amtool":
      return `# http.yml: authorization: { credentials_file: /path/to/read-or-silence-token }
amtool --alertmanager.url=${t.url} --http.config.file=http.yml alert query
`;
  }
}

/** Drops of the receiver by reason, as "reason n, reason n". */
export const droppedText = (d: Record<string, number> | undefined): string => {
  const parts = Object.entries(d ?? {}).filter(([, n]) => n > 0).map(([k, n]) => `${k.replaceAll("_", " ")} ${n}`);
  return parts.length ? parts.join(", ") : "none";
};
