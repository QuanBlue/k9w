import { describe, expect, it } from "vitest";
import type { MetricsStored, MetricsTest, MetricsView } from "./api";
import { emptyMetricsForm, isInClusterSvcUrl, metricsBody, metricsForm, metricsViewForm, metricsProblem, metricsSourceText, metricsTestLevel, metricsTestSummary } from "./metrics";

const stored: MetricsStored = { url: "http://prom:9090", authType: "bearer", insecureSkipTLSVerify: false, secret: "set" };

describe("metrics source form", () => {
  it("starts empty and loads a stored source without its secret, folding legacy VM cluster tenant into url", () => {
    expect(emptyMetricsForm()).toMatchObject({ url: "", direct: false, filter: "", authType: "none", secret: "", insecure: false });
    const f = metricsForm({
      ...stored,
      kind: "victoriametrics-cluster",
      url: "https://vmselect:8481",
      tenant: "1:2",
      direct: true,
      filter: 'cluster="prod"',
      username: "u",
      caPEM: "PEM",
      timeout: "5s",
      insecureSkipTLSVerify: true,
    });
    expect(f).toEqual({
      url: "https://vmselect:8481/select/1:2/prometheus",
      direct: true,
      filter: 'cluster="prod"',
      authType: "bearer",
      username: "u",
      secret: "",
      caPEM: "PEM",
      insecure: true,
      timeout: "5s",
    });
    expect(metricsForm(undefined)).toEqual(emptyMetricsForm());
    expect(metricsForm({ kind: "victoriametrics-single", url: "http://vm", authType: "none", insecureSkipTLSVerify: false })).toMatchObject({
      url: "http://vm",
      direct: false,
      filter: "",
      username: "",
      caPEM: "",
      timeout: "",
    });
  });

  it("checks URL, auth, and remote .svc proxy rules", () => {
    const f = { ...emptyMetricsForm(), url: "http://prom:9090" };
    expect(metricsProblem({ ...f, url: "  " }, undefined)).toContain("required");
    expect(metricsProblem({ ...f, url: "prom:9090" }, undefined)).toContain("http");
    expect(metricsProblem({ ...f, url: "http://[bad" }, undefined)).toContain("not a valid URL");
    expect(metricsProblem({ ...f, url: "http://user:pw@prom:9090" }, undefined)).toContain("credentials");
    expect(metricsProblem({ ...f, url: "http://prom:9090?a=1" }, undefined)).toContain("query");
    expect(metricsProblem({ ...f, url: "http://prom:9090#frag" }, undefined)).toContain("fragment");
    expect(metricsProblem(f, undefined)).toBe("");
    expect(metricsProblem({ ...f, authType: "basic", username: " " }, undefined)).toContain("user name");
    expect(metricsProblem({ ...f, authType: "basic", username: "u" }, undefined)).toContain("password");
    expect(metricsProblem({ ...f, authType: "bearer" }, undefined)).toContain("token");
    expect(metricsProblem({ ...f, authType: "bearer" }, stored)).toBe("");
    expect(metricsProblem({ ...f, authType: "bearer", url: "http://other:9090" }, stored)).toContain("token");
    expect(metricsProblem({ ...f, authType: "basic", username: "u" }, stored)).toContain("password");
    expect(metricsProblem({ ...f, authType: "bearer", secret: "t" }, undefined)).toBe("");

    expect(isInClusterSvcUrl("http://prom.monitoring.svc:9090")).toBe(true);
    expect(isInClusterSvcUrl("http://prom.monitoring.svc.cluster.local:9090")).toBe(true);
    expect(isInClusterSvcUrl("https://prom.example.com:9090")).toBe(false);

    expect(metricsProblem({ ...f, url: "http://prom.svc:9090" }, undefined, "prod")).toContain("<service>.<namespace>.svc");
    expect(metricsProblem({ ...f, url: "http://prom.monitoring.svc:9090/../../secrets" }, undefined, "prod")).toContain("dot segments");
    expect(metricsProblem({ ...f, url: "http://prom.monitoring.svc:9090/%2e%2e/secrets" }, undefined, "prod")).toContain("percent-encoding");
    expect(metricsProblem({ ...f, url: "http://prom.monitoring.svc:9090/a//b" }, undefined, "prod")).toContain("empty segments");
    expect(metricsProblem({ ...f, url: "http://prom.monitoring.svc:9090", authType: "bearer", secret: "t" }, undefined, "prod")).toContain("Kubernetes API server");
    expect(metricsProblem({ ...f, url: "http://prom.monitoring.svc:9090", direct: true, authType: "bearer", secret: "t" }, undefined, "prod")).toBe("");
    expect(metricsProblem({ ...f, url: "http://prom.monitoring.svc:9090", authType: "bearer", secret: "t" }, undefined, "default")).toBe("");
  });

  it("builds the request with direct/filter when set, and secret only when typed", () => {
    const f = { ...emptyMetricsForm(), url: " http://prom:9090 " };
    expect(metricsBody(f)).toEqual({ url: "http://prom:9090", authType: "none", insecureSkipTLSVerify: false });
    expect(metricsBody({ ...f, username: "u" })).not.toHaveProperty("username");
    const b = metricsBody({
      ...f,
      direct: true,
      filter: ' cluster="prod" ',
      authType: "basic",
      username: " u ",
      secret: " pw ",
      caPEM: " PEM ",
      timeout: " 5s ",
      insecure: true,
    });
    expect(b).toEqual({
      url: "http://prom:9090",
      direct: true,
      filter: 'cluster="prod"',
      authType: "basic",
      username: "u",
      secret: "pw",
      caPEM: "PEM",
      timeout: "5s",
      insecureSkipTLSVerify: true,
    });
    expect(metricsBody({ ...f, authType: "bearer" })).not.toHaveProperty("secret");
    expect(metricsBody({ ...f, authType: "none", secret: "left over" })).not.toHaveProperty("secret");
  });

  it("summarises a test and the source in use", () => {
    const t: MetricsTest = { ok: true, tookMs: 12, version: "v2.50", targets: 14, has: { volumes: true, nodeExporter: false, containers: true }, source: "override" };
    expect(metricsTestSummary(t)).toBe(
      "connected, but metrics are missing (version v2.50, 14 targets, 12 ms)\nMissing nodes (node-exporter): no node CPU, memory or disk\nFound: containers (cAdvisor), volumes (kubelet)\nTo fix: scrape node-exporter",
    );
    expect(metricsTestSummary({ ...t, has: { ...t.has, nodeExporter: true, kubeState: true } })).toBe("ok (version v2.50, 14 targets, 12 ms): everything k9w reads is there");
    // The kubelet is not scraped: both of its endpoints are named, and what stays empty.
    const kubelet = metricsTestSummary({ ...t, has: { containers: false, volumes: false, nodeExporter: true, kubeState: true } });
    expect(kubelet).toContain("Missing containers (cAdvisor): Right-sizing and pod CPU/memory stay empty\n");
    expect(kubelet).toContain("To fix: let it scrape /metrics and /metrics/cadvisor of the kubelet on every node");
    expect(metricsTestSummary({ ...t, has: { containers: false, volumes: false, nodeExporter: false, kubeState: false } })).not.toContain("Found");
    expect(metricsTestSummary({ ...t, has: { ...t.has, kubeState: false } })).toContain("scrape kube-state-metrics; scrape node-exporter");
    expect(metricsTestSummary({ ...t, version: undefined })).toContain("(14 targets, 12 ms)");
    expect(metricsTestSummary({ ...t, ok: false, error: "401" })).toBe("failed: 401");
    expect(metricsTestSummary({ ...t, ok: false })).toBe("failed: no answer");
    // The toast level: something missing is a warning, a failure an error.
    expect(metricsTestLevel(t)).toBe("warn");
    expect(metricsTestLevel({ ...t, has: { ...t.has, nodeExporter: true } })).toBe("ok");
    expect(metricsTestLevel({ ...t, ok: false })).toBe("err");

    const v = (o: Partial<MetricsView>): MetricsView => ({ cluster: "default", source: "none", writable: true, ...o });
    expect(metricsSourceText(undefined)).toBe("");
    expect(metricsSourceText(v({ source: "override", override: stored }))).toBe("Prometheus-compatible (set here)");
    expect(metricsSourceText(v({ source: "default" }))).toContain("deployment");
    expect(metricsSourceText(v({ source: "default", default: { url: "http://vm:8481", filter: 'cluster="prod"', authType: "none" } }))).toContain('filter cluster="prod"');
    expect(metricsSourceText(v({}))).toContain("metrics-server");
    expect(metricsSourceText(v({ source: "override" }))).toContain("metrics-server");
  });
});

describe("stored metrics sources with blank fields", () => {
  it("fills the default tenant and auth type", () => {
    expect(metricsForm({ kind: "victoriametrics-cluster", url: "http://vm/", authType: "none" } as never).url).toBe("http://vm/select/0/prometheus");
    expect(metricsViewForm({ default: { kind: "prometheus", url: "http://p", authType: "" } } as never).authType).toBe("none");
  });
});
