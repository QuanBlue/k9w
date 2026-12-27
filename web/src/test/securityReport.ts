// Invented cluster and vulnerability data for exercising the security export.
import type { Advice, Finding, SecurityReport } from "../security";

const firstSeen = "2026-12-18T02:00:00Z";
const lastSeen = "2026-12-26T02:01:38Z";

function finding(fields: Omit<Finding, "firstSeen" | "lastSeen" | "confirmed">): Finding {
  return { firstSeen, lastSeen, confirmed: true, ...fields };
}

const endpoint = finding({
  id: "checkout-endpoint",
  rule: "endpoint.management",
  category: "endpoint",
  severity: "critical",
  exposure: "public",
  object: { group: "apps", kind: "Deployment", namespace: "shop", name: "checkout-api" },
  container: "app",
  title: "Management endpoint exposed",
  evidence: ["The management endpoint responded to an unauthenticated check from inside the cluster."],
  endpoint: {
    service: "shop/checkout", port: 8080, path: "/actuator/env", publicPath: "/checkout/actuator/env",
    status: 200, fingerprint: "Spring Boot Actuator",
    via: [{ kind: "HTTPRoute", namespace: "shop", name: "checkout" }, { kind: "Service", namespace: "shop", name: "checkout" }],
  },
  rotate: [
    { kind: "Secret", namespace: "shop", name: "checkout-database" },
    { kind: "ConfigMap", namespace: "shop", name: "checkout-runtime" },
  ],
});

const image = finding({
  id: "cart-image",
  rule: "image.packages",
  category: "image",
  severity: "high",
  exposure: "cluster",
  object: { kind: "Image", name: "registry.example.test/shop/cart-worker:2.8.0" },
  title: "Container image has vulnerable packages",
  evidence: ["The image scan found three affected packages. Two have fixed versions."],
  image: {
    ref: "registry.example.test/shop/cart-worker:2.8.0",
    digest: "sha256:ccbc38c5a4cd405288cb9183cb340c48be4e9306aadd4891846f4d73bdf7e8220",
    source: "Trivy Operator",
    scanned: "2026-12-26T01:35:00Z",
    counts: { high: 1, medium: 1, low: 1 },
    fixable: 2,
    usedBy: [
      { group: "apps", kind: "Deployment", namespace: "shop", name: "cart-worker" },
      { group: "apps", kind: "Deployment", namespace: "shop", name: "returns-worker" },
    ],
    cves: [
      { id: "CVE-2026-900101", package: "libssl3", installed: "3.0.14-r0", fixed: "3.0.15-r1", severity: "high", kev: true, epss: 0.472 },
      { id: "CVE-2026-900102", package: "expat", installed: "2.6.2-r0", fixed: "2.6.4-r0", severity: "medium", epss: 0.028 },
      { id: "CVE-2026-900103", package: "busybox", installed: "1.36.1-r4", severity: "low", epss: null },
    ],
  },
});

const settings = finding({
  id: "agent-settings",
  rule: "config.privileged",
  category: "config",
  severity: "high",
  object: { group: "apps", kind: "DaemonSet", namespace: "monitoring", name: "metrics-agent" },
  container: "agent",
  title: "Container runs in privileged mode",
  evidence: ["The agent container sets securityContext.privileged to true."],
});

const access = finding({
  id: "collector-access",
  rule: "access.wildcard",
  category: "access",
  severity: "medium",
  object: { kind: "ClusterRole", name: "collector-reader" },
  title: "Role grants access to every resource",
  evidence: ["The role grants get, list and watch on all resource types in the core API group."],
});

export const FAKE_REPORT: SecurityReport = {
  state: "ok",
  canScan: true,
  started: "2026-12-26T02:00:00Z",
  finished: lastSeen,
  checked: { workloads: 37, services: 19, routes: 8, probes: 64, images: 21 },
  gaps: [
    { category: "image", code: "missing_report", text: "Two images had no vulnerability report.", count: 2 },
    { category: "endpoint", code: "unsupported_route", text: "The scan could not interpret the header match on this route.", object: { kind: "HTTPRoute", namespace: "monitoring", name: "dashboards" } },
    { category: "access", code: "forbidden", text: "The scan could not list role bindings in the backup namespace." },
  ],
  findings: [
    access,
    image,
    settings,
    endpoint,
    {
      ...endpoint,
      id: "catalog-endpoint",
      object: { group: "apps", kind: "Deployment", namespace: "shop", name: "catalog-api" },
      exposure: "possible",
      endpoint: { ...endpoint.endpoint!, service: "shop/catalog", publicPath: "/catalog/actuator/env", via: [{ kind: "Ingress", namespace: "shop", name: "catalog" }] },
      rotate: [{ kind: "Secret", namespace: "shop", name: "catalog-database" }],
    },
    finding({
      id: "legacy-root",
      rule: "config.root",
      category: "config",
      severity: "low",
      object: { group: "apps", kind: "Deployment", namespace: "shop", name: "invoice-archive" },
      container: "archive",
      title: "Container runs as root",
      evidence: ["The archive container sets runAsUser to 0."],
      accepted: { by: "sam.ops@example.test", at: "2026-12-22T14:30:00Z", until: "2027-01-20T00:00:00Z", reason: "The vendor image requires root. A non-root build is scheduled for January." },
    }),
  ],
  resolved: [
    finding({
      id: "metrics-policy",
      rule: "config.network-policy",
      category: "config",
      severity: "medium",
      object: { kind: "Namespace", name: "monitoring" },
      title: "Namespace has no network policy",
    }),
  ],
  advice: Object.fromEntries([
    {
      rule: endpoint.rule,
      risk: "This endpoint exposes application configuration to anyone who can reach it. Configuration can include credentials or other sensitive details.",
      fix: "Disable the environment endpoint and allow only the health endpoint through the management route.",
      sample: "management:\n  endpoints:\n    web:\n      exposure:\n        include: health",
      verify: "Run the security check again after deployment and confirm the management endpoint finding is resolved.",
    },
    {
      rule: image.rule,
      risk: "Vulnerable libraries can put the workload at risk when the application uses the affected code.",
      fix: "Rebuild the image with the fixed packages and deploy the new image by digest.",
      verify: "Run the image scanner on the new digest and confirm the listed CVEs have cleared.",
    },
    {
      rule: settings.rule,
      risk: "A privileged container can access host devices and bypass normal container isolation.",
      fix: "Turn off privileged mode and grant only the access the collector needs.",
      sample: "securityContext:\n  privileged: false\n  allowPrivilegeEscalation: false\n  capabilities:\n    drop: [ALL]",
      verify: "Check the new pod spec and confirm the metrics agent still collects data.",
    },
    {
      rule: access.rule,
      risk: "The collector can read unrelated resources, which increases the impact of a compromised service account.",
      fix: "Limit the role to the resource types and namespaces the collector needs.",
      verify: "Review the updated role and check the security report after the next scan.",
    },
    {
      rule: "config.root",
      risk: "Root inside the container has more access to mounted files and can increase the impact of a compromise.",
      fix: "Switch to a supported non-root build and set runAsNonRoot to true.",
    },
  ].map((advice: Advice) => [advice.rule, advice])),
};

export const FAKE_EXPORT_META = {
  cluster: "Shop staging (sample)",
  exportedBy: "alex.ops@example.test",
  version: "v1.6.0",
  now: new Date("2026-12-26T08:40:14Z"),
};
